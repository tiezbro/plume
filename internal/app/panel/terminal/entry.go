// Package terminal 实现 Plume 右侧内嵌 PTY 终端面板，按 TabRef.ID 自治持有私有运行态与 statewf.LeafPanel 生命周期，
// 并提供并发安全的托管终端命令执行器（bgjobs.TerminalExecutor）。
//
// entry.go 定义 terminal 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package terminal

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// Host 定义终端面板所需的最小跨大域回调契约，并私有持有按 tabID 索引的终端运行态表（主线程独占，零锁）。
type Host struct {
	NewTerminal           TerminalFactory
	ForceClosePanelTab    func(tabID int)
	ClosePanelAddMenu     func()
	NotifyPopoutWindows   func()
	OnPersistNeeded       func(tabID int)
	IsDraggingResizer     func() bool
	LastPanelBodyWidth    func() float32
	EnsureTerminalTab     func(sessionID, dir string, activate bool) (statewf.PanelTabRef, bool)
	ActiveTerminalTabID   func() int
	SessionTerminalTabIDs func(sessionID string) []int
	RevealTab             func(sessionID string, tabID int)
	CloseTab              func(sessionID string, tabID int)
	HasBlockingNavModal   func(allowSettings, allowCmdK bool) bool
	FocusPreviewPanel     func()
	OpenFilePreviewAtLine func(filePath string, line int)
	OpenURL               func(rawURL, sessionID string, forceExternal bool) error
	RunInTerminal         func(req stateplugins.TerminalRunReq) (bool, error)
	ToggleSidebarClean    func()
	ToggleTerminalPanel   func()

	tabs           map[int]*TabState
	nextNum        int
	nextLocalTabID int
	disposeHooks   []func(tabID int)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                *state.Runtime
	signals           *kit.UISignals
	prefs             *state.Preferences
	hostBridge        *state.HostBridgeState
	sidebarResizer    *kit.EdgeResizerState
	mainWin           *state.WindowScope
	host              *Host
	currentID         func() string
	currentWindow     func() *state.WindowScope
	currentSessionCWD func() string
	sessionCWD        func(string) string
	projectForSession func(string) *project.Project
	openLocalPath     func(string)
	openSettings      func(state.SettingsSectionID)
	pushToast         func(ui.Toast)
	resolvedCodeFont  func() string
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{
			host:              h.orEmpty(),
			currentID:         func() string { return "" },
			currentWindow:     func() *state.WindowScope { return nil },
			currentSessionCWD: func() string { return "" },
			sessionCWD:        func(string) string { return "" },
			projectForSession: func(string) *project.Project { return nil },
			openLocalPath:     func(string) {},
			openSettings:      func(state.SettingsSectionID) {},
			pushToast:         func(ui.Toast) {},
			resolvedCodeFont:  func() string { return "" },
		}
	}
	return &view{
		rt:                a.RT,
		signals:           &a.Signals,
		prefs:             &a.Prefs,
		hostBridge:        &a.Host,
		sidebarResizer:    &a.SidebarResizer,
		mainWin:           a.MainWindow(),
		host:              h.orEmpty(),
		currentID:         func() string { return a.CurrentID },
		currentWindow:     a.CurrentWindow,
		currentSessionCWD: a.CurrentSessionCWD,
		sessionCWD:        a.SessionCWD,
		projectForSession: a.ProjectForSession,
		openLocalPath:     a.OpenLocalPath,
		openSettings:      a.OpenSettings,
		pushToast:         a.PushToast,
		resolvedCodeFont:  a.ResolvedCodeFont,
	}
}

// BuildTerminalPane 渲染指定身份引用的终端窗格，frozenW 用于分屏拖拽期间冻结终端视口宽度。
func BuildTerminalPane(a *state.App, h *Host, ref statewf.PanelTabRef, frozenW float32) {
	newView(a, h).buildTerminalPane(ref, func() float32 { return frozenW })
}

// BuildTerminalPaneLive 渲染支持响应式冻结宽度的终端窗格，供右侧分屏面板拖拽/滑行期间零重建更新。
func BuildTerminalPaneLive(a *state.App, h *Host, ref statewf.PanelTabRef, frozenW func() float32) {
	if frozenW == nil {
		frozenW = func() float32 { return 0 }
	}
	newView(a, h).buildTerminalPane(ref, frozenW)
}

// StartTab 为指定面板标签引用初始化私有终端运行态并启动 PTY 进程。
func StartTab(a *state.App, h *Host, ref statewf.PanelTabRef, dir string) {
	newView(a, h).startTab(ref, dir)
}

// StopTab 停止指定标签 ID 对应的活终端 PTY 进程（保留标签元信息，如需彻底销毁请调用 Leaf.Dispose）。
func StopTab(a *state.App, h *Host, tabID int) {
	if st := h.tab(tabID); st != nil {
		newView(a, h).stopTerminal(st)
	}
}

// RestartTab 重启指定标签 ID 对应的终端 PTY 并在启动后延迟聚焦终端视图。
func RestartTab(a *state.App, h *Host, tabID int) {
	if st := h.tab(tabID); st != nil {
		newView(a, h).restartTerminalTab(st)
	}
}

// TabDisplayLabel 返回指定终端标签的展示标题（自定义标题优先，运行中附加前台进程名）。
func TabDisplayLabel(h *Host, tabID int, m locales.Messages) string {
	return tabDisplayLabelForState(h.tab(tabID), m)
}

// TabTooltip 返回指定终端标签的悬停提示文本（底层终端当前 OSC 标题）。
func TabTooltip(h *Host, tabID int) string {
	st := h.tab(tabID)
	if st == nil {
		return ""
	}
	return strings.TrimSpace(st.Title)
}

// TabHandle 返回指定终端标签视图的元素句柄指针；标签不存在时返回 nil。
func TabHandle(h *Host, tabID int) *ui.Element {
	st := h.tab(tabID)
	if st == nil {
		return nil
	}
	return &st.Handle
}

// HasLiveTerminal 报告指定终端标签是否持有仍在运行中的活 PTY 实例。
func HasLiveTerminal(h *Host, tabID int) bool {
	return isLiveTab(h.tab(tabID))
}

// PasteExternalDropPaths 将外部拖入路径按当前终端 Shell 类型安全转义后粘贴至指定活终端（不自动回车）。
func PasteExternalDropPaths(h *Host, tabID int, paths []string) bool {
	st := h.tab(tabID)
	if !isLiveTab(st) || len(paths) == 0 {
		return false
	}
	quoted := QuotePathsForShellKind(paths, detectShellKindForState(st))
	if quoted == "" {
		return false
	}
	st.Term.Paste(quoted)
	return true
}

// FocusTab 在终端 PTY 存活时延迟聚焦该标签的终端视图；无活终端时返回 false。
func FocusTab(a *state.App, h *Host, tabID int) bool {
	st := h.tab(tabID)
	if st == nil || st.Term == nil {
		return false
	}
	newView(a, h).focusElementDeferred(&st.Handle)
	return true
}

// ConsumesEscape 报告指定终端标签内是否有终端视图或查找输入框优先消费 Escape 键。
func ConsumesEscape(h *Host, tabID int) bool {
	st := h.tab(tabID)
	if st == nil {
		return false
	}
	return isElementFocused(st.Handle) || (st.SearchOpen && isElementFocused(st.SearchHandle))
}

// NeedsCloseConfirm 报告关闭指定终端标签前是否因存在运行中前台进程而需要二次确认。
func NeedsCloseConfirm(a *state.App, h *Host, tabID int) bool {
	return newView(a, h).tabNeedsCloseConfirm(h.tab(tabID))
}

// OpenRenameDialog 打开指定终端标签的重命名弹窗。
func OpenRenameDialog(a *state.App, h *Host, tabID int) {
	newView(a, h).openTerminalRenameDialog(h.tab(tabID))
}

// OpenSearch 打开并聚焦指定终端标签的内置查找条。
func OpenSearch(a *state.App, h *Host, tabID int) {
	newView(a, h).openTerminalSearch(h.tab(tabID))
}

// UpdateTabOwner 原地更新指定终端标签的逻辑归属键（供草稿过户与跨窗 Detach/Dock 使用）。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	if st := h.tab(tabID); st != nil {
		st.Owner = owner.Normalized()
	}
}

// OpenInDir 在指定目录中打开终端：优先复用当前会话活跃或存活终端并按 Shell 方言发送 cd，否则新开该目录终端。
func OpenInDir(a *state.App, h *Host, dir string) {
	newView(a, h).openInDir(dir)
}

// RunCommandInTerminal 在当前会话的终端标签中清理并执行一段 shell 命令（支持插件拦截与自动复用/新建）。
func RunCommandInTerminal(a *state.App, h *Host, raw string) {
	newView(a, h).runCommandInTerminal(raw)
}

// BuildTerminalCloseConfirmDialog 在主窗口挂载运行中终端关闭二次确认弹窗。
func BuildTerminalCloseConfirmDialog(a *state.App, h *Host) {
	BuildTerminalCloseConfirmDialogFor(a, h, a.MainWindow())
}

// BuildTerminalCloseConfirmDialogFor 在指定窗口作用域挂载运行中终端关闭二次确认弹窗。
func BuildTerminalCloseConfirmDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildTerminalCloseConfirmDialog(win)
}

// BuildTerminalRenameDialog 在主窗口挂载终端标签页重命名弹窗。
func BuildTerminalRenameDialog(a *state.App, h *Host) {
	BuildTerminalRenameDialogFor(a, h, a.MainWindow())
}

// BuildTerminalRenameDialogFor 在指定窗口作用域挂载终端标签页重命名弹窗。
func BuildTerminalRenameDialogFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildTerminalRenameDialog(win)
}

// CommitTerminalRename 提交主窗口中当前打开的终端重命名弹窗并持久化。
func CommitTerminalRename(a *state.App, h *Host) {
	newView(a, h).commitTerminalRename()
}

// HandleTerminalOpenLink 响应指定终端标签内的 URL 或本地文件路径点击事件。
func HandleTerminalOpenLink(a *state.App, h *Host, tabID int, raw string) bool {
	return newView(a, h).handleTerminalOpenLinkState(h.tab(tabID), raw)
}

// ResolveTerminalFileLink 将终端内点击的文件路径（含可选行号）解析为工作区内安全的绝对文件路径与行号。
func ResolveTerminalFileLink(a *state.App, h *Host, tabID int, raw string) (string, int, bool) {
	return newView(a, h).resolveTerminalFileLinkState(h.tab(tabID), raw)
}

// NewTerminalExecutor 创建实现 bgjobs.TerminalExecutor 纯 Go 契约的会话终端执行器。
func NewTerminalExecutor(a *state.App, h *Host) *Executor {
	return NewExecutor(a, h)
}

// InspectContext 返回指定终端标签页的只读上下文摘要（工作目录、标题与运行态）。
func InspectContext(h *Host, tabID int) (cwd, title, status string, ok bool) {
	st := h.tab(tabID)
	if st == nil {
		return "", "", "", false
	}
	switch {
	case st.Exited:
		status = "exited"
	case st.Term != nil:
		status = "running"
	default:
		status = "idle"
	}
	title = st.CustomTitle
	if strings.TrimSpace(title) == "" {
		title = st.Title
	}
	return st.Dir, title, status, true
}

// HasAnyLiveTerminal 返回当前是否仍有任意存活中的内嵌终端会话。
func HasAnyLiveTerminal(h *Host) bool {
	if h == nil {
		return false
	}
	for _, st := range h.tabs {
		if isLiveTab(st) {
			return true
		}
	}
	return false
}
