// browser_settings.go 实现内置浏览器配置的零互斥锁原子存储 BrowserSettingsStore，
// 保持与 plugins-data/plume.browser/browser.json 的无损兼容，并提供书签检索与 macOS Chrome Profile 发现。
package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"plume/internal/infra/storage/jsonstore"
)

const (
	browserSettingsFileName = "browser.json"
	maxBookmarkCount        = 200
	defaultSearchEngineID   = "bing"
	customSearchEngineID    = "custom"
	defaultCustomSearchTmpl = "https://www.bing.com/search?q=%s"

	// EnvChromeUserDataDir 指定 Chrome 用户数据根目录的测试隔离环境变量名；
	// 显式设置后仅探测该目录，绝不回退 os.UserHomeDir()，设为空或 "none" 时直接返回空配置列表。
	EnvChromeUserDataDir = "PLUME_CHROME_USER_DATA_DIR"
)

// SearchEnginePreset 描述内置搜索引擎选项。
type SearchEnginePreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Template string `json:"template"`
}

// BuiltinSearchEngines 返回所有预置搜索引擎（默认必应）。
func BuiltinSearchEngines() []SearchEnginePreset {
	return []SearchEnginePreset{
		{ID: "bing", Name: "Bing", Template: "https://www.bing.com/search?q=%s"},
		{ID: "google", Name: "Google", Template: "https://www.google.com/search?q=%s"},
		{ID: "duckduckgo", Name: "DuckDuckGo", Template: "https://duckduckgo.com/?q=%s"},
		{ID: "baidu", Name: "Baidu", Template: "https://www.baidu.com/s?wd=%s"},
	}
}

// SearchEngineLabel 返回搜索引擎 ID 对应的展示名称。
func SearchEngineLabel(id string) string {
	for _, e := range BuiltinSearchEngines() {
		if e.ID == id {
			return e.Name
		}
	}
	if strings.EqualFold(id, customSearchEngineID) {
		return "Custom URL"
	}
	return "Bing"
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

// BrowserSettings 是 plume.browser 的持久化配置结构（JSON 字段与历史 browser.json 完全兼容）。
type BrowserSettings struct {
	DefaultOpenLinks    bool       `json:"defaultOpenLinks"`
	DefaultZoom         float64    `json:"defaultZoom,omitempty"`
	SearchEngine        string     `json:"searchEngine"`
	CustomSearchURL     string     `json:"customSearchUrl,omitempty"`
	Bookmarks           []Bookmark `json:"bookmarks,omitempty"`
	ChromeCookieSync    bool       `json:"chromeCookieSync"`
	ChromeSyncConfirmed bool       `json:"chromeSyncConfirmed,omitempty"`
	ChromeProfile       string     `json:"chromeProfile,omitempty"`
}

// DefaultBrowserSettings 返回初始默认浏览器设置。
func DefaultBrowserSettings() BrowserSettings {
	return BrowserSettings{
		DefaultOpenLinks: true,
		DefaultZoom:      1.0,
		SearchEngine:     defaultSearchEngineID,
		ChromeCookieSync: false,
	}
}

// Normalize 清洗并补齐缺失字段，确保配置始终合法。
func (s BrowserSettings) Normalize() BrowserSettings {
	out := s
	if out.DefaultZoom <= 0 {
		out.DefaultZoom = 1.0
	} else if out.DefaultZoom < 0.5 {
		out.DefaultZoom = 0.5
	} else if out.DefaultZoom > 2.0 {
		out.DefaultZoom = 2.0
	}
	out.SearchEngine = strings.TrimSpace(strings.ToLower(out.SearchEngine))
	validEngine := out.SearchEngine == customSearchEngineID
	for _, p := range BuiltinSearchEngines() {
		if p.ID == out.SearchEngine {
			validEngine = true
			break
		}
	}
	if !validEngine {
		out.SearchEngine = defaultSearchEngineID
	}
	out.CustomSearchURL = strings.TrimSpace(out.CustomSearchURL)
	if out.SearchEngine == customSearchEngineID && out.CustomSearchURL == "" {
		out.CustomSearchURL = defaultCustomSearchTmpl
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
	return out
}

// SearchURL 根据当前搜索引擎设置把关键词拼成合法搜索 URL。
func (s BrowserSettings) SearchURL(query string) string {
	norm := s.Normalize()
	q := url.QueryEscape(strings.TrimSpace(query))
	tmpl := defaultCustomSearchTmpl
	if norm.SearchEngine == customSearchEngineID && norm.CustomSearchURL != "" {
		tmpl = norm.CustomSearchURL
	} else {
		for _, p := range BuiltinSearchEngines() {
			if p.ID == norm.SearchEngine {
				tmpl = p.Template
				break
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

// BrowserSettingsStore 提供无互斥锁、线程安全的 browser.json 读写与变更通知。
type BrowserSettingsStore struct {
	path     string
	cur      atomic.Pointer[BrowserSettings]
	ioSem    chan struct{}
	onChange atomic.Pointer[func(BrowserSettings)]
}

// BrowserSettingsFilePath 返回指定 dataDir 下的 browser.json 完整路径。
func BrowserSettingsFilePath(dataDir string) string {
	base := strings.TrimSpace(dataDir)
	if base == "" {
		return ""
	}
	return filepath.Join(base, "plugins-data", BrowserPluginID, browserSettingsFileName)
}

// NewBrowserSettingsStore 创建配置存储并尝试从磁盘加载既有配置。
func NewBrowserSettingsStore(dataDir string) *BrowserSettingsStore {
	def := DefaultBrowserSettings()
	s := &BrowserSettingsStore{
		path:  BrowserSettingsFilePath(dataDir),
		ioSem: make(chan struct{}, 1),
	}
	s.cur.Store(&def)
	if s.path != "" {
		// 构造阶段允许配置文件尚未落盘；启动后可由调用方显式检查 Reload 错误。
		_ = s.Reload()
	}
	return s
}

// SetOnChange 注册配置变更回调。
func (s *BrowserSettingsStore) SetOnChange(fn func(BrowserSettings)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.onChange.Store(nil)
		return
	}
	cp := fn
	s.onChange.Store(&cp)
}

// Path 返回配置文件落盘路径。
func (s *BrowserSettingsStore) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Get 返回当前设置的深拷贝快照。
func (s *BrowserSettingsStore) Get() BrowserSettings {
	if s == nil {
		return DefaultBrowserSettings()
	}
	ptr := s.cur.Load()
	if ptr == nil {
		return DefaultBrowserSettings()
	}
	cp := *ptr
	if len(ptr.Bookmarks) > 0 {
		cp.Bookmarks = append([]Bookmark(nil), ptr.Bookmarks...)
	}
	return cp
}

// Reload 从磁盘重新读取配置。
func (s *BrowserSettingsStore) Reload() error {
	if s == nil || s.path == "" {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var loaded BrowserSettings
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return err
	}
	norm := loaded.Normalize()
	s.cur.Store(&norm)
	return nil
}

// Update 串行化修改配置并经 jsonstore 原子落盘，成功后更新内存并触发变更回调。
func (s *BrowserSettingsStore) Update(fn func(*BrowserSettings)) (BrowserSettings, error) {
	if s == nil {
		st := DefaultBrowserSettings()
		if fn != nil {
			fn(&st)
		}
		return st.Normalize(), nil
	}
	s.ioSem <- struct{}{}
	next := s.Get()
	if fn != nil {
		fn(&next)
	}
	next = next.Normalize()
	if s.path != "" {
		if err := jsonstore.New(jsonstore.Options[BrowserSettings]{Path: s.path, Indent: true}).Save(next); err != nil {
			<-s.ioSem
			return s.Get(), err
		}
	}
	stored := next
	if len(next.Bookmarks) > 0 {
		stored.Bookmarks = append([]Bookmark(nil), next.Bookmarks...)
	}
	s.cur.Store(&stored)
	<-s.ioSem

	if cbPtr := s.onChange.Load(); cbPtr != nil && *cbPtr != nil {
		(*cbPtr)(next)
	}
	return next, nil
}

// AddBookmark 新增或更新一条书签（按 URL 忽略大小写去重，仅放行 http/https）。
func (s *BrowserSettingsStore) AddBookmark(title, rawURL string) (BrowserSettings, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return s.Get(), errors.New("browser: empty bookmark url")
	}
	// 因为书签最终会进入点击打开路径，所以在宿主存储层纵深拦截非 http/https 协议与无主机 URL。
	parsed, err := url.Parse(u)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Hostname() == "" {
		return s.Get(), errors.New("browser: bookmark url must use http or https with non-empty host")
	}
	t := strings.TrimSpace(title)
	return s.Update(func(st *BrowserSettings) {
		for i := range st.Bookmarks {
			if strings.EqualFold(st.Bookmarks[i].URL, u) {
				if t != "" {
					st.Bookmarks[i].Title = t
				}
				return
			}
		}
		st.Bookmarks = append(st.Bookmarks, Bookmark{
			ID: fmt.Sprintf("bm-%d", len(st.Bookmarks)+1), Title: cmp.Or(t, u), URL: u,
		})
	})
}

// RemoveBookmark 按 ID 或 URL 删除书签。
func (s *BrowserSettingsStore) RemoveBookmark(idOrURL string) (BrowserSettings, error) {
	key := strings.TrimSpace(idOrURL)
	return s.Update(func(st *BrowserSettings) {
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
func (s *BrowserSettingsStore) HasBookmark(rawURL string) bool {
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

// MatchBookmarks 按标题或 URL 子串检索书签。
func (s *BrowserSettingsStore) MatchBookmarks(query string, limit int) []Bookmark {
	if limit <= 0 {
		limit = 6
	}
	q := strings.ToLower(strings.TrimSpace(query))
	all := s.Get().Bookmarks
	out := make([]Bookmark, 0, min(limit, len(all)))
	for _, bm := range all {
		if q == "" || strings.Contains(strings.ToLower(bm.Title), q) || strings.Contains(strings.ToLower(bm.URL), q) {
			out = append(out, bm)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func isSafeChromeProfileDir(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed != name || trimmed == "." || trimmed == ".." ||
		strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\\x00") ||
		filepath.Base(trimmed) != trimmed {
		return false
	}
	return !strings.EqualFold(trimmed, "Guest Profile") && !strings.EqualFold(trimmed, "System Profile")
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
		return chromeLocalState{}, nil
	}
	return state, nil
}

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

func discoverChromeProfilesInDir(root string) ([]ChromeProfileInfo, string, error) {
	if strings.TrimSpace(root) == "" {
		return []ChromeProfileInfo{}, "", nil
	}
	ls, err := readChromeLocalState(root)
	if err != nil {
		return nil, "", err
	}
	cache := ls.Profile.InfoCache
	usable := func(dir string) bool {
		if !isSafeChromeProfileDir(dir) {
			return false
		}
		rec, ok := cache[dir]
		return !ok || !rec.IsEphemeral
	}
	lastUsed := ""
	if usable(ls.Profile.LastUsed) {
		lastUsed = ls.Profile.LastUsed
	} else {
		for _, cand := range ls.Profile.LastActiveProfiles {
			if usable(cand) {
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
		if usable(dir) {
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
		if !ent.IsDir() || !usable(dir) {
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
		disp := firstNonEmptyString(firstNonEmptyString(rec.Name, rec.ShortcutName), firstNonEmptyString(rec.GAIAName, dir))
		profiles = append(profiles, ChromeProfileInfo{
			Dir: dir, DisplayName: disp, Active: dir == lastUsed, CookiesPath: cPath,
		})
	}
	slices.SortFunc(profiles, func(a, b ChromeProfileInfo) int {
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
	})
	return profiles, pickActiveChromeProfile(lastUsed, ls.Profile.LastActiveProfiles, profiles, cookiePathByDir), nil
}

func pickActiveChromeProfile(lastUsed string, lastActive []string, profiles []ChromeProfileInfo, cookiePathByDir map[string]string) string {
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

func (s *Service) initChromeCleanupIndex() {
	if s == nil || s.browserSettings == nil || s.browserSyncer == nil {
		return
	}
	settingsPath := s.browserSettings.Path()
	if settingsPath == "" {
		return
	}
	if err := s.browserSyncer.LoadCleanupIndex(filepath.Join(filepath.Dir(settingsPath), "chrome-cleanup.json")); err != nil {
		log.Printf("browser chrome cleanup index load error: %v", err)
		errCopy := err
		s.cleanupIndexErr.Store(&errCopy)
	}
}

// CleanupIndexError 返回启动加载 Chrome 清理索引时捕获的脱敏错误（无错为 nil）。
func (s *Service) CleanupIndexError() error {
	if s == nil {
		return nil
	}
	if ptr := s.cleanupIndexErr.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// ConsumeCleanupIndexError 原子读取并清除一次启动期清理索引异常，供宿主展示单次告警提示。
func (s *Service) ConsumeCleanupIndexError() error {
	if s == nil {
		return nil
	}
	if ptr := s.cleanupIndexErr.Swap(nil); ptr != nil {
		return *ptr
	}
	return nil
}

// LifeCtx 返回受桌面 WebView 宿主服务生命周期约束的根上下文。
func (s *Service) LifeCtx() context.Context {
	if s == nil || s.lifeCtx == nil {
		return context.Background()
	}
	return s.lifeCtx
}

// ReconcileChromeSyncOnStartup 按持久化设置与清理索引状态准备启动自恢复或残留项清理动作。
func (s *Service) ReconcileChromeSyncOnStartup() func(context.Context) error {
	if s == nil || s.closed.Load() || s.browserSettings == nil || s.browserSyncer == nil {
		return nil
	}
	cur := s.browserSettings.Get()
	st := s.browserSyncer.Status()
	switch {
	case cur.ChromeCookieSync && cur.ChromeSyncConfirmed && !st.Paused:
		if s.browserSyncer.IsPolling() {
			return nil
		}
		return s.browserSyncer.RequestConfiguration(true, cur.ChromeProfile)
	case !cur.ChromeCookieSync && st.SyncedCount > 0:
		return s.browserSyncer.RequestConfiguration(false, cur.ChromeProfile)
	default:
		return nil
	}
}
