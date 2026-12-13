// panel_skin_studio_backdrop.go 在换肤工坊顶部渲染「首页背景与质感」卡片：
// 支持全局背景图上传/清除、铺满/平铺、5 档浓度、7 滤镜、新对话/对话中位置开关与无偏色磨砂开关。
package skinstudio

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio/background"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type backdropCardSnap struct {
	hasGlobal   bool
	fileName    string
	fileBase    string
	thumbReady  bool
	hasSkinBG   bool
	grain       bool
	fitIdx      int
	strengthIdx int
	effect      background.EffectMode
	onNewChat   bool
	inChat      bool
}

func (a *view) buildSkinStudioBackdropCard() {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })

	snapMemo := ui.NewMemo(func() backdropCardSnap {
		_ = a.signals.Watch(kit.DomainTheme)
		_ = a.signals.Watch(kit.DomainOverlays)
		bg := a.prefs.ChatBackground
		hasGlobal := bg != nil && background.IsValidFileName(bg.File)
		_, skinBG := a.activeSkinBackground()
		snap := backdropCardSnap{
			hasGlobal: hasGlobal,
			hasSkinBG: skinBG != nil,
			grain:     a.prefs.GrainEnabled(),
			onNewChat: a.prefs.ChatBackgroundShowOnNewChat(),
			inChat:    a.prefs.ChatBackgroundShowInChat(),
		}
		if hasGlobal {
			snap.fileName = bg.File
			snap.fileBase = filepath.Base(bg.File)
			snap.thumbReady = a.globalBackdropThumbnail(bg.File) != nil
			if background.NormalizeFit(background.FitMode(bg.Fit)) == background.FitTile {
				snap.fitIdx = 1
			}
			snap.strengthIdx = background.NearestStrengthPresetIndex(bg.Strength)
			snap.effect = background.NormalizeEffect(background.EffectMode(bg.Effect))
		}
		return snap
	})
	initSnap := snapMemo.Peek()
	grainSig := ui.NewSignal(initSnap.grain)
	fitSig := ui.NewSignal(initSnap.fitIdx)
	onNewSig := ui.NewSignal(initSnap.onNewChat)
	inChatSig := ui.NewSignal(initSnap.inChat)
	firstSync := true
	ui.Watch(snapMemo.Get, func(cur, _ backdropCardSnap) {
		if firstSync {
			firstSync = false
			return
		}
		if grainSig.Peek() != cur.grain {
			grainSig.Set(cur.grain)
		}
		if fitSig.Peek() != cur.fitIdx {
			fitSig.Set(cur.fitIdx)
		}
		if onNewSig.Peek() != cur.onNewChat {
			onNewSig.Set(cur.onNewChat)
		}
		if inChatSig.Peek() != cur.inChat {
			inChatSig.Set(cur.inChat)
		}
	})

	toggleGrain := func(on bool) {
		if on {
			a.prefs.Grain = "grain"
		} else {
			a.prefs.Grain = ""
		}
		a.savePreferences()
		a.notifyPopout()
		a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
	}
	hasGlobalMemo := ui.NewMemo(func() bool { return snapMemo.Get().hasGlobal })
	dragOverSig := ui.NewSignal(false)
	type thumbKey struct {
		file  string
		ready bool
	}

	ui.Column().Key("skin-backdrop-card").Style(
		s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.BorderWidth(1),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if dragOverSig.Get() {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.AccentDim), s.BorderColor(cur.Accent))
			}
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.Line))
		}),
	).OnFileDragOver(func(over bool) {
		dragOverSig.Set(over)
	}).OnFileDrop(func(files []string) {
		dragOverSig.Set(false)
		a.applyDroppedGlobalBackgroundImage(files, locales.In(locales.ActiveLocale()))
	}).Children(func() {
		ui.Row().Key("skin-backdrop-head").Style(
			s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(8),
		).Children(func() {
			ui.Icon(icons.FileImage).Style(s.Width(14), s.Height(14), s.TextColor(inkMuted), s.NoShrink(true))
			ui.Text(locales.BackdropCardTitle).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold), s.TextColor(ink), s.NoShrink(true),
			)
			ui.Spacer()
			ui.Show(hasGlobalMemo, func() {
				ui.DynamicOn(func() thumbKey {
					cur := snapMemo.Get()
					return thumbKey{file: cur.fileName, ready: cur.thumbReady}
				}, func(k thumbKey) {
					ui.Box().Key("skin-bg-thumb").Style(
						s.Width(40), s.Height(26), s.Overflow(s.Clip), s.BorderWidth(1),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						if k.ready {
							if bmp := a.globalBackdropThumbnail(k.file); bmp != nil {
								ui.Image(bmp).Fit(ui.Cover).
									Key("skin-bg-thumb-img").
									Role(ui.RoleImage).
									Label(locales.BackdropCardTitle).
									Style(s.Width(s.Fill), s.Height(s.Fill))
								return
							}
						}
						ui.Icon(icons.FileImage).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint))
					})
				})
				ui.Text(func() string { return snapMemo.Get().fileBase }).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.MaxWidth(110),
				)
			})
			kit.PanelActionButton("skin-bg-upload", locales.BackdropUpload, func() {
				a.pickGlobalBackgroundImage(msgsFn())
			})
			ui.Show(hasGlobalMemo, func() {
				kit.PanelActionButton("skin-bg-clear", locales.BackdropClear, func() {
					a.clearGlobalBackground()
					a.pushToast(ui.Toast{Title: locales.BackdropClearedToast(), Type: "success"})
				})
			}, func() {
				ui.Row().Key("skin-backdrop-grain-inline").Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(locales.BackdropGrainLabel).Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.NoShrink(true),
					).Tooltip(locales.BackdropGrainDetail)
					kit.SettingsSwitch("skin-bg-grain", locales.BackdropGrainLabel, grainSig, toggleGrain)
				})
			})
		})

		ui.Show(dragOverSig.Get, func() {
			ui.Row().Key("skin-backdrop-drop-hint").Style(
				s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card.Alpha(0.75)))
				}),
			).Children(func() {
				ui.Icon(icons.FileImage).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
				ui.Text(locales.BackdropDropHint).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
			})
		})

		ui.Show(func() bool { return snapMemo.Get().hasSkinBG }, func() {
			ui.Row().Key("skin-backdrop-override-hint").Style(
				s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), s.BorderWidth(1),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.AccentDim), s.BorderColor(cur.Accent.Alpha(0.28)))
				}),
			).Children(func() {
				ui.Icon(icons.Info).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
				ui.Text(locales.BackdropSkinOverrideHint).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.35), s.TextColor(ink), s.Grow(1), s.MinWidth(0),
				)
			})
		})

		ui.Show(hasGlobalMemo, func() {
			a.buildBackdropFitAndStrength(pal, msgsFn, snapMemo, fitSig)
			a.buildBackdropEffectChips(pal, msgsFn, snapMemo)
			a.buildBackdropPlacementRow(pal, msgsFn, onNewSig, inChatSig)
			ui.Row().Key("skin-backdrop-grain-row").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(8),
				s.Padding(6, 0, 0, 0), s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				ui.Text(locales.BackdropGrainLabel).Style(
					s.FontSize(theme.FontControl), s.TextColor(ink), s.Grow(1), s.MinWidth(0),
				).Tooltip(locales.BackdropGrainDetail)
				kit.SettingsSwitch("skin-bg-grain", locales.BackdropGrainLabel, grainSig, toggleGrain)
			})
		})
	})
}

func (a *view) buildBackdropFitAndStrength(pal ui.Reader[theme.Palette], msgsFn func() locales.Messages, snapMemo *ui.Memo[backdropCardSnap], fitSig *ui.Signal[int]) {
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Row().Key("skin-bg-fit-row").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(func() string { return msgsFn().BackdropFitLabel() }).Style(s.FontSize(theme.FontControl), s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true))
		ui.Spacer()
		// 分段控件选项只收 []string，语言作为 DynamicOn 键传入，避免构建体直接读语言。
		ui.DynamicOn(ui.Current().Locale, func(locale string) {
			m := locales.In(locale)
			anim.PlumeSegmented("skin-bg-fit-seg", fitSig, []string{m.BackdropFitCover(), m.BackdropFitTile()}, false, func(idx int) {
				cfg := a.ensureGlobalBackgroundPrefs()
				if idx == 1 {
					cfg.Fit = string(background.FitTile)
				} else {
					cfg.Fit = string(background.FitCover)
				}
				a.savePreferences()
				a.notifyPopout()
				a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
			})
		})
	})

	ui.Row().Key("skin-bg-strength-row").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(func() string { return msgsFn().BackdropStrengthLabel() }).Style(s.FontSize(theme.FontControl), s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true))
		ui.Spacer()
		ui.Row().Key("skin-bg-strength-pills").Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			for i, val := range background.StrengthPresets {
				idx, preset := i, val
				label := fmt.Sprintf("%d%%", int(preset*100+0.5))
				a.buildBackdropOptionPill(
					fmt.Sprintf("skin-bg-str-%d", idx),
					func() string { return label },
					func() bool { return snapMemo.Get().strengthIdx == idx },
					pal,
					func() {
						cfg := a.ensureGlobalBackgroundPrefs()
						cfg.Strength = preset
						a.savePreferences()
						a.notifyPopout()
						a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
					},
				)
			}
		})
	})
}

func (a *view) buildBackdropEffectChips(pal ui.Reader[theme.Palette], msgsFn func() locales.Messages, snapMemo *ui.Memo[backdropCardSnap]) {
	ui.Column().Key("skin-bg-effects").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(func() string { return msgsFn().BackdropEffectLabel() }).Style(
			s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
		ui.Row().Key("skin-bg-effect-pills").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
			for _, eff := range background.AllEffects {
				target := eff
				a.buildBackdropOptionPill(
					"skin-bg-eff-"+string(target),
					func() string { return backdropEffectLabel(msgsFn(), target) },
					func() bool { return snapMemo.Get().effect == target },
					pal,
					func() {
						cfg := a.ensureGlobalBackgroundPrefs()
						cfg.Effect = string(target)
						a.savePreferences()
						a.notifyPopout()
						a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
					},
				)
			}
		})
	})
}

func (a *view) buildBackdropPlacementRow(pal ui.Reader[theme.Palette], msgsFn func() locales.Messages, onNewSig, inChatSig *ui.Signal[bool]) {
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	ui.Row().Key("skin-bg-place-row").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Text(func() string { return msgsFn().BackdropPlacementLabel() }).Style(
			s.FontSize(theme.FontControl), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true), s.NoShrink(true),
		)
		ui.Spacer()
		ui.Row().Key("skin-bg-place-new").Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(func() string { return msgsFn().BackdropShowNewChat() }).Style(s.FontSize(theme.FontCaption), s.TextColor(ink))
			kit.SettingsSwitch("skin-bg-on-new", locales.BackdropShowNewChat, onNewSig, func(on bool) {
				cfg := a.ensureGlobalBackgroundPrefs()
				cfg.OnNewChat = state.BoolPtr(on)
				a.savePreferences()
				a.notifyPopout()
				a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
			})
		})
		ui.Row().Key("skin-bg-place-in").Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(func() string { return msgsFn().BackdropShowInChat() }).Style(s.FontSize(theme.FontCaption), s.TextColor(ink))
			kit.SettingsSwitch("skin-bg-in-chat", locales.BackdropShowInChat, inChatSig, func(on bool) {
				cfg := a.ensureGlobalBackgroundPrefs()
				cfg.InChat = state.BoolPtr(on)
				a.savePreferences()
				a.notifyPopout()
				a.signals.Notify(kit.DomainTheme, kit.DomainOverlays)
			})
		})
	})
}

func (a *view) buildBackdropOptionPill(key string, labelFn func() string, activeFn func() bool, pal ui.Reader[theme.Palette], onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   labelFn,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  26,
		Padding: s.Padding(0, 9),
		Align:   s.Center,
		Justify: s.Center,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if activeFn() {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.AccentDim), s.BorderColor(cur.Accent), theme.HoverAttr(cur.Animating))
				}
				return s.Of(s.Radius(cur.RBtn), s.Background(s.Transparent), s.BorderColor(cur.Line), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
			}),
		},
		OnClick: onClick,
		Children: func(primitive.InteractiveState) {
			ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				if activeFn() {
					return s.Of(s.FontWeight(theme.WeightSemibold), s.TextColor(cur.Accent))
				}
				return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
			}))
		},
	})
}

func backdropEffectLabel(m locales.Messages, eff background.EffectMode) string {
	switch eff {
	case background.EffectDither:
		return m.BackdropEffectDither()
	case background.EffectASCII:
		return m.BackdropEffectAscii()
	case background.EffectHalftone:
		return m.BackdropEffectHalftone()
	case background.EffectScanlines:
		return m.BackdropEffectScanlines()
	case background.EffectGrid:
		return m.BackdropEffectGrid()
	case background.EffectHaze:
		return m.BackdropEffectHaze()
	default:
		return m.BackdropEffectNone()
	}
}

func (a *view) pickGlobalBackgroundImage(m locales.Messages) {
	openDlg := a.hostBridge.OpenFileDialog
	if openDlg == nil {
		openDlg = mygo.Dialog.Open
	}
	update := a.rt.DispatchFn()
	if update == nil {
		return
	}
	dataDir := a.dataDir
	go func() {
		paths, err := openDlg(mygo.OpenDialogOptions{
			Title: m.BackdropDialogTitle(),
			Filters: []mygo.FileFilter{{
				Name:       "Images",
				Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"},
			}},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		savedName, saveErr := background.SaveGlobalImageFromFile(dataDir, paths[0])
		update(func() {
			if saveErr != nil {
				a.pushToast(ui.Toast{Title: m.BackdropUploadFailed(saveErr.Error()), Type: "error"})
				return
			}
			a.applyGlobalBackgroundFile(savedName)
			a.pushToast(ui.Toast{Title: m.BackdropSavedToast(), Type: "success"})
		})
	}()
}

func pickFirstDroppedBackdropImage(paths []string) string {
	for _, p := range paths {
		switch strings.ToLower(filepath.Ext(strings.TrimSpace(p))) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp":
			return p
		}
	}
	return ""
}

func (a *view) applyDroppedGlobalBackgroundImage(paths []string, m locales.Messages) {
	if len(paths) == 0 {
		return
	}
	imgPath := pickFirstDroppedBackdropImage(paths)
	if imgPath == "" {
		a.pushToast(ui.Toast{Title: m.BackdropDropUnsupportedToast(), Type: "error"})
		return
	}
	dataDir := a.dataDir
	applyResult := func(savedName string, saveErr error) {
		if saveErr != nil {
			a.pushToast(ui.Toast{Title: m.BackdropUploadFailed(saveErr.Error()), Type: "error"})
			return
		}
		a.applyGlobalBackgroundFile(savedName)
		a.pushToast(ui.Toast{Title: m.BackdropSavedToast(), Type: "success"})
	}
	var update func(func())
	if a.rt != nil {
		update = a.rt.DispatchFn()
	}
	if update == nil {
		savedName, saveErr := background.SaveGlobalImageFromFile(dataDir, imgPath)
		applyResult(savedName, saveErr)
		return
	}
	go func() {
		savedName, saveErr := background.SaveGlobalImageFromFile(dataDir, imgPath)
		update(func() {
			applyResult(savedName, saveErr)
		})
	}()
}
