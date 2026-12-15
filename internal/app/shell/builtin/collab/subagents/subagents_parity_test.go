// subagents_parity_test.go 覆盖对齐 Electron 版的全部关键交互与视觉不变量：
// 单行 TaskCard（无内部 ID/停止按钮）、stop_subagent 走普通工具行、多任务 AgentsBar 向上名单 + 0→>0 自动展开、
// 长 TaskBrief 折叠展开、通用结构化 Report（passed/summary/8 级严重度/正文去重/警告框）、单枚 WayBack、
// 批量多子 Agent FlowRow 投递行以及环境栏 output 行内停止。
package subagents

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestElectronParityToolCardMatchingAndNoInternalID(t *testing.T) {
	h := newUITestHarness(t)
	if !h.plugin.MatchToolCard(stateplugins.ToolCardReq{ToolName: "task"}) {
		t.Fatal("task tool must match TaskCard")
	}
	if h.plugin.MatchToolCard(stateplugins.ToolCardReq{ToolName: "stop_subagent"}) {
		t.Fatal("stop_subagent must render as normal tool line, not TaskCard")
	}
	if h.plugin.MatchToolCard(stateplugins.ToolCardReq{ToolName: "yield"}) {
		t.Fatal("yield must render as normal tool line, not TaskCard")
	}
	specs := h.plugin.PanelSpecs(locales.In("zh-Hans"))
	if len(specs) != 1 || specs[0].Icon != icons.Bot {
		t.Fatalf("panel tab icon should be icons.Bot, got %+v", specs)
	}
}

func TestElectronParityAgentsBarMultiTaskPopoverAndAutoOpenOnce(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()
	now := time.Now().UnixMilli()

	// 0. 首次切入已有运行中任务的会话时仅记录基线，绝不抢占自动展开面板。
	_ = st.SaveTask(domain.TaskRecord{
		ID: "sa-pre1", ParentID: "parent-pre", SessionID: "child-pre",
		Agent: "explore", Description: "已有后台任务", State: domain.TaskRunning, StartedAt: now - 4000, CreatedAt: now - 4000,
	})
	preTester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildTranscriptStatus(locales.In(ui.Current().Locale()), stateplugins.TranscriptStatusReq{
			PaneID: "primary", SessionID: "parent-pre", CWD: h.wsDir, Width: 560,
		})
	}, 640, 200)
	preTester.SetLocale("zh-Hans")
	preTester.Frame()
	if h.app.Panels.PanelOpen {
		t.Fatal("first visit to session with pre-existing active tasks must NOT hijack/auto-open panel")
	}
	assertCleanReactive(t, preTester)

	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		ui.Column().Key("bar-stage").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Padding(16),
		).Children(func() {
			h.plugin.BuildTranscriptStatus(locales.In(ui.Current().Locale()), stateplugins.TranscriptStatusReq{
				PaneID: "primary", SessionID: "parent-1", CWD: h.wsDir, Width: 560,
			})
		})
	}, 640, 480)
	tester.SetLocale("zh-Hans")

	// 1. 先在 0 活跃任务时渲染首帧建立会话基线，此时面板保持关闭。
	tester.Frame()
	if h.app.Panels.PanelOpen {
		t.Fatal("panel should remain closed with 0 active tasks")
	}

	// 2. 派发 2 运行 + 1 排队任务，发生真实 0→>0 跃迁时自动展开一次面板。
	t1 := domain.TaskRecord{
		ID: "sa-r1", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "扫描 UI 原子", State: domain.TaskRunning, StartedAt: now - 5000, CreatedAt: now - 5000,
	}
	t2 := domain.TaskRecord{
		ID: "sa-r2", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "verify", Description: "跑门禁检查", State: domain.TaskRunning, StartedAt: now - 3000, CreatedAt: now - 3000,
	}
	t3 := domain.TaskRecord{
		ID: "sa-q1", ParentID: "parent-1", SessionID: "child-q1",
		Agent: "review", Description: "排队审阅", State: domain.TaskQueued, CreatedAt: now - 1000,
	}
	_ = st.SaveTask(t1)
	_ = st.SaveTask(t2)
	_ = st.SaveTask(t3)
	h.plugin.requestRepaint()

	tester.Frame()
	if !h.app.Panels.PanelOpen {
		t.Fatal("0 -> >0 active subagent transition should auto-open panel once")
	}
	if !tester.HasText("2 个子智能体运行中 · 1 排队中") {
		t.Fatalf("multi-task StatusIsland missing expected pill headline; texts=%q", tester.Texts())
	}

	// 3. 手动关闭面板后，后续渲染不得再次抢占打开。
	h.app.Panels.PanelOpen = false
	h.plugin.CleanupPanelTab(1, domain.PanelKind)
	h.plugin.requestRepaint()
	tester.Frame()
	if h.app.Panels.PanelOpen {
		t.Fatal("manually closed panel must not be re-opened while tasks keep running")
	}

	// 4. 点击主会话灵动岛胶囊原地弹簧展开详情卡片，点击单只智能体直达右侧边栏聚焦目标任务并收拢灵动岛。
	if err := tester.Click("2 个子智能体运行中 · 1 排队中"); err != nil {
		t.Fatalf("click multi-task StatusIsland pill failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("跑门禁检查") || !tester.HasText("排队审阅") {
		t.Fatalf("expanded StatusIsland card should list all sub-agents; texts=%q", tester.Texts())
	}
	if err := tester.Click("跑门禁检查"); err != nil {
		t.Fatalf("click agent row in StatusIsland card failed: %v", err)
	}
	tester.Frame()
	if !h.app.Panels.PanelOpen || h.plugin.selectedTask["parent-1"] != "sa-r2" {
		t.Fatalf("expected panel open on sa-r2, open=%v selected=%q", h.app.Panels.PanelOpen, h.plugin.selectedTask["parent-1"])
	}
	islandKey := "subagents-status-island-primary-parent-1"
	if h.plugin.ui.islandOpen[islandKey] {
		t.Fatal("selecting an agent row should smoothly collapse StatusIsland")
	}

	// 5. 全部任务完成后，灵动岛优雅停留完成态收尾摘要（不消失，仍可点击展开回顾）；
	// 活跃数归零同时重置 manualClosed，使下一波 0→>0 再次自动展开右侧面板。
	t1.State, t1.FinishedAt = domain.TaskDone, now
	t2.State, t2.FinishedAt = domain.TaskDone, now
	t3.State, t3.FinishedAt = domain.TaskDone, now
	_ = st.SaveTask(t1)
	_ = st.SaveTask(t2)
	_ = st.SaveTask(t3)
	h.app.Panels.PanelOpen = false
	h.plugin.requestRepaint()
	tester.Frame()
	if !tester.HasText("已完成 3 个子智能体") {
		t.Fatalf("after all tasks finish, StatusIsland should stay visible with completion summary; texts=%q", tester.Texts())
	}
	_ = st.SaveTask(domain.TaskRecord{
		ID: "sa-r4", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "第二波任务", State: domain.TaskRunning, StartedAt: now, CreatedAt: now,
	})
	h.plugin.requestRepaint()
	tester.Frame()
	if !h.app.Panels.PanelOpen {
		t.Fatal("new 0 -> >0 wave after returning to 0 active should auto-open panel again")
	}
	assertCleanReactive(t, tester)
}

func TestElectronParityTaskBriefFoldStructuredReportDedupAndWayBack(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()
	longPrompt := strings.Repeat("检查这一段超长子任务说明并验证折叠与展开行为。\n", 14)
	h.app.Views["child-stop"].Messages = []*state.ChatMessage{
		{Id: 10, Seq: 0, Mine: true, Text: longPrompt, Done: true},
		// 末尾回复与结构化 summary 完全一致，应被流内去重只留 Report 卡片。
		{Id: 11, Seq: 1, Mine: false, Text: "所有检查均未通过，存在高危边界缺陷。", Done: true},
	}
	failedTask := domain.TaskRecord{
		ID: "sa-fail1", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "verify", Description: "验证回归套件", Prompt: longPrompt,
		State: domain.TaskFailed, StopReason: domain.StopError, Resumable: false,
		StartedAt: 1000, FinishedAt: 9000,
		Yielded: json.RawMessage(`{
			"passed": false,
			"summary": "所有检查均未通过，存在高危边界缺陷。",
			"failures": [
				{"severity": "note", "title": "补充提示", "file": "c.go", "line": 3},
				{"severity": "high", "title": "竞态崩溃", "file": "a.go", "line": 42, "detail": "并发写 map", "tags": ["race", "p1"]},
				{"severity": "medium", "title": "超时偏短", "file": "b.go", "line": 12}
			],
			"risks": ["高并发下可能触发 panic"]
		}`),
		YieldWarnings: []string{"缺少可选字段 duration"},
	}
	_ = st.SaveTask(failedTask)
	h.plugin.OpenPanelForTask("parent-1", failedTask.ID)

	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildPanelBody(locales.In(ui.Current().Locale()), stateplugins.PanelBodyReq{
			TabID: 3, Kind: domain.PanelKind, SessionID: "parent-1", CWD: h.wsDir, PanelW: 420, PanelH: 900,
		})
	}, 420, 900)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 长任务简报默认折叠并提供「展开全部」，点击后切为「收起」。
	for _, want := range []string{"主智能体交代的任务", "展开全部", "未完成的回报", "没通过", "高", "中", "备注", "a.go:42", "竞态崩溃", "race", "这份结果有 1 处不符合约定的格式", "重新派发"} {
		if !tester.HasText(want) {
			t.Fatalf("panel missing %q; texts=%q", want, tester.Texts())
		}
	}
	// 非可恢复失败任务只出现「重新派发」，不出现「接着跑」。
	if tester.HasText("接着跑") {
		t.Fatalf("non-resumable failed task must only show Redispatch, not Continue; texts=%q", tester.Texts())
	}
	// 严重度排序：high < medium < note。
	joined := strings.Join(tester.Texts(), "\n")
	idxHigh, idxMed, idxNote := strings.Index(joined, "竞态崩溃"), strings.Index(joined, "超时偏短"), strings.Index(joined, "补充提示")
	if !(idxHigh >= 0 && idxMed > idxHigh && idxNote > idxMed) {
		t.Fatalf("expected severity order high < medium < note, got indices %d, %d, %d", idxHigh, idxMed, idxNote)
	}
	// 末尾助手正文已与 summary 去重（仅在 Report 出现一次）。
	if cnt := strings.Count(joined, "所有检查均未通过，存在高危边界缺陷。"); cnt != 1 {
		t.Fatalf("expected deduplicated report summary once, found %d times in %q", cnt, joined)
	}

	if err := tester.Click("展开全部"); err != nil {
		t.Fatalf("click expand brief failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("收起") {
		t.Fatalf("expected collapse toggle after expanding brief; texts=%q", tester.Texts())
	}

	// 点击「重新派发」后写入草稿（含原始任务 Prompt）并置灰为「已放入输入框」。
	if err := tester.Click("重新派发"); err != nil {
		t.Fatalf("click redispatch failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("已放入输入框") || !strings.Contains(h.app.Composer.PendingDraft, "重新派发") ||
		!strings.Contains(h.app.Composer.PendingDraft, "检查这一段超长子任务说明") {
		t.Fatalf("expected drafted state and full redispatch draft, texts=%q draft=%q", tester.Texts(), h.app.Composer.PendingDraft)
	}
	assertCleanReactiveChildPane(t, tester)
}

func TestElectronParityBatchDeliveryFlowRowAndCollabHubPlumbing(t *testing.T) {
	h := newUITestHarness(t)
	// 验证 CollabHub 批量聚合并导出 DeliverySummary（含 2 条子智能体回报，其中 1 条失败）。
	wakeCh := make(chan struct{}, 1)
	hub := delivery.NewCollabHub(delivery.CollabHubOptions{
		Window: time.Millisecond,
		OnWake: func(string, delivery.ReadyKind) {
			select {
			case wakeCh <- struct{}{}:
			default:
			}
		},
	})
	defer hub.Close()
	e1, _ := json.Marshal(domain.SubagentDeliveryEntry{TaskID: "sa-1", SessionID: "child-run", Agent: "explore", Description: "摸排架构", Status: "done"})
	e2, _ := json.Marshal(domain.SubagentDeliveryEntry{TaskID: "sa-2", SessionID: "child-stop", Agent: "verify", Description: "跑单测", Status: "failed"})
	hub.EnqueueReport(delivery.ReportItem{ID: "sa-1", SessionID: "parent-1", ChildID: "child-run", Title: "@explore · 摸排架构", Summary: "ok", Kind: domain.PluginID, Agent: "explore", Status: "done", Details: e1})
	hub.EnqueueReport(delivery.ReportItem{ID: "sa-2", SessionID: "parent-1", ChildID: "child-stop", Title: "@verify · 跑单测", Summary: "fail", Kind: domain.PluginID, Agent: "verify", Status: "failed", Details: e2})

	select {
	case <-wakeCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for CollabHub OnWake")
	}
	batch, ok := hub.ConsumeBoundary("parent-1", true, nil, false)
	if !ok || batch.Empty() {
		t.Fatal("expected non-empty batch after OnWake")
	}
	ds, ok := batch.DeliverySummary()
	if !ok || ds.Kind != domain.PluginID || ds.Status != "failed" {
		t.Fatalf("expected subagent batch delivery summary with failed status, got ok=%v ds=%+v", ok, ds)
	}

	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildDeliveryRow(locales.In(ui.Current().Locale()), stateplugins.DeliveryRowReq{
			SessionID: "parent-1", MessageSeq: 9, DeliveryKind: ds.Kind, SourceSession: ds.SourceSession, Status: ds.Status, Details: ds.Details,
		})
	}, 520, 80)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	for _, want := range []string{"消息来自 2 个子智能体", "@explore · @verify", "1 个出错"} {
		if !tester.HasText(want) {
			t.Fatalf("multi-report FlowRow missing %q; texts=%q", want, tester.Texts())
		}
	}
	assertCleanReactive(t, tester)
	_ = context.Background()
}

func TestElectronParityReviewRegressions(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()

	// 1. 正常已完成任务（即使 Resumable=true）不得展示「接着跑」/「重新派发」，且结构化空数组显示「无」、嵌套对象递归渲染。
	doneTask := domain.TaskRecord{
		ID: "sa-done1", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "explore", Description: "正常结束任务", Prompt: "扫描入口",
		State: domain.TaskDone, StopReason: domain.StopDone, Resumable: true,
		StartedAt: 1000, FinishedAt: 4000,
		Yielded: json.RawMessage(`{
			"summary": "全部入口正常",
			"findings": [],
			"files": ["internal/app/shell/main.go"],
			"steps": [{"title": "检查路由"}, {"title": "核对测试"}],
			"meta": {"branch": "main", "dirty": false}
		}`),
	}
	_ = st.SaveTask(doneTask)
	copyTxt := domain.BuildReportCopyText(doneTask)
	for _, want := range []string{"全部入口正常", "findings: (none)", "internal/app/shell/main.go", "1. 检查路由", "2. 核对测试", "branch: main"} {
		if !strings.Contains(copyTxt, want) {
			t.Fatalf("BuildReportCopyText missing %q; got:\n%s", want, copyTxt)
		}
	}

	h.plugin.OpenPanelForTask("parent-1", doneTask.ID)
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		ui.DynamicOn(func() int {
			_ = h.app.Signals.Watch(kit.DomainPanel)
			return h.app.Panels.ActivePanelTabID
		}, func(tabID int) {
			h.plugin.BuildPanelBody(locales.In(ui.Current().Locale()), stateplugins.PanelBodyReq{
				TabID: tabID, Kind: domain.PanelKind, SessionID: "parent-1", CWD: h.wsDir, PanelW: 420, PanelH: 900,
			})
		})
	}, 420, 900)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	for _, want := range []string{"全部入口正常", "无", "branch", "main", "步骤 · 2", "1", "检查路由"} {
		if !tester.HasText(want) {
			t.Fatalf("done task structured report missing %q; texts=%q", want, tester.Texts())
		}
	}
	if tester.HasText("接着跑") || tester.HasText("重新派发") {
		t.Fatalf("normal TaskDone must NOT show WayBack button; texts=%q", tester.Texts())
	}

	// 2. 纯 Error 任务（无 Yielded/ResultText）仅渲染纯红错误行，不渲染可复制 Report 卡片。
	pureErr := domain.TaskRecord{
		ID: "sa-pure-err", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "verify", Description: "纯错误任务", State: domain.TaskFailed,
		StopReason: domain.StopError, Error: "模型返回 429 限流",
	}
	_ = st.SaveTask(pureErr)
	h.plugin.OpenPanelForTask("parent-1", pureErr.ID)
	tester.Frame()
	tester.Frame()
	if !tester.HasText("模型返回 429 限流") {
		t.Fatalf("pure error task missing error text; texts=%q", tester.Texts())
	}
	if tester.HasText("复制报告") {
		t.Fatalf("pure error task must NOT render copyable report card; texts=%q", tester.Texts())
	}

	// 3. TaskQueued 任务应禁用 SteerMode 输入框并展示排队占位符。
	queuedTask := domain.TaskRecord{
		ID: "sa-queued", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "排队任务", State: domain.TaskQueued,
	}
	_ = st.SaveTask(queuedTask)
	h.plugin.OpenPanelForTask("parent-1", queuedTask.ID)
	tester.Frame()
	tester.Frame()
	if !tester.HasText("排队等待开始…") {
		t.Fatalf("queued task should show queued steer placeholder; texts=%q", tester.Texts())
	}

	// 4. 运行中等待审批任务：顶栏不重复拼接两遍「等待审批」。
	waitTask := domain.TaskRecord{
		ID: "sa-wait", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "执行命令验证", State: domain.TaskRunning, StartedAt: time.Now().UnixMilli() - 2000,
	}
	_ = st.SaveTask(waitTask)
	h.pendingApprove["child-run"] = true
	h.plugin.OpenPanelForTask("parent-1", waitTask.ID)
	tester.Frame()
	tester.Frame()
	if cnt := strings.Count(strings.Join(tester.Texts(), "\n"), "等待审批"); cnt != 1 {
		t.Fatalf("waiting-approval header should show 等待审批 once without duplicate activity, got %d in %q", cnt, tester.Texts())
	}
	assertCleanReactiveChildPane(t, tester)

	// 5. TaskCard 非派发错误调用走 BuildFallback()，不渲染 @general 空壳卡。
	fallbackCalled := false
	fbTester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildToolCard(locales.In(ui.Current().Locale()), stateplugins.ToolCardReq{
			SessionID: "parent-1", CallID: "bad-call", ToolName: "task", IsError: true, Done: true,
			BuildFallback: func() { fallbackCalled = true },
		})
	}, 400, 100)
	fbTester.Frame()
	if !fallbackCalled || fbTester.HasText("@general") {
		t.Fatalf("failed non-dispatched task call should invoke BuildFallback without @general card: fallback=%v texts=%q", fallbackCalled, fbTester.Texts())
	}
	assertCleanReactive(t, fbTester)

	// 6. 4 个子智能体批量 FlowRow 展示全部 @agent 名称，行尾不拼「没做完」（放 tooltip 与头像表情，对齐 Electron ui.tsx:221）。
	fourEntries, _ := json.Marshal(map[string]any{
		"reports": []domain.SubagentDeliveryEntry{
			{TaskID: "s1", Agent: "explore", Status: "done"},
			{TaskID: "s2", Agent: "review", Status: "done"},
			{TaskID: "s3", Agent: "verify", Status: "done"},
			{TaskID: "s4", Agent: "plan", Status: "stopped", StopReason: "interrupted"},
		},
	})
	rowTester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildDeliveryRow(locales.In(ui.Current().Locale()), stateplugins.DeliveryRowReq{
			SessionID: "parent-1", MessageSeq: 12, DeliveryKind: domain.PluginID, Details: fourEntries,
		})
	}, 600, 80)
	rowTester.SetLocale("zh-Hans")
	rowTester.Frame()
	for _, want := range []string{"消息来自 4 个子智能体", "@explore · @review · @verify · @plan"} {
		if !rowTester.HasText(want) {
			t.Fatalf("4-agent FlowRow missing %q; texts=%q", want, rowTester.Texts())
		}
	}
	if !strings.Contains(strings.Join(rowTester.Texts(), "\n"), "@plan — 没做完") {
		t.Fatalf("expected tooltip label to retain incomplete outcome for @plan; texts=%q", rowTester.Texts())
	}
	assertCleanReactive(t, rowTester)
}

func TestElectronParitySecondWaveFullAlignment(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()

	// 1. TaskDone 且 Reported=false 展示「已保存，未送达主智能体」，而非「未完成的回报」。
	notReported := false
	unsentTask := domain.TaskRecord{
		ID: "sa-unsent", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "explore", Description: "离线完成任务", Prompt: "扫描目录",
		State: domain.TaskDone, StopReason: domain.StopDone, Reported: &notReported,
		ResultText: "已扫描 12 个模块",
	}
	_ = st.SaveTask(unsentTask)
	h.plugin.OpenPanelForTask("parent-1", unsentTask.ID)

	curSession := ui.NewSignal("parent-1")
	type panelHostKey struct {
		sid   string
		tabID int
	}
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		ui.DynamicOn(func() panelHostKey {
			_ = h.app.Signals.Watch(kit.DomainPanel)
			return panelHostKey{sid: curSession.Get(), tabID: h.app.Panels.ActivePanelTabID}
		}, func(k panelHostKey) {
			h.plugin.BuildPanelBody(locales.In("zh-Hans"), stateplugins.PanelBodyReq{
				TabID: k.tabID, Kind: domain.PanelKind, SessionID: k.sid, CWD: h.wsDir, PanelW: 420, PanelH: 900,
			})
		})
	}, 420, 900)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	if !tester.HasText("已保存，未送达主智能体") || tester.HasText("未完成的回报") {
		t.Fatalf("done+unreported task should show ReportUnsent instead of ReportIncomplete; texts=%q", tester.Texts())
	}

	// 2. 未完成结构化任务在 t.Error 为空时提取 answer 首段说明，并渲染记录项的多段文本与嵌套对象（同步进完整复制文本）。
	partialStructured := domain.TaskRecord{
		ID: "sa-partial-struct", ParentID: "parent-1", SessionID: "child-stop",
		Agent: "review", Description: "检查点交接任务", Prompt: "审阅全量改动",
		State: domain.TaskStopped, StopReason: domain.StopMaxContinuations, Resumable: true,
		ResultText: "⚠ 已达续跑轮次上限，以下为阶段性交接。\n\n其余正文说明",
		Yielded: json.RawMessage(`{
			"summary": "已完成核心路径审查",
			"findings": [{
				"severity": "medium",
				"title": "缓存键冲突",
				"detail": "多窗格共享了同一缓存键",
				"fix": "拼接 paneID 作为前缀",
				"evidence": {"module": "composer", "verified": true}
			}]
		}`),
	}
	_ = st.SaveTask(partialStructured)
	copyTxt := domain.BuildReportCopyText(partialStructured)
	for _, want := range []string{"拼接 paneID 作为前缀", "module: composer"} {
		if !strings.Contains(copyTxt, want) {
			t.Fatalf("BuildReportCopyText missing record extra text/nested field %q; got:\n%s", want, copyTxt)
		}
	}
	h.plugin.OpenPanelForTask("parent-1", partialStructured.ID)
	tester.Frame()
	tester.Frame()
	for _, want := range []string{"未完成的回报", "已达续跑轮次上限，以下为阶段性交接。", "拼接 paneID 作为前缀", "composer"} {
		if !tester.HasText(want) {
			t.Fatalf("partial structured report missing %q; texts=%q", want, tester.Texts())
		}
	}

	// 3. 无打开会话时显示「先打开一个对话」；无 prompt 且无输出的终态任务显示「没有最终回报」。
	curSession.Set("")
	tester.Frame()
	if !tester.HasText("先打开一个对话") {
		t.Fatalf("empty session panel should show NoSessionTitle; texts=%q", tester.Texts())
	}
	curSession.Set("parent-1")
	emptyDone := domain.TaskRecord{
		ID: "sa-empty-out", ParentID: "parent-1", SessionID: "",
		Agent: "general", Description: "无输出任务", State: domain.TaskDone, StopReason: domain.StopDone,
	}
	_ = st.SaveTask(emptyDone)
	h.plugin.OpenPanelForTask("parent-1", emptyDone.ID)
	tester.Frame()
	if !tester.HasText("没有最终回报") {
		t.Fatalf("terminal task without prompt/output should show NoOutputTitle; texts=%q", tester.Texts())
	}
	assertCleanReactiveChildPane(t, tester)

	// 4. EnvironmentSection 提供文字版「停止」按钮且点击后立即停任务；Attention 不拼接「等待审批」。
	runTask := domain.TaskRecord{
		ID: "sa-env-run", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "环境栏运行任务", State: domain.TaskRunning, StartedAt: time.Now().UnixMilli() - 3000,
	}
	_ = st.SaveTask(runTask)
	h.pendingApprove[runTask.SessionID] = true
	secs := h.plugin.EnvironmentSections(stateplugins.EnvironmentSectionReq{SessionID: "parent-1", CWD: h.wsDir}, locales.In("zh-Hans"))
	if len(secs) != 1 || strings.Contains(secs[0].Attention, "等待审批") {
		t.Fatalf("env attention should only report running/queued counts, got %+v", secs)
	}
	envTester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		secs[0].Render()
	}, 420, 200)
	envTester.SetLocale("zh-Hans")
	envTester.Frame()
	if !envTester.HasText("停止") {
		t.Fatalf("environment row should show text stop button 停止; texts=%q", envTester.Texts())
	}
	if err := envTester.Click("停止"); err != nil {
		t.Fatalf("click env stop button failed: %v", err)
	}
	envTester.Frame()
	gotStopped, _ := st.GetTask(runTask.ID)
	if gotStopped.State != domain.TaskStopped {
		t.Fatalf("clicking env text stop button should stop task, got %s", gotStopped.State)
	}
	assertCleanReactive(t, envTester)
}
