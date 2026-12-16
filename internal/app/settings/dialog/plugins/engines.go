// engines.go 渲染外部智能体引擎插件的探测摘要（CLI 状态、已探测模型数、斜杠命令数、最近探测错误）与强制重探按钮。
package plugins

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type engineEntrySnap struct {
	status       string
	modelCount   int
	commandCount int
	fromCache    bool
	probing      bool
	errMsg       string
	enabled      bool
	hasRefresh   bool
}

func findPluginEngine(
	st *State,
	host Host,
	m locales.Messages,
	pluginID, agentID string,
	fallbackItem stateplugins.PluginOverview,
	fallbackEng stateplugins.PluginEngineOverview,
) (stateplugins.PluginOverview, stateplugins.PluginEngineOverview) {
	if cur, ok := findPluginByID(st, host, m, pluginID); ok {
		for _, e := range cur.Engines {
			if e.AgentID == agentID {
				return cur, e
			}
		}
		return cur, fallbackEng
	}
	return fallbackItem, fallbackEng
}

func pluginEnginesStructKey(engines []stateplugins.PluginEngineOverview) string {
	if len(engines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, eng := range engines {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(eng.AgentID)
	}
	return b.String()
}

func buildPluginEnginesSection(m locales.Messages, st *State, host Host, item stateplugins.PluginOverview, detailMode bool) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	id := item.ID
	liveItem := func() stateplugins.PluginOverview {
		if found, ok := findPluginByID(st, host, m, id); ok {
			return found
		}
		return item
	}
	// 按引擎 AgentID 结构键响应式挂载，使插件在列表页或详情页内启用/授信后无需二次进页即刻呈现引擎区块。
	ui.DynamicOn(func() string {
		_ = st.pageRev.Get()
		return pluginEnginesStructKey(liveItem().Engines)
	}, func(structKey string) {
		if structKey == "" {
			return
		}
		cur := liveItem()
		if len(cur.Engines) == 0 {
			return
		}
		if detailMode {
			ui.Column().Key("plugin-detail-engines-"+cur.ID).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Padding(0, theme.Space2)).Children(func() {
					ui.Icon(icons.Terminal).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted))
					ui.Text(m.SettingsPluginsEngineTitle()).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted),
					)
				})
				ui.Column().Key("plugin-detail-engines-card-"+cur.ID).Style(
					s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
					}),
				).Children(func() {
					for idx, eng := range cur.Engines {
						buildPluginEngineEntry(m, st, host, cur, eng, "plugin-detail-eng-", true, idx > 0)
					}
				})
			})
			return
		}
		ui.Column().Key("plugin-row-engines-"+cur.ID).Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space8), s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := cur.Elevated.Alpha(theme.Lerp(0.55, 0.45, cur.DarkMix))
				return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.BorderColor(cur.LineSoft))
			}),
		).Children(func() {
			for idx, eng := range cur.Engines {
				buildPluginEngineEntry(m, st, host, cur, eng, "plugin-row-eng-", false, idx > 0)
			}
		})
	})
}

func buildPluginEngineEntry(
	m locales.Messages, st *State, host Host,
	item stateplugins.PluginOverview, eng stateplugins.PluginEngineOverview,
	keyPrefix string, detailMode, topDivider bool,
) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	aid := eng.AgentID
	pid := item.ID
	engineCount := len(item.Engines)

	attrs := []s.Attr{s.Width(s.Fill), s.Gap(theme.Space8)}
	if detailMode {
		attrs = append(attrs, s.Padding(theme.Space12, theme.Space16))
	} else if topDivider {
		attrs = append(attrs, s.Padding(theme.Space8, 0, 0, 0))
	}
	if topDivider {
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })))
	}

	readSnap := func() (engineEntrySnap, stateplugins.PluginEngineOverview) {
		curItem, curEng := findPluginEngine(st, host, m, pid, aid, item, eng)
		errMsg := strings.TrimSpace(st.probeError(aid))
		if errMsg == "" {
			errMsg = strings.TrimSpace(curEng.LastError)
		}
		return engineEntrySnap{
			status:       curEng.Status,
			modelCount:   curEng.ModelCount,
			commandCount: curEng.CommandCount,
			fromCache:    curEng.FromCache,
			probing:      st.isProbing(aid),
			errMsg:       errMsg,
			enabled:      curItem.DesiredEnabled,
			hasRefresh:   curEng.Refresh != nil,
		}, curEng
	}

	ui.Column().Key(keyPrefix + aid).Style(attrs...).Children(func() {
		ui.DynamicOn(func() engineEntrySnap {
			_ = st.pageRev.Get()
			snap, _ := readSnap()
			return snap
		}, func(snap engineEntrySnap) {
			_, curEng := readSnap()
			statusLabel, statusTone := engineStatusBadge(snap.status, snap.errMsg, m)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.GapX(theme.Space8), s.GapY(theme.Space6), s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
					if detailMode || engineCount > 1 {
						name := strings.TrimSpace(curEng.DisplayName)
						if name == "" {
							name = aid
						}
						ui.Text(name).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
					}
					display.Badge(display.BadgeSpec{
						Key:  keyPrefix + "status-" + aid,
						Text: func() string { return statusLabel },
						Tone: statusTone,
						Dot:  true,
					})
					display.Badge(display.BadgeSpec{
						Key:  keyPrefix + "models-" + aid,
						Text: func() string { return m.SettingsPluginsEngineModelCount(snap.modelCount) },
						Tone: display.BadgeNeutral,
					})
					display.Badge(display.BadgeSpec{
						Key:  keyPrefix + "cmds-" + aid,
						Text: func() string { return m.SettingsPluginsEngineCommandCount(snap.commandCount) },
						Tone: display.BadgeNeutral,
					})
					if snap.fromCache {
						display.Badge(display.BadgeSpec{
							Key:      keyPrefix + "cached-" + aid,
							Text:     func() string { return m.SettingsPluginsEngineCachedBadge() },
							Tone:     display.BadgeNeutral,
							Outlined: true,
						})
					}
				})

				probeLabel := m.SettingsPluginsEngineProbe()
				if snap.probing {
					probeLabel = m.SettingsPluginsEngineProbing()
				}
				refresh := curEng.Refresh
				action.Button(action.ButtonSpec{
					Key:      keyPrefix + "probe-" + aid,
					Label:    func() string { return probeLabel },
					Icon:     icons.RefreshCw,
					Tone:     action.ToneOutline,
					Size:     action.SizeSM,
					Disabled: func() bool { return snap.probing || !snap.hasRefresh || !snap.enabled },
					OnClick: func() {
						if refresh == nil || st.isProbing(aid) {
							return
						}
						st.setProbing(aid, true)
						st.setProbeError(aid, "")
						st.notifyPage()
						refresh(func(err error) {
							st.setProbing(aid, false)
							if err != nil {
								st.setProbeError(aid, err.Error())
							} else {
								st.setProbeError(aid, "")
							}
							st.notifyPage()
						})
					},
				})
			})

			if snap.errMsg != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    keyPrefix + "err-" + aid,
					Tone:   feedback.BannerDanger,
					Icon:   icons.CircleAlert,
					Detail: func() string { return snap.errMsg },
				})
			}
		})
	})
}

func engineStatusBadge(status, errMsg string, m locales.Messages) (string, display.BadgeTone) {
	if errMsg != "" || strings.EqualFold(strings.TrimSpace(status), "error") {
		return m.SettingsPluginsEngineStatusError(), display.BadgeDanger
	}
	if strings.EqualFold(strings.TrimSpace(status), "ready") {
		return m.SettingsPluginsEngineStatusReady(), display.BadgeSuccess
	}
	return m.SettingsPluginsEngineStatusIdle(), display.BadgeNeutral
}
