// rows.go 渲染内置与外部插件列表行（启停开关、进入详情配置按钮、运行时/来源/权限摘要徽标与外部错误诊断）。
package plugins

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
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
			if cur, ok := findPluginByID(catalogOf(host, m), id); ok {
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
			if cur, ok := findPluginByID(catalogOf(host, m), id); ok {
				return makePluginDiagKey(cur)
			}
			return pluginDiagKey{}
		}, func(dk pluginDiagKey) {
			if !dk.present {
				return
			}
			if cur, ok := findPluginByID(catalogOf(host, m), id); ok {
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
				buildPluginLeadingIcon(item.Icon)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
					ui.DynamicOn(func() pluginTitleKey {
						_ = st.pageRev.Get()
						cur := item
						if found, ok := findPluginByID(catalogOf(host, m), id); ok {
							cur = found
						}
						return makePluginTitleKey(cur)
					}, func(pluginTitleKey) {
						cur := item
						if found, ok := findPluginByID(catalogOf(host, m), id); ok {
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
		if cur, ok := findPluginByID(catalogOf(host, m), id); ok {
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

func buildPluginLeadingIcon(icon *ui.SVG) {
	if icon == nil {
		icon = icons.Box
	}
	r := theme.Reader()
	ui.Box().Style(
		s.Width(30), s.Height(30), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(15), s.Height(15), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
	})
}

type pluginTitleKey struct {
	name              string
	version           string
	status            stateplugins.PluginStatus
	desiredEnabled    bool
	phase             string
	localTrustPending bool
	source            stateplugins.PluginSource
	category          stateplugins.PluginCategory
	runtime           string
	execution         string
	trustSource       string
	origin            string
	toolCount         int
}

func makePluginTitleKey(item stateplugins.PluginOverview) pluginTitleKey {
	return pluginTitleKey{
		name:              item.Name,
		version:           strings.TrimSpace(item.Version),
		status:            item.Status,
		desiredEnabled:    item.DesiredEnabled,
		phase:             strings.ToLower(strings.TrimSpace(item.Phase)),
		localTrustPending: item.LocalTrustPending,
		source:            item.Source,
		category:          item.Category,
		runtime:           strings.TrimSpace(item.Runtime),
		execution:         strings.ToLower(strings.TrimSpace(item.Execution)),
		trustSource:       strings.ToLower(strings.TrimSpace(item.TrustSource)),
		origin:            strings.TrimSpace(item.Origin),
		toolCount:         item.ToolCount,
	}
}

type pluginDiagKey struct {
	present           bool
	status            stateplugins.PluginStatus
	desiredEnabled    bool
	phase             string
	reason            string
	localTrustPending bool
}

func makePluginDiagKey(item stateplugins.PluginOverview) pluginDiagKey {
	return pluginDiagKey{
		present:           true,
		status:            item.Status,
		desiredEnabled:    item.DesiredEnabled,
		phase:             strings.ToLower(strings.TrimSpace(item.Phase)),
		reason:            strings.TrimSpace(item.Reason),
		localTrustPending: item.LocalTrustPending,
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
			if execLabel, execTone := externalExecutionBadge(item, m); execLabel != "" {
				display.Badge(display.BadgeSpec{
					Key:      "plugin-exec-" + item.ID,
					Text:     func() string { return execLabel },
					Tone:     execTone,
					Outlined: execTone == display.BadgeNeutral,
				})
			}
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
	if reason == "" && !item.LocalTrustPending {
		return
	}
	code, explanation := formatExternalReason(reason, item.LocalTrustPending, m)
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
	switch code {
	case "local_approval_required", "local_digest_changed", "quota_exceeded":
		return display.BadgeWarning
	}
	if (strings.EqualFold(strings.TrimSpace(item.Phase), "faulted") || item.Status == stateplugins.StatusUnavailable) && !item.LocalTrustPending {
		return display.BadgeDanger
	}
	return display.BadgeWarning
}

func externalExecutionBadge(item stateplugins.PluginOverview, m locales.Messages) (string, display.BadgeTone) {
	if strings.EqualFold(strings.TrimSpace(item.Execution), "direct") {
		switch strings.ToLower(strings.TrimSpace(item.TrustSource)) {
		case "official_key":
			return m.SettingsPluginsExecOfficialDirect(), display.BadgeInfo
		case "local_fingerprint":
			return m.SettingsPluginsExecLocalDirect(), display.BadgeWarning
		default:
			return m.SettingsPluginsExecDirectPending(), display.BadgeWarning
		}
	}
	return m.SettingsPluginsExecSandbox(), display.BadgeNeutral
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
		if item.LocalTrustPending {
			return m.ExtMarketStatusPendingTrust(), display.BadgeWarning
		}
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

func formatExternalReason(raw string, localTrustPending bool, m locales.Messages) (code, detail string) {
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
	if code == "untrusted" && (detail == "local_approval_required" || detail == "local_digest_changed") {
		code = detail
		detail = ""
	}
	if (code == "" || code == "untrusted") && localTrustPending {
		code = "local_approval_required"
		detail = ""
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
	case "local_approval_required":
		return code, formatKnownReason(en,
			"Local or development plugin requires permission and fingerprint approval before enabling.",
			"本地或开发插件需先通过权限与指纹审阅后才能启用。", detail)
	case "local_digest_changed":
		return code, formatKnownReason(en,
			"Local plugin files changed since last approval and require re-approval.",
			"检测到本地插件文件指纹已变更，已挂起等待重新审阅确认。", detail)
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
