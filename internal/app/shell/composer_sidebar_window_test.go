package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	chattranscript "plume/internal/app/chat/transcript"
	deskbridge "plume/internal/app/desktop/bridge"
	deskmedia "plume/internal/app/desktop/media"
	deskupdater "plume/internal/app/desktop/updater"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// --- 输入框 @ / $ 补全菜单与展开 ---

func TestComposerAutocompleteSlashAtDollarAndExpand(t *testing.T) {
	// 1. 纯触发解析边界（含 email 不误触发）。
	if got := chatcomposer.ParseComposerTrigger("hello@example.com", -1); got.Kind != state.TriggerNone {
		t.Fatalf("邮箱不应触发 @ 补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("查看 @main", -1); got.Kind != state.TriggerAt || got.Query != "main" {
		t.Fatalf("词首 @ 应触发文件补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("  /cl", -1); got.Kind != state.TriggerSlash || got.Query != "cl" {
		t.Fatalf("行首 / 应触发命令补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("用 $my", -1); got.Kind != state.TriggerDollar || got.Query != "my" {
		t.Fatalf("词首 $ 应触发技能补全：got=%+v", got)
	}

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	// 准备带文件、自定义命令、本地技能的临时项目。
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "alpha.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmdDir := filepath.Join(workDir, ".plume", "commands")
	if err := os.MkdirAll(cmdDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "summarize.md"), []byte("---\ndescription: 汇总要点\n---\n请用三条要点总结：$ARGUMENTS\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(workDir, ".plume", "skills", "code-audit")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: code-audit\ndescription: 安全审计检查清单\n---\n# Code Audit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	if proj == nil {
		t.Fatal("添加项目失败")
	}
	s1 := seedTestSession(t, h, "旧架构讨论", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "讨论分屏设计"}}, Timestamp: time.Now().UnixMilli() - 5000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()

	// 2. 在已有会话输入框键入 /cl -> 弹出 /clear 菜单 -> 首次 Enter 仅补全，再按 Enter 执行回到新对话。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("/cl")
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || !h.tester.HasText("/clear") {
		t.Fatalf("输入 /cl 应弹出 /clear 补全菜单：open=%v texts=%q", h.app.Composer.Ac.Open, h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if h.app.Composer.Input != "/clear " || h.app.CurrentID != s1.ID {
		t.Fatalf("未打全 /cl 按 Enter 应仅补全为 \"/clear \" 且留在原会话：input=%q currentID=%q", h.app.Composer.Input, h.app.CurrentID)
	}
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("确认 /clear 后应回到新对话，实际 currentID=%q", h.app.CurrentID)
	}
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, proj.ID)

	// 3. 输入 @al 扫描工作区文件并点击补全。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("@al")
	h.tester.Frame()
	h.applyUntil("工作区文件扫描完成", func() bool { return !h.app.Composer.Ac.FileCacheLoading && len(h.app.Composer.Ac.Files) > 0 })
	h.tester.Frame()
	if !h.tester.HasText("alpha.go") {
		t.Fatalf("输入 @al 应列出 alpha.go，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("alpha.go"); err != nil {
		t.Fatalf("点击补全项 alpha.go 失败：%v", err)
	}
	h.tester.Frame()
	if !strings.Contains(h.app.Composer.Input, "@alpha.go") {
		t.Fatalf("点击后应插入 @alpha.go，实际 input=%q", h.app.Composer.Input)
	}

	// 4. 输入 $code 触发本地技能补全，以及自定义 /summarize + $code-audit + @session:<id> 发送展开。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("$code")
	h.tester.Frame()
	h.applyUntil("技能扫描完成", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Skills) > 0 })
	h.tester.Frame()
	if !h.tester.HasText("$code-audit") {
		t.Fatalf("输入 $code 应列出 $code-audit，画面上是 %q", h.tester.Texts())
	}

	expanded, handled := chatcomposer.ExpandComposerText(&h.app.App, &h.app.chat.composer, "/summarize 这次改了什么 $code-audit @session:"+s1.ID)
	if handled {
		t.Fatal("自定义命令不应被当作 /clear 吞掉")
	}
	if !strings.Contains(expanded, "请用三条要点总结：这次改了什么") {
		t.Fatalf("自定义命令应展开 $ARGUMENTS，实际=%q", expanded)
	}
	if !strings.Contains(expanded, "<referenced_skills>") || !strings.Contains(expanded, "SKILL.md") {
		t.Fatalf("$code-audit 应注入技能路径提示，实际=%q", expanded)
	}
	if !strings.Contains(expanded, "<referenced_sessions>") || !strings.Contains(expanded, "session://"+s1.ID) {
		t.Fatalf("@session 引用应注入历史会话上下文，实际=%q", expanded)
	}
}

// --- 侧栏拖拽排序、项目列表设置、父子嵌套与项目悬停卡 ---

func TestSidebarProjectSessionOrderingAndParentChildNesting(t *testing.T) {
	h := newHarness(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	pA := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirA)
	pB := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dirB)
	if pA == nil || pB == nil {
		t.Fatal("添加两个项目失败")
	}

	// 1. 项目排序重排并落盘。
	sidebarproj.MoveProject(&h.app.App, 0, 1)
	if h.app.Projects[0].ID != pB.ID || h.app.Projects[1].ID != pA.ID {
		t.Fatalf("moveProject(0,1) 后项目顺序错误：%+v", h.app.Projects)
	}
	// 放回原序并给 pA 造 3 条会话（含 1 条由 s1 分叉出的子会话）。
	sidebarproj.MoveProject(&h.app.App, 1, 0)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	createInProj := func(title string, createdOffset int64) session.Summary {
		s, err := h.store.CreateInProject(ctx, pA.ID, pA.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.store.Append(ctx, s.ID, llm.Message{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: title}},
			Timestamp: now - createdOffset,
		}); err != nil {
			t.Fatal(err)
		}
		s, err = h.store.Rename(ctx, s.ID, title)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s1 := createInProj("主会话一", 30_000)
	s2 := createInProj("主会话二", 20_000)
	forked, err := h.store.Fork(ctx, s1.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if forked.ForkedFrom != s1.ID {
		t.Fatalf("Fork 应记录 ForkedFrom=%q，实际 %q", s1.ID, forked.ForkedFrom)
	}
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.notifyAll()
	h.settle()

	// 2. 验证同组父子嵌套与折叠展开。
	_, byProj, _ := sidebarsess.GroupedSidebarSessions(&h.app.App, &h.app.sidebar.sessions)
	tree := sidebarsess.BuildSessionTree(byProj[pA.ID])
	if len(tree) != 2 {
		t.Fatalf("同组 3 条会话（1 条分叉）应聚为 2 个根节点，实际 %d", len(tree))
	}
	var parentNode state.SessionTreeNode
	for _, n := range tree {
		if n.Summary.ID == s1.ID {
			parentNode = n
		}
	}
	if len(parentNode.Children) != 1 || parentNode.Children[0].ID != forked.ID {
		t.Fatalf("分叉会话应嵌套在主会话一下：%+v", parentNode)
	}
	if !h.tester.HasText(forked.Title) {
		t.Fatalf("默认展开嵌套子会话，应可见 %q，画面=%q", forked.Title, h.tester.Texts())
	}
	// 折叠父会话，子会话隐藏；直接打开子会话时应自动展开。
	sidebarsess.ToggleParentSessionCollapsed(&h.app.App, s1.ID)
	h.settle()
	if h.tester.HasText(forked.Title) {
		t.Fatalf("折叠父节点后子会话应隐藏，画面=%q", h.tester.Texts())
	}
	h.app.sessions.OpenSession(forked.ID)
	h.settle()
	if sidebarsess.IsParentSessionCollapsed(&h.app.App, s1.ID) || !h.tester.HasText(forked.Title) {
		t.Fatalf("切进子会话时应自动展开父节点，collapsed=%v", sidebarsess.IsParentSessionCollapsed(&h.app.App, s1.ID))
	}

	// 3. 项目内会话手动拖拽重排并持久化。
	rootIDs := []string{tree[0].Summary.ID, tree[1].Summary.ID}
	sidebarproj.ReorderProjectSession(&h.app.App, &h.app.sidebar.projects, pA.ID, rootIDs, 0, 1)
	if h.app.Projects[0].SortMode != "manual" || len(h.app.Projects[0].SessionOrder) != 2 || h.app.Projects[0].SessionOrder[0] != rootIDs[1] {
		t.Fatalf("reorderProjectSession 后手动排序未生效：%+v", h.app.Projects[0])
	}
	_, byProj2, _ := sidebarsess.GroupedSidebarSessions(&h.app.App, &h.app.sidebar.sessions)
	tree2 := sidebarsess.BuildSessionTree(byProj2[pA.ID])
	if tree2[0].Summary.ID != rootIDs[1] {
		t.Fatalf("手动排序后首项应为 %q，实际 %q", rootIDs[1], tree2[0].Summary.ID)
	}
	// 验证新会话排在手动顺序最前。
	s3 := createInProj("全新会话三", 1000)
	h.app.Sessions = append([]session.Summary{s3}, h.app.Sessions...)
	_, byProj3, _ := sidebarsess.GroupedSidebarSessions(&h.app.App, &h.app.sidebar.sessions)
	tree3 := sidebarsess.BuildSessionTree(byProj3[pA.ID])
	if tree3[0].Summary.ID != s3.ID {
		t.Fatalf("手动排序模式下新会话应排在最前，实际首项=%q", tree3[0].Summary.ID)
	}
	// 切换全局排序方式后，已手动排序的项目随之重置。
	sidebarproj.SetGlobalProjectSortMode(&h.app.App, "created")
	if h.app.Projects[0].SortMode != "" || h.app.Prefs.ResolvedProjectSortMode() != "created" {
		t.Fatalf("切换全局排序应清除项目单独覆写：proj=%q global=%q", h.app.Projects[0].SortMode, h.app.Prefs.ResolvedProjectSortMode())
	}

	// 4. 校验项目持久化文件写回包含 SessionOrder。
	var loadedProjs []project.Project
	var loadErr error
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		loadedProjs, loadErr = project.Load(h.app.DataDir)
		return loadErr == nil && len(loadedProjs) == 2 && len(loadedProjs[0].SessionOrder) == 2
	}) {
		t.Fatalf("projects.json 应持久化 SessionOrder：loaded=%+v err=%v", loadedProjs, loadErr)
	}
	_ = s2
}

// --- 按会话面板状态与重启持久化 ---

func TestPerSessionPanelPersistence(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1280, 760)
	h.settle()

	workDir := t.TempDir()
	sampleFile := filepath.Join(workDir, "readme.txt")
	if err := os.WriteFile(sampleFile, []byte("hello panel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	now := time.Now().UnixMilli()
	sA := seedTestSession(t, h, "会话A", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 A 内容"}}, Timestamp: now - 4000},
	})
	sB := seedTestSession(t, h, "会话B", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 B 内容"}}, Timestamp: now - 3000},
	})
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, sA.ID, proj.ID)

	// 1. 在会话 A 打开文件预览面板；切到会话 B 时面板独立收起；切回会话 A 恢复原标签。
	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("加载 A", func() bool { return !h.app.CurrentView().Loading })
	h.settle()

	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, sampleFile)
	h.settle()
	if tabs := h.panelTabs(); !h.app.panelCtrl.IsPanelOpen() || len(tabs) != 1 || tabs[0].Kind != string(state.PanelPreview) {
		t.Fatalf("会话 A 应打开文件预览标签：open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(tabs))
	}

	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("加载 B", func() bool { return !h.app.CurrentView().Loading })
	h.settle()
	if tabs := h.panelTabs(); h.app.panelCtrl.IsPanelOpen() || len(tabs) != 0 {
		t.Fatalf("会话 B 尚未打开面板，切到 B 后应独立收起：open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(tabs))
	}

	h.app.sessions.OpenSession(sA.ID)
	h.settle()
	if tabs := h.panelTabs(); !h.app.panelCtrl.IsPanelOpen() || len(tabs) != 1 || tabs[0].Kind != string(state.PanelPreview) {
		t.Fatalf("切回会话 A 应恢复文件预览面板：open=%v tabs=%d", h.app.panelCtrl.IsPanelOpen(), len(tabs))
	}

	// 2. 模拟重启：新建 app 实例载入 preferences.json，切到 sA 自动恢复文件预览标签页。
	var reloadedPrefs state.Preferences
	var reloadErr error
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		reloadedPrefs, reloadErr = state.LoadPreferences(h.app.DataDir)
		if reloadErr != nil {
			return false
		}
		savedA, ok := reloadedPrefs.PanelSessions[sA.ID]
		if !ok || !savedA.Open || len(savedA.Tabs) != 1 {
			return false
		}
		var blob struct {
			FilePath string `json:"filePath"`
		}
		return json.Unmarshal(savedA.Tabs[0].RestoreBlob, &blob) == nil && filepath.Clean(blob.FilePath) == filepath.Clean(sampleFile)
	}) {
		t.Fatalf("preferences.json 应保存会话 A 的面板标签：prefs=%+v err=%v", reloadedPrefs.PanelSessions, reloadErr)
	}
	app2 := newApp(h.app.DataDir, h.store, reloadedPrefs, func(fn func()) { h.updates <- fn })
	t.Cleanup(app2.close)
	app2.Sessions = h.app.Sessions
	app2.sessions.OpenSession(sA.ID)
	snap2 := app2.panelCtrl.LayoutSnapshot(sA.ID)
	if !app2.panelCtrl.IsPanelOpen() || len(snap2.Tabs) != 1 || snap2.Tabs[0].Kind != string(state.PanelPreview) {
		t.Fatalf("重启后切回会话 A 应恢复文件预览面板：open=%v tabs=%d", app2.panelCtrl.IsPanelOpen(), len(snap2.Tabs))
	}
	h.applyUntil("重启后加载会话和预览", func() bool {
		return !app2.CurrentView().Loading && filepath.Clean(panelpreview.TabTooltip(&app2.panels.preview, snap2.Tabs[0], locales.In("zh-Hans"))) == filepath.Clean(sampleFile)
	})
}

// --- 会话独立窗口与面板独立窗口 ---

type fakePopoutWindow struct {
	opts        mygo.WindowOptions
	focused     int
	closed      bool
	alwaysOnTop bool
	onClosed    []func()
}

func (w *fakePopoutWindow) Focus()                 { w.focused++ }
func (w *fakePopoutWindow) IsFocused() bool        { return false }
func (w *fakePopoutWindow) SetAlwaysOnTop(on bool) { w.alwaysOnTop = on }
func (w *fakePopoutWindow) Update(fn func())       { fn() }
func (w *fakePopoutWindow) Bounds() mygo.Rectangle {
	return mygo.Rectangle{X: w.opts.X, Y: w.opts.Y, Width: w.opts.Width, Height: w.opts.Height}
}
func (w *fakePopoutWindow) OnClose(fn func(e *mygo.CloseEvent)) func() {
	return func() {}
}
func (w *fakePopoutWindow) OnClosed(fn func()) func() {
	w.onClosed = append(w.onClosed, fn)
	return func() {}
}
func (w *fakePopoutWindow) Close() {
	if w.closed {
		return
	}
	w.closed = true
	for _, fn := range w.onClosed {
		fn()
	}
}

func TestPopoutSessionAndPanelWindows(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	var created []*fakePopoutWindow
	mainFocused := 0
	h.app.Host.FocusMainWindow = func() { mainFocused++ }
	h.app.Host.MainWindowBounds = func() mygo.Rectangle { return mygo.Rectangle{X: 100, Y: 80, Width: 1200, Height: 760} }
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		fw := &fakePopoutWindow{opts: opts}
		created = append(created, fw)
		return fw
	}

	s1 := seedTestSession(t, h, "独立窗会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "独立窗口里的消息"}}, Timestamp: time.Now().UnixMilli() - 2000},
	})
	h.settle()

	// 1. 打开会话独立窗口：错开主窗口 (52, 52)，重复打开仅 Focus 不新建。
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s1.ID)
	h.applyUntil("加载独立窗会话", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	if len(created) != 1 || created[0].opts.X != 152 || created[0].opts.Y != 132 {
		t.Fatalf("应新建错开 (52,52) 的会话独立窗口：len=%d opts=%+v", len(created), created[0].opts)
	}
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s1.ID)
	if len(created) != 1 || created[0].focused != 1 {
		t.Fatalf("同一会话再次打开应复用并 Focus 已有窗口：len=%d focused=%d", len(created), created[0].focused)
	}
	sw := h.app.SessionWindows[s1.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.Frame()
	if !swTester.HasText("独立窗会话") || !swTester.HasText("独立窗口里的消息") {
		t.Fatalf("独立会话窗口应渲染标题和消息，画面上是 %q", swTester.Texts())
	}
	// 点击置顶与在主窗口中打开。
	if err := swTester.Click("置顶窗口"); err != nil {
		t.Fatalf("点击置顶失败：%v", err)
	}
	if !created[0].alwaysOnTop {
		t.Fatal("点击置顶应开启 AlwaysOnTop")
	}
	if err := swTester.Click("在主窗口中打开"); err != nil {
		t.Fatalf("点击在主窗口中打开失败：%v", err)
	}
	if !created[0].closed || h.app.CurrentID != s1.ID || mainFocused == 0 {
		t.Fatalf("收回主窗口应关闭独立窗并聚焦主窗口：closed=%v cur=%q focused=%d", created[0].closed, h.app.CurrentID, mainFocused)
	}

	// 2. 弹出面板独立窗口并收回主窗口。
	workDir := t.TempDir()
	f := filepath.Join(workDir, "note.md")
	_ = os.WriteFile(f, []byte("# Hello Popout\n"), 0o600)
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, f)
	activeTab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("打开预览后应有激活标签")
	}
	tabID := activeTab.ID
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, tabID)
	pws := deskwin.PopoutPanelWindows(&h.app.desktop.windows)
	if len(h.panelTabs()) != 0 || h.app.panelCtrl.IsPanelOpen() || len(pws) != 1 {
		t.Fatalf("弹出唯一面板标签后主面板应收起并创建面板独立窗：tabs=%d open=%v pws=%d", len(h.panelTabs()), h.app.panelCtrl.IsPanelOpen(), len(pws))
	}
	pw := pws[0]
	pwTester := ui.NewTester(func() { deskwin.BuildPanelWindowView(&h.app.App, &h.app.desktop.windows, pw) }, 720, 560)
	pwTester.Frame()
	if !pwTester.HasText("note.md") {
		t.Fatalf("独立面板窗应显示面板标题 note.md，画面上是 %q", pwTester.Texts())
	}
	if err := pwTester.Click("收回主窗口"); err != nil {
		t.Fatalf("点击收回主窗口失败：%v", err)
	}
	dockedActive, dockedOK := h.activePanelTab()
	if len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)) != 0 || !h.app.panelCtrl.IsPanelOpen() || len(h.panelTabs()) != 1 || !dockedOK || dockedActive.ID != tabID {
		t.Fatalf("收回后原标签应回到主面板并展开：pws=%d open=%v tabs=%d", len(deskwin.PopoutPanelWindows(&h.app.desktop.windows)), h.app.panelCtrl.IsPanelOpen(), len(h.panelTabs()))
	}
}

// --- 自动更新、开机自启与托盘最近会话 ---

type fakeRelease struct {
	version string
	notes   string
	err     error
}

func (r fakeRelease) Version() string { return r.version }
func (r fakeRelease) Notes() string   { return r.notes }
func (r fakeRelease) Install(_ context.Context, progress func(downloaded, total int64)) error {
	if progress != nil {
		progress(50, 100)
		progress(100, 100)
	}
	return r.err
}

type fakeAppUpdater struct {
	enabled    bool
	release    state.UpdateRelease
	err        error
	relaunched bool
}

func (u *fakeAppUpdater) Enabled() bool { return u.enabled }
func (u *fakeAppUpdater) Check(_ context.Context) (state.UpdateRelease, error) {
	return u.release, u.err
}
func (u *fakeAppUpdater) Relaunch() { u.relaunched = true }

func TestUpdaterOpenAtLoginAndRecentSessionsTray(t *testing.T) {
	h := newHarness(t)
	fu := &fakeAppUpdater{
		enabled: true,
		release: fakeRelease{version: "0.2.0", notes: "新增多窗口与自动更新支持"},
	}
	h.app.Host.Updater = fu
	loginOn := false
	trayRefreshes := 0
	h.app.Host.OpenAtLogin = func() bool { return loginOn }
	h.app.Host.SetOpenAtLogin = func(v bool) error { loginOn = v; return nil }
	h.app.Host.RefreshTray = func() { trayRefreshes++ }

	// 1. 触发检查更新 -> 发现新版本 -> 活动栏出现更新提示圆点 -> 下载安装 -> 就绪重启。
	deskupdater.OpenAboutAndCheckUpdates(&h.app.App)
	h.applyUntil("检查更新完成", func() bool { return h.app.Host.Upd.Status == state.UpdateAvailable })
	h.settle()
	if !deskupdater.HasUpdateIndicator(&h.app.App) {
		t.Fatal("发现新版本后活动栏应显示更新圆点")
	}
	if !h.tester.HasText("新增多窗口与自动更新支持") || !h.tester.HasText("下载并安装") {
		t.Fatalf("关于页应显示更新内容和下载按钮，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("下载并安装"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("下载安装完成", func() bool { return h.app.Host.Upd.Status == state.UpdateReady })
	h.settle()
	if err := h.tester.Click("重启后更新"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !deskupdater.IsRelaunchConfirmOpen(&h.app.App) || fu.relaunched {
		t.Fatalf("点击重启后更新应先弹二次确认且尚未重启：confirm=%v relaunched=%v", deskupdater.IsRelaunchConfirmOpen(&h.app.App), fu.relaunched)
	}
	if err := h.tester.Click("确认重启并更新"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !fu.relaunched {
		t.Fatal("确认二次弹窗后应触发 updater.Relaunch")
	}

	// 2. 常规设置页滚动到底部切换「开机时启动」，联动刷新托盘菜单。
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.settle()
	h.tester.Scroll(ui.Point{X: 600, Y: 400}, 0, 1400)
	h.settle()
	h.tester.Scroll(ui.Point{X: 600, Y: 400}, 0, 800)
	h.settle()
	swInfo, ok := h.tester.AccessByRole(ui.RoleSwitch, "开机时启动")
	if !ok {
		t.Fatalf("常规页应显示开机时启动开关，当前节点：%v", h.tester.AccessAll())
	}
	h.tester.ClickAt(ui.Point{X: swInfo.Bounds.X + swInfo.Bounds.W/2, Y: swInfo.Bounds.Y + swInfo.Bounds.H/2})
	h.settle()
	if !loginOn || trayRefreshes == 0 {
		t.Fatalf("切换开机自启应更新状态并刷新托盘：loginOn=%v refreshes=%d", loginOn, trayRefreshes)
	}

	// 3. 托盘「最近会话」列表过滤归档并按更新时间倒序截断。
	now := time.Now().UnixMilli()
	gotRecent := deskbridge.RecentSessionsForTray([]session.Summary{
		{ID: "a", Title: "最早", UpdatedAt: now - 3000},
		{ID: "b", Title: "已归档", Archived: true, UpdatedAt: now},
		{ID: "c", Title: "最新", UpdatedAt: now - 1000},
		{ID: "d", Title: "次新", UpdatedAt: now - 2000},
	}, 2)
	if len(gotRecent) != 2 || gotRecent[0].ID != "c" || gotRecent[1].ID != "d" {
		t.Fatalf("recentSessionsForTray 排序与过滤不正确：%+v", gotRecent)
	}
}

func TestSettingsGeneralScrollCachesOpenAtLogin(t *testing.T) {
	h := newHarness(t)
	loginOn := false
	readCalls := 0
	trayReadValue := false
	h.app.Host.OpenAtLogin = func() bool {
		readCalls++
		return loginOn
	}
	h.app.Host.SetOpenAtLogin = func(v bool) error {
		loginOn = v
		return nil
	}
	h.app.Host.RefreshTray = func() {
		trayReadValue = deskupdater.IsOpenAtLogin(&h.app.App)
	}

	// 进入常规设置页：仅查询一次系统开机启动状态。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.settle()
	if readCalls != 1 {
		t.Fatalf("首次进入常规设置页应仅查询 1 次 openAtLogin，实际 %d 次", readCalls)
	}

	// 连续上下滚动多帧：不得再次触发系统查询。
	for _, dy := range []float32{80, 80, 80, 80, -100, -100} {
		h.tester.Scroll(ui.Point{X: 500, Y: 400}, 0, dy)
		h.settle()
	}
	if readCalls != 1 {
		t.Fatalf("常规设置页滚动期间不应重复查询 openAtLogin，实际共调用 %d 次", readCalls)
	}

	// 滚动到底部切换开关：直接更新缓存并让托盘命中新状态，不额外查询。
	for range 3 {
		h.tester.Scroll(ui.Point{X: 500, Y: 400}, 0, 360)
		h.settle()
	}
	swInfo, ok := h.tester.AccessByRole(ui.RoleSwitch, "开机时启动")
	if !ok {
		t.Fatalf("常规页应显示开机时启动开关")
	}
	h.tester.ClickAt(ui.Point{X: swInfo.Bounds.X + swInfo.Bounds.W/2, Y: swInfo.Bounds.Y + swInfo.Bounds.H/2})
	h.settle()
	if !loginOn || !trayReadValue || readCalls != 1 {
		t.Fatalf("切换开关应更新状态且复用缓存：loginOn=%v trayReadValue=%v readCalls=%d", loginOn, trayReadValue, readCalls)
	}

	// 离开常规页后（如切到外观页或关闭设置），外部修改了系统登录项，再次进入常规页应重新同步一次。
	h.app.Settings.SettingsSection = state.SecAppearance
	h.notifyAll()
	h.settle()
	loginOn = false
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.settle()
	if readCalls != 2 {
		t.Fatalf("重新进入常规设置页应刷新 1 次 openAtLogin，实际共调用 %d 次", readCalls)
	}
	if deskupdater.IsOpenAtLogin(&h.app.App) {
		t.Fatalf("重新进入常规设置页后应同步到外部变更后的状态 false")
	}
	if readCalls != 2 {
		t.Fatalf("读取已缓存状态不应增加查询次数，实际 %d 次", readCalls)
	}
}

func TestSidebarGroupsAndTranscriptItemsCache(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{
		{ID: "s1", Title: "会话一", UpdatedAt: now - 2000, CreatedAt: now - 2000},
		{ID: "s2", Title: "会话二", Pinned: true, UpdatedAt: now - 1000, CreatedAt: now - 1000},
	}

	g1 := sidebarsess.SidebarGroups(&h.app.App, &h.app.sidebar.sessions)
	g2 := sidebarsess.SidebarGroups(&h.app.App, &h.app.sidebar.sessions)
	if g1 != g2 || len(g1.Pinned) != 1 || len(g1.Loose) != 1 || &g1.Loose[0] != &g2.Loose[0] {
		t.Fatalf("侧栏分组未命中缓存：g1=%p g2=%p", g1, g2)
	}
	prevLoosePtr := &g1.Loose[0]
	h.app.Sessions[0].Title = "会话一（改名）"
	g3 := sidebarsess.SidebarGroups(&h.app.App, &h.app.sidebar.sessions)
	if &g3.Loose[0] == prevLoosePtr || g3.Loose[0].Title != "会话一（改名）" {
		t.Fatalf("修改会话标题后侧栏分组缓存应立即失效并反映新标题：%q", g3.Loose[0].Title)
	}

	// 工具参数缓存与转录项缓存（含 append itemSlack 不写脏缓存）。
	tc := &state.ToolCallEntry{
		Id:    "tc-1",
		Name:  "bash",
		Input: json.RawMessage(`{"command":"git status"}`),
		Done:  true,
	}
	if cat := tc.Category(); cat != "explore" {
		t.Fatalf("只读 bash 分类应为 explore，实际 %q", cat)
	}
	tc.Input = json.RawMessage(`{"command":"rm -rf tmp"}`)
	if cat := tc.Category(); cat != "terminal" {
		t.Fatalf("input 变更后工具分类缓存应失效为 terminal，实际 %q", cat)
	}

	view := &state.SessionView{
		Id: "v1",
		Messages: []*state.ChatMessage{
			{Id: 1, Mine: true, Text: "hello", CreatedAt: time.Now()},
			{Id: 2, Mine: false, Text: "world", Done: true, ToolCalls: []*state.ToolCallEntry{tc}, CreatedAt: time.Now()},
		},
	}
	items1 := chattranscript.SessionTranscriptItemsCached(view, false, false)
	items2 := chattranscript.SessionTranscriptItemsCached(view, false, false)
	if len(items1) == 0 || &items1[0] != &items2[0] {
		t.Fatalf("转录项未命中缓存：len=%d", len(items1))
	}
	withSlack := append(items1, state.TranscriptItem{Kind: state.ItemSlack, Key: "slack"})
	if len(withSlack) != len(items2)+1 || len(view.TranscriptCacheItems) != len(items2) {
		t.Fatalf("向返回值 append 不应污染缓存切片")
	}
	view.Messages = append(view.Messages, &state.ChatMessage{Id: 3, Mine: true, Text: "next", CreatedAt: time.Now()})
	items3 := chattranscript.SessionTranscriptItemsCached(view, false, false)
	if len(items3) <= len(items2) {
		t.Fatalf("追加消息后转录项缓存应失效重建：old=%d new=%d", len(items2), len(items3))
	}
}

func TestMediaBitmapAsyncLoadAndLRUEviction(t *testing.T) {
	// 1. LRU 容量上限淘汰最旧项并保留热点项。
	var cache state.MediaBitmapCache
	b1 := &ui.Bitmap{}
	b2 := &ui.Bitmap{}
	b3 := &ui.Bitmap{}
	b4 := &ui.Bitmap{}
	cache.Put("a", b1, 3)
	cache.Put("b", b2, 3)
	cache.Put("c", b3, 3)
	if got, ok := cache.Get("a"); !ok || got != b1 {
		t.Fatalf("get(a) 应命中并刷新热度")
	}
	cache.Put("d", b4, 3)
	if cache.Len() != 3 {
		t.Fatalf("LRU 缓存条目数应限制为 3，实际 %d", cache.Len())
	}
	if _, ok := cache.Get("b"); ok {
		t.Fatalf("最久未访问的 b 应被淘汰")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatalf("刚访问过的 a 不应被淘汰")
	}

	// 2. 磁盘上已有但未在内存缓存的图片应异步加载，不阻塞主线程，完成后可命中。
	h := newHarness(t)
	raw := makeDemoPNG(t, 40, 40, color.RGBA{30, 120, 210, 255}, color.RGBA{10, 60, 140, 255})
	if err := os.MkdirAll(deskmedia.MediaDir(&h.app.App), 0o700); err != nil {
		t.Fatal(err)
	}
	diskName := "async-disk-img.png"
	if err := os.WriteFile(filepath.Join(deskmedia.MediaDir(&h.app.App), diskName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	bmp, loading := deskmedia.MediaBitmapState(&h.app.App, diskName)
	if bmp != nil || !loading {
		t.Fatalf("未缓存图片首次访问应返回异步加载中：bmp=%v loading=%v", bmp, loading)
	}
	h.applyUntil("等待图片异步解码完成", func() bool {
		got, still := deskmedia.MediaBitmapState(&h.app.App, diskName)
		return got != nil && !still
	})
}

func TestComposerExpandEmptyCacheAvoidsRescanAndAsyncSessionRef(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	cwd := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, cwd)

	// 预热空工作区扩展缓存后，含 $ 的普通消息不应触发磁盘扫描。
	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("等待空工作区扩展预热完成", func() bool {
		return !h.app.Composer.Ac.ExtCacheLoading && !h.app.Composer.Ac.ExtCacheAt.IsZero()
	})
	if _, needsIO := chatcomposer.CaptureComposerExpandSnapshot(&h.app.App, "预算 $100 查看 $HOME"); needsIO {
		t.Fatalf("空扩展缓存已预热后，含 $ 普通消息不应再触发同步或异步扫盘")
	}

	// 含 @session:<id> 的消息走后台查库展开并正确发出。
	s1 := seedTestSession(t, h, "被引用的历史对话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "之前排查过登录项卡顿"}}, Timestamp: time.Now().UnixMilli() - 5000},
	})
	if _, needsIO := chatcomposer.CaptureComposerExpandSnapshot(&h.app.App, "继续分析 @session:"+s1.ID); !needsIO {
		t.Fatalf("引用有效 @session:<id> 时应标记需要后台查库展开")
	}

	h.app.turns.SendFromComposer("继续分析 @session:" + s1.ID)
	go func() {
		h.model.next <- "好的"
		close(h.model.next)
	}()
	h.applyUntil("等待后台展开并完成发送", func() bool {
		v := h.app.CurrentView()
		if v == nil || len(v.Messages) < 2 {
			return false
		}
		return strings.Contains(v.Messages[0].Text, "<referenced_sessions>") &&
			strings.Contains(v.Messages[0].Text, "之前排查过登录项卡顿") &&
			v.Messages[1].Done
	})
}

func TestVirtualizedSecondaryListsRenderAndInteract(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()

	// 1. 已归档页：80 条归档会话在虚拟列表下正常渲染、搜索与滚动。
	for i := 0; i < 80; i++ {
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID:           fmt.Sprintf("arch-%02d", i),
			Title:        fmt.Sprintf("归档会话 %02d", i),
			Archived:     true,
			MessageCount: i + 1,
			UpdatedAt:    now - int64(i)*1000,
		})
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("未归属项目") {
		t.Fatalf("已归档页应默认按项目折叠分组展示，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("全部展开"); err != nil {
		t.Fatalf("点击已归档页全部展开失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("归档会话 00") {
		t.Fatalf("已归档虚拟列表展开后应渲染首屏条目，画面上是 %q", h.tester.Texts())
	}
	h.tester.Scroll(ui.Point{X: 600, Y: 420}, 0, 240)
	h.settle()
	h.app.Settings.ArchivedQuery = "归档会话 79"
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("归档会话 79") {
		t.Fatalf("归档搜索过滤应命中第 79 条，画面上是 %q", h.tester.Texts())
	}
	h.app.Settings.SettingsOpen = false
	h.app.Settings.ArchivedQuery = ""
	h.notifyAll()

	// 2. 项目文件树虚拟化：展开目录与滚动正常。
	projDir := t.TempDir()
	for i := 0; i < 40; i++ {
		_ = os.WriteFile(filepath.Join(projDir, fmt.Sprintf("file_%02d.go", i)), []byte("package demo\n"), 0o644)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)
	panelfiles.OpenFilesPanel(&h.app.App, &h.app.panels.files)
	h.applyUntil("等待文件树根目录加载", func() bool {
		if _, ok := h.findPanelTab(state.PanelFiles); !ok {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("file_00.go")
	})
	h.settle()
	if !h.tester.HasText("file_00.go") {
		t.Fatalf("虚拟化文件树应渲染首屏文件，画面上是 %q", h.tester.Texts())
	}

	// 3. Git 改动列表虚拟化：大量暂存与未暂存改动可渲染并滚动。
	gitDir := initTempGitRepo(t)
	_ = os.MkdirAll(filepath.Join(gitDir, "pkg"), 0o755)
	for i := 0; i < 40; i++ {
		rel := fmt.Sprintf("pkg/mod_%02d.go", i)
		_ = os.WriteFile(filepath.Join(gitDir, rel), []byte("package pkg\n"), 0o644)
	}
	gitAdd := exec.Command("git", "add", "pkg")
	gitAdd.Dir = gitDir
	if out, err := gitAdd.CombinedOutput(); err != nil {
		t.Fatalf("git add failed: %v\n%s", err, out)
	}
	gitCommit := exec.Command("git", "commit", "-m", "add 40 files")
	gitCommit.Dir = gitDir
	if out, err := gitCommit.CombinedOutput(); err != nil {
		t.Fatalf("git commit failed: %v\n%s", err, out)
	}
	for i := 0; i < 40; i++ {
		rel := fmt.Sprintf("pkg/mod_%02d.go", i)
		_ = os.WriteFile(filepath.Join(gitDir, rel), []byte("package pkg\n// modified\n"), 0o644)
	}
	stageArgs := append([]string{"add"}, func() []string {
		out := make([]string, 0, 15)
		for i := 0; i < 15; i++ {
			out = append(out, fmt.Sprintf("pkg/mod_%02d.go", i))
		}
		return out
	}()...)
	gitStage := exec.Command("git", stageArgs...)
	gitStage.Dir = gitDir
	if out, err := gitStage.CombinedOutput(); err != nil {
		t.Fatalf("git stage failed: %v\n%s", err, out)
	}
	panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, gitDir)
	h.applyUntil("等待 40 项 Git 改动渲染", func() bool {
		h.tester.Frame()
		return h.tester.HasText("mod_00.go")
	})
	h.settle()
	if !h.tester.HasText("mod_00.go") {
		t.Fatalf("虚拟化 Git 列表应渲染改动项，画面上是 %q", h.tester.Texts())
	}

	// 4. 独立会话窗口虚拟化：30 条消息可正常渲染。
	view := &state.SessionView{Id: "pop-1"}
	for i := 0; i < 30; i++ {
		view.Messages = append(view.Messages, &state.ChatMessage{
			Id:        i + 1,
			Mine:      i%2 == 0,
			Text:      fmt.Sprintf("弹窗消息 %02d", i),
			Done:      true,
			CreatedAt: time.Now(),
		})
	}
	h.app.Views["pop-1"] = view
	sw := &state.SessionPopoutWindow{SessionID: "pop-1"}
	popTester := ui.NewTester(func() {
		deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw)
	}, 760, 560)
	for range 4 {
		popTester.Frame()
	}
	if !popTester.HasText("弹窗消息 29") {
		t.Fatalf("独立会话窗虚拟列表应跟底显示末尾消息，画面上是 %q", popTester.Texts())
	}
}
