// startpage_ui_test.go 对内置浏览器默认起始页开展全交互与防闪烁无头真渲染回归测试：
// 覆盖宽/窄屏与明/暗主题 Safari 丝绸波浪壁纸、零「内置浏览器」冗余标题、独立空白搜索草稿、
// 换背景/改弹窗 0 重建 0 闪烁与零全局域广播（DomainOverlays/DomainPanel 零递增）、
// 搜索引擎浮层、右键菜单、应用 CRUD、iOS 长按抖动/ReduceMotion 停钟、拖拽重排与删除二次确认。
package browser

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type startPageTestHarness struct {
	t        *testing.T
	dir      string
	store    *domain.SettingsStore
	ctrl     *startPageController
	tester   *ui.Tester
	opened   []string
	toasts   []string
	pickPath string
	palSig   *ui.Signal[theme.Palette]
}

func newStartPageHarness(t *testing.T, dark, reduced bool, w, h float32) *startPageTestHarness {
	t.Helper()
	dir := t.TempDir()
	store := domain.NewSettingsStore(dir)
	pal := theme.Compute(dark, theme.AccentBlue, 0.6)
	pal.Reduced = reduced
	palSig := ui.NewSignal(pal)

	th := &startPageTestHarness{
		t:      t,
		dir:    dir,
		store:  store,
		palSig: palSig,
	}
	th.ctrl = newStartPageController(startPageHost{
		Settings: store,
		LifeCtx:  func() context.Context { return context.Background() },
		OpenInput: func(_, _, raw string) {
			th.opened = append(th.opened, raw)
		},
		NotifyToast: func(text string, _ bool) {
			th.toasts = append(th.toasts, text)
		},
		PickImageFile: func(string) (string, error) {
			return th.pickPath, nil
		},
	})

	th.tester = ui.NewTester(func() {
		theme.Bind(palSig)
		r := theme.Reader()
		th.ctrl.build(r, ui.Current(), startPageBuildParams{
			PanelKey:   "sp-test",
			SessionID:  "sess-sp-test",
			CWD:        dir,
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

func (th *startPageTestHarness) assertClean() {
	th.t.Helper()
	assertCleanBrowserSignals(th.t, th.tester)
}

func (th *startPageTestHarness) saveShotIfRequested(name string) {
	dir := strings.TrimSpace(os.Getenv("PLUME_STARTPAGE_SHOT_DIR"))
	if dir == "" {
		return
	}
	th.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		th.t.Fatalf("创建截图目录失败：%v", err)
	}
	th.tester.Frame()
	img := th.tester.Image()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		th.t.Fatalf("编码截图 %s 失败：%v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
		th.t.Fatalf("写入截图 %s 失败：%v", name, err)
	}
}

func writeSampleStartPagePNG(t *testing.T, dir, name string) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 96, 64))
	for y := range 64 {
		for x := range 96 {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(40 + x*2),
				G: uint8(90 + y*2),
				B: 195,
				A: 255,
			})
		}
	}
	p := filepath.Join(dir, name)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试 PNG 失败：%v", err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("写测试 PNG 失败：%v", err)
	}
	return p
}

func TestStartPageDefaultThemesWideNarrowAndEngineSwitcher(t *testing.T) {
	m := locales.In("zh-Hans")

	// 1. 宽屏 960×640 浅色默认纯白无背景页：无「内置浏览器」冗余标题，默认 Bing + GitHub/GitLab + 无壁纸纯色
	wide := newStartPageHarness(t, false, true, 960, 640)
	if wide.tester.HasText(m.BrowserEmptyTitle()) {
		t.Fatalf("起始页不应再渲染冗余的「内置浏览器」标题，texts=%q", wide.tester.Texts())
	}
	if !wide.tester.HasText("GitHub") || !wide.tester.HasText("GitLab") {
		t.Fatalf("默认起始页应预置 GitHub 与 GitLab，texts=%q", wide.tester.Texts())
	}
	if got := wide.store.Get().SearchEngine; got != "bing" {
		t.Fatalf("默认搜索引擎应为 bing，got=%q", got)
	}
	if gotBg := wide.store.Get().StartPage.Background.Mode; gotBg != domain.StartPageBgModeNone {
		t.Fatalf("默认背景应为纯色无背景模式 none，got=%q", gotBg)
	}
	wide.saveShotIfRequested("verify_startpage_wide_light.png")
	wide.assertClean()

	// 2. 窄屏 375×720（对标 iTab 窄屏与 Plume 右侧分屏）浅色默认页
	narrow := newStartPageHarness(t, false, true, 375, 720)
	if narrow.tester.HasText(m.BrowserEmptyTitle()) {
		t.Fatalf("窄屏起始页不应渲染「内置浏览器」标题")
	}
	narrow.saveShotIfRequested("verify_startpage_narrow_light.png")
	narrow.assertClean()

	// 3. 深色默认页（640×720 主题暗底，严格校验背景为暗底绝不透出画布白底）
	dark := newStartPageHarness(t, true, true, 640, 720)
	if !dark.tester.HasText("GitHub") || !dark.tester.HasText("GitLab") {
		t.Fatalf("深色起始页应渲染 GitHub 与 GitLab，texts=%q", dark.tester.Texts())
	}
	darkPix := dark.tester.Image().RGBAAt(12, 12)
	if int(darkPix.R)+int(darkPix.G)+int(darkPix.B) > 180 {
		t.Fatalf("深色纯底模式背景像素不得透白：got=(%d,%d,%d)", darkPix.R, darkPix.G, darkPix.B)
	}
	dark.saveShotIfRequested("verify_startpage_dark.png")
	dark.assertClean()

	// 4. 展开无套娃搜索引擎毛玻璃胶囊浮层 + 单行对齐断言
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
	wide.saveShotIfRequested("verify_startpage_engine_popover.png")

	// 5. 切换 Google、新增自定义引擎并悬停删除
	if err := wide.tester.Click(m.BrowserStartEngineGoogle()); err != nil {
		t.Fatalf("点击 Google 切换失败：%v", err)
	}
	wide.tester.Frame()
	if got := wide.store.Get().SearchEngine; got != "google" {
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
	// 故意先提交空值验证内联错误原地渲染（0 重建外层 ModalDialog）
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
	st := wide.store.Get()
	if len(st.CustomSearchEngines) != 1 || st.SearchURL("plume") != "https://duckduckgo.com/?q=plume" {
		t.Fatalf("新增自定义搜索引擎未持久化或模板错误：%#v", st.CustomSearchEngines)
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
	if len(wide.store.Get().CustomSearchEngines) != 0 || wide.store.Get().SearchEngine != "bing" {
		t.Fatalf("删除自定义引擎后应清空并回退 bing，got=%#v engine=%q", wide.store.Get().CustomSearchEngines, wide.store.Get().SearchEngine)
	}
	wide.assertClean()
}

// TestStartPageNoFlickerNoGlobalDomainBroadcastAndCleanDraft 硬核防闪烁回归测试：
//  1. 在浏览器内连续切换 5 次背景预设/虚化开关/档位，背景浮层挂载计数恒为 1（0 重建 0 闪烁），
//     且 kit.DomainOverlays / kit.DomainPanel 版本号严格零递增（绝不波及全窗与左侧聊天区）；
//  2. 在添加应用弹窗内连续切换 5 次图标模式与色盘，弹窗宿主挂载计数恒为 1（0 重建 0 闪烁）；
//  3. 即使会话地址栏残留历史 URL，空白起始页搜索框也必须保持干净空白。
func TestStartPageNoFlickerNoGlobalDomainBroadcastAndCleanDraft(t *testing.T) {
	a, p, _ := newTestAppAndPlugin(t)
	// 故意在地址栏草稿中塞入残留旧 URL，验证起始页搜索框完全隔离、不展示旧网址
	p.addrDraftSig("sess-clean-draft", "").Set("https://github.com/")

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
				TabID: 7, Kind: domain.PanelKind, SessionID: "sess-clean-draft", PanelW: 420, PanelH: 720, Shown: true,
			})
		})
	}, 420, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if tt.HasText("https://github.com/") {
		t.Fatalf("起始页搜索框绝不能残留历史地址栏 URL，texts=%q", tt.Texts())
	}
	if tt.HasText(mZH.BrowserEmptyTitle()) {
		t.Fatalf("起始页不应渲染冗余的「内置浏览器」标题")
	}

	ovBefore := a.Signals.Signal(kit.DomainOverlays).Peek()
	panelBefore := a.Signals.Signal(kit.DomainPanel).Peek()

	// 1. 点击右下角「背景」按钮打开内部无黑幕背景浮层，并连续切换 5 次预设/虚化，验证 0 重建 & 0 全局域广播
	if err := tt.Click(mZH.BrowserStartBgTitle()); err != nil {
		t.Fatalf("点击右下角背景按钮失败：%v", err)
	}
	tt.Frame()
	tt.Frame()
	if p.startPage.bgPanelMountCount != 1 {
		t.Fatalf("打开背景浮层后 mountCount 应为 1，got=%d", p.startPage.bgPanelMountCount)
	}
	for _, clickLabel := range []string{
		mZH.BrowserStartBgMist(),
		mZH.BrowserStartBgAurora(),
		mZH.BrowserStartBgDawn(),
		mZH.BrowserStartBgForest(),
		mZH.BrowserStartBgBlurToggle(),
	} {
		if err := tt.Click(clickLabel); err != nil {
			t.Fatalf("点击背景浮层选项 %q 失败：%v", clickLabel, err)
		}
		tt.Frame()
	}
	if p.startPage.bgPanelMountCount != 1 {
		t.Fatalf("连续 5 次换背景/虚化后背景浮层发生了重建闪烁：mountCount=%d 期望 1", p.startPage.bgPanelMountCount)
	}
	if gotOv := a.Signals.Signal(kit.DomainOverlays).Peek(); gotOv != ovBefore {
		t.Fatalf("换起始页背景严禁广播 kit.DomainOverlays（会触发整窗浮层域重绘）：before=%d after=%d", ovBefore, gotOv)
	}
	if gotPanel := a.Signals.Signal(kit.DomainPanel).Peek(); gotPanel != panelBefore {
		t.Fatalf("换起始页背景严禁广播 kit.DomainPanel（会惊动外层顶栏）：before=%d after=%d", panelBefore, gotPanel)
	}

	// 关闭背景浮层，再打开添加应用弹窗连续切换 5 次模式与颜色，验证弹窗宿主 0 重建
	if !p.startPage.consumeEscape() {
		t.Fatalf("按 Esc 应关闭背景浮层")
	}
	tt.Frame()
	p.startPage.openAddAppModal()
	tt.Frame()
	if p.startPage.appModalMountCount != 1 {
		t.Fatalf("打开添加应用弹窗后 mountCount 应为 1，got=%d", p.startPage.appModalMountCount)
	}
	for _, label := range []string{
		mZH.BrowserStartAppIconText(),
		"violet",
		"emerald",
		"rose",
		mZH.BrowserStartAppIconUpload(),
		mZH.BrowserStartAppIconText(),
	} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("在添加应用弹窗内点击 %q 失败：%v", label, err)
		}
		tt.Frame()
	}
	if p.startPage.appModalMountCount != 1 {
		t.Fatalf("应用弹窗内连续切换模式与色盘发生了重建闪烁：mountCount=%d 期望 1", p.startPage.appModalMountCount)
	}
	assertCleanBrowserSignals(t, tt)
}

func TestStartPageContextMenuAndAppCRUD(t *testing.T) {
	th := newStartPageHarness(t, false, true, 640, 720)
	m := locales.In("zh-Hans")

	th.tester.RightClickAt(ui.Point{X: 36, Y: 48})
	th.tester.Frame()
	if !th.tester.HasText(m.BrowserStartMenuAddApp()) || !th.tester.HasText(m.BrowserStartMenuArrange()) || !th.tester.HasText(m.BrowserStartMenuBackground()) {
		t.Fatalf("空白处右键菜单缺少预期 3 项，texts=%q", th.tester.Texts())
	}

	if err := th.tester.Click(m.BrowserStartMenuAddApp()); err != nil {
		t.Fatalf("点击空白右键「添加应用」失败：%v", err)
	}
	th.tester.Frame()
	th.ctrl.appModal.urlSig.Set("https://linear.app")
	th.ctrl.appModal.nameSig.Set("Linear")
	th.tester.Frame()
	if err := th.tester.Click(m.BrowserStartAppIconText()); err != nil {
		t.Fatalf("切换到文字图标模式失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.Click("violet"); err != nil {
		t.Fatalf("选择语义色盘 violet 失败：%v", err)
	}
	th.tester.Frame()
	if th.ctrl.appModalMountCount != 1 {
		t.Fatalf("添加应用弹窗切换模式与颜色不应重建：mountCount=%d", th.ctrl.appModalMountCount)
	}
	th.saveShotIfRequested("verify_startpage_add_app_modal.png")

	if err := th.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("保存新增应用失败：%v", err)
	}
	th.tester.Frame()
	if !th.tester.HasText("Linear") {
		t.Fatalf("网格应立即显示新增的 Linear 应用，texts=%q", th.tester.Texts())
	}

	if err := th.tester.Click("Linear"); err != nil {
		t.Fatalf("点击 Linear 图标失败：%v", err)
	}
	th.tester.Frame()
	if len(th.opened) != 1 || th.opened[0] != "https://linear.app" {
		t.Fatalf("点击应用应打开 https://linear.app，got=%v", th.opened)
	}

	linRect, ok := th.tester.Find("Linear")
	if !ok {
		t.Fatalf("未找到 Linear 图标坐标")
	}
	th.tester.RightClickAt(ui.Point{X: linRect.X + linRect.W/2, Y: linRect.Y + linRect.H/2})
	th.tester.Frame()
	if err := th.tester.Click(m.BrowserStartMenuEditApp()); err != nil {
		t.Fatalf("点击编辑应用失败：%v", err)
	}
	th.tester.Frame()
	th.ctrl.appModal.nameSig.Set("Linear Pro")
	th.tester.Frame()
	if err := th.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("保存编辑应用失败：%v", err)
	}
	th.tester.Frame()
	if !th.tester.HasText("Linear Pro") {
		t.Fatalf("编辑后应显示 Linear Pro，texts=%q", th.tester.Texts())
	}
	th.assertClean()
}

func TestStartPageLongPressEditJiggleReorderAndDeleteConfirm(t *testing.T) {
	th := newStartPageHarness(t, false, false, 640, 720)
	m := locales.In("zh-Hans")

	ghRect, ok := th.tester.Find("GitHub")
	if !ok {
		t.Fatalf("未找到 GitHub 应用图标")
	}
	glRect, ok := th.tester.Find("GitLab")
	if !ok {
		t.Fatalf("未找到 GitLab 应用图标")
	}
	searchBefore, okSearch := th.tester.Find(m.BrowserStartEngineTitle())
	if !okSearch {
		t.Fatalf("未找到搜索引擎触发按钮")
	}
	ghPt := ui.Point{X: ghRect.X + ghRect.W/2, Y: ghRect.Y + ghRect.H/2}
	glPt := ui.Point{X: glRect.X + glRect.W/2, Y: glRect.Y + glRect.H/2}

	th.tester.PressButton(ghPt, 0, 1)
	th.tester.Advance(450 * time.Millisecond)
	th.tester.Frame()
	th.tester.ReleaseButton(ghPt, 0)
	th.tester.Frame()

	if !th.ctrl.editMode() {
		t.Fatalf("长按应用图标后应进入 iOS 编辑模式")
	}
	if th.tester.HasText(m.BrowserStartArrangeBanner()) {
		t.Fatalf("整理模式不应再渲染顶部的「正在整理图标」提示横幅，texts=%q", th.tester.Texts())
	}
	if th.ctrl.bgPanelOpenSig.Peek() {
		t.Fatalf("长按应用图标不应冒泡误打开背景浮层")
	}
	if len(th.opened) != 0 {
		t.Fatalf("长按松手不应误触发打开应用网址，opened=%v", th.opened)
	}
	// 验证进入整理态时搜索框与图标网格绝不发生上下顶开跳动
	searchAfter, _ := th.tester.Find(m.BrowserStartEngineTitle())
	ghAfter, _ := th.tester.Find("GitHub")
	if math.Abs(float64(searchAfter.Y-searchBefore.Y)) > 1.0 {
		t.Fatalf("进入整理态搜索框不应上下跳动：beforeY=%.1f afterY=%.1f", searchBefore.Y, searchAfter.Y)
	}
	if math.Abs(float64(ghAfter.Y-ghRect.Y)) > 2.5 {
		t.Fatalf("进入整理态应用网格不应上下顶开跳动：beforeY=%.1f afterY=%.1f", ghRect.Y, ghAfter.Y)
	}
	th.tester.Advance(60 * time.Millisecond)
	th.tester.Frame()
	th.saveShotIfRequested("verify_startpage_edit_mode.png")

	// 验证单击空白背景可自然退出编辑态，随后再次长按进入继续测拖拽与删除
	blankPt := ui.Point{X: 32, Y: 48}
	th.tester.PressButton(blankPt, 0, 1)
	th.tester.Frame()
	th.tester.ReleaseButton(blankPt, 0)
	th.tester.Frame()
	if th.ctrl.editMode() {
		t.Fatalf("整理模式下点击空白背景应自然退出编辑态")
	}
	th.tester.PressButton(ghPt, 0, 1)
	th.tester.Advance(450 * time.Millisecond)
	th.tester.Frame()
	th.tester.ReleaseButton(ghPt, 0)
	th.tester.Frame()
	if !th.ctrl.editMode() {
		t.Fatalf("再次长按应用图标应进入编辑态")
	}

	th.tester.PressButton(ghPt, 0, 1)
	th.tester.Frame()
	th.tester.MoveTo(ui.Point{X: (ghPt.X + glPt.X) / 2, Y: ghPt.Y})
	th.tester.Frame()
	th.tester.MoveTo(glPt)
	th.tester.Frame()
	th.tester.ReleaseButton(glPt, 0)
	th.tester.Frame()

	appsAfter := th.store.Get().StartPage.Apps
	if len(appsAfter) != 2 || appsAfter[0].ID != "preset-gitlab" || appsAfter[1].ID != "preset-github" {
		t.Fatalf("拖拽后应用顺序应交换为 [GitLab, GitHub]，got=%#v", appsAfter)
	}

	delLabel := m.BrowserStartMenuDeleteApp() + " GitHub"
	if err := th.tester.Click(delLabel); err != nil {
		t.Fatalf("点击 GitHub 删除角标失败：%v", err)
	}
	th.tester.Frame()
	if !th.tester.HasText(m.BrowserStartDeleteConfirmTitle("GitHub")) {
		t.Fatalf("点击删除角标后应弹出二次确认弹窗，texts=%q", th.tester.Texts())
	}
	if err := th.tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击取消删除失败：%v", err)
	}
	th.tester.Frame()
	if len(th.store.Get().StartPage.Apps) != 2 {
		t.Fatalf("取消删除后应保留 2 个应用")
	}

	if err := th.tester.Click(delLabel); err != nil {
		t.Fatalf("再次点击删除角标失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.Click(m.CommonDelete()); err != nil {
		t.Fatalf("点击确认删除失败：%v", err)
	}
	th.tester.Frame()
	if len(th.store.Get().StartPage.Apps) != 1 || th.store.Get().StartPage.Apps[0].Name != "GitLab" {
		t.Fatalf("确认删除后应仅剩 GitLab，got=%#v", th.store.Get().StartPage.Apps)
	}

	pal := th.palSig.Peek()
	pal.Reduced = true
	th.palSig.Set(pal)
	th.tester.Frame()
	if !th.ctrl.consumeEscape() {
		t.Fatalf("编辑态按 Esc 应被消费并退出编辑态")
	}
	th.tester.Frame()
	if th.ctrl.editMode() {
		t.Fatalf("consumeEscape 后应已退出编辑模式")
	}
	th.assertClean()
}

func TestStartPageLongPressBackgroundPopoverAndSettings(t *testing.T) {
	th := newStartPageHarness(t, false, true, 420, 720)
	m := locales.In("zh-Hans")
	th.pickPath = writeSampleStartPagePNG(t, th.dir, "custom_wall.png")

	// 长按空白背景呼出内部无黑幕背景浮层
	blankPt := ui.Point{X: 36, Y: 54}
	th.tester.PressButton(blankPt, 0, 1)
	th.tester.Advance(450 * time.Millisecond)
	th.tester.Frame()
	th.tester.ReleaseButton(blankPt, 0)
	th.tester.Frame()

	if !th.ctrl.bgPanelOpenSig.Peek() || !th.tester.HasText(m.BrowserStartBgTitle()) {
		t.Fatalf("长按空白背景应弹出内部背景浮层，open=%v texts=%q", th.ctrl.bgPanelOpenSig.Peek(), th.tester.Texts())
	}
	th.saveShotIfRequested("verify_startpage_bg_popover.png")

	// 切换预设「晴空」→ 开启虚化 → 切「浓雾」，全程浮层 mountCount 恒为 1
	if err := th.tester.Click(m.BrowserStartBgAurora()); err != nil {
		t.Fatalf("切换预设「晴空」失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.Click(m.BrowserStartBgBlurToggle()); err != nil {
		t.Fatalf("开启背景虚化开关失败：%v", err)
	}
	th.tester.Frame()
	if err := th.tester.Click(m.BrowserStartBgBlurHeavy()); err != nil {
		t.Fatalf("切换虚化强度「浓雾」失败：%v", err)
	}
	th.tester.Frame()
	if th.ctrl.bgPanelMountCount != 1 {
		t.Fatalf("切换预设与虚化不得重建背景浮层，mountCount=%d", th.ctrl.bgPanelMountCount)
	}
	bg := th.store.Get().StartPage.Background
	if bg.Mode != domain.StartPageBgModePreset || bg.Preset != domain.StartPageBgPresetAurora || !bg.BlurEnabled() || bg.BlurLevel != domain.StartPageBlurLevelHeavy {
		t.Fatalf("背景预设与虚化强度未持久化：%#v", bg)
	}

	// 上传自定义本地图片并验证自动持久化
	if err := th.tester.Click(m.BrowserStartBgUpload()); err != nil {
		t.Fatalf("点击上传自定义背景图失败：%v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		th.tester.Advance(20 * time.Millisecond)
		th.tester.Frame()
		if th.store.Get().StartPage.Background.Mode == domain.StartPageBgModeCustom {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	bg = th.store.Get().StartPage.Background
	if bg.Mode != domain.StartPageBgModeCustom || bg.CustomFile == "" {
		t.Fatalf("上传自定义背景图未生效：%#v toasts=%v", bg, th.toasts)
	}

	// 恢复默认（回到干净纯色无背景模式）
	if err := th.tester.Click(m.BrowserStartBgReset()); err != nil {
		t.Fatalf("点击恢复默认失败：%v", err)
	}
	th.tester.Frame()
	bg = th.store.Get().StartPage.Background
	if bg.Mode != domain.StartPageBgModeNone || bg.Preset != domain.StartPageBgPresetMist || bg.BlurEnabled() {
		t.Fatalf("恢复默认背景未还原预期纯色无背景配置：%#v", bg)
	}

	if !th.ctrl.consumeEscape() {
		t.Fatalf("背景浮层打开时 consumeEscape 应返回 true")
	}
	th.tester.Frame()
	if th.ctrl.bgPanelOpenSig.Peek() {
		t.Fatalf("consumeEscape 后背景浮层应关闭")
	}
	th.assertClean()
}
