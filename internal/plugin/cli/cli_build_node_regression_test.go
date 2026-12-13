package plugincli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestNodeBuildBareToolchainRecompilesSourceAndRejectsErrors(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(t.TempDir(), "fixture")
	if _, stderr, code := runCLI("init", "--id", "com.example.barebuild", dir); code != 0 {
		t.Fatal(stderr)
	}
	sourcePath := filepath.Join(dir, "src", "index.ts")
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	source = append(source, []byte("\nconsole.error('bare-build-source-updated');\n")...)
	if err := os.WriteFile(sourcePath, source, 0600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runCLI("build", dir); code != 0 {
		t.Fatal(stderr)
	}
	bundlePath := filepath.Join(dir, "dist", "index.mjs")
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(bundle, []byte("bare-build-source-updated")) {
		t.Fatal("build reported success without compiling changed source")
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath, []byte("const broken: = ;"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := runCLI("build", dir); code == 0 {
		t.Fatal("invalid TypeScript reported success using stale bundle")
	}
	after, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	afterManifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bundle, after) || !bytes.Equal(manifest, afterManifest) {
		t.Fatal("failed compilation modified valid bundle or manifest")
	}
	if err := os.Remove(bundlePath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath, source, 0600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runCLI("build", dir); code != 0 {
		t.Fatal(stderr)
	}
	if _, stderr, code := runCLI("check", dir); code != 0 {
		t.Fatal(stderr)
	}
}
