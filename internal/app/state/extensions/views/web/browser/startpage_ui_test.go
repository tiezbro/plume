// startpage_ui_test.go 1:1 移植 origin/main 内置浏览器起始页全交互与防闪烁无头回归测试，
// 以及新版单顶栏模式、单标签精确锁态、重定向循环熔断横幅、加载错误页与 2dp 加载条的视图回归断言。
package browser

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type spViewHarness struct {
	t      *testing.T
	ctrl   *startPageController
	tester *ui.Tester
	opened []string
	toasts []string
	palSig *ui.Signal[theme.Palette]
}

func newStartPageViewHarness(t *testing.T, dark, reduced bool, w, h float32) *spViewHarness {
	t.Helper()
	pal := theme.Compute(dark, theme.AccentBlue, 0.6)
	pal.Reduced = reduced
	palSig := ui.NewSignal(pal)

	th := &spViewHarness{t: t, palSig: palSig}
	th.ctrl = newStartPageController(&StartPageDeps{
		NotifyToast: func(text string, _ bool) { th.toasts = append(th.toasts, text) },
		PickAndSaveImage: func(_, _ string, onSaved func(string), _ func(string)) {
			if onSaved != nil {
				onSaved("custom_wall.png")
			}
		},
	}, func(raw string) {
		th.opened = append(th.opened, raw)
	})
	// Snapshot/Write 走内置纯内存存储，确保所有 CRUD/排序/背景切换可在纯视图包闭环测试。
	th.ctrl.deps.Snapshot = nil

	th.tester = ui.NewTester(func() {
		theme.Bind(palSig)
		th.ctrl.build(theme.Reader(), ui.Current(), startPageBuildParams{
			PanelKey:   "sp-test",
			InitPanelH: h,
			OnSubmit: func(query string) {
				th.opened = append(th.opened, query)
			},
		})
	}, w, h)
	t.Cleanup(th.tester.Close)
	th.tester.SetLocale("zh-Hans")
	th.tester.Frame()
	th.tester.Frame()
	return th
}

func TestStartPageDefaultThemesWideNarrowAndEngineSwitcher(t *testing.T) {
	m := locales.In("zh-Hans")

	wide := newStartPageViewHarness(t, false, true, 960, 640)
	if wide.tester.HasText(m.BrowserEmptyTitle()) {
		t.Fatalf("起始页不应渲染冗余的「内置浏览器」标题，texts=%q", wide.tester.Texts())
	}
	if !wide.tester.HasText("GitHub") || !wide.tester.HasText("GitLab") {
		t.Fatalf("默认起始页应预置 GitHub 与 GitLab，texts=%q", wide.tester.Texts())
	}
	if got := wide.ctrl.snapshot().SearchEngine; got != "bing" {
		t.Fatalf("默认搜索引擎应为 bing，got=%q", got)
	}
	if gotBg := wide.ctrl.snapshot().Background.Mode; gotBg != spBgModeNone {
		t.Fatalf("默认背景应为纯色无背景模式 none，got=%q", gotBg)
	}
	assertPanelCleanSignals(t, wide.tester)

	dark := newStartPageViewHarness(t, true, true, 640, 720)
	if !dark.tester.HasText("GitHub") || !dark.tester.HasText("GitLab") {
		t.Fatalf("深色起始页应渲染 GitHub 与 GitLab，texts=%q", dark.tester.Texts())
	}
	darkPix := dark.tester.Image().RGBAAt(12, 12)
	if int(darkPix.R)+int(darkPix.G)+int(darkPix.B) > 180 {
		t.Fatalf("深色纯底模式背景像素不得透白：got=(%d,%d,%d)", darkPix.R, darkPix.G, darkPix.B)
	}
	assertPanelCleanSignals(t, dark.tester)

	// 展开引擎切换浮层并校验单行对齐
	if err := wide.tester.Click(m.BrowserStartEngineTitle()); err != nil {
		t.Fatalf("点击引擎切换触发按钮失败：%v", err)
	}
	wide.tester.Frame()
	wide.tester.Frame()
	if !wide.tester.HasText(m.BrowserStartEngineBing()) || !wide.tester.HasText(m.BrowserStartEngineGoogle()) || !wide.tester.HasText(m.BrowserStartEngineAdd()) {
		t.Fatalf("搜索引擎浮层应显示 Bing、Google 与「添加」，texts=%q", wide.tester.Texts())
	}
	bingRect, _ := wide.tester.Find(m.BrowserStartEngineBing())
	addRect, _ := wide.tester.Find(m.BrowserStartEngineAdd())
	if math.Abs(float64(bingRect.Y-addRect.Y)) > 2 {
		t.Fatalf("引擎浮层「添加」项不应异常换行：bing=%+v add=%+v", bingRect, addRect)
	}

	// 切 Google + 新增自定义引擎（校验空错误不重建弹窗）+ 悬停删除回退 bing
	if err := wide.tester.Click(m.BrowserStartEngineGoogle()); err != nil {
		t.Fatalf("点击 Google 切换失败：%v", err)
	}
	wide.tester.Frame()
	if got := wide.ctrl.snapshot().SearchEngine; got != "google" {
		t.Fatalf("点击 Google 后搜索引擎应更新为 google，got=%q", got)
	}
	if err := wide.tester.Click(m.BrowserStartEngineTitle()); err != nil {
		t.Fatalf("再次打开引擎浮层失败：%v", err)
	}
	wide.tester.Frame()
	if err := wide.tester.Click(m.BrowserStartEngineAdd()); err != nil {
		t.Fatalf("点击「添加」搜索引擎失败：%v", err)
	}
	wide.tester.Frame()
	if err := wide.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("触发空校验失败：%v", err)
	}
	wide.tester.Frame()
	if wide.ctrl.engineModalMountCount != 1 {
		t.Fatalf("新增引擎弹窗内校验报错不得重建弹窗，mountCount=%d", wide.ctrl.engineModalMountCount)
	}
	wide.ctrl.engineModal.nameSig.Set("DuckDuckGo")
	wide.ctrl.engineModal.urlSig.Set("https://duckduckgo.com/?q=%s")
	wide.tester.Frame()
	if err := wide.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("点击保存自定义引擎失败：%v", err)
	}
	wide.tester.Frame()
	if len(wide.ctrl.snapshot().CustomSearchEngines) != 1 {
		t.Fatalf("新增自定义搜索引擎未生效：%#v", wide.ctrl.snapshot().CustomSearchEngines)
	}
	if err := wide.tester.Click(m.BrowserStartEngineTitle()); err != nil {
		t.Fatalf("展开引擎浮层准备删除失败：%v", err)
	}
	wide.tester.Frame()
	engRect, ok := wide.tester.Find("DuckDuckGo")
	if !ok {
		t.Fatalf("引擎浮层未显示新增的 DuckDuckGo")
	}
	wide.tester.MoveTo(ui.Point{X: engRect.X + engRect.W/2, Y: engRect.Y + engRect.H/2})
	wide.tester.Frame()
	if err := wide.tester.Click(m.BrowserStartEngineRemoveTip()); err != nil {
		t.Fatalf("点击删除自定义搜索引擎按钮失败：%v", err)
	}
	wide.tester.Frame()
	if len(wide.ctrl.snapshot().CustomSearchEngines) != 0 || wide.ctrl.snapshot().SearchEngine != "bing" {
		t.Fatalf("删除自定义引擎后应清空并回退 bing，got=%#v engine=%q", wide.ctrl.snapshot().CustomSearchEngines, wide.ctrl.snapshot().SearchEngine)
	}
	assertPanelCleanSignals(t, wide.tester)
}

func TestStartPageNoFlickerContextMenuCRUDLongPressAndBgPopover(t *testing.T) {
	th := newStartPageViewHarness(t, false, false, 640, 720)
	m := locales.In("zh-Hans")

	// 1. 右键空白处 -> 添加应用 -> 切换模式与颜色 0 重建
	th.tester.RightClickAt(ui.Point{X: 36, Y: 48})
	th.tester.Frame()
	if err := th.tester.ChooseMenuItem(m.BrowserStartMenuAddApp()); err != nil {
		t.Fatalf("点击空白右键「添加应用」失败：%v (menu=%q)", err, th.tester.Menu())
	}
	th.tester.Frame()
	th.ctrl.appModal.urlSig.Set("https://linear.app")
	th.ctrl.appModal.nameSig.Set("Linear")
	th.tester.Frame()
	for _, label := range []string{m.BrowserStartAppIconText(), "violet", "emerald", m.BrowserStartAppIconUpload(), m.BrowserStartAppIconText()} {
		if err := th.tester.Click(label); err != nil {
			t.Fatalf("弹窗内点击 %q 失败：%v", label, err)
		}
		th.tester.Frame()
	}
	if th.ctrl.appModalMountCount != 1 {
		t.Fatalf("添加应用弹窗连续切换模式与颜色不得重建，mountCount=%d", th.ctrl.appModalMountCount)
	}
	if err := th.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("保存新增应用失败：%v", err)
	}
	th.tester.Frame()
	if !th.tester.HasText("Linear") {
		t.Fatalf("网格应立即显示新增的 Linear 应用，texts=%q", th.tester.Texts())
	}

	// 1.5 右键应用图标应命中应用专属原生右键菜单（而非空白背景菜单），并可打开编辑弹窗。
	if err := th.tester.RightClick("Linear"); err != nil {
		t.Fatalf("右键 Linear 应用图标失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.ChooseMenuItem(m.BrowserStartMenuEditApp()); err != nil {
		t.Fatalf("点击应用右键菜单「编辑应用」失败：%v (menu=%q)", err, th.tester.Menu())
	}
	th.tester.Frame()
	if !th.ctrl.appModalOpenSig.Peek() || th.ctrl.appModal.nameSig.Peek() != "Linear" {
		t.Fatalf("编辑应用弹窗状态异常：open=%v name=%q", th.ctrl.appModalOpenSig.Peek(), th.ctrl.appModal.nameSig.Peek())
	}
	th.tester.Key(0, ui.KeyEscape)
	th.tester.Frame()

	// 2. 长按进入编辑模式 -> 拖拽重排 -> 二次确认删除 -> Esc 退出
	ghRect, ok := th.tester.Find("GitHub")
	if !ok {
		t.Fatalf("未找到 GitHub")
	}
	glRect, ok := th.tester.Find("GitLab")
	if !ok {
		t.Fatalf("未找到 GitLab")
	}
	ghPt := ui.Point{X: ghRect.X + ghRect.W/2, Y: ghRect.Y + ghRect.H/2}
	glPt := ui.Point{X: glRect.X + glRect.W/2, Y: glRect.Y + glRect.H/2}
	th.tester.PressButton(ghPt, 0, 1)
	th.tester.Advance(450 * time.Millisecond)
	th.tester.Frame()
	th.tester.ReleaseButton(ghPt, 0)
	th.tester.Frame()
	if !th.ctrl.editMode() {
		t.Fatal("长按应用图标后应进入 iOS 编辑模式")
	}
	th.tester.PressButton(ghPt, 0, 1)
	th.tester.Frame()
	th.tester.MoveTo(ui.Point{X: (ghPt.X + glPt.X) / 2, Y: ghPt.Y})
	th.tester.Frame()
	th.tester.MoveTo(glPt)
	th.tester.Frame()
	th.tester.ReleaseButton(glPt, 0)
	th.tester.Frame()
	if apps := th.ctrl.snapshot().Apps; len(apps) < 2 || apps[0].ID != "preset-gitlab" {
		t.Fatalf("拖拽后 GitLab 应排在首位，got=%#v", apps)
	}
	delLabel := m.BrowserStartMenuDeleteApp() + " Linear"
	if err := th.tester.Click(delLabel); err != nil {
		t.Fatalf("点击 Linear 删除角标失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.Click(m.CommonDelete()); err != nil {
		t.Fatalf("点击确认删除失败：%v", err)
	}
	th.tester.Frame()
	if th.tester.HasText("Linear") {
		t.Fatalf("确认删除后 Linear 应已移除")
	}
	th.tester.Key(0, ui.KeyEscape)
	th.tester.Frame()
	if th.ctrl.editMode() {
		t.Fatal("按 Esc 应退出起始页编辑模式")
	}

	// 3. 右下角背景按钮 -> 连续 5 次切换背景/虚化 mountCount 恒为 1 -> 上传自定义 -> 重置 -> Esc 关闭
	if err := th.tester.Click(m.BrowserStartBgTitle()); err != nil {
		t.Fatalf("点击背景按钮失败：%v", err)
	}
	th.tester.Frame()
	th.tester.Frame()
	for _, lbl := range []string{m.BrowserStartBgMist(), m.BrowserStartBgAurora(), m.BrowserStartBgDawn(), m.BrowserStartBgForest(), m.BrowserStartBgBlurToggle()} {
		if err := th.tester.Click(lbl); err != nil {
			t.Fatalf("点击背景选项 %q 失败：%v", lbl, err)
		}
		th.tester.Frame()
	}
	if th.ctrl.bgPanelMountCount != 1 {
		t.Fatalf("连续 5 次换背景/虚化后背景浮层发生了重建，mountCount=%d", th.ctrl.bgPanelMountCount)
	}
	if err := th.tester.Click(m.BrowserStartBgUpload()); err != nil {
		t.Fatalf("点击上传背景失败：%v", err)
	}
	th.tester.Frame()
	if bg := th.ctrl.snapshot().Background; bg.Mode != spBgModeCustom || bg.CustomFile != "custom_wall.png" {
		t.Fatalf("上传自定义背景未生效：%#v", bg)
	}
	if err := th.tester.Click(m.BrowserStartBgReset()); err != nil {
		t.Fatalf("点击恢复默认失败：%v", err)
	}
	th.tester.Frame()
	if bg := th.ctrl.snapshot().Background; bg.Mode != spBgModeNone || bg.Blur {
		t.Fatalf("恢复默认背景未回到纯色无背景：%#v", bg)
	}
	th.tester.Key(0, ui.KeyEscape)
	th.tester.Frame()
	if th.ctrl.bgPanelOpenSig.Peek() {
		t.Fatal("按 Esc 应关闭背景浮层")
	}
	assertPanelCleanSignals(t, th.tester)
}

func TestBrowserPanelInlineHeaderModePerTabLockLoadErrorAndLoopBanner(t *testing.T) {
	mZH := locales.In("zh-Hans")
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-free",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-agent", URL: "https://agent.example.com", Title: "Agent Page", Loaded: true, ActiveAgents: []pluginapi.BrowserAgentLeaseView{{AgentID: "ag-1", Phase: "acting"}}},
			{ID: "tab-free", URL: "https://free.example.com", Title: "Free Page", ActiveForUser: true, Loaded: true},
		},
		AgentLock: &pluginapi.BrowserAgentLockView{Locked: true, Phase: "acting", TabID: "tab-agent", AgentID: "ag-1", ActiveCount: 2},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-multi", "main", 1, false, nil, nil)
	deps.InlineHeaderTabs = true
	loopBlocked := true
	loadErr := ""
	deps.TabErrorState = func(tabID string) (string, string, bool) {
		if tabID == "tab-free" {
			return loadErr, "https://free.example.com", loopBlocked
		}
		return "", "", false
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 680, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. InlineHeaderTabs=true 时严禁重复渲染旧内层标签条
	if tt.HasText("Agent Page") || tt.HasText("Free Page") {
		t.Fatalf("单顶栏模式下面板内部不应重复渲染旧标签条，texts=%v", tt.Texts())
	}
	// 2. 查看自由标签 tab-free 时，虽 tab-agent 被锁，但当前自由标签不应出现停止接管胶囊
	if tt.HasText(mZH.CommonStop()) {
		t.Fatalf("查看自由标签时不应误锁并展示停止接管胶囊，texts=%v", tt.Texts())
	}
	// 3. 重定向循环熔断提示条显示且重试按钮正常触发 reload
	if !tt.HasText(mZH.BrowserRedirectLoopNotice()) {
		t.Fatalf("熔断态应展示重定向循环提示条，texts=%v", tt.Texts())
	}
	if err := tt.Click(mZH.BrowserRedirectLoopRetry()); err != nil {
		t.Fatalf("点击重定向熔断重试失败：%v", err)
	}
	tt.Frame()
	if req, ok := h.lastNavigateReq("reload"); !ok || req.ResourceID != "tab-free" {
		t.Fatalf("点击熔断重试应发送 reload(tab-free)，got=%+v ok=%v", req, ok)
	}

	// 4. 加载错误覆层展示详情并支持重新加载
	loopBlocked = false
	loadErr = "ERR_NAME_NOT_RESOLVED"
	h.emit(panelTopicUpdated, panelMarshalJSON(h.state))
	tt.Frame()
	if !tt.HasText(mZH.BrowserLoadErrorTitle()) || !strings.Contains(strings.Join(tt.Texts(), " "), "ERR_NAME_NOT_RESOLVED") {
		t.Fatalf("加载失败态应展示加载错误页与错误详情，texts=%v", tt.Texts())
	}
	assertPanelCleanSignals(t, tt)
}
