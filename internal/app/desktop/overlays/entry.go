// entry.go 定义 overlays 原子业务包的控制器视图壳、浮层渲染构建表 OverlayBuilders、最小 Host 契约与对外公开入口。
package overlays

import (
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskannotate "plume/internal/app/desktop/annotate"
	"plume/internal/app/desktop/media"
	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	envview "plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay/lightbox"
	"plume/internal/ui/tokens/theme"
)

var panelPopoutByCtx sync.Map

// OverlayBuilders 汇总所有由顶层壳层注入的跨业务域浮层与模态弹窗渲染器，取代原 state.Bus 上的 36 个 Build* 插槽。
type OverlayBuilders struct {
	BuildSidebarDrawer                   func(topInset float32)
	BuildSidebarShortcutsPicker          func()
	BuildSessionMenu                     func(win *state.WindowScope)
	BuildProjectMenu                     func()
	BuildProjectSortMenu                 func()
	BuildProjectPickerPopover            func(win *state.WindowScope)
	BuildBranchMenuPopover               func(win *state.WindowScope)
	BuildPermissionMenu                  func(win *state.WindowScope, ps *state.PaneScope)
	BuildComposerAutocompletePopover     func(win *state.WindowScope, ps *state.PaneScope)
	BuildThinkingMenu                    func(win *state.WindowScope, ps *state.PaneScope)
	BuildPanelAddMenu                    func()
	BuildStartPaneOverlays               func()
	BuildModelMenu                       func(win *state.WindowScope, ps *state.PaneScope)
	BuildDiagnosticsOverlays             func()
	BuildEnvCommitDialogOverlay          func()
	BuildSettingsOverlay                 func()
	BuildSettingsModelsOverlays          func()
	BuildCommandsSettingsOverlays        func()
	BuildPersonalizationSettingsOverlays func()
	BuildScriptsSettingsOverlays         func()
	BuildSettingsExtOverlays             func()
	BuildExtensionsOverlays              func()
	IsUpdateDialogOpen                   func() bool
	BuildUpdateDialog                    func()
	BuildSessionRenameDialog             func(win *state.WindowScope)
	BuildSessionDeleteDialog             func(win *state.WindowScope)
	BuildProjectFoldersDialog            func()
	BuildProjectRemoveDialog             func()
	BuildProjectCreateDialog             func()
	BuildFullAccessConfirmDialog         func(win *state.WindowScope)
	BuildStorageAndArchiveConfirmDialogs func(win *state.WindowScope)
	BuildTerminalCloseConfirmDialog      func(win *state.WindowScope)
	BuildTerminalRenameDialog            func(win *state.WindowScope)
	BuildFilesConfirmDialogs             func(win *state.WindowScope)
	BuildFileCandidatesPopover           func(win *state.WindowScope)
	BuildModelSwitchConfirmDialog        func(win *state.WindowScope)
	BuildRailMeterPopover                func()
	BuildSkinStudioOverlay               func()
	BuildSkinStudioDialogs               func()
	BuildSidebarHoverCard                func(topInset float32)
	BuildSidebarCarriedPill              func()
}

// OverlayCoreHost 封装全局浮层挂载所需子宿主、皮肤外观、外链与看图器回调（9 字段）。
type OverlayCoreHost struct {
	Builders                    *OverlayBuilders
	Annotate                    *deskannotate.Host
	ChooseSkinStudioSystemTheme func(source mygo.ThemeSource)
	HasActiveStudioSkin         func() bool
	NotifyPopoutWindows         func()
	OpenFilePreview             func(filePath string)
	OpenLightboxAnnotate        func(srcPath string, fromBubble bool, sessionID string)
	OpenSkinStudio              func()
	OpenURL                     func(rawURL, sessionID string, forceExternal bool) error
}

// SessionActionsHost 封装撤回、重试、上下文用量与会话可见性状态查询回调（11 字段）。
type SessionActionsHost struct {
	ConfirmRevertMessage         func()
	ContextUsageForSession       func(sessionID string) (state.ContextUsageInfo, bool)
	CurrentContextUsage          func() (state.ContextUsageInfo, bool)
	DeleteAllArchivedSessions    func()
	ExecuteDeliveryUndo          func()
	ExecuteRevertWithFiles       func(undoFiles bool)
	HasPendingApprovalForSession func(sessionID string) bool
	IsSessionVisible             func(sessionID string) bool
	OpenSession                  func(sessionID string)
	ProjectNameForSession        func(s session.Summary) string
	RetryLastTurn                func(sessionID string)
}

// SessionMetaHost 封装项目与会话快捷创建、归档置顶及子会话跳转回调（6 字段）。
type SessionMetaHost struct {
	AddProjectFromDialog func()
	NewChatInProject     func(projectID string)
	OpenSideChatSession  func(parentID, sideID string)
	OpenSubagentTask     func(sessionID, taskID string)
	SetSessionArchived   func(id string, archived bool)
	SetSessionPinned     func(id string, pinned bool)
}

// PanelNavigationHost 封装命令面板与浮层触发右侧各类工具面板及活动栏页的导航与只读状态查询回调（15 字段）。
type PanelNavigationHost struct {
	CollectStartPanePlugins func(sessionID, cwd string, m locales.Messages) state.StartPanePluginSnapshot
	HasEnvCommitDialog      func() bool
	HasStartPaneMenuOpen    func() bool
	IsPanelAddMenuOpen      func() bool
	IsTerminalPanelActive   func() bool
	LaunchPanelKind         func(kind state.PanelTabKind)
	OpenFilesPanel          func()
	OpenGitPanel            func()
	OpenMemoryFilePreview   func(path, title string)
	OpenPlanPanel           func(sessionID, reqID, title, filePath, md string)
	OpenPluginMarket        func()
	OpenRailPage            func(pageID string)
	OpenTasksPanel          func(locateJobID string)
	OpenTracePanel          func(sessionID string)
	TogglePanelKindShortcut func(kind state.PanelTabKind)
}

// EnvironmentOpsHost 封装环境卡片 Git 装配、项目脚本运行与端点探测回调（7 字段）。
type EnvironmentOpsHost struct {
	OpenScriptEditor           func(projectID, scriptID string)
	OpenScriptsSettings        func(projectID string)
	PopulateEnvironmentGitHost func(host *envview.Host, cwd string)
	RevealProjectScript        func(sessionID, jobID string)
	RunProjectScript           func(sessionID, projectID, cwd, scriptID string)
	StopProjectScript          func(sessionID, jobID string)
	TriggerEndpointDiscovery   func(sessionID string)
}

// PluginSlotsHost 封装命令面板、环境卡片与活动栏通知对插件扩展槽位的显式回调契约（7 字段）。
type PluginSlotsHost struct {
	PluginSnapshotVersion func() uint64
	PluginPanelSpecs      func(locales.Messages) []stateplugins.PluginPanelSpec
	EnvironmentSections   func(stateplugins.EnvironmentSectionReq, locales.Messages) []envview.SectionSnapshot
	CmdKEntries           func(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry
	RailPages             func(locales.Messages) []stateplugins.RailPageSpec
	SettingsNavEntries    func(locales.Messages) []stateplugins.SettingsNavEntry
	NotificationItems     func(locales.Messages) []stateplugins.NotificationItem
}

// Host 组合全局浮层、命令面板、通知中心与环境卡片所需的五个正交子契约及插件槽位。
type Host struct {
	OverlayCoreHost
	SessionActionsHost
	SessionMetaHost
	PanelNavigationHost
	EnvironmentOpsHost
	PluginSlotsHost

	envRegistry    *envreg.Registry
	cmdKTrack      theme.DialogMotionTrack
	lightboxMotion lightboxMotionState
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	ready        bool
	rt           *state.Runtime
	signals      *kit.UISignals
	prefs        *state.Preferences
	appHost      *state.HostBridgeState
	workspace    *state.WorkspaceUIState
	settings     *state.SettingsUIState
	composer     *state.ComposerUIState
	chatSplit    *state.ChatSplitState
	agentRuntime *state.AgentRuntimeState
	sessionList  *state.SessionListState
	skinStudio   *state.SkinStudioState

	currentID                 func() string
	sessions                  func() []session.Summary
	projects                  func() []project.Project
	viewByID                  func(string) *state.SessionView
	toastCount                func(string) int
	mainWindow                func() *state.WindowScope
	currentWindow             func() *state.WindowScope
	windowForPane             func(*state.ChatPane) *state.WindowScope
	windowPopout              func() *state.SessionPopoutWindow
	windowPopoutPaneID        func() string
	windowOverlayPaneID       func() string
	isPopoutPaneID            func(string) bool
	viewForPane               func(*state.ChatPane) *state.SessionView
	currentView               func() *state.SessionView
	sessionCWD                func(string) string
	currentSessionCWD         func() string
	activeSessionID           func() string
	activePane                func() *state.ChatPane
	findSession               func(string) (session.Summary, bool)
	projectForSession         func(string) *project.Project
	currentProject            func() *project.Project
	selectDraftProject        func(string)
	isRunning                 func(string) bool
	sessionActivity           func(string) state.SessionActivity
	reduceMotion              func() bool
	watchReduceMotion         func() bool
	pushToast                 func(ui.Toast)
	savePreferences           func()
	openLocalPath             func(string)
	notifyAllEnvCardsChanged  func()
	envCardStateFor           func(*state.ChatPane) *envview.State
	envRuntimeStateFor        func(*state.ChatPane) *envview.RuntimeState
	openSettings              func(state.SettingsSectionID)
	closeSettings             func()
	openPluginRailPage        func(string)
	leavePluginRailPage       func()
	retryConfirmationInWindow func(*state.RetryConfirmState, string) bool
	closeRetryConfirmation    func(*state.WindowScope)
	openImageLightboxFor      func(string, []state.LightboxImage, int)
	closeImageLightbox        func()
	isSplitStageActive        func() bool
	visibleStageSessionIDs    func() []string
	isCompactWindow           func() bool
	commitActiveSession       func(string)
	savePaneDraft             func(*state.ChatPane)

	buildAnnotateOverlay       func(*deskannotate.Host)
	openAnnotate               func(*deskannotate.Host, string, bool, string)
	openAnnotateWithCallback   func(*deskannotate.Host, string, string, func([]byte))
	mediaThumbBitmapState      func(string, int) (*ui.Bitmap, bool)
	readLightboxImageBytesFn   func(state.LightboxImage) ([]byte, error)
	resolveLightboxSourceFn    func(state.LightboxImage) (ui.ImageSource, bool)
	markdownImageSourceStateFn func(string, string) (ui.ImageSource, bool)
	inlineImageSourceStateFn   func(string) (ui.ImageSource, bool)
	inlineImageBitmapStateFn   func(string) (*ui.Bitmap, bool)

	host *Host
}

func newView(a *state.App, h *Host) *view {
	v := &view{host: h.orEmpty()}
	if a == nil {
		return v
	}
	v.ready = true
	v.rt = a.RT
	v.signals = &a.Signals
	v.prefs = &a.Prefs
	v.appHost = &a.Host
	v.workspace = &a.Workspace
	v.settings = &a.Settings
	v.composer = &a.Composer
	v.chatSplit = &a.ChatSplit
	v.agentRuntime = &a.AgentRuntime
	v.sessionList = &a.SessionList
	v.skinStudio = &a.SkinStudio
	v.currentID = func() string { return a.CurrentID }
	v.sessions = func() []session.Summary { return a.Sessions }
	v.projects = func() []project.Project { return a.Projects }
	v.viewByID = func(id string) *state.SessionView { return a.Views[id] }
	v.toastCount = func(id string) int { return a.ToastCounts[id] }
	v.mainWindow = a.MainWindow
	v.currentWindow = a.CurrentWindow
	v.windowForPane = a.WindowForPane
	v.windowPopout = a.WindowPopout
	v.windowPopoutPaneID = a.WindowPopoutPaneID
	v.windowOverlayPaneID = func() string { return WindowOverlayPaneID(a) }
	v.isPopoutPaneID = a.IsPopoutPaneID
	v.viewForPane = a.ViewForPane
	v.currentView = a.CurrentView
	v.sessionCWD = a.SessionCWD
	v.currentSessionCWD = a.CurrentSessionCWD
	v.activeSessionID = a.ActiveSessionID
	v.activePane = a.ActivePane
	v.findSession = a.FindSession
	v.projectForSession = a.ProjectForSession
	v.currentProject = a.CurrentProject
	v.selectDraftProject = a.SelectDraftProject
	v.isRunning = a.IsRunning
	v.sessionActivity = a.SessionActivity
	v.reduceMotion = a.ReduceMotion
	v.watchReduceMotion = a.WatchReduceMotion
	v.pushToast = a.PushToast
	v.savePreferences = a.SavePreferences
	v.openLocalPath = a.OpenLocalPath
	v.notifyAllEnvCardsChanged = a.NotifyAllEnvCardsChanged
	v.envCardStateFor = a.EnvCardStateFor
	v.envRuntimeStateFor = a.EnvRuntimeStateFor
	v.openSettings = a.OpenSettings
	v.closeSettings = a.CloseSettings
	v.openPluginRailPage = a.OpenPluginRailPage
	v.leavePluginRailPage = a.LeavePluginRailPage
	v.retryConfirmationInWindow = a.RetryConfirmationInWindow
	v.closeRetryConfirmation = a.CloseRetryConfirmation
	v.openImageLightboxFor = a.OpenImageLightboxFor
	v.closeImageLightbox = a.CloseImageLightbox
	v.isSplitStageActive = a.IsSplitStageActive
	v.visibleStageSessionIDs = a.VisibleStageSessionIDs
	v.isCompactWindow = a.IsCompactWindow
	v.commitActiveSession = a.CommitActiveSession
	v.savePaneDraft = a.SavePaneDraft
	v.buildAnnotateOverlay = func(ah *deskannotate.Host) { deskannotate.BuildOverlay(a, ah) }
	v.openAnnotate = func(ah *deskannotate.Host, src string, fromBubble bool, sid string) {
		deskannotate.Open(a, ah, src, fromBubble, sid)
	}
	v.openAnnotateWithCallback = func(ah *deskannotate.Host, src, sid string, onAttach func([]byte)) {
		deskannotate.OpenWithCallback(a, ah, src, sid, onAttach)
	}
	v.mediaThumbBitmapState = func(p string, maxSide int) (*ui.Bitmap, bool) {
		return media.MediaThumbBitmapState(a, p, maxSide)
	}
	v.readLightboxImageBytesFn = func(img state.LightboxImage) ([]byte, error) {
		return media.ReadLightboxImageBytes(a, img)
	}
	v.resolveLightboxSourceFn = func(cur state.LightboxImage) (ui.ImageSource, bool) {
		return media.ResolveLightboxSource(a, cur)
	}
	v.markdownImageSourceStateFn = func(root, path string) (ui.ImageSource, bool) {
		return media.MarkdownImageSourceState(a, root, path)
	}
	v.inlineImageSourceStateFn = func(data string) (ui.ImageSource, bool) {
		return media.InlineImageSourceState(a, data)
	}
	v.inlineImageBitmapStateFn = func(data string) (*ui.Bitmap, bool) {
		return media.InlineImageBitmapState(a, data)
	}
	return v
}

// BuildEnvironmentCard 渲染当前会话右上角的环境卡片浮层。
func BuildEnvironmentCard(a *state.App, h *Host, sv *state.SessionView, width float32) {
	newView(a, h).buildEnvironmentCard(sv, width)
}

// BuildEnvironmentOverlays 渲染主窗口环境卡片关联的确认框与弹出浮层。
func BuildEnvironmentOverlays(a *state.App, h *Host) {
	newView(a, h).buildEnvironmentOverlays(a.MainWindow())
}

// BuildEnvironmentToggle 渲染会话顶栏右侧的环境卡片开关按钮。
func BuildEnvironmentToggle(a *state.App, h *Host) {
	newView(a, h).buildEnvironmentToggle()
}

// BuildEnvironmentToggleFor 为指定分屏会话渲染带窗格键隔离的环境卡片开关按钮。
func BuildEnvironmentToggleFor(a *state.App, h *Host, sessionID, keyPrefix string, focused bool) {
	newView(a, h).buildEnvironmentToggleFor(sessionID, keyPrefix, focused)
}

// BuildEnvironmentToggleForPane 为独立会话窗或指定窗格渲染使用独立 EnvCard 状态的环境卡片开关按钮。
func BuildEnvironmentToggleForPane(a *state.App, h *Host, cp *state.ChatPane) {
	newView(a, h).buildEnvironmentToggleForPane(cp)
}

// BuildGlobalOverlays 统一挂载主窗口常驻浮层、菜单、弹窗与灯箱。
func BuildGlobalOverlays(a *state.App, h *Host, drawerTop float32) {
	newView(a, h).buildGlobalOverlays(drawerTop)
}

// BuildSessionWindowOverlays 为独立会话弹出窗口挂载归属该窗口作用域与持久窗格作用域的输入弹层、确认框与看图灯箱。
func BuildSessionWindowOverlays(a *state.App, h *Host, win *state.WindowScope, ps *state.PaneScope) {
	newView(a, h).buildSessionWindowOverlays(win, ps)
}

// BuildToastViewportAt 在指定顶部内边距处挂载顶部居中 Toast 通知视口。
func BuildToastViewportAt(a *state.App, topPad float32) {
	newView(a, nil).buildToastViewportAt(topPad)
}

// CmdKEntries 按查询词过滤并生成当前 Cmd+K 命令面板的动作条目列表。
func CmdKEntries(a *state.App, h *Host, m locales.Messages, query string) []CmdKEntry {
	return newView(a, h).cmdKEntries(m, query)
}

// NotificationEntries 汇总当前会话、子会话归并与插件贡献的活动栏通知条目。
func NotificationEntries(a *state.App, h *Host, m locales.Messages) []NotificationEntry {
	return newView(a, h).notificationEntries(m)
}

// OpenSingleMarkdownImageLightbox 打开单张工作区/文档图片灯箱，自动识别当前窗口的独立窗格归属。
func OpenSingleMarkdownImageLightbox(a *state.App, root, path, title string) {
	newView(a, nil).openSingleMarkdownImageLightbox(root, path, title)
}

// OpenDocumentMarkdownImageLightbox 打开文档预览 Markdown 内点击的本地图片灯箱，收集整篇文档的全部本地图片以支持左右切换。
func OpenDocumentMarkdownImageLightbox(a *state.App, root, docText, clickedDest, clickedAlt string) {
	media.OpenMarkdownLocalImageLightbox(a, WindowOverlayPaneID(a), root, docText, clickedDest, clickedAlt)
}

// OpenContentImagesLightbox 以灯箱预览消息内容块中的图片集合。
func OpenContentImagesLightbox(a *state.App, imgs []llm.Content, index int) {
	newView(a, nil).openContentImagesLightbox(imgs, index)
}

// InlineImageBitmapState 查询或异步解码内联 Base64 图片位图状态。
func InlineImageBitmapState(a *state.App, data string) (*ui.Bitmap, bool) {
	return newView(a, nil).inlineImageBitmapState(data)
}

// ToggleCmdK 开关主窗口 Cmd+K 快速命令面板并通知浮层域更新。
func ToggleCmdK(a *state.App) {
	if a != nil {
		ToggleCmdKFor(a, a.MainWindow())
	}
}

// ToggleCmdKFor 开关指定窗口作用域的 Cmd+K 快速命令面板，不影响其他窗口。
func ToggleCmdKFor(a *state.App, win *state.WindowScope) {
	newView(a, nil).toggleCmdK(win)
}

// UnreadNotificationCount 计算当前未读通知总数（含隐藏子会话归并与插件未读通知）。
func UnreadNotificationCount(a *state.App, h *Host) int {
	return newView(a, h).unreadNotificationCount()
}

// BindPanelPopoutPaneID 将独立面板窗的归属窗格 ID 绑定到当前渲染窗口上下文，供弹出预览面板内的图片灯箱识别所属独立窗。
func BindPanelPopoutPaneID(paneID string) {
	if c := currentUIContextSafe(); c != nil {
		panelPopoutByCtx.Store(c, paneID)
		ui.OnCleanup(func() { panelPopoutByCtx.Delete(c) })
	}
}

// WindowOverlayPaneID 返回当前渲染窗口的独立窗格 ID（同时支持独立会话窗与独立面板窗），主窗口返回空串。
func WindowOverlayPaneID(a *state.App) string {
	if a != nil {
		if id := a.WindowPopoutPaneID(); id != "" {
			return id
		}
	}
	if c := currentUIContextSafe(); c != nil {
		if v, ok := panelPopoutByCtx.Load(c); ok {
			if id, ok := v.(string); ok {
				return id
			}
		}
	}
	return ""
}

// BuildPanelWindowLightbox 在独立面板窗内渲染归属该窗口作用域的全屏图片灯箱，并保留常驻 Overlay 节点以确保退场动画完整。
func BuildPanelWindowLightbox(a *state.App, h *Host, win *state.WindowScope, paneID string) {
	ui.Overlay(func() {})
	if a == nil || paneID == "" {
		return
	}
	if win == nil {
		win = a.WindowForPaneID(paneID)
	}
	newView(a, h).buildImageLightboxFor(win, func(lb *state.ImageLightboxState) bool {
		return lb != nil && len(lb.Images) > 0 && lb.PaneID == paneID
	})
}

// ComputeLightboxDisplaySize 按自然逻辑尺寸计算灯箱初始展示尺寸与真实适配比例（委托 L2 lightbox 分子）。
func ComputeLightboxDisplaySize(pxW, pxH float32, isVector bool, dpr, maxW, maxH float32) (dispW, dispH, fitScale float32) {
	return lightbox.ComputeDisplaySize(pxW, pxH, isVector, dpr, maxW, maxH)
}

type lightboxMotionState struct {
	wasOpen                       bool
	openedPtr                     *state.ImageLightboxState
	flight                        lightbox.FlightController
	slide                         lightbox.SlideTrack
	lastImage                     state.LightboxImage
	lastSource                    ui.ImageSource
	lastRest                      ui.Rect
	lastScale, lastOffX, lastOffY float32
	origin                        lightbox.Origin
	originIdx                     int
	sourcePath                    string
}

func (st *lightboxMotionState) syncOwnedSource(c *ui.Context, open bool) {
	if !open && !st.flight.Animating() {
		st.lastSource, st.sourcePath = nil, ""
		anim.SetLightboxOwnedSource(c, "")
		return
	}
	if st.origin.Valid() && st.sourcePath != "" {
		anim.SetLightboxOwnedSource(c, st.sourcePath)
		return
	}
	anim.SetLightboxOwnedSource(c, "")
}

func (st *lightboxMotionState) syncFromApp(
	c *ui.Context, lb *state.ImageLightboxState, rCard float32, reduced bool,
	resolve func(state.LightboxImage) (ui.ImageSource, bool),
) (open, animating, sliding bool) {
	now := c.Now()
	open = lb != nil && len(lb.Images) > 0
	if open {
		if lb.Index < 0 || lb.Index >= len(lb.Images) {
			lb.Index = 0
		}
		if lb.Scale <= 0 {
			lb.Scale = 1
		}
		cur := lb.Images[lb.Index]
		if !st.wasOpen || st.openedPtr != lb {
			st.wasOpen = true
			st.openedPtr = lb
			st.setOrigin(lb.Index, cur)
			st.lastRest = ui.Rect{}
			st.slide.Reset()
			st.flight.StartOpen(now, st.origin, reduced)
		} else if lb.Index != st.originIdx {
			st.setOrigin(lb.Index, cur)
			st.flight.Settle()
		}
		st.lastImage = cur
		st.lastScale = lb.Scale
		st.lastOffX = lb.OffsetX
		st.lastOffY = lb.OffsetY
		if src, _ := resolve(cur); src != nil {
			st.lastSource = src
		}
	} else if st.wasOpen {
		st.wasOpen, st.openedPtr = false, nil
		st.slide.Reset()
		st.flight.StartClose(now, st.lastRest, rCard, st.lastScale, st.lastOffX, st.lastOffY, st.origin, reduced)
	}
	if reduced {
		st.slide.Reset()
		if open {
			st.flight.Phase = lightbox.PhaseSettled
		} else {
			st.flight.Reset()
		}
	}
	st.syncOwnedSource(c, open)
	return open, st.flight.Animating(), open && st.slide.Active
}

func (st *lightboxMotionState) startSlideStep(
	c *ui.Context, lb *state.ImageLightboxState, delta int, ws ui.Size, rCard float32, reduced bool,
	resolve func(state.LightboxImage) (ui.ImageSource, bool),
) {
	now := c.Now()
	partingSrc, partingRect := st.lastSource, st.lastRest
	if st.slide.Active {
		_, enterDX, _ := st.slide.SampleOffsets(now)
		partingRect.X += enterDX
	} else if lightbox.IsTransformed(lb.Scale, lb.OffsetX, lb.OffsetY) {
		p := lightbox.TransformedPose(st.lastRest, rCard, lb.Scale, lb.OffsetX, lb.OffsetY)
		partingRect = ui.Rect{X: p.Rect.X, Y: p.Rect.Y, W: p.Rect.W, H: p.Rect.H}
	}
	if partingRect.W <= 0 || partingRect.H <= 0 {
		mw, mh := max(float32(200), ws.Width-120), max(float32(200), ws.Height-140)
		partingRect = ui.Rect{X: (ws.Width - mw) / 2, Y: (ws.Height - mh) / 2, W: mw, H: mh}
	}
	st.slide.Start(now, delta, max(partingRect.W, ws.Width*0.5)+anim.LightboxSlideGap, partingSrc, partingRect, rCard, reduced)
	lb.Index = (lb.Index + delta + len(lb.Images)) % len(lb.Images)
	cur := lb.Images[lb.Index]
	st.setOrigin(lb.Index, cur)
	st.flight.Settle()
	st.lastImage = cur
	if src, _ := resolve(cur); src != nil {
		st.lastSource = src
	}
	st.syncOwnedSource(c, true)
}

func (st *lightboxMotionState) setOrigin(idx int, cur state.LightboxImage) {
	st.originIdx = idx
	st.origin = lightbox.OriginFromRect(cur.OriginRect, ui.Rect{}, cur.OriginRadius)
	st.sourcePath = cur.Path
}
