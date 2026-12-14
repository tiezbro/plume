// browser_lifecycle.go 实现 BrowserManager 的生命周期回收、移窗 MountSeq 失效、租约隔离撤销、
// 会话级审批白名单、Agent 独占锁态、登录弹窗回写记录与内部池状态纯辅助函数。
package web

import (
	"slices"
	"strings"
	"time"

	"plume/internal/core/workspace"
)

// UnloadSessionHandles 关闭并卸载指定会话的全部已加载标签页句柄（移窗或工厂切换时调用）。
func (m *BrowserManager) UnloadSessionHandles(sessionID string) int {
	sid := normalizeSessionID(sessionID)
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		pool := next.sessions[sid]
		if pool == nil {
			return false
		}
		for _, t := range pool.tabs {
			t.gen++
			if t.handle != nil {
				toClose = append(toClose, t.handle)
				t.handle = nil
				t.loaded = false
			}
		}
		return true
	})
	closeBrowserHandles(toClose)
	if len(toClose) > 0 {
		m.notifyChange()
	}
	return len(toClose)
}

func (m *BrowserManager) invalidateSurfaceMountSeq(lease Lease, surfaceID string, newSeq uint64) {
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		changed := false
		for _, pool := range next.sessions {
			for _, t := range pool.tabs {
				if t.lease == lease && t.surfaceID == surfaceID && t.mountSeq < newSeq {
					t.gen++
					t.mountSeq = newSeq
					if t.handle != nil {
						toClose = append(toClose, t.handle)
						t.handle = nil
						t.loaded = false
					}
					changed = true
				}
			}
		}
		return changed
	})
	closeBrowserHandles(toClose)
	if len(toClose) > 0 {
		m.notifyChange()
	}
}

func (m *BrowserManager) revokeLease(lease Lease) {
	var toClose []BrowserPageHandle
	var unlocked []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		unlocked = unlocked[:0]
		changed := false
		for sid, pool := range next.sessions {
			kept := pool.tabs[:0]
			removedAny := false
			for _, t := range pool.tabs {
				if t.lease == lease {
					removedAny = true
					t.gen++
					if t.handle != nil {
						toClose = append(toClose, t.handle)
						t.handle = nil
						t.loaded = false
					}
					continue
				}
				kept = append(kept, t)
			}
			if !removedAny {
				continue
			}
			changed = true
			pool.tabs = kept
			if findTab(pool, pool.userActiveID) == nil {
				pool.userActiveID = fallbackTabID(pool.tabs, 0)
			}
			if findTab(pool, pool.agentActiveID) == nil {
				pool.agentActiveID = fallbackTabID(pool.tabs, 0)
			}
			if len(pool.tabs) == 0 {
				if ok, hs := clearLockInState(next, sid); ok {
					unlocked = append(unlocked, hs...)
				}
				delete(next.sessions, sid)
			}
		}
		return changed
	})
	if len(unlocked) > 0 {
		syncLockToHandles(unlocked, AgentLockState{Locked: false, Reason: "lease_revoked"})
	}
	closeBrowserHandles(toClose)
	if len(toClose) > 0 || len(unlocked) > 0 {
		m.notifyChange()
	}
}

func (m *BrowserManager) matchesTabOwnership(sessionID, tabID string, lease Lease) bool {
	sid := normalizeSessionID(sessionID)
	t := findTab(m.loadState().sessions[sid], tabID)
	return t != nil && t.lease.Valid() && t.lease == lease
}

// MarkTurnUsingBrowser 标记指定会话在当前轮次中正在使用浏览器，确保不被 LRU 卸载。
func (m *BrowserManager) MarkTurnUsingBrowser(sessionID string) {
	sid := normalizeSessionID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		next.turnActive[sid] = true
		if pool := next.sessions[sid]; pool != nil {
			pool.lastTouched = m.touchSeq.Add(1)
		}
		return true
	})
}

// OnTurnFinished 在轮次结束后解除该会话的轮次保活、释放操作锁定并执行一次 LRU 检查。
func (m *BrowserManager) OnTurnFinished(sessionID string) {
	sid := normalizeSessionID(sessionID)
	var (
		wasLocked     bool
		unlockHandles []BrowserPageHandle
		toClose       []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		delete(next.turnActive, sid)
		wasLocked, unlockHandles = clearLockInState(next, sid)
		toClose = evictExcessSessions(next)
		return true
	})
	if wasLocked {
		syncLockToHandles(unlockHandles, AgentLockState{Locked: false, Reason: "turn_finished"})
	}
	closeBrowserHandles(toClose)
	if len(toClose) > 0 || wasLocked {
		m.notifyChange()
	}
}

// OnSessionDeleted 在会话删除时关闭并清理该会话的全部标签页、锁态与审批集合。
func (m *BrowserManager) OnSessionDeleted(sessionID string) {
	sid := normalizeSessionID(sessionID)
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		delete(next.turnActive, sid)
		delete(next.agentLocks, sid)
		delete(next.approvedOrigins, sid)
		delete(next.approvedFiles, sid)
		delete(next.approvedEvalOrigins, sid)
		pool := next.sessions[sid]
		delete(next.sessions, sid)
		if pool != nil {
			for _, t := range pool.tabs {
				t.gen++
				if t.handle != nil {
					toClose = append(toClose, t.handle)
				}
			}
		}
		return true
	})
	if m.svc != nil {
		m.svc.RevokeLocalHTMLBySession(sid)
	}
	if ptr := m.onSessionRevoke.Load(); ptr != nil && *ptr != nil {
		(*ptr)(sid)
	}
	closeBrowserHandles(toClose)
	m.notifyChange()
}

// CloseAll 关闭全部会话的 WebView 句柄并清空状态。
func (m *BrowserManager) CloseAll() {
	var toClose []BrowserPageHandle
	m.mutate(func(next *browserManagerState) bool {
		toClose = toClose[:0]
		next.epoch++
		for _, pool := range next.sessions {
			for _, t := range pool.tabs {
				t.gen++
				if t.handle != nil {
					toClose = append(toClose, t.handle)
				}
			}
		}
		next.sessions = map[string]*sessionPool{}
		next.turnActive = map[string]bool{}
		next.agentLocks = map[string]AgentLockState{}
		next.approvedOrigins = map[string]map[string]struct{}{}
		next.approvedFiles = map[string]map[string]struct{}{}
		next.approvedEvalOrigins = map[string]map[string]struct{}{}
		return true
	})
	if m.svc != nil {
		m.svc.RevokeAllLocalHTML()
	}
	if ptr := m.onAllRevoke.Load(); ptr != nil && *ptr != nil {
		(*ptr)()
	}
	closeBrowserHandles(toClose)
}

// ApproveOrigin 将已审批的 http/https 站点 origin 记入指定会话的白名单。
func (m *BrowserManager) ApproveOrigin(sessionID, rawURL string) {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return
	}
	sid := normalizeSessionID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedOrigins[sid] == nil {
			next.approvedOrigins[sid] = map[string]struct{}{}
		}
		next.approvedOrigins[sid][origin] = struct{}{}
		return true
	})
}

// IsOriginApproved 判断给定 URL 或 origin 是否位于指定会话的已获批站点集合（兼容规范镜像站）。
func (m *BrowserManager) IsOriginApproved(sessionID, rawURL string) bool {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return false
	}
	set := m.loadState().approvedOrigins[normalizeSessionID(sessionID)]
	if _, allowed := set[origin]; allowed {
		return true
	}
	for approved := range set {
		if isCanonicalMirrorOrigin(approved, origin) {
			return true
		}
	}
	return false
}

// ApproveFile 将已审批的本地单 .html 规范路径记入指定会话白名单。
func (m *BrowserManager) ApproveFile(sessionID, localPath string) {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return
	}
	sid := normalizeSessionID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedFiles[sid] == nil {
			next.approvedFiles[sid] = map[string]struct{}{}
		}
		next.approvedFiles[sid][canon] = struct{}{}
		return true
	})
}

// IsFileApproved 判断本地文件路径是否已位于指定会话获批集合中。
func (m *BrowserManager) IsFileApproved(sessionID, localPath string) bool {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return false
	}
	_, ok := m.loadState().approvedFiles[normalizeSessionID(sessionID)][canon]
	return ok
}

// ApproveEvalOrigin 记录指定会话内已获批执行 eval 的站点标识。
func (m *BrowserManager) ApproveEvalOrigin(sessionID, siteLabel string) {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return
	}
	sid := normalizeSessionID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedEvalOrigins[sid] == nil {
			next.approvedEvalOrigins[sid] = map[string]struct{}{}
		}
		next.approvedEvalOrigins[sid][key] = struct{}{}
		return true
	})
}

// IsEvalApproved 判断指定会话是否已授予目标站点会话级脚本执行授权。
func (m *BrowserManager) IsEvalApproved(sessionID, siteLabel string) bool {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return false
	}
	set := m.loadState().approvedEvalOrigins[normalizeSessionID(sessionID)]
	if _, ok := set[key]; ok {
		return true
	}
	if _, _, _, isHTTP := NormalizeOrigin(key); isHTTP {
		for approved := range set {
			if isCanonicalMirrorOrigin(approved, key) {
				return true
			}
		}
	}
	return false
}

// CheckPageApproved 统一复核当前页面是否处于会话获批集合并返回规范页面标识。
func (m *BrowserManager) CheckPageApproved(sessionID, curURL, infoLocalPath string) (string, bool) {
	trimmed := strings.TrimSpace(curURL)
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin, m.IsOriginApproved(sessionID, origin)
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		if extracted, ok := extractFileURLPath(trimmed); ok {
			canon := workspace.CanonicalizePath(extracted)
			return canon, canon != "" && m.IsFileApproved(sessionID, canon)
		}
		return trimmed, false
	}
	if strings.TrimSpace(infoLocalPath) != "" && (trimmed == "" || strings.HasPrefix(lower, LocalScheme+"://")) {
		canon := workspace.CanonicalizePath(infoLocalPath)
		return canon, canon != "" && m.IsFileApproved(sessionID, canon)
	}
	return trimmed, false
}

// WarmSessionIDs 返回当前至少有 1 个已加载 WebView 的会话 ID 列表。
func (m *BrowserManager) WarmSessionIDs() []string {
	var ids []string
	for sid, pool := range m.loadState().sessions {
		for _, t := range pool.tabs {
			if t.loaded && t.handle != nil {
				ids = append(ids, sid)
				break
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// IsTurnActive 返回指定会话当前是否处于 Agent 轮次保活状态。
func (m *BrowserManager) IsTurnActive(sessionID string) bool {
	return m.loadState().turnActive[normalizeSessionID(sessionID)]
}

// AgentLock 返回指定会话当前的 Agent 独占操作锁定状态快照。
func (m *BrowserManager) AgentLock(sessionID string) AgentLockState {
	return m.loadState().agentLocks[normalizeSessionID(sessionID)]
}

// SetAgentLock 开启或刷新指定会话的 Agent 独占操作锁，并异步推送至页面句柄。
func (m *BrowserManager) SetAgentLock(sessionID, tabID, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	sid := normalizeSessionID(sessionID)
	var (
		nextLock AgentLockState
		handles  []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		prev := next.agentLocks[sid]
		resolvedTab := strings.TrimSpace(tabID)
		if resolvedTab == "" {
			if pool := next.sessions[sid]; pool != nil {
				resolvedTab = firstNonEmptyString(pool.agentActiveID, prev.TabID)
			} else {
				resolvedTab = prev.TabID
			}
		}
		nextLock = AgentLockState{
			Locked: true, Phase: LockPhaseActing, TabID: resolvedTab,
			ActionLabel: strings.TrimSpace(actionLabel), StepIndex: stepIndex, StepTotal: stepTotal,
			UpdatedAt: time.Now(),
		}
		next.agentLocks[sid] = nextLock
		next.turnActive[sid] = true
		handles = loadedHandlesInState(next, sid)
		return true
	})
	syncLockToHandles(handles, nextLock)
	m.notifyChange()
	return nextLock
}

// SetAgentThinking 将已锁定的浏览器会话柔切为思考等待态。
func (m *BrowserManager) SetAgentThinking(sessionID, tabID string) AgentLockState {
	sid := normalizeSessionID(sessionID)
	var (
		nextLock AgentLockState
		handles  []BrowserPageHandle
		updated  bool
	)
	m.mutate(func(next *browserManagerState) bool {
		updated = false
		cur, ok := next.agentLocks[sid]
		if !ok || !cur.Locked {
			return false
		}
		resolvedTab := strings.TrimSpace(tabID)
		if resolvedTab == "" {
			resolvedTab = cur.TabID
		}
		nextLock = AgentLockState{Locked: true, Phase: LockPhaseThinking, TabID: resolvedTab, UpdatedAt: time.Now()}
		next.agentLocks[sid] = nextLock
		handles = loadedHandlesInState(next, sid)
		updated = true
		return true
	})
	if !updated {
		return AgentLockState{}
	}
	syncLockToHandles(handles, nextLock)
	m.notifyChange()
	return nextLock
}

// ReleaseAgentLock 幂等解除指定会话的 Agent 独占操作锁。
func (m *BrowserManager) ReleaseAgentLock(sessionID, reason string) bool {
	sid := normalizeSessionID(sessionID)
	var (
		wasLocked bool
		handles   []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		wasLocked, handles = clearLockInState(next, sid)
		return wasLocked
	})
	if !wasLocked {
		return false
	}
	syncLockToHandles(handles, AgentLockState{Locked: false, Reason: strings.TrimSpace(reason), UpdatedAt: time.Now()})
	m.notifyChange()
	return true
}

// RecordPopupLoginResult 记录登录弹窗关闭后的回写结果并同步来源页元数据。
func (m *BrowserManager) RecordPopupLoginResult(sessionID, tabID string, res PopupLoginResult) {
	sid := normalizeSessionID(sessionID)
	changed := false
	m.mutate(func(next *browserManagerState) bool {
		changed = false
		t := findTab(next.sessions[sid], tabID)
		if t == nil {
			return false
		}
		cp := res
		t.lastPopupLogin = &cp
		if u := strings.TrimSpace(res.OpenerURL); u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
			t.url = u
		}
		if title := strings.TrimSpace(res.OpenerTitle); title != "" {
			t.title = title
		}
		changed = true
		return true
	})
	if changed {
		m.notifyChange()
	}
}

// LastPopupLoginResult 返回指定标签页最近一次登录弹窗回写结果快照。
func (m *BrowserManager) LastPopupLoginResult(sessionID, tabID string) (PopupLoginResult, bool) {
	t := findTab(m.loadState().sessions[normalizeSessionID(sessionID)], tabID)
	if t == nil || t.lastPopupLogin == nil {
		return PopupLoginResult{}, false
	}
	return *t.lastPopupLogin, true
}

// ClearPopupLoginResult 清除指定标签页已消费或因新导航失效的登录弹窗回写快照。
func (m *BrowserManager) ClearPopupLoginResult(sessionID, tabID string) {
	sid := normalizeSessionID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		t := findTab(next.sessions[sid], tabID)
		if t == nil || t.lastPopupLogin == nil {
			return false
		}
		t.lastPopupLogin = nil
		return true
	})
}

func normalizeEvalSiteKey(siteLabel string) string {
	trimmed := strings.TrimSpace(siteLabel)
	if trimmed == "" {
		return ""
	}
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin
	}
	return workspace.CanonicalizePath(trimmed)
}

func normalizeSessionID(sessionID string) string {
	s := strings.TrimSpace(sessionID)
	if s == "" {
		return "_default"
	}
	return s
}

func ensurePool(st *browserManagerState, sid string) *sessionPool {
	pool := st.sessions[sid]
	if pool == nil {
		pool = &sessionPool{sessionID: sid}
		st.sessions[sid] = pool
	}
	return pool
}

func findTab(pool *sessionPool, tabID string) *managedTab {
	if pool == nil {
		return nil
	}
	for _, t := range pool.tabs {
		if t.id == tabID {
			return t
		}
	}
	return nil
}

func rollbackNewTab(pool *sessionPool, tabID, prevUser, prevAgent string) {
	for i, t := range pool.tabs {
		if t.id != tabID {
			continue
		}
		pool.tabs = append(pool.tabs[:i], pool.tabs[i+1:]...)
		if pool.userActiveID == tabID {
			if prevUser != "" && findTab(pool, prevUser) != nil {
				pool.userActiveID = prevUser
			} else {
				pool.userActiveID = fallbackTabID(pool.tabs, i)
			}
		}
		if pool.agentActiveID == tabID {
			if prevAgent != "" && findTab(pool, prevAgent) != nil {
				pool.agentActiveID = prevAgent
			} else {
				pool.agentActiveID = fallbackTabID(pool.tabs, i)
			}
		}
		return
	}
}

func evictExcessSessions(st *browserManagerState) []BrowserPageHandle {
	type cand struct {
		sid   string
		touch int64
	}
	var evictable []cand
	for sid, pool := range st.sessions {
		if st.turnActive[sid] {
			continue
		}
		for _, t := range pool.tabs {
			if t.loaded && t.handle != nil {
				evictable = append(evictable, cand{sid: sid, touch: pool.lastTouched})
				break
			}
		}
	}
	if len(evictable) <= MaxWarmSessions {
		return nil
	}
	slices.SortFunc(evictable, func(a, b cand) int {
		if a.touch > b.touch {
			return -1
		}
		if a.touch < b.touch {
			return 1
		}
		return strings.Compare(a.sid, b.sid)
	})
	var toClose []BrowserPageHandle
	for _, c := range evictable[MaxWarmSessions:] {
		for _, t := range st.sessions[c.sid].tabs {
			if t.handle != nil {
				toClose = append(toClose, t.handle)
				t.handle = nil
				t.loaded = false
			}
		}
	}
	return toClose
}

func tabToInfo(pool *sessionPool, t *managedTab) (TabInfo, BrowserPageHandle) {
	var popupCopy *PopupLoginResult
	if t.lastPopupLogin != nil {
		cp := *t.lastPopupLogin
		popupCopy = &cp
	}
	return TabInfo{
		ID: t.id, SessionID: t.sessionID, URL: t.url, Title: t.title, LocalPath: t.target.LocalPath,
		ActiveForUser: pool.userActiveID == t.id, ActiveForBot: pool.agentActiveID == t.id,
		Loaded: t.loaded && t.handle != nil, Creating: t.creating, Viewport: t.viewport, LastPopupLogin: popupCopy,
	}, t.handle
}

func fallbackTabID(tabs []*managedTab, removedIdx int) string {
	if len(tabs) == 0 {
		return ""
	}
	if removedIdx >= len(tabs) {
		removedIdx = len(tabs) - 1
	}
	return tabs[removedIdx].id
}

func closeBrowserHandles(handles []BrowserPageHandle) {
	for _, h := range handles {
		if h != nil {
			h.Close()
		}
	}
}
