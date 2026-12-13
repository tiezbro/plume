// browser_r2_ui_test.go 覆盖 Round 2 内置浏览器 L3 壳层先红后绿回归测试：
// R2-L2-01(agentMode 下无尺寸 window.open 跨源/私网拦截并记录 lastBlockedNav)、
// R2-L2-06(ExtraRoots 下本地 .html 经 LocalHTMLHandler 返回 200)、
// R2-L4-01(弹出浏览器窗触发 ⌘T / OpenURLInPanel 不向主窗 a.PanelTabs 克隆重复标签)、
// R2-L2-07(WindowID 区分同闭包指针工厂切换) 与 R2-L2-08(1)(pendingPopups 10s TTL 过期清理)。
package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	"plume/internal/core/session"
	domain "plume/internal/plugin/builtin/web/browser"
)

type stubBrowserPopoutWin struct {
	mu          sync.Mutex
	focused     bool
	focusCalls  int
	updateCalls int
}

func (w *stubBrowserPopoutWin) Focus() {
	w.mu.Lock()
	w.focusCalls++
	w.focused = true
	w.mu.Unlock()
}
func (w *stubBrowserPopoutWin) IsFocused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.focused
}
func (w *stubBrowserPopoutWin) Close()              {}
func (w *stubBrowserPopoutWin) SetAlwaysOnTop(bool) {}
func (w *stubBrowserPopoutWin) Update(fn func()) {
	w.mu.Lock()
	w.updateCalls++
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (w *stubBrowserPopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *stubBrowserPopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *stubBrowserPopoutWin) OnClosed(func()) func()                { return func() {} }

func TestR2AgentModeWindowOpenNoSizeEnforcesNavigationGuard(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	p.mgr.ApproveOrigin("sess-ui-1", "https://safe.example.com")

	var bgOpened []string
	var bgMu sync.Mutex
	openedCh := make(chan string, 4)
	drv := NewMyGoDriver(p.app, nil, func(_, rawURL string) {
		bgMu.Lock()
		bgOpened = append(bgOpened, rawURL)
		bgMu.Unlock()
		openedCh <- rawURL
	}, nil)
	drv.SetApprovedOriginChecker(p.mgr.IsOriginApproved)

	mp := newMyGoPage(drv, "sess-ui-1", "", nil, "https://safe.example.com/home", "", domain.PolicyOptions{})
	mp.updateState(func(s *mygoPageState) { s.agentMode = true })

	// 1. Agent 模式下无尺寸 window.open 尝试打开未获批跨源与私网回环 -> 必须拦截并记录 lastBlockedNav，绝不调 onBgOpen。
	for _, badURL := range []string{
		"https://evil-bank.example.com/steal",
		"http://127.0.0.1:8080/internal",
		"http://169.254.169.254/latest/meta-data/",
	} {
		_ = mp.handleWindowOpen(mygo.WindowOpenRequest{URL: badURL})
		blocked := mp.popBlockedNavigation()
		if blocked == "" {
			t.Fatalf("agentMode no-size window.open to %q must be blocked and record lastBlockedNav", badURL)
		}
	}
	bgMu.Lock()
	if len(bgOpened) != 0 {
		t.Fatalf("blocked agentMode window.open must NOT invoke onBgOpen, got %v", bgOpened)
	}
	bgMu.Unlock()

	// 2. 同源无尺寸 window.open 应放行。
	_ = mp.handleWindowOpen(mygo.WindowOpenRequest{URL: "https://safe.example.com/sub"})
	got := <-openedCh
	if got != "https://safe.example.com/sub" {
		t.Fatalf("expected same-origin window.open forwarded, got %q", got)
	}
	if blocked := mp.popBlockedNavigation(); blocked != "" {
		t.Fatalf("allowed same-origin window.open must not set lastBlockedNav, got %q", blocked)
	}
}

func TestR2PopoutBrowserEnsurePanelOpenDoesNotCloneMainPanelTab(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	popWin := &stubBrowserPopoutWin{focused: true}
	popTab := &state.PanelTab{
		Id:    42,
		Kind:  state.PanelTabKind(domain.PanelKind),
		Title: "Browser",
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{{
		Id:             1,
		OwnerSessionID: "sess-ui-1",
		Tab:            popTab,
		Win:            popWin,
	}}
	a.Panels.PanelTabs = nil
	a.Panels.PanelOpen = false

	// 1. 弹出窗激活时触发 ⌘T (startNewBlankTab) -> 严禁向主窗 a.Panels.PanelTabs 克隆新标签，而是聚焦并刷新弹出窗。
	p.startNewBlankTab("sess-ui-1")
	if len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("startNewBlankTab must NOT clone tab into main a.Panels.PanelTabs when popout exists, got %d", len(a.Panels.PanelTabs))
	}
	if a.Panels.PanelOpen {
		t.Fatal("main a.Panels.PanelOpen must remain false when routing to existing popout browser window")
	}

	// 2. 外部链接/OpenURLInPanel 打开网页 -> 同样复用已有弹出窗，更新标题并聚焦刷新，绝不在主窗克隆。
	if err := p.OpenURLInPanel("sess-ui-1", "https://docs.example.com/r2", true); err != nil {
		t.Fatalf("OpenURLInPanel failed: %v", err)
	}
	if len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("OpenURLInPanel must NOT clone tab into main a.Panels.PanelTabs when popout exists, got %d", len(a.Panels.PanelTabs))
	}
	popWin.mu.Lock()
	fCalls, uCalls := popWin.focusCalls, popWin.updateCalls
	popWin.mu.Unlock()
	if fCalls < 2 || uCalls < 2 {
		t.Fatalf("expected popout window focused & updated, focus=%d update=%d", fCalls, uCalls)
	}
	if popTab.Title == "" || popTab.Title == "Browser" {
		t.Fatalf("expected popout tab title updated to active page title, got %q", popTab.Title)
	}
}

func TestR2ExtraRootsLocalHTMLHandlerReturns200(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	tmp := t.TempDir()
	cwd := filepath.Join(tmp, "cwd")
	extra := filepath.Join(tmp, "extra")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{cwd, extra, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	extraHTML := filepath.Join(extra, "guide.html")
	if err := os.WriteFile(extraHTML, []byte("<h1>extra-root-ok</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideHTML := filepath.Join(outside, "nope.html")
	if err := os.WriteFile(outsideHTML, []byte("<h1>outside</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{{ID: "sess-ui-1", CWD: cwd}}

	// 1. 领域层 ResolveTarget 在 CWD + ExtraRoots 下解析目标，保存规范化 AllowedRoots。
	target, err := domain.ResolveTarget(extraHTML, domain.PolicyOptions{
		CWD:        cwd,
		DataDir:    a.DataDir,
		ExtraRoots: []string{extra},
	})
	if err != nil {
		t.Fatalf("ResolveTarget for ExtraRoots HTML failed: %v", err)
	}

	// 2. MyGoDriver 透传 target.AllowedRoots -> PolicyOptions.ExtraRoots 并注册 plume-local 令牌。
	polOpts := p.driver.policyOptionsFor("sess-ui-1", target.AllowedRoots)
	pg := new(mygo.Page)
	tok, localURL := RegisterLocalHTMLForPage(target.LocalPath, "sess-ui-1", "tab-extra", pg, polOpts)
	t.Cleanup(func() { RevokeLocalHTMLToken(tok) })
	if tok == "" || localURL == "" {
		t.Fatal("RegisterLocalHTMLForPage returned empty token/url")
	}

	origCaller := callerPageFn
	t.Cleanup(func() { callerPageFn = origCaller })
	callerPageFn = func(context.Context) *mygo.Page { return pg }

	// 3. LocalHTMLHandler 必须返回 200 并返回磁盘内容，而非 403。
	rec := httptest.NewRecorder()
	LocalHTMLHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, localURL, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "extra-root-ok") {
		t.Fatalf("expected 200 OK for ExtraRoots local HTML, got code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 4. 不在 CWD 与 AllowedRoots 内的文件即使被强行注册也仍应被 ValidateLocalHTMLReopen 拒绝返回 403。
	tokOut, urlOut := RegisterLocalHTMLForPage(outsideHTML, "sess-ui-1", "tab-out", pg, polOpts)
	t.Cleanup(func() { RevokeLocalHTMLToken(tokOut) })
	recOut := httptest.NewRecorder()
	LocalHTMLHandler().ServeHTTP(recOut, httptest.NewRequest(http.MethodGet, urlOut, nil))
	if recOut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outside HTML, got %d", recOut.Code)
	}
}

func makeSharedClosureWebViewFactory(tag string) func(mygo.WebViewOptions) *mygo.WebView {
	// 两次调用返回相同函数体代码指针、不同闭包环境的工厂函数，专门复现 reflect.ValueOf(fn).Pointer() 碰撞。
	return func(mygo.WebViewOptions) *mygo.WebView {
		_ = tag
		return nil
	}
}

func TestR2WindowIDFactorySwitchAndPendingPopupsTTL(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	drv := p.driver

	// 1. R2-L2-07: 同闭包代码指针、同 Popout=true，但 WindowID 变化 -> 必须判定工厂切换！
	f1 := makeSharedClosureWebViewFactory("pop-1")
	f2 := makeSharedClosureWebViewFactory("pop-2")
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-1", f1); changed {
		t.Fatal("first BindSessionFactory should report changed=false")
	}
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-1", f2); changed {
		t.Fatal("same WindowID must NOT trigger spurious factory rebuild")
	}
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-2", f2); !changed {
		t.Fatal("different WindowID with same closure code pointer MUST trigger factory switch")
	}

	// 2. R2-L2-08(1): pendingPopups 10s TTL 自动清理过期挂起记录，防系统取消建窗时永久泄漏。
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	now := base
	drv.nowFn = func() time.Time { return now }

	drv.markPendingPopup(nil, "")
	now = base.Add(9 * time.Second)
	if _, ok := drv.consumePendingPopup(); !ok {
		t.Fatal("pending popup within 10s TTL should be consumed")
	}
	if _, ok := drv.consumePendingPopup(); ok {
		t.Fatal("pending popup queue should be empty after consuming the single entry")
	}

	// 模拟系统取消建窗：挂起一条记录但 11s 内无窗口创建 -> 过期后自动清理，绝不误伤后续普通窗口。
	drv.markPendingPopup(nil, "")
	now = base.Add(20 * time.Second)
	if _, ok := drv.consumePendingPopup(); ok {
		t.Fatal("expired pending popup (>10s TTL) must be pruned and NOT consumed by later normal window")
	}
}
