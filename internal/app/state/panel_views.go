// panel_views.go 定义右侧 Git 面板与多格式文件预览器的共享状态模型与生命周期清理方法。
package state

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/core/workspace"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

// OpenLocalPath 在后台解析实际文件，只在 UI 线程调用系统应用和显示错误。
func (a *App) OpenLocalPath(path string) {
	apply := func(target workspace.LocalOpenTarget, err error) {
		if err == nil {
			err = a.Host.openTarget(target)
		}
		if err != nil {
			a.PushToast(ui.Toast{Title: fmt.Sprintf("%s：%v", locales.PreviewOpenFailedTitle(), err), Type: "error"})
		}
	}
	dispatch := a.RT.DispatchFn()
	if dispatch == nil {
		apply(workspace.ResolveLocalOpen(path))
		return
	}
	a.RT.Spawn(func() {
		target, err := workspace.ResolveLocalOpen(path)
		dispatch(func() { apply(target, err) })
	})
}

// OpenLocalPathChecked 供需要同步返回错误的宿主回调使用。
func (h *HostBridgeState) OpenLocalPathChecked(path string) error {
	target, err := workspace.ResolveLocalOpen(path)
	if err != nil {
		return err
	}
	return h.openTarget(target)
}

func (h *HostBridgeState) openTarget(target workspace.LocalOpenTarget) error {
	if target.Reveal {
		reveal := h.RevealPathFn
		if reveal == nil {
			reveal = mygo.Shell.ShowItemInFolder
		}
		reveal(target.Path)
		return nil
	}
	if h.OpenPathFn != nil {
		return h.OpenPathFn(target.Path)
	}
	return mygo.Shell.OpenPath(target.Path)
}

type GitPanelView uint8

const (
	GitViewChanges GitPanelView = iota
	GitViewHistory
	GitViewBranches
)

type GitDiffEntry struct {
	Loading       bool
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

type GitPanelState struct {
	Cwd        string
	View       GitPanelView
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
	DiffCache     map[string]*GitDiffEntry
	ChangesScroll *ui.ScrollState

	// 改动视图派生缓存（仅在 status 实际写入时递增 statusRev，避免异步刷新期间用新 gen 锁死旧缓存）。
	StatusRev             int
	CachedChangesRev      int
	CachedChangesCount    int
	CachedStagedItems     []gitutil.DiffItem
	CachedStagedAdded     int
	CachedStagedRemoved   int
	CachedUnstagedItems   []gitutil.DiffItem
	CachedUnstagedAdded   int
	CachedUnstagedRemoved int
	CachedStagedTree      *gitutil.TreeNode
	CachedUnstagedTree    *gitutil.TreeNode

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
	CommitAction          string // "", "commit", "commitAndPush", "push"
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
	CachedGraphRev     int
	CachedGraphCount   int
	CachedGraphHeadSHA string
	CachedGraphRows    []gitutil.GraphRow
	CachedGraphWidths  []float32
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
}

func (st *GitPanelState) EnsureMaps() {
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
		st.DiffCache = map[string]*GitDiffEntry{}
	}
	if st.CommitOpenFiles == nil {
		st.CommitOpenFiles = map[string]bool{}
	}
	if st.CompareOpenFiles == nil {
		st.CompareOpenFiles = map[string]bool{}
	}
}

type PreviewMode int

const (
	PreviewLoading PreviewMode = iota
	PreviewCode
	PreviewMarkdown
	PreviewImage
	PreviewVideo
	PreviewAudio
	PreviewPDF
	PreviewDocument
	PreviewBinary
	PreviewError
)

// PreviewFallbackReason 细分 PreviewBinary 兜底卡的具体原因，避免图片超限或损坏误报文本提示。
type PreviewFallbackReason int

const (
	PreviewFallbackBinary PreviewFallbackReason = iota
	PreviewFallbackImageTooLarge
	PreviewFallbackImageDecodeFailed
)

// PreviewTextSlice 表示大文本流式预览当前展示的文件片段位置。
type PreviewTextSlice int

const (
	PreviewSliceFull PreviewTextSlice = iota
	PreviewSliceHead
	PreviewSliceTail
)

// PreviewImageViewState 保存图片预览视口的缩放、平移、拖拽交互态及矢量/像素模式缓存。
type PreviewImageViewState struct {
	HasCustomScale bool       // false 表示「适应面板」；true 表示用户显式设定倍数
	Scale          float32    // 目标缩放倍数（相对原图逻辑尺寸 ImgW×ImgH，范围 0.05..32.0）
	OffsetX        float32    // 相对视口中心的水平偏移（DIP）
	OffsetY        float32    // 相对视口中心的垂直偏移（DIP）
	FittedScale    float32    // 最近一帧按视口计算的适应倍数（只缩不放，≤ 1.0）
	LastViewW      float32    // 最近一帧视口宽度，供输入回调读取不捕获 Element
	LastViewH      float32    // 最近一帧视口高度，供输入回调读取不捕获 Element
	Gliding        bool       // 滚轮/按钮/双击缩放时启用短过渡，首次加载与拖拽时瞬切
	Dragging       bool       // 左键拖拽平移中
	DragStartX     float32    // 拖拽起点局部 X
	DragStartY     float32    // 拖拽起点局部 Y
	DragOrigOffX   float32    // 拖拽开始时的 OffsetX
	DragOrigOffY   float32    // 拖拽开始时的 OffsetY
	SVG            *ui.SVG    // .svg 原生矢量源（与 Bitmap 二选一）
	PixelatedBmp   *ui.Bitmap // 小图放大 ≥ 300% 时按需懒建的最近邻独立位图，避免污染主平滑 Bitmap
	PixelatedTried bool       // 避免重复触发最近邻位图解码
}

type PreviewPanelState struct {
	Path                   string
	RelPath                string
	Mode                   PreviewMode
	ShowSource             bool // Markdown 预览模式下切换渲染/源码
	Wrap                   bool
	SizeBytes              int64
	Text                   string
	Ed                     *editor.State
	Bitmap                 *ui.Bitmap
	ImgW, ImgH             int
	ImgScaled              bool                  // 图片位图是否已按预览上限降采样
	ImgView                PreviewImageViewState // 图片缩放/平移/矢量/最近邻交互状态
	ImgViewportHandle      ui.Element
	FallbackReason         PreviewFallbackReason // PreviewBinary 模式下的细分原因
	TextTruncated          bool                  // 大文本是否仅加载部分窗口
	TextSlice              PreviewTextSlice      // 大文本当前展示片段（开头/末尾/完整）
	TextShownBytes         int64                 // 大文本当前窗口实际载入的字节数
	TextForceFull          bool                  // 用户是否显式请求全量加载（仅 ≤ MaxPreviewForceFullTextBytes 生效）
	VideoPlayer            *ui.VideoPlayer
	AudioPlayer            *audio.Player
	AudioFile              *os.File
	PdfWebView             *mygo.WebView
	PdfWebViewFailed       bool
	PdfFallbackTried       bool
	DocWebView             *mygo.WebView
	DocWebViewFailed       bool
	DocState               any    // 办公文档/SQLite 只读预览解析结果与网格交互状态
	DocMemoryID            string // 非空表示来自 MCP 内存只读文档源而非磁盘文件
	DocMemoryName          string
	DocMemoryBytes         []byte
	NewWebView             func(mygo.WebViewOptions) (*mygo.WebView, error)
	PluginDocViewerMounted bool
	ErrText                string
	LoadGen                int
	ContentGen             int // 已提交到视图的内容代号，仅在内容真正清空或替换时递增，避免无闪刷新途中误重建控件
	Loading                bool
	LoadCtx                context.Context
	LoadCancel             context.CancelFunc
	TargetLine             int
	RevealLine             int       // 跳行后待强调高亮的 1-based 行号（0 表示无高亮）
	RevealAt               time.Time // 跳行高亮开始计时点（零值在首次渲染时以 c.Now() 初始化，适配虚拟时钟）
	ModTime                time.Time // 最近一次成功加载时磁盘文件的 ModTime，用于零 FD 外部改动检测
	PendingScrollY         float32
	ScrollState            *ui.ScrollState
	// md 按预览标签页持久保留 Markdown 选项与图片缓存，避免每帧新建触发重复读盘重绘死循环。
	Md         markdown.Options
	MdPrepared *markdown.PreparedDocument

	// 顶栏文件名旁的快捷文件树下拉浮层（不启动文件系统 watcher，仅按需读取目录）。
	TreePopoverOpen  bool
	TreeAnchorHandle ui.Element
	TreeState        *FilesPanelState
}

// ResetImageView 重置图片预览的缩放、平移、拖拽与矢量/最近邻位图缓存。
func (st *PreviewPanelState) ResetImageView() {
	if st == nil {
		return
	}
	st.ImgView = PreviewImageViewState{}
}

func (st *PreviewPanelState) StopLoad() {
	if st == nil {
		return
	}
	st.LoadGen++
	st.Loading = false
	if st.LoadCancel != nil {
		st.LoadCancel()
		st.LoadCancel = nil
	}
}

// ClearMediaResources 仅释放当前预览占用的位图、音视频播放器与 PDF WebView，不触碰顶栏下拉文件树浮层。
func (st *PreviewPanelState) ClearMediaResources() {
	if st == nil {
		return
	}
	st.Bitmap = nil
	st.ResetImageView()
	if st.VideoPlayer != nil {
		st.VideoPlayer.Close()
		st.VideoPlayer = nil
	}
	if st.AudioPlayer != nil {
		st.AudioPlayer.Close()
		st.AudioPlayer = nil
	}
	if st.AudioFile != nil {
		_ = st.AudioFile.Close()
		st.AudioFile = nil
	}
	if st.PdfWebView != nil {
		if !st.PdfWebView.IsDestroyed() {
			st.PdfWebView.Destroy()
		}
		st.PdfWebView = nil
	}
	if st.DocWebView != nil {
		if !st.DocWebView.IsDestroyed() {
			st.DocWebView.Destroy()
		}
		st.DocWebView = nil
	}
	st.DocState = nil
}

func (st *PreviewPanelState) CleanupMedia() {
	if st == nil {
		return
	}
	st.TreePopoverOpen = false
	if st.TreeState != nil {
		st.TreeState.TreeGen++
		st.TreeState.StopSearch()
		st.TreeState = nil
	}
	st.ClearMediaResources()
	st.DocMemoryBytes = nil
	st.PluginDocViewerMounted = false
}

// ClosePreviewTreePopovers 关闭主窗口与所有独立弹出面板窗内已打开的预览顶栏文件树浮层。
func (a *App) ClosePreviewTreePopovers() {
	closeTab := func(tab *PanelTab) {
		if tab == nil || tab.Preview == nil {
			return
		}
		tab.Preview.TreePopoverOpen = false
		if tab.Preview.TreeState != nil {
			tab.Preview.TreeState.TreeGen++
			tab.Preview.TreeState.StopSearch()
		}
	}
	for _, tab := range a.Panels.PanelTabs {
		closeTab(tab)
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil {
			closeTab(pw.Tab)
		}
	}
}

// HasOpenPreviewTreePopover 仅报告主窗口当前展开且激活的预览标签是否存在下拉文件树浮层，
// 避免独立弹出窗或后台标签的弹层状态误锁死主窗口快捷键与划词交互。
func (a *App) HasOpenPreviewTreePopover() bool {
	if !a.Panels.PanelOpen {
		return false
	}
	active := a.ActivePanelTab()
	return active != nil && active.Kind == PanelPreview && active.Preview != nil && active.Preview.TreePopoverOpen
}

// ValidateChatWorkspaceRoot 校验用户选定的自定义聊天工作区根目录是否安全合法。
func (a *App) ValidateChatWorkspaceRoot(raw string) (string, error) {
	return workspace.ValidateChatWorkspaceRoot(raw, a.DataDir)
}

// InspectChatWorkspace 检查指定聊天临时工作区的存在状态与用户文件计数。
func (a *App) InspectChatWorkspace(dir string) workspace.ChatWorkspaceInfo {
	return workspace.InspectChatWorkspace(dir)
}

// CleanupChatWorkspaces 在后台协程中安全清理聊天工作区目录（纯值参数，无主线程字段访问）。
func CleanupChatWorkspaces(configuredRoot, dataDir string, dirs []string, removeNonEmpty bool) {
	for _, dir := range dirs {
		if !workspace.IsChatWorkspacePath(configuredRoot, dataDir, dir) {
			continue
		}
		if info := workspace.InspectChatWorkspace(dir); info.Exists && (removeNonEmpty || info.FileCount == 0) {
			_ = workspace.RemoveChatWorkspace(configuredRoot, dataDir, dir)
		}
	}
}
