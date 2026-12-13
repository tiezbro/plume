// worktree_topbar_visual_test.go 真渲染全链路回归验证输入框顶栏工作树 UI（新对话开关关/开态几何尺寸、首轮消费复位、分支签互斥、纯契约 SlotComposerChip ↑↓ 与建树失败芯片）。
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
	h.app.setGateway(testGateway)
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
		ui.DynamicOn(func() [3]uint64 {
			return [3]uint64{
				h.app.Signals.Watch(kit.DomainComposer),
				h.app.Signals.Watch(kit.DomainTheme),
				h.app.Signals.Watch(kit.DomainPlugins),
			}
		}, func([3]uint64) {
			p := panelskinstudio.ResolvedThemePalette(&h.app.App, &h.app.panels.skinstudio)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(16)).Children(func() {
				ui.Box().Style(s.Grow(1))
				sidebarproj.BuildComposerWorkspaceBarFor(&h.app.App, &h.app.sidebar.projects, h.app.ActivePane())
			})
		})
	}, 860, 480)
	barTester.SetDark(false)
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

	// 3. 首轮建树并进入工作树会话：开关自动复位、分支签互斥隐藏、纯契约 SlotComposerChip 展示 ↑1 ↓1 与动作按钮。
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
	shellbuiltin.PublishSessionOpened(&h.app.App, wtSID)

	waitBar("纯契约工作树芯片展示 ↑1 ↓1 与合并/同步按钮", func() bool {
		joined := strings.Join(barTester.Texts(), "\n")
		return strings.Contains(joined, wtBranch) &&
			strings.Contains(joined, "↑1") &&
			strings.Contains(joined, "↓1") &&
			strings.Contains(joined, "合并")
	})
	if slices.Contains(barTester.Texts(), "main") {
		t.Fatalf("工作树会话顶栏不应同时渲染常规 Git 分支签 main，texts=%v", barTester.Texts())
	}
	saveTopbarCropPNG(t, outDir, "03_light_wt_chip", barTester.Image())

	// 切换暗黑模式再采一帧，确认无硬切/无暗黑破损。
	h.app.setThemeSource(mygo.ThemeDark)
	barTester.SetDark(true)
	for range 25 {
		barTester.Advance(16 * time.Millisecond)
		barTester.Frame()
	}
	saveTopbarCropPNG(t, outDir, "04_dark_wt_chip", barTester.Image())

	// 4. 建树失败态：保留常规分支签 main，同时纯契约 SlotComposerChip 展示失败芯片与清除/设置动作。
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
	h.app.setThemeSource(mygo.ThemeLight)
	h.app.Signals.Notify()
	barTester.SetDark(false)
	shellbuiltin.PublishSessionOpened(&h.app.App, failSID)

	waitBar("建树失败芯片与常规分支签并存", func() bool {
		joined := strings.Join(barTester.Texts(), "\n")
		return slices.Contains(barTester.Texts(), "main") &&
			strings.Contains(joined, "工作树建树失败") &&
			strings.Contains(joined, "忽略错误")
	})
	saveTopbarCropPNG(t, outDir, "05_light_failed_chip", barTester.Image())
}
