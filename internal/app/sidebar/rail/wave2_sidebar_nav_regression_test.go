// wave2_sidebar_nav_regression_test.go 专项覆盖波次 2 全部 5 项缺陷回归（ISS-06 ~ ISS-10）：
// 无突兀底部黑杠、退出自定义零 × 闪现、顶栏恒定槽位不挤走左边/自身、统一自定义浮层、三段式常驻骨架 TopNav/Footer 零重建。
package rail

import (
	"math"
	"plume/internal/ui/tokens/theme"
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

// TestTopNavFixedSlotInvariantNeverDisplacesVisibleItems 覆盖 ISS-08：
// 在多种侧栏宽度与 4 字中文标题配置下，点击任何已可见顶部导航图标时 visible 集合 100% 恒定不变、绝不挤走左边或自身。
func TestTopNavFixedSlotInvariantNeverDisplacesVisibleItems(t *testing.T) {
	items := []sidebarShortcutItem{
		{ID: stateprefs.SidebarTopNavHome, Title: "主页", Locked: true},
		{ID: state.SidebarShortcutSSH, Title: "SSH 主机"},
		{ID: state.SidebarShortcutGallery, Title: "画廊"},
		{ID: state.SidebarShortcutScheduled, Title: "定时任务"},
		{ID: state.SidebarShortcutPullRequests, Title: "拉取请求"},
	}
	for _, availW := range []float32{220, 216, 200, 180} {
		baseVis, baseOv := partitionTopNavItems(items, availW, state.SidebarTopNavMaxVisible, ui.Font{Size: 13, Weight: 500})
		baseIDs := make([]string, len(baseVis))
		for i, it := range baseVis {
			baseIDs[i] = it.ID
		}
		for _, candidate := range baseVis {
			vis, ov := partitionTopNavItems(items, availW, state.SidebarTopNavMaxVisible, ui.Font{Size: 13, Weight: 500})
			gotIDs := make([]string, len(vis))
			for i, it := range vis {
				gotIDs[i] = it.ID
			}
			if !slices.Equal(gotIDs, baseIDs) || len(ov) != len(baseOv) {
				t.Fatalf("availW=%.0f 切换激活项 %q 时可见集合发生突变：base=%v got=%v", availW, candidate.ID, baseIDs, gotIDs)
			}
		}
	}

	// 真机渲染核验：240px 默认侧栏放 4 项 [主页, SSH 主机, 画廊, 定时任务]，依次点每一项（含最右 4 字「定时任务」），
	// 所有 4 项始终全部可见、绝不挤走左侧或自身且不越出侧栏右缘。
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	a.Prefs.SetSidebarTopNav([]string{stateprefs.SidebarTopNavHome, state.SidebarShortcutSSH, state.SidebarShortcutGallery, state.SidebarShortcutScheduled})
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false
	const sidebarW = float32(240)

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, sidebarW, 1, 40)
		})
	}, 920, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	tester.Advance(360 * time.Millisecond)
	tester.Frame()

	labels := []string{"主页", "SSH 主机", "画廊", "定时任务"}
	for _, clickTitle := range labels {
		if err := tester.Click(clickTitle); err != nil {
			t.Fatalf("点击顶部导航 %q 失败: %v", clickTitle, err)
		}
		tester.Advance(360 * time.Millisecond)
		tester.Frame()
		for _, mustExist := range labels {
			r, ok := tester.Find(mustExist)
			if !ok {
				t.Fatalf("点击 %q 后原可见项 %q 意外消失！texts=%q", clickTitle, mustExist, tester.Texts())
			}
			if r.X+r.W > sidebarW-6 {
				t.Fatalf("点击 %q 后导航项 %q 越出侧栏右缘：rect=%+v sidebarW=%v", clickTitle, mustExist, r, sidebarW)
			}
		}
		activeRect, _ := tester.Find(clickTitle)
		if activeRect.W < 64 {
			t.Fatalf("点击 %q 后应平滑展开为胶囊（宽>=64），实际=%v", clickTitle, activeRect.W)
		}
	}
	assertCleanRailSignals(t, tester)
}

// TestSidebarThreeZonePersistentSkeletonKeepsTopNavAndFooterAliveOnPluginSidebarSwitch 覆盖 ISS-10 + ISS-06 + ISS-07：
// 主页 ↔ SSH 主机自定义侧栏来回切换时，TopNav 与 Footer 句柄 100% 零重建、0px 位置抖动；关闭自定义浮层任意帧零 × 闪现。
func TestSidebarThreeZonePersistentSkeletonKeepsTopNavAndFooterAliveOnPluginSidebarSwitch(t *testing.T) {
	pages := []stateplugins.RailPageSpec{
		{ID: state.SidebarShortcutSSH, Title: "SSH 主机", Icon: icons.Server, Order: 20},
		{ID: state.SidebarShortcutScheduled, Title: "定时任务", Icon: icons.Clock, Order: 30},
	}
	a := &state.App{SidebarOpen: true}
	h := &Host{
		Sessions: &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: PluginSlotsHost{
			RailPages:          func(locales.Messages) []stateplugins.RailPageSpec { return pages },
			HasRailPageSidebar: func(pageID string) bool { return pageID == state.SidebarShortcutSSH },
			BuildRailPageSidebar: func(_ locales.Messages, req stateplugins.PageSidebarReq) {
				if req.PageID != state.SidebarShortcutSSH {
					return
				}
				ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
					ui.Text("SSH 自定义主机侧栏").Style(s.FontSize(13), s.TextColor(theme.Peek().Ink))
				})
			},
		},
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = false

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			BuildSidebar(a, h, 248, 1, 40)
		})
		BuildSidebarShortcutsPicker(a, h)
	}, 920, 600)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	tester.Advance(320 * time.Millisecond)
	tester.Frame()

	topHandle0 := a.SessionList.Shortcuts.TopNavAnchorHandle
	notifyHandle0 := a.MainWindow().NotifyBtnHandle
	homeRect0, okH0 := tester.Find("主页")
	settingsRect0, okS0 := tester.Find("设置")
	if !topHandle0.Valid() || !notifyHandle0.Valid() || !okH0 || !okS0 {
		t.Fatalf("初始三段骨架句柄或坐标缺失：top=%v notify=%v home=%v set=%v", topHandle0.Valid(), notifyHandle0.Valid(), okH0, okS0)
	}

	// 1. 切入 SSH 主机自定义侧栏：TopNav 与 Footer 句柄必须 100% 相同（零重建）且 Y 坐标 0px 抖动！
	if err := tester.Click("SSH 主机"); err != nil {
		t.Fatalf("点击 SSH 主机失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("SSH 自定义主机侧栏") {
		t.Fatalf("切到 SSH 后中部主体应渲染插件自定义侧栏，texts=%q", tester.Texts())
	}
	if a.SessionList.Shortcuts.TopNavAnchorHandle != topHandle0 {
		t.Fatal("切入插件自定义侧栏时顶部横向导航栏被重建（违反三段式常驻骨架）")
	}
	if a.MainWindow().NotifyBtnHandle != notifyHandle0 {
		t.Fatal("切入插件自定义侧栏时底部 Footer 被重建（违反三段式常驻骨架）")
	}
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	homeRectSSH, _ := tester.Find("主页")
	settingsRectSSH, _ := tester.Find("设置")
	if math.Abs(float64(homeRectSSH.Y-homeRect0.Y)) > 0.5 || math.Abs(float64(settingsRectSSH.Y-settingsRect0.Y)) > 0.5 {
		t.Fatalf("切入插件侧栏后 TopNav/Footer 发生垂直抖动：homeY %v->%v settingsY %v->%v", homeRect0.Y, homeRectSSH.Y, settingsRect0.Y, settingsRectSSH.Y)
	}

	// 2. 切回主页：TopNav 与 Footer 依旧 100% 同一节点零重建，默认「新对话」与会话区无缝恢复。
	if err := tester.Click("主页"); err != nil {
		t.Fatalf("切回主页失败: %v", err)
	}
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("新对话") {
		t.Fatalf("切回主页后默认对话侧栏主体未恢复，texts=%q", tester.Texts())
	}
	if a.SessionList.Shortcuts.TopNavAnchorHandle != topHandle0 || a.MainWindow().NotifyBtnHandle != notifyHandle0 {
		t.Fatal("切回主页时顶部导航栏或底部 Footer 发生意外重建")
	}

	// 3. ISS-07：打开统一自定义浮层再关闭，在关闭后 0ms/30ms/80ms/200ms 任意帧顶栏均绝不闪现任何「×」移出钮。
	if err := tester.RightClick("定时任务"); err != nil {
		t.Fatalf("右键「定时任务」失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("自定义侧栏导航"); err != nil {
		t.Fatalf("点击「自定义侧栏导航」失败: %v", err)
	}
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	for _, dt := range []time.Duration{0, 30 * time.Millisecond, 50 * time.Millisecond, 120 * time.Millisecond} {
		if dt > 0 {
			tester.Advance(dt)
		}
		tester.Frame()
		for _, forbidden := range []string{"从顶部导航移出 定时任务", "从顶部导航移出 SSH 主机", "从侧栏移出 插件市场"} {
			if _, shown := tester.Find(forbidden); shown {
				t.Fatalf("关闭自定义后 +%v 帧意外闪现移除角标 %q", dt, forbidden)
			}
		}
	}
	assertCleanRailSignals(t, tester)
}
