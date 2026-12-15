// session_title.go 负责单屏、双分屏与独立会话窗的顶栏项目面包屑、对话标题与「更多」会话菜单控件渲染。
package sessionctl

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	chatTitleProjectMaxWidth float32 = 220
	chatTitleProjectHeight   float32 = 26
)

func sessionTitleSwitchDir(sessions []session.Summary, prevID, nextID string) int {
	if prevID == nextID {
		return 0
	}
	if prevID == "" {
		return 1
	}
	if nextID == "" {
		return -1
	}
	prevIdx, nextIdx := -1, -1
	for i := range sessions {
		switch sessions[i].ID {
		case prevID:
			prevIdx = i
		case nextID:
			nextIdx = i
		}
		if prevIdx >= 0 && nextIdx >= 0 {
			break
		}
	}
	if prevIdx >= 0 && nextIdx >= 0 && prevIdx != nextIdx {
		if nextIdx < prevIdx {
			return -1
		}
		return 1
	}
	return 1
}

func formatProjectBreadcrumbTooltip(proj *project.Project) string {
	if proj == nil {
		return ""
	}
	path := strings.TrimSpace(kit.ShortenHomePath(proj.Path))
	if path == "" || path == proj.Name {
		return proj.Name
	}
	return proj.Name + " · " + path
}

// BuildChatTitleControl 画主窗顶行项目面包屑、对话标题与「更多」菜单按钮。
func (c *Controller) BuildChatTitleControl() {
	c.BuildChatTitleControlForPane(c.App.CurrentID, nil)
}

// BuildChatTitleControlForPane 为指定会话与窗格画顶行项目面包屑、对话标题与「更多」会话菜单（单屏、双分屏与独立窗共用）。
func (c *Controller) BuildChatTitleControlForPane(sessionID string, cp *state.ChatPane) {
	a := c.App
	ctx := ui.Current()
	r := theme.Reader()
	readMsgs := func() locales.Messages { return locales.In(ctx.Locale()) }
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	fontSizeFn := func() float32 {
		_ = a.Signals.Watch(kit.DomainSettings)
		return a.Prefs.FontSizeValue()
	}

	keyPrefix := "chat-title"
	if cp != nil && cp.ID != "" {
		keyPrefix = "chat-title-" + cp.ID
	}

	type projectCrumbKey struct {
		hasProj     bool
		id          string
		name        string
		path        string
		canPickProj bool
	}
	isPopout := cp != nil && cp.IsPopout()
	hasSession := sessionID != ""
	ui.DynamicOn(func() projectCrumbKey {
		_ = a.Signals.Watch(kit.DomainSidebar)
		_ = a.Signals.Watch(kit.DomainChat)
		proj := a.ProjectForSession(sessionID)
		if proj == nil {
			return projectCrumbKey{}
		}
		return projectCrumbKey{
			hasProj:     true,
			id:          proj.ID,
			name:        proj.Name,
			path:        proj.Path,
			canPickProj: !hasSession && !isPopout,
		}
	}, func(k projectCrumbKey) {
		if !k.hasProj {
			return
		}
		proj := &project.Project{ID: k.id, Name: k.name, Path: k.path}
		c.buildChatProjectBreadcrumb(r, readMsgs, cp, keyPrefix, proj, k.canPickProj, fontSizeFn)
	})

	if c.lastTitleSID == nil {
		c.lastTitleSID = map[string]string{}
	}
	if c.lastTitleSeen == nil {
		c.lastTitleSeen = map[string]bool{}
	}
	seenTitle := c.lastTitleSeen[keyPrefix]
	prevTitleSID := c.lastTitleSID[keyPrefix]
	c.lastTitleSeen[keyPrefix] = true
	c.lastTitleSID[keyPrefix] = sessionID
	reduced := a.ReduceMotion() || r.Peek().Reduced
	animateTitle := seenTitle && prevTitleSID != sessionID && !reduced

	titleEl := ui.Text(func() string {
		_ = a.Signals.Watch(kit.DomainSidebar)
		_ = a.Signals.Watch(kit.DomainChat)
		m := readMsgs()
		if !hasSession {
			return m.MenuNewChat()
		}
		return c.SessionTitleOrFallback(sessionID, m)
	}).Style(
		s.FontSize(fontSizeFn), s.FontWeight(theme.WeightRegular),
		s.TextColor(inkCol), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
	)
	if animateTitle {
		dir := sessionTitleSwitchDir(a.Sessions, prevTitleSID, sessionID)
		reveal := motion.NewContentRevealEntering(motion.RevealLabel, dir, reduced)
		titleEl.Style(reveal.Attr())
	}

	type stewardTitleKey struct{ owner, locale string }
	ui.DynamicOn(func() stewardTitleKey {
		_ = a.Signals.Watch(kit.DomainSidebar)
		summary, _ := a.FindSession(sessionID)
		return stewardTitleKey{owner: summary.Steward, locale: ctx.Locale()}
	}, func(key stewardTitleKey) {
		if key.owner == "" {
			return
		}
		messages := locales.In(key.locale)
		action.Chip(action.ChipSpec{
			Key: keyPrefix + "-steward", Label: messages.SessionStewardActiveNotice(key.owner), Icon: icons.ShieldCheck,
			Tooltip: messages.StewardStopButton(), OnClick: func() { sidebarsess.StopSessionSteward(a, c.SidebarSess, sessionID) },
		})
	})

	if !hasSession {
		return
	}
	handle := &a.ChatTitleMenuHandle
	btnKey := "chat-title-menu"
	if cp != nil {
		handle = &cp.TitleMenuHandle
		if cp.ID != "" {
			btnKey = "chat-title-menu-" + cp.ID
		}
	}
	win := a.WindowForPane(cp)
	isMenuOpen := func() bool {
		m := a.SessionList.Menu
		if m == nil || m.SessionID != sessionID || !m.BelowAnchor {
			return false
		}
		if m.WindowID != "" {
			return m.WindowID == win.WindowID
		}
		return (!isPopout || win.AnchorPaneID == cp.ID) && (isPopout || !a.IsPopoutPaneID(win.AnchorPaneID))
	}
	menuOpenFn := func() bool {
		_ = a.Signals.Watch(kit.DomainOverlays)
		return isMenuOpen()
	}
	actionsLabelFn := locales.SidebarSessionActions
	action.IconButton(action.IconSpec{
		Key:   btnKey,
		Icon:  icons.MoreHorizontal,
		Label: actionsLabelFn,
		Tooltip: func() string {
			if menuOpenFn() {
				return ""
			}
			return actionsLabelFn()
		},
		Size:        28,
		IconSize:    15,
		Active:      menuOpenFn,
		Expanded:    menuOpenFn,
		HasExpanded: true,
		Ref:         handle,
		OnClick: func() {
			if isMenuOpen() {
				a.CloseSessionMenu()
				win.ClearAnchorPane()
				a.Signals.Notify(kit.DomainOverlays)
				return
			}
			sidebarsess.OpenSessionMenuBelowAnchor(a, sessionID)
			if isPopout {
				win.SetAnchorPane(cp)
			} else {
				win.ClearAnchorPane()
			}
			a.Signals.Notify(kit.DomainOverlays)
		},
	})
}

func (c *Controller) buildChatProjectBreadcrumb(
	r ui.Reader[theme.Palette],
	readMsgs func() locales.Messages,
	cp *state.ChatPane,
	keyPrefix string,
	proj *project.Project,
	canPickProj bool,
	fontSizeFn func() float32,
) {
	a := c.App
	tip := formatProjectBreadcrumbTooltip(proj)
	inkMutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	// 外层紧贴包裹「项目名」与「/」，统一左右视觉留白，并在新建项目对话时支持点击切换/退出项目。
	ui.Row().Key(keyPrefix+"-project-crumb").Style(s.Align(s.Center), s.MinWidth(0), s.Shrink(1)).Children(func() {
		if canPickProj {
			win := a.WindowForPane(cp)
			pickerOpenFn := func() bool {
				_ = a.Signals.Watch(kit.DomainOverlays)
				_ = a.Signals.Watch(kit.DomainSidebar)
				if !a.Workspace.ProjectPickerOpen {
					return false
				}
				if wID := a.Workspace.ProjectPickerWindowID; wID != "" {
					return wID == win.WindowID && (win.AnchorPaneID == "" || cp == nil || win.AnchorPaneID == cp.ID)
				}
				return win.AnchorPaneID == "" || cp == nil || win.AnchorPaneID == cp.ID
			}
			refPtr := &a.Workspace.ProjectPickerHandle
			bindWorkspaceRef := false
			if cp != nil {
				refPtr = &cp.ProjectPickerHandle
				bindWorkspaceRef = cp.IsPrimary() && !a.Composer.Panes.IsSplit()
			}
			btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:   keyPrefix + "-project-btn",
				Label: func() string { return readMsgs().WorkspaceProjectLabel(proj.Name) },
				Tooltip: func() string {
					if pickerOpenFn() {
						return ""
					}
					return tip
				},
				TooltipPlacement: theme.TooltipBottom,
				Tone:             primitive.ToneGhost,
				Radius:           primitive.RadiusBtn,
				Height:           chatTitleProjectHeight,
				MaxWidth:         chatTitleProjectMaxWidth,
				Padding:          s.Padding(0, 5),
				Align:            s.Center,
				Active:           pickerOpenFn,
				Expanded:         pickerOpenFn,
				Ref:              refPtr,
				ExtraStyle:       []s.Attr{s.Shrink(1)},
				OnClick: func() {
					sidebarproj.ToggleProjectPickerFor(a, cp)
				},
				Children: func(st primitive.InteractiveState) {
					ui.Text(proj.Name).Style(
						s.FontSize(fontSizeFn), s.FontWeight(theme.WeightRegular),
						s.TextColor(func() s.Color {
							cur := r.Get()
							if pickerOpenFn() || st.Hovered() {
								return cur.Ink
							}
							return cur.InkMuted
						}), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
				},
			})
			if bindWorkspaceRef {
				btn.Ref(&a.Workspace.ProjectPickerHandle)
			}
		} else {
			tag := ui.Row().Key(keyPrefix+"-project-tag").Style(
				s.Height(chatTitleProjectHeight), s.Padding(0, 5), s.Align(s.Center),
				s.MinWidth(0), s.Shrink(1), s.MaxWidth(chatTitleProjectMaxWidth),
			)
			theme.AttachTooltip(tag, tip, theme.TooltipBottom)
			tag.Children(func() {
				ui.Text(proj.Name).Style(
					s.FontSize(fontSizeFn), s.FontWeight(theme.WeightRegular),
					s.TextColor(inkMutedCol), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
			})
		}
		// 项目名项自带右 5px 内距，斜杠左留 1px（合 6px）以与右侧父 Row Gap(6) 保持左右完全对称。
		ui.Text("/").Style(
			s.FontSize(fontSizeFn), s.FontWeight(theme.WeightRegular),
			s.TextColor(inkFaintCol), s.SingleLine(true), s.NoShrink(true), s.Margin(0, 0, 0, 1),
		)
	})
}
