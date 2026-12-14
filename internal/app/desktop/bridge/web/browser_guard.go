// browser_guard.go 实现内置浏览器真弹窗安全守卫、登录回写稳定收敛、主标签导航守卫
// 以及云元数据/WHATWG IPv4 SSRF 黑名单判定。
package web

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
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

func (p *browserPage) ReloadForPopupWriteback() { p.ReloadNonBlocking() }

func (p *browserPage) ApplyPopupWriteback(res PopupLoginResult) {
	if p == nil {
		return
	}
	cp := res
	p.updateState(func(s *browserPageState) {
		s.lastPopupLogin = &cp
		if u := strings.TrimSpace(res.OpenerURL); u != "" && !strings.HasPrefix(u, LocalScheme+"://") {
			s.lastURL = u
		}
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
		return p.driver != nil && p.driver.isOriginApproved(p.binding.SessionID, origin)
	})
}

// IsCloudMetadataHost 判断主机名或 IP（含 WHATWG IPv4 编码）是否命中云元数据/高危 SSRF 黑名单。
func IsCloudMetadataHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]"))), ".")
	if h == "" {
		return false
	}
	switch h {
	case "metadata", "metadata.google.internal", "metadata.goog",
		"instance-data", "instance-data.ec2.internal",
		"metadata.azure.internal", "metadata.tencentyun.com", "metadata.aliyun.internal":
		return true
	}
	if strings.HasSuffix(h, ".metadata.internal") || strings.HasSuffix(h, ".metadata.google.internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isCloudMetadataAddr(addr)
	}
	if addr, ok := parseWHATWGIPv4(h); ok {
		return isCloudMetadataAddr(addr)
	}
	return false
}

// IsCloudMetadataURL 判断 http/https URL 的目标主机是否命中云元数据/SSRF 黑名单。
func IsCloudMetadataURL(rawURL string) bool {
	_, _, host, ok := NormalizeOrigin(rawURL)
	return ok && IsCloudMetadataHost(host)
}

func parseWHATWGIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	nums := make([]uint64, len(parts))
	for i, part := range parts {
		n, ok := parseWHATWGIPv4Number(part)
		if !ok {
			return netip.Addr{}, false
		}
		nums[i] = n
	}
	lastIdx := len(nums) - 1
	for i := 0; i < lastIdx; i++ {
		if nums[i] > 255 {
			return netip.Addr{}, false
		}
	}
	if nums[lastIdx] >= uint64(1)<<(8*uint(5-len(nums))) {
		return netip.Addr{}, false
	}
	var ip uint32
	for i := 0; i < lastIdx; i++ {
		ip += uint32(nums[i]) << (8 * uint(3-i))
	}
	ip += uint32(nums[lastIdx])
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func parseWHATWGIPv4Number(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	base, digits := 10, part
	if strings.HasPrefix(part, "0x") {
		base, digits = 16, part[2:]
		if digits == "" {
			return 0, true
		}
	} else if len(part) > 1 && part[0] == '0' {
		base, digits = 8, part[1:]
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isCloudMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if (b[0] == 100 && b[1] == 100 && b[2] == 100 && b[3] == 200) ||
			(b[0] == 192 && b[1] == 0 && b[2] == 0 && b[3] == 192) {
			return true
		}
	}
	return addr.String() == "fd00:ec2::254"
}
