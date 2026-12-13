package windows

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/prefs"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

type stubSessionToolbarPlugin struct {
	clickedSID string
}

func (p *stubSessionToolbarPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-session-toolbar",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubSessionToolbarPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubSessionToolbarPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubSessionToolbarPlugin) BuildSessionToolbar(_ locales.Messages, sessionID string) {
	btn := ui.ButtonBase().Key("stub-toolbar-"+sessionID).Style(
		s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center),
	).Label("插件工具按钮")
	btn.Children(func() {
		ui.Icon(icons.Sparkles).Style(s.Width(13), s.Height(13), s.TextColor(theme.Color(func(cur theme.Palette) s.Color { return cur.Ink })))
	})
	btn.OnClick(func() { p.clickedSID = sessionID })
}

func TestSessionPanelPersistenceIsolatesWidthWithoutTouchingGlobalPref(t *testing.T) {
	dir := t.TempDir()
	pw := prefs.NewWriter(dir, nil)
	t.Cleanup(pw.Close)

	a := &state.App{
		CurrentID: "s-a",
		Prefs: state.Preferences{
			PanelWidth: 420,
		},
		Panels: state.PanelHostState{
			PanelOpen:        true,
			ActivePanelTabID: 1,
			PanelTabs:        []*state.PanelTab{{Id: 1, Kind: state.PanelGit, Git: &state.GitPanelState{Cwd: dir}}},
			SessionPanels: map[string]*state.SessionPanelState{
				"s-a": {Open: true, Width: 510},
			},
		},
		RT: &state.Runtime{
			Data: &state.DataHub{PrefsWriter: pw},
		},
	}
	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			ResetPanelHeaderTransient: func() {},
		},
	}

	// 1. 持久化会话 A：写入 PanelSessions["s-a"].Width = 510，不改动全局 Prefs.PanelWidth。
	SyncCurrentSessionPanelPersistence(a)
	if a.Prefs.PanelSessions["s-a"].Width != 510 {
		t.Fatalf("会话 A 持久化宽度应为 510，实际=%v", a.Prefs.PanelSessions["s-a"].Width)
	}
	if a.Prefs.PanelWidth != 420 {
		t.Fatalf("持久化会话 A 不得改写全局 Prefs.PanelWidth，实际=%v", a.Prefs.PanelWidth)
	}

	// 2. 切到未拖过的会话 B 再切回 A：模拟重启清空 SessionPanels，从 PanelSessions 恢复。
	a.Panels.SessionPanels = map[string]*state.SessionPanelState{}
	a.CurrentID = "s-b"
	RestoreSessionPanelState(a, h, "s-b")
	if stB := a.Panels.SessionPanels["s-b"]; stB != nil && stB.Width != 0 {
		t.Fatalf("未拖过宽度的会话 B 恢复后宽度应为 0（动态 40%%），实际=%v", stB.Width)
	}
	a.CurrentID = "s-a"
	RestoreSessionPanelState(a, h, "s-a")
	if a.Panels.SessionPanels["s-a"] == nil || a.Panels.SessionPanels["s-a"].Width != 510 {
		t.Fatalf("恢复会话 A 应严格还原自身宽度 510，实际=%+v", a.Panels.SessionPanels["s-a"])
	}
	if a.Prefs.PanelWidth != 420 {
		t.Fatalf("恢复会话面板不得反向污染全局 Prefs.PanelWidth，实际=%v", a.Prefs.PanelWidth)
	}

	// 3. 旧版持久化残留的 skin-studio 面板标签应静默忽略，不产生损坏标签也不强行展开空面板。
	a.Prefs.PanelSessions["s-legacy"] = state.SavedPanelState{
		Open: true,
		Tabs: []state.SavedPanelTab{{Kind: "skin-studio"}},
	}
	a.CurrentID = "s-legacy"
	RestoreSessionPanelState(a, h, "s-legacy")
	if a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("旧版 skin-studio 面板记录应被安全跳过，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
}

func TestSessionWindowHeaderRendersPluginToolbarSlotAndModeAppearance(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubSessionToolbarPlugin{}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	lightContrast, darkContrast := 0.30, 0.85
	darkTarget := false
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-pop", Title: "独立窗会话", MessageCount: 1},
		},
		Prefs: state.Preferences{
			LightAccentColor: "#1F9D6B",
			DarkAccentColor:  "#3ECF8E",
			LightUIFont:      "SF Pro Text",
			DarkUIFont:       "JetBrains Sans",
			LightContrast:    &lightContrast,
			DarkContrast:     &darkContrast,
			ReduceMotion:     "on",
		},
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			ResolvedDarkTarget:  func() bool { return darkTarget },
			EffectiveDarkTarget: func() bool { return darkTarget },
			ActiveSkinOverride:  func() *theme.SkinOverride { return nil },
		},
		SessionPopoutHost: SessionPopoutHost{
			SessionTitleByID: func(string) string { return "独立窗会话" },
		},
	}

	sw := &state.SessionPopoutWindow{SessionID: "s-pop"}
	a.Panels.SessionWindows = map[string]*state.SessionPopoutWindow{"s-pop": sw}
	v := newView(a, h)
	lightPal, lightFont := v.resolvedWindowPaletteAndFont()

	tester := ui.NewTester(func() {
		BuildSessionWindowView(a, h, sw)
	}, 780, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertReactiveClean(t, tester)

	// 1. 独立会话窗口标题栏渲染插件会话工具栏扩展按钮与环境卡片开关。
	if _, ok := tester.Find("插件工具按钮"); !ok {
		t.Fatalf("独立会话窗口标题栏应渲染插件会话工具栏按钮，all=%+v", tester.AccessAll())
	}
	if err := tester.Click("插件工具按钮"); err != nil {
		t.Fatalf("点击插件工具栏按钮失败: %v", err)
	}
	if plug.clickedSID != "s-pop" {
		t.Fatalf("插件会话工具栏按钮应收到当前窗口会话 ID s-pop，实际=%q", plug.clickedSID)
	}
	if _, ok := tester.Find(locales.In("zh-Hans").EnvToggleLabel()); !ok {
		t.Fatalf("独立会话窗口标题栏应保留环境卡片开关，all=%+v", tester.AccessAll())
	}

	// 2. 切换深色模式验证浅/深独立外观访问器（强调色、UI 字体、对比度）均独立生效。
	darkTarget = true
	a.Signals.Notify(kit.DomainTheme)
	tester.Frame()
	assertReactiveClean(t, tester)
	darkPal, darkFont := v.resolvedWindowPaletteAndFont()
	if lightFont != "SF Pro Text" || darkFont != "JetBrains Sans" {
		t.Fatalf("独立会话窗应分别消费浅/深独立 UI 字体栈：light=%q dark=%q", lightFont, darkFont)
	}
	if lightPal.Accent != s.Hex("#1F9D6B") || darkPal.Accent != s.Hex("#3ECF8E") {
		t.Fatalf("独立会话窗应分别消费浅/深独立强调色：light=%v dark=%v", lightPal.Accent, darkPal.Accent)
	}
}

func TestPanelPopoutWindowOwnsMarkdownImageLightboxAndCleansUpOnClose(t *testing.T) {
	docDir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.RGBA{R: 60, G: 140, B: 230, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(docDir, "diagram.png")
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		Prefs: state.Preferences{ReduceMotion: "on"},
	}
	pw := &state.PanelPopoutWindow{
		Id:             7,
		OwnerSessionID: "s1",
		Tab: &state.PanelTab{
			Id:      11,
			Kind:    state.PanelPreview,
			Preview: &state.PreviewPanelState{Path: filepath.Join(docDir, "README.md")},
		},
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pw}

	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			PanelTabIcon:         func(*state.PanelTab) *ui.SVG { return icons.FileText },
			PanelTabLabel:        func(*state.PanelTab, locales.Messages) string { return "README.md" },
			PanelTabHasGitDialog: func(*state.PanelTab) bool { return false },
			CleanupPanelTab:      func(*state.PanelTab) {},
			BuildSinglePanelTabContent: func(_ *state.WindowScope, _ *state.PanelTab, _ float32) {
				btn := ui.ButtonBase().Key("preview-md-img").Style(s.Width(80), s.Height(40)).Label("预览图")
				btn.OnClick(func() {
					overlays.OpenSingleMarkdownImageLightbox(a, docDir, imgPath, "预览图")
				})
			},
		},
	}

	tester := ui.NewTester(func() {
		BuildPanelWindowView(a, h, pw)
	}, 720, 560)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertReactiveClean(t, tester)

	// 1. 在独立面板窗内点击预览图：灯箱必须归属该面板窗的 popout:panel:7，且主窗 IsPopoutPaneID 为 true 避免落到主窗。
	if err := tester.Click("预览图"); err != nil {
		t.Fatalf("点击独立面板窗内图片失败：%v", err)
	}
	tester.Frame()
	assertReactiveClean(t, tester)
	pwWin := pw.EnsureScope(a)
	if pwWin.Lightbox.Active == nil {
		t.Fatal("独立面板窗点击图片应打开灯箱")
	}
	if pwWin.Lightbox.Active.PaneID != "popout:panel:7" {
		t.Fatalf("独立面板窗灯箱 PaneID 归属错误：got=%q want=%q", pwWin.Lightbox.Active.PaneID, "popout:panel:7")
	}
	if !a.IsPopoutPaneID(pwWin.Lightbox.Active.PaneID) {
		t.Fatalf("面板独立窗灯箱 PaneID 应被主窗识别为独立窗以防错渲染到主窗：%q", pwWin.Lightbox.Active.PaneID)
	}
	if _, ok := tester.Find(locales.In("zh-Hans").LightboxCloseLabel()); !ok {
		t.Fatalf("独立面板窗内应实际挂载灯箱关闭按钮，all=%+v", tester.AccessAll())
	}

	// 2. 关闭独立面板窗时应顺带清理归属该窗的灯箱。
	ClosePanelWindow(a, h, pw, true)
	if pwWin.Lightbox.Active != nil || a.Window(state.PanelWindowID(pw.Id)) != nil {
		t.Fatalf("关闭独立面板窗后不应残留归属该窗的灯箱或作用域：got=%+v win=%v", pwWin.Lightbox.Active, a.Window(state.PanelWindowID(pw.Id)))
	}
}

type stubPanelPersistencePlugin struct {
	id    string
	specs []stateplugins.PluginPanelSpec
}

func (p *stubPanelPersistencePlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: p.id, Version: "1.0.0", DefaultEnabled: true, CanDisable: true}
}
func (p *stubPanelPersistencePlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubPanelPersistencePlugin) Deactivate(context.Context) error        { return nil }
func (p *stubPanelPersistencePlugin) PanelSpecs(_ locales.Messages) []stateplugins.PluginPanelSpec {
	return p.specs
}
func (p *stubPanelPersistencePlugin) BuildPanelBody(_ locales.Messages, _ stateplugins.PanelBodyReq) {
}
func (p *stubPanelPersistencePlugin) CleanupPanelTab(int, string)          {}
func (p *stubPanelPersistencePlugin) PanelConsumesEscape(int, string) bool { return false }

var _ stateplugins.PanelTabContributor = (*stubPanelPersistencePlugin)(nil)

func TestSessionPanelPersistenceCoversBuiltinAndPluginPanels(t *testing.T) {
	dir := t.TempDir()
	pw := prefs.NewWriter(dir, nil)
	t.Cleanup(pw.Close)

	reg := stateplugins.NewRegistry()
	builtinPlug := &stubPanelPersistencePlugin{
		id: "plume.test-panels",
		specs: []stateplugins.PluginPanelSpec{
			{Kind: "browser", Title: "浏览器", Icon: icons.Globe},
			{Kind: "ext:plume.side-chat:side-chat", Title: "侧边聊天", Icon: icons.MessageSquare},
			{Kind: "ext:plume.subagents:subagents", Title: "子智能体", Icon: icons.Sparkles},
			{Kind: "web-preview", Title: "交互预览", Icon: icons.Eye},
		},
	}
	if err := reg.Register(builtinPlug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatal(err)
	}

	extSpecs := []stateplugins.PluginPanelSpec{{Kind: "ext:demo:board", Title: "外部看板", Icon: icons.Puzzle}}
	extPlug := &stubPanelPersistencePlugin{id: "plume.test-ext-adapter", specs: extSpecs}
	unregExt := reg.RegisterExternalContributor(stateplugins.ExternalContributor{ID: "plume.test-ext-adapter", Contributor: extPlug})

	a := &state.App{
		CurrentID: "s-multi",
		Panels: state.PanelHostState{
			PanelOpen:        true,
			ActivePanelTabID: 6,
			PanelTabs: []*state.PanelTab{
				{Id: 1, Kind: state.PanelTasks},
				{Id: 2, Kind: state.PanelTrace},
				{Id: 3, Kind: state.PanelPlan, Plan: &statewf.PlanPanelState{SessionID: "s-multi", Title: "发布计划", FilePath: filepath.Join(dir, "plan.md"), ShowSource: true}},
				{Id: 4, Kind: state.PanelReview, Review: &statewf.ReviewPanelState{SessionID: "s-multi", CWD: dir, Title: "本轮交付", TurnKey: "s-multi:t1", SingleFile: "a.go"}},
				{Id: 5, Kind: state.PanelTabKind("browser"), Title: "浏览器"},
				{Id: 6, Kind: state.PanelTabKind("ext:plume.side-chat:side-chat"), Title: "侧边聊天"},
				{Id: 7, Kind: state.PanelTabKind("ext:plume.subagents:subagents"), Title: "子智能体"},
				{Id: 8, Kind: state.PanelTabKind("ext:demo:board"), Title: "外部看板"},
			},
		},
		RT: &state.Runtime{
			Data: &state.DataHub{PrefsWriter: pw},
			Ext:  &state.ExtensionHub{Plugins: reg},
		},
	}

	var tracePrepared string
	var planPrepared *statewf.PlanPanelState
	var reviewPrepared *statewf.ReviewPanelState
	h := &Host{
		PanelPopoutContentHost: PanelPopoutContentHost{
			PrepareTracePanel:  func(sid string) { tracePrepared = sid },
			PreparePlanPanel:   func(_ string, st *statewf.PlanPanelState) { planPrepared = st },
			PrepareReviewPanel: func(_ string, st *statewf.ReviewPanelState) { reviewPrepared = st },
		},
	}

	// 1. 落盘保存全部内建与插件面板。
	SyncCurrentSessionPanelPersistence(a)
	saved := a.Prefs.PanelSessions["s-multi"]
	if len(saved.Tabs) != 8 || saved.ActiveIdx != 5 {
		t.Fatalf("期望落盘 8 个面板且 activeIdx=5，实际 tabs=%d activeIdx=%d", len(saved.Tabs), saved.ActiveIdx)
	}

	// 2. 模拟冷重启：外部插件尚未就绪时恢复会话，7 个立即可用面板立即还原，外部面板暂存延迟队列。
	unregExt()
	a.Panels.SessionPanels = map[string]*state.SessionPanelState{}
	a.Panels.PanelTabs = nil
	a.Panels.ActivePanelTabID = 0
	a.Panels.PanelOpen = false
	RestoreSessionPanelState(a, h, "s-multi")

	if !a.Panels.PanelOpen || len(a.Panels.PanelTabs) != 7 {
		t.Fatalf("冷启动阶段应先恢复 7 个立即可用面板，实际 open=%v tabs=%d", a.Panels.PanelOpen, len(a.Panels.PanelTabs))
	}
	if tracePrepared != "s-multi" || planPrepared == nil || planPrepared.Title != "发布计划" || !planPrepared.ShowSource {
		t.Fatalf("轨迹或计划面板恢复状态不符合预期：trace=%q plan=%+v", tracePrepared, planPrepared)
	}
	if reviewPrepared == nil || reviewPrepared.TurnKey != "s-multi:t1" || reviewPrepared.SingleFile != "a.go" {
		t.Fatalf("审核面板恢复状态不符合预期：review=%+v", reviewPrepared)
	}
	if act := a.ActivePanelTab(); act == nil || act.Kind != state.PanelTabKind("ext:plume.side-chat:side-chat") {
		t.Fatalf("激活标签应恢复为 ext:plume.side-chat:side-chat，实际=%+v", act)
	}

	// 中间发生一次保存时，不得抹掉尚待外部插件加载的 ext: 持久化项。
	SyncCurrentSessionPanelPersistence(a)
	if len(a.Prefs.PanelSessions["s-multi"].Tabs) != 8 {
		t.Fatalf("等待外部插件就绪期间的保存不应丢失延迟面板，实际 tabs=%d", len(a.Prefs.PanelSessions["s-multi"].Tabs))
	}

	// 3. 外部插件异步就绪后调用补恢复，ext:demo:board 自动补齐。
	reg.RegisterExternalContributor(stateplugins.ExternalContributor{ID: "plume.test-ext-adapter", Contributor: extPlug})
	if !RehydrateDeferredPluginPanels(a, h, "s-multi") {
		t.Fatal("外部插件就绪后 RehydrateDeferredPluginPanels 应返回 true")
	}
	if len(a.Panels.PanelTabs) != 8 || a.Panels.PanelTabs[7].Kind != state.PanelTabKind("ext:demo:board") {
		t.Fatalf("延迟外部插件面板应已恢复，实际 tabs=%d", len(a.Panels.PanelTabs))
	}

	// 4. 插件停用后重启恢复应安全跳过已停用内置插件面板。
	if err := reg.SetEnabled("plume.test-panels", false, nil); err != nil {
		t.Fatal(err)
	}
	a.Panels.SessionPanels = map[string]*state.SessionPanelState{}
	RestoreSessionPanelState(a, h, "s-multi")
	for _, tab := range a.Panels.PanelTabs {
		if tab.Kind == "browser" || tab.Kind == "ext:plume.side-chat:side-chat" || tab.Kind == "ext:plume.subagents:subagents" {
			t.Fatalf("已停用插件的面板 %q 不应被恢复", tab.Kind)
		}
	}
}

type localeAwarePanelPlugin struct {
	id   string
	kind string
}

func (p *localeAwarePanelPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: p.id, Version: "1.0.0", DefaultEnabled: true, CanDisable: true}
}
func (p *localeAwarePanelPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *localeAwarePanelPlugin) Deactivate(context.Context) error        { return nil }
func (p *localeAwarePanelPlugin) PanelSpecs(m locales.Messages) []stateplugins.PluginPanelSpec {
	title := "外部看板"
	if m.EnvToggleLabel() == locales.In("en").EnvToggleLabel() {
		title = "External Board"
	}
	return []stateplugins.PluginPanelSpec{{Kind: p.kind, Title: title, Icon: icons.Puzzle}}
}
func (p *localeAwarePanelPlugin) BuildPanelBody(_ locales.Messages, _ stateplugins.PanelBodyReq) {}
func (p *localeAwarePanelPlugin) CleanupPanelTab(int, string)                                    {}
func (p *localeAwarePanelPlugin) PanelConsumesEscape(int, string) bool                           { return false }

func TestPanelPersistenceFallbackHomeLocaleAndMultiSessionRehydrate(t *testing.T) {
	dir := t.TempDir()
	pw := prefs.NewWriter(dir, nil)
	t.Cleanup(pw.Close)

	reg := stateplugins.NewRegistry()
	extPlug := &localeAwarePanelPlugin{id: "plume.locale-ext", kind: "ext:locale:board"}

	a := &state.App{
		CurrentID: "s-bg",
		Host: state.HostBridgeState{
			ChosenLocale: func() string { return "en" },
		},
		Panels: state.PanelHostState{
			PanelOpen:        true,
			ActivePanelTabID: 1,
			PanelTabs: []*state.PanelTab{
				{Id: 1, Kind: state.PanelTerminal, Dir: "/tmp/fake-home", DirIsFallbackHome: true},
			},
			SessionPanels: map[string]*state.SessionPanelState{
				"s-bg": {
					Open:         true,
					DeferredTabs: []state.SavedPanelTab{{Kind: "ext:locale:board"}},
				},
			},
		},
		RT: &state.Runtime{
			Data: &state.DataHub{PrefsWriter: pw},
			Ext:  &state.ExtensionHub{Plugins: reg},
		},
	}

	// 1. 回退家目录的终端落盘时 Dir 必须留空，避免下次重启误把家目录固化为显式工作目录。
	saved := PanelStateForSave(a, a.Panels.PanelOpen, 0, a.Panels.PanelTabs, a.Panels.ActivePanelTabID)
	if len(saved.Tabs) != 1 || saved.Tabs[0].Dir != "" {
		t.Fatalf("DirIsFallbackHome=true 的终端落盘 Dir 应为空，实际=%+v", saved.Tabs)
	}

	// 2. 冷启动期间切到另一个会话 s-cur 后，外部插件异步就绪时应同时补恢复后台会话 s-bg 的延迟面板，并按英语语言包取标题。
	a.CurrentID = "s-cur"
	reg.RegisterExternalContributor(stateplugins.ExternalContributor{ID: "plume.locale-ext", Contributor: extPlug})
	if !RehydrateDeferredPluginPanels(a, &Host{}, "s-cur") {
		t.Fatal("外部插件就绪后应补恢复后台会话 s-bg 的延迟面板")
	}
	bgState := a.Panels.SessionPanels["s-bg"]
	if bgState == nil || len(bgState.DeferredTabs) != 0 || len(bgState.Tabs) != 1 {
		t.Fatalf("后台会话 s-bg 延迟面板应已补恢复并清空队列，实际=%+v", bgState)
	}
	if bgState.Tabs[0].Title != "External Board" {
		t.Fatalf("插件面板恢复标题应跟随活跃语言包 en，实际=%q", bgState.Tabs[0].Title)
	}
}
