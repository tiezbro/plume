// toolbar_suggest.go 实现浏览器地址栏书签/历史联想建议条、窄面板「更多」收纳工具浮层，
// 以及非单顶栏宿主模式下的兼容内联多标签条。
package browser

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *browserPanelState) buildInnerTabStrip(stateMemo *ui.Memo[*browserPanelSnap]) {
	r := st.r
	controlCursor := theme.ControlCursor()
	lockedMemo := ui.NewMemo(func() bool {
		snap := stateMemo.Get()
		return snap.activeTabLock.Locked || (snap.activeTab == nil && snap.agentLock.Locked)
	})
	tabIDsMemo := ui.NewMemoFunc(func() []string {
		tabs := stateMemo.Get().tabs
		ids := make([]string, len(tabs))
		for i, t := range tabs {
			ids[i] = t.ID
		}
		return ids
	}, slices.Equal)
	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.Row().Key(st.kp+"-tabs").Style(
		s.Width(s.Fill), s.Height(32), s.NoShrink(true),
		s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center), s.BorderWidth(0, 0, 0.5, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.BorderColor(cur.LineSoft), s.Background(cur.Sidebar))
		}),
	).Children(func() {
		ui.For(tabIDsMemo, func(id string) string { return id }, func(tabID string) {
			findTab := func(tabs []pluginapi.BrowserTabView) (pluginapi.BrowserTabView, bool) {
				for _, t := range tabs {
					if t.ID == tabID {
						return t, true
					}
				}
				return pluginapi.BrowserTabView{}, false
			}
			isActiveMemo := ui.NewMemo(func() bool {
				snap := stateMemo.Get()
				return snap.activeTab != nil && snap.activeTab.ID == tabID
			})
			isDormantMemo := ui.NewMemo(func() bool {
				if t, ok := findTab(stateMemo.Get().tabs); ok {
					return !t.Loaded && !t.Loading && !t.Creating
				}
				return false
			})
			seg := panelSanitizeKey(tabID)
			pill := ui.Row().Key(st.kp+"-tab-"+seg).Style(
				s.Height(24), s.MaxWidth(160), s.Padding(0, theme.Space6), s.Gap(theme.Space4),
				s.Align(s.Center), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur, active, locked := r.Get(), isActiveMemo.Get(), lockedMemo.Get()
					bg, border := s.Transparent, s.Transparent
					if active {
						bg, border = cur.Card, cur.LineSoft
					}
					cursor := controlCursor()
					if locked {
						cursor = s.CursorDefault
					}
					parts := []s.Attr{
						s.Radius(cur.RBtn), s.BorderColor(border), s.Background(bg),
						s.Cursor(cursor), theme.HoverAttr(cur.Animating),
					}
					if !active && !locked {
						parts = append(parts, s.Hover(s.Background(cur.CardHover)))
					}
					return s.Of(parts...)
				}),
			)
			pill.Children(func() {
				ui.Show(isDormantMemo.Get, func() {
					ui.Box().Key(st.kp+"-tab-dormant-"+seg).Style(
						s.Width(5), s.Height(5), s.Radius(999), s.NoShrink(true), s.Background(inkFaint),
					)
				})
				ui.Text(func() string {
					if t, ok := findTab(stateMemo.Get().tabs); ok {
						return panelTabTitle(t)
					}
					return ""
				}).Style(
					s.FontSize(theme.FontLabel),
					s.TextColor(func() s.Color {
						if isDormantMemo.Get() && !isActiveMemo.Get() {
							return inkMuted()
						}
						return ink()
					}),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				action.IconButton(action.IconSpec{
					Key:        st.kp + "-tab-close-" + seg,
					Icon:       icons.Close,
					Label:      panelLocFn(locales.Messages.BrowserCloseTab),
					Size:       16,
					IconSize:   10,
					NoTooltip:  true,
					ShrinkZero: true,
					Disabled:   lockedMemo.Get,
					OnClick:    func() { st.closeTab(tabID) },
				})
			})
			pill.OnClick(func() {
				if lockedMemo.Peek() {
					return
				}
				if t, ok := findTab(stateMemo.Peek().tabs); ok {
					st.switchTab(t)
				}
			})
		})
		action.IconButton(action.IconSpec{
			Key:        st.kp + "-new-tab",
			Icon:       icons.Plus,
			Label:      panelLocFn(locales.Messages.BrowserNewTab),
			Tooltip:    panelLocFn(locales.Messages.BrowserNewTab),
			Size:       24,
			IconSize:   13,
			ShrinkZero: true,
			Disabled:   lockedMemo.Get,
			OnClick:    func() { st.startNewBlankTab() },
		})
	})
}

func (st *browserPanelState) buildAddressSuggestRow(
	stateMemo *ui.Memo[*browserPanelSnap],
	lockedMemo *ui.Memo[bool],
) {
	r := st.r
	type suggestKey struct {
		hasTab, locked bool
		draft, curURL  string
		bmRev          uint64
		histCount      int
	}
	ui.DynamicOn(func() suggestKey {
		snap := stateMemo.Get()
		return suggestKey{
			hasTab:    snap.activeTab != nil,
			locked:    lockedMemo.Get(),
			draft:     st.addrDraftSig.Get(),
			curURL:    snap.curURL,
			bmRev:     st.bookmarkRev.Get(),
			histCount: len(st.history),
		}
	}, func(sk suggestKey) {
		if !sk.hasTab || sk.locked || sk.draft == "" || sk.draft == sk.curURL {
			return
		}
		bmHits := panelMatchBookmarks(st.surfaceState.Settings, sk.draft, 5)
		seenURLs := make(map[string]bool, len(bmHits))
		for _, bm := range bmHits {
			seenURLs[strings.ToLower(strings.TrimSpace(bm.URL))] = true
		}
		var histHits []panelHistoryEntry
		if remain := 5 - len(bmHits); remain > 0 {
			histHits = st.matchHistory(sk.draft, remain, seenURLs)
		}
		if len(bmHits) == 0 && len(histHits) == 0 {
			return
		}

		ui.Row().Key(st.kp+"-addr-suggest").Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space8), s.Gap(theme.Space6),
			s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 0.5, 0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineFloat.Alpha(0.55)))
			}),
		).Children(func() {
			for i, bm := range bmHits {
				b := bm
				action.Button(action.ButtonSpec{
					Key:     st.kp + "-sug-bm-" + panelBookmarkKey(b, i),
					Label:   func() string { return panelFirstNonEmpty(b.Title, b.URL) },
					Icon:    icons.StarFilled,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { st.navigateFromOmnibox(b.URL, st.consumePendingNewTab()) },
				})
			}
			for i, item := range histHits {
				h := item
				action.Button(action.ButtonSpec{
					Key:     fmt.Sprintf("%s-sug-hist-%d-%s", st.kp, i, panelSanitizeKey(h.URL)),
					Label:   func() string { return panelFirstNonEmpty(h.Title, h.URL) },
					Icon:    icons.Clock,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { st.navigateFromOmnibox(h.URL, st.consumePendingNewTab()) },
				})
			}
		})
	})
}

func (st *browserPanelState) buildMoreToolsPopover(
	stateMemo *ui.Memo[*browserPanelSnap],
	inspectActiveMemo *ui.Memo[bool],
) {
	// 因为原生视图架构已移除旧壳 PanelConsumesEscape，此处保持 HandleEscape=false，
	// 交由 overlay.Popover 默认注册 OverlayShortcut(KeyEscape) 消费 Esc 并与 OnPressOutside 共享 closeOnce。
	overlay.Popover(overlay.PopoverSpec{
		Key:       st.kp + "-more-popover",
		Anchor:    st.moreAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     204,
		Label:     locales.CommonMore,
		OnClose: func() {
			st.moreMenuOpen = false
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := panelLocNow()
			snap := stateMemo.Peek()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   st.kp + "-more-vp",
				Title: curM.BrowserViewportLabel(),
				Icon:  icons.Monitor,
				OnClick: func() {
					st.moreMenuOpen = false
					st.viewportMenuOpen = true
					st.syncCustomViewportDraft(stateMemo.Peek().curVP)
					st.bumpOverlay()
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      st.kp + "-more-inspect",
				Title:    curM.BrowserInspect(),
				Icon:     icons.Telescope,
				Selected: inspectActiveMemo.Get,
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					st.toggleInspect("")
				},
			})
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:   st.kp + "-more-devtools",
				Title: curM.BrowserDevTools(),
				Icon:  icons.Code2,
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					if !st.isLocked() {
						st.sendAction("open_devtools", "", "", nil, false, nil)
					}
				},
			})
			overlay.MenuSeparator()
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      st.kp + "-more-ext-open",
				Title:    curM.BrowserOpenExternal(),
				Icon:     icons.ExternalLink,
				Disabled: snap.curURL == "",
				OnClick: func() {
					st.moreMenuOpen = false
					st.bumpOverlay()
					st.openExternal()
				},
			})
		},
	})
}
