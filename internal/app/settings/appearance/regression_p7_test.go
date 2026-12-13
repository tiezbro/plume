// regression_p7_test.go 验证 P7 外观页：ThemedBox 主题缩略图、ColorPicker 打开期调色零重建、行内代码前景副标题响应式与原地换肤。
package appearance

import (
	"bytes"
	"image"
	"math"
	"testing"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

func regionPixels(img *image.RGBA, rect image.Rectangle) []byte {
	b := rect.Intersect(img.Bounds())
	if b.Empty() {
		return nil
	}
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			out = append(out, c.R, c.G, c.B, c.A)
		}
	}
	return out
}

func avgLuminance(img *image.RGBA, rect image.Rectangle) float64 {
	b := rect.Intersect(img.Bounds())
	if b.Empty() {
		return 0
	}
	var sum float64
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			sum += (0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / 255.0
			count++
		}
	}
	return sum / float64(count)
}

func TestP7AppearanceThemedBoxColorPickerNoRebuildAndInlineCodeFgSubtitle(t *testing.T) {
	darkMode := false
	a, host, _ := newAppearanceTestApp(&darkMode)
	a.Prefs.ReduceMotion = "on"
	m := locales.In("zh-Hans")

	rootBuilds := 0
	tester := ui.NewTester(func() {
		rootBuilds++
		c := ui.Current()
		palRes := theme.NewResolver(func() theme.Target {
			_ = a.Signals.Watch(kit.DomainTheme)
			_ = a.Signals.Watch(kit.DomainSettings)
			return theme.Target{
				Dark:     darkMode,
				Accent:   a.Prefs.ResolvedAccentColorFor(darkMode),
				Contrast: 0.5,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		c.Root().Style(s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })))
		ui.ScrollView().Key("p7-app-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildAppearancePage(a, host, m)
			})
		})
	}, 960, 2200)
	tester.Frame()

	// 1. 验证浅色与深色主题缩略图卡经 theme.ThemedBox 隔离渲染：浅色卡明亮、深色卡深邃，且切换全局深色主题时原地换肤零根重建。
	findCardCanvas := func(label string) image.Rectangle {
		t.Helper()
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == label {
				return image.Rect(int(info.Bounds.X)+12, int(info.Bounds.Y)+12, int(info.Bounds.X+info.Bounds.W)-12, int(info.Bounds.Y)+68)
			}
		}
		t.Fatalf("找不到主题缩略图卡 %q", label)
		return image.Rectangle{}
	}
	lightCardRect := findCardCanvas(m.SettingsThemeLight())
	darkCardRect := findCardCanvas(m.SettingsThemeDark())
	lightLum := avgLuminance(tester.Image(), lightCardRect)
	darkLum := avgLuminance(tester.Image(), darkCardRect)
	if lightLum <= 0.70 || darkLum >= 0.35 {
		t.Fatalf("浅/深主题缩略图卡亮度隔离异常：lightLum=%.2f darkLum=%.2f", lightLum, darkLum)
	}

	// 1b. 验证「跟随系统」双主题缩略图卡经纯矢量几何半平面裁剪绘制（零 ClipPath）：
	// 左上浅色三角区明亮、右下深色三角区深邃，且切换全局深色主题时两半区保持独立亮暗对比。
	sysCardRect := findCardCanvas(m.SettingsThemeSystem())
	sysTopLeft := image.Rect(sysCardRect.Min.X+4, sysCardRect.Min.Y+4, sysCardRect.Min.X+sysCardRect.Dx()/3, sysCardRect.Min.Y+sysCardRect.Dy()/3)
	sysBotRight := image.Rect(sysCardRect.Max.X-sysCardRect.Dx()/3, sysCardRect.Max.Y-sysCardRect.Dy()/3, sysCardRect.Max.X-4, sysCardRect.Max.Y-4)
	if tl, br := avgLuminance(tester.Image(), sysTopLeft), avgLuminance(tester.Image(), sysBotRight); tl <= 0.70 || br >= 0.35 {
		t.Fatalf("跟随系统双主题缩略图卡对角分区亮度异常：topLeft=%.2f botRight=%.2f", tl, br)
	}

	bgLight := regionPixels(tester.Image(), image.Rect(2, 2, 12, 12))
	darkMode = true
	a.Signals.Notify(kit.DomainTheme)
	tester.Frame()
	if tl, br := avgLuminance(tester.Image(), sysTopLeft), avgLuminance(tester.Image(), sysBotRight); tl <= 0.70 || br >= 0.35 {
		t.Fatalf("切至深色主题后跟随系统双主题缩略图卡对角分区应仍保持左上浅/右下深：topLeft=%.2f botRight=%.2f", tl, br)
	}
	bgDark := regionPixels(tester.Image(), image.Rect(2, 2, 12, 12))
	if bytes.Equal(bgLight, bgDark) {
		t.Fatal("切换主题后页面背景色应原地响应更新")
	}
	if rootBuilds != 1 {
		t.Fatalf("原地换肤不应触发根视图重建，rootBuilds=%d", rootBuilds)
	}
	// 切回浅色并确认缩略图卡仍各自保持隔离亮度。
	darkMode = false
	a.Signals.Notify(kit.DomainTheme)
	tester.Frame()
	if avgLuminance(tester.Image(), lightCardRect) <= 0.70 || avgLuminance(tester.Image(), darkCardRect) >= 0.35 {
		t.Fatal("切回浅色后浅/深缩略图卡应继续保持独立亮暗主题")
	}

	// 2. 打开强调色 ColorPicker 弹层，连续更新强调色模拟拖拽，弹层与色块预设不得重建关闭。
	a.Settings.ColorPickerKey = "set-color-accent"
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if a.Settings.ColorPickerKey != "set-color-accent" {
		t.Fatal("ColorPicker 应处于打开态")
	}
	for _, hex := range []string{"#FF3366", "#22AA88", "#6644EE"} {
		a.Prefs.LightAccentColor = hex
		a.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
		tester.Frame()
		if a.Settings.ColorPickerKey != "set-color-accent" {
			t.Fatalf("调色 %s 期间 ColorPicker 弹层被异常关闭", hex)
		}
	}
	if rootBuilds != 1 {
		t.Fatalf("调色期间不应触发根视图重建，rootBuilds=%d", rootBuilds)
	}
	a.Settings.ColorPickerKey = ""
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	// 3. 行内代码自定义前景色副标题应实时响应自动/自定义切换。
	a.Prefs.InlineCodeMode = codetheme.InlineModeCustom
	a.Prefs.InlineCodeLightBg = "#EFEFEF"
	a.Prefs.InlineCodeLightFg = ""
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if !tester.HasText(m.SettingsInlineCodeFollowsBg()) {
		t.Fatalf("自动前景色时应展示副标题 %q，texts=%q", m.SettingsInlineCodeFollowsBg(), tester.Texts())
	}

	// 手动指定非自动前景色后副标题应立即消失。
	a.Prefs.InlineCodeLightFg = "#FF00AA"
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if tester.HasText(m.SettingsInlineCodeFollowsBg()) {
		t.Fatalf("指定自定义前景色后副标题 %q 应立即隐藏", m.SettingsInlineCodeFollowsBg())
	}

	// 清空自定义前景色恢复自动后副标题应立即恢复。
	a.Prefs.InlineCodeLightFg = ""
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if !tester.HasText(m.SettingsInlineCodeFollowsBg()) {
		t.Fatalf("恢复自动前景色后副标题 %q 应立即重新显示", m.SettingsInlineCodeFollowsBg())
	}

	assertCleanSignals(t, tester)
}

func TestSystemThemePreviewDiagonalVectorClipExactness(t *testing.T) {
	// 1. 纯几何半平面裁剪验证：正方形 [0,100]×[0,100] 被右上→左下对角线裁为精确左上直角三角形，
	// 跨对角线子矩形 [38,92]×[28,88] 交点精确落在 (72,28) 与 (38,62)。
	bounds := ui.Rect{X: 0, Y: 0, W: 100, H: 100}
	eval := func(pt ui.Point) float32 {
		return (pt.X-bounds.X)*bounds.H + (pt.Y-bounds.Y)*bounds.W - bounds.W*bounds.H
	}
	tri := clipPolyHalfPlane(roundedRectPoly(bounds, 0), eval)
	if len(tri) != 3 {
		t.Fatalf("整块画布对角裁剪应精确得到 3 顶点三角形，got=%v", tri)
	}
	cardClip := clipPolyHalfPlane(roundedRectPoly(ui.Rect{X: 38, Y: 28, W: 54, H: 60}, 0), eval)
	if len(cardClip) != 3 {
		t.Fatalf("主卡片 [38,92]×[28,88] 仅左上角在浅色半区，裁剪后应为 3 顶点三角形，got=%v", cardClip)
	}
	hasPoint := func(pts []ui.Point, wx, wy float32) bool {
		for _, pt := range pts {
			if math.Abs(float64(pt.X-wx)) < 0.01 && math.Abs(float64(pt.Y-wy)) < 0.01 {
				return true
			}
		}
		return false
	}
	for _, want := range [][2]float32{{38, 28}, {72, 28}, {38, 62}} {
		if !hasPoint(cardClip, want[0], want[1]) {
			t.Fatalf("主卡片对角裁剪缺少期望顶点 (%.0f,%.0f)，got=%v", want[0], want[1], cardClip)
		}
	}

	// 2. 真实光栅化渲染：直接绘制 160×80 双主题缩略图，验证对角线两侧（左上浅、右下深）与跨线主卡片两半区像素色值准确。
	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	tt := ui.NewTester(func() {
		canvas := ui.Box().Key("sys-preview-direct").Style(s.Width(160), s.Height(80), s.Overflow(s.Clip), s.Radius(8))
		canvas.Draw(func(painter *ui.Painter, rect ui.Rect) {
			drawThemePreviewMini(painter, rect, mygo.ThemeSystem, lightPal, darkPal, lightPal, theme.AccentBlue)
		})
	}, 160, 80)
	defer tt.Close()
	tt.Frame()

	img := tt.Image()
	// 侧栏上部 (16, 12) 应为浅色侧栏，侧栏右下斜切外 (46, 70) 应为深色侧栏。
	lumBarTop := avgLuminance(img, image.Rect(10, 8, 28, 24))
	lumBarBot := avgLuminance(img, image.Rect(38, 62, 50, 74))
	if lumBarTop <= 0.80 || lumBarBot >= 0.25 {
		t.Fatalf("侧栏对角斜切像素亮度异常：top=%.2f bot=%.2f", lumBarTop, lumBarBot)
	}
	// 主卡片左上角内部 (68, 28) 位于浅色半区，右下角内部 (126, 60) 位于深色半区。
	lumCardTL := avgLuminance(img, image.Rect(64, 24, 74, 32))
	lumCardBR := avgLuminance(img, image.Rect(120, 54, 138, 66))
	if lumCardTL <= 0.80 || lumCardBR >= 0.25 {
		t.Fatalf("跨对角线主卡片两半区亮度异常：tl=%.2f br=%.2f", lumCardTL, lumCardBR)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects: %v", se)
	}
}

func TestAppearanceMigratedStringsLocaleRoundTrip(t *testing.T) {
	darkMode := false
	a, host, _ := newAppearanceTestApp(&darkMode)
	a.Prefs.ReduceMotion = "on"
	zh := locales.In("zh-Hans")
	en := locales.In("en")

	tester := ui.NewTester(func() {
		c := ui.Current()
		pal := theme.Compute(false, theme.AccentBlue, 0.5)
		pal.Reduced = true
		theme.With(pal, func() {
			ui.DynamicOn(c.Locale, func(loc string) {
				ui.ScrollView().Key("app-locale-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
						BuildAppearancePage(a, host, locales.In(loc))
					})
				})
			})
		})
	}, 960, 2400)
	defer tester.SetLocale("")

	zhWanted := []string{
		zh.SettingsPointerCursorTitle(), zh.SettingsPointerCursorDetail(),
		zh.SettingsInlineCodeBorderTitle(), zh.SettingsInlineCodeBorderDetail(),
		zh.SettingsCodeLetterSpacingTitle(), zh.SettingsCodeLetterSpacingDetail(),
	}
	enWanted := []string{
		en.SettingsPointerCursorTitle(), en.SettingsPointerCursorDetail(),
		en.SettingsInlineCodeBorderTitle(), en.SettingsInlineCodeBorderDetail(),
		en.SettingsCodeLetterSpacingTitle(), en.SettingsCodeLetterSpacingDetail(),
	}

	tester.SetLocale("zh-Hans")
	tester.Frame()
	for _, want := range zhWanted {
		if !tester.HasText(want) {
			t.Fatalf("中文态外观页缺少词条 %q", want)
		}
	}

	tester.SetLocale("en")
	tester.Frame()
	for _, want := range enWanted {
		if !tester.HasText(want) {
			t.Fatalf("英文态外观页缺少词条 %q，texts=%v", want, tester.Texts())
		}
		for _, r := range want {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文词条不得包含中文字符: %q", want)
			}
		}
	}
	for _, stale := range zhWanted {
		if tester.HasText(stale) {
			t.Fatalf("英文态外观页残留中文词条 %q", stale)
		}
	}

	tester.SetLocale("zh-Hans")
	tester.Frame()
	for _, want := range zhWanted {
		if !tester.HasText(want) {
			t.Fatalf("切回中文后外观页未恢复词条 %q", want)
		}
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("OwnedWrites: %v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects: %v", se)
	}
}
