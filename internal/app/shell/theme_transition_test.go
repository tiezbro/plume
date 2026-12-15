package shell

import (
	"image/color"
	"testing"
	"time"

	"github.com/egoist/mygo"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func pixelLuma(c color.RGBA) float64 {
	return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
}

func TestThemeSmoothOklabTransitionAndReversal(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.settle()

	lightPal := kit.PlumePalette(false, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(false))
	darkPal := kit.PlumePalette(true, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(true))

	chatX, chatY := int(kit.RailWidth+kit.SidebarDefaultWidth)+60, 140
	sideX, sideY := int(kit.RailWidth)+40, 300

	startImg := h.tester.Image()
	startChat := startImg.RGBAAt(chatX, chatY)
	startSide := startImg.RGBAAt(sideX, sideY)
	if startChat.R != lightPal.Shell.R || startChat.G != lightPal.Shell.G || startChat.B != lightPal.Shell.B {
		t.Fatalf("初始浅色对话底色 = %v, want %+v", startChat, lightPal.Shell)
	}

	// 1. 切换到深色后，在不同时间采样，确认首帧迅速响应并按 Oklab 单调柔和变暗，190ms 内干脆落定。
	h.tester.SetDark(true)
	h.tester.Advance(16 * time.Millisecond)
	mid1Img := h.tester.Image()
	mid1Chat := mid1Img.RGBAAt(chatX, chatY)
	mid1Side := mid1Img.RGBAAt(sideX, sideY)

	h.tester.Advance(39 * time.Millisecond)
	mid2Img := h.tester.Image()
	mid2Chat := mid2Img.RGBAAt(chatX, chatY)
	mid2Side := mid2Img.RGBAAt(sideX, sideY)

	lStart, lMid1, lMid2, lDark := pixelLuma(startChat), pixelLuma(mid1Chat), pixelLuma(mid2Chat), pixelLuma(color.RGBA{R: darkPal.Shell.R, G: darkPal.Shell.G, B: darkPal.Shell.B, A: 255})
	if !(lStart > lMid1+25 && lMid1 > lMid2+10 && lMid2 > lDark+2) {
		t.Fatalf("浅→深过渡期间对话底色应迅速起步且单调柔和变暗，实际亮度 start=%.1f -> 32ms=%.1f -> 87ms=%.1f -> dark=%.1f",
			lStart, lMid1, lMid2, lDark)
	}
	if !(pixelLuma(startSide) > pixelLuma(mid1Side)+10 && pixelLuma(mid1Side) > pixelLuma(mid2Side)+5) {
		t.Fatalf("浅→深过渡期间侧栏应与主区域同步迅速变暗，实际 start=%v -> 32ms=%v -> 87ms=%v",
			startSide, mid1Side, mid2Side)
	}

	// 2. 过渡中途反向切回浅色：应从当前中间亮度顺滑回升，不得先瞬跳深色或瞬跳纯白。
	h.tester.SetDark(false)
	h.tester.Advance(29 * time.Millisecond)
	revMid := h.tester.Image().RGBAAt(chatX, chatY)
	lRevMid := pixelLuma(revMid)
	if !(lRevMid > lMid2+8 && lRevMid < lStart-4) {
		t.Fatalf("中途反向切回浅色应从中间色顺滑回升：mid2=%.1f -> rev45ms=%.1f -> light=%.1f", lMid2, lRevMid, lStart)
	}

	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	settledLight := h.tester.Image().RGBAAt(chatX, chatY)
	if settledLight.R != lightPal.Shell.R || settledLight.G != lightPal.Shell.G || settledLight.B != lightPal.Shell.B {
		t.Fatalf("过渡完成后应精准落定浅色底色：%v, want %+v", settledLight, lightPal.Shell)
	}

	// 3. 打开设置弹窗后切深色：验证弹窗卡片外框（shell）与内部卡片（card）同步迅速变暗，无滞后撕裂，且 240ms 内精准落定。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.notifyAll()
	h.settle()
	presetRect, ok := h.tester.Find("配色预设")
	if !ok {
		t.Fatal("外观页未找到「配色预设」行")
	}
	// 取「浅色/深色主题」设置卡片内配色预设行中部留白（避开左侧文字与右侧色点，且不受顶部页面标题高度影响）。
	cardX, cardY := int(presetRect.X+180), int(presetRect.Y+presetRect.H/2)
	h.tester.SetDark(true)
	h.tester.Advance(34 * time.Millisecond)
	midSetImg := h.tester.Image()
	headerPx := midSetImg.RGBAAt(620, 81)
	cardPx := midSetImg.RGBAAt(cardX, cardY)
	if lHdr := pixelLuma(headerPx); !(lHdr < lStart-25 && lHdr > lDark+10) {
		t.Fatalf("设置弹窗顶栏在明暗过渡中应迅速同步变色，50ms 亮度=%.1f (light=%.1f dark=%.1f)", lHdr, lStart, lDark)
	}
	if lCard := pixelLuma(cardPx); !(lCard < lStart-25 && lCard > lDark+10) {
		t.Fatalf("设置弹窗内容卡片在明暗过渡中应迅速同步变色，50ms 亮度=%.1f (light=%.1f dark=%.1f)", lCard, lStart, lDark)
	}
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	settledSetImg := h.tester.Image()
	settledHdrPx := settledSetImg.RGBAAt(620, 81)
	if settledHdrPx.R != darkPal.Shell.R || settledHdrPx.G != darkPal.Shell.G || settledHdrPx.B != darkPal.Shell.B {
		t.Fatalf("设置弹窗顶栏落定深色异常：got=%v want=%+v", settledHdrPx, darkPal.Shell)
	}
	settledCardPx := settledSetImg.RGBAAt(cardX, cardY)
	if settledCardPx.R != darkPal.Card.R || settledCardPx.G != darkPal.Card.G || settledCardPx.B != darkPal.Card.B {
		t.Fatalf("设置弹窗卡片落定深色异常：got=%v want=%+v", settledCardPx, darkPal.Card)
	}
}

func TestThemeReduceMotionInstantSnap(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	h.tester.SetDark(false)
	h.settle()

	darkPal := kit.PlumePalette(true, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(true))
	chatX, chatY := int(kit.RailWidth+kit.SidebarDefaultWidth)+60, 140

	h.tester.SetDark(true)
	h.tester.Frame()
	px := h.tester.Image().RGBAAt(chatX, chatY)
	if px.R != darkPal.Shell.R || px.G != darkPal.Shell.G || px.B != darkPal.Shell.B {
		t.Fatalf("开启减少动态效果后切深色应单帧瞬间到位：got=%v want=%+v", px, darkPal.Shell)
	}
}

func TestWindowVibrancySmoothOuterEnvelope(t *testing.T) {
	lightPal := kit.PlumePalette(false, setdialog.AccentPresets[0].Color, 0.6)
	darkPal := kit.PlumePalette(true, setdialog.AccentPresets[0].Color, 0.6)
	if got := lightPal.WindowOuterColor(true); got != lightPal.WindowTint {
		t.Fatalf("浅色稳态毛玻璃底色应保持 windowTint：got=%+v want=%+v", got, lightPal.WindowTint)
	}
	if got := darkPal.WindowOuterColor(true); got != darkPal.WindowTint {
		t.Fatalf("深色稳态毛玻璃底色应保持 windowTint：got=%+v want=%+v", got, darkPal.WindowTint)
	}
	mid := kit.MixPalette(lightPal, darkPal, 0.5)
	midOuter := mid.WindowOuterColor(true)
	if midOuter.A <= mid.WindowTint.A {
		t.Fatalf("过渡中点毛玻璃外圈应柔和抬高不透明度缓冲系统底层切换：midOuter.A=%d <= midTint.A=%d", midOuter.A, mid.WindowTint.A)
	}
}

func TestRailSkinStudioModalAndThemeTransition(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.settle()

	if _, ok := h.tester.Find("切换明暗主题"); ok {
		t.Fatal("不应再渲染旧活动栏「切换明暗主题」按钮")
	}

	lightPal := kit.PlumePalette(false, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(false))
	darkPal := kit.PlumePalette(true, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(true))

	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("点击顶栏「搜索」打开命令面板失败：%v", err)
	}
	h.settle()
	if err := h.tester.Click("换肤工坊"); err != nil {
		t.Fatalf("点击命令面板「换肤工坊」入口失败：%v", err)
	}
	h.settle()
	if !h.app.SkinStudio.DialogOpen || h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("打开「换肤工坊」应以弹窗呈现且不展开侧边面板：dialog=%v panel=%v", h.app.SkinStudio.DialogOpen, h.app.panelCtrl.IsPanelOpen())
	}

	// 采样弹窗内部空白背景像素（标题栏右侧空白区），确认点击弹窗内「深色」触发平滑 Oklab 主题过渡并落定深色。
	closeRect, ok := h.tester.Find("关闭 (Esc)")
	if !ok {
		t.Fatal("换肤工坊弹窗关闭按钮应可见")
	}
	sampleX := int(closeRect.X - 24)
	sampleY := int(closeRect.Y + closeRect.H/2)
	if err := h.tester.Click("深色"); err != nil {
		t.Fatalf("点击换肤工坊弹窗内「深色」失败：%v", err)
	}
	if h.app.Prefs.Theme != string(mygo.ThemeDark) {
		t.Fatalf("浅色下在换肤工坊点击「深色」应切为深色，实际 %q", h.app.Prefs.Theme)
	}
	h.tester.Advance(32 * time.Millisecond)
	midLuma := pixelLuma(h.tester.Image().RGBAAt(sampleX, sampleY))
	if !(midLuma < float64(lightPal.Shell.R)-25 && midLuma > float64(darkPal.Shell.R)+10) {
		t.Fatalf("点击「深色」后应迅速响应并平滑过渡，48ms 亮度=%.1f", midLuma)
	}
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	if got := h.tester.Image().RGBAAt(sampleX, sampleY); got.R != darkPal.Shell.R {
		t.Fatalf("切换深色后应落定深色底色：got=%v want=%+v", got, darkPal.Shell)
	}

	if err := h.tester.Click("浅色"); err != nil {
		t.Fatalf("深色下点击换肤工坊弹窗内「浅色」失败：%v", err)
	}
	if h.app.Prefs.Theme != string(mygo.ThemeLight) {
		t.Fatalf("深色下在换肤工坊点击「浅色」应切为浅色，实际 %q", h.app.Prefs.Theme)
	}
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	if got := h.tester.Image().RGBAAt(sampleX, sampleY); got.R != lightPal.Shell.R {
		t.Fatalf("再次切换浅色后应落定浅色底色：got=%v want=%+v", got, lightPal.Shell)
	}
}

func TestComposerCardAndWelcomeZeroLagDuringThemeSwitch(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(false)
	h.settle()

	lightPal := kit.PlumePalette(false, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(false))
	darkPal := kit.PlumePalette(true, setdialog.AccentPresets[0].Color, h.app.Prefs.ContrastValueFor(true))

	// 定位输入框卡片空白底色像素（composer-input 右上无占位符区域，完全位于 composer-card 内部）。
	inputRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatalf("未在欢迎页找到消息输入框区域")
	}
	cardX := int(inputRect.X + inputRect.W - 20)
	cardY := int(inputRect.Y + 14)
	bgX, bgY := int(kit.RailWidth+kit.SidebarDefaultWidth)+60, 140

	startImg := h.tester.Image()
	startCard := startImg.RGBAAt(cardX, cardY)
	if startCard.R != lightPal.Float.R || startCard.G != lightPal.Float.G || startCard.B != lightPal.Float.B {
		t.Fatalf("初始浅色 composer-card 底色 = %v, want %+v (采样点=%d,%d rect=%+v)", startCard, lightPal.Float, cardX, cardY, inputRect)
	}

	// 1. 浅 → 深：45ms 采样，输入框卡片与背景必须同步变暗，绝不能滞留在纯白（复现录屏 00:01 的核心缺陷场景）。
	panelskinstudio.ChooseSkinStudioSystemTheme(&h.app.App, &h.app.panels.skinstudio, mygo.ThemeDark)
	h.tester.Frame()
	h.tester.Advance(45 * time.Millisecond)
	h.tester.Frame()
	midImg := h.tester.Image()
	midCard := midImg.RGBAAt(cardX, cardY)
	midBg := midImg.RGBAAt(bgX, bgY)
	lStartCard := pixelLuma(startCard)
	lMidCard := pixelLuma(midCard)
	lMidBg := pixelLuma(midBg)
	lDarkCard := pixelLuma(color.RGBA{R: darkPal.Float.R, G: darkPal.Float.G, B: darkPal.Float.B, A: 255})
	if !(lMidCard < lStartCard-60 && lMidCard > lDarkCard+5) {
		t.Fatalf("浅→深 45ms 时 composer-card 应同步迅速变暗（禁止滞留纯白）：start=%.1f -> 45ms=%.1f (bg=%.1f, dark=%.1f)",
			lStartCard, lMidCard, lMidBg, lDarkCard)
	}
	// 卡片与背景在 45ms 应保持同一相位，亮度差不得超过 25（此前滞留白块时差值 > 110）。
	if diff := lMidCard - lMidBg; diff > 25 || diff < -25 {
		t.Fatalf("浅→深 45ms 时 composer-card 与背景出现明显撕裂不同步：card=%.1f bg=%.1f diff=%.1f", lMidCard, lMidBg, diff)
	}

	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	settledDarkCard := h.tester.Image().RGBAAt(cardX, cardY)
	if settledDarkCard.R != darkPal.Float.R || settledDarkCard.G != darkPal.Float.G || settledDarkCard.B != darkPal.Float.B {
		t.Fatalf("深色稳态 composer-card 底色异常：got=%v want=%+v", settledDarkCard, darkPal.Float)
	}

	// 2. 深 → 浅：45ms 采样，输入框卡片同样与背景同步提亮，240ms 精准回到浅色纯白。
	panelskinstudio.ChooseSkinStudioSystemTheme(&h.app.App, &h.app.panels.skinstudio, mygo.ThemeLight)
	h.tester.Frame()
	h.tester.Advance(45 * time.Millisecond)
	h.tester.Frame()
	revImg := h.tester.Image()
	revCard := revImg.RGBAAt(cardX, cardY)
	revBg := revImg.RGBAAt(bgX, bgY)
	lRevCard := pixelLuma(revCard)
	lRevBg := pixelLuma(revBg)
	if !(lRevCard > lDarkCard+60 && lRevCard < lStartCard-5) {
		t.Fatalf("深→浅 45ms 时 composer-card 应同步迅速提亮：dark=%.1f -> 45ms=%.1f (bg=%.1f, light=%.1f)",
			lDarkCard, lRevCard, lRevBg, lStartCard)
	}
	if diff := lRevCard - lRevBg; diff > 25 || diff < -25 {
		t.Fatalf("深→浅 45ms 时 composer-card 与背景出现明显撕裂不同步：card=%.1f bg=%.1f diff=%.1f", lRevCard, lRevBg, diff)
	}

	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	settledLightCard := h.tester.Image().RGBAAt(cardX, cardY)
	if settledLightCard.R != lightPal.Float.R || settledLightCard.G != lightPal.Float.G || settledLightCard.B != lightPal.Float.B {
		t.Fatalf("浅色稳态 composer-card 底色异常：got=%v want=%+v", settledLightCard, lightPal.Float)
	}
}
