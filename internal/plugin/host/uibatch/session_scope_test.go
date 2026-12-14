package uibatch

import (
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestParseSessionScopeFromSurfaceID(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"", "", true},
		{"pi-settings", "", true},
		{"session:", "", false},
		{"session:abc", "", false},
		{"session::pi-ext-status", "", false},
		{"session:abc:", "", false},
		{"session:has space:pi-ext-status", "", false},
		{"session:sess-1:has space", "", false},
		{" session:sess-1:pi-ext-status", "", false},
		{"session:sess-1:pi-ext-status\n", "", false},
		{"session:sess-1:pi-ext-status", "sess-1", true},
		{"session:sess_2:pi-ext-widget:sub", "sess_2", true},
	}
	for _, tc := range cases {
		got, ok := ParseSessionScopeFromSurfaceID(tc.in)
		if got != tc.want || ok != tc.wantOK {
			t.Fatalf("ParseSessionScopeFromSurfaceID(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestUIBatchSessionIsolationClearTombstoneAndQuota(t *testing.T) {
	var snapshots [][]PublishedDocument
	b := NewUIBatch(UIBatchConfig{
		Deliver:     func(fn func()) { fn() },
		OnSnapshot:  func(docs []PublishedDocument) { snapshots = append(snapshots, docs) },
		MinInterval: time.Nanosecond,
	})
	defer b.Close()

	makeDoc := func(id, title string, disabled bool, nodes []uischema.Node) uischema.Document {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerChip,
			ID:            id,
			Title:         title,
			Disabled:      disabled,
			Nodes:         nodes,
		}
	}

	// 1. 同插件不同会话发布相同 docID 且携带真实 SurfaceID/SlotID，互不覆盖。
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "chip-slot-a", 1, makeDoc("pi-ext-status", "A", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "plan:on"}}), 128) {
		t.Fatal("expected sess-a publish ok")
	}
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-b:pi-ext-status", "sess-b", "chip-slot-b", 1, makeDoc("pi-ext-status", "B", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "git:clean"}}), 128) {
		t.Fatal("expected sess-b publish ok")
	}
	// 同会话不同 SurfaceID 亦须按五元键严格隔离。
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-b:alt-surface", "sess-b", "chip-slot-alt", 1, makeDoc("pi-ext-status", "B-alt", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "alt"}}), 128) {
		t.Fatal("expected sess-b alt-surface publish ok")
	}
	if st := b.Stats(); st.ActiveDocs != 3 {
		t.Fatalf("ActiveDocs = %d, want 3", st.ActiveDocs)
	}
	gotA, ok := b.Lookup("com.plumeai.pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "pi-ext-status")
	if !ok || gotA.SurfaceID != "session:sess-a:pi-ext-status" || gotA.SlotID != "chip-slot-a" || gotA.SessionID != "sess-a" {
		t.Fatalf("Lookup sess-a unexpected: ok=%v got=%+v", ok, gotA)
	}
	if _, ok := b.Lookup("com.plumeai.pi", "g1", "session:sess-b:pi-ext-status", "sess-a", "pi-ext-status"); ok {
		t.Fatal("Lookup with mismatched surfaceID/sessionID must fail")
	}

	// 2. 清空 sess-a（Disabled + 空 Nodes）删除活跃文档并记住 rev=2 水位，阻止低/等版本复活，高版本 rev=3 可重新激活。
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "chip-slot-a", 2, makeDoc("pi-ext-status", "Pi", true, nil), 64) {
		t.Fatal("expected sess-a clear ok")
	}
	if st := b.Stats(); st.ActiveDocs != 2 || st.PendingBytes <= 256 {
		t.Fatalf("expected ActiveDocs=2 and PendingBytes covering cleared tombstone (>256), got %+v", st)
	}
	if b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "chip-slot-a", 1, makeDoc("pi-ext-status", "stale-1", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "old"}}), 128) {
		t.Fatal("lower revision after clear must not resurrect cleared doc")
	}
	if b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "chip-slot-a", 2, makeDoc("pi-ext-status", "stale-2", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "eq"}}), 128) {
		t.Fatal("equal revision after clear must not resurrect cleared doc")
	}
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:sess-a:pi-ext-status", "sess-a", "chip-slot-a", 3, makeDoc("pi-ext-status", "revived", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "new"}}), 128) {
		t.Fatal("higher revision after clear must succeed")
	}
	if st := b.Stats(); st.ActiveDocs != 3 {
		t.Fatalf("ActiveDocs after higher rev = %d, want 3", st.ActiveDocs)
	}

	// 3. 格式非法 session: 作用域在 PublishForSession 入口同样直接拒收。
	if b.PublishForSession("com.plumeai.pi", "Pi", "g1", "session:broken", "", "chip", 1, makeDoc("bad", "Bad", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "x"}}), 64) {
		t.Fatal("malformed session: surfaceID must be rejected")
	}

	// 4. 清空记录计入每插件 MaxDocsPerPlugin 配额，且 InvalidatePlugin 清理代际时一并回收配额与字节预算。
	b.InvalidatePlugin("com.plumeai.pi", "g1")
	if st := b.Stats(); st.ActiveDocs != 0 || st.PendingBytes != 0 {
		t.Fatalf("InvalidatePlugin must reclaim all docs and tombstones, got %+v", st)
	}
	for i := 1; i <= MaxDocsPerPlugin; i++ {
		sid := "s-" + string(rune('a'+i))
		surf := "session:" + sid + ":chip"
		if !b.PublishForSession("com.plumeai.pi", "Pi", "g2", surf, sid, "chip", 1, makeDoc("chip", "C", true, nil), 64) {
			t.Fatalf("expected tombstone #%d within MaxDocsPerPlugin quota", i)
		}
	}
	if b.PublishForSession("com.plumeai.pi", "Pi", "g2", "session:s-overflow:chip", "s-overflow", "chip", 1, makeDoc("chip", "O", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "over"}}), 64) {
		t.Fatal("cleared tombstones must count toward MaxDocsPerPlugin quota")
	}
	b.InvalidatePlugin("com.plumeai.pi", "g2")
	if st := b.Stats(); st.ActiveDocs != 0 || st.PendingBytes != 0 {
		t.Fatalf("InvalidatePlugin(g2) must reclaim tombstone bytes and quota, got %+v", st)
	}
	if !b.PublishForSession("com.plumeai.pi", "Pi", "g3", "session:s-fresh:chip", "s-fresh", "chip", 1, makeDoc("chip", "Fresh", false, []uischema.Node{{Kind: uischema.NodeBadge, Text: "ok"}}), 128) {
		t.Fatal("fresh generation after InvalidatePlugin must reclaim full quota")
	}
	if len(snapshots) == 0 {
		t.Fatal("expected snapshot deliveries")
	}
}

func TestUIBatchGlobalComposerAboveClearAndWelcomeLinePreserved(t *testing.T) {
	var snapshots [][]PublishedDocument
	b := NewUIBatch(UIBatchConfig{
		Deliver:     func(fn func()) { fn() },
		OnSnapshot:  func(docs []PublishedDocument) { snapshots = append(snapshots, docs) },
		MinInterval: time.Nanosecond,
	})
	defer b.Close()

	// 1. 全局 composer_above 首次发布 Disabled + 空 Nodes 时直接记作清空墓碑，不进入活跃快照。
	emptyAlert := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            "alert",
		Title:         "定时任务状态",
		Icon:          "clock",
		Disabled:      true,
	}
	if !b.PublishForSession("plume.scheduled", "定时任务", "g1", "alert", "", "alert", 1, emptyAlert, 96) {
		t.Fatal("expected initial empty global composer_above clear ok")
	}
	if st := b.Stats(); st.ActiveDocs != 0 {
		t.Fatalf("empty disabled composer_above must not stay active, got %+v", st)
	}

	// 2. 高版本带节点激活后进入快照，再次发布 Disabled + 空 Nodes 时立即删除并阻止旧版本复活。
	activeAlert := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            "alert",
		Title:         "定时任务状态",
		Badge:         "1",
		Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "定时任务失败：巡检"}},
	}
	if !b.PublishForSession("plume.scheduled", "定时任务", "g1", "alert", "", "alert", 2, activeAlert, 160) {
		t.Fatal("expected active global composer_above publish ok")
	}
	if st := b.Stats(); st.ActiveDocs != 1 {
		t.Fatalf("ActiveDocs after alert activation = %d, want 1", st.ActiveDocs)
	}
	if !b.PublishForSession("plume.scheduled", "定时任务", "g1", "alert", "", "alert", 3, emptyAlert, 96) {
		t.Fatal("expected global composer_above clear at rev=3 ok")
	}
	if st := b.Stats(); st.ActiveDocs != 0 {
		t.Fatalf("ActiveDocs after rev=3 clear = %d, want 0", st.ActiveDocs)
	}
	if last := snapshots[len(snapshots)-1]; len(last) != 0 {
		t.Fatalf("expected flushed empty snapshot after clear, got %+v", last)
	}
	if b.PublishForSession("plume.scheduled", "定时任务", "g1", "alert", "", "alert", 2, activeAlert, 160) {
		t.Fatal("stale revision after global composer_above clear must be dropped")
	}

	// 3. 全局 welcome_line 的 Disabled 文档仍须保留，供宿主区分「已就绪留空」与「尚未首推」。
	disabledWelcome := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotWelcomeLine,
		ID:            "daily",
		Badge:         "hidden",
		Icon:          "sparkles",
		Disabled:      true,
	}
	if !b.PublishForSession("com.demo.welcome", "Welcome", "g1", "daily", "", "daily", 1, disabledWelcome, 96) {
		t.Fatal("expected disabled welcome_line publish ok")
	}
	if st := b.Stats(); st.ActiveDocs != 1 {
		t.Fatalf("disabled welcome_line must stay in active docs for ready detection, got %+v", st)
	}
}
