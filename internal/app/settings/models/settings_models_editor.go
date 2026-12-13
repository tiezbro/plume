// settings_models_editor.go 渲染右侧供应商编辑器外壳与标题栏（重命名、启停、删除与模型区装配）。
package models

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setcatalog "plume/internal/app/settings/catalog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type providerAvatarKey struct {
	name    string
	enabled bool
}

func (a *view) providerModelsSectionSignature(providerID string) uint64 {
	st := &a.Settings.SettingsModels
	prov := setproviders.FindDisplayProvider(a.App, providerID)
	h := uint64(14695981039346656037)
	if prov == nil {
		return h
	}
	activeID := ""
	if active, ok := a.ActiveModel(); ok {
		activeID = active.Id
	}
	effImg := setproviders.EffectiveImageModelID(a.App, a.host.Providers)
	h = kit.FnvMixBool(h, prov.Enabled)
	h = kit.FnvMixBool(h, prov.ReadOnlyConnection)
	h = kit.FnvMixBool(h, st.FetchingProviders[prov.ID])
	h = kit.FnvMixBool(h, st.TestingProviders[prov.ID])
	h = kit.FnvMixBool(h, st.SelectingModels)
	h = kit.FnvMixString(h, st.FetchError)
	h = kit.FnvMixString(h, activeID)
	h = kit.FnvMixString(h, effImg)
	h = kit.FnvMixUint64(h, uint64(len(prov.Models)))
	for i := range prov.Models {
		mod := &prov.Models[i]
		fullID := prov.ID + "/" + mod.ModelID
		h = kit.FnvMixString(kit.FnvMixString(h, mod.ModelID), mod.Name)
		h = kit.FnvMixUint64(h, uint64(mod.ContextWindow))
		h = kit.FnvMixBool(h, llm.IsImageModel(*mod))
		h = kit.FnvMixBool(h, mod.SupportsImages)
		h = kit.FnvMixBool(h, mod.SupportsThinking)
		h = kit.FnvMixBool(h, mod.SupportsTools)
		h = kit.FnvMixBool(h, a.IsModelStarred(fullID))
		h = kit.FnvMixBool(h, st.SelectedModels[mod.ModelID])
		h = kit.FnvMixBool(h, st.TestingModels[fullID])
		if res, ok := st.ModelTestResults[fullID]; ok {
			h = kit.FnvMixString(kit.FnvMixUint64(kit.FnvMixBool(kit.FnvMixBool(h, true), res.OK), uint64(res.LatencyMs)), res.Message)
		} else {
			h = kit.FnvMixBool(h, false)
		}
	}
	return h
}

func (a *view) buildProviderEditor(providerID string, m locales.Messages) {
	st := &a.Settings.SettingsModels
	scrollSt := kit.EnsureScroll(&st.EditorScroll)
	winSize := ui.Current().Size()

	layout.NativeScroll("provider-editor-scroll-"+providerID, scrollSt, layout.NativeScrollOptions{
		TopInset:    6,
		BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Column().Key("provider-editor-"+providerID).Style(
			s.Width(s.Fill), s.Gap(theme.Space20),
			s.Dynamic(func() s.Attr {
				_, detailW, _ := kit.SettingsModelsLayoutWidths(winSize.Get().Width)
				padX := theme.Space24
				if detailW < 560 {
					padX = theme.Space16
				}
				return s.Padding(theme.Space20, padX)
			}),
		).Children(func() {
			a.buildProviderHeading(providerID, m)
			ui.DynamicOn(func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				return st.SaveError
			}, func(saveErr string) {
				if saveErr == "" {
					return
				}
				feedback.Banner(feedback.BannerSpec{
					Key:    "provider-save-error",
					Tone:   feedback.BannerDanger,
					Icon:   icons.CircleAlert,
					Detail: func() string { return saveErr },
				})
			})

			ui.Column().Style(
				s.Width(s.Fill), s.Gap(theme.Space20),
				s.When(func() bool {
					_ = a.Signals.Watch(kit.DomainSettings)
					prov := setproviders.FindDisplayProvider(a.App, providerID)
					return prov != nil && !prov.Enabled
				}, s.Opacity(0.62)),
			).Children(func() {
				a.buildProviderConnectionCard(providerID, m)
				ui.DynamicOn(func() uint64 {
					_ = a.Signals.Watch(kit.DomainSettings)
					return a.providerModelsSectionSignature(providerID)
				}, func(uint64) {
					prov := setproviders.FindDisplayProvider(a.App, providerID)
					if prov == nil {
						return
					}
					setcatalog.BuildProviderModelsSection(a.App, a.host.catalogHost(), *prov, m)
				})
			})
		})
	})
}

func (a *view) buildProviderHeading(providerID string, m locales.Messages) {
	controlCursor := theme.ControlCursor()

	st := &a.Settings.SettingsModels
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	initProv := setproviders.FindDisplayProvider(a.App, providerID)
	if initProv == nil {
		return
	}

	enabledSig := ui.NewSignal(initProv.Enabled)
	firstSync := true
	ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil && enabledSig.Peek() != cur.Enabled {
			enabledSig.Set(cur.Enabled)
		}
	})
	renamingMemo := ui.NewMemo(func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		return st.Renaming
	})

	ui.Row().Key("provider-heading-"+providerID).Style(
		s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space12), s.GapY(theme.Space8), s.Align(s.Center),
	).Children(func() {
		ui.DynamicOn(func() providerAvatarKey {
			_ = a.Signals.Watch(kit.DomainSettings)
			if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
				return providerAvatarKey{name: cur.Name, enabled: cur.Enabled}
			}
			return providerAvatarKey{}
		}, func(ak providerAvatarKey) {
			buildProviderAvatar(ak.name, 36, !ak.enabled)
		})

		ui.Column().Style(s.Grow(1), s.Basis(160), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(theme.Space2)).Children(func() {
			ui.Show(renamingMemo, func() {
				nameSig := ui.NewSignal(st.DraftName)
				commit := func() {
					st.Renaming = false
					next := strings.TrimSpace(nameSig.Peek())
					st.DraftName = next
					cur := setproviders.FindDisplayProvider(a.App, providerID)
					curName := ""
					if cur != nil {
						curName = cur.Name
					}
					if next != "" && next != curName {
						setproviders.UpdateProvider(a.App, a.host.Providers, providerID, func(cfg *llm.ProviderConfig) { cfg.Name = next })
					} else {
						st.DraftName = curName
						a.Signals.Notify(kit.DomainSettings)
					}
				}
				ti := ui.TextInputBase(nameSig).
					OnChange(func() { st.DraftName = nameSig.Peek() }).
					OnSubmit(commit).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							st.Renaming = false
							if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
								st.DraftName = cur.Name
							}
							a.Signals.Notify(kit.DomainSettings)
							return true
						}
						return false
					})
				ti.Key("provider-rename-input-"+providerID).
					Style(
						s.Width(s.Fill), s.MinWidth(0), s.Padding(theme.Space2, 0),
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink),
					).
					Label(m.ProviderRename()).Ref(&st.RenameH).AutoFocus()
			}, func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center)).Children(func() {
					nameBtn := ui.ButtonBase().Key("provider-name-btn-"+providerID).Style(
						s.Padding(2, 6, 2, 0),
						s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Overflow(s.Clip),
						s.Justify(s.Start), s.Cursor(controlCursor), s.Background(s.Transparent),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
						}),
					).Label(m.ProviderRename()).Tooltip(m.ProviderRename())
					nameBtn.Children(func() {
						ui.Text(func() string {
							_ = a.Signals.Watch(kit.DomainSettings)
							if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
								return cur.Name
							}
							return ""
						}).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					})
					nameBtn.OnClick(func() {
						if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
							st.DraftName = cur.Name
						}
						st.Renaming = true
						a.Signals.Notify(kit.DomainSettings)
					})
				})
			})
			ui.Text(func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
					return m.ProviderSummary(llm.APIFormatLabel(cur.API), len(cur.Models))
				}
				return ""
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true))
		})

		kit.SettingsSwitch("provider-enable-"+providerID, m.ProviderEnable(), enabledSig, func(on bool) {
			setproviders.UpdateProvider(a.App, a.host.Providers, providerID, func(cfg *llm.ProviderConfig) { cfg.Enabled = on })
		})

		ui.Row().Style(s.NoShrink(true), s.Gap(theme.Space2), s.Align(s.Center)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:      "provider-rename-icon-" + providerID,
				Icon:     icons.Pencil,
				Label:    func() string { return m.ProviderRename() },
				Size:     theme.HeightMD,
				IconSize: 14,
				Tone:     action.IconToneGhost,
				OnClick: func() {
					if cur := setproviders.FindDisplayProvider(a.App, providerID); cur != nil {
						st.DraftName = cur.Name
					}
					st.Renaming = true
					a.Signals.Notify(kit.DomainSettings)
				},
			})
			action.IconButton(action.IconSpec{
				Key:      "provider-delete-icon-" + providerID,
				Icon:     icons.Trash2,
				Label:    func() string { return m.ProviderDelete() },
				Size:     theme.HeightMD,
				IconSize: 14,
				Tone:     action.IconToneDangerHover,
				Disabled: func() bool {
					_ = a.Signals.Watch(kit.DomainSettings)
					cur := setproviders.FindDisplayProvider(a.App, providerID)
					return cur != nil && cur.Route == llm.ProviderRouteChatGPTPlan && setproviders.ChatGPTBusy(a.App)
				},
				OnClick: func() {
					cur := setproviders.FindDisplayProvider(a.App, providerID)
					if cur == nil {
						return
					}
					st.DeleteProviderConf = &state.ProviderDeleteConfirmState{
						ProviderID:   cur.ID,
						ProviderName: cur.Name,
						ModelCount:   len(cur.Models),
					}
					a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				},
			})
		})
	})
}
