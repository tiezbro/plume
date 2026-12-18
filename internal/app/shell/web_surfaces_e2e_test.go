// web_surfaces_e2e_test.go 使用真实 deskweb.Service（无头 Fake PageDriver）+ capext + pluginruntime +
// 纯契约 web/preview 与 web/browser + pluginui + ui.NewTester，零 time.Sleep 端到端验证：
// Omnibox 唤起受控浏览器面板、跨源导航审批守卫、交互预览预检/发布/实时调参、移窗 MountSeq 递增拒旧回调与旧 Bridge 请求、
// 错页 Bridge 100% 拒绝、租约退出精准隔离销毁，以及长对话（>=200 条）活预览共存下的池硬上限（4/6）与 120fps（P95 <= 8.33ms）帧预算。
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	webops "plume/internal/app/shell/pluginops/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
)

func invokeWebSurfaceTestRPC(
	t *testing.T,
	h *harness,
	pluginID, surfaceID, sessionID, method string,
	args json.RawMessage,
) (pluginapi.UIRPCResponse, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	instGen, mountSeq, _, err := h.app.pluginUIMgr.WaitSurfaceIdentity(ctx, pluginID, surfaceID)
	if err != nil {
		slot := pluginapi.UISlotPanel
		slotID := webbrowser.PanelSlotID
		if strings.Contains(surfaceID, ":"+webpreview.CardSlotID+":") {
			slot = pluginapi.UISlotToolCard
			slotID = webpreview.CardSlotID
		} else if pluginID == webpreview.PluginID {
			slotID = webpreview.PanelSlotID
		}
		h.app.pluginUIMgr.EnsureNativeViewMounted(pluginui.NativeViewContext{
			PluginID:  pluginID,
			SlotID:    slotID,
			SurfaceID: surfaceID,
			SessionID: sessionID,
			Slot:      slot,
		})
		instGen, mountSeq, _, err = h.app.pluginUIMgr.WaitSurfaceIdentity(ctx, pluginID, surfaceID)
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
	}
	return h.app.pluginUIMgr.InvokeUIRPCSync(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID, Method: method, SessionID: sessionID, Args: args,
	})
}

func mustTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 32, G: 128, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

type e2eFakePreviewPage struct {
	binding   deskweb.PageBinding
	pg        *mygo.Page
	pngBytes  []byte
	gate      deskweb.CaptureGate
	destroyed atomic.Bool

	mu        sync.Mutex
	curURL    string
	evalCalls []string
}

func (p *e2eFakePreviewPage) WebView() *mygo.WebView { return nil }
func (p *e2eFakePreviewPage) Page() *mygo.Page       { return p.pg }
func (p *e2eFakePreviewPage) SessionKind() deskweb.WebViewSessionKind {
	return deskweb.SessionEphemeral
}
func (p *e2eFakePreviewPage) Untrusted() bool                   { return true }
func (p *e2eFakePreviewPage) DevToolsMode() mygo.DevTools       { return mygo.DevToolsDisabled }
func (p *e2eFakePreviewPage) PreloadAllFrames() bool            { return false }
func (p *e2eFakePreviewPage) CaptureGate() *deskweb.CaptureGate { return &p.gate }
func (p *e2eFakePreviewPage) IsDestroyed() bool                 { return p.destroyed.Load() }
func (p *e2eFakePreviewPage) Destroy()                          { p.destroyed.Store(true) }

func (p *e2eFakePreviewPage) LoadURL(rawURL string) error {
	p.mu.Lock()
	p.curURL = rawURL
	p.mu.Unlock()
	return nil
}

func (p *e2eFakePreviewPage) EvalContext(_ context.Context, code string) (any, error) {
	p.mu.Lock()
	p.evalCalls = append(p.evalCalls, code)
	p.mu.Unlock()
	if strings.Contains(code, "__plumeMeasure") {
		return `{"width":640,"height":360,"exceptions":[],"consoleErrors":[]}`, nil
	}
	if strings.Contains(code, "scrollHeight") {
		return `{"width":640,"height":360,"viewportHeight":360}`, nil
	}
	return "ok", nil
}

func (p *e2eFakePreviewPage) CapturePage() ([]byte, error) {
	return bytes.Clone(p.pngBytes), nil
}

func (p *e2eFakePreviewPage) EvalHistory() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.evalCalls)
}

type e2eFakeBrowserPage struct {
	drv               *e2eFakeWebDriver
	binding           deskweb.PageBinding
	mu                sync.Mutex
	url               string
	title             string
	closed            bool
	crashed           bool
	vp                deskweb.ViewportSpec
	devToolsCount     int
	stopLoadingCount  int
	recoverCrashCount int
	loadCount         int
	inspectOn         bool
	pendingInspect    *deskweb.InspectCapture
}

func (p *e2eFakeBrowserPage) ToggleDevTools() {
	p.mu.Lock()
	p.devToolsCount++
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) StopLoading() {
	p.mu.Lock()
	p.stopLoadingCount++
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) SetInspectMode(on bool) {
	p.mu.Lock()
	p.inspectOn = on
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) QueueInspectCapture(capData *deskweb.InspectCapture) {
	p.mu.Lock()
	p.pendingInspect = capData
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) PopInspectCapture(_ context.Context) (*deskweb.InspectCapture, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pendingInspect == nil {
		return nil, false
	}
	got := p.pendingInspect
	p.pendingInspect = nil
	p.inspectOn = false
	return got, true
}

func (p *e2eFakeBrowserPage) SetCrashed(v bool) {
	p.mu.Lock()
	p.crashed = v
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) IsCrashed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.crashed
}

func (p *e2eFakeBrowserPage) RecoverCrash() {
	p.mu.Lock()
	p.crashed = false
	p.recoverCrashCount++
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) ControlCounts() (devTools, stopLoading, recoverCrash int, inspectOn bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.devToolsCount, p.stopLoadingCount, p.recoverCrashCount, p.inspectOn
}

func (p *e2eFakeBrowserPage) Load(_ context.Context, target deskweb.ResolvedTarget) error {
	nextURL := target.URL
	if redir := p.drv.redirectFor(nextURL); redir != "" {
		nextURL = redir
	}
	p.mu.Lock()
	p.url = nextURL
	p.title = p.drv.titleFor(nextURL)
	p.loadCount++
	p.mu.Unlock()
	return nil
}

func (p *e2eFakeBrowserPage) LoadCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loadCount
}

func (p *e2eFakeBrowserPage) URL() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url
}

func (p *e2eFakeBrowserPage) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.title
}

func (p *e2eFakeBrowserPage) IsLoading() bool    { return false }
func (p *e2eFakeBrowserPage) CanGoBack() bool    { return false }
func (p *e2eFakeBrowserPage) CanGoForward() bool { return false }
func (p *e2eFakeBrowserPage) SetAgentMode(bool)  {}
func (p *e2eFakeBrowserPage) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
}

func (p *e2eFakeBrowserPage) IsClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *e2eFakeBrowserPage) ReadSnapshot(_ context.Context, _ deskweb.PageReadRequest) (deskweb.PageSnapshot, error) {
	p.mu.Lock()
	u, title := p.url, p.title
	viewport, crashed := p.vp, p.crashed
	p.mu.Unlock()
	if crashed {
		return deskweb.PageSnapshot{}, deskweb.ErrDriverUnavailable
	}
	body := p.drv.bodyFor(u)
	return deskweb.PageSnapshot{
		ViewportWidth:  viewport.Width,
		ViewportHeight: viewport.Height,
		URL:            u,
		Title:          title,
		Text:           body,
		TotalChars:     len(body),
		Elements: []deskweb.InteractiveElement{
			{Index: 0, Ref: "e0", Tag: "a", Text: "Cross Origin", Selector: "#cross-link"},
		},
	}, nil
}

func (p *e2eFakeBrowserPage) Act(_ context.Context, req deskweb.ActRequest) (deskweb.ActOutcome, error) {
	if req.Action == "click" {
		if dest := p.drv.clickNavFor(req.Selector); dest != "" {
			p.mu.Lock()
			p.url = dest
			p.title = p.drv.titleFor(dest)
			p.mu.Unlock()
			return deskweb.ActOutcome{OK: true, MayNavigate: true, TargetText: "Cross Origin"}, nil
		}
	}
	return deskweb.ActOutcome{OK: true}, nil
}

func (p *e2eFakeBrowserPage) SetViewport(_ context.Context, vp deskweb.ViewportSpec) error {
	p.mu.Lock()
	p.vp = deskweb.NormalizeViewport(vp)
	p.mu.Unlock()
	return nil
}

func (p *e2eFakeBrowserPage) Screenshot(_ context.Context) (deskweb.ScreenshotResult, error) {
	p.mu.Lock()
	u, title := p.url, p.title
	p.mu.Unlock()
	return deskweb.ScreenshotResult{PNG: bytes.Clone(p.drv.pngBytes), Width: 8, Height: 8, URL: u, Title: title}, nil
}

type e2eFakeWebDriver struct {
	pngBytes []byte

	mu        sync.Mutex
	redirects map[string]string
	clickNav  map[string]string
	bodies    map[string]string
	titles    map[string]string
	previews  map[string][]*e2eFakePreviewPage
	browsers  []*e2eFakeBrowserPage
}

func newE2EFakeWebDriver(t *testing.T) *e2eFakeWebDriver {
	t.Helper()
	return &e2eFakeWebDriver{
		pngBytes:  mustTestPNG(t, 8, 8),
		redirects: map[string]string{},
		clickNav:  map[string]string{},
		bodies:    map[string]string{},
		titles:    map[string]string{},
		previews:  map[string][]*e2eFakePreviewPage{},
	}
}

func (d *e2eFakeWebDriver) setPage(url, title, body string) {
	d.mu.Lock()
	d.titles[url] = title
	d.bodies[url] = body
	d.mu.Unlock()
}

func (d *e2eFakeWebDriver) setRedirect(fromURL, toURL string) {
	d.mu.Lock()
	d.redirects[fromURL] = toURL
	d.mu.Unlock()
}

func (d *e2eFakeWebDriver) setClickNav(selector, toURL string) {
	d.mu.Lock()
	d.clickNav[selector] = toURL
	d.mu.Unlock()
}

func (d *e2eFakeWebDriver) redirectFor(u string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.redirects[u]
}

func (d *e2eFakeWebDriver) clickNavFor(sel string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clickNav[sel]
}

func (d *e2eFakeWebDriver) titleFor(u string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t := d.titles[u]; t != "" {
		return t
	}
	return u
}

func (d *e2eFakeWebDriver) bodyFor(u string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b := d.bodies[u]; b != "" {
		return b
	}
	return "PAGE_BODY:" + u
}

func (d *e2eFakeWebDriver) latestPreviewPage(snapID string) *e2eFakePreviewPage {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := d.previews[snapID]
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

func (d *e2eFakeWebDriver) NewPreviewPage(_ context.Context, req deskweb.PageCreateRequest) (deskweb.PageHandle, error) {
	if req.Factory != nil {
		// 触发已注册的窗口工厂以便端到端断言预览弹出窗是否真正切到新窗 WebView 工厂。
		_, _ = req.Factory(mygo.WebViewOptions{})
	}
	fp := &e2eFakePreviewPage{
		binding:  req.Binding,
		pg:       new(mygo.Page),
		pngBytes: d.pngBytes,
		curURL:   req.URL,
	}
	if req.OnBeforeLoad != nil {
		if err := req.OnBeforeLoad(fp.pg); err != nil {
			return nil, err
		}
	}
	d.mu.Lock()
	if !req.IsCheck {
		d.previews[req.Binding.ResourceID] = append(d.previews[req.Binding.ResourceID], fp)
	}
	d.mu.Unlock()
	if req.OnFinishLoad != nil {
		select {
		case req.OnFinishLoad <- struct{}{}:
		default:
		}
	}
	return fp, nil
}

func (d *e2eFakeWebDriver) NewBrowserPage(ctx context.Context, req deskweb.BrowserPageCreateRequest) (deskweb.BrowserPageHandle, error) {
	if req.Factory != nil {
		// 触发已注册的窗口工厂以便端到端断言弹出窗是否真正切到新窗 WebView 工厂。
		_, _ = req.Factory(mygo.WebViewOptions{})
	}
	bp := &e2eFakeBrowserPage{drv: d, binding: req.Binding}
	if err := bp.Load(ctx, req.Target); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.browsers = append(d.browsers, bp)
	d.mu.Unlock()
	return bp, nil
}

func (d *e2eFakeWebDriver) BrowserSession() *mygo.Session         { return nil }
func (d *e2eFakeWebDriver) SetCookie(deskweb.SyncCookie) error    { return nil }
func (d *e2eFakeWebDriver) DeleteCookie(deskweb.SyncCookie) error { return nil }
func (d *e2eFakeWebDriver) ClearSiteData() error                  { return nil }
func (d *e2eFakeWebDriver) Close()                                {}

func attachWebSurfacesRuntime(t *testing.T, h *harness, drv *e2eFakeWebDriver) (*pluginruntime.Runtime, *deskweb.Service) {
	t.Helper()
	svc := h.app.web.EnsureServiceWithDriver(drv)
	t.Cleanup(func() { h.app.web.Close() })

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins 失败: %v", err)
	}
	unregV2, err := h.app.wirePluginRuntimeV2(pluginRT, h.app.RT.Data.Store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 失败: %v", err)
	}
	t.Cleanup(unregV2)

	h.applyUntil("web 纯契约内置插件就绪", func() bool {
		ready := map[string]bool{}
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.Phase == "ready" {
				ready[e.ID] = true
			}
		}
		return ready[webpreview.PluginID] && ready[webbrowser.PluginID]
	})
	h.settle()
	return pluginRT, svc
}

func assertReactiveClean(t *testing.T, tt *ui.Tester, phase string) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("%s 检出 Untracked(%d): %v", phase, len(u), u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("%s 检出 StaticEffects(%d): %v", phase, len(se), se)
	}
}

func execContractTool(
	t *testing.T,
	reg *agent.Registry,
	sessionID, toolName string,
	input map[string]any,
	approver agent.Approver,
) agent.ToolOutput {
	t.Helper()
	tool, ok := reg.Lookup(toolName)
	if !ok {
		t.Fatalf("agent.Registry 缺少纯契约工具 %q", toolName)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal %s input: %v", toolName, err)
	}
	tc := &agent.ToolContext{
		SessionID:  sessionID,
		CallID:     fmt.Sprintf("call-%s-%d", strings.ReplaceAll(toolName, "/", "-"), time.Now().UnixNano()),
		IsTopLevel: true,
		Permission: agent.PermissionAuto,
	}
	if approver != nil {
		tc.SetApprover(approver)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return tool.Execute(ctx, tc, raw)
}

func postPreviewBridge(t *testing.T, snapID, msgType string, payload map[string]any, caller *mygo.Page) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"type": msgType}
	for k, v := range payload {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal bridge body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "plume-preview://"+snapID+"/__plume_bridge", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if caller != nil {
		req = req.WithContext(deskweb.WithCallerPage(req.Context(), caller))
	}
	rr := httptest.NewRecorder()
	deskweb.PreviewHTTPHandler().ServeHTTP(rr, req)
	return rr
}

func TestWebSurfacesHeadlessEndToEnd(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://origin-a.test/home", "Origin A Home", "HOME_BODY_A")
	drv.setPage("https://origin-b.test/secret", "Origin B Secret", "SECRET_BODY_B")
	drv.setPage("https://origin-c.test/vault", "Origin C Vault", "VAULT_BODY_C")
	drv.setClickNav("#cross-link", "https://origin-b.test/secret")
	drv.setRedirect("https://origin-a.test/bounce", "https://origin-c.test/vault")

	var extOpened []string
	h.app.actions.SetOpenExternal(func(raw string) error {
		extOpened = append(extOpened, raw)
		return nil
	})

	pluginRT, svc := attachWebSurfacesRuntime(t, h, drv)
	agentReg := h.app.RT.Agent.Registry()

	now := time.Now().UnixMilli()
	sess := seedTestSession(t, h, "Web 表面端到端会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请打开网页并验证交互预览"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(sess.ID)
	waitSessionLoaded(t, h, sess.ID)
	sid := sess.ID

	browserPanelSurfID := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	previewPanelSurfID := "ext:" + webpreview.PluginID + ":" + webpreview.PanelSlotID

	// 1. 协议防火墙与外链路由：危险协议 100% 拦断且绝不进入 OpenExternal；
	//    PanelOpen==false 时默认外链必须自动展开右侧浏览器面板，且非活跃分屏会话 sid2 的本地 .html 必须按 sid2 与其 CWD 建标签。
	for _, blocked := range []string{"javascript:alert(1)", "smb://host/share", `\\host\share\x.html`, "file:///tmp/demo.html"} {
		if err := h.app.actions.OpenURL(blocked, sid, true); err == nil {
			t.Fatalf("危险/本地协议 %q 必须被 routeOpenURL 拦截", blocked)
		}
	}
	if len(extOpened) != 0 {
		t.Fatalf("被拦截协议不得调用 OpenExternal，实际=%v", extOpened)
	}
	if err := h.app.actions.OpenURL("https://ext-only.test/doc", sid, true); err != nil {
		t.Fatalf("forceExternal https 外链打开失败: %v", err)
	}
	if !slices.Equal(extOpened, []string{"https://ext-only.test/doc"}) {
		t.Fatalf("forceExternal 外链未命中 OpenExternal: %v", extOpened)
	}
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("前置条件错误：routeOpenURL 接管前右侧面板应处于关闭状态")
	}
	if err := h.app.actions.OpenURL("https://origin-a.test/home", sid, false); err != nil {
		t.Fatalf("默认内置浏览器路由失败: %v", err)
	}
	h.applyUntil("routeOpenURL 在 PanelOpen==false 时自动展开受控浏览器面板", func() bool {
		_, ok := h.findPanelTab(state.PanelTabKind(browserPanelSurfID))
		return h.app.panelCtrl.IsPanelOpen() &&
			ok &&
			len(svc.BrowserManager().ListTabs(sid)) >= 1
	})

	// 非活跃分屏会话 sid2 配置独立 CWD 与本地 .html，验证 routeOpenURL 透传 sid2 且按 sid2 CWD 解析，不污染当前活跃会话 sid。
	cwd2 := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(cwd2); err == nil {
		cwd2 = realDir
	}
	localHTML2 := filepath.Join(cwd2, "split-guide.html")
	if err := os.WriteFile(localHTML2, []byte("<h1>Split Session Guide</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	sess2 := seedTestSession(t, h, "非活跃分屏会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "分屏会话本地页"}}, Timestamp: now - 500},
	})
	if _, err := h.store.SetCWD(context.Background(), sess2.ID, cwd2); err != nil {
		t.Fatalf("SetCWD sess2 失败: %v", err)
	}
	sidTabsBefore := len(svc.BrowserManager().ListTabs(sid))
	if err := h.app.actions.OpenURL("split-guide.html", sess2.ID, false); err != nil {
		t.Fatalf("非活跃分屏会话 sid2 本地 .html routeOpenURL 失败: %v", err)
	}
	var sid2Tabs []deskweb.TabInfo
	h.applyUntil("等待 sid2 本地 .html 标签创建", func() bool {
		sid2Tabs = svc.BrowserManager().ListTabs(sess2.ID)
		return len(sid2Tabs) == 1 && sid2Tabs[0].LocalPath == localHTML2
	})
	if len(svc.BrowserManager().ListTabs(sid)) != sidTabsBefore {
		t.Fatalf("非活跃分屏会话 sid2 外链不得写入当前活跃会话 sid 标签页")
	}

	// 2. Omnibox 唤起受控浏览器面板，并经 ui.NewTester 渲染可见。
	prevLoads := 0
	if _, rawHandle, _, ok := svc.BrowserManager().TryResolveHandle(sid, ""); ok {
		if fp, ok := rawHandle.(*e2eFakeBrowserPage); ok {
			prevLoads = fp.LoadCount()
		}
	}
	h.app.web.OpenBrowserOmnibox(sid, h.app.DataDir, "https://origin-a.test/home")
	h.applyUntil("Omnibox 展开受控浏览器面板并完成导航", func() bool {
		_, ok := h.findPanelTab(state.PanelTabKind(browserPanelSurfID))
		if !h.app.panelCtrl.IsPanelOpen() || !ok {
			return false
		}
		tabs := svc.BrowserManager().ListTabs(sid)
		if len(tabs) == 0 || tabs[0].URL != "https://origin-a.test/home" {
			return false
		}
		_, rawHandle, _, resolved := svc.BrowserManager().TryResolveHandle(sid, "")
		fp, isFake := rawHandle.(*e2eFakeBrowserPage)
		return resolved && isFake && fp.URL() == "https://origin-a.test/home" && fp.LoadCount() > prevLoads
	})
	// 等待 OpenBrowserOmnibox 派生的后台 RPC 协程完全退出，防止后续 browser_act 与在途导航并发覆写页面 URL。
	omniboxDone := make(chan struct{})
	go func() {
		h.app.RT.WaitTurns()
		close(omniboxDone)
	}()
	h.applyUntil("Omnibox 后台导航协程退出", func() bool {
		select {
		case <-omniboxDone:
			return true
		default:
			return false
		}
	})
	h.settle()
	assertReactiveClean(t, h.tester, "Omnibox 面板挂载")

	// 3. 跨源导航审批守卫：
	//    3a) 点击触发跨源跳转 origin-a.test -> origin-b.test 必须被拦截且零正文泄漏；后续未批读取也拦截；
	//        使用原生审批条真实载荷（不带 "url"）审批通过后，必须写回 BrowserManager 且后续 browser_read 读出 SECRET_BODY_B。
	actOut := execContractTool(t, agentReg, sid, "plume.browser/browser_act", map[string]any{
		"action":   "click",
		"selector": "#cross-link",
	}, nil)
	if !actOut.IsError || strings.Contains(actOut.Content, "SECRET_BODY_B") {
		t.Fatalf("未获批跨源点击跳转必须被拦截且不得泄漏正文，got isErr=%v content=%q", actOut.IsError, actOut.Content)
	}
	readDenied := execContractTool(t, agentReg, sid, "plume.browser/browser_read", map[string]any{}, nil)
	if !readDenied.IsError || strings.Contains(readDenied.Content, "SECRET_BODY_B") {
		t.Fatalf("未获批跨源页读取必须被拦截且不得泄漏正文，got isErr=%v content=%q", readDenied.IsError, readDenied.Content)
	}
	approveArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "approve_origin",
		Params:   map[string]string{"origin": "https://origin-b.test", "kind": "navigation"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, approveArgs); err != nil {
		t.Fatalf("人工审批跨源站点失败: %v", err)
	}
	h.applyUntil("原生审批条写回 BrowserManager", func() bool {
		return svc.BrowserManager().IsOriginApproved(sid, "https://origin-b.test")
	})
	readApproved := execContractTool(t, agentReg, sid, "plume.browser/browser_read", map[string]any{}, nil)
	if readApproved.IsError || !strings.Contains(readApproved.Content, "SECRET_BODY_B") {
		t.Fatalf("无 url 载荷审批写回后读取 origin-b.test 应成功，got isErr=%v content=%q", readApproved.IsError, readApproved.Content)
	}

	//    3b) browser_open 重定向跨源 origin-a.test/bounce -> origin-c.test/vault：先拒绝（零泄漏），再批准（放行读出）。
	denyC := func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if strings.Contains(req.Summary, "origin-c.test") || strings.Contains(req.Title, "origin-c.test") {
			return agent.DecisionDeny, nil
		}
		return agent.DecisionAllowOnce, nil
	}
	openDenied := execContractTool(t, agentReg, sid, "plume.browser/browser_open", map[string]any{
		"url": "https://origin-a.test/bounce", "newTab": true,
	}, denyC)
	if !openDenied.IsError || strings.Contains(openDenied.Content, "VAULT_BODY_C") {
		t.Fatalf("拒绝跨源重定向审批后必须拦截且零正文泄漏，got isErr=%v content=%q", openDenied.IsError, openDenied.Content)
	}
	allowAll := func(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		return agent.DecisionAllowOnce, nil
	}
	// 清掉同轮短路缓存：通过一次只读或新页导航后重试批准。
	openApproved := execContractTool(t, agentReg, sid, "plume.browser/browser_open", map[string]any{
		"url": "https://origin-c.test/vault", "newTab": true,
	}, allowAll)
	// 若同轮短路已生效，经用户停止接管重置短路后再次打开验证审批放行。
	if openApproved.IsError {
		stopArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{ActionID: "stop_takeover"})
		_, _ = invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, stopArgs)
		openApproved = execContractTool(t, agentReg, sid, "plume.browser/browser_open", map[string]any{
			"url": "https://origin-c.test/vault", "newTab": true,
		}, allowAll)
	}
	if openApproved.IsError || !strings.Contains(openApproved.Content, "VAULT_BODY_C") {
		t.Fatalf("人工批准跨源目标后打开应成功，got isErr=%v content=%q", openApproved.IsError, openApproved.Content)
	}

	//    3c) 浏览器面板控制闭环：open_devtools / toggle_inspect + PopInspectCapture / navigate("stop") / recover_crash / stop_takeover / 弹出窗与工厂切换 / EventTurnFinished LRU。
	activeInfo, activeRaw, _, ok := svc.BrowserManager().TryResolveHandle(sid, "")
	if !ok || activeRaw == nil {
		t.Fatal("应解析到活跃受控浏览器句柄")
	}
	activeFake := activeRaw.(*e2eFakeBrowserPage)
	if activeFake.binding.SurfaceID != browserPanelSurfID {
		t.Fatalf("受控浏览器标签 SurfaceID 必须对齐真实面板键 %q，实际=%q", browserPanelSurfID, activeFake.binding.SurfaceID)
	}

	devToolsArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{ActionID: "open_devtools", ResourceID: activeInfo.ID})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, devToolsArgs); err != nil {
		t.Fatalf("open_devtools 调用失败: %v", err)
	}
	h.applyUntil("open_devtools 驱动句柄 ToggleDevTools", func() bool {
		dt, _, _, _ := activeFake.ControlCounts()
		return dt >= 1
	})

	inspectArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: activeInfo.ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, inspectArgs); err != nil {
		t.Fatalf("toggle_inspect 调用失败: %v", err)
	}
	h.applyUntil("toggle_inspect 开启句柄元素检视", func() bool {
		_, _, _, on := activeFake.ControlCounts()
		return on
	})
	activeFake.QueueInspectCapture(&deskweb.InspectCapture{
		URL: "https://origin-b.test/secret", Title: "Origin B Secret", Selector: "#hero-btn",
		Tag: "button", Text: "Run", OuterHTML: "<button id='hero-btn'>Run</button>", Styles: map[string]string{"color": "red"},
	})
	h.applyUntil("PopInspectCapture 回流 inspect_capture 至插件状态", func() bool {
		stateArgs, _ := json.Marshal(pluginapi.WebSurfaceStateRequest{ResourceID: activeInfo.ID})
		resp, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCState, stateArgs)
		if err != nil {
			return false
		}
		var st pluginapi.WebSurfaceStateResponse
		return json.Unmarshal(resp.Result, &st) == nil && st.Inspect != nil && st.Inspect.Selector == "#hero-btn"
	})

	stopLoadArgs, _ := json.Marshal(pluginapi.WebSurfaceNavigateRequest{ResourceID: activeInfo.ID, Op: "stop"})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCNavigate, stopLoadArgs); err != nil {
		t.Fatalf("navigate(stop) 调用失败: %v", err)
	}
	h.applyUntil("navigate(stop) 驱动句柄 StopLoading", func() bool {
		_, sl, _, _ := activeFake.ControlCounts()
		return sl >= 1
	})

	activeFake.SetCrashed(true)
	recoverArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{ActionID: "recover_crash", ResourceID: activeInfo.ID})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, recoverArgs); err != nil {
		t.Fatalf("recover_crash 调用失败: %v", err)
	}
	if _, _, rc, _ := activeFake.ControlCounts(); rc < 1 || activeFake.IsCrashed() {
		t.Fatalf("recover_crash 必须触发句柄 RecoverCrash 并清除崩溃态，rc=%d crashed=%v", rc, activeFake.IsCrashed())
	}

	svc.BrowserManager().SetAgentLock(sid, activeInfo.ID, "点击操作", 1, 1)
	// 未授权插件伪造 web_surface.* 事件否定校验：无 CapBrowser 权限的插件（plume.preview 与未知插件）必须 100% 被拒。
	dtBeforeSpoof, _, _, _ := activeFake.ControlCounts()
	curBrowserSeq := max(uint64(1), h.app.pluginUIMgr.NativeViewMountSeq(browserPanelSurfID))
	for _, spoofID := range []string{webpreview.PluginID, "unknown.untrusted"} {
		h.app.actions.Publish(spoofID, "inst-spoof-1", pluginapi.UIPublishBody{
			SurfaceID: browserPanelSurfID, MountSeq: curBrowserSeq, Event: "web_surface.approval_resolved",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "origin": "https://spoofed-" + spoofID + ".test", "kind": "navigation", "approved": true}),
		})
		h.app.actions.Publish(spoofID, "inst-spoof-1", pluginapi.UIPublishBody{
			SurfaceID: browserPanelSurfID, MountSeq: curBrowserSeq, Event: "web_surface.stop_takeover",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "reason": "spoof"}),
		})
		h.app.actions.Publish(spoofID, "inst-spoof-1", pluginapi.UIPublishBody{
			SurfaceID: browserPanelSurfID, MountSeq: curBrowserSeq, Event: "web_surface.open_devtools",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "tabId": activeInfo.ID}),
		})
	}
	h.settle()
	for _, spoofID := range []string{webpreview.PluginID, "unknown.untrusted"} {
		if svc.BrowserManager().IsOriginApproved(sid, "https://spoofed-"+spoofID+".test") {
			t.Fatalf("未授权插件 %q 伪造的 approval_resolved 不得写入 BrowserManager", spoofID)
		}
	}
	if !svc.BrowserManager().AgentLock(sid).Locked {
		t.Fatal("未授权插件伪造的 stop_takeover 不得释放 BrowserManager Agent 锁")
	}
	if dtAfterSpoof, _, _, _ := activeFake.ControlCounts(); dtAfterSpoof != dtBeforeSpoof {
		t.Fatalf("未授权插件伪造的 open_devtools 不得触发 ToggleDevTools: before=%d after=%d", dtBeforeSpoof, dtAfterSpoof)
	}

	stopTakeoverArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{ActionID: "stop_takeover"})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, stopTakeoverArgs); err != nil {
		t.Fatalf("stop_takeover 调用失败: %v", err)
	}
	h.applyUntil("stop_takeover 释放 BrowserManager Agent 锁", func() bool {
		return !svc.BrowserManager().AgentLock(sid).Locked
	})

	// EventTurnFinished -> OnTurnFinished 清理 turnActive，验证第 4 会话触发 LRU 淘汰最早已完成轮次的会话句柄。
	browserLease := deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: pluginRT.InstanceGen(webbrowser.PluginID)}
	svc.BrowserManager().MarkTurnUsingBrowser(sid)
	// 先刷新 sess2 并再开 2 个新会话，使 sid 成为最久未触碰的第 4 个会话；此时因 turnActive[sid]==true 仍受保护。
	if _, _, err := svc.BrowserManager().ResolveHandle(context.Background(), sess2.ID, sid2Tabs[0].ID, false); err != nil {
		t.Fatalf("刷新 sess2 句柄失败: %v", err)
	}
	for i := range 2 {
		extraSess, err := h.store.Create(context.Background())
		if err != nil {
			t.Fatalf("Create LRU session %d: %v", i+3, err)
		}
		tgt, err := deskweb.ResolveTarget(fmt.Sprintf("https://origin-a.test/lru-%d", i+3), deskweb.PolicyOptions{DataDir: h.app.DataDir})
		if err != nil {
			t.Fatalf("ResolveTarget LRU: %v", err)
		}
		if _, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), browserLease, extraSess.ID, browserPanelSurfID, tgt, true, false); err != nil {
			t.Fatalf("OpenTabWithLease LRU %d: %v", i+3, err)
		}
	}
	if activeFake.IsClosed() {
		t.Fatal("轮次进行中（turnActive==true）的 sid 会话句柄不应被 3 会话 LRU 提前淘汰")
	}
	h.app.publishTurnFinished(sid, "completed")
	if !activeFake.IsClosed() {
		t.Fatal("EventTurnFinished 经 OnTurnFinished 清理 turnActive 后，第 4 会话必须立即按 3 会话 LRU 淘汰 sid 句柄")
	}

	// 浏览器面板弹出真实 SurfaceID：重建 sid 句柄后触发弹出 SyncMount，验证立即销毁旧句柄、撤销旧 plume-local 令牌，且后续重建真正走弹出窗 newWV 工厂。
	_, prePopoutRaw, err := svc.BrowserManager().ResolveHandle(context.Background(), sid, activeInfo.ID, false)
	if err != nil || prePopoutRaw == nil {
		t.Fatalf("弹出前重建 sid 浏览器句柄失败: %v", err)
	}
	prePopoutFake := prePopoutRaw.(*e2eFakeBrowserPage)
	browserSeq := svc.CurrentSurfaceMountSeq(browserLease, browserPanelSurfID)
	browserPagePtr := new(mygo.Page)
	_, browserLocalURL := svc.RegisterLocalHTML(
		deskweb.PageBinding{Lease: browserLease, SessionID: sid, ResourceID: activeInfo.ID, SurfaceID: browserPanelSurfID, MountSeq: browserSeq},
		localHTML2, browserPagePtr, deskweb.PolicyOptions{CWD: cwd2, DataDir: h.app.DataDir},
	)
	reqBrowPre := httptest.NewRequest(http.MethodGet, browserLocalURL, nil)
	reqBrowPre = reqBrowPre.WithContext(deskweb.WithCallerPage(reqBrowPre.Context(), browserPagePtr))
	rrBrowPre := httptest.NewRecorder()
	deskweb.LocalHTMLHandler().ServeHTTP(rrBrowPre, reqBrowPre)
	if rrBrowPre.Code != http.StatusOK {
		t.Fatalf("浏览器面板弹出前 plume-local 应返回 200，实际=%d", rrBrowPre.Code)
	}
	var browserPopoutFactoryHits atomic.Int32
	browserPopoutWV := func(mygo.WebViewOptions) *mygo.WebView {
		browserPopoutFactoryHits.Add(1)
		return nil
	}
	nextBrowserSeq, browserChanged := svc.SyncSurfaceMountSeq(
		browserLease, browserPanelSurfID, true, browserSeq, "popout-browser-win", true, browserPopoutWV,
	)
	if !browserChanged || nextBrowserSeq <= browserSeq {
		t.Fatalf("浏览器面板弹出 SyncMount 应递增 MountSeq: old=%d new=%d changed=%v", browserSeq, nextBrowserSeq, browserChanged)
	}
	if !prePopoutFake.IsClosed() {
		t.Fatal("浏览器面板弹出后旧浏览器句柄必须立即关闭销毁")
	}
	reqBrowPost := httptest.NewRequest(http.MethodGet, browserLocalURL, nil)
	reqBrowPost = reqBrowPost.WithContext(deskweb.WithCallerPage(reqBrowPost.Context(), browserPagePtr))
	rrBrowPost := httptest.NewRecorder()
	deskweb.LocalHTMLHandler().ServeHTTP(rrBrowPost, reqBrowPost)
	if rrBrowPost.Code == http.StatusOK {
		t.Fatalf("浏览器面板弹出后旧 plume-local 令牌必须立即失效，实际=%d", rrBrowPost.Code)
	}
	if _, _, err := svc.BrowserManager().ResolveHandle(context.Background(), sid, activeInfo.ID, false); err != nil {
		t.Fatalf("浏览器弹出后重建标签句柄失败: %v", err)
	}
	if browserPopoutFactoryHits.Load() < 1 {
		t.Fatalf("浏览器面板弹出后新建/解析标签必须走弹出窗 newWV 工厂，hits=%d", browserPopoutFactoryHits.Load())
	}

	// 4. 交互预览创建 -> 离屏预检 -> 发布 -> 打开右侧面板 -> 实时调参（web_surface.tweaks 推送至活页面）。
	chkOut := execContractTool(t, agentReg, sid, "plume.preview/preview", map[string]any{
		"id": "demo-widget", "title": "交互波形", "html": "<h1>wave</h1>", "check": true,
	}, nil)
	if chkOut.IsError || !strings.Contains(chkOut.Content, `"ok":true`) || !strings.Contains(chkOut.Content, "media://") {
		t.Fatalf("预览离屏预检应通过并附带 media:// 截图，got isErr=%v content=%s", chkOut.IsError, chkOut.Content)
	}
	pubOut := execContractTool(t, agentReg, sid, "plume.preview/preview", map[string]any{
		"id": "demo-widget",
	}, nil)
	if pubOut.IsError || !strings.Contains(pubOut.Content, `"published":true`) {
		t.Fatalf("凭预检 ID 发布交互预览失败，got isErr=%v content=%s", pubOut.IsError, pubOut.Content)
	}

	// 从对话流卡片 SurfaceID 发起 move_to_panel，验证宿主强制归一化目标面板 SurfaceID 为 ext:plume.preview:preview-panel。
	cardSurfID := "ext:" + webpreview.PluginID + ":" + webpreview.CardSlotID + ":call-1"
	cardSeq, _ := h.app.pluginUIMgr.EnsureNativeViewMounted(pluginui.NativeViewContext{
		PluginID: webpreview.PluginID, SlotID: webpreview.CardSlotID, SurfaceID: cardSurfID,
		SessionID: sid, Slot: pluginapi.UISlotToolCard,
	})
	moveArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "move_to_panel", ResourceID: "demo-widget", MountSeq: cardSeq,
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webpreview.PluginID, cardSurfID, sid, pluginapi.WebSurfaceRPCAction, moveArgs); err != nil {
		t.Fatalf("对话卡片 move_to_panel 失败: %v", err)
	}
	h.app.web.OpenPreviewArtifact(sid, "demo-widget")
	h.applyUntil("交互预览面板创建并挂载活页面", func() bool {
		_, ok := h.findPanelTab(state.PanelTabKind(previewPanelSurfID))
		return ok &&
			drv.latestPreviewPage("demo-widget") != nil
	})
	h.settle()
	assertReactiveClean(t, h.tester, "交互预览面板挂载")

	livePreview := drv.latestPreviewPage("demo-widget")
	if livePreview == nil || livePreview.IsDestroyed() {
		t.Fatal("期望获得活交互预览页面句柄")
	}
	if livePreview.binding.SurfaceID != previewPanelSurfID {
		t.Fatalf("move_to_panel 后活预览页 SurfaceID 必须归一化为 %q，实际=%q", previewPanelSurfID, livePreview.binding.SurfaceID)
	}

	// 授权页面注册调参 Schema 后发起 web_surface.tweaks，验证实时推入活页 EvalContext。
	tweakSchema := map[string]any{
		"groups": []map[string]any{{
			"id": "g1", "title": "Params",
			"controls": []map[string]any{{"key": "gain", "label": "Gain", "type": "slider", "value": 0.5, "min": 0, "max": 1, "step": 0.1}},
		}},
	}
	if rr := postPreviewBridge(t, "demo-widget", "tweak", map[string]any{"schema": tweakSchema}, livePreview.Page()); rr.Code != http.StatusOK {
		t.Fatalf("授权活页注册 tweak 应返回 200，实际=%d body=%s", rr.Code, rr.Body.String())
	}
	previewLease := deskweb.Lease{PluginID: webpreview.PluginID, InstanceGen: pluginRT.InstanceGen(webpreview.PluginID)}
	surfID := previewPanelSurfID
	oldSeq := svc.CurrentSurfaceMountSeq(previewLease, surfID)
	tweakArgs, _ := json.Marshal(pluginapi.WebSurfaceTweaksRequest{
		ResourceID: "demo-widget",
		MountSeq:   oldSeq,
		Values:     map[string]any{"gain": 0.75},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webpreview.PluginID, surfID, sid, pluginapi.WebSurfaceRPCTweaks, tweakArgs); err != nil {
		t.Fatalf("web_surface.tweaks 实时调参调用失败: %v", err)
	}
	foundLiveTweak := false
	for _, code := range livePreview.EvalHistory() {
		if strings.Contains(code, "gain") && strings.Contains(code, "0.75") {
			foundLiveTweak = true
			break
		}
	}
	if !foundLiveTweak {
		t.Fatalf("活预览页面未收到实时调参推送，evalHistory=%v", livePreview.EvalHistory())
	}

	// 5. 通过真实 deviceWebSurfaceDeps().SyncMount 弹出预览面板真实 SurfaceID -> 旧句柄立即销毁，旧 MountSeq 回调与旧页面 Bridge 请求 100% 拒收。
	oldPage := livePreview.Page()
	var previewPopoutFactoryHits atomic.Int32
	previewPopoutWV := func(mygo.WebViewOptions) *mygo.WebView {
		previewPopoutFactoryHits.Add(1)
		return nil
	}
	newSeq, changed := svc.SyncSurfaceMountSeq(previewLease, previewPanelSurfID, true, oldSeq, "popout-win-1", true, previewPopoutWV)
	if !changed || newSeq <= oldSeq {
		t.Fatalf("移窗 SyncSurfaceMountSeq 应递增 MountSeq: old=%d new=%d changed=%v", oldSeq, newSeq, changed)
	}
	h.app.pluginUIMgr.SyncNativeViewMountSeq(surfID, "popout-win-1", newSeq)
	if !livePreview.IsDestroyed() {
		t.Fatal("移窗递增 MountSeq 后旧预览页面句柄必须立即销毁")
	}
	// 通知插件侧同步新 MountSeq 后，再携带旧 MountSeq 发起 state RPC 必须 100% 被拒（宿主与插件双层门禁）。
	syncArgs, _ := json.Marshal(pluginapi.WebSurfaceSyncMountRequest{
		ResourceID: "demo-widget", MountSeq: newSeq, WindowID: "popout-win-1", Popout: true, IsPanel: true, Visible: true, Focused: true,
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webpreview.PluginID, surfID, sid, pluginapi.WebSurfaceRPCSyncMount, syncArgs); err != nil {
		t.Fatalf("同步新 MountSeq 失败: %v", err)
	}
	staleArgs, _ := json.Marshal(pluginapi.WebSurfaceStateRequest{ResourceID: "demo-widget", MountSeq: oldSeq})
	if _, err := invokeWebSurfaceTestRPC(t, h, webpreview.PluginID, surfID, sid, pluginapi.WebSurfaceRPCState, staleArgs); err == nil {
		t.Fatal("旧 MountSeq 发起的 web_surface.state 回调必须 100% 被拒")
	}
	if instGen, _, _, idErr := h.app.pluginUIMgr.WaitSurfaceIdentity(context.Background(), webpreview.PluginID, surfID); idErr == nil {
		if _, err := h.app.pluginUIMgr.InvokeUIRPCSync(context.Background(), webpreview.PluginID, instGen, oldSeq, pluginapi.UIRPCRequest{
			SurfaceID: surfID, Method: pluginapi.WebSurfaceRPCState, SessionID: sid, Args: staleArgs,
		}); err == nil {
			t.Fatal("宿主 InvokeUIRPC 必须拒绝落后于活跃挂载的旧 MountSeq")
		}
	}
	if rr := postPreviewBridge(t, "demo-widget", "state", map[string]any{"state": map[string]any{"stale": true}}, oldPage); rr.Code != http.StatusForbidden {
		t.Fatalf("旧 MountSeq 页面发起的 Bridge 请求必须返回 403，实际=%d", rr.Code)
	}

	// 6. 错页 Bridge 请求 100% 拒绝（HTTP 403），仅新代际绑定页放行（HTTP 200），且弹出重建走弹出窗 newWV 工厂。
	newHandle, err := svc.PreviewHost().MoveToPanel(context.Background(), previewLease, sid, surfID, "demo-widget")
	if err != nil || newHandle == nil {
		t.Fatalf("新 MountSeq 移入面板重建活页失败: %v", err)
	}
	if previewPopoutFactoryHits.Load() < 1 {
		t.Fatalf("预览面板弹出重建必须走弹出窗 newWV 工厂，hits=%d", previewPopoutFactoryHits.Load())
	}
	wrongPage := new(mygo.Page)
	if rr := postPreviewBridge(t, "demo-widget", "state", map[string]any{"state": map[string]any{"evil": 1}}, wrongPage); rr.Code != http.StatusForbidden {
		t.Fatalf("错页 Bridge 请求必须返回 403，实际=%d", rr.Code)
	}
	if rr := postPreviewBridge(t, "demo-widget", "state", map[string]any{"state": map[string]any{"anon": 1}}, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("无 CallerPage 的 Bridge 请求必须返回 403，实际=%d", rr.Code)
	}
	if rr := postPreviewBridge(t, "demo-widget", "state", map[string]any{"state": map[string]any{"ok": 2}}, newHandle.Page()); rr.Code != http.StatusOK {
		t.Fatalf("新 MountSeq 授权页面 Bridge 请求应返回 200，实际=%d body=%s", rr.Code, rr.Body.String())
	}

	// 7. 租约退出精准隔离销毁：仅销毁匹配租约的预览句柄、浏览器标签与 plume-local 令牌，绝不误伤其他活跃租约。
	localDir := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(localDir); err == nil {
		localDir = realDir
	}
	htmlA := filepath.Join(localDir, "a.html")
	htmlB := filepath.Join(localDir, "b.html")
	if err := os.WriteFile(htmlA, []byte("<h1>A</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(htmlB, []byte("<h1>B</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherLease := deskweb.Lease{PluginID: "other.web", InstanceGen: 1}
	svc.RegisterLease(otherLease)
	otherSnap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), otherLease, deskweb.PreviewCreateRequest{
		SessionID: sid, Title: "Other Preview", HTML: "<h1>other</h1>",
	})
	if err != nil {
		t.Fatalf("创建对照租约预览失败: %v", err)
	}
	otherHandle, err := svc.PreviewHost().ActivateInChat(context.Background(), otherLease, sid, "other-surf", otherSnap.ID)
	if err != nil || otherHandle == nil {
		t.Fatalf("激活对照租约预览失败: %v", err)
	}
	otherSeq := svc.CurrentSurfaceMountSeq(otherLease, "other-surf")
	polOpts := deskweb.PolicyOptions{CWD: localDir, DataDir: h.app.DataDir}
	tgtA, err := deskweb.ResolveTarget(htmlA, polOpts)
	if err != nil {
		t.Fatalf("ResolveTarget htmlA: %v", err)
	}
	tgtB, err := deskweb.ResolveTarget(htmlB, polOpts)
	if err != nil {
		t.Fatalf("ResolveTarget htmlB: %v", err)
	}
	tabPrev, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), previewLease, sid, surfID, tgtA, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease previewLease: %v", err)
	}
	tabOther, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), otherLease, sid, "other-surf", tgtB, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease otherLease: %v", err)
	}
	tokPreview, urlPreview := svc.RegisterLocalHTML(
		deskweb.PageBinding{Lease: previewLease, SessionID: sid, ResourceID: tabPrev.ID, SurfaceID: surfID, MountSeq: newSeq},
		htmlA, newHandle.Page(), polOpts,
	)
	tokOther, urlOther := svc.RegisterLocalHTML(
		deskweb.PageBinding{Lease: otherLease, SessionID: sid, ResourceID: tabOther.ID, SurfaceID: "other-surf", MountSeq: otherSeq},
		htmlB, otherHandle.Page(), polOpts,
	)
	if tokPreview == "" || tokOther == "" {
		t.Fatalf("应签发 plume-local 令牌: tokPreview=%q tokOther=%q", tokPreview, tokOther)
	}

	svc.RevokeLease(previewLease)
	if !newHandle.IsDestroyed() {
		t.Fatal("撤销 previewLease 后其预览页面句柄必须立即销毁")
	}
	if otherHandle.IsDestroyed() {
		t.Fatal("撤销 previewLease 严禁误伤其他活跃租约的页面句柄")
	}
	if _, alive := svc.BrowserManager().TabInfoByID(sid, tabOther.ID); !alive {
		t.Fatal("撤销 previewLease 严禁误伤其他活跃租约的浏览器标签页")
	}
	reqRevoked := httptest.NewRequest(http.MethodGet, urlPreview, nil)
	reqRevoked = reqRevoked.WithContext(deskweb.WithCallerPage(reqRevoked.Context(), newHandle.Page()))
	rrRevoked := httptest.NewRecorder()
	deskweb.LocalHTMLHandler().ServeHTTP(rrRevoked, reqRevoked)
	if rrRevoked.Code == http.StatusOK {
		t.Fatalf("撤销租约后的 plume-local 令牌必须失效，实际=%d", rrRevoked.Code)
	}
	reqOther := httptest.NewRequest(http.MethodGet, urlOther, nil)
	reqOther = reqOther.WithContext(deskweb.WithCallerPage(reqOther.Context(), otherHandle.Page()))
	rrOther := httptest.NewRecorder()
	deskweb.LocalHTMLHandler().ServeHTTP(rrOther, reqOther)
	if rrOther.Code != http.StatusOK {
		t.Fatalf("对照活跃租约的 plume-local 令牌必须保持 200，实际=%d body=%s", rrOther.Code, rrOther.Body.String())
	}

	assertReactiveClean(t, h.tester, "TestWebSurfacesHeadlessEndToEnd 终态")
}

func TestWebInspectPollerExitsOnTabCloseAndInstanceStop(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://inspect-leak.test/p1", "Inspect P1", "BODY_1")
	drv.setPage("https://inspect-leak.test/p2", "Inspect P2", "BODY_2")
	pluginRT, svc := attachWebSurfacesRuntime(t, h, drv)

	// 前缀防御回归：若 defaultSlotID 已带 ext: 前缀不得双拼 ext:pid:ext:...。
	if got := h.app.web.PanelSurfaceID("unknown.plugin", "ext:unknown.plugin:panel"); got != "ext:unknown.plugin:panel" {
		t.Fatalf("PanelSurfaceID 不得双拼 ext: 前缀，got=%q", got)
	}

	sess := seedTestSession(t, h, "检视协程防泄漏会话", nil)
	h.app.sessions.OpenSession(sess.ID)
	waitSessionLoaded(t, h, sess.ID)
	sid := sess.ID
	browserPanelSurfID := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID

	type pollerSnap struct {
		meta webops.WebInspectPollerMeta
		done <-chan struct{}
	}
	waitPollerEntry := func(label string) pollerSnap {
		t.Helper()
		var got pollerSnap
		h.applyUntil(label, func() bool {
			meta, done, ok := h.app.web.InspectPollerSnapshot(sid)
			if !ok {
				return false
			}
			got = pollerSnap{meta: meta, done: done}
			return true
		})
		return got
	}
	assertPollerExited := func(label string, entry pollerSnap) {
		t.Helper()
		select {
		case <-entry.done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s：检视轮询协程未退出（存在 goroutine 泄漏）", label)
		}
		if _, _, still := h.app.web.InspectPollerSnapshot(sid); still {
			t.Fatalf("%s：InspectPollerSnapshot 未清空", label)
		}
	}

	// 打开链接可在首帧渲染前创建标签。等真实面板把宿主序号同步到当前挂载后再模拟用户操作。
	waitPanel := func() {
		t.Helper()
		h.applyUntil("浏览器面板和 WebView 宿主挂载一致", func() bool {
			h.tester.Frame()
			_, generation, seq, _, active := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
			lease := h.app.web.WebLease(webbrowser.PluginID)
			gen, ok := pluginruntime.ParseInstanceGenTag(webbrowser.PluginID, generation)
			return active && ok && gen == lease.InstanceGen && seq > 0 && svc.CurrentSurfaceMountSeq(lease, browserPanelSurfID) == seq
		})
	}

	// 1. 开启元素检视后直接关闭标签页 -> 立即取消并退出轮询协程，webInspectCancels 清空。
	if err := h.app.actions.OpenURL("https://inspect-leak.test/p1", sid, false); err != nil {
		t.Fatalf("routeOpenURL p1: %v", err)
	}
	var tabs []deskweb.TabInfo
	h.applyUntil("等待 p1 标签页创建", func() bool {
		tabs = svc.BrowserManager().ListTabs(sid)
		return len(tabs) > 0
	})
	waitPanel()
	toggleArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: tabs[0].ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, toggleArgs); err != nil {
		t.Fatalf("toggle_inspect(p1): %v", err)
	}
	entryClose := waitPollerEntry("p1 检视轮询启动")

	closeArgs, _ := json.Marshal(pluginapi.WebSurfaceNavigateRequest{ResourceID: tabs[0].ID, Op: "close_tab"})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCNavigate, closeArgs); err != nil {
		t.Fatalf("close_tab(p1): %v", err)
	}
	assertPollerExited("关闭标签页后", entryClose)

	// 2. 开启元素检视后插件实例停止（SetPluginEnabled(false) 触发 OnInstanceStopped + OnPluginDisabled）-> 轮询协程立即退出且 webInspectCancels 清空。
	if err := h.app.actions.OpenURL("https://inspect-leak.test/p2", sid, false); err != nil {
		t.Fatalf("routeOpenURL p2: %v", err)
	}
	var tabs2 []deskweb.TabInfo
	h.applyUntil("等待 p2 标签页创建", func() bool {
		tabs2 = svc.BrowserManager().ListTabs(sid)
		return len(tabs2) > 0
	})
	waitPanel()
	toggleArgs2, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: tabs2[0].ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, toggleArgs2); err != nil {
		t.Fatalf("toggle_inspect(p2): %v", err)
	}
	entryStop := waitPollerEntry("p2 检视轮询启动")

	if err := pluginRT.SetPluginEnabled(context.Background(), webbrowser.PluginID, false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	assertPollerExited("插件实例停止后", entryStop)

	// 3. 重新启用后快速重载（genOld -> genNew）：旧实例迟到停止通知不得误杀新实例正在运行的检视轮询与新标签页。
	if err := pluginRT.SetPluginEnabled(context.Background(), webbrowser.PluginID, true); err != nil {
		t.Fatalf("SetPluginEnabled(true): %v", err)
	}
	if err := h.app.actions.OpenURL("https://inspect-leak.test/p1", sid, false); err != nil {
		t.Fatalf("re-enabled routeOpenURL p1: %v", err)
	}
	var genOld uint64
	h.applyUntil("等待重新启用后的 genOld 运行就绪", func() bool {
		genOld = pluginRT.InstanceGen(webbrowser.PluginID)
		return genOld > 0 && len(svc.BrowserManager().ListTabs(sid)) > 0
	})
	tabsOld := svc.BrowserManager().ListTabs(sid)
	waitPanel()
	toggleOld, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: tabsOld[0].ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, toggleOld); err != nil {
		t.Fatalf("toggle_inspect(genOld): %v", err)
	}
	entryOld := waitPollerEntry("genOld 检视轮询启动")

	// 重启换代到 genNew 并重新打开标签与启动检视轮询。
	if err := pluginRT.Host().RestartPlugin(context.Background(), webbrowser.PluginID); err != nil {
		t.Fatalf("RestartPlugin(browser): %v", err)
	}
	assertPollerExited("genOld 实例重启停止后", entryOld)

	if err := h.app.actions.OpenURL("https://inspect-leak.test/p2", sid, false); err != nil {
		t.Fatalf("genNew routeOpenURL p2: %v", err)
	}
	var genNew uint64
	h.applyUntil("等待 genNew 运行就绪并挂载面板", func() bool {
		h.tester.Frame()
		genNew = pluginRT.InstanceGen(webbrowser.PluginID)
		_, genTag, _, _, active := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		parsed, ok := pluginruntime.ParseInstanceGenTag(webbrowser.PluginID, genTag)
		return genNew > genOld && active && ok && parsed == genNew && len(svc.BrowserManager().ListTabs(sid)) > 0
	})
	tabsNew := svc.BrowserManager().ListTabs(sid)
	waitPanel()
	toggleNew, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		ActionID: "toggle_inspect", ResourceID: tabsNew[0].ID, Params: map[string]string{"active": "true"},
	})
	if _, err := invokeWebSurfaceTestRPC(t, h, webbrowser.PluginID, browserPanelSurfID, sid, pluginapi.WebSurfaceRPCAction, toggleNew); err != nil {
		t.Fatalf("toggle_inspect(genNew): %v", err)
	}
	entryNew := waitPollerEntry("genNew 检视轮询启动")
	if entryNew.meta.InstanceGen != genNew {
		t.Fatalf("genNew 检视轮询应绑定精确代际 %d，got=%d", genNew, entryNew.meta.InstanceGen)
	}

	// 模拟旧实例 genOld 迟到停止通知在 genNew 打开新页面后才到达：绝不得杀掉 genNew 的检视、面板与标签页。
	h.app.web.CancelInspectPollersByInstance(webbrowser.PluginID, genOld)
	h.app.pluginUIMgr.ClearNativeMounts(webbrowser.PluginID, genOld, genNew)
	svc.RevokeLease(deskweb.Lease{PluginID: webbrowser.PluginID, InstanceGen: genOld})
	select {
	case <-entryNew.done:
		t.Fatal("旧实例 genOld 迟到停止不得误杀 genNew 正在运行的检视轮询")
	default:
	}
	if _, _, ok := h.app.web.InspectPollerSnapshot(sid); !ok {
		t.Fatal("旧实例 genOld 迟到停止后 genNew 的检视条目应继续保留")
	}
	if len(svc.BrowserManager().ListTabs(sid)) == 0 {
		t.Fatal("旧实例 genOld 迟到停止不得关闭 genNew 的活跃标签页")
	}
	if _, curGenTag, _, _, alive := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID); !alive || curGenTag != fmt.Sprintf("inst:%s:%d", webbrowser.PluginID, genNew) {
		t.Fatalf("旧实例 genOld 迟到停止不得拆除 genNew 的原生面板: alive=%v gen=%q", alive, curGenTag)
	}

	// 最后整插件停用：genNew 检视协程与全部标签页均彻底释放。
	if err := pluginRT.SetPluginEnabled(context.Background(), webbrowser.PluginID, false); err != nil {
		t.Fatalf("final SetPluginEnabled(false): %v", err)
	}
	assertPollerExited("最终整插件停用后", entryNew)
	if rem := svc.BrowserManager().ListTabs(sid); len(rem) != 0 {
		t.Fatalf("整插件停用后浏览器标签应全部清空，got=%d", len(rem))
	}
}

func TestWebSurfacesPoolCapsAnd120fpsChatScrollBudget(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	pluginRT, svc := attachWebSurfacesRuntime(t, h, drv)

	// 1. 构造 >=200 条消息的长对话会话并打开（真实多段文本确保虚拟列表行程远超 80 帧采样跨度）。
	const totalMessages = 220
	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, totalMessages)
	for i := range totalMessages {
		role := llm.RoleUser
		text := fmt.Sprintf("长对话压测用户消息 #%03d：验证高密度对话流与活交互预览共存时的 120fps 滚动预算。\n请核查虚拟列表复用、静帧海报回落与零整树重建。", i)
		if i%2 == 1 {
			role = llm.RoleAssistant
			text = fmt.Sprintf("### 长对话压测助手回复 #%03d\n\n包含常规段落文本与稳定性校验标记 `frame-check-%03d`，用于验证 220 条消息持续高频滚屏时的单帧渲染预算。\n\n- 校验对话卡片活池上限 <= 4\n- 校验面板活池上限 <= 6", i, i)
		}
		msgs = append(msgs, llm.Message{
			Role:      role,
			Content:   []llm.Content{{Type: "text", Text: text}},
			Timestamp: now - int64((totalMessages-i)*1000),
		})
	}
	sess := seedTestSession(t, h, "120fps 长对话与 WebView 池压测", msgs)
	h.app.sessions.OpenSession(sess.ID)
	waitSessionLoaded(t, h, sess.ID)
	sid := sess.ID

	// 2. 连续激活 >=8 张对话流卡片（10 张）与 >=8 个面板预览（9 个），全程硬断言池上限 4 / 6 且淘汰句柄已销毁并拍静帧。
	lease := deskweb.Lease{PluginID: webpreview.PluginID, InstanceGen: pluginRT.InstanceGen(webpreview.PluginID)}
	svc.RegisterLease(lease)

	const totalChatCards = 10
	chatIDs := make([]string, totalChatCards)
	chatHandles := make([]deskweb.PageHandle, totalChatCards)
	for i := range totalChatCards {
		snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, deskweb.PreviewCreateRequest{
			SessionID: sid, Title: fmt.Sprintf("ChatCard-%d", i), HTML: fmt.Sprintf("<h1>chat-%d</h1>", i),
		})
		if err != nil {
			t.Fatalf("create chat preview %d: %v", i, err)
		}
		chatIDs[i] = snap.ID
		ph, err := svc.PreviewHost().ActivateInChat(context.Background(), lease, sid, "chat-card:"+snap.ID, snap.ID)
		if err != nil || ph == nil {
			t.Fatalf("ActivateInChat %d: %v", i, err)
		}
		chatHandles[i] = ph
		st := svc.PoolStats()
		if st.ActiveChatCards > deskweb.MaxActiveChatCardWebViews || st.ActiveChatCards > 4 {
			t.Fatalf("激活第 %d 张对话卡片后 ActiveChatCards=%d 超过硬上限 4", i+1, st.ActiveChatCards)
		}
	}
	for i := range totalChatCards - deskweb.MaxActiveChatCardWebViews {
		if !chatHandles[i].IsDestroyed() {
			t.Fatalf("超限淘汰的对话卡片句柄 #%d 未被销毁", i)
		}
		if len(svc.PreviewHost().PosterPNG(chatIDs[i])) == 0 {
			t.Fatalf("超限淘汰的对话卡片 #%d 缺少静帧海报 PNG", i)
		}
	}

	const totalPanels = 9
	panelIDs := make([]string, totalPanels)
	panelHandles := make([]deskweb.PageHandle, totalPanels)
	for i := range totalPanels {
		snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, deskweb.PreviewCreateRequest{
			SessionID: sid, Title: fmt.Sprintf("PanelPreview-%d", i), HTML: fmt.Sprintf("<h1>panel-%d</h1>", i),
		})
		if err != nil {
			t.Fatalf("create panel preview %d: %v", i, err)
		}
		panelIDs[i] = snap.ID
		ph, err := svc.PreviewHost().MoveToPanel(context.Background(), lease, sid, "panel-surf:"+snap.ID, snap.ID)
		if err != nil || ph == nil {
			t.Fatalf("MoveToPanel %d: %v", i, err)
		}
		panelHandles[i] = ph
		st := svc.PoolStats()
		if st.ActivePanels > deskweb.MaxActivePanelWebViews || st.ActivePanels > 6 {
			t.Fatalf("激活第 %d 个面板预览后 ActivePanels=%d 超过硬上限 6", i+1, st.ActivePanels)
		}
	}
	for i := range totalPanels - deskweb.MaxActivePanelWebViews {
		if !panelHandles[i].IsDestroyed() {
			t.Fatalf("超限淘汰的面板句柄 #%d 未被销毁", i)
		}
		if len(svc.PreviewHost().PosterPNG(panelIDs[i])) == 0 {
			t.Fatalf("超限淘汰的面板 #%d 缺少静帧海报 PNG", i)
		}
	}

	// 3. 打开右侧活交互预览面板，在 1600x900 视口内对 220 条消息主对话流执行稳态预热与高频滚屏采样 >=60 帧（80 帧）。
	h.app.web.OpenPreviewArtifact(sid, panelIDs[totalPanels-1])
	h.applyUntil("右侧活预览面板就绪", func() bool {
		_, ok := h.findPanelTab("ext:" + webpreview.PluginID + ":" + webpreview.PanelSlotID)
		return h.app.panelCtrl.IsPanelOpen() && ok
	})
	h.settle()

	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	if vp == nil || !vp.ListEl.Valid() {
		t.Fatal("主对话流虚拟列表未挂载")
	}
	initListEl := vp.ListEl
	scrollPt := vp.ListEl.Bounds().Center()
	if scrollPt.X <= 0 || scrollPt.Y <= 0 {
		scrollPt = ui.Point{X: 520, Y: 450}
	}
	// 完整往返预热使字形图集与布局缓存收敛至生产常驻稳态。
	for i := range 80 {
		dy := float32(-90)
		if i >= 40 {
			dy = 90
		}
		h.tester.Scroll(scrollPt, 0, dy)
		h.tester.Frame()
	}

	const sampleFrames = 80
	durations := make([]time.Duration, 0, sampleFrames)
	movedSteps := 0
	for i := range sampleFrames {
		dy := float32(-90)
		if i >= sampleFrames/2 {
			dy = 90
		}
		beforeY := vp.ScrollState.Y()
		start := time.Now()
		h.tester.Scroll(scrollPt, 0, dy)
		h.tester.Frame()
		durations = append(durations, time.Since(start))
		if delta := vp.ScrollState.Y() - beforeY; delta > 0.5 || delta < -0.5 {
			movedSteps++
		}
		if vp.ListEl != initListEl {
			t.Fatalf("第 %d 帧滚动期间重建了对话流 ui.List", i)
		}
	}
	if movedSteps < sampleFrames/2 {
		t.Fatalf("滚动采样空测告警：%d 帧仅有效移动 %d 步 (y=%.1f maxY=%.1f)", sampleFrames, movedSteps, vp.ScrollState.Y(), vp.ScrollState.MaxY())
	}

	sorted := slices.Clone(durations)
	slices.Sort(sorted)
	p50 := sorted[len(sorted)/2]
	p95Idx := (len(sorted)*95 + 99) / 100
	if p95Idx >= len(sorted) {
		p95Idx = len(sorted) - 1
	}
	p95 := sorted[p95Idx]
	p99Idx := (len(sorted)*99 + 99) / 100
	if p99Idx >= len(sorted) {
		p99Idx = len(sorted) - 1
	}
	p99 := sorted[p99Idx]
	maxDur := sorted[len(sorted)-1]
	finalStats := svc.PoolStats()

	t.Logf(
		"120fps chat scroll benchmark (%d messages, %d frames, live preview active): P50=%v P95=%v P99=%v Max=%v PoolStats={chat:%d/%d panel:%d/%d}",
		totalMessages, sampleFrames, p50, p95, p99, maxDur,
		finalStats.ActiveChatCards, finalStats.MaxChatCards, finalStats.ActivePanels, finalStats.MaxPanels,
	)

	if finalStats.ActiveChatCards > 4 || finalStats.ActivePanels > 6 {
		t.Fatalf("池占用超过硬上限: %+v", finalStats)
	}
	const budget120fps = 8330 * time.Microsecond
	if p95 > budget120fps {
		t.Fatalf("120fps 对话流高频滚动 P95=%v 超出 8.33ms 硬预算 (P50=%v P99=%v Max=%v)", p95, p50, p99, maxDur)
	}
	assertReactiveClean(t, h.tester, "TestWebSurfacesPoolCapsAnd120fpsChatScrollBudget 终态")
}

func TestWebPublishStaleGenerationAndMountSeqRejected(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://origin-a.test/home", "Origin A Home", "HOME")
	_, svc := attachWebSurfacesRuntime(t, h, drv)

	sess := seedTestSession(t, h, "Web 越权回写代际校验", nil)
	h.app.sessions.OpenSession(sess.ID)
	waitSessionLoaded(t, h, sess.ID)
	sid := sess.ID

	browserPanelSurfID := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	if err := h.app.actions.OpenURL("https://origin-a.test/home", sid, false); err != nil {
		t.Fatalf("打开受控浏览器页失败: %v", err)
	}
	var activeGen string
	var activeSeq uint64
	h.applyUntil("等待浏览器面板提交挂载并取得活跃代际与序号", func() bool {
		pid, gen, seq, isNative, ok := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		if !ok || !isNative || pid != webbrowser.PluginID || gen == "" || seq == 0 {
			return false
		}
		if len(svc.BrowserManager().ListTabs(sid)) == 0 {
			return false
		}
		activeGen, activeSeq = gen, seq
		return true
	})
	tabs := svc.BrowserManager().ListTabs(sid)
	_, rawHandle, err := svc.BrowserManager().ResolveHandle(context.Background(), sid, tabs[0].ID, false)
	if err != nil || rawHandle == nil {
		t.Fatalf("获取浏览器句柄失败: err=%v", err)
	}
	activeFake := rawHandle.(*e2eFakeBrowserPage)
	svc.BrowserManager().SetAgentLock(sid, tabs[0].ID, "点击操作", 1, 1)
	dtBefore, _, _, _ := activeFake.ControlCounts()

	// 即使以已启用且具备 CapBrowser 的真实 plume.browser 身份发事件，
	// 只要实例代际过期、代际为空、MountSeq 错配或表面未挂载，都必须被拒写。
	invalidCases := []struct {
		name   string
		gen    string
		surfID string
		seq    uint64
		origin string
	}{
		{name: "stale-gen", gen: "inst:plume.browser:9999", surfID: browserPanelSurfID, seq: activeSeq, origin: "https://stale-gen.test"},
		{name: "empty-gen", gen: "", surfID: browserPanelSurfID, seq: activeSeq, origin: "https://empty-gen.test"},
		{name: "wrong-seq", gen: activeGen, surfID: browserPanelSurfID, seq: activeSeq + 1, origin: "https://wrong-seq.test"},
		{name: "zero-seq", gen: activeGen, surfID: browserPanelSurfID, seq: 0, origin: "https://zero-seq.test"},
		{name: "unmounted-surface", gen: activeGen, surfID: "ext:plume.browser:unmounted", seq: activeSeq, origin: "https://unmounted.test"},
	}
	for _, tc := range invalidCases {
		h.app.actions.Publish(webbrowser.PluginID, tc.gen, pluginapi.UIPublishBody{
			SurfaceID: tc.surfID, MountSeq: tc.seq, Event: "web_surface.approval_resolved",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "origin": tc.origin, "kind": "navigation", "approved": true}),
		})
		h.app.actions.Publish(webbrowser.PluginID, tc.gen, pluginapi.UIPublishBody{
			SurfaceID: tc.surfID, MountSeq: tc.seq, Event: "web_surface.stop_takeover",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "reason": tc.name}),
		})
		h.app.actions.Publish(webbrowser.PluginID, tc.gen, pluginapi.UIPublishBody{
			SurfaceID: tc.surfID, MountSeq: tc.seq, Event: "web_surface.open_devtools",
			Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "tabId": tabs[0].ID}),
		})
	}
	h.settle()
	for _, tc := range invalidCases {
		if svc.BrowserManager().IsOriginApproved(sid, tc.origin) {
			t.Fatalf("非法用例 %s 不得写入 BrowserManager 审批表", tc.name)
		}
	}
	if !svc.BrowserManager().AgentLock(sid).Locked {
		t.Fatal("旧代际/错序号/未挂载表面的 stop_takeover 不得释放 Agent 锁")
	}
	if dtAfter, _, _, _ := activeFake.ControlCounts(); dtAfter != dtBefore {
		t.Fatalf("旧代际/错序号/未挂载表面的 open_devtools 不得触发 ToggleDevTools: before=%d after=%d", dtBefore, dtAfter)
	}

	// 合法活跃代际与精确 MountSeq 的事件应正常生效。
	h.app.actions.Publish(webbrowser.PluginID, activeGen, pluginapi.UIPublishBody{
		SurfaceID: browserPanelSurfID, MountSeq: activeSeq, Event: "web_surface.approval_resolved",
		Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "origin": "https://valid-live.test", "kind": "navigation", "approved": true}),
	})
	h.app.actions.Publish(webbrowser.PluginID, activeGen, pluginapi.UIPublishBody{
		SurfaceID: browserPanelSurfID, MountSeq: activeSeq, Event: "web_surface.stop_takeover",
		Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "reason": "valid_live"}),
	})
	if !svc.BrowserManager().IsOriginApproved(sid, "https://valid-live.test") {
		t.Fatal("合法活跃代际与精确 MountSeq 的 approval_resolved 应正常写入 BrowserManager")
	}
	if svc.BrowserManager().AgentLock(sid).Locked {
		t.Fatal("合法活跃代际与精确 MountSeq 的 stop_takeover 应正常释放 Agent 锁")
	}

	// 快速重载换代后：原 activeGen/activeSeq 的迟到事件必须被丢弃，而新代际事件正常生效。
	pluginRT := h.app.pluginRT.Load()
	if err := pluginRT.Host().RestartPlugin(context.Background(), webbrowser.PluginID); err != nil {
		t.Fatalf("RestartPlugin for hot reload: %v", err)
	}
	if err := h.app.actions.OpenURL("https://origin-a.test/home", sid, false); err != nil {
		t.Fatalf("重载后打开受控浏览器页失败: %v", err)
	}
	var nextGen string
	var nextSeq uint64
	h.applyUntil("等待重载后新代际面板提交挂载", func() bool {
		h.tester.Frame()
		pid, gen, seq, isNative, ok := h.app.pluginUIMgr.ActiveSurfaceIdentity(browserPanelSurfID)
		if !ok || !isNative || pid != webbrowser.PluginID || gen == "" || gen == activeGen || seq == 0 {
			return false
		}
		nextGen, nextSeq = gen, seq
		return len(svc.BrowserManager().ListTabs(sid)) > 0
	})
	h.app.actions.Publish(webbrowser.PluginID, activeGen, pluginapi.UIPublishBody{
		SurfaceID: browserPanelSurfID, MountSeq: activeSeq, Event: "web_surface.approval_resolved",
		Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "origin": "https://late-gen1.test", "kind": "navigation", "approved": true}),
	})
	if svc.BrowserManager().IsOriginApproved(sid, "https://late-gen1.test") {
		t.Fatal("快速重载后旧代际迟到 approval_resolved 不得写入 BrowserManager")
	}
	h.app.actions.Publish(webbrowser.PluginID, nextGen, pluginapi.UIPublishBody{
		SurfaceID: browserPanelSurfID, MountSeq: nextSeq, Event: "web_surface.approval_resolved",
		Payload: mustMarshalJSON(t, map[string]any{"sessionId": sid, "origin": "https://live-gen2.test", "kind": "navigation", "approved": true}),
	})
	if !svc.BrowserManager().IsOriginApproved(sid, "https://live-gen2.test") {
		t.Fatal("快速重载后新代际精确 MountSeq 的 approval_resolved 应正常写入 BrowserManager")
	}
}
