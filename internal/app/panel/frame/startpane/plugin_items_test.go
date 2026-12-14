// plugin_items_test.go 验证开始页通过纯 L2 StartPaneEntry 聚合插件通用摘要条目、全量 Kind 分区映射、
// 会话作用域隔离、安全路径/会话/槽位/动作点击路由以及无头渲染搜索与零响应式违例。
package startpane_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/frame/startpane"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/session"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func mustDecodeStartPaneSurface(t *testing.T, owner, gen, sid string, rev uint64, docJSON string) pluginsurface.Surface {
	t.Helper()
	surf := pluginsurface.Surface{
		Owner:      owner,
		OwnerName:  owner,
		Generation: gen,
		SessionID:  sid,
		Revision:   rev,
	}
	if err := json.Unmarshal([]byte(docJSON), &surf.Document); err != nil {
		t.Fatalf("unmarshal start_pane_item document: %v", err)
	}
	return surf
}

func findSectionByID(t *testing.T, sections []startpane.SectionSnapshot, id startpane.SectionID) startpane.SectionSnapshot {
	t.Helper()
	for _, sec := range sections {
		if sec.ID == id {
			return sec
		}
	}
	t.Fatalf("section %q not found", id)
	return startpane.SectionSnapshot{}
}

func hasItemTitle(sec startpane.SectionSnapshot, title string) bool {
	for _, it := range sec.Items {
		if it.Title == title {
			return true
		}
	}
	return false
}

func TestCollectAllSectionsMergesPluginStartPaneItemsAndKinds(t *testing.T) {
	ps := pluginsurface.NewState(nil)
	ps.SetSurfaces([]pluginsurface.Surface{
		mustDecodeStartPaneSurface(t, "plugin.alpha", "gen-1", "sess-1", 1, `{
			"schemaVersion": 1,
			"slot": "start_pane_item",
			"id": "review-intent-sess-1",
			"startPaneItem": {
				"id": "review-intent-sess-1",
				"kind": "review",
				"title": "审阅简报",
				"subtitle": "review/intent.md",
				"badge": "3 个文件",
				"icon": "search",
				"tone": "info",
				"targetPath": "review/intent.md",
				"sessionId": "sess-1",
				"actionId": "open_intent",
				"order": 10
			}
		}`),
		mustDecodeStartPaneSurface(t, "plugin.alpha", "gen-1", "sess-other", 1, `{
			"schemaVersion": 1,
			"slot": "start_pane_item",
			"id": "review-intent-other",
			"startPaneItem": {
				"id": "review-intent-other",
				"kind": "review",
				"title": "其他会话简报",
				"sessionId": "sess-other",
				"order": 10
			}
		}`),
	})

	a := &state.App{
		PluginSurfaces: ps,
		Views:          map[string]*state.SessionView{},
	}

	cb := startpane.CollectCallbacks{
		PluginStartItems: []pluginsurface.StartPaneEntry{
			// 与 a.PluginSurfaces 重复的条目应被去重。
			{Owner: "plugin.alpha", DocumentID: "review-intent-sess-1", ID: "review-intent-sess-1", Kind: "review", Title: "审阅简报"},
			{Owner: "plugin.git", DocumentID: "pr-1", ID: "pr-1", Kind: "pr", Title: "PR #101"},
			{Owner: "plugin.git", DocumentID: "pr-2", ID: "pr-2", Kind: "pull_request", Title: "PR #102"},
			{Owner: "plugin.sub", DocumentID: "sub-1", ID: "sub-1", Kind: "subagent", Title: "子代理分析"},
			{Owner: "plugin.sub", DocumentID: "task-1", ID: "task-1", Kind: "task", Title: "后台验证任务"},
			{Owner: "plugin.side", DocumentID: "side-1", ID: "side-1", Kind: "side_chat", Title: "侧边追问"},
			{Owner: "plugin.doc", DocumentID: "doc-1", ID: "doc-1", Kind: "document", Title: "架构文档"},
			{Owner: "plugin.web", DocumentID: "lnk-1", ID: "lnk-1", Kind: "link", Title: "参考链接"},
			{Owner: "plugin.misc", DocumentID: "art-1", ID: "art-1", Kind: "custom_report", Title: "自定义产物"},
		},
	}

	sections := startpane.CollectAllSections(a, nil, nil, "sess-1", t.TempDir(), state.StartPanePluginSnapshot{}, cb)

	prSec := findSectionByID(t, sections, startpane.SectionPullRequests)
	if !hasItemTitle(prSec, "PR #101") || !hasItemTitle(prSec, "PR #102") || prSec.TotalCount != 2 {
		t.Fatalf("SectionPullRequests mismatch: %+v", prSec)
	}
	subSec := findSectionByID(t, sections, startpane.SectionSubagents)
	if !hasItemTitle(subSec, "子代理分析") || !hasItemTitle(subSec, "后台验证任务") {
		t.Fatalf("SectionSubagents mismatch: %+v", subSec)
	}
	sideSec := findSectionByID(t, sections, startpane.SectionSideQuestions)
	if !hasItemTitle(sideSec, "侧边追问") {
		t.Fatalf("SectionSideQuestions mismatch: %+v", sideSec)
	}
	docSec := findSectionByID(t, sections, startpane.SectionDocuments)
	if !hasItemTitle(docSec, "审阅简报") || !hasItemTitle(docSec, "架构文档") {
		t.Fatalf("SectionDocuments mismatch: %+v", docSec)
	}
	if hasItemTitle(docSec, "其他会话简报") {
		t.Fatalf("cross-session item leaked into sess-1 SectionDocuments")
	}
	// 去重校验：审阅简报只应出现一次。
	briefCount := 0
	for _, it := range docSec.Items {
		if it.Title == "审阅简报" {
			briefCount++
		}
	}
	if briefCount != 1 {
		t.Fatalf("duplicate plugin start pane item not deduped: count=%d", briefCount)
	}
	linkSec := findSectionByID(t, sections, startpane.SectionLinks)
	if !hasItemTitle(linkSec, "参考链接") {
		t.Fatalf("SectionLinks mismatch: %+v", linkSec)
	}
	artSec := findSectionByID(t, sections, startpane.SectionArtifacts)
	if !hasItemTitle(artSec, "自定义产物") {
		t.Fatalf("SectionArtifacts mismatch: %+v", artSec)
	}
}

func TestStartPanePluginItemsRenderSearchAndClickRouting(t *testing.T) {
	cwd := t.TempDir()
	dataDir := t.TempDir()
	const sid = "sess-click-1"
	scratchRoot := filepath.Join(dataDir, "scratch", sid)
	if err := os.MkdirAll(filepath.Join(scratchRoot, "review"), 0o755); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	intentFile := filepath.Join(scratchRoot, "review", "intent.md")
	if err := os.WriteFile(intentFile, []byte("# Brief\n"), 0o600); err != nil {
		t.Fatalf("write intent.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(cwd, "docs"), 0o755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	cwdDocFile := filepath.Join(cwd, "docs", "guide.md")
	if err := os.WriteFile(cwdDocFile, []byte("# Guide\n"), 0o600); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}

	var (
		previewPaths   []string
		openedSessions []string
		openedSlots    []string
		triggeredIDs   []string
	)

	a := &state.App{
		DataDir:        dataDir,
		PluginSurfaces: pluginsurface.NewState(nil),
		Views:          map[string]*state.SessionView{},
	}
	cb := startpane.CollectCallbacks{
		OpenFilePreview: func(p string) { previewPaths = append(previewPaths, p) },
		OpenSession:     func(id string) { openedSessions = append(openedSessions, id) },
		OpenPluginSlot:  func(pid, slotID string) { openedSlots = append(openedSlots, pid+"/"+slotID) },
		TriggerStartPaneItem: func(e pluginsurface.StartPaneEntry) error {
			triggeredIDs = append(triggeredIDs, e.ID+":"+e.ActionID)
			return nil
		},
		PluginStartItems: []pluginsurface.StartPaneEntry{
			{
				Owner: "plugin.a", DocumentID: "brief-1", ID: "brief-1", Kind: "review",
				Title: "审阅意图简报", Subtitle: "review/intent.md", TargetPath: "review/intent.md",
				TargetSessionID: sid, ActionID: "open_intent", Icon: "search", Tone: pluginsurface.ToneInfo,
			},
			{
				Owner: "plugin.b", DocumentID: "doc-cwd", ID: "doc-cwd", Kind: "document",
				Title: "工作区文档", TargetPath: "docs/guide.md",
			},
			{
				Owner: "plugin.bad", DocumentID: "doc-bad", ID: "doc-bad", Kind: "document",
				Title: "越权穿越路径", TargetPath: "../secret.txt", ActionID: "must_not_run",
			},
			{
				Owner: "plugin.peer", DocumentID: "peer-1", ID: "peer-1", Kind: "subagent",
				Title: "同伴会话任务", TargetSessionID: "sess-peer-2",
			},
			{
				Owner: "plugin.slot", DocumentID: "slot-1", ID: "slot-1", Kind: "artifact",
				Title: "打开扩展面板", TargetSlotID: "metrics-panel",
			},
			{
				Owner: "plugin.act", DocumentID: "act-1", ID: "act-1", Kind: "artifact",
				Title: "触发自定义动作", TargetSessionID: sid, ActionID: "run_export",
			},
		},
	}

	sections := startpane.CollectAllSections(a, nil, nil, sid, cwd, state.StartPanePluginSnapshot{}, cb)

	// 验证所有 6 条路由点击分支（路径安全解析、拒绝穿越、会话跳转、槽位打开、动作回退）。
	clickByTitle := func(secID startpane.SectionID, title string) {
		sec := findSectionByID(t, sections, secID)
		for _, it := range sec.Items {
			if it.Title == title {
				if it.OnClick == nil {
					t.Fatalf("item %q has nil OnClick", title)
				}
				it.OnClick()
				return
			}
		}
		t.Fatalf("item %q not found in section %q", title, secID)
	}

	clickByTitle(startpane.SectionDocuments, "审阅意图简报")
	clickByTitle(startpane.SectionDocuments, "工作区文档")
	clickByTitle(startpane.SectionDocuments, "越权穿越路径")
	clickByTitle(startpane.SectionSubagents, "同伴会话任务")
	clickByTitle(startpane.SectionArtifacts, "打开扩展面板")
	clickByTitle(startpane.SectionArtifacts, "触发自定义动作")

	if len(previewPaths) != 2 || previewPaths[0] != intentFile || previewPaths[1] != cwdDocFile {
		t.Fatalf("previewPaths = %v, want [%q, %q]", previewPaths, intentFile, cwdDocFile)
	}
	if len(openedSessions) != 1 || openedSessions[0] != "sess-peer-2" {
		t.Fatalf("openedSessions = %v, want [sess-peer-2]", openedSessions)
	}
	if len(openedSlots) != 1 || openedSlots[0] != "plugin.slot/metrics-panel" {
		t.Fatalf("openedSlots = %v, want [plugin.slot/metrics-panel]", openedSlots)
	}
	// 审阅意图简报已由 OpenFilePreview 直接处理，不应重复触发 ActionID；越权路径不应触发；仅 act-1 应触发。
	if len(triggeredIDs) != 1 || triggeredIDs[0] != "act-1:run_export" {
		t.Fatalf("triggeredIDs = %v, want [act-1:run_export]", triggeredIDs)
	}

	// 无头渲染与实时搜索过滤验证（零 Untracked/OwnedWrites/StaticEffects）。
	st := &state.StartPaneState{}
	spPrefs := prefs.StartPanePrefs{}
	rev := ui.NewSignal[uint64](0)
	data := startpane.ViewData{
		ScrollKey: "test-plugin-start-scroll",
		Sections:  sections,
		Reduced:   true,
	}
	host := startpane.Host{
		Revision:            rev,
		IsSectionHidden:     func(id startpane.SectionID) bool { return spPrefs.IsSectionHidden(string(id)) },
		ToggleSectionHidden: func(id startpane.SectionID) { spPrefs = spPrefs.ToggleSectionHidden(string(id)) },
		ShowAllSections:     func() { spPrefs = spPrefs.ShowAllSections() },
		HiddenCount:         func() int { return spPrefs.HiddenCount() },
	}
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	localeReady := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Show(localeReady, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				startpane.Build(st, data, host)
			})
		})
	}, 820, 760)
	tester.SetLocale("zh-Hans")
	localeReady.Set(true)
	tester.Frame()
	tester.Frame()
	assertNoReactiveIssues(t, tester)

	if !tester.HasText("审阅意图简报") || !tester.HasText("同伴会话任务") {
		t.Fatalf("rendered startpane missing plugin items")
	}

	// 实时搜索过滤：输入「审阅」后仅保留匹配条目。
	st.Query = "审阅"
	rev.Set(rev.Peek() + 1)
	tester.Frame()
	assertNoReactiveIssues(t, tester)
	if !tester.HasText("审阅意图简报") {
		t.Fatalf("matching plugin item disappeared after search")
	}
	if tester.HasText("同伴会话任务") {
		t.Fatalf("non-matching plugin item remained visible after search")
	}
}

func TestStartPanePluginItemsRejectSymlinkEscapes(t *testing.T) {
	cwd := t.TempDir()
	dataDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write outside secret: %v", err)
	}

	const sid = "sess-symlink-guard"
	scratchRoot := filepath.Join(dataDir, "scratch", sid)
	if err := os.MkdirAll(filepath.Join(scratchRoot, "review"), 0o755); err != nil {
		t.Fatalf("mkdir scratch review dir: %v", err)
	}
	intentFile := filepath.Join(scratchRoot, "review", "intent.md")
	if err := os.WriteFile(intentFile, []byte("# Safe Brief\n"), 0o600); err != nil {
		t.Fatalf("write intent.md: %v", err)
	}

	// 构造各类软链逃逸：文件软链、工作区文件软链、祖先目录软链+不存在文件、悬空软链、软链环。
	for _, pair := range [][2]string{
		{outsideSecret, filepath.Join(scratchRoot, "escape_file.md")},
		{outsideSecret, filepath.Join(cwd, "cwd_escape.md")},
		{outsideDir, filepath.Join(scratchRoot, "review", "escape_dir")},
		{outsideDir, filepath.Join(cwd, "cwd_escape_dir")},
		{filepath.Join(outsideDir, "nonexistent.txt"), filepath.Join(scratchRoot, "dangling.md")},
		{filepath.Join(outsideDir, "nonexistent_cwd.txt"), filepath.Join(cwd, "dangling_cwd.md")},
		{"loop_b", filepath.Join(scratchRoot, "loop_a")},
		{"loop_a", filepath.Join(scratchRoot, "loop_b")},
		{"intent.md", filepath.Join(scratchRoot, "review", "safe_alias.md")},
	} {
		if err := os.Symlink(pair[0], pair[1]); err != nil {
			t.Fatalf("create symlink %s -> %s: %v", pair[1], pair[0], err)
		}
	}

	var (
		previewPaths []string
		triggeredIDs []string
	)
	a := &state.App{
		DataDir:        dataDir,
		PluginSurfaces: pluginsurface.NewState(nil),
		Views:          map[string]*state.SessionView{},
	}
	badItems := []struct {
		id, title, kind, targetPath string
	}{
		{"esc-file", "scratch 文件软链逃逸", "document", "escape_file.md"},
		{"esc-cwd-file", "cwd 文件软链逃逸", "document", "cwd_escape.md"},
		{"esc-anc-scratch", "scratch 祖先软链逃逸", "review", "review/escape_dir/future.md"},
		{"esc-anc-cwd", "cwd 祖先软链逃逸", "document", "cwd_escape_dir/future.md"},
		{"esc-dangling-scratch", "scratch 悬空软链逃逸", "document", "dangling.md"},
		{"esc-dangling-cwd", "cwd 悬空软链逃逸", "document", "dangling_cwd.md"},
		{"esc-loop", "软链环逃逸", "document", "loop_a"},
	}
	pluginItems := make([]pluginsurface.StartPaneEntry, 0, len(badItems)+1)
	for _, b := range badItems {
		pluginItems = append(pluginItems, pluginsurface.StartPaneEntry{
			Owner: "plugin.bad", DocumentID: b.id, ID: b.id, Kind: b.kind,
			Title: b.title, TargetPath: b.targetPath, ActionID: "must_not_run",
		})
	}
	pluginItems = append(pluginItems, pluginsurface.StartPaneEntry{
		Owner: "plugin.good", DocumentID: "safe-alias", ID: "safe-alias", Kind: "review",
		Title: "根内合法软链", TargetPath: "review/safe_alias.md",
	})

	cb := startpane.CollectCallbacks{
		OpenFilePreview: func(p string) { previewPaths = append(previewPaths, p) },
		TriggerStartPaneItem: func(e pluginsurface.StartPaneEntry) error {
			triggeredIDs = append(triggeredIDs, e.ID)
			return nil
		},
		PluginStartItems: pluginItems,
	}
	sections := startpane.CollectAllSections(a, nil, nil, sid, cwd, state.StartPanePluginSnapshot{}, cb)
	docSec := findSectionByID(t, sections, startpane.SectionDocuments)

	for _, it := range docSec.Items {
		if it.OnClick != nil {
			it.OnClick()
		}
	}

	wantSafe := filepath.Join(scratchRoot, "review", "safe_alias.md")
	if len(previewPaths) != 1 || previewPaths[0] != wantSafe {
		t.Fatalf("expected only in-root safe_alias.md to open preview, got previewPaths=%v want=[%q]", previewPaths, wantSafe)
	}
	if len(triggeredIDs) != 0 {
		t.Fatalf("blocked symlink escape items must not fall through to ActionID, got triggeredIDs=%v", triggeredIDs)
	}
}

func TestStartPaneDedupSubagentAndSideChatAndRouteSideSession(t *testing.T) {
	const parentSID = "sess-main-1"
	a := &state.App{
		PluginSurfaces: pluginsurface.NewState(nil),
		Views:          map[string]*state.SessionView{},
		Sessions: []session.Summary{
			{ID: "side-child-1", Title: "已有侧聊追问", Owner: "plume.side-chat", ParentSessionID: parentSID},
		},
	}
	var openedSide, openedSub []string
	cb := startpane.CollectCallbacks{
		OpenSideChatSession: func(pID, sID string) { openedSide = append(openedSide, pID+":"+sID) },
		OpenSubagentTask:    func(pID, tID string) { openedSub = append(openedSub, pID+":"+tID) },
		PluginStartItems: []pluginsurface.StartPaneEntry{
			// 与 snap.Subagents(sa-1) 重复的插件条目（sub_sa-1 / select_sa-1）应被去重。
			{Owner: "plume.subagents", ID: "sub_sa-1", Kind: "subagent", Title: "代码检查重复", TargetSessionID: parentSID, ActionID: "select_sa-1"},
			// 新的子代理条目应保留且点击路由到 OpenSubagentTask。
			{Owner: "plume.subagents", ID: "sub_sa-2", Kind: "subagent", Title: "独立子代理", TargetSessionID: parentSID, ActionID: "select_sa-2"},
			// 与宿主展开侧聊重复的汇总项与同 ID 项应被去重。
			{Owner: "plume.side-chat", ID: "side-chat-start", Kind: "side_chat", Title: "侧边聊天汇总", TargetSessionID: parentSID},
			{Owner: "plume.side-chat", ID: "side-side-child-1", Kind: "side_chat", Title: "重复侧聊", TargetSessionID: "side-child-1"},
			// 新侧聊条目点击应走 OpenSideChatSession 携带 sideSessionId，而非 OpenSession。
			{Owner: "plume.side-chat", ID: "side-side-child-2", Kind: "side_chat", Title: "新侧聊追问", TargetSessionID: "side-child-2"},
		},
	}
	plug := state.StartPanePluginSnapshot{
		Subagents: []state.StartPaneSubagentItem{
			{TaskID: "sa-1", SessionID: "sub-sess-1", Agent: "reviewer", Title: "代码检查"},
		},
	}

	sections := startpane.CollectAllSections(a, nil, nil, parentSID, t.TempDir(), plug, cb)
	subSec := findSectionByID(t, sections, startpane.SectionSubagents)
	if len(subSec.Items) != 2 {
		t.Fatalf("SectionSubagents dedup failed: want 2 items, got %d (%+v)", len(subSec.Items), subSec.Items)
	}
	subSec.Items[1].OnClick()
	if len(openedSub) != 1 || openedSub[0] != parentSID+":sa-2" {
		t.Fatalf("expected OpenSubagentTask(%s, sa-2), got %v", parentSID, openedSub)
	}

	sideSec := findSectionByID(t, sections, startpane.SectionSideQuestions)
	if len(sideSec.Items) != 2 {
		t.Fatalf("SectionSideQuestions dedup failed: want 2 items, got %d (%+v)", len(sideSec.Items), sideSec.Items)
	}
	sideSec.Items[1].OnClick()
	if len(openedSide) != 1 || openedSide[0] != parentSID+":side-child-2" {
		t.Fatalf("expected OpenSideChatSession(%s, side-child-2), got %v", parentSID, openedSide)
	}
}
