// draft_interrupted_test.go 验证流式草稿崩溃恢复保留 interrupted 终态及可一次认领的通知元数据。
package session

import (
	"context"
	"path/filepath"
	"plume/internal/core/llm"
	"testing"
)

func TestDraftRecoveryRecordsInterruptedStop(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDraft(ctx, sum.ID, DraftHead{Model: "test"}, []llm.Content{{Type: "text", Text: "partial response"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rec, err := reopened.Context(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Stop == nil || rec.Stop.Reason != StopReasonInterrupted {
		t.Fatalf("崩溃恢复未记录 interrupted：%+v", rec.Stop)
	}
}

func TestRecoveredStopFailureClaimIsAtomic(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateContext(ctx, sum.ID, func(rec *ContextRecord) {
		rec.PendingStopFailure = &RecoveredStopFailure{SessionID: sum.ID, TurnID: "recovered-turn"}
	}); err != nil {
		t.Fatal(err)
	}
	type result struct {
		count int
		err   error
	}
	ready := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-ready
			claimed, err := store.TakeRecoveredStopFailures(ctx)
			results <- result{count: len(claimed), err: err}
		}()
	}
	close(ready)
	total := 0
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		total += got.count
	}
	if total != 1 {
		t.Fatalf("并发认领次数=%d want=1", total)
	}
}
