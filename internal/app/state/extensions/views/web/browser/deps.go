// deps.go 定义浏览器原生视图包共享宿主回调契约 Deps、起始页纯视图 DTO、web_surface.* 协议常量与无状态纯计算辅助函数。
package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	// web_surface 通用受控 RPC 方法名与插件私有书签 RPC 常量。
	panelRPCState     = pluginapi.WebSurfaceRPCState
	panelRPCSyncMount = pluginapi.WebSurfaceRPCSyncMount
	panelRPCNavigate  = pluginapi.WebSurfaceRPCNavigate
	panelRPCAction    = pluginapi.WebSurfaceRPCAction
	panelRPCBookmarks = "browser.bookmarks"

	// web_surface 与插件私有书签面板订阅主题常量。
	panelTopicUpdated          = "web_surface.updated"
	panelTopicSettingsUpdated  = "web_surface.settings_updated"
	panelTopicBookmarksUpdated = "browser.bookmarks_updated"
	panelTopicApprovalPending  = "web_surface.approval_pending"
	panelTopicApprovalResolved = "web_surface.approval_resolved"
	panelTopicInspectChanged   = "web_surface.inspect_changed"
	panelTopicTurnFinished     = "web_surface.turn_finished"
	panelTopicSessionDeleted   = "web_surface.session_deleted"
	panelTopicStopTakeover     = "web_surface.stop_takeover"
	panelTopicPopupClosed      = "web_surface.popup_closed"

	browserPanelSlotID  = "browser-panel"
	hostActionOpenPanel = "openPanel"

	// 视口尺寸与缩放边界常量（与 bridge/web 保持 1:1 一致）。
	panelViewportResponsive = "responsive"
	panelViewportDesktop    = "desktop"
	panelViewportTablet     = "tablet"
	panelViewportMobile     = "mobile"
	panelViewportCustom     = "custom"

	panelMinCustomW = 320
	panelMaxCustomW = 3840
	panelMinCustomH = 240
	panelMaxCustomH = 2160
	panelMinZoom    = 0.25
	panelMaxZoom    = 3.0
	panelMaxHistory = 50

	// 起始页背景与图标模式常量（与 state/extensions/browserdata 保持 1:1 一致）。
	spBgModeNone   = "none"
	spBgModePreset = "preset"
	spBgModeCustom = "custom"

	spBgPresetMist   = "mist"
	spBgPresetAurora = "aurora"
	spBgPresetDawn   = "dawn"
	spBgPresetForest = "forest"

	spBlurLevelLight  = 1
	spBlurLevelMedium = 2
	spBlurLevelHeavy  = 3

	spIconModeAuto  = "auto"
	spIconModeText  = "text"
	spIconModeImage = "image"
)

// StartPageAppItem 描述浏览器起始页单枚快捷应用的纯视图数据。
type StartPageAppItem struct {
	ID        string
	Name      string
	URL       string
	IconMode  string
	IconText  string
	IconColor string
	IconFile  string
}

// StartPageBgSpec 描述浏览器起始页背景配置的纯视图数据。
type StartPageBgSpec struct {
	Mode       string
	Preset     string
	CustomFile string
	Blur       bool
	BlurLevel  int
}

// Normalize 归一化背景模式、预设与虚化强度，确保视图渲染不出现非法空值。
func (b StartPageBgSpec) Normalize() StartPageBgSpec {
	out := b
	switch strings.ToLower(strings.TrimSpace(out.Mode)) {
	case spBgModePreset:
		out.Mode = spBgModePreset
	case spBgModeCustom:
		out.Mode = spBgModeCustom
	default:
		out.Mode = spBgModeNone
	}
	switch strings.ToLower(strings.TrimSpace(out.Preset)) {
	case spBgPresetMist, spBgPresetAurora, spBgPresetDawn, spBgPresetForest:
		out.Preset = strings.ToLower(strings.TrimSpace(out.Preset))
	default:
		out.Preset = spBgPresetMist
	}
	if out.Mode == spBgModeCustom && strings.TrimSpace(out.CustomFile) == "" {
		out.Mode = spBgModeNone
	}
	if out.BlurLevel < spBlurLevelLight || out.BlurLevel > spBlurLevelHeavy {
		out.BlurLevel = spBlurLevelMedium
	}
	return out
}

// StartPageEngineItem 描述起始页搜索引擎下拉中的单条引擎选项。
type StartPageEngineItem struct {
	ID     string
	Name   string
	Custom bool
}

// StartPageSnapshot 承载起始页渲染所需的只读配置快照。
type StartPageSnapshot struct {
	SearchEngine        string
	CustomSearchEngines []StartPageEngineItem
	Background          StartPageBgSpec
	Apps                []StartPageAppItem
}

type browserBookmark struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// StartPageDeps 封装宿主向起始页原生视图注入的持久化、图片选择、图标抓取与壁纸烘焙回调。
// 视图包严禁直接执行磁盘 IO、网络请求或原生文件对话框，所有副作用经此接口回落到宿主层。
type StartPageDeps struct {
	// Snapshot 读取起始页最新配置快照；为 nil 时使用视图包内置默认内存态。
	Snapshot func() StartPageSnapshot
	// SaveApp 新增或编辑一条起始页快捷应用。
	SaveApp func(item StartPageAppItem) error
	// DeleteApp 按 ID 删除一条起始页快捷应用。
	DeleteApp func(id string) error
	// ReorderApps 将 fromID 拖拽移动到 toID 所在位置。
	ReorderApps func(fromID, toID string) error
	// UpdateBackground 更新背景模式、预设、自定义文件与虚化配置（blur 为 nil 时不改虚化开关，blurLevel <= 0 时不改档位）。
	UpdateBackground func(mode, preset, customFile string, blur *bool, blurLevel int) error
	// ResetBackground 恢复起始页默认背景（纯色无背景）。
	ResetBackground func() error
	// SetSearchEngine 切换当前默认搜索引擎。
	SetSearchEngine func(id string) error
	// AddSearchEngine 新增自定义搜索引擎模板并设为当前默认引擎。
	AddSearchEngine func(name, tmpl string) error
	// RemoveSearchEngine 删除一条自定义搜索引擎。
	RemoveSearchEngine func(id string) error
	// PickAndSaveImage 异步弹出图片选择框、校验并落盘至起始页资源目录（kind 为 "bg" 或 "icons"）。
	PickAndSaveImage func(kind, title string, onSaved func(fileName string), onErr func(msg string))
	// FetchFavicon 异步抓取目标站点 Favicon PNG 并落盘，结果在 UI 线程经回调返回。
	FetchFavicon func(rawURL string, onDone func(fileName string), onErr func(msg string))
	// ResolveBgBitmap 烘焙并返回起始页全屏壁纸位图。
	ResolveBgBitmap func(mode, preset, file string, blur bool, blurLevel int, dark bool) *ui.Bitmap
	// PresetPreviewBitmap 烘焙并返回背景浮层中的预设缩略图位图。
	PresetPreviewBitmap func(preset string, dark bool) *ui.Bitmap
	// LoadIconBitmap 读取已落盘的快捷应用图标位图。
	LoadIconBitmap func(fileName string) *ui.Bitmap
	// NormalizeURL 归一化并校验起始页快捷应用网址。
	NormalizeURL func(raw string) (string, error)
	// DeriveAppName 根据归一化网址推导默认展示名称。
	DeriveAppName func(normURL string) string
	// DeriveIconText 根据应用名称与网址推导 1–2 字纯文字图标缩写。
	DeriveIconText func(name, rawURL string) string
	// NotifyToast 向宿主弹出轻提示。
	NotifyToast func(text string, isErr bool)
	// OnEngineChanged 搜索引擎变更后仅轻通知设置页，不触发全局域广播。
	OnEngineChanged func()
	// IconColors 返回 8 枚语义色盘键名；为 nil 时使用视图默认色盘列表。
	IconColors func() []string
}

// PanelLocalSnapshot 描述宿主主线程实时采样的浏览器标签、精确锁态与错误状态快照。
// 在真实桌面宿主下用于同帧无延迟同步 Agent 高频进度与单标签状态，零 RPC 排队抖动。
type PanelLocalSnapshot struct {
	SessionID           string
	Tabs                []pluginapi.BrowserTabView
	ActiveTabID         string
	AgentLock           pluginapi.BrowserAgentLockView
	ActiveTabLock       pluginapi.BrowserAgentLockView
	ActiveAgentCount    int
	Crashed             bool
	LoadErr             string
	LoadErrURL          string
	RedirectLoopBlocked bool
	HasLiveWebView      bool
}

// Deps 封装宿主在装配期向内置浏览器主面板注入的受控视口、焦点、单顶栏与起始页回调（I11）。
// 视图包严禁直接接触底层 WebView 工厂或脚本执行句柄，仅经 BuildViewport / BuildViewportStack 挂载受权视口。
type Deps struct {
	// InlineHeaderTabs 为 true 时表明外层面板顶栏已承接平级网页标签投影，面板内部不再重复渲染旧标签条。
	InlineHeaderTabs bool
	// BuildViewport 在受控容器内挂载指定 resourceID 对应的网页视口；为 nil 时面板自动展示占位态。
	BuildViewport func(resourceID string)
	// BuildViewportStack 挂载单一持久 WebView 栈（ZIndex 0/1/2）；非 nil 时优先替代单槽 BuildViewport。
	BuildViewportStack func(stageSize ui.Reader[ui.Size], activeTabID ui.Reader[string], suppressed ui.Reader[bool])
	// WebViewAvailable 返回宿主当前平台 WebView 引擎是否可用；为 nil 时默认视为可用。
	WebViewAvailable func() bool
	// Focused 返回当前浏览器面板或其独立弹出窗是否处于活跃聚焦状态（用于门控 ⌘T / Ctrl+T 新建标签快捷键）。
	Focused func() bool
	// Favicon 返回指定标签页当前实时站点图标位图，供 Chrome Modern 地址栏左侧展示。
	Favicon func(tabID string) *ui.Bitmap
	// TabLockState 返回指定标签页的精确 Agent 锁态（未注入时回退按会话聚合锁与 ActiveAgents 推导）。
	TabLockState func(tabID string) pluginapi.BrowserAgentLockView
	// TabErrorState 返回指定标签页的加载错误详情与重定向循环熔断态。
	TabErrorState func(tabID string) (loadErr, loadErrURL string, loopBlocked bool)
	// OnVisibilityChange 在面板显示/隐藏或卸载时通知宿主执行媒体静音与折叠抑制记录。
	OnVisibilityChange func(shown bool)
	// WatchLocal 订阅宿主零锁合并局部刷新器，接收高频 Agent 步进/加载变化而不经整壳广播。
	WatchLocal func(c *ui.Context, fn func()) func()
	// LocalSnapshot 返回宿主最新实时标签/锁态/错误快照；为 nil 时全量依赖 web_surface.* RPC 快照。
	LocalSnapshot func() *PanelLocalSnapshot
	// UserPinnedTab 返回用户在多 Agent 运行期间是否手动切过标签（避免抢焦跳页）。
	UserPinnedTab func() bool
	// SetUserPinnedTab 标记或清除用户的手动锁定标签页意图。
	SetUserPinnedTab func(pinned bool)
	// StartPage 注入起始页持久化与资源回调；为 nil 时使用视图内置默认内存态。
	StartPage *StartPageDeps
}

type panelInitialCtx struct {
	ResourceID    string                               `json:"resourceId,omitempty"`
	ActiveID      string                               `json:"activeId,omitempty"`
	CWD           string                               `json:"cwd,omitempty"`
	AutoFocus     bool                                 `json:"autoFocus,omitempty"`
	PendingNewTab bool                                 `json:"pendingNewTab,omitempty"`
	State         *pluginapi.WebSurfaceStateResponse   `json:"state,omitempty"`
	Mode          string                               `json:"mode,omitempty"`
	Tabs          []pluginapi.BrowserTabView           `json:"tabs,omitempty"`
	Approvals     []pluginapi.WebSurfaceApprovalView   `json:"approvals,omitempty"`
	AgentLock     *pluginapi.BrowserAgentLockView      `json:"agentLock,omitempty"`
	Inspect       *pluginapi.BrowserInspectCaptureView `json:"inspect,omitempty"`
	Bookmarks     []browserBookmark                    `json:"bookmarks,omitempty"`
	Wall          *pluginapi.BrowserWallInfo           `json:"wall,omitempty"`
	InspectActive bool                                 `json:"inspectActive,omitempty"`
	Notice        string                               `json:"notice,omitempty"`
}

type panelHistoryEntry struct {
	Title string
	URL   string
}

func panelLocFn(fn func(locales.Messages) string) func() string {
	return func() string { return fn(locales.In(locales.ActiveLocale())) }
}

func panelLocNow() locales.Messages {
	return locales.In(ui.Untrack(locales.ActiveLocale))
}

func panelDecodeJSON(raw json.RawMessage, out any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || out == nil {
		return false
	}
	return json.Unmarshal(trimmed, out) == nil
}

func panelMarshalJSON(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func panelFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func panelSanitizeKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func panelScopedKey(v pluginsurface.View) string {
	parts := []string{"browser-panel"}
	if v.Popout {
		parts = append(parts, "pop")
	}
	if win := strings.TrimSpace(v.WindowID); win != "" {
		parts = append(parts, "w-"+panelSanitizeKey(win))
	}
	if sid := strings.TrimSpace(v.SurfaceID); sid != "" {
		parts = append(parts, "s-"+panelSanitizeKey(sid))
	}
	if sess := panelFirstNonEmpty(v.SessionID, v.OwnerSessionID); sess != "" {
		parts = append(parts, "sess-"+panelSanitizeKey(sess))
	}
	if v.TabID > 0 {
		parts = append(parts, fmt.Sprintf("t-%d", v.TabID))
	}
	return strings.Join(parts, "-")
}

func panelReadShown(v pluginsurface.View) bool {
	if v.Shown == nil {
		return true
	}
	return v.Shown.Get()
}

func panelPeekShown(v pluginsurface.View) bool {
	if v.Shown == nil {
		return true
	}
	return ui.Untrack(v.Shown.Get)
}

func panelReadFloat(r ui.Reader[float32]) float32 {
	if r == nil {
		return 0
	}
	return r.Get()
}

func panelPeekFloat(r ui.Reader[float32]) int {
	if r == nil {
		return 0
	}
	v := ui.Untrack(r.Get)
	if v <= 0 {
		return 0
	}
	return int(v)
}

// panelNormalizeViewport 归一化浏览器视口预设、自定义宽高与缩放倍率（与 bridge/web 保持一致）。
func panelNormalizeViewport(vp pluginapi.BrowserViewportSpec) pluginapi.BrowserViewportSpec {
	out := vp
	preset := strings.ToLower(strings.TrimSpace(out.Preset))
	if preset == "" && (out.Width > 0 || out.Height > 0) {
		preset = panelViewportCustom
	}
	switch preset {
	case panelViewportDesktop:
		out.Preset = panelViewportDesktop
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
	case panelViewportTablet:
		out.Preset = panelViewportTablet
		if out.Width <= 0 {
			out.Width = 768
		}
		if out.Height <= 0 {
			out.Height = 1024
		}
	case panelViewportMobile:
		out.Preset = panelViewportMobile
		if out.Width <= 0 {
			out.Width = 390
		}
		if out.Height <= 0 {
			out.Height = 844
		}
	case panelViewportCustom:
		out.Preset = panelViewportCustom
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
		out.Width = min(max(out.Width, panelMinCustomW), panelMaxCustomW)
		out.Height = min(max(out.Height, panelMinCustomH), panelMaxCustomH)
	default:
		out.Preset = panelViewportResponsive
		out.Width = 0
		out.Height = 0
	}
	if out.Zoom <= 0 {
		out.Zoom = 1.0
	} else if out.Zoom < panelMinZoom {
		out.Zoom = panelMinZoom
	} else if out.Zoom > panelMaxZoom {
		out.Zoom = panelMaxZoom
	}
	return out
}

func panelHasBookmark(bookmarks []browserBookmark, rawURL string) bool {
	target := strings.TrimSpace(rawURL)
	if target == "" || len(bookmarks) == 0 {
		return false
	}
	for _, bm := range bookmarks {
		if strings.EqualFold(strings.TrimSpace(bm.URL), target) {
			return true
		}
	}
	return false
}

func panelMatchBookmarks(bookmarks []browserBookmark, query string, limit int) []browserBookmark {
	if len(bookmarks) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = 6
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]browserBookmark, 0, min(limit, len(bookmarks)))
	for _, bm := range bookmarks {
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

func panelBookmarkKey(bm browserBookmark, idx int) string {
	if id := strings.TrimSpace(bm.ID); id != "" {
		return panelSanitizeKey(id)
	}
	if u := strings.TrimSpace(bm.URL); u != "" {
		return fmt.Sprintf("u-%d-%s", idx, panelSanitizeKey(u))
	}
	return fmt.Sprintf("i-%d", idx)
}

func panelColorOf(r ui.Reader[theme.Palette], pick func(theme.Palette) s.Color) func() s.Color {
	return theme.ColorOf(r, pick)
}

func panelTabTitle(t pluginapi.BrowserTabView) string {
	if lbl := strings.TrimSpace(t.Title); lbl != "" {
		return lbl
	}
	if u := strings.TrimSpace(t.URL); u != "" {
		return u
	}
	return t.ID
}

func panelZoomPercent(vp pluginapi.BrowserViewportSpec) string {
	zoom := vp.Zoom
	if zoom <= 0 {
		zoom = 1.0
	}
	return fmt.Sprintf("%.0f%%", zoom*100)
}
