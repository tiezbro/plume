// rich_surfaces_test.go 无头验证 L2 通用虚拟化渲染原语：虚拟列表/网格窗口边界数学、
// 1,000 条列表与 1,000 缩略图网格连续滚动 P95 <= 8.33ms 预算、手风琴按需插槽、灯箱/谱系/工具卡与明暗主题切换。
package pluginsurface

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func assertRichReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func makeRichTestPalette(dark bool) theme.Palette {
	p := theme.Compute(dark, theme.AccentBlue, 0.5)
	p.Reduced = true
	return p
}

func p95Duration(samples []time.Duration) (p50, p95, maxDur time.Duration) {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	p95Idx := (len(sorted)*95 + 99) / 100
	if p95Idx >= len(sorted) {
		p95Idx = len(sorted) - 1
	}
	return sorted[len(sorted)/2], sorted[p95Idx], sorted[len(sorted)-1]
}

func TestComputeVirtualListWindowBoundaries(t *testing.T) {
	t.Parallel()

	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name                      string
		total                     int
		itemH, scrollY, viewportH float32
		overscan                  int
		wantStart, wantEnd        int
		wantTopPad, wantBottomPad float32
	}{
		{"empty", 0, 50, 0, 500, 3, 0, 0, 0, 0},
		{"negative_total", -5, 50, 0, 500, 3, 0, 0, 0, 0},
		{"zero_item_h", 100, 0, 0, 500, 3, 0, 0, 0, 0},
		{"nan_item_h", 100, nan, 0, 500, 3, 0, 0, 0, 0},
		{"inf_item_h", 100, inf, 0, 500, 3, 0, 0, 0, 0},
		{"top_no_overscan", 100, 50, 0, 200, 0, 0, 4, 0, 4800},
		{"top_with_overscan", 100, 50, 0, 200, 3, 0, 7, 0, 4650},
		{"middle_window", 100, 50, 1000, 200, 2, 18, 26, 900, 3700},
		{"negative_scroll_clamped", 50, 40, -200, 200, 1, 0, 6, 0, 1760},
		{"past_end_clamped", 50, 40, 99999, 200, 1, 44, 50, 1760, 0},
		{"viewport_fallback_to_itemH", 10, 40, 0, 0, 0, 0, 1, 0, 360},
		{"negative_overscan_clamped", 20, 50, 100, 150, -4, 2, 5, 100, 750},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, en, tp, bp := ComputeVirtualListWindow(tc.total, tc.itemH, tc.scrollY, tc.viewportH, tc.overscan)
			if st != tc.wantStart || en != tc.wantEnd || tp != tc.wantTopPad || bp != tc.wantBottomPad {
				t.Fatalf("got (%d,%d,%.1f,%.1f), want (%d,%d,%.1f,%.1f)",
					st, en, tp, bp, tc.wantStart, tc.wantEnd, tc.wantTopPad, tc.wantBottomPad)
			}
			if tc.total > 0 && tc.itemH > 0 && !math.IsNaN(float64(tc.itemH)) && !math.IsInf(float64(tc.itemH), 0) {
				gotTotalH := tp + float32(en-st)*tc.itemH + bp
				wantTotalH := float32(tc.total) * tc.itemH
				if math.Abs(float64(gotTotalH-wantTotalH)) > 0.01 {
					t.Fatalf("height invariant violated: got %.2f, want %.2f", gotTotalH, wantTotalH)
				}
			}
		})
	}
}

func TestComputeVirtualGridWindowBoundaries(t *testing.T) {
	t.Parallel()

	nan := float32(math.NaN())
	if sr, er, si, ei, tp, bp := ComputeVirtualGridWindow(0, 4, 200, 12, 0, 600, 2); sr != 0 || er != 0 || si != 0 || ei != 0 || tp != 0 || bp != 0 {
		t.Fatalf("expected all zeros for empty grid, got %d %d %d %d %.1f %.1f", sr, er, si, ei, tp, bp)
	}
	if sr, er, _, _, _, _ := ComputeVirtualGridWindow(10, 0, 200, 12, 0, 600, 2); sr != 0 || er != 0 {
		t.Fatalf("expected zeros for cols=0")
	}
	if sr, er, _, _, _, _ := ComputeVirtualGridWindow(10, 4, nan, 12, 0, 600, 2); sr != 0 || er != 0 {
		t.Fatalf("expected zeros for NaN rowH")
	}

	// 部分尾行：10 条、4 列 -> 3 行，[0,3) 对应条目 [0,10)。
	sr, er, si, ei, tp, bp := ComputeVirtualGridWindow(10, 4, 100, 10, 0, 400, 1)
	if sr != 0 || er != 3 || si != 0 || ei != 10 || tp != 0 || bp != 0 {
		t.Fatalf("partial last row got (%d,%d,%d,%d,%.1f,%.1f), want (0,3,0,10,0,0)", sr, er, si, ei, tp, bp)
	}

	// 1,000 项、4 列 -> 250 行；滚至中部检查索引与留白。
	sr, er, si, ei, tp, bp = ComputeVirtualGridWindow(1000, 4, 200, 12, 21200, 600, 2)
	if si != sr*4 || ei != min(1000, er*4) || sr < 95 || er > 110 || tp <= 0 || bp <= 0 {
		t.Fatalf("middle grid window unexpected: (%d,%d,%d,%d,%.1f,%.1f)", sr, er, si, ei, tp, bp)
	}

	// 超底滚动应钳制到最后若干行且 bottomPad == 0。
	sr, er, si, ei, tp, bp = ComputeVirtualGridWindow(1000, 4, 200, 12, 999999, 600, 1)
	if er != 250 || ei != 1000 || bp != 0 || tp <= 0 || sr >= er {
		t.Fatalf("bottom clamped grid window unexpected: (%d,%d,%d,%d,%.1f,%.1f)", sr, er, si, ei, tp, bp)
	}
}

func TestRenderDiffWorkspaceInteractionsAndTheme(t *testing.T) {
	palSig := ui.NewSignal(makeRichTestPalette(false))
	activeFilter := ui.NewSignal("open")
	selectedID := ui.NewSignal("pr-1")
	openFiles := ui.NewSignal(uint64(0))
	openMap := map[string]bool{}

	var (
		gotFilter   string
		gotActions  []string
		bodyMounted []string
		refreshed   int
		settingsHit int
	)

	items := []DiffWorkspaceListRowSpec{
		{
			ID: "pr-1", Title: "Fix auth refresh", Repo: "org/app", Number: 42, Author: "alice",
			Added: 18, Removed: 4, Unread: true,
			Badges: []DiffWorkspaceBadgeSpec{{Text: "needs-review", Tone: "warn"}},
		},
		{ID: "pr-2", Title: "Docs typo", Repo: "org/app", Number: 43, Author: "bob", Added: 2, Removed: 2},
	}

	readDetail := func() *DiffWorkspaceDetailSpec {
		_ = openFiles.Get()
		if selectedID.Get() != "pr-1" {
			return nil
		}
		return &DiffWorkspaceDetailSpec{
			Item:       items[0],
			BranchHead: "feat/auth",
			BranchBase: "main",
			Body:       "Refresh token before expiry.",
			Untrusted:  true,
			TotalFiles: 3,
			Checks:     []DiffWorkspaceBadgeSpec{{Text: "ci/build · passed", Tone: "passed"}},
			Comments:   []string{"bob: Looks good overall"},
			Actions: []DiffWorkspaceActionSpec{
				{ID: "review_agent", Label: "Review with Agent", Icon: "bot", Style: "primary"},
				{ID: "comment", Label: "Add Comment", Icon: "comment", RequiresBody: true},
			},
			Files: []DiffWorkspaceFileRowSpec{
				{Path: "pkg/auth.go", Status: "modified", Added: 12, Removed: 3, Open: openMap["pkg/auth.go"]},
				{Path: "pkg/token.go", Status: "modified", Added: 4, Removed: 1, Open: openMap["pkg/token.go"]},
				{Path: "pkg/auth_test.go", Status: "added", Added: 2, Removed: 0, Open: openMap["pkg/auth_test.go"]},
			},
		}
	}

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RenderDiffWorkspace(DiffWorkspaceViewSpec{
				Key:          "test-diff",
				Title:        "Pull Requests",
				Filters:      func() []string { return []string{"open", "mine"} },
				ActiveFilter: activeFilter.Get,
				Items:        func() []DiffWorkspaceListRowSpec { return items },
				SelectedID:   selectedID.Get,
				Detail:       readDetail,
				OnFilterChange: func(f string) {
					gotFilter = f
					activeFilter.Set(f)
				},
				OnRefresh:      func() { refreshed++ },
				OnOpenSettings: func() { settingsHit++ },
				OnSelect:       func(id string) { selectedID.Set(id) },
				OnAction: func(itemID, actionID, body string) {
					gotActions = append(gotActions, fmt.Sprintf("%s:%s:%s", itemID, actionID, body))
				},
				OnToggleFile: func(_, fp string) {
					openMap[fp] = !openMap[fp]
					openFiles.Set(openFiles.Peek() + 1)
				},
				RenderFileBody: func(fp string, open bool) {
					if open {
						bodyMounted = append(bodyMounted, fp)
						ui.Text("BODY:" + fp)
					}
				},
			})
		})
	}, 1120, 680)
	defer tester.Close()
	tester.Frame()
	tester.Frame()
	assertRichReactiveClean(t, tester)

	for _, want := range []string{
		"Pull Requests", "Fix auth refresh", "External content is untrusted reference material.",
		"ci/build · passed", "bob: Looks good overall", "Files (3)", "pkg/auth.go",
	} {
		if !tester.HasText(want) {
			t.Fatalf("missing expected diff workspace text %q", want)
		}
	}
	if len(bodyMounted) != 0 {
		t.Fatalf("collapsed files must not invoke RenderFileBody, got %v", bodyMounted)
	}

	// 过滤芯片、刷新、设置、直接动作按钮交互。
	if err := tester.Click("mine"); err != nil {
		t.Fatalf("click filter chip failed: %v", err)
	}
	if gotFilter != "mine" {
		t.Fatalf("filter callback = %q, want mine", gotFilter)
	}
	if err := tester.Click("Refresh"); err != nil {
		t.Fatalf("click refresh failed: %v", err)
	}
	if err := tester.Click("Settings"); err != nil {
		t.Fatalf("click settings failed: %v", err)
	}
	if refreshed != 1 || settingsHit != 1 {
		t.Fatalf("refreshed=%d settings=%d, want 1,1", refreshed, settingsHit)
	}
	if err := tester.Click("Review with Agent"); err != nil {
		t.Fatalf("click direct action failed: %v", err)
	}

	// RequiresBody 评论框展开 -> 输入 -> 提交。
	if err := tester.Click("Add Comment"); err != nil {
		t.Fatalf("click comment action failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Write a comment..."); err != nil {
		t.Fatalf("focus comment input failed: %v", err)
	}
	tester.Type("Ship it")
	tester.Frame()
	if err := tester.Click("Submit"); err != nil {
		t.Fatalf("click submit comment failed: %v", err)
	}
	tester.Frame()
	if !slices.Equal(gotActions, []string{"pr-1:review_agent:", "pr-1:comment:Ship it"}) {
		t.Fatalf("unexpected actions: %v", gotActions)
	}

	// 仅展开 pkg/auth.go，其余两个折叠文件零 RenderFileBody 调用。
	if err := tester.Click("pkg/auth.go"); err != nil {
		t.Fatalf("click file row failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("BODY:pkg/auth.go") || !slices.Equal(bodyMounted, []string{"pkg/auth.go"}) {
		t.Fatalf("unexpected expanded file body mounts: %v", bodyMounted)
	}

	// 明暗主题热切换零违例。
	palSig.Set(makeRichTestPalette(true))
	tester.Frame()
	palSig.Set(makeRichTestPalette(false))
	tester.Frame()
	assertRichReactiveClean(t, tester)
}

func TestRenderDiffWorkspaceVirtualScroll1000P95(t *testing.T) {
	const total = 1000
	items := make([]DiffWorkspaceListRowSpec, total)
	for i := range total {
		items[i] = DiffWorkspaceListRowSpec{
			ID:      fmt.Sprintf("pr-%04d", i),
			Title:   fmt.Sprintf("PR #%04d Virtualized Row", i),
			Repo:    "org/core",
			Number:  i + 1,
			Author:  "dev",
			Added:   10 + i%50,
			Removed: i % 15,
			Unread:  i%3 == 0,
		}
	}
	listScroll := ui.NewScrollState()
	palSig := ui.NewSignal(makeRichTestPalette(false))

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RenderDiffWorkspace(DiffWorkspaceViewSpec{
				Key:             "bench-diff-1000",
				Title:           "Diff 1000",
				Items:           func() []DiffWorkspaceListRowSpec { return items },
				ListScrollState: listScroll,
				ItemHeight:      68,
				Overscan:        3,
			})
		})
	}, 1120, 640)
	defer tester.Close()
	tester.Frame()
	tester.Frame()
	assertRichReactiveClean(t, tester)

	// 顶部时只应挂载可见窗口，末尾行不得提前挂载。
	if !tester.HasText("PR #0000 Virtualized Row") || tester.HasText("PR #0999 Virtualized Row") {
		t.Fatalf("virtual list must mount only visible rows at top")
	}

	// 模拟 120fps 高速连续滚动 60 帧（每帧推进 120px ≈ 1.8 行，累计位移 7,200px ≈ 106 行）。
	const steps = 60
	durations := make([]time.Duration, 0, steps)
	for i := 1; i <= steps; i++ {
		y := float32(i * 120)
		start := time.Now()
		listScroll.ScrollTo(0, y)
		tester.Frame()
		durations = append(durations, time.Since(start))
	}
	if tester.HasText("PR #0000 Virtualized Row") || !tester.HasText("PR #0105 Virtualized Row") {
		t.Fatalf("continuous scroll did not advance virtual window into middle rows (y=%.1f)", listScroll.Y())
	}
	// 验证可直达列表末尾且仍保持 O(visible) 虚拟挂载。
	listScroll.ScrollTo(0, float32(total*68-540))
	tester.Frame()
	if !tester.HasText("PR #0999 Virtualized Row") || tester.HasText("PR #0000 Virtualized Row") {
		t.Fatalf("virtual list did not advance window to bottom rows")
	}
	assertRichReactiveClean(t, tester)

	p50, p95, maxDur := p95Duration(durations)
	t.Logf("L2 DiffWorkspace 1000-row virtual scroll: p50=%v p95=%v max=%v", p50, p95, maxDur)
	if p95 > 8330*time.Microsecond {
		t.Fatalf("L2 DiffWorkspace 1000-row scroll P95 = %v exceeds 8.33ms budget", p95)
	}
}

func TestRenderMediaGalleryLightboxLineageThemeAndToolCard(t *testing.T) {
	palSig := ui.NewSignal(makeRichTestPalette(false))
	itemsSig := ui.NewSignal(0) // 0=emptyLib, 1=noMatch, 2=populated
	lbOpen := ui.NewSignal(false)
	zoomSig := ui.NewSignal(float32(1.0))

	cards := []MediaGalleryCardSpec{
		{ID: "img-1", Title: "Aurora City", Prompt: "neon skyline", Model: "flux", AspectRatio: "16:9", MediaRef: "media://1", FamilySize: 2},
		{ID: "img-2", Title: "Desert Dawn", Prompt: "golden dunes", Model: "flux", AspectRatio: "1:1", MediaRef: "media://2"},
	}
	var events []string

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RenderMediaGallery(MediaGalleryViewSpec{
				Key:          "test-gal",
				Title:        "Media Gallery",
				EmptyLibrary: func() bool { return itemsSig.Get() == 0 },
				Items: func() []MediaGalleryCardSpec {
					if itemsSig.Get() < 2 {
						return nil
					}
					return cards
				},
				OnSelect: func(id string) {
					events = append(events, "select:"+id)
					lbOpen.Set(true)
				},
				Lightbox: func() *MediaGalleryLightboxSpec {
					if !lbOpen.Get() {
						return nil
					}
					return &MediaGalleryLightboxSpec{
						Item:           cards[0],
						Zoom:           zoomSig.Get(),
						CanOpenSession: true,
						Lineage: []MediaGalleryLineageNode{
							{ID: "img-1", Title: "Aurora City", Relation: "current", Active: true},
							{ID: "img-1b", Title: "Annotated v2", Relation: "annotated"},
						},
						OnClose: func() {
							events = append(events, "close")
							lbOpen.Set(false)
						},
						OnZoomChange:    func(z float32) { zoomSig.Set(z) },
						OnSelectLineage: func(id string) { events = append(events, "lineage:"+id) },
						OnAnnotate:      func(id string) { events = append(events, "annotate:"+id) },
						OnAttach:        func(id string) { events = append(events, "attach:"+id) },
						OnCopy:          func(id string) { events = append(events, "copy:"+id) },
						OnOpenSession:   func(id string) { events = append(events, "session:"+id) },
					}
				},
			})
		})
	}, 960, 640)
	defer tester.Close()
	tester.Frame()
	tester.Frame()
	assertRichReactiveClean(t, tester)

	if !tester.HasText("No media yet") {
		t.Fatalf("expected empty library state")
	}
	itemsSig.Set(1)
	tester.Frame()
	if !tester.HasText("No matching media") {
		t.Fatalf("expected no-match state")
	}
	itemsSig.Set(2)
	tester.Frame()
	if !tester.HasText("Aurora City") {
		t.Fatalf("expected populated gallery card")
	}

	// 点击卡片打开灯箱，验证缩放、谱系跳转、四类动作与 Escape 关闭。
	if err := tester.Click("Aurora City"); err != nil {
		t.Fatalf("click gallery card failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("100%") || !tester.HasText("annotated: Annotated v2") {
		t.Fatalf("lightbox missing zoom indicator or lineage chip")
	}
	if err := tester.Click("Zoom in"); err != nil {
		t.Fatalf("click zoom in failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("125%") {
		t.Fatalf("expected zoom 125%% after Zoom in")
	}
	if err := tester.Click("125%"); err != nil {
		t.Fatalf("click zoom reset failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("100%") {
		t.Fatalf("expected zoom reset to 100%%")
	}
	for _, btn := range []string{"annotated: Annotated v2", "Annotate", "Attach", "Copy", "Open session"} {
		if err := tester.Click(btn); err != nil {
			t.Fatalf("click lightbox button %q failed: %v", btn, err)
		}
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if lbOpen.Peek() {
		t.Fatalf("Escape key must close lightbox overlay")
	}
	wantEvents := []string{
		"select:img-1", "lineage:img-1b", "annotate:img-1", "attach:img-1", "copy:img-1", "session:img-1", "close",
	}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("lightbox events = %v, want %v", events, wantEvents)
	}

	// 主题切换与工具卡验证。
	palSig.Set(makeRichTestPalette(true))
	tester.Frame()
	assertRichReactiveClean(t, tester)

	var cardOpened, cardAttached string
	cardTester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			RenderMediaGalleryToolCard(MediaGalleryToolCardSpec{
				Key:            "test-tool-card",
				Title:          "Generated Images",
				Status:         "Ready",
				Items:          cards,
				OnOpenLightbox: func(it MediaGalleryCardSpec) { cardOpened = it.ID },
				OnAttach:       func(it MediaGalleryCardSpec) { cardAttached = it.ID },
			})
		})
	}, 520, 260)
	defer cardTester.Close()
	cardTester.Frame()
	assertRichReactiveClean(t, cardTester)

	if err := cardTester.Click("Aurora City"); err != nil {
		t.Fatalf("click tool card thumb failed: %v", err)
	}
	if err := cardTester.Click("Attach to composer"); err != nil {
		t.Fatalf("click tool card attach failed: %v", err)
	}
	if cardOpened != "img-1" || cardAttached != "img-1" {
		t.Fatalf("tool card callbacks opened=%q attached=%q, want img-1", cardOpened, cardAttached)
	}
	assertRichReactiveClean(t, cardTester)
}

func TestRenderMediaGalleryVirtualGrid1000P95(t *testing.T) {
	const total = 1000
	items := make([]MediaGalleryCardSpec, total)
	for i := range total {
		items[i] = MediaGalleryCardSpec{
			ID:          fmt.Sprintf("shot-%04d", i),
			Title:       fmt.Sprintf("Shot #%04d", i),
			Model:       "flux-dev",
			AspectRatio: "16:9",
			MediaRef:    fmt.Sprintf("media://shot-%04d", i),
		}
	}
	gridScroll := ui.NewScrollState()
	palSig := ui.NewSignal(makeRichTestPalette(false))

	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			RenderMediaGallery(MediaGalleryViewSpec{
				Key:          "bench-gal-1000",
				Title:        "Gallery 1000",
				Items:        func() []MediaGalleryCardSpec { return items },
				ScrollState:  gridScroll,
				CardWidth:    184,
				RowHeight:    216,
				Gap:          12,
				OverscanRows: 2,
			})
		})
	}, 960, 640)
	defer tester.Close()
	tester.Frame()
	tester.Frame()
	assertRichReactiveClean(t, tester)

	if !tester.HasText("Shot #0000") || tester.HasText("Shot #0999") {
		t.Fatalf("virtual grid must mount only visible rows at top")
	}

	// 模拟 120fps 高速连续滚动 60 帧（每帧推进 140px，累计位移 8,400px ≈ 37 行 / 148 张缩略图）。
	const steps = 60
	durations := make([]time.Duration, 0, steps)
	for i := 1; i <= steps; i++ {
		y := float32(i * 140)
		start := time.Now()
		gridScroll.ScrollTo(0, y)
		tester.Frame()
		durations = append(durations, time.Since(start))
	}
	if tester.HasText("Shot #0000") || !tester.HasText("Shot #0150") {
		t.Fatalf("continuous scroll did not advance virtual grid window (y=%.1f)", gridScroll.Y())
	}
	// 验证可滚达最底行且首行已卸载。
	gridScroll.ScrollTo(0, float32(250*228-560))
	tester.Frame()
	if !tester.HasText("Shot #0999") || tester.HasText("Shot #0000") {
		t.Fatalf("virtual grid did not advance window to bottom rows")
	}
	assertRichReactiveClean(t, tester)

	p50, p95, maxDur := p95Duration(durations)
	t.Logf("L2 MediaGallery 1000-thumb virtual grid scroll: p50=%v p95=%v max=%v", p50, p95, maxDur)
	if p95 > 8330*time.Microsecond {
		t.Fatalf("L2 MediaGallery 1000-thumb scroll P95 = %v exceeds 8.33ms budget", p95)
	}
}
