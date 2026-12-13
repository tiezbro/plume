// coordinator_snapshot.go 实现 Coordinator 的只读内存风险快照缓存、受管工作树列表缓存与删除风险二次核验，
// 保证 UI 热路径查询零 Git/磁盘 I/O 与无锁并发安全。
package worktree

import (
	"context"
	"strings"
	"time"
)

// ReloadFromStore 从 sessions.json 重新加载全部会话工作树记录到内存快照，并保留已存在的探测缓存。
func (c *Coordinator) ReloadFromStore() error {
	if c == nil || c.engine == nil {
		return nil
	}
	all, err := c.engine.Store().LoadSessions()
	if err != nil {
		return err
	}

	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	cur := c.snaps.Load()
	next := make(map[string]WorktreeRiskSnapshot, len(all))
	for sid, rec := range all {
		var prevProbe ProbeStatus
		var prevAt time.Time
		if cur != nil {
			if old, ok := (*cur)[sid]; ok {
				prevProbe = old.Probe
				prevAt = old.ProbedAt
			}
		}
		next[sid] = buildRiskSnapshot(sid, rec, prevProbe, prevAt)
	}
	c.snaps.Store(&next)
	c.pruneManagedLocked(next)
	return nil
}

// SessionMark 供侧栏与 UI 热路径纯内存读取分支名、收回态与冲突态，零 Git 与磁盘 I/O。
func (c *Coordinator) SessionMark(sessionID string) (branch string, detached bool, conflict bool, ok bool) {
	snap, exists := c.loadSnapshotRaw(sessionID)
	if !exists || !snap.Record.HasActiveWorktree() {
		return "", false, false, false
	}
	return snap.Branch, snap.Detached, snap.Conflicted, true
}

// HasActiveWorktree 纯内存判断指定会话是否存在活跃工作树记录（不含建树失败记录）。
func (c *Coordinator) HasActiveWorktree(sessionID string) bool {
	snap, exists := c.loadSnapshotRaw(sessionID)
	return exists && snap.Record.HasActiveWorktree()
}

// SnapshotOf 纯内存读取指定会话的工作树风险快照，返回独立切片副本避免调用方污染缓存。
func (c *Coordinator) SnapshotOf(sessionID string) (WorktreeRiskSnapshot, bool) {
	snap, exists := c.loadSnapshotRaw(sessionID)
	if !exists {
		return WorktreeRiskSnapshot{}, false
	}
	return cloneRiskSnapshot(snap), true
}

// NeedsProbeRefresh 使用注入时钟纯内存判断指定会话的探测快照是否已过 TTL 需要刷新。
func (c *Coordinator) NeedsProbeRefresh(sessionID string, ttl time.Duration) bool {
	snap, exists := c.loadSnapshotRaw(sessionID)
	if !exists || !snap.Record.HasActiveWorktree() || snap.Record.Detached {
		return false
	}
	if snap.ProbedAt.IsZero() {
		return true
	}
	if ttl <= 0 {
		return true
	}
	return c.now().Sub(snap.ProbedAt) >= ttl
}

// ProbeAndCache 从存储读取会话记录并实时探测工作树状态，成功时写入内存快照缓存。
func (c *Coordinator) ProbeAndCache(ctx context.Context, sessionID string) (WorktreeRiskSnapshot, bool, error) {
	if c == nil || c.engine == nil {
		return WorktreeRiskSnapshot{}, false, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return WorktreeRiskSnapshot{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return WorktreeRiskSnapshot{}, false, err
	}

	rec, ok, err := c.engine.Store().GetSession(sid)
	if err != nil {
		return WorktreeRiskSnapshot{}, false, err
	}
	if !ok {
		c.RemoveSnapshot(sid)
		return WorktreeRiskSnapshot{}, false, nil
	}
	if !rec.HasActiveWorktree() {
		c.SetRecordSnapshot(sid, rec, nil)
		return WorktreeRiskSnapshot{}, false, nil
	}

	st := ProbeSession(ctx, rec)
	if err := ctx.Err(); err != nil {
		return WorktreeRiskSnapshot{}, false, err
	}
	snap := c.setRecordSnapshotReturning(sid, rec, &st)
	return snap, true, nil
}

// RefreshManaged 查询全部受管工作树最新状态并同步刷新受管清单缓存与会话风险快照。
func (c *Coordinator) RefreshManaged(ctx context.Context, activeSessionIDs map[string]bool) ([]ManagedWorktree, error) {
	if c == nil || c.engine == nil {
		return nil, nil
	}
	list, err := c.engine.ListManaged(ctx, activeSessionIDs)
	if err != nil {
		return nil, err
	}

	storedList := cloneManagedList(list)
	now := c.now()

	c.stateMu.Lock()
	c.managed.Store(&storedList)
	cur := c.snaps.Load()
	next := make(map[string]WorktreeRiskSnapshot, mapSnapLen(cur)+len(list))
	if cur != nil {
		for k, v := range *cur {
			next[k] = v
		}
	}
	for _, item := range list {
		next[item.SessionID] = buildRiskSnapshot(item.SessionID, item.Record, item.Probe, now)
	}
	c.snaps.Store(&next)
	c.stateMu.Unlock()

	return cloneManagedList(list), nil
}

// CachedManaged 纯内存返回最近一次刷新的受管工作树只读副本，零 Git 与磁盘 I/O。
func (c *Coordinator) CachedManaged() []ManagedWorktree {
	if c == nil {
		return nil
	}
	cur := c.managed.Load()
	if cur == nil || len(*cur) == 0 {
		return nil
	}
	return cloneManagedList(*cur)
}

// SetRecordSnapshot 将会话记录与可选探测结果写入内存风险快照缓存。
// 当 probe 为 nil 时保留该会话既有的探测数据与时间戳，仅刷新记录字段。
func (c *Coordinator) SetRecordSnapshot(sessionID string, rec SessionRecord, probe *ProbeStatus) {
	_ = c.setRecordSnapshotReturning(sessionID, rec, probe)
}

// RemoveSnapshot 从内存风险快照与受管清单缓存中移除指定会话。
func (c *Coordinator) RemoveSnapshot(sessionID string) {
	if c == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}

	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	if cur := c.snaps.Load(); cur != nil {
		if _, exists := (*cur)[sid]; exists {
			next := make(map[string]WorktreeRiskSnapshot, len(*cur)-1)
			for k, v := range *cur {
				if k != sid {
					next[k] = v
				}
			}
			c.snaps.Store(&next)
		}
	}
	c.removeFromManagedLocked(sid)
}

// InspectDeleteRisk 在删除会话前读取持久化记录并实时探测未提交改动、未合并提交与冲突风险，
// 同时刷新内存快照；第二返回值等于 snap.HasRisk。
func (c *Coordinator) InspectDeleteRisk(ctx context.Context, sessionID string) (WorktreeRiskSnapshot, bool) {
	if c == nil || c.engine == nil {
		return WorktreeRiskSnapshot{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return WorktreeRiskSnapshot{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	rec, ok, err := c.engine.Store().GetSession(sid)
	if err != nil || !ok || !rec.HasActiveWorktree() {
		return WorktreeRiskSnapshot{}, false
	}

	st := ProbeSession(ctx, rec)
	snap := c.setRecordSnapshotReturning(sid, rec, &st)
	return snap, snap.HasRisk
}

func (c *Coordinator) now() time.Time {
	if c != nil && c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

func (c *Coordinator) loadSnapshotRaw(sessionID string) (WorktreeRiskSnapshot, bool) {
	if c == nil {
		return WorktreeRiskSnapshot{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return WorktreeRiskSnapshot{}, false
	}
	if cur := c.snaps.Load(); cur != nil {
		snap, ok := (*cur)[sid]
		return snap, ok
	}
	return WorktreeRiskSnapshot{}, false
}

func (c *Coordinator) setRecordSnapshotReturning(sessionID string, rec SessionRecord, probe *ProbeStatus) WorktreeRiskSnapshot {
	if c == nil {
		return WorktreeRiskSnapshot{}
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return WorktreeRiskSnapshot{}
	}

	c.stateMu.Lock()
	cur := c.snaps.Load()
	next := make(map[string]WorktreeRiskSnapshot, mapSnapLen(cur)+1)
	if cur != nil {
		for k, v := range *cur {
			next[k] = v
		}
	}

	var useProbe ProbeStatus
	var useAt time.Time
	if probe != nil {
		useProbe = *probe
		useAt = c.now()
	} else if prev, ok := next[sid]; ok {
		useProbe = prev.Probe
		useAt = prev.ProbedAt
	}

	snap := buildRiskSnapshot(sid, rec, useProbe, useAt)
	next[sid] = snap
	c.snaps.Store(&next)
	c.stateMu.Unlock()

	return cloneRiskSnapshot(snap)
}

func (c *Coordinator) refreshSnapshotFromStore(ctx context.Context, sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if c == nil || c.engine == nil || sid == "" {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	rec, ok, err := c.engine.Store().GetSession(sid)
	if err != nil {
		return
	}
	if !ok {
		c.RemoveSnapshot(sid)
		return
	}
	if !rec.HasActiveWorktree() {
		c.SetRecordSnapshot(sid, rec, nil)
		return
	}
	st := ProbeSession(ctx, rec)
	c.SetRecordSnapshot(sid, rec, &st)
}

func (c *Coordinator) removeFromManagedLocked(sid string) {
	cur := c.managed.Load()
	if cur == nil || len(*cur) == 0 {
		return
	}
	found := false
	for _, item := range *cur {
		if item.SessionID == sid {
			found = true
			break
		}
	}
	if !found {
		return
	}
	next := make([]ManagedWorktree, 0, len(*cur)-1)
	for _, item := range *cur {
		if item.SessionID != sid {
			next = append(next, item)
		}
	}
	c.managed.Store(&next)
}

func (c *Coordinator) pruneManagedLocked(valid map[string]WorktreeRiskSnapshot) {
	cur := c.managed.Load()
	if cur == nil || len(*cur) == 0 {
		return
	}
	next := make([]ManagedWorktree, 0, len(*cur))
	changed := false
	for _, item := range *cur {
		snap, ok := valid[item.SessionID]
		if !ok || !snap.Record.HasActiveWorktree() {
			changed = true
			continue
		}
		updated := item
		if updated.Record != snap.Record {
			updated.Record = snap.Record
			changed = true
		}
		next = append(next, updated)
	}
	if changed {
		c.managed.Store(&next)
	}
}

func buildRiskSnapshot(sessionID string, rec SessionRecord, probe ProbeStatus, probedAt time.Time) WorktreeRiskSnapshot {
	probeCopy := cloneProbeStatus(probe)
	uncommitted := cloneStrings(probeCopy.Uncommitted)
	detached := rec.Detached || (!probedAt.IsZero() && !probeCopy.Exists)
	conflicted := !detached && probeCopy.Conflicted
	dirty := probeCopy.Dirty || len(uncommitted) > 0
	hasRisk := len(uncommitted) > 0 || probeCopy.UnmergedCount > 0 || conflicted

	return WorktreeRiskSnapshot{
		SessionID:     sessionID,
		Record:        rec,
		Probe:         probeCopy,
		ProbedAt:      probedAt,
		Branch:        rec.Branch,
		Detached:      detached,
		Conflicted:    conflicted,
		Dirty:         dirty,
		Uncommitted:   uncommitted,
		UnmergedCount: probeCopy.UnmergedCount,
		BehindCount:   probeCopy.BehindCount,
		HasRisk:       hasRisk,
	}
}

func cloneRiskSnapshot(snap WorktreeRiskSnapshot) WorktreeRiskSnapshot {
	snap.Probe = cloneProbeStatus(snap.Probe)
	snap.Uncommitted = cloneStrings(snap.Uncommitted)
	return snap
}

func cloneProbeStatus(st ProbeStatus) ProbeStatus {
	st.Uncommitted = cloneStrings(st.Uncommitted)
	st.ConflictFiles = cloneStrings(st.ConflictFiles)
	return st
}

func cloneManagedList(list []ManagedWorktree) []ManagedWorktree {
	if len(list) == 0 {
		return nil
	}
	out := make([]ManagedWorktree, len(list))
	for i, item := range list {
		item.Probe = cloneProbeStatus(item.Probe)
		out[i] = item
	}
	return out
}

func cloneStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func mapSnapLen(m *map[string]WorktreeRiskSnapshot) int {
	if m == nil {
		return 0
	}
	return len(*m)
}
