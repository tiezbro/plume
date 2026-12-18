// market_detail.go 实现 Electron 1:1 风格的插件/技能合集/连接器详情页（居中 760px）：
// 头部 56px 彩底标记、运行时/协议/权限与 observe: all 醒目徽标、安装/更新/卸载/配置入口、
// Steward 独占代管确认开关、「试试这样问」快捷提示词以及支持本地安全相对图片的 README 正文。
package market

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// DetailCallbacks 定义详情页交互回调与已安装插件运行态元信息注入（单轨 StewardActivePluginID 函数读源）。
type DetailCallbacks struct {
	OnBack                func()
	OnInstall             func(entry coremarket.Entry)
	OnUninstall           func(entry coremarket.Entry)
	OnUninstallLocal      func()
	OnGoToInstalled       func(tab stateext.HubTab)
	OnTryPrompt           func(prompt string)
	OnOpenURL             func(rawURL string)
	PluginDir             string
	ActiveOrigin          func() coremarket.PluginOrigin
	Runtime               string
	ObserveScope          string
	ManageScope           string
	ExtraPermissions      []string
	StewardActivePluginID func() string
	StewardDisplayName    func() string
	ReadmeFunc            func() (body string, loading bool, errText string)
	HasSettings           bool
	OnClaimSteward        func(pluginID string) error
	OnStopSteward         func()
	OnOpenPluginSettings  func(pluginID string)
	BuildInlineSettings   func() bool
	PluginEnabled         func() (enabled bool, canToggle bool)
	OnTogglePlugin        func(enabled bool) error
	ServiceConflicts      func() []stateext.PluginServiceConflict
}

func (cb DetailCallbacks) activeOrigin() coremarket.PluginOrigin {
	if cb.ActiveOrigin != nil {
		return cb.ActiveOrigin()
	}
	return ""
}

type detailInstallSnap struct {
	installed            bool
	effectivelyInstalled bool
	activeOrigin         coremarket.PluginOrigin
	pluginDir            string
	installedVersion     string
	outdated             bool
	busy                 bool
}

// BuildDetailView 渲染单个市场条目的居中 760px 详情视图。
func BuildDetailView(
	st *stateext.HubState,
	entry coremarket.Entry, readme string, loadingReadme bool, readmeErr string,
	otherLabel string, cb DetailCallbacks,
) {
	if st == nil {
		return
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	sig, _ := AcquireHubSignals(st)
	installMemo := ui.NewMemo(func() detailInstallSnap {
		_ = sig.Rev.Get()
		curSnap := st.Market.Catalog
		curItem, curInstalled := curSnap.IsInstalled(entry.ID)
		curOrigin := cb.activeOrigin()
		curDir := strings.TrimSpace(cb.PluginDir)
		if curDir == "" {
			curDir = strings.TrimSpace(curItem.Dir)
		}
		marketActive := curOrigin == "" || curOrigin == coremarket.OriginMarket
		return detailInstallSnap{
			installed:            curInstalled,
			effectivelyInstalled: curInstalled || curDir != "" || curOrigin != "",
			activeOrigin:         curOrigin,
			pluginDir:            curDir,
			installedVersion:     curItem.Version,
			outdated:             curInstalled && marketActive && curSnap.IsOutdated(entry),
			busy:                 st.Market.BusyEntryID == entry.ID,
		}
	})
	initSnap := installMemo.Peek()

	ui.Column().Key("market-detail-center").Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
		ui.Column().Key("market-detail-body").Style(
			style.Width(style.Fill), style.MaxWidth(760),
			style.Padding(theme.Space20, 0, theme.Space32, 0), style.Gap(theme.Space20),
		).Children(func() {
			ui.Row().Key("market-detail-head").Style(style.Width(style.Fill), style.Align(style.Start), style.Gap(theme.Space16)).Children(func() {
				ui.DynamicOn(func() entryIconKey {
					_ = sig.Rev.Get()
					dir := installMemo.Get().pluginDir
					return resolveLiveIconKey(st, entry.ID, dir, entry.IconURL)
				}, func(k entryIconKey) {
					BuildEntryIcon(entry.ID, entry.Name, k.bmp, k.svg, 56, r.Peek().RCard, false)
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space6)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space8)).Children(func() {
						ui.Text(entry.Name).Style(
							style.FontSize(marketFontHeading), style.FontWeight(style.Weight(theme.WeightSemibold)),
							style.TextColor(ink), style.SingleLine(true), style.Grow(1), style.MinWidth(0),
						)
						ui.DynamicOn(installMemo.Get, func(cur detailInstallSnap) {
							buildDetailActionRow(entry, cur.installed, cur.effectivelyInstalled, cur.outdated, cur.busy, cur.activeOrigin, cb)
						})
					})
					if desc := strings.TrimSpace(entry.Description); desc != "" {
						ui.Text(desc).Style(style.FontSize(marketFontLabel), style.LineHeight(1.5), style.TextColor(inkMuted))
					}
					buildDetailMetaBadges(entry, installMemo, otherLabel, cb)
				})
			})

			buildDetailPermissionsSection(entry, cb)
			ui.Show(func() bool {
				return installMemo.Get().effectivelyInstalled && entry.CanDirectInstall()
			}, func() {
				buildDetailInstalledBar(st, sig, entry, installMemo, cb)
			})
			buildDetailServiceConflictsSection(sig, cb)
			if entry.Kind == coremarket.KindPlugin && detailHasManageSessions(entry, cb.ManageScope) {
				buildDetailStewardSection(st, sig, entry, func() bool { return installMemo.Get().effectivelyInstalled }, cb)
			}
			ui.Show(func() bool {
				return installMemo.Get().effectivelyInstalled && len(entry.Prompts) > 0 && cb.OnTryPrompt != nil
			}, func() {
				buildDetailPromptsSection(entry, cb.OnTryPrompt)
			})
			buildDetailReadmeSection(sig, entry, initSnap.pluginDir, readme, loadingReadme, readmeErr, cb.ReadmeFunc, cb.OnOpenURL)
		})
	})
}

func buildDetailActionRow(
	entry coremarket.Entry,
	installed, effectivelyInstalled, outdated, busy bool, activeOrigin coremarket.PluginOrigin, cb DetailCallbacks,
) {
	ui.Row().Style(style.Align(style.Center), style.Gap(theme.Space6), style.NoShrink(true)).Children(func() {
		nonMarketActive := activeOrigin != "" && activeOrigin != coremarket.OriginMarket
		if !installed || nonMarketActive {
			if effectivelyInstalled {
				if cb.OnUninstallLocal != nil && (!nonMarketActive || activeOrigin == coremarket.OriginLocal) {
					action.Button(action.ButtonSpec{
						Key:      "market-detail-uninstall-local",
						Label:    locales.ExtMarketUninstallLocal,
						Icon:     icons.Trash2,
						Tone:     action.ToneDangerOutline,
						Size:     action.SizeXL,
						Disabled: func() bool { return busy },
						OnClick:  cb.OnUninstallLocal,
					})
				}
				return
			}
			if entry.CanDirectInstall() {
				lblFn := locales.ExtMarketActionInstall
				if busy {
					lblFn = locales.ExtMarketInstalling
				}
				action.Button(action.ButtonSpec{
					Key:      "market-detail-install",
					Label:    lblFn,
					Icon:     icons.Download,
					Tone:     action.TonePrimary,
					Size:     action.SizeXL,
					Disabled: func() bool { return busy },
					OnClick: func() {
						if cb.OnInstall != nil {
							cb.OnInstall(entry)
						}
					},
				})
			}
			return
		}
		if outdated && entry.CanDirectInstall() {
			ver := entry.Version
			lblFn := func() string { return locales.ExtMarketUpdateToVersion(ver) }
			if busy {
				lblFn = locales.ExtMarketUpdating
			}
			action.Button(action.ButtonSpec{
				Key:      "market-detail-update",
				Label:    lblFn,
				Tone:     action.ToneAccent,
				Size:     action.SizeXL,
				Disabled: func() bool { return busy },
				OnClick: func() {
					if cb.OnInstall != nil {
						cb.OnInstall(entry)
					}
				},
			})
		}
		action.Button(action.ButtonSpec{
			Key:      "market-detail-uninstall",
			Label:    locales.ExtMarketActionUninstall,
			Icon:     icons.Trash2,
			Tone:     action.ToneDangerOutline,
			Size:     action.SizeXL,
			Disabled: func() bool { return busy },
			OnClick: func() {
				if cb.OnUninstall != nil {
					cb.OnUninstall(entry)
				}
			},
		})
	})
}

func buildDetailMetaBadges(
	entry coremarket.Entry,
	installMemo *ui.Memo[detailInstallSnap], otherLabel string,
	cb DetailCallbacks,
) {
	rt := strings.TrimSpace(entry.Runtime)
	if rt == "" {
		rt = strings.TrimSpace(cb.Runtime)
	}
	protoVer := entry.ProtocolVersion
	if protoVer <= 0 && entry.Kind == coremarket.KindPlugin && rt != "" {
		protoVer = coremarket.ProtocolVersionV2
	}
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(theme.Space6), style.Padding(theme.Space2, 0, 0, 0)).Children(func() {
		if entry.Author != "" {
			author := entry.Author
			display.Badge(display.BadgeSpec{Text: func() string { return author }, Tone: display.BadgeNeutral})
		}
		ui.DynamicOn(func() string {
			cur := installMemo.Get()
			if cur.installed && cur.installedVersion != "" {
				return cur.installedVersion
			}
			return entry.Version
		}, func(ver string) {
			if ver != "" {
				display.Badge(display.BadgeSpec{
					Text:     func() string { return "v" + ver },
					Tone:     display.BadgeNeutral,
					Outlined: true,
				})
			}
		})
		if rtLbl := RuntimeDisplayLabel(rt); rtLbl != "" {
			display.Badge(display.BadgeSpec{
				Key:  "market-detail-runtime",
				Text: func() string { return rtLbl },
				Tone: display.BadgeInfo,
			})
		}
		if protoVer > 0 {
			display.Badge(display.BadgeSpec{
				Key:      "market-detail-protocol",
				Text:     func() string { return fmt.Sprintf("Protocol v%d", protoVer) },
				Tone:     display.BadgeNeutral,
				Outlined: true,
			})
		}
		if cat := strings.TrimSpace(entry.Category); cat != "" && cat != coremarket.UnfiledCategory {
			display.Badge(display.BadgeSpec{Text: func() string { return cat }, Tone: display.BadgeInfo})
		} else if entry.Category == coremarket.UnfiledCategory {
			display.Badge(display.BadgeSpec{
				Text: func() string {
					if otherLabel != "" {
						return otherLabel
					}
					return locales.ExtFilterOther()
				},
				Tone: display.BadgeNeutral,
			})
		}
		if entry.License != "" {
			lic := entry.License
			display.Badge(display.BadgeSpec{
				Text:     func() string { return lic },
				Tone:     display.BadgeNeutral,
				Outlined: true,
			})
		}
		if hp := strings.TrimSpace(entry.Homepage); hp != "" && cb.OnOpenURL != nil {
			action.Button(action.ButtonSpec{
				Key:     "market-detail-homepage",
				Label:   locales.ExtMarketHomepage,
				Icon:    icons.ArrowUpRight,
				Tone:    action.ToneGhost,
				Size:    action.SizeSM,
				OnClick: func() { cb.OnOpenURL(hp) },
			})
		}
	})
}

func buildDetailPermissionsSection(entry coremarket.Entry, cb DetailCallbacks) {
	r := theme.Reader()
	observeAll := detailHasObserveAll(entry, cb.ObserveScope)
	seen := map[string]struct{}{}
	perms := make([]string, 0, len(entry.Permissions)+len(cb.ExtraPermissions))
	for _, raw := range append(append([]string(nil), entry.Permissions...), cb.ExtraPermissions...) {
		if perm := strings.TrimSpace(raw); perm != "" {
			if _, dup := seen[perm]; !dup {
				seen[perm] = struct{}{}
				perms = append(perms, perm)
			}
		}
	}
	if !observeAll && len(perms) == 0 {
		return
	}
	ui.Column().Key("market-detail-perms").Style(
		style.Width(style.Fill), style.Padding(theme.Space10, theme.Space12), style.Gap(theme.Space6), style.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) style.Attr {
			return style.Of(style.Radius(cur.RBtn), style.Background(cur.Card), style.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(theme.Space6)).Children(func() {
			ui.Text(locales.ExtMarketPermissionsTitle).Style(
				style.FontSize(marketFontDetail), style.FontWeight(style.Weight(theme.WeightMedium)),
				style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })),
			)
			if observeAll {
				display.Badge(display.BadgeSpec{
					Key:  "market-detail-observe-all",
					Text: locales.ExtMarketObserveAllBadge,
					Tone: display.BadgeWarning,
					Dot:  true,
				})
			}
			shown, extra := perms, 0
			if len(shown) > 8 {
				extra, shown = len(shown)-8, shown[:8]
			}
			for i, perm := range shown {
				val := perm
				display.Badge(display.BadgeSpec{
					Key:      fmt.Sprintf("market-detail-perm-%d", i),
					Text:     func() string { return val },
					Tone:     display.BadgeNeutral,
					Outlined: true,
					FontSize: theme.FontMicro,
				})
			}
			if extra > 0 {
				display.Badge(display.BadgeSpec{
					Text:     func() string { return fmt.Sprintf("+%d", extra) },
					Tone:     display.BadgeNeutral,
					FontSize: theme.FontMicro,
				})
			}
		})
		if observeAll {
			ui.Text(locales.ExtMarketObserveAllNotice).Style(
				style.FontSize(theme.FontCaption),
				style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Warning })),
			)
		}
	})
}

func buildDetailInstalledBar(st *stateext.HubState, sig *HubSignals, entry coremarket.Entry, installMemo *ui.Memo[detailInstallSnap], cb DetailCallbacks) {
	r := theme.Reader()
	targetTab, targetLabelFn := stateext.TabSkills, locales.ExtMarketGotoInstalledSkills
	switch entry.Kind {
	case coremarket.KindConnector:
		targetTab, targetLabelFn = stateext.TabConnectors, locales.ExtMarketGotoInstalledConnectors
	case coremarket.KindPlugin:
		targetTab, targetLabelFn = stateext.TabPlugins, locales.ExtMarketGotoInstalledPlugins
	}
	expandedFn := func() bool {
		_ = sig.Rev.Get()
		return cb.HasSettings && cb.BuildInlineSettings != nil && st.InlineSettingsOpen[entry.ID]
	}
	type detailToggleSnap struct {
		enabled   bool
		canToggle bool
	}
	toggleMemo := ui.NewMemo(func() detailToggleSnap {
		_ = sig.Rev.Get()
		if cb.PluginEnabled == nil || cb.OnTogglePlugin == nil {
			return detailToggleSnap{}
		}
		on, ok := cb.PluginEnabled()
		return detailToggleSnap{enabled: on, canToggle: ok}
	})

	ui.Column().Key("market-detail-manage-bar").Style(
		style.Width(style.Fill), style.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) style.Attr {
			return style.Of(style.Radius(cur.RBtn), style.Background(cur.Card), style.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(theme.Space10, theme.Space12), style.Align(style.Center), style.Gap(theme.Space8)).Children(func() {
			ui.Icon(icons.CheckCircle).Style(
				style.Width(14), style.Height(14), style.NoShrink(true),
				style.TextColor(func() style.Color {
					cur := r.Get()
					origin := installMemo.Get().activeOrigin
					if origin != "" && origin != coremarket.OriginMarket {
						return cur.Accent
					}
					return cur.Ok
				}),
			)
			ui.Text(func() string {
				return DetailInstalledBannerText(installMemo.Get().activeOrigin)
			}).Style(
				style.FontSize(marketFontLabel), style.FontWeight(style.Weight(theme.WeightMedium)),
				style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })),
			)
			ui.Spacer()
			ui.Show(func() bool { return toggleMemo.Get().canToggle }, func() {
				checked := ui.NewSignal(toggleMemo.Peek().enabled)
				firstSync := true
				ui.Watch(func() bool { return toggleMemo.Get().enabled }, func(on, _ bool) {
					if firstSync {
						firstSync = false
						return
					}
					if checked.Peek() != on {
						checked.Set(on)
					}
				})
				ui.Row().Key("market-detail-enable-wrap").Style(style.Align(style.Center), style.Gap(theme.Space6), style.NoShrink(true)).Children(func() {
					ui.Text(locales.ExtMarketDetailToggleLabel).Style(
						style.FontSize(theme.FontCaption),
						style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })),
					)
					form.Switch("market-detail-enable-switch", locales.ExtMarketDetailToggleLabel, checked, func(on bool) {
						st.ActionError = ""
						if err := cb.OnTogglePlugin(on); err != nil {
							checked.Set(!on)
							st.ActionError = locales.SettingsPluginsToggleFailed(err.Error())
							sig.SyncFromState()
							return
						}
						sig.SyncFromState()
					})
				})
			})
			if cb.HasSettings && cb.BuildInlineSettings != nil {
				action.Button(action.ButtonSpec{
					Key: "market-detail-inline-settings",
					Label: func() string {
						if expandedFn() {
							return locales.ExtMarketCollapseConfig()
						}
						return locales.ExtMarketExpandConfig()
					},
					Icon: icons.Sliders,
					Tone: action.ToneOutline,
					Size: action.SizeSM,
					OnClick: func() {
						st.ToggleInlineSettings(entry.ID)
						sig.SyncFromState()
					},
				})
			}
			if cb.HasSettings && cb.OnOpenPluginSettings != nil {
				action.Button(action.ButtonSpec{
					Key:     "market-detail-open-settings",
					Label:   locales.ExtMarketConfigurePlugin,
					Icon:    icons.Settings,
					Tone:    action.ToneOutline,
					Size:    action.SizeSM,
					OnClick: func() { cb.OnOpenPluginSettings(entry.ID) },
				})
			}
			if cb.OnGoToInstalled != nil {
				action.Button(action.ButtonSpec{
					Key:     "market-detail-goto-installed",
					Label:   targetLabelFn,
					Tone:    action.ToneOutline,
					Size:    action.SizeSM,
					OnClick: func() { cb.OnGoToInstalled(targetTab) },
				})
			}
		})
		ui.Show(expandedFn, func() {
			ui.Column().Key("market-detail-settings-body").Style(
				style.Width(style.Fill), style.Padding(theme.Space12, theme.Space16), style.Gap(theme.Space8),
				style.BorderColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.LineSoft })),
				style.BorderWidth(1, 0, 0, 0),
			).Children(func() {
				cb.BuildInlineSettings()
			})
		})
	})
}

func serviceConflictsDigest(list []stateext.PluginServiceConflict) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	for i, c := range list {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(c.Service)
		b.WriteByte(':')
		if c.IsWinner {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		b.WriteByte(':')
		b.WriteString(c.WinnerPluginID)
		b.WriteByte(':')
		b.WriteString(strings.Join(c.Others, ","))
	}
	return b.String()
}

func buildDetailServiceConflictsSection(sig *HubSignals, cb DetailCallbacks) {
	if cb.ServiceConflicts == nil {
		return
	}
	ui.DynamicOn(func() string {
		_ = sig.Rev.Get()
		return serviceConflictsDigest(cb.ServiceConflicts())
	}, func(digest string) {
		if digest == "" {
			return
		}
		conflicts := cb.ServiceConflicts()
		if len(conflicts) == 0 {
			return
		}
		ui.Column().Key("market-detail-service-conflicts").Style(style.Width(style.Fill), style.Gap(theme.Space8)).Children(func() {
			for _, item := range conflicts {
				svc := item.Service
				winner := item.WinnerPluginID
				others := strings.Join(item.Others, ", ")
				if item.IsWinner {
					feedback.Banner(feedback.BannerSpec{
						Key:    "market-detail-conflict-" + svc,
						Tone:   feedback.BannerInfo,
						Icon:   icons.Info,
						Detail: func() string { return locales.ExtMarketConflictWinner(svc, others) },
					})
					continue
				}
				feedback.Banner(feedback.BannerSpec{
					Key:    "market-detail-conflict-" + svc,
					Tone:   feedback.BannerWarning,
					Icon:   icons.TriangleAlert,
					Detail: func() string { return locales.ExtMarketConflictShadowed(svc, winner) },
				})
			}
		})
	})
}
