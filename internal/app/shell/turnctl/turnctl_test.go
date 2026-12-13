package turnctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func newTestTurnController(t *testing.T) (*Controller, *state.App, *session.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Store: st})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:      rt,
		DataDir: dir,
		Views:   map[string]*state.SessionView{},
		History: []string{""},
	}
	sc := sessionctl.New(a)
	return New(a, sc), a, st
}

func TestQueueSteerOrderingAndMoveBounds(t *testing.T) {
	tc, _, _ := newTestTurnController(t)
	view := &state.SessionView{Id: "s-q"}

	tc.EnqueueToView(view, "normal-1", nil)
	tc.EnqueueToView(view, "normal-2", nil)
	tc.EnqueueSteeredToView(view, "steer-1", nil)

	if len(view.Queue) != 3 || !view.Queue[0].Steered || view.Queue[0].Text != "steer-1" {
		t.Fatalf("插话项必须落在队首且 Steered=true，实际=%+v", view.Queue)
	}
	// 普通项 Prepend 必须落在 Steered 段之后、原普通项之前。
	tc.PrependToQueue(view, session.QueueItem{Text: "normal-front"})
	if view.Queue[0].Text != "steer-1" || view.Queue[1].Text != "normal-front" || view.Queue[2].Text != "normal-1" {
		t.Fatalf("PrependToQueue 破坏了 Steered 前置不变量: %+v", view.Queue)
	}
	// 上移 normal-1 到 Steered 边界之后不能越过 steer-1。
	tc.MoveQueueItem(view, view.Queue[2].ID, -2)
	if view.Queue[0].Text != "steer-1" || view.Queue[1].Text != "normal-1" {
		t.Fatalf("普通项移动不应越过 Steered 段: %+v", view.Queue)
	}
}

func TestAdoptDraftPersistsPendingQueueAndReplacesHistory(t *testing.T) {
	tc, a, st := newTestTurnController(t)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{
		Queue: []session.QueueItem{
			{ID: "q-s", Text: "steer-msg", Steered: true},
			{ID: "q-n", Text: "normal-msg"},
		},
	}
	a.Draft = view

	tc.AdoptDraft(view, sum)
	a.RT.FlushDB()

	if a.CurrentID != sum.ID || a.RT.CurrentSessionID() != sum.ID || a.ActiveSessionID() != sum.ID || a.Views[sum.ID] != view || a.Draft != nil {
		t.Fatalf("AdoptDraft 未正确切换当前会话与视图: cur=%q draft=%v", a.CurrentID, a.Draft)
	}
	if a.History[0] != sum.ID {
		t.Fatalf("AdoptDraft 应将空白历史槽替换为正式会话 ID，got=%v", a.History)
	}
	persisted, err := st.ListQueue(context.Background(), sum.ID)
	if err != nil || len(persisted) != 2 || !persisted[0].Steered || persisted[1].Steered {
		t.Fatalf("AdoptDraft 应按 FIFO 将草稿队列写盘，got=%+v err=%v", persisted, err)
	}
}

func TestResolveTurnProjectConfigPureRuntime(t *testing.T) {
	dir := t.TempDir()
	plumeDir := filepath.Join(dir, ".plume")
	if err := os.MkdirAll(plumeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plumeDir, "config.json"), []byte(`{"permissionMode":"ask"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	retries := 3
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: state.RuntimeConfig{RetryPolicy: llm.RetryPolicy{Network: llm.RetryRule{Retries: &retries}}},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	eff, tightened, promptCfg, retrySrc := ResolveTurnProjectConfigWithTightened(
		rt, "s-cfg", "", dir, "demo-model", project.GlobalSnapshot{PermissionMode: project.PermAuto}, agent.PermissionAuto,
	)
	if eff != agent.PermissionAsk || !tightened {
		t.Fatalf("项目配置 ask 应收紧全局 auto，got eff=%q tightened=%v", eff, tightened)
	}
	if promptCfg.ModelName != "demo-model" || promptCfg.ScratchDir == "" {
		t.Fatalf("PromptConfig 应带上模型名与 scratch 目录: %+v", promptCfg)
	}
	if got := retrySrc().Network.Retries; got == nil || *got != 3 {
		t.Fatalf("重试策略源应读取 Runtime 只读配置快照，got=%+v", retrySrc())
	}
}

func TestAdoptDraftPlanModeNotClearedByDisposedOrReplacedDraft(t *testing.T) {
	tc, a, st := newTestTurnController(t)
	sum1, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sum2, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sum3, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// 1. 已丢弃旧草稿不得写入 PlanModeBySess，更不得关掉新草稿已开启的 PlanDraftMode。
	disposedDraft := &state.SessionView{Disposed: true}
	a.AgentRuntime.Workflow.PlanDraftMode = true
	if adopted := tc.adoptDraft(disposedDraft, sum1, true); adopted {
		t.Fatal("已丢弃的旧草稿 adoptDraft 应返回 false")
	}
	if a.AgentRuntime.Workflow.PlanModeBySess[sum1.ID] {
		t.Fatalf("已丢弃的旧草稿不得写入 PlanModeBySess[%s]", sum1.ID)
	}
	if !a.AgentRuntime.Workflow.PlanDraftMode {
		t.Fatal("已丢弃的旧草稿不得关闭新草稿的 PlanDraftMode")
	}

	// 2. 未丢弃但已被新草稿替换（a.Draft != view）：应写入该正式会话的 PlanModeBySess，但不得清掉新草稿的 PlanDraftMode。
	replacedOldDraft := &state.SessionView{}
	freshDraft := &state.SessionView{}
	a.Draft = freshDraft
	a.AgentRuntime.Workflow.PlanDraftMode = true
	if adopted := tc.adoptDraft(replacedOldDraft, sum2, true); !adopted {
		t.Fatal("未丢弃旧草稿 adoptDraft 应返回 true")
	}
	if !a.AgentRuntime.Workflow.PlanModeBySess[sum2.ID] {
		t.Fatalf("已接纳会话 %s 应继承计划模式", sum2.ID)
	}
	if !a.AgentRuntime.Workflow.PlanDraftMode {
		t.Fatal("旧草稿接纳时 a.Draft 已指向新草稿，不得关闭新草稿的 PlanDraftMode")
	}

	// 3. 当前活跃草稿成功接纳（a.Draft == view）：写入 PlanModeBySess 并清零 PlanDraftMode。
	a.Draft = freshDraft
	a.CurrentID = ""
	a.AgentRuntime.Workflow.PlanDraftMode = true
	if adopted := tc.adoptDraft(freshDraft, sum3, true); !adopted {
		t.Fatal("当前活跃草稿 adoptDraft 应返回 true")
	}
	if !a.AgentRuntime.Workflow.PlanModeBySess[sum3.ID] || a.AgentRuntime.Workflow.PlanDraftMode {
		t.Fatalf("活跃草稿成功接纳后应迁移计划模式到正式会话并清零草稿标记：bySess=%v draftMode=%v",
			a.AgentRuntime.Workflow.PlanModeBySess[sum3.ID], a.AgentRuntime.Workflow.PlanDraftMode)
	}
}

func TestSubmitQueueDBClosedWriterFeedbackAndNoPanic(t *testing.T) {
	// 1. UI 调度器存活且 DBWriter 已关闭：返回 false，经调度器投递错误 Toast，不直接跨线程写 PendingToasts 且不 panic。
	tc, a, _ := newTestTurnController(t)
	var dispatched []func()
	a.RT.BindDispatch(func(fn func()) {
		dispatched = append(dispatched, fn)
	})
	a.RT.Data.DBWriter.Close()

	ran := false
	if ok := tc.SubmitQueueDB(func() { ran = true }); ok {
		t.Fatal("DBWriter 已关闭时 SubmitQueueDB 必须返回 false")
	}
	if ran {
		t.Fatal("DBWriter 已关闭时不得执行被拒任务")
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("SubmitQueueDB 必须经 UI 调度器投递错误 Toast，而非直接写入 PendingToasts，got=%+v", a.PendingToasts)
	}
	if len(dispatched) != 1 {
		t.Fatalf("应向 UI 调度器投递 1 次错误 Toast 回调，got=%d", len(dispatched))
	}
	dispatched[0]()
	wantTitle := locales.AppQueueWriteFailedToast("queue writer closed")
	if len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" || a.PendingToasts[0].Title != wantTitle || !strings.Contains(a.PendingToasts[0].Title, "queue writer closed") {
		t.Fatalf("错误 Toast 异常：got=%+v wantTitle=%q", a.PendingToasts, wantTitle)
	}

	// 经具体队列写库入口调用在 DBWriter 已关闭时也不应 panic，并再次通过调度器投递反馈。
	tc.RemoveQueueItemDB("s-closed", "q-1")
	if len(dispatched) != 2 {
		t.Fatalf("RemoveQueueItemDB 拒写时应投递错误反馈，got=%d", len(dispatched))
	}

	// 2. UI 调度器未绑定且 DBWriter 已关闭：降级写日志、不 panic、不触碰 PendingToasts。
	tc2, a2, _ := newTestTurnController(t)
	a2.RT.Data.DBWriter.Close()
	ran2 := false
	if ok := tc2.SubmitQueueDB(func() { ran2 = true }); ok || ran2 {
		t.Fatalf("无调度器且 DBWriter 已关闭时应返回 false 且不执行任务：ok=%v ran=%v", ok, ran2)
	}
	if len(a2.PendingToasts) != 0 {
		t.Fatalf("无调度器时不得直接写 PendingToasts，got=%+v", a2.PendingToasts)
	}

	// 3. DBWriter 为 nil（极简无头单测）时保持同步内联执行并返回 true。
	a2.RT.Data.DBWriter = nil
	ran3 := false
	if ok := tc2.SubmitQueueDB(func() { ran3 = true }); !ok || !ran3 {
		t.Fatalf("DBWriter 为 nil 时应同步内联执行并返回 true：ok=%v ran=%v", ok, ran3)
	}
}
