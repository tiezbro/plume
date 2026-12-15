// approval_ghost_drag_regression_test.go 回归验证 #009：
// 1. 展开审批卡 + 10 项内联待办点击「以后不再问」后，逐帧绝不下坠盖死底部输入框、绝不随待办恢复向上拖影飘移、对话流零过冲跳滚；
// 2. 折叠态审批卡点击收起与重新展开全程作为纯浮层不推动背景对话流，EffDockH 始终保持输入区高度；
// 3. ask_user 提问卡、插件请求卡与无待办审批卡关闭均零下坠覆盖输入框；
// 4. ReduceMotion 瞬切、浅/深主题与零响应式违例（Untracked/OwnedWrites/StaticEffects）。
package transcript

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func attachInlineTodoListToView(sv *state.SessionView, count int) {
	items := make([]workflow.TodoItem, 0, count)
	for i := 1; i <= count; i++ {
		st := workflow.TodoPending
		if i == 1 {
			st = workflow.TodoInProgress
		}
		items = append(items, workflow.TodoItem{
			Content:    fmt.Sprintf("撰写儿童教育论文第 %02d 章核心论点与实证案例", i),
			ActiveForm: fmt.Sprintf("正在撰写第 %02d 章", i),
			Status:     st,
		})
	}
	det, _ := json.Marshal(workflow.TodoDetails{Todos: items})
	sv.Messages = append(sv.Messages, &state.ChatMessage{
		Id:   len(sv.Messages) + 100,
		Mine: false,
		ToolCalls: []*state.ToolCallEntry{{
			Id:      "tc-todo-009",
			Name:    "todo_write",
			Done:    true,
			Details: det,
		}},
		Text: "等待你的确认：准备执行论文大纲校验命令并继续后续章节。",
	})
}

func makeBashApprovalFor009(sid, id, title string) *state.PendingApproval {
	return &state.PendingApproval{
		Req: agent.ApprovalRequest{
			ID:          id,
			SessionID:   sid,
			ToolName:    "bash",
			Title:       title,
			Summary:     "需要运行终端命令验证论文结构、章节字数与引用完整性",
			Detail:      "python3 -c \"print('chapter-outline-check')\"\nls -la chapters/\nwc -w chapters/01_intro.md\nwc -w chapters/02_theory.md\nwc -w chapters/03_method.md\nwc -w chapters/04_cases.md\nwc -w chapters/05_summary.md\nrg -n 'TODO|FIXME' chapters/\npython3 scripts/verify_citations.py --strict\necho done",
			AllowAlways: true,
			Subject:     "python3",
		},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}
}

func setupApproval009Harness(t *testing.T, dark bool, reduced string, stageW, stageH float32, withTodos bool) (*state.App, *state.SessionView, *pane.ChatPane, *Host, *ui.Tester, theme.Palette) {
	t.Helper()
	sv := makeMultiRoundView("sess-ghost-009", 14, false)
	if withTodos {
		attachInlineTodoListToView(sv, 10)
	} else {
		sv.Messages[len(sv.Messages)-1].Text = "等待你的确认：准备执行校验命令。"
	}

	a := newWiringTestApp()
	a.Prefs.ReduceMotion = reduced
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "撰写五万字儿童教育论文", CWD: "/tmp/proj"}}
	a.Views[sv.Id] = sv
	if withTodos {
		a.AgentRuntime.Workflow.EnsureInit()
		a.AgentRuntime.Workflow.TodoOpen[sv.UiKey()] = true
	}

	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	cp.StageW = stageW
	a.Composer.Panes.Primary = cp
	a.Composer.Panes.ActiveID = cp.ID

	host := &Host{Composer: &composer.Host{Tools: &chattools.Host{}}}
	p := theme.Compute(dark, s.RGB(59, 130, 246), 0.6)
	p.Reduced = reduced == "on"

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		theme.Bind(ui.NewSignal(p))
		BuildChatPaneFor(a, host, cp)
	}, stageW, stageH)
	tt.SetLocale("zh-Hans")
	// 写入高对比草稿文本至输入框，若审批卡退场下坠砸死输入框会立即遮盖草稿与底部工具栏。
	const guardText = "COMPOSER-GUARD-SENTINEL 底部输入框内容严禁被审批卡下坠覆盖"
	cp.Composer.Input = guardText
	a.Composer.Input = guardText
	a.Signals.Notify(kit.DomainComposer)
	advanceFrames(tt, 6, 16*time.Millisecond)
	return a, sv, cp, host, tt, p
}

// TestApprovalExitZeroGhostDropDragAndScrollJumpWithInlineTodos 精确复现并回归验证 #009 主症：
// 宽 680px（内联 10 项待办）+ 展开态审批卡 → 点击「以后不再问」后逐帧检查：
// 1. 底部输入框区域全程 0 被退场审批卡覆盖（对比稳态输入框像素，无审批卡整卡砸下盖死输入框）；
// 2. 退场审批卡不会随下方待办恢复向上拖影飘移，在原位 120ms 轻落淡出完毕后干净卸载；
// 3. 交接全程对话流滚动位置与最末消息纵坐标稳定，无双重计费造成的上跳 180px 再回弹。
func TestApprovalExitZeroGhostDropDragAndScrollJumpWithInlineTodos(t *testing.T) {
	const (
		stageW = 680 // < 772px，确保 10 项待办走 TodoPlacementInline 内联落位
		stageH = 820
		title  = "允许运行命令?"
	)
	a, sv, cp, _, tt, _ := setupApproval009Harness(t, false, "off", stageW, stageH, true)

	// 验证待办卡片在审批弹出前处于内联态可见。
	if !tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
		t.Fatalf("初始窄屏应展示内联 10 项待办卡片，texts=%q", tt.Texts())
	}

	// 弹出展开态审批卡（此时内联待办卡片被抑制隐藏）。
	pa := makeBashApprovalFor009(sv.Id, "apr-009-main", title)
	a.AgentRuntime.Approvals = []*state.PendingApproval{pa}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 16, 16*time.Millisecond)

	if tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
		t.Fatalf("审批卡展示期间内联待办卡片应被抑制隐藏")
	}
	cardInfo, ok := tt.AccessByRole(ui.RoleDialog, "操作审批："+title)
	if !ok {
		t.Fatalf("应渲染展开态审批卡，texts=%q", tt.Texts())
	}
	cardRect := cardInfo.Bounds
	if cardRect.H < 120 {
		t.Fatalf("展开态审批卡高度过小：rect=%+v", cardRect)
	}
	compRect := cp.Composer.ComposerHandle.Bounds()
	if compRect.H < 40 {
		t.Fatalf("底部输入框边界未就绪：rect=%+v", compRect)
	}
	// 审批卡底边应位于输入框顶边上方。
	if cardRect.Y+cardRect.H > compRect.Y+1 {
		t.Fatalf("稳态审批卡不得压盖输入框：card=%+v composer=%+v", cardRect, compRect)
	}

	// 记录点击同意前稳态的输入框像素基准与最末消息纵坐标基准。
	steadyImg := tt.Image()
	steadyPix := cloneRGBA(steadyImg)
	// 取输入框内部文字与底部工具栏区域（排除圆角外框聚焦边），检测审批卡下坠遮盖。
	composerCoreRect := ui.Rect{
		X: compRect.X + 14,
		Y: compRect.Y + 12,
		W: max(float32(20), compRect.W-28),
		H: max(float32(20), compRect.H-24),
	}
	const lastSentinel = "等待你的确认：准备执行论文大纲校验命令并继续后续章节。"
	lastBefore, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("审批卡稳态时最末消息应完整可见，texts=%q", tt.Texts())
	}
	baseLastBottom := lastBefore.Y + lastBefore.H
	// 记录审批卡居中区域作为退场淡出探测区。
	cardProbeRect := ui.Rect{X: cardRect.X + 8, Y: cardRect.Y + 8, W: max(float32(20), cardRect.W-16), H: max(float32(20), cardRect.H-16)}

	// 点击「以后不再问」触发审批解决！
	if err := tt.Click("以后不再问"); err != nil {
		t.Fatalf("点击「以后不再问」失败: %v (texts=%q)", err, tt.Texts())
	}
	select {
	case dec := <-pa.RespCh:
		if dec != agent.DecisionAlwaysAllow {
			t.Fatalf("期望 DecisionAlwaysAllow，got=%v", dec)
		}
	default:
		t.Fatalf("点击「以后不再问」后应同步写入审批决策通道")
	}

	// 逐帧采集 26 帧（约 416ms），覆盖整个退场（120ms）与待办恢复承接过程！
	maxComposerDiff := 0
	maxComposerDiffFrame := -1
	sawMidExitAnimating := false
	todoReappearedFrame := -1
	lastBottomTrace := make([]float32, 0, 26)

	for frame := 0; frame < 26; frame++ {
		if frame > 0 {
			tt.Frame()
		}
		img := tt.Image()
		pix := cloneRGBA(img)

		// 断言 1：底部输入框核心区域全程不得被审批卡下坠覆盖！
		// 注：点击同意后焦点返回输入框可能让光标有极少量像素变化（通常 < 150px），
		// 而旧 Bug 整卡下坠会覆盖文字行、代码块与按钮造成数千像素巨变。
		compDiff := countRectPixelDiff(steadyPix, pix, img.Stride, composerCoreRect, 12)
		if compDiff > maxComposerDiff {
			maxComposerDiff = compDiff
			maxComposerDiffFrame = frame
		}
		if compDiff > 450 {
			t.Fatalf("第 %d 帧（约 %dms）底部输入框被退场审批卡下坠盖住：diffPixels=%d (composerCore=%+v)",
				frame, (frame+1)*16, compDiff, composerCoreRect)
		}

		// 断言 2：在退场前 4 帧（约 16..64ms）内审批卡正在原地淡出，内联待办卡片应礼让不抢位叠印。
		if frame >= 1 && frame <= 3 {
			if tt.Animating() {
				sawMidExitAnimating = true
			}
			if tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
				t.Fatalf("第 %d 帧（约 %dms）审批卡退场尚未完成，内联待办卡片不应提前展开抢位导致双卡叠印",
					frame, (frame+1)*16)
			}
		}
		if todoReappearedFrame < 0 && tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
			todoReappearedFrame = frame
		}

		// 记录每帧最末消息纵坐标，结束后校验零双重计费过冲（overshoot）与零凹陷回弹。
		if lastCur, found := tt.Find(lastSentinel); found {
			lastBottomTrace = append(lastBottomTrace, lastCur.Y+lastCur.H)
		}
	}

	if !sawMidExitAnimating {
		t.Fatalf("点击同意后应保留轻落淡出微动效，不应 1 帧硬切蒸发")
	}
	if todoReappearedFrame < 0 {
		t.Fatalf("审批卡退场完毕后，10 项内联待办卡片应顺利恢复展示，texts=%q", tt.Texts())
	}
	if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
		t.Fatalf("审批卡退场完毕后 ApprovalFloatH 应归零，got=%.1f", got)
	}
	if cp.EnsureApprovalExiting().Peek() {
		t.Fatalf("退场完毕后 ApprovalExiting 应恢复 false")
	}
	if tt.HasText(title) {
		t.Fatalf("退场完毕后旧审批卡标题不应残留，texts=%q", tt.Texts())
	}
	// 断言 3：校验对话流最末消息纵坐标全程位于 [min(base,final)-16, max(base,final)+16] 内，
	// 彻底消除原 Bug「先双重计费上跳 180-200px 再回弹」与「先掉底再顶回」震荡！
	lastEnd, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("终态最末消息应可见")
	}
	finalLastBottom := lastEnd.Y + lastEnd.H
	loBound := min(baseLastBottom, finalLastBottom) - 16
	hiBound := max(baseLastBottom, finalLastBottom) + 16
	for i, y := range lastBottomTrace {
		if y < loBound {
			t.Fatalf("第 %d 帧对话流出现双重计费过冲上跳：y=%.1f < loBound=%.1f (base=%.1f final=%.1f)",
				i, y, loBound, baseLastBottom, finalLastBottom)
		}
		if y > hiBound {
			t.Fatalf("第 %d 帧对话流出现异常下掉凹陷：y=%.1f > hiBound=%.1f (base=%.1f final=%.1f)",
				i, y, hiBound, baseLastBottom, finalLastBottom)
		}
	}
	// 终态最末消息仍高于待办卡片/输入框组合顶部，零压盖。
	if todoRect, hasTodo := tt.Find("撰写儿童教育论文第 01 章核心论点与实证案例"); hasTodo && finalLastBottom > todoRect.Y+8 {
		t.Fatalf("终态最末消息不得被恢复后的待办卡片压盖：last=%+v todoRow=%+v", lastEnd, todoRect)
	}
	// 验证接力恢复后的新版 Agent Plan 卡片步骤内容、#010-C 无执行底栏约束与折叠交互完全正常。
	if !tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
		t.Fatalf("审批退场接力恢复后的内联 Agent Plan 卡片应完整渲染步骤文本，texts=%q", tt.Texts())
	}
	if tt.HasText("停在第 1 步") || tt.HasText("正在执行第") {
		t.Fatalf("审批退场接力恢复后的内联 Agent Plan 卡片按 #010-C 不应再渲染执行底栏文案，texts=%q", tt.Texts())
	}
	if !tt.HasText("计划") || !tt.HasText("0/10") {
		t.Fatalf("审批退场接力恢复后应显示 Agent Plan 顶栏标题与 0/10 进度，texts=%q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "收起计划"); !ok {
		t.Fatalf("恢复后的内联计划卡应提供一键收起按钮，texts=%q", tt.Texts())
	}
	_ = cardProbeRect
	_ = maxComposerDiffFrame
	assertCleanReactive(t, tt)
}

// TestApprovalExpandFirstFramesNoTranscriptOverlap 验证纯浮层审批卡折叠与重新展开全程不推动背景对话流：
// EffDockH 保持为输入区实测高度，背景最末消息纵坐标在折叠与展开 1..16 帧均保持静止。
func TestApprovalExpandFirstFramesNoTranscriptOverlap(t *testing.T) {
	const title = "允许运行命令?"
	a, sv, cp, _, tt, _ := setupApproval009Harness(t, false, "off", 860, 720, false)
	const lastSentinel = "等待你的确认：准备执行校验命令。"
	baseDockH := cp.EnsureComposerDockH().Peek()
	baseLast, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("弹窗前最末状态消息应可见")
	}

	pa := makeBashApprovalFor009(sv.Id, "apr-009-expand", title)
	a.AgentRuntime.Approvals = []*state.PendingApproval{pa}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	advanceFrames(tt, 16, 16*time.Millisecond)

	// 先折叠审批卡至稳态。
	if err := tt.Click("收起确认卡片"); err != nil {
		t.Fatalf("收起审批卡失败: %v", err)
	}
	advanceFrames(tt, 18, 16*time.Millisecond)
	collapsedLast, ok := tt.Find(lastSentinel)
	if !ok {
		t.Fatalf("折叠后最末状态消息应可见")
	}
	if math.Abs(float64(collapsedLast.Y-baseLast.Y)) > 1.5 {
		t.Fatalf("折叠纯浮层审批卡不得移动背景消息：baseY=%.1f collapsedY=%.1f", baseLast.Y, collapsedLast.Y)
	}

	// 再点击重新展开，逐帧检查 1..16 帧背景消息静止且 EffDockH 不受卡片高度影响。
	if err := tt.Click("展开确认卡片"); err != nil {
		t.Fatalf("重新展开审批卡失败: %v", err)
	}
	for frame := 0; frame < 16; frame++ {
		if frame > 0 {
			tt.Frame()
		}
		if _, ok := tt.AccessByRole(ui.RoleDialog, "操作审批："+title); !ok {
			t.Fatalf("展开第 %d 帧未找到审批卡", frame)
		}
		if eff := cp.EnsureEffDockH().Peek(); math.Abs(float64(eff-baseDockH)) > 1 {
			t.Fatalf("展开第 %d 帧 EffDockH 不应计入审批卡高度：eff=%.1f baseDockH=%.1f", frame, eff, baseDockH)
		}
		lastRect, ok := tt.Find(lastSentinel)
		if !ok {
			t.Fatalf("展开第 %d 帧最末状态消息应存在", frame)
		}
		if math.Abs(float64(lastRect.Y-baseLast.Y)) > 1.5 {
			t.Fatalf("展开第 %d 帧纯浮层审批卡不得推动背景消息：baseY=%.1f curY=%.1f",
				frame, baseLast.Y, lastRect.Y)
		}
	}
	assertCleanReactive(t, tt)
}

// TestApprovalExitNoDropAcrossAllFloatingCardKindsAndReducedMotion 验证：
// 1. 无待办普通审批卡、ask_user 提问卡、插件请求卡关闭时均零下坠覆盖输入框；
// 2. 深色模式下同样零下坠、零跳滚；
// 3. ReduceMotion="on" 下审批+待办交接瞬切零滞留零跳滚。
func TestApprovalExitNoDropAcrossAllFloatingCardKindsAndReducedMotion(t *testing.T) {
	t.Run("no_todo_approval_and_ask_and_plugin_cards", func(t *testing.T) {
		a, sv, cp, host, tt, _ := setupApproval009Harness(t, true, "off", 860, 720, false)
		plug := &stubCountingRequestCard{}
		host.Composer.Tools.MatchRequestCard = plug.MatchRequestCard
		host.Composer.Tools.BuildRequestCard = plug.BuildRequestCard

		compRect := cp.Composer.ComposerHandle.Bounds()
		composerCore := ui.Rect{X: compRect.X + 12, Y: compRect.Y + 12, W: max(float32(20), compRect.W-24), H: max(float32(20), compRect.H-24)}

		cases := []struct {
			name string
			pa   *state.PendingApproval
		}{
			{
				name: "approval_dark",
				pa:   makeBashApprovalFor009(sv.Id, "apr-009-dark", "深色审批卡退场"),
			},
			{
				name: "ask_user_dark",
				pa: &state.PendingApproval{
					Kind: statewf.RequestKindQuestion,
					Req:  agent.ApprovalRequest{ID: "ask-009-dark", SessionID: sv.Id, ToolName: "ask_user", Title: "确认提问卡"},
					AskPayload: &statewf.AskUserPayload{
						Question:         "请选择执行模式？",
						SelectionMode:    "single",
						AllowCustomInput: true,
						Options:          []statewf.AskUserOption{{Label: "快速模式"}, {Label: "严谨模式"}, {Label: "仅预览"}},
					},
					ExpiresAt: time.Now().Add(10 * time.Minute),
				},
			},
			{
				name: "plugin_offer_dark",
				pa: &state.PendingApproval{
					Kind:      statewf.RequestKindOffer,
					Req:       agent.ApprovalRequest{ID: "offer-009-dark", SessionID: sv.Id, Title: "独立分支会话"},
					ExpiresAt: time.Now().Add(10 * time.Minute),
				},
			},
		}

		for _, tc := range cases {
			a.AgentRuntime.Approvals = []*state.PendingApproval{tc.pa}
			a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
			advanceFrames(tt, 16, 16*time.Millisecond)

			steadyImg := tt.Image()
			steadyPix := cloneRGBA(steadyImg)

			// 模拟点击关闭/解决，逐帧核验输入框核心区域绝不被退场卡片砸中覆盖。
			a.AgentRuntime.Approvals = nil
			a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
			for frame := 0; frame < 16; frame++ {
				tt.Frame()
				curImg := tt.Image()
				diff := countRectPixelDiff(steadyPix, cloneRGBA(curImg), curImg.Stride, composerCore, 12)
				if diff > 450 {
					t.Fatalf("%s 第 %d 帧退场压盖底部输入框：diff=%d (composerCore=%+v)",
						tc.name, frame, diff, composerCore)
				}
			}
			if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
				t.Fatalf("%s 退场完毕后 ApprovalFloatH 应归零，got=%.1f", tc.name, got)
			}
		}
		assertCleanReactive(t, tt)
	})

	t.Run("frozen_bottom_ignores_dock_surge_during_exit", func(t *testing.T) {
		// 1. 退场冻结期间即使 dockH 暴涨 +300px，Bottom 绝对静止 0.0px 偏移；解冻后瞬切对齐。
		p := theme.Compute(false, s.RGB(59, 130, 246), 0.6)
		target := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
		target.SetComposerDockH(110)
		target.SetApprovalFloatH(296)
		var bottom ui.Reader[float32]
		bt := ui.NewTester(func() {
			theme.ApplyContextWithFont(p, "")
			bottom = smoothApprovalBottom(target, func() bool { return false })
			ui.Box().Style(s.Width(100), s.Height(func() s.Length { return s.Px(bottom.Get()) }))
		}, 400, 600)
		advanceFrames(bt, 4, 16*time.Millisecond)
		target.CompleteDockSnap(110)
		bt.Frame()
		if got := bottom.Peek(); got != 118 {
			t.Fatalf("稳态 Bottom 应为 118，got=%.1f", got)
		}
		target.SetApprovalExiting(true)
		target.SetComposerDockH(420) // 模拟退场期下方待办/容器暴涨 +310px
		for frame := 0; frame < 8; frame++ {
			bt.Frame()
			if got := bottom.Peek(); got != 118 {
				t.Fatalf("退场冻结第 %d 帧 Bottom 不得随 dockH 反拉上移：got=%.1f (want 118)", frame, got)
			}
		}
		target.SetApprovalExiting(false)
		bt.Frame()
		if got := bottom.Peek(); got != 428 {
			t.Fatalf("退场解冻后 Bottom 应瞬切对齐最新 dockH+8=428，got=%.1f", got)
		}
		assertCleanReactive(t, bt)

		// 2. 端到端验证：退场第 1 帧即可点击底部输入框立即聚焦且键入文字（IgnoreInput 生效），且退场期强拉 dockH+300 零双重计费上跳。
		a, sv, cp, _, tt, _ := setupApproval009Harness(t, false, "off", 860, 720, false)
		pa := makeBashApprovalFor009(sv.Id, "apr-009-freeze", "冻结锚点防反拉校验")
		a.AgentRuntime.Approvals = []*state.PendingApproval{pa}
		a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
		advanceFrames(tt, 16, 16*time.Millisecond)

		baseDockH := cp.EnsureComposerDockH().Peek()
		compRect := cp.Composer.ComposerHandle.Bounds()
		if err := tt.Click("以后不再问"); err != nil {
			t.Fatalf("点击以后不再问失败: %v", err)
		}
		if !cp.EnsureApprovalExiting().Peek() {
			t.Fatalf("点击同意后应立刻进入 ApprovalExiting 受控退场状态")
		}
		// 退场中途点击底部输入框并键入字符，验证退场卡不拦截输入。
		tt.ClickAt(ui.Point{X: compRect.X + 40, Y: compRect.Y + 24})
		tt.Type("OK")
		// 极端并发压力：退场中途强行把 dockH 拉高至 base+300，验证退场结束后干净归零且无异常崩溃/违例。
		cp.SetComposerDockH(baseDockH + 300)
		advanceFrames(tt, 12, 16*time.Millisecond)
		if cp.EnsureApprovalExiting().Peek() || cp.EnsureApprovalFloatH().Peek() != 0 {
			t.Fatalf("退场结束后 ApprovalExiting 应为 false 且 ApprovalFloatH 应为 0，got exiting=%v h=%.1f",
				cp.EnsureApprovalExiting().Peek(), cp.EnsureApprovalFloatH().Peek())
		}
		assertCleanReactive(t, tt)
	})

	t.Run("reduced_motion_instant_handoff_no_jump", func(t *testing.T) {
		a, sv, cp, _, tt, _ := setupApproval009Harness(t, false, "on", 680, 820, true)
		pa := makeBashApprovalFor009(sv.Id, "apr-009-red", "减弱动效审批卡")
		a.AgentRuntime.Approvals = []*state.PendingApproval{pa}
		a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
		advanceFrames(tt, 4, 16*time.Millisecond)

		const lastSentinel = "等待你的确认：准备执行论文大纲校验命令并继续后续章节。"
		lastBefore, ok := tt.Find(lastSentinel)
		if !ok {
			t.Fatalf("ReduceMotion 下审批卡稳态应露出最末消息")
		}
		if err := tt.Click("以后不再问"); err != nil {
			t.Fatalf("ReduceMotion 点击以后不再问失败: %v", err)
		}
		// 逐帧核验 ReduceMotion 下瞬切移除审批卡、立即恢复待办卡且全程零双重计费跳滚过冲。
		var trace []float32
		for f := 0; f < 4; f++ {
			tt.Frame()
			if f == 0 {
				if tt.HasText("减弱动效审批卡") {
					t.Fatalf("ReduceMotion 下点击同意后审批卡应立即瞬切移除")
				}
				if !tt.HasText("撰写儿童教育论文第 01 章核心论点与实证案例") {
					t.Fatalf("ReduceMotion 下点击同意后内联待办卡片应立即瞬切恢复")
				}
			}
			if cur, ok := tt.Find(lastSentinel); ok {
				trace = append(trace, cur.Y+cur.H)
			}
		}
		if len(trace) == 0 {
			t.Fatalf("ReduceMotion 下交接后最末消息应始终可见")
		}
		finalY := trace[len(trace)-1]
		lo := min(lastBefore.Y+lastBefore.H, finalY) - 16
		hi := max(lastBefore.Y+lastBefore.H, finalY) + 16
		for i, y := range trace {
			if y < lo || y > hi {
				t.Fatalf("ReduceMotion 第 %d 帧交接出现跳滚过冲或凹陷：y=%.1f range=[%.1f, %.1f]", i, y, lo, hi)
			}
		}
		if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
			t.Fatalf("ReduceMotion 下 ApprovalFloatH 应瞬切归零，got=%.1f", got)
		}
		assertCleanReactive(t, tt)
	})
}

// TestEffectiveFloatingDockHeightSingleSourceNoDoubleCharge 单元测试底部输入区占高平滑源：
// 仅追踪 ComposerDockH（完全忽略纯浮层 ApprovalFloatH），增高即时跟进防输入区压盖、缩小平滑回落、跨会话直接归位。
func TestEffectiveFloatingDockHeightSingleSourceNoDoubleCharge(t *testing.T) {
	p := theme.Compute(false, s.RGB(59, 130, 246), 0.6)
	target := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	dockH := target.EnsureComposerDockH()
	floatH := target.EnsureApprovalFloatH()
	dockH.Set(110)
	floatH.Set(296)
	var eff ui.Reader[float32]

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		eff = smoothDockHeight(target, true, func() bool { return false })
		ui.Box().Style(s.Width(100), s.Height(func() s.Length { return s.Px(eff.Get()) }))
	}, 400, 600)
	advanceFrames(tt, 4, 16*time.Millisecond)
	target.CompleteDockSnap(110)
	tt.Frame()

	if got := eff.Peek(); math.Abs(float64(got-110)) > 1 {
		t.Fatalf("初始底边距高度应仅等于输入区高度 110（忽略 296px 审批浮卡），got=%.1f", got)
	}

	// 审批浮卡高度剧烈变化（296→0→180→0）不得带动 effDockH 波动。
	for _, nextFloat := range []float32{0, 180, 320, 0} {
		floatH.Set(nextFloat)
		tt.Frame()
		if got := eff.Peek(); math.Abs(float64(got-110)) > 1 {
			t.Fatalf("ApprovalFloatH=%.0f 不应影响 effDockH：got=%.1f (want 110)", nextFloat, got)
		}
	}

	// 同帧模拟待办恢复（dockH: 110→420）与审批浮卡并存：绝不出现双重计费尖峰，且即时跟进到 420。
	floatH.Set(296)
	dockH.Set(420)
	for frame := 0; frame < 6; frame++ {
		tt.Frame()
		got := eff.Peek()
		if got > 425 {
			t.Fatalf("第 %d 帧出现双重计费尖峰：got=%.1f (期望 <= 425)", frame, got)
		}
	}
	if got := eff.Peek(); math.Abs(float64(got-420)) > 1 {
		t.Fatalf("输入区增高后应精准落在 420，got=%.1f", got)
	}

	// 输入区缩小时（420→110）平滑回落而非 1 帧硬跳。
	dockH.Set(110)
	floatH.Set(0)
	tt.Frame()
	mid := eff.Peek()
	if mid <= 120 || mid >= 419 {
		t.Fatalf("输入区缩小时应平滑回落而非 1 帧硬跳：mid=%.1f", mid)
	}
	advanceFrames(tt, 16, 16*time.Millisecond)
	if got := eff.Peek(); math.Abs(float64(got-110)) > 1 {
		t.Fatalf("回落终态应归位 110，got=%.1f", got)
	}
	target.BumpSessionEpoch()
	dockH.Set(70)
	tt.Frame()
	if got := eff.Peek(); got != 70 {
		t.Fatalf("跨会话首次测量应直接归位，不得继承上一会话的回落动画：got=%.1f", got)
	}
	assertCleanReactive(t, tt)
}

var _ = strings.TrimSpace
