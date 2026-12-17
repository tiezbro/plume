// plugin_media.go 实现外部插件与 WebView 共享的安全 media:// 媒体存储读写、列表与真实文件路径解析（严防目录穿越与符号链接越界）。
package sessionops

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/plugin/runtime/capext"
)

// ImageGenMediaSessionID 是未指定会话的图像生成结果默认归属媒体槽。
const ImageGenMediaSessionID = "_imagegen"

// ScreenCaptureMediaSessionID 是屏幕采集结果默认归属媒体槽。
const ScreenCaptureMediaSessionID = "_screencap"

// SessionAttachmentMediaNamespace 是宿主向沙箱内插件只读暴露 `<DataDir>/session-media/<file>` 的命名空间。
const SessionAttachmentMediaNamespace = "_session"

// MaxPluginMediaBytes 是单个插件可读媒体文件的硬上限（16 MiB），超限时在读盘前立即拒收。
const MaxPluginMediaBytes = 16 * 1024 * 1024

// PluginMediaStore 封装 `<DataDir>/media/<sessionID>/<file>` 的安全持久化与只读解析，直接满足 capext.MediaOps 契约。
type PluginMediaStore struct {
	DataDir string
}

func isSafeMediaSegment(seg string) bool {
	if len(seg) == 0 || len(seg) > 128 || !utf8.ValidString(seg) || seg == "." || seg == ".." {
		return false
	}
	if last := seg[len(seg)-1]; last == '.' || last == ' ' {
		return false
	}
	for _, r := range seg {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:<>|?*"`, r) {
			return false
		}
	}
	return filepath.Base(seg) == seg
}

func (m PluginMediaStore) mediaRoot() (string, error) {
	base := strings.TrimSpace(m.DataDir)
	if base == "" {
		return "", errors.New("media data directory is unavailable")
	}
	root := filepath.Join(filepath.Clean(base), "media")
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", os.ErrPermission
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return root, nil
}

func (m PluginMediaStore) sessionAttachmentRoot() (string, error) {
	base := strings.TrimSpace(m.DataDir)
	if base == "" {
		return "", errors.New("media data directory is unavailable")
	}
	root := filepath.Join(filepath.Clean(base), "session-media")
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", os.ErrPermission
		}
	} else {
		return "", err
	}
	return root, nil
}

func (m PluginMediaStore) sessionDir(sid string) (root, dir string, err error) {
	cleanSID := strings.TrimSpace(sid)
	if !isSafeMediaSegment(cleanSID) {
		return "", "", errors.New("invalid media session id")
	}
	root, err = m.mediaRoot()
	if err != nil {
		return "", "", err
	}
	dir = filepath.Join(root, cleanSID)
	if info, serr := os.Lstat(dir); serr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", os.ErrPermission
		}
	} else if !errors.Is(serr, os.ErrNotExist) {
		return "", "", serr
	}
	return root, dir, nil
}

func verifyPathWithinRoot(root, target string) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return os.ErrPermission
	}
	return nil
}

// Save 将媒体字节内容原子写入 `<DataDir>/media/<sid>/<hash><ext>` 并返回 `media://<sid>/<name>` 引用。
func (m PluginMediaStore) Save(_ context.Context, sid, mimeType string, data []byte) (string, error) {
	cleanSID := strings.TrimSpace(sid)
	if cleanSID == SessionAttachmentMediaNamespace {
		return "", os.ErrPermission
	}
	root, dir, err := m.sessionDir(cleanSID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := verifyPathWithinRoot(root, dir); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	ext := map[string]string{
		"image/png":       ".png",
		"image/jpeg":      ".jpg",
		"image/webp":      ".webp",
		"image/gif":       ".gif",
		"application/pdf": ".pdf",
		"text/plain":      ".txt",
		"audio/mpeg":      ".mp3",
	}[strings.ToLower(strings.TrimSpace(mimeType))]
	name := fmt.Sprintf("%x%s", sum[:16], cmp.Or(ext, ".bin"))
	target := filepath.Join(dir, name)
	if info, serr := os.Lstat(target); serr == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", os.ErrPermission
	}
	if err := deskmedia.WriteFileAtomic(target, data, 0o600); err != nil {
		return "", err
	}
	return "media://" + cleanSID + "/" + name, nil
}

func (m PluginMediaStore) parseReadTarget(sid, mediaRef string) (string, string, error) {
	cleanSID := strings.TrimSpace(sid)
	trimmed := strings.TrimSpace(mediaRef)
	targetSID, fileName := cleanSID, ""
	if strings.HasPrefix(trimmed, "media://") {
		rest := strings.TrimPrefix(trimmed, "media://")
		if refSID, file, hasSlash := strings.Cut(rest, "/"); hasSlash {
			if !isSafeMediaSegment(refSID) || !isSafeMediaSegment(file) {
				return "", "", os.ErrPermission
			}
			allowedRef := refSID == ImageGenMediaSessionID || refSID == ScreenCaptureMediaSessionID || refSID == SessionAttachmentMediaNamespace || (cleanSID != "" && refSID == cleanSID)
			if !allowedRef {
				return "", "", os.ErrPermission
			}
			targetSID, fileName = refSID, file
		} else {
			fileName = rest
		}
	} else if cleanSID != "" && strings.HasPrefix(trimmed, cleanSID+"/") {
		fileName = strings.TrimPrefix(trimmed, cleanSID+"/")
	} else {
		fileName = trimmed
	}
	return targetSID, fileName, nil
}

// Read 按安全两段规则读取目标会话、`_imagegen` 或只读 `_session` 媒体文件，严禁跨会话越权、路径穿越与软链逃逸。
func (m PluginMediaStore) Read(_ context.Context, sid, mediaRef string) (string, []byte, error) {
	targetSID, fileName, err := m.parseReadTarget(sid, mediaRef)
	if err != nil {
		return "", nil, err
	}
	absPath, mimeType, size, err := m.resolveSegmentFileWithSize(targetSID, fileName)
	if err != nil {
		return "", nil, err
	}
	if size > MaxPluginMediaBytes {
		return "", nil, errors.New("media object exceeds 16 MiB limit")
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return "", nil, err
	}
	return mimeType, data, nil
}

// ReadRange 按字节范围读取目标媒体文件分片，避免大图片在分片传输时重复全量读盘。
func (m PluginMediaStore) ReadRange(_ context.Context, sid, mediaRef string, offset, maxBytes int) (string, []byte, int, error) {
	if offset < 0 || maxBytes <= 0 {
		return "", nil, 0, errors.New("invalid media read range")
	}
	targetSID, fileName, err := m.parseReadTarget(sid, mediaRef)
	if err != nil {
		return "", nil, 0, err
	}
	absPath, mimeType, size, err := m.resolveSegmentFileWithSize(targetSID, fileName)
	if err != nil {
		return "", nil, 0, err
	}
	if size > MaxPluginMediaBytes {
		return "", nil, 0, errors.New("media object exceeds 16 MiB limit")
	}
	total := int(size)
	if offset >= total {
		return mimeType, []byte{}, total, nil
	}
	f, err := os.Open(absPath)
	if err != nil {
		return "", nil, 0, err
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(int64(offset), io.SeekStart); err != nil {
			return "", nil, 0, err
		}
	}
	want := min(maxBytes, total-offset)
	buf := make([]byte, want)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", nil, 0, err
	}
	return mimeType, buf[:n], total, nil
}

// ResolveMediaFile 将标准 `media://<sid>/<file>` 引用安全解析为本地常规文件绝对路径与 MIME 类型。
func (m PluginMediaStore) ResolveMediaFile(mediaRef string) (string, string, error) {
	trimmed := strings.TrimSpace(mediaRef)
	if !strings.HasPrefix(trimmed, "media://") {
		return "", "", os.ErrPermission
	}
	refSID, fileName, ok := strings.Cut(strings.TrimPrefix(trimmed, "media://"), "/")
	if !ok {
		return "", "", os.ErrPermission
	}
	return m.resolveSegmentFile(refSID, fileName)
}

// ResolveAuthorizedDeviceMediaFile 先经 capext.ValidateClipboardMediaRef 校验跨会话授权与图片扩展名白名单，
// 再解析为受控目录内的本地常规文件绝对路径。
func (m PluginMediaStore) ResolveAuthorizedDeviceMediaFile(callerSID, mediaRef string) (string, error) {
	canonicalRef, err := capext.ValidateClipboardMediaRef(callerSID, mediaRef)
	if err != nil {
		return "", err
	}
	absPath, _, err := m.ResolveMediaFile(canonicalRef)
	return absPath, err
}

// ReadBoundedDeviceMediaBytes 在读盘前经 os.Stat 校验文件大小不超过 MaxPluginMediaBytes（16 MiB）后返回字节内容。
func ReadBoundedDeviceMediaBytes(absPath string) ([]byte, error) {
	if info, err := os.Stat(absPath); err != nil {
		return nil, err
	} else if info.Size() > MaxPluginMediaBytes {
		return nil, errors.New("media object exceeds 16 MiB limit")
	}
	return os.ReadFile(absPath)
}

func (m PluginMediaStore) resolveSegmentFile(targetSID, fileName string) (string, string, error) {
	absPath, mimeType, _, err := m.resolveSegmentFileWithSize(targetSID, fileName)
	return absPath, mimeType, err
}

func (m PluginMediaStore) resolveSegmentFileWithSize(targetSID, fileName string) (string, string, int64, error) {
	if !isSafeMediaSegment(targetSID) || !isSafeMediaSegment(fileName) {
		return "", "", 0, os.ErrPermission
	}
	var (
		root, dir string
		err       error
	)
	if targetSID == SessionAttachmentMediaNamespace {
		root, err = m.sessionAttachmentRoot()
		dir = root
	} else {
		root, dir, err = m.sessionDir(targetSID)
	}
	if err != nil {
		return "", "", 0, err
	}
	target := filepath.Join(dir, fileName)
	info, err := os.Lstat(target)
	if err != nil {
		return "", "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", 0, os.ErrPermission
	}
	if err := verifyPathWithinRoot(root, target); err != nil {
		return "", "", 0, err
	}
	mt := cmp.Or(mime.TypeByExtension(filepath.Ext(fileName)), "application/octet-stream")
	return target, mt, info.Size(), nil
}

// List 列出目标会话媒体目录下的全部常规媒体文件引用。
func (m PluginMediaStore) List(_ context.Context, sid string) ([]string, error) {
	cleanSID := strings.TrimSpace(sid)
	_, dir, err := m.sessionDir(cleanSID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if name := e.Name(); !strings.HasPrefix(name, ".") && !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
			out = append(out, "media://"+cleanSID+"/"+name)
		}
	}
	return out, nil
}
