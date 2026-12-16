// header_popover.go 渲染锚定于顶栏更新胶囊的轻盈进度浮层：展示版本演进、增量体积节省、实时速率进度条、暂停/继续/取消与一键重启。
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
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) isHeaderUpdatePopoverOpen() bool {
	return a.appHost != nil && (a.appHost.Upd.HeaderPopoverOpen || a.appHost.Upd.HeaderPopoverHoverOpen) && a.hasHeaderUpdatePill()
}

func (a *view) closeHeaderUpdatePopover() {
	if a.appHost == nil {
		return
	}
	u := &a.appHost.Upd
	if !u.HeaderPopoverOpen && !u.HeaderPopoverHoverOpen {
		return
	}
	wasPinned := u.HeaderPopoverOpen
	pillHovered := u.HeaderPillHovered
	a.cancelHeaderHoverClose()
	u.HeaderPopoverOpen = false
	u.HeaderPopoverHoverOpen = false
	u.HeaderPopoverHovered = false
	// Hover 预览态下直接点击药丸时，OnPressOutside 先于 OnClick 触发；此时不写入重弹冷却，让紧随其后的点击平滑升级为固定展开。
	if wasPinned || !pillHovered {
		u.HeaderPopoverClosedAt = time.Now()
	}
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) buildHeaderUpdatePopover() {
	if a.appHost == nil || ui.Current() == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	curVer := a.appVersionString()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }

	statusMemo := ui.NewMemo(func() state.UpdateStatus {
		a.signals.Watch(kit.DomainOverlays)
		return a.appHost.Upd.Status
	})

	spec := overlay.PopoverSpec{
		Key:         "header-update-popover",
		Anchor:      a.appHost.Upd.HeaderBtnHandle,
		Placement:   overlay.PlacementBottom,
		Align:       overlay.AlignEnd,
		Width:       320,
		Surface:     overlay.SurfacePanel,
		ClosePolicy: overlay.KeepOpen,
		Role:        ui.RoleDialog,
		Label:       func() string { return msgsFn().UpdaterDialogTitle() },
		OnClose:     a.closeHeaderUpdatePopover,
		OnCard:      func(card ui.Element) { card.OnHover(a.setHeaderPopoverHovered) },
	}
	if !spec.Anchor.Valid() {
		winW := c.Size().Peek().Width
		if winW <= 0 {
			winW = 960
		}
		spec.Anchor = ui.Element{}
		spec.FromPoint = true
		spec.Point = ui.Point{X: max(float32(340), winW-48), Y: kit.MainToolbarHeight}
	}

	spec.Body = func(_ ui.Element) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 14), s.Gap(10)).Children(func() {
			a.buildHeaderPopoverTopRow(r, curVer, msgsFn)
			a.buildHeaderPopoverDeltaBadge(r, msgsFn)
			a.buildHeaderPopoverStatus(r, curVer, statusMemo, msgsFn)
			a.buildHeaderPopoverActions(statusMemo, msgsFn)
		})
	}
	overlay.Popover(spec)
}

func (a *view) buildHeaderPopoverTopRow(r ui.Reader[theme.Palette], curVer string, msgsFn func() locales.Messages) {
	ui.Row().Key("header-upd-pop-head").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			primitive.Text(primitive.TextSpec{
				Key:        "header-upd-pop-title",
				Size:       primitive.SizeSmall,
				Weight:     theme.WeightSemibold,
				Tone:       primitive.TextInk,
				SingleLine: true,
				Value: func() string {
					a.signals.Watch(kit.DomainOverlays)
					ver := strings.TrimPrefix(strings.TrimSpace(a.appHost.Upd.Version), "v")
					if ver == "" {
						return msgsFn().UpdaterDialogTitle()
					}
					return msgsFn().UpdaterDialogNewVersionTitle(ver)
				},
			})
			primitive.Text(primitive.TextSpec{
				Key:         "header-upd-pop-ver",
				Size:        primitive.SizeCaption,
				Tone:        primitive.TextMuted,
				SingleLine:  true,
				TabularNums: true,
				Value: func() string {
					a.signals.Watch(kit.DomainOverlays)
					target := strings.TrimPrefix(strings.TrimSpace(a.targetVersion(curVer)), "v")
					cur := strings.TrimPrefix(strings.TrimSpace(curVer), "v")
					return "v" + cur + " → v" + target
				},
			})
		})
		action.Button(action.ButtonSpec{
			Key:   "header-upd-pop-notes",
			Label: func() string { return msgsFn().UpdaterHeaderViewChangelog() },
			Tone:  action.ToneGhost,
			Size:  action.SizeSM,
			OnClick: func() {
				a.closeHeaderUpdatePopover()
				a.openUpdateDialog()
			},
		})
	})
}

func (a *view) buildHeaderPopoverDeltaBadge(r ui.Reader[theme.Palette], msgsFn func() locales.Messages) {
	ui.Show(func() bool {
		a.signals.Watch(kit.DomainOverlays)
		u := a.appHost.Upd
		return (u.IsDelta && u.DeltaSize > 0 && u.FullSize > 0) || u.FallbackUsed || u.FullSize > 0
	}, func() {
		ui.Row().Key("header-upd-pop-meta").Style(
			s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(5, 8), s.Radius(6),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				a.signals.Watch(kit.DomainOverlays)
				u := a.appHost.Upd
				if u.IsDelta && !u.FallbackUsed && u.DeltaSize > 0 && u.FullSize > 0 {
					return s.Of(
						s.Background(cur.Accent.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix))),
						s.TextColor(cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.42, 0.34, cur.DarkMix))),
					)
				}
				return s.Of(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.04, 0.08, cur.DarkMix))),
					s.TextColor(cur.InkMuted),
				)
			}),
		).Children(func() {
			ui.Icon(icons.Sparkles).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text(func() string {
				a.signals.Watch(kit.DomainOverlays)
				u := a.appHost.Upd
				m := msgsFn()
				if u.IsDelta && !u.FallbackUsed && u.DeltaSize > 0 && u.FullSize > 0 {
					return m.UpdaterHeaderDeltaCompact(state.FormatByteSize(u.DeltaSize), state.FormatSavedPercent(u.SavedPercent))
				}
				if u.FallbackUsed {
					return m.UpdaterPhaseFallbackFull()
				}
				return m.UpdaterFullSizeLabel(state.FormatByteSize(u.FullSize))
			}).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.FontFeatures("tnum"))
		})
	})
}

func (a *view) buildHeaderPopoverStatus(
	r ui.Reader[theme.Palette],
	curVer string,
	statusMemo ui.Reader[state.UpdateStatus],
	msgsFn func() locales.Messages,
) {
	ui.Show(func() bool {
		st := statusMemo.Get()
		return st == state.UpdateDownloading || st == state.UpdatePaused
	}, func() {
		a.buildHeaderPopoverProgress(r, msgsFn)
	})
	ui.Show(func() bool {
		st := statusMemo.Get()
		return st == state.UpdateAvailable || st == state.UpdateReady
	}, func() {
		primitive.Text(primitive.TextSpec{
			Key:        "header-upd-pop-desc",
			Size:       primitive.SizeCaption,
			Tone:       primitive.TextMuted,
			LineHeight: 1.45,
			Value: func() string {
				a.signals.Watch(kit.DomainOverlays)
				return a.updateDialogStatusLine(msgsFn(), curVer)
			},
		})
	})
	ui.Show(func() bool {
		return statusMemo.Get() == state.UpdateError
	}, func() {
		primitive.Surface(primitive.SurfaceSpec{
			Key:       "header-upd-pop-error",
			Tone:      primitive.SurfaceNotice,
			Border:    primitive.BorderDanger,
			Radius:    primitive.RadiusBtn,
			FillWidth: true,
			Padding:   s.Padding(8, 10),
			ExtraStyle: []s.Attr{
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Background(cur.Danger.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix)))
				}),
			},
			Children: func() {
				ui.Text(func() string {
					a.signals.Watch(kit.DomainOverlays)
					if txt := strings.TrimSpace(a.appHost.Upd.ErrText); txt != "" {
						return txt
					}
					return msgsFn().SettingsAboutStatusError()
				}).Style(
					s.FontSize(theme.FontCaption),
					s.LineHeight(1.45),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						return cur.Danger.MixOklab(cur.Ink, theme.Lerp(0.18, 0.38, cur.DarkMix))
					})),
				)
			},
		})
	})
}

func (a *view) buildHeaderPopoverProgress(r ui.Reader[theme.Palette], msgsFn func() locales.Messages) {
	reducedFn := func() bool { return r.Get().Reduced }
	progAnim := theme.AnimateToOrJump(func() float32 {
		a.signals.Watch(kit.DomainOverlays)
		return a.updateProgressRatio()
	}, ui.Animation{Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 0}}, reducedFn)

	ui.Column().Key("header-upd-pop-progress").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		var track ui.Element
		track = ui.Box().Key("header-upd-pop-track").Style(s.Width(s.Fill), s.Height(6)).Ref(&track).Draw(func(painter *ui.Painter, rect ui.Rect) {
			cur := r.Peek()
			ratio := progAnim.Peek()
			barCol := cur.Accent
			if a.appHost.Upd.Status == state.UpdatePaused {
				barCol = cur.Warning
			}
			painter.Fill(rect, cur.LineSoft, 3)
			if ratio > 0 {
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W * min(ratio, 1), H: rect.H}, barCol, 3)
			}
		})
		theme.RepaintOn(track, r)
		first := true
		ui.Watch(func() [2]float32 {
			_ = a.signals.Watch(kit.DomainOverlays)
			return [2]float32{progAnim.Get(), float32(a.appHost.Upd.Status)}
		}, func(_, _ [2]float32) {
			if first {
				first = false
				return
			}
			track.Repaint()
		})
		primitive.Text(primitive.TextSpec{
			Key:         "header-upd-pop-progress-meta",
			Size:        primitive.SizeCaption,
			Tone:        primitive.TextFaint,
			TabularNums: true,
			Value: func() string {
				a.signals.Watch(kit.DomainOverlays)
				pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
				return a.updateProgressMeta(msgsFn(), pct)
			},
		})
	})
}

func (a *view) buildHeaderPopoverActions(statusMemo ui.Reader[state.UpdateStatus], msgsFn func() locales.Messages) {
	ui.Row().Key("header-upd-pop-actions").Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Show(func() bool { return statusMemo.Get() == state.UpdateAvailable }, func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-later",
				Label:   func() string { return msgsFn().UpdaterButtonLater() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.closeHeaderUpdatePopover,
			})
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-download",
				Label:   func() string { return msgsFn().SettingsAboutButtonInstall() },
				Tone:    action.TonePrimary,
				Size:    action.SizeSM,
				OnClick: a.installPendingUpdate,
			})
		})
		ui.Show(func() bool { return statusMemo.Get() == state.UpdateDownloading }, func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-cancel",
				Label:   func() string { return msgsFn().CommonCancel() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.cancelPendingUpdate,
			})
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-pause",
				Label:   func() string { return msgsFn().UpdaterButtonPause() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.pausePendingUpdate,
			})
		})
		ui.Show(func() bool { return statusMemo.Get() == state.UpdatePaused }, func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-cancel-paused",
				Label:   func() string { return msgsFn().CommonCancel() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.cancelPendingUpdate,
			})
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-resume",
				Label:   func() string { return msgsFn().UpdaterButtonResume() },
				Tone:    action.TonePrimary,
				Size:    action.SizeSM,
				OnClick: a.resumePendingUpdate,
			})
		})
		ui.Show(func() bool { return statusMemo.Get() == state.UpdateReady }, func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-later-ready",
				Label:   func() string { return msgsFn().UpdaterButtonRestartLater() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.closeHeaderUpdatePopover,
			})
			action.Button(action.ButtonSpec{
				Key: "header-upd-act-relaunch",
				Label: func() string {
					a.signals.Watch(kit.DomainOverlays)
					if a.appHost.Upd.PreDownloaded {
						return msgsFn().UpdaterButtonRelaunchApply()
					}
					return msgsFn().SettingsAboutButtonRelaunch()
				},
				Tone: action.TonePrimary,
				Size: action.SizeSM,
				Disabled: func() bool {
					a.signals.Watch(kit.DomainOverlays)
					return a.appHost.Upd.Phase == state.UpdatePhaseInstalling
				},
				OnClick: a.relaunchForUpdate,
			})
		})
		ui.Show(func() bool { return statusMemo.Get() == state.UpdateError }, func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-close-err",
				Label:   func() string { return msgsFn().UpdaterButtonClose() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.closeHeaderUpdatePopover,
			})
			action.Button(action.ButtonSpec{
				Key:   "header-upd-act-retry",
				Label: func() string { return msgsFn().UpdaterButtonRetry() },
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				OnClick: func() {
					if a.appHost.Upd.Release != nil {
						a.installPendingUpdate()
						return
					}
					a.checkForUpdates(true)
				},
			})
		})
	})
}
