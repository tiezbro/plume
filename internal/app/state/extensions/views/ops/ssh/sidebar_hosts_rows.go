// sidebar_hosts_rows.go 实现侧栏主机过滤排序分组、可折叠吸顶分组头、单条主机行（连接状态指示与悬停操作组）
// 以及右键上下文菜单。
package ssh

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func filterAndSortHosts(hosts []pluginapi.SSHHostView, pinned map[string]bool, query string) []pluginapi.SSHHostView {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]pluginapi.SSHHostView, 0, len(hosts))
	for _, h := range hosts {
		if q != "" && !matchHostQuery(h, q) {
			continue
		}
		out = append(out, h)
	}
	slices.SortStableFunc(out, func(a, b pluginapi.SSHHostView) int {
		if aFav, bFav := pinned[a.ID], pinned[b.ID]; aFav != bFav {
			if aFav {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.LastConnectedAt, a.LastConnectedAt); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func matchHostQuery(h pluginapi.SSHHostView, q string) bool {
	if strings.Contains(strings.ToLower(h.Name), q) ||
		strings.Contains(strings.ToLower(h.Address), q) ||
		strings.Contains(strings.ToLower(h.User), q) ||
		strings.Contains(strings.ToLower(h.Group), q) ||
		strings.Contains(strings.ToLower(h.Notes), q) {
		return true
	}
	for _, tag := range h.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func groupHostsForSidebar(hosts []pluginapi.SSHHostView, pinnedSet map[string]bool, query, loc string) []hostSection {
	m := locales.In(loc)
	if strings.TrimSpace(query) != "" {
		return []hostSection{{
			Key:         sshSecSearch,
			Title:       fmt.Sprintf("%s (%d)", m.SshHostsTitle(), len(hosts)),
			Collapsible: false,
			Hosts:       hosts,
		}}
	}
	var pinned []pluginapi.SSHHostView
	var ungrouped []pluginapi.SSHHostView
	byGroup := map[string][]pluginapi.SSHHostView{}
	var groupOrder []string
	for _, h := range hosts {
		if pinnedSet[h.ID] {
			pinned = append(pinned, h)
			continue
		}
		g := strings.TrimSpace(h.Group)
		if g == "" {
			ungrouped = append(ungrouped, h)
			continue
		}
		if _, ok := byGroup[g]; !ok {
			groupOrder = append(groupOrder, g)
		}
		byGroup[g] = append(byGroup[g], h)
	}
	var out []hostSection
	if len(pinned) > 0 {
		out = append(out, hostSection{Key: sshSecPinned, Title: m.SidebarSectionPinned(), Collapsible: true, Hosts: pinned})
	}
	for _, g := range groupOrder {
		out = append(out, hostSection{Key: "grp-" + g, Title: g, GroupToAdd: g, Collapsible: true, Hosts: byGroup[g]})
	}
	if len(ungrouped) > 0 {
		title := m.SshHostsTitle()
		if len(groupOrder) > 0 {
			title = "未分组"
		}
		out = append(out, hostSection{Key: sshSecUngrouped, Title: title, Collapsible: true, Hosts: ungrouped})
	}
	return out
}

func visibleHostIDs(sections []hostSection, collapsed map[string]bool) []string {
	var out []string
	for _, sec := range sections {
		if sec.Collapsible && collapsed[sec.Key] {
			continue
		}
		for _, h := range sec.Hosts {
			out = append(out, h.ID)
		}
	}
	return out
}

func (st *sidebarState) buildHostSectionGroup(
	secKey string,
	snapMemo *ui.Memo[*sidebarHostsSnap],
	secKeysMemo *ui.Memo[[]string],
	applyStickyBg func(ui.Element),
	reducedFn func() bool,
) {
	kp := st.keyPrefix
	openFn := func() bool {
		sec, ok := snapMemo.Get().ByKey[secKey]
		return !ok || !sec.Collapsible || !st.isSectionCollapsed(secKey)
	}
	hostIDsMemo := ui.NewMemoFunc(func() []string {
		sec, ok := snapMemo.Get().ByKey[secKey]
		if !ok {
			return nil
		}
		ids := make([]string, len(sec.Hosts))
		for i, h := range sec.Hosts {
			ids[i] = h.ID
		}
		return ids
	}, slices.Equal)

	ui.Column().Key(kp+"ssh-sec-wrap-"+secKey).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			keys := secKeysMemo.Get()
			if len(keys) > 0 && keys[0] != secKey {
				return s.Padding(14, 0, 0, 0)
			}
			return s.Padding(0)
		}),
	).Children(func() {
		st.buildHostSectionHeader(secKey, snapMemo, openFn, applyStickyBg, reducedFn)
		display.CollapseDynamic(kp+"ssh-col-"+secKey, openFn, reducedFn, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.For(hostIDsMemo, func(id string) string { return id }, func(hostID string) {
					st.buildHostRow(hostID, snapMemo)
				})
			})
		})
	})
}

func (st *sidebarState) buildHostSectionHeader(
	secKey string,
	snapMemo *ui.Memo[*sidebarHostsSnap],
	openFn func() bool,
	applyStickyBg func(ui.Element),
	reducedFn func() bool,
) {
	r := theme.Reader()
	key := st.keyPrefix + "ssh-sec-" + secKey
	collapsible := secKey != sshSecSearch
	canAdd := secKey != sshSecSearch

	wrap := ui.Box().Key("box-"+key).Style(s.Width(s.Fill), s.Position(s.Sticky), s.Top(0), s.ZIndex(20))
	if applyStickyBg != nil {
		applyStickyBg(wrap)
	}
	hoveredSig := ui.NewSignal(false)
	wrap.OnHover(func(in bool) { hoveredSig.Set(in) })
	fgColor := func() s.Color {
		cur := r.Get()
		if hoveredSig.Get() {
			return cur.InkMuted
		}
		return cur.InkFaint
	}
	titleFn := func() string { return snapMemo.Get().ByKey[secKey].Title }
	countsFn := func() (live, total int) {
		_ = st.ws.SessionsSnapshot()
		hosts := snapMemo.Get().ByKey[secKey].Hosts
		return st.ws.ConnectedCountForHosts(hosts), len(hosts)
	}

	wrap.Children(func() {
		renderContent := func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(titleFn).Style(
					s.FontSize(13), s.FontWeight(theme.WeightMedium),
					s.TextColor(fgColor), s.SingleLine(true), s.MinWidth(0),
				)
				if collapsible {
					buildSidebarChevronReveal(openFn, hoveredSig, r, reducedFn)
				}
				ui.Spacer()
				ui.Show(func() bool {
					live, _ := countsFn()
					return !openFn() || live > 0
				}, func() {
					rowAttrs := []s.Attr{s.Gap(4), s.Align(s.Center)}
					if canAdd {
						alpha := theme.AnimateToOrJump(func() float32 {
							if hoveredSig.Get() {
								return 0
							}
							return 1
						}, sidebarHoverFadeAnim(), reducedFn)
						rowAttrs = append(rowAttrs, ui.LiveOpacity(alpha))
					}
					ui.Row().Key(key + "-summary").Style(rowAttrs...).Children(func() {
						ui.Show(func() bool {
							live, _ := countsFn()
							return live > 0
						}, func() {
							ui.Box().Style(
								s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
								s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })),
							)
						})
						ui.Text(func() string {
							live, total := countsFn()
							if live > 0 {
								return fmt.Sprintf("%d/%d", live, total)
							}
							return strconv.Itoa(total)
						}).Style(s.FontSize(11.5), s.TextColor(fgColor), s.SingleLine(true))
					})
				})
			})
		}
		if collapsible {
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:      key,
				Label:    titleFn,
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusBtn,
				Height:   28,
				Padding:  s.Padding(0, 8),
				Expanded: openFn,
				OnClick:  func() { st.toggleSectionCollapsed(secKey) },
				Children: func(_ primitive.InteractiveState) { renderContent() },
			})
		} else {
			ui.Row().Key(key).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Align(s.Center)).Children(renderContent)
		}
		if canAdd {
			ui.Show(hoveredSig, func() {
				addLbl := func() string { return sidebarMessages(st.ctx).SshHostsAdd() }
				theme.ApplyMotion(
					ui.Row().Key(key+"-actions").Style(
						s.Position(s.Absolute), s.Right(6), s.Bottom(0), s.Height(28), s.Align(s.Center), s.Gap(2),
					),
					sidebarHoverRevealSpec(),
				).Children(func() {
					action.IconButton(action.IconSpec{
						Key:      key + "-add",
						Icon:     icons.Plus,
						Label:    addLbl,
						Tooltip:  addLbl,
						Size:     22,
						IconSize: 13,
						OnClick:  func() { st.ws.OpenNewHostForm(snapMemo.Peek().ByKey[secKey].GroupToAdd) },
					})
				})
			})
		}
	})
}

func buildSidebarChevronReveal(
	openFn func() bool,
	hovered *ui.Signal[bool],
	r ui.Reader[theme.Palette],
	reducedFn func() bool,
) {
	alpha := theme.AnimateToOrJump(func() float32 {
		if hovered.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong, NonMotion: true}, reducedFn)
	rot := theme.AnimateToOrJump(func() float32 {
		if openFn() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, reducedFn)
	ui.Icon(icons.Chevron).Style(
		s.Width(12), s.Height(12), s.NoShrink(true),
		s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		ui.LiveOpacity(alpha),
		ui.LivePose(ui.AnimatedPose{Rotate: rot}),
	)
}

func (st *sidebarState) buildHostRow(hostID string, snapMemo *ui.Memo[*sidebarHostsSnap]) {
	r := theme.Reader()
	kp := st.keyPrefix
	rowKey := kp + "ssh-host-row-" + hostID
	readHost := func() pluginapi.SSHHostView { return snapMemo.Get().ByID[hostID] }
	peekHost := func() pluginapi.SSHHostView { return snapMemo.Peek().ByID[hostID] }
	isConnected := func() bool {
		_ = st.ws.SessionsSnapshot()
		return st.ws.IsHostConnected(hostID)
	}
	isActive := func() bool {
		_ = st.ws.SessionsSnapshot()
		return isHostRowActive(st.ws, hostID)
	}

	hoveredSig := ui.NewSignal(false)
	pressedSig := ui.NewSignal(false)
	kbModeSig := ui.NewSignal(false)
	var shell ui.Element
	revealMemo := ui.NewMemo(func() bool {
		return hoveredSig.Get() || (kbModeSig.Get() && shell.Valid() && shell.FocusWithin())
	})

	shell = ui.Box().Key(rowKey).Ref(&shell).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			cur := r.Get()
			hov := hoveredSig.Get()
			act := isActive()
			bg := s.Transparent
			switch {
			case pressedSig.Get():
				bg = cur.Elevated
			case act && hov:
				bg = cur.Ink.Alpha(theme.Lerp(0.085, 0.14, cur.DarkMix))
			case act:
				bg = cur.Ink.Alpha(theme.Lerp(0.06, 0.11, cur.DarkMix))
			case hov:
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg))
		}),
		theme.HoverOf(r),
	)
	shell.OnHover(func(in bool) { hoveredSig.Set(in) })

	shell.Children(func() {
		mainBtn := action.RowSurface(primitive.ClickableBoxSpec{
			Key:              rowKey + "-btn",
			Label:            func() string { return readHost().Name },
			Tooltip:          func() string { return formatHostRowTooltip(readHost()) },
			TooltipPlacement: theme.TooltipRight,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusBtn,
			ExtraStyle: []s.Attr{
				s.Dynamic(func() s.Attr {
					rightPad := float32(8)
					if revealMemo.Get() {
						// 3 颗 22px 悬停操作按钮与间距合计约 78px，避免与主机名或地址叠字。
						rightPad = 78
					}
					return s.Padding(6, rightPad, 6, 10)
				}),
				theme.LivePressMotion(),
			},
			OnClick: func() { st.connectOrFocusHost(hostID, false) },
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(
						s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							cur := r.Get()
							if isConnected() {
								return s.Of(s.Background(cur.Ok), s.BorderWidth(0))
							}
							return s.Of(s.Background(s.Transparent), s.BorderWidth(1.2), s.BorderColor(cur.InkFaint.Alpha(0.55)))
						}),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
							ui.Text(func() string { return readHost().Name }).Style(
								s.FontSize(13.5), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
								s.Dynamic(func() s.Attr {
									cur := r.Get()
									w := theme.WeightRegular
									if isActive() {
										w = theme.WeightMedium
									}
									return s.Of(s.FontWeight(w), s.TextColor(cur.Ink))
								}),
							)
							ui.Show(func() bool { return st.ws.IsHostPinned(hostID) && !revealMemo.Get() }, func() {
								ui.Icon(icons.StarFilled).Style(
									s.Width(10.5), s.Height(10.5), s.NoShrink(true),
									s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning.Alpha(0.85) })),
								)
							})
						})
						ui.Text(func() string {
							item := readHost()
							baseSub := fmt.Sprintf("%s@%s", item.User, formatEndpoint(item.Address, item.Port))
							if !revealMemo.Get() && len(item.Tags) > 0 {
								return baseSub + " · " + item.Tags[0]
							}
							return baseSub
						}).Style(
							s.FontSize(11.5), s.SingleLine(true), s.MinWidth(0),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
						)
					})
				})
			},
		})
		mainBtn.OnPress(func(down bool) {
			pressedSig.Set(down)
			if down {
				kbModeSig.Set(false)
			}
		})
		mainBtn.OnFocus(func(focused bool) {
			if focused && mainBtn.FocusVisible() {
				kbModeSig.Set(true)
			} else if !focused {
				kbModeSig.Set(false)
			}
		})
		openMenuByKey := func() {
			b := mainBtn.Bounds()
			st.openContextMenu(hostID, ui.Point{X: b.X + b.W/2, Y: b.Y + b.H})
		}
		mainBtn.OnShortcut(0, ui.KeyContextMenu, openMenuByKey)
		mainBtn.OnShortcut(ui.Shift, ui.KeyF10, openMenuByKey)
		mainBtn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 {
				st.openContextMenu(hostID, ev.Window)
			}
		})

		ui.Show(revealMemo, func() {
			theme.ApplyMotion(
				ui.Row().Key(rowKey+"-hover-actions").Style(
					s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0), s.Align(s.Center), s.Gap(2),
				),
				sidebarHoverRevealSpec(),
			).Children(func() {
				connLbl := func() string {
					if isConnected() {
						return "新建连接"
					}
					return sidebarMessages(st.ctx).SshHostConnect()
				}
				action.IconButton(action.IconSpec{
					Key:      kp + "ssh-conn-" + hostID,
					Icon:     icons.Terminal,
					Label:    connLbl,
					Tooltip:  connLbl,
					Size:     22,
					IconSize: 13,
					OnClick:  func() { st.connectOrFocusHost(hostID, true) },
				})
				st.buildFavoriteToggleButton(kp+"ssh-star-"+hostID, hostID)
				editLbl := func() string { return sidebarMessages(st.ctx).SshHostEditTitle() }
				action.IconButton(action.IconSpec{
					Key:      kp + "ssh-edit-" + hostID,
					Icon:     icons.Pencil,
					Label:    editLbl,
					Tooltip:  editLbl,
					Size:     22,
					IconSize: 13,
					OnClick:  func() { st.ws.OpenEditHostForm(peekHost()) },
				})
			})
		})
	})
}

// buildFavoriteToggleButton 以稳定节点承载收藏开关与 Tooltip，避免点击切换图标时重建按钮触发 Tooltip 失效。
func (st *sidebarState) buildFavoriteToggleButton(key, hostID string) {
	isFav := func() bool { return st.ws.IsHostPinned(hostID) }
	starLbl := func() string { return favoriteActionLabel(sidebarMessages(st.ctx), isFav()) }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   starLbl,
		Tooltip: starLbl,
		Tone:    primitive.ToneSubtle,
		Radius:  primitive.RadiusSM,
		Width:   22,
		Height:  22,
		Align:   s.Center,
		Justify: s.Center,
		Active:  isFav,
		OnClick: func() { st.toggleFavorite(hostID) },
		Children: func(_ primitive.InteractiveState) {
			ui.Show(isFav, func() {
				action.AnimatedIconGroup(key+"-on", icons.StarFilled, 13, s.Color{})
			})
			ui.Show(func() bool { return !isFav() }, func() {
				action.AnimatedIconGroup(key+"-off", icons.Star, 13, s.Color{})
			})
		},
	})
}

func formatHostRowTooltip(item pluginapi.SSHHostView) string {
	tip := fmt.Sprintf("%s@%s", item.User, formatEndpoint(item.Address, item.Port))
	if item.Group != "" {
		tip += " · " + item.Group
	}
	if len(item.Tags) > 0 {
		tip += " [" + strings.Join(item.Tags, ", ") + "]"
	}
	if item.Notes != "" {
		tip += "\n" + item.Notes
	}
	return tip
}

type hostCtxMenuKey struct {
	hostID string
	x      float32
	y      float32
	loc    string
}

func (st *sidebarState) buildHostContextMenu(snapMemo *ui.Memo[*sidebarHostsSnap]) {
	kp := st.keyPrefix
	ui.DynamicOn(func() hostCtxMenuKey {
		menu := st.ctxMenuSig.Get()
		if menu.HostID == "" {
			return hostCtxMenuKey{}
		}
		return hostCtxMenuKey{hostID: menu.HostID, x: menu.Point.X, y: menu.Point.Y, loc: sidebarLocale(st.ctx)}
	}, func(mk hostCtxMenuKey) {
		if mk.hostID == "" {
			return
		}
		host, ok := snapMemo.Peek().ByID[mk.hostID]
		if !ok {
			if found, exists := st.ws.FindHost(mk.hostID); exists {
				host = found
			} else {
				return
			}
		}
		m := locales.In(mk.loc)
		connected := st.ws.IsHostConnected(host.ID)
		connTitle := m.SshHostConnect()
		if connected {
			connTitle = "新建连接"
		}
		pinned := st.ws.pinnedHosts[host.ID]
		favIcon := icons.Star
		if pinned {
			favIcon = icons.StarFilled
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       kp + "ssh-host-ctx-menu",
			FromPoint: true,
			Point:     ui.Point{X: mk.x, Y: mk.y},
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthCompact,
			Surface:   overlay.SurfaceMenu,
			Label:     func() string { return host.Name },
			OnClose:   st.closeContextMenu,
			Body: func(_ ui.Element) {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   kp + "ssh-ctx-conn",
					Title: connTitle,
					Icon:  icons.Terminal,
					OnClick: func() {
						st.closeContextMenu()
						st.connectOrFocusHost(host.ID, connected)
					},
				})
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   kp + "ssh-ctx-edit",
					Title: m.SshHostEditTitle(),
					Icon:  icons.Pencil,
					OnClick: func() {
						st.closeContextMenu()
						st.ws.OpenEditHostForm(host)
					},
				})
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   kp + "ssh-ctx-fav",
					Title: favoriteActionLabel(m, pinned),
					Icon:  favIcon,
					OnClick: func() {
						st.closeContextMenu()
						st.toggleFavorite(host.ID)
					},
				})
				overlay.MenuSeparator()
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:     kp + "ssh-ctx-del",
					Title:   m.SshHostDelete(),
					Icon:    icons.Trash2,
					Danger:  true,
					OnClick: func() { st.requestDeleteHost(host) },
				})
			},
		})
	})
}

func isHostRowActive(ws *sshWorkspace, hostID string) bool {
	if sel := ws.SelectedHostID(); sel != "" {
		return sel == hostID
	}
	return ws.IsHostActive(hostID)
}

func favoriteActionLabel(m locales.Messages, fav bool) string {
	if fav {
		return m.ModelMenuUnfavoriteTooltip()
	}
	return m.ModelMenuFavoriteTooltip()
}
