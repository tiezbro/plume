// scheduled_e2e_test.go 在真实桌面壳层（shell + shellbuiltin.Init + ui.NewTester）中端到端验证 M5 总装：
// 7 大内置插件全量注册与设置页呈现、活动栏「定时任务」入口与未看失败红点徽标、独立页创建与 ▶ 立即运行、
// Esc 与 openSession 自动返回聊天、失败后主输入框上方 ScheduledAlert 与通知菜单聚合、热停用自动退场并停调度器以及明暗双主题。
package shell

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	deskoverlays "plume/internal/app/desktop/overlays"
	shellbuiltin "plume/internal/app/shell/builtin"
	scheduledplugin "plume/internal/app/shell/builtin/scheduled"
	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	scheduleddomain "plume/internal/plugin/builtin/scheduled"
)

func lookupScheduledPlugin(t *testing.T, a *state.App) *scheduledplugin.Plugin {
	t.Helper()
	raw, ok := a.RT.Ext.Plugins.Plugin(scheduleddomain.PluginID)
	if !ok {
		t.Fatalf("注册表缺少 %s", scheduleddomain.PluginID)
	}
	plg, ok := raw.(*scheduledplugin.Plugin)
	if !ok {
		t.Fatalf("%s 实例类型异常: %T", scheduleddomain.PluginID, raw)
	}
	return plg
}

func TestScheduledM5SevenPluginsRailPageRunAlertAndNotifications(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")
	reg := h.app.RT.Ext.Plugins
	plg := lookupScheduledPlugin(t, &h.app.App)

	// 1. 校验全部 10 个旧式默认内置插件注册激活并在「设置 › 插件」页渲染呈现（usage / session-status-cards / review / sessions 由 pluginruntime 承载）。
	want7 := []string{
		"plume.subagents",
		"plume.side-chat",
		"plume.spawn-session",
		"plume.scheduled",
		"plume.worktree",
		"plume.pull-requests",
		"plume.ssh",
		"plume.browser",
		"plume.preview",
		"plume.image",
	}
	cat := reg.Catalog(m)
	if len(cat) != len(want7) {
		t.Fatalf("期望 %d 个内置插件，实际=%d (%+v)", len(want7), len(cat), cat)
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	for _, item := range cat {
		if !reg.IsEnabled(item.ID) {
			t.Fatalf("内置插件 %s 应处于启用态", item.ID)
		}
		if !h.tester.HasText(item.Name) {
			t.Fatalf("设置 › 插件页未渲染 %q (%s)", item.Name, item.ID)
		}
	}
	for _, id := range want7 {
		if !reg.IsEnabled(id) {
			t.Fatalf("缺少内置插件 %s", id)
		}
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 打开一条主聊天会话作为对照基准。
	now := time.Now().UnixMilli()
	mainSess := seedTestSession(t, h, "主聊天基线", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "主聊天唯一标识文本"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)

	// 拦截 builtinHost.StartTurn 记录触发参数与会话 ID，避免真实网络/流式依赖。
	var turnMu sync.Mutex
	var launchedSID string
	var launchedPrompt string
	h.app.builtinHost.StartTurn = func(view *state.SessionView, text string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) {
		turnMu.Lock()
		launchedSID = view.Id
		launchedPrompt = text
		turnMu.Unlock()
	}

	// 2. 通过顶栏「搜索」打开 Cmd+K 过滤并点击「定时任务」进入独立主舞台页面。
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("点击顶栏「搜索」失败: %v", err)
	}
	h.settle()
	h.tester.Type("定时任务")
	h.settle()
	if err := h.tester.Click("定时任务"); err != nil {
		t.Fatalf("点击命令面板「定时任务」失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID {
		t.Fatalf("进入定时任务页后 ActivePluginRailPage 应为 %q，实际=%q", scheduleddomain.RailPageID, h.app.MainWindow().ActivePluginRailPage)
	}
	if !h.tester.HasText("还没有安排任务。") || h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("定时任务独立页应全屏呈现并隐藏主聊天正文，texts=%q", h.tester.Texts())
	}

	// 3. 在定时任务页点击「+」立即创建任务，编辑名称与提示词并点击 ▶「立即运行一次」。
	if err := h.tester.Click("新建"); err != nil {
		t.Fatalf("点击新建失败: %v", err)
	}
	h.settle()
	if len(plg.Store().List()) != 1 {
		t.Fatalf("点击新建后存储应立即有 1 条定时任务，实际=%d", len(plg.Store().List()))
	}
	if err := h.tester.Click("任务名称"); err != nil {
		t.Fatalf("聚焦任务名称输入失败: %v", err)
	}
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyA)
	h.tester.Type("构建健康巡检")
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if err := h.tester.Click("提示"); err != nil {
		t.Fatalf("聚焦提示词输入失败: %v", err)
	}
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyA)
	h.tester.Type("检查最新构建与失败用例")
	h.settle()

	if err := h.tester.Click("立即运行一次"); err != nil {
		t.Fatalf("点击立即运行一次失败: %v", err)
	}
	h.applyUntil("定时任务启动新顶层会话", func() bool {
		turnMu.Lock()
		sid := launchedSID
		turnMu.Unlock()
		if sid == "" {
			return false
		}
		tasks := plg.Store().List()
		return len(tasks) == 1 && tasks[0].LastSessionID == sid
	})
	h.settle()

	turnMu.Lock()
	sid := launchedSID
	prompt := launchedPrompt
	turnMu.Unlock()
	if prompt != "检查最新构建与失败用例" {
		t.Fatalf("StartTurn 提示词不匹配: got=%q", prompt)
	}
	sum, found := h.app.FindSession(sid)
	if !found || sum.IsChild() {
		t.Fatalf("定时任务应创建顶层会话：found=%v sum=%+v", found, sum)
	}
	cause, hasCause := h.app.RT.Collab.Causes().Current(sid)
	if !hasCause || cause.By != delivery.CauseRuntime || cause.PluginID != scheduleddomain.PluginID {
		t.Fatalf("定时任务会话应标记 CauseRuntime：has=%v cause=%+v", hasCause, cause)
	}

	// 4. 页内浮层（时间下拉弹层、删除确认框）打开时按 Esc 应先关闭浮层而不离页；浮层关闭后再按 Esc 退出定时任务页回到主聊天。
	if err := h.tester.Click("每天运行时间：小时"); err != nil {
		t.Fatalf("点击小时下拉失败: %v", err)
	}
	h.settle()
	if !plg.HasRailPageOverlay() {
		t.Fatal("展开时间下拉弹层应上报 HasRailPageOverlay()=true")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID || plg.HasRailPageOverlay() {
		t.Fatalf("时间下拉打开期间按 Esc 应仅关闭弹层并留在定时任务页：page=%q overlay=%v", h.app.MainWindow().ActivePluginRailPage, plg.HasRailPageOverlay())
	}

	if err := h.tester.Click("删除定时任务「构建健康巡检」"); err != nil {
		t.Fatalf("点击删除图标失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText("删除「构建健康巡检」？") || !plg.HasRailPageOverlay() {
		t.Fatalf("点击删除应弹出确认框并上报 HasRailPageOverlay，texts=%q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	// 移开指针避免按钮 Tooltip 接管下一次 Esc。
	h.tester.MoveTo(ui.Point{X: 8, Y: 8})
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID || plg.HasRailPageOverlay() {
		t.Fatalf("确认框打开期间按 Esc 应仅关闭确认框并留在定时任务页：page=%q overlay=%v", h.app.MainWindow().ActivePluginRailPage, plg.HasRailPageOverlay())
	}

	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("按 Esc 应退出定时任务页并回到主聊天：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	h.app.OpenPluginRailPage(scheduleddomain.RailPageID)
	h.app.Signals.Notify()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID {
		t.Fatalf("OpenPluginRailPage 应重新打开定时任务页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	h.app.sessions.OpenSession(mainSess.ID)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("openSession 应自动退出定时任务页并回到聊天：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 5. 模拟该定时任务会话失败：校验活动栏红点徽标、主输入框上方 ScheduledAlert 与通知菜单聚合。
	if v := h.app.Views[sid]; v != nil {
		v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "upstream gateway timeout"})
	}
	shellbuiltin.PublishTurnFinished(&h.app.App, sid, "failed")
	h.settle()

	if plg.UnseenFailureCount() != 1 {
		t.Fatalf("失败后未查看失败数应为 1，实际=%d", plg.UnseenFailureCount())
	}
	for _, want := range []string{"定时任务「构建健康巡检」失败：upstream gateway timeout", "查看"} {
		if !h.tester.HasText(want) {
			t.Fatalf("主输入框上方 ScheduledAlert 缺少 %q，texts=%q", want, h.tester.Texts())
		}
	}
	if _, found := h.tester.Find("知道了"); !found {
		t.Fatalf("主输入框上方 ScheduledAlert 缺少「知道了」关闭图标按钮")
	}

	// 打开活动栏通知菜单，确认聚合了该失败条目。
	if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread < 1 {
		t.Fatalf("UnreadNotificationCount 应计入定时任务未看失败，实际=%d", unread)
	}
	h.app.MainWindow().NotifyOpen = true
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("定时任务失败") || !h.tester.HasText("构建健康巡检") {
		t.Fatalf("通知菜单应聚合定时任务失败条目，texts=%q", h.tester.Texts())
	}
	h.app.MainWindow().NotifyOpen = false
	h.app.Signals.Notify()
	h.settle()
}

func TestScheduledM5HotDisableAutoExitAndDualThemes(t *testing.T) {
	h := newSplitE2EHarness(t)
	plg := lookupScheduledPlugin(t, &h.app.App)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "暗色回归会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "回退聊天内容标"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// 打开定时任务独立页并验证亮暗双主题渲染零 panic。
	h.app.OpenPluginRailPage(scheduleddomain.RailPageID)
	h.app.Signals.Notify()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID || !h.tester.HasText("定时自动发起新会话执行提示词。") {
		t.Fatalf("前置应打开定时任务独立页：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.tester.SetDark(true)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != scheduleddomain.RailPageID || !h.tester.HasText("定时自动发起新会话执行提示词。") {
		t.Fatalf("暗色主题下定时任务独立页应保持稳定渲染：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 热停用 plume.scheduled：调度器必须停止，主舞台自动退出独立页回退聊天，活动栏入口立即消失。
	oldSched := plg.Scheduler()
	if oldSched == nil || !oldSched.IsRunning() {
		t.Fatal("热停用前定时任务调度器应处于运行中")
	}
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, scheduleddomain.PluginID, false); err != nil {
		t.Fatalf("热停用 %s 失败: %v", scheduleddomain.PluginID, err)
	}
	h.settle()

	if plg.Scheduler() != nil || oldSched.IsRunning() {
		t.Fatal("热停用 plume.scheduled 必须停止后台调度器")
	}
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("热停用后应自动清零 ActivePluginRailPage，实际=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	if _, found := h.tester.Find("定时任务"); found {
		t.Fatal("热停用后活动栏「定时任务」入口应立即消失")
	}
	if !h.tester.HasText("回退聊天内容标") {
		t.Fatalf("热停用自动退场后应恢复原聊天正文，texts=%q", h.tester.Texts())
	}

	// 重新热启用并在浅色主题验证恢复。
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, scheduleddomain.PluginID, true); err != nil {
		t.Fatalf("重新热启用 %s 失败: %v", scheduleddomain.PluginID, err)
	}
	h.app.Prefs.Theme = "light"
	h.app.Signals.Notify()
	h.tester.SetDark(false)
	h.settle()
	if plg.Scheduler() == nil || !plg.Scheduler().IsRunning() {
		t.Fatal("重新热启用后调度器应重启运行")
	}
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("打开命令面板失败: %v", err)
	}
	h.settle()
	h.tester.Type("定时任务")
	h.settle()
	if !h.tester.HasText("定时任务") {
		t.Fatal("重新热启用后命令面板中的「定时任务」入口应恢复")
	}
}
