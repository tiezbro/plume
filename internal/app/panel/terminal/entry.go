// entry.go 定义 terminal 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package terminal

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/project"
)

// Host 定义终端面板所需的最小跨大域回调契约。
type Host struct {
	ClosePanelWindow      func(pw *state.PanelPopoutWindow, cleanup bool)
	FocusPreviewPanel     func()
	ForceClosePanelTab    func(id int)
	HasBlockingNavModal   func(allowSettings, allowCmdK bool) bool
	NewTerminalTab        func() *state.PanelTab
	OpenFilePreviewAtLine func(filePath string, line int)
	OpenURL               func(rawURL, sessionID string, forceExternal bool) error
	RunInTerminal         func(req stateplugins.TerminalRunReq) (bool, error)
	ToggleSidebarClean    func()
	ToggleTerminalPanel   func()
	WindowSyncer          state.PanelWindowSyncer
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                 *state.Runtime
	signals            *kit.UISignals
	prefs              *state.Preferences
	panels             *state.PanelHostState
	hostBridge         *state.HostBridgeState
	sidebarResizer     *kit.EdgeResizerState
	mainWin            *state.WindowScope
	host               *Host
	currentID          func() string
	currentWindow      func() *state.WindowScope
	currentSessionCWD  func() string
	sessionCWD         func(string) string
	projectForSession  func(string) *project.Project
	activePanelTab     func() *state.PanelTab
	closePanelAddMenu  func()
	dropActiveStartTab func()
	openLocalPath      func(string)
	openSettings       func(state.SettingsSectionID)
	pushToast          func(ui.Toast)
	resolvedCodeFont   func() string
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	return &view{
		rt:                 a.RT,
		signals:            &a.Signals,
		prefs:              &a.Prefs,
		panels:             &a.Panels,
		hostBridge:         &a.Host,
		sidebarResizer:     &a.SidebarResizer,
		mainWin:            a.MainWindow(),
		host:               h.orEmpty(),
		currentID:          func() string { return a.CurrentID },
		currentWindow:      a.CurrentWindow,
		currentSessionCWD:  a.CurrentSessionCWD,
		sessionCWD:         a.SessionCWD,
		projectForSession:  a.ProjectForSession,
		activePanelTab:     a.ActivePanelTab,
		closePanelAddMenu:  a.ClosePanelAddMenu,
		dropActiveStartTab: a.DropActiveStartTab,
		openLocalPath:      a.OpenLocalPath,
		openSettings:       a.OpenSettings,
		pushToast:          a.PushToast,
		resolvedCodeFont:   a.ResolvedCodeFont,
	}
}

// BuildTerminalCloseConfirmDialog 在主窗口挂载运行中终端关闭二次确认弹窗。
func BuildTerminalCloseConfirmDialog(a *state.App, h *Host) {
	BuildTerminalCloseConfirmDialogFor(a, h, a.MainWindow())
}

// BuildTerminalCloseConfirmDialogFor 在指定窗口作用域挂载运行中终端关闭二次确认弹窗。
func BuildTerminalCloseConfirmDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildTerminalCloseConfirmDialog(win)
}

func BuildTerminalPane(a *state.App, h *Host, tab *state.PanelTab, frozenW float32) {
	newView(a, h).buildTerminalPane(tab, func() float32 { return frozenW })
}

// BuildTerminalPaneLive 渲染支持响应式冻结宽度的终端窗格，供右侧分屏面板拖拽/滑行期间零重建更新。
func BuildTerminalPaneLive(a *state.App, h *Host, tab *state.PanelTab, frozenW func() float32) {
	if frozenW == nil {
		frozenW = func() float32 { return 0 }
	}
	newView(a, h).buildTerminalPane(tab, frozenW)
}

// BuildTerminalRenameDialog 在主窗口挂载终端标签页重命名弹窗。
func BuildTerminalRenameDialog(a *state.App, h *Host) {
	BuildTerminalRenameDialogFor(a, h, a.MainWindow())
}

// BuildTerminalRenameDialogFor 在指定窗口作用域挂载终端标签页重命名弹窗。
func BuildTerminalRenameDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildTerminalRenameDialog(win)
}

func CommitTerminalRename(a *state.App, h *Host) {
	newView(a, h).commitTerminalRename()
}

func HandleTerminalOpenLink(a *state.App, h *Host, tab *state.PanelTab, raw string) bool {
	return newView(a, h).handleTerminalOpenLink(tab, raw)
}

func OpenTerminalRenameDialog(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).openTerminalRenameDialog(tab)
}

func OpenTerminalSearch(a *state.App, tab *state.PanelTab) {
	newView(a, nil).openTerminalSearch(tab)
}

func PanelTabNeedsCloseConfirm(a *state.App, tab *state.PanelTab) bool {
	return newView(a, nil).panelTabNeedsCloseConfirm(tab)
}

func ResolveTerminalFileLink(a *state.App, tab *state.PanelTab, raw string) (string, int, bool) {
	return newView(a, nil).resolveTerminalFileLink(tab, raw)
}

func RestartTerminalTab(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).restartTerminalTab(tab)
}

func RunCommandInTerminal(a *state.App, h *Host, raw string) {
	newView(a, h).runCommandInTerminal(raw)
}

func StartTerminal(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).startTerminal(tab)
}

func StopTerminal(a *state.App, tab *state.PanelTab) {
	newView(a, nil).stopTerminal(tab)
}

// NewTerminalExecutor 创建实现 bgjobs.TerminalExecutor 纯 Go 契约的会话终端执行器。
func NewTerminalExecutor(a *state.App, h *Host) *Executor {
	return NewExecutor(a, h)
}
