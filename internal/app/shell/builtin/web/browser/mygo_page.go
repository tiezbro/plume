// mygo_page.go 实现单页 WebView 句柄 mygoPage：权限全拒、window.open 分流（后台标签 vs 挂主窗真弹窗）、
// 15s 崩溃自动重载 1 次、Windows 安全打开 DevTools、元素检查、DOM 快照、动作执行与截图。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/shell/builtin/web/capture"
	domain "plume/internal/plugin/builtin/web/browser"
)

const crashAutoReloadWindow = 15 * time.Second

type mygoPage struct {
	driver          *MyGoDriver
	tabID           string
	wv              *mygo.WebView
	st              atomic.Pointer[mygoPageState]
	mounted         atomic.Bool
	offscreenMount  atomic.Bool
	closed          atomic.Bool
	audible         atomic.Bool
	userMuted       atomic.Bool
	hiddenMuted     atomic.Bool
	lockPushPending atomic.Pointer[string]
	lockPushBusy    atomic.Bool
	metaSyncGen     atomic.Uint64
	captureGate     capture.Gate
	captureFn       func() ([]byte, error)
	zoomApplyFn     func(float64)
	offs            []func()
}

func (p *mygoPage) wireEvents() {
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	// 所有 Web 权限一律拒绝（摄像头、麦克风、定位、通知等）。
	pg.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })

	// window.open 分流：无尺寸或 target=_blank 开后台标签；带尺寸开挂于主窗的受控真弹窗（Untrusted:true + 全拒权限 + 导航拦截）。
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
					p.notifyUI()
				} else if reason != "" {
					p.notifyUI()
				}
				return
			}
		}),
		pg.OnDidNavigate(func(u string) {
			back, fwd := pg.CanGoBack(), pg.CanGoForward()
			urlChanged := false
			favCleared := false
			nextOrigin := pageOriginKey(u)
			p.metaSyncGen.Add(1)
			p.updateState(func(s *mygoPageState) {
				if !strings.HasPrefix(u, domain.LocalScheme+"://") && u != "" && s.lastURL != u {
					s.lastURL = u
					urlChanged = true
				}
				if nextOrigin != "" && s.faviconOrigin != "" && s.faviconOrigin != nextOrigin {
					s.favicon = nil
					s.faviconOrigin = ""
					favCleared = true
				}
				s.agentModeSynced = false
				s.crashed = false
				s.loadError = ""
				s.loadErrorURL = ""
				s.canGoBack = back
				s.canGoForward = fwd
			})
			if urlChanged || favCleared {
				p.notifyMetaUI()
				return
			}
			p.notifyUI()
		}),
		pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			if e == nil {
				return
			}
			p.applyTitleUpdate(e.Title)
		}),
		pg.OnAudibleChanged(func(a bool) {
			if p.audible.Swap(a) != a {
				p.notifyUI()
			}
		}),
		pg.OnDidFinishLoad(func() {
			done := false
			p.syncNavFlagsFromPage(pg, &done)
			st := p.loadState()
			// 新文档加载完成后自动重放 Agent 模式与锁定遮罩，避免跨页跳转期间漏锁或虚拟光标消失。
			if st.agentMode {
				p.evalAsyncWithTimeout("window.__plumeBrowserSetMode && window.__plumeBrowserSetMode(true)", 1500*time.Millisecond)
				p.updateState(func(s *mygoPageState) { s.agentModeSynced = true })
			}
			if st.lockState.Locked {
				p.pushLockOverlayAsync(st.lockState)
			}
			// 跨站导航后部分内核会复位页面缩放，加载完成时强制重放当前有效 Fit-to-Panel 缩放倍率与悬浮滚动条规格。
			p.applyEffectiveZoom(true, true)
			p.pushScrollChromeAsync(true)
			p.schedulePageMetaAndFaviconSync()
			p.notifyUI()
		}),
		pg.OnDidFailLoad(func(loadErr *mygo.LoadError) {
			done := false
			p.syncNavFlagsFromPage(pg, &done)
			p.recordLoadFailure(loadErr)
			p.notifyUI()
		}),
		pg.OnRenderProcessGone(func(_ string) {
			now := time.Now()
			var canAutoReload bool
			p.updateState(func(s *mygoPageState) {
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

func (p *mygoPage) WebView() *mygo.WebView { return p.wv }

func (p *mygoPage) IsCrashed() bool {
	return p.loadState().crashed
}

func (p *mygoPage) RecoverCrash() {
	p.updateState(func(s *mygoPageState) {
		s.crashed = false
		s.loading = true
	})
	if pg := p.wv.Page(); pg != nil {
		pg.Reload()
	}
	p.notifyUI()
}

func (p *mygoPage) ToggleDevTools() {
	pg := p.wv.Page()
	if pg == nil {
		return
	}
	// Windows WebView2 仅支持打开开发者工具，避免误调空关。
	if runtime.GOOS == "windows" {
		pg.OpenDevTools()
		return
	}
	pg.ToggleDevTools()
}

func (p *mygoPage) SetInspectMode(on bool) {
	p.updateState(func(s *mygoPageState) {
		s.inspectOn = on
	})
	p.evalAsyncWithTimeout(fmt.Sprintf("window.__plumeSetInspect && window.__plumeSetInspect(%t)", on), 2*time.Second)
}

func (p *mygoPage) PopInspectCapture(ctx context.Context) (*InspectCapture, bool) {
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
	p.updateState(func(s *mygoPageState) {
		s.inspectOn = false
	})
	return &capData, true
}

func (p *mygoPage) popBlockedNavigation() string {
	var reason string
	p.updateState(func(s *mygoPageState) {
		reason = s.lastBlockedNav
		s.lastBlockedNav = ""
	})
	return reason
}

func (p *mygoPage) Load(_ context.Context, target domain.ResolvedTarget) error {
	pg := p.wv.Page()
	if pg == nil {
		return domain.ErrDriverUnavailable
	}
	var (
		oldTok  string
		polOpts domain.PolicyOptions
	)
	curSID := p.SessionID()
	if p.driver != nil {
		polOpts = p.driver.policyOptionsFor(curSID, target.AllowedRoots)
	}
	p.updateState(func(s *mygoPageState) {
		oldTok = s.localToken
		s.localToken = ""
		s.lastURL = target.URL
		s.lastBlockedNav = ""
		s.crashed = false
		if p.driver == nil {
			polOpts = s.policyOpts
			polOpts.ExtraRoots = append([]string(nil), target.AllowedRoots...)
		}
		s.policyOpts = polOpts
	})
	if oldTok != "" {
		RevokeLocalHTMLToken(oldTok)
	}
	navURL := target.URL
	if target.Kind == domain.TargetLocalHTML && target.LocalPath != "" {
		tok, localURL := RegisterLocalHTMLForPage(target.LocalPath, curSID, p.tabID, pg, polOpts)
		if tok == "" || localURL == "" {
			return domain.ErrInvalidLocalHTML
		}
		p.updateState(func(s *mygoPageState) {
			s.localToken = tok
		})
		navURL = localURL
	}
	p.updateState(func(s *mygoPageState) {
		s.loading = true
	})
	if err := pg.LoadURL(navURL); err != nil {
		p.updateState(func(s *mygoPageState) {
			s.loading = false
		})
		return err
	}
	return nil
}

func (p *mygoPage) URL() string {
	// 优先读取由 OnDidNavigate 实时维护的无锁原子缓存，避免 UI 帧与多 Agent 采样高频跨原生桥读取 pg.URL()。
	if u := p.loadState().lastURL; u != "" {
		return u
	}
	if p.wv != nil {
		if pg := p.wv.Page(); pg != nil {
			if cur := pg.URL(); cur != "" && !strings.HasPrefix(cur, domain.LocalScheme+"://") {
				return cur
			}
		}
	}
	return ""
}

func (p *mygoPage) SessionID() string { return p.loadState().sessionID }
func (p *mygoPage) TabID() string     { return p.tabID }

// SetSessionID 在草稿会话转正时原子更新页面句柄归属会话，保证后续导航、元信息回调与白名单校验全部路由到新正式会话。
func (p *mygoPage) SetSessionID(sessionID string) {
	if p == nil {
		return
	}
	next := strings.TrimSpace(sessionID)
	p.updateState(func(s *mygoPageState) {
		s.sessionID = next
	})
}

func (p *mygoPage) IsClosed() bool {
	return p == nil || p.closed.Load() || (p.wv != nil && p.wv.IsDestroyed())
}

func (p *mygoPage) ReloadForPopupWriteback() { p.ReloadNonBlocking() }

func (p *mygoPage) ApplyPopupWriteback(res domain.PopupLoginResult) {
	if p == nil {
		return
	}
	cp := res
	p.updateState(func(s *mygoPageState) {
		s.lastPopupLogin = &cp
		if u := strings.TrimSpace(res.OpenerURL); u != "" && !strings.HasPrefix(u, domain.LocalScheme+"://") {
			s.lastURL = u
		}
		if title := strings.TrimSpace(res.OpenerTitle); title != "" {
			s.lastTitle = title
		}
	})
	p.notifyMetaUI()
}

func (p *mygoPage) Title() string      { return p.loadState().lastTitle }
func (p *mygoPage) IsLoading() bool    { return p.loadState().loading }
func (p *mygoPage) CanGoBack() bool    { return p.loadState().canGoBack }
func (p *mygoPage) CanGoForward() bool { return p.loadState().canGoForward }

func (p *mygoPage) SetAgentMode(agentActive bool) {
	prev := p.loadState()
	if prev.agentMode == agentActive && prev.agentModeSynced {
		return
	}
	p.updateState(func(s *mygoPageState) {
		s.agentMode = agentActive
	})
	if p.wv != nil {
		if pg := p.wv.Page(); pg != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			if _, err := pg.EvalContext(ctx, fmt.Sprintf("window.__plumeBrowserSetMode && window.__plumeBrowserSetMode(%t)", agentActive)); err == nil {
				p.updateState(func(s *mygoPageState) {
					if s.agentMode == agentActive {
						s.agentModeSynced = true
					}
				})
			}
		}
	}
}

// SyncAgentLock 实现 domain.AgentLockSyncPage，把会话级锁定态与当前动作提示异步推送至页面 Shadow DOM 遮罩。
func (p *mygoPage) SyncAgentLock(st domain.AgentLockState) {
	if p == nil {
		return
	}
	p.updateState(func(s *mygoPageState) {
		s.lockState = st
	})
	p.pushLockOverlayAsync(st)
}

func (p *mygoPage) pushLockOverlayAsync(st domain.AgentLockState) {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return
	}
	raw, err := json.Marshal(struct {
		Locked      bool   `json:"locked"`
		Phase       string `json:"phase,omitempty"`
		AgentLabel  string `json:"agentLabel,omitempty"`
		ColorIndex  int    `json:"colorIndex,omitempty"`
		ActionLabel string `json:"actionLabel,omitempty"`
		StepIndex   int    `json:"stepIndex,omitempty"`
		StepTotal   int    `json:"stepTotal,omitempty"`
		ActiveCount int    `json:"activeCount,omitempty"`
		QueuedCount int    `json:"queuedCount,omitempty"`
	}{
		Locked:      st.Locked,
		Phase:       st.Phase,
		AgentLabel:  st.AgentLabel,
		ColorIndex:  st.ColorIndex,
		ActionLabel: st.ActionLabel,
		StepIndex:   st.StepIndex,
		StepTotal:   st.StepTotal,
		ActiveCount: st.ActiveCount,
		QueuedCount: st.QueuedCount,
	})
	if err != nil {
		return
	}
	code := "window.__plumeBrowserSetLock && window.__plumeBrowserSetLock(" + string(raw) + ")"
	p.lockPushPending.Store(&code)
	p.pumpLockPush()
}

// pumpLockPush 以纯无锁 latest-wins 单通道泵向 WebView 推送锁态，防止多 Agent 高频更新堆积后台协程与 IPC 队列。
func (p *mygoPage) pumpLockPush() {
	if !p.lockPushBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer p.lockPushBusy.Store(false)
		for {
			if p.IsClosed() {
				p.lockPushPending.Store(nil)
				return
			}
			next := p.lockPushPending.Swap(nil)
			if next == nil {
				return
			}
			pg := p.wv.Page()
			if pg == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			_, _ = pg.EvalContext(ctx, *next)
			cancel()
			if p.lockPushPending.Load() == nil {
				return
			}
		}
	}()
}

// ProbeStable 实现 domain.QuickProbePage，通过无回流轻探针判断页面稳定，大幅降低多 Agent 并发加载时的 CPU 与回流开销。
func (p *mygoPage) ProbeStable(ctx context.Context) (domain.QuickProbe, bool) {
	if p == nil || p.wv == nil || p.wv.IsDestroyed() {
		return domain.QuickProbe{}, false
	}
	pg := p.wv.Page()
	if pg == nil {
		return domain.QuickProbe{}, false
	}
	val, err := pg.EvalContext(ctx, "window.__plumeProbeStable ? window.__plumeProbeStable() : ''")
	if err != nil {
		return domain.QuickProbe{}, false
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return domain.QuickProbe{}, false
	}
	var out domain.QuickProbe
	if json.Unmarshal([]byte(raw), &out) != nil {
		return domain.QuickProbe{}, false
	}
	if strings.HasPrefix(out.URL, domain.LocalScheme+"://") {
		out.URL = p.URL()
	}
	return out, true
}

func (p *mygoPage) ReadSnapshot(ctx context.Context, req domain.PageReadRequest) (domain.PageSnapshot, error) {
	pg := p.wv.Page()
	if pg == nil {
		return domain.PageSnapshot{}, domain.ErrDriverUnavailable
	}
	selJSON, _ := json.Marshal(req.Selector)
	code := fmt.Sprintf("window.__plumeReadSnapshot ? window.__plumeReadSnapshot(%s, %d, %d) : ''", string(selJSON), req.Offset, req.MaxChars)
	val, err := pg.EvalContext(ctx, code)
	if err != nil {
		return domain.PageSnapshot{}, err
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		// preload 尚未就绪或页面仍处于初始空文档时，不回填占位域名标题，避免 WaitStable 提前误判稳定。
		return domain.PageSnapshot{URL: p.URL()}, nil
	}
	var parsed struct {
		domain.PageSnapshot
		WallSignals domain.WallSignals `json:"wallSignals"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return domain.PageSnapshot{}, err
	}
	snap := parsed.PageSnapshot
	snap.WallSignals = parsed.WallSignals
	if strings.HasPrefix(snap.URL, domain.LocalScheme+"://") {
		snap.URL = p.URL()
	}
	return snap, nil
}

func (p *mygoPage) Act(ctx context.Context, req domain.ActRequest) (domain.ActOutcome, error) {
	pg := p.wv.Page()
	if pg == nil {
		return domain.ActOutcome{}, domain.ErrDriverUnavailable
	}
	switch req.Action {
	case "back":
		if pg.CanGoBack() {
			p.updateState(func(s *mygoPageState) { s.loading = true })
		}
		pg.GoBack()
		return domain.ActOutcome{OK: true, Message: "navigated back", Dialogs: p.drainDialogs(ctx)}, nil
	case "forward":
		if pg.CanGoForward() {
			p.updateState(func(s *mygoPageState) { s.loading = true })
		}
		pg.GoForward()
		return domain.ActOutcome{OK: true, Message: "navigated forward", Dialogs: p.drainDialogs(ctx)}, nil
	case "reload":
		p.updateState(func(s *mygoPageState) { s.loading = true })
		pg.Reload()
		return domain.ActOutcome{OK: true, Message: "reloaded", Dialogs: p.drainDialogs(ctx)}, nil
	case "wait":
		d := time.Duration(req.WaitMs) * time.Millisecond
		if d <= 0 {
			d = 300 * time.Millisecond
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return domain.ActOutcome{}, ctx.Err()
		case <-t.C:
			return domain.ActOutcome{OK: true, Message: "waited", Dialogs: p.drainDialogs(ctx)}, nil
		}
	}
	argJSON, _ := json.Marshal(req)
	val, err := pg.EvalContext(ctx, "window.__plumeAct ? window.__plumeAct("+string(argJSON)+") : ''")
	if err != nil {
		return domain.ActOutcome{}, err
	}
	raw, _ := val.(string)
	if strings.TrimSpace(raw) == "" {
		return domain.ActOutcome{OK: false, Message: "preload bridge unavailable"}, nil
	}
	var out domain.ActOutcome
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return domain.ActOutcome{}, err
	}
	if blocked := p.popBlockedNavigation(); blocked != "" {
		return domain.ActOutcome{OK: false, Message: blocked}, nil
	}
	return out, nil
}

const (
	emptyScreenshotMaxRetries = 4
	emptyScreenshotRetryStep  = 120 * time.Millisecond
)

func (p *mygoPage) Screenshot(ctx context.Context) (domain.ScreenshotResult, error) {
	captureFn := p.captureFn
	if captureFn == nil {
		if p.wv == nil || p.wv.IsDestroyed() {
			return domain.ScreenshotResult{}, errors.New("browser: webview destroyed")
		}
		captureFn = p.wv.CapturePage
	}
	timeout, hiddenWin := p.screenshotTimeout(runtime.GOOS)
	var raw []byte
	var err error
	for attempt := 0; attempt <= emptyScreenshotMaxRetries; attempt++ {
		raw, err = p.captureGate.Run(ctx, timeout, captureFn)
		if err != nil {
			if hiddenWin && (errors.Is(err, capture.ErrCaptureTimeout) || errors.Is(err, capture.ErrCaptureBusy)) {
				return domain.ScreenshotResult{}, errors.New("browser screenshot timed out: tab is currently hidden or unmounted on Windows; switch to this tab or use browser_read to inspect page text")
			}
			return domain.ScreenshotResult{}, err
		}
		if len(raw) > 0 {
			break
		}
		if attempt == emptyScreenshotMaxRetries {
			return domain.ScreenshotResult{}, errors.New("browser screenshot returned empty image (0 bytes): target tab surface has not finished painting")
		}
		// 后台新开标签首帧尚未完成 PlaceWebViews 挂载时，唤醒一帧面板布局并短暂退避重试，绝不静默返回 0 字节。
		p.notifyUI()
		ticker := time.NewTicker(emptyScreenshotRetryStep)
		select {
		case <-ctx.Done():
			ticker.Stop()
			return domain.ScreenshotResult{}, ctx.Err()
		case <-ticker.C:
			ticker.Stop()
		}
	}
	w, h := 0, 0
	if cfg, cErr := png.DecodeConfig(bytes.NewReader(raw)); cErr == nil {
		w, h = cfg.Width, cfg.Height
	}
	return domain.ScreenshotResult{PNG: raw, Width: w, Height: h, URL: p.URL(), Title: p.Title()}, nil
}

func (p *mygoPage) Close() {
	p.closed.Store(true)
	p.metaSyncGen.Add(1)
	var tok string
	p.updateState(func(s *mygoPageState) {
		tok = s.localToken
		s.localToken = ""
		s.loading = false
	})
	if tok != "" {
		RevokeLocalHTMLToken(tok)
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
}
