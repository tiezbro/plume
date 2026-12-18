package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBundledTypeScriptBareEnvironmentDiagnosticsAndDefinition(t *testing.T) {
	node := os.Getenv("PLUME_TEST_MANAGED_NODE")
	if node == "" {
		t.Skip("需要随包资源与已校验托管 Node，打包回归单独运行本测试二进制")
	}
	t.Setenv("PATH", t.TempDir())
	workspace := t.TempDir()
	filePath := filepath.Join(workspace, "index.ts")
	content := "export const answer: number = 'incorrect';\nexport const copy = answer;\n"
	if err := os.WriteFile(filePath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "tsconfig.json"), []byte(`{"compilerOptions":{"strict":true},"include":["*.ts"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(Options{
		StartupTimeout:         20 * time.Second,
		RequestTimeout:         10 * time.Second,
		LookPath:               func(string, Language, ServerCandidate, []string) (string, bool) { return "", false },
		TypeScriptNodeResolver: func(context.Context) (string, error) { return node, nil },
	})
	defer func() {
		if err := manager.CloseAll(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	client, err := manager.Acquire(ctx, workspace, LangTypeScript)
	if err != nil {
		t.Fatalf("bare TypeScript service failed: %v", err)
	}
	if _, err := client.SyncDocument(ctx, filePath, content, false); err != nil {
		t.Fatal(err)
	}
	diagnostics, updated := client.WaitDiagnostics(ctx, filePath, 0, 15*time.Second)
	found := false
	for _, diag := range diagnostics {
		if strings.Contains(diag.Message, "not assignable") {
			found = true
		}
	}
	if !updated || !found {
		t.Fatalf("real TypeScript diagnostic missing: %+v", diagnostics)
	}
	locations, err := client.Definition(ctx, filePath, content, Position{Line: 1, Character: 21})
	if err != nil || len(locations) != 1 || locations[0].Range.Start.Line != 0 {
		t.Fatalf("real definition=%+v err=%v", locations, err)
	}
	t.Logf("real bundled TypeScript returned %d diagnostics and definition line %d with empty PATH", len(diagnostics), locations[0].Range.Start.Line)
}

func TestBundledTypeScriptRejectsMissingAndModifiedResources(t *testing.T) {
	root := t.TempDir()
	if err := verifyBundledTypeScript(root); err == nil {
		t.Fatal("accepted missing resources")
	}
	for _, name := range []string{"typescript", "typescript-language-server"} {
		dir := filepath.Join(root, name, "lib")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cli.mjs"), []byte("modified"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := verifyBundledTypeScript(root); err == nil {
		t.Fatal("accepted modified resources")
	}
}

func TestBundledTypeScriptRootResolvesDarwinBundleAndLinuxSymlink(t *testing.T) {
	base := t.TempDir()

	// macOS .app：Contents/MacOS/Plume -> Contents/Resources/tools/typescript/node_modules
	macExe := filepath.Join(base, "Plume.app", "Contents", "MacOS", "Plume")
	if err := os.MkdirAll(filepath.Dir(macExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(macExe, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantMac := filepath.Join(base, "Plume.app", "Contents", "Resources", "tools", "typescript", "node_modules")
	if resolvedBase, err := filepath.EvalSymlinks(base); err == nil {
		wantMac = filepath.Join(resolvedBase, "Plume.app", "Contents", "Resources", "tools", "typescript", "node_modules")
	}
	if got := bundledTypeScriptRootForExecutable(macExe, "darwin"); got != wantMac {
		t.Fatalf("macOS bundle root=%q want=%q", got, wantMac)
	}

	// Linux .deb / install.sh 经 /usr/bin/plume 符号链接启动 -> 解析到真实 /opt/plume 目录
	optBin := filepath.Join(base, "opt", "plume", "plume")
	usrBin := filepath.Join(base, "usr", "bin", "plume")
	if err := os.MkdirAll(filepath.Dir(optBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(usrBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(optBin, []byte("elf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(optBin, usrBin); err != nil {
		t.Fatal(err)
	}
	wantLinux := filepath.Join(filepath.Dir(optBin), "tools", "typescript", "node_modules")
	if resolvedOpt, err := filepath.EvalSymlinks(optBin); err == nil {
		wantLinux = filepath.Join(filepath.Dir(resolvedOpt), "tools", "typescript", "node_modules")
	}
	if got := bundledTypeScriptRootForExecutable(usrBin, "linux"); got != wantLinux {
		t.Fatalf("Linux symlink root=%q want=%q", got, wantLinux)
	}
}
