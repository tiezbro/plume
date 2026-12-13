// scheduled_ui_test.go 使用 ui.NewTester 无头渲染与 -race 验证定时任务独立页 CRUD/内联编辑/启停/删除/立即运行、
// ScheduledAlert 提醒条、NotificationItems 聚合、Cmd+K/设置页、热停用回收调度器与明暗双主题渲染。
package scheduled

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/scheduled"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type fakeUIClock struct {
	mu  sync.RWMutex
	now time.Time
}

func (c *fakeUIClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *fakeUIClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeUITimer struct {
	mu      sync.Mutex
	delay   time.Duration
	fn      func()
	stopped bool
}

func (t *fakeUITimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := !t.stopped
	t.stopped = true
	return was
}

func (t *fakeUITimer) Stopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

type stubHostCtx struct {
	app           *state.App
	reg           *stateplugins.Registry
	pluginID      string
	ctx           context.Context
	onOpenSession func(string)
	mu            sync.Mutex
	openedSess    []string
	repaints      int
}

func (h *stubHostCtx) Context() context.Context            { return h.ctx }
func (h *stubHostCtx) PluginID() string                    { return h.pluginID }
func (h *stubHostCtx) Prefs() stateplugins.PluginPrefStore { return nil }
func (h *stubHostCtx) DataDir() string                     { return h.app.DataDir }
func (h *stubHostCtx) IsPluginEnabled(id string) bool      { return h.reg.IsEnabled(id) }
func (h *stubHostCtx) EmitEvent(ev stateplugins.SessionEvent) {
	h.reg.PublishEvent(ev)
}
func (h *stubHostCtx) RegisterAgentTool(agent.Tool) {}
func (h *stubHostCtx) RegisterAgentHook(agent.Hook) {}
func (h *stubHostCtx) RequestRepaint() {
	h.mu.Lock()
	h.repaints++
	h.mu.Unlock()
}
func (h *stubHostCtx) NotifyToast(text string, isError bool) {
	kind := ""
	if isError {
		kind = "error"
	}
	h.app.PushToast(ui.Toast{Title: text, Type: kind})
}
func (h *stubHostCtx) OpenSession(sessionID string, _ stateplugins.OpenSessionOptions) {
	h.mu.Lock()
	h.openedSess = append(h.openedSess, sessionID)
	h.mu.Unlock()
	if h.onOpenSession != nil {
		h.onOpenSession(sessionID)
	}
}

type startedTurn struct {
	sessionID string
	prompt    string
	modelID   string
}

type uiHarness struct {
	app        *state.App
	store      *session.Store
	reg        *stateplugins.Registry
	plugin     *Plugin
	hostCtx    *stubHostCtx
	clock      *fakeUIClock
	tickCh     chan time.Time
	lastTimer  *fakeUITimer
	alphaDir   string
	betaDir    string
	mu         sync.Mutex
	turns      []startedTurn
	openedSess []string
	openedRail []string
}

func newUIHarness(t *testing.T) *uiHarness {
	t.Helper()
	dir := t.TempDir()
	alphaDir := filepath.Join(dir, "proj-alpha")
	betaDir := filepath.Join(dir, "proj-beta")
	_ = os.MkdirAll(alphaDir, 0o755)
	_ = os.MkdirAll(betaDir, 0o755)

	sessStore, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = sessStore.Close() })

	reg := stateplugins.NewRegistry()
	clk := &fakeUIClock{now: time.Date(2026, 5, 1, 8, 30, 0, 0, time.UTC)}
	tickCh := make(chan time.Time, 8)
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	t.Cleanup(lifeCancel)

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir, Store: sessStore})
	rt.LifeCtx = lifeCtx
	rt.Ext.Plugins = reg
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:      rt,
		DataDir: dir,
		Projects: []project.Project{
			{ID: "proj-alpha", Name: "Alpha", Path: alphaDir},
			{ID: "proj-beta", Name: "Beta", Path: betaDir},
		},
		Models: []state.ComposerModel{
			{Id: "m-main", Name: "Main Model", ModelID: "claude-sonnet"},
		},
		Views: map[string]*state.SessionView{},
	}
	a.Prefs.SelectedProjectID = "proj-beta"
	a.Prefs.ReduceMotion = "on"

	h := &uiHarness{
		app:      a,
		store:    sessStore,
		reg:      reg,
		clock:    clk,
		tickCh:   tickCh,
		alphaDir: alphaDir,
		betaDir:  betaDir,
	}
	openSession := func(sid string) {
		h.mu.Lock()
		h.openedSess = append(h.openedSess, sid)
		h.mu.Unlock()
	}

	plg := New(a, &Host{
		OpenSession: openSession,
		StartTurn: func(view *state.SessionView, text string, _ []llm.Content, _ bool, model state.ComposerModel, _ ...llm.FileAttachment) {
			h.mu.Lock()
			h.turns = append(h.turns, startedTurn{sessionID: view.Id, prompt: text, modelID: model.Id})
			h.mu.Unlock()
		},
	})
	plg.schedOpts = domain.Options{
		Clock:  clk.Now,
		TickCh: tickCh,
		AfterFunc: func(d time.Duration, fn func()) domain.TimerStopper {
			tm := &fakeUITimer{delay: d, fn: fn}
			h.mu.Lock()
			h.lastTimer = tm
			h.mu.Unlock()
			return tm
		},
	}
	plg.onOpenRailPage = func(pageID string) {
		h.mu.Lock()
		h.openedRail = append(h.openedRail, pageID)
		h.mu.Unlock()
	}
	h.plugin = plg

	if err := reg.Register(plg); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(func(pid string) stateplugins.HostContext {
		h.hostCtx = &stubHostCtx{app: a, reg: reg, pluginID: pid, ctx: lifeCtx, onOpenSession: openSession}
		return h.hostCtx
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reg.ShutdownAll(context.Background())
	})
	return h
}

func assertCleanScheduledSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestScheduledPageCreateInlineEditToggleRunAndDelete(t *testing.T) {
	h := newUIHarness(t)

	// 1. 校验 RailPages 元数据声明。
	pages := h.reg.RailPages(locales.In("zh-Hans"))
	if len(pages) != 1 || pages[0].ID != domain.RailPageID || pages[0].Title != "定时任务" || pages[0].Icon != icons.Clock || pages[0].BadgeCount != 0 {
		t.Fatalf("unexpected RailPages spec: %+v", pages)
	}

	tester := ui.NewTester(func() {
		pal := theme.Compute(false, s.Hex("#339cff"), 0.6)
		pal.Reduced = true
		h.plugin.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 900, 720)
	}, 900, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 2. 空态渲染：页头大标题 + 简介 + 方形「新建」图标钮 + 两行淡色提示（无大图标与重复按钮）。
	for _, want := range []string{"定时任务", "定时自动发起新会话执行提示词。", "还没有安排任务。", "常见用途：每天早上审一遍未提交改动、每小时跑一次测试并报告失败。"} {
		if !tester.HasText(want) {
			t.Fatalf("empty page missing %q in %q", want, tester.Texts())
		}
	}
	if _, found := tester.Find("新建"); !found {
		t.Fatalf("expected header '+' add button labeled 新建")
	}

	// 3. 点击「+」立即创建并落盘默认停用任务（绑定当前选中项目 Beta），且亮起卡片边框 1200ms。
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click new task failed: %v", err)
	}
	tester.Frame()

	tasks := h.plugin.Store().List()
	if len(tasks) != 1 {
		t.Fatalf("expected 1 immediately created task, got %d", len(tasks))
	}
	created := tasks[0]
	if created.Name != zhText.NewTaskName || created.Prompt != zhText.SamplePrompt || created.ProjectID != "proj-beta" || created.CWD != h.betaDir || created.Enabled || created.Kind != domain.ScheduleDaily || created.DailyTime != "09:00" {
		t.Fatalf("unexpected immediately created task: %+v", created)
	}
	if h.plugin.litTaskID != created.ID {
		t.Fatalf("expected newly created card to be highlighted, litTaskID=%q want=%q", h.plugin.litTaskID, created.ID)
	}
	if _, err := os.Stat(domain.StorePath(h.app.DataDir)); err != nil {
		t.Fatalf("expected persisted tasks.json on disk: %v", err)
	}
	for _, want := range []string{"提示", "每天", "每隔", h.betaDir, "上次运行：从未", "下次运行：已停用"} {
		if !tester.HasText(want) {
			t.Fatalf("task card missing %q in %q", want, tester.Texts())
		}
	}
	if tester.HasText("保存") || tester.HasText("撤销") || tester.HasText("待运行") {
		t.Fatalf("aligned Electron card must not render save/reset/idle badges, got %q", tester.Texts())
	}

	// 4. 卡片内联编辑：名称按回车立即落盘、提示词失焦立即落盘、时间双下拉选择、切换「每隔」与开关启停。
	if err := tester.Click(zhText.NameAriaLabel); err != nil {
		t.Fatalf("focus task name failed: %v", err)
	}
	tester.Frame()
	tester.Type("·巡检")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if renamed, _ := h.plugin.Store().Get(created.ID); renamed.Name != "新任务·巡检" {
		t.Fatalf("expected inline edited name persisted on Enter, got %q", renamed.Name)
	}

	if err := tester.Click(zhText.PromptLabel); err != nil {
		t.Fatalf("focus prompt textarea failed: %v", err)
	}
	tester.Frame()
	tester.Type(" 额外检查失败测试")
	tester.Frame()
	// 点击其他控件触发提示词失焦即存。
	if err := tester.Click(zhText.hoursAriaLabel()); err != nil {
		t.Fatalf("open hour select popover failed: %v", err)
	}
	tester.Frame()
	if !h.plugin.HasRailPageOverlay() {
		t.Fatal("open time picker popover must report HasRailPageOverlay()=true")
	}
	if edited, _ := h.plugin.Store().Get(created.ID); edited.Prompt != zhText.SamplePrompt+" 额外检查失败测试" {
		t.Fatalf("expected prompt persisted on blur, got %q", edited.Prompt)
	}
	if err := tester.Click("10"); err != nil {
		t.Fatalf("pick hour 10 failed: %v", err)
	}
	tester.Frame()
	if afterHour, _ := h.plugin.Store().Get(created.ID); afterHour.DailyTime != "10:00" {
		t.Fatalf("expected dailyTime 10:00 after picking hour, got %q", afterHour.DailyTime)
	}
	if h.plugin.HasRailPageOverlay() {
		t.Fatal("picking hour must close time picker popover")
	}

	if err := tester.Click(zhText.minutesAriaLabel()); err != nil {
		t.Fatalf("open minute select popover failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("05"); err != nil {
		t.Fatalf("pick minute 05 failed: %v", err)
	}
	tester.Frame()
	if afterMin, _ := h.plugin.Store().Get(created.ID); afterMin.DailyTime != "10:05" {
		t.Fatalf("expected dailyTime 10:05 after picking minute, got %q", afterMin.DailyTime)
	}

	if err := tester.Click("每隔"); err != nil {
		t.Fatalf("switch schedule kind to interval failed: %v", err)
	}
	tester.Frame()
	afterKind, _ := h.plugin.Store().Get(created.ID)
	if afterKind.Kind != domain.ScheduleInterval || afterKind.IntervalMinutes != domain.DefaultIntervalMinutes {
		t.Fatalf("expected interval schedule persisted, got %+v", afterKind)
	}
	if !tester.HasText("分钟") {
		t.Fatalf("expected minutes unit next to interval NumberField, got %q", tester.Texts())
	}

	if err := tester.Click(zhText.EnabledAriaLabel); err != nil {
		t.Fatalf("toggle switch on failed: %v", err)
	}
	tester.Frame()
	if got, _ := h.plugin.Store().Get(created.ID); !got.Enabled {
		t.Fatal("expected task enabled after clicking switch")
	}
	if tester.HasText("下次运行：已停用") {
		t.Fatalf("enabled task must show concrete next run time instead of 已停用, got %q", tester.Texts())
	}

	// 5. 点击 ▶「立即运行一次」图标钮：开新顶层会话、显示「正在执行」、支持打开上次会话，并在 1500ms 内防连点。
	if err := tester.Click("立即运行一次"); err != nil {
		t.Fatalf("click run now failed: %v", err)
	}
	tester.Frame()

	if len(h.turns) != 1 || h.turns[0].prompt != zhText.SamplePrompt+" 额外检查失败测试" || h.turns[0].modelID != "m-main" {
		t.Fatalf("unexpected StartTurn calls: %+v", h.turns)
	}
	launchedSID := h.turns[0].sessionID
	sum, ok := h.app.FindSession(launchedSID)
	if !ok || sum.IsChild() || sum.ProjectID != "proj-beta" || sum.CWD != h.betaDir {
		t.Fatalf("expected new top-level session bound to proj-beta, got ok=%v sum=%+v", ok, sum)
	}
	cause, hasCause := h.app.RT.Collab.Causes().Current(launchedSID)
	if !hasCause || cause.By != delivery.CauseRuntime || cause.PluginID != domain.PluginID {
		t.Fatalf("expected TurnCause=CauseRuntime, got has=%v cause=%+v", hasCause, cause)
	}
	if !tester.HasText("正在执行") {
		t.Fatalf("card header should show 正在执行 while running, got %q", tester.Texts())
	}
	if _, found := tester.Find("打开上次会话"); !found {
		t.Fatalf("card runs row should render 打开上次会话 icon button")
	}
	if err := tester.Click("打开上次会话"); err != nil {
		t.Fatalf("click open last session failed: %v", err)
	}
	if len(h.openedSess) != 1 || h.openedSess[0] != launchedSID {
		t.Fatalf("expected OpenSession(%s), got %v", launchedSID, h.openedSess)
	}

	// 6. 轮次完成事件后状态标消失（不显示多余「已完成」胶囊），点击删除先弹确认框，取消保留、确认才删。
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: launchedSID,
		Outcome:   "completed",
	})
	tester.Frame()
	if tester.HasText("正在执行") || tester.HasText("已完成") {
		t.Fatalf("idle/done card must hide status indicator, got %q", tester.Texts())
	}

	if err := tester.Click(zhText.deleteOne("新任务·巡检")); err != nil {
		t.Fatalf("click delete task failed: %v", err)
	}
	tester.Frame()
	if !h.plugin.HasRailPageOverlay() || !tester.HasText("删除「新任务·巡检」？") || !tester.HasText(zhText.DeleteDetail) {
		t.Fatalf("clicking delete must open ConfirmDialog instead of deleting immediately, texts=%q", tester.Texts())
	}
	if len(h.plugin.Store().List()) != 1 {
		t.Fatal("task must not be deleted before confirming dialog")
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click cancel delete failed: %v", err)
	}
	tester.Frame()
	if h.plugin.HasRailPageOverlay() || len(h.plugin.Store().List()) != 1 {
		t.Fatalf("cancel delete should close dialog and keep task")
	}

	if err := tester.Click(zhText.deleteOne("新任务·巡检")); err != nil {
		t.Fatalf("re-open delete confirm failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("删除"); err != nil {
		t.Fatalf("confirm delete task failed: %v", err)
	}
	tester.Frame()
	if len(h.plugin.Store().List()) != 0 || !tester.HasText("还没有安排任务。") {
		t.Fatalf("expected empty list after confirming delete, tasks=%d texts=%q", len(h.plugin.Store().List()), tester.Texts())
	}
	assertCleanScheduledSignals(t, tester)
}

func TestScheduledAlertNotificationsCmdKAndSettings(t *testing.T) {
	h := newUIHarness(t)

	// 创建任务 1 并启动一次，随后通过 EventTurnFinished(failed) 产生未查看失败。
	t1, err := h.plugin.Store().Create(domain.Task{
		Name:            "夜间回归",
		Prompt:          "运行夜间测试",
		Enabled:         true,
		Kind:            domain.ScheduleDaily,
		DailyTime:       "02:00",
		IntervalMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	ran1, err := h.plugin.RunNow(context.Background(), t1.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ran1.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "provider 503 overloaded"},
	})

	// 创建任务 2，在无可用模型时触发以产生无会话 ID 的启动失败。
	t2, err := h.plugin.Store().Create(domain.Task{
		Name:            "依赖检查",
		Prompt:          "检查过期依赖",
		Enabled:         true,
		Kind:            domain.ScheduleInterval,
		IntervalMinutes: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	savedModels := h.app.Models
	h.app.Models = nil
	if _, err := h.plugin.RunNow(context.Background(), t2.ID); err == nil {
		t.Fatal("expected launch failure without configured model")
	}
	h.app.Models = savedModels

	// 1. 校验 RailPages 角标与 NotificationItems 聚合。
	zh := locales.In("zh-Hans")
	en := locales.In("en")
	if pages := h.reg.RailPages(zh); len(pages) != 1 || pages[0].BadgeCount != 2 {
		t.Fatalf("expected RailPage BadgeCount=2, got %+v", pages)
	}
	notifs := h.reg.NotificationItems(zh)
	if len(notifs) != 2 || !notifs[0].Unread || !notifs[1].Unread {
		t.Fatalf("expected 2 unread notification items, got %+v", notifs)
	}

	// 2. 渲染主输入框上方 ScheduledAlert（单行折叠条：另有 1 个 + 查看 + 知道了），验证子会话不渲染与亮暗主题切换。
	darkSig := ui.NewSignal(false)
	isChildSig := ui.NewSignal(false)
	alertTester := ui.NewTester(func() {
		ui.Dynamic(func() {
			pal := theme.Compute(darkSig.Get(), s.Hex("#339cff"), 0.6)
			pal.Reduced = true
			isChild := isChildSig.Get()
			ui.Column().Key("alert-root").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Background(pal.Shell),
			).Children(func() {
				h.reg.BuildComposerAbove(zh, stateplugins.ComposerAboveReq{
					SessionID: "s-main",
					IsChild:   isChild,
				})
			})
		})
	}, 720, 180)
	alertTester.SetLocale("zh-Hans")
	alertTester.Frame()

	for _, want := range []string{"另有 1 个", "查看"} {
		if !alertTester.HasText(want) {
			t.Fatalf("ScheduledAlert missing %q in %q", want, alertTester.Texts())
		}
	}
	if _, found := alertTester.Find("知道了"); !found {
		t.Fatalf("ScheduledAlert missing dismiss icon button 知道了")
	}
	lightImg := alertTester.Image()
	darkSig.Set(true)
	alertTester.SetDark(true)
	alertTester.Frame()
	if lightImg.RGBAAt(4, 4) == alertTester.Image().RGBAAt(4, 4) {
		t.Fatal("expected dark mode background pixel to differ from light mode")
	}
	isChildSig.Set(true)
	alertTester.Frame()
	if alertTester.HasText("查看") {
		t.Fatal("ScheduledAlert must not render in child sessions")
	}
	isChildSig.Set(false)
	alertTester.Frame()

	// 点击通知条目：有会话 ID 跳失败会话，无会话 ID 跳定时任务页。
	h.app.MainWindow().NotifyOpen = true
	for _, n := range notifs {
		n.OnClick()
	}
	if h.app.MainWindow().NotifyOpen {
		t.Fatal("clicking notification item should close NotifyMenuOpen")
	}
	if h.plugin.UnseenFailureCount() != 0 {
		t.Fatalf("expected 0 unseen failures after clicking both notifications, got %d", h.plugin.UnseenFailureCount())
	}
	if len(h.openedSess) != 1 || h.openedSess[0] != ran1.LastSessionID {
		t.Fatalf("expected failed session opened from notification, got %v", h.openedSess)
	}
	if len(h.openedRail) != 1 || h.openedRail[0] != domain.RailPageID {
		t.Fatalf("expected scheduled rail page opened for launch failure notification, got %v", h.openedRail)
	}

	// 再次产生未看失败，测试 ScheduledAlert「查看」打开定时任务页并聚焦对应卡片、以及「知道了」收起提醒。
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ran1.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "rate limited"},
	})
	alertTester.Frame()
	if !alertTester.HasText("定时任务「夜间回归」失败：rate limited") {
		t.Fatalf("expected aligned failure message in alert, got %q", alertTester.Texts())
	}
	if err := alertTester.Click("查看"); err != nil {
		t.Fatalf("click look alert failed: %v", err)
	}
	alertTester.Frame()
	if h.plugin.UnseenFailureCount() != 0 || len(h.openedRail) != 2 || h.openedRail[1] != domain.RailPageID || h.plugin.focusTaskID != t1.ID {
		t.Fatalf("look alert should mark seen, open scheduled page, and focus task: unseen=%d rail=%v focus=%q",
			h.plugin.UnseenFailureCount(), h.openedRail, h.plugin.focusTaskID)
	}

	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ran1.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "second failure"},
	})
	alertTester.Frame()
	if err := alertTester.Click("知道了"); err != nil {
		t.Fatalf("click dismiss alert failed: %v", err)
	}
	alertTester.Frame()
	if h.plugin.UnseenFailureCount() != 0 || alertTester.HasText("查看") {
		t.Fatalf("dismiss should clear unseen failure and hide alert, unseen=%d texts=%q", h.plugin.UnseenFailureCount(), alertTester.Texts())
	}

	// 3. 校验 Cmd+K（无斜杠命令、无全局快捷键）与设置页快捷打开。
	if len(h.reg.SlashCommands(zh)) != 0 || h.reg.HandleGlobalShortcut("s-main") {
		t.Fatal("scheduled plugin must not register slash commands or global shortcuts")
	}
	cmdkEN := h.reg.CmdKEntries("s-main", en)
	if len(cmdkEN) != 2 || cmdkEN[0].Title != "Scheduled Tasks" || cmdkEN[1].Title != "Check Scheduled Tasks Now" {
		t.Fatalf("unexpected EN Cmd+K entries: %+v", cmdkEN)
	}
	cmdkEN[0].Run()
	cmdkEN[1].Run()
	if len(h.openedRail) != 3 {
		t.Fatalf("Cmd+K open page should invoke OpenScheduledPage, got %v", h.openedRail)
	}
	if len(h.app.PendingToasts) == 0 {
		t.Fatal("Cmd+K check now should emit summary toast")
	}

	// 设置页统计、策略说明与「打开定时任务页」按钮。
	h.app.Settings.SettingsOpen = true
	settingsTester := ui.NewTester(func() {
		pal := theme.Compute(false, s.Hex("#339cff"), 0.6)
		pal.Reduced = true
		ui.Column().Key("sched-set-root").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Background(pal.Shell),
		).Children(func() {
			h.plugin.BuildSettingsBody(zh)
		})
	}, 640, 260)
	settingsTester.SetLocale("zh-Hans")
	settingsTester.Frame()
	for _, want := range []string{"任务总数 2", "已启用 2", "未看失败 0", "调度与补跑策略", "打开定时任务页"} {
		if !settingsTester.HasText(want) {
			t.Fatalf("settings missing %q in %q", want, settingsTester.Texts())
		}
	}
	if err := settingsTester.Click("打开定时任务页"); err != nil {
		t.Fatalf("click settings open page failed: %v", err)
	}
	if h.app.Settings.SettingsOpen || len(h.openedRail) != 4 {
		t.Fatalf("settings quick open should close settings and open rail page: open=%v rail=%v", h.app.Settings.SettingsOpen, h.openedRail)
	}
	assertCleanScheduledSignals(t, alertTester)
	assertCleanScheduledSignals(t, settingsTester)
}

func TestScheduledHotDisableDualThemesSessionDeleteAndRace(t *testing.T) {
	h := newUIHarness(t)

	task, err := h.plugin.Store().Create(domain.Task{
		Name:      "晨报任务",
		Prompt:    "整理当日待办",
		Enabled:   true,
		Kind:      domain.ScheduleDaily,
		DailyTime: "09:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	ran, err := h.plugin.RunNow(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 会话失败后进入页面，应自动清除未查看失败角标但保留失败详情。
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ran.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "disk full"},
	})
	if h.plugin.UnseenFailureCount() != 1 {
		t.Fatalf("expected 1 unseen failure before entering page, got %d", h.plugin.UnseenFailureCount())
	}

	// 明暗双主题 + 中英文渲染定时任务页。
	darkSig := ui.NewSignal(false)
	locSig := ui.NewSignal("zh-Hans")
	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			pal := theme.Compute(darkSig.Get(), s.Hex("#339cff"), 0.6)
			pal.Reduced = true
			h.plugin.BuildRailPage(locales.In(locSig.Get()), domain.RailPageID, 900, 620)
		})
	}, 900, 620)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if h.plugin.UnseenFailureCount() != 0 {
		t.Fatalf("entering scheduled page must mark unseen failures as seen, got %d", h.plugin.UnseenFailureCount())
	}
	if !tester.HasText("失败：disk full") {
		t.Fatalf("page card should still display inline failure reason: %q", tester.Texts())
	}

	lightImg := tester.Image()
	tester.SetDark(true)
	tester.SetLocale("en")
	darkSig.Set(true)
	locSig.Set("en")
	tester.Frame()
	if lightImg.RGBAAt(4, 4) == tester.Image().RGBAAt(4, 4) {
		t.Fatal("scheduled page dark theme background must differ from light theme")
	}
	if !tester.HasText("Scheduled") || !tester.HasText("Start a conversation on a schedule and run a prompt in it.") || !tester.HasText("Failed: disk full") {
		t.Fatalf("English scheduled page missing labels: %q", tester.Texts())
	}
	if _, found := tester.Find("New"); !found {
		t.Fatal("English scheduled page missing New button")
	}
	assertCleanScheduledSignals(t, tester)

	// 会话删除事件应清理失效 LastSessionID。
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventSessionDeleted,
		SessionID: ran.LastSessionID,
		Deleted:   true,
	})
	if afterDel, _ := h.plugin.Store().Get(task.ID); afterDel.LastSessionID != "" {
		t.Fatalf("EventSessionDeleted should clear LastSessionID, got %q", afterDel.LastSessionID)
	}

	// 热停用：调度器完全停止且定时器已回收，全部扩展槽贡献清零。
	oldSched := h.plugin.Scheduler()
	h.mu.Lock()
	oldTimer := h.lastTimer
	h.mu.Unlock()
	if oldSched == nil || !oldSched.IsRunning() {
		t.Fatal("expected scheduler running before hot disable")
	}
	if err := h.reg.SetEnabled(domain.PluginID, false, nil); err != nil {
		t.Fatalf("hot disable failed: %v", err)
	}
	if h.plugin.Scheduler() != nil || oldSched.IsRunning() {
		t.Fatal("hot disable must stop scheduler cleanly")
	}
	if oldTimer == nil || !oldTimer.Stopped() {
		t.Fatal("hot disable must stop startup catchup timer")
	}
	if len(h.reg.RailPages(locales.In("zh-Hans"))) != 0 || len(h.reg.CmdKEntries("", locales.In("zh-Hans"))) != 0 || len(h.reg.NotificationItems(locales.In("zh-Hans"))) != 0 {
		t.Fatal("disabled plugin must not expose rail pages, Cmd+K, or notifications")
	}

	// 重新热启用：从磁盘恢复任务并重启调度器。
	if err := h.reg.SetEnabled(domain.PluginID, true, func(pid string) stateplugins.HostContext {
		return &stubHostCtx{app: h.app, reg: h.reg, pluginID: pid, ctx: h.app.RT.LifeCtx}
	}); err != nil {
		t.Fatalf("re-enable failed: %v", err)
	}
	if h.plugin.Scheduler() == nil || !h.plugin.Scheduler().IsRunning() {
		t.Fatal("re-enabled plugin must restart scheduler")
	}
	if len(h.plugin.Store().List()) != 1 {
		t.Fatalf("re-enabled plugin must restore persisted tasks, got %d", len(h.plugin.Store().List()))
	}

	// 并发安全验证（-race）：绑定单线程串行 UI 队列模拟真机 Window.Update，确保后台多协程触发 OnSessionEvent 时 UI 信号始终在唯一 UI 线程更新。
	uiCh := make(chan func(), 256)
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		for fn := range uiCh {
			fn()
		}
	}()
	h.app.RT.BindDispatch(func(fn func()) { uiCh <- fn })
	var wg sync.WaitGroup
	zh := locales.In("zh-Hans")
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = h.plugin.RailPages(zh)
				_ = h.plugin.NotificationItems(zh)
				_ = h.plugin.CmdKEntries("s1", zh)
				_ = h.plugin.UnseenFailureCount()
				h.plugin.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnFinished, SessionID: "s-none", Outcome: "completed"})
			}
		}()
	}
	wg.Wait()
	h.app.RT.BindDispatch(func(fn func()) {})
	close(uiCh)
	<-uiDone
}

func TestOverlapGuardSubagentsBgJobsAndWaitingApprovalBadge(t *testing.T) {
	h := newUIHarness(t)
	st := h.plugin.Store()
	task, err := st.Create(domain.Task{
		Name:            "巡检任务",
		Prompt:          "检查回归",
		Kind:            domain.ScheduleInterval,
		IntervalMinutes: 15,
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	runRes, err := h.plugin.RunNow(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("initial RunNow failed: %v", err)
	}
	sid := runRes.LastSessionID
	h.plugin.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnFinished, SessionID: sid, Outcome: "completed"})

	host := schedHost{p: h.plugin}
	if host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("idle session should not be considered running")
	}

	// 1. 未结束的子智能体（ChildTasks queued/running）阻塞叠跑。
	h.app.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID: "ct-sub-1", ParentID: sid, ChildID: "sub-child-1", Title: "后台审阅", Status: delivery.ChildTaskRunning,
	})
	if !host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("active subagent task must mark parent session running for overlap guard")
	}
	h.app.RT.Collab.ChildTasks().Complete("ct-sub-1")
	if host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("completed subagent task should release overlap guard")
	}

	// 2. 运行中的一次性后台命令阻塞叠跑；monitor、dev server 与 schedule_wakeup 不阻塞。
	bgMgr := bgjobs.NewManager(scratch.NewManager(t.TempDir()), nil, nil)
	t.Cleanup(func() { bgMgr.CloseAll() })
	h.app.RT.Ext.BgJobs = bgMgr

	// 2a. schedule_wakeup 唤醒定时器不阻塞。
	wMgr := wakeups.NewManager(nil, nil)
	t.Cleanup(func() { wMgr.Close() })
	h.app.RT.Ext.Wakeups = wMgr
	_, _, _ = wMgr.ScheduleWakeup(sid, "wc-1", 3600, "check status", "poll")
	if host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("schedule_wakeup must NOT block scheduled overlap guard")
	}

	// 2b. monitor 任务（KindMonitor / Standing）不阻塞。
	monJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: sid,
		Kind:      bgjobs.KindMonitor,
		Command:   "sleep 5",
		CWD:       t.TempDir(),
	})
	if err != nil {
		t.Fatalf("launch monitor job: %v", err)
	}
	if host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("monitor background job must NOT block scheduled overlap guard")
	}
	_ = bgMgr.Kill(monJob.ID, true)

	// 2c. 一次性后台命令（KindCommand）运行中必须阻塞叠跑，结束后放行。
	cmdJob, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: sid,
		Kind:      bgjobs.KindCommand,
		Command:   "sleep 5",
		CWD:       t.TempDir(),
	})
	if err != nil {
		t.Fatalf("launch one-shot command job: %v", err)
	}
	if !host.IsSessionRunning(context.Background(), sid) {
		t.Fatal("running one-shot background command must block scheduled overlap guard")
	}
	_ = bgMgr.Kill(cmdJob.ID, true)
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for host.IsSessionRunning(context.Background(), sid) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("stopped one-shot command should release overlap guard")
		}
	}

	// 3. 卡片「等待你处理」状态识别与琥珀点展示（覆盖审批请求与 ask_user 问答请求）。
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req:      agent.ApprovalRequest{SessionID: sid, ToolName: "ask_user", Title: "请确认发布环境"},
		HumanReq: &workflow.HumanRequest{SessionID: sid},
	})
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		h.plugin.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 760, 640)
	}, 760, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !tester.HasText("等待你处理") {
		t.Fatalf("scheduled card must display waiting-on-you indicator, texts=%q", tester.Texts())
	}
	assertCleanScheduledSignals(t, tester)
}

func TestScheduledDeactivateDuringIsSessionRunningNoDeadlock(t *testing.T) {
	h := newUIHarness(t)
	uiCh := make(chan func(), 8)
	h.app.RT.BindDispatch(func(fn func()) { uiCh <- fn })

	// 取出当前激活的调度器上下文，构造与生产一致的 schedHost 并让后台协程卡在 IsSessionRunning 的 UI 查询上。
	runCtx := h.plugin.activeRunCtx()
	host := schedHost{p: h.plugin, runCtx: runCtx}

	resCh := make(chan bool, 1)
	go func() {
		resCh <- host.IsSessionRunning(nil, "sess-deadlock-check")
	}()

	// 等待查询闭包确实已投递至 UI 队列，再在模拟 UI 主线程中直接调用 Deactivate（此时 UI 不消费队列）。
	select {
	case <-uiCh:
	case <-time.After(2 * time.Second):
		t.Fatal("IsSessionRunning 未将查询闭包投递到 UI 队列")
	}

	deactDone := make(chan error, 1)
	go func() {
		deactDone <- h.plugin.Deactivate(context.Background())
	}()

	select {
	case err := <-deactDone:
		if err != nil {
			t.Fatalf("Deactivate failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Deactivate 与后台 IsSessionRunning 发生互等死锁")
	}
	select {
	case running := <-resCh:
		if running {
			t.Fatal("Deactivate 取消后 IsSessionRunning 应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Deactivate 取消后 IsSessionRunning 未及时解除阻塞")
	}
}

func saveOptionalShot(t *testing.T, name string, img image.Image) {
	t.Helper()
	dir := os.Getenv("PLUME_SCHEDULED_SHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir shot dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create shot %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode shot %s: %v", name, err)
	}
}

func TestScheduledVisualParitySnapshotsAndStates(t *testing.T) {
	h := newUIHarness(t)
	locSig := ui.NewSignal("zh-Hans")
	darkSig := ui.NewSignal(false)
	w, ht := float32(1060), float32(760)

	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.5)
			pal.Reduced = true
			h.plugin.BuildRailPage(locales.In(locSig.Get()), domain.RailPageID, w, ht)
		})
	}, w, ht)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	saveOptionalShot(t, "01-empty-light-zh.png", tester.Image())

	tester.SetDark(true)
	darkSig.Set(true)
	tester.Frame()
	saveOptionalShot(t, "02-empty-dark-zh.png", tester.Image())

	// 构造覆盖全部状态的卡片：已停用每日任务、运行中每隔任务、等待处理任务、失败任务与刚新建高亮卡片。
	tester.SetDark(false)
	darkSig.Set(false)
	st := h.plugin.Store()
	_, _ = st.Create(domain.Task{
		ID:        "t-daily-paused",
		Name:      "每日代码巡检",
		Prompt:    "检查一下未提交的改动，指出其中的问题。",
		ProjectID: "proj-alpha",
		CWD:       "/Users/dev/workspace/plume",
		Enabled:   false,
		Kind:      domain.ScheduleDaily,
		DailyTime: "09:00",
		CreatedAt: h.clock.Now().Add(-3 * time.Hour).UnixMilli(),
	})
	tRun, _ := st.Create(domain.Task{
		ID:              "t-interval-running",
		Name:            "每小时测试回归",
		Prompt:          "运行单元测试并汇总任何失败的用例与根因。",
		ProjectID:       "proj-beta",
		CWD:             "/Users/dev/workspace/api-server",
		Enabled:         true,
		Kind:            domain.ScheduleInterval,
		IntervalMinutes: 60,
		CreatedAt:       h.clock.Now().Add(-2 * time.Hour).UnixMilli(),
	})
	ran, _ := h.plugin.RunNow(context.Background(), tRun.ID)
	tWait, _ := st.Create(domain.Task{
		ID:        "t-daily-waiting",
		Name:      "依赖升级检查",
		Prompt:    "检查是否有安全漏洞更新，提炼升级建议。",
		Enabled:   true,
		Kind:      domain.ScheduleDaily,
		DailyTime: "18:30",
		CreatedAt: h.clock.Now().Add(-time.Hour).UnixMilli(),
	})
	ranWait, _ := h.plugin.RunNow(context.Background(), tWait.ID)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{SessionID: ranWait.LastSessionID, ToolName: "bash", Title: "允许运行 npm audit"},
	})
	tFail, _ := st.Create(domain.Task{
		ID:        "t-failed",
		Name:      "夜间构建巡检",
		Prompt:    "拉取最新构建日志并定位报错。",
		CWD:       "/Users/dev/workspace/plume",
		Enabled:   true,
		Kind:      domain.ScheduleDaily,
		DailyTime: "02:00",
		CreatedAt: h.clock.Now().Add(-30 * time.Minute).UnixMilli(),
	})
	ranFail, _ := h.plugin.RunNow(context.Background(), tFail.ID)
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ranFail.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "provider 503 overloaded"},
	})
	_ = ran

	h.plugin.focusTaskID = tFail.ID
	h.plugin.notifyUI()
	tester.Frame()
	if h.plugin.litTaskID != tFail.ID {
		t.Fatalf("expected focused card litTaskID=%q, got %q", tFail.ID, h.plugin.litTaskID)
	}
	saveOptionalShot(t, "03-populated-light-zh.png", tester.Image())

	tester.SetDark(true)
	darkSig.Set(true)
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveOptionalShot(t, "04-populated-dark-zh.png", tester.Image())

	// 打开第一张卡片的「小时」下拉弹层并截图（推进时间完成浮层 150ms 淡入）。
	tester.SetDark(false)
	darkSig.Set(false)
	h.plugin.litTaskID = ""
	if h.plugin.pageScroll != nil {
		h.plugin.pageScroll.ScrollTo(0, 0)
	}
	h.plugin.notifyUI()
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	h.plugin.openTimeMenu = &openTimePicker{taskID: "t-daily-paused", part: timePartHour, justOpened: true}
	h.plugin.notifyOverlay()
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveOptionalShot(t, "05-time-popover-light.png", tester.Image())
	h.plugin.openTimeMenu = nil
	h.plugin.notifyOverlay()

	// 打开删除确认弹窗并截图（浅色与暗色）。
	h.plugin.confirmDelete = &pendingDeleteConfirm{taskID: "t-daily-paused", taskName: "每日代码巡检"}
	h.plugin.notifyOverlay()
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveOptionalShot(t, "06-delete-confirm-light.png", tester.Image())
	tester.SetDark(true)
	darkSig.Set(true)
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveOptionalShot(t, "07-delete-confirm-dark.png", tester.Image())
	h.plugin.confirmDelete = nil
	h.plugin.notifyOverlay()

	// 英文界面快照。
	tester.SetDark(false)
	tester.SetLocale("en")
	darkSig.Set(false)
	locSig.Set("en")
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveOptionalShot(t, "08-populated-light-en.png", tester.Image())
	assertCleanScheduledSignals(t, tester)

	// ScheduledAlert 亮/暗双色快照（2 条未看失败：主消息 + 另有 1 个 + 查看 + X）。
	_, _ = st.RecordLaunchError("t-daily-paused", h.clock.Now().Add(time.Second), "no available model configured")
	h.reg.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: ranFail.LastSessionID,
		Outcome:   "failed",
		Metadata:  map[string]string{"error": "provider 503 overloaded"},
	})
	alertDarkSig := ui.NewSignal(false)
	alertTester := ui.NewTester(func() {
		ui.Dynamic(func() {
			pal := theme.Compute(alertDarkSig.Get(), theme.AccentBlue, 0.5)
			pal.Reduced = true
			ui.Column().Key("alert-shot-root").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Background(pal.Shell),
			).Children(func() {
				h.reg.BuildComposerAbove(locales.In("zh-Hans"), stateplugins.ComposerAboveReq{
					SessionID: "s-main",
				})
			})
		})
	}, 864, 96)
	alertTester.SetLocale("zh-Hans")
	alertTester.Frame()
	saveOptionalShot(t, "09-alert-light-zh.png", alertTester.Image())
	alertTester.SetDark(true)
	alertDarkSig.Set(true)
	alertTester.Frame()
	saveOptionalShot(t, "10-alert-dark-zh.png", alertTester.Image())
	assertCleanScheduledSignals(t, alertTester)
}
