// panel.go 定义右侧多标签面板、终端、文件树、Git、预览器与换肤工坊共享状态模型。
package state

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/skinstudio"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/ui/tokens/theme"
)

// 透明转导出 state/workflow 开始页状态与跨插件纯数据摘要类型，保持单包 ≤ 12 生产文件红线。
type (
	StartPaneState          = statewf.StartPaneState
	StartPanePRItem         = statewf.StartPanePRItem
	StartPaneSubagentItem   = statewf.StartPaneSubagentItem
	StartPanePreviewItem    = statewf.StartPanePreviewItem
	StartPaneImageItem      = statewf.StartPaneImageItem
	StartPaneLinkItem       = statewf.StartPaneLinkItem
	StartPaneRailPageItem   = statewf.StartPaneRailPageItem
	StartPanePluginSnapshot = statewf.StartPanePluginSnapshot
	PlanPanelState          = statewf.PlanPanelState
	ReviewPanelState        = statewf.ReviewPanelState
)

// PluginPanelMeta 缓存动态插件面板在停用或重连前的最后展示元信息（主线程独占，零锁）。
type PluginPanelMeta struct {
	Title string
	Icon  *ui.SVG
}

// SessionPanelState 在内存中保留每个会话的常驻面板（含内建与插件标签），切会话或分屏切焦时不重建，
// 右侧单面板在切焦时直接按当前聚焦会话恢复其展开态、宽度、堆叠比例与标签页列表。
type SessionPanelState struct {
	Open, Maximized                bool
	Width, VerticalShare           float32
	Tabs                           []*PanelTab
	ActiveTabID                    int
	DeferredTabs                   []SavedPanelTab
	DeferredOpen                   bool
	DeferredActive                 string
	VertDragActive                 bool
	VertDragStartH, VertDragDeltaY float32
}

// PanelPopoutWindow 表示从主窗口面板区弹出的独立面板窗口（如终端、文件预览、Git）。
type PanelPopoutWindow struct {
	Id               int
	OwnerSessionID   string
	Tab              *PanelTab
	Win              PopoutWindow
	Scope            *WindowScope
	AlwaysOnTop      bool
	Docking, Closing bool
	PendingToasts    []ui.Toast
}

// EnsureScope 惰性关联并返回本独立面板窗口专属的 WindowScope（当 a 非空时登记到 App 窗口表）。
func (pw *PanelPopoutWindow) EnsureScope(a *App) *WindowScope {
	if pw == nil {
		return nil
	}
	winID := PanelWindowID(pw.Id)
	if a != nil {
		pw.Scope = a.EnsureWindow(winID, true)
	} else if pw.Scope == nil {
		pw.Scope = &WindowScope{
			WindowID: winID,
			Popout:   true,
			panes:    map[string]*PaneScope{},
		}
	}
	if pw.Win != nil {
		pw.Scope.Win = pw.Win
	}
	return pw.Scope
}

// panelHostState 封装右侧多标签面板、内嵌终端与独立多窗口（会话窗/面板窗）状态。
type PanelHostState struct {
	NewTerminal          TerminalFactory
	PanelOpen            bool
	PanelResizer         kit.EdgeResizerState
	PanelLastBodyW       float32
	PanelHandle          ui.Element
	PanelRect            ui.Rect
	FilesDropHandler     func(st *FilesPanelState, paths []string) bool
	PanelTabs            []*PanelTab
	PanelTabScroll       *ui.ScrollState
	PanelTabScrollToID   int
	PanelHeader          PanelHeaderState
	ActivePanelTabID     int
	NextPanelTabID       int
	NextTerminalNum      int
	PanelAddMenuOpen     bool
	PanelAddMenuIdx      int
	PanelAddBtnHandle    ui.Element
	PanelAddMenuHandle   ui.Element
	StartPane            StartPaneState
	SessionPanels        map[string]*SessionPanelState
	SessionWindows       map[string]*SessionPopoutWindow
	PanelWindows         []*PanelPopoutWindow
	NextPanelWinID       int
	PluginMeta           map[string]PluginPanelMeta
	ExtraVisibilityCheck func(sessionID string) bool
}

// terminalFactory 创建终端实例，默认用 terminal.New，测试里可换成自定义 shell 或故障替身。
type TerminalFactory func(opts terminal.Options) (*terminal.Terminal, error)

type PanelTabKind string

const (
	PanelStart    PanelTabKind = "start"
	PanelTerminal PanelTabKind = "terminal"
	PanelFiles    PanelTabKind = "files"
	PanelPreview  PanelTabKind = "preview"
	PanelGit      PanelTabKind = "git"
	PanelReview   PanelTabKind = "review"
	PanelPlan     PanelTabKind = "plan"
	PanelTasks    PanelTabKind = "tasks"
	PanelTrace    PanelTabKind = "trace"
)

// panelTab 是右侧边面板里的一个标签页。
type PanelTab struct {
	Id     int
	Kind   PanelTabKind
	Handle ui.Element

	// 开始页滚动状态
	StartScroll *ui.ScrollState

	// 终端标签字段
	Number             int
	Gen                int
	Dir                string
	DirIsFallbackHome  bool
	Term               *terminal.Terminal
	Title              string
	Icon               *ui.SVG
	CustomTitle        string
	Exited             bool
	ExitCode           int
	InitErr            string
	SearchOpen         bool
	SearchFocusPending bool
	SearchQuery        string
	SearchHandle       ui.Element
	SearchStatus       terminal.SearchStatus
	TermDarkMix        float32
	TermDarkMixSet     bool
	TermThemeBg        s.Color
	TermThemeFg        s.Color
	TermFontFamily     string
	TermFontSize       float32

	// 非终端面板状态
	Files   *FilesPanelState
	Preview *PreviewPanelState
	Git     *GitPanelState
	Review  *statewf.ReviewPanelState
	Plan    *statewf.PlanPanelState
}

type FileTreeNode struct {
	Name     string
	Path     string
	IsDir    bool
	Open     bool
	Loaded   bool
	Loading  bool
	LoadErr  string
	Children []*FileTreeNode
}

type FileSearchHit struct {
	Rel  string
	Path string
}

type FilesPanelState struct {
	RootPath          string
	ExtraRoots        []string
	Roots             []*FileTreeNode
	SelectedPath      string
	SelectedPaths     map[string]bool
	AnchorPath        string
	PendingFocusPath  string
	FocusHandle       ui.Element
	Query             string
	PrevQuery         string
	SearchScope       string
	SearchHits        []FileSearchHit
	Searching         bool
	SearchGen         int
	SearchCancel      context.CancelFunc
	SearchTimer       *time.Timer
	SearchInputHandle ui.Element
	TreeGen           int
	TreeScrollTo      func(int)
	SearchScrollTo    func(int)
	TreeScroll        *ui.ScrollState
	SearchScroll      *ui.ScrollState

	CreatingFile  bool
	CreatingDir   bool
	CreateBaseDir string
	NewFileDraft  string
	NewFileInput  ui.Element

	RenamingPath       string
	RenameDraft        string
	RenameInput        ui.Element
	RenameFocusPending bool

	Clipboard       FileClipboard
	DragActivePath  string
	DragDeltaX      float32
	DragDeltaY      float32
	DragRowRects    map[string]ui.Rect
	DragSourcePaths []string
	DragHoverDir    string
	DragHoverSince  time.Time
	DragHoverCancel func()
	WatchCancel     context.CancelFunc
	WatchGen        int
}

func (st *FilesPanelState) StopWatchers() {
	st.WatchGen++
	if st.WatchCancel != nil {
		st.WatchCancel()
		st.WatchCancel = nil
	}
	st.StopSearch()
}

func (st *FilesPanelState) StopSearch() {
	if st.SearchTimer != nil {
		st.SearchTimer.Stop()
		st.SearchTimer = nil
	}
	if st.SearchCancel != nil {
		st.SearchCancel()
		st.SearchCancel = nil
	}
	st.Searching = false
}

func (st *FilesPanelState) AllRoots() []string {
	var out []string
	if st.RootPath != "" {
		out = append(out, filepath.Clean(st.RootPath))
	}
	for _, r := range st.ExtraRoots {
		c := filepath.Clean(r)
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

const (
	// MaxPreviewFileBytes 限制默认全量加载的文本/代码/Markdown 上限（4 MiB）；超出后走流式窗口预览。
	MaxPreviewFileBytes = 4 * 1024 * 1024
	// PreviewLargeTextSliceBytes 大文本流式预览单次读取的开头/末尾窗口上限（512 KiB）。
	PreviewLargeTextSliceBytes = 512 * 1024
	// MaxPreviewForceFullTextBytes 允许用户手动点击「加载完整文件」的文本体积硬上限（16 MiB）。
	MaxPreviewForceFullTextBytes = 16 * 1024 * 1024
)

// ClosePanelAddMenu 关闭右侧面板顶部的「+」添加菜单、开始页浮层以及预览顶栏下拉文件树浮层。
func (a *App) ClosePanelAddMenu() {
	a.Panels.PanelAddMenuOpen = false
	a.Panels.PanelAddMenuIdx = -1
	a.Panels.StartPane.CloseMenus()
	a.ClosePreviewTreePopovers()
}

// InsertPanelTab 插入新建面板标签：若当前停在开始页（或只剩开始页），原地替换它，不并排留空开始页。
func (a *App) InsertPanelTab(tab *PanelTab) {
	if cur := a.ActivePanelTab(); cur != nil && cur.Kind == PanelStart {
		for i, existing := range a.Panels.PanelTabs {
			if existing.Id == cur.Id {
				a.Panels.PanelTabs[i] = tab
				a.Panels.ActivePanelTabID = tab.Id
				return
			}
		}
	}
	if len(a.Panels.PanelTabs) == 1 && a.Panels.PanelTabs[0].Kind == PanelStart {
		a.Panels.PanelTabs[0] = tab
		a.Panels.ActivePanelTabID = tab.Id
		return
	}
	a.Panels.PanelTabs = append(a.Panels.PanelTabs, tab)
	a.Panels.ActivePanelTabID = tab.Id
}

// DropActiveStartTab 在从开始页切换到已打开的单实例面板时顺手移除该开始页标签。
func (a *App) DropActiveStartTab() {
	cur := a.ActivePanelTab()
	if cur == nil || cur.Kind != PanelStart {
		return
	}
	for i, existing := range a.Panels.PanelTabs {
		if existing.Id == cur.Id {
			a.Panels.PanelTabs = append(a.Panels.PanelTabs[:i], a.Panels.PanelTabs[i+1:]...)
			return
		}
	}
}

// ActivePanelTab 返回当前激活的右侧面板标签页（越界时回退到首标签）。
// DeliveryTurnPrefix 提取交付轮次键中跨重启稳定的「delivery-t<N>-」前缀，规避内存消息自增 ID 重启后漂移。
func DeliveryTurnPrefix(turnKey string) string {
	idx := strings.Index(turnKey, "delivery-t")
	if idx < 0 {
		return ""
	}
	rest := turnKey[idx+len("delivery-t"):]
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return ""
	}
	return "delivery-t" + rest[:dash+1]
}

// RestoredReviewInputs 封装在 UI 主线程采集好的审核面板补算输入，供后台协程安全执行而不触碰 App 主线程字段。
type RestoredReviewInputs struct {
	SessionID string
	CWD       string
	TurnKey   string
	mgr       *filechanges.Manager
	store     *session.Store
	uiRefs    []*llm.FileChangeRef
}

// CaptureRestoredReviewInputs 在 UI 主线程捕获离线审核面板补算所需的不可变句柄与当前视图变更引用。
func (a *App) CaptureRestoredReviewInputs(sessionID, cwd, turnKey string) RestoredReviewInputs {
	if a == nil || sessionID == "" {
		return RestoredReviewInputs{}
	}
	in := RestoredReviewInputs{
		SessionID: sessionID,
		CWD:       cwd,
		TurnKey:   turnKey,
		mgr:       a.AgentRuntime.Workflow.FileChanges,
	}
	if a.RT != nil && a.RT.Data != nil {
		in.store = a.RT.Data.Store
	}
	if v := a.Views[sessionID]; v != nil && len(v.Messages) > 0 {
		in.uiRefs = collectRefsFromChatMessages(v.Messages, parseDeliveryTurnNum(turnKey))
	}
	return in
}

// BuildRestoredReviewSummary 在重启恢复审核变更面板且视口交付卡未水合时，利用已捕获引用或持久化消息库补算目标轮次文件摘要。
func BuildRestoredReviewSummary(in RestoredReviewInputs) filechanges.Summary {
	if in.SessionID == "" || in.mgr == nil {
		return filechanges.Summary{}
	}
	if len(in.uiRefs) > 0 {
		return in.mgr.CollectTurnSummary(in.SessionID, in.CWD, in.uiRefs)
	}
	if in.store != nil {
		if stored, err := in.store.Messages(context.Background(), in.SessionID); err == nil && len(stored) > 0 {
			if refs := collectRefsFromLLMMessages(stored, parseDeliveryTurnNum(in.TurnKey)); len(refs) > 0 {
				return in.mgr.CollectTurnSummary(in.SessionID, in.CWD, refs)
			}
		}
	}
	return filechanges.Summary{}
}

func parseDeliveryTurnNum(turnKey string) int {
	if pref := DeliveryTurnPrefix(turnKey); pref != "" {
		numStr := strings.TrimSuffix(strings.TrimPrefix(pref, "delivery-t"), "-")
		if n, err := strconv.Atoi(numStr); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func collectRefsFromChatMessages(msgs []*ChatMessage, wantTurn int) []*llm.FileChangeRef {
	turn := 0
	var matched, latest []*llm.FileChangeRef
	var cur []*llm.FileChangeRef
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if wantTurn > 0 && turn == wantTurn {
			matched = append([]*llm.FileChangeRef(nil), cur...)
		}
		latest = append([]*llm.FileChangeRef(nil), cur...)
		cur = nil
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if m.Mine && m.Delivery == nil && m.Peer == nil {
			flush()
			turn++
			continue
		}
		if m.FileChanges != nil && (len(m.FileChanges.IDs) > 0 || m.FileChanges.Warning != "") {
			cur = append(cur, m.FileChanges)
		}
		for _, tc := range m.ToolCalls {
			if tc != nil && tc.Changes != nil && (len(tc.Changes.IDs) > 0 || tc.Changes.Warning != "") {
				cur = append(cur, tc.Changes)
			}
		}
	}
	flush()
	if len(matched) > 0 {
		return matched
	}
	return latest
}

func collectRefsFromLLMMessages(msgs []llm.Message, wantTurn int) []*llm.FileChangeRef {
	turn := 0
	var matched, latest []*llm.FileChangeRef
	var cur []*llm.FileChangeRef
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if wantTurn > 0 && turn == wantTurn {
			matched = append([]*llm.FileChangeRef(nil), cur...)
		}
		latest = append([]*llm.FileChangeRef(nil), cur...)
		cur = nil
	}
	for i := range msgs {
		m := &msgs[i]
		if m.Role == llm.RoleUser && !m.IsToolResultOnly() && !m.Synthetic && !m.MidTurn && !m.Steered {
			flush()
			turn++
			continue
		}
		if m.FileChanges != nil && (len(m.FileChanges.IDs) > 0 || m.FileChanges.Warning != "") {
			cur = append(cur, m.FileChanges)
		}
		for j := range m.Content {
			if c := m.Content[j].Changes; c != nil && (len(c.IDs) > 0 || c.Warning != "") {
				cur = append(cur, c)
			}
		}
	}
	flush()
	if len(matched) > 0 {
		return matched
	}
	return latest
}

func (a *App) ActivePanelTab() *PanelTab {
	for _, tab := range a.Panels.PanelTabs {
		if tab.Id == a.Panels.ActivePanelTabID {
			return tab
		}
	}
	if len(a.Panels.PanelTabs) > 0 {
		a.Panels.ActivePanelTabID = a.Panels.PanelTabs[0].Id
		return a.Panels.PanelTabs[0]
	}
	return nil
}

// FindPanelTabByKind 查找首个指定类型的右侧面板标签页。
func (a *App) FindPanelTabByKind(kind PanelTabKind) *PanelTab {
	for _, tab := range a.Panels.PanelTabs {
		if tab.Kind == kind {
			return tab
		}
	}
	return nil
}

type FileClipboard struct {
	Paths []string
	Cut   bool
}

type FileDeleteConfirmState struct {
	St    *FilesPanelState
	Paths []string
}

type FileConflictConfirmState struct {
	St     *FilesPanelState
	Srcs   []string
	DstDir string
	Cut    bool
	Name   string
}

type PanelHeaderState struct {
	Maximized         bool
	RevealActiveTab   bool
	LastActiveTabID   int
	LastTabCount      int
	LastActiveLabel   string
	LastPanelOpen     bool
	LastMaximized     bool
	LastMaxMoving     bool
	LastScrollMaxX    float32
	LastScrollViewW   float32
	LastWheelAt       time.Time
	NativeSideways    bool
	WheelTargetX      float32
	WheelActive       bool
	MiddleDownTabID   int
	PendingCloseTabID int
}

type TerminalCloseConfirmState struct {
	TabID  int
	Title  string
	Popout *PanelPopoutWindow
}

type TerminalRenameState struct {
	TabID        int
	Draft        string
	InputHandle  ui.Element
	FocusPending bool
}

type SkinStudioState struct {
	Store     *skinstudio.Store
	View      skinstudio.View
	LoadErr   error
	ActionErr error

	OverrideKey string
	OverrideRev int
	OverrideVal *theme.SkinOverride

	DialogOpen            bool
	SuppressBackdropPress bool
	RailBtnHandle         ui.Element
	RailHovered           bool
	RailHoverSig          *ui.Signal[bool]
	QuickPopoverOpen      bool
	QuickSuppressed       bool
	QuickHoverSince       time.Time
	QuickLeaveSince       time.Time
	QuickScroll           *ui.ScrollState
	Scroll                *ui.ScrollState
	SaveDialogOpen        bool
	SaveName              string
	SaveInputHandle       ui.Element
	SaveFocusPending      bool
	ImportDialogOpen      bool
	ImportSource          string
	ImportInputHandle     ui.Element
	ImportFocusPend       bool
	RemoveConfirm         *skinstudio.StudioSkin
}

// DismissQuickPopover 立即关闭左侧栏换肤工坊悬停快捷浮层并清零悬停计时。
func (s *SkinStudioState) DismissQuickPopover() {
	s.QuickPopoverOpen, s.QuickHoverSince, s.QuickLeaveSince = false, time.Time{}, time.Time{}
}

// OpenImageLightboxFor 在指定窗格所属窗口的 WindowScope 中打开全屏图片灯箱并关闭该窗口内的临时弹层。
func (a *App) OpenImageLightboxFor(paneID string, images []LightboxImage, index int) {
	if a == nil {
		return
	}
	a.WindowForPaneID(paneID).OpenImageLightbox(paneID, images, index)
}

// EnsureSessionPanel 返回会话唯一的运行态面板槽，仅在首次创建时读取偏好宽度。
func (a *App) EnsureSessionPanel(sessionID string) *SessionPanelState {
	if panel := a.Panels.SessionPanels[sessionID]; panel != nil {
		return panel
	}
	if a.Panels.SessionPanels == nil {
		a.Panels.SessionPanels = make(map[string]*SessionPanelState)
	}
	panel := &SessionPanelState{Width: a.Prefs.PanelSessions[sessionID].Width}
	a.Panels.SessionPanels[sessionID] = panel
	return panel
}

// PanelWindowSyncer 封装同时需要通知弹出窗口重绘与同步当前会话面板持久化的跨大域能力。
type PanelWindowSyncer interface {
	NotifyPopoutWindows()
	SyncCurrentSessionPanelPersistence()
}

// PanelRefresher 封装文件面板重绑定、Git 面板刷新与预览面板变更刷新的跨大域工作区面板刷新能力。
type PanelRefresher interface {
	RebindFilesPanel(st *FilesPanelState, cwd string, extra []string, force bool)
	RefreshGitPanel(st *GitPanelState)
	RefreshPreviewIfChanged(st *PreviewPanelState)
}
