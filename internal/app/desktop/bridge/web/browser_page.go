// browser_page.go 实现内置浏览器单页原生 WebView 句柄 browserPage：
// 权限全拒、15s 崩溃自动重载、Windows 安全打开 DevTools、元素检视、DOM 快照、动作执行与 CaptureGate 防死锁截图。
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	crashAutoReloadWindow      = 15 * time.Second
	visibleScreenshotTimeout   = 8 * time.Second
	hiddenWinScreenshotTimeout = 2 * time.Second
	emptyScreenshotMaxRetries  = 4
	emptyScreenshotRetryStep   = 120 * time.Millisecond
)

type browserPageState struct {
	sessionID                                               string
	policyOpts                                              PolicyOptions
	lastURL, lastTitle, localToken                          string
	agentMode, agentModeSynced                              bool
	lockState                                               AgentLockState
	lastBlockedNav                                          string
	crashed, inspectOn                                      bool
	lastCrashAt                                             time.Time
	loading, canGoBack, canGoForward                        bool
	lastPopupLogin                                          *PopupLoginResult
	mountSeq                                                uint64
	viewport                                                ViewportSpec
	containerW                                              float32
	lastAppliedZoom                                         float64
	scaleApplied                                            bool
	scrollChromeJSON, scrollChromePushed                    string
	favicon                                                 *ui.Bitmap
	faviconOrigin, loadError, loadErrorURL, redirectLoopURL string
	redirectLoopBlocked                                     bool
	autoNavTimes                                            []time.Time
}

type browserPage struct {
	driver                          *MyGoDriver
	svc                             *Service
	binding                         PageBinding
	wv                              *mygo.WebView
	st                              atomic.Pointer[browserPageState]
	mounted, offscreenMount, closed atomic.Bool
	audible, userMuted, hiddenMuted atomic.Bool
	lockPushPending                 atomic.Pointer[string]
	lockPushBusy                    atomic.Bool
	metaSyncGen                     atomic.Uint64
	closeOnce                       sync.Once
	stopCh                          chan struct{}
	captureGate                     CaptureGate
	captureFn                       func() ([]byte, error)
	zoomApplyFn                     func(float64)
	liveURLFn                       func() string
	evalFn                          func(context.Context, string) (any, error)
	offs                            []func()
}

func newBrowserPage(
	driver *MyGoDriver, svc *Service, binding PageBinding, wv *mygo.WebView,
	lastURL, lastTitle string, polOpts PolicyOptions, fromAgent bool,
) *browserPage {
	normBind := binding.Normalize()
	initURL := strings.TrimSpace(lastURL)
	if isBlankOrUncommittedURL(initURL) {
		initURL = ""
	}
	bp := &browserPage{
		driver: driver, svc: svc, binding: normBind, wv: wv, stopCh: make(chan struct{}),
	}
	bp.st.Store(&browserPageState{
		sessionID: normBind.SessionID, policyOpts: polOpts, lastURL: initURL, lastTitle: lastTitle,
		agentMode: fromAgent, mountSeq: normBind.MountSeq,
		viewport: NormalizeViewport(ViewportSpec{}), lastAppliedZoom: 1.0,
	})
	return bp
}

func (p *browserPage) loadState() browserPageState {
	if s := p.st.Load(); s != nil {
		return *s
	}
	return browserPageState{}
}

func (p *browserPage) updateState(fn func(*browserPageState)) browserPageState {
	for {
		cur := p.st.Load()
		var next browserPageState
		if cur != nil {
			next = *cur
		}
		fn(&next)
		if p.st.CompareAndSwap(cur, &next) {
			return next
		}
	}
}

func (p *browserPage) wireEvents() {
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
	pg.SetWindowOpenHandler(p.handleWindowOpen)

	p.offs = append(p.offs,
		pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if e == nil {
				return
			}
			allowed, loopTripped, reason := p.evaluateWillNavigate(e.URL, e.UserInitiated, time.Now())
			if !allowed {
				e.PreventDefault()
				if loopTripped {
					pg.Stop()
				}
				if loopTripped || reason != "" {
					p.notifyUI()
				}
			}
		}),
		pg.OnDidNavigate(func(u string) {
			p.handleDidNavigate(u, pg.CanGoBack(), pg.CanGoForward())
		}),
		pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			if e != nil {
				p.syncPageRoute(pg, e.Title)
			}
		}),
		pg.OnAudibleChanged(func(a bool) {
			if p.audible.Swap(a) != a {
				p.notifyUI()
			}
		}),
		pg.OnDidFinishLoad(func() {
			applied, metaChanged := p.handleDidFinishLoadWithURL(pg.URL(), pg.CanGoBack(), pg.CanGoForward())
			if !applied {
				return
			}
			st := p.loadState()
			if st.agentMode {
				p.evalAsyncWithTimeout("window.__plumeBrowserSetMode && window.__plumeBrowserSetMode(true)", 1500*time.Millisecond)
				p.updateState(func(s *browserPageState) { s.agentModeSynced = true })
			}
			if st.lockState.Locked {
				p.pushLockOverlayAsync(st.lockState)
			}
			p.applyEffectiveZoom(true, true)
			p.pushScrollChromeAsync(true)
			p.schedulePageMetaAndFaviconSync()
			if metaChanged {
				p.notifyMetaUI()
				return
			}
			p.notifyUI()
		}),
		pg.OnDidFailLoad(func(loadErr *mygo.LoadError) {
			if p.recordLoadFailure(loadErr) {
				back, fwd := pg.CanGoBack(), pg.CanGoForward()
				p.updateState(func(s *browserPageState) {
					s.canGoBack = back
					s.canGoForward = fwd
				})
				p.notifyUI()
			}
		}),
		pg.OnRenderProcessGone(func(_ string) {
			now := time.Now()
			if p.svc != nil {
				now = p.svc.now()
			}
			var canAutoReload bool
			p.updateState(func(s *browserPageState) {
				canAutoReload = s.lastCrashAt.IsZero() || now.Sub(s.lastCrashAt) > crashAutoReloadWindow
				s.lastCrashAt = now
				s.loading = canAutoReload
				s.crashed = !canAutoReload
			})
			if canAutoReload {
				pg.Reload()
			}
			p.notifyUI()
		}),
	)
	if !hasCommittedTarget(p.loadState()) || !isBlankOrUncommittedURL(pg.URL()) {
		back, fwd, initLoading := pg.CanGoBack(), pg.CanGoForward(), pg.IsLoading()
		p.updateState(func(s *browserPageState) {
			s.canGoBack = back
			s.canGoForward = fwd
			s.loading = initLoading
		})
	}
	p.startRouteSyncLoop(pg)
}

// applyPageURL 将合法非空白、非本地协议 URL 写入状态，并在跨源时清理旧站点 Favicon；返回是否发生可见变更。
func applyPageURL(s *browserPageState, rawURL string) bool {
	u := strings.TrimSpace(rawURL)
	if isBlankOrUncommittedURL(u) || strings.HasPrefix(u, LocalScheme+"://") {
		return false
	}
	changed := false
	if s.lastURL != u {
		s.lastURL = u
		changed = true
	}
	if nextOrigin := pageOriginKey(u); nextOrigin != "" && s.faviconOrigin != "" && s.faviconOrigin != nextOrigin {
		s.favicon = nil
		s.faviconOrigin = ""
		changed = true
	}
	return changed
}

func (p *browserPage) activePage() *mygo.Page {
	if p == nil || p.closed.Load() || p.wv == nil || p.wv.IsDestroyed() {
		return nil
	}
	return p.wv.Page()
}

func (p *browserPage) handleDidNavigate(rawURL string, back, fwd bool) {
	if p == nil || p.closed.Load() {
		return
	}
	u := strings.TrimSpace(rawURL)
	if isBlankOrUncommittedURL(u) {
		// 因为建页先以 about:blank 占位再 LoadURL，所以已有真实目标时必须忽略迟到的空白导航回调。
		if !hasCommittedTarget(p.loadState()) {
			p.updateState(func(s *browserPageState) {
				s.canGoBack = back
				s.canGoForward = fwd
			})
		}
		return
	}
	metaChanged := false
	p.metaSyncGen.Add(1)
	p.updateState(func(s *browserPageState) {
		metaChanged = applyPageURL(s, u)
		s.agentModeSynced = false
		s.crashed = false
		s.loadError = ""
		s.loadErrorURL = ""
		s.canGoBack = back
		s.canGoForward = fwd
	})
	if metaChanged {
		p.notifyMetaUI()
		return
	}
	p.notifyUI()
}

func (p *browserPage) handleDidFinishLoadWithURL(curURL string, back, fwd bool) (applied bool, metaChanged bool) {
	if p == nil || p.closed.Load() {
		return false, false
	}
	u := strings.TrimSpace(curURL)
	// 初始 about:blank / about:srcdoc 占位页完成加载时，若已有真实目标则绝不提前清 loading 或推空态。
	if isBlankOrUncommittedURL(u) && hasCommittedTarget(p.loadState()) {
		return false, false
	}
	p.updateState(func(s *browserPageState) {
		s.loading = false
		s.canGoBack = back
		s.canGoForward = fwd
		metaChanged = applyPageURL(s, u)
	})
	return true, metaChanged
}

func (p *browserPage) WebView() *mygo.WebView { return p.wv }
func (p *browserPage) IsCrashed() bool        { return p.loadState().crashed }
func (p *browserPage) TabID() string          { return p.binding.ResourceID }
func (p *browserPage) Title() string          { return p.loadState().lastTitle }
func (p *browserPage) IsLoading() bool        { return p.loadState().loading }
func (p *browserPage) CanGoBack() bool        { return p.loadState().canGoBack }
func (p *browserPage) CanGoForward() bool     { return p.loadState().canGoForward }
func (p *browserPage) StopLoading()           { p.StopLoadingNonBlocking() }
func (p *browserPage) IsClosed() bool {
	return p == nil || p.closed.Load() || (p.wv != nil && p.wv.IsDestroyed())
}

func (p *browserPage) SessionID() string {
	if sid := strings.TrimSpace(p.loadState().sessionID); sid != "" {
		return sid
	}
	return p.binding.SessionID
}

func (p *browserPage) SetMounted(v bool) {
	if p != nil {
		p.mounted.Store(v)
	}
}

func (p *browserPage) promoteMountSeq(seq uint64) {
	p.updateState(func(s *browserPageState) {
		if seq > s.mountSeq {
			s.mountSeq = seq
		}
	})
}

func (p *browserPage) RecoverCrash() {
	p.updateState(func(s *browserPageState) {
		s.crashed = false
		s.loading = true
	})
	if pg := p.activePage(); pg != nil {
		pg.Reload()
	}
	p.notifyUI()
}

func (p *browserPage) ToggleDevTools() {
	pg := p.activePage()
	if pg == nil {
		return
	}
	if runtime.GOOS == "windows" {
		pg.OpenDevTools()
		return
	}
	pg.ToggleDevTools()
}

func (p *browserPage) SetInspectMode(on bool) {
	p.updateState(func(s *browserPageState) { s.inspectOn = on })
	p.evalAsyncWithTimeout(fmt.Sprintf("window.__plumeSetInspect && window.__plumeSetInspect(%t)", on), 2*time.Second)
}

func (p *browserPage) PopInspectCapture(ctx context.Context) (*InspectCapture, bool) {
	var capData InspectCapture
	ok, err := p.evalJSON(ctx, "window.__plumePopInspect ? window.__plumePopInspect() : ''", &capData)
	if err != nil || !ok {
		return nil, false
	}
	p.updateState(func(s *browserPageState) { s.inspectOn = false })
	return &capData, true
}

func (p *browserPage) GoBackNonBlocking()    { p.stepHistory(false) }
func (p *browserPage) GoForwardNonBlocking() { p.stepHistory(true) }

func (p *browserPage) stepHistory(forward bool) {
	pg := p.activePage()
	if pg == nil {
		return
	}
	p.updateState(func(s *browserPageState) { s.loading = true })
	if forward {
		pg.GoForward()
		return
	}
	pg.GoBack()
}

func (p *browserPage) Load(_ context.Context, target ResolvedTarget) error {
	pg := p.wv.Page()
	if pg == nil {
		return ErrDriverUnavailable
	}
	oldTok := ""
	var polOpts PolicyOptions
	curSID := p.SessionID()
	if p.svc != nil {
		polOpts = p.svc.policyOptionsFor(curSID, target.AllowedRoots)
	}
	p.updateState(func(s *browserPageState) {
		oldTok = s.localToken
		s.localToken = ""
		s.lastURL = target.URL
		s.lastBlockedNav = ""
		s.crashed = false
		resetLoadState(s)
		if p.svc == nil {
			polOpts = s.policyOpts
			polOpts.ExtraRoots = append([]string(nil), target.AllowedRoots...)
		}
		s.policyOpts = polOpts
	})
	if oldTok != "" && p.svc != nil {
		p.svc.RevokeLocalHTMLToken(oldTok)
	}
	navURL := target.URL
	newTok := ""
	if target.Kind == TargetLocalHTML && target.LocalPath != "" {
		if p.svc == nil {
			return ErrInvalidLocalHTML
		}
		binding := p.binding
		binding.SessionID = curSID
		if seq := p.loadState().mountSeq; seq > binding.MountSeq {
			binding.MountSeq = seq
		}
		tok, localURL := p.svc.RegisterLocalHTML(binding, target.LocalPath, pg, polOpts)
		if tok == "" || localURL == "" {
			return ErrInvalidLocalHTML
		}
		newTok, navURL = tok, localURL
	}
	p.updateState(func(s *browserPageState) {
		if newTok != "" {
			s.localToken = newTok
		}
		s.loading = true
	})
	if err := pg.LoadURL(navURL); err != nil {
		p.updateState(func(s *browserPageState) { s.loading = false })
		return err
	}
	return nil
}

func (p *browserPage) URL() string {
	if p == nil {
		return ""
	}
	live := ""
	if p.liveURLFn != nil {
		live = strings.TrimSpace(p.liveURLFn())
	} else if pg := p.activePage(); pg != nil {
		live = strings.TrimSpace(pg.URL())
	}
	// 优先读取实时 WebView URL（SPA history.pushState/replaceState 后原生 URL 已更新），
	// 若为真实非空白、非 plume-local 地址则同步回写原子缓存；仅在实时值为空或空白占位页时回退缓存。
	if !isBlankOrUncommittedURL(live) && !strings.HasPrefix(live, LocalScheme+"://") {
		if p.loadState().lastURL != live {
			p.updateState(func(s *browserPageState) { applyPageURL(s, live) })
		}
		return live
	}
	if u := strings.TrimSpace(p.loadState().lastURL); !isBlankOrUncommittedURL(u) {
		return u
	}
	return ""
}

func (p *browserPage) SetAgentMode(agentActive bool) {
	prev := p.loadState()
	if prev.agentMode == agentActive && prev.agentModeSynced {
		return
	}
	p.updateState(func(s *browserPageState) { s.agentMode = agentActive })
	pg := p.activePage()
	if pg == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	code := fmt.Sprintf("window.__plumeBrowserSetMode && window.__plumeBrowserSetMode(%t)", agentActive)
	if _, err := pg.EvalContext(ctx, code); err == nil {
		p.updateState(func(s *browserPageState) {
			if s.agentMode == agentActive {
				s.agentModeSynced = true
			}
		})
	}
}

func (p *browserPage) SyncAgentLock(st AgentLockState) {
	if p == nil {
		return
	}
	p.updateState(func(s *browserPageState) { s.lockState = st })
	p.pushLockOverlayAsync(st)
}

func (p *browserPage) pushLockOverlayAsync(st AgentLockState) {
	if p.activePage() == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	code := "window.__plumeBrowserSetLock && window.__plumeBrowserSetLock(" + string(raw) + ")"
	p.lockPushPending.Store(&code)
	p.pumpLockPush()
}

func (p *browserPage) ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error) {
	selJSON, _ := json.Marshal(req.Selector)
	code := fmt.Sprintf("window.__plumeReadSnapshot ? window.__plumeReadSnapshot(%s, %d, %d) : ''", string(selJSON), req.Offset, req.MaxChars)
	var parsed struct {
		PageSnapshot
		WallSignals WallSignals `json:"wallSignals"`
	}
	ok, err := p.evalJSON(ctx, code, &parsed)
	if err != nil {
		return PageSnapshot{}, err
	}
	if !ok {
		return PageSnapshot{URL: p.URL()}, nil
	}
	snap := parsed.PageSnapshot
	snap.WallSignals = parsed.WallSignals
	if strings.HasPrefix(snap.URL, LocalScheme+"://") || isBlankOrUncommittedURL(snap.URL) {
		snap.URL = p.URL()
		return snap, nil
	}
	p.handleRouteUpdate(snap.URL, snap.Title, nil, nil)
	return snap, nil
}

func (p *browserPage) Act(ctx context.Context, req ActRequest) (ActOutcome, error) {
	pg := p.wv.Page()
	if pg == nil {
		return ActOutcome{}, ErrDriverUnavailable
	}
	switch req.Action {
	case "back", "forward":
		forward := req.Action == "forward"
		if (forward && pg.CanGoForward()) || (!forward && pg.CanGoBack()) {
			p.updateState(func(s *browserPageState) { s.loading = true })
		}
		if forward {
			pg.GoForward()
		} else {
			pg.GoBack()
		}
		return ActOutcome{OK: true, Message: "navigated " + req.Action, Dialogs: p.drainDialogs(ctx)}, nil
	case "reload":
		if p.IsCrashed() {
			p.RecoverCrash()
			return ActOutcome{OK: true, Message: "recovered", Dialogs: p.drainDialogs(ctx)}, nil
		}
		p.updateState(func(s *browserPageState) { s.loading = true })
		pg.Reload()
		return ActOutcome{OK: true, Message: "reloaded", Dialogs: p.drainDialogs(ctx)}, nil
	case "wait":
		d := time.Duration(req.WaitMs) * time.Millisecond
		if d <= 0 {
			d = 300 * time.Millisecond
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ActOutcome{}, ctx.Err()
		case <-t.C:
			return ActOutcome{OK: true, Message: "waited", Dialogs: p.drainDialogs(ctx)}, nil
		}
	}
	argJSON, _ := json.Marshal(req)
	var out ActOutcome
	ok, err := p.evalJSON(ctx, "window.__plumeAct ? window.__plumeAct("+string(argJSON)+") : ''", &out)
	if err != nil {
		return ActOutcome{}, err
	}
	if !ok {
		return ActOutcome{OK: false, Message: "preload bridge unavailable"}, nil
	}
	if blocked := p.popBlockedNavigation(); blocked != "" {
		return ActOutcome{OK: false, Message: blocked}, nil
	}
	p.syncPageRoute(pg, "")
	return out, nil
}

func (p *browserPage) Screenshot(ctx context.Context) (ScreenshotResult, error) {
	captureFn := p.captureFn
	if captureFn == nil {
		if p.wv == nil || p.wv.IsDestroyed() {
			return ScreenshotResult{}, errors.New("browser: webview destroyed")
		}
		captureFn = p.wv.CapturePage
	}
	timeout, hiddenWin := p.screenshotTimeout(runtime.GOOS)
	var raw []byte
	var err error
	for attempt := 0; attempt <= emptyScreenshotMaxRetries; attempt++ {
		raw, err = p.captureGate.Run(ctx, timeout, captureFn)
		if err != nil {
			if hiddenWin && (errors.Is(err, ErrCaptureTimeout) || errors.Is(err, ErrCaptureBusy)) {
				return ScreenshotResult{}, errors.New("browser screenshot timed out: tab is hidden on Windows")
			}
			return ScreenshotResult{}, err
		}
		if len(raw) > 0 {
			break
		}
		if attempt == emptyScreenshotMaxRetries {
			return ScreenshotResult{}, errors.New("browser screenshot returned empty image (0 bytes): target tab surface has not finished painting")
		}
		p.notifyUI()
		ticker := time.NewTicker(emptyScreenshotRetryStep)
		select {
		case <-ctx.Done():
			ticker.Stop()
			return ScreenshotResult{}, ctx.Err()
		case <-ticker.C:
			ticker.Stop()
		}
	}
	w, h := 0, 0
	if cfg, cErr := png.DecodeConfig(bytes.NewReader(raw)); cErr == nil {
		w, h = cfg.Width, cfg.Height
	}
	return ScreenshotResult{PNG: raw, Width: w, Height: h, URL: p.URL(), Title: p.Title()}, nil
}

func (p *browserPage) Close() {
	p.closed.Store(true)
	p.metaSyncGen.Add(1)
	p.closeOnce.Do(func() {
		if p.stopCh != nil {
			close(p.stopCh)
		}
		var tok string
		p.updateState(func(s *browserPageState) {
			tok = s.localToken
			s.localToken = ""
			s.loading = false
		})
		if tok != "" && p.svc != nil {
			p.svc.RevokeLocalHTMLToken(tok)
		}
		for _, off := range p.offs {
			if off != nil {
				off()
			}
		}
		p.offs = nil
		p.silenceBeforeDestroy()
		if p.wv != nil && !p.wv.IsDestroyed() {
			p.wv.Destroy()
		}
	})
}
