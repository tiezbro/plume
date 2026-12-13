// agent_runtime.go 定义后台并发运行时域 Runtime 及其四大只读子域句柄（UI、Data、Collab、Ext）与四步优雅关停序。
package state

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/bgjobs"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	mcpstore "plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/wakeups"
	toolsext "plume/internal/core/agent/tools/ext"
	"plume/internal/core/commands/market"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/storage/actor"
	storageprefs "plume/internal/infra/storage/prefs"
)

// WorkspaceScope / PersonalizationPrefs / RailNav* 转发自底层契约包，便于垂直业务域统一经 state 引用。
type WorkspaceScope = workspace.Scope
type PersonalizationPrefs = prefs.PersonalizationPrefs
type RailNavSlot = stateplugins.RailNavSlot
type RailNavPlacement = stateplugins.RailNavPlacement

const (
	RailNavSlotTopBar       = stateplugins.RailNavSlotTopBar
	RailNavSlotShortcutList = stateplugins.RailNavSlotShortcutList

	RailNavPlacementAny          = stateplugins.RailNavPlacementAny
	RailNavPlacementTopBar       = stateplugins.RailNavPlacementTopBar
	RailNavPlacementShortcutList = stateplugins.RailNavPlacementShortcutList
)

var (
	NormalizedRailNavPlacement  = stateplugins.NormalizedRailNavPlacement
	EffectiveRailNavDefaultSlot = stateplugins.EffectiveRailNavDefaultSlot
)

// RuntimeConfig 是主线程单向发布给后台协程的只读配置快照，作为两域之间唯一的运行期热读配置通道。
type RuntimeConfig struct {
	RetryPolicy      llm.RetryPolicy
	pluginEnabled    map[string]bool
	nativeUIDisabled bool
}

// RuntimeOptions 描述 NewRuntime 构造期所需的持久化存储与回调配置。
type RuntimeOptions struct {
	DataDir         string
	Store           *session.Store
	Dispatch        func(fn func())
	TrashItem       func(string) error
	OnPrefsWriteErr func(error)
	InitialConfig   RuntimeConfig
}

// PopoutFocusTracker 无锁追踪当前处于聚焦状态的独立弹出窗口集合，供后台协程与跨线程安全查询（零 Mutex）。
type PopoutFocusTracker struct {
	focused sync.Map
	count   atomic.Int32
}

// SetFocused 幂等更新指定独立窗口句柄的聚焦状态并维护原子计数。
func (t *PopoutFocusTracker) SetFocused(key any, focused bool) {
	if t == nil || key == nil {
		return
	}
	if focused {
		if _, loaded := t.focused.LoadOrStore(key, struct{}{}); !loaded {
			t.count.Add(1)
		}
		return
	}
	if _, loaded := t.focused.LoadAndDelete(key); loaded {
		t.count.Add(-1)
	}
}

// HasFocused 无锁报告当前是否存在任意聚焦中的独立弹出窗口。
func (t *PopoutFocusTracker) HasFocused() bool {
	return t != nil && t.count.Load() > 0
}

type pendingDispatch struct {
	fn, onDrop func()
}

// UIDispatcher 独占管理后台协程向 UI 主线程的安全派发、启动 FIFO 缓冲、停机唤醒与独立窗聚焦追踪。
// 内部仅持有一把短临界区互斥锁 dispatchMu，严禁在持锁状态下调用外部回调函数。
type UIDispatcher struct {
	PopoutFocus *PopoutFocusTracker

	lifeCtx    context.Context
	dispatchMu sync.Mutex
	dispatch   func(fn func())
	pending    []pendingDispatch
	asyncUI    bool
	closed     bool
	closedCh   chan struct{}
}

const maxPendingStartupDispatches = 256

// NewUIDispatcher 构造 UI 主线程派发子句柄并初始化独立的 PopoutFocus 追踪器。
func NewUIDispatcher(lifeCtx context.Context, dispatch func(fn func())) *UIDispatcher {
	return &UIDispatcher{
		PopoutFocus: &PopoutFocusTracker{},
		lifeCtx:     lifeCtx,
		dispatch:    dispatch,
		asyncUI:     dispatch != nil,
		closedCh:    make(chan struct{}),
	}
}

// ExpectAsyncDispatch 声明当前生命周期处于生产异步 UI 模式：
// 在 BindDispatch 绑定真窗口前，PostUI 与 CallUI 均进入启动 FIFO 缓冲，绝不在后台线程内联执行。
func (u *UIDispatcher) ExpectAsyncDispatch() {
	if u == nil {
		return
	}
	u.dispatchMu.Lock()
	if !u.closed {
		u.asyncUI = true
	}
	u.dispatchMu.Unlock()
}

// BindDispatch 绑定（或解绑）主线程 UI 调度函数；首次绑定非空调度器时按 FIFO 冲刷启动期缓冲回调。
func (u *UIDispatcher) BindDispatch(fn func(fn func())) {
	if u == nil {
		return
	}
	u.dispatchMu.Lock()
	if u.closed {
		u.dispatchMu.Unlock()
		return
	}
	u.dispatch = fn
	if fn != nil {
		u.asyncUI = true
	}
	var queued []pendingDispatch
	if fn != nil && len(u.pending) > 0 {
		queued = u.pending
		u.pending = nil
	}
	u.dispatchMu.Unlock()
	for _, item := range queued {
		fn(item.fn)
	}
}

// HasDispatch 报告当前是否已绑定活跃的 UI 主线程调度器且尚未关停。
func (u *UIDispatcher) HasDispatch() bool {
	if u == nil {
		return false
	}
	u.dispatchMu.Lock()
	ok := !u.closed && u.dispatch != nil
	u.dispatchMu.Unlock()
	return ok
}

// DispatchFn 在已绑定主线程调度器时返回 u.Dispatch，未绑定（如无头单测）时返回 nil。
func (u *UIDispatcher) DispatchFn() func(func()) {
	if !u.HasDispatch() {
		return nil
	}
	return u.Dispatch
}

// Closed 返回在 UIDispatcher.Close 关停时关闭的只读通道；未初始化时返回 nil。
func (u *UIDispatcher) Closed() <-chan struct{} {
	if u == nil {
		return nil
	}
	return u.closedCh
}

func (u *UIDispatcher) enqueuePendingLocked(item pendingDispatch) func() {
	if len(u.pending) >= maxPendingStartupDispatches {
		evicted := u.pending[0]
		copy(u.pending, u.pending[1:])
		u.pending[len(u.pending)-1] = item
		return evicted.onDrop
	}
	u.pending = append(u.pending, item)
	return nil
}

func (u *UIDispatcher) dispatchOrBuffer(fn func(), allowInline bool) {
	u.dispatchMu.Lock()
	if u.closed {
		u.dispatchMu.Unlock()
		return
	}
	d := u.dispatch
	if d == nil {
		if !allowInline || u.asyncUI {
			onDrop := u.enqueuePendingLocked(pendingDispatch{fn: fn})
			u.dispatchMu.Unlock()
			if onDrop != nil {
				onDrop()
			}
			return
		}
		u.dispatchMu.Unlock()
		fn()
		return
	}
	u.dispatchMu.Unlock()
	d(fn)
}

// Dispatch 将回调安全投递至 UI 主线程执行：启动未绑定时入 FIFO 缓冲，关停后安全忽略。
func (u *UIDispatcher) Dispatch(fn func()) {
	if u == nil || fn == nil {
		return
	}
	u.dispatchOrBuffer(fn, false)
}

// PostUI 将回调投递至 UI 主线程执行：异步模式下绝不在后台线程内联执行；未启用异步调度的无头单测可同步内联。
func (u *UIDispatcher) PostUI(fn func()) {
	if fn == nil {
		return
	}
	if u == nil {
		fn()
		return
	}
	u.dispatchOrBuffer(fn, true)
}

// CallUI 供后台协程在 UI 主线程同步执行 fn 并等待完成；若 ctx、lifeCtx 取消或派发器关闭则立即返回 false 且保证 fn 永不迟发执行。
func (u *UIDispatcher) CallUI(ctx context.Context, fn func()) bool {
	if u == nil {
		return callUIInline(ctx, nil, fn)
	}
	return u.callUIWithLife(ctx, u.lifeCtx, fn)
}

func callUIInline(ctx, lifeCtx context.Context, fn func()) bool {
	if fn == nil || (ctx != nil && ctx.Err() != nil) || (lifeCtx != nil && lifeCtx.Err() != nil) {
		return false
	}
	fn()
	return true
}

func (u *UIDispatcher) callUIWithLife(ctx, lifeCtx context.Context, fn func()) bool {
	if u == nil {
		return callUIInline(ctx, lifeCtx, fn)
	}
	if lifeCtx == nil {
		lifeCtx = u.lifeCtx
	}
	if fn == nil || (ctx != nil && ctx.Err() != nil) || (lifeCtx != nil && lifeCtx.Err() != nil) {
		return false
	}
	u.dispatchMu.Lock()
	if u.closed {
		u.dispatchMu.Unlock()
		return false
	}
	d := u.dispatch
	if d == nil && !u.asyncUI {
		u.dispatchMu.Unlock()
		fn()
		return true
	}
	done := make(chan struct{})
	var execState atomic.Int32 // 0=pending, 1=running, 2=canceled/dropped
	wrapped := func() {
		if !execState.CompareAndSwap(0, 1) {
			return
		}
		defer close(done)
		fn()
	}
	// 因为启动队列满额淘汰时 wrapped 永不执行，所以 onDrop 与 wrapped 共享唯一一次 close(done) 权。
	onDrop := func() {
		if execState.CompareAndSwap(0, 2) {
			close(done)
		}
	}
	if d == nil {
		evictedDrop := u.enqueuePendingLocked(pendingDispatch{fn: wrapped, onDrop: onDrop})
		u.dispatchMu.Unlock()
		if evictedDrop != nil {
			evictedDrop()
		}
	} else {
		u.dispatchMu.Unlock()
		d(wrapped)
	}
	var ctxDone, lifeDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	if lifeCtx != nil {
		lifeDone = lifeCtx.Done()
	}
	select {
	case <-done:
		return execState.Load() == 1
	case <-ctxDone:
	case <-lifeDone:
	case <-u.closedCh:
	}
	if execState.CompareAndSwap(0, 2) {
		return false
	}
	<-done
	return execState.Load() == 1
}

// Close 幂等封闭派发器并立即关闭 closedCh 唤醒全部阻塞中的 CallUI 返回 false。
func (u *UIDispatcher) Close() {
	if u == nil {
		return
	}
	u.dispatchMu.Lock()
	if u.closed {
		u.dispatchMu.Unlock()
		return
	}
	u.closed = true
	u.dispatch = nil
	u.pending = nil
	if u.closedCh != nil {
		close(u.closedCh)
	}
	u.dispatchMu.Unlock()
}

// DataHub 集中持有数据目录、会话/诊断存储、持久化设置库及全部串行落盘写队列（构造期一次建齐）。
type DataHub struct {
	DataDir       string
	Store         *session.Store
	Diagnostics   *corediag.Store
	NativeUIDiags *agent.NativeUIDiagnostics
	PrefsWriter   *storageprefs.Writer
	DBWriter      *actor.SerialQueue
	ProjectWriter *actor.SerialQueue
	AlwaysAllow   *agent.AlwaysAllowStore
	PromptPresets *prompt.PresetStore
	ScratchMgr    *scratch.Manager
	FileChanges   *filechanges.Manager
	MediaGC       *actor.LatestWorker[map[string]bool]
}

// FlushDB 阻塞等待此前提交至 DBWriter 的全部串行写库任务执行完毕。
func (d *DataHub) FlushDB() {
	if d != nil && d.DBWriter != nil {
		d.DBWriter.Flush()
	}
}

// TriggerMediaGC 将最新活跃草稿媒体保留集合提交给防抖单工作协程执行孤儿媒体清理。
func (d *DataHub) TriggerMediaGC(keep map[string]bool) {
	if d != nil && d.MediaGC != nil {
		d.MediaGC.Trigger(keep)
	}
}

// Close 按依赖逆序排空并关闭 MediaGC、串行写队列（DB/Project/Prefs）、诊断库与会话草稿落盘队列。
func (d *DataHub) Close() {
	if d == nil {
		return
	}
	if d.MediaGC != nil {
		d.MediaGC.Close()
	}
	if d.DBWriter != nil {
		d.DBWriter.Close()
	}
	if d.ProjectWriter != nil {
		d.ProjectWriter.Close()
	}
	if d.PrefsWriter != nil {
		d.PrefsWriter.Close()
	}
	if d.Diagnostics != nil {
		if err := d.Diagnostics.Close(); err != nil {
			log.Printf("plume: close diagnostics.db failed: %v", err)
		}
	}
	if d.Store != nil {
		flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := d.Store.FlushAllDrafts(flushCtx); err != nil {
			log.Printf("plume: flush session drafts failed: %v", err)
		}
		cancel()
	}
}

// CollabHub 收口多智能体协作协调器（嵌入 L1 *delivery.Coordinator）、防死循环流控守卫与审批认领表。
type CollabHub struct {
	*delivery.Coordinator
	PeerPacer      *guard.PeerPacer
	Waiters        guard.PendingWaiters
	ApprovalClaims *statewf.ApprovalClaims
}

// NewCollabHub 创建并装配完整的协作子域句柄，默认将 Waiters 绑定为内嵌的 Coordinator。
func NewCollabHub() *CollabHub {
	coord := delivery.NewCoordinator(delivery.CoordinatorOptions{})
	return &CollabHub{
		Coordinator:    coord,
		PeerPacer:      guard.NewPeerPacer(),
		Waiters:        coord,
		ApprovalClaims: statewf.NewApprovalClaims(),
	}
}

// OnSessionStopped 在会话停止时委托协作协调器取消子任务并保持来信安全投递语义。
func (c *CollabHub) OnSessionStopped(sessionID string) {
	if c == nil || sessionID == "" || c.Coordinator == nil {
		return
	}
	c.Coordinator.OnSessionStopped(sessionID)
}

// OnSessionArchived 在会话归档时结清协作中枢投递与来信账本。
func (c *CollabHub) OnSessionArchived(sessionID string) {
	if c == nil || sessionID == "" || c.Coordinator == nil {
		return
	}
	c.Coordinator.OnSessionArchived(sessionID)
}

// OnSessionDeleted 在会话永久删除时清理全部协作组件、审批认领与流控计数。
func (c *CollabHub) OnSessionDeleted(sessionID string) {
	if c == nil || sessionID == "" {
		return
	}
	if c.Coordinator != nil {
		c.Coordinator.OnSessionDeleted(sessionID)
	}
	if c.PeerPacer != nil {
		c.PeerPacer.ForgetSession(sessionID)
	}
	if c.ApprovalClaims != nil {
		c.ApprovalClaims.ForgetSession(sessionID)
	}
}

// Close 幂等关停内嵌协作协调器。
func (c *CollabHub) Close() {
	if c != nil && c.Coordinator != nil {
		c.Coordinator.Close()
	}
}

// ExtensionHub 聚合后台任务、定时唤醒、仓库脚本/工作树、扩展包、插件市场与插件注册表。
type ExtensionHub struct {
	Plugins            *stateplugins.Registry
	PluginMCPDirs      func() []mcpstore.PluginDir
	DynamicMCPServers  func() []mcpstore.ServerConfig
	BgJobs             *bgjobs.Manager
	Wakeups            *wakeups.Manager
	Scripts            *corescripts.Store
	WorktreeInit       corescripts.WorktreeInitRunner
	TermExec           bgjobs.TerminalExecutor
	ExtBundle          *toolsext.Bundle
	MarketClient       *market.Client
	MarketStore        *market.Store
	MarketAutoUpdater  *market.AutoUpdater
	IsStewardActiveFn  func() bool
	OnSessionTruncated func(sessionID string)
	OnSessionForked    func(sourceSessionID, forkedSessionID string)
	ShutdownPlugins    func(ctx context.Context) error
}

// Close 按序关停外部/内置插件宿主进程树、后台任务、定时唤醒及扩展子系统。
func (e *ExtensionHub) Close(ctx context.Context) {
	if e == nil {
		return
	}
	if e.ShutdownPlugins != nil {
		if err := e.ShutdownPlugins(ctx); err != nil {
			log.Printf("plume: shutdown plugins warning: %v", err)
		}
	}
	if e.BgJobs != nil {
		e.BgJobs.CloseAll()
	}
	if e.Wakeups != nil {
		e.Wakeups.Close()
	}
	if e.ExtBundle != nil {
		if err := e.ExtBundle.Close(ctx); err != nil {
			log.Printf("plume: close ext bundle warning: %v", err)
		}
	}
}

// Runtime 是后台并发执行域的唯一宿主句柄，由 UI、Data、Collab、Ext 四大只读子域句柄组成。
// 所有子域句柄在 NewRuntime 构造期一次性就绪且指针拓扑不可变；后台协程回写 UI 状态必须经 Dispatch 回到主线程。
type Runtime struct {
	UI     *UIDispatcher
	Data   *DataHub
	Collab *CollabHub
	Ext    *ExtensionHub

	LifeCtx    context.Context
	LifeCancel context.CancelFunc
	Agent      *agent.Kernel

	config           atomic.Pointer[RuntimeConfig]
	currentSessionID atomic.Value
	turnWG           sync.WaitGroup
	uiOnce           sync.Once
	closeOnce        sync.Once
	// 关闭回调归 Runtime 所有，与 UI 封闭共用 UI.dispatchMu，回调始终在锁外执行。
	closing        bool
	closeCallbacks []*runtimeCloseCallback
}

type runtimeCloseCallback struct{ fn func() }

func (r *Runtime) ensureUI() *UIDispatcher {
	if r == nil {
		return nil
	}
	if r.UI != nil {
		return r.UI
	}
	r.uiOnce.Do(func() {
		if r.UI == nil {
			r.UI = NewUIDispatcher(r.LifeCtx, nil)
		}
	})
	return r.UI
}

// NewRuntime 一次性创建并初始化 UI 派发器、数据写队列、协作协调器与扩展子域句柄。
func NewRuntime(opts RuntimeOptions) *Runtime {
	lifeCtx, cancelLife := context.WithCancelCause(context.Background())
	lifeCancel := func() { cancelLife(agent.ErrTurnInterrupted) }

	data := &DataHub{
		DataDir:       opts.DataDir,
		Store:         opts.Store,
		NativeUIDiags: agent.NewNativeUIDiagnostics(),
		AlwaysAllow:   agent.NewAlwaysAllowStore(opts.DataDir),
		PrefsWriter:   storageprefs.NewWriter(opts.DataDir, opts.OnPrefsWriteErr),
		DBWriter:      actor.NewSerialQueue(),
		ProjectWriter: actor.NewSerialQueue(),
		PromptPresets: prompt.NewPresetStore(opts.DataDir, opts.TrashItem),
		ScratchMgr:    scratch.NewManager(opts.DataDir),
		FileChanges:   filechanges.NewManager(opts.DataDir),
	}
	if opts.Store != nil && opts.DataDir != "" {
		store := opts.Store
		mediaDir := filepath.Join(opts.DataDir, "session-media")
		data.MediaGC = actor.NewLatestWorker[map[string]bool](func(keep map[string]bool) {
			if _, err := store.GarbageCollectMedia(context.Background(), mediaDir, keep); err != nil {
				log.Printf("plume: media gc failed: %v", err)
			}
		})
	}

	r := &Runtime{
		UI:         NewUIDispatcher(lifeCtx, opts.Dispatch),
		Data:       data,
		Collab:     NewCollabHub(),
		Ext:        &ExtensionHub{},
		LifeCtx:    lifeCtx,
		LifeCancel: lifeCancel,
	}
	cfg := opts.InitialConfig
	if cfg.RetryPolicy == (llm.RetryPolicy{}) {
		cfg.RetryPolicy = llm.DefaultRetryPolicy()
	}
	r.PublishConfig(cfg)
	return r
}

// Close 按固定四步优雅关停序幂等回收后台运行时：
//  1. 封闭 UIDispatcher 并唤醒所有阻塞中的 CallUI，随后在锁外同步释放运行时订阅；
//  2. 取消 LifeCtx、执行 onBeforeWait 并限时等待活跃 Turn 协程收敛；
//  3. 执行 onAfterWait，关停 Collab 协作协调器与 Ext 外部/内置插件宿主进程树及后台任务；
//  4. 按依赖逆序排空并关闭 Data 的 MediaGC / DBWriter / ProjectWriter / PrefsWriter / Diagnostics / Sessions 草稿队列。
func (r *Runtime) Close(waitTimeout time.Duration, onBeforeWait func(), onAfterWait func()) {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		// Step 1: 先唤醒全部阻塞 CallUI，再释放订阅，避免解绑等待已停泵的 UI。
		if r.UI != nil {
			r.UI.Close()
		}
		r.releaseCloseCallbacks()

		// Step 2: 取消全局生命周期上下文并限时等待活跃 Turn 收敛。
		if r.LifeCancel != nil {
			r.LifeCancel()
		}
		if onBeforeWait != nil {
			onBeforeWait()
		}
		if waitTimeout <= 0 {
			waitTimeout = 2 * time.Second
		}
		turnsDone := make(chan struct{})
		go func() {
			r.turnWG.Wait()
			close(turnsDone)
		}()
		select {
		case <-turnsDone:
		case <-time.After(waitTimeout):
		}

		// Step 3: 关停协作中枢与外部/内置插件宿主进程树及后台扩展子系统。
		if onAfterWait != nil {
			onAfterWait()
		}
		if r.Collab != nil {
			r.Collab.Close()
		}
		if r.Ext != nil {
			shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
			r.Ext.Close(shutCtx)
			shutCancel()
		}

		// Step 4: 按依赖逆序排空并关闭媒体清理、写盘队列、诊断库与会话草稿队列。
		if r.Data != nil {
			r.Data.Close()
		}
	})
}
