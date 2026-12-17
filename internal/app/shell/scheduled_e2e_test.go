// scheduled_e2e_test.go 在真实桌面壳层（shell + RegisterBuiltinContractPlugins + wirePluginRuntimeV2 + ui.NewTester）中端到端验证：
// 14 个纯契约内置插件全量目录呈现、活动栏「定时任务」独立页与 Cmd+K 路由、经纯契约 UI RPC 创建与立即运行（CauseRuntime）、
// Esc 与 OpenSession 自动返回聊天、失败后主输入框上方 SlotComposerAbove 提醒条与宿主通知中心聚合，以及热停用自动退场并停宿主调度器。
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskoverlays "plume/internal/app/desktop/overlays"
	"plume/internal/app/shell/pluginops/collab"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	scheduleddomain "plume/internal/plugin/builtin/scheduled"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/tokens/icons"
)

var scheduledTestMountSeq atomic.Uint64

func invokeScheduledRPCWithHarness(t *testing.T, h *harness, pluginRT *pluginruntime.Runtime, method string, args any) pluginapi.UIRPCResponse {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal %s args: %v", method, err)
	}
	type rpcOut struct {
		resp pluginapi.UIRPCResponse
		err  error
	}
	ch := make(chan rpcOut, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			instGen  string
			mountSeq uint64
			callErr  error
		)
		if h.app.pluginUIMgr != nil {
			if pid, gen, seq, _, ok := h.app.pluginUIMgr.ActiveSurfaceIdentity(scheduleddomain.RailPageID); ok && pid == scheduleddomain.PluginID {
				instGen, mountSeq = gen, seq
			}
		}
		if instGen == "" || mountSeq == 0 {
			mountSeq = scheduledTestMountSeq.Add(1)
			if _, instGen, callErr = pluginRT.MountUI(ctx, scheduleddomain.PluginID, pluginapi.UIMountRequest{
				SurfaceID: scheduleddomain.RailPageID,
				SlotID:    scheduleddomain.RailPageID,
				Kind:      pluginapi.UISlotPage,
				MountSeq:  mountSeq,
			}); callErr != nil {
				ch <- rpcOut{err: callErr}
				return
			}
		}
		resp, callErr := pluginRT.InvokeUIRPC(ctx, scheduleddomain.PluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
			SurfaceID: scheduleddomain.RailPageID,
			Method:    method,
			Args:      rawArgs,
		})
		ch <- rpcOut{resp: resp, err: callErr}
	}()
	var out rpcOut
	h.applyUntil("执行纯契约定时任务 RPC "+method, func() bool {
		select {
		case out = <-ch:
			return true
		default:
			return false
		}
	})
	if out.err != nil {
		t.Fatalf("InvokeUIRPC %s 失败: %v", method, out.err)
	}
	return out.resp
}

func TestScheduledM5SevenPluginsRailPageRunAlertAndNotifications(t *testing.T) {
	h := newSplitE2EHarness(t)
	// 通过定时任务宿主注入点记录触发参数与会话 ID，避免真实网络/流式依赖。
	var turnMu sync.Mutex
	var launchedSID string
	var launchedPrompt string
	if err := h.app.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{}, func(view *state.SessionView, text string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		turnMu.Lock()
		launchedSID = view.Id
		launchedPrompt = text
		turnMu.Unlock()
		return true
	}); err != nil {
		t.Fatalf("ConfigureScheduled 失败: %v", err)
	}
	pluginRT := attachContractPluginsForCollabE2E(t, h)
	m := locales.In("zh-Hans")

	// 1. 校验 14 个纯契约内置插件在唯一目录全量呈现。
	cat := h.app.actions.PluginCatalog(m)
	if len(cat) != 14 {
		t.Fatalf("期望 14 个纯契约内置插件，实际=%d (%+v)", len(cat), cat)
	}
	byID := map[string]stateplugins.PluginOverview{}
	for _, item := range cat {
		if item.Source != stateplugins.SourceBuiltin || item.Origin != "builtin" {
			t.Fatalf("内置插件应为 SourceBuiltin/builtin，got=%+v", item)
		}
		byID[item.ID] = item
	}
	if wtMeta := byID["plume.worktree"]; wtMeta.Category != stateplugins.CategoryWorkspace || wtMeta.Icon != icons.GitFork {
		t.Fatalf("plume.worktree 目录分类与图标应为 CategoryWorkspace/GitFork，got=%+v", wtMeta)
	}
	if scMeta := byID["plume.scheduled"]; scMeta.Category != stateplugins.CategoryWorkflow || scMeta.Icon != icons.Clock {
		t.Fatalf("plume.scheduled 目录分类与图标应为 CategoryWorkflow/Clock，got=%+v", scMeta)
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPlugins
	h.app.Signals.Notify()
	h.settle()
	for _, item := range cat {
		if !h.tester.HasText(item.Name) {
			t.Fatalf("设置 › 插件页未渲染 %q (%s)", item.Name, item.ID)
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

	// 2. 通过顶栏「搜索」打开 Cmd+K 过滤并点击纯契约命令「定时任务」进入独立主舞台页面。
	if !h.app.panels.frame.HasRailPage(collab.ScheduledRailPageKey) {
		t.Fatalf("插件 UI 适配器缺少纯契约定时任务独立页 %q", collab.ScheduledRailPageKey)
	}
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("点击顶栏「搜索」失败: %v", err)
	}
	h.settle()
	h.tester.Type("定时任务")
	h.applyUntil("Cmd+K 展示纯契约「定时任务」入口", func() bool {
		_, ok := h.tester.Find("定时任务")
		return ok
	})
	if err := h.tester.Click("定时任务"); err != nil {
		t.Fatalf("点击命令面板「定时任务」失败: %v", err)
	}
	h.applyUntil("通过纯契约命令打开定时任务独立页", func() bool {
		return h.app.MainWindow().ActivePluginRailPage == collab.ScheduledRailPageKey
	})
	h.settle()
	if h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("定时任务独立页应全屏呈现并隐藏主聊天正文，texts=%q", h.tester.Texts())
	}

	// 3. 经纯契约 UI RPC 创建任务并立即运行，验证顶层会话与 CauseRuntime。
	saveResp := invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:      "构建健康巡检",
			Prompt:    "检查最新构建与失败用例",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "09:00",
		},
	})
	var saved struct {
		Task pluginapi.ScheduledTask `json:"task"`
	}
	if err := json.Unmarshal(saveResp.Result, &saved); err != nil || saved.Task.ID == "" {
		t.Fatalf("解析 scheduled.save 响应失败：err=%v raw=%s", err, string(saveResp.Result))
	}
	if got := len(h.app.collab.Scheduled().Scheduler().ListTasks()); got != 1 {
		t.Fatalf("宿主调度器存储应立即有 1 条定时任务，实际=%d", got)
	}

	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.run_now", map[string]any{
		"taskId": saved.Task.ID,
	})
	h.applyUntil("定时任务启动新顶层会话", func() bool {
		turnMu.Lock()
		sid := launchedSID
		turnMu.Unlock()
		if sid == "" {
			return false
		}
		tasks := h.app.collab.Scheduled().Scheduler().ListTasks()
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

	// 4. 按 Esc 退出定时任务页回到主聊天，OpenPluginRailPage 重开，OpenSession 自动退场。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("按 Esc 应退出定时任务页并回到主聊天：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	h.app.OpenPluginRailPage(collab.ScheduledRailPageKey)
	h.app.Signals.Notify()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != collab.ScheduledRailPageKey {
		t.Fatalf("OpenPluginRailPage 应重新打开定时任务页，got=%q", h.app.MainWindow().ActivePluginRailPage)
	}
	h.app.sessions.OpenSession(mainSess.ID)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" || !h.tester.HasText("主聊天唯一标识文本") {
		t.Fatalf("OpenSession 应自动退出定时任务页并回到聊天：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 5. 模拟该定时任务会话失败：校验未看失败计数、主输入框上方 SlotComposerAbove 提醒条与宿主通知中心聚合。
	if v := h.app.Views[sid]; v != nil {
		v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "upstream gateway timeout"})
	}
	h.app.publishTurnFinished(sid, "failed")
	h.settle()

	if got := len(h.app.collab.Scheduled().Scheduler().UnseenFailures()); got != 1 {
		t.Fatalf("失败后未查看失败数应为 1，实际=%d", got)
	}
	h.applyUntil("主输入框上方 SlotComposerAbove 渲染定时任务失败提醒条", func() bool {
		return h.tester.HasText("定时任务「构建健康巡检」失败：upstream gateway timeout") &&
			h.tester.HasText("查看") &&
			h.tester.HasText("知道了")
	})

	if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread < 1 {
		t.Fatalf("UnreadNotificationCount 应计入定时任务未看失败，实际=%d", unread)
	}
	h.app.MainWindow().NotifyOpen = true
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText(m.NotifyStatusFailed()) || !h.tester.HasText("构建健康巡检") {
		t.Fatalf("通知菜单应聚合定时任务失败条目，texts=%q", h.tester.Texts())
	}
	h.app.MainWindow().NotifyOpen = false
	h.app.Signals.Notify()
	h.settle()
}

func TestScheduledM5HotDisableAutoExitAndDualThemes(t *testing.T) {
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)

	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "暗色回归会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "回退聊天内容标"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)

	// 打开定时任务独立页并验证亮暗双主题渲染零 panic。
	h.app.OpenPluginRailPage(collab.ScheduledRailPageKey)
	h.app.Signals.Notify()
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != collab.ScheduledRailPageKey {
		t.Fatalf("前置应打开定时任务独立页：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.tester.SetDark(true)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != collab.ScheduledRailPageKey {
		t.Fatalf("暗色主题下定时任务独立页应保持稳定渲染：page=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	// 预置一条未看失败的定时任务，用于验证热停用清零与热重启用即时恢复通知角标（DomainOverlays）。
	savedFail, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "热重启用徽标校验", Prompt: "ping", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 60, Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("预置定时任务失败: %v", err)
	}
	if _, err := h.app.collab.Scheduled().Scheduler().RecordRunStarted(savedFail.Task.ID, s1.ID, ""); err != nil {
		t.Fatalf("记录定时任务启动失败: %v", err)
	}
	if _, matched, err := h.app.collab.Scheduled().Scheduler().OnTurnFinished(s1.ID, true, "hot-toggle failure"); err != nil || !matched {
		t.Fatalf("记录定时任务失败状态异常: matched=%v err=%v", matched, err)
	}
	if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread != 1 {
		t.Fatalf("热停用前未看失败通知角标应为 1，实际=%d", unread)
	}

	// 热停用 plume.scheduled：宿主调度器必须停止，主舞台自动退出独立页回退聊天，活动栏入口立即消失。
	if h.app.collab.Scheduled().Scheduler() == nil || !h.app.collab.Scheduled().Scheduler().IsRunning() {
		t.Fatal("热停用前宿主定时任务调度器应处于运行中")
	}
	if err := h.app.actions.SetPluginEnabled(scheduleddomain.PluginID, false); err != nil {
		t.Fatalf("热停用 %s 失败: %v", scheduleddomain.PluginID, err)
	}
	h.applyUntil("热停用后退出定时任务页并停止调度器", func() bool {
		return !h.app.collab.Scheduled().Scheduler().IsRunning() && h.app.MainWindow().ActivePluginRailPage == ""
	})
	h.settle()
	if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread != 0 {
		t.Fatalf("热停用后通知角标应归零，实际=%d", unread)
	}
	if h.app.panels.frame.HasRailPage(collab.ScheduledRailPageKey) {
		t.Fatal("热停用后活动栏「定时任务」入口应立即消失")
	}
	if !h.tester.HasText("回退聊天内容标") {
		t.Fatalf("热停用自动退场后应恢复原聊天正文，texts=%q", h.tester.Texts())
	}

	// 重新热启用：应立即通知 DomainOverlays 恢复未看失败角标，并在浅色主题验证入口恢复。
	overlayBefore := h.app.Signals.Signal(kit.DomainOverlays).Peek()
	if err := h.app.actions.SetPluginEnabled(scheduleddomain.PluginID, true); err != nil {
		t.Fatalf("重新热启用 %s 失败: %v", scheduleddomain.PluginID, err)
	}
	h.applyUntil("重新热启用后调度器、DomainOverlays 通知与独立页入口恢复", func() bool {
		return h.app.collab.Scheduled().Scheduler().IsRunning() &&
			h.app.Signals.Signal(kit.DomainOverlays).Peek() != overlayBefore &&
			deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays) == 1 &&
			h.app.panels.frame.HasRailPage(collab.ScheduledRailPageKey)
	})
	h.app.Prefs.Theme = "light"
	h.app.Signals.Notify()
	h.tester.SetDark(false)
	h.settle()
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatalf("打开命令面板失败: %v", err)
	}
	h.settle()
	h.tester.Type("定时任务")
	h.applyUntil("重新热启用后命令面板恢复「定时任务」入口", func() bool {
		return h.tester.HasText("定时任务")
	})
}

func runScheduledNowWithHarness(t *testing.T, h *harness, taskID string) (pluginapi.ScheduledTask, error) {
	t.Helper()
	type runRes struct {
		task pluginapi.ScheduledTask
		err  error
	}
	ch := make(chan runRes, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		task, err := h.app.collab.Scheduled().Scheduler().RunNow(ctx, taskID)
		ch <- runRes{task: task, err: err}
	}()
	var out runRes
	h.applyUntil("等待宿主调度器 RunNow 完成", func() bool {
		select {
		case out = <-ch:
			return true
		default:
			return false
		}
	})
	return out.task, out.err
}

// TestScheduledTaskRefusesSilentFallbackWhenBoundExternalEngineRemoved 回归验证外部引擎或模型移除时，
// 宿主定时任务调度器严格拦截并显式报错，绝不静默偷换收费直连模型（覆盖原 scheduled_missing_engine_test 全部 4 组场景）。
func TestScheduledTaskRefusesSilentFallbackWhenBoundExternalEngineRemoved(t *testing.T) {
	ctx := context.Background()

	newEngineCaseHarness := func(t *testing.T) (*harness, string, *atomic.Int32, *collab.StartTurnFunc) {
		t.Helper()
		h := newSplitE2EHarness(t)
		alphaDir := t.TempDir()
		h.app.Projects = []project.Project{{ID: "proj-alpha", Name: "Alpha", Path: alphaDir}}
		var started atomic.Int32
		var startTurnOverride collab.StartTurnFunc = func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			started.Add(1)
			return true
		}
		if err := h.app.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{}, func(view *state.SessionView, text string, imgs []llm.Content, isContinue bool, mdl state.ComposerModel, files ...llm.FileAttachment) bool {
			return startTurnOverride(view, text, imgs, isContinue, mdl, files...)
		}); err != nil {
			t.Fatalf("ConfigureScheduled: %v", err)
		}
		_ = attachContractPluginsForCollabE2E(t, h)
		return h, alphaDir, &started, &startTurnOverride
	}

	t.Run("last_session_external_harness_removed", func(t *testing.T) {
		h, alphaDir, started, _ := newEngineCaseHarness(t)
		h.app.Models = []state.ComposerModel{
			{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4"},
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Codex Daily Audit", Prompt: "audit repo", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ran1, err := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if err != nil || ran1.LastSessionID == "" || started.Load() != 1 {
			t.Fatalf("first codex run should succeed: task=%+v err=%v started=%d", ran1, err, started.Load())
		}
		firstSess, err := h.store.Get(ctx, ran1.LastSessionID)
		if err != nil || firstSess.HarnessID != "codex" {
			t.Fatalf("expected HarnessID=codex persisted on scheduled session, got %+v err=%v", firstSess, err)
		}
		if _, _, err := h.app.collab.Scheduled().Scheduler().OnTurnFinished(ran1.LastSessionID, false, ""); err != nil {
			t.Fatal(err)
		}

		// 卸载 codex 插件，仅剩收费直连模型 openai/gpt-5。
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0

		ran2, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if runErr == nil || !errors.Is(runErr, state.ErrScheduledBoundEngineMissing) || !strings.Contains(runErr.Error(), "codex") {
			t.Fatalf("expected ErrScheduledBoundEngineMissing mentioning codex, got task=%+v err=%v", ran2, runErr)
		}
		if started.Load() != 1 {
			t.Fatalf("must never invoke StartTurn with fallback paid model, started=%d", started.Load())
		}
		after, ok := h.app.collab.Scheduled().Scheduler().Get(saved.Task.ID)
		if !ok || after.LastStatus != pluginapi.ScheduledTaskStatusFailed || !after.UnseenFailure || !strings.Contains(after.LastError, "codex") {
			t.Fatalf("task must be recorded as failed with explicit LastError, got %+v", after)
		}
	})

	t.Run("prefs_model_bound_to_removed_external_engine", func(t *testing.T) {
		h, alphaDir, started, _ := newEngineCaseHarness(t)
		h.app.Prefs.Model = "agy/claude-sonnet"
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "AGY Nightly Check", Prompt: "check build", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 60, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID); runErr == nil || !errors.Is(runErr, state.ErrScheduledBoundEngineMissing) {
			t.Fatalf("expected ErrScheduledBoundEngineMissing when Prefs.Model engine removed, got %v", runErr)
		}
		if started.Load() != 0 {
			t.Fatalf("must never invoke StartTurn on fallback paid model, started=%d", started.Load())
		}
	})

	t.Run("last_session_model_only_binding_missing", func(t *testing.T) {
		h, alphaDir, started, _ := newEngineCaseHarness(t)
		prev, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID: "proj-alpha", CWD: alphaDir, Title: "Prev", Model: "codex/gpt-5.4",
		})
		if err != nil {
			t.Fatal(err)
		}
		h.app.Prefs.Model = ""
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Model Bound Task", Prompt: "run", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 60, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.app.collab.Scheduled().Scheduler().RecordRunStarted(saved.Task.ID, prev.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.app.collab.Scheduled().Scheduler().OnTurnFinished(prev.ID, false, ""); err != nil {
			t.Fatal(err)
		}

		if _, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID); runErr == nil || !errors.Is(runErr, state.ErrScheduledBoundEngineMissing) || started.Load() != 0 {
			t.Fatalf("expected missing previous model to fail without fallback: err=%v started=%d", runErr, started.Load())
		}
	})

	t.Run("task_agent_id_survives_last_session_cleanup", func(t *testing.T) {
		h, alphaDir, started, _ := newEngineCaseHarness(t)
		h.app.Models = []state.ComposerModel{
			{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4"},
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Persist AgentID Task", Prompt: "check", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ran1, err := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if err != nil || ran1.AgentID != "codex" {
			t.Fatalf("expected AgentID=codex persisted on task struct, got task=%+v err=%v", ran1, err)
		}
		if _, _, err := h.app.collab.Scheduled().Scheduler().OnTurnFinished(ran1.LastSessionID, false, ""); err != nil {
			t.Fatal(err)
		}
		// 删除上次会话并经调度器清理 LastSessionID，确认 task.AgentID 独立保留。
		if err := h.store.Delete(ctx, ran1.LastSessionID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.app.collab.Scheduled().Scheduler().OnSessionDeleted(ran1.LastSessionID); err != nil {
			t.Fatal(err)
		}
		cleaned, ok := h.app.collab.Scheduled().Scheduler().Get(saved.Task.ID)
		if !ok || cleaned.LastSessionID != "" || cleaned.AgentID != "codex" {
			t.Fatalf("OnSessionDeleted must clear LastSessionID while preserving task.AgentID, got %+v", cleaned)
		}

		// 卸载 codex 后即使 LastSessionID 已清空，依然必须拦截静默偷换 openai/gpt-5。
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		if _, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID); runErr == nil || !errors.Is(runErr, state.ErrScheduledBoundEngineMissing) || !strings.Contains(runErr.Error(), "codex") || started.Load() != 1 {
			t.Fatalf("expected task.AgentID to block silent fallback after LastSessionID cleared, err=%v started=%d", runErr, started.Load())
		}
	})

	t.Run("same_engine_model_switch_allowed_without_paid_fallback", func(t *testing.T) {
		h, alphaDir, started, startTurnOverride := newEngineCaseHarness(t)
		h.app.Models = []state.ComposerModel{
			{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4"},
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""
		var picked []string
		*startTurnOverride = func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, m state.ComposerModel, _ ...llm.FileAttachment) bool {
			started.Add(1)
			picked = append(picked, m.Id)
			return true
		}

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Codex Model Switch", Prompt: "audit", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ran1, err := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if err != nil || started.Load() != 1 {
			t.Fatalf("first run failed: task=%+v err=%v", ran1, err)
		}
		if _, _, err := h.app.collab.Scheduled().Scheduler().OnTurnFinished(ran1.LastSessionID, false, ""); err != nil {
			t.Fatal(err)
		}

		// 同引擎下旧模型下线但新模型在线，允许同引擎内切换，绝不误选 openai/gpt-5。
		h.app.Models = []state.ComposerModel{
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
			{Id: "codex/gpt-5.5", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.5"},
		}
		h.app.ModelIdx = 0
		if _, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID); runErr != nil {
			t.Fatalf("same-engine model switch should succeed, got %v", runErr)
		}
		if len(picked) != 2 || picked[1] != "codex/gpt-5.5" {
			t.Fatalf("expected second run to pick codex/gpt-5.5, got %v", picked)
		}
	})

	t.Run("empty_model_catalog_returns_no_available_model", func(t *testing.T) {
		h, alphaDir, started, _ := newEngineCaseHarness(t)
		h.app.Models = nil
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Empty Models Task", Prompt: "check", ProjectID: "proj-alpha", CWD: alphaDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 60, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID); runErr == nil || !errors.Is(runErr, state.ErrNoAvailableModel) || started.Load() != 0 {
			t.Fatalf("expected ErrNoAvailableModel, got err=%v started=%d", runErr, started.Load())
		}
	})

	t.Run("multi_window_and_active_session_switch_do_not_interfere", func(t *testing.T) {
		h, alphaDir, started, startTurnOverride := newEngineCaseHarness(t)
		betaDir := t.TempDir()
		h.app.Projects = append(h.app.Projects, project.Project{ID: "proj-beta", Name: "Beta", Path: betaDir})
		h.app.Models = []state.ComposerModel{
			{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4"},
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		}
		h.app.Prefs.Model = ""

		var (
			mu         sync.Mutex
			gotModelID string
			gotSID     string
		)
		*startTurnOverride = func(view *state.SessionView, _ string, _ []llm.Content, _ bool, m state.ComposerModel, _ ...llm.FileAttachment) bool {
			started.Add(1)
			mu.Lock()
			gotModelID = m.Id
			if view != nil {
				gotSID = view.Id
			}
			mu.Unlock()
			return true
		}

		// 在另一个项目上打开主窗活跃会话并挂载独立副窗，同时把全局当前激活模型切到 openai/gpt-5。
		betaSess, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID: "proj-beta", CWD: betaDir, Title: "Beta Active", Model: "openai/gpt-5",
		})
		if err != nil {
			t.Fatal(err)
		}
		h.app.sessions.OpenSession(betaSess.ID)
		waitSessionLoaded(t, h, betaSess.ID)
		h.app.SessionWindows[betaSess.ID] = &state.SessionPopoutWindow{SessionID: betaSess.ID}
		h.app.ModelIdx = 1

		// 定时任务显式绑定 proj-alpha 与 codex，触发后必须严格按任务绑定执行，不被主/副窗切换串味。
		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "Alpha Codex Isolation", Prompt: "audit alpha", ProjectID: "proj-alpha", AgentID: "codex",
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		ran, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if runErr != nil || started.Load() != 1 || ran.LastSessionID == "" {
			t.Fatalf("bound scheduled task should run independently: task=%+v err=%v started=%d", ran, runErr, started.Load())
		}
		mu.Lock()
		pickedModel, pickedSID := gotModelID, gotSID
		mu.Unlock()
		if pickedModel != "codex/gpt-5.4" || pickedSID != ran.LastSessionID {
			t.Fatalf("scheduled task must keep bound codex model without drifting to active window model: model=%q sid=%q last=%q",
				pickedModel, pickedSID, ran.LastSessionID)
		}
		persisted, err := h.store.Get(ctx, ran.LastSessionID)
		if err != nil {
			t.Fatalf("load scheduled session: %v", err)
		}
		if persisted.HarnessID != "codex" || persisted.ProjectID != "proj-alpha" || persisted.CWD != alphaDir {
			t.Fatalf("scheduled session must persist bound harness/project/cwd, got %+v (want alphaDir=%q)", persisted, alphaDir)
		}
		if h.app.CurrentID != betaSess.ID {
			t.Fatalf("running scheduled task must not hijack main window active session: got=%q want=%q", h.app.CurrentID, betaSess.ID)
		}
	})
}

// TestScheduledFollowUpTurnsDoNotOverwriteScheduledResult 回归验证同一会话后续普通追问不会覆盖定时任务运行结果，
// 同时覆盖「成功后追问失败」「失败后追问成功」「打开会话仅影响已读状态」以及「中途插话/清退来源后仍准确单次结算」。
func TestScheduledFollowUpTurnsDoNotOverwriteScheduledResult(t *testing.T) {
	newFollowUpHarness := func(t *testing.T) (*harness, string, string, int64) {
		t.Helper()
		h := newSplitE2EHarness(t)
		projDir := t.TempDir()
		h.app.Projects = []project.Project{{ID: "proj-sched", Name: "Sched", Path: projDir}}
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""
		if err := h.app.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{}, func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			return true
		}); err != nil {
			t.Fatalf("ConfigureScheduled: %v", err)
		}
		_ = attachContractPluginsForCollabE2E(t, h)

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "会话隔离巡检", Prompt: "run check", ProjectID: "proj-sched", CWD: projDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}
		ran, err := runScheduledNowWithHarness(t, h, saved.Task.ID)
		if err != nil || ran.LastSessionID == "" {
			t.Fatalf("runScheduledNowWithHarness: task=%+v err=%v", ran, err)
		}
		return h, saved.Task.ID, ran.LastSessionID, ran.LastRunAt
	}

	t.Run("success_then_manual_followup_failure", func(t *testing.T) {
		h, taskID, sid, runAt := newFollowUpHarness(t)

		h.app.publishTurnFinished(sid, "completed")
		h.settle()

		settled, ok := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if !ok || settled.LastStatus != pluginapi.ScheduledTaskStatusDone || settled.LastError != "" ||
			settled.LastRunAt != runAt || settled.UnseenFailure {
			t.Fatalf("scheduled success should settle to done: ok=%v task=%+v", ok, settled)
		}
		if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread != 0 {
			t.Fatalf("scheduled success should have 0 unread notifications, got %d", unread)
		}

		// 在原会话中手动追问并失败：不得覆写定时任务的完成状态、执行时间或新增未读失败。
		if v := h.app.Views[sid]; v != nil {
			v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "manual followup provider error"})
		}
		h.app.publishTurnFinished(sid, "failed")
		h.settle()

		after, ok := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if !ok || after.LastStatus != pluginapi.ScheduledTaskStatusDone || after.LastError != "" ||
			after.LastRunAt != runAt || after.UnseenFailure {
			t.Fatalf("manual follow-up failure must not overwrite scheduled done record: got=%+v", after)
		}
		if got := len(h.app.collab.Scheduled().Scheduler().UnseenFailures()); got != 0 {
			t.Fatalf("manual follow-up failure must not add unseen failures, got=%d", got)
		}
		if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread != 0 {
			t.Fatalf("manual follow-up failure must not add unread badge, got=%d", unread)
		}
	})

	t.Run("failure_then_manual_followup_success_and_open_mark_seen", func(t *testing.T) {
		h, taskID, sid, runAt := newFollowUpHarness(t)

		if v := h.app.Views[sid]; v != nil {
			v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "scheduled run timeout"})
		}
		h.app.publishTurnFinished(sid, "failed")
		h.settle()

		failedSnap, ok := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if !ok || failedSnap.LastStatus != pluginapi.ScheduledTaskStatusFailed || failedSnap.LastError != "scheduled run timeout" ||
			failedSnap.LastRunAt != runAt || !failedSnap.UnseenFailure {
			t.Fatalf("scheduled failure should settle to failed with unseen alert: ok=%v task=%+v", ok, failedSnap)
		}

		// 未打开会话时同会话后续追问成功：既不得抹除失败记录，也不得清除未读标记。
		h.app.publishTurnFinished(sid, "completed")
		h.settle()

		afterFollowUp, _ := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if afterFollowUp.LastStatus != pluginapi.ScheduledTaskStatusFailed || afterFollowUp.LastError != "scheduled run timeout" ||
			afterFollowUp.LastRunAt != runAt || !afterFollowUp.UnseenFailure {
			t.Fatalf("manual follow-up success must not overwrite scheduled failure or unseen flag: got=%+v", afterFollowUp)
		}

		// 单独验证打开会话触发的 MarkSeen：只清除 UnseenFailure，保留真实失败记录与错误原因。
		h.app.sessions.OpenSession(sid)
		waitSessionLoaded(t, h, sid)
		h.settle()

		afterOpen, _ := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if afterOpen.UnseenFailure || len(h.app.collab.Scheduled().Scheduler().UnseenFailures()) != 0 {
			t.Fatalf("opening failed scheduled session should mark unseen failure seen: got=%+v", afterOpen)
		}
		if afterOpen.LastStatus != pluginapi.ScheduledTaskStatusFailed || afterOpen.LastError != "scheduled run timeout" ||
			afterOpen.LastRunAt != runAt {
			t.Fatalf("opening session must only clear UnseenFailure and preserve failure record: got=%+v", afterOpen)
		}

		// 打开并标已读后再追问成功，依然不得覆盖失败记录。
		h.app.publishTurnFinished(sid, "completed")
		h.settle()

		afterSecondFollowUp, _ := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if afterSecondFollowUp.LastStatus != pluginapi.ScheduledTaskStatusFailed || afterSecondFollowUp.LastError != "scheduled run timeout" ||
			afterSecondFollowUp.LastRunAt != runAt || afterSecondFollowUp.UnseenFailure {
			t.Fatalf("follow-up after open must keep failure record intact: got=%+v", afterSecondFollowUp)
		}
	})

	t.Run("promote_human_and_finish_cause_clear_still_settle_once", func(t *testing.T) {
		h, taskID, sid, runAt := newFollowUpHarness(t)

		// 模拟运行中人类插话（PromoteHuman）且后台先清退来源（FinishTurn），再进入 UI 收尾。
		h.app.RT.Collab.Causes().PromoteHuman(sid)
		h.app.RT.Collab.Causes().FinishTurn(sid)
		if v := h.app.Views[sid]; v != nil {
			v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "steered turn failure"})
		}
		h.app.publishTurnFinished(sid, "failed")
		h.settle()

		settled, _ := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if settled.LastStatus != pluginapi.ScheduledTaskStatusFailed || settled.LastError != "steered turn failure" ||
			settled.LastRunAt != runAt || !settled.UnseenFailure {
			t.Fatalf("scheduled turn must still settle once after PromoteHuman/FinishTurn: got=%+v", settled)
		}

		// 下一轮普通追问不得再覆写已结算结果。
		h.app.publishTurnFinished(sid, "completed")
		h.settle()

		afterFollowUp, _ := h.app.collab.Scheduled().Scheduler().Get(taskID)
		if afterFollowUp.LastStatus != pluginapi.ScheduledTaskStatusFailed || afterFollowUp.LastError != "steered turn failure" ||
			afterFollowUp.LastRunAt != runAt || !afterFollowUp.UnseenFailure {
			t.Fatalf("follow-up after steered scheduled turn must not overwrite settled result: got=%+v", afterFollowUp)
		}
	})
}
