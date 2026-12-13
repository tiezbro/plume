// panel_header_tabs.go 实现右侧面板顶栏标签条的横向滚轮物理映射、GPU 边缘渐隐遮罩与单个可关闭标签芯片。
package frame

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	panelTabFadeWidth       float32 = 20
	panelTabNativeWheelSpan         = 250 * time.Millisecond
)

// handlePanelTabScrollInput 对齐旧版 Sideways(plainWheel: true)：
// 普通鼠标垂直滚轮直接横滚标签条，忽略 Ctrl+滚轮（缩放），触摸板原生横划 250ms 内防抖不叠加垂直量，Shift+滚轮留给 MyGo 原生横滚。
func (a *view) handlePanelTabScrollInput(ev ui.ScrollEvent, reduced bool) bool {
	if ev.Mods&ui.Ctrl != 0 {
		return false
	}
	now := time.Now()
	if c := currentUIContext(); c != nil {
		now = c.Now()
	}
	if !a.Panels.PanelHeader.LastWheelAt.IsZero() && now.Sub(a.Panels.PanelHeader.LastWheelAt) > panelTabNativeWheelSpan {
		a.Panels.PanelHeader.NativeSideways = false
	}
	a.Panels.PanelHeader.LastWheelAt = now
	if ev.DX != 0 {
		a.Panels.PanelHeader.NativeSideways = true
		a.Panels.PanelHeader.WheelActive = false
		return false
	}
	scrollSt := kit.EnsureScroll(&a.Panels.PanelTabScroll)
	curX, maxX, scrolling := ui.Untrack(scrollSt.X), ui.Untrack(scrollSt.MaxX), ui.Untrack(scrollSt.Scrolling)
	if a.Panels.PanelHeader.NativeSideways || ev.DY == 0 || maxX <= 0.5 {
		return false
	}
	if ev.Mods&ui.Shift != 0 {
		a.Panels.PanelHeader.WheelActive = false
		return false
	}
	if ev.Precise || reduced {
		a.Panels.PanelHeader.WheelActive = false
		scrollSt.ScrollTo(min(maxX, max(0, curX+ev.DY)), 0)
		return true
	}
	base := curX
	if a.Panels.PanelHeader.WheelActive && scrolling {
		curDir := a.Panels.PanelHeader.WheelTargetX - curX
		if (ev.DY > 0 && curDir >= 0) || (ev.DY < 0 && curDir <= 0) {
			base = a.Panels.PanelHeader.WheelTargetX
		}
	}
	targetX := min(maxX, max(0, base+ev.DY))
	a.Panels.PanelHeader.WheelTargetX = targetX
	a.Panels.PanelHeader.WheelActive = true
	scrollSt.ScrollTo(targetX, 0, ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut})
	return true
}

// attachPanelTabEdgeFades 为右侧面板顶栏横向滚动标签条挂载纯 GPU 真 Alpha 左右边缘渐隐（ColorEffect），
// 零 Element.Mask（杜绝 CPU ClipMask 与 Metal waitLast() 停顿）、不阻断点击/悬停，
// 在默认 macOS VibrancyHUD 毛玻璃与实底双模式下均平滑羽化最左/最右溢出标签，彻底消除硬切半截字。
func (a *view) attachPanelTabEdgeFades(scroll ui.Element, scrollSt *ui.ScrollState, wrapSize ui.Reader[ui.Size]) {
	edgefade.Attach(scroll, func() edgefade.Spec {
		viewW, maxX, curX := wrapSize.Get().Width, scrollSt.MaxX(), scrollSt.X()
		if viewW <= 1 || maxX <= 1 {
			return edgefade.Spec{}
		}
		var leftPx, rightPx float32
		if curX > 0.5 {
			leftPx = min(panelTabFadeWidth, min(viewW/2, curX))
		}
		if rem := maxX - curX; maxX > 2 && rem > 2 {
			rightPx = min(panelTabFadeWidth, min(viewW/2, rem))
		}
		return edgefade.Spec{LeftFade: leftPx, RightFade: rightPx}
	})
}

// revealPanelTabInScroll 确保激活标签页在横向滚动容器内完整可见，并避开左右缘渐隐羽化区避免切成半截残影。
// 返回 false 表示当前尚未完成有效布局测量，调用方可回落到原生 ScrollIntoView。
func revealPanelTabInScroll(chip, scroll ui.Element, scrollSt *ui.ScrollState, isFirst, isLast bool) bool {
	if !chip.Valid() || !scroll.Valid() || scrollSt == nil {
		return false
	}
	sr, cr := scroll.Bounds(), chip.Bounds()
	if sr.W <= 1 || cr.W <= 1 {
		return false
	}
	curX, maxX := ui.Untrack(scrollSt.X), ui.Untrack(scrollSt.MaxX)
	if maxX <= 1 {
		return true
	}
	if isFirst {
		if curX > 0.5 {
			scrollSt.ScrollTo(0, 0)
		}
		return true
	}
	if isLast {
		if maxX-curX > 0.5 {
			scrollSt.ScrollTo(maxX, 0)
		}
		return true
	}
	rightPad := panelTabFadeWidth + 4
	if cr.X+cr.W > sr.X+sr.W-rightPad {
		delta := (cr.X + cr.W) - (sr.X + sr.W - rightPad)
		scrollSt.ScrollTo(min(maxX, curX+delta), 0)
		return true
	}
	leftPad := panelTabFadeWidth + 4
	if curX > 0.5 && cr.X < sr.X+leftPad {
		delta := (sr.X + leftPad) - cr.X
		scrollSt.ScrollTo(max(float32(0), curX-delta), 0)
	}
	return true
}

// buildPanelTabChip 对齐旧版 ClosableTab：图标 + 名称（窄面板下非激活标签适度收窄优先保障激活标签完整展示）+ 关闭按钮 + 中键关闭。
func (a *view) buildPanelTabChip(
	tab *state.PanelTab,
	isCurrent func() bool,
	initNeedReveal bool,
	revealSeq ui.Reader[uint64],
	multiTabFn func() bool,
	edgePos func() (isFirst, isLast bool),
	scroll ui.Element,
	scrollSt *ui.ScrollState,
	wrapSize ui.Reader[ui.Size],
) {
	controlCursor := theme.ControlCursor()

	c := currentUIContext()
	pal := theme.Reader()
	msgsFn := func() locales.Messages {
		if c != nil {
			return locales.In(c.Locale())
		}
		return locales.In("")
	}
	labelFn := func() string {
		_ = a.Signals.Watch(kit.DomainPanel)
		_ = a.Signals.Watch(kit.DomainPlugins)
		return a.panelTabLabelFor(tab, msgsFn())
	}
	tooltipFn := func() string {
		_ = a.Signals.Watch(kit.DomainPanel)
		_ = a.Signals.Watch(kit.DomainPlugins)
		return a.panelTabTooltipFor(tab, msgsFn())
	}
	unreadFn := func() bool {
		_ = a.Signals.Watch(kit.DomainPanel)
		_ = a.Signals.Watch(kit.DomainPlugins)
		return a.panelTabUnread(tab, msgsFn())
	}
	tabID := tab.Id
	chipHoverSig := ui.NewSignal(false)

	chip := ui.Row().Key(fmt.Sprintf("panel-tab-%d", tabID)).Group().Style(
		s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 2, 0, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg, hoverBg := s.Transparent, cur.CardHover.Alpha(0.6)
			if isCurrent() {
				bg, hoverBg = cur.CardHover, cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
		}),
	)
	chip.OnHover(func(in bool) { chipHoverSig.Set(in) })
	chipSize := chip.Size()
	var lastWrapW, lastMaxX float32
	lastRevealSeq := revealSeq.Peek()
	didReveal := !initNeedReveal
	ui.Effect(func() {
		active := isCurrent()
		seq := revealSeq.Get()
		cw := chipSize.Get().Width
		ww, maxX := float32(0), float32(0)
		if wrapSize != nil {
			ww = wrapSize.Get().Width
		}
		if scrollSt != nil {
			maxX = scrollSt.MaxX()
		}
		if !active {
			lastRevealSeq = seq
			return
		}
		if cw <= 0 {
			return
		}
		seqBumped := seq != lastRevealSeq
		lastRevealSeq = seq
		resized := ww > 0 && lastWrapW > 0 && (ww < lastWrapW-1 || ww > lastWrapW+1)
		maxXGrew := maxX > 1 && lastMaxX <= 1
		if ww > 0 {
			lastWrapW = ww
		}
		if maxX > 0 {
			lastMaxX = maxX
		}
		if didReveal && !seqBumped && !resized && !maxXGrew {
			return
		}
		if maxX > 1 {
			didReveal = true
		}
		runReveal := func() {
			isFirst, isLast := edgePos()
			if chip.Valid() && !revealPanelTabInScroll(chip, scroll, scrollSt, isFirst, isLast) {
				chip.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		}
		if c != nil {
			c.Post(runReveal)
		} else {
			runReveal()
		}
	})
	attachMiddleClose := func(el ui.Element) {
		el.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 2 {
					a.Panels.PanelHeader.MiddleDownTabID = tabID
				}
			case ui.PointerCancel:
				if a.Panels.PanelHeader.MiddleDownTabID == tabID {
					a.Panels.PanelHeader.MiddleDownTabID = 0
				}
			case ui.PointerRelease:
				if ev.Button != 2 {
					return
				}
				matched := a.Panels.PanelHeader.MiddleDownTabID == tabID
				a.Panels.PanelHeader.MiddleDownTabID = 0
				r := chip.Bounds()
				if matched && r.W > 0 && r.H > 0 &&
					ev.Window.X >= r.X && ev.Window.Y >= r.Y &&
					ev.Window.X <= r.X+r.W && ev.Window.Y <= r.Y+r.H {
					a.closePanelTab(tabID)
				}
			}
		})
	}
	attachMiddleClose(chip)

	chip.Children(func() {
		sel := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: fmt.Sprintf("panel-tab-sel-%d", tabID), Role: ui.RoleTab, Label: labelFn,
			Tooltip: tooltipFn, TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
			OnClick: func() { a.selectPanelTab(tabID) }, ExtraStyle: []s.Attr{
				s.Height(s.Fill), s.Padding(0, 4, 0, 8), s.Align(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					fg := cur.Icon
					if isCurrent() {
						fg = cur.Ink
					}
					return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
				}),
			},
		}).AccessSelected(isCurrent)
		sel.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				a.buildPanelTabIconWithBadge(tab, s.Color{}, unreadFn, chipHoverSig)
				ui.Text(labelFn).Style(
					s.FontSize(13),
					s.MaxWidth(func() s.Length {
						if multiTabFn() && !isCurrent() {
							return s.Px(116)
						}
						return s.Px(160)
					}),
					s.SingleLine(true), s.Ellipsis("…"),
				)
			})
		})
		attachMiddleClose(sel)
		if tab.Kind == state.PanelTerminal {
			termTab := tab
			sel.ContextMenu(func(menu *ui.Menu) {
				menu.Item(locales.TerminalRenameAction()).OnClick(func() {
					terminal.OpenTerminalRenameDialog(a.App, a.host.Terminal, termTab)
				})
			})
		}

		closeLabelFn := func() string { return locales.PanelCloseTabLabel(labelFn()) }
		closeHoverSig := ui.NewSignal(false)
		closeBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: fmt.Sprintf("panel-tab-close-%d", tabID), Label: closeLabelFn, Tooltip: closeLabelFn,
			TooltipPlacement: theme.TooltipBottom, Tone: primitive.ToneBare,
			OnHover: closeHoverSig.Set, OnClick: func() { a.closePanelTab(tabID) },
			ExtraStyle: []s.Attr{
				s.Width(16), s.Height(16), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					ch := closeHoverSig.Get()
					bgCol := s.Transparent
					if ch {
						bgCol = cur.Elevated
					}
					fg := cur.Icon
					if isCurrent() {
						fg = cur.Ink
					}
					opacity := float32(0)
					switch {
					case ch:
						opacity = 1
					case isCurrent() || chipHoverSig.Get():
						opacity = 0.60
					}
					return s.Of(s.Radius(cur.RSM), s.Background(bgCol), s.TextColor(fg), s.Opacity(opacity), theme.HoverAttr(cur.Animating))
				}),
			},
		})
		closeBtn.Children(func() {
			kit.AnimatedIcon(fmt.Sprintf("panel-tab-close-ico-%d", tabID), icons.Close, 11, s.Color{}, closeHoverSig)
		})
		attachMiddleClose(closeBtn)
	})
}
