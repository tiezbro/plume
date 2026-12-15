// settings_appearance_theme_cards.go 使用单次解析 SDF GPU 着色器渲染圆润高定的浅色/深色/跟随系统主题缩略图卡，确保取色与换肤时零重建且四角丝滑圆润。
package appearance

import (
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// themePreviewCardShader 用单次解析 SDF 片元着色器渲染带同心大圆角、柔和渐变壁纸、
// 悬浮迷你 macOS 圆角应用窗口（三色圆珠、迷你侧栏、对话气泡与实时强调色发送圆钮）的高清主题缩略图。
// Mode: 0 = 跟随系统（垂直左浅右深双生窗口）, 1 = 浅色, 2 = 深色。
var themePreviewCardShader = shader.MustCompile(`package main

var Mode float
var AccentColor vec4

func sdRoundRect(p, halfSize vec2, rad float) float {
	r := min(rad, min(halfSize.x, halfSize.y))
	q := abs(p) - halfSize + vec2(r)
	return length(max(q, vec2(0.0))) + min(max(q.x, q.y), 0.0) - r
}

func smoothCov(d, aa float) float {
	t := clamp((aa*0.5-d)/max(aa, 1e-4), 0.0, 1.0)
	return t * t * (3.0 - 2.0*t)
}

func smooth01(t float) float {
	c := clamp(t, 0.0, 1.0)
	return c * c * (3.0 - 2.0*c)
}

func boxCov(pos, minP, maxP vec2, rad, aa float) float {
	c := (minP + maxP) * 0.5
	hs := max((maxP-minP)*0.5, vec2(0.1))
	return smoothCov(sdRoundRect(pos-c, hs, rad), aa)
}

func Fragment(dst vec4, pos vec2) vec4 {
	sz := rectSize()
	w := max(sz.x, 1.0)
	h := max(sz.y, 1.0)
	aa := max(1.15/max(pixelScale(), 1.0), 0.55)

	// 1. 外框丝滑大圆角裁切（r = 10px，与外卡 Radius 16 + Padding 6 精确同心）。
	outerRad := min(10.0, min(w, h)*0.22)
	dOuter := sdRoundRect(pos-sz*0.5, sz*0.5, outerRad)
	outerCov := smoothCov(dOuter, aa)
	if outerCov <= 0.002 {
		return vec4(0.0)
	}

	// 2. 明暗因子：0=浅色，1=深色；跟随系统采用垂直中分丝滑双生过渡。
	midX := w * 0.5
	dark := 0.0
	if Mode > 1.5 {
		dark = 1.0
	} else if Mode < 0.5 {
		dark = smooth01((pos.x - (midX - aa*0.5)) / max(aa, 0.01))
	}

	// 3. 柔和氛围壁纸背景（浅色晨雾冰蓝暖杏渐变，深色星夜靛蓝极光渐变）。
	u := pos.x / w
	v := pos.y / h
	gLight := vec3(0.922, 0.942, 0.976)
	gLight = mix(gLight, vec3(0.842, 0.908, 0.992), smooth01(1.0-length(vec2((u-0.16)/0.72, (v-0.18)/0.85)))*0.78)
	gLight = mix(gLight, vec3(0.980, 0.922, 0.904), smooth01(1.0-length(vec2((u-0.86)/0.68, (v-0.82)/0.85)))*0.62)

	gDark := vec3(0.112, 0.128, 0.168)
	gDark = mix(gDark, vec3(0.168, 0.236, 0.360), smooth01(1.0-length(vec2((u-0.18)/0.75, (v-0.20)/0.88)))*0.72)
	gDark = mix(gDark, vec3(0.180, 0.140, 0.252), smooth01(1.0-length(vec2((u-0.84)/0.68, (v-0.84)/0.85)))*0.58)

	col := mix(gLight, gDark, dark)

	// 4. 居中悬浮圆润迷你 Plume 应用窗口（四周留柔和壁纸画框与空气窗影）。
	padX := max(11.0, w*0.068)
	padTop := max(9.5, h*0.115)
	padBot := max(8.5, h*0.105)
	winMin := vec2(padX, padTop)
	winMax := vec2(w-padX, h-padBot)
	winC := (winMin + winMax) * 0.5
	winHS := max((winMax-winMin)*0.5, vec2(4.0))
	winRad := 7.0

	dWin := sdRoundRect(pos-winC, winHS, winRad)
	dWinSh := sdRoundRect(pos-winC-vec2(0.0, 2.0), winHS+vec2(0.5), winRad+0.5)
	shA := exp(-max(dWinSh, 0.0)*0.30) * mix(0.11, 0.38, dark)
	col = mix(col, vec3(0.04, 0.06, 0.12), shA*(1.0-smoothCov(dWin, aa)))

	winCov := smoothCov(dWin, aa)
	if winCov > 0.001 {
		winW := winMax.x - winMin.x
		winH := winMax.y - winMin.y
		sideW := winW * 0.31
		splitX := winMin.x + sideW

		winBody := mix(vec3(0.996, 0.997, 1.0), vec3(0.128, 0.136, 0.156), dark)
		sideBg := mix(vec3(0.955, 0.962, 0.976), vec3(0.162, 0.172, 0.196), dark)
		sideMask := smooth01((splitX - pos.x) / max(aa, 0.01))
		wc := mix(winBody, sideBg, sideMask)

		// 左侧三颗圆润 macOS 交通灯小圆珠。
		dotY := winMin.y + 7.5
		dotX0 := winMin.x + 8.0
		dotGap := 5.6
		dotR := 1.85
		wc = mix(wc, vec3(0.98, 0.41, 0.39), smoothCov(length(pos-vec2(dotX0, dotY))-dotR, aa))
		wc = mix(wc, vec3(0.98, 0.74, 0.27), smoothCov(length(pos-vec2(dotX0+dotGap, dotY))-dotR, aa))
		wc = mix(wc, vec3(0.28, 0.79, 0.46), smoothCov(length(pos-vec2(dotX0+dotGap*2.0, dotY))-dotR, aa))

		// 侧栏 3 条圆润导航胶囊（首条选中带强调色淡光）。
		navX0 := winMin.x + 6.5
		navX1 := splitX - 6.5
		acc := AccentColor.rgb
		navActBg := mix(mix(vec3(1.0), acc, 0.15), mix(vec3(0.20), acc, 0.28), dark)
		navLine := mix(vec3(0.83, 0.85, 0.89), vec3(0.28, 0.30, 0.35), dark)
		wc = mix(wc, navActBg, boxCov(pos, vec2(navX0, winMin.y+15.5), vec2(navX1, winMin.y+23.5), 3.0, aa))
		wc = mix(wc, acc, smoothCov(length(pos-vec2(navX0+4.2, winMin.y+19.5))-1.6, aa))
		wc = mix(wc, mix(vec3(0.25, 0.28, 0.34), vec3(0.84, 0.87, 0.92), dark), boxCov(pos, vec2(navX0+8.2, winMin.y+18.2), vec2(navX1-5.0, winMin.y+20.8), 1.3, aa)*0.65)
		wc = mix(wc, navLine, boxCov(pos, vec2(navX0+2.0, winMin.y+28.5), vec2(navX1-8.0, winMin.y+31.3), 1.4, aa))
		wc = mix(wc, navLine, boxCov(pos, vec2(navX0+2.0, winMin.y+36.0), vec2(navX1-13.0, winMin.y+38.8), 1.4, aa))

		// 右侧对话主区：右上用户气泡 + 中部两行 AI 回复胶囊 + 底部圆润输入框与强调色发送圆钮。
		chatX0 := splitX + 9.0
		chatX1 := winMax.x - 9.0
		chatW := max(chatX1-chatX0, 10.0)

		userBub := mix(vec3(0.928, 0.942, 0.966), vec3(0.215, 0.232, 0.270), dark)
		wc = mix(wc, userBub, boxCov(pos, vec2(chatX1-chatW*0.44, winMin.y+8.5), vec2(chatX1, winMin.y+17.0), 4.2, aa))

		aiLine1 := mix(vec3(0.76, 0.79, 0.84), vec3(0.42, 0.45, 0.52), dark)
		aiLine2 := mix(vec3(0.84, 0.86, 0.90), vec3(0.32, 0.35, 0.41), dark)
		wc = mix(wc, aiLine1, boxCov(pos, vec2(chatX0, winMin.y+23.5), vec2(chatX0+chatW*0.76, winMin.y+27.2), 1.85, aa))
		wc = mix(wc, aiLine2, boxCov(pos, vec2(chatX0, winMin.y+31.2), vec2(chatX0+chatW*0.54, winMin.y+34.9), 1.85, aa))

		// 底部圆润输入胶囊 + 实时强调色发送圆钮。
		inMin := vec2(chatX0, winMax.y-16.5)
		inMax := vec2(chatX1, winMax.y-5.5)
		inBg := mix(vec3(0.955, 0.962, 0.976), vec3(0.180, 0.192, 0.220), dark)
		wc = mix(wc, inBg, boxCov(pos, inMin, inMax, 5.5, aa))
		sendC := vec2(inMax.x-5.8, (inMin.y+inMax.y)*0.5)
		wc = mix(wc, acc, smoothCov(length(pos-sendC)-3.6, aa))
		// 输入框内左侧轻柔占位短横。
		wc = mix(wc, aiLine2, boxCov(pos, vec2(inMin.x+5.5, (inMin.y+inMax.y)*0.5-1.2), vec2(inMin.x+min(chatW*0.36, 36.0), (inMin.y+inMax.y)*0.5+1.2), 1.2, aa)*0.85)

		// 窗口细腻玻璃内描边。
		winEdge := smoothCov(abs(dWin+0.45)-0.45, aa)
		winEdgeCol := mix(vec3(0.06, 0.09, 0.16), vec3(1.0, 1.0, 1.0), dark)
		wc = mix(wc, winEdgeCol, winEdge*mix(0.075, 0.11, dark))

		// 迷你窗口侧栏柔和细线。
		_ = winH
		col = mix(col, wc, winCov)
	}

	// 5. 跟随系统垂直中分轻光丝 + 外框细腻内高光描边。
	if Mode < 0.5 {
		midLine := smoothCov(abs(pos.x-midX)-0.4, aa)
		col = mix(col, vec3(1.0, 1.0, 1.0), midLine*0.32)
	}
	outerEdge := smoothCov(abs(dOuter+0.5)-0.45, aa)
	outerEdgeCol := mix(vec3(0.06, 0.09, 0.16), vec3(1.0, 1.0, 1.0), dark)
	col = mix(col, outerEdgeCol, outerEdge*mix(0.065, 0.10, dark))

	return vec4(col*outerCov, outerCov)
}
`)

var (
	themePreviewModeUniform   = themePreviewCardShader.Uniform("Mode")
	themePreviewAccentUniform = themePreviewCardShader.Uniform("AccentColor")
)

func themeSourceIcon(source mygo.ThemeSource) *ui.SVG {
	switch source {
	case mygo.ThemeLight:
		return icons.Sun
	case mygo.ThemeDark:
		return icons.Moon
	default:
		return icons.Monitor
	}
}

func (a *view) buildThemeSourceCards(m locales.Messages, darkMemo *ui.Memo[bool], skinMemo *ui.Memo[skinBannerKey]) {
	r := theme.Reader()
	ss := a.settingsSignals()

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)

	resolveSelection := func() (selected mygo.ThemeSource, hasSkin bool) {
		_, skinBase, ok := a.activeStudioSkinInfo(m)
		if ok {
			if skinBase == "dark" {
				return mygo.ThemeDark, true
			}
			return mygo.ThemeLight, true
		}
		sel := mygo.ThemeSource(a.prefs.Theme)
		if sel != mygo.ThemeLight && sel != mygo.ThemeDark {
			sel = mygo.ThemeSystem
		}
		return sel, false
	}

	previewAccent := func() s.Color {
		if _, _, ok := a.activeStudioSkinInfo(m); ok {
			return r.Peek().Accent
		}
		return a.prefs.ResolvedAccentColorFor(a.effectiveDarkMode())
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(m.SettingsThemeTitle()).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.LetterSpacing(0.32),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(0, theme.Space4),
		)
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			themeLabels := kit.ThemeOptionLabels(m)
			for i, src := range kit.ThemeSources {
				source := src
				label := themeLabels[i]
				icon := themeSourceIcon(source)
				hasSkinFn := func() bool {
					return skinMemo.Get().hasSkin
				}
				isSel := func() bool {
					_ = ss.Theme.Get()
					_ = skinMemo.Get()
					sel, _ := resolveSelection()
					return sel == source
				}
				action.CardSurface(primitive.ClickableBoxSpec{
					Key:          "set-theme-card-" + string(source),
					Label:        func() string { return label },
					Tone:         primitive.ToneBare,
					CustomRadius: 16,
					Padding:      s.Padding(6, 6, 10, 6),
					Disabled:     hasSkinFn,
					ExtraStyle: []s.Attr{
						s.Grow(1), s.MinWidth(0), s.BorderWidth(1),
						s.Dynamic(func() s.Attr {
							_ = ss.Theme.Get()
							_ = skinMemo.Get()
							cur := r.Get()
							sel, hasSkin := resolveSelection()
							selected := sel == source
							cardBg := s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)
							borderCol := s.RGBA(15, 23, 42, 0.055).Mix(cur.LineSoft, cur.DarkMix)
							if selected {
								borderCol = cur.Accent.Alpha(theme.Lerp(0.62, 0.78, cur.DarkMix))
								cardBg = cardBg.Mix(cur.Accent, theme.Lerp(0.032, 0.07, cur.DarkMix))
							}
							attrs := []s.Attr{s.Background(cardBg), s.BorderColor(borderCol), theme.CardShadowAttr(cur.DarkMix)}
							if hasSkin {
								attrs = append(attrs, s.Opacity(0.75))
							} else {
								attrs = append(attrs, theme.HoverAttr(cur.Animating))
								if !selected {
									attrs = append(attrs, s.Hover(s.BorderColor(cur.Accent.Alpha(0.32))))
								}
							}
							return s.Of(attrs...)
						}),
					},
					OnClick: func() {
						if _, hasSkin := resolveSelection(); hasSkin {
							return
						}
						a.setThemeSource(source)
						a.syncSettingsSignals()
						a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Column().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(s.Fill), s.Height(86)).Children(func() {
								vals := themePreviewCardShader.NewValues()
								canvas := ui.Box().Style(s.Width(s.Fill), s.Height(86))
								canvas.Draw(func(painter *ui.Painter, rect ui.Rect) {
									drawThemePreviewMiniWithValues(painter, rect, source, lightPal, darkPal, previewAccent(), vals)
								})
								theme.RepaintOn(canvas, r)

								type cardRepaintKey struct {
									dark   bool
									colors state.AppearanceColorsSnap
									skin   skinBannerKey
								}
								firstSync := true
								ui.Watch(func() cardRepaintKey {
									return cardRepaintKey{
										dark:   darkMemo.Get(),
										colors: ss.ModeColors.Get(),
										skin:   skinMemo.Get(),
									}
								}, func(_, _ cardRepaintKey) {
									if firstSync {
										firstSync = false
										return
									}
									canvas.Repaint()
								})

								// 选中态右上角圆润强调蓝勾选徽标（与流式等待动画卡同源家族语言）。
								ui.Show(isSel, func() {
									ui.Box().Key("set-theme-check-"+string(source)).Style(
										s.Position(s.Absolute), s.Top(6), s.Right(6),
										s.Width(17), s.Height(17), s.Radius(999),
										s.Align(s.Center), s.Justify(s.Center),
										theme.StyleOf(r, func(cur theme.Palette) s.Attr {
											return s.Of(
												s.Background(cur.Accent),
												s.BorderWidth(1.5),
												s.BorderColor(s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)),
											)
										}),
									).Children(func() {
										ui.Icon(icons.CheckBold).Style(s.Width(9), s.Height(9), s.TextColor(s.RGB(255, 255, 255)))
									})
								})
							})

							ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
								ui.Icon(icon).Style(
									s.Width(13.5), s.Height(13.5), s.NoShrink(true),
									s.TextColor(func() s.Color {
										cur := r.Get()
										if isSel() {
											return cur.Accent
										}
										return cur.IconMuted
									}),
								)
								ui.Text(label).Style(
									s.FontSize(12.5), s.SingleLine(true),
									s.Dynamic(func() s.Attr {
										cur := r.Get()
										if isSel() {
											return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Ink))
										}
										return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.InkMuted))
									}),
								)
							})
						})
					},
				})
			}
		})
	})
}

func drawThemePreviewMini(painter *ui.Painter, rect ui.Rect, source mygo.ThemeSource, lightPal, darkPal, _ theme.Palette, accent s.Color) {
	drawThemePreviewMiniWithValues(painter, rect, source, lightPal, darkPal, accent, nil)
}

func drawThemePreviewMiniWithValues(painter *ui.Painter, rect ui.Rect, source mygo.ThemeSource, _, _ theme.Palette, accent s.Color, vals *shader.Values) {
	if painter == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	if vals == nil {
		vals = themePreviewCardShader.NewValues()
	}
	mode := float32(0)
	switch source {
	case mygo.ThemeLight:
		mode = 1
	case mygo.ThemeDark:
		mode = 2
	}
	if accent.A == 0 {
		accent = theme.AccentBlue
	}
	vals.Float(themePreviewModeUniform, mode).Color(themePreviewAccentUniform, accent)
	themePreviewCardShader.Draw(painter, rect, shader.Options{Values: vals})
}
