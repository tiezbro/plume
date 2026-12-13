// env_row.go 提供环境卡片标准行原语 EnvironmentRow 及与分体行共享的 1.0 样式包与图标绘制辅助。
// 本文件零 *app 与业务包依赖，使用包级 s.Of 样式包与零绑定 s.Hover/s.GroupHover 优化高频列表行。
package table

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	envRowIconBoxSize   float32 = 16
	envRowIconSVGSize   float32 = 15
	envRowDotSize       float32 = 7
	envRowDotRingWidth  float32 = 2
	envRowProgressH     float32 = 2
	envRowDisabledAlpha float32 = 0.45
	envRowBusyAlpha     float32 = 0.60
)

var (
	envRowBaseStyle       = s.Of(s.Width(s.Fill), s.MinHeight(theme.HeightForm), s.Overflow(s.Clip))
	envSplitRowBaseStyle  = s.Of(envRowBaseStyle, s.Align(s.Center))
	envInnerRowStyle      = s.Of(s.Width(s.Fill), s.MinHeight(theme.HeightForm), s.Align(s.Center))
	envMainBaseStyle      = s.Of(s.Grow(1), s.MinWidth(0), s.MinHeight(theme.HeightForm))
	envSelectMainRowStyle = s.Of(envMainBaseStyle, s.Padding(0, theme.Space10), s.Gap(theme.Space10), s.Align(s.Center))
	envSplitMainBaseStyle = s.Of(envMainBaseStyle, s.Padding(0, theme.Space10))
	envSplitMainInStyle   = s.Of(envInnerRowStyle, s.Gap(theme.Space10))
	envSplitMenuBaseStyle = s.Of(s.Width(theme.HeightForm), s.Height(theme.HeightForm), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
	envIconBoxBaseStyle   = s.Of(s.Width(envRowIconBoxSize), s.Height(envRowIconBoxSize), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
	envIconBoxStackStyle  = s.Of(envIconBoxBaseStyle, s.Margin(theme.Space2, 0, 0, 0))
	envIconSVGStyle       = s.Of(s.Width(envRowIconSVGSize), s.Height(envRowIconSVGSize))
	envIconBitmapStyle    = s.Of(s.Width(envRowIconBoxSize), s.Height(envRowIconBoxSize))
	envStackedColStyle    = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2))
	envTitleBaseStyle     = s.Of(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.Ellipsis("…"))
	envTitleGrowStyle     = s.Of(envTitleBaseStyle, s.Grow(1), s.MinWidth(0))
	envTitleFillStyle     = s.Of(envTitleBaseStyle, s.Width(s.Fill))
	envDetailBaseStyle    = s.Of(s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill))
	envFactWrapStyle      = s.Of(s.NoShrink(true), s.Padding(0, theme.Space10, 0, 0))
	envFactBaseStyle      = s.Of(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.SingleLine(true))
	envSplitSepBaseStyle  = s.Of(s.Width(1), s.Height(16), s.NoShrink(true))
	envActionBaseStyle    = s.Of(s.Position(s.Absolute), s.Right(theme.Space8), s.Height(theme.HeightXS), s.Padding(0, theme.Space8), s.Align(s.Center), s.Justify(s.Center))
	envActionTextStyle    = s.Of(s.FontSize(theme.FontCaption), s.SingleLine(true))
	envDisabledStyle      = s.Opacity(envRowDisabledAlpha)
	envBusyStyle          = s.Opacity(envRowBusyAlpha)
)

// EnvironmentRowSpec 描述环境卡片内标准行的图标、文本、运行绿点、底部进度条与悬停动作按钮。
type EnvironmentRowSpec struct {
	Key            string
	Icon           *ui.SVG
	IconBitmap     *ui.Bitmap
	Title          string
	Detail         string
	Fact           string
	Running        bool
	RingColor      s.Color  // 运行绿点外圈描边底色；零值时回退 p.Float
	Progress       *float32 // 0..1 行底 2px 进度细线；nil 时不绘制
	Urgent         bool     // 强调色高亮图标、fact 与进度线
	Tip            string
	OnClick        func()
	ActionLabel    string
	ActionDisabled bool
	OnAction       func()
	Open           func() bool // 可选右侧下拉菜单展开态读取器
	MenuLabel      string
	Anchor         *ui.Element // 可选锚点引用（与 OnMenuClick 配套供下拉浮层锚定）
	OnMenuClick    func()
}

// EnvironmentRow 渲染环境卡片标准行（32px 最小行高、16×16 图标列、可选运行绿点/双行说明/底部进度条、悬停动作按钮与右侧下拉菜单）。
func EnvironmentRow(spec EnvironmentRowSpec) ui.Element {
	r := theme.Reader()
	stacked := spec.Detail != ""
	hasAction := spec.ActionLabel != "" && spec.OnAction != nil
	hasMenu := spec.OnMenuClick != nil
	hasProgress := spec.Progress != nil
	interactive := spec.OnClick != nil || hasAction || hasMenu

	rowAttrs := make([]s.Attr, 0, 5)
	rowAttrs = append(rowAttrs,
		envRowBaseStyle,
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if !interactive {
				return s.Radius(cur.RBtn)
			}
			attrs := []s.Attr{
				s.Radius(cur.RBtn),
				s.Hover(s.Background(cur.CardHover)),
				s.FocusWithin(s.Background(cur.CardHover)),
				theme.HoverAttr(cur.Animating),
			}
			if spec.Open != nil {
				attrs = append(attrs, s.When(spec.Open, s.Background(cur.CardHover)))
			}
			return s.Of(attrs...)
		}),
	)
	row := applyKey(ui.Box(), spec.Key).Style(rowAttrs...)
	if spec.Anchor != nil {
		row.Ref(spec.Anchor)
	}
	if interactive {
		row.Group()
	}

	var rowActive *ui.Memo[bool]
	var rowHoveredSig *ui.Signal[bool]
	if hasAction {
		rowHoveredSig = ui.NewSignal(false)
		rowActive = ui.NewMemo(func() bool { return rowHoveredSig.Get() || row.FocusWithin() })
	}

	titleAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return envInteractiveTextAttr(cur.Ink.Alpha(0.85), cur.Ink, interactive, true)
	})
	iconAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		iconBase, iconHover := cur.InkFaint, cur.InkMuted
		if spec.Urgent {
			iconBase, iconHover = cur.Accent, cur.Accent
		}
		return envInteractiveTextAttr(iconBase, iconHover, interactive && !spec.Urgent, true)
	})

	var iconHot bool
	var iconBox ui.Element

	if hasAction || (spec.Running && interactive) {
		row.OnHover(func(in bool) {
			if rowHoveredSig != nil {
				rowHoveredSig.Set(in)
			}
			if spec.Running && interactive && iconHot != in {
				iconHot = in
				if iconBox.Valid() {
					iconBox.Repaint()
				}
			}
		})
	}
	if spec.Running && interactive {
		ui.Effect(func() {
			_ = row.FocusWithin()
			if iconBox.Valid() {
				iconBox.Repaint()
			}
		})
	}

	padTop, padBottom := theme.Space6, theme.Space6
	if stacked {
		padTop, padBottom = 7, 7
	}
	if hasProgress {
		padBottom = theme.Space12
	}

	row.Children(func() {
		ui.Row().Style(envInnerRowStyle).Children(func() {
			renderMainContent := func() {
				align := s.Center
				if stacked {
					align = s.Start
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(padTop, theme.Space10, padBottom, theme.Space10), s.Gap(theme.Space10), s.Align(align)).Children(func() {
					iconBox = renderEnvIcon(r, spec.Icon, spec.IconBitmap, iconAttr, spec.Running, spec.RingColor, stacked, func() bool {
						return iconHot || (interactive && ui.Untrack(row.FocusWithin))
					})
					if stacked {
						ui.Column().Style(envStackedColStyle).Children(func() {
							ui.Text(spec.Title).Style(envTitleFillStyle, titleAttr)
							ui.Text(spec.Detail).Style(envDetailBaseStyle, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
						})
					} else {
						ui.Text(spec.Title).Style(envTitleGrowStyle, titleAttr)
					}
				})
			}
			if spec.OnClick != nil {
				var tipFn func() string
				if spec.Tip != "" {
					tip := spec.Tip
					tipFn = func() string { return tip }
				}
				title := spec.Title
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     "main",
					Label:   func() string { return title },
					Tooltip: tipFn,
					Tone:    primitive.ToneBare,
					Radius:  primitive.RadiusBtn,
					ExtraStyle: []s.Attr{
						envMainBaseStyle,
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
						}),
					},
					OnClick: spec.OnClick,
					Children: func(primitive.InteractiveState) {
						renderMainContent()
					},
				})
			} else {
				mainEl := ui.Box().Key("main").Style(envMainBaseStyle)
				if spec.Tip != "" {
					mainEl.Tooltip(spec.Tip)
				}
				mainEl.Children(renderMainContent)
			}
			if spec.Fact != "" {
				renderFact := func() {
					ui.Box().Style(envFactWrapStyle).Children(func() {
						ui.Text(spec.Fact).Style(envFactBaseStyle, s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return envSelectColor(spec.Urgent, cur.Accent, cur.InkFaint)
						})))
					})
				}
				if hasAction {
					ui.Show(func() bool { return !rowActive.Get() }, renderFact)
				} else {
					renderFact()
				}
			}
			if hasMenu {
				renderEnvRowMenuTrigger(r, spec.MenuLabel, spec.Open, spec.OnMenuClick)
			}
		})
		if hasAction {
			ui.Show(rowActive, func() {
				renderEnvRowAction(r, spec.ActionLabel, spec.ActionDisabled, stacked, hasMenu, spec.OnAction)
			})
		}
	})

	if hasProgress {
		attachEnvRowProgress(row, r, *spec.Progress, spec.Urgent)
	}
	return row
}

func renderEnvIconTitle(svg *ui.SVG, bmp *ui.Bitmap, title string, iconAttr, titleAttr s.Attr) {
	renderEnvIcon(theme.Reader(), svg, bmp, iconAttr, false, s.Transparent, false, nil)
	ui.Text(title).Style(envTitleGrowStyle, titleAttr)
}

func renderEnvIcon(r ui.Reader[theme.Palette], svg *ui.SVG, bmp *ui.Bitmap, iconAttr s.Attr, running bool, customRing s.Color, stacked bool, isHot func() bool) ui.Element {
	boxStyle := envIconBoxBaseStyle
	if stacked {
		boxStyle = envIconBoxStackStyle
	}
	box := ui.Box().Style(boxStyle)
	box.Children(func() {
		if bmp != nil {
			ui.Image(bmp).Fit(ui.Contain).Style(envIconBitmapStyle)
		} else if svg != nil {
			ui.Icon(svg).Style(envIconSVGStyle, iconAttr)
		}
	})
	if running {
		box.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
			cur := r.Peek()
			ringCol := customRing
			if !ringCol.IsSet() {
				ringCol = cur.Float
			}
			curRing := ringCol
			if isHot != nil && isHot() {
				curRing = ringCol.Mix(cur.Ink, theme.Lerp(0.05, 0.075, cur.DarkMix))
			}
			dotR := ui.Rect{X: rect.X + rect.W - (envRowDotSize - 2), Y: rect.Y + rect.H - (envRowDotSize - 1), W: envRowDotSize, H: envRowDotSize}
			ringR := ui.Rect{X: dotR.X - envRowDotRingWidth, Y: dotR.Y - envRowDotRingWidth, W: dotR.W + envRowDotRingWidth*2, H: dotR.H + envRowDotRingWidth*2}
			painter.Fill(ringR, curRing, ringR.W/2)
			painter.Fill(dotR, cur.Ok, dotR.W/2)
		})
		theme.RepaintOn(box, r)
	}
	return box
}

func renderEnvRowMenuTrigger(r ui.Reader[theme.Palette], label string, open func() bool, onClick func()) {
	ui.Box().Style(
		envSplitSepBaseStyle,
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			sep := cur.LineSoft
			attrs := []s.Attr{s.Background(s.Transparent), s.GroupHover(s.Background(sep)), s.GroupFocusWithin(s.Background(sep)), theme.HoverAttr(cur.Animating)}
			if open != nil {
				attrs = append(attrs, s.When(open, s.Background(sep)))
			}
			return s.Of(attrs...)
		}),
	)
	menuLabel := label
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:         "menu",
		Label:       func() string { return menuLabel },
		Tone:        primitive.ToneBare,
		Radius:      primitive.RadiusBtn,
		Expanded:    open,
		HasExpanded: true,
		ExtraStyle: []s.Attr{
			envSplitMenuBaseStyle,
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
			}),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Icon(icons.ChevronDown).Style(
				s.Width(13), s.Height(13),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					attrs := []s.Attr{s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Ink)), s.GroupFocusWithin(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating)}
					if open != nil {
						attrs = append(attrs, s.When(open, s.TextColor(cur.Ink)))
					}
					return s.Of(attrs...)
				}),
			)
		},
	})
}

func renderEnvRowAction(r ui.Reader[theme.Palette], label string, disabled, stacked, hasMenu bool, onAction func()) {
	top := float32(5)
	if stacked {
		top = theme.Space6
	}
	rightOffset := theme.Space8
	if hasMenu {
		// 存在右侧 32px 下拉按钮时向左让位，避免悬停动作按钮盖住下拉箭头。
		rightOffset = theme.HeightForm + theme.Space6
	}
	extra := make([]s.Attr, 0, 5)
	extra = append(extra,
		envActionBaseStyle,
		s.Right(rightOffset),
		s.Top(top),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			base := []s.Attr{s.Background(cur.Elevated), s.TextColor(cur.Ink), theme.HoverAttr(cur.Animating)}
			if !disabled {
				base = append(base,
					s.Hover(s.TextColor(cur.Danger)),
					s.Pressed(s.Background(cur.Danger.Alpha(0.15)), s.TextColor(cur.Danger)),
				)
			}
			return s.Of(base...)
		}),
	)
	if disabled {
		extra = append(extra, envDisabledStyle)
	}
	var clickFn func()
	if !disabled {
		clickFn = onAction
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "action",
		Label:      func() string { return label },
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusXS,
		Disabled:   func() bool { return disabled },
		ExtraStyle: extra,
		OnClick:    clickFn,
		Children: func(primitive.InteractiveState) {
			ui.Text(label).Style(envActionTextStyle)
		},
	})
}

func attachEnvRowProgress(row ui.Element, r ui.Reader[theme.Palette], progress float32, urgent bool) {
	frac := min(float32(1), max(float32(0), progress))
	row.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		w := rect.W - 36 - 10
		if w <= 0 {
			return
		}
		cur := r.Peek()
		fillCol := envSelectColor(urgent, cur.Accent, cur.Ink.Alpha(0.26))
		trackR := ui.Rect{X: rect.X + 36, Y: rect.Y + rect.H - 5 - envRowProgressH, W: w, H: envRowProgressH}
		painter.Fill(trackR, cur.LineSoft, envRowProgressH/2)
		if frac > 0 {
			painter.Fill(ui.Rect{X: trackR.X, Y: trackR.Y, W: trackR.W * frac, H: envRowProgressH}, fillCol, envRowProgressH/2)
		}
	})
	theme.RepaintOn(row, r)
}

func envInteractiveTextAttr(base, hot s.Color, interactive, includeFocus bool) s.Attr {
	if !interactive {
		return s.TextColor(base)
	}
	if includeFocus {
		return s.Of(s.TextColor(base), s.GroupHover(s.TextColor(hot)), s.GroupFocusWithin(s.TextColor(hot)))
	}
	return s.Of(s.TextColor(base), s.GroupHover(s.TextColor(hot)))
}

func envSelectColor(cond bool, whenTrue, whenFalse s.Color) s.Color {
	if cond {
		return whenTrue
	}
	return whenFalse
}
