// catalog.go 向应用壳层暴露不泄漏 internal/plugin/host 类型的外部插件 v2 目录快照与有界异步事件转发入口。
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

// ExternalPluginEntry 是面向应用壳层与设置页暴露的外部插件目录摘要，仅包含基础类型与公开契约类型。
type ExternalPluginEntry struct {
	ID                string
	Name              string
	Description       string
	Version           string
	Generation        string
	Origin            string
	Runtime           string
	Dir               string
	Shadows           []string
	DesiredEnabled    bool
	Phase             string // "stopped" | "starting" | "ready" | "degraded" | "faulted"
	Status            string // "enabled" | "disabled" | "unavailable"
	Reason            string
	ToolCount         int
	Capabilities      []string
	HasSettings       bool
	CanDisable        bool
	LocalTrustPending bool
	Observe           string
	Manage            string
	EnabledOrder      uint64
	UISlots           []pluginapi.UISlotDecl
	ServiceConflicts  []PluginServiceConflict
}

// CatalogVersion 返回外部插件目录与子系统同步完成后的原子单调递增版本号。
func (rt *Runtime) CatalogVersion() uint64 {
	if rt == nil {
		return 0
	}
	return rt.catalogVersion.Load()
}

// SetOnPluginDisabledCallback 绑定外部插件停用、撤销信任、热重载消失或卸载时的清理回调（供壳层立即 UnmountPlugin）。
func (rt *Runtime) SetOnPluginDisabledCallback(fn func(pluginID string)) {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.onPluginDisabled = fn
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

// CatalogSnapshot 读取宿主当前已校验的不可变外部插件目录快照（绝不触发磁盘扫描或拉起进程）。
func (rt *Runtime) CatalogSnapshot() []ExternalPluginEntry {
	if rt == nil || rt.host == nil {
		return nil
	}
	cat := rt.host.List()
	if len(cat.Plugins) == 0 {
		return nil
	}
	out := make([]ExternalPluginEntry, 0, len(cat.Plugins))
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
		out = append(out, ExternalPluginEntry{
			ID:                p.ID,
			Name:              name,
			Description:       p.Description,
			Version:           p.Version,
			Generation:        p.Generation,
			Origin:            string(p.Origin),
			Runtime:           string(p.Runtime),
			Dir:               p.Dir,
			Shadows:           append([]string(nil), p.Shadows...),
			DesiredEnabled:    p.DesiredEnabled,
			Phase:             mapExternalPhase(p, status),
			Status:            status,
			Reason:            reason,
			ToolCount:         len(p.Tools),
			Capabilities:      caps,
			HasSettings:       p.HasSettings,
			CanDisable:        true,
			LocalTrustPending: p.LocalTrustPending,
			Observe:           string(p.Observe),
			Manage:            string(p.Manage),
			EnabledOrder:      enabledOrder[p.ID],
			UISlots:           append([]pluginapi.UISlotDecl(nil), p.UISlots...),
			ServiceConflicts:  conflictsByPlugin[p.ID],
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
	if strings.TrimSpace(string(p.DisabledCode)) != "" || p.LocalTrustPending {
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
		if p.LocalTrustPending || p.DisabledCode == pluginapi.CodeDependencyMissing {
			return string(pluginhost.PhaseDegraded)
		}
		return string(pluginhost.PhaseFaulted)
	}
	return string(pluginhost.PhaseStopped)
}

// EmitHook 将应用壳层事件异步、有界地转发至宿主 Host.Emit，绝不阻塞调用方且不冷启动未运行的外部插件。
func (rt *Runtime) EmitHook(ctx context.Context, eventName string, payload map[string]any) {
	if rt == nil || rt.host == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	if rt.baseCtx != nil && rt.baseCtx.Err() != nil {
		return
	}
	ev, ok := rt.buildHookEvent(eventName, payload)
	if !ok {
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

func (rt *Runtime) buildHookEvent(eventName string, payload map[string]any) (pluginapi.HookEvent, bool) {
	hook := pluginapi.EventHook(strings.TrimSpace(eventName))
	if !pluginapi.ValidEventHook(hook) {
		return pluginapi.HookEvent{}, false
	}
	sessionID := firstPayloadString(payload, "sessionId", "sessionID", "sessionRef")
	if sessionID == "" {
		return pluginapi.HookEvent{}, false
	}
	eventID := firstPayloadString(payload, "eventId", "eventID")
	if eventID == "" {
		eventID = fmt.Sprintf("rt-%d", rt.hookSeq.Add(1))
	}
	ev := pluginapi.HookEvent{
		Name:      hook,
		EventID:   eventID,
		SessionID: sessionID,
	}
	if hook == pluginapi.EventTurnFinished {
		turnID := firstPayloadString(payload, "turnId", "turnID", "turnRef")
		if turnID == "" {
			turnID = "turn-" + eventID
		}
		ev.TurnID = turnID
		ev.Outcome = normalizeHookOutcome(firstPayloadString(payload, "outcome"))
	}
	if err := ev.Validate(); err != nil {
		return pluginapi.HookEvent{}, false
	}
	return ev, true
}

func firstPayloadString(payload map[string]any, keys ...string) string {
	if len(payload) == 0 {
		return ""
	}
	for _, k := range keys {
		if raw, ok := payload[k]; ok {
			if s, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func normalizeHookOutcome(raw string) pluginapi.HookOutcome {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cancelled", "canceled", "aborted":
		return pluginapi.OutcomeCancelled
	case "failed", "error":
		return pluginapi.OutcomeFailed
	default:
		return pluginapi.OutcomeCompleted
	}
}
