// panel_review_context_menu_test.go 回归测试审核面板 DiffStream 文件行右键上下文菜单（打开/系统定位/复制路径/撤销）。
package preview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestReviewDiffUpdatesForBatchWidthAndTheme(t *testing.T) {
	a := &state.App{}
	a.Prefs.DiffSplit = true
	v := newView(a, &Host{PlumeEditorTheme: func(_ theme.Palette, bg s.Color) *editor.Theme {
		return &editor.Theme{Background: bg}
	}})
	st := &ReviewTabState{DiffStates: map[string]*editor.DiffState{}}
	before, after := "旧行", "新行"
	file := filechanges.ChangedFile{Path: "sample.txt", Before: &before, After: &after}
	wide := ui.NewSignal(true)
	pal := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.Bind(pal)
		v.buildReviewDiffBody(1, st, file, "review-row", ui.NewMemo(wide.Get))
	}, 900, 480)
	t.Cleanup(tester.Close)
	tester.Frame()
	ds := st.DiffStates[file.Path]
	if ds.Layout != editor.DiffSplit || ds.Wrap {
		t.Fatal("初次挂载应分栏且不换行")
	}
	c.Post(func() {
		wrap := true
		a.Prefs.DiffWrap = &wrap
		a.Signals.Notify(kit.DomainPanel, kit.DomainPanel, kit.DomainSettings)
	})
	tester.Frame()
	if !ds.Wrap {
		t.Error("面板与设置合批后换行未生效")
	}
	wide.Set(false)
	tester.Frame()
	if ds.Layout != editor.DiffUnified {
		t.Error("变窄后应切为统一视图")
	}
	dark := theme.Compute(true, theme.AccentBlue, 0.5)
	pal.Set(dark)
	tester.Frame()
	if ds.Theme.Background != dark.Shell {
		t.Error("仅切换主题后编辑器仍为旧色")
	}
	assertPreviewSignalHygiene(t, tester)
}

func TestReviewPaneFileItemRightClickOpensContextMenu(t *testing.T) {
	dir := t.TempDir()
	absPath := filepath.Join(dir, "src", "app.go")
	before, after := "package src\n", "package src\n// updated\n"

	a := &state.App{}
	var undoCalled bool
	h := &Host{
		RequestDeliveryUndo: func(_, _, _, singlePath string, ids []string) {
			if singlePath == "src/app.go" && len(ids) == 1 && ids[0] == "chg-1" {
				undoCalled = true
			}
		},
	}
	rst := &ReviewTabState{
		SessionID: "s1",
		CWD:       dir,
		TurnKey:   "s1:1",
		Summary: filechanges.Summary{
			Files: []filechanges.ChangedFile{{
				Path: absPath, DisplayPath: "src/app.go",
				Added: 1, Removed: 0, CanUndo: true, ChangeIDs: []string{"chg-1"},
				Before: &before, After: &after,
			}},
		},
		OpenFiles: map[string]bool{},
	}
	h.setReviewState(1, rst)
	ref := statewf.PanelTabRef{ID: 1, Kind: string(state.PanelReview)}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")
	v := newView(a, h)

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildReviewPane(ref)
	}, 640, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 右键文件行右侧元数据区（落在 head 上、避开内层 toggle ButtonBase）触发 DiffStream OnRightClick -> 渲染审核文件右键菜单。
	b, ok := tester.Find("M")
	if !ok {
		t.Fatalf("审核面板未渲染状态徽标，texts=%v", tester.Texts())
	}
	tester.RightClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})

	for _, want := range []string{
		m.MdContextOpenInFiles(),
		m.PreviewOpenDefault(),
		m.SettingsRevealInFinder(),
		m.MdContextCopyRelPath(),
		m.MdContextCopyAbsPath(),
		m.DeliveryUndoButton(),
	} {
		if _, found := tester.Find(want); !found {
			t.Fatalf("审核面板右键菜单缺少条目 %q，texts=%v", want, tester.Texts())
		}
	}

	// 点击「撤销」菜单项验证回调触发并关闭菜单。
	if err := tester.Click(m.DeliveryUndoButton()); err != nil {
		t.Fatalf("点击右键菜单撤销项失败：%v", err)
	}
	if !undoCalled {
		t.Fatal("点击审核右键菜单撤销项应触发 RequestDeliveryUndo")
	}
	assertPreviewSignalHygiene(t, tester)
}

func TestReviewPaneNarrowWidthDefaultsUnifiedAndRemountsOnThresholdCross(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 1; i <= 10; i++ {
		oldB.WriteString("  keep_line: same_value\n")
		newB.WriteString("  keep_line: same_value\n")
	}
	oldB.WriteString("  - name: long-deleted-line-192.0.2.100-overflow-check\n")
	oldB.WriteString("    uuid: 11111111-2222-3333-4444-555555555555\n")
	for i := 1; i <= 3; i++ {
		oldB.WriteString("  - IP-CIDR,198.51.100.10/32,DIRECT,no-resolve\n")
		newB.WriteString("  - IP-CIDR,198.51.100.10/32,DIRECT,no-resolve\n")
	}
	before, after := oldB.String(), newB.String()
	deletedOnly := "deleted content\n"

	makeReview := func(h *Host, id int, path, oldStr, newStr string, isDeleted bool) (*ReviewTabState, statewf.PanelTabRef) {
		bCopy, aCopy := oldStr, newStr
		rst := &ReviewTabState{
			SessionID: "s-narrow",
			CWD:       "/tmp/demo",
			Summary: filechanges.Summary{
				Files: []filechanges.ChangedFile{{
					Path: path, DisplayPath: filepath.Base(path),
					Removed: 2, IsDeleted: isDeleted,
					Before: &bCopy, After: &aCopy,
				}},
			},
			OpenFiles: map[string]bool{path: true},
		}
		h.setReviewState(id, rst)
		return rst, statewf.PanelTabRef{ID: id, Kind: string(state.PanelReview)}
	}

	// 1. 窄宽（680px < 720px）且 Prefs.DiffSplit=true：首帧即走统一视图，工具栏隐藏分栏按钮且无旧侧残留。
	wrap := true
	h := &Host{PlumeEditorTheme: func(_ theme.Palette, bg s.Color) *editor.Theme {
		return &editor.Theme{Background: bg, Text: s.RGB(212, 212, 212), Deleted: s.RGB(248, 81, 73)}
	}}
	v := newView(&state.App{Prefs: state.Preferences{DiffSplit: true, DiffWrap: &wrap}}, h)
	pal := ui.NewSignal(theme.Compute(true, theme.AccentBlue, 0.5))
	widthSig := ui.NewSignal(float32(680))
	rst, ref := makeReview(h, 2, "/tmp/demo/config.yaml", before, after, false)

	tt := ui.NewTester(func() {
		theme.Bind(pal)
		ui.Box().Style(s.Width(widthSig.Get), s.Height(s.Fill)).Children(func() {
			v.buildReviewPane(ref)
		})
	}, 900, 640)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	ds := rst.DiffStates["/tmp/demo/config.yaml"]
	if ds == nil || ds.Layout != editor.DiffUnified {
		t.Fatalf("680px (<720px) 打开审核面板应保持统一视图，got=%v", ds)
	}
	if tt.HasText("分栏视图") {
		t.Fatalf("680px (<720px) 工具栏不应展示分栏切换按钮，texts=%q", tt.Texts())
	}
	if tt.HasText("旧文本") {
		t.Fatalf("统一视图下不应挂载旧侧编辑器，texts=%q", tt.Texts())
	}

	// 2. 拉宽至 820px（>=720px）应自动重建为分栏视图，同时挂载旧/新双侧编辑器。
	widthSig.Set(820)
	tt.Frame()
	tt.Frame()
	if ds.Layout != editor.DiffSplit || !tt.HasText("旧文本") || !tt.HasText("新文本") {
		t.Fatalf("拉宽至 820px 后应切换并重建为分栏视图，layout=%v texts=%q", ds.Layout, tt.Texts())
	}

	// 3. 再缩回 680px（<720px）应重建回统一视图并彻底卸载旧侧编辑器。
	widthSig.Set(680)
	tt.Frame()
	tt.Frame()
	if ds.Layout != editor.DiffUnified || tt.HasText("旧文本") || !tt.HasText("新文本") {
		t.Fatalf("缩回 680px 后应重建为统一视图并卸载旧侧编辑器，layout=%v texts=%q", ds.Layout, tt.Texts())
	}
	assertPreviewSignalHygiene(t, tt)

	// 4. 纯删除文件即使在 820px 宽屏且 DiffSplit=true 下也应保持统一视图。
	delSt, delRef := makeReview(h, 3, "/tmp/demo/removed.yaml", deletedOnly, "", true)
	ttDel := ui.NewTester(func() {
		theme.Bind(pal)
		ui.Box().Style(s.Width(820), s.Height(s.Fill)).Children(func() {
			v.buildReviewPane(delRef)
		})
	}, 820, 480)
	t.Cleanup(ttDel.Close)
	ttDel.SetLocale("zh-Hans")
	ttDel.Frame()
	ttDel.Frame()
	if delDS := delSt.DiffStates["/tmp/demo/removed.yaml"]; delDS == nil || delDS.Layout != editor.DiffUnified {
		t.Fatalf("纯删除文件不应进入左右分栏，got=%v", delDS)
	}
	assertPreviewSignalHygiene(t, ttDel)
}

func TestPrepareRestoredReviewPanelHydratesFromSessionMessagesWhenOffscreen(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	mgr := filechanges.NewManager(dataDir)

	targetPath := filepath.Join(ws, "pkg", "hello.go")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(targetPath, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	after := "package pkg\nfunc Hello() {}\n"
	if err := os.WriteFile(targetPath, []byte(after), 0o644); err != nil {
		rel()
		t.Fatal(err)
	}
	ref := mgr.RecordAfterToolWrite("s-off", ws, targetPath, bPtr, bStat, after, warn)
	rel()

	a := &state.App{
		DataDir: dataDir,
		Views: map[string]*state.SessionView{
			"s-off": {
				Id: "s-off",
				Messages: []*state.ChatMessage{
					{Id: 1, Seq: 0, Mine: true, Text: "改下 hello.go", Done: true},
					{Id: 2, Seq: 1, Done: true, ToolCalls: []*state.ToolCallEntry{{Id: "tc-1", Name: "write", Done: true, Changes: ref}}},
				},
			},
		},
		RT: &state.Runtime{},
	}
	a.AgentRuntime.Workflow.FileChanges = mgr
	a.AgentRuntime.Workflow.EnsureInit()

	// 模拟重启冷恢复：Delivery.Entries 缓存为空（对应交付卡尚未滚动进视口），且保存的 TurnKey 带旧进程 msgID。
	st := &ReviewTabState{
		SessionID: "s-off",
		CWD:       ws,
		TurnKey:   "s-off:delivery-t1-999",
		OpenFiles: map[string]bool{},
	}
	PrepareRestoredReviewPanel(a, "s-off", st)
	if len(st.Summary.Files) != 1 || st.Summary.Files[0].DisplayPath != "pkg/hello.go" {
		t.Fatalf("离屏冷恢复审核面板应直接从会话消息回填变更摘要，实际=%+v", st.Summary.Files)
	}
}
