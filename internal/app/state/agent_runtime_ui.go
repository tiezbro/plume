// agent_runtime_ui.go 定义主线程 UI 独占的 AgentRuntimeState、上下文分段与仓库脚本缓存状态（零锁）。
package state

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	statediag "plume/internal/app/state/diagnostics"
	envview "plume/internal/app/state/environment"
	stateext "plume/internal/app/state/extensions"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
)

// ContextSegment 表示上下文窗口统计条中的单个分段及其 token 计数。
type ContextSegment struct {
	Key    string
	Tokens int
}

// RepoScriptsCacheState 缓存当前工作区仓库脚本扫描结果（主线程独占）。
type RepoScriptsCacheState struct {
	Root    string
	At      time.Time
	Loading bool
	Gen     uint64
	Scripts []corescripts.ProjectScript
}

// ApprovalClaims 与 NewApprovalClaims 转发自 state/workflow，保持跨包调用签名零改动。
type ApprovalClaims = statewf.ApprovalClaims

var NewApprovalClaims = statewf.NewApprovalClaims

// StewardBannerState 保存主会话顶部展示的插件代管会话（Steward）只读快照（零 pluginhost 依赖）。
type StewardBannerState struct {
	Active                             bool
	PluginID, DisplayName, RelayNotice string
}

// AgentRuntimeState 承载主线程 UI 独占的工作流、诊断、扩展中心与插件设置界面状态。
type AgentRuntimeState struct {
	ProjectNoticeSigs     map[string]string
	Workflow              statewf.Runtime
	JobsPanel             statediag.JobsPanelState
	TracePanel            statediag.TracePanelState
	ScriptsSettings       statediag.ScriptsSettingsState
	SetupBar              statediag.SetupStatusBar
	Approvals             []*PendingApproval
	RunningScripts        map[string]*envview.RunningScriptInfo
	RepoScriptsCache      RepoScriptsCacheState
	Steward               StewardBannerState
	ExtHubCacheGen        uint64
	SidebarNav            stateext.SidebarNavState
	ExtensionsHub         stateext.HubState
	Elicitation           stateext.ElicitationState
	PendingHooks          stateext.PendingHooksState
	HookRunsModal         stateext.HookRunsModalState
	MemoryPreview         stateext.MemoryPreviewState
	SettingsPluginsActive bool
	PluginToggleFn        func(id string, enabled bool) error
}

// LeaveExtensions 若当前处于活动栏「扩展」页则切回「对话」页。
func (r *AgentRuntimeState) LeaveExtensions() {
	if r != nil && r.SidebarNav.IsExtensions() {
		r.SidebarNav.SwitchTo(stateext.PageChats)
	}
}

// IsStewardActiveNow 实时判断宿主当前是否处于插件代管会话状态（优先直查线程安全 Runtime 回调，回退 UI 快照）。
func (a *App) IsStewardActiveNow() bool {
	if a == nil {
		return false
	}
	if a.RT != nil && a.RT.Ext != nil && a.RT.Ext.IsStewardActiveFn != nil {
		return a.RT.Ext.IsStewardActiveFn()
	}
	return a.AgentRuntime.Steward.Active
}

// GlobalProjectSnapshot 将应用全局偏好转换为供 project.LoadProjectConfigWithGlobal 对比的纯值快照。
func (a *App) GlobalProjectSnapshot() project.GlobalSnapshot {
	return prefs.GlobalProjectSnapshot(a.Prefs)
}

// ApplyProjectRetryPolicy 将项目级重试策略覆写片段深合并至全局重试策略并做合法性归一化。
func ApplyProjectRetryPolicy(base llm.RetryPolicy, ov *project.RetryPolicyConfig) llm.RetryPolicy {
	return prefs.ApplyProjectRetryPolicy(base, ov)
}

// ExpectAsyncDispatch 委托至 UI 派发子句柄，声明生产异步 UI 生命周期。
func (r *Runtime) ExpectAsyncDispatch() {
	if u := r.ensureUI(); u != nil {
		u.ExpectAsyncDispatch()
	}
}

// BindDispatch 委托至 UI 派发子句柄绑定（或解绑）主线程调度函数并 FIFO 回放启动期缓冲回调。
func (r *Runtime) BindDispatch(fn func(fn func())) {
	if u := r.ensureUI(); u != nil {
		u.BindDispatch(fn)
	}
}

// HasDispatch 委托至 UI 派发子句柄报告当前是否已绑定活跃调度器且未关停。
func (r *Runtime) HasDispatch() bool {
	return r != nil && r.UI != nil && r.UI.HasDispatch()
}

// DispatchFn 在已绑定主线程调度器时返回 r.Dispatch，未绑定时返回 nil 供无头测试走同步内联路径。
func (r *Runtime) DispatchFn() func(func()) {
	if !r.HasDispatch() {
		return nil
	}
	return r.Dispatch
}

// Dispatch 委托至 UI 派发子句柄将回调投递至 UI 主线程。
func (r *Runtime) Dispatch(fn func()) {
	if u := r.ensureUI(); u != nil {
		u.Dispatch(fn)
	}
}

// PostUI 委托至 UI 派发子句柄安全投递回调；r 为 nil 时同步内联执行以兼容轻量无头单测。
func (r *Runtime) PostUI(fn func()) {
	if fn == nil {
		return
	}
	if r == nil {
		fn()
		return
	}
	r.ensureUI().PostUI(fn)
}

// CallUI 委托至 UI 派发子句柄在主线程同步执行 fn，同时实时遵循 r.LifeCtx 取消状态。
func (r *Runtime) CallUI(ctx context.Context, fn func()) bool {
	if r == nil {
		return callUIInline(ctx, nil, fn)
	}
	return r.ensureUI().callUIWithLife(ctx, r.LifeCtx, fn)
}

// Closed 返回在 Runtime.Close 开始关停时关闭的信号通道；零值 Runtime 返回 nil。
func (r *Runtime) Closed() <-chan struct{} {
	if r == nil || r.UI == nil {
		return nil
	}
	return r.UI.Closed()
}

// OnClose 注册资源解绑动作并返回注销函数。关停资源前同步执行，关停后的注册立即执行。
func (r *Runtime) OnClose(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	if r == nil {
		fn()
		return func() {}
	}
	u := r.ensureUI()
	u.dispatchMu.Lock()
	if r.closing {
		u.dispatchMu.Unlock()
		fn()
		return func() {}
	}
	callback := &runtimeCloseCallback{fn: fn}
	r.closeCallbacks = append(r.closeCallbacks, callback)
	u.dispatchMu.Unlock()
	return func() {
		u.dispatchMu.Lock()
		callback.fn = nil
		r.closeCallbacks = slices.DeleteFunc(r.closeCallbacks, func(item *runtimeCloseCallback) bool { return item == callback })
		u.dispatchMu.Unlock()
	}
}

func (r *Runtime) releaseCloseCallbacks() {
	u := r.ensureUI()
	u.dispatchMu.Lock()
	r.closing = true
	callbacks := r.closeCallbacks
	r.closeCallbacks = nil
	u.dispatchMu.Unlock()
	for _, callback := range callbacks {
		u.dispatchMu.Lock()
		fn := callback.fn
		callback.fn = nil
		u.dispatchMu.Unlock()
		if fn != nil {
			fn()
		}
	}
}

// PublishConfig 向后台协程单向发布最新的只读运行时配置快照。
func (r *Runtime) PublishConfig(cfg RuntimeConfig) {
	if r == nil {
		return
	}
	snap := cfg
	r.config.Store(&snap)
}

// Config 读取最近一次由主线程发布的运行时只读配置快照。
func (r *Runtime) Config() RuntimeConfig {
	if r != nil {
		if p := r.config.Load(); p != nil {
			return *p
		}
	}
	return RuntimeConfig{RetryPolicy: llm.DefaultRetryPolicy()}
}

// RetryPolicy 返回当前生效的全局重试策略快照。
func (r *Runtime) RetryPolicy() llm.RetryPolicy {
	return r.Config().RetryPolicy
}

func (r *Runtime) setCurrentSessionID(id string) {
	if r == nil {
		return
	}
	r.currentSessionID.Store(id)
}

// CurrentSessionID 无锁读取最近一次由主线程发布的当前活跃会话 ID；未设置或零值 Runtime 返回空串。
func (r *Runtime) CurrentSessionID() string {
	if r == nil {
		return ""
	}
	if v, ok := r.currentSessionID.Load().(string); ok {
		return v
	}
	return ""
}

// Spawn 在受 Runtime 生命周期追踪的后台协程中执行 fn。
func (r *Runtime) Spawn(fn func()) {
	if r == nil || fn == nil {
		return
	}
	r.turnWG.Add(1)
	go func() {
		defer r.turnWG.Done()
		fn()
	}()
}

// TrackTurn 手动登记一个后台任务生命周期并返回幂等结束回调。
func (r *Runtime) TrackTurn() func() {
	if r == nil {
		return func() {}
	}
	r.turnWG.Add(1)
	var once sync.Once
	return func() { once.Do(r.turnWG.Done) }
}

// WaitTurns 阻塞等待全部经 Spawn/TrackTurn 登记的在途后台任务完成。
func (r *Runtime) WaitTurns() {
	if r != nil {
		r.turnWG.Wait()
	}
}

// FlushDB 阻塞等待此前提交至 Data.DBWriter 的全部串行写库任务执行完毕。
func (r *Runtime) FlushDB() {
	if r != nil && r.Data != nil {
		r.Data.FlushDB()
	}
}

// TriggerMediaGC 将最新活跃草稿媒体保留集合提交给防抖单工作协程执行孤儿媒体清理。
func (r *Runtime) TriggerMediaGC(keep map[string]bool) {
	if r != nil && r.Data != nil {
		r.Data.TriggerMediaGC(keep)
	}
}

// OnSessionStopped 在会话被用户停止时同步通知协作中枢与子任务追踪器（零锁委托）。
func (r *Runtime) OnSessionStopped(sessionID string) {
	if r != nil && r.Collab != nil {
		r.Collab.OnSessionStopped(sessionID)
	}
}

// OnSessionArchived 在会话归档时结清协作中枢投递与来信账本（零锁委托）。
func (r *Runtime) OnSessionArchived(sessionID string) {
	if r != nil && r.Collab != nil {
		r.Collab.OnSessionArchived(sessionID)
	}
}

// OnSessionDeleted 在会话永久删除时清理全部协作、审批认领与流控运行态（零锁委托）。
func (r *Runtime) OnSessionDeleted(sessionID string) {
	if r != nil && r.Collab != nil {
		r.Collab.OnSessionDeleted(sessionID)
	}
}

// ResolveDesktopNotifySessionID 将系统桌面通知会话折回到未归档顶层父会话；独立插件会话或找不到有效父会话时返回 false。
func (a *App) ResolveDesktopNotifySessionID(sessionID string) (string, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || a == nil {
		return "", false
	}
	s, ok := a.FindSession(sid)
	if !ok {
		return sid, true
	}
	target := s
	if s.IsChild() || s.IsSubsession() {
		seen := map[string]bool{s.ID: true}
		cur := s
		for cur.IsChild() || cur.IsSubsession() {
			pid := strings.TrimSpace(cur.ParentSessionID)
			if pid == "" || seen[pid] {
				return "", false
			}
			seen[pid] = true
			parent, found := a.FindSession(pid)
			if !found {
				return "", false
			}
			cur = parent
		}
		target = cur
	}
	if target.Archived || strings.TrimSpace(target.Owner) != "" {
		return "", false
	}
	return target.ID, true
}

// DrawActionSpinner 绘制动作按钮与状态条的统一旋转指示器，并自动遵循当前减弱动效偏好。
func (a *App) DrawActionSpinner(size float32, col s.Color) {
	anim.DrawActionSpinner(size, col, a.ReduceMotion())
}

// WrapWebViewFactory 将返回 (*mygo.WebView, error) 的宿主工厂统一包装为外部插件槽位所需的无错工厂。
func WrapWebViewFactory(fn func(mygo.WebViewOptions) (*mygo.WebView, error)) func(mygo.WebViewOptions) *mygo.WebView {
	if fn == nil {
		return nil
	}
	return func(opts mygo.WebViewOptions) *mygo.WebView {
		wv, err := fn(opts)
		if err != nil {
			return nil
		}
		return wv
	}
}

// ExtractPopoutWebViewFactory 从独立弹出窗口句柄中提取兼容两类签名的 WebView 构造工厂。
func ExtractPopoutWebViewFactory(win PopoutWindow) func(mygo.WebViewOptions) *mygo.WebView {
	if win == nil {
		return nil
	}
	if f, ok := win.(interface {
		NewWebView(mygo.WebViewOptions) *mygo.WebView
	}); ok {
		return f.NewWebView
	}
	if f, ok := win.(interface {
		NewWebView(mygo.WebViewOptions) (*mygo.WebView, error)
	}); ok {
		return WrapWebViewFactory(f.NewWebView)
	}
	return nil
}

// ResolveSessionWebViewTarget 解析当前对话流/审批/代码块所属窗口（主窗或独立会话弹出窗）及其 WebView 构造工厂。
func ResolveSessionWebViewTarget(a *App, cp *ChatPane) (popout bool, windowID string, newWV func(mygo.WebViewOptions) *mygo.WebView) {
	windowID = "main"
	if sw := a.WindowPopout(); sw != nil {
		return true, "session-" + sw.SessionID, ExtractPopoutWebViewFactory(sw.Win)
	}
	if a != nil {
		var renderPane *ChatPane
		if curWin := a.CurrentWindow(); curWin != nil {
			renderPane = curWin.RenderPane
		}
		for _, cand := range []*ChatPane{renderPane, cp} {
			if cand == nil || !cand.IsPopout() {
				continue
			}
			if sw := a.PopoutWindowForPane(cand.ID); sw != nil {
				return true, "session-" + sw.SessionID, ExtractPopoutWebViewFactory(sw.Win)
			}
			if cand.SessionID != "" {
				if sw := a.Panels.SessionWindows[cand.SessionID]; sw != nil {
					return true, "session-" + sw.SessionID, ExtractPopoutWebViewFactory(sw.Win)
				}
				return true, "session-" + cand.SessionID, nil
			}
			return true, "session-", nil
		}
		newWV = WrapWebViewFactory(a.Host.NewWebView)
	}
	return false, windowID, newWV
}

// ResolvePanelWebViewTarget 解析右侧面板或独立弹出面板窗所属窗口、归属会话与 WebView 构造工厂。
func ResolvePanelWebViewTarget(
	a *App,
	tab *PanelTab,
	override func(mygo.WebViewOptions) (*mygo.WebView, error),
) (popout bool, windowID, sessionID string, newWV func(mygo.WebViewOptions) *mygo.WebView) {
	windowID = "main"
	if a != nil {
		sessionID = a.CurrentID
	}
	rawFactory := override
	if a != nil && tab != nil {
		for _, pw := range a.Panels.PanelWindows {
			if pw != nil && pw.Tab == tab {
				popout = true
				windowID = fmt.Sprintf("panel-%d", tab.Id)
				if pw.OwnerSessionID != "" {
					sessionID = pw.OwnerSessionID
				}
				if rawFactory != nil {
					return popout, windowID, sessionID, WrapWebViewFactory(rawFactory)
				}
				return popout, windowID, sessionID, ExtractPopoutWebViewFactory(pw.Win)
			}
		}
		if rawFactory == nil {
			rawFactory = a.Host.NewWebView
		}
	}
	return popout, windowID, sessionID, WrapWebViewFactory(rawFactory)
}

// RailMeterPopoverState 记录侧栏环形配额指示器的悬停详情卡状态（主线程独占，零锁）。
type RailMeterPopoverState struct {
	HoveredID, ShownID, Suppressed string
	HoverSince, LeaveSince         time.Time
	Handles                        map[string]ui.Element
	TopRight                       bool
	VisibleCount                   int
}

// 侧栏环形指标与自定义页侧栏纯值类型别名，供 sidebar/rail 域直接消费而无需引用插件扩展注册表包。
type (
	RailMeterRing              = stateplugins.RailMeterRing
	RailMeterKV                = stateplugins.RailMeterKV
	RailMeterItem              = stateplugins.RailMeterItem
	PageSidebarReq             = stateplugins.PageSidebarReq
	RailPageSidebarContributor = stateplugins.RailPageSidebarContributor
)

// UpdateStatus 标识应用自动更新状态机的顶层生命周期状态。
type UpdateStatus uint8

const (
	UpdateIdle UpdateStatus = iota
	UpdateChecking
	UpdateUpToDate
	UpdateAvailable
	UpdateDownloading
	UpdatePaused
	UpdateReady
	UpdateUnsupported
	UpdateError
)

// UpdatePhase 标识在线增量更新在下载、验签、差分合成与回退全量过程中的细粒度阶段。
type UpdatePhase string

const (
	UpdatePhaseNone              UpdatePhase = ""
	UpdatePhaseChecking          UpdatePhase = "checking"
	UpdatePhasePreparingBaseline UpdatePhase = "preparing_baseline"
	UpdatePhaseDownloadingPatch  UpdatePhase = "downloading_patch"
	UpdatePhaseVerifyingPatch    UpdatePhase = "verifying_patch"
	UpdatePhaseApplyingPatch     UpdatePhase = "applying_patch"
	UpdatePhaseFallbackFull      UpdatePhase = "fallback_full"
	UpdatePhaseDownloadingFull   UpdatePhase = "downloading_full"
	UpdatePhaseVerifyingFull     UpdatePhase = "verifying_full"
	UpdatePhaseReady             UpdatePhase = "ready"
	UpdatePhaseInstalling        UpdatePhase = "installing"
)

// UpdateReleaseMeta 描述可安装更新版本的渠道、增量/全量体积与节省比例快照。
type UpdateReleaseMeta struct {
	Channel      string
	IsDelta      bool
	FullSize     int64
	DeltaSize    int64
	SavedBytes   int64
	SavedPercent float64
}

// UpdateProgress 描述单次下载、验签、差分应用或回退全量时的细粒度进度与传输速率快照。
type UpdateProgress struct {
	Phase          UpdatePhase
	IsDelta        bool
	Downloaded     int64
	Total          int64
	BytesPerSec    float64
	SavedBytes     int64
	SavedPercent   float64
	Resumed        bool
	FallbackUsed   bool
	FallbackReason string
}

// UpdateRelease 描述单个可安装的应用更新发行版本句柄。
type UpdateRelease interface {
	Version() string
	Notes() string
	Install(ctx context.Context, progress func(downloaded, total int64)) error
}

// DeltaUpdateRelease 扩展 UpdateRelease，为 L0 OTA 增量更新提供体积对比、细粒度阶段进度、
// 断点状态清理与安装前复验重启闭环能力。
type DeltaUpdateRelease interface {
	UpdateRelease
	Metadata() UpdateReleaseMeta
	PrepareWithProgress(ctx context.Context, onProgress func(UpdateProgress)) error
	ApplyAndRelaunch(ctx context.Context) error
	ResetDownloadState() error
}

// AppUpdater 抽象应用自动更新检测与重启安装适配器。
type AppUpdater interface {
	Enabled() bool
	Check(ctx context.Context) (UpdateRelease, error)
	Relaunch()
}

// ChannelAppUpdater 扩展 AppUpdater，支持按更新发布渠道（stable / beta）拉取对应清单。
type ChannelAppUpdater interface {
	AppUpdater
	CheckForChannel(ctx context.Context, channel string) (UpdateRelease, error)
}

// CleanupAppUpdater 抽象应用启动期残留旧版本备份文件（.old / .prev）的静默清理能力。
type CleanupAppUpdater interface {
	CleanupOldFiles() error
}

// UpdateState 保存自动更新检查结果、增量体积对比、细粒度下载阶段、速率、后台预下载与弹窗状态（主线程独占）。
type UpdateState struct {
	Status           UpdateStatus
	Phase            UpdatePhase
	Version          string
	Notes            string
	Channel          string
	ErrText          string
	Downloaded       int64
	Total            int64
	SpeedBytesPerSec float64
	IsDelta          bool
	FullSize         int64
	DeltaSize        int64
	SavedBytes       int64
	SavedPercent     float64
	Resumed          bool
	FallbackUsed     bool
	FallbackReason   string
	PreDownloaded    bool
	AutoPreDownload  bool
	CheckedAt        time.Time
	Release          UpdateRelease
	Cancel           context.CancelFunc
	ActiveDone       chan struct{}
	Paused           bool
	OpGen            uint64
	DialogOpen       bool
	NotesScroll      *ui.ScrollState
}

// EffectiveTotalBytes 返回用于进度计算的有效总字节数（优先实时 Total，回退至当前模式预期体积）。
func (u UpdateState) EffectiveTotalBytes() int64 {
	if u.Total > 0 {
		return u.Total
	}
	if u.IsDelta && !u.FallbackUsed && u.DeltaSize > 0 {
		return u.DeltaSize
	}
	if u.FullSize > 0 {
		return u.FullSize
	}
	return 0
}

// FormatByteSize 将字节数格式化为面向用户的紧凑人类可读单位（如 4.2 MB / 820 KB）。
func FormatByteSize(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n < kb:
		return fmt.Sprintf("%d B", n)
	case n < mb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	case n < gb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/float64(gb))
	}
}

// FormatByteSpeed 将每秒字节数格式化为传输速率文本（≤0 返回空串）。
func FormatByteSpeed(bps float64) string {
	if bps <= 0 || math.IsNaN(bps) || math.IsInf(bps, 0) {
		return ""
	}
	return FormatByteSize(int64(math.Round(bps))) + "/s"
}

// FormatSavedPercent 将节省百分比四舍五入并钳制在 [0, 99] 区间，避免 99.99% 误显为 100%。
func FormatSavedPercent(pct float64) int {
	if pct <= 0 || math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	v := int(math.Round(pct))
	if v > 99 {
		return 99
	}
	return v
}
