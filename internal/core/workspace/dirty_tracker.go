// dirty_tracker.go 提供按规范化工作区路径分组的带版本脏文件路径追踪器，维护递增版本与按 sessionID 独立消费水位。
package workspace

import (
	"path/filepath"
	"strings"
)

// MaxDirtyPathsPerCWD 为单个规范化工作区允许保留的最大脏文件路径条数，超出时淘汰最旧条目防止无限增长。
const MaxDirtyPathsPerCWD = 256

// DirtySnapshot 表示某会话在启动前读取到的带版本号脏路径快照，用于回合受理成功后按水位精确确认。
type DirtySnapshot struct {
	Version uint64
	Paths   []string
}

type dirtyEntry struct {
	path    string
	version uint64
}

type dirtyCWDState struct {
	version      uint64
	entries      []dirtyEntry
	sessionAcked map[string]uint64
}

// WorkspaceDirtyTracker 无锁维护按规范化 CWD 分组的带版本脏文件路径集合与按会话消费水位。
// 同 CWD 分屏下的多个会话各自独立收到一次 <workspace_reverted_notice>，且同一路径再次变更会递增版本不被旧回合误消。
type WorkspaceDirtyTracker struct {
	byCanonicalCWD map[string]*dirtyCWDState
	maxPerCWD      int
}

// NewWorkspaceDirtyTracker 创建默认上限（MaxDirtyPathsPerCWD）的工作区脏路径追踪器。
func NewWorkspaceDirtyTracker() *WorkspaceDirtyTracker {
	return NewWorkspaceDirtyTrackerWithLimit(MaxDirtyPathsPerCWD)
}

// NewWorkspaceDirtyTrackerWithLimit 创建指定单工作区容量上限的脏路径追踪器；limit<=0 时回退默认值。
func NewWorkspaceDirtyTrackerWithLimit(limit int) *WorkspaceDirtyTracker {
	if limit <= 0 {
		limit = MaxDirtyPathsPerCWD
	}
	return &WorkspaceDirtyTracker{
		byCanonicalCWD: map[string]*dirtyCWDState{},
		maxPerCWD:      limit,
	}
}

func (t *WorkspaceDirtyTracker) limit() int {
	if t == nil || t.maxPerCWD <= 0 {
		return MaxDirtyPathsPerCWD
	}
	return t.maxPerCWD
}

// CanonicalDirtyCWD 将工作区路径规范化为追踪器统一主键。
func CanonicalDirtyCWD(cwd string) string {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" {
		return ""
	}
	return Canonical(trimmed)
}

func normalizeDirtyPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "" || cleaned == "." {
		return ""
	}
	return cleaned
}

// MarkDirty 为指定工作区记录一批受撤回或分支切换影响的脏文件路径并推进版本号。
func (t *WorkspaceDirtyTracker) MarkDirty(cwd string, paths ...string) {
	if t == nil || len(paths) == 0 {
		return
	}
	t.MarkDirtyKey(CanonicalDirtyCWD(cwd), paths...)
}

// MarkDirtyKey 使用已规范化的 CWD 主键记录脏路径并递增版本，便于调用方把路径规范化移出临界区。
func (t *WorkspaceDirtyTracker) MarkDirtyKey(canonicalKey string, paths ...string) {
	if t == nil || canonicalKey == "" || len(paths) == 0 {
		return
	}
	var cleaned []string
	seenBatch := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		p := normalizeDirtyPath(raw)
		if p == "" {
			continue
		}
		if _, dup := seenBatch[p]; dup {
			continue
		}
		seenBatch[p] = struct{}{}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		return
	}
	if t.byCanonicalCWD == nil {
		t.byCanonicalCWD = map[string]*dirtyCWDState{}
	}
	st := t.byCanonicalCWD[canonicalKey]
	if st == nil {
		st = &dirtyCWDState{}
		t.byCanonicalCWD[canonicalKey] = st
	}
	st.version++
	ver := st.version
	indexByPath := make(map[string]int, len(st.entries))
	for i, e := range st.entries {
		indexByPath[e.path] = i
	}
	for _, p := range cleaned {
		if idx, exists := indexByPath[p]; exists {
			st.entries[idx].version = ver
			continue
		}
		indexByPath[p] = len(st.entries)
		st.entries = append(st.entries, dirtyEntry{path: p, version: ver})
	}
	if lim := t.limit(); len(st.entries) > lim {
		st.entries = append([]dirtyEntry(nil), st.entries[len(st.entries)-lim:]...)
	}
}

// PeekDirty 返回指定工作区当前记录的全部脏路径快照副本（不消标）；无脏路径时返回 nil。
func (t *WorkspaceDirtyTracker) PeekDirty(cwd string) []string {
	return t.PeekDirtyForSession(cwd, "").Paths
}

// PeekDirtyForSession 返回目标会话在指定工作区中尚未确认的脏路径及最高版本号（不消标）。
func (t *WorkspaceDirtyTracker) PeekDirtyForSession(cwd, sessionID string) DirtySnapshot {
	if t == nil || len(t.byCanonicalCWD) == 0 {
		return DirtySnapshot{}
	}
	return t.PeekDirtyForSessionKey(CanonicalDirtyCWD(cwd), sessionID)
}

// PeekDirtyForSessionKey 使用已规范化的 CWD 主键读取指定会话尚未确认的带版本脏路径快照。
func (t *WorkspaceDirtyTracker) PeekDirtyForSessionKey(canonicalKey, sessionID string) DirtySnapshot {
	if t == nil || canonicalKey == "" || len(t.byCanonicalCWD) == 0 {
		return DirtySnapshot{}
	}
	st := t.byCanonicalCWD[canonicalKey]
	if st == nil || len(st.entries) == 0 {
		return DirtySnapshot{}
	}
	sid := strings.TrimSpace(sessionID)
	var acked uint64
	if sid != "" && st.sessionAcked != nil {
		acked = st.sessionAcked[sid]
	}
	if st.version <= acked {
		return DirtySnapshot{}
	}
	out := make([]string, 0, len(st.entries))
	var maxVer uint64
	for _, e := range st.entries {
		if e.version <= acked {
			continue
		}
		out = append(out, e.path)
		if e.version > maxVer {
			maxVer = e.version
		}
	}
	if len(out) == 0 {
		return DirtySnapshot{}
	}
	return DirtySnapshot{Version: maxVer, Paths: out}
}

// HasDirty 报告指定工作区当前是否存在脏文件路径记录。
func (t *WorkspaceDirtyTracker) HasDirty(cwd string) bool {
	if t == nil || len(t.byCanonicalCWD) == 0 {
		return false
	}
	key := CanonicalDirtyCWD(cwd)
	if key == "" {
		return false
	}
	st := t.byCanonicalCWD[key]
	return st != nil && len(st.entries) > 0
}

// HasDirtyForSession 报告目标会话在指定工作区是否存在尚未确认的脏路径。
func (t *WorkspaceDirtyTracker) HasDirtyForSession(cwd, sessionID string) bool {
	return len(t.PeekDirtyForSession(cwd, sessionID).Paths) > 0
}

// ConsumeIfAcceptedForSession 仅在外部引擎回合成功受理后推进目标会话的消费水位，
// 不影响同 CWD 其他分屏会话，且保留启动期间同一路径再次变更产生的新版本。
func (t *WorkspaceDirtyTracker) ConsumeIfAcceptedForSession(cwd, sessionID string, snap DirtySnapshot) bool {
	if t == nil || len(t.byCanonicalCWD) == 0 || snap.Version == 0 {
		return false
	}
	return t.ConsumeIfAcceptedForSessionKey(CanonicalDirtyCWD(cwd), sessionID, snap)
}

// ConsumeIfAcceptedForSessionKey 使用已规范化 CWD 主键推进目标会话的脏路径消费水位。
func (t *WorkspaceDirtyTracker) ConsumeIfAcceptedForSessionKey(canonicalKey, sessionID string, snap DirtySnapshot) bool {
	if t == nil || canonicalKey == "" || len(t.byCanonicalCWD) == 0 || snap.Version == 0 {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return t.consumeLegacyByPaths(canonicalKey, snap.Paths)
	}
	st := t.byCanonicalCWD[canonicalKey]
	if st == nil || st.version == 0 {
		return false
	}
	ack := min(snap.Version, st.version)
	if st.sessionAcked == nil {
		st.sessionAcked = map[string]uint64{}
	}
	if ack <= st.sessionAcked[sid] {
		return false
	}
	st.sessionAcked[sid] = ack
	return true
}

// ConsumeIfAccepted 按启动前路径快照消除无会话归属的脏路径记录，保留中途新增路径。
func (t *WorkspaceDirtyTracker) ConsumeIfAccepted(cwd string, snapshot []string) bool {
	if t == nil || len(t.byCanonicalCWD) == 0 || len(snapshot) == 0 {
		return false
	}
	return t.consumeLegacyByPaths(CanonicalDirtyCWD(cwd), snapshot)
}

func (t *WorkspaceDirtyTracker) consumeLegacyByPaths(canonicalKey string, snapshot []string) bool {
	if canonicalKey == "" || len(snapshot) == 0 {
		return false
	}
	st := t.byCanonicalCWD[canonicalKey]
	if st == nil || len(st.entries) == 0 {
		return false
	}
	acked := make(map[string]struct{}, len(snapshot))
	for _, raw := range snapshot {
		if p := normalizeDirtyPath(raw); p != "" {
			acked[p] = struct{}{}
		}
	}
	if len(acked) == 0 {
		return false
	}
	remaining := make([]dirtyEntry, 0, len(st.entries))
	removed := false
	for _, e := range st.entries {
		if _, ok := acked[e.path]; ok {
			removed = true
			continue
		}
		remaining = append(remaining, e)
	}
	if !removed {
		return false
	}
	if len(remaining) == 0 {
		delete(t.byCanonicalCWD, canonicalKey)
	} else {
		st.entries = remaining
	}
	return true
}

// ForgetSession 在会话删除时移除其各工作区消费水位记录，防止长期运行内存泄漏。
func (t *WorkspaceDirtyTracker) ForgetSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if t == nil || sid == "" || len(t.byCanonicalCWD) == 0 {
		return
	}
	for _, st := range t.byCanonicalCWD {
		if st != nil && st.sessionAcked != nil {
			delete(st.sessionAcked, sid)
		}
	}
}

// Clear 清除指定规范化工作区的全部待同步脏路径记录。
func (t *WorkspaceDirtyTracker) Clear(cwd string) {
	if t == nil || len(t.byCanonicalCWD) == 0 {
		return
	}
	key := CanonicalDirtyCWD(cwd)
	if key == "" {
		return
	}
	delete(t.byCanonicalCWD, key)
}

// ClearAll 清空所有工作区的脏路径记录。
func (t *WorkspaceDirtyTracker) ClearAll() {
	if t == nil || len(t.byCanonicalCWD) == 0 {
		return
	}
	clear(t.byCanonicalCWD)
}

// Len 返回当前存在待同步脏路径的规范化工作区数量。
func (t *WorkspaceDirtyTracker) Len() int {
	if t == nil {
		return 0
	}
	return len(t.byCanonicalCWD)
}
