// capext_web_browser_test.go 回归验证宿主 capextWebHost.BrowserAct 对 CheckPageApproved
// 返回站点键与人类可读阻断说明的映射边界，防止把 about:blank 或裸站点键直接写入 Message。
package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/plugin/runtime/capext"
)

func TestCapextBrowserActDeniedMessageMapsSiteKeyCleanly(t *testing.T) {
	h := newHarness(t)
	drv := newE2EFakeWebDriver(t)
	svc := h.app.ensureWebHostWithDriver(h.app.DataDir, drv)
	t.Cleanup(func() { h.app.closeWebHost() })

	host := h.app.capextWebHost(h.app.DataDir)
	mgr := svc.BrowserManager()
	ctx := context.Background()
	sid := h.app.CurrentID
	lease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: 1}
	deskLease := toDeskWebLease(lease)

	// 1. 空白页 about:blank 被拦截时，Message 必须是清晰中文导航提示，绝不能直接回传 "about:blank"。
	seedURL := "https://seed.example.com/start"
	drv.setRedirect(seedURL, "about:blank")
	target, err := deskweb.ResolveTarget(seedURL, deskweb.PolicyOptions{DataDir: h.app.DataDir})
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
	srcdocTarget, err := deskweb.ResolveTarget(srcdocSeed, deskweb.PolicyOptions{DataDir: h.app.DataDir})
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
	unapprovedTarget, err := deskweb.ResolveTarget(unapprovedURL, deskweb.PolicyOptions{DataDir: h.app.DataDir})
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
	localTarget, err := deskweb.ResolveTarget(localHTML, deskweb.PolicyOptions{CWD: filepath.Dir(localHTML), DataDir: h.app.DataDir})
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
