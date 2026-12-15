// startpage.go 定义内置浏览器默认起始页（虚化背景、预置与自定义快速导航应用、自定义搜索引擎）
// 的持久化结构、安全校验、增删改排方法与本地图片资产原子存储。
package browser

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
	maxStartPageApps          = 64
	maxCustomSearchEngines    = 20
	maxStartPageBgBytes       = 10 << 20 // 10 MiB
	maxStartPageIconBytes     = 2 << 20  // 2 MiB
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
	Blur       *bool  `json:"blur,omitempty"`       // 是否开启背景虚化（nil 默认 true）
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

// Normalize 清洗并补齐起始页配置，兼容老版 browser.json 平滑升级。
func (c StartPageConfig) Normalize() StartPageConfig {
	out := c
	if !out.AppsInitialized && len(out.Apps) == 0 {
		out.AppsInitialized = true
		out.Apps = DefaultStartPageApps()
	} else {
		out.AppsInitialized = true
		out.Apps = normalizeStartPageApps(out.Apps)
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
	out.CustomFile = cleanSafeAssetName(out.CustomFile)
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

func normalizeStartPageApps(apps []StartPageApp) []StartPageApp {
	if len(apps) == 0 {
		return nil
	}
	seenID := make(map[string]struct{}, len(apps))
	out := make([]StartPageApp, 0, min(len(apps), maxStartPageApps))
	for i, raw := range apps {
		norm, ok := normalizeStartPageApp(raw, i)
		if !ok {
			continue
		}
		if _, dup := seenID[norm.ID]; dup {
			norm.ID = fmt.Sprintf("app-%d-%s", i+1, randomHex(4))
		}
		seenID[norm.ID] = struct{}{}
		out = append(out, norm)
		if len(out) >= maxStartPageApps {
			break
		}
	}
	return out
}

func normalizeStartPageApp(raw StartPageApp, idx int) (StartPageApp, bool) {
	u, err := NormalizeStartPageURL(raw.URL)
	if err != nil {
		return StartPageApp{}, false
	}
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		id = fmt.Sprintf("app-%d-%s", idx+1, randomHex(4))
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
	iconFile := cleanSafeAssetName(raw.IconFile)
	if mode == StartPageIconModeImage && iconFile == "" {
		mode = StartPageIconModeAuto
	}
	iconColor := strings.ToLower(strings.TrimSpace(raw.IconColor))
	if !slices.Contains(StartPageIconColors(), iconColor) {
		iconColor = defaultStartPageIconColor
	}
	iconText := clampRunes(strings.TrimSpace(raw.IconText), 4)
	if iconText == "" {
		iconText = DeriveIconText(name, u)
	}
	return StartPageApp{
		ID:        id,
		Name:      clampRunes(name, 40),
		URL:       u,
		IconMode:  mode,
		IconText:  iconText,
		IconColor: iconColor,
		IconFile:  iconFile,
	}, true
}

func normalizeCustomSearchEngines(items []SearchEnginePreset) []SearchEnginePreset {
	if len(items) == 0 {
		return nil
	}
	reserved := map[string]struct{}{customEngineID: {}}
	for _, b := range BuiltinSearchEngines() {
		reserved[b.ID] = struct{}{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]SearchEnginePreset, 0, min(len(items), maxCustomSearchEngines))
	for i, raw := range items {
		name := clampRunes(strings.TrimSpace(raw.Name), 32)
		tmpl, err := NormalizeSearchTemplate(raw.Template)
		if name == "" || err != nil {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(raw.ID))
		if id == "" {
			id = fmt.Sprintf("eng-%d-%s", i+1, randomHex(4))
		}
		if _, bad := reserved[id]; bad {
			id = "custom-" + id
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, SearchEnginePreset{ID: id, Name: name, Template: tmpl})
		if len(out) >= maxCustomSearchEngines {
			break
		}
	}
	return out
}

func cloneSettings(src Settings) Settings {
	cp := src
	if len(src.Bookmarks) > 0 {
		cp.Bookmarks = append([]Bookmark(nil), src.Bookmarks...)
	}
	if len(src.CustomSearchEngines) > 0 {
		cp.CustomSearchEngines = append([]SearchEnginePreset(nil), src.CustomSearchEngines...)
	}
	if len(src.StartPage.Apps) > 0 {
		cp.StartPage.Apps = append([]StartPageApp(nil), src.StartPage.Apps...)
	}
	if src.StartPage.Background.Blur != nil {
		v := *src.StartPage.Background.Blur
		cp.StartPage.Background.Blur = &v
	}
	return cp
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

// DeriveAppNameFromURL 从网址提取默认易读站点名（如 https://github.com -> github）。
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

// SaveStartPageApp 新增或更新起始页快速导航应用并原子落盘。
func (s *SettingsStore) SaveStartPageApp(app StartPageApp) (StartPageApp, Settings, error) {
	norm, ok := normalizeStartPageApp(app, 0)
	if !ok {
		return StartPageApp{}, s.Get(), errors.New("browser: invalid start page app")
	}
	isEdit := strings.TrimSpace(app.ID) != ""
	var saved StartPageApp
	st, err := s.Update(func(ds *Settings) {
		ds.StartPage.AppsInitialized = true
		if isEdit {
			for i := range ds.StartPage.Apps {
				if ds.StartPage.Apps[i].ID == norm.ID {
					ds.StartPage.Apps[i] = norm
					saved = norm
					return
				}
			}
		}
		if !isEdit {
			norm.ID = "app-" + randomHex(6)
		}
		ds.StartPage.Apps = append(ds.StartPage.Apps, norm)
		saved = norm
	})
	return saved, st, err
}

// DeleteStartPageApp 按 ID 删除起始页快速导航应用并原子落盘。
func (s *SettingsStore) DeleteStartPageApp(id string) (Settings, error) {
	target := strings.TrimSpace(id)
	if target == "" {
		return s.Get(), nil
	}
	return s.Update(func(ds *Settings) {
		ds.StartPage.AppsInitialized = true
		kept := ds.StartPage.Apps[:0]
		for _, app := range ds.StartPage.Apps {
			if app.ID == target {
				continue
			}
			kept = append(kept, app)
		}
		ds.StartPage.Apps = kept
	})
}

// ReorderStartPageApps 将指定 ID 的应用移动到目标索引位置并原子落盘。
func (s *SettingsStore) ReorderStartPageApps(fromID, toID string) (Settings, error) {
	srcID, dstID := strings.TrimSpace(fromID), strings.TrimSpace(toID)
	if srcID == "" || dstID == "" || srcID == dstID {
		return s.Get(), nil
	}
	return s.Update(func(ds *Settings) {
		apps := ds.StartPage.Apps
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
			return
		}
		moved := apps[fromIdx]
		without := append(append([]StartPageApp(nil), apps[:fromIdx]...), apps[fromIdx+1:]...)
		reordered := make([]StartPageApp, 0, len(apps))
		reordered = append(reordered, without[:toIdx]...)
		reordered = append(reordered, moved)
		reordered = append(reordered, without[toIdx:]...)
		ds.StartPage.Apps = reordered
	})
}

// UpdateStartPageBackground 原子更新起始页背景与虚化设置。
func (s *SettingsStore) UpdateStartPageBackground(fn func(*StartPageBackground)) (Settings, error) {
	return s.Update(func(ds *Settings) {
		if fn != nil {
			fn(&ds.StartPage.Background)
		}
		ds.StartPage.Background = ds.StartPage.Background.Normalize()
	})
}

// SetSearchEngine 切换当前生效的搜索引擎 ID 并原子落盘。
func (s *SettingsStore) SetSearchEngine(engineID string) (Settings, error) {
	id := strings.ToLower(strings.TrimSpace(engineID))
	return s.Update(func(ds *Settings) {
		ds.SearchEngine = id
	})
}

// AddCustomSearchEngine 新增自定义搜索引擎并可选切换为当前引擎。
func (s *SettingsStore) AddCustomSearchEngine(name, template string, activate bool) (SearchEnginePreset, Settings, error) {
	cleanName := clampRunes(strings.TrimSpace(name), 32)
	cleanTmpl, err := NormalizeSearchTemplate(template)
	if cleanName == "" || err != nil {
		return SearchEnginePreset{}, s.Get(), errors.New("browser: invalid custom search engine")
	}
	created := SearchEnginePreset{
		ID:       "eng-" + randomHex(5),
		Name:     cleanName,
		Template: cleanTmpl,
	}
	st, saveErr := s.Update(func(ds *Settings) {
		ds.CustomSearchEngines = append(ds.CustomSearchEngines, created)
		if activate {
			ds.SearchEngine = created.ID
		}
	})
	return created, st, saveErr
}

// RemoveCustomSearchEngine 删除自定义搜索引擎；若正好为当前引擎则自动回退默认必应。
func (s *SettingsStore) RemoveCustomSearchEngine(id string) (Settings, error) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return s.Get(), nil
	}
	return s.Update(func(ds *Settings) {
		kept := ds.CustomSearchEngines[:0]
		for _, eng := range ds.CustomSearchEngines {
			if eng.ID == target {
				continue
			}
			kept = append(kept, eng)
		}
		ds.CustomSearchEngines = kept
		if ds.SearchEngine == target {
			ds.SearchEngine = defaultEngineID
		}
	})
}

// StartPageAssetDir 返回起始页本地图片资产目录（<dataDir>/plugins-data/plume.browser/startpage/<kind>）。
func (s *SettingsStore) StartPageAssetDir(kind string) string {
	p := s.Path()
	if p == "" {
		return ""
	}
	sub := "icons"
	if kind == "bg" {
		sub = "bg"
	}
	return filepath.Join(filepath.Dir(p), "startpage", sub)
}

// SaveStartPageAsset 将用户上传或抓取的图片字节安全原子写入对应起始页资产目录并返回安全文件名。
func (s *SettingsStore) SaveStartPageAsset(kind, ext string, data []byte) (string, error) {
	dir := s.StartPageAssetDir(kind)
	if dir == "" {
		return "", errors.New("browser: startpage asset dir unavailable")
	}
	maxBytes := maxStartPageIconBytes
	if kind == "bg" {
		maxBytes = maxStartPageBgBytes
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
	name := fmt.Sprintf("%s-%s.%s", kind, randomHex(6), cleanExt)
	dst := filepath.Join(dir, name)
	if err := atomicfile.WritePrivate(dst, data); err != nil {
		return "", err
	}
	return name, nil
}

// ReadStartPageAsset 从起始页本地资产目录安全读取图片字节（严格防路径穿越与软链逃逸）。
func (s *SettingsStore) ReadStartPageAsset(kind, fileName string) ([]byte, error) {
	clean := cleanSafeAssetName(fileName)
	dir := s.StartPageAssetDir(kind)
	if clean == "" || dir == "" {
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
	maxBytes := int64(maxStartPageIconBytes)
	if kind == "bg" {
		maxBytes = int64(maxStartPageBgBytes)
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("browser: asset file too large")
	}
	return os.ReadFile(full)
}

func cleanSafeAssetName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != filepath.Base(trimmed) ||
		strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") {
		return ""
	}
	return trimmed
}

func clampRunes(s string, maxLen int) string {
	if maxLen <= 0 || utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	return string([]rune(s)[:maxLen])
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "000000"
	}
	return hex.EncodeToString(buf)
}
