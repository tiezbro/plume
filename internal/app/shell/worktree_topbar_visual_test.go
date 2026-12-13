// worktree_topbar_visual_test.go 真渲染全链路回归验证输入框顶栏工作树 UI（新对话开关关/开态几何尺寸、首轮消费复位、分支签互斥、工作树签 ↑↓ 与菜单、建树失败单图标与 Popover）。
package shell

import (
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	panelskinstudio "plume/internal/app/panel/skinstudio"
	shellbuiltin "plume/internal/app/shell/builtin"
	vcsworktree "plume/internal/app/shell/builtin/vcs/worktree"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func initTopbarTestRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "plume-demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func saveTopbarCropPNG(t *testing.T, dir, name string, img *image.RGBA) {
	t.Helper()
	if dir == "" || img == nil {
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
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeTopbarVisualParity(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_WT_VISUAL_DIR"))
	repo := initTopbarTestRepo(t)

	h := newHarness(t)
	if err := shellbuiltin.Init(&h.app.App, nil, &h.app.builtinHost); err != nil {
		t.Fatalf("shellbuiltin.Init 失败：%v", err)
	}
	h.app.setGateway(testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.tester.SetDark(false)
	h.app.SidebarOpen = false

	proj := project.Project{ID: "proj-wt", Name: "plume", Path: repo}
	h.app.Projects = []project.Project{proj}
	h.app.Prefs.SelectedProjectID = proj.ID
	h.app.CurrentID = ""
	h.app.Workspace.GitStatusPath = repo
	h.app.Workspace.GitStatus = &gitutil.Status{IsRepo: true, Root: repo, Branch: "main"}
	entry := h.app.WorkspaceCacheEntryFor(repo)
	entry.HasGit = true
	entry.GitStatus = gitutil.Status{IsRepo: true, Root: repo, Branch: "main"}
	h.app.Signals.Notify()

	h.settle()

	// 极简主窗口输入框不再挂载工作区顶条，因此主窗口不应渲染工作树顶条开关；
	// 下方用独立画布直接挂载 BuildComposerWorkspaceBarFor，完整保留 worktree 插件顶条 UI 回归验证。
	if _, ok := h.tester.Find(locales.WtToggleTipOff()); ok {
		t.Fatal("极简主窗口输入框不应再渲染顶部工作区/工作树顶条")
	}

	barTester := ui.NewTester(func() {
		ui.Dynamic(func() {
			h.app.Signals.Watch(kit.DomainComposer)
			h.app.Signals.Watch(kit.DomainTheme)
			p := panelskinstudio.ResolvedThemePalette(&h.app.App, &h.app.panels.skinstudio)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(16)).Children(func() {
				ui.Box().Style(s.Grow(1))
				sidebarproj.BuildComposerWorkspaceBarFor(&h.app.App, &h.app.sidebar.projects, h.app.ActivePane())
			})
		})
	}, 860, 480)
	barTester.SetDark(false)
	settleBar := func() {
		for range 4 {
			barTester.Advance(16 * time.Millisecond)
			barTester.Frame()
		}
	}
	settleBar()

	// 1. 关态：纯 24×24 图标方块，与项目签/分支签等高，无「工作树」文字。
	if slices.Contains(barTester.Texts(), locales.WtToggleLabel()) {
		t.Fatalf("关态不应渲染「工作树」文字，texts=%v", barTester.Texts())
	}
	offRect, ok := barTester.Find(locales.WtToggleTipOff())
	if !ok {
		t.Fatalf("未找到新对话工作树开关按钮，texts=%v", barTester.Texts())
	}
	branchRect, ok := barTester.Find("main")
	if !ok {
		t.Fatalf("新对话应同时展示 Git 分支签，texts=%v", barTester.Texts())
	}
	if math.Abs(float64(offRect.H-24)) > 1.5 || math.Abs(float64(offRect.W-24)) > 1.5 {
		t.Fatalf("关态开关应为 24×24 纯图标方块，实际 rect=%+v (branchRect=%+v)", offRect, branchRect)
	}
	saveTopbarCropPNG(t, outDir, "01_light_toggle_off", barTester.Image())

	// 2. 开启态：展开「工作树」文字与 AccentDim 底色，左沿 X 不横跳且不落盘到 Prefs。
	if err := barTester.Click(locales.WtToggleTipOff()); err != nil {
		t.Fatalf("点击开启工作树开关失败：%v", err)
	}
	settleBar()
	if !slices.Contains(barTester.Texts(), locales.WtToggleLabel()) {
		t.Fatalf("开启态应展开「工作树」文字，texts=%v", barTester.Texts())
	}
	onRect, ok := barTester.Find(locales.WtToggleTipOn())
	if !ok {
		t.Fatalf("开启态未找到工作树开关，texts=%v", barTester.Texts())
	}
	if math.Abs(float64(onRect.H-24)) > 1.5 || onRect.W <= 52 {
		t.Fatalf("开启态开关应为 24px 高且展开文字宽度，实际 rect=%+v", onRect)
	}
	if math.Abs(float64(onRect.X-offRect.X)) > 1.5 {
		t.Fatalf("开关切换前后左沿不得横向跳动：offX=%.1f onX=%.1f", offRect.X, onRect.X)
	}
	if h.app.Prefs.WorktreeEnabledForProject(proj.ID) {
		t.Fatal("新对话工作树开关不应持久化写入 Prefs")
	}
	saveTopbarCropPNG(t, outDir, "02_light_toggle_on", barTester.Image())

	// 3. 首轮建树并进入工作树会话：开关自动复位、分支签互斥隐藏、工作树签显示 ↑1 ↓1 并弹出完整菜单。
	rawPlugin, ok := h.app.RT.Ext.Plugins.Plugin(vcsworktree.PluginID)
	if !ok {
		t.Fatal("未找到已注册的 plume.worktree 插件")
	}
	wtPlugin := rawPlugin.(*vcsworktree.Plugin)
	wtSID := "wt-sess-12345678"
	h.app.Sessions = []session.Summary{{ID: wtSID, ProjectID: proj.ID, CWD: repo, Title: "Worktree demo"}}
	wtCWD, err := wtPlugin.PrepareSessionWorktreeBeforeSend(t.Context(), wtSID, proj.ID, repo)
	if err != nil || wtCWD == "" || wtCWD == repo {
		t.Fatalf("首轮建树失败：cwd=%q err=%v", wtCWD, err)
	}
	if wtPlugin.WorktreePickForProject(proj.ID) {
		t.Fatal("首轮建树消费后内存开关应复位为关闭")
	}

	// 在工作树与主仓各自制造 1 个提交，产生 ↑1 ↓1。
	runGit := func(dir string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(wtCWD, "wt.txt"), []byte("wt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(wtCWD, "add", "wt.txt")
	runGit(wtCWD, "commit", "-m", "wt commit")
	if err := os.WriteFile(filepath.Join(repo, "main.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(repo, "add", "main.txt")
	runGit(repo, "commit", "-m", "main commit")

	h.app.CurrentID = wtSID
	wtBranch := wt.BranchPrefix + wt.ShortSessionID(wtSID)
	wtEntry := h.app.WorkspaceCacheEntryFor(wtCWD)
	wtEntry.HasGit = true
	wtEntry.GitStatus = gitutil.Status{IsRepo: true, Root: wtCWD, Branch: wtBranch}
	h.app.Workspace.GitStatusPath = wtCWD
	h.app.Workspace.GitStatus = &wtEntry.GitStatus
	h.app.Signals.Notify()

	// 打开工作树签菜单触发异步实探并等待 ↑1 ↓1 就绪。
	settleBar()
	if err := barTester.Click(wtBranch); err != nil {
		t.Fatalf("点击工作树签打开菜单失败：%v (texts=%v)", err, barTester.Texts())
	}
	deadline := time.After(4 * time.Second)
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	drainUpdates := func() {
		for {
			select {
			case fn := <-h.updates:
				fn()
			default:
				return
			}
		}
	}
	for {
		drainUpdates()
		settleBar()
		joined := strings.Join(barTester.Texts(), "\n")
		if strings.Contains(joined, "↑1") && strings.Contains(joined, "↓1") {
			break
		}
		select {
		case fn := <-h.updates:
			fn()
		case <-tick.C:
		case <-deadline:
			t.Fatalf("工作树签应展示 ↑1 ↓1 距离标，texts=%v", barTester.Texts())
		}
	}
	menuJoined := strings.Join(barTester.Texts(), "\n")
	if !strings.Contains(menuJoined, locales.WtStatusCutFrom("main")) || !strings.Contains(menuJoined, locales.WtMenuMergeToBase("main")) {
		t.Fatalf("工作树菜单应包含状态摘要与合并入口，texts=%v", barTester.Texts())
	}
	if slices.Contains(barTester.Texts(), "main") {
		t.Fatalf("工作树会话顶栏不应同时渲染常规 Git 分支签 main，texts=%v", barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "03_light_wt_menu", barTester.Image())

	// 切换暗黑模式再采一张，确认无硬切/无暗黑破损。
	h.app.setThemeSource(mygo.ThemeDark)
	barTester.SetDark(true)
	for range 25 {
		barTester.Advance(16 * time.Millisecond)
		barTester.Frame()
	}
	saveTopbarCropPNG(t, outDir, "04_dark_wt_menu", barTester.Image())

	// 4. 建树失败态：常规分支签保留 + 右侧 28px 单图标按钮，点开展示轻量 Popover。
	failSID := "wt-fail-12345678"
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: failSID, ProjectID: proj.ID, CWD: repo, Title: "Failed WT"})
	_ = wtPlugin.Engine().Store().PutSession(failSID, wt.SessionRecord{
		Project: proj.ID,
		CWD:     repo,
		Error:   "fatal: invalid reference: broken-base-branch",
	})
	_ = wtPlugin.Activate(nil)
	barTester.MoveTo(ui.Point{X: 10, Y: 10})
	h.app.CurrentID = failSID
	h.app.setThemeSource(mygo.ThemeLight)
	h.app.Signals.Notify()
	barTester.SetDark(false)
	for range 25 {
		barTester.Advance(16 * time.Millisecond)
		barTester.Frame()
	}
	failRect, ok := barTester.Find(locales.WtFailedTitle())
	if !ok {
		t.Fatalf("建树失败会话应展示单图标提醒按钮，texts=%v", barTester.Texts())
	}
	if math.Abs(float64(failRect.H-24)) > 1.5 || failRect.W > 40 {
		t.Fatalf("建树失败提醒应为 24px 高单图标按钮，实际 rect=%+v", failRect)
	}
	if !slices.Contains(barTester.Texts(), "main") {
		t.Fatalf("建树失败会话应保留常规 Git 分支签 main，texts=%v", barTester.Texts())
	}
	if err := barTester.Click(locales.WtFailedTitle()); err != nil {
		t.Fatalf("点击建树失败图标按钮失败：%v", err)
	}
	settleBar()
	failJoined := strings.Join(barTester.Texts(), "\n")
	if !strings.Contains(failJoined, locales.WtFailedDetail()) || !strings.Contains(failJoined, "broken-base-branch") {
		t.Fatalf("建树失败 Popover 应展示说明与 git 原话，texts=%v", barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "05_light_failed_popover", barTester.Image())
}
