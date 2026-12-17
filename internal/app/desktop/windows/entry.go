// entry.go 定义 windows 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package windows

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/session"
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
	) bool
	TogglePlanModeFor func(sessionID string)
}

// PanelPopoutMetaHost 封装独立面板弹出窗与面板控制器协同所需的纯身份窄回调契约（13 字段）。
type PanelPopoutMetaHost struct {
	DetachPanelTab             func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool)
	DockPanelTab               func(tabID int, targetScope statewf.PanelOwnerKey) (statewf.PanelTabRef, bool)
	ClosePanelTab              func(tabID int, force bool)
	DeleteSessionPanels        func(sessionID string)
	CloseAllPanels             func()
	BindPopoutWebViewFactory   func(tabID int, newWV func(mygo.WebViewOptions) (*mygo.WebView, error))
	RefreshPreviewTab          func(tabID int)
	BuildSinglePanelTabContent func(win *state.WindowScope, ref statewf.PanelTabRef, frozenTermW float32)
	PanelTabLabel              func(ref statewf.PanelTabRef, m locales.Messages) string
	PanelTabIcon               func(ref statewf.PanelTabRef) *ui.SVG
	PanelTabMeta               func(tabID int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool)
	PanelTabNeedsCloseConfirm  func(tabID int) bool
	PanelTabHasGitDialog       func(tabID int) bool
	ClosePanelAddMenu          func()
}

// PluginSlotsHost 封装独立窗口对插件扩展槽位的显式回调契约（6 字段）。
type PluginSlotsHost struct {
	PluginPanelSpecs           func(locales.Messages) []stateplugins.PluginPanelSpec
	HasPluginPanelKind         func(kind string) bool
	HandlePluginGlobalShortcut func(activeSessionID string) bool
	BuildPluginPanelOverlays   func(locales.Messages)
	BuildSessionToolbar        func(sessionID string) bool
	ExecutePluginSlashCommand  func(sessionID, name, args string) bool
}

// Host 组合独立会话窗与独立面板窗所需的正交子契约、插件槽位与独立面板窗运行表。
type Host struct {
	WindowChromeHost
	SessionPopoutHost
	SessionTurnHost
	PanelPopoutMetaHost
	PluginSlotsHost

	// 主线程独占的独立面板弹出窗运行表与自增窗口序号（零互斥锁）。
	panelWindows   []*PanelPopoutWindow
	nextPanelWinID int
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	ready            bool
	rt               *state.Runtime
	signals          *kit.UISignals
	prefs            *state.Preferences
	appHost          *state.HostBridgeState
	agentRuntime     *state.AgentRuntimeState
	sessionList      *state.SessionListState
	discardDraftView func(func(*state.SessionView)) bool

	currentID                  func() string
	viewByID                   func(string) *state.SessionView
	hasFocusedPopoutAtomic     func() bool
	mainWindow                 func() *state.WindowScope
	windowByID                 func(string) *state.WindowScope
	disposeWindow              func(string)
	disposeWindowIf            func(string, *state.WindowScope)
	setPopoutWindowFocused     func(any, bool)
	closeSettings              func()
	findSession                func(string) (session.Summary, bool)
	activeSessionID            func() string
	mountPendingToastConsumer  func(*ui.Context, any, *[]ui.Toast, func() bool)
	reduceMotion               func() bool
	watchReduceMotion          func() bool
	mainDraftPane              func(string) *state.ChatPane
	savePaneDraft              func(*state.ChatPane)
	restorePaneDraft           func(*state.ChatPane)
	bindWindowPopout           func(*state.SessionPopoutWindow)
	bindPopoutWindowAppearance func(ui.Reader[theme.Palette])
	viewForPane                func(*state.ChatPane) *state.SessionView
	resetDraftModelSelection   func()
	syncKeepAwake              func()
	enqueueToast               func(ui.Toast)
	drainPopoutToastsFn        func(any, *[]ui.Toast)
	toastCountsRef             func() *map[string]int
	toastCountGenRef           func() *map[string]int
	savedSessionDraft          func(string) state.SessionDraft
	saveSessionDraft           func(string, state.SessionDraft)
	enqueueSessionWindowToast  func(*state.SessionPopoutWindow, ui.Toast)
	sessionWindowsRef          func() *map[string]*state.SessionPopoutWindow
	extraVisibilitySlot        func() *func(sessionID string) bool

	ensurePanelScope              func(*PanelPopoutWindow) *state.WindowScope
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
	v.agentRuntime = &a.AgentRuntime
	v.sessionList = &a.SessionList
	v.discardDraftView = a.DiscardDraftView
	v.currentID = func() string { return a.CurrentID }
	v.viewByID = func(id string) *state.SessionView { return a.Views[id] }
	v.hasFocusedPopoutAtomic = a.HasFocusedPopoutAtomic
	v.mainWindow = a.MainWindow
	v.windowByID = a.Window
	v.disposeWindow = a.DisposeWindow
	v.disposeWindowIf = a.DisposeWindowIf
	v.setPopoutWindowFocused = a.SetPopoutWindowFocused
	v.closeSettings = a.CloseSettings
	v.findSession = a.FindSession
	v.activeSessionID = a.ActiveSessionID
	v.mountPendingToastConsumer = a.MountPendingToastConsumer
	v.reduceMotion = a.ReduceMotion
	v.watchReduceMotion = a.WatchReduceMotion
	v.mainDraftPane = a.MainDraftPane
	v.savePaneDraft = a.SavePaneDraft
	v.restorePaneDraft = a.RestorePaneDraft
	v.bindWindowPopout = a.BindWindowPopout
	v.bindPopoutWindowAppearance = a.BindPopoutWindowAppearance
	v.viewForPane = a.ViewForPane
	v.resetDraftModelSelection = a.ResetDraftModelSelection
	v.syncKeepAwake = a.SyncKeepAwake
	v.enqueueToast = a.EnqueueToast
	v.drainPopoutToastsFn = a.DrainPopoutToasts
	v.toastCountsRef = func() *map[string]int { return &a.ToastCounts }
	v.toastCountGenRef = func() *map[string]int { return &a.ToastCountGen }
	v.savedSessionDraft = a.SavedSessionDraft
	v.saveSessionDraft = a.SaveSessionDraft
	v.enqueueSessionWindowToast = a.EnqueueSessionWindowToast
	v.sessionWindowsRef = func() *map[string]*state.SessionPopoutWindow { return sessionWindowsMap(a) }
	v.extraVisibilitySlot = func() *func(sessionID string) bool { return extraSessionVisibilityCheckSlot(a) }
	v.ensurePanelScope = func(pw *PanelPopoutWindow) *state.WindowScope { return pw.EnsureScope(a) }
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
func BuildPanelWindowView(a *state.App, h *Host, pw *PanelPopoutWindow) {
	newView(a, h).buildPanelWindowView(pw)
}

// BuildSessionWindowView 在独立会话弹出窗的根视图作用域内挂载标题栏、聊天窗格、浮层与 Toast 视口。
func BuildSessionWindowView(a *state.App, h *Host, sw *state.SessionPopoutWindow) {
	newView(a, h).buildSessionWindowView(sw)
}

// CloseAllSessionTerminals 关闭全部独立会话窗与独立面板弹出窗，并通知宿主释放全部面板资源。
func CloseAllSessionTerminals(a *state.App, h *Host) {
	newView(a, h).closeAllSessionTerminals()
}

// ClosePanelWindow 关闭指定独立面板弹出窗并清理其窗口作用域与浮层，按 disposeTab 决定是否释放面板标签。
func ClosePanelWindow(a *state.App, h *Host, pw *PanelPopoutWindow, disposeTab bool) {
	newView(a, h).closePanelWindow(pw, disposeTab)
}

// ClosePanelWindowByTabID 按面板标签 ID 查找并关闭对应独立面板弹出窗，按 disposeTab 决定是否释放面板标签。
func ClosePanelWindowByTabID(a *state.App, h *Host, tabID int, disposeTab bool) {
	if pw := FindPanelWindowByTabID(h, tabID); pw != nil {
		ClosePanelWindow(a, h, pw, disposeTab)
	}
}

// CloseSessionWindow 关闭指定会话对应的独立会话弹出窗并同步未保存草稿与待展示 Toast。
func CloseSessionWindow(a *state.App, sessionID string) {
	newView(a, nil).closeSessionWindow(sessionID)
}

// DockPanelWindow 将独立面板弹出窗平滑停靠回主窗口面板区，保持原标签身份与活状态零中断。
func DockPanelWindow(a *state.App, h *Host, pw *PanelPopoutWindow) {
	newView(a, h).dockPanelWindow(pw)
}

// FindPanelWindowByTabID 按面板标签 ID 查找当前未关闭的独立面板弹出窗，未命中返回 nil。
func FindPanelWindowByTabID(h *Host, tabID int) *PanelPopoutWindow {
	if h == nil || tabID <= 0 {
		return nil
	}
	for _, pw := range h.panelWindows {
		if pw != nil && !pw.Closing && pw.TabRef.ID == tabID {
			return pw
		}
	}
	return nil
}

// FocusPanelWindowByTabID 聚焦指定标签 ID 对应的独立面板弹出窗，命中并聚焦成功时返回 true。
func FocusPanelWindowByTabID(h *Host, tabID int) bool {
	pw := FindPanelWindowByTabID(h, tabID)
	if pw == nil || pw.Win == nil {
		return false
	}
	pw.Win.Focus()
	return true
}

// HasFocusedPopoutWindow 通过原子态跨线程安全判定当前是否存在获焦的独立会话窗或独立面板窗。
func HasFocusedPopoutWindow(a *state.App) bool {
	return newView(a, nil).hasFocusedPopoutWindow()
}

// IsSessionHighlightedInSidebar 判断指定会话在侧栏中是否应保持高亮状态。
func IsSessionHighlightedInSidebar(a *state.App, sessionID string) bool {
	return newView(a, nil).isSessionHighlightedInSidebar(sessionID)
}

// IsSessionVisible 判断指定会话当前是否在主窗口、独立会话窗或附加可见检查钩子中可见。
func IsSessionVisible(a *state.App, sessionID string) bool {
	return newView(a, nil).isSessionVisible(sessionID)
}

// NotifyPopoutWindows 通知全部独立会话弹出窗刷新重绘。
func NotifyPopoutWindows(a *state.App) {
	newView(a, nil).notifyPopoutWindows()
}

// NotifyPopoutWindowsWithHost 同时通知全部独立会话弹出窗与 Host 登记的独立面板弹出窗刷新重绘。
func NotifyPopoutWindowsWithHost(a *state.App, h *Host) {
	newView(a, h).notifyPopoutWindows()
}

// OnSessionArchivedOrDeleted 在会话归档或删除时关闭对应独立会话窗，删除时同步关闭所属面板窗并通知控制器清理面板。
func OnSessionArchivedOrDeleted(a *state.App, h *Host, sessionID string, deleted bool, wasArchived bool) {
	newView(a, h).onSessionArchivedOrDeleted(sessionID, deleted, wasArchived)
}

// OpenSessionWindow 在独立新窗口中打开指定会话；若已打开则直接聚焦该窗口。
func OpenSessionWindow(a *state.App, h *Host, sessionID string) {
	newView(a, h).openSessionWindow(sessionID)
}

// PopoutPanelTab 将指定主窗面板标签脱离为独立面板弹出窗口。
func PopoutPanelTab(a *state.App, h *Host, tabID int) {
	newView(a, h).popoutPanelTab(tabID)
}

// PopoutPanelWindows 返回当前登记的独立面板弹出窗口切片副本。
func PopoutPanelWindows(h *Host) []*PanelPopoutWindow {
	if h == nil || len(h.panelWindows) == 0 {
		return nil
	}
	out := make([]*PanelPopoutWindow, len(h.panelWindows))
	copy(out, h.panelWindows)
	return out
}

// PopoutTabRefs 返回当前未关闭独立面板弹出窗持有的全部纯身份标签引用副本。
func PopoutTabRefs(h *Host) []statewf.PanelTabRef {
	if h == nil || len(h.panelWindows) == 0 {
		return nil
	}
	out := make([]statewf.PanelTabRef, 0, len(h.panelWindows))
	for _, pw := range h.panelWindows {
		if pw != nil && !pw.Closing && pw.TabRef.Valid() {
			out = append(out, pw.TabRef)
		}
	}
	return out
}

// PushDraftToSessionWindow 将主窗口对当前会话草稿的变更同步至打开中的独立会话窗。
func PushDraftToSessionWindow(a *state.App, sessionID, text string) {
	newView(a, nil).pushDraftToSessionWindow(sessionID, text)
}

// PushToastToFocusedPanelWindow 若当前存在获焦的未关闭独立面板弹出窗，将提示入队至该窗并返回 true。
func PushToastToFocusedPanelWindow(a *state.App, h *Host, t ui.Toast) bool {
	return newView(a, h).pushToastToFocusedPanelWindow(t)
}

// SendToSession 向指定会话视图直接发送纯文本消息。
func SendToSession(a *state.App, h *Host, sessionID, text string) {
	newView(a, h).sendToSession(sessionID, text)
}

// SubmitPopoutComposer 按会话 ID 派发独立会话窗口的斜杠命令展开与消息提交。
func SubmitPopoutComposer(a *state.App, h *Host, sessionID, raw string, later bool, setText func(string)) {
	newView(a, h).submitPopoutComposer(sessionID, raw, later, setText)
}

// SubmitSessionWindowComposer 处理独立会话窗口的斜杠命令展开与消息提交。
func SubmitSessionWindowComposer(a *state.App, h *Host, sw *state.SessionPopoutWindow, raw string, later bool, setText func(string)) {
	newView(a, h).submitSessionWindowComposer(sw, raw, later, setText)
}

// SyncSessionWindowDraft 将指定独立会话窗的草稿编辑回写至共享草稿池与主窗口。
func SyncSessionWindowDraft(a *state.App, sw *state.SessionPopoutWindow) {
	newView(a, nil).syncSessionWindowDraft(sw)
}

// SyncSessionWindowDraftByID 按会话 ID 标记并同步独立会话窗口草稿回写至共享草稿池与主窗口。
func SyncSessionWindowDraftByID(a *state.App, sessionID string) {
	newView(a, nil).syncSessionWindowDraftByID(sessionID)
}

// UpdatePopoutSessionOwner 在草稿转正或会话过户时原地更新归属 oldSessionID 的独立面板弹出窗标签归属。
func UpdatePopoutSessionOwner(h *Host, oldSessionID, newSessionID string) {
	if h == nil {
		return
	}
	oldID := strings.TrimSpace(oldSessionID)
	newID := strings.TrimSpace(newSessionID)
	if oldID == newID {
		return
	}
	for _, pw := range h.panelWindows {
		if pw != nil && strings.TrimSpace(pw.TabRef.Owner.SessionID) == oldID {
			pw.TabRef = pw.TabRef.WithSession(newID)
		}
	}
}
