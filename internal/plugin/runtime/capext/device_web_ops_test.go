// device_web_ops_test.go 验证 web.preview 与 web.browser 能力网关的全部动作路由、
// 租约校验与停用回滚、请求/响应 Validate 契约门禁及哨兵错误码脱敏映射。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

type fakeWebHost struct {
	mu           sync.Mutex
	revoked      map[WebLease]bool
	revokeCalls  []WebLease
	lastPreview  string
	lastBrowser  string
	lastSessID   string
	lastCtxSess  string
	nextErr      error
	badResp      bool
	revokeInCall bool
}

func newFakeWebHost() *fakeWebHost {
	return &fakeWebHost{revoked: map[WebLease]bool{}}
}

func (f *fakeWebHost) RevokeLease(lease WebLease) {
	f.mu.Lock()
	defer f.mu.Unlock()
	norm := lease.Normalized()
	f.revoked[norm] = true
	f.revokeCalls = append(f.revokeCalls, norm)
}

func (f *fakeWebHost) IsLeaseRevoked(lease WebLease) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revoked[lease.Normalized()]
}

func (f *fakeWebHost) popErr(lease WebLease) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revokeInCall {
		f.revoked[lease.Normalized()] = true
		f.revokeInCall = false
	}
	err := f.nextErr
	f.nextErr = nil
	return err
}

func sampleArtifact(id, sid string) pluginapi.PreviewArtifactView {
	return pluginapi.PreviewArtifactView{
		SnapshotID: id,
		SessionID:  sid,
		Title:      "Interactive Chart",
		SourceKind: "html",
		Height:     420,
		Published:  true,
	}
}

func sampleTab(id, sid string) pluginapi.BrowserTabView {
	return pluginapi.BrowserTabView{
		ID:            id,
		SessionID:     sid,
		URL:           "https://example.com/docs",
		Title:         "Example Docs",
		ActiveForUser: true,
		Loaded:        true,
		CanGoBack:     true,
	}
}

func (f *fakeWebHost) PreviewCreate(_ context.Context, lease WebLease, req pluginapi.WebPreviewCreateRequest) (pluginapi.WebPreviewCreateResponse, error) {
	f.mu.Lock()
	f.lastPreview, f.lastSessID = "create", req.SessionID
	bad := f.badResp
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebPreviewCreateResponse{}, err
	}
	if bad {
		return pluginapi.WebPreviewCreateResponse{Artifact: pluginapi.PreviewArtifactView{SnapshotID: "INVALID_ID"}}, nil
	}
	id := req.SnapshotID
	if id == "" {
		id = "snap-1"
	}
	return pluginapi.WebPreviewCreateResponse{Artifact: sampleArtifact(id, req.SessionID), OK: true, Width: 800}, nil
}

func (f *fakeWebHost) PreviewGet(ctx context.Context, lease WebLease, req pluginapi.WebPreviewGetRequest) (pluginapi.PreviewArtifactView, error) {
	f.mu.Lock()
	f.lastPreview = "get"
	f.lastCtxSess = WebSessionIDFromContext(ctx)
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	return sampleArtifact(req.SnapshotID, "sess-1"), nil
}

func (f *fakeWebHost) PreviewList(_ context.Context, lease WebLease, req pluginapi.WebPreviewListRequest) (pluginapi.WebPreviewListResponse, error) {
	f.mu.Lock()
	f.lastPreview, f.lastSessID = "list", req.SessionID
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebPreviewListResponse{}, err
	}
	return pluginapi.WebPreviewListResponse{
		Items:  []pluginapi.PreviewArtifactView{sampleArtifact("snap-1", req.SessionID)},
		Total:  1,
		Offset: req.Offset,
		Limit:  20,
	}, nil
}

func (f *fakeWebHost) PreviewSetTweaks(_ context.Context, lease WebLease, req pluginapi.WebPreviewSetTweaksRequest) (pluginapi.PreviewArtifactView, error) {
	f.mu.Lock()
	f.lastPreview = "set_tweaks"
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	art := sampleArtifact(req.SnapshotID, "sess-1")
	art.DirtyForModel = req.MarkDirty
	return art, nil
}

func (f *fakeWebHost) PreviewCapture(_ context.Context, lease WebLease, req pluginapi.WebPreviewCaptureRequest) (pluginapi.WebPreviewCaptureResponse, error) {
	f.mu.Lock()
	f.lastPreview = "capture"
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	return pluginapi.WebPreviewCaptureResponse{
		SnapshotID: req.SnapshotID,
		MediaRef:   "media://sess-1/shot.png",
		MIME:       "image/png",
		Width:      640,
		Height:     480,
		Bytes:      2048,
	}, nil
}

func (f *fakeWebHost) PreviewDrainDirty(_ context.Context, lease WebLease, req pluginapi.WebPreviewDrainDirtyRequest) (pluginapi.WebPreviewDrainDirtyResponse, error) {
	f.mu.Lock()
	f.lastPreview, f.lastSessID = "drain_dirty", req.SessionID
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebPreviewDrainDirtyResponse{}, err
	}
	return pluginapi.WebPreviewDrainDirtyResponse{
		SessionID: req.SessionID,
		Changes:   []pluginapi.PreviewStateChangeView{{SnapshotID: "snap-1", Title: "Chart", Version: 2}},
	}, nil
}

func (f *fakeWebHost) PreviewControl(_ context.Context, lease WebLease, req pluginapi.WebPreviewControlRequest) (pluginapi.PreviewArtifactView, error) {
	f.mu.Lock()
	f.lastPreview = "control:" + req.Op
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	art := sampleArtifact(req.SnapshotID, "sess-1")
	art.InPanel = req.Op == "move_to_panel"
	return art, nil
}

func (f *fakeWebHost) PreviewDeleteSession(_ context.Context, lease WebLease, req pluginapi.WebPreviewDeleteSessionRequest) error {
	f.mu.Lock()
	f.lastPreview, f.lastSessID = "delete_session", req.SessionID
	f.mu.Unlock()
	return f.popErr(lease)
}

func (f *fakeWebHost) BrowserOpen(_ context.Context, lease WebLease, req pluginapi.WebBrowserOpenRequest) (pluginapi.WebBrowserOpenResponse, error) {
	f.mu.Lock()
	f.lastBrowser, f.lastSessID = "open", req.SessionID
	bad := f.badResp
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserOpenResponse{}, err
	}
	if bad {
		return pluginapi.WebBrowserOpenResponse{Tab: pluginapi.BrowserTabView{ID: "t1", URL: "javascript:alert(1)"}}, nil
	}
	return pluginapi.WebBrowserOpenResponse{Tab: sampleTab("tab-1", req.SessionID), Text: "Hello"}, nil
}

func (f *fakeWebHost) BrowserAct(ctx context.Context, lease WebLease, req pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, error) {
	f.mu.Lock()
	f.lastBrowser = "act:" + req.Action
	f.lastCtxSess = WebSessionIDFromContext(ctx)
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserActResponse{}, err
	}
	return pluginapi.WebBrowserActResponse{TabID: "tab-1", Action: req.Action, OK: true}, nil
}

func (f *fakeWebHost) BrowserTabs(_ context.Context, lease WebLease, req pluginapi.WebBrowserTabsRequest) (pluginapi.WebBrowserTabsResponse, error) {
	f.mu.Lock()
	f.lastBrowser, f.lastSessID = "tabs:"+req.Op, req.SessionID
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserTabsResponse{}, err
	}
	tab := sampleTab("tab-1", req.SessionID)
	return pluginapi.WebBrowserTabsResponse{Tabs: []pluginapi.BrowserTabView{tab}, ActiveTab: &tab, MaxTabs: 20}, nil
}

func (f *fakeWebHost) BrowserViewport(ctx context.Context, lease WebLease, req pluginapi.WebBrowserViewportRequest) (pluginapi.BrowserTabView, error) {
	f.mu.Lock()
	f.lastBrowser = "viewport"
	f.lastCtxSess = WebSessionIDFromContext(ctx)
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.BrowserTabView{}, err
	}
	tab := sampleTab("tab-1", "sess-1")
	tab.Viewport = req.Viewport
	return tab, nil
}

func (f *fakeWebHost) BrowserScreenshot(ctx context.Context, lease WebLease, _ pluginapi.WebBrowserScreenshotRequest) (pluginapi.WebBrowserScreenshotResponse, error) {
	f.mu.Lock()
	f.lastBrowser = "screenshot"
	f.lastCtxSess = WebSessionIDFromContext(ctx)
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	return pluginapi.WebBrowserScreenshotResponse{
		TabID:    "tab-1",
		URL:      "https://example.com/docs",
		MediaRef: "media://sess-1/page.png",
		MIME:     "image/png",
		Width:    1280,
		Height:   800,
	}, nil
}

func (f *fakeWebHost) BrowserSettings(_ context.Context, lease WebLease, req pluginapi.WebBrowserSettingsRequest) (pluginapi.WebBrowserSettingsResponse, error) {
	f.mu.Lock()
	f.lastBrowser = "settings:" + req.Op
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserSettingsResponse{}, err
	}
	return pluginapi.WebBrowserSettingsResponse{
		Settings: pluginapi.BrowserSettingsView{DefaultOpenLinks: true, SearchEngine: "bing"},
	}, nil
}

func (f *fakeWebHost) BrowserLinkRoute(ctx context.Context, lease WebLease, _ pluginapi.WebBrowserLinkRouteRequest) (pluginapi.WebBrowserLinkRouteResponse, error) {
	f.mu.Lock()
	f.lastBrowser = "link_route"
	f.lastCtxSess = WebSessionIDFromContext(ctx)
	f.mu.Unlock()
	if err := f.popErr(lease); err != nil {
		return pluginapi.WebBrowserLinkRouteResponse{}, err
	}
	tab := sampleTab("tab-1", "sess-1")
	return pluginapi.WebBrowserLinkRouteResponse{Route: "in_app", Scheme: "https", Tab: &tab, Handled: true}, nil
}

func invokeWebCap(
	t *testing.T,
	r *capimpl.Router,
	capName pluginapi.Capability,
	action string,
	caller capgate.CallerIdentity,
	sessionID string,
	payload any,
) (json.RawMessage, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return r.Invoke(context.Background(), capgate.Request{
		Caller:     caller,
		Capability: capName,
		Action:     action,
		SessionID:  sessionID,
		Payload:    raw,
	})
}

func assertWebErrCode(t *testing.T, err error, want pluginapi.Code) *pluginapi.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var pe *pluginapi.Error
	if !errors.As(err, &pe) || pe == nil {
		t.Fatalf("expected *pluginapi.Error(%q), got %T: %v", want, err, err)
	}
	if pe.Code != want {
		t.Fatalf("expected code %q, got %q (msg=%q)", want, pe.Code, pe.Message)
	}
	return pe
}

func TestCapWebPreviewAndBrowserAllActions(t *testing.T) {
	host := newFakeWebHost()
	var audits []AuditEntry
	var cleanups []string
	var cleanupFns []func()

	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{
		WebHost: host,
		AuditLog: func(e AuditEntry) {
			audits = append(audits, e)
		},
		RegisterInstanceCleanup: func(pluginID string, gen uint64, key string, fn func()) bool {
			cleanups = append(cleanups, pluginID+":"+key)
			cleanupFns = append(cleanupFns, fn)
			return true
		},
	})

	caller := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 7}

	// 1. web.preview 全 8 项动作
	previewCases := []struct {
		action  string
		payload any
	}{
		{pluginapi.WebPreviewActionCreate, pluginapi.WebPreviewCreateRequest{Title: "Demo", HTML: "<p>hi</p>"}},
		{pluginapi.WebPreviewActionGet, pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"}},
		{pluginapi.WebPreviewActionList, pluginapi.WebPreviewListRequest{}},
		{pluginapi.WebPreviewActionSetTweaks, pluginapi.WebPreviewSetTweaksRequest{SnapshotID: "snap-1", Values: map[string]any{"k": 1}, MarkDirty: true}},
		{pluginapi.WebPreviewActionCapture, pluginapi.WebPreviewCaptureRequest{SnapshotID: "snap-1", FullPage: true}},
		{pluginapi.WebPreviewActionDrainDirty, pluginapi.WebPreviewDrainDirtyRequest{}},
		{pluginapi.WebPreviewActionControl, pluginapi.WebPreviewControlRequest{SnapshotID: "snap-1", Op: "move_to_panel", MountSeq: 2}},
		{pluginapi.WebPreviewActionDeleteSession, pluginapi.WebPreviewDeleteSessionRequest{}},
	}
	for _, tc := range previewCases {
		raw, err := invokeWebCap(t, r, pluginapi.CapWebPreview, tc.action, caller, "sess-42", tc.payload)
		if err != nil {
			t.Fatalf("web.preview/%s failed: %v", tc.action, err)
		}
		if !json.Valid(raw) {
			t.Fatalf("web.preview/%s invalid json: %s", tc.action, string(raw))
		}
	}
	if host.lastSessID != "sess-42" {
		t.Fatalf("expected fallback sessionId sess-42, got %q", host.lastSessID)
	}

	// 2. web.browser 全 7 项动作
	browserCases := []struct {
		action  string
		payload any
	}{
		{pluginapi.WebBrowserActionOpen, pluginapi.WebBrowserOpenRequest{URL: "https://example.com/docs"}},
		{pluginapi.WebBrowserActionAct, pluginapi.WebBrowserActRequest{TabID: "tab-1", Action: "reload"}},
		{pluginapi.WebBrowserActionTabs, pluginapi.WebBrowserTabsRequest{Op: "list"}},
		{pluginapi.WebBrowserActionTabs, pluginapi.WebBrowserTabsRequest{Op: "new"}},
		{pluginapi.WebBrowserActionViewport, pluginapi.WebBrowserViewportRequest{TabID: "tab-1", Viewport: pluginapi.BrowserViewportSpec{Preset: "desktop", Zoom: 1.0}}},
		{pluginapi.WebBrowserActionScreenshot, pluginapi.WebBrowserScreenshotRequest{TabID: "tab-1"}},
		{pluginapi.WebBrowserActionSettings, pluginapi.WebBrowserSettingsRequest{Op: "get"}},
		{pluginapi.WebBrowserActionSettings, pluginapi.WebBrowserSettingsRequest{Op: "update", Settings: &pluginapi.BrowserSettingsView{DefaultOpenLinks: true, DefaultZoom: 1.0, SearchEngine: "bing"}}},
		{pluginapi.WebBrowserActionLinkRoute, pluginapi.WebBrowserLinkRouteRequest{URL: "https://example.com/guide"}},
	}
	for _, tc := range browserCases {
		raw, err := invokeWebCap(t, r, pluginapi.CapBrowser, tc.action, caller, "sess-99", tc.payload)
		if err != nil {
			t.Fatalf("web.browser/%s failed: %v", tc.action, err)
		}
		if !json.Valid(raw) {
			t.Fatalf("web.browser/%s invalid json: %s", tc.action, string(raw))
		}
	}

	if len(audits) != len(previewCases)+len(browserCases) {
		t.Fatalf("expected %d audit entries, got %d", len(previewCases)+len(browserCases), len(audits))
	}
	if len(cleanups) == 0 || cleanups[0] != "com.demo.web:"+webLeaseCleanupKey {
		t.Fatalf("expected webhost.lease cleanup registered, got %v", cleanups)
	}

	// 触发清理闭包后租约必须被撤销，后续调用一律返回 CodeProcessExited。
	cleanupFns[0]()
	if !host.IsLeaseRevoked(WebLease{PluginID: "com.demo.web", InstanceGen: 7}) {
		t.Fatal("expected cleanup callback to revoke lease")
	}
	_, err := invokeWebCap(t, r, pluginapi.CapWebPreview, pluginapi.WebPreviewActionGet, caller, "sess-42", pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"})
	assertWebErrCode(t, err, pluginapi.CodeProcessExited)
}

func TestCapWebLeaseRollbackAndValidation(t *testing.T) {
	// 1. WebHost 未注入 -> CodeUnsupported
	rNil := capimpl.New(capimpl.Config{})
	RegisterAll(rNil, Deps{})
	caller := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 1}
	_, err := invokeWebCap(t, rNil, pluginapi.CapWebPreview, pluginapi.WebPreviewActionList, caller, "s1", map[string]any{})
	assertWebErrCode(t, err, pluginapi.CodeUnsupported)
	_, err = invokeWebCap(t, rNil, pluginapi.CapBrowser, pluginapi.WebBrowserActionTabs, caller, "s1", pluginapi.WebBrowserTabsRequest{Op: "list"})
	assertWebErrCode(t, err, pluginapi.CodeUnsupported)

	// 2. 空/非法 PluginID -> CodePermissionDenied
	host := newFakeWebHost()
	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{WebHost: host})
	_, err = invokeWebCap(t, r, pluginapi.CapWebPreview, pluginapi.WebPreviewActionList, capgate.CallerIdentity{PluginID: ""}, "s1", map[string]any{})
	assertWebErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeWebCap(t, r, pluginapi.CapBrowser, pluginapi.WebBrowserActionTabs, capgate.CallerIdentity{PluginID: "../escape"}, "s1", pluginapi.WebBrowserTabsRequest{Op: "list"})
	assertWebErrCode(t, err, pluginapi.CodePermissionDenied)

	// 3. 非法入参与未知动作 -> CodeInvalidArgument
	_, err = invokeWebCap(t, r, pluginapi.CapWebPreview, pluginapi.WebPreviewActionGet, caller, "s1", pluginapi.WebPreviewGetRequest{SnapshotID: "BAD_ID"})
	assertWebErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeWebCap(t, r, pluginapi.CapWebPreview, "unknown_op", caller, "s1", map[string]any{})
	assertWebErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeWebCap(t, r, pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, caller, "s1", pluginapi.WebBrowserOpenRequest{URL: "javascript:alert(1)"})
	assertWebErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeWebCap(t, r, pluginapi.CapBrowser, "unknown_op", caller, "s1", map[string]any{})
	assertWebErrCode(t, err, pluginapi.CodeInvalidArgument)

	// 4. 宿主返回非法脱敏响应 -> CodeHandlerError
	host.badResp = true
	_, err = invokeWebCap(t, r, pluginapi.CapWebPreview, pluginapi.WebPreviewActionCreate, caller, "s1", pluginapi.WebPreviewCreateRequest{Title: "Bad", HTML: "<p>x</p>"})
	assertWebErrCode(t, err, pluginapi.CodeHandlerError)
	_, err = invokeWebCap(t, r, pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, caller, "s1", pluginapi.WebBrowserOpenRequest{URL: "https://example.com"})
	assertWebErrCode(t, err, pluginapi.CodeHandlerError)
	host.badResp = false

	// 5. 预登记清理失败立即撤销并不调用宿主；完成后复检失败立即回滚撤销。
	regCalls := 0
	allowFirstOnly := true
	host2 := newFakeWebHost()
	r2 := capimpl.New(capimpl.Config{})
	RegisterAll(r2, Deps{
		WebHost: host2,
		RegisterInstanceCleanup: func(_ string, _ uint64, _ string, _ func()) bool {
			regCalls++
			if allowFirstOnly {
				return regCalls == 1
			}
			return false
		},
	})
	cGen2 := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 2}
	_, err = invokeWebCap(t, r2, pluginapi.CapWebPreview, pluginapi.WebPreviewActionCreate, cGen2, "s1", pluginapi.WebPreviewCreateRequest{Title: "Mid", HTML: "<p>mid</p>"})
	assertWebErrCode(t, err, pluginapi.CodeProcessExited)
	if !host2.IsLeaseRevoked(WebLease{PluginID: "com.demo.web", InstanceGen: 2}) {
		t.Fatal("expected post-check failure to revoke lease")
	}

	allowFirstOnly = false
	host2.lastBrowser = ""
	cGen3 := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 3}
	_, err = invokeWebCap(t, r2, pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, cGen3, "s1", pluginapi.WebBrowserOpenRequest{URL: "https://example.com"})
	assertWebErrCode(t, err, pluginapi.CodeProcessExited)
	if host2.lastBrowser != "" {
		t.Fatalf("expected pre-check failure to skip host call, got %q", host2.lastBrowser)
	}
	if !host2.IsLeaseRevoked(WebLease{PluginID: "com.demo.web", InstanceGen: 3}) {
		t.Fatal("expected pre-check failure to revoke lease")
	}
}

func TestCapWebSentinelErrorMappingAndRedaction(t *testing.T) {
	host := newFakeWebHost()
	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{WebHost: host})
	caller := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 5}

	cases := []struct {
		name string
		err  error
		want pluginapi.Code
	}{
		{"lease_revoked", ErrLeaseRevoked, pluginapi.CodeProcessExited},
		{"host_closed", ErrWebHostClosed, pluginapi.CodeProcessExited},
		{"permission_denied", errors.New("wrap: /private/tmp/secret.txt"), pluginapi.CodeHandlerError},
		{"wrapped_perm", errors.Join(ErrWebPermissionDenied, errors.New("denied /home/demo/a.html")), pluginapi.CodePermissionDenied},
		{"not_found", ErrWebNotFound, pluginapi.CodeNotFound},
		{"invalid_arg", ErrWebInvalidArgument, pluginapi.CodeInvalidArgument},
		{"unsupported", ErrWebUnsupported, pluginapi.CodeUnsupported},
		{"busy", ErrWebBusy, pluginapi.CodeBusy},
		{"deadline", context.DeadlineExceeded, pluginapi.CodeDeadlineExceeded},
	}

	for _, tc := range cases {
		host.nextErr = tc.err
		_, err := invokeWebCap(t, r, pluginapi.CapWebPreview, pluginapi.WebPreviewActionGet, caller, "s1", pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"})
		pe := assertWebErrCode(t, err, tc.want)
		if strings.Contains(pe.Message, "/private/tmp") || strings.Contains(pe.Message, "/home/demo") {
			t.Fatalf("case %s leaked local path in error message: %q", tc.name, pe.Message)
		}
	}

	// 操作在途期间租约被撤销，即使宿主返回成功也必须按 CodeProcessExited 拒收并回收。
	host.revokeInCall = true
	_, err := invokeWebCap(t, r, pluginapi.CapBrowser, pluginapi.WebBrowserActionOpen, caller, "s1", pluginapi.WebBrowserOpenRequest{URL: "https://example.com"})
	assertWebErrCode(t, err, pluginapi.CodeProcessExited)
}

func TestCapWebSessionIDContextPropagation(t *testing.T) {
	if got := WebSessionIDFromContext(WithWebSessionID(context.Background(), "  sess-ctx  ")); got != "sess-ctx" {
		t.Fatalf("WebSessionIDFromContext got %q, want sess-ctx", got)
	}
	if got := WebSessionIDFromContext(WithWebSessionID(nil, "")); got != "" {
		t.Fatalf("empty session should yield empty string, got %q", got)
	}

	host := newFakeWebHost()
	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{WebHost: host})
	caller := capgate.CallerIdentity{PluginID: "com.demo.web", InstanceGen: 11}

	checks := []struct {
		name    string
		capName pluginapi.Capability
		action  string
		sessID  string
		payload any
	}{
		{"preview_get", pluginapi.CapWebPreview, pluginapi.WebPreviewActionGet, "sess-prev-9", pluginapi.WebPreviewGetRequest{SnapshotID: "snap-1"}},
		{"browser_act", pluginapi.CapBrowser, pluginapi.WebBrowserActionAct, "sess-act-2", pluginapi.WebBrowserActRequest{Action: "read"}},
		{"browser_viewport", pluginapi.CapBrowser, pluginapi.WebBrowserActionViewport, "sess-vp-3", pluginapi.WebBrowserViewportRequest{Viewport: pluginapi.BrowserViewportSpec{Preset: "desktop"}}},
		{"browser_screenshot", pluginapi.CapBrowser, pluginapi.WebBrowserActionScreenshot, "sess-shot-4", pluginapi.WebBrowserScreenshotRequest{}},
		{"browser_link_route", pluginapi.CapBrowser, pluginapi.WebBrowserActionLinkRoute, "sess-link-5", pluginapi.WebBrowserLinkRouteRequest{URL: "https://example.com"}},
	}
	for _, tc := range checks {
		host.lastCtxSess = ""
		if _, err := invokeWebCap(t, r, tc.capName, tc.action, caller, tc.sessID, tc.payload); err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if host.lastCtxSess != tc.sessID {
			t.Fatalf("%s expected ctx session %q, got %q", tc.name, tc.sessID, host.lastCtxSess)
		}
	}
}
