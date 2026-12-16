// installer_guard.go 封装跨平台安装前目录可写性预检（防 macOS 只读卷/App Translocation）与多文件升级后 .mygo-files 废弃文件清理。
package ota

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkDarwinTargetPath 在触碰文件系统前拦截只读 App Translocation 路径，返回明确迁移提示。
func checkDarwinTargetPath(targetApp string) error {
	slashTarget := filepath.ToSlash(targetApp)
	if strings.Contains(slashTarget, "/AppTranslocation/") {
		return fmt.Errorf("ota/darwin: app is running in read-only App Translocation (%s); move Plume.app to /Applications before updating", targetApp)
	}
	return nil
}

// checkDarwinInstallWritable 在解包前验证 macOS 目标 .app 所在父目录可写，提前拦截只读 DMG 挂载卷。
func checkDarwinInstallWritable(targetApp, parentDir string) error {
	if err := checkDarwinTargetPath(targetApp); err != nil {
		return err
	}
	slashTarget := filepath.ToSlash(targetApp)
	probe, err := os.CreateTemp(parentDir, ".plume-ota-writecheck-*")
	if err != nil {
		if strings.HasPrefix(slashTarget, "/Volumes/") {
			return fmt.Errorf("ota/darwin: target volume is not writable (%w); drag Plume.app to /Applications before updating", err)
		}
		return fmt.Errorf("ota/darwin: target directory %q is not writable: %w", parentDir, err)
	}
	probePath := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probePath)
	return nil
}

// readMygoManifestEntries 读取应用安装目录中的 .mygo-files 条目列表（仅接受安全的单段相对文件名）。
func readMygoManifestEntries(dir string) []string {
	raw, err := os.ReadFile(filepath.Join(dir, ".mygo-files"))
	if err != nil {
		return nil
	}
	lines := strings.Split(string(raw), "\n")
	out := make([]string, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		entry := strings.TrimSpace(line)
		if entry == "" || entry == "." || entry == ".." || entry == ".mygo-files" ||
			strings.ContainsAny(entry, `/\`) {
			continue
		}
		if _, dup := seen[entry]; dup {
			continue
		}
		seen[entry] = struct{}{}
		out = append(out, entry)
	}
	return out
}

// cleanupStaleManifestFiles 在多文件目录升级提交后清理旧 .mygo-files 存在但新包已移除的废弃条目；
// 若目标文件（如 Windows 占用的旧 DLL）无法立即删除，则安全改名为 .old 留待下次启动清理。
func cleanupStaleManifestFiles(targetDir string, prevEntries []string, newFiles []stagedFile, stamp int64, renameFn func(src, dst string) error) {
	if len(prevEntries) == 0 {
		return
	}
	hasNewManifest := false
	newRoots := make(map[string]struct{}, len(newFiles))
	for _, nf := range newFiles {
		if nf.relSlash == ".mygo-files" {
			hasNewManifest = true
		}
		top := nf.relSlash
		if idx := strings.IndexByte(top, '/'); idx > 0 {
			top = top[:idx]
		}
		newRoots[strings.ToLower(top)] = struct{}{}
	}
	// 因为部分单测或单文件包不携带 .mygo-files，所以仅当新包显式包含 .mygo-files 时才按差集清理废弃文件。
	if !hasNewManifest {
		return
	}
	for idx, entry := range prevEntries {
		if _, kept := newRoots[strings.ToLower(entry)]; kept {
			continue
		}
		stalePath := filepath.Join(targetDir, entry)
		if !pathExists(stalePath) {
			continue
		}
		if err := os.RemoveAll(stalePath); err != nil && renameFn != nil {
			// Windows 下旧进程仍映射废弃 DLL/EXE 时允许重命名为 .old，交由下次启动 CleanupPendingOldFiles 回收。
			_ = renameFn(stalePath, chooseWindowsOldPath(stalePath, stamp, 1000+idx))
		}
	}
}
