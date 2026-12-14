package turnctl

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/sessionctl"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/core/workspace/scratch"
)

func TestTurnctlBackgroundNoticeExternalEngineIsolatesHumanQueueAndResumesOnFinish(t *testing.T) {
	runner := newMockEngineRunner()
	var turnCount atomic.Int32
	startedTurn1 := make(chan struct{})
	releaseTurn1 := make(chan struct{})
	turn2TextCh := make(chan string, 1)

	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		n := turnCount.Add(1)
		if n == 1 {
			onEvent(pluginapi.EngineTurnEvent{Kind: "text", Text: "正在运行外部引擎主回合"})
			close(startedTurn1)
			<-releaseTurn1
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "第一轮完毕"}, nil
		}
		turn2TextCh <- req.Text
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "已处理系统后台通知"}, nil
	}
	// 模拟外部引擎当前不支持 mid-turn steer：拒收后必须退回 DeliveryBus，严禁污染人类 view.Queue，并于轮末自动续发。
	runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
		return false, "not_steerable", nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	bus := a.RT.Agent.DeliveryBus()
	bus.SetBackgroundCoalesceWindow(15 * time.Millisecond)
	bus.SetBackgroundFlushHook(func(sid string) {
		a.RT.Dispatch(func() { tc.OnBackgroundNoticesReady(sid) })
	})

	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = append(a.Sessions, sum)
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "执行长任务", nil, false, engModel)
	<-startedTurn1

	// 运行期间陆续投递 4 个后台 job 完成通知，并撤回其中 job-2（模拟 bash_output 已读终态）。
	for i := 1; i <= 4; i++ {
		tc.DeliverBackgroundNotice(sum.ID, fmt.Sprintf("job-%d", i),
			fmt.Sprintf(`<background_job id="job-%d" command="task-%d" status="exited">res-%d</background_job>`, i, i, i))
	}
	bus.RetractBackgroundNotice(sum.ID, "job-2")

	// 等待聚合窗口冲刷及外部引擎拒收退回，全程断言 view.Queue 严格为 0（零污染人类排队条）。
	waitCond(t, updates, "聚合通知暂存待续发且人类队列为 0", func() bool {
		return len(view.Queue) == 0 && bus.PendingBackgroundNoticeCount(sum.ID) == 3
	})
	if len(view.Queue) != 0 {
		t.Fatalf("系统后台通知绝不能进入人类 view.Queue，got=%+v", view.Queue)
	}

	// 放行主回合结束：FinishReply 应自动消费 DeliveryBus 中剩余 3 条通知启动 Synthetic 跟进轮。
	close(releaseTurn1)
	var gotTurn2 string
	select {
	case gotTurn2 = <-turn2TextCh:
	case <-time.After(4 * time.Second):
		drainUpdates(updates)
		select {
		case gotTurn2 = <-turn2TextCh:
		case <-time.After(2 * time.Second):
			t.Fatal("主回合结束后应自动唤醒跟进轮消费暂存后台通知")
		}
	}
	if strings.Contains(gotTurn2, `id="job-2"`) {
		t.Fatalf("已撤回的 job-2 绝不能出现在续发跟进轮中：%q", gotTurn2)
	}
	for _, wantID := range []string{`id="job-1"`, `id="job-3"`, `id="job-4"`} {
		if !strings.Contains(gotTurn2, wantID) {
			t.Fatalf("续发跟进轮缺少 %s：%q", wantID, gotTurn2)
		}
	}
	waitCond(t, updates, "第二轮自然结束", func() bool { return view.Cancel == nil && turnCount.Load() == 2 })
	if len(view.Queue) != 0 {
		t.Fatalf("全程人类队列应保持为 0，got=%+v", view.Queue)
	}
}

func TestEnqueueToViewWithDeliveryMarksBackgroundOriginEvenWithNilMeta(t *testing.T) {
	a := &state.App{
		Views: map[string]*state.SessionView{},
		RT:    state.NewRuntime(state.RuntimeOptions{}),
	}
	tc := New(a, nil)
	v := &state.SessionView{Id: "s-origin"}
	tc.enqueueToViewWithDelivery(v, "non-human fallback", nil, false, nil)
	if len(v.Queue) != 1 || v.Queue[0].Origin != "background" {
		t.Fatalf("非人类入队即使 deliveryMeta==nil 也必须强制标记 Origin=background，got=%+v", v.Queue)
	}
	tc.EnqueueToView(v, "human message", nil)
	if len(v.Queue) != 2 || v.Queue[1].Origin != "" {
		t.Fatalf("人类正常排队项不应被误标为 background，got=%+v", v.Queue[1])
	}
}

func TestFinishReplyNotifiesSidebarDomainAndClearsRunningWithBgJob(t *testing.T) {
	mgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	mgr.SetSoftStopGrace(50 * time.Millisecond)
	t.Cleanup(mgr.CloseAll)

	cwd := t.TempDir()
	if _, err := mgr.Launch(bgjobs.LaunchRequest{
		SessionID:       "s-bg",
		ToolCallID:      "tc-bg",
		Kind:            bgjobs.KindCommand,
		Command:         "sleep 30",
		CWD:             cwd,
		TopLevelDeliver: true,
		Policy:          sandbox.Policy{Mode: sandbox.ModeFullAccess, WorkspaceRoot: cwd},
	}); err != nil {
		t.Fatalf("launch bg job: %v", err)
	}

	a := &state.App{
		CurrentID: "s-other",
		Sessions: []session.Summary{
			{ID: "s-bg", Title: "后台任务会话", MessageCount: 1},
			{ID: "s-other", Title: "当前查看会话", MessageCount: 1},
		},
		Views: map[string]*state.SessionView{
			"s-bg": {Id: "s-bg", Cancel: func() {}},
		},
		SessionList: sidebarsess.NewSessionListState(),
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{BgJobs: mgr},
		},
	}
	tc := New(a, sessionctl.New(a))

	beforeSidebarVer := a.Signals.Signal(kit.DomainSidebar).Peek()
	reply := &state.ChatMessage{Id: 1, Mine: false}
	tc.FinishReply(a.Views["s-bg"], reply, agent.TurnResult{
		Reply: llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopDone},
		Stop:  session.TurnStop{Reason: session.StopReasonDone},
	}, nil)

	if a.Views["s-bg"].Cancel != nil {
		t.Fatal("FinishReply 后 view.Cancel 必须置 nil")
	}
	if afterVer := a.Signals.Signal(kit.DomainSidebar).Peek(); afterVer <= beforeSidebarVer {
		t.Fatalf("FinishReply 与 PublishTurnFinished 必须推进 DomainSidebar 信号：before=%d after=%d", beforeSidebarVer, afterVer)
	}
	rollup := sidebarsess.SessionStatusRollup(a, nil, "s-bg")
	if rollup.RunningCount != 0 || rollup.ActiveRunCount != 0 || rollup.BackgroundCount != 1 || rollup.Mark != sidebarsess.GroupMarkDone {
		t.Fatalf("主回合结束后即使仍有后台进程，后台会话也必须退出 Running 并显示 Done，got=%+v", rollup)
	}
}
