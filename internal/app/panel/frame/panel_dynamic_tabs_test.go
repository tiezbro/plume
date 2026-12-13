package frame

import (
	"context"
	"fmt"
	"plume/internal/ui/tokens/theme"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type stubDynamicPanelPlugin struct {
	id           string
	specs        []stateplugins.PluginPanelSpec
	reqs         []stateplugins.PanelBodyReq
	cleaned      []string
	consumeEsc   bool
	consumeCalls int
	deactivated  int
}

func (p *stubDynamicPanelPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             p.id,
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubDynamicPanelPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubDynamicPanelPlugin) Deactivate(context.Context) error {
	p.deactivated++
	return nil
}
func (p *stubDynamicPanelPlugin) PanelSpecs(locales.Messages) []stateplugins.PluginPanelSpec {
	return p.specs
}
func (p *stubDynamicPanelPlugin) BuildPanelBody(_ locales.Messages, req stateplugins.PanelBodyReq) {
	p.reqs = append(p.reqs, req)
	label := fmt.Sprintf("插件面板:%s:%s:%s", req.Kind, req.SessionID, req.CWD)
	ui.Column().Key(fmt.Sprintf("stub-body-%d", req.TabID)).Style(
		s.Grow(1), s.Width(s.Fill), s.Padding(8),
	).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.TextColor(theme.Peek().Ink), s.SingleLine(true))
	})
}
func (p *stubDynamicPanelPlugin) CleanupPanelTab(tabID int, kind string) {
	p.cleaned = append(p.cleaned, fmt.Sprintf("%d:%s", tabID, kind))
}
func (p *stubDynamicPanelPlugin) PanelConsumesEscape(int, string) bool {
	p.consumeCalls++
	return p.consumeEsc
}

func TestDynamicPluginPanelTabsLifecycleAndGracefulDisable(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubDynamicPanelPlugin{
		id: "plume.test-dynamic-panels",
		specs: []stateplugins.PluginPanelSpec{
			{
				Kind:         "subagents",
				Title:        "子智能体",
				Description:  "管理后台子智能体对话",
				Icon:         icons.Sparkles,
				ShortcutHint: "⌘ ⇧ A",
				Multiple:     false,
				Order:        10,
			},
			{
				Kind:        "side-chat",
				Title:       "侧边聊天",
				Description: "并发开启多标签侧边提问",
				Icon:        icons.MessagesSquare,
				Multiple:    true,
				Order:       20,
			},
		},
		consumeEsc: true,
	}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		CurrentID: "sess-right",
		Prefs:     state.Preferences{PanelWidth: 380},
		Sessions: []session.Summary{
			{ID: "sess-left", Title: "左会话", CWD: "/tmp/left"},
			{ID: "sess-right", Title: "右会话", CWD: "/tmp/right"},
		},
		Panels: state.PanelHostState{
			PanelOpen:        true,
			PanelTabs:        []*state.PanelTab{{Id: 1, Kind: state.PanelStart}},
			ActivePanelTabID: 1,
			NextPanelTabID:   1,
		},
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	a.EnsureSplitStage().OpenSplit("sess-left", "sess-right", 1280)
	h := &Host{
		SyncCurrentSessionPanelPersistence: func() {},
		PopoutPanelTab:                     func(int) {},
	}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	popoutTabSig := ui.NewSignal[*state.PanelTab](nil)
	localeReady := ui.NewSignal(false)

	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Show(localeReady, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(popoutTabSig.Get, func(popTab *state.PanelTab) {
					if popTab != nil {
						BuildSinglePanelTabContent(a, h, popTab, 0)
						return
					}
					BuildPanel(a, h, 380, 1, 0, true, false, 10)
				})
			})
		})
	}, 420, 640)
	tester.SetLocale("zh-Hans")
	localeReady.Set(true)

	// 1. 开始页自动列出插件注册的动态面板。
	tester.Frame()
	if !tester.HasText("子智能体") || !tester.HasText("侧边聊天") {
		t.Fatalf("开始页应列出插件动态面板，实际画面=%q", tester.Texts())
	}

	// 2. 打开单实例插件面板 subagents：替换开始页，显式收到激活舞台会话 sess-right 及 CWD/尺寸，不隐式误用 a.CurrentID。
	LaunchPanelKind(a, h, state.PanelTabKind("subagents"))
	tester.Frame()
	tester.Frame()
	tab := a.ActivePanelTab()
	if tab == nil || tab.Kind != state.PanelTabKind("subagents") {
		t.Fatalf("应激活 subagents 标签，实际 %+v", tab)
	}
	if gotLabel := PanelTabLabelFor(tab, locales.In("zh-Hans")); gotLabel != "子智能体" {
		t.Fatalf("PanelTabLabelFor 应返回插件标题，got=%q", gotLabel)
	}
	if gotIcon := PanelTabIcon(tab); gotIcon != icons.Sparkles {
		t.Fatalf("PanelTabIcon 应返回插件图标 Sparkles")
	}
	if len(plug.reqs) == 0 {
		t.Fatal("BuildPanelBody 应被调用")
	}
	lastReq := plug.reqs[len(plug.reqs)-1]
	if lastReq.SessionID != "sess-right" || lastReq.CWD != "/tmp/right" || lastReq.PanelW <= 0 || lastReq.PanelH <= 0 || lastReq.Popout {
		t.Fatalf("BuildPanelBody 应收到显式 SessionID/CWD/尺寸与 Popout=false，got=%+v", lastReq)
	}
	if !tester.HasText("插件面板:subagents:sess-right:/tmp/right") {
		t.Fatalf("插件面板内容未渲染，画面=%q", tester.Texts())
	}

	// 3. 验证 PanelConsumesEscape 派发至插件。
	escConsumed := PanelConsumesEscape(a)
	if !escConsumed || plug.consumeCalls == 0 {
		t.Fatalf("PanelConsumesEscape 应派发至对应插件，consumed=%v calls=%d", escConsumed, plug.consumeCalls)
	}

	// 4. 多实例面板 side-chat 可打开多个标签；单实例 subagents 再次启动只聚焦不重复新建。
	LaunchPanelKind(a, h, state.PanelTabKind("subagents"))
	tester.Frame()
	if len(a.Panels.PanelTabs) != 1 {
		t.Fatalf("单实例插件面板不应重复新建标签，count=%d", len(a.Panels.PanelTabs))
	}
	LaunchPanelKind(a, h, state.PanelTabKind("side-chat"))
	tester.Frame()
	LaunchPanelKind(a, h, state.PanelTabKind("side-chat"))
	tester.Frame()
	if len(a.Panels.PanelTabs) != 3 {
		t.Fatalf("多实例插件面板应允许打开多个标签，count=%d", len(a.Panels.PanelTabs))
	}

	// 5. 关闭一个 side-chat 标签时应触发 CleanupPanelTab(tabID, kind)。
	closingID := a.Panels.PanelTabs[2].Id
	ForceClosePanelTab(a, h, closingID)
	tester.Frame()
	if len(plug.cleaned) != 1 || plug.cleaned[0] != fmt.Sprintf("%d:side-chat", closingID) {
		t.Fatalf("关闭插件标签应触发 CleanupPanelTab，got=%v", plug.cleaned)
	}

	// 6. 验证独立弹出窗（Popout=true）显式透传 OwnerSessionID。
	pwTab := a.Panels.PanelTabs[0]
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{{Id: 1, OwnerSessionID: "sess-left", Tab: pwTab}}
	popoutTabSig.Set(pwTab)
	tester.Frame()
	popReq := plug.reqs[len(plug.reqs)-1]
	if !popReq.Popout || popReq.SessionID != "sess-left" || popReq.CWD != "/tmp/left" {
		t.Fatalf("Popout 面板应传 Popout=true 与 OwnerSessionID，got=%+v", popReq)
	}
	popoutTabSig.Set(nil)
	a.Panels.PanelWindows = nil
	tester.Frame()

	// 7. 内建面板（终端/文件/Git/Trace）零回归验证。
	termTab := &state.PanelTab{Id: 99, Kind: state.PanelTerminal, Number: 1}
	if PanelTabIcon(termTab) != icons.SquareTerminal {
		t.Fatal("内建终端面板图标不应回归")
	}
	if got := PanelTabLabelFor(&state.PanelTab{Id: 100, Kind: state.PanelGit}, locales.In("zh-Hans")); got != "Git" {
		t.Fatalf("内建 Git 面板标题不应回归，got=%q", got)
	}

	// 8. 热停用插件后：已打开的动态插件标签应优雅退场，不 panic、不回落终端。
	if err := reg.SetEnabled(plug.id, false, func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}
	FlushPendingPanelHeaderActions(a, h)
	tester.Frame()
	tester.Frame()
	if len(a.Panels.PanelTabs) != 0 || a.Panels.PanelOpen {
		t.Fatalf("插件热停用后所有动态标签应平滑退场并收起空面板：tabs=%d open=%v", len(a.Panels.PanelTabs), a.Panels.PanelOpen)
	}
	if tester.HasText("插件面板:") {
		t.Fatalf("停用后不应残留插件面板内容，画面=%q", tester.Texts())
	}

	// 直接调用 BuildSinglePanelTabContent 渲染已停用插件的游离标签也必须零 panic、不启动终端。
	orphan := &state.PanelTab{Id: 200, Kind: state.PanelTabKind("subagents"), Title: "子智能体"}
	popoutTabSig.Set(orphan)
	tester.Frame()
	if orphan.Term != nil {
		t.Fatal("已停用插件标签绝不能错误回落为终端面板")
	}
	assertNoReactiveIssues(t, tester)
}
