// existing_ids_test.go 验证 Store.ExistingIDs 的批量主键覆盖索引查询、跨批边界、归档/删除语义与失败传播。
package session

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestExistingIDsBatchArchivedDeletedAndErrors(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 1. 空输入与空白输入不执行查询并返回空。
	if got, err := store.ExistingIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty input: got=%v err=%v", got, err)
	}
	if got, err := store.ExistingIDs(ctx, []string{"", "   "}); err != nil || len(got) != 0 {
		t.Fatalf("blank input: got=%v err=%v", got, err)
	}

	// 2. 跨多批（> existingIDsBatchSize * 2 = 1000）创建会话，混合归档、删除与重复 ID。
	const total = existingIDsBatchSize*2 + 50
	created := make([]string, 0, total)
	for i := 0; i < total; i++ {
		sum, err := store.CreateWithOptions(ctx, CreateOptions{Title: fmt.Sprintf("s-%04d", i)})
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		created = append(created, sum.ID)
	}

	archivedID := created[10]
	if _, err := store.SetArchived(ctx, archivedID, true); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	deletedID := created[existingIDsBatchSize+5]
	if err := store.Delete(ctx, deletedID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	queryIDs := make([]string, 0, total+4)
	queryIDs = append(queryIDs, created...)
	queryIDs = append(queryIDs, created[0], " "+archivedID+" ", "missing-session-id", "")

	got, err := store.ExistingIDs(ctx, queryIDs)
	if err != nil {
		t.Fatalf("ExistingIDs: %v", err)
	}
	if len(got) != total-1 {
		t.Fatalf("ExistingIDs count = %d, want %d", len(got), total-1)
	}
	if _, ok := got[archivedID]; !ok {
		t.Fatalf("archived session %s must still be reported as existing", archivedID)
	}
	if _, ok := got[deletedID]; ok {
		t.Fatalf("deleted session %s must not be reported as existing", deletedID)
	}
	if _, ok := got["missing-session-id"]; ok {
		t.Fatal("missing session must not be reported as existing")
	}

	// 3. 核验 SQL 执行计划命中主键覆盖索引（不回表、不扫 records）。
	planRows, err := store.eng.QueryRowsRO(ctx, "EXPLAIN QUERY PLAN SELECT id FROM sessions WHERE id IN (?, ?)", created[0], created[1])
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	var planLines []string
	for _, r := range planRows.Values {
		planLines = append(planLines, fmt.Sprint(r...))
	}
	planText := strings.ToUpper(strings.Join(planLines, "\n"))
	if !strings.Contains(planText, "COVERING INDEX") || strings.Contains(planText, "RECORDS") {
		t.Fatalf("expected COVERING INDEX query plan without records scan, got:\n%s", planText)
	}

	// 4. 已取消 ctx 与已关闭库必须显式返回错误而非静默吞错。
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.ExistingIDs(canceledCtx, []string{created[0]}); err == nil {
		t.Fatal("canceled ctx must return error")
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := store.ExistingIDs(ctx, []string{created[0]}); err == nil {
		t.Fatal("closed store must return error")
	}
}
