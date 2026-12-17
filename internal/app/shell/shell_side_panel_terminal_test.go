// shell_side_panel_terminal_test.go 验证右侧边栏页签切换、终端交互、新建菜单快捷键、焦点隔离、窄窗调宽与拖拽期终端防抖。
package shell

import (
	"errors"
	"io"
	"os"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	panelframe "plume/internal/app/panel/frame"
	panelterminal "plume/internal/app/panel/terminal"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func (h *harness) waitTerminalText(term *terminal.Terminal, substr string) {
	h.t.Helper()
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	drainUpdates := func() {
		for {
			select {
			case fn := <-h.updates:
				fn()
			default:
				return
			}
		}
	}
	for {
		drainUpdates()
		if term != nil && strings.Contains(term.Text(), substr) {
			return
		}
		select {
		case fn := <-h.updates:
			fn()
		case <-tick.C:
			h.tester.Frame()
		case <-deadline:
			var got string
			if term != nil {
				got = term.Text()
			}
			h.t.Fatalf("等不到终端输出 %q，当前内容 %q", substr, got)
		}
	}
}

func TestSidePanelToggleTabsAndTerminal(t *testing.T) {
	h := newHarness(t)
	var spawnedTerms []*terminal.Terminal
	origNewTerm := h.app.panels.terminal.NewTerminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		term, err := origNewTerm(opts)
		if err == nil {
			spawnedTerms = append(spawnedTerms, term)
		}
		return term, err
	}
	h.settle()

	if h.app.panelCtrl.IsPanelOpen() || len(h.panelTabs()) != 0 {
		t.Fatalf("初始面板应关闭且未启动终端：open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(h.panelTabs()))
	}
	toggleClosed, ok := h.tester.Find("打开面板")
	if !ok {
		t.Fatal("找不到右上角打开面板按钮")
	}

	// 点击打开面板：首次打开展示「开始」页，不自动启动终端；按钮位置原地不动并切换为「收起面板」。
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || len(h.panelTabs()) != 1 || !ok || cur.Kind != string(state.PanelStart) {
		t.Fatalf("首次打开面板应展示开始页：open=%v tabs=%d active=%+v", h.app.panelCtrl.IsPanelOpen(), len(h.panelTabs()), cur)
	}
	toggleOpen, ok := h.tester.Find("收起面板")
	if !ok || toggleOpen.X != toggleClosed.X || toggleOpen.Y != toggleClosed.Y {
		t.Fatalf("面板开关开合时应原地不动：closed=%v open=%v", toggleClosed, toggleOpen)
	}
	if !h.tester.HasText("开始") || !h.tester.HasText("终端") || !h.tester.HasText("关闭开始") {
		t.Fatalf("打开后应渲染开始页标签与极简面板入口列表，画面上是 %q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("打开项目文件"); ok {
		t.Fatal("顶行不应再出现独立的文件树快捷按钮，应统一收进 + 菜单")
	}
	if _, ok := h.tester.Find("打开 Git"); ok {
		t.Fatal("顶行不应再出现独立的 Git 快捷按钮，应统一收进 + 菜单")
	}

	// 在开始页点击「终端」：原地替换开始页为终端 1，焦点落入终端，可直接键入命令并看到输出。
	if err := h.tester.Click("终端"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	tab1, ok := h.activePanelTab()
	if len(h.panelTabs()) != 1 || !ok || tab1.Kind != string(state.PanelTerminal) || h.panelTabLabel(tab1) != "终端 1" {
		t.Fatalf("从开始页启动终端应原地替换为终端 1：tabs=%d active=%+v label=%q", len(h.panelTabs()), tab1, h.panelTabLabel(tab1))
	}
	if !h.tester.HasText("终端 1") || h.tester.HasText("关闭开始") {
		t.Fatalf("顶行应显示终端 1 且不残留开始页，画面上是 %q", h.tester.Texts())
	}
	if len(spawnedTerms) != 1 {
		t.Fatalf("期望启动 1 个终端实例，实际=%d", len(spawnedTerms))
	}
	term1 := spawnedTerms[0]

	h.tester.Type("echo plume-term-ok")
	h.tester.Key(0, ui.KeyEnter)
	h.waitTerminalText(term1, "\nplume-term-ok")

	// ⌃` 收起面板：保留后台终端，再按一次恢复同一终端和已有输出。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("按 Ctrl+` 应收起面板")
	}
	if len(h.panelTabs()) != 1 || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab1.ID) {
		t.Fatalf("收起面板不应销毁后台终端：tabs=%d live=%v", len(h.panelTabs()), panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab1.ID))
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if cur, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || !ok || cur.ID != tab1.ID || len(spawnedTerms) != 1 {
		t.Fatalf("重新打开应恢复原终端：open=%v active=%+v spawned=%d", h.app.panelCtrl.IsPanelOpen(), cur, len(spawnedTerms))
	}
	if !strings.Contains(term1.Text(), "plume-term-ok") {
		t.Fatalf("重新打开后原终端输出应保留，实际 %q", term1.Text())
	}

	// 点「+」（添加面板）直接新建并聚焦居中「开始」新标签页，点击「终端」原地替换为终端 2，切回终端 1，再逐个关闭。
	if err := h.tester.Click("添加面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); !ok || cur.Kind != string(state.PanelStart) {
		t.Fatalf("点击 + 按钮应打开开始新标签页，实际=%+v", cur)
	}
	if err := h.tester.Click("终端"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); len(h.panelTabs()) != 2 || !ok || h.panelTabLabel(cur) != "终端 2" {
		t.Fatalf("通过开始新标签页新建后应切到终端 2：tabs=%d active=%+v label=%q", len(h.panelTabs()), cur, h.panelTabLabel(cur))
	}
	if err := h.tester.Click("终端 1"); err != nil {
		t.Fatal(err)
	}
	h.tester.Frame()
	if cur, ok := h.activePanelTab(); !ok || cur.ID != tab1.ID {
		t.Fatalf("点击终端 1 应切回终端 1，实际 %+v", cur)
	}
	if err := h.tester.Click("关闭终端 2"); err != nil {
		t.Fatal(err)
	}
	h.tester.Frame()
	if len(h.panelTabs()) != 1 || !h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("关闭终端 2 后应保留终端 1 且面板仍开着：tabs=%d open=%v", len(h.panelTabs()), h.app.panelCtrl.IsPanelOpen())
	}
	if err := h.tester.Click("关闭终端 1"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(h.panelTabs()) != 0 || h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("关掉最后一个终端标签后应收起面板：tabs=%d open=%v", len(h.panelTabs()), h.app.panelCtrl.IsPanelOpen())
	}

	// 全部关闭后再次点击「打开面板」，应重新展示新的开始页。
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || len(h.panelTabs()) != 1 || !ok || cur.Kind != string(state.PanelStart) {
		t.Fatalf("关闭所有标签后再次打开应回到开始页：open=%v tabs=%d active=%+v", h.app.panelCtrl.IsPanelOpen(), len(h.panelTabs()), cur)
	}
	if err := h.tester.Click("关闭开始"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() || len(h.panelTabs()) != 0 {
		t.Fatalf("关闭开始页后应收起面板：open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(h.panelTabs()))
	}
}

func TestSidePanelAddMenuPopoverAndShortcuts(t *testing.T) {
	h := newHarness(t)
	projDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	projID := ""
	if len(h.app.Projects) > 0 {
		projID = h.app.Projects[len(h.app.Projects)-1].ID
	}
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: "s-add-menu", Title: "菜单测试会话", ProjectID: projID, CWD: projDir})
	h.app.CurrentID = "s-add-menu"
	h.app.Composer.Panes.EnsureInit()
	h.app.Composer.Panes.Primary.SessionID = "s-add-menu"
	h.notifyAll()
	h.settle()

	// 打开面板进入开始页，在开始页点击「项目文件」原地替换开始页。
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, ok := h.tester.Find("添加面板"); !ok {
		t.Fatal("找不到面板顶行 + 按钮")
	}
	if err := h.tester.Click("项目文件"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); len(h.panelTabs()) != 1 || !ok || cur.Kind != string(state.PanelFiles) {
		t.Fatalf("从开始页打开项目文件应原地替换开始页：tabs=%d active=%+v", len(h.panelTabs()), cur)
	}

	// 点击顶栏 + 按钮：直接新建并激活居中「开始」新标签页并自动聚焦搜索框；连点 + 不堆积重复开始页。
	if err := h.tester.Click("添加面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); len(h.panelTabs()) != 2 || !ok || cur.Kind != string(state.PanelStart) {
		t.Fatalf("点击 + 应在右侧新建并激活开始新标签页：tabs=%d active=%+v", len(h.panelTabs()), cur)
	}
	if sp := h.app.panelCtrl.StartPane(); !sp.QueryHandle.Valid() || !sp.QueryHandle.Focused() {
		t.Fatal("点击 + 打开开始新标签页后顶部搜索框应自动聚焦")
	}
	if err := h.tester.Click("添加面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if len(h.panelTabs()) != 2 {
		t.Fatalf("已在开始页时重复点击 + 不应堆积多个空开始页：tabs=%d", len(h.panelTabs()))
	}

	// 在开始新标签页中点击「终端」：原地替换开始页并新增终端 1；再点 + 并选「Git」打开 Git。
	if err := h.tester.Click("终端"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); len(h.panelTabs()) != 2 || !ok || cur.Kind != string(state.PanelTerminal) {
		t.Fatalf("从开始新标签页点击终端应原地替换为终端 1：tabs=%d active=%+v", len(h.panelTabs()), cur)
	}
	if err := h.tester.Click("添加面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("Git"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if cur, ok := h.activePanelTab(); len(h.panelTabs()) != 3 || !ok || cur.Kind != string(state.PanelGit) {
		t.Fatalf("从开始新标签页点击 Git 应原地替换为 Git：tabs=%d active=%+v", len(h.panelTabs()), cur)
	}

	// 面板快捷键切关语义：当前就在 Git 上，按 ⇧⌘R 收起面板；再按 ⌘P 直接打开并切到项目文件；再按 ⌃` 切到终端；再按 ⌃` 收起。
	h.tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("当前停在 Git 面板时按 ⇧⌘R 应收起面板")
	}
	h.tester.Key(ui.Cmd, ui.KeyP)
	h.settle()
	if cur, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || !ok || cur.Kind != string(state.PanelFiles) {
		t.Fatalf("按 ⌘P 应展开并切到项目文件：open=%v active=%+v", h.app.panelCtrl.IsPanelOpen(), cur)
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if cur, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || !ok || cur.Kind != string(state.PanelTerminal) {
		t.Fatalf("在项目文件上按 ⌃` 应切到已有终端而非收起：open=%v active=%+v", h.app.panelCtrl.IsPanelOpen(), cur)
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("当前停在终端面板时按 ⌃` 应收起面板")
	}
}

func TestSidePanelEscapeFocusIsolationAndExitRestart(t *testing.T) {
	h := newHarness(t)
	var spawnedTerms []*terminal.Terminal
	origNewTerm := h.app.panels.terminal.NewTerminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		term, err := origNewTerm(opts)
		if err == nil {
			spawnedTerms = append(spawnedTerms, term)
		}
		return term, err
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()

	// 先启动一轮流式对话。
	h.sendByEnter("测试终端聚焦时的 Esc")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })

	// 打开终端面板后焦点在终端里，按 Esc 不应误停正在生成的对话。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.CurrentView().Cancel == nil {
		t.Fatal("焦点在终端内时按 Esc 不应停止对话生成")
	}

	// 收起面板后焦点回到对话输入框，此时按 Esc 正常停下这一轮。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.applyUntil("停下对话", func() bool { return h.app.CurrentView().Cancel == nil })

	// 重新打开终端，先清空刚才 Esc 留在 sh readline 里的前缀，再执行 exit，验证退出底栏与一键重启。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	tab, ok := h.activePanelTab()
	if !ok || len(spawnedTerms) != 1 {
		t.Fatalf("应存在 1 个运行终端：ok=%v spawned=%d", ok, len(spawnedTerms))
	}
	oldTerm := spawnedTerms[0]
	h.tester.Key(ui.Ctrl, ui.KeyC)
	h.tester.Type("exit 0")
	h.tester.Key(0, ui.KeyEnter)
	h.applyUntil("终端退出", func() bool {
		h.tester.Frame()
		return h.tester.HasText("shell 已退出（代码 0）。")
	})
	if !h.tester.HasText("shell 已退出（代码 0）。") {
		t.Fatalf("终端退出后应显示退出码提示，画面上是 %q", h.tester.Texts())
	}
	// 底栏「新建终端」与顶行「+」按钮同名，直接点底栏按钮文本所在区域或查底部按钮。
	restartRect, ok := h.tester.Find("shell 已退出（代码 0）。")
	if !ok {
		t.Fatal("找不到终端退出提示行")
	}
	h.tester.ClickAt(ui.Point{X: 1240 - kit.CardInset - 44, Y: restartRect.Y + restartRect.H/2})
	h.tester.Frame()
	if len(spawnedTerms) != 2 || spawnedTerms[1] == oldTerm || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) || h.tester.HasText("shell 已退出（代码 0）。") {
		t.Fatalf("点重启后应启动新终端：spawned=%d live=%v", len(spawnedTerms), panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID))
	}
}

func TestSidePanelResizeAndNarrowWindow(t *testing.T) {
	h := newHarness(t)
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()

	waitSavedPanelWidth := func(want float32) {
		t.Helper()
		if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
			saved, err := state.LoadPreferences(h.app.DataDir)
			return err == nil && saved.PanelWidth == want
		}) {
			raw, _ := os.ReadFile(state.PreferencesPath(h.app.DataDir))
			t.Fatalf("落盘面板宽度应为 %v，文件是 %s", want, raw)
		}
	}

	dividerX := func(panelW float32) float32 { return 1240 - kit.CardInset - panelW }

	// 悬停分界线显示调宽光标，移开恢复默认。
	h.tester.MoveTo(ui.Point{X: dividerX(kit.PanelDefaultWidth), Y: 300})
	if got := h.tester.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("悬停面板分界线应显示调宽光标，实际 %v", got)
	}
	h.tester.MoveTo(ui.Point{X: 600, Y: 300})
	if got := h.tester.Cursor(); got != s.CursorDefault {
		t.Fatalf("移开分界线后应恢复默认光标，实际 %v", got)
	}

	// 向左拖 80px 变宽到 500，松手落盘。
	h.tester.Press(ui.Point{X: dividerX(kit.PanelDefaultWidth), Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: dividerX(kit.PanelDefaultWidth + 80), Y: 300})
	if h.app.Prefs.PanelWidth != kit.PanelDefaultWidth+80 {
		t.Fatalf("拖宽后偏好宽度应为 %v，实际 %v", kit.PanelDefaultWidth+80, h.app.Prefs.PanelWidth)
	}
	h.tester.Release(ui.Point{X: dividerX(kit.PanelDefaultWidth + 80), Y: 300})
	waitSavedPanelWidth(kit.PanelDefaultWidth + 80)

	// 拖过上限（1240 - 48 - 4 - 248 - 420 = 520）后回拉具备越界滞回。
	maxW := float32(1240 - kit.RailWidth - kit.CardInset - kit.SidebarDefaultWidth - kit.ContentMinWidth)
	h.tester.Press(ui.Point{X: dividerX(500), Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: dividerX(maxW + 40), Y: 300})
	if h.app.Prefs.PanelWidth != maxW {
		t.Fatalf("拖过上限应夹在 %v，实际 %v", maxW, h.app.Prefs.PanelWidth)
	}
	h.tester.MoveTo(ui.Point{X: dividerX(maxW + 20), Y: 300})
	if h.app.Prefs.PanelWidth != maxW {
		t.Fatalf("指针还在上限外侧时不应提前回缩，实际 %v", h.app.Prefs.PanelWidth)
	}
	h.tester.MoveTo(ui.Point{X: dividerX(460), Y: 300})
	if h.app.Prefs.PanelWidth != 460 {
		t.Fatalf("指针回到边界内后应跟到 460，实际 %v", h.app.Prefs.PanelWidth)
	}
	h.tester.Release(ui.Point{X: dividerX(460), Y: 300})
	waitSavedPanelWidth(460)

	// 窗口缩窄只临时收窄显示宽度，不改写偏好宽度；拉宽后恢复。
	h.tester.Resize(760, 760)
	h.tester.Frame()
	if h.app.Prefs.PanelWidth != 460 {
		t.Fatalf("窄窗不应改写面板偏好宽度，实际 %v", h.app.Prefs.PanelWidth)
	}
	if shown, _, _ := panelframe.PanelWidthFor(&h.app.App, &h.app.panels.frame, 760, kit.SidebarDefaultWidth); shown >= 300 {
		t.Fatalf("760px 窄窗带侧栏时面板显示宽度应临时收窄，实际 %v", shown)
	}
	h.tester.Resize(1240, 760)
	h.tester.Frame()

	// 拖过下限夹在 panelMinWidth，双击分界线回默认宽度。
	h.tester.Press(ui.Point{X: dividerX(460), Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: dividerX(200), Y: 300})
	if h.app.Prefs.PanelWidth != kit.PanelMinWidth {
		t.Fatalf("拖过下限应夹在 %v，实际 %v", kit.PanelMinWidth, h.app.Prefs.PanelWidth)
	}
	h.tester.Release(ui.Point{X: dividerX(200), Y: 300})
	waitSavedPanelWidth(kit.PanelMinWidth)

	h.tester.ClickCount(ui.Point{X: dividerX(kit.PanelMinWidth), Y: 300}, 2)
	if h.app.Prefs.PanelWidth != kit.PanelDefaultWidth {
		t.Fatalf("双击分界线应恢复默认宽度 %v，实际 %v", kit.PanelDefaultWidth, h.app.Prefs.PanelWidth)
	}
	waitSavedPanelWidth(kit.PanelDefaultWidth)

	// 拖拽/双击分界线后焦点已离开终端：第一次 ⌃` 先聚焦终端，第二次 ⌃` 才收起面板；收起后分界线不再响应悬停。
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("焦点在终端外时第一次 ⌃` 应先聚焦终端而不收起面板")
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	h.tester.MoveTo(ui.Point{X: dividerX(kit.PanelDefaultWidth), Y: 300})
	if got := h.tester.Cursor(); got == s.CursorResizeColumn {
		t.Fatal("面板收起后不应再命中调宽热区")
	}
}

func TestSidePanelInitErrorFallback(t *testing.T) {
	h := newHarness(t)
	fail := true
	realNew := h.app.panels.terminal.NewTerminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		if fail {
			return nil, errors.New("mock pty unavailable")
		}
		return realNew(opts)
	}
	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	if !h.tester.HasText("终端无法启动") || !h.tester.HasText("mock pty unavailable") {
		t.Fatalf("启动失败时应展示降级提示，画面上是 %q", h.tester.Texts())
	}
	fail = false
	if err := h.tester.Click("重试"); err != nil {
		t.Fatal(err)
	}
	h.tester.Frame()
	if tab, ok := h.activePanelTab(); !ok || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) || h.tester.HasText("终端无法启动") {
		t.Fatalf("重试后应成功启动终端：%+v (ok=%v)", tab, ok)
	}
}

type testTerminalPipe struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p *testTerminalPipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *testTerminalPipe) Write(b []byte) (int, error) { return len(b), nil }
func (p *testTerminalPipe) Close() error {
	_ = p.w.Close()
	return p.r.Close()
}

func TestTerminalResizeFrozenDuringDrag(t *testing.T) {
	h := newHarness(t)
	var term *terminal.Terminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		r, w := io.Pipe()
		opts.Conn = &testTerminalPipe{r: r, w: w}
		opts.ShellIntegration = true
		created, err := terminal.New(opts)
		if err == nil {
			term = created
		}
		return created, err
	}

	h.tester.Key(ui.Ctrl, ui.KeyBackquote)
	h.settle()
	tab, ok := h.activePanelTab()
	if !ok || term == nil || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) {
		t.Fatal("终端标签未创建")
	}

	feedPrompt := func() {
		term.Feed([]byte("\x1b]133;A;cl=line;redraw=1\aplume$ \x1b]133;B\a"))
		h.tester.Frame()
		if got := term.Text(); !strings.Contains(got, "plume$") {
			t.Fatalf("喂入提示符后终端应包含 plume$，实际是 %q", got)
		}
	}
	feedPrompt()

	dividerX := func(panelW float32) float32 { return 1240 - kit.CardInset - panelW }
	colsBefore, _ := term.Size()

	// 拖拽右侧面板分界线（先缩窄再拉宽）：拖拽期间不触发终端列数变更，提示符不被清空。
	h.tester.Press(ui.Point{X: dividerX(kit.PanelDefaultWidth), Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: dividerX(340), Y: 300})
	if cols, _ := term.Size(); cols != colsBefore {
		t.Fatalf("拖拽面板缩窄期间终端列数应保持 %d，实际变为 %d", colsBefore, cols)
	}
	if got := term.Text(); !strings.Contains(got, "plume$") {
		t.Fatalf("拖拽面板缩窄期间提示符不应被清空闪烁，实际是 %q", got)
	}
	h.tester.MoveTo(ui.Point{X: dividerX(500), Y: 300})
	if cols, _ := term.Size(); cols != colsBefore {
		t.Fatalf("拖拽面板拉宽期间终端列数应保持 %d，实际变为 %d", colsBefore, cols)
	}
	if got := term.Text(); !strings.Contains(got, "plume$") {
		t.Fatalf("拖拽面板拉宽期间提示符不应被清空闪烁，实际是 %q", got)
	}

	// 松手后一次性提交新宽度，终端列数增大。
	h.tester.Release(ui.Point{X: dividerX(500), Y: 300})
	h.tester.Frame()
	colsAfterPanelDrag, _ := term.Size()
	if colsAfterPanelDrag <= colsBefore {
		t.Fatalf("松手后终端列数应大于拖拽前的 %d，实际是 %d", colsBefore, colsAfterPanelDrag)
	}

	// 侧栏拖拽挤压右侧面板时同样在拖拽期间冻结终端宽度，松手后一次性提交。
	feedPrompt()
	h.tester.Press(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth, Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 340, Y: 300})
	if cols, _ := term.Size(); cols != colsAfterPanelDrag {
		t.Fatalf("拖拽侧栏挤压面板期间终端列数应保持 %d，实际变为 %d", colsAfterPanelDrag, cols)
	}
	if got := term.Text(); !strings.Contains(got, "plume$") {
		t.Fatalf("拖拽侧栏挤压面板期间提示符不应被清空闪烁，实际是 %q", got)
	}
	h.tester.Release(ui.Point{X: kit.RailWidth + 340, Y: 300})
	h.tester.Frame()
	colsAfterSidebarDrag, _ := term.Size()
	if colsAfterSidebarDrag >= colsAfterPanelDrag {
		t.Fatalf("侧栏拖宽挤压松手后终端列数应小于 %d，实际是 %d", colsAfterPanelDrag, colsAfterSidebarDrag)
	}
}
