// worktree_topbar_visual_test.go 真渲染全链路回归验证输入框顶栏工作树 UI（新对话开关关/开态几何尺寸、首轮消费复位、分支签互斥、原生工作树芯片 ↑↓ 与操作菜单、建树失败图标与清错 Popover）。
package shell

import (
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/appearancehost"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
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
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	_ = attachContractPluginsForCollabE2E(t, h)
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

	if _, ok := h.tester.Find(locales.WtToggleTipOff()); ok {
		t.Fatal("极简主窗口输入框不应再渲染顶部工作区/工作树顶条")
	}

	barTester := ui.NewTester(func() {
		// 因为主壳通过 theme.Bind 响应明暗切换而不会重建顶栏子树，所以这里同样绑定 ThemeResolver
		// 并传 nil 窗格（由 BuildComposerWorkspaceBarFor 内部按信号读取 ActivePane），避免切暗黑时重建销毁 Popover 状态。
		palRes := appearancehost.NewThemeResolver(&h.app.App, &h.app.appearanceHost)
		theme.Bind(palRes)
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })),
			s.Padding(16),
		).Children(func() {
			ui.Box().Style(s.Grow(1))
			sidebarproj.BuildComposerWorkspaceBarFor(&h.app.App, &h.app.sidebar.projects, nil)
		})
	}, 860, 480)
	barTester.SetDark(false)
	t.Cleanup(barTester.Close)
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
	settleBar := func() {
		drainUpdates()
		for range 4 {
			barTester.Advance(16 * time.Millisecond)
			barTester.Frame()
		}
	}
	waitBar := func(desc string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		tick := time.NewTicker(15 * time.Millisecond)
		defer tick.Stop()
		for {
			settleBar()
			if cond() {
				return
			}
			select {
			case fn := <-h.updates:
				fn()
			case <-tick.C:
			case <-deadline:
				t.Fatalf("等待 %s 超时，texts=%v", desc, barTester.Texts())
			}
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

	// 3. 首轮建树并进入工作树会话：开关自动复位、分支签互斥隐藏、原生工作树芯片展示 ↑1 ↓1，点击芯片展开菜单后合并/同步项真实可达。
	wtSID := "wt-sess-12345678"
	h.app.Sessions = []session.Summary{{ID: wtSID, ProjectID: proj.ID, CWD: repo, Title: "Worktree demo"}}
	wsRes, err := h.app.worktreeCoord.PrepareTurnWorkspace(t.Context(), wt.TurnWorkspaceRequest{
		SessionID:    wtSID,
		ProjectID:    proj.ID,
		ProjectRoot:  repo,
		FallbackCWD:  repo,
		IsNewSession: true,
	})
	if err != nil || !wsRes.Created || wsRes.CWD == "" || wsRes.CWD == repo {
		t.Fatalf("首轮建树失败：res=%+v err=%v", wsRes, err)
	}
	wtCWD := wsRes.CWD
	if h.app.worktreeCoord.PickForProject(proj.ID) {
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
	h.app.sessions.PublishSessionOpened(wtSID)

	waitBar("原生工作树芯片展示分支与 ↑1 ↓1", func() bool {
		joined := strings.Join(barTester.Texts(), "\n")
		return strings.Contains(joined, wtBranch) &&
			strings.Contains(joined, "↑1") &&
			strings.Contains(joined, "↓1")
	})
	if slices.Contains(barTester.Texts(), "main") {
		t.Fatalf("工作树会话顶栏不应同时渲染常规 Git 分支签 main，texts=%v", barTester.Texts())
	}

	// 点击原生工作树芯片展开 Popover 操作菜单，验证状态摘要与合并/同步入口可达。
	if err := barTester.Click(wtBranch); err != nil {
		t.Fatalf("点击工作树芯片展开操作菜单失败：%v (texts=%v)", err, barTester.Texts())
	}
	mergeLabel := locales.WtMenuMergeToBase("main")
	syncLabel := locales.WtMenuSyncFromBase("main")
	waitBar("工作树操作菜单展开并展示状态摘要与合并/同步入口", func() bool {
		joined := strings.Join(barTester.Texts(), "\n")
		return strings.Contains(joined, locales.WtStatusCutFrom("main")) &&
			strings.Contains(joined, mergeLabel) &&
			strings.Contains(joined, syncLabel)
	})
	if _, ok := barTester.Find(mergeLabel); !ok {
		t.Fatalf("工作树操作菜单中未找到可点击的合并入口 %q，texts=%v", mergeLabel, barTester.Texts())
	}
	if slices.Contains(barTester.Texts(), "main") {
		t.Fatalf("工作树菜单展开后顶栏仍不应渲染常规 Git 分支签 main，texts=%v", barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "03_light_wt_menu", barTester.Image())

	// 切换暗黑模式再采一帧，确认无硬切/无暗黑破损且菜单保持可见。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	barTester.SetDark(true)
	for range 25 {
		drainUpdates()
		barTester.Advance(16 * time.Millisecond)
		barTester.Frame()
	}
	if _, ok := barTester.Find(mergeLabel); !ok {
		t.Fatalf("切换暗黑模式后工作树菜单与合并入口应保持可见，texts=%v", barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "04_dark_wt_menu", barTester.Image())

	// 4. 建树失败态：保留常规分支签 main，同时原生单图标失败芯片点击后展开详情与清错按钮。
	failSID := "wt-fail-12345678"
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: failSID, ProjectID: proj.ID, CWD: repo, Title: "Failed WT"})
	if err := h.app.worktreeCoord.Engine().Store().PutSession(failSID, wt.SessionRecord{
		Project: proj.ID,
		CWD:     repo,
		Error:   "fatal: invalid reference: broken-base-branch",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.app.worktreeCoord.ReloadFromStore(); err != nil {
		t.Fatal(err)
	}
	barTester.MoveTo(ui.Point{X: 10, Y: 10})
	h.app.CurrentID = failSID
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.app.Signals.Notify()
	barTester.SetDark(false)
	h.app.sessions.PublishSessionOpened(failSID)

	failTitle := locales.WtFailedTitle()
	waitBar("建树失败芯片与常规分支签并存", func() bool {
		if !slices.Contains(barTester.Texts(), "main") {
			return false
		}
		_, ok := barTester.Find(failTitle)
		return ok
	})
	for range 25 {
		drainUpdates()
		barTester.Advance(16 * time.Millisecond)
		barTester.Frame()
	}
	failRect, ok := barTester.Find(failTitle)
	if !ok {
		t.Fatalf("建树失败会话应展示单图标失败芯片，texts=%v", barTester.Texts())
	}
	if math.Abs(float64(failRect.H-24)) > 1.5 || failRect.W > 40 {
		t.Fatalf("建树失败芯片应为 24px 高单图标按钮，实际 rect=%+v", failRect)
	}

	if err := barTester.Click(failTitle); err != nil {
		t.Fatalf("点击建树失败芯片展开详情 Popover 失败：%v (texts=%v)", err, barTester.Texts())
	}
	dismissLabel := locales.WtCreateFailedDismiss()
	waitBar("建树失败 Popover 展示说明、git 原话与清错按钮", func() bool {
		joined := strings.Join(barTester.Texts(), "\n")
		return strings.Contains(joined, locales.WtFailedDetail()) &&
			strings.Contains(joined, "broken-base-branch") &&
			strings.Contains(joined, dismissLabel)
	})
	if _, ok := barTester.Find(dismissLabel); !ok {
		t.Fatalf("建树失败 Popover 中未找到可点击的清错按钮 %q，texts=%v", dismissLabel, barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "05_light_failed_popover", barTester.Image())

	// 点击清错按钮验证错误记录被清除、Popover 关闭且失败芯片消失，同时保留常规分支签。
	if err := barTester.Click(dismissLabel); err != nil {
		t.Fatalf("点击建树失败清错按钮失败：%v (texts=%v)", err, barTester.Texts())
	}
	waitBar("清错后关闭失败 Popover 并隐藏失败芯片", func() bool {
		if !slices.Contains(barTester.Texts(), "main") {
			return false
		}
		_, stillHasFail := barTester.Find(failTitle)
		return !stillHasFail && !strings.Contains(strings.Join(barTester.Texts(), "\n"), "broken-base-branch")
	})
}
