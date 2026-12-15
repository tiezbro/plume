package theme

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

func TestStripColorLagNeverFallsBackToAllProperties(t *testing.T) {
	presets := []struct {
		name string
		tr   ui.Transition
	}{
		{"Dialog", motion.DialogSpec().Transition},
		{"CmdK", motion.CmdKSpec().Transition},
		{"Popover", motion.PopoverSpec().Transition},
		{"Drawer", motion.DrawerSpec(false).Transition},
		{"BackdropFade", motion.BackdropFadeSpec().Transition},
		{"SmallFade", motion.SmallFadeSpec().Transition},
		{"Collapse", motion.CollapseSpec().Transition},
		{"TagPop", motion.TagPopSpec().Transition},
		{"Toast", motion.ToastSpec().Transition},
		{"HoverColors", motion.HoverColorsSpec().Transition},
		{"Empty", ui.Transition{}},
	}
	for _, tc := range presets {
		got := StripColorLag(tc.tr)
		if got.Colors || got.Shadow {
			t.Fatalf("%s: StripColorLag 必须关闭 Colors 与 Shadow: %+v", tc.name, got)
		}
		if tc.name == "Empty" && !motion.HasNonColorMotion(got) {
			t.Fatalf("%s: 空 Transition 剥离后不得回退为全零（否则 1.0 会重新启用 Colors）: %+v", tc.name, got)
		}
	}
}

func TestSanitizeMotionStripsColorsWithoutMutatingInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		sp   motion.Spec
	}{
		{"Popover", motion.PopoverSpec()},
		{"Dialog", motion.DialogSpec()},
		{"CmdK", motion.CmdKSpec()},
		{"Toast", motion.ToastSpec()},
		{"TagPop", motion.TagPopSpec()},
	} {
		origColors := tc.sp.Transition.Colors
		got := SanitizeMotion(tc.sp)
		if got.Transition.Colors || got.Transition.Shadow {
			t.Fatalf("%s: SanitizeMotion 必须关闭 Colors 与 Shadow: %+v", tc.name, got.Transition)
		}
		if tc.sp.Transition.Colors != origColors {
			t.Fatalf("%s: SanitizeMotion 不得原地修改入参", tc.name)
		}
	}
}

func TestScaleFadeEffectSymmetryOpacityAndSteadyParity(t *testing.T) {
	margin := ui.Point{X: 20, Y: 20}
	if got := ScaleFadeEffect(0.98, 0.5, margin).EffectMargin(); got != margin {
		t.Fatalf("EffectMargin = %+v, want %+v", got, margin)
	}

	curScale := ui.NewSignal(float32(0.98))
	curOpacity := ui.NewSignal(float32(0))
	useEffect := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(s.RGB(0, 0, 0)))
		card := ui.Box().Key("card").Style(
			s.Position(s.Absolute), s.Left(50), s.Top(50), s.Width(200), s.Height(200),
			s.Background(s.RGB(200, 200, 200)),
		).Cache()
		ui.Effect(func() {
			if useEffect.Get() {
				card.Effect(ScaleFadeEffect(curScale.Get(), curOpacity.Get(), margin))
			} else {
				card.Effect(nil)
			}
		})
	}, 300, 300)

	// 1. Opacity=0：整块卡片完全不可见。
	tester.Frame()
	if px := tester.Image().RGBAAt(150, 150); px.R != 0 || px.G != 0 || px.B != 0 {
		t.Fatalf("Opacity=0 时中心像素应为黑底，got=%v", px)
	}

	// 2. Scale=0.90, Opacity=0.5：围绕中心 (150, 150) 严格对称缩放并按 50% 混合。
	useEffect.Set(true)
	curScale.Set(0.90)
	curOpacity.Set(0.5)
	tester.Frame()
	imgMid := tester.Image()
	center := imgMid.RGBAAt(150, 150)
	if center.R < 85 || center.R > 115 {
		t.Fatalf("Opacity=0.5 中心像素亮度应在 ~100 左右，got=%v", center)
	}
	if topOut, botOut := imgMid.RGBAAt(150, 54).R, imgMid.RGBAAt(150, 245).R; topOut != 0 || botOut != 0 {
		t.Fatalf("Scale=0.90 缩放盒外上下缘应对称为黑：top=%d bot=%d", topOut, botOut)
	}
	if topIn, botIn := imgMid.RGBAAt(150, 65).R, imgMid.RGBAAt(150, 234).R; topIn != botIn || topIn < 85 {
		t.Fatalf("Scale=0.90 缩放盒内上下缘应对称点亮（零 Y 位移）：top=%d bot=%d", topIn, botIn)
	}

	// 3. Scale=1, Opacity=1 与关闭 Effect 的稳态渲染结果一致。
	curScale.Set(1)
	curOpacity.Set(1)
	tester.Frame()
	atOne := tester.Image().RGBAAt(150, 150)
	useEffect.Set(false)
	tester.Frame()
	steady := tester.Image().RGBAAt(150, 150)
	if atOne != steady || steady.R != 200 {
		t.Fatalf("Scale=1,Opacity=1 应与稳态完全一致：atOne=%v steady=%v", atOne, steady)
	}
}

func TestMixAndWindowOuterColorAndQuantize(t *testing.T) {
	light := Compute(false, s.Hex("#339cff"), 0.6)
	dark := Compute(true, s.Hex("#339cff"), 0.6)

	if got := Mix(light, dark, 0); got != light {
		t.Fatalf("Mix(0) != light: %+v", got)
	}
	if got := Mix(light, dark, 1); got != dark {
		t.Fatalf("Mix(1) != dark: %+v", got)
	}
	mid := Mix(light, dark, 0.5)
	if mid.Shell.R <= dark.Shell.R || mid.Shell.R >= light.Shell.R {
		t.Fatalf("Mix(0.5) Shell 应在浅深之间: light=%+v mid=%+v dark=%+v", light.Shell, mid.Shell, dark.Shell)
	}
	if got := light.WindowOuterColor(true); got != light.WindowTint {
		t.Fatalf("浅色稳态毛玻璃应返回 WindowTint: got=%+v want=%+v", got, light.WindowTint)
	}
	if got := dark.WindowOuterColor(true); got != dark.WindowTint {
		t.Fatalf("深色稳态毛玻璃应返回 WindowTint: got=%+v want=%+v", got, dark.WindowTint)
	}
	if midOuter := mid.WindowOuterColor(true); midOuter.A <= mid.WindowTint.A {
		t.Fatalf("过渡中点毛玻璃应柔和抬高透明度缓冲系统材质切换: got=%d <= %d", midOuter.A, mid.WindowTint.A)
	}
	if QuantizedDarkMix(0) != 0 || QuantizedDarkMix(1) != 1 || QuantizedDarkMix(0.3) != 0.25 || QuantizedDarkMix(0.74) != 0.75 {
		t.Fatalf("QuantizedDarkMix 异常: 0.3->%v 0.74->%v", QuantizedDarkMix(0.3), QuantizedDarkMix(0.74))
	}
}

func TestResolveSmoothTransitionAndZeroLagHover(t *testing.T) {
	targetDark := ui.NewSignal(false)
	var pal *Resolver
	tester := ui.NewTester(func() {
		c := ui.Current()
		pal = NewResolver(func() Target {
			return Target{
				Dark:     targetDark.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
			}
		})
		c.Root().Style(s.Background(func() s.Color { return pal.Get().Shell }))
		ui.Row().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("card").Style(
				s.Width(200), s.Height(200),
				s.Background(func() s.Color { return pal.Get().Float }),
				HoverOf(pal),
			)
			ui.Box().Key("dlg").Style(
				s.Width(200), s.Height(200),
				s.Background(func() s.Color { return pal.Get().Shell }),
				MotionAttr(motion.DialogSpec()),
			)
		})
	}, 440, 220)

	tester.Frame()
	if p := pal.Peek(); p.Animating || p.DarkMix != 0 {
		t.Fatalf("首帧应直接稳态浅色无动画: %+v", p)
	}

	targetDark.Set(true)
	tester.Frame()
	tester.Advance(30 * time.Millisecond)
	pMid := pal.Peek()
	if !pMid.Animating || pMid.DarkMix <= 0.3 || pMid.DarkMix >= 0.95 {
		t.Fatalf("45ms 应迅速推进且仍在平滑过渡中: darkMix=%.3f animating=%v", pMid.DarkMix, pMid.Animating)
	}
	img := tester.Image()
	if cardR := img.RGBAAt(50, 50).R; cardR >= 240 {
		t.Fatalf("过渡中 HoverStyle(card) 不应滞留在纯白: R=%d darkMix=%.3f", cardR, pMid.DarkMix)
	}
	if dlgR := img.RGBAAt(250, 50).R; dlgR >= 240 {
		t.Fatalf("过渡中 MotionAttr(dlg) 不应滞留在纯白: R=%d darkMix=%.3f", dlgR, pMid.DarkMix)
	}

	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if p := pal.Peek(); p.Animating || p.DarkMix != 1 {
		t.Fatalf("265ms 后应完全落定深色且停止请求帧: darkMix=%.3f animating=%v", p.DarkMix, p.Animating)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestAnimateColorEpochAndZeroLag(t *testing.T) {
	targetDark := ui.NewSignal(false)
	reduced := ui.NewSignal(false)
	hovered := ui.NewSignal(false)
	var pal *Resolver
	var shown *ui.AnimatedColor

	tester := ui.NewTester(func() {
		pal = NewResolver(func() Target {
			return Target{
				Dark:     targetDark.Get(),
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Reduced:  reduced.Get(),
			}
		})
		shown = AnimateColorTo(pal, func() s.Color {
			p := pal.Get()
			if hovered.Get() {
				return p.Ink
			}
			return p.InkFaint
		}, ui.Animation{Duration: 120 * time.Millisecond, Ease: motion.EaseOut, Oklab: true})
		ui.Box().Key("btn").Style(s.Width(80), s.Height(32), s.Background(shown.Get))
	}, 160, 80)

	tester.Frame()
	if p := pal.Peek(); p.Animating || p.Epoch != 0 {
		t.Fatalf("初始稳态异常: animating=%v epoch=%d", p.Animating, p.Epoch)
	}

	// 1. 浅色稳态下触发悬停，应平滑过渡（非瞬跳）。
	hovered.Set(true)
	tester.Frame()
	tester.Advance(40 * time.Millisecond)
	tester.Frame()
	if c, p := shown.Peek(), pal.Peek(); c == p.Ink || c == p.InkFaint {
		t.Fatalf("稳态悬停下 AnimateColorTo 应处于平滑中间色: shown=%+v faint=%+v ink=%+v", c, p.InkFaint, p.Ink)
	}

	// 2. 切换深色第 0 帧即进入 Animating=true，AnimateColorTo 必须零滞后直出目标色。
	hovered.Set(false)
	targetDark.Set(true)
	tester.Frame()
	if p := pal.Peek(); !p.Animating {
		t.Fatalf("切换主题第 0 帧即应标记 Animating=true，确保立即阻断所有局部颜色滞后")
	}
	if c, p := shown.Peek(), pal.Peek(); c != p.InkFaint {
		t.Fatalf("主题切换第 0 帧 AnimateColorTo 必须零滞后直出目标色: got=%+v want=%+v", c, p.InkFaint)
	}

	// 3. 过渡中点严格零滞后跟随色板。
	tester.Advance(50 * time.Millisecond)
	tester.Frame()
	if c, p := shown.Peek(), pal.Peek(); !p.Animating || c != p.InkFaint {
		t.Fatalf("过渡中点 AnimateColorTo 必须严格等于当前色板目标色: animating=%v got=%+v want=%+v", p.Animating, c, p.InkFaint)
	}

	// 4. 收敛进入深色稳态第一帧：Epoch 递增且绝不从旧浅色回闪。
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if c, p := shown.Peek(), pal.Peek(); p.Animating || p.Epoch != 1 || c != p.InkFaint {
		t.Fatalf("收敛进入深色稳态异常: animating=%v epoch=%d got=%+v want=%+v", p.Animating, p.Epoch, c, p.InkFaint)
	}

	// 5. 开启减少动态效果瞬间切回浅色：Epoch 再次递增，单帧无回闪落定浅色目标。
	reduced.Set(true)
	targetDark.Set(false)
	tester.Frame()
	if c, p := shown.Peek(), pal.Peek(); p.Animating || p.Epoch != 2 || c != p.InkFaint {
		t.Fatalf("ReduceMotion 瞬切浅色后 Epoch/颜色异常: animating=%v epoch=%d got=%+v want=%+v", p.Animating, p.Epoch, c, p.InkFaint)
	}
}

func TestResolveWithSkinSmoothTransitionAndBackdrop(t *testing.T) {
	activeSkin := ui.NewSignal[*SkinOverride](nil)
	var pal *Resolver

	tester := ui.NewTester(func() {
		c := ui.Current()
		pal = NewResolver(func() Target {
			return Target{
				Dark:     false,
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Skin:     activeSkin.Get(),
			}
		})
		root := c.Root().Style(s.Background(func() s.Color { return pal.Get().WindowOuterColor(false) })).
			Draw(func(painter *ui.Painter, r ui.Rect) {
				pal.Peek().DrawWindowBackdrop(painter, r)
			})
		ui.Watch(func() float32 { return pal.Get().BackdropAlpha }, func(_, _ float32) {
			root.Repaint()
		})
	}, 200, 120)

	tester.Frame()
	if p := pal.Peek(); p.HasSkin || p.BackdropAlpha != 0 || p.Dark {
		t.Fatalf("初始应为默认浅色: %+v", p)
	}

	activeSkin.Set(&SkinOverride{
		Key:          "light-tone-sky",
		Dark:         false,
		HasBackdrop:  true,
		BackdropFrom: s.Hex("#C5D6F2"),
		BackdropTo:   s.Hex("#B8CCE8"),
		WindowBg:     s.Hex("#C0D2EE"),
		Shell:        s.Hex("#FAFCFF"),
		Sidebar:      s.Hex("#DFE9F7"),
		Accent:       s.Hex("#2F65C5"),
		Ink:          s.Hex("#1A2840"),
	})
	tester.Frame()
	tester.Advance(50 * time.Millisecond)
	tester.Frame()
	if p := pal.Peek(); !p.Animating || p.DarkMix != 0 || p.BackdropAlpha <= 0 || p.BackdropAlpha >= 1 {
		t.Fatalf("浅色皮肤过渡中状态异常: anim=%v darkMix=%.3f bdAlpha=%.3f", p.Animating, p.DarkMix, p.BackdropAlpha)
	}

	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if p := pal.Peek(); p.Animating || !p.HasSkin || p.BackdropAlpha != 1 || p.Shell != s.Hex("#FAFCFF") {
		t.Fatalf("浅色皮肤应完全落定: anim=%v hasSkin=%v bdAlpha=%.3f shell=%+v", p.Animating, p.HasSkin, p.BackdropAlpha, p.Shell)
	}

	activeSkin.Set(nil)
	tester.Frame()
	tester.Advance(240 * time.Millisecond)
	tester.Frame()
	if p := pal.Peek(); p.Animating || p.HasSkin || p.BackdropAlpha != 0 || p.Shell != s.Hex("#ffffff") {
		t.Fatalf("撤下皮肤后应回到默认浅色: anim=%v hasSkin=%v bdAlpha=%.3f shell=%+v", p.Animating, p.HasSkin, p.BackdropAlpha, p.Shell)
	}
}

func TestDialogMotionTrackEnterInterruptAndReduced(t *testing.T) {
	var tr DialogMotionTrack
	t0 := time.Unix(1000, 0)

	if p, moving, rem := tr.Sync(t0, false, false); p != 0 || moving || rem != 0 {
		t.Fatalf("初始关闭状态异常: p=%v moving=%v rem=%v", p, moving, rem)
	}
	p0, moving, rem := tr.Sync(t0, true, false)
	if p0 != 0 || !moving || rem != DialogEnterDuration {
		t.Fatalf("打开首帧异常: p=%v moving=%v rem=%v", p0, moving, rem)
	}
	start := t0.Add(16 * time.Millisecond)
	tr.Sample(start)
	pMid, moving, _ := tr.Sample(start.Add(40 * time.Millisecond))
	if !moving || pMid <= 0.1 || pMid >= 0.9 {
		t.Fatalf("入场 40ms 进度应在中间段: p=%v moving=%v", pMid, moving)
	}
	pInt, moving, rem := tr.Sync(start.Add(40*time.Millisecond), false, false)
	if !moving || pInt != pMid || rem != DialogExitDuration {
		t.Fatalf("中途关闭应从当前进度起退: p=%v want=%v moving=%v rem=%v", pInt, pMid, moving, rem)
	}
	pBack, moving, _ := tr.Sample(start.Add(64 * time.Millisecond))
	if !moving || pBack >= pMid {
		t.Fatalf("中途回退后进度应严格下降: before=%v after=%v moving=%v", pMid, pBack, moving)
	}
	if pEnd, moving, _ := tr.Sample(start.Add(200 * time.Millisecond)); pEnd != 0 || moving {
		t.Fatalf("退场结束后应收敛到 0: p=%v moving=%v", pEnd, moving)
	}
	if p, moving, rem := tr.Sync(t0.Add(300*time.Millisecond), true, true); p != 1 || moving || rem != 0 {
		t.Fatalf("ReduceMotion 打开应瞬切为 1: p=%v moving=%v rem=%v", p, moving, rem)
	}
}

func TestDialogMotionTrackDefersStartPastSlowOpenFrame(t *testing.T) {
	var tr DialogMotionTrack
	t0 := time.Unix(3000, 0)
	tr.Sync(t0, false, false)

	if p, moving, _ := tr.Sync(t0, true, false); p != 0 || !moving {
		t.Fatalf("打开瞬态应停在 0 并处于入场中: p=%v moving=%v", p, moving)
	}
	if p, moving, _, pending := tr.Status(t0); p != 0 || !moving || !pending {
		t.Fatalf("首帧绘制前 Status 应保持 pending 且不修改起点: p=%v moving=%v pending=%v", p, moving, pending)
	}
	firstVisible := t0.Add(40 * time.Millisecond)
	pFirst, moving, rem := tr.Sample(firstVisible)
	if pFirst <= 0.04 || pFirst >= 0.18 || !moving || rem != DialogEnterDuration-dialogEnterFirstFrameLead {
		t.Fatalf("耗时 40ms 的打开帧之后，首个可见帧应柔和起步并保留完整剩余入场时长: p=%v moving=%v rem=%v", pFirst, moving, rem)
	}
	if pNext, _, _ := tr.Sample(firstVisible.Add(16 * time.Millisecond)); pNext <= pFirst || pNext >= 0.45 {
		t.Fatalf("起步后 16ms 应平滑推进至入场前段: first=%v next=%v", pFirst, pNext)
	}
	if p, moving, _ := tr.Sample(firstVisible.Add(DialogEnterDuration - dialogEnterFirstFrameLead)); p != 1 || moving {
		t.Fatalf("从首个可见帧起走完剩余入场时长后应落定为 1: p=%v moving=%v", p, moving)
	}

	var initial DialogMotionTrack
	initial.Sync(t0, true, false)
	if p, moving, _ := initial.Sample(firstVisible); p <= 0.04 || p >= 0.18 || !moving {
		t.Fatalf("初始化即打开时首个可见帧应柔和起步告别 0 白顿: p=%v moving=%v", p, moving)
	}

	closeAt := t0.Add(time.Second)
	if p, moving, rem := tr.Sync(closeAt, false, false); p != 1 || !moving || rem != DialogExitDuration {
		t.Fatalf("稳态全开触发退场应从 1 起步并保留完整退场时长: p=%v moving=%v rem=%v", p, moving, rem)
	}
	// 退场同样享有首帧起点对齐：关闭触发后若遭遇 40ms 慢帧（离屏抓图 + VSync），首个绘制帧应从 1 起步而非直接跳步。
	firstExitFrame := closeAt.Add(40 * time.Millisecond)
	if p, moving, rem := tr.Sample(firstExitFrame); p != 1 || !moving || rem != DialogExitDuration {
		t.Fatalf("耗时 40ms 的关闭帧之后，首个退场帧应从 1 起步并保留完整退场时长: p=%v moving=%v rem=%v", p, moving, rem)
	}
	midExit := firstExitFrame.Add(40 * time.Millisecond)
	pExit, moving, _ := tr.Sample(midExit)
	if !moving || pExit <= 0.1 || pExit >= 0.9 {
		t.Fatalf("退场对齐后 40ms 进度应在中间段: p=%v moving=%v", pExit, moving)
	}
	tr.Sync(midExit, true, false)
	if p, _, _ := tr.Sample(midExit.Add(16 * time.Millisecond)); p <= pExit {
		t.Fatalf("退场途中折返应立即回升: exit=%v after=%v", pExit, p)
	}
}

func TestDialogExitCurveConvergence(t *testing.T) {
	var tr DialogMotionTrack
	t0 := time.Unix(4000, 0)
	tr.Sync(t0, true, true)
	tr.Sync(t0, false, false)
	start := t0.Add(16 * time.Millisecond)
	tr.Sample(start)

	// 60Hz（16.67ms/帧）退场倒数第 2 帧应柔和收敛至 < 2%，彻底消除原 EasePlumeIn ~28.5% 末帧断崖。
	penultimate, moving, _ := tr.Sample(start.Add(DialogExitDuration - 16*time.Millisecond))
	if !moving || penultimate >= 0.02 || penultimate <= 0 {
		t.Fatalf("退场倒数第 2 帧残余应收敛在 (0, 0.02)，got=%v moving=%v", penultimate, moving)
	}
	if end, moving, rem := tr.Sample(start.Add(DialogExitDuration)); end != 0 || moving || rem != 0 {
		t.Fatalf("退场结束后应归零停稳: end=%v moving=%v rem=%v", end, moving, rem)
	}
}

func TestDrawFrostedSurfaceOpacity(t *testing.T) {
	renderAt := func(opacity float32) uint8 {
		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(32), s.Height(32), s.Background(s.RGB(0, 0, 0))).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
					tint := s.RGBA(255, 255, 255, 0.60)
					DrawFrostedSurfaceOpacity(p, r, 4, tint, tint, 0, opacity)
				})
			})
		}, 32, 32)
		tt.Frame()
		return tt.Image().RGBAAt(16, 16).R
	}

	r0 := renderAt(0)
	rMid := renderAt(0.5)
	rFull := renderAt(1)
	if r0 != 0 {
		t.Fatalf("opacity=0 不应绘制遮罩，got R=%d", r0)
	}
	if rMid == 0 || rMid >= rFull {
		t.Fatalf("opacity=0.5 应位于 0 与 1 之间：r0=%d rMid=%d rFull=%d", r0, rMid, rFull)
	}
	if rFull < 140 || rFull > 165 {
		t.Fatalf("opacity=1 时 0.60 白色覆盖黑底应接近 153，got R=%d", rFull)
	}

	rt := ui.NewTester(func() {
		ui.Box().Style(s.Width(32), s.Height(32), s.Background(s.RGB(0, 0, 0))).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
				tint := s.RGBA(255, 255, 255, 1)
				DrawFrostedSurfaceOpacity(p, r, 4, tint, tint, 12, 1)
			})
		})
	}, 32, 32)
	rt.Frame()
	if cornerR, centerR := rt.Image().RGBAAt(0, 0).R, rt.Image().RGBAAt(16, 16).R; cornerR >= 16 || centerR < 240 {
		t.Fatalf("带 radius=12 的毛玻璃填充四角应保持圆角透明：cornerR=%d centerR=%d", cornerR, centerR)
	}
}

func TestDialogMotionTrackCustomDurationAndReduced(t *testing.T) {
	var tr DialogMotionTrack
	t0 := time.Unix(2000, 0)

	p0, moving, rem := tr.SyncWithDuration(t0, true, false, CardEnterDuration, CardExitDuration)
	if p0 != 0 || !moving || rem != CardEnterDuration {
		t.Fatalf("自定义时长首帧开启异常: p=%v moving=%v rem=%v", p0, moving, rem)
	}
	start := t0.Add(16 * time.Millisecond)
	tr.Sample(start)
	pMid, moving, remMid := tr.Sample(start.Add(75 * time.Millisecond))
	wantRem := CardEnterDuration - 75*time.Millisecond - dialogEnterFirstFrameLead
	if !moving || pMid <= 0.4 || pMid >= 1 || remMid != wantRem {
		t.Fatalf("自定义入场中段异常: p=%v moving=%v rem=%v wantRem=%v", pMid, moving, remMid, wantRem)
	}
	if pEnd, moving, remEnd := tr.Sample(start.Add(CardEnterDuration - dialogEnterFirstFrameLead)); pEnd != 1 || moving || remEnd != 0 {
		t.Fatalf("入场 150ms 后应收敛到 1: p=%v moving=%v rem=%v", pEnd, moving, remEnd)
	}

	pClose, moving, remClose := tr.SyncWithDuration(t0.Add(200*time.Millisecond), false, false, CardEnterDuration, CardExitDuration)
	if pClose != 1 || !moving || remClose != CardExitDuration {
		t.Fatalf("自定义时长关闭首帧异常: p=%v moving=%v rem=%v", pClose, moving, remClose)
	}
	if pClosed, moving, _ := tr.Sample(t0.Add(200*time.Millisecond + CardExitDuration)); pClosed != 0 || moving {
		t.Fatalf("退场 120ms 后应收敛到 0: p=%v moving=%v", pClosed, moving)
	}

	if p, moving, rem := tr.SyncWithDuration(t0.Add(400*time.Millisecond), true, true, CardEnterDuration, CardExitDuration); p != 1 || moving || rem != 0 {
		t.Fatalf("减弱动效打开应瞬切为 1: p=%v moving=%v rem=%v", p, moving, rem)
	}
	if p, moving, rem := tr.SyncWithDuration(t0.Add(410*time.Millisecond), false, true, CardEnterDuration, CardExitDuration); p != 0 || moving || rem != 0 {
		t.Fatalf("减弱动效关闭应瞬切为 0: p=%v moving=%v rem=%v", p, moving, rem)
	}
}

func TestDialogScaleFadeEffectAtOrigins(t *testing.T) {
	margin := ui.Point{X: 16, Y: 16}
	for _, tc := range []struct {
		name    string
		originX float32
		originY float32
	}{
		{name: "top-right", originX: 1, originY: 0},
		{name: "center", originX: 0.5, originY: 0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tr DialogMotionTrack
			open := ui.NewSignal(false)
			tester := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(s.RGB(0, 0, 0)))
				card := ui.Box().Key("env-card").Style(
					s.Position(s.Absolute), s.Left(40), s.Top(40), s.Width(200), s.Height(200),
					s.Background(s.RGB(220, 220, 220)),
				).Cache().Effect(DialogScaleFadeEffectAt(&tr, tc.originX, tc.originY, margin))
				ui.Effect(func() {
					tr.SyncWithDuration(c.Now(), open.Get(), false, CardEnterDuration, CardExitDuration)
					card.Repaint()
				})
			}, 300, 300)

			tester.Frame()
			if px := tester.Image().RGBAAt(140, 140); px.R != 0 {
				t.Fatalf("关闭态不应绘制像素: got=%v", px)
			}

			open.Set(true)
			tester.Frame()
			tester.Advance(15 * time.Millisecond)
			imgMid := tester.Image()
			if mid := imgMid.RGBAAt(140, 140); mid.R == 0 || mid.R >= 220 {
				t.Fatalf("%s 中段中心亮度应在 (0, 220): got=%v", tc.name, mid)
			}
			if tc.originX == 1 && tc.originY == 0 {
				if trPx := imgMid.RGBAAt(239, 41); trPx.R == 0 {
					t.Fatalf("右上角锚点缩放时右上缘 (239,41) 应保持贴边点亮，got=%v", trPx)
				}
				if blPx := imgMid.RGBAAt(40, 239); blPx.R != 0 {
					t.Fatalf("右上角锚点缩放时左下最外缘 (40,239) 应收缩回黑底，got=%v", blPx)
				}
			}

			tester.Advance(CardEnterDuration)
			tester.Frame()
			if steady := tester.Image().RGBAAt(140, 140); steady.R != 220 {
				t.Fatalf("%s 落定后中心应恢复 220，got=%v", tc.name, steady)
			}
		})
	}
}

func TestGlobalRestrainedRadiusScale(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := Compute(dark, AccentBlue, 0.5)
		if p.RXS != 6 || p.RSM != 8 || p.RBtn != 10 {
			t.Fatalf("dark=%v 基础圆角令牌异常：RXS=%v RSM=%v RBtn=%v", dark, p.RXS, p.RSM, p.RBtn)
		}
		if p.RCard < 12 || p.RCard > 14 {
			t.Fatalf("dark=%v 内嵌业务卡片圆角 RCard 应收紧在 [12, 14]，got=%v", dark, p.RCard)
		}
		if p.RDialog < 18 || p.RDialog > 20 {
			t.Fatalf("dark=%v 大弹窗/主输入框圆角 RDialog 应收紧在 [18, 20]，got=%v", dark, p.RDialog)
		}
		if !(p.RXS < p.RSM && p.RSM < p.RBtn && p.RBtn < p.RCard && p.RCard < p.RDialog && p.RDialog < p.RPill) {
			t.Fatalf("dark=%v 全局圆角阶梯必须严格单调递增：%+v", dark, []float32{p.RXS, p.RSM, p.RBtn, p.RCard, p.RDialog, p.RPill})
		}
		if p.RBubble > p.RDialog {
			t.Fatalf("dark=%v 用户气泡圆角 RBubble(%v) 不应大于 RDialog(%v)", dark, p.RBubble, p.RDialog)
		}
	}
}

func TestGlyphInkPrefersWhiteOnStatusDiscs(t *testing.T) {
	white, black := s.RGB(255, 255, 255), s.RGB(0, 0, 0)
	// 状态盘（Ok 压暗、Danger 红）上白色对比均达 3∶1，必须取白，杜绝 ReadableInk 数值择优画出的暗勾。
	for _, disc := range []s.Color{
		s.Hex("#3ecf8e").MixOklab(s.RGB(0, 0, 0), 0.34),
		s.Hex("#3ecf8e").MixOklab(s.RGB(0, 0, 0), 0.22),
		s.Hex("#f2555a"),
		s.Hex("#c92a30"),
	} {
		if got := GlyphInk(disc); got != white {
			t.Fatalf("状态盘 %v 上的字形墨色应为白，got=%v", disc, got)
		}
	}
	if got := GlyphInk(s.RGB(250, 250, 250)); got != black {
		t.Fatalf("近白底盘上应退回黑，got=%v", got)
	}
}

func TestChartColorsSoftPaletteAndOklabInterpolation(t *testing.T) {
	light := Compute(false, s.Hex("#339cff"), 0.6)
	dark := Compute(true, s.Hex("#339cff"), 0.6)
	mid := Mix(light, dark, 0.5)

	lc := ChartColors(light)
	dc := ChartColors(dark)
	mc := ChartColors(mid)

	muddyAmber := s.Hex("#d97706")
	muddyCrimson := s.Hex("#c92a30")
	for i := range lc {
		if lc[i].A == 0 || dc[i].A == 0 || mc[i].A == 0 {
			t.Fatalf("ChartColors[%d] 不可为透明: light=%+v mid=%+v dark=%+v", i, lc[i], mc[i], dc[i])
		}
		if lc[i] == muddyAmber || lc[i] == muddyCrimson {
			t.Fatalf("浅色图表色板[%d] 不应再使用浑浊土棕或猪肝红: %+v", i, lc[i])
		}
		if lc[i] == dc[i] {
			t.Fatalf("图表色板[%d] 应在明暗双主题有独立亮度调校: %+v", i, lc[i])
		}
		if mc[i] == lc[i] || mc[i] == dc[i] {
			t.Fatalf("DarkMix=0.5 时图表色板[%d] 应位于浅深之间的 Oklab 插值点: light=%+v mid=%+v dark=%+v", i, lc[i], mc[i], dc[i])
		}
	}
}
