// deps.go 定义浏览器原生视图包共享宿主回调契约 Deps、web_surface.* 协议常量与无状态纯计算辅助函数。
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
	// web_surface 通用受控 RPC 方法名常量。
	panelRPCState     = pluginapi.WebSurfaceRPCState
	panelRPCSyncMount = pluginapi.WebSurfaceRPCSyncMount
	panelRPCNavigate  = pluginapi.WebSurfaceRPCNavigate
	panelRPCAction    = pluginapi.WebSurfaceRPCAction

	// web_surface 面板订阅主题常量。
	panelTopicUpdated          = "web_surface.updated"
	panelTopicSettingsUpdated  = "web_surface.settings_updated"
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
)

// Deps 封装宿主在装配期向内置浏览器主面板注入的受控视口与焦点回调（I11）。
// 视图包严禁直接接触底层 WebView 工厂或脚本执行句柄，仅经 BuildViewport 挂载当前受权资源视口。
type Deps struct {
	// BuildViewport 在受控容器内挂载指定 resourceID 对应的网页视口；为 nil 时面板自动展示占位态。
	BuildViewport func(resourceID string)
	// WebViewAvailable 返回宿主当前平台 WebView 引擎是否可用；为 nil 时默认视为可用。
	WebViewAvailable func() bool
	// Focused 返回当前浏览器面板或其独立弹出窗是否处于活跃聚焦状态（用于门控 ⌘T / Ctrl+T 新建标签快捷键）。
	Focused func() bool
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
	Settings      *pluginapi.BrowserSettingsView       `json:"settings,omitempty"`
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

// panelNormalizeViewport 归一化浏览器视口预设、自定义宽高与缩放倍率（与 c9e681b7 / bridge/web 保持一致）。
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

func panelHasBookmark(settings *pluginapi.BrowserSettingsView, rawURL string) bool {
	if settings == nil {
		return false
	}
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return false
	}
	for _, bm := range settings.Bookmarks {
		if strings.EqualFold(strings.TrimSpace(bm.URL), target) {
			return true
		}
	}
	return false
}

func panelMatchBookmarks(settings *pluginapi.BrowserSettingsView, query string, limit int) []pluginapi.BrowserBookmarkView {
	if settings == nil || len(settings.Bookmarks) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = 6
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]pluginapi.BrowserBookmarkView, 0, min(limit, len(settings.Bookmarks)))
	for _, bm := range settings.Bookmarks {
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

func panelBookmarkKey(bm pluginapi.BrowserBookmarkView, idx int) string {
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
