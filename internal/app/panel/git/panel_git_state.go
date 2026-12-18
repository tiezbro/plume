// panel_git_state.go 定义 Git 面板私有三视图枚举、单文件 Diff 缓存条目、改动/提交图派生缓存与按标签自治的 TabState 运行态。
package git

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/gitutil"
)

// PanelView 表示 Git 面板当前激活的子视图（改动 / 历史 / 分支）。
type PanelView uint8

const (
	// ViewChanges 展示当前工作区暂存与未暂存文件改动视图。
	ViewChanges PanelView = iota
	// ViewHistory 展示仓库提交历史列表与分支图谱视图。
	ViewHistory
	// ViewBranches 展示本地/远程分支管理与双分支对比视图。
	ViewBranches
)

// DiffEntry 缓存 Git 改动、提交或分支对比中单个文件的文本/图片 Diff 加载态与可视化资源。
type DiffEntry struct {
	Loading       bool
	LoadingRoot   string
	ErrText       string
	Binary        bool
	SizeBytes     int64
	IsDir         bool
	IsImage       bool
	ImageTooLarge bool
	OldImage      *ui.Bitmap
	NewImage      *ui.Bitmap
	OldImgW       int
	OldImgH       int
	NewImgW       int
	NewImgH       int
	OldSizeBytes  int64
	NewSizeBytes  int64
	OldText       string
	NewText       string
	OldEmpty      bool
	NewEmpty      bool
	DiffState     *editor.DiffState
	Fit           bool
	Gen           int
}

// gitChangesCache 缓存单个 Git 标签页改动视图的派生列表/紧凑目录树与历史视图的提交图布局，随 TabState 生命周期创建与释放。
type gitChangesCache struct {
	rev             int
	count           int
	cwd             string
	stagedItems     []gitutil.DiffItem
	stagedAdded     int
	stagedRemoved   int
	unstagedItems   []gitutil.DiffItem
	unstagedAdded   int
	unstagedRemoved int
	stagedTree      *gitutil.TreeNode
	unstagedTree    *gitutil.TreeNode

	graphRev     int
	graphCount   int
	graphHeadSHA string
	graphRows    []gitutil.GraphRow
	graphWidths  []float32
}

// TabState 持有单个 Git 面板标签或环境卡片提交弹窗的完整主线程独占运行态（零锁）。
type TabState struct {
	Owner    statewf.PanelOwnerKey
	Visible  bool
	disposed bool

	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	repoGen    uint64

	Cwd        string
	View       PanelView
	Loading    bool
	Busy       bool
	ErrText    string
	BrokenRepo bool
	Status     gitutil.Status
	Gen        int

	Worktrees      []gitutil.WorktreeRef
	SubRepos       []string
	RepoMenuOpen   bool
	RepoMenuAnchor ui.Element

	SyncKind          string // "", "pull", "push", "fetch"
	SyncCancel        context.CancelFunc
	SilentFetchCancel context.CancelFunc
	SilentFetching    bool
	RiskyRepoKind     gitutil.RiskyRepoKind

	// 改动视图手风琴展开集、目录树折叠集与单文件 Diff 缓存。
	OpenStaged    map[string]bool
	OpenUnstaged  map[string]bool
	CollapsedDirs map[string]bool
	DiffCache     map[string]*DiffEntry
	ChangesScroll *ui.ScrollState

	// 改动视图修订号（仅在 status 实际写入时递增，驱动 TabState 内置派生缓存重建）。
	StatusRev int

	// 提交与推送弹窗状态（对齐 Electron CommitPushDialog）。
	CommitDialogOpen      bool
	CommitMsg             string
	CommitInput           ui.Element
	CommitIncludeUnstaged bool
	CommitTargetNew       bool
	CommitNewBranch       string
	CommitNewBranchInput  ui.Element
	CommitBranchMenuOpen  bool
	CommitBranchAnchor    ui.Element
	CommitAction          string // "", "commit", "commitAndPush", "push", "generating"
	CommitLang            string // "", "zh-Hans", "en"
	CommitLangMenuOpen    bool
	CommitLangAnchor      ui.Element

	// 危险操作确认弹窗状态。
	DiscardConfirm      *gitutil.FileChange
	DeleteBranchConfirm string

	// 历史视图状态。
	HistoryLoaded      bool
	HistoryLoading     bool
	HistoryGen         int
	Commits            []gitutil.CommitEntry
	CommitsRev         int
	HistoryScroll      *ui.ScrollState
	ExpandedCommit     string
	CommitFilesLoading bool
	CommitFilesGen     int
	CommitFiles        []gitutil.RefFileChange
	CommitOpenFiles    map[string]bool

	// 分支视图状态。
	BranchesLoaded      bool
	BranchesLoading     bool
	BranchesGen         int
	Branches            gitutil.BranchList
	BranchesScroll      *ui.ScrollState
	CreatingBranch      bool
	NewBranchName       string
	NewBranchInput      ui.Element
	CompareBase         string
	CompareHead         string
	CompareBaseMenuOpen bool
	CompareHeadMenuOpen bool
	CompareBaseAnchor   ui.Element
	CompareHeadAnchor   ui.Element
	CompareLoading      bool
	CompareGen          int
	CompareFiles        []gitutil.RefFileChange
	CompareOpenFiles    map[string]bool

	changesCache gitChangesCache
}

// EnsureMaps 惰性初始化 TabState 内所有按路径索引的状态集合，避免写入 nil map。
func (st *TabState) EnsureMaps() {
	if st == nil {
		return
	}
	if st.OpenStaged == nil {
		st.OpenStaged = map[string]bool{}
	}
	if st.OpenUnstaged == nil {
		st.OpenUnstaged = map[string]bool{}
	}
	if st.CollapsedDirs == nil {
		st.CollapsedDirs = map[string]bool{}
	}
	if st.DiffCache == nil {
		st.DiffCache = map[string]*DiffEntry{}
	}
	if st.CommitOpenFiles == nil {
		st.CommitOpenFiles = map[string]bool{}
	}
	if st.CompareOpenFiles == nil {
		st.CompareOpenFiles = map[string]bool{}
	}
}

func (st *TabState) hasDialog() bool {
	if st == nil {
		return false
	}
	return st.CommitDialogOpen || st.DiscardConfirm != nil || st.DeleteBranchConfirm != ""
}

func (st *TabState) isPopout() bool {
	if st == nil {
		return false
	}
	return st.Owner.WindowID != "" && st.Owner.WindowID != state.MainWindowID
}

func (st *TabState) closeTransientMenus() {
	if st == nil {
		return
	}
	st.RepoMenuOpen = false
	st.CommitBranchMenuOpen = false
	st.CommitLangMenuOpen = false
	st.CompareBaseMenuOpen = false
	st.CompareHeadMenuOpen = false
}

func (st *TabState) clearDiffCache() {
	if st == nil {
		return
	}
	for _, entry := range st.DiffCache {
		if entry == nil {
			continue
		}
		// 递增世代号确保仍在后台执行的单文件 Diff 回调忽略写回，并显式释放编辑器与位图引用。
		entry.Gen++
		entry.Loading = false
		entry.LoadingRoot = ""
		entry.DiffState = nil
		entry.OldImage = nil
		entry.NewImage = nil
	}
	st.DiffCache = nil
}
