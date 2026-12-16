// settings.go 实现 V24 内置浏览器原生设置页 BuildSettings：
// 严格 1:1 还原 c9e681b7 布局与交互（默认打开链接开关、搜索引擎与自定义模板、默认缩放、
// 书签增删跳转、macOS Chrome 登录态同步与 Profile 选择、清理站点数据），配置走 browser.settings、书签走 browser.bookmarks RPC。
package browser

import (
	"encoding/json"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type settingsChromeViewKey struct {
	supported     bool
	enabled       bool
	fda           bool
	paused        bool
	cleanupFailed bool
	count         int
}

// BuildSettings 渲染「设置 › 浏览器」原生设置视图（V24，无 Deps 依赖）。
// 宿主级配置经 v.Call("browser.settings", ...) 与 web_surface.settings_updated 同步，
// 书签经插件私有 v.Call("browser.bookmarks", ...) 与 browser.bookmarks_updated 同步，
// 保护正在编辑的输入框草稿并在明暗主题与中英文热切时零重建。
func BuildSettings(v pluginsurface.View) {
	c := ui.Current()
	r := theme.Reader()
	st := newBrowserSettingsState(v, c)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed {
				return
			}
			switch strings.TrimSpace(topic) {
			case browserSettingsUpdatedTopic:
				st.loadSettings(false)
			case panelTopicBookmarksUpdated:
				var env struct {
					Version   uint64            `json:"version,omitempty"`
					Bookmarks []browserBookmark `json:"bookmarks,omitempty"`
				}
				if panelDecodeJSON(payload, &env) && env.Bookmarks != nil {
					st.applyBookmarks(env.Bookmarks, env.Version, true)
					return
				}
				st.loadBookmarks()
			}
		})
	}
	ui.OnCleanup(func() {
		st.disposed = true
		if st.lifeCancel != nil {
			st.lifeCancel()
		}
		if unsub != nil {
			unsub()
		}
	})

	// 延后到构建体之外拉取权威配置、书签与 Chrome Profile，防止同步测试替身触发 OwnedWrites。
	if c != nil {
		c.Post(func() {
			if !st.disposed {
				st.loadSettings(true)
				st.loadBookmarks()
			}
		})
	}

	ui.Column().Key("browser-settings-root").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		st.buildNoticeBanner()
		st.buildRoutingCard(r)
		st.buildSearchCard(r)
		st.buildZoomCard(r)
		st.buildBookmarksCard(r)
		st.buildChromeSyncCard(r)
	})

	st.buildOverlays(r)
}

func (st *browserSettingsState) buildNoticeBanner() {
	ui.Show(func() bool { return st.noticeMsgSig.Get() != "" }, func() {
		ui.DynamicOn(st.noticeToneSig.Get, func(tone feedback.NoticeTone) {
			icon := icons.Info
			switch tone {
			case feedback.NoticeSuccess:
				icon = icons.CheckCircle
			case feedback.NoticeWarning, feedback.NoticeDanger:
				icon = icons.ShieldAlert
			}
			feedback.NoticeBar(feedback.NoticeBarSpec{
				Key:  "browser-settings-notice",
				Tone: tone,
				Icon: icon,
				Text: st.noticeMsgSig.Get,
			})
		})
	})
}

func (st *browserSettingsState) buildSettingsCard(r ui.Reader[theme.Palette], key string, body func()) {
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(body)
}

func (st *browserSettingsState) buildRoutingCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	st.buildSettingsCard(r, "browser-set-routing", func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(locales.BrowserSettingsDefaultOpenTitle).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(locales.BrowserSettingsDefaultOpenDesc).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted),
				)
			})
			form.Switch("browser-set-default-open", locales.BrowserSettingsDefaultOpenTitle, st.defaultOpenSig, func(on bool) {
				st.setDefaultOpenLinks(on)
			})
		})
	})
}

func (st *browserSettingsState) buildSearchCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	st.buildSettingsCard(r, "browser-set-search", func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(locales.BrowserSettingsSearchEngineTitle).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(locales.BrowserSettingsSearchEngineDesc).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted),
				)
			})
			form.Select(form.SelectSpec{
				Key:   "browser-set-engine-sel",
				Value: func() string { return settingsSearchEngineLabel(st.engineSig.Get()) },
				Width: 156,
				Open:  st.engineMenuOpenSig.Get,
				Ref:   &st.engineAnchor,
				OnClick: func() {
					st.setEngineMenuOpen(!st.engineMenuOpenSig.Peek())
				},
			})
		})
		ui.Show(func() bool { return st.engineSig.Get() == browserSettingsCustomEngineID }, func() {
			_, customInput := form.TextField(form.TextFieldSpec{
				BoxKey:      "browser-set-custom-url-box",
				InputKey:    "browser-set-custom-url-in",
				Value:       st.customDraftSig,
				Label:       locales.BrowserSettingsSearchEngineTitle,
				Placeholder: locales.BrowserSettingsCustomSearchPlaceholder,
				OnChange: func(_ string) {
					st.customDirty = true
					if st.customErrSig.Peek() != "" {
						st.customErrSig.Set("")
					}
				},
				OnTextKey: func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEnter {
						st.commitCustomSearchURL(st.customDraftSig.Peek())
						return true
					}
					return false
				},
			})
			customInput.OnFocus(func(focused bool) {
				st.customFocused = focused
				if !focused && st.customDirty {
					draft := strings.TrimSpace(st.customDraftSig.Peek())
					if draft != st.settings.CustomSearchURL {
						st.commitCustomSearchURL(draft)
					} else {
						st.customDirty = false
					}
				}
			})
			ui.Show(func() bool { return st.customErrSig.Get() != "" }, func() {
				ui.Text(st.customErrSig.Get).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
			})
		})
	})
}

func (st *browserSettingsState) buildZoomCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	st.buildSettingsCard(r, "browser-set-zoom", func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(locales.BrowserSettingsDefaultZoom).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(locales.BrowserSettingsDefaultZoomDesc).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted),
				)
			})
			form.Select(form.SelectSpec{
				Key:   "browser-set-zoom-sel",
				Value: func() string { return settingsFormatZoomPercent(st.defaultZoomSig.Get()) },
				Width: 112,
				Open:  st.zoomMenuOpenSig.Get,
				Ref:   &st.zoomAnchor,
				OnClick: func() {
					st.setZoomMenuOpen(!st.zoomMenuOpenSig.Peek())
				},
			})
		})
	})
}

func (st *browserSettingsState) buildBookmarksCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })

	st.buildSettingsCard(r, "browser-set-bookmarks", func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
			ui.Text(locales.BrowserSettingsBookmarksTitle).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
			)
			ui.Text(locales.BrowserSettingsBookmarksDesc).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Width(150)).Children(func() {
				form.TextField(form.TextFieldSpec{
					BoxKey:      "browser-bm-title-box",
					InputKey:    "browser-bm-title-in",
					Value:       st.newBookmarkTitleSig,
					Label:       locales.BrowserBookmarkTitlePlaceholder,
					Placeholder: locales.BrowserBookmarkTitlePlaceholder,
				})
			})
			ui.Row().Style(s.Grow(1), s.MinWidth(140)).Children(func() {
				form.TextField(form.TextFieldSpec{
					BoxKey:      "browser-bm-url-box",
					InputKey:    "browser-bm-url-in",
					Value:       st.newBookmarkURLSig,
					Label:       locales.BrowserBookmarkUrlPlaceholder,
					Placeholder: locales.BrowserBookmarkUrlPlaceholder,
					OnChange: func(_ string) {
						if st.bookmarkErrSig.Peek() != "" {
							st.bookmarkErrSig.Set("")
						}
					},
					OnTextKey: func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEnter {
							st.addBookmark()
							return true
						}
						return false
					},
				})
			})
			action.Button(action.ButtonSpec{
				Key:     "browser-bm-add-btn",
				Label:   locales.BrowserBookmarkAdd,
				Icon:    icons.Plus,
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: st.addBookmark,
			})
		})
		ui.Show(func() bool { return st.bookmarkErrSig.Get() != "" }, func() {
			ui.Text(st.bookmarkErrSig.Get).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
		})

		bmListMemo := ui.NewMemoFunc(func() []browserBookmark {
			_ = st.revSig.Get()
			return append([]browserBookmark(nil), st.bookmarks...)
		}, slices.Equal)

		ui.Show(func() bool { return len(bmListMemo.Get()) == 0 }, func() {
			ui.Text(locales.BrowserBookmarkEmpty).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
		})
		ui.For(bmListMemo, settingsBookmarkKey, func(b browserBookmark) {
			bmKey := settingsBookmarkKey(b)
			bmTitle := strings.TrimSpace(b.Title)
			if bmTitle == "" {
				bmTitle = b.URL
			}
			bmURL := b.URL
			ui.Row().Key("browser-set-bm-"+bmKey).Style(
				s.Width(s.Fill), s.Align(s.Center), s.Padding(theme.Space4, 0), s.Gap(theme.Space6),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft),
			).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "browser-bm-open-" + bmKey,
					Label:      func() string { return bmTitle },
					Tone:       primitive.ToneGhost,
					Radius:     primitive.RadiusSM,
					Height:     theme.HeightSM,
					Padding:    s.Padding(0, theme.Space4),
					Gap:        theme.Space8,
					Align:      s.Center,
					Justify:    s.Start,
					ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
					OnClick:    func() { st.openBookmark(bmURL) },
					Children: func(_ primitive.InteractiveState) {
						ui.Icon(icons.Globe).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted), s.NoShrink(true))
						ui.Text(bmTitle).Style(s.FontSize(theme.FontSmall), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true))
						ui.Text(bmURL).Style(
							s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
							s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
						)
					},
				})
				action.IconButton(action.IconSpec{
					Key:        "browser-bm-del-" + bmKey,
					Icon:       icons.Trash2,
					Label:      locales.BrowserBookmarkRemove,
					Size:       theme.HeightXS,
					IconSize:   12,
					Tone:       action.IconToneDangerHover,
					ShrinkZero: true,
					OnClick:    func() { st.removeBookmark(bmKey) },
				})
			})
		})
	})
}

func (st *browserSettingsState) buildChromeSyncCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })

	st.buildSettingsCard(r, "browser-set-chrome-sync", func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(locales.BrowserSettingsChromeSyncTitle).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(locales.BrowserSettingsChromeSyncDesc).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted),
				)
			})
			ui.DynamicOn(func() bool {
				_ = st.revSig.Get()
				return st.chromeSyncSupported()
			}, func(supported bool) {
				if supported {
					form.Switch("browser-set-chrome-switch", locales.BrowserSettingsChromeSyncTitle, st.chromeSyncSig, func(on bool) {
						if on {
							// 因为 SwitchBase 在回调前已翻转信号，在用户点击确认弹窗「允许同步」前先恢复关闭态防状态区闪现。
							st.chromeSyncSig.Set(false)
							st.setSyncConfirmOpen(true)
							return
						}
						st.disableChromeSync()
					})
					return
				}
				display.Badge(display.BadgeSpec{
					Key:  "browser-chrome-unsupported",
					Text: func() string { return "macOS" },
					Tone: display.BadgeNeutral,
				})
			})
		})

		ui.Show(func() bool {
			_ = st.revSig.Get()
			return st.chromeSyncSupported()
		}, func() {
			ui.Row().Key("browser-set-chrome-profile-row").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8),
			).Children(func() {
				ui.Text(locales.BrowserSettingsChromeProfileTitle).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0),
				)
				form.Select(form.SelectSpec{
					Key:   "browser-set-chrome-profile-sel",
					Value: st.selectedProfileDisplayLabel,
					Width: 168,
					Open:  st.profileMenuOpenSig.Get,
					Ref:   &st.profileAnchor,
					OnClick: func() {
						st.setProfileMenuOpen(!st.profileMenuOpenSig.Peek())
					},
				})
				action.IconButton(action.IconSpec{
					Key:        "browser-chrome-profiles-refresh",
					Icon:       icons.RefreshCw,
					Label:      locales.BrowserSettingsChromeProfilesRefresh,
					Size:       theme.HeightSM,
					IconSize:   13,
					ShrinkZero: true,
					OnClick:    func() { st.loadProfiles(true) },
				})
			})
		})

		ui.DynamicOn(func() settingsChromeViewKey {
			_ = st.revSig.Get()
			supported := st.chromeSyncSupported()
			cur := st.settings
			status := cur.ChromeSyncStatus
			key := settingsChromeViewKey{
				supported: supported,
				enabled:   cur.ChromeCookieSync && cur.ChromeSyncConfirmed,
				paused:    !cur.ChromeSyncConfirmed,
			}
			if status != nil {
				key.fda = status.NeedsFDA
				key.count = status.SyncedCount
				key.paused = status.Paused || !cur.ChromeSyncConfirmed
				key.cleanupFailed = !status.Enabled && strings.TrimSpace(status.LastErrMessage) != ""
			}
			return key
		}, func(sk settingsChromeViewKey) {
			if !sk.supported {
				ui.Text(locales.BrowserSettingsChromeSyncUnsupported).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
				)
				return
			}
			if !sk.enabled {
				if sk.cleanupFailed {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Icon(icons.ShieldAlert).Style(s.Width(14), s.Height(14), s.TextColor(warn), s.NoShrink(true))
						ui.Text(locales.BrowserSettingsChromeCleanupFailed).Style(
							s.FontSize(theme.FontCaption), s.TextColor(warn), s.Grow(1), s.MinWidth(0),
						)
						action.Button(action.ButtonSpec{
							Key:     "browser-retry-cleanup",
							Label:   locales.CommonRetry,
							Icon:    icons.RefreshCw,
							Tone:    action.ToneOutline,
							Size:    action.SizeXS,
							OnClick: st.disableChromeSync,
						})
					})
				}
				return
			}
			if sk.fda {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Icon(icons.ShieldAlert).Style(s.Width(14), s.Height(14), s.TextColor(warn), s.NoShrink(true))
					ui.Text(locales.BrowserSettingsChromeFdaNeeded).Style(
						s.FontSize(theme.FontCaption), s.TextColor(warn), s.Grow(1), s.MinWidth(0),
					)
					action.Button(action.ButtonSpec{
						Key:     "browser-fda-guide-btn",
						Label:   locales.BrowserSettingsChromeFdaGuide,
						Tone:    action.ToneOutline,
						Size:    action.SizeXS,
						OnClick: st.openFDAGuide,
					})
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				if sk.paused {
					ui.Text(locales.BrowserSettingsChromePaused).Style(
						s.FontSize(theme.FontCaption), s.TextColor(warn), s.Grow(1), s.MinWidth(0),
					)
				} else {
					count := sk.count
					ui.Text(func() string {
						return locales.BrowserSettingsChromeCount(count)
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1))
				}
				btnLabel := locales.BrowserSettingsChromeSyncNow
				if sk.paused {
					btnLabel = locales.CommonRetry
				}
				action.Button(action.ButtonSpec{
					Key:     "browser-chrome-sync-now",
					Label:   btnLabel,
					Icon:    icons.RefreshCw,
					Tone:    action.ToneOutline,
					Size:    action.SizeXS,
					OnClick: st.syncChromeNow,
				})
			})
		})

		ui.Row().Style(
			s.Width(s.Fill), s.Padding(theme.Space8, 0, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft),
		).Children(func() {
			action.Button(action.ButtonSpec{
				Key:     "browser-clear-data-btn",
				Label:   locales.BrowserSettingsClearDataBtn,
				Icon:    icons.Trash2,
				Tone:    action.ToneDangerOutline,
				Size:    action.SizeSM,
				OnClick: func() { st.setClearConfirmOpen(true) },
			})
		})
	})
}
