// cli_pack_install.go 实现 plume-plugin 的确定性防穿越 pack 归档打包与 local-plugins 原子 install 子命令。
package plugincli

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/infra/platform"
	"plume/internal/infra/storage/atomicfile"
)

type packSummary struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Runtime string `json:"runtime"`
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

func cmdPack(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	outRoot := fs.String("out", "", "output release directory (default <dir>/release/<id>)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	m, _, err := readManifestFromDir(absDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(absDir, "README.md")); err != nil {
		fmt.Fprintln(stderr, "提示：插件目录缺少 README.md，建议补充使用说明后再发布至市场。")
	}

	relDir := strings.TrimSpace(*outRoot)
	if relDir == "" {
		relDir = filepath.Join(absDir, "release", m.ID)
	}
	if err := os.MkdirAll(relDir, 0o700); err != nil {
		return err
	}
	archiveName := fmt.Sprintf("%s-%s.tgz", m.ID, m.Version)
	archivePath := filepath.Join(relDir, archiveName)

	size, sha, err := packPluginTarGz(absDir, archivePath, m)
	if err != nil {
		return err
	}
	sumRaw, err := json.MarshalIndent(packSummary{
		ID:      m.ID,
		Version: m.Version,
		Runtime: string(m.Runtime),
		Archive: archiveName,
		SHA256:  sha,
		Size:    size,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(relDir, "release.json"), append(sumRaw, '\n'), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已打包 %s (size=%d, sha256=%s)\n", archivePath, size, sha)
	return nil
}

func cmdInstall(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dataDir := fs.String("data-dir", platform.DefaultDataDir(), "Plume data directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	dest, _, err := installPluginDir(absDir, *dataDir)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已安装到本地插件目录：%s\n", dest)
	return nil
}

func installPluginDir(absDir, dataDir string) (string, pluginapi.Manifest, error) {
	m, _, err := readManifestFromDir(absDir)
	if err != nil {
		return "", pluginapi.Manifest{}, err
	}
	cleanDataDir := strings.TrimSpace(dataDir)
	if cleanDataDir == "" {
		cleanDataDir = platform.DefaultDataDir()
	}
	localRoot := filepath.Join(filepath.Clean(cleanDataDir), "local-plugins")
	if err := os.MkdirAll(localRoot, 0o700); err != nil {
		return "", pluginapi.Manifest{}, err
	}
	dest := filepath.Join(localRoot, m.ID)
	staging, err := os.MkdirTemp(localRoot, ".stage-"+m.ID+"-*")
	if err != nil {
		return "", pluginapi.Manifest{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }() // 成功重命名后为无操作，失败路径清理临时目录

	if err := copyPluginPayload(absDir, staging, m); err != nil {
		return "", pluginapi.Manifest{}, err
	}
	if err := atomicReplaceDir(staging, dest); err != nil {
		return "", pluginapi.Manifest{}, err
	}
	return dest, m, nil
}

func packPluginTarGz(srcRoot, outPath string, m pluginapi.Manifest) (int64, string, error) {
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return 0, "", err
	}
	files, err := collectPackFiles(srcRoot, absOut, m)
	if err != nil {
		return 0, "", err
	}
	tmpPath := outPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath) // 失败路径清理临时归档文件
		}
	}()
	hasher := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(f, hasher)}
	gz := gzip.NewWriter(cw)
	// 固定 gzip 与 tar 元数据时间戳和属主，保证确定性输出。
	gz.Header.ModTime = time.Unix(0, 0).UTC()
	gz.Header.Name = ""
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)

	epoch := time.Unix(0, 0).UTC()
	for _, rel := range files {
		if err := writeTarEntry(tw, srcRoot, rel, epoch); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()
			return 0, "", err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return 0, "", err
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return 0, "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, "", err
	}
	if err := f.Close(); err != nil {
		return 0, "", err
	}
	if err := atomicfile.RenameWithRetry(tmpPath, outPath); err != nil {
		return 0, "", err
	}
	committed = true
	return cw.n, hex.EncodeToString(hasher.Sum(nil)), nil
}

func writeTarEntry(tw *tar.Writer, srcRoot, rel string, epoch time.Time) error {
	if !pluginapi.IsSafeRelativePath(rel) {
		return fmt.Errorf("拒绝打包非法穿越路径：%s", rel)
	}
	full := filepath.Join(srcRoot, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝打包非法或软链文件：%s", rel)
	}
	mode := int64(0o644)
	if info.Mode()&0o111 != 0 {
		mode = 0o755
	}
	hdr := &tar.Header{
		Name:     rel,
		Typeflag: tar.TypeReg,
		Mode:     mode,
		Size:     info.Size(),
		ModTime:  epoch,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	in, err := os.Open(full)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }() // 只读输入句柄收尾关闭
	_, err = io.Copy(tw, in)
	return err
}

func collectPackFiles(srcRoot, excludeAbs string, m pluginapi.Manifest) ([]string, error) {
	declaredArtifacts := make(map[string]struct{}, len(m.Artifacts))
	for _, art := range m.Artifacts {
		declaredArtifacts[art.Path] = struct{}{}
	}
	var rels []string
	err := filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if excludeAbs != "" {
			if absP, aerr := filepath.Abs(path); aerr == nil && absP == excludeAbs {
				return nil
			}
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		slash := filepath.ToSlash(rel)
		top := strings.SplitN(slash, "/", 2)[0]
		if d.Type()&os.ModeSymlink != 0 {
			if isPackManagedTop(top, slash) {
				return fmt.Errorf("插件包禁止包含符号链接：%s", slash)
			}
			return nil
		}
		if d.IsDir() {
			if top == "dist" && d.Name() == "node_modules" {
				return fmt.Errorf("插件包 dist 目录禁止包含 node_modules：%s", slash)
			}
			if top == ".git" || top == "release" || top == "node_modules" || top == "src" || top == "test" || strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			if (top != "dist" && top != "ui" && top != "skills" && top != "bin") || (top == "bin" && m.Runtime != pluginapi.RuntimeNativeBin) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || d.Name() == ".DS_Store" || !shouldIncludePackFile(slash, top, m.Runtime, declaredArtifacts) {
			return nil
		}
		if top == "dist" && strings.EqualFold(filepath.Ext(d.Name()), ".node") {
			return fmt.Errorf("插件包禁止包含原生 .node 扩展：%s", slash)
		}
		if !pluginapi.IsSafeRelativePath(slash) {
			return fmt.Errorf("插件包存在非法相对路径：%s", slash)
		}
		rels = append(rels, slash)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(rels) == 0 {
		return nil, errors.New("没有可打包的插件产物")
	}
	sort.Strings(rels)
	return rels, nil
}

func isPackManagedTop(top, slash string) bool {
	if top == "dist" || top == "ui" || top == "skills" || top == "bin" {
		return true
	}
	return slash == "manifest.json" || slash == "manifest.sig" || slash == "README.md" || slash == "icon.png" || slash == ".mcp.json"
}

func shouldIncludePackFile(slash, top string, rt pluginapi.RuntimeKind, declaredArtifacts map[string]struct{}) bool {
	if slash == "manifest.json" || slash == "manifest.sig" || slash == "README.md" || slash == "icon.png" || slash == ".mcp.json" || slash == "dist/build.json" {
		return true
	}
	if _, ok := declaredArtifacts[slash]; ok {
		return true
	}
	return top == "ui" || top == "skills" || (top == "bin" && rt == pluginapi.RuntimeNativeBin)
}

func copyPluginPayload(srcRoot, dstRoot string, m pluginapi.Manifest) error {
	files, err := collectPackFiles(srcRoot, "", m)
	if err != nil {
		return err
	}
	for _, rel := range files {
		src := filepath.Join(srcRoot, filepath.FromSlash(rel))
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("拒绝复制非法或软链文件：%s", rel)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if info.Mode()&0o111 != 0 {
			mode = 0o700
		}
		if err := copyRegularFile(src, dst, mode); err != nil {
			return err
		}
	}
	return nil
}

func copyRegularFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }() // 只读输入句柄收尾关闭
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func atomicReplaceDir(staging, dest string) error {
	backup := filepath.Join(filepath.Dir(dest), ".bak-"+filepath.Base(dest))
	_ = os.RemoveAll(backup) // 清理历史中断遗留的同名备份目录
	hasOld := false
	if _, err := os.Stat(dest); err == nil {
		if err := atomicfile.RenameWithRetry(dest, backup); err != nil {
			return err
		}
		hasOld = true
	}
	if err := atomicfile.RenameWithRetry(staging, dest); err != nil {
		if hasOld {
			_ = atomicfile.RenameWithRetry(backup, dest) // 尽力回滚旧目录
		}
		return err
	}
	if hasOld {
		_ = os.RemoveAll(backup) // 替换成功后清理旧备份目录
	}
	return nil
}
