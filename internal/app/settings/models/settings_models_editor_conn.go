// settings_models_editor_conn.go 渲染 LLM API 供应商连接配置卡片（Base URL、API 格式、API Key 与测速）。
package models

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type providerTestSnap struct {
	testing   bool
	hasRes    bool
	resOK     bool
	latencyMs int64
	message   string
}

func (s providerTestSnap) result() llm.ProviderTestResult {
	return llm.ProviderTestResult{OK: s.resOK, LatencyMs: s.latencyMs, Message: s.message}
}

func (a *view) readProviderTestSnap(providerID string) providerTestSnap {
	st := &a.app.Settings.SettingsModels
	res, hasRes := st.ProviderTestResults[providerID]
	return providerTestSnap{
		testing:   st.TestingProviders[providerID],
		hasRes:    hasRes,
		resOK:     res.OK,
		latencyMs: res.LatencyMs,
		message:   res.Message,
	}
}

type readOnlyConnSnap struct {
	managedBy string
	baseURL   string
	api       llm.APIFormat
	busy      bool
	test      providerTestSnap
}

func (a *view) buildProviderConnectionCard(providerID string, m locales.Messages) {
	prov := setproviders.FindDisplayProvider(a.app, providerID)
	if prov == nil {
		return
	}
	st := &a.app.Settings.SettingsModels
	r := theme.Reader()
	if prov.ReadOnlyConnection {
		ui.DynamicOn(func() readOnlyConnSnap {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			cur := setproviders.FindDisplayProvider(a.app, providerID)
			if cur == nil {
				return readOnlyConnSnap{}
			}
			return readOnlyConnSnap{
				managedBy: cur.ManagedBy,
				baseURL:   cur.BaseURL,
				api:       cur.API,
				busy:      setproviders.ManagedProviderBusy(a.app, cur.ID),
				test:      a.readProviderTestSnap(cur.ID),
			}
		}, func(snap readOnlyConnSnap) {
			cur := setproviders.FindDisplayProvider(a.app, providerID)
			if cur == nil {
				return
			}
			setproviders.BuildReadOnlyProviderConnectionCard(a.app, a.host.Providers, *cur, snap.test.testing, snap.test.hasRes, snap.test.result(), m)
		})
		return
	}

	urlSig := ui.NewSignal(st.DraftBaseURL)
	apiSig := ui.NewSignal(apiFormatIndex(prov.API, 1))
	keySig := ui.NewSignal(st.DraftAPIKey)
	showKeySig := ui.NewSignal(st.ShowAPIKey)
	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if cur := setproviders.FindDisplayProvider(a.app, providerID); cur != nil {
			if idx := apiFormatIndex(cur.API, 1); apiSig.Peek() != idx {
				apiSig.Set(idx)
			}
		}
		if st.DraftForID == providerID && (!st.UrlH.Valid() || !ui.Untrack(st.UrlH.Focused)) {
			if urlSig.Peek() != st.DraftBaseURL {
				urlSig.Set(st.DraftBaseURL)
			}
		}
		if st.DraftForID == providerID && (!st.KeyH.Valid() || !ui.Untrack(st.KeyH.Focused)) {
			if keySig.Peek() != st.DraftAPIKey {
				keySig.Set(st.DraftAPIKey)
			}
		}
		if showKeySig.Peek() != st.ShowAPIKey {
			showKeySig.Set(st.ShowAPIKey)
		}
	})

	keyEmpty := ui.NewMemo(func() bool { return keySig.Get() == "" })
	hasDraftKey := ui.NewMemo(func() bool { return strings.TrimSpace(keySig.Get()) != "" })
	hasSavedKey := ui.NewMemo(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		cur := setproviders.FindDisplayProvider(a.app, providerID)
		return cur != nil && (cur.HasKey || cur.APIKey != "")
	})
	testSnap := ui.NewMemo(func() providerTestSnap {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.readProviderTestSnap(providerID)
	})

	kit.SettingsSectionBlock(m.ProviderConnectionSection(), func() {
		kit.BuildProviderFieldRow("Base URL", "", func() {
			box, in := form.TextField(form.TextFieldSpec{
				BoxKey:      "provider-url-box-" + providerID,
				InputKey:    "provider-url-input-" + providerID,
				Value:       urlSig,
				Label:       func() string { return "Base URL" },
				Placeholder: func() string { return "https://api.example.com/v1" },
				Height:      theme.HeightForm,
				FontSize:    theme.FontControl,
				Ref:         &st.UrlH,
				OnChange: func(v string) {
					st.DraftBaseURL = v
					next := strings.TrimSpace(v)
					if next != "" && llm.IsValidHTTPURL(next) {
						cur := setproviders.FindDisplayProvider(a.app, providerID)
						if cur != nil && next != cur.BaseURL {
							setproviders.UpdateProvider(a.app, a.host.Providers, providerID, func(cfg *llm.ProviderConfig) { cfg.BaseURL = next })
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
					anim.PlumeSegmented("provider-api-"+providerID, apiSig, providerAPIFormatLabels, compactSeg, func(idx int) {
						nextAPI := providerAPIFormats[idx]
						setproviders.UpdateProvider(a.app, a.host.Providers, providerID, func(cfg *llm.ProviderConfig) { cfg.API = nextAPI })
					})
				})
			})
		})

		kit.BuildProviderFieldRow("API Key", "", func() {
			commitKey := func() {
				nextKey := strings.TrimSpace(keySig.Peek())
				if nextKey != "" {
					setproviders.UpdateProvider(a.app, a.host.Providers, providerID, func(cfg *llm.ProviderConfig) { cfg.APIKey = nextKey })
					st.DraftAPIKey = ""
					st.ShowAPIKey = false
					keySig.Set("")
					showKeySig.Set(false)
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space8), s.GapY(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Row().Key("provider-key-field-group-"+providerID).Style(
					s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(theme.Space8), s.Align(s.Center),
				).Children(func() {
					ui.Row().Key("provider-key-wrap-"+providerID).Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						buildPasswordTextField(passwordFieldSpec{
							boxKey:   "provider-key-box-" + providerID,
							inputKey: "provider-key-input-" + providerID,
							label:    "API Key",
							placeholder: func() string {
								if hasSavedKey.Get() {
									return m.ProviderKeySavedPlaceholder()
								}
								return "sk-…"
							},
							value:     keySig,
							showPlain: showKeySig,
							ref:       &st.KeyH,
							onChange:  func(v string) { st.DraftAPIKey = v },
							onSubmit:  commitKey,
							onTextKey: func(k ui.TextKey) bool {
								if k.Mods == 0 && k.Key == ui.KeyEscape {
									st.DraftAPIKey = ""
									st.ShowAPIKey = false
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
						Key:  "provider-key-eye-" + providerID,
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

				ui.Row().Key("provider-key-actions-"+providerID).Style(
					s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center), s.NoShrink(true), s.MaxWidth(s.Percent(100)),
				).Children(func() {
					ui.DynamicOn(func() uint8 {
						if hasDraftKey.Get() {
							return 1
						}
						if hasSavedKey.Get() {
							return 2
						}
						return 0
					}, func(mode uint8) {
						switch mode {
						case 1:
							action.Button(action.ButtonSpec{
								Key:     "provider-key-save-" + providerID,
								Label:   func() string { return m.CommonSave() },
								Icon:    icons.Check,
								Tone:    action.TonePrimary,
								Size:    action.SizeLG,
								OnClick: commitKey,
							})
						case 2:
							action.IconButton(action.IconSpec{
								Key:      "provider-key-clear-" + providerID,
								Icon:     icons.Trash2,
								Label:    func() string { return m.ProviderClearKey() },
								Tooltip:  func() string { return m.ProviderClearKey() },
								Size:     theme.HeightForm,
								IconSize: 14,
								Tone:     action.IconToneDangerHover,
								OnClick:  func() { setproviders.ClearProviderAPIKey(a.app, a.host.Providers, providerID) },
							})
						}
					})
					ui.DynamicOn(testSnap.Get, func(ts providerTestSnap) {
						setproviders.BuildProviderTestButton(a.app, a.host.Providers, providerID, ts.testing, ts.hasRes, ts.result(), m, func() {
							if strings.TrimSpace(keySig.Peek()) != "" {
								commitKey()
							}
						})
					})
				})
			})
		})

		ui.DynamicOn(testSnap.Get, func(ts providerTestSnap) {
			setproviders.BuildProviderTestFeedback(a.app, providerID, ts.testing, ts.hasRes, ts.result(), m)
		})
	})
}
