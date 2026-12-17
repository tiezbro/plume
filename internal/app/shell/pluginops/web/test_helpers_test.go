// test_helpers_test.go 提供脱离完整 *shell.app 的零锁无头测试驱动、假面板控制器与最小运行时夹具，
// 供 web 包全部独立单测（T011、U020、A017、A018 及生命周期回归）复用。
package web

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
)

func mustTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: 36, G: 120, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

type fakePreviewPage struct {
	binding   deskweb.PageBinding
	pg        *mygo.Page
	pngBytes  []byte
	gate      deskweb.CaptureGate
	destroyed atomic.Bool
	curURL    atomic.Pointer[string]
	evalCount atomic.Int32
}

func (p *fakePreviewPage) WebView() *mygo.WebView                  { return nil }
func (p *fakePreviewPage) Page() *mygo.Page                        { return p.pg }
func (p *fakePreviewPage) SessionKind() deskweb.WebViewSessionKind { return deskweb.SessionEphemeral }
func (p *fakePreviewPage) Untrusted() bool                         { return true }
func (p *fakePreviewPage) DevToolsMode() mygo.DevTools             { return mygo.DevToolsDisabled }
func (p *fakePreviewPage) PreloadAllFrames() bool                  { return false }
func (p *fakePreviewPage) CaptureGate() *deskweb.CaptureGate       { return &p.gate }
func (p *fakePreviewPage) IsDestroyed() bool                       { return p.destroyed.Load() }
func (p *fakePreviewPage) Destroy()                                { p.destroyed.Store(true) }

func (p *fakePreviewPage) LoadURL(rawURL string) error {
	cp := rawURL
	p.curURL.Store(&cp)
	return nil
}

func (p *fakePreviewPage) EvalContext(_ context.Context, code string) (any, error) {
	p.evalCount.Add(1)
	if strings.Contains(code, "__plumeMeasure") {
		return `{"width":640,"height":360,"exceptions":[],"consoleErrors":[]}`, nil
	}
	if strings.Contains(code, "scrollHeight") {
		return `{"width":640,"height":360,"viewportHeight":360}`, nil
	}
	return "ok", nil
}

func (p *fakePreviewPage) CapturePage() ([]byte, error) {
	return bytes.Clone(p.pngBytes), nil
}

type fakeBrowserPage struct {
	drv           *fakeWebDriver
	binding       deskweb.PageBinding
	urlVal        atomic.Pointer[string]
	titleVal      atomic.Pointer[string]
	closed        atomic.Bool
	crashed       atomic.Bool
	recoverCount  atomic.Int32
	inspectOn     atomic.Bool
	devToolsCount atomic.Int32
	stopCount     atomic.Int32
	vp            atomic.Pointer[deskweb.ViewportSpec]
	popHook       func(context.Context) (*deskweb.InspectCapture, bool)
}

func (p *fakeBrowserPage) Load(_ context.Context, target deskweb.ResolvedTarget) error {
	nextURL := target.URL
	if redir := p.drv.redirectFor(nextURL); redir != "" {
		nextURL = redir
	}
	p.urlVal.Store(&nextURL)
	title := p.drv.titleFor(nextURL)
	p.titleVal.Store(&title)
	return nil
}

func (p *fakeBrowserPage) URL() string {
	if s := p.urlVal.Load(); s != nil {
		return *s
	}
	return ""
}

func (p *fakeBrowserPage) Title() string {
	if s := p.titleVal.Load(); s != nil {
		return *s
	}
	return ""
}

func (p *fakeBrowserPage) SetTitle(title string) { p.titleVal.Store(&title) }
func (p *fakeBrowserPage) IsLoading() bool       { return false }
func (p *fakeBrowserPage) CanGoBack() bool       { return false }
func (p *fakeBrowserPage) CanGoForward() bool    { return false }
func (p *fakeBrowserPage) SetAgentMode(bool)     {}
func (p *fakeBrowserPage) Close()                { p.closed.Store(true) }
func (p *fakeBrowserPage) IsCrashed() bool       { return p.crashed.Load() }
func (p *fakeBrowserPage) RecoverCrash() {
	p.crashed.Store(false)
	p.recoverCount.Add(1)
}
func (p *fakeBrowserPage) ToggleDevTools()        { p.devToolsCount.Add(1) }
func (p *fakeBrowserPage) StopLoading()           { p.stopCount.Add(1) }
func (p *fakeBrowserPage) SetInspectMode(on bool) { p.inspectOn.Store(on) }
func (p *fakeBrowserPage) PopInspectCapture(ctx context.Context) (*deskweb.InspectCapture, bool) {
	if p.popHook != nil {
		return p.popHook(ctx)
	}
	return nil, false
}

func (p *fakeBrowserPage) ReadSnapshot(_ context.Context, _ deskweb.PageReadRequest) (deskweb.PageSnapshot, error) {
	if p.crashed.Load() {
		return deskweb.PageSnapshot{}, deskweb.ErrDriverUnavailable
	}
	u := p.URL()
	t := p.Title()
	vp := deskweb.ViewportSpec{Width: 1280, Height: 800}
	if cur := p.vp.Load(); cur != nil {
		vp = *cur
	}
	body := p.drv.bodyFor(u)
	return deskweb.PageSnapshot{
		ViewportWidth:  vp.Width,
		ViewportHeight: vp.Height,
		URL:            u,
		Title:          t,
		Text:           body,
		TotalChars:     len(body),
	}, nil
}

func (p *fakeBrowserPage) Act(_ context.Context, req deskweb.ActRequest) (deskweb.ActOutcome, error) {
	if req.Action == "click" {
		if dest := p.drv.clickNavFor(req.Selector); dest != "" {
			p.urlVal.Store(&dest)
			title := p.drv.titleFor(dest)
			p.titleVal.Store(&title)
			return deskweb.ActOutcome{OK: true, MayNavigate: true, TargetText: "nav"}, nil
		}
	}
	return deskweb.ActOutcome{OK: true}, nil
}

func (p *fakeBrowserPage) SetViewport(_ context.Context, vp deskweb.ViewportSpec) error {
	norm := deskweb.NormalizeViewport(vp)
	p.vp.Store(&norm)
	return nil
}

func (p *fakeBrowserPage) Screenshot(_ context.Context) (deskweb.ScreenshotResult, error) {
	return deskweb.ScreenshotResult{
		PNG:    bytes.Clone(p.drv.pngBytes),
		Width:  8,
		Height: 8,
		URL:    p.URL(),
		Title:  p.Title(),
	}, nil
}

type fakeWebDriver struct {
	pngBytes  []byte
	redirects sync.Map // string -> string
	clickNav  sync.Map // string -> string
	titles    sync.Map // string -> string
	bodies    sync.Map // string -> string
	previews  sync.Map // snapshotID -> *fakePreviewPage
	lastPage  atomic.Pointer[fakeBrowserPage]
	popHook   atomic.Pointer[func(context.Context) (*deskweb.InspectCapture, bool)]
}

func newFakeWebDriver(t *testing.T) *fakeWebDriver {
	t.Helper()
	return &fakeWebDriver{pngBytes: mustTestPNG(t, 8, 8)}
}

func (d *fakeWebDriver) setPage(rawURL, title, body string) {
	d.titles.Store(rawURL, title)
	d.bodies.Store(rawURL, body)
}

func (d *fakeWebDriver) setRedirect(fromURL, toURL string)  { d.redirects.Store(fromURL, toURL) }
func (d *fakeWebDriver) setClickNav(selector, toURL string) { d.clickNav.Store(selector, toURL) }

func (d *fakeWebDriver) redirectFor(u string) string {
	v, _ := d.redirects.Load(u)
	s, _ := v.(string)
	return s
}

func (d *fakeWebDriver) clickNavFor(sel string) string {
	v, _ := d.clickNav.Load(sel)
	s, _ := v.(string)
	return s
}

func (d *fakeWebDriver) titleFor(u string) string {
	if v, ok := d.titles.Load(u); ok {
		if s, _ := v.(string); s != "" {
			return s
		}
	}
	return u
}

func (d *fakeWebDriver) bodyFor(u string) string {
	if v, ok := d.bodies.Load(u); ok {
		if s, _ := v.(string); s != "" {
			return s
		}
	}
	return "BODY:" + u
}

func (d *fakeWebDriver) latestPreviewPage(snapID string) *fakePreviewPage {
	v, ok := d.previews.Load(snapID)
	if !ok {
		return nil
	}
	fp, _ := v.(*fakePreviewPage)
	return fp
}

func (d *fakeWebDriver) NewPreviewPage(_ context.Context, req deskweb.PageCreateRequest) (deskweb.PageHandle, error) {
	if req.Factory != nil {
		_, _ = req.Factory(mygo.WebViewOptions{})
	}
	fp := &fakePreviewPage{
		binding:  req.Binding,
		pg:       new(mygo.Page),
		pngBytes: d.pngBytes,
	}
	u := req.URL
	fp.curURL.Store(&u)
	if req.OnBeforeLoad != nil {
		if err := req.OnBeforeLoad(fp.pg); err != nil {
			return nil, err
		}
	}
	if !req.IsCheck {
		d.previews.Store(req.Binding.ResourceID, fp)
	}
	if req.OnFinishLoad != nil {
		select {
		case req.OnFinishLoad <- struct{}{}:
		default:
		}
	}
	return fp, nil
}

func (d *fakeWebDriver) NewBrowserPage(ctx context.Context, req deskweb.BrowserPageCreateRequest) (deskweb.BrowserPageHandle, error) {
	if req.Factory != nil {
		_, _ = req.Factory(mygo.WebViewOptions{})
	}
	bp := &fakeBrowserPage{drv: d, binding: req.Binding}
	if hookPtr := d.popHook.Load(); hookPtr != nil {
		bp.popHook = *hookPtr
	}
	if err := bp.Load(ctx, req.Target); err != nil {
		return nil, err
	}
	d.lastPage.Store(bp)
	return bp, nil
}

func (d *fakeWebDriver) BrowserSession() *mygo.Session         { return nil }
func (d *fakeWebDriver) SetCookie(deskweb.SyncCookie) error    { return nil }
func (d *fakeWebDriver) DeleteCookie(deskweb.SyncCookie) error { return nil }
func (d *fakeWebDriver) ClearSiteData() error                  { return nil }
func (d *fakeWebDriver) Close()                                {}

type fakePanelController struct {
	open         bool
	activeTab    statewf.PanelTabRef
	hasActive    bool
	tabs         map[int]statewf.PanelTabRef
	popouts      map[int]bool
	adoptedTo    []string
	closedTabs   []int
	popoutWinID  string
	popoutWVFunc func(mygo.WebViewOptions) *mygo.WebView
}

func newFakePanelController() *fakePanelController {
	return &fakePanelController{
		tabs:    map[int]statewf.PanelTabRef{},
		popouts: map[int]bool{},
	}
}

func (f *fakePanelController) addTab(ref statewf.PanelTabRef, popout bool) {
	f.tabs[ref.ID] = ref
	if popout {
		f.popouts[ref.ID] = true
	}
}

func (f *fakePanelController) TabByID(tabID int) (statewf.PanelTabRef, bool) {
	ref, ok := f.tabs[tabID]
	return ref, ok
}

func (f *fakePanelController) MainTabIDsByKind(kind state.PanelTabKind) []int {
	var out []int
	for id, ref := range f.tabs {
		if ref.Kind == string(kind) && !f.popouts[id] {
			out = append(out, id)
		}
	}
	return out
}

func (f *fakePanelController) VisibleTabIDsByKind(kind state.PanelTabKind) []int {
	var out []int
	for id, ref := range f.tabs {
		if ref.Kind == string(kind) && (f.open || f.popouts[id]) {
			out = append(out, id)
		}
	}
	return out
}

func (f *fakePanelController) HasPopoutTab(tabID int) bool { return f.popouts[tabID] }
func (f *fakePanelController) ActiveTab() (statewf.PanelTabRef, bool) {
	return f.activeTab, f.hasActive
}
func (f *fakePanelController) IsPanelOpen() bool { return f.open }

func (f *fakePanelController) Close(tabID int, _ bool) bool {
	if _, ok := f.tabs[tabID]; !ok {
		return false
	}
	delete(f.tabs, tabID)
	delete(f.popouts, tabID)
	f.closedTabs = append(f.closedTabs, tabID)
	return true
}

func (f *fakePanelController) AdoptDraft(newSessionID string) {
	f.adoptedTo = append(f.adoptedTo, newSessionID)
	for id, ref := range f.tabs {
		if strings.TrimSpace(ref.Owner.SessionID) == "" {
			ref.Owner.SessionID = newSessionID
			f.tabs[id] = ref
		}
	}
}

func (f *fakePanelController) ResolveWebViewTarget(
	tabID int,
	_ func(mygo.WebViewOptions) (*mygo.WebView, error),
) (bool, string, string, func(mygo.WebViewOptions) *mygo.WebView) {
	if f.popouts[tabID] {
		winID := f.popoutWinID
		if winID == "" {
			winID = "popout-win"
		}
		return true, winID, f.tabs[tabID].Owner.SessionID, f.popoutWVFunc
	}
	return false, state.MainWindowID, f.tabs[tabID].Owner.SessionID, nil
}

func newTestRuntimeWithStore(t *testing.T, withStore bool) (*state.App, *state.Runtime, *session.Store, string) {
	t.Helper()
	dataDir := t.TempDir()
	var store *session.Store
	if withStore {
		var err error
		store, err = session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
		if err != nil {
			t.Fatalf("open test session store: %v", err)
		}
		t.Cleanup(func() { _ = store.Close() })
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	rt := &state.Runtime{
		LifeCtx:    lifeCtx,
		LifeCancel: lifeCancel,
		Data:       &state.DataHub{DataDir: dataDir, Store: store},
	}
	rt.BindDispatch(func(fn func()) {
		if fn != nil {
			fn()
		}
	})
	t.Cleanup(func() { rt.Close(2*time.Second, nil, nil) })
	app := &state.App{
		DataDir: dataDir,
		RT:      rt,
		Views:   map[string]*state.SessionView{},
	}
	return app, rt, store, dataDir
}
