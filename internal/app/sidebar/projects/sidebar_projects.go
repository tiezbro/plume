// sidebar_projects.go 渲染侧栏项目分组块、1.0 OnPointer 拖拽重排交互、跟随胶囊与项目级快捷新建/菜单按钮。
package projects

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// bindProjectRowDrag 在 MyGo 1.0 OnPointer 事件流上绑定项目行拖拽排序与右键菜单：
// 依托挂载期登记的 ProjEls 活体元素实时计算落点，移动期仅更新 DragY 信号（零每像素 DomainOverlays 广播）。
func (a *view) bindProjectRowDrag(
	btn ui.Element,
	projIdx int,
	proj project.Project,
	canDrag bool,
	onRightClick func(ui.Point),
) (consumeSuppressed func() bool) {
	suppressClick := false
	clearDrag := func(notify bool) {
		if a.app.SessionList.ProjDrag.Active && a.app.SessionList.ProjDrag.ProjID == proj.ID {
			dragY := a.app.SessionList.ProjDrag.DragY
			a.app.SessionList.ProjDrag = state.SidebarProjectDragState{DragY: dragY}
			if notify {
				a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
			}
		}
	}
	btn.OnPointer(func(ev ui.PointerEvent) {
		pd := &a.app.SessionList.ProjDrag
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 1 {
				if onRightClick != nil {
					onRightClick(ev.Window)
				}
				return
			}
			if ev.Button != 0 {
				return
			}
			sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardProject, proj.ID, true, ev.Window)
			if !canDrag {
				return
			}
			suppressClick = false
			dragY := sidebarsess.EnsureDragY(&pd.DragY, ev.Window.Y)
			*pd = state.SidebarProjectDragState{
				Active: true, ProjID: proj.ID, Title: proj.Name, From: projIdx, To: projIdx,
				StartX: ev.Window.X, StartY: ev.Window.Y, PointerX: ev.Window.X, PointerY: ev.Window.Y, DragY: dragY,
			}
		case ui.PointerMove:
			if !canDrag || !pd.Active || pd.ProjID != proj.ID {
				return
			}
			pd.DeltaX, pd.DeltaY = ev.Window.X-pd.StartX, ev.Window.Y-pd.StartY
			pd.PointerX, pd.PointerY = ev.Window.X, ev.Window.Y
			dragY := sidebarsess.EnsureDragY(&pd.DragY, ev.Window.Y)
			if !pd.Started && float32(math.Abs(float64(pd.DeltaY))) >= state.SidebarDragThreshold {
				pd.Started = true
				dragY.Set(ev.Window.Y)
				a.app.DismissSidebarHoverCard()
				a.app.Signals.Notify(kit.DomainOverlays)
			}
			if pd.Started {
				dragY.Set(ev.Window.Y)
				projIDs := make([]string, len(a.app.Projects))
				for i, pr := range a.app.Projects {
					projIDs[i] = pr.ID
				}
				if nextTo := sidebarsess.ComputeDropTargetFromEls(projIDs, a.app.SessionList.ProjEls, a.app.SessionList.ProjRects, "", pd.From, pd.PointerY); nextTo != pd.To {
					pd.To = nextTo
					a.app.Signals.Notify(kit.DomainOverlays)
				}
			}
		case ui.PointerRelease:
			if !canDrag || !pd.Active || pd.ProjID != proj.ID {
				return
			}
			snap, dragY := *pd, pd.DragY
			*pd = state.SidebarProjectDragState{DragY: dragY}
			if snap.Started {
				suppressClick = true
				if snap.From != snap.To {
					a.moveProject(snap.From, snap.To)
				}
				a.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
			}
		case ui.PointerCancel:
			suppressClick = false
			clearDrag(pd.Started)
		}
	})
	ui.OnCleanup(func() {
		suppressClick = false
		clearDrag(false)
	})
	return func() bool {
		if !suppressClick {
			return false
		}
		suppressClick = false
		return true
	}
}

// buildSidebarProjectGroup 画侧栏里单个项目的折叠分组头与下属会话列表，支持项目拖拽排序与项目内会话拖拽排序。
func (a *view) buildSidebarProjectGroup(
	keyPrefix string, projIdx int, proj project.Project, sessions []session.Summary,
	nodes []state.SessionTreeNode, rootIDs []string, now time.Time, sticky ProjectStickyHooks,
) {
	r := theme.Reader()
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	secKey := state.ProjectKeyPrefix + proj.ID
	open := func() bool {
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return !sidebarsess.IsSectionCollapsed(a.app, secKey)
	}
	rowKey := keyPrefix + "proj-" + proj.ID
	canDragProj := len(a.app.Projects) > 1
	reduced := a.app.ReduceMotion() || r.Peek().Reduced

	if canDragProj {
		ui.Show(func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return a.app.SessionList.ProjDrag.Started && a.app.SessionList.ProjDrag.To == projIdx && a.app.SessionList.ProjDrag.From > projIdx
		}, func() {
			ui.Box().Key(rowKey+"-drop-before").Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(accent))
		})
	}

	wrapAttrs := []s.Attr{s.Width(s.Fill), s.Margin(0, 0, 8, 0)}
	if canDragProj {
		wrapAttrs = append(wrapAttrs, s.Opacity(func() float32 {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			if a.app.SessionList.ProjDrag.Started && a.app.SessionList.ProjDrag.ProjID == proj.ID {
				return 0.4
			}
			return 1
		}))
	}
	wrap := ui.Column().Key(rowKey + "-wrap").Style(wrapAttrs...)
	if canDragProj {
		if a.app.SessionList.ProjEls == nil {
			a.app.SessionList.ProjEls = map[string]ui.Element{}
		}
		a.app.SessionList.ProjEls[proj.ID] = wrap
		pid := proj.ID
		ui.OnCleanup(func() {
			if a.app.SessionList.ProjEls != nil && a.app.SessionList.ProjEls[pid] == wrap {
				delete(a.app.SessionList.ProjEls, pid)
			}
		})
	}

	wrap.Children(func() {
		headWrap := ui.Box().Key(rowKey+"-head").Style(
			s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		)
		if sticky.Register != nil {
			sticky.Register(proj.ID, headWrap, wrap, 32, func() bool {
				return !sidebarsess.IsSectionCollapsed(a.app, secKey)
			}, projIdx < len(a.app.Projects)-1)
		}
		showInline := func() bool {
			return sticky.IsCaptured == nil || !sticky.IsCaptured(proj.ID)
		}
		headWrap.Children(func() {
			ui.Show(showInline, func() {
				a.buildProjectHeaderShell(rowKey, secKey, projIdx, proj, sessions, open, canDragProj, nil)
			})
		})

		// 没有会话时不挂子节点：不显示空状态文案，也避免上内边距让空项目展开时多出高度（对齐旧 Plume ProjectList.tsx）。
		if len(sessions) > 0 {
			anim.PlumeCollapse(rowKey+"-children", open, reduced, func() {
				shown := a.projectShownCount(proj.ID)
				visibleCount := min(len(nodes), shown)
				visibleNodes, visibleRootIDs := nodes[:visibleCount], rootIDs[:min(len(rootIDs), visibleCount)]
				hidden, canCollapse, pid := len(nodes)-visibleCount, visibleCount > sidebarSessionPage, proj.ID
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 0, 0), s.Gap(2)).Children(func() {
					if a.host.BuildSessionTreeNodes != nil {
						a.host.BuildSessionTreeNodes(keyPrefix+"psess-", proj.ID, visibleNodes, visibleRootIDs, true, now)
					}
					a.buildProjectShowMore(rowKey+"-showmore", hidden, canCollapse, reduced, func() { a.expandProjectSessions(pid) },
						func() { a.collapseProjectSessions(pid) },
					)
				})
			})
		}
	})

	if canDragProj {
		ui.Show(func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return a.app.SessionList.ProjDrag.Started && a.app.SessionList.ProjDrag.To == projIdx && a.app.SessionList.ProjDrag.From < projIdx
		}, func() {
			ui.Box().Key(rowKey+"-drop-after").Style(s.Width(s.Fill), s.Height(2), s.Radius(1), s.Background(accent))
		})
	}
}

func (a *view) buildProjectHeaderShell(
	rowKey, secKey string, projIdx int, proj project.Project, sessions []session.Summary,
	open func() bool, canDragProj bool, onAfterToggle func(),
) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	reduced := a.app.ReduceMotion() || r.Peek().Reduced
	hoveredSig, kbModeSig := ui.NewSignal(false), ui.NewSignal(false)
	menuOpenRaw := func() bool {
		return a.app.Workspace.ProjectMenu != nil && a.app.Workspace.ProjectMenu.ProjectID == proj.ID
	}
	menuOpen := func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return menuOpenRaw()
	}

	const controlsReserve float32 = 22*2 + 2 + 6 + 8

	openMenuAtPoint := func(pt ui.Point) {
		a.app.DismissSidebarHoverCard()
		a.openProjectMenuAtPoint(proj.ID, pt)
	}
	openMenuFromEl := func(src ui.Element) {
		b := src.Bounds()
		openMenuAtPoint(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H})
	}

	var shell ui.Element
	revealMemo := ui.NewMemo(func() bool {
		if hoveredSig.Get() || menuOpen() {
			return true
		}
		return kbModeSig.Get() && shell != (ui.Element{}) && shell.FocusWithin()
	})

	shell = ui.Box().Key(rowKey).Style(
		s.Width(s.Fill), s.Height(32), s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if revealMemo.Get() {
				bg = cur.CardHover
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), theme.HoverAttr(cur.Animating))
		}),
	)
	shell.OnHover(func(in bool) {
		hoveredSig.Set(in)
		if in {
			if !menuOpenRaw() && !sidebarsess.IsSidebarDragging(a.app) {
				sidebarsess.TrackSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardProject, proj.ID, shell.Bounds())
			}
			return
		}
		sidebarsess.LeaveSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardProject, proj.ID)
	})
	shell.OnPointerMove(func(x, y float32) {
		if !menuOpenRaw() && !sidebarsess.IsSidebarDragging(a.app) {
			b := shell.Bounds()
			sidebarsess.MoveSidebarHoverCard(
				a.app, a.host.Sessions,
				state.HoverCardProject, proj.ID, b, ui.Point{X: b.X + x, Y: b.Y + y},
			)
		}
	})
	shell.OnFocusLeave(func() { kbModeSig.Set(false) })

	shell.Children(func() {
		var consumeDrag func() bool
		pid := proj.ID
		btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        rowKey + "-btn",
			Label:      func() string { return locales.SidebarProjectLabel(proj.Name) },
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			FillWidth:  true,
			Align:      s.Center,
			Padding:    s.Padding(0, 8, 0, 10),
			ExtraStyle: []s.Attr{s.Height(s.Fill)},
			OnClick: func() {
				if consumeDrag != nil && consumeDrag() {
					return
				}
				sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardProject, proj.ID, false, ui.Point{})
				sidebarsess.ToggleSectionCollapsed(a.app, secKey)
				if onAfterToggle != nil {
					onAfterToggle()
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.DynamicOn(open, func(isOpen bool) {
						folderIcon := icons.Folder
						if isOpen {
							folderIcon = icons.FolderOpen
						}
						ui.Icon(folderIcon).Style(s.Width(16), s.Height(16), s.TextColor(inkMuted), s.NoShrink(true))
					})
					anim.PlumeScrollTextWithClear(
						rowKey+"-name", proj.Name, 14, theme.WeightRegular, inkMuted,
						func() bool { return hoveredSig.Get() && !menuOpen() },
						revealMemo, controlsReserve-8, reduced,
					)
					ui.Show(func() bool { return !open() && !revealMemo.Get() }, func() {
						sidebarsess.BuildGroupActivity(a.app, a.host.Sessions, sessions, len(sessions), s.Color{})
					})
				})
			},
		})
		btn.OnPress(func(down bool) {
			if down {
				kbModeSig.Set(false)
				sidebarsess.PressSidebarHoverCard(a.app, a.host.Sessions, state.HoverCardProject, proj.ID, false, ui.Point{})
			}
		})
		btn.OnFocus(func(focused bool) {
			if focused && btn.FocusVisible() {
				kbModeSig.Set(true)
			}
		})
		consumeDrag = a.bindProjectRowDrag(btn, projIdx, proj, canDragProj, openMenuAtPoint)

		ui.Show(revealMemo, func() {
			theme.ApplyMotion(
				ui.Row().Key(rowKey+"-actions").Style(
					s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(4), s.Gap(2), s.Align(s.Center),
				),
				anim.HoverRevealTransition(),
			).Children(func() {
				projName := proj.Name
				newBtn := kit.SidebarSmallIconButton(
					rowKey+"-new",
					func() string { return locales.SidebarProjectNewSessionLabel(projName) },
					locales.SidebarProjectNewSession,
					icons.SquarePen,
					false,
					func() {
						a.newChatInProject(pid)
					},
					openMenuFromEl,
				)
				var moreBtn ui.Element
				moreBtn = kit.SidebarSmallMenuButton(
					rowKey+"-more",
					func() string { return locales.SidebarProjectActionsLabel(projName) },
					locales.SidebarProjectActions,
					icons.MoreHorizontal,
					menuOpenRaw,
					func() {
						if a.app.Workspace.ProjectMenu != nil && a.app.Workspace.ProjectMenu.ProjectID == pid && !a.app.Workspace.ProjectMenu.FromPoint {
							a.app.Workspace.ProjectMenu = nil
							a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
							return
						}
						a.app.Workspace.ProjectMenuAnchorHandle = moreBtn
						a.openProjectMenuAtAnchor(pid)
					},
					openMenuFromEl,
				)
				for _, b := range []ui.Element{newBtn, moreBtn} {
					el := b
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
				if menuOpenRaw() && !a.app.Workspace.ProjectMenu.FromPoint {
					a.app.Workspace.ProjectMenuAnchorHandle = moreBtn
				}
			})
		})
	})
}
