package turnctl

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/session"
)

func waitTurnsExited(t *testing.T, rt *state.Runtime) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		rt.WaitTurns()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("等待后台 turn 协程退出超时")
	}
}

func waitQueuedCallback(t *testing.T, updates chan func(), desc string) func() {
	t.Helper()
	select {
	case fn := <-updates:
		return fn
	case <-time.After(3 * time.Second):
		t.Fatalf("等待 UI 回调入队超时: %s", desc)
		return nil
	}
}

func TestFirstTurnStopBeforeDraftAdoptFinishesReplyAndAllowsFollowUp(t *testing.T) {
	runner := newMockEngineRunner()
	var runCalls atomic.Int32
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		runCalls.Add(1)
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "follow-up ok:" + req.Text})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

	view := &state.SessionView{}
	a.Draft = view
	a.CurrentID = ""

	var adoptedPanels []string
	tc.AdoptDraftPanel = func(newSessionID string) {
		adoptedPanels = append(adoptedPanels, newSessionID)
	}
	var finishedCount int
	tc.OnTurnFinished = func(sessionID, outcome string) {
		finishedCount++
	}

	if !tc.StartTurn(view, "首轮消息", nil, false, engModel) {
		t.Fatal("StartTurn 应成功启动首轮")
	}
	if len(view.Messages) != 2 || view.Cancel == nil {
		t.Fatalf("StartTurn 后应挂起回复与 Cancel，messages=%d cancelNil=%v", len(view.Messages), view.Cancel == nil)
	}
	firstReply := view.Messages[1]

	// 1. 截住草稿接管回调（此时新会话已落盘 SQLite，UI 尚未接管草稿）。
	adoptCB := waitQueuedCallback(t, updates, "首轮草稿接管回调")
	created, err := st.List(context.Background())
	if err != nil || len(created) != 1 {
		t.Fatalf("截住接管回调时 SQLite 应已有 1 条新建会话，got=%d err=%v", len(created), err)
	}

	// 2. 在接管前点击停止，并等待后台 turn 协程彻底退出。
	tc.StopCurrent()
	waitTurnsExited(t, a.RT)

	if runCalls.Load() != 0 {
		t.Fatalf("接管前停止后不得继续调用引擎，got runCalls=%d", runCalls.Load())
	}

	// 3. 放行先前暂存的接管回调及队列中剩余收尾回调。
	adoptCB()
	drainUpdates(updates)

	if view.Cancel != nil {
		t.Fatal("取消后放行接管回调，view.Cancel 必须已清空")
	}
	if !firstReply.Done || !firstReply.Stopped {
		t.Fatalf("首轮取消后回复必须完成并标记已停止，got done=%v stopped=%v", firstReply.Done, firstReply.Stopped)
	}
	if view.Id != "" || a.CurrentID != "" || a.Draft != view {
		t.Fatalf("接管前取消不应接管草稿会话，got view.Id=%q currentID=%q draftMatch=%v", view.Id, a.CurrentID, a.Draft == view)
	}
	if len(adoptedPanels) != 0 {
		t.Fatalf("已取消的接管回调不得过继草稿面板归属，got=%v", adoptedPanels)
	}
	if len(a.Sessions) != 0 {
		t.Fatalf("接管前取消不得在侧栏残留会话，got=%d", len(a.Sessions))
	}
	remaining, err := st.List(context.Background())
	if err != nil || len(remaining) != 0 {
		t.Fatalf("接管前取消必须删除新建空会话防止残留，got=%d err=%v", len(remaining), err)
	}
	if finishedCount != 0 {
		t.Fatalf("未绑定正式会话ID时不应误发正式会话 OnTurnFinished，got=%d", finishedCount)
	}

	// 4. 停止恢复后继续发送下一条消息，不得被当成排队消息，应正常接管并完成回复。
	if ok := tc.SendMessageToViewWithDelivery(view, false, "恢复后的第二条", nil, nil, commands.DeliverySteer, false); !ok {
		t.Fatal("停止恢复后发送下一条消息应被受理")
	}
	if len(view.Queue) != 0 {
		t.Fatalf("停止恢复后新发送不得被当成排队消息，got queue=%+v", view.Queue)
	}
	waitCond(t, updates, "恢复后新一轮正常接管并完成", func() bool {
		return view.Id != "" && view.Cancel == nil && runCalls.Load() == 1 && view.Messages[len(view.Messages)-1].Done
	})
	if len(adoptedPanels) != 1 || adoptedPanels[0] != view.Id {
		t.Fatalf("恢复后首轮应正确过继草稿面板到新会话 %q，got=%v", view.Id, adoptedPanels)
	}
	if a.CurrentID != view.Id || a.Views[view.Id] != view {
		t.Fatalf("恢复后首轮应绑定正式会话，cur=%q viewID=%q", a.CurrentID, view.Id)
	}
	if finishedCount != 1 {
		t.Fatalf("恢复后新一轮应仅触发 1 次 OnTurnFinished，got=%d", finishedCount)
	}
	if got, err := st.List(context.Background()); err != nil || len(got) != 1 || got[0].ID != view.Id {
		t.Fatalf("最终 SQLite 应只保留恢复后的 1 条正式会话，got=%+v err=%v", got, err)
	}
}

func TestFirstTurnStopBeforeDraftAdoptImmediateDispatchAndQueueRetention(t *testing.T) {
	runner := newMockEngineRunner()
	var (
		mu      sync.Mutex
		prompts []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		prompts = append(prompts, req.Text)
		mu.Unlock()
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "ok:" + req.Text})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

	view := &state.SessionView{}
	a.Draft = view
	a.CurrentID = ""

	var adoptedPanels []string
	tc.AdoptDraftPanel = func(newSessionID string) {
		adoptedPanels = append(adoptedPanels, newSessionID)
	}

	if !tc.StartTurn(view, "首轮消息", nil, false, engModel) {
		t.Fatal("StartTurn 应成功启动首轮")
	}
	firstReply := view.Messages[1]
	// 先截住真正的 CallUI 接管回调（EnqueueSteeredToView 会向 updates 投递 NotifyQueueChanged 空回调，须在其之后调用）。
	adoptCB := waitQueuedCallback(t, updates, "待即时拦截的草稿接管回调")
	if created, err := st.List(context.Background()); err != nil || len(created) != 1 {
		t.Fatalf("截住接管回调时 SQLite 应已有 1 条新建会话，got=%d err=%v", len(created), err)
	}
	// 草稿首轮尚未接管时用户在输入框发一条插话排队消息。
	tc.EnqueueSteeredToView(view, "草稿期插话排队消息", nil)
	if len(view.Queue) != 1 || !view.Queue[0].Steered {
		t.Fatalf("草稿期排队应先记为 Steered，got=%+v", view.Queue)
	}

	// 不等待后台协程唤醒，主线程停止后立刻消费队列里的 adoptCB，验证 CallUI 入口取消守卫与接管收尾。
	tc.StopCurrent()
	adoptCB()
	waitTurnsExited(t, a.RT)
	drainUpdates(updates)

	mu.Lock()
	callsAfterStop := len(prompts)
	mu.Unlock()
	if callsAfterStop != 0 {
		t.Fatalf("主线程立即消费已取消接管回调不得继续调用引擎，got=%d", callsAfterStop)
	}
	if view.Cancel != nil || !firstReply.Done || !firstReply.Stopped {
		t.Fatalf("停止后回复应完成并清空 Cancel，cancelNil=%v done=%v stopped=%v", view.Cancel == nil, firstReply.Done, firstReply.Stopped)
	}
	if view.Id != "" || a.CurrentID != "" || a.Draft != view || len(adoptedPanels) != 0 {
		t.Fatalf("已取消接管不得绑定会话或过继面板，view.Id=%q cur=%q panels=%v", view.Id, a.CurrentID, adoptedPanels)
	}
	if len(view.Queue) != 1 || view.Queue[0].Text != "草稿期插话排队消息" || view.Queue[0].Steered {
		t.Fatalf("接管前停止应保留原排队消息并洗白 Steered，got=%+v", view.Queue)
	}
	if got, err := st.List(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("接管前停止应清理新建空会话，got=%d err=%v", len(got), err)
	}

	// 停止恢复后手动续跑保留的草稿队首，确认消息不丢且可正常接管完成。
	if _, started := tc.PumpIdleQueueHead(view); !started {
		t.Fatal("恢复后应能直接拉起保留的草稿队列")
	}
	waitCond(t, updates, "保留队列续跑并完成接管", func() bool {
		mu.Lock()
		n := len(prompts)
		mu.Unlock()
		return view.Id != "" && view.Cancel == nil && n == 1 && len(view.Queue) == 0
	})
	if len(adoptedPanels) != 1 || adoptedPanels[0] != view.Id {
		t.Fatalf("续跑首轮应过继草稿面板到新会话 %q，got=%v", view.Id, adoptedPanels)
	}
}

func TestFirstTurnStopAfterDraftAdoptFinishesOnceAndKeepsSession(t *testing.T) {
	runner := newMockEngineRunner()
	var runCalls atomic.Int32
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		runCalls.Add(1)
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "second-turn:" + req.Text})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

	view := &state.SessionView{}
	a.Draft = view
	a.CurrentID = ""

	var adoptedPanels []string
	// 模拟取消恰好落在接管执行窗口内（adoptDraft 正在完成面板过继、尚未返回后台）。
	cancelInsideAdopt := true
	tc.AdoptDraftPanel = func(newSessionID string) {
		adoptedPanels = append(adoptedPanels, newSessionID)
		if cancelInsideAdopt && view.Cancel != nil {
			cancelInsideAdopt = false
			view.Cancel()
		}
	}
	var finished []string
	tc.OnTurnFinished = func(sessionID, outcome string) {
		finished = append(finished, sessionID+":"+outcome)
	}

	if !tc.StartTurn(view, "接管后取消首轮", nil, false, engModel) {
		t.Fatal("StartTurn 应成功启动首轮")
	}
	firstReply := view.Messages[1]

	// 放行接管回调（其内部触发取消），随后等待后台退出并消费收尾回调。
	adoptCB := waitQueuedCallback(t, updates, "首轮草稿接管回调")
	adoptCB()
	waitTurnsExited(t, a.RT)
	drainUpdates(updates)

	if runCalls.Load() != 0 {
		t.Fatalf("接管期间取消后不应继续执行引擎，got runCalls=%d", runCalls.Load())
	}
	if view.Id == "" || a.CurrentID != view.Id || a.Views[view.Id] != view || a.Draft != nil {
		t.Fatalf("已接管会话在取消后应保留归属，view.Id=%q cur=%q draftNil=%v", view.Id, a.CurrentID, a.Draft == nil)
	}
	if len(adoptedPanels) != 1 || adoptedPanels[0] != view.Id {
		t.Fatalf("面板归属应已过继到正式会话 %q，got=%v", view.Id, adoptedPanels)
	}
	if view.Cancel != nil || !firstReply.Done || !firstReply.Stopped {
		t.Fatalf("取消后回复应唯一收尾并清空 Cancel，cancelNil=%v done=%v stopped=%v", view.Cancel == nil, firstReply.Done, firstReply.Stopped)
	}
	if len(finished) != 1 || finished[0] != view.Id+":cancelled" {
		t.Fatalf("取消后本轮只能结束一次且标记 cancelled，got=%v", finished)
	}
	sessionsInDB, err := st.List(context.Background())
	if err != nil || len(sessionsInDB) != 1 || sessionsInDB[0].ID != view.Id {
		t.Fatalf("已归属 UI 的会话不得被删库，got=%+v err=%v", sessionsInDB, err)
	}

	// 停止恢复后在该正式会话中继续发送，应直接进入下一轮并正常完成。
	if ok := tc.SendMessageToViewWithDelivery(view, false, "同一会话续发", nil, nil, commands.DeliverySteer, false); !ok {
		t.Fatal("已接管会话取消恢复后应能继续发送")
	}
	if len(view.Queue) != 0 {
		t.Fatalf("停止恢复后的续发不得被当成排队消息，got queue=%+v", view.Queue)
	}
	waitCond(t, updates, "续发轮完成", func() bool {
		return view.Cancel == nil && runCalls.Load() == 1 && view.Messages[len(view.Messages)-1].Done
	})
	if len(finished) != 2 || finished[1] != view.Id+":completed" {
		t.Fatalf("续发轮应正常完成一次，got=%v", finished)
	}
}

func TestFirstTurnAdoptTimeoutFailsCleanlyWithoutRunningTools(t *testing.T) {
	runner := newMockEngineRunner()
	var runCalls atomic.Int32
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		runCalls.Add(1)
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "recovered:" + req.Text})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	tc.draftAdoptTimeout = 40 * time.Millisecond

	view := &state.SessionView{
		Queue: []session.QueueItem{
			{ID: "q-timeout", Text: "超时前排队的草稿消息"},
		},
	}
	a.Draft = view
	a.CurrentID = ""

	var adoptedPanels []string
	tc.AdoptDraftPanel = func(newSessionID string) {
		adoptedPanels = append(adoptedPanels, newSessionID)
	}

	if !tc.StartTurn(view, "超时首轮", nil, false, engModel) {
		t.Fatal("StartTurn 应成功启动首轮")
	}
	firstReply := view.Messages[1]

	// 扣住接管回调不放行，等待接管超时并由后台自动中止与退出。
	staleAdoptCB := waitQueuedCallback(t, updates, "待超时的草稿接管回调")
	waitTurnsExited(t, a.RT)

	if runCalls.Load() != 0 {
		t.Fatalf("接管超时绝不能当成接管成功继续调用引擎/工具，got runCalls=%d", runCalls.Load())
	}

	// 迟到放行旧接管回调及收尾回调：旧接管必须彻底失效，回复报错收尾并清理空会话。
	staleAdoptCB()
	drainUpdates(updates)

	if view.Cancel != nil {
		t.Fatal("接管超时收尾后 view.Cancel 必须已清空")
	}
	if !firstReply.Done || firstReply.Failed == "" || !strings.Contains(firstReply.Failed, context.DeadlineExceeded.Error()) {
		t.Fatalf("接管超时应以超时错误结束回复，got done=%v failed=%q", firstReply.Done, firstReply.Failed)
	}
	if view.Id != "" || a.CurrentID != "" || a.Draft != view || len(adoptedPanels) != 0 {
		t.Fatalf("超时失效的接管回调不得修改草稿与面板归属，view.Id=%q cur=%q panels=%v", view.Id, a.CurrentID, adoptedPanels)
	}
	if len(view.Queue) != 1 || view.Queue[0].ID != "q-timeout" {
		t.Fatalf("接管超时不得丢失草稿原排队消息，got=%+v", view.Queue)
	}
	if got, err := st.List(context.Background()); err != nil || len(got) != 0 {
		t.Fatalf("接管超时必须清理新建空会话，got=%d err=%v", len(got), err)
	}

	// 放宽超时后再次发送，确认保留队首与新消息按序执行、正常接管且零丢消息。
	tc.draftAdoptTimeout = 2 * time.Second
	if ok := tc.SendMessageToViewWithDelivery(view, false, "恢复发送", nil, nil, commands.DeliverySteer, false); !ok {
		t.Fatal("超时收尾后应可继续发送")
	}
	waitCond(t, updates, "恢复发送与保留队列正常接管完成", func() bool {
		return view.Id != "" && view.Cancel == nil && runCalls.Load() == 2 && len(view.Queue) == 0 && view.Messages[len(view.Messages)-1].Done
	})
	if len(adoptedPanels) != 1 || adoptedPanels[0] != view.Id {
		t.Fatalf("恢复发送应正常过继草稿面板，got=%v want=%q", adoptedPanels, view.Id)
	}
}

func TestFirstTurnInvalidatedAdoptDoesNotMutateReplacedOrDisposedDraft(t *testing.T) {
	t.Run("replaced_draft_canceled_before_adopt", func(t *testing.T) {
		runner := newMockEngineRunner()
		var runCalls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			runCalls.Add(1)
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

		oldDraft := &state.SessionView{}
		a.Draft = oldDraft
		a.CurrentID = ""
		a.AgentRuntime.Workflow.PlanDraftMode = true

		var adoptedPanels []string
		tc.AdoptDraftPanel = func(newSessionID string) {
			adoptedPanels = append(adoptedPanels, newSessionID)
		}

		if !tc.StartTurn(oldDraft, "旧草稿首轮", nil, false, engModel) {
			t.Fatal("旧草稿 StartTurn 应成功")
		}
		oldReply := oldDraft.Messages[1]
		adoptCB := waitQueuedCallback(t, updates, "旧草稿接管回调")

		// 在旧接管回调执行前，原草稿已被新草稿替换且旧草稿被停止。
		freshDraft := &state.SessionView{}
		a.Draft = freshDraft
		a.AgentRuntime.Workflow.PlanDraftMode = true
		oldDraft.Cancel()
		waitTurnsExited(t, a.RT)

		adoptCB()
		drainUpdates(updates)

		if runCalls.Load() != 0 {
			t.Fatalf("取消后的旧草稿不得继续调用引擎，got=%d", runCalls.Load())
		}
		if a.Draft != freshDraft || !a.AgentRuntime.Workflow.PlanDraftMode || a.CurrentID != "" || len(adoptedPanels) != 0 {
			t.Fatalf("已失效接管不得改变新草稿与面板归属：draftSame=%v planDraft=%v cur=%q panels=%v",
				a.Draft == freshDraft, a.AgentRuntime.Workflow.PlanDraftMode, a.CurrentID, adoptedPanels)
		}
		if oldDraft.Cancel != nil || !oldReply.Done || !oldReply.Stopped {
			t.Fatalf("旧草稿应完成取消收尾，cancelNil=%v done=%v stopped=%v", oldDraft.Cancel == nil, oldReply.Done, oldReply.Stopped)
		}
		if got, err := st.List(context.Background()); err != nil || len(got) != 0 {
			t.Fatalf("失效接管不得残留空会话，got=%d err=%v", len(got), err)
		}
	})

	t.Run("disposed_draft_rejected_by_adopt_stops_turn_and_cleans_db", func(t *testing.T) {
		runner := newMockEngineRunner()
		var runCalls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			runCalls.Add(1)
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

		oldDraft := &state.SessionView{}
		a.Draft = oldDraft
		a.CurrentID = ""
		a.AgentRuntime.Workflow.PlanDraftMode = true

		var adoptedPanels []string
		tc.AdoptDraftPanel = func(newSessionID string) {
			adoptedPanels = append(adoptedPanels, newSessionID)
		}

		if !tc.StartTurn(oldDraft, "即将弃置的草稿", nil, false, engModel) {
			t.Fatal("StartTurn 应成功")
		}
		oldReply := oldDraft.Messages[1]
		adoptCB := waitQueuedCallback(t, updates, "已释放草稿接管回调")

		// 模拟草稿视图已 Disposed（但未先触发 ctx 取消），验证 adoptDraft 返回 false 时的兜底中止与删库。
		freshDraft := &state.SessionView{}
		oldDraft.Disposed = true
		a.Draft = freshDraft
		a.AgentRuntime.Workflow.PlanDraftMode = true

		adoptCB()
		waitTurnsExited(t, a.RT)
		drainUpdates(updates)

		if runCalls.Load() != 0 {
			t.Fatalf("adoptDraft 返回 false 后绝不得进入引擎调用，got=%d", runCalls.Load())
		}
		if oldDraft.Id != "" || oldDraft.Cancel != nil || !oldReply.Done || !oldReply.Stopped {
			t.Fatalf("已释放草稿被拒接管后须收尾，id=%q cancelNil=%v done=%v stopped=%v",
				oldDraft.Id, oldDraft.Cancel == nil, oldReply.Done, oldReply.Stopped)
		}
		if a.Draft != freshDraft || !a.AgentRuntime.Workflow.PlanDraftMode || len(adoptedPanels) != 0 {
			t.Fatalf("已释放草稿被拒接管不得影响新草稿与面板，draftSame=%v planDraft=%v panels=%v",
				a.Draft == freshDraft, a.AgentRuntime.Workflow.PlanDraftMode, adoptedPanels)
		}
		if got, err := st.List(context.Background()); err != nil || len(got) != 0 {
			t.Fatalf("已释放草稿被拒接管后应删除空会话，got=%d err=%v", len(got), err)
		}
	})

	t.Run("replaced_live_draft_preserves_queue_without_stealing_new_draft_panel", func(t *testing.T) {
		runner := newMockEngineRunner()
		var runCalls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			runCalls.Add(1)
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "ok:" + req.Text})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

		oldDraft := &state.SessionView{
			Queue: []session.QueueItem{
				{ID: "q-keep", Text: "旧草稿原排队消息"},
			},
		}
		a.Draft = oldDraft
		a.CurrentID = ""
		a.AgentRuntime.Workflow.PlanDraftMode = true

		var adoptedPanels []string
		tc.AdoptDraftPanel = func(newSessionID string) {
			adoptedPanels = append(adoptedPanels, newSessionID)
		}

		if !tc.StartTurn(oldDraft, "后台旧草稿首轮", nil, false, engModel) {
			t.Fatal("StartTurn 应成功")
		}
		adoptCB := waitQueuedCallback(t, updates, "被替换存活草稿接管回调")

		freshDraft := &state.SessionView{}
		a.Draft = freshDraft
		a.AgentRuntime.Workflow.PlanDraftMode = true

		adoptCB()
		waitCond(t, updates, "旧草稿完成首轮并续跑原排队消息", func() bool {
			return oldDraft.Id != "" && oldDraft.Cancel == nil && runCalls.Load() == 2 && len(oldDraft.Queue) == 0
		})
		a.RT.FlushDB()

		if a.Draft != freshDraft || !a.AgentRuntime.Workflow.PlanDraftMode || a.CurrentID != "" || len(adoptedPanels) != 0 {
			t.Fatalf("被替换旧草稿转正不得改变新草稿或抢占新草稿面板，draftSame=%v planDraft=%v cur=%q panels=%v",
				a.Draft == freshDraft, a.AgentRuntime.Workflow.PlanDraftMode, a.CurrentID, adoptedPanels)
		}
		if a.Views[oldDraft.Id] != oldDraft || !a.AgentRuntime.Workflow.PlanModeBySess[oldDraft.Id] {
			t.Fatalf("旧草稿应独立挂入 Views 并保留自身计划模式，id=%q plan=%v", oldDraft.Id, a.AgentRuntime.Workflow.PlanModeBySess[oldDraft.Id])
		}
		if got, err := st.List(context.Background()); err != nil || len(got) != 1 || got[0].ID != oldDraft.Id {
			t.Fatalf("旧草稿应落盘为 1 条正式会话，got=%+v err=%v", got, err)
		}
	})
}

func TestFirstTurnNormalAdoptMigratesPanelBeforeEngineRuns(t *testing.T) {
	runner := newMockEngineRunner()
	var (
		mu              sync.Mutex
		adoptedPanels   []string
		panelReadyAtRun bool
		runSessionIDs   []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		runSessionIDs = append(runSessionIDs, req.SessionID)
		if len(runSessionIDs) == 1 {
			panelReadyAtRun = len(adoptedPanels) == 1 && adoptedPanels[0] == req.SessionID
		}
		mu.Unlock()
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "reply:" + req.Text})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)

	view := &state.SessionView{
		Queue: []session.QueueItem{
			{ID: "q-first", Text: "草稿期排队的第二句"},
		},
	}
	a.Draft = view
	a.CurrentID = ""
	tc.AdoptDraftPanel = func(newSessionID string) {
		mu.Lock()
		adoptedPanels = append(adoptedPanels, newSessionID)
		mu.Unlock()
	}

	if !tc.StartTurn(view, "正常首轮", nil, false, engModel) {
		t.Fatal("正常首轮 StartTurn 应成功")
	}
	waitCond(t, updates, "正常首轮及排队续发全部完成", func() bool {
		mu.Lock()
		n := len(runSessionIDs)
		mu.Unlock()
		return view.Id != "" && view.Cancel == nil && n == 2 && len(view.Queue) == 0
	})
	a.RT.FlushDB()

	mu.Lock()
	ready := panelReadyAtRun
	ids := append([]string(nil), runSessionIDs...)
	panels := append([]string(nil), adoptedPanels...)
	mu.Unlock()

	if !ready {
		t.Fatalf("首轮进入引擎调用工具前必须先完成正式会话面板过继，panels=%v runSessionIDs=%v", panels, ids)
	}
	if a.CurrentID != view.Id || a.History[0] != view.Id || a.Draft != nil {
		t.Fatalf("正常接管后应绑定活跃会话并替换历史槽，cur=%q history=%v draftNil=%v", a.CurrentID, a.History, a.Draft == nil)
	}
	if got, err := st.List(context.Background()); err != nil || len(got) != 1 || got[0].ID != view.Id {
		t.Fatalf("正常首轮完成后应保留唯一正式会话，got=%+v err=%v", got, err)
	}
}
