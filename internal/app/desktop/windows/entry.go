// entry.go 定义 windows 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package windows

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// WindowChromeHost 封装独立窗口共用外观主题、桥接、浮层与工作区同步回调（9 字段）。
type WindowChromeHost struct {
	Bridge               *bridge.Host
	Overlays             *overlays.Host
	ActiveSkinOverride   func() *theme.SkinOverride
	BuildBackdropLayer   func(scope string)
	EffectiveDarkTarget  func() bool
	ResolvedDarkTarget   func() bool
	ResolvedThemePalette func() theme.Palette
	OnWorkspaceChanged   func()
	SyncStageGeometry    func()
}

// SessionPopoutHost 封装独立会话弹出窗的视图构建、选区观察与会话生命周期回调（9 字段）。
type SessionPopoutHost struct {
	BuildChatPaneFor                 func(win *state.WindowScope, ps *state.PaneScope)
	BuildChatTitleControlFor         func(win *state.WindowScope, sessionID string, ps *state.PaneScope)
	BuildComposerFor                 func(win *state.WindowScope, ps *state.PaneScope)
	ObserveSelectionQuotePopoutInput func(sw *state.SessionPopoutWindow, ev ui.InputEvent)
	OpenCommandsSettings             func()
	OpenSession                      func(sessionID string)
	ShowSession                      func(sessionID string)
	SessionTitleByID                 func(id string) string
	DisposeSessionView               func(view *state.SessionView)
}

// SessionTurnHost 封装独立会话弹出窗的项目选择、命令展开、压缩、模型解析与提交发送回调（6 字段）。
type SessionTurnHost struct {
	ApplySessionProjectForClear   func(sessionID string)
	ExecuteCompactForSession      func(sessionID, note string, clearDraft func(), pushToast func(ui.Toast))
	ExpandComposerForSessionAsync func(
		sessionID, raw string,
		onDone func(text string, deliver commands.Delivery, errMsg string),
	) (syncText string, syncDeliver commands.Delivery, syncErr string, async bool)
	ModelForSession               func(sessionID string) (state.ComposerModel, bool)
	SendMessageToViewWithDelivery func(
		view *state.SessionView,
		allowCreateDraft bool,
		rawText string,
		atts []state.PendingAttachment,
		quotes []state.DraftQuote,
		deliver commands.Delivery,
		later bool,
	)
	TogglePlanModeFor func(sessionID string)
}

// PanelPopoutMetaHost 封装独立面板弹出窗的标签元信息、关闭确认与通用内容渲染回调（7 字段）。
type PanelPopoutMetaHost struct {
	BuildSinglePanelTabContent func(win *state.WindowScope, tab *state.PanelTab, frozenTermW float32)
	CleanupPanelTab            func(tab *state.PanelTab)
	PanelTabHasGitDialog       func(tab *state.PanelTab) bool
	PanelTabIcon               func(tab *state.PanelTab) *ui.SVG
	PanelTabLabel              func(tab *state.PanelTab, m locales.Messages) string
	PanelTabNeedsCloseConfirm  func(tab *state.PanelTab) bool
	ResetPanelHeaderTransient  func()
}

// PanelPopoutContentHost 封装独立面板弹出窗与会话面板恢复所需的生命周期回调（7 字段）。
type PanelPopoutContentHost struct {
	Panels             state.PanelRefresher
	LoadFilePreview    func(st *state.PreviewPanelState)
	PreparePlanPanel   func(sessionID string, st *state.PlanPanelState)
	PrepareReviewPanel func(sessionID string, st *state.ReviewPanelState)
	PrepareTracePanel  func(sessionID string)
	PreviewRelPath     func(clean string) string
	StartTerminal      func(tab *state.PanelTab)
}

// PluginSlotsHost 封装独立窗口与会话面板持久化对插件扩展槽位的显式回调契约（6 字段）。
type PluginSlotsHost struct {
	PluginPanelSpecs           func(locales.Messages) []stateplugins.PluginPanelSpec
	HasPluginPanelKind         func(kind string) bool
	HandlePluginGlobalShortcut func(activeSessionID string) bool
	BuildPluginPanelOverlays   func(locales.Messages)
	BuildSessionToolbar        func(sessionID string) bool
	ExecutePluginSlashCommand  func(sessionID, name, args string) bool
}

// Host 组合多窗口（独立会话窗、独立面板窗）与会话面板持久化所需的五个正交子契约及插件槽位。
type Host struct {
	WindowChromeHost
	SessionPopoutHost
	SessionTurnHost
	PanelPopoutMetaHost
	PanelPopoutContentHost
	PluginSlotsHost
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
	panels       *state.PanelHostState
	agentRuntime *state.AgentRuntimeState
	sessionList  *state.SessionListState
	draft        **state.SessionView

	currentID                 func() string
	viewByID                  func(string) *state.SessionView
	hasFocusedPopoutAtomic    func() bool
	ensureSessionPanel        func(string) *state.SessionPanelState
	savePreferences           func()
	closePanelAddMenu         func()
	currentSessionCWD         func() string
	currentProject            func() *project.Project
	mainWindow                func() *state.WindowScope
	windowByID                func(string) *state.WindowScope
	disposeWindow             func(string)
	disposeWindowIf           func(string, *state.WindowScope)
	setPopoutWindowFocused    func(any, bool)
	closeSettings             func()
	findSession               func(string) (session.Summary, bool)
	insertPanelTab            func(*state.PanelTab)
	activeSessionID           func() string
	mountPendingToastConsumer func(*ui.Context, any, *[]ui.Toast, func() bool)
	reduceMotion              func() bool
	watchReduceMotion         func() bool
	mainDraftPane             func(string) *state.ChatPane
	savePaneDraft             func(*state.ChatPane)
	restorePaneDraft          func(*state.ChatPane)
	bindWindowPopout          func(*state.SessionPopoutWindow)
	viewForPane               func(*state.ChatPane) *state.SessionView
	resetDraftModelSelection  func()
	syncKeepAwake             func()
	drainPopoutToastsFn       func(any, *[]ui.Toast)
	savedSessionDraft         func(string) state.SessionDraft
	saveSessionDraft          func(string, state.SessionDraft)
	enqueueSessionWindowToast func(*state.SessionPopoutWindow, ui.Toast)

	ensurePanelScope              func(*state.PanelPopoutWindow) *state.WindowScope
	ensureSessionScope            func(*state.SessionPopoutWindow) *state.WindowScope
	attachSessionPopoutFocus      func(*state.SessionPopoutWindow, state.PopoutWindow)
	hasBlockingNavModal           func(allowSettings, allowCmdK bool) bool
	buildWinCaptionButtonsFor     func(h float32, keyPrefix string, dimmed bool, onMin, onMax, onClose func())
	buildWinCaptionButtonsForLive func(h float32, keyPrefix string, dimmedFn func() bool, onMin, onMax, onClose func())
	buildPanelWindowLightbox      func(win *state.WindowScope, paneID string)
	buildToastViewportAt          func(topPad float32)
	buildEnvironmentToggleForPane func(cp *state.ChatPane)
	buildSessionWindowOverlays    func(win *state.WindowScope, ps *state.PaneScope)

	host *Host
}

func newView(a *state.App, h *Host) *view {
	host := h.orEmpty()
	v := &view{host: host}
	if a == nil {
		return v
	}
	v.ready = true
	v.rt = a.RT
	v.signals = &a.Signals
	v.prefs = &a.Prefs
	v.appHost = &a.Host
	v.panels = &a.Panels
	v.agentRuntime = &a.AgentRuntime
	v.sessionList = &a.SessionList
	v.draft = &a.Draft
	v.currentID = func() string { return a.CurrentID }
	v.viewByID = func(id string) *state.SessionView { return a.Views[id] }
	v.hasFocusedPopoutAtomic = a.HasFocusedPopoutAtomic
	v.ensureSessionPanel = a.EnsureSessionPanel
	v.savePreferences = a.SavePreferences
	v.closePanelAddMenu = a.ClosePanelAddMenu
	v.currentSessionCWD = a.CurrentSessionCWD
	v.currentProject = a.CurrentProject
	v.mainWindow = a.MainWindow
	v.windowByID = a.Window
	v.disposeWindow = a.DisposeWindow
	v.disposeWindowIf = a.DisposeWindowIf
	v.setPopoutWindowFocused = a.SetPopoutWindowFocused
	v.closeSettings = a.CloseSettings
	v.findSession = a.FindSession
	v.insertPanelTab = a.InsertPanelTab
	v.activeSessionID = a.ActiveSessionID
	v.mountPendingToastConsumer = a.MountPendingToastConsumer
	v.reduceMotion = a.ReduceMotion
	v.watchReduceMotion = a.WatchReduceMotion
	v.mainDraftPane = a.MainDraftPane
	v.savePaneDraft = a.SavePaneDraft
	v.restorePaneDraft = a.RestorePaneDraft
	v.bindWindowPopout = a.BindWindowPopout
	v.viewForPane = a.ViewForPane
	v.resetDraftModelSelection = a.ResetDraftModelSelection
	v.syncKeepAwake = a.SyncKeepAwake
	v.drainPopoutToastsFn = a.DrainPopoutToasts
	v.savedSessionDraft = a.SavedSessionDraft
	v.saveSessionDraft = a.SaveSessionDraft
	v.enqueueSessionWindowToast = a.EnqueueSessionWindowToast
	v.ensurePanelScope = func(pw *state.PanelPopoutWindow) *state.WindowScope { return pw.EnsureScope(a) }
	v.ensureSessionScope = func(sw *state.SessionPopoutWindow) *state.WindowScope { return sw.EnsureScope(a) }
	v.attachSessionPopoutFocus = func(sw *state.SessionPopoutWindow, win state.PopoutWindow) {
		attachPopoutFocusRefresh(a, sw, win)
	}
	v.hasBlockingNavModal = func(allowSettings, allowCmdK bool) bool {
		return bridge.HasBlockingNavModal(a, host.Bridge, allowSettings, allowCmdK)
	}
	v.buildWinCaptionButtonsFor = func(hh float32, keyPrefix string, dimmed bool, onMin, onMax, onClose func()) {
		bridge.BuildWindowsCaptionButtonsFor(a, hh, keyPrefix, dimmed, onMin, onMax, onClose)
	}
	v.buildWinCaptionButtonsForLive = func(hh float32, keyPrefix string, dimmedFn func() bool, onMin, onMax, onClose func()) {
		bridge.BuildWindowsCaptionButtonsForLive(a, hh, keyPrefix, dimmedFn, onMin, onMax, onClose)
	}
	v.buildPanelWindowLightbox = func(win *state.WindowScope, paneID string) {
		overlays.BuildPanelWindowLightbox(a, host.Overlays, win, paneID)
	}
	v.buildToastViewportAt = func(topPad float32) {
		overlays.BuildToastViewportAt(a, topPad)
	}
	v.buildEnvironmentToggleForPane = func(cp *state.ChatPane) {
		overlays.BuildEnvironmentToggleForPane(a, host.Overlays, cp)
	}
	v.buildSessionWindowOverlays = func(win *state.WindowScope, ps *state.PaneScope) {
		overlays.BuildSessionWindowOverlays(a, host.Overlays, win, ps)
	}
	return v
}

// BuildPanelWindowView 在独立工具面板弹出窗的根视图作用域内挂载标题栏、主体、浮层与 Toast 视口。
func BuildPanelWindowView(a *state.App, h *Host, pw *state.PanelPopoutWindow) {
	newView(a, h).buildPanelWindowView(pw)
}

// BuildSessionWindowView 在独立会话弹出窗的根视图作用域内挂载标题栏、聊天窗格、浮层与 Toast 视口。
func BuildSessionWindowView(a *state.App, h *Host, sw *state.SessionPopoutWindow) {
	newView(a, h).buildSessionWindowView(sw)
}

func CleanupSessionPanels(a *state.App, h *Host, sessionID string) {
	newView(a, h).cleanupSessionPanels(sessionID)
}

func CloseAllSessionTerminals(a *state.App, h *Host) {
	newView(a, h).closeAllSessionTerminals()
}

func ClosePanelWindow(a *state.App, h *Host, pw *state.PanelPopoutWindow, cleanup bool) {
	newView(a, h).closePanelWindow(pw, cleanup)
}

func CloseSessionWindow(a *state.App, sessionID string) {
	newView(a, nil).closeSessionWindow(sessionID)
}

func DockPanelWindow(a *state.App, h *Host, pw *state.PanelPopoutWindow) {
	newView(a, h).dockPanelWindow(pw)
}

func HasFocusedPopoutWindow(a *state.App) bool {
	return newView(a, nil).hasFocusedPopoutWindow()
}

func IsSessionHighlightedInSidebar(a *state.App, sessionID string) bool {
	return newView(a, nil).isSessionHighlightedInSidebar(sessionID)
}

func IsSessionVisible(a *state.App, sessionID string) bool {
	return newView(a, nil).isSessionVisible(sessionID)
}

func MigrateDraftPanelState(a *state.App, newSessionID string) {
	newView(a, nil).migrateDraftPanelState(newSessionID)
}

func NotifyPopoutWindows(a *state.App) {
	newView(a, nil).notifyPopoutWindows()
}

func OnSessionArchivedOrDeleted(a *state.App, h *Host, sessionID string, deleted bool, wasArchived bool) {
	newView(a, h).onSessionArchivedOrDeleted(sessionID, deleted, wasArchived)
}

func OpenSessionWindow(a *state.App, h *Host, sessionID string) {
	newView(a, h).openSessionWindow(sessionID)
}

func PanelStateForSave(a *state.App, open bool, width float32, tabs []*state.PanelTab, activeID int) state.SavedPanelState {
	return newView(a, nil).panelStateForSave(open, width, tabs, activeID)
}

// PanelStateForSaveWithHost 使用宿主插件面板契约校验并生成待落盘的会话面板快照。
func PanelStateForSaveWithHost(a *state.App, h *Host, open bool, width float32, tabs []*state.PanelTab, activeID int) state.SavedPanelState {
	return newView(a, h).panelStateForSave(open, width, tabs, activeID)
}

// PopoutPanelTab 将指定主窗面板标签脱离为独立弹出窗口。
func PopoutPanelTab(a *state.App, h *Host, tabID int) {
	newView(a, h).popoutPanelTab(tabID)
}

func PushDraftToSessionWindow(a *state.App, sessionID, text string) {
	newView(a, nil).pushDraftToSessionWindow(sessionID, text)
}

// SubmitPopoutComposer 按会话 ID 派发独立会话窗口的斜杠命令展开与消息提交。
func SubmitPopoutComposer(a *state.App, h *Host, sessionID, raw string, later bool, setText func(string)) {
	newView(a, h).submitPopoutComposer(sessionID, raw, later, setText)
}

// SubmitSessionWindowComposer 处理独立会话窗口的斜杠命令展开与消息提交。
func SubmitSessionWindowComposer(a *state.App, h *Host, sw *state.SessionPopoutWindow, raw string, later bool, setText func(string)) {
	newView(a, h).submitSessionWindowComposer(sw, raw, later, setText)
}

func RestoreSessionPanelState(a *state.App, h *Host, sessionID string) {
	newView(a, h).restoreSessionPanelState(sessionID)
}

// RehydrateDeferredPluginPanels 在外部插件异步注册完成后，为指定会话补恢复冷启动阶段暂存的外部插件面板标签。
func RehydrateDeferredPluginPanels(a *state.App, h *Host, sessionID string) bool {
	return newView(a, h).rehydrateDeferredPluginPanels(sessionID)
}

// PreserveSplitPanelOpenState 在双分屏形态下稳定右侧单面板的展开态：
// 进入分屏时只要原会话或新分屏会话任一打开面板就保持展开；分屏内切焦或切换会话时延续切换前的开合态，
// 避免两屏面板开合态不同导致切焦时右侧面板反复开关跳动；保持展开且目标会话无标签时补齐「开始」页。
func PreserveSplitPanelOpenState(a *state.App, prevOpen, enteringSplit bool) {
	if a == nil {
		return
	}
	wantOpen := prevOpen
	if enteringSplit {
		wantOpen = prevOpen || a.Panels.PanelOpen
	}
	a.Panels.PanelOpen = wantOpen
	a.Panels.PanelHeader.Maximized = false
	if !wantOpen {
		return
	}
	if a.ActivePanelTab() == nil {
		a.Panels.NextPanelTabID++
		tab := &state.PanelTab{Id: a.Panels.NextPanelTabID, Kind: state.PanelStart}
		a.Panels.PanelTabs = []*state.PanelTab{tab}
		a.Panels.ActivePanelTabID = tab.Id
	}
}

func SaveCurrentSessionPanelState(a *state.App) {
	newView(a, nil).saveCurrentSessionPanelState()
}

// SaveCurrentSessionPanelStateWithHost 使用宿主插件面板契约保存当前会话的面板标签状态。
func SaveCurrentSessionPanelStateWithHost(a *state.App, h *Host) {
	newView(a, h).saveCurrentSessionPanelState()
}

func SendToSession(a *state.App, h *Host, sessionID, text string) {
	newView(a, h).sendToSession(sessionID, text)
}

func SyncCurrentSessionPanelPersistence(a *state.App) {
	newView(a, nil).syncCurrentSessionPanelPersistence()
}

// SyncCurrentSessionPanelPersistenceWithHost 使用宿主插件面板契约同步并持久化当前会话的面板状态。
func SyncCurrentSessionPanelPersistenceWithHost(a *state.App, h *Host) {
	newView(a, h).syncCurrentSessionPanelPersistence()
}

func SyncSessionWindowDraft(a *state.App, sw *state.SessionPopoutWindow) {
	newView(a, nil).syncSessionWindowDraft(sw)
}

// SyncSessionWindowDraftByID 按会话 ID 标记并同步独立会话窗口草稿回写至共享草稿池与主窗口。
func SyncSessionWindowDraftByID(a *state.App, sessionID string) {
	newView(a, nil).syncSessionWindowDraftByID(sessionID)
}
