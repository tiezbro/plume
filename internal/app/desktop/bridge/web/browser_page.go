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
)

const (
	crashAutoReloadWindow      = 15 * time.Second
	visibleScreenshotTimeout   = 8 * time.Second
	hiddenWinScreenshotTimeout = 2 * time.Second
)

type browserPageState struct {
	policyOpts      PolicyOptions
	lastURL         string
	lastTitle       string
	localToken      string
	agentMode       bool
	agentModeSynced bool
	lockState       AgentLockState
	lastBlockedNav  string
	crashed         bool
	lastCrashAt     time.Time
	inspectOn       bool
	loading         bool
	canGoBack       bool
	canGoForward    bool
	lastPopupLogin  *PopupLoginResult
	mountSeq        uint64
}

type browserPage struct {
	driver      *MyGoDriver
	svc         *Service
	binding     PageBinding
	wv          *mygo.WebView
	st          atomic.Pointer[browserPageState]
	mounted     atomic.Bool
	closed      atomic.Bool
	closeOnce   sync.Once
	captureGate CaptureGate
	captureFn   func() ([]byte, error)
	offs        []func()
}

func newBrowserPage(
	driver *MyGoDriver,
	svc *Service,
	binding PageBinding,
	wv *mygo.WebView,
	lastURL, lastTitle string,
	polOpts PolicyOptions,
	fromAgent bool,
) *browserPage {
	bp := &browserPage{
		driver:  driver,
		svc:     svc,
		binding: binding.Normalize(),
		wv:      wv,
	}
	bp.st.Store(&browserPageState{
		policyOpts: polOpts,
		lastURL:    lastURL,
		lastTitle:  lastTitle,
		agentMode:  fromAgent,
		mountSeq:   bp.binding.MountSeq,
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
			allowed, reason := p.shouldAllowNavigation(e.URL)
			if !allowed {
				e.PreventDefault()
				if reason != "" {
					p.updateState(func(s *browserPageState) { s.lastBlockedNav = reason })
					p.notifyUI()
				}
				return
			}
			p.updateState(func(s *browserPageState) { s.loading = true })
		}),
		pg.OnDidNavigate(func(u string) {
			back, fwd := pg.CanGoBack(), pg.CanGoForward()
			urlChanged := false
			p.updateState(func(s *browserPageState) {
				if !strings.HasPrefix(u, LocalScheme+"://") && u != "" && s.lastURL != u {
					s.lastURL = u
					urlChanged = true
				}
				s.agentModeSynced = false
				s.crashed = false
				s.canGoBack = back
				s.canGoForward = fwd
			})
			if urlChanged {
				p.notifyMetaUI()
				return
			}
			p.notifyUI()
		}),
		pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			if e != nil {
				p.applyTitleUpdate(e.Title)
			}
		}),
		pg.OnDidFinishLoad(func() {
			done := false
			p.syncNavFlagsFromPage(pg, &done)
			st := p.loadState()
			if st.agentMode {
				p.evalAsyncWithTimeout("window.__plumeBrowserSetMode && window.__plumeBrowserSetMode(true)", 1500*time.Millisecond)
				p.updateState(func(s *browserPageState) { s.agentModeSynced = true })
			}
			if st.lockState.Locked {
				p.pushLockOverlayAsync(st.lockState)
			}
			p.notifyUI()
		}),
		pg.OnDidFailLoad(func(_ *mygo.LoadError) {
			done := false
			p.syncNavFlagsFromPage(pg, &done)
			p.notifyUI()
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
				if !canAutoReload {
					s.crashed = true
				}
			})
			if canAutoReload {
				pg.Reload()
			}
			p.notifyUI()
		}),
	)
	initLoading := pg.IsLoading()
	p.syncNavFlagsFromPage(pg, &initLoading)
}

func (p *browserPage) WebView() *mygo.WebView { return p.wv }
func (p *browserPage) IsCrashed() bool        { return p.loadState().crashed }
func (p *browserPage) SessionID() string      { return p.binding.SessionID }
func (p *browserPage) TabID() string          { return p.binding.ResourceID }
func (p *browserPage) Title() string          { return p.loadState().lastTitle }
func (p *browserPage) IsLoading() bool        { return p.loadState().loading }
func (p *browserPage) CanGoBack() bool        { return p.loadState().canGoBack }
func (p *browserPage) CanGoForward() bool     { return p.loadState().canGoForward }

func (p *browserPage) SetMounted(v bool) {
	if p != nil {
		p.mounted.Store(v)
	}
}

func (p *browserPage) IsClosed() bool {
	return p == nil || p.closed.Load() || (p.wv != nil && p.wv.IsDestroyed())
}

func (p *browserPage) promoteMountSeq(seq uint64) {
	p.updateState(func(s *browserPageState) {
		if seq > s.mountSeq {
			s.mountSeq = seq
		}
	})
}

func (p *browserPage) StopLoading() {
	p.updateState(func(s *browserPageState) { s.loading = false })
	if pg := p.wv.Page(); pg != nil {
		pg.Stop()
	}
	p.notifyUI()
}

func (p *browserPage) RecoverCrash() {
	p.updateState(func(s *browserPageState) {
		s.crashed = false
		s.loading = true
	})
	if pg := p.wv.Page(); pg != nil {
		pg.Reload()
	}
	p.notifyUI()
}

func (p *browserPage) ToggleDevTools() {
	pg := p.wv.Page()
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
	pg := p.wv.Page()
	if pg == nil {
		return nil, false
	}
	val, err := pg.EvalContext(ctx, "window.__plumePopInspect ? window.__plumePopInspect() : ''")
	if err != nil {
		return nil, false
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var capData InspectCapture
	if json.Unmarshal([]byte(raw), &capData) != nil {
		return nil, false
	}
	p.updateState(func(s *browserPageState) { s.inspectOn = false })
	return &capData, true
}

func (p *browserPage) GoBackNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *browserPageState) { s.loading = true })
		pg.GoBack()
	}
}

func (p *browserPage) GoForwardNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *browserPageState) { s.loading = true })
		pg.GoForward()
	}
}

func (p *browserPage) ReloadNonBlocking() {
	if pg := p.wv.Page(); pg != nil {
		p.updateState(func(s *browserPageState) { s.loading = true })
		pg.Reload()
	}
}

func (p *browserPage) Load(_ context.Context, target ResolvedTarget) error {
	pg := p.wv.Page()
	if pg == nil {
		return ErrDriverUnavailable
	}
	var (
		oldTok  string
		polOpts PolicyOptions
	)
	if p.svc != nil {
		polOpts = p.svc.policyOptionsFor(p.binding.SessionID, target.AllowedRoots)
	}
	p.updateState(func(s *browserPageState) {
		oldTok = s.localToken
		s.localToken = ""
		s.lastURL = target.URL
		s.lastBlockedNav = ""
		s.crashed = false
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
	if target.Kind == TargetLocalHTML && target.LocalPath != "" {
		if p.svc == nil {
			return ErrInvalidLocalHTML
		}
		binding := p.binding
		if seq := p.loadState().mountSeq; seq > binding.MountSeq {
			binding.MountSeq = seq
		}
		tok, localURL := p.svc.RegisterLocalHTML(binding, target.LocalPath, pg, polOpts)
		if tok == "" || localURL == "" {
			return ErrInvalidLocalHTML
		}
		p.updateState(func(s *browserPageState) { s.localToken = tok })
		navURL = localURL
	}
	p.updateState(func(s *browserPageState) { s.loading = true })
	if err := pg.LoadURL(navURL); err != nil {
		p.updateState(func(s *browserPageState) { s.loading = false })
		return err
	}
	return nil
}

func (p *browserPage) URL() string {
	u := p.loadState().lastURL
	if p.wv != nil {
		if pg := p.wv.Page(); pg != nil {
			if cur := pg.URL(); cur != "" && !strings.HasPrefix(cur, LocalScheme+"://") {
				return cur
			}
		}
	}
	return u
}

func (p *browserPage) SetAgentMode(agentActive bool) {
	prev := p.loadState()
	if prev.agentMode == agentActive && prev.agentModeSynced {
		return
	}
	p.updateState(func(s *browserPageState) { s.agentMode = agentActive })
	if p.wv != nil {
		if pg := p.wv.Page(); pg != nil {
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
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	raw, err := json.Marshal(struct {
		Locked      bool   `json:"locked"`
		Phase       string `json:"phase,omitempty"`
		ActionLabel string `json:"actionLabel,omitempty"`
		StepIndex   int    `json:"stepIndex,omitempty"`
		StepTotal   int    `json:"stepTotal,omitempty"`
	}{
		Locked: st.Locked, Phase: st.Phase, ActionLabel: st.ActionLabel,
		StepIndex: st.StepIndex, StepTotal: st.StepTotal,
	})
	if err != nil {
		return
	}
	p.evalAsyncWithTimeout("window.__plumeBrowserSetLock && window.__plumeBrowserSetLock("+string(raw)+")", 1500*time.Millisecond)
}

func (p *browserPage) ReadSnapshot(ctx context.Context, req PageReadRequest) (PageSnapshot, error) {
	pg := p.wv.Page()
	if pg == nil {
		return PageSnapshot{}, ErrDriverUnavailable
	}
	selJSON, _ := json.Marshal(req.Selector)
	code := fmt.Sprintf("window.__plumeReadSnapshot ? window.__plumeReadSnapshot(%s, %d, %d) : ''", string(selJSON), req.Offset, req.MaxChars)
	val, err := pg.EvalContext(ctx, code)
	if err != nil {
		return PageSnapshot{}, err
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return PageSnapshot{URL: p.URL()}, nil
	}
	var parsed struct {
		PageSnapshot
		WallSignals WallSignals `json:"wallSignals"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return PageSnapshot{}, err
	}
	snap := parsed.PageSnapshot
	snap.WallSignals = parsed.WallSignals
	if strings.HasPrefix(snap.URL, LocalScheme+"://") {
		snap.URL = p.URL()
	}
	return snap, nil
}

func (p *browserPage) Act(ctx context.Context, req ActRequest) (ActOutcome, error) {
	pg := p.wv.Page()
	if pg == nil {
		return ActOutcome{}, ErrDriverUnavailable
	}
	switch req.Action {
	case "back":
		if pg.CanGoBack() {
			p.updateState(func(s *browserPageState) { s.loading = true })
		}
		pg.GoBack()
		return ActOutcome{OK: true, Message: "navigated back", Dialogs: p.drainDialogs(ctx)}, nil
	case "forward":
		if pg.CanGoForward() {
			p.updateState(func(s *browserPageState) { s.loading = true })
		}
		pg.GoForward()
		return ActOutcome{OK: true, Message: "navigated forward", Dialogs: p.drainDialogs(ctx)}, nil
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
	val, err := pg.EvalContext(ctx, "window.__plumeAct ? window.__plumeAct("+string(argJSON)+") : ''")
	if err != nil {
		return ActOutcome{}, err
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return ActOutcome{OK: false, Message: "preload bridge unavailable"}, nil
	}
	var out ActOutcome
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return ActOutcome{}, err
	}
	if blocked := p.popBlockedNavigation(); blocked != "" {
		return ActOutcome{OK: false, Message: blocked}, nil
	}
	return out, nil
}

func (p *browserPage) SetViewport(_ context.Context, vp ViewportSpec) error {
	if pg := p.wv.Page(); pg != nil {
		pg.SetZoomFactor(vp.Zoom)
	}
	return nil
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
	raw, err := p.captureGate.Run(ctx, timeout, captureFn)
	if err != nil {
		if hiddenWin && (errors.Is(err, ErrCaptureTimeout) || errors.Is(err, ErrCaptureBusy)) {
			return ScreenshotResult{}, errors.New("browser screenshot timed out: tab is hidden on Windows")
		}
		return ScreenshotResult{}, err
	}
	w, h := 0, 0
	if cfg, cErr := png.DecodeConfig(bytes.NewReader(raw)); cErr == nil {
		w, h = cfg.Width, cfg.Height
	}
	return ScreenshotResult{PNG: raw, Width: w, Height: h, URL: p.URL(), Title: p.Title()}, nil
}

func (p *browserPage) screenshotTimeout(goos string) (time.Duration, bool) {
	if goos == "windows" && !p.mounted.Load() {
		return hiddenWinScreenshotTimeout, true
	}
	return visibleScreenshotTimeout, false
}

func (p *browserPage) Close() {
	p.closed.Store(true)
	p.closeOnce.Do(func() {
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
		if p.wv != nil && !p.wv.IsDestroyed() {
			p.wv.Destroy()
		}
	})
}

func (p *browserPage) syncNavFlagsFromPage(pg *mygo.Page, loading *bool) {
	if pg == nil {
		return
	}
	back, fwd := pg.CanGoBack(), pg.CanGoForward()
	p.updateState(func(s *browserPageState) {
		s.canGoBack = back
		s.canGoForward = fwd
		if loading != nil {
			s.loading = *loading
		}
	})
}

func (p *browserPage) evalAsyncWithTimeout(code string, timeout time.Duration) {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	go func() {
		if p.wv == nil || p.wv.IsDestroyed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, _ = pg.EvalContext(ctx, code)
	}()
}

func (p *browserPage) drainDialogs(ctx context.Context) []DialogRecord {
	pg := p.wv.Page()
	if pg == nil {
		return nil
	}
	val, err := pg.EvalContext(ctx, "window.__plumeDrainDialogs ? window.__plumeDrainDialogs() : ''")
	if err != nil {
		return nil
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []DialogRecord
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func (p *browserPage) notifyUI() {
	if p.svc != nil && p.svc.opts.OnBrowserChange != nil {
		p.svc.opts.OnBrowserChange()
	}
}

func (p *browserPage) notifyMetaUI() {
	if p.svc != nil && p.svc.opts.OnBrowserPageMeta != nil {
		p.svc.opts.OnBrowserPageMeta(p.binding.SessionID, p.binding.ResourceID)
		return
	}
	p.notifyUI()
}

func (p *browserPage) applyTitleUpdate(rawTitle string) bool {
	trimmed := strings.TrimSpace(rawTitle)
	if trimmed == "" {
		return false
	}
	changed := false
	p.updateState(func(s *browserPageState) {
		if s.lastTitle != trimmed {
			s.lastTitle = trimmed
			changed = true
		}
	})
	if !changed {
		return false
	}
	p.notifyMetaUI()
	return true
}
