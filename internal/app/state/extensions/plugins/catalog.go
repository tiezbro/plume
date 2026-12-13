// catalog.go 实现内置与外部插件目录合并快照与会话生命周期事件广播。
package plugins

import (
	"cmp"
	"slices"
	"time"

	"plume/internal/infra/locales"
)

// SetExternalProvider 绑定外部沙箱插件目录快照提供者（通常由 shell 桥接 plugin/runtime.CatalogSnapshot）。
func (r *Registry) SetExternalProvider(fn func() []PluginOverview) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.externalProvider = fn
	r.mu.Unlock()
}

// SetExternalEngineEnricher 绑定外部智能体引擎探测摘要与强刷回调注入器（由 shell 桥接 AgentRegistry）。
func (r *Registry) SetExternalEngineEnricher(fn func(pluginID string) []PluginEngineOverview) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.externalEngineEnricher = fn
	r.mu.Unlock()
}

// SetExternalEventHook 绑定面向外部插件微内核的单槽只读事件转发回调，重复调用以最新回调覆盖。
func (r *Registry) SetExternalEventHook(fn func(ev SessionEvent)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.externalEventHook = fn
	r.mu.Unlock()
}

// SetExternalToggle 绑定外部插件热启停委托回调（通常由 shell 桥接外部运行时），重复调用以最新回调覆盖。
func (r *Registry) SetExternalToggle(fn func(id string, enabled bool) error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.externalToggle = fn
	r.mu.Unlock()
}

// Subscribe 注册通用会话事件监听器并返回幂等退订函数；回调一律在释放内部锁后执行。
func (r *Registry) Subscribe(fn func(SessionEvent)) func() {
	if r == nil || fn == nil {
		return func() {}
	}
	r.mu.Lock()
	r.nextSubID++
	id := r.nextSubID
	r.eventSubs = append(r.eventSubs, eventSubEntry{id: id, fn: fn})
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		for i, sub := range r.eventSubs {
			if sub.id == id {
				r.eventSubs = append(r.eventSubs[:i], r.eventSubs[i+1:]...)
				break
			}
		}
		r.mu.Unlock()
	}
}

// Catalog 返回合并后的只读插件总览目录：内置插件按 (Priority, ID) 排列在前，外部插件按 ID 升序追加在后。
func (r *Registry) Catalog(m locales.Messages) []PluginOverview {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]PluginOverview, 0, len(r.sorted))
	seen := make(map[string]struct{}, len(r.sorted))
	for _, e := range r.sorted {
		status := StatusDisabled
		phase := "stopped"
		if e.enabled {
			status = StatusEnabled
			phase = "ready"
		} else if e.lastErr != "" {
			status = StatusUnavailable
			phase = "faulted"
		}
		_, hasSettings := e.plugin.(SettingsContributor)
		cat := e.manifest.Category
		if cat == "" {
			cat = CategoryExtension
		}
		out = append(out, PluginOverview{
			ID:             e.manifest.ID,
			Name:           e.manifest.DisplayName(m),
			Desc:           e.manifest.Description(m),
			Version:        e.manifest.Version,
			Source:         SourceBuiltin,
			Category:       cat,
			Icon:           e.manifest.Icon,
			Status:         status,
			DesiredEnabled: e.enabled,
			Phase:          phase,
			Reason:         e.lastErr,
			CanDisable:     e.manifest.CanDisable,
			HasSettings:    hasSettings,
			ToolCount:      e.toolCount,
			SoftDeps:       slices.Clone(e.manifest.SoftDeps),
			Capabilities:   slices.Clone(e.manifest.Capabilities),
		})
		seen[e.manifest.ID] = struct{}{}
	}
	extFn := r.externalProvider
	enrichFn := r.externalEngineEnricher
	r.mu.RUnlock()

	if extFn == nil {
		return out
	}
	ext := extFn()
	if len(ext) == 0 {
		return out
	}
	filtered := make([]PluginOverview, 0, len(ext))
	for _, item := range ext {
		if item.ID == "" {
			continue
		}
		if _, dup := seen[item.ID]; dup {
			continue
		}
		if item.Origin == "builtin" {
			item.Source = SourceBuiltin
		} else {
			item.Source = SourceExternal
		}
		if item.Category == "" {
			item.Category = CategoryExtension
		}
		if item.Name == "" {
			item.Name = item.ID
		}
		if item.Status == "" {
			item.Status = StatusUnavailable
		}
		if enrichFn != nil {
			if engines := enrichFn(item.ID); len(engines) > 0 {
				item.Engines = engines
			}
		}
		filtered = append(filtered, item)
	}
	slices.SortStableFunc(filtered, func(a, b PluginOverview) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return append(out, filtered...)
}

// PublishEvent 按 (Priority, ID) 确定性顺序向所有已启用 SessionEventSubscriber、通用订阅者与外部转发钩子广播只读事件。
func (r *Registry) PublishEvent(ev SessionEvent) {
	if r == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	subs := collectContributors[SessionEventSubscriber](r)
	r.mu.RLock()
	var listeners []func(SessionEvent)
	if len(r.eventSubs) > 0 {
		listeners = make([]func(SessionEvent), len(r.eventSubs))
		for i, s := range r.eventSubs {
			listeners[i] = s.fn
		}
	}
	extHook := r.externalEventHook
	r.mu.RUnlock()
	for _, sub := range subs {
		sub.OnSessionEvent(ev)
	}
	for _, fn := range listeners {
		fn(ev)
	}
	if extHook != nil {
		extHook(ev)
	}
}
