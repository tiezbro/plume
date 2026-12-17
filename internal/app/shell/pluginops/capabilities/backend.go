// backend.go 实现零 *state.App 与零窗口依赖的纯后端高阶插件能力宿主 Backend，
// 核心入口为 NewBackend、BuildCapextDeps、HostServices 以及后台任务/唤醒/工具目录查询。
package capabilities

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

var (
	// ErrUIControllerUnavailable 表示在无桌面窗口的纯后端模式下调用了需要 UI 会话控制器的操作。
	ErrUIControllerUnavailable = errors.New("ui session controller unavailable")
	// ErrUIPlanPanelUnavailable 表示在无桌面窗口的纯后端模式下请求打开计划面板。
	ErrUIPlanPanelUnavailable = errors.New("ui plan panel unavailable")
	// ErrNoModelConfigured 表示当前未配置可用的直连文本补全模型。
	ErrNoModelConfigured = errors.New("no available model configured")
	// ErrNoImageModelConfigured 表示当前未配置可用的图像生成模型。
	ErrNoImageModelConfigured = errors.New("no image generation model configured")
)

// BackendDeps 汇集构造纯后端插件能力宿主 Backend 所需的底座句柄，编译期严禁持有 *state.App 或任何窗口。
type BackendDeps struct {
	RT          *state.Runtime
	PluginRT    *pluginruntime.Runtime
	Store       *session.Store
	DataDir     string
	ProviderReg *providers.Registry
}

// Backend 承载与窗口及 *state.App 完全隔离的纯后端高阶插件能力宿主实现。
// 所有方法均可在任意后台协程并发安全调用；在独立后端模式下，依赖桌面 UI 的操作返回明确不可用错误。
type Backend struct {
	rt       *state.Runtime
	pluginRT *pluginruntime.Runtime
	store    *session.Store
	dataDir  string
	provReg  *providers.Registry
}

var (
	_ capext.SessionOps = (*Backend)(nil)
	_ capext.PeerOps    = (*Backend)(nil)
	_ capext.ModelOps   = (*Backend)(nil)
	_ capext.ChangesOps = (*Backend)(nil)
)

// NewBackend 构造零窗口、零 *state.App 依赖的纯后端插件能力宿主。
// 若 deps.Store 或 deps.DataDir 为空且 deps.RT.Data 已初始化，自动回填运行时持有的存储与数据目录。
func NewBackend(deps BackendDeps) *Backend {
	store := deps.Store
	if store == nil && deps.RT != nil && deps.RT.Data != nil {
		store = deps.RT.Data.Store
	}
	dataDir := strings.TrimSpace(deps.DataDir)
	if dataDir == "" && deps.RT != nil && deps.RT.Data != nil {
		dataDir = strings.TrimSpace(deps.RT.Data.DataDir)
	}
	return &Backend{
		rt:       deps.RT,
		pluginRT: deps.PluginRT,
		store:    store,
		dataDir:  dataDir,
		provReg:  deps.ProviderReg,
	}
}

// BuildCapextDeps 基于当前纯后端宿主构造基础 capext.Deps，包含会话、同伴、工具列表、模型、媒体、Git、变更、协作与审计日志。
func (b *Backend) BuildCapextDeps() capext.Deps {
	if b == nil {
		return capext.Deps{}
	}
	deps := capext.Deps{
		Store:      b.store,
		DataDir:    b.dataDir,
		SessionOps: b,
		PeerOps:    b,
		ListTools:  b.listTools,
		ModelOps:   b,
		MediaOps:   sessionops.PluginMediaStore{DataDir: b.dataDir},
		GitOps:     GitOps{},
		ChangesOps: b,
		AuditLog: func(entry capext.AuditEntry) {
			log.Printf("plume: capext %s", capext.FormatAuditEntry(entry))
		},
	}
	if b.rt != nil && b.rt.Collab != nil {
		deps.CollabHub = b.rt.Collab.Hub()
		deps.LetterLedger = b.rt.Collab.Ledger()
		deps.CauseTracker = b.rt.Collab.Causes()
		deps.PeerPacer = b.rt.Collab.PeerPacer
		deps.TaskLedger = b.rt.Collab.Tasks()
		deps.SpawnedReports = b.rt.Collab.SpawnedReports()
	}
	if b.rt != nil && b.rt.Agent != nil {
		deps.Resources = b.rt.Agent.ResourceRouter()
	}
	return deps
}

// HostServices 返回纯后端模式的宿主服务集合（仅提供基于持久化消息记录的计划查询，请求打开面板时明确报错）。
func (b *Backend) HostServices() pluginruntime.HostServices {
	return pluginruntime.HostServices{
		Plan: b.queryStoredPlan,
	}
}

func (b *Backend) queryStoredPlan(ctx context.Context, _, sid string, open bool) (json.RawMessage, error) {
	if sid = strings.TrimSpace(sid); sid == "" && b.rt != nil {
		sid = strings.TrimSpace(b.rt.CurrentSessionID())
	}
	var plan *workflow.UnifiedPlan
	if b.store != nil && sid != "" {
		msgs, err := b.store.Messages(ctx, sid)
		if err != nil {
			return nil, err
		}
		plan = workflow.LatestUnifiedPlan(msgs)
	}
	if open && plan != nil {
		return nil, ErrUIPlanPanelUnavailable
	}
	return json.Marshal(map[string]any{
		"sessionId": sid,
		"plan":      plan,
		"opened":    false,
	})
}

func formatOptionalUTC(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ListJobs 列出指定会话当前登记的全部后台任务快照；后台任务管理器未就绪时返回空切片。
func (b *Backend) ListJobs(_ context.Context, sid string) (any, error) {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.BgJobs == nil {
		return []any{}, nil
	}
	return b.rt.Ext.BgJobs.List(sid), nil
}

// StopJob 终止指定的后台任务；后台任务管理器不可用时返回明确错误。
func (b *Backend) StopJob(_ context.Context, _, jobID string) error {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.BgJobs == nil {
		return errors.New("background jobs manager unavailable")
	}
	return b.rt.Ext.BgJobs.Kill(jobID, false)
}

// JobOutput 读取指定后台任务的当前输出文本；后台任务管理器不可用时返回明确错误。
func (b *Backend) JobOutput(ctx context.Context, sid, jobID string) (string, error) {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.BgJobs == nil {
		return "", errors.New("background jobs manager unavailable")
	}
	res, err := b.rt.Ext.BgJobs.ReadOutput(ctx, sid, jobID, false)
	return res.Output, err
}

// ScratchDir 确保并返回指定会话专属的隔离 scratch 目录绝对路径。
func (b *Backend) ScratchDir(_ context.Context, sid string) (string, error) {
	if b == nil || b.rt == nil || b.rt.Data == nil || b.rt.Data.ScratchMgr == nil {
		return "", errors.New("scratch manager unavailable")
	}
	return b.rt.Data.ScratchMgr.EnsureSessionDir(sid)
}

// ListWakeups 列出指定会话已登记的全部延迟唤醒与定时轮询项；唤醒管理器未就绪时返回空切片。
func (b *Backend) ListWakeups(_ context.Context, sid string) (any, error) {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.Wakeups == nil {
		return []any{}, nil
	}
	return b.rt.Ext.Wakeups.List(sid), nil
}

// ScheduleWakeup 为指定会话注册延迟唤醒或 Cron 定时唤醒项，返回归一化后的唤醒元信息。
func (b *Backend) ScheduleWakeup(_ context.Context, req capext.WakeupScheduleRequest) (capext.WakeupInfo, error) {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.Wakeups == nil {
		return capext.WakeupInfo{}, errors.New("wakeups manager unavailable")
	}
	reason := cmp.Or(strings.TrimSpace(req.Reason), "plugin wakeup")
	cron := strings.TrimSpace(req.CronExpr)
	if cron != "" {
		e, err := b.rt.Ext.Wakeups.CreateCron(req.SessionID, req.CallID, cron, req.Prompt, reason, req.Recurring)
		if err != nil {
			return capext.WakeupInfo{}, err
		}
		return capext.WakeupInfo{
			ID:        e.ID,
			SessionID: e.SessionID,
			Kind:      string(e.Kind),
			CronExpr:  e.CronExpr,
			Recurring: e.Recurring,
			Prompt:    e.Prompt,
			Reason:    e.Reason,
			NextAt:    formatOptionalUTC(e.NextAt),
			ExpiresAt: formatOptionalUTC(e.ExpiresAt),
		}, nil
	}
	e, clamped, err := b.rt.Ext.Wakeups.ScheduleWakeup(req.SessionID, req.CallID, req.DelaySeconds, req.Prompt, reason)
	if err != nil {
		return capext.WakeupInfo{}, err
	}
	return capext.WakeupInfo{
		ID:        e.ID,
		SessionID: e.SessionID,
		Kind:      string(e.Kind),
		Prompt:    e.Prompt,
		Reason:    e.Reason,
		NextAt:    formatOptionalUTC(e.NextAt),
		ExpiresAt: formatOptionalUTC(e.ExpiresAt),
		Clamped:   clamped,
	}, nil
}

// CancelWakeup 取消指定会话下的目标唤醒项；不存在时包装 os.ErrNotExist 返回错误。
func (b *Backend) CancelWakeup(_ context.Context, sid, wid string) error {
	if b == nil || b.rt == nil || b.rt.Ext == nil || b.rt.Ext.Wakeups == nil {
		return errors.New("wakeups manager unavailable")
	}
	if _, ok := b.rt.Ext.Wakeups.Delete(sid, wid); !ok {
		return fmt.Errorf("wakeup %q not found: %w", wid, os.ErrNotExist)
	}
	return nil
}

func (b *Backend) listTools(ctx context.Context, sid string) ([]capext.ToolMetaSummary, error) {
	if b == nil || b.rt == nil || b.rt.Agent == nil || b.rt.Agent.Registry() == nil {
		return []capext.ToolMetaSummary{}, nil
	}
	isTopLevel := true
	if sid != "" && b.store != nil {
		if sum, err := b.store.Get(ctx, sid); err == nil {
			isTopLevel = !sum.IsChild() && !sum.IsSubsession() && sum.SessionKind() == session.SessionKindTop
		}
	}
	agentFilter := b.rt.Agent.SessionToolFilter()
	var extFilter agent.SessionToolFilter
	if b.pluginRT != nil {
		extFilter = b.pluginRT.ToolFilter()
	}
	filter := func(sessionID string, t agent.Tool) bool {
		if agentFilter != nil && !agentFilter(sessionID, t) {
			return false
		}
		if extFilter != nil && !extFilter(sessionID, t) {
			return false
		}
		return true
	}
	metas := b.rt.Agent.Registry().ToolMetasForSession(sid, isTopLevel, filter)
	out := make([]capext.ToolMetaSummary, 0, len(metas))
	for _, m := range metas {
		out = append(out, capext.ToolMetaSummary{
			Name:     m.Name,
			Kind:     string(m.Kind),
			Plugin:   m.Plugin,
			Category: m.Category,
			Builtin:  m.Builtin,
		})
	}
	return out, nil
}
