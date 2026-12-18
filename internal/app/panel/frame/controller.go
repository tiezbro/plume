// controller.go 定义面板容器唯一运行态编排器 Controller、纯值快照模型、构造装配以及只读状态查询入口。
package frame

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/frame/startpane"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

const (
	externalPluginPanelPrefix = "ext:"
	panelSkinStudioKind       = state.PanelTabKind("skinstudio")
)

// PanelHeaderState 维护右侧面板顶栏全屏态、激活标签显露、滚轮横滑惯性与中键延迟关闭瞬态（主线程独占，零锁）。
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

// PluginPanelMeta 缓存动态插件面板在停用或重连前的最后展示元信息（主线程独占，零锁）。
type PluginPanelMeta struct {
	Title string
	Icon  *ui.SVG
}

// OpenRequest 描述向 Controller.Open 提交的面板标签打开或单实例复用请求。
type OpenRequest struct {
	Kind           state.PanelTabKind
	Scope          statewf.PanelOwnerKey
	Key            string
	Title          string
	Icon           *ui.SVG
	RestoreVersion int
	InitialBlob    json.RawMessage
	Multiple       bool
	OpenPanel      bool
	Background     bool
	SkipRestore    bool
	SkipPersist    bool
	SkipNotify     bool
}

// LayoutSnapshot 是指定会话面板布局的不可变纯值快照，所有切片均为独立副本，绝不泄露内部可变状态。
type LayoutSnapshot struct {
	Scope         statewf.PanelOwnerKey
	Open          bool
	Maximized     bool
	Width         float32
	VerticalShare float32
	ActiveTabID   int
	ActiveKey     string
	Tabs          []statewf.PanelTabRef
	Detached      []statewf.PanelTabRef
	DeferredCount int
}

type scopeLayout struct {
	Open              bool
	Maximized         bool
	Width             float32
	VerticalShare     float32
	VertDragActive    bool
	VertDragStartH    float32
	VertDragDeltaY    float32
	Tabs              []statewf.PanelTabRef
	ActiveTabID       int
	DeferredTabs      []state.SavedPanelTab
	DeferredOpen      bool
	DeferredActiveKey string
	Hydrated          bool
}

type detachedTab struct {
	Ref         statewf.PanelTabRef
	OriginOwner statewf.PanelOwnerKey
	Title       string
	Icon        *ui.SVG
	MountSeq    uint64
	NewWebView  func(mygo.WebViewOptions) (*mygo.WebView, error)
}

type tabShellMeta struct {
	Title       string
	Icon        *ui.SVG
	StartScroll *ui.ScrollState
	MountSeq    uint64
}

// panelClosingGhost 暂存关闭最后一个停靠标签页后、面板收起动画期间用于平滑退场的展示快照，
// 防止第 1 帧蒸发变白与顶栏标签/+ 号闪灭瞬移；待折叠完成、重开、切会话或兜底定时器触发时幂等释放。
type panelClosingGhost struct {
	sessionID   string
	tab         statewf.PanelTabRef
	slots       []panelHeaderSlot
	activeKey   panelHeaderSlotKey
	showPopout  bool
	cancelFlush func()
}

type startSectionsCollector func(
	*state.StartPaneState,
	*startpane.HarvestCache,
	string,
	string,
	state.StartPanePluginSnapshot,
	startpane.CollectCallbacks,
) []startpane.SectionSnapshot

// Controller 是右侧多标签面板容器的唯一运行态编排器（主线程独占，零锁，不持有 *state.App）。
type Controller struct {
	bound          bool
	rt             *state.Runtime
	signals        *kit.UISignals
	prefs          *state.Preferences
	agentRuntime   *state.AgentRuntimeState
	hostBridge     *state.HostBridgeState
	settings       *state.SettingsUIState
	composer       *state.ComposerUIState
	workspace      *state.WorkspaceUIState
	sidebarResizer *kit.EdgeResizerState
	chatSplit      *state.ChatSplitState
	mainWin        *state.WindowScope
	host           *Host

	currentID            func() string
	sidebarOpen          func() bool
	sessions             func() []session.Summary
	views                func() map[string]*state.SessionView
	currentWindow        func() *state.WindowScope
	activePane           func() *state.ChatPane
	activeSessionID      func() string
	activeStageSessionID func() string
	currentProject       func() *project.Project
	currentSessionCWD    func() string
	findSession          func(string) (session.Summary, bool)
	hasProjectDialog     func() bool
	isChatWorkspacePath  func(string) bool
	isSplitStageActive   func() bool
	pushToast            func(ui.Toast)
	reduceMotion         func() bool
	savePreferences      func()
	sessionCWD           func(string) string

	openFilesPanel            func()
	buildFilesPane            func(statewf.PanelTabRef)
	rebindFilesTab            func(tabID int, cwd string, extra []string, force bool)
	handleFilesDropForTab     func(tabID int, paths []string) bool
	openGitPanel              func()
	buildGitPane              func(statewf.PanelTabRef)
	refreshGitTab             func(tabID int, cwd string, force bool)
	openFilePreview           func(string)
	buildPreviewPane          func(statewf.PanelTabRef)
	buildReviewPane           func(statewf.PanelTabRef)
	refreshPreviewTab         func(tabID int)
	openPlanPanel             func(string, string, string, string, string)
	buildPlanPane             func(statewf.PanelTabRef)
	startTerminalTab          func(statewf.PanelTabRef, string)
	focusTerminalTabFn        func(tabID int) bool
	terminalNeedsCloseConfirm func(tabID int) bool
	openTerminalRenameDialog  func(tabID int)
	buildTerminalPaneLive     func(statewf.PanelTabRef, func() float32)
	collectStartSections      startSectionsCollector

	activeScope        statewf.PanelOwnerKey
	layouts            map[string]*scopeLayout
	detached           map[int]*detachedTab
	tabShell           map[int]*tabShellMeta
	leaves             map[state.PanelTabKind]statewf.LeafPanel
	panelHandle        ui.Element
	panelLastBodyW     float32
	closingGhost       *panelClosingGhost
	maxMovingFn        func() bool
	maxMovingSeq       uint64
	resizer            kit.EdgeResizerState
	tabScroll          *ui.ScrollState
	header             PanelHeaderState
	addMenuOpen        bool
	addMenuIdx         int
	addBtnHandle       ui.Element
	addMenuHandle      ui.Element
	startPane          statewf.StartPaneState
	pluginMeta         map[string]PluginPanelMeta
	pendingTermFocusID int
	reconcileScheduled bool
	startHarvest       startpane.HarvestCache
	nextTabID          int
	nextMountSeq       uint64
}

// NewController 创建并初始化右侧面板容器唯一运行态编排器，自动装配内置叶子面板实现并接线默认宿主回调。
func NewController(a *state.App, h *Host) *Controller {
	host := h.orEmpty()
	ensureLeafHosts(host)
	initSID := ""
	if a != nil {
		initSID = strings.TrimSpace(a.CurrentID)
	}
	ctrl := &Controller{
		host:        host,
		activeScope: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: initSID},
		layouts:     map[string]*scopeLayout{},
		detached:    map[int]*detachedTab{},
		tabShell:    map[int]*tabShellMeta{},
		leaves:      map[state.PanelTabKind]statewf.LeafPanel{},
		pluginMeta:  map[string]PluginPanelMeta{},
		addMenuIdx:  -1,
	}
	if h != nil {
		h.Ctrl = ctrl
	}
	ctrl.bindApp(a)
	ctrl.registerBuiltinLeaves(a)
	ctrl.wireLeafHosts(a)
	return ctrl
}

func (c *Controller) bindApp(a *state.App) {
	if a == nil {
		c.signals = &kit.UISignals{}
		c.prefs = &state.Preferences{}
		c.agentRuntime = &state.AgentRuntimeState{}
		c.hostBridge = &state.HostBridgeState{}
		c.settings = &state.SettingsUIState{}
		c.composer = &state.ComposerUIState{}
		c.workspace = &state.WorkspaceUIState{}
		c.sidebarResizer = &kit.EdgeResizerState{}
		c.chatSplit = &state.ChatSplitState{}
		c.currentID = func() string { return "" }
		c.sidebarOpen = func() bool { return false }
		c.sessions = func() []session.Summary { return nil }
		c.views = func() map[string]*state.SessionView { return nil }
		c.currentWindow = func() *state.WindowScope { return nil }
		c.activePane = func() *state.ChatPane { return nil }
		c.activeSessionID = func() string { return "" }
		c.activeStageSessionID = func() string { return "" }
		c.currentProject = func() *project.Project { return nil }
		c.currentSessionCWD = func() string { return "" }
		c.findSession = func(string) (session.Summary, bool) { return session.Summary{}, false }
		c.hasProjectDialog = func() bool { return false }
		c.isChatWorkspacePath = func(string) bool { return false }
		c.isSplitStageActive = func() bool { return false }
		c.pushToast = func(ui.Toast) {}
		c.reduceMotion = func() bool { return false }
		c.savePreferences = func() {}
		c.sessionCWD = func(string) string { return "" }
		return
	}

	c.bound = true
	c.rt = a.RT
	c.signals = &a.Signals
	c.prefs = &a.Prefs
	c.agentRuntime = &a.AgentRuntime
	c.hostBridge = &a.Host
	c.settings = &a.Settings
	c.composer = &a.Composer
	c.workspace = &a.Workspace
	c.sidebarResizer = &a.SidebarResizer
	c.chatSplit = &a.ChatSplit
	c.mainWin = a.MainWindow()
	c.activeScope = statewf.PanelOwnerKey{
		WindowID:  state.MainWindowID,
		SessionID: strings.TrimSpace(a.CurrentID),
	}

	c.currentID = func() string { return a.CurrentID }
	c.sidebarOpen = func() bool { return a.SidebarOpen }
	c.sessions = func() []session.Summary { return a.Sessions }
	c.views = func() map[string]*state.SessionView { return a.Views }
	c.currentWindow = a.CurrentWindow
	c.activePane = a.ActivePane
	c.activeSessionID = a.ActiveSessionID
	c.activeStageSessionID = a.ActiveStageSessionID
	c.currentProject = a.CurrentProject
	c.currentSessionCWD = a.CurrentSessionCWD
	c.findSession = a.FindSession
	c.hasProjectDialog = a.HasProjectDialog
	c.isChatWorkspacePath = a.IsChatWorkspacePath
	c.isSplitStageActive = a.IsSplitStageActive
	c.pushToast = a.PushToast
	c.reduceMotion = a.ReduceMotion
	c.savePreferences = a.SavePreferences
	c.sessionCWD = a.SessionCWD

	host := c.host
	c.openFilesPanel = func() { files.OpenFilesPanel(a, host.Files) }
	c.buildFilesPane = func(ref statewf.PanelTabRef) { files.BuildFilesPane(a, host.Files, ref) }
	c.rebindFilesTab = func(tabID int, cwd string, extra []string, force bool) {
		files.RebindTab(a, host.Files, tabID, cwd, extra, force)
	}
	c.handleFilesDropForTab = func(tabID int, paths []string) bool {
		return files.HandleDropCopyForTab(a, host.Files, tabID, paths)
	}
	c.openGitPanel = func() { git.OpenGitPanel(a, host.Git) }
	c.buildGitPane = func(ref statewf.PanelTabRef) { git.BuildGitPane(a, host.Git, ref) }
	c.refreshGitTab = func(tabID int, cwd string, force bool) {
		git.RefreshTab(a, host.Git, tabID, cwd, force)
	}
	c.openFilePreview = func(path string) { preview.OpenFilePreview(a, host.Preview, path) }
	c.buildPreviewPane = func(ref statewf.PanelTabRef) { preview.BuildPreviewPane(a, host.Preview, ref) }
	c.buildReviewPane = func(ref statewf.PanelTabRef) { preview.BuildReviewPane(a, host.Preview, ref) }
	c.refreshPreviewTab = func(tabID int) { preview.RefreshTabIfChanged(a, host.Preview, tabID) }
	c.openPlanPanel = func(sid, reqID, title, fp, md string) {
		plan.OpenPlanPanel(a, host.Plan, sid, reqID, title, fp, md)
	}
	c.buildPlanPane = func(ref statewf.PanelTabRef) { plan.BuildPlanPane(a, host.Plan, ref) }
	c.startTerminalTab = func(ref statewf.PanelTabRef, dir string) {
		terminal.StartTab(a, host.Terminal, ref, dir)
	}
	c.focusTerminalTabFn = func(tabID int) bool {
		return terminal.FocusTab(a, host.Terminal, tabID)
	}
	c.terminalNeedsCloseConfirm = func(tabID int) bool {
		return terminal.NeedsCloseConfirm(a, host.Terminal, tabID)
	}
	c.openTerminalRenameDialog = func(tabID int) {
		terminal.OpenRenameDialog(a, host.Terminal, tabID)
	}
	c.buildTerminalPaneLive = func(ref statewf.PanelTabRef, frozenW func() float32) {
		terminal.BuildTerminalPaneLive(a, host.Terminal, ref, frozenW)
	}
	c.collectStartSections = func(
		sp *state.StartPaneState,
		cache *startpane.HarvestCache,
		sid, cwd string,
		snap state.StartPanePluginSnapshot,
		cb startpane.CollectCallbacks,
	) []startpane.SectionSnapshot {
		return startpane.CollectAllSections(a, sp, cache, sid, cwd, snap, cb)
	}
}

func ensureLeafHosts(h *Host) {
	if h == nil {
		return
	}
	if h.Files == nil {
		h.Files = &files.Host{}
	}
	if h.Git == nil {
		h.Git = &git.Host{}
	}
	if h.Plan == nil {
		h.Plan = &plan.Host{}
	}
	if h.Preview == nil {
		h.Preview = &preview.Host{}
	}
	if h.Terminal == nil {
		h.Terminal = &terminal.Host{}
	}
}

func (c *Controller) registerBuiltinLeaves(a *state.App) {
	c.leaves[state.PanelFiles] = files.NewLeaf(a, c.host.Files)
	c.leaves[state.PanelGit] = git.NewLeaf(a, c.host.Git)
	prevLeaf := preview.NewLeaf(a, c.host.Preview)
	c.leaves[state.PanelPreview] = prevLeaf
	c.leaves[state.PanelReview] = prevLeaf
	c.leaves[state.PanelTerminal] = terminal.NewLeaf(a, c.host.Terminal)
	c.leaves[state.PanelPlan] = plan.NewLeaf(a, c.host.Plan)
}

// RegisterLeaf 注册或替换指定面板种类的 statewf.LeafPanel 实现（传 nil 表示取消注册），便于扩展或测试注入替身。
func (c *Controller) RegisterLeaf(kind state.PanelTabKind, leaf statewf.LeafPanel) {
	if c == nil || kind == "" {
		return
	}
	if c.leaves == nil {
		c.leaves = map[state.PanelTabKind]statewf.LeafPanel{}
	}
	if leaf == nil {
		delete(c.leaves, kind)
		return
	}
	c.leaves[kind] = leaf
}

// LayoutSnapshot 返回指定会话面板布局的不可变纯值快照（切片独立复制），绝不泄露内部可变引用。
func (c *Controller) LayoutSnapshot(sessionID string) LayoutSnapshot {
	if c == nil {
		return LayoutSnapshot{}
	}
	sid := strings.TrimSpace(sessionID)
	scope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sid}
	if sid == c.activeScope.SessionID {
		scope = c.activeScope
	}
	snap := LayoutSnapshot{Scope: scope}
	if layout := c.layouts[sid]; layout != nil {
		snap.Open = layout.Open
		snap.Maximized = layout.Maximized
		snap.Width = layout.Width
		snap.VerticalShare = layout.VerticalShare
		snap.ActiveTabID = layout.ActiveTabID
		snap.Tabs = slices.Clone(layout.Tabs)
		snap.DeferredCount = len(layout.DeferredTabs)
		for _, ref := range layout.Tabs {
			if ref.ID == layout.ActiveTabID {
				snap.ActiveKey = ref.Key
				break
			}
		}
	}
	for _, id := range c.sortedDetachedIDs() {
		dt := c.detached[id]
		if dt != nil && dt.OriginOwner.SessionID == sid {
			snap.Detached = append(snap.Detached, dt.Ref)
		}
	}
	return snap
}

// CurrentScope 返回当前主窗口激活的面板归属键。
func (c *Controller) CurrentScope() statewf.PanelOwnerKey {
	if c == nil {
		return statewf.PanelOwnerKey{WindowID: state.MainWindowID}
	}
	return c.activeScope
}

// IsPanelOpen 报告当前激活作用域的右侧面板是否处于展开状态。
func (c *Controller) IsPanelOpen() bool {
	if c == nil {
		return false
	}
	if layout := c.layouts[c.activeScope.SessionID]; layout != nil {
		return layout.Open
	}
	return false
}

// IsMaximized 报告当前激活作用域的右侧面板是否处于全屏最大化状态。
func (c *Controller) IsMaximized() bool {
	if c == nil {
		return false
	}
	return c.IsPanelOpen() && c.header.Maximized
}

// IsDraggingResizer 报告右侧面板水平调宽分隔条当前是否正在拖拽。
func (c *Controller) IsDraggingResizer() bool {
	return c != nil && c.resizer.IsDragging()
}

// isPanelWidthTransitioning 报告右侧面板宽度当前是否正处于拖拽或全屏展开/折叠过渡中，
// 供超大软换行代码预览在编辑器正文层局部冻结折行（顶栏与其他面板仍实时跟随宽度）。
func (c *Controller) isPanelWidthTransitioning() bool {
	if c == nil {
		return false
	}
	if c.resizer.IsDragging() {
		return true
	}
	return c.maxMovingFn != nil && c.maxMovingFn()
}

// LastPanelBodyWidth 返回上一次非拖拽/非动画稳态测量到的面板正文宽度。
func (c *Controller) LastPanelBodyWidth() float32 {
	if c == nil {
		return 0
	}
	return c.panelLastBodyW
}

// ActiveTab 返回当前激活作用域的激活停靠标签引用；无标签时返回 false。
func (c *Controller) ActiveTab() (statewf.PanelTabRef, bool) {
	if c == nil {
		return statewf.PanelTabRef{}, false
	}
	return c.activeTabInLayout(c.layouts[c.activeScope.SessionID])
}

// TabByID 在停靠布局与已弹出表中按 tabID 查找对应标签引用。
func (c *Controller) TabByID(tabID int) (statewf.PanelTabRef, bool) {
	if c == nil || tabID <= 0 {
		return statewf.PanelTabRef{}, false
	}
	if dt := c.detached[tabID]; dt != nil {
		return dt.Ref, true
	}
	for _, layout := range c.layouts {
		if layout == nil {
			continue
		}
		for _, ref := range layout.Tabs {
			if ref.ID == tabID {
				return ref, true
			}
		}
	}
	return statewf.PanelTabRef{}, false
}

// HasPopoutTab 报告指定 tabID 当前是否处于已弹出至独立窗口状态。
func (c *Controller) HasPopoutTab(tabID int) bool {
	return c != nil && tabID > 0 && c.detached[tabID] != nil
}

func (c *Controller) isContractPluginKind(kind state.PanelTabKind) bool {
	return kind != "" && !isBuiltinPanelKind(kind) && c.leafForKind(kind) == nil
}

// TabMountSeq 返回指定契约插件标签当前的单调挂载世代号（非插件或未知标签返回 0）。
func (c *Controller) TabMountSeq(tabID int) uint64 {
	if c == nil || tabID <= 0 {
		return 0
	}
	if dt := c.detached[tabID]; dt != nil && dt.MountSeq > 0 {
		return dt.MountSeq
	}
	if meta := c.tabShell[tabID]; meta != nil {
		return meta.MountSeq
	}
	return 0
}

// StartPane 返回容器独占持有的「开始」页瞬态状态指针。
func (c *Controller) StartPane() *statewf.StartPaneState {
	if c == nil {
		return nil
	}
	return &c.startPane
}

// HasStartPaneMenuOpen 报告开始页自定义分区或插件子菜单是否处于展开态。
func (c *Controller) HasStartPaneMenuOpen() bool {
	return c != nil && c.startPane.HasOpenMenu()
}

// HasAddMenuOpen 报告右侧面板顶栏「+」添加菜单是否处于展开态。
func (c *Controller) HasAddMenuOpen() bool {
	return c != nil && c.addMenuOpen
}

// PanelHandle 返回右侧面板主壳元素句柄（供焦点与布局测试查询）。
func (c *Controller) PanelHandle() ui.Element {
	if c == nil {
		return ui.Element{}
	}
	return c.panelHandle
}

// AddBtnHandle 返回顶栏新建面板按钮元素句柄（供稳定性测试查询）。
func (c *Controller) AddBtnHandle() ui.Element {
	if c == nil {
		return ui.Element{}
	}
	return c.addBtnHandle
}

// TabScroll 返回顶栏标签条横向滚动状态指针。
func (c *Controller) TabScroll() *ui.ScrollState {
	if c == nil {
		return nil
	}
	return kit.EnsureScroll(&c.tabScroll)
}

// HeaderState 返回面板顶栏瞬态状态指针。
func (c *Controller) HeaderState() *PanelHeaderState {
	if c == nil {
		return nil
	}
	return &c.header
}

// MainTabIDsByKind 返回主窗口当前作用域中指定种类的全部停靠标签 ID。
func (c *Controller) MainTabIDsByKind(kind state.PanelTabKind) []int {
	if c == nil {
		return nil
	}
	layout := c.layouts[c.activeScope.SessionID]
	if layout == nil || len(layout.Tabs) == 0 {
		return nil
	}
	var ids []int
	for _, ref := range layout.Tabs {
		if ref.Kind == string(kind) {
			ids = append(ids, ref.ID)
		}
	}
	return ids
}

// VisibleTabIDsByKind 返回当前可见（主窗展开激活 + 全部已弹出）的指定种类标签 ID（升序）。
func (c *Controller) VisibleTabIDsByKind(kind state.PanelTabKind) []int {
	if c == nil {
		return nil
	}
	var ids []int
	if layout := c.layouts[c.activeScope.SessionID]; layout != nil && layout.Open {
		if act, ok := c.activeTabInLayout(layout); ok && act.Kind == string(kind) {
			ids = append(ids, act.ID)
		}
	}
	for _, id := range c.sortedDetachedIDs() {
		if dt := c.detached[id]; dt != nil && dt.Ref.Kind == string(kind) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
