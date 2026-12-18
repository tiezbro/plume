// settings_models_catalog.go 渲染供应商的模型列表区（对齐 Electron ProviderModels.tsx）与批量选择头部工具条。
package catalog

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildProviderModelsSection(prov llm.ProviderConfig, m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	// 仅 Magpie 外部网关同步的模型目录保持只读；ChatGPT 订阅通道允许正常增删改测模型。
	managed := prov.ID == setproviders.MagpieVirtualProviderID
	fetching := st.FetchingProviders[prov.ID]
	testingProvider := st.TestingProviders[prov.ID]
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Column().Key("provider-models-sec-"+prov.ID).Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Row().Key("provider-models-head-"+prov.ID).Style(
			s.Width(s.Fill), s.Wrap(true), s.Justify(s.SpaceBetween), s.Align(s.Center),
			s.GapX(theme.Space6), s.GapY(theme.Space6),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Text(m.ProviderModelsTitle()).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
				if len(prov.Models) > 0 {
					ui.Text(fmt.Sprintf("%d", len(prov.Models))).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(inkFaint), s.Padding(0, 0, 0, theme.Space2),
					)
				}
			})

			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
				if !managed && st.SelectingModels {
					a.buildModelBatchSelectActions(prov, m)
				} else if !managed {
					a.buildModelSectionActions(prov, fetching, testingProvider, m)
				}
			})
		})

		if !managed && st.FetchError != "" {
			feedback.Banner(feedback.BannerSpec{
				Key:    "provider-fetch-error",
				Tone:   feedback.BannerDanger,
				Icon:   icons.CircleAlert,
				Detail: func() string { return st.FetchError },
			})
		}

		// 模型列表卡片（每行对齐 Electron ProviderModels.tsx：图标 + modelID + 别名 + 默认徽标 + 延迟 + 能力标记 + 窗口 + 测速/更多）
		ui.Column().Key("provider-models-card-"+prov.ID).Style(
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
				a.buildProviderModelRow(prov, mod, i > 0, managed, m)
			}
		})
	})
}

func (a *view) buildModelBatchSelectActions(prov llm.ProviderConfig, m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	pickedIDs := a.pickedProviderModelIDs(prov)
	allPicked := len(prov.Models) > 0 && len(pickedIDs) == len(prov.Models)
	selAllLbl := m.SettingsArchivedSelectAll()
	if allPicked {
		selAllLbl = m.SettingsArchivedDeselectAll()
	}
	action.Button(action.ButtonSpec{
		Key:   "models-sel-all",
		Label: func() string { return selAllLbl },
		Tone:  action.ToneGhost,
		Size:  action.SizeSM,
		OnClick: func() {
			if allPicked {
				st.SelectedModels = nil
			} else {
				if st.SelectedModels == nil {
					st.SelectedModels = map[string]bool{}
				}
				for _, mod := range prov.Models {
					st.SelectedModels[mod.ModelID] = true
				}
			}
			a.app.Signals.Notify(kit.DomainSettings)
		},
	})
	action.Button(action.ButtonSpec{
		Key:      "models-del-picked",
		Label:    func() string { return m.ProviderModelsDeleteSelected(len(pickedIDs)) },
		Icon:     icons.Trash2,
		Tone:     action.ToneDangerOutline,
		Size:     action.SizeSM,
		Disabled: func() bool { return len(pickedIDs) == 0 },
		OnClick: func() {
			st.DeleteModelsConf = &state.ModelDeleteConfirmState{
				ProviderID: prov.ID,
				ModelIDs:   pickedIDs,
			}
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		},
	})
	action.Button(action.ButtonSpec{
		Key:   "models-sel-done",
		Label: func() string { return m.SettingsArchivedBatchDone() },
		Tone:  action.ToneGhost,
		Size:  action.SizeSM,
		OnClick: func() {
			st.SelectingModels = false
			st.SelectedModels = nil
			a.app.Signals.Notify(kit.DomainSettings)
		},
	})
}

func (a *view) buildModelSectionActions(prov llm.ProviderConfig, fetching, testingProvider bool, m locales.Messages) {
	st := &a.app.Settings.SettingsModels
	if !prov.ReadOnlyConnection {
		setproviders.BuildFetchModelsButton(a.app, "provider-fetch-models-"+prov.ID, fetching, testingProvider, m, func() {
			setproviders.RunProviderFetchModels(a.app, prov.ID)
		})
	}
	action.Button(action.ButtonSpec{
		Key:   "provider-add-model-" + prov.ID,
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
			Key:   "provider-select-models-" + prov.ID,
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

func (a *view) pickedProviderModelIDs(prov llm.ProviderConfig) []string {
	out := make([]string, 0)
	for _, mod := range prov.Models {
		if a.app.Settings.SettingsModels.SelectedModels[mod.ModelID] {
			out = append(out, mod.ModelID)
		}
	}
	return out
}
