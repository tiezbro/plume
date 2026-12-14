// start_pane.go 暴露纯 L2 值类型的开始页通用摘要条目投影（StartPaneEntry）、确定性查询、
// 内容指纹与防旧代/旧修订动作触发，避免 L3 开始页直引 pkg/uischema。
package pluginsurface

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

// StartPaneEntry 是开始页从 start_pane_item 原生轻槽位解析出的纯 L2 值快照，
// 供 L3 开始页按通用 Kind 聚合至对应分区并执行路径/会话/槽位/动作路由。
type StartPaneEntry struct {
	Owner           string
	OwnerName       string
	Generation      string
	SurfaceID       string
	SessionID       string
	DocumentID      string
	Revision        uint64
	ID              string
	Kind            string
	Title           string
	Subtitle        string
	Badge           string
	Icon            string
	Tone            SessionMarkTone
	TargetSlotID    string
	TargetPath      string
	TargetSessionID string
	ActionID        string
	Order           int
	UpdatedAt       int64
}

// StartPaneItems 返回指定会话作用域下可见的全部 start_pane_item 纯 L2 条目快照，
// 按 Order 升序、UpdatedAt 降序、Owner 升序、ID 升序、DocumentID 升序确定性排序。
// 全局条目（Surface 与条目均未绑定会话）在任意会话下均可见；绑定会话的条目仅在匹配 sessionID 时返回。
func (st *State) StartPaneItems(sessionID string) []StartPaneEntry {
	if st == nil {
		return nil
	}
	src := st.bySlot[uischema.SlotStartPaneItem]
	if len(src) == 0 {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	out := make([]StartPaneEntry, 0, len(src))
	for _, surf := range src {
		if surf.Document.Disabled || surf.Document.StartPaneItem == nil {
			continue
		}
		item := surf.Document.StartPaneItem
		scopeSID := strings.TrimSpace(surf.SessionID)
		itemSID := strings.TrimSpace(item.SessionID)
		if scopeSID != "" {
			if sid == "" || scopeSID != sid {
				continue
			}
		} else if itemSID != "" && (sid == "" || itemSID != sid) {
			// 当 Surface 未携带 SessionID 而条目自身绑定会话时，空会话或其他会话均不得看到该条目，避免跨会话串显。
			continue
		}
		out = append(out, StartPaneEntry{
			Owner:           surf.Owner,
			OwnerName:       surf.OwnerName,
			Generation:      surf.Generation,
			SurfaceID:       surf.SurfaceID,
			SessionID:       scopeSID,
			DocumentID:      surf.Document.ID,
			Revision:        surf.Revision,
			ID:              item.ID,
			Kind:            item.Kind,
			Title:           item.Title,
			Subtitle:        item.Subtitle,
			Badge:           item.Badge,
			Icon:            item.Icon,
			Tone:            mapSessionMarkTone(item.Tone),
			TargetSlotID:    item.TargetSlotID,
			TargetPath:      item.TargetPath,
			TargetSessionID: itemSID,
			ActionID:        item.ActionID,
			Order:           item.Order,
			UpdatedAt:       item.UpdatedAt,
		})
	}
	slices.SortStableFunc(out, compareStartPaneEntries)
	return out
}

func compareStartPaneEntries(a, b StartPaneEntry) int {
	return cmp.Or(
		cmp.Compare(a.Order, b.Order),
		cmp.Compare(b.UpdatedAt, a.UpdatedAt),
		cmp.Compare(a.Owner, b.Owner),
		cmp.Compare(a.SurfaceID, b.SurfaceID),
		cmp.Compare(a.ID, b.ID),
		cmp.Compare(a.DocumentID, b.DocumentID),
	)
}

// TriggerStartPaneItem 按渲染时刻的实例代际、表面标识、会话作用域与修订号校验目标 start_pane_item 快照，
// 通过宿主手势签发器获取一次性手势令牌，经 uischema.ValidateAction 校验后通过宿主回调派发给插件。
func (st *State) TriggerStartPaneItem(entry StartPaneEntry) error {
	if st == nil {
		return fmt.Errorf("plugin surface state is nil")
	}
	owner := strings.TrimSpace(entry.Owner)
	docID := strings.TrimSpace(entry.DocumentID)
	if docID == "" {
		docID = strings.TrimSpace(entry.ID)
	}
	if owner == "" || docID == "" {
		return fmt.Errorf("start pane entry owner and document id are required")
	}
	if strings.TrimSpace(entry.Generation) == "" {
		return fmt.Errorf("start pane surface %s/%s generation is empty", owner, docID)
	}
	if entry.Revision == 0 {
		return fmt.Errorf("start pane surface %s/%s revision must be positive", owner, docID)
	}

	wantSID := strings.TrimSpace(entry.SessionID)
	var (
		target      Surface
		found       bool
		genMismatch Surface
		hasGenDiff  bool
	)
	for _, surf := range st.bySlot[uischema.SlotStartPaneItem] {
		if surf.Owner != owner || surf.Document.ID != docID || surf.SurfaceID != entry.SurfaceID || strings.TrimSpace(surf.SessionID) != wantSID {
			continue
		}
		if surf.Generation != entry.Generation {
			if !hasGenDiff {
				genMismatch = surf
				hasGenDiff = true
			}
			continue
		}
		if surf.Revision != entry.Revision {
			return fmt.Errorf("start pane surface %s/%s revision mismatch: displayed=%d current=%d", owner, docID, entry.Revision, surf.Revision)
		}
		target = surf
		found = true
		break
	}
	if !found {
		if hasGenDiff {
			return fmt.Errorf("start pane surface %s/%s generation mismatch: displayed=%s current=%s", owner, docID, entry.Generation, genMismatch.Generation)
		}
		return fmt.Errorf("start pane surface %s/%s not found", owner, docID)
	}
	if target.Document.Disabled {
		return fmt.Errorf("start pane surface %s/%s is disabled", owner, docID)
	}

	actionID := strings.TrimSpace(entry.ActionID)
	if actionID == "" && target.Document.StartPaneItem != nil {
		actionID = strings.TrimSpace(target.Document.StartPaneItem.ActionID)
	}
	if actionID == "" {
		actionID = target.Document.ID
	}

	gestureToken, err := st.issueGestureToken(target, actionID)
	if err != nil {
		return err
	}
	ev := uischema.ActionEvent{
		DocumentID:   target.Document.ID,
		Slot:         target.Document.Slot,
		Revision:     target.Revision,
		ActionID:     actionID,
		Values:       map[string]json.RawMessage{},
		GestureToken: gestureToken,
	}
	if err := uischema.ValidateAction(target.Document, ev); err != nil {
		return err
	}
	if st.onAction != nil {
		return st.onAction(target.Owner, target.Generation, target.SurfaceID, target.SessionID, ev)
	}
	return nil
}

// StartPaneFingerprint 返回当前全部 start_pane_item 快照的确定性 FNV-64a 内容指纹，
// 供宿主在 SetSurfaces 更新后精确判定开始页摘要条目是否变化。
func (st *State) StartPaneFingerprint() uint64 {
	if st == nil {
		return 0
	}
	src := st.bySlot[uischema.SlotStartPaneItem]
	if len(src) == 0 {
		return 0
	}
	h := fnv.New64a()
	writeU64 := func(v uint64) {
		var b [8]byte
		for i := range b {
			b[i] = byte(v >> (i * 8))
		}
		_, _ = h.Write(b[:]) // hash.Hash.Write 永不返回错误
	}
	writeStr := func(s string) {
		writeU64(uint64(len(s)))
		_, _ = h.Write([]byte(s)) // hash.Hash.Write 永不返回错误
	}
	writeBool := func(v bool) {
		if v {
			_, _ = h.Write([]byte{1}) // hash.Hash.Write 永不返回错误
			return
		}
		_, _ = h.Write([]byte{0}) // hash.Hash.Write 永不返回错误
	}
	writeU64(uint64(len(src)))
	for _, surf := range src {
		doc := surf.Document
		writeStr(surf.Owner)
		writeStr(surf.Generation)
		writeStr(surf.SurfaceID)
		writeStr(surf.SessionID)
		writeU64(surf.Revision)
		writeStr(doc.ID)
		writeBool(doc.Disabled)
		if sp := doc.StartPaneItem; sp != nil {
			writeBool(true)
			writeStr(sp.ID)
			writeStr(sp.Kind)
			writeStr(sp.Title)
			writeStr(sp.Subtitle)
			writeStr(sp.Badge)
			writeStr(sp.Icon)
			writeStr(string(sp.Tone))
			writeStr(sp.TargetSlotID)
			writeStr(sp.TargetPath)
			writeStr(sp.SessionID)
			writeStr(sp.ActionID)
			writeU64(uint64(sp.Order))
			writeU64(uint64(sp.UpdatedAt))
		} else {
			writeBool(false)
		}
	}
	return h.Sum64()
}
