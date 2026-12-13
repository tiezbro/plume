// event_bridge.go 桥接内置插件注册表与外部插件微内核（目录快照合并、外部只读 Hook 异步转发、启停态双向同步及主壳事件发布辅助）。
package builtin

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/icons"
)

// AttachExternalRuntime 将外部插件运行时的只读目录快照与有界异步 Hook 转发通道接入内置插件注册表。
// 当 rt 为 nil 时清空外部目录提供者与转发钩子，确保重复调用幂等。
func AttachExternalRuntime(reg *stateplugins.Registry, rt *pluginruntime.Runtime) {
	if reg == nil {
		return
	}
	if rt == nil {
		reg.SetExternalProvider(nil)
		reg.SetExternalEventHook(nil)
		reg.SetExternalToggle(nil)
		return
	}
	reg.SetExternalProvider(func() []stateplugins.PluginOverview {
		entries := rt.CatalogSnapshot()
		if len(entries) == 0 {
			return nil
		}
		out := make([]stateplugins.PluginOverview, 0, len(entries))
		for _, entry := range entries {
			out = append(out, mapExternalOverview(entry))
		}
		return out
	})
	reg.SetExternalEventHook(func(ev stateplugins.SessionEvent) {
		forwardEventToExternalRuntime(rt, ev)
	})
	reg.SetExternalToggle(func(id string, enabled bool) error {
		return rt.SetPluginEnabled(context.Background(), id, enabled)
	})
}

func mapExternalOverview(e pluginruntime.ExternalPluginEntry) stateplugins.PluginOverview {
	name := strings.TrimSpace(e.Name)
	if name == "" {
		name = e.ID
	}
	src := stateplugins.SourceExternal
	cat := stateplugins.CategoryExtension
	var icon *ui.SVG
	if e.Origin == "builtin" {
		src = stateplugins.SourceBuiltin
		switch e.ID {
		case "plume.session-status-cards":
			cat = stateplugins.CategoryAppearance
			icon = icons.Sparkles
		case "plume.usage":
			cat = stateplugins.CategoryWorkspace
			icon = icons.BarChart3
		case "plume.review":
			cat = stateplugins.CategoryWorkflow
			icon = icons.FileSearch
		case "plume.sessions":
			cat = stateplugins.CategoryCollaboration
			icon = icons.MessagesSquare
		case "plume.worktree":
			cat = stateplugins.CategoryWorkspace
			icon = icons.GitFork
		case "plume.scheduled":
			cat = stateplugins.CategoryWorkflow
			icon = icons.Clock
		case "plume.spawn-session":
			cat = stateplugins.CategoryCollaboration
			icon = icons.GitFork
		case "plume.side-chat":
			cat = stateplugins.CategoryCollaboration
			icon = icons.MessagesSquare
		case "plume.subagents":
			cat = stateplugins.CategoryCollaboration
			icon = icons.Bot
		}
	}
	return stateplugins.PluginOverview{
		ID:                e.ID,
		Name:              name,
		Desc:              e.Description,
		Version:           e.Version,
		Origin:            e.Origin,
		Runtime:           e.Runtime,
		Source:            src,
		Category:          cat,
		Icon:              icon,
		Status:            mapExternalStatus(e.Status),
		DesiredEnabled:    e.DesiredEnabled,
		Phase:             e.Phase,
		Reason:            e.Reason,
		CanDisable:        e.CanDisable,
		HasSettings:       e.HasSettings,
		LocalTrustPending: e.LocalTrustPending,
		ToolCount:         e.ToolCount,
		Capabilities:      append([]string(nil), e.Capabilities...),
	}
}

func mapExternalStatus(raw string) stateplugins.PluginStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enabled":
		return stateplugins.StatusEnabled
	case "disabled":
		return stateplugins.StatusDisabled
	default:
		return stateplugins.StatusUnavailable
	}
}

func forwardEventToExternalRuntime(rt *pluginruntime.Runtime, ev stateplugins.SessionEvent) {
	if rt == nil {
		return
	}
	switch ev.Kind {
	case stateplugins.EventSessionOpened, stateplugins.EventSessionClosed,
		stateplugins.EventSessionDeleted, stateplugins.EventSessionArchived,
		stateplugins.EventTurnFinished:
	default:
		return
	}
	sid := strings.TrimSpace(ev.SessionID)
	if sid == "" {
		return
	}
	payload := map[string]any{
		"sessionId": sid,
	}
	if ev.Kind == stateplugins.EventTurnFinished {
		if tid := strings.TrimSpace(ev.TurnID); tid != "" {
			payload["turnId"] = tid
		}
		if out := strings.TrimSpace(ev.Outcome); out != "" {
			payload["outcome"] = out
		}
	}
	if len(ev.Metadata) > 0 {
		if eid := strings.TrimSpace(ev.Metadata["eventId"]); eid != "" {
			payload["eventId"] = eid
		}
	}
	rt.EmitHook(context.Background(), string(ev.Kind), payload)
}

// attachStateSync 监听插件热启停状态变更：仅内置插件实时同步 agent.Registry（外部插件工具可用性由 pluginruntime 按真实就绪态同步），
// 信号刷新与启动完成后的偏好持久化（a.Prefs）对内置与外部插件统一生效。
// 契约：Registry.SetEnabled / SetPluginEnabled 会同步触发插件 Activate/Deactivate 改写 UI 状态，故仅限 UI 主线程调用。
func attachStateSync(a *state.App, reg *stateplugins.Registry, persistReady *atomic.Bool) {
	if reg == nil {
		return
	}
	reg.SetStateChangeHook(func(pluginID string, enabled bool) {
		if a == nil {
			return
		}
		// 因为外部插件工具可用性唯一由 pluginruntime 按真实就绪态同步，这里仅同步内置插件启用态。
		if _, isBuiltin := reg.Plugin(pluginID); isBuiltin && a.RT != nil && a.RT.Agent != nil && a.RT.Agent.Registry() != nil {
			a.RT.Agent.Registry().SetPluginEnabled(pluginID, enabled)
		}
		a.Signals.Notify(kit.DomainPlugins, kit.DomainSidebar)
		if persistReady == nil || !persistReady.Load() {
			return
		}
		a.Prefs.SetPluginEnabled(pluginID, enabled)
		a.SavePreferences()
	})
}

// PublishEvent 在插件注册表已就绪时安全广播只读会话生命周期事件（a 或 Plugins 为 nil 时为空操作）。
func PublishEvent(a *state.App, ev stateplugins.SessionEvent) {
	if a == nil || a.RT.Ext.Plugins == nil {
		return
	}
	a.RT.Ext.Plugins.PublishEvent(ev)
}

func buildSessionMetaEvent(a *state.App, kind stateplugins.SessionEventKind, sessionID string) stateplugins.SessionEvent {
	ev := stateplugins.SessionEvent{
		Kind:      kind,
		SessionID: sessionID,
	}
	if a == nil || sessionID == "" {
		return ev
	}
	ev.CWD = a.SessionCWD(sessionID)
	if s, ok := a.FindSession(sessionID); ok {
		ev.ParentID = s.ParentID()
		ev.ProjectID = s.ProjectID
	}
	return ev
}

// PublishSessionSwitch 在主窗切换当前会话时依次发出旧会话关闭与新会话打开事件。
func PublishSessionSwitch(a *state.App, prevID, nextID string) {
	if a == nil || a.RT.Ext.Plugins == nil || prevID == nextID {
		return
	}
	if prevID != "" {
		PublishSessionClosed(a, prevID)
	}
	if nextID != "" {
		PublishSessionOpened(a, nextID)
	}
}

// PublishSessionOpened 广播指定非空会话已被打开或创建的事件。
func PublishSessionOpened(a *state.App, sessionID string) {
	if a == nil || a.RT.Ext.Plugins == nil || sessionID == "" {
		return
	}
	a.RT.Ext.Plugins.PublishEvent(buildSessionMetaEvent(a, stateplugins.EventSessionOpened, sessionID))
}

// PublishSessionClosed 广播指定非空会话已关闭或视图被释放的事件。
func PublishSessionClosed(a *state.App, sessionID string) {
	if a == nil || a.RT.Ext.Plugins == nil || sessionID == "" {
		return
	}
	a.RT.Ext.Plugins.PublishEvent(buildSessionMetaEvent(a, stateplugins.EventSessionClosed, sessionID))
}

// PublishSessionArchiveOrDelete 广播会话删除或归档事件。
func PublishSessionArchiveOrDelete(a *state.App, sessionID string, deleted, wasArchived bool) {
	if a == nil || a.RT.Ext.Plugins == nil || sessionID == "" {
		return
	}
	if deleted {
		ev := buildSessionMetaEvent(a, stateplugins.EventSessionDeleted, sessionID)
		ev.Deleted = true
		a.RT.Ext.Plugins.PublishEvent(ev)
		a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
		return
	}
	if !wasArchived {
		ev := buildSessionMetaEvent(a, stateplugins.EventSessionArchived, sessionID)
		ev.Archived = true
		a.RT.Ext.Plugins.PublishEvent(ev)
		a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
	}
}

// PublishSessionUnarchived 广播已归档会话被恢复的事件。
func PublishSessionUnarchived(a *state.App, sessionID string) {
	if a == nil || a.RT.Ext.Plugins == nil || sessionID == "" {
		return
	}
	ev := buildSessionMetaEvent(a, stateplugins.EventSessionArchived, sessionID)
	ev.Archived = false
	a.RT.Ext.Plugins.PublishEvent(ev)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}

// PublishTurnStarted 在后台安全广播会话新一轮推理开始事件（仅依赖并发安全的 *state.Runtime）。
func PublishTurnStarted(rt *state.Runtime, sessionID, parentID, cwd string) {
	if rt == nil || rt.Ext == nil || rt.Ext.Plugins == nil || sessionID == "" {
		return
	}
	ev := stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnStarted,
		SessionID: sessionID,
		ParentID:  parentID,
		CWD:       cwd,
	}
	rt.Ext.Plugins.PublishEvent(ev)
}

// PublishTurnFinished 广播会话单轮推理收尾的事件，并同步刷新插件、浮层与侧边栏行视觉态。
func PublishTurnFinished(a *state.App, sessionID, outcome string) {
	if a == nil || a.RT.Ext.Plugins == nil || sessionID == "" {
		return
	}
	ev := buildSessionMetaEvent(a, stateplugins.EventTurnFinished, sessionID)
	ev.Outcome = outcome
	a.RT.Ext.Plugins.PublishEvent(ev)
	a.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays, kit.DomainSidebar)
}
