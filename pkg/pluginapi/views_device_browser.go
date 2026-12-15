// views_device_browser.go 定义 web.browser 受控能力枚举与动作名、受控浏览器全部脱敏 DTO
// 及视口、元素、交互动作、配置与链接路由边界校验（结构上绝不含明文 Cookie 值或原生页面句柄）。
package pluginapi

import (
	"encoding/json"
	"slices"
	"strings"
)

// CapBrowser 与浏览器动作及配额常量定义受控浏览器能力位、7 项动作名与列表上限。
const (
	CapBrowser                 Capability = "web.browser"
	WebBrowserActionOpen                  = "open"
	WebBrowserActionAct                   = "act"
	WebBrowserActionTabs                  = "tabs"
	WebBrowserActionViewport              = "viewport"
	WebBrowserActionScreenshot            = "screenshot"
	WebBrowserActionSettings              = "settings"
	WebBrowserActionLinkRoute             = "link_route"
	MaxWebBrowserElements                 = 120
	MaxWebBrowserSteps                    = 20
	MaxWebBrowserTabs                     = 20
	MaxWebBrowserBookmarks                = 200
	MaxWebBrowserDialogs                  = 32
)

type (
	// BrowserViewportSpec 描述单个浏览器标签页的视口预设、自定义尺寸与缩放倍率。
	BrowserViewportSpec struct {
		Preset string  `json:"preset,omitempty"`
		Width  int     `json:"width,omitempty"`
		Height int     `json:"height,omitempty"`
		Zoom   float64 `json:"zoom,omitempty"`
	}
	// BrowserPopupLoginView 描述登录弹窗关闭后自动回写并重新校验来源页登录墙的脱敏结果。
	BrowserPopupLoginView struct {
		PopupURL        string `json:"popupUrl,omitempty"`
		OpenerURL       string `json:"openerUrl,omitempty"`
		OpenerTitle     string `json:"openerTitle,omitempty"`
		Wall            string `json:"wall,omitempty"`
		WallCleared     bool   `json:"wallCleared,omitempty"`
		CompletedAtUnix int64  `json:"completedAtUnix,omitempty"`
	}
	// BrowserAgentLeaseView 描述单个 Agent 在浏览器标签页上的实时活动租约。
	BrowserAgentLeaseView struct {
		AgentID       string `json:"agentId"`
		AgentLabel    string `json:"agentLabel,omitempty"`
		ColorIndex    int    `json:"colorIndex,omitempty"`
		Phase         string `json:"phase,omitempty"`
		ActionLabel   string `json:"actionLabel,omitempty"`
		StepIndex     int    `json:"stepIndex,omitempty"`
		StepTotal     int    `json:"stepTotal,omitempty"`
		UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
	}
	// BrowserTabView 描述单个浏览器标签页的脱敏元信息快照（绝不含原生页面句柄或私有路径）。
	BrowserTabView struct {
		ID             string                  `json:"id"`
		SessionID      string                  `json:"sessionId,omitempty"`
		URL            string                  `json:"url,omitempty"`
		Title          string                  `json:"title,omitempty"`
		ActiveForUser  bool                    `json:"activeForUser,omitempty"`
		ActiveForAgent bool                    `json:"activeForAgent,omitempty"`
		ActiveAgents   []BrowserAgentLeaseView `json:"activeAgents,omitempty"`
		Loaded         bool                    `json:"loaded,omitempty"`
		Loading        bool                    `json:"loading,omitempty"`
		Audible        bool                    `json:"audible,omitempty"`
		AudioMuted     bool                    `json:"audioMuted,omitempty"`
		Creating       bool                    `json:"creating,omitempty"`
		IsCrashed      bool                    `json:"isCrashed,omitempty"`
		CanGoBack      bool                    `json:"canGoBack,omitempty"`
		CanGoForward   bool                    `json:"canGoForward,omitempty"`
		Viewport       BrowserViewportSpec     `json:"viewport,omitempty"`
		LastPopupLogin *BrowserPopupLoginView  `json:"lastPopupLogin,omitempty"`
	}
	// BrowserElementView 描述页面上可被自动化交互的单个 DOM 元素脱敏摘要。
	BrowserElementView struct {
		Index    int    `json:"index"`
		Ref      string `json:"ref,omitempty"`
		Tag      string `json:"tag"`
		Role     string `json:"role,omitempty"`
		Type     string `json:"type,omitempty"`
		Text     string `json:"text,omitempty"`
		Selector string `json:"selector"`
		Href     string `json:"href,omitempty"`
		Disabled bool   `json:"disabled,omitempty"`
	}
	// BrowserDialogRecord 描述自动化执行期间被自动拦截的页面弹窗记录。
	BrowserDialogRecord struct {
		Type    string `json:"type"`
		Message string `json:"message,omitempty"`
	}
	// BrowserWallInfo 描述页面检测到的登录墙或人机验证墙脱敏提示信息。
	BrowserWallInfo struct {
		Kind     string `json:"kind,omitempty"`
		Provider string `json:"provider,omitempty"`
		Reason   string `json:"reason,omitempty"`
		Hint     string `json:"hint,omitempty"`
	}
	// BrowserAgentLockView 描述浏览器会话当前 Agent 独占操作锁定与虚拟光标状态。
	BrowserAgentLockView struct {
		Locked        bool   `json:"locked"`
		Phase         string `json:"phase,omitempty"`
		TabID         string `json:"tabId,omitempty"`
		AgentID       string `json:"agentId,omitempty"`
		AgentLabel    string `json:"agentLabel,omitempty"`
		ColorIndex    int    `json:"colorIndex,omitempty"`
		ActionLabel   string `json:"actionLabel,omitempty"`
		StepIndex     int    `json:"stepIndex,omitempty"`
		StepTotal     int    `json:"stepTotal,omitempty"`
		ActiveCount   int    `json:"activeCount,omitempty"`
		QueuedCount   int    `json:"queuedCount,omitempty"`
		Reason        string `json:"reason,omitempty"`
		UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
	}
	// BrowserInspectCaptureView 描述元素检视模式捕获到的页面元素结构化脱敏快照。
	BrowserInspectCaptureView struct {
		TabID     string            `json:"tabId,omitempty"`
		URL       string            `json:"url,omitempty"`
		Title     string            `json:"title,omitempty"`
		Selector  string            `json:"selector"`
		Tag       string            `json:"tag,omitempty"`
		Text      string            `json:"text,omitempty"`
		OuterHTML string            `json:"outerHtml,omitempty"`
		Styles    map[string]string `json:"styles,omitempty"`
		MediaRef  string            `json:"mediaRef,omitempty"`
	}
	// BrowserBookmarkView 描述单条浏览器收藏书签的脱敏视图。
	BrowserBookmarkView struct {
		ID    string `json:"id,omitempty"`
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	// BrowserChromeProfileView 描述可选同步的 Chrome 配置目录脱敏元数据（不含 Cookie 值或本机路径）。
	BrowserChromeProfileView struct {
		Dir         string `json:"dir"`
		DisplayName string `json:"displayName"`
		Active      bool   `json:"active,omitempty"`
		HasCookies  bool   `json:"hasCookies,omitempty"`
	}
	// BrowserChromeSyncStatusView 描述 Chrome Cookie 单向同步的脱敏状态（结构上绝不含 Cookie 值）。
	BrowserChromeSyncStatusView struct {
		Supported      bool   `json:"supported"`
		Enabled        bool   `json:"enabled"`
		NeedsFDA       bool   `json:"needsFda,omitempty"`
		SyncedCount    int    `json:"syncedCount,omitempty"`
		SkippedPart    int    `json:"skippedPart,omitempty"`
		LastSyncAtUnix int64  `json:"lastSyncAtUnix,omitempty"`
		LastErrMessage string `json:"lastErrMessage,omitempty"`
		Paused         bool   `json:"paused,omitempty"`
		ActiveProfile  string `json:"activeProfile,omitempty"`
	}
	// BrowserSettingsView 描述内置浏览器持久化配置与 Chrome 同步脱敏状态汇总。
	BrowserSettingsView struct {
		DefaultOpenLinks    bool                         `json:"defaultOpenLinks"`
		DefaultZoom         float64                      `json:"defaultZoom,omitempty"`
		SearchEngine        string                       `json:"searchEngine"`
		CustomSearchURL     string                       `json:"customSearchUrl,omitempty"`
		Bookmarks           []BrowserBookmarkView        `json:"bookmarks,omitempty"`
		ChromeCookieSync    bool                         `json:"chromeCookieSync,omitempty"`
		ChromeSyncConfirmed bool                         `json:"chromeSyncConfirmed,omitempty"`
		ChromeProfile       string                       `json:"chromeProfile,omitempty"`
		ChromeProfiles      []BrowserChromeProfileView   `json:"chromeProfiles,omitempty"`
		ChromeSyncStatus    *BrowserChromeSyncStatusView `json:"chromeSyncStatus,omitempty"`
	}
	// WebBrowserOpenRequest 描述在受控浏览器中打开链接或本机单 HTML 文件的请求载荷。
	WebBrowserOpenRequest struct {
		SessionID  string `json:"sessionId,omitempty"`
		URL        string `json:"url"`
		NewTab     bool   `json:"newTab,omitempty"`
		FromAgent  bool   `json:"fromAgent,omitempty"`
		AgentID    string `json:"agentId,omitempty"`
		AgentLabel string `json:"agentLabel,omitempty"`
		// Viewport 在采集首份快照前生效，省略时沿用标签页或宿主的默认视口。
		Viewport *BrowserViewportSpec `json:"viewport,omitempty"`
	}
	// WebBrowserOpenResponse 描述受控打开页面后的标签信息、正文快照、可交互元素与墙信号。
	WebBrowserOpenResponse struct {
		Tab              BrowserTabView        `json:"tab"`
		Text             string                `json:"text,omitempty"`
		TotalChars       int                   `json:"totalChars,omitempty"`
		Offset           int                   `json:"offset,omitempty"`
		NextOffset       int                   `json:"nextOffset,omitempty"`
		FallbackFullPage bool                  `json:"fallbackFullPage,omitempty"`
		ViewportWidth    int                   `json:"viewportWidth,omitempty"`
		ViewportHeight   int                   `json:"viewportHeight,omitempty"`
		Elements         []BrowserElementView  `json:"elements,omitempty"`
		Dialogs          []BrowserDialogRecord `json:"dialogs,omitempty"`
		Wall             *BrowserWallInfo      `json:"wall,omitempty"`
		Denied           bool                  `json:"denied,omitempty"`
		DenyReason       string                `json:"denyReason,omitempty"`
	}
	// WebBrowserActRequest 描述对指定浏览器标签页执行单步或批量动作流水线的请求载荷。
	WebBrowserActRequest struct {
		TabID         string                 `json:"tabId,omitempty"`
		AgentID       string                 `json:"agentId,omitempty"`
		AgentLabel    string                 `json:"agentLabel,omitempty"`
		Action        string                 `json:"action,omitempty"`
		Ref           string                 `json:"ref,omitempty"`
		Selector      string                 `json:"selector,omitempty"`
		Text          string                 `json:"text,omitempty"`
		X             int                    `json:"x,omitempty"`
		Y             int                    `json:"y,omitempty"`
		ToX           int                    `json:"toX,omitempty"`
		ToY           int                    `json:"toY,omitempty"`
		ToRef         string                 `json:"toRef,omitempty"`
		ToSelector    string                 `json:"toSelector,omitempty"`
		DX            int                    `json:"dx,omitempty"`
		DY            int                    `json:"dy,omitempty"`
		Key           string                 `json:"key,omitempty"`
		Script        string                 `json:"script,omitempty"`
		WaitMs        int                    `json:"waitMs,omitempty"`
		TimeoutMs     int                    `json:"timeoutMs,omitempty"`
		State         string                 `json:"state,omitempty"`
		Label         string                 `json:"label,omitempty"`
		Steps         []WebBrowserActRequest `json:"steps,omitempty"`
		Read          bool                   `json:"read,omitempty"`
		UserInitiated bool                   `json:"userInitiated,omitempty"`
		Offset        int                    `json:"offset,omitempty"`
		MaxChars      int                    `json:"maxChars,omitempty"`
	}
	// WebBrowserActResponse 描述浏览器单步或批量交互动作的执行回执与可选页快照。
	WebBrowserActResponse struct {
		TabID            string                  `json:"tabId"`
		URL              string                  `json:"url,omitempty"`
		Title            string                  `json:"title,omitempty"`
		Action           string                  `json:"action,omitempty"`
		OK               bool                    `json:"ok"`
		Message          string                  `json:"message,omitempty"`
		Value            json.RawMessage         `json:"value,omitempty"`
		TargetText       string                  `json:"targetText,omitempty"`
		Occluded         bool                    `json:"occluded,omitempty"`
		OccludedBy       string                  `json:"occludedBy,omitempty"`
		OccludedSelector string                  `json:"occludedSelector,omitempty"`
		CompletedSteps   int                     `json:"completedSteps,omitempty"`
		TotalSteps       int                     `json:"totalSteps,omitempty"`
		Dialogs          []BrowserDialogRecord   `json:"dialogs,omitempty"`
		Page             *WebBrowserOpenResponse `json:"page,omitempty"`
		Denied           bool                    `json:"denied,omitempty"`
	}
	// WebBrowserTabsRequest 描述列举、新建、切换、关闭或清理会话浏览器标签页的请求载荷。
	WebBrowserTabsRequest struct {
		SessionID  string `json:"sessionId,omitempty"`
		Op         string `json:"op"`
		TabID      string `json:"tabId,omitempty"`
		FromAgent  bool   `json:"fromAgent,omitempty"`
		AgentID    string `json:"agentId,omitempty"`
		AgentLabel string `json:"agentLabel,omitempty"`
	}
	// WebBrowserTabsResponse 描述会话标签页集合、当前活跃标签与 Agent 锁定状态的响应载荷。
	WebBrowserTabsResponse struct {
		Tabs      []BrowserTabView      `json:"tabs"`
		ActiveTab *BrowserTabView       `json:"activeTab,omitempty"`
		ClosedID  string                `json:"closedId,omitempty"`
		MaxTabs   int                   `json:"maxTabs,omitempty"`
		AgentLock *BrowserAgentLockView `json:"agentLock,omitempty"`
	}
	// WebBrowserViewportRequest 描述调整目标标签页视口预设、尺寸与缩放倍率的请求载荷。
	WebBrowserViewportRequest struct {
		TabID      string              `json:"tabId,omitempty"`
		AgentID    string              `json:"agentId,omitempty"`
		AgentLabel string              `json:"agentLabel,omitempty"`
		Viewport   BrowserViewportSpec `json:"viewport"`
		FromAgent  bool                `json:"fromAgent,omitempty"`
	}
	// WebBrowserScreenshotRequest 描述对指定或当前活跃浏览器标签页截屏的请求载荷。
	WebBrowserScreenshotRequest struct {
		TabID      string `json:"tabId,omitempty"`
		SavePath   string `json:"savePath,omitempty"`
		AgentID    string `json:"agentId,omitempty"`
		AgentLabel string `json:"agentLabel,omitempty"`
	}
	// WebBrowserScreenshotResponse 描述浏览器标签页截屏落盘后的媒体引用与页面信息响应载荷。
	WebBrowserScreenshotResponse struct {
		TabID     string `json:"tabId"`
		URL       string `json:"url,omitempty"`
		Title     string `json:"title,omitempty"`
		MediaRef  string `json:"mediaRef"`
		SavedPath string `json:"savedPath,omitempty"`
		MIME      string `json:"mime,omitempty"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Bytes     int64  `json:"bytes,omitempty"`
	}
	// WebBrowserSettingsRequest 描述读写浏览器配置、管理书签与触发 Chrome 同步的请求载荷。
	WebBrowserSettingsRequest struct {
		Op           string               `json:"op"`
		Settings     *BrowserSettingsView `json:"settings,omitempty"`
		Bookmark     *BrowserBookmarkView `json:"bookmark,omitempty"`
		BookmarkKey  string               `json:"bookmarkKey,omitempty"`
		GestureToken string               `json:"gestureToken,omitempty"`
	}
	// WebBrowserSettingsResponse 描述浏览器配置与同步脱敏状态响应载荷。
	WebBrowserSettingsResponse struct {
		Settings BrowserSettingsView `json:"settings"`
	}
	// WebBrowserLinkRouteRequest 描述判定并执行应用内链接路由策略的请求载荷。
	WebBrowserLinkRouteRequest struct {
		URL           string `json:"url"`
		ForceExternal bool   `json:"forceExternal,omitempty"`
	}
	// WebBrowserLinkRouteResponse 描述链接路由判定结果（应用内打开、系统浏览器或拦截）。
	WebBrowserLinkRouteResponse struct {
		Route   string          `json:"route"`
		Scheme  string          `json:"scheme,omitempty"`
		Reason  string          `json:"reason,omitempty"`
		Tab     *BrowserTabView `json:"tab,omitempty"`
		Handled bool            `json:"handled"`
	}
)

func isWebProfile(s string) bool {
	return isDisp(s, 128) && s != "." && !strings.Contains(s, "..") && !strings.ContainsAny(s, `/\`)
}

func isWebSearchURL(raw string) bool {
	if raw == "" {
		return true
	}
	replaced := strings.NewReplacer("%s", "q", "{query}", "q").Replace(raw)
	return len(raw) <= MaxViewURLLen && IsSafeHTTPURL(replaced)
}

func validateBrowserActStep(s WebBrowserActRequest) error {
	okAct := slices.Contains([]string{
		"read", "click", "type", "hover", "move", "drag", "scroll",
		"press", "eval", "wait", "wait_for", "back", "forward", "reload",
	}, s.Action)
	okState := slices.Contains([]string{"", "visible", "hidden", "attached", "detached"}, s.State)
	okRef := isOptDisp(s.Ref, 64) && isOptDisp(s.ToRef, 64) &&
		isOptDisp(s.Selector, 1024) && isOptDisp(s.ToSelector, 1024)
	okText := isOptDisp(s.Key, 64) && isOptDisp(s.Label, 128) &&
		isOptText(s.Text, MaxViewTextBytes) && isOptText(s.Script, MaxViewTextBytes)
	okTime := s.WaitMs >= 0 && s.WaitMs <= 10000 && s.TimeoutMs >= 0 && s.TimeoutMs <= 10000
	return sshOK(okAct && okState && okRef && okText && okTime, "bad browser act step")
}

// Validate 校验浏览器视口规格的预设、尺寸与缩放倍率范围。
func (v BrowserViewportSpec) Validate() error {
	okPreset := slices.Contains([]string{"", "responsive", "desktop", "tablet", "mobile", "custom"}, v.Preset)
	okSize := v.Width >= 0 && v.Width <= 3840 && v.Height >= 0 && v.Height <= 2160
	return sshOK(okPreset && okSize && isWebZoom(v.Zoom, 0.25, 3.0), "bad viewport")
}

// Validate 校验登录弹窗回写脱敏视图的地址、标题、墙类型与时间戳边界。
func (p BrowserPopupLoginView) Validate() error {
	okWall := slices.Contains([]string{"", "sign-in", "verification"}, p.Wall)
	okMeta := isWebURL(p.PopupURL, false) && isWebURL(p.OpenerURL, false) &&
		isOptDisp(p.OpenerTitle, MaxViewTitleRunes) && okWall && isSafeNonNeg(p.CompletedAtUnix)
	return sshOK(okMeta, "bad popup login")
}

// Validate 校验单个 Agent 浏览器标签页活动租约的阶段、步骤计数与时间戳。
func (l BrowserAgentLeaseView) Validate() error {
	okPhase := slices.Contains([]string{"", "acting", "thinking", "queued"}, l.Phase)
	okSteps := l.StepIndex >= 0 && l.StepTotal >= 0 && l.StepTotal <= 10000
	okMeta := isDisp(l.AgentID, 128) && isOptDisp(l.AgentLabel, 128) &&
		isOptDisp(l.ActionLabel, 256) && isSafeNonNeg(l.UpdatedAtUnix)
	return sshOK(okPhase && okSteps && okMeta, "bad agent lease")
}

// Validate 校验浏览器标签页脱敏视图的标识、安全地址、标题、视口规格与弹窗登录回写视图。
func (t BrowserTabView) Validate() error {
	okTab := isRef(t.ID) && isOptID(t.SessionID) && isWebURL(t.URL, false) && isOptDisp(t.Title, MaxViewTitleRunes)
	v := noSSHV.ok(okTab, "bad browser tab").
		sub(true, t.Viewport).
		sub(t.LastPopupLogin != nil, t.LastPopupLogin)
	return checkSSHSlice(v, t.ActiveAgents, 16).err
}

// Validate 校验页面可交互 DOM 元素摘要的索引、选择器与文本边界。
func (e BrowserElementView) Validate() error {
	okHead := e.Index >= 0 && isOptDisp(e.Ref, 64) && isDisp(e.Tag, 64) && isOptDisp(e.Role, 64) && isOptDisp(e.Type, 64)
	okBody := isOptText(e.Text, 2048) && isDisp(e.Selector, 1024) && isOptDisp(e.Href, MaxViewURLLen)
	return sshOK(okHead && okBody, "bad browser element")
}

// Validate 校验页面拦截弹窗记录的类型枚举与文案边界。
func (d BrowserDialogRecord) Validate() error {
	okType := slices.Contains([]string{"alert", "confirm", "prompt", "beforeunload"}, d.Type)
	return sshOK(okType && isOptText(d.Message, 4096), "bad browser dialog")
}

// Validate 校验登录墙/验证墙提示结构的类型与文案长度边界。
func (w BrowserWallInfo) Validate() error {
	okKind := slices.Contains([]string{"", "sign-in", "verification"}, w.Kind)
	okText := isOptDisp(w.Provider, 128) && isOptDisp(w.Reason, 256) && isOptDisp(w.Hint, 512)
	return sshOK(okKind && okText, "bad browser wall")
}

// Validate 校验浏览器 Agent 操作锁定状态的阶段、步骤计数与时间戳。
func (l BrowserAgentLockView) Validate() error {
	okPhase := slices.Contains([]string{"", "acting", "thinking", "queued"}, l.Phase)
	okSteps := l.StepIndex >= 0 && l.StepTotal >= 0 && l.StepTotal <= 10000
	okMeta := isOptID(l.TabID) && isOptDisp(l.AgentID, 128) && isOptDisp(l.AgentLabel, 128) &&
		isOptDisp(l.ActionLabel, 256) && isOptDisp(l.Reason, 256) &&
		l.ActiveCount >= 0 && l.QueuedCount >= 0 && isSafeNonNeg(l.UpdatedAtUnix)
	return sshOK(okPhase && okSteps && okMeta, "bad agent lock")
}

// Validate 校验元素检视捕获快照的地址、选择器、样式映射与媒体引用。
func (c BrowserInspectCaptureView) Validate() error {
	okHead := isOptID(c.TabID) && isWebURL(c.URL, false) && isOptDisp(c.Title, MaxViewTitleRunes) && isDisp(c.Selector, 1024)
	okBody := isOptDisp(c.Tag, 64) && isOptText(c.Text, 4096) && isOptText(c.OuterHTML, 16384) && isOptMedia(c.MediaRef)
	v := viewCheck{err: sshOK(okHead && okBody, "bad inspect capture")}
	v.meta(c.Styles)
	return v.err
}

// Validate 校验浏览器书签条目的标识、标题与 http(s) 安全链接。
func (b BrowserBookmarkView) Validate() error {
	return sshOK(isOptID(b.ID) && isDisp(b.Title, MaxViewShortTextRunes) && IsSafeHTTPURL(b.URL), "bad bookmark")
}

// Validate 校验 Chrome 配置目录脱敏视图防路径穿越与名称长度边界。
func (p BrowserChromeProfileView) Validate() error {
	return sshOK(isWebProfile(p.Dir) && isDisp(p.DisplayName, 256), "bad chrome profile")
}

// Validate 校验 Chrome 同步脱敏状态的计数、时间戳与脱敏错误信息。
func (s BrowserChromeSyncStatusView) Validate() error {
	okCounts := s.SyncedCount >= 0 && s.SkippedPart >= 0 && isSafeNonNeg(s.LastSyncAtUnix)
	okMeta := isOptDisp(s.LastErrMessage, 256) && (s.ActiveProfile == "" || isWebProfile(s.ActiveProfile))
	return sshOK(okCounts && okMeta, "bad chrome sync status")
}

// Validate 校验浏览器完整配置视图的缩放、搜索引擎、书签与 Chrome 同步子结构。
func (s BrowserSettingsView) Validate() error {
	okEng := slices.Contains([]string{"", "bing", "google", "duckduckgo", "baidu", "custom"}, s.SearchEngine) ||
		(strings.HasPrefix(s.SearchEngine, "eng-") && isOptID(s.SearchEngine))
	okProf := s.ChromeProfile == "" || isWebProfile(s.ChromeProfile)
	v := noSSHV.
		ok(isWebZoom(s.DefaultZoom, 0.5, 2.0) && okEng && isWebSearchURL(s.CustomSearchURL) && okProf, "bad settings").
		sub(s.ChromeSyncStatus != nil, s.ChromeSyncStatus)
	v = checkSSHSlice(v, s.Bookmarks, MaxWebBrowserBookmarks)
	return checkSSHSlice(v, s.ChromeProfiles, 64).err
}

// Validate 校验受控打开页面请求的会话 ID 与目标安全地址。
func (r WebBrowserOpenRequest) Validate() error {
	ok := isOptID(r.SessionID) && isWebURL(r.URL, true) && isOptDisp(r.AgentID, 128) && isOptDisp(r.AgentLabel, 128)
	return noSSHV.ok(ok, "bad open request").sub(r.Viewport != nil, r.Viewport).err
}

// Validate 校验打开页面响应的标签、正文、元素上限、弹窗与墙信息。
func (r WebBrowserOpenResponse) Validate() error {
	okMeta := isOptText(r.Text, MaxViewTextBytes) && r.TotalChars >= 0 &&
		r.Offset >= 0 && r.NextOffset >= 0 && r.ViewportWidth >= 0 && r.ViewportHeight >= 0 && isOptDisp(r.DenyReason, 512)
	v := noSSHV.
		sub(!r.Denied || r.Tab.ID != "", r.Tab).
		ok(okMeta, "bad open response").
		sub(r.Wall != nil, r.Wall)
	v = checkSSHSlice(v, r.Elements, MaxWebBrowserElements)
	return checkSSHSlice(v, r.Dialogs, MaxWebBrowserDialogs).err
}

// Validate 校验浏览器交互请求的标签 ID、单步或 1..20 步动作列表与读取分页边界。
func (r WebBrowserActRequest) Validate() error {
	hasAction := r.Action != ""
	hasSteps := len(r.Steps) > 0
	okHead := isOptID(r.TabID) && isOptDisp(r.AgentID, 128) && isOptDisp(r.AgentLabel, 128) &&
		r.Offset >= 0 && r.MaxChars >= 0 && r.MaxChars <= MaxViewTextBytes && hasAction != hasSteps
	if err := sshOK(okHead, "bad act request"); err != nil {
		return err
	}
	if hasAction {
		if r.UserInitiated && !slices.Contains([]string{"back", "forward", "reload"}, r.Action) {
			return NewError(CodeInvalidArgument, "userInitiated only allows back/forward/reload")
		}
		return validateBrowserActStep(r)
	}
	if r.UserInitiated {
		return NewError(CodeInvalidArgument, "userInitiated does not allow batched steps")
	}
	if len(r.Steps) > MaxWebBrowserSteps {
		return NewError(CodeInvalidArgument, "steps exceeds max limit")
	}
	for _, step := range r.Steps {
		if len(step.Steps) > 0 || step.UserInitiated {
			return NewError(CodeInvalidArgument, "nested steps or userInitiated steps are not allowed")
		}
		if err := validateBrowserActStep(step); err != nil {
			return err
		}
	}
	return nil
}

// Validate 校验浏览器交互响应的标签、遮挡信息、执行步数、返回值与可选页快照。
func (r WebBrowserActResponse) Validate() error {
	okTab := (r.Denied && isOptID(r.TabID)) || isRef(r.TabID)
	okHead := okTab && isWebURL(r.URL, false) && isOptDisp(r.Title, MaxViewTitleRunes) && isOptDisp(r.Action, 64)
	okBody := isOptText(r.Message, 4096) && isWebState(r.Value, 32*1024) && isOptText(r.TargetText, 2048)
	okOcc := isOptDisp(r.OccludedBy, 256) && isOptDisp(r.OccludedSelector, 1024)
	okSteps := r.CompletedSteps >= 0 && r.TotalSteps >= 0 && r.TotalSteps <= MaxWebBrowserSteps
	v := noSSHV.ok(okHead && okBody && okOcc && okSteps, "bad act response").sub(r.Page != nil, r.Page)
	return checkSSHSlice(v, r.Dialogs, MaxWebBrowserDialogs).err
}

// Validate 校验标签管理请求的操作枚举与必选 tabId 规则。
func (r WebBrowserTabsRequest) Validate() error {
	okOp := slices.Contains([]string{"list", "switch", "close", "new", "clear_session"}, r.Op)
	okTab := (r.Op != "switch" && r.Op != "close" && isOptID(r.TabID)) || isRef(r.TabID)
	return sshOK(isOptID(r.SessionID) && okOp && okTab && isOptDisp(r.AgentID, 128) && isOptDisp(r.AgentLabel, 128), "bad tabs request")
}

// Validate 校验标签管理响应的 20 标签上限、活跃标签与 Agent 锁定状态。
func (r WebBrowserTabsResponse) Validate() error {
	v := noSSHV.
		ok(isOptID(r.ClosedID) && r.MaxTabs >= 0 && r.MaxTabs <= MaxWebBrowserTabs, "bad tabs response").
		sub(r.ActiveTab != nil, r.ActiveTab).
		sub(r.AgentLock != nil, r.AgentLock)
	return checkSSHSlice(v, r.Tabs, MaxWebBrowserTabs).err
}

// Validate 校验视口调整请求的标签 ID 与视口规格。
func (r WebBrowserViewportRequest) Validate() error {
	return noSSHV.ok(isOptID(r.TabID) && isOptDisp(r.AgentID, 128) && isOptDisp(r.AgentLabel, 128), "bad tabId").sub(true, r.Viewport).err
}

// Validate 校验截屏请求的可选 tabId、保存路径与 Agent 标识合法性。
func (r WebBrowserScreenshotRequest) Validate() error {
	return sshOK(isOptID(r.TabID) && isOptDisp(r.SavePath, 1024) && isOptDisp(r.AgentID, 128) && isOptDisp(r.AgentLabel, 128), "bad screenshot request")
}

// Validate 校验浏览器截屏响应的标签、地址、media:// 引用与尺寸边界。
func (r WebBrowserScreenshotResponse) Validate() error {
	okMeta := isRef(r.TabID) && isWebURL(r.URL, false) && isOptDisp(r.Title, MaxViewTitleRunes) && isOptDisp(r.SavedPath, 1024)
	okMedia := IsSafeMediaRef(r.MediaRef) && isOptDisp(r.MIME, 128) && isWebDims(r.Width, r.Height) && isSafeNonNeg(r.Bytes)
	return sshOK(okMeta && okMedia, "bad screenshot response")
}

// Validate 校验浏览器配置请求的操作枚举与子载荷边界。
func (r WebBrowserSettingsRequest) Validate() error {
	okOp := slices.Contains([]string{
		"get", "update", "add_bookmark", "remove_bookmark", "sync_chrome", "clear_site_data", "list_profiles",
	}, r.Op)
	okReq := (r.Op != "update" || r.Settings != nil) &&
		(r.Op != "add_bookmark" || r.Bookmark != nil) &&
		(r.Op != "remove_bookmark" || r.BookmarkKey != "")
	okMeta := isOptDisp(r.BookmarkKey, MaxViewURLLen) && isOptID(r.GestureToken)
	return noSSHV.ok(okOp && okReq && okMeta, "bad settings request").
		sub(r.Settings != nil, r.Settings).
		sub(r.Bookmark != nil, r.Bookmark).err
}

// Validate 校验浏览器配置响应的配置视图边界。
func (r WebBrowserSettingsResponse) Validate() error { return r.Settings.Validate() }

// Validate 校验链接路由请求的非空安全 URL 文本边界。
func (r WebBrowserLinkRouteRequest) Validate() error {
	return sshOK(r.URL != "" && validViewChars(r.URL, MaxViewURLLen, false), "bad link route request")
}

// Validate 校验链接路由响应的路由枚举、协议名与可选打开标签。
func (r WebBrowserLinkRouteResponse) Validate() error {
	okRoute := slices.Contains([]string{"in_app", "external", "blocked"}, r.Route)
	okMeta := isOptDisp(r.Scheme, 32) && isOptDisp(r.Reason, 256)
	return noSSHV.ok(okRoute && okMeta, "bad link route response").sub(r.Tab != nil, r.Tab).err
}
