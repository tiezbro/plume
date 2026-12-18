// agent_runtime_hubs.go 定义后台运行时域的 DataHub、CollabHub 与 ExtensionHub 三大子域句柄及其有序关停逻辑。
package state

import (
	"context"
	"log"
	"sync/atomic"
	"time"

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
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/storage/actor"
	storageprefs "plume/internal/infra/storage/prefs"
)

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

// ExtensionHub 聚合后台任务、定时唤醒、仓库脚本/工作树、扩展包与插件市场句柄。
type ExtensionHub struct {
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
	stewardActiveFn    atomic.Pointer[func() bool]
	OnSessionTruncated func(sessionID string)
	OnSessionForked    func(sourceSessionID, forkedSessionID string)
	ShutdownPlugins    func(ctx context.Context) error
}

// SetStewardActiveFn 原子替换插件运行时的全局 Steward 激活探针，并返回旧回调以便幂等解绑恢复。
func (e *ExtensionHub) SetStewardActiveFn(fn func() bool) func() bool {
	if e == nil {
		return nil
	}
	var next *func() bool
	if fn != nil {
		cp := fn
		next = &cp
	}
	prev := e.stewardActiveFn.Swap(next)
	if prev == nil {
		return nil
	}
	return *prev
}

// HasStewardActiveFn 线程安全地报告当前是否已绑定实时插件 Steward 激活探针。
func (e *ExtensionHub) HasStewardActiveFn() bool {
	return e != nil && e.stewardActiveFn.Load() != nil
}

// IsStewardActive 线程安全地读取插件运行时的全局 Steward 激活态（无锁原子读）。
func (e *ExtensionHub) IsStewardActive() bool {
	if e == nil {
		return false
	}
	if ptr := e.stewardActiveFn.Load(); ptr != nil && *ptr != nil {
		return (*ptr)()
	}
	return false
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
