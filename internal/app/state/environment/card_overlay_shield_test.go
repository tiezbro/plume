// card_overlay_shield_test.go 回归验证悬浮模式（ModeOverlay）的环境卡片点击内部空白区
// 不会穿透命中底层对话区按钮，且点击卡片外部仍正常关闭卡片。
package environment

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func TestEnvironmentCardOverlayDoesNotPenetrateUnderlyingButton(t *testing.T) {
	m := testMessages()
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	st := &State{}
	st.ResetForSession("sess-overlay-shield", "/repo/demo")
	st.OverlayOpen = true
	prefsSig := ui.NewSignalFunc(Prefs{Open: true}, nil)
	bgClicks := 0

	host := Host{
		ContextHost: ContextHost{
			SessionID: "sess-overlay-shield",
			CWD:       "/repo/demo",
			Reduced:   true,
			Mode:      ModeOverlay,
			Prefs:     prefsSig.Get,
			OnSavePrefs: func(next Prefs) {
				prefsSig.Set(next)
			},
		},
	}

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				// 底层铺满按钮，模拟卡片下方被遮住的对话区可点击元素。
				ui.ButtonBase().Key("underlying-btn").Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				).Label("底层按钮").OnClick(func() {
					bgClicks++
				})
				BuildCard(m, st, host, 640, nil)
			})
		})
	}, 640, 480)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Advance(100 * time.Millisecond)
	tester.Frame()

	titleRect, ok := tester.Find("概览")
	if !ok {
		t.Fatalf("未找到悬浮环境卡片标题，texts=%v", tester.Texts())
	}

	// 点击环境卡片标题静态文字处：既不关闭卡片，也不穿透触发底层按钮。
	tester.ClickAt(ui.Point{X: titleRect.X + titleRect.W/2, Y: titleRect.Y + titleRect.H/2})
	tester.Frame()
	if !st.OverlayOpen || bgClicks != 0 {
		t.Fatalf("点击悬浮环境卡片空白区不应关闭卡片或穿透底层按钮：open=%v bgClicks=%d", st.OverlayOpen, bgClicks)
	}

	// 点击卡片左侧外部区域：应关闭环境卡片。
	tester.Press(ui.Point{X: 20, Y: 20}, 0)
	tester.Release(ui.Point{X: 20, Y: 20})
	tester.Frame()
	if st.OverlayOpen {
		t.Fatal("点击悬浮环境卡片外部应关闭环境卡片")
	}
	assertCleanTester(t, tester)
}
