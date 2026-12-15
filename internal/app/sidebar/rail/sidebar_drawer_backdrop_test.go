// sidebar_drawer_backdrop_test.go 回归验证窄窗侧栏抽屉点击内部空白区不穿透关闭抽屉、
// 切换深浅主题后护盾保持生效、RoleNavigation 不暴露 ActionPress，且点击抽屉外暗幕正常关闭。
package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

const railAccessActionPress uint8 = 1 << 0

func TestSidebarDrawerClickInsideDoesNotCloseAndBackdropCloses(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{
		SidebarOpen: true,
		Prefs:       state.Preferences{ReduceMotion: "on"},
	}
	h := &Host{
		Sessions:        &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
		PluginSlotsHost: fx.pluginSlotsHost(),
	}
	darkSig := ui.NewSignal(false)

	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   state.AccentPresets[0].Color,
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.WindowBg })))
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		BuildSidebarDrawer(a, h, 40)
	}, 720, 560)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Advance(100 * time.Millisecond)
	tester.Frame()

	navLabel := locales.In("zh-Hans").SidebarNavLabel()
	drawerInfo, ok := tester.AccessByRole(ui.RoleNavigation, navLabel)
	if !ok {
		t.Fatalf("窄窗下应挂载侧栏抽屉 RoleNavigation(%q)，all=%+v", navLabel, tester.AccessAll())
	}
	if drawerInfo.Bounds.W < 200 || drawerInfo.Bounds.H < 300 {
		t.Fatalf("侧栏抽屉尺寸异常：%v", drawerInfo.Bounds)
	}

	// 验证 RoleNavigation 无障碍节点不暴露 ActionPress（绝不因挂 OnPress 污染无障碍动作）。
	foundNavNode := false
	for _, n := range tester.Access().Nodes {
		if n.Role == ui.RoleNavigation && n.Label == navLabel {
			foundNavNode = true
			if uint8(n.Actions)&railAccessActionPress != 0 {
				t.Fatalf("sidebar-drawer 不应暴露 ActionPress 无障碍动作，actions=%b", n.Actions)
			}
		}
	}
	if !foundNavNode {
		t.Fatalf("Access 树中未找到 sidebar-drawer 节点 %q", navLabel)
	}

	// 1. 点击抽屉内部空态文字、中部空白与靠近右边缘的内边距空白：均不得穿透命中暗幕关闭抽屉。
	clickInsidePoints := []struct {
		name string
		pt   ui.Point
	}{
		{
			name: "抽屉中部空白区",
			pt:   ui.Point{X: drawerInfo.Bounds.X + drawerInfo.Bounds.W/2, Y: drawerInfo.Bounds.Y + drawerInfo.Bounds.H/2},
		},
		{
			name: "抽屉底部留白区",
			pt:   ui.Point{X: drawerInfo.Bounds.X + drawerInfo.Bounds.W - 8, Y: drawerInfo.Bounds.Y + drawerInfo.Bounds.H - 70},
		},
		{
			name: "抽屉顶部边缘内衬",
			pt:   ui.Point{X: drawerInfo.Bounds.X + 4, Y: drawerInfo.Bounds.Y + 4},
		},
	}
	if emptyRect, hasEmpty := tester.Find(locales.In("zh-Hans").SidebarEmptyLine1()); hasEmpty {
		clickInsidePoints = append(clickInsidePoints, struct {
			name string
			pt   ui.Point
		}{
			name: "抽屉空态提示文案",
			pt:   ui.Point{X: emptyRect.X + emptyRect.W/2, Y: emptyRect.Y + emptyRect.H/2},
		})
	}
	for _, tc := range clickInsidePoints {
		tester.ClickAt(tc.pt)
		tester.Frame()
		if !a.SidebarOpen {
			t.Fatalf("点击%s（%v）不应穿透关闭侧栏抽屉", tc.name, tc.pt)
		}
	}

	// 2. 深浅主题动态切换触发 theme.StyleOf 重算后，再次点击抽屉内部空白依然不关闭。
	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	tester.Advance(100 * time.Millisecond)
	tester.Frame()
	tester.ClickAt(ui.Point{X: drawerInfo.Bounds.X + drawerInfo.Bounds.W/2, Y: drawerInfo.Bounds.Y + drawerInfo.Bounds.H/2})
	tester.Frame()
	if !a.SidebarOpen {
		t.Fatal("切换深色主题后点击抽屉内部空白区不应穿透关闭侧栏抽屉")
	}

	// 3. 点击抽屉外部暗幕区域应立即关闭抽屉。
	outsidePt := ui.Point{X: drawerInfo.Bounds.X + drawerInfo.Bounds.W + 60, Y: drawerInfo.Bounds.Y + 120}
	tester.Press(outsidePt, 0)
	tester.Release(outsidePt)
	tester.Frame()
	if a.SidebarOpen {
		t.Fatalf("点击抽屉外部暗幕（%v）应关闭侧栏抽屉", outsidePt)
	}
	_ = kit.CompactWindowWidth
	assertCleanRailSignals(t, tester)
}
