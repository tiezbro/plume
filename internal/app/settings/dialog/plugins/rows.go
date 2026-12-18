// rows.go 渲染内置与外部插件列表行（启停开关、进入详情配置按钮、运行时/来源/权限摘要徽标与外部错误诊断）。
package plugins

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const maxCapabilityBadges = 4

func pluginEntryAttrs(topDivider bool) []s.Attr {
	attrs := []s.Attr{s.Width(s.Fill)}
	if topDivider {
		lineSoft := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.LineSoft })
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft))
	}
	return attrs
}

func pluginRowAttrs() []s.Attr {
	r := theme.Reader()
	return []s.Attr{
		s.Width(s.Fill), s.Wrap(true), s.Padding(theme.Space12, theme.Space16),
		s.Align(s.Center), s.GapX(theme.Space12), s.GapY(theme.Space8),
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			hoverBg := cur.CardHover.Alpha(theme.Lerp(0.55, 0.45, cur.DarkMix))
			return s.Of(s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
		}),
	}
}

func buildBuiltinPluginRow(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview, topDivider bool) {
	danger := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Danger })
	id := item.ID
	buildPluginItemShell(m, st, host, item, topDivider, "plugin-", s.Center, func() {
		ui.DynamicOn(func() string {
			_ = st.pageRev.Get()
			if cur, ok := findPluginByID(st, host, m, id); ok {
				return strings.TrimSpace(cur.Reason)
			}
			return ""
		}, func(reason string) {
			if reason != "" {
				ui.Text(reason).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(danger))
			}
		})
	}, true)
}

func buildExternalPluginRow(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview, topDivider bool) {
	id := item.ID
	buildPluginItemShell(m, st, host, item, topDivider, "plugin-ext-", s.Start, func() {
		buildCapabilityBadges(item.ID, item.Capabilities, maxCapabilityBadges)
		ui.DynamicOn(func() pluginDiagKey {
			_ = st.pageRev.Get()
			if cur, ok := findPluginByID(st, host, m, id); ok {
				return makePluginDiagKey(cur)
			}
			return pluginDiagKey{}
		}, func(dk pluginDiagKey) {
			if !dk.present {
				return
			}
			if cur, ok := findPluginByID(st, host, m, id); ok {
				buildExternalDiagnosticLine(m, cur)
			}
		})
		buildPluginEnginesSection(m, st, host, item, false)
	}, false)
}

func buildPluginItemShell(
	m locales.Messages, st *State, host Host,
	item stateplugins.PluginOverview, topDivider bool,
	keyPrefix string, infoAlign s.Alignment, extraDetails func(), showAlwaysOn bool,
) {
	canOpenDetail := pluginCanOpenDetail(item, host)
	inkMuted := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.InkMuted })
	id := item.ID

	ui.Column().Key(keyPrefix + "item-" + item.ID).Style(pluginEntryAttrs(topDivider)...).Children(func() {
		ui.Row().Key(keyPrefix + "row-" + item.ID).Style(pluginRowAttrs()...).Children(func() {
			ui.Row().Style(s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(infoAlign), s.Gap(theme.Space12)).Children(func() {
				buildPluginLeadingIcon(item)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
					ui.DynamicOn(func() pluginTitleKey {
						_ = st.pageRev.Get()
						cur := item
						if found, ok := findPluginByID(st, host, m, id); ok {
							cur = found
						}
						return makePluginTitleKey(cur)
					}, func(pluginTitleKey) {
						cur := item
						if found, ok := findPluginByID(st, host, m, id); ok {
							cur = found
						}
						buildPluginTitleLine(m, cur)
					})
					if desc := strings.TrimSpace(item.Desc); desc != "" {
						ui.Text(desc).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
					}
					if extraDetails != nil {
						extraDetails()
					}
				})
			})

			if canOpenDetail || item.CanDisable || showAlwaysOn {
				ui.Row().Key(keyPrefix+"acts-"+item.ID).Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
					if canOpenDetail {
						buildPluginConfigButton(m, st, host, item)
					}
					if item.CanDisable {
						buildPluginToggleSwitch(m, st, host, item)
					} else if showAlwaysOn {
						display.Badge(display.BadgeSpec{
							Text: func() string { return m.SettingsPluginsAlwaysOn() },
							Tone: display.BadgeNeutral,
						})
					}
				})
			}
		})
	})
}

func buildPluginConfigButton(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview) {
	id := item.ID
	action.Button(action.ButtonSpec{
		Key:          "plugin-cfg-" + id,
		Label:        func() string { return m.SettingsPluginsConfigure() },
		TrailingIcon: icons.Chevron,
		Tone:         action.ToneOutline,
		Size:         action.SizeSM,
		OnClick: func() {
			st.OpenDetail(id)
			if host.OnOpenDetail != nil {
				host.OnOpenDetail(id)
			}
		},
	})
}

func buildPluginToggleSwitch(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview) {
	id := item.ID
	checked := ui.NewSignal(item.DesiredEnabled)
	firstSync := true
	ui.Watch(st.pageRev.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if cur, ok := findPluginByID(st, host, m, id); ok {
			on := cur.DesiredEnabled
			if checked.Peek() != on {
				checked.Set(on)
			}
		}
	})
	form.Switch("plugin-toggle-"+id, m.SettingsPluginsToggleLabel(item.Name), checked, func(on bool) {
		st.setError("")
		if host.SetEnabled == nil {
			checked.Set(!on)
			return
		}
		if err := host.SetEnabled(id, on); err != nil {
			checked.Set(!on)
			st.setError(m.SettingsPluginsToggleFailed(err.Error()))
			return
		}
		st.notifyPage()
	})
}

func buildPluginLeadingIcon(item stateplugins.PluginOverview) {
	buildPluginIconBadge(item, 30, 16, 15)
}

func buildPluginIconBadge(item stateplugins.PluginOverview, boxSize, brandSize, iconSize float32) {
	r := theme.Reader()
	ui.Box().Style(
		s.Width(boxSize), s.Height(boxSize), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		if item.Source != stateplugins.SourceBuiltin {
			brand := kit.BrandOfModel(item.ID, item.Name)
			if spec, ok := kit.BrandMarks[brand]; ok && spec.SVG != nil {
				// 复用 BuildModelBrandIcon，避免彩色品牌 SVG 被 ui.Icon 统一染成单色灰。
				kit.BuildModelBrandIcon(brand, brandSize)
				return
			}
		}
		icon := item.Icon
		if icon == nil {
			icon = icons.Box
		}
		ui.Icon(icon).Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
	})
}

type pluginTitleKey struct {
	name           string
	version        string
	status         stateplugins.PluginStatus
	desiredEnabled bool
	phase          string
	source         stateplugins.PluginSource
	category       stateplugins.PluginCategory
	runtime        string
	origin         string
	toolCount      int
}

func makePluginTitleKey(item stateplugins.PluginOverview) pluginTitleKey {
	return pluginTitleKey{
		name:           item.Name,
		version:        strings.TrimSpace(item.Version),
		status:         item.Status,
		desiredEnabled: item.DesiredEnabled,
		phase:          strings.ToLower(strings.TrimSpace(item.Phase)),
		source:         item.Source,
		category:       item.Category,
		runtime:        strings.TrimSpace(item.Runtime),
		origin:         strings.TrimSpace(item.Origin),
		toolCount:      item.ToolCount,
	}
}

type pluginDiagKey struct {
	present        bool
	status         stateplugins.PluginStatus
	desiredEnabled bool
	phase          string
	reason         string
}

func makePluginDiagKey(item stateplugins.PluginOverview) pluginDiagKey {
	return pluginDiagKey{
		present:        true,
		status:         item.Status,
		desiredEnabled: item.DesiredEnabled,
		phase:          strings.ToLower(strings.TrimSpace(item.Phase)),
		reason:         strings.TrimSpace(item.Reason),
	}
}

func buildPluginTitleLine(m locales.Messages, item stateplugins.PluginOverview) {
	r := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
		ui.Text(item.Name).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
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
					Key:  "plugin-runtime-" + item.ID,
					Text: func() string { return rtLabel },
					Tone: display.BadgeNeutral,
				})
			}
			if originLabel := externalOriginLabel(item.Origin); originLabel != "" {
				display.Badge(display.BadgeSpec{
					Key:      "plugin-origin-" + item.ID,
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

func buildCapabilityBadges(pluginID string, caps []string, maxCount int) {
	valid := make([]string, 0, len(caps))
	for _, raw := range caps {
		if capName := strings.TrimSpace(raw); capName != "" {
			valid = append(valid, capName)
		}
	}
	if len(valid) == 0 {
		return
	}
	shown := valid
	extra := 0
	if maxCount > 0 && len(valid) > maxCount {
		shown = valid[:maxCount]
		extra = len(valid) - maxCount
	}
	ui.Row().Key("plugin-caps-"+pluginID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4), s.Wrap(true)).Children(func() {
		for idx, capName := range shown {
			display.Badge(display.BadgeSpec{
				Key:      "plugin-cap-" + pluginID + "-" + strconv.Itoa(idx),
				Text:     func() string { return capName },
				Tone:     display.BadgeNeutral,
				Outlined: true,
				FontSize: theme.FontMicro,
			})
		}
		if extra > 0 {
			display.Badge(display.BadgeSpec{
				Key:      "plugin-cap-more-" + pluginID,
				Text:     func() string { return "+" + strconv.Itoa(extra) },
				Tone:     display.BadgeNeutral,
				FontSize: theme.FontMicro,
			})
		}
	})
}

func buildExternalDiagnosticLine(m locales.Messages, item stateplugins.PluginOverview) {
	reason := strings.TrimSpace(item.Reason)
	if reason == "" {
		return
	}
	code, explanation := formatExternalReason(reason, m)
	if code == "" && explanation == "" {
		return
	}
	ui.Row().Key("plugin-diag-"+item.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
		if code != "" {
			display.Badge(display.BadgeSpec{
				Key:  "plugin-reason-code-" + item.ID,
				Text: func() string { return code },
				Tone: externalDiagnosticTone(item, code),
			})
		}
		if explanation != "" {
			ui.Text(explanation).Style(
				s.FontSize(theme.FontCaption),
				s.LineHeight(1.4),
				s.TextColor(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.InkMuted })),
			)
		}
	})
}

func externalDiagnosticTone(item stateplugins.PluginOverview, code string) display.BadgeTone {
	if code == "quota_exceeded" {
		return display.BadgeWarning
	}
	if strings.EqualFold(strings.TrimSpace(item.Phase), "faulted") || item.Status == stateplugins.StatusUnavailable {
		return display.BadgeDanger
	}
	return display.BadgeWarning
}

func externalRuntimeLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "node":
		return "Node"
	case "native-bin":
		return "Native"
	default:
		return strings.TrimSpace(raw)
	}
}

func externalOriginLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "local", "env", "market":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return strings.TrimSpace(raw)
	}
}

func pluginPhaseBadge(item stateplugins.PluginOverview, m locales.Messages) (string, display.BadgeTone) {
	switch strings.ToLower(strings.TrimSpace(item.Phase)) {
	case "ready":
		return m.SettingsPluginsStatusEnabled(), display.BadgeSuccess
	case "starting":
		return m.ExtStateConnecting(), display.BadgeInfo
	case "degraded":
		return m.SettingsPluginsStatusUnavailable(), display.BadgeWarning
	case "faulted":
		return m.ExtMarketStatusLoadFailed(), display.BadgeDanger
	case "stopped":
		if item.DesiredEnabled {
			return m.ToolStatusStopped(), display.BadgeNeutral
		}
		return m.SettingsPluginsStatusDisabled(), display.BadgeNeutral
	default:
		return pluginStatusBadge(item.Status, m)
	}
}

func pluginStatusBadge(status stateplugins.PluginStatus, m locales.Messages) (string, display.BadgeTone) {
	switch status {
	case stateplugins.StatusEnabled:
		return m.SettingsPluginsStatusEnabled(), display.BadgeSuccess
	case stateplugins.StatusUnavailable:
		return m.SettingsPluginsStatusUnavailable(), display.BadgeDanger
	default:
		return m.SettingsPluginsStatusDisabled(), display.BadgeNeutral
	}
}

func pluginCategoryLabel(cat stateplugins.PluginCategory, m locales.Messages) string {
	switch cat {
	case stateplugins.CategoryWorkspace:
		return m.SettingsPluginsCategoryWorkspace()
	case stateplugins.CategoryCollaboration:
		return m.SettingsPluginsCategoryCollaboration()
	case stateplugins.CategoryWorkflow:
		return m.SettingsPluginsCategoryWorkflow()
	case stateplugins.CategoryAppearance:
		return m.SettingsPluginsCategoryAppearance()
	case stateplugins.CategoryExtension:
		return m.SettingsPluginsCategoryExtension()
	default:
		return ""
	}
}

func formatExternalReason(raw string, m locales.Messages) (code, detail string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		head, rest, hasColon := strings.Cut(trimmed, ":")
		candidate := strings.TrimSpace(head)
		if !hasColon && !strings.ContainsAny(trimmed, " \t") {
			code = trimmed
		} else if hasColon && candidate != "" && !strings.ContainsAny(candidate, " \t") {
			code = candidate
			detail = strings.TrimSpace(rest)
		} else {
			detail = trimmed
		}
	}

	en := m.SettingsPluginsStatusEnabled() == "Enabled"
	switch code {
	case "isolation_unavailable":
		return code, m.SettingsPluginsReasonIsolation()
	case "untrusted":
		return code, m.SettingsPluginsReasonUntrusted()
	case "dependency_missing":
		return code, formatKnownReason(en,
			"Missing required dependency service or plugin. Install and enable it first.",
			"缺少必需的依赖服务或关联插件，请先安装并启用对应依赖。", detail)
	case "quota_exceeded":
		return code, formatKnownReason(en,
			"Plugin exceeded runtime quota or resident limit. Retry later or disable unused plugins.",
			"插件超出运行配额或常驻实例上限，请稍后重试或停用空闲插件。", detail)
	default:
		return code, detail
	}
}

func formatKnownReason(en bool, enBase, zhBase, detail string) string {
	base := zhBase
	if en {
		base = enBase
	}
	if detail == "" {
		return base
	}
	if en {
		return base + " (" + detail + ")"
	}
	return base + "（" + detail + "）"
}
