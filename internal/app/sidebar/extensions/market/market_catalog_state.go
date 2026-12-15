// market_catalog_state.go 合并在线目录安装记录、本机多来源插件发现与宿主运行时状态，
// 提供目录卡片/过期计数事实源，并渲染已安装插件来源卡片（市场 / 本地上传 / 开发路径 / 内置）。
package market

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// CatalogItemState 描述单张市场目录卡片合并市场记录、本机来源与运行态后的生效状态。
type CatalogItemState struct {
	Installed    bool
	Origin       coremarket.PluginOrigin
	CanUpdate    bool
	Disabled     bool
	PendingTrust bool
	Failed       bool
}

// ResolveCatalogItemState 合并在线市场 installed.json、ResolvePluginSources 与宿主 PluginMeta，
// 返回目录卡片应展示的安装、更新与启停/加载失败状态。
func ResolveCatalogItemState(
	snap coremarket.CatalogSnapshot,
	entry coremarket.Entry,
	sources []coremarket.ResolvedPluginSource,
	pluginMeta map[string]stateext.InstalledPluginMeta,
) CatalogItemState {
	_, marketInstalled := snap.IsInstalled(entry.ID)
	if entry.Kind != coremarket.KindPlugin {
		if !marketInstalled {
			return CatalogItemState{}
		}
		return CatalogItemState{
			Installed: true,
			Origin:    coremarket.OriginMarket,
			CanUpdate: snap.IsOutdated(entry) && entry.CanDirectInstall(),
		}
	}

	src, hasSrc := findResolvedPluginSource(sources, entry.ID)
	meta, hasMeta := pluginMeta[entry.ID]
	metaPresent := hasMeta && (strings.TrimSpace(meta.Dir) != "" ||
		strings.TrimSpace(meta.Origin) != "" ||
		strings.TrimSpace(meta.Status) != "" ||
		strings.TrimSpace(meta.Phase) != "" ||
		meta.DesiredEnabled)
	if !marketInstalled && !hasSrc && !metaPresent {
		return CatalogItemState{}
	}

	origin := resolveActivePluginOrigin(src, hasSrc, meta, hasMeta, marketInstalled)
	marketActive := origin == "" || origin == coremarket.OriginMarket
	out := CatalogItemState{
		Installed: true,
		Origin:    origin,
		CanUpdate: marketInstalled && marketActive && snap.IsOutdated(entry) && entry.CanDirectInstall(),
	}
	if hasMeta {
		status := strings.ToLower(strings.TrimSpace(meta.Status))
		phase := strings.ToLower(strings.TrimSpace(meta.Phase))
		switch phase {
		case "faulted", "degraded":
			if meta.LocalTrustPending {
				out.PendingTrust = true
			} else {
				out.Failed = true
			}
		case "stopped":
			if meta.LocalTrustPending {
				out.PendingTrust = true
			} else if !meta.DesiredEnabled && status != "enabled" {
				out.Disabled = true
			}
		case "ready", "starting":
			if meta.LocalTrustPending {
				out.PendingTrust = true
			}
		default:
			switch status {
			case "disabled":
				out.Disabled = true
			case "unavailable":
				if meta.LocalTrustPending {
					out.PendingTrust = true
				} else {
					out.Failed = true
				}
			case "":
				if meta.LocalTrustPending {
					out.PendingTrust = true
				}
			}
		}
	}
	return out
}

// CountOutdatedEntriesForSources 统计目录快照中存在可用更新的条目数，排除已被本地/开发/内置来源覆盖的市场插件。
func CountOutdatedEntriesForSources(snap coremarket.CatalogSnapshot, sources []coremarket.ResolvedPluginSource) int {
	n := 0
	for _, e := range snap.Entries {
		if !snap.IsOutdated(e) {
			continue
		}
		if e.Kind == coremarket.KindPlugin && isShadowedByNonMarket(sources, e.ID) {
			continue
		}
		n++
	}
	return n
}

func hasCatalogOriginBadge(origin coremarket.PluginOrigin) bool {
	return origin == coremarket.OriginLocal || origin == coremarket.OriginEnvPath || origin == coremarket.OriginBuiltin
}

// CatalogOriginLabel 返回非市场来源在目录卡片上的区分徽标文案；市场版或未知来源返回空字符串。
func CatalogOriginLabel(origin coremarket.PluginOrigin) string {
	switch origin {
	case coremarket.OriginLocal:
		return locales.ExtMarketOriginBadgeLocal()
	case coremarket.OriginEnvPath:
		return locales.ExtMarketOriginBadgeDev()
	case coremarket.OriginBuiltin:
		return locales.ExtMarketOriginBadgeBuiltin()
	default:
		return ""
	}
}

// DetailInstalledBannerText 返回详情页已安装状态条的简洁来源说明。
func DetailInstalledBannerText(origin coremarket.PluginOrigin) string {
	switch origin {
	case coremarket.OriginLocal:
		return locales.ExtMarketBannerLocal()
	case coremarket.OriginEnvPath:
		return locales.ExtMarketBannerDevPath()
	case coremarket.OriginBuiltin:
		return locales.ExtMarketBannerBuiltin()
	default:
		return locales.ExtMarketBannerInstalled()
	}
}

func resolveActivePluginOrigin(
	src coremarket.ResolvedPluginSource, hasSrc bool,
	meta stateext.InstalledPluginMeta, hasMeta bool,
	marketInstalled bool,
) coremarket.PluginOrigin {
	if hasSrc && src.Origin != "" {
		return src.Origin
	}
	if hasMeta {
		if orig := coremarket.PluginOrigin(strings.TrimSpace(meta.Origin)); orig != "" {
			return orig
		}
	}
	if marketInstalled {
		return coremarket.OriginMarket
	}
	return ""
}

func isShadowedByNonMarket(sources []coremarket.ResolvedPluginSource, id string) bool {
	src, ok := findResolvedPluginSource(sources, id)
	return ok && src.Origin != "" && src.Origin != coremarket.OriginMarket
}

func findResolvedPluginSource(sources []coremarket.ResolvedPluginSource, id string) (coremarket.ResolvedPluginSource, bool) {
	for _, src := range sources {
		if src.ID == id {
			return src, true
		}
	}
	return coremarket.ResolvedPluginSource{}, false
}

// PluginSourceCardCallbacks 聚合已安装插件来源卡片触发的详情跳转与本地卸载回调。
type PluginSourceCardCallbacks struct {
	OnOpenDetail     func(id string)
	OnUninstallLocal func(pluginID string) error
}

// BuildPluginSourceCard 渲染已安装插件来源卡片，支持点击进入详情页，对本地上传插件提供卸载本地版（及恢复市场版）操作按钮。
func BuildPluginSourceCard(
	st *stateext.HubState,
	src coremarket.ResolvedPluginSource, cb PluginSourceCardCallbacks,
) {
	originFn := locales.ExtMarketSourceMarket
	switch src.Origin {
	case coremarket.OriginLocal:
		originFn = locales.ExtMarketSourceLocal
	case coremarket.OriginEnvPath:
		originFn = locales.ExtMarketSourceDevPath
	case coremarket.OriginBuiltin:
		originFn = locales.ExtMarketSourceBuiltin
	}
	shadowsMarket := false
	for _, sh := range src.Shadows {
		if strings.HasPrefix(sh, string(coremarket.OriginMarket)+":") {
			shadowsMarket = true
			break
		}
	}

	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	id := src.ID
	var openDetail func()
	if cb.OnOpenDetail != nil {
		openDetail = func() { cb.OnOpenDetail(id) }
	}
	card := ui.Column().Key("ext-plugin-src-"+id).Group().Style(
		s.Width(s.Fill), s.Height(ArcGalleryCardH),
		s.Padding(16, 18, 14, 18),
		s.Radius(func() float32 { return r.Get().RCard }),
		ArcGalleryCardStyle(nil),
	)
	card.Children(func() {
		// Band 1：左上 22×22 精致小图标，右上无框来源微标与覆盖提示。
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
			BuildGalleryIcon(id, st.Market.IconForEntryOrID(id, src.Dir, ""), nil)
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
				if shadowsMarket {
					BuildGalleryMetaTag(r, icons.Layers, locales.ExtMarketOverridesMarket, func(cur theme.Palette) s.Color { return cur.Warning }, false)
				}
				BuildGalleryMetaTag(r, icons.Box, originFn, func(cur theme.Palette) s.Color { return cur.Accent }, false)
			})
		})

		// Band 2：左对齐标题与 2 行路径/兼容说明。
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(5)).Children(func() {
			titleSpec := primitive.ClickableBoxSpec{
				Key:       "ext-plugin-src-open-" + id,
				Label:     func() string { return id },
				Tone:      primitive.ToneBare,
				FillWidth: true,
				Align:     s.Stretch,
				OnClick:   openDetail,
				Children: func(_ primitive.InteractiveState) {
					ui.Text(id).Style(
						s.Font("monospace"), s.FontSize(arcGalleryTitle), s.FontWeight(theme.WeightSemibold),
						s.TextColor(ink), s.SingleLine(true), s.Width(s.Fill),
					)
				},
			}
			if openDetail == nil {
				titleSpec.ExtraStyle = []s.Attr{s.Cursor(s.CursorDefault)}
			}
			primitive.ClickableBox(titleSpec)

			detail := src.Dir
			if src.SDKCompat.Notice != "" {
				detail = src.SDKCompat.Notice
			}
			if detail != "" {
				if openDetail != nil {
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:       "ext-plugin-src-desc-" + id,
						Label:     func() string { return locales.ExtMarketViewDetailNamed(id) },
						Tone:      primitive.ToneBare,
						FillWidth: true,
						Align:     s.Stretch,
						OnClick:   openDetail,
						Children: func(_ primitive.InteractiveState) {
							ui.Text(detail).Style(s.FontSize(theme.FontControl), s.LineHeight(1.48), s.TextColor(inkMuted), s.MaxLines(2), s.Width(s.Fill))
						},
					})
				} else {
					ui.Text(detail).Style(s.FontSize(theme.FontControl), s.LineHeight(1.48), s.TextColor(inkMuted), s.MaxLines(2))
				}
			}
		})

		// Band 3：留白 + 底栏（左来源元信息，右本地卸载操作悬停/聚焦浮现）。
		ui.Spacer().Style(s.MinHeight(12))
		ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
			BuildGalleryMetaTag(r, icons.Folder, func() string { return string(src.Origin) }, nil, true)
			if src.Origin == coremarket.OriginLocal && cb.OnUninstallLocal != nil {
				btnLabelFn, btnIcon := locales.ExtMarketUninstallLocal, icons.Trash2
				if shadowsMarket {
					btnLabelFn, btnIcon = locales.ExtMarketUninstallLocalRestore, icons.RotateCcw
				}
				BuildGalleryActionReveal("ext-plugin-src-act-"+id, false, func() {
					action.Button(action.ButtonSpec{
						Key:   "ext-plugin-uninstall-local-" + id,
						Label: btnLabelFn,
						Icon:  btnIcon,
						Tone:  action.ToneDangerOutline,
						Size:  action.SizeSM,
						OnClick: func() {
							if err := cb.OnUninstallLocal(id); err != nil {
								st.ActionError = err.Error()
							}
							SyncHubState(st)
						},
					})
				})
			}
		})
	})
}

func buildCatalogCardFooter(r ui.Reader[theme.Palette], item coremarket.Entry, otherLabel string) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	if item.Kind == coremarket.KindSkill {
		skillsCount := item.SkillsCount
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space10)).Children(func() {
			if skillsCount > 0 {
				ui.Row().Style(s.Align(s.Center), s.Gap(3), s.NoShrink(true)).Children(func() {
					ui.Icon(icons.Layers).Style(s.Width(11), s.Height(11), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Text(func() string { return locales.ExtMarketSkillsCount(skillsCount) }).
						Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true))
				})
			}
			if item.Author != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(3), s.MinWidth(0), s.Shrink(1)).Children(func() {
					ui.Icon(icons.User).Style(s.Width(11), s.Height(11), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Text(item.Author).Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true))
				})
			}
			if cat := strings.TrimSpace(item.Category); cat != "" && cat != coremarket.UnfiledCategory {
				ui.Text(cat).Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
			}
		})
		return
	}
	if item.Author != "" || (item.Category != "" && item.Category != coremarket.UnfiledCategory) {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			if item.Author != "" {
				ui.Text(item.Author).Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.Shrink(1))
			}
			if cat := strings.TrimSpace(item.Category); cat != "" && cat != coremarket.UnfiledCategory && (otherLabel == "" || cat != otherLabel) {
				ui.Text(cat).Style(s.FontSize(marketFontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
			}
		})
	}
}

// RuntimeDisplayLabel 将清单运行轨道键归一化为可读徽标文案（Node / Native）。
func RuntimeDisplayLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case coremarket.RuntimeNode:
		return "Node"
	case coremarket.RuntimeNativeBin:
		return "Native"
	default:
		return strings.TrimSpace(raw)
	}
}

func buildLocalBadgeRow(r ui.Reader[theme.Palette], labelFn func() string, keyPrefix string, items []string, tone display.BadgeTone) {
	if len(items) == 0 {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
		ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
		for idx, item := range items {
			val := item
			display.Badge(display.BadgeSpec{
				Key:      fmt.Sprintf("%s-%d", keyPrefix, idx),
				Text:     func() string { return val },
				Tone:     tone,
				Outlined: true,
			})
		}
	})
}

func buildLocalUploadFingerprints(_ ui.Reader[theme.Palette], pv stateext.LocalPluginPreview) {
	lc := NewLiveColors()
	ui.Column().Key("market-local-sha").Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
		theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(locales.ExtMarketSha256Title).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(lc.InkMuted),
		)
		if pv.ManifestSHA256 != "" {
			ui.Text("manifest.json: "+pv.ManifestSHA256).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(lc.Ink))
		}
		if pv.ArtifactSHA256 != "" {
			artLabel := strings.TrimSpace(pv.ArtifactPath)
			if artLabel == "" {
				artLabel = "artifact"
			}
			ui.Text(artLabel+": "+pv.ArtifactSHA256).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(lc.Ink))
		}
		if pv.UIAssetsDigest != "" {
			ui.Text("uiAssets: "+pv.UIAssetsDigest).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(lc.Ink))
		}
	})
}
