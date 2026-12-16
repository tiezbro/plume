// header_pill.go 渲染主窗口顶栏克制主题色更新提示胶囊（支持发现新版本、平滑进度底槽、暂停与就绪重启四态及双端安全避让）。
package updater

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	headerUpdatePillHeight   float32 = 24
	headerUpdatePillGap      float32 = 8
	headerPopoverReopenGuard         = 150 * time.Millisecond
	headerHoverCloseDelay            = 220 * time.Millisecond
)

func (a *view) headerUpdatePillReservedWidth() float32 {
	if a.appHost == nil || !a.hasHeaderUpdatePill() {
		return 0
	}
	u := a.appHost.Upd
	switch u.Status {
	case state.UpdateAvailable:
		verLen := len(strings.TrimPrefix(strings.TrimSpace(u.Version), "v"))
		pillW := min(max(float32(verLen)*7+76, 98), 136)
		return pillW + headerUpdatePillGap
	case state.UpdateDownloading:
		return 72 + headerUpdatePillGap
	case state.UpdatePaused:
		return 108 + headerUpdatePillGap
	case state.UpdateReady:
		return 114 + headerUpdatePillGap
	case state.UpdateError:
		return 104 + headerUpdatePillGap
	default:
		return 0
	}
}

func (a *view) cancelHeaderHoverClose() {
	if a.appHost == nil || a.appHost.Upd.HeaderHoverCloseCancel == nil {
		return
	}
	cancel := a.appHost.Upd.HeaderHoverCloseCancel
	a.appHost.Upd.HeaderHoverCloseCancel = nil
	cancel()
}

func (a *view) scheduleHeaderHoverClose() {
	if a.appHost == nil {
		return
	}
	u := &a.appHost.Upd
	if !u.HeaderPopoverHoverOpen || u.HeaderPopoverOpen || u.HeaderPillHovered || u.HeaderPopoverHovered {
		return
	}
	a.cancelHeaderHoverClose()
	c := ui.Current()
	if c == nil {
		u.HeaderPopoverHoverOpen = false
		a.signals.Notify(kit.DomainOverlays)
		return
	}
	u.HeaderHoverCloseCancel = c.After(headerHoverCloseDelay, func() {
		u.HeaderHoverCloseCancel = nil
		if u.HeaderPopoverOpen || u.HeaderPillHovered || u.HeaderPopoverHovered {
			return
		}
		if u.HeaderPopoverHoverOpen {
			u.HeaderPopoverHoverOpen = false
			a.signals.Notify(kit.DomainOverlays)
		}
	})
}

func (a *view) setHeaderPillHovered(over bool) {
	if a.appHost == nil {
		return
	}
	u := &a.appHost.Upd
	u.HeaderPillHovered = over
	if over {
		a.cancelHeaderHoverClose()
		if !u.HeaderPopoverOpen && !u.HeaderPopoverHoverOpen && a.hasHeaderUpdatePill() && !u.DialogOpen && !u.RelaunchConfirmOpen {
			u.HeaderPopoverHoverOpen = true
			a.signals.Notify(kit.DomainOverlays)
		}
		return
	}
	a.scheduleHeaderHoverClose()
}

func (a *view) setHeaderPopoverHovered(over bool) {
	if a.appHost == nil {
		return
	}
	u := &a.appHost.Upd
	u.HeaderPopoverHovered = over
	if over {
		a.cancelHeaderHoverClose()
		return
	}
	a.scheduleHeaderHoverClose()
}

func (a *view) onHeaderUpdatePillClick() {
	if a.appHost == nil {
		return
	}
	u := &a.appHost.Upd
	if u.Status == state.UpdateReady {
		a.requestRelaunchConfirm()
		return
	}
	if u.HeaderPopoverOpen {
		a.cancelHeaderHoverClose()
		u.HeaderPopoverOpen = false
		u.HeaderPopoverHoverOpen = false
		u.HeaderPopoverHovered = false
		u.HeaderPopoverClosedAt = time.Now()
		a.signals.Notify(kit.DomainOverlays)
		return
	}
	// 点击胶囊外部关闭已固定浮层时，同一帧点回锚点按钮会触发关闭后再点开抖动；保留 150ms 冷却防误弹。
	if time.Since(u.HeaderPopoverClosedAt) < headerPopoverReopenGuard {
		return
	}
	if a.closePopovers != nil {
		a.closePopovers()
	}
	a.cancelHeaderHoverClose()
	u.HeaderPopoverOpen = true
	u.HeaderPopoverHoverOpen = false
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) buildHeaderUpdatePillInline(rightMargin float32) {
	if a.appHost == nil {
		return
	}
	ui.Show(func() bool {
		a.signals.Watch(kit.DomainOverlays)
		return a.hasHeaderUpdatePill()
	}, func() {
		var extra []s.Attr
		if rightMargin > 0 {
			extra = append(extra, s.Margin(0, rightMargin, 0, 0))
		}
		a.buildHeaderUpdatePillCore(extra...)
	})
}

func (a *view) buildHeaderUpdatePillAt(top, right float32) {
	if a.appHost == nil {
		return
	}
	ui.Show(func() bool {
		a.signals.Watch(kit.DomainOverlays)
		return a.hasHeaderUpdatePill()
	}, func() {
		a.buildHeaderUpdatePillCore(s.Position(s.Absolute), s.Top(top), s.Right(right), s.ZIndex(30))
	})
}

func (a *view) buildHeaderUpdatePillCore(hostAttrs ...s.Attr) {
	c := ui.Current()
	r := theme.Reader()
	msgsFn := func() locales.Messages {
		if c == nil {
			return locales.In("")
		}
		return locales.In(c.Locale())
	}
	statusMemo := ui.NewMemo(func() state.UpdateStatus {
		a.signals.Watch(kit.DomainOverlays)
		return a.appHost.Upd.Status
	})
	reducedFn := func() bool { return r.Get().Reduced }
	progAnim := theme.AnimateToOrJump(func() float32 {
		a.signals.Watch(kit.DomainOverlays)
		st := a.appHost.Upd.Status
		if st != state.UpdateDownloading && st != state.UpdatePaused {
			return 0
		}
		return a.updateProgressRatio()
	}, ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0}}, reducedFn)

	pillTone := func(cur theme.Palette, st state.UpdateStatus) (fg, bg, hoverBg, border, fill s.Color) {
		// 浅色态下高亮度语义色（如 Accent=#339cff）叠在浅底/进度槽上对比度偏低，
		// 通过向 cur.Ink 连续 Oklab 深混确保浅/深双主题下文字与图标对比度均稳健超过 WCAG AA（>= 4.5:1）。
		deepen := theme.Lerp(0.46, 0.0, cur.DarkMix)
		switch st {
		case state.UpdateReady:
			fg = cur.Ok.MixOklab(cur.Ink, deepen)
			bg = cur.Ok.Alpha(theme.Lerp(0.09, 0.17, cur.DarkMix))
			hoverBg = cur.Ok.Alpha(theme.Lerp(0.15, 0.25, cur.DarkMix))
			border = cur.Ok.Alpha(theme.Lerp(0.32, 0.42, cur.DarkMix))
			fill = cur.Ok.Alpha(theme.Lerp(0.14, 0.23, cur.DarkMix))
		case state.UpdatePaused:
			fg = cur.Warning.MixOklab(cur.Ink, deepen)
			bg = cur.Warning.Alpha(theme.Lerp(0.09, 0.16, cur.DarkMix))
			hoverBg = cur.Warning.Alpha(theme.Lerp(0.15, 0.24, cur.DarkMix))
			border = cur.Warning.Alpha(theme.Lerp(0.30, 0.40, cur.DarkMix))
			fill = cur.Warning.Alpha(theme.Lerp(0.14, 0.22, cur.DarkMix))
		case state.UpdateError:
			fg = cur.Danger.MixOklab(cur.Ink, theme.Lerp(0.46, 0.38, cur.DarkMix))
			bg = cur.Danger.Alpha(theme.Lerp(0.09, 0.14, cur.DarkMix))
			hoverBg = cur.Danger.Alpha(theme.Lerp(0.15, 0.22, cur.DarkMix))
			border = cur.Danger.Alpha(theme.Lerp(0.32, 0.40, cur.DarkMix))
			fill = cur.Danger.Alpha(theme.Lerp(0.14, 0.20, cur.DarkMix))
		default:
			fg = cur.Accent.MixOklab(cur.Ink, deepen)
			bg = cur.Accent.Alpha(theme.Lerp(0.08, 0.16, cur.DarkMix))
			hoverBg = cur.Accent.Alpha(theme.Lerp(0.14, 0.24, cur.DarkMix))
			border = cur.Accent.Alpha(theme.Lerp(0.26, 0.38, cur.DarkMix))
			fill = cur.Accent.Alpha(theme.Lerp(0.13, 0.22, cur.DarkMix))
		}
		return
	}

	labelFn := func() string {
		a.signals.Watch(kit.DomainOverlays)
		u := a.appHost.Upd
		m := msgsFn()
		switch u.Status {
		case state.UpdateDownloading:
			pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
			return m.UpdaterHeaderDownloading(pct)
		case state.UpdatePaused:
			pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
			return m.UpdaterHeaderPaused(pct)
		case state.UpdateReady:
			return m.UpdaterHeaderReady()
		case state.UpdateError:
			return m.UpdaterHeaderError()
		default:
			ver := strings.TrimPrefix(strings.TrimSpace(u.Version), "v")
			return m.UpdaterHeaderAvailable(ver)
		}
	}
	tooltipFn := func() string {
		a.signals.Watch(kit.DomainOverlays)
		if a.appHost.Upd.HeaderPopoverOpen || a.appHost.Upd.HeaderPopoverHoverOpen {
			return ""
		}
		ver := strings.TrimPrefix(strings.TrimSpace(a.appHost.Upd.Version), "v")
		if ver == "" {
			return msgsFn().UpdaterDialogTitle()
		}
		return msgsFn().UpdaterHeaderTooltip(ver)
	}

	styleAttrs := append([]s.Attr{
		s.Overflow(s.Clip),
		s.BorderWidth(1),
		s.Gap(5),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			st := statusMemo.Get()
			fg, bg, hoverBg, border, _ := pillTone(cur, st)
			return s.Of(
				s.TextColor(fg),
				s.Background(bg),
				s.BorderColor(border),
				s.Hover(s.Background(hoverBg)),
				s.Pressed(s.Background(hoverBg)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	}, hostAttrs...)

	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              "header-update-pill",
		Label:            labelFn,
		Tooltip:          tooltipFn,
		TooltipPlacement: theme.TooltipBottom,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusPill,
		Height:           headerUpdatePillHeight,
		Padding:          s.Padding(0, 9),
		Justify:          s.Center,
		ShrinkZero:       true,
		PressScale:       theme.PressScaleDown,
		ExtraStyle:       styleAttrs,
		OnClick:          a.onHeaderUpdatePillClick,
	})
	btn.OnHover(a.setHeaderPillHovered)
	ui.OnCleanup(func() { a.cancelHeaderHoverClose() })
	btn.Ref(&a.appHost.Upd.HeaderBtnHandle)
	btn.Draw(func(painter *ui.Painter, rect ui.Rect) {
		st := statusMemo.Peek()
		if st != state.UpdateDownloading && st != state.UpdatePaused {
			return
		}
		ratio := progAnim.Peek()
		if ratio <= 0.005 {
			return
		}
		_, _, _, _, fill := pillTone(r.Peek(), st)
		painter.Clip(rect, headerUpdatePillHeight/2, func() {
			painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W * min(ratio, 1), H: rect.H}, fill, 0)
		})
	})
	theme.RepaintOn(btn, r)
	firstProg := true
	ui.Watch(func() [2]float32 {
		return [2]float32{progAnim.Get(), float32(statusMemo.Get())}
	}, func(_, _ [2]float32) {
		if firstProg {
			firstProg = false
			return
		}
		btn.Repaint()
	})

	btn.Children(func() {
		ui.DynamicOn(statusMemo.Get, func(st state.UpdateStatus) {
			ic := icons.ArrowDownToLine
			switch st {
			case state.UpdateReady:
				ic = icons.RotateCw
			case state.UpdatePaused:
				ic = icons.PauseOutline
			case state.UpdateError:
				ic = icons.CircleAlert
			}
			ui.Icon(ic).Style(s.Width(12), s.Height(12), s.NoShrink(true))
		})
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.FontFeatures("tnum"),
		)
	})
}
