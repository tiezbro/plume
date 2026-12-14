// protocol_fs_assets_test.go 验证 Manager.OpenUIAsset 仅服务外部插件已验证 staging 静态资产：
// 覆盖 HTML 主题变量与 Bridge 注入、严格 CSP、JS/CSS/HEAD 响应、路径穿越与软链拦截、大小上限与跨页 403。
package pluginui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/tokens/theme"
)

func TestProtocolExternalStagedAssetsInjectionCSPSymlinkTraversalAndSizeLimits(t *testing.T) {
	const (
		pluginID  = "com.ext.staged"
		surfaceID = "panel-staged"
	)

	root := t.TempDir()
	uiDir := filepath.Join(root, "ui")
	stylesDir := filepath.Join(uiDir, "styles")
	if err := os.MkdirAll(stylesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeAsset := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(uiDir, filepath.FromSlash(rel)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeAsset("index.html", `<!doctype html><html><head><title>External UI</title></head><body><div id="root">hello-staged</div></body></html>`)
	writeAsset("app.js", `export const answer = 42;`)
	writeAsset("styles/main.css", `#root { color: var(--plume-ink); }`)
	writeAsset("unlisted.js", `export const hidden = true;`)

	outsideFile := filepath.Join(root, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(uiDir, "escape.js")
	if err := os.Symlink(outsideFile, symlinkPath); err != nil {
		t.Fatalf("create symlink fixture: %v", err)
	}

	bigPath := filepath.Join(uiDir, "too-big.bin")
	bigFile, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bigFile.Truncate(pluginapi.MaxUIAssetsTotalBytes + 1); err != nil {
		_ = bigFile.Close()
		t.Fatal(err)
	}
	_ = bigFile.Close()

	mgr, rt, _ := newTestHarness(t)
	dummyHash := strings.Repeat("a", 64)
	rt.staged[pluginID] = stagedFixture{
		dir: uiDir,
		gen: "g1",
		assets: []pluginapi.AssetDigest{
			{Path: "ui/index.html", SHA256: dummyHash},
			{Path: "ui/app.js", SHA256: dummyHash},
			{Path: "ui/styles/main.css", SHA256: dummyHash},
			{Path: "ui/escape.js", SHA256: dummyHash},
			{Path: "ui/too-big.bin", SHA256: dummyHash},
		},
	}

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

	// 1. HTML 入口：主题 CSS 变量、window.plume Bridge 注入与严格 CSP。
	recHTML := httptest.NewRecorder()
	h.ServeHTTP(recHTML, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recHTML.Code != http.StatusOK {
		t.Fatalf("expected 200 for staged html asset, got %d (%s)", recHTML.Code, recHTML.Body.String())
	}
	assertStrictSecurityHeaders(t, recHTML)
	if ct := recHTML.Header().Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Fatalf("unexpected html Content-Type: %q", ct)
	}
	htmlBody := recHTML.Body.String()
	for _, want := range []string{
		`<style id="plume-theme-vars">` + themeCSS + `</style>`,
		`window.__PLUME_PLUGIN_BOOT__={"pluginId":"com.ext.staged","surfaceId":"panel-staged"}`,
		`lockProp(window, "plume", plumeAPI, true)`,
		`<div id="root">hello-staged</div>`,
	} {
		if !strings.Contains(htmlBody, want) {
			t.Fatalf("staged injected HTML missing token %q", want)
		}
	}

	// 2. 子资源（JS / CSS / HEAD）：精确 MIME、字节一致与严格 CSP。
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

	// 3. 路径穿越、反斜杠、未登记文件与软链逃逸必须全部拦截并返回 404 + 严格 CSP。
	badReqs := []*http.Request{
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.ext.staged/panel-staged/ui/../secret.txt", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.ext.staged/panel-staged/../../etc/passwd", nil),
		httptest.NewRequest(http.MethodGet, "plume-plugin-ui://com.ext.staged/panel-staged/ui/%2e%2e/app.js", nil),
		httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/unlisted.js"), nil),
		httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/escape.js"), nil),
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
			t.Fatalf("blocked case %d (%s): expected 404, got %d", i, req.URL.String(), rec.Code)
		}
		assertStrictSecurityHeaders(t, rec)
	}
	if rc, _, status := mgr.OpenUIAsset(pluginID, surfaceID, "../ui/app.js"); rc != nil || status != http.StatusNotFound {
		t.Fatalf("direct Manager.OpenUIAsset traversal must return 404, got status=%d rc=%v", status, rc)
	}

	// 4. 超出大小上限返回 413；无 staging 目录的内置/未暂存插件绝不回退读取任何本地文件。
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/too-big.bin"), nil))
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized staged asset must return 413, got %d", recBig.Code)
	}
	assertStrictSecurityHeaders(t, recBig)

	if rc, _, status := mgr.OpenUIAsset("plume.scheduled", "surf-builtin", "ui/index.html"); rc != nil || status != http.StatusNotFound {
		t.Fatalf("unstaged builtin plugin must return 404 from OpenUIAsset, got status=%d rc=%v", status, rc)
	}

	// 5. 跨页未授权访问返回 403 + 严格 CSP。
	*curCaller = new(mygo.Page)
	recCrossPage := httptest.NewRecorder()
	h.ServeHTTP(recCrossPage, httptest.NewRequest(http.MethodGet, SurfaceURL(pluginID, surfaceID, "ui/index.html"), nil))
	if recCrossPage.Code != http.StatusForbidden {
		t.Fatalf("cross-page caller on staged asset must return 403, got %d", recCrossPage.Code)
	}
	assertStrictSecurityHeaders(t, recCrossPage)
}

func TestManagerOpenUIAssetReadsVerifiedExternalStagedFile(t *testing.T) {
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
		t.Fatalf("expected external staged 200, got status=%d size=%d rc=%v", status, size, rc)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil || string(got) != wantBody {
		t.Fatalf("unexpected external staged body: %q err=%v", string(got), err)
	}
}
