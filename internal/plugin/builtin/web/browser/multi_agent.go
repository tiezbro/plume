// multi_agent.go 实现多 Agent 并发浏览器协作引擎：工作区标签池路由、Per-Agent 活跃标签隔离、
// Per-Tab 租约追踪、可取消每标签页操作互斥闸门（不同标签真并行、同标签有序串行）与按页增量锁态推送。
package browser

import (
	"context"
	"hash/fnv"
	"slices"
	"strings"
	"time"
)

// LockPhaseQueued 表示当前 Agent 正在等待另一 Agent 完成同一标签页上的原子交互步骤。
const LockPhaseQueued = "queued"

// AgentActor 标识执行浏览器操作的一个具体 Agent（主会话、子 Agent 或显式命名的协作体）。
type AgentActor struct {
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	ColorIndex int    `json:"colorIndex"`
}

// AgentLease 描述单个 Agent 在某个标签页上的实时活动租约。
type AgentLease struct {
	AgentID     string    `json:"agentId"`
	AgentLabel  string    `json:"agentLabel,omitempty"`
	ColorIndex  int       `json:"colorIndex"`
	Phase       string    `json:"phase"`
	ActionLabel string    `json:"actionLabel,omitempty"`
	StepIndex   int       `json:"stepIndex,omitempty"`
	StepTotal   int       `json:"stepTotal,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// ActiveAgentEntry 汇总工作区内某个活跃 Agent 正在操作或排队的标签页信息（供 UI 标签总览与协作面板展示）。
type ActiveAgentEntry struct {
	AgentID     string
	AgentLabel  string
	ColorIndex  int
	TabID       string
	TabTitle    string
	TabURL      string
	Phase       string
	ActionLabel string
	StepIndex   int
	StepTotal   int
	UpdatedAt   time.Time
}

// SessionPoolResolver 将调用方 sessionID 映射到共享浏览器标签池 ID 与可读 Agent 身份（如子 Agent 归属父会话共享池）。
type SessionPoolResolver func(sessionID string) (poolSessionID string, actor AgentActor)

// QuickProbe 表示页面稳定等待期间的极轻量无回流 DOM 探针结果。
type QuickProbe struct {
	ReadyState string `json:"readyState"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	BodyKids   int    `json:"bodyKids"`
	TextLen    int    `json:"textLen"`
}

// QuickProbePage 是可选的高性能轻量探针接口，由真实 WebView 句柄实现以减少 WaitStable 轮询回流。
type QuickProbePage interface {
	ProbeStable(ctx context.Context) (QuickProbe, bool)
}

type lockPushSig struct {
	valid       bool
	locked      bool
	phase       string
	agentID     string
	agentLabel  string
	colorIndex  int
	actionLabel string
	stepIndex   int
	stepTotal   int
	activeCount int
	queuedCount int
}

type tabLockSyncItem struct {
	handle PageHandle
	state  AgentLockState
}

func makeLockPushSig(st AgentLockState) lockPushSig {
	return lockPushSig{
		valid:       true,
		locked:      st.Locked,
		phase:       st.Phase,
		agentID:     st.AgentID,
		agentLabel:  st.AgentLabel,
		colorIndex:  st.ColorIndex,
		actionLabel: st.ActionLabel,
		stepIndex:   st.StepIndex,
		stepTotal:   st.StepTotal,
		activeCount: st.ActiveCount,
		queuedCount: st.QueuedCount,
	}
}

// AgentColorIndex 为任意 Agent ID 计算确定性的柔和色槽索引（0..5）。
func AgentColorIndex(agentID string) int {
	id := strings.TrimSpace(agentID)
	if id == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return int(h.Sum32() % 6)
}

// SetSessionPoolResolver 注册会话到浏览器标签池的路由解析器（如让子 Agent 共享父会话的浏览器标签池）。
func (m *Manager) SetSessionPoolResolver(fn SessionPoolResolver) {
	m.mu.Lock()
	m.poolResolver = fn
	m.mu.Unlock()
}

// SetOnActivityChange 注册高频状态变更（Agent 锁态/动作步进/排队变化）的轻量本地刷新回调，
// 避免高频操作通知外层面板域触发主窗口全局重排。
func (m *Manager) SetOnActivityChange(fn func()) {
	m.mu.Lock()
	m.onActivityChange = fn
	m.mu.Unlock()
}

// ResolveActor 解析调用方 sessionID 与可选显式 Agent 标识对应的共享标签池 ID 与规范化 AgentActor。
func (m *Manager) ResolveActor(sessionID, explicitAgentID, explicitLabel string) (string, AgentActor) {
	rawSID := normalizeSessionID(sessionID)
	m.mu.Lock()
	resolver := m.poolResolver
	m.mu.Unlock()

	poolSID := rawSID
	actor := AgentActor{
		ID:         rawSID,
		ColorIndex: AgentColorIndex(rawSID),
	}
	if resolver != nil {
		if resolvedPool, resolvedActor := resolver(strings.TrimSpace(sessionID)); strings.TrimSpace(resolvedPool) != "" {
			poolSID = normalizeSessionID(resolvedPool)
			if strings.TrimSpace(resolvedActor.ID) != "" {
				actor.ID = strings.TrimSpace(resolvedActor.ID)
			}
			if strings.TrimSpace(resolvedActor.Label) != "" {
				actor.Label = strings.TrimSpace(resolvedActor.Label)
			}
			actor.ColorIndex = AgentColorIndex(actor.ID)
		}
	}
	if id := strings.TrimSpace(explicitAgentID); id != "" {
		actor.ID = id
		actor.ColorIndex = AgentColorIndex(id)
	}
	if lbl := strings.TrimSpace(explicitLabel); lbl != "" {
		actor.Label = lbl
	}
	if actor.ID == "" {
		actor.ID = poolSID
		actor.ColorIndex = AgentColorIndex(poolSID)
	}
	return poolSID, actor
}

func (m *Manager) resolvePoolSID(sessionID string) string {
	poolSID, _ := m.ResolveActor(sessionID, "", "")
	return poolSID
}

func (m *Manager) notifyActivity() {
	m.mu.Lock()
	cb := m.onActivityChange
	if cb == nil {
		cb = m.onChange
	}
	m.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func ensureTabOpGateLocked(t *managedTab) chan struct{} {
	if t.opGate == nil {
		t.opGate = make(chan struct{}, 1)
	}
	return t.opGate
}

func leasePhaseRank(phase string) int {
	switch phase {
	case LockPhaseActing:
		return 0
	case LockPhaseThinking:
		return 1
	case LockPhaseQueued:
		return 2
	default:
		return 3
	}
}

func snapshotTabLeasesLocked(t *managedTab) []AgentLease {
	if t == nil || len(t.leases) == 0 {
		return nil
	}
	out := make([]AgentLease, 0, len(t.leases))
	for _, ls := range t.leases {
		if ls != nil {
			out = append(out, *ls)
		}
	}
	slices.SortFunc(out, func(a, b AgentLease) int {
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

func computeTabLockLocked(t *managedTab, reason string) AgentLockState {
	if t == nil || len(t.leases) == 0 {
		return AgentLockState{
			Locked:    false,
			Reason:    strings.TrimSpace(reason),
			UpdatedAt: time.Now(),
		}
	}
	leases := snapshotTabLeasesLocked(t)
	primary := leases[0]
	queued := 0
	for _, ls := range leases {
		if ls.Phase == LockPhaseQueued {
			queued++
		}
	}
	return AgentLockState{
		Locked:      true,
		Phase:       primary.Phase,
		TabID:       t.id,
		AgentID:     primary.AgentID,
		AgentLabel:  primary.AgentLabel,
		ColorIndex:  primary.ColorIndex,
		ActionLabel: primary.ActionLabel,
		StepIndex:   primary.StepIndex,
		StepTotal:   primary.StepTotal,
		ActiveCount: len(leases),
		QueuedCount: queued,
		UpdatedAt:   primary.UpdatedAt,
	}
}

func collectTabLockSyncLocked(t *managedTab, reason string) (AgentLockState, *tabLockSyncItem) {
	st := computeTabLockLocked(t, reason)
	if t == nil || t.handle == nil {
		return st, nil
	}
	sig := makeLockPushSig(st)
	if t.lastPushedLock == sig {
		return st, nil
	}
	t.lastPushedLock = sig
	return st, &tabLockSyncItem{handle: t.handle, state: st}
}

func pushTabLockSyncs(items []tabLockSyncItem) {
	for _, it := range items {
		if sp, ok := it.handle.(AgentLockSyncPage); ok && sp != nil {
			sp.SyncAgentLock(it.state)
		}
	}
}

func hasAnyPoolLeaseLocked(pool *sessionPool) bool {
	if pool == nil {
		return false
	}
	for _, t := range pool.tabs {
		if len(t.leases) > 0 {
			return true
		}
	}
	return false
}

func otherAgentOwnsTabLocked(t *managedTab, agentID string) bool {
	if t == nil || len(t.leases) == 0 {
		return false
	}
	for id := range t.leases {
		if id != agentID {
			return true
		}
	}
	return false
}

func (m *Manager) refreshSessionLockSummaryLocked(poolSID string) {
	pool := m.sessions[poolSID]
	if pool == nil {
		delete(m.agentLocks, poolSID)
		return
	}
	var best AgentLockState
	found := false
	totalAgents := map[string]struct{}{}
	queuedCount := 0
	for _, t := range pool.tabs {
		if len(t.leases) == 0 {
			continue
		}
		for _, ls := range t.leases {
			totalAgents[ls.AgentID] = struct{}{}
			if ls.Phase == LockPhaseQueued {
				queuedCount++
			}
		}
		cand := computeTabLockLocked(t, "")
		if !found ||
			leasePhaseRank(cand.Phase) < leasePhaseRank(best.Phase) ||
			(leasePhaseRank(cand.Phase) == leasePhaseRank(best.Phase) && cand.UpdatedAt.After(best.UpdatedAt)) {
			best = cand
			found = true
		}
	}
	if !found {
		if prev, ok := m.agentLocks[poolSID]; ok && prev.Locked && prev.TabID == "" {
			return
		}
		delete(m.agentLocks, poolSID)
		return
	}
	best.ActiveCount = len(totalAgents)
	best.QueuedCount = queuedCount
	m.agentLocks[poolSID] = best
}

// AcquireTabOp 为指定标签页获取细粒度可取消操作闸门：
// 不同标签页彼此完全并行无阻塞；多个 Agent 操作同一标签页时自动进入 queued 排队态并在前序原子步骤结束瞬间接棒。
func (m *Manager) AcquireTabOp(
	ctx context.Context,
	sessionID, tabID string,
	actor AgentActor,
	actionLabel string,
	stepIndex, stepTotal int,
	trackLease bool,
) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	tid := strings.TrimSpace(tabID)
	if tid == "" {
		return func() {}, nil
	}

	m.mu.Lock()
	pool := m.sessions[poolSID]
	if pool == nil {
		m.mu.Unlock()
		return nil, ErrTabNotFound
	}
	t := findTabLocked(pool, tid)
	if t == nil {
		m.mu.Unlock()
		return nil, ErrTabNotFound
	}
	gate := ensureTabOpGateLocked(t)
	m.mu.Unlock()

	acquired := false
	select {
	case gate <- struct{}{}:
		acquired = true
	default:
	}

	if !acquired {
		// 另一 Agent 正在同一标签页执行写动作：若为写租约则登记 queued 协作状态供 UI 实时展示，随后可取消等待。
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

func (m *Manager) upsertTabLease(
	poolSID, tabID string,
	actor AgentActor,
	phase, actionLabel string,
	stepIndex, stepTotal int,
) AgentLockState {
	now := time.Now()
	m.mu.Lock()
	pool := m.sessions[poolSID]
	var syncs []tabLockSyncItem
	var res AgentLockState
	if pool != nil {
		if t := findTabLocked(pool, tabID); t != nil {
			if t.leases == nil {
				t.leases = map[string]*AgentLease{}
			}
			t.leases[actor.ID] = &AgentLease{
				AgentID:     actor.ID,
				AgentLabel:  actor.Label,
				ColorIndex:  actor.ColorIndex,
				Phase:       phase,
				ActionLabel: strings.TrimSpace(actionLabel),
				StepIndex:   stepIndex,
				StepTotal:   stepTotal,
				UpdatedAt:   now,
			}
			m.turnActive[poolSID] = true
			pool.lastTouched = m.touchSeq.Add(1)
			st, item := collectTabLockSyncLocked(t, "")
			res = st
			if item != nil {
				syncs = append(syncs, *item)
			}
			m.refreshSessionLockSummaryLocked(poolSID)
		}
	}
	m.mu.Unlock()

	pushTabLockSyncs(syncs)
	m.notifyActivity()
	return res
}

// SetTabAgentLock 开启或更新指定 Agent 在指定标签页上的操作锁定状态（仅向该目标标签页增量同步）。
func (m *Manager) SetTabAgentLock(sessionID, tabID string, actor AgentActor, actionLabel string, stepIndex, stepTotal int) AgentLockState {
	poolSID, normActor := m.ResolveActor(sessionID, actor.ID, actor.Label)
	m.mu.Lock()
	resolvedTab := strings.TrimSpace(tabID)
	if resolvedTab == "" {
		if pool := m.sessions[poolSID]; pool != nil {
			if mapped := pool.agentTabs[normActor.ID]; mapped != "" && findTabLocked(pool, mapped) != nil {
				resolvedTab = mapped
			} else {
				resolvedTab = pool.agentActiveID
			}
		}
	}
	if resolvedTab == "" {
		if prev, ok := m.agentLocks[poolSID]; ok {
			resolvedTab = prev.TabID
		}
	}
	pool := m.sessions[poolSID]
	if pool != nil && resolvedTab != "" && findTabLocked(pool, resolvedTab) != nil {
		m.mu.Unlock()
		return m.upsertTabLease(poolSID, resolvedTab, normActor, LockPhaseActing, actionLabel, stepIndex, stepTotal)
	}
	// 兼容首次开页前尚无标签页槽位的短暂预锁阶段：仅记录会话级预锁，零向无关标签广播。
	next := AgentLockState{
		Locked:      true,
		Phase:       LockPhaseActing,
		TabID:       resolvedTab,
		AgentID:     normActor.ID,
		AgentLabel:  normActor.Label,
		ColorIndex:  normActor.ColorIndex,
		ActionLabel: strings.TrimSpace(actionLabel),
		StepIndex:   stepIndex,
		StepTotal:   stepTotal,
		ActiveCount: 1,
		UpdatedAt:   time.Now(),
	}
	m.agentLocks[poolSID] = next
	m.turnActive[poolSID] = true
	m.mu.Unlock()
	m.notifyActivity()
	return next
}
