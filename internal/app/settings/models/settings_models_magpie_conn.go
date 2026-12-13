// settings_models_magpie_conn.go 渲染 Magpie 网关连接卡片并处理凭据原子写回。
package models

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildMagpieConnectionCard(m locales.Messages) {
	st := &a.settings.SettingsModels
	provID := setproviders.MagpieVirtualProviderID
	r := theme.Reader()
	initialAPI := llm.APIAnthropicMessages
	if cur := a.findDisplayProvider(provID); cur != nil {
		initialAPI = cur.API
	}
	urlSig := ui.NewSignal(st.DraftBaseURL)
	apiSig := ui.NewSignal(apiFormatIndex(initialAPI, 2))
	keySig := ui.NewSignal(st.DraftAPIKey)
	showKeySig := ui.NewSignal(st.ShowAPIKey)

	firstSync := true
	ui.Watch(func() uint64 { return a.signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if cur := a.findDisplayProvider(provID); cur != nil {
			if idx := apiFormatIndex(cur.API, 2); apiSig.Peek() != idx {
				apiSig.Set(idx)
			}
		}
		if st.DraftForID == provID && (!st.UrlH.Valid() || !ui.Untrack(st.UrlH.Focused)) {
			if urlSig.Peek() != st.DraftBaseURL {
				urlSig.Set(st.DraftBaseURL)
			}
		}
	})

	keyEmpty := ui.NewMemo(func() bool { return keySig.Get() == "" })
	hasDraftKey := ui.NewMemo(func() bool { return strings.TrimSpace(keySig.Get()) != "" })
	testSnap := ui.NewMemo(func() providerTestSnap {
		_ = a.signals.Watch(kit.DomainSettings)
		return a.readProviderTestSnap(provID)
	})

	kit.SettingsSectionBlock(m.ProviderConnectionSection(), func() {
		kit.BuildProviderFieldRow("Base URL", "", func() {
			box, in := form.TextField(form.TextFieldSpec{
				BoxKey:      "magpie-url-box",
				InputKey:    "magpie-url-input",
				Value:       urlSig,
				Label:       func() string { return "Base URL" },
				Placeholder: func() string { return "http://127.0.0.1:4321" },
				Height:      theme.HeightForm,
				FontSize:    theme.FontControl,
				Ref:         &st.UrlH,
				OnChange: func(v string) {
					st.DraftBaseURL = v
					next := strings.TrimSpace(v)
					if next != "" && llm.IsValidHTTPURL(next) {
						if next != a.gateway.BaseURL {
							a.updateMagpieGateway(func(gw *magpie.Gateway) { gw.BaseURL = next })
						} else if st.SaveError != "" {
							st.SaveError = ""
							a.signals.Notify(kit.DomainSettings)
						}
					}
				},
			})
			box.Style(s.Dynamic(func() s.Attr {
				t := strings.TrimSpace(urlSig.Get())
				if t != "" && !llm.IsValidHTTPURL(t) {
					return s.BorderColor(r.Get().Danger)
				}
				return s.Of()
			}))
			in.Style(s.Font("monospace"))
		})

		winSize := ui.Current().Size()
		kit.BuildProviderFieldRow(m.ProviderApiFormat(), "", func() {
			ui.DynamicOn(func() bool {
				_, detailW, _ := kit.SettingsModelsLayoutWidths(winSize.Get().Width)
				return detailW < 440
			}, func(compactSeg bool) {
				ui.Row().Style(s.Align(s.Center)).Children(func() {
					anim.PlumeSegmented("magpie-api-format", apiSig, providerAPIFormatLabels, compactSeg, func(idx int) {
						a.updateMagpieGateway(func(gw *magpie.Gateway) { gw.API = string(providerAPIFormats[idx]) })
					})
				})
			})
		})

		kit.BuildProviderFieldRow("API Key", "", func() {
			commitKey := func() {
				nextKey := strings.TrimSpace(keySig.Peek())
				if nextKey != "" {
					a.updateMagpieGateway(func(gw *magpie.Gateway) { gw.APIKey = nextKey })
					st.DraftAPIKey = ""
					st.ShowAPIKey = false
					keySig.Set("")
					showKeySig.Set(false)
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space8), s.GapY(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Row().Key("magpie-key-field-group").Style(
					s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(theme.Space8), s.Align(s.Center),
				).Children(func() {
					ui.Row().Key("magpie-key-wrap").Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						buildPasswordTextField(passwordFieldSpec{
							boxKey: "magpie-key-box", inputKey: "magpie-key-input", label: "API Key",
							placeholder: func() string {
								_ = a.signals.Watch(kit.DomainSettings)
								if strings.TrimSpace(a.gateway.APIKey) == "" {
									return "sk-…"
								}
								return m.ProviderKeySavedPlaceholder()
							},
							value: keySig, showPlain: showKeySig, ref: &st.KeyH,
							onChange: func(v string) { st.DraftAPIKey = v },
							onSubmit: commitKey,
							onTextKey: func(k ui.TextKey) bool {
								if k.Mods == 0 && k.Key == ui.KeyEscape {
									st.DraftAPIKey, st.ShowAPIKey = "", false
									keySig.Set("")
									showKeySig.Set(false)
									k.SetText("")
									return true
								}
								return false
							},
						})
					})
					action.IconButton(action.IconSpec{
						Key:  "magpie-key-eye",
						Icon: icons.Eye,
						Label: func() string {
							if showKeySig.Get() {
								return m.ProviderHideKey()
							}
							return m.ProviderShowKey()
						},
						Size:     theme.HeightForm,
						IconSize: 14,
						Tone:     action.IconToneActiveAccent,
						Active:   showKeySig.Get,
						Disabled: keyEmpty.Get,
						OnClick: func() {
							next := !showKeySig.Peek()
							st.ShowAPIKey = next
							showKeySig.Set(next)
						},
					})
				})
				ui.Row().Key("magpie-key-actions").Style(
					s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center), s.NoShrink(true), s.MaxWidth(s.Percent(100)),
				).Children(func() {
					ui.Show(hasDraftKey, func() {
						action.Button(action.ButtonSpec{
							Key:     "magpie-key-save",
							Label:   func() string { return m.CommonSave() },
							Icon:    icons.Check,
							Tone:    action.TonePrimary,
							Size:    action.SizeLG,
							OnClick: commitKey,
						})
					})
					ui.DynamicOn(testSnap.Get, func(ts providerTestSnap) {
						a.buildProviderTestButton(provID, ts.testing, ts.hasRes, ts.result(), m, func() {
							if strings.TrimSpace(keySig.Peek()) != "" {
								commitKey()
							}
						})
					})
					action.Button(action.ButtonSpec{
						Key:     "magpie-disconnect",
						Label:   func() string { return m.ProviderMagpieDisconnect() },
						Icon:    icons.Trash2,
						Tone:    action.ToneDangerOutline,
						Size:    action.SizeLG,
						OnClick: func() { a.disconnectMagpie() },
					})
				})
			})
		})

		ui.DynamicOn(testSnap.Get, func(ts providerTestSnap) {
			a.buildProviderTestFeedback(provID, ts.testing, ts.hasRes, ts.result(), m)
		})
	})
}

func (a *view) applyMagpieGatewayUpdate(next magpie.Gateway) {
	next.Connected = true
	*a.gateway = next
	*a.gatewayError = ""
	a.settings.SettingsModels.SaveError = ""
	a.rebuildModels()
	a.signals.Notify(kit.DomainSettings)
}

func (a *view) updateMagpieGateway(mutate func(*magpie.Gateway)) {
	if !a.gateway.Connected {
		return
	}
	prev := *a.gateway
	next := prev
	next.Models = append([]magpie.Model(nil), a.gateway.Models...)
	if mutate != nil {
		mutate(&next)
	}
	if a.dataDir != "" {
		if err := magpie.Write(a.dataDir, next); err != nil {
			a.settings.SettingsModels.SaveError = err.Error()
			a.signals.Notify(kit.DomainSettings)
			return
		}
	}
	if next.BaseURL != prev.BaseURL || next.API != prev.API || next.APIKey != prev.APIKey {
		a.clearProviderTestResult(setproviders.MagpieVirtualProviderID)
	}
	a.applyMagpieGatewayUpdate(next)
}

func (a *view) saveMagpieModel(next llm.ProviderModel, origModelID string) string {
	if !a.gateway.Connected {
		return locales.ProviderNotFound()
	}
	id := strings.TrimSpace(next.ModelID)
	if id == "" {
		return "模型 ID 不能为空。"
	}
	name := strings.TrimSpace(next.Name)
	if name == "" {
		name = id
	}
	orig := strings.TrimSpace(origModelID)
	for _, m := range a.gateway.Models {
		if m.ID == id && m.ID != orig {
			return fmt.Sprintf("模型 %q 已存在。", id)
		}
	}

	nextGW := *a.gateway
	models := make([]magpie.Model, 0, len(a.gateway.Models)+1)
	replaced := false
	entry := magpie.Model{ID: id, Name: name, Context: next.ContextWindow}
	for _, m := range a.gateway.Models {
		if orig != "" && m.ID == orig {
			models = append(models, entry)
			replaced = true
			continue
		}
		models = append(models, m)
	}
	if !replaced {
		models = append(models, entry)
	}
	nextGW.Models = models
	if orig != "" && orig != id && nextGW.DefaultModel == orig {
		nextGW.DefaultModel = id
	}
	if a.dataDir != "" {
		if err := magpie.Write(a.dataDir, nextGW); err != nil {
			return err.Error()
		}
	}
	if orig != "" && orig != id {
		oldFull := setproviders.MagpieVirtualProviderID + "/" + orig
		newFull := setproviders.MagpieVirtualProviderID + "/" + id
		changedPref := false
		if a.prefs.Model == oldFull {
			a.prefs.Model, changedPref = newFull, true
		}
		if a.prefs.ImageModel == oldFull {
			a.prefs.ImageModel, changedPref = newFull, true
		}
		if changedPref {
			a.savePreferences()
		}
	}
	a.applyMagpieGatewayUpdate(nextGW)
	return ""
}

func (a *view) deleteMagpieModels(modelIDs []string) {
	if !a.gateway.Connected || len(modelIDs) == 0 {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	nextGW := *a.gateway
	kept := make([]magpie.Model, 0, len(a.gateway.Models))
	for _, m := range a.gateway.Models {
		if !drop[m.ID] {
			kept = append(kept, m)
		}
	}
	nextGW.Models = kept
	if drop[nextGW.DefaultModel] {
		nextGW.DefaultModel = ""
	}
	if a.dataDir != "" {
		if err := magpie.Write(a.dataDir, nextGW); err != nil {
			a.settings.SettingsModels.SaveError = err.Error()
			a.signals.Notify(kit.DomainSettings)
			return
		}
	}
	a.applyMagpieGatewayUpdate(nextGW)
}
