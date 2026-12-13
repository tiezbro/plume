// entry.go 定义 files 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package files

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/workspace"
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
	*state.App
	host *Host
}

func BuildFilesConfirmDialogs(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).buildFilesConfirmDialogs()
}

func BuildFilesPane(a *state.App, h *Host, tab *state.PanelTab) {
	(&view{App: a, host: h.orEmpty()}).buildFilesPane(tab)
}

func PreparePreviewFileTree(a *state.App, h *Host, st *state.FilesPanelState, cwd string, extra []string, openPath string) {
	(&view{App: a, host: h.orEmpty()}).preparePreviewFileTree(st, cwd, extra, openPath)
}

func BuildPreviewFileTree(a *state.App, h *Host, keyPrefix string, st *state.FilesPanelState, openPath string, onPick func(path string)) {
	(&view{App: a, host: h.orEmpty()}).buildPreviewFileTree(keyPrefix, st, openPath, onPick)
}

func ClosePreviewTabsUnder(a *state.App, h *Host, removed []string) {
	(&view{App: a, host: h.orEmpty()}).closePreviewTabsUnder(removed)
}

func CommitFilesRename(a *state.App, h *Host, st *state.FilesPanelState) {
	(&view{App: a, host: h.orEmpty()}).commitFilesRename(st)
}

func ConfirmPermanentDeleteFiles(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).confirmPermanentDeleteFiles()
}

func CreateNewFileInFilesPanel(a *state.App, h *Host, st *state.FilesPanelState) {
	(&view{App: a, host: h.orEmpty()}).createNewFileInFilesPanel(st)
}

func DuplicateFilePaths(a *state.App, h *Host, st *state.FilesPanelState, paths []string) {
	(&view{App: a, host: h.orEmpty()}).duplicateFilePaths(st, paths)
}

func FinalizeFileTreeDrag(a *state.App, h *Host, st *state.FilesPanelState, rows []FlatFileRow, frameRects map[string]ui.Rect, sample FileTreeDragSample) {
	(&view{App: a, host: h.orEmpty()}).finalizeFileTreeDrag(st, rows, frameRects, sample)
}

func HandleFilesDropCopy(a *state.App, h *Host, st *state.FilesPanelState, paths []string) bool {
	return (&view{App: a, host: h.orEmpty()}).handleFilesDropCopy(st, paths)
}

func MoveOrCopyFilePaths(a *state.App, h *Host, st *state.FilesPanelState, srcs []string, dstDir string, cut, overwrite bool) bool {
	return (&view{App: a, host: h.orEmpty()}).moveOrCopyFilePaths(st, srcs, dstDir, cut, overwrite)
}

func OpenFilesPanel(a *state.App, h *Host) {
	(&view{App: a, host: h.orEmpty()}).openFilesPanel()
}

func OpenFilesPanelFor(a *state.App, h *Host, cwd string, extra []string) {
	(&view{App: a, host: h.orEmpty()}).openFilesPanelFor(cwd, extra)
}

func RebindFilesPanel(a *state.App, h *Host, st *state.FilesPanelState, cwd string, extra []string, force bool) {
	(&view{App: a, host: h.orEmpty()}).rebindFilesPanel(st, cwd, extra, force)
}

func RequestPermanentDeleteFiles(a *state.App, h *Host, st *state.FilesPanelState, paths []string) {
	(&view{App: a, host: h.orEmpty()}).requestPermanentDeleteFiles(st, paths)
}

func RunFilesSearch(a *state.App, h *Host, st *state.FilesPanelState) {
	(&view{App: a, host: h.orEmpty()}).runFilesSearch(st)
}

func StartFilesRename(a *state.App, h *Host, st *state.FilesPanelState, target string) {
	(&view{App: a, host: h.orEmpty()}).startFilesRename(st, target)
}
