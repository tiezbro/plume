// panel_contract_test.go 验证 PanelOwnerKey、PanelTabRef、PanelLeafSnapshot 与 LeafPanel 轻量契约行为。
package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestPanelOwnerKeyMapAndMethods(t *testing.T) {
	draft := PanelOwnerKey{
		WindowID:  "  win-main \t",
		PaneID:    "\npane-1 ",
		SessionID: "   ",
	}
	if !draft.IsDraft() {
		t.Fatal("空白 SessionID 应判定为草稿态")
	}

	norm := draft.Normalized()
	if norm.WindowID != "win-main" || norm.PaneID != "pane-1" || norm.SessionID != "" {
		t.Fatalf("Normalized() = %+v，期望 trim 后的字段值", norm)
	}
	if draft.WindowID != "  win-main \t" || draft.PaneID != "\npane-1 " || draft.SessionID != "   " {
		t.Fatalf("Normalized() 不应修改原值: %+v", draft)
	}

	adopted := norm.WithSession("sess-42")
	if adopted.IsDraft() {
		t.Fatal("WithSession 绑定非空会话后不应为草稿态")
	}
	if !norm.IsDraft() {
		t.Fatal("WithSession 不应修改原归属键")
	}
	if adopted.WindowID != "win-main" || adopted.PaneID != "pane-1" || adopted.SessionID != "sess-42" {
		t.Fatalf("WithSession() = %+v", adopted)
	}

	detached := adopted.WithWindow("panel-win-2")
	if detached.WindowID != "panel-win-2" || detached.PaneID != "pane-1" || detached.SessionID != "sess-42" {
		t.Fatalf("WithWindow() = %+v", detached)
	}
	if adopted.WindowID != "win-main" {
		t.Fatal("WithWindow 不应修改原归属键")
	}

	movedPane := detached.WithPane("pane-2")
	if movedPane.WindowID != "panel-win-2" || movedPane.PaneID != "pane-2" || movedPane.SessionID != "sess-42" {
		t.Fatalf("WithPane() = %+v", movedPane)
	}
	if detached.PaneID != "pane-1" {
		t.Fatal("WithPane 不应修改原归属键")
	}

	if got, want := norm.String(), "win-main|pane-1|"; got != want {
		t.Fatalf("draft.String() = %q，期望 %q", got, want)
	}
	if got, want := movedPane.String(), "panel-win-2|pane-2|sess-42"; got != want {
		t.Fatalf("movedPane.String() = %q，期望 %q", got, want)
	}

	owners := map[PanelOwnerKey]string{
		norm:      "draft-slot",
		adopted:   "main-slot",
		detached:  "popout-slot",
		movedPane: "pane2-slot",
	}
	if len(owners) != 4 {
		t.Fatalf("不同归属键作为 map key 应独立存储，实际 len=%d", len(owners))
	}
	sameAsAdopted := PanelOwnerKey{WindowID: "win-main", PaneID: "pane-1", SessionID: "sess-42"}
	if owners[sameAsAdopted] != "main-slot" {
		t.Fatalf("等价 PanelOwnerKey 应命中同一 map 槽位，got=%q", owners[sameAsAdopted])
	}
}

func TestPanelTabRefValidAndImmutableCopies(t *testing.T) {
	cases := []struct {
		name string
		ref  PanelTabRef
		want bool
	}{
		{name: "zero", ref: PanelTabRef{}, want: false},
		{name: "negative_id", ref: PanelTabRef{ID: -1, Kind: "terminal"}, want: false},
		{name: "zero_id", ref: PanelTabRef{ID: 0, Kind: "files"}, want: false},
		{name: "empty_kind", ref: PanelTabRef{ID: 1, Kind: ""}, want: false},
		{name: "blank_kind", ref: PanelTabRef{ID: 2, Kind: " \t\n "}, want: false},
		{name: "valid_minimal", ref: PanelTabRef{ID: 3, Kind: "git"}, want: true},
		{
			name: "valid_with_owner_and_key",
			ref: PanelTabRef{
				ID:    4,
				Kind:  "preview",
				Owner: PanelOwnerKey{WindowID: "main", PaneID: "p1", SessionID: "s1"},
				Key:   "file:/repo/README.md",
			},
			want: true,
		},
	}
	for _, tc := range cases {
		if got := tc.ref.Valid(); got != tc.want {
			t.Errorf("case %s: Valid() = %v，期望 %v", tc.name, got, tc.want)
		}
	}

	origOwner := PanelOwnerKey{WindowID: "main", PaneID: "p1"}
	orig := PanelTabRef{
		ID:    7,
		Kind:  "terminal",
		Owner: origOwner,
		Key:   "term-1",
	}

	newOwner := PanelOwnerKey{WindowID: "popout-1", PaneID: "p2", SessionID: "s9"}
	withOwner := orig.WithOwner(newOwner)
	if withOwner.Owner != newOwner || withOwner.ID != 7 || withOwner.Kind != "terminal" || withOwner.Key != "term-1" {
		t.Fatalf("WithOwner() = %+v", withOwner)
	}
	if orig.Owner != origOwner {
		t.Fatalf("WithOwner 不应修改原 PanelTabRef: %+v", orig)
	}

	withWin := orig.WithWindow("popout-2")
	if withWin.Owner != (PanelOwnerKey{WindowID: "popout-2", PaneID: "p1"}) {
		t.Fatalf("WithWindow() owner = %+v", withWin.Owner)
	}
	if orig.Owner != origOwner {
		t.Fatalf("WithWindow 不应修改原 PanelTabRef: %+v", orig)
	}

	withSess := orig.WithSession("sess-adopted")
	if withSess.Owner != (PanelOwnerKey{WindowID: "main", PaneID: "p1", SessionID: "sess-adopted"}) {
		t.Fatalf("WithSession() owner = %+v", withSess.Owner)
	}
	if orig.Owner != origOwner {
		t.Fatalf("WithSession 不应修改原 PanelTabRef: %+v", orig)
	}
}

type stubLeafPayload struct {
	Path       string `json:"path"`
	ScrollLine int    `json:"scrollLine"`
}

type stubLeafEntry struct {
	ref     PanelTabRef
	title   string
	payload stubLeafPayload
	visible bool
}

type stubLeafPanel struct {
	entries  map[int]*stubLeafEntry
	disposed []int
}

var _ LeafPanel = (*stubLeafPanel)(nil)

func newStubLeafPanel() *stubLeafPanel {
	return &stubLeafPanel{entries: map[int]*stubLeafEntry{}}
}

func (p *stubLeafPanel) Restore(ref PanelTabRef, version int, blob json.RawMessage) error {
	if !ref.Valid() {
		return errors.New("invalid tab ref")
	}
	if version != PanelRestoreVersionV1 {
		return fmt.Errorf("unsupported restore version: %d", version)
	}
	var payload stubLeafPayload
	if len(blob) > 0 {
		if err := json.Unmarshal(blob, &payload); err != nil {
			return err
		}
	}
	p.entries[ref.ID] = &stubLeafEntry{
		ref:     ref,
		title:   fmt.Sprintf("%s:%s", ref.Kind, payload.Path),
		payload: payload,
	}
	return nil
}

func (p *stubLeafPanel) Snapshot(tabID int) (PanelLeafSnapshot, bool) {
	entry, ok := p.entries[tabID]
	if !ok {
		return PanelLeafSnapshot{}, false
	}
	raw, err := json.Marshal(entry.payload)
	if err != nil {
		return PanelLeafSnapshot{}, false
	}
	return PanelLeafSnapshot{
		Title:          entry.title,
		RestoreVersion: PanelRestoreVersionV1,
		RestoreBlob:    raw,
	}, true
}

func (p *stubLeafPanel) SetVisible(tabID int, visible bool) {
	if entry, ok := p.entries[tabID]; ok {
		entry.visible = visible
	}
}

func (p *stubLeafPanel) Dispose(tabID int) {
	delete(p.entries, tabID)
	p.disposed = append(p.disposed, tabID)
}

func TestLeafPanelContractAndSnapshotJSONRoundTrip(t *testing.T) {
	if PanelRestoreVersionV1 != 1 {
		t.Fatalf("PanelRestoreVersionV1 = %d，期望 1", PanelRestoreVersionV1)
	}

	leaf := newStubLeafPanel()
	ref := PanelTabRef{
		ID:    11,
		Kind:  "files",
		Owner: PanelOwnerKey{WindowID: "main", PaneID: "p1", SessionID: "s1"},
		Key:   "tree-root",
	}

	if err := leaf.Restore(PanelTabRef{}, PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("无效 PanelTabRef 应被 Restore 拒绝")
	}
	if err := leaf.Restore(ref, PanelRestoreVersionV1+1, nil); err == nil {
		t.Fatal("未知 RestoreVersion 应被 Restore 拒绝")
	}

	initialBlob := json.RawMessage(`{"path":"internal/app/state/workflow","scrollLine":28}`)
	if err := leaf.Restore(ref, PanelRestoreVersionV1, initialBlob); err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}

	leaf.SetVisible(ref.ID, true)
	if !leaf.entries[ref.ID].visible {
		t.Fatal("SetVisible(true) 应将叶子标记为可见")
	}
	leaf.SetVisible(ref.ID, false)
	if leaf.entries[ref.ID].visible {
		t.Fatal("SetVisible(false) 应将叶子标记为不可见")
	}

	snap, ok := leaf.Snapshot(ref.ID)
	if !ok {
		t.Fatal("Snapshot 应返回已恢复标签的纯值快照")
	}
	if snap.RestoreVersion != PanelRestoreVersionV1 || snap.Title != "files:internal/app/state/workflow" {
		t.Fatalf("Snapshot 内容不符: %+v", snap)
	}

	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("PanelLeafSnapshot json.Marshal 失败: %v", err)
	}
	var decoded PanelLeafSnapshot
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("PanelLeafSnapshot json.Unmarshal 失败: %v", err)
	}
	if decoded.Title != snap.Title || decoded.RestoreVersion != PanelRestoreVersionV1 {
		t.Fatalf("JSON 往返元数据不符: got=%+v want=%+v", decoded, snap)
	}

	rebuilt := newStubLeafPanel()
	if err := rebuilt.Restore(ref.WithWindow("panel-win-3"), decoded.RestoreVersion, decoded.RestoreBlob); err != nil {
		t.Fatalf("使用往返快照二次 Restore 失败: %v", err)
	}
	restoredEntry := rebuilt.entries[ref.ID]
	if restoredEntry == nil || restoredEntry.payload != (stubLeafPayload{Path: "internal/app/state/workflow", ScrollLine: 28}) {
		t.Fatalf("二次 Restore 载荷不符: %+v", restoredEntry)
	}
	if restoredEntry.ref.Owner.WindowID != "panel-win-3" {
		t.Fatalf("二次 Restore 应保留跨窗更新后的归属: %+v", restoredEntry.ref.Owner)
	}

	leaf.Dispose(ref.ID)
	if _, ok := leaf.Snapshot(ref.ID); ok {
		t.Fatal("Dispose 后 Snapshot 应返回 false")
	}
	if len(leaf.disposed) != 1 || leaf.disposed[0] != ref.ID {
		t.Fatalf("Dispose 应记录已释放 tabID，got=%v", leaf.disposed)
	}
}
