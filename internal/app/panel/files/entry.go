// entry.go 定义 files 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package files

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
)

// Host 定义文件树面板所需的最小跨大域回调契约。
type Host struct {
	ClosePanelWindow     func(pw *state.PanelPopoutWindow, cleanup bool)
	CurrentScope         func() workspace.Scope
	ForceClosePanelTab   func(id int)
	OpenFilePreview      func(filePath string)
	PreviewRelPath       func(clean string) string
	PromoteChatWorkspace func(sessionID, chatDir string)
	RefreshGitStatusFor  func(cwd string, force bool)
	StartTerminal        func(tab *state.PanelTab)
	WindowSyncer         state.PanelWindowSyncer
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                  *state.Runtime
	signals             *kit.UISignals
	panels              *state.PanelHostState
	hostBridge          *state.HostBridgeState
	workspace           *state.WorkspaceUIState
	mainWin             *state.WindowScope
	host                *Host
	currentID           func() string
	sessions            func() []session.Summary
	currentProject      func() *project.Project
	currentSessionCWD   func() string
	activePanelTab      func() *state.PanelTab
	closePanelAddMenu   func()
	dropActiveStartTab  func()
	findPanelTabByKind  func(state.PanelTabKind) *state.PanelTab
	insertPanelTab      func(*state.PanelTab)
	isChatWorkspacePath func(string) bool
	openLocalPath       func(string)
	pushToast           func(ui.Toast)
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	return &view{
		rt:                  a.RT,
		signals:             &a.Signals,
		panels:              &a.Panels,
		hostBridge:          &a.Host,
		workspace:           &a.Workspace,
		mainWin:             a.MainWindow(),
		host:                h.orEmpty(),
		currentID:           func() string { return a.CurrentID },
		sessions:            func() []session.Summary { return a.Sessions },
		currentProject:      a.CurrentProject,
		currentSessionCWD:   a.CurrentSessionCWD,
		activePanelTab:      a.ActivePanelTab,
		closePanelAddMenu:   a.ClosePanelAddMenu,
		dropActiveStartTab:  a.DropActiveStartTab,
		findPanelTabByKind:  a.FindPanelTabByKind,
		insertPanelTab:      a.InsertPanelTab,
		isChatWorkspacePath: a.IsChatWorkspacePath,
		openLocalPath:       a.OpenLocalPath,
		pushToast:           a.PushToast,
	}
}

// BuildFilesConfirmDialogs 在主窗口挂载文件永久删除与覆盖冲突二次确认弹窗。
func BuildFilesConfirmDialogs(a *state.App, h *Host) {
	BuildFilesConfirmDialogsFor(a, h, a.MainWindow())
}

// BuildFilesConfirmDialogsFor 在指定窗口作用域挂载文件永久删除与覆盖冲突二次确认弹窗。
func BuildFilesConfirmDialogsFor(a *state.App, h *Host, win *state.WindowScope) {
	newView(a, h).buildFilesConfirmDialogs(win)
}

func BuildFilesPane(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).buildFilesPane(tab)
}

func PreparePreviewFileTree(a *state.App, h *Host, st *state.FilesPanelState, cwd string, extra []string, openPath string) {
	newView(a, h).preparePreviewFileTree(st, cwd, extra, openPath)
}

func BuildPreviewFileTree(a *state.App, h *Host, keyPrefix string, st *state.FilesPanelState, openPath string, onPick func(path string)) {
	newView(a, h).buildPreviewFileTree(keyPrefix, st, openPath, onPick)
}

func ClosePreviewTabsUnder(a *state.App, h *Host, removed []string) {
	newView(a, h).closePreviewTabsUnder(removed)
}

func CommitFilesRename(a *state.App, h *Host, st *state.FilesPanelState) {
	newView(a, h).commitFilesRename(st)
}

func ConfirmPermanentDeleteFiles(a *state.App, h *Host) {
	newView(a, h).confirmPermanentDeleteFiles()
}

func CreateNewFileInFilesPanel(a *state.App, h *Host, st *state.FilesPanelState) {
	newView(a, h).createNewFileInFilesPanel(st)
}

func DuplicateFilePaths(a *state.App, h *Host, st *state.FilesPanelState, paths []string) {
	newView(a, h).duplicateFilePaths(st, paths)
}

func FinalizeFileTreeDrag(a *state.App, h *Host, st *state.FilesPanelState, rows []FlatFileRow, frameRects map[string]ui.Rect, sample FileTreeDragSample) {
	newView(a, h).finalizeFileTreeDrag(st, rows, frameRects, sample)
}

func HandleFilesDropCopy(a *state.App, h *Host, st *state.FilesPanelState, paths []string) bool {
	return newView(a, h).handleFilesDropCopy(st, paths)
}

func MoveOrCopyFilePaths(a *state.App, h *Host, st *state.FilesPanelState, srcs []string, dstDir string, cut, overwrite bool) bool {
	return newView(a, h).moveOrCopyFilePaths(st, srcs, dstDir, cut, overwrite)
}

func OpenFilesPanel(a *state.App, h *Host) {
	newView(a, h).openFilesPanel()
}

func OpenFilesPanelFor(a *state.App, h *Host, cwd string, extra []string) {
	newView(a, h).openFilesPanelFor(cwd, extra)
}

func RebindFilesPanel(a *state.App, h *Host, st *state.FilesPanelState, cwd string, extra []string, force bool) {
	newView(a, h).rebindFilesPanel(st, cwd, extra, force)
}

func RequestPermanentDeleteFiles(a *state.App, h *Host, st *state.FilesPanelState, paths []string) {
	newView(a, h).requestPermanentDeleteFiles(st, paths)
}

func RunFilesSearch(a *state.App, h *Host, st *state.FilesPanelState) {
	newView(a, h).runFilesSearch(st)
}

func StartFilesRename(a *state.App, h *Host, st *state.FilesPanelState, target string) {
	newView(a, h).startFilesRename(st, target)
}
