// sidebar_hosts.go 提供 SSH 单列主机树侧栏唯一导出入口 BuildSidebar(v pluginsurface.View)，
// 1:1 复刻 c9e681b7 顶部新建主机胶囊、常驻保焦搜索框、单行运维工具条、键盘导航与工作区同步。
package ssh

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	sshSecPinned    = "__pinned__"
	sshSecUngrouped = "__ungrouped__"
	sshSecSearch    = "__search__"
)

type sidebarInitContext struct {
	KeyPrefix     string `json:"keyPrefix,omitempty"`
	ReducedMotion bool   `json:"reducedMotion,omitempty"`
	VibrantOuter  bool   `json:"vibrantOuter,omitempty"`
	Query         string `json:"query,omitempty"`
}

type hostSection struct {
	Key         string
	Title       string
	GroupToAdd  string
	Collapsible bool
	Hosts       []pluginapi.SSHHostView
}

type sidebarHostsSnap struct {
	Query    string
	Sections []hostSection
	ByKey    map[string]hostSection
	ByID     map[string]pluginapi.SSHHostView
	Visible  []string
}

type hostContextMenu struct {
	HostID string
	Point  ui.Point
}

type sidebarState struct {
	view          pluginsurface.View
	ctx           *ui.Context
	ws            *sshWorkspace
	keyPrefix     string
	forcedReduced bool
	vibrantOuter  bool

	disposed        bool
	collapsedGroups map[string]bool
	scroll          *ui.ScrollState
	searchEl        ui.Element

	searchSig          *ui.Signal[string]
	collapseRevSig     *ui.Signal[uint64]
	ctxMenuSig         *ui.Signal[hostContextMenu]
	deleteTarget       pluginapi.SSHHostView
	deleteTargetIDSig  *ui.Signal[string]
	deleteErrSig       *ui.Signal[string]
	deletingSig        *ui.Signal[bool]
	remoteHosts        []pluginapi.SSHHostView
	remoteHostsRevSig  *ui.Signal[uint64]
	remoteQuery        string
	remoteSearchSeq    uint64
	onFormSecretSignal func(*ui.Signal[string])
}

func newSidebarState(v pluginsurface.View, c *ui.Context, ws *sshWorkspace) *sidebarState {
	var initCtx sidebarInitContext
	_ = decodeJSON(v.InitialContext, &initCtx)
	return &sidebarState{
		view:              v,
		ctx:               c,
		ws:                ws,
		keyPrefix:         initCtx.KeyPrefix,
		forcedReduced:     initCtx.ReducedMotion,
		vibrantOuter:      initCtx.VibrantOuter,
		collapsedGroups:   map[string]bool{},
		scroll:            ui.NewScrollState(),
		searchSig:         ui.NewSignal(initCtx.Query),
		collapseRevSig:    ui.NewSignal(uint64(0)),
		ctxMenuSig:        ui.NewSignal(hostContextMenu{}),
		deleteTargetIDSig: ui.NewSignal(""),
		deleteErrSig:      ui.NewSignal(""),
		deletingSig:       ui.NewSignal(false),
		remoteHostsRevSig: ui.NewSignal(uint64(0)),
	}
}

func (st *sidebarState) reducedFn(r ui.Reader[theme.Palette]) func() bool {
	themeReduced := theme.ReducedOf(r)
	return func() bool {
		return st.forcedReduced || themeReduced()
	}
}

func (st *sidebarState) isSectionCollapsed(key string) bool {
	return st.collapsedGroups != nil && st.collapsedGroups[key]
}

func (st *sidebarState) toggleSectionCollapsed(key string) {
	if st.collapsedGroups == nil {
		st.collapsedGroups = map[string]bool{}
	}
	st.collapsedGroups[key] = !st.collapsedGroups[key]
	bumpRev(st.collapseRevSig)
}

func (st *sidebarState) loadState() {
	if st.disposed {
		return
	}
	st.ws.loadAllState(st.view)
}

func (st *sidebarState) refreshRemoteSearch(query string) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || st.ws.totalHosts <= len(st.ws.hosts) {
		st.remoteQuery = ""
		if len(st.remoteHosts) > 0 {
			st.remoteHosts = nil
			bumpRev(st.remoteHostsRevSig)
		}
		return
	}
	st.remoteQuery = trimmed
	st.remoteSearchSeq++
	seq := st.remoteSearchSeq
	req := pluginapi.TerminalSessionStateRequest{
		Query: trimmed,
		Limit: pluginapi.MaxViewListLimit,
	}
	callRPC(st.view, pluginapi.TerminalSessionRPCState, req, func(raw json.RawMessage, err error) {
		if st.disposed || seq != st.remoteSearchSeq || err != nil {
			return
		}
		var resp pluginapi.TerminalSessionStateResponse
		if decodeJSON(raw, &resp) {
			st.remoteHosts = slices.Clone(resp.Hosts)
			bumpRev(st.remoteHostsRevSig)
		}
	})
}

func (st *sidebarState) triggerManualRefresh() {
	if st.disposed {
		return
	}
	st.loadState()
	callRPC(st.view, pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: actionRefresh,
	}, nil)
}

func (st *sidebarState) attachLifecycle(releaseWS func()) {
	var unsub func()
	if st.view.Subscribe != nil {
		unsub = st.view.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed {
				return
			}
			if needRefresh, _ := st.ws.ApplyEvent(topic, payload); needRefresh {
				st.loadState()
			}
		})
	}
	ui.OnCleanup(func() {
		st.disposed = true
		if unsub != nil {
			unsub()
		}
		st.closeContextMenu()
		st.closeDeleteConfirm()
		st.ws.sidebarMounted = false
		releaseWS()
	})

	// 因为视图构建体同步触发回调写 Signal 会导致 OwnedWrites，所以首屏拉取延后至 c.Post。
	if st.ctx != nil {
		st.ctx.Post(func() {
			if !st.disposed {
				st.loadState()
			}
		})
	}
	if st.view.Shown != nil {
		firstShown := true
		ui.Watch(st.view.Shown.Get, func(shown, prev bool) {
			if firstShown {
				firstShown = false
				return
			}
			if !st.disposed && shown && !prev {
				st.loadState()
			}
		})
	}
	firstRefresh := true
	ui.Watch(st.ws.refreshReqRev.Get, func(_, _ uint64) {
		if firstRefresh {
			firstRefresh = false
			return
		}
		if !st.disposed {
			st.loadState()
		}
	})
}

// BuildSidebar 渲染 SSH 独立页左侧单列主机树侧栏（V20），并托管新建/编辑主机模态表单与删除确认弹窗。
// 须在 MyGo UI 主线程调用；侧栏与 BuildPage 通过同工作区无锁 sshWorkspace 实时同步，卸载时自动清理订阅与秘密输入。
func BuildSidebar(v pluginsurface.View) {
	c := ui.Current()
	r := theme.Reader()
	ws, releaseWS := acquireWorkspace(v)
	ws.sidebarMounted = true

	st := newSidebarState(v, c, ws)
	st.attachLifecycle(releaseWS)
	kp := st.keyPrefix
	reducedFn := st.reducedFn(r)

	snapMemo := st.buildHostsSnapMemo()
	secKeysMemo := ui.NewMemoFunc(func() []string {
		secs := snapMemo.Get().Sections
		out := make([]string, len(secs))
		for i, sec := range secs {
			out[i] = sec.Key
		}
		return out
	}, slices.Equal)

	scrollTopYSig := ui.NewSignal[float32](0)
	applyStickyBg := st.makeStickyBgApplier(r, scrollTopYSig, reducedFn)

	ui.Column().Key(kp+"ssh-sidebar-root").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
	).Children(func() {
		// 顶部固定区：与默认主侧栏「新对话」胶囊保持 0px 像素对齐；搜索框位于此处永不随列表刷新重建。
		ui.Column().Key(kp+"ssh-sidebar-top").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 4, 10), s.Gap(6),
		).Children(func() {
			st.buildNewHostCapsule()
			st.buildSearchBox(snapMemo)
			st.buildOpsBar()
		})

		layout.NativeScroll(kp+"ssh-hosts-scroll", st.scroll, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
			OnScrollElement: func(sc ui.Element) {
				edgefade.AttachVerticalScroll(sc, st.scroll, 14, 22)
				sz := sc.Size()
				ui.Watch(sz.Get, func(curSz, _ ui.Size) {
					if curSz.Height > 0 {
						scrollTopYSig.Set(sc.Bounds().Y)
					}
				})
			},
		}, func() {
			listCol := ui.Column().Key(kp+"ssh-hosts-list").Style(
				s.Width(s.Fill), s.Padding(6, 10, 8, 10),
			)
			listCol.OnKey(func(ev ui.KeyEvent) bool {
				return st.handleListKey(snapMemo.Peek(), ev)
			})
			listCol.Children(func() {
				feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
					Key:     kp + "ssh-hosts-cf",
					Reduced: reducedFn,
					Loading: func() bool {
						_ = st.ws.hostsRev.Get()
						return st.view.Call != nil && !st.ws.initialLoaded && len(st.ws.hosts) == 0
					},
					OverlayBg: func(cur theme.Palette) s.Color { return cur.Sidebar },
					Skeleton: func() {
						ui.Column().Key(kp+"ssh-hosts-sk").Style(s.Width(s.Fill), s.Padding(theme.Space6, 0), s.Gap(theme.Space8)).Children(func() {
							feedback.Skeleton(feedback.SkeletonSpec{Key: kp + "ssh-sk-hd", Shape: feedback.SkeletonText, Width: s.Px(68), Height: 10})
							widths := []float32{78, 66, 86, 72, 62}
							for i, pct := range widths {
								ui.Row().Key(fmt.Sprintf("%sssh-sk-row-%d", kp, i)).Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
									feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%sssh-sk-dot-%d", kp, i), Shape: feedback.SkeletonCircle, Height: 10})
									feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%sssh-sk-lbl-%d", kp, i), Shape: feedback.SkeletonText, Width: s.Percent(pct), Height: 12})
								})
							}
						})
					},
					Content: func() {
						ui.Show(func() bool { return len(snapMemo.Get().ByID) == 0 }, func() {
							ui.Column().Key(kp+"ssh-sidebar-empty").Style(
								s.Width(s.Fill), s.Padding(24, 8), s.Align(s.Center),
							).Children(func() {
								ui.Text(func() string {
									m := sidebarMessages(c)
									if strings.TrimSpace(snapMemo.Get().Query) != "" {
										return m.ToolSummaryMatchNotFound()
									}
									return m.SshHostsEmpty()
								}).Style(
									s.FontSize(13), s.LineHeight(1.625),
									s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
								)
							})
						})
						ui.Show(func() bool { return len(snapMemo.Get().ByID) > 0 }, func() {
							ui.For(secKeysMemo, func(k string) string { return k }, func(secKey string) {
								st.buildHostSectionGroup(secKey, snapMemo, secKeysMemo, applyStickyBg, reducedFn)
							})
						})
					},
				})
			})
		})
	})

	st.buildHostContextMenu(snapMemo)
	buildHostFormModalHost(st)
	buildDeleteConfirmModal(st)
}

func (st *sidebarState) buildHostsSnapMemo() *ui.Memo[*sidebarHostsSnap] {
	return ui.NewMemo(func() *sidebarHostsSnap {
		_ = st.collapseRevSig.Get()
		_ = st.remoteHostsRevSig.Get()
		query := st.searchSig.Get()
		source := st.ws.HostsSnapshot()
		if trimmed := strings.TrimSpace(query); trimmed != "" && st.remoteQuery == trimmed && len(st.remoteHosts) > 0 {
			source = st.remoteHosts
		}
		filtered := filterAndSortHosts(source, query)
		snap := &sidebarHostsSnap{
			Query: query,
			ByKey: make(map[string]hostSection, 4),
			ByID:  make(map[string]pluginapi.SSHHostView, len(filtered)),
		}
		for _, h := range filtered {
			snap.ByID[h.ID] = h
		}
		if len(filtered) > 0 {
			snap.Sections = groupHostsForSidebar(filtered, query, sidebarLocale(st.ctx))
			for _, sec := range snap.Sections {
				snap.ByKey[sec.Key] = sec
			}
			snap.Visible = visibleHostIDs(snap.Sections, st.collapsedGroups)
		}
		return snap
	})
}

func (st *sidebarState) makeStickyBgApplier(
	r ui.Reader[theme.Palette],
	scrollTopYSig *ui.Signal[float32],
	reducedFn func() bool,
) func(ui.Element) {
	isVibrant := func() bool {
		if st.keyPrefix != "" {
			return st.vibrantOuter
		}
		if st.ctx != nil {
			return st.ctx.Vibrancy().Get()
		}
		return false
	}
	return func(el ui.Element) {
		alpha := theme.AnimateToOrJump(func() float32 {
			topY := scrollTopYSig.Get()
			if !isVibrant() || st.scroll == nil || st.scroll.Y() <= 1 {
				return 0
			}
			if rect := el.Bounds(); rect.H > 0 && rect.Y <= topY+14 {
				return 1
			}
			return 0
		}, sidebarHoverFadeAnim(), reducedFn)
		el.Style(s.Dynamic(func() s.Attr {
			cur := r.Get()
			if !isVibrant() {
				return s.Background(cur.WindowBg)
			}
			av := alpha.Get()
			if av <= 0.005 {
				return s.Attr{}
			}
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.WindowBg.Alpha(theme.Lerp(0.84, 0.86, cur.DarkMix)*av)),
			)
		}))
	}
}

func (st *sidebarState) buildNewHostCapsule() {
	r := theme.Reader()
	kp := st.keyPrefix
	addLbl := func() string { return sidebarMessages(st.ctx).SshHostsAdd() }
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     kp + "ssh-add-host-btn",
		Label:   addLbl,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Height:  32,
		Padding: s.Padding(0, 10),
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				baseBg := cur.Ink.Alpha(theme.Lerp(0.045, 0.06, cur.DarkMix))
				hoverBg := cur.Ink.Alpha(theme.Lerp(0.08, 0.11, cur.DarkMix))
				return s.Of(
					s.Background(baseBg),
					s.TextColor(cur.Ink),
					s.Hover(s.Background(hoverBg)),
					s.Pressed(s.Background(cur.Elevated)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			}),
			theme.LivePressMotionState(),
		},
		OnClick: func() { st.ws.OpenNewHostForm("") },
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				action.AnimatedIconGroup(kp+"ssh-add-host-plus", icons.Plus, 15, s.Color{})
				ui.Text(addLbl).Style(
					s.FontSize(13.5), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
			})
		},
	})
}

func (st *sidebarState) buildSearchBox(snapMemo *ui.Memo[*sidebarHostsSnap]) {
	r := theme.Reader()
	kp := st.keyPrefix
	phFn := func() string { return sidebarMessages(st.ctx).SshHostsSearchPlaceholder() }

	box := ui.Row().Key(kp+"ssh-host-search-box").Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(6),
		s.Align(s.Center), s.BorderWidth(1), s.BorderColor(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Ink.Alpha(theme.Lerp(0.035, 0.08, cur.DarkMix))),
				s.Hover(s.Background(cur.Ink.Alpha(theme.Lerp(0.05, 0.105, cur.DarkMix)))),
				s.FocusWithin(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
					s.BorderColor(cur.Accent.Alpha(theme.Lerp(0.45, 0.55, cur.DarkMix))),
				),
			)
		}),
		theme.HoverOf(r),
	)
	box.Children(func() {
		ui.Icon(icons.Search).Style(
			s.Width(13.5), s.Height(13.5), s.NoShrink(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
		ti := ui.TextInputBase(st.searchSig).
			Placeholder(phFn).
			OnChange(func() { st.refreshRemoteSearch(st.searchSig.Peek()) }).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 {
					return false
				}
				switch k.Key {
				case ui.KeyEscape:
					if st.searchSig.Peek() != "" {
						k.SetText("")
						st.searchSig.Set("")
						st.refreshRemoteSearch("")
						return true
					}
					return false
				case ui.KeyDown:
					return st.navigateVisibleHosts(snapMemo.Peek(), 1)
				case ui.KeyUp:
					return st.navigateVisibleHosts(snapMemo.Peek(), -1)
				case ui.KeyEnter:
					return st.connectSelectedHost(snapMemo.Peek())
				default:
					return false
				}
			})
		in := ti.Key(kp+"ssh-host-search-in").
			Label(phFn).
			Style(
				s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
				s.PlaceholderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
		in.Ref(&st.searchEl)

		ui.Show(func() bool { return st.searchSig.Get() != "" }, func() {
			clrLbl := func() string { return sidebarMessages(st.ctx).CommonClearSearch() }
			action.IconButton(action.IconSpec{
				Key:      kp + "ssh-host-search-clr",
				Icon:     icons.Close,
				Label:    clrLbl,
				Tooltip:  clrLbl,
				Size:     22,
				IconSize: 13,
				OnClick: func() {
					st.searchSig.Set("")
					st.refreshRemoteSearch("")
					if st.searchEl.Valid() {
						st.searchEl.Focus()
					}
				},
			})
		})
	})
}

func (st *sidebarState) buildOpsBar() {
	kp := st.keyPrefix
	batchLbl := func() string { return sidebarMessages(st.ctx).SshHostsBatch() }
	importLbl := func() string { return sidebarMessages(st.ctx).SshHostsImport() }
	expLbl := func() string { return sidebarMessages(st.ctx).SshHostsExportTemplate() }
	refLbl := func() string { return sidebarMessages(st.ctx).SshSftpRefresh() }
	ui.Row().Key(kp+"ssh-left-actions").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
		st.buildOpsButton(kp+"ssh-batch-open-btn", batchLbl, icons.Terminal, func() { st.ws.RequestBatchModal() })
		st.buildOpsButton(kp+"ssh-import-xlsx-btn", importLbl, icons.FileSpreadsheet, func() { st.ws.RequestImportModal() })
		action.IconButton(action.IconSpec{
			Key:              kp + "ssh-export-tpl-btn",
			Icon:             icons.Download,
			Label:            expLbl,
			Tooltip:          expLbl,
			TooltipPlacement: theme.TooltipBottom,
			Size:             28,
			IconSize:         14,
			ShrinkZero:       true,
			OnClick:          func() { st.ws.RequestExportTemplate() },
		})
		action.IconButton(action.IconSpec{
			Key:              kp + "ssh-refresh-hosts-btn",
			Icon:             icons.RefreshCw,
			Label:            refLbl,
			Tooltip:          refLbl,
			TooltipPlacement: theme.TooltipBottom,
			Size:             28,
			IconSize:         14,
			ShrinkZero:       true,
			OnClick:          func() { st.triggerManualRefresh() },
		})
	})
}

func (st *sidebarState) buildOpsButton(key string, labelFn func() string, icon *ui.SVG, onClick func()) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            labelFn,
		Tooltip:          labelFn,
		TooltipPlacement: theme.TooltipBottom,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           28,
		Padding:          s.Padding(0, 6),
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				return s.Of(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.025, 0.065, cur.DarkMix))),
					s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			}),
			theme.LivePressMotionState(),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				action.AnimatedIconGroup(key+"-ic", icon, 13.5, s.Color{})
				ui.Text(labelFn).Style(s.FontSize(12), s.FontWeight(theme.WeightRegular), s.SingleLine(true), s.MinWidth(0))
			})
		},
	})
}

func sidebarHoverFadeAnim() ui.Animation {
	return ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut}
}

func sidebarHoverRevealSpec() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut},
			Opacity:   true,
		},
		Enter:    s.Opacity(0),
		HasEnter: true,
	}
}

func sidebarLocale(c *ui.Context) string {
	if c != nil {
		return c.Locale()
	}
	return locales.ActiveLocale()
}

func peekSidebarLocale(c *ui.Context) string {
	if c != nil {
		return ui.Untrack(c.Locale)
	}
	return locales.ActiveLocale()
}

func sidebarMessages(c *ui.Context) locales.Messages {
	return locales.In(sidebarLocale(c))
}

func peekSidebarMessages(c *ui.Context) locales.Messages {
	return locales.In(peekSidebarLocale(c))
}
