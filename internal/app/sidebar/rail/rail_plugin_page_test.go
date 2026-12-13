package rail

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestTopToolbarOrderAndSearchClick(t *testing.T) {
	cmdKHits := 0
	toggledSidebar := 0
	a := &state.App{SidebarOpen: true}
	h := &Host{
		ToggleCmdK:         func() { cmdKHits++ },
		ToggleSidebarClean: func() { toggledSidebar++ },
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			BuildTopToolbarForPage(a, h, 82, 40, true, nil)
		})
	}, 420, 80)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	m := locales.In("zh-Hans")
	toggle, ok1 := tester.Find(m.ToolbarCollapseSidebar(kit.ShortcutLabel("B")))
	back, ok2 := tester.Find(m.ToolbarBack())
	forward, ok3 := tester.Find(m.ToolbarForward())
	search, ok4 := tester.Find(m.RailSearch())
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("顶栏应按顺序包含侧栏/后退/前进/搜索按钮：ok=%v/%v/%v/%v texts=%q", ok1, ok2, ok3, ok4, tester.Texts())
	}
	if !(toggle.X < back.X && back.X < forward.X && forward.X < search.X) {
		t.Fatalf("顶栏按钮顺序应为 [侧栏] [后退] [前进] [搜索]：toggle=%v back=%v forward=%v search=%v", toggle, back, forward, search)
	}
	if err := tester.Click(m.RailSearch()); err != nil {
		t.Fatalf("点击顶栏搜索按钮失败：%v", err)
	}
	if cmdKHits != 1 {
		t.Fatalf("点击搜索按钮应触发 ToggleCmdK，实际=%d", cmdKHits)
	}
	if err := tester.Click(m.ToolbarCollapseSidebar(kit.ShortcutLabel("B"))); err != nil {
		t.Fatalf("点击侧栏开关失败：%v", err)
	}
	if toggledSidebar != 1 {
		t.Fatalf("点击侧栏开关应触发 ToggleSidebarClean，实际=%d", toggledSidebar)
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarBottomLeftSettingsOpensModal(t *testing.T) {
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions:           &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		HasUpdateIndicator: func() bool { return true },
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			BuildSidebar(a, h, 248, 1, 40)
		})
	}, 320, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	m := locales.In("zh-Hans")
	newChat, ok1 := tester.Find(m.MenuNewChat())
	settingsBtn, ok2 := tester.Find(m.SettingsTitle())
	if !ok1 || !ok2 {
		t.Fatalf("侧栏应包含顶部「新对话」与左下角「设置」按钮：ok=%v/%v texts=%q", ok1, ok2, tester.Texts())
	}
	if settingsBtn.Y <= newChat.Y+360 || settingsBtn.Y+settingsBtn.H < 520 {
		t.Fatalf("设置按钮应固定贴底于侧栏左下角：newChat=%v settings=%v", newChat, settingsBtn)
	}
	if err := tester.Click(m.SettingsTitle()); err != nil {
		t.Fatalf("点击左下角设置按钮失败：%v", err)
	}
	if !a.Settings.SettingsOpen {
		t.Fatal("点击侧栏左下角设置按钮应打开设置弹窗")
	}
	assertCleanRailSignals(t, tester)
}

type stubPageSidebarPlugin struct {
	stubShortcutPlugin
	sidebarPageID string
	clicked       int
}

func (st *stubPageSidebarPlugin) HasRailPageSidebar(pageID string) bool {
	return pageID == st.sidebarPageID
}

func (st *stubPageSidebarPlugin) BuildRailPageSidebar(_ locales.Messages, req state.PageSidebarReq) {
	ui.Column().Key(req.KeyPrefix+"stub-custom-sb").Style(
		s.Grow(1), s.Width(s.Fill), s.Padding(8, 10), s.Gap(6),
	).Children(func() {
		ui.Text("插件自定义侧栏头部").Style(s.FontSize(13), s.TextColor(theme.Peek().Ink))
		btn := ui.ButtonBase().Key(req.KeyPrefix+"stub-custom-sb-act").Style(
			s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Radius(theme.Peek().RBtn), s.Cursor(s.CursorPointer),
		).Label("执行侧栏动作")
		btn.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Text("触发动作").Style(s.FontSize(13), s.TextColor(theme.Peek().Ink), s.SingleLine(true))
			})
		})
		btn.OnClick(func() { st.clicked++ })
	})
}

func TestSidebarCustomPluginPageSidebarTakeoverAndRestore(t *testing.T) {
	reg := stateplugins.NewRegistry()
	sshStub := &stubPageSidebarPlugin{
		stubShortcutPlugin: stubShortcutPlugin{
			id: "plume.ssh",
			specs: []stateplugins.RailPageSpec{{
				ID: "ssh", Title: "SSH 主机", Tooltip: "SSH 主机", Icon: icons.Server, Order: 10,
			}},
		},
		sidebarPageID: "ssh",
	}
	schedStub := &stubShortcutPlugin{
		id: "plume.scheduled",
		specs: []stateplugins.RailPageSpec{{
			ID: "scheduled", Title: "定时任务", Tooltip: "定时任务", Icon: icons.Clock, Order: 20,
		}},
	}
	if err := reg.Register(sshStub); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(schedStub); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		SidebarOpen: true,
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		Sessions:    []session.Summary{{ID: "s1", Title: "普通聊天记录"}},
	}
	a.Prefs.SetSidebarTopNav([]string{state.SidebarTopNavHome, "ssh", "scheduled"})
	h := &Host{Sessions: &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }}}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			BuildSidebar(a, h, 248, 1, 40)
		})
	}, 1200, 600)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 默认主页态：显示「新对话」与聊天记录，不显示插件自定义侧栏。
	m := locales.In("zh-Hans")
	if !tester.HasText(m.MenuNewChat()) || !tester.HasText("普通聊天记录") || tester.HasText("插件自定义侧栏头部") {
		t.Fatalf("默认主页态应展示常规会话侧栏，got=%v", tester.Texts())
	}

	// 2. 点击顶部导航「SSH 主机」切入声明了自定义侧栏的页面：
	//    保留顶部导航栏（主页/SSH 主机）与左下角「设置」，主体替换为插件自定义侧栏。
	if err := tester.Click("SSH 主机"); err != nil {
		t.Fatalf("点击顶部导航 SSH 主机失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "ssh" {
		t.Fatalf("期望切换到 ssh 页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}
	if tester.HasText(m.MenuNewChat()) || tester.HasText("普通聊天记录") {
		t.Fatalf("切入自定义侧栏页后应替换默认新对话与聊天列表，got=%v", tester.Texts())
	}
	if !tester.HasText("插件自定义侧栏头部") || !tester.HasText(m.SettingsTitle()) {
		t.Fatalf("自定义侧栏页应展示插件自定义侧栏并保留底部设置栏，got=%v", tester.Texts())
	}
	if err := tester.Click("执行侧栏动作"); err != nil {
		t.Fatalf("点击插件自定义侧栏按钮失败: %v", err)
	}
	tester.Frame()
	if sshStub.clicked != 1 {
		t.Fatalf("期望插件侧栏按钮点击 1 次，实际=%d", sshStub.clicked)
	}

	// 3. 窄窗抽屉同样渲染自定义侧栏。
	drawerTester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			BuildSidebarDrawer(a, h, 40)
		})
	}, 520, 600)
	drawerTester.SetLocale("zh-Hans")
	drawerTester.Frame()
	if !drawerTester.HasText("插件自定义侧栏头部") || drawerTester.HasText(m.MenuNewChat()) {
		t.Fatalf("窄窗抽屉应同样呈现插件自定义侧栏，got=%v", drawerTester.Texts())
	}
	assertCleanRailSignals(t, drawerTester)

	// 4. 切到未声明自定义侧栏的「定时任务」页：自动回落默认会话侧栏。
	if err := tester.Click("定时任务"); err != nil {
		t.Fatalf("点击定时任务失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.MenuNewChat()) || !tester.HasText("普通聊天记录") || tester.HasText("插件自定义侧栏头部") {
		t.Fatalf("未自定义侧栏的插件页应恢复默认会话侧栏，got=%v", tester.Texts())
	}

	// 5. 切回「SSH 主机」再点「主页」：完整恢复默认会话侧栏。
	_ = tester.Click("SSH 主机")
	tester.Frame()
	if !tester.HasText("插件自定义侧栏头部") {
		t.Fatal("重新切入 SSH 主机应再次显示自定义侧栏")
	}
	if err := tester.Click("主页"); err != nil {
		t.Fatalf("点击主页切回失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "" || !tester.HasText(m.MenuNewChat()) || !tester.HasText("普通聊天记录") {
		t.Fatalf("点击主页后应完整恢复默认会话侧栏，page=%q texts=%v", a.MainWindow().ActivePluginRailPage, tester.Texts())
	}
	assertCleanRailSignals(t, tester)
}
