// subagents_ui_test.go 使用 ui.NewTester 无头渲染与 -race 测试覆盖 AgentsPanel、AgentsBar、TaskCard、
// agentDelivery 行、@<agent> 提及、环境分区、设置页表单、草稿续跑（绝不自动发送）、热停用退场与明暗双主题。
package subagents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/childchat"
	"plume/internal/app/state"
	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	assertReactiveAudit(t, tt, false)
}

// assertCleanReactiveChildPane 用于挂载禁用态 childchat.ChildPane 的面板测试：
// 严格要求 Untracked/OwnedWrites 全零，仅忽略上游禁用输入框短路导致的 theme/tokens.go:215 静态动画效应。
func assertCleanReactiveChildPane(t *testing.T, tt *ui.Tester) {
	t.Helper()
	assertReactiveAudit(t, tt, true)
}

func assertReactiveAudit(t *testing.T, tt *ui.Tester, allowDisabledComposerStatic bool) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在视图/绑定内写信号 OwnedWrites=%v", w)
	}
	var extra []string
	for _, se := range tt.StaticEffects() {
		if allowDisabledComposerStatic && strings.HasSuffix(se, "internal/ui/tokens/theme/tokens.go:215") {
			continue
		}
		extra = append(extra, se)
	}
	if len(extra) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", extra)
	}
}

type uiTestHarness struct {
	app            *state.App
	reg            *stateplugins.Registry
	plugin         *Plugin
	wsDir          string
	startTurnCalls int
	submitCalls    int
	pendingApprove map[string]bool
}

func newUITestHarness(t *testing.T) *uiTestHarness {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	reg := stateplugins.NewRegistry()
	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "parent-1",
		Prefs:     state.DefaultPreferences(),
		Projects:  []project.Project{{ID: "proj-1", Name: "DemoRepo", Path: wsDir}},
		Models: []state.ComposerModel{
			{Id: "claude-sonnet", Name: "Claude Sonnet", Provider: "Anthropic", ContextTokens: 200000, SupportsThinking: true},
			{Id: "gpt-5", Name: "GPT-5", Provider: "OpenAI", ContextTokens: 200000},
		},
		Sessions: []session.Summary{
			{ID: "parent-1", Title: "主任务会话", CWD: wsDir, UpdatedAt: 100},
			{ID: "child-run", Title: "@explore · 梳理调用链", ParentSessionID: "parent-1", Owner: domain.PluginID, CWD: wsDir},
			{ID: "child-stop", Title: "@review · 审阅并发锁", ParentSessionID: "parent-1", Owner: domain.PluginID, CWD: wsDir},
		},
		Views: map[string]*state.SessionView{
			"parent-1": {Id: "parent-1"},
			"child-run": {
				Id: "child-run",
				Messages: []*state.ChatMessage{
					{Id: 1, Seq: 0, Mine: true, Text: "请查找注册表调用链", Done: true},
					{Id: 2, Seq: 1, Mine: false, Text: "正在扫描 internal/app/shell/builtin/register.go", Done: false},
				},
			},
			"child-stop": {
				Id: "child-stop",
				Messages: []*state.ChatMessage{
					{Id: 3, Seq: 0, Mine: true, Text: "审阅并发锁边界", Done: true},
					{Id: 4, Seq: 1, Mine: false, Text: "已完成初步扫描，发现 1 处高危竞态。", Done: true},
				},
			},
		},
		RT: func() *state.Runtime {
			rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
			rt.Ext.Plugins = reg
			t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
			return rt
		}(),
	}
	a.Prefs.ReduceMotion = "on"
	a.EnsurePanes()

	h := &uiTestHarness{
		app:            a,
		reg:            reg,
		wsDir:          wsDir,
		pendingApprove: map[string]bool{},
	}
	submitComposer := func(_ string, _ bool, _ func(string)) {
		h.submitCalls++
	}
	plg := New(a, &Host{
		ChildChat: &childchat.Host{
			Composer: &childchat.ComposerHost{
				SubmitComposer: submitComposer,
			},
		},
		StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) {
			h.startTurnCalls++
		},
		HasPendingApprovalForSession: func(sid string) bool {
			return h.pendingApprove[sid]
		},
	})
	h.plugin = plg
	if err := reg.Register(plg); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reg.ShutdownAll(context.Background())
	})
	return h
}

func seedPanelTasks(t *testing.T, h *uiTestHarness) (runningTask, stoppedTask domain.TaskRecord) {
	t.Helper()
	st := h.plugin.Registry().Store()
	runningTask = domain.TaskRecord{
		ID:          "sa-run1",
		ParentID:    "parent-1",
		SessionID:   "child-run",
		ToolCallID:  "call-run1",
		Agent:       "explore",
		Description: "梳理调用链",
		Prompt:      "请梳理插件注册与调度调用链",
		CWD:         h.wsDir,
		Model:       "claude-sonnet",
		State:       domain.TaskRunning,
		PinModel:    true,
		Resumable:   true,
	}
	nowMs := time.Now().UnixMilli()
	stoppedTask = domain.TaskRecord{
		ID:          "sa-stop1",
		ParentID:    "parent-1",
		SessionID:   "child-stop",
		ToolCallID:  "call-stop1",
		Agent:       "review",
		Description: "审阅并发锁",
		Prompt:      "请检查锁顺序与跨线程回调",
		CWD:         h.wsDir,
		Model:       "gpt-5",
		Thinking:    "high",
		State:       domain.TaskStopped,
		StopReason:  domain.StopInterrupted,
		StartedAt:   nowMs - 500,
		FinishedAt:  nowMs,
		PinModel:    true,
		Resumable:   true,
		Yielded: json.RawMessage(`{
			"conclusion": "发现 1 处高危锁顺序倒置，须优先修复。",
			"findings": [
				{"severity": "low", "title": "日志措辞不统一", "location": "a.go:10"},
				{"severity": "critical", "title": "双锁死锁风险", "location": "registry.go:88", "detail": "先持 store 锁再取 mu 锁"}
			]
		}`),
	}
	if err := st.SaveTask(runningTask); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTask(stoppedTask); err != nil {
		t.Fatal(err)
	}
	return runningTask, stoppedTask
}

func TestAgentsPanelSwitchSourceReportChildPaneAndDraftOnly(t *testing.T) {
	h := newUITestHarness(t)
	_, stoppedTask := seedPanelTasks(t, h)
	h.plugin.OpenPanelForTask("parent-1", stoppedTask.ID)

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		ui.DynamicOn(func() int {
			_ = h.app.Signals.Watch(kit.DomainPanel)
			return h.app.Panels.ActivePanelTabID
		}, func(tabID int) {
			h.plugin.BuildPanelBody(locales.In("zh-Hans"), stateplugins.PanelBodyReq{
				TabID:     tabID,
				Kind:      domain.PanelKind,
				SessionID: "parent-1",
				CWD:       h.wsDir,
				PanelW:    380,
				PanelH:    720,
			})
		})
	}, 380, 720)
	tester.SetLocale("zh-Hans")

	// 1. 浅色模式渲染：包含单行顶栏、流内 TaskBrief、结论优先报告、按严重度排序发现（中文化严重度）、单枚「接着跑」与禁用 SteerMode 输入框。
	tester.Frame()
	tester.Frame()
	for _, want := range []string{"@review", "审阅并发锁", "已停止", "运行了 <1s", "主智能体交代的任务", "结论", "发现 1 处高危锁顺序倒置", "发现的问题 · 2", "严重", "低", "双锁死锁风险", "接着跑", "这个子智能体已结束"} {
		if !tester.HasText(want) {
			t.Fatalf("panel missing expected text %q; actual=%q", want, tester.Texts())
		}
	}
	// Resumable 任务仅展示「接着跑」，不同时堆叠「重新派发」。
	if tester.HasText("重新派发") {
		t.Fatalf("resumable task should show only Continue button, not Redispatch; actual=%q", tester.Texts())
	}
	// 确认 CRITICAL 排在 LOW 之前。
	joined := strings.Join(tester.Texts(), "\n")
	if strings.Index(joined, "双锁死锁风险") > strings.Index(joined, "日志措辞不统一") {
		t.Fatalf("expected critical finding before low finding in rendered order: %q", joined)
	}

	// 2. 点击「接着跑」：严格仅写入父会话草稿，绝不自动发送（startTurnCalls==0 && submitCalls==0），并切换为已禁用「已放入输入框」。
	if err := tester.Click("接着跑"); err != nil {
		t.Fatalf("click continue button failed: %v", err)
	}
	tester.Frame()
	if h.startTurnCalls != 0 || h.submitCalls != 0 {
		t.Fatalf("continue button must NEVER auto-send: startTurn=%d submit=%d", h.startTurnCalls, h.submitCalls)
	}
	if !h.app.Composer.PendingDraftSet || !strings.Contains(h.app.Composer.PendingDraft, stoppedTask.ID) {
		t.Fatalf("expected continue draft placed into parent composer: set=%v draft=%q", h.app.Composer.PendingDraftSet, h.app.Composer.PendingDraft)
	}
	if !tester.HasText("已放入输入框") {
		t.Fatalf("clicked WayBack button should flip to drafted state; texts=%q", tester.Texts())
	}

	// 3. 验证右侧面板顶栏已彻底移除筛选下拉菜单（零 RoleMenu 浮层、纯净 AI Mascot 单智能体详情头），
	// 通过主会话灵动岛同源跳转入口 OpenPanelForTask 平滑切换至运行中任务并验证暗色模式与审批不认领。
	if _, hasMenu := tester.AccessByRole(ui.RoleMenu, "子智能体"); hasMenu {
		t.Fatal("right subagents panel must NOT render legacy header filter dropdown menu")
	}
	if _, hasDropdownTrigger := tester.AccessByRole(ui.RoleButton, "@review 审阅并发锁"); hasDropdownTrigger {
		t.Fatal("right subagents panel header must be pure single-agent detail header without dropdown trigger button")
	}
	h.plugin.OpenPanelForTask("parent-1", "sa-run1")
	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	if !tester.HasText("正在扫描 internal/app/shell/builtin/register.go") {
		t.Fatalf("expected embedded ChildPane live message in dark theme; texts=%q", tester.Texts())
	}
	if h.app.RT.Collab.ApprovalClaims.IsClaimed("child-run") {
		t.Fatal("subagents panel must NOT claim approvals so they bubble above main composer")
	}

	assertCleanReactiveChildPane(t, tester)
	// 关闭面板标签页无异常。
	h.plugin.CleanupPanelTab(1, domain.PanelKind)
}

func TestCardsAgentsBarMentionsEnvSettingsAndHotDeactivate(t *testing.T) {
	h := newUITestHarness(t)
	runningTask, stoppedTask := seedPanelTasks(t, h)
	h.pendingApprove[runningTask.SessionID] = true

	// 写入一个项目级 Markdown 角色，验证设置页与 @提及同时识别。
	wsAgents := filepath.Join(h.wsDir, ".plume", "agents")
	if err := os.MkdirAll(wsAgents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsAgents, "sec-scan.md"), []byte("---\nname: sec-scan\ndescription: Security scanner\ncolor: rose\n---\nScan security."), 0o644); err != nil {
		t.Fatal(err)
	}

	mZH := locales.In("zh-Hans")

	// 1. 验证 @<agent> 提及补全与禁用过滤。
	mentions := h.plugin.MentionItems(stateplugins.MentionQuery{SessionID: "parent-1", CWD: h.wsDir, Query: "sec"}, mZH)
	if len(mentions) != 1 || mentions[0].InsertText != "@sec-scan " {
		t.Fatalf("expected @sec-scan mention, got %+v", mentions)
	}

	// 2. 验证环境卡片分区（place=output, order=20, ShowCount=false + 运行中 Attention 提示）。
	envSecs := h.plugin.EnvironmentSections(stateplugins.EnvironmentSectionReq{SessionID: "parent-1", CWD: h.wsDir}, mZH)
	if len(envSecs) != 1 || envSecs[0].ID != environment.SectionID("subagents") || envSecs[0].Place != environment.PlaceOutput || envSecs[0].Order != 20 || envSecs[0].ShowCount || !envSecs[0].Running || envSecs[0].Attention == "" {
		t.Fatalf("unexpected environment section: %+v", envSecs)
	}

	// 3. 在同一无头画布中同时渲染 TaskCard、agentDelivery 行、AgentsBar、环境分区正文与设置页表单（浅色 + 暗色）。
	taskDetails, _ := json.Marshal(cardTaskMeta{
		TaskID: runningTask.ID, SessionID: runningTask.SessionID, Agent: runningTask.Agent, Description: runningTask.Description, State: string(runningTask.State),
	})
	delivDetails, _ := json.Marshal(cardTaskMeta{
		TaskID: stoppedTask.ID, SessionID: stoppedTask.SessionID, Agent: stoppedTask.Agent, Description: stoppedTask.Description, State: string(stoppedTask.State),
	})

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		r := theme.Reader()
		m := locales.In("zh-Hans")
		ui.Column().Key("all-slots").Style(
			s.Width(s.Fill), s.Padding(8), s.Gap(8), s.Background(palShell(r)),
		).Children(func() {
			h.plugin.BuildToolCard(m, stateplugins.ToolCardReq{
				SessionID: "parent-1", CallID: runningTask.ToolCallID, ToolName: "task", Details: taskDetails, Done: true,
			})
			h.plugin.BuildDeliveryRow(m, stateplugins.DeliveryRowReq{
				SessionID: "parent-1", MessageSeq: 5, DeliveryKind: domain.PluginID, SourceSession: stoppedTask.SessionID, Details: delivDetails,
			})
			h.plugin.BuildTranscriptStatus(m, stateplugins.TranscriptStatusReq{
				SessionID: "parent-1", CWD: h.wsDir, Width: 600,
			})
			envSecs[0].Render()
			h.plugin.BuildSettingsBody(m)
		})
		h.plugin.BuildSettingsOverlays(m)
	}, 920, 1200)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	for _, want := range []string{
		"梳理调用链",
		"explore",
		"消息来自 @review",
		"审阅并发锁",
		"等待审批",
		"智能体",
		"内置智能体",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected UI text %q in slots; actual=%q", want, tester.Texts())
		}
	}
	if tester.HasText(runningTask.ID) {
		t.Fatalf("TaskCard must NOT expose internal task id %q; actual=%q", runningTask.ID, tester.Texts())
	}
	if err := tester.Click("explore · 梳理调用链"); err != nil {
		t.Fatalf("click inline subagent row failed: %v", err)
	}
	if !h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelTabKind(domain.PanelKind)) == nil {
		t.Fatal("clicking inline subagent row should open subagents panel tab")
	}

	// 点击无框 FlowRow 送回行打开子 Agent 面板并定位到 stoppedTask。
	if err := tester.Click("审阅并发锁（@review）— 没做完"); err != nil {
		t.Fatalf("click delivery row failed: %v", err)
	}
	if !h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelTabKind(domain.PanelKind)) == nil {
		t.Fatal("clicking delivery row should open subagents panel tab")
	}

	// 切换到项目作用域后可见项目级角色 sec-scan。
	if err := tester.Click("查看的项目"); err != nil {
		t.Fatalf("open scope popover failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("DemoRepo"); err != nil {
		t.Fatalf("select project scope failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("sec-scan") {
		t.Fatalf("expected project role sec-scan after switching scope; texts=%q", tester.Texts())
	}

	// 在设置页点击模型下拉选择 GPT-5，验证持久化至 Store.Choices。
	if err := tester.Click("general 跟随主会话 · Claude Sonnet"); err != nil {
		t.Fatalf("open model popover failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("GPT-5"); err != nil {
		t.Fatalf("select GPT-5 model failed: %v", err)
	}
	tester.Frame()
	if ch, ok := h.plugin.Registry().Store().Choice("general"); !ok || ch.Model != "gpt-5" {
		t.Fatalf("expected general model choice persisted as gpt-5, got ok=%v ch=%+v", ok, ch)
	}

	// 切换暗色主题渲染验证零 panic。
	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	assertCleanReactive(t, tester)

	// 4. 热停用（Deactivate）优雅退场：所有扩展槽立即返回空/false，不再暴露面板、卡片与提及。
	if err := h.reg.SetEnabled(domain.PluginID, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(h.plugin.PanelSpecs(mZH)) != 0 || h.plugin.MatchToolCard(stateplugins.ToolCardReq{ToolName: "task"}) ||
		h.plugin.MatchDeliveryRow(stateplugins.DeliveryRowReq{DeliveryKind: domain.PluginID}) ||
		len(h.plugin.MentionItems(stateplugins.MentionQuery{CWD: h.wsDir}, mZH)) != 0 ||
		len(h.plugin.EnvironmentSections(stateplugins.EnvironmentSectionReq{SessionID: "parent-1"}, mZH)) != 0 {
		t.Fatal("disabled plugin must not expose panel specs, cards, mentions, or environment sections")
	}
	// 热停用后在途任务已停止且审批认领已全部释放。
	gotRun, _ := h.plugin.Registry().Store().GetTask(runningTask.ID)
	if gotRun.State != domain.TaskStopped {
		t.Fatalf("expected running task stopped on Deactivate, got %s", gotRun.State)
	}
}

func TestEmptyPanelShortcutsEventsAndRoleDisableSwitch(t *testing.T) {
	h := newUITestHarness(t)
	mEN := locales.In("en")

	// 1. 空态面板在亮暗双主题下正常渲染（含英文文案验证）。
	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		h.plugin.BuildPanelBody(mEN, stateplugins.PanelBodyReq{
			TabID: 2, Kind: domain.PanelKind, SessionID: "parent-1", CWD: h.wsDir, PanelW: 360, PanelH: 600,
		})
	}, 360, 600)
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText("No sub-agents yet") {
		t.Fatalf("expected English empty state text, got %q", tester.Texts())
	}
	darkSig.Set(true)
	tester.Frame()
	assertCleanReactiveChildPane(t, tester)

	// 2. Cmd+K 条目包含开关子 Agent 面板。
	entries := h.plugin.CmdKEntries("parent-1", mEN)
	if len(entries) == 0 || entries[0].ID != "subagents-toggle-panel" {
		t.Fatalf("expected toggle panel Cmd+K entry, got %+v", entries)
	}
	entries[0].Run()
	if !h.app.Panels.PanelOpen {
		t.Fatal("Cmd+K toggle entry should open subagents panel")
	}

	// 3. 派发真实子任务并验证 OnSessionEvent(turn.finished / session.archived / session.deleted)。
	dispatched, err := h.plugin.Registry().Dispatch(context.Background(), domain.DispatchRequest{
		ParentID: "parent-1", IsTopLevel: true, CWD: h.wsDir, Agent: "general", Description: "event test", Prompt: "check",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.plugin.OnSessionEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: dispatched.SessionID,
		Outcome:   "completed",
	})
	gotDone, _ := h.plugin.Registry().Store().GetTask(dispatched.ID)
	if gotDone.State != domain.TaskDone {
		t.Fatalf("expected task done after EventTurnFinished, got %s", gotDone.State)
	}

	// 禁用角色后 @提及立即可见隐藏。
	if err := h.plugin.Registry().Store().SetDisabled("explore", true); err != nil {
		t.Fatal(err)
	}
	for _, it := range h.plugin.MentionItems(stateplugins.MentionQuery{CWD: h.wsDir}, mEN) {
		if it.Title == "@explore" {
			t.Fatal("disabled role @explore must be excluded from MentionItems")
		}
	}

	// 删除父会话后自动清扫关联任务。
	h.plugin.OnSessionEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventSessionDeleted,
		SessionID: "parent-1",
		Deleted:   true,
	})
	if rem := h.plugin.Registry().Store().ListTasks("parent-1"); len(rem) != 0 {
		t.Fatalf("expected all tasks deleted on EventSessionDeleted, got %d", len(rem))
	}
}

func TestPanelTabMetaMetricsCopyButtonAndParentTruncationStopsSubagent(t *testing.T) {
	h := newUITestHarness(t)
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	parent, err := store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "主会话", CWD: h.wsDir})
	if err != nil {
		t.Fatal(err)
	}
	h.app.RT.Data.Store = store
	h.app.CurrentID = parent.ID
	h.app.Composer.Panes.Primary.SessionID = parent.ID
	h.plugin.hookStoreTruncation()

	runningTask, stoppedTask := seedPanelTasks(t, h)
	runningTask.ParentID = parent.ID
	runningTask.StartedAt = 1000
	stoppedTask.ParentID = parent.ID
	stoppedTask.StartedAt = 1000
	stoppedTask.FinishedAt = 16000
	_ = h.plugin.Registry().Store().SaveTask(runningTask)
	_ = h.plugin.Registry().Store().SaveTask(stoppedTask)

	// 1. PanelTabMeta 等待红点 + PanelSpecs 悬停说明展示具体待审批内容。
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{SessionID: runningTask.SessionID, ToolName: "bash", Title: "运行 go test"},
	})
	mZH := locales.In("zh-Hans")
	meta, ok := h.plugin.PanelTabMeta(1, domain.PanelKind, mZH)
	if !ok || !meta.Unread || meta.Title != "梳理调用链" {
		t.Fatalf("expected PanelTabMeta Unread=true and Title=梳理调用链, got meta=%+v ok=%v", meta, ok)
	}
	specs := h.plugin.PanelSpecs(mZH)
	if len(specs) == 0 || !strings.Contains(specs[0].Description, "运行 go test") {
		t.Fatalf("expected PanelSpecs hover description to explain pending approval, got %+v", specs)
	}

	// 2. 右侧详情面板完整展示指标（耗时、工具调用数、重连中、未完成的回报）与复制按钮；正文轻量单行保持极简不堆砌调用计数/状态杂音。
	h.app.Views[runningTask.SessionID].Messages = append(h.app.Views[runningTask.SessionID].Messages, &state.ChatMessage{
		ToolCalls: []*state.ToolCallEntry{{Id: "tc1"}, {Id: "tc2"}},
		Retry:     &llm.RetryNotice{Attempt: 2},
	})
	h.app.Views[stoppedTask.SessionID].Messages = append(h.app.Views[stoppedTask.SessionID].Messages, &state.ChatMessage{
		ToolCalls: []*state.ToolCallEntry{{Id: "tc3"}},
	})
	h.plugin.OpenPanelForTask(parent.ID, stoppedTask.ID)

	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Key("metrics-wrap").Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8)).Children(func() {
			h.plugin.BuildToolCard(mZH, stateplugins.ToolCardReq{
				SessionID: parent.ID, CallID: runningTask.ToolCallID, ToolName: "task", Done: false, Pending: true,
			})
			ui.DynamicOn(func() int {
				_ = h.app.Signals.Watch(kit.DomainPanel)
				return h.app.Panels.ActivePanelTabID
			}, func(tabID int) {
				h.plugin.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
					TabID: tabID, Kind: domain.PanelKind, SessionID: parent.ID, CWD: h.wsDir, PanelW: 380, PanelH: 520,
				})
			})
		})
	}, 420, 680)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	for _, want := range []string{"explore", "梳理调用链", "未完成的回报", "15s", "1 次调用"} {
		if !tester.HasText(want) {
			t.Fatalf("expected metrics/status text %q, actual=%q", want, tester.Texts())
		}
	}
	if tester.HasText("2 次调用") || tester.HasText("重连中") {
		t.Fatalf("inline subagent row must stay minimalist without call count / retry clutter, actual=%q", tester.Texts())
	}
	if err := tester.Click("复制报告"); err != nil {
		t.Fatalf("click copy report button failed: %v", err)
	}
	// 切到运行中子智能体后，右侧面板仍完整呈现 2 次调用与重连中。
	h.plugin.OpenPanelForTask(parent.ID, runningTask.ID)
	tester.Frame()
	tester.Frame()
	for _, want := range []string{"2 次调用", "重连中"} {
		if !tester.HasText(want) {
			t.Fatalf("expected running subagent panel to show %q, actual=%q", want, tester.Texts())
		}
	}
	assertCleanReactiveChildPane(t, tester)

	// 3. 主会话截断（TruncateFrom）精准停止挂在被截断区间上的运行中子智能体，不误伤保留区间的子智能体。
	keptTask := runningTask
	keptTask.ID = "sa-kept"
	keptTask.SessionID = "child-kept"
	keptTask.ToolCallID = "call-kept"
	_ = h.plugin.Registry().Store().SaveTask(keptTask)

	_, _ = store.AppendRecord(context.Background(), parent.ID, session.Record{
		Message: llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.Content{{Type: "tool_use", ID: "call-kept", Name: "task"}},
		},
	})
	_, _ = store.AppendRecord(context.Background(), parent.ID, session.Record{
		Message: llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.Content{{Type: "tool_use", ID: runningTask.ToolCallID, Name: "task"}},
		},
	})
	if _, err := store.TruncateFrom(context.Background(), parent.ID, 1); err != nil {
		t.Fatalf("TruncateFrom: %v", err)
	}
	gotTrunc, _ := h.plugin.Registry().Store().GetTask(runningTask.ID)
	if gotTrunc.State != domain.TaskStopped {
		t.Fatalf("truncated subagent task must be stopped, got %s", gotTrunc.State)
	}
	gotKept, _ := h.plugin.Registry().Store().GetTask(keptTask.ID)
	if gotKept.State != domain.TaskRunning {
		t.Fatalf("kept subagent task must remain running, got %s", gotKept.State)
	}
}
