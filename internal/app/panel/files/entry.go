// Package files 实现 Plume 右侧项目文件树面板与预览顶栏快捷文件树，按 TabRef.ID / treeKey 自治持有私有运行态与 statewf.LeafPanel 生命周期。
//
// entry.go 定义 files 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package files

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// Host 定义文件树面板所需的最小跨大域回调契约，并私有持有按 tabID / treeKey 索引的运行态表（主线程独占，零锁）。
type Host struct {
	CurrentScope          func() workspace.Scope
	ClosePanelAddMenu     func()
	OpenFilePreview       func(filePath string)
	PreviewRelPath        func(clean string) string
	RepathPreviewTabs     func(oldPath, newPath string)
	ClosePreviewTabsUnder func(removed []string)
	OpenTerminalInDir     func(dir string)
	PromoteChatWorkspace  func(sessionID, chatDir string)
	RefreshGitStatusFor   func(cwd string, force bool)
	EnsureFilesTab        func() (statewf.PanelTabRef, bool)
	NotifyPopoutWindows   func()
	OnPersistNeeded       func(tabID int)

	tabs                map[int]*TabState
	previewTrees        map[string]*TabState
	confirmDeleteTabs   map[string]int
	confirmConflictTabs map[string]int
	adHocConfirmTabs    map[int]*TabState
	nextLocalTabID      int
	nextAdHocTabID      int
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
	hostBridge          *state.HostBridgeState
	workspace           *state.WorkspaceUIState
	mainWin             *state.WindowScope
	host                *Host
	currentID           func() string
	currentWindow       func() *state.WindowScope
	sessions            func() []session.Summary
	currentProject      func() *project.Project
	projectForSession   func(string) *project.Project
	currentSessionCWD   func() string
	sessionCWD          func(string) string
	isChatWorkspacePath func(string) bool
	openLocalPath       func(string)
	pushToast           func(ui.Toast)
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{
			host:                h.orEmpty(),
			currentID:           func() string { return "" },
			currentWindow:       func() *state.WindowScope { return nil },
			sessions:            func() []session.Summary { return nil },
			currentProject:      func() *project.Project { return nil },
			projectForSession:   func(string) *project.Project { return nil },
			currentSessionCWD:   func() string { return "" },
			sessionCWD:          func(string) string { return "" },
			isChatWorkspacePath: func(string) bool { return false },
			openLocalPath:       func(string) {},
			pushToast:           func(ui.Toast) {},
		}
	}
	return &view{
		rt:                  a.RT,
		signals:             &a.Signals,
		hostBridge:          &a.Host,
		workspace:           &a.Workspace,
		mainWin:             a.MainWindow(),
		host:                h.orEmpty(),
		currentID:           func() string { return a.CurrentID },
		currentWindow:       a.CurrentWindow,
		sessions:            func() []session.Summary { return a.Sessions },
		currentProject:      a.CurrentProject,
		projectForSession:   a.ProjectForSession,
		currentSessionCWD:   a.CurrentSessionCWD,
		sessionCWD:          a.SessionCWD,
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

// BuildFilesPane 渲染指定面板标签引用对应的项目文件树面板。
func BuildFilesPane(a *state.App, h *Host, ref statewf.PanelTabRef) {
	newView(a, h).buildFilesPane(ref)
}

// RebindTab 按标签 ID 重新绑定文件树的工作区根目录与额外目录列表。
func RebindTab(a *state.App, h *Host, tabID int, cwd string, extra []string, force bool) {
	if st := h.tab(tabID); st != nil {
		newView(a, h).rebindFilesPanel(st, cwd, extra, force)
	}
}

// TabTooltip 返回指定文件树标签的悬停提示文本（缩短后的工作区根目录，空时回退默认菜单名）。
func TabTooltip(h *Host, tabID int, m locales.Messages) string {
	return tabTooltipForState(h.tab(tabID), m)
}

// ConsumesEscape 报告指定文件树标签内是否有内联重命名、新建输入或活跃筛选框优先消费 Escape 键。
func ConsumesEscape(h *Host, tabID int, panelHandle ui.Element) bool {
	st := h.tab(tabID)
	if st == nil {
		return false
	}
	if st.RenamingPath != "" && isElementFocused(st.RenameInput) {
		return true
	}
	if st.CreatingFile && isElementFocused(st.NewFileInput) {
		return true
	}
	if st.Query != "" && isElementFocusWithin(panelHandle) {
		return true
	}
	return false
}

// ResetDragState 清理指定文件树标签的拖拽态与悬停自动展开定时器。
func ResetDragState(h *Host, tabID int) {
	if st := h.tab(tabID); st != nil {
		ResetFilesDragState(st)
	}
}

// HandleDropCopyForTab 将外部拖入路径复制到指定文件树标签的选中目录或根目录。
func HandleDropCopyForTab(a *state.App, h *Host, tabID int, paths []string) bool {
	return newView(a, h).handleFilesDropCopy(h.tab(tabID), paths)
}

// UpdateTabOwner 原地更新指定文件树标签的逻辑归属键（供草稿过户与跨窗移交使用）。
func UpdateTabOwner(h *Host, tabID int, owner statewf.PanelOwnerKey) {
	if st := h.tab(tabID); st != nil {
		st.Owner = owner.Normalized()
	}
}

// PreparePreviewFileTree 按 treeKey 初始化或刷新预览顶栏快捷文件树并预展开当前文件祖先路径（不启动 WatchFiles）。
func PreparePreviewFileTree(a *state.App, h *Host, treeKey, cwd string, extra []string, openPath string) {
	host := h.orEmpty()
	st := host.ensurePreviewTree(treeKey)
	if st == nil {
		return
	}
	newView(a, host).preparePreviewFileTree(st, cwd, extra, openPath)
}

// BuildPreviewFileTree 渲染按 treeKey 托管的预览顶栏快捷文件树视图。
func BuildPreviewFileTree(a *state.App, h *Host, keyPrefix, treeKey, openPath string, onPick func(path string)) {
	st := h.previewTree(treeKey)
	if st == nil {
		return
	}
	newView(a, h).buildPreviewFileTree(keyPrefix, st, openPath, onPick)
}

// ResetPreviewFileTree 重置指定 treeKey 预览下拉树的搜索查询、在途搜索任务与目录加载世代号。
func ResetPreviewFileTree(h *Host, treeKey string) {
	h.resetPreviewTree(treeKey)
}

// DisposePreviewFileTree 销毁指定 treeKey 预览下拉树的全部资源并从私有托管表移除（幂等）。
func DisposePreviewFileTree(h *Host, treeKey string) {
	h.disposePreviewTree(treeKey)
}

// SetPreviewFileTreeQuery 更新指定 treeKey 预览下拉树的筛选词并触发实时搜索。
func SetPreviewFileTreeQuery(a *state.App, h *Host, treeKey, query string) {
	st := h.previewTree(treeKey)
	if st == nil {
		return
	}
	v := newView(a, h)
	st.Query = query
	st.PrevQuery = query
	if strings.TrimSpace(query) == "" {
		kit.EnsureScroll(&st.SearchScroll).ScrollTo(0, 0)
	}
	v.runFilesSearch(st)
	v.notifyPanel()
}

// PreviewFileTreeQuery 返回指定 treeKey 预览下拉树当前的筛选词。
func PreviewFileTreeQuery(h *Host, treeKey string) string {
	if st := h.previewTree(treeKey); st != nil {
		return st.Query
	}
	return ""
}

// ClosePreviewTabsUnder 委托宿主关闭与被删路径重合或位于其子树下的预览标签页。
func ClosePreviewTabsUnder(a *state.App, h *Host, removed []string) {
	newView(a, h).closePreviewTabsUnder(removed)
}

// CommitFilesRename 提交指定文件树运行态中正在进行的内联重命名操作。
func CommitFilesRename(a *state.App, h *Host, st *TabState) {
	newView(a, h).commitFilesRename(st)
}

// ConfirmPermanentDeleteFiles 确认执行主窗口中挂起的永久删除文件请求。
func ConfirmPermanentDeleteFiles(a *state.App, h *Host) {
	newView(a, h).confirmPermanentDeleteFiles()
}

// CreateNewFileInFilesPanel 在指定文件树运行态的基准目录下提交新建文件或目录。
func CreateNewFileInFilesPanel(a *state.App, h *Host, st *TabState) {
	newView(a, h).createNewFileInFilesPanel(st)
}

// DuplicateFilePaths 在同级目录中为给定路径集合创建不冲突的副本并刷新文件树。
func DuplicateFilePaths(a *state.App, h *Host, st *TabState, paths []string) {
	newView(a, h).duplicateFilePaths(st, paths)
}

// FinalizeFileTreeDrag 根据全量行包围盒结算文件树拖拽悬停展开或松手移动/复制操作。
func FinalizeFileTreeDrag(a *state.App, h *Host, st *TabState, rows []FlatFileRow, frameRects map[string]ui.Rect, sample FileTreeDragSample) {
	newView(a, h).finalizeFileTreeDrag(st, rows, frameRects, sample)
}

// HandleFilesDropCopy 将外部拖入路径拷贝到指定文件树运行态的选中目录或根目录。
func HandleFilesDropCopy(a *state.App, h *Host, st *TabState, paths []string) bool {
	return newView(a, h).handleFilesDropCopy(st, paths)
}

// MoveOrCopyFilePaths 在白名单根目录约束下将 srcs 移动或复制到 dstDir，遇同名冲突时弹出替换确认框。
func MoveOrCopyFilePaths(a *state.App, h *Host, st *TabState, srcs []string, dstDir string, cut, overwrite bool) bool {
	return newView(a, h).moveOrCopyFilePaths(st, srcs, dstDir, cut, overwrite)
}

// OpenFilesPanel 使用当前会话工作区与项目额外目录打开或聚焦项目文件树面板。
func OpenFilesPanel(a *state.App, h *Host) {
	newView(a, h).openFilesPanel()
}

// OpenFilesPanelFor 使用指定根目录与额外目录打开或聚焦项目文件树面板。
func OpenFilesPanelFor(a *state.App, h *Host, cwd string, extra []string) {
	newView(a, h).openFilesPanelFor(cwd, extra)
}

// RebindFilesPanel 重新绑定指定文件树运行态的根目录集合并刷新目录树与监听。
func RebindFilesPanel(a *state.App, h *Host, st *TabState, cwd string, extra []string, force bool) {
	newView(a, h).rebindFilesPanel(st, cwd, extra, force)
}

// RequestPermanentDeleteFiles 校验白名单后为主窗口弹出永久删除二次确认框。
func RequestPermanentDeleteFiles(a *state.App, h *Host, st *TabState, paths []string) {
	newView(a, h).requestPermanentDeleteFiles(st, paths)
}

// RunFilesSearch 按当前筛选词在允许根目录或限定子目录内防抖异步检索文件。
func RunFilesSearch(a *state.App, h *Host, st *TabState) {
	newView(a, h).runFilesSearch(st)
}

// StartFilesRename 为指定路径开启内联重命名输入状态。
func StartFilesRename(a *state.App, h *Host, st *TabState, target string) {
	newView(a, h).startFilesRename(st, target)
}

// InspectContext 返回指定文件树标签页的只读上下文摘要（根目录、当前选中路径与搜索词）。
func InspectContext(h *Host, tabID int) (rootPath, selectedPath, query string, ok bool) {
	if h == nil || tabID <= 0 {
		return "", "", "", false
	}
	st := h.tabs[tabID]
	if st == nil {
		return "", "", "", false
	}
	return st.RootPath, st.SelectedPath, st.Query, true
}
