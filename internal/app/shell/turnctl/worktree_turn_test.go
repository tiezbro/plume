// worktree_turn_test.go 覆盖 turnctl 通过 *wt.Coordinator 准备工作树的核心语义：
// 消费勾选态并复位、新工作树 .plume/config.json 权限重算、建树/初始化失败阻断发送、取消中止与已有会话断联恢复。
package turnctl

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
)

func runTurnCtlGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Plume Test",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=Plume Test",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initTurnCtlGitRepoWithPlumeConfig(t *testing.T, permMode string) string {
	t.Helper()
	dir := t.TempDir()
	runTurnCtlGit(t, dir, "init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(dir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".plume", "config.json"), []byte(`{"permissionMode":"`+permMode+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runTurnCtlGit(t, dir, "add", ".plume/config.json")
	runTurnCtlGit(t, dir, "commit", "-m", "add plume config")
	return dir
}

func TestTurnCtlPrepareWorktreeCreateAndPermissionRecompute(t *testing.T) {
	ctx := context.Background()
	repo := initTurnCtlGitRepoWithPlumeConfig(t, "ask")
	tc, a, st := newTestTurnController(t)
	coord := wt.NewCoordinator(a.DataDir)
	tc.Worktree = coord
	a.Projects = []project.Project{{ID: "proj-wt", Name: "Repo", Path: repo}}
	a.Prefs.SelectedProjectID = "proj-wt"

	var cwdChangedTo string
	tc.OnWorktreeCWDChanged = func(_, _, newCWD string) { cwdChangedTo = newCWD }

	// 在 UI 线程开启勾选后，captureWorktreeLaunchOnUI 必须原子消费并复位勾选态。
	coord.SetPickForProject("proj-wt", true)
	projID, projRoot, selected := tc.captureWorktreeLaunchOnUI("", "proj-wt", repo)
	if projID != "proj-wt" || projRoot != repo || selected == nil || !*selected {
		t.Fatalf("unexpected captureWorktreeLaunchOnUI: pid=%q root=%q sel=%v", projID, projRoot, selected)
	}
	if coord.PickForProject("proj-wt") {
		t.Fatal("captureWorktreeLaunchOnUI must reset project pick after consuming")
	}

	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-wt", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{sum}
	view := &state.SessionView{Id: sum.ID}
	reply := tc.NewMessage(false, "", time.Now())
	snap := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view,
		reply:               reply,
		scopeSnap:           workspace.Scope{CWD: repo},
		worktreeCoord:       coord,
		onWorktreeCWDChange: tc.OnWorktreeCWDChanged,
		worktreeProjectID:   projID,
		worktreeProjectRoot: projRoot,
		worktreeSelected:    selected,
	}

	if !tc.prepareTurnWorkspaceForTurn(ctx, &snap, st, sum.ID, reply) {
		t.Fatalf("prepareTurnWorkspaceForTurn should succeed, reply failed=%q", reply.Failed)
	}
	if snap.scopeSnap.CWD == "" || snap.scopeSnap.CWD == repo || cwdChangedTo != snap.scopeSnap.CWD {
		t.Fatalf("expected worktree CWD updated and callback invoked, scope=%q cb=%q", snap.scopeSnap.CWD, cwdChangedTo)
	}
	persisted, err := st.Get(ctx, sum.ID)
	if err != nil || persisted.CWD != snap.scopeSnap.CWD {
		t.Fatalf("expected persisted CWD=%q, got %+v err=%v", snap.scopeSnap.CWD, persisted, err)
	}

	// 基于新工作树目录实时重算 `.plume/config.json` 收紧权限。
	effPerm, tightened, _, _ := ResolveTurnProjectConfigWithTightened(
		a.RT, sum.ID, "", snap.scopeSnap.CWD, "demo", project.GlobalSnapshot{PermissionMode: project.PermAuto}, agent.PermissionAuto,
	)
	if effPerm != agent.PermissionAsk || !tightened {
		t.Fatalf("expected tightened ask permission on new worktree CWD, got perm=%q tightened=%v", effPerm, tightened)
	}

	// 已有会话断联后再次准备：自动原处检出恢复。
	rec, ok, err := coord.Engine().Store().GetSession(sum.ID)
	if err != nil || !ok {
		t.Fatalf("expected stored worktree record: ok=%v err=%v", ok, err)
	}
	if err := os.RemoveAll(rec.Root); err != nil {
		t.Fatal(err)
	}
	runTurnCtlGit(t, repo, "worktree", "prune")
	existingSnap := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view,
		reply:               reply,
		sessionID:           sum.ID,
		scopeSnap:           workspace.Scope{CWD: snap.scopeSnap.CWD},
		worktreeCoord:       coord,
		worktreeProjectID:   "proj-wt",
		worktreeProjectRoot: repo,
	}
	if !tc.prepareTurnWorkspaceForTurn(ctx, &existingSnap, st, sum.ID, reply) {
		t.Fatalf("existing detached worktree restore failed: failed=%q", reply.Failed)
	}
	if _, statErr := os.Stat(existingSnap.scopeSnap.CWD); statErr != nil {
		t.Fatalf("restored worktree path should exist: %v", statErr)
	}
}

func TestTurnCtlPrepareWorktreeAbortsOnInitCreateOrCancel(t *testing.T) {
	ctx := context.Background()
	repo := initTurnCtlGitRepoWithPlumeConfig(t, "auto")
	tc, a, st := newTestTurnController(t)
	coord := wt.NewCoordinator(a.DataDir)
	tc.Worktree = coord

	// 1. 初始化脚本失败必须阻断发送（返回 false 且 FinishReply 记录错误）。
	sum1, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	view1 := &state.SessionView{Id: sum1.ID}
	reply1 := tc.NewMessage(false, "", time.Now())
	sel := true
	snap1 := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view1,
		reply:               reply1,
		scopeSnap:           workspace.Scope{CWD: repo},
		worktreeCoord:       coord,
		worktreeProjectID:   "p1",
		worktreeProjectRoot: repo,
		worktreeSelected:    &sel,
		runWorktreeInit: func(_ context.Context, _ corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
			return corescripts.WorktreeInitOutcome{}, errors.New("init boom")
		},
	}
	if tc.prepareTurnWorkspaceForTurn(ctx, &snap1, st, sum1.ID, reply1) {
		t.Fatal("init failure must abort turn")
	}
	if !strings.Contains(reply1.Failed, "init boom") {
		t.Fatalf("expected FinishReply failure to mention init boom, got %q", reply1.Failed)
	}

	// 2. 建树失败（无提交空仓）必须阻断发送且不静默回落。
	emptyRepo := t.TempDir()
	runTurnCtlGit(t, emptyRepo, "init", "-b", "main")
	sum2, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p2", CWD: emptyRepo})
	if err != nil {
		t.Fatal(err)
	}
	view2 := &state.SessionView{Id: sum2.ID}
	reply2 := tc.NewMessage(false, "", time.Now())
	snap2 := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view2,
		reply:               reply2,
		scopeSnap:           workspace.Scope{CWD: emptyRepo},
		worktreeCoord:       coord,
		worktreeProjectID:   "p2",
		worktreeProjectRoot: emptyRepo,
		worktreeSelected:    &sel,
	}
	if tc.prepareTurnWorkspaceForTurn(ctx, &snap2, st, sum2.ID, reply2) {
		t.Fatal("create failure must abort turn instead of falling back")
	}
	if reply2.Failed == "" {
		t.Fatal("create failure must set reply.Failed")
	}

	// 3. 上下文取消必须以 StopReasonAborted 收尾而非报错。
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	view3 := &state.SessionView{Id: "s-cancel"}
	reply3 := tc.NewMessage(false, "", time.Now())
	snap3 := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view3,
		reply:               reply3,
		scopeSnap:           workspace.Scope{CWD: repo},
		worktreeCoord:       coord,
		worktreeProjectID:   "p1",
		worktreeProjectRoot: repo,
		worktreeSelected:    &sel,
	}
	if tc.prepareTurnWorkspaceForTurn(canceledCtx, &snap3, st, "s-cancel", reply3) {
		t.Fatal("canceled context must abort turn")
	}
	if view3.LastStop == nil || view3.LastStop.Reason != session.StopReasonAborted || reply3.Failed != "" || !reply3.Stopped {
		t.Fatalf("canceled context should finish as StopReasonAborted without Failed, stop=%+v failed=%q stopped=%v", view3.LastStop, reply3.Failed, reply3.Stopped)
	}

	// 4. 工作树已建但会话库写盘失败时严禁吞错：阻断本轮且绝不伪造侧栏摘要。
	sum4, err := st.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p4", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{sum4}
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_session_cwd_update
		BEFORE UPDATE ON sessions
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_session_cwd');
		END;
	`)
	defer execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER IF EXISTS fail_session_cwd_update;`)
	view4 := &state.SessionView{Id: sum4.ID}
	reply4 := tc.NewMessage(false, "", time.Now())
	var cwdNotified string
	snap4 := turnLaunchSnapshot{
		rt:                  a.RT,
		UpdateAndNotify:     func(fn func()) { fn() },
		view:                view4,
		reply:               reply4,
		scopeSnap:           workspace.Scope{CWD: repo},
		worktreeCoord:       coord,
		onWorktreeCWDChange: func(_, _, newCWD string) { cwdNotified = newCWD },
		worktreeProjectID:   "p4",
		worktreeProjectRoot: repo,
		worktreeSelected:    &sel,
	}
	if tc.prepareTurnWorkspaceForTurn(ctx, &snap4, st, sum4.ID, reply4) {
		t.Fatal("persist error during PrepareTurnWorkspace must abort turn")
	}
	if !strings.Contains(reply4.Failed, "disk_full_session_cwd") {
		t.Fatalf("expected FinishReply to surface persist error, got %q", reply4.Failed)
	}
	if cwdNotified == "" || cwdNotified == repo {
		t.Fatalf("created worktree directory should still notify onWorktreeCWDChange, got %q", cwdNotified)
	}
	if gotSum, ok := a.FindSession(sum4.ID); !ok || gotSum.CWD != repo {
		t.Fatalf("persist failure must not forge session summary CWD: ok=%v sum=%+v", ok, gotSum)
	}
}
