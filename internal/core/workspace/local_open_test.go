package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveLocalOpen(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mode   os.FileMode
		reveal bool
	}{
		{"note.txt", 0o600, false}, {"demo.png", 0o600, false}, {"main.go", 0o600, false},
		{"start.SH", 0o600, true}, {"start.command", 0o600, true}, {"run.ps1", 0o600, true},
		{"start.bat", 0o600, true}, {"run.py", 0o600, true}, {"open.desktop", 0o600, true},
		{"install.EXE", 0o600, true}, {"installer.pkg", 0o600, true}, {"link.lnk", 0o600, true},
		{"program", 0o700, runtime.GOOS != "windows"}, {"exec.txt", 0o700, runtime.GOOS != "windows"},
		{"Empty.app", os.ModeDir, true}, {"folder", os.ModeDir, false},
	} {
		path := filepath.Join(dir, tc.name)
		if tc.mode.IsDir() {
			err = os.Mkdir(path, 0o700)
		} else {
			err = os.WriteFile(path, nil, tc.mode)
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := ResolveLocalOpen(path)
		if err != nil || got.Reveal != tc.reveal || got.Path != path {
			t.Errorf("%s 的默认打开分派错误：%+v，err=%v", tc.name, got, err)
		}
	}
	for _, path := range []string{"", "file.txt", "/dev/null", "/sys", "/proc", `\\host\share\readme`, `\\.\device`, "//host/share", filepath.Join(dir, "missing"), filepath.Join(dir, "NUL.txt"), filepath.Join(dir, "file.txt:stream"), dir + "\x00"} {
		if _, err := ResolveLocalOpen(path); err == nil {
			t.Errorf("意外允许打开 %q", path)
		}
	}
}

func TestResolveLocalOpenLinks(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		link, destination string
		reveal            bool
	}{
		{"disguised.txt", "runner.sh", true},
		{"runner.command", "note.txt", true},
		{"photo.png", "picture.png", false},
	} {
		link, dst := filepath.Join(dir, tc.link), filepath.Join(dir, tc.destination)
		if err := os.WriteFile(dst, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dst, link); err != nil {
			if runtime.GOOS == "windows" && os.IsPermission(err) {
				t.Skip(err)
			}
			t.Fatal(err)
		}
		got, err := ResolveLocalOpen(link)
		if err != nil || got.Path != dst || got.Reveal != tc.reveal {
			t.Errorf("软链 %s 解析错误：%+v，err=%v", tc.link, got, err)
		}
		if err := os.Remove(dst); err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveLocalOpen(link); err == nil {
			t.Fatal("悬空软链不能交给默认应用")
		}
	}
}
