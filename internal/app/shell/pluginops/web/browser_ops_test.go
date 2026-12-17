// browser_ops_test.go 独立验证浏览器能力宿主行为，完整迁入原 capext_web_browser_test.go
// 私有断言（T011），并覆盖跨源跳转、截图权限与路径穿越守卫、外链路由、动作副作用及审批裁决回调。
package web

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/plugin/runtime/capext"
)

// TestCapextBrowserActDeniedMessageMapsSiteKeyCleanly 完整迁入 T011 原浏览器私有断言：
// 验证 BrowserAct 对 CheckPageApproved 阻断原因的清晰中文映射，绝不暴露 about:blank/srcdoc、裸 origin 或本机路径。
func TestCapextBrowserActDeniedMessageMapsSiteKeyCleanly(t *testing.T) {
	app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
	sess, err := store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	app.CommitActiveSession(sess.ID)
	app.Views[sess.ID] = &state.SessionView{Id: sess.ID}

	drv := newFakeWebDriver(t)
	host := New(Deps{App: app, RT: rt, DataDir: dataDir, Driver: drv})
	t.Cleanup(host.Close)

	svc := host.Service()
	mgr := svc.BrowserManager()
	ctx := context.Background()
	sid := sess.ID
	lease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: 1}
	deskLease := ToDeskWebLease(lease)

	// 1. 空白页 about:blank 被拦截时，Message 必须是清晰中文导航提示，绝不能直接回传 "about:blank"。
	seedURL := "https://seed.example.com/start"
	drv.setRedirect(seedURL, "about:blank")
	target, err := deskweb.ResolveTarget(seedURL, deskweb.PolicyOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveTarget seed: %v", err)
	}
	blankInfo, _, err := mgr.OpenTabWithLease(ctx, deskLease, sid, "panel-test", target, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease blank: %v", err)
	}

	for _, action := range []string{"read", "click"} {
		resp, actErr := host.BrowserAct(ctx, lease, pluginapi.WebBrowserActRequest{
			TabID:  blankInfo.ID,
			Action: action,
		})
		if actErr != nil {
			t.Fatalf("BrowserAct(%s) on about:blank unexpected error: %v", action, actErr)
		}
		if !resp.Denied {
			t.Fatalf("BrowserAct(%s) on about:blank want Denied=true, got %+v", action, resp)
		}
		if err := resp.Validate(); err != nil {
			t.Fatalf("BrowserAct(%s) on about:blank response invalid: %v", action, err)
		}
		if resp.Message == "about:blank" || strings.Contains(strings.ToLower(resp.Message), "about:blank") {
			t.Fatalf("BrowserAct(%s) must not expose about:blank as Message, got %q", action, resp.Message)
		}
		if !strings.Contains(resp.Message, "空白页") {
			t.Fatalf("BrowserAct(%s) on about:blank want blank-page hint, got %q", action, resp.Message)
		}
	}

	// 1b. about:srcdoc 同样必须返回合法协议响应与清晰空白页提示。
	srcdocSeed := "https://seed.example.com/srcdoc"
	drv.setRedirect(srcdocSeed, "about:srcdoc")
	srcdocTarget, err := deskweb.ResolveTarget(srcdocSeed, deskweb.PolicyOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveTarget srcdoc: %v", err)
	}
	srcdocInfo, _, err := mgr.OpenTabWithLease(ctx, deskLease, sid, "panel-test", srcdocTarget, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease srcdoc: %v", err)
	}
	srcdocResp, err := host.BrowserAct(ctx, lease, pluginapi.WebBrowserActRequest{
		TabID:  srcdocInfo.ID,
		Action: "read",
	})
	if err != nil || !srcdocResp.Denied {
		t.Fatalf("BrowserAct(read) on about:srcdoc want Denied=true, err=%v resp=%+v", err, srcdocResp)
	}
	if err := srcdocResp.Validate(); err != nil {
		t.Fatalf("BrowserAct(read) on about:srcdoc response must pass Validate(): %v", err)
	}
	if strings.Contains(strings.ToLower(srcdocResp.Message), "about:srcdoc") || !strings.Contains(srcdocResp.Message, "空白页") {
		t.Fatalf("BrowserAct(read) on about:srcdoc want clean blank-page hint, got %q", srcdocResp.Message)
	}

	// 2. 未获批的 http(s) 站点被拦截时，Message 必须包含规范站点和可读阻断说明，绝不是裸 origin。
	unapprovedURL := "https://unapproved.example.com/issues/42"
	unapprovedTarget, err := deskweb.ResolveTarget(unapprovedURL, deskweb.PolicyOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveTarget unapproved: %v", err)
	}
	siteInfo, _, err := mgr.OpenTabWithLease(ctx, deskLease, sid, "panel-test", unapprovedTarget, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease unapproved: %v", err)
	}
	siteResp, err := host.BrowserAct(ctx, lease, pluginapi.WebBrowserActRequest{
		TabID:  siteInfo.ID,
		Action: "read",
	})
	if err != nil {
		t.Fatalf("BrowserAct(read) on unapproved site err=%v", err)
	}
	if !siteResp.Denied {
		t.Fatalf("want Denied=true for unapproved site, got %+v", siteResp)
	}
	if siteResp.Message == "https://unapproved.example.com" {
		t.Fatalf("Message must not be bare siteKey, got %q", siteResp.Message)
	}
	if !strings.Contains(siteResp.Message, "https://unapproved.example.com") || !strings.Contains(siteResp.Message, "尚未获批") {
		t.Fatalf("Message should explain unapproved origin clearly, got %q", siteResp.Message)
	}

	// 3. 未获批的本地 .html 页面被拦截时，Message 返回清晰中文说明而不把本机路径当报错原因。
	localHTML := filepath.Join(t.TempDir(), "preview.html")
	if err := os.WriteFile(localHTML, []byte("<html><body>demo</body></html>"), 0o600); err != nil {
		t.Fatalf("write local html: %v", err)
	}
	localTarget, err := deskweb.ResolveTarget(localHTML, deskweb.PolicyOptions{CWD: filepath.Dir(localHTML), DataDir: dataDir})
	if err != nil {
		t.Fatalf("ResolveTarget local html: %v", err)
	}
	localInfo, _, err := mgr.OpenTabWithLease(ctx, deskLease, sid, "panel-test", localTarget, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease local html: %v", err)
	}
	localResp, err := host.BrowserAct(ctx, lease, pluginapi.WebBrowserActRequest{
		TabID:  localInfo.ID,
		Action: "read",
	})
	if err != nil {
		t.Fatalf("BrowserAct(read) on unapproved local html err=%v", err)
	}
	if !localResp.Denied {
		t.Fatalf("want Denied=true for unapproved local html, got %+v", localResp)
	}
	if strings.Contains(localResp.Message, localHTML) || !strings.Contains(localResp.Message, "本地页面") {
		t.Fatalf("local html denied Message should be clean Chinese explanation without raw path, got %q", localResp.Message)
	}
}

func TestBrowserOpenActStepsScreenshotAndLinkRoute(t *testing.T) {
	app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
	workDir := t.TempDir()
	sess, err := store.CreateInProject(context.Background(), "", workDir)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	app.CommitActiveSession(sess.ID)
	app.Views[sess.ID] = &state.SessionView{Id: sess.ID}

	drv := newFakeWebDriver(t)
	drv.setPage("https://docs.example.com/start", "Start", "Hello Start")
	drv.setPage("https://other.example.com/landing", "Other", "Cross Origin")
	drv.setClickNav("#cross-link", "https://other.example.com/landing")

	host := New(Deps{App: app, RT: rt, DataDir: dataDir, Driver: drv})
	t.Cleanup(host.Close)

	ctx := capext.WithWebSessionID(context.Background(), sess.ID)
	lease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: 1}

	openResp, err := host.BrowserOpen(ctx, lease, pluginapi.WebBrowserOpenRequest{
		URL:       "https://docs.example.com/start",
		FromAgent: true,
		NewTab:    true,
	})
	if err != nil || openResp.Denied || openResp.Tab.ID == "" {
		t.Fatalf("BrowserOpen failed: err=%v resp=%+v", err, openResp)
	}

	// 跨源点击跳转必须被 CheckAgentNavigation 拦下。
	actResp, err := host.BrowserAct(ctx, lease, pluginapi.WebBrowserActRequest{
		TabID:    openResp.Tab.ID,
		Action:   "click",
		Selector: "#cross-link",
	})
	if err != nil || !actResp.Denied {
		t.Fatalf("cross-origin click should be denied: err=%v resp=%+v", err, actResp)
	}

	// 截图保存到工作区相对路径应成功，路径穿越应返回 ErrWebPermissionDenied。
	shotResp, err := host.BrowserScreenshot(ctx, lease, pluginapi.WebBrowserScreenshotRequest{
		TabID:    openResp.Tab.ID,
		SavePath: "shots/page.png",
	})
	if err != nil || shotResp.MediaRef == "" || shotResp.SavedPath == "" {
		t.Fatalf("BrowserScreenshot failed: err=%v resp=%+v", err, shotResp)
	}
	if _, statErr := os.Stat(shotResp.SavedPath); statErr != nil {
		t.Fatalf("saved screenshot missing: %v", statErr)
	}
	if _, travErr := host.BrowserScreenshot(ctx, lease, pluginapi.WebBrowserScreenshotRequest{
		TabID:    openResp.Tab.ID,
		SavePath: "../escape.png",
	}); !errors.Is(travErr, capext.ErrWebPermissionDenied) {
		t.Fatalf("path traversal savePath should return ErrWebPermissionDenied, got %v", travErr)
	}

	// 非法 scheme 拦截与本地文件禁止 ForceExternal。
	blkResp, err := host.BrowserLinkRoute(ctx, lease, pluginapi.WebBrowserLinkRouteRequest{URL: "javascript:alert(1)"})
	if err != nil || blkResp.Route != "blocked" {
		t.Fatalf("javascript url must be blocked: err=%v resp=%+v", err, blkResp)
	}
	localResp, err := host.BrowserLinkRoute(ctx, lease, pluginapi.WebBrowserLinkRouteRequest{
		URL:           "file:///tmp/demo.html",
		ForceExternal: true,
	})
	if err != nil || localResp.Route != "blocked" {
		t.Fatalf("local file ForceExternal must be blocked: err=%v resp=%+v", err, localResp)
	}
}

func TestSurfaceActionEffectsAndPendingApprovalCallback(t *testing.T) {
	app, rt, _, dataDir := newTestRuntimeWithStore(t, false)
	sid := "sess-effects"
	app.CommitActiveSession(sid)

	var gotDraftSID, gotDraftText string
	var gotAppend bool
	var gotOpenURL, gotOpenSession string
	var gotSettings []state.SettingsSectionID
	var resolvedReqID string
	var resolvedApproved, resolvedAlways bool

	host := New(Deps{
		App:     app,
		RT:      rt,
		DataDir: dataDir,
		ApplyComposerDraft: func(sessionID, text string, appendMode bool, _ []string) {
			gotDraftSID = sessionID
			gotDraftText = text
			gotAppend = appendMode
		},
		OpenURL: func(rawURL, _ string, _ bool) error {
			gotOpenURL = rawURL
			return nil
		},
		OpenSession: func(sessionID string) { gotOpenSession = sessionID },
		OpenSettings: func(sec state.SettingsSectionID) {
			gotSettings = append(gotSettings, sec)
		},
		ResolveApproval: func(reqID string, approved, always bool) {
			resolvedReqID = reqID
			resolvedApproved = approved
			resolvedAlways = always
		},
	})
	t.Cleanup(host.Close)

	host.ApplyWebSurfaceActionEffects(sid, "browser", "open_settings", pluginapi.WebSurfaceActionResponse{
		OK:            true,
		DraftText:     "检查 DOM",
		AppendDraft:   true,
		OpenURL:       "https://example.com/doc",
		OpenSessionID: "sess-next",
		Message:       "已应用",
	})
	if gotDraftSID != sid || gotDraftText != "检查 DOM" || !gotAppend {
		t.Fatalf("unexpected draft callback: sid=%q text=%q append=%v", gotDraftSID, gotDraftText, gotAppend)
	}
	if gotOpenURL != "https://example.com/doc" || gotOpenSession != "sess-next" {
		t.Fatalf("unexpected open callbacks: url=%q session=%q", gotOpenURL, gotOpenSession)
	}
	host.ApplyWebSurfaceActionEffects(sid, "preview", "open_settings", pluginapi.WebSurfaceActionResponse{OK: true})
	if len(gotSettings) != 2 || gotSettings[0] != state.SecBrowser || gotSettings[1] != state.SecPlugins {
		t.Fatalf("unexpected settings sections: %+v", gotSettings)
	}

	// 验证审批裁决回调：当 AllowAlways=false 时即使请求 always=true 也必须降级为 allowAlways=false。
	pa := &state.PendingApproval{}
	pa.Req.ID = "req-browser-1"
	pa.Req.SessionID = sid
	pa.Req.Plugin = webbrowser.PluginID
	pa.Req.Subject = "https://auth.example.com"
	pa.Req.Title = "允许跨源"
	pa.Req.AllowAlways = false
	app.AgentRuntime.Approvals = []*state.PendingApproval{pa}
	host.ResolveBrowserPendingApproval(webbrowser.PluginID, sid, "https://auth.example.com", "", true, true)
	if resolvedReqID != "req-browser-1" || !resolvedApproved || resolvedAlways {
		t.Fatalf("unexpected approval resolution: id=%q approved=%v always=%v", resolvedReqID, resolvedApproved, resolvedAlways)
	}
}
