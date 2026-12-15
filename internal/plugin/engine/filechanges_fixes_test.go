// filechanges_fixes_test.go 验证文件变更面板 4 处缺陷修复：unknown 不覆盖有效快照、截断/片段 Diff 复用 pending.snap、file:// URI 与图片变更晋升。
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

func encodeSmallPNG(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func runGitCmdForEngineTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestFileObserverUnknownWillWritePreservesToolStartSnapshot(t *testing.T) {
	ctx := context.Background()
	ws, dataDir := t.TempDir(), t.TempDir()
	target := filepath.Join(ws, "keep.txt")
	if err := os.WriteFile(target, []byte("original-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fcMgr := filechanges.NewManager(dataDir)
	obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
		SessionID: "s-unknown-preserve", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
	}, false, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer obs.Close()

	// 1. tool_start 先采样有效磁盘快照。
	obs.RecordToolStartIfNeeded(llm.Content{
		Type: "tool_use", ID: "tc-1", Name: "edit_file",
		Input: json.RawMessage(`{"path":"keep.txt"}`),
	})
	// 2. 随后收到 file_will_write(unknown)，不得覆盖或抹掉已采样快照。
	obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{
		Kind: "file_will_write", ToolCallID: "tc-1", DiffPath: "keep.txt",
		PreImageState: pluginapi.EngineFilePreImageUnknown,
	})
	if err := os.WriteFile(target, []byte("updated-content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordFileChanged(pluginapi.EngineTurnEvent{
		Kind: "file_changed", ToolCallID: "tc-1", DiffPath: "keep.txt",
		PreImageState: pluginapi.EngineFilePreImageUnknown,
	})
	obs.RecordToolResultIfNeeded(llm.Content{
		Type: "tool_result", ToolUseID: "tc-1", Name: "edit_file",
		DiffPath: "keep.txt",
	}, pluginapi.EngineFilePreImageUnknown)

	ref := obs.Finish(ctx)
	obs.Close()
	if ref == nil || len(ref.IDs) != 1 || ref.Warning != "" {
		t.Fatalf("valid tool_start snapshot must survive file_will_write(unknown), got %+v", ref)
	}
	if _, err := fcMgr.UndoFiles("s-unknown-preserve", ws, ref.IDs, nil); err != nil {
		t.Fatalf("UndoFiles failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "original-content\n" {
		t.Fatalf("undo must restore original content, got=%q err=%v", string(got), err)
	}
}

func TestFileObserverTruncatedAndPartialDiffReusePendingSnap(t *testing.T) {
	ctx := context.Background()
	ws, dataDir := t.TempDir(), t.TempDir()
	fcMgr := filechanges.NewManager(dataDir)
	obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
		SessionID: "s-trunc-reuse", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
	}, false, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer obs.Close()

	// 1. > 256 KiB（但在 2 MiB 内）的大文件修改，DiffNew 被截断，仍应复用 pending.snap 提交可撤回快照。
	bigBefore := strings.Repeat("old-line-0123456789\n", 15000) // ~300 KiB
	bigAfter := strings.Repeat("new-line-0123456789\n", 15000)
	bigPath := filepath.Join(ws, "large.txt")
	if err := os.WriteFile(bigPath, []byte(bigBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{
		Kind: "file_will_write", ToolCallID: "tc-big", DiffPath: "large.txt",
		PreImageState: pluginapi.EngineFilePreImagePresent,
	})
	if err := os.WriteFile(bigPath, []byte(bigAfter), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordFileChanged(pluginapi.EngineTurnEvent{
		Kind: "file_changed", ToolCallID: "tc-big", DiffPath: "large.txt",
		DiffOld:       bigBefore[:1024] + "\n...[truncated]",
		DiffNew:       bigAfter[:1024] + "\n...[truncated]",
		PreImageState: pluginapi.EngineFilePreImagePresent,
	})

	// 2. 局部片段 Diff（DiffNew 仅为局部 hunk，不等价于整文件）：有 pending.snap 时仍应成功提交。
	partialBefore := "header\nline-1\nline-2\nfooter\n"
	partialAfter := "header\nline-1-edited\nline-2\nfooter\n"
	partialPath := filepath.Join(ws, "partial.txt")
	if err := os.WriteFile(partialPath, []byte(partialBefore), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{
		Kind: "file_will_write", ToolCallID: "tc-part", DiffPath: "partial.txt",
		PreImageState: pluginapi.EngineFilePreImagePresent,
	})
	if err := os.WriteFile(partialPath, []byte(partialAfter), 0o644); err != nil {
		t.Fatal(err)
	}
	obs.RecordFileChanged(pluginapi.EngineTurnEvent{
		Kind: "file_changed", ToolCallID: "tc-part", DiffPath: "partial.txt",
		DiffOld:       "line-1",
		DiffNew:       "line-1-edited",
		PreImageState: pluginapi.EngineFilePreImagePresent,
	})

	ref := obs.Finish(ctx)
	obs.Close()
	if ref == nil || len(ref.IDs) != 2 || ref.Warning != "" {
		t.Fatalf("valid pending.snap must not be killed by truncated/partial diff, got %+v", ref)
	}
	if _, err := fcMgr.UndoFiles("s-trunc-reuse", ws, ref.IDs, nil); err != nil {
		t.Fatalf("UndoFiles failed: %v", err)
	}
	if got, err := os.ReadFile(bigPath); err != nil || string(got) != bigBefore {
		t.Fatalf("large.txt undo mismatch: err=%v len=%d want=%d", err, len(got), len(bigBefore))
	}
	if got, err := os.ReadFile(partialPath); err != nil || string(got) != partialBefore {
		t.Fatalf("partial.txt undo mismatch: err=%v got=%q", err, string(got))
	}
}

func TestFileObserverFileURIDiffPathAndGitImagePromotion(t *testing.T) {
	ctx := context.Background()

	t.Run("file_uri_diff_path_in_non_git_workspace", func(t *testing.T) {
		ws, dataDir := t.TempDir(), t.TempDir()
		target := filepath.Join(ws, "uri note.txt")
		if err := os.WriteFile(target, []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		slash := filepath.ToSlash(target)
		uri := "file://" + strings.ReplaceAll(slash, " ", "%20")
		if runtime.GOOS == "windows" {
			uri = "file:///" + strings.ReplaceAll(slash, " ", "%20")
		}

		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-uri", Scope: workspace.Scope{CWD: ws, DataDir: dataDir},
		}, false, dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer obs.Close()

		obs.RecordFileWillWrite(pluginapi.EngineTurnEvent{
			Kind: "file_will_write", ToolCallID: "tc-uri", DiffPath: uri,
			PreImageState: pluginapi.EngineFilePreImagePresent,
		})
		if err := os.WriteFile(target, []byte("v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		obs.RecordFileChanged(pluginapi.EngineTurnEvent{
			Kind: "file_changed", ToolCallID: "tc-uri", DiffPath: uri,
			DiffOld: "v1\n", DiffNew: "v2\n", PreImageState: pluginapi.EngineFilePreImagePresent,
		})
		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 1 || ref.Warning != "" {
			t.Fatalf("file:// URI change must record cleanly, got %+v", ref)
		}
		if _, err := fcMgr.UndoFiles("s-uri", ws, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles failed: %v", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "v1\n" {
			t.Fatalf("undo failed for file:// URI target: got=%q err=%v", string(got), err)
		}
	})

	t.Run("promote_observed_image_changes_without_deleted_misroute", func(t *testing.T) {
		repo, dataDir := t.TempDir(), t.TempDir()
		runGitCmdForEngineTest(t, repo, "init", "-q")
		runGitCmdForEngineTest(t, repo, "config", "user.email", "test@example.com")
		runGitCmdForEngineTest(t, repo, "config", "user.name", "Test")

		oldPNG := encodeSmallPNG(t, 200, 30, 30)
		newPNG := encodeSmallPNG(t, 30, 140, 220)
		modImg := filepath.Join(repo, "icon.png")
		delImg := filepath.Join(repo, "remove.png")
		if err := os.WriteFile(modImg, oldPNG, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(delImg, oldPNG, 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmdForEngineTest(t, repo, "add", "icon.png", "remove.png")
		runGitCmdForEngineTest(t, repo, "commit", "-q", "-m", "init images")

		fcMgr := filechanges.NewManager(dataDir)
		obs, err := BeginFileObservation(ctx, fcMgr, agent.TurnRequest{
			SessionID: "s-git-img", Scope: workspace.Scope{CWD: repo, DataDir: dataDir},
		}, false, dataDir)
		if err != nil || !obs.IsGitObserved() {
			t.Fatalf("expected active git FileObserver, obs=%v err=%v", obs, err)
		}
		defer obs.Close()

		addImg := filepath.Join(repo, "created.png")
		if err := os.WriteFile(modImg, newPNG, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(addImg, newPNG, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(delImg); err != nil {
			t.Fatal(err)
		}

		ref := obs.Finish(ctx)
		obs.Close()
		if ref == nil || len(ref.IDs) != 3 || ref.Warning != "" {
			t.Fatalf("git image promote must keep all 3 image changes with no warning, got %+v", ref)
		}
		sum := fcMgr.CollectTurnSummary("s-git-img", repo, []*llm.FileChangeRef{ref})
		if len(sum.Files) != 3 {
			t.Fatalf("expected 3 summary files, got %+v", sum.Files)
		}
		for _, f := range sum.Files {
			if !f.IsImage {
				t.Fatalf("promoted record must remain IsImage=true: %+v", f)
			}
		}
		if _, err := fcMgr.UndoFiles("s-git-img", repo, ref.IDs, nil); err != nil {
			t.Fatalf("UndoFiles for promoted images failed: %v", err)
		}
		if got, err := os.ReadFile(modImg); err != nil || !bytes.Equal(got, oldPNG) {
			t.Fatalf("modified image undo failed: err=%v len=%d", err, len(got))
		}
		if _, err := os.Stat(addImg); !os.IsNotExist(err) {
			t.Fatalf("created image must be deleted on undo, err=%v", err)
		}
		if got, err := os.ReadFile(delImg); err != nil || !bytes.Equal(got, oldPNG) {
			t.Fatalf("deleted image undo failed: err=%v len=%d", err, len(got))
		}
	})
}
