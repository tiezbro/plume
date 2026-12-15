// button_group.go 复刻 Arc UI（uiarc.dev/components/button-group）浅色胶囊连体按钮组原语，
// 提供共享底层滑行高亮（200ms 临界阻尼弹簧）、紧邻高亮自动隐去的发丝分隔线、原地微弹按压反馈、
// 可选末端旋转箭头菜单段与键盘导航（稳态严格 0fps 停钟）。
package action

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// ButtonGroupVariant 指定 ButtonGroup 的视觉表面风格。
type ButtonGroupVariant uint8

const (
	// ButtonGroupOutline 浅色白底/深色卡底细描边胶囊表面（对齐 uiarc.dev/components/button-group 浅色连体胶囊）。
	ButtonGroupOutline ButtonGroupVariant = iota
	// ButtonGroupSolid 反色实底主动作按钮组。
	ButtonGroupSolid
)

// ButtonGroupSegment 描述连体按钮组中的单个普通动作分段。
type ButtonGroupSegment struct {
	ID       string
	Key      string
	Label    func() string  // 响应式文案；文案变化时自动在原地触发旧字上飘消隐 + 新字下升显影微动效
	Icon     func() *ui.SVG // 可选动态图标（空则不画）
	IconSize float32        // <=0 默认 14
	MinWidth float32        // >0 时锁定分段最小宽度，防止文案切换引发外框宽度抖动
	Disabled func() bool
	OnClick  func()
}

// ButtonGroupMenuTrigger 描述可选拼接在按钮组末端的下拉菜单箭头触发段。
type ButtonGroupMenuTrigger struct {
	Key      string
	Label    func() string
	Open     func() bool // 菜单展开态（驱动箭头 180° 旋转与底层高亮锁定）
	Anchor   *ui.Element // 捕获菜单锚点元素引用，供外部挂载 overlay.Popover
	Disabled func() bool
	OnToggle func()
}

// ButtonGroupSpec 配置 Arc UI 风格连体按钮组。
type ButtonGroupSpec struct {
	Key      string
	Variant  ButtonGroupVariant
	Pill     bool    // 为 true 时采用 height/2 全圆角胶囊（对齐 Arc UI 浅色连体胶囊）；false 时采用 cur.RBtn
	Height   float32 // <=0 默认 theme.HeightLG (34px)
	PadX     float32 // <=0 默认 14px
	FontSize float32 // <=0 默认 theme.FontTitle (13px)
	Segments []ButtonGroupSegment
	Menu     *ButtonGroupMenuTrigger
	// Anchor 可选捕获整组外框元素引用，供下拉菜单对齐按钮组外边缘。
	Anchor *ui.Element
}

// ButtonGroup 渲染 Arc UI 风格一体式连体按钮组。
func ButtonGroup(spec ButtonGroupSpec) ui.Element {
	totalSegs := len(spec.Segments)
	if spec.Menu != nil {
		totalSegs++
	}
	if totalSegs == 0 {
		return ui.Element{}
	}
	r := theme.Reader()
	isReducedFn := theme.ReducedOf(r)

	height := spec.Height
	if height <= 0 {
		height = theme.HeightLG
	}
	padX := spec.PadX
	if padX <= 0 {
		padX = 14
	}
	fontSize := spec.FontSize
	if fontSize <= 0 {
		fontSize = theme.FontTitle
	}
	outerRadiusFn := func(cur theme.Palette) float32 {
		if spec.Pill {
			return height * 0.5
		}
		return cur.RBtn
	}

	hoveredIdxSig := ui.NewSignal(-1)
	pressedIdxSig := ui.NewSignal(-1)
	focusedIdxSig := ui.NewSignal(-1)
	keyboardMove := false
	menuIdx := -1
	if spec.Menu != nil {
		menuIdx = len(spec.Segments)
	}
	isMenuOpen := func() bool { return spec.Menu != nil && spec.Menu.Open != nil && spec.Menu.Open() }
	resolveActiveIdx := func() int {
		if h := hoveredIdxSig.Get(); h >= 0 {
			return h
		}
		if p := pressedIdxSig.Get(); p >= 0 {
			return p
		}
		if isMenuOpen() && menuIdx >= 0 {
			return menuIdx
		}
		if f := focusedIdxSig.Get(); f >= 0 {
			return f
		}
		return -1
	}

	group := ui.Row().Key(spec.Key).Style(
		s.Height(height), s.Align(s.Stretch), s.NoShrink(true),
		s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			rad := outerRadiusFn(cur)
			if spec.Variant == ButtonGroupSolid {
				return s.Of(s.Radius(rad), s.Background(cur.Ink), s.BorderColor(cur.Ink), s.TextColor(cur.Shell))
			}
			bg := cur.Float.MixOklab(cur.Card, cur.DarkMix)
			border := cur.Line.MixOklab(cur.Ink.Alpha(0.15), cur.DarkMix)
			shadowCol := s.RGBA(0, 0, 0, theme.Lerp(0.04, 0.22, cur.DarkMix))
			return s.Of(
				s.Radius(rad), s.Background(bg), s.BorderColor(border), s.TextColor(cur.Ink),
				s.Shadow(s.BoxShadow{Y: 1, Blur: theme.Lerp(2.5, 4, cur.DarkMix), Color: shadowCol}),
			)
		}),
	)
	if spec.Anchor != nil {
		group.Ref(spec.Anchor)
	}

	segEls := make([]ui.Element, totalSegs)
	innerH := max(float32(20), height-2)
	group.Children(func() {
		for i, seg := range spec.Segments {
			segEls[i] = buildButtonGroupSegment(
				spec, r, isReducedFn, seg, i, innerH, padX, fontSize,
				hoveredIdxSig, pressedIdxSig, focusedIdxSig, &keyboardMove,
			)
		}
		if spec.Menu != nil {
			segEls[menuIdx] = buildButtonGroupMenuTrigger(
				spec, r, *spec.Menu, menuIdx, innerH,
				hoveredIdxSig, pressedIdxSig, focusedIdxSig, isMenuOpen, &keyboardMove,
			)
		}
	})
	attachButtonGroupKeyboard(group, segEls, focusedIdxSig, &keyboardMove)

	groupSize := group.Size()
	ui.Effect(func() {
		_ = resolveActiveIdx()
		_ = pressedIdxSig.Get()
		_ = groupSize.Get()
		group.Repaint()
	})

	motionSt := newButtonGroupMotionState(totalSegs)
	group.Draw(func(painter *ui.Painter, gr ui.Rect) {
		if gr.W <= 0 || gr.H <= 0 {
			return
		}
		curPal := r.Peek()
		reduced := ui.Untrack(isReducedFn)
		activeIdx := ui.Untrack(resolveActiveIdx)
		pressedNow := ui.Untrack(pressedIdxSig.Get) >= 0 && ui.Untrack(pressedIdxSig.Get) == activeIdx
		origin := group.LayoutBounds()
		if origin.W <= 0 {
			return
		}

		now := painter.Now()
		var tL, tR float32
		if activeIdx >= 0 && activeIdx < len(segEls) && segEls[activeIdx].Valid() {
			if tb := segEls[activeIdx].LayoutBounds(); tb.W > 0 {
				tL, tR = tb.X-origin.X, tb.X-origin.X+tb.W
			} else {
				activeIdx = -1
			}
		}
		motionSt.syncTarget(now, activeIdx, tL, tR, pressedNow, keyboardMove, reduced)
		l, rr, rectMoving := motionSt.sampleRect(now)
		alpha := motionSt.alpha.sample(now)
		if !motionSt.alpha.moving && motionSt.alpha.target == 0 {
			motionSt.hasTarget, motionSt.sliding = false, false
		}
		pressT := motionSt.press.sample(now)
		divMoving := motionSt.stepDividers(now, reduced)

		divCol := curPal.Line.MixOklab(curPal.Ink.Alpha(0.14), curPal.DarkMix)
		if spec.Variant == ButtonGroupSolid {
			divCol = curPal.Shell.Alpha(0.22)
		}
		divH := max(float32(8), gr.H-2*btnGroupDividerInsetY)
		for i := 0; i < totalSegs-1; i++ {
			da := motionSt.divAlphas[i]
			if da <= 0.01 || !segEls[i+1].Valid() {
				continue
			}
			sb := segEls[i+1].LayoutBounds()
			if sb.W <= 0 {
				continue
			}
			dx := float32(math.Round(float64(gr.X + (sb.X - origin.X) - 0.5)))
			// 因为 divCol 已携带目标基线不透明度，MyGo Color.Alpha 会累乘已有 alpha，这里只能直接传 da 避免平方衰减隐形。
			painter.Fill(ui.Rect{X: dx, Y: gr.Y + (gr.H-divH)*0.5, W: 1, H: divH}, divCol.Alpha(da), 0)
		}

		if alpha > 0.005 && rr-l > 2*btnGroupHighlightInset+2 {
			inset := btnGroupHighlightInset
			hx, hw := gr.X+l+inset, (rr-l)-2*inset
			hy, hh := gr.Y+inset, max(float32(6), gr.H-2*inset)
			innerR := max(float32(4), outerRadiusFn(curPal)-inset-1)
			baseHi := curPal.Ink.Alpha(theme.Lerp(0.065, 0.11, curPal.DarkMix))
			pressHi := curPal.Ink.Alpha(theme.Lerp(0.115, 0.18, curPal.DarkMix))
			if spec.Variant == ButtonGroupSolid {
				baseHi, pressHi = curPal.Shell.Alpha(0.14), curPal.Shell.Alpha(0.24)
			}
			fillCol := baseHi.MixOklab(pressHi, pressT)
			// 同上：fillCol 已包含基线 alpha（6.5% / 11%），直接按动画进度 alpha 缩放避免平方衰减成 ~0.4%。
			painter.Fill(ui.Rect{X: hx, Y: hy, W: hw, H: hh}, fillCol.Alpha(alpha), innerR)
		}

		if rectMoving || motionSt.alpha.moving || motionSt.press.moving || divMoving {
			painter.RepaintNext()
		}
	})
	theme.RepaintOn(group, r)
	return group
}

func bindSegmentTrackers(
	el ui.Element, idx int,
	pressedIdxSig, focusedIdxSig *ui.Signal[int],
	keyboardMove *bool,
) {
	el.OnPress(func(down bool) {
		*keyboardMove = false
		if down {
			pressedIdxSig.Set(idx)
		} else if pressedIdxSig.Peek() == idx {
			pressedIdxSig.Set(-1)
		}
	})
	el.OnFocus(func(f bool) {
		if f {
			focusedIdxSig.Set(idx)
		} else if focusedIdxSig.Peek() == idx {
			focusedIdxSig.Set(-1)
		}
	})
}

func buildButtonGroupSegment(
	spec ButtonGroupSpec,
	r ui.Reader[theme.Palette],
	isReducedFn func() bool,
	seg ButtonGroupSegment,
	idx int,
	innerH, padX, fontSize float32,
	hoveredIdxSig, pressedIdxSig, focusedIdxSig *ui.Signal[int],
	keyboardMove *bool,
) ui.Element {
	segKey := seg.Key
	if segKey == "" {
		segKey = fmt.Sprintf("%s-seg-%d-%s", spec.Key, idx, seg.ID)
	}
	labelFn := seg.Label
	if labelFn == nil {
		labelFn = func() string { return "" }
	}
	iconSize := seg.IconSize
	if iconSize <= 0 {
		iconSize = 14
	}
	fgColor := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		if spec.Variant == ButtonGroupSolid {
			return cur.Shell
		}
		return cur.Ink
	})

	extra := []s.Attr{s.MinWidth(max(innerH, seg.MinWidth))}
	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        segKey,
		Label:      labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusNone,
		Height:     innerH,
		Padding:    s.Padding(0, padX),
		Justify:    s.Center,
		Align:      s.Center,
		ShrinkZero: true,
		Disabled:   seg.Disabled,
		ExtraStyle: extra,
		OnHover: func(h bool) {
			*keyboardMove = false
			if h {
				hoveredIdxSig.Set(idx)
			} else if hoveredIdxSig.Peek() == idx {
				hoveredIdxSig.Set(-1)
			}
		},
		OnClick: seg.OnClick,
		Children: func(_ primitive.InteractiveState) {
			isPressed := func() bool { return pressedIdxSig.Get() == idx }
			ui.Row().Style(
				s.Align(s.Center), s.Justify(s.Center), s.Gap(theme.Space6),
				s.When(func() bool { return isPressed() && !isReducedFn() }, s.Scale(0.97)),
				theme.LivePressMotion(),
			).Children(func() {
				if seg.Icon != nil {
					ui.DynamicOn(func() *ui.SVG { return seg.Icon() }, func(ic *ui.SVG) {
						if ic == nil {
							return
						}
						ui.Icon(ic).Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(fgColor), s.NoShrink(true))
					})
				}
				buildCrossfadeSegmentLabel(segKey+"-lbl", labelFn, fontSize, fgColor, isReducedFn)
			})
		},
	})
	bindSegmentTrackers(el, idx, pressedIdxSig, focusedIdxSig, keyboardMove)
	return el
}

func buildButtonGroupMenuTrigger(
	spec ButtonGroupSpec,
	r ui.Reader[theme.Palette],
	menu ButtonGroupMenuTrigger,
	idx int,
	innerH float32,
	hoveredIdxSig, pressedIdxSig, focusedIdxSig *ui.Signal[int],
	isMenuOpen func() bool,
	keyboardMove *bool,
) ui.Element {
	key := menu.Key
	if key == "" {
		key = spec.Key + "-menu"
	}
	labelFn := menu.Label
	if labelFn == nil {
		labelFn = func() string { return "More actions" }
	}
	triggerW := max(float32(28), innerH-2)
	chevCol := func() s.Color {
		cur := r.Get()
		open := isMenuOpen() || hoveredIdxSig.Get() == idx
		if spec.Variant == ButtonGroupSolid {
			if open {
				return cur.Shell
			}
			return cur.Shell.Alpha(0.75)
		}
		if open {
			return cur.Ink
		}
		return cur.InkMuted
	}

	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Ref:        menu.Anchor,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusNone,
		Width:      triggerW,
		Height:     innerH,
		Justify:    s.Center,
		Align:      s.Center,
		ShrinkZero: true,
		Disabled:   menu.Disabled,
		OnHover: func(h bool) {
			*keyboardMove = false
			if h {
				hoveredIdxSig.Set(idx)
			} else if hoveredIdxSig.Peek() == idx {
				hoveredIdxSig.Set(-1)
			}
		},
		OnClick: menu.OnToggle,
		Children: func(_ primitive.InteractiveState) {
			DropdownChevron(key+"-chev", isMenuOpen, 13, chevCol)
		},
	})
	bindSegmentTrackers(el, idx, pressedIdxSig, focusedIdxSig, keyboardMove)
	return el
}

func attachButtonGroupKeyboard(
	group ui.Element, segEls []ui.Element, focusedIdxSig *ui.Signal[int], keyboardMove *bool,
) {
	group.OnKey(func(e ui.KeyEvent) bool {
		if e.Mods != 0 || len(segEls) == 0 {
			return false
		}
		cur := focusedIdxSig.Peek()
		var next int
		switch e.Key {
		case ui.KeyRight:
			if cur < 0 || cur >= len(segEls)-1 {
				next = 0
			} else {
				next = cur + 1
			}
		case ui.KeyLeft:
			if cur <= 0 {
				next = len(segEls) - 1
			} else {
				next = cur - 1
			}
		case ui.KeyHome:
			next = 0
		case ui.KeyEnd:
			next = len(segEls) - 1
		default:
			return false
		}
		if segEls[next].Valid() {
			*keyboardMove = true
			segEls[next].Focus()
			return true
		}
		return false
	})
}
