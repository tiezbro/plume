// settings_models.go 渲染模型设置页主布局（对齐 Electron ModelSettings.tsx）：顶栏动作区、左供应商列表与右编辑器分栏卡。
package models

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type detailPaneKey struct {
	id        string
	connected bool
	hasAny    bool
}

func (a *view) resolveSelectedProvider() ([]llm.ProviderConfig, *llm.ProviderConfig) {
	providers := a.allDisplayProviders()
	st := &a.settings.SettingsModels
	var selected *llm.ProviderConfig
	for i := range providers {
		if providers[i].ID == st.SelectedID {
			cand := providers[i]
			selected = &cand
			break
		}
	}
	if selected == nil && len(providers) > 0 {
		cand := providers[0]
		selected = &cand
		st.SelectedID = cand.ID
	}
	if selected != nil && st.DraftForID != selected.ID {
		st.SyncEditorDraft(selected)
	}
	return providers, selected
}

type catalogStatusKey struct {
	source   string
	updated  int64
	count    int
	updating bool
	hasRes   bool
	status   catalog.CatalogSyncStatus
	errText  string
}

func providerListSignature(providers []llm.ProviderConfig) uint64 {
	h := uint64(14695981039346656037)
	h = kit.FnvMixUint64(h, uint64(len(providers)))
	for i := range providers {
		p := &providers[i]
		h = kit.FnvMixBool(kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(h, p.ID), p.Name), p.ManagedBy), p.Enabled)
	}
	return h
}

func (a *view) buildModelsPage(m locales.Messages) {
	st := &a.settings.SettingsModels
	r := theme.Reader()
	a.resolveSelectedProvider()

	// 模型设置是主从分栏工作台，顶部保持单行整合（左侧目录同步状态，右侧导入导出与添加供应商），避免挤占下方编辑器高度。
	ui.Row().Key("models-page-header").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space10)).Children(func() {
		a.buildModelCatalogStatus(m)
		transferOpenFn := func() bool {
			_ = a.signals.Watch(kit.DomainOverlays)
			return st.TransferMenuOpen
		}
		action.IconButton(action.IconSpec{
			Key:         "models-transfer-more",
			Icon:        icons.MoreHorizontal,
			Label:       func() string { return m.CommonMore() },
			Size:        theme.HeightForm,
			IconSize:    16,
			Tone:        action.IconToneMuted,
			Active:      transferOpenFn,
			HasExpanded: true,
			Expanded:    transferOpenFn,
			Ref:         &st.TransferBtnH,
			OnClick: func() {
				st.TransferMenuOpen = !st.TransferMenuOpen
				a.signals.Notify(kit.DomainOverlays)
			},
		})
		action.Button(action.ButtonSpec{
			Key:   "models-add-provider",
			Label: func() string { return m.ModelSettingsAddProvider() },
			Icon:  icons.Plus,
			Tone:  action.TonePrimary,
			Size:  action.SizeLG,
			OnClick: func() {
				st.OpenAddModal()
				a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			},
		})
	})

	ui.DynamicOn(func() string {
		_ = a.signals.Watch(kit.DomainSettings)
		if store := a.ensureProviderStore(); store != nil {
			if uerr := store.UnreadableError(); uerr != nil {
				return uerr.Error()
			}
		}
		return ""
	}, func(errText string) {
		if errText == "" {
			return
		}
		feedback.Banner(feedback.BannerSpec{
			Key:    "models-vault-unreadable",
			Tone:   feedback.BannerWarning,
			Icon:   icons.CircleAlert,
			Detail: func() string { return m.ProviderVaultUnreadableBanner(errText) },
		})
	})

	// 主从分栏设置卡片（按扣除弹窗外边距、导航栏与页内边距后的实际净宽判定，避免 760–1040px 下编辑器被压窄）。
	winSize := ui.Current().Size()
	ui.DynamicOn(func() bool {
		_, _, narrow := kit.SettingsModelsLayoutWidths(winSize.Get().Width)
		return narrow
	}, func(narrow bool) {
		var shell ui.Element
		if narrow {
			shell = ui.Column().Key("models-master-detail-col")
		} else {
			shell = ui.Row().Key("models-master-detail")
		}
		shell.Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Shell), s.BorderColor(cur.LineSoft), theme.CardShadowAttr(cur.DarkMix))
			}),
		)
		shell.Children(func() {
			ui.DynamicOn(func() bool {
				_ = a.signals.Watch(kit.DomainSettings)
				return len(a.allDisplayProviders()) > 0
			}, func(hasProviders bool) {
				if hasProviders {
					a.buildProviderListPane(narrow, m)
				}
			})
			a.buildProviderDetailPane(m)
		})
	})
}

func (a *view) buildProviderListPane(narrow bool, m locales.Messages) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	okColor := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })

	paneAttrs := []s.Attr{
		s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Sidebar), s.BorderColor(cur.LineSoft))
		}),
	}
	if narrow {
		paneAttrs = append(paneAttrs, s.Width(s.Fill), s.MaxHeight(152), s.BorderWidth(0, 0, 1, 0))
	} else {
		paneAttrs = append(paneAttrs, s.Width(220), s.Height(s.Fill), s.BorderWidth(0, 1, 0, 0))
	}
	scrollSt := kit.EnsureScroll(&a.settings.SettingsModels.ProviderListScroll)
	ui.Column().Key("models-provider-pane").Style(paneAttrs...).Children(func() {
		layout.NativeScroll("models-provider-scroll", scrollSt, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		}, func() {
			ui.DynamicOn(func() uint64 {
				_ = a.signals.Watch(kit.DomainSettings)
				providers, _ := a.resolveSelectedProvider()
				return providerListSignature(providers)
			}, func(uint64) {
				providers, _ := a.resolveSelectedProvider()
				ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space10), s.Gap(theme.Space2)).Children(func() {
					for _, prov := range providers {
						item := prov
						id := item.ID
						isSelected := func() bool {
							_ = a.signals.Watch(kit.DomainSettings)
							return a.settings.SettingsModels.SelectedID == id
						}
						action.RowSurface(primitive.ClickableBoxSpec{
							Key:      "provider-item-" + id,
							Label:    func() string { return item.Name },
							Tone:     primitive.ToneBare,
							Radius:   primitive.RadiusBtn,
							Height:   36,
							Padding:  s.Padding(0, theme.Space8),
							Gap:      theme.Space8,
							Selected: isSelected,
							ExtraStyle: []s.Attr{
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(
										s.Hover(s.Background(cur.CardHover.Alpha(0.6))),
										s.When(isSelected, s.Background(cur.CardHover), s.Hover(s.Background(cur.CardHover))),
										s.Pressed(s.Background(cur.Elevated)),
										theme.HoverAttr(cur.Animating),
									)
								}),
							},
							OnClick: func() { a.selectSettingsProvider(id) },
							Children: func(_ primitive.InteractiveState) {
								buildProviderAvatar(item.Name, 22, !item.Enabled)
								nameFg := ink
								if !item.Enabled {
									nameFg = inkMuted
								}
								ui.Text(item.Name).Style(
									s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
									s.TextColor(nameFg), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
								)
								if item.ManagedBy != "" {
									if !item.Enabled {
										ui.Text(m.ModelSettingsDisabled()).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.NoShrink(true))
									}
									display.Badge(display.BadgeSpec{
										Text:     func() string { return m.ModelSettingsPluginTag() },
										Tone:     display.BadgeNeutral,
										Outlined: true,
										FontSize: theme.FontMicro,
									})
								} else if item.Enabled {
									ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(okColor), s.NoShrink(true))
								} else {
									ui.Text(m.ModelSettingsDisabled()).Style(s.FontSize(theme.FontMicro), s.TextColor(inkFaint), s.NoShrink(true))
								}
							},
						})
					}
				})
			})
		})
	})
}

func (a *view) buildProviderDetailPane(m locales.Messages) {
	ui.Column().Key("models-detail-pane").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
		ui.DynamicOn(func() detailPaneKey {
			_ = a.signals.Watch(kit.DomainSettings)
			_, selected := a.resolveSelectedProvider()
			if selected == nil {
				return detailPaneKey{}
			}
			return detailPaneKey{
				id:        selected.ID,
				connected: selected.ID == setproviders.MagpieVirtualProviderID && a.gateway.Connected,
				hasAny:    true,
			}
		}, func(k detailPaneKey) {
			if !k.hasAny {
				a.buildEmptyProvidersPane(m)
				return
			}
			if k.id == setproviders.MagpieVirtualProviderID {
				a.buildMagpieManagedEditor(m)
				return
			}
			a.buildProviderEditor(k.id, m)
		})
	})
}

func (a *view) buildEmptyProvidersPane(m locales.Messages) {
	feedback.EmptyState(feedback.EmptySpec{
		Key:      "models-no-providers",
		Icon:     icons.Layers,
		IconSize: 28,
		Title:    func() string { return m.ModelSettingsNoProviders() },
		Subtitle: func() string { return m.ModelSettingsNoProvidersHint() },
		Actions: func() {
			ui.Row().Style(s.Wrap(true), s.Justify(s.Center), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:   "models-add-first",
					Label: func() string { return m.ModelSettingsAddFirst() },
					Icon:  icons.Plus,
					Tone:  action.TonePrimary,
					Size:  action.SizeLG,
					OnClick: func() {
						a.settings.SettingsModels.OpenAddModal()
						a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
					},
				})
				action.Button(action.ButtonSpec{
					Key: "models-connect-chatgpt-empty",
					Label: func() string {
						_ = a.signals.Watch(kit.DomainSettings)
						if a.settings.SettingsModels.ChatgptAuthorizing {
							return m.ProviderChatGPTConnecting()
						}
						return m.ProviderChatGPTConnect()
					},
					Icon: icons.Sparkles,
					Tone: action.ToneOutline,
					Size: action.SizeLG,
					Disabled: func() bool {
						_ = a.signals.Watch(kit.DomainSettings)
						return a.chatGPTBusy()
					},
					OnClick: func() { a.startChatGPTOAuth() },
				})
			})
		},
	})
}

// buildModelCatalogStatus 显示模型目录的来源、版本日期与条目数，并给出手动更新入口：上限、能力和价格都从这份目录来。
func (a *view) buildModelCatalogStatus(m locales.Messages) {
	st := &a.settings.SettingsModels
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.DynamicOn(func() catalogStatusKey {
		_ = a.signals.Watch(kit.DomainSettings)
		doc := catalog.ActiveCatalog()
		k := catalogStatusKey{
			source:   doc.Source.Name,
			updated:  doc.UpdatedTime().Unix(),
			count:    doc.ModelCount(),
			updating: st.UpdatingCatalog,
		}
		if res := st.CatalogResult; res != nil && !st.UpdatingCatalog {
			k.hasRes = true
			k.status = res.Status
			k.errText = res.Error
		}
		return k
	}, func(k catalogStatusKey) {
		doc := catalog.ActiveCatalog()
		ui.Row().Key("models-catalog-status").Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			ui.Text(m.ModelSettingsCatalogStatus(k.source, doc.UpdatedTime().Local().Format("2006-01-02"), k.count)).Style(
				s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
			)
			updateLabel := m.ModelSettingsCatalogUpdate()
			if k.updating {
				updateLabel = m.ModelSettingsCatalogUpdating()
			}
			action.Button(action.ButtonSpec{
				Key:      "models-catalog-update",
				Label:    func() string { return updateLabel },
				Tone:     action.ToneGhost,
				Size:     action.SizeXS,
				Disabled: func() bool { return k.updating },
				OnClick:  func() { a.updateModelCatalogNow() },
			})
			if k.hasRes {
				text, col := m.ModelSettingsCatalogUnchanged(), inkFaint
				switch k.status {
				case catalog.CatalogFailed:
					text, col = m.ModelSettingsCatalogFailed(k.errText), danger
				case catalog.CatalogUpdated:
					text = m.ModelSettingsCatalogUpdated()
				}
				ui.Text(text).Style(s.FontSize(theme.FontCaption), s.TextColor(col), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			}
		})
	})
}
