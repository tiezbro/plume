package filechanges

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"plume/internal/core/llm"
)

func encodeTestPNG(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func runGitForImageTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestCommandObserverCapturesImageModifyNewDeleteAndToolImageUndo(t *testing.T) {
	repo := t.TempDir()
	dataDir := t.TempDir()
	runGitForImageTest(t, repo, "init", "-q")
	runGitForImageTest(t, repo, "config", "user.email", "test@example.com")
	runGitForImageTest(t, repo, "config", "user.name", "Test")

	oldPNG := encodeTestPNG(t, 200, 40, 40)
	newPNG := encodeTestPNG(t, 40, 160, 220)
	iconPath := filepath.Join(repo, "logo.png")
	if err := os.WriteFile(iconPath, oldPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForImageTest(t, repo, "add", "logo.png")
	runGitForImageTest(t, repo, "commit", "-q", "-m", "init logo")

	mgr := NewManager(dataDir)
	obs, err := mgr.BeginCommandObservation(context.Background(), "s-img", repo, dataDir)
	if err != nil || !obs.IsActive() {
		t.Fatalf("BeginCommandObservation 应激活：obs=%v err=%v", obs, err)
	}
	// 修改已有图片并新增一张图片。
	if err := os.WriteFile(iconPath, newPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	addedPath := filepath.Join(repo, "added.png")
	if err := os.WriteFile(addedPath, newPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	ref := obs.Finish(context.Background())
	if ref == nil || len(ref.IDs) != 2 {
		t.Fatalf("命令观测应捕获 2 项图片变更，实际 ref=%+v", ref)
	}
	sum := mgr.CollectTurnSummary("s-img", repo, []*llm.FileChangeRef{ref})
	if len(sum.Files) != 2 {
		t.Fatalf("CollectTurnSummary 应产出 2 个图片文件，实际=%+v", sum.Files)
	}
	byRel := map[string]ChangedFile{}
	for _, f := range sum.Files {
		byRel[f.DisplayPath] = f
	}
	mod, ok := byRel["logo.png"]
	if !ok || !mod.IsImage || mod.IsNew || mod.IsDeleted || !bytes.Equal(mod.BeforeBytes, oldPNG) || !bytes.Equal(mod.AfterBytes, newPNG) {
		t.Fatalf("修改图片摘要异常：%+v", mod)
	}
	add, ok := byRel["added.png"]
	if !ok || !add.IsImage || !add.IsNew || add.BeforeBytes != nil || !bytes.Equal(add.AfterBytes, newPNG) {
		t.Fatalf("新增图片摘要异常：%+v", add)
	}

	// 验证 SourceTool 图片记录可安全按原始字节精确撤销回滚。
	toolPath := filepath.Join(repo, "tool.png")
	if err := os.WriteFile(toolPath, oldPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	bStat, _ := statFileIdentity(toolPath)
	if err := os.WriteFile(toolPath, newPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	aStat, _ := statFileIdentity(toolPath)
	id, err := mgr.Store.RecordImage("s-img", toolPath, oldPNG, newPNG, SourceTool, bStat, aStat)
	if err != nil || id == "" {
		t.Fatalf("RecordImage 失败：id=%q err=%v", id, err)
	}
	restored, err := mgr.UndoFiles("s-img", repo, []string{id}, nil)
	if err != nil || len(restored) != 1 {
		t.Fatalf("图片 UndoFiles 失败：restored=%v err=%v", restored, err)
	}
	gotDisk, err := os.ReadFile(toolPath)
	if err != nil || !bytes.Equal(gotDisk, oldPNG) {
		t.Fatalf("撤销后磁盘图片字节应完全还原，err=%v len=%d", err, len(gotDisk))
	}
}
