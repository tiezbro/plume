// sidebar_u04_convergence_test.go 回归验证 U04：侧栏字段交错互不覆盖、刷新次数、DBWriter 拒收/失败恢复与删除树 FIFO 保序。
package sessions

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func drainSessionDispatch(t *testing.T, ch <-chan func(), count int) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for i := 0; i < count; i++ {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for UI dispatch %d/%d", i+1, count)
		}
	}
}

func openU04SessionStore(t *testing.T) *session.Store {
	t.Helper()
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "u04-sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts(t *testing.T) {
	ctx := context.Background()
	store := openU04SessionStore(t)
	created, err := store.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "初始标题",
		ProjectID: "proj-1",
		CWD:       "/tmp/proj-1",
		Model:     "native/alpha",
		Steward:   "com.example.steward",
	})
	if err != nil {
		t.Fatal(err)
	}

	dispatchCh := make(chan func(), 32)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { dispatchCh <- fn },
	})
	defer rt.Close(time.Second, nil, nil)

	a := &state.App{
		RT:          rt,
		Sessions:    []session.Summary{created},
		SessionList: NewSessionListState(),
		History:     []string{""},
	}
	host := &Host{
		OnSessionArchivedOrDeleted: func(string, bool, bool) {},
	}

	// 先卡住 DBWriter FIFO，让多项写库操作在主线程乐观提交后于写队列中串行排队交错。
	barrier := make(chan struct{})
	if !rt.Data.DBWriter.Submit(func() { <-barrier }) {
		t.Fatal("failed to submit DBWriter barrier")
	}

	v := newView(a, host)

	// 1. 置顶：乐观阶段只发 1 次 DomainSidebar。
	sbBefore := a.Signals.Signal(kit.DomainSidebar).Peek()
	v.setSessionPinned(created.ID, true)
	if got := a.Signals.Signal(kit.DomainSidebar).Peek() - sbBefore; got != 1 {
		t.Fatalf("置顶乐观阶段应通知 DomainSidebar 1 次，实际 %d", got)
	}

	// 2. 未读（带成功提示）：乐观阶段只发 1 次 DomainSidebar。
	sbBefore = a.Signals.Signal(kit.DomainSidebar).Peek()
	v.setSessionUnreadWithToast(created.ID, true, true)
	if got := a.Signals.Signal(kit.DomainSidebar).Peek() - sbBefore; got != 1 {
		t.Fatalf("未读乐观阶段应通知 DomainSidebar 1 次，实际 %d", got)
	}

	// 3. 重命名提交：等待落盘期间仅置 Saving=true 并通知 Overlays，不提前刷 Sidebar。
	renameSt := &state.SessionRenameState{SessionID: created.ID, WindowID: state.MainWindowID, Draft: "用户手改标题"}
	a.SessionList.Rename = renameSt
	sbBefore = a.Signals.Signal(kit.DomainSidebar).Peek()
	ovBefore := a.Signals.Signal(kit.DomainOverlays).Peek()
	v.submitSessionRenameFor(a.MainWindow())
	if !renameSt.Saving {
		t.Fatal("重命名受理后应置位 Saving")
	}
	if got := a.Signals.Signal(kit.DomainSidebar).Peek() - sbBefore; got != 0 {
		t.Fatalf("重命名落盘前不应通知 DomainSidebar，实际 %d", got)
	}
	if got := a.Signals.Signal(kit.DomainOverlays).Peek() - ovBefore; got != 1 {
		t.Fatalf("重命名落盘前应通知 DomainOverlays 1 次，实际 %d", got)
	}

	// 4. 停止代管与归档先后入队。
	v.stopSessionSteward(created.ID)
	v.setSessionArchived(created.ID, true)

	// 5. 模拟写库等待期间并发改模型与项目归属（例如来自 modelmenu/projects 局部补丁）。
	if !a.PatchSessionSummary(created.ID, func(cur *session.Summary) {
		cur.Model = "native/beta"
		cur.ThinkingEffort = "high"
	}) {
		t.Fatal("并发模型局部补丁失败")
	}

	// 放行 DBWriter，逐条回收 5 个回包并断言互不覆盖且每次确认阶段零重复 DomainSidebar 刷新。
	close(barrier)
	expectedSidebarDeltas := []uint64{1, 1, 1, 1, 1}
	for idx, wantDelta := range expectedSidebarDeltas {
		sbBefore = a.Signals.Signal(kit.DomainSidebar).Peek()
		drainSessionDispatch(t, dispatchCh, 1)
		if got := a.Signals.Signal(kit.DomainSidebar).Peek() - sbBefore; got != wantDelta {
			t.Fatalf("第 %d 条确认回包 DomainSidebar 刷新次数异常：got=%d want=%d", idx+1, got, wantDelta)
		}
	}

	gotUI, ok := a.FindSession(created.ID)
	if !ok {
		t.Fatal("目标会话不应丢失")
	}
	if !gotUI.Pinned || !gotUI.Unread || !gotUI.Archived || gotUI.Title != "用户手改标题" || !gotUI.TitleEdited || gotUI.Steward != "" {
		t.Fatalf("交错回包后侧栏字段被覆写：got=%+v", gotUI)
	}
	if gotUI.Model != "native/beta" || gotUI.ThinkingEffort != "high" {
		t.Fatalf("侧栏回包覆写了并发模型选择：got=%+v", gotUI)
	}
	if a.SessionList.Rename != nil || renameSt.Saving {
		t.Fatalf("重命名成功后应关闭弹窗并复位 Saving：rename=%v saving=%v", a.SessionList.Rename, renameSt.Saving)
	}
	if len(a.PendingToasts) != 2 || a.PendingToasts[0].Type != "success" || a.PendingToasts[1].Type != "success" {
		t.Fatalf("置顶与未读成功后应各自推送 1 条 success Toast：got=%+v", a.PendingToasts)
	}

	gotDB, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotDB.Pinned || !gotDB.Unread || !gotDB.Archived || gotDB.Title != "用户手改标题" || !gotDB.TitleEdited || gotDB.Steward != "" {
		t.Fatalf("数据库最终字段与预期不符：got=%+v", gotDB)
	}

	// 6. 晚到的自动标题回包必须尊重 TitleEdited=true，不覆写标题且不推进列表修订号或刷新侧栏。
	revBefore := a.SessionListRevision()
	sbBefore = a.Signals.Signal(kit.DomainSidebar).Peek()
	ApplyAutoTitle(a, session.Summary{ID: created.ID, Title: "迟到的自动标题"})
	if cur, _ := a.FindSession(created.ID); cur.Title != "用户手改标题" {
		t.Fatalf("晚到自动标题覆盖了手动标题：got=%q", cur.Title)
	}
	if a.SessionListRevision() != revBefore || a.Signals.Signal(kit.DomainSidebar).Peek() != sbBefore {
		t.Fatalf("被拦截的自动标题不应推进修订号或刷新侧栏：rev=%d/%d sb=%d/%d",
			a.SessionListRevision(), revBefore, a.Signals.Signal(kit.DomainSidebar).Peek(), sbBefore)
	}
}

func TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens(t *testing.T) {
	t.Run("dbwriter_rejection_reverts_optimistic_and_preserves_state", func(t *testing.T) {
		ctx := context.Background()
		store := openU04SessionStore(t)
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{
			Title:   "原标题",
			Steward: "com.example.steward",
		})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 16)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)
		// 显式关闭 DBWriter 模拟队列拒收。
		rt.Data.DBWriter.Close()

		cleanupCalls := 0
		archiveEvents := 0
		a := &state.App{
			RT:          rt,
			CurrentID:   created.ID,
			Sessions:    []session.Summary{created},
			SessionList: NewSessionListState(),
			History:     []string{created.ID},
			HistoryIdx:  0,
		}
		a.CommitActiveSession(created.ID)
		host := &Host{
			CleanupDeletedSessions:     func([]string, map[string]bool) { cleanupCalls++ },
			OnSessionArchivedOrDeleted: func(string, bool, bool) { archiveEvents++ },
		}
		v := newView(a, host)

		v.setSessionPinned(created.ID, true)
		if cur, _ := a.FindSession(created.ID); cur.Pinned {
			t.Fatal("DBWriter 拒收置顶时应回滚乐观 Pinned")
		}

		v.setSessionUnreadWithToast(created.ID, true, true)
		if cur, _ := a.FindSession(created.ID); cur.Unread {
			t.Fatal("DBWriter 拒收未读时应回滚乐观 Unread")
		}

		v.setSessionArchived(created.ID, true)
		if cur, _ := a.FindSession(created.ID); cur.Archived || a.CurrentID != created.ID || archiveEvents != 0 {
			t.Fatalf("DBWriter 拒收归档时应回滚且不切走活跃会话或广播归档：archived=%v cur=%q events=%d", cur.Archived, a.CurrentID, archiveEvents)
		}

		renameSt := &state.SessionRenameState{SessionID: created.ID, WindowID: state.MainWindowID, Draft: "拒收标题"}
		a.SessionList.Rename = renameSt
		v.submitSessionRenameFor(a.MainWindow())
		if renameSt.Saving || renameSt.ErrText == "" {
			t.Fatalf("DBWriter 拒收重命名时应释放 Saving 并写入错误：saving=%v err=%q", renameSt.Saving, renameSt.ErrText)
		}

		v.stopSessionSteward(created.ID)
		if cur, _ := a.FindSession(created.ID); cur.Steward != "com.example.steward" {
			t.Fatalf("DBWriter 拒收停止代管时应保持原 Steward：got=%q", cur.Steward)
		}

		v.deleteSession(created.ID, "")
		if _, ok := a.FindSession(created.ID); !ok || cleanupCalls != 0 {
			t.Fatalf("DBWriter 拒收删除时不得执行本地删除：exists=%v cleanupCalls=%d", ok, cleanupCalls)
		}
		if len(a.PendingToasts) != 6 {
			t.Fatalf("6 项拒收操作均应推送错误 Toast，实际 %d 条：%+v", len(a.PendingToasts), a.PendingToasts)
		}
		for i, toast := range a.PendingToasts {
			if toast.Type != "error" {
				t.Fatalf("第 %d 条拒收 Toast 类型应为 error，实际 %+v", i+1, toast)
			}
		}
	})

	t.Run("db_error_reverts_and_reloads_without_cleanup", func(t *testing.T) {
		ctx := context.Background()
		store := openU04SessionStore(t)
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{
			Title:   "错误恢复会话",
			Steward: "com.example.steward",
		})
		if err != nil {
			t.Fatal(err)
		}
		// 关闭底层 SQLite 使全部写库操作返回真实错误，同时保留 DBWriter 正常派发。
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 16)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		reloads := 0
		scratchCalls := 0
		archiveEvents := 0
		gcCalls := 0
		a := &state.App{
			RT:          rt,
			Sessions:    []session.Summary{created},
			SessionList: NewSessionListState(),
			History:     []string{""},
		}
		host := &Host{
			ReloadSessions:             func() { reloads++ },
			OnSessionArchivedOrDeleted: func(string, bool, bool) { archiveEvents++ },
			ForgetSessionScratchAsync:  func(...string) { scratchCalls++ },
			GarbageCollectMediaAsync:   func() { gcCalls++ },
		}
		v := newView(a, host)

		v.setSessionPinned(created.ID, true)
		drainSessionDispatch(t, dispatchCh, 1)
		if cur, _ := a.FindSession(created.ID); cur.Pinned {
			t.Fatal("置顶写库失败应回滚 Pinned")
		}

		v.setSessionUnreadWithToast(created.ID, true, true)
		drainSessionDispatch(t, dispatchCh, 1)
		if cur, _ := a.FindSession(created.ID); cur.Unread {
			t.Fatal("未读写库失败应回滚 Unread")
		}

		v.setSessionArchived(created.ID, true)
		drainSessionDispatch(t, dispatchCh, 1)
		if cur, _ := a.FindSession(created.ID); cur.Archived || archiveEvents != 0 {
			t.Fatal("归档写库失败必须回滚标记并保留会话运行态")
		}

		renameSt := &state.SessionRenameState{SessionID: created.ID, WindowID: state.MainWindowID, Draft: "失败标题"}
		a.SessionList.Rename = renameSt
		v.submitSessionRenameFor(a.MainWindow())
		drainSessionDispatch(t, dispatchCh, 1)
		if renameSt.Saving || renameSt.ErrText == "" {
			t.Fatalf("重命名写库失败应释放 Saving 并写入错误：saving=%v err=%q", renameSt.Saving, renameSt.ErrText)
		}

		v.stopSessionSteward(created.ID)
		drainSessionDispatch(t, dispatchCh, 1)
		if cur, _ := a.FindSession(created.ID); cur.Steward != "com.example.steward" {
			t.Fatalf("停止代管写库失败应保留原 Steward：got=%q", cur.Steward)
		}

		v.deleteSession(created.ID, "")
		drainSessionDispatch(t, dispatchCh, 1)
		if scratchCalls != 0 || gcCalls != 0 {
			t.Fatalf("删库失败不得执行 scratch/media 清理：scratch=%d gc=%d", scratchCalls, gcCalls)
		}
		if reloads < 5 {
			t.Fatalf("写库与删库失败均应触发 ReloadSessions 对账，实际 reloads=%d", reloads)
		}
	})

	t.Run("stale_gens_deleted_targets_and_reclaimed_steward_ignored", func(t *testing.T) {
		ctx := context.Background()
		store := openU04SessionStore(t)
		sToggle, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "连点置顶"})
		if err != nil {
			t.Fatal(err)
		}
		sSteward, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "重认领", Steward: "com.example.old"})
		if err != nil {
			t.Fatal(err)
		}
		sDel, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "删中改名"})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 16)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		a := &state.App{
			RT:          rt,
			Sessions:    []session.Summary{sToggle, sSteward, sDel},
			SessionList: NewSessionListState(),
			History:     []string{""},
		}
		host := &Host{}
		v := newView(a, host)

		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() { <-barrier }) {
			t.Fatal("barrier submit failed")
		}

		// 1. 连续置顶 true -> false：旧 gen=1 回包必须被忽略，最终 UI 与 DB 均为 false。
		v.setSessionPinned(sToggle.ID, true)
		v.setSessionPinned(sToggle.ID, false)

		// 2. 发起停止旧 Steward 后，会话被新插件重新认领：旧停止回包不得清除新 Steward。
		v.stopSessionSteward(sSteward.ID)
		a.PatchSessionSummary(sSteward.ID, func(cur *session.Summary) { cur.Steward = "com.example.new" })

		// 3. 发起重命名后删除该会话（clearMutationGens 清空 renameGen）：迟到回包不得重建摘要或卡住弹窗。
		renameSt := &state.SessionRenameState{SessionID: sDel.ID, WindowID: state.MainWindowID, Draft: "已删会话新名"}
		a.SessionList.Rename = renameSt
		v.submitSessionRenameFor(a.MainWindow())
		v.removeDeletedSessions([]string{sDel.ID}, map[string]bool{sDel.ID: true})

		close(barrier)
		drainSessionDispatch(t, dispatchCh, 4)

		if cur, ok := a.FindSession(sToggle.ID); !ok || cur.Pinned {
			t.Fatalf("连续置顶 true->false 最终 UI 应为 false：ok=%v cur=%+v", ok, cur)
		}
		if dbToggle, err := store.Get(ctx, sToggle.ID); err != nil || dbToggle.Pinned {
			t.Fatalf("连续置顶 true->false 最终 DB 应为 false：err=%v db=%+v", err, dbToggle)
		}
		if cur, ok := a.FindSession(sSteward.ID); !ok || cur.Steward != "com.example.new" {
			t.Fatalf("重新认领后迟到 StopSteward 不得覆盖新 Steward：ok=%v cur=%+v", ok, cur)
		}
		if _, exists := a.FindSession(sDel.ID); exists {
			t.Fatal("已删会话的迟到重命名回包不得重建摘要")
		}
		if a.SessionList.Rename != nil || renameSt.Saving {
			t.Fatalf("已删会话的迟到重命名回包应关闭弹窗并释放 Saving：rename=%v saving=%v", a.SessionList.Rename, renameSt.Saving)
		}
	})
}

func TestU04SidebarDeleteTreeFIFODiskChildrenAndHeadlessSerialization(t *testing.T) {
	t.Run("async_delete_settles_disk_child_and_invalidates_reload_after_commit", func(t *testing.T) {
		ctx := context.Background()
		store := openU04SessionStore(t)
		root, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "根会话"})
		if err != nil {
			t.Fatal(err)
		}
		diskChild, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ParentID: root.ID,
			Owner:    "plume.subagents",
			Title:    "仅磁盘子会话",
		})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 16)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		var order []string
		var cleanedBatches [][]string
		var settledChildren []string
		var scratched []string
		gcCount := 0
		reloadCount := 0

		a := &state.App{
			RT:          rt,
			Sessions:    []session.Summary{root}, // 故意不包含 diskChild，验证删库后结清磁盘子会话。
			SessionList: NewSessionListState(),
			History:     []string{""},
		}
		host := &Host{
			CleanupDeletedSessions: func(ids []string, settled map[string]bool) {
				cleanedBatches = append(cleanedBatches, append([]string(nil), ids...))
				for id, ok := range settled {
					if ok {
						settledChildren = append(settledChildren, id)
					}
				}
				removed := make(map[string]bool, len(ids))
				for _, id := range ids {
					removed[id] = true
				}
				RemoveDeletedSessions(a, nil, ids, removed)
			},
			ForgetSessionScratchAsync: func(ids ...string) {
				order = append(order, "scratch")
				scratched = append(scratched, ids...)
			},
			GarbageCollectMediaAsync: func() {
				order = append(order, "media-gc")
				gcCount++
			},
			ReloadSessions: func() {
				order = append(order, "reload")
				reloadCount++
			},
		}

		// 卡住写队列，分别核对等待提交期间的可见性和提交后的资源释放。
		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() {
			<-barrier
			order = append(order, "before-delete")
		}) {
			t.Fatal("barrier submit failed")
		}
		store.OnDeleted(func(id string) {
			order = append(order, "db-delete:"+id)
		})

		DeleteSession(a, host, root.ID)
		if !a.SessionList.PendingDeletes[root.ID] || newView(a, host).shouldShowSessionInSidebar(root) || len(cleanedBatches) != 0 {
			t.Fatal("受理后立即隐藏，提交前保留原摘要和资源")
		}
		if len(scratched) != 0 || gcCount != 0 || reloadCount != 0 {
			t.Fatalf("删库完成前不得提前执行 scratch/gc/reload：scratch=%v gc=%d reload=%d", scratched, gcCount, reloadCount)
		}

		close(barrier)
		drainSessionDispatch(t, dispatchCh, 1)

		if !slices.Contains(settledChildren, diskChild.ID) {
			t.Fatalf("应结清仅存在于磁盘的子会话 %s：settled=%v", diskChild.ID, settledChildren)
		}
		if !slices.Contains(scratched, root.ID) || !slices.Contains(scratched, diskChild.ID) {
			t.Fatalf("scratch 清理应包含根会话与磁盘子会话：got=%v", scratched)
		}
		if gcCount != 1 || reloadCount != 1 {
			t.Fatalf("删库成功后应各触发 1 次 media GC 与 ReloadSessions：gc=%d reload=%d", gcCount, reloadCount)
		}
		if list, lErr := store.List(ctx); lErr != nil || len(list) != 0 {
			t.Fatalf("数据库应已级联清空：err=%v list=%+v", lErr, list)
		}
		if len(cleanedBatches) != 2 || !slices.Contains(cleanedBatches[1], diskChild.ID) {
			t.Fatalf("本地应先清主树再补清磁盘新增子会话：batches=%v", cleanedBatches)
		}
	})

	t.Run("headless_delete_serializes_through_dbwriter_fifo", func(t *testing.T) {
		ctx := context.Background()
		store := openU04SessionStore(t)
		created, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "无头删除"})
		if err != nil {
			t.Fatal(err)
		}

		// 无 Dispatch（!rt.HasDispatch()），但存在 DBWriter：必须走 DBWriter + FlushDB 保序。
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir: t.TempDir(),
			Store:   store,
		})
		defer rt.Close(time.Second, nil, nil)

		var seq []string
		if !rt.Data.DBWriter.Submit(func() {
			seq = append(seq, "prior-db-write")
		}) {
			t.Fatal("prior write submit failed")
		}
		store.OnDeleted(func(id string) {
			seq = append(seq, "delete:"+id)
		})

		reloads := 0
		a := &state.App{
			RT:          rt,
			Sessions:    []session.Summary{created},
			SessionList: NewSessionListState(),
			History:     []string{""},
		}
		host := &Host{ReloadSessions: func() { reloads++ }}

		DeleteSession(a, host, created.ID)
		if _, exists := a.FindSession(created.ID); exists {
			t.Fatal("无头删除完成后本地摘要应已移除")
		}
		if reloads != 1 {
			t.Fatalf("无头删库成功后应触发 ReloadSessions 1 次，实际 %d", reloads)
		}
		if !slices.Equal(seq, []string{"prior-db-write", "delete:" + created.ID}) {
			t.Fatalf("无头删除未按 DBWriter FIFO 排在既有写库之后：seq=%v", seq)
		}
	})
}
