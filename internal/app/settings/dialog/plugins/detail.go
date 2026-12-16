// detail.go 渲染单个插件的二级配置详情页：返回操作、插件概览卡片、完整权限与诊断信息，以及全宽原生/外部配置主体。
package plugins

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildPluginDetailPage(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	id := item.ID
	liveItem := func() stateplugins.PluginOverview {
		if found, ok := findPluginByID(st, host, m, id); ok {
			return found
		}
		return item
	}

	ui.Column().Key("plugin-detail-page-"+id).Style(s.Width(s.Fill), s.Gap(theme.Space20)).Children(func() {
		// 1. 返回列表操作栏（左侧 2px 内边距与下方概览卡片及小节标题对齐）
		ui.Row().Key("plugin-detail-back-bar").Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     "plugin-detail-back",
				Label:   func() string { return m.CommonBack() },
				Tone:    primitive.ToneSubtle,
				Radius:  primitive.RadiusSM,
				Height:  theme.HeightSM,
				Padding: s.Padding(0, theme.Space8, 0, theme.Space2),
				Align:   s.Center,
				Justify: s.Center,
				OnClick: func() {
					st.CloseDetail()
					if host.OnCloseDetail != nil {
						host.OnCloseDetail()
					}
				},
				Children: func(st primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Icon(icons.ArrowLeft).Style(s.Width(13), s.Height(13), s.TextColor(st.Fg))
						ui.Text(m.CommonBack()).Style(
							s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
							s.TextColor(st.Fg), s.SingleLine(true),
						)
					})
				},
			})
		})

		// 2. 插件概览头卡片（图标、标题/版本/状态/标签、描述、完整权限清单、外部诊断与启停开关）
		ui.Column().Key("plugin-detail-summary-"+id).Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Start), s.GapX(theme.Space12), s.GapY(theme.Space10)).Children(func() {
				ui.Row().Style(
					s.Grow(1), s.Basis(240), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
					s.Align(s.Start), s.Gap(theme.Space12),
				).Children(func() {
					buildPluginDetailIcon(item.Icon)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6)).Children(func() {
						ui.DynamicOn(func() pluginTitleKey {
							_ = st.pageRev.Get()
							return makePluginTitleKey(liveItem())
						}, func(pluginTitleKey) {
							buildPluginDetailTitleLine(m, liveItem())
						})
						if desc := strings.TrimSpace(item.Desc); desc != "" {
							ui.Text(desc).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.5), s.TextColor(inkMuted))
						}
						if item.Source == stateplugins.SourceExternal {
							buildCapabilityBadges(id+"-detail", item.Capabilities, 0)
							ui.DynamicOn(func() pluginDiagKey {
								_ = st.pageRev.Get()
								return makePluginDiagKey(liveItem())
							}, func(pluginDiagKey) {
								buildExternalDiagnosticLine(m, liveItem())
							})
						} else {
							ui.DynamicOn(func() string {
								_ = st.pageRev.Get()
								return strings.TrimSpace(liveItem().Reason)
							}, func(reason string) {
								if reason != "" {
									ui.Text(reason).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(danger))
								}
							})
						}
					})
				})

				ui.Row().Key("plugin-detail-acts-"+id).Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
					if item.CanDisable {
						buildPluginToggleSwitch(m, st, host, item)
					} else if item.Source == stateplugins.SourceBuiltin {
						display.Badge(display.BadgeSpec{
							Text: func() string { return m.SettingsPluginsAlwaysOn() },
							Tone: display.BadgeNeutral,
						})
					}
				})
			})
		})

		ui.DynamicOn(st.errSig.Get, func(errMsg string) {
			if errMsg == "" {
				return
			}
			feedback.Banner(feedback.BannerSpec{
				Key:    "plugins-error",
				Tone:   feedback.BannerDanger,
				Icon:   icons.CircleAlert,
				Detail: func() string { return errMsg },
			})
		})

		buildPluginEnginesSection(m, st, host, item, true)

		// 3. 插件配置主体（按 hasSettings / builtinDisabled / enabled / canRender 四态切替，不随无关 pageRev 误拆重建；
		// 外部插件停用、不可用或配置挂载失败时整块隐藏，不再遗留空标题或滞留骨架屏）
		type pluginSettingsBodyKey struct {
			hasSettings  bool
			disabledHint bool
			enabled      bool
			canRender    bool
		}
		if host.BuildSettingsBody != nil {
			ui.DynamicOn(func() pluginSettingsBodyKey {
				_ = st.pageRev.Get()
				cur := liveItem()
				disabledHint := cur.Source == stateplugins.SourceBuiltin && !cur.DesiredEnabled
				canRender := true
				if !disabledHint && host.CanRenderSettings != nil {
					canRender = host.CanRenderSettings(id)
				}
				return pluginSettingsBodyKey{
					hasSettings:  cur.HasSettings,
					disabledHint: disabledHint,
					enabled:      cur.Status == stateplugins.StatusEnabled,
					canRender:    canRender,
				}
			}, func(k pluginSettingsBodyKey) {
				if !k.hasSettings || (!k.disabledHint && !k.canRender) {
					return
				}
				ui.Column().Key("plugin-settings-"+id).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Padding(0, theme.Space2)).Children(func() {
						ui.Icon(icons.Sliders).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted))
						ui.Text(m.SettingsPluginsConfigTitle()).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted))
					})
					if k.disabledHint {
						buildPluginDetailDisabledHint(m, liveItem())
						return
					}
					host.BuildSettingsBody(id, m)
				})
			})
		}
	})
}

func buildPluginDetailIcon(icon *ui.SVG) {
	if icon == nil {
		icon = icons.Box
	}
	r := theme.Reader()
	ui.Box().Style(
		s.Width(36), s.Height(36), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(18), s.Height(18), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
	})
}

func buildPluginDetailTitleLine(m locales.Messages, item stateplugins.PluginOverview) {
	r := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
		ui.Text(item.Name).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
		if ver := strings.TrimSpace(item.Version); ver != "" {
			if !strings.HasPrefix(ver, "v") {
				ver = "v" + ver
			}
			ui.Text(ver).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		}
		statusLabel, statusTone := pluginPhaseBadge(item, m)
		display.Badge(display.BadgeSpec{Text: func() string { return statusLabel }, Tone: statusTone, Dot: true})
		if item.Source == stateplugins.SourceBuiltin {
			if cat := pluginCategoryLabel(item.Category, m); cat != "" {
				display.Badge(display.BadgeSpec{Text: func() string { return cat }, Tone: display.BadgeNeutral})
			}
		} else {
			if rtLabel := externalRuntimeLabel(item.Runtime); rtLabel != "" {
				display.Badge(display.BadgeSpec{
					Key:  "plugin-detail-runtime-" + item.ID,
					Text: func() string { return rtLabel },
					Tone: display.BadgeNeutral,
				})
			}
			if originLabel := externalOriginLabel(item.Origin); originLabel != "" {
				display.Badge(display.BadgeSpec{
					Key:      "plugin-detail-origin-" + item.ID,
					Text:     func() string { return originLabel },
					Tone:     display.BadgeNeutral,
					Outlined: true,
				})
			}
		}
		if item.ToolCount > 0 {
			display.Badge(display.BadgeSpec{
				Text: func() string { return m.SettingsPluginsToolCount(item.ToolCount) },
				Tone: display.BadgeNeutral,
			})
		}
	})
}

func pluginCanOpenDetail(item stateplugins.PluginOverview, host Host) bool {
	return item.HasSettings && host.BuildSettingsBody != nil
}

func buildPluginDetailDisabledHint(m locales.Messages, item stateplugins.PluginOverview) {
	icon := item.Icon
	if icon == nil {
		icon = icons.Box
	}
	r := theme.Reader()
	ui.Row().Key("plugin-detail-disabled-"+item.ID).Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(18), s.Height(18), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.NoShrink(true))
		ui.Text(m.SettingsPluginDisabledGeneric()).Style(
			s.FontSize(theme.FontCaption), s.LineHeight(1.45),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Grow(1), s.MinWidth(0),
		)
	})
}
