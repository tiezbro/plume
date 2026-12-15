// approval_lifecycle_test.go 回归验证内置浏览器受阻审批横幅的非法 origin 拦截、文案清洗、
// (kind, origin) 去重更新、browser_read/browser_act 同轮防重对齐及全生命周期自动清理。
package browser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func fetchSurfaceApprovals(t *testing.T, h *plugintest.Harness, surfaceID, sessionID string) []pluginapi.WebSurfaceApprovalView {
	t.Helper()
	args, err := json.Marshal(pluginapi.WebSurfaceStateRequest{MountSeq: 1})
	if err != nil {
		t.Fatalf("marshal state req: %v", err)
	}
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    pluginapi.WebSurfaceRPCState,
		SessionID: sessionID,
		Args:      args,
	})
	if err != nil {
		t.Fatalf("web_surface.state failed: %v", err)
	}
	var state pluginapi.WebSurfaceStateResponse
	if err := json.Unmarshal(resp.Result, &state); err != nil {
		t.Fatalf("decode web_surface.state: %v", err)
	}
	return state.Approvals
}

func countPublishedEvents(h *plugintest.Harness, topic string) int {
	n := 0
	for _, pub := range h.PublishedUIs() {
		if pub.Event == topic {
			n++
		}
	}
	return n
}

func mountBrowserTestPanel(t *testing.T, h *plugintest.Harness, surfaceID string) {
	t.Helper()
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfaceID,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI panel: %v", err)
	}
}

type deniedActStub struct {
	backend  *fakeBrowserBackend
	override func(pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, bool)
}

func (s *deniedActStub) handler(t *testing.T) func(context.Context, pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	t.Helper()
	base := s.backend.capabilityHandler(t)
	return func(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		if req.Capability == pluginapi.CapBrowser && req.Action == pluginapi.WebBrowserActionAct && s.override != nil {
			var in pluginapi.WebBrowserActRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if resp, ok := s.override(in); ok {
				if err := resp.Validate(); err != nil {
					t.Fatalf("stub act response invalid: %v", err)
				}
				return marshalCapResult(t, resp), nil
			}
		}
		return base(ctx, req)
	}
}

func TestBlockedApprovalRejectsInvalidOriginsAndSanitizesSummary(t *testing.T) {
	backend := newFakeBrowserBackend()
	var nextDenied pluginapi.WebBrowserActResponse
	stub := &deniedActStub{
		backend: backend,
		override: func(in pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, bool) {
			resp := nextDenied
			resp.TabID = firstNonEmpty(in.TabID, "tab_1")
			resp.Action = firstNonEmpty(in.Action, "click")
			return resp, true
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, stub.handler(t)),
	)
	const (
		surfaceID = "browser-panel-invalid"
		sid       = "sess-invalid"
	)
	mountBrowserTestPanel(t, h, surfaceID)

	invalidCases := []struct {
		name    string
		url     string
		message string
		isBlank bool
	}{
		{name: "about_blank_as_message", url: "about:blank", message: "about:blank", isBlank: true},
		{name: "about_blank_empty_msg", url: "about:blank", message: "", isBlank: true},
		{name: "empty_url_blank_msg", url: "", message: "about:blank", isBlank: true},
		{name: "local_scheme_nav_denied", url: "plume-local://demo123/index.html", message: "plume-local://demo123/index.html", isBlank: false},
		{name: "local_file_nav_denied", url: "file:///tmp/demo.html", message: "file:///tmp/demo.html", isBlank: false},
	}

	for _, tc := range invalidCases {
		nextDenied = pluginapi.WebBrowserActResponse{
			URL:     tc.url,
			Denied:  true,
			Message: tc.message,
		}
		for _, call := range []struct {
			tool  string
			input map[string]any
		}{
			{tool: ToolRead, input: map[string]any{"maxChars": 200}},
			{tool: ToolAct, input: map[string]any{"action": "click", "ref": "e1"}},
		} {
			// 每用例前清理上一步写短路标记，确保 browser_act 真实打到宿主返回 Denied。
			_, _ = h.Intercept(pluginapi.HookInterceptRequest{
				Hook:      pluginapi.InterceptModelContext,
				Phase:     pluginapi.PhaseBefore,
				SessionID: sid,
			})
			rawIn, _ := json.Marshal(call.input)
			res, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
				SessionID: sid,
				Tool:      call.tool,
				Input:     rawIn,
			})
			if err != nil {
				t.Fatalf("%s/%s err=%v", tc.name, call.tool, err)
			}
			if !res.Result.IsError {
				t.Fatalf("%s/%s expected IsError=true", tc.name, call.tool)
			}
			if strings.EqualFold(strings.TrimSpace(res.Result.Content), "about:blank") ||
				strings.EqualFold(strings.TrimSpace(res.Result.Content), tc.url) {
				t.Fatalf("%s/%s must not surface raw invalid origin as reason, got %q", tc.name, call.tool, res.Result.Content)
			}
			if tc.isBlank && !strings.Contains(res.Result.Content, "空白页") {
				t.Fatalf("%s/%s expected clear blank-page hint, got %q", tc.name, call.tool, res.Result.Content)
			}
		}
	}

	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 0 {
		t.Fatalf("invalid/blank origins must not create pending approvals, got %+v", got)
	}
	if n := countPublishedEvents(h, eventSurfaceApprovalPending); n != 0 {
		t.Fatalf("invalid/blank origins must not publish approval_pending events, got %d", n)
	}

	// 有效 http(s) 站点但宿主误传裸 origin 作为 Message 时，插件侧仍需清洗摘要并归一化 Origin。
	_, _ = h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: sid,
	})
	nextDenied = pluginapi.WebBrowserActResponse{
		URL:     "https://Flows.Example.com:8090/issue/12?tab=comments",
		Denied:  true,
		Message: "https://flows.example.com:8090",
	}
	readRes, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid,
		Tool:      ToolRead,
		Input:     json.RawMessage(`{"maxChars":200}`),
	})
	if err != nil || !readRes.Result.IsError {
		t.Fatalf("expected denied read result, err=%v res=%+v", err, readRes.Result)
	}
	approvals := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(approvals) != 1 {
		t.Fatalf("want 1 normalized approval, got %+v", approvals)
	}
	if approvals[0].Origin != "https://flows.example.com:8090" {
		t.Fatalf("want normalized origin, got %q", approvals[0].Origin)
	}
	if approvals[0].Summary == approvals[0].Origin || strings.Contains(approvals[0].Summary, "about:blank") {
		t.Fatalf("summary must be human-readable instead of raw origin, got %q", approvals[0].Summary)
	}
	if !approvals[0].AllowAlways {
		t.Fatalf("normal http(s) site should allow always")
	}

	// 云元数据地址触发受阻横幅时必须强制 AllowAlways=false。
	nextDenied = pluginapi.WebBrowserActResponse{
		URL:     "http://169.254.169.254/latest/meta-data/",
		Denied:  true,
		Message: "目标站点 http://169.254.169.254 尚未获批",
	}
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid,
		Tool:      ToolRead,
		Input:     json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("metadata denied read err=%v", err)
	}
	approvals = fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(approvals) != 2 {
		t.Fatalf("want 2 approvals across distinct origins, got %+v", approvals)
	}
	for _, apr := range approvals {
		if apr.Origin == "http://169.254.169.254" && apr.AllowAlways {
			t.Fatalf("metadata blocked approval must force AllowAlways=false: %+v", apr)
		}
	}

	// approve_origin 传入 about:blank 时不得写入白名单。
	actArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "approve_origin",
		ResourceID: "ap-blank",
		Params:     map[string]string{"origin": "about:blank", "kind": "navigation", "always": "true"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    pluginapi.WebSurfaceRPCAction,
		SessionID: sid,
		Args:      actArgs,
	}); err != nil {
		t.Fatalf("approve_origin about:blank rpc err=%v", err)
	}
}

func TestNormalizeApprovableOriginAndSanitizeSummary(t *testing.T) {
	rejected := []struct {
		kind   string
		origin string
	}{
		{"navigation", ""},
		{"navigation", "about:blank"},
		{"navigation", "ABOUT:SRCDOC"},
		{"navigation", "about:blank#frag"},
		{"navigation", "chrome://settings"},
		{"navigation", "javascript:alert(1)"},
		{"navigation", "data:text/html,hi"},
		{"navigation", "file:///tmp/demo.html"},
		{"eval", "about:blank"},
		{"eval", "current-tab"},
		{"local_file", "about:blank"},
	}
	for _, tc := range rejected {
		if got, ok := normalizeApprovableOrigin(tc.kind, tc.origin); ok || got != "" {
			t.Fatalf("normalizeApprovableOrigin(%q, %q) = (%q, %v), want rejected", tc.kind, tc.origin, got, ok)
		}
	}

	if got, ok := normalizeApprovableOrigin("navigation", "https://Flows.Example.com:8090/a/b"); !ok || got != "https://flows.example.com:8090" {
		t.Fatalf("expected normalized http(s) origin, got (%q, %v)", got, ok)
	}
	if got, ok := normalizeApprovableOrigin("local_file", "file:///tmp/demo.html"); !ok || got != "file:///tmp/demo.html" {
		t.Fatalf("expected valid local_file target, got (%q, %v)", got, ok)
	}

	p := &browserPlugin{sessions: make(map[string]*sessionState)}
	for _, rawURL := range []string{"", "about:blank", "about:srcdoc", "chrome://settings"} {
		res := p.handleDeniedBrowserAction(
			context.Background(), "sess-direct", "页面操作受阻",
			"默认阻断提示", "已拦截", false,
			pluginapi.WebBrowserActResponse{URL: rawURL, Denied: true, Message: rawURL},
		)
		if !res.IsError || strings.EqualFold(res.Content, rawURL) || strings.Contains(strings.ToLower(res.Content), "about:blank") {
			t.Fatalf("direct handleDeniedBrowserAction(%q) leaked invalid origin: %+v", rawURL, res)
		}
		if id := p.recordBlockedApproval(context.Background(), "sess-direct", "navigation", "受阻", "msg", rawURL, "", true); id != "" {
			t.Fatalf("recordBlockedApproval(%q) must return empty id, got %q", rawURL, id)
		}
	}
	if st := p.sessions["sess-direct"]; st != nil && len(st.pendingApprovals) != 0 {
		t.Fatalf("no pending approvals should be created for invalid origins, got %+v", st.pendingApprovals)
	}
}

func TestBlockedApprovalDedupAndReadActStepAlignment(t *testing.T) {
	backend := newFakeBrowserBackend()
	var nextDenied pluginapi.WebBrowserActResponse
	stub := &deniedActStub{
		backend: backend,
		override: func(in pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, bool) {
			resp := nextDenied
			resp.TabID = firstNonEmpty(in.TabID, "tab_1")
			resp.Action = firstNonEmpty(in.Action, "click")
			return resp, true
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, stub.handler(t)),
	)
	const (
		surfaceID = "browser-panel-dedup"
		sid       = "sess-dedup"
	)
	mountBrowserTestPanel(t, h, surfaceID)

	// 1. 同一步内两次 browser_read 落在同一 origin 的不同路径：去重为 1 条，且不重复刷屏广播。
	nextDenied = pluginapi.WebBrowserActResponse{
		URL:     "https://flows.example.com/issue/1",
		Denied:  true,
		Message: "目标站点 https://flows.example.com 尚未获批，请先批准后再继续。",
	}
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolRead, Input: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("first read err=%v", err)
	}
	waitForPublishedEvent(t, h, "first pending approval", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalPending
	})
	pendingCountAfterFirst := countPublishedEvents(h, eventSurfaceApprovalPending)
	firstList := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(firstList) != 1 {
		t.Fatalf("want 1 pending approval, got %+v", firstList)
	}
	firstID := firstList[0].ApprovalID

	nextDenied.URL = "https://flows.example.com/issue/2"
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolRead, Input: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("second read err=%v", err)
	}
	secondList := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(secondList) != 1 || secondList[0].ApprovalID != firstID {
		t.Fatalf("same-step duplicate read must dedup in place, got %+v", secondList)
	}
	if got := countPublishedEvents(h, eventSurfaceApprovalPending); got != pendingCountAfterFirst {
		t.Fatalf("same-step identical blocked read must not spam approval_pending, got %d -> %d", pendingCountAfterFirst, got)
	}

	// 2. 同一步内紧接着调用 browser_act(read) 与 browser_act(click) 受阻：与 browser_read 合并为同一条。
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolAct, Input: json.RawMessage(`{"action":"read"}`),
	}); err != nil {
		t.Fatalf("act(read) err=%v", err)
	}
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolAct, Input: json.RawMessage(`{"action":"click","ref":"e1"}`),
	}); err != nil {
		t.Fatalf("act(click) err=%v", err)
	}
	afterActList := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(afterActList) != 1 || afterActList[0].ApprovalID != firstID {
		t.Fatalf("read + act on same (kind, origin) must keep single deduped banner, got %+v", afterActList)
	}
	if afterActList[0].Title != "页面操作受阻" {
		t.Fatalf("in-place update should refresh title to 页面操作受阻, got %q", afterActList[0].Title)
	}

	// 3. 跨步（InterceptModelContext 清空本步守卫）后同源再次受阻：依然原地刷新，绝不追加第二条。
	if _, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: sid,
	}); err != nil {
		t.Fatalf("Intercept failed: %v", err)
	}
	nextDenied.Message = "跨步后再次拦截：目标站点 https://flows.example.com 仍未获批。"
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolAct, Input: json.RawMessage(`{"action":"click","ref":"e2"}`),
	}); err != nil {
		t.Fatalf("next-step act err=%v", err)
	}
	afterNextStep := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(afterNextStep) != 1 || afterNextStep[0].ApprovalID != firstID || !strings.Contains(afterNextStep[0].Summary, "跨步后再次拦截") {
		t.Fatalf("cross-step dedup must update existing banner in place, got %+v", afterNextStep)
	}

	// 4. 不同站点 origin 独立保留，不误合并。
	nextDenied = pluginapi.WebBrowserActResponse{
		URL:     "https://other.example.org/dashboard",
		Denied:  true,
		Message: "目标站点 https://other.example.org 尚未获批。",
	}
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolRead, Input: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("other origin read err=%v", err)
	}
	twoOrigins := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(twoOrigins) != 2 {
		t.Fatalf("distinct origins should keep separate banners, got %+v", twoOrigins)
	}
}

func TestBlockedApprovalAutoCleanupLifecycle(t *testing.T) {
	backend := newFakeBrowserBackend()
	denyActive := true
	var nextDenied pluginapi.WebBrowserActResponse
	stub := &deniedActStub{
		backend: backend,
		override: func(in pluginapi.WebBrowserActRequest) (pluginapi.WebBrowserActResponse, bool) {
			if !denyActive {
				return pluginapi.WebBrowserActResponse{}, false
			}
			resp := nextDenied
			resp.TabID = firstNonEmpty(in.TabID, "tab_1")
			resp.Action = firstNonEmpty(in.Action, "read")
			return resp, true
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, stub.handler(t)),
		plugintest.WithApproveHandler(func(_ context.Context, _ pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error) {
			return pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce}, nil
		}),
	)
	const (
		surfaceID = "browser-panel-cleanup"
		sid       = "sess-cleanup"
	)
	mountBrowserTestPanel(t, h, surfaceID)

	triggerBlocked := func(rawURL string) {
		denyActive = true
		nextDenied = pluginapi.WebBrowserActResponse{
			URL:     rawURL,
			Denied:  true,
			Message: "目标站点未获批，请先批准后再继续。",
		}
		if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
			SessionID: sid, Tool: ToolRead, Input: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("triggerBlocked(%s): %v", rawURL, err)
		}
	}

	// A. 成功 browser_open 到对应站点后自动清理该 origin 横幅，同时保留其它未获批站点横幅。
	triggerBlocked("https://alpha.example.com/a")
	triggerBlocked("https://beta.example.com/b")
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 2 {
		t.Fatalf("want 2 blocked banners, got %+v", got)
	}
	resOpen, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid,
		Tool:      ToolOpen,
		Input:     json.RawMessage(`{"url":"https://alpha.example.com/home"}`),
	})
	if err != nil || resOpen.Result.IsError {
		t.Fatalf("browser_open alpha failed: err=%v res=%+v", err, resOpen.Result)
	}
	afterOpen := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(afterOpen) != 1 || afterOpen[0].Origin != "https://beta.example.com" {
		t.Fatalf("opening alpha must clear alpha banner and keep beta, got %+v", afterOpen)
	}

	// B. 用户通过 omnibox 导航至 beta 后自动清理 beta 横幅。
	omniArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		MountSeq: 1,
		ActionID: "omnibox",
		Text:     "https://beta.example.com/docs",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID, Method: pluginapi.WebSurfaceRPCAction, SessionID: sid, Args: omniArgs,
	}); err != nil {
		t.Fatalf("omnibox beta failed: %v", err)
	}
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 0 {
		t.Fatalf("omnibox opening beta must clear beta banner, got %+v", got)
	}

	// C. browser_read 在页面恢复获批后成功返回，自动清理对应 origin 横幅。
	triggerBlocked("https://example.com/app")
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 1 {
		t.Fatalf("want 1 banner for example.com, got %+v", got)
	}
	denyActive = false
	readOK, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		SessionID: sid, Tool: ToolRead, Input: json.RawMessage(`{}`),
	})
	if err != nil || readOK.Result.IsError {
		t.Fatalf("recovered browser_read failed: err=%v res=%+v", err, readOK.Result)
	}
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 0 {
		t.Fatalf("successful read on example.com must clear its banner, got %+v", got)
	}

	// D. 用户批准（仅传 origin）或拒绝（传 approvalId）均能彻底清理横幅。
	triggerBlocked("https://approve.example.com/p1")
	triggerBlocked("https://deny.example.com/p2")
	apprList := fetchSurfaceApprovals(t, h, surfaceID, sid)
	if len(apprList) != 2 {
		t.Fatalf("want 2 banners for approve/deny test, got %+v", apprList)
	}
	approveArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		MountSeq: 1,
		ActionID: "approve_origin",
		Params:   map[string]string{"origin": "https://approve.example.com/p1", "kind": "navigation"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID, Method: pluginapi.WebSurfaceRPCAction, SessionID: sid, Args: approveArgs,
	}); err != nil {
		t.Fatalf("approve_origin failed: %v", err)
	}
	var denyID string
	for _, item := range fetchSurfaceApprovals(t, h, surfaceID, sid) {
		if item.Origin == "https://deny.example.com" {
			denyID = item.ApprovalID
		}
	}
	if denyID == "" {
		t.Fatal("expected deny.example.com banner to remain after approving approve.example.com")
	}
	denyArgs, _ := json.Marshal(pluginapi.WebSurfaceActionRequest{
		MountSeq:   1,
		ActionID:   "deny_approval",
		ResourceID: denyID,
		Params:     map[string]string{"approvalId": denyID},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID, Method: pluginapi.WebSurfaceRPCAction, SessionID: sid, Args: denyArgs,
	}); err != nil {
		t.Fatalf("deny_approval failed: %v", err)
	}
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 0 {
		t.Fatalf("approve + deny must clear all banners, got %+v", got)
	}

	// E. EventTurnFinished 回合结束时自动清理滞留受阻横幅并推送刷新事件给 UI。
	triggerBlocked("https://turn-end.example.com/work")
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 1 {
		t.Fatalf("want 1 banner before turn_finished, got %+v", got)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		SessionID: sid,
		TurnID:    "turn-1",
		Outcome:   "completed",
	}); err != nil {
		t.Fatalf("EmitHook EventTurnFinished failed: %v", err)
	}
	waitForPublishedEvent(t, h, "turn_finished refresh event", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceTurnFinished && strings.Contains(string(pub.Payload), `"refresh":true`)
	})
	waitForPublishedEvent(t, h, "expired approval cleanup event", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceApprovalResolved &&
			strings.Contains(string(pub.Payload), `"fromTool":true`) &&
			strings.Contains(string(pub.Payload), `"expired":true`)
	})
	if got := fetchSurfaceApprovals(t, h, surfaceID, sid); len(got) != 0 {
		t.Fatalf("EventTurnFinished must clear stale blocked approvals, got %+v", got)
	}
}
