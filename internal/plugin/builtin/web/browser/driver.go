// driver.go 定义内置浏览器纯领域驱动抽象（BrowserDriver / PageHandle）、视口规格、
// 页面快照模型、交互动作请求/回执结构与标签页只读元信息。
package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ViewportPreset 定义内置浏览器支持的视口预设名称。
type ViewportPreset string

const (
	ViewportResponsive ViewportPreset = "responsive"
	ViewportDesktop    ViewportPreset = "desktop"
	ViewportTablet     ViewportPreset = "tablet"
	ViewportMobile     ViewportPreset = "mobile"
	ViewportCustom     ViewportPreset = "custom"

	MinCustomViewportWidth  = 320
	MaxCustomViewportWidth  = 3840
	MinCustomViewportHeight = 240
	MaxCustomViewportHeight = 2160
)

// ViewportSpec 描述单个标签页的缩放与视口配置。
type ViewportSpec struct {
	Preset ViewportPreset `json:"preset,omitempty"`
	Width  int            `json:"width,omitempty"`
	Height int            `json:"height,omitempty"`
	Zoom   float64        `json:"zoom,omitempty"`
}

// NormalizeViewport 归一化视口预设与缩放倍率（缩放钳位到 0.25..3.0，自定义宽高钳位到 320..3840 × 240..2160）。
func NormalizeViewport(v ViewportSpec) ViewportSpec {
	out := v
	preset := strings.ToLower(strings.TrimSpace(string(out.Preset)))
	if preset == "" && (out.Width > 0 || out.Height > 0) {
		preset = string(ViewportCustom)
	}
	switch preset {
	case string(ViewportDesktop):
		out.Preset = ViewportDesktop
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
	case string(ViewportTablet):
		out.Preset = ViewportTablet
		if out.Width <= 0 {
			out.Width = 768
		}
		if out.Height <= 0 {
			out.Height = 1024
		}
	case string(ViewportMobile):
		out.Preset = ViewportMobile
		if out.Width <= 0 {
			out.Width = 390
		}
		if out.Height <= 0 {
			out.Height = 844
		}
	case string(ViewportCustom):
		out.Preset = ViewportCustom
		if out.Width <= 0 {
			out.Width = 1280
		}
		if out.Height <= 0 {
			out.Height = 800
		}
		out.Width = min(max(out.Width, MinCustomViewportWidth), MaxCustomViewportWidth)
		out.Height = min(max(out.Height, MinCustomViewportHeight), MaxCustomViewportHeight)
	default:
		out.Preset = ViewportResponsive
		out.Width = 0
		out.Height = 0
	}
	if out.Width < 0 {
		out.Width = 0
	}
	if out.Height < 0 {
		out.Height = 0
	}
	if out.Zoom <= 0 {
		out.Zoom = 1.0
	} else if out.Zoom < 0.25 {
		out.Zoom = 0.25
	} else if out.Zoom > 3.0 {
		out.Zoom = 3.0
	}
	return out
}

// InteractiveElement 描述页面上可被 Agent 交互的单个 DOM 元素摘要。
type InteractiveElement struct {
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

// PopupLoginResult 记录登录真弹窗关闭后自动回写、刷新来源页并重新校验登录/验证墙的结果。
type PopupLoginResult struct {
	PopupURL    string    `json:"popupUrl,omitempty"`
	OpenerURL   string    `json:"openerUrl,omitempty"`
	OpenerTitle string    `json:"openerTitle,omitempty"`
	Wall        WallKind  `json:"wall,omitempty"`
	WallCleared bool      `json:"wallCleared"`
	CompletedAt time.Time `json:"completedAt,omitempty"`
}

// PageReadRequest 指定正文与元素读取范围。
type PageReadRequest struct {
	Selector string
	Offset   int
	MaxChars int
}

// DialogRecord 记录 Agent 操作期间被自动拦截的页面 alert/confirm/prompt 弹窗。
type DialogRecord struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// MergeDialogs 合并动作阶段与后续读页阶段收集到的弹窗日志。
func MergeDialogs(a, b []DialogRecord) []DialogRecord {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make([]DialogRecord, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// PageSnapshot 是页面正文、可操作元素与登录/验证墙信号的快照。
type PageSnapshot struct {
	URL              string               `json:"url"`
	Title            string               `json:"title"`
	Text             string               `json:"text"`
	TotalChars       int                  `json:"totalChars"`
	Offset           int                  `json:"offset"`
	NextOffset       int                  `json:"nextOffset,omitempty"`
	FallbackFullPage bool                 `json:"fallbackFullPage,omitempty"`
	ViewportWidth    int                  `json:"viewportWidth,omitempty"`
	ViewportHeight   int                  `json:"viewportHeight,omitempty"`
	Elements         []InteractiveElement `json:"elements,omitempty"`
	Dialogs          []DialogRecord       `json:"dialogs,omitempty"`
	WallSignals      WallSignals          `json:"-"`
}

// ActRequest 描述 browser_act 的单次交互参数（JSON 字段名与 preload.js 桥接契约严格一致）。
type ActRequest struct {
	Action     string `json:"action"`
	Ref        string `json:"ref,omitempty"`
	Selector   string `json:"selector,omitempty"`
	Text       string `json:"text,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	ToX        int    `json:"toX,omitempty"`
	ToY        int    `json:"toY,omitempty"`
	ToRef      string `json:"toRef,omitempty"`
	ToSelector string `json:"toSelector,omitempty"`
	DX         int    `json:"dx,omitempty"`
	DY         int    `json:"dy,omitempty"`
	Key        string `json:"key,omitempty"`
	Script     string `json:"script,omitempty"`
	WaitMs     int    `json:"waitMs,omitempty"`
	TimeoutMs  int    `json:"timeoutMs,omitempty"`
	State      string `json:"state,omitempty"`
	Label      string `json:"label,omitempty"`
}

// ActOutcome 描述一次交互动作的执行回执。
type ActOutcome struct {
	OK               bool           `json:"ok"`
	Message          string         `json:"message,omitempty"`
	Value            any            `json:"value,omitempty"`
	TargetText       string         `json:"targetText,omitempty"`
	Occluded         bool           `json:"occluded,omitempty"`
	OccludedBy       string         `json:"occludedBy,omitempty"`
	OccludedSelector string         `json:"occludedSelector,omitempty"`
	MayNavigate      bool           `json:"mayNavigate,omitempty"`
	Dialogs          []DialogRecord `json:"dialogs,omitempty"`
}

const (
	// LockPhaseActing 表示 Agent 正在网页上执行点击、输入、滚动等实时交互动作。
	LockPhaseActing = "acting"
	// LockPhaseThinking 表示浏览器仍处于锁定保护态，Agent 正在阅读页面并推理下一步动作。
	LockPhaseThinking = "thinking"
)

// AgentLockState 描述单个标签页或工作区的 Agent 操作锁定状态（支持多 Agent 同页协作与排队状态同步）。
type AgentLockState struct {
	Locked      bool      `json:"locked"`
	Phase       string    `json:"phase,omitempty"`
	TabID       string    `json:"tabId,omitempty"`
	AgentID     string    `json:"agentId,omitempty"`
	AgentLabel  string    `json:"agentLabel,omitempty"`
	ColorIndex  int       `json:"colorIndex,omitempty"`
	ActionLabel string    `json:"actionLabel,omitempty"`
	StepIndex   int       `json:"stepIndex,omitempty"`
	StepTotal   int       `json:"stepTotal,omitempty"`
	ActiveCount int       `json:"activeCount,omitempty"`
	QueuedCount int       `json:"queuedCount,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// AgentLockSyncPage 是可选的页面锁态同步接口，由真实 WebView 句柄实现以控制网页内虚拟光标与防误触遮罩。
type AgentLockSyncPage interface {
	SyncAgentLock(state AgentLockState)
}

// ScreenshotResult 描述一次页面截图的 PNG 字节与尺寸。
type ScreenshotResult struct {
	PNG    []byte
	Width  int
	Height int
	URL    string
	Title  string
}

// PageHandle 是底层真实 WebView 或无头测试 Fake 页面的最小抽象接口。
type PageHandle interface {
	Load(ctx context.Context, target ResolvedTarget) error
	URL() string
	Title() string
	IsLoading() bool
	CanGoBack() bool
	CanGoForward() bool
	SetAgentMode(agentActive bool)
	ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error)
	Act(ctx context.Context, req ActRequest) (ActOutcome, error)
	SetViewport(ctx context.Context, vp ViewportSpec) error
	Screenshot(ctx context.Context) (ScreenshotResult, error)
	Close()
}

// BrowserDriver 由 L3 MyGo 适配层或无头测试 Fake 实现，负责创建页面句柄。
type BrowserDriver interface {
	NewPage(ctx context.Context, sessionID, tabID string, target ResolvedTarget) (PageHandle, error)
}

// TabInfo 是对外暴露的只读标签页元信息快照。
type TabInfo struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"sessionId"`
	URL            string            `json:"url"`
	Title          string            `json:"title"`
	LocalPath      string            `json:"localPath,omitempty"`
	ActiveForUser  bool              `json:"activeForUser"`
	ActiveForBot   bool              `json:"activeForAgent"`
	ActiveAgents   []AgentLease      `json:"activeAgents,omitempty"`
	Loaded         bool              `json:"loaded"`
	Loading        bool              `json:"loading"`
	Audible        bool              `json:"audible,omitempty"`
	AudioMuted     bool              `json:"audioMuted,omitempty"`
	Creating       bool              `json:"creating,omitempty"`
	Viewport       ViewportSpec      `json:"viewport"`
	LastPopupLogin *PopupLoginResult `json:"lastPopupLogin,omitempty"`
}

// PreparedOpenTab 保存 PrepareOpenTab 同步预留的标签页槽位状态，供 UI 主线程零阻塞建槽并交由后台协程完成建页。
type PreparedOpenTab struct {
	Info            TabInfo
	sessionID       string
	tabID           string
	target          ResolvedTarget
	fromAgent       bool
	hadHandle       bool
	createdNewTab   bool
	prevUserActive  string
	prevAgentActive string
	toEvict         []PageHandle
}

var (
	// ErrTabNotFound 表示目标标签页不存在。
	ErrTabNotFound = errors.New("browser: tab not found")
	// ErrTabLimitReached 表示当前会话已达到每会话 20 页上限。
	ErrTabLimitReached = fmt.Errorf("browser: tab limit reached (max %d per session)", MaxTabsPerSession)
	// ErrDriverUnavailable 表示底层 WebView 驱动不可用。
	ErrDriverUnavailable = errors.New("browser: webview driver unavailable")
)

type managedTab struct {
	id             string
	sessionID      string
	target         ResolvedTarget
	url            string
	title          string
	viewport       ViewportSpec
	handle         PageHandle
	loaded         bool
	creating       bool
	createDone     chan struct{}
	gen            uint64
	opGate         chan struct{}
	leases         map[string]*AgentLease
	lastPushedLock lockPushSig
	lastPopupLogin *PopupLoginResult
}

func (m *Manager) ensurePoolLocked(sid string) *sessionPool {
	pool := m.sessions[sid]
	if pool == nil {
		pool = &sessionPool{
			sessionID: sid,
			agentTabs: map[string]string{},
		}
		m.sessions[sid] = pool
	}
	if pool.agentTabs == nil {
		pool.agentTabs = map[string]string{}
	}
	return pool
}

func (m *Manager) syncTabMeta(sid, tabID string, h PageHandle) {
	if h == nil {
		return
	}
	u := strings.TrimSpace(h.URL())
	title := strings.TrimSpace(h.Title())
	m.mu.Lock()
	if pool := m.sessions[sid]; pool != nil {
		if t := findTabLocked(pool, tabID); t != nil {
			if u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
				t.url = u
			}
			if title != "" {
				t.title = title
			}
		}
	}
	m.mu.Unlock()
}

func (m *Manager) rollbackNewTabLocked(pool *sessionPool, tab *managedTab, prevUser, prevAgent string) {
	for i, t := range pool.tabs {
		if t == tab {
			pool.tabs = append(pool.tabs[:i], pool.tabs[i+1:]...)
			if pool.userActiveID == tab.id {
				if prevUser != "" && findTabLocked(pool, prevUser) != nil {
					pool.userActiveID = prevUser
				} else {
					pool.userActiveID = fallbackTabID(pool.tabs, i)
				}
			}
			if pool.agentActiveID == tab.id {
				if prevAgent != "" && findTabLocked(pool, prevAgent) != nil {
					pool.agentActiveID = prevAgent
				} else {
					pool.agentActiveID = fallbackTabID(pool.tabs, i)
				}
			}
			return
		}
	}
}

func (m *Manager) evictExcessSessionsLocked() []PageHandle {
	type candidate struct {
		sid   string
		touch int64
	}
	var evictable []candidate
	for sid, pool := range m.sessions {
		if m.turnActive[sid] {
			continue
		}
		for _, t := range pool.tabs {
			if t.loaded && t.handle != nil {
				evictable = append(evictable, candidate{sid: sid, touch: pool.lastTouched})
				break
			}
		}
	}
	if len(evictable) <= MaxWarmSessions {
		return nil
	}
	slices.SortFunc(evictable, func(a, b candidate) int {
		if a.touch > b.touch {
			return -1
		}
		if a.touch < b.touch {
			return 1
		}
		return strings.Compare(a.sid, b.sid)
	})
	var toClose []PageHandle
	for _, c := range evictable[MaxWarmSessions:] {
		for _, t := range m.sessions[c.sid].tabs {
			if t.handle != nil {
				toClose = append(toClose, t.handle)
				t.handle = nil
				t.loaded = false
			}
		}
	}
	return toClose
}

type sessionPool struct {
	sessionID     string
	tabs          []*managedTab
	userActiveID  string
	agentActiveID string
	agentTabs     map[string]string
	lastTouched   int64
}

func findTabLocked(pool *sessionPool, tabID string) *managedTab {
	for _, t := range pool.tabs {
		if t.id == tabID {
			return t
		}
	}
	return nil
}

// tabToInfoLocked 在持有 m.mu 期间仅拷贝纯内存元数据并返回句柄引用，
// 严禁在锁内调用任何 PageHandle 方法（防止后台持 m.mu 调 mygo.onMain 与主线程抢锁发生 AB-BA 死锁）。
func tabToInfoLocked(pool *sessionPool, t *managedTab) (TabInfo, PageHandle) {
	var popupCopy *PopupLoginResult
	if t.lastPopupLogin != nil {
		cp := *t.lastPopupLogin
		popupCopy = &cp
	}
	return TabInfo{
		ID:             t.id,
		SessionID:      t.sessionID,
		URL:            t.url,
		Title:          t.title,
		LocalPath:      t.target.LocalPath,
		ActiveForUser:  pool.userActiveID == t.id,
		ActiveForBot:   pool.agentActiveID == t.id || len(t.leases) > 0,
		ActiveAgents:   snapshotTabLeasesLocked(t),
		Loaded:         t.loaded && t.handle != nil,
		Creating:       t.creating,
		Viewport:       t.viewport,
		LastPopupLogin: popupCopy,
	}, t.handle
}

func fallbackTabID(tabs []*managedTab, removedIdx int) string {
	if len(tabs) == 0 {
		return ""
	}
	if removedIdx >= len(tabs) {
		removedIdx = len(tabs) - 1
	}
	return tabs[removedIdx].id
}

func normalizeSessionID(sessionID string) string {
	s := strings.TrimSpace(sessionID)
	if s == "" {
		return "_default"
	}
	return s
}

func closeHandles(handles []PageHandle) {
	for _, h := range handles {
		if h != nil {
			h.Close()
		}
	}
}

// IsSensitiveBrowserTarget 根据选择器或标签判断当前输入是否为密码等敏感凭据字段（用于界面脱敏）。
func IsSensitiveBrowserTarget(selector, label string) bool {
	joined := strings.ToLower(strings.TrimSpace(selector) + " " + strings.TrimSpace(label))
	for _, kw := range []string{"password", "passwd", "pwd", "passcode", "secret", "token", "otp", "验证码", "密码"} {
		if strings.Contains(joined, kw) {
			return true
		}
	}
	return false
}

// DescribeActLabel 将单步浏览器动作转换为供虚拟光标微标与锁定提示条展示的简洁中文短语。
func DescribeActLabel(req ActRequest) string {
	act := strings.ToLower(strings.TrimSpace(req.Action))
	target := strings.TrimSpace(req.Label)
	if target == "" {
		target = compactSelectorLabel(firstNonEmpty(req.Selector, req.Ref))
	}
	switch act {
	case "click":
		if target != "" {
			return fmt.Sprintf("点击「%s」", target)
		}
		return "点击页面元素"
	case "type":
		if IsSensitiveBrowserTarget(req.Selector, req.Label) {
			return "输入敏感内容"
		}
		if target != "" {
			return fmt.Sprintf("填写「%s」", target)
		}
		return "输入文本"
	case "hover":
		if target != "" {
			return fmt.Sprintf("悬停「%s」", target)
		}
		return "悬停元素"
	case "move":
		if target != "" {
			return fmt.Sprintf("移动到「%s」", target)
		}
		return "移动虚拟光标"
	case "drag":
		if target != "" {
			return fmt.Sprintf("拖拽「%s」", target)
		}
		return "拖拽页面元素"
	case "scroll":
		if req.DY < 0 {
			return "向上滚动页面"
		}
		return "向下滚动页面"
	case "press":
		if k := strings.TrimSpace(req.Key); k != "" {
			return fmt.Sprintf("按下 %s", k)
		}
		return "按键操作"
	case "wait_for":
		if target != "" {
			return fmt.Sprintf("等待「%s」就绪", target)
		}
		if t := strings.TrimSpace(req.Text); t != "" {
			return fmt.Sprintf("等待「%s」出现", trimRunes(t, 16))
		}
		return "等待页面就绪"
	case "wait":
		return "短暂等待页面响应"
	case "back":
		return "返回上一页"
	case "forward":
		return "前进下一页"
	case "reload":
		return "刷新当前页面"
	case "eval":
		return "执行页面脚本"
	case "read":
		return "读取页面内容"
	default:
		return "操作浏览器"
	}
}

func compactSelectorLabel(sel string) string {
	s := strings.TrimSpace(sel)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndex(s, ">"); idx >= 0 && idx+1 < len(s) {
		s = strings.TrimSpace(s[idx+1:])
	}
	return trimRunes(s, 24)
}

func trimRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

// ClearPopupLoginResult 清除指定标签页已消费或因新导航失效的登录弹窗回写快照。
func (m *Manager) ClearPopupLoginResult(sessionID, tabID string) {
	sid := normalizeSessionID(sessionID)
	m.mu.Lock()
	if pool := m.sessions[sid]; pool != nil {
		if t := findTabLocked(pool, tabID); t != nil {
			t.lastPopupLogin = nil
		}
	}
	m.mu.Unlock()
}

func preserveZoomIfUnset(vp ViewportSpec, currentZoom, defaultZoom float64) ViewportSpec {
	if vp.Zoom <= 0 {
		if currentZoom > 0 {
			vp.Zoom = currentZoom
		} else {
			vp.Zoom = defaultZoom
		}
	}
	return NormalizeViewport(vp)
}

// probeAsyncNavigationStart 在真实 WebView（实现 AgentLockSyncPage）执行可能触发换页的点击/提交后，
// 短暂等待原生导航回调到达，避免同步返回瞬间漏判加载中状态。
func probeAsyncNavigationStart(ctx context.Context, h PageHandle, beforeURL string) bool {
	if _, isVisual := h.(AgentLockSyncPage); !isVisual {
		return false
	}
	trimmedBefore := strings.TrimSpace(beforeURL)
	deadline := time.NewTimer(45 * time.Millisecond)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return h.IsLoading() || strings.TrimSpace(h.URL()) != trimmedBefore
		case <-ticker.C:
			if h.IsLoading() || strings.TrimSpace(h.URL()) != trimmedBefore {
				return true
			}
		}
	}
}
