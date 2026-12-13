package rail

import (
	"context"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type stubRailPlugin struct {
	badgesBySession map[string][]stateplugins.SidebarBadge
	interceptedSID  string
	interceptedMods ui.Modifiers
	interceptCount  int
}

func (p *stubRailPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-rail",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubRailPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubRailPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubRailPlugin) SessionBadges(req stateplugins.SidebarSessionReq, _ locales.Messages) []stateplugins.SidebarBadge {
	return p.badgesBySession[req.SessionID]
}
func (p *stubRailPlugin) SessionMenuItems(stateplugins.SidebarSessionReq, locales.Messages) []stateplugins.SidebarMenuItem {
	return nil
}
func (p *stubRailPlugin) InterceptSessionClick(sessionID string, mods ui.Modifiers) bool {
	if mods&(ui.Cmd|ui.Alt) != 0 {
		p.interceptedSID = sessionID
		p.interceptedMods = mods
		p.interceptCount++
		return true
	}
	return false
}

func TestSidebarRowInterceptClickAndBadges(t *testing.T) {
	reg := stateplugins.NewRegistry()
	stub := &stubRailPlugin{
		badgesBySession: map[string][]stateplugins.SidebarBadge{
			"s2": {{Key: "right", Label: "R"}},
		},
	}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	var opened []string
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s1", Title: "会话一", MessageCount: 1, UpdatedAt: time.Now().UnixMilli()},
			{ID: "s2", Title: "会话二", MessageCount: 1, UpdatedAt: time.Now().UnixMilli()},
		},
		CurrentID:   "s1",
		SessionList: sidebarsess.NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	ctrl := a.EnsureSplitStage()
	ctrl.OpenSplit("s1", "s2", 1200)
	ctrl.SelectSession("s2", "s1")
	sessHost := &sidebarsess.Host{
		HasPendingApprovalForSession: func(string) bool { return false },
		HasAnyOverlayOpen:            func() bool { return false },
	}
	h := &Host{
		Sessions:                      sessHost,
		OpenSession:                   func(sid string) { opened = append(opened, sid) },
		IsSessionHighlightedInSidebar: func(sid string) bool { return sid == a.CurrentID },
	}

	nodes := []state.SessionTreeNode{
		{Summary: a.Sessions[0]},
		{Summary: a.Sessions[1]},
	}
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(260), s.Height(320), s.Padding(8)).Children(func() {
			BuildSessionTreeNodes(a, h, "sess-", "", nodes, []string{"s1", "s2"}, false, time.Now())
		})
	}, 320, 360)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 仅 s2 配置了角标 "R"，验证紧凑角标正确渲染。
	if !tester.HasText("R") {
		t.Fatalf("应渲染侧栏语义角标 R，实际文本：%q", tester.Texts())
	}

	// 2. Cmd+Click 命中 InterceptSidebarClick 短路常规 OpenSession。
	tester.HoldModifiers(ui.Cmd)
	err := tester.Click("会话二")
	tester.HoldModifiers(0)
	if err != nil {
		t.Fatalf("Cmd+Click 会话二失败: %v", err)
	}
	tester.Frame()
	if stub.interceptCount != 1 || stub.interceptedSID != "s2" || stub.interceptedMods&ui.Cmd == 0 {
		t.Fatalf("Cmd+Click 应被插件拦截：count=%d sid=%q mods=%v", stub.interceptCount, stub.interceptedSID, stub.interceptedMods)
	}
	if len(opened) != 0 {
		t.Fatalf("插件拦截点击后不应触发常规 OpenSession，实际 opened=%v", opened)
	}

	// 3. Alt+Click 同样被拦截。
	tester.HoldModifiers(ui.Alt)
	err = tester.Click("会话二")
	tester.HoldModifiers(0)
	if err != nil {
		t.Fatalf("Alt+Click 会话二失败: %v", err)
	}
	tester.Frame()
	if stub.interceptCount != 2 || stub.interceptedMods&ui.Alt == 0 || len(opened) != 0 {
		t.Fatalf("Alt+Click 应被插件拦截且不走 OpenSession：count=%d opened=%v", stub.interceptCount, opened)
	}

	// 4. 普通左键点击未被拦截，正常走 OpenSession。
	if err := tester.Click("会话二"); err != nil {
		t.Fatalf("普通点击会话二失败: %v", err)
	}
	tester.Frame()
	if len(opened) != 1 || opened[0] != "s2" {
		t.Fatalf("普通点击应走 OpenSession(\"s2\")，实际 opened=%v", opened)
	}

	// 5. 清空角标后零角标节点渲染（单屏无插件零变化）。
	stub.badgesBySession = nil
	a.Signals.Notify(kit.DomainSidebar, kit.DomainPlugins)
	tester.Frame()
	if tester.HasText("R") {
		t.Fatalf("无角标时不应残留旧角标文本，实际：%q", tester.Texts())
	}
	assertCleanRailSignals(t, tester)
}
