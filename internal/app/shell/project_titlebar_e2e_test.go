// project_titlebar_e2e_test.go 验证项目新建对话与已有项目会话在顶栏的面包屑呈现、点击切换项目、退出项目归属与窄窗截断交互。
package shell

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func findTopBarText(h *harness, text string) (ui.Rect, bool) {
	for _, info := range h.tester.AccessAll() {
		if info.Name == text && info.Bounds.Y >= 0 && info.Bounds.Y+info.Bounds.H <= kit.MainToolbarHeight+2 {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func saveTitlebarShot(t *testing.T, h *harness, dir, name string) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir snapshot dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, h.tester.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", name, err)
	}
}

func TestProjectTitlebarBreadcrumbAndInteractions(t *testing.T) {
	h := newHarness(t)
	h.tester.SetLocale("zh-Hans")
	h.tester.SetTitleBar(ui.TitleBar{Height: 40, Left: 72})
	h.tester.Resize(1280, 820)
	shotDir := os.Getenv("PLUME_PROJECT_TITLEBAR_SHOTS")

	now := time.Now().UnixMilli()
	projGrid := project.Project{
		ID:      "proj-grid",
		Name:    "grid-production-platform",
		Path:    "/Users/kittors/Developer/boundless/国网/grid-production-platform",
		Folders: []string{"/Users/kittors/Developer/boundless/国网/grid-production-platform"},
	}
	projPlume := project.Project{
		ID:      "proj-plume",
		Name:    "plume",
		Path:    "/Users/kittors/Developer/opensource/plume",
		Folders: []string{"/Users/kittors/Developer/opensource/plume"},
	}
	h.app.Projects = []project.Project{projGrid, projPlume}
	sessPlume := seedTestSession(t, h, "SSH主机侧边栏插件化改造", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我重构 SSH 侧边栏"}}, Timestamp: now - 60_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已完成 SSH 主机左侧边栏重构与二级栏移除。"}}, StopReason: llm.StopDone, Timestamp: now - 10_000},
	})
	_ = seedTestSession(t, h, "普通自由聊天记录", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}, Timestamp: now - 120_000},
	})
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sessPlume.ID {
			h.app.Sessions[i].ProjectID = projPlume.ID
			h.app.Sessions[i].CWD = projPlume.Path
		}
	}
	h.app.sessions.OpenSession("")
	h.settle()

	m := locales.In("zh-Hans")

	// 1. 初始无项目空白欢迎页：顶栏无标题。
	if h.app.sessions.HasActiveChatTitle() {
		t.Fatal("初始无项目空白欢迎页顶栏不应显示标题")
	}

	// 2. 悬停侧栏项目 grid-production-platform 并点击「新建会话」按钮：顶栏应立即呈现「grid-production-platform / 新对话」。
	projRow, ok := h.tester.Find(m.SidebarProjectLabel(projGrid.Name))
	if !ok {
		t.Fatalf("找不到侧栏项目行 %q，texts=%q", projGrid.Name, h.tester.Texts())
	}
	h.tester.MoveTo(ui.Point{X: projRow.X + 24, Y: projRow.Y + projRow.H/2})
	h.settle()
	if err := h.tester.Click(m.SidebarProjectNewSessionLabel(projGrid.Name)); err != nil {
		t.Fatalf("点击项目新建会话按钮失败: %v", err)
	}
	h.settle()

	if h.app.CurrentID != "" || h.app.Prefs.SelectedProjectID != projGrid.ID {
		t.Fatalf("点击项目新建会话后应停在项目空白页：cur=%q selected=%q", h.app.CurrentID, h.app.Prefs.SelectedProjectID)
	}
	if !h.app.sessions.HasActiveChatTitle() {
		t.Fatal("项目内新建对话页顶栏应显示项目名称与新对话")
	}
	projRect, okProj := findTopBarText(h, m.WorkspaceProjectLabel(projGrid.Name))
	slashRect, okSlash := findTopBarText(h, "/")
	newChatRect, okTitle := findTopBarText(h, m.MenuNewChat())
	if !okProj || !okSlash || !okTitle {
		t.Fatalf("新建项目对话顶栏缺少面包屑片段：proj=%v slash=%v title=%v texts=%q", okProj, okSlash, okTitle, h.tester.Texts())
	}
	if !(projRect.X+projRect.W <= slashRect.X+1 && slashRect.X+slashRect.W <= newChatRect.X+1) {
		t.Fatalf("新建项目对话顶栏面包屑横向顺序错乱：proj=%v slash=%v title=%v", projRect, slashRect, newChatRect)
	}
	if _, hasMore := h.tester.Find(m.SidebarSessionActions()); hasMore {
		t.Fatal("未落库的项目新建对话不应显示「⋯」会话操作按钮")
	}
	// 移开指针收起侧栏悬停卡片后拍默认态，再悬停顶栏项目名拍悬停与路径 Tooltip 态。
	h.tester.MoveTo(ui.Point{X: 700, Y: 400})
	h.settle()
	saveTitlebarShot(t, h, shotDir, "01-new-project-chat-light.png")

	h.tester.MoveTo(ui.Point{X: projRect.X + projRect.W/2, Y: projRect.Y + projRect.H/2})
	h.tester.Advance(600 * time.Millisecond)
	h.settle()
	saveTitlebarShot(t, h, shotDir, "02-new-project-chat-hover-light.png")

	// 3. 点击顶栏项目名称：应在顶栏正下方弹出项目切换器，且点击另一个项目即时切换顶栏名称。
	if err := h.tester.Click(m.WorkspaceProjectLabel(projGrid.Name)); err != nil {
		t.Fatalf("点击顶栏项目名打开项目切换器失败: %v", err)
	}
	h.settle()
	if !h.app.Workspace.ProjectPickerOpen {
		t.Fatal("点击顶栏项目名称应打开项目选择器浮层")
	}
	pickerRect, okPicker := h.tester.Find(m.ProjectPickerLabel())
	if !okPicker {
		t.Fatalf("找不到项目选择器浮层，texts=%q", h.tester.Texts())
	}
	if pickerRect.Y < projRect.Y+projRect.H {
		t.Fatalf("顶栏触发的项目选择器应向下弹出而非向上截断：proj=%v picker=%v", projRect, pickerRect)
	}
	saveTitlebarShot(t, h, shotDir, "03-project-picker-open-light.png")

	var plumeItem ui.Rect
	foundPlumeItem := false
	for _, info := range h.tester.AccessAll() {
		if info.Name == projPlume.Name &&
			info.Bounds.X >= pickerRect.X && info.Bounds.X < pickerRect.X+pickerRect.W &&
			info.Bounds.Y >= pickerRect.Y && info.Bounds.Y < pickerRect.Y+pickerRect.H {
			plumeItem = info.Bounds
			foundPlumeItem = true
			break
		}
	}
	if !foundPlumeItem {
		t.Fatalf("项目选择器浮层中找不到 %q 菜单项，picker=%v", projPlume.Name, pickerRect)
	}
	h.tester.ClickAt(ui.Point{X: plumeItem.X + plumeItem.W/2, Y: plumeItem.Y + plumeItem.H/2})
	h.settle()
	if h.app.Workspace.ProjectPickerOpen || h.app.Prefs.SelectedProjectID != projPlume.ID {
		t.Fatalf("选择 plume 后应关闭选择器并切换项目：open=%v selected=%q", h.app.Workspace.ProjectPickerOpen, h.app.Prefs.SelectedProjectID)
	}
	if _, ok := findTopBarText(h, m.WorkspaceProjectLabel(projPlume.Name)); !ok {
		t.Fatalf("切换项目后顶栏应立即更新为 plume，texts=%q", h.tester.Texts())
	}

	// 3b. 再次点开顶栏项目名并点击「不在项目中工作」：应退出项目并回归无项目欢迎页。
	if err := h.tester.Click(m.WorkspaceProjectLabel(projPlume.Name)); err != nil {
		t.Fatalf("再次点击顶栏项目名失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click(m.WorkspaceNoProject()); err != nil {
		t.Fatalf("点击「不在项目中工作」失败: %v", err)
	}
	h.settle()
	if h.app.Prefs.SelectedProjectID != "" || h.app.sessions.HasActiveChatTitle() {
		t.Fatalf("选择不在项目中工作后应回到无项目空白欢迎页：selected=%q hasTitle=%v", h.app.Prefs.SelectedProjectID, h.app.sessions.HasActiveChatTitle())
	}

	// 4. 先重新选中 plume 新建会话，再点击侧栏顶部「+ 新对话」按钮：应清空项目选中态并回归无项目欢迎页。
	h.app.Prefs.SelectedProjectID = projPlume.ID
	h.settle()
	if !h.app.sessions.HasActiveChatTitle() {
		t.Fatal("选中 plume 项目后顶栏应显示项目面包屑")
	}
	if err := h.tester.Click(m.MenuNewChat()); err != nil {
		t.Fatalf("点击侧栏顶部新对话按钮失败: %v", err)
	}
	h.settle()
	if h.app.Prefs.SelectedProjectID != "" || h.app.sessions.HasActiveChatTitle() {
		t.Fatalf("点击侧栏顶部「+ 新对话」应回到无项目空白欢迎页：selected=%q hasTitle=%v", h.app.Prefs.SelectedProjectID, h.app.sessions.HasActiveChatTitle())
	}

	// 5. 打开项目已有对话：顶栏应呈现「plume / SSH主机侧边栏插件化改造」与右侧「⋯」按钮。
	h.app.sessions.OpenSession(sessPlume.ID)
	h.settle()
	pRect, okP := findTopBarText(h, projPlume.Name)
	sRect, okS := findTopBarText(h, "/")
	tRect, okT := findTopBarText(h, sessPlume.Title)
	moreRect, okMore := h.tester.Find(m.SidebarSessionActions())
	if !okP || !okS || !okT || !okMore {
		t.Fatalf("项目已有会话顶栏元素缺失：proj=%v slash=%v title=%v more=%v", okP, okS, okT, okMore)
	}
	if !(pRect.X+pRect.W <= sRect.X+1 && sRect.X+sRect.W <= tRect.X+1 && tRect.X+tRect.W <= moreRect.X+1) {
		t.Fatalf("项目已有会话顶栏顺序错乱：proj=%v slash=%v title=%v more=%v", pRect, sRect, tRect, moreRect)
	}
	saveTitlebarShot(t, h, shotDir, "04-existing-project-chat-light.png")

	// 深色模式渲染校验。
	h.tester.SetDark(true)
	h.settle()
	saveTitlebarShot(t, h, shotDir, "05-existing-project-chat-dark.png")
	h.tester.SetDark(false)
	h.settle()

	// 6. ⌘N 从项目会话触发应回到无项目空白欢迎页。
	h.tester.Key(ui.Cmd, ui.KeyN)
	h.settle()
	if h.app.CurrentID != "" || h.app.Prefs.SelectedProjectID != "" || h.app.sessions.HasActiveChatTitle() {
		t.Fatalf("⌘N 应切回无项目空白欢迎页：cur=%q selected=%q hasTitle=%v", h.app.CurrentID, h.app.Prefs.SelectedProjectID, h.app.sessions.HasActiveChatTitle())
	}

	// 7. 窄窗口 + 超长项目名 + 超长会话标题：面包屑整体截断让位，「⋯」按钮 28×28 完整可见且不越界。
	longProj := project.Project{
		ID:      "proj-long",
		Name:    "enterprise-ultra-long-workspace-monorepo-platform-name",
		Path:    "/tmp/enterprise-ultra-long-workspace-monorepo-platform-name",
		Folders: []string{"/tmp/enterprise-ultra-long-workspace-monorepo-platform-name"},
	}
	longSess := session.Summary{
		ID:           "s-long-1",
		Title:        "这是一段非常长的项目会话标题用于验证窄窗口下不会把右侧操作按钮挤出边界",
		ProjectID:    longProj.ID,
		CWD:          longProj.Path,
		MessageCount: 1,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	h.app.Projects = append(h.app.Projects, longProj)
	h.app.Sessions = append(h.app.Sessions, longSess)
	h.app.Views[longSess.ID] = &state.SessionView{Id: longSess.ID}
	h.app.sessions.OpenSession(longSess.ID)
	h.tester.Resize(460, 760)
	h.settle()

	longTitleRect, okLT := findTopBarText(h, longSess.Title)
	longMoreRect, okLM := h.tester.Find(m.SidebarSessionActions())
	if !okLT || !okLM {
		t.Fatalf("窄窗口下应保留长标题与会话操作按钮：title=%v more=%v", okLT, okLM)
	}
	if longMoreRect.W != 28 || longMoreRect.X+longMoreRect.W > 460+0.5 {
		t.Fatalf("窄窗口下「⋯」按钮应完整 28px 且不越界：more=%v", longMoreRect)
	}
	if longTitleRect.X+longTitleRect.W > longMoreRect.X+0.5 {
		t.Fatalf("窄窗口下长标题应截断让位给按钮：title=%v more=%v", longTitleRect, longMoreRect)
	}
	saveTitlebarShot(t, h, shotDir, "06-narrow-long-breadcrumb.png")
}

func TestTopRightMetersPlacedLeftOfEnvironmentToggle(t *testing.T) {
	h := newHarness(t)
	h.tester.SetLocale("zh-Hans")
	h.tester.SetTitleBar(ui.TitleBar{Height: 40, Left: 72})
	h.tester.Resize(1280, 820)

	meters := []stateplugins.RailMeterItem{
		{
			ID:       "ext:codex:quota",
			PluginID: "com.plumeai.codex",
			Title:    "Codex CLI",
			IconName: "openai",
			Order:    10,
			Rings:    []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 80}},
		},
		{
			ID:       "ext:gemini:quota",
			PluginID: "com.plumeai.gemini",
			Title:    "Gemini",
			IconName: "gemini",
			Order:    20,
			Rings:    []stateplugins.RailMeterRing{{Label: "每周配额", RemainingPercent: 90}},
		},
	}
	h.app.sidebar.rail.RailMeters = func() []stateplugins.RailMeterItem { return meters }
	h.notifyAll()

	sess := seedTestSession(t, h, "顶栏环位置校验", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: time.Now().UnixMilli()},
	})
	h.app.sessions.OpenSession(sess.ID)
	h.settle()

	m := locales.In("zh-Hans")
	codexRect, okCodex := h.tester.Find("Codex CLI")
	geminiRect, okGemini := h.tester.Find("Gemini")
	envRect, okEnv := h.tester.Find(m.EnvToggleLabel())
	if !okCodex || !okGemini || !okEnv {
		t.Fatalf("顶栏缺少用量环或环境开关：codex=%v gemini=%v env=%v", okCodex, okGemini, okEnv)
	}
	if !(codexRect.X+codexRect.W <= geminiRect.X+1 && geminiRect.X+geminiRect.W <= envRect.X+1) {
		t.Fatalf("用量环应位于环境按钮左侧：codex=%+v gemini=%+v env=%+v", codexRect, geminiRect, envRect)
	}

	// 回到无项目空白欢迎页（无环境按钮）时，用量环仍应在顶栏可见。
	h.app.sessions.OpenSession("")
	h.settle()
	if _, ok := h.tester.Find("Codex CLI"); !ok {
		t.Fatal("无项目空白欢迎页顶栏应保留用量环")
	}
}
