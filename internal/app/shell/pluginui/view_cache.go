// view_cache.go 为内置原生插件视图提供按 (PluginID, Generation, WindowID) 隔离的宿主托管快照缓存，
// 在切页卸载视图子树时保留轻量只读数据（SWR），并在插件停用、清理或宿主关闭时随 Manager 统一清空。
package pluginui

import (
	"strings"

	"plume/internal/ui/engines/pluginsurface"
)

type viewCacheKey struct {
	pluginID   string
	generation string
	windowID   string
	slotKey    string
}

func (m *Manager) bindViewCache(pluginID, generation, windowID string) *pluginsurface.ViewCache {
	pid := strings.TrimSpace(pluginID)
	if m == nil || m.st == nil || pid == "" {
		return nil
	}
	gen := firstNonEmptyStr(generation, "gen0")
	win := firstNonEmptyStr(windowID, "main")
	return &pluginsurface.ViewCache{
		Load: func(slotKey string) (any, bool) {
			sk := strings.TrimSpace(slotKey)
			if sk == "" {
				return nil, false
			}
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.st == nil || m.st.closed || m.st.viewCache == nil {
				return nil, false
			}
			v, ok := m.st.viewCache[viewCacheKey{
				pluginID:   pid,
				generation: gen,
				windowID:   win,
				slotKey:    sk,
			}]
			return v, ok
		},
		Save: func(slotKey string, value any) {
			sk := strings.TrimSpace(slotKey)
			if sk == "" {
				return
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.st == nil || m.st.closed {
				return
			}
			ck := viewCacheKey{
				pluginID:   pid,
				generation: gen,
				windowID:   win,
				slotKey:    sk,
			}
			if value == nil {
				delete(m.st.viewCache, ck)
				return
			}
			if m.st.viewCache == nil {
				m.st.viewCache = map[viewCacheKey]any{}
			}
			m.st.viewCache[ck] = value
		},
	}
}

func clearPluginViewCacheLocked(st *managerState, pluginID string) {
	if st == nil || len(st.viewCache) == 0 {
		return
	}
	for k := range st.viewCache {
		if k.pluginID == pluginID {
			delete(st.viewCache, k)
		}
	}
}
