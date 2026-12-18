// settings_models_magpie_models.go 实现 Magpie 网关模型目录的可编辑列表渲染、credentials.json 原子写回、
// 单/批量模型增删改与远程拉取刷新，确保所有变更不落盘到 settings.json 且保存后立即刷新生效。
package models

import (
	"context"
	"fmt"
	"net/http"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) fetchMagpieModels() {
	if !a.app.Gateway.Connected {
		return
	}
	st := &a.app.Settings.SettingsModels
	if st.FetchingProviders == nil {
		st.FetchingProviders = map[string]bool{}
	}
	if st.FetchingProviders[setproviders.MagpieVirtualProviderID] {
		return
	}
	st.FetchingProviders[setproviders.MagpieVirtualProviderID] = true
	st.FetchError = ""
	a.app.Signals.Notify(kit.DomainSettings)

	gwSnap := a.app.Gateway
	client := a.app.ProviderHTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	rt := a.app.RT
	run := func(async bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fetched, err := magpie.FetchModels(ctx, gwSnap, client)
		finish := func() {
			delete(a.app.Settings.SettingsModels.FetchingProviders, setproviders.MagpieVirtualProviderID)
			if err != nil {
				if a.app.Settings.SettingsModels.SelectedID == setproviders.MagpieVirtualProviderID {
					a.app.Settings.SettingsModels.FetchError = err.Error()
				}
				a.app.Signals.Notify(kit.DomainSettings)
				return
			}
			if len(fetched) == 0 {
				a.app.PushToast(ui.Toast{Title: "未从 Magpie 网关拉取到新模型", Type: "info"})
				a.app.Signals.Notify(kit.DomainSettings)
				return
			}
			a.updateMagpieGateway(func(gw *magpie.Gateway) {
				gw.Models = mergeMagpieFetchedModels(gw.Models, fetched)
			})
			a.app.PushToast(ui.Toast{Title: fmt.Sprintf("已同步 %d 个 Magpie 模型", len(fetched)), Type: "success"})
		}
		if async {
			rt.Dispatch(finish)
			return
		}
		finish()
	}
	if !rt.HasDispatch() {
		run(false)
		return
	}
	rt.Spawn(func() { run(true) })
}

func (a *view) buildMagpieModelsSection(prov llm.ProviderConfig, m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	fetching := st.FetchingProviders[prov.ID]
	testingProvider := st.TestingProviders[prov.ID]
	canEdit := a.app.Gateway.Connected
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Column().Key("magpie-models-sec").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Row().Key("magpie-models-head").Style(
			s.Width(s.Fill), s.Wrap(true), s.Justify(s.SpaceBetween), s.Align(s.Center),
			s.GapX(theme.Space6), s.GapY(theme.Space6),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(m.ProviderModelsTitle()).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				if len(prov.Models) > 0 {
					ui.Text(fmt.Sprintf("%d", len(prov.Models))).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.Padding(0, 0, 0, theme.Space2),
					)
				}
			})
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
				if canEdit && st.SelectingModels {
					picked := a.pickedMagpieModelIDs(prov)
					allPicked := len(prov.Models) > 0 && len(picked) == len(prov.Models)
					selAllLbl := m.SettingsArchivedSelectAll()
					if allPicked {
						selAllLbl = m.SettingsArchivedDeselectAll()
					}
					action.Button(action.ButtonSpec{
						Key:   "magpie-sel-all",
						Label: func() string { return selAllLbl },
						Tone:  action.ToneGhost,
						Size:  action.SizeSM,
						OnClick: func() {
							if allPicked {
								st.SelectedModels = nil
							} else {
								st.SelectedModels = map[string]bool{}
								for _, mod := range prov.Models {
									st.SelectedModels[mod.ModelID] = true
								}
							}
							a.app.Signals.Notify(kit.DomainSettings)
						},
					})
					action.Button(action.ButtonSpec{
						Key:      "magpie-del-picked",
						Label:    func() string { return m.ProviderModelsDeleteSelected(len(picked)) },
						Icon:     icons.Trash2,
						Tone:     action.ToneDangerOutline,
						Size:     action.SizeSM,
						Disabled: func() bool { return len(picked) == 0 },
						OnClick: func() {
							st.DeleteModelsConf = &state.ModelDeleteConfirmState{ProviderID: prov.ID, ModelIDs: picked}
							a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
						},
					})
					action.Button(action.ButtonSpec{
						Key:   "magpie-sel-done",
						Label: func() string { return m.SettingsArchivedBatchDone() },
						Tone:  action.ToneGhost,
						Size:  action.SizeSM,
						OnClick: func() {
							st.SelectingModels = false
							st.SelectedModels = nil
							a.app.Signals.Notify(kit.DomainSettings)
						},
					})
				} else if canEdit {
					setproviders.BuildFetchModelsButton(a.app, "magpie-fetch-models", fetching, testingProvider, m, a.fetchMagpieModels)
					action.Button(action.ButtonSpec{
						Key:   "magpie-add-model",
						Label: func() string { return m.ProviderModelsAdd() },
						Icon:  icons.Plus,
						Tone:  action.ToneGhost,
						Size:  action.SizeSM,
						OnClick: func() {
							st.OpenModelModal(prov, nil)
							a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
						},
					})
					if len(prov.Models) > 1 {
						action.Button(action.ButtonSpec{
							Key:   "magpie-select-models",
							Label: func() string { return m.ProviderModelsSelect() },
							Icon:  icons.CheckSquare,
							Tone:  action.ToneGhost,
							Size:  action.SizeSM,
							OnClick: func() {
								st.SelectingModels = true
								st.SelectedModels = map[string]bool{}
								a.app.Signals.Notify(kit.DomainSettings)
							},
						})
					}
				}
			})
		})

		if st.FetchError != "" {
			feedback.Banner(feedback.BannerSpec{
				Key:    "magpie-fetch-error",
				Tone:   feedback.BannerDanger,
				Icon:   icons.CircleAlert,
				Detail: func() string { return st.FetchError },
			})
		}

		ui.Column().Key("magpie-models-card").Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			if len(prov.Models) == 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(24, theme.Space16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(m.ProviderModelsEmpty()).Style(s.FontSize(theme.FontControl), s.TextColor(inkFaint))
				})
				return
			}
			for i, mod := range prov.Models {
				a.buildMagpieModelRow(prov, mod, i > 0, canEdit, m)
			}
		})
	})
}

func (a *view) buildMagpieModelRow(prov llm.ProviderConfig, mod llm.ProviderModel, topDivider, canEdit bool, m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	fullID := prov.ID + "/" + mod.ModelID
	activeModel, hasActive := a.app.ActiveModel()
	isImage := llm.IsImageModel(mod)
	isDefault := (isImage && setproviders.EffectiveImageModelID(a.app, a.host.Providers) == fullID) || (!isImage && hasActive && activeModel.Id == fullID)
	brand := kit.BrandOfModel(mod.ModelID, mod.Name)
	alias := ""
	if mod.Name != "" && mod.Name != mod.ModelID {
		alias = mod.Name
	}
	selecting := canEdit && st.SelectingModels
	checked := st.SelectedModels[mod.ModelID]
	rowKey := "pmrow-" + prov.ID + "-" + mod.ModelID
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	wrapAttrs := []s.Attr{s.Width(s.Fill)}
	if topDivider {
		wrapAttrs = append(wrapAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}
	ui.Column().Key(rowKey + "-wrap").Style(wrapAttrs...).Children(func() {
		highlightDefault := isDefault && !selecting
		ui.Row().Key(rowKey).Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10, theme.Space8, theme.Space12),
			s.Gap(theme.Space8), s.Align(s.Center),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.Transparent
				if highlightDefault {
					bg = cur.Accent.Alpha(0.06)
				}
				return s.Of(s.Background(bg), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
			}),
		).Children(func() {
			rowLabel := m.ProviderModelsEdit() + " " + mod.ModelID
			if selecting {
				rowLabel = m.SettingsArchivedSelectItemLabel(mod.ModelID)
			}
			modSnap := mod
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     rowKey + "-main",
				Label:   func() string { return rowLabel },
				Tooltip: func() string { return mod.ModelID },
				Tone:    primitive.ToneBare,
				Padding: s.Padding(theme.Space2, 0),
				Gap:     theme.Space10,
				Align:   s.Center,
				Justify: s.Start,
				ExtraStyle: []s.Attr{
					s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
				},
				OnClick: func() {
					if selecting {
						if st.SelectedModels == nil {
							st.SelectedModels = map[string]bool{}
						}
						if st.SelectedModels[modSnap.ModelID] {
							delete(st.SelectedModels, modSnap.ModelID)
						} else {
							st.SelectedModels[modSnap.ModelID] = true
						}
						a.app.Signals.Notify(kit.DomainSettings)
						return
					}
					if canEdit {
						st.OpenModelModal(prov, &modSnap)
						a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					if selecting {
						cbIcon := icons.Square
						if checked {
							cbIcon = icons.CheckSquare
						}
						ui.Icon(cbIcon).Style(s.Width(15), s.Height(15), s.NoShrink(true), s.TextColor(func() s.Color {
							if checked {
								return r.Get().Accent
							}
							return r.Get().InkFaint
						}))
					}
					ui.Box().Style(
						s.Width(24), s.Height(24), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						kit.BuildModelBrandIcon(brand, 13)
					})
					ui.Text(mod.ModelID).Style(
						s.Font("monospace"), s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
						s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
					if alias != "" {
						ui.Text(alias).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					}
					if isDefault {
						display.Badge(display.BadgeSpec{
							Text:     func() string { return m.ProviderModelsDefaultBadge() },
							Tone:     display.BadgeInfo,
							FontSize: theme.FontMicro,
						})
					}
				},
			})

			ui.Row().Style(s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				if !isImage {
					winText := kit.FormatWindow(mod.ContextWindow)
					ui.Row().Style(
						s.Width(48), s.Height(20), s.NoShrink(true), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RXS), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Text(winText).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontMicro), s.TextColor(inkMuted), s.SingleLine(true))
					})
				}
				if !selecting && canEdit {
					menuOpenFn := func() bool {
						_ = a.app.Signals.Watch(kit.DomainOverlays)
						return st.RowMenuProviderID == prov.ID && st.RowMenuModelID == modSnap.ModelID
					}
					action.IconButton(action.IconSpec{
						Key:         rowKey + "-more",
						Icon:        icons.MoreHorizontal,
						Label:       func() string { return m.CommonMore() + " " + mod.ModelID },
						Tooltip:     func() string { return m.CommonMore() },
						Size:        theme.HeightCompact,
						IconSize:    14,
						Tone:        action.IconToneGhost,
						Active:      menuOpenFn,
						HasExpanded: true,
						Expanded:    menuOpenFn,
						Ref:         st.RowMenuHandleFor(prov.ID, mod.ModelID),
						OnClick: func() {
							if st.RowMenuProviderID == prov.ID && st.RowMenuModelID == modSnap.ModelID {
								st.RowMenuModelID, st.RowMenuProviderID = "", ""
							} else {
								st.RowMenuProviderID, st.RowMenuModelID = prov.ID, modSnap.ModelID
							}
							a.app.Signals.Notify(kit.DomainOverlays)
						},
					})
				}
			})
		})
	})
}
