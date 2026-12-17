// splitview_e2e_test.go 使用完整 shell 主应用、内建 desktop/stage 与 ui.NewTester 在 1600×900 端到端验证双会话分屏闭环。
package shell

import (
	"image/color"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskoverlays "plume/internal/app/desktop/overlays"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelterminal "plume/internal/app/panel/terminal"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func openNamedTerminalTab(t *testing.T, h *harness, title string) statewf.PanelTabRef {
	t.Helper()
	for _, ref := range h.panelTabs() {
		panelframe.ForceClosePanelTab(&h.app.App, &h.app.panels.frame, ref.ID)
	}
	ref, ok := panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
	if !ok {
		t.Fatalf("新建终端标签 %q 失败", title)
	}
	panelterminal.OpenRenameDialog(&h.app.App, &h.app.panels.terminal, ref.ID)
	h.app.MainWindow().Confirms.TerminalRename.Draft = title
	panelterminal.CommitTerminalRename(&h.app.App, &h.app.panels.terminal)
	h.app.panelCtrl.PersistScope(h.app.CurrentID)
	return ref
}

func newSplitE2EHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"
	h.tester.SetLocale("zh-Hans")
	h.tester.Resize(1600, 900)
	h.settle()
	return h
}

func waitSessionLoaded(t *testing.T, h *harness, sid string) {
	t.Helper()
	h.applyUntil("加载会话 "+sid, func() bool {
		v := h.app.Views[sid]
		return v != nil && !v.Loading
	})
	h.settle()
}

func colorDiffRGBA(a, b color.RGBA) float64 {
	dr := float64(a.R) - float64(b.R)
	dg := float64(a.G) - float64(b.G)
	db := float64(a.B) - float64(b.B)
	return math.Sqrt(dr*dr + dg*dg + db*db)
}

func findSidebarRowRect(t *testing.T, h *harness, title string) ui.Rect {
	t.Helper()
	for _, info := range h.tester.AccessAll() {
		if info.Name == title && info.Bounds.W > 0 && info.Bounds.H > 0 && info.Bounds.X < 340 {
			return info.Bounds
		}
	}
	t.Fatalf("在侧栏未找到会话行 %q，可见文本=%q", title, h.tester.Texts())
	return ui.Rect{}
}

func openSplitViaSidebarMenu(t *testing.T, h *harness, m locales.Messages, sessionID string) {
	t.Helper()
	h.tester.MoveTo(ui.Point{X: 800, Y: 450})
	h.tester.Frame()
	sidebarsess.OpenSessionMenuAtAnchor(&h.app.App, sessionID, "sess-"+sessionID)
	h.app.SessionList.Menu.OpenInSubmenu = true
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText(m.SplitMenuOpenIn()) {
		t.Fatalf("侧栏「打开方式」子菜单应包含 %q，画面=%q", m.SplitMenuOpenIn(), h.tester.Texts())
	}
	if err := h.tester.Click(m.SplitMenuOpenIn()); err != nil {
		t.Fatalf("点击侧栏「打开方式 › 分屏」失败: %v", err)
	}
	waitSessionLoaded(t, h, sessionID)
}

func TestSmokeSplitFullAppLifecycle(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")

	if !h.app.Prefs.IsSplitViewEnabled() {
		t.Fatal("内建双会话分屏应默认启用")
	}
	for _, ov := range h.app.actions.PluginCatalog(m) {
		if ov.ID == "plume.split-view" {
			t.Fatal("plume.split-view 已迁出插件层，不应再出现在插件目录中")
		}
	}

	now := time.Now().UnixMilli()
	s3 := seedTestSession(t, h, "后台对照会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "后台唯一正文内容"}}, Timestamp: now - 5000},
	})
	s1 := seedTestSession(t, h, "左屏任务会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "左屏独家对话正文"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "右屏对照会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "右屏独家对话正文"}}, Timestamp: now - 1000},
	})
	// 固定更新时间排序：确保 Cmd+\ 自动挑选最近活跃的另一会话行为可预测。
	for i := range h.app.Sessions {
		switch h.app.Sessions[i].ID {
		case s1.ID:
			h.app.Sessions[i].UpdatedAt = now - 2000
		case s2.ID:
			h.app.Sessions[i].UpdatedAt = now - 1000
		case s3.ID:
			h.app.Sessions[i].UpdatedAt = now - 5000
		}
	}

	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// --- 1. 菜单与快捷键触发分屏 ---
	// 1a. 标题栏菜单「打开方式」不显示「分屏」。
	sidebarsess.OpenSessionMenuBelowAnchor(&h.app.App, s1.ID)
	h.app.SessionList.Menu.OpenInSubmenu = true
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText(m.SessionMenuNewWindow()) {
		t.Fatalf("标题栏「打开方式」子菜单应包含 %q，画面=%q", m.SessionMenuNewWindow(), h.tester.Texts())
	}
	if h.tester.HasText(m.SplitMenuOpenIn()) {
		t.Fatalf("标题栏菜单不应显示 %q，画面=%q", m.SplitMenuOpenIn(), h.tester.Texts())
	}
	h.app.CloseSessionMenu()
	h.app.Signals.Notify()
	h.settle()

	// 1b. 侧栏会话菜单「打开方式 › 分屏」存在且点击后开启双屏（左 s1 非焦点、右 s2 焦点）。
	openSplitViaSidebarMenu(t, h, m, s2.ID)

	if !h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID ||
		h.app.Composer.Panes.Primary.SessionID != s1.ID || h.app.Composer.Panes.Secondary.SessionID != s2.ID ||
		h.app.Composer.Panes.ActiveID != pane.SecondaryID {
		t.Fatalf("侧栏打开分屏状态异常: split=%v cur=%q active=%q primary=%q secondary=%q",
			h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.ActiveID,
			h.app.Composer.Panes.Primary.SessionID, h.app.Composer.Panes.Secondary.SessionID)
	}

	// 1c. 对齐 Electron：不保留 Cmd+\ / Cmd+Alt+Left/Right 快捷键，也不在侧栏叠加「左/右」角标。
	h.tester.Key(ui.Cmd, ui.KeyBackslash)
	h.settle()
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("对齐 Electron 后 Cmd+\\ 不应关闭或切换分屏")
	}

	// --- 2. 完整主窗口渲染、顶行双标题+操作、几何布局、非焦点蒙层、侧栏双高亮与通知抑制 ---
	for _, want := range []string{"左屏任务会话", "右屏对照会话", "左屏独家对话正文", "右屏独家对话正文"} {
		if !h.tester.HasText(want) {
			t.Fatalf("双分屏主视图缺少 %q，画面=%q", want, h.tester.Texts())
		}
	}
	if slices.Contains(h.tester.Texts(), m.SplitBadgeLeft()) || slices.Contains(h.tester.Texts(), m.SplitBadgeRight()) {
		t.Fatalf("对齐 Electron：侧栏不应渲染「左/右」角标，画面=%q", h.tester.Texts())
	}
	leftRect := h.app.Composer.Panes.Primary.PaneRect
	rightRect := h.app.Composer.Panes.Secondary.PaneRect
	if leftRect.W < pane.SplitMinPaneWidth || rightRect.W < pane.SplitMinPaneWidth {
		t.Fatalf("1600×900 下左右分屏宽均应 >= 420px: left=%+v right=%+v", leftRect, rightRect)
	}
	if leftRect.X+leftRect.W > rightRect.X+2 || rightRect.X+rightRect.W > 1600 {
		t.Fatalf("左右分屏几何应并排且不越界: left=%+v right=%+v", leftRect, rightRect)
	}
	if runtime.GOOS == "darwin" {
		// macOS 双分屏标题栏应位于 40px 窗口顶行（非卡片内），且左右两屏均有独立「更多」会话菜单按钮与环境开关。
		topMenuCount := 0
		topCloseCount := 0
		for _, info := range h.tester.AccessAll() {
			if info.Bounds.W <= 0 || info.Bounds.Y >= 40 {
				continue
			}
			if info.Name == m.SidebarSessionActions() {
				topMenuCount++
			}
			if info.Name == m.SplitClosePane() {
				topCloseCount++
			}
		}
		if topMenuCount != 2 || topCloseCount != 2 {
			t.Fatalf("macOS 窗口顶行（y<40）应同时渲染左右两屏的会话菜单与关闭按钮: menus=%d closes=%d", topMenuCount, topCloseCount)
		}
	}

	// 验证侧栏双高亮与双屏完成通知抑制。
	if !deskwin.IsSessionHighlightedInSidebar(&h.app.App, s1.ID) ||
		!deskwin.IsSessionHighlightedInSidebar(&h.app.App, s2.ID) ||
		deskwin.IsSessionHighlightedInSidebar(&h.app.App, s3.ID) {
		t.Fatalf("侧栏应仅双高亮左右两屏会话: s1=%v s2=%v s3=%v",
			deskwin.IsSessionHighlightedInSidebar(&h.app.App, s1.ID),
			deskwin.IsSessionHighlightedInSidebar(&h.app.App, s2.ID),
			deskwin.IsSessionHighlightedInSidebar(&h.app.App, s3.ID))
	}
	// 对非焦点可见左屏 s1 触发完成收尾：不应记入未读通知或弹完成 Toast。
	h.app.PendingToasts = nil
	s1View := h.app.Views[s1.ID]
	s1Reply := &state.ChatMessage{Id: 9001, Mine: false, Text: "左屏后台答完"}
	s1View.Messages = append(s1View.Messages, s1Reply)
	h.app.turns.FinishReply(s1View, s1Reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
	if h.app.SessionActivity(s1.ID) != state.ActivityNone || deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays) != 0 || len(h.app.PendingToasts) != 0 {
		t.Fatalf("可见非焦点分屏完成时应抑制未读通知与 Toast: act=%v unread=%d toasts=%+v",
			h.app.SessionActivity(s1.ID), deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays), h.app.PendingToasts)
	}
	// 对不可见后台会话 s3 触发完成收尾：应正常记入未读并弹完成 Toast。
	s3View := &state.SessionView{Id: s3.ID}
	h.app.Views[s3.ID] = s3View
	s3Reply := &state.ChatMessage{Id: 9002, Mine: false, Text: "后台答完"}
	s3View.Messages = append(s3View.Messages, s3Reply)
	h.app.turns.FinishReply(s3View, s3Reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
	if h.app.SessionActivity(s3.ID) != state.ActivityDone || deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays) != 1 || len(h.app.PendingToasts) == 0 {
		t.Fatalf("不可见后台会话完成时应正常推送未读与 Toast: act=%v unread=%d toasts=%+v",
			h.app.SessionActivity(s3.ID), deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays), h.app.PendingToasts)
	}
	h.app.PendingToasts = nil
	sidebarsess.SetSessionActivity(&h.app.App, s3.ID, state.ActivityNone)
	h.settle()

	// 记录左屏（当前非焦点，带 45% Shell 纯色压淡蒙层）用户气泡背景像素，用于切焦后对比蒙层撤除效果。
	leftBubbleRect, ok := h.tester.Find("左屏独家对话正文")
	if !ok {
		t.Fatalf("找不到左屏消息文本区域，画面=%q", h.tester.Texts())
	}
	unfocusedLeftPx := h.tester.Image().RGBAAt(int(leftBubbleRect.X+4), int(leftBubbleRect.Y+leftBubbleRect.H/2))

	// --- 3. 切焦联动：独立作用域面板（含终端与文件树标签）跟随 + 侧栏原地对调不双开 ---
	h.app.CurrentID = s1.ID
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: s1.ID})
	tabS1Term := openNamedTerminalTab(t, h, "左屏常驻终端")
	h.app.CurrentID = s2.ID
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: s2.ID})
	panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, h.app.DataDir, nil)
	tabS2Files, okFiles := h.activePanelTab()
	if !okFiles {
		t.Fatal("应为 s2 打开项目文件标签")
	}
	h.app.panelCtrl.PersistScope(s2.ID)
	h.app.Signals.Notify()
	h.settle()

	// 打开面板后核对几何：窗口最右侧仅保留 1 个右侧面板（展示当前焦点 s2 的项目文件），左右两屏均保留 >= 420px 且紧贴面板左缘。
	leftWithPanel := h.app.Composer.Panes.Primary.PaneRect
	rightWithPanel := h.app.Composer.Panes.Secondary.PaneRect
	if leftWithPanel.W < pane.SplitMinPaneWidth || rightWithPanel.W < pane.SplitMinPaneWidth {
		t.Fatalf("打开面板后 1600px 窗口仍应为双屏各预留 >= 420px: left=%+v right=%+v", leftWithPanel, rightWithPanel)
	}
	sharedPanelRect := h.panelRect()
	if sharedPanelRect.W < 300 || sharedPanelRect.H <= 100 {
		t.Fatalf("双分屏下最右侧应渲染唯一共享面板: panel=%+v", sharedPanelRect)
	}
	if math.Abs(float64((rightWithPanel.X+rightWithPanel.W)-sharedPanelRect.X)) > 3 {
		t.Fatalf("右屏右缘应紧贴最右侧面板左缘: right=%+v panel=%+v", rightWithPanel, sharedPanelRect)
	}
	if !h.tester.HasText(m.MenuProjectFiles()) || h.tester.HasText("左屏常驻终端") {
		t.Fatalf("焦点在 s2 时右侧面板应仅显示 s2 的项目文件而非 s1 终端: texts=%q", h.tester.Texts())
	}

	// 3a. 点击非焦点左屏内容区：切焦到 s1，右侧面板自动跟随为 tabS1Term 且 s2 的 tabS2Files 完整保留在作用域布局中。
	h.tester.ClickAt(ui.Point{X: leftWithPanel.X + leftWithPanel.W/2, Y: leftWithPanel.Y + leftWithPanel.H/2})
	h.settle()
	if h.app.CurrentID != s1.ID || h.app.Composer.Panes.ActiveID != pane.PrimaryID ||
		h.app.Composer.Panes.Primary.SessionID != s1.ID || h.app.Composer.Panes.Secondary.SessionID != s2.ID {
		t.Fatalf("点击非焦点左屏后激活态应切到 s1 且左右会话不动: cur=%q active=%q primary=%q secondary=%q",
			h.app.CurrentID, h.app.Composer.Panes.ActiveID, h.app.Composer.Panes.Primary.SessionID, h.app.Composer.Panes.Secondary.SessionID)
	}
	if tabs := h.panelTabs(); !h.app.panelCtrl.IsPanelOpen() || len(tabs) != 1 || tabs[0].ID != tabS1Term.ID {
		t.Fatalf("切焦至 s1 后右侧面板应跟随恢复 s1 的常驻终端标签: open=%v tabs=%+v", h.app.panelCtrl.IsPanelOpen(), tabs)
	}
	if !h.tester.HasText("左屏常驻终端") || h.tester.HasText(m.MenuProjectFiles()) {
		t.Fatalf("切焦至 s1 后右侧面板应切换显示 s1 终端而非 s2 项目文件: texts=%q", h.tester.Texts())
	}
	if savedS2 := h.app.panelCtrl.LayoutSnapshot(s2.ID); !savedS2.Open || len(savedS2.Tabs) != 1 || savedS2.Tabs[0].ID != tabS2Files.ID {
		t.Fatalf("切焦离开 s2 后应完整保留 s2 的面板态而非销毁: saved=%+v", savedS2)
	}

	// 核实切焦后左屏压淡蒙层已撤除（同坐标气泡像素与非焦点态存在明显差异）。
	leftBubbleAfter, ok := h.tester.Find("左屏独家对话正文")
	if !ok {
		t.Fatal("切焦后找不到左屏消息文本区域")
	}
	focusedLeftPx := h.tester.Image().RGBAAt(int(leftBubbleAfter.X+4), int(leftBubbleAfter.Y+leftBubbleAfter.H/2))
	if colorDiffRGBA(unfocusedLeftPx, focusedLeftPx) < 4 {
		t.Fatalf("左屏由非焦点切换为焦点后蒙层应撤除并带来可见像素变化: unfocused=%v focused=%v", unfocusedLeftPx, focusedLeftPx)
	}

	// 3b. 点击侧栏中另一屏会话 s2：原地对调焦点至右屏，不重复打开同一会话，并恢复 s2 的面板态。
	s2SidebarRect := findSidebarRowRect(t, h, "右屏对照会话")
	h.tester.ClickAt(ui.Point{X: s2SidebarRect.X + s2SidebarRect.W/2, Y: s2SidebarRect.Y + s2SidebarRect.H/2})
	h.settle()
	if !h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID || h.app.Composer.Panes.ActiveID != pane.SecondaryID ||
		h.app.Composer.Panes.Primary.SessionID != s1.ID || h.app.Composer.Panes.Secondary.SessionID != s2.ID {
		t.Fatalf("点击侧栏另一屏会话 s2 应原地切焦且不双开同会话: split=%v cur=%q active=%q primary=%q secondary=%q",
			h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.ActiveID, h.app.Composer.Panes.Primary.SessionID, h.app.Composer.Panes.Secondary.SessionID)
	}
	if tabs := h.panelTabs(); !h.app.panelCtrl.IsPanelOpen() || len(tabs) != 1 || tabs[0].ID != tabS2Files.ID {
		t.Fatalf("侧栏原地切焦回 s2 后应恢复 s2 的面板态: open=%v tabs=%+v", h.app.panelCtrl.IsPanelOpen(), tabs)
	}
	if savedS1 := h.app.panelCtrl.LayoutSnapshot(s1.ID); !savedS1.Open || len(savedS1.Tabs) != 1 || savedS1.Tabs[0].ID != tabS1Term.ID {
		t.Fatalf("切回 s2 后应继续保留 s1 的常驻终端面板态: saved=%+v", savedS1)
	}
	// 关闭面板，恢复清爽双屏进入窄窗测试。
	h.setPanelOpen(false)
	h.app.Signals.Notify()
	h.settle()

	// --- 4. 窄窗退化：工作区 < 641px 临时降级单屏、拉宽回 1600px 自动恢复 ---
	// 窗口缩到 880×900（窗口 >= 760px，但减去 Rail 48 + 侧栏 ~248 后工作区舞台 < 641px）：临时降级为当前焦点 s2 单屏。
	h.tester.Resize(880, 900)
	h.settle()
	if !h.app.IsSplitStageActive() {
		t.Fatal("工作区 < 641px 临时降级期间分屏内存态应保持激活以便拉宽恢复")
	}
	if vis := h.app.VisibleStageSessionIDs(); !slices.Equal(vis, []string{s2.ID}) {
		t.Fatalf("临时降级期间可见会话应仅剩当前焦点 s2，got=%v", vis)
	}
	if h.tester.HasText("左屏独家对话正文") || !h.tester.HasText("右屏独家对话正文") {
		t.Fatalf("临时降级期间应仅渲染焦点右屏 s2 正文，画面=%q", h.tester.Texts())
	}
	if _, found := h.tester.Find(m.SplitDividerLabel()); found {
		t.Fatal("临时降级期间不应渲染分屏分割线")
	}

	// 拉宽回 1600×900：自动无损恢复双屏。
	h.tester.Resize(1600, 900)
	h.settle()
	if vis := h.app.VisibleStageSessionIDs(); !slices.Equal(vis, []string{s1.ID, s2.ID}) {
		t.Fatalf("拉宽回 1600px 应自动恢复双屏可见集合 [s1 s2]，got=%v", vis)
	}
	if !h.tester.HasText("左屏独家对话正文") || !h.tester.HasText("右屏独家对话正文") {
		t.Fatalf("拉宽回 1600px 应重新渲染左右两屏正文，画面=%q", h.tester.Texts())
	}

	// --- 5. 关闭左屏自动扶正右屏 + 窄窗 < 760px 拒开 Toast ---
	// 先点击非焦点左屏切焦至 s1，再点击左屏顶行关闭按钮 X，验证关闭焦点左屏后自动扶正右屏 s2。
	leftPaneNow := h.app.Composer.Panes.Primary.PaneRect
	h.tester.ClickAt(ui.Point{X: leftPaneNow.X + leftPaneNow.W/2, Y: leftPaneNow.Y + leftPaneNow.H/2})
	h.settle()
	if h.app.CurrentID != s1.ID {
		t.Fatalf("点击左屏应切焦到左屏 s1，got=%q", h.app.CurrentID)
	}
	var leftCloseRect ui.Rect
	for _, info := range h.tester.AccessAll() {
		if info.Name == m.SplitClosePane() && info.Bounds.W > 0 {
			if leftCloseRect.W == 0 || info.Bounds.X < leftCloseRect.X {
				leftCloseRect = info.Bounds
			}
		}
	}
	if leftCloseRect.W == 0 {
		t.Fatalf("未找到左屏关闭按钮 %q", m.SplitClosePane())
	}
	h.tester.ClickAt(ui.Point{X: leftCloseRect.X + leftCloseRect.W/2, Y: leftCloseRect.Y + leftCloseRect.H/2})
	h.settle()
	if h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID || h.app.Composer.Panes.Primary.SessionID != s2.ID {
		t.Fatalf("关闭左屏 s1 后应自动扶正右屏 s2 为单屏: split=%v cur=%q primary=%q",
			h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.Primary.SessionID)
	}
	if !h.tester.HasText("右屏独家对话正文") || h.tester.HasText("左屏独家对话正文") {
		t.Fatalf("扶正右屏 s2 后画面应仅显示 s2 正文，实际=%q", h.tester.Texts())
	}

	// 窗口缩到 720×900（< 760px）尝试通过菜单开启分屏：拒开并弹警告 Toast。
	h.tester.Resize(720, 900)
	h.settle()
	h.app.SessionList.Menu = &state.SessionMenuState{
		SessionID:     s1.ID,
		FromPoint:     true,
		Point:         ui.Point{X: 140, Y: 160},
		OpenInSubmenu: true,
	}
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click(m.SplitMenuOpenIn()); err != nil {
		t.Fatalf("窄窗点击「打开方式 › 分屏」失败: %v", err)
	}
	h.settle()
	if h.app.Composer.Panes.IsSplit() {
		t.Fatal("窗口 < 760px 时不应开启分屏")
	}
	if !h.tester.HasText(m.SplitTooNarrow()) {
		t.Fatalf("窗口 < 760px 拒开分屏应弹出警告 Toast %q，画面=%q", m.SplitTooNarrow(), h.tester.Texts())
	}

	// 拉回 1600×900 通过菜单重开分屏：验证「设置 › 插件」页不再列出双会话分屏，而在「设置 › 常规」页通过开关关闭与重开。
	h.tester.Resize(1600, 900)
	h.settle()
	openSplitViaSidebarMenu(t, h, m, s1.ID)
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("恢复 1600×900 后经菜单应重新打开双屏")
	}
	activeBeforeDisable := h.app.CurrentID

	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	if h.tester.HasText(m.SplitPluginName()) {
		t.Fatalf("设置 › 插件页不应再列出已内建的 %q，画面=%q", m.SplitPluginName(), h.tester.Texts())
	}

	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify()
	h.settle()
	h.tester.Scroll(ui.Point{X: 600, Y: 400}, 0, 360)
	h.settle()
	if !h.tester.HasText(m.SplitPluginName()) {
		t.Fatalf("设置 › 常规页应展示内建分屏开关 %q，画面=%q", m.SplitPluginName(), h.tester.Texts())
	}
	if h.tester.HasText(m.SplitSettingsPreset4060()) {
		t.Fatalf("设置页不应渲染分屏比例预设卡片，画面=%q", h.tester.Texts())
	}
	var splitSwitchRect ui.Rect
	for _, info := range h.tester.AccessAll() {
		if info.Role == ui.RoleSwitch && info.Name == m.SplitPluginName() && info.Bounds.W > 0 {
			splitSwitchRect = info.Bounds
			break
		}
	}
	if splitSwitchRect.W == 0 {
		t.Fatalf("在设置 › 常规页未找到双会话分屏开关控件 %q", m.SplitPluginName())
	}
	h.tester.ClickAt(ui.Point{X: splitSwitchRect.X + splitSwitchRect.W/2, Y: splitSwitchRect.Y + splitSwitchRect.H/2})
	h.settle()
	if h.app.Prefs.IsSplitViewEnabled() {
		t.Fatal("关闭常规设置分屏开关后 Prefs.IsSplitViewEnabled() 应为 false")
	}
	if h.app.Composer.Panes.IsSplit() || h.app.CurrentID != activeBeforeDisable || h.app.Composer.Panes.Primary.SessionID != activeBeforeDisable {
		t.Fatalf("关闭分屏总开关应优雅收拢回当前激活单屏 %q: split=%v cur=%q primary=%q",
			activeBeforeDisable, h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.Primary.SessionID)
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()
	if _, found := h.tester.Find(m.SplitDividerLabel()); found {
		t.Fatal("关闭分屏并退出设置后主视图不应残留分屏分割线")
	}

	// 重新启用并验证明暗双主题切换零 panic。
	h.app.stage.SetEnabled(true)
	h.settle()
	openSplitViaSidebarMenu(t, h, m, s2.ID)
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("重新启用分屏开关后应能经菜单正常再开双屏")
	}
	for _, rm := range []string{"on", "off"} {
		h.app.Prefs.ReduceMotion = rm
		appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
		h.tester.SetDark(true)
		for range 8 {
			h.tester.Advance(40 * time.Millisecond)
			h.tester.Frame()
		}
		appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
		h.tester.SetDark(false)
		for range 8 {
			h.tester.Advance(40 * time.Millisecond)
			h.tester.Frame()
		}
	}
	if !h.tester.HasText("左屏独家对话正文") || !h.tester.HasText("右屏独家对话正文") {
		t.Fatalf("明暗双主题切换后双分屏正文应完整可读，画面=%q", h.tester.Texts())
	}
}

func TestSmokeSplitSeamDraftsDividerAndPanelGeometry(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "草稿左会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "草稿左正文"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "草稿右会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "草稿右正文"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// 1. 单屏 s1 输入草稿后，确认 Cmd+Click 不再拦截，再经会话菜单「打开方式 › 分屏」打开 s2：左屏 s1 应保留原草稿，右屏 s2 独立空白。
	h.app.Composer.Input = "左屏未发草稿"
	h.app.Composer.ComposerField.SetMarkdown("左屏未发草稿", &h.app.Composer.Input)
	h.settle()

	openSplitViaSidebarMenu(t, h, m, s2.ID)
	if !h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID {
		t.Fatalf("菜单打开分屏应聚焦 s2: split=%v cur=%q", h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}
	if got := h.app.Composer.Panes.Primary.Composer.Input; got != "左屏未发草稿" {
		t.Errorf("单屏切入双分屏后左屏 s1 应保留已有草稿 %q，实际=%q", "左屏未发草稿", got)
	}

	// 1b. 验证分屏激活窗格支持完整内置斜杠命令（如 /commands），不再绕过 SubmitComposer。
	h.app.Composer.Panes.Secondary.Composer.Input = "/commands"
	h.app.turns.SubmitComposer("/commands", false, nil)
	h.settle()
	if !h.app.Settings.SettingsOpen || h.app.Composer.Panes.Secondary.Composer.Input != "" {
		t.Fatalf("分屏激活窗格执行 /commands 应打开命令设置并清空该窗格输入: settingsOpen=%v input=%q",
			h.app.Settings.SettingsOpen, h.app.Composer.Panes.Secondary.Composer.Input)
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 2. 右屏 s2 输入独立草稿，验证在完整主窗口（含侧栏与右侧面板）下分割线热区与两屏几何精确对齐，并可真实拖拽 + 双击复位。
	h.app.Composer.Panes.Secondary.Composer.Input = "右屏未发草稿"
	h.resetPanelToStart()
	h.app.Signals.Notify()
	h.settle()

	leftRect := h.app.Composer.Panes.Primary.PaneRect
	rightRect := h.app.Composer.Panes.Secondary.PaneRect
	divRect, ok := h.tester.Find(m.SplitDividerLabel())
	if !ok {
		t.Fatalf("完整主窗口开启面板后未找到分屏分割线 %q", m.SplitDividerLabel())
	}
	if math.Abs(float64(divRect.X-(leftRect.X+leftRect.W-pane.SplitDragHitLeft))) > 2 {
		t.Errorf("分割线热区 X 应贴合左屏右缘: div=%+v left=%+v right=%+v panel=%+v", divRect, leftRect, rightRect, h.panelRect())
	}
	if math.Abs(float64((rightRect.X+rightRect.W)-h.panelRect().X)) > 3 {
		t.Errorf("右屏右缘应紧贴右侧面板左缘（无溢出或空隙）: right=%+v panel=%+v", rightRect, h.panelRect())
	}

	// 开启右侧面板时验证几何贴合与右屏 320px 最小宽保护（拖拽时不会挤破右屏最小宽）。
	cxPanel := divRect.X + divRect.W/2
	cyPanel := divRect.Y + divRect.H/2
	h.tester.Press(ui.Point{X: cxPanel, Y: cyPanel}, 0)
	h.tester.MoveTo(ui.Point{X: cxPanel + 100, Y: cyPanel})
	h.tester.Release(ui.Point{X: cxPanel + 100, Y: cyPanel})
	h.settle()
	if h.app.Composer.Panes.Primary.PaneRect.W <= leftRect.W || h.app.Composer.Panes.Secondary.PaneRect.W < pane.SplitMinPaneWidth-1 {
		t.Errorf("开启面板拖拽后左屏应增大且右屏严格不低于 320px: beforeLeft=%v afterLeft=%v afterRight=%v",
			leftRect.W, h.app.Composer.Panes.Primary.PaneRect.W, h.app.Composer.Panes.Secondary.PaneRect.W)
	}

	// 收起右侧面板后舞台充裕（~1280px），先双击复位 0.5，再向右拖拽 +100px 验证左屏完整随动且仅内存保存（不写 Prefs）。
	h.setPanelOpen(false)
	h.app.Signals.Notify()
	h.settle()
	divRectReset, ok := h.tester.Find(m.SplitDividerLabel())
	if !ok {
		t.Fatal("收起面板后找不到分割线热区")
	}
	h.tester.ClickCount(ui.Point{X: divRectReset.X + divRectReset.W/2, Y: divRectReset.Y + divRectReset.H/2}, 2)
	h.settle()
	if math.Abs(float64(h.app.ChatSplit.Share-0.5)) > 0.005 {
		t.Errorf("双击分割线应复位内存比例到 0.5，实际=%v", h.app.ChatSplit.Share)
	}
	wideLeftBefore := h.app.Composer.Panes.Primary.PaneRect.W
	divRectWide, ok := h.tester.Find(m.SplitDividerLabel())
	if !ok {
		t.Fatal("复位后找不到分割线热区")
	}
	cx := divRectWide.X + divRectWide.W/2
	cy := divRectWide.Y + divRectWide.H/2
	h.tester.Press(ui.Point{X: cx, Y: cy}, 0)
	h.tester.MoveTo(ui.Point{X: cx + 100, Y: cy})
	h.tester.Release(ui.Point{X: cx + 100, Y: cy})
	h.settle()
	if h.app.ChatSplit.Share <= 0.55 || h.app.Composer.Panes.Primary.PaneRect.W < wideLeftBefore+80 {
		t.Errorf("宽舞台向右拖拽 +100px 应明显增大左屏并更新内存比例: share=%v before=%v after=%v",
			h.app.ChatSplit.Share, wideLeftBefore, h.app.Composer.Panes.Primary.PaneRect.W)
	}
	if h.app.Prefs.ChatSplitRatio != 0 {
		t.Errorf("对齐 Electron：拖拽比例仅驻留内存，不应写入 Prefs.ChatSplitRatio，实际=%v", h.app.Prefs.ChatSplitRatio)
	}

	// 3. 关闭非焦点左屏 s1 后退回单屏 s2：单屏主输入框应无缝继承 s2 的未发草稿，且内存比例复位 0.5。
	var leftCloseRect ui.Rect
	for _, info := range h.tester.AccessAll() {
		if info.Name == m.SplitClosePane() && info.Bounds.W > 0 {
			if leftCloseRect.W == 0 || info.Bounds.X < leftCloseRect.X {
				leftCloseRect = info.Bounds
			}
		}
	}
	h.tester.ClickAt(ui.Point{X: leftCloseRect.X + leftCloseRect.W/2, Y: leftCloseRect.Y + leftCloseRect.H/2})
	h.settle()
	if h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID {
		t.Fatalf("关闭非焦点左屏 s1 后应停在单屏 s2: split=%v cur=%q", h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}
	if math.Abs(float64(h.app.ChatSplit.Share-0.5)) > 0.005 {
		t.Errorf("关闭分屏后内存比例应复位 0.5，实际=%v", h.app.ChatSplit.Share)
	}
	if h.app.Composer.Input != "右屏未发草稿" {
		t.Errorf("关闭非焦点左屏退回单屏后，s2 草稿应无缝迁回主输入框 %q，实际=%q", "右屏未发草稿", h.app.Composer.Input)
	}

	// 4. 重开分屏并在当前激活屏写入草稿，通过关闭分屏开关收拢单屏：同样应保留当前激活屏草稿。
	openSplitViaSidebarMenu(t, h, m, s1.ID)
	if !h.app.Composer.Panes.IsSplit() {
		t.Fatal("重开分屏失败")
	}
	h.app.Composer.Panes.Active().Composer.Input = "关闭开关保留草稿"
	h.app.stage.SetEnabled(false)
	h.settle()
	if h.app.Composer.Input != "关闭开关保留草稿" {
		t.Errorf("关闭分屏开关收拢单屏后，当前激活屏草稿应迁回主输入框 %q，实际=%q", "关闭开关保留草稿", h.app.Composer.Input)
	}
}

// TestSmokeSplitSharedRightPanelFollowsFocusedPane 验证分屏模式下窗口最右侧仅保留唯一侧边面板：
// 顶部只有 1 颗面板开关（不与右屏关闭按钮重叠），点击切换焦点分屏时右侧面板自动切换显示当前聚焦会话的面板状态与标签，
// 支持面板全屏最大化与退出恢复，关闭一屏后存活屏面板原样保留且另一屏面板态按会话持久化不丢失。
func TestSmokeSplitSharedRightPanelFollowsFocusedPane(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")
	now := time.Now().UnixMilli()

	s1 := seedTestSession(t, h, "左独立面板会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "左屏正文"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "右独立面板会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "右屏正文"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)
	openSplitViaSidebarMenu(t, h, m, s2.ID)

	// 1. 双分屏下全窗应仅有 1 颗位于右上角的面板开关，且不与右屏关闭按钮重叠。
	var toggleRect, rightCloseRect ui.Rect
	toggleCount := 0
	for _, info := range h.tester.AccessAll() {
		if info.Bounds.W <= 0 {
			continue
		}
		if info.Name == m.PanelToggleOpen() {
			toggleCount++
			toggleRect = info.Bounds
		}
		if info.Name == m.SplitClosePane() && info.Bounds.X > rightCloseRect.X {
			rightCloseRect = info.Bounds
		}
	}
	if toggleCount != 1 {
		t.Fatalf("双分屏下应仅有 1 颗全局右侧面板开关，实际=%d rect=%+v", toggleCount, toggleRect)
	}
	if rightCloseRect.W > 0 && rectsOverlap(rightCloseRect, toggleRect) {
		t.Fatalf("收起面板时右屏关闭按钮不应与右上角面板开关重叠: close=%+v toggle=%+v", rightCloseRect, toggleRect)
	}

	// 2. 点击右上角面板开关：为当前焦点右屏 s2 打开最右侧面板并挂载 s2 终端标签。
	h.tester.ClickAt(ui.Point{X: toggleRect.X + toggleRect.W/2, Y: toggleRect.Y + toggleRect.H/2})
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() || h.app.CurrentID != s2.ID {
		t.Fatalf("点击面板开关应为当前焦点 s2 打开面板: open=%v cur=%q", h.app.panelCtrl.IsPanelOpen(), h.app.CurrentID)
	}
	tabRight := openNamedTerminalTab(t, h, "右屏独立终端")
	h.app.Signals.Notify()
	h.settle()

	rightPaneR := h.app.Composer.Panes.Secondary.PaneRect
	panelR := h.panelRect()
	if panelR.W < 300 || math.Abs(float64((rightPaneR.X+rightPaneR.W)-panelR.X)) > 3 {
		t.Fatalf("右侧面板应位于双分屏整体最右侧并紧贴右屏右缘: right=%+v panel=%+v", rightPaneR, panelR)
	}
	if !h.tester.HasText("右屏独立终端") {
		t.Fatalf("s2 聚焦时右侧面板应展示 s2 终端标签，texts=%q", h.tester.Texts())
	}

	// 3. 点击非焦点左屏 s1（此前未打开面板）：焦点切到 s1，但右侧面板必须保持打开并展示「开始」页，避免切换分屏时面板反复开关跳动；s2 面板态保留。
	leftPaneR := h.app.Composer.Panes.Primary.PaneRect
	h.tester.ClickAt(ui.Point{X: leftPaneR.X + leftPaneR.W/2, Y: leftPaneR.Y + leftPaneR.H/2})
	h.settle()
	if h.app.CurrentID != s1.ID || !h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("切焦至未开面板的 s1 时右侧面板应保持展开不闪关: cur=%q open=%v", h.app.CurrentID, h.app.panelCtrl.IsPanelOpen())
	}
	if curTab, ok := h.activePanelTab(); !ok || curTab.Kind != string(state.PanelStart) || !h.tester.HasText(m.PanelStartTab()) {
		t.Fatalf("切焦至无标签的 s1 时右侧面板应展示「开始」页: active=%+v texts=%q", curTab, h.tester.Texts())
	}
	if h.tester.HasText("右屏独立终端") {
		t.Fatalf("切焦至 s1 后右侧面板不应残留 s2 终端标签: texts=%q", h.tester.Texts())
	}
	if s2Panel := h.app.panelCtrl.LayoutSnapshot(s2.ID); !s2Panel.Open || len(s2Panel.Tabs) != 1 || s2Panel.Tabs[0].ID != tabRight.ID {
		t.Fatalf("切焦离开 s2 后 s2 面板态应完整保留: s2Panel=%+v", s2Panel)
	}

	// 4. 在左屏 s1 挂载独立终端标签，随后在左右两屏间来回切焦：最右侧单面板始终保持展开并实时切换焦点会话标签。
	tabLeft := openNamedTerminalTab(t, h, "左屏独立终端")
	h.app.Signals.Notify()
	h.settle()

	if !h.tester.HasText("左屏独立终端") || h.tester.HasText("右屏独立终端") {
		t.Fatalf("焦点在左屏 s1 时最右侧面板应仅显示左屏终端: texts=%q", h.tester.Texts())
	}

	rightPaneNow := h.app.Composer.Panes.Secondary.PaneRect
	h.tester.ClickAt(ui.Point{X: rightPaneNow.X + rightPaneNow.W/2, Y: rightPaneNow.Y + rightPaneNow.H/2})
	h.settle()
	if h.app.CurrentID != s2.ID || !h.app.panelCtrl.IsPanelOpen() || !h.tester.HasText("右屏独立终端") || h.tester.HasText("左屏独立终端") {
		t.Fatalf("切焦至右屏 s2 后最右侧面板应切换显示右屏终端: cur=%q open=%v texts=%q", h.app.CurrentID, h.app.panelCtrl.IsPanelOpen(), h.tester.Texts())
	}

	// 4b. 在分屏内手动收起右侧面板后，再切焦到左屏 s1：右侧面板应保持收起不自动弹回；再次点开后恢复 s1 终端。
	if err := h.tester.Click(m.PanelToggleClose()); err != nil {
		t.Fatalf("分屏下收起面板失败: %v", err)
	}
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("点击收起面板后面板应关闭")
	}
	leftPaneNow := h.app.Composer.Panes.Primary.PaneRect
	h.tester.ClickAt(ui.Point{X: leftPaneNow.X + leftPaneNow.W/2, Y: leftPaneNow.Y + leftPaneNow.H/2})
	h.settle()
	if h.app.CurrentID != s1.ID || h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("收起面板后切焦至左屏 s1 应保持面板收起不反复弹开: cur=%q open=%v", h.app.CurrentID, h.app.panelCtrl.IsPanelOpen())
	}
	if err := h.tester.Click(m.PanelToggleOpen()); err != nil {
		t.Fatalf("重新展开面板失败: %v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() || !h.tester.HasText("左屏独立终端") || h.tester.HasText("右屏独立终端") {
		t.Fatalf("重新展开后应展示左屏 s1 终端: open=%v texts=%q", h.app.panelCtrl.IsPanelOpen(), h.tester.Texts())
	}

	// 4c. 再次切回右屏并切回左屏确认双屏切换稳定。
	rightPaneBack := h.app.Composer.Panes.Secondary.PaneRect
	h.tester.ClickAt(ui.Point{X: rightPaneBack.X + rightPaneBack.W/2, Y: rightPaneBack.Y + rightPaneBack.H/2})
	h.settle()
	if h.app.CurrentID != s2.ID || !h.app.panelCtrl.IsPanelOpen() || !h.tester.HasText("右屏独立终端") {
		t.Fatalf("展开态切回右屏 s2 后应展示右屏终端: cur=%q open=%v texts=%q", h.app.CurrentID, h.app.panelCtrl.IsPanelOpen(), h.tester.Texts())
	}
	leftPaneBack := h.app.Composer.Panes.Primary.PaneRect
	h.tester.ClickAt(ui.Point{X: leftPaneBack.X + leftPaneBack.W/2, Y: leftPaneBack.Y + leftPaneBack.H/2})
	h.settle()
	if h.app.CurrentID != s1.ID || !h.app.panelCtrl.IsPanelOpen() || !h.tester.HasText("左屏独立终端") {
		t.Fatalf("展开态切回左屏 s1 后应展示左屏终端: cur=%q open=%v texts=%q", h.app.CurrentID, h.app.panelCtrl.IsPanelOpen(), h.tester.Texts())
	}

	// 5. 1280×900（常见笔记本宽，侧栏开 + 右侧面板开）下左右两个会话与右侧面板三栏共存，不隐藏非焦点会话。
	h.tester.Resize(1280, 900)
	h.settle()
	if vis := h.app.VisibleStageSessionIDs(); !slices.Equal(vis, []string{s1.ID, s2.ID}) {
		t.Fatalf("1280×900 侧栏与右侧面板全开时应保持双会话同时可见，got=%v", vis)
	}
	left1280 := h.app.Composer.Panes.Primary.PaneRect
	right1280 := h.app.Composer.Panes.Secondary.PaneRect
	panel1280 := h.panelRect()
	if left1280.W < pane.SplitMinPaneWidth-1 || right1280.W < pane.SplitMinPaneWidth-1 || panel1280.W < 260 {
		t.Fatalf("1280×900 三栏并排尺寸异常: left=%+v right=%+v panel=%+v", left1280, right1280, panel1280)
	}
	if !h.tester.HasText("左屏正文") || !h.tester.HasText("右屏正文") || !h.tester.HasText("左屏独立终端") {
		t.Fatalf("1280×900 三栏并排时左右正文与右侧面板应同时渲染可见: texts=%q", h.tester.Texts())
	}
	h.tester.Resize(1600, 900)
	h.settle()

	// 6. 在双分屏下点击右侧面板「全屏」与「退出全屏」，应正常铺满并无损恢复双分屏。
	if err := h.tester.Click(m.PanelFullScreenLabel()); err != nil {
		t.Fatalf("分屏下点击面板全屏失败: %v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsMaximized() || h.tester.HasText("左屏正文") || h.tester.HasText("右屏正文") {
		t.Fatalf("面板全屏后应隐藏双分屏聊天区: max=%v texts=%q", h.app.panelCtrl.IsMaximized(), h.tester.Texts())
	}
	if err := h.tester.Click(m.PanelExitFullScreenLabel()); err != nil {
		t.Fatalf("退出面板全屏失败: %v", err)
	}
	h.settle()
	if h.app.panelCtrl.IsMaximized() || !h.tester.HasText("左屏正文") || !h.tester.HasText("右屏正文") {
		t.Fatalf("退出全屏后应恢复左右双屏正文: max=%v texts=%q", h.app.panelCtrl.IsMaximized(), h.tester.Texts())
	}

	// 6. 关闭左屏：回到右屏 s2 单屏，右屏终端原样保留，左屏终端保留在 s1 作用域布局中。
	var leftClose ui.Rect
	for _, info := range h.tester.AccessAll() {
		if info.Name == m.SplitClosePane() && info.Bounds.W > 0 {
			if leftClose.W == 0 || info.Bounds.X < leftClose.X {
				leftClose = info.Bounds
			}
		}
	}
	h.tester.ClickAt(ui.Point{X: leftClose.X + leftClose.W/2, Y: leftClose.Y + leftClose.H/2})
	h.settle()
	if h.app.Composer.Panes.IsSplit() || h.app.CurrentID != s2.ID {
		t.Fatalf("关闭左屏后应回到右屏 s2 单屏: split=%v cur=%q", h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}
	if tabs := h.panelTabs(); !h.app.panelCtrl.IsPanelOpen() || len(tabs) != 1 || tabs[0].ID != tabRight.ID {
		t.Fatalf("回到单屏后右屏终端应原样保留: open=%v tabs=%+v", h.app.panelCtrl.IsPanelOpen(), tabs)
	}
	if savedLeft := h.app.panelCtrl.LayoutSnapshot(s1.ID); len(savedLeft.Tabs) != 1 || savedLeft.Tabs[0].ID != tabLeft.ID {
		t.Fatalf("关闭左屏后左屏终端标签应继续按会话保留: saved=%+v", savedLeft)
	}
}

// 防止未使用的 session 包告警（seedTestSession 返回 session.Summary）。
var _ session.Summary
