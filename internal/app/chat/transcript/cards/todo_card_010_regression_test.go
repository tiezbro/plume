// todo_card_010_regression_test.go 回归验证需求 #010-B/C/D 全三项极简减法规格：
//  1. #010-B：UnifiedPlan 进入 PhaseDone（即使携带完整 PlanReport）及纯 todo_write 全完成时，
//     计划卡平滑退场消失且绝不渲染灰底总报告/绿框验证结论/查看完整报告，同时底部停靠槽高度（dockH）严格归 0；
//  2. #010-C：Running/Paused 执行态完全不渲染底栏（无「正在执行第」「暂停」「继续」），Draft 态保留三操作；
//  3. #010-D：点击步骤仅原地展开/折叠子项明细（或草案态编辑），卡片 Host 已移除右侧计划栏联动，绝不打开右侧计划栏。
package cards

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/ui/tokens/theme"
)

func TestRequirement010PlanDoneAutoHidesZeroDockHeightAndNoRightPanelLink(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	sid := "s-010-unified"
	a := &state.App{CurrentID: sid}
	a.AgentRuntime.Workflow.EnsureInit()
	plans := a.AgentRuntime.Workflow.Plans

	view := &state.SessionView{
		Id:     sid,
		Cancel: func() {},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "极简计划卡片改造", Done: true},
			{Id: 2, Seq: 1, Text: "按计划推进。", Done: false},
		},
	}

	var openPanelCalls int
	host := &Host{
		OpenPlanPanel: func(sessionID, requestID, title, file, plan string) {
			openPanelCalls++
		},
	}

	// 1. 挂载模拟底部 composer-stack（s.Gap(8) + 停靠计划槽 + 固定 64px 输入框盒），监测 dockH 真实变化。
	var dockEl ui.Element
	const composerBaseH float32 = 64

	draft := &workflow.UnifiedPlan{
		PlanID: "plan-010",
		Title:  "需求 010 计划极简减法",
		Goal:   "去总报告、去执行底栏、去右侧栏联动",
		Phase:  workflow.PhaseDraft,
		Steps: []workflow.PlanStep{
			{ID: "s1", Title: "删除总报告与绿框验证结论", State: workflow.TodoPending},
			{ID: "s2", Title: "取消执行态底栏与右侧联动", State: workflow.TodoPending},
		},
	}
	plans.LoadDraft(sid, "req-010", draft)

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12), s.Gap(12)).Children(func() {
				BuildTranscriptTodoCard(a, host, view)
				ui.Spacer()
				ui.Column().Key("mock-composer-dock").Ref(&dockEl).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					BuildDockedComposerPlanLive(a, host, view, nil)
					ui.Box().Key("mock-composer-box").Style(s.Width(s.Fill), s.Height(composerBaseH), s.Background(p.Float))
				})
			})
		})
	}, 640, 680)
	tt.Frame()
	tt.Frame()

	// Draft 态：对话流中展示草案卡，保留添加步骤/继续规划/批准执行，底部停靠槽 0 占位（dockH == 64）。
	for _, want := range []string{"添加步骤", "继续规划", "批准执行"} {
		if !tt.HasText(want) {
			t.Fatalf("Draft 态缺少操作按钮 %q，画面=%q", want, tt.Texts())
		}
	}
	if h := dockEl.Bounds().H; math.Abs(float64(h-composerBaseH)) > 0.5 {
		t.Fatalf("Draft 态底部停靠槽不应占位（期望 dockH=%.1f），实际=%.1f", composerBaseH, h)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "查看节点详情: 删除总报告与绿框验证结论"); ok {
		t.Fatal("Draft 态不应渲染右侧详情联动按钮")
	}

	// 2. 进入 Running 态（含步骤子项）：按 #013 Q2 无折叠直呈步骤列表、无执行底栏、无行内子项抽屉；
	// 默认流转绝不自动弹出右侧栏，仅用户主动点击步骤或顶栏「详情」时调用 Host.OpenPlanPanel。
	plans.SyncExecutionPlan(sid, &workflow.UnifiedPlan{
		PlanID: "plan-010",
		Title:  draft.Title,
		Goal:   draft.Goal,
		Phase:  workflow.PhaseRunning,
		Steps: []workflow.PlanStep{
			{
				ID: "s1", Title: "删除总报告与绿框验证结论", State: workflow.TodoCompleted, DurationSec: 15,
				Substeps: []string{"Edited plan_card.go", "Deleted plan_report.go"},
			},
			{
				ID: "s2", Title: "取消执行态底栏与右侧联动", State: workflow.TodoInProgress,
				Substeps: []string{"Edited plan_footer.go"},
			},
		},
	})
	a.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
	tt.Frame()
	tt.Frame()

	dockRunningH := dockEl.Bounds().H
	if dockRunningH <= composerBaseH+20 {
		t.Fatalf("Running 态停靠计划卡应正常渲染于底部停靠槽，dockH=%.1f", dockRunningH)
	}
	if openPanelCalls != 0 {
		t.Fatalf("Draft/Running 阶段流转绝不应自动弹出右侧计划栏，actual=%d", openPanelCalls)
	}
	for _, want := range []string{"删除总报告与绿框验证结论", "取消执行态底栏与右侧联动", "1/2", "详情"} {
		if !tt.HasText(want) {
			t.Fatalf("Running 态无折叠计划卡缺少预期文案 %q，画面=%q", want, tt.Texts())
		}
	}
	for _, banned := range []string{"正在执行第", "已暂停于第", "暂停", "继续", "添加步骤", "继续规划", "批准执行", "Deleted plan_report.go", "2 条"} {
		if tt.HasText(banned) {
			t.Fatalf("Running 态绝不应渲染执行底栏、Draft 按钮或行内子步骤抽屉 %q，画面=%q", banned, tt.Texts())
		}
	}

	// 用户主动点击步骤 1：选中 s1 并按需触发 Host.OpenPlanPanel 打开右侧计划详情面板（不展开行内子项）。
	if err := tt.Click("删除总报告与绿框验证结论"); err != nil {
		t.Fatalf("点击步骤 1 失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("Deleted plan_report.go") {
		t.Fatalf("按 #013 Q2 点击步骤不应在卡片行内展开子步骤抽屉，画面=%q", tt.Texts())
	}
	if openPanelCalls != 1 {
		t.Fatalf("用户主动点击步骤 1 应精准触发 1 次 Host.OpenPlanPanel，got=%d", openPanelCalls)
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatalf("点击顶栏详情按钮失败: %v", err)
	}
	tt.Frame()
	if openPanelCalls != 2 {
		t.Fatalf("用户主动点击顶栏详情应再次触发 Host.OpenPlanPanel，got=%d", openPanelCalls)
	}

	// 3. 切入 Paused 态：同样无执行态底栏。
	plans.SetPhase(sid, workflow.PhasePaused)
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	for _, banned := range []string{"已暂停于第", "继续"} {
		if tt.HasText(banned) {
			t.Fatalf("Paused 态绝不应渲染执行底栏 %q，画面=%q", banned, tt.Texts())
		}
	}
	for _, btnLbl := range []string{"暂停", "继续"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, btnLbl); ok {
			t.Fatalf("Paused 态绝不应渲染执行底栏 %q 按钮", btnLbl)
		}
	}

	// 4. 进入 PhaseDone：计划卡平滑退场彻底消失，绝不渲染总报告/验证结论/查看完整报告，dockH 精准归 64.0px！
	plans.SyncExecutionPlan(sid, &workflow.UnifiedPlan{
		PlanID: "plan-010",
		Title:  draft.Title,
		Goal:   draft.Goal,
		Phase:  workflow.PhaseDone,
		Steps: []workflow.PlanStep{
			{ID: "s1", Title: "删除总报告与绿框验证结论", State: workflow.TodoCompleted, DurationSec: 15},
			{ID: "s2", Title: "取消执行态底栏与右侧联动", State: workflow.TodoCompleted, DurationSec: 18},
		},
	})
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	if ShouldEmbedPlanInTranscript(a, view, sid) || HasDockedComposerPlan(a, view, sid) || HasVisiblePlanCard(a, view, sid) {
		t.Fatal("PhaseDone 后 ShouldEmbedPlanInTranscript / HasDockedComposerPlan / HasVisiblePlanCard 必须全部为 false")
	}
	tt.Advance(55 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("2/2") {
		t.Fatalf("PhaseDone 完成确认停留期内应先展示 2/2 完成态，画面=%q", tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	for _, banned := range []string{
		"去总报告、去执行底栏、去右侧栏联动", "删除总报告与绿框验证结论",
		"全部计划步骤已完成并验证通过。", "验证结论", "核心产出", "查看完整报告", "go test -race 全绿",
	} {
		if tt.HasText(banned) {
			t.Fatalf("PhaseDone 后计划卡片与总报告必须全部消失，不应残留 %q，画面=%q", banned, tt.Texts())
		}
	}
	if dockDoneH := dockEl.Bounds().H; math.Abs(float64(dockDoneH-composerBaseH)) > 0.5 {
		t.Fatalf("PhaseDone 退场完成后底部停靠区高度必须精准回落到纯输入框 %.1f（零空白占位/零多余 gap），实际=%.1f",
			composerBaseH, dockDoneH)
	}
	if openPanelCalls != 2 {
		t.Fatalf("PhaseDone 自动退场期间绝不应额外触发右侧计划栏：openPanelCalls=%d", openPanelCalls)
	}
	assertCleanReactive(t, tt)
}

func TestRequirement010LegacyTodoWriteAllDoneHidesAndZeroesDockHeight(t *testing.T) {
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	sid := "s-010-legacy"
	a := &state.App{CurrentID: sid}
	a.AgentRuntime.Workflow.EnsureInit()

	runDet, _ := json.Marshal(workflow.TodoDetails{
		Goal: "纯 todo_write 完成态自动隐藏测试",
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "步骤一已完成", Status: workflow.TodoCompleted},
			{ID: "2", Content: "步骤二进行中", Status: workflow.TodoInProgress},
		},
	})
	view := &state.SessionView{
		Id:     sid,
		Cancel: func() {},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请跑纯 todo_write", Done: true},
			{
				Id: 2, Seq: 1, Done: false,
				ToolCalls: []*state.ToolCallEntry{{Id: "td-1", Name: "todo_write", Done: true, Details: runDet}},
			},
		},
	}

	var dockEl ui.Element
	const composerBaseH float32 = 60
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Justify(s.End), s.Padding(12)).Children(func() {
				ui.Column().Key("legacy-composer-dock").Ref(&dockEl).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					BuildInlineTodoCard(a, nil, view, 860)
					ui.Box().Style(s.Width(s.Fill), s.Height(composerBaseH), s.Background(p.Float))
				})
			})
		})
	}, 860, 480)
	tt.Frame()
	tt.Frame()

	if dockEl.Bounds().H <= composerBaseH+20 {
		t.Fatalf("未完成纯 todo_write 应渲染于底部停靠区，dockH=%.1f", dockEl.Bounds().H)
	}

	// 全部 todo_write 步骤完成：卡片平滑退场消失且 dockH 精准归回纯输入框高度。
	doneDet, _ := json.Marshal(workflow.TodoDetails{
		Goal: "纯 todo_write 完成态自动隐藏测试",
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "步骤一已完成", Status: workflow.TodoCompleted},
			{ID: "2", Content: "步骤二进行中", Status: workflow.TodoCompleted},
		},
	})
	view.Messages[1].ToolCalls = append(view.Messages[1].ToolCalls, &state.ToolCallEntry{
		Id: "td-2", Name: "todo_write", Done: true, Details: doneDet,
	})
	view.Cancel = nil
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Advance(55 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("2/2") {
		t.Fatalf("纯 todo_write 全完成停留期内应先展示 2/2 完成态，画面=%q", tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if HasOpenSessionTodos(a, view) || ShouldEmbedPlanInTranscript(a, view, sid) {
		t.Fatal("纯 todo_write 全部完成后不应再存在活跃/可见待办")
	}
	if tt.HasText("纯 todo_write 完成态自动隐藏测试") || tt.HasText("不应显示的遗留总报告") || tt.HasText("不应显示的验证结论") {
		t.Fatalf("纯 todo_write 全部完成后卡片及总报告应彻底消失，画面=%q", tt.Texts())
	}
	if h := dockEl.Bounds().H; math.Abs(float64(h-composerBaseH)) > 0.5 {
		t.Fatalf("纯 todo_write 全部完成后 dockH 必须精准归回 %.1f，实际=%.1f", composerBaseH, h)
	}
	_ = statewf.DetailTabNode
	assertCleanReactive(t, tt)
}

func TestTodoCardDurationRoundingAndPendingFenceAndBareTool(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	d1, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoInProgress},
		{ID: "2", Content: "第二步", Status: workflow.TodoPending},
	}})
	d2, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoCompleted},
		{ID: "2", Content: "第二步", Status: workflow.TodoInProgress},
	}})
	d3, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoCompleted},
		{ID: "2", Content: "第二步", Status: workflow.TodoCompleted},
	}})
	// 1. 并发未完成 todo_write 栅栏：其后 edit 不得误归入步骤 1；裸 pending edit 也不应出现。
	a := &state.App{CurrentID: "s-fence"}
	v := &state.SessionView{
		Id: "s-fence",
		Messages: []*state.ChatMessage{{
			Id: 1,
			ToolCalls: []*state.ToolCallEntry{
				{Id: "tw1", Name: "todo_write", Done: true, Details: d1, FinishedAt: t0},
				{Id: "bare", Name: "edit", Done: false, Pending: true},
				{Id: "tw2", Name: "todo_write", Done: false, Details: d2},
				{Id: "e2", Name: "edit", Done: true, Input: json.RawMessage(`{"path":"step2.go"}`)},
			},
		}},
	}
	tl := ExtractSessionTodoTimelineCached(a, v)
	if len(tl.StepMeta["1"].Substeps) != 0 {
		t.Fatalf("裸 pending edit 与未完成 todo_write 后的工具均不应归入步骤 1，got=%+v", tl.StepMeta["1"].Substeps)
	}

	// 2. 完成态四舍五入与缓存写入：1.77s -> 2s，0.45s -> 1s，TotalDoneSec = 3s。
	v.Messages[0].ToolCalls[2].Done = true
	v.Messages[0].ToolCalls[2].FinishedAt = t0.Add(1770 * time.Millisecond)
	v.Messages[0].ToolCalls = append(v.Messages[0].ToolCalls, &state.ToolCallEntry{
		Id: "tw3", Name: "todo_write", Done: true, Details: d3, FinishedAt: t0.Add(2220 * time.Millisecond),
	})
	tlDone := ExtractSessionTodoTimelineCached(a, v)
	if tlDone.StepMeta["1"].DurationSec != 2 || tlDone.StepMeta["2"].DurationSec != 1 || tlDone.TotalDoneSec != 3 {
		t.Fatalf("四舍五入与总耗时不符：s1=%d s2=%d total=%d", tlDone.StepMeta["1"].DurationSec, tlDone.StepMeta["2"].DurationSec, tlDone.TotalDoneSec)
	}

	// 3. BuildDockedTodoCardForPane 切入完成态时，必须先刷新 TodoCache 写入最后一步 DurationSec。
	sid := "s-dock-flush"
	a2 := &state.App{CurrentID: sid}
	a2.AgentRuntime.Workflow.EnsureInit()
	v2 := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{{
			Id: 1,
			ToolCalls: []*state.ToolCallEntry{
				{Id: "tw1", Name: "todo_write", Done: true, Details: d1, FinishedAt: t0},
				{Id: "tw2", Name: "todo_write", Done: true, Details: d2, FinishedAt: t0.Add(2 * time.Second)},
			},
		}},
	}
	a2.AgentRuntime.Workflow.Plans.SyncTodos(sid, "右栏完成刷新", []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoCompleted},
		{ID: "2", Content: "第二步", Status: workflow.TodoInProgress},
	})
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildDockedTodoCardForPane(a2, nil, nil, func() *state.SessionView { return v2 }, func() float32 { return 720 }, func() bool { return true })
		})
	}, 320, 480)
	defer tt.Close()
	tt.Frame()
	v2.Messages[0].ToolCalls = append(v2.Messages[0].ToolCalls, &state.ToolCallEntry{
		Id: "tw3", Name: "todo_write", Done: true, Details: d3, FinishedAt: t0.Add(4800 * time.Millisecond),
	})
	a2.AgentRuntime.Workflow.Plans.SyncTodos(sid, "右栏完成刷新", []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoCompleted},
		{ID: "2", Content: "第二步", Status: workflow.TodoCompleted},
	})
	a2.Signals.Notify(kit.DomainChat)
	tt.Frame()
	cached := a2.AgentRuntime.Workflow.TodoCache[v2.UiKey()].Timeline
	if cached.StepMeta["2"].DurationSec != 3 {
		t.Fatalf("右栏完成态应先刷新 TodoCache 写入最后一步 3s 耗时，got=%d", cached.StepMeta["2"].DurationSec)
	}
}
