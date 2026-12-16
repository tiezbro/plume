// process_staging_test.go 验证外部插件 staging 二进制短名命名规则、Node 轨兼容以及升级旧副本安全清理。
package pluginhost

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

func TestStagedNativeBinaryName(t *testing.T) {
	cases := []struct {
		name         string
		pluginID     string
		artifactPath string
		want         string
	}{
		{
			name:         "official_single_word",
			pluginID:     "com.plumeai.antigravity",
			artifactPath: "bin/darwin-arm64/plugin",
			want:         "plume-plugin-antigravity",
		},
		{
			name:         "official_hyphenated",
			pluginID:     "com.plumeai.daily-quote",
			artifactPath: "bin/darwin-arm64/plugin",
			want:         "plume-plugin-daily-quote",
		},
		{
			name:         "windows_exe_preserved",
			pluginID:     "com.plumeai.codex",
			artifactPath: "bin/windows-amd64/plugin.exe",
			want:         "plume-plugin-codex.exe",
		},
		{
			name:         "sanitizes_uppercase_and_symbols",
			pluginID:     "org.demo.My_Tool!!Name",
			artifactPath: "bin/linux-amd64/plugin",
			want:         "plume-plugin-my-tool-name",
		},
		{
			name:         "truncates_overlong_slug",
			pluginID:     "com.example." + strings.Repeat("a", 80),
			artifactPath: "bin/darwin-arm64/plugin",
			want:         "plume-plugin-" + strings.Repeat("a", maxStagedShortNameLen),
		},
		{
			name:         "fallback_when_empty",
			pluginID:     "com.example.---",
			artifactPath: "bin/windows-amd64/plugin.EXE",
			want:         "plume-plugin.exe",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stagedNativeBinaryName(tc.pluginID, tc.artifactPath)
			if got != tc.want {
				t.Fatalf("stagedNativeBinaryName(%q, %q) = %q, want %q", tc.pluginID, tc.artifactPath, got, tc.want)
			}
		})
	}
}

func TestPrepareStagedImageUsesShortNameAndCleansLegacyBinary(t *testing.T) {
	srcRoot := t.TempDir()
	stagingRoot := t.TempDir()

	payload := []byte("#!/bin/sh\necho ok\n")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	artRel := "bin/darwin-arm64/plugin"
	artFull := filepath.Join(srcRoot, filepath.FromSlash(artRel))
	if err := os.MkdirAll(filepath.Dir(artFull), 0o755); err != nil {
		t.Fatalf("mkdir artifact dir: %v", err)
	}
	if err := os.WriteFile(artFull, payload, 0o755); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	cand := &trust.DiscoveredPlugin{
		ID:         "com.plumeai.antigravity",
		DirPath:    srcRoot,
		Generation: "gen-v1",
		Manifest: pluginapi.Manifest{
			ID:      "com.plumeai.antigravity",
			Version: "1.0.0",
			Runtime: pluginapi.RuntimeNativeBin,
		},
		Artifact: pluginapi.Artifact{
			Path:   artRel,
			SHA256: shaHex,
			Size:   int64(len(payload)),
		},
	}

	// 预先在同代际 staging 目录放入旧版只读 plugin 副本，验证升级落盘后会自动回收。
	genDir := filepath.Join(stagingRoot, cand.ID, sanitizePathToken(cand.Generation))
	if err := os.MkdirAll(genDir, 0o700); err != nil {
		t.Fatalf("mkdir genDir: %v", err)
	}
	legacyBin := filepath.Join(genDir, "plugin")
	if err := os.WriteFile(legacyBin, payload, 0o500); err != nil {
		t.Fatalf("seed legacy plugin: %v", err)
	}

	img, err := prepareStagedImage(stagingRoot, cand)
	if err != nil {
		t.Fatalf("prepareStagedImage failed: %v", err)
	}
	if got := filepath.Base(img.StagedPath); got != "plume-plugin-antigravity" {
		t.Fatalf("staged binary basename = %q, want %q", got, "plume-plugin-antigravity")
	}
	if !verifyStagedImage(img) {
		t.Fatalf("verifyStagedImage returned false for %q", img.StagedPath)
	}
	if _, err := os.Lstat(legacyBin); !os.IsNotExist(err) {
		t.Fatalf("expected legacy staged binary to be removed, lstat err=%v", err)
	}

	// 二次调用应直接复用新文件名产物。
	img2, err := prepareStagedImage(stagingRoot, cand)
	if err != nil {
		t.Fatalf("second prepareStagedImage failed: %v", err)
	}
	if img2.StagedPath != img.StagedPath {
		t.Fatalf("reused staged path mismatch: got %q want %q", img2.StagedPath, img.StagedPath)
	}
}

func TestPrepareStagedImageKeepsNodeEntryName(t *testing.T) {
	srcRoot := t.TempDir()
	stagingRoot := t.TempDir()

	script := []byte("export default {};\n")
	sum := sha256.Sum256(script)
	shaHex := hex.EncodeToString(sum[:])

	artRel := "dist/index.mjs"
	artFull := filepath.Join(srcRoot, filepath.FromSlash(artRel))
	if err := os.MkdirAll(filepath.Dir(artFull), 0o755); err != nil {
		t.Fatalf("mkdir dist dir: %v", err)
	}
	if err := os.WriteFile(artFull, script, 0o644); err != nil {
		t.Fatalf("write script: %v", err)
	}

	cand := &trust.DiscoveredPlugin{
		ID:         "com.plumeai.demo-node",
		DirPath:    srcRoot,
		Generation: "gen-node",
		Manifest: pluginapi.Manifest{
			ID:      "com.plumeai.demo-node",
			Version: "1.0.0",
			Runtime: pluginapi.RuntimeNode,
			Artifacts: map[string]pluginapi.Artifact{
				"any": {
					Path:   artRel,
					SHA256: shaHex,
					Size:   int64(len(script)),
				},
			},
		},
	}

	img, err := prepareStagedImage(stagingRoot, cand)
	if err != nil {
		t.Fatalf("prepareStagedImage(node) failed: %v", err)
	}
	if got := filepath.Base(img.StagedPath); got != "index.mjs" {
		t.Fatalf("node staged basename = %q, want index.mjs", got)
	}
}
