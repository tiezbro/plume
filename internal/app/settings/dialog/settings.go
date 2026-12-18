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
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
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
	a.app.WatchSettingsDomainBridge()
	ss := a.app.SettingsSignals()
	openReader := ss.Open.Get
	reducedFn := func() bool {
		_ = ss.ReduceMotion.Get()
		return a.app.WatchReduceMotion()
	}
	track := &a.host.overlayTrack
	dialog := overlay.BindDialogHost(track, openReader, reducedFn)
	mounted := dialog.Mounted
	prewarm := useSettingsPrewarm(openReader, func() bool { return a.app.Settings.SettingsOpen }, &a.host.prewarmDone, func() {
		a.app.SyncSettingsSignals()
		a.app.Signals.Notify(kit.DomainSettings)
	})
	winSize := ui.Current().Size()

	ui.Watch(openReader, func(nextOpen, prevOpen bool) {
		if nextOpen && !prevOpen {
			if w := winSize.Peek().Width; w > 0 && w < kit.CompactWindowWidth && a.app.SidebarOpen {
				a.app.SidebarOpen = false
				a.app.Signals.Notify(kit.DomainSidebar)
			}
		}
	})
	ui.Watch(mounted.Get, func(isMounted, prevMounted bool) {
		if prevMounted && !isMounted && !a.app.Settings.SettingsOpen {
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

	ss := a.app.SettingsSignals()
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

	closeSettings := a.app.CloseSettings

	dialog.Build(overlay.DialogHostSpec{
		BackdropKey: "settings-backdrop", HostKey: "settings-host", Prewarm: prewarmOnly,
		// 锁存子弹窗按下，避免同次手势关闭子层后继续关闭设置。
		OnBackdropPress: func(down bool) {
			if !down {
				a.app.Settings.SettingsOverlay.SuppressBackdropPress = false
				return
			}
			if !a.app.Settings.SettingsOpen {
				return
			}
			if a.hasSettingsChildOverlay() {
				a.app.Settings.SettingsOverlay.SuppressBackdropPress = true
				return
			}
			if !a.app.Settings.SettingsOverlay.SuppressBackdropPress {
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
				return s.Of(s.Radius(cur.RDialog), s.Background(cur.SettingsBg), s.BorderColor(cur.SettingsBorder), theme.DialogShadowAttr(cur.DarkMix))
			}),
		).Role(ui.RoleDialog).Label(func() string {
			return locales.In(c.Locale()).SettingsTitle()
		})
		dialog.BindCard(card)

		if !prewarmOnly {
			ui.Show(openReader, func() {
				card.OverlayShortcut(0, ui.KeyEscape, func() {
					if !a.app.Settings.SettingsOpen {
						return
					}
					// 因为微型工作台内部的局部菜单与确认卡渲染在设置弹窗卡片内而非独立 Modal，
					// 外层 OverlayShortcut 会优先拦截 Escape，所以先由交互动效页逐层收起，不误关设置。
					if a.app.Settings.SettingsSection == state.SecMotion && a.motionState().CloseInternalOverlay() {
						return
					}
					if a.hasSettingsChildOverlay() {
						return
					}
					if a.app.Settings.SettingsSection == state.SecPlugins && a.pluginsState().InDetail() {
						a.closePluginDetail()
						return
					}
					closeSettings()
				})
				canRunNavShortcut := func() bool {
					return a.app.Settings.SettingsOpen && !a.hasSettingsChildOverlay() &&
						(a.host.HasBlockingNavModal == nil || !a.host.HasBlockingNavModal(true, true))
				}
				card.OverlayShortcut(ui.Cmd, ui.KeyK, func() {
					if !canRunNavShortcut() {
						return
					}
					a.app.CloseSettings()
					if a.host.ToggleCmdK != nil {
						a.host.ToggleCmdK()
					}
				})
				card.OverlayShortcut(ui.Cmd, ui.KeyN, func() {
					if !canRunNavShortcut() {
						return
					}
					a.app.CloseSettings()
					win := a.app.MainWindow()
					win.CmdK.Open = false
					win.SyncCmdKSignals()
					win.CloseTransientPopovers()
					a.app.SyncSettingsSignals()
					a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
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
			s.Height(46), s.NoShrink(true), s.Align(s.Center),
			s.Padding(0, 14, 0, 28), s.Gap(10),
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

		ss := a.app.SettingsSignals()
		reducedFn := func() bool {
			_ = ss.ReduceMotion.Get()
			return a.app.WatchReduceMotion()
		}
		contentReveal := motion.NewContentReveal(motion.RevealContent)
		lastSec := ui.Untrack(ss.Section.Get)
		firstSecWatch := true
		ui.Watch(ss.Section.Get, func(next, _ state.SettingsSectionID) {
			if firstSecWatch {
				firstSecWatch = false
				lastSec = next
				return
			}
			if next == lastSec {
				return
			}
			dir := a.settingsSectionSwitchDirFor(lastSec, next, locales.In(c.Locale()))
			lastSec = next
			if !ss.Open.Peek() {
				contentReveal.Reset()
				return
			}
			// 内嵌原生 WKWebView 的设置页自带 180ms 原生骨架屏交叉淡出，不对其外层叠加强制位移/透明度以免干扰 OpHole。
			if isHTMLWebViewSettingsSection(next) {
				contentReveal.Reset()
				return
			}
			contentReveal.Trigger(dir, ui.Untrack(reducedFn))
		})
		type pageKey struct {
			sec state.SettingsSectionID
			loc string
		}
		ui.Box().Key("settings-content-clip").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			revealEl := ui.Column().Key("settings-content-reveal").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
				contentReveal.Attr(),
			)
			contentReveal.BindBounds(revealEl)
			revealEl.Children(func() {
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
							s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), padAttr(22, 24, 32),
						).Children(func() {
							ui.Column().Key("settings-page-archived").Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(740), s.Height(s.Fill), s.Gap(20)).Children(func() {
								a.buildArchivedPage(m)
							})
						})
					case state.SecModels:
						ui.Row().Key("settings-models-shell").Style(
							s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center), padAttr(22, 20, 32),
						).Children(func() {
							ui.Column().Key("settings-page-models").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(16)).Children(func() {
								models.BuildModelsPage(a.app, a.host.Models, m)
							})
						})
					default:
						scrollSt := kit.EnsureScroll(&a.app.Settings.SettingsScroll)
						layout.NativeScroll("settings-scroll", scrollSt, layout.NativeScrollOptions{
							TopInset:    6,
							BottomInset: func() float32 { return 6 },
						}, func() {
							ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), padAttr(22, 40, 32)).Children(func() {
								ui.Column().Key("settings-page-"+string(pk.sec)).Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(740), s.Gap(22)).Children(func() {
									a.buildScrollableSettingsSection(pk.sec, m)
								})
							})
						})
					}
				})
			})
		})
	})
}

func (a *view) buildSettingsBreadcrumb() {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ss := a.app.SettingsSignals()
	reducedFn := func() bool {
		_ = ss.ReduceMotion.Get()
		return a.app.WatchReduceMotion()
	}
	crumbReveal := motion.NewContentReveal(motion.RevealLabel)
	type crumbWatchKey struct {
		sec       state.SettingsSectionID
		detailRev uint64
	}
	initCrumb := ui.Untrack(func() crumbWatchKey {
		return crumbWatchKey{sec: ss.Section.Get(), detailRev: ss.PluginDetailRev.Get()}
	})
	lastCrumb := initCrumb
	firstCrumb := true
	ui.Watch(func() crumbWatchKey {
		return crumbWatchKey{sec: ss.Section.Get(), detailRev: ss.PluginDetailRev.Get()}
	}, func(next, _ crumbWatchKey) {
		if firstCrumb {
			firstCrumb = false
			lastCrumb = next
			return
		}
		if next == lastCrumb {
			return
		}
		dir := 1
		if next.sec != lastCrumb.sec {
			dir = a.settingsSectionSwitchDirFor(lastCrumb.sec, next.sec, locales.In(c.Locale()))
		} else if a.activePluginDetailName(locales.In(c.Locale())) == "" {
			dir = -1
		}
		lastCrumb = next
		if !ss.Open.Peek() {
			crumbReveal.Reset()
			return
		}
		crumbReveal.Trigger(dir, ui.Untrack(reducedFn))
	})

	type crumbKey struct {
		sec             state.SettingsSectionID
		detailName, loc string
	}
	ui.Row().Key("settings-breadcrumb").Style(s.Align(s.Center), s.Gap(10), s.Shrink(1), s.MinWidth(0)).Children(func() {
		ui.Text(func() string {
			return locales.In(c.Locale()).SettingsTitle()
		}).Style(
			s.FontSize(theme.FontControl),
			s.FontWeight(theme.WeightMedium),
			s.TextColor(inkMuted),
			s.NoShrink(true),
		)
		ui.Text("/").Style(s.FontSize(theme.FontControl), s.TextColor(inkFaint), s.NoShrink(true))
		ui.Row().Key("settings-breadcrumb-swap").Style(
			s.Align(s.Center), s.Gap(10), s.Shrink(1), s.MinWidth(0),
			crumbReveal.Attr(),
		).Children(func() {
			ui.DynamicOn(func() crumbKey {
				_ = ss.PluginDetailRev.Get()
				loc := c.Locale()
				return crumbKey{ss.Section.Get(), a.activePluginDetailName(locales.In(loc)), loc}
			}, func(ck crumbKey) {
				m := locales.In(ck.loc)
				secName := a.settingsSectionTitle(m, ck.sec)
				if ck.detailName == "" {
					ui.Text(secName).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					return
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "settings-breadcrumb-plugins",
					Label:      func() string { return secName },
					Tone:       primitive.ToneSubtle,
					Radius:     primitive.RadiusSM,
					Height:     24,
					Padding:    s.Padding(0, theme.Space6),
					Align:      s.Center,
					Justify:    s.Center,
					ShrinkZero: true,
					OnClick: func() {
						if a.app.Settings.SettingsOpen {
							a.closePluginDetail()
						}
					},
					Children: func(st primitive.InteractiveState) {
						ui.Text(secName).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.TextColor(st.Fg))
					},
				})
				ui.Text("/").Style(s.FontSize(theme.FontControl), s.TextColor(inkFaint), s.NoShrink(true))
				ui.Text(ck.detailName).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			})
		})
	})
}

func (a *view) buildScrollableSettingsSection(sec state.SettingsSectionID, m locales.Messages) {
	switch sec {
	case state.SecAppearance:
		appearance.BuildAppearancePage(a.app, a.host.Appearance, m)
	case state.SecReading:
		a.buildReadingSettingsPage(m)
	case state.SecMotion:
		a.buildMotionSettingsPage(m)
	case state.SecStreaming:
		a.buildStreamingSettingsPage(m)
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
		storage.BuildStoragePage(a.app, a.host.Storage, m)
	case state.SecAbout:
		storage.BuildAboutPage(a.app, a.host.Storage, m)
	default:
		a.buildExtOrPluginSettingsSection(sec, m)
	}
}
