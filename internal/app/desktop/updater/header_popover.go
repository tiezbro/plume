// header_popover.go 渲染锚定于顶栏更新胶囊的极简轻浮层：顶部单行版本演进与更新日志入口，
// 下载态细进度条配严格单行紧凑进度与操作按钮，点击下载后自动收起回到顶栏胶囊。
package updater

import (
	"fmt"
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
	"plume/internal/ui/tokens/theme"
)

const headerUpdatePopoverWidth float32 = 360

func (a *view) isHeaderUpdatePopoverOpen() bool {
	return a.app.HostRuntime.Upd.HeaderPopoverOpen && a.hasHeaderUpdatePill()
}

func (a *view) closeHeaderUpdatePopover() {
	a.closeHeaderUpdatePopoverWithGuard(true)
}

func (a *view) closeHeaderUpdatePopoverWithGuard(recordClosedAt bool) {
	if !recordClosedAt {
		a.app.HostRuntime.Upd.HeaderPopoverClosedAt = time.Time{}
	}
	if !a.app.HostRuntime.Upd.HeaderPopoverOpen {
		return
	}
	a.app.HostRuntime.Upd.HeaderPopoverOpen = false
	if recordClosedAt {
		a.app.HostRuntime.Upd.HeaderPopoverClosedAt = time.Now()
	}
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) buildHeaderUpdatePopover() {
	if ui.Current() == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	curVer := a.appVersionString()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	statusMemo := ui.NewMemo(func() state.UpdateStatus {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.HostRuntime.Upd.Status
	})

	spec := overlay.PopoverSpec{
		Key:         "header-update-popover",
		Anchor:      a.app.HostRuntime.Upd.HeaderBtnHandle,
		Placement:   overlay.PlacementBottom,
		Align:       overlay.AlignEnd,
		Width:       headerUpdatePopoverWidth,
		Surface:     overlay.SurfacePanel,
		ClosePolicy: overlay.KeepOpen,
		Role:        ui.RoleDialog,
		Label:       func() string { return msgsFn().UpdaterDialogTitle() },
		OnClose:     a.closeHeaderUpdatePopover,
	}
	if !spec.Anchor.Valid() {
		winW := c.Size().Peek().Width
		if winW <= 0 {
			winW = 960
		}
		spec.Anchor = ui.Element{}
		spec.FromPoint = true
		spec.Point = ui.Point{X: max(headerUpdatePopoverWidth+20, winW-48), Y: kit.MainToolbarHeight}
	}

	spec.Body = func(_ ui.Element) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 14, 14, 14), s.Gap(10)).Children(func() {
			a.buildHeaderPopoverTopRow(r, curVer, msgsFn)
			ui.Show(func() bool { return statusMemo.Get() == state.UpdateAvailable }, func() {
				a.buildHeaderPopoverAvailableRow(r, msgsFn)
			})
			ui.Show(func() bool {
				st := statusMemo.Get()
				return st == state.UpdateDownloading || st == state.UpdatePaused
			}, func() {
				a.buildHeaderPopoverTransfer(r, statusMemo, msgsFn)
			})
			ui.Show(func() bool { return statusMemo.Get() == state.UpdateReady }, func() {
				a.buildHeaderPopoverReadyRow(msgsFn)
			})
			ui.Show(func() bool { return statusMemo.Get() == state.UpdateError }, func() {
				a.buildHeaderPopoverError(r, msgsFn)
			})
		})
	}
	overlay.Popover(spec)
}

func (a *view) buildHeaderPopoverTopRow(r ui.Reader[theme.Palette], curVer string, msgsFn func() locales.Messages) {
	ui.Row().Key("header-upd-pop-head").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		primitive.Text(primitive.TextSpec{
			Key:         "header-upd-pop-ver",
			Size:        primitive.SizeSmall,
			Weight:      theme.WeightSemibold,
			Tone:        primitive.TextInk,
			SingleLine:  true,
			TabularNums: true,
			Grow:        true,
			Value: func() string {
				a.app.Signals.Watch(kit.DomainOverlays)
				target := strings.TrimPrefix(strings.TrimSpace(a.app.HostRuntime.Upd.Version), "v")
				if target == "" {
					return msgsFn().UpdaterDialogTitle()
				}
				cur := strings.TrimPrefix(strings.TrimSpace(curVer), "v")
				return "v" + cur + " → v" + target
			},
		})
		// 使用负右边距抵消内部 6px 水平点击热区内边距，使按钮文字右端与下方进度条及操作按钮像素级齐平。
		notesBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "header-upd-pop-notes",
			Label:      func() string { return msgsFn().UpdaterHeaderViewChangelog() },
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusSM,
			Height:     24,
			Padding:    s.Padding(0, 6),
			ShrinkZero: true,
			ExtraStyle: []s.Attr{
				s.Margin(0, -6, 0, 0),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.TextColor(cur.InkMuted),
						s.Hover(s.TextColor(cur.Ink), s.Background(cur.CardHover)),
						s.Pressed(s.TextColor(cur.Ink), s.Background(cur.Elevated)),
						theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: func() {
				a.closeHeaderUpdatePopover()
				a.openUpdateDialog()
			},
		})
		notesBtn.Children(func() {
			ui.Text(func() string { return msgsFn().UpdaterHeaderViewChangelog() }).Style(
				s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
			)
		})
	})
}

func (a *view) buildHeaderPopoverAvailableRow(r ui.Reader[theme.Palette], msgsFn func() locales.Messages) {
	ui.Row().Key("header-upd-pop-available").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		ui.Text(func() string {
			a.app.Signals.Watch(kit.DomainOverlays)
			u := a.app.HostRuntime.Upd
			m := msgsFn()
			if u.IsDelta && !u.FallbackUsed && u.DeltaSize > 0 && u.FullSize > 0 {
				return m.UpdaterHeaderDeltaCompact(state.FormatByteSize(u.DeltaSize), state.FormatSavedPercent(u.SavedPercent))
			}
			if u.FullSize > 0 {
				return m.UpdaterHeaderFullCompact(state.FormatByteSize(u.FullSize))
			}
			return ""
		}).Style(
			s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontCaption), s.SingleLine(true),
			s.FontFeatures("tnum"), s.Overflow(s.Clip),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				a.app.Signals.Watch(kit.DomainOverlays)
				u := a.app.HostRuntime.Upd
				if u.IsDelta && !u.FallbackUsed && u.DeltaSize > 0 && u.FullSize > 0 {
					return cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.42, 0.38, cur.DarkMix))
				}
				return cur.InkMuted
			})),
		)
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-later",
				Label:   func() string { return msgsFn().UpdaterButtonLater() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.closeHeaderUpdatePopover,
			})
			action.Button(action.ButtonSpec{
				Key:   "header-upd-act-download",
				Label: func() string { return msgsFn().SettingsAboutButtonInstall() },
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				OnClick: func() {
					a.closeHeaderUpdatePopover()
					a.installPendingUpdate()
				},
			})
		})
	})
}

func (a *view) buildHeaderPopoverTransfer(r ui.Reader[theme.Palette], statusMemo ui.Reader[state.UpdateStatus], msgsFn func() locales.Messages) {
	reducedFn := func() bool { return r.Get().Reduced }
	progAnim := theme.AnimateToOrJump(func() float32 {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.updateProgressRatio()
	}, ui.Animation{Spring: ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 0}}, reducedFn)

	ui.Column().Key("header-upd-pop-progress").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		var track ui.Element
		track = ui.Box().Key("header-upd-pop-track").Style(s.Width(s.Fill), s.Height(5)).Ref(&track).Draw(func(painter *ui.Painter, rect ui.Rect) {
			cur := r.Peek()
			ratio := progAnim.Peek()
			barCol := cur.Accent
			if a.app.HostRuntime.Upd.Status == state.UpdatePaused {
				barCol = cur.Warning
			}
			painter.Fill(rect, cur.Ink.Alpha(theme.Lerp(0.10, 0.18, cur.DarkMix)), 2.5)
			if ratio > 0 {
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W * min(ratio, 1), H: rect.H}, barCol, 2.5)
			}
		})
		theme.RepaintOn(track, r)
		first := true
		ui.Watch(func() [2]float32 {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return [2]float32{progAnim.Get(), float32(a.app.HostRuntime.Upd.Status)}
		}, func(_, _ [2]float32) {
			if first {
				first = false
				return
			}
			track.Repaint()
		})

		ui.Row().Key("header-upd-pop-transfer-row").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(func() string {
				a.app.Signals.Watch(kit.DomainOverlays)
				pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
				return a.compactPopoverProgressText(msgsFn(), pct)
			}).Key("header-upd-pop-progress-meta").Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontCaption), s.SingleLine(true),
				s.FontFeatures("tnum"), s.Overflow(s.Clip),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				ui.Show(func() bool { return statusMemo.Get() == state.UpdateDownloading }, func() {
					action.Button(action.ButtonSpec{
						Key:     "header-upd-act-close",
						Label:   func() string { return msgsFn().UpdaterButtonClose() },
						Tone:    action.ToneGhost,
						Size:    action.SizeSM,
						OnClick: a.closeHeaderUpdatePopover,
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
						Key:     "header-upd-act-close-paused",
						Label:   func() string { return msgsFn().UpdaterButtonClose() },
						Tone:    action.ToneGhost,
						Size:    action.SizeSM,
						OnClick: a.closeHeaderUpdatePopover,
					})
					action.Button(action.ButtonSpec{
						Key:     "header-upd-act-resume",
						Label:   func() string { return msgsFn().UpdaterButtonResume() },
						Tone:    action.TonePrimary,
						Size:    action.SizeSM,
						OnClick: a.resumePendingUpdate,
					})
				})
			})
		})
	})
}

func (a *view) buildHeaderPopoverReadyRow(msgsFn func() locales.Messages) {
	ui.Row().Key("header-upd-pop-ready").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		primitive.Text(primitive.TextSpec{
			Key:        "header-upd-pop-desc",
			Size:       primitive.SizeCaption,
			Tone:       primitive.TextMuted,
			SingleLine: true,
			Grow:       true,
			Value:      func() string { return msgsFn().UpdaterHeaderReadyCompact() },
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:     "header-upd-act-later-ready",
				Label:   func() string { return msgsFn().UpdaterButtonRestartLater() },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: a.closeHeaderUpdatePopover,
			})
			action.Button(action.ButtonSpec{
				Key:   "header-upd-act-relaunch",
				Label: func() string { return msgsFn().SettingsAboutButtonRelaunch() },
				Tone:  action.TonePrimary,
				Size:  action.SizeSM,
				Disabled: func() bool {
					a.app.Signals.Watch(kit.DomainOverlays)
					return a.app.HostRuntime.Upd.Phase == state.UpdatePhaseInstalling
				},
				OnClick: a.requestRelaunchConfirm,
			})
		})
	})
}

func (a *view) buildHeaderPopoverError(r ui.Reader[theme.Palette], msgsFn func() locales.Messages) {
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
				a.app.Signals.Watch(kit.DomainOverlays)
				if txt := strings.TrimSpace(a.app.HostRuntime.Upd.ErrText); txt != "" {
					return txt
				}
				return msgsFn().SettingsAboutStatusError()
			}).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					return cur.Danger.MixOklab(cur.Ink, theme.Lerp(0.18, 0.38, cur.DarkMix))
				})),
			)
		},
	})
	ui.Row().Key("header-upd-pop-error-actions").Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(6)).Children(func() {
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
				a.closeHeaderUpdatePopover()
				if a.app.HostRuntime.Upd.Release != nil {
					a.installPendingUpdate()
					return
				}
				a.checkForUpdates(true)
			},
		})
	})
}

func (a *view) compactPopoverProgressText(m locales.Messages, pct int) string {
	u := a.app.HostRuntime.Upd
	if u.Status == state.UpdatePaused {
		return m.UpdaterHeaderPausedCompact(pct)
	}
	switch u.Phase {
	case state.UpdatePhasePreparingBaseline:
		return m.UpdaterHeaderPhasePrepare()
	case state.UpdatePhaseVerifyingPatch, state.UpdatePhaseVerifyingFull:
		return m.UpdaterHeaderPhaseVerify()
	case state.UpdatePhaseApplyingPatch:
		return m.UpdaterHeaderPhaseApply()
	case state.UpdatePhaseFallbackFull:
		return m.UpdaterHeaderPhaseFallback()
	}
	return formatCompactTransferLine(pct, u.Downloaded, u.EffectiveTotalBytes(), u.SpeedBytesPerSec)
}

func formatCompactTransferLine(pct int, downloaded, total int64, speedBps float64) string {
	if total <= 0 {
		return fmt.Sprintf("%d%%", pct)
	}
	dlStr := state.FormatByteSize(downloaded)
	totStr := state.FormatByteSize(total)
	pair := dlStr + "/" + totStr
	// 同单位（如均为 MB）省略前一个单位，让紧凑浮层在极长数字与英文按钮同行时仍保持严格单行不折行。
	if dlParts, totParts := strings.Split(dlStr, " "), strings.Split(totStr, " "); len(dlParts) == 2 && len(totParts) == 2 && dlParts[1] == totParts[1] {
		pair = dlParts[0] + "/" + totStr
	}
	if speed := state.FormatByteSpeed(speedBps); speed != "" {
		return fmt.Sprintf("%d%% · %s · %s", pct, pair, speed)
	}
	return fmt.Sprintf("%d%% · %s", pct, pair)
}
