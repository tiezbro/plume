// sidebar_dual_nav_test.go 回归验证侧栏双自定义导航入口：顶部横向胶囊展开微动效、长按自定义、横向拖拽排序、双入口溢出更多菜单与插件唯一入口位置约束。
package rail

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

func TestSidebarTopNavCapsuleExpandAnimationAndSwitch(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false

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
	tester.Advance(400 * time.Millisecond)
	tester.Frame()

	// 1. 入口一位于「新对话」正上方；默认聊天态「主页」为完整展开 Pill 胶囊（宽>=74，不截断），未选中项呈 34px 纯图标态。
	homeRect, okHome := tester.Find("主页")
	schedRect, okSched := tester.Find("定时任务")
	newChatRect, okNew := tester.Find("新对话")
	if !okHome || !okSched || !okNew {
		t.Fatalf("顶部胶囊导航关键控件缺失：home=%v sched=%v newChat=%v", okHome, okSched, okNew)
	}
	if homeRect.Y+homeRect.H > newChatRect.Y+1 {
		t.Fatalf("顶部胶囊导航栏必须位于「新对话」正上方：home=%+v newChat=%+v", homeRect, newChatRect)
	}
	if homeRect.W < 66 {
		t.Fatalf("默认聊天态下「主页」胶囊应完整展开（宽>=66），实际=%v", homeRect.W)
	}
	if schedRect.W > 36 {
		t.Fatalf("未选中顶部导航项应收缩为紧凑纯图标（宽<=36），实际=%v", schedRect.W)
	}

	// 2. 点击「定时任务」图标：动画中段两者宽度平滑过渡，稳定后「定时任务」展开成胶囊、「主页」收起为纯图标。
	if err := tester.Click("定时任务"); err != nil {
		t.Fatalf("点击顶部导航「定时任务」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != state.SidebarShortcutScheduled {
		t.Fatalf("点击顶部导航应切换至 scheduled 页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}
	tester.Advance(60 * time.Millisecond)
	tester.Frame()
	homeMid, _ := tester.Find("主页")
	schedMid, _ := tester.Find("定时任务")
	if !(homeMid.W < homeRect.W-1 && schedMid.W > schedRect.W+1) {
		t.Fatalf("胶囊切换应呈现平滑过渡中段：home %v->%v, sched %v->%v", homeRect.W, homeMid.W, schedRect.W, schedMid.W)
	}

	tester.Advance(420 * time.Millisecond)
	tester.Frame()
	homeDone, _ := tester.Find("主页")
	schedDone, _ := tester.Find("定时任务")
	if homeDone.W > 36 || schedDone.W < 92 {
		t.Fatalf("动画稳定后应完成胶囊完整展开切换：homeW=%v schedW=%v", homeDone.W, schedDone.W)
	}

	// 3. 点击「主页」纯图标返回聊天主舞台，胶囊重新切回「主页」。
	if err := tester.Click("主页"); err != nil {
		t.Fatalf("点击「主页」图标返回对话失败: %v", err)
	}
	tester.Advance(420 * time.Millisecond)
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("点击「主页」应离开插件独立页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}
	homeBack, _ := tester.Find("主页")
	if homeBack.W < 60 {
		t.Fatalf("切回对话后「主页」应重新展开成胶囊，实际=%v", homeBack.W)
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarTopNavLongPressRightClickAndHorizontalDrag(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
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

	// 1. 长按顶部导航「定时任务」满 420ms 直接弹出统一「自定义侧栏导航」浮层，绝不进入挤走图标的顶栏编辑态，也不误切页！
	rSched, ok := tester.Find("定时任务")
	if !ok {
		t.Fatal("未找到顶部导航「定时任务」")
	}
	sx, sy := rSched.X+rSched.W/2, rSched.Y+rSched.H/2
	tester.MoveTo(ui.Point{X: sx, Y: sy})
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.Advance(450 * time.Millisecond)
	tester.Frame()
	tester.Release(ui.Point{X: sx, Y: sy})
	tester.Frame()
	if !a.SessionList.Shortcuts.TopNavPickerOpen || a.SessionList.Shortcuts.TopNavEditMode || a.SessionList.Shortcuts.EditMode {
		t.Fatalf("长按顶部导航项应直接打开统一自定义浮层且零编辑态残余：topPicker=%v topEdit=%v listEdit=%v",
			a.SessionList.Shortcuts.TopNavPickerOpen, a.SessionList.Shortcuts.TopNavEditMode, a.SessionList.Shortcuts.EditMode)
	}
	if a.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("长按松手不应误切页，实际=%q", a.MainWindow().ActivePluginRailPage)
	}

	// 2. 在统一浮层内移出「SSH 主机」、再点击「恢复默认」、再测试浮层内「上移 SSH 主机」调序，按 Esc 一步关闭零残余编辑态且零 × 闪现。
	if err := tester.Click("从顶部导航移出 SSH 主机"); err != nil {
		t.Fatalf("浮层内移出 SSH 主机失败: %v", err)
	}
	tester.Frame()
	if a.Prefs.IsSidebarTopNavPinned(state.SidebarShortcutSSH) {
		t.Fatal("浮层点击移出后 ssh 应从顶部导航移除")
	}
	if err := tester.Click("恢复默认"); err != nil {
		t.Fatalf("点击恢复默认失败: %v", err)
	}
	tester.Frame()
	if !a.Prefs.IsSidebarTopNavPinned(state.SidebarShortcutSSH) {
		t.Fatal("恢复默认后 ssh 应回到顶部导航")
	}
	if _, legacyBtn := tester.Find("上移 SSH 主机"); legacyBtn {
		t.Fatal("重做后的自定义浮层绝不应保留杂乱的常驻上移按钮")
	}
	// 在统一浮层内直接通过原生指针拖拽将「SSH 主机」拖到「定时任务」上方调序。
	sshRow, okS := tester.AccessByRole(ui.RoleListItem, "SSH 主机")
	schedRow, okT := tester.AccessByRole(ui.RoleListItem, "定时任务")
	if !okS || !okT {
		t.Fatalf("未找到浮层内可拖拽行：ssh=%v sched=%v", okS, okT)
	}
	dragStart := ui.Point{X: sshRow.Bounds.X + 48, Y: sshRow.Bounds.Y + sshRow.Bounds.H/2}
	dragEnd := ui.Point{X: schedRow.Bounds.X + 48, Y: schedRow.Bounds.Y + 4}
	tester.MoveTo(dragStart)
	tester.Press(dragStart, 0)
	tester.MoveTo(ui.Point{X: dragStart.X, Y: dragStart.Y - 10})
	tester.Frame()
	tester.MoveTo(dragEnd)
	tester.Frame()
	tester.Release(dragEnd)
	tester.Frame()
	if got := a.Prefs.ResolvedSidebarTopNav(); !slices.Equal(got, []string{stateprefs.SidebarTopNavHome, state.SidebarShortcutSSH, state.SidebarShortcutScheduled}) {
		t.Fatalf("浮层内拖拽后顶部导航顺序不符：got=%v", got)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if a.SessionList.Shortcuts.HasOverlay() || a.SessionList.Shortcuts.TopNavEditMode || a.SessionList.Shortcuts.EditMode {
		t.Fatalf("按 Esc 应一步关闭统一浮层并保持零编辑态：hasOverlay=%v topEdit=%v listEdit=%v",
			a.SessionList.Shortcuts.HasOverlay(), a.SessionList.Shortcuts.TopNavEditMode, a.SessionList.Shortcuts.EditMode)
	}
	if _, ok := tester.Find("从顶部导航移出 SSH 主机"); ok {
		t.Fatal("关闭统一浮层后顶栏绝不可残留或闪现任何 × 移除角标")
	}
	a.Prefs.ResetAllSidebarNav()
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	tester.Frame()

	// 3. 横向拖拽重排顶部导航非 home 项（「SSH 主机」拖到「定时任务」左侧）。
	rSched2, _ := tester.Find("定时任务")
	rSSH, okSSH := tester.Find("SSH 主机")
	if !okSSH {
		t.Fatal("未找到顶部导航「SSH 主机」")
	}
	tester.MoveTo(ui.Point{X: rSSH.X + rSSH.W/2, Y: rSSH.Y + rSSH.H/2})
	tester.Press(ui.Point{X: rSSH.X + rSSH.W/2, Y: rSSH.Y + rSSH.H/2}, 0)
	tester.MoveTo(ui.Point{X: rSched2.X + 2, Y: rSched2.Y + rSched2.H/2})
	tester.Frame()
	tester.Release(ui.Point{X: rSched2.X + 2, Y: rSched2.Y + rSched2.H/2})
	tester.Frame()
	wantTop := []string{stateprefs.SidebarTopNavHome, state.SidebarShortcutSSH, state.SidebarShortcutScheduled}
	if got := a.Prefs.ResolvedSidebarTopNav(); !slices.Equal(got, wantTop) {
		t.Fatalf("横向拖拽后顶部导航顺序不符：want=%v got=%v", wantTop, got)
	}

	// 4. 右键顶部导航「SSH 主机」并选择「移至快捷列表」，自动实现跨入口互斥迁移。
	if err := tester.RightClick("SSH 主机"); err != nil {
		t.Fatalf("右键顶部导航「SSH 主机」失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("移至快捷列表"); err != nil {
		t.Fatalf("点击「移至快捷列表」失败: %v", err)
	}
	tester.Frame()
	if a.Prefs.IsSidebarTopNavPinned(state.SidebarShortcutSSH) || !a.Prefs.IsSidebarShortcutPinned(state.SidebarShortcutSSH) {
		t.Fatalf("右键迁移后 ssh 应仅在快捷列表：top=%v list=%v", a.Prefs.IsSidebarTopNavPinned(state.SidebarShortcutSSH), a.Prefs.IsSidebarShortcutPinned(state.SidebarShortcutSSH))
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarDualNavOverflowMoreMenus(t *testing.T) {
	fx := newShortcutTestFixture(
		testRailPageEntry{id: "plume.notes", specs: []stateplugins.RailPageSpec{{ID: "notes", Title: "笔记", Icon: icons.FileText, BadgeCount: 2}}},
		testRailPageEntry{id: "plume.metrics", specs: []stateplugins.RailPageSpec{{ID: "metrics", Title: "监控", Icon: icons.Activity}}},
		testRailPageEntry{id: "plume.deploy", specs: []stateplugins.RailPageSpec{{ID: "deploy", Title: "部署", Icon: icons.Cloud}}},
		testRailPageEntry{id: "plume.audit", specs: []stateplugins.RailPageSpec{{ID: "audit", Title: "审计", Icon: icons.Shield}}},
	)
	a := &state.App{SidebarOpen: true}
	// 给顶部导航放 6 项触发横向宽度/数量溢出，同时给快捷列表放 5 项触发纵向数量溢出（>4）。
	fx.add(testRailPageEntry{id: "plume.docs", specs: []stateplugins.RailPageSpec{{ID: "docs", Title: "知识库", Icon: icons.BookOpen, BadgeCount: 4}}})
	a.Prefs.SetSidebarTopNav([]string{stateprefs.SidebarTopNavHome, state.SidebarShortcutScheduled, state.SidebarShortcutSSH, "notes", "metrics", "deploy"})
	a.Prefs.SetSidebarShortcuts([]string{state.SidebarShortcutExtensions, state.SidebarShortcutGallery, state.SidebarShortcutPullRequests, "audit", "docs"})

	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	sidebarW := float32(236)

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, sidebarW, 1, 40)
		})
		BuildSidebarShortcutsPicker(a, h)
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 入口一溢出：末尾应出现「更多顶部导航」图标，且尾部项「部署」隐藏于更多菜单中。
	moreTopRect, okTopMore := tester.Find("更多顶部导航")
	if !okTopMore {
		t.Fatal("入口一超过可见容量时应渲染「更多顶部导航」按钮")
	}
	if moreTopRect.X+moreTopRect.W > sidebarW-6 {
		t.Fatalf("入口一「更多顶部导航」不得溢出侧栏右缘：more=%+v sidebarW=%v", moreTopRect, sidebarW)
	}
	if _, ok := tester.Find("部署"); ok {
		t.Fatal("入口一溢出项「部署」在未打开更多菜单前不应直接露在侧栏")
	}
	if err := tester.Click("更多顶部导航"); err != nil {
		t.Fatalf("点击「更多顶部导航」失败: %v", err)
	}
	tester.Frame()
	if !a.SessionList.Shortcuts.TopMoreOpen || !tester.HasText("部署") {
		t.Fatalf("入口一更多菜单应展开并显示溢出项「部署」：open=%v texts=%q", a.SessionList.Shortcuts.TopMoreOpen, tester.Texts())
	}
	if err := tester.Click("部署"); err != nil {
		t.Fatalf("点击入口一更多菜单中的「部署」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "deploy" || a.SessionList.Shortcuts.TopMoreOpen {
		t.Fatalf("点击溢出项应切页并关闭更多菜单：page=%q open=%v", a.MainWindow().ActivePluginRailPage, a.SessionList.Shortcuts.TopMoreOpen)
	}

	// 2. 入口二溢出（5 项 > 上限 4 项）：第 5 项「知识库」收进「更多快捷功能」行，点击展开菜单并切页。
	if _, ok := tester.Find("知识库"); ok {
		t.Fatal("入口二第 5 项「知识库」在非编辑态应收纳到更多菜单")
	}
	if _, ok := tester.Find("更多快捷功能"); !ok {
		t.Fatal("入口二超过 4 项时底部应渲染「更多快捷功能」入口行")
	}
	if err := tester.Click("更多快捷功能"); err != nil {
		t.Fatalf("点击「更多快捷功能」失败: %v", err)
	}
	tester.Frame()
	if !a.SessionList.Shortcuts.ListMoreOpen || !tester.HasText("知识库") {
		t.Fatalf("入口二更多菜单应展示溢出项「知识库」：open=%v texts=%q", a.SessionList.Shortcuts.ListMoreOpen, tester.Texts())
	}
	if err := tester.Click("知识库"); err != nil {
		t.Fatalf("点击入口二更多菜单中的「知识库」失败: %v", err)
	}
	tester.Frame()
	if a.MainWindow().ActivePluginRailPage != "docs" || a.SessionList.Shortcuts.ListMoreOpen {
		t.Fatalf("点击入口二溢出项应打开 docs 页并关闭菜单：page=%q open=%v", a.MainWindow().ActivePluginRailPage, a.SessionList.Shortcuts.ListMoreOpen)
	}

	// 3. 溢出菜单底部点击「自定义侧栏导航」直接打开统一浮层，可在浮层内直接管理第 5 项「知识库」（上移或移除），关闭即生效。
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("更多快捷功能"); err != nil {
		t.Fatalf("重新点击「更多快捷功能」失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("自定义侧栏导航"); err != nil {
		t.Fatalf("点击更多菜单内「自定义侧栏导航」失败: %v", err)
	}
	tester.Frame()
	if !a.SessionList.Shortcuts.PickerOpen || !tester.HasText("知识库") {
		t.Fatalf("统一自定义浮层应打开并完整展示全部 5 项（含「知识库」）：open=%v", a.SessionList.Shortcuts.PickerOpen)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if _, ok := tester.Find("更多快捷功能"); !ok {
		t.Fatal("关闭统一浮层后入口二仍应稳定展示「更多快捷功能」收纳行")
	}
	assertCleanRailSignals(t, tester)
}

func TestSidebarDualNavPluginPlacementEnforcement(t *testing.T) {
	fx := newShortcutTestFixture(
		testRailPageEntry{id: "plume.toponly", specs: []stateplugins.RailPageSpec{{
			ID: "top-only", Title: "仅顶栏页", Icon: icons.Compass,
			NavPlacement: stateplugins.RailNavPlacementTopBar, DefaultNavSlot: stateplugins.RailNavSlotTopBar,
		}}},
		testRailPageEntry{id: "plume.listonly", specs: []stateplugins.RailPageSpec{{
			ID: "list-only", Title: "仅快捷页", Icon: icons.Briefcase,
			NavPlacement: stateplugins.RailNavPlacementShortcutList, DefaultNavSlot: stateplugins.RailNavSlotShortcutList,
		}}},
	)
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 290, 1, 40)
		})
		BuildSidebarShortcutsPicker(a, h)
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 默认态下，锁定唯一入口的插件自动归属对应入口，不串位。
	v := newView(a, h)
	cat := v.buildShortcutCatalog(locales.In("zh-Hans"))
	topNav, listNav := v.resolveDualNavPinned(cat)
	hasID := func(items []sidebarShortcutItem, id string) bool {
		for _, it := range items {
			if it.ID == id {
				return true
			}
		}
		return false
	}
	if !hasID(topNav, "top-only") || hasID(listNav, "top-only") {
		t.Fatalf("仅顶栏插件必须落入入口一且不出现在入口二：top=%v list=%v", hasID(topNav, "top-only"), hasID(listNav, "top-only"))
	}
	if !hasID(listNav, "list-only") || hasID(topNav, "list-only") {
		t.Fatalf("仅快捷插件必须落入入口二且不出现在入口一：top=%v list=%v", hasID(topNav, "list-only"), hasID(listNav, "list-only"))
	}

	// 2. 即便偏好被手动塞入违规槽位，解析层仍强制执行开发者唯一入口约束。
	a.Prefs.SetSidebarShortcuts([]string{"top-only", "list-only"})
	topNav2, listNav2 := v.resolveDualNavPinned(cat)
	if hasID(listNav2, "top-only") {
		t.Fatal("违反唯一入口约束的 top-only 绝不可出现在入口二")
	}
	a.Prefs.SetSidebarTopNav([]string{stateprefs.SidebarTopNavHome, "list-only"})
	topNav3, _ := v.resolveDualNavPinned(cat)
	if hasID(topNav3, "list-only") {
		t.Fatal("违反唯一入口约束的 list-only 绝不可出现在入口一")
	}
	_ = topNav2

	// 3. 在统一「自定义侧栏导航」浮层中，锁定唯一入口的插件标注「仅顶栏」/「仅快捷」且不提供违规跨区迁移按钮；
	// 移出到「未固定功能」后，仅展示其唯一合法的目标槽位添加按钮。
	a.Prefs.ResetAllSidebarNav()
	a.SessionList.Shortcuts.TopNavPickerOpen = true
	a.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	tester.Frame()
	if !tester.HasText("仅顶栏") || !tester.HasText("仅快捷") {
		t.Fatalf("统一自定义浮层应明确标注唯一入口插件的「仅顶栏」与「仅快捷」，texts=%q", tester.Texts())
	}
	if _, illegal := tester.Find("移至快捷列表 仅顶栏页"); illegal {
		t.Fatal("仅顶栏插件绝不可提供「移至快捷列表」按钮")
	}
	if _, illegal := tester.Find("移至顶部导航 仅快捷页"); illegal {
		t.Fatal("仅快捷插件绝不可提供「移至顶部导航」按钮")
	}
	// 将「仅快捷页」移出后，未固定区只应显示「加入快捷列表」，不得显示「加入顶部导航」。
	if err := tester.Click("从侧栏移出 仅快捷页"); err != nil {
		t.Fatalf("移出「仅快捷页」失败: %v", err)
	}
	tester.Frame()
	if _, illegal := tester.Find("仅快捷页 · 加入顶部导航"); illegal {
		t.Fatal("未固定的仅快捷插件绝不可提供加入顶部导航按钮")
	}
	if err := tester.Click("仅快捷页 · 加入快捷列表"); err != nil {
		t.Fatalf("重新将「仅快捷页」加入快捷列表失败: %v", err)
	}
	tester.Frame()
	if !a.Prefs.IsSidebarShortcutPinned("list-only") || a.Prefs.IsSidebarTopNavPinned("list-only") {
		t.Fatal("仅快捷插件加入后必须位于快捷列表而非顶栏")
	}
	assertCleanRailSignals(t, tester)
}

func dumpEditMotionShot(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_EDIT_MOTION_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建动效截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建动效截图失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatalf("编码动效截图失败: %v", err)
	}
}

func TestSidebarShortcutAddRemoveAndOverflowSmoothNoBounce(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	a.AgentRuntime.SidebarNav.SwitchTo("extensions")
	a.Prefs.SetSidebarShortcuts([]string{state.SidebarShortcutExtensions, state.SidebarShortcutScheduled, state.SidebarShortcutPullRequests, state.SidebarShortcutGallery})
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 248, 1, 40)
		})
		BuildSidebarShortcutsPicker(a, h)
	}, 420, 480)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	tester.Advance(350 * time.Millisecond)
	tester.Frame()

	// 新增第 5 项「SSH 主机」：底部平滑展开「更多快捷功能」行推开「项目」约 32px，绝不出现半透明白雾或逆向抽搐。
	projBeforeAdd, _ := tester.Find("项目")
	a.Prefs.ToggleSidebarShortcut(state.SidebarShortcutSSH)
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	prevY := projBeforeAdd.Y
	for _, ms := range []int{45, 45, 70, 200} {
		tester.Advance(time.Duration(ms) * time.Millisecond)
		tester.Frame()
		projNow, ok := tester.Find("项目")
		if !ok {
			t.Fatal("未找到「项目」")
		}
		if projNow.Y < prevY-0.5 {
			t.Fatalf("展开「更多快捷功能」行时「项目」发生逆向抽搐：prev=%v now=%v", prevY, projNow.Y)
		}
		prevY = projNow.Y
	}
	if prevY <= projBeforeAdd.Y+28 {
		t.Fatalf("新增第 5 项后「更多快捷功能」应平滑推开下方列表约 32px：before=%v after=%v", projBeforeAdd.Y, prevY)
	}
	if _, ok := tester.Find("更多快捷功能"); !ok {
		t.Fatal("5 项快捷功能应稳定展示底端「更多快捷功能」收纳行")
	}

	// 移回 4 项：「更多快捷功能」原地平滑收拢，下方「项目」单调回到原位。
	a.Prefs.ToggleSidebarShortcut(state.SidebarShortcutSSH)
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	for _, ms := range []int{45, 45, 70, 220} {
		tester.Advance(time.Duration(ms) * time.Millisecond)
		tester.Frame()
		projNow, _ := tester.Find("项目")
		if projNow.Y > prevY+0.5 {
			t.Fatalf("收拢「更多快捷功能」时「项目」发生逆向暴跌：prev=%v now=%v", prevY, projNow.Y)
		}
		prevY = projNow.Y
	}
	if math.Abs(float64(prevY-projBeforeAdd.Y)) > 1 {
		t.Fatalf("收拢后「项目」应精准回位：want=%v got=%v", projBeforeAdd.Y, prevY)
	}
	assertCleanRailSignals(t, tester)
}
