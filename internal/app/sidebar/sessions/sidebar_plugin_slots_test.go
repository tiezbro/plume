package sessions

import (
	"context"
	"sync"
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

type stubSidebarPlugin struct {
	id        string
	menuReqs  []stateplugins.SidebarSessionReq
	openInHit int
	mainHit   int
	mu        sync.Mutex
	events    []stateplugins.SessionEvent
}

func (p *stubSidebarPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             p.id,
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubSidebarPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubSidebarPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubSidebarPlugin) SessionBadges(stateplugins.SidebarSessionReq, locales.Messages) []stateplugins.SidebarBadge {
	return nil
}
func (p *stubSidebarPlugin) SessionMenuItems(req stateplugins.SidebarSessionReq, _ locales.Messages) []stateplugins.SidebarMenuItem {
	p.menuReqs = append(p.menuReqs, req)
	items := []stateplugins.SidebarMenuItem{
		{
			Key:       "custom-main",
			Placement: stateplugins.SidebarMenuMain,
			Icon:      icons.Sparkles,
			Title:     "插件主菜单动作",
			OnClick:   func() { p.mainHit++ },
		},
	}
	if !req.InTitleBar {
		items = append(items, stateplugins.SidebarMenuItem{
			Key:       "split-view",
			Placement: stateplugins.SidebarMenuOpenIn,
			Icon:      icons.Box,
			Title:     "分屏",
			OnClick:   func() { p.openInHit++ },
		})
	}
	return items
}
func (p *stubSidebarPlugin) InterceptSessionClick(string, ui.Modifiers) bool {
	return false
}
func (p *stubSidebarPlugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	p.mu.Lock()
	p.events = append(p.events, ev)
	p.mu.Unlock()
}

func TestSidebarGroupsShowsSecondaryAndStageVisibleEmptySession(t *testing.T) {
	reg := stateplugins.NewRegistry()
	stub := &stubSidebarPlugin{id: "plume.test-sidebar"}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-main", Title: "主会话", MessageCount: 1},
			{ID: "s-empty-pane"},
			{ID: "s-empty-stage"},
		},
		CurrentID:   "s-main",
		SessionList: NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{HasPendingApprovalForSession: func(string) bool { return false }}

	// 未在任何窗格或舞台打开时，两个空壳新会话均被隐藏。
	g0 := SidebarGroups(a, h)
	if len(g0.Loose) != 1 || g0.Loose[0].ID != "s-main" {
		t.Fatalf("未打开空壳会话时应仅展示 s-main，实际 %+v", g0.Loose)
	}

	// 在副屏 Panes 打开空壳会话后，缓存签名应立即失效并显示该会话。
	a.EnsurePanes()
	a.Composer.Panes.OpenSecondary("s-empty-pane")
	g1 := SidebarGroups(a, h)
	if len(g1.Loose) != 2 {
		t.Fatalf("副屏打开新会话后侧栏应立即展示它，实际 %+v", g1.Loose)
	}

	// 内建分屏舞台报告可见的空壳会话也必须使签名失效并显示。
	a.EnsureSplitStage().OpenSplit("s-empty-stage", "s-main", 1200)
	g2 := SidebarGroups(a, h)
	if len(g2.Loose) != 3 {
		t.Fatalf("内建双屏可见的新会话应立即展示在侧栏，实际 %+v", g2.Loose)
	}
}

func TestSidebarMenuInjectsMainAndOpenInItemsWithTitleBarFlag(t *testing.T) {
	reg := stateplugins.NewRegistry()
	stub := &stubSidebarPlugin{id: "plume.test-menu"}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	a := &state.App{
		Sessions:    []session.Summary{{ID: "s1", Title: "测试会话", MessageCount: 1}},
		CurrentID:   "s1",
		SessionList: NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		OpenSessionWindow:     func(string) {},
		ExportSessionSQLite:   func(string) {},
		ExportSessionMarkdown: func(string) {},
	}

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("title-anchor").Style(s.Width(28), s.Height(28)).Ref(&a.ChatTitleMenuHandle)
			ui.Box().Key("row-anchor").Style(s.Width(28), s.Height(28)).Ref(&a.SessionMenuAnchorHandle)
			BuildSessionMenu(a, h)
		})
	}, 960, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 侧栏上下文菜单（InTitleBar == false）：主菜单与「打开方式」子菜单均注入插件项。
	OpenSessionMenuAtAnchor(a, "s1", "row-1")
	a.SessionList.Menu.OpenInSubmenu = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if len(stub.menuReqs) == 0 || stub.menuReqs[len(stub.menuReqs)-1].InTitleBar {
		t.Fatalf("侧栏菜单应传 InTitleBar=false，实际 %+v", stub.menuReqs)
	}
	if !tester.HasText("插件主菜单动作") || !tester.HasText("分屏") {
		t.Fatalf("侧栏菜单与打开方式子菜单应渲染插件条目，实际文本：%q", tester.Texts())
	}
	if err := tester.Click("分屏"); err != nil {
		t.Fatalf("点击插件打开方式子菜单项失败: %v", err)
	}
	tester.Frame()
	if stub.openInHit != 1 || a.SessionList.Menu != nil {
		t.Fatalf("点击打开方式子菜单项应执行回调并关闭菜单：hits=%d menu=%v", stub.openInHit, a.SessionList.Menu)
	}

	// 2. 标题栏菜单（BelowAnchor == true => InTitleBar == true）：按约定省略分屏项。
	stub.menuReqs = nil
	OpenSessionMenuBelowAnchor(a, "s1")
	a.SessionList.Menu.OpenInSubmenu = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if len(stub.menuReqs) == 0 || !stub.menuReqs[len(stub.menuReqs)-1].InTitleBar {
		t.Fatalf("标题栏菜单应传 InTitleBar=true，实际 %+v", stub.menuReqs)
	}
	if tester.HasText("分屏") {
		t.Fatalf("标题栏菜单中应根据 InTitleBar=true 隐藏分屏项，实际文本：%q", tester.Texts())
	}
	assertCleanSessionSignals(t, tester)
}

func TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit(t *testing.T) {
	reg := stateplugins.NewRegistry()
	stub := &stubSidebarPlugin{id: "plume.test-events"}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s1", Title: "一", MessageCount: 1},
			{ID: "s2", Title: "二", MessageCount: 1},
		},
		CurrentID:   "s1",
		Views:       map[string]*state.SessionView{},
		SessionList: NewSessionListState(),
		RT:          &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{ForgetSessionScratchAsync: func(...string) {}}

	// Host.OnSessionArchivedOrDeleted 为 nil 时（独立测试/未走 shell 接线），应直接向插件发布归档与删除事件。
	SetSessionArchived(a, h, "s2", true)
	DeleteSession(a, h, "s2")

	stub.mu.Lock()
	got := append([]stateplugins.SessionEvent(nil), stub.events...)
	stub.mu.Unlock()
	if len(got) != 2 || got[0].Kind != stateplugins.EventSessionArchived || !got[0].Archived ||
		got[1].Kind != stateplugins.EventSessionDeleted || !got[1].Deleted {
		t.Fatalf("归档/删除回落广播事件不符：got=%+v", got)
	}

	// 当 shell 已接线 Host.OnSessionArchivedOrDeleted 时，不再重复广播。
	busCalls := 0
	h.OnSessionArchivedOrDeleted = func(string, bool, bool) { busCalls++ }
	a.Sessions = append(a.Sessions, session.Summary{ID: "s3", Title: "三", MessageCount: 1})
	SetSessionArchived(a, h, "s3", true)
	stub.mu.Lock()
	afterLen := len(stub.events)
	stub.mu.Unlock()
	if busCalls != 1 || afterLen != 2 {
		t.Fatalf("接线后应仅委托 Bus 而零重复发布：busCalls=%d events=%d", busCalls, afterLen)
	}
}

func TestArchiveClearsCurrentSessionWithoutStoppingTurn(t *testing.T) {
	app := &state.App{
		RT:         &state.Runtime{},
		CurrentID:  "active",
		Sessions:   []session.Summary{{ID: "active"}},
		History:    []string{"previous", "active"},
		HistoryIdx: 1,
	}
	app.CommitActiveSession(app.CurrentID)
	active := app.ActivePane()
	active.Composer.Input = "归档前的输入"
	app.SaveSessionDraft("", state.SessionDraft{Text: "新对话输入"})
	app.Views = map[string]*state.SessionView{
		"active": {Id: "active", Cancel: func() { t.Error("归档不应取消活跃轮次") }},
	}
	SetSessionArchived(app, nil, "active", true)
	if app.CurrentID != "" || active.SessionID != "" || app.RT.CurrentSessionID() != "" || app.History[app.HistoryIdx] != "" {
		t.Fatal("归档当前会话后，主窗口、窗格、运行时与历史应同时切回新对话")
	}
	if app.Views["active"] == nil || app.Views["active"].Disposed {
		t.Fatal("归档不应释放视图")
	}
	if app.SavedSessionDraft("active").Text != "归档前的输入" || active.Composer.Input != "新对话输入" {
		t.Fatal("归档应保留来源草稿，恢复新对话输入")
	}
}

func TestDeleteDiscardsDraftRestoredByWindowClose(t *testing.T) {
	app := &state.App{
		Sessions: []session.Summary{{ID: "deleted"}},
	}
	host := &Host{OnSessionArchivedOrDeleted: func(id string, deleted, wasArchived bool) {
		app.SaveSessionDraft(id, state.SessionDraft{Text: "关窗写回"})
	}}
	DeleteSession(app, host, "deleted")
	if app.HasSessionDraft("deleted") {
		t.Fatal("关窗写回的草稿不应在删除后残留")
	}
}

func TestSidebarOpenInSubmenuBuiltInSplitEntry(t *testing.T) {
	a := &state.App{
		Sessions:    []session.Summary{{ID: "s1", Title: "测试会话", MessageCount: 1}},
		CurrentID:   "s1",
		SessionList: NewSessionListState(),
	}
	var splitOpened []string
	h := &Host{
		OpenSessionWindow:     func(string) {},
		OpenSplitSession:      func(sid string) { splitOpened = append(splitOpened, sid) },
		ExportSessionSQLite:   func(string) {},
		ExportSessionMarkdown: func(string) {},
	}
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("title-anchor").Style(s.Width(28), s.Height(28)).Ref(&a.ChatTitleMenuHandle)
			ui.Box().Key("row-anchor").Style(s.Width(28), s.Height(28)).Ref(&a.SessionMenuAnchorHandle)
			BuildSessionMenu(a, h)
		})
	}, 960, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 启用分屏时侧栏菜单的「打开方式」展示内建分屏项并可点击。
	OpenSessionMenuAtAnchor(a, "s1", "row-1")
	a.SessionList.Menu.OpenInSubmenu = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if !tester.HasText(locales.In("zh-Hans").SplitMenuOpenIn()) {
		t.Fatalf("侧栏打开方式子菜单应展示内建分屏项，实际文本：%q", tester.Texts())
	}
	if err := tester.Click(locales.In("zh-Hans").SplitMenuOpenIn()); err != nil {
		t.Fatalf("点击内建分屏菜单项失败: %v", err)
	}
	tester.Frame()
	if len(splitOpened) != 1 || splitOpened[0] != "s1" {
		t.Fatalf("点击内建分屏菜单项应回调 OpenSplitSession(\"s1\")，实际 %v", splitOpened)
	}

	// 2. 标题栏菜单省略分屏项。
	OpenSessionMenuBelowAnchor(a, "s1")
	a.SessionList.Menu.OpenInSubmenu = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if tester.HasText(locales.In("zh-Hans").SplitMenuOpenIn()) {
		t.Fatalf("标题栏菜单不应展示内建分屏项，实际文本：%q", tester.Texts())
	}

	// 3. 常规设置关闭分屏后，侧栏打开方式子菜单隐藏内建分屏项。
	a.Prefs.SetSplitViewEnabled(false)
	OpenSessionMenuAtAnchor(a, "s1", "row-1")
	a.SessionList.Menu.OpenInSubmenu = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if tester.HasText(locales.In("zh-Hans").SplitMenuOpenIn()) {
		t.Fatalf("关闭分屏总开关后不应展示内建分屏项，实际文本：%q", tester.Texts())
	}
	assertCleanSessionSignals(t, tester)
}
