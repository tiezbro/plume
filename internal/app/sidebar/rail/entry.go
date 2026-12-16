// entry.go 定义 rail 原子业务包的控制器视图壳、最小 Host 契约、顶行导航工具栏与顶部导航切分纯函数。
package rail

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarext "plume/internal/app/sidebar/extensions"
	sidebarproj "plume/internal/app/sidebar/projects"
	railmeters "plume/internal/app/sidebar/rail/meters"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	railMeterOverflowID   = railmeters.OverflowID
	shortcutRowSlotHeight = float32(32)
)

var shortcutRowMotionAnim = ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0}, NonMotion: true}

func clamp01(v float32) float32 { return min(float32(1), max(float32(0), v)) }

// TopToolbarWidth 是 [侧栏开关(28) + 2 + 后退(28) + 2 + 前进(28) + 2 + 搜索(28)] 的固定总宽。
const TopToolbarWidth float32 = 28*4 + 2*3

const (
	topNavItemHeight   = float32(30)
	topNavIconWidth    = float32(34)
	topNavItemGap      = float32(4)
	topNavExpandedMinW = float32(66)
	topNavExpandedMaxW = float32(98)
)

// PluginSlotsHost 定义侧栏与活动栏访问插件页面、自定义侧栏、行角标、点击拦截与环形指标所需的最小槽位回调。
type PluginSlotsHost struct {
	RailPages             func(m locales.Messages) []stateplugins.RailPageSpec
	HasRailPageSidebar    func(pageID string) bool
	BuildRailPageSidebar  func(m locales.Messages, req stateplugins.PageSidebarReq)
	SidebarBadges         func(req stateplugins.SidebarSessionReq, m locales.Messages) []stateplugins.SidebarBadge
	InterceptSidebarClick func(sessionID string, mods ui.Modifiers) bool
	RailMeters            func() []stateplugins.RailMeterItem
}

// Host 定义侧栏外壳、顶部自定义快捷区、底栏工具与顶行导航区所需的最小跨大域回调与子 Host。
type Host struct {
	Projects *sidebarproj.Host
	Sessions *sidebarsess.Host
	Worktree *wt.Coordinator

	PluginSlotsHost

	HasModalBackdropOpen          func() bool
	HasUpdateIndicator            func() bool
	IsSessionHighlightedInSidebar func(sessionID string) bool
	OpenPluginSettings            func(pluginID string)
	OpenSession                   func(sessionID string)
	OpenSkinStudio                func()
	OpenUpdateDialog              func()
	SessionWorktreeMark           func(sessionID string) (branch string, detached bool, conflict bool, ok bool)
	StepHistory                   func(delta int)
	ToggleCmdK                    func()
	ToggleSidebarClean            func()
	UnreadNotificationCount       func() int
	UpdateProgressRatio           func() float32
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

func (h *Host) metersHostFor(a *state.App) *railmeters.Host {
	h = h.orEmpty()
	win := a.MainWindow()
	return &railmeters.Host{
		HasModalBackdropOpen: h.HasModalBackdropOpen,
		IsBlocked: func() bool {
			if a.Host.IsWindowFocused != nil && !a.Host.IsWindowFocused() {
				return true
			}
			return a.Settings.SettingsOpen || a.SkinStudio.DialogOpen || win.CmdK.Open ||
				win.Lightbox.Active != nil || win.NotifyOpen || a.SessionList.Menu != nil ||
				a.Workspace.ProjectMenu != nil || a.SessionList.ProjectSortMenuOpen ||
				win.HasAnyPanePopoverOpen() || (a.Host.IsPanelAddMenuOpen != nil && a.Host.IsPanelAddMenuOpen())
		},
		ClosePopovers:      win.CloseTransientPopovers,
		OpenPluginSettings: h.OpenPluginSettings,
		RailMeters:         h.RailMeters,
	}
}

type view struct {
	rt                      *state.Runtime
	signals                 *kit.UISignals
	prefs                   *state.Preferences
	sessionList             *state.SessionListState
	agentRuntime            *state.AgentRuntimeState
	pluginSurfaces          *pluginsurface.State
	hostBridge              *state.HostBridgeState
	settings                *state.SettingsUIState
	skinStudio              *state.SkinStudioState
	workspace               *state.WorkspaceUIState
	sidebarResizer          *kit.EdgeResizerState
	sidebarOpen             *bool
	sidebarScroll           **ui.ScrollState
	sidebarDrawerScroll     **ui.ScrollState
	sessionMenuAnchorHandle *ui.Element
	mainWin                 *state.WindowScope
	host                    *Host

	currentID               func() string
	projects                func() []project.Project
	activePaneScope         func() *state.PaneScope
	closeSessionMenu        func()
	closeSettings           func()
	dismissSidebarHoverCard func()
	findProject             func(string) (*project.Project, int)
	findSession             func(string) (session.Summary, bool)
	hasProjectDialog        func() bool
	hasSessionDraft         func(string) bool
	leavePluginRailPage     func()
	openPluginRailPage      func(string)
	openSettings            func(state.SettingsSectionID)
	reduceMotion            func() bool
	savePreferences         func()
	selectDraftProject      func(string)
	visibleStageSessionIDs  func() []string

	buildRailMeters                 func()
	selectWorkspaceProject          func(string)
	buildSidebarProjectStickyHeader func(string, project.Project, []session.Summary, func())
	openProjectCreateDialog         func()
	buildSidebarProjectGroup        func(string, int, project.Project, []session.Summary, []state.SessionTreeNode, []string, time.Time, sidebarproj.ProjectStickyHooks)
	reorderProjectSession           func(string, []string, int, int)
	canStepHistory                  func(int) bool
	sidebarGroups                   func() *state.SidebarGroupsCache
	groupActivityOf                 func([]session.Summary) (sidebarsess.GroupActivityMark, int)
	buildGroupActivity              func([]session.Summary, int, s.Color)
	isSectionCollapsed              func(string) bool
	toggleSectionCollapsed          func(string)
	treeStructuralSig               func(*state.SidebarGroupsCache) uint64
	sessionStatusRollup             func(string) sidebarsess.SessionRollupStatus
	sidebarSessionReq               func(session.Summary, bool) stateplugins.SidebarSessionReq
	buildThreadFoldedBadge          func([]session.Summary, bool)
	isParentSessionCollapsed        func(string) bool
	pressSidebarHoverCard           func(state.SidebarHoverCardKind, string, bool, ui.Point)
	openSessionMenuAtPointForRow    func(string, string, ui.Point)
	bindSessionRowDrag              func(ui.Element, sidebarsess.SessionRowDragSpec) func() bool
	setSessionPinned                func(string, bool)
	setSessionArchived              func(string, bool)
	openSessionMenuAtAnchor         func(string, string)
	isSidebarDragging               func() bool
	trackSidebarHoverCard           func(state.SidebarHoverCardKind, string, ui.Rect)
	leaveSidebarHoverCard           func(state.SidebarHoverCardKind, string)
	moveSidebarHoverCard            func(state.SidebarHoverCardKind, string, ui.Rect, ui.Point)
	buildThreadFoldButton           func(string, string, string, bool, bool, func(ui.Element)) ui.Element
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	if a == nil {
		return &view{host: host}
	}
	return &view{
		rt:                      a.RT,
		signals:                 &a.Signals,
		prefs:                   &a.Prefs,
		sessionList:             &a.SessionList,
		agentRuntime:            &a.AgentRuntime,
		pluginSurfaces:          a.PluginSurfaces,
		hostBridge:              &a.Host,
		settings:                &a.Settings,
		skinStudio:              &a.SkinStudio,
		workspace:               &a.Workspace,
		sidebarResizer:          &a.SidebarResizer,
		sidebarOpen:             &a.SidebarOpen,
		sidebarScroll:           &a.SidebarScroll,
		sidebarDrawerScroll:     &a.SidebarDrawerScroll,
		sessionMenuAnchorHandle: &a.SessionMenuAnchorHandle,
		mainWin:                 a.MainWindow(),
		host:                    host,
		currentID:               func() string { return a.CurrentID },
		projects:                func() []project.Project { return a.Projects },
		activePaneScope:         a.ActivePaneScope,
		closeSessionMenu:        a.CloseSessionMenu,
		closeSettings:           a.CloseSettings,
		dismissSidebarHoverCard: a.DismissSidebarHoverCard,
		findProject:             a.FindProject,
		findSession:             a.FindSession,
		hasProjectDialog:        a.HasProjectDialog,
		hasSessionDraft:         a.HasSessionDraft,
		leavePluginRailPage:     a.LeavePluginRailPage,
		openPluginRailPage:      a.OpenPluginRailPage,
		openSettings:            a.OpenSettings,
		reduceMotion:            a.ReduceMotion,
		savePreferences:         a.SavePreferences,
		selectDraftProject:      a.SelectDraftProject,
		visibleStageSessionIDs:  a.VisibleStageSessionIDs,
		buildRailMeters:         func() { railmeters.BuildRailMeters(&a.SessionList.RailMeter, &a.Signals, host.metersHostFor(a)) },
		selectWorkspaceProject:  func(id string) { sidebarproj.SelectWorkspaceProject(a, host.Projects, id) },
		buildSidebarProjectStickyHeader: func(kp string, p project.Project, ss []session.Summary, onToggle func()) {
			sidebarproj.BuildSidebarProjectStickyHeader(a, host.Projects, kp, p, ss, onToggle)
		},
		openProjectCreateDialog: func() { sidebarproj.OpenProjectCreateDialog(a) },
		buildSidebarProjectGroup: func(
			kp string,
			idx int,
			p project.Project,
			ss []session.Summary,
			nodes []state.SessionTreeNode,
			rootIDs []string,
			now time.Time,
			sticky sidebarproj.ProjectStickyHooks,
		) {
			sidebarproj.BuildSidebarProjectGroup(a, host.Projects, kp, idx, p, ss, nodes, rootIDs, now, sticky)
		},
		reorderProjectSession: func(pid string, rids []string, from, to int) {
			sidebarproj.ReorderProjectSession(a, host.Projects, pid, rids, from, to)
		},
		canStepHistory: func(delta int) bool { return sidebarsess.CanStepHistory(a, delta) },
		sidebarGroups:  func() *state.SidebarGroupsCache { return sidebarsess.SidebarGroups(a, host.Sessions) },
		groupActivityOf: func(ss []session.Summary) (sidebarsess.GroupActivityMark, int) {
			return sidebarsess.GroupActivityOf(a, host.Sessions, ss)
		},
		buildGroupActivity: func(ss []session.Summary, cnt int, col s.Color) {
			sidebarsess.BuildGroupActivity(a, host.Sessions, ss, cnt, col)
		},
		isSectionCollapsed:     func(key string) bool { return sidebarsess.IsSectionCollapsed(a, key) },
		toggleSectionCollapsed: func(key string) { sidebarsess.ToggleSectionCollapsed(a, key) },
		treeStructuralSig: func(groups *state.SidebarGroupsCache) uint64 {
			return sidebarsess.SidebarTreeStructuralSig(a, groups)
		},
		sessionStatusRollup: func(id string) sidebarsess.SessionRollupStatus {
			return sidebarsess.SessionStatusRollup(a, host.Sessions, id)
		},
		sidebarSessionReq: func(sum session.Summary, inTitle bool) stateplugins.SidebarSessionReq {
			return sidebarsess.SidebarSessionReq(a, sum, inTitle)
		},
		buildThreadFoldedBadge: func(children []session.Summary, reduced bool) {
			sidebarsess.BuildThreadFoldedBadge(a, host.Sessions, children, reduced)
		},
		isParentSessionCollapsed: func(parentID string) bool { return sidebarsess.IsParentSessionCollapsed(a, parentID) },
		pressSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, hasPt bool, pt ui.Point) {
			sidebarsess.PressSidebarHoverCard(a, host.Sessions, kind, id, hasPt, pt)
		},
		openSessionMenuAtPointForRow: func(sid, anchorKey string, pt ui.Point) {
			sidebarsess.OpenSessionMenuAtPointForRow(a, sid, anchorKey, pt)
		},
		bindSessionRowDrag: func(el ui.Element, spec sidebarsess.SessionRowDragSpec) func() bool {
			return sidebarsess.BindSessionRowDrag(a, el, spec)
		},
		setSessionPinned:        func(id string, pinned bool) { sidebarsess.SetSessionPinned(a, host.Sessions, id, pinned) },
		setSessionArchived:      func(id string, archived bool) { sidebarsess.SetSessionArchived(a, host.Sessions, id, archived) },
		openSessionMenuAtAnchor: func(sid, anchorKey string) { sidebarsess.OpenSessionMenuAtAnchor(a, sid, anchorKey) },
		isSidebarDragging:       func() bool { return sidebarsess.IsSidebarDragging(a) },
		trackSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, rect ui.Rect) {
			sidebarsess.TrackSidebarHoverCard(a, host.Sessions, kind, id, rect)
		},
		leaveSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string) {
			sidebarsess.LeaveSidebarHoverCard(a, host.Sessions, kind, id)
		},
		moveSidebarHoverCard: func(kind state.SidebarHoverCardKind, id string, rect ui.Rect, pt ui.Point) {
			sidebarsess.MoveSidebarHoverCard(a, host.Sessions, kind, id, rect, pt)
		},
		buildThreadFoldButton: func(key, sid, title string, collapsed, reduced bool, onRC func(ui.Element)) ui.Element {
			return sidebarsess.BuildThreadFoldButton(a, key, sid, title, collapsed, reduced, onRC)
		},
	}
}

// BuildRail 渲染兼容竖条活动栏配额指示与检索槽位（供独立测试与插件槽位验证使用）。
func BuildRail(a *state.App, h *Host, topSpacerH float32) {
	newView(a, h).buildRail(topSpacerH)
}

// buildRail 渲染轻量兼容竖条容器（底部挂接配额环与搜索入口，供独立槽位验证测试使用）。
func (a *view) buildRail(topSpacerH float32) {
	r := theme.Reader()
	ui.Column().Key("app-rail").Style(
		s.Width(48), s.Height(s.Fill), s.NoShrink(true),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.WindowBg })),
	).Children(func() {
		if topSpacerH > 0 {
			ui.Box().Style(s.Height(topSpacerH), s.NoShrink(true))
		}
		ui.Box().Style(s.Grow(1))
		ui.Column().Key("rail-bottom").Style(
			s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center), s.Padding(6, 0, 8, 0), s.Gap(6),
		).Children(func() {
			a.buildRailMeters()
			action.IconButton(action.IconSpec{
				Key:      "rail-search",
				Icon:     icons.Search,
				Label:    locales.RailSearch,
				Size:     32,
				IconSize: 17,
				Radius:   r.Peek().RBtn,
				Tone:     action.IconToneMuted,
				Active:   a.isCmdKOpenLive,
				OnClick: func() {
					if a.host.ToggleCmdK != nil {
						a.host.ToggleCmdK()
					}
				},
			})
		})
	})
}

// BuildRailMeterPopover 渲染环形配额指示器的悬停详情浮层（顶栏模式向下右对齐，兼容竖条模式向右弹出）。
func BuildRailMeterPopover(a *state.App, h *Host) {
	railmeters.BuildPopover(&a.SessionList.RailMeter, &a.Signals, h.metersHostFor(a))
}

// TopRightMetersReservedWidth 返回顶栏右上角用量环组（含可选分隔线）需要额外预留的横向宽度。
func TopRightMetersReservedWidth(a *state.App, h *Host, winW float32, withSeparator bool) float32 {
	return railmeters.TopRightReservedWidth(&a.SessionList.RailMeter, &a.Signals, h.metersHostFor(a), winW, withSeparator)
}

// BuildTopRightMeters 在 macOS 顶栏右上角（右侧面板切换钮左侧）浮动渲染紧凑用量环组与溢出 `···` 按钮。
func BuildTopRightMeters(a *state.App, h *Host, topBarH, right, winW float32, withSeparator bool) {
	railmeters.BuildTopRight(&a.SessionList.RailMeter, &a.Signals, h.metersHostFor(a), topBarH, right, winW, withSeparator)
}

// BuildTopRightMetersInline 在 Windows/Linux 顶带右侧内联渲染紧凑用量环组。
func BuildTopRightMetersInline(a *state.App, h *Host, winW float32, withSeparator bool) {
	railmeters.BuildTopRightInline(&a.SessionList.RailMeter, &a.Signals, h.metersHostFor(a), winW, withSeparator)
}

// BuildSessionTreeNodes 按已缓存的父子嵌套树渲染一组会话，项目分组内支持顶层会话拖拽排序。
func BuildSessionTreeNodes(a *state.App, h *Host, keyPrefix string, projectID string, nodes []state.SessionTreeNode, rootIDs []string, draggable bool, now time.Time) {
	newView(a, h).buildSessionTreeNodes(keyPrefix, projectID, nodes, rootIDs, draggable, now)
}

// SidebarLiveLayout 描述左侧常驻侧栏的响应式几何源，拖拽调宽与开合滑行期间零重建更新样式。
type SidebarLiveLayout struct {
	SidebarW     func() float32
	OpenProgress func() float32
	TopSpacerH   float32
}

// BuildSidebar 渲染外置于主舞台左方的无框极简常驻侧栏。
func BuildSidebar(a *state.App, h *Host, sidebarW, openProgress, topSpacerH float32) {
	BuildSidebarLive(a, h, SidebarLiveLayout{
		SidebarW:     func() float32 { return sidebarW },
		OpenProgress: func() float32 { return openProgress },
		TopSpacerH:   topSpacerH,
	})
}

// BuildSidebarLive 按响应式几何源渲染左侧常驻侧栏，消除拖拽改宽与开关滑行中的整树重建。
func BuildSidebarLive(a *state.App, h *Host, live SidebarLiveLayout) {
	newView(a, h).buildSidebarLive(live)
}

// BuildSidebarDrawer 在窄窗口下把侧栏渲染为覆盖正文的浮层抽屉。
func BuildSidebarDrawer(a *state.App, h *Host, topInset float32) {
	newView(a, h).buildSidebarDrawer(topInset)
}

// BuildSidebarShortcutsPicker 渲染紧贴侧栏右缘滑出的「自定义侧栏」快捷功能管理浮层与更多菜单。
func BuildSidebarShortcutsPicker(a *state.App, h *Host) {
	newView(a, h).buildSidebarShortcutsPicker()
}

// BuildSidebarResizer 渲染侧栏右缘拖拽调宽热区，通过可选信号回写当前宽度与拖动状态。
func BuildSidebarResizer(a *state.App, winW, sidebarW, maxSidebarW, openProgress, topInset float32, widthSig *ui.Signal[float32], activeSig *ui.Signal[bool]) ui.Element {
	return newView(a, nil).buildSidebarResizer(winW, sidebarW, maxSidebarW, openProgress, topInset, widthSig, activeSig)
}

// BuildTopToolbar 渲染 macOS 红绿灯右侧浮动顶栏导航控制区。
func BuildTopToolbar(a *state.App, h *Host, left, topBarH float32) {
	newView(a, h).buildTopToolbar(left, topBarH)
}

// BuildTopToolbarForPage 渲染支持隐藏侧栏开关与挂接 PageToolbar 扩展槽的 macOS 浮动顶栏导航控制区。
func BuildTopToolbarForPage(a *state.App, h *Host, left, topBarH float32, showSidebarToggle bool, pageToolbar func()) {
	newView(a, h).buildTopToolbarForPage(left, topBarH, showSidebarToggle, pageToolbar)
}

// BuildTopToolbarControls 渲染跨平台顶带左端并排的侧栏/历史/搜索导航控制区。
func BuildTopToolbarControls(a *state.App, h *Host) {
	newView(a, h).buildTopToolbarControls()
}

// BuildTopToolbarControlsForPage 渲染支持隐藏侧栏开关与挂接 PageToolbar 扩展槽的顶栏导航控制区。
func BuildTopToolbarControlsForPage(a *state.App, h *Host, showSidebarToggle bool, pageToolbar func()) {
	newView(a, h).buildTopToolbarControlsForPage(showSidebarToggle, pageToolbar)
}

// SidebarWidthFor 给出当前窗口宽度下侧栏实际显示的宽度与拖拽上限。
func SidebarWidthFor(a *state.App, windowWidth float32) (width, maxWidth float32) {
	return newView(a, nil).sidebarWidthFor(windowWidth)
}

func (a *view) sidebarWidthFor(windowWidth float32) (width, maxWidth float32) {
	maxWidth = kit.SidebarMaxWidth
	if windowWidth > 0 {
		maxWidth = max(kit.SidebarMinWidth, min(kit.SidebarMaxWidth, windowWidth-kit.ContentMinWidth-kit.CardInset))
	}
	preferred := state.NormalizeSidebarWidth(a.prefs.SidebarWidth)
	return min(max(preferred, kit.SidebarMinWidth), maxWidth), maxWidth
}

func (a *view) buildSidebarResizer(winW, sidebarW, maxSidebarW, openProgress, topInset float32, widthSig *ui.Signal[float32], activeSig *ui.Signal[bool]) ui.Element {
	c := ui.Current()
	liveWinW := func() float32 {
		if w := c.Size().Get().Width; w > 0 {
			return w
		}
		return winW
	}
	commit := func() {
		a.savePreferences()
		a.signals.Notify(kit.DomainLayout)
	}
	return kit.BuildEdgeResizer(a.sidebarResizer, kit.EdgeResizerSpec{
		Key:     "sidebar-resizer",
		Enabled: *a.sidebarOpen && openProgress >= 0.99, TopInset: topInset,
		CurWidth: sidebarW, MinWidth: kit.SidebarMinWidth, MaxWidth: maxSidebarW, DefaultWidth: kit.SidebarDefaultWidth,
		Width: widthSig, PrefWidth: &a.prefs.SidebarWidth, Active: activeSig,
		DynamicBounds: func() (float32, float32, float32, float32) {
			_ = a.signals.Watch(kit.DomainLayout)
			w, mw := a.sidebarWidthFor(liveWinW())
			return w, kit.SidebarMinWidth, mw, kit.SidebarDefaultWidth
		},
		LeftX: func(w float32) float32 { return w - 3 },
		Recompute: func() float32 {
			w, _ := a.sidebarWidthFor(ui.Untrack(liveWinW))
			return w
		},
		OnReset: commit, OnCommit: commit,
	}).Label(locales.SidebarResizeLabel)
}

// activePageSidebarID 返回当前激活独立页对应的自定义左侧栏 pageID（扩展中心、默认对话态或未声明自定义侧栏时返回空串）。
func (a *view) activePageSidebarID() string {
	pageID := a.mainWin.ActivePluginRailPage
	if a.agentRuntime.SidebarNav.IsExtensions() || pageID == "" {
		return ""
	}
	if a.host.HasRailPageSidebar != nil && a.host.BuildRailPageSidebar != nil && a.host.HasRailPageSidebar(pageID) {
		return pageID
	}
	return ""
}

func (a *view) buildTopToolbar(left, topBarH float32) {
	a.buildTopToolbarForPage(left, topBarH, true, nil)
}

func (a *view) buildTopToolbarForPage(left, topBarH float32, showSidebarToggle bool, pageToolbar func()) {
	ui.Row().Key("top-toolbar").Style(
		s.Position(s.Absolute), s.Left(left), s.Top((topBarH-28)/2), s.Height(28), s.ZIndex(30), s.Align(s.Center), s.Gap(2),
	).Children(func() { a.buildTopToolbarControlsForPage(showSidebarToggle, pageToolbar) })
}

func (a *view) buildTopToolbarControls() {
	a.buildTopToolbarControlsForPage(true, nil)
}

func (a *view) buildTopToolbarControlsForPage(showSidebarToggle bool, pageToolbar func()) {
	r := theme.Reader()
	stepNav := func(delta int) {
		a.leavePluginRailPage()
		a.agentRuntime.LeaveExtensions()
		sidebarext.SyncRailNavState(&a.agentRuntime.SidebarNav)
		if a.host.StepHistory != nil {
			a.host.StepHistory(delta)
		}
		a.signals.Notify(kit.DomainSidebar, kit.DomainOverlays, kit.DomainLayout)
	}
	if showSidebarToggle {
		a.buildSidebarToggleButton()
	}
	canStep := func(delta int) func() bool {
		return func() bool {
			_ = a.signals.Watch(kit.DomainSidebar)
			_ = a.signals.Watch(kit.DomainLayout)
			return !a.canStepHistory(delta)
		}
	}
	action.IconButton(action.IconSpec{
		Key:              "nav-back",
		Icon:             icons.ArrowLeft,
		Label:            locales.ToolbarBack,
		Tooltip:          locales.ToolbarBack,
		TooltipPlacement: kit.TooltipBottom,
		Size:             28,
		IconSize:         15,
		Radius:           r.Peek().RBtn,
		Disabled:         canStep(-1),
		OnClick:          func() { stepNav(-1) },
	})
	action.IconButton(action.IconSpec{
		Key:              "nav-forward",
		Icon:             icons.ArrowRight,
		Label:            locales.ToolbarForward,
		Tooltip:          locales.ToolbarForward,
		TooltipPlacement: kit.TooltipBottom,
		Size:             28,
		IconSize:         15,
		Radius:           r.Peek().RBtn,
		Disabled:         canStep(1),
		OnClick:          func() { stepNav(1) },
	})
	action.IconButton(action.IconSpec{
		Key:              "top-search",
		Icon:             icons.Search,
		Label:            locales.RailSearch,
		Tooltip:          func() string { return locales.RailCommandPaletteTooltip(kit.ShortcutLabel("K")) },
		TooltipPlacement: kit.TooltipBottom,
		Size:             28,
		IconSize:         15,
		Radius:           r.Peek().RBtn,
		Active:           a.isCmdKOpenLive,
		OnClick: func() {
			if a.host.ToggleCmdK != nil {
				a.host.ToggleCmdK()
			}
		},
	})
	if pageToolbar != nil {
		ui.Row().Key("page-toolbar-slot").Style(s.Height(28), s.Padding(0, 0, 0, 4), s.Align(s.Center), s.Gap(4)).Children(pageToolbar)
	}
}

func (a *view) isCmdKOpenLive() bool {
	_ = a.signals.Watch(kit.DomainOverlays)
	return a.mainWin.CmdK.Open
}

func (a *view) buildSidebarToggleButton() {
	openFn := func() bool {
		_ = a.signals.Watch(kit.DomainSidebar)
		_ = a.signals.Watch(kit.DomainLayout)
		return *a.sidebarOpen
	}
	labelFn := func() string {
		if openFn() {
			return locales.ToolbarCollapseSidebar(kit.ShortcutLabel("B"))
		}
		return locales.ToolbarExpandSidebar(kit.ShortcutLabel("B"))
	}
	kit.SplitPaneToggleButton("sidebar-toggle", labelFn, labelFn, openFn, false, func() {
		if a.host.ToggleSidebarClean != nil {
			a.host.ToggleSidebarClean()
		}
	})
}

// topNavLabelWrapWidth 使用与标签一致的系统字体整形宽度，保留左右内边距与长标题上限。
func topNavLabelWrapWidth(title string, font ui.Font) float32 {
	var width float32
	for _, glyph := range ui.Shape(title, font) {
		width = max(width, glyph.X+glyph.Advance)
	}
	return min(float32(58), max(float32(28), width+2)) + 15
}

// partitionTopNavItems 按「恒定可见槽位不变量」切分顶部横向胶囊栏的直出项与溢出项：
// 预算计算仅依赖可见前缀中最宽可能展开胶囊宽，与当前激活项 activeID 彻底解耦，
// 保证点击任意已可见图标时 visible 集合 100% 恒定，绝不挤走左边/相邻项或自身，且零重建打断弹簧动画。
func partitionTopNavItems(items []sidebarShortcutItem, availW float32, maxVisible int, font ui.Font) (visible, overflow []sidebarShortcutItem) {
	return partitionTopNavItemsWithMeasure(items, availW, maxVisible, font, topNavLabelWrapWidth)
}

func partitionTopNavItemsWithMeasure(
	items []sidebarShortcutItem,
	availW float32,
	maxVisible int,
	font ui.Font,
	measureLabel func(string, ui.Font) float32,
) (visible, overflow []sidebarShortcutItem) {
	if len(items) == 0 {
		return nil, nil
	}
	if measureLabel == nil {
		measureLabel = topNavLabelWrapWidth
	}
	if availW <= 0 {
		availW = kit.SidebarDefaultWidth - 20
	}
	if maxVisible <= 0 {
		maxVisible = state.SidebarTopNavMaxVisible
	}
	gap := topNavItemGap
	limit := min(len(items), maxVisible)
	prefixMax := make([]float32, limit)
	var runMax float32
	for i := range limit {
		w := min(topNavExpandedMaxW, max(topNavExpandedMinW, float32(9)+16+measureLabel(items[i].Title, font)))
		if w > runMax {
			runMax = w
		}
		prefixMax[i] = runMax
	}
	if len(items) <= maxVisible && prefixMax[len(items)-1]+float32(len(items)-1)*(topNavIconWidth+gap) <= availW+0.5 {
		return items, nil
	}

	budget := max(topNavExpandedMinW, availW-(topNavIconWidth+gap))
	cut := 1
	for k := 2; k <= limit; k++ {
		if prefixMax[k-1]+float32(k-1)*(topNavIconWidth+gap) <= budget+0.5 {
			cut = k
		} else {
			break
		}
	}
	if cut >= len(items) {
		return items, nil
	}
	return items[:cut], items[cut:]
}
