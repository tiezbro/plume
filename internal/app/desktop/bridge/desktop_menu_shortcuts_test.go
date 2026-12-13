package bridge

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
)

func findMenuItemByLabel(items []*mygo.MenuItem, label string) *mygo.MenuItem {
	for _, it := range items {
		if it == nil {
			continue
		}
		if it.Label == label {
			return it
		}
		if sub := findMenuItemByLabel(it.Submenu, label); sub != nil {
			return sub
		}
	}
	return nil
}

func TestApplicationMenuGitShortcutIsRAndCmdBIgnoredInStandalonePages(t *testing.T) {
	m := locales.In("zh-Hans")
	a := &state.App{
		SidebarOpen: true,
	}
	menu := BuildApplicationMenuFor(m, nil, a, nil, func() {})
	if menu == nil {
		t.Fatal("BuildApplicationMenuFor 不应返回 nil")
	}
	gitItem := findMenuItemByLabel(menu.Items(), m.MenuGitPanel())
	if gitItem == nil {
		t.Fatalf("应用菜单应包含「%s」项", m.MenuGitPanel())
	}
	if gitItem.Accelerator != "CmdOrCtrl+Shift+R" {
		t.Fatalf("Git 面板菜单快捷键应为 CmdOrCtrl+Shift+R，实际=%q", gitItem.Accelerator)
	}

	sidebarItem := findMenuItemByLabel(menu.Items(), m.MenuToggleSidebar())
	if sidebarItem == nil || sidebarItem.Accelerator != "CmdOrCtrl+B" {
		t.Fatalf("侧栏切换菜单项异常：%+v", sidebarItem)
	}
}

type fakeFocusWin struct {
	nativeFocused bool
	onFocusFn     func()
	onBlurFn      func()
	updates       int
}

func (w *fakeFocusWin) IsFocused() bool { return w.nativeFocused }
func (w *fakeFocusWin) OnFocus(fn func()) func() {
	w.onFocusFn = fn
	return func() { w.onFocusFn = nil }
}
func (w *fakeFocusWin) OnBlur(fn func()) func() { w.onBlurFn = fn; return func() { w.onBlurFn = nil } }
func (w *fakeFocusWin) Update(fn func()) {
	w.updates++
	if fn != nil {
		fn()
	}
}

func TestMainWindowFocusBridgeHandlesBlurImmediately(t *testing.T) {
	popoutNotified := 0
	focusCallback := 0
	a := &state.App{
		Overlays: state.OverlayUIState{ShiftHeld: true},
	}
	h := &Host{
		OnMainWindowFocused: func() { focusCallback++ },
		NotifyPopoutWindows: func() { popoutNotified++ },
	}
	win := &fakeFocusWin{nativeFocused: true}
	offFocus, offBlur := bindMainWindowFocusBridge(a, h, win)
	defer offFocus()
	defer offBlur()

	if !a.Host.IsWindowFocused() {
		t.Fatal("初始聚焦窗口应返回 true")
	}

	// 即使系统原生 win.IsFocused() 延迟一帧尚未变成 false，OnBlur 当帧仍必须立刻返回 false 并经 Update 通知弹出窗与浮层域。
	win.onBlurFn()
	if a.Host.IsWindowFocused() {
		t.Fatal("OnBlur 触发后 IsWindowFocused 必须立即返回 false")
	}
	if a.Overlays.ShiftHeld {
		t.Fatal("OnBlur 触发后应清零 ShiftHeld")
	}
	if win.updates == 0 || popoutNotified == 0 {
		t.Fatalf("OnBlur 应立即触发 Update 与弹出窗刷新：updates=%d pop=%d", win.updates, popoutNotified)
	}

	// 重新获焦后立即恢复为 true 并通知 OnMainWindowFocused。
	win.onFocusFn()
	if !a.Host.IsWindowFocused() || focusCallback != 1 {
		t.Fatalf("OnFocus 后应恢复聚焦态并调用 OnMainWindowFocused：focused=%v cb=%d", a.Host.IsWindowFocused(), focusCallback)
	}
}

func TestWindowsCaptionButtonsMyGo1InteractionAndReactivity(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	minClicks, maxClicks, closeClicks := 0, 0, 0
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		(&view{App: a}).buildWindowsCaptionButtonsContent(
			38, "testwin", false,
			func() { minClicks++ },
			func() { maxClicks++ },
			func() { closeClicks++ },
		)
	}, 260, 60)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if err := tester.Click(m.WindowMinimizeLabel()); err != nil {
		t.Fatalf("点击最小化按钮失败：%v", err)
	}
	if err := tester.Click(m.WindowMaximizeLabel()); err != nil {
		t.Fatalf("点击最大化按钮失败：%v", err)
	}
	if err := tester.Click(m.WindowCloseLabel()); err != nil {
		t.Fatalf("点击关闭按钮失败：%v", err)
	}
	if minClicks != 1 || maxClicks != 1 || closeClicks != 1 {
		t.Fatalf("窗口控制钮回调次数异常：min=%d max=%d close=%d", minClicks, maxClicks, closeClicks)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("检测到 Untracked 信号读取: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("检测到 OwnedWrites 违规写入: %v", w)
	}
	if sf := tester.StaticEffects(); len(sf) > 0 {
		t.Fatalf("检测到 StaticEffects 死监听: %v", sf)
	}
}

func TestNewChatBridgeActionUsesOpenLooseNewChatOverOpenSession(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.Overlays.CmdK.Open = true
	a.Settings.SettingsOpen = true
	looseCalls := 0
	openSessionCalls := 0
	v := &view{
		App: a,
		host: &Host{
			OpenLooseNewChat: func() { looseCalls++ },
			OpenSession:      func(string) { openSessionCalls++ },
		},
	}
	if !v.triggerNewChatAction() {
		t.Fatal("无阻塞模态时菜单/托盘新对话动作应放行")
	}
	if looseCalls != 1 || openSessionCalls != 0 {
		t.Fatalf("原生菜单/托盘新对话应优先调用 OpenLooseNewChat：loose=%d openSession=%d", looseCalls, openSessionCalls)
	}
	if a.Overlays.CmdK.Open || a.Settings.SettingsOpen {
		t.Fatalf("触发新对话后应关闭设置与 Cmd+K：cmdk=%v settings=%v", a.Overlays.CmdK.Open, a.Settings.SettingsOpen)
	}
}
