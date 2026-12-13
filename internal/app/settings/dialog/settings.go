// settings.go 定义设置分组导航元数据、主设置弹窗壳层、全屏磨砂遮罩、面包屑与右侧内容路由。
package dialog

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/appearance"
	"plume/internal/app/settings/models"
	"plume/internal/app/settings/storage"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var SettingsNavGroups = state.SettingsNavGroups

type accentPreset = state.AccentPreset

var AccentPresets = state.AccentPresets

var (
	thinkingValues   = llm.StandardThinkingLevels
	permissionValues = []agent.PermissionMode{agent.PermissionAsk, agent.PermissionAuto, agent.PermissionFull}
)

func (a *view) buildSettingsOverlay() {
	a.WatchSettingsDomainBridge()
	ss := a.SettingsSignals()
	openReader := ss.Open.Get
	reducedFn := func() bool {
		_ = ss.ReduceMotion.Get()
		return a.WatchReduceMotion()
	}
	track := &a.host.overlayTrack
	dialog := overlay.BindDialogHost(track, openReader, reducedFn)
	mounted := dialog.Mounted
	prewarm := useSettingsPrewarm(openReader, func() bool { return a.Settings.SettingsOpen }, &a.host.prewarmDone, func() {
		a.SyncSettingsSignals()
		a.Signals.Notify(kit.DomainSettings)
	})
	winSize := ui.Current().Size()

	ui.Watch(openReader, func(nextOpen, prevOpen bool) {
		if nextOpen && !prevOpen {
			if w := winSize.Peek().Width; w > 0 && w < kit.CompactWindowWidth && a.SidebarOpen {
				a.SidebarOpen = false
				a.Signals.Notify(kit.DomainSidebar)
			}
		}
	})
	ui.Watch(mounted.Get, func(isMounted, prevMounted bool) {
		if prevMounted && !isMounted && !a.Settings.SettingsOpen {
			a.deactivateAllSettingsSections()
		}
	})

	// 保持主设置浮层直接位于外层最浅 depth，确保与同帧触发的子弹窗（经 Memo 派发）相比永远先 pushLayer 垫底。
	// 空闲预热帧与真实打开态分离挂载，避免预热期触发 Modal 截断底层 Hover/无障碍树或漏挂透明离屏效果导致闪屏。
	realMounted := func() bool { return openReader() || mounted.Get() }
	ui.Show(realMounted, func() {
		a.buildSettingsOverlayBody(dialog, false)
	})
	ui.Show(func() bool { return !realMounted() && prewarm.Get() }, func() {
		a.buildSettingsOverlayBody(dialog, true)
	})
}

func (a *view) buildSettingsOverlayBody(dialog *overlay.DialogHost, prewarmOnly bool) {
	openReader := dialog.Open
	c := ui.Current()
	winSize := c.Size()
	r := theme.Reader()

	ss := a.SettingsSignals()
	type sectionState struct {
		open bool
		sec  state.SettingsSectionID
	}
	readSection := func() sectionState {
		return sectionState{open: ss.Open.Get(), sec: ss.Section.Get()}
	}
	if !prewarmOnly {
		firstSec := true
		ui.Watch(readSection, func(next, prev sectionState) {
			if firstSec || next.open != prev.open || next.sec != prev.sec {
				firstSec = false
				a.syncSectionLifecycle(next.open, next.sec)
			}
		})
	}

	closeSettings := a.CloseSettings

	dialog.Build(overlay.DialogHostSpec{
		BackdropKey: "settings-backdrop", HostKey: "settings-host", Prewarm: prewarmOnly,
		// 锁存子弹窗按下，避免同次手势关闭子层后继续关闭设置。
		OnBackdropPress: func(down bool) {
			if !down {
				a.Settings.SettingsOverlay.SuppressBackdropPress = false
				return
			}
			if !a.Settings.SettingsOpen {
				return
			}
			if a.hasSettingsChildOverlay() {
				a.Settings.SettingsOverlay.SuppressBackdropPress = true
				return
			}
			if !a.Settings.SettingsOverlay.SuppressBackdropPress {
				closeSettings()
			}
		},
		DrawBackdrop: func(painter *ui.Painter, rect ui.Rect, cur float32) {
			curP := r.Peek()
			tint := curP.Shell.Alpha(kit.LerpFloat32(0.60, 0.64, curP.DarkMix))
			kit.DrawFrostedSurfaceOpacity(painter, rect, 4, tint, tint, 0, cur) // 恒定模糊半径 4 + 连续 Opacity(cur)，零 Metal 整数阶跃
		},
	}, func() {
		// 名称显式订阅所属窗口语言，避免仅依赖全局 i18n 通知的去重状态。
		card := ui.Row().Key("settings-card").Style(
			s.Width(func() s.Length {
				sz := winSize.Get()
				w, _ := settingsDialogBounds(sz.Width, sz.Height)
				return s.Px(w)
			}),
			s.Height(func() s.Length {
				sz := winSize.Get()
				_, h := settingsDialogBounds(sz.Width, sz.Height)
				return s.Px(h)
			}),
			s.Align(s.Stretch), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RDialog), s.Background(cur.Shell), s.BorderColor(cur.LineSoft), theme.DialogShadowAttr(cur.DarkMix))
			}),
		).Role(ui.RoleDialog).Label(func() string {
			return locales.In(c.Locale()).SettingsTitle()
		})
		dialog.BindCard(card)

		if !prewarmOnly {
			ui.Show(openReader, func() {
				card.OverlayShortcut(0, ui.KeyEscape, func() {
					if !a.Settings.SettingsOpen || a.hasSettingsChildOverlay() {
						return
					}
					if a.Settings.SettingsSection == state.SecPlugins && a.pluginsState().InDetail() {
						a.closePluginDetail()
						return
					}
					closeSettings()
				})
				canRunNavShortcut := func() bool {
					return a.Settings.SettingsOpen && !a.hasSettingsChildOverlay() &&
						(a.host.HasBlockingNavModal == nil || !a.host.HasBlockingNavModal(true, true))
				}
				card.OverlayShortcut(ui.Cmd, ui.KeyK, func() {
					if !canRunNavShortcut() {
						return
					}
					a.CloseSettings()
					if a.host.ToggleCmdK != nil {
						a.host.ToggleCmdK()
					}
				})
				card.OverlayShortcut(ui.Cmd, ui.KeyN, func() {
					if !canRunNavShortcut() {
						return
					}
					a.CloseSettings()
					a.Overlays.CmdK.Open = false
					a.CloseTransientPopovers()
					a.SyncSettingsSignals()
					a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
					if a.host.OpenSession != nil {
						a.host.OpenSession("")
					}
				})
			})
		}

		card.Children(func() {
			a.buildSettingsNav(winSize)
			a.buildSettingsRightPane(winSize, closeSettings)
		})
	})
}

func (a *view) buildSettingsRightPane(winSize ui.Reader[ui.Size], closeSettings func()) {
	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("settings-right").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
		header := ui.Row().Key("settings-header").Style(
			s.Height(48), s.NoShrink(true), s.Align(s.Center),
			s.Padding(0, 10, 0, 20), s.Gap(10),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Line })),
		)
		if runtime.GOOS == "darwin" {
			header.DragWindow()
		}
		header.Children(func() {
			a.buildSettingsBreadcrumb()
			ui.Spacer()
			action.IconButton(action.IconSpec{
				Key:      "settings-close",
				Icon:     icons.Close,
				Label:    locales.SettingsCloseLabel,
				Tooltip:  locales.SettingsCloseTooltip,
				Size:     30,
				IconSize: 15,
				Radius:   r.Peek().RBtn,
				Tone:     action.IconToneMuted,
				OnClick:  closeSettings,
			})
		})

		ss := a.SettingsSignals()
		type pageKey struct {
			sec state.SettingsSectionID
			loc string
		}
		ui.DynamicOn(func() pageKey {
			return pageKey{sec: ss.Section.Get(), loc: c.Locale()}
		}, func(pk pageKey) {
			m := locales.In(pk.loc)
			padAttr := func(top, bottom, wideX float32) s.Attr {
				return s.Dynamic(func() s.Attr {
					px := wideX
					if winSize.Get().Width > 0 && winSize.Get().Width < 960 {
						px = 16
					}
					return s.Padding(top, px, bottom, px)
				})
			}
			switch pk.sec {
			case state.SecArchived:
				ui.Row().Key("settings-archived-shell").Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), padAttr(24, 24, 28),
				).Children(func() {
					ui.Column().Key("settings-page-archived").Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720), s.Height(s.Fill), s.Gap(24)).Children(func() {
						a.buildArchivedPage(m)
					})
				})
			case state.SecModels:
				ui.Row().Key("settings-models-shell").Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), padAttr(24, 20, 32),
				).Children(func() {
					ui.Column().Key("settings-page-models").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(24)).Children(func() {
						models.BuildModelsPage(a.App, a.host.Models, m)
					})
				})
			default:
				scrollSt := kit.EnsureScroll(&a.Settings.SettingsScroll)
				layout.NativeScroll("settings-scroll", scrollSt, layout.NativeScrollOptions{
					TopInset:    6,
					BottomInset: func() float32 { return 6 },
				}, func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), padAttr(24, 40, 28)).Children(func() {
						ui.Column().Key("settings-page-"+string(pk.sec)).Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720), s.Gap(24)).Children(func() {
							a.buildScrollableSettingsSection(pk.sec, m)
						})
					})
				})
			}
		})
	})
}

func (a *view) buildSettingsBreadcrumb() {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ss := a.SettingsSignals()
	type crumbKey struct {
		sec             state.SettingsSectionID
		detailName, loc string
	}
	ui.Row().Key("settings-breadcrumb").Style(s.Align(s.Center), s.Gap(10), s.Shrink(1), s.MinWidth(0)).Children(func() {
		ui.DynamicOn(func() crumbKey {
			_ = ss.PluginDetailRev.Get()
			loc := c.Locale()
			return crumbKey{ss.Section.Get(), a.activePluginDetailName(locales.In(loc)), loc}
		}, func(ck crumbKey) {
			m := locales.In(ck.loc)
			ui.Text(m.SettingsTitle()).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(inkMuted), s.NoShrink(true))
			ui.Text("/").Style(s.FontSize(14), s.TextColor(inkFaint), s.NoShrink(true))
			secName := a.settingsSectionTitle(m, ck.sec)
			if ck.detailName == "" {
				ui.Text(secName).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				return
			}
			hovered := ui.NewSignal(false)
			crumb := ui.ButtonBase().Key("settings-breadcrumb-plugins").Style(
				s.Height(24), s.Padding(0, theme.Space6), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor), s.NoShrink(true),
				s.Background(s.Transparent),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
				}),
			).Label(secName).OnHover(func(in bool) { hovered.Set(in) })
			crumb.Children(func() {
				ui.Text(secName).Style(s.FontSize(14), s.FontWeight(500), s.SingleLine(true), s.TextColor(func() s.Color {
					cur := r.Get()
					if hovered.Get() {
						return cur.Ink
					}
					return cur.InkMuted
				}))
			})
			crumb.OnClick(func() {
				if a.Settings.SettingsOpen {
					a.closePluginDetail()
				}
			})
			ui.Text("/").Style(s.FontSize(14), s.TextColor(inkFaint), s.NoShrink(true))
			ui.Text(ck.detailName).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
		})
	})
}

func (a *view) buildScrollableSettingsSection(sec state.SettingsSectionID, m locales.Messages) {
	switch sec {
	case state.SecAppearance:
		appearance.BuildAppearancePage(a.App, a.host.Appearance, m)
	case state.SecGeneral:
		a.buildGeneralPage(m)
	case state.SecDefaultModels:
		a.buildDefaultModelsSettingsPage(m)
	case state.SecPersonalization:
		a.buildPersonalizationSettingsPage(m)
	case state.SecCommands:
		a.buildCommandsSettingsPage(m)
	case state.SecScripts:
		a.buildScriptsSettingsPage()
	case state.SecStorage:
		storage.BuildStoragePage(a.App, a.host.Storage, m)
	case state.SecAbout:
		storage.BuildAboutPage(a.App, a.host.Storage, m)
	default:
		a.buildExtOrPluginSettingsSection(sec, m)
	}
}
