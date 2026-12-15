// manager_migrate.go 实现欢迎页草稿会话（"" / "_default"）转正为新正式会话时的标签池原子过继，
// 零销毁已加载的原生 PageHandle，并同步迁移审批白名单、活跃租约归属与底层句柄 sessionID。
package browser

import "strings"

type sessionIDSetter interface {
	SetSessionID(sessionID string)
}

func mergeStringSetMap(store map[string]map[string]struct{}, fromSID, toSID string) bool {
	src := store[fromSID]
	if len(src) == 0 {
		delete(store, fromSID)
		return false
	}
	dst := store[toSID]
	if dst == nil {
		store[toSID] = src
	} else {
		for k := range src {
			dst[k] = struct{}{}
		}
	}
	delete(store, fromSID)
	return true
}

// MigrateSession 将 fromSID（通常为空串草稿池 "_default"）中的全部网页标签、已加载句柄与会话级白名单
// 原子过继给新创建的正式会话 toSID，不销毁或重建任何 WebView 句柄；仅用于草稿转正，不用于切换历史会话。
func (m *Manager) MigrateSession(fromSID, toSID string) bool {
	fromID := normalizeSessionID(fromSID)
	toID := normalizeSessionID(toSID)
	if fromID == toID || strings.TrimSpace(toSID) == "" {
		return false
	}

	m.mu.Lock()
	changed := false
	var handles []PageHandle

	if fromPool := m.sessions[fromID]; fromPool != nil {
		if len(fromPool.tabs) > 0 {
			changed = true
		}
		if toPool := m.sessions[toID]; toPool == nil {
			fromPool.sessionID = toID
			fromPool.lastTouched = m.touchSeq.Add(1)
			for _, t := range fromPool.tabs {
				t.sessionID = toID
				if t.handle != nil {
					handles = append(handles, t.handle)
				}
			}
			m.sessions[toID] = fromPool
		} else {
			toPool.lastTouched = m.touchSeq.Add(1)
			existingIDs := make(map[string]struct{}, len(toPool.tabs))
			for _, t := range toPool.tabs {
				existingIDs[t.id] = struct{}{}
			}
			for _, t := range fromPool.tabs {
				if _, dup := existingIDs[t.id]; dup || len(toPool.tabs) >= MaxTabsPerSession {
					continue
				}
				t.sessionID = toID
				toPool.tabs = append(toPool.tabs, t)
				existingIDs[t.id] = struct{}{}
				if t.handle != nil {
					handles = append(handles, t.handle)
				}
			}
			if toPool.userActiveID == "" {
				toPool.userActiveID = fromPool.userActiveID
			}
			if toPool.agentActiveID == "" {
				toPool.agentActiveID = fromPool.agentActiveID
			}
			for agID, tid := range fromPool.agentTabs {
				if _, exists := toPool.agentTabs[agID]; !exists {
					toPool.agentTabs[agID] = tid
				}
			}
		}
		delete(m.sessions, fromID)
	}

	if mergeStringSetMap(m.approvedOrigins, fromID, toID) {
		changed = true
	}
	if mergeStringSetMap(m.approvedFiles, fromID, toID) {
		changed = true
	}
	if mergeStringSetMap(m.approvedEvalOrigins, fromID, toID) {
		changed = true
	}
	if m.turnActive[fromID] {
		m.turnActive[toID] = true
		delete(m.turnActive, fromID)
		changed = true
	}
	if lk, ok := m.agentLocks[fromID]; ok {
		if _, exists := m.agentLocks[toID]; !exists {
			m.agentLocks[toID] = lk
		}
		delete(m.agentLocks, fromID)
		changed = true
	}
	if changed {
		m.epoch++
	}
	onChange := m.onChange
	m.mu.Unlock()

	// 因为严禁在持有 m.mu 期间调用任何句柄方法，所以解锁后再同步底层句柄 sessionID 与 UI 通知。
	for _, h := range handles {
		if setter, ok := h.(sessionIDSetter); ok {
			setter.SetSessionID(toID)
		}
	}
	if changed && onChange != nil {
		onChange()
	}
	return changed
}
