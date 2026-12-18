// browser_core_regression_test.go 覆盖内置浏览器内核防回归测试：
// about:blank/about:srcdoc 占位回调过滤、空白页审批语义、SPA 路由同步（URL/ReadSnapshot/preload）与默认自适应视口缩放幂等防抖。
package web

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"
)

func TestBrowserBlankAndSrcdocCallbacksDoNotOverwriteTarget(t *testing.T) {
	var metaCalls, changeCalls atomic.Int32
	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		OnBrowserChange:   func() { changeCalls.Add(1) },
		OnBrowserPageMeta: func(_, _ string) { metaCalls.Add(1) },
	})
	defer svc.Close()

	binding := PageBinding{
		Lease: Lease{PluginID: BrowserPluginID, InstanceGen: 1}, SessionID: "s-blank",
		ResourceID: "tab-blank", SurfaceID: "ext:plume.browser:browser-panel", MountSeq: 1,
	}

	// 初始目标为 about:blank/about:srcdoc 时绝不写入 lastURL。
	blankPage := newBrowserPage(nil, svc, binding, nil, "about:blank", "", PolicyOptions{}, false)
	defer blankPage.Close()
	if got := blankPage.URL(); got != "" {
		t.Fatalf("newBrowserPage(about:blank) 不应缓存空白地址，实际 %q", got)
	}

	// 真实目标页处于加载中，迟到的 about:blank / about:srcdoc / 空 URL 导航与完成/取消回调必须完全被忽略。
	const targetURL = "https://flows.example.com/tasks/101"
	bp := newBrowserPage(nil, svc, binding, nil, targetURL, "Tasks", PolicyOptions{}, false)
	defer bp.Close()
	bp.updateState(func(s *browserPageState) { s.loading = true })

	for _, blank := range []string{"about:blank", "ABOUT:BLANK", "about:srcdoc", "", "   "} {
		bp.handleDidNavigate(blank, false, false)
		if applied, _ := bp.handleDidFinishLoadWithURL(blank, false, false); applied {
			t.Fatalf("已有真实目标时 handleDidFinishLoadWithURL(%q) 必须返回 false 忽略", blank)
		}
		if bp.recordLoadFailure(&mygo.LoadError{URL: blank, Code: -999, Description: "cancelled"}) {
			t.Fatalf("已有真实目标时 recordLoadFailure(%q) 必须返回 false 忽略", blank)
		}
	}

	if got := bp.URL(); got != targetURL {
		t.Fatalf("空白占位回调不得覆写 lastURL：got=%q want=%q", got, targetURL)
	}
	if !bp.IsLoading() {
		t.Fatal("空白占位完成/取消回调不得提前将 loading 置为 false")
	}
	if metaCalls.Load() != 0 || changeCalls.Load() != 0 {
		t.Fatalf("被忽略的空白回调不得推送 UI 刷新：meta=%d change=%d", metaCalls.Load(), changeCalls.Load())
	}

	// 真实目标页导航与加载完成后，才清除 loading 并更新导航标志。
	bp.handleDidNavigate(targetURL, true, false)
	applied, _ := bp.handleDidFinishLoadWithURL(targetURL, true, false)
	if !applied {
		t.Fatal("真实目标完成加载必须生效")
	}
	if bp.IsLoading() || !bp.CanGoBack() || bp.URL() != targetURL {
		t.Fatalf("真实加载完成后状态不符：loading=%v back=%v url=%q", bp.IsLoading(), bp.CanGoBack(), bp.URL())
	}
}

func TestBrowserGuardRejectsBlankAndUncommittedAsApprovableSite(t *testing.T) {
	mgr := NewBrowserManager(nil, newFakePageDriver(), NewBrowserSettingsStore(""))

	// 1. about:blank / about:srcdoc / 空串无本地路径时返回 ("", false)，绝不成为可审批站点键。
	for _, blank := range []string{"", "   ", "about:blank", "ABOUT:BLANK", "about:srcdoc"} {
		if siteKey, ok := mgr.CheckPageApproved("s-guard", blank, ""); ok || siteKey != "" {
			t.Fatalf("CheckPageApproved(%q) = (%q, %v), want (\"\", false)", blank, siteKey, ok)
		}
		mgr.ApproveOrigin("s-guard", blank)
		if mgr.IsOriginApproved("s-guard", blank) {
			t.Fatalf("ApproveOrigin 不得收录空白地址 %q", blank)
		}
		mgr.ApproveEvalOrigin("s-guard", blank)
		if mgr.IsEvalApproved("s-guard", blank) {
			t.Fatalf("ApproveEvalOrigin 不得收录空白地址 %q", blank)
		}
	}

	// 2. 正常 http/https 站点保持原有规范 origin 审批语义。
	if siteKey, ok := mgr.CheckPageApproved("s-guard", "https://flows.example.com/login?returnTo=/tasks", ""); ok || siteKey != "https://flows.example.com" {
		t.Fatalf("未审批站点应返回规范 origin 与 false：got=(%q, %v)", siteKey, ok)
	}
	mgr.ApproveOrigin("s-guard", "https://flows.example.com/tasks")
	if siteKey, ok := mgr.CheckPageApproved("s-guard", "https://flows.example.com/tasks/9", ""); !ok || siteKey != "https://flows.example.com" {
		t.Fatalf("已审批站点应放行：got=(%q, %v)", siteKey, ok)
	}

	// 3. 本地 HTML 在 about:blank 占位态期间仍可依据 infoLocalPath 校验文件审批状态。
	tmpHTML := filepath.Join(t.TempDir(), "report.html")
	if err := os.WriteFile(tmpHTML, []byte("<h1>ok</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if siteKey, ok := mgr.CheckPageApproved("s-guard", "about:blank", tmpHTML); ok || siteKey == "" || siteKey == "about:blank" {
		t.Fatalf("未审批本地 HTML 在 about:blank 态应返回规范路径与 false：got=(%q, %v)", siteKey, ok)
	}
	mgr.ApproveFile("s-guard", tmpHTML)
	if siteKey, ok := mgr.CheckPageApproved("s-guard", "about:blank", tmpHTML); !ok || siteKey == "" {
		t.Fatalf("已审批本地 HTML 在 about:blank 态应放行：got=(%q, %v)", siteKey, ok)
	}
}

func TestBrowserSPARouteSyncURLAndReadSnapshot(t *testing.T) {
	var metaEvents []string
	svc := NewService(ServiceOptions{
		DataDir: t.TempDir(),
		OnBrowserPageMeta: func(sid, tabID string) {
			metaEvents = append(metaEvents, sid+":"+tabID)
		},
	})
	defer svc.Close()

	binding := PageBinding{
		Lease: Lease{PluginID: BrowserPluginID, InstanceGen: 1}, SessionID: "s-spa",
		ResourceID: "tab-spa", SurfaceID: "ext:plume.browser:browser-panel", MountSeq: 1,
	}
	bp := newBrowserPage(nil, svc, binding, nil, "https://flows.example.com/login?returnTo=%2Fissues", "登录", PolicyOptions{}, false)
	defer bp.Close()

	// 1. URL() 必须优先读取实时 WebView URL 并在变化时回写缓存；实时值为 about:blank 时回退缓存。
	var liveURL atomic.Value
	liveURL.Store("https://flows.example.com/issues/42")
	bp.liveURLFn = func() string {
		v, _ := liveURL.Load().(string)
		return v
	}
	if got := bp.URL(); got != "https://flows.example.com/issues/42" {
		t.Fatalf("URL() 应返回 SPA 跳转后的实时地址，got=%q", got)
	}
	if cached := bp.loadState().lastURL; cached != "https://flows.example.com/issues/42" {
		t.Fatalf("URL() 读取到新实时地址后应同步回写缓存，got=%q", cached)
	}

	for _, blank := range []string{"", "about:blank", "about:srcdoc", LocalScheme + "://tok-1/index.html"} {
		liveURL.Store(blank)
		if got := bp.URL(); got != "https://flows.example.com/issues/42" {
			t.Fatalf("实时地址为 %q 时 URL() 应回退有效缓存，got=%q", blank, got)
		}
	}

	// 2. handleRouteBridgePayload 过滤空白并去重推送 OnBrowserPageMeta。
	if bp.handleRouteBridgePayload(`{"url":"about:blank","title":"Blank"}`) {
		t.Fatal("空白路由消息不应触发更新")
	}
	if !bp.handleRouteBridgePayload(`{"url":"https://flows.example.com/issues/88","title":"任务 #88"}`) {
		t.Fatal("有效 SPA 路由消息应触发状态更新")
	}
	if bp.loadState().lastURL != "https://flows.example.com/issues/88" || bp.Title() != "任务 #88" || len(metaEvents) != 1 {
		t.Fatalf("路由消息未同步刷新元数据：url=%q title=%q events=%v", bp.loadState().lastURL, bp.Title(), metaEvents)
	}
	if bp.handleRouteBridgePayload(`{"url":"https://flows.example.com/issues/88","title":"任务 #88"}`) || len(metaEvents) != 1 {
		t.Fatalf("重复 SPA 路由消息应幂等去重：events=%v", metaEvents)
	}

	// 3. ReadSnapshot 从页面 JS 读到新 location.href 时必须回写 lastURL 并通知刷新地址栏。
	liveURL.Store("")
	bp.evalFn = func(_ context.Context, _ string) (any, error) {
		return `{"url":"https://flows.example.com/board/sprint-3","title":"迭代看板","text":"hello","totalChars":5}`, nil
	}
	snap, err := bp.ReadSnapshot(context.Background(), PageReadRequest{MaxChars: 1000})
	if err != nil {
		t.Fatalf("ReadSnapshot 失败：%v", err)
	}
	if snap.URL != "https://flows.example.com/board/sprint-3" || bp.loadState().lastURL != "https://flows.example.com/board/sprint-3" {
		t.Fatalf("ReadSnapshot 未回写 SPA 地址：snap=%q cached=%q", snap.URL, bp.loadState().lastURL)
	}
	if len(metaEvents) != 2 {
		t.Fatalf("ReadSnapshot 发现新 URL 时必须通知刷新地址栏，events=%v", metaEvents)
	}

	// ReadSnapshot 返回 about:blank 时应回填有效缓存且绝不污染 lastURL。
	bp.evalFn = func(_ context.Context, _ string) (any, error) {
		return `{"url":"about:blank","title":"","text":"","totalChars":0}`, nil
	}
	snapBlank, err := bp.ReadSnapshot(context.Background(), PageReadRequest{MaxChars: 1000})
	if err != nil {
		t.Fatalf("ReadSnapshot(blank) 失败：%v", err)
	}
	if snapBlank.URL != "https://flows.example.com/board/sprint-3" || bp.loadState().lastURL != "https://flows.example.com/board/sprint-3" {
		t.Fatalf("ReadSnapshot 空白 URL 不得污染缓存：snap=%q cached=%q", snapBlank.URL, bp.loadState().lastURL)
	}
}

func TestBrowserViewportDefaultAndZoomIdempotency(t *testing.T) {
	// 1. Agent 新建标签默认遵循 ViewportResponsive，不再强制锁死 desktop 1280×800。
	drv := newFakePageDriver()
	mgr := NewBrowserManager(nil, drv, NewBrowserSettingsStore(""))
	tgt, err := ResolveTarget("https://flows.example.com/detail/1", PolicyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	info, _, err := mgr.OpenTab(context.Background(), "s-vp", tgt, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if info.Viewport.Preset != ViewportResponsive || info.Viewport.Width != 0 {
		t.Fatalf("Agent 新建标签默认应遵循自适应视口，实际 %+v", info.Viewport)
	}

	// 2. 默认 responsive 1.0 下零缩放 SPI 下发（包含 force=true 重载同步与亚像素微抖）。
	bp := newBrowserPage(nil, nil, PageBinding{SessionID: "s-vp", ResourceID: "tab-vp"}, nil, tgt.URL, "Detail", PolicyOptions{}, true)
	defer bp.Close()

	var appliedScales []float64
	bp.zoomApplyFn = func(scale float64) {
		appliedScales = append(appliedScales, scale)
	}

	bp.SyncViewportLayoutOnUI(ViewportSpec{Preset: ViewportResponsive, Zoom: 1.0}, 520)
	bp.SyncViewportLayoutOnUI(ViewportSpec{Preset: ViewportResponsive, Zoom: 1.0}, 520.6)
	bp.applyEffectiveZoom(true, false)
	if len(appliedScales) != 0 {
		t.Fatalf("默认 1.0 自适应视口绝不应触发私有缩放下发，实际下发=%v", appliedScales)
	}

	// 3. 显式切 desktop 1280×800 在 640px 面板下仅下发一次 0.5；亚像素及阈值内微抖全部跳过。
	desktopVP := ViewportSpec{Preset: ViewportDesktop, Width: 1280, Height: 800, Zoom: 1.0}
	bp.SyncViewportLayoutOnUI(desktopVP, 640)
	bp.SyncViewportLayoutOnUI(desktopVP, 640.4)
	bp.SyncViewportLayoutOnUI(desktopVP, 643) // 643/1280 = 0.5023，差 0.0023 <= 0.005
	if len(appliedScales) != 1 || math.Abs(appliedScales[0]-0.5) > 0.001 {
		t.Fatalf("desktop 窄栏缩放应仅下发 1 次 0.5 并防抖忽略微变化，实际=%v", appliedScales)
	}

	// 4. 切回 responsive 1.0 时准确恢复下发 1.0，之后再次 force=true 回到零下发态。
	bp.SyncViewportLayoutOnUI(ViewportSpec{Preset: ViewportResponsive, Zoom: 1.0}, 640)
	bp.applyEffectiveZoom(true, false)
	if len(appliedScales) != 2 || appliedScales[1] != 1.0 {
		t.Fatalf("切回 responsive 应下发 1 次 1.0 后恢复静默，实际=%v", appliedScales)
	}
}

func TestPreloadScriptSPARouteHooksAndMacScrollbarGuard(t *testing.T) {
	script := BrowserPreloadScript()
	for _, needle := range []string{
		"hist.pushState",
		"hist.replaceState",
		`"popstate"`,
		`"hashchange"`,
		"__plumeReadRouteState",
		"__plumeReportRoute",
		"isBlankRouteURL",
		"isMacPlatform",
		"PLUME_SCROLLBAR_ROOT_CSS",
		"PLUME_SCROLLBAR_LOCAL_CSS",
		"isMacPlatform\n    ? PLUME_SCROLLBAR_ROOT_CSS\n    : PLUME_SCROLLBAR_ROOT_CSS + PLUME_SCROLLBAR_LOCAL_CSS",
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("BrowserPreloadScript 缺少预期契约片段 %q", needle)
		}
	}
}

func TestSearchRunnerEngineIdentityDistinguishesNamedCustomEngineFromBing(t *testing.T) {
	svc := NewService(ServiceOptions{DataDir: t.TempDir()})
	defer svc.Close()

	runner := NewSearchRunner(svc)
	defer runner.Close()

	if gotID, gotName := runner.EngineID(), runner.EngineName(); gotID != "bing" || gotName != "Bing" {
		t.Fatalf("default engine = (%q, %q), want (bing, Bing)", gotID, gotName)
	}

	updated, err := svc.browserSettings.Update(func(ds *BrowserSettings) {
		ds.CustomSearchEngines = append(ds.CustomSearchEngines, SearchEnginePreset{
			ID:       "eng-kagi",
			Name:     "Kagi",
			Template: "https://kagi.com/search?q=%s",
		})
		ds.SearchEngine = "eng-kagi"
	})
	if err != nil {
		t.Fatalf("browserSettings.Update: %v", err)
	}
	if updated.SearchEngine != "eng-kagi" {
		t.Fatalf("expected active search engine eng-kagi, got %q", updated.SearchEngine)
	}
	if gotID := runner.EngineID(); gotID != "eng-kagi" {
		t.Fatalf("runner.EngineID() = %q, want eng-kagi", gotID)
	}
	if gotName := runner.EngineName(); gotName != "Kagi" {
		t.Fatalf("runner.EngineName() = %q, want Kagi (must not fall back to Bing)", gotName)
	}
}
