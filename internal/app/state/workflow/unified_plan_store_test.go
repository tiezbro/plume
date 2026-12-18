// unified_plan_store_test.go 全面验证 state/workflow 统一计划管理器的 Draft 编辑、双栏联动、Keep planning 合并、Approve 原地锁定、运行期同步与精准通知。
package workflow

import (
	"testing"
	"time"

	corewf "plume/internal/core/agent/workflow"
)

func TestUnifiedPlanManagerDraftEditSelectionAndPreciseNotify(t *testing.T) {
	mgr := NewUnifiedPlanManager()
	var events []PlanChangeEvent
	mgr.SetOnChange(func(ev PlanChangeEvent) { events = append(events, ev) })

	sigA := mgr.SessionSignal("sess-a")
	sigB := mgr.SessionSignal("sess-b")

	draft := &corewf.UnifiedPlan{
		PlanID:    "plan-1",
		Goal:      "构建统一计划卡",
		ModelName: "Claude Sonnet",
		Steps: []corewf.PlanStep{
			{ID: "step-1", Title: "梳理数据模型", DetailMarkdown: "初版详案", Files: []string{"a.go"}},
			{ID: "step-2", Title: "更新工具协议"},
			{ID: "step-3", Title: "补充单元测试"},
		},
	}
	st := mgr.LoadDraft("sess-a", "req-1", draft)
	if st == nil || st.SelectedStepID != "step-1" || st.DetailTab != DetailTabNode {
		t.Fatalf("LoadDraft 初始态异常: %+v", st)
	}
	if sigA.Peek() != 1 || sigB.Peek() != 0 {
		t.Fatalf("精准通知隔离失败: sigA=%d sigB=%d", sigA.Peek(), sigB.Peek())
	}

	// 无实质变化的操作不得触发多余通知。
	if mgr.RenameStep("sess-a", "step-1", "梳理数据模型") {
		t.Fatal("同标题改名不应返回 true")
	}
	if mgr.ReorderStep("sess-a", 1, 1) || mgr.ReorderStep("sess-a", -1, 2) {
		t.Fatal("无效重排不应返回 true")
	}
	if mgr.SelectStep("sess-a", "step-1") {
		t.Fatal("重复选中当前节点且已在 DetailTabNode 不应触发多余变更")
	}
	if sigA.Peek() != 1 {
		t.Fatalf("无变化操作不应递增信号代数，实际=%d", sigA.Peek())
	}

	// 1. 原地改名。
	if !mgr.RenameStep("sess-a", "step-2", "升级 submit_plan 与 todo_write") {
		t.Fatal("RenameStep 应成功")
	}
	if got := mgr.ActivePlan("sess-a").Steps[1]; got.Title != "升级 submit_plan 与 todo_write" || !got.UserEdited {
		t.Fatalf("RenameStep 结果异常: %+v", got)
	}

	// 2. 选中 step-2 后将其拖拽到首位，SelectedStepID 应稳定跟踪 step-2。
	if !mgr.SelectStep("sess-a", "step-2") {
		t.Fatal("SelectStep 应成功")
	}
	if !mgr.ReorderStep("sess-a", 1, 0) {
		t.Fatal("ReorderStep 应成功")
	}
	sel, idx, ok := mgr.SelectedStep("sess-a")
	if !ok || sel.ID != "step-2" || idx != 0 {
		t.Fatalf("拖拽重排后 SelectedStep 应跟踪至 idx=0 step-2: ok=%v idx=%d sel=%+v", ok, idx, sel)
	}

	// 3. 右侧边栏编辑节点详情、文件与批注，实时双向同步回草案并标 UserEdited=true。
	if !mgr.UpdateStepDetail("sess-a", "step-2", "## 新协议\n支持 goal+steps", []string{"tool.go", "tool.go", "plan.go"}, "必须向后兼容旧会话") {
		t.Fatal("UpdateStepDetail 应成功")
	}
	sel, _, _ = mgr.SelectedStep("sess-a")
	if sel.DetailMarkdown != "## 新协议\n支持 goal+steps" || len(sel.Files) != 2 || len(sel.Comments) != 1 || sel.Comments[0] != "必须向后兼容旧会话" || !sel.UserEdited {
		t.Fatalf("右侧详情编辑同步异常: %+v", sel)
	}

	// 4. 尾部追加新步骤与删除当前选中项自动平滑移焦。
	added, ok := mgr.AddStep("sess-a", "验证双主题渲染")
	if !ok || added.ID == "" || !added.UserEdited {
		t.Fatalf("AddStep 异常: ok=%v added=%+v", ok, added)
	}
	nextSel, ok := mgr.DeleteStep("sess-a", "step-2")
	if !ok || nextSel != "step-1" {
		t.Fatalf("删除首位选中节点后应平滑移焦至新首位 step-1，实际 nextSel=%q ok=%v", nextSel, ok)
	}

	// 5. 切换报告视图与展开态。
	if !mgr.OpenReportView("sess-a") || mgr.Get("sess-a").DetailTab != DetailTabReport {
		t.Fatal("OpenReportView 应切至 DetailTabReport")
	}
	if !mgr.SelectStep("sess-a", "step-1") || mgr.Get("sess-a").DetailTab != DetailTabNode {
		t.Fatal("再次点击步骤应自动切回 DetailTabNode")
	}
	if !mgr.SetStepExpanded("sess-a", "step-1", true) || !mgr.IsStepExpanded("sess-a", "step-1") {
		t.Fatal("SetStepExpanded 异常")
	}

	// 确认另一会话信号全程零污染。
	if sigB.Peek() != 0 {
		t.Fatalf("sess-b 不应受到 sess-a 任何编辑广播影响，实际 sigB=%d", sigB.Peek())
	}
	if len(events) == 0 || events[len(events)-1].SessionID != "sess-a" {
		t.Fatalf("精准事件记录异常: %+v", events)
	}
}

func TestUnifiedPlanManagerKeepPlanningAndApproveInPlace(t *testing.T) {
	mgr := NewUnifiedPlanManager()
	fixedNow := time.Date(2026, 12, 9, 19, 30, 0, 0, time.UTC)
	mgr.SetClock(func() time.Time { return fixedNow })

	st := mgr.LoadDraft("sess-1", "req-1", &corewf.UnifiedPlan{
		PlanID: "plan-fixed-id",
		Goal:   "上线统一计划模式",
		Steps: []corewf.PlanStep{
			{ID: "step-1", Title: "实现核心底座"},
			{ID: "step-2", Title: "升级工具协议"},
		},
	})
	origPtr := st

	// 用户改名并添加一条待清理的空标题行。
	mgr.RenameStep("sess-1", "step-1", "实现 L1 统一核心底座")
	mgr.AddStep("sess-1", "   ")

	// 1. Keep planning：进入 Reviewing 态并产出修订 diff，随后合并 AI Review 建议步骤（标 Suggested=true + 时间戳）。
	replyKeep, ok := mgr.BuildPlanReplyForKeepPlanning("sess-1", "检查是否有遗漏验证步")
	if !ok || replyKeep.Action != corewf.PlanDecisionKeepPlanning || mgr.Get("sess-1").Plan.Phase != corewf.PhaseReviewing {
		t.Fatalf("BuildPlanReplyForKeepPlanning 状态异常: ok=%v reply=%+v", ok, replyKeep)
	}
	if replyKeep.RevisionDiff == nil || len(replyKeep.RevisionDiff.RenamedSteps) != 1 {
		t.Fatalf("Keep planning 应携带精确改名 diff: %+v", replyKeep.RevisionDiff)
	}

	suggested, ok := mgr.ApplyKeepPlanningResponse("sess-1", []corewf.PlanStep{
		{ID: "step-1", Title: "AI 尝试覆盖但应保留用户标题", DetailMarkdown: "AI 补充详案"},
		{ID: "step-2", Title: "升级工具协议", DetailMarkdown: "完整协议细节"},
		{ID: "step-ai-1", Title: "补充并发竞态单测", DetailMarkdown: "运行 go test -race", Files: []string{"unified_plan_store_test.go"}, Suggested: true},
	})
	if !ok || mgr.Get("sess-1").Plan.Phase != corewf.PhaseDraft {
		t.Fatalf("ApplyKeepPlanningResponse 应切回 PhaseDraft: ok=%v phase=%v", ok, mgr.Get("sess-1").Plan.Phase)
	}
	if len(suggested) != 1 || suggested[0].ID != "step-ai-1" || !suggested[0].Suggested || suggested[0].SuggestedAtMs != fixedNow.UnixMilli() {
		t.Fatalf("新建议步应标记 Suggested=true 并附时间戳: %+v", suggested)
	}
	// 用户手动改名的 step-1 标题必须被保护，而原空 DetailMarkdown 可由 AI 补全。
	curSteps := mgr.ActivePlan("sess-1").Steps
	if curSteps[0].Title != "实现 L1 统一核心底座" || curSteps[0].DetailMarkdown != "AI 补充详案" {
		t.Fatalf("合并复核步骤时未正确保留用户编辑: %+v", curSteps[0])
	}

	// 再追加一条空行测试 ApprovePlan 清理。
	mgr.AddStep("sess-1", " ")

	// 2. ApprovePlan：清理空标题行、原地切换 PhaseRunning、绝不重置 PlanID 或实例指针。
	replyApp, appRes, ok := mgr.BuildPlanReplyForApprove("sess-1", true, false, "", "开始执行")
	if !ok || !replyApp.Accept || replyApp.Action != corewf.PlanDecisionApprove {
		t.Fatalf("BuildPlanReplyForApprove 失败: ok=%v reply=%+v", ok, replyApp)
	}
	if mgr.Get("sess-1") != origPtr {
		t.Fatal("ApprovePlan 必须原地切换，绝不可替换 SessionPlanState 实例")
	}
	if appRes.Plan.PlanID != "plan-fixed-id" || appRes.Plan.Phase != corewf.PhaseRunning {
		t.Fatalf("ApprovePlan 必须保留同一 PlanID 并切入 PhaseRunning: %+v", appRes.Plan)
	}
	if appRes.RemovedEmpty == 0 {
		t.Fatalf("ApprovePlan 应清理空标题草稿行，RemovedEmpty=%d", appRes.RemovedEmpty)
	}
	for _, s := range appRes.Plan.Steps {
		if s.Title == "" {
			t.Fatalf("锁定后步骤列表不应残留空标题行: %+v", appRes.Plan.Steps)
		}
	}
	if !appRes.Diff.HasChanges() || appRes.Prompt == "" {
		t.Fatalf("ApprovePlan 应返回结构化 Diff 与执行提示词: %+v", appRes)
	}

	// 3. 暂停/恢复、节点失败重试/跳过、完成报告更新。
	if !mgr.SetPhase("sess-1", corewf.PhasePaused) || mgr.Get("sess-1").Plan.Phase != corewf.PhasePaused {
		t.Fatal("SetPhase(PhasePaused) 失败")
	}
	if !mgr.SetPhase("sess-1", corewf.PhaseRunning) || mgr.Get("sess-1").Plan.Phase != corewf.PhaseRunning {
		t.Fatal("SetPhase(PhaseRunning) 失败")
	}
	if !mgr.UpdateStepState("sess-1", "step-1", corewf.TodoFailed, "boom") {
		t.Fatal("UpdateStepState(failed) 失败")
	}
	if !mgr.UpdateStepState("sess-1", "step-1", corewf.TodoCompleted, "") {
		t.Fatal("UpdateStepState(completed) 失败")
	}
	for _, stp := range mgr.ActivePlan("sess-1").Steps {
		if stp.State != corewf.TodoCompleted {
			mgr.UpdateStepState("sess-1", stp.ID, corewf.TodoCompleted, "")
		}
	}
	donePlan := mgr.ActivePlan("sess-1")
	if donePlan.Phase != corewf.PhaseDone || donePlan.UpdatedAt != fixedNow.UnixMilli() {
		t.Fatalf("完成态阶段或更新时间异常: %+v", donePlan)
	}
}

func TestUnifiedPlanManagerAutoModeTodosAndRuntimeCleanup(t *testing.T) {
	var rt Runtime
	rt.EnsureInit()
	if rt.Plans == nil {
		t.Fatal("Runtime.EnsureInit 必须自动初始化 Plans")
	}

	// 普通自动模式：todo_write 直接进入 PhaseRunning，后续更新全部完成自动切入 PhaseDone。
	st := rt.Plans.SyncTodos("sess-auto", "快速修复 Bug", []corewf.TodoItem{
		{ID: "1", Content: "定位根因", Status: corewf.TodoCompleted, DurationSec: 8, Files: []string{"bug.go"}},
		{ID: "2", Content: "提交修复", Status: corewf.TodoInProgress},
	})
	if st == nil || st.Plan.Phase != corewf.PhaseRunning || st.Plan.Goal != "快速修复 Bug" {
		t.Fatalf("普通模式 SyncTodos 应直接进入 PhaseRunning: %+v", st)
	}
	planID := st.Plan.PlanID

	rt.Plans.SyncTodos("sess-auto", "快速修复 Bug", []corewf.TodoItem{
		{ID: "1", Content: "定位根因", Status: corewf.TodoCompleted, DurationSec: 8},
		{ID: "2", Content: "提交修复", Status: corewf.TodoCompleted, DurationSec: 12, Files: []string{"bug_test.go"}},
	})
	done := rt.Plans.ActivePlan("sess-auto")
	if done == nil || done.PlanID != planID || done.Phase != corewf.PhaseDone || len(done.Steps) != 2 || len(done.Steps[0].Files) != 1 || len(done.Steps[1].Files) != 1 {
		t.Fatalf("执行同步收口异常（应保留 PlanID 与前步文件并切入 PhaseDone）: %+v", done)
	}

	rt.CleanupSession("sess-auto", "sess-auto")
	if rt.Plans.Get("sess-auto") != nil {
		t.Fatal("Runtime.CleanupSession 应彻底清理会话统一计划状态")
	}
}

func TestUnifiedPlanKeepPlanningIDCollisionAndNewExecutionClearsStaleReport(t *testing.T) {
	mgr := NewUnifiedPlanManager()
	mgr.LoadDraft("sess-fix", "req-1", &corewf.UnifiedPlan{
		PlanID: "plan-a",
		Goal:   "原始目标",
		Steps: []corewf.PlanStep{
			{ID: "step-1", Title: "第一步"},
			{ID: "step-2", Title: "第二步"},
		},
	})
	mgr.UpdateGoal("sess-fix", "用户改过的目标")
	mgr.RenameStep("sess-fix", "step-2", "用户手改第二步")
	added, _ := mgr.AddStep("sess-fix", "用户新增第三步")
	mgr.BeginKeepPlanning("sess-fix", "请补充验证")

	// AI 回传带空 ID 新步骤且遗漏用户编辑的 step-2 / added.ID，且尝试覆盖 Goal。
	mgr.LoadDraft("sess-fix", "req-2", &corewf.UnifiedPlan{
		PlanID: "plan-a",
		Goal:   "AI 覆写目标",
		Steps: []corewf.PlanStep{
			{ID: "step-1", Title: "第一步"},
			{ID: "", Title: "AI 无 ID 建议步"},
		},
	})
	cur := mgr.ActivePlan("sess-fix")
	if cur.Goal != "用户改过的目标" {
		t.Fatalf("PhaseReviewing 回传不应覆盖用户手改的 Goal: got=%q", cur.Goal)
	}
	foundUser2, foundUser3, foundAI := false, false, false
	for _, s := range cur.Steps {
		if s.ID == "step-2" && s.Title == "用户手改第二步" {
			foundUser2 = true
		}
		if s.ID == added.ID && s.Title == "用户新增第三步" {
			foundUser3 = true
		}
		if s.Title == "AI 无 ID 建议步" && s.Suggested && s.ID != "step-2" && s.ID != added.ID {
			foundAI = true
		}
	}
	if !foundUser2 || !foundUser3 || !foundAI {
		t.Fatalf("Keep planning 合并发生 ID 碰撞或丢步: %+v", cur.Steps)
	}

	// 验证 Decline 清理僵尸草案。
	mgr.DismissDraft("sess-fix", "req-2")
	if mgr.Get("sess-fix") != nil {
		t.Fatalf("DismissDraft 应清理被拒绝草案，got=%+v", mgr.Get("sess-fix"))
	}

	// 验证同会话完成后启动新任务时正常切回 PhaseRunning。
	mgr.SyncTodos("sess-fix", "任务一", []corewf.TodoItem{
		{ID: "step-1", Content: "完成任务一", Status: corewf.TodoCompleted},
	})
	if st := mgr.ActivePlan("sess-fix"); st == nil || st.Phase != corewf.PhaseDone {
		t.Fatalf("任务一应为 PhaseDone: %+v", st)
	}
	mgr.SyncTodos("sess-fix", "任务二", []corewf.TodoItem{
		{ID: "step-1", Content: "执行任务二", Status: corewf.TodoInProgress},
	})
	if st := mgr.ActivePlan("sess-fix"); st == nil || st.Phase != corewf.PhaseRunning {
		t.Fatalf("任务二开始后应切回 PhaseRunning: %+v", st)
	}

	// 验证 ProjectLegacyTodos 对 TodoFailed 输出 ProjectedPlanFailed 且可操作。
	proj := ProjectLegacyTodos(TodoTimelineSnap{
		Items: []corewf.TodoItem{{ID: "1", Content: "执行单测", Status: corewf.TodoFailed}},
	}, false, false, false, true)
	if proj.Status != ProjectedPlanFailed || !proj.Steps[0].CanAct {
		t.Fatalf("ProjectLegacyTodos 应将 TodoFailed 映射为 ProjectedPlanFailed 且 CanAct=true: %+v", proj)
	}
}

func TestUnifiedPlanApprovePromotesFirstPendingAndAutoFollows(t *testing.T) {
	mgr := NewUnifiedPlanManager()
	mgr.LoadDraft("sess-ap", "req-ap", &corewf.UnifiedPlan{
		PlanID: "plan-ap",
		Goal:   "原始草案完整目标",
		Steps: []corewf.PlanStep{
			{ID: "s1", Title: "第一步", State: corewf.TodoPending},
			{ID: "s2", Title: "第二步", State: corewf.TodoPending},
		},
	})
	res, ok := mgr.ApprovePlan("sess-ap")
	if !ok || res.Plan.Steps[0].State != corewf.TodoInProgress {
		t.Fatalf("ApprovePlan 应将首个 pending 步骤置为 TodoInProgress，got=%+v", res.Plan)
	}
	// 执行期 todo_write 携带简短 goal 时，已批准计划主标题保持稳定；未钉选时自动跟随推进到 s2。
	mgr.SyncTodos("sess-ap", "简短临时标题", []corewf.TodoItem{
		{ID: "s1", Content: "第一步", Status: corewf.TodoCompleted},
		{ID: "s2", Content: "第二步", Status: corewf.TodoInProgress},
	})
	st := mgr.Get("sess-ap")
	if st.Plan.DisplayGoal() != "原始草案完整目标" {
		t.Fatalf("已批准计划主标题不应被 todo_write 覆盖突变，got=%q", st.Plan.DisplayGoal())
	}
	if st.SelectedStepID != "s2" {
		t.Fatalf("未手动钉选时应自动跟随当前进行中步骤 s2，got=%q", st.SelectedStepID)
	}
	// 手动点回已完成步骤 s1 后应钉选，后续推进不抢焦。
	mgr.SelectStep("sess-ap", "s1")
	if !st.UserPinnedStep || st.SelectedStepID != "s1" {
		t.Fatalf("手动选中历史步 s1 应置位 UserPinnedStep，got pinned=%v sel=%q", st.UserPinnedStep, st.SelectedStepID)
	}
}
