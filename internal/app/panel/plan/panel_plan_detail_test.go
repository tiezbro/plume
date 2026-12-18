package plan

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func newTestUnifiedDraftApp(sid string) (*state.App, statewf.PanelTabRef) {
	a := &state.App{}
	a.CurrentID = sid
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.Plans.LoadDraft(sid, "req-draft", &corewf.UnifiedPlan{
		PlanID:    "plan-006",
		SessionID: sid,
		Title:     "统一计划模式与节点详情联动",
		Goal:      "重构 Plan Mode 与 TodoList 为同一套全生命周期体验，并在右侧支持节点实时双向编辑",
		ModelName: "Claude Sonnet 4.6",
		Phase:     corewf.PhaseDraft,
		Steps: []corewf.PlanStep{
			{
				ID:             "step-1",
				Title:          "扩展计划面板右侧节点双向编辑视图",
				DetailMarkdown: "### 设计要点\n\n- 保持外层面板常驻，避免切换节点闪烁\n- 实时同步标题、详细说明、目标文件与批注",
				Files:          []string{"internal/app/panel/plan/entry.go", "internal/app/panel/plan/panel_plan_detail_draft.go"},
				Comments:       []string{"确保 ReduceMotion 下单帧瞬切"},
				Suggested:      true,
				State:          corewf.TodoPending,
			},
			{
				ID:             "step-2",
				Title:          "构建执行档案时间线与关联子智能体记录",
				DetailMarkdown: "聚合工具调用入参、输出、耗时及子智能体任务跳转入口。",
				Files:          []string{"internal/app/panel/plan/panel_plan_detail_exec.go"},
				State:          corewf.TodoPending,
			},
			{
				ID:             "step-3",
				Title:          "补全结构化完成报告与双主题回归测试",
				DetailMarkdown: "验证报告统计、文件跳转与点击步骤直达执行档案。",
				Files:          []string{"internal/app/panel/plan/panel_plan_detail_report.go"},
				State:          corewf.TodoPending,
			},
		},
	})
	ref := statewf.PanelTabRef{
		ID:    10,
		Kind:  "plan",
		Owner: statewf.PanelOwnerKey{SessionID: sid},
	}
	return a, ref
}

func savePNG2x(t *testing.T, dir, name string, img image.Image) {
	t.Helper()
	if dir == "" || img == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建截图目录失败: %v", err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("创建截图文件失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
}

func TestUnifiedPlanDraftBidirectionalEditAndActions(t *testing.T) {
	a, ref := newTestUnifiedDraftApp("sess-draft")
	plans := a.AgentRuntime.Workflow.Plans
	var openedFile string
	keepCnt, approveCnt := 0, 0
	host := &Host{
		OnOpenFile:     func(p string) { openedFile = p },
		OnKeepPlanning: func() { keepCnt++ },
		OnApprovePlan:  func() { approveCnt++ },
	}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	m := locales.In("")

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, host, ref)
		})
	}, 460, 860)
	tt.Frame()
	tt.Frame()

	// 验证草案首节点序位与 Suggested 徽标呈现。
	if !tt.HasText(m.PlanDetailStepCounter(1, 3)) || !tt.HasText(m.PlanNodeSuggestedBadge()) {
		t.Fatalf("草案节点详情应展示序位与 AI 建议徽标，画面=%q", tt.Texts())
	}

	// 1. 点击已有目标文件触发 Host.OnOpenFile。
	if err := tt.Click("internal/app/panel/plan/entry.go"); err != nil {
		t.Fatalf("点击目标文件失败: %v", err)
	}
	tt.Frame()
	if openedFile != "internal/app/panel/plan/entry.go" {
		t.Fatalf("期望打开 entry.go，got=%q", openedFile)
	}

	// 2. 在右侧实时编辑节点标题并同步回 Plans。
	if err := tt.Focus(m.PlanNodeTitlePlaceholder()); err != nil {
		t.Fatalf("聚焦节点标题框失败: %v", err)
	}
	tt.Type("·已修订")
	tt.Frame()
	step, _, ok := plans.SelectedStep("sess-draft")
	if !ok || !strings.Contains(step.Title, "·已修订") || !step.UserEdited {
		t.Fatalf("右侧修改标题应实时同步回 Plans 并标 UserEdited=true，got=%+v", step)
	}
	if !tt.HasText(m.PlanNodeEditedBadge()) {
		t.Fatalf("编辑后应显示「已编辑」轻徽标，画面=%q", tt.Texts())
	}

	// 3. 外部中栏改名反向同步到右侧输入框（再键入后缀直接证明输入框值已同步更新）。
	plans.RenameStep("sess-draft", "step-1", "中栏同步后的新标题")
	tt.Frame()
	tt.Type("!")
	tt.Frame()
	if step, _, _ = plans.SelectedStep("sess-draft"); step.Title != "中栏同步后的新标题!" {
		t.Fatalf("外部 RenameStep 应双向同步至右侧标题输入框，got=%q", step.Title)
	}

	// 4. 在右侧多行编辑框实时补充详细设计说明，并切换 Markdown 预览。
	if err := tt.Focus(m.PlanNodeDesignPlaceholder()); err != nil {
		t.Fatalf("聚焦详细说明框失败: %v", err)
	}
	tt.Type("\n- 补充边界验收")
	tt.Frame()
	step, _, _ = plans.SelectedStep("sess-draft")
	if !strings.Contains(step.DetailMarkdown, "补充边界验收") {
		t.Fatalf("修改详细设计说明应实时写回 Plans，got=%q", step.DetailMarkdown)
	}
	if err := tt.Click(m.PlanNodeModePreview()); err != nil {
		t.Fatalf("切换预览模式失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("设计要点") {
		t.Fatalf("Markdown 预览应渲染设计要点，画面=%q", tt.Texts())
	}
	if err := tt.Click(m.PlanNodeModeEdit()); err != nil {
		t.Fatalf("切回编辑模式失败: %v", err)
	}
	tt.Frame()

	// 5. 添加目标文件与节点级批注实时写回 Plans。
	if err := tt.Focus(m.PlanNodeAddFilePlaceholder()); err != nil {
		t.Fatalf("聚焦添加目标文件框失败: %v", err)
	}
	tt.Type("internal/app/panel/plan/panel_plan_trace.go")
	tt.Frame()
	if err := tt.Click(m.PlanNodeAddFileButton()); err != nil {
		t.Fatalf("点击添加目标文件失败: %v", err)
	}
	tt.Frame()
	step, _, _ = plans.SelectedStep("sess-draft")
	if len(step.Files) != 3 || step.Files[2] != "internal/app/panel/plan/panel_plan_trace.go" {
		t.Fatalf("新增目标文件应写回 Plans，got=%v", step.Files)
	}

	if err := tt.Focus(m.PlanNodeAddCommentPlaceholder()); err != nil {
		t.Fatalf("聚焦添加批注框失败: %v", err)
	}
	tt.Type("需校验空路径与重复路径去重")
	tt.Frame()
	if err := tt.Click(m.PlanNodeAddCommentButton()); err != nil {
		t.Fatalf("点击添加批注失败: %v", err)
	}
	tt.Frame()
	step, _, _ = plans.SelectedStep("sess-draft")
	if len(step.Comments) != 2 || step.Comments[1] != "需校验空路径与重复路径去重" {
		t.Fatalf("新增节点批注应写回 Plans，got=%v", step.Comments)
	}

	// 6. 底部快捷动作按钮联动。
	if err := tt.Click(m.PlanDetailKeepPlanning()); err != nil {
		t.Fatalf("点击 Keep planning 失败: %v", err)
	}
	if err := tt.Click(m.PlanDetailApprovePlan()); err != nil {
		t.Fatalf("点击 Approve plan 失败: %v", err)
	}
	tt.Frame()
	if keepCnt != 1 || approveCnt != 1 {
		t.Fatalf("期望 KeepPlanning=1 ApprovePlan=1，got=%d/%d", keepCnt, approveCnt)
	}

	// 7. PhaseReviewing 锁定态呈现提示条。
	plans.BeginKeepPlanning("sess-draft", "补充安全检查")
	tt.Frame()
	if !tt.HasText(m.PlanNodeReviewingLockHint()) {
		t.Fatalf("Reviewing 态应展示锁定提示，画面=%q", tt.Texts())
	}

	assertNoReactiveIssues(t, tt)
}

func TestUnifiedPlanNodeSwitchSmoothTransitionAndReduceMotion(t *testing.T) {
	a, ref := newTestUnifiedDraftApp("sess-nav")
	plans := a.AgentRuntime.Workflow.Plans
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	m := locales.In("")

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, &Host{}, ref)
		})
	}, 460, 760)
	tt.Frame()
	tt.Frame()

	// 点击下一节点：顶栏常驻、内容平滑切换至第 2 步，再切至第 3 步（零三 Tab 监控条）。
	if err := tt.Click(m.PlanDetailNextStep()); err != nil {
		t.Fatalf("点击下一节点失败: %v", err)
	}
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(m.PlanDetailStepCounter(2, 3)) {
		t.Fatalf("切换至下一节点中帧应已呈现第 2 步内容，画面=%q", tt.Texts())
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(m.PlanDetailNextStep()); err != nil {
		t.Fatalf("切换至第 3 节点失败: %v", err)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if cur := plans.Get("sess-nav"); cur.SelectedStepID != "step-3" {
		t.Fatalf("点击下一节点应切入 step-3，got step=%s", cur.SelectedStepID)
	}

	// 查看历史 Markdown 原文后再返回计划详情。
	if err := tt.Click(m.PlanDetailOpenRawMarkdown()); err != nil {
		t.Fatalf("点击查看计划原文失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.PlanDetailBackToUnified()) {
		t.Fatalf("切入原文视图后顶栏应提供返回计划详情按钮，画面=%q", tt.Texts())
	}
	if err := tt.Click(m.PlanDetailBackToUnified()); err != nil {
		t.Fatalf("点击返回计划详情失败: %v", err)
	}
	tt.Frame()

	// 开启 ReduceMotion 后切换上一节点应单帧瞬切无延迟。
	a.Prefs.ReduceMotion = "on"
	if err := tt.Click(m.PlanDetailPrevStep()); err != nil {
		t.Fatalf("ReduceMotion 下点击上一节点失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.PlanDetailStepCounter(2, 3)) {
		t.Fatalf("ReduceMotion 下应单帧切至第 2 步，画面=%q", tt.Texts())
	}

	assertNoReactiveIssues(t, tt)
}

func TestUnifiedPlanExecArchiveTraceSubagentsAndRetrySkip(t *testing.T) {
	sid := "sess-exec"
	a := &state.App{CurrentID: sid}
	a.AgentRuntime.Workflow.EnsureInit()

	plans := a.AgentRuntime.Workflow.Plans
	plans.SyncExecutionPlan(sid, &corewf.UnifiedPlan{
		PlanID:    "plan-exec",
		SessionID: sid,
		Goal:      "为公开 API 增加分布式限流保护",
		Phase:     corewf.PhaseRunning,
		Steps: []corewf.PlanStep{
			{ID: "step-1", Title: "调研架构", State: corewf.TodoCompleted, DurationSec: 18},
			{
				ID:             "step-2",
				Title:          "实现并发限流器与测试",
				DetailMarkdown: "采用令牌桶 + Redis Lua 原子扣减，并在高并发下通过 `-race`。",
				Comments:       []string{"429 响应必须携带 Retry-After 头"},
				Files:          []string{"internal/api/limiter/middleware.go"},
				State:          corewf.TodoFailed,
				DurationSec:    34,
				Error:          "TestTokenBucketBurst failed: burst cap off-by-one under concurrent requests",
			},
		},
	})
	plans.SelectStep(sid, "step-2")

	var retriedID, skippedID, openedFile string
	host := &Host{
		OnOpenFile:  func(fp string) { openedFile = fp },
		OnRetryStep: func(id string) { retriedID = id },
		OnSkipStep:  func(id string) { skippedID = id },
	}
	ref := statewf.PanelTabRef{ID: 11, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	m := locales.In("")

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, host, ref)
		})
	}, 480, 900)
	tt.Frame()
	tt.Frame()

	// 1. 验证失败报错区与内联 Retry / Skip 回调，以及直出的纯净设计说明与批注。
	if !tt.HasText("TestTokenBucketBurst failed") || !tt.HasText("429 响应必须携带 Retry-After 头") {
		t.Fatalf("执行态计划节点详情应直出失败报错与设计批注，画面=%q", tt.Texts())
	}
	// 2. 验证 #008 彻底砍掉工具调用时间线与关联子智能体列表、三 Tab 监控后台。
	for _, banned := range []string{m.PlanNodeTimelineHeading(), m.PlanNodeSubagentsHeading(), m.PlanDetailTabOverview()} {
		if tt.HasText(banned) {
			t.Fatalf("右侧计划面板已精简化，不应再出现监控后台冗余区块 %q，画面=%q", banned, tt.Texts())
		}
	}
	if err := tt.Click(m.PlanNodeRetryButton()); err != nil {
		t.Fatalf("点击重试失败: %v", err)
	}
	if err := tt.Click(m.PlanNodeSkipButton()); err != nil {
		t.Fatalf("点击跳过失败: %v", err)
	}
	tt.Frame()
	if retriedID != "step-2" || skippedID != "step-2" {
		t.Fatalf("Retry/Skip 应传递 step-2，got retry=%q skip=%q", retriedID, skippedID)
	}

	// 3. 点击目标文件触发 OnOpenFile。
	if err := tt.Click("internal/api/limiter/middleware.go"); err != nil {
		t.Fatalf("点击目标文件失败: %v", err)
	}
	tt.Frame()
	if openedFile != "internal/api/limiter/middleware.go" {
		t.Fatalf("点击目标文件应回调 OnOpenFile，got=%q", openedFile)
	}

	// 4. 验证回调为 nil 时 Retry/Skip 按钮优雅隐藏。
	ttNil := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, &Host{}, ref)
		})
	}, 460, 760)
	ttNil.Frame()
	if ttNil.HasText(m.PlanNodeRetryButton()) || ttNil.HasText(m.PlanNodeSkipButton()) {
		t.Fatalf("Host 回调为 nil 时应隐藏 Retry/Skip 按钮")
	}

	assertNoReactiveIssues(t, tt)
	assertNoReactiveIssues(t, ttNil)
}

func TestUnifiedPlanReportViewRemovedFallsBackToNodeDetail(t *testing.T) {
	sid := "sess-done"
	a := &state.App{CurrentID: sid}
	a.AgentRuntime.Workflow.EnsureInit()
	plans := a.AgentRuntime.Workflow.Plans
	plans.SyncExecutionPlan(sid, &corewf.UnifiedPlan{
		PlanID:    "plan-done",
		SessionID: sid,
		Goal:      "交付统一计划模式极简节点详情",
		Phase:     corewf.PhaseDone,
		Steps: []corewf.PlanStep{
			{ID: "s1", Title: "重构统一状态底座", State: corewf.TodoCompleted, DurationSec: 42, Files: []string{"internal/app/panel/plan/entry.go"}},
			{ID: "s2", Title: "演进右侧节点详情与双向编辑", State: corewf.TodoCompleted, DurationSec: 65, Files: []string{"internal/app/panel/plan/panel_plan_detail_draft.go"}},
			{ID: "s3", Title: "清理旧版实验开关", State: corewf.TodoSkipped},
		},
	})
	// 即使历史或外部状态将 DetailTab 置为 DetailTabReport，右侧计划面板亦不再渲染冗余总报告视图，直接呈现节点详情。
	plans.OpenReportView(sid)

	var openedFile string
	host := &Host{OnOpenFile: func(fp string) { openedFile = fp }}
	ref := statewf.PanelTabRef{ID: 12, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, host, ref)
		})
	}, 480, 920)
	tt.Frame()
	tt.Frame()

	for _, banned := range []string{
		"不应再渲染的冗余总报告总评文案",
		"不应再渲染的冗余核心产出条目",
		"不应再渲染的冗余绿框验证结论",
	} {
		if tt.HasText(banned) {
			t.Fatalf("右侧计划面板不应再渲染冗余总报告内容 %q，画面=%q", banned, tt.Texts())
		}
	}
	if !tt.HasText("重构统一状态底座") {
		t.Fatalf("应直接回退展示节点详情视图，画面=%q", tt.Texts())
	}

	if err := tt.Click("internal/app/panel/plan/entry.go"); err != nil {
		t.Fatalf("点击节点目标文件失败: %v", err)
	}
	tt.Frame()
	if openedFile != "internal/app/panel/plan/entry.go" {
		t.Fatalf("点击目标文件应触发 OnOpenFile，got=%q", openedFile)
	}

	assertNoReactiveIssues(t, tt)
}

func TestUnifiedPlanReactiveThemeSwitchZeroRebuild(t *testing.T) {
	a, ref := newTestUnifiedDraftApp("sess-theme")
	light := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	dark := kit.PlumePalette(true, s.Hex("#339cff"), 0.5)
	palSig := ui.NewSignal(light)
	m := locales.In("")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.Color(func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildPlanPane(a, &Host{}, ref)
	}, 460, 820)
	tt.Frame()
	tt.Frame()

	// 聚焦标题框并输入文本，随后实时热切换至深色主题，验证零重建、焦点保留且无响应式告警。
	if err := tt.Focus(m.PlanNodeTitlePlaceholder()); err != nil {
		t.Fatalf("聚焦节点标题框失败: %v", err)
	}
	palSig.Set(dark)
	tt.Frame()
	tt.Type("·深色保留焦点")
	tt.Frame()

	step, _, ok := a.AgentRuntime.Workflow.Plans.SelectedStep("sess-theme")
	if !ok || !strings.Contains(step.Title, "·深色保留焦点") {
		t.Fatalf("热切换主题后标题输入框应保持焦点零重建，got=%q", step.Title)
	}
	assertNoReactiveIssues(t, tt)
}

func TestUnifiedPlanVisual2xPNG(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_PLAN_DETAIL_PNG_DIR"))
	if outDir == "" {
		return
	}
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		p := kit.PlumePalette(tc.dark, s.Hex("#339cff"), 0.5)
		m := locales.In("")

		// 1. Draft 节点双向编辑态 + 切换中帧
		aDraft, refDraft := newTestUnifiedDraftApp("vis-draft-" + tc.name)
		hostDraft := &Host{OnOpenFile: func(string) {}, OnKeepPlanning: func() {}, OnApprovePlan: func() {}}
		ttDraft := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() {
				BuildPlanPane(aDraft, hostDraft, refDraft)
			})
		}, 460, 820)
		ttDraft.SetScale(2)
		ttDraft.Frame()
		ttDraft.Frame()
		savePNG2x(t, outDir, "draft_edit_"+tc.name+".png", ttDraft.Image())

		// 切换至第 2 节点抓取 60ms 微位移过渡中帧
		_ = ttDraft.Click(m.PlanDetailNextStep())
		ttDraft.Advance(60 * time.Millisecond)
		ttDraft.Frame()
		savePNG2x(t, outDir, "switch_midframe_"+tc.name+".png", ttDraft.Image())

		// 2. Running/Failed 节点执行档案态
		sidExec := "vis-exec-" + tc.name
		aExec := &state.App{CurrentID: sidExec}
		aExec.AgentRuntime.Workflow.EnsureInit()
		todoIn, _ := json.Marshal(map[string]any{"todos": []corewf.TodoItem{{ID: "s2", Content: "实现并发限流器与竞态测试", Status: corewf.TodoInProgress}}})
		aExec.Views = map[string]*state.SessionView{
			sidExec: {
				Messages: []*state.ChatMessage{{
					ToolCalls: []*state.ToolCallEntry{
						{Id: "tw", Name: "todo_write", Input: todoIn, Done: true},
						{Id: "t1", Name: "edit", Done: true, DurationMs: 520, DiffPath: "internal/api/limiter/bucket.go", Input: json.RawMessage(`{"path":"internal/api/limiter/bucket.go","lines":"42-68"}`), Result: "applied 1 hunk cleanly"},
						{Id: "t2", Name: "bash", Done: true, IsError: true, DurationMs: 2100, Input: json.RawMessage(`{"command":"go test -race ./internal/api/limiter/..."}`), Result: "FAIL TestTokenBucketBurst: expected 429 on 65th request, got 200"},
						{Id: "t3", Name: "invoke_subagent", Done: true, DurationMs: 4800, Input: json.RawMessage(`{"subagent_type":"audit","description":"核查并发锁边界与内存回收","task_id":"sub-7"}`), Result: "0 deadlocks found"},
					},
				}},
			},
		}
		aExec.AgentRuntime.Workflow.Plans.SyncExecutionPlan(sidExec, &corewf.UnifiedPlan{
			PlanID: "p-exec", SessionID: sidExec, Goal: "为公开 API 增加分布式限流保护", Phase: corewf.PhaseRunning,
			Steps: []corewf.PlanStep{
				{ID: "s1", Title: "梳理网关路由与限流配置项", State: corewf.TodoCompleted, DurationSec: 18},
				{
					ID: "s2", Title: "实现并发限流器与竞态测试", State: corewf.TodoFailed, AddedByAgent: true, DurationSec: 34,
					DetailMarkdown: "采用令牌桶 + Lua 原子扣减，高并发压测 0 竞态。",
					Files:          []string{"internal/api/limiter/middleware.go"},
					Error:          "TestTokenBucketBurst failed: burst cap off-by-one under 64 concurrent goroutines",
				},
			},
		})
		aExec.AgentRuntime.Workflow.Plans.SelectStep(sidExec, "s2")
		hostExec := &Host{OnOpenFile: func(string) {}, OnRetryStep: func(string) {}, OnSkipStep: func(string) {}, OnOpenSubagent: func(string) {}}
		refExec := statewf.PanelTabRef{ID: 20, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sidExec}}
		ttExec := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() {
				BuildPlanPane(aExec, hostExec, refExec)
			})
		}, 460, 880)
		ttExec.SetScale(2)
		ttExec.Frame()
		ttExec.Frame()
		savePNG2x(t, outDir, "exec_failed_"+tc.name+".png", ttExec.Image())
	}
}

func TestPlanDetailEnrichedOverviewActivitySummaryFilesAndOutlineSwitch(t *testing.T) {
	sid := "plan-enriched-015"
	a := &state.App{CurrentID: sid}
	a.AgentRuntime.Workflow.EnsureInit()
	fullGoal := "写完 10 万字历史玄幻《大雍守灯录》，共 20 章，每章约 5000 字并同步校验设定一致性"
	a.AgentRuntime.Workflow.Plans.SyncExecutionPlan(sid, &corewf.UnifiedPlan{
		PlanID: "plan-novel", SessionID: sid, Goal: fullGoal, Phase: corewf.PhaseRunning,
		Steps: []corewf.PlanStep{
			{ID: "s1", Title: "世界观设定与 20 章总大纲", State: corewf.TodoCompleted, DurationSec: 42},
			{ID: "s2", Title: "第 01 章 万灯熄夜", State: corewf.TodoCompleted, DurationSec: 33},
			{ID: "s3", Title: "第 02 章 灯后之人", State: corewf.TodoInProgress, DurationSec: 19},
			{ID: "s4", Title: "第 03 章 井中尸", State: corewf.TodoPending},
		},
	})
	a.AgentRuntime.Workflow.TodoCache[sid] = statewf.TodoCacheEntry{
		Timeline: statewf.TodoTimelineSnap{
			FullGoal:     fullGoal,
			TotalDoneSec: 75,
			StepMeta: map[string]statewf.TodoStepMeta{
				"s1": {
					DurationSec: 42,
					Summary:     "已完成世界观年代线、守灯司官制与 20 章完整章纲，写入 00-设定与大纲.md。",
					Files:       []string{"00-设定与大纲.md"},
					Substeps: []statewf.TodoSubstepMeta{
						{ID: "a1", Kind: "create", Target: "00-设定与大纲.md", FilePath: "00-设定与大纲.md", State: statewf.TodoSubstepDone, DurationSec: 14},
					},
				},
				"s3": {
					DurationSec: 19,
					Summary:     "正在推进第二章《灯后之人》老灯夫回忆与地窖线索交汇段落。",
					Files:       []string{"02-灯后之人.md"},
					Substeps: []statewf.TodoSubstepMeta{
						{ID: "a2", Kind: "read", Target: "00-设定与大纲.md", FilePath: "00-设定与大纲.md", State: statewf.TodoSubstepDone, DurationSec: 2},
						{ID: "a3", Kind: "create", Target: "02-灯后之人.md", FilePath: "02-灯后之人.md", State: statewf.TodoSubstepRunning},
					},
				},
			},
		},
	}
	a.AgentRuntime.Workflow.Plans.SelectStep(sid, "s3")
	ref := statewf.PanelTabRef{ID: 91, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)

	var openedFile string
	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildPlanPane(a, &Host{OnOpenFile: func(fp string) { openedFile = fp }}, ref)
		})
	}, 460, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	for _, want := range []string{fullGoal, "已完成 2 / 4 步", "执行摘要", "正在推进第二章《灯后之人》", "执行记录", "02-灯后之人.md", "全部步骤", "世界观设定与 20 章总大纲"} {
		if !tt.HasText(want) {
			t.Fatalf("充实右侧计划面板缺少预期细节 %q，画面=%q", want, tt.Texts())
		}
	}

	// 点击执行记录里的文件应直接触发 OnOpenFile。
	if err := tt.Click("02-灯后之人.md"); err != nil {
		t.Fatalf("点击产出文件预览失败: %v", err)
	}
	if openedFile != "02-灯后之人.md" {
		t.Fatalf("点击产出文件应回调 OnOpenFile(\"02-灯后之人.md\")，got=%q", openedFile)
	}

	// 点击底部「全部步骤」大纲的第 1 步，应立即切换上方详情聚焦到 s1。
	if err := tt.Click("世界观设定与 20 章总大纲"); err != nil {
		t.Fatalf("点击大纲步骤 1 失败: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if got := a.AgentRuntime.Workflow.Plans.Get(sid).SelectedStepID; got != "s1" {
		t.Fatalf("点击大纲后应切换选中步骤至 s1，got=%q", got)
	}
	if !tt.HasText("已完成世界观年代线、守灯司官制与 20 章完整章纲") || !tt.HasText("00-设定与大纲.md") {
		t.Fatalf("切换至步骤 1 后应展示其交付摘要与产出文件，画面=%q", tt.Texts())
	}
	assertNoReactiveIssues(t, tt)
}

func TestPlanExecActivitySubstepOpensTaskAndFallsBackToSubagent(t *testing.T) {
	sid := "plan-task-open-1c"
	setupApp := func() (*state.App, statewf.PanelTabRef) {
		a := &state.App{CurrentID: sid}
		a.AgentRuntime.Workflow.EnsureInit()
		a.AgentRuntime.Workflow.Plans.SyncExecutionPlan(sid, &corewf.UnifiedPlan{
			PlanID:    "plan-task-1c",
			SessionID: sid,
			Goal:      "验证执行档案子任务活动条目的通用定位回调",
			Phase:     corewf.PhaseRunning,
			Steps: []corewf.PlanStep{
				{ID: "s1", Title: "并行审计与单测校验", State: corewf.TodoInProgress, DurationSec: 12},
			},
		})
		a.AgentRuntime.Workflow.TodoCache[sid] = statewf.TodoCacheEntry{
			Timeline: statewf.TodoTimelineSnap{
				StepMeta: map[string]statewf.TodoStepMeta{
					"s1": {
						Substeps: []statewf.TodoSubstepMeta{
							{ID: "tc-sub-42", Kind: "agent", Target: "@audit · 审计锁边界", State: statewf.TodoSubstepRunning, DurationSec: 6},
							{ID: "", Kind: "agent", Target: "task-target-only", State: statewf.TodoSubstepDone},
						},
					},
				},
			},
		}
		a.AgentRuntime.Workflow.Plans.SelectStep(sid, "s1")
		ref := statewf.PanelTabRef{ID: 92, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
		return a, ref
	}

	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	m := locales.In("")

	// 1. 优先触发 Host.OnOpenTask(sid, target)，不触发旧 OnOpenSubagent。
	t.Run("prefers_on_open_task", func(t *testing.T) {
		a, ref := setupApp()
		var gotSID, gotTask, fallbackID string
		host := &Host{
			OnOpenTask: func(sessionID, taskID string) {
				gotSID, gotTask = sessionID, taskID
			},
			OnOpenSubagent: func(id string) {
				fallbackID = id
			},
		}
		tt := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() { BuildPlanPane(a, host, ref) })
		}, 460, 760)
		defer tt.Close()
		tt.Frame()
		tt.Frame()

		if err := tt.Click(m.TodoSubstepAgent("@audit · 审计锁边界")); err != nil {
			t.Fatalf("点击子任务活动条目失败: %v, texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if gotSID != sid || gotTask != "tc-sub-42" || fallbackID != "" {
			t.Fatalf("应优先回调 OnOpenTask(%q, %q) 且不走旧回调，got=(%q,%q) fallback=%q", sid, "tc-sub-42", gotSID, gotTask, fallbackID)
		}

		// ID 为空时回落使用 Target。
		if err := tt.Click(m.TodoSubstepAgent("task-target-only")); err != nil {
			t.Fatalf("点击仅带 Target 的子任务条目失败: %v", err)
		}
		tt.Frame()
		if gotSID != sid || gotTask != "task-target-only" {
			t.Fatalf("ID 为空时应使用 Target 回调 OnOpenTask，got=(%q,%q)", gotSID, gotTask)
		}
		assertNoReactiveIssues(t, tt)
	})

	// 2. OnOpenTask 为空时平滑回落至兼容字段 OnOpenSubagent(target)。
	t.Run("falls_back_to_on_open_subagent", func(t *testing.T) {
		a, ref := setupApp()
		var fallbackID string
		host := &Host{
			OnOpenSubagent: func(id string) { fallbackID = id },
		}
		tt := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() { BuildPlanPane(a, host, ref) })
		}, 460, 760)
		defer tt.Close()
		tt.Frame()
		tt.Frame()

		if err := tt.Click(m.TodoSubstepAgent("@audit · 审计锁边界")); err != nil {
			t.Fatalf("回落模式下点击子任务活动条目失败: %v, texts=%q", err, tt.Texts())
		}
		tt.Frame()
		if fallbackID != "tc-sub-42" {
			t.Fatalf("OnOpenTask 为空时应回落调用 OnOpenSubagent(\"tc-sub-42\")，got=%q", fallbackID)
		}
		assertNoReactiveIssues(t, tt)
	})

	// 3. 两个回调均为空时优雅降级为非可点击静态行，零 panic。
	t.Run("graceful_degrade_when_nil", func(t *testing.T) {
		a, ref := setupApp()
		tt := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() { BuildPlanPane(a, &Host{}, ref) })
		}, 460, 760)
		defer tt.Close()
		tt.Frame()
		tt.Frame()
		if !tt.HasText(m.TodoSubstepAgent("@audit · 审计锁边界")) {
			t.Fatalf("回调为空时仍应渲染子任务活动文本，texts=%q", tt.Texts())
		}
		assertNoReactiveIssues(t, tt)
	})
}

func TestPlanExecFallbackLastStepDurationAndDedupSubsteps(t *testing.T) {
	sid := "sess-dur-fallback"
	t0 := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	d1, _ := json.Marshal(corewf.TodoDetails{Todos: []corewf.TodoItem{
		{ID: "s1", Content: "步一", Status: corewf.TodoInProgress},
		{ID: "s2", Content: "步二", Status: corewf.TodoPending},
	}})
	d2, _ := json.Marshal(corewf.TodoDetails{Todos: []corewf.TodoItem{
		{ID: "s1", Content: "步一", Status: corewf.TodoCompleted},
		{ID: "s2", Content: "步二", Status: corewf.TodoCompleted},
	}})
	a := &state.App{
		CurrentID: sid,
		Views: map[string]*state.SessionView{
			sid: {
				Id: sid,
				Messages: []*state.ChatMessage{{
					Id: 1,
					ToolCalls: []*state.ToolCallEntry{
						{Id: "tw1", Name: "todo_write", Done: true, Details: d1, FinishedAt: t0},
						{Id: "tw2", Name: "todo_write", Done: true, Details: d2, FinishedAt: t0.Add(3600 * time.Millisecond)},
					},
				}},
			},
		},
	}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.Plans.SyncTodos(sid, "回填耗时验证", []corewf.TodoItem{
		{ID: "s1", Content: "步一", Status: corewf.TodoCompleted},
		{ID: "s2", Content: "步二", Status: corewf.TodoCompleted},
	})
	a.AgentRuntime.Workflow.Plans.SelectStep(sid, "s2")
	// 模拟过期 TodoCache（仅有 s1 的 2s，缺失 s2 的耗时，且 s2 有两条同名编辑记录）。
	a.AgentRuntime.Workflow.TodoCache[sid] = statewf.TodoCacheEntry{
		Timeline: statewf.TodoTimelineSnap{
			StepMeta: map[string]statewf.TodoStepMeta{
				"s1": {DurationSec: 2},
				"s2": {
					DurationSec: 0,
					Substeps: []statewf.TodoSubstepMeta{
						{ID: "e1", Kind: "edit", Target: "App.tsx", FilePath: "App.tsx", State: statewf.TodoSubstepDone},
						{ID: "e2", Kind: "edit", Target: "App.tsx", FilePath: "App.tsx", State: statewf.TodoSubstepDone, DurationSec: 2},
					},
				},
			},
		},
	}
	v := newView(a, &Host{})
	sn := v.readExecStepSnap(sid, "s2", func() uint64 { return 0 })
	if sn.step.DurationSec != 4 || sn.totalDoneSec != 6 {
		t.Fatalf("应从消息流回填最后一步 4s 并计入总耗时 6s，got step=%d total=%d", sn.step.DurationSec, sn.totalDoneSec)
	}
	ref := statewf.PanelTabRef{ID: 95, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.5)
	tt := ui.NewTester(func() {
		theme.With(p, func() { BuildPlanPane(a, &Host{}, ref) })
	}, 460, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("#1") || !tt.HasText("#2 · 2s") {
		t.Fatalf("同名执行记录应带序号区分，画面=%q", tt.Texts())
	}
	assertNoReactiveIssues(t, tt)
}
