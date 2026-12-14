// panel_dynamic_tabs_test.go 验证动态插件面板标签生命周期、多实例/单实例策略、Popout 透传与热停用退场。
package frame

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type testDynamicPanelSlots struct {
	enabled      bool
	specs        []stateplugins.PluginPanelSpec
	reqs         []stateplugins.PanelBodyReq
	cleaned      []string
	consumeEsc   bool
	consumeCalls int
}

func (p *testDynamicPanelSlots) pluginSlotsHost() PluginSlotsHost {
	return PluginSlotsHost{
		PluginPanelSpecs: func(locales.Messages) []stateplugins.PluginPanelSpec {
			if !p.enabled {
				return nil
			}
			return p.specs
		},
		HasPluginPanelKind: func(kind string) bool {
			if !p.enabled {
				return false
			}
			for _, spec := range p.specs {
				if spec.Kind == kind {
					return true
				}
			}
			return false
		},
		BuildPluginPanelBody: func(_ locales.Messages, req stateplugins.PanelBodyReq) {
			p.reqs = append(p.reqs, req)
			label := fmt.Sprintf("插件面板:%s:%s:%s", req.Kind, req.SessionID, req.CWD)
			ui.Column().Key(fmt.Sprintf("stub-body-%d", req.TabID)).Style(
				s.Grow(1), s.Width(s.Fill), s.Padding(8),
			).Children(func() {
				ui.Text(label).Style(s.FontSize(13), s.TextColor(theme.Peek().Ink), s.SingleLine(true))
			})
		},
		CleanupPanelTab: func(tabID int, kind string) {
			p.cleaned = append(p.cleaned, fmt.Sprintf("%d:%s", tabID, kind))
		},
		PanelConsumesEscape: func(int, string) bool {
			p.consumeCalls++
			return p.consumeEsc
		},
	}
}

func TestDynamicPluginPanelTabsLifecycleAndGracefulDisable(t *testing.T) {
	plug := &testDynamicPanelSlots{
		enabled: true,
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

	a := &state.App{
		DataDir:   t.TempDir(),
		CurrentID: "sess-right",
		Prefs:     state.Preferences{PanelWidth: 380},
		Sessions: []session.Summary{
			{ID: "sess-left", Title: "左会话", CWD: "/tmp/left"},
			{ID: "sess-right", Title: "右会话", CWD: "/tmp/right"},
		},
		RT: &state.Runtime{},
	}
	a.EnsureSplitStage().OpenSplit("sess-left", "sess-right", 1280)
	h := &Host{
		PluginSlotsHost: plug.pluginSlotsHost(),
		PopoutPanelTab:  func(int) {},
	}
	ctrl := NewController(a, h)
	if _, ok := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true}); !ok {
		t.Fatal("打开初始开始页失败")
	}

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	popoutTabSig := ui.NewSignal(statewf.PanelTabRef{})
	localeReady := ui.NewSignal(false)

	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Show(localeReady, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(popoutTabSig.Get, func(popTab statewf.PanelTabRef) {
					if popTab.Valid() {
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
	tab, ok := ctrl.ActiveTab()
	if !ok || tab.Kind != "subagents" {
		t.Fatalf("应激活 subagents 标签，实际 %+v ok=%v", tab, ok)
	}
	if gotLabel := TabLabelFor(a, h, tab, locales.In("zh-Hans")); gotLabel != "子智能体" {
		t.Fatalf("TabLabelFor 应返回插件标题，got=%q", gotLabel)
	}
	if gotIcon := TabIconFor(a, h, tab); gotIcon != icons.Sparkles {
		t.Fatalf("TabIconFor 应返回插件图标 Sparkles")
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

	// 3. 验证 PanelConsumesEscapeWithHost 派发至插件。
	escConsumed := PanelConsumesEscapeWithHost(a, h)
	if !escConsumed || plug.consumeCalls == 0 {
		t.Fatalf("PanelConsumesEscapeWithHost 应派发至对应插件，consumed=%v calls=%d", escConsumed, plug.consumeCalls)
	}

	// 4. 多实例面板 side-chat 可打开多个标签；单实例 subagents 再次启动只聚焦不重复新建。
	LaunchPanelKind(a, h, state.PanelTabKind("subagents"))
	tester.Frame()
	if snap := ctrl.LayoutSnapshot("sess-right"); len(snap.Tabs) != 1 {
		t.Fatalf("单实例插件面板不应重复新建标签，count=%d", len(snap.Tabs))
	}
	LaunchPanelKind(a, h, state.PanelTabKind("side-chat"))
	tester.Frame()
	LaunchPanelKind(a, h, state.PanelTabKind("side-chat"))
	tester.Frame()
	snap3 := ctrl.LayoutSnapshot("sess-right")
	if len(snap3.Tabs) != 3 {
		t.Fatalf("多实例插件面板应允许打开多个标签，count=%d", len(snap3.Tabs))
	}

	// 5. 关闭一个 side-chat 标签时应触发 CleanupPanelTab(tabID, kind)。
	closingID := snap3.Tabs[2].ID
	ForceClosePanelTab(a, h, closingID)
	tester.Frame()
	if len(plug.cleaned) != 1 || plug.cleaned[0] != fmt.Sprintf("%d:side-chat", closingID) {
		t.Fatalf("关闭插件标签应触发 CleanupPanelTab，got=%v", plug.cleaned)
	}

	// 6. 验证独立弹出窗（Popout=true）显式透传 OwnerSessionID。
	leftRef, ok := ctrl.Open(OpenRequest{
		Scope:     statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-left"},
		Kind:      state.PanelTabKind("subagents"),
		OpenPanel: false,
	})
	if !ok {
		t.Fatal("打开左会话插件标签失败")
	}
	popRef, ok := ctrl.Detach(leftRef.ID, "panel-pop-left")
	if !ok {
		t.Fatal("弹出左会话插件标签失败")
	}
	popoutTabSig.Set(popRef)
	tester.Frame()
	popReq := plug.reqs[len(plug.reqs)-1]
	if !popReq.Popout || popReq.SessionID != "sess-left" || popReq.CWD != "/tmp/left" {
		t.Fatalf("Popout 面板应传 Popout=true 与 OwnerSessionID，got=%+v", popReq)
	}
	popoutTabSig.Set(statewf.PanelTabRef{})
	ctrl.Close(popRef.ID, true)
	tester.Frame()

	// 7. 内建面板（终端/文件/Git/Trace）零回归验证。
	termRef := statewf.PanelTabRef{ID: 99, Kind: string(state.PanelTerminal)}
	if TabIconFor(a, h, termRef) != icons.SquareTerminal {
		t.Fatal("内建终端面板图标不应回归")
	}
	if got := TabLabelFor(a, h, statewf.PanelTabRef{ID: 100, Kind: string(state.PanelGit)}, locales.In("zh-Hans")); got != "Git" {
		t.Fatalf("内建 Git 面板标题不应回归，got=%q", got)
	}

	// 8. 热停用插件后：已打开的动态插件标签应优雅退场，不 panic、不回落终端。
	plug.enabled = false
	FlushPendingPanelHeaderActions(a, h)
	tester.Frame()
	tester.Frame()
	if snap := ctrl.LayoutSnapshot("sess-right"); len(snap.Tabs) != 0 || ctrl.IsPanelOpen() {
		t.Fatalf("插件热停用后所有动态标签应平滑退场并收起空面板：tabs=%d open=%v", len(snap.Tabs), ctrl.IsPanelOpen())
	}
	if tester.HasText("插件面板:") {
		t.Fatalf("停用后不应残留插件面板内容，画面=%q", tester.Texts())
	}

	// 直接调用 BuildSinglePanelTabContent 渲染已停用插件的游离标签也必须零 panic、不启动终端。
	orphan := statewf.PanelTabRef{ID: 200, Kind: "subagents"}
	popoutTabSig.Set(orphan)
	tester.Frame()
	if terminal.HasLiveTerminal(h.Terminal, orphan.ID) {
		t.Fatal("已停用插件标签绝不能错误回落为终端面板")
	}
	assertNoReactiveIssues(t, tester)
}
