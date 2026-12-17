package shell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	panelgit "plume/internal/app/panel/git"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

type envCommitFakeModel struct {
	reply string
	err   error
}

func (m envCommitFakeModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	if m.err != nil {
		return llm.Message{}, m.err
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: m.reply}},
		StopReason: llm.StopDone,
	}, nil
}

func runEnvTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitutil.CleanEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "LANG=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v (dir=%s) 失败: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initEnvTestRepo(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	runEnvTestGit(t, dir, "init", "-b", branch)
	runEnvTestGit(t, dir, "config", "user.name", "Plume Smoke")
	runEnvTestGit(t, dir, "config", "user.email", "smoke@plume.local")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runEnvTestGit(t, dir, "add", "README.md")
	runEnvTestGit(t, dir, "commit", "-m", "chore: initial commit")
	return dir
}

func seedEnvProjectSession(t *testing.T, h *harness, title, cwd string, withProject bool) string {
	t.Helper()
	now := time.Now().UnixMilli()
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查环境卡片 Git 分区"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	}
	projID := ""
	if withProject {
		projID = "proj-" + filepath.Base(cwd)
		h.app.Projects = append(h.app.Projects, project.Project{
			ID:   projID,
			Name: filepath.Base(cwd),
			Path: cwd,
		})
	}
	s := seedTestSession(t, h, title, msgs)
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == s.ID {
			h.app.Sessions[i].CWD = cwd
			h.app.Sessions[i].ProjectID = projID
		}
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载环境 Git 测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == len(msgs)
	})
	h.settle()
	return s.ID
}

// TestEnvironmentGitInitRepoEndToEnd 验证：
// 非 Git 项目会话打开环境卡片显示「初始化 Git」，点击后真实初始化仓库并切换为分支行与 Git 操作行。
func TestEnvironmentGitInitRepoEndToEnd(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()

	cwd := t.TempDir()
	seedEnvProjectSession(t, h, "空目录项目会话", cwd, true)
	h.applyUntil("等待非 Git 目录探测完成", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy && h.app.Workspace.GitStatus != nil && !h.app.Workspace.GitStatus.IsRepo
	})
	h.settle()

	m := locales.In("zh-Hans")
	if _, ok := h.tester.Find(m.EnvGitInit()); !ok {
		t.Fatalf("非 Git 项目环境卡片应显示 %q，画面=%q", m.EnvGitInit(), h.tester.Texts())
	}
	if err := h.tester.Click(m.EnvGitInit()); err != nil {
		t.Fatalf("点击「初始化 Git」失败: %v", err)
	}
	h.applyUntil("等待 git init 与状态刷新完成", func() bool {
		return !h.app.MainWindow().EnvCard.GitWork.Initializing &&
			h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsRepo
	})
	h.settle()

	if _, ok := h.tester.Find(m.EnvGitInit()); ok {
		t.Fatalf("初始化成功后「初始化 Git」应消失，画面=%q", h.tester.Texts())
	}
	branch := h.app.Workspace.GitStatus.Branch
	if branch == "" {
		t.Fatalf("初始化后应识别当前默认分支名")
	}
	if _, ok := h.tester.Find(m.EnvGitBranchLabel(branch)); !ok {
		t.Fatalf("初始化后应出现分支行 %q，画面=%q", m.EnvGitBranchLabel(branch), h.tester.Texts())
	}
	if _, ok := h.tester.Find(m.EnvGitActionsLabel()); !ok {
		t.Fatalf("初始化后应出现 Git 操作行 %q，画面=%q", m.EnvGitActionsLabel(), h.tester.Texts())
	}
}

// TestEnvironmentGitNoModelFallbackCommitDialog 验证：
// 未配置模型时点击一键「提交」弹失败提示并自动打开独立提交弹窗（无需先开右侧 Git 面板），手填提交后工作区变干净。
func TestEnvironmentGitNoModelFallbackCommitDialog(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()
	h.app.Models = nil
	if _, ok := h.app.ActiveModel(); ok {
		t.Fatalf("测试夹具应处于无可用模型状态")
	}

	cwd := initEnvTestRepo(t, "main")
	if err := os.WriteFile(filepath.Join(cwd, "notes.txt"), []byte("manual fallback\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedEnvProjectSession(t, h, "无模型回退提交弹窗", cwd, true)
	h.applyUntil("等待脏工作区状态加载", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsRepo && len(h.app.Workspace.GitStatus.Changes) > 0
	})
	h.settle()

	m := locales.In("zh-Hans")
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("测试前提右侧 Git 面板应保持关闭")
	}
	if err := h.tester.Click(m.GitCommit()); err != nil {
		t.Fatalf("点击环境卡片主按钮「提交」失败: %v", err)
	}
	h.applyUntil("等待回退打开独立提交弹窗", func() bool {
		st := panelgit.EnvCommitState(&h.app.panels.git)
		return st != nil && st.CommitDialogOpen &&
			h.app.MainWindow().EnvCard.GitWork.ProgressLabel == ""
	})
	h.settle()

	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("环境卡片独立提交弹窗不得强制打开右侧 Git 面板")
	}
	if !panelgit.HasMainGitDialog(&h.app.panels.git, h.app.panelCtrl.MainTabIDsByKind(state.PanelGit)) || !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatalf("独立提交弹窗打开时 hasMainGitDialog 与 hasModalBackdropOpen 应为 true")
	}
	if !h.tester.HasText(m.EnvGitGenerateFailed()) {
		t.Fatalf("无模型回退时应弹出 Toast %q，画面=%q", m.EnvGitGenerateFailed(), h.tester.Texts())
	}
	if !h.tester.HasText(m.GitOpenCommitDialog()) {
		t.Fatalf("应渲染独立提交弹窗标题 %q，画面=%q", m.GitOpenCommitDialog(), h.tester.Texts())
	}

	const manualMsg = "feat: manual fallback commit"
	panelgit.EnvCommitState(&h.app.panels.git).CommitMsg = manualMsg
	h.app.Signals.Notify()
	h.settle()

	// 弹窗右下角按钮顺序为 [取消, 提交]（无远端）；基于唯一的「取消」按钮向右偏移 24px 真实点击弹窗主「提交」按钮。
	cancelRect, ok := h.tester.Find(m.CommonCancel())
	if !ok {
		t.Fatalf("找不到提交弹窗内的取消按钮 %q", m.CommonCancel())
	}
	h.tester.ClickAt(ui.Point{X: cancelRect.X + cancelRect.W + 24, Y: cancelRect.Y + cancelRect.H/2})
	h.applyUntil("等待手动提交完成且工作区变干净", func() bool {
		st := panelgit.EnvCommitState(&h.app.panels.git)
		return (st == nil || !st.CommitDialogOpen) &&
			!h.app.Workspace.GitStatusBusy && h.app.Workspace.GitStatus != nil && len(h.app.Workspace.GitStatus.Changes) == 0
	})
	h.settle()

	if got := runEnvTestGit(t, cwd, "log", "-1", "--pretty=%s"); got != manualMsg {
		t.Fatalf("最新提交说明=%q, want %q", got, manualMsg)
	}
}

// TestEnvironmentGitFakeModelAutoCommit 验证：
// 注入假模型修改文件后，点击左半主按钮自动暂存 + 生成提交说明 + 提交，出现行内成功反馈且 git log -1 一致。
func TestEnvironmentGitFakeModelAutoCommit(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	const wantMsg = "feat(env): auto generated commit"
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		return envCommitFakeModel{reply: "```\n" + wantMsg + "\n```"}
	}

	cwd := initEnvTestRepo(t, "main")
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("hello\nupdated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedEnvProjectSession(t, h, "假模型一键提交", cwd, true)
	h.applyUntil("等待仓库改动状态就绪", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && len(h.app.Workspace.GitStatus.Changes) == 1
	})
	h.settle()

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.GitCommit()); err != nil {
		t.Fatalf("点击主按钮「提交」失败: %v", err)
	}
	h.applyUntil("等待自动提交完成并展示行内成功反馈", func() bool {
		return h.app.MainWindow().EnvCard.GitWork.ProgressLabel == "" &&
			h.app.MainWindow().EnvCard.GitWork.InlineSuccess == m.EnvGitCommitted() &&
			!h.app.Workspace.GitStatusBusy && h.app.Workspace.GitStatus != nil && len(h.app.Workspace.GitStatus.Changes) == 0
	})
	h.settle()

	if !h.tester.HasText(m.EnvGitCommitted()) {
		t.Fatalf("应展示行内成功反馈 %q，画面=%q", m.EnvGitCommitted(), h.tester.Texts())
	}
	if got := runEnvTestGit(t, cwd, "log", "-1", "--pretty=%s"); got != wantMsg {
		t.Fatalf("git log -1=%q, want %q", got, wantMsg)
	}
}

// TestEnvironmentGitDefaultBranchPushConfirm 验证：
// 绑定本地 bare remote 且位于默认分支 main，点击推送先弹确认框（取消不推送），确认后成功推送至 bare remote。
func TestEnvironmentGitDefaultBranchPushConfirm(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()

	bareDir := t.TempDir()
	runEnvTestGit(t, bareDir, "init", "--bare")

	cwd := initEnvTestRepo(t, "main")
	runEnvTestGit(t, cwd, "remote", "add", "origin", bareDir)
	runEnvTestGit(t, cwd, "push", "-u", "origin", "main")
	remoteBefore := runEnvTestGit(t, bareDir, "rev-parse", "refs/heads/main")

	if err := os.WriteFile(filepath.Join(cwd, "pushed.txt"), []byte("push me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runEnvTestGit(t, cwd, "add", "pushed.txt")
	runEnvTestGit(t, cwd, "commit", "-m", "feat: local ahead commit")
	localHead := runEnvTestGit(t, cwd, "rev-parse", "HEAD")

	seedEnvProjectSession(t, h, "默认分支推送确认", cwd, true)
	h.applyUntil("等待默认分支领先状态加载", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsDefaultBranch && h.app.Workspace.GitStatus.Ahead == 1
	})
	h.settle()

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.GitPush()); err != nil {
		t.Fatalf("点击主按钮「推送」失败: %v", err)
	}
	h.settle()

	if h.app.MainWindow().EnvCard.GitWork.ConfirmDefault == nil || !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatalf("默认分支推送应先打开确认弹窗")
	}
	if !h.tester.HasText(m.EnvGitDefaultBranchTitle()) || !h.tester.HasText(m.EnvGitDefaultBranchPushBody("main")) {
		t.Fatalf("默认分支确认框内容缺失，画面=%q", h.tester.Texts())
	}

	// 取消：不得推送到 bare remote。
	if err := h.tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().EnvCard.GitWork.ConfirmDefault != nil {
		t.Fatalf("点击取消后应关闭确认框")
	}
	if remoteAfterCancel := runEnvTestGit(t, bareDir, "rev-parse", "refs/heads/main"); remoteAfterCancel != remoteBefore {
		t.Fatalf("取消后远端分支不应变化: got=%s want=%s", remoteAfterCancel, remoteBefore)
	}

	// 再次点击并确认推送。
	if err := h.tester.Click(m.GitPush()); err != nil {
		t.Fatalf("再次点击推送失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click(m.EnvGitDefaultBranchConfirm()); err != nil {
		t.Fatalf("点击确认推送失败: %v", err)
	}
	h.applyUntil("等待推送完成且领先数归零", func() bool {
		return h.app.MainWindow().EnvCard.GitWork.ProgressLabel == "" &&
			h.app.MainWindow().EnvCard.GitWork.InlineSuccess == m.EnvGitPushed() &&
			!h.app.Workspace.GitStatusBusy && h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.Ahead == 0
	})
	h.settle()

	if remoteAfterPush := runEnvTestGit(t, bareDir, "rev-parse", "refs/heads/main"); remoteAfterPush != localHead {
		t.Fatalf("确认推送后 bare remote refs/heads/main=%s, want %s", remoteAfterPush, localHead)
	}
}

// TestEnvironmentGitBranchCreateSyncsComposerChip 验证：
// 在环境卡片分支菜单搜索并新建切换 feat/env-smoke 后，环境卡片分支行与底部输入框分支芯片同步更新。
func TestEnvironmentGitBranchCreateSyncsComposerChip(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()

	cwd := initEnvTestRepo(t, "main")
	seedEnvProjectSession(t, h, "分支新建与底条同步", cwd, true)
	h.applyUntil("等待主分支状态就绪", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.Branch == "main"
	})
	h.settle()

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.EnvGitBranchLabel("main")); err != nil {
		t.Fatalf("打开环境卡片分支菜单失败: %v", err)
	}
	h.applyUntil("等待分支列表加载完成", func() bool {
		_, ok := h.app.Workspace.BranchCache[cwd]
		return ok && h.app.MainWindow().EnvCard.BranchMenu
	})
	h.settle()

	const newBranch = "feat/env-smoke"
	h.app.MainWindow().EnvCard.SetBranchQuery(newBranch)
	h.app.Signals.Notify()
	h.settle()

	createLabel := m.EnvGitCreateBranch(newBranch)
	if !h.tester.HasText(createLabel) {
		t.Fatalf("输入新分支名后菜单应显示 %q，画面=%q", createLabel, h.tester.Texts())
	}
	if err := h.tester.Click(createLabel); err != nil {
		t.Fatalf("点击创建并切换分支失败: %v", err)
	}
	h.applyUntil("等待新分支切换与共享状态同步", func() bool {
		return !h.app.Workspace.BranchSwitching && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.Branch == newBranch
	})
	h.settle()

	if _, ok := h.tester.Find(m.EnvGitBranchLabel(newBranch)); !ok {
		t.Fatalf("环境卡片分支行应同步显示 %q，画面=%q", m.EnvGitBranchLabel(newBranch), h.tester.Texts())
	}
	if got := runEnvTestGit(t, cwd, "rev-parse", "--abbrev-ref", "HEAD"); got != newBranch {
		t.Fatalf("仓库实际当前分支=%q, want %q", got, newBranch)
	}
}

// TestEnvironmentGitSingleFlightAndFrameBudget 验证：
// 同一 cwd 处于 gitStatusBusy 时，打开卡片、悬停刷新与展开菜单绝不并发重复触发 git status，且单帧构建耗时 < 16ms。
func TestEnvironmentGitSingleFlightAndFrameBudget(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	h.app.Signals.Notify()

	cwd := initEnvTestRepo(t, "main")
	seedEnvProjectSession(t, h, "单飞并发与帧时预算", cwd, true)
	h.applyUntil("等待初始 Git 状态加载", func() bool {
		return h.app.Workspace.GitStatusPath == cwd && !h.app.Workspace.GitStatusBusy &&
			h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsRepo
	})
	h.settle()

	// 模拟同目录正在刷新（gitStatusBusy == true），验证连续渲染、悬停与回调均不会递增 gitStatusGen。
	h.app.Workspace.GitStatusBusy = true
	h.app.Signals.Notify()
	genBefore := h.app.Workspace.GitStatusGen

	m := locales.In("zh-Hans")
	actRect, ok := h.tester.Find(m.EnvGitActionsLabel())
	if !ok {
		t.Fatalf("找不到 Git 操作行 %q", m.EnvGitActionsLabel())
	}
	// 反复移出再悬停到干净操作行触发 OnHover -> OnRefreshGit，并直接调用宿主 OnRefreshGit。
	for range 3 {
		h.tester.MoveTo(ui.Point{X: 10, Y: 10})
		h.tester.Frame()
		h.tester.MoveTo(ui.Point{X: actRect.X + actRect.W/2, Y: actRect.Y + actRect.H/2})
		h.tester.Frame()
	}
	host := envview.Host{
		ContextHost: envview.ContextHost{
			SessionID: h.app.CurrentID,
			CWD:       cwd,
		},
	}
	panelgit.PopulateEnvironmentGitHost(&h.app.App, &h.app.panels.git, &host, cwd)
	if host.OnRefreshGit != nil {
		host.OnRefreshGit(cwd)
		host.OnRefreshGit(cwd)
	}
	if h.app.Workspace.GitStatusGen != genBefore {
		t.Fatalf("gitStatusBusy=true 期间同一 cwd 触发了并发重复刷新: before=%d after=%d", genBefore, h.app.Workspace.GitStatusGen)
	}
	h.app.Workspace.GitStatusBusy = false
	h.app.Signals.Notify()
	h.settle()

	// 稳态帧时预算：连续构建 20 帧环境卡片打开态（含分支与 Git 操作两节），断言每帧 < 16ms。
	const frames = 20
	var total, maxD time.Duration
	for i := range frames {
		if i > 0 {
			h.tester.Advance(16 * time.Millisecond)
		}
		t0 := time.Now()
		h.tester.Frame()
		dt := time.Since(t0)
		total += dt
		if dt > maxD {
			maxD = dt
		}
	}
	avgMs := float64(total.Microseconds()) / float64(frames) / 1000.0
	maxMs := float64(maxD.Microseconds()) / 1000.0
	t.Logf("ENV_GIT_FRAME_BUDGET avg=%.2fms max=%.2fms (frames=%d)", avgMs, maxMs, frames)
	if avgMs >= 16.0 || maxMs >= 16.0 {
		t.Fatalf("环境卡片 Git 分节稳态单帧构建超出 16ms 预算: avg=%.2fms max=%.2fms", avgMs, maxMs)
	}
}
