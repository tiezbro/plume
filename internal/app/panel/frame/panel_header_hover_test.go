// panel_header_hover_test.go 像素级回归验证右侧面板顶栏 tab 关闭按钮与全屏按钮的悬停交互：
// 1) 浅/深双主题下，移入激活/非激活标签的关闭按钮（panel-tab-close-*）必须呈现悬停背景色（Elevated），且底部 Tooltip 正常弹出、移出后恢复；
// 2) 移入右上角全屏切换按钮（panel-maximize-tab）时，hoverSig 必须与底部 Tooltip 正常串联，驱动 Maximize2 分段图标微动效而不被 AttachTooltip 覆写。
package frame

import (
	"image"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func sampleAvgRGBA(img *image.RGBA, pts [][2]int) (float64, float64, float64) {
	b := img.Bounds()
	var sr, sg, sb float64
	var n float64
	for _, pt := range pts {
		x, y := pt[0], pt[1]
		if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		c := img.RGBAAt(x, y)
		sr += float64(c.R)
		sg += float64(c.G)
		sb += float64(c.B)
		n++
	}
	if n == 0 {
		return 0, 0, 0
	}
	return sr / n, sg / n, sb / n
}

func maxRectPixelDiff(a, b *image.RGBA, r ui.Rect) float64 {
	ba, bb := a.Bounds(), b.Bounds()
	x0 := max(max(ba.Min.X, bb.Min.X), int(math.Floor(float64(r.X))))
	y0 := max(max(ba.Min.Y, bb.Min.Y), int(math.Floor(float64(r.Y))))
	x1 := min(min(ba.Max.X, bb.Max.X), int(math.Ceil(float64(r.X+r.W))))
	y1 := min(min(ba.Max.Y, bb.Max.Y), int(math.Ceil(float64(r.Y+r.H))))
	var peak float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			ca, cb := a.RGBAAt(x, y), b.RGBAAt(x, y)
			d := max(math.Abs(float64(ca.R)-float64(cb.R)),
				max(math.Abs(float64(ca.G)-float64(cb.G)), math.Abs(float64(ca.B)-float64(cb.B))))
			if d > peak {
				peak = d
			}
		}
	}
	return peak
}

func closeBtnBgProbes(r ui.Rect) [][2]int {
	cx := int(math.Round(float64(r.X + r.W/2)))
	cy := int(math.Round(float64(r.Y + r.H/2)))
	// 16×16 圆形关闭按钮（RSM=8）内、远离 11×11 对角 × 笔画的 4 个正交采样点。
	return [][2]int{
		{cx, int(math.Round(float64(r.Y))) + 2},
		{cx, int(math.Round(float64(r.Y+r.H))) - 3},
		{int(math.Round(float64(r.X))) + 2, cy},
		{int(math.Round(float64(r.X+r.W))) - 3, cy},
	}
}

func countExactText(tester *ui.Tester, text string) int {
	n := 0
	for _, str := range tester.Texts() {
		if str == text {
			n++
		}
	}
	return n
}

func hasVisibleTooltip(tester *ui.Tester, text string, baseCount int) bool {
	if countExactText(tester, text) <= baseCount {
		return false
	}
	for _, acc := range tester.AccessAll() {
		if acc.Role == ui.RoleTooltip {
			return true
		}
	}
	return false
}

func newPanelHeaderHoverTester(t *testing.T, dark, reduced bool) (*ui.Tester, *state.App, *Host, *Controller, theme.Palette) {
	t.Helper()
	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-tab-hover",
		Prefs:     state.Preferences{PanelWidth: 360},
		Sessions:  []session.Summary{{ID: "sess-tab-hover", Title: "悬停测试"}},
	}
	h := &Host{PopoutPanelTab: func(int) {}}
	ctrl := NewController(a, h)
	ref1, _ := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelGit, OpenPanel: true})
	ctrl.Select(ref1.ID)

	pal := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
	pal.Reduced = reduced
	palSig := ui.NewSignal(pal)

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Background(pal.WindowBg)).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
			BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{
				PanelW:        func() float32 { return 360 },
				PanelProgress: func() float32 { return 1 },
				MaxProgress:   func() float32 { return 0 },
				LeftPad:       func() float32 { return 10 },
				RightPad:      func() float32 { return 42 },
				Compact:       func() bool { return false },
			})
		})
	}, 900, 120)
	tester.SetLocale("zh-Hans")
	tester.SetDark(dark)
	tester.SetVibrancy(false)
	tester.Frame()
	tester.Frame()
	return tester, a, h, ctrl, pal
}

func advanceFrames(tester *ui.Tester, total time.Duration) {
	const step = 20 * time.Millisecond
	for rem := total; rem > 0; rem -= step {
		d := min(step, rem)
		tester.Advance(d)
		tester.Frame()
	}
}

func TestPanelTabCloseButtonHoverBackgroundAndTooltip(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester, a, h, ctrl, _ := newPanelHeaderHoverTester(t, tc.dark, true)
			defer tester.Close()

			msgs := locales.In("zh-Hans")
			tabs := ctrl.LayoutSnapshot("sess-tab-hover").Tabs
			activeCloseLabel := msgs.PanelCloseTabLabel(TabLabelFor(a, h, tabs[0], msgs))
			inactiveCloseLabel := msgs.PanelCloseTabLabel(TabLabelFor(a, h, tabs[1], msgs))

			activeCloseBaseTextCount := countExactText(tester, activeCloseLabel)
			inactiveCloseBaseTextCount := countExactText(tester, inactiveCloseLabel)

			// 1. 激活标签的关闭按钮：悬停前为 tab 芯片底色，悬停后叠出 Elevated 背景，延时后弹出底部 Tooltip，移出后恢复。
			activeClose, ok := tester.AccessNamed(activeCloseLabel)
			if !ok || activeClose.Bounds.W < 12 || activeClose.Bounds.H < 12 {
				t.Fatalf("未定位到激活标签关闭按钮「%s」: ok=%v bounds=%+v access=%+v", activeCloseLabel, ok, activeClose.Bounds, tester.AccessAll())
			}
			probes := closeBtnBgProbes(activeClose.Bounds)
			baseImg := tester.Image()
			br, bg, bb := sampleAvgRGBA(baseImg, probes)

			center := ui.Point{
				X: activeClose.Bounds.X + activeClose.Bounds.W/2,
				Y: activeClose.Bounds.Y + activeClose.Bounds.H/2,
			}
			tester.MoveTo(center)
			advanceFrames(tester, 200*time.Millisecond)
			hoverImg := tester.Image()
			hr, hg, hb := sampleAvgRGBA(hoverImg, probes)

			delta := (math.Abs(hr-br) + math.Abs(hg-bg) + math.Abs(hb-bb)) / 3
			if delta < 12 {
				t.Fatalf("移入激活标签关闭按钮后未渲染悬停背景色: base=(%.1f,%.1f,%.1f) hover=(%.1f,%.1f,%.1f) delta=%.1f",
					br, bg, bb, hr, hg, hb, delta)
			}
			if !tc.dark && hr >= br-10 {
				t.Fatalf("浅色主题下关闭按钮悬停背景应变深: baseR=%.1f hoverR=%.1f", br, hr)
			}
			if tc.dark && hr <= br+10 {
				t.Fatalf("深色主题下关闭按钮悬停背景应变亮: baseR=%.1f hoverR=%.1f", br, hr)
			}

			advanceFrames(tester, 700*time.Millisecond)
			if !hasVisibleTooltip(tester, activeCloseLabel, activeCloseBaseTextCount) {
				t.Fatalf("移入关闭按钮超过 TooltipDelay 后底部提示「%s」未显示: count=%d texts=%v",
					activeCloseLabel, countExactText(tester, activeCloseLabel), tester.Texts())
			}

			tester.MoveTo(ui.Point{X: 2, Y: 2})
			advanceFrames(tester, 200*time.Millisecond)
			leaveImg := tester.Image()
			lr, lg, lb := sampleAvgRGBA(leaveImg, probes)
			leaveDelta := (math.Abs(lr-br) + math.Abs(lg-bg) + math.Abs(lb-bb)) / 3
			if leaveDelta > 2 {
				t.Fatalf("移出关闭按钮后背景未恢复原底色: base=(%.1f,%.1f,%.1f) leave=(%.1f,%.1f,%.1f)",
					br, bg, bb, lr, lg, lb)
			}
			if hasVisibleTooltip(tester, activeCloseLabel, activeCloseBaseTextCount) {
				t.Fatalf("移出关闭按钮后 Tooltip「%s」未隐藏", activeCloseLabel)
			}

			// 2. 非激活标签的关闭按钮：移入时同样渲染悬停背景色并弹出 Tooltip。
			inactiveClose, ok := tester.AccessNamed(inactiveCloseLabel)
			if !ok || inactiveClose.Bounds.W < 12 {
				t.Fatalf("未定位到非激活标签关闭按钮「%s」: ok=%v bounds=%+v", inactiveCloseLabel, ok, inactiveClose.Bounds)
			}
			inProbes := closeBtnBgProbes(inactiveClose.Bounds)
			inBaseR, inBaseG, inBaseB := sampleAvgRGBA(leaveImg, inProbes)
			tester.MoveTo(ui.Point{
				X: inactiveClose.Bounds.X + inactiveClose.Bounds.W/2,
				Y: inactiveClose.Bounds.Y + inactiveClose.Bounds.H/2,
			})
			advanceFrames(tester, 200*time.Millisecond)
			inHoverImg := tester.Image()
			inHR, inHG, inHB := sampleAvgRGBA(inHoverImg, inProbes)
			inDelta := (math.Abs(inHR-inBaseR) + math.Abs(inHG-inBaseG) + math.Abs(inHB-inBaseB)) / 3
			if inDelta < 12 {
				t.Fatalf("移入非激活标签关闭按钮后未渲染悬停背景色: base=(%.1f,%.1f,%.1f) hover=(%.1f,%.1f,%.1f) delta=%.1f",
					inBaseR, inBaseG, inBaseB, inHR, inHG, inHB, inDelta)
			}
			advanceFrames(tester, 700*time.Millisecond)
			if !hasVisibleTooltip(tester, inactiveCloseLabel, inactiveCloseBaseTextCount) {
				t.Fatalf("移入非激活标签关闭按钮后 Tooltip「%s」未显示: count=%d texts=%v",
					inactiveCloseLabel, countExactText(tester, inactiveCloseLabel), tester.Texts())
			}

			if u := tester.Untracked(); len(u) > 0 {
				t.Fatalf("存在未追踪信号读取 Untracked: %v", u)
			}
		})
	}
}

func TestPanelMaximizeButtonHoverTriggersIconAnimationAndTooltip(t *testing.T) {
	// 对比 Reduced=false（允许分段图标悬停微动效）与 Reduced=true（静态图标，仅保留声明式 s.Hover 背景/前景色）：
	// 若 hoverSig 被 AttachTooltip 覆写，两者悬停态像素完全一致；串联修复后 Maximize2 双向展开会产生明显像素位移差。
	animTester, _, _, _, _ := newPanelHeaderHoverTester(t, false, false)
	defer animTester.Close()
	staticTester, _, _, _, _ := newPanelHeaderHoverTester(t, false, true)
	defer staticTester.Close()

	fullLabel := locales.In("zh-Hans").PanelFullScreenLabel()
	fullBaseTextCount := countExactText(animTester, fullLabel)
	maxAnim, ok := animTester.AccessNamed(fullLabel)
	if !ok || maxAnim.Bounds.W < 14 {
		t.Fatalf("未定位到全屏按钮「%s」: ok=%v bounds=%+v access=%+v", fullLabel, ok, maxAnim.Bounds, animTester.AccessAll())
	}
	maxStatic, ok := staticTester.AccessNamed(fullLabel)
	if !ok {
		t.Fatalf("静态对照组未定位到全屏按钮「%s」", fullLabel)
	}

	center := ui.Point{
		X: maxAnim.Bounds.X + maxAnim.Bounds.W/2,
		Y: maxAnim.Bounds.Y + maxAnim.Bounds.H/2,
	}
	animTester.MoveTo(center)
	staticTester.MoveTo(ui.Point{
		X: maxStatic.Bounds.X + maxStatic.Bounds.W/2,
		Y: maxStatic.Bounds.Y + maxStatic.Bounds.H/2,
	})
	advanceFrames(animTester, 360*time.Millisecond)
	advanceFrames(staticTester, 360*time.Millisecond)

	diff := maxRectPixelDiff(animTester.Image(), staticTester.Image(), maxAnim.Bounds)
	if diff < 25 {
		t.Fatalf("全屏按钮悬停未触发 Maximize2 分段图标微动效（hoverSig 可能被 AttachTooltip 覆写）: maxPixelDiff=%.1f bounds=%+v",
			diff, maxAnim.Bounds)
	}

	advanceFrames(animTester, 500*time.Millisecond)
	if !hasVisibleTooltip(animTester, fullLabel, fullBaseTextCount) {
		t.Fatalf("全屏按钮悬停后底部 Tooltip「%s」未显示: count=%d texts=%v",
			fullLabel, countExactText(animTester, fullLabel), animTester.Texts())
	}
}

func TestPanelHeaderKeyboardActionsAndLocaleSwitch(t *testing.T) {
	tester, a, h, ctrl, _ := newPanelHeaderHoverTester(t, false, true)
	defer tester.Close()
	defer tester.SetLocale("")
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	label := m.PanelFullScreenLabel()
	if err := tester.Focus(label); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeySpace)
	tester.Frame()
	if !ctrl.HeaderState().Maximized {
		t.Fatal("键盘 Space 未切换最大化")
	}
	if !tester.Focused(m.PanelExitFullScreenLabel()) {
		t.Fatal("最大化切换后焦点丢失")
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if ctrl.HeaderState().Maximized {
		t.Fatal("键盘 Enter 未退出最大化")
	}
	tabs := ctrl.LayoutSnapshot("sess-tab-hover").Tabs
	closeLabel := m.PanelCloseTabLabel(TabLabelFor(a, h, tabs[1], m))
	if err := tester.Focus(closeLabel); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	afterTabs := ctrl.LayoutSnapshot("sess-tab-hover").Tabs
	if len(afterTabs) != 1 || afterTabs[0].ID != tabs[0].ID {
		t.Fatalf("键盘关闭错误目标 %+v", afterTabs)
	}
	for name, values := range map[string][]string{"Untracked": tester.Untracked(), "StaticEffects": tester.StaticEffects(), "OwnedWrites": tester.OwnedWrites()} {
		if len(values) > 0 {
			t.Errorf("%s=%v", name, values)
		}
	}
}
