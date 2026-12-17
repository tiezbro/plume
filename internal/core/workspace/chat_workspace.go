// chat_workspace.go 管理无项目散聊会话的独立临时工作区（默认 ~/Plume/Workspaces/chat-<slug>）：
// 严格独立于受保护的 DataDir、采用惰性物化策略，并提供根目录安全校验、目录检查、安全回收与转正迁移能力。
package workspace

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	// ChatWorkspaceDefaultParentDir 为默认位于用户主目录下的 Plume 工作空间父目录名。
	ChatWorkspaceDefaultParentDir = "Plume"
	// ChatWorkspaceDefaultSubdir 为默认存放散聊临时工作区的子目录名。
	ChatWorkspaceDefaultSubdir = "Workspaces"
	// ChatWorkspaceSessionPrefix 为每个散聊会话独立目录的固定前缀。
	ChatWorkspaceSessionPrefix = "chat-"

	maxInspectEntries = 2000
)

var (
	// ErrChatWorkspaceInvalidRoot 表示配置的聊天工作区根目录不安全或无效（如根目录、$HOME、系统目录或与 DataDir 重叠）。
	ErrChatWorkspaceInvalidRoot = errors.New("chat workspace: invalid or unsafe root directory")
	// ErrChatWorkspaceInvalidSessionID 表示会话 ID 包含非法路径字符，无法安全派生工作区目录名。
	ErrChatWorkspaceInvalidSessionID = errors.New("chat workspace: invalid session id")
	// ErrChatWorkspaceSymlinkEscape 表示聊天工作区根目录或会话目录经符号链接逃逸出合法边界。
	ErrChatWorkspaceSymlinkEscape = errors.New("chat workspace: symlink escape detected")

	chatSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// ChatWorkspaceInfo 描述单个聊天临时工作区在磁盘上的实时状态。
type ChatWorkspaceInfo struct {
	Path       string
	Exists     bool
	FileCount  int
	TotalBytes int64
	Truncated  bool
}

// IsFilesystemRoot 判断路径规范化后是否为文件系统根目录（如 Unix `/` 或 Windows `C:\`）。
func IsFilesystemRoot(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	clean := filepath.Clean(stripWindowsExtendedPrefix(NormalizeWindowsPath(trimmed, runtime.GOOS)))
	return filepath.Dir(clean) == clean
}

// DefaultChatWorkspaceRoot 返回默认的用户可见聊天临时工作区根目录（~/Plume/Workspaces）。
func DefaultChatWorkspaceRoot() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Clean(filepath.Join(home, ChatWorkspaceDefaultParentDir, ChatWorkspaceDefaultSubdir))
	}
	return filepath.Clean(filepath.Join(os.TempDir(), "plume-workspaces"))
}

// ValidateChatWorkspaceRoot 校验显式配置的聊天工作区根目录是否安全，返回规范化后的绝对路径。
// 拒绝相对路径、文件系统根目录、$HOME 本身、与 DataDir 重叠/包含的路径、敏感凭据区及系统写保护目录。
func ValidateChatWorkspaceRoot(rawRoot, dataDir string) (string, error) {
	trimmed := strings.TrimSpace(NormalizeWindowsPath(rawRoot, runtime.GOOS))
	if trimmed == "" {
		return "", ErrChatWorkspaceInvalidRoot
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", ErrChatWorkspaceInvalidRoot
		}
		trimmed = joinRawPath(home, trimmed[1:])
	}
	if !filepath.IsAbs(trimmed) {
		return "", ErrChatWorkspaceInvalidRoot
	}
	canon, ok := canonicalDepth(trimmed, 0)
	if !ok || IsFilesystemRoot(canon) {
		return "", ErrChatWorkspaceInvalidRoot
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if SameFilePath(Canonical(home), canon) {
			return "", ErrChatWorkspaceInvalidRoot
		}
	}
	if strings.TrimSpace(dataDir) != "" {
		dataCanon := Canonical(dataDir)
		if WithinOrIs(dataCanon, canon) || WithinOrIs(canon, dataCanon) {
			return "", ErrChatWorkspaceInvalidRoot
		}
	}
	if IsSecretPath(canon) || IsSensitiveWritePathForRoots(nil, canon) {
		return "", ErrChatWorkspaceInvalidRoot
	}
	return canon, nil
}

// ResolveChatWorkspaceRoot 按用户偏好解析安全有效的聊天工作区根目录；未配置或配置非法时回落默认目录。
// 结果经线程安全有界 TTL 缓存，避免高频读取重复触发磁盘 EvalSymlinks/lstat。
func ResolveChatWorkspaceRoot(configuredRoot, dataDir string) string {
	root, _ := cachedResolveChatWorkspaceRoot(configuredRoot, dataDir)
	return root
}

// ChatWorkspaceSlug 根据 sessionID 生成稳定且防碰撞的目录名（不随会话标题变化）。
func ChatWorkspaceSlug(sessionID string) (string, error) {
	id := strings.TrimSpace(sessionID)
	if !chatSessionIDPattern.MatchString(id) || strings.Contains(id, "..") {
		return "", ErrChatWorkspaceInvalidSessionID
	}
	if len(id) <= 24 {
		return ChatWorkspaceSessionPrefix + id, nil
	}
	sum := sha1.Sum([]byte(id))
	return fmt.Sprintf("%s%s-%s", ChatWorkspaceSessionPrefix, id[:8], hex.EncodeToString(sum[:4])), nil
}

// ChatWorkspaceDir 惰性计算指定散聊会话的独立工作区绝对路径（绝不在磁盘创建目录）。
func ChatWorkspaceDir(configuredRoot, dataDir, sessionID string) (string, error) {
	root := ResolveChatWorkspaceRoot(configuredRoot, dataDir)
	if err := ensureNotEscapingSymlinkPath(root); err != nil {
		return "", err
	}
	slug, err := ChatWorkspaceSlug(sessionID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, slug)
	if err := ensureNotEscapingSymlinkPath(dir); err != nil {
		return "", err
	}
	if !WithinOrIs(root, dir) || SameFilePath(root, dir) {
		return "", ErrChatWorkspaceSymlinkEscape
	}
	return filepath.Clean(dir), nil
}

// EnsureChatWorkspacePath 在写入或运行命令前安全物化一个聊天工作区目录，确保其严格位于合法根目录内且无软链逃逸。
func EnsureChatWorkspacePath(dir, configuredRoot, dataDir string) error {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || !filepath.IsAbs(cleanDir) {
		return ErrChatWorkspaceInvalidRoot
	}
	root := matchingChatWorkspaceRootStrict(configuredRoot, dataDir, cleanDir)
	if root == "" {
		return ErrChatWorkspaceSymlinkEscape
	}
	if err := ensureNotEscapingSymlinkPath(root); err != nil {
		return err
	}
	if err := ensureNotEscapingSymlinkPath(cleanDir); err != nil {
		return err
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return fmt.Errorf("chat workspace: create dir: %w", err)
	}
	if !WithinOrIs(Canonical(root), Canonical(cleanDir)) || SameFilePath(Canonical(root), Canonical(cleanDir)) {
		return ErrChatWorkspaceSymlinkEscape
	}
	return nil
}

// EnsureScopeWorkspace 在工具首次写入或执行命令前，按需物化 Scope 绑定的惰性聊天工作区。
// 普通项目工作区（ChatWorkspace == false）不做任何创建。
func EnsureScopeWorkspace(scope Scope) error {
	if !scope.ChatWorkspace || strings.TrimSpace(scope.CWD) == "" {
		return nil
	}
	return EnsureChatWorkspacePath(scope.CWD, scope.ChatWorkspaceRoot, scope.DataDir)
}

// IsChatWorkspacePath 判断 target 是否为某个散聊会话的独立工作区目录（匹配当前配置根目录或默认根目录下的直接子目录）。
func IsChatWorkspacePath(configuredRoot, dataDir, target string) bool {
	return matchingChatWorkspaceRoot(configuredRoot, dataDir, target) != ""
}

// InspectChatWorkspace 检查指定聊天工作区是否存在及其包含的用户文件数量与体积（扫描上限 2000 项防超大目录卡顿）。
func InspectChatWorkspace(dir string) ChatWorkspaceInfo {
	clean := filepath.Clean(strings.TrimSpace(dir))
	out := ChatWorkspaceInfo{Path: clean}
	if clean == "" || !filepath.IsAbs(clean) {
		return out
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return out
	}
	out.Exists = true
	visited := 0
	_ = filepath.WalkDir(clean, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == clean {
			return nil
		}
		visited++
		if visited > maxInspectEntries {
			out.Truncated = true
			return fs.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		out.FileCount++
		if fi, err := d.Info(); err == nil {
			out.TotalBytes += fi.Size()
		}
		return nil
	})
	return out
}

// RemoveUnusedChatWorkspace 只对已确认的目录递归清理。默认路径用单次 Remove 保证检查后新增的文件仍受保护。
func RemoveUnusedChatWorkspace(configuredRoot, dataDir, dir string, confirmed bool) error {
	if confirmed {
		return RemoveChatWorkspace(configuredRoot, dataDir, dir)
	}
	if matchingChatWorkspaceRootStrict(configuredRoot, dataDir, dir) == "" {
		return ErrChatWorkspaceSymlinkEscape
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return err
	}
	return os.Remove(dir)
}

// RemoveChatWorkspace 安全删除聊天工作区目录；仅允许删除合法聊天工作区子目录，且遇到符号链接仅删链接自身绝不穿透。
func RemoveChatWorkspace(configuredRoot, dataDir, dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" {
		return nil
	}
	if matchingChatWorkspaceRootStrict(configuredRoot, dataDir, clean) == "" {
		return ErrChatWorkspaceSymlinkEscape
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(clean)
	}
	return os.RemoveAll(clean)
}

// MigrateChatWorkspaceFiles 将聊天工作区中的普通文件与子目录安全复制到目标目录（跳过符号链接与已存在同名文件）。
func MigrateChatWorkspaceFiles(srcDir, dstDir string) (int, error) {
	srcClean := filepath.Clean(strings.TrimSpace(srcDir))
	dstClean := filepath.Clean(strings.TrimSpace(dstDir))
	if srcClean == "" || dstClean == "" || SameFilePath(srcClean, dstClean) {
		return 0, nil
	}
	srcInfo, err := os.Lstat(srcClean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return 0, ErrChatWorkspaceSymlinkEscape
	}
	if err := os.MkdirAll(dstClean, 0o755); err != nil {
		return 0, err
	}
	copied := 0
	walkErr := filepath.WalkDir(srcClean, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == srcClean {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(srcClean, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return ErrChatWorkspaceSymlinkEscape
		}
		target := filepath.Join(dstClean, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if _, statErr := os.Lstat(target); statErr == nil {
			return nil
		}
		if err := copyRegularFile(p, target); err != nil {
			return err
		}
		copied++
		return nil
	})
	return copied, walkErr
}

func copyRegularFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func ensureNotEscapingSymlinkPath(target string) error {
	clean := filepath.Clean(strings.TrimSpace(target))
	if clean == "" {
		return ErrChatWorkspaceInvalidRoot
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrChatWorkspaceSymlinkEscape
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
