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
)

func hoverAndFindTooltip(t *testing.T, tester *ui.Tester, targetLabel string) (btn, tip ui.AccessInfo) {
	t.Helper()
	btn, ok := tester.AccessNamed(targetLabel)
	if !ok {
		t.Fatalf("未找到目标控件 %q", targetLabel)
	}
	tester.MoveTo(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
	for range 8 {
		tester.Advance(100 * time.Millisecond)
		tester.Frame()
	}
	tip, ok = tester.AccessByRole(ui.RoleTooltip, "")
	if !ok {
		t.Fatalf("悬停 %q 后未弹出 Tooltip（btn=%+v）", targetLabel, btn.Bounds)
	}
	return btn, tip
}

func rectsOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

// TestSidebarAndTopToolbarTooltipPlacement 验证无 Rail 布局下顶栏按钮、顶部「新对话」与左下角「设置」的 Tooltip 锚定方向，
// 不遮挡 macOS 左上角红绿灯区，也不错位覆盖相邻控件。
func TestSidebarAndTopToolbarTooltipPlacement(t *testing.T) {
	const topBarH float32 = 40
	m := locales.In("zh-Hans")

	for _, dark := range []bool{false, true} {
		a := &state.App{SidebarOpen: true}
		a.HostRuntime.Upd.Status = state.UpdateReady
		a.HostRuntime.Upd.Version = "9.9.9"
		h := &Host{
			Sessions:           &sidebarsess.Host{HasAnyOverlayOpen: func() bool { return false }},
			ToggleCmdK:         func() {},
			ToggleSidebarClean: func() {},
		}
		p := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
		p.Reduced = true

		tester := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.WindowBg))
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
				BuildSidebar(a, h, 248, 1, topBarH)
			})
			BuildTopToolbarForPage(a, h, 86, topBarH, true, nil)
		}, 640, 520)
		tester.SetDark(dark)
		tester.SetLocale("zh-Hans")
		t.Cleanup(func() { tester.SetLocale("") })
		tester.Frame()

		trafficLightsRect := ui.Rect{X: 0, Y: 0, W: 76, H: topBarH}

		// 1. 顶部工具栏按钮与侧栏顶部「新对话」的 Tooltip 应位于下方，不遮挡红绿灯区。
		for _, label := range []string{
			m.ToolbarCollapseSidebar(kit.ShortcutLabel("B")),
			m.RailSearch(),
			m.MenuNewChat(),
		} {
			btn, tip := hoverAndFindTooltip(t, tester, label)
			if tip.Bounds.Y < btn.Bounds.Y+btn.Bounds.H {
				t.Fatalf("dark=%v 顶部控件 %q 的 Tooltip 应位于下方：btn=%+v tip=%+v", dark, label, btn.Bounds, tip.Bounds)
			}
			if rectsOverlap(tip.Bounds, trafficLightsRect) {
				t.Fatalf("dark=%v 顶部控件 %q 的 Tooltip 不得遮挡红绿灯区：traffic=%+v tip=%+v", dark, label, trafficLightsRect, tip.Bounds)
			}
			tester.MoveTo(ui.Point{X: 500, Y: 400})
			tester.Advance(50 * time.Millisecond)
			tester.Frame()
		}

		// 2. 左下角「设置」按钮的 Tooltip 应锚定在右侧。
		btnSet, tipSet := hoverAndFindTooltip(t, tester, m.SettingsTitle())
		if tipSet.Bounds.X < btnSet.Bounds.X+btnSet.Bounds.W {
			t.Fatalf("dark=%v 左下角设置按钮 Tooltip 应位于右侧：btn=%+v tip=%+v", dark, btnSet.Bounds, tipSet.Bounds)
		}
		assertCleanRailSignals(t, tester)
	}
}
