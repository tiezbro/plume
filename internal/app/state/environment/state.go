// state.go 定义环境卡片的聚合瞬态状态 State、Git 工作态 GitWorkState 与宿主注入契约 Host。
package environment

import (
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/theme"
)

// CardMode 定义环境卡片当前的展示与交互形态。
type CardMode uint8

const (
	// ModeFloating 表示非响应式的默认悬浮模式（用于独立组件测试或未启用响应式布局时，直接按 Prefs.Open 悬浮渲染）。
	ModeFloating CardMode = iota
	// ModeDocked 表示宽屏并排停靠态：在对话窗格右侧独立栏位流式排布，不遮挡消息流，点击外部不关闭，开关持久化 Prefs.Open。
	ModeDocked
	// ModeOverlay 表示窄屏按需悬浮态：不占布局宽度，仅在 OverlayOpen 为真时以浮层弹出，点击外部或按 Esc 自动收起。
	ModeOverlay
)

const (
	// DockMinStageWidth 是对话窗格允许环境卡片并排停靠在右侧独立栏位的最小净宽。
	DockMinStageWidth float32 = 1000
	// DockLaneWidth 是宽屏并排停靠态下右侧环境卡片栏占用的净宽（280px 卡宽 + 12px 右侧外距）。
	DockLaneWidth float32 = cardLaneMaxWidth + cardLaneInset
)

// CanDock 报告对话窗格净宽是否足以容纳右侧独立并排环境卡片栏。
func CanDock(stageWidth float32) bool {
	return stageWidth >= DockMinStageWidth
}

// DockLaneWidth 返回宽屏并排停靠态下右侧环境卡片栏占用的净宽，供跨包经 State 直接读取而无需额外导入。
func (s *State) DockLaneWidth() float32 {
	return DockLaneWidth
}

// ResolveCardMode 根据对话窗格净宽返回响应式的环境卡片形态（宽屏并排 / 窄屏按需悬浮）。
func ResolveCardMode(stageWidth float32) CardMode {
	if CanDock(stageWidth) {
		return ModeDocked
	}
	return ModeOverlay
}

// GitActionKind 标识环境卡片 Git 快捷操作可执行的具体动作类型。
type GitActionKind string

const (
	GitActionCommit     GitActionKind = "commit"
	GitActionCommitPush GitActionKind = "commit_push"
	GitActionPush       GitActionKind = "push"
	GitActionPublish    GitActionKind = "publish"
	GitActionPull       GitActionKind = "pull"

	// DefaultWorktreeBranchPrefix 与 Electron 侧 SESSION_BRANCH_PREFIX 一致，用于识别会话工作树分支。
	DefaultWorktreeBranchPrefix = "plume/session-"
)

// PendingDefaultBranchConfirm 记录直接向默认分支推送或提交并推送前的二次确认上下文。
type PendingDefaultBranchConfirm struct {
	Action         GitActionKind
	Branch         string
	IncludesCommit bool
}

// GitWorkState 维护环境卡片 Git 分区的执行中状态、行内成功反馈、提交弹窗草稿与默认分支确认态。
type GitWorkState struct {
	Initializing   bool
	Switching      bool
	ProgressLabel  string
	InlineSuccess  string
	SuccessUntil   time.Time
	CommitOpen     bool
	CommitMessage  string
	CommitError    string
	GeneratingMsg  bool
	Committing     bool
	ConfirmDefault *PendingDefaultBranchConfirm
}

// Busy 报告当前是否有任一 Git 环境操作或提交说明生成正在执行。
func (g *GitWorkState) Busy() bool {
	return g != nil && (g.Initializing || g.Switching || g.ProgressLabel != "" || g.GeneratingMsg || g.Committing)
}

// ResetForCWD 清理工作目录变更后失效的行内反馈、提交弹窗与默认分支确认态。
func (g *GitWorkState) ResetForCWD() {
	if g == nil {
		return
	}
	g.InlineSuccess, g.SuccessUntil = "", time.Time{}
	g.CommitOpen, g.CommitMessage, g.CommitError, g.ConfirmDefault = false, "", "", nil
}

// OpenTarget 表示「打开方式」下拉菜单中的单个目标应用或文件管理器入口。
type OpenTarget struct {
	ID    string
	Label string
	Icon  *ui.Bitmap
}

// ReferenceFile 表示从会话用户消息附件中去重提取的文件引用项。
type ReferenceFile struct {
	Name string
	Path string
}

// ReferenceImage 表示从会话消息中去重提取的图片缩略图引用项。
type ReferenceImage struct {
	Key    string
	Name   string
	Bitmap *ui.Bitmap
}

// ApprovedPlanRef 表示会话中已批准并落盘的计划文件引用（用于环境卡片 PlaceOutput 分区）。
type ApprovedPlanRef struct {
	Title    string
	FilePath string
	Markdown string
}

// State 维护环境卡片全部瞬态 UI 状态（开关动效轨迹、主体滚动、子浮层菜单、分支筛选与 Git 工作态）。
type State struct {
	Motion     theme.DialogMotionTrack
	BodyScroll *ui.ScrollState

	ToggleBtn      ui.Element
	SectionsMenu   bool
	SectionsAnchor ui.Element
	SectionsPoint  ui.Point
	UsePointAnchor bool

	OpenInMenu   bool
	OpenInAnchor ui.Element

	BranchMenu   bool
	BranchAnchor ui.Element
	BranchSearch ui.Element
	BranchQuery  string
	BranchScroll *ui.ScrollState
	BranchFocus  bool

	GitActionsMenu   bool
	GitActionsAnchor ui.Element

	GitWork GitWorkState

	AllReferences       bool
	ActiveSessionID     string
	ActiveCWD           string
	CardHandle          ui.Element
	LastCardHeight      float32
	RightPlanHeight     float32
	OverlayOpen         bool
	DockedActive        bool
	RightPlanDocked     bool // 宽屏右侧独立栏当前是否承接执行态 Task Plan 卡片（与 DockedActive 正交）
	OverlayVisible      bool
	TogglePressedInside bool
	LastStageWidth      float32
	lastCanDockKnown    bool
	lastCanDock         bool

	rev                *ui.Signal[uint64]
	branchQuerySig     *ui.Signal[string]
	rightPlanDockedSig *ui.Signal[bool]
	rightPlanDockedFn  func() bool
	composerPlanAlive  *ui.Signal[bool]
	rightPlanAlive     *ui.Signal[bool]
}

// EnsureBodyScroll 惰性初始化并返回主体滚动状态，避免 1.0 零值 ScrollState。
func (s *State) EnsureBodyScroll() *ui.ScrollState {
	if s == nil {
		return nil
	}
	if s.BodyScroll == nil {
		s.BodyScroll = ui.NewScrollState()
	}
	return s.BodyScroll
}

// EnsureBranchScroll 惰性初始化并返回分支菜单滚动状态，避免 1.0 零值 ScrollState。
func (s *State) EnsureBranchScroll() *ui.ScrollState {
	if s == nil {
		return nil
	}
	if s.BranchScroll == nil {
		s.BranchScroll = ui.NewScrollState()
	}
	return s.BranchScroll
}

// RevSignal 返回内部瞬态修订号信号（惰性初始化），供 1.0 Retained 视图响应子菜单与瞬态开关变化。
func (s *State) RevSignal() *ui.Signal[uint64] {
	if s == nil {
		return nil
	}
	if s.rev == nil {
		s.rev = ui.NewSignal(uint64(0))
	}
	return s.rev
}

// Version 读取并订阅环境卡片瞬态状态修订号。
func (s *State) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.RevSignal().Get()
}

// Touch 通知订阅了环境卡片瞬态状态的 1.0 响应式视图更新。
func (s *State) Touch() {
	if s != nil {
		sig := s.RevSignal()
		sig.Set(sig.Peek() + 1)
	}
}

// RightPlanDockedSignal 返回宽屏右侧独立栏是否承接计划卡的原子响应式信号，
// 彻底消除普通 bool + Post(Touch) 跨帧延迟导致的双计划卡 1 帧双影。
func (s *State) RightPlanDockedSignal() *ui.Signal[bool] {
	if s == nil {
		return nil
	}
	if s.rightPlanDockedSig == nil {
		s.rightPlanDockedSig = ui.NewSignal(s.RightPlanDocked)
	}
	return s.rightPlanDockedSig
}

// BindRightPlanDocked 将当前活跃对话窗格的 planDockedShownMemo 直接绑定为单一实时真源，
// 使右侧与底部计划卡在同一帧 Layout 中零搬运延迟严格互斥。
func (s *State) BindRightPlanDocked(fn func() bool) {
	if s == nil {
		return
	}
	s.rightPlanDockedFn = fn
}

// IsRightPlanDocked 响应式读取宽屏右侧独立栏当前是否承接执行态计划卡。
func (s *State) IsRightPlanDocked() bool {
	if s == nil {
		return false
	}
	if s.rightPlanDockedFn != nil {
		v := s.rightPlanDockedFn()
		s.RightPlanDocked = v
		return v
	}
	return s.RightPlanDockedSignal().Get()
}

// InitRightPlanDocked 在视图首次构建期静默对齐初值（绝不触发 Signal.Set）。
func (s *State) InitRightPlanDocked(v bool) {
	if s == nil {
		return
	}
	s.RightPlanDocked = v
	if s.rightPlanDockedSig == nil {
		s.rightPlanDockedSig = ui.NewSignal(v)
	}
}

// SetRightPlanDocked 同步更新字段并当帧立即推送信号，保证底部与右侧计划卡同一帧内严格互斥。
func (s *State) SetRightPlanDocked(v bool) {
	if s == nil {
		return
	}
	s.RightPlanDocked = v
	sig := s.RightPlanDockedSignal()
	if sig.Peek() != v {
		sig.Set(v)
	}
}

// IsComposerPlanAlive 响应式报告底部输入框上方计划卡是否仍处于挂载或平滑退场中（供右侧槽位错峰接力防双影）。
func (s *State) IsComposerPlanAlive() bool {
	if s == nil {
		return false
	}
	if s.composerPlanAlive == nil {
		s.composerPlanAlive = ui.NewSignal(false)
	}
	return s.composerPlanAlive.Get()
}

// SetComposerPlanAlive 更新底部计划卡实时挂载/退场态。
func (s *State) SetComposerPlanAlive(alive bool) {
	if s == nil {
		return
	}
	if s.composerPlanAlive == nil {
		s.composerPlanAlive = ui.NewSignal(alive)
		return
	}
	if s.composerPlanAlive.Peek() != alive {
		s.composerPlanAlive.Set(alive)
	}
}

// IsRightPlanAlive 响应式报告右侧停靠栏计划卡是否仍处于挂载或淡出中（供底部槽位错峰接力防双影）。
func (s *State) IsRightPlanAlive() bool {
	if s == nil {
		return false
	}
	if s.rightPlanAlive == nil {
		s.rightPlanAlive = ui.NewSignal(false)
	}
	return s.rightPlanAlive.Get()
}

// SetRightPlanAlive 更新右侧计划卡实时挂载/淡出态。
func (s *State) SetRightPlanAlive(alive bool) {
	if s == nil {
		return
	}
	if s.rightPlanAlive == nil {
		s.rightPlanAlive = ui.NewSignal(alive)
		return
	}
	if s.rightPlanAlive.Peek() != alive {
		s.rightPlanAlive.Set(alive)
	}
}

// BranchQuerySignal 返回与 BranchQuery 字段同步的分支搜索词信号（惰性初始化）。
func (s *State) BranchQuerySignal() *ui.Signal[string] {
	if s == nil {
		return nil
	}
	if s.branchQuerySig == nil {
		s.branchQuerySig = ui.NewSignal(s.BranchQuery)
	}
	return s.branchQuerySig
}

// SetBranchQuery 更新分支搜索词并同步推送至内部信号，供搜索框与测试调用。
func (s *State) SetBranchQuery(query string) {
	if s == nil {
		return
	}
	s.BranchQuery = query
	if s.branchQuerySig != nil {
		s.branchQuerySig.Set(query)
	}
}

// CloseTransient 同时关闭子菜单与窄屏瞬态悬浮展开态（不影响宽屏持久化偏好）。
func (s *State) CloseTransient() {
	if s == nil {
		return
	}
	s.CloseMenus()
	s.OverlayOpen = false
	s.Touch()
}

// IsEffectiveOpen 返回当前展示形态下环境卡片是否应处于展开态。
func (s *State) IsEffectiveOpen(mode CardMode, prefs Prefs) bool {
	if mode == ModeOverlay {
		return s != nil && s.OverlayOpen
	}
	return prefs.Open
}

// CanDockWidth 以纯只读方式判断给定宽度是否满足宽屏侧停靠阈值（零信号写入，可供 ui.NewMemo 安全调用）。
func (s *State) CanDockWidth(stageWidth float32) bool {
	if s == nil {
		return false
	}
	if stageWidth <= 0 {
		stageWidth = s.LastStageWidth
	}
	return CanDock(stageWidth)
}

// SyncStageWidthQuiet 同步最新对话窗格宽度并在跨越宽/窄屏阈值时静默清理瞬态浮层与退场残影（零信号写入，可供构建期/首帧 Watch 调用）。
// 返回当前是否满足宽屏停靠，以及是否发生跨阈值状态变更（调用方可在非构建期或经 c.Post 补发 Touch）。
func (s *State) SyncStageWidthQuiet(stageWidth float32) (canDock, changed bool) {
	if s == nil {
		return false, false
	}
	if stageWidth > 0 {
		s.LastStageWidth = stageWidth
	}
	canDock = CanDock(s.LastStageWidth)
	if s.lastCanDockKnown && s.lastCanDock != canDock {
		s.OverlayOpen = false
		s.closeMenusQuiet()
		if !canDock {
			s.Motion = theme.DialogMotionTrack{}
			s.OverlayVisible = false
		}
		changed = true
	}
	s.lastCanDockKnown = true
	s.lastCanDock = canDock
	return canDock, changed
}

// SyncStageWidth 记录当前帧对话窗格原始净宽，并在跨越宽/窄屏并排阈值时清理瞬态浮层与退场残影。
func (s *State) SyncStageWidth(stageWidth float32) bool {
	canDock, changed := s.SyncStageWidthQuiet(stageWidth)
	if changed {
		s.Touch()
	}
	return canDock
}

// HasOpenMenu 报告当前是否有任一环境卡片子浮层菜单处于打开状态。
func (s *State) HasOpenMenu() bool {
	return s != nil && (s.SectionsMenu || s.OpenInMenu || s.BranchMenu || s.GitActionsMenu)
}

// HasOpenOverlay 报告当前是否有环境卡片子菜单或默认分支确认弹窗处于打开状态。
func (s *State) HasOpenOverlay() bool {
	return s != nil && (s.HasOpenMenu() || s.GitWork.ConfirmDefault != nil)
}

func (s *State) clearCWDMenus() {
	s.OpenInMenu = false
	s.BranchMenu = false
	s.BranchFocus = false
	s.GitActionsMenu = false
}

func (s *State) closeMenusQuiet() bool {
	changed := s.SectionsMenu || s.UsePointAnchor || s.OpenInMenu || s.BranchMenu || s.BranchFocus || s.GitActionsMenu
	s.SectionsMenu = false
	s.UsePointAnchor = false
	s.clearCWDMenus()
	return changed
}

// CloseMenus 关闭环境卡片内所有已展开的子浮层菜单。
func (s *State) CloseMenus() {
	if s == nil {
		return
	}
	if s.closeMenusQuiet() && s.rev != nil {
		s.Touch()
	}
}

// ResetForSession 在切换会话或变更会话工作目录时幂等重置失效的浮层、滚动、引用展开与 Git 瞬态（零反应体写信号）。
func (s *State) ResetForSession(sessionID, cwd string) {
	if s == nil || (s.ActiveSessionID == sessionID && s.ActiveCWD == cwd) {
		return
	}
	clearBranchQuery := func() {
		s.BranchQuery = ""
		if s.branchQuerySig != nil && s.branchQuerySig.Peek() != "" {
			if c := ui.Current(); c != nil {
				c.Post(func() { s.SetBranchQuery("") })
			} else {
				s.branchQuerySig.Set("")
			}
		}
	}
	if s.ActiveSessionID != sessionID {
		s.closeMenusQuiet()
		s.OverlayOpen = false
		s.OverlayVisible = false
		s.AllReferences = false
		if !s.DockedActive {
			s.LastCardHeight = 0
		}
		if s.BodyScroll != nil {
			s.BodyScroll.ScrollTo(0, 0)
		}
		clearBranchQuery()
		if s.BranchScroll != nil {
			s.BranchScroll.ScrollTo(0, 0)
		}
	}
	if s.ActiveCWD != cwd {
		s.clearCWDMenus()
		clearBranchQuery()
		if s.BranchScroll != nil {
			s.BranchScroll.ScrollTo(0, 0)
		}
		s.GitWork.ResetForCWD()
	}
	s.ActiveSessionID = sessionID
	s.ActiveCWD = cwd
}

// ContextHost 封装环境卡片的当前会话上下文、偏好读写与形态/子菜单门控回调（10 字段）。
type ContextHost struct {
	SessionID       string
	CWD             string
	HasProject      bool
	Running         bool
	Reduced         bool
	Prefs           func() Prefs // 响应式偏好读取器（1.0 Retained 视图实时读取，确保折叠/显隐平滑过渡）
	OnSavePrefs     func(Prefs)
	Mode            CardMode
	HasOpenSubMenu  func() bool // 响应式子菜单/外部模态打开探测（用于门控 ModeOverlay 的 Esc 快捷键）
	OnCloseSubMenus func()
}

// OpenTargetHost 封装「打开方式」本机编辑器目标清单与打开回调（4 字段）。
type OpenTargetHost struct {
	OpenTargets        []OpenTarget
	SelectedOpenID     string
	OnOpenProject      func(targetID, cwd string)
	OnSelectOpenTarget func(targetID string)
}

// GitStatusHost 封装环境卡片 Git 仓库探测与分支只读快照状态（8 字段）。
type GitStatusHost struct {
	GitStatus            *gitutil.Status
	GitBranches          func() *gitutil.BranchList
	GitRepoChecked       bool
	GitIsRepo            bool
	GitRepoProblem       string
	GitDefaultBranch     string
	GitSwitching         bool
	WorktreeBranchPrefix string
}

// GitActionsHost 封装环境卡片 Git 刷新、初始化、切分支与提交推送回调（8 字段）。
type GitActionsHost struct {
	OnRefreshGit        func(cwd string)
	OnLoadBranches      func(cwd string)
	OnInitGit           func(cwd string)
	OnSwitchBranch      func(cwd, branch string)
	OnCreateBranch      func(cwd, branch string)
	OnOpenCommitDialog  func(cwd string)
	OnGitAction         func(cwd string, action GitActionKind, message string)
	OnGenerateCommitMsg func(cwd string)
}

// ReferenceHost 封装会话引用文件、图片与已批准计划的清单及打开回调（6 字段）。
type ReferenceHost struct {
	RefFiles      []ReferenceFile
	RefImages     []ReferenceImage
	ApprovedPlans []ApprovedPlanRef
	OnOpenFile    func(path string)
	OnOpenImage   func(index int)
	OnOpenPlan    func(plan ApprovedPlanRef)
}

// Host 组合环境卡片所需的五个正交子契约，避免视图层反向依赖 internal/app。
type Host struct {
	ContextHost
	OpenTargetHost
	GitStatusHost
	GitActionsHost
	ReferenceHost
}

func (h Host) currentPrefs() Prefs {
	if h.Prefs != nil {
		return h.Prefs()
	}
	return Prefs{}
}

func (h Host) hasOpenSubMenu() bool {
	if h.HasOpenSubMenu != nil {
		return h.HasOpenSubMenu()
	}
	return false
}

// RunningScriptInfo 描述环境卡片中某个正在运行的项目脚本及其已发现端口（用于 scripts 三态入口）。
type RunningScriptInfo struct {
	ScriptID string
	Name     string
	JobID    string
	Port     int
	URL      string
}

// RuntimeState 维护注册制新增分节的瞬态 UI 元素引用与防抖态（如脚本/插件下拉菜单锚点与停止/取消中标识）。
type RuntimeState struct {
	ScriptsMenuOpen bool
	ScriptsAnchor   ui.Element
	PluginsMenuOpen bool
	PluginsAnchor   ui.Element
	BusyJobID       string
	BusyWakeupID    string
	BusyScriptID    string

	rev *ui.Signal[uint64]
}

// RevSignal 返回内部瞬态修订号信号（惰性初始化），供 1.0 Retained 视图响应脚本菜单开关变化。
func (r *RuntimeState) RevSignal() *ui.Signal[uint64] {
	if r == nil {
		return nil
	}
	if r.rev == nil {
		r.rev = ui.NewSignal(uint64(0))
	}
	return r.rev
}

// Version 读取并订阅注册制新增分节的瞬态状态修订号。
func (r *RuntimeState) Version() uint64 {
	if r == nil {
		return 0
	}
	return r.RevSignal().Get()
}

// Touch 通知订阅了 RuntimeState 的 1.0 响应式视图更新。
func (r *RuntimeState) Touch() {
	if r != nil {
		sig := r.RevSignal()
		sig.Set(sig.Peek() + 1)
	}
}

// HasOpenMenu 报告注册制环境卡片是否有任意扩展子菜单（脚本或插件）处于打开态。
func (r *RuntimeState) HasOpenMenu() bool {
	return r != nil && (r.ScriptsMenuOpen || r.PluginsMenuOpen)
}

// CloseMenus 关闭新增分节打开的全部下拉菜单。
func (r *RuntimeState) CloseMenus() {
	if r == nil {
		return
	}
	changed := r.ScriptsMenuOpen || r.PluginsMenuOpen
	r.ScriptsMenuOpen = false
	r.PluginsMenuOpen = false
	if changed && r.rev != nil {
		r.Touch()
	}
}
