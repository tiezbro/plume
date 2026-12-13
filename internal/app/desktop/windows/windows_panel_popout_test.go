// windows_panel_popout_test.go 验证 L4-03/08/11/13/L3-11：弹出窗 DocWebView 重置、SkinStudio 弹窗、插件浮层/快捷键、独立窗背景层与 ShiftHeld。
package windows

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type stubPopoutPlugin struct {
	overlayBuilt int
	shortcutHit  int
	shortcutSID  string
}

func (p *stubPopoutPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-popout-browser",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubPopoutPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubPopoutPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubPopoutPlugin) InterceptClosePanelTab(int, string, func()) bool {
	return false
}
func (p *stubPopoutPlugin) BuildPanelTabOverlay(locales.Messages) {
	p.overlayBuilt++
}
func (p *stubPopoutPlugin) CmdKEntries(string, locales.Messages) []stateplugins.PluginCmdKEntry {
	return nil
}
func (p *stubPopoutPlugin) SlashCommands(locales.Messages) []commands.Entry { return nil }
func (p *stubPopoutPlugin) HandleGlobalShortcut(sid string) bool {
	mod := ui.Cmd
	if runtime.GOOS != "darwin" {
		mod = ui.Ctrl
	}
	ui.Shortcut(mod, ui.KeyT, func() {
		p.shortcutHit++
		p.shortcutSID = sid
	})
	return false
}

type stubPanelPopoutWin struct {
	focused bool
	closed  bool
}

func (w *stubPanelPopoutWin) Focus()              {}
func (w *stubPanelPopoutWin) IsFocused() bool     { return w.focused }
func (w *stubPanelPopoutWin) Close()              { w.closed = true }
func (w *stubPanelPopoutWin) SetAlwaysOnTop(bool) {}
func (w *stubPanelPopoutWin) Update(fn func()) {
	if fn != nil {
		fn()
	}
}
func (w *stubPanelPopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *stubPanelPopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *stubPanelPopoutWin) OnClosed(func()) func()                { return func() {} }

func TestResetPreviewPopoutStateClearsDocWebViewFailed(t *testing.T) {
	st := &state.PreviewPanelState{
		PdfWebViewFailed: true,
		DocWebViewFailed: true,
		TreePopoverOpen:  true,
		NewWebView:       func(mygo.WebViewOptions) (*mygo.WebView, error) { return nil, nil },
	}
	resetPreviewPopoutState(st)
	if st.DocWebViewFailed || st.PdfWebViewFailed || st.NewWebView != nil || st.TreePopoverOpen {
		t.Fatalf("resetPreviewPopoutState 未完整重置状态：%+v", st)
	}
}

func TestPanelPopoutViewMountsOverlaysAndShortcuts(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubPopoutPlugin{}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	a := &state.App{
		CurrentID: "sess-main",
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			PanelTabIcon:         func(*state.PanelTab) *ui.SVG { return icons.Folder },
			PanelTabLabel:        func(*state.PanelTab, locales.Messages) string { return "项目文件" },
			PanelTabHasGitDialog: func(*state.PanelTab) bool { return false },
			BuildSinglePanelTabContent: func(_ *state.WindowScope, _ *state.PanelTab, _ float32) {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
			},
		},
	}

	pw := &state.PanelPopoutWindow{
		Id:             7,
		OwnerSessionID: "sess-pop",
		Tab:            &state.PanelTab{Id: 11, Kind: state.PanelFiles},
		Win:            &stubPanelPopoutWin{focused: true},
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pw}

	v := newView(a, h)
	tester := ui.NewTester(func() {
		v.buildPanelWindowView(pw)
	}, 720, 560)
	tester.Frame()
	assertReactiveClean(t, tester)

	if plug.overlayBuilt == 0 {
		t.Fatal("独立面板弹出窗必须挂接 BuildPanelTabOverlays")
	}

	mod := ui.Cmd
	if runtime.GOOS != "darwin" {
		mod = ui.Ctrl
	}
	tester.Key(mod, ui.KeyT)
	tester.Frame()
	assertReactiveClean(t, tester)
	if plug.shortcutHit != 1 || plug.shortcutSID != "sess-pop" {
		t.Fatalf("弹出面板窗应派发全局快捷键给插件并传入 OwnerSessionID，got hit=%d sid=%q", plug.shortcutHit, plug.shortcutSID)
	}
}

func TestSessionPopoutViewBackdropAndShiftHeld(t *testing.T) {
	var scopes []string
	a := &state.App{
		CurrentID: "s-pop",
		Views: map[string]*state.SessionView{
			"s-pop": {Id: "s-pop", Messages: []*state.ChatMessage{{Id: 1, Mine: true, Text: "hi", Done: true}}},
		},
	}
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			BuildBackdropLayer: func(scope string) {
				scopes = append(scopes, scope)
			},
		},
		SessionPopoutHost: SessionPopoutHost{
			SessionTitleByID: func(string) string { return "独立窗会话" },
			BuildComposerFor: func(_ *state.WindowScope, _ *state.PaneScope) {
				ui.Box().Key("stub-composer").Style(s.Height(40), s.Width(s.Fill))
			},
		},
	}
	sw := &state.SessionPopoutWindow{
		SessionID: "s-pop",
		Win:       &stubPanelPopoutWin{focused: true},
	}
	v := newView(a, h)
	tester := ui.NewTester(func() {
		v.buildSessionWindowView(sw)
	}, 780, 640)
	tester.Frame()
	assertReactiveClean(t, tester)

	if len(scopes) < 2 || scopes[0] != "outer" || scopes[1] != "in_chat" {
		t.Fatalf("独立会话窗应先挂 outer 再挂底层 in_chat 背景层，got=%v", scopes)
	}

	tester.HoldModifiers(ui.Shift)
	tester.ClickAt(ui.Point{X: 200, Y: 200})
	tester.Frame()
	if !sw.EnsureScope(a).ShiftHeld || a.MainWindow().ShiftHeld {
		t.Fatalf("独立会话窗按住 Shift 点击后应仅更新所属窗口 ShiftHeld：popout=%v main=%v", sw.EnsureScope(a).ShiftHeld, a.MainWindow().ShiftHeld)
	}
	tester.HoldModifiers(0)
	tester.ClickAt(ui.Point{X: 200, Y: 200})
	tester.Frame()
	if sw.EnsureScope(a).ShiftHeld {
		t.Fatal("独立会话窗释放 Shift 后应重置所属窗口 ShiftHeld = false")
	}
	assertReactiveClean(t, tester)
}

type stubPanelSpecPlugin struct {
	id    string
	specs []stateplugins.PluginPanelSpec
}

func (p *stubPanelSpecPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: p.id, Version: "1.0.0", DefaultEnabled: true, CanDisable: true}
}
func (p *stubPanelSpecPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubPanelSpecPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubPanelSpecPlugin) PanelSpecs(locales.Messages) []stateplugins.PluginPanelSpec {
	return p.specs
}
func (p *stubPanelSpecPlugin) BuildPanelBody(locales.Messages, stateplugins.PanelBodyReq) {
}
func (p *stubPanelSpecPlugin) CleanupPanelTab(int, string)          {}
func (p *stubPanelSpecPlugin) PanelConsumesEscape(int, string) bool { return false }

func TestDockPanelWindowDedupesSingletonPluginPanels(t *testing.T) {
	// R2-L4-01: 停靠收回主窗时，插件非多实例面板 (Multiple == false) 必须同步去重清理主窗已有同类标签；
	// Multiple == true 的插件多实例面板则保留两个标签。
	reg := stateplugins.NewRegistry()
	plug := &stubPanelSpecPlugin{
		id: "plume.test-dock-dedupe",
		specs: []stateplugins.PluginPanelSpec{
			{Kind: "test-singleton-plugin", Title: "Single", Multiple: false},
			{Kind: "test-multi-plugin", Title: "Multi", Multiple: true},
		},
	}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}

	var cleaned []int
	a := &state.App{
		CurrentID: "s1",
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		Panels: state.PanelHostState{
			PanelOpen: true,
		},
	}
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			Bridge: &bridge.Host{
				HasSkinStudioDialog:     func() bool { return false },
				HasMainGitDialog:        func() bool { return false },
				HasSettingsChildOverlay: func() bool { return false },
			},
		},
		SessionPopoutHost: SessionPopoutHost{
			OpenSession: func(string) {},
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			CleanupPanelTab: func(tab *state.PanelTab) {
				if tab != nil {
					cleaned = append(cleaned, tab.Id)
				}
			},
		},
	}

	// 1. Multiple == false：主窗已存在 dupTab(Id=2)，停靠 popTab(Id=1) 必须清理 dupTab，仅保留 popTab。
	popSingle := &state.PanelTab{Id: 1, Kind: "test-singleton-plugin"}
	dupSingle := &state.PanelTab{Id: 2, Kind: "test-singleton-plugin"}
	a.Panels.PanelTabs = []*state.PanelTab{dupSingle}
	pwSingle := &state.PanelPopoutWindow{
		Id:             1,
		OwnerSessionID: "s1",
		Tab:            popSingle,
		Win:            &stubPanelPopoutWin{},
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pwSingle}

	DockPanelWindow(a, h, pwSingle)
	if len(a.Panels.PanelTabs) != 1 || a.Panels.PanelTabs[0].Id != 1 {
		t.Fatalf("非多实例插件面板停靠后应去重仅保留收回标签：got=%+v", a.Panels.PanelTabs)
	}
	if len(cleaned) != 1 || cleaned[0] != 2 {
		t.Fatalf("非多实例插件面板停靠去重时应清理旧重复标签 Id=2：cleaned=%v", cleaned)
	}

	// 2. Multiple == true：主窗已存在 existingMulti(Id=20)，停靠 popMulti(Id=10) 必须保留两者。
	cleaned = nil
	popMulti := &state.PanelTab{Id: 10, Kind: "test-multi-plugin"}
	existingMulti := &state.PanelTab{Id: 20, Kind: "test-multi-plugin"}
	a.Panels.PanelTabs = []*state.PanelTab{existingMulti}
	pwMulti := &state.PanelPopoutWindow{
		Id:             2,
		OwnerSessionID: "s1",
		Tab:            popMulti,
		Win:            &stubPanelPopoutWin{},
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{pwMulti}

	DockPanelWindow(a, h, pwMulti)
	if len(a.Panels.PanelTabs) != 2 || len(cleaned) != 0 {
		t.Fatalf("多实例插件面板停靠不应去重或清理已有标签：tabs=%d cleaned=%v", len(a.Panels.PanelTabs), cleaned)
	}
}

type hookablePanelPopoutWin struct {
	stubPanelPopoutWin
	onClosed []func()
}

func (w *hookablePanelPopoutWin) OnClosed(fn func()) func() {
	w.onClosed = append(w.onClosed, fn)
	return func() {}
}

func (w *hookablePanelPopoutWin) Close() {
	if w.closed {
		return
	}
	w.closed = true
	for _, fn := range w.onClosed {
		fn()
	}
}

func TestPanelCleanupLifecycleAcrossPopoutDockCloseAndDelete(t *testing.T) {
	var cleaned []int
	a := &state.App{
		CurrentID: "s1",
		RT:        &state.Runtime{},
		Panels: state.PanelHostState{
			PanelOpen:     true,
			SessionPanels: map[string]*state.SessionPanelState{},
		},
	}
	var wins []*hookablePanelPopoutWin
	a.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		w := &hookablePanelPopoutWin{}
		wins = append(wins, w)
		return w
	}
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			Bridge: &bridge.Host{
				HasSkinStudioDialog:     func() bool { return false },
				HasMainGitDialog:        func() bool { return false },
				HasSettingsChildOverlay: func() bool { return false },
			},
		},
		SessionPopoutHost: SessionPopoutHost{
			OpenSession: func(string) {},
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			CleanupPanelTab: func(tab *state.PanelTab) {
				if tab != nil {
					cleaned = append(cleaned, tab.Id)
				}
			},
			PanelTabNeedsCloseConfirm: func(*state.PanelTab) bool { return false },
		},
	}

	// 1. 弹出与停靠 Git 标签页保留原 tab.Id，不触发 CleanupPanelTab。
	gitTab := &state.PanelTab{Id: 31, Kind: state.PanelGit, Git: &state.GitPanelState{Cwd: "/repo"}}
	a.Panels.PanelTabs = []*state.PanelTab{gitTab}
	a.Panels.ActivePanelTabID = gitTab.Id
	PopoutPanelTab(a, h, gitTab.Id)
	if len(cleaned) != 0 || len(a.Panels.PanelWindows) != 1 {
		t.Fatalf("弹出标签页不应触发 CleanupPanelTab：cleaned=%v windows=%d", cleaned, len(a.Panels.PanelWindows))
	}
	DockPanelWindow(a, h, a.Panels.PanelWindows[0])
	if len(cleaned) != 0 || len(a.Panels.PanelTabs) != 1 || a.Panels.PanelTabs[0].Id != 31 {
		t.Fatalf("停靠收回标签页不应触发 CleanupPanelTab：cleaned=%v tabs=%+v", cleaned, a.Panels.PanelTabs)
	}

	// 2. 再次弹出后由系统原生关闭窗口触发一次 CleanupPanelTab。
	PopoutPanelTab(a, h, gitTab.Id)
	wins[len(wins)-1].Close()
	if len(cleaned) != 1 || cleaned[0] != 31 {
		t.Fatalf("弹出窗原生关闭应触发一次 CleanupPanelTab(31)，got=%v", cleaned)
	}

	// 3. 程序主动 ClosePanelWindow(cleanup=true) 即便连带触发 OnClosed 也只清理一次。
	cleaned = nil
	gitTab2 := &state.PanelTab{Id: 32, Kind: state.PanelGit, Git: &state.GitPanelState{Cwd: "/repo"}}
	a.Panels.PanelTabs = []*state.PanelTab{gitTab2}
	PopoutPanelTab(a, h, gitTab2.Id)
	ClosePanelWindow(a, h, a.Panels.PanelWindows[0], true)
	if len(cleaned) != 1 || cleaned[0] != 32 {
		t.Fatalf("ClosePanelWindow(cleanup=true) 应只触发一次 CleanupPanelTab(32)，got=%v", cleaned)
	}

	// 4. 删除当前会话时，即便 PanelTabs 尚未同步进 SessionPanels，也能清理全部标签且不重复。
	cleaned = nil
	liveTab := &state.PanelTab{Id: 33, Kind: state.PanelGit, Git: &state.GitPanelState{Cwd: "/repo"}}
	a.Panels.PanelTabs = []*state.PanelTab{liveTab}
	CleanupSessionPanels(a, h, "s1")
	if len(cleaned) != 1 || cleaned[0] != 33 {
		t.Fatalf("CleanupSessionPanels 应清理当前会话未回写标签 33，got=%v", cleaned)
	}
}

type stubWindowPanelRefresher struct {
	rebindDirs   []string
	gitCwds      []string
	previewPaths []string
}

func (s *stubWindowPanelRefresher) RebindFilesPanel(_ *state.FilesPanelState, cwd string, _ []string, _ bool) {
	s.rebindDirs = append(s.rebindDirs, cwd)
}

func (s *stubWindowPanelRefresher) RefreshGitPanel(st *state.GitPanelState) {
	if st != nil {
		s.gitCwds = append(s.gitCwds, st.Cwd)
	}
}

func (s *stubWindowPanelRefresher) RefreshPreviewIfChanged(st *state.PreviewPanelState) {
	if st != nil {
		s.previewPaths = append(s.previewPaths, st.Path)
	}
}

var _ state.PanelRefresher = (*stubWindowPanelRefresher)(nil)

func TestPanelPopoutAndRestoreUsePanelRefresher(t *testing.T) {
	repoDir := t.TempDir()
	previewPath := filepath.Join(repoDir, "doc.md")
	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		CurrentID: "s-ref",
		RT:        rt,
		Prefs: state.Preferences{
			PanelSessions: map[string]state.SavedPanelState{
				"s-ref": {
					Open: true,
					Tabs: []state.SavedPanelTab{
						{Kind: string(state.PanelFiles), Dir: repoDir},
						{Kind: string(state.PanelGit), Dir: repoDir},
					},
				},
			},
		},
	}

	// Panels 为 nil 时恢复面板与弹出窗获焦均不得 panic。
	RestoreSessionPanelState(a, &Host{}, "s-ref")
	a.Panels.SessionPanels = map[string]*state.SessionPanelState{}

	refresher := &stubWindowPanelRefresher{}
	h := &Host{
		PanelPopoutContentHost: PanelPopoutContentHost{
			Panels: refresher,
		},
	}
	RestoreSessionPanelState(a, h, "s-ref")
	if len(refresher.rebindDirs) != 1 || refresher.rebindDirs[0] != repoDir {
		t.Fatalf("恢复文件面板应调用 Panels.RebindFilesPanel，got=%v", refresher.rebindDirs)
	}
	if len(refresher.gitCwds) != 1 || refresher.gitCwds[0] != repoDir {
		t.Fatalf("恢复 Git 面板应调用 Panels.RefreshGitPanel，got=%v", refresher.gitCwds)
	}

	win := &racePopoutWin{}
	pw := &state.PanelPopoutWindow{
		Id:             9,
		OwnerSessionID: "s-ref",
		Tab: &state.PanelTab{
			Id:      99,
			Kind:    state.PanelPreview,
			Preview: &state.PreviewPanelState{Path: previewPath},
		},
		Win: win,
	}
	newView(a, &Host{}).attachPanelPopoutFocus(pw, win)
	win.SetFocused(true)

	win2 := &racePopoutWin{}
	pw.Win = win2
	newView(a, h).attachPanelPopoutFocus(pw, win2)
	win2.SetFocused(true)
	if len(refresher.previewPaths) != 1 || refresher.previewPaths[0] != previewPath {
		t.Fatalf("预览弹出窗获焦应调用 Panels.RefreshPreviewIfChanged，got=%v", refresher.previewPaths)
	}
}

func TestSessionPopoutReopenLateOnClosedDoesNotKillNewWindowScope(t *testing.T) {
	var queued []func()
	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				queued = append(queued, fn)
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	var wins []*hookablePanelPopoutWin
	a := &state.App{
		CurrentID: "s-main",
		RT:        rt,
		Panels: state.PanelHostState{
			SessionWindows: map[string]*state.SessionPopoutWindow{},
		},
	}
	a.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		w := &hookablePanelPopoutWin{}
		wins = append(wins, w)
		return w
	}
	h := &Host{
		SessionPopoutHost: SessionPopoutHost{
			ShowSession:      func(string) {},
			SessionTitleByID: func(string) string { return "重开会话" },
		},
	}

	const sid = "s-reopen"
	winID := state.SessionWindowID(sid)
	OpenSessionWindow(a, h, sid)
	sw1 := a.Panels.SessionWindows[sid]
	if sw1 == nil || sw1.Scope == nil {
		t.Fatal("首次打开独立会话窗应创建 WindowScope")
	}

	// 同步关闭旧窗（其 OnClosed 投递到 queued 尚未执行），立即重开同会话新窗并在新窗打开 Cmd+K 与灯箱。
	CloseSessionWindow(a, sid)
	OpenSessionWindow(a, h, sid)
	sw2 := a.Panels.SessionWindows[sid]
	if sw2 == nil || sw2 == sw1 || sw2.Scope == nil || sw2.Scope == sw1.Scope {
		t.Fatal("重开同会话独立窗应分配全新的 SessionPopoutWindow 与 WindowScope")
	}
	sw2.Scope.CmdK.Open = true
	sw2.Scope.OpenImageLightbox(winID, []state.LightboxImage{{Title: "new.png", Path: "new.png"}}, 0)

	// 回放旧窗 sw1 晚到的 OnClosed PostUI 回调：绝不得误杀或清空新窗 sw2 的 WindowScope。
	if len(queued) == 0 {
		t.Fatal("关闭旧窗应产生待执行的异步 OnClosed 回调")
	}
	for _, fn := range queued {
		fn()
	}
	if got := a.Window(winID); got != sw2.Scope {
		t.Fatalf("旧窗晚到 OnClosed 不得销毁重开的新 WindowScope：got=%p want=%p", got, sw2.Scope)
	}
	if !sw2.Scope.CmdK.Open || sw2.Scope.Lightbox.Active == nil {
		t.Fatalf("旧窗晚到 OnClosed 不得误关新窗浮层或灯箱：cmdk=%v lb=%v", sw2.Scope.CmdK.Open, sw2.Scope.Lightbox.Active)
	}
	if a.Panels.SessionWindows[sid] != sw2 {
		t.Fatal("旧窗晚到 OnClosed 不得删除新窗表项")
	}
}
