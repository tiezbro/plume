// sidebar_worktree_delete_test.go 验证删对话确认弹窗的 Worktree 未提交/未合并警告以及取消归档事件广播。
package sessions

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestSessionDeleteDialogShowsWorktreeWarningAndUnarchiveBroadcasts(t *testing.T) {
	var events []capturedSessionLifecycle
	rt := state.NewRuntime(state.RuntimeOptions{})
	a := &state.App{
		RT:       rt,
		Sessions: []session.Summary{{ID: "s-wt", Title: "Feature", Archived: true, MessageCount: 3}},
	}
	host := &Host{
		OnSessionArchivedOrDeleted: func(string, bool, bool) {},
		PublishSessionLifecycle: func(kind, sessionID, parentID, projectID, cwd string, deleted, archived bool) {
			events = append(events, capturedSessionLifecycle{
				kind:      kind,
				sessionID: sessionID,
				parentID:  parentID,
				projectID: projectID,
				cwd:       cwd,
				deleted:   deleted,
				archived:  archived,
			})
		},
		PrepareDeleteWarning: func(sid string) (stateplugins.SessionDeleteNote, bool, func() (stateplugins.SessionDeleteNote, bool)) {
			return stateplugins.SessionDeleteNote{}, false, func() (stateplugins.SessionDeleteNote, bool) {
				if sid == "s-wt" {
					return stateplugins.SessionDeleteNote{
						Uncommitted: []string{"src/app.go", "README.md"},
						Unmerged:    2,
						Branch:      "plume/session-aabbccdd",
					}, true
				}
				return stateplugins.SessionDeleteNote{}, false
			}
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
	for _, ev := range events {
		if ev.kind == sessionLifecycleArchived && ev.sessionID == "s-wt" && !ev.archived {
			foundUnarchive = true
			break
		}
	}
	if !foundUnarchive {
		t.Fatalf("取消归档应向插件广播 session.archived(archived=false)，实际事件=%+v", events)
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

	// 即使未启用 worktree 插件路径，删除会话前仍应通过 Coordinator 探出脏树风险。
	rt := state.NewRuntime(state.RuntimeOptions{})
	a := &state.App{
		RT:       rt,
		Sessions: []session.Summary{{ID: "s-dirty-wt", Title: "Dirty WT", CWD: ws.CWD, MessageCount: 2}},
	}
	host := &Host{
		Worktree: coord,
		PrepareDeleteWarning: func(sid string) (stateplugins.SessionDeleteNote, bool, func() (stateplugins.SessionDeleteNote, bool)) {
			return stateplugins.SessionDeleteNote{}, false, func() (stateplugins.SessionDeleteNote, bool) {
				if sid == "s-dirty-wt" {
					return stateplugins.SessionDeleteNote{
						Uncommitted: []string{"dirty_change.go", "extra_note.md"},
						Unmerged:    1,
					}, true
				}
				return stateplugins.SessionDeleteNote{}, false
			}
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

func TestSessionDeleteDialogButtonsRightAlignedAndInsideClickShielded(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	a := &state.App{
		RT: rt,
		Sessions: []session.Summary{
			{ID: "s-del", Title: "你好（分叉）", MessageCount: 4},
		},
	}
	v := newView(a, &Host{})
	v.openSessionDeleteConfirm(a.Sessions[0])
	if a.SessionList.ConfirmDelete == nil {
		t.Fatal("打开删除确认框失败")
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			v.buildSessionDeleteDialog(a.MainWindow())
		})
	}, 640, 480)
	defer tester.Close()
	tester.Frame()

	msgs := locales.In("zh-Hans")
	dlgInfo, ok := tester.AccessByRole(ui.RoleDialog, msgs.SessionDeleteTitle())
	if !ok {
		msgs = locales.In("en")
		dlgInfo, ok = tester.AccessByRole(ui.RoleDialog, msgs.SessionDeleteTitle())
	}
	if !ok {
		t.Fatalf("找不到删除确认框无障碍节点，texts=%v", tester.Texts())
	}

	cancelBtn, okCancel := tester.AccessByRole(ui.RoleButton, msgs.CommonCancel())
	deleteBtn, okDelete := tester.AccessByRole(ui.RoleButton, msgs.CommonDelete())
	if !okCancel || !okDelete {
		t.Fatalf("删除确认框按钮缺失：cancel=%v delete=%v texts=%v", okCancel, okDelete, tester.Texts())
	}
	dialogMidX := dlgInfo.Bounds.X + dlgInfo.Bounds.W/2
	if cancelBtn.Bounds.X < dialogMidX {
		t.Fatalf("取消按钮应靠右对齐而非位于左侧：cancel=%+v delete=%+v dialog=%+v", cancelBtn.Bounds, deleteBtn.Bounds, dlgInfo.Bounds)
	}
	if gap := deleteBtn.Bounds.X - (cancelBtn.Bounds.X + cancelBtn.Bounds.W); gap < 4 || gap > 16 {
		t.Fatalf("取消与删除按钮应紧邻排列（约 8px），实际 gap=%.1f cancel=%+v delete=%+v", gap, cancelBtn.Bounds, deleteBtn.Bounds)
	}

	// 点击弹窗正文与内边距空白区：不得穿透暗幕关闭弹窗。
	detailText := msgs.SessionDeleteDetail("你好（分叉）", 4)
	detailRect, okDetail := tester.Find(detailText)
	if !okDetail {
		t.Fatalf("找不到删除说明文案 %q，texts=%v", detailText, tester.Texts())
	}
	tester.ClickAt(ui.Point{X: detailRect.X + detailRect.W/2, Y: detailRect.Y + detailRect.H/2})
	tester.Frame()
	if a.SessionList.ConfirmDelete == nil {
		t.Fatal("点击删除确认框正文不应关闭弹窗")
	}
	tester.ClickAt(ui.Point{X: dlgInfo.Bounds.X + 8, Y: dlgInfo.Bounds.Y + 8})
	tester.Frame()
	if a.SessionList.ConfirmDelete == nil {
		t.Fatal("点击删除确认框空白区域不应关闭弹窗")
	}

	// 点击暗幕外部应正常关闭。
	tester.Press(ui.Point{X: 12, Y: 12}, 0)
	tester.Release(ui.Point{X: 12, Y: 12})
	tester.Frame()
	if a.SessionList.ConfirmDelete != nil {
		t.Fatal("点击暗幕外部应关闭删除确认框")
	}
	assertCleanSessionSignals(t, tester)
}

func TestDeleteRechecksWorkspaceOwnership(t *testing.T) {
	for _, scenario := range []string{"fork", "changed_path"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			dataDir, root := t.TempDir(), t.TempDir()
			store := openU04SessionStore(t)
			rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: store})
			defer rt.Close(time.Second, nil, nil)
			sum, err := store.Create(ctx)
			if err != nil {
				t.Fatal(err)
			}
			makeDir := func(id string) string {
				t.Helper()
				dir, err := workspace.ChatWorkspaceDir(root, dataDir, id)
				if err != nil {
					t.Fatal(err)
				}
				if err := workspace.EnsureChatWorkspacePath(dir, root, dataDir); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "demo"), []byte("hi"), 0600); err != nil {
					t.Fatal(err)
				}
				return dir
			}
			confirmed := makeDir(sum.ID)
			sum, err = store.SetCWD(ctx, sum.ID, confirmed)
			if err != nil {
				t.Fatal(err)
			}
			var fork session.Summary
			if scenario == "fork" {
				fork, err = store.Fork(ctx, sum.ID, -1)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				other, err := store.Create(ctx)
				if err != nil {
					t.Fatal(err)
				}
				sum, err = store.SetCWD(ctx, sum.ID, makeDir(other.ID))
				if err != nil {
					t.Fatal(err)
				}
			}
			// 侧栏尚未看到分叉，是否共享必须查库。
			a := &state.App{Prefs: state.Preferences{ChatWorkspaceRoot: root}, RT: rt, DataDir: dataDir, History: []string{""}, Sessions: []session.Summary{sum}, SessionList: NewSessionListState()}
			newView(a, &Host{}).deleteSession(sum.ID, confirmed)
			if _, err := os.Stat(filepath.Join(sum.CWD, "demo")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(confirmed, "demo")); err != nil {
				t.Fatal(err)
			}
			if scenario == "fork" {
				survivor, err := store.Get(ctx, fork.ID)
				if err != nil || survivor.CWD != confirmed {
					t.Fatalf("分叉引用异常：%v", err)
				}
				if _, err := store.Get(ctx, sum.ID); !errors.Is(err, session.ErrSessionNotFound) {
					t.Fatalf("原会话应已删除：%v", err)
				}
			} else if a.SessionList.ConfirmDelete == nil {
				t.Fatal("目录变更后必须重新确认")
			}
		})
	}
}
