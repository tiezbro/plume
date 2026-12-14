// toolbar_test.go 覆盖浏览器工具栏核心回归断言：
// 地址栏在网页加载/标题/进度/书签/主题/语言变更期间绝不重建、不丢焦点、不覆盖草稿；
// 新建空白标签（+/⌘T）异步聚焦地址栏并以 newTab=true 提交；视口自定义宽高、缩放与历史/书签联想。
package browser

import (
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertNoToolbarAddrRemake(t *testing.T, tt *ui.Tester, since int, phase string) {
	t.Helper()
	for _, rm := range tt.Remakes()[since:] {
		// panelBuildReactiveToggleIconBtn 仅在 loading/bookmarked 布尔切换时替换单个 SVG 节点（Made==1），
		// 地址栏 form.TextField 包含多个节点，任何 >1 节点的 toolbar.go 重建都意味着地址栏或工具栏被错误重建。
		if rm.Remade() && strings.Contains(rm.At, "toolbar.go") && rm.Made > 1 {
			t.Fatalf("%s 触发了 toolbar.go 地址栏/工具栏重建: %+v", phase, rm)
		}
	}
}

func TestToolbarAddressBarPreservesFocusAndDraftDuringPageUpdates(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-1",
				URL:           "https://example.com/app",
				Title:         "App",
				ActiveForUser: true,
				Loaded:        true,
				CanGoBack:     true,
				CanGoForward:  false,
			},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-focus", "main", 1, false, nil, nil)

	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palSig := ui.NewSignal(palLight)
	mZH := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(v, deps)
	}, 680, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	addrLabel := mZH.BrowserAddressPlaceholder()
	if err := tt.Focus(addrLabel); err != nil {
		t.Fatalf("聚焦地址栏失败: %v", err)
	}
	tt.Frame()
	if !tt.Focused(addrLabel) {
		t.Fatal("地址栏应处于聚焦态")
	}
	tt.Type("docs")
	tt.Frame()

	// 1. 连续推送网页加载进度、标题变化、URL 重定向与前进/后退变化：
	//    铁律：绝不能重建地址栏、绝不能抢走焦点、绝不能覆盖正在编辑的草稿！
	since := len(tt.Remakes())
	h.state.Tabs[0].Loading = true
	h.state.Tabs[0].Title = "Loading Redirect..."
	h.state.Tabs[0].URL = "https://example.com/redirected"
	h.state.Tabs[0].CanGoForward = true
	h.emit(panelTopicUpdated, panelMarshalJSON(h.state))
	tt.Frame()
	assertNoToolbarAddrRemake(t, tt, since, "网页加载态变化")

	since = len(tt.Remakes())
	h.state.Tabs[0].Loading = false
	h.state.Tabs[0].Title = "Redirected Finished"
	h.emit(panelTopicUpdated, panelMarshalJSON(h.state))
	tt.Frame()
	assertNoToolbarAddrRemake(t, tt, since, "网页加载完成与标题变更")

	if !tt.Focused(addrLabel) {
		t.Fatal("网页加载/标题/进度更新抢走了地址栏焦点")
	}
	info, ok := tt.AccessNamed(addrLabel)
	if !ok || !strings.Contains(info.Value, "docs") {
		t.Fatalf("网页更新覆写了地址栏草稿，access=%+v ok=%v", info, ok)
	}

	// 2. 点击收藏星标添加/取消收藏：工具栏与地址栏绝不重建，Tooltip/Label 响应式更新。
	since = len(tt.Remakes())
	if err := tt.Click(mZH.BrowserBookmarkAdd()); err != nil {
		t.Fatalf("点击添加书签星标失败: %v", err)
	}
	tt.Frame()
	assertNoToolbarAddrRemake(t, tt, since, "添加书签")
	since = len(tt.Remakes())
	if err := tt.Click(mZH.BrowserBookmarkRemove()); err != nil {
		t.Fatalf("取消书签星标失败（星标标签应已响应式更新）: %v", err)
	}
	tt.Frame()
	assertNoToolbarAddrRemake(t, tt, since, "取消书签")

	// 3. 运行期热切深色主题与英文语言：全树零重建且星标无障碍标签实时切至英文。
	since = len(tt.Remakes())
	palSig.Set(palDark)
	tt.SetLocale("en")
	tt.Frame()
	for _, rm := range tt.Remakes()[since:] {
		if rm.Remade() {
			t.Fatalf("主题与语言热切换不应触发任何子树重建: %+v", rm)
		}
	}
	mEN := locales.In("en")
	if _, ok := tt.Find(mEN.BrowserBookmarkAdd()); !ok {
		t.Fatalf("切至英文后星标按钮标签应更新为 %q", mEN.BrowserBookmarkAdd())
	}
	assertPanelCleanSignals(t, tt)
}

func TestToolbarNewTabShortcutFocusesAddressBarAndOpensNewTabOnEnter(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-1", URL: "https://first.example.com", Title: "First", ActiveForUser: true, Loaded: true},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-newtab", "main", 1, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 680, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 触发 ⌘T / Ctrl+T 快捷键：清空草稿、经 c.Post 异步聚焦地址栏且零重建。
	since := len(tt.Remakes())
	mod := ui.Cmd
	if runtime.GOOS != "darwin" {
		mod = ui.Ctrl
	}
	tt.Key(mod, ui.KeyT)
	tt.Frame()
	tt.Frame()
	assertNoToolbarAddrRemake(t, tt, since, "快捷键新建空白标签")

	addrLabel := mZH.BrowserAddressPlaceholder()
	if !tt.Focused(addrLabel) {
		t.Fatal("⌘T/Ctrl+T 应通过 c.Post 聚焦地址栏")
	}

	tt.Type("https://second.example.com")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	req, ok := h.lastActionReq("omnibox")
	if !ok || req.Text != "https://second.example.com" || req.Params["newTab"] != "true" {
		t.Fatalf("新建空白标签后回车应提交 omnibox(newTab=true)，got=%+v ok=%v", req, ok)
	}
	assertPanelCleanSignals(t, tt)
}

func TestToolbarViewportCustomSizeZoomAndSuggestions(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-1",
				URL:           "https://app.example.com",
				Title:         "App",
				ActiveForUser: true,
				Loaded:        true,
				CanGoBack:     true,
				CanGoForward:  true,
				Viewport:      pluginapi.BrowserViewportSpec{Preset: "responsive", Zoom: 1.0},
			},
			{
				ID:     "tab-hist",
				URL:    "https://history-guide.example.com",
				Title:  "History Guide",
				Loaded: true,
			},
		},
		Settings: &pluginapi.BrowserSettingsView{
			DefaultOpenLinks: true,
			DefaultZoom:      1.0,
			SearchEngine:     "bing",
			Bookmarks: []pluginapi.BrowserBookmarkView{
				{ID: "bm-guide", Title: "Plume Guide", URL: "https://guide.example.com"},
			},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-vp", "main", 1, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 720, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 前进/后退按钮正确发往 web_surface.navigate。
	if err := tt.Click(mZH.BrowserBack()); err != nil {
		t.Fatalf("点击后退失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastNavigateReq("back"); !ok {
		t.Fatal("后退按钮应调用 web_surface.navigate(back)")
	}
	if err := tt.Click(mZH.BrowserForward()); err != nil {
		t.Fatalf("点击前进失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastNavigateReq("forward"); !ok {
		t.Fatal("前进按钮应调用 web_surface.navigate(forward)")
	}

	// 2. 打开视口与缩放弹层，测试缩放 +10% 与自定义宽高 1024×768 应用。
	if err := tt.Click(mZH.BrowserViewportLabel()); err != nil {
		t.Fatalf("打开视口弹层失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserViewportCustom()) || !tt.HasText("100%") {
		t.Fatalf("视口弹层应展示自定义尺寸与 100%% 缩放，texts=%v", tt.Texts())
	}
	if err := tt.Click("+"); err != nil {
		t.Fatalf("点击放大按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("110%") {
		t.Fatalf("放大后缩放读数应立即更新为 110%%，texts=%v", tt.Texts())
	}
	vpZoomReq, ok := h.lastActionReq("set_viewport")
	if !ok || vpZoomReq.Params["zoom"] != "1.10" {
		t.Fatalf("缩放操作应发往 set_viewport(zoom=1.10)，got=%+v ok=%v", vpZoomReq, ok)
	}

	if err := tt.Focus("W"); err != nil {
		t.Fatalf("聚焦自定义宽度输入框失败: %v", err)
	}
	tt.Frame()
	for range 6 {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("1024")
	if err := tt.Focus("H"); err != nil {
		t.Fatalf("聚焦自定义高度输入框失败: %v", err)
	}
	tt.Frame()
	for range 6 {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("768")
	tt.Frame()
	if err := tt.Click(mZH.BrowserViewportApply()); err != nil {
		t.Fatalf("点击应用自定义视口失败: %v", err)
	}
	tt.Frame()
	vpCustomReq, ok := h.lastActionReq("set_viewport")
	if !ok || vpCustomReq.Params["preset"] != "custom" || vpCustomReq.Params["width"] != "1024" || vpCustomReq.Params["height"] != "768" {
		t.Fatalf("自定义视口应提交 1024x768，got=%+v ok=%v", vpCustomReq, ok)
	}

	// 3. 点击新建空白标签并输入关键字，验证书签 + 访问历史联想建议条。
	if err := tt.Click(mZH.BrowserNewTab()); err != nil {
		t.Fatalf("点击新建标签失败: %v", err)
	}
	tt.Frame()
	tt.Frame()
	tt.Type("guide")
	tt.Frame()
	if !tt.HasText("Plume Guide") || !tt.HasText("History Guide") {
		t.Fatalf("联想建议条应同时命中书签与访问历史，texts=%v", tt.Texts())
	}
	if err := tt.Click("Plume Guide"); err != nil {
		t.Fatalf("点击书签联想项失败: %v", err)
	}
	tt.Frame()
	if req, ok := h.lastActionReq("omnibox"); !ok || req.Text != "https://guide.example.com" || req.Params["newTab"] != "true" {
		t.Fatalf("点击联想项应通过 omnibox 导航（携带 pendingNewTab=true），got=%+v ok=%v", req, ok)
	}

	// 4. DevTools 与外部浏览器打开动作。
	if err := tt.Click(mZH.BrowserDevTools()); err != nil {
		t.Fatalf("点击 DevTools 失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("open_devtools"); !ok {
		t.Fatal("点击 DevTools 应发送 open_devtools")
	}
	if err := tt.Click(mZH.BrowserOpenExternal()); err != nil {
		t.Fatalf("点击外部浏览器打开失败: %v", err)
	}
	tt.Frame()
	if extReq, ok := h.lastActionReq("open_external"); !ok || extReq.Params["url"] != "https://app.example.com" {
		t.Fatalf("外部打开应提交当前 http(s) URL，got=%+v ok=%v", extReq, ok)
	}
	assertPanelCleanSignals(t, tt)
}
