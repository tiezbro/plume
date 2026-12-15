// page.go 渲染「设置 › 插件」页面总框架：负责列表页（内置/外部插件分组）与单插件二级配置详情页之间的切换。
package plugins

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func catalogOf(st *State, host Host, m locales.Messages) []stateplugins.PluginOverview {
	items, _ := st.catalogSnapshot(host, m)
	return items
}

func splitPluginsBySource(all []stateplugins.PluginOverview) (builtins, externals []stateplugins.PluginOverview) {
	for _, item := range all {
		if item.Source == stateplugins.SourceExternal {
			externals = append(externals, item)
		} else {
			builtins = append(builtins, item)
		}
	}
	return builtins, externals
}

func pluginGroupStructKey(items []stateplugins.PluginOverview, host Host) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(item.ID)
		if item.CanDisable {
			b.WriteByte('d')
		}
		if pluginCanOpenDetail(item, host) {
			b.WriteByte('s')
		}
	}
	return b.String()
}

// BuildPage 渲染「设置 › 插件」统一管理页；选中插件时渲染完整宽度的二级配置详情页，否则渲染内置与外部插件分组列表。
func BuildPage(m locales.Messages, st *State, host Host) {
	if st == nil {
		st = &State{}
	}
	st.ensureSignals()
	st.invalidateCatalogCache()
	c := ui.Current()
	r := theme.Reader()
	detailReveal := motion.NewContentReveal(motion.RevealContent)
	lastSel := ui.Untrack(st.selectedSig.Get)
	firstSel := true
	ui.Watch(st.selectedSig.Get, func(next, _ string) {
		if firstSel {
			firstSel = false
			lastSel = next
			return
		}
		if next == lastSel {
			return
		}
		dir := 1
		if next == "" {
			dir = -1
		}
		lastSel = next
		detailReveal.Trigger(dir, r.Peek().Reduced)
	})

	ui.Column().Key("plugins-detail-reveal").Style(
		s.Width(s.Fill),
		detailReveal.Attr(),
	).Children(func() {
		ui.DynamicOn(func() string {
			sel := st.selectedSig.Get()
			if sel == "" {
				return ""
			}
			_ = st.pageRev.Get()
			if item, ok := findPluginByID(st, host, m, sel); ok && pluginCanOpenDetail(item, host) {
				return sel
			}
			// 目标插件已卸载或不再支持配置时立即清字段回退列表，并延后同步信号避免视图构建期内写信号。
			st.SelectedPluginID = ""
			c.Post(func() {
				if st.selectedSig != nil && st.selectedSig.Peek() != st.SelectedPluginID {
					st.selectedSig.Set(st.SelectedPluginID)
				}
			})
			return ""
		}, func(detailID string) {
			if detailID != "" {
				if item, ok := findPluginByID(st, host, m, detailID); ok {
					buildPluginDetailPage(m, st, host, item)
					return
				}
			}

			ui.Column().Key("plugins-page").Style(s.Width(s.Fill), s.Gap(22)).Children(func() {
				table.PageHeader(table.PageHeaderSpec{
					Key:      "plugins-header",
					Icon:     icons.Box,
					Title:    func() string { return m.SettingsPluginsTitle() },
					Subtitle: func() string { return m.SettingsPluginsSubtitle() },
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

				buildPluginGroup("builtin", m.SettingsPluginsSectionBuiltin(), func() int {
					_ = st.pageRev.Get()
					b, _ := splitPluginsBySource(catalogOf(st, host, m))
					return len(b)
				}, func() {
					ui.DynamicOn(func() string {
						_ = st.pageRev.Get()
						b, _ := splitPluginsBySource(catalogOf(st, host, m))
						return pluginGroupStructKey(b, host)
					}, func(string) {
						builtins, _ := splitPluginsBySource(catalogOf(st, host, m))
						if len(builtins) == 0 {
							buildEmptyPluginRow("plugins-empty-builtin", icons.Box, m.SettingsPluginsEmptyBuiltin(), false)
							return
						}
						for idx, item := range builtins {
							buildBuiltinPluginRow(m, st, host, item, idx > 0)
						}
					})
				})

				buildPluginGroup("external", m.SettingsPluginsSectionExternal(), func() int {
					_ = st.pageRev.Get()
					_, ext := splitPluginsBySource(catalogOf(st, host, m))
					return len(ext)
				}, func() {
					hasAutoUpdate := host.OnToggleMarketAutoUpdate != nil
					if hasAutoUpdate {
						buildMarketAutoUpdateRow(m, st, host)
					}
					ui.DynamicOn(func() string {
						_ = st.pageRev.Get()
						_, ext := splitPluginsBySource(catalogOf(st, host, m))
						return pluginGroupStructKey(ext, host)
					}, func(string) {
						_, externals := splitPluginsBySource(catalogOf(st, host, m))
						if len(externals) == 0 {
							buildEmptyPluginRow("plugins-empty-external", icons.Shield, m.SettingsPluginsEmptyExternal(), hasAutoUpdate)
							return
						}
						for idx, item := range externals {
							buildExternalPluginRow(m, st, host, item, hasAutoUpdate || idx > 0)
						}
					})
				})
			})
		})
	})
}

func findPluginByID(st *State, host Host, m locales.Messages, id string) (stateplugins.PluginOverview, bool) {
	_, byID := st.catalogSnapshot(host, m)
	item, ok := byID[id]
	return item, ok
}

func buildPluginGroup(key, title string, countFn func() int, body func()) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Key("plugins-grp-"+key).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.Space2), s.Gap(theme.Space8)).Children(func() {
			ui.Text(title).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(inkMuted))
			ui.DynamicOn(countFn, func(count int) {
				if count > 0 {
					display.Badge(display.BadgeSpec{
						Text: func() string { return strconv.Itoa(count) },
						Tone: display.BadgeNeutral,
					})
				}
			})
		})
		ui.Column().Key("plugins-card-"+key).Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg := s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)
				bd := s.RGBA(15, 23, 42, 0.055).Mix(cur.LineSoft, cur.DarkMix)
				return s.Of(s.Radius(14), s.Background(bg), s.BorderColor(bd), theme.CardShadowAttr(cur.DarkMix))
			}),
		).Children(body)
	})
}

func buildMarketAutoUpdateRow(m locales.Messages, st *State, host Host) {
	readEnabled := func() bool {
		if host.MarketAutoUpdateEnabled != nil {
			return host.MarketAutoUpdateEnabled()
		}
		return true
	}
	checked := ui.NewSignal(readEnabled())
	firstSync := true
	ui.Watch(st.pageRev.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		on := readEnabled()
		if checked.Peek() != on {
			checked.Set(on)
		}
	})
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Row().Key("plugins-market-autoupdate-row").Style(pluginRowAttrs()...).Children(func() {
		ui.Row().Style(s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			buildPluginLeadingIcon(icons.RefreshCw)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
				ui.Text(m.SettingsPluginsAutoUpdateTitle()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				ui.Text(m.SettingsPluginsAutoUpdateDetail()).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
			})
		})
		form.Switch("plugins-market-autoupdate-switch", m.SettingsPluginsAutoUpdateTitle(), checked, func(on bool) {
			if host.OnToggleMarketAutoUpdate != nil {
				host.OnToggleMarketAutoUpdate(on)
			}
			st.notifyPage()
		})
	})
}

func buildEmptyPluginRow(key string, icon *ui.SVG, text string, topDivider bool) {
	r := theme.Reader()
	attrs := []s.Attr{s.Width(s.Fill), s.Padding(theme.Space16, theme.Space16), s.Gap(theme.Space10), s.Align(s.Center)}
	if topDivider {
		lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft))
	}
	ui.Row().Key(key).Style(attrs...).Children(func() {
		ui.Box().Style(
			s.Width(28), s.Height(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated))
			}),
		).Children(func() {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		})
		ui.Text(text).Style(
			s.FontSize(theme.FontCaption),
			s.LineHeight(1.5),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.Grow(1), s.MinWidth(0),
		)
	})
}
