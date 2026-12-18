// dialog.go 实现独立的应用内更新模态对话框：展示新版本号、更新渠道切换、增量体积对比徽标、
// 实时下载速率、精细阶段提示、真断点续传「暂停/继续/取消」、失败重试与一键重启应用。
package updater

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

func (a *view) openUpdateDialog() {
	a.app.HostRuntime.Upd.HeaderPopoverOpen = false
	a.app.HostRuntime.Upd.DialogOpen = true
	kit.EnsureScroll(&a.app.HostRuntime.Upd.NotesScroll).ScrollTo(0, 0)
	if a.app.HostRuntime.Upd.Status == state.UpdateIdle {
		a.checkForUpdates(false)
	}
	a.app.Signals.Notify(kit.DomainOverlays)
	a.app.RT.Dispatch(func() {})
}

func (a *view) closeUpdateDialog() {
	a.app.HostRuntime.Upd.DialogOpen = false
	a.app.HostRuntime.Upd.RelaunchConfirmOpen = false
	a.app.Signals.Notify(kit.DomainOverlays)
	a.app.RT.Dispatch(func() {})
}

func (a *view) isUpdateDialogOpen() bool {
	return a.app.HostRuntime.Upd.DialogOpen || a.app.HostRuntime.Upd.RelaunchConfirmOpen
}

func (a *view) targetVersion(curVer string) string {
	if v := strings.TrimSpace(a.app.HostRuntime.Upd.Version); v != "" {
		return v
	}
	return curVer
}

func (a *view) buildUpdateDialog() {
	if ui.Current() == nil {
		return
	}
	ui.Show(func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.HostRuntime.Upd.DialogOpen
	}, func() {
		a.buildUpdateDialogContent()
	})
	ui.Show(func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.HostRuntime.Upd.RelaunchConfirmOpen
	}, func() {
		a.buildRelaunchConfirmDialog()
	})
}

func (a *view) buildUpdateDialogContent() {
	c := ui.Current()
	r := theme.Reader()
	curVer := a.appVersionString()
	closeModal := func() { a.closeUpdateDialog() }
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }

	winSize := c.Size()
	maxNotesHFn := func() s.Length {
		winH := winSize.Get().Height
		maxH := float32(250)
		if winH > 0 && winH*0.34 < maxH {
			maxH = max(120, winH*0.34)
		}
		return s.Px(maxH)
	}

	statusMemo := ui.NewMemo(func() state.UpdateStatus {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.HostRuntime.Upd.Status
	})
	notesMemo := ui.NewMemo(func() string {
		a.app.Signals.Watch(kit.DomainOverlays)
		loc := c.Locale()
		if strings.TrimSpace(a.app.HostRuntime.Upd.Notes) != "" {
			return SelectReleaseNotesForLocale(a.app.HostRuntime.Upd.Notes, loc)
		}
		target := a.targetVersion(curVer)
		if target != "" && target != curVer {
			return locales.In(loc).UpdaterDialogNoNotes()
		}
		return CurrentVersionReleaseNotes(curVer, loc)
	})

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "upd-dialog-backdrop",
		DialogKey:   "upd-dialog-card",
		Label:       func() string { return msgsFn().UpdaterDialogTitle() },
		Width:       500,
		MinWidth:    320,
		OnClose:     closeModal,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(14)).Children(func() {
				a.buildUpdateDialogHeader(curVer, statusMemo, msgsFn)

				primitive.Text(primitive.TextSpec{
					Key:        "upd-dialog-status-line",
					Size:       primitive.SizeSmall,
					Tone:       primitive.TextMuted,
					LineHeight: 1.45,
					Value: func() string {
						a.app.Signals.Watch(kit.DomainOverlays)
						return a.updateDialogStatusLine(msgsFn(), curVer)
					},
				})

				ui.Show(func() bool {
					a.app.Signals.Watch(kit.DomainOverlays)
					u := a.app.HostRuntime.Upd
					hasRelease := u.Status == state.UpdateAvailable ||
						u.Status == state.UpdateDownloading ||
						u.Status == state.UpdatePaused ||
						u.Status == state.UpdateReady
					if !hasRelease {
						return false
					}
					return (u.IsDelta && u.DeltaSize > 0 && u.FullSize > 0) || u.FallbackUsed || u.FullSize > 0
				}, func() {
					a.buildUpdateSizeSummaryBar(msgsFn)
				})

				ui.Show(func() bool {
					st := statusMemo.Get()
					return st == state.UpdateDownloading || st == state.UpdatePaused
				}, func() {
					a.buildUpdateProgressBlock(r, msgsFn)
				})

				ui.Show(func() bool {
					a.app.Signals.Watch(kit.DomainOverlays)
					return a.app.HostRuntime.Upd.Status == state.UpdateError && strings.TrimSpace(a.app.HostRuntime.Upd.ErrText) != ""
				}, func() {
					primitive.Surface(primitive.SurfaceSpec{
						Key:       "upd-dialog-error",
						Tone:      primitive.SurfaceNotice,
						Border:    primitive.BorderDanger,
						Radius:    primitive.RadiusBtn,
						FillWidth: true,
						Padding:   s.Padding(10, 12),
						Children: func() {
							primitive.Text(primitive.TextSpec{
								Size:       primitive.SizeCaption,
								Tone:       primitive.TextDanger,
								LineHeight: 1.45,
								Value: func() string {
									a.app.Signals.Watch(kit.DomainOverlays)
									return a.app.HostRuntime.Upd.ErrText
								},
							})
						},
					})
				})

				ui.Show(func() bool { return notesMemo.Get() != "" }, func() {
					primitive.Surface(primitive.SurfaceSpec{
						Key:        "upd-dialog-notes-wrap",
						Tone:       primitive.SurfaceCard,
						Border:     primitive.BorderSoft,
						Radius:     primitive.RadiusCard,
						FillWidth:  true,
						Clip:       true,
						ExtraStyle: []s.Attr{s.MaxHeight(maxNotesHFn)},
						Children: func() {
							layout.NativeScroll("upd-dialog-notes-scroll", kit.EnsureScroll(&a.app.HostRuntime.Upd.NotesScroll), layout.NativeScrollOptions{
								FitContent:  true,
								TopInset:    4,
								BottomInset: func() float32 { return 4 },
							}, func() {
								ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(8)).Children(func() {
									primitive.Text(primitive.TextSpec{
										Size:   primitive.SizeLabel,
										Weight: theme.WeightMedium,
										Tone:   primitive.TextMuted,
										Value:  func() string { return msgsFn().UpdaterDialogWhatsNew() },
									})
									ui.DynamicOn(notesMemo.Get, func(md string) {
										a.buildReleaseNotesMarkdown("upd-dialog-notes-md", md)
									})
								})
							})
						},
					})
				})

				ui.Row().Key("upd-dialog-footer").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					a.buildUpdateChannelSwitcher(msgsFn)
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						a.buildUpdateDialogButtons(statusMemo, msgsFn, closeModal)
					})
				})
			})
		},
	})
}

func (a *view) buildUpdateDialogHeader(
	curVer string,
	statusMemo ui.Reader[state.UpdateStatus],
	msgsFn func() locales.Messages,
) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		primitive.Text(primitive.TextSpec{
			Key:      "upd-dialog-heading",
			FontSize: theme.FontH2,
			Weight:   theme.WeightSemibold,
			Tone:     primitive.TextInk,
			Grow:     true,
			Value: func() string {
				st := statusMemo.Get()
				m := msgsFn()
				if st == state.UpdateAvailable || st == state.UpdateDownloading || st == state.UpdatePaused || st == state.UpdateReady {
					return m.UpdaterDialogNewVersionTitle(a.targetVersion(curVer))
				}
				return m.UpdaterDialogTitle()
			},
		})
		primitive.Surface(primitive.SurfaceSpec{
			Key:     "upd-dialog-version-pill",
			Tone:    primitive.SurfaceCard,
			Border:  primitive.BorderSoft,
			Radius:  primitive.RadiusSM,
			Padding: s.Padding(2, 8),
			Children: func() {
				primitive.Text(primitive.TextSpec{
					Size:        primitive.SizeLabel,
					Font:        primitive.FontMono,
					Tone:        primitive.TextMuted,
					TabularNums: true,
					Value: func() string {
						a.app.Signals.Watch(kit.DomainOverlays)
						return "v" + a.targetVersion(curVer)
					},
				})
			},
		})
	})
}

func (a *view) buildUpdateChannelSwitcher(msgsFn func() locales.Messages) {
	disabledFn := func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.HostRuntime.Upd.Status == state.UpdateDownloading || a.app.HostRuntime.Upd.Status == state.UpdatePaused
	}
	primitive.Surface(primitive.SurfaceSpec{
		Key:     "upd-dialog-channel-switch",
		Tone:    primitive.SurfaceCard,
		Border:  primitive.BorderSoft,
		Radius:  primitive.RadiusBtn,
		Row:     true,
		Gap:     2,
		Padding: s.Padding(2),
		Children: func() {
			a.buildChannelPill("upd-dlg-ch-stable", state.UpdateChannelStable, func() string {
				return msgsFn().UpdaterChannelStable()
			}, disabledFn)
			a.buildChannelPill("upd-dlg-ch-beta", state.UpdateChannelBeta, func() string {
				return msgsFn().UpdaterChannelBeta()
			}, disabledFn)
		},
	})
}

func (a *view) buildChannelPill(key, ch string, labelFn func() string, disabledFn func() bool) {
	selectedFn := func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		a.app.Signals.Watch(kit.DomainSettings)
		return a.app.Prefs.ResolvedUpdateChannel() == ch
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      key,
		Label:    labelFn,
		Tone:     primitive.ToneActiveAccent,
		Radius:   primitive.RadiusSM,
		Height:   theme.HeightSM,
		Padding:  s.Padding(0, theme.Space8),
		Justify:  s.Center,
		Selected: selectedFn,
		Disabled: disabledFn,
		OnClick:  func() { a.setUpdateChannel(ch) },
		Children: func(st primitive.InteractiveState) {
			primitive.Text(primitive.TextSpec{
				Value:      labelFn,
				Size:       primitive.SizeLabel,
				Weight:     theme.WeightMedium,
				SingleLine: true,
				Color:      st.Fg,
			})
		},
	})
}

func (a *view) buildUpdateSizeSummaryBar(msgsFn func() locales.Messages) {
	modeMemo := ui.NewMemo(func() string {
		a.app.Signals.Watch(kit.DomainOverlays)
		u := a.app.HostRuntime.Upd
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
		switch mode {
		case "delta":
			primitive.Surface(primitive.SurfaceSpec{
				Key:        "upd-dialog-delta-badge",
				Tone:       primitive.SurfaceNotice,
				Border:     primitive.BorderAccent,
				Radius:     primitive.RadiusBtn,
				Row:        true,
				FillWidth:  true,
				Gap:        theme.Space8,
				Padding:    s.Padding(8, 10),
				ExtraStyle: []s.Attr{s.Align(s.Center), s.Wrap(true)},
				Children: func() {
					r := theme.Reader()
					ui.Box().Style(
						s.Padding(2, 6), s.BorderWidth(1), s.NoShrink(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(
								s.Radius(cur.RBtn),
								s.Background(cur.Accent.Alpha(theme.Lerp(0.09, 0.16, cur.DarkMix))),
								s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.28, 0.38, cur.DarkMix))),
								s.TextColor(cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.42, 0.34, cur.DarkMix))),
							)
						}),
					).Children(func() {
						ui.Text(func() string { return msgsFn().UpdaterDeltaBadge() }).Style(
							s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightSemibold), s.SingleLine(true),
						)
					})
					primitive.Text(primitive.TextSpec{
						Key:         "upd-dialog-delta-savings",
						Size:        primitive.SizeCaption,
						Tone:        primitive.TextInk,
						TabularNums: true,
						Grow:        true,
						Value: func() string {
							a.app.Signals.Watch(kit.DomainOverlays)
							u := a.app.HostRuntime.Upd
							pct := state.FormatSavedPercent(u.SavedPercent)
							return msgsFn().UpdaterDeltaSavings(
								state.FormatByteSize(u.DeltaSize),
								state.FormatByteSize(u.FullSize),
								pct,
							)
						},
					})
				},
			})
		case "fallback":
			primitive.Surface(primitive.SurfaceSpec{
				Key:       "upd-dialog-fallback-notice",
				Tone:      primitive.SurfaceNotice,
				Border:    primitive.BorderWarning,
				Radius:    primitive.RadiusBtn,
				FillWidth: true,
				Gap:       4,
				Padding:   s.Padding(8, 10),
				Children: func() {
					primitive.Text(primitive.TextSpec{
						Size:   primitive.SizeCaption,
						Weight: theme.WeightMedium,
						Tone:   primitive.TextWarning,
						Value:  func() string { return msgsFn().UpdaterPhaseFallbackFull() },
					})
					ui.Show(func() bool {
						a.app.Signals.Watch(kit.DomainOverlays)
						return a.app.HostRuntime.Upd.FullSize > 0
					}, func() {
						primitive.Text(primitive.TextSpec{
							Size:        primitive.SizeLabel,
							Tone:        primitive.TextMuted,
							TabularNums: true,
							Value: func() string {
								a.app.Signals.Watch(kit.DomainOverlays)
								return msgsFn().UpdaterFullSizeLabel(state.FormatByteSize(a.app.HostRuntime.Upd.FullSize))
							},
						})
					})
				},
			})
		case "full":
			primitive.Surface(primitive.SurfaceSpec{
				Key:       "upd-dialog-full-size",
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
							a.app.Signals.Watch(kit.DomainOverlays)
							return msgsFn().UpdaterFullSizeLabel(state.FormatByteSize(a.app.HostRuntime.Upd.FullSize))
						},
					})
				},
			})
		}
	})
}

func (a *view) buildUpdateProgressBlock(r ui.Reader[theme.Palette], msgsFn func() locales.Messages) {
	ui.Column().Key("upd-dialog-progress").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		var track ui.Element
		track = ui.Box().Key("upd-dialog-progress-track").Style(s.Width(s.Fill), s.Height(6)).Ref(&track).Draw(func(painter *ui.Painter, rect ui.Rect) {
			cur := r.Peek()
			ratio := a.updateProgressRatio()
			barCol := cur.Accent
			if a.app.HostRuntime.Upd.Status == state.UpdatePaused {
				barCol = cur.Warning
			}
			painter.Fill(rect, cur.LineSoft, 3)
			if ratio > 0 {
				painter.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: rect.W * ratio, H: rect.H}, barCol, 3)
			}
		})
		theme.RepaintOn(track, r)
		firstSync := true
		ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainOverlays) }, func(_, _ uint64) {
			if firstSync {
				firstSync = false
				return
			}
			track.Repaint()
		})
		primitive.Text(primitive.TextSpec{
			Key:         "upd-dialog-progress-meta",
			Size:        primitive.SizeLabel,
			Tone:        primitive.TextFaint,
			TabularNums: true,
			Value: func() string {
				a.app.Signals.Watch(kit.DomainOverlays)
				pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
				return a.updateProgressMeta(msgsFn(), pct)
			},
		})
	})
}

func (a *view) updateProgressMeta(m locales.Messages, pct int) string {
	u := a.app.HostRuntime.Upd
	if u.Status == state.UpdatePaused {
		total := u.EffectiveTotalBytes()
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

	total := u.EffectiveTotalBytes()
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

func (a *view) updateDialogStatusLine(m locales.Messages, curVer string) string {
	u := a.app.HostRuntime.Upd
	switch u.Status {
	case state.UpdateChecking:
		return m.SettingsAboutVersionBase(curVer) + " · " + m.SettingsAboutStatusChecking()
	case state.UpdateUpToDate:
		return m.SettingsAboutVersionBase(curVer) + " · " + m.SettingsAboutStatusUpToDate()
	case state.UpdateAvailable:
		return m.UpdaterDialogCurrentToTarget(curVer, u.Version)
	case state.UpdateDownloading:
		if phaseTxt := phaseStatusText(m, u.Phase); phaseTxt != "" {
			return phaseTxt
		}
		pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
		return m.SettingsAboutStatusDownloading(u.Version, pct)
	case state.UpdatePaused:
		pct := int(math.Round(float64(a.updateProgressRatio() * 100)))
		return m.UpdaterStatusPausedVersion(u.Version, pct)
	case state.UpdateReady:
		if u.Phase == state.UpdatePhaseInstalling {
			return m.UpdaterPhaseInstalling()
		}
		if u.PreDownloaded {
			return m.UpdaterStatusPreDownloadedReady(u.Version)
		}
		return m.SettingsAboutStatusReady(u.Version)
	case state.UpdateUnsupported:
		return m.SettingsAboutStatusUnsupported()
	case state.UpdateError:
		return m.SettingsAboutStatusError()
	default:
		return m.SettingsAboutVersionBase(curVer)
	}
}

func phaseStatusText(m locales.Messages, phase state.UpdatePhase) string {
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

func (a *view) buildUpdateDialogButtons(
	statusMemo ui.Reader[state.UpdateStatus],
	msgsFn func() locales.Messages,
	closeModal func(),
) {
	ui.Show(func() bool { return statusMemo.Get() == state.UpdateAvailable }, func() {
		buildUpdateDlgBtn("upd-dlg-later", func() string { return msgsFn().UpdaterButtonLater() }, false, nil, closeModal)
		buildUpdateDlgBtn("upd-dlg-install", func() string { return msgsFn().SettingsAboutButtonInstall() }, true, nil, a.installPendingUpdate)
	})
	ui.Show(func() bool { return statusMemo.Get() == state.UpdateDownloading }, func() {
		buildUpdateDlgBtn("upd-dlg-pause", func() string { return msgsFn().UpdaterButtonPause() }, false, nil, a.pausePendingUpdate)
		buildUpdateDlgBtn("upd-dlg-cancel-dl", func() string { return msgsFn().CommonCancel() }, false, nil, a.cancelPendingUpdate)
	})
	ui.Show(func() bool { return statusMemo.Get() == state.UpdatePaused }, func() {
		buildUpdateDlgBtn("upd-dlg-cancel-paused", func() string { return msgsFn().CommonCancel() }, false, nil, a.cancelPendingUpdate)
		buildUpdateDlgBtn("upd-dlg-resume", func() string { return msgsFn().UpdaterButtonResume() }, true, nil, a.resumePendingUpdate)
	})
	ui.Show(func() bool { return statusMemo.Get() == state.UpdateError }, func() {
		buildUpdateDlgBtn("upd-dlg-close-err", func() string { return msgsFn().UpdaterButtonClose() }, false, nil, closeModal)
		buildUpdateDlgBtn("upd-dlg-retry", func() string { return msgsFn().UpdaterButtonRetry() }, true, nil, func() {
			if a.app.HostRuntime.Upd.Release != nil {
				a.installPendingUpdate()
				return
			}
			a.checkForUpdates(true)
		})
	})
	ui.Show(func() bool { return statusMemo.Get() == state.UpdateReady }, func() {
		buildUpdateDlgBtn("upd-dlg-later-ready", func() string { return msgsFn().UpdaterButtonRestartLater() }, false, nil, closeModal)
		buildUpdateDlgBtn("upd-dlg-relaunch", func() string {
			a.app.Signals.Watch(kit.DomainOverlays)
			if a.app.HostRuntime.Upd.PreDownloaded {
				return msgsFn().UpdaterButtonRelaunchApply()
			}
			return msgsFn().SettingsAboutButtonRelaunch()
		}, true, func() bool {
			a.app.Signals.Watch(kit.DomainOverlays)
			return a.app.HostRuntime.Upd.Phase == state.UpdatePhaseInstalling
		}, a.relaunchForUpdate)
	})
	ui.Show(func() bool {
		switch statusMemo.Get() {
		case state.UpdateAvailable, state.UpdateDownloading, state.UpdatePaused, state.UpdateError, state.UpdateReady:
			return false
		default:
			return true
		}
	}, func() {
		buildUpdateDlgBtn("upd-dlg-close", func() string { return msgsFn().UpdaterButtonClose() }, false, nil, closeModal)
		buildUpdateDlgBtn("upd-dlg-check", func() string {
			if statusMemo.Get() == state.UpdateChecking {
				return msgsFn().SettingsAboutButtonChecking()
			}
			return msgsFn().SettingsAboutButtonCheck()
		}, true, func() bool {
			return statusMemo.Get() == state.UpdateChecking
		}, func() { a.checkForUpdates(true) })
	})
}

func buildUpdateDlgBtn(key string, labelFn func() string, primary bool, disabledFn func() bool, onClick func()) {
	tone := action.ToneOutline
	if primary {
		tone = action.TonePrimary
	}
	action.Button(action.ButtonSpec{
		Key:      key,
		Label:    labelFn,
		Tone:     tone,
		Size:     action.SizeLG,
		Disabled: disabledFn,
		OnClick:  onClick,
	})
}
