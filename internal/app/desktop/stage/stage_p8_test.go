// stage_p8_test.go 验证 P8 MyGo 1.0 化：双分屏舞台与顶行在主题/语言热切换期间零重建且无信号异常。
package stage

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestSplitStageP8ThemeSwitchZeroRemountAndCleanSignals(t *testing.T) {
	h := newStageTestHarness(t)
	h.app.MainWindow().LastWinW = 1100
	if !h.stage.OpenSplit("s2") {
		t.Fatal("expected OpenSplit(s2) to activate split mode")
	}

	darkSig := ui.NewSignal(false)
	rootBuilds := 0
	paneBuilds := 0
	topTitleBuilds := 0

	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(res)
		rootBuilds++
		ui.Column().Key("p8-split-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Key("p8-split-top").Style(s.Width(s.Fill), s.Height(36)).Children(func() {
				h.stage.BuildStageTopRow(1100, 36, 12, 12, func(req StagePaneTopRowReq) {
					topTitleBuilds++
					ui.Text(req.SessionID).Style(
						s.FontSize(13),
						s.TextColor(theme.ColorOf(res, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				})
			})
			ui.Box().Key("p8-split-stage-wrap").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				h.stage.BuildStageBody(1100, 604, func(req PaneRenderReq) {
					paneBuilds++
					ui.Box().Key("p8-pane-"+req.PaneID).Style(
						s.Width(s.Fill), s.Height(s.Fill),
						s.Background(theme.ColorOf(res, func(cur theme.Palette) s.Color { return cur.Shell })),
					)
				})
			})
		})
	}, 1100, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if rootBuilds != 1 || paneBuilds != 2 || topTitleBuilds != 2 {
		t.Fatalf("unexpected initial build counts: root=%d panes=%d titles=%d", rootBuilds, paneBuilds, topTitleBuilds)
	}
	if _, found := tester.Find(locales.In("zh-Hans").SplitDividerLabel()); !found {
		t.Fatal("expected Chinese split divider accessibility label before locale switch")
	}

	// 悬停分割线以验证 DrawOver 握把在主题切换期也能响应式重绘。
	if rect, ok := tester.Find(locales.In("zh-Hans").SplitDividerLabel()); ok {
		tester.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
		tester.Frame()
	}
	lightPx := tester.Image().RGBAAt(20, 120)

	// 切换暗黑主题与英文语言：双屏子树与顶行零重建，底色实时变暗，分割线标签实时切换。
	darkSig.Set(true)
	tester.SetDark(true)
	tester.SetLocale("en")
	tester.Frame()
	tester.Frame()

	if rootBuilds != 1 || paneBuilds != 2 || topTitleBuilds != 2 {
		t.Fatalf("theme/locale switch must not remount split stage subtrees: root=%d panes=%d titles=%d", rootBuilds, paneBuilds, topTitleBuilds)
	}
	if tester.Image().RGBAAt(20, 120) == lightPx {
		t.Fatal("split stage background pixel must update reactively on dark theme switch")
	}
	if _, found := tester.Find(locales.In("en").SplitDividerLabel()); !found {
		t.Fatal("expected English split divider accessibility label after reactive locale switch")
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
}
