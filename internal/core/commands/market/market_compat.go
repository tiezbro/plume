// market_compat.go 实现插件 dist/build.json SDK 版本分级提示（绝不阻断加载）
// 以及 README 相对路径本地图片 5MiB 安全解析（防路径穿越与符号链接逃逸）。
package market

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// MaxReadmeImageBytes 是 README 相对路径本地图片允许的最大字节数（5 MiB）。
	MaxReadmeImageBytes int64 = 5 * 1024 * 1024
	// DefaultHostSDKVersion 是当前 Plume 宿主内建的插件 SDK v2 语义版本（与 HostAPIRange v2.2 对齐）。
	DefaultHostSDKVersion = "2.2.0"

	maxManifestBytes int64 = 128 * 1024
)

// SDKCompatStatus 描述插件 dist/build.json 中记录的 SDK 版本与宿主版本的比对结果。
type SDKCompatStatus string

const (
	SDKCompatUnknown SDKCompatStatus = ""
	SDKCompatMatch   SDKCompatStatus = "match"
	SDKCompatOlder   SDKCompatStatus = "older"
	SDKCompatNewer   SDKCompatStatus = "newer"
)

// SDKCompatInfo 保存从 dist/build.json 读取到的 SDK 版本与非阻断分级提示。
type SDKCompatInfo struct {
	PluginSDK string          `json:"pluginSdk,omitempty"`
	HostSDK   string          `json:"hostSdk,omitempty"`
	Status    SDKCompatStatus `json:"status,omitempty"`
	Notice    string          `json:"notice,omitempty"`
}

// CheckSDKCompat 读取插件目录下 dist/build.json 的 sdkVersion 并与宿主 SDK 版本比对，
// 生成温和的新/旧版本提示信息，绝不因版本不同拒绝加载。
func CheckSDKCompat(pluginDir, hostSDK string) SDKCompatInfo {
	if strings.TrimSpace(pluginDir) == "" {
		return SDKCompatInfo{}
	}
	raw, err := readBoundedRegularNoSymlink(pluginDir, "dist/build.json", 64*1024)
	if err != nil || len(raw) == 0 {
		return SDKCompatInfo{}
	}
	var meta struct {
		SDKVersion string `json:"sdkVersion"`
		SDK        string `json:"sdk"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return SDKCompatInfo{}
	}
	plugVer := strings.TrimSpace(meta.SDKVersion)
	if plugVer == "" {
		plugVer = strings.TrimSpace(meta.SDK)
	}
	if plugVer == "" {
		return SDKCompatInfo{}
	}
	if strings.TrimSpace(hostSDK) == "" {
		hostSDK = DefaultHostSDKVersion
	}
	cmp := compareSemverTriplet(plugVer, hostSDK)
	info := SDKCompatInfo{PluginSDK: plugVer, HostSDK: hostSDK}
	switch {
	case cmp == 0:
		info.Status = SDKCompatMatch
	case cmp < 0:
		info.Status = SDKCompatOlder
		info.Notice = fmt.Sprintf("基于较早 SDK v%s 构建（当前宿主 v%s），仍正常加载", plugVer, hostSDK)
	default:
		info.Status = SDKCompatNewer
		info.Notice = fmt.Sprintf("基于较新 SDK v%s 构建（当前宿主 v%s），部分新特性可能需更新 Plume", plugVer, hostSDK)
	}
	return info
}

// ResolveSafeReadmeImage 在插件目录内安全解析 README 引用的相对路径图片：
// 严格限制在 pluginDir 根内、逐段 Lstat 拒绝路径穿越与符号链接、仅允许 PNG/JPEG/GIF/WebP/SVG 且大小 ≤ 5MiB（io.LimitReader 防 TOCTOU）。
func ResolveSafeReadmeImage(pluginDir, relPath string) ([]byte, string, error) {
	if strings.TrimSpace(pluginDir) == "" || strings.TrimSpace(relPath) == "" {
		return nil, "", errors.New("market: empty image path")
	}
	ext := strings.ToLower(filepath.Ext(relPath))
	mimeType := readmeImageMIME(ext)
	if mimeType == "" {
		return nil, "", fmt.Errorf("market: unsupported readme image extension %q", ext)
	}
	raw, err := readBoundedRegularNoSymlink(pluginDir, relPath, MaxReadmeImageBytes)
	if err != nil {
		return nil, "", err
	}
	if len(raw) == 0 {
		return nil, "", errors.New("market: empty readme image")
	}
	return raw, mimeType, nil
}

// readBoundedRegularNoSymlink 在 root 内逐段 Lstat 防软链并经 io.LimitReader 有界读取普通文件，彻底杜绝 OOM 与软链 TOCTOU。
func readBoundedRegularNoSymlink(root, relPath string, limit int64) ([]byte, error) {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(relPath) == "" {
		return nil, errors.New("market: empty path")
	}
	if strings.ContainsRune(relPath, '\x00') || filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, "\\") {
		return nil, errors.New("market: must use relative path")
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	clean := filepath.Clean(filepath.Join(rootReal, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(rootReal, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, errors.New("market: path escapes plugin root")
	}
	// 逐段 Lstat 检查每一级目录与文件均非符号链接。
	cur := rootReal
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		li, lerr := os.Lstat(cur)
		if lerr != nil || li.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("market: path missing or symlink")
		}
	}
	f, err := os.Open(clean)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("market: target is not a regular file")
	}
	if st.Size() > limit {
		return nil, fmt.Errorf("market: file exceeds %d bytes limit", limit)
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("market: file exceeds %d bytes limit", limit)
	}
	return raw, nil
}

func validateStagedPluginDir(staging, expectedID string) error {
	raw, err := readBoundedRegularNoSymlink(staging, "manifest.json", maxManifestBytes)
	if err != nil {
		return errors.New("插件包缺少有效的 manifest.json")
	}
	var doc struct {
		ID              string `json:"id"`
		ManifestVersion int    `json:"manifestVersion"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return errors.New("插件包 manifest.json 格式非法")
	}
	if doc.ManifestVersion != ProtocolVersionV2 {
		return errors.New("插件包 manifest.json 仅支持 manifestVersion 2")
	}
	if !validEntryID(doc.ID) {
		return errors.New("插件包 manifest.json 缺少合法 id")
	}
	if expectedID != "" && doc.ID != expectedID {
		return fmt.Errorf("插件包 manifest.id (%q) 与市场条目 (%q) 不一致", doc.ID, expectedID)
	}
	return nil
}

func readmeImageMIME(ext string) string {
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	default:
		return ""
	}
}

func compareSemverTriplet(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil {
			out[i] = n
		}
	}
	return out
}
