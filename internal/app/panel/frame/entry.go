// entry.go 定义 frame 包最小单轨 Host 契约、布局响应式配置类型以及委派给 Controller 的全部对外公开入口。
package frame

import (
	"math"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	diagpanel "plume/internal/app/panel/frame/diagnostics"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

// PluginSlotsHost 定义右侧面板框架访问插件面板目录、渲染、生命周期与终端接管所需的最小槽位回调。
type PluginSlotsHost struct {
	PluginPanelSpecs         func(m locales.Messages) []stateplugins.PluginPanelSpec
	HasPluginPanelKind       func(kind string) bool
	BuildPluginPanelBody     func(m locales.Messages, req stateplugins.PanelBodyReq)
	PanelTabMeta             func(tabID int, kind string, m locales.Messages) (stateplugins.PanelTabMeta, bool)
	InterceptClosePanelTab   func(tabID int, kind string, confirmClose func()) bool
	BuildPluginPanelOverlays func(m locales.Messages)
	PanelConsumesEscape      func(tabID int, kind string) bool
	CleanupPanelTab          func(tabID int, kind string)
	CleanupDocumentViewer    func(viewerID string)
	OpenTerminal             func(req stateplugins.TerminalOpenReq) (bool, error)
	HasRailPage              func(pageID string) bool
}

// Host 定义右侧面板框架所需的最小跨大域回调、唯一运行态编排器 Controller 以及内置叶子面板子 Host。
type Host struct {
	Ctrl *Controller

	Files    *files.Host
	Git      *git.Host
	Plan     *plan.Host
	Preview  *preview.Host
	Terminal *terminal.Host

	PluginSlotsHost

	ClosePopoutWindowByTabID func(tabID int, disposeTab bool)
	FocusPopoutWindowByTabID func(tabID int) bool
	PopoutPanelTab           func(tabID int)
	OnPopoutSessionAdopted   func(oldSID, newSID string)
	SyncStageGeometry        func()
	OnPanelTabMountSeq       func(tabID int, kind, windowID string, popout bool, mountSeq uint64)
	UpdateExtraLeafOwner     func(kind state.PanelTabKind, tabID int, owner statewf.PanelOwnerKey)
	SessionTitleByID         func(id string) string
	StopSession              func(sessionID string)

	// 开始页搜索/网址导航与 11 类会话动态分区跨大域回调。
	OpenBrowserOmnibox      func(sessionID, cwd, raw string)
	OpenURL                 func(rawURL, sessionID string, forceExternal bool) error
	OpenFilePreview         func(filePath string)
	OpenPlanPanel           func(sessionID, reqID, title, filePath, md string)
	OpenImagesLightbox      func(imgs []llm.Content, index int)
	OpenPluginMarket        func()
	OpenRailPage            func(pageID string)
	CollectStartPanePlugins func(sessionID, cwd string, m locales.Messages) state.StartPanePluginSnapshot
	OpenPullRequest         func(prKey string)
	OpenSubagentTask        func(sessionID, taskID string)
	OpenSideChatSession     func(parentID, sideID string)
	OpenPreviewArtifact     func(sessionID, snapID string)
	OpenSession             func(sessionID string)
	OpenPluginSlot          func(pluginID, slotID string)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// Controller 返回挂载在 Host 上的唯一面板容器运行态编排器，未显式初始化时按需惰性创建（兼容独立测试）。
func (h *Host) Controller(a *state.App) *Controller {
	if h == nil {
		return NewController(a, nil)
	}
	if h.Ctrl == nil {
		h.Ctrl = NewController(a, h)
	}
	return h.Ctrl
}

func (c *Controller) hasDiagnosticsModalOpen() bool {
	return c != nil && c.agentRuntime != nil && (c.agentRuntime.JobsPanel.ConfirmForceKill != nil || c.agentRuntime.JobsPanel.FullLogDrawerOpen)
}

func (c *Controller) hasDiagnosticsPopoverOpen() bool {
	return c != nil && c.agentRuntime != nil && (c.agentRuntime.TracePanel.FilterMenuOpen || c.agentRuntime.TracePanel.Export.MenuOpen)
}

// AddTerminalTab 打开面板并新建一个终端标签页（或委托给已启用终端插件）。
func AddTerminalTab(a *state.App, h *Host) {
	h.Controller(a).addTerminalTab()
}

// PrepareRestoredTracePanel 为重启恢复的调用轨迹面板绑定会话并触发异步轨迹刷新。
func PrepareRestoredTracePanel(a *state.App, h *Host, sessionID string) {
	if a == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = a.CurrentID
	}
	if sid == "" {
		return
	}
	h.Controller(a).prepareRestoredTracePanel(sid)
}

// PanelLiveLayout 描述右侧并排面板的响应式几何源，拖拽调宽或开合滑行期间仅更新样式而不重建正文子树。
type PanelLiveLayout struct {
	InnerPanelW    func() float32
	PanelProgress  func() float32
	MaxProgress    func() float32
	InCardHeader   bool
	Compact        func() bool
	ToggleRightPad func() float32
}

// PanelTopRowLiveLayout 描述 macOS 顶行右侧面板标签条的响应式几何源，拖拽调宽期间零重建保留横向滚动位置。
type PanelTopRowLiveLayout struct {
	PanelW        func() float32
	PanelProgress func() float32
	MaxProgress   func() float32
	LeftPad       func() float32
	RightPad      func() float32
	Compact       func() bool
	Trailing      func()
}

// BuildPanel 渲染右侧并排面板外壳与当前激活标签页正文。
func BuildPanel(a *state.App, h *Host, innerPanelW, panelProgress, maxProgress float32, inCardHeader, compact bool, toggleRightPad float32) {
	BuildPanelLive(a, h, PanelLiveLayout{
		InnerPanelW:    func() float32 { return innerPanelW },
		PanelProgress:  func() float32 { return panelProgress },
		MaxProgress:    func() float32 { return maxProgress },
		InCardHeader:   inCardHeader,
		Compact:        func() bool { return compact },
		ToggleRightPad: func() float32 { return toggleRightPad },
	})
}

// BuildPanelLive 按响应式几何源渲染右侧并排面板外壳与正文，消除拖拽改宽与开合过渡中的整树重建。
func BuildPanelLive(a *state.App, h *Host, live PanelLiveLayout) {
	h.Controller(a).buildPanelLive(live)
}

// BuildPanelAddMenu 渲染右侧面板顶栏“+”号新建面板弹出菜单浮层。
func BuildPanelAddMenu(a *state.App, h *Host) {
	h.Controller(a).buildPanelAddMenu()
}

// BuildPanelResizer 渲染对话区与右侧面板交界处的无外观拖拽调宽热区。
func BuildPanelResizer(
	a *state.App,
	h *Host,
	winW, sidebarW, panelW, minPanelW, maxPanelW, panelProgress, maxProgress, topInset float32,
	widthSig *ui.Signal[float32],
	activeSig *ui.Signal[bool],
) ui.Element {
	return h.Controller(a).buildPanelResizer(winW, sidebarW, panelW, minPanelW, maxPanelW, panelProgress, maxProgress, topInset, widthSig, activeSig)
}

// BuildPanelToggle 渲染钉在工作区右上角的右侧面板折叠切换按钮。
func BuildPanelToggle(a *state.App, h *Host, top, right float32) {
	h.Controller(a).buildPanelToggle(top, right)
}

// BuildPanelTopRow 渲染 macOS 顶行里右侧面板上方的标签条与右端操作区。
func BuildPanelTopRow(a *state.App, h *Host, panelW, panelProgress, maxProgress, leftPad, rightPad float32, compact bool) {
	BuildPanelTopRowLive(a, h, PanelTopRowLiveLayout{
		PanelW:        func() float32 { return panelW },
		PanelProgress: func() float32 { return panelProgress },
		MaxProgress:   func() float32 { return maxProgress },
		LeftPad:       func() float32 { return leftPad },
		RightPad:      func() float32 { return rightPad },
		Compact:       func() bool { return compact },
	})
}

// BuildPanelTopRowLive 按响应式几何源渲染 macOS 顶行面板标签条与右端操作区，避免拖拽改宽期间重建标签滚动条。
func BuildPanelTopRowLive(a *state.App, h *Host, live PanelTopRowLiveLayout) {
	h.Controller(a).buildPanelTopRowLive(live)
}

// BuildSinglePanelTabContent 渲染单个独立面板标签页正文（用于主面板或独立弹出窗口）。
func BuildSinglePanelTabContent(a *state.App, h *Host, ref statewf.PanelTabRef, frozenTermW float32) {
	h.Controller(a).buildSinglePanelTabContent(ref, nil, func() float32 { return frozenTermW })
}

// CloseAll 释放全部停靠与弹出面板标签占用的活资源（含终端、文件监听、预览媒体与插件状态）。
func CloseAll(a *state.App, h *Host) {
	h.Controller(a).CloseAll()
}

// CloseAddMenu 关闭右侧面板顶部的「+」添加菜单、开始页浮层以及预览顶栏下拉文件树浮层。
func CloseAddMenu(a *state.App, h *Host) {
	h.Controller(a).CloseAddMenu()
}

// ClosePanelTab 请求关闭指定标签页（按需弹出终端/插件关闭确认框）。
func ClosePanelTab(a *state.App, h *Host, id int) {
	h.Controller(a).Close(id, false)
}

// FinishPanelDrag 结束右侧面板宽度拖拽并在有改动时由 Controller 单点持久化一次。
func FinishPanelDrag(a *state.App, h *Host) {
	h.Controller(a).finishPanelDrag()
}

// FlushPendingPanelHeaderActions 触发插件目录双向对账并执行延迟挂起的顶栏关闭动作。
func FlushPendingPanelHeaderActions(a *state.App, h *Host) {
	h.Controller(a).flushPendingPanelHeaderActions()
}

// ForceClosePanelTab 跳过关闭确认直接移除并清理指定面板标签页。
func ForceClosePanelTab(a *state.App, h *Host, id int) {
	h.Controller(a).Close(id, true)
}

// HandleFilesExternalDrop 将外部拖入路径派发给当前激活的文件树标签页。
func HandleFilesExternalDrop(a *state.App, h *Host, paths []string) bool {
	return h.Controller(a).HandleFilesExternalDrop(paths)
}

// HandlePanelTabScrollInput 处理面板标签条的横向滚轮映射逻辑（供滚轮事件与单测共用）。
func HandlePanelTabScrollInput(a *state.App, h *Host, ev ui.ScrollEvent, reduced bool) bool {
	return h.Controller(a).handlePanelTabScrollInput(ev, reduced)
}

// LaunchPanelKind 启动内建或已启用插件声明的右侧面板类型。
func LaunchPanelKind(a *state.App, h *Host, kind state.PanelTabKind) {
	h.Controller(a).launchPanelKind(kind)
}

// NewTerminalTab 创建并启动一个新的内嵌终端标签页，返回其纯身份引用与成功标志。
func NewTerminalTab(a *state.App, h *Host) (statewf.PanelTabRef, bool) {
	return h.Controller(a).newTerminalTab()
}

// OpenPanel 展开右侧面板（无标签时自动创建开始页）。
func OpenPanel(a *state.App, h *Host) {
	h.Controller(a).openPanel()
}

// PanelConsumesEscapeWithHost 报告当前右侧面板内（含通过 Host 接入的插件面板）是否有优先消费 Escape 的聚焦控件或浮层。
func PanelConsumesEscapeWithHost(a *state.App, h *Host) bool {
	return h.Controller(a).ConsumesEscape()
}

// PanelFocusWithin 报告当前键盘焦点是否位于右侧面板容器或其激活标签内。
func PanelFocusWithin(a *state.App, h *Host) bool {
	return h.Controller(a).PanelFocusWithin()
}

// PanelWidthFor 计算当前窗口与侧栏宽度下右侧面板的显示宽度与拖拽上下限。
func PanelWidthFor(a *state.App, h *Host, windowWidth, sidebarWidth float32) (width, minWidth, maxWidth float32) {
	return h.Controller(a).panelWidthFor(windowWidth, sidebarWidth)
}

// PreserveSplitOpenState 在双分屏形态下稳定右侧单面板的展开态。
func PreserveSplitOpenState(a *state.App, h *Host, prevOpen, enteringSplit bool) {
	h.Controller(a).PreserveSplitOpenState(prevOpen, enteringSplit)
}

// ResetPanelHeaderTransient 重置顶栏滚轮、中键按压等瞬态交互状态。
func ResetPanelHeaderTransient(a *state.App, h *Host) {
	h.Controller(a).ResetHeaderTransient()
}

// SelectPanelTab 激活指定 ID 的面板标签页并按需聚焦终端。
func SelectPanelTab(a *state.App, h *Host, id int) {
	h.Controller(a).Select(id)
}

// SetPanelMaximized 切换当前会话右侧面板的全屏最大化状态。
func SetPanelMaximized(a *state.App, h *Host, maximized bool) {
	h.Controller(a).setPanelMaximized(maximized)
}

// SyncOpenPanelsWorkspace 在工作目录变化后同步已打开的文件树、Git 与预览标签页。
func SyncOpenPanelsWorkspace(a *state.App, h *Host, force bool) {
	h.Controller(a).SyncOpenPanelsWorkspace(force)
}

// TabLabelFor 使用给定语言包返回指定面板标签引用的顶栏显示标题。
func TabLabelFor(a *state.App, h *Host, ref statewf.PanelTabRef, m locales.Messages) string {
	return h.Controller(a).TabLabelFor(ref, m)
}

// TabLabel 使用当前全局语言返回指定面板标签引用的显示标题。
func TabLabel(a *state.App, h *Host, ref statewf.PanelTabRef) string {
	return h.Controller(a).TabLabelFor(ref, locales.In(i18n.Locale()))
}

// TabIconFor 返回指定面板标签引用的 Lucide 矢量图标。
func TabIconFor(a *state.App, h *Host, ref statewf.PanelTabRef) *ui.SVG {
	return h.Controller(a).TabIconFor(ref)
}

// TabTooltipFor 使用给定语言包返回指定面板标签引用的悬停提示文本。
func TabTooltipFor(a *state.App, h *Host, ref statewf.PanelTabRef, m locales.Messages) string {
	return h.Controller(a).TabTooltipFor(ref, m)
}

// TogglePanel 切换右侧面板的展开与收起状态。
func TogglePanel(a *state.App, h *Host) {
	h.Controller(a).togglePanel()
}

// TogglePanelKindShortcut 响应面板专属快捷键：已在目标面板则收起，否则打开或切过去。
func TogglePanelKindShortcut(a *state.App, h *Host, kind state.PanelTabKind) {
	h.Controller(a).togglePanelKindShortcut(kind)
}

// OpenTasksPanel 打开或定位到右侧「后台任务」单实例面板。
func OpenTasksPanel(a *state.App, h *Host, locateJobID string) {
	h.Controller(a).openTasksPanel(locateJobID)
}

// OpenTracePanel 打开或切换到指定会话的右侧「调用轨迹」单实例面板。
func OpenTracePanel(a *state.App, h *Host, sessionID string) {
	h.Controller(a).openTracePanel(sessionID)
}

// BuildDiagnosticsOverlays 挂载诊断面板（后台任务/调用轨迹）与插件标签关闭确认浮层。
func BuildDiagnosticsOverlays(a *state.App, h *Host) {
	h.Controller(a).buildDiagnosticsOverlays()
}

// BuildStartPaneOverlays 挂载右侧面板「开始」页的自定义分区勾选菜单与插件扩展子菜单浮层。
func BuildStartPaneOverlays(a *state.App, h *Host) {
	h.Controller(a).buildStartPaneOverlays()
}

const (
	paneStackedChatMin     float32 = 260
	paneStackedPanelMin    float32 = 150
	paneStackedGap         float32 = 4
	paneDefaultShare       float32 = 0.4
	splitPaneMinWidth      float32 = 320
	splitPanelMinWidth     float32 = 260
	splitPanelDefaultShare float32 = 0.3
	paneMinShare           float32 = 0.15
	paneMaxShare           float32 = 0.85
	paneSplitterHit        float32 = 9
)

// SplitProgressSnapEps 定义侧栏/面板弹簧滑行尾帧的吸附阈值，消除亚像素抖动导致的重排。
const SplitProgressSnapEps float32 = 0.002

// SnapSplitProgress 钳制弹簧滑行进度并吸附极小尾帧，返回吸附后的进度及是否仍在运动。
func SnapSplitProgress(raw float32, open bool) (float32, bool) {
	p := min(float32(1), max(float32(0), raw))
	if open && p >= 1-SplitProgressSnapEps {
		return 1, false
	}
	if !open && p <= SplitProgressSnapEps {
		return 0, false
	}
	return p, true
}

// PanelSlideLayout 汇总当前帧右侧面板的开关、全屏与上下排滑行状态。
type PanelSlideLayout struct {
	Open, WantMax, MaxMoving, FullyMaximized, SingleStacked bool
	PanelProgress, MaxProgress                              float32
}

// PanelHorizontalGeometry 描述横排右侧面板在当前帧的目标内宽与对话剩余宽度。
type PanelHorizontalGeometry struct {
	RegularInnerW, FullInnerW, TargetInnerW, CurPanelW, BasePanelW, ChatRemainingW float32
}

// HorizontalGeometry 计算横排右侧面板在当前帧的几何尺寸。
func (sl PanelSlideLayout) HorizontalGeometry(frameInnerW, curSidebarW, panelW float32) PanelHorizontalGeometry {
	if sl.SingleStacked {
		return PanelHorizontalGeometry{}
	}
	regularInnerW := max(float32(0), panelW-1)
	fullInnerW := regularInnerW
	if frameInnerW > 0 {
		fullInnerW = max(regularInnerW, frameInnerW-curSidebarW)
	}
	targetInnerW := kit.LerpFloat32(regularInnerW, fullInnerW, sl.MaxProgress)
	if sl.MaxProgress > 0 && sl.MaxProgress < 1 {
		targetInnerW = float32(math.Round(float64(targetInnerW)))
	}
	curPanelW := kit.SplitShellWidth(targetInnerW, sl.PanelProgress)
	return PanelHorizontalGeometry{
		RegularInnerW:  regularInnerW,
		FullInnerW:     fullInnerW,
		TargetInnerW:   targetInnerW,
		CurPanelW:      curPanelW,
		BasePanelW:     kit.SplitShellWidth(regularInnerW, sl.PanelProgress),
		ChatRemainingW: max(float32(0), fullInnerW-curPanelW),
	}
}

// HasDiagnosticsModalOpen 报告后台任务面板的强停确认框或完整日志抽屉是否处于打开态。
func HasDiagnosticsModalOpen(s *state.App) bool {
	return s != nil && (s.AgentRuntime.JobsPanel.ConfirmForceKill != nil || s.AgentRuntime.JobsPanel.FullLogDrawerOpen)
}

// HasDiagnosticsPopoverOpen 报告调用轨迹面板的筛选或导出浮层是否处于打开态。
func HasDiagnosticsPopoverOpen(s *state.App) bool {
	return s != nil && (s.AgentRuntime.TracePanel.FilterMenuOpen || s.AgentRuntime.TracePanel.Export.MenuOpen)
}

// TriggerEndpointDiscoveryForSession 按需触发指定会话后台任务的端口发现（供环境卡片打开等外部入口一行调用）。
func TriggerEndpointDiscoveryForSession(a *state.App, sessionID string) {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.BgJobs == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = a.CurrentID
	}
	if sid != "" {
		discoverJobEndpointsForApp(a.RT, &a.Signals, &a.AgentRuntime, sid, a.RT.Ext.BgJobs.List(sid))
	}
}

type diagOverlayKey struct {
	open bool
	sid  string
}

func (c *Controller) buildDiagnosticsOverlays() {
	ui.DynamicOn(func() diagOverlayKey {
		_ = c.signals.Watch(kit.DomainPanel)
		_ = c.signals.Watch(kit.DomainOverlays)
		_ = c.signals.Watch(kit.DomainChat)
		if !c.hasDiagnosticsModalOpen() {
			return diagOverlayKey{}
		}
		return diagOverlayKey{open: true, sid: c.currentID()}
	}, func(k diagOverlayKey) {
		if k.open {
			diagpanel.BuildTasksOverlays(&c.agentRuntime.JobsPanel, c.tasksHost(false))
		}
	})
	ui.DynamicOn(func() diagOverlayKey {
		_ = c.signals.Watch(kit.DomainPanel)
		_ = c.signals.Watch(kit.DomainOverlays)
		_ = c.signals.Watch(kit.DomainChat)
		if !c.hasDiagnosticsPopoverOpen() {
			return diagOverlayKey{}
		}
		return diagOverlayKey{open: true, sid: c.traceSessionID()}
	}, func(k diagOverlayKey) {
		if k.open {
			diagpanel.BuildTraceOverlays(&c.agentRuntime.TracePanel, c.traceHost(false, 0))
		}
	})
	c.buildPluginPanelOverlays()
}
