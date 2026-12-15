// settings.go 负责内置浏览器配置（默认打开链接、搜索引擎、书签列表、macOS Chrome Cookie 同步开关）
// 在 <dataDir>/plugins-data/plume.browser/browser.json 的并发安全读写与 0600 原子落盘。
package browser

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"plume/internal/infra/storage/jsonstore"
)

const (
	settingsFileName  = "browser.json"
	maxBookmarkCount  = 200
	defaultEngineID   = "bing"
	customEngineID    = "custom"
	defaultCustomTmpl = "https://www.bing.com/search?q=%s"
)

// SearchEnginePreset 描述内置搜索引擎选项。
type SearchEnginePreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Template string `json:"template"`
}

// BuiltinSearchEngines 返回所有预置搜索引擎（默认必应，兼容国内直连与代理环境）。
func BuiltinSearchEngines() []SearchEnginePreset {
	return []SearchEnginePreset{
		{ID: "bing", Name: "Bing", Template: "https://www.bing.com/search?q=%s"},
		{ID: "google", Name: "Google", Template: "https://www.google.com/search?q=%s"},
		{ID: "duckduckgo", Name: "DuckDuckGo", Template: "https://duckduckgo.com/?q=%s"},
		{ID: "baidu", Name: "Baidu", Template: "https://www.baidu.com/s?wd=%s"},
	}
}

// Bookmark 描述一条用户收藏的书签条目。
type Bookmark struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// BuiltinZoomPresets 返回内置浏览器设置页可选的默认缩放比例挡位。
func BuiltinZoomPresets() []float64 {
	return []float64{0.75, 0.9, 1.0, 1.1, 1.25, 1.5}
}

// Settings 是 plume.browser 持久化配置结构。
type Settings struct {
	// DefaultOpenLinks 为 true 时应用内 http/https 链接优先在内置浏览器打开（Shift 点击始终走系统浏览器）。
	DefaultOpenLinks bool `json:"defaultOpenLinks"`
	// DefaultZoom 指定新建浏览器标签页的默认缩放倍率（0.5..2.0，默认 1.0）。
	DefaultZoom float64 `json:"defaultZoom,omitempty"`
	// SearchEngine 为预置或自定义搜索引擎 ID（bing|google|duckduckgo|baidu|custom|<customID>）。
	SearchEngine string `json:"searchEngine"`
	// CustomSearchURL 仅在 SearchEngine == "custom" 时生效，包含 %s 或 {query} 占位符。
	CustomSearchURL string `json:"customSearchUrl,omitempty"`
	// CustomSearchEngines 保存用户在起始页新增的自定义搜索引擎列表。
	CustomSearchEngines []SearchEnginePreset `json:"customSearchEngines,omitempty"`
	// Bookmarks 保存用户收藏的网址书签。
	Bookmarks []Bookmark `json:"bookmarks,omitempty"`
	// StartPage 保存内置浏览器默认起始页（新标签页）的虚化背景与快速导航应用配置。
	StartPage StartPageConfig `json:"startPage,omitempty"`
	// ChromeCookieSync 控制 macOS 下是否启用单向 Chrome Cookie 同步（默认关闭）。
	ChromeCookieSync bool `json:"chromeCookieSync"`
	// ChromeSyncConfirmed 标记用户是否已在开启前通过温和确认弹窗明确授权。
	ChromeSyncConfirmed bool `json:"chromeSyncConfirmed,omitempty"`
	// ChromeProfile 指定 macOS Chrome 配置目录名（为空时按 Local State 自动识别当前活跃配置）。
	ChromeProfile string `json:"chromeProfile,omitempty"`
}

// DefaultSettings 返回初始默认浏览器设置。
func DefaultSettings() Settings {
	return Settings{
		DefaultOpenLinks: true,
		DefaultZoom:      1.0,
		SearchEngine:     defaultEngineID,
		StartPage:        DefaultStartPageConfig(),
		ChromeCookieSync: false,
		ChromeProfile:    "",
	}
}

// Normalize 清洗并补齐缺失字段，确保配置始终合法。
func (s Settings) Normalize() Settings {
	out := s
	if out.DefaultZoom <= 0 {
		out.DefaultZoom = 1.0
	} else if out.DefaultZoom < 0.5 {
		out.DefaultZoom = 0.5
	} else if out.DefaultZoom > 2.0 {
		out.DefaultZoom = 2.0
	}
	out.CustomSearchEngines = normalizeCustomSearchEngines(out.CustomSearchEngines)
	out.SearchEngine = strings.TrimSpace(strings.ToLower(out.SearchEngine))
	validEngine := out.SearchEngine == customEngineID
	for _, p := range BuiltinSearchEngines() {
		if p.ID == out.SearchEngine {
			validEngine = true
			break
		}
	}
	if !validEngine {
		for _, c := range out.CustomSearchEngines {
			if c.ID == out.SearchEngine {
				validEngine = true
				break
			}
		}
	}
	if !validEngine {
		out.SearchEngine = defaultEngineID
	}
	out.CustomSearchURL = strings.TrimSpace(out.CustomSearchURL)
	if out.SearchEngine == customEngineID && out.CustomSearchURL == "" {
		out.CustomSearchURL = defaultCustomTmpl
	}
	out.ChromeProfile = strings.TrimSpace(out.ChromeProfile)
	if out.ChromeProfile != "" && !isSafeChromeProfileDir(out.ChromeProfile) {
		out.ChromeProfile = ""
	}
	if len(out.Bookmarks) > 0 {
		seen := make(map[string]struct{}, len(out.Bookmarks))
		cleaned := make([]Bookmark, 0, min(len(out.Bookmarks), maxBookmarkCount))
		for i, bm := range out.Bookmarks {
			u := strings.TrimSpace(bm.URL)
			if u == "" {
				continue
			}
			key := strings.ToLower(u)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			id := strings.TrimSpace(bm.ID)
			if id == "" {
				id = fmt.Sprintf("bm-%d", i+1)
			}
			title := strings.TrimSpace(bm.Title)
			if title == "" {
				title = u
			}
			cleaned = append(cleaned, Bookmark{ID: id, Title: title, URL: u})
			if len(cleaned) >= maxBookmarkCount {
				break
			}
		}
		out.Bookmarks = cleaned
	}
	out.StartPage = out.StartPage.Normalize()
	return out
}

// SearchURL 根据当前搜索引擎设置把关键词拼成合法搜索 URL。
func (s Settings) SearchURL(query string) string {
	norm := s.Normalize()
	q := url.QueryEscape(strings.TrimSpace(query))
	tmpl := defaultCustomTmpl
	if norm.SearchEngine == customEngineID && norm.CustomSearchURL != "" {
		tmpl = norm.CustomSearchURL
	} else {
		matched := false
		for _, c := range norm.CustomSearchEngines {
			if c.ID == norm.SearchEngine && strings.TrimSpace(c.Template) != "" {
				tmpl = c.Template
				matched = true
				break
			}
		}
		if !matched {
			for _, p := range BuiltinSearchEngines() {
				if p.ID == norm.SearchEngine {
					tmpl = p.Template
					break
				}
			}
		}
	}
	switch {
	case strings.Contains(tmpl, "{query}"):
		return strings.ReplaceAll(tmpl, "{query}", q)
	case strings.Contains(tmpl, "%s"):
		return strings.ReplaceAll(tmpl, "%s", q)
	default:
		sep := "?"
		if strings.Contains(tmpl, "?") {
			sep = "&"
		}
		return tmpl + sep + "q=" + q
	}
}

// SettingsStore 提供线程安全的 browser.json 读写与变更通知。
type SettingsStore struct {
	mu       sync.RWMutex
	path     string
	cur      Settings
	onChange func(Settings)
}

// SettingsFilePath 返回指定 dataDir 下的 browser.json 完整路径。
func SettingsFilePath(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		return ""
	}
	return filepath.Join(base, "plugins-data", PluginID, settingsFileName)
}

// NewSettingsStore 创建配置存储并尝试从磁盘加载既有配置；文件不存在时采用默认值。
func NewSettingsStore(dataDir string) *SettingsStore {
	s := &SettingsStore{
		path: SettingsFilePath(dataDir),
		cur:  DefaultSettings(),
	}
	if s.path != "" {
		// 构造阶段允许配置文件尚未落盘；真正启动期由 Plugin.Activate 显式校验 Reload 错误。
		_ = s.Reload()
	}
	return s
}

// SetOnChange 注册配置变更回调。
func (s *SettingsStore) SetOnChange(fn func(Settings)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Path 返回配置文件落盘路径。
func (s *SettingsStore) Path() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}

// Get 返回当前设置的深拷贝快照。
func (s *SettingsStore) Get() Settings {
	if s == nil {
		return DefaultSettings()
	}
	s.mu.RLock()
	cp := cloneSettings(s.cur)
	s.mu.RUnlock()
	return cp
}

// Reload 从磁盘重新读取配置。
func (s *SettingsStore) Reload() error {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	p := s.path
	s.mu.RUnlock()
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var loaded Settings
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	s.mu.Lock()
	s.cur = loaded.Normalize()
	s.mu.Unlock()
	return nil
}

// Update 原子修改配置并写盘，随后触发变更回调。
func (s *SettingsStore) Update(fn func(*Settings)) (Settings, error) {
	if s == nil {
		st := DefaultSettings()
		if fn != nil {
			fn(&st)
		}
		return st.Normalize(), nil
	}
	s.mu.Lock()
	next := cloneSettings(s.cur)
	if fn != nil {
		fn(&next)
	}
	next = next.Normalize()
	p := s.path
	cb := s.onChange
	if err := writeSettingsAtomic(p, next); err != nil {
		s.mu.Unlock()
		return s.Get(), err
	}
	s.cur = next
	s.mu.Unlock()
	if cb != nil {
		cb(next)
	}
	return next, nil
}

// AddBookmark 新增或更新一条书签（按 URL 忽略大小写去重）。
func (s *SettingsStore) AddBookmark(title, rawURL string) (Settings, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return s.Get(), errors.New("browser: empty bookmark url")
	}
	return s.Update(func(st *Settings) {
		key := strings.ToLower(u)
		for i := range st.Bookmarks {
			if strings.ToLower(st.Bookmarks[i].URL) == key {
				if t := strings.TrimSpace(title); t != "" {
					st.Bookmarks[i].Title = t
				}
				return
			}
		}
		t := strings.TrimSpace(title)
		if t == "" {
			t = u
		}
		st.Bookmarks = append(st.Bookmarks, Bookmark{
			ID:    fmt.Sprintf("bm-%d", len(st.Bookmarks)+1),
			Title: t,
			URL:   u,
		})
	})
}

// RemoveBookmark 按 ID 或 URL 删除书签。
func (s *SettingsStore) RemoveBookmark(idOrURL string) (Settings, error) {
	key := strings.TrimSpace(idOrURL)
	return s.Update(func(st *Settings) {
		kept := st.Bookmarks[:0]
		for _, bm := range st.Bookmarks {
			if bm.ID == key || strings.EqualFold(bm.URL, key) {
				continue
			}
			kept = append(kept, bm)
		}
		st.Bookmarks = kept
	})
}

// HasBookmark 报告给定 URL 是否已收藏。
func (s *SettingsStore) HasBookmark(rawURL string) bool {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return false
	}
	for _, bm := range s.Get().Bookmarks {
		if strings.EqualFold(bm.URL, u) {
			return true
		}
	}
	return false
}

// MatchBookmarks 按标题或 URL 子串检索书签（供地址栏联想使用）。
func (s *SettingsStore) MatchBookmarks(query string, limit int) []Bookmark {
	if limit <= 0 {
		limit = 6
	}
	q := strings.ToLower(strings.TrimSpace(query))
	all := s.Get().Bookmarks
	out := make([]Bookmark, 0, min(limit, len(all)))
	for _, bm := range all {
		if q == "" ||
			strings.Contains(strings.ToLower(bm.Title), q) ||
			strings.Contains(strings.ToLower(bm.URL), q) {
			out = append(out, bm)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func writeSettingsAtomic(path string, st Settings) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	js := jsonstore.New(jsonstore.Options[Settings]{
		Path:   path,
		Indent: true,
	})
	return js.Save(st)
}

// isSafeChromeProfileDir 校验配置目录名不含路径穿越字符且非访客/系统临时目录。
func isSafeChromeProfileDir(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name {
		return false
	}
	if trimmed == "." || trimmed == ".." ||
		strings.Contains(trimmed, "..") ||
		strings.ContainsAny(trimmed, "/\\\x00") ||
		filepath.Base(trimmed) != trimmed {
		return false
	}
	if strings.EqualFold(trimmed, "Guest Profile") || strings.EqualFold(trimmed, "System Profile") {
		return false
	}
	return true
}

type chromeLocalState struct {
	Profile struct {
		LastUsed           string                         `json:"last_used"`
		LastActiveProfiles []string                       `json:"last_active_profiles"`
		InfoCache          map[string]chromeProfileRecord `json:"info_cache"`
	} `json:"profile"`
}

type chromeProfileRecord struct {
	Name         string `json:"name"`
	ShortcutName string `json:"shortcut_name"`
	GAIAName     string `json:"gaia_name"`
	IsEphemeral  bool   `json:"is_ephemeral"`
}

func readChromeLocalState(root string) (chromeLocalState, error) {
	var state chromeLocalState
	raw, err := os.ReadFile(filepath.Join(root, "Local State"))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return state, ErrFDARequired
		}
		if errors.Is(err, os.ErrNotExist) {
			return state, nil
		}
		return state, err
	}
	if json.Unmarshal(raw, &state) != nil {
		// Local State 正被改写或损坏时降级为磁盘目录扫描，避免阻断正常同步。
		return chromeLocalState{}, nil
	}
	return state, nil
}

// resolveProfileCookiesPath 按现代路径（<Profile>/Network/Cookies）优先、
// 旧路径（<Profile>/Cookies）回退定位 Cookie 数据库；遇权限受限时立即返回 ErrFDARequired。
func resolveProfileCookiesPath(root, profileDir string) (string, error) {
	if !isSafeChromeProfileDir(profileDir) {
		return "", errors.New("browser: invalid chrome profile")
	}
	for _, cand := range []string{
		filepath.Join(root, profileDir, "Network", "Cookies"),
		filepath.Join(root, profileDir, "Cookies"),
	} {
		info, err := os.Stat(cand)
		if err == nil && !info.IsDir() {
			return cand, nil
		}
		if errors.Is(err, os.ErrPermission) {
			return "", ErrFDARequired
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if _, err := os.Stat(filepath.Join(root, profileDir)); errors.Is(err, os.ErrPermission) {
		return "", ErrFDARequired
	}
	return "", os.ErrNotExist
}

func profileDisplayName(dir string, rec chromeProfileRecord) string {
	for _, cand := range []string{rec.Name, rec.ShortcutName, rec.GAIAName} {
		if trimmed := strings.TrimSpace(cand); trimmed != "" {
			return trimmed
		}
	}
	return dir
}

func isUsableLocalStateProfile(dir string, cache map[string]chromeProfileRecord) bool {
	if !isSafeChromeProfileDir(dir) {
		return false
	}
	if rec, ok := cache[dir]; ok && rec.IsEphemeral {
		return false
	}
	return true
}

// discoverChromeProfilesInDir 综合 Local State 与磁盘子目录列出可用配置并判定当前活跃目录。
func discoverChromeProfilesInDir(root string) ([]ChromeProfileInfo, string, error) {
	ls, err := readChromeLocalState(root)
	if err != nil {
		return nil, "", err
	}
	cache := ls.Profile.InfoCache
	lastUsed := ""
	if isUsableLocalStateProfile(ls.Profile.LastUsed, cache) {
		lastUsed = ls.Profile.LastUsed
	} else {
		for _, cand := range ls.Profile.LastActiveProfiles {
			if isUsableLocalStateProfile(cand, cache) {
				lastUsed = cand
				break
			}
		}
	}

	candidates := make(map[string]struct{}, len(cache)+2)
	for dir, rec := range cache {
		if isSafeChromeProfileDir(dir) && !rec.IsEphemeral {
			candidates[dir] = struct{}{}
		}
	}
	if lastUsed != "" {
		candidates[lastUsed] = struct{}{}
	}
	for _, dir := range ls.Profile.LastActiveProfiles {
		if isUsableLocalStateProfile(dir, cache) {
			candidates[dir] = struct{}{}
		}
	}

	entries, readErr := os.ReadDir(root)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		if errors.Is(readErr, os.ErrPermission) {
			return nil, "", ErrFDARequired
		}
		return nil, "", readErr
	}
	for _, ent := range entries {
		dir := ent.Name()
		if !ent.IsDir() || !isUsableLocalStateProfile(dir, cache) {
			continue
		}
		if _, seen := candidates[dir]; seen {
			continue
		}
		p, pErr := resolveProfileCookiesPath(root, dir)
		if errors.Is(pErr, ErrFDARequired) {
			return nil, "", ErrFDARequired
		}
		if pErr == nil && p != "" {
			candidates[dir] = struct{}{}
		}
	}

	profiles := make([]ChromeProfileInfo, 0, len(candidates))
	cookiePathByDir := make(map[string]string, len(candidates))
	for dir := range candidates {
		cPath, pErr := resolveProfileCookiesPath(root, dir)
		if errors.Is(pErr, ErrFDARequired) {
			return nil, "", ErrFDARequired
		}
		if pErr != nil && !errors.Is(pErr, os.ErrNotExist) {
			return nil, "", pErr
		}
		rec, inCache := cache[dir]
		if !inCache && cPath == "" {
			continue
		}
		cookiePathByDir[dir] = cPath
		profiles = append(profiles, ChromeProfileInfo{
			Dir:         dir,
			DisplayName: profileDisplayName(dir, rec),
			Active:      dir == lastUsed,
			CookiesPath: cPath,
		})
	}
	slices.SortFunc(profiles, compareChromeProfiles)
	activeDir := pickActiveChromeProfile(lastUsed, ls.Profile.LastActiveProfiles, profiles, cookiePathByDir)
	return profiles, activeDir, nil
}

func compareChromeProfiles(a, b ChromeProfileInfo) int {
	if a.Active != b.Active {
		if a.Active {
			return -1
		}
		return 1
	}
	if (a.CookiesPath != "") != (b.CookiesPath != "") {
		if a.CookiesPath != "" {
			return -1
		}
		return 1
	}
	if a.Dir == "Default" && b.Dir != "Default" {
		return -1
	}
	if b.Dir == "Default" && a.Dir != "Default" {
		return 1
	}
	return cmp.Compare(a.Dir, b.Dir)
}

func pickActiveChromeProfile(
	lastUsed string,
	lastActive []string,
	profiles []ChromeProfileInfo,
	cookiePathByDir map[string]string,
) string {
	if lastUsed != "" && cookiePathByDir[lastUsed] != "" {
		return lastUsed
	}
	for _, cand := range lastActive {
		if cookiePathByDir[cand] != "" {
			return cand
		}
	}
	if cookiePathByDir["Default"] != "" {
		return "Default"
	}
	for _, prof := range profiles {
		if prof.CookiesPath != "" {
			return prof.Dir
		}
	}
	if lastUsed != "" {
		return lastUsed
	}
	return "Default"
}
