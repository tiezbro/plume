// entry.go 定义 terminal 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package terminal

import (
	"plume/internal/app/state"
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
	*state.App
	host *Host
}

func BuildTerminalCloseConfirmDialog(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildTerminalCloseConfirmDialog()
}

func BuildTerminalPane(a *state.App, h *Host, tab *state.PanelTab, frozenW float32) {
	(&view{App: a, host: h.orEmpty()}).buildTerminalPane(tab, func() float32 { return frozenW })
}

// BuildTerminalPaneLive 渲染支持响应式冻结宽度的终端窗格，供右侧分屏面板拖拽/滑行期间零重建更新。
func BuildTerminalPaneLive(a *state.App, h *Host, tab *state.PanelTab, frozenW func() float32) {
	if frozenW == nil {
		frozenW = func() float32 { return 0 }
	}
	(&view{App: a, host: h.orEmpty()}).buildTerminalPane(tab, frozenW)
}

func BuildTerminalRenameDialog(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildTerminalRenameDialog()
}

func CommitTerminalRename(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).commitTerminalRename()
}

func HandleTerminalOpenLink(a *state.App, h *Host, tab *state.PanelTab, raw string) bool {
	return (&view{App: a, host: h.orEmpty()}).handleTerminalOpenLink(tab, raw)
}

func OpenTerminalRenameDialog(a *state.App, h *Host, tab *state.PanelTab) {
	(&view{App: a, host: h.orEmpty()}).openTerminalRenameDialog(tab)
}

func OpenTerminalSearch(a *state.App, tab *state.PanelTab) {
	(&view{App: a}).openTerminalSearch(tab)
}

func PanelTabNeedsCloseConfirm(a *state.App, tab *state.PanelTab) bool {
	return (&view{App: a}).panelTabNeedsCloseConfirm(tab)
}

func ResolveTerminalFileLink(a *state.App, tab *state.PanelTab, raw string) (string, int, bool) {
	return (&view{App: a}).resolveTerminalFileLink(tab, raw)
}

func RestartTerminalTab(a *state.App, h *Host, tab *state.PanelTab) {
	(&view{App: a, host: h.orEmpty()}).restartTerminalTab(tab)
}

func RunCommandInTerminal(a *state.App, h *Host, raw string) {
	(&view{App: a, host: h.orEmpty()}).runCommandInTerminal(raw)
}

func StartTerminal(a *state.App, h *Host, tab *state.PanelTab) {
	(&view{App: a, host: h.orEmpty()}).startTerminal(tab)
}

func StopTerminal(a *state.App, tab *state.PanelTab) {
	(&view{App: a}).stopTerminal(tab)
}

// NewTerminalExecutor 创建实现 bgjobs.TerminalExecutor 纯 Go 契约的会话终端执行器。
func NewTerminalExecutor(a *state.App, h *Host) *Executor {
	return NewExecutor(a, h)
}
