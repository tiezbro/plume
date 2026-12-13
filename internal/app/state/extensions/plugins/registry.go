// registry.go 实现线程安全的内置插件注册表、生命周期激活/热启停、外部目录合并与会话事件广播。
package plugins

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const defaultDeactivateTimeout = 2 * time.Second

type pluginEntry struct {
	plugin    BuiltinPlugin
	manifest  BuiltinManifest
	priority  int
	enabled   bool
	active    bool
	lastErr   string
	toolCount int
}

// Registry 管理所有进程内原生内置插件的注册、生命周期热启停、外部目录合并与按优先级派发。
// 锁顺序约定：opMu（仅串行化内置插件 Activate/Deactivate 生命周期变更）→ mu（短持保护内存表）；
// 外部插件 externalToggle 及所有 onStateChange 回调均在释放 opMu 与 mu 后执行。
type Registry struct {
	opMu                   sync.Mutex
	mu                     sync.RWMutex
	entries                map[string]*pluginEntry
	sorted                 []*pluginEntry
	externalProvider       func() []PluginOverview
	externalEngineEnricher func(pluginID string) []PluginEngineOverview
	externalEventHook      func(ev SessionEvent)
	externalToggle         func(id string, enabled bool) error
	nextSubID              uint64
	eventSubs              []eventSubEntry
	extContribToken        uint64
	extContribs            []externalContributorEntry
	onStateChange          func(pluginID string, enabled bool)
}

type eventSubEntry struct {
	id uint64
	fn func(SessionEvent)
}

// NewRegistry 构造空的线程安全内置插件注册表。
func NewRegistry() *Registry {
	return &Registry{
		entries: make(map[string]*pluginEntry),
	}
}

// Register 注册一个内置插件；严格校验非空、plume.* 命名空间及 ID 唯一性，并按 (Priority, ID) 维护确定性顺序。
func (r *Registry) Register(p BuiltinPlugin) error {
	if r == nil || p == nil {
		return ErrNilPlugin
	}
	manifest := p.Manifest()
	if err := manifest.Validate(); err != nil {
		return err
	}
	prio := 0
	if pr, ok := p.(Prioritized); ok {
		prio = pr.Priority()
	}
	toolCount := 0
	if ac, ok := p.(AgentContributor); ok {
		toolCount = len(ac.AgentTools())
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[string]*pluginEntry)
	}
	if _, exists := r.entries[manifest.ID]; exists {
		return ErrDuplicatePlugin
	}
	entry := &pluginEntry{
		plugin:    p,
		manifest:  manifest,
		priority:  prio,
		enabled:   manifest.DefaultEnabled || !manifest.CanDisable,
		toolCount: toolCount,
	}
	r.entries[manifest.ID] = entry
	r.sorted = append(r.sorted, entry)
	slices.SortStableFunc(r.sorted, compareEntries)
	return nil
}

func compareEntries(a, b *pluginEntry) int {
	if c := cmp.Compare(a.priority, b.priority); c != 0 {
		return c
	}
	return cmp.Compare(a.manifest.ID, b.manifest.ID)
}

// SetStateChangeHook 注册插件启用态变更回调（供壳层同步 agent.Registry 等下游启停状态）。
func (r *Registry) SetStateChangeHook(fn func(pluginID string, enabled bool)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.onStateChange = fn
	r.mu.Unlock()
}

// ConfigureEnabled 在 ActivateAll 之前按持久化偏好批量预设各插件初始启停状态（不可停用插件恒为 true）。
func (r *Registry) ConfigureEnabled(resolve func(id string, defaultEnabled bool) bool) {
	if r == nil || resolve == nil {
		return
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()
	r.mu.Lock()
	for _, e := range r.sorted {
		if !e.manifest.CanDisable {
			e.enabled = true
			continue
		}
		e.enabled = resolve(e.manifest.ID, e.manifest.DefaultEnabled)
	}
	r.mu.Unlock()
}

// ActivateAll 按 (Priority, ID) 确定性顺序激活全部处于启用态且尚未激活的内置插件。
// 单个插件激活失败不会阻断其余插件，失败项标记为不可用并通过 errors.Join 汇总返回。
func (r *Registry) ActivateAll(ctxFactory func(pluginID string) HostContext) error {
	if r == nil {
		return nil
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.RLock()
	pending := make([]*pluginEntry, 0, len(r.sorted))
	for _, e := range r.sorted {
		if e.enabled && !e.active {
			pending = append(pending, e)
		}
	}
	r.mu.RUnlock()

	var errs []error
	for _, e := range pending {
		var hctx HostContext
		if ctxFactory != nil {
			hctx = ctxFactory(e.manifest.ID)
		}
		err := e.plugin.Activate(hctx)
		toolCount := -1
		if err == nil {
			if ac, ok := e.plugin.(AgentContributor); ok {
				toolCount = len(ac.AgentTools())
			}
		}
		r.mu.Lock()
		cb := r.onStateChange
		if err != nil {
			e.enabled = false
			e.active = false
			e.lastErr = err.Error()
			errs = append(errs, err)
		} else {
			e.active = true
			e.lastErr = ""
			if toolCount >= 0 {
				e.toolCount = toolCount
			}
		}
		enabledNow := e.enabled
		r.mu.Unlock()
		if cb != nil {
			cb(e.manifest.ID, enabledNow)
		}
	}
	return errors.Join(errs...)
}

// SetEnabled 在运行期热启用或热停用指定内置或外部插件。
// 非内置插件仅短持 mu 判归属后即释放全部锁再委托 externalToggle，成功时在锁外触发 onStateChange；
// 内置插件持 opMu 串行化 Activate/Deactivate 生命周期，并在释放 opMu 与 mu 后再触发 onStateChange。
func (r *Registry) SetEnabled(id string, enabled bool, ctxFactory func(pluginID string) HostContext) error {
	if r == nil || id == "" {
		return ErrPluginNotFound
	}

	// 因为外部插件启停可能触发进程/IO 回调或重入注册表，先短持 mu 判定归属，
	// 非内置条目不获取 opMu 直接在锁外委托 externalToggle。
	r.mu.RLock()
	_, isBuiltin := r.entries[id]
	var extToggle func(string, bool) error
	if !isBuiltin {
		extToggle = r.externalToggle
	}
	r.mu.RUnlock()

	if !isBuiltin {
		if extToggle == nil {
			return ErrPluginNotFound
		}
		if err := extToggle(id, enabled); err != nil {
			return err
		}
		r.mu.RLock()
		cb := r.onStateChange
		r.mu.RUnlock()
		if cb != nil {
			cb(id, enabled)
		}
		return nil
	}

	cb, cbEnabled, err := r.setBuiltinEnabled(id, enabled, ctxFactory)
	if cb != nil {
		cb(id, cbEnabled)
	}
	return err
}

func (r *Registry) setBuiltinEnabled(id string, enabled bool, ctxFactory func(pluginID string) HostContext) (func(string, bool), bool, error) {
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.RLock()
	entry, ok := r.entries[id]
	if !ok {
		r.mu.RUnlock()
		return nil, false, ErrPluginNotFound
	}
	canDisable := entry.manifest.CanDisable
	curEnabled := entry.enabled
	curActive := entry.active
	r.mu.RUnlock()

	if !enabled && !canDisable {
		return nil, false, ErrCannotDisable
	}
	if enabled && curEnabled && curActive {
		return nil, false, nil
	}
	if !enabled && !curEnabled && !curActive {
		return nil, false, nil
	}

	if enabled {
		var hctx HostContext
		if ctxFactory != nil {
			hctx = ctxFactory(id)
		}
		if err := entry.plugin.Activate(hctx); err != nil {
			r.mu.Lock()
			entry.enabled = false
			entry.active = false
			entry.lastErr = err.Error()
			cb := r.onStateChange
			r.mu.Unlock()
			return cb, false, err
		}
		toolCount := -1
		if ac, ok := entry.plugin.(AgentContributor); ok {
			toolCount = len(ac.AgentTools())
		}
		r.mu.Lock()
		entry.enabled = true
		entry.active = true
		entry.lastErr = ""
		if toolCount >= 0 {
			entry.toolCount = toolCount
		}
		cb := r.onStateChange
		r.mu.Unlock()
		return cb, true, nil
	}

	// 停用前先置 enabled=false，避免停用期间仍有新派发进入；若曾激活则在持 opMu 释放 mu 状态下有界调用 Deactivate。
	r.mu.Lock()
	entry.enabled = false
	wasActive := entry.active
	entry.active = false
	cb := r.onStateChange
	r.mu.Unlock()
	if !wasActive {
		return cb, false, nil
	}
	dctx, cancel := context.WithTimeout(context.Background(), defaultDeactivateTimeout)
	defer cancel()
	if err := entry.plugin.Deactivate(dctx); err != nil {
		r.mu.Lock()
		entry.lastErr = err.Error()
		cb = r.onStateChange
		r.mu.Unlock()
		return cb, false, err
	}
	r.mu.Lock()
	entry.lastErr = ""
	cb = r.onStateChange
	r.mu.Unlock()
	return cb, false, nil
}

// ShutdownAll 在应用退出时按注册逆序停用全部已激活的内置插件。
func (r *Registry) ShutdownAll(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), defaultDeactivateTimeout)
		defer cancel()
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()

	r.mu.Lock()
	var active []*pluginEntry
	for i := len(r.sorted) - 1; i >= 0; i-- {
		e := r.sorted[i]
		e.enabled = false
		if e.active {
			e.active = false
			active = append(active, e)
		}
	}
	r.mu.Unlock()

	var errs []error
	for _, e := range active {
		if err := e.plugin.Deactivate(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// IsEnabled 报告指定插件当前是否处于已启用状态。
func (r *Registry) IsEnabled(id string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	e, ok := r.entries[id]
	enabled := ok && e.enabled
	r.mu.RUnlock()
	return enabled
}

// Plugin 查找已注册的内置插件实例（无论当前启用与否）。
func (r *Registry) Plugin(id string) (BuiltinPlugin, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	e, ok := r.entries[id]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return e.plugin, true
}

// EnabledPlugins 按 (Priority, Manifest.ID) 确定性顺序返回全部当前已启用的内置插件快照。
func (r *Registry) EnabledPlugins() []BuiltinPlugin {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]BuiltinPlugin, 0, len(r.sorted))
	for _, e := range r.sorted {
		if e.enabled {
			out = append(out, e.plugin)
		}
	}
	return out
}
