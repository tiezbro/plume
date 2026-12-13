// browser_automation_ui_test.go 验证内置浏览器热停用（CanDisable=true）自动收起面板、锁定横幅与工具栏禁用态以及「停止并接管」交互。
package browser

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

func TestBrowserCanDisableHotToggleAndClosesPanels(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)

	if !p.Manifest().CanDisable {
		t.Fatal("expected plume.browser Manifest.CanDisable == true")
	}
	if len(p.AgentTools()) == 0 || len(p.AgentHooks()) == 0 {
		t.Fatal("expected tools and hooks exposed when enabled")
	}

	// 打开浏览器面板并上锁后执行 Deactivate：必须清空面板、释放锁态并下线工具/钩子。
	p.OpenPanelForSession("sess-ui-1")
	if !a.Panels.PanelOpen || a.FindPanelTabByKind(state.PanelTabKind(domain.PanelKind)) == nil {
		t.Fatal("expected browser panel open before Deactivate")
	}
	p.Manager().SetAgentLock("sess-ui-1", "tab-1", "点击登录", 1, 2)

	if err := p.Deactivate(context.Background()); err != nil {
		t.Fatalf("Deactivate failed: %v", err)
	}
	if p.AgentTools() != nil || p.AgentHooks() != nil {
		t.Fatal("expected AgentTools and AgentHooks nil after Deactivate")
	}
	if a.FindPanelTabByKind(state.PanelTabKind(domain.PanelKind)) != nil {
		t.Fatal("expected browser panel tab removed on Deactivate")
	}
	if p.Manager().AgentLock("sess-ui-1").Locked {
		t.Fatal("expected agent lock cleared on Deactivate")
	}

	// 热恢复后工具与面板贡献立即重新生效。
	if err := p.Activate(nil); err != nil {
		t.Fatalf("re-Activate failed: %v", err)
	}
	if len(p.AgentTools()) != 5 {
		t.Fatalf("expected 5 browser tools after re-Activate, got %d", len(p.AgentTools()))
	}
}

func TestBrowserAgentLockBannerDisablesToolbarAndStopsOnTakeover(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{
		DataDir:   dir,
		RT:        state.NewRuntime(state.RuntimeOptions{DataDir: dir}),
		CurrentID: "sess-lock-ui",
		Prefs:     state.DefaultPreferences(),
		Views:     map[string]*state.SessionView{"sess-lock-ui": {Id: "sess-lock-ui"}},
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	a.Prefs.ReduceMotion = "on"
	a.EnsurePanes()

	stoppedSID := ""
	p := New(a, &Host{
		StopSession: func(sid string) { stoppedSID = sid },
	})
	if err := p.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	t.Cleanup(func() { _ = p.Deactivate(context.Background()) })

	target, err := domain.ResolveTarget("https://example.com/dashboard", domain.PolicyOptions{})
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	info, _, err := p.Manager().OpenTab(context.Background(), "sess-lock-ui", target, false, true)
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	p.Manager().SetAgentLock("sess-lock-ui", info.ID, "点击「提交」", 2, 4)

	mZH := locales.In("zh-Hans")
	palLight := theme.Compute(false, theme.AccentBlue, 0.6)
	palLight.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(palLight, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 1, Kind: domain.PanelKind, SessionID: "sess-lock-ui", PanelW: 680, PanelH: 760, Shown: true,
			})
		})
	}, 680, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 顶部不再堆叠笨重蓝色横幅；底部正中必须展示极简红色「停止」胶囊按钮。
	allText := strings.Join(tester.Texts(), " ")
	if strings.Contains(allText, mZH.BrowserAgentLockHint()) {
		t.Fatalf("expected top lock banner removed, texts=%q", allText)
	}
	if !tester.HasText(mZH.CommonStop()) {
		t.Fatalf("expected minimal bottom stop pill %q, texts=%q", mZH.CommonStop(), allText)
	}

	// 点击底部「停止」必须立刻解除锁定并触发 StopSession。
	if err := tester.Click(mZH.CommonStop()); err != nil {
		t.Fatalf("click bottom stop pill failed: %v", err)
	}
	tester.Advance(24 * time.Millisecond)
	tester.Frame()

	if stoppedSID != "sess-lock-ui" {
		t.Fatalf("expected StopSession('sess-lock-ui'), got %q", stoppedSID)
	}
	if p.Manager().AgentLock("sess-lock-ui").Locked {
		t.Fatal("expected agent lock released immediately after stop click")
	}
	if tester.HasText(mZH.CommonStop()) {
		t.Fatalf("expected bottom stop pill hidden after unlock, texts=%q", tester.Texts())
	}
	assertCleanBrowserSignals(t, tester)
}

func TestBrowserInspectBottomPillOmitsRawHTMLNoise(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	if err := p.OpenURLInPanel("sess-ui-1", "https://example.com/form", true); err != nil {
		t.Fatal(err)
	}
	p.SetInspectCapture("sess-ui-1", &InspectCapture{
		URL:       "https://example.com/form",
		Selector:  "html > body > pre",
		Tag:       "pre",
		OuterHTML: `<pre style="word-wrap: break-word;">{"noisy":"raw-html"}</pre>`,
		Styles:    map[string]string{"width": "520px", "height": "680px"},
	})

	mZH := locales.In("zh-Hans")
	palLight := theme.Compute(false, theme.AccentBlue, 0.6)
	palLight.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(palLight, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 1, Kind: domain.PanelKind, SessionID: "sess-ui-1", PanelW: 680, PanelH: 760, Shown: true,
			})
		})
	}, 680, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	allText := strings.Join(tester.Texts(), " ")
	if !strings.Contains(allText, "html > body > pre") || !strings.Contains(allText, "520×680") {
		t.Fatalf("expected clean selector and dimensions in bottom inspect pill, texts=%q", allText)
	}
	if strings.Contains(allText, `"noisy":"raw-html"`) || strings.Contains(allText, "<pre style=") {
		t.Fatalf("inspect pill must not render cluttered raw outerHTML line, texts=%q", allText)
	}
	if !tester.HasText(mZH.BrowserInspectSendToAgent()) {
		t.Fatalf("expected Send to Agent pill button, texts=%q", allText)
	}
	assertCleanBrowserSignals(t, tester)
}

func TestPreloadScriptIncludesOverlayAndVirtualCursorContracts(t *testing.T) {
	script := PreloadScript()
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
			t.Fatalf("PreloadScript missing expected contract symbol %q", needle)
		}
	}
	for _, removed := range []string{
		"plume-trail",
		"plume-frame",
	} {
		if strings.Contains(script, removed) {
			t.Fatalf("PreloadScript must not contain removed visual clutter %q", removed)
		}
	}
}

type fakePopupOpener struct {
	sid, tabID string
	reloaded   atomic.Bool
	snap       domain.PageSnapshot
	mu         sync.Mutex
	writeback  *domain.PopupLoginResult
	doneCh     chan domain.PopupLoginResult
}

func (f *fakePopupOpener) SessionID() string        { return f.sid }
func (f *fakePopupOpener) TabID() string            { return f.tabID }
func (f *fakePopupOpener) IsClosed() bool           { return false }
func (f *fakePopupOpener) ReloadForPopupWriteback() { f.reloaded.Store(true) }
func (f *fakePopupOpener) IsLoading() bool          { return false }
func (f *fakePopupOpener) URL() string              { return f.snap.URL }
func (f *fakePopupOpener) Title() string            { return f.snap.Title }
func (f *fakePopupOpener) ReadSnapshot(_ context.Context, _ domain.PageReadRequest) (domain.PageSnapshot, error) {
	return f.snap, nil
}
func (f *fakePopupOpener) ApplyPopupWriteback(res domain.PopupLoginResult) {
	f.mu.Lock()
	cp := res
	f.writeback = &cp
	f.mu.Unlock()
	select {
	case f.doneCh <- res:
	default:
	}
}

func TestPopupCloseWritebackReloadsOpenerAndRechecksWall(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	target, err := domain.ResolveTarget("https://app.example.com/login", domain.PolicyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tab, _, err := p.Manager().OpenTab(context.Background(), "sess-ui-1", target, true, false)
	if err != nil {
		t.Fatal(err)
	}
	p.driver.popupSettleFn = func(ctx context.Context, opener popupOpenerAdapter) (domain.PageSnapshot, error) {
		return opener.ReadSnapshot(ctx, domain.PageReadRequest{})
	}

	// 场景 1：登录弹窗完成后关闭 -> 自动刷新来源页、重检登录墙为清除，并回写到 Manager。
	opener := &fakePopupOpener{
		sid:    "sess-ui-1",
		tabID:  tab.ID,
		doneCh: make(chan domain.PopupLoginResult, 1),
		snap: domain.PageSnapshot{
			URL:   "https://app.example.com/dashboard",
			Title: "Dashboard",
			Text:  "Welcome back",
		},
	}
	p.driver.markPendingPopup(opener, "https://oauth.example.com/authorize")
	entry, ok := p.driver.consumePendingPopup()
	if !ok {
		t.Fatal("expected pending popup entry")
	}
	fp := &fakePopupPage{}
	var closedFn func()
	p.driver.attachPopupWindow(fp, func(fn func()) func() {
		closedFn = fn
		return func() {}
	}, entry)
	fp.navFn(&mygo.NavigateEvent{URL: "https://oauth.example.com/callback?ok=1"})
	if closedFn == nil {
		t.Fatal("expected popup OnClosed listener attached")
	}
	closedFn()

	select {
	case res := <-opener.doneCh:
		if !opener.reloaded.Load() {
			t.Fatal("expected opener reloaded on popup close")
		}
		if !res.WallCleared || res.Wall != domain.WallNone {
			t.Fatalf("expected WallCleared=true, got %+v", res)
		}
		if res.PopupURL != "https://oauth.example.com/callback?ok=1" || res.OpenerURL != "https://app.example.com/dashboard" {
			t.Fatalf("unexpected writeback URLs: %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for popup close writeback")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		if saved, ok := p.Manager().LastPopupLoginResult("sess-ui-1", tab.ID); ok && saved.WallCleared {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected Manager.LastPopupLoginResult updated with WallCleared=true")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 场景 2：用户取消关闭弹窗后来源页仍命中登录墙 -> WallCleared 必须为 false。
	openerStillWall := &fakePopupOpener{
		sid:    "sess-ui-1",
		tabID:  tab.ID,
		doneCh: make(chan domain.PopupLoginResult, 1),
		snap: domain.PageSnapshot{
			URL:   "https://app.example.com/login",
			Title: "Sign in",
			WallSignals: domain.WallSignals{
				URL:    "https://app.example.com/login",
				Inputs: []domain.WallInputSignal{{Type: "password", Visible: true}},
			},
		},
	}
	p.driver.markPendingPopup(openerStillWall, "https://oauth.example.com/single-step")
	entry2, _ := p.driver.consumePendingPopup()
	fp2 := &fakePopupPage{}
	var closedFn2 func()
	p.driver.attachPopupWindow(fp2, func(fn func()) func() {
		closedFn2 = fn
		return func() {}
	}, entry2)
	closedFn2()

	select {
	case res := <-openerStillWall.doneCh:
		if res.WallCleared || res.Wall != domain.WallSignIn {
			t.Fatalf("expected WallSignIn & WallCleared=false when still gated, got %+v", res)
		}
		if res.PopupURL != "https://oauth.example.com/single-step" {
			t.Fatalf("单页弹窗未触发额外 OnWillNavigate 时应保留初始 URL，got=%q", res.PopupURL)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for gated popup writeback")
	}
}

func TestBrowserToolbarCustomViewportAndSettingsDefaultZoomUI(t *testing.T) {
	_, p, _ := newTestAppAndPlugin(t)
	if err := p.OpenURLInPanel("sess-ui-1", "https://example.com/vp", true); err != nil {
		t.Fatal(err)
	}
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	// 1) 工具栏视口弹层自定义宽高输入并应用。
	p.viewportMenuOpen = true
	p.vpCustomWSig.Set("1024")
	p.vpCustomHSig.Set("768")
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 1, Kind: domain.PanelKind, SessionID: "sess-ui-1", PanelW: 720, PanelH: 760, Shown: true,
			})
		})
	}, 720, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !tester.HasText(mZH.BrowserViewportCustom()) || !tester.HasText(mZH.BrowserViewportApply()) {
		t.Fatalf("expected custom viewport UI in popover, texts=%v", tester.Texts())
	}
	if err := tester.Click(mZH.BrowserViewportApply()); err != nil {
		t.Fatalf("click apply custom viewport failed: %v", err)
	}
	tester.Frame()
	tabs := p.Manager().ListTabs("sess-ui-1")
	if len(tabs) == 0 || tabs[0].Viewport.Preset != domain.ViewportCustom || tabs[0].Viewport.Width != 1024 || tabs[0].Viewport.Height != 768 {
		t.Fatalf("expected custom viewport 1024x768 applied, got %+v", tabs)
	}
	assertCleanBrowserSignals(t, tester)

	// 2) 设置页默认缩放偏好选择并持久化。
	p.setZoomMenuOpen(true)
	settingsTester := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildSettingsBody(mZH)
			p.BuildSettingsOverlays(mZH)
		})
	}, 720, 800)
	settingsTester.SetLocale("zh-Hans")
	settingsTester.Frame()
	if !settingsTester.HasText(mZH.BrowserSettingsDefaultZoom()) || !settingsTester.HasText("125%") {
		t.Fatalf("expected default zoom setting and 125%% option, texts=%v", settingsTester.Texts())
	}
	if err := settingsTester.Click("125%"); err != nil {
		t.Fatalf("click 125%% zoom option failed: %v", err)
	}
	settingsTester.Frame()
	if got := p.SettingsStore().Get().DefaultZoom; got != 1.25 {
		t.Fatalf("expected DefaultZoom persisted as 1.25, got %v", got)
	}
	assertCleanBrowserSignals(t, settingsTester)
}
