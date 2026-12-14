package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func makeTestPNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type fakePreviewPageHandle struct {
	pg               *mygo.Page
	sessionKind      WebViewSessionKind
	untrusted        bool
	devTools         mygo.DevTools
	preloadAllFrames bool
	destroyed        atomic.Bool
	loadedURLs       []string
	posterPNG        []byte
	captureGate      CaptureGate
	captureFn        func() ([]byte, error)
	evalFn           func(code string) (any, error)
}

func (f *fakePreviewPageHandle) WebView() *mygo.WebView          { return nil }
func (f *fakePreviewPageHandle) Page() *mygo.Page                { return f.pg }
func (f *fakePreviewPageHandle) SessionKind() WebViewSessionKind { return f.sessionKind }
func (f *fakePreviewPageHandle) Untrusted() bool                 { return f.untrusted }
func (f *fakePreviewPageHandle) DevToolsMode() mygo.DevTools     { return f.devTools }
func (f *fakePreviewPageHandle) PreloadAllFrames() bool          { return f.preloadAllFrames }
func (f *fakePreviewPageHandle) LoadURL(rawURL string) error {
	f.loadedURLs = append(f.loadedURLs, rawURL)
	return nil
}
func (f *fakePreviewPageHandle) EvalContext(_ context.Context, code string) (any, error) {
	if f.evalFn != nil {
		return f.evalFn(code)
	}
	return "", nil
}
func (f *fakePreviewPageHandle) CapturePage() ([]byte, error) {
	if f.captureFn != nil {
		return f.captureFn()
	}
	if len(f.posterPNG) > 0 {
		return append([]byte(nil), f.posterPNG...), nil
	}
	return makeTestPNG(4, 4, color.RGBA{R: 12, G: 34, B: 56, A: 255}), nil
}
func (f *fakePreviewPageHandle) CaptureGate() *CaptureGate { return &f.captureGate }
func (f *fakePreviewPageHandle) IsDestroyed() bool         { return f.destroyed.Load() }
func (f *fakePreviewPageHandle) Destroy()                  { f.destroyed.Store(true) }

type fakeBrowserPageHandle struct {
	pg          *mygo.Page
	binding     PageBinding
	url         atomic.Pointer[string]
	title       atomic.Pointer[string]
	loading     atomic.Bool
	agentMode   atomic.Bool
	closed      atomic.Bool
	viewport    atomic.Pointer[ViewportSpec]
	snapshotFn  func(req PageReadRequest) (PageSnapshot, error)
	actFn       func(req ActRequest) (ActOutcome, error)
	lockHistory []AgentLockState
	events      []string
	lockMu      sync.Mutex
}

func newFakeBrowserPageHandle(binding PageBinding, rawURL, title string) *fakeBrowserPageHandle {
	h := &fakeBrowserPageHandle{pg: &mygo.Page{}, binding: binding}
	u, t := rawURL, title
	h.url.Store(&u)
	h.title.Store(&t)
	return h
}

func (f *fakeBrowserPageHandle) Load(_ context.Context, target ResolvedTarget) error {
	f.lockMu.Lock()
	f.events = append(f.events, fmt.Sprintf("load:%s:agent=%t", target.URL, f.agentMode.Load()))
	f.lockMu.Unlock()
	u, t := target.URL, target.DisplayLabel
	f.url.Store(&u)
	f.title.Store(&t)
	return nil
}
func (f *fakeBrowserPageHandle) URL() string {
	if p := f.url.Load(); p != nil {
		return *p
	}
	return ""
}
func (f *fakeBrowserPageHandle) Title() string {
	if p := f.title.Load(); p != nil {
		return *p
	}
	return ""
}
func (f *fakeBrowserPageHandle) IsLoading() bool    { return f.loading.Load() }
func (f *fakeBrowserPageHandle) CanGoBack() bool    { return false }
func (f *fakeBrowserPageHandle) CanGoForward() bool { return false }
func (f *fakeBrowserPageHandle) SetAgentMode(agentActive bool) {
	f.agentMode.Store(agentActive)
	f.lockMu.Lock()
	f.events = append(f.events, fmt.Sprintf("setAgentMode:%t", agentActive))
	f.lockMu.Unlock()
}
func (f *fakeBrowserPageHandle) ReadSnapshot(_ context.Context, req PageReadRequest) (PageSnapshot, error) {
	if f.snapshotFn != nil {
		return f.snapshotFn(req)
	}
	return PageSnapshot{URL: f.URL(), Title: f.Title(), Text: "ok", TotalChars: 2}, nil
}
func (f *fakeBrowserPageHandle) Act(_ context.Context, req ActRequest) (ActOutcome, error) {
	if f.actFn != nil {
		return f.actFn(req)
	}
	return ActOutcome{OK: true}, nil
}
func (f *fakeBrowserPageHandle) SetViewport(_ context.Context, vp ViewportSpec) error {
	cp := vp
	f.viewport.Store(&cp)
	return nil
}
func (f *fakeBrowserPageHandle) Screenshot(_ context.Context) (ScreenshotResult, error) {
	return ScreenshotResult{PNG: makeTestPNG(4, 4, color.RGBA{R: 9, G: 9, B: 9, A: 255}), Width: 4, Height: 4, URL: f.URL(), Title: f.Title()}, nil
}
func (f *fakeBrowserPageHandle) Close() { f.closed.Store(true) }

type fakePageDriver struct {
	mu                 sync.Mutex
	previewReqs        []PageCreateRequest
	browserReqs        []BrowserPageCreateRequest
	previewHandles     []*fakePreviewPageHandle
	browserHandles     []*fakeBrowserPageHandle
	protoReadyOnCreate []bool
	boundBeforeLoad    []bool
	onPreviewCreate    func(h *fakePreviewPageHandle, req PageCreateRequest)
	onBrowserCreate    func(ctx context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error)
	cookies            map[string]SyncCookie
}

func newFakePageDriver() *fakePageDriver {
	return &fakePageDriver{cookies: map[string]SyncCookie{}}
}

func (d *fakePageDriver) NewPreviewPage(ctx context.Context, req PageCreateRequest) (PageHandle, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	pg := &mygo.Page{}
	h := &fakePreviewPageHandle{
		pg:               pg,
		sessionKind:      req.SessionKind,
		untrusted:        true,
		devTools:         req.DevTools,
		preloadAllFrames: req.PreloadAllFrames,
	}
	d.mu.Lock()
	onCreate := d.onPreviewCreate
	d.mu.Unlock()
	if onCreate != nil {
		onCreate(h, req)
	}
	boundBefore := false
	if req.OnBeforeLoad != nil {
		if err := req.OnBeforeLoad(pg); err != nil {
			return nil, err
		}
		boundBefore = true
	}
	_ = h.LoadURL(req.URL)
	if req.OnFinishLoad != nil {
		select {
		case req.OnFinishLoad <- struct{}{}:
		default:
		}
	}
	d.mu.Lock()
	d.previewReqs = append(d.previewReqs, req)
	d.previewHandles = append(d.previewHandles, h)
	d.protoReadyOnCreate = append(d.protoReadyOnCreate, ProtocolsRegistered())
	d.boundBeforeLoad = append(d.boundBeforeLoad, boundBefore)
	d.mu.Unlock()
	return h, nil
}

func (d *fakePageDriver) NewBrowserPage(ctx context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error) {
	d.mu.Lock()
	d.browserReqs = append(d.browserReqs, req)
	hook := d.onBrowserCreate
	d.mu.Unlock()
	if hook != nil {
		return hook(ctx, req)
	}
	h := newFakeBrowserPageHandle(req.Binding, req.Target.URL, req.Target.DisplayLabel)
	d.mu.Lock()
	d.browserHandles = append(d.browserHandles, h)
	d.mu.Unlock()
	return h, nil
}

func (d *fakePageDriver) BrowserSession() *mygo.Session { return nil }
func (d *fakePageDriver) SetCookie(c SyncCookie) error {
	d.mu.Lock()
	d.cookies[c.Key()] = c
	d.mu.Unlock()
	return nil
}
func (d *fakePageDriver) DeleteCookie(c SyncCookie) error {
	d.mu.Lock()
	delete(d.cookies, c.Key())
	d.mu.Unlock()
	return nil
}
func (d *fakePageDriver) ClearSiteData() error {
	d.mu.Lock()
	clear(d.cookies)
	d.mu.Unlock()
	return nil
}
func (d *fakePageDriver) Close() {}

func TestPreviewProtocolFiveTupleAndBridgeGates(t *testing.T) {
	nowVal := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return nowVal
	}
	advanceNow := func(d time.Duration) {
		nowMu.Lock()
		nowVal = nowVal.Add(d)
		nowMu.Unlock()
	}

	readOnly := false
	var sentMsgs []string
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		PageDriver:        drv,
		Now:               getNow,
		IsSessionReadOnly: func(string) bool { return readOnly },
		SendSessionMessage: func(_ context.Context, sid, text string) error {
			sentMsgs = append(sentMsgs, sid+":"+text)
			return nil
		},
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	if !svc.RegisterLease(lease) {
		t.Fatalf("RegisterLease failed")
	}

	snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
		SessionID: "sess-1",
		Title:     "Demo",
		Files:     map[string]string{"index.html": "<html><body><h1>Hi</h1></body></html>"},
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate failed: %v", err)
	}

	surfID := "preview-chat:sess-1:" + snap.ID
	h, err := svc.PreviewHost().ActivateInChat(context.Background(), lease, "sess-1", surfID, snap.ID)
	if err != nil || h == nil {
		t.Fatalf("ActivateInChat failed: %v", err)
	}

	// 验证预览会话隔离与顺序不变量：协议已注册、临时会话、Untrusted、禁 DevTools、先绑定后 LoadURL。
	if h.SessionKind() != SessionEphemeral || !h.Untrusted() || h.DevToolsMode() != mygo.DevToolsDisabled {
		t.Fatalf("unexpected preview isolation: session=%s untrusted=%v devtools=%v", h.SessionKind(), h.Untrusted(), h.DevToolsMode())
	}
	if !drv.protoReadyOnCreate[0] || !drv.boundBeforeLoad[0] {
		t.Fatalf("expected protocol registered and page bound before LoadURL")
	}
	browserOpts := buildBrowserPageOptions(nil)
	if !browserOpts.Untrusted || !browserOpts.PreloadAllFrames || browserOpts.PreloadScript == "" || browserOpts.DevTools != mygo.DevToolsEnabled {
		t.Fatalf("unexpected browser page options: %+v", browserOpts)
	}

	handler := PreviewHTTPHandler()
	doPreview := func(method, rawURL string, pg *mygo.Page, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, rawURL, bytes.NewReader(body))
		if pg != nil {
			req = req.WithContext(WithCallerPage(req.Context(), pg))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. 合法五元组放行 200；nil CallerPage / 错页 CallerPage 一律 403。
	if rec := doPreview(http.MethodGet, SnapshotURL(snap.ID), h.Page(), nil); rec.Code != http.StatusOK {
		t.Fatalf("valid preview GET got %d, want 200", rec.Code)
	}
	if rec := doPreview(http.MethodGet, SnapshotURL(snap.ID), nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("nil CallerPage GET got %d, want 403", rec.Code)
	}
	wrongPage := &mygo.Page{}
	if rec := doPreview(http.MethodGet, SnapshotURL(snap.ID), wrongPage, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong CallerPage GET got %d, want 403", rec.Code)
	}

	// 2. /__plume_bridge state & tweak 正常写入；错页 403。
	stateBody := []byte(`{"type":"state","state":{"count":42}}`)
	if rec := doPreview(http.MethodPost, PreviewScheme+"://"+snap.ID+"/__plume_bridge", wrongPage, stateBody); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong page bridge state got %d, want 403", rec.Code)
	}
	if rec := doPreview(http.MethodPost, PreviewScheme+"://"+snap.ID+"/__plume_bridge", h.Page(), stateBody); rec.Code != http.StatusOK {
		t.Fatalf("valid bridge state got %d, want 200", rec.Code)
	}
	if rec := doPreview(http.MethodPost, PreviewScheme+"://"+snap.ID+"/__plume_bridge", h.Page(), []byte(`{"type":"error","message":"boom"}`)); rec.Code != http.StatusOK {
		t.Fatalf("valid bridge error got %d, want 200", rec.Code)
	}
	if got := svc.PreviewHost().LastError(snap.ID); got != "boom" {
		t.Fatalf("LastError = %q, want boom", got)
	}

	// 3. plume.send 硬门禁：无手势拒、只读拒、预检中拒、有效 2s 手势一次性消费、超 2s 过期拒、超 2000 字拒。
	sendURL := PreviewScheme + "://" + snap.ID + "/__plume_bridge"
	sendBody, _ := json.Marshal(map[string]any{"type": "send", "text": "hello agent"})
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusForbidden {
		t.Fatalf("send without gesture got %d, want 403", rec.Code)
	}

	svc.PreviewHost().MarkUserGestureAt(snap.ID, getNow())
	svc.PreviewHost().BeginCheck(snap.ID)
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusForbidden {
		t.Fatalf("send during BeginCheck got %d, want 403", rec.Code)
	}
	svc.PreviewHost().EndCheck(snap.ID)

	readOnly = true
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusForbidden {
		t.Fatalf("send on read-only session got %d, want 403", rec.Code)
	}
	readOnly = false

	svc.PreviewHost().MarkUserGestureAt(snap.ID, getNow())
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusOK {
		t.Fatalf("valid send got %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if len(sentMsgs) != 1 || sentMsgs[0] != "sess-1:hello agent" {
		t.Fatalf("unexpected sentMsgs: %v", sentMsgs)
	}
	// 一次性手势不可复用。
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusForbidden {
		t.Fatalf("replayed send after one-shot gesture got %d, want 403", rec.Code)
	}

	// 手势超过 2s 失效（注入时钟，零 time.Sleep）。
	svc.PreviewHost().MarkUserGestureAt(snap.ID, getNow())
	advanceNow(3 * time.Second)
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), sendBody); rec.Code != http.StatusForbidden {
		t.Fatalf("expired gesture send got %d, want 403", rec.Code)
	}

	// 超过 2000 字符被拒绝。
	svc.PreviewHost().MarkUserGestureAt(snap.ID, getNow())
	longBody, _ := json.Marshal(map[string]any{"type": "send", "text": strings.Repeat("a", MaxSendChars+1)})
	if rec := doPreview(http.MethodPost, sendURL, h.Page(), longBody); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized send got %d, want 400", rec.Code)
	}

	// 4. 快照被删后五元组鉴权必须 fail-closed（即便是 type:"error" 也必须返回 403）。
	ghostPage := &mygo.Page{}
	ghostSurf := "preview-chat:sess-1:snap-missing"
	ghostSeq := svc.EnsureSurfaceMountSeq(lease, ghostSurf, false)
	svc.PreviewHost().BindPage(ghostPage, PageBinding{
		Lease: lease, SessionID: "sess-1", ResourceID: "snap-missing", SurfaceID: ghostSurf, MountSeq: ghostSeq,
	}, false)
	if rec := doPreview(http.MethodPost, PreviewScheme+"://snap-missing/__plume_bridge", ghostPage, []byte(`{"type":"error","message":"ghost"}`)); rec.Code != http.StatusForbidden {
		t.Fatalf("missing snapshot bridge error got %d, want 403 (fail-closed)", rec.Code)
	}

	// 5. BumpSurfaceMountSeq 立即销毁旧句柄并令旧 MountSeq/CallerPage 403。
	oldPage := h.Page()
	newSeq := svc.BumpSurfaceMountSeq(lease, surfID, false, "win-2", true, nil)
	if newSeq != 2 {
		t.Fatalf("BumpSurfaceMountSeq = %d, want 2", newSeq)
	}
	if !h.IsDestroyed() {
		t.Fatalf("old handle should be destroyed after BumpSurfaceMountSeq")
	}
	if rec := doPreview(http.MethodGet, SnapshotURL(snap.ID), oldPage, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("stale MountSeq preview GET got %d, want 403", rec.Code)
	}
}

func TestLocalHTMLFiveTupleAndSymlinkTOCTOU(t *testing.T) {
	cwd := t.TempDir()
	htmlPath := filepath.Join(cwd, "report.html")
	if err := os.WriteFile(htmlPath, []byte("<h1>Safe Report</h1>"), 0o600); err != nil {
		t.Fatalf("write html failed: %v", err)
	}
	outsideDir := t.TempDir()
	secretHTML := filepath.Join(outsideDir, "secret.html")
	if err := os.WriteFile(secretHTML, []byte("<h1>Secret</h1>"), 0o600); err != nil {
		t.Fatalf("write secret html failed: %v", err)
	}

	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		PageDriver:        newFakePageDriver(),
		ResolveSessionCWD: func(string) string { return cwd },
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	lease := Lease{PluginID: BrowserPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)
	surfID := "browser-panel:s1"
	localTarget, err := ResolveTarget(htmlPath, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if err != nil {
		t.Fatalf("ResolveTarget local html failed: %v", err)
	}
	tabInfo, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), lease, "s1", surfID, localTarget, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease failed: %v", err)
	}
	seq := svc.CurrentSurfaceMountSeq(lease, surfID)
	pg := &mygo.Page{}
	binding := PageBinding{Lease: lease, SessionID: "s1", ResourceID: tabInfo.ID, SurfaceID: surfID, MountSeq: seq}
	tok, localURL := svc.RegisterLocalHTML(binding, htmlPath, pg, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if tok == "" || localURL == "" {
		t.Fatalf("RegisterLocalHTML failed")
	}

	// 未在 BrowserManager 中登记的幽灵 tab 必须 fail-closed 返回 403。
	ghostPg := &mygo.Page{}
	_, ghostURL := svc.RegisterLocalHTML(PageBinding{
		Lease: lease, SessionID: "s1", ResourceID: "tab-ghost", SurfaceID: surfID, MountSeq: seq,
	}, htmlPath, ghostPg, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})

	handler := LocalHTMLHandler()
	reqLocal := func(u string, caller *mygo.Page) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, u, nil)
		if caller != nil {
			r = r.WithContext(WithCallerPage(r.Context(), caller))
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	// 合法五元组 + 常规文件 -> 200 OK 且返回严格安全头；幽灵 tab -> 403。
	if r := reqLocal(ghostURL, ghostPg); r.Code != http.StatusForbidden {
		t.Fatalf("unmanaged tab local HTML got %d, want 403 (fail-closed)", r.Code)
	}
	rec := reqLocal(localURL, pg)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Safe Report") {
		t.Fatalf("valid local HTML got %d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}

	// nil / 错页 CallerPage -> 403。
	if r := reqLocal(localURL, nil); r.Code != http.StatusForbidden {
		t.Fatalf("nil CallerPage local HTML got %d, want 403", r.Code)
	}
	if r := reqLocal(localURL, &mygo.Page{}); r.Code != http.StatusForbidden {
		t.Fatalf("wrong CallerPage local HTML got %d, want 403", r.Code)
	}

	// 软链 TOCTOU 攻击：运行期将已登记的常规 .html 偷换为指向工作区外的软链 -> 必须返回 403。
	if err := os.Remove(htmlPath); err != nil {
		t.Fatalf("remove html failed: %v", err)
	}
	if err := os.Symlink(secretHTML, htmlPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}
	if r := reqLocal(localURL, pg); r.Code != http.StatusForbidden {
		t.Fatalf("symlink TOCTOU local HTML got %d, want 403", r.Code)
	}
	if _, err := RevalidateLocalHTMLFile(htmlPath, svc.opts.DataDir, []string{cwd}); !errors.Is(err, ErrLocalHTMLRejected) {
		t.Fatalf("RevalidateLocalHTMLFile on symlink got %v, want ErrLocalHTMLRejected", err)
	}

	// 恢复常规文件并重新签发令牌，验证 CloseTab 立即失效令牌（先吊销后删页 + fail-closed）。
	_ = os.Remove(htmlPath)
	_ = os.WriteFile(htmlPath, []byte("<h1>Restored</h1>"), 0o600)
	if r := reqLocal(localURL, pg); r.Code != http.StatusOK {
		t.Fatalf("restored regular file got %d, want 200", r.Code)
	}
	// 递增 MountSeq -> 旧令牌立即失效 403。
	newSeq := svc.BumpSurfaceMountSeq(lease, surfID, true, "win-pop", true, nil)
	if r := reqLocal(localURL, pg); r.Code != http.StatusForbidden {
		t.Fatalf("stale MountSeq local HTML got %d, want 403", r.Code)
	}
	// 以最新 MountSeq 登记后关闭标签页 -> CloseTab 后必须返回 403。
	_, newLocalURL := svc.RegisterLocalHTML(PageBinding{
		Lease: lease, SessionID: "s1", ResourceID: tabInfo.ID, SurfaceID: surfID, MountSeq: newSeq,
	}, htmlPath, pg, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if r := reqLocal(newLocalURL, pg); r.Code != http.StatusOK {
		t.Fatalf("refreshed local HTML got %d, want 200", r.Code)
	}
	if err := svc.BrowserManager().CloseTab("s1", tabInfo.ID); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	if r := reqLocal(newLocalURL, pg); r.Code != http.StatusForbidden {
		t.Fatalf("closed tab local HTML got %d, want 403", r.Code)
	}
}

func TestCaptureGateTimeoutCancelAndBusyReentry(t *testing.T) {
	var gate CaptureGate
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})

	errCh := make(chan error, 1)
	go func() {
		_, err := gate.Run(context.Background(), 20*time.Millisecond, func() ([]byte, error) {
			close(started)
			<-release
			close(finished)
			return []byte("late"), nil
		})
		errCh <- err
	}()

	<-started
	// 并发重入必须立刻返回 ErrCaptureBusy，不得堆积阻塞协程。
	if _, err := gate.Run(context.Background(), time.Second, func() ([]byte, error) {
		return []byte("second"), nil
	}); !errors.Is(err, ErrCaptureBusy) {
		t.Fatalf("concurrent CaptureGate.Run got %v, want ErrCaptureBusy", err)
	}

	// 超时退出不死锁。
	if err := <-errCh; !errors.Is(err, ErrCaptureTimeout) {
		t.Fatalf("timed out CaptureGate.Run got %v, want ErrCaptureTimeout", err)
	}

	// 放行旧阻塞函数并确认释放后可恢复正常执行。
	close(release)
	<-finished

	// 等待原子标志清零后再验证成功路径（使用确定性短轮询而非 time.Sleep）。
	var got []byte
	var runErr error
	for range 10000 {
		got, runErr = gate.Run(context.Background(), time.Second, func() ([]byte, error) {
			return []byte("ok"), nil
		})
		if !errors.Is(runErr, ErrCaptureBusy) {
			break
		}
	}
	if runErr != nil || string(got) != "ok" {
		t.Fatalf("post-release CaptureGate.Run got (%q, %v), want (ok, nil)", string(got), runErr)
	}

	// ctx.Done 取消路径。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gate.Run(ctx, time.Second, func() ([]byte, error) { return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CaptureGate.Run got %v, want context.Canceled", err)
	}
}

func TestSyncSurfaceMountSeqPromoteMainWindowAndPopoutInvalidate(t *testing.T) {
	cwd := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = realDir
	}
	htmlPath := filepath.Join(cwd, "local.html")
	if err := os.WriteFile(htmlPath, []byte("<h1>local</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	var popoutFactoryHits atomic.Int32
	drv := newFakePageDriver()
	drv.onBrowserCreate = func(_ context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error) {
		if req.Factory != nil {
			_, _ = req.Factory(mygo.WebViewOptions{})
		}
		h := newFakeBrowserPageHandle(req.Binding, req.Target.URL, req.Target.DisplayLabel)
		drv.mu.Lock()
		drv.browserHandles = append(drv.browserHandles, h)
		drv.mu.Unlock()
		return h, nil
	}

	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		PageDriver:        drv,
		ResolveSessionCWD: func(string) string { return cwd },
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	prevLease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	browLease := Lease{PluginID: BrowserPluginID, InstanceGen: 1}
	svc.RegisterLease(prevLease)
	svc.RegisterLease(browLease)

	prevSurf := "ext:" + PreviewPluginID + ":preview-panel"
	browSurf := "ext:" + BrowserPluginID + ":browser-panel"

	// 1. 先 MoveToPanel / OpenTabWithLease（EnsureSurfaceMountSeq -> mountSeq=1, synced=false）。
	snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), prevLease, PreviewCreateRequest{
		SessionID: "s1", Title: "P", HTML: "<h1>P</h1>",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}
	prevHandle, err := svc.PreviewHost().MoveToPanel(context.Background(), prevLease, "s1", prevSurf, snap.ID)
	if err != nil || prevHandle == nil {
		t.Fatalf("MoveToPanel: %v", err)
	}
	tgt, err := ResolveTarget(htmlPath, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	tabInfo, browHandle, err := svc.BrowserManager().OpenTabWithLease(context.Background(), browLease, "s1", browSurf, tgt, true, false)
	if err != nil || browHandle == nil {
		t.Fatalf("OpenTabWithLease: %v", err)
	}
	browPage := new(mygo.Page)
	_, localURL := svc.RegisterLocalHTML(PageBinding{
		Lease: browLease, SessionID: "s1", ResourceID: tabInfo.ID, SurfaceID: browSurf, MountSeq: 1,
	}, htmlPath, browPage, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})

	callBridge := func(pg *mygo.Page) int {
		req := httptest.NewRequest(http.MethodPost, "plume-preview://"+snap.ID+"/__plume_bridge", strings.NewReader(`{"type":"state","state":{"v":1}}`))
		req = req.WithContext(WithCallerPage(req.Context(), pg))
		rr := httptest.NewRecorder()
		PreviewHTTPHandler().ServeHTTP(rr, req)
		return rr.Code
	}
	callLocal := func(u string, pg *mygo.Page) int {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		req = req.WithContext(WithCallerPage(req.Context(), pg))
		rr := httptest.NewRecorder()
		LocalHTMLHandler().ServeHTTP(rr, req)
		return rr.Code
	}
	if code := callBridge(prevHandle.Page()); code != http.StatusOK {
		t.Fatalf("pre-promote bridge got %d, want 200", code)
	}
	if code := callLocal(localURL, browPage); code != http.StatusOK {
		t.Fatalf("pre-promote local got %d, want 200", code)
	}

	// 2. 首次主窗 UI 同步把 MountSeq 从 1 晋升至 3：changed=false，不销毁句柄，且同步晋升 boundPages 与 localTokens。
	mainWV := func(mygo.WebViewOptions) *mygo.WebView { return nil }
	pSeq, pChanged := svc.SyncSurfaceMountSeq(prevLease, prevSurf, true, 3, "main-win", false, mainWV)
	if pSeq != 3 || pChanged {
		t.Fatalf("first main preview sync got (seq=%d, changed=%v), want (3, false)", pSeq, pChanged)
	}
	if prevHandle.IsDestroyed() {
		t.Fatal("first main-window promotion must NOT destroy live preview handle")
	}
	if code := callBridge(prevHandle.Page()); code != http.StatusOK {
		t.Fatalf("post-promote bridge got %d, want 200", code)
	}

	bSeq, bChanged := svc.SyncSurfaceMountSeq(browLease, browSurf, true, 3, "main-win", false, mainWV)
	if bSeq != 3 || bChanged {
		t.Fatalf("first main browser sync got (seq=%d, changed=%v), want (3, false)", bSeq, bChanged)
	}
	if browHandle.(*fakeBrowserPageHandle).closed.Load() {
		t.Fatal("first main-window promotion must NOT close live browser handle")
	}
	if code := callLocal(localURL, browPage); code != http.StatusOK {
		t.Fatalf("post-promote local HTML got %d, want 200", code)
	}

	// 2b. 已 synced=true 的同主窗表面关闭并重开面板（minSeq 单调前进 3 -> 5）：
	//     changed=false，主窗活页保持存活，boundPages/localTokens 原子晋升至 5，新签 RegisterLocalHTML(5) 亦放行 200。
	pSeq2, pChanged2 := svc.SyncSurfaceMountSeq(prevLease, prevSurf, true, 5, "main-win", false, mainWV)
	if pSeq2 != 5 || pChanged2 {
		t.Fatalf("reopened main preview sync got (seq=%d, changed=%v), want (5, false)", pSeq2, pChanged2)
	}
	if prevHandle.IsDestroyed() {
		t.Fatal("same-window reopen promotion must NOT destroy live preview handle")
	}
	if code := callBridge(prevHandle.Page()); code != http.StatusOK {
		t.Fatalf("reopened main preview bridge got %d, want 200", code)
	}

	bSeq2, bChanged2 := svc.SyncSurfaceMountSeq(browLease, browSurf, true, 5, "main-win", false, mainWV)
	if bSeq2 != 5 || bChanged2 {
		t.Fatalf("reopened main browser sync got (seq=%d, changed=%v), want (5, false)", bSeq2, bChanged2)
	}
	if browHandle.(*fakeBrowserPageHandle).closed.Load() {
		t.Fatal("same-window reopen promotion must NOT close live browser handle")
	}
	if code := callLocal(localURL, browPage); code != http.StatusOK {
		t.Fatalf("reopened main existing local HTML got %d, want 200", code)
	}
	tok2, localURL2 := svc.RegisterLocalHTML(PageBinding{
		Lease: browLease, SessionID: "s1", ResourceID: tabInfo.ID, SurfaceID: browSurf, MountSeq: bSeq2,
	}, htmlPath, browPage, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if tok2 == "" || callLocal(localURL2, browPage) != http.StatusOK {
		t.Fatalf("reopened main fresh RegisterLocalHTML(seq=%d) failed: tok=%q code=%d", bSeq2, tok2, callLocal(localURL2, browPage))
	}

	// 3. 弹出移窗（popout=true + popoutFactory）：changed=true，MountSeq 递增，立即销毁旧句柄与旧令牌，新标签走弹出窗工厂。
	popoutWV := func(mygo.WebViewOptions) *mygo.WebView {
		popoutFactoryHits.Add(1)
		return nil
	}
	pPopSeq, pPopChanged := svc.SyncSurfaceMountSeq(prevLease, prevSurf, true, pSeq2, "popout-win", true, popoutWV)
	if !pPopChanged || pPopSeq <= pSeq2 {
		t.Fatalf("preview popout sync got (seq=%d, changed=%v), want (>%d, true)", pPopSeq, pPopChanged, pSeq2)
	}
	if !prevHandle.IsDestroyed() {
		t.Fatal("preview popout must immediately destroy old preview handle")
	}
	if code := callBridge(prevHandle.Page()); code != http.StatusForbidden {
		t.Fatalf("stale popout bridge got %d, want 403", code)
	}

	bPopSeq, bPopChanged := svc.SyncSurfaceMountSeq(browLease, browSurf, true, bSeq2, "popout-win", true, popoutWV)
	if !bPopChanged || bPopSeq <= bSeq2 {
		t.Fatalf("browser popout sync got (seq=%d, changed=%v), want (>%d, true)", bPopSeq, bPopChanged, bSeq2)
	}
	if !browHandle.(*fakeBrowserPageHandle).closed.Load() {
		t.Fatal("browser popout must immediately close old browser handle")
	}
	if code := callLocal(localURL, browPage); code != http.StatusForbidden {
		t.Fatalf("stale popout local HTML got %d, want 403", code)
	}
	if code := callLocal(localURL2, browPage); code != http.StatusForbidden {
		t.Fatalf("stale popout refreshed local HTML got %d, want 403", code)
	}
	if _, _, err := svc.BrowserManager().ResolveHandle(context.Background(), "s1", tabInfo.ID, false); err != nil {
		t.Fatalf("post-popout ResolveHandle: %v", err)
	}
	if popoutFactoryHits.Load() < 1 {
		t.Fatalf("expected post-popout browser handle to use popout newWV factory, hits=%d", popoutFactoryHits.Load())
	}

	// 4. Manager 已提前分配更高 minSeq 再移窗（minSeq > prev.mountSeq）：
	//    必须直接采用 minSeq 且不二次 +1，同时照常使旧句柄和桥接令牌失效。
	prevHandle2, err := svc.PreviewHost().MoveToPanel(context.Background(), prevLease, "s1", prevSurf, snap.ID)
	if err != nil || prevHandle2 == nil {
		t.Fatalf("MoveToPanel post-popout: %v", err)
	}
	if code := callBridge(prevHandle2.Page()); code != http.StatusOK {
		t.Fatalf("post-popout preview bridge got %d, want 200", code)
	}
	dockSeqTarget := pPopSeq + 3
	pDockSeq, pDockChanged := svc.SyncSurfaceMountSeq(prevLease, prevSurf, true, dockSeqTarget, "main-win", false, mainWV)
	if !pDockChanged || pDockSeq != dockSeqTarget {
		t.Fatalf("dock sync with higher minSeq got (seq=%d, changed=%v), want (%d, true) without secondary +1",
			pDockSeq, pDockChanged, dockSeqTarget)
	}
	if !prevHandle2.IsDestroyed() {
		t.Fatal("dock sync with higher minSeq must still destroy old preview handle")
	}
	if code := callBridge(prevHandle2.Page()); code != http.StatusForbidden {
		t.Fatalf("stale popout bridge after dock sync got %d, want 403", code)
	}

	_, localURL3 := svc.RegisterLocalHTML(PageBinding{
		Lease: browLease, SessionID: "s1", ResourceID: tabInfo.ID, SurfaceID: browSurf, MountSeq: bPopSeq,
	}, htmlPath, browPage, PolicyOptions{CWD: cwd, DataDir: svc.opts.DataDir})
	if code := callLocal(localURL3, browPage); code != http.StatusOK {
		t.Fatalf("popout local HTML before dock sync got %d, want 200", code)
	}
	bDockTarget := bPopSeq + 4
	bDockSeq, bDockChanged := svc.SyncSurfaceMountSeq(browLease, browSurf, true, bDockTarget, "main-win", false, mainWV)
	if !bDockChanged || bDockSeq != bDockTarget {
		t.Fatalf("browser dock sync with higher minSeq got (seq=%d, changed=%v), want (%d, true) without secondary +1",
			bDockSeq, bDockChanged, bDockTarget)
	}
	if code := callLocal(localURL3, browPage); code != http.StatusForbidden {
		t.Fatalf("stale popout local HTML after dock sync got %d, want 403", code)
	}
}
