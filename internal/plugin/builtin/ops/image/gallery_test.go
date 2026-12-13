// gallery_test.go 覆盖画廊排版算法（Justify/AspectOf/GroupByLocalDay）、
// 谱系拓扑树（FamilyOf/BuildLineageTree）与画廊索引/多词搜索（IndexRecords/MatchesQuery/DrawingFor/EditedFrom）。
package image

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func assertNear32(t *testing.T, actual, expected float32, label string) {
	t.Helper()
	if math.Abs(float64(actual-expected)) >= 0.01 {
		t.Fatalf("%s: got %.4f, want %.4f", label, actual, expected)
	}
}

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

func treeOrderIDs(tree LineageTree) []string {
	out := make([]string, len(tree.Order))
	for i, n := range tree.Order {
		out[i] = n.ID
	}
	return out
}

func treeLinkStrings(tree LineageTree) []string {
	out := make([]string, len(tree.Links))
	for i, l := range tree.Links {
		lane := ""
		if l.Lane >= 0 {
			lane = fmt.Sprintf("@%d", l.Lane)
		}
		mark := ""
		if l.OnPath {
			mark = "*"
		}
		out[i] = fmt.Sprintf("%s→%s%s%s", tree.Order[l.From].ID, tree.Order[l.To].ID, lane, mark)
	}
	return out
}

// --- Layout Tests ---

func TestGalleryLayoutJustifyAndAspect(t *testing.T) {
	t.Run("full rows fill column width and preserve aspect ratio", func(t *testing.T) {
		rows := Justify([]float32{1, 16.0 / 9.0, 1, 0.75, 1, 1}, 900, 220, 8)
		if len(rows) < 2 {
			t.Fatalf("expected at least 2 rows, got %d", len(rows))
		}
		for _, row := range rows[:len(rows)-1] {
			var used float32
			for _, tile := range row.Tiles {
				used += tile.Width
				assertNear32(t, tile.Height, row.Height, "same row height")
			}
			used += 8 * float32(len(row.Tiles)-1)
			assertNear32(t, used, 900, "full row width")
		}
		var wide *PlacedTile
		for i := range rows {
			for j := range rows[i].Tiles {
				if rows[i].Tiles[j].Index == 1 {
					wide = &rows[i].Tiles[j]
				}
			}
		}
		if wide == nil {
			t.Fatal("missing wide tile index 1")
		}
		assertNear32(t, wide.Width/wide.Height, 16.0/9.0, "wide tile aspect preserved")
	})

	t.Run("row height picks count closest to target", func(t *testing.T) {
		rows := Justify([]float32{1, 1, 1, 1, 1, 1, 1, 1}, 1000, 240, 0)
		counts := make([]int, len(rows))
		for i, r := range rows {
			counts[i] = len(r.Tiles)
		}
		if !reflect.DeepEqual(counts, []int{4, 4}) {
			t.Fatalf("got row counts %v, want [4 4]", counts)
		}
		assertNear32(t, rows[0].Height, 250, "first row height")
	})

	t.Run("last row stays at target height instead of stretching", func(t *testing.T) {
		rows := Justify([]float32{1, 1, 1, 1, 1, 1}, 1000, 240, 0)
		last := rows[len(rows)-1]
		if len(last.Tiles) != 2 {
			t.Fatalf("last row tile count = %d, want 2", len(last.Tiles))
		}
		assertNear32(t, last.Height, 240, "last row height")
	})

	t.Run("ultra-wide single tile fills width without exceeding target", func(t *testing.T) {
		rows := Justify([]float32{4, 1}, 800, 240, 8)
		if len(rows) == 0 || len(rows[0].Tiles) != 1 {
			t.Fatalf("expected 1 tile in first row, got %+v", rows)
		}
		assertNear32(t, rows[0].Height, 200, "wide row height")
		for _, r := range rows {
			if r.Height > 240.01 {
				t.Fatalf("row height %.2f exceeds target", r.Height)
			}
		}
	})

	t.Run("AspectOf defaults, clamps, and parses aspectRatio string", func(t *testing.T) {
		assertNear32(t, AspectOf(0, 0, ""), 1, "empty")
		assertNear32(t, AspectOf(1024, 0, ""), 1, "zero height")
		assertNear32(t, AspectOf(5504, 3072, ""), float32(5504.0/3072.0), "pixel dimensions")
		assertNear32(t, AspectOf(4000, 100, ""), 4, "clamp max")
		assertNear32(t, AspectOf(10, 4000, ""), 0.25, "clamp min")
		assertNear32(t, AspectOf(0, 0, "16:9"), float32(16.0/9.0), "ratio string")
		assertNear32(t, AspectOf(0, 0, "100:1"), 4, "ratio clamp max")
		assertNear32(t, AspectOf(0, 0, "1:100"), 0.25, "ratio clamp min")
		assertNear32(t, AspectOf(0, 0, "bad"), 1, "invalid ratio")
	})

	t.Run("zero width returns empty", func(t *testing.T) {
		if rows := Justify([]float32{1, 1}, 0, 200, 8); len(rows) != 0 {
			t.Fatalf("expected empty rows for zero width, got %+v", rows)
		}
	})

	t.Run("GroupByLocalDay orders newest day first and preserves intra-day order", func(t *testing.T) {
		at := func(y int, m time.Month, d, h int) time.Time {
			return time.Date(y, m, d, h, 0, 0, 0, time.Local)
		}
		entries := []GalleryEntry{
			{Kind: RecordKindDrawn, Record: Record{ID: "a", CreatedAt: at(2026, 10, 13, 9)}},
			{Kind: RecordKindDrawn, Record: Record{ID: "b", CreatedAt: at(2026, 10, 12, 23)}},
			{Kind: RecordKindDrawn, Record: Record{ID: "c", CreatedAt: at(2026, 10, 13, 1)}},
			{Kind: RecordKindDrawn, Record: Record{ID: "d", CreatedAt: at(2026, 10, 11, 0)}},
		}
		sections := GroupByLocalDay(entries)
		if len(sections) != 3 {
			t.Fatalf("got %d sections, want 3", len(sections))
		}
		wantDays := []int{13, 12, 11}
		wantIDs := [][]string{{"a", "c"}, {"b"}, {"d"}}
		for i, sec := range sections {
			if sec.Day.Day() != wantDays[i] || sec.Day.Hour() != 0 || sec.Day.Minute() != 0 {
				t.Fatalf("section %d day = %v, want local midnight on day %d", i, sec.Day, wantDays[i])
			}
			gotIDs := make([]string, len(sec.Items))
			for j, it := range sec.Items {
				gotIDs[j] = it.Record.ID
			}
			if !reflect.DeepEqual(gotIDs, wantIDs[i]) {
				t.Fatalf("section %d items = %v, want %v", i, gotIDs, wantIDs[i])
			}
		}
	})
}

// --- Lineage Tree Tests ---

func TestGalleryLineageTreeTopology(t *testing.T) {
	t.Run("linear chain uses straight links with zero lanes", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("hat", 2, []string{"dog"}, 0),
			makeFamilyNode("girl", 3, []string{"hat"}, 0),
		)
		tree := BuildLineageTree(FamilyOf("hat", nodes), "girl")
		if !reflect.DeepEqual(treeOrderIDs(tree), []string{"dog", "hat", "girl"}) {
			t.Fatalf("order = %v", treeOrderIDs(tree))
		}
		if !reflect.DeepEqual(treeLinkStrings(tree), []string{"dog→hat*", "hat→girl*"}) {
			t.Fatalf("links = %v", treeLinkStrings(tree))
		}
		if tree.Lanes != 0 {
			t.Fatalf("lanes = %d, want 0", tree.Lanes)
		}
	})

	t.Run("branching finishes first branch then links second via gutter lane", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("day", 1, nil, 0),
			makeFamilyNode("night", 2, []string{"day"}, 0),
			makeFamilyNode("sunset", 3, []string{"day"}, 0),
			makeFamilyNode("winter", 4, []string{"night"}, 0),
		)
		tree := BuildLineageTree(FamilyOf("day", nodes), "sunset")
		if !reflect.DeepEqual(treeOrderIDs(tree), []string{"day", "night", "winter", "sunset"}) {
			t.Fatalf("order = %v", treeOrderIDs(tree))
		}
		if !reflect.DeepEqual(treeLinkStrings(tree), []string{"day→night", "night→winter", "day→sunset@0*"}) {
			t.Fatalf("links = %v", treeLinkStrings(tree))
		}
		if tree.Lanes != 1 {
			t.Fatalf("lanes = %d, want 1", tree.Lanes)
		}
		treeWinter := BuildLineageTree(FamilyOf("day", nodes), "winter")
		if !reflect.DeepEqual(treeLinkStrings(treeWinter), []string{"day→night*", "night→winter*", "day→sunset@0"}) {
			t.Fatalf("winter links = %v", treeLinkStrings(treeWinter))
		}
	})

	t.Run("multi-parent merge waits for all parents so all links go downward", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("photo", 2, nil, 0),
			makeFamilyNode("both", 3, []string{"dog", "photo"}, 0),
		)
		tree := BuildLineageTree(FamilyOf("both", nodes), "both")
		if !reflect.DeepEqual(treeOrderIDs(tree), []string{"dog", "photo", "both"}) {
			t.Fatalf("order = %v", treeOrderIDs(tree))
		}
		if !reflect.DeepEqual(treeLinkStrings(tree), []string{"dog→both@0*", "photo→both*"}) {
			t.Fatalf("links = %v", treeLinkStrings(tree))
		}
		for _, l := range tree.Links {
			if l.From >= l.To {
				t.Fatalf("link not downward: %+v", l)
			}
		}
	})

	t.Run("multiple versions allocate nested lanes by batch index", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("v1", 2, []string{"dog"}, 0),
			makeFamilyNode("v2", 2, []string{"dog"}, 1),
			makeFamilyNode("v3", 2, []string{"dog"}, 2),
			makeFamilyNode("final", 5, []string{"v3"}, 0),
		)
		tree := BuildLineageTree(FamilyOf("dog", nodes), "final")
		if !reflect.DeepEqual(treeOrderIDs(tree), []string{"dog", "v1", "v2", "v3", "final"}) {
			t.Fatalf("order = %v", treeOrderIDs(tree))
		}
		if !reflect.DeepEqual(treeLinkStrings(tree), []string{"dog→v1", "dog→v2@0", "dog→v3@1*", "v3→final*"}) {
			t.Fatalf("links = %v", treeLinkStrings(tree))
		}
		if tree.Lanes != 2 {
			t.Fatalf("lanes = %d, want 2", tree.Lanes)
		}
	})

	t.Run("non-overlapping bent links reuse lanes", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("a", 1, nil, 0),
			makeFamilyNode("b", 2, []string{"a"}, 0),
			makeFamilyNode("c", 3, []string{"a"}, 0),
			makeFamilyNode("d", 4, []string{"c"}, 0),
			makeFamilyNode("e", 5, []string{"d"}, 0),
			makeFamilyNode("f", 6, []string{"d"}, 0),
		)
		tree := BuildLineageTree(FamilyOf("a", nodes), "f")
		if !reflect.DeepEqual(treeOrderIDs(tree), []string{"a", "b", "c", "d", "e", "f"}) {
			t.Fatalf("order = %v", treeOrderIDs(tree))
		}
		if !reflect.DeepEqual(treeLinkStrings(tree), []string{"a→b", "a→c@0*", "c→d*", "d→e", "d→f@0*"}) {
			t.Fatalf("links = %v", treeLinkStrings(tree))
		}
		if tree.Lanes != 1 {
			t.Fatalf("lanes = %d, want 1", tree.Lanes)
		}
	})

	t.Run("FamilyOf isolates connected component and ignores missing parents", func(t *testing.T) {
		nodes := makeNodeMap(
			makeFamilyNode("dog", 1, nil, 0),
			makeFamilyNode("hat", 2, []string{"dog"}, 0),
			makeFamilyNode("tree", 3, nil, 0),
		)
		fam := FamilyOf("dog", nodes)
		got := make([]string, len(fam))
		for i, n := range fam {
			got[i] = n.ID
		}
		if !reflect.DeepEqual(got, []string{"dog", "hat"}) {
			t.Fatalf("family = %v, want [dog hat]", got)
		}
		if len(FamilyOf("nothing", nodes)) != 0 {
			t.Fatal("expected empty family for unknown id")
		}
		lone := BuildLineageTree([]FamilyNode{makeFamilyNode("hat", 2, []string{"missing"}, 0)}, "hat")
		if !reflect.DeepEqual(treeOrderIDs(lone), []string{"hat"}) || len(lone.Links) != 0 {
			t.Fatalf("unexpected lone tree: %+v", lone)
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
