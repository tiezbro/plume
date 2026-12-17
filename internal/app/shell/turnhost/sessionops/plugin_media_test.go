package sessionops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginMediaStoreSessionNamespaceSecurityAndRange(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	sessionMediaDir := filepath.Join(dataDir, "session-media")
	if err := os.MkdirAll(sessionMediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pngBytes := bytes.Repeat([]byte("PNGDATA!"), 32*1024) // 256 KiB
	if err := os.WriteFile(filepath.Join(sessionMediaDir, "shot123.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	store := PluginMediaStore{DataDir: dataDir}

	// 1. 合法读取只读 _session 命名空间（允许任意合法会话 ID 读取 session-media 附件）。
	mt, got, err := store.Read(ctx, "sess-any", "media://_session/shot123.png")
	if err != nil {
		t.Fatalf("Read _session failed: %v", err)
	}
	if mt != "image/png" || !bytes.Equal(got, pngBytes) {
		t.Fatalf("Read _session mismatch: mime=%q len=%d", mt, len(got))
	}

	// 2. 分片 ReadRange 拼装结果与原图逐字节一致。
	var reassembled []byte
	for off := 0; off < len(pngBytes); {
		rmt, chunk, total, rerr := store.ReadRange(ctx, "sess-any", "media://_session/shot123.png", off, 70*1024)
		if rerr != nil {
			t.Fatalf("ReadRange offset=%d failed: %v", off, rerr)
		}
		if rmt != "image/png" || total != len(pngBytes) {
			t.Fatalf("ReadRange meta mismatch: mime=%q total=%d", rmt, total)
		}
		if len(chunk) == 0 {
			t.Fatal("ReadRange returned empty chunk before EOF")
		}
		reassembled = append(reassembled, chunk...)
		off += len(chunk)
	}
	if !bytes.Equal(reassembled, pngBytes) {
		t.Fatal("ReadRange reassembled bytes differ from original")
	}

	// 3. _session 命名空间严禁写入（只读）。
	if _, err := store.Save(ctx, SessionAttachmentMediaNamespace, "image/png", []byte("x")); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Save to _session must fail with ErrPermission, got %v", err)
	}

	// 4. 严禁路径穿越、嵌套子目录与符号链接逃逸。
	outside := filepath.Join(dataDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sessionMediaDir, "escape.png")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"media://_session/../secret.txt",
		"media://_session/sub/a.png",
		"media://_session/escape.png",
		"media://other-sess/a.png",
	} {
		if _, _, err := store.Read(ctx, "sess-a", bad); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("expected ErrPermission for %q, got %v", bad, err)
		}
	}
	// 4b. 空会话 ID 仅可读取共享只读命名空间（_session/_imagegen），严禁越权读取任意具体会话目录。
	if _, _, err := store.Read(ctx, "", "media://other-sess/a.png"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("empty sid must not read arbitrary session namespace, got %v", err)
	}
	if _, gotEmpty, err := store.Read(ctx, "", "media://_session/shot123.png"); err != nil || !bytes.Equal(gotEmpty, pngBytes) {
		t.Fatalf("empty sid should still read shared _session namespace, err=%v", err)
	}

	// 5. 超过 16 MiB 的大文件在读盘前按 Lstat 立即拒收（使用稀疏截断避免耗内存）。
	hugePath := filepath.Join(sessionMediaDir, "huge.png")
	f, err := os.Create(hugePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxPluginMediaBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, _, err := store.Read(ctx, "sess-any", "media://_session/huge.png"); err == nil {
		t.Fatal("expected > 16 MiB file Read to fail")
	}
	if _, _, _, err := store.ReadRange(ctx, "sess-any", "media://_session/huge.png", 0, 1024); err == nil {
		t.Fatal("expected > 16 MiB file ReadRange to fail")
	}
}

func TestResolveAuthorizedDeviceMediaFileAndBoundedRead(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store := PluginMediaStore{DataDir: dataDir}

	pngPayload := []byte("\x89PNG\r\n\x1a\nfake-image-payload")
	ownRef, err := store.Save(ctx, "sess-a", "image/png", pngPayload)
	if err != nil {
		t.Fatalf("Save own png: %v", err)
	}
	otherRef, err := store.Save(ctx, "sess-b", "image/png", pngPayload)
	if err != nil {
		t.Fatalf("Save other png: %v", err)
	}
	txtRef, err := store.Save(ctx, "sess-a", "text/plain", []byte("plain text"))
	if err != nil {
		t.Fatalf("Save own txt: %v", err)
	}
	genRef, err := store.Save(ctx, ImageGenMediaSessionID, "image/png", pngPayload)
	if err != nil {
		t.Fatalf("Save _imagegen png: %v", err)
	}

	// 1. 本会话与共享 _imagegen 图片引用均允许解析并有界读取。
	for _, ref := range []string{ownRef, genRef} {
		absPath, err := store.ResolveAuthorizedDeviceMediaFile("sess-a", ref)
		if err != nil {
			t.Fatalf("ResolveAuthorizedDeviceMediaFile(%q) failed: %v", ref, err)
		}
		got, err := ReadBoundedDeviceMediaBytes(absPath)
		if err != nil || !bytes.Equal(got, pngPayload) {
			t.Fatalf("ReadBoundedDeviceMediaBytes(%q) mismatch: len=%d err=%v", absPath, len(got), err)
		}
	}

	// 2. 跨会话、非图片扩展名与路径穿越引用均必须拒绝。
	for _, bad := range []string{otherRef, txtRef, "media://sess-a/../escape.png", "file:///etc/passwd"} {
		if _, err := store.ResolveAuthorizedDeviceMediaFile("sess-a", bad); err == nil {
			t.Fatalf("expected ResolveAuthorizedDeviceMediaFile to reject %q", bad)
		}
	}

	// 3. 超过 MaxPluginMediaBytes（16 MiB）或不存在的文件在 ReadBoundedDeviceMediaBytes 中必须拒收。
	oversize := filepath.Join(dataDir, "oversize.png")
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxPluginMediaBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := ReadBoundedDeviceMediaBytes(oversize); err == nil {
		t.Fatal("expected ReadBoundedDeviceMediaBytes to reject > 16 MiB file")
	}
	if _, err := ReadBoundedDeviceMediaBytes(filepath.Join(dataDir, "missing.png")); err == nil {
		t.Fatal("expected ReadBoundedDeviceMediaBytes to fail on missing file")
	}
}
