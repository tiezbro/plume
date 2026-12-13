// local_open.go 在交给系统默认应用前解析本地目标，区分可打开的文档与只能定位的程序。
package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"plume/internal/infra/locales"
)

// LocalOpenTarget 保存校验过的真实路径，防止默认应用重新跟随用户输入的软链。
type LocalOpenTarget struct {
	Path   string
	Reveal bool
}

// ResolveLocalOpen 同时检查原名和实际目标。网络、设备、悬空链接与特殊文件均不交给系统。
func ResolveLocalOpen(path string) (LocalOpenTarget, error) {
	if err := checkLocalOpenPath(path); err != nil {
		return LocalOpenTarget{}, err
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return LocalOpenTarget{}, err
	}
	if realPath != path {
		if err := checkLocalOpenPath(realPath); err != nil {
			return LocalOpenTarget{}, err
		}
	}
	info, err := os.Lstat(realPath)
	if err != nil {
		return LocalOpenTarget{}, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return LocalOpenTarget{}, errors.New(locales.PreviewUnsafePathError())
	}
	executable := !info.IsDir() && runtime.GOOS != "windows" && info.Mode().Perm()&0o111 != 0
	return LocalOpenTarget{Path: realPath, Reveal: executable || programName(path) || programName(realPath)}, nil
}

func checkLocalOpenPath(path string) error {
	if !filepath.IsAbs(path) || isUNCLikePath(path) || strings.ContainsRune(path, 0) {
		return errors.New(locales.PreviewUnsafePathError())
	}
	local := filepath.ToSlash(strings.TrimPrefix(path, filepath.VolumeName(path)))
	if local == "/proc" || local == "/sys" || runtime.GOOS == "windows" && strings.Contains(local, ":") {
		return errors.New(locales.PreviewUnsafePathError())
	}
	for part := range strings.SplitSeq(local, "/") {
		ambiguous := runtime.GOOS == "windows" && part != "." && part != ".." && strings.TrimRight(part, ". ") != part
		if IsWindowsReservedDeviceName(part) || ambiguous {
			return errors.New(locales.PreviewUnsafePathError())
		}
	}
	return IsSafeLocalPreviewPath(path, nil)
}

// 跨平台共享同一份清单，避免脚本在安装了对应文件关联的其他系统上被启动。
func programName(path string) bool {
	name := strings.TrimRight(filepath.Base(path), ". ")
	switch strings.ToLower(filepath.Ext(name)) {
	case ".sh", ".bash", ".zsh", ".csh", ".tcsh", ".ksh", ".fish", ".command", ".py", ".pyw", ".pyz",
		".rb", ".pl", ".jar", ".jnlp", ".exe", ".com", ".scr", ".pif", ".bat", ".cmd", ".ps1", ".psm1",
		".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh", ".hta", ".msc", ".msi", ".msix", ".appx", ".lnk",
		".url", ".cpl", ".reg", ".chm", ".app", ".dmg", ".tool", ".scpt", ".scptd", ".applescript",
		".workflow", ".action", ".pkg", ".mpkg", ".terminal", ".fileloc", ".inetloc", ".webloc", ".prefpane",
		".saver", ".osax", ".mobileconfig", ".desktop", ".appimage", ".run":
		return true
	}
	return false
}
