// gallery_test.go 覆盖谱系家族提取与拓扑排序（FamilyOf/OrderLineageFamily）
// 与画廊索引/多词搜索（IndexRecords/MatchesQuery/DrawingFor/EditedFrom）。
package image

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func mediaHex(letter string) string {
	return strings.Repeat(letter, 32) + ".png"
}

func makeFamilyNode(id string, atSec int64, parents []string, idx int) FamilyNode {
	return FamilyNode{ID: id, At: time.Unix(atSec, 0), Index: idx, Parents: parents}
}

func makeNodeMap(nodes ...FamilyNode) map[string]FamilyNode {
	m := make(map[string]FamilyNode, len(nodes))
	for _, n := range nodes {
		m[n.ID] = n
	}
	return m
}

func familyOrderIDs(order []FamilyNode) []string {
	out := make([]string, len(order))
	for i, n := range order {
		out[i] = n.ID
	}
	return out
}

// --- Lineage Order Tests ---

func TestGalleryLineageOrder(t *testing.T) {
	t.Run("linear chain preserves chronological parent-to-child order", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("hat", 2, []string{"dog"}, 0),
			makeFamilyNode("girl", 3, []string{"hat"}, 0),
		)
		order := OrderLineageFamily(FamilyOf("hat", nodes))
		if !reflect.DeepEqual(familyOrderIDs(order), []string{"dog", "hat", "girl"}) {
			t.Fatalf("order = %v", familyOrderIDs(order))
		}
	})

	t.Run("branching finishes first branch before sibling", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("day", 1, nil, 0),
			makeFamilyNode("night", 2, []string{"day"}, 0),
			makeFamilyNode("sunset", 3, []string{"day"}, 0),
			makeFamilyNode("winter", 4, []string{"night"}, 0),
		)
		order := OrderLineageFamily(FamilyOf("day", nodes))
		if !reflect.DeepEqual(familyOrderIDs(order), []string{"day", "night", "winter", "sunset"}) {
			t.Fatalf("order = %v", familyOrderIDs(order))
		}
	})

	t.Run("multi-parent merge waits for all parents so every parent precedes child", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("photo", 2, nil, 0),
			makeFamilyNode("both", 3, []string{"dog", "photo"}, 0),
		)
		order := OrderLineageFamily(FamilyOf("both", nodes))
		if !reflect.DeepEqual(familyOrderIDs(order), []string{"dog", "photo", "both"}) {
			t.Fatalf("order = %v", familyOrderIDs(order))
		}
		pos := make(map[string]int, len(order))
		for i, n := range order {
			pos[n.ID] = i
		}
		for _, n := range order {
			for _, p := range n.Parents {
				if pos[p] >= pos[n.ID] {
					t.Fatalf("parent %s (%d) must precede child %s (%d)", p, pos[p], n.ID, pos[n.ID])
				}
			}
		}
	})

	t.Run("multiple versions order deterministically by batch index", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("v1", 2, []string{"dog"}, 0),
			makeFamilyNode("v2", 2, []string{"dog"}, 1),
			makeFamilyNode("v3", 2, []string{"dog"}, 2),
			makeFamilyNode("final", 5, []string{"v3"}, 0),
		)
		order := OrderLineageFamily(FamilyOf("dog", nodes))
		if !reflect.DeepEqual(familyOrderIDs(order), []string{"dog", "v1", "v2", "v3", "final"}) {
			t.Fatalf("order = %v", familyOrderIDs(order))
		}
	})

	t.Run("nested branches preserve depth-first deterministic order", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("a", 1, nil, 0),
			makeFamilyNode("b", 2, []string{"a"}, 0),
			makeFamilyNode("c", 3, []string{"a"}, 0),
			makeFamilyNode("d", 4, []string{"c"}, 0),
			makeFamilyNode("e", 5, []string{"d"}, 0),
			makeFamilyNode("f", 6, []string{"d"}, 0),
		)
		order := OrderLineageFamily(FamilyOf("a", nodes))
		if !reflect.DeepEqual(familyOrderIDs(order), []string{"a", "b", "c", "d", "e", "f"}) {
			t.Fatalf("order = %v", familyOrderIDs(order))
		}
	})

	t.Run("FamilyOf isolates connected component and ignores missing parents", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("hat", 2, []string{"dog"}, 0),
			makeFamilyNode("tree", 3, nil, 0),
		)
		fam := FamilyOf("dog", nodes)
		got := familyOrderIDs(fam)
		if !reflect.DeepEqual(got, []string{"dog", "hat"}) {
			t.Fatalf("family = %v, want [dog hat]", got)
		}
		if len(FamilyOf("nothing", nodes)) != 0 {
			t.Fatal("expected empty family for unknown id")
		}
		lone := OrderLineageFamily([]FamilyNode{makeFamilyNode("hat", 2, []string{"missing"}, 0)})
		if !reflect.DeepEqual(familyOrderIDs(lone), []string{"hat"}) {
			t.Fatalf("unexpected lone order: %+v", lone)
		}
	})

	t.Run("clampFamilyWindow and buildLineageEdges preserve multi-parent order and in-window edges", func(t *testing.T) {
		idx := IndexRecords([]Record{
			{ID: "img-a", Kind: RecordKindDrawn, MediaPath: mediaHex("a"), CreatedAt: time.Unix(1, 0)},
			{ID: "img-b", Kind: RecordKindDrawn, MediaPath: mediaHex("b"), CreatedAt: time.Unix(2, 0)},
			{ID: "img-m", Kind: RecordKindGiven, MediaPath: mediaHex("m"), FromMedia: mediaHex("a"), CreatedAt: time.Unix(3, 0)},
			{ID: "img-c", Kind: RecordKindDrawn, MediaPath: mediaHex("c"), SourceMedia: []string{mediaHex("m"), mediaHex("b")}, CreatedAt: time.Unix(4, 0)},
			{ID: "img-d", Kind: RecordKindDrawn, MediaPath: mediaHex("d"), SourceMedia: []string{mediaHex("c")}, CreatedAt: time.Unix(5, 0)},
		})
		ordered := OrderLineageFamily(FamilyOf(mediaHex("c"), idx.Nodes))
		wantFull := []string{mediaHex("a"), mediaHex("m"), mediaHex("b"), mediaHex("c"), mediaHex("d")}
		if !reflect.DeepEqual(familyOrderIDs(ordered), wantFull) {
			t.Fatalf("ordered = %v, want %v", familyOrderIDs(ordered), wantFull)
		}

		clamped := clampFamilyWindow(ordered, mediaHex("c"), 3)
		wantWindow := []string{mediaHex("b"), mediaHex("c"), mediaHex("d")}
		if !reflect.DeepEqual(familyOrderIDs(clamped), wantWindow) {
			t.Fatalf("clamped = %v, want %v", familyOrderIDs(clamped), wantWindow)
		}

		included := make(map[string]string, len(clamped))
		for _, n := range clamped {
			included[n.ID] = galleryItemID(idx.ByMedia[n.ID].Record, n.ID)
		}
		edges := buildLineageEdges(clamped, included, idx)
		if len(edges) != 2 ||
			edges[0].ParentID != "img-b" || edges[0].ChildID != "img-c" || edges[0].Relation != "edit" ||
			edges[1].ParentID != "img-c" || edges[1].ChildID != "img-d" || edges[1].Relation != "edit" {
			t.Fatalf("unexpected clamped edges: %+v", edges)
		}

		fullIncluded := make(map[string]string, len(ordered))
		for _, n := range ordered {
			fullIncluded[n.ID] = galleryItemID(idx.ByMedia[n.ID].Record, n.ID)
		}
		fullEdges := buildLineageEdges(ordered, fullIncluded, idx)
		if len(fullEdges) != 4 || fullEdges[0].ParentID != "img-a" || fullEdges[0].ChildID != "img-m" || fullEdges[0].Relation != "annotation" {
			t.Fatalf("unexpected full edges: %+v", fullEdges)
		}
	})
}

// --- Model Tests ---

func TestGalleryModelIndexSearchAndMatching(t *testing.T) {
	t.Run("drawn newest first tie-break BatchIndex desc and excludes given from Drawn", func(t *testing.T) {
		idx := IndexRecords([]Record{
			{ID: "1", Kind: RecordKindDrawn, MediaPath: mediaHex("a"), CreatedAt: time.Unix(1, 0), SessionTitle: "小狗的帽子"},
			{ID: "2", Kind: RecordKindDrawn, MediaPath: mediaHex("b"), CreatedAt: time.Unix(2, 0), BatchIndex: 0, BatchCount: 2},
			{ID: "3", Kind: RecordKindDrawn, MediaPath: mediaHex("c"), CreatedAt: time.Unix(2, 0), BatchIndex: 1, BatchCount: 2},
			{ID: "4", Kind: RecordKindGiven, MediaPath: mediaHex("d"), CreatedAt: time.Unix(0, 0)},
		})
		got := make([]string, len(idx.Drawn))
		for i, e := range idx.Drawn {
			got[i] = e.Record.MediaPath
		}
		want := []string{mediaHex("c"), mediaHex("b"), mediaHex("a")}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("drawn order = %v, want %v", got, want)
		}
		if e, ok := idx.ByMedia[mediaHex("d")]; !ok || !e.IsGiven() {
			t.Fatalf("expected d as given in ByMedia, got %+v ok=%v", e, ok)
		}
	})

	t.Run("lineage nodes link drawn sources and given annotated copies and compute FamilySizes", func(t *testing.T) {
		idx := IndexRecords([]Record{
			{ID: "1", Kind: RecordKindDrawn, MediaPath: mediaHex("a"), CreatedAt: time.Unix(1, 0)},
			{ID: "2", Kind: RecordKindGiven, MediaPath: mediaHex("m"), FromMedia: mediaHex("a"), CreatedAt: time.Unix(2, 0)},
			{ID: "3", Kind: RecordKindGiven, MediaPath: mediaHex("n"), CreatedAt: time.Unix(2, 0)},
			{ID: "4", Kind: RecordKindDrawn, MediaPath: mediaHex("b"), SourceMedia: []string{mediaHex("m"), mediaHex("x")}, CreatedAt: time.Unix(3, 0)},
		})
		if !reflect.DeepEqual(idx.Nodes[mediaHex("b")].Parents, []string{mediaHex("m")}) {
			t.Fatalf("b parents = %v", idx.Nodes[mediaHex("b")].Parents)
		}
		if !reflect.DeepEqual(idx.Nodes[mediaHex("m")].Parents, []string{mediaHex("a")}) {
			t.Fatalf("m parents = %v", idx.Nodes[mediaHex("m")].Parents)
		}
		if len(idx.Nodes[mediaHex("n")].Parents) != 0 {
			t.Fatalf("n parents = %v, want empty", idx.Nodes[mediaHex("n")].Parents)
		}
		if idx.FamilySizes[mediaHex("a")] != 3 || idx.FamilySizes[mediaHex("m")] != 3 || idx.FamilySizes[mediaHex("b")] != 3 {
			t.Fatalf("unexpected family sizes for a/m/b: %+v", idx.FamilySizes)
		}
		if idx.FamilySizes[mediaHex("n")] != 1 {
			t.Fatalf("expected standalone n size=1, got %d", idx.FamilySizes[mediaHex("n")])
		}
	})

	t.Run("same media as both given and drawn resolves to drawn", func(t *testing.T) {
		idx := IndexRecords([]Record{
			{ID: "d1", Kind: RecordKindDrawn, MediaPath: mediaHex("a"), CreatedAt: time.Unix(1, 0)},
			{ID: "g1", Kind: RecordKindGiven, MediaPath: mediaHex("a"), CreatedAt: time.Unix(0, 0)},
		})
		if e := idx.ByMedia[mediaHex("a")]; !e.IsDrawn() {
			t.Fatalf("expected drawn to win over given, got %+v", e)
		}
	})

	t.Run("CleanAskText removes matched attachment markers once and keeps ordinary brackets", func(t *testing.T) {
		if got := CleanAskText("把 【图片 1】 里的狗戴上帽子", []string{"图片 1"}); got != "把 里的狗戴上帽子" {
			t.Fatalf("got %q", got)
		}
		if got := CleanAskText("这个【重要】别改 【a.png】", []string{"a.png"}); got != "这个【重要】别改" {
			t.Fatalf("got %q", got)
		}
		if got := CleanAskText("【图片 1】和【图片 1】", []string{"图片 1"}); got != "和【图片 1】" {
			t.Fatalf("got %q", got)
		}
		if got := CleanAskText("  【img】\t\t\n\n\n保留  ", []string{"img"}); got != "保留" {
			t.Fatalf("got %q", got)
		}
		if got := CleanAskText("", nil); got != "" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("MatchesQuery matches every whitespace word across ask, prompt, and session title", func(t *testing.T) {
		entry := GalleryEntry{
			Kind: RecordKindDrawn,
			Record: Record{
				Prompt:       "A corgi wearing a red hat",
				AskText:      "给小狗加顶红帽子",
				SessionTitle: "小狗的帽子",
			},
		}
		if !MatchesQuery(entry, "小狗的帽子", "") {
			t.Fatal("empty query should match")
		}
		if !MatchesQuery(entry, "小狗的帽子", "corgi HAT") {
			t.Fatal("case-insensitive multi-word match failed")
		}
		if !MatchesQuery(entry, "小狗的帽子", "帽子 red") {
			t.Fatal("cross-field match failed")
		}
		if !MatchesQuery(entry, "", "小狗的帽子 红帽子") {
			t.Fatal("fallback Record.SessionTitle + AskText match failed")
		}
		if MatchesQuery(entry, "小狗的帽子", "corgi cat") {
			t.Fatal("missing word should not match")
		}
		given := GalleryEntry{Kind: RecordKindGiven, Record: Record{Prompt: "hidden", AskText: "参考图"}}
		if MatchesQuery(given, "会话", "hidden") {
			t.Fatal("given entry should not match Prompt")
		}
	})

	t.Run("DrawingFor returns self for drawn and earliest consumer for given", func(t *testing.T) {
		idx := IndexRecords([]Record{
			{ID: "b", Kind: RecordKindDrawn, MediaPath: mediaHex("b"), SourceMedia: []string{mediaHex("d")}, CreatedAt: time.Unix(5, 0)},
			{ID: "c", Kind: RecordKindDrawn, MediaPath: mediaHex("c"), SourceMedia: []string{mediaHex("d")}, CreatedAt: time.Unix(3, 0)},
			{ID: "d", Kind: RecordKindGiven, MediaPath: mediaHex("d"), CreatedAt: time.Unix(1, 0)},
		})
		if self, ok := DrawingFor(idx.ByMedia[mediaHex("b")], idx); !ok || self.Record.MediaPath != mediaHex("b") {
			t.Fatalf("drawn DrawingFor = %+v ok=%v", self, ok)
		}
		if got, ok := DrawingFor(idx.ByMedia[mediaHex("d")], idx); !ok || got.Record.MediaPath != mediaHex("c") {
			t.Fatalf("given DrawingFor = %+v ok=%v, want c", got, ok)
		}
		lone := IndexRecords([]Record{{ID: "e", Kind: RecordKindGiven, MediaPath: mediaHex("e"), CreatedAt: time.Unix(1, 0)}})
		if _, ok := DrawingFor(lone.ByMedia[mediaHex("e")], lone); ok {
			t.Fatal("unreferenced given should return false")
		}
	})

	t.Run("EditedFrom matches direct and annotated copies at or after since", func(t *testing.T) {
		recs := []Record{
			{ID: "a", Kind: RecordKindDrawn, MediaPath: mediaHex("a"), CreatedAt: time.Unix(1, 0)},
			{ID: "m", Kind: RecordKindGiven, MediaPath: mediaHex("m"), FromMedia: mediaHex("a"), CreatedAt: time.Unix(15, 0)},
			{ID: "b", Kind: RecordKindDrawn, MediaPath: mediaHex("b"), SourceMedia: []string{mediaHex("m")}, CreatedAt: time.Unix(20, 0)},
			{ID: "c", Kind: RecordKindDrawn, MediaPath: mediaHex("c"), SourceMedia: []string{mediaHex("a")}, CreatedAt: time.Unix(30, 0)},
			{ID: "d", Kind: RecordKindDrawn, MediaPath: mediaHex("d"), SourceMedia: []string{mediaHex("a")}, CreatedAt: time.Unix(5, 0)},
		}
		if got, ok := EditedFrom(recs, mediaHex("a"), time.Unix(10, 0)); !ok || got.MediaPath != mediaHex("b") {
			t.Fatalf("since 10 = %+v ok=%v, want b", got, ok)
		}
		if got, ok := EditedFrom(recs, mediaHex("a"), time.Unix(25, 0)); !ok || got.MediaPath != mediaHex("c") {
			t.Fatalf("since 25 = %+v ok=%v, want c", got, ok)
		}
		if _, ok := EditedFrom(recs, mediaHex("a"), time.Unix(40, 0)); ok {
			t.Fatal("since 40 should return false")
		}
		if _, ok := EditedFrom(recs, mediaHex("c"), time.Unix(0, 0)); ok {
			t.Fatal("c has no edits")
		}
	})

	t.Run("backward compatibility with legacy ParentImageID-only records", func(t *testing.T) {
		recs := []Record{
			{ID: "legacy-1", SessionID: "s1", MediaPath: mediaHex("a"), Prompt: "dog", CreatedAt: time.Unix(10, 0)},
			{ID: "legacy-2", SessionID: "s1", MediaPath: mediaHex("b"), Prompt: "dog with hat", ParentImageID: "legacy-1", CreatedAt: time.Unix(20, 0)},
		}
		idx := IndexRecords(recs)
		if len(idx.Drawn) != 2 || !idx.ByMedia[mediaHex("a")].IsDrawn() {
			t.Fatalf("legacy empty Kind should be treated as drawn: %+v", idx)
		}
		if !reflect.DeepEqual(idx.Nodes[mediaHex("b")].Parents, []string{mediaHex("a")}) {
			t.Fatalf("legacy ParentImageID should resolve to parent MediaPath, got %v", idx.Nodes[mediaHex("b")].Parents)
		}
		if idx.FamilySizes[mediaHex("a")] != 2 || idx.FamilySizes[mediaHex("b")] != 2 {
			t.Fatalf("unexpected legacy FamilySizes: %+v", idx.FamilySizes)
		}
		if edited, ok := EditedFrom(recs, mediaHex("a"), time.Unix(15, 0)); !ok || edited.ID != "legacy-2" {
			t.Fatalf("EditedFrom legacy = %+v ok=%v", edited, ok)
		}
	})
}
