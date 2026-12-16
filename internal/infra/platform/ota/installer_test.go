package ota

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"plume/internal/infra/storage/atomicfile"
)

func buildTestTarZstPackage(t *testing.T, srcPath string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "update.tar.zst")
	if _, _, err := WriteDeterministicTarZstdFile(srcPath, dst); err != nil {
		t.Fatalf("WriteDeterministicTarZstdFile failed: %v", err)
	}
	return dst
}

func TestDarwinBundleInstallerReplaceAndRollback(t *testing.T) {
	sandbox := t.TempDir()
	targetApp := filepath.Join(sandbox, "Plume.app")
	makeBundle := func(root, marker string) {
		if err := os.MkdirAll(filepath.Join(root, "Contents", "MacOS"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "Contents", "Info.plist"), []byte("<plist>"+marker+"</plist>"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "Contents", "MacOS", "Plume"), []byte("bin-"+marker), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	makeBundle(targetApp, "v0.1.0")

	newSrc := filepath.Join(t.TempDir(), "Plume.app")
	makeBundle(newSrc, "v0.1.1")
	pkgPath := buildTestTarZstPackage(t, newSrc)

	// 1. codesign 验签失败时拒绝替换且原 .app 完好。
	errSign := installDarwinBundle(context.Background(), InstallRequest{
		TargetPath:    targetApp,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "stage-sign"),
	}, installerHooks{
		verifyCodeSign: func(string) error { return errors.New("invalid code signature") },
		rename:         atomicfile.RenameWithRetry,
	})
	if errSign == nil || !strings.Contains(errSign.Error(), "codesign") {
		t.Fatalf("codesign 失败必须拦截替换，got=%v", errSign)
	}
	gotOrig, _ := os.ReadFile(filepath.Join(targetApp, "Contents", "MacOS", "Plume"))
	if string(gotOrig) != "bin-v0.1.0" {
		t.Fatalf("codesign 失败后原 .app 不可被修改，got=%q", string(gotOrig))
	}

	// 2. 在备份为 .prev 之后、原子替换 targetApp 时注入故障 -> 必须自动从 .prev 完整回滚。
	var injected atomic.Bool
	errRB := installDarwinBundle(context.Background(), InstallRequest{
		TargetPath:    targetApp,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "stage-rb"),
	}, installerHooks{
		verifyCodeSign: func(string) error { return nil },
		rename: func(src, dst string) error {
			if dst == targetApp && !strings.HasSuffix(src, ".prev") && !injected.Swap(true) {
				return errors.New("simulated rename failure")
			}
			return atomicfile.RenameWithRetry(src, dst)
		},
	})
	if errRB == nil {
		t.Fatal("注入替换故障必须返回错误")
	}
	gotAfterRB, err := os.ReadFile(filepath.Join(targetApp, "Contents", "MacOS", "Plume"))
	if err != nil || string(gotAfterRB) != "bin-v0.1.0" {
		t.Fatalf("替换失败后必须回滚恢复旧版 .app，got=%q err=%v", string(gotAfterRB), err)
	}
	if pathExists(targetApp + ".prev") {
		t.Fatal("回滚完成后不应遗留 .prev 备份目录")
	}

	// 3. 正常原子替换并触发热重启钩子。
	var launched string
	errOK := installDarwinBundle(context.Background(), InstallRequest{
		TargetPath:    targetApp,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "stage-ok"),
		Relaunch:      true,
	}, installerHooks{
		verifyCodeSign: func(string) error { return nil },
		launchProcess: func(path string, _ []string) error {
			launched = path
			return nil
		},
		rename: atomicfile.RenameWithRetry,
	})
	if errOK != nil {
		t.Fatalf("macOS 正常原子替换失败: %v", errOK)
	}
	gotNew, _ := os.ReadFile(filepath.Join(targetApp, "Contents", "MacOS", "Plume"))
	if string(gotNew) != "bin-v0.1.1" || launched != targetApp {
		t.Fatalf("替换或重启结果异常: content=%q launched=%q", string(gotNew), launched)
	}
}

func TestWindowsDirectoryInstallerOldRenameRollbackAndCleanup(t *testing.T) {
	sandbox := t.TempDir()
	targetDir := filepath.Join(sandbox, "PlumeWin")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "Plume.exe"), []byte("win-exe-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "plume-plugin.exe"), []byte("win-cli-v1"), 0o755); err != nil {
		t.Fatal(err)
	}

	newSrc := filepath.Join(t.TempDir(), "PlumeWinNew")
	if err := os.MkdirAll(newSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSrc, "Plume.exe"), []byte("win-exe-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSrc, "plume-plugin.exe"), []byte("win-cli-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	pkgPath := buildTestTarZstPackage(t, newSrc)

	// 1. 第一个文件 Plume.exe 替换完成后，替换第二个文件 plume-plugin.exe 失败 -> 必须逆序全部回滚恢复 v1。
	cliTarget := filepath.Join(targetDir, "plume-plugin.exe")
	var failedOnce atomic.Bool
	errRB := installWindowsDirectory(context.Background(), InstallRequest{
		TargetPath:    targetDir,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "win-stage-rb"),
	}, installerHooks{
		rename: func(src, dst string) error {
			if dst == cliTarget && !strings.HasSuffix(src, ".old") && !failedOnce.Swap(true) {
				return errors.New("simulated locked helper exe")
			}
			return atomicfile.RenameWithRetry(src, dst)
		},
	})
	if errRB == nil {
		t.Fatal("第二个文件替换失败必须报错")
	}
	gotMain, _ := os.ReadFile(filepath.Join(targetDir, "Plume.exe"))
	gotCLI, _ := os.ReadFile(cliTarget)
	if string(gotMain) != "win-exe-v1" || string(gotCLI) != "win-cli-v1" {
		t.Fatalf("Windows 事务回滚未完整恢复全部原文件: main=%q cli=%q", string(gotMain), string(gotCLI))
	}

	// 2. 正常替换 -> 旧文件保留为 .old，新文件落位，触发无黑框重启，且启动期 CleanupPendingOldFilesInDir 清理 .old。
	var launchedExe string
	errOK := installWindowsDirectory(context.Background(), InstallRequest{
		TargetPath:    targetDir,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "win-stage-ok"),
		Relaunch:      true,
	}, installerHooks{
		launchProcess: func(exe string, _ []string) error {
			launchedExe = exe
			return nil
		},
		rename: atomicfile.RenameWithRetry,
	})
	if errOK != nil {
		t.Fatalf("Windows 原子替换失败: %v", errOK)
	}
	gotMain, _ = os.ReadFile(filepath.Join(targetDir, "Plume.exe"))
	gotCLI, _ = os.ReadFile(cliTarget)
	if string(gotMain) != "win-exe-v2" || string(gotCLI) != "win-cli-v2" {
		t.Fatalf("Windows 新版本文件未正确落位: main=%q cli=%q", string(gotMain), string(gotCLI))
	}
	if launchedExe != filepath.Join(targetDir, "Plume.exe") {
		t.Fatalf("Windows 重启目标路径不符: %q", launchedExe)
	}
	if !pathExists(filepath.Join(targetDir, "Plume.exe.old")) || !pathExists(filepath.Join(targetDir, "plume-plugin.exe.old")) {
		t.Fatal("Windows 替换后应保留 .old 备份供运行中进程安全退出后清理")
	}
	if err := CleanupPendingOldFilesInDir(targetDir); err != nil {
		t.Fatalf("CleanupPendingOldFilesInDir failed: %v", err)
	}
	if pathExists(filepath.Join(targetDir, "Plume.exe.old")) || pathExists(filepath.Join(targetDir, "plume-plugin.exe.old")) {
		t.Fatal("CleanupPendingOldFilesInDir 必须清除残留 .old 文件")
	}
}

func TestLinuxAppImageInstallerReplaceMode0755AndRollback(t *testing.T) {
	sandbox := t.TempDir()
	appImage := filepath.Join(sandbox, "Plume-x86_64.AppImage")
	if err := os.WriteFile(appImage, []byte("ELF-appimage-v1"), 0o755); err != nil {
		t.Fatal(err)
	}

	newBin := filepath.Join(t.TempDir(), "Plume-new.AppImage")
	if err := os.WriteFile(newBin, []byte("ELF-appimage-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	pkgPath := buildTestTarZstPackage(t, newBin)

	// 1. 注入原子替换失败 -> 必须回滚恢复原 AppImage。
	var injected atomic.Bool
	errRB := installLinuxTarget(context.Background(), InstallRequest{
		TargetPath:    filepath.Join(sandbox, "unused"),
		AppImagePath:  appImage,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "linux-stage-rb"),
	}, installerHooks{
		rename: func(src, dst string) error {
			if dst == appImage && !strings.HasSuffix(src, ".prev") && !injected.Swap(true) {
				return errors.New("simulated linux rename failure")
			}
			return atomicfile.RenameWithRetry(src, dst)
		},
	})
	if errRB == nil {
		t.Fatal("Linux 注入替换失败必须返回错误")
	}
	gotOrig, _ := os.ReadFile(appImage)
	if string(gotOrig) != "ELF-appimage-v1" {
		t.Fatalf("Linux 替换失败后必须回滚原 AppImage，got=%q", string(gotOrig))
	}

	// 2. 正常替换 -> 保留 0755 权限并触发热重启。
	var launched string
	errOK := installLinuxTarget(context.Background(), InstallRequest{
		TargetPath:    filepath.Join(sandbox, "unused"),
		AppImagePath:  appImage,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "linux-stage-ok"),
		Relaunch:      true,
	}, installerHooks{
		launchProcess: func(p string, _ []string) error {
			launched = p
			return nil
		},
		rename: atomicfile.RenameWithRetry,
	})
	if errOK != nil {
		t.Fatalf("Linux AppImage 替换失败: %v", errOK)
	}
	gotNew, _ := os.ReadFile(appImage)
	info, err := os.Stat(appImage)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotNew) != "ELF-appimage-v2" || info.Mode().Perm()&0o111 == 0 || launched != appImage {
		t.Fatalf("Linux 替换结果异常: content=%q mode=%o launched=%q", string(gotNew), info.Mode().Perm(), launched)
	}
}

func TestDarwinInstallerRejectsAppTranslocation(t *testing.T) {
	err := installDarwinBundle(context.Background(), InstallRequest{
		TargetPath:    "/private/var/folders/xx/T/AppTranslocation/ABC123/d/Plume.app",
		PackagePath:   filepath.Join(t.TempDir(), "unused.tar.zst"),
		PackageFormat: FormatTarZstd,
	}, installerHooks{rename: atomicfile.RenameWithRetry})
	if err == nil || !strings.Contains(err.Error(), "App Translocation") {
		t.Fatalf("App Translocation 路径应在解包前被拦截，got=%v", err)
	}
}

func TestWindowsDirectoryInstallerRemovesStaleManifestFiles(t *testing.T) {
	sandbox := t.TempDir()
	targetDir := filepath.Join(sandbox, "Plume")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "Plume.exe"), []byte("exe-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "legacy.dll"), []byte("old-dll"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, ".mygo-files"), []byte("Plume.exe\nlegacy.dll\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	newSrc := filepath.Join(t.TempDir(), "win-v2")
	if err := os.MkdirAll(newSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSrc, "Plume.exe"), []byte("exe-v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newSrc, ".mygo-files"), []byte("Plume.exe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgPath := buildTestTarZstPackage(t, newSrc)

	if err := installWindowsDirectory(context.Background(), InstallRequest{
		TargetPath:    targetDir,
		PackagePath:   pkgPath,
		PackageFormat: FormatTarZstd,
		WorkDir:       filepath.Join(sandbox, "stage"),
	}, installerHooks{rename: atomicfile.RenameWithRetry}); err != nil {
		t.Fatalf("installWindowsDirectory failed: %v", err)
	}
	if pathExists(filepath.Join(targetDir, "legacy.dll")) {
		t.Fatal("新 .mygo-files 已移除的旧文件 legacy.dll 必须在提交后清理")
	}
	if got, _ := os.ReadFile(filepath.Join(targetDir, "Plume.exe")); string(got) != "exe-v2" {
		t.Fatalf("Plume.exe 未更新为 v2，got=%q", string(got))
	}
}
