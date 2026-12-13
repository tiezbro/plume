package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEnsureCLILinkIdempotentAndSafe(t *testing.T) {
	dataDir := t.TempDir()
	binDir := t.TempDir()
	binA := filepath.Join(binDir, "plume-bin-a")
	binB := filepath.Join(binDir, "plume-bin-b")
	if err := os.WriteFile(binA, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binB, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 首次创建入口。
	link1, err := EnsureCLILink(dataDir, binA)
	if err != nil {
		t.Fatalf("EnsureCLILink 首次创建失败：%v", err)
	}
	wantPath := filepath.Join(dataDir, "bin", "plume-plugin")
	if runtime.GOOS == "windows" {
		wantPath += ".cmd"
	}
	if link1 != wantPath {
		t.Fatalf("EnsureCLILink 返回路径不匹配：got=%q want=%q", link1, wantPath)
	}
	st1, err := os.Stat(link1)
	if err != nil {
		t.Fatal(err)
	}

	// 2. 相同目标重复调用必须幂等返回且不重写文件。
	link2, err := EnsureCLILink(dataDir, binA)
	if err != nil {
		t.Fatalf("EnsureCLILink 幂等复调失败：%v", err)
	}
	if link2 != link1 {
		t.Fatalf("EnsureCLILink 复调路径不一致：got=%q want=%q", link2, link1)
	}
	st2, err := os.Stat(link2)
	if err != nil {
		t.Fatal(err)
	}
	if !st2.ModTime().Equal(st1.ModTime()) {
		t.Fatalf("EnsureCLILink 幂等调用不应重写文件：before=%v after=%v", st1.ModTime(), st2.ModTime())
	}

	// 3. 切换目标可执行文件应更新入口内容。
	link3, err := EnsureCLILink(dataDir, binB)
	if err != nil || link3 != link1 {
		t.Fatalf("EnsureCLILink 更新目标失败：path=%q err=%v", link3, err)
	}
	raw, err := os.ReadFile(link3)
	if err != nil || !strings.Contains(string(raw), binB) {
		t.Fatalf("EnsureCLILink 未更新至新目标 %q：content=%q err=%v", binB, string(raw), err)
	}

	// 4. 不存在或含非法控制字符的目标必须返回错误，绝不静默吞错。
	if _, err := EnsureCLILink(dataDir, filepath.Join(binDir, "missing-bin")); err == nil {
		t.Fatal("EnsureCLILink 面对不存在的目标必须报错")
	}
	if _, err := EnsureCLILink(dataDir, filepath.Join(binDir, "bad\nbin")); err == nil {
		t.Fatal("EnsureCLILink 面对包含换行符的路径必须报错")
	}

	// 5. POSIX 特殊字符路径防命令注入与已有同目标符号链接幂等放行。
	if runtime.GOOS != "windows" {
		trickyBin := filepath.Join(t.TempDir(), "bin$(id)'test")
		if err := os.WriteFile(trickyBin, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		linkData := t.TempDir()
		shimPath, err := EnsureCLILink(linkData, trickyBin)
		if err != nil {
			t.Fatalf("EnsureCLILink 处理合法特殊字符路径失败：%v", err)
		}
		shimRaw, err := os.ReadFile(shimPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(shimRaw), `'\''`) || strings.Contains(string(shimRaw), `exec "`) {
			t.Fatalf("EnsureCLILink 生成的 sh 脚本必须使用单引号防命令注入：%s", string(shimRaw))
		}
		shimInfo, err := os.Stat(shimPath)
		if err != nil {
			t.Fatal(err)
		}
		if shimInfo.Mode().Perm() != 0o755 {
			t.Fatalf("EnsureCLILink 入口权限应为 0755：got=%o", shimInfo.Mode().Perm())
		}

		symData := t.TempDir()
		if err := os.MkdirAll(filepath.Join(symData, "bin"), 0o700); err != nil {
			t.Fatal(err)
		}
		symLink := filepath.Join(symData, "bin", "plume-plugin")
		if err := os.Symlink(binA, symLink); err != nil {
			t.Fatal(err)
		}
		gotSym, err := EnsureCLILink(symData, binA)
		if err != nil || gotSym != symLink {
			t.Fatalf("EnsureCLILink 对已指向同目标的符号链接应幂等返回：got=%q err=%v", gotSym, err)
		}
	}

	// 6. 验证 PLUME_MYGO_HOME 覆盖 DefaultDataDir，且空 dataDir 走默认目录。
	customHome := filepath.Join(t.TempDir(), "custom-home")
	t.Setenv("PLUME_MYGO_HOME", customHome)
	if got := DefaultDataDir(); got != filepath.Clean(customHome) {
		t.Fatalf("DefaultDataDir 未遵循 PLUME_MYGO_HOME：got=%q want=%q", got, customHome)
	}
	defaultLink, err := EnsureCLILink("", binA)
	if err != nil {
		t.Fatalf("EnsureCLILink 空 dataDir 回退默认目录失败：%v", err)
	}
	wantDefault := filepath.Join(filepath.Clean(customHome), "bin", "plume-plugin")
	if runtime.GOOS == "windows" {
		wantDefault += ".cmd"
	}
	if defaultLink != wantDefault {
		t.Fatalf("EnsureCLILink 空 dataDir 返回路径不匹配：got=%q want=%q", defaultLink, wantDefault)
	}
}
