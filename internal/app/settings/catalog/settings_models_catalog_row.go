// settings_models_catalog_row.go 渲染供应商单个模型列表行（品牌图标、能力标记、上下文列、星标与更多菜单触发）。
package catalog

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildProviderModelRow(
	prov llm.ProviderConfig,
	mod llm.ProviderModel,
	topDivider, managed bool,
	m locales.Messages,
) {
	st := &a.app.Settings.SettingsModels
	fullID := prov.ID + "/" + mod.ModelID
	activeModel, hasActive := a.app.ActiveModel()
	isImage := llm.IsImageModel(mod)
	isDefault := (isImage && setproviders.EffectiveImageModelID(a.app, a.host.Providers) == fullID) || (!isImage && hasActive && activeModel.Id == fullID)
	isStarred := a.app.IsModelStarred(fullID)
	brand := kit.BrandOfModel(mod.ModelID, mod.Name)
	alias := ""
	if mod.Name != "" && mod.Name != mod.ModelID {
		alias = mod.Name
	}
	testing := st.TestingModels[fullID]
	testRes, hasRes := st.ModelTestResults[fullID]
	selecting := !managed && st.SelectingModels
	checked := st.SelectedModels[mod.ModelID]
	rowKey := "pmrow-" + prov.ID + "-" + mod.ModelID
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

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
				bg, hoverBg := s.Transparent, cur.CardHover
				if highlightDefault {
					bg, hoverBg = cur.Accent.Alpha(0.06), cur.Accent.Alpha(0.11)
				}
				return s.Of(s.Background(bg), s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
			}),
		).Children(func() {
			rowLabel := mod.ModelID
			if selecting {
				rowLabel = m.SettingsArchivedSelectItemLabel(mod.ModelID)
			} else if !managed {
				rowLabel = m.ProviderModelsEdit() + " " + mod.ModelID
			} else {
				rowLabel = m.SettingsModelsSelectRowLabel(mod.ModelID)
			}
			disabled := managed && !prov.Enabled
			modSnap := mod
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      rowKey + "-main",
				Label:    func() string { return rowLabel },
				Tooltip:  func() string { return mod.ModelID },
				Tone:     primitive.ToneBare,
				Padding:  s.Padding(theme.Space2, 0),
				Gap:      theme.Space10,
				Align:    s.Center,
				Justify:  s.Start,
				Disabled: func() bool { return disabled },
				ExtraStyle: []s.Attr{
					s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Disabled(s.Opacity(0.5)),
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
					if managed {
						if !prov.Enabled {
							return
						}
						if isImage {
							setproviders.SetImageModelID(a.app, fullID)
						} else {
							setproviders.SetDefaultModelID(a.app, a.host.Providers, fullID)
						}
						return
					}
					st.OpenModelModal(prov, &modSnap)
					a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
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
						s.Width(24), s.Height(24), s.BorderWidth(1),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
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
						ui.Text(alias).Style(
							s.FontSize(theme.FontCaption), s.TextColor(inkMuted),
							s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
						)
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

			// 右侧对齐列：单模型测速结果 + 能力微图标 + 上下文窗口 + 测速钮 + 更多菜单
			ui.Row().Style(s.NoShrink(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				if hasRes && !testing {
					txt := m.ProviderTestPassed()
					if testRes.OK && testRes.LatencyMs > 0 {
						txt = fmt.Sprintf("%dms", testRes.LatencyMs)
					} else if !testRes.OK {
						txt = m.ProviderTestFailed()
					}
					okRes := testRes.OK
					dotCol := func() s.Color {
						if okRes {
							return r.Get().Ok
						}
						return r.Get().Danger
					}
					txtCol := func() s.Color {
						if okRes {
							return r.Get().InkMuted
						}
						return r.Get().Danger
					}
					ui.Row().Style(s.NoShrink(true), s.Gap(theme.Space4), s.Align(s.Center)).Tooltip(testRes.Message).Children(func() {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
						ui.Text(txt).Style(
							s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontMicro),
							s.TextColor(txtCol), s.SingleLine(true),
						)
					})
				}

				// 固定宽能力标记列（最多 4 项：生图/视觉输入/思考/工具），编辑栏偏窄时按实际标记收缩释放模型名空间
				winSize := ui.Current().Size()
				accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
				violet := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Violet })
				ui.Row().Style(
					s.NoShrink(true), s.Justify(s.End), s.Gap(theme.Space4), s.Align(s.Center),
					s.When(func() bool {
						_, detailW, _ := kit.SettingsModelsLayoutWidths(winSize.Get().Width)
						return detailW >= 560
					}, s.Width(88)),
				).Children(func() {
					if isImage {
						buildCapabilityPip(icons.Image, m.ModelCapImageOutput(), accent)
					}
					if mod.SupportsImages {
						buildCapabilityPip(icons.Eye, m.ModelCapImages(), accent)
					}
					if mod.SupportsThinking && !isImage {
						buildCapabilityPip(icons.Brain, m.ModelCapThinking(), violet)
					}
					if mod.SupportsTools && !isImage {
						buildCapabilityPip(icons.Wrench, m.ModelCapTools(), accent)
					}
				})

				// 生图模型或未声明上下文窗口的模型仅保留列宽，让右侧操作对齐。
				winText := ""
				if !isImage {
					winText = kit.FormatWindow(mod.ContextWindow)
				}
				if winText == "" {
					ui.Row().Style(s.Width(48), s.Height(20), s.NoShrink(true))
				} else {
					ui.Row().Style(
						s.Width(48), s.Height(20), s.NoShrink(true), s.BorderWidth(1),
						s.Align(s.Center), s.Justify(s.Center),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RXS), s.Background(cur.Shell), s.BorderColor(cur.LineSoft))
						}),
					).Tooltip(m.SettingsModelsContextSuffix(winText)).Children(func() {
						ui.Text(winText).Style(
							s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontMicro),
							s.TextColor(inkMuted), s.SingleLine(true),
						)
					})
				}

				if !selecting {
					a.buildProviderModelRowActions(prov, modSnap, rowKey, fullID, isImage, isStarred, testing, managed, m)
				}
			})
		})

		if hasRes && !testRes.OK && !testing {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, theme.Space12, theme.Space8, 46)).Children(func() {
				ui.Text(m.ProviderModelsConnectFailed()+testRes.Message).Style(
					s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(danger), s.MinWidth(0),
				)
			})
		}
	})
}

func (a *view) buildProviderModelRowActions(
	prov llm.ProviderConfig,
	mod llm.ProviderModel,
	rowKey, fullID string,
	isImage, isStarred, testing, managed bool,
	m locales.Messages,
) {
	st := &a.app.Settings.SettingsModels
	if managed {
		starTip, starIc, starTone := m.ModelMenuFavoriteTooltip(), icons.Star, action.IconToneGhost
		if isStarred {
			starTip, starIc, starTone = m.ModelMenuUnfavoriteTooltip(), icons.StarFilled, action.IconToneActiveAccent
		}
		action.IconButton(action.IconSpec{
			Key:      rowKey + "-star",
			Icon:     starIc,
			Label:    func() string { return starTip + " " + mod.ModelID },
			Tooltip:  func() string { return starTip },
			Size:     theme.HeightCompact,
			IconSize: 13,
			Tone:     starTone,
			Active:   func() bool { return isStarred },
			OnClick: func() {
				if a.host.ToggleModelStar != nil {
					a.host.ToggleModelStar(fullID)
				}
				a.app.Signals.Notify(kit.DomainSettings)
			},
		})
		return
	}
	ui.Row().Style(s.NoShrink(true), s.Gap(theme.Space2), s.Align(s.Center)).Children(func() {
		setproviders.BuildModelTestButton(a.app, a.host.Providers, rowKey+"-test", prov.ID, mod.ModelID, isImage, testing, m)
		menuOpenFn := func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return st.RowMenuProviderID == prov.ID && st.RowMenuModelID == mod.ModelID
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
				if st.RowMenuProviderID == prov.ID && st.RowMenuModelID == mod.ModelID {
					st.RowMenuModelID = ""
					st.RowMenuProviderID = ""
				} else {
					st.RowMenuProviderID = prov.ID
					st.RowMenuModelID = mod.ModelID
				}
				a.app.Signals.Notify(kit.DomainOverlays)
			},
		})
	})
}

func buildCapabilityPip(ic *ui.SVG, tip string, col func() s.Color) {
	ui.Box().Style(
		s.Width(20), s.Height(20), s.Radius(4),
		s.Background(func() s.Color { return col().Alpha(0.12) }),
		s.Align(s.Center), s.Justify(s.Center),
	).Tooltip(tip).Children(func() {
		ui.Icon(ic).Style(s.Width(11), s.Height(11), s.TextColor(col))
	})
}
