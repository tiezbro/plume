// startpage.go 定义内置浏览器默认起始页（虚化背景、预置与自定义快速导航应用、自定义搜索引擎）
// 的持久化结构、安全校验、归一化逻辑与本地图片资产原子存储（零互斥锁）。
package browserdata

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"plume/internal/infra/storage/atomicfile"
)

const (
	MaxStartPageApps          = 64
	MaxCustomSearchEngines    = 20
	MaxStartPageBgBytes       = 10 << 20 // 10 MiB
	MaxStartPageIconBytes     = 2 << 20  // 2 MiB
	StartPageIconModeAuto     = "auto"
	StartPageIconModeText     = "text"
	StartPageIconModeImage    = "image"
	StartPageBgModePreset     = "preset"
	StartPageBgModeCustom     = "custom"
	StartPageBgModeNone       = "none"
	StartPageBgPresetMist     = "mist"
	StartPageBgPresetAurora   = "aurora"
	StartPageBgPresetDawn     = "dawn"
	StartPageBgPresetForest   = "forest"
	StartPageBlurLevelLight   = 1
	StartPageBlurLevelMedium  = 2
	StartPageBlurLevelHeavy   = 3
	defaultStartPageIconColor = "blue"
)

// SearchEnginePreset 描述一条预置或用户自定义的搜索引擎定义。
type SearchEnginePreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Template string `json:"template"`
}

// StartPageApp 描述内置浏览器起始页快速导航网格中的单个应用快捷方式。
type StartPageApp struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	IconMode  string `json:"iconMode,omitempty"`  // auto | text | image
	IconText  string `json:"iconText,omitempty"`  // 文字图标短文案（1–3 字符）
	IconColor string `json:"iconColor,omitempty"` // 语义色盘键名
	IconFile  string `json:"iconFile,omitempty"`  // startpage/icons/ 下的本地安全文件名
}

// StartPageBackground 描述内置浏览器起始页的背景与虚化配置。
type StartPageBackground struct {
	Mode       string `json:"mode,omitempty"`       // preset | custom | none
	Preset     string `json:"preset,omitempty"`     // mist | aurora | dawn | forest
	CustomFile string `json:"customFile,omitempty"` // startpage/bg/ 下的本地安全文件名
	Blur       *bool  `json:"blur,omitempty"`       // 是否开启背景虚化（nil 时预设默认关、自定义图默认开）
	BlurLevel  int    `json:"blurLevel,omitempty"`  // 1=轻柔 2=标准 3=浓雾
}

// BlurEnabled 返回当前是否启用起始页背景虚化（nil 时预设默认关闭以呈现清透丝绸波浪，自定义图默认开启）。
func (b StartPageBackground) BlurEnabled() bool {
	if b.Blur == nil {
		return b.Mode == StartPageBgModeCustom
	}
	return *b.Blur
}

// EffectiveBlurLevel 返回归一化后的虚化强度档位（1..3，默认 2）。
func (b StartPageBackground) EffectiveBlurLevel() int {
	if b.BlurLevel < StartPageBlurLevelLight || b.BlurLevel > StartPageBlurLevelHeavy {
		return StartPageBlurLevelMedium
	}
	return b.BlurLevel
}

// StartPageConfig 保存起始页背景与快速导航应用列表。
type StartPageConfig struct {
	// AppsInitialized 区分首次默认初始化与用户主动删空所有快捷方式，防止删空后重启复活。
	AppsInitialized bool                `json:"appsInitialized,omitempty"`
	Apps            []StartPageApp      `json:"apps,omitempty"`
	Background      StartPageBackground `json:"background,omitempty"`
}

// DefaultStartPageApps 返回默认预置的快速导航应用（GitHub 与 GitLab）。
func DefaultStartPageApps() []StartPageApp {
	return []StartPageApp{
		{
			ID:        "preset-github",
			Name:      "GitHub",
			URL:       "https://github.com",
			IconMode:  StartPageIconModeAuto,
			IconText:  "GH",
			IconColor: "slate",
		},
		{
			ID:        "preset-gitlab",
			Name:      "GitLab",
			URL:       "https://gitlab.com",
			IconMode:  StartPageIconModeAuto,
			IconText:  "GL",
			IconColor: "amber",
		},
	}
}

// DefaultStartPageBackground 返回清爽极简的默认纯色无背景配置（浅色纯白、暗色跟随主题纯底，保留云缎预设供选用）。
func DefaultStartPageBackground() StartPageBackground {
	off := false
	return StartPageBackground{
		Mode:      StartPageBgModeNone,
		Preset:    StartPageBgPresetMist,
		Blur:      &off,
		BlurLevel: StartPageBlurLevelMedium,
	}
}

// DefaultStartPageConfig 返回初始默认起始页配置。
func DefaultStartPageConfig() StartPageConfig {
	return StartPageConfig{
		AppsInitialized: true,
		Apps:            DefaultStartPageApps(),
		Background:      DefaultStartPageBackground(),
	}
}

// StartPageIconColors 返回起始页文字图标可用的语义色盘键名列表。
func StartPageIconColors() []string {
	return []string{"blue", "indigo", "violet", "emerald", "cyan", "amber", "rose", "slate"}
}

// StartPageBgPresets 返回起始页内置优雅背景预设键名列表。
func StartPageBgPresets() []string {
	return []string{StartPageBgPresetMist, StartPageBgPresetAurora, StartPageBgPresetDawn, StartPageBgPresetForest}
}

// Clone 深拷贝起始页配置，避免并发共享切片或指针别名。
func (c StartPageConfig) Clone() StartPageConfig {
	cp := c
	if len(c.Apps) > 0 {
		cp.Apps = append([]StartPageApp(nil), c.Apps...)
	}
	if c.Background.Blur != nil {
		v := *c.Background.Blur
		cp.Background.Blur = &v
	}
	return cp
}

// Normalize 清洗并补齐起始页配置，兼容老版 browser.json 平滑升级。
func (c StartPageConfig) Normalize() StartPageConfig {
	out := c
	if !out.AppsInitialized && len(out.Apps) == 0 {
		out.AppsInitialized = true
		out.Apps = DefaultStartPageApps()
	} else {
		out.AppsInitialized = true
		out.Apps = NormalizeStartPageApps(out.Apps)
	}
	out.Background = out.Background.Normalize()
	return out
}

// Normalize 清洗并归一化背景配置：默认与空/未知模式统一落为无背景纯色（StartPageBgModeNone）。
func (b StartPageBackground) Normalize() StartPageBackground {
	out := b
	switch strings.ToLower(strings.TrimSpace(out.Mode)) {
	case StartPageBgModePreset:
		out.Mode = StartPageBgModePreset
	case StartPageBgModeCustom:
		out.Mode = StartPageBgModeCustom
	default:
		out.Mode = StartPageBgModeNone
	}
	out.Preset = strings.ToLower(strings.TrimSpace(out.Preset))
	if !slices.Contains(StartPageBgPresets(), out.Preset) {
		out.Preset = StartPageBgPresetMist
	}
	out.CustomFile = CleanSafeAssetName(out.CustomFile)
	if out.Mode == StartPageBgModeCustom && out.CustomFile == "" {
		out.Mode = StartPageBgModeNone
	}
	if out.Blur != nil {
		v := *out.Blur
		out.Blur = &v
	} else {
		v := out.Mode == StartPageBgModeCustom
		out.Blur = &v
	}
	out.BlurLevel = out.EffectiveBlurLevel()
	return out
}

// NormalizeStartPageApps 清洗并去重快速导航应用列表，限制最大数量。
func NormalizeStartPageApps(apps []StartPageApp) []StartPageApp {
	if len(apps) == 0 {
		return nil
	}
	seenID := make(map[string]struct{}, len(apps))
	out := make([]StartPageApp, 0, min(len(apps), MaxStartPageApps))
	for i, raw := range apps {
		norm, ok := NormalizeStartPageApp(raw, i)
		if !ok {
			continue
		}
		if _, dup := seenID[norm.ID]; dup {
			norm.ID = fmt.Sprintf("app-%d-%s", i+1, RandomHex(4))
		}
		seenID[norm.ID] = struct{}{}
		out = append(out, norm)
		if len(out) >= MaxStartPageApps {
			break
		}
	}
	return out
}

// NormalizeStartPageApp 校验并归一化单个快捷导航应用条目。
func NormalizeStartPageApp(raw StartPageApp, idx int) (StartPageApp, bool) {
	u, err := NormalizeStartPageURL(raw.URL)
	if err != nil {
		return StartPageApp{}, false
	}
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		id = fmt.Sprintf("app-%d-%s", idx+1, RandomHex(4))
	}
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		name = DeriveAppNameFromURL(u)
	}
	mode := strings.ToLower(strings.TrimSpace(raw.IconMode))
	switch mode {
	case StartPageIconModeText, StartPageIconModeImage:
	default:
		mode = StartPageIconModeAuto
	}
	iconFile := CleanSafeAssetName(raw.IconFile)
	if mode == StartPageIconModeImage && iconFile == "" {
		mode = StartPageIconModeAuto
	}
	iconColor := strings.ToLower(strings.TrimSpace(raw.IconColor))
	if !slices.Contains(StartPageIconColors(), iconColor) {
		iconColor = defaultStartPageIconColor
	}
	iconText := ClampRunes(strings.TrimSpace(raw.IconText), 4)
	if iconText == "" {
		iconText = DeriveIconText(name, u)
	}
	return StartPageApp{
		ID:        id,
		Name:      ClampRunes(name, 40),
		URL:       u,
		IconMode:  mode,
		IconText:  iconText,
		IconColor: iconColor,
		IconFile:  iconFile,
	}, true
}

// NormalizeCustomSearchEngines 清洗并去重自定义搜索引擎列表，排除预留内置 ID。
func NormalizeCustomSearchEngines(items []SearchEnginePreset, reservedIDs []string) []SearchEnginePreset {
	if len(items) == 0 {
		return nil
	}
	reserved := make(map[string]struct{}, len(reservedIDs))
	for _, r := range reservedIDs {
		reserved[strings.ToLower(strings.TrimSpace(r))] = struct{}{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]SearchEnginePreset, 0, min(len(items), MaxCustomSearchEngines))
	for i, raw := range items {
		name := ClampRunes(strings.TrimSpace(raw.Name), 32)
		tmpl, err := NormalizeSearchTemplate(raw.Template)
		if name == "" || err != nil {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(raw.ID))
		if id == "" {
			id = fmt.Sprintf("eng-%d-%s", i+1, RandomHex(4))
		}
		if _, bad := reserved[id]; bad {
			id = "custom-" + id
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, SearchEnginePreset{ID: id, Name: name, Template: tmpl})
		if len(out) >= MaxCustomSearchEngines {
			break
		}
	}
	return out
}

// NormalizeStartPageURL 校验并补全起始页快捷方式 URL（仅放行 http/https）。
func NormalizeStartPageURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("browser: empty app url")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", errors.New("browser: app url must use http or https")
	}
	return u.String(), nil
}

// NormalizeSearchTemplate 校验自定义搜索引擎 URL 模板（仅放行 http/https）。
func NormalizeSearchTemplate(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("browser: empty search template")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	probe := strings.ReplaceAll(strings.ReplaceAll(trimmed, "%s", "test"), "{query}", "test")
	u, err := url.Parse(probe)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", errors.New("browser: search template must use http or https")
	}
	return trimmed, nil
}

// DeriveAppNameFromURL 从网址提取默认易读站点名（如 https://github.com -> Github）。
func DeriveAppNameFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return strings.TrimSpace(rawURL)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host == "" {
		return rawURL
	}
	if dot := strings.IndexByte(host, '.'); dot > 0 {
		base := host[:dot]
		if len(base) > 0 {
			return strings.ToUpper(base[:1]) + base[1:]
		}
	}
	return host
}

// DeriveIconText 根据应用名或网址生成 1–2 个高辨识度默认文字图标字符。
func DeriveIconText(name, rawURL string) string {
	src := strings.TrimSpace(name)
	if src == "" {
		src = DeriveAppNameFromURL(rawURL)
	}
	if src == "" {
		return "W"
	}
	runes := []rune(src)
	if runes[0] > 127 {
		if len(runes) >= 2 {
			return string(runes[:2])
		}
		return string(runes[:1])
	}
	parts := strings.FieldsFunc(src, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.'
	})
	if len(parts) >= 2 {
		r1, _ := utf8.DecodeRuneInString(parts[0])
		r2, _ := utf8.DecodeRuneInString(parts[1])
		return strings.ToUpper(string([]rune{r1, r2}))
	}
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[:1]))
}

// SaveStartPageAssetToDir 将用户上传或抓取的图片字节安全原子写入起始页资产目录并返回安全文件名。
func SaveStartPageAssetToDir(dir, kind, ext string, data []byte) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("browser: startpage asset dir unavailable")
	}
	maxBytes := MaxStartPageIconBytes
	if kind == "bg" {
		maxBytes = MaxStartPageBgBytes
	}
	if len(data) == 0 || len(data) > maxBytes {
		return "", fmt.Errorf("browser: asset size %d out of range", len(data))
	}
	cleanExt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch cleanExt {
	case "png", "jpg", "jpeg", "webp", "gif":
	default:
		cleanExt = "png"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s.%s", kind, RandomHex(6), cleanExt)
	dst := filepath.Join(dir, name)
	if err := atomicfile.WritePrivate(dst, data); err != nil {
		return "", err
	}
	return name, nil
}

// ReadStartPageAssetFromDir 从起始页本地资产目录安全读取图片字节（严格防路径穿越与软链逃逸）。
func ReadStartPageAssetFromDir(dir, kind, fileName string) ([]byte, error) {
	clean := CleanSafeAssetName(fileName)
	if clean == "" || strings.TrimSpace(dir) == "" {
		return nil, os.ErrNotExist
	}
	full := filepath.Join(dir, clean)
	if filepath.Dir(full) != filepath.Clean(dir) {
		return nil, errors.New("browser: invalid asset path")
	}
	info, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
		return nil, errors.New("browser: unsupported asset file type")
	}
	maxBytes := int64(MaxStartPageIconBytes)
	if kind == "bg" {
		maxBytes = int64(MaxStartPageBgBytes)
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("browser: asset file too large")
	}
	return os.ReadFile(full)
}

// CleanSafeAssetName 校验并清洗本地资产文件名，阻断路径分隔符、上级目录穿越与空字节。
func CleanSafeAssetName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != filepath.Base(trimmed) ||
		strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") {
		return ""
	}
	return trimmed
}

// ClampRunes 按 Unicode 字符数截断字符串。
func ClampRunes(s string, maxLen int) string {
	if maxLen <= 0 || utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	return string([]rune(s)[:maxLen])
}

// RandomHex 生成指定字节数的加密安全十六进制随机串。
func RandomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "000000"
	}
	return hex.EncodeToString(buf)
}

// UpsertStartPageApp 在应用切片中新增或更新一条快捷导航应用，返回保存后的条目与更新后切片。
func UpsertStartPageApp(apps []StartPageApp, app StartPageApp) (StartPageApp, []StartPageApp, error) {
	norm, ok := NormalizeStartPageApp(app, 0)
	if !ok {
		return StartPageApp{}, apps, errors.New("browser: invalid start page app")
	}
	isEdit := strings.TrimSpace(app.ID) != ""
	out := append([]StartPageApp(nil), apps...)
	if isEdit {
		for i := range out {
			if out[i].ID == norm.ID {
				out[i] = norm
				return norm, out, nil
			}
		}
	} else {
		norm.ID = "app-" + RandomHex(6)
	}
	out = append(out, norm)
	return norm, out, nil
}

// DeleteStartPageAppFromSlice 按 ID 从应用切片中删除指定快捷方式。
func DeleteStartPageAppFromSlice(apps []StartPageApp, id string) []StartPageApp {
	target := strings.TrimSpace(id)
	if target == "" {
		return apps
	}
	out := make([]StartPageApp, 0, len(apps))
	for _, app := range apps {
		if app.ID != target {
			out = append(out, app)
		}
	}
	return out
}

// ReorderStartPageAppsInSlice 将 fromID 应用移动到 toID 当前所在位置。
func ReorderStartPageAppsInSlice(apps []StartPageApp, fromID, toID string) []StartPageApp {
	srcID, dstID := strings.TrimSpace(fromID), strings.TrimSpace(toID)
	if srcID == "" || dstID == "" || srcID == dstID {
		return apps
	}
	fromIdx, toIdx := -1, -1
	for i, app := range apps {
		if app.ID == srcID {
			fromIdx = i
		}
		if app.ID == dstID {
			toIdx = i
		}
	}
	if fromIdx < 0 || toIdx < 0 || fromIdx == toIdx {
		return apps
	}
	moved := apps[fromIdx]
	without := append(append([]StartPageApp(nil), apps[:fromIdx]...), apps[fromIdx+1:]...)
	reordered := make([]StartPageApp, 0, len(apps))
	reordered = append(reordered, without[:toIdx]...)
	reordered = append(reordered, moved)
	reordered = append(reordered, without[toIdx:]...)
	return reordered
}
