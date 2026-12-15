// e2e_bridge_test.go 验证 pluginui.Manager 与真实 pluginruntime.Runtime + 外部插件子进程的 HTML Bridge 端到端贯通，
// 覆盖含编码字符 surfaceId 的 remote.call、settings、store、host_action、request.answer 与 media:// 受控只读流。
package pluginui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	pluginhost "plume/internal/plugin/host"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/theme"
)

var _ RuntimeFacade = (*pluginruntime.Runtime)(nil)

const bridgeE2EPluginMainSrc = `package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func main() {
	if os.Getenv("E2E_WARMUP") == "1" { return }
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.e2e.uibridge", Version: "1.0.0", API: pluginapi.V2_0Range})
	must(srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIUnmount(func(_ context.Context, _ pluginapi.UIUnmountBody, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		var in struct { Name string ` + "`json:\"name\"`" + `; N int ` + "`json:\"n\"`" + ` }
		if err := json.Unmarshal(req.Args, &in); err != nil { return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad ui.rpc args") }
		res, err := json.Marshal(map[string]any{"method": req.Method, "surfaceId": req.SurfaceID, "sessionId": req.SessionID, "greeting": "hello:" + in.Name, "sum": in.N + 10, "pid": os.Getpid()})
		if err != nil { return pluginapi.UIRPCResponse{}, err }
		return pluginapi.UIRPCResponse{Result: res}, nil
	}))
	if err := srv.Run(context.Background()); err != nil { os.Exit(1) }
}

func must(err error) { if err != nil { os.Exit(2) } }
`

type bridgeTestChild struct {
	cmd      *exec.Cmd
	pid      int
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	stderr   io.ReadCloser
	done     chan struct{}
	waitOnce sync.Once
	waitErr  error
}

func (c *bridgeTestChild) PID() int              { return c.pid }
func (c *bridgeTestChild) Stdin() io.WriteCloser { return c.stdin }
func (c *bridgeTestChild) Stdout() io.ReadCloser { return c.stdout }
func (c *bridgeTestChild) Stderr() io.ReadCloser { return c.stderr }
func (c *bridgeTestChild) Wait() error {
	c.waitOnce.Do(func() {
		if c.cmd != nil {
			c.waitErr = c.cmd.Wait()
		}
		close(c.done)
	})
	return c.waitErr
}
func (c *bridgeTestChild) Kill() error {
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Kill()
	}
	return nil
}

type bridgeTestLauncher struct {
	stagingRoot string
	wantHash    string
	mu          sync.Mutex
	children    []*bridgeTestChild
}

func (l *bridgeTestLauncher) Available() bool { return true }

func (l *bridgeTestLauncher) Launch(_ context.Context, img pluginhost.VerifiedImage, policy pluginhost.LaunchPolicy) (pluginhost.Child, error) {
	rel, err := filepath.Rel(l.stagingRoot, filepath.Clean(img.StagedPath))
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || img.BinarySHA256 != l.wantHash {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "bridge test launcher rejected staged binary")
	}
	cmd := exec.Command(img.StagedPath)
	cmd.Dir = policy.TempDir
	cmd.Env = []string{"HOME=" + policy.TempDir, "TMPDIR=" + policy.TempDir, "PLUME_PLUGIN_ID=" + img.PluginID}
	var p [3][2]*os.File
	closePairs := func(n int) {
		for i := 0; i < n; i++ {
			_ = p[i][0].Close()
			_ = p[i][1].Close()
		}
	}
	for i := range p {
		r, w, perr := os.Pipe()
		if perr != nil {
			closePairs(i)
			return nil, perr
		}
		p[i] = [2]*os.File{r, w}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = p[0][0], p[1][1], p[2][1]
	if err := cmd.Start(); err != nil {
		closePairs(3)
		return nil, err
	}
	_ = p[0][0].Close()
	_ = p[1][1].Close()
	_ = p[2][1].Close()
	ch := &bridgeTestChild{cmd: cmd, pid: cmd.Process.Pid, stdin: p[0][1], stdout: p[1][0], stderr: p[2][0], done: make(chan struct{})}
	l.mu.Lock()
	l.children = append(l.children, ch)
	l.mu.Unlock()
	return ch, nil
}

func (l *bridgeTestLauncher) assertZeroResidual(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	children := append([]*bridgeTestChild(nil), l.children...)
	l.mu.Unlock()
	for _, ch := range children {
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-ch.done:
			timer.Stop()
		case <-timer.C:
			t.Errorf("bridge e2e child pid=%d did not exit before deadline", ch.pid)
		}
	}
}

func bridgeMust(t *testing.T, err error, label string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func writeBridgeTestFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	bridgeMust(t, os.MkdirAll(filepath.Dir(path), 0o700), "mkdir "+path)
	bridgeMust(t, os.WriteFile(path, data, mode), "write "+path)
}

func compileBridgeE2EPlugin(t *testing.T) ([]byte, string) {
	t.Helper()
	wd, err := os.Getwd()
	bridgeMust(t, err, "getwd")
	pkgDir := filepath.Join(filepath.Clean(filepath.Join(wd, "..", "..", "..", "..")), "pkg")
	buildDir := t.TempDir()
	writeBridgeTestFile(t, filepath.Join(buildDir, "main.go"), []byte(bridgeE2EPluginMainSrc), 0o600)
	writeBridgeTestFile(t, filepath.Join(buildDir, "go.mod"), []byte(fmt.Sprintf("module example.invalid/plume-e2e-uibridge\n\ngo 1.22.0\n\nrequire github.com/wJiaaa/plume/pkg v1.0.0\n\nreplace github.com/wJiaaa/plume/pkg => %s\n", filepath.ToSlash(pkgDir))), 0o600)
	outBin := filepath.Join(buildDir, "uibridge-plugin")
	if runtime.GOOS == "windows" {
		outBin += ".exe"
	}
	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", outBin, ".")
	cmd.Dir = buildDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOMAXPROCS=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile bridge e2e plugin failed: %v\n%s", err, out)
	}
	warm := exec.Command(outBin)
	warm.Env = []string{"E2E_WARMUP=1"}
	_ = warm.Run()
	binBytes, err := os.ReadFile(outBin)
	bridgeMust(t, err, "read compiled bridge plugin")
	sum := sha256.Sum256(binBytes)
	return binBytes, hex.EncodeToString(sum[:])
}

func TestE2EPluginUIBridgeWithRealRuntime(t *testing.T) {
	ctx := context.Background()
	t.Setenv(pluginruntime.EnvPluginPaths, "")
	const (
		pluginID       = "com.e2e.uibridge"
		surfaceID      = "ext:com.e2e.uibridge:panel:1"
		encodedSurface = "ext%3Acom.e2e.uibridge%3Apanel%3A1"
		sessionID      = "sess-bridge-1"
	)
	binBytes, binSHA := compileBridgeE2EPlugin(t)
	dataDir := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(dataDir); err == nil {
		dataDir = realDir
	}
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	htmlBytes := []byte(`<!doctype html><html><head><title>Bridge E2E</title></head><body><main id="root">Bridge UI</main></body></html>`)
	htmlSum := sha256.Sum256(htmlBytes)
	mediaPath := filepath.Join(dataDir, "media", sessionID, "sample.png")
	writeBridgeTestFile(t, mediaPath, []byte("\x89PNG\r\n\x1a\ne2e"), 0o600)

	pluginDir := filepath.Join(dataDir, "local-plugins", pluginID)
	writeBridgeTestFile(t, filepath.Join(pluginDir, filepath.FromSlash(artPath)), binBytes, 0o700)
	writeBridgeTestFile(t, filepath.Join(pluginDir, "ui", "index.html"), htmlBytes, 0o600)
	rawManifest, err := json.Marshal(pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion, ID: pluginID, Version: "1.0.0", DisplayName: "Bridge E2E Plugin",
		API: pluginapi.V2_0Range, Runtime: pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{target: {Path: artPath, SHA256: binSHA, Size: int64(len(binBytes))}},
		UIAssets:  []pluginapi.AssetDigest{{Path: "ui/index.html", SHA256: hex.EncodeToString(htmlSum[:]), Size: int64(len(htmlBytes))}},
		UISlots:   []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "panel", Title: "Bridge Panel", Entry: "ui/index.html"}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSettingsRead},
			{Name: pluginapi.CapSettingsWrite},
			{Name: pluginapi.CapStoreRead},
			{Name: pluginapi.CapStoreWrite},
		},
		Limits: &pluginapi.ResourceLimits{MaxToolConcurrency: 2, MaxMemoryMB: 128},
	})
	bridgeMust(t, err, "marshal bridge manifest")
	writeBridgeTestFile(t, filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600)

	launcher := &bridgeTestLauncher{stagingRoot: filepath.Clean(stagingDir), wantHash: binSHA}
	rt := pluginruntime.NewWithConfig(pluginhost.Config{
		DataDir: dataDir, PluginRoots: pluginruntime.DefaultPluginRoots(dataDir), StagingDir: stagingDir,
		Launcher: launcher, HostAPI: pluginapi.V2_0Range,
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(context.Background()); launcher.assertZeroResidual(t) })
	_, err = rt.Host().Refresh(ctx)
	bridgeMust(t, err, "refresh")
	bridgeMust(t, rt.ApproveLocalTrust(ctx, pluginID, pluginruntime.LocalTrustApproveOptions{}), "ApproveLocalTrust")

	var hostActionCalls []uischema.HostAction
	var answeredReqID, answeredDecision string
	var createdWVs []*fakeWebView
	mgr := NewManager(ManagerConfig{
		Runtime: rt, SessionIDFn: func() string { return sessionID },
		HostActionFn: func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
			hostActionCalls = append(hostActionCalls, act)
			return json.RawMessage(`{"handled":true}`), nil
		},
		ResolveRequestFn: func(_ context.Context, _, _, reqID, decision string, _ json.RawMessage) (json.RawMessage, error) {
			answeredReqID, answeredDecision = reqID, decision
			return json.RawMessage(`{"ok":true,"requestId":"` + reqID + `"}`), nil
		},
		ResolveMediaFileFn: func(_, _, mediaRef string) (string, string, error) {
			if mediaRef == "media://"+sessionID+"/sample.png" {
				return mediaPath, "image/png", nil
			}
			return "", "", os.ErrPermission
		},
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			if !opts.Page.Untrusted || opts.Page.Session == nil || opts.Page.DevTools != mygo.DevToolsDisabled {
				return nil, fmt.Errorf("isolation options violated: %+v", opts.Page)
			}
			fw := newFakeWebView(opts)
			createdWVs = append(createdWVs, fw)
			return fw, nil
		},
	})
	t.Cleanup(mgr.Close)
	theme.With(theme.Compute(true, s.Hex("#339cff"), 0.5), func() {
		mgr.SyncTheme()
	})

	mountSurf := func(id string) *surfaceInstance {
		inst, merr := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: pluginID, DisplayName: "Bridge E2E Plugin", SurfaceID: id,
			Slot: uischema.SlotPanel, Entry: "ui/index.html", SessionID: sessionID,
		})
		bridgeMust(t, merr, "EnsureMounted "+id)
		return inst
	}
	inst, otherInst := mountSurf(surfaceID), mountSurf("other-surface")

	_, curCaller, handler := setupProtocolTestEnv(t, mgr)
	baseURL := PluginUIScheme + "://" + pluginID + "/" + encodedSurface
	pageURL := baseURL + "/index.html"
	bridgeURL := baseURL + "/__plume_bridge"
	gestureURL := baseURL + "/__plume_gesture"
	fileURL := baseURL + "/__plume_file"
	doReq := func(caller *mygo.Page, method, rawURL, body string) *httptest.ResponseRecorder {
		*curCaller = caller
		rec := httptest.NewRecorder()
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		handler.ServeHTTP(rec, httptest.NewRequest(method, rawURL, rdr))
		return rec
	}
	issueGesture := func() string {
		rec := doReq(inst.Page(), http.MethodPost, gestureURL, `{"eventType":"click","trusted":true}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s expected 200, got %d (%s)", gestureURL, rec.Code, rec.Body.String())
		}
		var env struct {
			OK   bool `json:"ok"`
			Data struct {
				GestureToken string `json:"gestureToken"`
			} `json:"data"`
		}
		bridgeMust(t, json.Unmarshal(rec.Body.Bytes(), &env), "decode gesture response")
		if !env.OK || len(env.Data.GestureToken) != 32 {
			t.Fatalf("unexpected gesture token response: %s", rec.Body.String())
		}
		return env.Data.GestureToken
	}

	// 1. 合法绑定 CallerPage 请求含编码冒号 surfaceId 的 staged index.html：断言 200、严格 CSP、主题变量与 Bridge 注入。
	recHTML := doReq(inst.Page(), http.MethodGet, pageURL, "")
	if recHTML.Code != http.StatusOK || recHTML.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("GET %s unexpected status/ct: %d %q (%s)", pageURL, recHTML.Code, recHTML.Header().Get("Content-Type"), recHTML.Body.String())
	}
	assertStrictSecurityHeaders(t, recHTML)
	for _, token := range []string{
		`<style id="plume-theme-vars">:root {`, `--plume-bg:`, `--plume-dark: 1;`,
		`window.__PLUME_PLUGIN_BOOT__={"pluginId":"com.e2e.uibridge","surfaceId":"ext:com.e2e.uibridge:panel:1"}`,
		`lockProp(window, "plume", plumeAPI, true)`, `<main id="root">Bridge UI</main>`,
	} {
		if !strings.Contains(recHTML.Body.String(), token) {
			t.Fatalf("injected HTML missing expected token %q", token)
		}
	}

	// 2. 未绑定/跨页/空 CallerPage 请求一律硬拒 403 Forbidden。
	for _, tc := range []struct {
		name   string
		caller *mygo.Page
	}{{"nil-caller", nil}, {"unbound-page", new(mygo.Page)}, {"cross-surface-page", otherInst.Page()}} {
		recDeny := doReq(tc.caller, http.MethodGet, pageURL, "")
		if recDeny.Code != http.StatusForbidden {
			t.Fatalf("%s GET %s expected 403, got %d", tc.name, pageURL, recDeny.Code)
		}
		assertStrictSecurityHeaders(t, recDeny)
	}

	// 3. 含编码 surfaceId 经 POST /__plume_bridge (remote.call) 真实穿透至外部插件子进程 ui.rpc。
	const rpcBody = `{"kind":"remote.call","method":"greet","args":{"name":"plume","n":32}}`
	recRPC := doReq(inst.Page(), http.MethodPost, bridgeURL, rpcBody)
	if recRPC.Code != http.StatusOK {
		t.Fatalf("POST %s expected 200, got %d (%s)", bridgeURL, recRPC.Code, recRPC.Body.String())
	}
	assertStrictSecurityHeaders(t, recRPC)
	var env struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recRPC.Body.Bytes(), &env); err != nil || !env.OK {
		t.Fatalf("unexpected bridge response envelope: err=%v body=%s", err, recRPC.Body.String())
	}
	var rpcData struct {
		Method, SurfaceID, SessionID, Greeting string
		Sum, PID                               int
	}
	bridgeMust(t, json.Unmarshal(env.Data, &rpcData), "decode ui.rpc data")
	livePID, running := rt.Host().RunningPID(pluginID)
	if !running || rpcData.PID != livePID || rpcData.Method != "greet" || rpcData.SurfaceID != surfaceID || rpcData.SessionID != sessionID || rpcData.Greeting != "hello:plume" || rpcData.Sum != 42 {
		t.Fatalf("unexpected live ui.rpc result: data=%+v running=%v livePID=%d", rpcData, running, livePID)
	}

	// 4. settings.set / settings.get 与 store.get 真实落盘闭环 + settings 广播。
	recSet := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"settings.set","key":"accent","value":"solar"}`)
	if recSet.Code != http.StatusOK {
		t.Fatalf("settings.set failed: %d (%s)", recSet.Code, recSet.Body.String())
	}
	if !strings.Contains(createdWVs[0].lastEval(), `"topic":"settings"`) {
		t.Fatalf("settings.set did not broadcast settings event: %s", createdWVs[0].lastEval())
	}
	recGet := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"settings.get","key":"accent"}`)
	if recGet.Code != http.StatusOK || !strings.Contains(recGet.Body.String(), `"solar"`) {
		t.Fatalf("settings.get failed: %d (%s)", recGet.Code, recGet.Body.String())
	}
	_, err = rt.InvokeCapability(ctx, pluginID, pluginapi.CapStoreWrite, "set", sessionID, json.RawMessage(`{"key":"k1","value":"v1"}`))
	bridgeMust(t, err, "seed store")
	recStore := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"store.get","key":"k1"}`)
	if recStore.Code != http.StatusOK || !strings.Contains(recStore.Body.String(), `"v1"`) {
		t.Fatalf("store.get failed: %d (%s)", recStore.Code, recStore.Body.String())
	}

	// 5. host_action（含宿主签发一次性 gestureToken 与 setTitle/setBadge/setUnread 元数据透传）。
	tokHost := issueGesture()
	recHost := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"host_action","action":"openExternal","target":"https://example.com","gestureToken":"`+tokHost+`"}`)
	if recHost.Code != http.StatusOK || len(hostActionCalls) != 1 {
		t.Fatalf("host_action openExternal failed: code=%d calls=%d body=%s", recHost.Code, len(hostActionCalls), recHost.Body.String())
	}
	if recReplay := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"host_action","action":"openExternal","target":"https://example.com","gestureToken":"`+tokHost+`"}`); recReplay.Code != http.StatusForbidden {
		t.Fatalf("replayed gestureToken must return 403, got %d", recReplay.Code)
	}
	recMeta := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"host_action","action":"setBadge","payload":{"count":5}}`)
	if recMeta.Code != http.StatusOK || mgr.SlotBadgeCount(pluginID, surfaceID, 0) != 5 {
		t.Fatalf("setBadge failed: code=%d badge=%d", recMeta.Code, mgr.SlotBadgeCount(pluginID, surfaceID, 0))
	}

	// 6. request.answer 经宿主一次性手势令牌穿透至 ResolveRequestFn。
	tokReq := issueGesture()
	recAns := doReq(inst.Page(), http.MethodPost, bridgeURL, `{"kind":"request.answer","requestId":"req-e2e-1","decision":"answer","value":{"ok":true},"gestureToken":"`+tokReq+`"}`)
	if recAns.Code != http.StatusOK || answeredReqID != "req-e2e-1" || answeredDecision != "answer" {
		t.Fatalf("request.answer failed: code=%d req=%q dec=%q body=%s", recAns.Code, answeredReqID, answeredDecision, recAns.Body.String())
	}

	// 7. media:// 受控只读流读取与穿越拦截。
	recMedia := doReq(inst.Page(), http.MethodGet, fileURL+"?path="+url.QueryEscape("media://"+sessionID+"/sample.png"), "")
	if recMedia.Code != http.StatusOK || recMedia.Header().Get("Content-Type") != "image/png" || recMedia.Body.String() != "\x89PNG\r\n\x1a\ne2e" {
		t.Fatalf("media:// stream failed: code=%d ct=%q body=%q", recMedia.Code, recMedia.Header().Get("Content-Type"), recMedia.Body.String())
	}
	if recEsc := doReq(inst.Page(), http.MethodGet, fileURL+"?path="+url.QueryEscape("media://"+sessionID+"/../sample.png"), ""); recEsc.Code != http.StatusForbidden {
		t.Fatalf("media:// traversal must return 403, got %d", recEsc.Code)
	}

	// 8. 跨页 CallerPage 发起 POST /__plume_bridge 同样硬拒 403。
	if recDeny := doReq(otherInst.Page(), http.MethodPost, bridgeURL, rpcBody); recDeny.Code != http.StatusForbidden {
		t.Fatalf("cross-surface POST %s expected 403, got %d", bridgeURL, recDeny.Code)
	}

	mgr.Close()
	bridgeMust(t, rt.Close(ctx), "rt.Close")
	if rt.Host().Stats().RunningProcs != 0 {
		t.Fatalf("expected 0 running procs after close, got %d", rt.Host().Stats().RunningProcs)
	}
	launcher.assertZeroResidual(t)
}
