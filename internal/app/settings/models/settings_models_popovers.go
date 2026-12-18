// settings_models_popovers.go 渲染模型设置页的两个锚点浮层菜单（顶栏导入导出菜单与单模型行更多菜单）。
package models

import (
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
)

func (a *view) buildSettingsModelsPopovers(m locales.Messages) {
	st := &a.app.Settings.SettingsModels

	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.TransferMenuOpen
	}, overlay.PopoverHostOptions{}, func() {
		closeTransfer := func() {
			st.TransferMenuOpen = false
			a.app.Signals.Notify(kit.DomainOverlays)
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       "models-transfer-menu",
			Anchor:    st.TransferBtnH,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignEnd,
			Width:     overlay.PopoverWidthCompact,
			Role:      ui.RoleMenu,
			Label:     func() string { return m.CommonMore() },
			OnClose:   closeTransfer,
			Body: func(_ ui.Element) {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   "models-import",
					Icon:  icons.Download,
					Title: m.ProviderTransferImport(),
					OnClick: func() {
						closeTransfer()
						setproviders.OpenProviderImportPicker(a.app)
					},
				})
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "models-export",
					Icon:     icons.ArrowUpRight,
					Title:    m.ProviderTransferExport(),
					Disabled: len(a.app.Providers) == 0,
					OnClick: func() {
						st.TransferMenuOpen = false
						st.ExportConfirm = true
						a.app.Signals.Notify(kit.DomainOverlays)
					},
				})
			},
		})
	})

	overlay.PopoverHostKeyed(func() string {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		if st.RowMenuModelID == "" || st.RowMenuProviderID == "" {
			return ""
		}
		return st.RowMenuProviderID + "/" + st.RowMenuModelID
	}, overlay.PopoverHostOptions{}, func(string) {
		providerID := st.RowMenuProviderID
		modelID := st.RowMenuModelID
		prov := setproviders.FindDisplayProvider(a.app, providerID)
		var mod *llm.ProviderModel
		if prov != nil {
			for i := range prov.Models {
				if prov.Models[i].ModelID == modelID {
					cand := prov.Models[i]
					mod = &cand
					break
				}
			}
		}
		if prov == nil || mod == nil {
			return
		}
		fullID := prov.ID + "/" + mod.ModelID
		activeModel, hasActive := a.app.ActiveModel()
		isImage := llm.IsImageModel(*mod)
		isDefault := (isImage && setproviders.EffectiveImageModelID(a.app, a.host.Providers) == fullID) || (!isImage && hasActive && activeModel.Id == fullID)
		isStarred := a.app.IsModelStarred(fullID)
		closeMenu := func() {
			st.RowMenuModelID = ""
			st.RowMenuProviderID = ""
			a.app.Signals.Notify(kit.DomainOverlays)
		}

		overlay.Popover(overlay.PopoverSpec{
			Key:       "provider-model-row-menu",
			Anchor:    *st.RowMenuHandleFor(providerID, modelID),
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignEnd,
			Width:     overlay.PopoverWidthCompact,
			Role:      ui.RoleMenu,
			Label:     func() string { return mod.ModelID },
			OnClose:   closeMenu,
			Body: func(_ ui.Element) {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "pm-menu-default",
					Icon:     icons.Check,
					Title:    m.ProviderModelsMakeDefault(),
					Selected: func() bool { return isDefault },
					Disabled: isDefault || !prov.Enabled,
					OnClick: func() {
						closeMenu()
						if isImage {
							setproviders.SetImageModelID(a.app, fullID)
						} else {
							setproviders.SetDefaultModelID(a.app, a.host.Providers, fullID)
						}
					},
				})
				starLbl, starIc := m.ModelMenuFavoriteTooltip(), icons.Star
				if isStarred {
					starLbl, starIc = m.ModelMenuUnfavoriteTooltip(), icons.StarFilled
				}
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "pm-menu-star",
					Icon:             starIc,
					Title:            starLbl,
					Selected:         func() bool { return isStarred },
					AccentIconActive: isStarred,
					OnClick: func() {
						closeMenu()
						if a.host.ToggleModelStar != nil {
							a.host.ToggleModelStar(fullID)
						}
						a.app.Signals.Notify(kit.DomainSettings)
					},
				})
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   "pm-menu-edit",
					Icon:  icons.Pencil,
					Title: m.ProviderModelsEdit(),
					OnClick: func() {
						st.RowMenuModelID = ""
						st.RowMenuProviderID = ""
						st.OpenModelModal(*prov, mod)
						a.app.Signals.Notify(kit.DomainOverlays)
					},
				})
				overlay.MenuSeparator()
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:    "pm-menu-del",
					Icon:   icons.Trash2,
					Title:  m.ProviderModelsDelete(),
					Danger: true,
					OnClick: func() {
						st.RowMenuModelID = ""
						st.RowMenuProviderID = ""
						st.DeleteModelsConf = &state.ModelDeleteConfirmState{ProviderID: prov.ID, ModelIDs: []string{mod.ModelID}}
						a.app.Signals.Notify(kit.DomainOverlays)
					},
				})
			},
		})
	})
}
