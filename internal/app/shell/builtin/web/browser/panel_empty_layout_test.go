// panel_empty_layout_test.go 守护内置浏览器空态与工具栏在窄/宽/矮面板及多书签下的自适应布局：
// 窄面板工具栏收纳次级操作且全员不裁切、宽面板 400 封顶居中且工具栏全展开、矮面板即使含多条书签也不越界裁切。
package browser

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

// renderEmptyStart 无头渲染空态面板并返回空态搜索框 bounds 与 tester 供进一步核验工具栏与书签布局。
func renderEmptyStart(t *testing.T, panelW, panelH float32, bookmarkCount int) (*ui.Tester, ui.Rect) {
	t.Helper()
	_, p, _ := newTestAppAndPlugin(t)
	for i := range bookmarkCount {
		_, _ = p.settings.AddBookmark(fmt.Sprintf("书签项目 %d", i+1), fmt.Sprintf("https://example.com/%d", i+1))
	}
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 1, Kind: domain.PanelKind, SessionID: "sess-empty-layout", PanelW: panelW, PanelH: panelH, Shown: true,
			})
		})
	}, panelW, panelH)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	assertCleanBrowserSignals(t, tester)

	placeholder := locales.BrowserAddressPlaceholder()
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

	// 1. 窄面板（280px）：搜索框与顶部工具栏全部控件均必须落在 [0, 280] 内，次级按钮收纳到「更多」。
	narrowTester, narrow := renderEmptyStart(t, 280, 900, 0)
	if narrow.X < -tol || narrow.X+narrow.W > 280+tol {
		t.Fatalf("窄面板搜索框溢出裁切: rect=%+v panelW=280", narrow)
	}
	moreRect, hasMore := narrowTester.Find(locales.CommonMore())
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
	if _, ok := wideTester.Find(locales.BrowserDevTools()); !ok {
		t.Fatalf("宽面板（1000px）工具栏应展开显示 DevTools 按钮")
	}

	// 3. 矮面板（460×240）叠加 8 条书签：紧凑顶对齐 + 滚动兜底，搜索框与标题不因多书签向上越界裁切。
	shortTester, short := renderEmptyStart(t, 460, 240, 8)
	if short.Y < 72-tol || short.Y+short.H > 240+tol {
		t.Fatalf("矮面板多书签下搜索框越界: rect=%+v panelH=240", short)
	}
	if titleRect, ok := shortTester.Find(locales.BrowserEmptyTitle()); !ok || titleRect.Y < 72-tol {
		t.Fatalf("矮面板多书签下空态标题被顶出视口: ok=%v rect=%+v", ok, titleRect)
	}

	// 4. 窄面板（280px）在已打开标签页下点击「更多」可展开次级操作，并无缝切到视口预设浮层。
	_, p, _ := newTestAppAndPlugin(t)
	if _, err := p.mgr.PrepareOpenTab("sess-narrow-more", domain.ResolvedTarget{URL: "https://example.com"}, true, false); err != nil {
		t.Fatalf("创建测试标签页失败：%v", err)
	}
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	moreTester := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 2, Kind: domain.PanelKind, SessionID: "sess-narrow-more", PanelW: 280, PanelH: 720, Shown: true,
			})
		})
	}, 280, 720)
	moreTester.SetLocale("zh-Hans")
	moreTester.Frame()
	moreTester.Frame()
	if err := moreTester.Click(locales.CommonMore()); err != nil {
		t.Fatalf("点击窄面板「更多」按钮失败：%v", err)
	}
	moreTester.Frame()
	if !moreTester.HasText(locales.BrowserDevTools()) || !moreTester.HasText(locales.BrowserViewportLabel()) {
		t.Fatalf("「更多」菜单应展示收纳的次级操作，texts=%q", moreTester.Texts())
	}
	if err := moreTester.Click(locales.BrowserViewportLabel()); err != nil {
		t.Fatalf("点击「更多」菜单中的视口预设失败：%v", err)
	}
	moreTester.Frame()
	if !p.viewportMenuOpen || p.moreMenuOpen {
		t.Fatalf("从「更多」切到视口预设后状态异常：vp=%v more=%v", p.viewportMenuOpen, p.moreMenuOpen)
	}
	assertCleanBrowserSignals(t, moreTester)
}
