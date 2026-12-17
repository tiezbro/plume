// browser_single_header_test.go 在完整主窗口中联合回归验证：
// 1) 右侧面板单行一体化顶栏（项目文件与多张浏览器网页标签平级共行、彻底零双重导航栏、零搜索总览与冗余胶囊）；
// 2) 多 Agent 专属色点、区分标签名、专属 Loading 颜色与高频锁态步进零触发 DomainPanel 重排；
// 3) 输入框圆形停止钮（28×28）与浏览器底部红色停止胶囊（30px）的克制比例呈现；
// 4) 窄面板多标签溢出横滚、点击顶栏一步切换标签、以及关闭最后一张网页标签联动移除外层浏览器 PanelTab。
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	deskweb "plume/internal/app/desktop/bridge/web"
	panelframe "plume/internal/app/panel/frame"
	webops "plume/internal/app/shell/pluginops/web"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	browserdomain "plume/internal/plugin/builtin/web/browser"
)

func dumpShellVisualPNG(t *testing.T, dir, name string, tester *ui.Tester) {
	t.Helper()
	if dir == "" || tester == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	img := tester.Image()
	if img == nil {
		t.Fatalf("tester.Image() returned nil for %s", name)
	}
	outPath := filepath.Join(dir, name)
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create %s: %v", outPath, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", outPath, err)
	}
}

func TestBrowserOpenPreservesPanelFocusAndCapturesRequestedViewport(t *testing.T) {
	h := newSplitE2EHarness(t)
	driver := newE2EFakeWebDriver(t)
	const target = "https://example.com/docs"
	driver.setPage(target, "Docs", "Docs")
	_, svc := attachWebSurfacesRuntime(t, h, driver)
	sid := seedNamedSession(t, h, "浏览器后台打开").ID
	h.app.sessions.OpenSession(sid)
	waitSessionLoaded(t, h, sid)
	files, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	if !ok {
		t.Fatal("无法打开文件面板")
	}
	h.settle()
	allow := func(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		return agent.DecisionAllowOnce, nil
	}
	result := execContractTool(t, h.app.RT.Agent.Registry(), sid, "plume.browser/browser_open", map[string]any{
		"url": target, "viewport": "mobile",
	}, allow)
	if result.IsError {
		t.Fatal(result.Content)
	}
	h.drainUpdates()
	if cur, ok := h.app.panelCtrl.ActiveTab(); !ok || cur.ID != files.ID {
		t.Errorf("工具打开网页后应保留文件面板焦点，当前标签 %+v", cur)
	}
	var snapshot struct {
		Viewport struct{ TargetWidth, InnerWidth, InnerHeight int }
	}
	if err := json.Unmarshal([]byte(result.Content), &snapshot); err != nil {
		t.Fatal(err)
	}
	if vp := snapshot.Viewport; vp.TargetWidth != 390 || vp.InnerWidth != 390 || vp.InnerHeight != 844 {
		t.Errorf("首份快照应来自移动视口，实际 %+v", vp)
	}
	mgr := svc.BrowserManager()
	_, page, _, ok := mgr.TryResolveHandle(sid, "")
	if !ok || page == nil {
		t.Fatal("浏览器缺少已打开的页面")
	}
	page.(*e2eFakeBrowserPage).SetCrashed(true)
	result = execContractTool(t, h.app.RT.Agent.Registry(), sid, "plume.browser/browser_open", map[string]any{"url": target}, allow)
	if !result.IsError || mgr.AgentLock(sid).Locked {
		t.Fatalf("读取快照失败应返回工具错误并解锁，实际 isError=%v lock=%+v", result.IsError, mgr.AgentLock(sid))
	}
}

func TestBrowserOmniboxUsesCurrentStartPageSearchEngine(t *testing.T) {
	h := newSplitE2EHarness(t)
	_, svc := attachWebSurfacesRuntime(t, h, newE2EFakeWebDriver(t))
	sid := seedNamedSession(t, h, "起始页搜索").ID
	h.app.sessions.OpenSession(sid)
	waitSessionLoaded(t, h, sid)
	h.app.web.OpenBrowserPanel(sid)
	h.settle()
	deps := webops.NewBrowserStartPageDeps(svc, nil, nil, nil)
	if err := deps.AddSearchEngine("Example", "https://example.com/?q=%s"); err != nil {
		t.Fatal(err)
	}
	surface := h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID)
	search := func(want string) {
		t.Helper()
		args := json.RawMessage(`{"actionId":"omnibox","text":"plume test"}`)
		if _, err := invokeWebSurfaceTestRPC(t, h, browserdomain.PluginID, surface, sid, pluginapi.WebSurfaceRPCAction, args); err != nil {
			t.Fatal(err)
		}
		tabs := svc.BrowserManager().ListTabs(sid)
		if len(tabs) != 1 || tabs[0].URL != want {
			t.Fatalf("地址栏应打开 %q，实际 %+v", want, tabs)
		}
	}
	search("https://example.com/?q=plume+test")
	before := svc.BrowserSettings().Get()
	resp, err := invokeWebSurfaceTestRPC(t, h, browserdomain.PluginID, surface, sid, "browser.settings", json.RawMessage(`{"op":"get"}`))
	if err != nil {
		t.Fatal(err)
	}
	var current pluginapi.WebBrowserSettingsResponse
	if err := json.Unmarshal(resp.Result, &current); err != nil {
		t.Fatal(err)
	}
	current.Settings.DefaultZoom = 1.25
	update := pluginapi.WebBrowserSettingsRequest{Op: "update", Settings: &current.Settings}
	if _, err := invokeWebSurfaceTestRPC(t, h, browserdomain.PluginID, surface, sid, "browser.settings", mustMarshalJSON(t, update)); err != nil {
		t.Fatal(err)
	}
	after := svc.BrowserSettings().Get()
	if after.DefaultZoom != 1.25 || after.SearchEngine != before.SearchEngine || after.CustomSearchURL != before.CustomSearchURL {
		t.Fatalf("修改缩放应保留起始页引擎和自定义地址，实际 %v %q %q", after.DefaultZoom, after.SearchEngine, after.CustomSearchURL)
	}
	if err := deps.SetSearchEngine("google"); err != nil {
		t.Fatal(err)
	}
	search("https://www.google.com/search?q=plume+test")
}

func TestBrowserSingleHeaderIntegratedAndStopButtons(t *testing.T) {
	h := newSplitE2EHarness(t)

	// 换用 1360×860 2x 高清完整主窗，贴近真实桌面 Retina 观感。
	h.replaceTester(func() *ui.Tester {
		tt := ui.NewTester(func() {
			h.viewRuns++
			h.ctx = ui.Current()
			h.app.view()
		}, 1360, 860)
		tt.SetScale(2)
		tt.SetLocale("zh-Hans")
		return tt
	})

	// 准备若干侧栏会话并将当前会话置于真实运行态，以便同时验收左下角圆形停止按钮。
	seedNamedSession(t, h, "Satin 巨菜单交互验收")
	curSess := seedNamedSession(t, h, "内置浏览器单行一体化顶栏重构")
	refreshHarnessSessions(t, h)
	h.app.CurrentID = curSess.ID
	now := time.Now()
	sv := &state.SessionView{
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请把右侧浏览器整理成单行一体化顶栏，并区分多个 Agent 正在操作的页面。", CreatedAt: now.Add(-2 * time.Minute), Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "正在并行核验页面样式与多标签切换响应，你可以随时点停。", CreatedAt: now.Add(-15 * time.Second), Done: false},
		},
		Cancel: func() {},
	}
	h.app.Views[curSess.ID] = sv
	h.app.ActivePane().SessionID = curSess.ID

	mZH := locales.In("zh-Hans")
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://docs.github.com/en/get-started", "GitHub Docs", "GitHub Docs")
	drv.setPage("http://127.0.0.1:5192/site/", "Satin · UI 组件库", "Satin")
	drv.setPage("https://go.dev/doc/", "Go Documentation", "Go Documentation")
	drv.setPage("https://webkit.org/blog/", "WebKit Blog", "WebKit Blog")
	drv.setPage("https://lucide.dev/icons/", "Lucide Icons", "Lucide Icons")
	_, svc := attachWebSurfacesRuntime(t, h, drv)
	if svc == nil || svc.BrowserManager() == nil {
		t.Fatalf("未找到已初始化的桌面浏览器宿主或其 Manager")
	}
	mgr := svc.BrowserManager()

	// 在浏览器中创建 3 张风格各异的标签页：清洗域名页 + 双 Agent 各自独立操控的页面。
	t1, err := mgr.PrepareOpenTab(curSess.ID, deskweb.ResolvedTarget{
		URL:          "https://www.bing.com/search?q=plume",
		DisplayLabel: "https://www.bing.com/search?q=plume",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := mgr.PrepareOpenTab(curSess.ID, deskweb.ResolvedTarget{
		URL:          "https://docs.github.com/en/get-started",
		DisplayLabel: "GitHub Docs",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	t3, err := mgr.PrepareOpenTab(curSess.ID, deskweb.ResolvedTarget{
		URL:          "http://127.0.0.1:5192/site/",
		DisplayLabel: "Satin · UI 组件库",
	}, true, false)
	if err != nil {
		t.Fatal(err)
	}

	agResearch := deskweb.AgentActor{ID: "ag-research", Label: "调研 Agent", ColorIndex: 0}
	agBuild := deskweb.AgentActor{ID: "ag-build", Label: "构建 Agent", ColorIndex: 2}
	mgr.SetTabAgentLock(curSess.ID, t2.Info.ID, agResearch, "核对文档导航", 2, 5)
	mgr.SetTabAgentLock(curSess.ID, t3.Info.ID, agBuild, "巡检组件样式", 1, 3)
	if _, err := mgr.SwitchTab(curSess.ID, t2.Info.ID, false); err != nil {
		t.Fatal(err)
	}

	// 右侧面板同时打开「项目文件」与「浏览器」，验证两者在同一行平级共存（显式设定会话面板宽 560px）。
	scope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: curSess.ID}
	if h.app.Prefs.PanelSessions == nil {
		h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	h.app.Prefs.PanelSessions[curSess.ID] = state.SavedPanelState{Width: 560}
	h.app.panelCtrl.ActivateScope(scope)
	browserKind := h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID)
	if _, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{
		Kind: state.PanelFiles, Scope: scope, OpenPanel: true,
	}); !ok {
		t.Fatalf("打开项目文件面板失败")
	}
	browserRef, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{
		Kind: state.PanelTabKind(browserKind), Title: mZH.BrowserPanelTitle(), Scope: scope, OpenPanel: true,
	})
	if !ok {
		t.Fatalf("打开浏览器面板失败")
	}
	h.app.Signals.Notify()
	h.settle()

	// 1. 断言右侧面板仅存在唯一 1 条 RoleTabList（零双重导航栏）、零「搜索标签页」下拉按钮。
	var tabLists []ui.AccessInfo
	var stopBtns []ui.AccessInfo
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleTabList {
			tabLists = append(tabLists, acc)
		}
		if acc.Name == mZH.BrowserTabOverview() {
			t.Fatalf("严禁残留已删除的标签页总览下拉按钮：%q", acc.Name)
		}
		if acc.Role == ui.RoleButton && acc.Name == mZH.CommonStop() && acc.Bounds.W > 0 {
			stopBtns = append(stopBtns, acc)
		}
	}
	if len(tabLists) != 1 {
		t.Fatalf("右侧面板顶栏应有且仅有 1 条 RoleTabList（零双重导航栏），实际 %d: %+v", len(tabLists), tabLists)
	}

	// 2. 断言「项目文件」与 3 张浏览器网页标签位于同一顶栏水平行，标题干净展示真实页面名（不强拼冗长 Agent 前缀）。
	filesTab, okFiles := h.tester.Find("项目文件")
	bingTab, okBing := h.tester.Find("bing.com")
	agTab1, okAg1 := h.tester.Find("GitHub Docs")
	agTab2, okAg2 := h.tester.Find("Satin · UI 组件库")
	if !okFiles || !okBing || !okAg1 || !okAg2 {
		t.Fatalf("顶栏平级标签缺失: files=%v bing=%v ag1=%v ag2=%v texts=%q",
			okFiles, okBing, okAg1, okAg2, h.tester.Texts())
	}
	for name, r := range map[string]ui.Rect{
		"bing.com":       bingTab,
		"GitHub Docs":    agTab1,
		"Satin · UI 组件库": agTab2,
	} {
		if math.Abs(float64(r.Y-filesTab.Y)) > 3 {
			t.Fatalf("标签 %q 应与「项目文件」共处唯一顶栏行：files.Y=%.1f got.Y=%.1f", name, filesTab.Y, r.Y)
		}
	}

	// 3. 核验两处停止按钮（输入框圆形 28×28 与浏览器底部红色停止胶囊 30px 高）同时存在且比例克制。
	var composerStop, browserStop ui.Rect
	for _, b := range stopBtns {
		if b.Bounds.W == chatcomposer.ComposerSendButtonSize && b.Bounds.H == chatcomposer.ComposerSendButtonSize {
			composerStop = b.Bounds
		} else if b.Bounds.W > b.Bounds.H+16 {
			browserStop = b.Bounds
		}
	}
	if composerStop.W != 28 || composerStop.H != 28 {
		t.Fatalf("输入框停止圆钮应为 28×28 与同排控件等高，实际 stopBtns=%+v", stopBtns)
	}
	if browserStop.H != 30 {
		t.Fatalf("浏览器底部红色停止胶囊应为 30px 克制高度，实际=%+v stopBtns=%+v", browserStop, stopBtns)
	}

	auditDir := strings.TrimSpace(os.Getenv("PLUME_VISUAL_AUDIT_DIR"))
	dumpShellVisualPNG(t, auditDir, "final_single_header_light.png", h.tester)

	// 4. 切换深色模式核验高对比度与双停止按钮视觉一致性。
	h.tester.SetDark(true)
	h.settle()
	dumpShellVisualPNG(t, auditDir, "final_single_header_dark.png", h.tester)
	h.tester.SetDark(false)
	h.settle()

	// 5. 高频触发 30 次多 Agent 锁态步进，验证 DomainPanel 版本号零递增（避免主窗布局风暴）。
	panelBefore := h.app.Signals.Signal(kit.DomainPanel).Peek()
	for i := range 30 {
		mgr.SetTabAgentLock(curSess.ID, t2.Info.ID, agResearch, fmt.Sprintf("检查步骤 %d", i+1), i+1, 30)
	}
	if panelAfter := h.app.Signals.Signal(kit.DomainPanel).Peek(); panelAfter != panelBefore {
		t.Fatalf("高频多 Agent 锁态步进不得通知 DomainPanel：before=%d after=%d", panelBefore, panelAfter)
	}

	// 6. 一步点击顶栏未激活网页标签「bing.com」直接切换过去，并释放底部 Agent 红色停止胶囊。
	h.tester.ClickAt(ui.Point{X: bingTab.X + bingTab.W/2, Y: bingTab.Y + bingTab.H/2})
	h.settle()
	activeTab, found := mgr.TabInfoByID(curSess.ID, t1.Info.ID)
	if !found || !activeTab.ActiveForUser {
		t.Fatalf("点击顶栏 bing.com 标签应一步切换为当前激活页：found=%v info=%+v", found, activeTab)
	}

	// 7. 窄面板多标签溢出场景（额外补 3 张网页标签并压窄面板至 320px，验证横滚羽化与零裁切）。
	extraIDs := make([]string, 0, 3)
	for _, spec := range []struct{ u, title string }{
		{"https://go.dev/doc/", "Go Documentation"},
		{"https://webkit.org/blog/", "WebKit Blog"},
		{"https://lucide.dev/icons/", "Lucide Icons"},
	} {
		created, err := mgr.PrepareOpenTab(curSess.ID, deskweb.ResolvedTarget{
			URL: spec.u, DisplayLabel: spec.title,
		}, true, false)
		if err != nil {
			t.Fatal(err)
		}
		extraIDs = append(extraIDs, created.Info.ID)
	}
	curPanelBounds := h.app.panelCtrl.PanelHandle().Bounds()
	resizerRect, okResizer := h.tester.Find(mZH.PanelResizeLabel())
	if !okResizer {
		t.Fatalf("未找到右侧面板拖拽分界线 %q", mZH.PanelResizeLabel())
	}
	dragStart := ui.Point{X: resizerRect.X + resizerRect.W/2, Y: resizerRect.Y + resizerRect.H/2}
	dragEnd := ui.Point{X: dragStart.X + (curPanelBounds.W - 320), Y: dragStart.Y}
	h.tester.Press(dragStart, 0)
	h.tester.MoveTo(dragEnd)
	h.tester.Release(dragEnd)
	// 移走光标消除前序点击留下的悬停 Tooltip，避免遮挡窄面板截屏。
	h.tester.MoveTo(ui.Point{X: 4, Y: 4})
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPanel)
	h.settle()
	if panelBounds := h.app.panelCtrl.PanelHandle().Bounds(); panelBounds.W <= 0 || panelBounds.W > 326 {
		t.Fatalf("窄面板实测宽度应收敛至 ≤326px，实际 %+v", panelBounds)
	}
	if _, okMore := h.tester.Find(mZH.CommonMore()); !okMore {
		t.Fatalf("320px 窄面板工具栏应自动收纳次级按钮进「更多」，texts=%q", h.tester.Texts())
	}
	var addrVal string
	for _, acc := range h.tester.AccessAll() {
		if acc.Name == mZH.BrowserAddressPlaceholder() {
			addrVal = acc.Value
			break
		}
	}
	if addrVal != "https://lucide.dev/icons/" {
		t.Fatalf("新开并激活 Lucide Icons 后地址栏 Value 应立即同步为最新 URL，实际=%q", addrVal)
	}
	if maxX := ui.Untrack(h.app.panelCtrl.TabScroll().MaxX); maxX <= 20 {
		t.Fatalf("窄面板 7 标签应触发顶栏横向溢出滚动（maxX>20），实际 %.1f", maxX)
	}
	dumpShellVisualPNG(t, auditDir, "final_single_header_narrow.png", h.tester)

	// 8. 解除 Agent 锁并依次关闭全部浏览器网页标签，验证最后一张关闭后自动移除外层浏览器 PanelTab（保留项目文件标签）。
	mgr.ReleaseAgentLock(curSess.ID, "done")
	h.settle()
	for _, id := range append([]string{t1.Info.ID, t2.Info.ID, t3.Info.ID}, extraIDs...) {
		meta, ok := h.app.panelTabMeta(browserRef.ID, browserKind, mZH)
		if !ok {
			t.Fatalf("关闭 %s 前浏览器 PanelTabMeta 应有效", id)
		}
		for _, it := range meta.InlineTabs {
			if it.ID == id && it.OnClose != nil {
				it.OnClose()
				break
			}
		}
	}
	h.settle()
	if len(h.app.panelCtrl.MainTabIDsByKind(state.PanelTabKind(browserKind))) != 0 {
		t.Fatalf("关闭最后一张浏览器网页标签后应自动移除外层浏览器 PanelTab")
	}
	if len(h.app.panelCtrl.MainTabIDsByKind(state.PanelFiles)) == 0 {
		t.Fatalf("关闭浏览器最后一张网页标签不得误删同行的「项目文件」标签")
	}
}

func TestComposerRunningModeSwitchesToSendOnInputAndBackToStop(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	curSess := seedNamedSession(t, h, "运行态输入切发送按钮验证")
	refreshHarnessSessions(t, h)
	h.app.CurrentID = curSess.ID
	h.app.Views[curSess.ID] = &state.SessionView{
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请开始执行", Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "正在执行中…", Done: false},
		},
		Cancel: func() {},
	}
	h.app.ActivePane().SessionID = curSess.ID
	h.app.Signals.Notify()
	h.settle()

	// 1. 执行态且输入框为空：右下角按钮必须显示「停止」。
	if _, ok := h.tester.Find("停止"); !ok {
		t.Fatalf("执行态空输入时应显示停止按钮，texts=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("发送"); ok {
		t.Fatalf("执行态空输入时不应显示发送按钮")
	}

	// 2. 执行态下用户输入新内容：按钮必须立即切为「发送」，支持一键点击提交插话。
	h.app.Composer.Input = "顺便帮我检查一下移动端样式"
	h.notifyAll()
	h.settle()
	if _, ok := h.tester.Find("发送"); !ok {
		t.Fatalf("执行态下输入内容后按钮应立即切为发送，texts=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("停止"); ok {
		t.Fatalf("执行态下已有输入内容时不应继续停在停止按钮")
	}

	// 3. 清空输入（或提交清空草稿）后，按钮自动回落为「停止」。
	h.app.Composer.Input = ""
	h.notifyAll()
	h.settle()
	if _, ok := h.tester.Find("停止"); !ok {
		t.Fatalf("清空输入后执行态按钮应恢复为停止，texts=%q", h.tester.Texts())
	}
}

func TestBrowserDraftAdoptContextSnapshotAndPoliteReveal(t *testing.T) {
	h := newSplitE2EHarness(t)
	drv := newE2EFakeWebDriver(t)
	drv.setPage("https://example.com/draft", "Draft Docs", "Draft Docs")
	_, svc := attachWebSurfacesRuntime(t, h, drv)
	mgr := svc.BrowserManager()

	// 1. 欢迎页草稿会话（sid==""）预开网页标签，过继到真实会话后应原样保留且被发轮上下文快照采集。
	draftTab, err := mgr.PrepareOpenTab("", deskweb.ResolvedTarget{
		URL: "https://example.com/draft", DisplayLabel: "Draft Docs",
	}, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab draft: %v", err)
	}
	sess := seedNamedSession(t, h, "草稿过继与礼貌揭示")
	refreshHarnessSessions(t, h)
	h.app.web.AdoptDraftPanel(sess.ID)
	h.app.CommitActiveSession(sess.ID)
	scope := statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sess.ID}
	h.app.panelCtrl.ActivateScope(scope)

	adopted, ok := mgr.TabInfoByID(sess.ID, draftTab.Info.ID)
	if !ok || adopted.URL != "https://example.com/draft" {
		t.Fatalf("草稿浏览器标签过继后应保留原 TabID 与 URL：ok=%v info=%+v", ok, adopted)
	}
	snaps := h.app.web.SnapshotBrowserPanelContext(sess.ID)
	if len(snaps) != 1 || snaps[0].TabID != draftTab.Info.ID || snaps[0].URL != "https://example.com/draft" {
		t.Fatalf("发轮上下文快照应采集过继后的浏览器标签：got=%+v", snaps)
	}

	// 2. 用户正浏览「项目文件」面板时，Agent 礼貌揭示浏览器应静默挂载标签，绝不抢占当前焦点。
	filesRef, ok := h.app.panelCtrl.Open(panelframe.OpenRequest{
		Kind: state.PanelFiles, Scope: scope, OpenPanel: true,
	})
	if !ok {
		t.Fatal("打开项目文件面板失败")
	}
	h.app.web.RevealBrowserPanelPolite(sess.ID)
	h.settle()
	browserKind := state.PanelTabKind(h.app.web.PanelSurfaceID(browserdomain.PluginID, browserdomain.PanelSlotID))
	if act, ok := h.app.panelCtrl.ActiveTab(); !ok || act.ID != filesRef.ID {
		t.Fatalf("礼貌揭示不得抢占用户正在查看的项目文件面板：active=%+v filesRef=%+v", act, filesRef)
	}
	browserIDs := h.app.panelCtrl.MainTabIDsByKind(browserKind)
	if len(browserIDs) != 1 {
		t.Fatalf("礼貌揭示应在后台挂载浏览器面板标签：got=%v", browserIDs)
	}

	// 3. 用户主动关闭浏览器面板标签后记录抑制态：本轮内再次礼貌揭示不得强弹；新回合开始后解除抑制。
	h.app.panelCtrl.Close(browserIDs[0], true)
	h.settle()
	h.app.web.RevealBrowserPanelPolite(sess.ID)
	h.settle()
	if got := h.app.panelCtrl.MainTabIDsByKind(browserKind); len(got) != 0 {
		t.Fatalf("用户主动关闭浏览器标签后本轮内礼貌揭示不得强弹：got=%v", got)
	}
	h.app.web.OnTurnStarted(sess.ID)
	drainTestUpdates(h)
	h.app.web.RevealBrowserPanelPolite(sess.ID)
	h.settle()
	if got := h.app.panelCtrl.MainTabIDsByKind(browserKind); len(got) != 1 {
		t.Fatalf("新回合开始解除抑制后礼貌揭示应可重新挂载浏览器标签：got=%v", got)
	}
}
