// catalog.go 向应用壳层暴露不泄漏 internal/plugin/host 类型的插件 v2 唯一目录快照、只读启用查询与类型化生命周期事件分发入口。
package pluginruntime

import (
	"context"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

const hookForwardQueueSize = 64

// PluginServiceConflict 描述单个外部插件在跨插件命名服务裁决中的冲突状态（纯值类型，不暴露内部宿主类型）。
type PluginServiceConflict struct {
	Service        string
	WinnerPluginID string
	IsWinner       bool
	Others         []string
}

// PluginEntry 是面向应用壳层与设置页暴露的插件目录摘要（统一覆盖内置契约与外部插件），仅包含基础类型与公开契约类型。
type PluginEntry struct {
	ID               string
	Name             string
	Description      string
	Version          string
	Generation       string
	Origin           string
	Runtime          string
	Dir              string
	Shadows          []string
	DesiredEnabled   bool
	Phase            string // "stopped" | "starting" | "ready" | "degraded" | "faulted"
	Status           string // "enabled" | "disabled" | "unavailable"
	Reason           string
	ToolCount        int
	Capabilities     []string
	HasSettings      bool
	CanDisable       bool
	Observe          string
	Manage           string
	EnabledOrder     uint64
	UISlots          []pluginapi.UISlotDecl
	ServiceConflicts []PluginServiceConflict
}

// CatalogVersion 返回外部插件目录与子系统同步完成后的原子单调递增版本号（混入宿主快照序避免停用窗口缓存滞后）。
func (rt *Runtime) CatalogVersion() uint64 {
	if rt == nil {
		return 0
	}
	ver := rt.catalogVersion.Load()
	if rt.host != nil {
		ver += rt.host.SnapshotSeq()
	}
	return ver
}

// IsPluginEnabled 以 O(1) 零分配方式查询指定插件当前是否处于已启用激活态。
func (rt *Runtime) IsPluginEnabled(pluginID string) bool {
	if rt == nil {
		return false
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return false
	}
	rt.mu.RLock()
	_, ok := rt.activePlugins[pid]
	rt.mu.RUnlock()
	return ok
}

// PluginDisabledEvent 描述插件停用/卸载时在对账临界区内同步采样的不可变水位快照，
// 供壳层按精确代际与挂载序号隔离清理，防止迟到停用回调误伤随后重启用产生的新实例与新页面。
type PluginDisabledEvent struct {
	PluginID          string
	CutoffMountSeq    uint64
	CutoffInstanceGen uint64
	StateEpoch        uint64
}

// PluginStateEpoch 返回指定插件启停状态跃迁的单调版本号（只增不减），用于锁外回调复核并发重启用。
func (rt *Runtime) PluginStateEpoch(pluginID string) uint64 {
	if rt == nil {
		return 0
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return 0
	}
	rt.mu.RLock()
	epoch := rt.stateEpoch[pid]
	rt.mu.RUnlock()
	return epoch
}

// SetMountSeqProvider 注入无锁 UI 挂载序号水位读取函数，供对账提交停用态时同步采样精确 CutoffMountSeq。
func (rt *Runtime) SetMountSeqProvider(fn func() uint64) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.mountSeqFn = fn
	rt.mu.Unlock()
}

// SetOnPluginDisabledCallback 绑定插件停用、撤销信任、热重载消失或卸载时的清理回调（携带同步采样水位，供壳层精准清理）。
func (rt *Runtime) SetOnPluginDisabledCallback(fn func(PluginDisabledEvent)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onPluginDisabled = fn
	rt.mu.Unlock()
}

// SetOnPluginStateChangedCallback 绑定 SetPluginEnabled 完成宿主启停与子系统同步后的状态变更回调（锁外调用，供主壳持久化偏好并刷新局部信号）。
func (rt *Runtime) SetOnPluginStateChangedCallback(fn func(pluginID string, enabled bool)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onPluginStateChanged = fn
	rt.mu.Unlock()
}

// SetOnCatalogChangedCallback 绑定目录变化完成 syncSubsystems 或宿主阶段跃迁后的通知回调（供壳层刷新命令/提及与 UI 槽位缓存）。
func (rt *Runtime) SetOnCatalogChangedCallback(fn func()) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onCatalogChanged = fn
	rt.mu.Unlock()
}

func (rt *Runtime) notifyCatalogChanged() {
	if rt == nil {
		return
	}
	rt.catalogVersion.Add(1)
	rt.mu.RLock()
	onChanged := rt.onCatalogChanged
	rt.mu.RUnlock()
	if onChanged != nil {
		onChanged()
	}
}

// CatalogSnapshot 读取宿主当前已校验的不可变插件目录快照（绝不触发磁盘扫描或拉起进程）。
func (rt *Runtime) CatalogSnapshot() []PluginEntry {
	if rt == nil || rt.host == nil {
		return nil
	}
	cat := rt.host.List()
	if len(cat.Plugins) == 0 {
		return nil
	}
	out := make([]PluginEntry, 0, len(cat.Plugins))
	var conflictsByPlugin map[string][]PluginServiceConflict
	if rt.svcReg != nil {
		if rawConflicts := rt.svcReg.Conflicts(); len(rawConflicts) > 0 {
			conflictsByPlugin = make(map[string][]PluginServiceConflict)
			for _, c := range rawConflicts {
				for _, pid := range c.Claimants {
					others := make([]string, 0, len(c.Claimants)-1)
					for _, other := range c.Claimants {
						if other != pid {
							others = append(others, other)
						}
					}
					conflictsByPlugin[pid] = append(conflictsByPlugin[pid], PluginServiceConflict{
						Service:        c.Service,
						WinnerPluginID: c.WinnerPluginID,
						IsWinner:       pid == c.WinnerPluginID,
						Others:         others,
					})
				}
			}
		}
	}
	rt.mu.RLock()
	enabledOrder := make(map[string]uint64, len(rt.enabledOrder))
	for k, v := range rt.enabledOrder {
		enabledOrder[k] = v
	}
	rt.mu.RUnlock()
	for _, p := range cat.Plugins {
		name := strings.TrimSpace(p.DisplayName)
		if name == "" {
			name = p.ID
		}
		status, reason := mapExternalStatus(p)
		caps := make([]string, 0, len(p.Capabilities))
		for _, g := range p.Capabilities {
			if s := strings.TrimSpace(string(g.Name)); s != "" {
				caps = append(caps, s)
			}
		}
		out = append(out, PluginEntry{
			ID:               p.ID,
			Name:             name,
			Description:      p.Description,
			Version:          p.Version,
			Generation:       p.Generation,
			Origin:           string(p.Origin),
			Runtime:          string(p.Runtime),
			Dir:              p.Dir,
			Shadows:          append([]string(nil), p.Shadows...),
			DesiredEnabled:   p.DesiredEnabled,
			Phase:            mapExternalPhase(p, status),
			Status:           status,
			Reason:           reason,
			ToolCount:        len(p.Tools),
			Capabilities:     caps,
			HasSettings:      p.HasSettings,
			CanDisable:       true,
			Observe:          string(p.Observe),
			Manage:           string(p.Manage),
			EnabledOrder:     enabledOrder[p.ID],
			UISlots:          append([]pluginapi.UISlotDecl(nil), p.UISlots...),
			ServiceConflicts: conflictsByPlugin[p.ID],
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mapExternalStatus(p pluginhost.PluginEntry) (status, reason string) {
	if p.UserDisabled {
		return "disabled", ""
	}
	reason = formatExternalReason(p)
	if p.Status == pluginhost.StatusEnabled {
		return "enabled", reason
	}
	if strings.TrimSpace(string(p.DisabledCode)) != "" {
		return "unavailable", reason
	}
	return "disabled", reason
}

func formatExternalReason(p pluginhost.PluginEntry) string {
	code := strings.TrimSpace(string(p.DisabledCode))
	detail := strings.TrimSpace(p.DisabledReason)
	switch {
	case code != "" && detail != "":
		if strings.HasPrefix(detail, code+":") {
			return detail
		}
		return code + ": " + detail
	case code != "":
		return code
	default:
		return detail
	}
}

func mapExternalPhase(p pluginhost.PluginEntry, status string) string {
	if phase := strings.TrimSpace(string(p.Phase)); phase != "" {
		return phase
	}
	if p.UserDisabled {
		return string(pluginhost.PhaseStopped)
	}
	if status == "unavailable" {
		if p.DisabledCode == pluginapi.CodeDependencyMissing {
			return string(pluginhost.PhaseDegraded)
		}
		return string(pluginhost.PhaseFaulted)
	}
	return string(pluginhost.PhaseStopped)
}

type lifecycleObservationPayload struct {
	SessionID string `json:"sessionId"`
	EventID   string `json:"eventId"`
	TurnID    string `json:"turnId,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
}

// PublishLifecycle 将类型化生命周期事件经校验与默认值补全后，单入口同步推送观察流并有界异步转发至宿主 Host.Emit。
// 绝不阻塞调用方且不冷启动未运行的插件；当 rt.baseCtx 为 nil 时改为同步投递至 Host.Emit。
func (rt *Runtime) PublishLifecycle(ctx context.Context, ev pluginapi.HookEvent) {
	if rt == nil || (rt.host == nil && rt.obsHub == nil) {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
		return
	}
	ev.Name = pluginapi.EventHook(strings.TrimSpace(string(ev.Name)))
	ev.SessionID = strings.TrimSpace(ev.SessionID)
	if !pluginapi.ValidEventHook(ev.Name) || ev.SessionID == "" {
		return
	}
	ev.EventID = strings.TrimSpace(ev.EventID)
	if ev.EventID == "" {
		ev.EventID = fmt.Sprintf("rt-%d", rt.hookSeq.Add(1))
	}
	ev.TurnID = strings.TrimSpace(ev.TurnID)
	ev.Outcome = pluginapi.HookOutcome(strings.TrimSpace(string(ev.Outcome)))
	if ev.Name == pluginapi.EventTurnFinished {
		if ev.TurnID == "" {
			ev.TurnID = "turn-" + ev.EventID
		}
		if ev.Outcome == "" {
			ev.Outcome = pluginapi.OutcomeCompleted
		}
	}
	if err := ev.Validate(); err != nil {
		return
	}
	if rt.obsHub != nil {
		rt.PublishObservationPayload(string(ev.Name), ev.SessionID, lifecycleObservationPayload{
			SessionID: ev.SessionID,
			EventID:   ev.EventID,
			TurnID:    ev.TurnID,
			Outcome:   string(ev.Outcome),
		})
	}
	if rt.host == nil {
		return
	}
	if rt.baseCtx == nil {
		rt.host.Emit(ev)
		return
	}
	rt.ensureHookWorker()
	select {
	case <-rt.baseCtx.Done():
		return
	case rt.hookCh <- ev:
	default:
		// 转发队列已满时按有界策略丢弃，绝不阻塞 UI 线程或事件广播者。
	}
}

func (rt *Runtime) ensureHookWorker() {
	rt.hookOnce.Do(func() {
		rt.hookCh = make(chan pluginapi.HookEvent, hookForwardQueueSize)
		go func() {
			for {
				select {
				case <-rt.baseCtx.Done():
					return
				case ev := <-rt.hookCh:
					if rt.baseCtx.Err() != nil {
						return
					}
					rt.host.Emit(ev)
				}
			}
		}()
	})
}
