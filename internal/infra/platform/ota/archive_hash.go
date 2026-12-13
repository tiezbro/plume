// archive_hash.go 实现跨平台确定性基线归一化打包、SHA-256 指纹计算及安全流式解包（支持 Tar 与 Tar+Zstd）。
package ota

import (
	"archive/tar"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"plume/internal/infra/storage/atomicfile"
)

const (
	// deterministicSingleFileEntry 是单二进制归一化为确定性 Tar 时使用的固定虚拟路径，
	// 保证不同本地文件名（如重命名后的 AppImage）与发版基线保持哈希一致。
	deterministicSingleFileEntry = "__plume_single_binary__"
	maxExtractEntries            = 100000
	archiveIOBufSize             = 256 << 10
)

var deterministicModTime = time.Unix(0, 0).UTC()

// NormalizeResult 汇总确定性归一化打包产出的摘要与体积信息。
type NormalizeResult struct {
	SHA256 string
	Size   int64
}

// ComputeBaselineHash 对本地已安装应用（macOS .app 目录、Windows 应用目录或 Linux 单二进制）
// 执行确定性归一化并直接流式计算基线 SHA-256 与规范流字节数，不落盘临时文件。
func ComputeBaselineHash(srcPath string) (NormalizeResult, error) {
	return WriteDeterministicTar(io.Discard, srcPath)
}

// NormalizeToTarFile 将源目录或单文件归一化写入未压缩确定性 Tar 文件（经原子重命名落位）。
func NormalizeToTarFile(srcPath, dstPath string) (NormalizeResult, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create parent dir: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", dstPath, time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create temp tar: %w", err)
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(f, archiveIOBufSize)
	res, err := WriteDeterministicTar(bw, srcPath)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return NormalizeResult{}, err
	}
	if err := atomicfile.RenameWithRetry(tmpPath, dstPath); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: commit normalized tar: %w", err)
	}
	cleaned = true
	return res, nil
}

// WriteDeterministicTarZstdFile 将源目录或单文件压缩为确定性 .tar.zst 分发包，
// 同时返回内层规范 Tar 摘要（供差分基线与目标校验）和外层 .tar.zst 压缩包摘要。
func WriteDeterministicTarZstdFile(srcPath, dstPath string) (canonical NormalizeResult, compressed NormalizeResult, err error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: create parent dir: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", dstPath, time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: create temp tar.zst: %w", err)
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpPath)
		}
	}()

	compHash := sha256.New()
	compCounter := &countingWriter{}
	outW := io.MultiWriter(f, compHash, compCounter)

	zw, err := zstd.NewWriter(outW,
		zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
		zstd.WithEncoderConcurrency(1),
	)
	if err != nil {
		_ = f.Close()
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: init zstd writer: %w", err)
	}

	canonical, writeErr := WriteDeterministicTar(zw, srcPath)
	closeZErr := zw.Close()
	syncErr := f.Sync()
	closeFErr := f.Close()
	if writeErr != nil {
		return NormalizeResult{}, NormalizeResult{}, writeErr
	}
	if closeZErr != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: close zstd writer: %w", closeZErr)
	}
	if syncErr != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: sync tar.zst: %w", syncErr)
	}
	if closeFErr != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: close tar.zst: %w", closeFErr)
	}
	if err := atomicfile.RenameWithRetry(tmpPath, dstPath); err != nil {
		return NormalizeResult{}, NormalizeResult{}, fmt.Errorf("ota: commit tar.zst: %w", err)
	}
	cleaned = true
	compressed = NormalizeResult{
		SHA256: hex.EncodeToString(compHash.Sum(nil)),
		Size:   compCounter.n,
	}
	return canonical, compressed, nil
}

// WriteDeterministicTar 将源目录树或单二进制写入确定性规范 Tar 流，并返回整条 Tar 流的 SHA-256 与字节长度。
//
// 归一化不变量：
//   - 全部条目按 POSIX 相对路径严格字典序排列；
//   - 过滤平台瞬态杂项（.DS_Store、更新遗留的 .old / .prev / .part / .meta / .mygo-update-*）；
//   - 统一归零 ModTime / Uid / Gid / Uname / Gname，权限归一化为 0755 / 0644 / 0777；
//   - 单文件二进制统一映射为固定条目名，保证跨目录与跨文件名基线哈希完全一致。
func WriteDeterministicTar(w io.Writer, srcPath string) (NormalizeResult, error) {
	info, err := os.Lstat(srcPath)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: stat baseline source %s: %w", srcPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(srcPath)
		if rerr != nil {
			return NormalizeResult{}, fmt.Errorf("ota: resolve symlink %s: %w", srcPath, rerr)
		}
		srcPath = resolved
		info, err = os.Stat(srcPath)
		if err != nil {
			return NormalizeResult{}, fmt.Errorf("ota: stat resolved source %s: %w", srcPath, err)
		}
	}

	h := sha256.New()
	counter := &countingWriter{}
	tw := tar.NewWriter(io.MultiWriter(w, h, counter))

	if info.IsDir() {
		if err := writeDeterministicDir(tw, srcPath); err != nil {
			_ = tw.Close()
			return NormalizeResult{}, err
		}
	} else {
		if err := writeDeterministicSingleFile(tw, srcPath, info); err != nil {
			_ = tw.Close()
			return NormalizeResult{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: close deterministic tar: %w", err)
	}
	return NormalizeResult{
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Size:   counter.n,
	}, nil
}

type tarEntrySpec struct {
	relSlash string
	fullPath string
	info     fs.FileInfo
}

func writeDeterministicDir(tw *tar.Writer, root string) error {
	var entries []tarEntrySpec
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if shouldSkipBaselineEntry(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		// 因为 Windows NSIS 原生安装会在应用根目录额外生成 Uninstall.exe，而发版 OTA 基线归档与便携包不含该文件，
		// 所以此处跳过顶层 Uninstall.exe，保证原生安装目录与发版清单基线哈希一致以命中差分补丁。
		if strings.EqualFold(relSlash, "Uninstall.exe") {
			return nil
		}
		info, ierr := os.Lstat(p)
		if ierr != nil {
			return ierr
		}
		entries = append(entries, tarEntrySpec{
			relSlash: relSlash,
			fullPath: p,
			info:     info,
		})
		return nil
	})
	if walkErr != nil {
		return fmt.Errorf("ota: walk baseline dir %s: %w", root, walkErr)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].relSlash < entries[j].relSlash
	})
	buf := make([]byte, archiveIOBufSize)
	for _, e := range entries {
		if err := writeDeterministicEntry(tw, e, buf); err != nil {
			return err
		}
	}
	return nil
}

func writeDeterministicSingleFile(tw *tar.Writer, filePath string, info fs.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("ota: baseline source %s is neither directory nor regular file", filePath)
	}
	buf := make([]byte, archiveIOBufSize)
	return writeDeterministicEntry(tw, tarEntrySpec{
		relSlash: deterministicSingleFileEntry,
		fullPath: filePath,
		info:     info,
	}, buf)
}

func writeDeterministicEntry(tw *tar.Writer, e tarEntrySpec, buf []byte) error {
	mode := e.info.Mode()
	hdr := &tar.Header{
		Name:    e.relSlash,
		ModTime: deterministicModTime,
		Format:  tar.FormatPAX,
	}
	switch {
	case mode.IsDir():
		hdr.Typeflag = tar.TypeDir
		hdr.Mode = 0o755
		hdr.Size = 0
		return tw.WriteHeader(hdr)
	case mode&os.ModeSymlink != 0:
		target, err := os.Readlink(e.fullPath)
		if err != nil {
			return fmt.Errorf("ota: readlink %s: %w", e.fullPath, err)
		}
		hdr.Typeflag = tar.TypeSymlink
		hdr.Linkname = filepath.ToSlash(target)
		hdr.Mode = 0o777
		hdr.Size = 0
		return tw.WriteHeader(hdr)
	case mode.IsRegular():
		hdr.Typeflag = tar.TypeReg
		hdr.Mode = normalizeFileMode(mode)
		hdr.Size = e.info.Size()
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(e.fullPath)
		if err != nil {
			return fmt.Errorf("ota: open %s: %w", e.fullPath, err)
		}
		defer f.Close()
		if _, err := io.CopyBuffer(tw, f, buf); err != nil {
			return fmt.Errorf("ota: copy %s: %w", e.fullPath, err)
		}
		return nil
	default:
		return nil
	}
}

func normalizeFileMode(m fs.FileMode) int64 {
	if m&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

// shouldSkipBaselineEntry 跳过操作系统杂项文件与更新事务产生的瞬态备份残片，
// 确保不同机器或经历过历史更新的目录与发版纯净基线哈希严格一致。
func shouldSkipBaselineEntry(name string) bool {
	switch name {
	case ".DS_Store", "Thumbs.db", "desktop.ini":
		return true
	}
	if strings.HasPrefix(name, ".mygo-update-") || strings.HasPrefix(name, ".plume-ota-") {
		return true
	}
	if strings.HasSuffix(name, ".old") || strings.HasSuffix(name, ".prev") {
		return true
	}
	return false
}

// DecompressTarZstdToFile 将已验签的 .tar.zst 压缩包流式解压为未压缩确定性 Tar 文件，
// 同时计算解压后规范 Tar 流的 SHA-256 与字节长度。
func DecompressTarZstdToFile(srcZstPath, dstTarPath string) (NormalizeResult, error) {
	in, err := os.Open(srcZstPath)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: open tar.zst: %w", err)
	}
	defer in.Close()

	zr, err := zstd.NewReader(in, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: init zstd reader: %w", err)
	}
	defer zr.Close()

	if err := os.MkdirAll(filepath.Dir(dstTarPath), 0o755); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create parent dir: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", dstTarPath, time.Now().UnixNano())
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create temp extracted tar: %w", err)
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	limited := io.LimitReader(zr, MaxArtifactBytes+1)
	n, copyErr := io.Copy(io.MultiWriter(out, h), limited)
	if copyErr == nil && n > MaxArtifactBytes {
		copyErr = errors.New("ota: decompressed tar exceeds max artifact limit")
	}
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return NormalizeResult{}, fmt.Errorf("ota: decompress tar.zst: %w", copyErr)
	}
	if syncErr != nil {
		return NormalizeResult{}, fmt.Errorf("ota: sync extracted tar: %w", syncErr)
	}
	if closeErr != nil {
		return NormalizeResult{}, fmt.Errorf("ota: close extracted tar: %w", closeErr)
	}
	if err := atomicfile.RenameWithRetry(tmpPath, dstTarPath); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: commit extracted tar: %w", err)
	}
	cleaned = true
	return NormalizeResult{
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Size:   n,
	}, nil
}

// ExtractPackage 解包已验签的确定性 Tar 或 .tar.zst 到目标 staging 目录，并返回是否属于单二进制包。
// 单二进制包会解出为 dstDir/__plume_single_binary__，由安装器直接原子替换目标可执行文件。
func ExtractPackage(pkgPath string, format ArchiveFormat, dstDir string) (singleBinaryPath string, err error) {
	f, err := os.Open(pkgPath)
	if err != nil {
		return "", fmt.Errorf("ota: open package %s: %w", pkgPath, err)
	}
	defer f.Close()

	var reader io.Reader = f
	if format == FormatTarZstd || (format == "" && strings.HasSuffix(strings.ToLower(pkgPath), ".zst")) {
		zr, zerr := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if zerr != nil {
			return "", fmt.Errorf("ota: open zstd package: %w", zerr)
		}
		defer zr.Close()
		reader = zr
	}
	return ExtractDeterministicTar(reader, dstDir)
}

// ExtractDeterministicTar 安全地将确定性 Tar 流解压到 dstDir，拦截路径穿越、越界符号链接与文件数量炸弹。
func ExtractDeterministicTar(r io.Reader, dstDir string) (singleBinaryPath string, err error) {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", fmt.Errorf("ota: create extract dir: %w", err)
	}
	absRoot, err := filepath.Abs(dstDir)
	if err != nil {
		return "", fmt.Errorf("ota: resolve extract root: %w", err)
	}

	tr := tar.NewReader(r)
	buf := make([]byte, archiveIOBufSize)
	entryCount := 0
	var totalBytes int64
	var sawSingleEntry bool

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("ota: read tar header: %w", err)
		}
		entryCount++
		if entryCount > maxExtractEntries {
			return "", errors.New("ota: tar entry count exceeds safety limit")
		}

		targetPath, cleanRel, err := safeExtractPath(absRoot, hdr.Name)
		if err != nil {
			return "", err
		}
		if cleanRel == deterministicSingleFileEntry {
			sawSingleEntry = true
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return "", fmt.Errorf("ota: mkdir %s: %w", cleanRel, err)
			}
		case tar.TypeSymlink:
			if err := extractSymlink(absRoot, targetPath, hdr.Linkname); err != nil {
				return "", err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || totalBytes+hdr.Size > MaxArtifactBytes {
				return "", errors.New("ota: tar extracted size exceeds safety limit")
			}
			if err := extractRegularFile(tr, targetPath, hdr.Mode, hdr.Size, buf); err != nil {
				return "", err
			}
			totalBytes += hdr.Size
		}
	}

	if sawSingleEntry && entryCount == 1 {
		return filepath.Join(absRoot, deterministicSingleFileEntry), nil
	}
	return "", nil
}

func safeExtractPath(absRoot, rawName string) (targetPath, cleanRel string, err error) {
	slashName := strings.TrimPrefix(strings.ReplaceAll(rawName, "\\", "/"), "./")
	cleanRel = path.Clean(slashName)
	if cleanRel == "." || cleanRel == "" || strings.HasPrefix(cleanRel, "/") ||
		cleanRel == ".." || strings.HasPrefix(cleanRel, "../") {
		return "", "", fmt.Errorf("ota: unsafe tar path %q", rawName)
	}
	targetPath = filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	relCheck, err := filepath.Rel(absRoot, targetPath)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("ota: tar path escapes root %q", rawName)
	}
	return targetPath, cleanRel, nil
}

func extractSymlink(absRoot, targetPath, linkname string) error {
	if filepath.IsAbs(linkname) {
		return fmt.Errorf("ota: unsafe absolute symlink target %q", linkname)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(targetPath), filepath.FromSlash(linkname)))
	relCheck, err := filepath.Rel(absRoot, resolved)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return fmt.Errorf("ota: symlink target escapes root %q", linkname)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(targetPath)
	return os.Symlink(filepath.FromSlash(linkname), targetPath)
}

func extractRegularFile(r io.Reader, targetPath string, rawMode int64, size int64, buf []byte) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if rawMode&0o111 != 0 {
		mode = 0o755
	}
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	n, copyErr := io.CopyBuffer(f, io.LimitReader(r, size), buf)
	if copyErr == nil && n != size {
		copyErr = io.ErrUnexpectedEOF
	}
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(targetPath, mode)
}

type countingWriter struct {
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func moveOrCopyDir(srcDir, dstDir string, rename func(src, dst string) error) error {
	if err := rename(srcDir, dstDir); err == nil {
		return nil
	}
	if err := copyDirTree(srcDir, dstDir); err != nil {
		_ = os.RemoveAll(dstDir)
		return err
	}
	return nil
}

func copyDirTree(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(srcRoot, p)
		if rerr != nil {
			return rerr
		}
		dst := dstRoot
		if rel != "." {
			dst = filepath.Join(dstRoot, rel)
		}
		info, ierr := os.Lstat(p)
		if ierr != nil {
			return ierr
		}
		switch {
		case info.IsDir():
			return os.MkdirAll(dst, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			link, lerr := os.Readlink(p)
			if lerr != nil {
				return lerr
			}
			return os.Symlink(link, dst)
		case info.Mode().IsRegular():
			return copyRegularFile(p, dst, info.Mode().Perm())
		default:
			return nil
		}
	})
}

func copyRegularFile(srcPath, dstPath string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return copyErr
	}
	if syncErr != nil {
		_ = os.Remove(dstPath)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return closeErr
	}
	return os.Chmod(dstPath, mode)
}

func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
