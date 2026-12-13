// cli_link.go 负责 Plume 默认数据目录解析与 plume-plugin 可执行入口脚本的幂等原子链接，
// 核心入口为 DefaultDataDir 与 EnsureCLILink。
package platform

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"plume/internal/infra/storage/atomicfile"
)

// DefaultDataDir 解析 Plume 运行数据目录：优先取 PLUME_MYGO_HOME 环境变量，
// 未设置时回退至 ~/.plume-mygo（若无法获取用户主目录则返回相对路径 .plume-mygo）。
func DefaultDataDir() string {
	if env := strings.TrimSpace(os.Getenv("PLUME_MYGO_HOME")); env != "" {
		return filepath.Clean(env)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".plume-mygo"
	}
	return filepath.Join(home, ".plume-mygo")
}

// EnsureCLILink 在 <dataDir>/bin 下幂等创建或更新 plume-plugin 可执行入口
// （POSIX 为安全单引号封装脚本 0755，Windows 为 plume-plugin.cmd 批处理包装脚本）。
// 当 dataDir 为空时默认使用 DefaultDataDir()，当 targetBinary 为空时默认使用 os.Executable()。
// 若目标入口已指向同一可执行文件则幂等返回路径，绝不静默吞错。
func EnsureCLILink(dataDir, targetBinary string) (string, error) {
	cleanDataDir := strings.TrimSpace(dataDir)
	if cleanDataDir == "" {
		cleanDataDir = DefaultDataDir()
	}
	exe := strings.TrimSpace(targetBinary)
	if exe == "" {
		self, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("获取当前可执行文件路径失败：%w", err)
		}
		exe = self
	}
	absExe, err := filepath.Abs(exe)
	if err != nil {
		return "", fmt.Errorf("解析可执行文件路径失败：%w", err)
	}
	if strings.ContainsAny(absExe, "\r\n\x00") {
		return "", errors.New("可执行文件路径包含非法控制字符")
	}
	exeInfo, err := os.Stat(absExe)
	if err != nil {
		return "", fmt.Errorf("可执行文件不可访问 %q：%w", absExe, err)
	}
	if !exeInfo.Mode().IsRegular() {
		return "", fmt.Errorf("可执行文件路径不是普通文件：%q", absExe)
	}

	binDir := filepath.Join(filepath.Clean(cleanDataDir), "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", fmt.Errorf("创建 CLI 入口目录失败：%w", err)
	}

	var shimPath, shimContent string
	var perm os.FileMode
	if runtime.GOOS == "windows" {
		if strings.ContainsAny(absExe, "\"&|<>%!^") {
			return "", errors.New("Windows 可执行文件路径包含不安全的批处理元字符")
		}
		shimPath = filepath.Join(binDir, "plume-plugin.cmd")
		shimContent = fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", absExe)
		perm = 0o755
	} else {
		shimPath = filepath.Join(binDir, "plume-plugin")
		shimContent = fmt.Sprintf("#!/usr/bin/env sh\nexec %s \"$@\"\n", posixShellSingleQuote(absExe))
		perm = 0o755
	}

	if info, err := os.Lstat(shimPath); err == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			linkTarget, rerr := os.Readlink(shimPath)
			if rerr != nil {
				return "", fmt.Errorf("读取已有符号链接失败：%w", rerr)
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(binDir, linkTarget)
			}
			if filepath.Clean(linkTarget) == filepath.Clean(absExe) {
				return shimPath, nil
			}
		case info.Mode().IsRegular():
			existing, rerr := os.ReadFile(shimPath)
			if rerr != nil {
				return "", fmt.Errorf("读取已有 CLI 入口失败：%w", rerr)
			}
			if bytes.Equal(existing, []byte(shimContent)) {
				if runtime.GOOS != "windows" && info.Mode().Perm() != perm {
					if cerr := os.Chmod(shimPath, perm); cerr != nil {
						return "", fmt.Errorf("修复 CLI 入口权限失败：%w", cerr)
					}
				}
				return shimPath, nil
			}
		default:
			return "", fmt.Errorf("目标 CLI 入口路径已被非普通文件占用：%q", shimPath)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查 CLI 入口路径失败：%w", err)
	}

	if err := writeShimAtomic(shimPath, []byte(shimContent), perm); err != nil {
		return "", fmt.Errorf("写入 CLI 入口失败：%w", err)
	}
	return shimPath, nil
}

func writeShimAtomic(shimPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(shimPath)
	tmp, err := os.CreateTemp(dir, ".plume-plugin-link-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName) // 失败路径清理临时包装脚本
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // 已持有主写入错误，关闭句柄仅作资源释放
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close() // 已持有刷盘错误，关闭句柄仅作资源释放
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := atomicfile.RenameWithRetry(tmpName, shimPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func posixShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
