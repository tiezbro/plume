// panel_controller.go 实现内置浏览器零锁同帧合并 UI 通知器、BrowserPanelController 主线程投影状态，
// 以及单行一体化顶栏平级内联网页标签投影（BrowserPanelTabMeta）与标题/徽章/Tooltip 格式化。
package web

import (
	"cmp"
	"net"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/egoist/mygo/ui"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	"plume/internal/app/state/extensions/browserdata"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type browserUIWatcher struct {
	id      uint64
	ctx     *ui.Context
	fn      func()
	pending *atomic.Bool
}

// BrowserUINotifier 提供零互斥锁、同帧自动合并的跨线程 UI 版本通知，
// 防止多 Agent 高频并发操作向主线程堆积重复 Post 回调或触发外层 DomainPanel 重排。
type BrowserUINotifier struct {
	rev      atomic.Uint64
	seq      atomic.Uint64
	watchers atomic.Pointer[[]browserUIWatcher]
}

// Version 返回当前单调递增的局部通知版本号。
func (n *BrowserUINotifier) Version() uint64 {
	if n == nil {
		return 0
	}
	return n.rev.Load()
}

// Watch 在指定 UI 上下文注册回调，同帧多次 Notify 自动合并为单次主线程派发。
func (n *BrowserUINotifier) Watch(c *ui.Context, fn func()) func() {
	if n == nil || c == nil || fn == nil {
		return func() {}
	}
	id := n.seq.Add(1)
	w := browserUIWatcher{id: id, ctx: c, fn: fn, pending: &atomic.Bool{}}
	for {
		cur := n.watchers.Load()
		var next []browserUIWatcher
		if cur != nil {
			next = make([]browserUIWatcher, len(*cur)+1)
			copy(next, *cur)
			next[len(*cur)] = w
		} else {
			next = []browserUIWatcher{w}
		}
		if n.watchers.CompareAndSwap(cur, &next) {
			break
		}
	}
	return func() {
		for {
			cur := n.watchers.Load()
			if cur == nil || len(*cur) == 0 {
				return
			}
			next := make([]browserUIWatcher, 0, len(*cur))
			removed := false
			for _, item := range *cur {
				if item.id == id {
					removed = true
					continue
				}
				next = append(next, item)
			}
			if !removed || n.watchers.CompareAndSwap(cur, &next) {
				return
			}
		}
	}
}

// Notify 递增局部版本号并向所有已注册监听者合并投递刷新通知（并发安全、零锁）。
func (n *BrowserUINotifier) Notify() {
	if n == nil {
		return
	}
	n.rev.Add(1)
	cur := n.watchers.Load()
	if cur == nil {
		return
	}
	for _, w := range *cur {
		if w.ctx == nil || w.fn == nil || w.pending == nil {
			continue
		}
		// 因为高频并发 Agent 步进会在单帧内触发数十次状态更新，所以以 CAS 同帧合并投递。
		if !w.pending.CompareAndSwap(false, true) {
			continue
		}
		watcher := w
		watcher.ctx.Post(func() {
			n.drainWatcher(watcher)
		})
	}
}

func (n *BrowserUINotifier) drainWatcher(w browserUIWatcher) {
	seen := n.rev.Load()
	w.pending.Store(false)
	w.fn()
	if n.rev.Load() != seen && w.pending.CompareAndSwap(false, true) {
		w.ctx.Post(func() {
			n.drainWatcher(w)
		})
	}
}

// Clear 清空全部已注册的局部监听者（在插件停用或应用关闭时调用）。
func (n *BrowserUINotifier) Clear() {
	if n != nil {
		n.watchers.Store(nil)
	}
}

// BrowserPanelController 管理内置浏览器在主壳层的 UI 线程独占投影状态与跨线程零锁通知器：
// 包含面板标签会话归属、本轮用户主动关闭抑制、多 Agent 手动锁页意图与外层标题防抖记录。
type BrowserPanelController struct {
	notifier           BrowserUINotifier
	panelTabSessions   map[int]string    // panelTabID -> poolSessionID
	userDismissedPanel map[string]bool   // poolSessionID -> 本轮用户主动收起/关闭抑制
	userPinnedTab      map[string]bool   // poolSessionID -> 用户手动切换过标签
	lastPanelTabTitle  map[string]string // poolSessionID -> 上次通知外层顶栏的标题
}

// NewBrowserPanelController 构造内置浏览器主壳面板控制器。
func NewBrowserPanelController() *BrowserPanelController {
	return &BrowserPanelController{
		panelTabSessions:   map[int]string{},
		userDismissedPanel: map[string]bool{},
		userPinnedTab:      map[string]bool{},
		lastPanelTabTitle:  map[string]string{},
	}
}

// NotifyLocal 触发浏览器局部视图与顶栏内联标签同帧合并刷新（不触发整壳 DomainPanel 重排）。
func (c *BrowserPanelController) NotifyLocal() {
	if c != nil {
		c.notifier.Notify()
	}
}

// Clear 清理局部通知订阅与缓存状态。
func (c *BrowserPanelController) Clear() {
	if c != nil {
		c.notifier.Clear()
	}
}

// BindPanelTabSession 记录外层浏览器面板标签与工作区会话池的映射（须在 UI 主线程调用）。
func (c *BrowserPanelController) BindPanelTabSession(panelTabID int, poolSID string) {
	if c == nil || panelTabID <= 0 {
		return
	}
	c.panelTabSessions[panelTabID] = strings.TrimSpace(poolSID)
}

// IsUserPinnedTab 返回用户在当前会话池多 Agent 期间是否手动切换过标签（须在 UI 主线程调用）。
func (c *BrowserPanelController) IsUserPinnedTab(poolSID string) bool {
	return c != nil && c.userPinnedTab[strings.TrimSpace(poolSID)]
}

// SetUserPinnedTab 标记或清除用户的手动锁定标签意图（须在 UI 主线程调用）。
func (c *BrowserPanelController) SetUserPinnedTab(poolSID string, pinned bool) {
	if c == nil {
		return
	}
	key := strings.TrimSpace(poolSID)
	if pinned {
		c.userPinnedTab[key] = true
		return
	}
	delete(c.userPinnedTab, key)
}

// ClearUserDismissed 清除指定会话池本轮用户主动关闭面板的抑制标记（用户主动打开或新轮次开始时调用）。
func (c *BrowserPanelController) ClearUserDismissed(poolSID string) {
	if c != nil {
		delete(c.userDismissedPanel, strings.TrimSpace(poolSID))
	}
}

// MarkUserDismissed 记录指定会话池本轮用户主动收起/关闭浏览器面板的抑制态。
func (c *BrowserPanelController) MarkUserDismissed(poolSID string) {
	if c != nil {
		c.userDismissedPanel[strings.TrimSpace(poolSID)] = true
	}
}

// ShouldNotifyPanelTitleChanged 判断当前活跃标签标题是否发生真实变更，避免 404/SPA 高频重定向刷爆 DomainPanel。
func (c *BrowserPanelController) ShouldNotifyPanelTitleChanged(poolSID, title string) bool {
	if c == nil {
		return true
	}
	key := strings.TrimSpace(poolSID)
	trimmed := strings.TrimSpace(title)
	if prev, seen := c.lastPanelTabTitle[key]; seen && prev == trimmed {
		return false
	}
	c.lastPanelTabTitle[key] = trimmed
	return true
}

// OnSessionDeleted 清理被删除会话在控制器中的局部映射（须在 UI 主线程调用）。
func (c *BrowserPanelController) OnSessionDeleted(sessionID string) {
	if c == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	delete(c.userDismissedPanel, sid)
	delete(c.userPinnedTab, sid)
	delete(c.lastPanelTabTitle, sid)
}

// BrowserPanelTabMeta 生成当前宿主所管理浏览器面板的顶栏一体化 PanelTabMeta（须在 UI 主线程调用）。
func (h *Host) BrowserPanelTabMeta(panelTabID int, m locales.Messages) stateplugins.PanelTabMeta {
	if h == nil {
		return stateplugins.PanelTabMeta{Title: m.BrowserPanelTitle()}
	}
	return BrowserPanelTabMeta(
		h.deps.App,
		h.deps.PanelCtrl,
		h.browserCtrl,
		h.Service(),
		panelTabID,
		m,
		h.StartBrowserNewBlankTab,
	)
}

// BrowserPanelTabMeta 生成内置浏览器右侧面板与独立弹出窗顶栏所需的单行一体化 PanelTabMeta：
// 有网页标签时展平为平级顶栏芯片，零标签时回落单一「浏览器」入口标签（须在 UI 主线程调用）。
func BrowserPanelTabMeta(
	a *state.App,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelTabID int,
	m locales.Messages,
	onNewBlankTab func(poolSID string),
) stateplugins.PanelTabMeta {
	rawSID := resolveBrowserSessionForPanelTab(a, ctrl, bctrl, panelTabID)
	poolSID := rawSID
	var mgr *deskweb.BrowserManager
	if svc != nil {
		mgr = svc.BrowserManager()
		if poolSID != "" && mgr != nil {
			poolSID, _ = mgr.ResolveActor(poolSID, "", "")
		}
	}
	meta := stateplugins.PanelTabMeta{
		Title: m.BrowserPanelTitle(),
		OnNewInlineTab: func() {
			if onNewBlankTab != nil {
				onNewBlankTab(poolSID)
			}
		},
	}
	if bctrl != nil {
		meta.Watch = bctrl.notifier.Watch
	}
	if mgr == nil {
		return meta
	}
	tabs := mgr.ListTabs(poolSID)
	if len(tabs) == 0 {
		return meta
	}

	activeID := ""
	for _, t := range tabs {
		if t.ActiveForUser {
			activeID = t.ID
			break
		}
	}
	if activeID == "" {
		activeID = tabs[0].ID
	}

	inline := make([]stateplugins.PanelInlineTab, 0, len(tabs))
	for _, tab := range tabs {
		t := tab
		title := formatInlineTabLabel(t, m.BrowserPanelTitle())
		if t.ID == activeID {
			meta.Title = title
		}
		icon := icons.Globe
		if t.LocalPath != "" {
			icon = icons.FileCode
		}
		fav := browserTabFavicon(mgr, poolSID, t.ID)
		badgeText := ""
		badgeColorIdx := 0
		if fav == nil && t.LocalPath == "" {
			badgeText, badgeColorIdx = formatBrowserTabBadge(t.URL)
		}
		var agColors []int
		var agQueued []bool
		for _, ag := range t.ActiveAgents {
			agColors = append(agColors, ag.ColorIndex)
			agQueued = append(agQueued, ag.Phase == browserdata.LockPhaseQueued)
		}
		tid := t.ID
		inline = append(inline, stateplugins.PanelInlineTab{
			ID:            tid,
			Title:         title,
			Tooltip:       formatBrowserTabTooltip(t),
			Icon:          icon,
			Favicon:       fav,
			BadgeText:     badgeText,
			BadgeColorIdx: badgeColorIdx,
			Active:        tid == activeID,
			Closable:      len(t.ActiveAgents) == 0,
			Audible:       t.Audible,
			AudioMuted:    t.AudioMuted,
			AgentColors:   agColors,
			AgentQueued:   agQueued,
			AgentCount:    len(t.ActiveAgents),
			OnSelect: func() {
				if bctrl != nil {
					bctrl.SetUserPinnedTab(poolSID, true)
				}
				// UI 交互切页忽略竞态下标签已关闭的瞬时错误，随即刷新局部视图。
				_, _ = mgr.SwitchTab(poolSID, tid, false)
				if bctrl != nil {
					bctrl.NotifyLocal()
				}
			},
			OnClose: func() {
				closeInlineBrowserTab(ctrl, bctrl, svc, panelTabID, poolSID, tid)
			},
			OnToggleMute: func() {
				mgr.ToggleTabAudioMute(poolSID, tid)
				if bctrl != nil {
					bctrl.NotifyLocal()
				}
			},
		})
	}
	meta.InlineTabs = inline
	return meta
}

func resolveBrowserSessionForPanelTab(
	a *state.App,
	ctrl PanelController,
	bctrl *BrowserPanelController,
	tabID int,
) string {
	if ctrl != nil && tabID > 0 {
		if ref, ok := ctrl.TabByID(tabID); ok {
			if sid := strings.TrimSpace(ref.Owner.SessionID); sid != "" {
				return sid
			}
		}
	}
	if bctrl != nil && tabID > 0 {
		if sid := strings.TrimSpace(bctrl.panelTabSessions[tabID]); sid != "" {
			return sid
		}
	}
	if a != nil {
		return strings.TrimSpace(a.ActiveSessionID())
	}
	return ""
}

func browserTabFavicon(mgr *deskweb.BrowserManager, poolSID, tabID string) *ui.Bitmap {
	if mgr == nil || tabID == "" {
		return nil
	}
	_, handle, _, ok := mgr.TryResolveHandle(poolSID, tabID)
	if !ok || handle == nil {
		return nil
	}
	if fp, ok := handle.(interface{ Favicon() *ui.Bitmap }); ok && fp != nil {
		return fp.Favicon()
	}
	return nil
}

func closeInlineBrowserTab(
	ctrl PanelController,
	bctrl *BrowserPanelController,
	svc *deskweb.Service,
	panelTabID int,
	poolSID, tabID string,
) {
	if svc == nil || svc.BrowserManager() == nil {
		return
	}
	mgr := svc.BrowserManager()
	for _, t := range mgr.ListTabs(poolSID) {
		if t.ID == tabID && len(t.ActiveAgents) > 0 {
			return
		}
	}
	// 忽略已关闭标签的幂等错误，后续按剩余标签数决定是否收起外层面板。
	_ = mgr.CloseTab(poolSID, tabID)
	remaining := mgr.ListTabs(poolSID)
	if len(remaining) > 0 {
		if bctrl != nil {
			bctrl.NotifyLocal()
		}
		return
	}
	// 主窗内关闭最后一张网页标签时同步移除外层浏览器 PanelTab，避免留下空壳；独立弹出窗保持打开显示起始页。
	if ctrl != nil && panelTabID > 0 && !ctrl.HasPopoutTab(panelTabID) {
		if _, ok := ctrl.TabByID(panelTabID); ok {
			ctrl.Close(panelTabID, true)
			return
		}
	}
	if bctrl != nil {
		bctrl.NotifyLocal()
	}
}

func isBareHTTPURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

func cleanBrowserHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if u.Scheme == "file" {
		if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
			return base
		}
	}
	host := strings.TrimSpace(u.Host)
	if host == "" {
		return trimmed
	}
	if len(host) > 4 && strings.EqualFold(host[:4], "www.") {
		host = host[4:]
	}
	return host
}

func formatBrowserTabDisplayTitle(t deskweb.TabInfo) string {
	if lbl := strings.TrimSpace(t.Title); lbl != "" && !isBareHTTPURL(lbl) {
		return lbl
	}
	if host := cleanBrowserHost(t.URL); host != "" {
		return host
	}
	if lbl := strings.TrimSpace(t.Title); lbl != "" {
		return cleanBrowserHost(lbl)
	}
	return ""
}

func formatInlineTabLabel(t deskweb.TabInfo, fallback string) string {
	return cmp.Or(formatBrowserTabDisplayTitle(t), fallback)
}

func formatBrowserTabBadge(rawURL string) (string, int) {
	hostPort := cleanBrowserHost(rawURL)
	if hostPort == "" {
		return "", 0
	}
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil && h != "" {
		host = h
	}
	lowHost := strings.ToLower(strings.Trim(host, "[]"))
	colorIdx := int(kit.FnvMixString(14695981039346656037, strings.ToLower(hostPort)) % 6)
	if lowHost == "localhost" || lowHost == "127.0.0.1" || lowHost == "::1" || lowHost == "0.0.0.0" {
		return "L", colorIdx
	}
	if net.ParseIP(lowHost) != nil {
		return "H", colorIdx
	}
	parts := strings.Split(lowHost, ".")
	brand := parts[0]
	if len(parts) >= 2 {
		candidate := parts[len(parts)-2]
		if len(parts) >= 3 &&
			(candidate == "co" || candidate == "com" || candidate == "org" ||
				candidate == "net" || candidate == "gov" || candidate == "edu") {
			candidate = parts[len(parts)-3]
		}
		if candidate != "" {
			brand = candidate
		}
	}
	for _, r := range brand {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r)), colorIdx
		}
	}
	return "", 0
}

func formatBrowserTabTooltip(t deskweb.TabInfo) string {
	title := formatBrowserTabDisplayTitle(t)
	host := cleanBrowserHost(t.URL)
	var parts []string
	if title != "" {
		parts = append(parts, title)
	}
	if host != "" && host != title {
		parts = append(parts, host)
	}
	if len(t.ActiveAgents) > 0 {
		var agParts []string
		for _, ag := range t.ActiveAgents {
			name := cmp.Or(strings.TrimSpace(ag.AgentLabel), "Agent")
			if ag.ActionLabel != "" {
				agParts = append(agParts, name+" · "+ag.ActionLabel)
			} else {
				agParts = append(agParts, name+" · "+browserAgentPhaseText(ag.Phase))
			}
		}
		parts = append(parts, strings.Join(agParts, " / "))
	}
	return strings.Join(parts, "\n")
}

func browserAgentPhaseText(phase string) string {
	switch phase {
	case browserdata.LockPhaseActing:
		return locales.BrowserAgentPhaseActing()
	case browserdata.LockPhaseThinking:
		return locales.BrowserAgentPhaseThinking()
	case browserdata.LockPhaseQueued:
		return locales.BrowserAgentPhaseQueued()
	default:
		return locales.BrowserAgentPhaseActing()
	}
}
