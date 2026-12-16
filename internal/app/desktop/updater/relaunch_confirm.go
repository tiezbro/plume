// relaunch_confirm.go 实现更新 100% 就绪后「重启后更新」的全局唯一二次确认模态框与最终替换热重启执行流。
package updater

import (
	"strings"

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

func (a *view) currentMessages() locales.Messages {
	if a.appHost != nil && a.appHost.ChosenLocale != nil {
		if loc := strings.TrimSpace(a.appHost.ChosenLocale()); loc != "" {
			return locales.In(loc)
		}
	}
	return locales.In("")
}

func (a *view) hasActiveUpdateTasks() bool {
	return a.hasActiveTasks != nil && a.hasActiveTasks()
}

func (a *view) isRelaunchConfirmOpen() bool {
	return a.appHost != nil && a.appHost.Upd.RelaunchConfirmOpen
}

func (a *view) requestRelaunchConfirm() {
	if a.appHost == nil || a.appHost.Upd.Phase == state.UpdatePhaseInstalling {
		return
	}
	a.cancelHeaderHoverClose()
	a.appHost.Upd.HeaderPopoverOpen = false
	a.appHost.Upd.HeaderPopoverHoverOpen = false
	a.appHost.Upd.HeaderPillHovered = false
	a.appHost.Upd.HeaderPopoverHovered = false
	a.appHost.Upd.DialogOpen = false
	a.appHost.Upd.RelaunchConfirmOpen = true
	a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
}

func (a *view) closeRelaunchConfirm() {
	if a.appHost == nil || !a.appHost.Upd.RelaunchConfirmOpen {
		return
	}
	a.appHost.Upd.RelaunchConfirmOpen = false
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) confirmRelaunchForUpdate() {
	if a.appHost == nil {
		return
	}
	a.appHost.Upd.RelaunchConfirmOpen = false
	if deltaRel, ok := a.appHost.Upd.Release.(state.DeltaUpdateRelease); ok {
		if a.appHost.Upd.Phase == state.UpdatePhaseInstalling {
			a.signals.Notify(kit.DomainOverlays)
			return
		}
		a.appHost.Upd.Phase = state.UpdatePhaseInstalling
		a.appHost.Upd.ErrText = ""
		a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
		rt := a.rt
		ctx := a.lifecycleContext()
		go func() {
			err := deltaRel.ApplyAndRelaunch(ctx)
			if err != nil {
				rt.PostUI(func() {
					m := a.currentMessages()
					friendly := FormatFriendlyUpdateError(m, err)
					a.appHost.Upd.Status = state.UpdateError
					a.appHost.Upd.Phase = state.UpdatePhaseNone
					a.appHost.Upd.ErrText = friendly
					a.pushToast(ui.Toast{Title: m.UpdaterInstallFailedToast(friendly), Type: "error"})
					a.signals.Notify(kit.DomainOverlays, kit.DomainSettings)
				})
			}
		}()
		return
	}
	a.signals.Notify(kit.DomainOverlays)
	a.resolvedUpdater().Relaunch()
}

func (a *view) buildRelaunchConfirmDialog() {
	if a.appHost == nil || ui.Current() == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	curVer := strings.TrimPrefix(strings.TrimSpace(a.appVersionString()), "v")
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	closeConfirm := func() { a.closeRelaunchConfirm() }

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "upd-relaunch-confirm-backdrop",
		DialogKey:   "upd-relaunch-confirm-card",
		Label:       func() string { return msgsFn().UpdaterRelaunchConfirmTitle() },
		Width:       430,
		MinWidth:    320,
		OnClose:     closeConfirm,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(14)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Box().Style(
						s.Width(32), s.Height(32), s.Radius(8), s.NoShrink(true),
						s.Align(s.Center), s.Justify(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							fg := cur.Ok.MixOklab(cur.Ink, theme.Lerp(0.38, 0.0, cur.DarkMix))
							bg := cur.Ok.Alpha(theme.Lerp(0.11, 0.18, cur.DarkMix))
							return s.Of(s.Background(bg), s.TextColor(fg))
						}),
					).Children(func() {
						ui.Icon(icons.RotateCw).Style(s.Width(16), s.Height(16))
					})
					primitive.Text(primitive.TextSpec{
						Key:      "upd-relaunch-confirm-title",
						FontSize: theme.FontH2,
						Weight:   theme.WeightSemibold,
						Tone:     primitive.TextInk,
						Grow:     true,
						Value:    func() string { return msgsFn().UpdaterRelaunchConfirmTitle() },
					})
				})

				primitive.Text(primitive.TextSpec{
					Key:        "upd-relaunch-confirm-detail",
					Size:       primitive.SizeSmall,
					Tone:       primitive.TextMuted,
					LineHeight: 1.55,
					Value: func() string {
						a.signals.Watch(kit.DomainOverlays)
						targetVer := strings.TrimPrefix(strings.TrimSpace(a.targetVersion(curVer)), "v")
						return msgsFn().UpdaterRelaunchConfirmDetail(curVer, targetVer)
					},
				})

				ui.Show(func() bool {
					a.signals.Watch(kit.DomainOverlays)
					a.signals.Watch(kit.DomainChat)
					a.signals.Watch(kit.DomainPanel)
					return a.hasActiveUpdateTasks()
				}, func() {
					ui.Row().Key("upd-relaunch-active-warning").Style(
						s.Width(s.Fill), s.Align(s.Start), s.Gap(8), s.Padding(10, 12), s.Radius(8),
						s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							fg := cur.Warning.MixOklab(cur.Ink, theme.Lerp(0.42, 0.16, cur.DarkMix))
							bg := cur.Warning.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
							border := cur.Warning.Alpha(theme.Lerp(0.32, 0.42, cur.DarkMix))
							return s.Of(s.Background(bg), s.BorderColor(border), s.TextColor(fg))
						}),
					).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(14), s.Height(14), s.Margin(2, 0, 0, 0), s.NoShrink(true))
						ui.Text(func() string { return msgsFn().UpdaterRelaunchConfirmActiveWarning() }).Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontCaption), s.LineHeight(1.5),
						)
					})
				})

				ui.Row().Key("upd-relaunch-confirm-actions").Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:     "upd-relaunch-later",
						Label:   func() string { return msgsFn().UpdaterRelaunchConfirmLater() },
						Tone:    action.ToneOutline,
						Size:    action.SizeLG,
						OnClick: closeConfirm,
					})
					action.Button(action.ButtonSpec{
						Key:     "upd-relaunch-confirm",
						Label:   func() string { return msgsFn().UpdaterRelaunchConfirmAction() },
						Tone:    action.TonePrimary,
						Size:    action.SizeLG,
						OnClick: a.confirmRelaunchForUpdate,
					})
				})
			})
		},
	})
}
