// browser_guard.go 实现内置浏览器真弹窗安全守卫、登录回写稳定收敛、主标签导航守卫
// 以及云元数据/WHATWG IPv4 SSRF 黑名单判定。
package web

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state/extensions/browserdata"
	"plume/internal/core/workspace"
)

const (
	pendingPopupTTL     = 10 * time.Second
	popupSettleTimeout  = 8 * time.Second
	popupSettleInterval = 80 * time.Millisecond
)

// PopupOpener 抽象登录弹窗来源页的重载、快照读取与回写接口，便于无头回归测试。
type PopupOpener interface {
	SessionID() string
	TabID() string
	IsClosed() bool
	ReloadForPopupWriteback()
	ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error)
	IsLoading() bool
	URL() string
	Title() string
	ApplyPopupWriteback(res PopupLoginResult)
}

type popupPageAdapter interface {
	SetPermissionHandler(fn func(req mygo.PermissionRequest) bool)
	SetWindowOpenHandler(fn func(req mygo.WindowOpenRequest) *mygo.WindowOptions)
	OnWillNavigate(fn func(e *mygo.NavigateEvent)) (off func())
}

type pendingPopupEntry struct {
	createdAt  time.Time
	opener     PopupOpener
	initialURL string
}

func (d *MyGoDriver) ensurePopupWindowGuard() {
	if d.popupHookOff.Load() != nil {
		return
	}
	off := mygo.App.OnWindowCreated(func(w *mygo.Window) {
		if w == nil || w.Page() == nil {
			return
		}
		entry, ok := d.consumePendingPopup()
		if !ok {
			return
		}
		d.attachPopupWindow(w.Page(), w.OnClosed, entry)
	})
	if !d.popupHookOff.CompareAndSwap(nil, &off) && off != nil {
		off()
	}
}

func (d *MyGoDriver) attachPopupWindow(pg popupPageAdapter, onClosed func(func()) func(), entry pendingPopupEntry) {
	var lastPopupURL atomic.Pointer[string]
	if initURL := strings.TrimSpace(entry.initialURL); initURL != "" {
		cp := initURL
		lastPopupURL.Store(&cp)
	}
	configurePopupPageWithTracker(pg, func(u string) {
		cp := u
		lastPopupURL.Store(&cp)
	})
	if onClosed == nil || entry.opener == nil {
		return
	}
	var once sync.Once
	onClosed(func() {
		once.Do(func() {
			popupURL := ""
			if ptr := lastPopupURL.Load(); ptr != nil {
				popupURL = *ptr
			}
			d.handlePopupClosed(entry, popupURL)
		})
	})
}

func (d *MyGoDriver) handlePopupClosed(entry pendingPopupEntry, popupURL string) {
	if d.closed.Load() || entry.opener == nil || entry.opener.IsClosed() {
		return
	}
	entry.opener.ReloadForPopupWriteback()
	baseCtx := d.closeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, popupSettleTimeout)
		defer cancel()
		snap, err := d.settlePopupOpener(ctx, entry.opener)
		if err != nil || d.closed.Load() || entry.opener.IsClosed() || ctx.Err() != nil {
			return
		}
		wall := DetectWall(snap.WallSignals)
		res := PopupLoginResult{
			PopupURL:    popupURL,
			OpenerURL:   firstNonEmptyString(snap.URL, entry.opener.URL()),
			OpenerTitle: firstNonEmptyString(snap.Title, entry.opener.Title()),
			Wall:        wall.Wall,
			WallCleared: wall.Wall == WallNone,
			CompletedAt: d.now(),
		}
		entry.opener.ApplyPopupWriteback(res)
		if d.svc != nil {
			if d.svc.browserMgr != nil {
				d.svc.browserMgr.RecordPopupLoginResult(entry.opener.SessionID(), entry.opener.TabID(), res)
			}
			if d.svc.opts.OnBrowserPopupLogin != nil {
				d.svc.opts.OnBrowserPopupLogin(entry.opener.SessionID(), entry.opener.TabID(), res)
			}
		}
	}()
}

func (d *MyGoDriver) settlePopupOpener(ctx context.Context, opener PopupOpener) (PageSnapshot, error) {
	if d.svc != nil && d.svc.opts.PopupSettle != nil {
		return d.svc.opts.PopupSettle(ctx, opener)
	}
	ticker := time.NewTicker(popupSettleInterval)
	defer ticker.Stop()
	var lastSnap PageSnapshot
	var lastSig string
	stableHits := 0
	sample := func() (PageSnapshot, bool, error) {
		if opener.IsClosed() {
			return PageSnapshot{}, false, context.Canceled
		}
		snap, err := opener.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
		if err != nil {
			return lastSnap, false, err
		}
		lastSnap = snap
		sig := fmt.Sprintf("%s|%s|%d|%d", snap.URL, snap.Title, snap.TotalChars, len(snap.Elements))
		hasContent := snap.TotalChars > 0 || len(snap.Elements) > 0 || strings.TrimSpace(snap.Title) != ""
		if !opener.IsLoading() && sig == lastSig && hasContent {
			stableHits++
			if stableHits >= 2 {
				return lastSnap, true, nil
			}
		} else {
			lastSig = sig
			stableHits = 0
		}
		return lastSnap, false, nil
	}
	for {
		select {
		case <-ctx.Done():
			return lastSnap, nil
		case <-ticker.C:
			snap, done, err := sample()
			if err != nil {
				return lastSnap, err
			}
			if done {
				return snap, nil
			}
		}
	}
}

func (d *MyGoDriver) markPendingPopup(opener PopupOpener, initialURL string) {
	d.ensurePopupWindowGuard()
	now := d.now()
	entry := pendingPopupEntry{createdAt: now, opener: opener, initialURL: strings.TrimSpace(initialURL)}
	for {
		cur := d.pendingPopups.Load()
		var base []pendingPopupEntry
		if cur != nil {
			base = *cur
		}
		next := append(prunePendingPopupsSlice(base, now), entry)
		if d.pendingPopups.CompareAndSwap(cur, &next) {
			return
		}
	}
}

func (d *MyGoDriver) consumePendingPopup() (pendingPopupEntry, bool) {
	now := d.now()
	for {
		cur := d.pendingPopups.Load()
		var base []pendingPopupEntry
		if cur != nil {
			base = *cur
		}
		kept := prunePendingPopupsSlice(base, now)
		if len(kept) == 0 {
			if cur == nil || d.pendingPopups.CompareAndSwap(cur, nil) {
				return pendingPopupEntry{}, false
			}
			continue
		}
		first := kept[0]
		next := kept[1:]
		var nextPtr *[]pendingPopupEntry
		if len(next) > 0 {
			nextPtr = &next
		}
		if d.pendingPopups.CompareAndSwap(cur, nextPtr) {
			return first, true
		}
	}
}

func prunePendingPopupsSlice(src []pendingPopupEntry, now time.Time) []pendingPopupEntry {
	if len(src) == 0 {
		return nil
	}
	cutoff := now.Add(-pendingPopupTTL)
	keep := make([]pendingPopupEntry, 0, len(src))
	for _, entry := range src {
		if !entry.createdAt.Before(cutoff) {
			keep = append(keep, entry)
		}
	}
	return keep
}

func buildPopupWindowOptions(req mygo.WindowOpenRequest, parent *mygo.Window, sess *mygo.Session) *mygo.WindowOptions {
	target, err := ResolveTarget(req.URL, PolicyOptions{})
	if err != nil || target.Kind != TargetHTTP || IsCloudMetadataURL(target.URL) {
		return nil
	}
	w, h := max(req.Width, 360), max(req.Height, 260)
	return &mygo.WindowOptions{
		Title: target.DisplayLabel, Width: w, Height: h, Parent: parent,
		Page: mygo.PageOptions{Session: sess, Untrusted: true, DevTools: mygo.DevToolsEnabled},
	}
}

func isAllowedPopupNavURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if strings.EqualFold(trimmed, "about:blank") {
		return true
	}
	_, _, _, ok := NormalizeOrigin(trimmed)
	return ok && !IsCloudMetadataURL(trimmed)
}

func configurePopupPageWithTracker(pg popupPageAdapter, onAllowedURL func(string)) {
	if pg == nil {
		return
	}
	pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	pg.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if e == nil {
			return
		}
		if !isAllowedPopupNavURL(e.URL) {
			e.PreventDefault()
			return
		}
		if onAllowedURL != nil && strings.TrimSpace(e.URL) != "" {
			onAllowedURL(strings.TrimSpace(e.URL))
		}
	})
}

func hasCommittedTarget(st browserPageState) bool {
	return !isBlankOrUncommittedURL(st.lastURL) || st.localToken != ""
}

func resetLoadState(s *browserPageState) {
	s.loadError = ""
	s.loadErrorURL = ""
	s.redirectLoopBlocked = false
	s.redirectLoopURL = ""
	s.autoNavTimes = nil
}

func (p *browserPage) ReloadForPopupWriteback() { p.ReloadNonBlocking() }

func (p *browserPage) ApplyPopupWriteback(res PopupLoginResult) {
	if p == nil {
		return
	}
	cp := res
	p.updateState(func(s *browserPageState) {
		s.lastPopupLogin = &cp
		applyPageURL(s, res.OpenerURL)
		if title := strings.TrimSpace(res.OpenerTitle); title != "" {
			s.lastTitle = title
		}
	})
	p.notifyMetaUI()
}

func (p *browserPage) popBlockedNavigation() string {
	var reason string
	p.updateState(func(s *browserPageState) {
		reason = s.lastBlockedNav
		s.lastBlockedNav = ""
	})
	return reason
}

func (p *browserPage) handleWindowOpen(req mygo.WindowOpenRequest) *mygo.WindowOptions {
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil
	}
	if p.loadState().agentMode {
		allowed, reason := p.shouldAllowNavigation(rawURL)
		if !allowed {
			if reason == "" {
				reason = "Agent 模式下已拦截未获批的 window.open 跳转"
			}
			p.updateState(func(s *browserPageState) { s.lastBlockedNav = reason })
			p.notifyUI()
			return nil
		}
	}
	if req.Width > 0 || req.Height > 0 {
		var parent *mygo.Window
		if p.svc != nil && p.svc.opts.MainWindow != nil {
			parent = p.svc.opts.MainWindow()
		}
		var sess *mygo.Session
		if p.driver != nil {
			sess = p.driver.BrowserSession()
		}
		opts := buildPopupWindowOptions(req, parent, sess)
		if opts == nil {
			return nil
		}
		if p.driver != nil {
			p.driver.markPendingPopup(p, rawURL)
		}
		return opts
	}
	if p.driver != nil {
		go p.driver.openBackgroundTab(p.binding, rawURL)
	}
	return nil
}

func (p *browserPage) shouldAllowNavigation(rawURL string) (bool, string) {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	st := p.loadState()
	if lower == "about:blank" || lower == "about:srcdoc" {
		return true, ""
	}
	if strings.HasPrefix(lower, LocalScheme+"://") {
		u, err := url.Parse(lower)
		if err == nil && st.localToken != "" && strings.EqualFold(u.Host, st.localToken) {
			return true, ""
		}
		return false, "跨页或未授权的 plume-local 跳转已被拦截"
	}
	if _, _, _, isHTTP := NormalizeOrigin(trimmed); !isHTTP {
		return false, "已拦截非 http/https 协议跳转"
	}
	if !st.agentMode {
		return true, ""
	}
	curURL := st.lastURL
	if st.localToken != "" && curURL == "" {
		curURL = LocalHTMLURL(st.localToken)
	}
	return CheckAgentNavigation(curURL, trimmed, func(origin string) bool {
		return p.driver != nil && p.driver.isOriginApproved(p.SessionID(), origin)
	})
}

// IsCloudMetadataHost 判断主机名或 IP（含 WHATWG IPv4 编码）是否命中云元数据/高危 SSRF 黑名单。
func IsCloudMetadataHost(host string) bool {
	return browserdata.IsCloudMetadataHost(host)
}

// IsCloudMetadataURL 判断 http/https URL 的目标主机是否命中云元数据/SSRF 黑名单。
func IsCloudMetadataURL(rawURL string) bool {
	_, _, host, ok := NormalizeOrigin(rawURL)
	return ok && browserdata.IsCloudMetadataHost(host)
}

// ApproveOrigin 将已审批的 http/https 站点 origin 记入指定会话工作区白名单。
func (m *BrowserManager) ApproveOrigin(sessionID, rawURL string) {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedOrigins[sid] == nil {
			next.approvedOrigins[sid] = map[string]struct{}{}
		}
		next.approvedOrigins[sid][origin] = struct{}{}
		return true
	})
}

// IsOriginApproved 判断给定 URL 或 origin 是否位于指定会话工作区的已获批站点集合（兼容规范镜像站）。
func (m *BrowserManager) IsOriginApproved(sessionID, rawURL string) bool {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return false
	}
	set := m.loadState().approvedOrigins[m.resolvePoolSID(sessionID)]
	if _, allowed := set[origin]; allowed {
		return true
	}
	for approved := range set {
		if isCanonicalMirrorOrigin(approved, origin) {
			return true
		}
	}
	return false
}

// ApproveFile 将已审批的本地单 .html 规范路径记入指定会话工作区白名单。
func (m *BrowserManager) ApproveFile(sessionID, localPath string) {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedFiles[sid] == nil {
			next.approvedFiles[sid] = map[string]struct{}{}
		}
		next.approvedFiles[sid][canon] = struct{}{}
		return true
	})
}

// IsFileApproved 判断本地文件路径是否已位于指定会话工作区获批集合中。
func (m *BrowserManager) IsFileApproved(sessionID, localPath string) bool {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return false
	}
	_, ok := m.loadState().approvedFiles[m.resolvePoolSID(sessionID)][canon]
	return ok
}

// ApproveEvalOrigin 记录指定会话工作区内已获批执行 eval 的站点标识。
func (m *BrowserManager) ApproveEvalOrigin(sessionID, siteLabel string) {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mutate(func(next *browserManagerState) bool {
		if next.approvedEvalOrigins[sid] == nil {
			next.approvedEvalOrigins[sid] = map[string]struct{}{}
		}
		next.approvedEvalOrigins[sid][key] = struct{}{}
		return true
	})
}

// IsEvalApproved 判断指定会话工作区是否已授予目标站点会话级脚本执行授权。
func (m *BrowserManager) IsEvalApproved(sessionID, siteLabel string) bool {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return false
	}
	set := m.loadState().approvedEvalOrigins[m.resolvePoolSID(sessionID)]
	if _, ok := set[key]; ok {
		return true
	}
	if _, _, _, isHTTP := NormalizeOrigin(key); isHTTP {
		for approved := range set {
			if isCanonicalMirrorOrigin(approved, key) {
				return true
			}
		}
	}
	return false
}

// CheckPageApproved 统一复核当前页面是否处于会话获批集合并返回规范页面标识；
// 对 about:blank / about:srcdoc / 空地址等未提交空白页（且无本地 HTML 路径）返回 ("", false)，绝不将其视为可审批站点。
func (m *BrowserManager) CheckPageApproved(sessionID, curURL, infoLocalPath string) (string, bool) {
	trimmed := strings.TrimSpace(curURL)
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin, m.IsOriginApproved(sessionID, origin)
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		if extracted, ok := extractFileURLPath(trimmed); ok {
			canon := workspace.CanonicalizePath(extracted)
			return canon, canon != "" && m.IsFileApproved(sessionID, canon)
		}
		return trimmed, false
	}
	if strings.TrimSpace(infoLocalPath) != "" && (isBlankOrUncommittedURL(trimmed) || strings.HasPrefix(lower, LocalScheme+"://")) {
		canon := workspace.CanonicalizePath(infoLocalPath)
		return canon, canon != "" && m.IsFileApproved(sessionID, canon)
	}
	if isBlankOrUncommittedURL(trimmed) {
		return "", false
	}
	return trimmed, false
}

func normalizeEvalSiteKey(siteLabel string) string {
	trimmed := strings.TrimSpace(siteLabel)
	if isBlankOrUncommittedURL(trimmed) {
		return ""
	}
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin
	}
	return workspace.CanonicalizePath(trimmed)
}

// SetDriver 替换或延迟绑定底层页面驱动。
func (m *BrowserManager) SetDriver(driver PageDriver) {
	if driver == nil {
		m.driverPtr.Store(nil)
		return
	}
	d := driver
	m.driverPtr.Store(&d)
}

func (m *BrowserManager) driver() PageDriver {
	if ptr := m.driverPtr.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// SetOnChange 注册标签集合或状态变更通知回调。
func (m *BrowserManager) SetOnChange(fn func()) {
	if fn == nil {
		m.onChangePtr.Store(nil)
		return
	}
	cp := fn
	m.onChangePtr.Store(&cp)
}

func (m *BrowserManager) notifyChange() {
	if ptr := m.onChangePtr.Load(); ptr != nil && *ptr != nil {
		(*ptr)()
	}
}

// SetOnActivityChange 注册高频状态变更（Agent 锁态/动作步进/排队/静音）的轻量本地刷新回调，
// 避免高频操作通知外层面板域触发主窗口全局重排。
func (m *BrowserManager) SetOnActivityChange(fn func()) {
	if fn == nil {
		m.onActivityPtr.Store(nil)
		return
	}
	cp := fn
	m.onActivityPtr.Store(&cp)
}

func (m *BrowserManager) notifyActivity() {
	if ptr := m.onActivityPtr.Load(); ptr != nil && *ptr != nil {
		(*ptr)()
		return
	}
	m.notifyChange()
}

// SetSessionPoolResolver 注册会话到共享浏览器标签池的路由解析器（如让子 Agent 共享父会话的浏览器标签池）。
func (m *BrowserManager) SetSessionPoolResolver(fn SessionPoolResolver) {
	if fn == nil {
		m.poolResolver.Store(nil)
		return
	}
	cp := fn
	m.poolResolver.Store(&cp)
}

// ResolveActor 解析调用方 sessionID 与可选显式 Agent 标识对应的共享标签池 ID 与规范化 AgentActor。
func (m *BrowserManager) ResolveActor(sessionID, explicitAgentID, explicitLabel string) (string, AgentActor) {
	rawSID := normalizeSessionID(sessionID)
	poolSID := rawSID
	actor := AgentActor{ID: rawSID, ColorIndex: AgentColorIndex(rawSID)}
	if ptr := m.poolResolver.Load(); ptr != nil && *ptr != nil {
		if resolvedPool, resolvedActor := (*ptr)(strings.TrimSpace(sessionID)); strings.TrimSpace(resolvedPool) != "" {
			poolSID = normalizeSessionID(resolvedPool)
			if id := strings.TrimSpace(resolvedActor.ID); id != "" {
				actor.ID = id
			}
			if lbl := strings.TrimSpace(resolvedActor.Label); lbl != "" {
				actor.Label = lbl
			}
			actor.ColorIndex = AgentColorIndex(actor.ID)
		}
	}
	if id := strings.TrimSpace(explicitAgentID); id != "" {
		actor.ID = id
		actor.ColorIndex = AgentColorIndex(id)
	}
	if lbl := strings.TrimSpace(explicitLabel); lbl != "" {
		actor.Label = lbl
	}
	if actor.ID == "" {
		actor.ID = poolSID
		actor.ColorIndex = AgentColorIndex(poolSID)
	}
	return poolSID, actor
}

func (m *BrowserManager) resolvePoolSID(sessionID string) string {
	poolSID, _ := m.ResolveActor(sessionID, "", "")
	return poolSID
}

// SetRevokeCallbacks 注册在关闭标签、删除会话或全量关闭时的额外吊销回调。
func (m *BrowserManager) SetRevokeCallbacks(onTab func(sessionID, tabID string), onSession func(sessionID string), onAll func()) {
	storeOpt := func(dst *atomic.Pointer[func(string, string)], fn func(string, string)) {
		if fn == nil {
			dst.Store(nil)
			return
		}
		cp := fn
		dst.Store(&cp)
	}
	storeOpt(&m.onTabRevoke, onTab)
	if onSession == nil {
		m.onSessionRevoke.Store(nil)
	} else {
		cp := onSession
		m.onSessionRevoke.Store(&cp)
	}
	if onAll == nil {
		m.onAllRevoke.Store(nil)
	} else {
		cp := onAll
		m.onAllRevoke.Store(&cp)
	}
}
