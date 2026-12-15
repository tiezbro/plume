// multi_agent_leases.go 管理多 Agent 在标签页上的思考态切换、单 Agent/全池租约释放与实时活跃查询。
package browser

import (
	"slices"
	"strings"
	"time"
)

// SetTabAgentThinking 将指定 Agent 在指定标签页上的锁态切换为思考态，不影响同页或其他页的其他 Agent。
func (m *Manager) SetTabAgentThinking(sessionID, tabID string, actor AgentActor) AgentLockState {
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	m.mu.Lock()
	pool := m.sessions[poolSID]
	resolvedTab := strings.TrimSpace(tabID)
	if resolvedTab == "" && pool != nil {
		resolvedTab = firstNonEmpty(pool.agentTabs[normActor.ID], pool.agentActiveID)
	}
	if pool != nil {
		if t := findTabLocked(pool, resolvedTab); t != nil && t.leases != nil {
			if existing := t.leases[normActor.ID]; existing != nil {
				existing.Phase = LockPhaseThinking
				existing.ActionLabel = ""
				existing.StepIndex = 0
				existing.StepTotal = 0
				existing.UpdatedAt = time.Now()
				st, item := collectTabLockSyncLocked(t, "")
				m.refreshSessionLockSummaryLocked(poolSID)
				m.mu.Unlock()
				if item != nil {
					pushTabLockSyncs([]tabLockSyncItem{*item})
				}
				m.notifyActivity()
				return st
			}
		}
	}
	cur, ok := m.agentLocks[poolSID]
	if !ok || !cur.Locked {
		m.mu.Unlock()
		return AgentLockState{}
	}
	if resolvedTab == "" {
		resolvedTab = cur.TabID
	}
	next := AgentLockState{
		Locked:      true,
		Phase:       LockPhaseThinking,
		TabID:       resolvedTab,
		AgentID:     normActor.ID,
		AgentLabel:  normActor.Label,
		ColorIndex:  normActor.ColorIndex,
		ActiveCount: max(1, cur.ActiveCount),
		UpdatedAt:   time.Now(),
	}
	m.agentLocks[poolSID] = next
	m.mu.Unlock()
	m.notifyActivity()
	return next
}

// ReleaseTabAgentLock 仅释放指定 Agent 在指定标签页上的租约；若同页仍有其他 Agent 协作，则继续保持锁定并切为其余 Agent 视图。
func (m *Manager) ReleaseTabAgentLock(sessionID, tabID, agentID, reason string) bool {
	poolSID, normActor := m.ResolveActor(sessionID, agentID, "")
	targetAgent := strings.TrimSpace(agentID)
	if targetAgent == "" {
		targetAgent = normActor.ID
	}
	m.mu.Lock()
	pool := m.sessions[poolSID]
	if pool == nil {
		m.mu.Unlock()
		return false
	}
	t := findTabLocked(pool, strings.TrimSpace(tabID))
	if t == nil || len(t.leases) == 0 {
		m.mu.Unlock()
		return false
	}
	if _, existed := t.leases[targetAgent]; !existed {
		m.mu.Unlock()
		return false
	}
	delete(t.leases, targetAgent)
	_, item := collectTabLockSyncLocked(t, reason)
	m.refreshSessionLockSummaryLocked(poolSID)
	m.mu.Unlock()
	if item != nil {
		pushTabLockSyncs([]tabLockSyncItem{*item})
	}
	m.notifyActivity()
	return true
}

// ReleaseAgentLockForActor 释放指定 Agent 在工作区内全部标签页上的租约；若 agentID 为空则释放该工作区全部 Agent 锁。
func (m *Manager) ReleaseAgentLockForActor(sessionID, agentID, reason string) bool {
	poolSID, _ := m.ResolveActor(sessionID, agentID, "")
	targetAgent := strings.TrimSpace(agentID)

	m.mu.Lock()
	changed := false
	var syncs []tabLockSyncItem
	if pool := m.sessions[poolSID]; pool != nil {
		for _, t := range pool.tabs {
			if len(t.leases) == 0 {
				continue
			}
			if targetAgent == "" {
				clear(t.leases)
				changed = true
			} else if _, ok := t.leases[targetAgent]; ok {
				delete(t.leases, targetAgent)
				changed = true
			} else {
				continue
			}
			if _, item := collectTabLockSyncLocked(t, reason); item != nil {
				syncs = append(syncs, *item)
			}
		}
	}
	if prev, ok := m.agentLocks[poolSID]; ok && prev.Locked {
		if targetAgent == "" || prev.AgentID == targetAgent || prev.TabID == "" {
			delete(m.agentLocks, poolSID)
			changed = true
		}
	}
	m.refreshSessionLockSummaryLocked(poolSID)
	m.mu.Unlock()

	if !changed {
		return false
	}
	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return true
}

// TabLockState 返回单个标签页的实时聚合锁定态（纯内存无阻塞，供 UI 按标签精确判断工具栏与遮罩保护）。
func (m *Manager) TabLockState(sessionID, tabID string) AgentLockState {
	poolSID := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	pool := m.sessions[poolSID]
	if pool == nil {
		return AgentLockState{}
	}
	t := findTabLocked(pool, strings.TrimSpace(tabID))
	if t == nil || len(t.leases) == 0 {
		return AgentLockState{}
	}
	return computeTabLockLocked(t, "")
}

// ActiveAgentSessions 返回当前浏览器工作区中所有活跃/排队中的 Agent 列表（供顶部协作芯片与标签总览使用）。
func (m *Manager) ActiveAgentSessions(sessionID string) []ActiveAgentEntry {
	poolSID := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	pool := m.sessions[poolSID]
	if pool == nil {
		return nil
	}
	var out []ActiveAgentEntry
	for _, t := range pool.tabs {
		if len(t.leases) == 0 {
			continue
		}
		for _, ls := range snapshotTabLeasesLocked(t) {
			out = append(out, ActiveAgentEntry{
				AgentID:     ls.AgentID,
				AgentLabel:  ls.AgentLabel,
				ColorIndex:  ls.ColorIndex,
				TabID:       t.id,
				TabTitle:    firstNonEmpty(t.title, t.url),
				TabURL:      t.url,
				Phase:       ls.Phase,
				ActionLabel: ls.ActionLabel,
				StepIndex:   ls.StepIndex,
				StepTotal:   ls.StepTotal,
				UpdatedAt:   ls.UpdatedAt,
			})
		}
	}
	slices.SortFunc(out, func(a, b ActiveAgentEntry) int {
		if ra, rb := leasePhaseRank(a.Phase), leasePhaseRank(b.Phase); ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if b.UpdatedAt.After(a.UpdatedAt) {
			return 1
		}
		return strings.Compare(a.AgentID, b.AgentID)
	})
	return out
}

// clearAllTabLeasesLocked 清空指定池内所有标签页租约并返回需要推送解锁的增量同步项。
func (m *Manager) clearAllTabLeasesLocked(poolSID, reason string) (bool, []tabLockSyncItem) {
	changed := false
	var syncs []tabLockSyncItem
	if prev, ok := m.agentLocks[poolSID]; ok && prev.Locked {
		changed = true
	}
	delete(m.agentLocks, poolSID)
	if pool := m.sessions[poolSID]; pool != nil {
		for _, t := range pool.tabs {
			if len(t.leases) == 0 {
				continue
			}
			clear(t.leases)
			changed = true
			if _, item := collectTabLockSyncLocked(t, reason); item != nil {
				syncs = append(syncs, *item)
			}
		}
	}
	return changed, syncs
}

// AgentLock 返回指定会话工作区当前的聚合 Agent 锁定状态快照（纯内存无阻塞，向后兼容既有调用）。
func (m *Manager) AgentLock(sessionID string) AgentLockState {
	poolSID := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentLocks[poolSID]
}

// SetAgentLock 兼容单 Agent 签名，把默认调用会话作为 Actor 写入 Per-Tab 锁态。
func (m *Manager) SetAgentLock(sessionID, tabID, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	return m.SetTabAgentLock(sessionID, tabID, AgentActor{}, actionLabel, stepIndex, stepTotal)
}

// SetAgentThinking 兼容单 Agent 签名，将默认调用会话对应的标签锁柔切为思考等待态。
func (m *Manager) SetAgentThinking(sessionID, tabID string) AgentLockState {
	return m.SetTabAgentThinking(sessionID, tabID, AgentActor{})
}

// ReleaseAgentLock 幂等解除指定会话工作区中所有 Agent 的操作锁（供「停止全部」与既有单会话测试使用）。
func (m *Manager) ReleaseAgentLock(sessionID, reason string) bool {
	return m.ReleaseAgentLockForActor(sessionID, "", reason)
}

// MediaControlPage 是可选的页面音视频控制接口，由真实 WebView 句柄实现以杜绝隐藏/关闭后后台出声，
// 并支持 Chrome 风格的标签页发声指示与一键静音。
type MediaControlPage interface {
	PauseAndMuteMedia()
	RestoreHiddenMute()
	SetUserMuted(muted bool)
	IsAudible() bool
	IsAudioMuted() bool
}

// SilenceSessionMedia 对指定工作区池内所有已加载标签页立即静音并暂停音视频播放（锁外调用，杜绝死锁）。
func (m *Manager) SilenceSessionMedia(sessionID string) {
	poolSID := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	var handles []PageHandle
	if pool := m.sessions[poolSID]; pool != nil {
		for _, t := range pool.tabs {
			if t.handle != nil {
				handles = append(handles, t.handle)
			}
		}
	}
	m.mu.Unlock()
	for _, h := range handles {
		if mp, ok := h.(MediaControlPage); ok && mp != nil {
			mp.PauseAndMuteMedia()
		}
	}
}

// RestoreSessionMediaMute 在浏览器面板重新回到可见状态时，恢复未由用户手动静音的标签页音频通道。
func (m *Manager) RestoreSessionMediaMute(sessionID string) {
	poolSID := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	var handles []PageHandle
	if pool := m.sessions[poolSID]; pool != nil {
		for _, t := range pool.tabs {
			if t.handle != nil {
				handles = append(handles, t.handle)
			}
		}
	}
	m.mu.Unlock()
	for _, h := range handles {
		if mp, ok := h.(MediaControlPage); ok && mp != nil {
			mp.RestoreHiddenMute()
		}
	}
}

// ToggleTabAudioMute 切换单个标签页的用户级静音状态（对应标签页扬声器按钮）。
func (m *Manager) ToggleTabAudioMute(sessionID, tabID string) bool {
	h := m.HandleByID(sessionID, tabID)
	if mp, ok := h.(MediaControlPage); ok && mp != nil {
		next := !mp.IsAudioMuted()
		mp.SetUserMuted(next)
		m.notifyActivity()
		return next
	}
	return false
}
