// session_collections.go 集中管理主线程会话摘要、正式与草稿视图、导航历史的写入。
// 核心入口为 ReplaceSessionList、InsertSessionSummary、PatchSessionSummary、RemoveSessionSummaries、
// SessionListRevision、AttachSessionView、EnsureSessionView、DetachSessionView 与 DiscardNewSessionView。
package state

import (
	"strings"

	"plume/internal/core/session"
)

func cloneSummary(s session.Summary) session.Summary {
	if s.Stop != nil {
		cp := *s.Stop
		s.Stop = &cp
	}
	if s.SpawnedFromMeta != nil {
		cp := *s.SpawnedFromMeta
		s.SpawnedFromMeta = &cp
	}
	return s
}

// sessionIndexByID 按真实会话 ID 返回主线程摘要列表中的下标；空白 ID 或未命中返回 -1。
func (a *App) sessionIndexByID(id string) int {
	if a == nil || strings.TrimSpace(id) == "" {
		return -1
	}
	for i := range a.Sessions {
		if a.Sessions[i].ID == id {
			return i
		}
	}
	return -1
}

// ReplaceSessionList 在主线程接管权威查询返回的完整会话摘要列表并递增列表修订号。
// 仅允许启动首次加载与 ReloadSessions 成功回包调用；空结果清空列表，调用方交接后不得再修改原切片。
func (a *App) ReplaceSessionList(list []session.Summary) {
	if a == nil {
		return
	}
	if len(list) == 0 {
		a.Sessions = nil
	} else {
		a.Sessions = list
	}
	a.sessionListRevision++
}

// InsertSessionSummary 在主线程按指定下标插入带非空真实 ID 的新会话摘要并递增列表修订号。
// 空白 ID、越界下标 [0, len(Sessions)] 外或同 ID 已存在时拒绝修改并返回 false，不推进修订号。
func (a *App) InsertSessionSummary(sum session.Summary, index int) bool {
	if a == nil || strings.TrimSpace(sum.ID) == "" {
		return false
	}
	if index < 0 || index > len(a.Sessions) {
		return false
	}
	if a.sessionIndexByID(sum.ID) >= 0 {
		return false
	}
	cloned := cloneSummary(sum)
	a.Sessions = append(a.Sessions, session.Summary{})
	copy(a.Sessions[index+1:], a.Sessions[index:])
	a.Sessions[index] = cloned
	a.sessionListRevision++
	return true
}

// PatchSessionSummary 在主线程按 ID 对命中会话摘要的独立副本同步执行局部补丁并提交，成功时递增列表修订号。
// 空白 ID、目标缺失、回调为空或回调篡改 ID 均拒绝提交并返回 false；前后均深拷贝嵌套指针字段以隔绝别名泄漏。
func (a *App) PatchSessionSummary(id string, change func(*session.Summary)) bool {
	if a == nil || strings.TrimSpace(id) == "" || change == nil {
		return false
	}
	idx := a.sessionIndexByID(id)
	if idx < 0 {
		return false
	}
	draft := cloneSummary(a.Sessions[idx])
	change(&draft)
	if draft.ID != id {
		return false
	}
	// 因为回调可能保留副本内的 Stop/SpawnedFromMeta 指针或写入外部指针，所以提交时再次深拷贝以彻底隔离内部状态。
	a.Sessions[idx] = cloneSummary(draft)
	a.sessionListRevision++
	return true
}

// RemoveSessionSummaries 在主线程按 removed 中值为 true 的会话 ID 稳定过滤摘要列表。
// 保留剩余行顺序并清零尾部槽位避免引用泄漏；仅当实际移除了至少一行时递增列表修订号。
func (a *App) RemoveSessionSummaries(removed map[string]bool) {
	if a == nil || len(removed) == 0 || len(a.Sessions) == 0 {
		return
	}
	kept := 0
	for _, item := range a.Sessions {
		if removed[item.ID] {
			continue
		}
		a.Sessions[kept] = item
		kept++
	}
	if kept == len(a.Sessions) {
		return
	}
	// 清零缩容后的尾部元素，避免底层数组残留已删摘要的字符串与嵌套指针引用。
	clear(a.Sessions[kept:])
	a.Sessions = a.Sessions[:kept]
	a.sessionListRevision++
}

// SessionListRevision 返回主线程会话摘要列表的单调修订号，供异步重读快照复核。
func (a *App) SessionListRevision() uint64 {
	if a == nil {
		return 0
	}
	return a.sessionListRevision
}

// CanAttachSessionView 在草稿提交待发队列前检查归属，防止写入已被其他视图接管的会话。
func (a *App) CanAttachSessionView(id string, view *SessionView) bool {
	if a == nil || strings.TrimSpace(id) == "" || view == nil || view.Disposed || a.SessionList.PendingDeletes[id] {
		return false
	}
	if view.Id != "" && view.Id != id {
		return false
	}
	existing := a.Views[id]
	return existing == nil || existing == view
}

// AttachSessionView 在主线程登记唯一存活视图，同一实例重复登记保持幂等。
func (a *App) AttachSessionView(id string, view *SessionView) bool {
	if !a.CanAttachSessionView(id, view) {
		return false
	}
	if a.Views == nil {
		a.Views = make(map[string]*SessionView)
	}
	view.Id = id
	a.Views[id] = view
	return true
}

// EnsureSessionView 在主线程按真实会话 ID 获取或按需创建并登记唯一存活的 SessionView。
// 空白 ID 或命中已释放实例时拒绝复用并返回 (nil, false)；命中活实例返回 (view, false)；新建登记成功返回 (view, true)。
func (a *App) EnsureSessionView(id string) (view *SessionView, created bool) {
	if a == nil || strings.TrimSpace(id) == "" || a.SessionList.PendingDeletes[id] {
		return nil, false
	}
	if existing := a.Views[id]; existing != nil {
		if existing.Disposed {
			return nil, false
		}
		return existing, false
	}
	fresh := newSessionView()
	if !a.AttachSessionView(id, fresh) {
		return nil, false
	}
	return fresh, true
}

// DetachSessionView 仅在主线程 Views[id] 仍严格等于 expected 时摘除该登记项，防止过期回调误删新实例。
func (a *App) DetachSessionView(id string, expected *SessionView) bool {
	if a == nil || strings.TrimSpace(id) == "" || expected == nil || a.Views == nil {
		return false
	}
	if a.Views[id] != expected {
		return false
	}
	delete(a.Views, id)
	return true
}

// DiscardNewSessionView 在主线程处置本次新建但未被业务受理的会话视图，并按实例摘除登记项。
// view 为 nil 时直接返回；a 为 nil 时仍先置位 Disposed 再由 DetachSessionView 安全短路，不删库也不发布关闭事件。
func (a *App) DiscardNewSessionView(id string, view *SessionView) {
	if view == nil {
		return
	}
	view.Disposed = true
	a.DetachSessionView(id, view)
}

func newSessionView() *SessionView {
	return &SessionView{
		GroupExpanded:      map[string]bool{},
		TranscriptViewport: TranscriptViewport{QnavHovered: -1},
	}
}

// CreateDraftView 仅在空槽创建首轮草稿，拒绝覆盖尚未转正的视图。
func (a *App) CreateDraftView() *SessionView {
	if a.Draft != nil {
		return nil
	}
	a.Draft = newSessionView()
	return a.Draft
}

// DetachDraftView 按实例摘除，转正和拒启回滚均不得清掉后来创建的草稿。
func (a *App) DetachDraftView(expected *SessionView) bool {
	if expected == nil || a.Draft != expected {
		return false
	}
	a.Draft = nil
	return true
}

// DiscardDraftView 先摘除再释放，释放回调中新建的草稿仍归新会话所有。
func (a *App) DiscardDraftView(dispose func(*SessionView)) bool {
	view := a.Draft
	if !a.DetachDraftView(view) {
		return false
	}
	if dispose != nil {
		dispose(view)
	} else {
		view.Disposed = true
	}
	return true
}

// PushHistory 从当前游标另开分支时丢弃前进记录。空 ID 对应新对话。
func (a *App) PushHistory(id string) {
	end := min(max(a.HistoryIdx+1, 0), len(a.History))
	if end > 0 && a.History[end-1] == id {
		return
	}
	a.History = append(a.History[:end], id)
	a.HistoryIdx = end
}

// ReplaceCurrentHistory 仅在当前槽仍属于预期会话时替换，供草稿转正和归档使用。
func (a *App) ReplaceCurrentHistory(expected, id string) {
	if a.HistoryIdx >= 0 && a.HistoryIdx < len(a.History) && a.History[a.HistoryIdx] == expected {
		a.History[a.HistoryIdx] = id
	}
}

func (a *App) historyStepTarget(delta int) (int, bool) {
	if delta == 0 {
		return 0, false
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	for i := a.HistoryIdx + step; i >= 0 && i < len(a.History); i += step {
		id := a.History[i]
		if id == "" {
			return i, true
		}
		if _, exists := a.FindSession(id); exists && !a.SessionList.PendingDeletes[id] {
			return i, true
		}
	}
	return 0, false
}

// CanStepHistory 让导航按钮与实际跳转遵守同一条可达规则。
func (a *App) CanStepHistory(delta int) bool {
	_, ok := a.historyStepTarget(delta)
	return ok
}

// StepHistory 沿指定方向前进一个有效位置，找不到目标时保持原游标。
func (a *App) StepHistory(delta int) (string, bool) {
	next, ok := a.historyStepTarget(delta)
	if !ok {
		return "", false
	}
	a.HistoryIdx = next
	return a.History[next], true
}

// RemoveHistorySessions 删除失效记录、合并相邻重复项，并将游标映射到仍存活的最近位置。
func (a *App) RemoveHistorySessions(removed map[string]bool) {
	cleaned := make([]string, 0, len(a.History))
	index := 0
	for i, id := range a.History {
		if removed[id] {
			continue
		}
		if len(cleaned) == 0 || cleaned[len(cleaned)-1] != id {
			cleaned = append(cleaned, id)
		}
		if i <= a.HistoryIdx {
			index = len(cleaned) - 1
		}
	}
	if len(cleaned) == 0 {
		cleaned = []string{""}
	}
	a.History = cleaned
	a.HistoryIdx = index
}
