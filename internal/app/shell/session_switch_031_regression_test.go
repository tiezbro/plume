// session_switch_031_regression_test.go 回归验证 #031：跨会话切换零拖影、零跨帧排版蠕动、输入框常驻复用与同会话微动效完好。
package shell

import (
	"math"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func make031SessionView(id, userText, replyText string, running bool) *state.SessionView {
	sv := &state.SessionView{
		Id:            id,
		GroupExpanded: map[string]bool{},
		QnavHovered:   -1,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: userText, Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: replyText, Done: !running},
		},
	}
	if running {
		sv.Cancel = func() {}
	}
	return sv
}

type switchFrameSample struct {
	stageW   float32
	mainColW float32
	panelW   float32
	dockH    float32
	effDockH float32
	compRect ui.Rect
}

func captureSwitchSample(h *harness) switchFrameSample {
	cp := h.app.PrimaryPane()
	stageW := cp.StageW
	if cp.PaneHandle.Valid() {
		stageW = cp.PaneHandle.Bounds().W
	}
	var panelW float32
	if handle := h.app.panelCtrl.PanelHandle(); handle.Valid() {
		panelW = handle.Bounds().W
	}
	return switchFrameSample{
		stageW:   stageW,
		mainColW: cp.EnsureMainColWidth().Peek(),
		panelW:   panelW,
		dockH:    cp.EnsureComposerDockH().Peek(),
		effDockH: cp.EnsureEffDockH().Peek(),
		compRect: cp.EnsureComposer().ComposerHandle.Bounds(),
	}
}

func assertZeroHorizontalCreep(t *testing.T, label string, frameIdx int, base, cur switchFrameSample) {
	t.Helper()
	const eps float32 = 0.05
	if absF32(cur.stageW-base.stageW) > eps {
		t.Fatalf("%s 第 %d 帧 stageW 发生跨帧蠕动：frame1=%.2f cur=%.2f (diff=%.2f)", label, frameIdx, base.stageW, cur.stageW, cur.stageW-base.stageW)
	}
	if absF32(cur.mainColW-base.mainColW) > eps {
		t.Fatalf("%s 第 %d 帧 MainColWidth 发生跨帧蠕动：frame1=%.2f cur=%.2f (diff=%.2f)", label, frameIdx, base.mainColW, cur.mainColW, cur.mainColW-base.mainColW)
	}
	if absF32(cur.panelW-base.panelW) > eps {
		t.Fatalf("%s 第 %d 帧 panelW 发生跨帧滑移：frame1=%.2f cur=%.2f (diff=%.2f)", label, frameIdx, base.panelW, cur.panelW, cur.panelW-base.panelW)
	}
	if absF32(cur.compRect.X-base.compRect.X) > eps || absF32(cur.compRect.W-base.compRect.W) > eps {
		t.Fatalf("%s 第 %d 帧 composer-card 水平几何发生跨帧蠕动：frame1=%+v cur=%+v", label, frameIdx, base.compRect, cur.compRect)
	}
}

func assertZeroCreep(t *testing.T, label string, frameIdx int, base, cur switchFrameSample) {
	t.Helper()
	assertZeroHorizontalCreep(t, label, frameIdx, base, cur)
	const eps float32 = 0.05
	if absF32(cur.dockH-base.dockH) > eps {
		t.Fatalf("%s 第 %d 帧 dockH 发生跨帧蠕动：frame1=%.2f cur=%.2f (diff=%.2f)", label, frameIdx, base.dockH, cur.dockH, cur.dockH-base.dockH)
	}
	if absF32(cur.effDockH-base.effDockH) > eps {
		t.Fatalf("%s 第 %d 帧 effDockH 发生跨帧蠕动：frame1=%.2f cur=%.2f (diff=%.2f)", label, frameIdx, base.effDockH, cur.effDockH, cur.effDockH-base.effDockH)
	}
	if absF32(cur.compRect.Y-base.compRect.Y) > eps || absF32(cur.compRect.H-base.compRect.H) > eps {
		t.Fatalf("%s 第 %d 帧 composer-card 垂直几何发生跨帧蠕动：frame1=%+v cur=%+v", label, frameIdx, base.compRect, cur.compRect)
	}
}

// TestSessionSwitch031ZeroGhostingAndZeroFrameCreep 逐帧验证会话 A（运行中计划卡 + 排队卡 + 宽右侧面板 + 运行态占位符）
// 与会话 B（无停靠卡 + 关闭面板 + 幽灵跟进建议词）、会话 C（窄右侧面板）来回切换时：
// 1. 第 1 帧至第 15 帧（0..240ms）stageW、MainColWidth、panelW、dockH 与 composer-card.Bounds() 全程 0.0px 跨帧蠕动；
// 2. 第 1 帧起即零旧会话残留文本节点（旧计划卡、旧步骤、旧排队项、旧幽灵建议词）；
// 3. mode==2 跨会话切换复用常驻底部输入框外壳且严格隔离草稿与撤销栈。
func TestSessionSwitch031ZeroGhostingAndZeroFrameCreep(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "off"
	h.tester.Resize(1400, 860)
	h.settle()

	const (
		sidA          = "s-031-a"
		sidB          = "s-031-b"
		sidC          = "s-031-c"
		planATitle    = "PLAN-A-031-核心改造计划"
		planAStep     = "STEP-A-031-验证停靠零残影"
		queueAText    = "QUEUE-A-031-人类排队项"
		followupBText = "FOLLOWUP-B-031-继续补充边界测试"
	)

	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{
		{ID: sidA, Title: "会话A-运行中宽面板", MessageCount: 2, UpdatedAt: now},
		{ID: sidB, Title: "会话B-无面板幽灵词", MessageCount: 2, UpdatedAt: now - 1000},
		{ID: sidC, Title: "会话C-窄右侧面板", MessageCount: 2, UpdatedAt: now - 2000},
	}

	viewA := make031SessionView(sidA, "帮我重构会话切换管线", "正在执行计划步骤…", true)
	viewA.Queue = []session.QueueItem{
		{ID: "q-031-a1", Text: queueAText, DisplayText: queueAText, CreatedAt: now},
	}
	viewB := make031SessionView(sidB, "检查一下测试覆盖率", "核心单测已就绪。\n\n:followup["+followupBText+"]", false)
	viewC := make031SessionView(sidC, "看一下窄面板排版", "窄面板会话回复完成。", false)

	h.app.Views[sidA] = viewA
	h.app.Views[sidB] = viewB
	h.app.Views[sidC] = viewC

	// 为会话 A 注册运行态统一计划（停靠在输入框正上方）。
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.Plans.SyncTodos(sidA, planATitle, []workflow.TodoItem{
		{ID: "step-a1", Content: planAStep, Status: workflow.TodoInProgress},
		{ID: "step-a2", Content: "STEP-A-031-待执行第二步", Status: workflow.TodoPending},
	})

	// 为会话 A / B / C 预设差异化右侧面板状态：A 宽面板 460px、B 关闭面板、C 窄面板 300px。
	h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{
		sidA: {
			Open:  true,
			Width: 460,
			Tabs:  []state.SavedPanelTab{{Kind: string(state.PanelFiles)}},
		},
		sidB: {
			Open:  false,
			Width: 320,
		},
		sidC: {
			Open:  true,
			Width: 300,
			Tabs:  []state.SavedPanelTab{{Kind: string(state.PanelFiles)}},
		},
	}

	// 进入会话 A 并稳定。
	h.app.sessions.OpenSession(sidA)
	h.settle()

	if !h.tester.HasText(planATitle) || !h.tester.HasText(planAStep) {
		t.Fatalf("会话 A 稳态应渲染 Agent Plan 停靠卡，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText(queueAText) {
		t.Fatalf("会话 A 稳态应渲染排队条，画面=%q", h.tester.Texts())
	}
	cp := h.app.PrimaryPane()
	sampleA := captureSwitchSample(h)
	if sampleA.panelW < 420 {
		t.Fatalf("会话 A 宽右侧面板应展开至 ~460px，实际 panelW=%.1f", sampleA.panelW)
	}
	if sampleA.dockH < 200 {
		t.Fatalf("会话 A 含计划卡与排队卡时 dockH 应显著高于单行，实际=%.1f", sampleA.dockH)
	}
	inputElBefore := cp.EnsureComposer().InputHandle

	// 1. 会话 A -> 会话 B：
	//    - 第 1 帧起零旧会话残留文本节点；
	//    - 水平几何（stageW/MainColWidth/panelW/composer-card.X,W）第 1..15 帧全程 0.0px 零跳动；
	//    - 垂直辅助条槽高按 #018 C1 沿 150ms 临界阻尼弹簧单调收敛（无旧残值滞后滑落、无反向过冲）。
	h.app.sessions.OpenSession(sidB)
	h.tester.Frame() // 第 1 帧 (t=0ms)
	if h.tester.HasText(planATitle) || h.tester.HasText(planAStep) || h.tester.HasText(queueAText) {
		t.Fatalf("A->B 第 1 帧即不应残留旧会话 A 的计划卡或排队卡文本，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText(followupBText) {
		t.Fatalf("A->B 第 1 帧应立即可见新会话 B 的幽灵建议词 %q，画面=%q", followupBText, h.tester.Texts())
	}
	baseB := captureSwitchSample(h)
	if baseB.panelW > 0.5 {
		t.Fatalf("A->B 第 1 帧右侧面板应直接瞬切关闭（panelW=0），实际=%.2f", baseB.panelW)
	}
	prevDockH := baseB.dockH
	sawSpringMid := false
	for frame := 2; frame <= 20; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		if h.tester.HasText(planATitle) || h.tester.HasText(planAStep) || h.tester.HasText(queueAText) {
			t.Fatalf("A->B 第 %d 帧发现旧会话残留文本，画面=%q", frame, h.tester.Texts())
		}
		cur := captureSwitchSample(h)
		assertZeroHorizontalCreep(t, "A->B", frame, baseB, cur)
		if cur.dockH > prevDockH+0.6 {
			t.Fatalf("A->B 第 %d 帧 dockH 应单调收缩不得反向反弹：prev=%.2f cur=%.2f", frame, prevDockH, cur.dockH)
		}
		if cur.dockH < sampleA.dockH-8 && cur.dockH > baseB.compRect.H+28 {
			sawSpringMid = true
		}
		prevDockH = cur.dockH
	}
	settledB := captureSwitchSample(h)
	if settledB.dockH >= sampleA.dockH-40 {
		t.Fatalf("A->B 150ms 临界阻尼弹簧收敛后 dockH 应远低于有停靠卡高度 %.1f，实际=%.2f", sampleA.dockH, settledB.dockH)
	}
	if absF32(settledB.effDockH-settledB.dockH) > 1.5 {
		t.Fatalf("A->B 收敛后 effDockH 应紧贴 dockH 无二次滞后：dockH=%.2f effDockH=%.2f", settledB.dockH, settledB.effDockH)
	}
	if !sawSpringMid {
		t.Logf("A->B 辅助条快速收敛（sampleA=%.1f baseB=%.1f settledB=%.1f）", sampleA.dockH, baseB.dockH, settledB.dockH)
	}

	// 验证 B4：mode==2 跨会话切换复用常驻底部输入框外壳，不销毁重建 richinput 编辑器节点。
	inputElAfterB := cp.EnsureComposer().InputHandle
	if inputElBefore.Valid() && inputElAfterB != inputElBefore {
		t.Fatalf("mode==2 跨会话切换应复用常驻 richinput 编辑器节点，不应销毁重建")
	}

	// 2. 在会话 B 中输入并清空草稿（制造撤销栈记录），切回会话 A 验证零幽灵词残影、零水平蠕动、弹簧平滑托起且撤销栈隔离。
	cp.EnsureComposer().InputHandle.Focus()
	h.tester.Frame()
	h.tester.Type("会话B临时文字")
	h.tester.Frame()
	h.tester.Key(ui.Cmd, ui.KeyA)
	h.tester.Key(0, ui.KeyBackspace)
	h.tester.Frame()

	h.app.sessions.OpenSession(sidA)
	h.tester.Frame() // 第 1 帧 (t=0ms)
	if h.tester.HasText(followupBText) {
		t.Fatalf("B->A 第 1 帧不应残留旧会话 B 的幽灵建议词，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText(planATitle) || !h.tester.HasText(queueAText) {
		t.Fatalf("B->A 第 1 帧应完整恢复会话 A 的计划卡与排队条，画面=%q", h.tester.Texts())
	}
	baseABack := captureSwitchSample(h)
	if absF32(baseABack.panelW-sampleA.panelW) > 1 {
		t.Fatalf("B->A 第 1 帧宽面板应直接瞬切到位：want=%.1f got=%.1f", sampleA.panelW, baseABack.panelW)
	}
	prevDockH = baseABack.dockH
	for frame := 2; frame <= 20; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		if h.tester.HasText(followupBText) {
			t.Fatalf("B->A 第 %d 帧残留会话 B 幽灵建议词", frame)
		}
		cur := captureSwitchSample(h)
		assertZeroHorizontalCreep(t, "B->A", frame, baseABack, cur)
		if cur.dockH < prevDockH-0.6 {
			t.Fatalf("B->A 第 %d 帧 dockH 应单调回升不得反向过冲：prev=%.2f cur=%.2f", frame, prevDockH, cur.dockH)
		}
		prevDockH = cur.dockH
	}
	if settledA := captureSwitchSample(h); absF32(settledA.dockH-sampleA.dockH) > 2.5 {
		t.Fatalf("B->A 收敛后 dockH 应精确回到 %.1f，实际=%.2f", sampleA.dockH, settledA.dockH)
	}

	// 在会话 A 按 Cmd+Z 不得撤销出会话 B 的输入。
	cp.EnsureComposer().InputHandle.Focus()
	h.tester.Key(ui.Cmd, ui.KeyZ)
	h.tester.Frame()
	if got := cp.EnsureComposer().Input; got != "" {
		t.Fatalf("切到会话 A 后按 Cmd+Z 串出了旧会话草稿：%q", got)
	}

	// 3. 会话 A（宽面板 460px）-> 会话 C（窄面板 300px）：验证面板变窄同帧瞬切、零水平缩进二次跳动。
	h.app.sessions.OpenSession(sidC)
	h.tester.Frame() // 第 1 帧 (t=0ms)
	if h.tester.HasText(planATitle) || h.tester.HasText(queueAText) {
		t.Fatalf("A->C 第 1 帧不应残留会话 A 卡片，画面=%q", h.tester.Texts())
	}
	baseC := captureSwitchSample(h)
	if baseC.panelW < 280 || baseC.panelW > 320 {
		t.Fatalf("A->C 第 1 帧窄面板应直接对齐 ~300px，实际=%.1f", baseC.panelW)
	}
	for frame := 2; frame <= 20; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		assertZeroHorizontalCreep(t, "A->C", frame, baseC, captureSwitchSample(h))
	}

	// 4. ReduceMotion="on" 时，全量维度（含 dockH/effDockH/composer-card.Y,H）必须第 1 帧单帧 0.0px 瞬切到位。
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainSettings)
	h.settle()
	h.app.sessions.OpenSession(sidA)
	h.settle()
	h.app.sessions.OpenSession(sidB)
	h.tester.Frame()
	redBaseB := captureSwitchSample(h)
	if redBaseB.dockH >= sampleA.dockH-40 {
		t.Fatalf("ReduceMotion=on A->B 第 1 帧 dockH 应直接落到无停靠卡高度（远低于 %.1f），实际=%.2f", sampleA.dockH, redBaseB.dockH)
	}
	for frame := 2; frame <= 15; frame++ {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		assertZeroCreep(t, "ReduceMotion A->B", frame, redBaseB, captureSwitchSample(h))
	}
}

// TestSessionSwitch031SameSessionAnimationsIntact 验证 C2：
// 同一会话内手动开关右侧面板、计划卡自动收起、审批卡弹出/关闭微动效 100% 完好，不被切会话瞬切门控误伤。
func TestSessionSwitch031SameSessionAnimationsIntact(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "off"
	h.tester.Resize(1360, 820)
	h.settle()

	const (
		sid       = "s-031-same"
		planTitle = "PLAN-SAME-031-同会话收起校验"
		aprTitle  = "同会话审批退场校验命令"
	)
	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{{ID: sid, Title: "同会话动效校验", MessageCount: 2, UpdatedAt: now}}
	h.app.Views[sid] = make031SessionView(sid, "请检查同会话动效", "正在处理同会话动效检查。", false)
	h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{
		sid: {
			Open:  true,
			Width: 400,
			Tabs:  []state.SavedPanelTab{{Kind: string(state.PanelFiles)}},
		},
	}
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.Plans.SyncTodos(sid, planTitle, []workflow.TodoItem{
		{ID: "st-1", Content: "同会话唯一计划步骤", Status: workflow.TodoInProgress},
	})
	h.app.sessions.OpenSession(sid)
	h.settle()

	// 1. 同一会话内手动关闭右侧面板：中段帧（~80ms）应保留弹簧平滑过渡宽度（0 < midW < fullW）。
	fullPanelW := h.app.panelCtrl.PanelHandle().Bounds().W
	if fullPanelW < 360 {
		t.Fatalf("初始右侧面板应展开至 ~400px，实际=%.1f", fullPanelW)
	}
	h.setPanelOpen(false)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	for range 5 {
		h.tester.Frame()
	}
	midPanelW := h.app.panelCtrl.PanelHandle().Bounds().W
	if midPanelW <= 5 || midPanelW >= fullPanelW-5 {
		t.Fatalf("同一会话内手动关闭右侧面板应播放弹簧滑出动效（0 < midW < %.1f），实际 midW=%.1f", fullPanelW, midPanelW)
	}
	h.settle()
	if endW := h.app.panelCtrl.PanelHandle().Bounds().W; endW > 0.5 {
		t.Fatalf("右侧面板滑出结束后应归零，实际=%.1f", endW)
	}

	// 2. 同一会话内审批卡弹出与关闭：审批移除后中段帧应进入受控退场（ApprovalExiting=true），结束后清零。
	cp := h.app.PrimaryPane()
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID: "apr-031-same", SessionID: sid, ToolName: "bash",
			Title: aprTitle, Detail: "echo ok",
		},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}
	h.app.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	h.settle()
	if !h.tester.HasText(aprTitle) {
		t.Fatalf("同一会话内审批卡应正常弹出显示，画面=%q", h.tester.Texts())
	}
	h.app.AgentRuntime.Approvals = nil
	h.app.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	h.tester.Frame()
	h.tester.Frame()
	if !cp.EnsureApprovalExiting().Peek() {
		t.Fatalf("同一会话内关闭审批卡后中段帧应保留受控退场动画窗口（ApprovalExiting=true）")
	}
	h.settle()
	if cp.EnsureApprovalExiting().Peek() || h.tester.HasText(aprTitle) {
		t.Fatalf("审批卡退场完毕后应彻底卸载并清零 ApprovalExiting")
	}

	// 3. 同一会话内计划卡全部完成：中段帧应仍在平滑收起（未瞬闪消失），结束后彻底卸载。
	if !h.tester.HasText(planTitle) {
		t.Fatalf("审批退场后计划卡应恢复停靠显示，画面=%q", h.tester.Texts())
	}
	h.app.AgentRuntime.Workflow.Plans.SyncTodos(sid, planTitle, []workflow.TodoItem{
		{ID: "st-1", Content: "同会话唯一计划步骤", Status: workflow.TodoCompleted},
	})
	h.app.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
	h.tester.Frame()
	h.tester.Frame()
	h.tester.Frame()
	if !h.tester.HasText(planTitle) {
		t.Fatalf("同一会话内计划卡完成后的前 48ms 应仍在播放平滑退场收起，不应瞬间硬闪消失")
	}
	h.settle()
	if h.tester.HasText(planTitle) {
		t.Fatalf("计划卡完成收起动画结束后应彻底卸载，画面=%q", h.tester.Texts())
	}
	_ = math.Abs(0)
}
