// projects_u04_convergence_test.go 回归验证 U04：项目连续移动、并发字段保留、DBWriter 拒收/失败恢复、工作区复核与 ClearMutationGens。
package projects

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/storage/sqlitedb"
)

func drainProjectUntil(t *testing.T, ch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !done() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for project UI dispatch")
		}
	}
}

func flushProjectDispatch(t *testing.T, rt *state.Runtime, ch chan func()) {
	t.Helper()
	rt.FlushDB()
	done := false
	ch <- func() { done = true }
	drainProjectUntil(t, ch, func() bool { return done })
}

func openU04ProjectStore(t *testing.T) *session.Store {
	t.Helper()
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "u04-projects.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestU04ProjectMoveConsecutiveInterleavedRejectionAndFailure(t *testing.T) {
	t.Run("consecutive_moves_preserve_interleaved_fields_and_out_of_project_keeps_cwd", func(t *testing.T) {
		ctx := context.Background()
		store := openU04ProjectStore(t)
		dir1, dir2, dir3 := t.TempDir(), t.TempDir(), t.TempDir()
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{
			Title:     "初始会话",
			ProjectID: "p1",
			CWD:       dir1,
			Model:     "native/a",
		})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 64)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		workspaceSyncs := 0
		a := &state.App{
			RT:        rt,
			CurrentID: created.ID,
			Prefs:     state.DefaultPreferences(),
			Projects: []project.Project{
				{ID: "p1", Name: "P1", Path: dir1},
				{ID: "p2", Name: "P2", Path: dir2},
				{ID: "p3", Name: "P3", Path: dir3},
			},
			Sessions: []session.Summary{created},
		}
		host := &Host{
			SyncOpenPanelsWorkspace: func(bool) { workspaceSyncs++ },
		}

		// 卡住 DBWriter FIFO，在两次连续移动（p1 -> p2 -> p3）之间插入阶段屏障，
		// 精确验证过期移动回包（gen=1）零副作用且最终移动回包（gen=2）保留并发字段。
		barrier1 := make(chan struct{})
		barrier2 := make(chan struct{})
		move1Done := make(chan struct{})
		move2Done := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() { <-barrier1 }) {
			t.Fatal("barrier1 submit failed")
		}

		MoveSessionToProject(a, host, created.ID, "p2")
		if cur, _ := a.FindSession(created.ID); cur.ProjectID != "p2" || cur.CWD != dir2 {
			t.Fatalf("首次移动乐观状态异常：got=%+v", cur)
		}
		if !rt.Data.DBWriter.Submit(func() {
			close(move1Done)
			<-barrier2
		}) {
			t.Fatal("barrier2 submit failed")
		}

		a.PatchSessionSummary(created.ID, func(cur *session.Summary) {
			cur.Pinned = true
			cur.Title = "移动中并发改名"
			cur.TitleEdited = true
			cur.Model = "native/b"
		})
		MoveSessionToProject(a, host, created.ID, "p3")
		if cur, _ := a.FindSession(created.ID); cur.ProjectID != "p3" || cur.CWD != dir3 {
			t.Fatalf("第二次移动乐观状态异常：got=%+v", cur)
		}
		if !rt.Data.DBWriter.Submit(func() { close(move2Done) }) {
			t.Fatal("move2Done submit failed")
		}

		syncsBeforeCallbacks := workspaceSyncs
		sbBeforeFirst := a.Signals.Signal(kit.DomainSidebar).Peek()
		close(barrier1)
		<-move1Done
		// 投递栅栏哨兵确保 gen=1 回包已完成派发与消费（跳过 onWorkspaceChanged 附带的 Git/配置异步刷新）。
		marker1 := false
		dispatchCh <- func() { marker1 = true }
		drainProjectUntil(t, dispatchCh, func() bool { return marker1 })

		if cur, _ := a.FindSession(created.ID); cur.ProjectID != "p3" || cur.CWD != dir3 {
			t.Fatalf("过期移动回包覆写了最新目标：got=%+v", cur)
		}
		if workspaceSyncs != syncsBeforeCallbacks || a.Signals.Signal(kit.DomainSidebar).Peek() != sbBeforeFirst {
			t.Fatalf("过期移动回包不应触发工作区或侧栏刷新：syncs=%d/%d sb=%d/%d",
				workspaceSyncs, syncsBeforeCallbacks, a.Signals.Signal(kit.DomainSidebar).Peek(), sbBeforeFirst)
		}

		// 放行第二次移动（gen=2）：仅合入 ProjectID/CWD，完整保留并发修改的 Pinned/Title/Model。
		close(barrier2)
		<-move2Done
		marker2 := false
		dispatchCh <- func() { marker2 = true }
		drainProjectUntil(t, dispatchCh, func() bool { return marker2 })

		gotUI, ok := a.FindSession(created.ID)
		if !ok {
			t.Fatal("会话不应丢失")
		}
		if gotUI.ProjectID != "p3" || gotUI.CWD != dir3 {
			t.Fatalf("最终移动归属不符：got=%+v", gotUI)
		}
		if !gotUI.Pinned || gotUI.Title != "移动中并发改名" || !gotUI.TitleEdited || gotUI.Model != "native/b" {
			t.Fatalf("移动回包覆写了并发字段：got=%+v", gotUI)
		}
		gotDB, err := store.Get(ctx, created.ID)
		if err != nil || gotDB.ProjectID != "p3" || gotDB.CWD != dir3 {
			t.Fatalf("数据库未按 FIFO 落定最终项目 p3：err=%v db=%+v", err, gotDB)
		}

		// 移出项目（projectID=""）：清空 ProjectID 且保留原 CWD（dir3）。
		MoveSessionToProject(a, host, created.ID, "")
		flushProjectDispatch(t, rt, dispatchCh)
		gotUI, _ = a.FindSession(created.ID)
		gotDB, err = store.Get(ctx, created.ID)
		if err != nil || gotUI.ProjectID != "" || gotUI.CWD != dir3 || gotDB.ProjectID != "" || gotDB.CWD != dir3 {
			t.Fatalf("移出项目应保留原 CWD：ui=%+v db=%+v err=%v", gotUI, gotDB, err)
		}
	})

	t.Run("switched_away_skips_workspace_refresh_and_clear_mutation_gens_blocks_late_callback", func(t *testing.T) {
		ctx := context.Background()
		store := openU04ProjectStore(t)
		dir1, dir2 := t.TempDir(), t.TempDir()
		s1, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: dir1})
		if err != nil {
			t.Fatal(err)
		}
		s2, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: dir1})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 64)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		workspaceSyncs := 0
		a := &state.App{
			RT:        rt,
			CurrentID: s1.ID,
			Prefs:     state.DefaultPreferences(),
			Projects: []project.Project{
				{ID: "p1", Name: "P1", Path: dir1},
				{ID: "p2", Name: "P2", Path: dir2},
			},
			Sessions: []session.Summary{s1, s2},
		}
		host := &Host{
			SyncOpenPanelsWorkspace: func(bool) { workspaceSyncs++ },
		}

		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() { <-barrier }) {
			t.Fatal("barrier submit failed")
		}

		MoveSessionToProject(a, host, s1.ID, "p2")
		MoveSessionToProject(a, host, s2.ID, "p2")

		// 在回包到达前切走当前会话，并删除 s2 且清理其移动代际。
		a.CommitActiveSession("other-session")
		ClearMutationGens(host, []string{s2.ID})
		a.RemoveSessionSummaries(map[string]bool{s2.ID: true})
		syncsBefore := workspaceSyncs

		close(barrier)
		flushProjectDispatch(t, rt, dispatchCh)

		if workspaceSyncs != syncsBefore {
			t.Fatalf("切走会话后移动回包不得刷新当前工作区：before=%d after=%d", syncsBefore, workspaceSyncs)
		}
		if _, exists := a.FindSession(s2.ID); exists {
			t.Fatal("已删会话的迟到移动回包不得重建摘要")
		}
	})

	t.Run("dbwriter_rejection_and_db_failure_recovery", func(t *testing.T) {
		ctx := context.Background()
		store := openU04ProjectStore(t)
		dir1, dir2 := t.TempDir(), t.TempDir()
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: dir1})
		if err != nil {
			t.Fatal(err)
		}

		// 1. DBWriter 拒收：立即回滚 ProjectID/CWD，不刷新工作区，推送错误 Toast。
		dispatchCh := make(chan func(), 64)
		rtReject := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rtReject.Close(time.Second, nil, nil)
		rtReject.Data.DBWriter.Close()

		wsSyncs := 0
		a := &state.App{
			RT:        rtReject,
			CurrentID: created.ID,
			Prefs:     state.DefaultPreferences(),
			Projects: []project.Project{
				{ID: "p1", Name: "P1", Path: dir1},
				{ID: "p2", Name: "P2", Path: dir2},
			},
			Sessions: []session.Summary{created},
		}
		host := &Host{SyncOpenPanelsWorkspace: func(bool) { wsSyncs++ }}
		MoveSessionToProject(a, host, created.ID, "p2")
		if cur, _ := a.FindSession(created.ID); cur.ProjectID != "p1" || cur.CWD != dir1 {
			t.Fatalf("DBWriter 拒收时应回滚 ProjectID/CWD：got=%+v", cur)
		}
		if wsSyncs != 0 || len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" {
			t.Fatalf("DBWriter 拒收不应刷新工作区且应推送错误 Toast：wsSyncs=%d toasts=%+v", wsSyncs, a.PendingToasts)
		}

		// 2. 数据库写失败：回滚 ProjectID/CWD，推错误 Toast 并触发 ReloadSessions。
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		rtFail := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rtFail.Close(time.Second, nil, nil)

		reloads := 0
		a.RT = rtFail
		a.PendingToasts = nil
		host.ReloadSessions = func() { reloads++ }
		MoveSessionToProject(a, host, created.ID, "p2")
		flushProjectDispatch(t, rtFail, dispatchCh)
		if cur, _ := a.FindSession(created.ID); cur.ProjectID != "p1" || cur.CWD != dir1 {
			t.Fatalf("写库失败应回滚 ProjectID/CWD：got=%+v", cur)
		}
		if reloads != 1 || len(a.PendingToasts) != 1 || a.PendingToasts[0].Type != "error" {
			t.Fatalf("写库失败应触发 ReloadSessions 并推送错误 Toast：reloads=%d toasts=%+v", reloads, a.PendingToasts)
		}
	})

	t.Run("headless_move_serializes_through_dbwriter_fifo", func(t *testing.T) {
		ctx := context.Background()
		store := openU04ProjectStore(t)
		dir1, dir2 := t.TempDir(), t.TempDir()
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: dir1})
		if err != nil {
			t.Fatal(err)
		}
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir: t.TempDir(),
			Store:   store,
		})
		defer rt.Close(time.Second, nil, nil)

		a := &state.App{
			RT:    rt,
			Prefs: state.DefaultPreferences(),
			Projects: []project.Project{
				{ID: "p1", Name: "P1", Path: dir1},
				{ID: "p2", Name: "P2", Path: dir2},
			},
			Sessions: []session.Summary{created},
		}
		MoveSessionToProject(a, &Host{}, created.ID, "p2")
		gotUI, _ := a.FindSession(created.ID)
		gotDB, err := store.Get(ctx, created.ID)
		if err != nil || gotUI.ProjectID != "p2" || gotUI.CWD != dir2 || gotDB.ProjectID != "p2" || gotDB.CWD != dir2 {
			t.Fatalf("无头移动应经 DBWriter+FlushDB 同步落盘：ui=%+v db=%+v err=%v", gotUI, gotDB, err)
		}
	})
}

func TestMoveAfterFailedOptimisticMove(t *testing.T) {
	ctx := context.Background()
	store := openU04ProjectStore(t)
	initial, failed := t.TempDir(), t.TempDir()
	db, err := sqlitedb.Open(ctx, sqlitedb.Config{Path: store.Path()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		_, err := rw.Execute(ctx, "CREATE TRIGGER fail_target BEFORE UPDATE ON sessions WHEN instr(NEW.summary, 'reject_this_move')>0 BEGIN SELECT RAISE(ABORT, 'expected failure'); END;")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	for _, target := range []string{"", "reject_this_move"} {
		t.Run("next="+target, func(t *testing.T) {
			s, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: initial})
			if err != nil {
				t.Fatal(err)
			}
			ch := make(chan func(), 64)
			rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store, Dispatch: func(f func()) { ch <- f }})
			defer rt.Close(time.Second, nil, nil)
			a := &state.App{RT: rt, Prefs: state.DefaultPreferences(), Projects: []project.Project{{ID: "p1", Path: initial}, {ID: "reject_this_move", Path: failed}}, Sessions: []session.Summary{s}}
			host := &Host{}
			MoveSessionToProject(a, host, s.ID, "reject_this_move")
			rt.FlushDB()
			interim, err := store.Get(ctx, s.ID)
			if err != nil || interim.ProjectID != "p1" {
				t.Fatalf("首个移项应写入失败：%v", err)
			}
			MoveSessionToProject(a, host, s.ID, target)
			flushProjectDispatch(t, rt, ch)
			row, _ := a.FindSession(s.ID)
			dbRow, err := store.Get(ctx, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if row.CWD != initial || row.CWD != dbRow.CWD || row.ProjectID != dbRow.ProjectID {
				t.Fatalf("连续移项后保留了未提交的归属：ui=%q db=%q cwdMatch=%v", row.ProjectID, dbRow.ProjectID, row.CWD == dbRow.CWD)
			}
		})
	}
}
