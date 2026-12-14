// state.go 维护侧边聊天多标签绑定、阅读水位、交办记录与净文件改动追踪的纯内存数据结构与 KV 快照编解码。
package sidechat

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// tabBinding 描述单个侧聊标签与父会话、侧聊子会话的绑定关系。
type tabBinding struct {
	TabID     string `json:"tabId"`
	ParentID  string `json:"parentId"`
	SideID    string `json:"sideId,omitempty"`
	Title     string `json:"title,omitempty"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// persistedBindings 是写入插件 KV（key="bindings"）的绑定快照载荷。
type persistedBindings struct {
	Order        []string              `json:"order,omitempty"`
	Items        map[string]tabBinding `json:"items,omitempty"`
	ActiveParent map[string]string     `json:"activeByParent,omitempty"`
}

// pendingClosePrompt 记录等待用户确认关闭的非空侧聊标签上下文。
type pendingClosePrompt struct {
	ParentID string
	TabID    string
	SideID   string
	Title    string
}

// pendingQuote 记录划选提问产生、等待 V09 面板写入宿主 DraftQuote 的结构化引文。
type pendingQuote struct {
	QuoteID   string `json:"quoteId"`
	SessionID string `json:"sessionId"`
	Quote     string `json:"quote"`
	FromLabel string `json:"fromLabel"`
}

// dispatchRecord 记录单次 dispatch_task（直排或确认卡）的生命周期状态与目标回执。
type dispatchRecord struct {
	CallID           string `json:"callId,omitempty"`
	TaskID           string `json:"taskId"`
	QueueItemID      string `json:"queueItemId,omitempty"`
	ParentID         string `json:"parentId"`
	ChildID          string `json:"childId"`
	Title            string `json:"title"`
	Instruction      string `json:"instruction"`
	Mode             string `json:"mode"` // "direct" | "card"
	Status           string `json:"status"`
	Destination      string `json:"destination,omitempty"`
	TargetSessionID  string `json:"targetSessionId,omitempty"`
	TargetTitle      string `json:"targetTitle,omitempty"`
	ErrorText        string `json:"errorText,omitempty"`
	Dismissed        bool   `json:"dismissed,omitempty"`
	LedgerRegistered bool   `json:"ledgerRegistered,omitempty"`
	CreatedAt        int64  `json:"createdAt,omitempty"`
	UpdatedAt        int64  `json:"updatedAt,omitempty"`
}

type bindingStore struct {
	order          []string
	items          map[string]tabBinding
	closed         map[string]bool
	activeByParent map[string]string
	unreadBySide   map[string]bool
	tabSeq         uint64
}

func newBindingStore() *bindingStore {
	return &bindingStore{
		items:          make(map[string]tabBinding),
		closed:         make(map[string]bool),
		activeByParent: make(map[string]string),
		unreadBySide:   make(map[string]bool),
	}
}

func (b *bindingStore) nextTabID(parentID string) string {
	b.tabSeq++
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		pid = "root"
	}
	return fmt.Sprintf("sc-%s-%d", pid, b.tabSeq)
}

func (b *bindingStore) snapshot() persistedBindings {
	order := append([]string(nil), b.order...)
	items := make(map[string]tabBinding, len(b.items))
	for k, v := range b.items {
		items[k] = v
	}
	active := make(map[string]string, len(b.activeByParent))
	for k, v := range b.activeByParent {
		active[k] = v
	}
	return persistedBindings{
		Order:        order,
		Items:        items,
		ActiveParent: active,
	}
}

func (b *bindingStore) restore(snap persistedBindings) {
	b.order = nil
	b.items = make(map[string]tabBinding, len(snap.Items))
	b.activeByParent = make(map[string]string, len(snap.ActiveParent))
	seen := make(map[string]bool, len(snap.Items))
	addEntry := func(tid string, ent tabBinding) {
		tid = strings.TrimSpace(tid)
		ent.ParentID = strings.TrimSpace(ent.ParentID)
		ent.SideID = strings.TrimSpace(ent.SideID)
		if tid == "" || ent.ParentID == "" || seen[tid] {
			return
		}
		ent.TabID = tid
		seen[tid] = true
		b.items[tid] = ent
		b.order = append(b.order, tid)
	}
	for _, tid := range snap.Order {
		if ent, ok := snap.Items[tid]; ok {
			addEntry(tid, ent)
		}
	}
	extra := make([]string, 0, len(snap.Items))
	for tid := range snap.Items {
		if !seen[tid] {
			extra = append(extra, tid)
		}
	}
	sort.Strings(extra)
	for _, tid := range extra {
		addEntry(tid, snap.Items[tid])
	}
	for pid, tid := range snap.ActiveParent {
		pid = strings.TrimSpace(pid)
		tid = strings.TrimSpace(tid)
		if ent, ok := b.items[tid]; ok && ent.ParentID == pid {
			b.activeByParent[pid] = tid
		}
	}
	b.tabSeq = uint64(len(b.order))
}

func (b *bindingStore) bind(ent tabBinding) (tabBinding, bool) {
	tid := strings.TrimSpace(ent.TabID)
	pid := strings.TrimSpace(ent.ParentID)
	if tid == "" || pid == "" || b.closed[tid] {
		return tabBinding{}, false
	}
	ent.TabID = tid
	ent.ParentID = pid
	ent.SideID = strings.TrimSpace(ent.SideID)
	ent.Title = strings.TrimSpace(ent.Title)
	if _, existed := b.items[tid]; !existed {
		b.order = append(b.order, tid)
	}
	b.items[tid] = ent
	return ent, true
}

func (b *bindingStore) get(tabID string) (tabBinding, bool) {
	ent, ok := b.items[strings.TrimSpace(tabID)]
	return ent, ok
}

func (b *bindingStore) tabsForParent(parentID string) []tabBinding {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return nil
	}
	var out []tabBinding
	for _, tid := range b.order {
		if ent, ok := b.items[tid]; ok && ent.ParentID == pid {
			out = append(out, ent)
		}
	}
	return out
}

func (b *bindingStore) tabForSide(sideID string) (tabBinding, bool) {
	sid := strings.TrimSpace(sideID)
	if sid == "" {
		return tabBinding{}, false
	}
	for _, tid := range b.order {
		if ent, ok := b.items[tid]; ok && ent.SideID == sid {
			return ent, true
		}
	}
	return tabBinding{}, false
}

func (b *bindingStore) activeTab(parentID string) (tabBinding, bool) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return tabBinding{}, false
	}
	if tid := b.activeByParent[pid]; tid != "" {
		if ent, ok := b.items[tid]; ok && ent.ParentID == pid {
			return ent, true
		}
	}
	tabs := b.tabsForParent(pid)
	if len(tabs) == 0 {
		return tabBinding{}, false
	}
	b.activeByParent[pid] = tabs[0].TabID
	return tabs[0], true
}

func (b *bindingStore) setActiveTab(parentID, tabID string) (tabBinding, bool) {
	pid := strings.TrimSpace(parentID)
	tid := strings.TrimSpace(tabID)
	ent, ok := b.items[tid]
	if !ok || (pid != "" && ent.ParentID != pid) {
		return tabBinding{}, false
	}
	b.activeByParent[ent.ParentID] = ent.TabID
	if ent.SideID != "" {
		delete(b.unreadBySide, ent.SideID)
	}
	return ent, true
}

func (b *bindingStore) closeTab(tabID string) (tabBinding, bool) {
	tid := strings.TrimSpace(tabID)
	if tid == "" {
		return tabBinding{}, false
	}
	b.closed[tid] = true
	prev, existed := b.items[tid]
	if !existed {
		return tabBinding{}, false
	}
	delete(b.items, tid)
	b.removeOrder(tid)
	if prev.SideID != "" {
		delete(b.unreadBySide, prev.SideID)
	}
	if b.activeByParent[prev.ParentID] == tid {
		remaining := b.tabsForParent(prev.ParentID)
		if len(remaining) > 0 {
			b.activeByParent[prev.ParentID] = remaining[len(remaining)-1].TabID
		} else {
			delete(b.activeByParent, prev.ParentID)
		}
	}
	return prev, true
}

func (b *bindingStore) forgetSession(sessionID string) (affectedParents []string, removed []tabBinding) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, nil
	}
	delete(b.unreadBySide, sid)
	parentSet := make(map[string]bool)
	kept := b.order[:0]
	for _, tid := range b.order {
		ent, ok := b.items[tid]
		if !ok {
			continue
		}
		if ent.ParentID == sid || ent.SideID == sid {
			delete(b.items, tid)
			if ent.SideID != "" {
				delete(b.unreadBySide, ent.SideID)
			}
			parentSet[ent.ParentID] = true
			removed = append(removed, ent)
			continue
		}
		kept = append(kept, tid)
	}
	b.order = kept
	delete(b.activeByParent, sid)
	for pid := range parentSet {
		if cur := b.activeByParent[pid]; cur != "" {
			if _, still := b.items[cur]; !still {
				tabs := b.tabsForParent(pid)
				if len(tabs) > 0 {
					b.activeByParent[pid] = tabs[len(tabs)-1].TabID
				} else {
					delete(b.activeByParent, pid)
				}
			}
		}
		affectedParents = append(affectedParents, pid)
	}
	sort.Strings(affectedParents)
	return affectedParents, removed
}

func (b *bindingStore) updateSideTitle(sideID, title string) (string, bool) {
	sid := strings.TrimSpace(sideID)
	title = strings.TrimSpace(title)
	if sid == "" || title == "" {
		return "", false
	}
	for _, tid := range b.order {
		ent, ok := b.items[tid]
		if ok && ent.SideID == sid {
			if ent.Title == title {
				return ent.ParentID, false
			}
			ent.Title = title
			b.items[tid] = ent
			return ent.ParentID, true
		}
	}
	return "", false
}

func (b *bindingStore) tabIndexFor(parentID, tabID, sideID string) int {
	tabs := b.tabsForParent(parentID)
	for i, ent := range tabs {
		if (tabID != "" && ent.TabID == tabID) || (sideID != "" && ent.SideID == sideID) {
			return i + 1
		}
	}
	return 1
}

// keepOnly 按当前存活会话映射对账清理父会话或侧聊子会话已失效的孤儿绑定。
func (b *bindingStore) keepOnly(live map[string]sessionMeta, ownerID string) int {
	pruned := 0
	kept := b.order[:0]
	for _, tid := range b.order {
		ent, ok := b.items[tid]
		if !ok {
			continue
		}
		_, parentAlive := live[ent.ParentID]
		sideValid := ent.SideID == ""
		if ent.SideID != "" {
			if sm, ok := live[ent.SideID]; ok && sm.isSideChatChild(ownerID) && sm.resolvedParentID() == ent.ParentID {
				sideValid = true
			}
		}
		if !parentAlive || !sideValid {
			delete(b.items, tid)
			if ent.SideID != "" {
				delete(b.unreadBySide, ent.SideID)
			}
			pruned++
			continue
		}
		kept = append(kept, tid)
	}
	b.order = kept
	for pid, tid := range b.activeByParent {
		if _, still := b.items[tid]; !still {
			tabs := b.tabsForParent(pid)
			if len(tabs) > 0 {
				b.activeByParent[pid] = tabs[len(tabs)-1].TabID
			} else {
				delete(b.activeByParent, pid)
			}
		}
	}
	return pruned
}

func (b *bindingStore) removeOrder(tabID string) {
	for i, id := range b.order {
		if id == tabID {
			b.order = append(b.order[:i], b.order[i+1:]...)
			return
		}
	}
}

type parentNotifiedState struct {
	BySide     map[string]sideChangeState
	ForceAlert bool
	ForcePaths []string
}

type changeTracker struct {
	notified map[string]*parentNotifiedState
}

func newChangeTracker() *changeTracker {
	return &changeTracker{notified: make(map[string]*parentNotifiedState)}
}

// onSideTruncated 在侧聊子会话被撤回或编辑截断时显式标记，确保主会话下轮收到文件重读提醒。
func (t *changeTracker) onSideTruncated(parentID, sideID string) {
	if t == nil {
		return
	}
	pid := strings.TrimSpace(parentID)
	sid := strings.TrimSpace(sideID)
	if pid == "" || sid == "" {
		return
	}
	st := t.notified[pid]
	if st == nil {
		return
	}
	if prev, ok := st.BySide[sid]; ok && len(prev.Paths) > 0 {
		st.ForceAlert = true
		st.ForcePaths = mergeUniqueStrings(st.ForcePaths, prev.Paths)
	}
}

func (t *changeTracker) forgetSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	delete(t.notified, sid)
	for _, st := range t.notified {
		if st != nil {
			delete(st.BySide, sid)
		}
	}
}

func (t *changeTracker) buildNotice(parentID string, current map[string]sideChangeState) string {
	st := t.notified[parentID]
	if st == nil {
		st = &parentNotifiedState{BySide: make(map[string]sideChangeState)}
		t.notified[parentID] = st
	}
	var newPaths []string
	var revertedPaths []string
	rewound := st.ForceAlert
	if len(st.ForcePaths) > 0 {
		revertedPaths = mergeUniqueStrings(revertedPaths, st.ForcePaths)
	}

	for sideID, cur := range current {
		prev, existed := st.BySide[sideID]
		if !existed {
			if len(cur.Paths) > 0 {
				newPaths = mergeUniqueStrings(newPaths, cur.Paths)
			}
			continue
		}
		if cur.Sig == prev.Sig {
			continue
		}
		if cur.MaxSeq < prev.MaxSeq || hasMissingPath(prev.Paths, cur.Paths) {
			rewound = true
			revertedPaths = mergeUniqueStrings(revertedPaths, prev.Paths)
			newPaths = mergeUniqueStrings(newPaths, cur.Paths)
		} else if len(cur.Paths) > 0 {
			newPaths = mergeUniqueStrings(newPaths, cur.Paths)
		}
	}
	for sideID, prev := range st.BySide {
		if _, alive := current[sideID]; !alive && len(prev.Paths) > 0 {
			rewound = true
			revertedPaths = mergeUniqueStrings(revertedPaths, prev.Paths)
		}
	}

	st.BySide = current
	st.ForceAlert = false
	st.ForcePaths = nil
	if len(newPaths) == 0 && !rewound {
		return ""
	}
	return formatSideChatChangesBlock(newPaths, revertedPaths, rewound)
}

func formatSideChatChangesBlock(newPaths, revertedPaths []string, rewound bool) string {
	var b strings.Builder
	b.WriteString("<side-chat-changes>\n")
	if rewound {
		b.WriteString("A side-chat conversation whose file edits were previously reported has been reverted or truncated. Re-read affected files from disk before assuming their current state.\n")
		if len(revertedPaths) > 0 {
			b.WriteString("Previously reported files to re-verify:\n")
			for _, p := range revertedPaths {
				b.WriteString("- " + p + "\n")
			}
		}
	}
	if len(newPaths) > 0 {
		b.WriteString("A side-chat conversation modified these workspace files. Re-read them before making further edits:\n")
		for _, p := range newPaths {
			b.WriteString("- " + p + "\n")
		}
	}
	b.WriteString("</side-chat-changes>")
	return b.String()
}

func hasMissingPath(prev, cur []string) bool {
	if len(prev) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(cur))
	for _, p := range cur {
		set[p] = struct{}{}
	}
	for _, p := range prev {
		if _, ok := set[p]; !ok {
			return true
		}
	}
	return false
}

func mergeUniqueStrings(a, b []string) []string {
	set := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, src := range [][]string{a, b} {
		for _, s := range src {
			if s == "" {
				continue
			}
			if _, ok := set[s]; !ok {
				set[s] = struct{}{}
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

func newRandomID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}
