// sidebar_worktree_delete_test.go 验证删对话确认弹窗的 Worktree 未提交/未合并警告以及取消归档事件广播。
package sessions

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/ui/tokens/theme"
)

type spyArchivePlugin struct {
	events []stateplugins.SessionEvent
}

func (p *spyArchivePlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: "plume.spy-wt", DefaultEnabled: true}
}
func (p *spyArchivePlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *spyArchivePlugin) Deactivate(context.Context) error        { return nil }
func (p *spyArchivePlugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	p.events = append(p.events, ev)
}

func TestSessionDeleteDialogShowsWorktreeWarningAndUnarchiveBroadcasts(t *testing.T) {
	spy := &spyArchivePlugin{}
	reg := stateplugins.NewRegistry()
	if err := reg.Register(spy); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}

	rt := state.NewRuntime(state.RuntimeOptions{})
	rt.Ext.Plugins = reg
	a := &state.App{
		RT:       rt,
		Sessions: []session.Summary{{ID: "s-wt", Title: "Feature", Archived: true, MessageCount: 3}},
	}
	host := &Host{
		OnSessionArchivedOrDeleted: func(string, bool, bool) {},
		WorktreeDeleteWarning: func(sid string) ([]string, int, string, bool) {
			if sid == "s-wt" {
				return []string{"src/app.go", "README.md"}, 2, "plume/session-aabbccdd", true
			}
			return nil, 0, "", false
		},
	}

	v := newView(a, host)
	// 1. 删除确认前应拉取并渲染未提交路径与未合并分支警告。
	v.openSessionDeleteConfirm(a.Sessions[0])
	if a.SessionList.ConfirmDelete == nil || !a.SessionList.ConfirmDelete.HasWorktree {
		t.Fatal("打开删除确认框应填充 WorktreeDeleteWarning 警告信息")
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildSessionDeleteDialog(a.MainWindow())
	}, 600, 480)
	tester.Frame()
	joined := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"plume/session-aabbccdd", "src/app.go", "README.md", "2"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("删除确认弹窗应包含 %q，实际文本：\n%s", want, joined)
		}
	}
	assertCleanSessionSignals(t, tester)

	// 2. 即使 OnSessionArchivedOrDeleted 已绑定，取消归档也必须向插件广播 Archived=false 事件。
	v.setSessionArchived("s-wt", false)
	foundUnarchive := false
	for _, ev := range spy.events {
		if ev.Kind == stateplugins.EventSessionArchived && ev.SessionID == "s-wt" && !ev.Archived {
			foundUnarchive = true
			break
		}
	}
	if !foundUnarchive {
		t.Fatalf("取消归档应向插件广播 EventSessionArchived(Archived=false)，实际事件=%+v", spy.events)
	}
}

func runSidebarGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Plume Test",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=Plume Test",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
}

func TestSessionDeleteDialogCoordinatorDirtyWorktreeWhenPluginDisabled(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	runSidebarGit(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSidebarGit(t, repo, "add", "README.md")
	runSidebarGit(t, repo, "commit", "-m", "initial")

	coord := wt.NewCoordinator(t.TempDir())
	sel := true
	ws, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "s-dirty-wt", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !ws.Created {
		t.Fatalf("PrepareTurnWorkspace failed: %+v err=%v", ws, err)
	}
	// 制造 1 个未合并提交 + 1 个未提交文件。
	if err := os.WriteFile(filepath.Join(ws.CWD, "committed.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSidebarGit(t, ws.CWD, "add", "committed.go")
	runSidebarGit(t, ws.CWD, "commit", "-m", "unmerged feature")
	if err := os.WriteFile(filepath.Join(ws.CWD, "dirty_change.go"), []byte("package dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 明确将 plume.worktree 标记为停用状态，验证删除会话前仍通过 Coordinator 探出脏树风险。
	reg := stateplugins.NewRegistry()
	reg.SetExternalProvider(func() []stateplugins.PluginOverview {
		return []stateplugins.PluginOverview{{ID: "plume.worktree", Status: stateplugins.StatusDisabled}}
	})
	rt := state.NewRuntime(state.RuntimeOptions{})
	rt.Ext.Plugins = reg
	a := &state.App{
		RT:       rt,
		Sessions: []session.Summary{{ID: "s-dirty-wt", Title: "Dirty WT", CWD: ws.CWD, MessageCount: 2}},
	}
	host := &Host{
		Worktree: coord,
		WorktreeDeleteWarning: func(sid string) ([]string, int, string, bool) {
			if sid == "s-dirty-wt" {
				return []string{"dirty_change.go", "extra_note.md"}, 1, "", true
			}
			return nil, 0, "", false
		},
	}

	v := newView(a, host)
	v.openSessionDeleteConfirm(a.Sessions[0])
	del := a.SessionList.ConfirmDelete
	if del == nil || !del.HasWorktree || del.WorktreeBranch != ws.Record.Branch || del.WorktreeUnmerged < 1 {
		t.Fatalf("停用插件时删除确认框仍应命中 Coordinator 脏树风险，got=%+v", del)
	}
	if !slices.Contains(del.WorktreeUncommitted, "dirty_change.go") || !slices.Contains(del.WorktreeUncommitted, "extra_note.md") {
		t.Fatalf("应合并去重未提交文件清单，got=%v", del.WorktreeUncommitted)
	}
	if count := strings.Count(strings.Join(del.WorktreeUncommitted, "\n"), "dirty_change.go"); count != 1 {
		t.Fatalf("合并后不应重复出现 dirty_change.go，got=%v", del.WorktreeUncommitted)
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildSessionDeleteDialog(a.MainWindow())
	}, 600, 480)
	tester.Frame()
	joined := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{ws.Record.Branch, "dirty_change.go", "extra_note.md"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("删除确认弹窗应展示 %q，实际文本：\n%s", want, joined)
		}
	}
	assertCleanSessionSignals(t, tester)
}
