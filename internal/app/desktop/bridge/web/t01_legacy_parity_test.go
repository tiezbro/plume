// t01_legacy_parity_test.go 补齐 T01（c9e681b7）桌面 WebView 桥接层全部 10 项历史防回归测试缺口：
// #119 InjectBridgeScript 标签扫描边界、#129 Preview 单飞与 Dispose 零泄漏、
// #131 桥接脚本转义/旋钮合并/全页滚屏上限/恶意 snapID 404、#137 PreloadScript 契约符号、
// #143 browserPage 无锁原子读零主线程阻塞、#146 ExtraRoots 本地 HTML 200 vs 范围外 403、
// #147 WindowID 工厂切换与 pendingPopupTTL 10s 自动清理、#162 Screenshot 超时策略与取消防重入、
// #163 SearchRunner 策略与 URL 构造、#166 preload_overlay.js 隐藏态禁常驻动画契约。
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/core/agent/runtime/websearch"
)

// #119: 验证预览桥接 InjectBridgeScript 在 7 类 HTML 标签形态与边界输入下的精确注入位置。
func TestInjectBridgeScriptTagScanCases(t *testing.T) {
	initialState := json.RawMessage(`{"step":1}`)
	scriptMarker := `<script>window.__PLUME_INITIAL_STATE__={"step":1};`

	cases := []struct {
		name          string
		rawHTML       string
		wantSubstring string
		wantPrefix    string
	}{
		{
			name:          "大写 HEAD 标签后直接注入",
			rawHTML:       "<HTML><HEAD><title>Demo</title></HEAD><body>ok</body></HTML>",
			wantSubstring: "<HEAD>" + scriptMarker,
		},
		{
			name:          "带属性 head 标签后直接注入",
			rawHTML:       `<html lang="en"><head lang="en"><meta charset="utf-8"></head><body>ok</body></html>`,
			wantSubstring: `<head lang="en">` + scriptMarker,
		},
		{
			name:          "仅 DOCTYPE 与大写 HTML 时补齐 head 包裹注入",
			rawHTML:       "<!DOCTYPE html><HTML><body>ok</body></HTML>",
			wantSubstring: "<!DOCTYPE html><HTML><head>" + scriptMarker,
		},
		{
			name:       "仅含 header 标签不误匹配而是包裹完整文档",
			rawHTML:    "<header>top</header><main>ok</main>",
			wantPrefix: "<!doctype html><html><head>" + scriptMarker,
		},
		{
			name:          "header 后存在 head 时跳过 header 注入到 head",
			rawHTML:       "<header>top</header><HEAD><title>t</title></HEAD>",
			wantSubstring: "<header>top</header><HEAD>" + scriptMarker,
		},
		{
			name:          "前置 Unicode 变长折叠字符 İ 不产生字节偏移漂移",
			rawHTML:       "<!-- İstanbul İ -->\n<HTML><HEAD lang=\"tr\"><title>İ</title></HEAD><body>ok</body></HTML>",
			wantSubstring: `<HEAD lang="tr">` + scriptMarker,
		},
		{
			name:       "未闭合 head 标签回退为完整文档包裹",
			rawHTML:    `<head lang="en"`,
			wantPrefix: "<!doctype html><html><head>" + scriptMarker,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := InjectBridgeScript(tc.rawHTML, initialState)
			if tc.wantSubstring != "" && !strings.Contains(got, tc.wantSubstring) {
				t.Fatalf("InjectBridgeScript 未在预期位置注入脚本：\nwant substring: %q\ngot prefix:     %q", tc.wantSubstring, got[:min(len(got), 240)])
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(got, tc.wantPrefix) {
				t.Fatalf("InjectBridgeScript 前缀不符：\nwant prefix: %q\ngot prefix:  %q", tc.wantPrefix, got[:min(len(got), 240)])
			}
		})
	}
}

// #129: 验证 PreviewHost 6 协程并发激活同快照单飞仅建 1 句柄，且阻塞创建期 DisposeSnapshots 立即销毁慢句柄零泄漏。
func TestPreviewWebViewHostSingleFlightAndNoLeakOnDispose(t *testing.T) {
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:    t.TempDir(),
		PageDriver: drv,
	})
	defer svc.Close()

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)
	host := svc.PreviewHost()

	enterCh := make(chan struct{}, 8)
	releaseCh := make(chan struct{})
	var createdCount atomic.Int32
	drv.mu.Lock()
	drv.onPreviewCreate = func(_ *fakePreviewPageHandle, _ PageCreateRequest) {
		createdCount.Add(1)
		select {
		case enterCh <- struct{}{}:
		default:
		}
		<-releaseCh
	}
	drv.mu.Unlock()

	// 1. 并发 6 协程同时 ActivateInChat 同一快照 -> 单飞仅建 1 个 WebView。
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = host.ActivateInChat(context.Background(), lease, "sess-sf", "surf-sf-1", "prv-sf-1")
		}()
	}
	<-enterCh
	close(releaseCh)
	wg.Wait()

	if got := createdCount.Load(); got != 1 {
		t.Fatalf("expected single-flight creation count=1, got %d", got)
	}

	// 2. 创建阻塞期间并发调用 DisposeSnapshots -> 慢句柄返回后立即 Destroy，绝不泄漏。
	releaseCh2 := make(chan struct{})
	enterCh2 := make(chan struct{}, 2)
	var leakHandlePtr atomic.Pointer[fakePreviewPageHandle]
	drv.mu.Lock()
	drv.onPreviewCreate = func(h *fakePreviewPageHandle, _ PageCreateRequest) {
		leakHandlePtr.Store(h)
		enterCh2 <- struct{}{}
		<-releaseCh2
	}
	drv.mu.Unlock()

	doneAct := make(chan struct{})
	go func() {
		_, _ = host.ActivateInChat(context.Background(), lease, "sess-sf", "surf-sf-2", "prv-sf-2")
		close(doneAct)
	}()
	<-enterCh2
	host.DisposeSnapshots("prv-sf-2")
	close(releaseCh2)
	<-doneAct

	leakHandle := leakHandlePtr.Load()
	if leakHandle == nil || !leakHandle.IsDestroyed() {
		t.Fatal("handle returned after DisposeSnapshots must be immediately Destroyed")
	}
}

// #131: 验证 InjectBridgeScript 转义、旋钮合并保留原状态、全页滚屏步长/切片上限、过期手势与恶意 snapID 404。
func TestPreviewBridgeInjectEscapingTweakMergeAndScrollLimits(t *testing.T) {
	// 1. Unicode 变长字符 'İ' + 大写 <HEAD> + 危险状态序列 </、<!--、U+2028、U+2029。
	rawHTML := "<!-- İstanbul -->\n<HTML><HEAD lang=\"tr\"><title>İ</title></HEAD><body>ok</body></HTML>"
	stateJSON := json.RawMessage(`{"x":"</script><!--` + "\u2028\u2029" + `"}`)
	injected := InjectBridgeScript(rawHTML, stateJSON)
	if !strings.Contains(injected, `<HEAD lang="tr"><script>window.__PLUME_INITIAL_STATE__=`) {
		t.Fatalf("ASCII fold scan must insert accurately after <HEAD ...>, got %q", injected[:min(len(injected), 220)])
	}
	if strings.Contains(injected, `{"x":"</script>`) || strings.Contains(injected, `<!--`+"\u2028") {
		t.Fatalf("state literal must escape </, <!--, U+2028, U+2029")
	}
	if !strings.Contains(injected, `<\/script><\!--\u2028\u2029`) {
		t.Fatalf("expected escaped sequences in injected state literal")
	}

	// 2. 旋钮更新与状态合并保留原 snap.State 其他字段。
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:    t.TempDir(),
		PageDriver: drv,
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)

	snap, err := svc.PreviewStore().Upsert(PreviewSnapshot{
		SessionID:  "sess-p1",
		Title:      "MergeTest",
		SourceKind: SourceHTML,
		HTML:       "<div>ok</div>",
		Published:  true,
		State:      json.RawMessage(`{"customMode":"compare","radius":8}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	tweaks := svc.PreviewHost().UpdateTweakValue(snap.ID, "radius", 20.0)
	if !svc.PreviewHost().TweakDirty(snap.ID) || tweaks["radius"] != 20.0 {
		t.Fatalf("UpdateTweakValue must record radius=20 and mark dirty: dirty=%v tweaks=%+v", svc.PreviewHost().TweakDirty(snap.ID), tweaks)
	}
	var merged map[string]any
	if err := json.Unmarshal(snap.State, &merged); err != nil {
		t.Fatal(err)
	}
	for k, v := range tweaks {
		merged[k] = v
	}
	mergedRaw, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PreviewStore().UpdateState(snap.ID, mergedRaw, true); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.PreviewStore().Get(snap.ID)
	var stateMap map[string]any
	if err := json.Unmarshal(after.State, &stateMap); err != nil {
		t.Fatal(err)
	}
	if stateMap["customMode"] != "compare" || stateMap["radius"].(float64) != 20 {
		t.Fatalf("tweak merge must preserve existing state keys, got %+v", stateMap)
	}

	// 3. ComputeFullPageScrollOffsets 强校验步长下限 >= 100 与最大切片数 <= 64。
	offsets, err := ComputeFullPageScrollOffsets(800, 350, 1)
	if err != nil {
		t.Fatalf("expected step clamped to 100 and 4 slices, got err=%v", err)
	}
	if len(offsets) != 4 || offsets[1] != 100 {
		t.Fatalf("expected clamped 100px step offsets [0 100 200 300], got %v", offsets)
	}
	if _, err := ComputeFullPageScrollOffsets(800, 10000, 1); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("expected >64 slices rejected with ErrSnapshotTooLarge, got %v", err)
	}

	// 4. 原生手势过期（>2s）拒绝 + 恶意 snapID（含分号）返回 404 且不注入 CSP。
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	svc.PreviewHost().MarkUserGestureAt(snap.ID, now.Add(-3*time.Second))
	if svc.PreviewHost().ConsumeRecentUserGesture(snap.ID, now) {
		t.Fatal("expired native gesture (>2s) must be rejected")
	}
	recBadID := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, "plume-preview://bad;evil/index.html", nil)
	PreviewHTTPHandler().ServeHTTP(recBadID, reqBad)
	if recBadID.Code != http.StatusNotFound {
		t.Fatalf("invalid snapID with semicolon must return 404, got %d", recBadID.Code)
	}
	if strings.Contains(recBadID.Header().Get("Content-Security-Policy"), "evil") {
		t.Fatalf("CSP header must never contain injected directive: %q", recBadID.Header().Get("Content-Security-Policy"))
	}
}

// #137: 验证 BrowserPreloadScript 保留冻结桥接、遮罩与虚拟光标契约符号，且不含已移除视觉杂项。
func TestPreloadScriptIncludesOverlayAndVirtualCursorContracts(t *testing.T) {
	script := BrowserPreloadScript()
	for _, needle := range []string{
		"__plumeBrowserSetLock",
		"__plumeOverlay",
		"attachShadow",
		"plume-cursor",
		"plume-thinking-dots",
		"plume-cursor-pill",
		"plume-ripple",
		"plume-inspect-box",
		"plume-shield",
		"wait_for",
		"setNativeInputValue",
		"refMap",
		"resolveRef",
		"toRef",
		"[role='menuitem']",
		`cursor !== "pointer"`,
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("BrowserPreloadScript missing expected contract symbol %q", needle)
		}
	}
	for _, removed := range []string{
		"plume-trail",
		"plume-frame",
	} {
		if strings.Contains(script, removed) {
			t.Fatalf("BrowserPreloadScript must not contain removed visual clutter %q", removed)
		}
	}
}

// #143: 验证 browserPage 的 IsLoading/CanGoBack/CanGoForward 在 wv==nil 时 O(1) 无锁原子读零 panic 零阻塞，且标题更新严格去重。
func TestMyGoPageAtomicLoadingAndNavStateZeroOnMain(t *testing.T) {
	var metaEvents []string
	svc := NewService(ServiceOptions{
		DataDir: t.TempDir(),
		OnBrowserPageMeta: func(sid, tabID string) {
			metaEvents = append(metaEvents, sid+":"+tabID)
		},
	})
	defer svc.Close()

	binding := PageBinding{
		Lease:      Lease{PluginID: BrowserPluginID, InstanceGen: 1},
		SessionID:  "sess-atomic",
		ResourceID: "tab-1",
		SurfaceID:  "ext:plume.browser:browser-panel",
		MountSeq:   1,
	}
	bp := newBrowserPage(nil, svc, binding, nil, "https://example.com", "Example", PolicyOptions{}, false)
	if bp.IsLoading() || bp.CanGoBack() || bp.CanGoForward() {
		t.Fatalf("expected initial atomic nav flags false, got loading=%v back=%v fwd=%v", bp.IsLoading(), bp.CanGoBack(), bp.CanGoForward())
	}
	bp.updateState(func(s *browserPageState) {
		s.loading = true
		s.canGoBack = true
		s.canGoForward = true
	})
	if !bp.IsLoading() || !bp.CanGoBack() || !bp.CanGoForward() {
		t.Fatalf("expected atomic nav flags true, got loading=%v back=%v fwd=%v", bp.IsLoading(), bp.CanGoBack(), bp.CanGoForward())
	}

	// 同时验证 applyTitleUpdate 变更触发一次 OnBrowserPageMeta，空串/空白/重复标题严格零通知。
	if !bp.applyTitleUpdate("Docs Home") || bp.Title() != "Docs Home" || len(metaEvents) != 1 {
		t.Fatalf("expected single OnBrowserPageMeta on title change, title=%q events=%v", bp.Title(), metaEvents)
	}
	for _, dup := range []string{"Docs Home", "  Docs Home  ", "", "   "} {
		if bp.applyTitleUpdate(dup) {
			t.Fatalf("expected no-op for duplicate/empty title %q", dup)
		}
	}
	if len(metaEvents) != 1 {
		t.Fatalf("duplicate/empty titles must not emit meta events: %v", metaEvents)
	}

	bp.Close()
	if bp.IsLoading() {
		t.Fatal("Close must reset atomic loading flag to false")
	}
}

// #146: 验证 ExtraRoots 允许目录经 LocalHTMLHandler 返回 200，范围外文件返回 403。
func TestR2ExtraRootsLocalHTMLHandlerReturns200(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	cwd := filepath.Join(tmp, "cwd")
	extra := filepath.Join(tmp, "extra")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{dataDir, cwd, extra, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	extraHTML := filepath.Join(extra, "guide.html")
	if err := os.WriteFile(extraHTML, []byte("<h1>extra-root-ok</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideHTML := filepath.Join(outside, "nope.html")
	if err := os.WriteFile(outsideHTML, []byte("<h1>outside</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}

	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:           dataDir,
		PageDriver:        drv,
		ResolveSessionCWD: func(string) string { return cwd },
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	lease := Lease{PluginID: BrowserPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)
	surfID := "ext:plume.browser:browser-panel"
	mountSeq := svc.EnsureSurfaceMountSeq(lease, surfID, true)

	// 1. ResolveTarget 在 CWD + ExtraRoots 下解析目标并保留规范化 AllowedRoots。
	target, err := ResolveTarget(extraHTML, PolicyOptions{
		CWD:        cwd,
		DataDir:    dataDir,
		ExtraRoots: []string{extra},
	})
	if err != nil {
		t.Fatalf("ResolveTarget for ExtraRoots HTML failed: %v", err)
	}

	// 2. 登记归属该租约的标签页并透传 target.AllowedRoots -> PolicyOptions.ExtraRoots 注册 plume-local 令牌。
	tab, _, err := svc.BrowserManager().OpenTabWithLease(context.Background(), lease, "sess-extra", surfID, target, true, false)
	if err != nil {
		t.Fatalf("OpenTabWithLease failed: %v", err)
	}
	binding := PageBinding{
		Lease: lease, SessionID: "sess-extra", ResourceID: tab.ID, SurfaceID: surfID, MountSeq: mountSeq,
	}
	polOpts := svc.policyOptionsFor("sess-extra", target.AllowedRoots)
	pg := new(mygo.Page)
	tok, localURL := svc.RegisterLocalHTML(binding, target.LocalPath, pg, polOpts)
	t.Cleanup(func() { svc.RevokeLocalHTMLToken(tok) })
	if tok == "" || localURL == "" {
		t.Fatal("RegisterLocalHTML returned empty token/url")
	}

	// 3. LocalHTMLHandler 对 ExtraRoots 内文件返回 200 与磁盘内容。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, localURL, nil).WithContext(WithCallerPage(context.Background(), pg))
	LocalHTMLHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "extra-root-ok") {
		t.Fatalf("expected 200 OK for ExtraRoots local HTML, got code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 4. 不在 CWD 与 AllowedRoots 内的文件即使被强行注册也仍应被 ValidateLocalHTMLReopen 拒绝返回 403。
	tokOut, urlOut := svc.RegisterLocalHTML(binding, outsideHTML, pg, polOpts)
	t.Cleanup(func() { svc.RevokeLocalHTMLToken(tokOut) })
	recOut := httptest.NewRecorder()
	reqOut := httptest.NewRequest(http.MethodGet, urlOut, nil).WithContext(WithCallerPage(context.Background(), pg))
	LocalHTMLHandler().ServeHTTP(recOut, reqOut)
	if recOut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outside HTML, got %d", recOut.Code)
	}
}

func makeSharedClosureWebViewFactory(tag string) func(mygo.WebViewOptions) *mygo.WebView {
	// 两次调用返回相同函数体代码指针、不同闭包环境的工厂函数，用于检验 WindowID 切窗不依赖函数指针碰撞。
	return func(mygo.WebViewOptions) *mygo.WebView {
		_ = tag
		return nil
	}
}

// #147: 验证同闭包指针切 WindowID 判定工厂变更，以及 pendingPopupTTL（10s）过期自动清理。
func TestR2WindowIDFactorySwitchAndPendingPopupsTTL(t *testing.T) {
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	now := base
	svc := NewService(ServiceOptions{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	defer svc.Close()

	drv := svc.ownedDriver
	if drv == nil {
		t.Fatal("expected default MyGoDriver on Service")
	}

	// 1. 同闭包代码指针、同 Popout=true，但 WindowID 变化 -> 必须判定工厂切换。
	f1 := makeSharedClosureWebViewFactory("pop-1")
	f2 := makeSharedClosureWebViewFactory("pop-2")
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-1", f1); changed {
		t.Fatal("first BindSessionFactory should report changed=false")
	}
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-1", f2); changed {
		t.Fatal("same WindowID must NOT trigger spurious factory rebuild")
	}
	if changed := drv.BindSessionFactory("sess-win", true, "panel-win-2", f2); !changed {
		t.Fatal("different WindowID with same closure code pointer MUST trigger factory switch")
	}

	// 2. pendingPopups 10s TTL 自动清理过期挂起记录，防系统取消建窗时永久泄漏。
	drv.markPendingPopup(nil, "")
	now = base.Add(9 * time.Second)
	if _, ok := drv.consumePendingPopup(); !ok {
		t.Fatal("pending popup within 10s TTL should be consumed")
	}
	if _, ok := drv.consumePendingPopup(); ok {
		t.Fatal("pending popup queue should be empty after consuming the single entry")
	}

	// 挂起一条记录超过 10s TTL 未建窗 -> 自动清理，绝不误伤后续普通窗口。
	drv.markPendingPopup(nil, "")
	now = base.Add(20 * time.Second)
	if _, ok := drv.consumePendingPopup(); ok {
		t.Fatal("expired pending popup (>10s TTL) must be pruned and NOT consumed by later normal window")
	}
}

// #162: 验证 browserPage.screenshotTimeout（Windows 隐藏 2s vs 常规 8s）与 Screenshot(ctx) 取消及防重入 ErrCaptureBusy。
func TestMyGoPageScreenshotTimeoutPolicyAndCancellation(t *testing.T) {
	binding := PageBinding{
		Lease:      Lease{PluginID: BrowserPluginID, InstanceGen: 1},
		SessionID:  "s-shot",
		ResourceID: "tab-1",
		SurfaceID:  "ext:plume.browser:browser-panel",
		MountSeq:   1,
	}
	bp := newBrowserPage(nil, nil, binding, nil, "https://example.com", "Example", PolicyOptions{}, false)

	// 1. Windows 隐藏态走快速宽限超时，挂载后切回可见态超时。
	if d, hidden := bp.screenshotTimeout("windows"); !hidden || d != hiddenWinScreenshotTimeout {
		t.Fatalf("Windows 未挂载标签应走快速隐藏超时：d=%v hidden=%v", d, hidden)
	}
	bp.SetMounted(true)
	if d, hidden := bp.screenshotTimeout("windows"); hidden || d != visibleScreenshotTimeout {
		t.Fatalf("Windows 已挂载标签应走可见超时：d=%v hidden=%v", d, hidden)
	}
	bp.SetMounted(false)
	if d, hidden := bp.screenshotTimeout("darwin"); hidden || d != visibleScreenshotTimeout {
		t.Fatalf("非 Windows 平台应走常规可见超时：d=%v hidden=%v", d, hidden)
	}

	// 2. 阻塞中的 CapturePage 必须在调用方 ctx 超时时立刻返回，且二次并发调用触发 ErrCaptureBusy 防协程泄漏。
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	bp.captureFn = func() ([]byte, error) {
		close(started)
		<-release
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := bp.Screenshot(ctx)
	<-started
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("阻塞截图在 ctx 超时时应立刻返回 DeadlineExceeded，got=%v", err)
	}

	_, busyErr := bp.Screenshot(context.Background())
	if !errors.Is(busyErr, ErrCaptureBusy) {
		t.Fatalf("前次阻塞未释放时再次调用应报 ErrCaptureBusy，got=%v", busyErr)
	}
}

// #163: 验证 SearchRunner 的 Bing 常规/新闻搜索 URL 构造、搜索槽与公网渲染槽导航守卫及提取脚本契约。
func TestSearchRunnerPoliciesAndURLBuilding(t *testing.T) {
	// 1. 默认 Bing 常规搜索与新闻搜索 URL。
	def := DefaultBrowserSettings()
	if u := buildAgentSearchURL(def, "北京今天天气", websearch.TopicGeneral); !strings.HasPrefix(u, "https://www.bing.com/search?q=") {
		t.Fatalf("unexpected bing general search URL: %q", u)
	}
	if u := buildAgentSearchURL(def, "AI math news", websearch.TopicNews); !strings.HasPrefix(u, "https://www.bing.com/news/search?q=") {
		t.Fatalf("unexpected bing news search URL: %q", u)
	}

	// 2. 后台搜索槽导航守卫：放行必应国际/中文镜像，严禁非 http(s)、私网回环与任意第三方跳转。
	bingPol := &slotNavPolicy{allowAnyPublic: false, engineID: "bing", origin: "https://www.bing.com"}
	for _, okURL := range []string{
		"about:blank",
		"https://www.bing.com/search?q=test",
		"https://cn.bing.com/search?q=test",
		"https://www.bing.com/news/search?q=ai",
	} {
		if !allowSearchSlotNavigation(bingPol, okURL) {
			t.Errorf("expected Bing search slot to allow %q", okURL)
		}
	}
	for _, badURL := range []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://127.0.0.1:8080/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"https://evil.example.com/phish",
	} {
		if allowSearchSlotNavigation(bingPol, badURL) {
			t.Errorf("expected Bing search slot to block %q", badURL)
		}
	}

	// 3. 网页渲染兜底槽：放行公网 https，严禁私网与非 http(s)。
	pubPol := &slotNavPolicy{allowAnyPublic: true}
	if !allowSearchSlotNavigation(pubPol, "https://arxiv.org/list/math.HO/recent") {
		t.Fatal("expected public article renderer to allow https://arxiv.org")
	}
	for _, bad := range []string{"http://localhost:3000", "http://127.0.0.1/secret", "http://192.168.1.1/", "file:///tmp/a.html"} {
		if allowSearchSlotNavigation(pubPol, bad) {
			t.Fatalf("expected public article renderer to block %q", bad)
		}
	}

	// 4. 嵌入脚本包含 SERP 与 Article 提取入口。
	script := SearchPreloadScript()
	if !strings.Contains(script, "__plumeExtractSERP") || !strings.Contains(script, "__plumeExtractArticle") {
		t.Fatal("SearchPreloadScript missing SERP or article extractor hooks")
	}
}

// #166: 验证 preload_overlay.js 隐藏态禁常驻无限动画/will-change、prefers-reduced-motion 与未挂载收到 unlocked 不懒建 Shadow DOM。
func TestPreloadOverlayStopsAnimationsWhenHidden(t *testing.T) {
	css := browserPreloadOverlayJS

	// 1. 基础 .plume-thinking-dot 规则严禁挂无限 animation，必须默认 animation: none。
	baseDotRule := regexp.MustCompile(`(?s)(?:^|\n)\s*\.plume-thinking-dot\s*\{([^}]*)\}`)
	m := baseDotRule.FindStringSubmatch(css)
	if len(m) < 2 {
		t.Fatal("expected base .plume-thinking-dot CSS rule in preload_overlay.js")
	}
	if !strings.Contains(m[1], "animation: none") || strings.Contains(m[1], "infinite") {
		t.Fatalf("base .plume-thinking-dot rule must keep animation disabled when hidden, got:\n%s", m[1])
	}

	// 2. plumeDotPulse 无限动画只能挂在 .plume-cursor.visible.thinking .plume-thinking-dot 可见思考态。
	activeDotRule := regexp.MustCompile(`(?s)\.plume-cursor\.visible\.thinking\s+\.plume-thinking-dot\s*\{([^}]*)\}`)
	am := activeDotRule.FindStringSubmatch(css)
	if len(am) < 2 || !strings.Contains(am[1], "plumeDotPulse") || !strings.Contains(am[1], "infinite") {
		t.Fatalf("expected plumeDotPulse animation scoped to .plume-cursor.visible.thinking .plume-thinking-dot")
	}

	// 3. .plume-cursor 隐藏态必须 visibility: hidden 且不常驻 will-change: transform, opacity。
	baseCursorRule := regexp.MustCompile(`(?s)(?:^|\n)\s*\.plume-cursor\s*\{([^}]*)\}`)
	cm := baseCursorRule.FindStringSubmatch(css)
	if len(cm) < 2 {
		t.Fatal("expected base .plume-cursor CSS rule in preload_overlay.js")
	}
	if !strings.Contains(cm[1], "visibility: hidden") || strings.Contains(cm[1], "will-change: transform") {
		t.Fatalf("hidden .plume-cursor must set visibility: hidden and avoid permanent will-change layer, got:\n%s", cm[1])
	}
	visibleCursorRule := regexp.MustCompile(`(?s)\.plume-cursor\.visible\s*\{([^}]*)\}`)
	vcm := visibleCursorRule.FindStringSubmatch(css)
	if len(vcm) < 2 || !strings.Contains(vcm[1], "visibility: visible") {
		t.Fatalf("expected .plume-cursor.visible to restore visibility: visible")
	}

	// 4. prefers-reduced-motion 须覆盖高优先级 .plume-cursor.visible.thinking .plume-thinking-dot。
	if !strings.Contains(css, ".plume-cursor.visible.thinking .plume-thinking-dot { animation: none;") {
		t.Fatal("prefers-reduced-motion must disable animation on .plume-cursor.visible.thinking .plume-thinking-dot")
	}

	// 5. 未挂载遮罩时收到 unlocked 不应懒创建 Shadow DOM，隐藏时应统一调用 stopCursorMotion 清理 rAF/定时器。
	if !strings.Contains(css, "if (!on && !hostEl)") || !strings.Contains(css, "function stopCursorMotion()") {
		t.Fatal("preload_overlay.js must short-circuit unlocked state before DOM creation and clear motion timers on hide")
	}
}
