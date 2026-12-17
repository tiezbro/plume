// settings_state.go 定义 V24 浏览器设置页的纯主线程响应式状态、快照归一化、
// 权威状态同步（保护正在编辑的草稿）、弹层开关与响应式双语文案辅助（零互斥锁）。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	browserSettingsRPCMethod       = "browser.settings"
	browserSettingsLinkOpenMethod  = "link.open"
	browserSettingsSlotID          = "browser-settings"
	browserSettingsUpdatedTopic    = "web_surface.settings_updated"
	browserSettingsDefaultEngineID = "bing"
	browserSettingsCustomEngineID  = "custom"
	browserSettingsDefaultZoom     = 1.0
)

type browserSettingsEnginePreset struct {
	id   string
	name string
}

var (
	browserSettingsZoomPresets = []float64{0.75, 0.9, 1.0, 1.1, 1.25, 1.5}
	browserSettingsEngines     = []browserSettingsEnginePreset{
		{id: "bing", name: "Bing"},
		{id: "google", name: "Google"},
		{id: "duckduckgo", name: "DuckDuckGo"},
		{id: "baidu", name: "Baidu"},
	}
)

type browserSettingsState struct {
	view       pluginsurface.View
	uiCtx      *ui.Context
	lifeCtx    context.Context
	lifeCancel context.CancelFunc

	// 主线程独占状态（严禁加锁）。
	disposed                 bool
	reqGen                   uint64
	bookmarksGen             uint64
	bookmarksVer             uint64
	fdaGuideGen              uint64
	fdaGuideActive           bool
	pendingAutoFDAGuide      bool
	pendingFDABaselineSyncAt int64
	profilesChecked          bool
	customFocused            bool
	customDirty              bool
	settings                 pluginapi.BrowserSettingsView
	bookmarks                []browserBookmark
	engineAnchor             ui.Element
	zoomAnchor               ui.Element
	profileAnchor            ui.Element

	revSig              *ui.Signal[uint64]
	defaultOpenSig      *ui.Signal[bool]
	defaultZoomSig      *ui.Signal[float64]
	engineSig           *ui.Signal[string]
	chromeSyncSig       *ui.Signal[bool]
	chromeProfileSig    *ui.Signal[string]
	customDraftSig      *ui.Signal[string]
	customErrSig        *ui.Signal[string]
	newBookmarkTitleSig *ui.Signal[string]
	newBookmarkURLSig   *ui.Signal[string]
	bookmarkErrSig      *ui.Signal[string]
	engineMenuOpenSig   *ui.Signal[bool]
	zoomMenuOpenSig     *ui.Signal[bool]
	profileMenuOpenSig  *ui.Signal[bool]
	syncConfirmOpenSig  *ui.Signal[bool]
	clearConfirmOpenSig *ui.Signal[bool]
	busySig             *ui.Signal[bool]
	noticeToneSig       *ui.Signal[feedback.NoticeTone]
	noticeMsgSig        *ui.Signal[string]
}

func newBrowserSettingsState(v pluginsurface.View, uiCtx *ui.Context) *browserSettingsState {
	initSt := decodeInitialBrowserSettings(v.InitialContext)
	initBMs := decodeInitialBrowserBookmarks(v.InitialContext)
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &browserSettingsState{
		view:                v,
		uiCtx:               uiCtx,
		lifeCtx:             lifeCtx,
		lifeCancel:          lifeCancel,
		settings:            initSt,
		bookmarks:           initBMs,
		revSig:              ui.NewSignal[uint64](0),
		defaultOpenSig:      ui.NewSignal(initSt.DefaultOpenLinks),
		defaultZoomSig:      ui.NewSignal(initSt.DefaultZoom),
		engineSig:           ui.NewSignal(initSt.SearchEngine),
		chromeSyncSig:       ui.NewSignal(initSt.ChromeCookieSync && initSt.ChromeSyncConfirmed),
		chromeProfileSig:    ui.NewSignal(initSt.ChromeProfile),
		customDraftSig:      ui.NewSignal(initSt.CustomSearchURL),
		customErrSig:        ui.NewSignal(""),
		newBookmarkTitleSig: ui.NewSignal(""),
		newBookmarkURLSig:   ui.NewSignal(""),
		bookmarkErrSig:      ui.NewSignal(""),
		engineMenuOpenSig:   ui.NewSignal(false),
		zoomMenuOpenSig:     ui.NewSignal(false),
		profileMenuOpenSig:  ui.NewSignal(false),
		syncConfirmOpenSig:  ui.NewSignal(false),
		clearConfirmOpenSig: ui.NewSignal(false),
		busySig:             ui.NewSignal(false),
		noticeToneSig:       ui.NewSignal(feedback.NoticeNeutral),
		noticeMsgSig:        ui.NewSignal(""),
	}
}

func defaultBrowserSettingsSnapshot() pluginapi.BrowserSettingsView {
	return pluginapi.BrowserSettingsView{
		DefaultOpenLinks: true,
		DefaultZoom:      browserSettingsDefaultZoom,
		SearchEngine:     browserSettingsDefaultEngineID,
		ChromeProfiles:   []pluginapi.BrowserChromeProfileView{},
	}
}

func normalizeBrowserSettingsSnapshot(st pluginapi.BrowserSettingsView) pluginapi.BrowserSettingsView {
	out := st
	if out.DefaultZoom <= 0 {
		out.DefaultZoom = browserSettingsDefaultZoom
	} else if out.DefaultZoom < 0.5 {
		out.DefaultZoom = 0.5
	} else if out.DefaultZoom > 2.0 {
		out.DefaultZoom = 2.0
	}
	eng := strings.TrimSpace(strings.ToLower(out.SearchEngine))
	validEng := eng == browserSettingsCustomEngineID
	for _, p := range browserSettingsEngines {
		if p.id == eng {
			validEng = true
			break
		}
	}
	if !validEng {
		eng = browserSettingsDefaultEngineID
	}
	out.SearchEngine = eng
	out.CustomSearchURL = strings.TrimSpace(out.CustomSearchURL)
	out.ChromeProfile = strings.TrimSpace(out.ChromeProfile)
	if out.ChromeProfiles == nil {
		out.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
	}
	return out
}

func decodeInitialBrowserSettings(raw json.RawMessage) pluginapi.BrowserSettingsView {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return defaultBrowserSettingsSnapshot()
	}
	var wrapped pluginapi.WebBrowserSettingsResponse
	if json.Unmarshal(trimmed, &wrapped) == nil &&
		(wrapped.Settings.SearchEngine != "" || wrapped.Settings.DefaultZoom > 0 || wrapped.Settings.ChromeSyncStatus != nil) {
		return normalizeBrowserSettingsSnapshot(wrapped.Settings)
	}
	var direct pluginapi.BrowserSettingsView
	if json.Unmarshal(trimmed, &direct) == nil &&
		(direct.SearchEngine != "" || direct.DefaultZoom > 0 || direct.ChromeSyncStatus != nil) {
		return normalizeBrowserSettingsSnapshot(direct)
	}
	return defaultBrowserSettingsSnapshot()
}

func decodeInitialBrowserBookmarks(raw json.RawMessage) []browserBookmark {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return []browserBookmark{}
	}
	var env struct {
		Bookmarks []browserBookmark `json:"bookmarks,omitempty"`
	}
	if json.Unmarshal(trimmed, &env) == nil && len(env.Bookmarks) > 0 {
		return append([]browserBookmark(nil), env.Bookmarks...)
	}
	return []browserBookmark{}
}

func (st *browserSettingsState) applyBookmarks(next []browserBookmark, version uint64, invalidateReads bool) {
	if version > 0 {
		if version < st.bookmarksVer {
			return
		}
		st.bookmarksVer = version
	}
	// 收到事件或写操作结果时使早先在途的只读 list 失效，但不打断正在进行的写操作回调。
	if invalidateReads {
		st.bookmarksGen++
	}
	if next == nil {
		next = []browserBookmark{}
	}
	st.bookmarks = append([]browserBookmark(nil), next...)
	st.bumpRev()
}

func (st *browserSettingsState) bumpRev() {
	st.revSig.Set(st.revSig.Peek() + 1)
}

func (st *browserSettingsState) setNotice(tone feedback.NoticeTone, msg string) {
	st.noticeToneSig.Set(tone)
	st.noticeMsgSig.Set(strings.TrimSpace(msg))
}

func (st *browserSettingsState) clearNotice() {
	if st.noticeMsgSig.Peek() != "" {
		st.noticeMsgSig.Set("")
	}
}

func (st *browserSettingsState) chromeSyncSupported() bool {
	if st.settings.ChromeSyncStatus != nil {
		return st.settings.ChromeSyncStatus.Supported
	}
	return runtime.GOOS == "darwin"
}

func (st *browserSettingsState) applyAuthoritative(next pluginapi.BrowserSettingsView) {
	norm := normalizeBrowserSettingsSnapshot(next)
	if len(norm.ChromeProfiles) == 0 && len(st.settings.ChromeProfiles) > 0 {
		norm.ChromeProfiles = append([]pluginapi.BrowserChromeProfileView(nil), st.settings.ChromeProfiles...)
	}
	st.settings = norm

	if st.defaultOpenSig.Peek() != norm.DefaultOpenLinks {
		st.defaultOpenSig.Set(norm.DefaultOpenLinks)
	}
	if math.Abs(st.defaultZoomSig.Peek()-norm.DefaultZoom) > 0.001 {
		st.defaultZoomSig.Set(norm.DefaultZoom)
	}
	if st.engineSig.Peek() != norm.SearchEngine {
		st.engineSig.Set(norm.SearchEngine)
	}
	syncOn := norm.ChromeCookieSync && norm.ChromeSyncConfirmed
	if st.chromeSyncSig.Peek() != syncOn {
		st.chromeSyncSig.Set(syncOn)
	}
	if st.chromeProfileSig.Peek() != norm.ChromeProfile {
		st.chromeProfileSig.Set(norm.ChromeProfile)
	}
	// 后台刷新时严格保护正在编辑或尚未提交的自定义搜索引擎草稿，绝不覆写用户输入。
	if !st.customFocused && !st.customDirty && st.customDraftSig.Peek() != norm.CustomSearchURL {
		st.customDraftSig.Set(norm.CustomSearchURL)
	}
	shouldOpenFDAGuide := st.consumePendingAutoFDAGuide(norm)
	st.bumpRev()
	if shouldOpenFDAGuide {
		st.openFDAGuideIfIdle()
	}
}

func (st *browserSettingsState) currentChromeLastSyncAt() int64 {
	if st.settings.ChromeSyncStatus == nil {
		return 0
	}
	return st.settings.ChromeSyncStatus.LastSyncAtUnix
}

func (st *browserSettingsState) armAutoFDAGuide() {
	st.pendingAutoFDAGuide = true
	st.pendingFDABaselineSyncAt = st.currentChromeLastSyncAt()
}

func (st *browserSettingsState) consumePendingAutoFDAGuide(norm pluginapi.BrowserSettingsView) bool {
	if !st.pendingAutoFDAGuide {
		return false
	}
	if !norm.ChromeCookieSync || !norm.ChromeSyncConfirmed {
		st.pendingAutoFDAGuide = false
		return false
	}
	status := norm.ChromeSyncStatus
	if status == nil {
		return false
	}
	if status.NeedsFDA {
		st.pendingAutoFDAGuide = false
		return true
	}
	if status.Paused || status.LastSyncAtUnix > st.pendingFDABaselineSyncAt {
		st.pendingAutoFDAGuide = false
	}
	return false
}

func (st *browserSettingsState) setEngineMenuOpen(open bool) {
	if open {
		st.zoomMenuOpenSig.Set(false)
		st.profileMenuOpenSig.Set(false)
	}
	st.engineMenuOpenSig.Set(open)
}

func (st *browserSettingsState) setZoomMenuOpen(open bool) {
	if open {
		st.engineMenuOpenSig.Set(false)
		st.profileMenuOpenSig.Set(false)
	}
	st.zoomMenuOpenSig.Set(open)
}

func (st *browserSettingsState) setProfileMenuOpen(open bool) {
	if open {
		st.engineMenuOpenSig.Set(false)
		st.zoomMenuOpenSig.Set(false)
	}
	st.profileMenuOpenSig.Set(open)
}

func (st *browserSettingsState) setSyncConfirmOpen(open bool) {
	if open {
		st.engineMenuOpenSig.Set(false)
		st.zoomMenuOpenSig.Set(false)
		st.profileMenuOpenSig.Set(false)
	}
	st.syncConfirmOpenSig.Set(open)
}

func (st *browserSettingsState) setClearConfirmOpen(open bool) {
	if open {
		st.engineMenuOpenSig.Set(false)
		st.zoomMenuOpenSig.Set(false)
		st.profileMenuOpenSig.Set(false)
	}
	st.clearConfirmOpenSig.Set(open)
}

func settingsValidCustomSearchURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > pluginapi.MaxViewURLLen {
		return false
	}
	replaced := strings.NewReplacer("%s", "q", "{query}", "q").Replace(trimmed)
	return pluginapi.IsSafeHTTPURL(replaced)
}

func settingsFormatZoomPercent(z float64) string {
	if z <= 0 {
		z = browserSettingsDefaultZoom
	}
	return fmt.Sprintf("%d%%", int(math.Round(z*100)))
}

func settingsSearchEngineLabel(id string) string {
	for _, e := range browserSettingsEngines {
		if e.id == id {
			return e.name
		}
	}
	if strings.EqualFold(id, browserSettingsCustomEngineID) {
		return "Custom URL"
	}
	return "Bing"
}

func (st *browserSettingsState) selectedProfileDisplayLabel() string {
	dir := strings.TrimSpace(st.chromeProfileSig.Get())
	_ = st.revSig.Get()
	if dir == "" {
		return locales.BrowserSettingsChromeProfileAuto()
	}
	for _, prof := range st.settings.ChromeProfiles {
		if prof.Dir == dir {
			if name := strings.TrimSpace(prof.DisplayName); name != "" {
				return name
			}
			return prof.Dir
		}
	}
	return dir
}

func settingsBookmarkKey(b browserBookmark) string {
	if id := strings.TrimSpace(b.ID); id != "" {
		return id
	}
	return strings.TrimSpace(b.URL)
}
