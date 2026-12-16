// browser_lifecycle.go 实现 BrowserManager 的生命周期回收、移窗 MountSeq 失效、租约撤销、
// 零互斥锁多 Agent 并发操作闸门与 Per-Tab 租约同步以及草稿会话原子过继。
package web

import (
	"context"
	"strings"
	"time"

	"plume/internal/app/state/extensions/browserdata"
)

func (m *BrowserManager) revokeLease(lease Lease) {
	_ = m.revokeMatching(func(target Lease) bool { return target == lease })
}

func (m *BrowserManager) revokePluginBefore(pluginID string, maxInstanceGen uint64) []Lease {
	if pluginID == "" {
		return nil
	}
	return m.revokeMatching(func(target Lease) bool {
		return target.PluginID == pluginID && target.InstanceGen <= maxInstanceGen
	})
}

func (m *BrowserManager) revokeMatching(match func(Lease) bool) []Lease {
	var toClose []BrowserPageHandle
	var syncs []tabLockSyncItem
	var detachedLeases []Lease
	m.mutate(func(next *browserManagerState) bool {
		toClose, syncs, detachedLeases = toClose[:0], syncs[:0], detachedLeases[:0]
		changed := false
		for sid, pool := range next.sessions {
			kept := pool.tabs[:0]
			removedAny := false
			for _, t := range pool.tabs {
				if match(t.lease) {
					removedAny = true
					if t.lease.InstanceGen > 0 {
						detachedLeases = append(detachedLeases, t.lease)
					}
					t.gen++
					if len(t.leases) > 0 {
						clear(t.leases)
						if _, it := collectTabLockSync(t, "lease_revoked"); it != nil {
							syncs = append(syncs, *it)
						}
					}
					if t.handle != nil {
						toClose = append(toClose, t.handle)
						t.handle, t.loaded = nil, false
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
				_, extra := clearAllTabLeases(next, sid, "lease_revoked")
				syncs = append(syncs, extra...)
				delete(next.sessions, sid)
			} else {
				refreshSessionLockSummary(next, sid)
			}
		}
		return changed
	})
	pushTabLockSyncs(syncs)
	closeBrowserHandles(toClose)
	if len(toClose) > 0 || len(syncs) > 0 {
		m.notifyChange()
	}
	return detachedLeases
}

// OnTurnFinished 在轮次结束后仅释放对应会话/子 Agent 自身租约（绝不误伤同池其他并发 Agent），
// 仅当整个池无任何活跃租约时才解除轮次保活并执行 LRU 回收。
func (m *BrowserManager) OnTurnFinished(sessionID string) {
	rawSID := normalizeSessionID(sessionID)
	poolSID, actor := m.ResolveActor(sessionID, "", "")
	isChild := poolSID != rawSID
	var (
		wasLocked bool
		syncs     []tabLockSyncItem
		toClose   []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		wasLocked = false
		syncs = syncs[:0]
		toClose = toClose[:0]
		if pool := next.sessions[poolSID]; pool != nil {
			for _, t := range pool.tabs {
				if t.leases == nil {
					continue
				}
				if _, ok := t.leases[actor.ID]; ok {
					delete(t.leases, actor.ID)
					wasLocked = true
					if _, item := collectTabLockSync(t, "turn_finished"); item != nil {
						syncs = append(syncs, *item)
					}
				}
			}
		}
		if prev, ok := next.agentLocks[poolSID]; ok && prev.Locked {
			if prev.AgentID == actor.ID || (!isChild && (prev.AgentID == "" || prev.TabID == "")) {
				delete(next.agentLocks, poolSID)
				wasLocked = true
			}
		}
		refreshSessionLockSummary(next, poolSID)
		if !hasAnyPoolLease(next.sessions[poolSID]) {
			delete(next.turnActive, poolSID)
		}
		toClose = evictExcessSessions(next)
		return true
	})
	pushTabLockSyncs(syncs)
	closeBrowserHandles(toClose)
	if len(toClose) > 0 {
		m.notifyChange()
	} else if wasLocked {
		m.notifyActivity()
	}
}

// OnSessionDeleted 在会话删除时关闭并清理该会话的全部标签页（子会话删除仅释放其自身租约，不误删父池标签）。
func (m *BrowserManager) OnSessionDeleted(sessionID string) {
	rawSID := normalizeSessionID(sessionID)
	poolSID, actor := m.ResolveActor(sessionID, "", "")
	if poolSID != rawSID {
		m.ReleaseAgentLockForActor(sessionID, actor.ID, "session_deleted")
		m.mutate(func(next *browserManagerState) bool {
			if pool := next.sessions[poolSID]; pool != nil && pool.agentTabs != nil {
				if _, exists := pool.agentTabs[actor.ID]; exists {
					delete(pool.agentTabs, actor.ID)
					return true
				}
			}
			return false
		})
		return
	}
	sid := poolSID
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
				clear(t.leases)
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

// AcquireTabOp 为指定标签页获取细粒度可取消操作闸门：不同标签页真并行，同标签页有序串行并展示 queued 排队态。
func (m *BrowserManager) AcquireTabOp(
	ctx context.Context, sessionID, tabID string, actor AgentActor,
	actionLabel string, stepIndex, stepTotal int, trackLease bool,
) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	tid := strings.TrimSpace(tabID)
	if tid == "" {
		return func() {}, nil
	}
	var gate chan struct{}
	if t := findTab(m.loadState().sessions[poolSID], tid); t == nil {
		return nil, ErrTabNotFound
	} else if t.opGate != nil {
		gate = t.opGate
	} else {
		m.mutate(func(next *browserManagerState) bool {
			t2 := findTab(next.sessions[poolSID], tid)
			if t2 == nil {
				gate = nil
				return false
			}
			if t2.opGate == nil {
				t2.opGate = make(chan struct{}, 1)
			}
			gate = t2.opGate
			return true
		})
		if gate == nil {
			return nil, ErrTabNotFound
		}
	}
	acquired := false
	select {
	case gate <- struct{}{}:
		acquired = true
	default:
	}
	if !acquired {
		if trackLease {
			m.upsertTabLease(poolSID, tid, normActor, LockPhaseQueued, actionLabel, stepIndex, stepTotal)
		}
		select {
		case gate <- struct{}{}:
			acquired = true
		case <-ctx.Done():
			if trackLease {
				m.ReleaseTabAgentLock(poolSID, tid, normActor.ID, "cancelled")
			}
			return nil, ctx.Err()
		}
	}
	if trackLease {
		m.upsertTabLease(poolSID, tid, normActor, LockPhaseActing, actionLabel, stepIndex, stepTotal)
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		<-gate
	}, nil
}

func (m *BrowserManager) upsertTabLease(
	poolSID, tabID string, actor AgentActor, phase, actionLabel string, stepIndex, stepTotal int,
) AgentLockState {
	now := time.Now()
	var (
		res   AgentLockState
		syncs []tabLockSyncItem
	)
	m.mutate(func(next *browserManagerState) bool {
		res = AgentLockState{}
		syncs = syncs[:0]
		pool := next.sessions[poolSID]
		t := findTab(pool, tabID)
		if t == nil {
			return false
		}
		if t.leases == nil {
			t.leases = map[string]*AgentLease{}
		}
		t.leases[actor.ID] = &AgentLease{
			AgentID: actor.ID, AgentLabel: actor.Label, ColorIndex: actor.ColorIndex,
			Phase: phase, ActionLabel: strings.TrimSpace(actionLabel),
			StepIndex: stepIndex, StepTotal: stepTotal, UpdatedAt: now,
		}
		next.turnActive[poolSID] = true
		pool.lastTouched = m.touchSeq.Add(1)
		st, item := collectTabLockSync(t, "")
		res = st
		if item != nil {
			syncs = append(syncs, *item)
		}
		refreshSessionLockSummary(next, poolSID)
		return true
	})
	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return res
}

// SetTabAgentLock 开启或更新指定 Agent 在指定标签页上的操作锁定状态（仅向该目标标签页增量同步）。
func (m *BrowserManager) SetTabAgentLock(sessionID, tabID string, actor AgentActor, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	st := m.loadState()
	resolvedTab := strings.TrimSpace(tabID)
	if resolvedTab == "" {
		if pool := st.sessions[poolSID]; pool != nil {
			if mapped := pool.agentTabs[normActor.ID]; mapped != "" && findTab(pool, mapped) != nil {
				resolvedTab = mapped
			} else {
				resolvedTab = pool.agentActiveID
			}
		}
	}
	if resolvedTab == "" {
		if prev, ok := st.agentLocks[poolSID]; ok {
			resolvedTab = prev.TabID
		}
	}
	if pool := st.sessions[poolSID]; pool != nil && resolvedTab != "" && findTab(pool, resolvedTab) != nil {
		return m.upsertTabLease(poolSID, resolvedTab, normActor, LockPhaseActing, actionLabel, stepIndex, stepTotal)
	}
	nextLock := AgentLockState{
		Locked: true, Phase: LockPhaseActing, TabID: resolvedTab,
		AgentID: normActor.ID, AgentLabel: normActor.Label, ColorIndex: normActor.ColorIndex,
		ActionLabel: strings.TrimSpace(actionLabel), StepIndex: stepIndex, StepTotal: stepTotal,
		ActiveCount: 1, UpdatedAt: time.Now(),
	}
	m.mutate(func(next *browserManagerState) bool {
		next.agentLocks[poolSID] = nextLock
		next.turnActive[poolSID] = true
		return true
	})
	m.notifyActivity()
	return nextLock
}

// SetTabAgentThinking 将指定 Agent 在指定标签页上的锁态切换为思考态，不影响同页或其他页的其他 Agent。
func (m *BrowserManager) SetTabAgentThinking(sessionID, tabID string, actor AgentActor) AgentLockState {
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	var (
		res     AgentLockState
		syncs   []tabLockSyncItem
		updated bool
	)
	m.mutate(func(next *browserManagerState) bool {
		res, updated = AgentLockState{}, false
		syncs = syncs[:0]
		pool := next.sessions[poolSID]
		resolvedTab := strings.TrimSpace(tabID)
		if resolvedTab == "" && pool != nil {
			resolvedTab = firstNonEmptyString(pool.agentTabs[normActor.ID], pool.agentActiveID)
		}
		if t := findTab(pool, resolvedTab); t != nil && t.leases != nil {
			if existing := t.leases[normActor.ID]; existing != nil {
				existing.Phase, existing.ActionLabel = LockPhaseThinking, ""
				existing.StepIndex, existing.StepTotal, existing.UpdatedAt = 0, 0, time.Now()
				st, item := collectTabLockSync(t, "")
				res, updated = st, true
				if item != nil {
					syncs = append(syncs, *item)
				}
				refreshSessionLockSummary(next, poolSID)
				return true
			}
		}
		cur, ok := next.agentLocks[poolSID]
		if !ok || !cur.Locked {
			return false
		}
		if resolvedTab == "" {
			resolvedTab = cur.TabID
		}
		res = AgentLockState{
			Locked: true, Phase: LockPhaseThinking, TabID: resolvedTab,
			AgentID: normActor.ID, AgentLabel: normActor.Label, ColorIndex: normActor.ColorIndex,
			ActiveCount: max(1, cur.ActiveCount), UpdatedAt: time.Now(),
		}
		next.agentLocks[poolSID] = res
		updated = true
		return true
	})
	if !updated {
		return AgentLockState{}
	}
	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return res
}

// ReleaseTabAgentLock 仅释放指定 Agent 在指定标签页上的租约；若同页仍有其他 Agent 协作则保持锁定。
func (m *BrowserManager) ReleaseTabAgentLock(sessionID, tabID, agentID, reason string) bool {
	poolSID, normActor := m.ResolveActor(sessionID, agentID, "")
	targetAgent := firstNonEmptyString(agentID, normActor.ID)
	var (
		changed bool
		syncs   []tabLockSyncItem
	)
	m.mutate(func(next *browserManagerState) bool {
		changed = false
		syncs = syncs[:0]
		t := findTab(next.sessions[poolSID], strings.TrimSpace(tabID))
		if t == nil || len(t.leases) == 0 {
			return false
		}
		if _, existed := t.leases[targetAgent]; !existed {
			return false
		}
		delete(t.leases, targetAgent)
		if _, item := collectTabLockSync(t, reason); item != nil {
			syncs = append(syncs, *item)
		}
		refreshSessionLockSummary(next, poolSID)
		changed = true
		return true
	})
	if !changed {
		return false
	}
	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return true
}

// ReleaseAgentLockForActor 释放指定 Agent 在工作区内全部标签页上的租约；agentID 为空时释放全部 Agent 锁。
func (m *BrowserManager) ReleaseAgentLockForActor(sessionID, agentID, reason string) bool {
	poolSID, _ := m.ResolveActor(sessionID, agentID, "")
	targetAgent := strings.TrimSpace(agentID)
	var (
		changed bool
		syncs   []tabLockSyncItem
	)
	m.mutate(func(next *browserManagerState) bool {
		changed = false
		syncs = syncs[:0]
		if pool := next.sessions[poolSID]; pool != nil {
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
				if _, item := collectTabLockSync(t, reason); item != nil {
					syncs = append(syncs, *item)
				}
			}
		}
		if prev, ok := next.agentLocks[poolSID]; ok && prev.Locked {
			if targetAgent == "" || prev.AgentID == targetAgent || prev.TabID == "" {
				delete(next.agentLocks, poolSID)
				changed = true
			}
		}
		refreshSessionLockSummary(next, poolSID)
		return changed
	})
	if !changed {
		return false
	}
	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return true
}

// TabLockState 返回单个标签页的实时聚合锁定态。
func (m *BrowserManager) TabLockState(sessionID, tabID string) AgentLockState {
	t := findTab(m.loadState().sessions[m.resolvePoolSID(sessionID)], strings.TrimSpace(tabID))
	if t == nil || len(t.leases) == 0 {
		return AgentLockState{}
	}
	return browserdata.ComputeTabLockFromLeases(t.id, t.leases, "")
}

// ActiveAgentSessions 返回当前浏览器工作区中所有活跃/排队中的 Agent 列表。
func (m *BrowserManager) ActiveAgentSessions(sessionID string) []ActiveAgentEntry {
	pool := m.loadState().sessions[m.resolvePoolSID(sessionID)]
	if pool == nil {
		return nil
	}
	var out []ActiveAgentEntry
	for _, t := range pool.tabs {
		for _, ls := range browserdata.SnapshotTabLeases(t.leases) {
			out = append(out, ActiveAgentEntry{
				AgentID: ls.AgentID, AgentLabel: ls.AgentLabel, ColorIndex: ls.ColorIndex,
				TabID: t.id, TabTitle: firstNonEmptyString(t.title, t.url), TabURL: t.url,
				Phase: ls.Phase, ActionLabel: ls.ActionLabel,
				StepIndex: ls.StepIndex, StepTotal: ls.StepTotal, UpdatedAt: ls.UpdatedAt,
			})
		}
	}
	browserdata.SortActiveAgentEntries(out)
	return out
}

// MigrateSession 将 fromSID（通常为空串草稿池 "_default"）中的全部网页标签、已加载句柄、工厂、
// plume-local 令牌与会话级白名单原子过继给新正式会话 toSID，不销毁或重建任何 WebView 句柄。
func (m *BrowserManager) MigrateSession(fromSID, toSID string) bool {
	fromTrim, toTrim := strings.TrimSpace(fromSID), strings.TrimSpace(toSID)
	fromID, toID := normalizeSessionID(fromTrim), normalizeSessionID(toTrim)
	if fromID == toID || toTrim == "" {
		return false
	}
	var (
		changed bool
		handles []BrowserPageHandle
	)
	m.mutate(func(next *browserManagerState) bool {
		changed, handles = false, handles[:0]
		if fromPool := next.sessions[fromID]; fromPool != nil {
			if len(fromPool.tabs) > 0 {
				changed = true
			}
			handles = mergeMigratedPool(next, fromPool, toID, m.touchSeq.Add(1))
			delete(next.sessions, fromID)
		}
		if mergeStringSetMap(next.approvedOrigins, fromID, toID) {
			changed = true
		}
		if mergeStringSetMap(next.approvedFiles, fromID, toID) {
			changed = true
		}
		if mergeStringSetMap(next.approvedEvalOrigins, fromID, toID) {
			changed = true
		}
		if next.turnActive[fromID] {
			next.turnActive[toID] = true
			delete(next.turnActive, fromID)
			changed = true
		}
		if lk, ok := next.agentLocks[fromID]; ok {
			if _, exists := next.agentLocks[toID]; !exists {
				next.agentLocks[toID] = lk
			}
			delete(next.agentLocks, fromID)
			changed = true
		}
		if changed {
			next.epoch++
		}
		return changed
	})
	for _, h := range handles {
		if setter, ok := h.(sessionIDSetter); ok {
			setter.SetSessionID(toID)
		}
	}
	if m.svc != nil {
		m.svc.MigrateLocalHTMLTokens(fromTrim, toID)
		if fromID != fromTrim {
			m.svc.MigrateLocalHTMLTokens(fromID, toID)
		}
		if m.svc.ownedDriver != nil {
			m.svc.ownedDriver.MigrateSessionFactory(fromTrim, toID)
			if fromID != fromTrim {
				m.svc.ownedDriver.MigrateSessionFactory(fromID, toID)
			}
		}
	}
	if changed {
		m.notifyChange()
	}
	return changed
}

func mergeMigratedPool(next *browserManagerState, fromPool *sessionPool, toID string, touch int64) []BrowserPageHandle {
	var handles []BrowserPageHandle
	if toPool := next.sessions[toID]; toPool == nil {
		fromPool.sessionID, fromPool.lastTouched = toID, touch
		for _, t := range fromPool.tabs {
			t.sessionID = toID
			if t.handle != nil {
				handles = append(handles, t.handle)
			}
		}
		next.sessions[toID] = fromPool
		return handles
	}
	toPool := next.sessions[toID]
	toPool.lastTouched = touch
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
	return handles
}
