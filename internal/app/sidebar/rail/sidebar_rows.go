// sidebar_rows.go 渲染侧栏会话树节点、活动状态点、1.0 拖拽排序绑定（SessEls 活体元素）与单条会话行。
package rail

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func sessionDropLine(key string, r ui.Reader[theme.Palette]) {
	ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })))
}

// buildSessionTreeNodes 按已缓存的父子嵌套树渲染一组会话，项目分组内支持顶层会话拖拽排序。
func (a *view) buildSessionTreeNodes(keyPrefix, projectID string, nodes []state.SessionTreeNode, rootIDs []string, draggable bool, now time.Time) {
	r := theme.Reader()
	canDrag := draggable && projectID != "" && len(nodes) > 1
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		for idx, node := range nodes {
			n, i := node, idx
			if canDrag {
				ui.Show(func() bool {
					_ = a.app.Signals.Watch(kit.DomainSidebar)
					d := a.app.SessionList.SessDrag
					return d.Started && d.ProjectID == projectID && d.To == i && d.From > i
				}, func() { sessionDropLine(keyPrefix+"drop-before-"+n.Summary.ID, r) })
			}
			nodeWrap := ui.Column().Key(keyPrefix + "node-" + n.Summary.ID).Style(s.Width(s.Fill))
			nodeWrap.Children(func() {
				a.sessionRow(keyPrefix, n.Summary, now, sessionRowOpts{children: n.Children, projectID: projectID, dragIndex: i, canDrag: canDrag, rootIDs: rootIDs, dragHost: nodeWrap})
				if len(n.Children) > 0 {
					anim.PlumeCollapseDynamic(keyPrefix+"children-"+n.Summary.ID, func() bool {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						return !sidebarsess.IsParentSessionCollapsed(a.app, n.Summary.ID)
					}, reducedFn, func() {
						ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 0, 0), s.Gap(2)).Children(func() {
							for _, child := range n.Children {
								a.sessionRow(keyPrefix+"child-", child, now, sessionRowOpts{nested: true})
							}
						})
					})
				}
			})

			if canDrag {
				ui.Show(func() bool {
					_ = a.app.Signals.Watch(kit.DomainSidebar)
					d := a.app.SessionList.SessDrag
					return d.Started && d.ProjectID == projectID && d.To == i && d.From < i
				}, func() { sessionDropLine(keyPrefix+"drop-after-"+n.Summary.ID, r) })
			}
		}
	})
}

type sessionRowOpts struct {
	nested    bool
	children  []session.Summary
	projectID string
	dragIndex int
	canDrag   bool
	rootIDs   []string
	dragHost  ui.Element
}

func bindSessionRowKbFocus(el ui.Element, kbModeSig *ui.Signal[bool]) {
	el.OnFocus(func(focused bool) {
		if focused && el.FocusVisible() {
			kbModeSig.Set(true)
		}
	})
	el.OnPress(func(down bool) {
		if down {
			kbModeSig.Set(false)
		}
	})
}

type sessionRowViewCtx struct {
	c          *ui.Context
	r          ui.Reader[theme.Palette]
	rowKey     string
	sessionID  string
	title      string
	summary    session.Summary
	now        time.Time
	opts       sessionRowOpts
	hasKids    bool
	reducedFn  func() bool
	hoveredSig *ui.Signal[bool]
	pressedSig *ui.Signal[bool]
	kbModeSig  *ui.Signal[bool]
	menuOpenFn func() bool
	menuRawFn  func() bool
	collapsed  func() bool
	selected   func() bool
	shell      *ui.Element
	revealMemo *ui.Memo[bool]
	showFold   *ui.Memo[bool]
	refreshTk  *ui.Signal[uint64]
	decMemo    *ui.Memo[pluginsurface.SessionRowDecoration]
	openMenuAt func(pt ui.Point)
	openMenuEl func(src ui.Element)
}

func bindSessionRowRefreshTimer(c *ui.Context, refreshTick *ui.Signal[uint64], decMemo *ui.Memo[pluginsurface.SessionRowDecoration]) {
	var cancelRefresh func()
	stopRefresh := func() {
		if cancelRefresh != nil {
			cancelRefresh()
			cancelRefresh = nil
		}
	}
	var armRefresh func(d time.Duration)
	armRefresh = func(d time.Duration) {
		stopRefresh()
		if d <= 0 {
			return
		}
		cancelRefresh = c.After(d, func() {
			cancelRefresh = nil
			refreshTick.Set(refreshTick.Peek() + 1)
			if cur := decMemo.Peek(); cur.Active && cur.RefreshAfterMs > 0 {
				armRefresh(time.Duration(cur.RefreshAfterMs) * time.Millisecond)
			}
		})
	}
	ui.OnCleanup(stopRefresh)
	refreshDurMemo := ui.NewMemo(func() time.Duration {
		d := decMemo.Get()
		if !d.Active || d.RefreshAfterMs <= 0 {
			return 0
		}
		return time.Duration(d.RefreshAfterMs) * time.Millisecond
	})
	armRefresh(ui.Untrack(refreshDurMemo.Get))
	ui.Watch(refreshDurMemo.Get, func(next, _ time.Duration) { armRefresh(next) })
}

func (a *view) latestSessionSummary(fallback session.Summary) session.Summary {
	if cur, ok := a.app.FindSession(fallback.ID); ok {
		return cur
	}
	return fallback
}

func (a *view) sessionAgeNow(c *ui.Context, fixedNow time.Time, track bool) time.Time {
	tickSig := a.app.SessionList.TimeTickSig
	var tick uint64
	if tickSig != nil {
		if track {
			tick = tickSig.Get()
		} else {
			tick = tickSig.Peek()
		}
	}
	if !fixedNow.IsZero() && (tickSig == nil || tick == 0) {
		return fixedNow
	}
	return kit.WallNow(c)
}

func (a *view) buildSessionRowMainButton(ctx *sessionRowViewCtx) {
	const controlsReserve float32 = 22*3 + 2*2 + 6 + 8
	palRed := theme.ReducedOf(ctx.r)
	consumeDrag := func() bool { return false }
	mainBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        ctx.rowKey + "-btn",
		Label:      func() string { return ctx.title },
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusBtn,
		FillWidth:  true,
		Align:      s.Center,
		Padding:    s.Padding(0, 8, 0, 10),
		ExtraStyle: []s.Attr{s.Height(s.Fill)},
		OnClick: func() {
			if consumeDrag() {
				return
			}
			a.app.SessionList.Shortcuts.ExitAllEditModes()
			sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardSession, ctx.sessionID, false, ui.Point{})
			mods := ctx.c.Modifiers()
			if a.host.InterceptSidebarClick == nil || !a.host.InterceptSidebarClick(ctx.sessionID, mods) {
				if a.host.OpenSession != nil {
					a.host.OpenSession(ctx.sessionID)
				}
			}
			a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				if ctx.opts.nested {
					sidebarsess.DrawThreadBranchConnector(ctx.r.Peek().InkFaint)
				}
				a.buildSessionRowLeadingStatus(ctx)
				anim.PlumeScrollTextWithClear(
					ctx.rowKey+"-title", ctx.title, 14, theme.WeightRegular,
					func() s.Color { return sidebarRowTitleColor(ctx.decMemo.Get(), ctx.r.Get()) },
					func() bool { return ctx.hoveredSig.Get() && !ctx.menuOpenFn() },
					ctx.revealMemo, controlsReserve-6, false,
				)
				ui.Show(func() bool { return !ctx.revealMemo.Get() }, func() {
					ui.DynamicOn(func() sidebarTrailKey {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						_ = a.app.Signals.Watch(kit.DomainComposer)
						_ = a.app.Signals.Watch(kit.DomainPlugins)
						dec := ctx.decMemo.Get()
						var widgetTick uint64
						if dec.Active && dec.RefreshAfterMs > 0 {
							widgetTick = ctx.refreshTk.Get()
						}
						curSummary := a.latestSessionSummary(ctx.summary)
						curNow := a.sessionAgeNow(ctx.c, ctx.now, true)
						return a.computeSidebarTrailKey(
							curSummary, ctx.opts, ctx.selected(), ctx.collapsed(),
							dec, a.app.ReduceMotion() || palRed(),
							widgetTick, curNow, ctx.c.Locale(),
						)
					}, func(tk sidebarTrailKey) {
						curSummary := a.latestSessionSummary(ctx.summary)
						curNow := a.sessionAgeNow(ctx.c, ctx.now, false)
						a.buildSidebarRowTrailing(
							ctx.rowKey, curSummary, ctx.opts, tk.sel, tk.col, ctx.decMemo.Peek(),
							tk.reduced, curNow, ctx.r, locales.In(tk.locale),
						)
					})
				})
			})
		},
	})
	mainBtn.OnPress(func(down bool) {
		ctx.pressedSig.Set(down)
		if down {
			ctx.kbModeSig.Set(false)
			if ps := a.app.ActivePaneScope(); ps != nil {
				ps.ComposerFocusedLast = false
			}
			sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardSession, ctx.sessionID, false, ui.Point{})
		}
	})
	mainBtn.OnFocus(func(focused bool) {
		if focused && mainBtn.FocusVisible() {
			ctx.kbModeSig.Set(true)
		}
	})
	openMenuByKey := func() {
		b := ctx.shell.Bounds()
		sidebarsess.OpenSessionMenuAtPointForRow(a.app, ctx.sessionID, ctx.rowKey, ui.Point{X: b.X + 12, Y: b.Y + b.H})
	}
	mainBtn.OnShortcut(0, ui.KeyContextMenu, openMenuByKey)
	mainBtn.OnShortcut(ui.Shift, ui.KeyF10, openMenuByKey)

	if ctx.opts.canDrag {
		dragEl := ctx.opts.dragHost
		if dragEl == (ui.Element{}) {
			dragEl = *ctx.shell
		}
		consumeDrag = sidebarsess.BindSessionRowDrag(a.app, mainBtn, sidebarsess.SessionRowDragSpec{
			ProjectID: ctx.opts.projectID, SessionID: ctx.sessionID, Title: ctx.title, Index: ctx.opts.dragIndex, RootIDs: ctx.opts.rootIDs,
			Shell: func() ui.Element { return dragEl },
			OnReorder: func(pid string, rids []string, from, to int) {
				sidebarproj.ReorderProjectSession(a.app, a.host.Projects, pid, rids, from, to)
			},
		})
	}
	mainBtn.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress {
			return
		}
		if ev.Button == 1 {
			ctx.openMenuAt(ev.Window)
			return
		}
		if ev.Button == 0 {
			sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardSession, ctx.sessionID, true, ev.Window)
		}
	})
}

func (a *view) buildSessionRowLeadingStatus(ctx *sessionRowViewCtx) {
	ui.Show(func() bool {
		d := ctx.decMemo.Get()
		return !d.Active || !d.HideLeadingStatus || ctx.hasKids
	}, func() {
		statusWrap := ui.Box().Key(ctx.rowKey+"-status-wrap").Style(
			s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		)
		if ctx.hasKids {
			alpha := anim.AnimateToOrJump(func() float32 {
				if ctx.showFold.Get() {
					return 0
				}
				return 1
			}, anim.HoverFadeAnimation(), ctx.reducedFn)
			statusWrap.Style(ui.LiveOpacity(alpha))
		}
		statusWrap.Children(func() {
			ui.DynamicOn(func() statusMarkKey {
				_ = a.app.Signals.Watch(kit.DomainSidebar)
				_ = a.app.Signals.Watch(kit.DomainSettings)
				return a.computeStatusMarkKey(a.latestSessionSummary(ctx.summary), ctx.c.Locale())
			}, func(_ statusMarkKey) {
				a.sessionStatusMark(a.latestSessionSummary(ctx.summary), ctx.r)
			})
		})
	})
}

func (a *view) buildSessionRowHoverActions(ctx *sessionRowViewCtx) {
	theme.ApplyMotion(
		ui.Row().Key(ctx.rowKey+"-actions").Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(4), s.Gap(2), s.Align(s.Center),
		),
		anim.HoverRevealTransition(),
	).Children(func() {
		pinIcon := icons.Pin
		pinTip := locales.SidebarPinSession
		pinLabel := func() string { return locales.SidebarPinSessionLabel(ctx.title) }
		if ctx.summary.Pinned {
			pinIcon = icons.PinOff
			pinTip = locales.SessionMenuUnpin
			pinLabel = func() string { return locales.SidebarUnpinSessionLabel(ctx.title) }
		}
		pinBtn := kit.SidebarSmallIconButton(ctx.rowKey+"-pin", pinLabel, pinTip, pinIcon, false, func() {
			sidebarsess.SetSessionPinned(a.app, a.host.Sessions, ctx.sessionID, !ctx.summary.Pinned)
		}, ctx.openMenuEl)
		archiveBtn := kit.SidebarSmallIconButton(
			ctx.rowKey+"-archive",
			func() string { return locales.SidebarArchiveSessionLabel(ctx.title) },
			locales.SidebarArchiveSession,
			icons.Archive,
			false,
			func() {
				sidebarsess.SetSessionArchived(a.app, a.host.Sessions, ctx.sessionID, true)
			},
			ctx.openMenuEl,
		)
		var moreBtn ui.Element
		moreBtn = kit.SidebarSmallMenuButton(
			ctx.rowKey+"-more",
			func() string { return locales.SidebarSessionActionsLabel(ctx.title) },
			locales.SidebarSessionActions,
			icons.MoreHorizontal,
			ctx.menuRawFn,
			func() {
				mn := a.app.SessionList.Menu
				if mn != nil && mn.SessionID == ctx.sessionID && mn.AnchorKey == ctx.rowKey && !mn.BelowAnchor && !mn.FromPoint {
					a.app.CloseSessionMenu()
					a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
					return
				}
				a.app.SessionMenuAnchorHandle = moreBtn
				sidebarsess.OpenSessionMenuAtAnchor(a.app, ctx.sessionID, ctx.rowKey)
			},
			ctx.openMenuEl,
		)
		bindSessionRowKbFocus(pinBtn, ctx.kbModeSig)
		bindSessionRowKbFocus(archiveBtn, ctx.kbModeSig)
		bindSessionRowKbFocus(moreBtn, ctx.kbModeSig)
		ui.Effect(func() {
			if ctx.menuOpenFn() && a.app.SessionList.Menu != nil && !a.app.SessionList.Menu.FromPoint && a.app.SessionMenuAnchorHandle != moreBtn {
				a.app.SessionMenuAnchorHandle = moreBtn
				ctx.c.Post(func() { a.app.Signals.Notify(kit.DomainOverlays) })
			}
		})
		ui.OnCleanup(func() {
			if a.app.SessionMenuAnchorHandle == moreBtn {
				a.app.SessionMenuAnchorHandle = ui.Element{}
			}
		})
	})
}

// sessionRow 对齐旧 Plume SessionRow.tsx + HoverRow.tsx：
// 外层行承载悬停与底色；标题 14px 常规字重满色，悬停时右侧浮出置顶、归档、更多三颗图标按钮，支持右键菜单与项目内拖拽排序。
func (a *view) sessionRow(keyPrefix string, summary session.Summary, now time.Time, opts sessionRowOpts) {
	c := ui.Current()
	r := theme.Reader()
	title := summary.Title
	if title == "" {
		title = ui.Untrack(locales.TrayNewSessionFallback)
	}
	rowKey, sessionID := keyPrefix+summary.ID, summary.ID
	hasChildren := len(opts.children) > 0
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }

	hoveredSig := ui.NewSignal(false)
	pressedSig := ui.NewSignal(false)
	kbModeSig := ui.NewSignal(false)
	refreshTick := ui.NewSignal[uint64](0)

	menuOpenRaw := func() bool {
		mn := a.app.SessionList.Menu
		return mn != nil && mn.SessionID == sessionID && !mn.BelowAnchor && (mn.AnchorKey == "" || mn.AnchorKey == rowKey)
	}
	menuOpen := func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return menuOpenRaw()
	}
	collapsed := func() bool {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return hasChildren && sidebarsess.IsParentSessionCollapsed(a.app, sessionID)
	}
	selected := func() bool {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.isSessionHighlighted(sessionID)
	}
	openContextMenuAt := func(pt ui.Point) {
		a.app.DismissSidebarHoverCard()
		sidebarsess.OpenSessionMenuAtPointForRow(a.app, sessionID, rowKey, pt)
	}
	openContextMenuFromEl := func(src ui.Element) {
		b := src.Bounds()
		openContextMenuAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H})
	}

	var shell ui.Element
	kbFocused := ui.NewMemo(func() bool { return kbModeSig.Get() && shell != (ui.Element{}) && shell.FocusWithin() })
	revealMemo := ui.NewMemo(func() bool { return hoveredSig.Get() || kbFocused.Get() || menuOpen() })
	showFoldMemo := ui.NewMemo(func() bool { return hasChildren && (hoveredSig.Get() || kbFocused.Get()) })

	decMemo := ui.NewMemo(func() pluginsurface.SessionRowDecoration {
		_ = refreshTick.Get()
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		if a.app.PluginSurfaces == nil {
			return pluginsurface.SessionRowDecoration{}
		}
		_ = a.app.PluginSurfaces.Rev()
		dec, _ := a.app.PluginSurfaces.SessionRowDecoration(summary.ID)
		return dec
	})
	bindSessionRowRefreshTimer(c, refreshTick, decMemo)

	shellAttrs := []s.Attr{
		s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(sidebarRowShellAttr(decMemo.Get(), selected(), revealMemo.Get(), pressedSig.Get(), cur), theme.HoverAttr(cur.Animating))
		}),
	}
	if opts.canDrag {
		shellAttrs = append(shellAttrs, s.Opacity(func() float32 {
			_ = a.app.Signals.Watch(kit.DomainSidebar)
			if a.app.SessionList.SessDrag.Started && a.app.SessionList.SessDrag.SessionID == sessionID {
				return 0.4
			}
			return 1
		}))
	}
	shell = ui.Box().Key(rowKey).Style(shellAttrs...)
	shell.OnHover(func(in bool) {
		hoveredSig.Set(in)
		if in {
			if !menuOpenRaw() && !sidebarsess.IsSidebarDragging(a.app) {
				sidebarsess.TrackSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardSession, sessionID, shell.Bounds())
			}
			return
		}
		sidebarsess.LeaveSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardSession, sessionID)
	})
	shell.OnPointerMove(func(x, y float32) {
		if !menuOpenRaw() && !sidebarsess.IsSidebarDragging(a.app) {
			b := shell.Bounds()
			sidebarsess.MoveSidebarHoverCard(
				a.app, a.host.Sessions, state.HoverCardSession, sessionID, b, ui.Point{X: b.X + x, Y: b.Y + y},
			)
		}
	})
	shell.OnFocusLeave(func() { kbModeSig.Set(false) })

	ctx := &sessionRowViewCtx{
		c: c, r: r, rowKey: rowKey, sessionID: sessionID, title: title, summary: summary, now: now, opts: opts,
		hasKids: hasChildren, reducedFn: reducedFn, hoveredSig: hoveredSig, pressedSig: pressedSig, kbModeSig: kbModeSig,
		menuOpenFn: menuOpen, menuRawFn: menuOpenRaw, collapsed: collapsed, selected: selected, shell: &shell,
		revealMemo: revealMemo, showFold: showFoldMemo, refreshTk: refreshTick, decMemo: decMemo,
		openMenuAt: openContextMenuAt, openMenuEl: openContextMenuFromEl,
	}
	shell.Children(func() {
		a.buildSessionRowMainButton(ctx)
		ui.Show(showFoldMemo, func() {
			ui.DynamicOn(collapsed, func(isCollapsed bool) {
				foldBtn := sidebarsess.BuildThreadFoldButton(
					a.app, rowKey+"-fold", sessionID, title, isCollapsed,
					a.app.ReduceMotion() || r.Peek().Reduced, openContextMenuFromEl,
				)
				bindSessionRowKbFocus(foldBtn, kbModeSig)
			})
		})
		ui.Show(revealMemo, func() { a.buildSessionRowHoverActions(ctx) })
	})
}
