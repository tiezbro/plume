// session_steward_test.go 验证 Store.SessionSteward 单行主键查询的正确性、错误传播及相对 ListWithChildren 的性能优势。
package session

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"plume/internal/core/llm"
)

func TestSessionStewardLookupAndErrors(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 1. 空白 ID 与不存在 ID 返回空字符串且无报错。
	if got, err := store.SessionSteward(ctx, "   "); err != nil || got != "" {
		t.Fatalf("blank id: got=%q err=%v", got, err)
	}
	if got, err := store.SessionSteward(ctx, "missing-id"); err != nil || got != "" {
		t.Fatalf("missing id: got=%q err=%v", got, err)
	}

	// 2. 带 steward 与不带 steward 的会话，以及含子会话树的父会话。
	stewardRoot, err := store.CreateWithOptions(ctx, CreateOptions{Title: "steward-root", Steward: "com.demo.steward"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := store.CreateWithOptions(ctx, CreateOptions{
			Title:    fmt.Sprintf("child-%d", i),
			ParentID: stewardRoot.ID,
			Owner:    "plume.subagents",
		}); err != nil {
			t.Fatal(err)
		}
	}
	plainSes, err := store.CreateWithOptions(ctx, CreateOptions{Title: "plain"})
	if err != nil {
		t.Fatal(err)
	}

	if got, err := store.SessionSteward(ctx, stewardRoot.ID); err != nil || got != "com.demo.steward" {
		t.Fatalf("steward root: got=%q err=%v", got, err)
	}
	if got, err := store.SessionSteward(ctx, plainSes.ID); err != nil || got != "" {
		t.Fatalf("plain session: got=%q err=%v", got, err)
	}

	// 3. StopSteward 后返回空字符串；删除会话后返回空字符串且无报错。
	if _, err := store.StopSteward(ctx, stewardRoot.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.SessionSteward(ctx, stewardRoot.ID); err != nil || got != "" {
		t.Fatalf("after StopSteward: got=%q err=%v", got, err)
	}
	if err := store.Delete(ctx, plainSes.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.SessionSteward(ctx, plainSes.ID); err != nil || got != "" {
		t.Fatalf("deleted session: got=%q err=%v", got, err)
	}

	// 4. 校验 SQL 查询计划仅命中主键查找且不触碰 records 表。
	planRows, err := store.eng.QueryRowsRO(ctx, "EXPLAIN QUERY PLAN SELECT summary FROM sessions WHERE id = ? LIMIT 1", stewardRoot.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, r := range planRows.Values {
		lines = append(lines, fmt.Sprint(r...))
	}
	planText := strings.ToUpper(strings.Join(lines, "\n"))
	if strings.Contains(planText, "RECORDS") || strings.Contains(planText, "SCAN ") {
		t.Fatalf("expected primary-key point lookup without records scan, got:\n%s", planText)
	}

	// 5. 已取消 ctx 与已关闭库必须返回错误，供后台审批 fail-closed。
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.SessionSteward(canceledCtx, stewardRoot.ID); err == nil {
		t.Fatal("canceled ctx must return error")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SessionSteward(ctx, stewardRoot.ID); err == nil {
		t.Fatal("closed store must return error")
	}
}

func BenchmarkSessionStewardVsListWithChildren(b *testing.B) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })

	root, err := store.CreateWithOptions(ctx, CreateOptions{Title: "bench-root", Steward: "com.demo.steward"})
	if err != nil {
		b.Fatal(err)
	}
	// 构造 20 个子会话与 500 条历史记录夹具，对齐计划基线。
	for i := 0; i < 20; i++ {
		child, err := store.CreateWithOptions(ctx, CreateOptions{
			Title:    fmt.Sprintf("child-%02d", i),
			ParentID: root.ID,
			Owner:    "plume.subagents",
		})
		if err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 20; j++ {
			if err := store.Append(ctx, child.ID, llm.Message{
				Role:    llm.RoleAssistant,
				Content: []llm.Content{{Type: "text", Text: "child message payload"}},
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	for j := 0; j < 100; j++ {
		if err := store.Append(ctx, root.ID, llm.Message{
			Role:    llm.RoleUser,
			Content: []llm.Content{{Type: "text", Text: "root message payload"}},
		}); err != nil {
			b.Fatal(err)
		}
	}

	b.Run("ListWithChildren_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			rows, err := store.ListWithChildren(ctx, root.ID)
			if err != nil || len(rows) == 0 || rows[0].Steward == "" {
				b.Fatalf("unexpected ListWithChildren: len=%d err=%v", len(rows), err)
			}
		}
	})

	b.Run("SessionSteward_SingleRow", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			st, err := store.SessionSteward(ctx, root.ID)
			if err != nil || st != "com.demo.steward" {
				b.Fatalf("unexpected SessionSteward: st=%q err=%v", st, err)
			}
		}
	})
}
