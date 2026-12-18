package cards

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func saveDeliveryTestPNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryCardVisualParityPopoverAndZeroFileSuppression(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_DELIVERY_VISUAL_DIR"))
	dataDir := t.TempDir()
	ws := t.TempDir()
	mgr := filechanges.NewManager(dataDir)

	specs := []struct {
		rel    string
		before string
		after  string
	}{
		{"cfg/app.toml", "mode = 'dev'\n", "mode = 'prod'\nport = 8080\n"},
		{"internal/app/chat/delivery.go", "package chat\n\nfunc old() {}\n", "package chat\n\nfunc next() {}\nfunc extra() {}\n"},
		{"internal/ui/tokens/icons.go", "package icons\n", "package icons\nvar FileDiff = 1\n"},
		{"README.md", "# Plume\nold line\n", "# Plume\nnew line\n"},
	}
	var toolCalls []*state.ToolCallEntry
	var firstPath string
	for i, s := range specs {
		abs := filepath.Join(ws, s.rel)
		if i == 0 {
			firstPath = abs
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(s.before), 0o644); err != nil {
			t.Fatal(err)
		}
		rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(abs, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(s.after), 0o644); err != nil {
			rel()
			t.Fatal(err)
		}
		ref := mgr.RecordAfterToolWrite("sess-vis", ws, abs, bPtr, bStat, s.after, warn)
		rel()
		toolCalls = append(toolCalls, &state.ToolCallEntry{Id: s.rel, Name: "write", Done: true, Changes: ref})
	}

	view := &state.SessionView{
		Id: "sess-vis",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请修改 4 个文件", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: toolCalls},
			{Id: 3, Seq: 2, Text: "已完成。", Done: true},
		},
	}
	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess-vis",
		Views:     map[string]*state.SessionView{"sess-vis": view},
		RT:        &state.Runtime{},
	}
	a.AgentRuntime.Workflow.FileChanges = mgr
	a.AgentRuntime.Workflow.EnsureInit()
	a.Sessions = []session.Summary{{ID: "sess-vis", CWD: ws}}

	var previewOpenedPath string
	host := &Host{
		OpenReviewPanel:     func(string, string, string, string, string, filechanges.Summary) {},
		OpenFilePreview:     func(p string) { previewOpenedPath = p },
		RequestDeliveryUndo: func(string, string, string, string, []string) {},
	}
	darkSig := ui.NewSignal(false)
	turnMsgs := view.Messages[1:]

	tt := ui.NewTester(func() {
		ui.Dynamic(func() {
			p := kit.PlumePalette(darkSig.Get(), theme.AccentBlue, 0)
			theme.With(p, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(240, 28, 24, 28)).Children(func() {
					BuildDeliveryCard(a, host, view, "delivery-t1-3", turnMsgs)
				})
			})
		})
	}, 720, 480)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "01_light_collapsed", tt)

	m := locales.In("")
	titleText := m.DeliveryCardTitle(4)
	undoRect, okUndo := tt.Find(m.DeliveryUndoButton())
	reviewRect, okReview := tt.Find(m.DeliveryReviewButton())
	if !okUndo || !okReview || !(undoRect.X < reviewRect.X) {
		t.Fatalf("顶栏应先「撤销」再「审核」，undo=%+v(%v) review=%+v(%v) texts=%q", undoRect, okUndo, reviewRect, okReview, tt.Texts())
	}
	if tt.HasText("README.md") || tt.HasText("icons.go") {
		t.Fatalf("交付卡默认应收起为单行摘要栏，不应直接展示文件行，texts=%q", tt.Texts())
	}
	if tt.HasText(m.DeliveryShowMoreFiles(1)) {
		t.Fatalf("默认收起态不应渲染底部展开栏，texts=%q", tt.Texts())
	}
	toggleAcc, okToggle := tt.AccessByRole(ui.RoleButton, titleText)
	if !okToggle || toggleAcc.Expanded {
		t.Fatalf("默认收起态顶栏折叠按钮应暴露 Expanded=false，ok=%v acc=%+v", okToggle, toggleAcc)
	}

	// 点击顶栏标题展开全部 4 个文件（无底部“展开其余”栏）。
	if err := tt.Click(titleText); err != nil {
		t.Fatalf("点击交付卡顶栏展开失败：%v", err)
	}
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "02_light_expanded", tt)

	toggleAcc, okToggle = tt.AccessByRole(ui.RoleButton, titleText)
	if !okToggle || !toggleAcc.Expanded {
		t.Fatalf("展开态顶栏折叠按钮应暴露 Expanded=true，ok=%v acc=%+v", okToggle, toggleAcc)
	}
	for _, wantName := range []string{"README.md", "app.toml", "delivery.go", "icons.go"} {
		if !tt.HasText(wantName) {
			t.Fatalf("点击顶栏展开后应一次性露出全部文件 %q，texts=%q", wantName, tt.Texts())
		}
	}
	if tt.HasText(m.DeliveryShowMoreFiles(1)) || tt.HasText(m.DeliveryCollapseFiles()) {
		t.Fatalf("文件数 ≤ 5 时展开态不应渲染底部展开/收起栏，texts=%q", tt.Texts())
	}
	for _, badge := range []string{"M", "A", "D"} {
		if slices.Contains(tt.Texts(), badge) {
			t.Fatalf("文件行不应渲染多余的 %s 状态字母徽标，texts=%q", badge, tt.Texts())
		}
	}

	// 悬停第一行满 700ms 后，预览弹层应出现在文件行正上方（Y < rowRect.Y）。
	firstRow, okRow := tt.Find("README.md")
	if !okRow {
		t.Fatalf("找不到首行 README.md，texts=%q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: firstRow.X + firstRow.W/2, Y: firstRow.Y + firstRow.H/2})
	tt.Frame()
	tt.Advance(750 * time.Millisecond)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "03_light_hover_popover", tt)
	entry := a.AgentRuntime.Workflow.Delivery.Entry(view.UiKey() + ":delivery-t1-3")
	if entry.PreviewPath == "" {
		t.Fatalf("悬停 750ms 后应弹出 Diff 预览弹层")
	}
	if popUndo, okPopUndo := tt.Find(m.DeliveryUndoFileTip()); okPopUndo && !(popUndo.Y < firstRow.Y) {
		t.Fatalf("Diff 预览弹层应弹在文件行正上方，popUndo=%+v row=%+v", popUndo, firstRow)
	}
	// 右键文件行应立即收起悬停预览弹层，并通过原生 Element.ContextMenu 触发预览打开动作。
	tt.RightClickAt(ui.Point{X: firstRow.X + firstRow.W/2, Y: firstRow.Y + firstRow.H/2})
	tt.Frame()
	if entry.PreviewPath != "" {
		t.Fatalf("右键文件行展开原生菜单时应立即收起悬停预览弹层，previewPath=%q", entry.PreviewPath)
	}
	wantMenu := []string{
		m.MdContextOpenInFiles(),
		m.SettingsRevealInFinder(),
		"-",
		m.MdContextCopyRelPath(),
		m.MdContextCopyAbsPath(),
	}
	if !slices.Equal(tt.Menu(), wantMenu) {
		t.Fatalf("文件行原生右键菜单项不符：got=%q want=%q", tt.Menu(), wantMenu)
	}
	if err := tt.ChooseMenuItem(m.MdContextOpenInFiles()); err != nil {
		t.Fatalf("触发原生文件行右键菜单「在预览中打开」失败：%v", err)
	}
	tt.Frame()
	wantReadme := filepath.Join(ws, "README.md")
	if resolved, err := filepath.EvalSymlinks(wantReadme); err == nil {
		wantReadme = resolved
	}
	if previewOpenedPath != wantReadme {
		t.Fatalf("原生右键菜单打开文件回调路径不符：got=%q want=%q", previewOpenedPath, wantReadme)
	}
	// 移走鼠标并切深色主题。
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	darkSig.Set(true)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "04_dark_expanded", tt)

	// 再次点击顶栏应整块收起为单行摘要栏。
	if err := tt.Click(titleText); err != nil {
		t.Fatalf("再次点击顶栏收起失败：%v", err)
	}
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "05_dark_collapsed", tt)
	if entry.Expanded || tt.HasText("README.md") || tt.HasText("icons.go") {
		t.Fatalf("再次点击顶栏后应收起并卸载全部文件行，expanded=%v texts=%q", entry.Expanded, tt.Texts())
	}

	// 外部修改文件导致部分文件不可撤时，隐藏顶栏「撤销」按钮，保留「审核」。
	if err := os.WriteFile(firstPath, []byte("mode = 'external'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.AgentRuntime.Workflow.Delivery.Bump()
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "06_dark_no_undo", tt)
	if tt.HasText(m.DeliveryUndoButton()) {
		t.Fatalf("存在不可撤销文件时顶栏应隐藏「撤销」，texts=%q", tt.Texts())
	}
	if !tt.HasText(m.DeliveryReviewButton()) {
		t.Fatalf("存在不可撤销文件时顶栏应保留「审核」，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)

	// 零净文件变更但含警告时，BuildDeliveryCard 必须不渲染任何内容。
	warnMsgs := []*state.ChatMessage{
		{
			Id: 10, Seq: 0, Done: true,
			ToolCalls: []*state.ToolCallEntry{
				{Id: "w1", Name: "bash", Done: true, Changes: &llm.FileChangeRef{
					IDs:     []string{"00000000-0000-4000-8000-000000000001"},
					Warning: "命令执行前已有超过 200 个未提交改动文件",
				}},
			},
		},
	}
	ttWarn := ui.NewTester(func() {
		p := kit.PlumePalette(false, theme.AccentBlue, 0)
		theme.With(p, func() {
			BuildDeliveryCard(a, host, view, "delivery-warn-only", warnMsgs)
		})
	}, 640, 200)
	ttWarn.Frame()
	if len(ttWarn.Texts()) != 0 {
		t.Fatalf("零净文件变更但带警告时不应渲染交付卡，texts=%q", ttWarn.Texts())
	}
	assertCleanReactive(t, ttWarn)
}

func TestDeliveryCardMoreThanFiveFilesTwoLevelCollapse(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_DELIVERY_VISUAL_DIR"))
	dataDir := t.TempDir()
	ws := t.TempDir()
	mgr := filechanges.NewManager(dataDir)

	rels := []string{
		"pkg/file1.go", "pkg/file2.go", "pkg/file3.go", "pkg/file4.go",
		"pkg/file5.go", "pkg/file6.go", "pkg/file7.go",
	}
	var toolCalls []*state.ToolCallEntry
	for _, relPath := range rels {
		abs := filepath.Join(ws, relPath)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(abs, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		after := "package pkg\n// edited\n"
		if err := os.WriteFile(abs, []byte(after), 0o644); err != nil {
			rel()
			t.Fatal(err)
		}
		ref := mgr.RecordAfterToolWrite("sess-7files", ws, abs, bPtr, bStat, after, warn)
		rel()
		toolCalls = append(toolCalls, &state.ToolCallEntry{Id: relPath, Name: "write", Done: true, Changes: ref})
	}

	view := &state.SessionView{
		Id: "sess-7files",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "修改 7 个文件", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: toolCalls},
			{Id: 3, Seq: 2, Text: "已完成。", Done: true},
		},
	}
	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess-7files",
		Views:     map[string]*state.SessionView{"sess-7files": view},
		RT:        &state.Runtime{},
	}
	a.AgentRuntime.Workflow.FileChanges = mgr
	a.AgentRuntime.Workflow.EnsureInit()
	a.Sessions = []session.Summary{{ID: "sess-7files", CWD: ws}}

	host := &Host{OpenReviewPanel: func(string, string, string, string, string, filechanges.Summary) {}}
	tt := ui.NewTester(func() {
		p := kit.PlumePalette(true, theme.AccentBlue, 0)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(40, 28, 24, 28)).Children(func() {
				BuildDeliveryCard(a, host, view, "delivery-7", view.Messages[1:])
			})
		})
	}, 720, 480)
	tt.Frame()

	m := locales.In("")
	titleText := m.DeliveryCardTitle(7)
	showMoreText := m.DeliveryShowMoreFiles(2)
	collapseText := m.DeliveryCollapseFiles()

	// 1. 默认单行收起态：不露出任何文件，也不露出二级展开栏。
	if !tt.HasText(titleText) {
		t.Fatalf("应渲染顶栏标题 %q，texts=%q", titleText, tt.Texts())
	}
	if tt.HasText("file1.go") || tt.HasText(showMoreText) {
		t.Fatalf("默认单行收起态不应渲染文件行或二级展开栏，texts=%q", tt.Texts())
	}

	// 2. 点击顶栏：展开列表但默认仅展示前 5 行 + 底部「展开其余 2 个文件」。
	if err := tt.Click(titleText); err != nil {
		t.Fatalf("点击顶栏展开失败：%v", err)
	}
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "07_dark_7files_first5", tt)

	for _, want := range []string{"file1.go", "file2.go", "file3.go", "file4.go", "file5.go", showMoreText} {
		if !tt.HasText(want) {
			t.Fatalf("展开 7 文件交付卡后应显示 %q，texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("file6.go") || tt.HasText("file7.go") {
		t.Fatalf("超过 5 个文件时首次展开应折叠第 6/7 个文件，texts=%q", tt.Texts())
	}
	// 真渲染像素防回归：局部 theme.With(dark) 懒挂载展开后，文件名应沿用深色 Ink 高亮前景而非脱出作用域变黑。
	f1Rect, okF1 := tt.Find("file1.go")
	if !okF1 {
		t.Fatalf("找不到 file1.go 坐标，texts=%q", tt.Texts())
	}
	img7 := tt.Image()
	peakLuma := 0.0
	for y := int(f1Rect.Y); y < int(f1Rect.Y+f1Rect.H); y++ {
		for x := int(f1Rect.X); x < int(f1Rect.X+f1Rect.W); x++ {
			c := img7.RGBAAt(x, y)
			luma := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			if luma > peakLuma {
				peakLuma = luma
			}
		}
	}
	if peakLuma < 150 {
		t.Fatalf("深色局部主题下懒挂载文件行 file1.go 前景应明亮可读，peakLuma=%.1f rect=%+v", peakLuma, f1Rect)
	}

	// 3. 点击底部「展开其余 2 个文件」：露出第 6、7 行，按钮切换为「收起文件列表」。
	if err := tt.Click(showMoreText); err != nil {
		t.Fatalf("点击二级展开失败：%v", err)
	}
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "08_dark_7files_all7", tt)

	if !tt.HasText("file6.go") || !tt.HasText("file7.go") || !tt.HasText(collapseText) {
		t.Fatalf("点击二级展开后应露出全部 7 个文件及收起按钮，texts=%q", tt.Texts())
	}

	// 4. 点击底部「收起文件列表」回到前 5 行。
	if err := tt.Click(collapseText); err != nil {
		t.Fatalf("点击二级收起失败：%v", err)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.HasText("file6.go") || !tt.HasText("file5.go") || !tt.HasText(showMoreText) {
		t.Fatalf("点击二级收起后应回到前 5 行与展开按钮，texts=%q", tt.Texts())
	}

	// 5. 再次点击顶栏整张卡片收起回单行。
	if err := tt.Click(titleText); err != nil {
		t.Fatalf("点击顶栏整卡收起失败：%v", err)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if tt.HasText("file1.go") || tt.HasText(showMoreText) {
		t.Fatalf("点击顶栏后应整卡收起为单行摘要栏，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestSpliceAgentStatusGroupsPlacesCapsuleBeforeItemTailAndFooter(t *testing.T) {
	t.Run("running_round_status_before_standalone_tail", func(t *testing.T) {
		items := []state.TranscriptItem{
			{Kind: state.ItemUser, Key: "u0", RoundIdx: 0},
			{Kind: state.ItemToolGroup, Key: "tgrp-0", RoundIdx: 0},
			{Kind: state.ItemTail, Key: "transcript-tail", RoundIdx: -1},
		}
		groups := []stateplugins.TranscriptStatusGroup{
			{RoundIdx: 0, GroupKey: "r0", TaskIDs: []string{"sa-1"}},
		}
		got, _ := SpliceAgentStatusGroups(items, "sess-1", 0, 1, false, groups)
		if len(got) != 4 || got[2].Kind != state.ItemAgentStatus || got[3].Kind != state.ItemTail {
			t.Fatalf("运行态状态胶囊必须位于 ItemTail 之前，got=%+v", got)
		}
	})

	t.Run("ungrouped_status_before_standalone_tail", func(t *testing.T) {
		items := []state.TranscriptItem{
			{Kind: state.ItemUser, Key: "u0", RoundIdx: 0},
			{Kind: state.ItemTail, Key: "transcript-tail", RoundIdx: -1},
		}
		groups := []stateplugins.TranscriptStatusGroup{
			{RoundIdx: -1, GroupKey: "", TaskIDs: []string{"sa-1"}},
		}
		got, _ := SpliceAgentStatusGroups(items, "sess-1", 0, 1, false, groups)
		if len(got) != 3 || got[1].Kind != state.ItemAgentStatus || got[2].Kind != state.ItemTail {
			t.Fatalf("未分组状态胶囊必须位于 ItemTail 之前，got=%+v", got)
		}
	})

	t.Run("idle_round_status_before_footer_and_delivery", func(t *testing.T) {
		items := []state.TranscriptItem{
			{Kind: state.ItemUser, Key: "u0", RoundIdx: 0},
			{Kind: state.ItemReply, Key: "reply-1", RoundIdx: 0},
			{Kind: state.ItemFooter, Key: "footer-1", RoundIdx: 0},
			{Kind: state.ItemDelivery, Key: "delivery-t1-1", RoundIdx: 0},
		}
		groups := []stateplugins.TranscriptStatusGroup{
			{RoundIdx: 0, GroupKey: "r0", TaskIDs: []string{"sa-1"}},
		}
		got, _ := SpliceAgentStatusGroups(items, "sess-1", 0, 1, false, groups)
		if len(got) != 5 || got[2].Kind != state.ItemAgentStatus || got[3].Kind != state.ItemFooter || got[4].Kind != state.ItemDelivery {
			t.Fatalf("非 busy 态状态胶囊必须位于 ItemFooter 与 ItemDelivery 之前，got=%+v", got)
		}
	})
}

func TestHydrateRestoredReviewPanelsForwardsDeliverySummaryToHost(t *testing.T) {
	a := &state.App{}
	sum := filechanges.Summary{
		Files: []filechanges.ChangedFile{{Path: "/repo/a.go", DisplayPath: "a.go", Added: 2}},
	}
	var gotSID, gotTurnKey string
	var gotSum filechanges.Summary
	var gotUndoing bool
	h := &Host{
		SyncDeliveryReviewSummary: func(sessionID, turnKey string, s filechanges.Summary, undoing bool) {
			gotSID, gotTurnKey, gotSum, gotUndoing = sessionID, turnKey, s, undoing
		},
	}
	hydrateRestoredReviewPanels(a, h, "sess-r:delivery-t1-3", &statewf.DeliveryEntry{SessionID: "sess-r", Summary: sum, Undoing: true})
	if gotSID != "sess-r" || gotTurnKey != "sess-r:delivery-t1-3" || len(gotSum.Files) != 1 || !gotUndoing {
		t.Fatalf("水合完成应转发给 Host.SyncDeliveryReviewSummary，got sid=%q key=%q files=%d undoing=%v", gotSID, gotTurnKey, len(gotSum.Files), gotUndoing)
	}
}

func TestDeliveryCardCountsOmitZero(t *testing.T) {
	p := kit.PlumePalette(false, theme.AccentBlue, 0)
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			buildDeliveryCounts(theme.Reader(), 1, 0, 12)
		})
	}, 200, 40)
	defer tt.Close()
	tt.Frame()
	joined := strings.Join(tt.Texts(), " ")
	if !strings.Contains(joined, "+1") || strings.Contains(joined, "0") {
		t.Fatalf("交付卡增删行统计应省略 −0：got=%q", tt.Texts())
	}
}
