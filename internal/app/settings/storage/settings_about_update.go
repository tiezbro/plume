// settings_about_update.go 渲染「设置 › 关于」中的版本更新行、增量体积对比徽标、下载进度速率与新版本说明卡片。
package storage

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

type aboutUpdateNotesKey struct {
	show    bool
	version string
	notes   string
}

type aboutUpdateActionKey struct {
	status        state.UpdateStatus
	preDownloaded bool
}

func (a *view) updateProgressRatio() float32 {
	if a.host.UpdateProgressRatio != nil {
		return a.host.UpdateProgressRatio()
	}
	total := a.app.HostRuntime.Upd.EffectiveTotalBytes()
	if total <= 0 {
		return 0
	}
	r := float32(a.app.HostRuntime.Upd.Downloaded) / float32(total)
	return min(max(r, 0), 1)
}

func (a *view) buildAboutUpdateRows(m locales.Messages, curVersion, locale string) {
	r := theme.Reader()
	statusDescFn := func() string {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.aboutUpdateStatusText(m, curVersion)
	}

	cancelUpdate := func() {
		if a.host.CancelPendingUpdate != nil {
			a.host.CancelPendingUpdate()
		} else if a.app.HostRuntime.Upd.Cancel != nil {
			a.app.HostRuntime.Upd.Cancel()
		}
	}

	ui.Row().Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(14, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space10), s.Align(s.Center),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(3)).Children(func() {
			primitive.Text(primitive.TextSpec{
				Size:   primitive.SizeBody,
				Weight: theme.WeightMedium,
				Tone:   primitive.TextInk,
				Value:  func() string { return m.SettingsAboutVersionTitle() },
			})
			primitive.Text(primitive.TextSpec{
				Key:         "about-update-status-desc",
				Size:        primitive.SizeCaption,
				Tone:        primitive.TextFaint,
				TabularNums: true,
				Value:       statusDescFn,
			}).Selectable()
		})
		ui.Box().Style(s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.DynamicOn(func() aboutUpdateActionKey {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				return aboutUpdateActionKey{
					status:        a.app.HostRuntime.Upd.Status,
					preDownloaded: a.app.HostRuntime.Upd.PreDownloaded,
				}
			}, func(ak aboutUpdateActionKey) {
				a.buildAboutUpdateActionButtons(m, ak, cancelUpdate)
			})
		})
	})

	a.buildAboutDeltaBadgeBlock(m)
	a.buildAboutProgressBlock(r, m)
	a.buildAboutErrorBlock()
	a.buildAboutPendingNotesBlock(m, locale)
}

func (a *view) buildAboutUpdateActionButtons(m locales.Messages, ak aboutUpdateActionKey, cancelUpdate func()) {
	switch ak.status {
	case state.UpdateChecking:
		action.Button(action.ButtonSpec{
			Key:      "update-checking",
			Label:    func() string { return m.SettingsAboutButtonChecking() },
			Tone:     action.ToneOutline,
			Size:     action.SizeMD,
			Disabled: func() bool { return true },
		})
	case state.UpdateAvailable:
		action.Button(action.ButtonSpec{
			Key:   "update-install",
			Label: func() string { return m.SettingsAboutButtonInstall() },
			Tone:  action.ToneAccent,
			Size:  action.SizeMD,
			OnClick: func() {
				if a.host.InstallPendingUpdate != nil {
					a.host.InstallPendingUpdate()
				}
			},
		})
	case state.UpdateDownloading:
		ui.Row().Style(s.Gap(6)).Children(func() {
			if a.host.PausePendingUpdate != nil {
				kit.SettingsButton("update-pause", m.UpdaterButtonPause(), a.host.PausePendingUpdate)
			}
			kit.SettingsButton("update-cancel", m.SettingsAboutButtonCancel(), cancelUpdate)
		})
	case state.UpdatePaused:
		ui.Row().Style(s.Gap(6)).Children(func() {
			if a.host.ResumePendingUpdate != nil {
				action.Button(action.ButtonSpec{
					Key:     "update-resume",
					Label:   func() string { return m.UpdaterButtonResume() },
					Tone:    action.ToneAccent,
					Size:    action.SizeMD,
					OnClick: a.host.ResumePendingUpdate,
				})
			}
			kit.SettingsButton("update-cancel-paused", m.SettingsAboutButtonCancel(), cancelUpdate)
		})
	case state.UpdateReady:
		lbl := m.SettingsAboutButtonRelaunch()
		if ak.preDownloaded {
			lbl = m.UpdaterButtonRelaunchApply()
		}
		action.Button(action.ButtonSpec{
			Key:   "update-relaunch",
			Label: func() string { return lbl },
			Tone:  action.ToneAccent,
			Size:  action.SizeMD,
			Disabled: func() bool {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				return a.app.HostRuntime.Upd.Phase == state.UpdatePhaseInstalling
			},
			OnClick: func() {
				if a.host.RelaunchForUpdate != nil {
					a.host.RelaunchForUpdate()
				}
			},
		})
	default:
		kit.SettingsButton("update-check", m.SettingsAboutButtonCheck(), func() {
			if a.host.CheckForUpdates != nil {
				a.host.CheckForUpdates(true)
			}
		})
	}
}

func (a *view) buildAboutDeltaBadgeBlock(m locales.Messages) {
	modeMemo := ui.NewMemo(func() string {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		u := a.app.HostRuntime.Upd
		active := u.Status == state.UpdateAvailable ||
			u.Status == state.UpdateDownloading ||
			u.Status == state.UpdatePaused ||
			u.Status == state.UpdateReady
		if !active {
			return ""
		}
		if u.FallbackUsed {
			return "fallback"
		}
		if u.IsDelta && u.DeltaSize > 0 && u.FullSize > 0 {
			return "delta"
		}
		if u.FullSize > 0 {
			return "full"
		}
		return ""
	})

	ui.DynamicOn(modeMemo.Get, func(mode string) {
		if mode == "" {
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, theme.Space16, 10, theme.Space16)).Children(func() {
			switch mode {
			case "delta":
				primitive.Surface(primitive.SurfaceSpec{
					Key:        "about-update-delta-badge",
					Tone:       primitive.SurfaceNotice,
					Border:     primitive.BorderAccent,
					Radius:     primitive.RadiusBtn,
					Row:        true,
					FillWidth:  true,
					Gap:        theme.Space8,
					Padding:    s.Padding(7, 10),
					ExtraStyle: []s.Attr{s.Align(s.Center), s.Wrap(true)},
					Children: func() {
						ui.Box().Style(
							s.Padding(2, 6), s.Radius(4), s.BorderWidth(1),
							theme.StyleOf(theme.Reader(), func(cur theme.Palette) s.Attr {
								return s.Of(
									s.Background(cur.Accent.Alpha(theme.Lerp(0.11, 0.20, cur.DarkMix))),
									s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.32, 0.42, cur.DarkMix))),
									s.TextColor(cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.42, 0.08, cur.DarkMix))),
								)
							}),
						).Children(func() {
							ui.Text(func() string { return m.UpdaterDeltaBadge() }).Style(
								s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
							)
						})
						primitive.Text(primitive.TextSpec{
							Key:         "about-update-delta-savings",
							Size:        primitive.SizeCaption,
							Tone:        primitive.TextInk,
							TabularNums: true,
							Grow:        true,
							Value: func() string {
								_ = a.app.Signals.Watch(kit.DomainSettings)
								u := a.app.HostRuntime.Upd
								return m.UpdaterDeltaSavings(
									state.FormatByteSize(u.DeltaSize),
									state.FormatByteSize(u.FullSize),
									state.FormatSavedPercent(u.SavedPercent),
								)
							},
						})
					},
				})
			case "fallback":
				primitive.Surface(primitive.SurfaceSpec{
					Key:       "about-update-fallback-notice",
					Tone:      primitive.SurfaceNotice,
					Border:    primitive.BorderWarning,
					Radius:    primitive.RadiusBtn,
					FillWidth: true,
					Padding:   s.Padding(7, 10),
					Children: func() {
						primitive.Text(primitive.TextSpec{
							Size:   primitive.SizeCaption,
							Weight: theme.WeightMedium,
							Tone:   primitive.TextWarning,
							Value:  func() string { return m.UpdaterPhaseFallbackFull() },
						})
					},
				})
			case "full":
				primitive.Surface(primitive.SurfaceSpec{
					Key:       "about-update-full-size",
					Tone:      primitive.SurfaceNotice,
					Border:    primitive.BorderSoft,
					Radius:    primitive.RadiusBtn,
					FillWidth: true,
					Padding:   s.Padding(6, 10),
					Children: func() {
						primitive.Text(primitive.TextSpec{
							Size:        primitive.SizeLabel,
							Tone:        primitive.TextMuted,
							TabularNums: true,
							Value: func() string {
								_ = a.app.Signals.Watch(kit.DomainSettings)
								return m.UpdaterFullSizeLabel(state.FormatByteSize(a.app.HostRuntime.Upd.FullSize))
							},
						})
					},
				})
			}
		})
	})
}

func (a *view) buildAboutProgressBlock(r ui.Reader[theme.Palette], m locales.Messages) {
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.app.HostRuntime.Upd.Status == state.UpdateDownloading || a.app.HostRuntime.Upd.Status == state.UpdatePaused
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.Space16, 12, theme.Space16), s.Gap(6)).Children(func() {
			track := ui.Box().Key("update-progress-track").Style(s.Width(s.Fill), s.Height(4))
			track.Draw(func(painter *ui.Painter, rect ui.Rect) {
				cur := r.Peek()
				ratio := a.updateProgressRatio()
				barCol := cur.Accent
				if a.app.HostRuntime.Upd.Status == state.UpdatePaused {
					barCol = cur.Warning
				}
				painter.Fill(rect, cur.LineSoft, 2)
				if ratio > 0 {
					painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W * ratio, H: rect.H}, barCol, 2)
				}
			})
			theme.RepaintOn(track, r)
			firstSync := true
			ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
				if firstSync {
					firstSync = false
					return
				}
				track.Repaint()
			})
			primitive.Text(primitive.TextSpec{
				Key:         "about-update-progress-meta",
				Size:        primitive.SizeLabel,
				Tone:        primitive.TextFaint,
				TabularNums: true,
				Value: func() string {
					_ = a.app.Signals.Watch(kit.DomainSettings)
					pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
					return a.aboutProgressMetaText(m, pct)
				},
			})
		})
	})
}

func (a *view) buildAboutErrorBlock() {
	ui.DynamicOn(func() string {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		if a.app.HostRuntime.Upd.Status == state.UpdateError {
			return a.app.HostRuntime.Upd.ErrText
		}
		return ""
	}, func(errText string) {
		if errText == "" {
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, theme.Space16, 12, theme.Space16)).Children(func() {
			primitive.Surface(primitive.SurfaceSpec{
				Key:       "about-update-error",
				Tone:      primitive.SurfaceNotice,
				Border:    primitive.BorderDanger,
				Radius:    primitive.RadiusBtn,
				FillWidth: true,
				Padding:   s.Padding(8, 12),
				Children: func() {
					primitive.Text(primitive.TextSpec{
						Size:       primitive.SizeCaption,
						Tone:       primitive.TextDanger,
						LineHeight: 1.45,
						Value:      func() string { return errText },
					})
				},
			})
		})
	})
}

func (a *view) buildAboutPendingNotesBlock(m locales.Messages, locale string) {
	ui.DynamicOn(func() aboutUpdateNotesKey {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		st := a.app.HostRuntime.Upd.Status
		show := a.app.HostRuntime.Upd.Notes != "" && (st == state.UpdateAvailable || st == state.UpdateDownloading || st == state.UpdatePaused || st == state.UpdateReady)
		if !show {
			return aboutUpdateNotesKey{}
		}
		return aboutUpdateNotesKey{show: true, version: a.app.HostRuntime.Upd.Version, notes: a.app.HostRuntime.Upd.Notes}
	}, func(nk aboutUpdateNotesKey) {
		if !nk.show {
			return
		}
		notesText := SelectAboutReleaseNotes(nk.notes, locale)
		if a.host.LocalizedUpdateNotes != nil {
			if localized := strings.TrimSpace(a.host.LocalizedUpdateNotes(nk.notes, locale)); localized != "" {
				notesText = localized
			}
		}
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, theme.Space16, 12, theme.Space16)).Children(func() {
			primitive.Surface(primitive.SurfaceSpec{
				Key:       "update-notes",
				Tone:      primitive.SurfaceNotice,
				Border:    primitive.BorderSoft,
				Radius:    primitive.RadiusBtn,
				FillWidth: true,
				Gap:       6,
				Padding:   s.Padding(10, 12),
				Children: func() {
					primitive.Text(primitive.TextSpec{
						Size:   primitive.SizeSmall,
						Weight: theme.WeightSemibold,
						Tone:   primitive.TextInk,
						Value:  func() string { return m.SettingsAboutNotesTitle(nk.version) },
					})
					a.buildAboutNotesMarkdown("update-notes-md", notesText)
				},
			})
		})
	})
}

func (a *view) aboutUpdateStatusText(m locales.Messages, curVersion string) string {
	u := a.app.HostRuntime.Upd
	statusDesc := m.SettingsAboutVersionBase(curVersion)
	switch u.Status {
	case state.UpdateChecking:
		return statusDesc
	case state.UpdateUpToDate:
		return statusDesc + " · " + m.SettingsAboutStatusUpToDate()
	case state.UpdateAvailable:
		return statusDesc + " · " + m.SettingsAboutStatusAvailable(u.Version)
	case state.UpdateDownloading:
		if phaseTxt := aboutPhaseText(m, u.Phase); phaseTxt != "" {
			return statusDesc + " · " + phaseTxt
		}
		pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
		return statusDesc + " · " + m.SettingsAboutStatusDownloading(u.Version, pct)
	case state.UpdatePaused:
		pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
		return statusDesc + " · " + m.UpdaterStatusPausedVersion(u.Version, pct)
	case state.UpdateReady:
		if u.Phase == state.UpdatePhaseInstalling {
			return statusDesc + " · " + m.UpdaterPhaseInstalling()
		}
		if u.PreDownloaded {
			return statusDesc + " · " + m.UpdaterStatusPreDownloadedReady(u.Version)
		}
		return statusDesc + " · " + m.SettingsAboutStatusReady(u.Version)
	case state.UpdateUnsupported:
		return statusDesc + " · " + m.SettingsAboutStatusUnsupported()
	case state.UpdateError:
		return statusDesc + " · " + m.SettingsAboutStatusError()
	default:
		return statusDesc
	}
}

func (a *view) aboutProgressMetaText(m locales.Messages, pct int) string {
	u := a.app.HostRuntime.Upd
	total := u.EffectiveTotalBytes()
	if u.Status == state.UpdatePaused {
		if total > 0 {
			return m.UpdaterProgressPausedBytes(pct, state.FormatByteSize(u.Downloaded), state.FormatByteSize(total))
		}
		return m.UpdaterProgressPaused(pct)
	}
	switch u.Phase {
	case state.UpdatePhasePreparingBaseline:
		return m.UpdaterPhasePreparingBaseline()
	case state.UpdatePhaseVerifyingPatch, state.UpdatePhaseVerifyingFull:
		return m.UpdaterPhaseVerifyingSignature()
	case state.UpdatePhaseApplyingPatch:
		return m.UpdaterPhaseApplyingPatch()
	case state.UpdatePhaseFallbackFull:
		return m.UpdaterPhaseFallbackFull()
	}
	if total > 0 {
		dlStr := state.FormatByteSize(u.Downloaded)
		totStr := state.FormatByteSize(total)
		if speed := state.FormatByteSpeed(u.SpeedBytesPerSec); speed != "" {
			return m.UpdaterProgressDownloadingSpeed(pct, dlStr, totStr, speed)
		}
		return m.UpdaterProgressDownloadingBytes(pct, dlStr, totStr)
	}
	return m.UpdaterProgressDownloading(pct)
}

func aboutPhaseText(m locales.Messages, phase state.UpdatePhase) string {
	switch phase {
	case state.UpdatePhasePreparingBaseline:
		return m.UpdaterPhasePreparingBaseline()
	case state.UpdatePhaseDownloadingPatch:
		return m.UpdaterPhaseDownloadingPatch()
	case state.UpdatePhaseVerifyingPatch, state.UpdatePhaseVerifyingFull:
		return m.UpdaterPhaseVerifyingSignature()
	case state.UpdatePhaseApplyingPatch:
		return m.UpdaterPhaseApplyingPatch()
	case state.UpdatePhaseFallbackFull:
		return m.UpdaterPhaseFallbackFull()
	case state.UpdatePhaseDownloadingFull:
		return m.UpdaterPhaseDownloadingFull()
	case state.UpdatePhaseInstalling:
		return m.UpdaterPhaseInstalling()
	default:
		return ""
	}
}
