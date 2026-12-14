// sidebar_body_slide_test.go 验证侧栏主体方案 A「轻推淡入」的方向切换、110ms 退场卸载、220ms 收敛、同主体零位移、连点折返、减弱动效瞬切及抽屉隔离。
package rail

import (
	"fmt"
	"math"
	"testing"
	"time"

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

// slideStubSidebarSpec 为切换动画测试提供带可点击满宽按钮的自定义侧栏页面夹具。
type slideStubSidebarSpec struct {
	pageID      string
	headerText  string
	actionLabel string
	clicked     int
}

func (sb *slideStubSidebarSpec) build(req stateplugins.PageSidebarReq) {
	ui.Column().Key(req.KeyPrefix+"slide-stub-"+sb.pageID).Style(s.Grow(1), s.Width(s.Fill), s.Padding(8, 10), s.Gap(6)).Children(func() {
		ui.Text(sb.headerText).Style(s.FontSize(13), s.TextColor(theme.Peek().Ink))
		btn := ui.ButtonBase().Key(req.KeyPrefix+"slide-stub-btn-"+sb.pageID).Style(
			s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Radius(theme.Peek().RBtn), s.Cursor(s.CursorPointer),
		).Label(sb.actionLabel)
		btn.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Text(sb.actionLabel).Style(s.FontSize(13), s.TextColor(theme.Peek().Ink), s.SingleLine(true))
			})
		})
		btn.OnClick(func() { sb.clicked++ })
	})
}

type slideTestFixture struct {
	app    *state.App
	host   *Host
	pr     *slideStubSidebarSpec
	ssh    *slideStubSidebarSpec
	opened string
}

func newSlideTestFixture(t *testing.T, sessionCount int) *slideTestFixture {
	t.Helper()
	pr := &slideStubSidebarSpec{pageID: state.SidebarShortcutPullRequests, headerText: "PR 侧栏头部", actionLabel: "PR 侧栏操作"}
	ssh := &slideStubSidebarSpec{pageID: state.SidebarShortcutSSH, headerText: "SSH 侧栏头部", actionLabel: "SSH 侧栏操作"}
	pages := []stateplugins.RailPageSpec{
		{ID: state.SidebarShortcutPullRequests, Title: "拉取请求", Tooltip: "拉取请求", Icon: icons.GitPullRequestArrow, Order: 10},
		{ID: state.SidebarShortcutSSH, Title: "SSH 主机", Tooltip: "SSH 主机", Icon: icons.Server, Order: 20},
		{ID: state.SidebarShortcutScheduled, Title: "定时任务", Tooltip: "定时任务", Icon: icons.Clock, Order: 30},
	}
	sidebars := map[string]*slideStubSidebarSpec{
		pr.pageID:  pr,
		ssh.pageID: ssh,
	}

	sessions := make([]session.Summary, 0, max(1, sessionCount))
	for i := range max(1, sessionCount) {
		sessions = append(sessions, session.Summary{
			ID:        fmt.Sprintf("s%d", i+1),
			Title:     fmt.Sprintf("常规聊天会话 %d", i+1),
			UpdatedAt: int64(1700000000 - i*60),
		})
	}
	fx := &slideTestFixture{pr: pr, ssh: ssh}
	fx.app = &state.App{SidebarOpen: true, Sessions: sessions}
	fx.app.Prefs.SetSidebarTopNav([]string{state.SidebarTopNavHome, state.SidebarShortcutPullRequests, state.SidebarShortcutSSH, state.SidebarShortcutScheduled})
	fx.app.Prefs.SetSidebarShortcuts([]string{state.SidebarShortcutExtensions})
	fx.host = &Host{
		Sessions: &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: PluginSlotsHost{
			RailPages: func(locales.Messages) []stateplugins.RailPageSpec { return pages },
			HasRailPageSidebar: func(pageID string) bool {
				_, ok := sidebars[pageID]
				return ok
			},
			BuildRailPageSidebar: func(_ locales.Messages, req stateplugins.PageSidebarReq) {
				if sb, ok := sidebars[req.PageID]; ok {
					sb.build(req)
				}
			},
		},
		OpenSession: func(id string) { fx.opened = id },
	}
	return fx
}

func newPermanentSidebarTester(t *testing.T, a *state.App, h *Host, reduced bool, sidebarW float32) *ui.Tester {
	t.Helper()
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = reduced
	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				BuildSidebar(a, h, sidebarW, 1, 40)
			})
		})
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	return tester
}

func mustFind(t *testing.T, tester *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tester.Find(label)
	if !ok {
		t.Fatalf("未找到控件 %q，当前文本=%q", label, tester.Texts())
	}
	return r
}

func mustClick(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("点击 %q 失败: %v", label, err)
	}
}

func stepFrame(tester *ui.Tester, d time.Duration) {
	if d > 16*time.Millisecond {
		tester.Advance(d - 16*time.Millisecond)
		return
	}
	if d > 0 {
		tester.Advance(d)
		return
	}
	tester.Frame()
}

// shiftX 返回经视口可能裁切后控件相对静置位的水平位移（向左为负、向右为正）。
func shiftX(cur, rest ui.Rect) float32 {
	if cur.X < rest.X {
		// 左侧被裁切或左移时以右缘差为准，避免左缘被 Clip 夹住。
		return (cur.X + cur.W) - (rest.X + rest.W)
	}
	return cur.X - rest.X
}

// assertNudgedLeft 断言控件处于方案 A 向左轻移范围内（-maxDist <= shift <= -minDist）。
func assertNudgedLeft(t *testing.T, label string, cur, rest ui.Rect, minDist, maxDist float32) {
	t.Helper()
	dx := shiftX(cur, rest)
	if cur.W <= 0 || dx > -minDist || dx < -maxDist {
		t.Fatalf("%s 应处于向左轻推范围 [-%.1f, -%.1f]：dx=%.2f cur=%+v rest=%+v", label, maxDist, minDist, dx, cur, rest)
	}
}

// assertNudgedRight 断言控件处于方案 A 向右轻移范围内（minDist <= shift <= maxDist）。
func assertNudgedRight(t *testing.T, label string, cur, rest ui.Rect, minDist, maxDist float32) {
	t.Helper()
	dx := shiftX(cur, rest)
	if cur.W <= 0 || dx < minDist || dx > maxDist {
		t.Fatalf("%s 应处于向右轻推范围 [%.1f, %.1f]：dx=%.2f cur=%+v rest=%+v", label, minDist, maxDist, dx, cur, rest)
	}
}

func assertRectNear(t *testing.T, label string, got, want ui.Rect, tol float64) {
	t.Helper()
	if math.Abs(float64(got.X-want.X)) > tol || math.Abs(float64(got.Y-want.Y)) > tol || math.Abs(float64(got.W-want.W)) > tol {
		t.Fatalf("%s 坐标应归位/静止：got=%+v want=%+v tol=%.1f", label, got, want, tol)
	}
}

func TestSidebarBodySlideDirectionAndStaticChrome(t *testing.T) {
	const sidebarW = float32(248)
	fx := newSlideTestFixture(t, 24)
	tester := newPermanentSidebarTester(t, fx.app, fx.host, false, sidebarW)
	stepFrame(tester, 300*time.Millisecond)

	m := locales.In("zh-Hans")
	homeRest := mustFind(t, tester, "主页")
	newChatRest := mustFind(t, tester, m.MenuNewChat())
	settingsRest := mustFind(t, tester, m.SettingsTitle())
	if math.Abs(float64(newChatRest.X-10)) > 0.5 || math.Abs(float64(newChatRest.Y-86)) > 0.5 {
		t.Fatalf("默认主体「新对话」应与原位置 0px 齐平（X=10, Y=86），实际=%+v", newChatRest)
	}

	// 验证绝对定位面板内的默认会话列表可正常滚轮滚动且可点击。
	firstSess := mustFind(t, tester, "常规聊天会话 1")
	tester.Wheel(ui.Point{X: firstSess.X + firstSess.W/2, Y: firstSess.Y + firstSess.H/2}, 0, 120, false, 0)
	stepFrame(tester, 300*time.Millisecond)
	if fx.app.SidebarScroll == nil || fx.app.SidebarScroll.Y() <= 0 {
		var sy float32
		if fx.app.SidebarScroll != nil {
			sy = fx.app.SidebarScroll.Y()
		}
		t.Fatalf("默认主体内 NativeScroll 应可正常滚动，scrollY=%v", sy)
	}
	mustClick(t, tester, "常规聊天会话 5")
	if fx.opened != "s5" {
		t.Fatalf("默认主体滚动后点击会话应正常打开 s5，实际=%q", fx.opened)
	}

	assertChromeStatic := func(phase string) {
		t.Helper()
		homeNow := mustFind(t, tester, "主页")
		if math.Abs(float64(homeNow.X-homeRest.X)) > 0.5 || math.Abs(float64(homeNow.Y-homeRest.Y)) > 0.5 {
			t.Fatalf("%s 顶部导航胶囊坐标不应移动：rest=%+v now=%+v", phase, homeRest, homeNow)
		}
		assertRectNear(t, phase+" 底部设置栏", mustFind(t, tester, m.SettingsTitle()), settingsRest, 0.5)
	}

	// 1. 向右切：主页(0) -> pr(1)
	mustClick(t, tester, "拉取请求")
	stepFrame(tester, 55*time.Millisecond)
	assertNudgedLeft(t, "主页->PR 退场默认层(55ms)", mustFind(t, tester, m.MenuNewChat()), newChatRest, 2, sidebarSlideExitDist+0.5)
	assertNudgedRight(t, "主页->PR 入场 PR 层(55ms)", mustFind(t, tester, "PR 侧栏操作"), newChatRest, 3, sidebarSlideEnterDist+0.5)
	assertChromeStatic("主页->PR 中段")

	// 超过 110ms（120ms）退场旧层应立即卸载，入场层仍在收尾轻推（< 220ms）。
	stepFrame(tester, 65*time.Millisecond)
	if _, still := tester.Find(m.MenuNewChat()); still {
		t.Fatal("主页->PR 120ms（>110ms）后默认退场层应已卸载")
	}
	assertNudgedRight(t, "主页->PR 入场 PR 层(120ms)", mustFind(t, tester, "PR 侧栏操作"), newChatRest, 0.5, sidebarSlideEnterDist)

	// 超过 220ms（240ms）应完全收敛归位。
	stepFrame(tester, 120*time.Millisecond)
	prRest := mustFind(t, tester, "PR 侧栏操作")
	if math.Abs(float64(prRest.X-10)) > 0.5 || math.Abs(float64(prRest.W-newChatRest.W)) > 0.5 {
		t.Fatalf("PR 收敛后应归位到 X=10 且满宽：got=%+v wantW=%v", prRest, newChatRest.W)
	}
	mustClick(t, tester, "PR 侧栏操作")
	if fx.pr.clicked != 1 {
		t.Fatalf("PR 收敛后点击交互应正常，clicked=%d", fx.pr.clicked)
	}

	// 2. 继续向右切：pr(1) -> ssh(2)
	mustClick(t, tester, "SSH 主机")
	stepFrame(tester, 55*time.Millisecond)
	assertNudgedLeft(t, "PR->SSH 退场 PR 层", mustFind(t, tester, "PR 侧栏操作"), prRest, 2, sidebarSlideExitDist+0.5)
	assertNudgedRight(t, "PR->SSH 入场 SSH 层", mustFind(t, tester, "SSH 侧栏操作"), prRest, 3, sidebarSlideEnterDist+0.5)
	assertChromeStatic("PR->SSH 中段")

	stepFrame(tester, 65*time.Millisecond)
	if _, still := tester.Find("PR 侧栏操作"); still {
		t.Fatal("PR->SSH 120ms 后 PR 退场层应已卸载")
	}
	stepFrame(tester, 120*time.Millisecond)
	sshRest := mustFind(t, tester, "SSH 侧栏操作")
	if math.Abs(float64(sshRest.X-10)) > 0.5 {
		t.Fatalf("SSH 收敛后应归位到 X=10：got=%+v", sshRest)
	}

	// 3. 向左切回：ssh(2) -> 主页(0)
	mustClick(t, tester, "主页")
	stepFrame(tester, 55*time.Millisecond)
	assertNudgedRight(t, "SSH->主页 退场 SSH 层", mustFind(t, tester, "SSH 侧栏操作"), sshRest, 2, sidebarSlideExitDist+0.5)
	assertNudgedLeft(t, "SSH->主页 入场默认层", mustFind(t, tester, m.MenuNewChat()), newChatRest, 3, sidebarSlideEnterDist+0.5)
	assertChromeStatic("SSH->主页 中段")

	stepFrame(tester, 65*time.Millisecond)
	if _, still := tester.Find("SSH 侧栏操作"); still {
		t.Fatal("SSH->主页 120ms 后 SSH 退场层应已卸载")
	}
	stepFrame(tester, 120*time.Millisecond)
	assertRectNear(t, "SSH->主页 收敛归位", mustFind(t, tester, m.MenuNewChat()), newChatRest, 0.5)
	assertCleanRailSignals(t, tester)
}

func TestSidebarBodySlideSkipsSameBodyAndTracksNavOrder(t *testing.T) {
	const sidebarW = float32(248)
	fx := newSlideTestFixture(t, 1)
	tester := newPermanentSidebarTester(t, fx.app, fx.host, false, sidebarW)
	stepFrame(tester, 300*time.Millisecond)

	m := locales.In("zh-Hans")
	newChatRest := mustFind(t, tester, m.MenuNewChat())

	// 主页(0) -> 定时任务(3) -> 插件市场(列表) -> 定时任务(3)：同为默认主体，全程零位移。
	for _, target := range []string{"定时任务", "插件市场", "定时任务"} {
		mustClick(t, tester, target)
		for _, step := range []time.Duration{0, 40 * time.Millisecond, 80 * time.Millisecond, 200 * time.Millisecond} {
			stepFrame(tester, step)
			assertRectNear(t, "同主体切换("+target+")新对话静止", mustFind(t, tester, m.MenuNewChat()), newChatRest, 0.5)
		}
	}

	// 停在定时任务(order=3)后点左侧 SSH 主机(order=2)：因 navOrder 已同步为 3，应向左切（SSH 从左入，默认向右撤）。
	mustClick(t, tester, "SSH 主机")
	stepFrame(tester, 55*time.Millisecond)
	assertNudgedRight(t, "定时任务->SSH 退场默认层", mustFind(t, tester, m.MenuNewChat()), newChatRest, 2, sidebarSlideExitDist+0.5)
	assertNudgedLeft(t, "定时任务->SSH 入场 SSH 层", mustFind(t, tester, "SSH 侧栏操作"), newChatRest, 3, sidebarSlideEnterDist+0.5)
	assertCleanRailSignals(t, tester)
}

func TestSidebarBodySlideRapidInterruptAndTurnaround(t *testing.T) {
	const sidebarW = float32(248)
	fx := newSlideTestFixture(t, 1)
	tester := newPermanentSidebarTester(t, fx.app, fx.host, false, sidebarW)
	stepFrame(tester, 300*time.Millisecond)

	m := locales.In("zh-Hans")
	newChatRest := mustFind(t, tester, m.MenuNewChat())

	// 1. 三页连点打断：主页(0) -> pr(1) -> [55ms] -> ssh(2)
	mustClick(t, tester, "拉取请求")
	stepFrame(tester, 55*time.Millisecond)
	prMid := mustFind(t, tester, "PR 侧栏操作")
	if prMid.X <= newChatRest.X+3 {
		t.Fatalf("中段 PR 应在右侧轻推中：rect=%+v", prMid)
	}

	mustClick(t, tester, "SSH 主机")
	prInterrupt := mustFind(t, tester, "PR 侧栏操作")
	if math.Abs(float64(prInterrupt.X-prMid.X)) > 1.5 {
		t.Fatalf("三页连点打断瞬间 PR 应承接当前中段位置而非闪回 0：mid=%+v interrupt=%+v", prMid, prInterrupt)
	}
	stepFrame(tester, 55*time.Millisecond)
	prOut55, sshIn55 := mustFind(t, tester, "PR 侧栏操作"), mustFind(t, tester, "SSH 侧栏操作")
	if shiftX(prOut55, newChatRest) >= shiftX(prInterrupt, newChatRest)-2 {
		t.Fatalf("三页连点后 PR 应顺势向左撤出：before=%+v after=%+v", prInterrupt, prOut55)
	}
	assertNudgedRight(t, "连点后 SSH 入场层", sshIn55, newChatRest, 3, sidebarSlideEnterDist+0.5)

	stepFrame(tester, 65*time.Millisecond)
	if _, hasPR := tester.Find("PR 侧栏操作"); hasPR {
		t.Fatal("三页连点 120ms 后 PR 退场层应已卸载")
	}

	stepFrame(tester, 120*time.Millisecond)
	if _, hasDef := tester.Find(m.MenuNewChat()); hasDef {
		t.Fatal("三页连点收敛后不应残留默认层")
	}
	sshDone := mustFind(t, tester, "SSH 侧栏操作")
	if math.Abs(float64(sshDone.X-10)) > 0.5 || math.Abs(float64(sshDone.W-newChatRest.W)) > 0.5 {
		t.Fatalf("三页连点收敛后 SSH 应精准归位：got=%+v", sshDone)
	}

	// 2. 快速折返打断（A -> B -> A）：20ms 时 SSH 位移 > 18px，折返时应顺势继续向右撤出绝不倒车。
	mustClick(t, tester, "主页")
	stepFrame(tester, 260*time.Millisecond)

	mustClick(t, tester, "SSH 主机")
	stepFrame(tester, 20*time.Millisecond)
	sshMid2 := mustFind(t, tester, "SSH 侧栏操作")

	mustClick(t, tester, "主页")
	sshRev0 := mustFind(t, tester, "SSH 侧栏操作")
	if math.Abs(float64(sshRev0.X-sshMid2.X)) > 1.5 {
		t.Fatalf("折返瞬间 SSH 应承接原位零跳变：%v -> %v", sshMid2.X, sshRev0.X)
	}

	stepFrame(tester, 55*time.Millisecond)
	sshRev55, defRev55 := mustFind(t, tester, "SSH 侧栏操作"), mustFind(t, tester, m.MenuNewChat())
	if sshRev55.X <= sshRev0.X+2 {
		t.Fatalf("折返 55ms 退场 SSH 应顺势继续向右撤出绝不倒车：sshX %v -> %v", sshRev0.X, sshRev55.X)
	}
	assertNudgedLeft(t, "折返 55ms 入场默认层", defRev55, newChatRest, 3, sidebarSlideEnterDist+0.5)

	stepFrame(tester, 65*time.Millisecond)
	if _, stillSSH := tester.Find("SSH 侧栏操作"); stillSSH {
		t.Fatal("折返 120ms 后 SSH 退场层应已卸载")
	}
	stepFrame(tester, 120*time.Millisecond)
	assertRectNear(t, "折返收敛默认面板归位", mustFind(t, tester, m.MenuNewChat()), newChatRest, 0.5)
	assertCleanRailSignals(t, tester)
}

func TestSidebarBodySlideReducedMotionInstantCut(t *testing.T) {
	const sidebarW = float32(248)
	fx := newSlideTestFixture(t, 1)
	tester := newPermanentSidebarTester(t, fx.app, fx.host, true, sidebarW)

	m := locales.In("zh-Hans")
	newChatRest := mustFind(t, tester, m.MenuNewChat())

	mustClick(t, tester, "拉取请求")
	tester.Frame()
	if _, still := tester.Find(m.MenuNewChat()); still {
		t.Fatal("减弱动效切换后不应残留默认退场层")
	}
	prNow := mustFind(t, tester, "PR 侧栏操作")
	if math.Abs(float64(prNow.X-10)) > 0.5 || math.Abs(float64(prNow.W-newChatRest.W)) > 0.5 {
		t.Fatalf("减弱动效切换后 PR 应即刻满宽归位：got=%+v wantW=%v", prNow, newChatRest.W)
	}

	mustClick(t, tester, "主页")
	tester.Frame()
	if _, still := tester.Find("PR 侧栏操作"); still {
		t.Fatal("减弱动效切回主页后不应残留 PR 退场层")
	}
	assertRectNear(t, "减弱动效切回主页归位", mustFind(t, tester, m.MenuNewChat()), newChatRest, 0.5)
	assertCleanRailSignals(t, tester)
}

func TestSidebarBodySlideDrawerIsolation(t *testing.T) {
	const sidebarW = float32(248)
	fx := newSlideTestFixture(t, 1)
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false

	permTester := newPermanentSidebarTester(t, fx.app, fx.host, false, sidebarW)
	drawerTester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			BuildSidebarDrawer(fx.app, fx.host, 40)
		})
	}, 520, 560)
	drawerTester.SetLocale("zh-Hans")
	t.Cleanup(func() { drawerTester.SetLocale("") })
	drawerTester.Frame()

	stepFrame(permTester, 300*time.Millisecond)
	stepFrame(drawerTester, 300*time.Millisecond)

	m := locales.In("zh-Hans")
	mustFind(t, permTester, m.MenuNewChat())
	drawerRest := mustFind(t, drawerTester, m.MenuNewChat())

	// 切换至 PR 页：常驻侧栏先推进至收敛，抽屉按自身独立时钟仍停留在 55ms 双层中段，验证零状态串扰。
	fx.app.OpenPluginRailPage(state.SidebarShortcutPullRequests)
	fx.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	permTester.Frame()
	drawerTester.Frame()

	stepFrame(permTester, 260*time.Millisecond)
	if _, still := permTester.Find(m.MenuNewChat()); still {
		t.Fatal("常驻侧栏 260ms 后应已收敛")
	}

	stepFrame(drawerTester, 55*time.Millisecond)
	assertNudgedLeft(t, "抽屉向右切退场层", mustFind(t, drawerTester, m.MenuNewChat()), drawerRest, 2, sidebarSlideExitDist+0.5)
	assertNudgedRight(t, "抽屉向右切入场层", mustFind(t, drawerTester, "PR 侧栏操作"), drawerRest, 3, sidebarSlideEnterDist+0.5)

	stepFrame(drawerTester, 65*time.Millisecond)
	if _, still := drawerTester.Find(m.MenuNewChat()); still {
		t.Fatal("抽屉 120ms 后退场层应已卸载")
	}
	stepFrame(drawerTester, 120*time.Millisecond)
	drawerPRDone := mustFind(t, drawerTester, "PR 侧栏操作")
	if math.Abs(float64(drawerPRDone.X-drawerRest.X)) > 0.5 || math.Abs(float64(drawerPRDone.W-drawerRest.W)) > 0.5 {
		t.Fatalf("抽屉收敛后 PR 面板应归位到抽屉左内边距：got=%+v rest=%+v", drawerPRDone, drawerRest)
	}

	// 抽屉切回主页（向左切）：验证独立反向轻推与收敛归位。
	fx.app.LeavePluginRailPage()
	fx.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
	drawerTester.Frame()
	stepFrame(drawerTester, 55*time.Millisecond)
	assertNudgedRight(t, "抽屉切回退场 PR 层", mustFind(t, drawerTester, "PR 侧栏操作"), drawerPRDone, 2, sidebarSlideExitDist+0.5)
	assertNudgedLeft(t, "抽屉切回入场默认层", mustFind(t, drawerTester, m.MenuNewChat()), drawerRest, 3, sidebarSlideEnterDist+0.5)

	stepFrame(drawerTester, 65*time.Millisecond)
	if _, still := drawerTester.Find("PR 侧栏操作"); still {
		t.Fatal("抽屉切回 120ms 后 PR 退场层应已卸载")
	}
	stepFrame(drawerTester, 120*time.Millisecond)
	assertRectNear(t, "抽屉切回收敛默认面板归位", mustFind(t, drawerTester, m.MenuNewChat()), drawerRest, 0.5)
	assertCleanRailSignals(t, permTester)
	assertCleanRailSignals(t, drawerTester)
}
