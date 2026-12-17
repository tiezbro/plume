// ui_round3_regression_test.go 覆盖第三轮真机复测 UI-12/14/15/18 的先红后绿自动化真渲染回归验证。
package shell

import (
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func dumpRound3PNGIfRequested(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_ROUND3_VISUAL_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建视觉导出目录失败：%v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("创建 PNG 失败：%v", err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatalf("编码 PNG 失败：%v", err)
	}
}

func setupRound3TodoSession(t *testing.T, h *harness, sid string, running bool, todos []workflow.TodoItem) *state.SessionView {
	t.Helper()
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	det, err := json.Marshal(workflow.TodoDetails{Todos: todos})
	if err != nil {
		t.Fatalf("序列化 todo_write 失败：%v", err)
	}
	msgs := make([]*state.ChatMessage, 0, 12)
	id := 1
	for i := range 5 {
		msgs = append(msgs,
			&state.ChatMessage{Id: id, Seq: id - 1, Mine: true, Text: fmt.Sprintf("第 %d 轮提问内容用于撑满对话流高度", i+1), Done: true},
			&state.ChatMessage{Id: id + 1, Seq: id, Text: fmt.Sprintf("第 %d 轮助手正文回答内容，确保列表存在多行内容并清晰呈现高度变化与锚定效果。\n\n继续补充第二段文本。", i+1), Done: true},
		)
		id += 2
	}
	lastMsg := &state.ChatMessage{
		Id:   id,
		Seq:  id - 1,
		Text: "正在按任务清单推进各章节撰写与汇总校验。",
		Done: !running,
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tc-todo-round3", Name: "todo_write", Done: true, Details: det},
		},
	}
	msgs = append(msgs, lastMsg)
	sv := &state.SessionView{Id: sid, Messages: msgs}
	if running {
		sv.Cancel = func() {}
	}
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.TodoOpen[sv.UiKey()] = true
	h.app.Sessions = []session.Summary{{ID: sid, Title: "第三轮回归会话", CWD: "/tmp"}}
	h.app.Views[sid] = sv
	h.app.CurrentID = sid
	h.app.SidebarOpen = false
	h.setPanelOpen(false)
	h.app.EnsurePanes()
	if p := h.app.Composer.Panes.Primary; p != nil {
		p.SessionID = sid
	}
	h.app.Signals.Notify()
	h.settle()
	return sv
}

func countVisibleTextsContaining(tester *ui.Tester, needle string) []ui.Rect {
	var out []ui.Rect
	for _, acc := range tester.AccessAll() {
		if acc.Role == ui.RoleText && strings.Contains(acc.Name, needle) && acc.Bounds.W > 0 && acc.Bounds.H > 0 {
			out = append(out, acc.Bounds)
		}
	}
	return out
}

// TestUI14TodoCardStrictlySingleInstanceAcrossWidthResize 验证 UI-14（含宽屏右上角独立栏与窄屏底部无缝回落）：
// 同一会话在宽列（1280px）、窄列（700px）与回扩宽列之间动态缩放时，
// 任何时刻屏幕上至多出现 1 个任务卡片：宽屏空间充足时停靠右上角独立栏，窄屏无缝回落至输入框正上方，绝不双卡并存。
func TestUI14TodoCardStrictlySingleInstanceAcrossWidthResize(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1280, 820)
	todos := []workflow.TodoItem{
		{ID: "t1", Content: "收集行业数据并建立模型", Status: workflow.TodoCompleted},
		{ID: "t2", Content: "撰写第三章冷链系统设计方案", Status: workflow.TodoInProgress},
		{ID: "t3", Content: "汇总财务测算与风险评估", Status: workflow.TodoPending},
	}
	setupRound3TodoSession(t, h, "sess-ui14", true, todos)

	// 宽列 1280px（主舞台 >= 1000px）：严格仅有 1 张，停靠于右上角独立栏（X >= 900, Y < 320）。
	wideHits := countVisibleTextsContaining(h.tester, "汇总财务测算与风险评估")
	if len(wideHits) != 1 {
		t.Fatalf("宽列 1280px 下待办清单应严格仅有 1 个实例（右上角独立栏），实际=%d rects=%+v", len(wideHits), wideHits)
	}
	if wideHits[0].X < 900 || wideHits[0].Y >= 320 {
		t.Fatalf("宽列 1280px 下待办应停靠在右上角独立栏（X>=900 && Y<320），实际 rect=%+v", wideHits[0])
	}

	// 缩窄到 700px：依然严格仅有 1 个实例，无缝回落到底部输入框正上方。
	h.tester.Resize(700, 820)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	narrowHits := countVisibleTextsContaining(h.tester, "汇总财务测算与风险评估")
	if len(narrowHits) != 1 {
		t.Fatalf("窄列 700px 下待办清单应严格仅有 1 个实例（底部停靠），实际=%d rects=%+v", len(narrowHits), narrowHits)
	}
	if narrowHits[0].Y < 320 {
		t.Fatalf("窄列 700px 下待办应落在底部停靠区域（Y>=320），实际 rect=%+v", narrowHits[0])
	}

	// 再扩回宽列 1280px：重新平滑回到右上角独立栏 1 张且绝不出现双实例。
	h.tester.Resize(1280, 820)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	reWideHits := countVisibleTextsContaining(h.tester, "汇总财务测算与风险评估")
	if len(reWideHits) != 1 {
		t.Fatalf("回扩宽列 1280px 后待办清单应严格仅有 1 个实例，实际=%d rects=%+v", len(reWideHits), reWideHits)
	}
	if reWideHits[0].X < 900 || reWideHits[0].Y >= 320 {
		t.Fatalf("回扩宽列 1280px 后待办应回到右上角独立栏（X>=900 && Y<320），实际 rect=%+v", reWideHits[0])
	}
}

// TestUI15ApprovalOverlayFloatsAboveComposerWithoutCompressingTranscript 验证 UI-15：
// 命令审批弹窗作为绝对定位浮动覆盖层锚定在输入区正上方，弹出时 0px 挤压对话流视口，
// 且在窄列下自动避让收起内联待办卡，审批结束后内联待办卡自动恢复。
func TestUI15ApprovalOverlayFloatsAboveComposerWithoutCompressingTranscript(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(700, 820)
	todos := []workflow.TodoItem{
		{ID: "t1", Content: "窄列内联避让验证条目", Status: workflow.TodoInProgress},
		{ID: "t2", Content: "待执行后续任务条目", Status: workflow.TodoPending},
	}
	sv := setupRound3TodoSession(t, h, "sess-ui15", true, todos)

	// 确认初始态窄列内联待办可见，并记录对话流列表的原始渲染高度。
	if hits := countVisibleTextsContaining(h.tester, "待执行后续任务条目"); len(hits) != 1 {
		t.Fatalf("初始窄列应显示 1 个内联待办卡，实际=%d", len(hits))
	}
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), sv)
	if vp == nil || vp.ListEl == nil {
		t.Fatal("未找到主窗格对话流列表 ListEl")
	}
	listBefore := vp.ListEl.Bounds()
	if listBefore.H < 200 {
		t.Fatalf("对话流初始高度异常过小：%+v", listBefore)
	}

	// 弹出命令审批卡「允许运行命令？」。
	respCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID:          "appr-ui15-cmd",
			SessionID:   sv.Id,
			ToolName:    "bash",
			Title:       "运行测试脚本汇总字数",
			Detail:      "python3 /tmp/count.py --chapters 12",
			AllowAlways: true,
		},
		RespCh:    respCh,
		ExpiresAt: h.now().Add(5 * time.Minute),
	}}
	h.app.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	apprRect, ok := h.tester.Find("运行测试脚本汇总字数")
	if !ok {
		t.Fatalf("弹出审批后应可见审批标题，texts=%q", h.tester.Texts())
	}
	listAfter := vp.ListEl.Bounds()
	// 1. 审批浮层不得压缩对话流高度（容差 ≤ 1px，消除旧版硬塞文档流压扁 220px 问题；内联待办收起仅可能释放空间，绝不压扁）。
	if listAfter.H < listBefore.H-1 {
		t.Fatalf("审批浮层不得压扁对话流高度：before=%.1f after=%.1f", listBefore.H, listAfter.H)
	}
	// 2. 审批卡应位于输入区正上方并覆盖在对话流底部区间之上。
	if apprRect.Y+apprRect.H > listAfter.Y+listAfter.H+24 {
		t.Fatalf("审批浮层应锚定在输入区正上方，appr=%+v list=%+v", apprRect, listAfter)
	}
	// 3. 窄列下内联待办卡应自动收起避让，避免与审批卡叠成半屏巨塔。
	if hits := countVisibleTextsContaining(h.tester, "待执行后续任务条目"); len(hits) != 0 {
		t.Fatalf("审批浮层弹出时窄列内联待办卡应自动收起避让，实际仍可见=%+v", hits)
	}
	dumpRound3PNGIfRequested(t, "06_light_floating_approval_overlay.png", h.tester)

	// 切换暗色主题复验审批浮层视觉，再切回浅色完成点击验收。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	dumpRound3PNGIfRequested(t, "07_dark_floating_approval_overlay.png", h.tester)
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	// 4. 点击「允许一次」关闭审批后，内联待办卡应自动恢复。
	if err := h.tester.Click("允许一次"); err != nil {
		t.Fatalf("点击审批「允许一次」失败：%v", err)
	}
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if hits := countVisibleTextsContaining(h.tester, "待执行后续任务条目"); len(hits) != 1 {
		t.Fatalf("审批关闭后窄列内联待办卡应自动恢复显示，实际=%d", len(hits))
	}
}

// TestUI18NarrowColumnTodoEllipsisAndSingleLinePlaceholder 验证 UI-18：
// (1) 右上角任务浮层超长条目走单行省略不硬切不折行；
// (2) 窄对话列运行态输入框占位语切简洁单行，不折行产出孤立「止)」贴底栏。
func TestUI18NarrowColumnTodoEllipsisAndSingleLinePlaceholder(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1280, 820)
	longTodo := "第7章投资估算与资金筹措全量财务指标口径核对及字数分布明细复核清单"
	todos := []workflow.TodoItem{
		{ID: "t-long", Content: longTodo, Status: workflow.TodoInProgress},
		{ID: "t-2", Content: "次要条目", Status: workflow.TodoPending},
	}
	setupRound3TodoSession(t, h, "sess-ui18", true, todos)

	// (1) 宽屏单栏（1280px）下待办计划卡停靠在右上角独立栏，
	// 超长条目文本本身应保持单行省略高度（<=24px）且宽度严格收敛在右栏内（<=280px）。
	todoTextAcc, ok := h.tester.AccessByRole(ui.RoleText, longTodo)
	if !ok {
		t.Fatalf("未找到待办长条目文本节点，texts=%q", h.tester.Texts())
	}
	if todoTextAcc.Bounds.X < 900 || todoTextAcc.Bounds.Y >= 320 {
		t.Fatalf("宽屏单栏待办卡应停靠在右上角独立栏（期望 X>=900 && Y<320），实际 rect=%+v", todoTextAcc.Bounds)
	}
	if todoTextAcc.Bounds.H > 24 {
		t.Fatalf("待办长条目文本应走单行省略（H<=24），实际 H=%.1f rect=%+v", todoTextAcc.Bounds.H, todoTextAcc.Bounds)
	}
	if todoTextAcc.Bounds.W > 280 {
		t.Fatalf("待办长条目文本宽度不应撑破右上角独立栏（W<=280），实际 W=%.1f rect=%+v", todoTextAcc.Bounds.W, todoTextAcc.Bounds)
	}
	dumpRound3PNGIfRequested(t, "08_light_wide_todo_ellipsis.png", h.tester)

	// (2) 缩窄对话列（<460px）并保持运行态：占位提示语应保持单行不折行粘底栏，且输入区域高度不因占位语折行而撑高。
	h.tester.Resize(440, 820)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	inRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatalf("未找到窄列输入框无障碍节点，texts=%q", h.tester.Texts())
	}
	if inRect.H > 46 {
		t.Fatalf("窄列运行态空输入框高度不应因占位语折行而被撑高（H<=46），实际 H=%.1f rect=%+v", inRect.H, inRect)
	}
	dumpRound3PNGIfRequested(t, "09_light_narrow_single_line_placeholder.png", h.tester)
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	dumpRound3PNGIfRequested(t, "10_dark_narrow_single_line_placeholder.png", h.tester)
}

// TestUI12StreamingMonotonicHeightGuardOnMarkdownReflow 验证 UI-12：
// 流式输出期间若 Markdown 临时块重排触发小幅高度回缩（<=48px），释放层维持单调高水位防整屏下坠抽搐，
// 且跟随弹簧频率平滑演进，可见参照段不出现大幅向下反向回跳。
func TestUI12StreamingMonotonicHeightGuardOnMarkdownReflow(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	h.sendByEnter("开始长文流式测试")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })

	var base strings.Builder
	for i := range 18 {
		fmt.Fprintf(&base, "第%02d章 流式正文段落内容用于撑满对话流视口并观察参照段坐标。\n\n", i+1)
	}
	// 先发一段未闭合三级标题与列表项（高度较高），追平后再替换成较紧凑结构模拟临时块重排回缩。
	h.model.next <- base.String() + "### 临时较长标题\n\n第一行缓冲内容\n"
	h.applyUntil("收到初始长文", func() bool { return strings.Contains(h.app.CurrentView().Messages[1].Text, "第一行缓冲内容") })
	h.tester.Advance(1200 * time.Millisecond)
	h.tester.Frame()

	refText := "第08章 流式正文段落内容用于撑满对话流视口并观察参照段坐标。"
	refStart, ok := h.tester.Find(refText)
	if !ok {
		t.Fatalf("未找到参照段 %q", refText)
	}

	// 继续高频推入 12 段新章节，模拟连续流式输出与临时结构重排。
	minRefY := refStart.Y
	maxDownBounce := float32(0)
	for step := range 12 {
		chunk := fmt.Sprintf("\n\n#### 第%02d节 新增小节\n\n本节正文包含多行说明文字用于持续驱动双级跟随弹簧。\n", step+1)
		wantLen := len(h.app.CurrentView().Messages[1].Text) + len(chunk)
		h.model.next <- chunk
		h.applyUntil("推进流式块", func() bool { return len(h.app.CurrentView().Messages[1].Text) >= wantLen })
		for range 4 {
			h.tester.Advance(16 * time.Millisecond)
			if r, found := h.tester.Find(refText); found {
				if r.Y > minRefY+0.5 {
					if d := r.Y - minRefY; d > maxDownBounce {
						maxDownBounce = d
					}
				}
				if r.Y < minRefY {
					minRefY = r.Y
				}
			}
		}
	}
	if maxDownBounce > 4.0 {
		t.Fatalf("流式连续输出期间参照段不应出现剧烈向下反向跳动：maxDownBounce=%.1fpx（应 <= 4.0px）", maxDownBounce)
	}
	// 结束流式后确认 ChaseAt 衰减过渡后 FollowFlow.Anim 仍为合法弹簧参数。
	close(h.model.next)
	h.tester.Advance(500 * time.Millisecond)
	h.tester.Frame()
	fa := h.app.CurrentView().FollowFlow.Anim
	if math.IsNaN(fa.Spring.Stiffness) || math.IsNaN(fa.Spring.Damping) {
		t.Fatalf("FollowFlow.Anim 弹簧参数出现 NaN：%+v", fa)
	}
}

// TestChatFullCanvasScrollZoneAndPanelAddStartTab 验证：
// 1. 宽屏打开右侧环境卡片时，对话滚动容器始终占满 100% 全宽×全高（滚动条稳贴最右边缘，底部输入框悬浮叠在底部）；
// 2. 鼠标在环境卡片下方纯白空白区域滑动滚轮，可直接驱动底层对话流向上滚动（零滚动死区）；
// 3. 点击右侧面板顶栏「+」按钮，直接新建并激活居中「开始」新标签页并自动聚焦顶部搜索框，可直接键入过滤词。
func TestChatFullCanvasScrollZoneAndPanelAddStartTab(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1280, 820)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal

	sid := "sess-full-canvas-scroll"
	msgs := make([]*state.ChatMessage, 0, 32)
	id := 1
	for i := range 16 {
		msgs = append(msgs,
			&state.ChatMessage{Id: id, Seq: id - 1, Mine: true, Text: fmt.Sprintf("第 %02d 轮长对话提问用于撑出可滚高度", i+1), Done: true},
			&state.ChatMessage{Id: id + 1, Seq: id, Text: fmt.Sprintf("第 %02d 轮长正文回答内容，确保列表存在足够滚动距离验证右侧空白区域滚轮穿透与底部悬浮输入框渐隐。\n\n附带第二段详细描述文字。", i+1), Done: true},
		)
		id += 2
	}
	sv := &state.SessionView{Id: sid, Messages: msgs}
	cwd := t.TempDir()
	h.app.Sessions = []session.Summary{{ID: sid, Title: "全画布滚动与加号回归", CWD: cwd}}
	h.app.Views[sid] = sv
	h.app.CurrentID = sid
	h.app.EnsurePanes()
	if p := h.app.Composer.Panes.Primary; p != nil {
		p.SessionID = sid
	}
	h.app.Signals.Notify()
	h.settle()

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("点击环境开关失败: %v", err)
	}
	h.settle()
	if !h.app.MainWindow().EnvCard.DockedActive {
		t.Fatal("宽屏下环境卡片应进入右侧并排叠层态")
	}

	listRect := sv.SelQuote.ListRect
	// 1. 滚动容器右边缘应贴近对话白板最右边缘（>=1200），绝不停在环境卡片左边（~940）把滚动条劈在画布中间。
	if listRect.X+listRect.W < 1200 {
		t.Fatalf("对话滚动容器应保持全画布宽度以使滚动条贴最右缘：listRect=%+v", listRect)
	}
	// 2. 滚动容器纵向应贯穿至画布底边（底部输入框悬浮其上，不再提前 120px 截断）。
	if listRect.Y+listRect.H < 780 {
		t.Fatalf("对话滚动容器纵向应贯通至画布底部：listRect=%+v", listRect)
	}

	// 3. 在环境卡片正下方大片空白区域（x = cardX + 60, y = cardBottom + 180）向上滚轮，应真实滚动对话流。
	revealLabel := kit.PreferredEditorRevealLabel(m)
	envRect, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("找不到环境卡片入口 %q", revealLabel)
	}
	scrollSt := kit.EnsureScroll(&sv.ScrollState)
	yBefore := ui.Untrack(scrollSt.Y)
	if yBefore < 100 {
		t.Fatalf("前置条件失败：长对话应已滚在底部，实际 Y=%.1f MaxY=%.1f", yBefore, ui.Untrack(scrollSt.MaxY))
	}
	blankPt := ui.Point{X: envRect.X + 60, Y: envRect.Y + 240}
	h.tester.MoveTo(blankPt)
	for range 4 {
		h.tester.Wheel(blankPt, 0, -180, true, 0)
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	yAfter := ui.Untrack(scrollSt.Y)
	if yAfter >= yBefore-80 {
		t.Fatalf("环境卡片下方空白区域滚轮应穿透驱动底层对话流滚动：beforeY=%.1f afterY=%.1f", yBefore, yAfter)
	}

	dumpRound3PNGIfRequested(t, "11_light_full_canvas_docked_env_and_floating_composer.png", h.tester)

	// 4. 打开右侧面板 -> 切入项目文件 -> 点击顶栏「+」按钮：直接打开居中「开始」新标签页并聚焦顶部搜索框，键入即过滤。
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatalf("点击打开面板失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click("项目文件"); err != nil {
		t.Fatalf("点击项目文件失败: %v", err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); !ok || cur.Kind != string(state.PanelFiles) {
		t.Fatalf("当前应停在项目文件标签，实际=%+v (ok=%v)", cur, ok)
	}
	if err := h.tester.Click(m.PanelAddLabel()); err != nil {
		t.Fatalf("点击右侧面板顶栏 + 按钮失败: %v", err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); !ok || cur.Kind != string(state.PanelStart) {
		t.Fatalf("点击 + 按钮应打开居中开始新标签页，实际=%+v (ok=%v)", cur, ok)
	}
	startPane := h.app.panelCtrl.StartPane()
	if !startPane.QueryHandle.Valid() || !startPane.QueryHandle.Focused() {
		t.Fatal("点击 + 打开开始新标签页后顶部搜索框应自动获得焦点")
	}
	h.tester.Type("终端")
	h.tester.Frame()
	if startPane.Query != "终端" {
		t.Fatalf("自动聚焦后直接键入应写入开始页搜索框，实际 Query=%q", startPane.Query)
	}
	dumpRound3PNGIfRequested(t, "12_light_panel_plus_new_start_tab_focused.png", h.tester)
}
