// settings_appearance_theme_cards.go 使用 theme.ThemedBox 渲染浅色/深色/跟随系统主题预览缩略图卡，确保取色与换肤时零重建。
package appearance

import (
	"math"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildThemeSourceCards(m locales.Messages, darkMemo *ui.Memo[bool], skinMemo *ui.Memo[skinBannerKey]) {
	r := theme.Reader()
	ss := a.settingsSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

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
		ui.Text(m.SettingsThemeTitle()).Style(s.FontSize(12), s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted), s.Padding(0, 2))
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			themeLabels := kit.ThemeOptionLabels(m)
			for i, src := range kit.ThemeSources {
				source := src
				label := themeLabels[i]
				hasSkinFn := func() bool {
					return skinMemo.Get().hasSkin
				}
				action.CardSurface(primitive.ClickableBoxSpec{
					Key:      "set-theme-card-" + string(source),
					Label:    func() string { return label },
					Tone:     primitive.ToneBare,
					Padding:  s.Padding(6, 6, 8, 6),
					Disabled: hasSkinFn,
					ExtraStyle: []s.Attr{
						s.Grow(1), s.MinWidth(0), s.BorderWidth(1),
						s.Dynamic(func() s.Attr {
							_ = ss.Theme.Get()
							_ = skinMemo.Get()
							cur := r.Get()
							sel, hasSkin := resolveSelection()
							selected := sel == source
							borderCol := cur.Line
							if selected {
								borderCol = cur.Ink
							}
							attrs := []s.Attr{s.Background(cur.Card), s.BorderColor(borderCol)}
							if hasSkin {
								attrs = append(attrs, s.Opacity(0.75))
							} else {
								attrs = append(attrs, theme.HoverAttr(cur.Animating))
								if !selected {
									attrs = append(attrs, s.Hover(s.BorderColor(cur.InkFaint)))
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
						ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
							boxPal := lightPal
							if source == mygo.ThemeDark {
								boxPal = darkPal
							}
							var canvas ui.Element
							theme.ThemedBox(boxPal, func() {
								localR := theme.Reader()
								canvas = ui.Box().Style(
									s.Width(s.Fill), s.Height(74), s.Overflow(s.Clip),
									theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RSM) }),
								)
								canvas.Draw(func(painter *ui.Painter, rect ui.Rect) {
									drawThemePreviewMini(painter, rect, source, lightPal, darkPal, localR.Peek(), previewAccent())
								})
								theme.RepaintOn(canvas, r)
							}).Style(s.Width(s.Fill))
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
							ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
						})
					},
				})
			}
		})
	})
}

func drawThemePreviewMini(painter *ui.Painter, rect ui.Rect, source mygo.ThemeSource, lightPal, darkPal, scopedPal theme.Palette, accent s.Color) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	type miniScheme struct {
		shell, card, bar, line s.Color
	}
	schemeOf := func(pal theme.Palette) miniScheme {
		return miniScheme{shell: pal.Shell, card: pal.Card, bar: pal.Sidebar, line: pal.Line}
	}
	light := schemeOf(lightPal)
	dark := schemeOf(darkPal)

	drawHalf := func(sc miniScheme, fillBox func(box ui.Rect, col s.Color, rad float32)) {
		w, h := rect.W, rect.H
		fillBox(rect, sc.shell, 0)
		fillBox(ui.Rect{X: rect.X, Y: rect.Y, W: w * 0.33, H: h}, sc.bar, 0)
		fillBox(ui.Rect{X: rect.X + w*0.38, Y: rect.Y + h*0.13, W: w * 0.54, H: h * 0.06}, sc.line, 2)
		fillBox(ui.Rect{X: rect.X + w*0.38, Y: rect.Y + h*0.28, W: w * 0.54, H: h * 0.60}, sc.card, 4)
		for _, bar := range [3]struct {
			y, bw float32
			c     s.Color
		}{{0.38, 0.28, sc.line}, {0.50, 0.38, sc.line}, {0.63, 0.24, accent.Alpha(0.88)}} {
			fillBox(ui.Rect{X: rect.X + w*0.43, Y: rect.Y + h*bar.y, W: w * bar.bw, H: h * 0.05}, bar.c, 2)
		}
	}

	switch source {
	case mygo.ThemeLight, mygo.ThemeDark:
		drawHalf(schemeOf(scopedPal), painter.Fill)
	default:
		// 纯矢量几何对角半平面裁剪绘制左上浅色半区，零 CPU ClipPath/Mask 蒙版光栅化。
		drawHalf(dark, painter.Fill)
		drawHalf(light, func(box ui.Rect, col s.Color, rad float32) {
			fillRectClippedTopLeft(painter, rect, box, col, rad)
		})
		painter.Line(rect.X+rect.W, rect.Y, rect.X, rect.Y+rect.H, 0.75, light.line.Alpha(0.55))
	}
}

// fillRectClippedTopLeft 将圆角矩形 box 与 bounds 主对角线（右上→左下）的左上浅色半平面求精确矢量交集并填充。
func fillRectClippedTopLeft(painter *ui.Painter, bounds, box ui.Rect, col s.Color, rad float32) {
	if box.W <= 0 || box.H <= 0 {
		return
	}
	eval := func(pt ui.Point) float32 {
		return (pt.X-bounds.X)*bounds.H + (pt.Y-bounds.Y)*bounds.W - bounds.W*bounds.H
	}
	if eval(ui.Point{X: box.X, Y: box.Y}) >= 0 {
		return
	}
	if eval(ui.Point{X: box.X + box.W, Y: box.Y + box.H}) <= 0 {
		painter.Fill(box, col, rad)
		return
	}
	clipped := clipPolyHalfPlane(roundedRectPoly(box, rad), eval)
	if len(clipped) < 3 {
		return
	}
	var path ui.Path
	path.MoveTo(clipped[0].X, clipped[0].Y)
	for _, pt := range clipped[1:] {
		path.LineTo(pt.X, pt.Y)
	}
	path.Close()
	painter.FillPath(&path, col)
}

func roundedRectPoly(box ui.Rect, rad float32) []ui.Point {
	x0, y0 := box.X, box.Y
	x1, y1 := box.X+box.W, box.Y+box.H
	r := min(rad, min(box.W*0.5, box.H*0.5))
	if r <= 0.1 {
		return []ui.Point{{X: x0, Y: y0}, {X: x1, Y: y0}, {X: x1, Y: y1}, {X: x0, Y: y1}}
	}
	const segs = 5
	corners := [4]struct {
		cx, cy, startAng float64
	}{
		{float64(x0 + r), float64(y0 + r), math.Pi},
		{float64(x1 - r), float64(y0 + r), 1.5 * math.Pi},
		{float64(x1 - r), float64(y1 - r), 0},
		{float64(x0 + r), float64(y1 - r), 0.5 * math.Pi},
	}
	pts := make([]ui.Point, 0, 4*(segs+1))
	rf := float64(r)
	for _, c := range corners {
		for i := 0; i <= segs; i++ {
			ang := c.startAng + (0.5*math.Pi)*float64(i)/float64(segs)
			pts = append(pts, ui.Point{
				X: float32(c.cx + rf*math.Cos(ang)),
				Y: float32(c.cy + rf*math.Sin(ang)),
			})
		}
	}
	return pts
}

func clipPolyHalfPlane(poly []ui.Point, eval func(ui.Point) float32) []ui.Point {
	n := len(poly)
	if n < 3 {
		return nil
	}
	out := make([]ui.Point, 0, n+2)
	appendUnique := func(pt ui.Point) {
		if len(out) == 0 || out[len(out)-1] != pt {
			out = append(out, pt)
		}
	}
	prev := poly[n-1]
	prevVal := eval(prev)
	prevIn := prevVal <= 0
	for _, cur := range poly {
		curVal := eval(cur)
		curIn := curVal <= 0
		if curIn != prevIn {
			if denom := curVal - prevVal; denom != 0 {
				t := -prevVal / denom
				appendUnique(ui.Point{
					X: prev.X + (cur.X-prev.X)*t,
					Y: prev.Y + (cur.Y-prev.Y)*t,
				})
			}
		}
		if curIn {
			appendUnique(cur)
		}
		prev, prevVal, prevIn = cur, curVal, curIn
	}
	if len(out) > 1 && out[0] == out[len(out)-1] {
		out = out[:len(out)-1]
	}
	return out
}
