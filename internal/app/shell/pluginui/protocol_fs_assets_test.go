// protocol_fs_assets_test.go 验证内置契约插件经 fs.FS（fstest.MapFS 与 embed.FS）通过统一 plume-plugin-ui://
// 协议加载 HTML 入口与子资源时的内容读取、主题 CSS 变量与 Bridge 注入、严格 CSP、路径穿越拒绝与大小上限拦截。
package pluginui

import (
	"bytes"
	"embed"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/tokens/theme"
)

//go:embed bridge.js
var testEmbeddedUIFS embed.FS

func openFromTestFS(fsys fs.FS, relPath string) (io.ReadCloser, int64, bool, error) {
	f, err := fsys.Open(relPath)
	if err != nil {
		return nil, 0, true, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, true, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, 0, true, fs.ErrPermission
	}
	return f, info.Size(), true, nil
}

func TestProtocolBuiltinFSAssetsInjectionCSPTraversalAndSizeLimits(t *testing.T) {
	const (
		pluginID  = "plume.demo"
		surfaceID = "panel-fs"
	)

	memFS := fstest.MapFS{
		"ui/index.html": {
			Data: []byte(`<!doctype html><html><head><title>Builtin UI</title></head><body><div id="root">hello-fs</div></body></html>`),
		},
		"ui/app.js": {
			Data: []byte(`export const answer = 42;`),
		},
		"ui/styles/main.css": {
			Data: []byte(`#root { color: var(--plume-ink); }`),
		},
	}

	var openCalls atomic.Int32
	mgr, rt, _ := newTestHarness(t)
	rt.openAssetFn = func(pid, relPath string) (io.ReadCloser, int64, bool, error) {
		if pid != pluginID {
			return nil, 0, false, nil
		}
		openCalls.Add(1)
		switch relPath {
		case "ui/forbidden.txt":
			return nil, 0, true, fs.ErrPermission
		case "ui/quota-err.js":
			return nil, 0, true, pluginapi.NewError(pluginapi.CodeQuotaExceeded, "asset exceeds max size")
		case "ui/too-big.bin":
			return io.NopCloser(bytes.NewReader([]byte("x"))), pluginapi.MaxUIAssetsTotalBytes + 1, true, nil
		case "ui/embed-bridge.js":
			return openFromTestFS(testEmbeddedUIFS, "bridge.js")
		default:
			return openFromTestFS(memFS, relPath)
		}
	}

	// 写入确定性主题 CSS 到管理器缓存，便于验证首帧 HTML 主题变量注入。
	themeCSS := BuildPaletteCSS(theme.Compute(true, s.Hex("#3B82F6"), 0))
	mgr.mu.Lock()
	mgr.st.themeCSS = themeCSS
	mgr.st.themeHash = hashThemeCSS(themeCSS)
	mgr.mu.Unlock()

	inst, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID:  pluginID,
		SurfaceID: surfaceID,
		Slot:      uischema.SlotPanel,
		Entry:     "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted failed: %v", err)
	}

	_, curCaller, h := setupProtocolTestEnv(t, mgr)
	*curCaller = inst.Page()

	// 1. HTML 入口（fstest.MapFS）：内容读取、主题 CSS 变量与 window.plume Bridge 注入及严格 CSP。
	recHTML := httptest.NewRecorder()
	h.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 for fs.FS html asset, got %d (%s)", recHTML.Code, recHTML.Body.String())
	}
	assertStrictSecurityHeaders(t, recHTML)
	if ct := recHTML.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("unexpected html Content-Type: %q", ct)
	}
	htmlBody := recHTML.Body.String()
	for _, want := range []string{
		`<style id="plume-theme-vars">` + themeCSS + `</style>`,
		`window.__PLUME_PLUGIN_BOOT__={"pluginId":"plume.demo","surfaceId":"panel-fs"}`,
		`lockProp(window, "plume", plumeAPI, true)`,
		`<div id="root">hello-fs</div>`,
	} {
		if !strings.Contains(htmlBody, want) {
			t.Fatalf("fs.FS injected HTML missing token %q", want)
		}
	}

	// 2. 子资源（JS / CSS / HEAD 与真实 embed.FS）：精确 MIME、字节一致与严格 CSP。
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/app.js"), nil))
	if recJS.Code != http.StatusOK || recJS.Body.String() != `export const answer = 42;` {
		t.Fatalf("unexpected js response: code=%d body=%q", recJS.Code, recJS.Body.String())
	}
	assertStrictSecurityHeaders(t, recJS)
	if ct := recJS.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Fatalf("unexpected js Content-Type: %q", ct)
	}

	recCSS := httptest.NewRecorder()
	h.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/styles/main.css"), nil))
	if recCSS.Code != http.StatusOK || recCSS.Body.String() != `#root { color: var(--plume-ink); }` {
		t.Fatalf("unexpected css response: code=%d body=%q", recCSS.Code, recCSS.Body.String())
	}
	assertStrictSecurityHeaders(t, recCSS)
	if ct := recCSS.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("unexpected css Content-Type: %q", ct)
	}

	recHead := httptest.NewRecorder()
	h.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, SurfaceURL(pluginID, surfaceID, "ui/app.js"), nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("Content-Length") == "" {
		t.Fatalf("unexpected HEAD response: code=%d len=%d cl=%q", recHead.Code, recHead.Body.Len(), recHead.Header().Get("Content-Length"))
	}
	assertStrictSecurityHeaders(t, recHead)

	recEmbed := httptest.NewRecorder()
	h.ServeHTTP(recEmbed, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/embed-bridge.js"), nil))
	if recEmbed.Code != http.StatusOK || !strings.Contains(recEmbed.Body.String(), "__PLUME_PLUGIN_BOOT__") {
		t.Fatalf("expected embed.FS asset to serve bridge.js, code=%d len=%d", recEmbed.Code, recEmbed.Body.Len())
	}
	assertStrictSecurityHeaders(t, recEmbed)

	// 3. 路径穿越与非法路径必须在到达 Runtime.OpenUIAsset 前被拒绝并返回 404 + 严格 CSP。
	hitsBeforeTraversal := openCalls.Load()
	badReqs := []*http.Request{
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://plume.demo/panel-fs/ui/../secret.txt", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://plume.demo/panel-fs/../../etc/passwd", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://plume.demo/panel-fs/ui/%2e%2e/app.js", nil),
		{
			Method: http.MethodGet,
			URL: &url.URL{
				Scheme: PluginUIScheme,
				Host:   pluginID,
				Path:   "/" + surfaceID + `/ui\..\app.js`,
			},
		},
	}
	for i, req := range badReqs {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("traversal case %d (%s): expected 404, got %d", i, req.URL.String(), rec.Code)
		}
		assertStrictSecurityHeaders(t, rec)
	}
	if openCalls.Load() != hitsBeforeTraversal {
		t.Fatalf("path traversal must be blocked before Runtime.OpenUIAsset: before=%d after=%d", hitsBeforeTraversal, openCalls.Load())
	}
	if rc, _, status := mgr.OpenUIAsset(pluginID, surfaceID, "../ui/app.js"); rc != nil || status != http.StatusNotFound {
		t.Fatalf("direct Manager.OpenUIAsset traversal must return 404, got status=%d rc=%v", status, rc)
	}

	// 4. 大小上限拦截（413）、不存在（404）、权限拒绝（403）与跨页未授权访问（403）。
	for _, tc := range []struct {
		relPath  string
		wantCode int
	}{
		{"ui/too-big.bin", http.StatusRequestEntityTooLarge},
		{"ui/quota-err.js", http.StatusRequestEntityTooLarge},
		{"ui/missing.js", http.StatusNotFound},
		{"ui/forbidden.txt", http.StatusForbidden},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, tc.relPath), nil))
		if rec.Code != tc.wantCode {
			t.Fatalf("asset %q: expected status %d, got %d (%s)", tc.relPath, tc.wantCode, rec.Code, rec.Body.String())
		}
		assertStrictSecurityHeaders(t, rec)
	}

	*curCaller = new(mygo.Page)
	recCrossPage := httptest.NewRecorder()
	h.ServeHTTP(recCrossPage, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recCrossPage.Code != http.StatusForbidden {
		t.Fatalf("cross-page caller on fs.FS asset must return 403, got %d", recCrossPage.Code)
	}
	assertStrictSecurityHeaders(t, recCrossPage)
}

func TestManagerOpenUIAssetFallsBackToStagedExternalFile(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	root := t.TempDir()
	uiDir := filepath.Join(root, "ui")
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wantBody := "console.log('external-staged');"
	if err := os.WriteFile(filepath.Join(uiDir, "app.js"), []byte(wantBody), 0o600); err != nil {
		t.Fatal(err)
	}
	rt.staged["com.ext.demo"] = stagedFixture{
		dir: uiDir,
		gen: "g1",
		assets: []pluginapi.AssetDigest{
			{Path: "ui/app.js", SHA256: strings.Repeat("a", 64)},
		},
	}

	rc, size, status := mgr.OpenUIAsset("com.ext.demo", "surf-ext", "ui/app.js")
	if status != http.StatusOK || rc == nil || size != int64(len(wantBody)) {
		t.Fatalf("expected external fallback 200, got status=%d size=%d rc=%v", status, size, rc)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil || string(got) != wantBody {
		t.Fatalf("unexpected external staged body: %q err=%v", string(got), err)
	}
}
