// settings_models_dialogs.go 汇总模型设置页的浮层入口，并渲染添加供应商弹窗与删除/导出确认。
package models

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setcatalog "plume/internal/app/settings/catalog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildSettingsModelsOverlays() {
	c := ui.Current()
	type overlayKey struct {
		on  bool
		loc string
	}
	active := ui.NewMemo(func() overlayKey {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return overlayKey{
			on:  a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecModels,
			loc: c.Locale(),
		}
	})
	ui.DynamicOn(active.Get, func(k overlayKey) {
		if !k.on {
			return
		}
		m := locales.In(k.loc)
		a.buildSettingsModelsPopovers(m)
		a.buildProviderAddDialog(m)
		a.buildModelEditorDialog(m)
		setcatalog.BuildFetchModelsDialog(a.app, a.host.catalogHost(), m)
		setcatalog.BuildProviderImportDialog(a.app, a.host.catalogHost(), m)
		a.buildSettingsModelsConfirmDialogs(m)
	})
}

func (a *view) buildProviderAddDialog(m locales.Messages) {
	ui.DynamicOn(func() *state.ProviderAddModalState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsModels.AddModal
	}, func(d *state.ProviderAddModalState) {
		if d == nil {
			return
		}
		a.buildProviderAddDialogBody(d, m)
	})
}

func (a *view) buildProviderAddDialogBody(d *state.ProviderAddModalState, m locales.Messages) {
	closeModal := func() {
		a.app.Settings.SettingsModels.AddModal = nil
		a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	nameSig := ui.NewSignal(d.Name)
	urlSig := ui.NewSignal(d.BaseURL)
	keySig := ui.NewSignal(d.ApiKey)
	showKeySig := ui.NewSignal(d.ShowKey)
	apiSig := ui.NewSignal(apiFormatIndex(d.Api, 1))
	autoFetchSig := ui.NewSignal(d.AutoFetch)
	errSig := ui.NewSignal(d.ErrText)

	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if nameSig.Peek() != d.Name {
			nameSig.Set(d.Name)
		}
		if urlSig.Peek() != d.BaseURL {
			urlSig.Set(d.BaseURL)
		}
		if keySig.Peek() != d.ApiKey {
			keySig.Set(d.ApiKey)
		}
		if showKeySig.Peek() != d.ShowKey {
			showKeySig.Set(d.ShowKey)
		}
		if idx := apiFormatIndex(d.Api, 1); apiSig.Peek() != idx {
			apiSig.Set(idx)
		}
		if autoFetchSig.Peek() != d.AutoFetch {
			autoFetchSig.Set(d.AutoFetch)
		}
		if errSig.Peek() != d.ErrText {
			errSig.Set(d.ErrText)
		}
	})

	badURLMemo := ui.NewMemo(func() bool {
		t := strings.TrimSpace(urlSig.Get())
		return t != "" && !llm.IsValidHTTPURL(t)
	})
	readyMemo := ui.NewMemo(func() bool {
		return strings.TrimSpace(nameSig.Get()) != "" && strings.TrimSpace(urlSig.Get()) != "" && !badURLMemo.Get()
	})

	submit := func() {
		name := nameSig.Peek()
		baseURL := urlSig.Peek()
		trimmedURL := strings.TrimSpace(baseURL)
		if strings.TrimSpace(name) == "" || trimmedURL == "" || !llm.IsValidHTTPURL(trimmedURL) {
			return
		}
		if err := setproviders.AddProvider(a.app, a.host.Providers, name, baseURL, d.Api, keySig.Peek(), d.AutoFetch); err != nil {
			d.ErrText = err.Error()
			errSig.Set(d.ErrText)
			return
		}
		closeModal()
	}

	winSize := ui.Current().Size()
	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "provider-add-dialog",
		Label:     func() string { return m.ProviderAddTitle() },
		Width:     520,
		EstHeight: 440,
		OnClose:   closeModal,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space16)).Children(func() {
				ui.Text(m.ProviderAddTitle()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))

				ui.DynamicOn(errSig.Get, func(errMsg string) {
					if errMsg == "" {
						return
					}
					feedback.Banner(feedback.BannerSpec{
						Key:    "provider-add-err",
						Tone:   feedback.BannerDanger,
						Icon:   icons.CircleAlert,
						Detail: func() string { return errMsg },
					})
				})

				form.Field(form.FieldSpec{Key: "padd-name-f", Label: m.ProviderAddName(), Required: true}, func() {
					form.TextField(form.TextFieldSpec{
						BoxKey:      "padd-name-box",
						InputKey:    "padd-name-in",
						Value:       nameSig,
						Label:       func() string { return m.ProviderAddName() },
						Placeholder: func() string { return m.ProviderAddNamePlaceholder() },
						Height:      theme.HeightForm,
						AutoFocus:   true,
						Ref:         &d.NameH,
						OnChange:    func(v string) { d.Name = v },
						OnSubmit:    submit,
					})
				})

				form.Field(form.FieldSpec{Key: "padd-api-f", Label: m.ProviderApiFormat()}, func() {
					ui.DynamicOn(func() bool {
						w := winSize.Get().Width
						return w > 0 && w < 460
					}, func(compactSeg bool) {
						ui.Row().Style(s.Align(s.Center)).Children(func() {
							anim.PlumeSegmented("padd-api-seg", apiSig, providerAPIFormatLabels, compactSeg, func(idx int) {
								d.Api = providerAPIFormats[idx]
							})
						})
					})
				})

				form.Field(form.FieldSpec{
					Key:      "padd-url-f",
					Label:    "Base URL",
					Required: true,
					Error: func() string {
						if badURLMemo.Get() {
							return m.ProviderAddUrlInvalid()
						}
						return ""
					},
				}, func() {
					box, in := form.TextField(form.TextFieldSpec{
						BoxKey:      "padd-url-box",
						InputKey:    "padd-url-in",
						Value:       urlSig,
						Label:       func() string { return "Base URL" },
						Placeholder: func() string { return "https://api.example.com/v1" },
						Height:      theme.HeightForm,
						Ref:         &d.UrlH,
						OnChange:    func(v string) { d.BaseURL = v },
						OnSubmit:    submit,
					})
					box.Style(s.Dynamic(func() s.Attr {
						if badURLMemo.Get() {
							return s.BorderColor(r.Get().Danger)
						}
						return s.Of()
					}))
					in.Style(s.Font("monospace"))
				})

				form.Field(form.FieldSpec{Key: "padd-key-f", Label: "API Key", Hint: m.ProviderAddKeyHint()}, func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							buildPasswordTextField(passwordFieldSpec{
								boxKey:      "padd-key-box",
								inputKey:    "padd-key-in",
								label:       "API Key",
								placeholder: func() string { return "sk-…" },
								value:       keySig,
								showPlain:   showKeySig,
								ref:         &d.KeyH,
								onChange:    func(v string) { d.ApiKey = v },
								onSubmit:    submit,
							})
						})
						action.IconButton(action.IconSpec{
							Key:  "padd-key-eye",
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
							OnClick: func() {
								next := !showKeySig.Peek()
								d.ShowKey = next
								showKeySig.Set(next)
							},
						})
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
						ui.Text(m.ProviderAddAutoFetch()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
						ui.Text(m.ProviderAddAutoFetchDetail()).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
					})
					kit.SettingsSwitch("padd-autofetch", m.ProviderAddAutoFetch(), autoFetchSig, func(on bool) {
						d.AutoFetch = on
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					overlay.DialogActionButton("padd-cancel", m.CommonCancel(), overlay.DialogToneSecondary, false, closeModal)
					ui.DynamicOn(readyMemo.Get, func(ready bool) {
						overlay.DialogActionButton("padd-submit", m.ModelSettingsAddProvider(), overlay.DialogTonePrimary, !ready, submit)
					})
				})
			})
		},
	})
}

func (a *view) buildSettingsModelsConfirmDialogs(m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	r := theme.Reader()
	ui.DynamicOn(func() *state.ProviderDeleteConfirmState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.DeleteProviderConf
	}, func(conf *state.ProviderDeleteConfirmState) {
		if conf == nil {
			return
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:    "provider-delete-confirm",
			Icon:         icons.TriangleAlert,
			Title:        m.ProviderDeleteConfirm(conf.ProviderName),
			Detail:       m.ProviderDeleteDetail(conf.ModelCount),
			CancelKey:    "pdel-cancel",
			CancelLabel:  func() string { return m.CommonCancel() },
			ConfirmKey:   "pdel-ok",
			ConfirmLabel: m.CommonDelete(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel: func() {
				st.DeleteProviderConf = nil
				a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			},
			OnConfirm: func() {
				id := conf.ProviderID
				st.DeleteProviderConf = nil
				setproviders.DeleteProvider(a.app, a.host.Providers, id)
				a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			},
		})
	})
	ui.DynamicOn(func() *state.ModelDeleteConfirmState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.DeleteModelsConf
	}, func(conf *state.ModelDeleteConfirmState) {
		if conf == nil {
			return
		}
		title := m.ProviderModelsDeleteManyConfirm(len(conf.ModelIDs))
		if len(conf.ModelIDs) == 1 {
			title = m.ProviderModelsDeleteConfirm(conf.ModelIDs[0])
		}
		// 删掉的若有当前默认模型，先说清楚之后要另选一个。
		detail := ""
		if active, ok := a.app.ActiveModel(); ok {
			for _, id := range conf.ModelIDs {
				if active.Id != conf.ProviderID+"/"+id {
					continue
				}
				detail = m.ProviderModelsDeleteManyDefaultDetail()
				if len(conf.ModelIDs) == 1 {
					detail = m.ProviderModelsDeleteDefaultDetail()
				}
			}
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:    "models-delete-confirm",
			Icon:         icons.TriangleAlert,
			Title:        title,
			Detail:       detail,
			CancelKey:    "mdel-cancel",
			CancelLabel:  func() string { return m.CommonCancel() },
			ConfirmKey:   "mdel-ok",
			ConfirmLabel: m.CommonDelete(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel: func() {
				st.DeleteModelsConf = nil
				a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			},
			OnConfirm: func() {
				pid, ids := conf.ProviderID, conf.ModelIDs
				st.DeleteModelsConf = nil
				st.SelectingModels = false
				st.SelectedModels = nil
				if pid == setproviders.MagpieVirtualProviderID {
					a.deleteMagpieModels(ids)
				} else {
					setproviders.DeleteProviderModels(a.app, a.host.Providers, pid, ids)
				}
				a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			},
		})
	})
	ui.DynamicOn(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.ExportConfirm
	}, func(open bool) {
		if !open {
			return
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			DialogKey:    "providers-export-confirm",
			Icon:         icons.TriangleAlert,
			IconColor:    r.Peek().Warning,
			Title:        m.ProviderTransferExportConfirm(),
			Detail:       m.ProviderTransferExportDetail(),
			CancelKey:    "pexp-cancel",
			CancelLabel:  func() string { return m.CommonCancel() },
			ConfirmKey:   "pexp-ok",
			ConfirmLabel: m.ProviderTransferExportAction(),
			ConfirmTone:  overlay.DialogTonePrimary,
			OnCancel: func() {
				st.ExportConfirm = false
				a.app.Signals.Notify(kit.DomainOverlays)
			},
			OnConfirm: func() {
				st.ExportConfirm = false
				a.app.Signals.Notify(kit.DomainOverlays)
				setproviders.ExportProvidersFile(a.app)
			},
		})
	})
}
