// panel_empty_layout_test.go 守护内置浏览器空态与工具栏在窄/宽/矮面板及多书签下的自适应布局：
// 窄面板工具栏收纳次级操作且全员不裁切、宽面板 400 封顶居中且工具栏全展开、
// 矮面板即使含多条书签也不越界裁切，以及「更多」菜单切换视口预设与完整生命周期收口。
package browser

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// renderEmptyStart 无头渲染空态面板并返回空态搜索框 bounds 与 tester 供进一步核验工具栏与书签布局。
func renderEmptyStart(t *testing.T, panelW, panelH float32, bookmarkCount int) (*ui.Tester, ui.Rect) {
	t.Helper()
	bookmarks := make([]pluginapi.BrowserBookmarkView, 0, bookmarkCount)
	for i := range bookmarkCount {
		bookmarks = append(bookmarks, pluginapi.BrowserBookmarkView{
			ID:    fmt.Sprintf("bm-layout-%d", i+1),
			Title: fmt.Sprintf("书签项目 %d", i+1),
			URL:   fmt.Sprintf("https://example.com/%d", i+1),
		})
	}
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode: "browser",
		Settings: &pluginapi.BrowserSettingsView{
			DefaultOpenLinks: true,
			DefaultZoom:      1.0,
			SearchEngine:     "bing",
			Bookmarks:        bookmarks,
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-empty-layout", "main", 1, false, nil, nil)
	v.Width = ui.NewSignal(panelW)
	v.Height = ui.NewSignal(panelH)

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildPanel(v, deps)
		})
	}, panelW, panelH)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	assertPanelCleanSignals(t, tester)

	placeholder := mZH.BrowserAddressPlaceholder()
	found, best := false, ui.Rect{}
	for _, acc := range tester.AccessAll() {
		if acc.Placeholder != placeholder {
			continue
		}
		if !found || acc.Bounds.Y > best.Y {
			found, best = true, acc.Bounds
		}
	}
	if !found {
		t.Fatalf("未渲染出空态搜索框（PanelW=%.0f PanelH=%.0f）", panelW, panelH)
	}
	return tester, best
}

func TestBrowserEmptyStartSearchAdaptiveLayout(t *testing.T) {
	const tol = 2.0
	mZH := locales.In("zh-Hans")

	// 1. 窄面板（280px）：搜索框与顶部工具栏全部控件均必须落在 [0, 280] 内，次级按钮收纳到「更多」。
	narrowTester, narrow := renderEmptyStart(t, 280, 900, 0)
	if narrow.X < -tol || narrow.X+narrow.W > 280+tol {
		t.Fatalf("窄面板搜索框溢出裁切: rect=%+v panelW=280", narrow)
	}
	moreRect, hasMore := narrowTester.Find(mZH.CommonMore())
	if !hasMore {
		t.Fatalf("窄面板（280px）工具栏应将次级操作收纳到「更多」按钮，texts=%q", narrowTester.Texts())
	}
	if moreRect.X < -tol || moreRect.X+moreRect.W > 280+tol {
		t.Fatalf("窄面板「更多」按钮越界裁切: rect=%+v panelW=280", moreRect)
	}
	for _, acc := range narrowTester.AccessAll() {
		if acc.Bounds.W <= 0 || acc.Bounds.Y >= 74 {
			continue
		}
		if acc.Bounds.X < -tol || acc.Bounds.X+acc.Bounds.W > 280+tol {
			t.Fatalf("窄面板顶部栏控件 %q 溢出裁切: rect=%+v panelW=280", acc.Name, acc.Bounds)
		}
	}

	// 2. 宽面板（1000px）：搜索行以 400 封顶居中，工具栏全展开（显示 DevTools 等独立按钮而非收纳）。
	wideTester, wide := renderEmptyStart(t, 1000, 900, 0)
	if wide.W > 400+tol {
		t.Fatalf("宽面板搜索行未封顶 400: rect=%+v", wide)
	}
	if wide.X < 300-tol || wide.X+wide.W > 700+tol {
		t.Fatalf("宽面板搜索行未随 400 卡片居中: rect=%+v 期望落在 300..700", wide)
	}
	if _, ok := wideTester.Find(mZH.BrowserDevTools()); !ok {
		t.Fatalf("宽面板（1000px）工具栏应展开显示 DevTools 按钮")
	}
	if _, ok := wideTester.Find(mZH.CommonMore()); ok {
		t.Fatalf("宽面板（1000px）工具栏不应展示收纳用的「更多」按钮")
	}

	// 3. 矮面板（460×240）叠加 8 条书签：紧凑顶对齐 + 滚动兜底，搜索框与快捷应用不因多书签向上越界裁切。
	shortTester, short := renderEmptyStart(t, 460, 240, 8)
	if short.Y < 70-tol || short.Y+short.H > 240+tol {
		t.Fatalf("矮面板多书签下搜索框越界: rect=%+v panelH=240", short)
	}
	if ghRect, ok := shortTester.Find("GitHub"); !ok || ghRect.Y < 70-tol {
		t.Fatalf("矮面板多书签下快捷导航图标被顶出视口: ok=%v rect=%+v", ok, ghRect)
	}
	if shortTester.HasText(mZH.BrowserEmptyTitle()) {
		t.Fatalf("新版起始页不应再渲染冗余的「内置浏览器」标题，texts=%q", shortTester.Texts())
	}

	// 4. 窄面板（280px）在已打开标签页下点击「更多」可展开次级操作，并无缝切到视口预设浮层。
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-narrow",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-narrow",
				URL:           "https://example.com",
				Title:         "Example",
				ActiveForUser: true,
				Loaded:        true,
				Viewport:      pluginapi.BrowserViewportSpec{Preset: "responsive", Zoom: 1.0},
			},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-narrow-more", "main", 2, false, nil, nil)
	v.Width = ui.NewSignal(float32(280))
	v.Height = ui.NewSignal(float32(720))

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	moreTester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildPanel(v, deps)
		})
	}, 280, 720)
	moreTester.SetLocale("zh-Hans")
	moreTester.Frame()
	moreTester.Frame()

	if err := moreTester.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("点击窄面板「更多」按钮失败：%v", err)
	}
	moreTester.Frame()
	if !moreTester.HasText(mZH.BrowserDevTools()) || !moreTester.HasText(mZH.BrowserViewportLabel()) {
		t.Fatalf("「更多」菜单应展示收纳的次级操作，texts=%q", moreTester.Texts())
	}
	if err := moreTester.Click(mZH.BrowserViewportLabel()); err != nil {
		t.Fatalf("点击「更多」菜单中的视口预设失败：%v", err)
	}
	moreTester.Frame()
	if !moreTester.HasText(mZH.BrowserViewportResponsive()) || !moreTester.HasText(mZH.BrowserViewportCustom()) {
		t.Fatalf("从「更多」切到视口预设后应展开视口浮层，texts=%q", moreTester.Texts())
	}
	if moreTester.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("切到视口预设后「更多」浮层应已关闭，texts=%q", moreTester.Texts())
	}
	if err := moreTester.Click(splitViewportPresetTitle(mZH.BrowserViewportMobile(), "390×844")); err != nil {
		t.Fatalf("点击视口预设选项失败：%v", err)
	}
	moreTester.Frame()
	if req, ok := h.lastActionReq("set_viewport"); !ok || req.Params["preset"] != "mobile" {
		t.Fatalf("从「更多」切换后的视口浮层应正常提交 set_viewport(mobile)，got=%+v ok=%v", req, ok)
	}
	assertPanelCleanSignals(t, moreTester)
}

func TestBrowserCompactMoreMenuActionsAndLifecycle(t *testing.T) {
	mZH := locales.In("zh-Hans")
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-1",
				URL:           "https://example.com/narrow",
				Title:         "Narrow",
				ActiveForUser: true,
				Loaded:        true,
			},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-narrow-life", "main", 3, false, nil, nil)
	v.Width = ui.NewSignal(float32(280))
	v.Height = ui.NewSignal(float32(720))

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildPanel(v, deps)
		})
	}, 280, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 从「更多」菜单触发 DevTools 与外部浏览器打开。
	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("打开「更多」菜单失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserDevTools()); err != nil {
		t.Fatalf("点击「更多」菜单内 DevTools 失败：%v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("open_devtools"); !ok {
		t.Fatal("「更多」菜单内 DevTools 应发往 open_devtools")
	}

	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("再次打开「更多」菜单失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserOpenExternal()); err != nil {
		t.Fatalf("点击「更多」菜单内外部打开失败：%v", err)
	}
	tt.Frame()
	if req, ok := h.lastActionReq("open_external"); !ok || req.Params["url"] != "https://example.com/narrow" {
		t.Fatalf("「更多」菜单内外部打开应提交当前 URL，got=%+v ok=%v", req, ok)
	}

	// 2. 开启元素检视后再打开「更多」：首次 Esc 仅关「更多」浮层，第二次 Esc 退出元素检视。
	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("打开「更多」以开启检视失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserInspect()); err != nil {
		t.Fatalf("点击「更多」菜单内元素检视失败：%v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserInspectActive()) {
		t.Fatalf("应进入元素检视态，texts=%q", tt.Texts())
	}
	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("检视态下打开「更多」失败：%v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("「更多」浮层应已展开，texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("首次按 Esc 应关闭「更多」浮层，texts=%q", tt.Texts())
	}
	if !tt.HasText(mZH.BrowserInspectActive()) {
		t.Fatalf("首次按 Esc 关闭「更多」浮层时不应误退元素检视态，texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(mZH.BrowserInspectActive()) {
		t.Fatalf("第二次按 Esc 应退出元素检视态，texts=%q", tt.Texts())
	}

	// 3. 展开「更多」期间进入 Agent 独占锁定态：自动收起「更多」浮层且解锁后不意外复现。
	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("锁定前打开「更多」失败：%v", err)
	}
	tt.Frame()
	h.state.AgentLock = &pluginapi.BrowserAgentLockView{Locked: true, TabID: "tab-1"}
	h.emit(panelTopicUpdated, panelMarshalJSON(h.state))
	tt.Frame()
	if tt.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("进入 Agent 锁定态应立即收起「更多」浮层，texts=%q", tt.Texts())
	}
	h.state.AgentLock = &pluginapi.BrowserAgentLockView{Locked: false}
	h.emit(panelTopicUpdated, panelMarshalJSON(h.state))
	tt.Frame()
	if tt.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("解除 Agent 锁定后「更多」浮层不应自动弹出，texts=%q", tt.Texts())
	}

	// 4. 从「更多」切到视口浮层后按 Esc 关闭视口浮层，且关闭标签后展开态「更多」浮层自动清零。
	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("打开「更多」测试视口 Esc 失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserViewportLabel()); err != nil {
		t.Fatalf("从「更多」切至视口浮层失败：%v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserViewportResponsive()) {
		t.Fatalf("视口浮层应已展开，texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(mZH.BrowserViewportResponsive()) {
		t.Fatalf("按 Esc 应关闭视口浮层，texts=%q", tt.Texts())
	}

	if err := tt.Click(mZH.CommonMore()); err != nil {
		t.Fatalf("关标签前打开「更多」失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserCloseTab()); err != nil {
		t.Fatalf("点击关闭标签页失败：%v", err)
	}
	tt.Frame()
	if tt.HasText(mZH.BrowserDevTools()) {
		t.Fatalf("关闭标签页后「更多」浮层应已收起，texts=%q", tt.Texts())
	}
	assertPanelCleanSignals(t, tt)
}
