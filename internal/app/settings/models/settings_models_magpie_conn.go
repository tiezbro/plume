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
	st := &a.app.Settings.SettingsModels
	provID := setproviders.MagpieVirtualProviderID
	r := theme.Reader()
	initialAPI := llm.APIAnthropicMessages
	if cur := setproviders.FindDisplayProvider(a.app, provID); cur != nil {
		initialAPI = cur.API
	}
	urlSig := ui.NewSignal(st.DraftBaseURL)
	apiSig := ui.NewSignal(apiFormatIndex(initialAPI, 2))
	keySig := ui.NewSignal(st.DraftAPIKey)
	showKeySig := ui.NewSignal(st.ShowAPIKey)

	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if cur := setproviders.FindDisplayProvider(a.app, provID); cur != nil {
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
		_ = a.app.Signals.Watch(kit.DomainSettings)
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
						if next != a.app.Gateway.BaseURL {
							a.updateMagpieGateway(func(gw *magpie.Gateway) { gw.BaseURL = next })
						} else if st.SaveError != "" {
							st.SaveError = ""
							a.app.Signals.Notify(kit.DomainSettings)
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
								_ = a.app.Signals.Watch(kit.DomainSettings)
								if strings.TrimSpace(a.app.Gateway.APIKey) == "" {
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
						setproviders.BuildProviderTestButton(a.app, a.host.Providers, provID, ts.testing, ts.hasRes, ts.result(), m, func() {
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
						OnClick: func() { setproviders.DisconnectMagpie(a.app, a.host.Providers) },
					})
				})
			})
		})

		ui.DynamicOn(testSnap.Get, func(ts providerTestSnap) {
			setproviders.BuildProviderTestFeedback(a.app, provID, ts.testing, ts.hasRes, ts.result(), m)
		})
	})
}

func (a *view) applyMagpieGatewayUpdate(next magpie.Gateway) {
	next.Connected = true
	a.app.Gateway = next
	a.app.GatewayError = ""
	a.app.Settings.SettingsModels.SaveError = ""
	setproviders.RebuildModels(a.app, a.host.Providers)
	a.app.Signals.Notify(kit.DomainSettings)
}

func (a *view) updateMagpieGateway(mutate func(*magpie.Gateway)) {
	if !a.app.Gateway.Connected {
		return
	}
	prev := a.app.Gateway
	next := prev
	next.Models = append([]magpie.Model(nil), a.app.Gateway.Models...)
	if mutate != nil {
		mutate(&next)
	}
	if a.app.DataDir != "" {
		if err := magpie.Write(a.app.DataDir, next); err != nil {
			a.app.Settings.SettingsModels.SaveError = err.Error()
			a.app.Signals.Notify(kit.DomainSettings)
			return
		}
	}
	if next.BaseURL != prev.BaseURL || next.API != prev.API || next.APIKey != prev.APIKey {
		setproviders.ClearProviderTestResult(a.app, a.host.Providers, setproviders.MagpieVirtualProviderID)
	}
	a.applyMagpieGatewayUpdate(next)
}

func (a *view) saveMagpieModel(next llm.ProviderModel, origModelID string) string {
	if !a.app.Gateway.Connected {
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
	for _, m := range a.app.Gateway.Models {
		if m.ID == id && m.ID != orig {
			return fmt.Sprintf("模型 %q 已存在。", id)
		}
	}

	nextGW := a.app.Gateway
	models := make([]magpie.Model, 0, len(a.app.Gateway.Models)+1)
	replaced := false
	entry := magpie.Model{ID: id, Name: name, Context: next.ContextWindow}
	for _, m := range a.app.Gateway.Models {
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
	if a.app.DataDir != "" {
		if err := magpie.Write(a.app.DataDir, nextGW); err != nil {
			return err.Error()
		}
	}
	if orig != "" && orig != id {
		oldFull := setproviders.MagpieVirtualProviderID + "/" + orig
		newFull := setproviders.MagpieVirtualProviderID + "/" + id
		changedPref := false
		if a.app.Prefs.Model == oldFull {
			a.app.Prefs.Model, changedPref = newFull, true
		}
		if a.app.Prefs.ImageModel == oldFull {
			a.app.Prefs.ImageModel, changedPref = newFull, true
		}
		if changedPref {
			a.app.SavePreferences()
		}
	}
	a.applyMagpieGatewayUpdate(nextGW)
	return ""
}

func (a *view) deleteMagpieModels(modelIDs []string) {
	if !a.app.Gateway.Connected || len(modelIDs) == 0 {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	nextGW := a.app.Gateway
	kept := make([]magpie.Model, 0, len(a.app.Gateway.Models))
	for _, m := range a.app.Gateway.Models {
		if !drop[m.ID] {
			kept = append(kept, m)
		}
	}
	nextGW.Models = kept
	if drop[nextGW.DefaultModel] {
		nextGW.DefaultModel = ""
	}
	if a.app.DataDir != "" {
		if err := magpie.Write(a.app.DataDir, nextGW); err != nil {
			a.app.Settings.SettingsModels.SaveError = err.Error()
			a.app.Signals.Notify(kit.DomainSettings)
			return
		}
	}
	a.applyMagpieGatewayUpdate(nextGW)
}
