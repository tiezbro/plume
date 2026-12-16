// manager_test.go 无头验证隔离 HTML 插件 WebView 管理器：双向 CallerPage 鉴权、staging 白名单防软链防穿越、
// 卡片/面板硬上限 LRU 与视口回收、模态遮挡协同、主题去重同步、Bridge 路由与手势守卫及插件停用零残留。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type fakeWebView struct {
	mu          sync.Mutex
	pg          *mygo.Page
	opts        mygo.WebViewOptions
	loadedURLs  []string
	evalScripts []string
	destroyed   atomic.Bool
}

func newFakeWebView(opts mygo.WebViewOptions) *fakeWebView {
	return &fakeWebView{pg: new(mygo.Page), opts: opts}
}

func (f *fakeWebView) WebView() *mygo.WebView { return nil }
func (f *fakeWebView) Page() *mygo.Page       { return f.pg }
func (f *fakeWebView) IsDestroyed() bool      { return f.destroyed.Load() }
func (f *fakeWebView) Destroy()               { f.destroyed.Store(true) }

func (f *fakeWebView) LoadURL(rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadedURLs = append(f.loadedURLs, rawURL)
	return nil
}

func (f *fakeWebView) Eval(js string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evalScripts = append(f.evalScripts, js)
	return nil
}

func (f *fakeWebView) evalCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.evalScripts)
}

func (f *fakeWebView) lastEval() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.evalScripts) == 0 {
		return ""
	}
	return f.evalScripts[len(f.evalScripts)-1]
}

func (f *fakeWebView) lastURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.loadedURLs) == 0 {
		return ""
	}
	return f.loadedURLs[len(f.loadedURLs)-1]
}

type stagedFixture struct {
	dir    string
	gen    string
	assets []pluginapi.AssetDigest
}

type fakeRuntime struct {
	mu          sync.Mutex
	staged      map[string]stagedFixture
	mountCh     chan pluginapi.UIMountRequest
	mountFn     func(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error)
	unmountFn   func(pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error
	activeGenFn func(pluginID string) (string, bool)
	instanceGen string
	unmounts    []pluginapi.UIUnmountBody
	unmountGens []string
	rpcs        []pluginapi.UIRPCRequest
	rpcGens     []string
	rpcSeqs     []uint64
	rpcFn       func(pluginID string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error)
	caps        []pluginapi.Capability
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		staged:      map[string]stagedFixture{},
		mountCh:     make(chan pluginapi.UIMountRequest, 32),
		instanceGen: "inst-gen-1",
	}
}

func (r *fakeRuntime) StagedUIAssets(pluginID string) (string, string, []pluginapi.AssetDigest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.staged[pluginID]
	return f.dir, f.gen, append([]pluginapi.AssetDigest(nil), f.assets...), ok
}

func (r *fakeRuntime) MountUI(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	select {
	case r.mountCh <- req:
	default:
	}
	r.mu.Lock()
	fn := r.mountFn
	gen := r.instanceGen
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req)
	}
	if gen == "" {
		gen = "inst-gen-1"
	}
	return json.RawMessage(`{"mounted":true}`), gen, nil
}

func (r *fakeRuntime) UnmountUI(_ context.Context, pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error {
	r.mu.Lock()
	r.unmounts = append(r.unmounts, body)
	r.unmountGens = append(r.unmountGens, instanceGeneration)
	fn := r.unmountFn
	r.mu.Unlock()
	if fn != nil {
		return fn(pluginID, instanceGeneration, body)
	}
	return nil
}

func (r *fakeRuntime) InstanceGeneration(pluginID string) (string, bool) {
	r.mu.Lock()
	fn := r.activeGenFn
	r.mu.Unlock()
	if fn != nil {
		return fn(pluginID)
	}
	return "", false
}

func (r *fakeRuntime) InvokeUIRPC(_ context.Context, pluginID, instanceGeneration string, mountSeq uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	r.mu.Lock()
	r.rpcs = append(r.rpcs, req)
	r.rpcGens = append(r.rpcGens, instanceGeneration)
	r.rpcSeqs = append(r.rpcSeqs, mountSeq)
	fn := r.rpcFn
	r.mu.Unlock()
	if fn != nil {
		return fn(pluginID, req)
	}
	return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
}

func (r *fakeRuntime) InvokeCapability(_ context.Context, _ string, cap pluginapi.Capability, _, _ string, _ json.RawMessage) (json.RawMessage, error) {
	r.mu.Lock()
	r.caps = append(r.caps, cap)
	r.mu.Unlock()
	return json.RawMessage(`{"ok":true}`), nil
}

func (r *fakeRuntime) unmountSurfaceIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.unmounts))
	for i, u := range r.unmounts {
		out[i] = u.SurfaceID
	}
	return out
}

func newTestHarness(t *testing.T, extra ...func(*ManagerConfig)) (*Manager, *fakeRuntime, *[]*fakeWebView) {
	t.Helper()
	rt := newFakeRuntime()
	var created []*fakeWebView
	var mu sync.Mutex
	cfg := ManagerConfig{
		Runtime:     rt,
		SessionIDFn: func() string { return "sess-active" },
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			if !opts.Page.Untrusted || opts.Page.Session == nil || opts.Page.DevTools != mygo.DevToolsDisabled {
				return nil, fmt.Errorf("isolation options violated: %+v", opts.Page)
			}
			fw := newFakeWebView(opts)
			mu.Lock()
			created = append(created, fw)
			mu.Unlock()
			return fw, nil
		},
	}
	for _, fn := range extra {
		fn(&cfg)
	}
	mgr := NewManager(cfg)
	t.Cleanup(mgr.Close)
	return mgr, rt, &created
}

func TestAuthorizeCallerPageCrossPageRejected(t *testing.T) {
	mgr, rt, created := newTestHarness(t)
	instA, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.alpha", SurfaceID: "surf-a", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount alpha: %v", err)
	}
	instB, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.beta", SurfaceID: "surf-b", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount beta: %v", err)
	}
	if !mgr.AuthorizeCallerPage("com.demo.alpha", "surf-a", instA.Page()) {
		t.Fatal("bound page must be authorized")
	}
	if mgr.AuthorizeCallerPage("com.demo.alpha", "surf-b", instA.Page()) ||
		mgr.AuthorizeCallerPage("com.demo.beta", "surf-a", instA.Page()) ||
		mgr.AuthorizeCallerPage("com.demo.alpha", "surf-a", instB.Page()) ||
		mgr.AuthorizeCallerPage("com.demo.alpha", "surf-a", nil) {
		t.Fatal("cross-page, cross-plugin, or nil caller must be rejected")
	}
	if got := (*created)[0].lastURL(); got != SurfaceURL("com.demo.alpha", "surf-a", "ui/index.html") {
		t.Fatalf("unexpected URL: %q", got)
	}
	select {
	case req := <-rt.mountCh:
		if req.SurfaceID == "" {
			t.Fatal("expected async MountUI surfaceId")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async MountUI")
	}
}

func TestResolveStagedFileWhitelistAndSymlinkGuard(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	root := t.TempDir()
	uiDir := filepath.Join(root, "ui")
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	_ = os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<h1>ok</h1>"), 0o600)
	_ = os.WriteFile(filepath.Join(uiDir, "secret.txt"), []byte("nope"), 0o600)
	_ = os.WriteFile(outside, []byte("escape"), 0o600)
	if err := os.Symlink(outside, filepath.Join(uiDir, "link.html")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	rt.staged["com.demo.ui"] = stagedFixture{
		dir: uiDir,
		gen: "g1",
		assets: []pluginapi.AssetDigest{
			{Path: "ui/index.html", SHA256: strings.Repeat("a", 64)},
			{Path: "ui/link.html", SHA256: strings.Repeat("b", 64)},
		},
	}
	if got, ok := mgr.ResolveStagedFile("com.demo.ui", "s1", "ui/index.html"); !ok || filepath.Base(got) != "index.html" {
		t.Fatalf("expected whitelisted asset to resolve, got %q ok=%v", got, ok)
	}
	if got, ok := mgr.ResolveStagedFile("com.demo.ui", "s1", "index.html"); !ok || filepath.Base(got) != "index.html" {
		t.Fatalf("expected relative sub-path asset to resolve, got %q ok=%v", got, ok)
	}
	for _, bad := range []string{"ui/secret.txt", "../outside.txt", "ui/../outside.txt", "ui/link.html", `ui\index.html`, ""} {
		if abs, ok := mgr.ResolveStagedFile("com.demo.ui", "s1", bad); ok {
			t.Fatalf("expected %q rejected, got %q", bad, abs)
		}
	}
}

func TestResolveDocumentFileExactBindingOnly(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	dir := t.TempDir()
	docA, docB := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "b.pdf")
	_ = os.WriteFile(docA, []byte("pdf-a"), 0o600)
	_ = os.WriteFile(docB, []byte("pdf-b"), 0o600)

	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.doc", SurfaceID: "doc-1", Slot: uischema.SlotDocumentViewer, DocumentPath: docA,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.doc", SurfaceID: "panel-1", Slot: uischema.SlotPanel, DocumentPath: docA,
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok := mgr.ResolveDocumentFile("com.demo.doc", "doc-1", docA); !ok || filepath.Base(got) != "a.pdf" {
		t.Fatalf("expected bound document to resolve, got %q ok=%v", got, ok)
	}
	if _, ok := mgr.ResolveDocumentFile("com.demo.doc", "doc-1", docB); ok {
		t.Fatal("different document path must be rejected")
	}
	if _, ok := mgr.ResolveDocumentFile("com.demo.doc", "panel-1", docA); ok {
		t.Fatal("non-document_viewer slot must not resolve document files")
	}
}

func TestCardCapLRUEvictionAndViewportRecycle(t *testing.T) {
	mgr, rt, created := newTestHarness(t)
	for i := 1; i <= 5; i++ {
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.cards", SurfaceID: fmt.Sprintf("card-%d", i), Slot: uischema.SlotToolCard,
		}); err != nil {
			t.Fatalf("mount card-%d: %v", i, err)
		}
	}
	if _, cards, _ := mgr.ActiveCounts(); cards != MaxActiveCardWebViews {
		t.Fatalf("card cap violated: got %d want %d", cards, MaxActiveCardWebViews)
	}
	if !(*created)[0].IsDestroyed() || mgr.AuthorizeCallerPage("com.demo.cards", "card-1", (*created)[0].Page()) {
		t.Fatal("oldest card-1 must be destroyed and unbound by LRU eviction")
	}

	mgr.MarkCardVisible("card-2", true)
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.cards", SurfaceID: "card-6", Slot: uischema.SlotConversationCard,
	}); err != nil {
		t.Fatalf("mount card-6: %v", err)
	}
	if _, ok := mgr.Instance("card-2"); !ok {
		t.Fatal("touched card-2 should stay active")
	}
	if _, ok := mgr.Instance("card-3"); ok {
		t.Fatal("least-recently-seen card-3 should be evicted")
	}

	mgr.MarkCardVisible("card-2", false)
	if _, ok := mgr.Instance("card-2"); ok || !(*created)[1].IsDestroyed() {
		t.Fatal("card-2 must be destroyed on viewport exit")
	}
	if len(rt.unmountSurfaceIDs()) < 3 {
		t.Fatalf("expected UnmountUI calls for evicted/offscreen cards, got %v", rt.unmountSurfaceIDs())
	}
}

func TestPanelCapLRUEviction(t *testing.T) {
	mgr, rt, created := newTestHarness(t)
	slots := []uischema.SlotKind{
		uischema.SlotPanel, uischema.SlotPage, uischema.SlotSettings,
		uischema.SlotDocumentViewer, uischema.SlotPanel, uischema.SlotPage, uischema.SlotPanel,
	}
	for i, slot := range slots {
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.panels", SurfaceID: fmt.Sprintf("panel-%d", i+1), Slot: slot,
		}); err != nil {
			t.Fatalf("mount panel-%d: %v", i+1, err)
		}
	}
	if _, _, panels := mgr.ActiveCounts(); panels != MaxActivePanelWebViews {
		t.Fatalf("panel cap violated: got %d want %d", panels, MaxActivePanelWebViews)
	}
	if !(*created)[0].IsDestroyed() {
		t.Fatal("oldest panel-1 should be evicted")
	}
	if got := rt.unmountSurfaceIDs(); len(got) == 0 || got[0] != "panel-1" {
		t.Fatalf("expected panel-1 UnmountUI, got %v", got)
	}
}

func TestModalOccludedAndSyncThemeDedup(t *testing.T) {
	var invalidates atomic.Int32
	mgr, _, created := newTestHarness(t, func(cfg *ManagerConfig) {
		cfg.OnInvalidate = func() { invalidates.Add(1) }
	})
	for _, id := range []string{"p1", "p2"} {
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.theme", SurfaceID: id, Slot: uischema.SlotPanel,
		}); err != nil {
			t.Fatal(err)
		}
	}

	mgr.SetModalOccluded(true)
	mgr.SetModalOccluded(true)
	if !mgr.IsModalOccluded() || invalidates.Load() != 1 {
		t.Fatalf("expected single invalidate on occlusion, occluded=%v inv=%d", mgr.IsModalOccluded(), invalidates.Load())
	}
	mgr.SetModalOccluded(false)
	if mgr.IsModalOccluded() || invalidates.Load() != 2 {
		t.Fatalf("expected restore invalidate, inv=%d", invalidates.Load())
	}

	// P0-4：设置页位于设置弹窗内部，不受 settingsModalOpen 自身遮挡，仅在二级弹窗覆盖其上时隐藏。
	mgr.SetOcclusionState(false, true, false)
	if mgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("SlotSettings must NOT be occluded by settingsModalOpen itself")
	}
	if !mgr.IsOccludedFor(uischema.SlotPanel) || !mgr.IsOccludedFor(uischema.SlotPage) || !mgr.IsOccludedFor(uischema.SlotToolCard) {
		t.Fatal("non-settings slots must be occluded while settingsModalOpen is true")
	}
	mgr.SetOcclusionState(true, true, false)
	if mgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("SlotSettings must remain visible when secondaryAboveSettings is false")
	}
	mgr.SetOcclusionState(false, true, true)
	if !mgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("SlotSettings must be occluded when secondaryAboveSettings is true")
	}
	mgr.SetOcclusionState(false, false, false)
	if mgr.IsModalOccluded() || mgr.IsOccludedFor(uischema.SlotPanel) || mgr.IsOccludedFor(uischema.SlotSettings) {
		t.Fatal("all slots must recover after occlusion clears")
	}

	lightCSS := BuildPaletteCSS(theme.Compute(false, s.Color{}, 0.5))
	dark := theme.Compute(true, s.Color{}, 0.5)
	darkCSS := BuildPaletteCSS(dark)
	if !strings.Contains(lightCSS, "--plume-dark: 0;") || !strings.Contains(darkCSS, "--plume-dark: 1;") ||
		!strings.Contains(darkCSS, "--plume-success:") || !strings.Contains(darkCSS, "--plume-radius-card:") {
		t.Fatalf("BuildPaletteCSS missing required tokens")
	}
	theme.With(dark, func() {
		mgr.SyncTheme()
		mgr.SyncTheme()
	})
	if (*created)[0].evalCount() != 1 || (*created)[1].evalCount() != 1 {
		t.Fatalf("expected deduplicated single theme eval, got %d/%d", (*created)[0].evalCount(), (*created)[1].evalCount())
	}
	if mgr.ResolveThemeCSS("com.demo.theme", "p1") != darkCSS {
		t.Fatal("ResolveThemeCSS did not reflect synced dark palette")
	}
}

func TestHandleBridgeCallRoutingGestureAndUnmountPlugin(t *testing.T) {
	var hostActions []uischema.HostAction
	var resizedH float32
	type resolvedReq struct {
		pluginID, surfaceID, reqID, decision string
		payload                              string
	}
	var resolved []resolvedReq
	mgr, rt, created := newTestHarness(t, func(cfg *ManagerConfig) {
		cfg.HostActionFn = func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
			hostActions = append(hostActions, act)
			return json.RawMessage(`{"accepted":true}`), nil
		}
		cfg.ResolveRequestFn = func(_ context.Context, pid, sid, reqID, decision string, payload json.RawMessage) (json.RawMessage, error) {
			resolved = append(resolved, resolvedReq{pid, sid, reqID, decision, string(payload)})
			return json.RawMessage(`{"resolved":true}`), nil
		}
		cfg.OnResize = func(_ string, h float32) { resizedH = h }
	})

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time { return now }

	instA, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.rpc", SurfaceID: "s-a", Slot: uischema.SlotPanel, SessionID: "sess-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	instCard, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.rpc", SurfaceID: "s-card", Slot: uischema.SlotRequestCard, SessionID: "sess-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	instB, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.keep", SurfaceID: "s-b", Slot: uischema.SlotPanel,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instB.Page(), BridgeRequest{Kind: "remote.call", Method: "ping"}); err == nil {
		t.Fatal("cross-page HandleBridgeCall must fail")
	}
	if raw, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{
		Kind: "remote.call", Method: "loadData", Args: json.RawMessage(`{"page":1}`),
	}); err != nil || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("remote.call failed: raw=%s err=%v", raw, err)
	}
	evalBeforeSettings := (*created)[0].evalCount()
	cardEvalBeforeSettings := (*created)[1].evalCount()
	keepEvalBeforeSettings := (*created)[2].evalCount()
	for _, req := range []BridgeRequest{
		{Kind: "settings.get", Key: "theme"},
		{Kind: "settings.set", Key: "theme", Value: json.RawMessage(`"dark"`)},
		{Kind: "store.get", Key: "last"},
		{Kind: "sessionStore.get", Key: "draft"},
	} {
		if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), req); err != nil {
			t.Fatalf("%s failed: %v", req.Kind, err)
		}
	}
	if len(rt.caps) != 4 {
		t.Fatalf("expected 4 capability calls, got %d", len(rt.caps))
	}
	// P0-9：settings.set 必须向该插件全部活跃 WebView 广播 "settings" 事件，不影响其他插件。
	if (*created)[0].evalCount() != evalBeforeSettings+1 || (*created)[1].evalCount() != cardEvalBeforeSettings+1 || (*created)[2].evalCount() != keepEvalBeforeSettings {
		t.Fatalf("settings.set broadcast mismatch: pA=%d cardA=%d pB=%d", (*created)[0].evalCount(), (*created)[1].evalCount(), (*created)[2].evalCount())
	}
	if !strings.Contains((*created)[1].lastEval(), `"topic":"settings"`) {
		t.Fatalf("expected settings event payload, got %s", (*created)[1].lastEval())
	}

	// P0-9：NotifySessionChanged 向全部活跃 WebView 广播 "session" 事件。
	mgr.NotifySessionChanged("sess-switched")
	for i := 0; i < 3; i++ {
		if !strings.Contains((*created)[i].lastEval(), `"topic":"session"`) || !strings.Contains((*created)[i].lastEval(), `"sess-switched"`) {
			t.Fatalf("surface %d missing session broadcast: %s", i, (*created)[i].lastEval())
		}
	}

	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{Kind: "resize", Height: 9999}); err != nil {
		t.Fatalf("resize failed: %v", err)
	}
	if resizedH != 2400 || mgr.SurfaceHeight("s-a", 100) != 2400 {
		t.Fatalf("expected clamped 2400, got cb=%v stored=%v", resizedH, mgr.SurfaceHeight("s-a", 100))
	}

	// P0-3：拒绝缺失令牌与前端自造 "gt:1" 伪令牌。
	for _, badTok := range []string{"", "gt:1", "tok_valid_1"} {
		if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{
			Kind: "host_action", Action: string(uischema.HostActionOpenExternal), Target: "https://example.com", GestureToken: badTok,
		}); err == nil {
			t.Fatalf("forged/empty gestureToken %q must be rejected", badTok)
		}
	}
	if len(hostActions) != 0 {
		t.Fatalf("rejected host actions must not reach HostActionFn, got %d", len(hostActions))
	}
	// 签发一次性宿主令牌，首次成功、二次重放必败。
	tokExt, err := mgr.IssueGestureToken("com.demo.rpc", "s-a", instA.Page(), "click")
	if err != nil || len(tokExt) != 32 {
		t.Fatalf("IssueGestureToken failed: tok=%q err=%v", tokExt, err)
	}
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{
		Kind: "host_action", Action: string(uischema.HostActionOpenExternal), Target: "https://example.com", GestureToken: tokExt,
	}); err != nil {
		t.Fatalf("valid host_action failed: %v", err)
	}
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{
		Kind: "host_action", Action: string(uischema.HostActionOpenExternal), Target: "https://example.com", GestureToken: tokExt,
	}); err == nil || len(hostActions) != 1 {
		t.Fatalf("replayed gestureToken must be rejected, err=%v actions=%d", err, len(hostActions))
	}
	// 过期令牌必败。
	tokExpired, err := mgr.IssueGestureToken("com.demo.rpc", "s-a", instA.Page(), "click")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(31 * time.Second)
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{
		Kind: "host_action", Action: string(uischema.HostActionOpenExternal), Target: "https://example.com", GestureToken: tokExpired,
	}); err == nil {
		t.Fatal("expired gestureToken must be rejected")
	}

	// P0-3：非顶层卡片（SlotPanel）即使持有合法宿主令牌也严禁发起 send；顶层卡片（SlotRequestCard）允许。
	tokPanelSend, err := mgr.IssueGestureToken("com.demo.rpc", "s-a", instA.Page(), "click")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), BridgeRequest{Kind: "send", Text: "hi", GestureToken: tokPanelSend}); err == nil {
		t.Fatal("send from SlotPanel must be rejected")
	}
	tokCardSend, err := mgr.IssueGestureToken("com.demo.rpc", "s-card", instCard.Page(), "click")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-card", instCard.Page(), BridgeRequest{Kind: "send", Text: "hi", GestureToken: tokCardSend}); err != nil {
		t.Fatalf("send from SlotRequestCard with host gestureToken failed: %v", err)
	}

	// P0-1：request.{answer,decline,allowAuto} 路由至 ResolveRequestFn，绝不误调 CapHumanRequest。
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-card", instCard.Page(), BridgeRequest{Kind: "request.answer", RequestID: "r1", GestureToken: "gt:forged"}); err == nil {
		t.Fatal("request.answer with forged gestureToken must fail")
	}
	tokReq, err := mgr.IssueGestureToken("com.demo.rpc", "s-card", instCard.Page(), "click")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-card", instCard.Page(), BridgeRequest{
		Kind: "request.allowAuto", RequestID: "r1", Value: json.RawMessage(`{"scope":"session"}`), GestureToken: tokReq,
	}); err != nil {
		t.Fatalf("request.allowAuto failed: %v", err)
	}
	if len(resolved) != 1 || resolved[0].reqID != "r1" || resolved[0].decision != "allowAuto" || resolved[0].surfaceID != "s-card" {
		t.Fatalf("unexpected ResolveRequestFn call: %+v", resolved)
	}
	if len(rt.caps) != 4 {
		t.Fatalf("request decision must not invoke CapHumanRequest capability, got caps=%v", rt.caps)
	}

	// P0-8：setBadge/setTitle/setUnread 实时更新 Manager 元数据表并在 UnmountPlugin 时清空。
	for _, req := range []BridgeRequest{
		{Kind: "host_action", Action: string(uischema.HostActionSetBadge), Payload: map[string]any{"count": float64(7)}},
		{Kind: "host_action", Action: string(uischema.HostActionSetTitle), Payload: map[string]any{"title": "Live Panel"}},
		{Kind: "host_action", Action: string(uischema.HostActionSetUnread), Payload: map[string]any{"unread": true}},
	} {
		if _, err := mgr.HandleBridgeCall(ctx, "com.demo.rpc", "s-a", instA.Page(), req); err != nil {
			t.Fatalf("%s failed: %v", req.Action, err)
		}
	}
	if meta, ok := mgr.SlotMeta("com.demo.rpc", "s-a"); !ok || meta.BadgeCount != 7 || meta.Title != "Live Panel" || !meta.Unread {
		t.Fatalf("unexpected SlotMeta: ok=%v meta=%+v", ok, meta)
	}

	beforeEval := (*created)[0].evalCount()
	mgr.DispatchHTMLEvent("com.demo.rpc", "s-a", "tick", map[string]any{"n": 1})
	if (*created)[0].evalCount() != beforeEval+1 {
		t.Fatal("DispatchHTMLEvent did not eval script")
	}

	mgr.UnmountPlugin("com.demo.rpc", UnmountAllMountSeq)
	if !(*created)[0].IsDestroyed() || mgr.AuthorizeCallerPage("com.demo.rpc", "s-a", instA.Page()) {
		t.Fatal("UnmountPlugin must destroy handles and unbind pages")
	}
	if _, ok := mgr.SlotMeta("com.demo.rpc", "s-a"); ok {
		t.Fatal("UnmountPlugin must clear slot metadata")
	}
	if !mgr.AuthorizeCallerPage("com.demo.keep", "s-b", instB.Page()) {
		t.Fatal("UnmountPlugin must not affect other plugins")
	}

	mgr.Close()
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.keep", SurfaceID: "s-c", Slot: uischema.SlotPanel,
	}); !errors.Is(err, ErrManagerClosed) {
		t.Fatalf("expected ErrManagerClosed after Close, got %v", err)
	}
}

func TestExternalUIAdapterZeroOutputAndDualLayerSlots(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	surfState := pluginsurface.NewState(nil)
	var slots []ExternalSlotEntry
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr, Surfaces: surfState, CatalogFn: func() []ExternalSlotEntry { return slots },
	})
	m := locales.Messages{}

	if len(adapter.RailPages(m)) != 0 || len(adapter.PanelSpecs(m)) != 0 ||
		len(adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m)) != 0 ||
		len(adapter.SessionBadges(stateplugins.SidebarSessionReq{}, m)) != 0 ||
		len(adapter.SessionMenuItems(stateplugins.SidebarSessionReq{}, m)) != 0 ||
		adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "x"}) {
		t.Fatal("adapter with no external slots must produce zero output")
	}

	slots = []ExternalSlotEntry{
		{PluginID: "com.demo.ext", DisplayName: "Demo", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "home", Title: "Home", Entry: "ui/index.html", Order: 10}},
		{PluginID: "com.demo.ext", DisplayName: "Demo", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "inspect", Title: "Inspect", Entry: "ui/panel.html", MultiInstance: true}},
		{PluginID: "com.demo.ext", DisplayName: "Demo", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotToolCard, ID: "jira", Title: "Jira", Entry: "ui/card.html", Tools: []string{"jira_issue"}}},
	}
	surfState.SetSurfaces([]pluginsurface.Surface{{
		Owner: "com.demo.ext", OwnerName: "Demo", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotEnvSection, ID: "status",
			Title: "Cluster", Position: uischema.EnvPositionTop, Nodes: []uischema.Node{{Kind: uischema.NodeText, Text: "healthy"}},
		},
	}})

	if pages := adapter.RailPages(m); len(pages) != 1 || pages[0].ID != "ext:com.demo.ext:home" {
		t.Fatalf("unexpected RailPages: %+v", pages)
	}
	if panels := adapter.PanelSpecs(m); len(panels) != 1 || !panels[0].Multiple || !isValidSurfaceID(panelSurfaceID(panels[0].Kind, 7, true)) {
		t.Fatalf("unexpected PanelSpecs or invalid surfaceId: %+v", panels)
	}
	if !adapter.MatchToolCard(stateplugins.ToolCardReq{ToolName: "jira_issue"}) {
		t.Fatal("expected MatchToolCard to match declared tool")
	}
	if secs := adapter.EnvironmentSections(stateplugins.EnvironmentSectionReq{}, m); len(secs) != 1 || secs[0].Place != environment.PlaceHead {
		t.Fatalf("unexpected EnvironmentSections: %+v", secs)
	}
}

func TestCreateIsolatedWebViewOmitsAboutBlankAndLocksNavigation(t *testing.T) {
	mgr, _, created := newTestHarness(t)
	darkPal := theme.Compute(true, s.Color{}, 0.5)
	theme.With(darkPal, func() {
		mgr.SyncTheme()
	})

	_, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.plumeai.codex", SurfaceID: "ext:com.plumeai.codex:codex-settings",
		Slot: uischema.SlotSettings, Entry: "ui/settings.html",
	})
	if err != nil {
		t.Fatalf("mount settings surface: %v", err)
	}
	if len(*created) != 1 {
		t.Fatalf("expected 1 webview created, got %d", len(*created))
	}
	fw := (*created)[0]
	if fw.opts.URL != "" {
		t.Fatalf("isolated webview initial opts.URL must be empty to avoid about:blank programmatic race, got %q", fw.opts.URL)
	}
	wantBg := strings.ToLower(theme.ColorToHex(darkPal.Shell))
	if fw.opts.BackgroundColor != wantBg {
		t.Fatalf("isolated webview BackgroundColor = %q, want %q", fw.opts.BackgroundColor, wantBg)
	}
	wantURL := SurfaceURL("com.plumeai.codex", "ext:com.plumeai.codex:codex-settings", "ui/settings.html")
	if got := fw.lastURL(); got != wantURL {
		t.Fatalf("loaded URL = %q, want %q", got, wantURL)
	}

	for _, allowed := range []string{
		wantURL,
		"PLUME-PLUGIN-UI://COM.PLUMEAI.CODEX/ext:com.plumeai.codex:codex-settings/ui/settings.html",
	} {
		if !isAllowedSurfaceNavigation("com.plumeai.codex", allowed) {
			t.Fatalf("expected same-plugin URL %q allowed", allowed)
		}
	}
	for _, blocked := range []string{
		"",
		"about:blank",
		"https://example.com/",
		"http://127.0.0.1/",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"plume-plugin-ui://com.other.plugin/surf/ui/index.html",
		"plume-preview://snap-1/index.html",
	} {
		if isAllowedSurfaceNavigation("com.plumeai.codex", blocked) {
			t.Fatalf("expected URL %q blocked", blocked)
		}
	}
	if isAllowedSurfaceNavigation("", wantURL) {
		t.Fatal("empty pluginID must reject all navigations")
	}
}

func TestSlotMetaCrossPluginIsolation(t *testing.T) {
	var hostActionCalls int
	mgr, _, _ := newTestHarness(t, func(cfg *ManagerConfig) {
		cfg.HostActionFn = func(_ context.Context, _ string, _ uischema.HostAction) (json.RawMessage, error) {
			hostActionCalls++
			return json.RawMessage(`{"ok":true}`), nil
		}
	})

	// 1. normalizeMetaKey 对 "ext:" 前缀强制校验归属调用插件，拒绝跨插件与前缀碰撞键。
	if got := normalizeMetaKey("com.demo.a", "panel"); got != "ext:com.demo.a:panel" {
		t.Fatalf("short key normalize failed: got=%q", got)
	}
	if got := normalizeMetaKey("com.demo.a", "ext:com.demo.a:panel:1"); got != "ext:com.demo.a:panel:1" {
		t.Fatalf("own ext key should pass: got=%q", got)
	}
	for _, tc := range []struct{ pid, target string }{
		{"com.evil", "ext:com.victim:panel:1"},
		{"com.evil", "ext:com.evil2:panel:1"},
		{"com.evil", "ext:com.evil:"},
		{"", "ext:com.victim:panel:1"},
	} {
		if got := normalizeMetaKey(tc.pid, tc.target); got != "" {
			t.Fatalf("normalizeMetaKey(%q, %q) = %q, want empty", tc.pid, tc.target, got)
		}
	}

	// 2. 直接调用 SetSlotTitle/SetSlotUnread/SetSlotBadge 不得跨插件覆写受害插件元信息，也不得递增版本号。
	victimKind := externalSlotKey("com.victim", "panel")
	victimTabKey := panelSurfaceID(victimKind, 1, true)
	mgr.SetSlotTitle("com.victim", victimTabKey, "Victim Tab")
	mgr.SetSlotUnread("com.victim", victimTabKey, false)
	mgr.SetSlotBadge("com.victim", "home", 3)
	verBefore := mgr.SlotMetaVersion()

	mgr.SetSlotTitle("com.evil", victimTabKey, "Hacked Title")
	mgr.SetSlotUnread("com.evil", victimTabKey, true)
	mgr.SetSlotBadge("com.evil", externalSlotKey("com.victim", "home"), 999)
	if mgr.SlotMetaVersion() != verBefore {
		t.Fatalf("cross-plugin SetSlot* must not bump SlotMetaVersion: before=%d after=%d", verBefore, mgr.SlotMetaVersion())
	}
	if meta, ok := mgr.PanelMeta(1, victimKind); !ok || meta.Title != "Victim Tab" || meta.Unread {
		t.Fatalf("victim PanelMeta was mutated by another plugin: ok=%v meta=%+v", ok, meta)
	}
	if badge := mgr.SlotBadgeCount("com.victim", "home", 0); badge != 3 {
		t.Fatalf("victim badge was mutated by another plugin: got=%d", badge)
	}

	// 3. Bridge host_action 跨插件覆写返回 CodePermissionDenied 且绝不转发 HostActionFn。
	evilInst, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.evil", SurfaceID: externalSlotKey("com.evil", "panel"), Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount evil panel: %v", err)
	}
	for _, req := range []BridgeRequest{
		{Kind: "host_action", Action: string(uischema.HostActionSetTitle), Target: victimTabKey, Payload: map[string]any{"title": "Pwned"}},
		{Kind: "host_action", Action: string(uischema.HostActionSetUnread), Target: victimTabKey, Payload: map[string]any{"unread": true}},
		{Kind: "host_action", Action: string(uischema.HostActionSetBadge), Target: externalSlotKey("com.victim", "home"), Payload: map[string]any{"count": 77}},
	} {
		_, callErr := mgr.HandleBridgeCall(context.Background(), "com.evil", externalSlotKey("com.evil", "panel"), evilInst.Page(), req)
		var perr *pluginapi.Error
		if !errors.As(callErr, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("cross-plugin bridge %s must return CodePermissionDenied, got %v", req.Action, callErr)
		}
	}
	if hostActionCalls != 0 {
		t.Fatalf("rejected cross-plugin meta action must not invoke HostActionFn, calls=%d", hostActionCalls)
	}
	if meta, ok := mgr.PanelMeta(1, victimKind); !ok || meta.Title != "Victim Tab" || meta.Unread {
		t.Fatalf("victim PanelMeta mutated via bridge: ok=%v meta=%+v", ok, meta)
	}
}
