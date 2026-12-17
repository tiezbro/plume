// chat_workspace_integrity_test.go 覆盖 M029（SetChatWorkspaceIfEmpty 条件更新与并发移项目竞态）及
// U12（单临时库父子/独立会话、共享媒体、草稿块、账本、外键检查、归档/删树与删除失败对账重试）。
package session

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/sqlitedb"
)

func TestSetChatWorkspaceIfEmptyAndConcurrentMoveRace(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "chat-ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	// 1. 空白散聊会话：条件成立时原子写入并修剪空白，且不改动 updatedAt。
	loose, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, changed, err := store.SetChatWorkspaceIfEmpty(ctx, loose.ID, "  /tmp/chat-ws/s1  ")
	if err != nil || !changed || got.CWD != "/tmp/chat-ws/s1" || got.UpdatedAt != loose.UpdatedAt {
		t.Fatalf("首次补写聊天工作区应成功：got=%+v changed=%v err=%v", got, changed, err)
	}
	persisted, err := store.Get(ctx, loose.ID)
	if err != nil || persisted.CWD != "/tmp/chat-ws/s1" || persisted.ProjectID != "" {
		t.Fatalf("库内持久化摘要不符：got=%+v err=%v", persisted, err)
	}

	// 安装触发器统计 UPDATE 次数，验证前置条件不成立时严格跳过 UPDATE。
	if err := store.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		if _, err := rw.Execute(ctx, `CREATE TABLE IF NOT EXISTS _test_update_log (sid TEXT)`); err != nil {
			return err
		}
		_, err := rw.Execute(ctx, `
			CREATE TRIGGER _trg_log_session_update AFTER UPDATE ON sessions
			BEGIN
				INSERT INTO _test_update_log(sid) VALUES (NEW.id);
			END
		`)
		return err
	}); err != nil {
		t.Fatalf("安装更新计数触发器失败：%v", err)
	}
	updateCount := func(sid string) int {
		t.Helper()
		rows, qErr := store.eng.QueryRowsRO(ctx, "SELECT COUNT(*) FROM _test_update_log WHERE sid = ?", sid)
		if qErr != nil {
			t.Fatalf("查询触发器计数失败：%v", qErr)
		}
		return sqlitedb.RowOf(rows.Values[0]).Int(0)
	}

	// 2. 已有 CWD：返回原摘要、false、nil，且零 UPDATE。
	got2, changed2, err2 := store.SetChatWorkspaceIfEmpty(ctx, loose.ID, "/tmp/chat-ws/override")
	if err2 != nil || changed2 || got2.CWD != "/tmp/chat-ws/s1" || updateCount(loose.ID) != 0 {
		t.Fatalf("已有 CWD 不得执行 UPDATE：got=%+v changed=%v err=%v updates=%d", got2, changed2, err2, updateCount(loose.ID))
	}

	// 3. 已有 ProjectID（即使 CWD 为空）：返回原摘要、false、nil，且零 UPDATE。
	projSess, err := store.CreateInProject(ctx, "proj-1", "")
	if err != nil {
		t.Fatal(err)
	}
	got3, changed3, err3 := store.SetChatWorkspaceIfEmpty(ctx, projSess.ID, "/tmp/chat-ws/should-skip")
	if err3 != nil || changed3 || got3.ProjectID != "proj-1" || got3.CWD != "" || updateCount(projSess.ID) != 0 {
		t.Fatalf("已有 ProjectID 不得执行 UPDATE：got=%+v changed=%v err=%v updates=%d", got3, changed3, err3, updateCount(projSess.ID))
	}

	// 4. 空白目标目录：零 UPDATE，返回当前摘要、false、nil。
	emptyTarget, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got4, changed4, err4 := store.SetChatWorkspaceIfEmpty(ctx, emptyTarget.ID, "   \t ")
	if err4 != nil || changed4 || got4.CWD != "" || updateCount(emptyTarget.ID) != 0 {
		t.Fatalf("空白目标目录不得执行 UPDATE：got=%+v changed=%v err=%v updates=%d", got4, changed4, err4, updateCount(emptyTarget.ID))
	}

	// 5. 目标会话缺失：错误向上传播。
	if _, changedMiss, errMiss := store.SetChatWorkspaceIfEmpty(ctx, "missing-session-id", "/tmp/chat-ws/miss"); errMiss == nil || changedMiss {
		t.Fatalf("缺失会话必须返回错误：changed=%v err=%v", changedMiss, errMiss)
	}

	// 6. 与 MoveToProject 并发竞争：在写临界区内串行化，最终绝不出现聊天工作区覆写已移入项目目录。
	const raceCount = 8
	for i := range raceCount {
		s, err := store.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		chatDir := fmt.Sprintf("/tmp/chat-ws/race-%d", i)
		projDir := fmt.Sprintf("/tmp/repo/proj-%d", i)
		start := make(chan struct{})
		var (
			wg        sync.WaitGroup
			wsErr     error
			moveErr   error
			wsChanged bool
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, wsChanged, wsErr = store.SetChatWorkspaceIfEmpty(ctx, s.ID, chatDir)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, moveErr = store.MoveToProject(ctx, s.ID, "proj-race", projDir)
		}()
		close(start)
		wg.Wait()
		if wsErr != nil || moveErr != nil {
			t.Fatalf("并发竞争 #%d 不应出错：wsErr=%v moveErr=%v", i, wsErr, moveErr)
		}
		finalSum, err := store.Get(ctx, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if finalSum.ProjectID != "proj-race" || finalSum.CWD != projDir {
			t.Fatalf("并发移项目 #%d 最终归属被污染（wsChanged=%v）：got=%+v wantProj=proj-race wantCWD=%q", i, wsChanged, finalSum, projDir)
		}
	}

	// 7. 已关闭存储：读写错误原样向上传播。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, changedClosed, errClosed := store.SetChatWorkspaceIfEmpty(ctx, emptyTarget.ID, "/tmp/chat-ws/closed"); errClosed == nil || changedClosed {
		t.Fatalf("已关闭库必须返回错误：changed=%v err=%v", changedClosed, errClosed)
	}
}

func TestU12SQLiteIntegrityArchiveDeleteFailureAndRetry(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "u12-integrity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	assertFKAndV6 := func(stage string) {
		t.Helper()
		ver, vErr := store.SchemaVersion(ctx)
		if vErr != nil || ver != CurrentSchemaVersion {
			t.Fatalf("[%s] PRAGMA user_version 应为 %d，got=%d err=%v", stage, CurrentSchemaVersion, ver, vErr)
		}
		fkRows, fkErr := store.eng.QueryRowsRO(ctx, "PRAGMA foreign_key_check")
		if fkErr != nil || len(fkRows.Values) != 0 {
			t.Fatalf("[%s] PRAGMA foreign_key_check 必须零行，got=%+v err=%v", stage, fkRows.Values, fkErr)
		}
	}
	countForIDs := func(table, col string, ids ...string) int {
		t.Helper()
		placeholders := make([]string, len(ids))
		args := make([]any, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			args[i] = id
		}
		q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IN (%s)", table, col, strings.Join(placeholders, ","))
		rows, qErr := store.eng.QueryRowsRO(ctx, q, args...)
		if qErr != nil {
			t.Fatalf("查询表 %s 计数失败：%v", table, qErr)
		}
		return sqlitedb.RowOf(rows.Values[0]).Int(0)
	}

	// 1. 同一临时库建立父子、独立会话、共享媒体、草稿块、原生 UI 状态与费用账本。
	root, err := store.CreateWithOptions(ctx, CreateOptions{ProjectID: "proj-u12", CWD: "/tmp/u12", Title: "父会话"})
	if err != nil {
		t.Fatal(err)
	}
	child1, err := store.CreateWithOptions(ctx, CreateOptions{ParentID: root.ID, Owner: "plume.subagents", Title: "子代理"})
	if err != nil {
		t.Fatal(err)
	}
	child2, err := store.CreateWithOptions(ctx, CreateOptions{ParentID: root.ID, Owner: "plume.side-chat", Title: "侧聊"})
	if err != nil {
		t.Fatal(err)
	}
	independent, err := store.CreateWithOptions(ctx, CreateOptions{Title: "独立保留会话"})
	if err != nil {
		t.Fatal(err)
	}

	for _, write := range []struct {
		sid   string
		media []string
	}{
		{sid: root.ID, media: []string{"u12-root-only.png", "u12-shared.png"}},
		{sid: child1.ID, media: []string{"u12-child-only.png"}},
		{sid: independent.ID, media: []string{"u12-shared.png", "u12-keep-only.png"}},
	} {
		parts := []llm.Content{{Type: "text", Text: "msg-" + write.sid}}
		for _, path := range write.media {
			parts = append(parts, llm.Content{Type: "image", Path: path})
		}
		if err := store.Append(ctx, write.sid, llm.Message{Role: llm.RoleUser, Content: parts}); err != nil {
			t.Fatal(err)
		}
	}
	for _, sid := range []string{root.ID, child1.ID, independent.ID} {
		if _, err := store.Enqueue(ctx, sid, QueueItem{Text: "queue-" + sid}); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveNativeUIState(ctx, sid, "block-1", json.RawMessage(`{"open":true}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordSpend(ctx, SpendRecord{
			SessionID: sid, Provider: "anthropic", Model: "claude-sonnet-4",
			Input: 100, Output: 40, Cost: 0.01, Priced: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, sid := range []string{root.ID, child2.ID, independent.ID} {
		if err := store.UpdateDraft(ctx, sid, DraftHead{Model: "claude-sonnet-4"}, []llm.Content{
			{Type: "text", Text: "draft-chunk-a-" + sid},
			{Type: "text", Text: "draft-chunk-b-" + sid},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.FlushAllDrafts(ctx); err != nil {
		t.Fatal(err)
	}

	targetIDs := []string{root.ID, child1.ID, child2.ID}
	assertFKAndV6("before-archive")
	for _, tbl := range []string{"records", "queue", "media_refs", "drafts", "draft_chunks", "native_ui_states"} {
		if c := countForIDs(tbl, "session_id", targetIDs...); c == 0 {
			t.Fatalf("预置阶段目标会话在表 %s 应有数据，got=0", tbl)
		}
	}

	// 2. 归档前后外键零违规、user_version=6，且归档不得级联删数据。
	archived, err := store.SetArchived(ctx, root.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if archived.WasArchived || !archived.Archived || !slices.Equal(archived.ChildIDs, targetIDs[1:]) {
		t.Fatalf("归档应返回本次需要结清的两个子会话：%+v", archived)
	}
	repeat, err := store.SetArchived(ctx, root.ID, true)
	if err != nil || !repeat.WasArchived || len(repeat.ChildIDs) != 0 {
		t.Fatalf("重复归档不应重复结清：%+v err=%v", repeat, err)
	}
	assertFKAndV6("after-archive")
	if countForIDs("sessions", "id", targetIDs...) != 3 {
		t.Fatalf("归档不得删除会话或子会话")
	}
	if countForIDs("draft_chunks", "session_id", targetIDs...) == 0 || countForIDs("records", "session_id", targetIDs...) == 0 {
		t.Fatalf("归档不得级联清理 records 或 draft_chunks")
	}

	// 3. 注入删除失败：事务完整回滚、不触发 OnDeleted、可经 List 对账、外键与版本完好。
	if err := store.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		_, err := rw.Execute(ctx, fmt.Sprintf(`
			CREATE TRIGGER _trg_u12_fail_delete BEFORE DELETE ON sessions
			WHEN OLD.id = '%s'
			BEGIN
				SELECT RAISE(ABORT, 'u12 injected delete failure');
			END
		`, root.ID))
		return err
	}); err != nil {
		t.Fatalf("注入删除失败触发器失败：%v", err)
	}

	var (
		hookMu      sync.Mutex
		hookDeleted []string
	)
	store.OnDeleted(func(sid string) {
		hookMu.Lock()
		hookDeleted = append(hookDeleted, sid)
		hookMu.Unlock()
	})

	if _, delErr := store.DeleteTree(ctx, root.ID); delErr == nil || !strings.Contains(delErr.Error(), "u12 injected delete failure") {
		t.Fatalf("注入删除故障必须返回预期错误，got=%v", delErr)
	}
	assertFKAndV6("after-injected-delete-failure")
	store.drafts.mu.Lock()
	keptDrafts := store.drafts.entries[root.ID] != nil && store.drafts.entries[child2.ID] != nil
	store.drafts.mu.Unlock()
	if !keptDrafts {
		t.Fatal("删除回滚后必须保留父子会话的流式草稿缓冲")
	}
	hookMu.Lock()
	if len(hookDeleted) != 0 {
		hookMu.Unlock()
		t.Fatalf("删除失败时不得触发 OnDeleted 钩子，got=%v", hookDeleted)
	}
	hookMu.Unlock()
	// 对账：事务回滚后父子会话及全部子表行保持完整，无半删孤儿。
	reconciled, err := store.ListWithChildren(ctx, root.ID)
	if err != nil || len(reconciled) != 3 {
		t.Fatalf("删除失败对账应完整保留父子 3 条会话，got=%+v err=%v", reconciled, err)
	}
	if countForIDs("sessions", "id", targetIDs...) != 3 || countForIDs("draft_chunks", "session_id", targetIDs...) == 0 {
		t.Fatalf("删除失败回滚后关联表行不得丢失")
	}

	// 4. 移除故障后重试删除：完整级联清理目标表行，保留独立会话、共享媒体与全部 spend 账本。
	if err := store.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		_, err := rw.Execute(ctx, `DROP TRIGGER _trg_u12_fail_delete`)
		return err
	}); err != nil {
		t.Fatalf("移除故障触发器失败：%v", err)
	}

	deleted, err := store.DeleteTree(ctx, root.ID)
	if err != nil {
		t.Fatalf("故障解除后重试 DeleteTree 应成功：%v", err)
	}
	if len(deleted) != 3 || !slices.Contains(deleted, root.ID) || !slices.Contains(deleted, child1.ID) || !slices.Contains(deleted, child2.ID) {
		t.Fatalf("重试删除返回 ID 列表异常：%v", deleted)
	}
	hookMu.Lock()
	gotHooks := slices.Clone(hookDeleted)
	hookMu.Unlock()
	if !slices.Equal(gotHooks, deleted) {
		t.Fatalf("OnDeleted 钩子记录不符：got=%v want=%v", gotHooks, deleted)
	}
	assertFKAndV6("after-retry-delete")

	// 逐表按被删 ID 计数必须全为 0。
	if c := countForIDs("sessions", "id", targetIDs...); c != 0 {
		t.Fatalf("sessions 残留被删记录：%d", c)
	}
	for _, tbl := range []string{"records", "queue", "media_refs", "drafts", "draft_chunks", "native_ui_states"} {
		if c := countForIDs(tbl, "session_id", targetIDs...); c != 0 {
			t.Fatalf("表 %s 残留被删会话关联记录：%d", tbl, c)
		}
	}

	// 独立会话及其全部关联表记录完好无损。
	if countForIDs("sessions", "id", independent.ID) != 1 {
		t.Fatalf("独立会话应保留")
	}
	for _, tbl := range []string{"records", "queue", "media_refs", "drafts", "draft_chunks", "native_ui_states"} {
		if c := countForIDs(tbl, "session_id", independent.ID); c == 0 {
			t.Fatalf("独立会话在表 %s 的记录不应被误删", tbl)
		}
	}
	// 共享媒体保留、独占媒体释放。
	refs, err := store.ReferencedMediaPaths(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if refs["u12-root-only.png"] || refs["u12-child-only.png"] || !refs["u12-shared.png"] || !refs["u12-keep-only.png"] {
		t.Fatalf("共享/独占媒体引用状态异常：%+v", refs)
	}
	// spend 账本保留全部 3 条（含已删父/子会话及保留独立会话）。
	spends, err := store.QuerySpend(ctx, 0, 0)
	if err != nil || len(spends) != 3 {
		t.Fatalf("spend 账本应完整保留 3 条，got=%d err=%v", len(spends), err)
	}
}
