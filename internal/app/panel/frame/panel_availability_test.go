// panel_availability_test.go 回归验证新对话与已有会话/项目四象限下的右侧面板目录过滤、快捷键拦截、动态标题/未读点与关闭确认钩子。
package frame

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

type testAvailabilitySlots struct {
	specs            []stateplugins.PluginPanelSpec
	metaByTab        map[int]stateplugins.PanelTabMeta
	interceptClose   bool
	interceptedTabID int
	confirmFn        func()
	overlayRendered  int
}

func (p *testAvailabilitySlots) pluginSlotsHost() PluginSlotsHost {
	return PluginSlotsHost{
		PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
			return p.specs
		},
		HasPluginPanelKind: func(kind string) bool {
			for _, spec := range p.specs {
				if spec.Kind == kind {
					return true
				}
			}
			return false
		},
		BuildPluginPanelBody: func(_ locales.Messages, req stateplugins.PanelBodyReq) {
			ui.Column().Key(fmt.Sprintf("avail-body-%d", req.TabID)).Style(
				s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Text(fmt.Sprintf("body:%s:%d:shown=%v", req.Kind, req.TabID, req.Shown)).Style(
					s.FontSize(13), s.TextColor(theme.Peek().Ink),
				)
			})
		},
		PanelTabMeta: func(tabID int, _ string, _ locales.Messages) (stateplugins.PanelTabMeta, bool) {
			meta, ok := p.metaByTab[tabID]
			return meta, ok
		},
		InterceptClosePanelTab: func(tabID int, _ string, confirmClose func()) bool {
			if !p.interceptClose {
				return false
			}
			p.interceptedTabID = tabID
			p.confirmFn = confirmClose
			return true
		},
		BuildPluginPanelOverlays: func(_ locales.Messages) {
			if p.interceptedTabID != 0 {
				p.overlayRendered++
				ui.Text("confirm-overlay-visible").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
			}
		},
	}
}

func TestPanelAvailabilityMatchesElectronAcrossSessionAndCWDMatrix(t *testing.T) {
	plug := &testAvailabilitySlots{
		specs: []stateplugins.PluginPanelSpec{
			{
				Kind:        "side-chat",
				Title:       "侧边聊天",
				Description: "围绕当前对话聊一聊，不进这个对话",
				Icon:        icons.MessagesSquare,
				Multiple:    true,
				Order:       30,
				Available:   func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
			},
			{
				Kind:        "subagents",
				Title:       "子 Agent",
				Description: "查看后台子智能体运行进度",
				Icon:        icons.Layers,
				Multiple:    false,
				Order:       31,
				Available:   func(ctx stateplugins.PanelAvailabilityContext) bool { return ctx.Session },
			},
		},
		metaByTab: map[int]stateplugins.PanelTabMeta{},
	}

	projDir := t.TempDir()
	a := &state.App{
		DataDir:  t.TempDir(),
		Prefs:    state.Preferences{PanelWidth: 420},
		Projects: []project.Project{{ID: "p1", Name: "Demo", Path: projDir}},
		Sessions: []session.Summary{
			{ID: "s-noproj", Title: "散聊"},
			{ID: "s-proj", Title: "项目会话", ProjectID: "p1", CWD: projDir},
		},
		RT: &state.Runtime{},
	}
	h := &Host{
		PluginSlotsHost: plug.pluginSlotsHost(),
		PopoutPanelTab:  func(int) {},
	}
	ctrl := NewController(a, h)
	if _, ok := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true}); !ok {
		t.Fatal("打开草稿开始页失败")
	}

	p := kit.PlumePalette(true, state.AccentPresets[0].Color, 1.0)
	localeReady := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Show(localeReady, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildPanel(a, h, 420, 1, 0, true, false, 10)
			})
			BuildDiagnosticsOverlays(a, h)
		})
	}, 420, 620)
	tester.SetLocale("zh-Hans")
	localeReady.Set(true)

	// 1. 新对话 + 无项目（Session=false, CWD=""）：仅展示终端；Git/项目文件/后台任务/调用轨迹/换肤工坊/侧边聊天/子 Agent 全部隐藏。
	tester.Frame()
	for _, shown := range []string{"终端"} {
		if !tester.HasText(shown) {
			t.Fatalf("无项目新对话开始页应显示 %q，texts=%q", shown, tester.Texts())
		}
	}
	for _, hidden := range []string{"Git", "项目文件", "后台任务", "调用轨迹", "换肤工坊", "侧边聊天", "子 Agent"} {
		if tester.HasText(hidden) {
			t.Fatalf("无项目新对话开始页不应显示 %q，texts=%q", hidden, tester.Texts())
		}
	}
	if dir := os.Getenv("PLUME_DUMP_VISUAL_DIR"); dir != "" {
		dumpPNG(t, filepath.Join(dir, "start_new_chat_no_project.png"), tester.Image())
	}

	// 快捷键/直接启动不可用面板不得打开残缺标签。
	for _, blocked := range []state.PanelTabKind{state.PanelGit, state.PanelFiles, state.PanelTasks, state.PanelTrace, state.PanelTabKind("side-chat"), state.PanelTabKind("subagents")} {
		TogglePanelKindShortcut(a, h, blocked)
		if cur, ok := ctrl.ActiveTab(); !ok || cur.Kind != string(state.PanelStart) {
			t.Fatalf("无项目新对话不应通过快捷键打开不可用面板 %q，当前=%+v ok=%v", blocked, cur, ok)
		}
	}

	// 2. 新对话 + 已选项目（Session=false, CWD=projDir）：新增展示 Git，其余需会话面板与已改弹窗的换肤工坊仍隐藏。
	a.Prefs.SelectedProjectID = "p1"
	a.Signals.Notify(kit.DomainPanel)
	tester.Frame()
	for _, shown := range []string{"Git", "终端"} {
		if !tester.HasText(shown) {
			t.Fatalf("项目内新对话开始页应显示 %q，texts=%q", shown, tester.Texts())
		}
	}
	for _, hidden := range []string{"项目文件", "后台任务", "调用轨迹", "换肤工坊", "侧边聊天", "子 Agent"} {
		if tester.HasText(hidden) {
			t.Fatalf("项目内新对话开始页不应显示 %q，texts=%q", hidden, tester.Texts())
		}
	}
	if dir := os.Getenv("PLUME_DUMP_VISUAL_DIR"); dir != "" {
		dumpPNG(t, filepath.Join(dir, "start_new_chat_in_project.png"), tester.Image())
	}

	// 3. 已有无项目会话（Session=true, CWD=""）：展示终端/后台任务/调用轨迹/侧边聊天/子 Agent；Git、项目文件与换肤工坊隐藏。
	a.Prefs.SelectedProjectID = ""
	a.CurrentID = "s-noproj"
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-noproj"})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	a.Signals.Notify(kit.DomainPanel)
	tester.Frame()
	for _, shown := range []string{"终端", "后台任务", "调用轨迹", "侧边聊天", "子 Agent"} {
		if !tester.HasText(shown) {
			t.Fatalf("无项目已有会话开始页应显示 %q，texts=%q", shown, tester.Texts())
		}
	}
	for _, hidden := range []string{"Git", "项目文件", "换肤工坊"} {
		if tester.HasText(hidden) {
			t.Fatalf("无项目已有会话开始页不应显示 %q，texts=%q", hidden, tester.Texts())
		}
	}

	// 4. 已有项目会话（Session=true, CWD=projDir）：全部 7 个侧边面板均可用，换肤工坊已改为弹窗不再出现在侧边面板目录。
	a.CurrentID = "s-proj"
	ctrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-proj"})
	_, _ = ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	a.Signals.Notify(kit.DomainPanel)
	tester.Frame()
	for _, shown := range []string{"Git", "项目文件", "终端", "后台任务", "调用轨迹", "侧边聊天", "子 Agent"} {
		if !tester.HasText(shown) {
			t.Fatalf("项目内已有会话开始页应显示全部面板，缺少 %q，texts=%q", shown, tester.Texts())
		}
	}
	if tester.HasText("换肤工坊") {
		t.Fatalf("换肤工坊已移出侧边面板，开始页不应显示「换肤工坊」，texts=%q", tester.Texts())
	}

	LaunchPanelKind(a, h, state.PanelTabKind("side-chat"))
	sideTab, ok := ctrl.ActiveTab()
	if !ok || sideTab.Kind != "side-chat" {
		t.Fatalf("期望打开 side-chat 顶层标签，实际=%+v ok=%v", sideTab, ok)
	}
	plug.metaByTab[sideTab.ID] = stateplugins.PanelTabMeta{Title: "排查接口耗时", Unread: true}
	a.Signals.Notify(kit.DomainPanel)
	tester.Frame()
	if dir := os.Getenv("PLUME_DUMP_VISUAL_DIR"); dir != "" {
		dumpPNG(t, filepath.Join(dir, "panel_header_toplevel_sidechat_unread.png"), tester.Image())
	}
	if !tester.HasText("排查接口耗时") {
		t.Fatalf("顶栏面板标签应展示 PanelTabMetaProvider 动态标题，texts=%q", tester.Texts())
	}

	plug.interceptClose = true
	ClosePanelTab(a, h, sideTab.ID)
	if snap := ctrl.LayoutSnapshot("s-proj"); len(snap.Tabs) != 1 || plug.interceptedTabID != sideTab.ID {
		t.Fatalf("PanelTabCloseGuard 返回 true 时应保留标签待确认，tabs=%d intercepted=%d", len(snap.Tabs), plug.interceptedTabID)
	}
	tester.Frame()
	if !tester.HasText("confirm-overlay-visible") || plug.overlayRendered == 0 {
		t.Fatalf("BuildDiagnosticsOverlays 应渲染挂起的插件关闭确认浮层，texts=%q", tester.Texts())
	}
	plug.confirmFn()
	if snap := ctrl.LayoutSnapshot("s-proj"); len(snap.Tabs) != 0 || ctrl.IsPanelOpen() {
		t.Fatalf("执行 confirmClose 回调后应关闭顶层标签并收起空面板，tabs=%d open=%v", len(snap.Tabs), ctrl.IsPanelOpen())
	}
	tester.Frame()
	assertNoReactiveIssues(t, tester)
}

func dumpPNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if img == nil {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}
