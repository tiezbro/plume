// toolbar_buttons.go 封装浮动标注工具条的深色玻璃图标按钮、取消/确认按钮样式及工具图标与文案映射。
package annotate

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	glassBtnIdleStyle = s.Of(
		s.Background(s.Transparent), s.TextColor(glassIconIdle), s.Opacity(1),
		s.Hover(s.Background(glassHoverBg), s.TextColor(glassIconHover)),
	)
	glassBtnActiveStyle = s.Of(
		s.Background(glassActiveBg), s.TextColor(glassActiveFg), s.Opacity(1),
	)
	glassBtnDisabledStyle = s.Of(
		s.Background(s.Transparent), s.TextColor(glassIconIdle), s.Opacity(0.30),
	)
	cancelBtnColorStyle = s.Of(
		s.TextColor(glassIconIdle), s.Hover(s.TextColor(glassIconHover)),
	)
	confirmBtnEnabledStyle = s.Of(
		s.Background(glassActiveBg), s.Opacity(1), s.Hover(s.Opacity(0.90)),
	)
	confirmBtnDisabledStyle = s.Of(
		s.Background(glassActiveBg), s.Opacity(0.35),
	)
)

func glassBtnCursorAttr(grabbingFn, disabledFn func() bool) s.Attr {
	controlCursor := theme.ControlCursor()
	return s.Cursor(func() s.CursorShape {
		if grabbingFn != nil && grabbingFn() {
			return s.CursorGrabbing
		}
		if disabledFn != nil && disabledFn() {
			return s.CursorDefault
		}
		return controlCursor()
	})
}

func buildBarDivider() {
	ui.Box().Style(s.Width(1), s.Height(20), s.Margin(0, 6), s.Background(glassDivider))
}

func buildGlassIconBtn(pal ui.Reader[theme.Palette], key string, ic *ui.SVG, iconSz float32, label string, activeFn, disabledFn, grabbingFn func() bool, onClick func()) {
	isDisabled := func() bool { return disabledFn != nil && disabledFn() }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        func() string { return label },
		Tooltip:      func() string { return label },
		Tone:         primitive.ToneBare,
		CustomRadius: 8,
		Width:        toolbarBtnSize,
		Height:       toolbarBtnSize,
		Justify:      s.Center,
		Disabled:     isDisabled,
		ExtraStyle: []s.Attr{
			theme.HoverOf(pal),
			glassBtnCursorAttr(grabbingFn, isDisabled),
			s.Dynamic(func() s.Attr {
				if isDisabled() {
					return glassBtnDisabledStyle
				}
				if activeFn != nil && activeFn() {
					return glassBtnActiveStyle
				}
				return glassBtnIdleStyle
			}),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Icon(ic).Style(s.Width(iconSz), s.Height(iconSz))
		},
	}).KeepFocus()
}

func buildCancelBtn(pal ui.Reader[theme.Palette], key, label string, grabbingFn func() bool, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        func() string { return label },
		Tooltip:      func() string { return label },
		Tone:         primitive.ToneBare,
		CustomRadius: 8,
		Height:       toolbarBtnSize,
		Padding:      s.Padding(0, 10),
		Justify:      s.Center,
		ExtraStyle: []s.Attr{
			cancelBtnColorStyle,
			theme.HoverOf(pal),
			glassBtnCursorAttr(grabbingFn, nil),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Icon(icons.Close).Style(s.Width(17), s.Height(17))
		},
	}).KeepFocus()
}

func buildConfirmBtn(pal ui.Reader[theme.Palette], key string, ic *ui.SVG, label string, disabledFn, grabbingFn func() bool, onClick func()) {
	isDisabled := func() bool { return disabledFn != nil && disabledFn() }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        func() string { return label },
		Tooltip:      func() string { return label },
		Tone:         primitive.ToneBare,
		CustomRadius: 8,
		Width:        toolbarBtnSize,
		Height:       toolbarBtnSize,
		Justify:      s.Center,
		Disabled:     isDisabled,
		ExtraStyle: []s.Attr{
			theme.HoverOf(pal),
			glassBtnCursorAttr(grabbingFn, isDisabled),
			s.Dynamic(func() s.Attr {
				if isDisabled() {
					return confirmBtnDisabledStyle
				}
				return confirmBtnEnabledStyle
			}),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Icon(ic).Style(s.Width(17), s.Height(17), s.TextColor(glassActiveFg))
		},
	}).KeepFocus()
}

func toolIcon(k ToolKind) *ui.SVG {
	switch k {
	case ToolPen:
		return icons.Pencil
	case ToolArrow:
		return icons.ArrowUpRight
	case ToolLine:
		return icons.Minus
	case ToolRect:
		return icons.Square
	case ToolEllipse:
		return icons.Circle
	case ToolStep:
		return icons.ListOrdered
	case ToolText:
		return icons.Type
	case ToolMosaic:
		return icons.Grid2x2
	default:
		return icons.Pencil
	}
}

func (l ToolbarLabels) toolLabel(k ToolKind) string {
	switch k {
	case ToolPen:
		return nonEmpty(l.Pen, "Pen")
	case ToolArrow:
		return nonEmpty(l.Arrow, "Arrow")
	case ToolLine:
		return nonEmpty(l.Line, "Line")
	case ToolRect:
		return nonEmpty(l.Rect, "Rect")
	case ToolEllipse:
		return nonEmpty(l.Ellipse, "Ellipse")
	case ToolStep:
		return nonEmpty(l.Step, "Step")
	case ToolText:
		return nonEmpty(l.Text, "Text")
	case ToolMosaic:
		return nonEmpty(l.Mosaic, "Mosaic")
	default:
		return string(k)
	}
}

func nonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}
