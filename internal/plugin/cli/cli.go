// Package plugincli 实现纯 Go 的 Plume v2 双轨插件开发者命令行工具（plume-plugin），
// 支持 Node+HTML 与 Go 原生二进制双轨，覆盖 init / check / test / build / sign / pack / install / dev / link 全生命周期子命令，
// 零 cgo、零 GUI 依赖。
package plugincli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/storage/atomicfile"
)

// DefaultSDKVersion 是 plume-plugin build 写入 dist/build.json 的默认 SDK 语义版本。
const DefaultSDKVersion = "2.0.0"

// Run 解析并执行 plume-plugin CLI 子命令，返回标准进程退出码（0 表示成功）。
func Run(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}
	cmd := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	var err error
	switch cmd {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "init":
		err = cmdInit(rest, stdout)
	case "check":
		err = cmdCheck(rest, stdout)
	case "test":
		err = cmdTest(rest, stdout, stderr)
	case "build":
		err = cmdBuild(rest, stdout, stderr)
	case "sign":
		err = cmdSign(rest, stdout)
	case "pack":
		err = cmdPack(rest, stdout, stderr)
	case "install":
		err = cmdInstall(rest, stdout)
	case "dev":
		err = cmdDev(rest, stdout, stderr)
	case "link":
		err = cmdLink(rest, stdout)
	default:
		fmt.Fprintf(stderr, "plume-plugin: 未知子命令 %q\n\n", cmd)
		printUsage(stderr)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "plume-plugin %s: %v\n", cmd, err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "用法: plume-plugin <command> [options]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "子命令:")
	fmt.Fprintln(w, "  init [dir]     初始化 v2 插件脚手架（默认 --runtime=node，支持 --runtime=go）")
	fmt.Fprintln(w, "  check [dir]    严格校验 manifest.json、无软链目录树、artifacts/uiAssets SHA-256 与 manifest.sig")
	fmt.Fprintln(w, "  test [dir]     按 runtime 自动运行插件测试（node --test 或 GOWORK=off go test ./...）")
	fmt.Fprintln(w, "  build [dir]    构建/校验双轨产物、扫描 ui/ 回写 uiAssets 与 artifacts SHA-256 并生成 dist/build.json")
	fmt.Fprintln(w, "  sign [dir]     使用 Ed25519 私钥按 v2 签名域生成 manifest.sig（支持 --gen-key）")
	fmt.Fprintln(w, "  pack [dir]     生成确定性防穿越 tar.gz 发布包与 release.json，并输出包 SHA-256")
	fmt.Fprintln(w, "  install [dir]  原子安装至 <DataDir>/local-plugins/<id>（默认 ~/.plume-mygo）")
	fmt.Fprintln(w, "  dev [dir]      执行 build+check+install 并写入本机开发信任记录（支持 --once 或持续监听热重载）")
	fmt.Fprintln(w, "  link [dir]     在 <DataDir>/bin 生成 plume-plugin 可执行入口（Windows 为 .cmd）")
}

func readManifestFromDir(absDir string) (pluginapi.Manifest, []byte, error) {
	manifestPath := filepath.Join(absDir, "manifest.json")
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return pluginapi.Manifest{}, nil, fmt.Errorf("读取 manifest.json 失败：%w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return pluginapi.Manifest{}, nil, errors.New("manifest.json 必须是普通非符号链接文件")
	}
	if info.Size() > pluginapi.MaxManifestBytes {
		return pluginapi.Manifest{}, nil, fmt.Errorf("manifest.json 超过 %d 字节上限", pluginapi.MaxManifestBytes)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return pluginapi.Manifest{}, nil, fmt.Errorf("读取 manifest.json 失败：%w", err)
	}
	m, err := pluginapi.ParseManifest(raw)
	if err != nil {
		return pluginapi.Manifest{}, nil, fmt.Errorf("manifest.json 校验失败：%w", err)
	}
	return m, raw, nil
}

func checkNoSymlinksInTree(rootDir string) error {
	info, err := os.Lstat(rootDir)
	if err != nil {
		return fmt.Errorf("插件目录不可访问：%w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("插件根目录禁止使用符号链接")
	}
	if !info.IsDir() {
		return errors.New("插件路径不是有效目录")
	}
	return filepath.WalkDir(rootDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == rootDir {
			return nil
		}
		rel, err := filepath.Rel(rootDir, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("插件目录禁止包含符号链接：%s", slash)
		}
		if d.IsDir() {
			top := strings.SplitN(slash, "/", 2)[0]
			if top == ".git" || top == "release" {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

func fileSHA256AndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }() // 只读文件句柄收尾关闭
	fi, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !fi.Mode().IsRegular() {
		return "", 0, fmt.Errorf("目标不是普通文件：%s", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func bytesSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return fmt.Errorf("拒绝覆写符号链接或目录：%s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if perm == 0o600 {
		return atomicfile.WritePrivate(path, data)
	}
	tmp, err := os.CreateTemp(dir, ".plume-cli-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName) // 失败路径清理临时文件
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := atomicfile.RenameWithRetry(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func sanitizeSlug(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "plugin"
	}
	if out[0] < 'a' || out[0] > 'z' {
		return "p-" + out
	}
	return out
}
