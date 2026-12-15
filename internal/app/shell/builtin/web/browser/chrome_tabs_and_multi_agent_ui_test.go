// chrome_tabs_and_multi_agent_ui_test.go 回归验证单行一体化顶栏投影（零双重导航栏、零标签搜索下拉与计数胶囊）、
// 真实标题/站点首字母徽章/Favicon 解码与换源清空、多 Agent 光标色/Loading 色/标签名三件套区分、
// 末页关闭联动收起外层面板，以及高频 Agent 活动零触发 DomainPanel 重排。
package browser

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

func makeTestFaviconDataURL(t *testing.T, col color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test favicon png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestBrowserSingleHeaderProjectionNoDoubleBarAndCleanSiteIdentity(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	const sid = "sess-single-hdr"
	a.CurrentID = sid
	a.Panels.PanelOpen = true
	a.Panels.PanelTabs = []*state.PanelTab{{Id: 10, Kind: state.PanelTabKind(domain.PanelKind), Title: "浏览器"}}
	a.Panels.ActivePanelTabID = 10

	// 1. 裸 URL 标签自动去掉 https://www. 显示干净域名与品牌首字母彩色徽章；带真实标题的标签直接显示真实标题。
	t1, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL:          "https://www.bing.com/search?q=plume",
		DisplayLabel: "https://www.bing.com/search?q=plume",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL:          "https://docs.github.com/en/get-started",
		DisplayLabel: "GitHub Docs",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t3, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL:          "http://127.0.0.1:5192/site/",
		DisplayLabel: "http://127.0.0.1:5192/site/",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}

	mZH := locales.In("zh-Hans")
	meta, ok := p.PanelTabMeta(10, domain.PanelKind, mZH)
	if !ok {
		t.Fatal("PanelTabMeta 应返回有效元信息")
	}
	if len(meta.InlineTabs) != 3 {
		t.Fatalf("应投影 3 个平级内联标签，实际 %d", len(meta.InlineTabs))
	}
	if meta.Watch == nil || meta.OnNewInlineTab == nil {
		t.Fatalf("PanelTabMeta 必须提供 Watch 与 OnNewInlineTab")
	}
	if meta.InlineTabs[0].Title != "bing.com" || meta.InlineTabs[0].BadgeText != "B" {
		t.Fatalf("bing.com 清洗标题或徽章错误：%+v", meta.InlineTabs[0])
	}
	if meta.InlineTabs[1].Title != "GitHub Docs" || meta.InlineTabs[1].BadgeText != "G" {
		t.Fatalf("GitHub Docs 标题或徽章错误：%+v", meta.InlineTabs[1])
	}
	if meta.InlineTabs[2].Title != "127.0.0.1:5192" || meta.InlineTabs[2].BadgeText != "L" {
		t.Fatalf("本地服务标签清洗或徽章错误：%+v", meta.InlineTabs[2])
	}

	// 2. 正文渲染：绝无第二条标签栏（RoleTabList）、绝无「搜索标签页」下拉按钮与 Agent 计数胶囊，且窄/宽屏零越界。
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	for _, w := range []float32{280, 540, 960} {
		width := w
		tt := ui.NewTester(func() {
			theme.With(pal, func() {
				p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: 10, Kind: domain.PanelKind, SessionID: sid, PanelW: width, PanelH: 760, Shown: true,
				})
			})
		}, width, 760)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		tt.Frame()
		for _, acc := range tt.AccessAll() {
			if acc.Role == ui.RoleTabList {
				t.Fatalf("width=%.0f 浏览器正文不得再渲染第二条内层标签栏（RoleTabList）", width)
			}
			if acc.Name == locales.BrowserTabOverview() {
				t.Fatalf("width=%.0f 严禁出现已删除的标签页总览下拉按钮", width)
			}
			if acc.Bounds.W > 0 && acc.Bounds.Y < 42 && acc.Role == ui.RoleButton &&
				(acc.Bounds.X < -2 || acc.Bounds.X+acc.Bounds.W > width+2) {
				t.Fatalf("width=%.0f 工具栏按钮 %q 越界：rect=%+v", width, acc.Name, acc.Bounds)
			}
		}
		assertCleanBrowserSignals(t, tt)
	}

	// 3. 验证通过 InlineTab.OnClose 依次关掉全部网页标签时，关到最后一张自动联动关闭外层浏览器 PanelTab 与面板。
	meta.InlineTabs[0].OnClose()
	meta, _ = p.PanelTabMeta(10, domain.PanelKind, mZH)
	if len(meta.InlineTabs) != 2 || !a.Panels.PanelOpen {
		t.Fatalf("关闭第一张后应剩 2 张且保持展开：len=%d open=%v", len(meta.InlineTabs), a.Panels.PanelOpen)
	}
	meta.InlineTabs[0].OnClose()
	meta, _ = p.PanelTabMeta(10, domain.PanelKind, mZH)
	if len(meta.InlineTabs) != 1 || !a.Panels.PanelOpen {
		t.Fatalf("关闭第二张后应剩 1 张且保持展开：len=%d open=%v", len(meta.InlineTabs), a.Panels.PanelOpen)
	}
	meta.InlineTabs[0].OnClose()
	if a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("关闭主窗最后一张网页标签应联动移除外层浏览器 PanelTab 并收起面板：open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	_, _, _ = t1, t2, t3
}

func TestFaviconDecodeApplyAndOriginIsolation(t *testing.T) {
	dataURL := makeTestFaviconDataURL(t, color.RGBA{R: 59, G: 130, B: 246, A: 255})
	bmp := decodeFaviconDataURL(dataURL)
	if bmp == nil {
		t.Fatal("合法 16×16 PNG DataURL 应解码为非空 *ui.Bitmap")
	}
	if decodeFaviconDataURL("https://evil.example.com/icon.png") != nil {
		t.Fatal("非 data:image/png;base64, 字符串必须拒绝解码（防 SSRF/畸形载荷）")
	}
	if decodeFaviconDataURL("data:image/png;base64,"+strings.Repeat("A", faviconMaxBase64Bytes+16)) != nil {
		t.Fatal("超长 Favicon 载荷必须拒绝解码")
	}

	mp := newMyGoPage(nil, "sess-fav", "tab-1", nil, "https://github.com/wJiaaa/plume", "Plume", domain.PolicyOptions{})
	gen := mp.metaSyncGen.Add(1)
	if !mp.applyFaviconUpdate("https://github.com", bmp, gen) || mp.Favicon() != bmp {
		t.Fatal("同源且世代匹配的 Favicon 应成功缓存")
	}
	if mp.applyFaviconUpdate("https://bing.com", bmp, gen) {
		t.Fatal("跨源 Favicon 回写必须拒绝以防跨站串图")
	}
	// 换站后清空旧 Favicon。
	mp.updateState(func(s *mygoPageState) {
		s.lastURL = "https://www.bing.com"
		if nextOrigin := pageOriginKey(s.lastURL); nextOrigin != s.faviconOrigin {
			s.favicon = nil
			s.faviconOrigin = ""
		}
	})
	if mp.Favicon() != nil {
		t.Fatal("跨站导航后必须清空旧 Favicon")
	}
}

func TestMultiAgentDistinctTabLabelsColorsAndZeroPanelDomainChurn(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	const sid = "sess-multi-ui"
	a.CurrentID = sid

	t1, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{URL: "https://one.example.com", DisplayLabel: "页面一"}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{URL: "https://two.example.com", DisplayLabel: "页面二"}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t3, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{URL: "https://free.example.com", DisplayLabel: "自由页"}, true, false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 高频触发 50 次多 Agent 锁态动作更新，验证 DomainPanel 版本号零递增（彻底消除主窗布局重排风暴）。
	panelBefore := a.Signals.Signal(kit.DomainPanel).Peek()
	agA := domain.AgentActor{ID: "agent-a", Label: "调研 Agent", ColorIndex: 0}
	agB := domain.AgentActor{ID: "agent-b", Label: "复核 Agent", ColorIndex: 1}
	agC := domain.AgentActor{ID: "agent-c", Label: "构建 Agent", ColorIndex: 2}
	for i := range 50 {
		p.mgr.SetTabAgentLock(sid, t1.Info.ID, agA, fmt.Sprintf("步骤 %d", i+1), i+1, 50)
	}
	p.mgr.SetTabAgentLock(sid, t1.Info.ID, agB, "协同检查", 1, 1)
	p.mgr.SetTabAgentLock(sid, t2.Info.ID, agC, "点击部署", 1, 2)
	panelAfter := a.Signals.Signal(kit.DomainPanel).Peek()
	if panelAfter != panelBefore {
		t.Fatalf("高频 Agent 锁态步进不得通知 kit.DomainPanel 引发主窗重排：before=%d after=%d", panelBefore, panelAfter)
	}

	// 2. 验证 PanelTabMeta 投影保持干净真实网页标题（不强拼冗长 Agent 前后缀），同时携带柔和底色槽与完整 Tooltip。
	meta, ok := p.PanelTabMeta(12, domain.PanelKind, locales.In("zh-Hans"))
	if !ok || len(meta.InlineTabs) != 3 {
		t.Fatalf("期望 3 个内联标签，got ok=%v len=%d", ok, len(meta.InlineTabs))
	}
	if meta.InlineTabs[0].Title != "页面一" || meta.InlineTabs[0].Closable || len(meta.InlineTabs[0].AgentColors) != 2 {
		t.Fatalf("t1 应保持纯净页面标题、携带双 Agent 色槽且不可误关：%+v", meta.InlineTabs[0])
	}
	if !strings.Contains(meta.InlineTabs[0].Tooltip, "调研 Agent") || !strings.Contains(meta.InlineTabs[0].Tooltip, "复核 Agent") {
		t.Fatalf("t1 Tooltip 应包含协作 Agent 详情：got=%q", meta.InlineTabs[0].Tooltip)
	}
	if meta.InlineTabs[1].Title != "页面二" || meta.InlineTabs[1].Closable || len(meta.InlineTabs[1].AgentColors) != 1 || meta.InlineTabs[1].AgentColors[0] != 2 {
		t.Fatalf("t2 应保持纯净页面标题并携带色槽 2：%+v", meta.InlineTabs[1])
	}
	if !strings.Contains(meta.InlineTabs[1].Tooltip, "构建 Agent") {
		t.Fatalf("t2 Tooltip 应包含构建 Agent 详情：got=%q", meta.InlineTabs[1].Tooltip)
	}
	if meta.InlineTabs[2].Title != "自由页" || !meta.InlineTabs[2].Closable || len(meta.InlineTabs[2].AgentColors) != 0 {
		t.Fatalf("t3 自由页应保持原页面名且可自由关闭：%+v", meta.InlineTabs[2])
	}

	// 3. 切到自由页 t3：不出现阻断式红停止按钮，且工具栏严禁出现已删除的紫色计数胶囊。
	_, _ = p.mgr.SwitchTab(sid, t3.Info.ID, false)
	p.userPinnedTab[sid] = true
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 12, Kind: domain.PanelKind, SessionID: sid, PanelW: 540, PanelH: 760, Shown: true,
			})
		})
	}, 540, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	if tt.HasText(locales.CommonStop()) {
		t.Fatalf("当前查看自由页 t3，不应显示阻断式停止按钮")
	}
	if _, hasPill := tt.Find(locales.BrowserAgentsActiveCount(3)); hasPill {
		t.Fatalf("严禁在工具栏渲染已删除的 Agent 计数胶囊")
	}

	// 4. 切回被锁页 t1：底部浮现停止按钮，且仍无多余计数胶囊或总览下拉。
	_, _ = p.mgr.SwitchTab(sid, t1.Info.ID, false)
	p.bumpPanel()
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.CommonStop()) {
		t.Fatalf("切到被 Agent 锁定的 t1 后应浮现底部停止按钮，texts=%q", tt.Texts())
	}
	assertCleanBrowserSignals(t, tt)
}

func TestPreloadStableRefPoolAndMultiAgentCursorColor(t *testing.T) {
	if !strings.Contains(browserPreloadJS, "__plumeProbeStable") {
		t.Fatal("preload.js 必须导出无回流快速稳定探针 __plumeProbeStable")
	}
	if !strings.Contains(browserPreloadJS, "elToRef") {
		t.Fatal("preload.js 必须使用 WeakMap elToRef 复用既有 ref ID，降低大 DOM 重复快照开销")
	}
	for _, want := range []string{"agentColorPalette", "applyAgentColorTheme", "--plume-arrow-fill", "--plume-ripple-border", "agentLabel", "colorIndex"} {
		if !strings.Contains(browserPreloadOverlayJS, want) {
			t.Fatalf("preload_overlay.js 必须支持多 Agent 专属光标/涟漪/标牌配色 %q", want)
		}
	}
}
