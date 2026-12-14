package rail

import (
	"cmp"
	"math"
	"slices"
	"testing"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type testRailPageEntry struct {
	id      string
	enabled bool
	specs   []stateplugins.RailPageSpec
}

type testRailPagesFixture struct {
	entries []*testRailPageEntry
}

func newShortcutTestFixture(extra ...testRailPageEntry) *testRailPagesFixture {
	fx := &testRailPagesFixture{
		entries: []*testRailPageEntry{
			{id: "plume.scheduled", enabled: true, specs: []stateplugins.RailPageSpec{{ID: state.SidebarShortcutScheduled, Title: "定时任务", Icon: icons.Clock, BadgeCount: 2, Order: 30}}},
			{id: "plume.image", enabled: true, specs: []stateplugins.RailPageSpec{{ID: state.SidebarShortcutGallery, Title: "画廊", Icon: icons.Images, Order: 40}}},
			{id: "plume.pr", enabled: true, specs: []stateplugins.RailPageSpec{{ID: state.SidebarShortcutPullRequests, Title: "拉取请求", Icon: icons.GitPullRequestArrow, BadgeCount: 3, Order: 25}}},
			{id: "plume.ssh", enabled: true, specs: []stateplugins.RailPageSpec{{ID: state.SidebarShortcutSSH, Title: "SSH 主机", Icon: icons.Server, BadgeCount: 1, Order: 40}}},
		},
	}
	for _, item := range extra {
		cp := item
		cp.enabled = true
		fx.entries = append(fx.entries, &cp)
	}
	return fx
}

func (f *testRailPagesFixture) add(entry testRailPageEntry) {
	cp := entry
	cp.enabled = true
	f.entries = append(f.entries, &cp)
}

func (f *testRailPagesFixture) setEnabled(id string, enabled bool) {
	for _, entry := range f.entries {
		if entry.id == id {
			entry.enabled = enabled
		}
	}
}

func (f *testRailPagesFixture) railPages(_ locales.Messages) []stateplugins.RailPageSpec {
	var out []stateplugins.RailPageSpec
	for _, entry := range f.entries {
		if entry.enabled {
			out = append(out, entry.specs...)
		}
	}
	slices.SortStableFunc(out, func(a, b stateplugins.RailPageSpec) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func (f *testRailPagesFixture) pluginSlotsHost() PluginSlotsHost {
	return PluginSlotsHost{
		RailPages: f.railPages,
	}
}

func TestSidebarShortcutsIdleCleanLongPressRightClickStablePickerAndDrag(t *testing.T) {
	fx := newShortcutTestFixture()
	openNewCount := 0
	a := &state.App{
		SidebarOpen: true,
	}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
		OpenSession:     func(string) { openNewCount++ },
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 248, 1, 40)
		})
		BuildSidebarShortcutsPicker(a, h)
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 平时悬停快捷区完全零干扰：不出现虚线「+」槽，不露出单行「×」，下方「项目」不抖动。
	projBefore, ok := tester.Find("项目")
	if !ok {
		t.Fatal("未找到「项目」分区标题")
	}
	extRect, ok := tester.Find("插件市场")
	if !ok {
		t.Fatal("未找到「插件市场」行")
	}
	tester.MoveTo(ui.Point{X: extRect.X + 24, Y: extRect.Y + extRect.H/2})
	tester.Advance(500 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find("自定义侧栏功能"); ok {
		t.Fatal("普通悬停快捷项时绝不应弹出虚线「+」自定义槽")
	}
	if _, ok := tester.Find("从侧栏移出 插件市场"); ok {
		t.Fatal("普通悬停快捷项时绝不应露出单行移除「×」按钮")
	}
	projHover, _ := tester.Find("项目")
	if math.Abs(float64(projHover.Y-projBefore.Y)) > 0.5 {
		t.Fatalf("普通悬停快捷区不应挤压下方列表导致跳动：before=%v hover=%v", projBefore.Y, projHover.Y)
	}

	// 2. 长按任意快捷行 420ms 直接呼出统一稳锚「自定义侧栏导航」浮层（零残余编辑态、零虚线槽、不误切页）。
	galRect, ok := tester.Find("画廊")
	if !ok {
		t.Fatal("未找到「画廊」行")
	}
	gx, gy := galRect.X+24, galRect.Y+galRect.H/2
	tester.MoveTo(ui.Point{X: gx, Y: gy})
	tester.Press(ui.Point{X: gx, Y: gy}, 0)
	tester.Advance(200 * time.Millisecond)
	tester.Frame()
	if a.SessionList.Shortcuts.PickerOpen {
		t.Fatal("长按仅 200ms 时不应提前打开自定义浮层")
	}
	tester.Advance(260 * time.Millisecond)
	tester.Frame()
	tester.Release(ui.Point{X: gx, Y: gy})
	tester.Frame()
	if !a.SessionList.Shortcuts.PickerOpen || a.SessionList.Shortcuts.EditMode || a.SessionList.Shortcuts.TopNavEditMode {
		t.Fatalf("长按满 420ms 应直接打开统一自定义浮层且零编辑态：picker=%v edit=%v topEdit=%v",
			a.SessionList.Shortcuts.PickerOpen, a.SessionList.Shortcuts.EditMode, a.SessionList.Shortcuts.TopNavEditMode)
	}
	if a.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("长按松手不应误激活画廊独立页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}

	// 3. 在统一浮层中增删快捷项与跨区迁移时，浮层 Y 坐标 0px 漂移！
	picker0, ok4 := tester.AccessByRole(ui.RoleDialog, "自定义侧栏导航")
	if !ok4 {
		t.Fatal("未找到统一「自定义侧栏导航」浮层")
	}
	for _, clickLabel := range []string{"拉取请求 · 加入快捷列表", "移至快捷列表 SSH 主机", "从侧栏移出 画廊"} {
		if err := tester.Click(clickLabel); err != nil {
			t.Fatalf("在浮层点击 %q 失败: %v", clickLabel, err)
		}
		tester.Frame()
		pickerNow, okP := tester.AccessByRole(ui.RoleDialog, "自定义侧栏导航")
		if !okP {
			t.Fatalf("点击 %q 后自定义浮层意外关闭", clickLabel)
		}
		if math.Abs(float64(pickerNow.Bounds.Y-picker0.Bounds.Y)) > 0.5 {
			t.Fatalf("增删项(%s)时浮层 Y 坐标必须纹丝不动：picker0=%v pickerNow=%v",
				clickLabel, picker0.Bounds.Y, pickerNow.Bounds.Y)
		}
	}

	// 4. 点「恢复默认」恢复双区默认，按 Esc 一步关闭浮层且零残余编辑态。
	if err := tester.Click("恢复默认"); err != nil {
		t.Fatalf("点击「恢复默认」失败: %v", err)
	}
	tester.Frame()
	if a.Prefs.HasCustomSidebarShortcuts() || a.Prefs.HasCustomSidebarTopNav() {
		t.Fatal("恢复默认后双区自定义状态均应复位为 false")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if a.SessionList.Shortcuts.HasOverlay() || a.SessionList.Shortcuts.EditMode || a.SessionList.Shortcuts.TopNavEditMode {
		t.Fatalf("按 Esc 应一步关闭统一浮层并清理所有状态：hasOverlay=%v edit=%v topEdit=%v",
			a.SessionList.Shortcuts.HasOverlay(), a.SessionList.Shortcuts.EditMode, a.SessionList.Shortcuts.TopNavEditMode)
	}

	// 5. 右键「画廊」弹出上下文菜单，点击「从侧栏移出」；右键「新对话」弹出上下文菜单进入统一浮层。
	a.Prefs.ResetAllSidebarNav()
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	tester.Frame()
	if err := tester.RightClick("画廊"); err != nil {
		t.Fatalf("右键「画廊」失败: %v", err)
	}
	tester.Frame()
	if a.SessionList.Shortcuts.ContextMenu == nil || !tester.HasText("自定义侧栏导航") || !tester.HasText("从侧栏移出") {
		t.Fatalf("右键快捷项应弹出含统一自定义与移出的上下文菜单，texts=%q", tester.Texts())
	}
	if err := tester.Click("从侧栏移出"); err != nil {
		t.Fatalf("点击右键菜单「从侧栏移出」失败: %v", err)
	}
	tester.Frame()
	if a.Prefs.IsSidebarShortcutPinned(state.SidebarShortcutGallery) {
		t.Fatal("点击右键菜单「从侧栏移出」后应移除画廊")
	}

	// 右键「新对话」弹出上下文菜单并点「自定义侧栏导航」。
	if err := tester.RightClick("新对话"); err != nil {
		t.Fatalf("右键「新对话」失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("自定义侧栏导航"); err != nil {
		t.Fatalf("点击「新对话」右键菜单「自定义侧栏导航」失败: %v", err)
	}
	tester.Frame()
	if !a.SessionList.Shortcuts.PickerOpen {
		t.Fatal("经「新对话」右键菜单应直接打开统一自定义浮层")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	// 6. 长按「新对话」420ms 同样可打开统一自定义浮层，且不误触发新建会话。
	rNew, _ := tester.Find("新对话")
	tester.MoveTo(ui.Point{X: rNew.X + 24, Y: rNew.Y + rNew.H/2})
	tester.Press(ui.Point{X: rNew.X + 24, Y: rNew.Y + rNew.H/2}, 0)
	tester.Advance(450 * time.Millisecond)
	tester.Frame()
	tester.Release(ui.Point{X: rNew.X + 24, Y: rNew.Y + rNew.H/2})
	tester.Frame()
	if !a.SessionList.Shortcuts.PickerOpen || openNewCount != 0 {
		t.Fatalf("长按「新对话」420ms 应打开统一自定义浮层且不误新建会话：picker=%v openNew=%d", a.SessionList.Shortcuts.PickerOpen, openNewCount)
	}
	a.SessionList.Shortcuts.PickerOpen = false
	a.Prefs.ResetAllSidebarNav()
	a.Prefs.ToggleSidebarShortcut(state.SidebarShortcutPullRequests)
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	tester.Frame()

	// 7. 静息态短按直接切页、再点切回；按住拖动直接重排且不误触发长按或切页。
	if err := tester.Click("定时任务"); err != nil {
		t.Fatalf("短按「定时任务」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != state.SidebarShortcutScheduled {
		t.Fatalf("短按应打开 scheduled 页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}
	if err := tester.Click("定时任务"); err != nil {
		t.Fatalf("再次短按「定时任务」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("再次短按当前激活项应切回聊天，实际=%q", a.MainWindow().ActivePluginRailPage)
	}

	rExt, ok1 := tester.Find("插件市场")
	rPR, ok2 := tester.Find("拉取请求")
	if !ok1 || !ok2 {
		t.Fatalf("未找到拖拽起止项：ok=%v/%v", ok1, ok2)
	}
	tester.MoveTo(ui.Point{X: rExt.X + 24, Y: rExt.Y + rExt.H/2})
	tester.Press(ui.Point{X: rExt.X + 24, Y: rExt.Y + rExt.H/2}, 0)
	tester.MoveTo(ui.Point{X: rExt.X + 24, Y: rPR.Y + rPR.H - 2})
	tester.Frame()
	tester.Release(ui.Point{X: rExt.X + 24, Y: rPR.Y + rPR.H - 2})
	tester.Frame()
	wantReordered := []string{state.SidebarShortcutGallery, state.SidebarShortcutPullRequests, state.SidebarShortcutExtensions}
	if got := a.Prefs.ResolvedSidebarShortcuts(); !slices.Equal(got, wantReordered) {
		t.Fatalf("拖拽重排顺序不匹配：want=%v got=%v", wantReordered, got)
	}
	if a.SessionList.Shortcuts.EditMode || a.AgentRuntime.SidebarNav.IsExtensions() {
		t.Fatal("拖拽重排松手不应误进编辑态或打开插件市场")
	}

	// 8. 插件热停用自动隐藏，热重启后自动恢复。
	fx.setEnabled("plume.image", false)
	a.Signals.Notify(kit.DomainSidebar, kit.DomainPlugins)
	tester.Frame()
	if _, ok := tester.Find("画廊"); ok {
		t.Fatal("停用插件后快捷项应自动隐藏")
	}
	fx.setEnabled("plume.image", true)
	a.Signals.Notify(kit.DomainSidebar, kit.DomainPlugins)
	tester.Frame()
	if _, ok := tester.Find("画廊"); !ok {
		t.Fatal("重新启用插件后应自动恢复先前固定项")
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarShortcutsEnterExitCollapseAnimation(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{
		SidebarOpen: true,
	}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	// 非减弱动效：验证新增项自 0 平滑展开、移出项原地平滑收拢，而非硬闪现/硬蒸发。
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 248, 1, 40)
		})
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	projIdle, _ := tester.Find("项目")

	// 新增「拉取请求」：100ms 时下方「项目」应处于平滑过渡中间位，400ms 后稳定落位（+32px）。
	a.Prefs.ToggleSidebarShortcut(state.SidebarShortcutPullRequests)
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	tester.Advance(90 * time.Millisecond)
	tester.Frame()
	projMid, _ := tester.Find("项目")
	tester.Advance(350 * time.Millisecond)
	tester.Frame()
	projDone, _ := tester.Find("项目")
	if !(projMid.Y > projIdle.Y+2 && projMid.Y < projDone.Y-2) {
		t.Fatalf("新增快捷项应通过平滑高度过渡推开下方列表：idle=%v mid=%v done=%v", projIdle.Y, projMid.Y, projDone.Y)
	}

	// 移出「画廊」：90ms 时应处于收拢中段（仍在原地保活 LeavingCollapses），400ms 后彻底收拢消失。
	a.Prefs.ToggleSidebarShortcut(state.SidebarShortcutGallery)
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	tester.Advance(90 * time.Millisecond)
	tester.Frame()
	projExitMid, _ := tester.Find("项目")
	if !(projExitMid.Y < projDone.Y-2 && projExitMid.Y > projIdle.Y+2) {
		t.Fatalf("移出快捷项应原地平滑收拢：done=%v exitMid=%v idle=%v", projDone.Y, projExitMid.Y, projIdle.Y)
	}
	tester.Advance(350 * time.Millisecond)
	tester.Frame()
	projExitDone, _ := tester.Find("项目")
	if math.Abs(float64(projExitDone.Y-projIdle.Y)) > 1 {
		t.Fatalf("移出动画结束后应回到原高度：want=%v got=%v", projIdle.Y, projExitDone.Y)
	}
	if len(a.SessionList.Shortcuts.LeavingCollapses) != 0 {
		t.Fatalf("退场动画完成后应清理 LeavingCollapses，剩余=%v", a.SessionList.Shortcuts.LeavingCollapses)
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarShortcutsNarrowWindowAutoClosesDrawer(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{
		SidebarOpen: true,
	}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		BuildSidebarDrawer(a, h, 40)
	}, 640, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	if err := tester.Click("画廊"); err != nil {
		t.Fatalf("窄窗抽屉点击「画廊」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != state.SidebarShortcutGallery || a.SidebarOpen {
		t.Fatalf("窄窗抽屉点击快捷功能后应打开页面并自动收起抽屉：page=%q open=%v", a.MainWindow().ActivePluginRailPage, a.SidebarOpen)
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarFooterToolsNotifySkinAndUpdate(t *testing.T) {
	skinHits := 0
	updateHits := 0
	a := &state.App{SidebarOpen: true}
	a.Host.Upd.Status = state.UpdateReady
	a.Host.Upd.Version = "2.5.0"
	h := &Host{
		Sessions:                &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		HasUpdateIndicator:      func() bool { return true },
		OpenSkinStudio:          func() { skinHits++ },
		OpenUpdateDialog:        func() { updateHits++ },
		UnreadNotificationCount: func() int { return 2 },
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 248, 1, 40)
		})
	}, 360, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	m := locales.In("zh-Hans")
	skinRect, ok := tester.Find(m.SkinStudioTitle())
	if !ok {
		t.Fatal("左下角底栏应包含换肤工坊图标按钮")
	}
	tester.MoveTo(ui.Point{X: skinRect.X + skinRect.W/2, Y: skinRect.Y + skinRect.H/2})
	tester.Frame()
	if !a.SkinStudio.RailHovered {
		t.Fatal("悬停左下角换肤工坊按钮应置位 SkinStudio.RailHovered 以触发快捷换肤浮层")
	}
	if err := tester.Click(m.SkinStudioTitle()); err != nil {
		t.Fatalf("点击左下角换肤工坊按钮失败: %v", err)
	}
	if skinHits != 1 {
		t.Fatalf("点击换肤工坊按钮应触发 OpenSkinStudio，实际=%d", skinHits)
	}

	if err := tester.Click(m.RailNotifications()); err != nil {
		t.Fatalf("点击左下角通知按钮失败: %v", err)
	}
	tester.Frame()
	if !a.MainWindow().NotifyOpen {
		t.Fatal("点击左下角通知按钮应打开通知中心浮层")
	}
	if err := tester.Click(m.RailNotifications()); err != nil {
		t.Fatalf("再次点击左下角通知按钮失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().NotifyOpen {
		t.Fatal("再次点击通知按钮应关闭通知中心浮层")
	}

	if err := tester.Click(m.RailUpdateLabel()); err != nil {
		t.Fatalf("点击左下角更新按钮失败: %v", err)
	}
	if updateHits != 1 {
		t.Fatalf("点击左下角更新按钮应打开独立更新弹窗，实际=%d", updateHits)
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarShortcutsPickerMinimalSingleLineStyle(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{
		SidebarOpen: true,
	}
	a.SessionList.Shortcuts.PickerOpen = true
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}

	for _, dark := range []bool{false, true} {
		p := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
		p.Reduced = true

		tester := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				BuildSidebar(a, h, 248, 1, 40)
			})
			BuildSidebarShortcutsPicker(a, h)
		}, 920, 560)
		tester.SetLocale("zh-Hans")
		t.Cleanup(func() { tester.SetLocale("") })
		tester.Frame()
		tester.Frame()

		picker, ok := tester.AccessByRole(ui.RoleDialog, "自定义侧栏导航")
		if !ok {
			t.Fatalf("dark=%v 未找到统一「自定义侧栏导航」浮层", dark)
		}
		if picker.Bounds.W > 290 {
			t.Fatalf("dark=%v 统一自定义侧栏浮层应为紧凑宽度（<=290），实际=%v", dark, picker.Bounds.W)
		}
		if !tester.HasText("顶部导航栏") || !tester.HasText("快捷列表") || !tester.HasText("未固定功能") {
			t.Fatalf("dark=%v 统一浮层应清晰展示三分区，texts=%q", dark, tester.Texts())
		}

		// 验证无浅蓝图标底托：整张浮层不应出现饱和蓝色装饰块。
		img := tester.Image()
		bluePixels := 0
		for y := int(picker.Bounds.Y) + 2; y < int(picker.Bounds.Y+picker.Bounds.H)-2; y++ {
			for x := int(picker.Bounds.X) + 2; x < int(picker.Bounds.X+picker.Bounds.W)-2; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
				if b8-r8 > 32 && b8-g8 > 14 {
					bluePixels++
				}
			}
		}
		if bluePixels > 0 {
			t.Fatalf("dark=%v 统一自定义侧栏浮层不应残留蓝色底托块装饰，检测到蓝色像素=%d", dark, bluePixels)
		}

		// 验证显式点击「拉取请求 · 加入快捷列表」立即生效。
		if err := tester.Click("拉取请求 · 加入快捷列表"); err != nil {
			t.Fatalf("dark=%v 点击加入快捷列表失败: %v", dark, err)
		}
		tester.Frame()
		if !a.Prefs.IsSidebarShortcutPinned(state.SidebarShortcutPullRequests) {
			t.Fatalf("dark=%v 点击后应将拉取请求固定到快捷列表", dark)
		}
		assertCleanRailSignals(t, tester)
		a.Prefs.ResetAllSidebarNav()
	}
}

func TestSidebarFreshDefaultPrefsCanonicalExtCatalogAndEnglishLocale(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	v := newView(a, h)

	zhCat := v.buildShortcutCatalog(locales.In("zh-Hans"))
	topNav, shortcuts := v.resolveDualNavPinned(zhCat)
	gotTop := make([]string, len(topNav))
	for i, it := range topNav {
		gotTop[i] = it.ID
	}
	wantTop := []string{state.SidebarTopNavHome, state.SidebarShortcutScheduled, state.SidebarShortcutSSH}
	if !slices.Equal(gotTop, wantTop) {
		t.Fatalf("全新默认 Preferences 顶部导航解析不符：want=%v got=%v", wantTop, gotTop)
	}
	gotList := make([]string, len(shortcuts))
	for i, it := range shortcuts {
		gotList[i] = it.ID
	}
	wantList := []string{state.SidebarShortcutExtensions, state.SidebarShortcutGallery}
	if !slices.Equal(gotList, wantList) {
		t.Fatalf("全新默认 Preferences 快捷列表解析不符：want=%v got=%v", wantList, gotList)
	}

	en := locales.In("en")
	enCat := v.buildShortcutCatalog(en)
	byID := make(map[string]sidebarShortcutItem, len(enCat))
	for _, it := range enCat {
		byID[it.ID] = it
	}
	wantEN := map[string]struct {
		title string
		desc  string
	}{
		state.SidebarShortcutScheduled:    {title: en.EnvSectionWakeups(), desc: en.SidebarNavScheduledDesc()},
		state.SidebarShortcutGallery:      {title: en.GalleryPageTitle(), desc: en.SidebarNavGalleryDesc()},
		state.SidebarShortcutSSH:          {title: en.SshRailTitle(), desc: en.SidebarNavSSHDesc()},
		state.SidebarShortcutPullRequests: {title: en.PrPageTitle(), desc: en.SidebarNavPullRequestsDesc()},
	}
	hasHan := func(text string) bool {
		for _, r := range text {
			if unicode.Is(unicode.Han, r) {
				return true
			}
		}
		return false
	}
	for id, want := range wantEN {
		got, ok := byID[id]
		if !ok {
			t.Fatalf("英文侧栏目录缺少内置页 %q", id)
		}
		if got.Title != want.title || got.Description != want.desc {
			t.Fatalf("英文侧栏条目 %q 不符：got=(%q,%q) want=(%q,%q)", id, got.Title, got.Description, want.title, want.desc)
		}
		if hasHan(got.Title) || hasHan(got.Tooltip) || hasHan(got.Description) {
			t.Fatalf("英文侧栏条目 %q 残留中文：%+v", id, got)
		}
	}
}
