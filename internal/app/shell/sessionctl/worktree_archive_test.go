// worktree_archive_test.go 覆盖 sessionctl 归档/删除唯一收尾链、工作树世代防竞态（A004）、
// 活跃会话查询失败中止自动清理（A006）、OnWorktreeCWDChanged 失效目标过滤以及工作树能力钩子。
package sessionctl

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func runSessionCtlGit(t *testing.T, dir string, args ...string) string {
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

func initSessionCtlGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runSessionCtlGit(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSessionCtlGit(t, dir, "add", "README.md")
	runSessionCtlGit(t, dir, "commit", "-m", "initial")
	return dir
}

func drainDispatchUntil(t *testing.T, ch <-chan func(), cond func() bool, desc string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatalf("timeout waiting for %s", desc)
		}
	}
}

func drainPendingDispatches(ch <-chan func()) {
	for {
		select {
		case fn := <-ch:
			fn()
		default:
			return
		}
	}
}

// TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection 覆盖 A004：
// 快速连续归档、恢复与删除同一会话时，迟到的恢复回调不得复活摘要/窗口或覆写新目录，磁盘与协调器以最后一次有效操作为准。
func TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection(t *testing.T) {
	ctx := context.Background()
	repo := initSessionCtlGitRepo(t)
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	dispatchCh := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Store:    store,
		Dispatch: func(fn func()) { dispatchCh <- fn },
	})
	t.Cleanup(func() { rt.Close(2*time.Second, nil, nil) })

	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a004", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}

	app := &state.App{
		RT:             rt,
		DataDir:        dataDir,
		Projects:       []project.Project{{ID: "proj-a004", Name: "ProjA004", Path: repo}},
		Sessions:       []session.Summary{sum},
		Views:          map[string]*state.SessionView{},
		SessionWindows: map[string]*state.SessionPopoutWindow{},
		SessionList:    sidebarsess.NewSessionListState(),
	}
	app.Composer.InitDefaults()
	app.AgentRuntime.Workflow.EnsureInit()

	ctrl := New(app)
	coord := ctrl.InitWorktree(dataDir)
	drainPendingDispatches(dispatchCh)

	sel := true
	wsRes, updated, err := sessionops.PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID:        sum.ID,
		ProjectID:        "proj-a004",
		ProjectRoot:      repo,
		FallbackCWD:      repo,
		IsNewSession:     true,
		WorktreeSelected: &sel,
	})
	if err != nil || updated == nil {
		t.Fatalf("PrepareTurnWorkspace failed: res=%+v sum=%+v err=%v", wsRes, updated, err)
	}
	app.Sessions[0] = *updated
	wtRoot := wsRes.Record.Root
	// 在工作树内提交 1 个干净改动，使归档进入收回目录并保留分支（Detached=true），便于测试随后原处检出恢复。
	if err := os.WriteFile(filepath.Join(wsRes.CWD, "feature.txt"), []byte("committed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runSessionCtlGit(t, wsRes.CWD, "add", "feature.txt")
	runSessionCtlGit(t, wsRes.CWD, "commit", "-m", "worktree commit")

	// 先归档并等待工作树目录被收回（Detached=true），确保随后取消归档需要真正执行检出恢复。
	app.Sessions[0].Archived = true
	if _, err := store.SetArchived(ctx, sum.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a004", updated.CWD, true)
	drainDispatchUntil(t, dispatchCh, func() bool {
		snap, ok := coord.SnapshotOf(sum.ID)
		return ok && snap.Detached
	}, "archive detach")

	// 场景 1：恢复操作正在执行初始化脚本（已检出目录）时，用户立刻重新归档：
	// 恢复结果回主线程后因世代号与归档态不匹配被丢弃，随后重新归档收回目录。
	restoreEntered := make(chan struct{}, 1)
	releaseRestore := make(chan struct{})
	ctrl.RunWorktreeInit = func(_ context.Context, _ corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
		select {
		case restoreEntered <- struct{}{}:
		default:
		}
		<-releaseRestore
		return corescripts.WorktreeInitOutcome{}, nil
	}

	app.Sessions[0].Archived = false
	if _, err := store.SetArchived(ctx, sum.ID, false); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a004", repo, false)
	select {
	case <-restoreEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("A004: restore RunWorktreeInit was not reached")
	}

	// 在恢复完成前主线程重新归档并修改摘要目录为新值，随后放行旧恢复协程。
	app.Sessions[0].Archived = true
	app.Sessions[0].CWD = repo
	if _, err := store.SetArchived(ctx, sum.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a004", repo, true)
	close(releaseRestore)

	drainDispatchUntil(t, dispatchCh, func() bool {
		snap, ok := coord.SnapshotOf(sum.ID)
		return ok && snap.Detached
	}, "re-archive detach after stale restore")
	drainPendingDispatches(dispatchCh)

	if !app.Sessions[0].Archived || app.Sessions[0].CWD != repo {
		t.Fatalf("A004: stale restore must not overwrite newer archive intent or CWD: %+v", app.Sessions[0])
	}

	// 场景 2：再次恢复期间立刻删除同一会话：
	// 迟到恢复结果不得复活内存会话/弹出窗，且删除最终彻底移除磁盘工作树与协调器记录。
	restoreEntered2 := make(chan struct{}, 1)
	releaseRestore2 := make(chan struct{})
	ctrl.RunWorktreeInit = func(_ context.Context, _ corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
		select {
		case restoreEntered2 <- struct{}{}:
		default:
		}
		<-releaseRestore2
		return corescripts.WorktreeInitOutcome{}, nil
	}

	app.Sessions[0].Archived = false
	if _, err := store.SetArchived(ctx, sum.ID, false); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a004", repo, false)
	select {
	case <-restoreEntered2:
	case <-time.After(5 * time.Second):
		t.Fatal("A004: second restore RunWorktreeInit was not reached")
	}

	// 模拟删除会话（删库 + CleanupDeletedSessions + OnSessionArchivedOrDeleted）。
	if err := store.Delete(ctx, sum.ID); err != nil {
		t.Fatal(err)
	}
	ctrl.SidebarSess = &sidebarsess.Host{
		OnSessionArchivedOrDeleted: ctrl.OnSessionArchivedOrDeleted,
	}
	ctrl.CleanupDeletedSessions([]string{sum.ID}, nil)
	close(releaseRestore2)

	drainDispatchUntil(t, dispatchCh, func() bool {
		_, hasRec := capext.LookupWorktreeRecord(coord, sum.ID)
		_, statErr := os.Stat(wtRoot)
		return !hasRec && errors.Is(statErr, os.ErrNotExist)
	}, "delete cleanup after in-flight restore")
	drainPendingDispatches(dispatchCh)

	if _, exists := app.FindSession(sum.ID); exists {
		t.Fatalf("A004: deleted session %q must not be resurrected in app.Sessions", sum.ID)
	}
	if app.SessionWindows[sum.ID] != nil || app.Views[sum.ID] != nil {
		t.Fatal("A004: deleted session must not resurrect window or view")
	}
	if _, err := store.Get(ctx, sum.ID); err == nil {
		t.Fatal("A004: deleted session must remain absent from session store")
	}
}

// TestHandleWorktreeArchiveAbortsAutoCleanWhenActiveQueryFails 覆盖 A006：
// 归档触发后台清理时，若活跃会话集合查询失败，必须中止 AutoClean 并上报错误，严禁用空集误清其他活跃工作树。
func TestHandleWorktreeArchiveAbortsAutoCleanWhenActiveQueryFails(t *testing.T) {
	ctx := context.Background()
	repo := initSessionCtlGitRepo(t)
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "sessions.db")
	store, err := session.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}

	dispatchCh := make(chan func(), 32)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Store:    store,
		Dispatch: func(fn func()) { dispatchCh <- fn },
	})
	t.Cleanup(func() { rt.Close(2*time.Second, nil, nil) })

	sArchive, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a006", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	sKeep1, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a006", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}
	sKeep2, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a006", CWD: repo})
	if err != nil {
		t.Fatal(err)
	}

	app := &state.App{
		RT:       rt,
		DataDir:  dataDir,
		Sessions: []session.Summary{sArchive, sKeep1, sKeep2},
		Views:    map[string]*state.SessionView{},
	}
	ctrl := New(app)
	coord := ctrl.InitWorktree(dataDir)
	drainPendingDispatches(dispatchCh)

	if err := coord.SaveConfig(wt.Config{AutoClean: true, KeepLimit: 1}); err != nil {
		t.Fatal(err)
	}
	sel := true
	wt1, _, err := sessionops.PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: sKeep1.ID, ProjectID: "proj-a006", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil {
		t.Fatal(err)
	}
	wt2, _, err := sessionops.PrepareTurnWorkspace(ctx, coord, store, wt.TurnWorkspaceRequest{
		SessionID: sKeep2.ID, ProjectID: "proj-a006", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil {
		t.Fatal(err)
	}

	var (
		errMu      sync.Mutex
		reportedOp []string
	)
	doneCh := make(chan struct{}, 4)
	ctrl.OnWorktreeOpError = func(op, _ string, err error) {
		if err != nil {
			errMu.Lock()
			reportedOp = append(reportedOp, op)
			errMu.Unlock()
			select {
			case doneCh <- struct{}{}:
			default:
			}
		}
	}

	// 关闭底层会话库模拟 CollectWorktreeSessionSets 失败。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sArchive.ID, "proj-a006", repo, true)

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("A006: expected worktree auto clean error report when active session query fails")
	}
	drainDispatchUntil(t, dispatchCh, func() bool {
		return len(ctrl.worktreeArchiveCancel) == 0
	}, "archive dispatch completion")

	errMu.Lock()
	hasAutoCleanErr := slices.Contains(reportedOp, "worktree auto clean")
	errMu.Unlock()
	if !hasAutoCleanErr {
		t.Fatalf("A006: expected 'worktree auto clean' error report, got %v", reportedOp)
	}
	for _, root := range []string{wt1.Record.Root, wt2.Record.Root} {
		if _, statErr := os.Stat(root); statErr != nil {
			t.Fatalf("A006: active worktree %q must remain intact when active query fails: %v", root, statErr)
		}
	}
}

// TestOnWorktreeCWDChangedIgnoresInvalidTargetsAndScopesWorkspaceSwitch 覆盖 N011：
// 已删除/未知/已弃置/已归档目标必须被忽略；非当前有效会话仅刷新 Git 状态不切换当前工作区；当前活动会话才触发 OnWorkspaceChanged。
func TestOnWorktreeCWDChangedIgnoresInvalidTargetsAndScopesWorkspaceSwitch(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(func()) {}})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	app := &state.App{
		RT: rt,
		Sessions: []session.Summary{
			{ID: "active", CWD: "/tmp/active"},
			{ID: "bg", CWD: "/tmp/bg"},
			{ID: "archived", CWD: "/tmp/archived", Archived: true},
		},
		Views: map[string]*state.SessionView{
			"disposed": {Id: "disposed", Disposed: true},
		},
	}
	app.Composer.InitDefaults()
	app.CommitActiveSession("active")

	workspaceSwitches := 0
	ctrl := New(app)
	ctrl.SidebarProj = &sidebarproj.Host{
		SyncOpenPanelsWorkspace: func(bool) { workspaceSwitches++ },
	}

	// 1. 失效目标（空 ID、未知会话、已弃置视图、已归档会话）均不得改写 GitStatusPath 或触发工作区切换。
	for _, invalidSID := range []string{"", "deleted-or-unknown", "disposed", "archived"} {
		ctrl.OnWorktreeCWDChanged(invalidSID, "p1", "/tmp/should-ignore")
	}
	if app.Workspace.GitStatusPath != "" || app.Workspace.GitStatusGen != 0 || workspaceSwitches != 0 {
		t.Fatalf("invalid targets must be ignored: path=%q gen=%d switches=%d",
			app.Workspace.GitStatusPath, app.Workspace.GitStatusGen, workspaceSwitches)
	}

	// 2. 有效但非当前会话：刷新 Git 状态，但不触发 sidebarproj.OnWorkspaceChanged。
	ctrl.OnWorktreeCWDChanged("bg", "p1", "/tmp/bg-wt")
	if app.Workspace.GitStatusPath != "/tmp/bg-wt" || app.Workspace.GitStatusGen != 1 || workspaceSwitches != 0 {
		t.Fatalf("non-current valid target should refresh git only: path=%q gen=%d switches=%d",
			app.Workspace.GitStatusPath, app.Workspace.GitStatusGen, workspaceSwitches)
	}

	// 3. 当前活动会话：先落库更新摘要 CWD，再通知 OnWorktreeCWDChanged 刷新 Git 状态并触发 sidebarproj.OnWorkspaceChanged。
	app.Sessions[0].CWD = "/tmp/active-wt"
	ctrl.OnWorktreeCWDChanged("active", "p1", "/tmp/active-wt")
	if app.Workspace.GitStatusPath != "/tmp/active-wt" || workspaceSwitches != 1 {
		t.Fatalf("current active target must trigger workspace switch: path=%q switches=%d",
			app.Workspace.GitStatusPath, workspaceSwitches)
	}
}

// TestOnSessionArchivedOrDeletedUniqueExecutionChain 验证归档、取消归档与删除的唯一收尾链（S068-S070）：
// 归档保留活动轮次并只发一次归档钩子；取消归档只发 archived=false 观察载荷；删除完整清理且 settled 会话去重。
func TestOnSessionArchivedOrDeletedUniqueExecutionChain(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { fn() }})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	turnCanceled := 0
	app := &state.App{
		RT: rt,
		Sessions: []session.Summary{
			{ID: "s-live", ProjectID: "p1", CWD: "/tmp/s-live"},
			{ID: "s-del", ProjectID: "p1", CWD: "/tmp/s-del"},
			{ID: "s-settled", ProjectID: "p1", CWD: "/tmp/s-settled"},
		},
		Views: map[string]*state.SessionView{
			"s-live": {Id: "s-live", Cancel: func() { turnCanceled++ }},
		},
		SessionWindows: map[string]*state.SessionPopoutWindow{
			"s-live": {SessionID: "s-live"},
		},
		SessionList: sidebarsess.NewSessionListState(),
	}
	app.Composer.InitDefaults()
	app.AgentRuntime.Workflow.EnsureInit()

	var (
		steps        []string
		hooks        []pluginapi.HookEvent
		observations []struct {
			topic   string
			sid     string
			payload any
		}
	)
	ctrl := New(app)
	ctrl.DeskWin = &deskwin.Host{}
	ctrl.OnSessionArchivedRuntime = func(sid string) { steps = append(steps, "archive-rt:"+sid) }
	ctrl.OnStageSessionArchived = func(sid string, archived bool) {
		if archived {
			steps = append(steps, "stage-archive:"+sid)
		}
	}
	ctrl.OnSessionDeletedUI = func(sid string) { steps = append(steps, "del-ui:"+sid) }
	ctrl.ForgetTurnSyncSession = func(sid string) { steps = append(steps, "del-barrier:"+sid) }
	ctrl.ClearSubagentTabs = func(sid string) { steps = append(steps, "del-subtabs:"+sid) }
	ctrl.OnStageSessionDeleted = func(sid string) { steps = append(steps, "stage-del:"+sid) }
	ctrl.OnSessionDeletedNotify = func(sid string) { steps = append(steps, "del-ext:"+sid) }
	ctrl.PublishLifecycleHook = func(ev pluginapi.HookEvent) {
		hooks = append(hooks, ev)
		steps = append(steps, "hook:"+string(ev.Name)+":"+ev.SessionID)
	}
	ctrl.PublishObservation = func(topic, sid string, payload any) {
		observations = append(observations, struct {
			topic   string
			sid     string
			payload any
		}{topic: topic, sid: sid, payload: payload})
	}

	// 1. 首次归档：保留运行中轮次、执行归档清理、关闭独立窗、通知分屏、仅发布一次 session.archived。
	ctrl.OnSessionArchivedOrDeleted("s-live", false, false)
	if turnCanceled != 0 {
		t.Fatalf("archiving must keep active turn running, got cancel count=%d", turnCanceled)
	}
	if app.SessionWindows["s-live"] != nil {
		t.Fatal("archiving must close associated session popout window")
	}
	wantArchiveSteps := []string{
		"archive-rt:s-live",
		"stage-archive:s-live",
		"hook:session.archived:s-live",
	}
	if !slices.Equal(steps, wantArchiveSteps) {
		t.Fatalf("unexpected archive step order: got=%v want=%v", steps, wantArchiveSteps)
	}

	// 2. 重复归档（wasArchived=true）：不得重复清理或重复广播。
	ctrl.OnSessionArchivedOrDeleted("s-live", false, true)
	if len(steps) != len(wantArchiveSteps) || len(hooks) != 1 {
		t.Fatalf("already-archived call must not double emit: steps=%v hooks=%v", steps, hooks)
	}

	// 3. 取消归档：仅发送 archived=false 观察载荷，绝不触发 session.archived 清理钩子。
	ctrl.PublishSidebarSessionLifecycle(string(pluginapi.EventSessionArchived), "s-live", "", "p1", "/tmp/s-live", false, false)
	if len(hooks) != 1 {
		t.Fatalf("unarchive must not emit session.archived cleanup hook, hooks=%v", hooks)
	}
	if len(observations) != 1 || observations[0].topic != string(pluginapi.EventSessionArchived) || observations[0].sid != "s-live" {
		t.Fatalf("unarchive must emit single observation payload, got=%+v", observations)
	}
	lp, ok := observations[0].payload.(pluginruntime.SessionLifecyclePayload)
	if !ok || lp.Archived == nil || *lp.Archived {
		t.Fatalf("unarchive observation payload must carry archived=false, got=%#v", observations[0].payload)
	}

	// 4. 删除（含 CleanupDeletedSessions 重复 ID 去重与 settled 跳过 RT 清理）：按既定顺序唯一执行。
	steps = nil
	ctrl.SidebarSess = &sidebarsess.Host{
		OnSessionArchivedOrDeleted: ctrl.OnSessionArchivedOrDeleted,
	}
	ctrl.CleanupDeletedSessions([]string{"s-del", "s-del", "s-settled"}, map[string]bool{"s-settled": true})
	wantDelPrefix := []string{
		"del-ui:s-del",
		"del-barrier:s-del",
		"del-subtabs:s-del",
		"stage-del:s-del",
		"hook:session.deleted:s-del",
		"del-ext:s-del",
		"del-ui:s-settled",
		"del-barrier:s-settled",
		"del-subtabs:s-settled",
		"stage-del:s-settled",
		"hook:session.deleted:s-settled",
		"del-ext:s-settled",
	}
	if !slices.Equal(steps, wantDelPrefix) {
		t.Fatalf("unexpected delete execution chain: got=%v want=%v", steps, wantDelPrefix)
	}
}

// TestWorktreeOpsFailClosedAndWorkspaceHelpers 验证 WorktreeOps fail-closed、工作区变更通知、目录选择与路径揭示。
func TestWorktreeOpsFailClosedAndWorkspaceHelpers(t *testing.T) {
	ctx := context.Background()
	repo := initSessionCtlGitRepo(t)
	dataDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	app := &state.App{
		RT:       rt,
		DataDir:  dataDir,
		Sessions: []session.Summary{{ID: "s-wt", ProjectID: "p1", CWD: repo}},
		Views:    map[string]*state.SessionView{},
	}
	ctrl := New(app)
	coord := ctrl.InitWorktree(dataDir)

	// 1. NotifyWorkspaceMutated / NotifyBranchWorkspaceMutated 转发到注入屏障回调。
	var mutatedCWD string
	var mutatedPaths []string
	ctrl.OnWorkspaceMutated = func(cwd string, paths ...string) {
		mutatedCWD = cwd
		mutatedPaths = append([]string(nil), paths...)
	}
	ctrl.NotifyBranchWorkspaceMutated(repo)
	if mutatedCWD != repo || !slices.Equal(mutatedPaths, []string{".git/HEAD"}) {
		t.Fatalf("NotifyBranchWorkspaceMutated mismatch: cwd=%q paths=%v", mutatedCWD, mutatedPaths)
	}

	// 2. PickWorktreeRootDir 在无 Dispatch 时同步返回修剪后的所选目录。
	app.Host.OpenDirDialog = func(mygo.OpenDialogOptions) ([]string, error) {
		return []string{"  " + repo + "  "}, nil
	}
	var picked string
	var pickErr error
	ctrl.PickWorktreeRootDir(func(p string, err error) {
		picked, pickErr = p, err
	})
	if pickErr != nil || picked != repo {
		t.Fatalf("PickWorktreeRootDir mismatch: picked=%q err=%v", picked, pickErr)
	}

	// 3. WorktreeOps 在 UI 调度不可用（取消 ctx）时，IsSessionRunning 必须 fail-closed 拦截合并。
	sel := true
	wsRes, _, err := sessionops.PrepareTurnWorkspace(ctx, coord, nil, wt.TurnWorkspaceRequest{
		SessionID: "s-wt", ProjectID: "p1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := ctrl.WorktreeOps(nil)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ops.Merge(canceledCtx, pluginapi.WorktreeMergeRequest{SessionID: "s-wt"}); err == nil {
		t.Fatal("WorktreeOps.Merge must fail-closed when session running state cannot be verified")
	}

	// 4. RevealWorktreePath 走注入的 RevealPathFn，preferRoot 区分 CWD 与 Root。
	var revealed string
	app.Host.RevealPathFn = func(p string) { revealed = p }
	if err := ctrl.RevealWorktreePath("s-wt", true); err != nil || revealed != wsRes.Record.Root {
		t.Fatalf("RevealWorktreePath mismatch: revealed=%q want=%q err=%v", revealed, wsRes.Record.Root, err)
	}
}
