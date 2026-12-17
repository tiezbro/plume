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
	undoRect, okUndo := tt.Find(m.DeliveryUndoButton())
	reviewRect, okReview := tt.Find(m.DeliveryReviewButton())
	if !okUndo || !okReview || !(undoRect.X < reviewRect.X) {
		t.Fatalf("顶栏应先「撤销」再「审核」，undo=%+v(%v) review=%+v(%v) texts=%q", undoRect, okUndo, reviewRect, okReview, tt.Texts())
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
	saveDeliveryTestPNG(t, outDir, "02_light_hover_popover", tt)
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
	// 移走鼠标避免挡住后续展开按钮点击。
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// 展开更多文件 + 切深色主题。
	if err := tt.Click(m.DeliveryShowMoreFiles(1)); err != nil {
		t.Fatalf("点击展开其余文件失败：%v", err)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "03_light_expanded", tt)

	darkSig.Set(true)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "04_dark_expanded", tt)

	// 外部修改文件导致部分文件不可撤时，隐藏顶栏「撤销」按钮，保留「审核」。
	if err := os.WriteFile(firstPath, []byte("mode = 'external'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.AgentRuntime.Workflow.Delivery.Bump()
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	saveDeliveryTestPNG(t, outDir, "05_dark_no_undo", tt)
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
