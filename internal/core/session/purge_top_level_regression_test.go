// purge_top_level_regression_test.go 回归验证按时间范围清理与预览严格限定顶层会话口径，并测量大库只读预览耗时基线。
package session

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"plume/internal/infra/storage/sqlitedb"
)

func setSessionUpdatedAtForTest(t *testing.T, st *Store, id string, updatedAtMs int64) {
	t.Helper()
	err := st.eng.ExecWrite(context.Background(), func(rw *sqlitedb.DB) error {
		_, qerr := rw.Query(context.Background(), "UPDATE sessions SET updated_at = ? WHERE id = ?", updatedAtMs, id)
		return qerr
	})
	if err != nil {
		t.Fatalf("update updated_at for %s failed: %v", id, err)
	}
}

func TestPurgeBeforeAndBetweenRestrictTopLevelSessions(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "purge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now()
	oldMS := now.AddDate(0, 0, -40).UnixMilli()
	cutoffMS := now.AddDate(0, 0, -30).UnixMilli()
	rangeStartMS := now.AddDate(0, 0, -50).UnixMilli()
	rangeEndMS := now.AddDate(0, 0, -30).UnixMilli()

	// 活跃父会话下挂一个 40 天前结束的子会话：预览与清理均不得命中或误删该子会话。
	activeParent, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldChildOfActive, err := st.CreateWithOptions(ctx, CreateOptions{ParentID: activeParent.ID, Owner: "plume.subagents"})
	if err != nil {
		t.Fatal(err)
	}
	setSessionUpdatedAtForTest(t, st, oldChildOfActive.ID, oldMS)

	// 过期顶层会话下挂一个最近才更新的子会话：预览与清理必须命中该顶层会话并级联其子会话。
	expiredParent, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	freshChildOfExpired, err := st.CreateWithOptions(ctx, CreateOptions{ParentID: expiredParent.ID, Owner: "plume.side-chat"})
	if err != nil {
		t.Fatal(err)
	}
	setSessionUpdatedAtForTest(t, st, expiredParent.ID, oldMS)

	// 1. 预览区间与预览按天均严格返回 1 顶层 + 1 级联子会话，不含活跃父会话的旧子会话。
	prevBefore, err := st.PreviewPurgeBefore(ctx, cutoffMS)
	if err != nil {
		t.Fatalf("PreviewPurgeBefore failed: %v", err)
	}
	if !slices.Equal(prevBefore.RootIDs, []string{expiredParent.ID}) || !slices.Equal(prevBefore.ChildIDs, []string{freshChildOfExpired.ID}) {
		t.Fatalf("PreviewPurgeBefore 口径错误: %+v", prevBefore)
	}
	prevBetween, err := st.PreviewPurgeBetween(ctx, rangeStartMS, rangeEndMS)
	if err != nil {
		t.Fatalf("PreviewPurgeBetween failed: %v", err)
	}
	if !slices.Equal(prevBetween.RootIDs, []string{expiredParent.ID}) || !slices.Equal(prevBetween.ChildIDs, []string{freshChildOfExpired.ID}) {
		t.Fatalf("PreviewPurgeBetween 口径错误: %+v", prevBetween)
	}

	// 2. 验证 DeleteSessionsByIDs 只接受顶层会话并级联删除其子会话，忽略孤立传入的子会话 ID。
	deletedByID, err := st.DeleteSessionsByIDs(ctx, []string{oldChildOfActive.ID, expiredParent.ID})
	if err != nil {
		t.Fatalf("DeleteSessionsByIDs failed: %v", err)
	}
	if slices.Contains(deletedByID, oldChildOfActive.ID) {
		t.Fatalf("DeleteSessionsByIDs 不应孤立删除子会话: %v", deletedByID)
	}
	if !slices.Contains(deletedByID, expiredParent.ID) || !slices.Contains(deletedByID, freshChildOfExpired.ID) {
		t.Fatalf("DeleteSessionsByIDs 应级联删除过期顶层会话及子会话: %v", deletedByID)
	}

	// 3. 验证 PurgeBetweenIDs 与 PurgeBeforeIDs 同样遵守顶层口径。
	expiredParent2, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setSessionUpdatedAtForTest(t, st, expiredParent2.ID, oldMS)

	purgedRange, err := st.PurgeBetweenIDs(ctx, rangeStartMS, rangeEndMS)
	if err != nil {
		t.Fatalf("PurgeBetweenIDs failed: %v", err)
	}
	if slices.Contains(purgedRange, oldChildOfActive.ID) || !slices.Equal(purgedRange, []string{expiredParent2.ID}) {
		t.Fatalf("PurgeBetweenIDs 结果异常: %v", purgedRange)
	}

	expiredParent3, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	setSessionUpdatedAtForTest(t, st, expiredParent3.ID, oldMS)

	purgedBefore, err := st.PurgeBeforeIDs(ctx, cutoffMS)
	if err != nil {
		t.Fatalf("PurgeBeforeIDs failed: %v", err)
	}
	if slices.Contains(purgedBefore, oldChildOfActive.ID) || !slices.Equal(purgedBefore, []string{expiredParent3.ID}) {
		t.Fatalf("PurgeBeforeIDs 结果异常: %v", purgedBefore)
	}
	if _, err := st.Get(ctx, oldChildOfActive.ID); err != nil {
		t.Fatalf("活跃父会话下的旧子会话应保留: %v", err)
	}
}

func TestPreviewPurgeBeforePerformance1000Sessions(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "perf1000.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now()
	oldMS := now.AddDate(0, 0, -40).UnixMilli()
	newMS := now.UnixMilli()
	cutoffMS := now.AddDate(0, 0, -30).UnixMilli()

	// 批量写入 1000 条顶层会话（半数过期）测量纯投影列只读预览耗时。
	err = st.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		stmts := make([]sqlitedb.Statement, 1000)
		for i := range stmts {
			ts := newMS
			if i%2 == 0 {
				ts = oldMS
			}
			id := fmt.Sprintf("sess-%04d", i)
			stmts[i] = sqlitedb.Statement{
				SQL:  "INSERT INTO sessions (id, updated_at, summary, parent_id) VALUES (?, ?, ?, '')",
				Args: []any{id, ts, fmt.Sprintf(`{"id":%q,"title":"t","createdAt":%d,"updatedAt":%d}`, id, ts, ts)},
			}
		}
		_, terr := rw.Transaction(ctx, stmts)
		return terr
	})
	if err != nil {
		t.Fatalf("seed 1000 sessions failed: %v", err)
	}

	start := time.Now()
	prev, err := st.PreviewPurgeBefore(ctx, cutoffMS)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("PreviewPurgeBefore failed: %v", err)
	}
	if len(prev.RootIDs) != 500 || len(prev.ChildIDs) != 0 {
		t.Fatalf("expected 500 roots / 0 children, got %d / %d", len(prev.RootIDs), len(prev.ChildIDs))
	}
	t.Logf("PreviewPurgeBefore(1000 sessions, 500 matched) elapsed=%s", elapsed)
	if elapsed > 20*time.Millisecond {
		t.Fatalf("PreviewPurgeBefore exceeded 20ms threshold: %s", elapsed)
	}
}
