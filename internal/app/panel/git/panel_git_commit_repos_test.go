// panel_git_commit_repos_test.go 回归测试 Git 提交弹窗留空 AI 自动生成 + 语言选择与多子仓顶栏切换。
package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/theme"
)

func assertCleanGitSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现无依赖静态 Effect StaticEffects=%v", se)
	}
}

type stubCommitModel struct {
	mu      sync.Mutex
	reply   string
	err     error
	prompts []string
}

func (m *stubCommitModel) Stream(_ context.Context, history []llm.Message, _ func(string)) (llm.Message, error) {
	m.mu.Lock()
	if len(history) > 0 {
		m.prompts = append(m.prompts, history[0].Text())
	}
	reply, err := m.reply, m.err
	m.mu.Unlock()
	if err != nil {
		return llm.Message{}, err
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: llm.StopDone,
		Content:    []llm.Content{{Type: "text", Text: reply}},
	}, nil
}

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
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
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "chore: init")
}

func TestCommitDialogEmptyAutoGenerateWithLanguageChoice(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hello world\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := gitutil.Inspect(context.Background(), repo)
	if err != nil || !status.IsRepo {
		t.Fatalf("inspect 失败：%v", err)
	}

	model := &stubCommitModel{reply: "feat: add hello file"}
	uiQueue := make(chan func(), 16)
	a := &state.App{
		RT:        &state.Runtime{Agent: &agent.Kernel{}},
		CurrentID: "s1",
		Models:    []state.ComposerModel{{ProviderID: "p1", ModelID: "m1"}},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })

	st := &TabState{
		Cwd:                   repo,
		Status:                status,
		CommitDialogOpen:      true,
		CommitIncludeUnstaged: true,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	v := newView(a, &Host{CreateTurnModel: func(state.ComposerModel) agent.Model { return model }})
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Show(func() bool {
			_ = a.Signals.Watch(kit.DomainOverlays)
			_ = a.Signals.Watch(kit.DomainPanel)
			return st.CommitDialogOpen
		}, func() {
			v.buildGitCommitDialog(1, st)
		})
	}, 640, 560)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 切换提交说明语言下拉到 English，并确认留空提交说明时「提交」按钮可点击。
	if err := tester.Click("跟随界面"); err != nil {
		t.Fatalf("未渲染提交说明语言选择器：%v", err)
	}
	if err := tester.Click("English"); err != nil {
		t.Fatalf("无法选择 English 语言项：%v", err)
	}
	if commitLangChoice(st.CommitLang) != commitLangEn {
		t.Fatalf("语言偏好应更新为 en，got=%q", st.CommitLang)
	}

	// 2. 留空直接点击「提交」-> 异步生成提交说明并完成提交。
	if err := tester.Click("提交"); err != nil {
		t.Fatalf("留空提交说明时「提交」按钮应可点击：%v", err)
	}
	deadline := time.After(5 * time.Second)
	for st.Busy || st.CommitDialogOpen {
		select {
		case fn := <-uiQueue:
			fn()
			tester.Frame()
		case <-deadline:
			t.Fatalf("等待 AI 生成并提交超时：busy=%v open=%v action=%q", st.Busy, st.CommitDialogOpen, st.CommitAction)
		}
	}
	// 清空提交后的异步刷新回调，避免后台协程滞留。
	for st.Loading {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("等待提交后 refreshGitPanel 超时")
		}
	}

	model.mu.Lock()
	prompts := append([]string(nil), model.prompts...)
	model.mu.Unlock()
	if len(prompts) == 0 || !strings.Contains(prompts[0], "Write the commit message in English.") {
		t.Fatalf("应按所选 English 语言构造生成提示词，prompts=%v", prompts)
	}

	out, err := exec.Command("git", "-C", repo, "log", "-1", "--pretty=%s").CombinedOutput()
	if err != nil {
		t.Fatalf("读取最新提交失败：%v", err)
	}
	if strings.TrimSpace(string(out)) != "feat: add hello file" {
		t.Fatalf("提交说明不符：got=%q", strings.TrimSpace(string(out)))
	}
	assertCleanGitSignals(t, tester)
}

func TestGitHeaderShowsRepoSwitcherForSiblingSubRepos(t *testing.T) {
	ws := t.TempDir()
	repoA := filepath.Join(ws, "repo-a")
	repoB := filepath.Join(ws, "repo-b")
	if err := os.MkdirAll(repoA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoB, 0o755); err != nil {
		t.Fatal(err)
	}
	initTempGitRepo(t, repoA)
	initTempGitRepo(t, repoB)

	// 验证进入 repo-a 后仍保留兄弟子仓列表。
	siblings := resolveSiblingSubRepos([]string{repoA, repoB}, ws, repoA, repoA)
	if len(siblings) != 2 {
		t.Fatalf("进入子仓后应保留全部兄弟子仓，got=%v", siblings)
	}

	statusA, err := gitutil.Inspect(context.Background(), repoA)
	if err != nil {
		t.Fatal(err)
	}
	st := &TabState{
		Cwd:       repoA,
		Status:    statusA,
		Worktrees: []gitutil.WorktreeRef{{Path: statusA.Root, Branch: "main", Label: "repo-a"}},
		SubRepos:  []string{repoA, repoB},
	}
	uiQueue := make(chan func(), 16)
	a := &state.App{
		RT: &state.Runtime{},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	h := &Host{}
	h.setTabState(1, st)
	ref := statewf.PanelTabRef{ID: 1, Kind: string(state.PanelGit)}
	v := newView(a, h)

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildGitPane(ref)
	}, 420, 560)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 顶栏应出现仓库切换条，点击展开后应能直接切到兄弟子仓 repo-b。
	if err := tester.Click("repo-a"); err != nil {
		t.Fatalf("多子仓场景顶部应展示仓库切换条：%v (texts=%v)", err, tester.Texts())
	}
	if !st.RepoMenuOpen {
		t.Fatal("点击顶部仓库切换条应展开仓库切换弹层")
	}
	if err := tester.Click("repo-b"); err != nil {
		t.Fatalf("仓库切换弹层应列出兄弟子仓 repo-b：%v (texts=%v)", err, tester.Texts())
	}
	if filepath.Clean(st.Cwd) != filepath.Clean(repoB) {
		t.Fatalf("点击兄弟子仓应切换面板目录至 repo-b，got=%q", st.Cwd)
	}
	for st.Loading {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("等待切换子仓刷新超时")
		}
	}
	assertCleanGitSignals(t, tester)
}
