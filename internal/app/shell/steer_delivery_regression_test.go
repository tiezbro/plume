// steer_delivery_regression_test.go 端到端验证 P3-04：步骤边界插话、先落库推转录再撤排队条、插话气泡不切回合不进问题导航、冷启动洗白与禁拖。
package shell

import (
	"context"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	turnengine "plume/internal/plugin/engine"
)

type steerBoundaryModel struct {
	step1Entered chan struct{}
	step1Release chan struct{}
	stepCalls    atomic.Int32
}

func (m *steerBoundaryModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *steerBoundaryModel) StreamWithOptions(_ context.Context, history []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	n := m.stepCalls.Add(1)
	if n == 1 {
		close(m.step1Entered)
		<-m.step1Release
		if cb.OnText != nil {
			cb.OnText("第一步初步结论")
		}
		return llm.Message{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "第一步初步结论"}},
			StopReason: llm.StopDone,
		}, nil
	}
	if cb.OnText != nil {
		cb.OnText("已按插话调整")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "已按插话调整"}},
		StopReason: llm.StopDone,
	}, nil
}

func TestPhase3CSteerBoundaryPromotionTranscriptAndColdUnsteer(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	bm := &steerBoundaryModel{
		step1Entered: make(chan struct{}),
		step1Release: make(chan struct{}),
	}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return bm }

	h.sendByEnter("先分析整体架构")
	select {
	case <-bm.step1Entered:
	case <-time.After(3 * time.Second):
		t.Fatal("第 1 步未进入模型")
	}
	h.applyUntil("会话已建库", func() bool { return h.app.CurrentID != "" })
	sid := h.app.CurrentID
	view := h.app.Views[sid]

	// 运行中入队两条普通消息，把第二条点「插进这一轮」提升为 Steered，验证它排到队首且禁止拖动。
	h.app.turns.EnqueueToView(view, "后续普通任务", nil)
	h.app.turns.EnqueueToView(view, "请改用最简洁结论", nil)
	steerID := view.Queue[1].ID
	h.app.turns.PromoteQueueItemToSteer(view, steerID)
	if len(view.Queue) != 2 || !view.Queue[0].Steered || view.Queue[0].ID != steerID {
		t.Fatalf("PromoteQueueItemToSteer 应把目标项标为 Steered 并置顶：%+v", view.Queue)
	}
	// 尝试拖动 Steered 项应被忽略。
	h.app.turns.MoveQueueItem(view, steerID, 1)
	if view.Queue[0].ID != steerID {
		t.Fatalf("Steered 项不应允许移动：%+v", view.Queue)
	}

	// 放行第 1 步，模型在步骤边界消费 Steer 插话（同一轮内调用第 2 步），之后自动继续跑剩余普通队列项。
	close(bm.step1Release)
	h.applyUntil("等待插话与后续排队跑完", func() bool {
		return view.Cancel == nil && len(view.Queue) == 0 && bm.stepCalls.Load() >= 3
	})

	// 校验转录流：Steered 插话气泡不应切新回合（与首问同属 Turn 1）。
	items := chattranscript.BuildTranscriptItemsForView(view, false, false)
	steeredFound := false
	for _, it := range items {
		if it.Kind == state.ItemUser && it.Msg != nil && it.Msg.Steered {
			steeredFound = true
			if it.Turn != 1 {
				t.Fatalf("Steered 气泡应留在 Turn 1 不切新回合，got Turn=%d", it.Turn)
			}
		}
	}
	if !steeredFound {
		t.Fatalf("转录中应包含 Steered 插话气泡，messages=%d", len(view.Messages))
	}

	// 校验冷启动 UnsteerAll 洗白残留 Steered 项。
	ctx := context.Background()
	s2, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.PushSteered(ctx, s2.ID, session.QueueItem{ID: "stale-steer", Text: "崩溃前残留插话"}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UnsteerAll(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := h.store.ListQueue(ctx, s2.ID)
	if err != nil || len(rows) != 1 || rows[0].Steered {
		t.Fatalf("冷启动 UnsteerAll 应洗白残留 Steered 标记：rows=%+v err=%v", rows, err)
	}
}

func TestPhase3CSteerSingleFooterQueueInvariantAndLastNilResumeRow(t *testing.T) {
	// 1. 回合内含 Steered 插话：整回合唯一页脚、汇总统计、IsLastUser 归普通用户消息、运行中 lastTurn 不断链。
	base := time.Now().Add(-30 * time.Second)
	msgs := []*state.ChatMessage{
		{Id: 1, Seq: 0, Mine: true, Text: "原问题", Done: true, CreatedAt: base},
		{Id: 2, Seq: 1, Mine: false, Text: "前半段回复", Done: true, StartedAt: base.Add(time.Second), FinishedAt: base.Add(4 * time.Second), OutputTokens: 120},
		{Id: 3, Seq: 2, Mine: true, Steered: true, Text: "中途插话", Done: true, CreatedAt: base.Add(5 * time.Second)},
		{Id: 4, Seq: 3, Mine: false, Text: "最终总结回复", Done: true, StartedAt: base.Add(6 * time.Second), FinishedAt: base.Add(9 * time.Second), OutputTokens: 80},
	}
	items := chattranscript.BuildTranscriptItems(msgs, false, false)
	footerCount := 0
	var footerStats *state.TurnFooterStats
	lastUserID := -1
	for _, it := range items {
		if it.Kind == state.ItemUser && it.IsLastUser && it.Msg != nil {
			lastUserID = it.Msg.Id
		}
		if it.Kind == state.ItemReply && it.ShowActions {
			footerCount++
			footerStats = it.TurnStats
			if it.Msg.Id != 4 {
				t.Fatalf("唯一页脚应落在最终助手回复上，got msgID=%d", it.Msg.Id)
			}
		}
	}
	if footerCount != 1 {
		t.Fatalf("含 Steered 插话的同一回合只能有 1 个页脚，got=%d", footerCount)
	}
	if footerStats == nil || footerStats.RequestCount != 2 || footerStats.OutputTokens != 200 {
		t.Fatalf("回合页脚统计应跨插话汇总全部助手段，got=%+v", footerStats)
	}
	if lastUserID != 1 {
		t.Fatalf("IsLastUser 应落在最后一条普通用户消息上而非 Steered 插话，got=%d", lastUserID)
	}

	liveItems := chattranscript.BuildTranscriptItems(msgs, true, false)
	var liveTurnCount int
	for _, it := range liveItems {
		if it.HasTail || it.Kind == state.ItemTail {
			liveTurnCount = len(it.TurnMessages)
		}
	}
	if liveTurnCount != 2 {
		t.Fatalf("运行中末尾状态槽的 TurnMessages 应跨 Steered 插话汇总 2 条助手消息，got=%d", liveTurnCount)
	}

	// 2. prependToQueue 维护队首 [0, steeredCount) 不变量，且 persistQueueItem 回写不覆写 Steered。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	v := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Queue: []session.QueueItem{
			{ID: "st-1", Text: "插话 1", Steered: true},
			{ID: "nm-1", Text: "普通 1"},
		},
	}
	h.app.Views[s.ID] = v
	h.app.turns.PrependToQueue(v, session.QueueItem{ID: "nm-0", Text: "普通插首"})
	if len(v.Queue) != 3 || !v.Queue[0].Steered || v.Queue[0].ID != "st-1" || v.Queue[1].ID != "nm-0" || v.Queue[2].ID != "nm-1" {
		t.Fatalf("普通项插首必须落在 Steered 区之后，got=%+v", v.Queue)
	}
	// 模拟入队后在落盘回调回来前迅速被提升为 Steered，回调回写不得把 Steered 覆盖回 false。
	h.app.turns.EnqueueToView(v, "快提插话", nil)
	lastIdx := len(v.Queue) - 1
	v.Queue[lastIdx].Steered = true
	h.app.RT.FlushDB()
	h.settle()
	foundFast := false
	for _, it := range v.Queue {
		if it.Text == "快提插话" {
			foundFast = true
			if !it.Steered {
				t.Fatal("persistQueueItem 回写元数据不得覆写期间已置真的 Steered 标记")
			}
		}
	}
	if !foundFast {
		t.Fatal("快提插话项应留在队列中")
	}

	// 3. 末条是用户消息（last==nil）且带持久化 LastStop 时，真渲染必须绘制 ResumeRow 而非空白。
	h2 := newHarness(t)
	setproviders.SetGateway(&h2.app.App, &h2.app.settings.providers, testGateway)
	sStop, err := h2.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stopView := &state.SessionView{
		Id:            sStop.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 10, Seq: 0, Mine: true, Text: "首字前就中止的消息", Done: true, CreatedAt: time.Now()},
		},
		LastStop: &session.TurnStop{Reason: session.StopReasonAborted},
	}
	h2.app.Views[sStop.ID] = stopView
	h2.app.CurrentID = sStop.ID
	h2.notifyAll()
	h2.tester.Frame()
	if _, ok := h2.tester.Find(locales.ChatContinue()); !ok {
		t.Fatal("末条无助手回复（last==nil）但带 LastStop 时，真渲染必须显示 ResumeRow 的继续按钮")
	}
}

func TestPhase3CSteeredQueueClearedOnStopAndTurnEndNoDuplicateSend(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	blockCh := make(chan struct{})
	enteredCh := make(chan struct{})
	var callCount atomic.Int32
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &blockOnceModel{entered: enteredCh, release: blockCh, calls: &callCount}
	}

	// 启动一轮在途对话并在运行中提升一条队列项为 Steered（同步写入 DeliveryBus）。
	h.sendByEnter("开始执行长任务")
	<-enteredCh
	h.applyUntil("等待会话ID落库回写", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != ""
	})
	view := h.app.CurrentView()
	h.app.turns.EnqueueToView(view, "普通排队尾巴", nil)
	h.app.turns.EnqueueToView(view, "待插话消息", nil)
	steerID := view.Queue[len(view.Queue)-1].ID
	h.app.turns.PromoteQueueItemToSteer(view, steerID)
	if !view.Queue[0].Steered || view.Queue[0].ID != steerID {
		t.Fatalf("提升后插话项应位于队首且 Steered=true，got=%+v", view.Queue)
	}

	// 用户点击停止（走统一 stopSession）：应立即清 DeliveryBus、洗白 Steered 且保留该条在队首（用户意图优先）。
	h.app.turns.StopSession(view.Id)
	h.applyUntil("等待停止收尾", func() bool { return view.Cancel == nil })
	if len(view.Queue) != 2 || view.Queue[0].ID != steerID || view.Queue[0].Steered {
		t.Fatalf("用户停止后插话项应保队首并洗白 Steered，got=%+v", view.Queue)
	}
	if item, _, ok := h.app.RT.Agent.DeliveryBus().PeekSteered(view.Id); ok {
		t.Fatalf("停止后 DeliveryBus 不得残留幽灵 Steered 项，got=%+v", item)
	}

	// 验证轮末未消费的 Steered 项通过 unsteerSessionQueue(moveToTail=true) 洗白并回队尾，且 SQLite 与内存完全同序。
	view.Queue[0].Steered = true
	h.app.RT.Agent.DeliveryBus().PushSteered(view.Id, view.Queue[0])
	h.app.turns.SubmitQueueDB(func() {
		_ = h.store.PromoteQueueItem(context.Background(), view.Id, steerID, true)
	})
	h.app.turns.UnsteerSessionQueue(view, true)
	if view.Queue[len(view.Queue)-1].ID != steerID || view.Queue[len(view.Queue)-1].Steered {
		t.Fatalf("轮末未消费插话项应洗白并退回队尾，got=%+v", view.Queue)
	}
	if item, _, ok := h.app.RT.Agent.DeliveryBus().PeekSteered(view.Id); ok {
		t.Fatalf("轮末洗白后 DeliveryBus 必须为空，got=%+v", item)
	}
	h.app.RT.FlushDB()
	dbQueue, err := h.store.ListQueue(context.Background(), view.Id)
	if err != nil || len(dbQueue) != 2 || dbQueue[1].ID != steerID || dbQueue[1].Steered {
		t.Fatalf("SQLite 队列顺序必须与内存完全一致（steerID 移至队尾且洗白），got=%+v err=%v", dbQueue, err)
	}
}

type blockOnceModel struct {
	entered chan struct{}
	release chan struct{}
	calls   *atomic.Int32
}

func (m *blockOnceModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *blockOnceModel) StreamWithOptions(ctx context.Context, _ []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	if m.calls.Add(1) == 1 {
		close(m.entered)
		select {
		case <-ctx.Done():
			return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopAborted}, nil
		case <-m.release:
		}
	}
	if cb.OnText != nil {
		cb.OnText("ok")
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone}, nil
}

func TestPhase3CIdleCompactionHotCacheForkAndPreemptCancel(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = h.store.Append(ctx, s.ID, llm.Message{
			Role:       role,
			Content:    []llm.Content{{Type: "text", Text: strings.Repeat("空闲热缓存压缩测试上下文 ", 320)}},
			Timestamp:  now.Add(time.Duration(i-15) * time.Second).UnixMilli(),
			FinishedAt: now.Add(time.Duration(i-15) * time.Second).UnixMilli(),
		})
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载长会话", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	view := h.app.Views[s.ID]
	view.Messages[len(view.Messages)-1].FinishedAt = now.Add(-30 * time.Second)

	// 1. 正常空闲达到 ≥75% 有效输入阈值：经 DeliveryBus.OnIdle + AcquireIdleJob 与统一 TurnEngine 触发 L1 热缓存压缩。
	compactFor := func(mdl agent.Model) turnhost.CompactFn {
		eng := turnengine.NewDefaultHarnessEngine(h.app.RT.Agent, mdl, "stub", "stub", nil)
		return func(ctx context.Context, req turnhost.CompactExecRequest) (bool, session.CompactionRun, *session.ContextEstimate, error) {
			res, err := eng.CompactSession(ctx, turnengine.CompactRequest{
				SessionID: req.SessionID, WindowTokens: req.WindowTokens, Manual: req.Manual, IdleOnly: req.IdleOnly,
				Note: req.Note, LastReqAt: req.LastReqAt, AfterSeq: req.AfterSeq, RunID: req.RunID,
			})
			return res.Compacted, res.Run, res.Estimate, err
		}
	}
	scheduled := turnhost.ScheduleIdleCompaction(turnhost.IdleCompactDeps{
		App:          &h.app.App,
		View:         view,
		Agent:        h.app.RT.Agent,
		RunCompact:   compactFor(compactStubModel{}),
		WindowTokens: 32_000,
		UsedTokens:   26_000,
		Update:       h.app.RT.DispatchFn(),
	})
	if !scheduled {
		t.Fatal("满足热缓存与 75% 阈值时应成功调度空闲压缩")
	}
	h.applyUntil("等待空闲热缓存压缩落盘", func() bool {
		return len(view.CompactionRuns) > 0 && view.ContextEstimate != nil && view.ContextEstimate.Compacted
	})
	if view.CompactionRuns[0].Via != "fork" {
		t.Fatalf("空闲压缩必须走热缓存 L1 fork，got via=%q", view.CompactionRuns[0].Via)
	}

	// 2. 抢占取消：若空闲任务在途期间新轮 BeginTurn 抢占，取消 ctx 且绝不把过期结果写回视图。
	s2, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = h.store.Append(ctx, s2.ID, llm.Message{
			Role:      role,
			Content:   []llm.Content{{Type: "text", Text: strings.Repeat("抢占测试上下文 ", 320)}},
			Timestamp: now.Add(time.Duration(i-15) * time.Second).UnixMilli(),
		})
	}
	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载会话 s2", func() bool {
		v := h.app.Views[s2.ID]
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	v2 := h.app.Views[s2.ID]
	v2.Messages[len(v2.Messages)-1].FinishedAt = now.Add(-20 * time.Second)

	enteredIdle := make(chan struct{})
	releaseIdle := make(chan struct{})
	var idleCalls atomic.Int32
	idleModel := &blockOnceModel{entered: enteredIdle, release: releaseIdle, calls: &idleCalls}
	if !turnhost.ScheduleIdleCompaction(turnhost.IdleCompactDeps{
		App:          &h.app.App,
		View:         v2,
		Agent:        h.app.RT.Agent,
		RunCompact:   compactFor(idleModel),
		WindowTokens: 32_000,
		UsedTokens:   26_000,
		Update:       h.app.RT.DispatchFn(),
	}) {
		t.Fatal("s2 应调度空闲压缩")
	}
	<-enteredIdle
	// 模拟用户突然开口：BeginTurn 立即抢占取消在途空闲作业。
	endTurn := h.app.RT.Agent.DeliveryBus().BeginTurn(s2.ID)
	endTurn()
	close(releaseIdle)
	h.app.RT.WaitTurns()
	// 排空主线程待执行的 Update 队列，确保没有任何延迟回调脏写视图或 SQLite。
	for len(h.updates) > 0 {
		fn := <-h.updates
		fn()
	}
	if len(v2.CompactionRuns) != 0 {
		t.Fatalf("被新轮抢占取消的空闲压缩不得写入 CompactionRuns，got=%+v", v2.CompactionRuns)
	}
	if rec, cErr := h.store.Context(ctx, s2.ID); cErr != nil || len(rec.Compactions) != 0 {
		t.Fatalf("被抢占取消的空闲压缩不得写入 SQLite Compactions，got=%+v err=%v", rec.Compactions, cErr)
	}
}

type sendNowInterruptCaptureModel struct {
	step1Started chan struct{}
	mu           sync.Mutex
	calls        [][]llm.Message
}

func (m *sendNowInterruptCaptureModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *sendNowInterruptCaptureModel) StreamWithOptions(ctx context.Context, history []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	cp := make([]llm.Message, len(history))
	for i := range history {
		cp[i] = history[i]
		cp[i].Content = append([]llm.Content(nil), history[i].Content...)
	}
	m.mu.Lock()
	m.calls = append(m.calls, cp)
	callNum := len(m.calls)
	m.mu.Unlock()

	if callNum == 1 {
		if cb.OnText != nil {
			cb.OnText("分析到一半的半截回复")
		}
		close(m.step1Started)
		<-ctx.Done()
		return llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.Content{{Type: "text", Text: "分析到一半的半截回复"}},
		}, nil
	}
	if cb.OnText != nil {
		cb.OnText("已直接按新要求处理")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "已直接按新要求处理"}},
		StopReason: llm.StopDone,
	}, nil
}

func TestSendNowInterruptInjectsPrevAndRedirectContext(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()
	s1, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	view := h.app.Views[s1.ID]

	mdl := &sendNowInterruptCaptureModel{step1Started: make(chan struct{})}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return mdl }

	h.app.turns.SendMessageToView(view, false, "先做旧任务", nil, nil)
	<-mdl.step1Started
	// 运行中先排队一条「稍后发送」消息，再通过「现在就发」主动打断当前半截轮次。
	h.app.turns.EnqueueToView(view, "立刻改成新方案", nil)
	h.applyUntil("排队项就位", func() bool { return len(view.Queue) == 1 })
	h.app.turns.SendQueueItemNow(view, view.Queue[0].ID)
	h.applyUntil("等待新轮完成", func() bool {
		mdl.mu.Lock()
		n := len(mdl.calls)
		mdl.mu.Unlock()
		return n == 2 && view.Cancel == nil && len(view.Queue) == 0
	})

	mdl.mu.Lock()
	secondCall := mdl.calls[1]
	mdl.mu.Unlock()

	var sawPrevMarker, sawBefore, sawAfter bool
	for _, msg := range secondCall {
		if msg.Role == llm.RoleAssistant {
			for _, blk := range msg.Content {
				if blk.Text == delivery.InterruptedPrevReplyNoteText {
					sawPrevMarker = true
				}
			}
		}
		if msg.Role == llm.RoleUser {
			for _, blk := range msg.Content {
				if blk.Text == delivery.InterruptedBeforeNoteText {
					sawBefore = true
				}
				if blk.Text == delivery.InterruptedAfterNoteText {
					sawAfter = true
				}
			}
		}
	}
	if !sawPrevMarker || !sawBefore || !sawAfter {
		t.Fatalf("现在就发打断后的模型请求缺少前后上下文说明：prev=%v before=%v after=%v msgs=%+v",
			sawPrevMarker, sawBefore, sawAfter, secondCall)
	}

	stored, err := h.store.Messages(ctx, s1.ID)
	if err != nil || len(stored) < 3 {
		t.Fatalf("落库历史异常：len=%d err=%v", len(stored), err)
	}
	if stored[1].StopReason != llm.StopAborted {
		t.Fatalf("被打断的半截助手消息落盘应带 StopAborted，got=%q", stored[1].StopReason)
	}
	if strings.Contains(stored[2].Text(), delivery.InterruptedBeforeNoteText) {
		t.Fatalf("打断说明不得污染 SQLite 原始用户消息，got=%q", stored[2].Text())
	}
}

func TestIdleCompactionUsesPricingTierThreshold(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()
	s1, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = h.store.Append(ctx, s1.ID, llm.Message{
			Role:      role,
			Content:   []llm.Content{{Type: "text", Text: strings.Repeat("阶梯空闲预压测试上下文 ", 1200)}},
			Timestamp: now.Add(time.Duration(i-15) * time.Second).UnixMilli(),
		})
	}
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载阶梯模型会话", func() bool {
		v := h.app.Views[s1.ID]
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	view := h.app.Views[s1.ID]
	view.Messages[len(view.Messages)-1].FinishedAt = now.Add(-20 * time.Second)

	tierPricing := &llm.ModelPricing{
		Input: 3, Output: 15,
		Tiers: []llm.PricingTier{{AboveTokens: 200_000, Input: 6, Output: 22.5}},
	}
	// 无阶梯定价的 1M 模型在 140k 不触发空闲压缩；带 200k 分档的 1M 模型跨过 137.7k 分档水位应立即调度。
	if turnhost.ShouldScheduleIdleCompaction(1_000_000, 140_000, nil) {
		t.Fatal("无阶梯定价的 1M 窗口在 140k 不应触发空闲压缩")
	}
	if !turnhost.ShouldScheduleIdleCompaction(1_000_000, 140_000, tierPricing) {
		t.Fatal("带 200k 阶梯定价的 1M 窗口在 140k 应达到空闲热压缩水位")
	}
	eng := turnengine.NewDefaultHarnessEngine(h.app.RT.Agent, compactStubModel{}, "stub", "stub", tierPricing)
	scheduled := turnhost.ScheduleIdleCompaction(turnhost.IdleCompactDeps{
		App:   &h.app.App,
		View:  view,
		Agent: h.app.RT.Agent,
		RunCompact: func(ctx context.Context, req turnhost.CompactExecRequest) (bool, session.CompactionRun, *session.ContextEstimate, error) {
			res, err := eng.CompactSession(ctx, turnengine.CompactRequest{
				SessionID: req.SessionID, WindowTokens: req.WindowTokens, Manual: req.Manual, IdleOnly: req.IdleOnly,
				Note: req.Note, LastReqAt: req.LastReqAt, AfterSeq: req.AfterSeq, RunID: req.RunID,
			})
			return res.Compacted, res.Run, res.Estimate, err
		},
		WindowTokens: 1_000_000,
		UsedTokens:   140_000,
		Pricing:      tierPricing,
		Update:       h.app.RT.DispatchFn(),
	})
	if !scheduled {
		t.Fatal("1M 窗口 + 200k 分档模型在 140k 时应成功调度空闲热压缩")
	}
	h.applyUntil("等待阶梯空闲热缓存压缩落盘", func() bool {
		return len(view.CompactionRuns) > 0 && view.ContextEstimate != nil && view.ContextEstimate.Compacted
	})
}
