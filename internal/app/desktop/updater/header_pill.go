// header_pill.go 渲染主窗口顶栏克制主题色更新提示胶囊（稳定宽度零按压缩放、纯点击展开浮层、悬停仅做色彩与 Tooltip 反馈）。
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
	headerPillBaseWidthZh    float32 = 112
	headerPillBaseWidthEn    float32 = 144
	headerPillMaxWidth       float32 = 160
)

// headerUpdatePillWidth 作为顶栏更新胶囊与顶栏避让留白的唯一宽度事实源：
// 同一语言与目标版本下五态（发现/下载 0-100%/暂停/就绪/失败）保持恒定宽度，彻底消除状态切换与数字刷新时的伸缩抖动。
func headerUpdatePillWidth(locale, version string) float32 {
	verLen := len(strings.TrimPrefix(strings.TrimSpace(version), "v"))
	if NormalizeReleaseLocale(locale) == LocaleZhHans {
		verW := float32(verLen)*7 + 76
		return min(max(headerPillBaseWidthZh, verW), headerPillMaxWidth)
	}
	verW := float32(verLen)*7 + 88
	return min(max(headerPillBaseWidthEn, verW), headerPillMaxWidth)
}

func (a *view) activeLocaleTag() string {
	if a.appHost != nil && a.appHost.ChosenLocale != nil {
		return strings.TrimSpace(a.appHost.ChosenLocale())
	}
	return ""
}

func (a *view) headerUpdatePillReservedWidth() float32 {
	return a.headerUpdatePillReservedWidthFor(a.activeLocaleTag())
}

func (a *view) headerUpdatePillReservedWidthFor(locale string) float32 {
	if a.appHost == nil || !a.hasHeaderUpdatePill() {
		return 0
	}
	if strings.TrimSpace(locale) == "" {
		locale = a.activeLocaleTag()
	}
	return headerUpdatePillWidth(locale, a.appHost.Upd.Version) + headerUpdatePillGap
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
		a.closeHeaderUpdatePopover()
		return
	}
	// 点击胶囊关闭已展开浮层时，OnPressOutside 先于 OnClick 触发；保留 150ms 冷却避免同帧关后再弹。
	if time.Since(u.HeaderPopoverClosedAt) < headerPopoverReopenGuard {
		return
	}
	if a.closePopovers != nil {
		a.closePopovers()
	}
	u.HeaderPopoverOpen = true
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

func headerPillTone(cur theme.Palette, st state.UpdateStatus) (fg, bg, hoverBg, border, fill s.Color) {
	// 双主题下语义色叠在半透明底槽、悬停态与进度填充上易偏暗或偏亮，向 cur.Ink 做 Oklab 混色并收敛深色填充以保证全态对比度 >= 4.5:1。
	switch st {
	case state.UpdateReady:
		fg = cur.Ok.MixOklab(cur.Ink, theme.Lerp(0.54, 0.36, cur.DarkMix))
		bg = cur.Ok.Alpha(theme.Lerp(0.09, 0.16, cur.DarkMix))
		hoverBg = cur.Ok.Alpha(theme.Lerp(0.15, 0.23, cur.DarkMix))
		border = cur.Ok.Alpha(theme.Lerp(0.32, 0.42, cur.DarkMix))
		fill = cur.Ok.Alpha(theme.Lerp(0.14, 0.18, cur.DarkMix))
	case state.UpdatePaused:
		fg = cur.Warning.MixOklab(cur.Ink, theme.Lerp(0.46, 0.35, cur.DarkMix))
		bg = cur.Warning.Alpha(theme.Lerp(0.09, 0.15, cur.DarkMix))
		hoverBg = cur.Warning.Alpha(theme.Lerp(0.15, 0.22, cur.DarkMix))
		border = cur.Warning.Alpha(theme.Lerp(0.30, 0.40, cur.DarkMix))
		fill = cur.Warning.Alpha(theme.Lerp(0.14, 0.17, cur.DarkMix))
	case state.UpdateError:
		fg = cur.Danger.MixOklab(cur.Ink, theme.Lerp(0.46, 0.48, cur.DarkMix))
		bg = cur.Danger.Alpha(theme.Lerp(0.09, 0.14, cur.DarkMix))
		hoverBg = cur.Danger.Alpha(theme.Lerp(0.15, 0.22, cur.DarkMix))
		border = cur.Danger.Alpha(theme.Lerp(0.32, 0.40, cur.DarkMix))
		fill = cur.Danger.Alpha(theme.Lerp(0.14, 0.16, cur.DarkMix))
	default:
		fg = cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.46, 0.50, cur.DarkMix))
		bg = cur.Accent.Alpha(theme.Lerp(0.08, 0.15, cur.DarkMix))
		hoverBg = cur.Accent.Alpha(theme.Lerp(0.14, 0.22, cur.DarkMix))
		border = cur.Accent.Alpha(theme.Lerp(0.26, 0.38, cur.DarkMix))
		fill = cur.Accent.Alpha(theme.Lerp(0.12, 0.16, cur.DarkMix))
	}
	return
}

func (a *view) buildHeaderUpdatePillCore(hostAttrs ...s.Attr) {
	c := ui.Current()
	r := theme.Reader()
	localeFn := func() string {
		if c != nil {
			return c.Locale()
		}
		return ""
	}
	msgsFn := func() locales.Messages { return locales.In(localeFn()) }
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

	labelFn := func() string {
		a.signals.Watch(kit.DomainOverlays)
		u := a.appHost.Upd
		m := msgsFn()
		switch u.Status {
		case state.UpdateDownloading:
			return m.UpdaterHeaderDownloading(int(math.Round(float64(a.updateProgressRatio() * 100))))
		case state.UpdatePaused:
			return m.UpdaterHeaderPaused(int(math.Round(float64(a.updateProgressRatio() * 100))))
		case state.UpdateReady:
			return m.UpdaterHeaderReady()
		case state.UpdateError:
			return m.UpdaterHeaderError()
		default:
			return m.UpdaterHeaderAvailable(strings.TrimPrefix(strings.TrimSpace(u.Version), "v"))
		}
	}
	tooltipFn := func() string {
		a.signals.Watch(kit.DomainOverlays)
		u := a.appHost.Upd
		if u.HeaderPopoverOpen {
			return ""
		}
		m := msgsFn()
		ver := strings.TrimPrefix(strings.TrimSpace(u.Version), "v")
		pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
		switch u.Status {
		case state.UpdateDownloading:
			if spd := state.FormatByteSpeed(u.SpeedBytesPerSec); spd != "" {
				return m.UpdaterHeaderTooltipDownloadingSpeed(ver, pct, spd)
			}
			return m.UpdaterHeaderTooltipDownloading(ver, pct)
		case state.UpdatePaused:
			return m.UpdaterHeaderTooltipPaused(ver, pct)
		case state.UpdateReady:
			return m.UpdaterHeaderTooltipReady(ver)
		case state.UpdateError:
			return m.UpdaterHeaderTooltipError()
		default:
			if ver == "" {
				return m.UpdaterDialogTitle()
			}
			return m.UpdaterHeaderTooltip(ver)
		}
	}

	styleAttrs := append([]s.Attr{
		s.Width(func() s.Length {
			a.signals.Watch(kit.DomainOverlays)
			return s.Px(headerUpdatePillWidth(localeFn(), a.appHost.Upd.Version))
		}),
		s.Overflow(s.Clip),
		s.BorderWidth(1),
		s.Gap(5),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg, bg, hoverBg, border, _ := headerPillTone(cur, statusMemo.Get())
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
		Expanded: func() bool {
			a.signals.Watch(kit.DomainOverlays)
			return a.appHost.Upd.HeaderPopoverOpen
		},
		ExtraStyle: styleAttrs,
		OnClick:    a.onHeaderUpdatePillClick,
	})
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
		_, _, _, _, fill := headerPillTone(r.Peek(), st)
		inner := ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: max(float32(0), rect.W-2), H: max(float32(0), rect.H-2)}
		if inner.W <= 0 || inner.H <= 0 {
			return
		}
		rad := inner.H / 2
		fillW := inner.W * min(ratio, 1)
		// 进度填充采用圆角胶囊配合内裁切，避免在高百分比进入右侧弧段时出现生硬的垂直切线。
		painter.Clip(inner, rad, func() {
			painter.Fill(ui.Rect{X: inner.X, Y: inner.Y, W: fillW, H: inner.H}, fill, min(rad, fillW/2))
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
