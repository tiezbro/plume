// worktree_collab_subsessions_rollback_test.go 覆盖 M041：Launch 失败时 LIFO 回滚区分删库成败、保留主错误码与补偿错误、触发对账及独立超时上下文。
package capext

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/infra/storage/sqlitedb"
)

func TestCollabSubsessionLaunchDeleteRollbackFailurePreservesErrorAndReconciles(t *testing.T) {
	ctx := context.Background()

	t.Run("delete_rollback_failure_preserves_code_skips_on_deleted_and_reconciles", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "rollback-fail.db")
		store, err := session.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("session.Open: %v", err)
		}
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID: "p1", CWD: "/repo/main", Title: "Parent", TitleEdited: true,
		})
		if err != nil {
			_ = store.Close()
			t.Fatalf("create parent: %v", err)
		}

		ledger := delivery.NewTaskLedger()
		reports := delivery.NewSpawnedReportTracker()
		var (
			mu              sync.Mutex
			rollbackLog     []string
			deletedIDs      []string
			reconcileID     string
			reconcileErr    error
			reconcileCtxOK  bool
			reconcileHasDDL bool
		)
		record := func(step string) {
			mu.Lock()
			rollbackLog = append(rollbackLog, step)
			mu.Unlock()
		}
		taskAdded := false
		unsub := ledger.Subscribe(func(_ string) {
			if len(ledger.ListAll()) > 0 {
				taskAdded = true
			} else if taskAdded {
				record("delete_task")
			}
		})
		defer unsub()

		cause := pluginapi.NewError(pluginapi.CodePermissionDenied, "policy blocked turn")
		coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
			Store:          store,
			TaskLedger:     ledger,
			SpawnedReports: reports,
			CreateWorktree: func(_ context.Context, req WorktreeCreateRequest) (WorktreeCreateResult, error) {
				return WorktreeCreateResult{CWD: "/wt/" + req.SessionID, Root: "/wt/" + req.SessionID}, nil
			},
			RemoveWorktree: func(_ context.Context, _ string) error {
				record("remove_worktree")
				return nil
			},
			ApplyRolePolicy: func(_ context.Context, _ RoleToolPolicy) error { return nil },
			ClearRolePolicy: func(_ context.Context, _ string) error {
				record("clear_role_policy")
				return nil
			},
			StartTurn: func(_ context.Context, _ SubsessionTurnRequest) (string, error) {
				// 主动关闭会话库，使随后的 Store.Delete 补偿确定性失败。
				_ = store.Close()
				return "", cause
			},
			OnSessionDeleted: func(_ context.Context, sid string) {
				mu.Lock()
				deletedIDs = append(deletedIDs, sid)
				mu.Unlock()
				record("delete_session")
			},
			OnSessionReconcile: func(rCtx context.Context, sid string, delErr error) {
				_, hasDDL := rCtx.Deadline()
				mu.Lock()
				reconcileID = sid
				reconcileErr = delErr
				reconcileCtxOK = rCtx.Err() == nil
				reconcileHasDDL = hasDDL
				mu.Unlock()
				record("reconcile_session")
			},
		})

		_, launchErr := coord.Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: parent.ID,
			Owner:           "plume.subagents",
			Kind:            "subagent",
			Title:           "Fail Delete Rollback",
			Prompt:          "run audit",
			StartTurn:       true,
			UseWorktree:     true,
			ReportBack:      true,
			Role:            "review",
			ReadOnly:        true,
			TaskID:          "task-rb-del-fail",
		})
		if launchErr == nil {
			t.Fatal("期望 Launch 返回错误")
		}

		// 1. 保留原始错误码且同时暴露删库补偿错误，经 MapErr 二次映射也不丢失补偿信息。
		var pe *pluginapi.Error
		if !errors.As(launchErr, &pe) || pe.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("必须保留原主错误码 CodePermissionDenied，got=%v", launchErr)
		}
		if !strings.Contains(pe.Message, "policy blocked turn") || !strings.Contains(pe.Message, "rollback failed:") {
			t.Fatalf("pluginapi.Error.Message 必须同时包含主错误与补偿失败详情，got=%q", pe.Message)
		}
		if !errors.Is(launchErr, sqlitedb.ErrClosed) {
			t.Fatalf("返回错误必须支持 errors.Is 解包删库补偿错误 sqlitedb.ErrClosed，got=%v", launchErr)
		}
		var mappedPE *pluginapi.Error
		if !errors.As(MapErr(ctx, launchErr), &mappedPE) ||
			mappedPE.Code != pluginapi.CodePermissionDenied ||
			!strings.Contains(mappedPE.Message, "rollback failed:") {
			t.Fatalf("经 MapErr 传输后仍须保留主错误码与补偿错误，got=%v", mappedPE)
		}

		// 2. 前置 LIFO 补偿按逆序执行，删库失败不得误调 OnSessionDeleted，必须触发对账回调。
		wantOrder := []string{"delete_task", "clear_role_policy", "remove_worktree", "reconcile_session"}
		if !slices.Equal(rollbackLog, wantOrder) {
			t.Fatalf("LIFO 回滚顺序不符：got=%v want=%v", rollbackLog, wantOrder)
		}
		if len(deletedIDs) != 0 {
			t.Fatalf("删库失败时不得触发 OnSessionDeleted，got=%v", deletedIDs)
		}
		if reconcileID == "" || !errors.Is(reconcileErr, sqlitedb.ErrClosed) || !reconcileCtxOK || !reconcileHasDDL {
			t.Fatalf("OnSessionReconcile 参数异常：id=%q err=%v ctxOK=%v hasDDL=%v", reconcileID, reconcileErr, reconcileCtxOK, reconcileHasDDL)
		}
		if len(ledger.ListAll()) != 0 || len(reports.SiblingWaitState(parent.ID).Active) != 0 {
			t.Fatalf("内存账本与 ReportBack 仍应按 LIFO 清理完毕")
		}

		// 3. 重开数据库确认孤儿会话仍在库中，对账后可补删收敛。
		reopened, err := session.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		defer func() { _ = reopened.Close() }()
		if _, gErr := reopened.Get(ctx, reconcileID); gErr != nil {
			t.Fatalf("删库失败后新建会话应仍在库中待对账，got err=%v", gErr)
		}
		if err := reopened.Delete(ctx, reconcileID); err != nil {
			t.Fatalf("对账补删失败：%v", err)
		}
		remaining, err := reopened.List(ctx)
		if err != nil || len(remaining) != 1 || remaining[0].ID != parent.ID {
			t.Fatalf("补删后仅应保留父会话，got=%+v err=%v", remaining, err)
		}
	})

	t.Run("cancelled_outer_ctx_uses_detached_timeout_for_delete_and_preserves_cancelled_code", func(t *testing.T) {
		store := openTestSessionStore(t)
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent"})
		if err != nil {
			t.Fatal(err)
		}
		reqCtx, cancelReq := context.WithCancel(ctx)
		var (
			deletedID    string
			delCtxOK     bool
			delHasDDL    bool
			reconcileHit bool
		)
		coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
			Store: store,
			StartTurn: func(_ context.Context, _ SubsessionTurnRequest) (string, error) {
				cancelReq()
				return "", reqCtx.Err()
			},
			OnSessionDeleted: func(cleanCtx context.Context, sid string) {
				_, hasDDL := cleanCtx.Deadline()
				deletedID = sid
				delCtxOK = cleanCtx.Err() == nil
				delHasDDL = hasDDL
			},
			OnSessionReconcile: func(_ context.Context, _ string, _ error) {
				reconcileHit = true
			},
		})
		_, launchErr := coord.Launch(reqCtx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: parent.ID,
			Owner:           "plume.subagents",
			Kind:            "subagent",
			Prompt:          "cancel me",
			StartTurn:       true,
		})
		var pe *pluginapi.Error
		if !errors.As(launchErr, &pe) || pe.Code != pluginapi.CodeCancelled {
			t.Fatalf("外层取消必须保留 CodeCancelled，got=%v", launchErr)
		}
		if deletedID == "" || !delCtxOK || !delHasDDL || reconcileHit {
			t.Fatalf("独立超时删库补偿异常：deletedID=%q ctxOK=%v hasDDL=%v reconcileHit=%v", deletedID, delCtxOK, delHasDDL, reconcileHit)
		}
		list, err := store.List(ctx)
		if err != nil || len(list) != 1 || list[0].ID != parent.ID {
			t.Fatalf("取消回滚后不应残留孤儿会话，got=%+v err=%v", list, err)
		}
	})

	t.Run("worktree_rollback_error_still_deletes_session_and_joins_error", func(t *testing.T) {
		store := openTestSessionStore(t)
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", CWD: "/repo/main", Title: "Parent"})
		if err != nil {
			t.Fatal(err)
		}
		wtRmErr := errors.New("worktree busy on disk")
		deletedCalled := false
		reconcileCalled := false
		coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
			Store: store,
			CreateWorktree: func(_ context.Context, req WorktreeCreateRequest) (WorktreeCreateResult, error) {
				return WorktreeCreateResult{CWD: "/wt/" + req.SessionID, Root: "/wt/" + req.SessionID}, nil
			},
			RemoveWorktree: func(_ context.Context, _ string) error {
				return wtRmErr
			},
			StartTurn: func(_ context.Context, _ SubsessionTurnRequest) (string, error) {
				return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid model")
			},
			OnSessionDeleted: func(_ context.Context, _ string) {
				deletedCalled = true
			},
			OnSessionReconcile: func(_ context.Context, _ string, _ error) {
				reconcileCalled = true
			},
		})
		_, launchErr := coord.Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID: parent.ID,
			Owner:           "plume.subagents",
			Kind:            "subagent",
			Prompt:          "work",
			StartTurn:       true,
			UseWorktree:     true,
		})
		var pe *pluginapi.Error
		if !errors.As(launchErr, &pe) || pe.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("应保留主错误码 CodeInvalidArgument，got=%v", launchErr)
		}
		if !errors.Is(launchErr, wtRmErr) || !strings.Contains(pe.Message, "worktree busy on disk") {
			t.Fatalf("应附带工作树回滚错误，got=%v", launchErr)
		}
		if !deletedCalled || reconcileCalled {
			t.Fatalf("删库成功时应触发 OnSessionDeleted 且不触发对账：deleted=%v reconcile=%v", deletedCalled, reconcileCalled)
		}
		list, err := store.List(ctx)
		if err != nil || len(list) != 1 || list[0].ID != parent.ID {
			t.Fatalf("工作树移除失败不应阻断后续 LIFO 删库，got=%+v err=%v", list, err)
		}
	})
}
