package overlays

import (
	"context"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type stubOverlayPlugin struct {
	lastSID string
	ran     int
}

func (p *stubOverlayPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-overlays",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubOverlayPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubOverlayPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubOverlayPlugin) CmdKEntries(sessionID string, _ locales.Messages) []stateplugins.PluginCmdKEntry {
	p.lastSID = sessionID
	return []stateplugins.PluginCmdKEntry{
		{
			ID:       "toggle-split",
			Group:    "分屏工作区",
			Title:    "开关双会话分屏",
			Subtitle: "⌘\\",
			Keywords: []string{"splitview", "dual-pane"},
			Icon:     icons.Box,
			Run:      func() { p.ran++ },
		},
	}
}
func (p *stubOverlayPlugin) SlashCommands(locales.Messages) []commands.Entry { return nil }
func (p *stubOverlayPlugin) HandleGlobalShortcut(string) bool                { return false }

func TestCmdKMergesPluginEntriesAndExecutesOnClickAndEnter(t *testing.T) {
	reg := stateplugins.NewRegistry()
	stub := &stubOverlayPlugin{}
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	a := &state.App{
		CurrentID: "sess-active",
		Prefs:     state.Preferences{ReduceMotion: "on"},
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			ProjectNameForSession: func(session.Summary) string { return "" },
		},
	}

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			(&view{App: a, host: h}).buildCmdKOverlay()
		})
	}, 900, 640)
	tester.SetLocale("zh-Hans")

	// 1. 打开 Cmd+K 并按插件自定义关键字过滤，点击执行。
	a.Overlays.CmdK.Open = true
	a.Overlays.CmdK.Query = "dual-pane"
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	tester.Frame()
	if stub.lastSID != "sess-active" {
		t.Fatalf("CmdKEntries 应收到当前激活会话 ID，实际 %q", stub.lastSID)
	}
	if !tester.HasText("开关双会话分屏") {
		t.Fatalf("Cmd+K 按插件关键字检索应命中条目，实际文本：%q", tester.Texts())
	}
	if err := tester.Click("开关双会话分屏"); err != nil {
		t.Fatalf("点击插件 Cmd+K 条目失败: %v", err)
	}
	tester.Frame()
	if stub.ran != 1 || a.Overlays.CmdK.Open {
		t.Fatalf("点击插件 Cmd+K 条目应执行并关闭面板：ran=%d open=%v", stub.ran, a.Overlays.CmdK.Open)
	}

	// 2. 再次打开 Cmd+K，通过回车执行聚焦条目。
	a.Overlays.CmdK.Open = true
	a.Overlays.CmdK.Query = "splitview"
	a.Overlays.CmdK.Active = 0
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	tester.Frame()
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if stub.ran != 2 || a.Overlays.CmdK.Open {
		t.Fatalf("回车应执行插件 Cmd+K 条目并关闭面板：ran=%d open=%v", stub.ran, a.Overlays.CmdK.Open)
	}
	assertReactiveClean(t, tester)
}

func TestNotificationSuppressesSplitVisibleSessions(t *testing.T) {
	a := &state.App{
		CurrentID: "s-left",
		Overlays:  state.OverlayUIState{LastWinW: 1280},
		Sessions: []session.Summary{
			{ID: "s-left", Title: "左屏会话", MessageCount: 1},
			{ID: "s-right", Title: "右屏会话", MessageCount: 1},
			{ID: "s-bg", Title: "后台会话", MessageCount: 1},
		},
		SessionList: state.SessionListState{
			Activity: map[string]state.SessionActivity{
				"s-left":  state.ActivityDone,
				"s-right": state.ActivityFailed,
				"s-bg":    state.ActivityDone,
			},
		},
	}
	// 开启内建双屏并将焦点停在左屏 s-left（右屏为非焦点 s-right）。
	ctrl := a.EnsureSplitStage()
	ctrl.OpenSplit("s-left", "s-right", 1280)
	ctrl.SelectSession("s-right", "s-left")

	h := &Host{
		SessionActionsHost: SessionActionsHost{
			HasPendingApprovalForSession: func(string) bool { return false },
			IsSessionVisible:             func(sid string) bool { return sid == a.CurrentID },
		},
	}

	m := locales.In("zh-Hans")

	// 双分屏中左右两屏均可见，未读结果仅统计后台会话 s-bg。
	if got := UnreadNotificationCount(a, h); got != 1 {
		t.Fatalf("双分屏可见会话不应计入未读结果数，want=1 got=%d", got)
	}
	entries := NotificationEntries(a, h, m)
	if len(entries) != 1 || entries[0].SessionID != "s-bg" {
		t.Fatalf("通知菜单应仅展示不可见的后台完成会话，实际 %+v", entries)
	}

	// 窄屏退化期间 VisibleStageSessionIDs 自动仅保留当前焦点屏，隐藏的 s-right 恢复显示未读失败提醒。
	a.Overlays.LastWinW = 700
	if got := UnreadNotificationCount(a, h); got != 2 {
		t.Fatalf("退化隐藏副屏后应恢复提示其未读失败，want=2 got=%d", got)
	}
}

type stubEnvAndNotifyPlugin struct {
	envReqs       []stateplugins.EnvironmentSectionReq
	notifyItems   []stateplugins.NotificationItem
	envSections   []envview.SectionSnapshot
	pluginClicked int
}

func (p *stubEnvAndNotifyPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.test-env-notify",
		Version:        "1.0.0",
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *stubEnvAndNotifyPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *stubEnvAndNotifyPlugin) Deactivate(context.Context) error        { return nil }
func (p *stubEnvAndNotifyPlugin) EnvironmentSections(req stateplugins.EnvironmentSectionReq, _ locales.Messages) []envview.SectionSnapshot {
	p.envReqs = append(p.envReqs, req)
	return p.envSections
}
func (p *stubEnvAndNotifyPlugin) NotificationItems(_ locales.Messages) []stateplugins.NotificationItem {
	return p.notifyItems
}

func TestEnvironmentSectionsPluginSlotOrderAndAttention(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubEnvAndNotifyPlugin{
		envSections: []envview.SectionSnapshot{
			{
				ID:         "plugin/late",
				Place:      envview.PlaceBackground,
				Order:      90,
				Label:      "靠后协作分区",
				HasContent: true,
				Render: func() {
					ui.Text("靠后分区内容").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
				},
			},
			{
				ID:         "plugin/early",
				Place:      envview.PlaceBackground,
				Order:      1,
				Label:      "靠前协作分区",
				HasContent: true,
				Attention:  "2 个子会话在跑",
				Render: func() {
					ui.Text("靠前分区内容").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
				},
			},
		},
	}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	openSig := ui.NewSignal(true)
	a := &state.App{
		CurrentID: "sess-1",
		Prefs: state.Preferences{
			EnvironmentCard: &envview.Prefs{Open: true},
		},
		Sessions: []session.Summary{
			{ID: "sess-1", Title: "主会话", CWD: "/tmp/repo"},
		},
		Views: map[string]*state.SessionView{
			"sess-1": {Id: "sess-1"},
		},
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			OpenSession: func(string) {},
		},
	}
	a.Overlays.EnvCard.SectionsMenu = false

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(openSig.Get, func() {
				BuildEnvironmentCard(a, h, a.Views["sess-1"], 1040)
				BuildEnvironmentOverlays(a, h)
			}, func() {
				BuildEnvironmentToggle(a, h)
			})
		})
	}, 1040, 640)
	tester.SetLocale("zh-Hans")

	// 1. 卡片展开：两个插件分区均被合并渲染且 Order=1 排在 Order=90 之前。
	tester.Frame()
	tester.Frame()
	texts := tester.Texts()
	earlyIdx, lateIdx := -1, -1
	for i, txt := range texts {
		if txt == "靠前分区内容" && earlyIdx < 0 {
			earlyIdx = i
		}
		if txt == "靠后分区内容" && lateIdx < 0 {
			lateIdx = i
		}
	}
	if earlyIdx < 0 || lateIdx < 0 || earlyIdx >= lateIdx {
		t.Fatalf("插件环境分区应按 Order 升序合并渲染：early=%d late=%d texts=%q", earlyIdx, lateIdx, texts)
	}
	if len(plug.envReqs) == 0 || plug.envReqs[0].SessionID != "sess-1" || plug.envReqs[0].CWD != "/tmp/repo" {
		t.Fatalf("EnvironmentSections 请求参数不符：%+v", plug.envReqs)
	}

	// 2. 卡片收起：开关按钮应聚合插件分区的 Attention 文案并点亮提醒。
	a.Prefs.EnvironmentCard = &envview.Prefs{Open: false}
	openSig.Set(false)
	tester.Frame()
	foundAttention := false
	for _, info := range tester.AccessAll() {
		if info.Name != "" && info.Role == ui.RoleButton && (info.Name == "环境 · 2 个子会话在跑" || len(info.Name) > 0 && containsSubstr(info.Name, "2 个子会话在跑")) {
			foundAttention = true
			break
		}
	}
	if !foundAttention {
		t.Fatalf("收起态环境开关应聚合插件分区 Attention 文案，AccessAll=%+v", tester.AccessAll())
	}
	assertReactiveClean(t, tester)
}

func containsSubstr(str, sub string) bool {
	return len(sub) > 0 && len(str) >= len(sub) && indexSubstr(str, sub) >= 0
}

func indexSubstr(str, sub string) int {
	for i := 0; i+len(sub) <= len(str); i++ {
		if str[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestNotificationItemsPluginMergeAndSubsessionRollupToParent(t *testing.T) {
	reg := stateplugins.NewRegistry()
	plug := &stubEnvAndNotifyPlugin{}
	plug.notifyItems = []stateplugins.NotificationItem{
		{
			ID:       "cron-alert",
			Title:    "定时巡检提醒",
			Status:   "1 项待处理",
			Unread:   true,
			Priority: -2,
			OnClick:  func() { plug.pluginClicked++ },
		},
		{
			ID:        "sub-msg",
			SessionID: "sub-child",
			Title:     "来自子会话的插件通知",
			Status:    "等待确认",
			Unread:    false,
			Priority:  5,
		},
	}
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	reg.ConfigureEnabled(func(string, bool) bool { return true })

	var opened []string
	a := &state.App{
		CurrentID: "sess-other",
		Views: map[string]*state.SessionView{
			"parent-top": {Id: "parent-top", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "sess-other", Title: "当前无关会话", MessageCount: 1},
			{ID: "parent-top", Title: "父顶层会话", MessageCount: 2},
			// 隐藏子会话待审批：必须自动归并到 parent-top，绝不以 sub-child 打开主聊天舞台。
			{ID: "sub-child", Title: "隐藏子智能体", ParentSessionID: "parent-top", Owner: "plume.subagents", MessageCount: 1},
			// 无父孤儿隐藏子会话：忽略，绝不打开到主舞台。
			{ID: "sub-orphan", Title: "孤儿子会话", Owner: "plume.subagents", MessageCount: 1},
		},
		SessionList: state.SessionListState{
			Activity: map[string]state.SessionActivity{
				"sub-orphan": state.ActivityFailed,
			},
		},
		RT: &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			HasPendingApprovalForSession: func(sid string) bool { return sid == "sub-child" },
			IsSessionVisible:             func(sid string) bool { return sid == a.CurrentID },
			OpenSession:                  func(sid string) { opened = append(opened, sid) },
		},
	}

	m := locales.In("zh-Hans")

	// 未读角标计数 = 1（归并到 parent-top 的 sub-child 审批） + 1（插件未读 cron-alert）= 2。
	if got := UnreadNotificationCount(a, h); got != 2 {
		t.Fatalf("未读角标应合并子会话归并与插件未读项，want=2 got=%d", got)
	}

	entries := NotificationEntries(a, h, m)
	if len(entries) != 3 {
		t.Fatalf("通知条目数不符，want=3 got=%+v", entries)
	}
	if entries[0].ID != "cron-alert" || entries[1].SessionID != "parent-top" || entries[1].Priority != -1 || entries[2].SessionID != "parent-top" {
		t.Fatalf("通知排序、子会话归并或插件 SessionID 归一化不符：%+v", entries)
	}
	for _, e := range entries {
		if e.SessionID == "sub-child" || e.SessionID == "sub-orphan" {
			t.Fatalf("隐藏子会话绝不能直接作为通知导航目标：%+v", e)
		}
	}

	// 渲染通知菜单并分别点击插件通知项与归并后的父会话通知项。
	a.Overlays.Popovers.NotifyOpen = true
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("notify-btn").Style(s.Width(28), s.Height(28)).Ref(&a.Overlays.Popovers.NotifyBtnHandle)
			(&view{App: a, host: h}).buildNotifyMenu()
		})
	}, 640, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if err := tester.Click("定时巡检提醒 · 1 项待处理"); err != nil {
		t.Fatalf("点击插件通知项失败: %v", err)
	}
	if plug.pluginClicked != 1 || len(opened) != 0 {
		t.Fatalf("带 OnClick 的插件通知项应调用自定义回调：clicked=%d opened=%v", plug.pluginClicked, opened)
	}

	a.Overlays.Popovers.NotifyOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if err := tester.Click("父顶层会话 · " + m.NotifyStatusApproval()); err != nil {
		t.Fatalf("点击子会话归并后的父会话通知项失败: %v", err)
	}
	if len(opened) != 1 || opened[0] != "parent-top" {
		t.Fatalf("点击归并通知应导航到父顶层会话 parent-top，实际 %v", opened)
	}
	assertReactiveClean(t, tester)
}
