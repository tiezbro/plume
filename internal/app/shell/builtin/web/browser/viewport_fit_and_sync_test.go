// viewport_fit_and_sync_test.go 回归验证 Fit-to-Panel 等比缩放计算（窄面板不裁切不砍高）、
// mygoPage 缩放防抖与加载完成重放、preload 快照视口尺寸上报，以及地址栏非编辑态 URL 自动同步。
package browser

import (
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

func TestComputeViewportFitMathAndNoHeightClipping(t *testing.T) {
	// 1. 窄面板（420×700）展示 desktop 1280×800：满宽铺开、高度自适应不砍死滚动、等比缩放 420/1280。
	fitNarrow := computeViewportFit(domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}, 420, 700)
	wantZoom := 420.0 / 1280.0
	if !fitNarrow.widthFill || fitNarrow.boundedH != 0 || fitNarrow.showFrame || math.Abs(fitNarrow.effectiveZoom-wantZoom) > 1e-6 {
		t.Fatalf("窄面板 desktop Fit-to-Panel 计算错误：got=%+v wantZoom=%.6f", fitNarrow, wantZoom)
	}

	// 2. 极窄面板（240×700）下 effectiveZoom 钳位在 0.25，避免低于 WebKit 可读下限。
	fitTiny := computeViewportFit(domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}, 240, 700)
	if fitTiny.effectiveZoom != viewportZoomMin {
		t.Fatalf("极窄面板缩放应钳位至 %.2f，实际 %.4f", viewportZoomMin, fitTiny.effectiveZoom)
	}

	// 3. 宽面板（1400×900）展示 desktop 1280×800：按 1280 居中、高度 800、缩放回归 1.0 并显示 0.5dp 预览框。
	fitWide := computeViewportFit(domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}, 1400, 900)
	if fitWide.widthFill || fitWide.renderW != 1280 || fitWide.boundedH != 800 || fitWide.effectiveZoom != 1.0 || !fitWide.showFrame {
		t.Fatalf("宽面板 desktop 预览计算错误：%+v", fitWide)
	}

	// 4. 矮宽面板（1400×640）展示 desktop 1280×800：targetH > availH 时 boundedH=0（Grow 填满可滚，不砍底）。
	fitShort := computeViewportFit(domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}, 1400, 640)
	if fitShort.widthFill || fitShort.renderW != 1280 || fitShort.boundedH != 0 {
		t.Fatalf("矮宽面板不得写死高度裁切底部滚动：%+v", fitShort)
	}

	// 5. mobile 390×844 在 520×760 面板中：按 390 居中、高度自适应不砍底、缩放 1.0。
	fitMob := computeViewportFit(domain.ViewportSpec{Preset: domain.ViewportMobile, Zoom: 1.0}, 520, 760)
	if fitMob.widthFill || fitMob.renderW != 390 || fitMob.boundedH != 0 || fitMob.effectiveZoom != 1.0 || !fitMob.showFrame {
		t.Fatalf("mobile 视口预览计算错误：%+v", fitMob)
	}
}

func TestMyGoPageZoomDebounceAndPreloadViewportFields(t *testing.T) {
	mp := newMyGoPage(nil, "s-z", "t-1", nil, "https://example.com", "Ex", domain.PolicyOptions{})
	var applied []float64
	mp.zoomApplyFn = func(z float64) { applied = append(applied, z) }

	desk := domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}
	mp.SyncViewportLayout(desk, 420)
	// 极小抖动（420 -> 421，zoom 差 0.00078 <= 0.005）应被防抖跳过，不引发跨桥调用风暴。
	mp.SyncViewportLayout(desk, 421)
	if len(applied) != 1 {
		t.Fatalf("0.005 阈值内拖拽抖动应被防抖跳过，实际调用次数=%d (%v)", len(applied), applied)
	}
	// 大幅拉宽至 960px 立即更新缩放。
	mp.SyncViewportLayout(desk, 960)
	if len(applied) != 2 || math.Abs(applied[1]-960.0/1280.0) > 1e-6 {
		t.Fatalf("拉宽面板后应更新缩放至 0.75，实际=%v", applied)
	}
	// 跨站导航 OnDidFinishLoad 强制重放当前有效缩放。
	mp.applyEffectiveZoom(true, false)
	if len(applied) != 3 || applied[2] != applied[1] {
		t.Fatalf("force=true 必须重放当前有效缩放：applied=%v", applied)
	}

	if !strings.Contains(browserPreloadJS, "viewportWidth:") || !strings.Contains(browserPreloadJS, "viewportHeight:") {
		t.Fatal("preload.js readPage 快照必须返回 viewportWidth 与 viewportHeight")
	}
	if !strings.Contains(browserPreloadJS, "__plume_browser_scrollbar__") || !strings.Contains(browserPreloadJS, "::-webkit-scrollbar") {
		t.Fatal("preload.js 必须注入 Plume 悬浮细滚动条样式消除 15px 占位白轨")
	}
	if strings.Contains(browserPreloadJS, ":root{scrollbar-width:thin") {
		t.Fatal("preload.js 严禁写入 :root{scrollbar-width:thin，否则 macOS WebKit 18+ 会屏蔽 ::-webkit-scrollbar 并回退 15px 占位灰轨")
	}
	if !strings.Contains(browserPreloadJS, "html,body{scrollbar-width:none !important;}") ||
		!strings.Contains(browserPreloadJS, "html::-webkit-scrollbar,body::-webkit-scrollbar{display:none !important;") {
		t.Fatal("preload.js 必须彻底隐藏根文档原生占宽滚动条")
	}
}

func TestOverlayScrollbarMetricsSingleSourceAndOverlayContract(t *testing.T) {
	lightM := layout.DefaultOverlayScrollbarMetrics(0)
	if lightM.HoldMs != 800 || lightM.RestWidth != 4 || lightM.HoverWidth != 6 ||
		lightM.WakeWidth != 10 || lightM.RightInset != 2 || lightM.MinThumb != 28 {
		t.Fatalf("DefaultOverlayScrollbarMetrics 权威规格异常：%+v", lightM)
	}
	palLight := theme.Compute(false, theme.AccentBlue, 0.6)
	rawLight := encodeScrollChromeJSON(420.0/1280.0, palLight.DarkMix, palLight.InkMuted, palLight.Ink)
	var decoded scrollChromePayload
	if err := json.Unmarshal([]byte(rawLight), &decoded); err != nil {
		t.Fatalf("encodeScrollChromeJSON 解析失败：%v", err)
	}
	if math.Abs(decoded.Scale-0.328) > 0.001 || decoded.HoldMs != 800 || decoded.RestWidth != 4 ||
		decoded.HoverWidth != 6 || decoded.RightInset != 2 || decoded.IsDark {
		t.Fatalf("浅色滚动条同步载荷不匹配：%+v", decoded)
	}

	// 验证 SyncScrollChrome 去重与深浅切换同步更新。
	mp := newMyGoPage(nil, "s-sb", "t-sb", nil, "https://example.com", "Ex", domain.PolicyOptions{})
	mp.SyncViewportLayoutOnUI(domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}, 420)
	palSig := ui.NewSignal(palLight)
	mp.SyncScrollChrome(palSig)
	firstJSON := mp.loadState().scrollChromeJSON
	if firstJSON == "" {
		t.Fatal("SyncScrollChrome 应缓存首帧序列化载荷")
	}
	palDark := theme.Compute(true, theme.AccentBlue, 0.6)
	palSig.Set(palDark)
	mp.SyncScrollChrome(palSig)
	darkJSON := mp.loadState().scrollChromeJSON
	if darkJSON == firstJSON || !strings.Contains(darkJSON, `"isDark":true`) {
		t.Fatalf("切深色主题后 SyncScrollChrome 必须更新载荷：got=%s", darkJSON)
	}

	// 验证 preload_overlay.js 覆层滚动条契约与防 hostEl contain:layout 塌缩回归。
	for _, want := range []string{"setScrollChrome", "scrollOverlayState", "plume-sb-thumb", "plume-sb-v", "plume-sb-h", "setPointerCapture", `"position:fixed;inset:0;pointer-events:none;z-index:2147483647;contain:style;"`} {
		if !strings.Contains(browserPreloadOverlayJS, want) {
			t.Fatalf("preload_overlay.js 缺少 Overlay 滚动条关键契约 %q", want)
		}
	}
	if strings.Contains(browserPreloadOverlayJS, "width:0;height:0;") {
		t.Fatal("preload_overlay.js 严禁将 hostEl 置为 0x0 导致贴边滚动条与锁屏遮罩塌缩")
	}
}

func TestPersistentWebViewStackPreservesOrderAndScaleAcrossSwitch(t *testing.T) {
	// 1. 验证 3 个已加载标签互切时 selectPersistentTabIDs 返回条目与顺序完全不变（ui.For 0 diff、零拔插）。
	tabs3 := []domain.TabInfo{
		{ID: "tab-0", Loaded: true},
		{ID: "tab-1", Loaded: true},
		{ID: "tab-2", Loaded: true},
	}
	allLoaded := func(string) bool { return true }
	e0 := selectPersistentTabIDs(&browserPanelSnap{tabs: tabs3, activeTab: &tabs3[0]}, allLoaded)
	e1 := selectPersistentTabIDs(&browserPanelSnap{tabs: tabs3, activeTab: &tabs3[1]}, allLoaded)
	e2 := selectPersistentTabIDs(&browserPanelSnap{tabs: tabs3, activeTab: &tabs3[2]}, allLoaded)
	if len(e0) != 3 || !slices.Equal(e0, e1) || !slices.Equal(e1, e2) {
		t.Fatalf("切标签前后持久栈条目与顺序必须逐项相等以实现 0 diff 瞬切：e0=%v e1=%v e2=%v", e0, e1, e2)
	}

	// 2. 验证超过上限（10 标签）时稳定裁剪至 maxPersistentWebViews，必保当前激活与 Agent 活跃标签并保持原序。
	tabs10 := make([]domain.TabInfo, 0, 10)
	for i := 0; i < 10; i++ {
		tabs10 = append(tabs10, domain.TabInfo{ID: fmt.Sprintf("tab-%d", i), Loaded: true})
	}
	tabs10[9].ActiveAgents = []domain.AgentLease{{AgentID: "a-1", AgentLabel: "调研代理"}}
	activeTab := tabs10[8]
	capped := selectPersistentTabIDs(&browserPanelSnap{tabs: tabs10, activeTab: &activeTab}, allLoaded)
	if len(capped) != maxPersistentWebViews {
		t.Fatalf("持久栈超出上限应稳定保活 %d 个，实际 %d", maxPersistentWebViews, len(capped))
	}
	if !slices.Contains(capped, "tab-8") || !slices.Contains(capped, "tab-9") {
		t.Fatalf("持久栈裁剪必须优先保留当前激活标签与 Agent 活跃标签：got=%v", capped)
	}
	if capped[len(capped)-2] != "tab-8" || capped[len(capped)-1] != "tab-9" {
		t.Fatalf("持久栈裁剪后必须严格维持原标签顺序以减少重排：got=%v", capped)
	}

	// 3. 验证前后台共享面板宽同步后，缩放始终维持在 420/1280 绝不跳回 1.0。
	desk := domain.ViewportSpec{Preset: domain.ViewportDesktop, Zoom: 1.0}
	for i := 0; i < 3; i++ {
		mp := newMyGoPage(nil, "sess-persist-stack", fmt.Sprintf("tab-%d", i), nil, "https://example.com", "Ex", domain.PolicyOptions{})
		var applied []float64
		mp.zoomApplyFn = func(z float64) { applied = append(applied, z) }
		mp.SyncViewportLayoutOnUI(desk, 420)
		// 模拟切后台/再切回前台期间维持同一面板宽，严禁重复下发或跳回 1.0。
		mp.SyncViewportLayoutOnUI(desk, 420)
		want := 420.0 / 1280.0
		if len(applied) != 1 || math.Abs(mp.loadState().lastAppliedZoom-want) > 1e-6 {
			t.Fatalf("标签 #%d 切页期间缩放发生多余重放或漂移：applied=%v last=%.6f", i, applied, mp.loadState().lastAppliedZoom)
		}
	}
}

func TestMyGoPageScreenshotRetriesAndRejectsZeroBytes(t *testing.T) {
	mp := newMyGoPage(nil, "s-shot", "t-bg", nil, "https://example.com", "Ex", domain.PolicyOptions{})
	// 1. 首次返回 0 字节、重试后返回有效 PNG：自动重试恢复成功。
	calls := 0
	validPNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	mp.captureFn = func() ([]byte, error) {
		calls++
		if calls < 2 {
			return nil, nil
		}
		return validPNG, nil
	}
	res, err := mp.Screenshot(t.Context())
	if err != nil || len(res.PNG) != len(validPNG) || calls != 2 {
		t.Fatalf("后台页首帧 0 字节应自动重试成功：err=%v len=%d calls=%d", err, len(res.PNG), calls)
	}

	// 2. 持续 0 字节严禁静默返回成功，必须显式报错。
	mpEmpty := newMyGoPage(nil, "s-shot", "t-empty", nil, "https://example.com", "Ex", domain.PolicyOptions{})
	mpEmpty.captureFn = func() ([]byte, error) { return nil, nil }
	if _, err := mpEmpty.Screenshot(t.Context()); err == nil || !strings.Contains(err.Error(), "0 bytes") {
		t.Fatalf("持续 0 字节截图必须报错，实际 err=%v", err)
	}
}

func TestOmniboxAutoSyncsOnTabChangeAndNavigationUnlessFocused(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	const sid = "sess-addr-sync"
	a.CurrentID = sid

	t1, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL: "https://www.bing.com/search?q=1", DisplayLabel: "Bing",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 1, Kind: domain.PanelKind, SessionID: sid, PanelW: 520, PanelH: 700, Shown: true,
			})
		})
	}, 520, 700)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 后台新开第二个标签页（未聚焦地址栏）：地址栏草稿必须自动同步为最新 URL，不再滞留 bing.com。
	_, err = p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL: "http://127.0.0.1:19151/dashboard", DisplayLabel: "电力平台",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	p.notifyLocalUI()
	tt.Frame()
	tt.Frame()
	if got := p.addrDraftSig(sid, "").Peek(); got != "http://127.0.0.1:19151/dashboard" {
		t.Fatalf("非编辑态切换/新开标签后地址栏必须自动同步最新 URL，实际 got=%q", got)
	}

	// 2. 用户聚焦地址栏输入草稿期间，后台标签变更不得强行覆盖用户正在输入的文本。
	addrEl := p.addrEls[sid]
	if addrEl == nil || !addrEl.Valid() {
		t.Fatal("addrEl 应已有效挂载")
	}
	addrEl.Focus()
	tt.Frame()
	p.setAddrDraft(sid, "https://user-typing.local")
	tt.Frame()
	_, _ = p.mgr.SwitchTab(sid, t1.Info.ID, false)
	p.notifyLocalUI()
	tt.Frame()
	if got := p.addrDraftSig(sid, "").Peek(); got != "https://user-typing.local" {
		t.Fatalf("用户正在聚焦编辑地址栏时不得覆盖用户输入，实际 got=%q", got)
	}
	assertCleanBrowserSignals(t, tt)
}

func TestViewportPopoverLayoutInteractionAndVisualSnapshot(t *testing.T) {
	// 1. 校验中英文预设标题与分辨率拆分逻辑。
	if got := splitViewportPresetTitle("桌面 1280×800", "1280×800"); got != "桌面" {
		t.Fatalf("中文桌面预设拆分错误：got=%q", got)
	}
	if got := splitViewportPresetTitle("Desktop 1280×800", "1280×800"); got != "Desktop" {
		t.Fatalf("英文桌面预设拆分错误：got=%q", got)
	}
	if got := splitViewportPresetTitle("平板 768×1024", "768×1024"); got != "平板" {
		t.Fatalf("中文平板预设拆分错误：got=%q", got)
	}
	if got := splitViewportPresetTitle("手机 390×844", "390×844"); got != "手机" {
		t.Fatalf("中文手机预设拆分错误：got=%q", got)
	}

	a, p, _ := newTestAppAndPlugin(t)
	const sid = "sess-vp-popover"
	a.CurrentID = sid
	tab, err := p.mgr.PrepareOpenTab(sid, domain.ResolvedTarget{
		URL: "https://example.com/docs", DisplayLabel: "Example Docs",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	tabID := tab.Info.ID
	mZH := locales.In("zh-Hans")
	palLight := theme.Compute(false, theme.AccentBlue, 0.6)
	palLight.Reduced = true
	lightSig := ui.NewSignal(palLight)

	tt := ui.NewTester(func() {
		// 使用窗口级 theme.Bind，确保延迟挂载到顶层 Overlay 的 Popover、MenuItem 与 TextField 全部共享真实主窗主题与 Reduced 状态。
		theme.Bind(lightSig)
		p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
			TabID: 3, Kind: domain.PanelKind, SessionID: sid, PanelW: 480, PanelH: 520, Shown: true,
		})
	}, 480, 520)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	dumpShot := func(curTT *ui.Tester, name string) {
		dir := strings.TrimSpace(os.Getenv("PLUME_VP_SNAPSHOT_DIR"))
		if dir == "" {
			return
		}
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			t.Fatalf("mkdir snapshot dir: %v", mkErr)
		}
		f, crErr := os.Create(filepath.Join(dir, name))
		if crErr != nil {
			t.Fatalf("create snapshot %s: %v", name, crErr)
		}
		defer f.Close()
		if encErr := png.Encode(f, curTT.Image()); encErr != nil {
			t.Fatalf("encode snapshot %s: %v", name, encErr)
		}
	}

	// 2. 点击工具栏「视口与缩放」展开菜单，验证 4 个预设拆分后的纯净标题与右侧分辨率文本均呈现。
	if err := tt.Click(locales.BrowserViewportLabel()); err != nil {
		t.Fatalf("打开视口与缩放下拉菜单失败：%v", err)
	}
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"自适应", "桌面", "1280×800", "平板", "768×1024", "手机", "390×844", "自定义尺寸", "缩放", "100%"} {
		if !tt.HasText(want) {
			t.Fatalf("视口与缩放下拉菜单缺少关键文案 %q，texts=%q", want, tt.Texts())
		}
	}

	readTabVP := func() domain.ViewportSpec {
		info, ok := p.mgr.TabInfoByID(sid, tabID)
		if !ok {
			t.Fatalf("未找到测试标签页 %s", tabID)
		}
		return info.Viewport
	}

	// 3. 交互实测：缩放加号点 2 次到 120%，悬停在「平板」行并导出浅色悬停截图；随后点击 120% 一键重置回 100%。
	if err := tt.Click("+"); err != nil {
		t.Fatalf("点击放大按钮失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click("+"); err != nil {
		t.Fatalf("二次点击放大按钮失败：%v", err)
	}
	tt.Frame()
	if got := readTabVP().Zoom; math.Abs(got-1.2) > 0.01 {
		t.Fatalf("点击两次放大后应为 1.2，实际 %.3f", got)
	}
	if err := tt.Hover("平板"); err != nil {
		t.Fatalf("悬停平板预设行失败：%v", err)
	}
	tt.Frame()
	dumpShot(tt, "01_vp_popover_light_hover_120.png")

	if err := tt.Click(locales.BrowserZoomLabel() + " 100%"); err != nil {
		t.Fatalf("点击缩放百分比重置 100%% 失败：%v", err)
	}
	tt.Frame()
	if got := readTabVP().Zoom; math.Abs(got-1.0) > 0.005 {
		t.Fatalf("点击百分比重置后缩放应回归 1.0，实际 %.3f", got)
	}

	// 4. 交互实测：点击「平板」预设立即切换，再打开菜单切自定义尺寸 1440×900 点击打勾确认。
	if err := tt.Click("平板"); err != nil {
		t.Fatalf("点击平板预设失败：%v", err)
	}
	tt.Frame()
	if got := readTabVP(); got.Preset != domain.ViewportTablet || got.Width != 768 {
		t.Fatalf("点击平板预设后视口未更新：%+v", got)
	}

	if err := tt.Click(locales.BrowserViewportLabel()); err != nil {
		t.Fatalf("重新打开视口菜单失败：%v", err)
	}
	tt.Frame()
	p.vpCustomWSig.Set("1440")
	p.vpCustomHSig.Set("900")
	tt.Frame()
	if err := tt.Click(locales.BrowserViewportApply()); err != nil {
		t.Fatalf("点击自定义尺寸确认键失败：%v", err)
	}
	tt.Frame()
	if got := readTabVP(); got.Preset != domain.ViewportCustom || got.Width != 1440 || got.Height != 900 {
		t.Fatalf("应用自定义尺寸 1440×900 失败：%+v", got)
	}

	// 5. 重新展开菜单查看自定义激活态（浅色），并独立构建深色主题视图核验深色和谐度。
	if err := tt.Click(locales.BrowserViewportLabel()); err != nil {
		t.Fatalf("三度打开视口菜单失败：%v", err)
	}
	tt.Frame()
	tt.Frame()
	dumpShot(tt, "02_vp_popover_light_custom_active.png")
	assertCleanBrowserSignals(t, tt)

	palDark := theme.Compute(true, theme.AccentBlue, 0.6)
	palDark.Reduced = true
	darkSig := ui.NewSignal(palDark)
	p.viewportMenuOpen = false
	darkTT := ui.NewTester(func() {
		theme.Bind(darkSig)
		p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
			TabID: 4, Kind: domain.PanelKind, SessionID: sid, PanelW: 480, PanelH: 520, Shown: true,
		})
	}, 480, 520)
	defer darkTT.Close()
	darkTT.SetLocale("zh-Hans")
	darkTT.Frame()
	darkTT.Frame()
	if err := darkTT.Click(locales.BrowserViewportLabel()); err != nil {
		t.Fatalf("深色主题打开视口菜单失败：%v", err)
	}
	darkTT.Frame()
	darkTT.Frame()
	if err := darkTT.Hover(locales.BrowserViewportApply()); err != nil {
		t.Fatalf("深色主题悬停自定义确认键失败：%v", err)
	}
	darkTT.Frame()
	dumpShot(darkTT, "03_vp_popover_dark_hover_apply.png")
	assertCleanBrowserSignals(t, darkTT)
}
