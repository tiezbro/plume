// entry.go 定义 windows 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package windows

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	"plume/internal/core/commands"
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
	BuildChatPaneFor                 func(cp *state.ChatPane)
	BuildChatTitleControlFor         func(sessionID string, cp *state.ChatPane)
	BuildComposerFor                 func(cp *state.ChatPane)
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
	BuildSinglePanelTabContent func(tab *state.PanelTab, frozenTermW float32)
	CleanupPanelTab            func(tab *state.PanelTab)
	PanelTabHasGitDialog       func(tab *state.PanelTab) bool
	PanelTabIcon               func(tab *state.PanelTab) *ui.SVG
	PanelTabLabel              func(tab *state.PanelTab, m locales.Messages) string
	PanelTabNeedsCloseConfirm  func(tab *state.PanelTab) bool
	ResetPanelHeaderTransient  func()
}

// PanelPopoutContentHost 封装独立面板弹出窗与会话面板恢复所需的生命周期回调（9 字段）。
type PanelPopoutContentHost struct {
	LoadFilePreview         func(st *state.PreviewPanelState)
	PreparePlanPanel        func(sessionID string, st *state.PlanPanelState)
	PrepareReviewPanel      func(sessionID string, st *state.ReviewPanelState)
	PrepareTracePanel       func(sessionID string)
	PreviewRelPath          func(clean string) string
	RebindFilesPanel        func(st *state.FilesPanelState, cwd string, extra []string, force bool)
	RefreshGitPanel         func(st *state.GitPanelState)
	RefreshPreviewIfChanged func(st *state.PreviewPanelState)
	StartTerminal           func(tab *state.PanelTab)
}

// Host 组合多窗口（独立会话窗、独立面板窗）与会话面板持久化所需的五个正交子契约。
type Host struct {
	WindowChromeHost
	SessionPopoutHost
	SessionTurnHost
	PanelPopoutMetaHost
	PanelPopoutContentHost
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	*state.App
	host *Host
}

// BuildPanelWindowView 在独立工具面板弹出窗的根视图作用域内挂载标题栏、主体、浮层与 Toast 视口。
func BuildPanelWindowView(a *state.App, h *Host, pw *state.PanelPopoutWindow) {
	(&view{App: a, host: h.orEmpty()}).buildPanelWindowView(pw)
}

// BuildSessionWindowView 在独立会话弹出窗的根视图作用域内挂载标题栏、聊天窗格、浮层与 Toast 视口。
func BuildSessionWindowView(a *state.App, h *Host, sw *state.SessionPopoutWindow) {
	(&view{App: a, host: h.orEmpty()}).buildSessionWindowView(sw)
}

func CleanupSessionPanels(a *state.App, h *Host, sessionID string) {
	(&view{App: a, host: h.orEmpty()}).cleanupSessionPanels(sessionID)
}

func CloseAllSessionTerminals(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).closeAllSessionTerminals()
}

func ClosePanelWindow(a *state.App, h *Host, pw *state.PanelPopoutWindow, cleanup bool) {
	(&view{App: a, host: h.orEmpty()}).closePanelWindow(pw, cleanup)
}

func CloseSessionWindow(a *state.App, sessionID string) {
	(&view{App: a}).closeSessionWindow(sessionID)
}

func DockPanelWindow(a *state.App, h *Host, pw *state.PanelPopoutWindow) {
	(&view{App: a, host: h.orEmpty()}).dockPanelWindow(pw)
}

func HasFocusedPopoutWindow(a *state.App) bool {
	return (&view{App: a}).hasFocusedPopoutWindow()
}

func IsSessionHighlightedInSidebar(a *state.App, sessionID string) bool {
	return (&view{App: a}).isSessionHighlightedInSidebar(sessionID)
}

func IsSessionVisible(a *state.App, sessionID string) bool {
	return (&view{App: a}).isSessionVisible(sessionID)
}

func MigrateDraftPanelState(a *state.App, newSessionID string) {
	(&view{App: a}).migrateDraftPanelState(newSessionID)
}

func NotifyPopoutWindows(a *state.App) {
	(&view{App: a}).notifyPopoutWindows()
}

func OnSessionArchivedOrDeleted(a *state.App, h *Host, sessionID string, deleted bool, wasArchived bool) {
	(&view{App: a, host: h.orEmpty()}).onSessionArchivedOrDeleted(sessionID, deleted, wasArchived)
}

func OpenSessionWindow(a *state.App, h *Host, sessionID string) {
	(&view{App: a, host: h.orEmpty()}).openSessionWindow(sessionID)
}

func PanelStateForSave(a *state.App, open bool, width float32, tabs []*state.PanelTab, activeID int) state.SavedPanelState {
	return (&view{App: a}).panelStateForSave(open, width, tabs, activeID)
}

// PopoutPanelTab 将指定主窗面板标签脱离为独立弹出窗口。
func PopoutPanelTab(a *state.App, h *Host, tabID int) {
	(&view{App: a, host: h.orEmpty()}).popoutPanelTab(tabID)
}

func PushDraftToSessionWindow(a *state.App, sessionID, text string) {
	(&view{App: a}).pushDraftToSessionWindow(sessionID, text)
}

// SubmitPopoutComposer 按会话 ID 派发独立会话窗口的斜杠命令展开与消息提交。
func SubmitPopoutComposer(a *state.App, h *Host, sessionID, raw string, later bool, setText func(string)) {
	(&view{App: a, host: h.orEmpty()}).submitPopoutComposer(sessionID, raw, later, setText)
}

// SubmitSessionWindowComposer 处理独立会话窗口的斜杠命令展开与消息提交。
func SubmitSessionWindowComposer(a *state.App, h *Host, sw *state.SessionPopoutWindow, raw string, later bool, setText func(string)) {
	(&view{App: a, host: h.orEmpty()}).submitSessionWindowComposer(sw, raw, later, setText)
}

func RestoreSessionPanelState(a *state.App, h *Host, sessionID string) {
	(&view{App: a, host: h.orEmpty()}).restoreSessionPanelState(sessionID)
}

// RehydrateDeferredPluginPanels 在外部插件异步注册完成后，为指定会话补恢复冷启动阶段暂存的外部插件面板标签。
func RehydrateDeferredPluginPanels(a *state.App, h *Host, sessionID string) bool {
	return (&view{App: a, host: h.orEmpty()}).rehydrateDeferredPluginPanels(sessionID)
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
	(&view{App: a}).saveCurrentSessionPanelState()
}

func SendToSession(a *state.App, h *Host, sessionID, text string) {
	(&view{App: a, host: h.orEmpty()}).sendToSession(sessionID, text)
}

func SyncCurrentSessionPanelPersistence(a *state.App) {
	(&view{App: a}).syncCurrentSessionPanelPersistence()
}

func SyncSessionWindowDraft(a *state.App, sw *state.SessionPopoutWindow) {
	(&view{App: a}).syncSessionWindowDraft(sw)
}

// SyncSessionWindowDraftByID 按会话 ID 标记并同步独立会话窗口草稿回写至共享草稿池与主窗口。
func SyncSessionWindowDraftByID(a *state.App, sessionID string) {
	(&view{App: a}).syncSessionWindowDraftByID(sessionID)
}
