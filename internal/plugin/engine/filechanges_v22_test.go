// filechanges_v22_test.go 验证非 Git 目录下 v2.2 file_will_write 与 file_changed 全五态 PreImageState 语义与无伪造快照约束。
package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

func TestFileObserverV22PreImageStatesNonGit(t *testing.T) {
	ctx := context.Background()

	t.Run("missing_new_empty_file_undoes_by_deleting", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-missing", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		target := filepath.Join(ws, "created_empty.txt")
		obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{Kind: "file_will_write", DiffPath: "created_empty.txt", PreImageState: pluginapi.EngineFilePreImageMissing})
		if err := os.WriteFile(target, []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{Kind: "file_changed", DiffPath: "created_empty.txt", PreImageState: pluginapi.EngineFilePreImageMissing})
		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 1 {
			t.Fatalf("expected 1 snapshot for newly created empty file, got %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("s-missing", ws, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles failed: %v", err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("newly created empty file must be deleted on undo, err=%v", err)
		}
	})

	t.Run("empty_existing_file_undoes_to_empty_without_deleting", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		target := filepath.Join(ws, "was_empty.txt")
		if err := os.WriteFile(target, []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-empty", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{Kind: "file_will_write", DiffPath: "was_empty.txt", PreImageState: pluginapi.EngineFilePreImageEmpty})
		if err := os.WriteFile(target, []byte("filled\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{Kind: "file_changed", DiffPath: "was_empty.txt", PreImageState: pluginapi.EngineFilePreImageEmpty})
		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 1 {
			t.Fatalf("expected 1 snapshot for pre-existing empty file, got %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("s-empty", ws, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles failed: %v", err)
		}
		raw, err := os.ReadFile(target)
		if err != nil || string(raw) != "" {
			t.Fatalf("pre-existing empty file must be restored empty (not deleted), got=%q err=%v", string(raw), err)
		}
	})

	t.Run("deleted_and_emptied_files_restore_original_content", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		delPath := filepath.Join(ws, "gone.txt")
		clrPath := filepath.Join(ws, "cleared.txt")
		if err := os.WriteFile(delPath, []byte("original-gone\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(clrPath, []byte("original-cleared\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-del", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{Kind: "file_will_write", DiffPath: "gone.txt", PreImageState: pluginapi.EngineFilePreImagePresent})
		obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{Kind: "file_will_write", DiffPath: "cleared.txt", PreImageState: pluginapi.EngineFilePreImagePresent})
		if err := os.Remove(delPath); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(clrPath, []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{Kind: "file_changed", DiffPath: "gone.txt", PreImageState: pluginapi.EngineFilePreImageDeleted})
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{Kind: "file_changed", DiffPath: "cleared.txt", PreImageState: pluginapi.EngineFilePreImageDeleted})
		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 2 {
			t.Fatalf("expected 2 snapshots for deleted+emptied files, got %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("s-del", ws, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles failed: %v", err)
		}
		if got, err := os.ReadFile(delPath); err != nil || string(got) != "original-gone\n" {
			t.Fatalf("deleted file not restored: got=%q err=%v", string(got), err)
		}
		if got, err := os.ReadFile(clrPath); err != nil || string(got) != "original-cleared\n" {
			t.Fatalf("cleared file not restored: got=%q err=%v", string(got), err)
		}
	})

	t.Run("unknown_preimage_blackbox_write_never_fabricates_snapshot", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		target := filepath.Join(ws, "blackbox.txt")
		if err := os.WriteFile(target, []byte("mutated-by-blackbox\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-unknown", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind:          "file_changed",
			DiffPath:      "blackbox.txt",
			DiffNew:       "mutated-by-blackbox\n",
			PreImageState: pluginapi.EngineFilePreImageUnknown,
		})
		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "不支持自动快照撤回") {
			t.Fatalf("unknown pre-image in non-Git dir must record honest warning with 0 fabricated IDs, got %+v", ref)
		}
	})

	t.Run("truncation_markers_and_post_write_user_edit_protection", func(t *testing.T) {
		for _, suffix := range []string{"[truncated]", "... (truncated)", "...[truncated]", "[...diff truncated]"} {
			if !hasDiffTruncationMarker("body\n" + suffix) {
				t.Fatalf("hasDiffTruncationMarker must recognize suffix %q", suffix)
			}
		}

		ws, dataDir := t.TempDir(), t.TempDir()
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-guard", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		// 1. missing 分支：工具后用户在磁盘另存了不同内容 -> 磁盘与 DiffNew 不符，拒绝记录快照防止撤回误删用户编辑。
		editedPath := filepath.Join(ws, "user_edited.txt")
		if err := os.WriteFile(editedPath, []byte("user saved newer content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind: "file_changed", ToolCallID: "tc-1", DiffPath: "user_edited.txt",
			DiffNew: "tool original content\n", PreImageState: pluginapi.EngineFilePreImageMissing,
		})

		// 2. empty 分支：DiffNew 含截断标记 -> 拒绝记录快照。
		truncPath := filepath.Join(ws, "trunc.txt")
		if err := os.WriteFile(truncPath, []byte("huge file\n...[truncated]"), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind: "file_changed", ToolCallID: "tc-2", DiffPath: "trunc.txt",
			DiffNew: "huge file\n...[truncated]", PreImageState: pluginapi.EngineFilePreImageEmpty,
		})

		// 3. deleted 分支：DiffOld 含 Codex 截断后缀 -> 拒绝把残缺前像当完整原文保存。
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind: "file_changed", ToolCallID: "tc-3", DiffPath: "big_deleted.txt",
			DiffOld: "partial\n[...diff truncated]", PreImageState: pluginapi.EngineFilePreImageDeleted,
		})

		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 0 || !strings.Contains(ref.Warning, "不符") || !strings.Contains(ref.Warning, "截断") {
			t.Fatalf("expected 0 snapshots with mismatch & truncation warnings, got %+v", ref)
		}
	})

	t.Run("dedup_file_changed_and_tool_done_double_frame_allows_clean_undo", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-dedup", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		target := filepath.Join(ws, "created.txt")
		if err := os.WriteFile(target, []byte("hello world\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind: "file_changed", ToolCallID: "call-dup-1", DiffPath: "created.txt",
			DiffNew: "hello world\n", PreImageState: pluginapi.EngineFilePreImageMissing,
		})
		obs.RecordToolResultIfNeeded(llm.Content{
			Type: "tool_result", ToolUseID: "call-dup-1", Name: "write_file",
			DiffPath: "created.txt", DiffNew: "hello world\n",
		}, pluginapi.EngineFilePreImageMissing)

		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 1 {
			t.Fatalf("file_changed + tool_done for same (toolCallID, path) must record exactly 1 snapshot, got %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("s-dedup", ws, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles must succeed without ProblemInterleaved, got %v", err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("expected created.txt deleted on undo, err=%v", err)
		}
	})
}

func TestTurnAccInterruptedHalfJSONToolDeltaPersistsAtomically(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acc := NewTurnAcc(TurnAccConfig{
		Store:     st,
		TurnID:    "turn-halfjson",
		SessionID: sum.ID,
		AgentID:   "eng-a",
		Model:     ModelSpec{ModelID: "m1"},
	})
	acc.HandleEvent(ctx, pluginapi.EngineTurnEvent{Kind: "tool_use_start", ToolCallID: "tc-half", ToolName: "edit_file"})
	acc.HandleEvent(ctx, pluginapi.EngineTurnEvent{Kind: "tool_use_delta", ToolCallID: "tc-half", Text: `{"path":"a.go","old":"incomp`})

	res, finErr := acc.Finalize(ctx, agent.TurnResult{UserSeq: -1, ReplySeq: -1}, pluginapi.EngineTurnResult{StopReason: "aborted"}, context.Canceled)
	if finErr != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", finErr)
	}
	if res.ReplySeq < 0 {
		t.Fatalf("interrupted half-JSON tool call must still persist atomically, got ReplySeq=%d", res.ReplySeq)
	}
	recs, err := st.Records(ctx, sum.ID)
	if err != nil || len(recs) != 2 {
		t.Fatalf("expected 2 paired records (assistant tool_use + synthetic interrupted tool_result), got len=%d err=%v", len(recs), err)
	}
	var callBlock llm.Content
	for _, c := range recs[0].Message.Content {
		if c.Type == "tool_use" {
			callBlock = c
		}
	}
	if callBlock.ID != "tc-half" || !json.Valid(callBlock.Input) || !strings.Contains(string(callBlock.Input), `"_raw"`) {
		t.Fatalf("expected sanitized valid JSON _raw object, got %+v raw=%s", callBlock, string(callBlock.Input))
	}
	if len(recs[1].Message.Content) != 1 || recs[1].Message.Content[0].ToolUseID != "tc-half" || recs[1].Message.Content[0].Summary != "interrupted" {
		t.Fatalf("expected paired interrupted tool_result, got %+v", recs[1].Message.Content)
	}
}
