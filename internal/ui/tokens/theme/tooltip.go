// tooltip.go 提供可控锚定方向（上/下/右/左）的统一 Tooltip 附加原语，避免边缘按钮遮挡系统红绿灯或相邻控件。
package theme

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TooltipPlacement 定义 Tooltip 相对锚点控件的优先弹出方向。
type TooltipPlacement uint8

const (
	// TooltipTop 默认优先显示在锚点上方（上方无空间时由 MyGo 自动翻到下方）。
	TooltipTop TooltipPlacement = iota
	// TooltipBottom 优先显示在锚点正下方（适用于顶栏导航、分栏开关与顶边按钮）。
	TooltipBottom
	// TooltipRight 优先显示在锚点正右侧（适用于左侧竖向活动栏按钮）。
	TooltipRight
	// TooltipLeft 优先显示在锚点正左侧（适用于右侧边缘按钮）。
	TooltipLeft
)

func tooltipCardAttr(r ui.Reader[Palette]) s.Attr {
	return s.Of(
		s.MaxWidth(320),
		s.Padding(5, 8),
		s.Radius(6),
		s.BorderWidth(1),
		s.FontSize(12),
		StyleOf(r, func(cur Palette) s.Attr {
			lightBg := cur.Ink.MixOklab(cur.Shell, 0.08)
			bg := lightBg.MixOklab(cur.Float, cur.DarkMix)
			fg := cur.Shell.MixOklab(cur.Ink, cur.DarkMix)
			border := s.Transparent.MixOklab(cur.LineFloat, cur.DarkMix)
			shadowAlpha := Lerp(0.18, 0.36, cur.DarkMix)
			return s.Of(
				s.Background(bg),
				s.TextColor(fg),
				s.BorderColor(border),
				s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, shadowAlpha)}),
			)
		}),
	)
}

// AttachTooltip 为锚点控件附加统一视觉样式与指定优先方向的 Tooltip，并同步写入无障碍描述。
func AttachTooltip[V ui.StringValue](anchor ui.Element, text V, placement TooltipPlacement) ui.Element {
	return AttachTooltipWithHover(anchor, text, placement, nil)
}

// AttachTooltipWithHover 为锚点控件附加指定方向 Tooltip，并与调用方自有的 onHover 回调安全串联（避免覆写单槽 OnHover）。
func AttachTooltipWithHover[V ui.StringValue](anchor ui.Element, text V, placement TooltipPlacement, onHover func(bool)) ui.Element {
	readText := func() string {
		switch v := any(text).(type) {
		case string:
			return v
		case func() string:
			return v()
		case ui.Reader[string]:
			return v.Get()
		default:
			return ""
		}
	}
	if sVal, ok := any(text).(string); ok && sVal == "" {
		if onHover != nil {
			anchor.OnHover(onHover)
		}
		return anchor
	}
	if placement == TooltipTop {
		if onHover != nil {
			anchor.OnHover(onHover)
		}
		return anchor.Tooltip(text)
	}
	anchor.Description(text)
	place := ui.Placement{Side: ui.SideBottom, Align: s.Center, Offset: 6, EdgeMargin: 6}
	switch placement {
	case TooltipRight:
		place = ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8, EdgeMargin: 6}
	case TooltipLeft:
		place = ui.Placement{Side: ui.SideLeft, Align: s.Center, Offset: 8, EdgeMargin: 6}
	}
	open := ui.NewSignal(false)
	c := ui.Current()
	var cancel func()
	var dismissed bool
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stopTimer)
	anchor.OnHover(func(in bool) {
		if onHover != nil {
			onHover(in)
		}
		stopTimer()
		if !in {
			dismissed = false
			open.Set(false)
			return
		}
		if dismissed {
			return
		}
		delay := c.Theme().TooltipDelay
		if delay <= 0 {
			delay = 600 * time.Millisecond
		}
		cancel = c.After(delay, func() {
			if !dismissed && ui.Untrack(readText) != "" {
				open.Set(true)
			}
		})
	}).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			dismissed = true
			stopTimer()
			open.Set(false)
		}
	})
	r := Reader()
	ui.Show(func() bool { return open.Get() && readText() != "" }, func() {
		ui.AttachTo(anchor, place, func(tip ui.Element) {
			tip.Role(ui.RoleTooltip).IgnoreInput(true).Style(tooltipCardAttr(r)).Children(func() {
				ui.Text(text)
			})
		})
	})
	return anchor
}
