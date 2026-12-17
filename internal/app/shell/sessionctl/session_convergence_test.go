// session_convergence_test.go 覆盖 U05（会话视图交错加载、删除、归档与无头清理）与 U06（工作树恢复迟到项目切换保护）。
package sessionctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/storage/sqlitedb"
)

func TestU05SessionViewLoadLifecycleDeleteArchiveAndHeadless(t *testing.T) {
	t.Run("interleaved_old_success_and_error_do_not_corrupt_replacement_view", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		store, err := session.Open(ctx, filepath.Join(dir, "sessions.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })

		sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "主会话"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Append(ctx, sum.ID, llm.Message{
			Role:    llm.RoleUser,
			Content: []llm.Content{{Type: "text", Text: "磁盘历史消息"}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-disk", Text: "磁盘排队"}); err != nil {
			t.Fatal(err)
		}

		updates := make(chan func(), 16)
		rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Store: store, Dispatch: func(fn func()) { updates <- fn }})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
		a := &state.App{RT: rt, Views: map[string]*state.SessionView{}}
		a.InsertSessionSummary(sum, 0)
		a.AgentRuntime.Workflow.EnsureInit()
		ctrl := New(a)

		// 1. 首次 ShowSession 创建 view1 并启动后台读取；重复 ShowSession 不再重复派发加载。
		ctrl.ShowSession(sum.ID)
		view1 := a.Views[sum.ID]
		if view1 == nil || !view1.Loading {
			t.Fatalf("首次 ShowSession 应创建 Loading=true 视图，got=%+v", view1)
		}
		ctrl.ShowSession(sum.ID)
		if a.Views[sum.ID] != view1 {
			t.Fatal("已存在活视图时重复 ShowSession 不得替换原视图")
		}

		var staleLoadCB func()
		select {
		case staleLoadCB = <-updates:
		case <-time.After(3 * time.Second):
			t.Fatal("等待首次加载回包超时")
		}
		if len(updates) != 0 {
			t.Fatalf("重复 ShowSession 不得启动第二次后台读取，got=%d", len(updates))
		}

		// 2. 在 view1 回包前替换成新视图 view2，再放行旧成功与旧失败回包。
		a.DetachSessionView(sum.ID, view1)
		view2, created := a.EnsureSessionView(sum.ID)
		if !created || view2 == nil || view2 == view1 {
			t.Fatalf("应登记全新视图 view2，created=%v same=%v", created, view2 == view1)
		}
		view2.Messages = []*state.ChatMessage{{Id: 99, Mine: true, Text: "新视图消息"}}
		view2.Queue = []session.QueueItem{{ID: "q-new-view", Text: "新视图队列"}}

		staleLoadCB()
		ctrl.applyLoadedSession(sum.ID, view1, 0, nil, nil, session.ContextRecord{}, errors.New("stale load fail"))
		if !view1.Loading {
			t.Fatal("指针失配的旧回包不得在校验前改写旧视图 Loading 标记")
		}
		if a.Views[sum.ID] != view2 || view2.Disposed || a.ErrorText != "" {
			t.Fatalf("旧成功或旧失败回包不得破坏新视图或污染 ErrorText: same=%v disposed=%v err=%q",
				a.Views[sum.ID] == view2, view2.Disposed, a.ErrorText)
		}
		if len(view2.Messages) != 1 || len(view2.Queue) != 1 || view2.Queue[0].ID != "q-new-view" {
			t.Fatalf("旧回包不得污染新视图消息与队列: msgs=%d queue=%+v", len(view2.Messages), view2.Queue)
		}
	})

	t.Run("load_error_disposes_and_detaches_only_loading_view_and_disposed_refuses_reuse", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		store, err := session.Open(ctx, filepath.Join(dir, "sessions.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		updates := make(chan func(), 8)
		rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Store: store, Dispatch: func(fn func()) { updates <- fn }})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
		a := &state.App{RT: rt, Views: map[string]*state.SessionView{}}
		ctrl := New(a)

		vErr, created := a.EnsureSessionView("s-err")
		if !created || vErr == nil {
			t.Fatal("应成功创建 s-err 视图")
		}
		vErr.Loading = true
		ctrl.applyLoadedSession("s-err", vErr, 0, nil, nil, session.ContextRecord{}, errors.New("read failed"))
		if vErr.Loading || !vErr.Disposed || a.Views["s-err"] != nil || a.ErrorText != "read failed" {
			t.Fatalf("加载失败应清除 Loading、标记 Disposed、摘除视图并报错: loading=%v disposed=%v inMap=%v err=%q",
				vErr.Loading, vErr.Disposed, a.Views["s-err"] != nil, a.ErrorText)
		}

		// 已释放实例残留时 ShowSession 拒绝复用且不发起读取。
		disp := &state.SessionView{Id: "s-disp", Disposed: true}
		a.Views["s-disp"] = disp
		ctrl.ShowSession("s-disp")
		if a.Views["s-disp"] != disp || len(updates) != 0 {
			t.Fatal("已释放视图必须拒绝复用且不得触发后台读取")
		}
	})

	t.Run("merge_queue_plan_mode_rev_formal_delete_archive_headless_and_duplicate_callbacks", func(t *testing.T) {
		rt := state.NewRuntime(state.RuntimeOptions{})
		t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
		a := &state.App{
			RT:          rt,
			Views:       map[string]*state.SessionView{},
			History:     []string{""},
			SessionList: sidebarsess.NewSessionListState(),
		}
		a.Composer.InitDefaults()
		a.AgentRuntime.Workflow.EnsureInit()
		ctrl := New(a)
		ctrl.SidebarProj = &sidebarproj.Host{}

		// 1. 加载合并队列、上下文与 PlanModeRev 校验。
		a.InsertSessionSummary(session.Summary{ID: "s-load"}, 0)
		vLoad, _ := a.EnsureSessionView("s-load")
		vLoad.Loading = true
		vLoad.Queue = []session.QueueItem{{ID: "q-live", Text: "实时新增"}}
		startRev := a.AgentRuntime.Workflow.PlanModeRev["s-load"]
		a.AgentRuntime.Workflow.PlanModeBySess["s-load"] = true
		a.AgentRuntime.Workflow.PlanModeRev["s-load"] = startRev + 1
		genBefore := vLoad.QueueOpGen

		ctrl.applyLoadedSession("s-load", vLoad, startRev, nil,
			[]session.QueueItem{{ID: "q-disk", Text: "磁盘项"}},
			session.ContextRecord{
				PlanMode: false,
				Runs:     []session.CompactionRun{{ID: "cmp-1"}},
				Stop:     &session.TurnStop{Reason: session.StopReasonInterrupted},
			}, nil)
		if vLoad.Loading || len(vLoad.Queue) != 2 || vLoad.Queue[0].ID != "q-disk" || vLoad.Queue[1].ID != "q-live" {
			t.Fatalf("加载队列合并异常: loading=%v queue=%+v", vLoad.Loading, vLoad.Queue)
		}
		if vLoad.QueueOpGen <= genBefore || !a.AgentRuntime.Workflow.PlanModeBySess["s-load"] || len(vLoad.CompactionRuns) != 1 || vLoad.LastStop == nil {
			t.Fatalf("加载上下文/PlanModeRev/QueueOpGen 异常: gen=%d plan=%v runs=%d stop=%+v",
				vLoad.QueueOpGen, a.AgentRuntime.Workflow.PlanModeBySess["s-load"], len(vLoad.CompactionRuns), vLoad.LastStop)
		}

		// 2. 归档不停止活跃轮次，重复归档不重复广播。
		cancelCount := 0
		vLoad.Cancel = func() { cancelCount++ }
		archiveCalls := 0
		ctrl.OnSessionArchivedRuntime = func(string) { archiveCalls++ }
		ctrl.OnSessionArchivedOrDeleted("s-load", false, false)
		ctrl.OnSessionArchivedOrDeleted("s-load", false, true)
		if cancelCount != 0 || archiveCalls != 1 {
			t.Fatalf("归档应保留活跃轮次且只执行一次归档收尾: cancel=%d archiveCalls=%d", cancelCount, archiveCalls)
		}

		// 3. 无头正式删除去重 + 重复回调幂等。
		deletedCalls := 0
		ctrl.SidebarSess = &sidebarsess.Host{
			OnSessionArchivedOrDeleted: func(_ string, deleted, _ bool) {
				if deleted {
					deletedCalls++
				}
			},
		}
		a.CommitActiveSession("s-load")
		ctrl.CleanupDeletedSessions([]string{"s-load", "s-load", " "}, nil)
		ctrl.CleanupDeletedSessions([]string{"s-load"}, nil)
		if !vLoad.Disposed || cancelCount != 1 || a.Views["s-load"] != nil {
			t.Fatalf("正式删除应取消并摘除视图一次: disposed=%v cancel=%d inMap=%v", vLoad.Disposed, cancelCount, a.Views["s-load"] != nil)
		}
		if _, found := a.FindSession("s-load"); found || a.CurrentID != "" {
			t.Fatalf("无头删除应移除摘要并重置当前会话: found=%v cur=%q", found, a.CurrentID)
		}
		if deletedCalls != 1 {
			t.Fatalf("重复回调只能发一次删除事件，实际 %d 次", deletedCalls)
		}
	})
}

func TestU06WorktreeArchiveLateRestoreGuardsProjectSwitchAndFields(t *testing.T) {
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

	sum, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: repo, Title: "初始标题"})
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	app := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Projects: []project.Project{
			{ID: "proj-a", Name: "ProjA", Path: repo},
			{ID: "proj-b", Name: "ProjB", Path: otherDir},
		},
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
		SessionID: sum.ID, ProjectID: "proj-a", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || updated == nil {
		t.Fatalf("PrepareTurnWorkspace failed: res=%+v updated=%+v err=%v", wsRes, updated, err)
	}
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) {
		row.ProjectID = updated.ProjectID
		row.CWD = updated.CWD
	})
	if err := os.WriteFile(filepath.Join(wsRes.CWD, "tracked.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runSessionCtlGit(t, wsRes.CWD, "add", "tracked.txt")
	runSessionCtlGit(t, wsRes.CWD, "commit", "-m", "commit in worktree")

	// 先让删库事务回滚，确认这棵真实工作树、会话视图和未发送草稿均可继续使用。
	t.Run("delete_rollback", func(t *testing.T) {
		db, err := sqlitedb.Open(ctx, sqlitedb.Config{Path: store.Path()})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
			_, err := rw.Execute(ctx, "CREATE TRIGGER fail_delete BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT, 'expected failure'); END;")
			return err
		}); err != nil {
			t.Fatal(err)
		}

		ctrl.SidebarProj = &sidebarproj.Host{}
		ctrl.SidebarSess = &sidebarsess.Host{CleanupDeletedSessions: ctrl.CleanupDeletedSessions, OnSessionArchivedOrDeleted: ctrl.OnSessionArchivedOrDeleted, ReloadSessions: ctrl.ReloadSessions}
		notices := 0
		ctrl.OnSessionDeletedNotify = func(string) { notices++ }
		app.History = []string{""}
		view, _ := app.EnsureSessionView(sum.ID)
		app.SaveSessionDraft(sum.ID, state.SessionDraft{Text: "unsent"})
		sidebarsess.DeleteSession(app, ctrl.SidebarSess, sum.ID)
		ctrl.OpenSession(sum.ID)
		if app.CurrentID == sum.ID {
			t.Fatal("删除在途的会话不应再次打开")
		}
		rt.FlushDB()
		drainDispatchUntil(t, dispatchCh, func() bool { return app.ErrorText != "" && !app.SessionList.PendingDeletes[sum.ID] }, "等待删除失败回流")
		rt.FlushDB()
		drainPendingDispatches(dispatchCh)
		if _, err := store.Get(ctx, sum.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(wsRes.CWD); err != nil {
			t.Fatal(err)
		}
		if app.SavedSessionDraft(sum.ID).Text != "unsent" || view.Disposed || app.Views[sum.ID] != view || notices != 0 || len(ctrl.worktreeSessionTail) != 0 {
			t.Fatalf("删除失败仍触发清理：disposed=%v events=%d", view.Disposed, notices)
		}
	})

	// 归档收回目录，制造后续恢复检出。
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) { row.Archived = true })
	if _, err := store.SetArchived(ctx, sum.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a", updated.CWD, true)
	drainDispatchUntil(t, dispatchCh, func() bool {
		snap, ok := coord.SnapshotOf(sum.ID)
		return ok && snap.Detached
	}, "initial archive detach")

	// 1. 恢复期间同一项目下改名和置顶：恢复只合并 ProjectID/CWD，必须保留新标题和置顶。
	entered1 := make(chan struct{}, 1)
	release1 := make(chan struct{})
	ctrl.RunWorktreeInit = func(context.Context, corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
		select {
		case entered1 <- struct{}{}:
		default:
		}
		<-release1
		return corescripts.WorktreeInitOutcome{}, nil
	}
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) { row.Archived = false; row.CWD = repo })
	if _, err := store.SetCWD(ctx, sum.ID, repo); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetArchived(ctx, sum.ID, false); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a", repo, false)
	<-entered1
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) {
		row.Title = "恢复期间改名"
		row.TitleEdited = true
		row.Pinned = true
	})
	close(release1)
	drainDispatchUntil(t, dispatchCh, func() bool {
		return len(ctrl.worktreeArchiveCancel) == 0
	}, "restore same-project finish")
	drainPendingDispatches(dispatchCh)

	got1, ok := app.FindSession(sum.ID)
	if !ok || got1.Title != "恢复期间改名" || !got1.TitleEdited || !got1.Pinned || got1.CWD == repo {
		t.Fatalf("工作树恢复只应合并目录且保留新标题与置顶: ok=%v got=%+v", ok, got1)
	}

	// 2. 再次归档收回后发起恢复，但在恢复完成前把会话改迁到 proj-b：迟到恢复必须被拒绝，不得覆写新项目归属。
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) { row.Archived = true })
	if _, err := store.SetArchived(ctx, sum.ID, true); err != nil {
		t.Fatal(err)
	}
	ctrl.RunWorktreeInit = nil
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a", got1.CWD, true)
	drainDispatchUntil(t, dispatchCh, func() bool {
		snap, ok := coord.SnapshotOf(sum.ID)
		return ok && snap.Detached
	}, "second archive detach")

	entered2 := make(chan struct{}, 1)
	release2 := make(chan struct{})
	ctrl.RunWorktreeInit = func(context.Context, corescripts.WorktreeInitRequest) (corescripts.WorktreeInitOutcome, error) {
		select {
		case entered2 <- struct{}{}:
		default:
		}
		<-release2
		return corescripts.WorktreeInitOutcome{}, nil
	}
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) { row.Archived = false })
	if _, err := store.SetArchived(ctx, sum.ID, false); err != nil {
		t.Fatal(err)
	}
	ctrl.HandleWorktreeArchive(sum.ID, "proj-a", repo, false)
	<-entered2
	app.PatchSessionSummary(sum.ID, func(row *session.Summary) {
		row.ProjectID = "proj-b"
		row.CWD = otherDir
	})
	if _, err := store.MoveToProject(ctx, sum.ID, "proj-b", otherDir); err != nil {
		t.Fatal(err)
	}
	close(release2)
	drainDispatchUntil(t, dispatchCh, func() bool {
		return len(ctrl.worktreeArchiveCancel) == 0
	}, "restore switched-project finish")
	drainPendingDispatches(dispatchCh)

	row, err := store.Get(ctx, sum.ID)
	if err != nil || row.ProjectID != "proj-b" || row.CWD != otherDir {
		t.Fatalf("迟到工作树恢复覆盖了已落库的新归属：项目=%q 目录匹配=%v 错误=%v", row.ProjectID, row.CWD == otherDir, err)
	}
	got2, ok := app.FindSession(sum.ID)
	if !ok || got2.ProjectID != "proj-b" || got2.CWD != otherDir {
		t.Fatalf("项目已切换后的迟到工作树恢复不得覆盖新归属: ok=%v got=%+v", ok, got2)
	}
}
