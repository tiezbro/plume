// protocol_test.go 覆盖 plume-plugin-ui:// 内存协议处理器与 window.plume Bridge 注入的无头安全回归测试：
// 正常 HTML 静态加载与主题/Bridge 注入、跨页与伪造 CallerPage 403 拒绝、路径穿越与非白名单 404、
// 严格 CSP 与防嗅探头校验、POST /__plume_bridge 256 KiB 限体与错误映射、GET /__plume_file 越权/软链/限体/安全 MIME
// 以及 EscapeScriptLiteral 防 </script>、<!--、-->、U+2028/U+2029 逃逸验证。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type stubBridgeReceiver struct {
	authorizedPages map[string]*mygo.Page
	stagedFiles     map[string]string
	themeCSS        string
	docFiles        map[string]string
	mediaFiles      map[string]struct{ path, mime string }
	gestureToken    string
	gestureErr      error
	bridgeFn        func(ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error)
	stagedHits      int
	bridgeHits      int
	gestureHits     int
}

func (s *stubBridgeReceiver) pageKey(pluginID, surfaceID string) string {
	return pluginID + "/" + surfaceID
}

func (s *stubBridgeReceiver) AuthorizeCallerPage(pluginID, surfaceID string, caller *mygo.Page) bool {
	if caller == nil {
		return false
	}
	want, ok := s.authorizedPages[s.pageKey(pluginID, surfaceID)]
	return ok && want == caller
}

func (s *stubBridgeReceiver) ResolveStagedFile(pluginID, surfaceID, relPath string) (string, bool) {
	s.stagedHits++
	p, ok := s.stagedFiles[s.pageKey(pluginID, surfaceID)+"/"+relPath]
	return p, ok
}

func (s *stubBridgeReceiver) OpenUIAsset(pluginID, surfaceID, relPath string) (io.ReadCloser, int64, int) {
	absPath, allowed := s.ResolveStagedFile(pluginID, surfaceID, relPath)
	if !allowed || !isCleanAbsolutePath(absPath) {
		return nil, 0, http.StatusNotFound
	}
	f, info, status := openRegularNoSymlink(absPath, pluginapi.MaxUIAssetsTotalBytes)
	if f == nil {
		if status == http.StatusForbidden {
			return nil, 0, http.StatusNotFound
		}
		return nil, 0, status
	}
	return f, info.Size(), http.StatusOK
}

func (s *stubBridgeReceiver) ResolveThemeCSS(_, _ string) string {
	return s.themeCSS
}

func (s *stubBridgeReceiver) ResolveDocumentFile(pluginID, surfaceID, requestedPath string) (string, bool) {
	p, ok := s.docFiles[s.pageKey(pluginID, surfaceID)+"/"+requestedPath]
	return p, ok
}

func (s *stubBridgeReceiver) ResolveMediaFile(pluginID, surfaceID, mediaRef string) (string, string, error) {
	item, ok := s.mediaFiles[s.pageKey(pluginID, surfaceID)+"/"+mediaRef]
	if !ok {
		return "", "", os.ErrPermission
	}
	return item.path, item.mime, nil
}

func (s *stubBridgeReceiver) IssueGestureToken(_, _ string, _ *mygo.Page, _ string) (string, error) {
	s.gestureHits++
	if s.gestureErr != nil {
		return "", s.gestureErr
	}
	if s.gestureToken != "" {
		return s.gestureToken, nil
	}
	return strings.Repeat("a", 32), nil
}

func (s *stubBridgeReceiver) HandleBridgeCall(ctx context.Context, pluginID, surfaceID string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error) {
	s.bridgeHits++
	if s.bridgeFn != nil {
		return s.bridgeFn(ctx, pluginID, surfaceID, caller, req)
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func setupProtocolTestEnv(t *testing.T, recv BridgeReceiver) (*mygo.Page, **mygo.Page, http.Handler) {
	t.Helper()
	origRecv := currentBridgeReceiver()
	origCaller := callerPageFn
	SetBridgeReceiver(recv)
	curCaller := new(mygo.Page)
	callerPageFn = func(context.Context) *mygo.Page { return curCaller }
	t.Cleanup(func() {
		SetBridgeReceiver(origRecv)
		callerPageFn = origCaller
	})
	return curCaller, &curCaller, PluginUIHTTPHandler()
}

func assertStrictSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Content-Security-Policy"); got != PluginUIStrictCSP {
		t.Fatalf("unexpected CSP header:\ngot:  %q\nwant: %q", got, PluginUIStrictCSP)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store, max-age=0" {
		t.Fatalf("unexpected Cache-Control header: %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options header: %q", got)
	}
}

func TestSurfaceURLNormalization(t *testing.T) {
	cases := []struct {
		pluginID, surfaceID, entry, want string
	}{
		{"com.example.demo", "panel-1", "ui/index.html", "plume-plugin-ui://com.example.demo/panel-1/ui/index.html"},
		{"com.example.demo", "panel-1", "/ui/panel.html", "plume-plugin-ui://com.example.demo/panel-1/ui/panel.html"},
		{"com.example.demo", "panel-1", `./ui//sub\view.html`, "plume-plugin-ui://com.example.demo/panel-1/ui/sub/view.html"},
		{"com.example.demo", "panel-1", "", "plume-plugin-ui://com.example.demo/panel-1/ui/index.html"},
	}
	for _, tc := range cases {
		if got := SurfaceURL(tc.pluginID, tc.surfaceID, tc.entry); got != tc.want {
			t.Errorf("SurfaceURL(%q, %q, %q) = %q, want %q", tc.pluginID, tc.surfaceID, tc.entry, got, tc.want)
		}
	}
}

func TestProtocolHTMLInjectionAndStaticAssets(t *testing.T) {
	dir := t.TempDir()
	htmlPath := filepath.Join(dir, "index.html")
	jsPath := filepath.Join(dir, "app.js")
	cssPath := filepath.Join(dir, "app.css")
	symPath := filepath.Join(dir, "link.js")
	if err := os.WriteFile(htmlPath, []byte(`<!doctype html><html><head><title>Demo</title></head><body><h1>Hi</h1></body></html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsPath, []byte(`console.log("hello");`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cssPath, []byte(`body { color: var(--plume-ink); }`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(jsPath, symPath); err != nil {
		t.Fatal(err)
	}

	const (
		pluginID  = "com.example.demo"
		surfaceID = "panel-main"
	)
	page := new(mygo.Page)
	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{pluginID + "/" + surfaceID: page},
		stagedFiles: map[string]string{
			pluginID + "/" + surfaceID + "/ui/index.html": htmlPath,
			pluginID + "/" + surfaceID + "/ui/app.js":     jsPath,
			pluginID + "/" + surfaceID + "/ui/app.css":    cssPath,
			pluginID + "/" + surfaceID + "/ui/link.js":    symPath,
		},
		themeCSS: ":root { --plume-bg: #111111; --plume-ink: #f5f5f5; }",
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)
	*curCaller = page

	// 1. 正常 HTML 入口：返回严格 CSP 并注入主题 CSS 变量与 window.plume Bridge。
	recHTML := httptest.NewRecorder()
	h.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 for html asset, got %d (%s)", recHTML.Code, recHTML.Body.String())
	}
	assertStrictSecurityHeaders(t, recHTML)
	if ct := recHTML.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("unexpected html Content-Type: %q", ct)
	}
	body := recHTML.Body.String()
	for _, want := range []string{
		`<style id="plume-theme-vars">:root { --plume-bg: #111111; --plume-ink: #f5f5f5; }</style>`,
		`window.__PLUME_PLUGIN_BOOT__={"pluginId":"com.example.demo","surfaceId":"panel-main"}`,
		`"__plumeDispatch"`,
		`lockProp(window, "plume", plumeAPI, true)`,
		`remote: remoteAPI`,
		`sessionStore: sessionStoreAPI`,
		`request: requestAPI`,
		`draftInSession(sid, text)`,
		`mediaUrl`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("injected HTML missing expected token %q", want)
		}
	}

	// 2. 非 HTML 静态资源（JS / CSS）原样返回且带正确 MIME。
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/app.js"), nil))
	if recJS.Code != http.StatusOK || recJS.Body.String() != `console.log("hello");` {
		t.Fatalf("unexpected js asset response: code=%d body=%q", recJS.Code, recJS.Body.String())
	}
	assertStrictSecurityHeaders(t, recJS)
	if ct := recJS.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Fatalf("unexpected js Content-Type: %q", ct)
	}

	recCSS := httptest.NewRecorder()
	h.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/app.css"), nil))
	if recCSS.Code != http.StatusOK || recCSS.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("unexpected css asset response: code=%d ct=%q", recCSS.Code, recCSS.Header().Get("Content-Type"))
	}

	// 3. 非 uiAssets 白名单文件与软链文件一律返回 404。
	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/secret.js"), nil))
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("unlisted asset must return 404, got %d", recMissing.Code)
	}
	assertStrictSecurityHeaders(t, recMissing)

	recSymlink := httptest.NewRecorder()
	h.ServeHTTP(recSymlink, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/link.js"), nil))
	if recSymlink.Code != http.StatusNotFound {
		t.Fatalf("symlink staged asset must return 404, got %d", recSymlink.Code)
	}
}

func TestProtocolCallerPageAuthorization(t *testing.T) {
	dir := t.TempDir()
	htmlPath := filepath.Join(dir, "index.html")
	docPath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(htmlPath, []byte("<p>ok</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(docPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	const (
		pluginA   = "com.example.alpha"
		pluginB   = "com.example.beta"
		surfaceID = "surf-1"
	)
	pageA := new(mygo.Page)
	pageB := new(mygo.Page)
	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{
			pluginA + "/" + surfaceID: pageA,
			pluginB + "/" + surfaceID: pageB,
		},
		stagedFiles: map[string]string{
			pluginA + "/" + surfaceID + "/ui/index.html": htmlPath,
		},
		docFiles: map[string]string{
			pluginA + "/" + surfaceID + "/doc.txt": docPath,
		},
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)

	targets := []struct {
		method string
		rawURL string
		body   string
	}{
		{http.MethodGet, SurfaceURL(pluginA, surfaceID, "ui/index.html"), ""},
		{http.MethodPost, PluginUIScheme + "://" + pluginA + "/" + surfaceID + "/__plume_bridge", `{"kind":"session.current"}`},
		{http.MethodGet, PluginUIScheme + "://" + pluginA + "/" + surfaceID + "/__plume_file?path=doc.txt", ""},
	}

	for _, callerCase := range []struct {
		name   string
		caller *mygo.Page
	}{
		{"nil-caller", nil},
		{"cross-plugin-page", pageB},
		{"forged-unbound-page", new(mygo.Page)},
	} {
		*curCaller = callerCase.caller
		for _, tc := range targets {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.rawURL, bytes.NewBufferString(tc.body))
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s on %s %s must return 403, got %d", callerCase.name, tc.method, tc.rawURL, rec.Code)
			}
			assertStrictSecurityHeaders(t, rec)
		}
	}
	if recv.stagedHits != 0 || recv.bridgeHits != 0 {
		t.Fatalf("unauthorized requests must never reach staged/bridge handlers (staged=%d bridge=%d)", recv.stagedHits, recv.bridgeHits)
	}
}

func TestProtocolPathTraversalAndInvalidIDs(t *testing.T) {
	const (
		pluginID  = "com.example.demo"
		surfaceID = "surf-1"
	)
	page := new(mygo.Page)
	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{pluginID + "/" + surfaceID: page},
		stagedFiles:     map[string]string{},
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)
	*curCaller = page

	badReqs := []*http.Request{
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/surf-1/ui/../secret.txt", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/surf-1/../../etc/passwd", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/surf-1/ui/%2e%2e/secret.txt", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/surf-1/ui/..%2fsecret.txt", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/surf-1/ui//index.html", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://bad;evil/surf-1/ui/index.html", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://singlelabel/surf-1/ui/index.html", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/../ui/index.html", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.example.demo/bad;surf/ui/index.html", nil),
		{
			Method: http.MethodGet,
			URL: &url.URL{
				Scheme: PluginUIScheme,
				Host:   pluginID,
				Path:   "/surf-1/ui\\..\\secret.txt",
			},
		},
		{
			Method: http.MethodGet,
			URL: &url.URL{
				Scheme: PluginUIScheme,
				Host:   pluginID,
				Path:   "/surf-1/ui/bad\x00name.html",
			},
		},
	}

	for i, req := range badReqs {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("case %d (%s): expected 404, got %d", i, req.URL.String(), rec.Code)
		}
		assertStrictSecurityHeaders(t, rec)
	}
	if recv.stagedHits != 0 {
		t.Fatalf("traversal/invalid paths must be rejected before ResolveStagedFile, got %d hits", recv.stagedHits)
	}

	// 无 receiver 时返回 503 且同样携带严格 CSP。
	SetBridgeReceiver(nil)
	recDown := httptest.NewRecorder()
	h.ServeHTTP(recDown, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recDown.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil receiver must return 503, got %d", recDown.Code)
	}
	assertStrictSecurityHeaders(t, recDown)
}

func TestProtocolBridgeEndpointLimitsAndErrorMapping(t *testing.T) {
	const (
		pluginID  = "com.example.demo"
		surfaceID = "surf-bridge"
	)
	page := new(mygo.Page)
	var gotReq BridgeRequest
	var gotCaller *mygo.Page
	var nextErr error
	var nextData json.RawMessage

	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{pluginID + "/" + surfaceID: page},
		bridgeFn: func(_ context.Context, _ string, _ string, caller *mygo.Page, req BridgeRequest) (json.RawMessage, error) {
			gotCaller = caller
			gotReq = req
			return nextData, nextErr
		},
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)
	*curCaller = page

	bridgeURL := PluginUIScheme + "://" + pluginID + "/" + surfaceID + "/__plume_bridge"

	// 1. 正常 POST 调用。
	nextData = json.RawMessage(`{"answer":42}`)
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, httptest.NewRequest(http.MethodPost, bridgeURL, bytes.NewBufferString(`{"kind":"remote.call","method":"ping","args":{"n":1},"gestureToken":"gt:abc-1"}`)))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid bridge call, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	assertStrictSecurityHeaders(t, recOK)
	if gotCaller != page || gotReq.Kind != "remote.call" || gotReq.Method != "ping" || gotReq.GestureToken != "gt:abc-1" {
		t.Fatalf("unexpected forwarded bridge request: caller=%p req=%+v", gotCaller, gotReq)
	}
	var env struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &env); err != nil || !env.OK || string(env.Data) != `{"answer":42}` {
		t.Fatalf("unexpected bridge response envelope: %s", recOK.Body.String())
	}

	// 2. 超过 256 KiB 载荷必须返回 413 且不进入 HandleBridgeCall。
	hitsBefore := recv.bridgeHits
	oversized := `{"kind":"remote.call","text":"` + strings.Repeat("a", MaxBridgeRequestBytes) + `"}`
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, httptest.NewRequest(http.MethodPost, bridgeURL, bytes.NewBufferString(oversized)))
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized bridge payload must return 413, got %d", recBig.Code)
	}
	assertStrictSecurityHeaders(t, recBig)
	if recv.bridgeHits != hitsBefore {
		t.Fatalf("oversized bridge payload must not invoke HandleBridgeCall")
	}

	// 3. 未知字段、空 kind、非 POST 方法拒绝。
	for _, badBody := range []string{
		`{"kind":"notify","unknownField":1}`,
		`{"kind":""}`,
		`{"kind":"notify"}{"kind":"extra"}`,
		`not-json`,
	} {
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, httptest.NewRequest(http.MethodPost, bridgeURL, bytes.NewBufferString(badBody)))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("invalid bridge json %q must return 400, got %d", badBody, recBad.Code)
		}
	}
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, bridgeURL, nil))
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET on /__plume_bridge must return 405, got %d", recGet.Code)
	}

	// 4. 结构化 pluginapi.Error 映射为规范 HTTP 状态码与 JSON 错误体。
	nextData = nil
	nextErr = pluginapi.NewRetryableError(pluginapi.CodeQuotaExceeded, "rate limit reached", 1500)
	recErr := httptest.NewRecorder()
	h.ServeHTTP(recErr, httptest.NewRequest(http.MethodPost, bridgeURL, bytes.NewBufferString(`{"kind":"remote.call","method":"slow"}`)))
	if recErr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for quota_exceeded, got %d", recErr.Code)
	}
	var errEnv struct {
		OK    bool             `json:"ok"`
		Error *pluginapi.Error `json:"error"`
	}
	if err := json.Unmarshal(recErr.Body.Bytes(), &errEnv); err != nil || errEnv.OK || errEnv.Error == nil {
		t.Fatalf("unexpected bridge error body: %s", recErr.Body.String())
	}
	if errEnv.Error.Code != pluginapi.CodeQuotaExceeded || !errEnv.Error.Retryable || errEnv.Error.RetryAfterMs != 1500 {
		t.Fatalf("unexpected structured error: %+v", errEnv.Error)
	}
}

func TestProtocolDocumentFileStreamSecurity(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "spec.pdf")
	htmlDocPath := filepath.Join(dir, "raw.html")
	symDocPath := filepath.Join(dir, "escape.pdf")
	hugePath := filepath.Join(dir, "huge.bin")

	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7 sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(htmlDocPath, []byte("<script>alert(1)</script>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pdfPath, symDocPath); err != nil {
		t.Fatal(err)
	}
	hugeFile, err := os.Create(hugePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := hugeFile.Truncate(MaxFileStreamBytes + 1); err != nil {
		_ = hugeFile.Close()
		t.Fatal(err)
	}
	_ = hugeFile.Close()

	const (
		pluginID  = "com.example.viewer"
		surfaceID = "doc-1"
	)
	page := new(mygo.Page)
	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{pluginID + "/" + surfaceID: page},
		docFiles: map[string]string{
			pluginID + "/" + surfaceID + "/spec.pdf":   pdfPath,
			pluginID + "/" + surfaceID + "/raw.html":   htmlDocPath,
			pluginID + "/" + surfaceID + "/escape.pdf": symDocPath,
			pluginID + "/" + surfaceID + "/huge.bin":   hugePath,
		},
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)
	*curCaller = page

	base := PluginUIScheme + "://" + pluginID + "/" + surfaceID + "/__plume_file"

	// 1. 正常受权只读 PDF 流。
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, base+"?path=spec.pdf", nil))
	if recOK.Code != http.StatusOK || recOK.Body.String() != "%PDF-1.7 sample" {
		t.Fatalf("expected 200 pdf stream, got code=%d body=%q", recOK.Code, recOK.Body.String())
	}
	assertStrictSecurityHeaders(t, recOK)
	if ct := recOK.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("unexpected pdf Content-Type: %q", ct)
	}

	// 2. HTML 预览文档经 /__plume_file 返回时降级为纯文本 MIME，防脚本执行。
	recHTMLDoc := httptest.NewRecorder()
	h.ServeHTTP(recHTMLDoc, httptest.NewRequest(http.MethodGet, base+"?path=raw.html", nil))
	if recHTMLDoc.Code != http.StatusOK || recHTMLDoc.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("html document stream must downgrade MIME to text/plain, got code=%d ct=%q", recHTMLDoc.Code, recHTMLDoc.Header().Get("Content-Type"))
	}

	// 3. 未授权路径拒绝返回 403。
	recDenied := httptest.NewRecorder()
	h.ServeHTTP(recDenied, httptest.NewRequest(http.MethodGet, base+"?path=../../etc/passwd", nil))
	if recDenied.Code != http.StatusForbidden {
		t.Fatalf("unauthorized document file must return 403, got %d", recDenied.Code)
	}
	assertStrictSecurityHeaders(t, recDenied)

	// 4. 软链接文件拒绝返回 403。
	recSym := httptest.NewRecorder()
	h.ServeHTTP(recSym, httptest.NewRequest(http.MethodGet, base+"?path=escape.pdf", nil))
	if recSym.Code != http.StatusForbidden {
		t.Fatalf("symlink document file must return 403, got %d", recSym.Code)
	}

	// 5. 超 16 MiB 文件拒绝返回 413。
	recHuge := httptest.NewRecorder()
	h.ServeHTTP(recHuge, httptest.NewRequest(http.MethodGet, base+"?path=huge.bin", nil))
	if recHuge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("document larger than MaxFileStreamBytes must return 413, got %d", recHuge.Code)
	}
}

func TestEscapeScriptLiteralAndBridgeBuilders(t *testing.T) {
	// 1. EscapeScriptLiteral 必须阻断 </script>、<!--、-->、<!-->、U+2028、U+2029 且保持 JSON 无损可逆。
	original := `{"msg":"</script></SCRIPT><!--comment--><!--><!--->` + "\u2028\u2029" + `"}`
	escaped := EscapeScriptLiteral(original)
	for _, forbidden := range []string{"</", "<!--", "-->", "\u2028", "\u2029"} {
		if strings.Contains(escaped, forbidden) {
			t.Fatalf("EscapeScriptLiteral output still contains %q: %s", forbidden, escaped)
		}
	}
	if !json.Valid([]byte(escaped)) {
		t.Fatalf("escaped JSON literal must remain valid JSON: %s", escaped)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(escaped), &decoded); err != nil {
		t.Fatalf("unmarshal escaped JSON failed: %v", err)
	}
	wantMsg := "</script></SCRIPT><!--comment--><!--><!--->\u2028\u2029"
	if decoded["msg"] != wantMsg {
		t.Fatalf("round-trip mismatch: got %q, want %q", decoded["msg"], wantMsg)
	}

	// 2. Unicode 变长字符 'İ' + 大写 <HEAD> + 恶意 style 闭合注入。
	rawHTML := "<!-- İstanbul -->\n<HTML><HEAD lang=\"tr\"><title>İ</title></HEAD><body>ok</body></HTML>"
	evilTheme := `:root { --x: "</style><script>evil()</script><!--"; }`
	injected := InjectBridgeAndThemeHTML(rawHTML, "com.example.demo", "surf-1", evilTheme)
	if !strings.Contains(injected, `<HEAD lang="tr"><style id="plume-theme-vars">`) {
		t.Fatalf("ASCII fold scan must insert directly after <HEAD ...>, got prefix %q", injected[:min(len(injected), 240)])
	}
	if strings.Contains(injected, `</style><script>evil()`) {
		t.Fatalf("evil theme CSS must not close <style> tag prematurely")
	}

	// 3. BuildThemeUpdateJS 与 BuildEventDispatchJS 安全转义校验。
	themeJS := BuildThemeUpdateJS(":root{--a:\"</script>\u2028\u2029\";}")
	if !strings.Contains(themeJS, "window.__plumeDispatch") {
		t.Fatalf("BuildThemeUpdateJS must target window.__plumeDispatch: %s", themeJS)
	}
	for _, forbidden := range []string{"</script>", "\u2028", "\u2029"} {
		if strings.Contains(themeJS, forbidden) {
			t.Fatalf("BuildThemeUpdateJS contains unescaped %q", forbidden)
		}
	}

	if _, err := BuildEventDispatchJS("  ", map[string]any{"k": 1}); err == nil {
		t.Fatal("BuildEventDispatchJS must reject empty topic")
	}
	if _, err := BuildEventDispatchJS("settings", make(chan int)); err == nil {
		t.Fatal("BuildEventDispatchJS must reject non-JSON-serializable payload")
	}
	evJS, err := BuildEventDispatchJS("settings", map[string]string{"v": "</script><!--\u2028-->"})
	if err != nil {
		t.Fatalf("BuildEventDispatchJS failed: %v", err)
	}
	if !strings.Contains(evJS, "window.__plumeDispatch") {
		t.Fatalf("BuildEventDispatchJS must invoke window.__plumeDispatch: %s", evJS)
	}
	for _, forbidden := range []string{"</", "<!--", "-->", "\u2028", "\u2029"} {
		if strings.Contains(evJS, forbidden) {
			t.Fatalf("BuildEventDispatchJS contains unescaped %q: %s", forbidden, evJS)
		}
	}
}

func TestProtocolEncodedSurfaceIDGestureAndMediaStream(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "pic.png")
	svgPath := filepath.Join(dir, "evil.svg")
	symPath := filepath.Join(dir, "sym.png")
	if err := os.WriteFile(pngPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svgPath, []byte("<svg onload=alert(1)></svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pngPath, symPath); err != nil {
		t.Fatal(err)
	}

	const (
		pluginID       = "com.example.demo"
		surfaceID      = "ext:com.example.demo:panel:7"
		encodedSurface = "ext%3Acom.example.demo%3Apanel%3A7"
	)
	page := new(mygo.Page)
	var gotSurface string
	recv := &stubBridgeReceiver{
		authorizedPages: map[string]*mygo.Page{pluginID + "/" + surfaceID: page},
		mediaFiles: map[string]struct{ path, mime string }{
			pluginID + "/" + surfaceID + "/media://sess-1/pic.png":  {path: pngPath, mime: "image/png"},
			pluginID + "/" + surfaceID + "/media://sess-1/evil.svg": {path: svgPath, mime: "image/svg+xml"},
			pluginID + "/" + surfaceID + "/media://sess-1/sym.png":  {path: symPath, mime: "image/png"},
		},
		gestureToken: strings.Repeat("b", 32),
		bridgeFn: func(_ context.Context, _ string, sid string, _ *mygo.Page, _ BridgeRequest) (json.RawMessage, error) {
			gotSurface = sid
			return json.RawMessage(`{"hit":true}`), nil
		},
	}
	_, curCaller, h := setupProtocolTestEnv(t, recv)
	*curCaller = page

	// 1. bridge.js 使用 encodeURIComponent(surfaceId) 编码冒号后，标准 URL 与未解转义原始 URL.Path 均必须准确解码命中表面。
	recEnc := httptest.NewRecorder()
	h.ServeHTTP(recEnc, httptest.NewRequest(http.MethodPost, PluginUIScheme+"://"+pluginID+"/"+encodedSurface+"/__plume_bridge", bytes.NewBufferString(`{"kind":"session.current"}`)))
	if recEnc.Code != http.StatusOK || gotSurface != surfaceID {
		t.Fatalf("encoded surfaceId bridge failed: code=%d gotSurface=%q body=%s", recEnc.Code, gotSurface, recEnc.Body.String())
	}
	gotSurface = ""
	recRaw := httptest.NewRecorder()
	rawReq := httptest.NewRequest(http.MethodPost, "plume-plugin-ui://placeholder/", bytes.NewBufferString(`{"kind":"session.current"}`))
	rawReq.URL = &url.URL{Scheme: PluginUIScheme, Host: pluginID, Path: "/" + encodedSurface + "/__plume_bridge"}
	h.ServeHTTP(recRaw, rawReq)
	if recRaw.Code != http.StatusOK || gotSurface != surfaceID {
		t.Fatalf("raw unescaped surfaceId bridge failed: code=%d gotSurface=%q body=%s", recRaw.Code, gotSurface, recRaw.Body.String())
	}

	// 2. POST /<encodedSurface>/__plume_gesture 强校验 trusted 与方法并返回宿主签发令牌。
	gestureURL := PluginUIScheme + "://" + pluginID + "/" + encodedSurface + "/__plume_gesture"
	recUntrusted := httptest.NewRecorder()
	h.ServeHTTP(recUntrusted, httptest.NewRequest(http.MethodPost, gestureURL, bytes.NewBufferString(`{"eventType":"click","trusted":false}`)))
	if recUntrusted.Code != http.StatusForbidden {
		t.Fatalf("untrusted gesture must return 403, got %d", recUntrusted.Code)
	}
	recTok := httptest.NewRecorder()
	h.ServeHTTP(recTok, httptest.NewRequest(http.MethodPost, gestureURL, bytes.NewBufferString(`{"eventType":"click","trusted":true}`)))
	if recTok.Code != http.StatusOK || !strings.Contains(recTok.Body.String(), strings.Repeat("b", 32)) {
		t.Fatalf("expected 200 host gesture token, got %d (%s)", recTok.Code, recTok.Body.String())
	}

	// 3. /__plume_file 支持受控 media://<sid>/<file> 只读流，降级可执行 MIME 并阻断穿越与软链。
	fileBase := PluginUIScheme + "://" + pluginID + "/" + encodedSurface + "/__plume_file?path="
	recPNG := httptest.NewRecorder()
	h.ServeHTTP(recPNG, httptest.NewRequest(http.MethodGet, fileBase+url.QueryEscape("media://sess-1/pic.png"), nil))
	if recPNG.Code != http.StatusOK || recPNG.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("media png stream failed: code=%d ct=%q", recPNG.Code, recPNG.Header().Get("Content-Type"))
	}
	recSVG := httptest.NewRecorder()
	h.ServeHTTP(recSVG, httptest.NewRequest(http.MethodGet, fileBase+url.QueryEscape("media://sess-1/evil.svg"), nil))
	if recSVG.Code != http.StatusOK || recSVG.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("media svg must downgrade MIME to text/plain, got code=%d ct=%q", recSVG.Code, recSVG.Header().Get("Content-Type"))
	}
	for _, badRef := range []string{"media://sess-1/../pic.png", "media://../s/pic.png", "media://sess-1/.hidden", "media://sess-1/sym.png"} {
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, fileBase+url.QueryEscape(badRef), nil))
		if recBad.Code != http.StatusForbidden {
			t.Fatalf("unsafe media ref %q must return 403, got %d", badRef, recBad.Code)
		}
	}
}
