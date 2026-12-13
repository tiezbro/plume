// desktop.go 定义纯主线程全局浮层五子域状态、细粒度响应式信号、看图器、更新器及多窗口共享状态模型（零同步原语）。
package state

import (
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
)

// ModelMenuUIState 封装模型选择弹层的开关、检索词、厂商筛选轨、键盘高亮、折叠组与缓存状态（主线程独占）。
type ModelMenuUIState struct {
	Gen          uint64
	Cache        ModelMenuCache
	Open         bool
	BtnHandle    ui.Element
	SelectHandle ui.Element
	Collapsed    map[string]bool
	Query        string
	PrevQuery    string
	Pick         ModelRailPick
	Active       int
	Keyed        bool
	PtrInit      bool
	LastPtr      ui.Point
	Scroll       *ui.ScrollState
	SearchHandle ui.Element
}

// CmdKUIState 封装 Cmd+K 快速命令面板的开关、搜索词、键盘高亮下标与滚动状态（主线程独占）。
type CmdKUIState struct {
	Open        bool
	Query       string
	PrevQuery   string
	Active      int
	InputHandle ui.Element
	Scroll      *ui.ScrollState
}

// ConfirmDialogsUIState 聚合主窗及独立窗格的全部二次确认弹窗、重命名弹窗及目标窗格归属（主线程独占）。
type ConfirmDialogsUIState struct {
	Revert                 *RevertConfirmState
	Retry                  *RetryConfirmState
	FullAccess             bool
	TerminalClose          *TerminalCloseConfirmState
	TerminalRename         *TerminalRenameState
	StoragePurge           *StoragePurgeConfirmState
	ArchivedBatchDeleteIDs []string
	FileDelete             *FileDeleteConfirmState
	FileConflict           *FileConflictConfirmState
	ModelSwitch            *ModelSwitchConfirmState
	TargetPaneID           string
	TargetSessionID        string
	ForkingSession         bool
}

// RetryConfirmState 是重试确认请求的不可变目标，nil 请求表示关闭。
type RetryConfirmState struct {
	PaneID    string
	SessionID string
}

// LightboxUIState 封装全屏图片看图器当前展示状态（主线程独占）。
type LightboxUIState struct {
	Active *ImageLightboxState
}

// EnvCardUIState 封装主窗口环境卡片浮层状态，别名复用 envview.State 以零转换承接内部细粒度修订信号（主线程独占）。
type EnvCardUIState = envview.State

// PopoversUIState 聚合通知菜单、上下文用量弹层、思考档位弹层、权限菜单、文件候选菜单及多窗格锚点（主线程独占）。
type PopoversUIState struct {
	NotifyOpen        bool
	NotifyClosedAt    time.Time
	NotifyBtnHandle   ui.Element
	ContextOpen       bool
	ContextBtnHandle  ui.Element
	ThinkingOpen      bool
	ThinkingHelpOpen  bool
	ThinkingSliderVal float64
	ThinkingBtnHandle ui.Element
	PermOpen          bool
	PermBtnHandle     ui.Element
	FileCandidates    *FileCandidatesMenuState
	AnchorPaneID      string
	AnchorPaneRef     *ChatPane
}

// OverlayUIState 封装主窗口与多窗格的全部纯主线程浮层态（零 sync/atomic 原语，跨线程副窗焦点位于 Runtime.UI.PopoutFocus）。
type OverlayUIState struct {
	ModelMenu ModelMenuUIState
	CmdK      CmdKUIState
	Confirms  ConfirmDialogsUIState
	Lightbox  LightboxUIState
	EnvCard   EnvCardUIState
	Popovers  PopoversUIState

	// 待审批工具队列、独立插件页与窗口级共享交互态（主线程独占）
	Approvals            []*PendingApproval
	CollapsedApprovalID  string
	ActivePluginRailPage string
	OnboardingOpen       bool
	RenderPane           *ChatPane
	LastWinW             float32
	ComposerFocusedLast  bool
	ShiftHeld            bool
	ToastCounts          map[string]int
	ToastCountGen        map[string]int

	Reactive *OverlayReactiveSignals

	domainBridgeOwners []*ui.Context
}

// OverlayReactiveSignals 提供浮层域各热路径子域的独立主线程细粒度信号，避免移动高亮、输入过滤或悬停切卡引发无关浮层重建。
type OverlayReactiveSignals struct {
	// 第一批（E2-5）：ModelMenu / CmdK / ConfirmDialogs
	ModelMenuOpen       *ui.Signal[bool]
	ModelMenuQuery      *ui.Signal[string]
	ModelMenuPick       *ui.Signal[ModelRailPick]
	ModelMenuActive     *ui.Signal[int]
	ModelMenuKeyed      *ui.Signal[bool]
	ModelMenuAnchorPane *ui.Signal[string]
	ModelMenuCatalogRev *ui.Signal[uint64]

	CmdKOpen   *ui.Signal[bool]
	CmdKQuery  *ui.Signal[string]
	CmdKActive *ui.Signal[int]

	ConfirmTargetPane    *ui.Signal[string]
	FullAccessConfirm    *ui.Signal[bool]
	RevertConfirm        *ui.Signal[*RevertConfirmState]
	RetryConfirm         *ui.Signal[*RetryConfirmState]
	StorageConfirmOpen   *ui.Signal[bool]
	TerminalCloseConfirm *ui.Signal[*TerminalCloseConfirmState]
	TerminalRename       *ui.Signal[*TerminalRenameState]
	FilesConfirmOpen     *ui.Signal[bool]
	ModelSwitchConfirm   *ui.Signal[*ModelSwitchConfirmState]
	WorkflowRevertOpen   *ui.Signal[bool]
	WorkflowRevertKey    *ui.Signal[uint64]
	WorkflowUndoOpen     *ui.Signal[bool]

	// 第二批（E2-6）：ContextPopover / EnvCard / SidebarHoverCard
	ContextMenuOpen    *ui.Signal[bool]
	ContextAnchorPane  *ui.Signal[string]
	EnvCardOverlayOpen *ui.Signal[bool]
	EnvCardRev         *ui.Signal[uint64]
	HoverCardKind      *ui.Signal[SidebarHoverCardKind]
	HoverCardID        *ui.Signal[string]
	HoverCardRect      *ui.Signal[ui.Rect]
	HoverCardStatsRev  *ui.Signal[uint64]

	modelCatalogHash uint64
	envCardHash      uint64
}

func syncOverlaySignal[T comparable](sig *ui.Signal[T], next T) bool {
	if sig == nil || sig.Peek() == next {
		return false
	}
	sig.Set(next)
	return true
}

func bumpOverlayRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func (a *App) modelMenuCatalogHash() uint64 {
	h := kit.FnvMixUint64(14695981039346656037, a.Overlays.ModelMenu.Gen)
	h = kit.FnvMixUint64(h, uint64(len(a.Models)))
	h = kit.FnvMixUint64(h, uint64(len(a.Prefs.StarredModels)))
	for _, id := range a.Prefs.StarredModels {
		h = kit.FnvMixString(h, id)
	}
	return h
}

func (a *App) workflowRevertModalHash() uint64 {
	st := a.AgentRuntime.Workflow.RevertModal
	if st == nil {
		return 0
	}
	allSafe := !st.Checking && len(st.Plan.Files) > 0 && st.Plan.AllSafe()
	h := uint64(14695981039346656037)
	h = kit.FnvMixBool(h, st.Checking)
	h = kit.FnvMixBool(h, st.Submitting)
	h = kit.FnvMixBool(h, st.IsEditResend)
	h = kit.FnvMixBool(h, allSafe)
	h = kit.FnvMixBool(h, st.Plan.Unrecorded)
	h = kit.FnvMixUint64(h, uint64(len(st.Plan.Files)))
	h = kit.FnvMixUint64(h, uint64(len(st.Plan.Warnings)))
	return h
}

func (a *App) envCardMetaHash() uint64 {
	p := a.Prefs.EnvironmentCardPrefs()
	h := uint64(14695981039346656037)
	h = kit.FnvMixBool(h, p.Open)
	h = kit.FnvMixUint64(h, uint64(len(p.Collapsed)))
	h = kit.FnvMixUint64(h, uint64(len(p.Hidden)))
	h = kit.FnvMixUint64(h, a.AgentRuntime.RepoScriptsCache.Gen)
	h = kit.FnvMixBool(h, a.AgentRuntime.RepoScriptsCache.Loading)
	h = kit.FnvMixUint64(h, uint64(len(a.AgentRuntime.RepoScriptsCache.Scripts)))
	return h
}

func (a *App) storageConfirmOpen() bool {
	return a.Overlays.Confirms.StoragePurge != nil || len(a.Overlays.Confirms.ArchivedBatchDeleteIDs) > 0
}

func (a *App) filesConfirmOpen() bool {
	return (a.Overlays.Confirms.FileDelete != nil && len(a.Overlays.Confirms.FileDelete.Paths) > 0) ||
		a.Overlays.Confirms.FileConflict != nil
}

func (a *App) envCardOverlayOpen() bool {
	return a.Overlays.EnvCard.HasOpenOverlay() || a.AgentRuntime.EnvRuntime.HasOpenMenu()
}

// OverlaySignals 惰性创建并返回浮层域细粒度主线程响应式信号集合（构建期仅新建信号，零 Set 写入）。
func (a *App) OverlaySignals() *OverlayReactiveSignals {
	if a.Overlays.Reactive != nil {
		return a.Overlays.Reactive
	}
	mm := &a.Overlays.ModelMenu
	ck := &a.Overlays.CmdK
	cf := &a.Overlays.Confirms
	pp := &a.Overlays.Popovers
	hc := &a.SessionList.HoverCard
	s := &OverlayReactiveSignals{
		ModelMenuOpen:        ui.NewSignal(mm.Open),
		ModelMenuQuery:       ui.NewSignal(mm.Query),
		ModelMenuPick:        ui.NewSignal(mm.Pick),
		ModelMenuActive:      ui.NewSignal(mm.Active),
		ModelMenuKeyed:       ui.NewSignal(mm.Keyed),
		ModelMenuAnchorPane:  ui.NewSignal(pp.AnchorPaneID),
		ModelMenuCatalogRev:  ui.NewSignal(uint64(0)),
		CmdKOpen:             ui.NewSignal(ck.Open),
		CmdKQuery:            ui.NewSignal(ck.Query),
		CmdKActive:           ui.NewSignal(ck.Active),
		ConfirmTargetPane:    ui.NewSignal(cf.TargetPaneID),
		FullAccessConfirm:    ui.NewSignal(cf.FullAccess),
		RevertConfirm:        ui.NewSignal(cf.Revert),
		RetryConfirm:         ui.NewSignal(cf.Retry),
		StorageConfirmOpen:   ui.NewSignal(a.storageConfirmOpen()),
		TerminalCloseConfirm: ui.NewSignal(cf.TerminalClose),
		TerminalRename:       ui.NewSignal(cf.TerminalRename),
		FilesConfirmOpen:     ui.NewSignal(a.filesConfirmOpen()),
		ModelSwitchConfirm:   ui.NewSignal(cf.ModelSwitch),
		WorkflowRevertOpen:   ui.NewSignal(a.AgentRuntime.Workflow.RevertModal != nil),
		WorkflowRevertKey:    ui.NewSignal(a.workflowRevertModalHash()),
		WorkflowUndoOpen:     ui.NewSignal(a.AgentRuntime.Workflow.UndoConfirm != nil),
		ContextMenuOpen:      ui.NewSignal(pp.ContextOpen),
		ContextAnchorPane:    ui.NewSignal(pp.AnchorPaneID),
		EnvCardOverlayOpen:   ui.NewSignal(a.envCardOverlayOpen()),
		EnvCardRev:           ui.NewSignal(uint64(0)),
		HoverCardKind:        ui.NewSignal(hc.ShownKind),
		HoverCardID:          ui.NewSignal(hc.ShownID),
		HoverCardRect:        ui.NewSignal(hc.ShownRect),
		HoverCardStatsRev:    ui.NewSignal(uint64(0)),
		modelCatalogHash:     a.modelMenuCatalogHash(),
		envCardHash:          a.envCardMetaHash(),
	}
	a.Overlays.Reactive = s
	return s
}

// SyncOverlaySignals 在主线程按值比对差量同步全部浮层细粒度信号（未变更子域静音零触发，零串扰重建）。
func (a *App) SyncOverlaySignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	a.SyncModelMenuSignals()
	a.SyncCmdKSignals()
	a.SyncConfirmDialogSignals()
	a.SyncContextPopoverSignals()
	a.SyncEnvCardSignals()
	a.SyncHoverCardSignals()
}

// SyncModelMenuSignals 仅差量同步模型选择弹层相关细粒度信号，绝不惊动其他浮层。
func (a *App) SyncModelMenuSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s, mm := a.Overlays.Reactive, &a.Overlays.ModelMenu
	if !mm.Open {
		syncOverlaySignal(s.ModelMenuOpen, false)
	}
	syncOverlaySignal(s.ModelMenuAnchorPane, a.Overlays.Popovers.AnchorPaneID)
	syncOverlaySignal(s.ModelMenuQuery, mm.Query)
	syncOverlaySignal(s.ModelMenuPick, mm.Pick)
	syncOverlaySignal(s.ModelMenuActive, mm.Active)
	syncOverlaySignal(s.ModelMenuKeyed, mm.Keyed)
	if nextH := a.modelMenuCatalogHash(); nextH != s.modelCatalogHash {
		s.modelCatalogHash = nextH
		bumpOverlayRev(s.ModelMenuCatalogRev)
	}
	if mm.Open {
		syncOverlaySignal(s.ModelMenuOpen, true)
	}
}

// SyncCmdKSignals 仅差量同步 Cmd+K 快速命令面板细粒度信号，绝不惊动其他浮层。
func (a *App) SyncCmdKSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s, ck := a.Overlays.Reactive, &a.Overlays.CmdK
	if !ck.Open {
		syncOverlaySignal(s.CmdKOpen, false)
	}
	syncOverlaySignal(s.CmdKQuery, ck.Query)
	syncOverlaySignal(s.CmdKActive, ck.Active)
	if ck.Open {
		syncOverlaySignal(s.CmdKOpen, true)
	}
}

// SyncConfirmDialogSignals 仅差量同步各类二次确认弹窗的开关与归属窗格信号。
func (a *App) SyncConfirmDialogSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s, cf := a.Overlays.Reactive, &a.Overlays.Confirms
	syncOverlaySignal(s.ConfirmTargetPane, cf.TargetPaneID)
	syncOverlaySignal(s.FullAccessConfirm, cf.FullAccess)
	syncOverlaySignal(s.RevertConfirm, cf.Revert)
	syncOverlaySignal(s.RetryConfirm, cf.Retry)
	syncOverlaySignal(s.StorageConfirmOpen, a.storageConfirmOpen())
	syncOverlaySignal(s.TerminalCloseConfirm, cf.TerminalClose)
	syncOverlaySignal(s.TerminalRename, cf.TerminalRename)
	syncOverlaySignal(s.FilesConfirmOpen, a.filesConfirmOpen())
	syncOverlaySignal(s.ModelSwitchConfirm, cf.ModelSwitch)
	syncOverlaySignal(s.WorkflowRevertKey, a.workflowRevertModalHash())
	syncOverlaySignal(s.WorkflowRevertOpen, a.AgentRuntime.Workflow.RevertModal != nil)
	syncOverlaySignal(s.WorkflowUndoOpen, a.AgentRuntime.Workflow.UndoConfirm != nil)
}

// SyncContextPopoverSignals 仅差量同步上下文用量弹层的开关与锚定窗格信号。
func (a *App) SyncContextPopoverSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s, pp := a.Overlays.Reactive, &a.Overlays.Popovers
	if !pp.ContextOpen {
		syncOverlaySignal(s.ContextMenuOpen, false)
	}
	syncOverlaySignal(s.ContextAnchorPane, pp.AnchorPaneID)
	if pp.ContextOpen {
		syncOverlaySignal(s.ContextMenuOpen, true)
	}
}

// SyncEnvCardSignals 仅差量同步环境卡片浮层开关与元数据修订信号。
func (a *App) SyncEnvCardSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s := a.Overlays.Reactive
	syncOverlaySignal(s.EnvCardOverlayOpen, a.envCardOverlayOpen())
	if nextH := a.envCardMetaHash(); nextH != s.envCardHash {
		s.envCardHash = nextH
		bumpOverlayRev(s.EnvCardRev)
	}
}

// SyncHoverCardSignals 仅差量同步侧栏会话/项目悬停卡片的展示身份与锚点矩形信号。
func (a *App) SyncHoverCardSignals() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	s, hc := a.Overlays.Reactive, &a.SessionList.HoverCard
	if hc.ShownKind == HoverCardNone {
		syncOverlaySignal(s.HoverCardKind, HoverCardNone)
	}
	syncOverlaySignal(s.HoverCardID, hc.ShownID)
	syncOverlaySignal(s.HoverCardRect, hc.ShownRect)
	if hc.ShownKind != HoverCardNone {
		syncOverlaySignal(s.HoverCardKind, hc.ShownKind)
	}
}

// NotifyHoverCardStats 递增悬停卡统计修订号，仅唤醒已挂载悬停卡的内容区。
func (a *App) NotifyHoverCardStats() {
	if a != nil && a.Overlays.Reactive != nil {
		bumpOverlayRev(a.Overlays.Reactive.HoverCardStatsRev)
	}
}

// NotifyEnvCardChanged 递增环境卡局部修订号并同步浮层开关，不广播粗粒度 DomainOverlays。
func (a *App) NotifyEnvCardChanged() {
	if a == nil || a.Overlays.Reactive == nil {
		return
	}
	a.SyncEnvCardSignals()
	bumpOverlayRev(a.Overlays.Reactive.EnvCardRev)
}

// WatchModalSignals 订阅全部模态浮层（Cmd+K 与各类二次确认弹窗）的细粒度信号，供全局快捷键门控使用。
func (s *OverlayReactiveSignals) WatchModalSignals() {
	if s == nil {
		return
	}
	_ = s.CmdKOpen.Get()
	_ = s.FullAccessConfirm.Get()
	_ = s.RevertConfirm.Get()
	_ = s.RetryConfirm.Get()
	_ = s.StorageConfirmOpen.Get()
	_ = s.TerminalCloseConfirm.Get()
	_ = s.TerminalRename.Get()
	_ = s.FilesConfirmOpen.Get()
	_ = s.ModelSwitchConfirm.Get()
	_ = s.WorkflowRevertOpen.Get()
	_ = s.WorkflowUndoOpen.Get()
}

// WatchAllOverlaySignals 订阅全部细粒度浮层开关信号，供主窗口 WebView 遮挡状态实时同步。
func (s *OverlayReactiveSignals) WatchAllOverlaySignals() {
	if s == nil {
		return
	}
	s.WatchModalSignals()
	_ = s.ModelMenuOpen.Get()
	_ = s.ContextMenuOpen.Get()
	_ = s.EnvCardOverlayOpen.Get()
}

// BindOverlaysDomainBridge 在窗口常驻根绑定共享桥接，须早于该窗口的浮层消费者调用。
// 独立挂载的组件仍可通过 WatchOverlaysDomainBridge 订阅自身生命周期。
func (a *App) BindOverlaysDomainBridge() {
	c := ui.Current()
	if a.hasOverlaysDomainBridge(c) {
		return
	}
	a.Overlays.domainBridgeOwners = append(a.Overlays.domainBridgeOwners, c)
	ui.OnCleanup(func() {
		for i, owner := range a.Overlays.domainBridgeOwners {
			if owner == c {
				a.Overlays.domainBridgeOwners = slices.Delete(a.Overlays.domainBridgeOwners, i, i+1)
				return
			}
		}
	})
	a.watchOverlaysDomainBridge()
}

func (a *App) hasOverlaysDomainBridge(c *ui.Context) bool {
	for _, owner := range a.Overlays.domainBridgeOwners {
		if owner == c {
			return true
		}
	}
	return false
}

// WatchOverlaysDomainBridge 复用当前窗口的常驻桥，独立挂载时建立随组件释放的差量桥。
func (a *App) WatchOverlaysDomainBridge() {
	if !a.hasOverlaysDomainBridge(ui.Current()) {
		a.watchOverlaysDomainBridge()
	}
}

func (a *App) watchOverlaysDomainBridge() {
	_ = a.OverlaySignals()
	firstSync := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{
			a.Signals.Watch(kit.DomainOverlays),
			a.Signals.Watch(kit.DomainSettings),
			a.Signals.Watch(kit.DomainPanel),
		}
	}, func(_, _ [3]uint64) {
		// 因为 ui.Watch 挂载时同步执行 apply，初值已由 OverlaySignals 创建，所以跳过首帧写入。
		if firstSync {
			firstSync = false
			return
		}
		a.SyncOverlaySignals()
	})
}

// LightboxImage 是全屏看图器中的一张图片（Root 为 workspace 根目录，Data 为可选内联 base64，FromBubble 标明来源）。
type LightboxImage struct {
	Title, Path, Root, Data string
	FromBubble              bool
	OriginRect              ui.Rect
	OriginRadius            float32
	OnAttach                func(rawPNG []byte)
}

// ImageLightboxState 描述全屏图片灯箱当前的图片列表、索引、缩放与平移偏移态。
type ImageLightboxState struct {
	PaneID                  string
	Images                  []LightboxImage
	Index                   int
	Scale, OffsetX, OffsetY float32
	CopiedUntil             time.Time
}

// 应用自动更新状态机（UpdateStatus / UpdatePhase / UpdateProgress / UpdateRelease / AppUpdater / UpdateState）
// 统一定义于同包 agent_runtime_ui.go，保持单文件 ≤650 行与零外部调用变更。

// PopoutWindow 抽象独立窗口句柄，生产环境由 *mygo.Window 实现，测试中可注入轻量替身。
type PopoutWindow interface {
	Focus()
	IsFocused() bool
	Close()
	SetAlwaysOnTop(bool)
	Update(fn func())
	Bounds() mygo.Rectangle
	OnClose(fn func(e *mygo.CloseEvent)) func()
	OnClosed(fn func()) func()
}

// PopoutWindowFactory 构造独立弹出窗口句柄的工厂函数类型。
type PopoutWindowFactory func(opts mygo.WindowOptions) PopoutWindow

// SessionPopoutWindow 表示通过「在新窗口中打开」弹出的独立会话窗口。
type SessionPopoutWindow struct {
	SessionID                      string
	Win                            PopoutWindow
	UICtx                          *ui.Context
	AlwaysOnTop                    bool
	Viewport                       TranscriptViewport
	EnvCard                        envview.State
	EnvRuntime                     envview.RuntimeState
	Pane                           *ChatPane
	InputDirty, Expanding, Closing bool
	PendingToasts                  []ui.Toast
}

// 透明转导出 state/prefs 偏好模型与辅助入口，确保各垂直包统一通过 state 引用。
type (
	Preferences         = stateprefs.Preferences
	ChatBackgroundPrefs = stateprefs.ChatBackgroundPrefs
	SavedPanelTab       = stateprefs.SavedPanelTab
	SavedPanelState     = stateprefs.SavedPanelState
	AccentPreset        = stateprefs.AccentPreset
)

const (
	DefaultLightBgHex, DefaultLightFgHex = stateprefs.DefaultLightBgHex, stateprefs.DefaultLightFgHex
	DefaultDarkBgHex, DefaultDarkFgHex   = stateprefs.DefaultDarkBgHex, stateprefs.DefaultDarkFgHex
	MaxFontStackLen                      = stateprefs.MaxFontStackLen
	SidebarTopNavHome                    = stateprefs.SidebarTopNavHome
	SidebarShortcutExtensions            = stateprefs.SidebarShortcutExtensions
	SidebarShortcutScheduled             = stateprefs.SidebarShortcutScheduled
	SidebarShortcutGallery               = stateprefs.SidebarShortcutGallery
	SidebarNavSlotTopBar                 = stateprefs.SidebarNavSlotTopBar
	SidebarNavSlotShortcutList           = stateprefs.SidebarNavSlotShortcutList
	SidebarTopNavMaxVisible              = stateprefs.SidebarTopNavMaxVisible
	SidebarShortcutMaxVisible            = stateprefs.SidebarShortcutMaxVisible
	UpdateChannelStable                  = stateprefs.UpdateChannelStable
	UpdateChannelBeta                    = stateprefs.UpdateChannelBeta
	KeepAwakePolicyOff                   = stateprefs.KeepAwakePolicyOff
	KeepAwakePolicySystem                = stateprefs.KeepAwakePolicySystem
	KeepAwakePolicyDisplay               = stateprefs.KeepAwakePolicyDisplay

	// 跨垂直大域共享的媒体缩略图尺寸与虚拟供应商标识常量。
	MediaThumbLargeMax, MediaThumbCardMax, MediaThumbSmallMax = 800, 256, 128
	MagpieVirtualProviderID                                   = "magpie"
)

var (
	AccentPresets, IntPtr, BoolPtr = stateprefs.AccentPresets, stateprefs.IntPtr, stateprefs.BoolPtr
	DefaultPreferences             = stateprefs.DefaultPreferences
	NormalizeSidebarWidth          = stateprefs.NormalizeSidebarWidth
	NormalizePanelWidth            = stateprefs.NormalizePanelWidth
	PreferencesPath                = stateprefs.PreferencesPath
	LoadPreferences                = stateprefs.LoadPreferences
	UpgradeRawPreferences          = stateprefs.UpgradeRawPreferences
	WritePreferences               = stateprefs.WritePreferences
	SanitizeFontStack              = stateprefs.SanitizeFontStack
	WithHanFallback                = stateprefs.WithHanFallback
	SplitFontStack                 = stateprefs.SplitFontStack
	UnquoteFontName                = stateprefs.UnquoteFontName
)

// IsCompactWindow 报告主窗口当前是否处于窄屏紧凑形态（< 760px，与 Electron layoutMode=="compact" 对齐）。
func (a *App) IsCompactWindow() bool {
	return a != nil && a.Overlays.LastWinW > 0 && a.Overlays.LastWinW < kit.CompactWindowWidth
}

// SetConfirmTarget 记录当前确认弹窗的目标窗格与目标会话，避免双分屏确认动作误落到另一屏。
func (a *App) SetConfirmTarget(paneID, sessionID string) {
	if a != nil {
		a.Overlays.Confirms.TargetPaneID, a.Overlays.Confirms.TargetSessionID = paneID, sessionID
	}
}

// ClearConfirmTarget 清空当前确认弹窗的目标窗格与会话归属。
func (a *App) ClearConfirmTarget() {
	if a != nil {
		a.Overlays.Confirms.TargetPaneID, a.Overlays.Confirms.TargetSessionID = "", ""
	}
}

// SetPopoutWindowFocused 委托至 Runtime.UI.PopoutFocus 无锁同步独立弹出窗的聚焦集合与原子计数。
func (a *App) SetPopoutWindowFocused(key any, focused bool) {
	if a == nil || a.RT == nil || a.RT.UI == nil || a.RT.UI.PopoutFocus == nil {
		return
	}
	a.RT.UI.PopoutFocus.SetFocused(key, focused)
}

// HasFocusedPopoutAtomic 委托至 Runtime.UI.PopoutFocus 线程安全报告当前是否存在聚焦中的独立弹出窗。
func (a *App) HasFocusedPopoutAtomic() bool {
	return a != nil && a.RT != nil && a.RT.UI != nil && a.RT.UI.PopoutFocus.HasFocused()
}

// OpenSettings 打开设置并同步互斥浮层；空分组保留上次浏览位置。
func (a *App) OpenSettings(section SettingsSectionID) {
	a.CloseTransientPopovers()
	a.Overlays.CmdK.Open = false
	a.SkinStudio.DialogOpen = false
	if section != "" {
		a.Settings.SettingsSection = section
		a.Settings.ColorPickerKey = ""
		a.Settings.StorageDatePickerOpen = false
		if a.Settings.SettingsScroll != nil {
			a.Settings.SettingsScroll.ScrollTo(0, 0)
		}
	}
	a.Settings.SettingsOpen = true
	a.SyncSettingsSignals()
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

// CloseSettings 关闭设置及其模型菜单，同步细粒度信号和浮层可见性。
func (a *App) CloseSettings() {
	if !a.Settings.SettingsOpen {
		return
	}
	a.Overlays.ModelMenu.Open = false
	a.Settings.SettingsOpen = false
	a.SyncSettingsSignals()
	a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}
