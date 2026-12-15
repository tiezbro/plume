// browser_settings.go 实现内置浏览器配置的零互斥锁原子存储 BrowserSettingsStore，
// 保持与 plugins-data/plume.browser/browser.json 的无损兼容，并提供书签、起始页应用、自定义搜索引擎与 Chrome Profile 发现。
package web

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
	"sync/atomic"

	"plume/internal/app/state/extensions/browserdata"
	"plume/internal/infra/storage/jsonstore"
)

const (
	browserSettingsFileName = "browser.json"
	maxBookmarkCount        = 200
	defaultSearchEngineID   = browserdata.DefaultSearchEngineID
	customSearchEngineID    = browserdata.CustomSearchEngineID
	defaultCustomSearchTmpl = browserdata.DefaultCustomSearchTmpl

	// EnvChromeUserDataDir 指定 Chrome 用户数据根目录的测试隔离环境变量名；
	// 显式设置后仅探测该目录，绝不回退 os.UserHomeDir()，设为空或 "none" 时直接返回空配置列表。
	EnvChromeUserDataDir = "PLUME_CHROME_USER_DATA_DIR"
)

// BuiltinSearchEngines 返回所有预置搜索引擎（默认必应）。
func BuiltinSearchEngines() []SearchEnginePreset { return browserdata.BuiltinSearchEngines() }

// SearchEngineLabel 返回搜索引擎 ID 对应的展示名称。
func SearchEngineLabel(id string) string { return browserdata.SearchEngineLabel(id) }

// BuiltinZoomPresets 返回内置浏览器设置页可选的默认缩放比例挡位。
func BuiltinZoomPresets() []float64 { return browserdata.BuiltinZoomPresets() }

// BrowserSettings 是 plume.browser 的持久化配置结构（JSON 字段与历史 browser.json 完全兼容）。
type BrowserSettings struct {
	DefaultOpenLinks    bool                 `json:"defaultOpenLinks"`
	DefaultZoom         float64              `json:"defaultZoom,omitempty"`
	SearchEngine        string               `json:"searchEngine"`
	CustomSearchURL     string               `json:"customSearchUrl,omitempty"`
	CustomSearchEngines []SearchEnginePreset `json:"customSearchEngines,omitempty"`
	Bookmarks           []Bookmark           `json:"bookmarks,omitempty"`
	StartPage           StartPageConfig      `json:"startPage,omitempty"`
	ChromeCookieSync    bool                 `json:"chromeCookieSync"`
	ChromeSyncConfirmed bool                 `json:"chromeSyncConfirmed,omitempty"`
	ChromeProfile       string               `json:"chromeProfile,omitempty"`
}

// DefaultBrowserSettings 返回初始默认浏览器设置。
func DefaultBrowserSettings() BrowserSettings {
	return BrowserSettings{
		DefaultOpenLinks: true,
		DefaultZoom:      1.0,
		SearchEngine:     defaultSearchEngineID,
		StartPage:        browserdata.DefaultStartPageConfig(),
		ChromeCookieSync: false,
	}
}

func cloneBrowserSettings(src BrowserSettings) BrowserSettings {
	cp := src
	if len(src.Bookmarks) > 0 {
		cp.Bookmarks = append([]Bookmark(nil), src.Bookmarks...)
	}
	if len(src.CustomSearchEngines) > 0 {
		cp.CustomSearchEngines = append([]SearchEnginePreset(nil), src.CustomSearchEngines...)
	}
	cp.StartPage = src.StartPage.Clone()
	return cp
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
	reserved := []string{customSearchEngineID}
	for _, p := range BuiltinSearchEngines() {
		reserved = append(reserved, p.ID)
	}
	out.CustomSearchEngines = browserdata.NormalizeCustomSearchEngines(out.CustomSearchEngines, reserved)
	out.SearchEngine = strings.TrimSpace(strings.ToLower(out.SearchEngine))
	validEngine := out.SearchEngine == customSearchEngineID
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
	out.Bookmarks = browserdata.NormalizeBookmarks(out.Bookmarks, maxBookmarkCount)
	out.StartPage = out.StartPage.Normalize()
	return out
}

// SearchURL 根据当前搜索引擎设置把关键词拼成合法搜索 URL。
func (s BrowserSettings) SearchURL(query string) string {
	norm := s.Normalize()
	return browserdata.BuildSearchURL(norm.SearchEngine, norm.CustomSearchURL, norm.CustomSearchEngines, query)
}

// PluginSearchEngine 将起始页选中的具名引擎投影成插件已有的单模板设置，保留本地引擎列表和原自定义 URL。
func (s BrowserSettings) PluginSearchEngine() (id, template string) {
	for _, engine := range s.CustomSearchEngines {
		if engine.ID == s.SearchEngine {
			return customSearchEngineID, engine.Template
		}
	}
	return s.SearchEngine, s.CustomSearchURL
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
	return cloneBrowserSettings(*ptr)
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
	stored := cloneBrowserSettings(next)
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

// SaveStartPageApp 新增或更新起始页快速导航应用并原子落盘。
func (s *BrowserSettingsStore) SaveStartPageApp(app StartPageApp) (StartPageApp, BrowserSettings, error) {
	if _, _, err := browserdata.UpsertStartPageApp(nil, app); err != nil {
		return StartPageApp{}, s.Get(), err
	}
	var saved StartPageApp
	st, err := s.Update(func(ds *BrowserSettings) {
		ds.StartPage.AppsInitialized = true
		if up, nextApps, uErr := browserdata.UpsertStartPageApp(ds.StartPage.Apps, app); uErr == nil {
			saved = up
			ds.StartPage.Apps = nextApps
		}
	})
	return saved, st, err
}

// DeleteStartPageApp 按 ID 删除起始页快速导航应用并原子落盘。
func (s *BrowserSettingsStore) DeleteStartPageApp(id string) (BrowserSettings, error) {
	if strings.TrimSpace(id) == "" {
		return s.Get(), nil
	}
	return s.Update(func(ds *BrowserSettings) {
		ds.StartPage.AppsInitialized = true
		ds.StartPage.Apps = browserdata.DeleteStartPageAppFromSlice(ds.StartPage.Apps, id)
	})
}

// ReorderStartPageApps 将指定 ID 的应用移动到目标索引位置并原子落盘。
func (s *BrowserSettingsStore) ReorderStartPageApps(fromID, toID string) (BrowserSettings, error) {
	if strings.TrimSpace(fromID) == "" || strings.TrimSpace(toID) == "" || fromID == toID {
		return s.Get(), nil
	}
	return s.Update(func(ds *BrowserSettings) {
		ds.StartPage.Apps = browserdata.ReorderStartPageAppsInSlice(ds.StartPage.Apps, fromID, toID)
	})
}

// UpdateStartPageBackground 原子更新起始页背景与虚化设置。
func (s *BrowserSettingsStore) UpdateStartPageBackground(fn func(*StartPageBackground)) (BrowserSettings, error) {
	return s.Update(func(ds *BrowserSettings) {
		if fn != nil {
			fn(&ds.StartPage.Background)
		}
		ds.StartPage.Background = ds.StartPage.Background.Normalize()
	})
}

// SetSearchEngine 切换当前生效的搜索引擎 ID 并原子落盘。
func (s *BrowserSettingsStore) SetSearchEngine(engineID string) (BrowserSettings, error) {
	id := strings.ToLower(strings.TrimSpace(engineID))
	return s.Update(func(ds *BrowserSettings) { ds.SearchEngine = id })
}

// AddCustomSearchEngine 新增自定义搜索引擎并可选切换为当前引擎。
func (s *BrowserSettingsStore) AddCustomSearchEngine(name, template string, activate bool) (SearchEnginePreset, BrowserSettings, error) {
	cleanName := browserdata.ClampRunes(strings.TrimSpace(name), 32)
	cleanTmpl, err := browserdata.NormalizeSearchTemplate(template)
	if cleanName == "" || err != nil {
		return SearchEnginePreset{}, s.Get(), errors.New("browser: invalid custom search engine")
	}
	created := SearchEnginePreset{ID: "eng-" + browserdata.RandomHex(5), Name: cleanName, Template: cleanTmpl}
	st, saveErr := s.Update(func(ds *BrowserSettings) {
		ds.CustomSearchEngines = append(ds.CustomSearchEngines, created)
		if activate {
			ds.SearchEngine = created.ID
		}
	})
	return created, st, saveErr
}

// RemoveCustomSearchEngine 删除自定义搜索引擎；若正好为当前引擎则自动回退默认必应。
func (s *BrowserSettingsStore) RemoveCustomSearchEngine(id string) (BrowserSettings, error) {
	target := strings.ToLower(strings.TrimSpace(id))
	if target == "" {
		return s.Get(), nil
	}
	return s.Update(func(ds *BrowserSettings) {
		kept := ds.CustomSearchEngines[:0]
		for _, eng := range ds.CustomSearchEngines {
			if eng.ID != target {
				kept = append(kept, eng)
			}
		}
		ds.CustomSearchEngines = kept
		if ds.SearchEngine == target {
			ds.SearchEngine = defaultSearchEngineID
		}
	})
}

// StartPageAssetDir 返回起始页本地图片资产目录（<dataDir>/plugins-data/plume.browser/startpage/<kind>）。
func (s *BrowserSettingsStore) StartPageAssetDir(kind string) string {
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
func (s *BrowserSettingsStore) SaveStartPageAsset(kind, ext string, data []byte) (string, error) {
	return browserdata.SaveStartPageAssetToDir(s.StartPageAssetDir(kind), kind, ext, data)
}

// ReadStartPageAsset 从起始页本地资产目录安全读取图片字节（严格防路径穿越与软链逃逸）。
func (s *BrowserSettingsStore) ReadStartPageAsset(kind, fileName string) ([]byte, error) {
	return browserdata.ReadStartPageAssetFromDir(s.StartPageAssetDir(kind), kind, fileName)
}

func isSafeChromeProfileDir(name string) bool { return browserdata.IsSafeChromeProfileDir(name) }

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
