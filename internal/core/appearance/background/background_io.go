// background_io.go 实现全局背景图的磁盘目录管理、原子写盘、导入校验与孤儿文件清理。
package background

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"plume/internal/infra/storage/atomicfile"
)

var (
	fileSeq atomic.Uint64
	// ErrUnsafePath 表示背景文件路径存在软链、目录穿越或非常规文件风险。
	ErrUnsafePath = errors.New("background: unsafe file path or symlink")
)

// Dir 返回全局背景图存储目录 <dataDir>/backgrounds。
func Dir(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "backgrounds")
}

// ResolveGlobalFilePath 安全拼接并校验全局背景图绝对路径。
func ResolveGlobalFilePath(dataDir, fileName string) (string, error) {
	if !IsValidFileName(fileName) {
		return "", ErrInvalidFileName
	}
	dir := Dir(dataDir)
	if dir == "" {
		return "", ErrInvalidFileName
	}
	return filepath.Join(dir, fileName), nil
}

// SaveGlobalImage 校验原图字节（≤ 20 MiB 且格式合法），原子写入 <dataDir>/backgrounds/chat-<ms>-<seq>.<ext>。
func SaveGlobalImage(dataDir string, raw []byte) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("background: empty data dir")
	}
	if len(raw) == 0 {
		return "", ErrUnsupportedFormat
	}
	if len(raw) > MaxGlobalFileBytes {
		return "", ErrFileTooLarge
	}
	_, ext, _, _, err := ValidateImageBytes(raw)
	if err != nil {
		return "", err
	}
	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	seq := fileSeq.Add(1)
	name := fmt.Sprintf("chat-%d-%d%s", time.Now().UnixMilli(), seq, ext)
	if !IsValidFileName(name) {
		return "", ErrInvalidFileName
	}
	dst := filepath.Join(dir, name)
	if err := writeFileAtomic(dst, raw, 0o600); err != nil {
		return "", err
	}
	return name, nil
}

// ReadGlobalImageFile 安全读取 <dataDir>/backgrounds 下的本地全局背景图文件：
// 通过 os.Lstat 禁止软链与非常规文件、校验路径严格位于根目录内，并以 io.LimitReader(MaxGlobalFileBytes+1) 防大文件 OOM。
func ReadGlobalImageFile(dataDir, filePath string) ([]byte, error) {
	dir := Dir(dataDir)
	if dir == "" || strings.TrimSpace(filePath) == "" {
		return nil, ErrUnsafePath
	}
	cleanRoot := filepath.Clean(dir)
	cleanPath := filepath.Clean(filePath)
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.Contains(rel, string(filepath.Separator)) {
		return nil, ErrUnsafePath
	}
	if !IsValidFileName(rel) {
		return nil, ErrInvalidFileName
	}
	// 校验父目录未通过软链逃逸出 backgrounds 根目录。
	if realRoot, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		if realParent, err := filepath.EvalSymlinks(filepath.Dir(cleanPath)); err != nil || filepath.Clean(realParent) != filepath.Clean(realRoot) {
			return nil, ErrUnsafePath
		}
	}
	return readRegularFileBounded(cleanPath, MaxGlobalFileBytes)
}

func readRegularFileBounded(cleanPath string, maxBytes int64) ([]byte, error) {
	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, ErrUnsafePath
	}
	if linfo.Size() <= 0 {
		return nil, ErrUnsupportedFormat
	}
	if linfo.Size() > maxBytes {
		return nil, ErrFileTooLarge
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // 只读句柄关闭错误无需覆盖读取结果
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		return nil, ErrUnsafePath
	}
	if finfo.Size() > maxBytes {
		return nil, ErrFileTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	if len(raw) == 0 {
		return nil, ErrUnsupportedFormat
	}
	return raw, nil
}

// SaveGlobalImageFromFile 读取用户选定的本地图片文件（禁止软链、限制 ≤ 20 MiB 防 OOM）并写入背景目录。
func SaveGlobalImageFromFile(dataDir, srcPath string) (string, error) {
	clean := filepath.Clean(srcPath)
	raw, err := readRegularFileBounded(clean, MaxGlobalFileBytes)
	if err != nil {
		return "", err
	}
	return SaveGlobalImage(dataDir, raw)
}

// PruneOrphans 清理 <dataDir>/backgrounds/ 下除 keepFiles 外的所有孤儿背景图文件，返回删除数量。
func PruneOrphans(dataDir string, keepFiles ...string) (int, error) {
	dir := Dir(dataDir)
	if dir == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	keep := make(map[string]bool, len(keepFiles))
	for _, f := range keepFiles {
		if IsValidFileName(f) {
			keep[f] = true
		}
	}
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if keep[name] || !IsValidFileName(name) {
			continue
		}
		if rmErr := os.Remove(filepath.Join(dir, name)); rmErr == nil {
			removed++
		}
	}
	return removed, nil
}

func writeFileAtomic(path string, body []byte, _ os.FileMode) error {
	return atomicfile.WritePrivate(path, body)
}
