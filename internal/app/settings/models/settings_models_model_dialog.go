// settings_models_model_dialog.go 渲染新建/编辑模型弹窗（对齐 Electron ModelEditor）：ID、显示名、上限、能力、价格，可从模型目录一次性填值。
package models

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setcatalog "plume/internal/app/settings/catalog"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildModelEditorDialog(m locales.Messages) {
	ui.DynamicOn(func() *state.ModelEditorModalState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsModels.ModelModal
	}, func(d *state.ModelEditorModalState) {
		if d == nil {
			return
		}
		a.buildModelEditorDialogBody(d, m)
	})
}

func (a *view) buildModelEditorDialogBody(d *state.ModelEditorModalState, m locales.Messages) {
	closeModal := func() {
		a.app.Settings.SettingsModels.ModelModal = nil
		a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	}
	ms := newModelEditorSignals(d)
	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		ms.syncFrom(d)
	})

	readPrices := func(peek bool) [4]string {
		var out [4]string
		for i := range ms.prices {
			if peek {
				out[i] = ms.prices[i].Peek()
			} else {
				out[i] = ms.prices[i].Get()
			}
		}
		return out
	}
	valMemo := ui.NewMemo(func() modelEditorValidation {
		return computeModelValidation(d, ms.id.Get(), ms.ctx.Get(), ms.out.Get(), ms.imageOut.Get(), readPrices(false))
	})

	submit := func() {
		v := computeModelValidation(d, ms.id.Peek(), ms.ctx.Peek(), ms.out.Peek(), ms.imageOut.Peek(), readPrices(true))
		if !v.ready {
			return
		}
		pricing := v.stored
		if pricing == nil && v.pricingComplete {
			pricing = &llm.ModelPricing{
				Input: *v.parsed[0], Output: *v.parsed[1],
				CacheRead: v.parsed[2], CacheWrite: v.parsed[3], Source: llm.PricingSourceManual,
			}
		}
		next := d.Base
		next.ModelID = v.trimmedID
		next.Name = strings.TrimSpace(ms.name.Peek())
		if v.ctxOK && v.outOK {
			next.ContextWindow = v.ctxVal
			next.MaxOutputTokens = v.outVal
		}
		next.SupportsThinking = ms.thinking.Peek()
		if next.SupportsThinking && len(d.ThinkingOptions) > 0 {
			next.ThinkingOptions = llm.EncodeThinkingOptions(d.ThinkingOptions)
		} else {
			next.ThinkingOptions = nil
		}
		next.SupportsImages = ms.images.Peek()
		next.SupportsTools = ms.tools.Peek()
		next.Pricing = pricing
		next.ImageOutput = nil
		if imageOut := ms.imageOut.Peek(); imageOut != llm.IsImageModelID(v.trimmedID) {
			on := imageOut
			next.ImageOutput = &on
		}
		next = llm.ApplyImageModelDefaults(next)
		var errMsg string
		if d.ProviderID == setproviders.MagpieVirtualProviderID {
			errMsg = a.saveMagpieModel(next, d.OrigModelID)
		} else {
			errMsg = setproviders.SaveProviderModel(a.app, a.host.Providers, d.ProviderID, next, d.OrigModelID)
		}
		if errMsg != "" {
			d.ErrText = errMsg
			ms.errText.Set(errMsg)
			return
		}
		closeModal()
	}

	title := m.ModelEditorAddTitle()
	if d.OrigModelID != "" {
		title = m.ModelEditorEditTitle()
	}
	isZeroPricedPlan := d.Route == llm.ProviderRouteChatGPTPlan
	scrollSt := kit.EnsureScroll(&d.BodyScroll)
	winSize := ui.Current().Size()
	winH := ui.Untrack(func() float32 { return winSize.Get().Height })
	maxScrollH := func() float32 {
		h := winSize.Get().Height
		if h <= 0 {
			return 420
		}
		return min(float32(560), max(float32(200), h*0.58))
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "model-editor-dialog",
		Label:     func() string { return title },
		Width:     560,
		EstHeight: min(winH-48, 680),
		OnClose:   closeModal,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space16)).Children(func() {
				ui.Text(title).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				ui.DynamicOn(ms.errText.Get, func(errMsg string) {
					if errMsg == "" {
						return
					}
					feedback.Banner(feedback.BannerSpec{
						Key:    "medit-err",
						Tone:   feedback.BannerDanger,
						Icon:   icons.CircleAlert,
						Detail: func() string { return errMsg },
					})
				})
				// 这是一张表单：正文在随窗口高度响应的上限里滚动，标题和按钮一直看得见。
				ui.Column().Style(s.Width(s.Fill), s.MaxHeight(maxScrollH), s.Overflow(s.Clip)).Children(func() {
					layout.NativeScroll("medit-body-scroll", scrollSt, layout.NativeScrollOptions{
						FitContent:      true,
						TopInset:        4,
						BottomInset:     func() float32 { return 4 },
						OnScrollElement: func(sc ui.Element) { sc.Style(s.MaxHeight(maxScrollH)) },
					}, func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space16), s.Padding(0, theme.Space2)).Children(func() {
							buildModelEditorIdentity(d, ms, submit, m)
							setcatalog.BuildModelCatalogFill(
								a.app,
								a.host.catalogHost(),
								d,
								func() string { return strings.TrimSpace(ms.id.Get()) },
								func() { ms.syncFrom(d) },
								m,
							)
							ui.Show(func() bool { return !ms.imageOut.Get() }, func() {
								buildModelEditorLimits(d, ms, valMemo, m)
							})
							kit.SettingsSectionBlock(m.ModelEditorCapabilities(), func() {
								buildCapSwitchRow("medit-cap-image-output", m.ModelCapImageOutput(), ms.imageOut, func(on bool) {
									d.ImageTouched = true
									d.ImageOutput = on
								})
								ui.Show(func() bool { return !ms.imageOut.Get() }, func() {
									buildCapSwitchRow("medit-cap-think", m.ModelCapThinking(), ms.thinking, func(on bool) {
										d.SupportsThinking = on
									})
									ui.Show(ms.thinking.Get, func() {
										buildModelThinkingLevels(d, ms.thinkingRev, m)
									})
								})
								buildCapSwitchRow("medit-cap-img", m.ModelCapImages(), ms.images, func(on bool) {
									d.SupportsImages = on
								})
								ui.Show(func() bool { return !ms.imageOut.Get() }, func() {
									buildCapSwitchRow("medit-cap-tools", m.ModelCapTools(), ms.tools, func(on bool) {
										d.SupportsTools = on
									})
								})
							})
							if isZeroPricedPlan {
								feedback.Banner(feedback.BannerSpec{
									Key:    "medit-subscription-pricing-lock",
									Tone:   feedback.BannerInfo,
									Icon:   icons.Info,
									Detail: func() string { return m.ProviderSubscriptionPricingLocked() },
								})
							} else {
								buildModelEditorPrices(d, ms, valMemo, m)
							}
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					overlay.DialogActionButton("medit-cancel", m.CommonCancel(), overlay.DialogToneSecondary, false, closeModal)
					ui.DynamicOn(func() bool { return valMemo.Get().ready }, func(ready bool) {
						overlay.DialogActionButton("medit-save", m.CommonSave(), overlay.DialogTonePrimary, !ready, submit)
					})
				})
			})
		},
	})
}

func buildModelEditorIdentity(d *state.ModelEditorModalState, ms *modelEditorSignals, submit func(), m locales.Messages) {
	form.Field(form.FieldSpec{Key: "medit-id-f", Label: m.ModelEditorModelId(), Hint: m.ModelEditorModelIdHint(), Required: true}, func() {
		_, in := form.TextField(form.TextFieldSpec{
			BoxKey:      "medit-id-box",
			InputKey:    "medit-id-in",
			Value:       ms.id,
			Label:       func() string { return m.ModelEditorModelId() },
			Placeholder: func() string { return "deepseek-v4-flash" },
			Height:      theme.HeightForm,
			AutoFocus:   true,
			Ref:         &d.IdH,
			OnChange: func(v string) {
				d.ModelID = v
				if v != d.LastModelID {
					if strings.TrimSpace(d.Name) == "" || d.Name == d.LastModelID {
						d.Name = v
						ms.name.Set(v)
					}
					if !d.ImageTouched {
						img := llm.IsImageModelID(v)
						d.ImageOutput = img
						ms.imageOut.Set(img)
					}
					d.LastModelID = v
				}
			},
			OnSubmit: submit,
		})
		in.Style(s.Font("monospace"))
	})
	form.Field(form.FieldSpec{Key: "medit-name-f", Label: m.ModelEditorDisplayName(), Hint: m.ModelEditorDisplayNameHint()}, func() {
		form.TextField(form.TextFieldSpec{
			BoxKey:      "medit-name-box",
			InputKey:    "medit-name-in",
			Value:       ms.name,
			Label:       func() string { return m.ModelEditorDisplayName() },
			Placeholder: func() string { return "DeepSeek V4 Flash" },
			Height:      theme.HeightForm,
			Ref:         &d.NameH,
			OnChange:    func(v string) { d.Name = v },
			OnSubmit:    submit,
		})
	})
}

func buildModelEditorLimits(d *state.ModelEditorModalState, ms *modelEditorSignals, valMemo *ui.Memo[modelEditorValidation], m locales.Messages) {
	r := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		limitField := func(key, label string, sig *ui.Signal[string], okFn func() bool, dst *string, ref *ui.Element) {
			ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				form.Field(form.FieldSpec{
					Key:   key + "-f",
					Label: label,
					Error: func() string {
						if !okFn() {
							return m.ModelEditorInvalidNumber()
						}
						return ""
					},
				}, func() {
					box, in := form.TextField(form.TextFieldSpec{
						BoxKey:   key + "-box",
						InputKey: key + "-in",
						Value:    sig,
						Label:    func() string { return label },
						Height:   theme.HeightForm,
						Ref:      ref,
						OnChange: func(v string) { *dst = v },
					})
					box.Style(s.Dynamic(func() s.Attr {
						if !okFn() {
							return s.BorderColor(r.Get().Danger)
						}
						return s.Of()
					}))
					in.Style(s.Font("monospace"))
				})
			})
		}
		limitField("medit-ctx", m.ModelEditorContextWindow(), ms.ctx, func() bool { return valMemo.Get().ctxOK }, &d.ContextWindow, &d.CtxH)
		limitField("medit-out", m.ModelEditorMaxOutput(), ms.out, func() bool { return valMemo.Get().outOK }, &d.MaxOutputTokens, &d.OutH)
	})
}

func buildModelEditorPrices(d *state.ModelEditorModalState, ms *modelEditorSignals, valMemo *ui.Memo[modelEditorValidation], m locales.Messages) {
	r := theme.Reader()
	labels := [4]string{m.ModelEditorInputPrice(), m.ModelEditorOutputPrice(), m.ModelEditorCacheReadPrice(), m.ModelEditorCacheWritePrice()}
	ui.Column().Key("medit-prices").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		for rowStart := 0; rowStart < 4; rowStart += 2 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
				for i := rowStart; i < rowStart+2; i++ {
					idx := i
					key := "medit-price-" + strconv.Itoa(idx)
					ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
						form.Field(form.FieldSpec{
							Key:   key + "-f",
							Label: labels[idx],
							Error: func() string {
								if !valMemo.Get().priceValid[idx] {
									return m.ModelEditorInvalidPrice()
								}
								return ""
							},
						}, func() {
							box, in := form.TextField(form.TextFieldSpec{
								BoxKey:      key + "-box",
								InputKey:    key + "-in",
								Value:       ms.prices[idx],
								Label:       func() string { return labels[idx] },
								Placeholder: func() string { return m.ModelEditorPriceNotSet() },
								Height:      theme.HeightForm,
								OnChange:    func(v string) { d.Prices[idx] = v },
							})
							box.Style(s.Dynamic(func() s.Attr {
								if !valMemo.Get().priceValid[idx] {
									return s.BorderColor(r.Get().Danger)
								}
								return s.Of()
							}))
							in.Style(s.Font("monospace"))
						})
					})
				}
			})
		}
		ui.Text(func() string {
			v := valMemo.Get()
			incomplete := v.pricesOK && !v.pricingComplete && !v.pricingEmpty
			switch {
			case incomplete:
				return m.ModelEditorPriceIncomplete()
			case v.pricingEmpty:
				return m.ModelEditorNoPriceDetail()
			case v.stored != nil && v.stored.Source == llm.PricingSourceCatalog:
				status := m.ModelEditorCatalogPrice()
				if len(v.stored.Tiers) > 0 {
					status += m.ModelEditorCatalogTiers(len(v.stored.Tiers))
				}
				return status
			default:
				return m.ModelEditorManualPrice()
			}
		}).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(func() s.Color {
			v := valMemo.Get()
			if v.pricesOK && !v.pricingComplete && !v.pricingEmpty {
				return r.Get().Danger
			}
			return r.Get().InkFaint
		}))
	})
}

func buildCapSwitchRow(key, label string, checked *ui.Signal[bool], onChange func(bool)) {
	ink := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Ink })
	ui.Row().Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.Grow(1), s.MinWidth(0))
		kit.PlumeSwitch(key, label, checked, onChange)
	})
}
