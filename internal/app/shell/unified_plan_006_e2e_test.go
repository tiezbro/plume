// unified_plan_006_e2e_test.go 端到端与逐帧回归验证统一计划全链路、#018 默认收起与 #010 极简减法约束：
// 1. 计划模式草案严格落在对话流上下文正下方（正文之下、底部操作栏与主输入框之上），绝不压盖底部输入框且绝不自动弹出右侧计划栏；
// 2. Draft 原地改名/加步/删步/调序 → Keep planning 回传结构化 diff 进入 PhaseReviewing → 二次 submit_plan 合并保留用户编辑并标 Suggested=true；
// 3. 点击「批准执行」同实例原地进入 PhaseRunning（Draft 底栏平滑退场、执行态零底栏、点击步骤仅原地展开/收起子项不弹右侧栏）；
// 4. 普通自动模式 todo_write 跳过 Draft 直接进入 PhaseRunning（默认收起）并在全部完结 PhaseDone 后平滑退场消失、零总报告、dockH 归位；
// 5. 普通审批卡浮于输入框上方 0 回归，且与 #016 ItemAgentStatus 同屏共存、层次清晰零重叠。
package shell

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	collabsubagents "plume/internal/app/shell/builtin/collab/subagents"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	subagentsdomain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
)

type spy006AgentStatusPlugin struct {
	enabled bool
	snap    *agentstatus.Snapshot
}

func (p *spy006AgentStatusPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: "plume.test-006-status", Version: "1.0.0", Category: stateplugins.CategoryCollaboration, DefaultEnabled: true}
}
func (p *spy006AgentStatusPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *spy006AgentStatusPlugin) Deactivate(context.Context) error        { return nil }
func (p *spy006AgentStatusPlugin) HasTranscriptStatus(sid string, isChild bool) bool {
	return p.enabled && !isChild && sid != ""
}
func (p *spy006AgentStatusPlugin) BuildTranscriptStatus(_ locales.Messages, req stateplugins.TranscriptStatusReq) {
	if !p.enabled || p.snap == nil {
		return
	}
	agentstatus.StatusIsland(agentstatus.Options{
		Key:      "spy-006-status-" + req.SessionID,
		Snapshot: func() agentstatus.Snapshot { return *p.snap },
	})
}

func TestUnifiedPlan006FullLifecycleMorphKeepPlanningReportAndDualPane(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.tester.Resize(1280, 860)

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.Title = "需求 006 全链路回归"
	h.app.Sessions = []session.Summary{sess}

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请帮我规划并实现统一计划模式", Done: true},
			{Id: 2, Seq: 1, Text: "已完成代码调研，下面给出分步实施草案。", Done: true},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.Panels.PanelOpen = false
	h.app.AgentRuntime.Workflow.EnsureInit()

	// 1. submit_plan 经 BuildHumanRequester 到达：计划草案必须落在对话流上下文正下方（正文下、底部操作栏与输入框上），绝不压盖输入框。
	draftPlan := &workflow.UnifiedPlan{
		PlanID: "plan-006-e2e",
		Title:  "统一计划全链路落地",
		Goal:   "打通 Draft 编辑、AI Review、原地执行与完成报告",
		Phase:  workflow.PhaseDraft,
		Steps: []workflow.PlanStep{
			{ID: "s1", Title: "定义核心数据模型", DetailMarkdown: "建立 UnifiedPlan 与 Diff 协议", Files: []string{"internal/core/agent/workflow/unified_plan.go"}, State: workflow.TodoPending},
			{ID: "s2", Title: "实现中栏原地变形卡片", DetailMarkdown: "接通 Draft 到 Running 零重建变形", State: workflow.TodoPending},
			{ID: "s3", Title: "联调双栏节点详情面板", State: workflow.TodoPending},
		},
	}
	payloadRaw, _ := json.Marshal(statewf.PlanPayload{
		Title: draftPlan.Title,
		Plan:  draftPlan.RenderMarkdown(),
		File:  "/tmp/plan-006.md",
		Draft: draftPlan,
	})
	requester := turnhost.BuildHumanRequester(&h.app.App, &h.app.turnHost, sess.ID)
	reqCtx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	respCh1 := make(chan workflow.HumanResponse, 1)
	go func() {
		resp, _ := requester(reqCtx1, workflow.HumanRequest{
			ID: "plan-req-r1", SessionID: sess.ID, Kind: workflow.HumanKindPlan,
			Title: draftPlan.Title, Payload: payloadRaw,
		})
		respCh1 <- resp
	}()
	h.applyUntil("首轮 submit_plan 已载入 UnifiedPlanManager Draft", func() bool {
		st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID)
		return st != nil && st.Plan != nil && st.Plan.Phase == workflow.PhaseDraft
	})
	// #010-D：计划草案到达时绝不自动弹出右侧计划侧边栏！
	if h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) != nil {
		t.Fatalf("submit_plan 草案到达时绝不应自动弹出右侧计划侧边栏：open=%v tab=%+v",
			h.app.Panels.PanelOpen, h.app.FindPanelTabByKind(state.PanelPlan))
	}
	h.app.Signals.Notify()
	h.settle()

	cp := h.app.ActivePane()
	if got := cp.EnsureApprovalFloatH().Peek(); got != 0 {
		t.Fatalf("计划草案严禁占输入框上方浮层高度，got ApprovalFloatH=%.1f", got)
	}
	replyRect, ok := h.tester.Find("已完成代码调研，下面给出分步实施草案。")
	if !ok {
		t.Fatalf("未找到回复正文，texts=%q", h.tester.Texts())
	}
	approveRect, ok := h.tester.AccessByRole(ui.RoleButton, "批准执行")
	if !ok {
		t.Fatalf("Draft 态计划草案应默认展开并展示「批准执行」，texts=%q", h.tester.Texts())
	}
	likeAcc, ok := h.tester.AccessByRole(ui.RoleButton, "赞同这条回答")
	if !ok {
		t.Fatalf("回复底部操作栏应保留，texts=%q", h.tester.Texts())
	}
	compRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatalf("未找到底部主输入框")
	}
	if approveRect.Bounds.Y <= replyRect.Y {
		t.Fatalf("计划草案应位于正文下方：reply=%+v approve=%+v", replyRect, approveRect.Bounds)
	}
	if approveRect.Bounds.Y <= likeAcc.Bounds.Y+likeAcc.Bounds.H-2 {
		t.Fatalf("计划草案应位于底部操作栏之下、悬浮输入框之上（#021/#008）：footerLike=%+v approve=%+v", likeAcc.Bounds, approveRect.Bounds)
	}
	if approveRect.Bounds.Y+approveRect.Bounds.H > compRect.Y {
		t.Fatalf("计划草案绝不得压盖底部输入框：approve=%+v composer=%+v", approveRect.Bounds, compRect)
	}

	// 2. Draft 原地改名/加步/删步/调序 → 点击「继续规划」进入 PhaseReviewing 回传结构化 diff → 二次 submit_plan 合并保留用户编辑并标 Suggested=true。
	plans := h.app.AgentRuntime.Workflow.Plans
	plans.RenameStep(sess.ID, "s1", "定义统一计划与 Diff 协议")
	plans.AddStep(sess.ID, "补充端到端回归门禁")
	plans.DeleteStep(sess.ID, "s3")
	plans.ReorderStep(sess.ID, 1, 0)
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("定义统一计划与 Diff 协议") || !h.tester.HasText("补充端到端回归门禁") || h.tester.HasText("联调双栏节点详情面板") {
		t.Fatalf("Draft 原地编辑（改名/加步/删步）应实时反映在对话流卡片内，texts=%q", h.tester.Texts())
	}

	// #013 Q2：Draft 态点击步骤标题原地编辑改名绝不自动弹右侧计划栏，按需点击顶栏「详情」可打开右侧栏。
	if err := h.tester.Click("定义统一计划与 Diff 协议"); err != nil {
		t.Fatalf("Draft 态点击步骤标题原地编辑失败: %v", err)
	}
	h.settle()
	if h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) != nil {
		t.Fatal("Draft 态点击计划步骤原地改名绝不应自动打开右侧「计划」面板")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	if err := h.tester.Click("继续规划"); err != nil {
		t.Fatalf("点击「继续规划」失败: %v", err)
	}
	h.settle()
	var keepReply statewf.PlanReply
	select {
	case resp := <-respCh1:
		if err := json.Unmarshal(resp.Payload, &keepReply); err != nil {
			t.Fatalf("解析 KeepPlanning PlanReply 失败: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 KeepPlanning 响应超时")
	}
	if keepReply.Accept || keepReply.Action != workflow.PlanDecisionKeepPlanning || keepReply.RevisionDiff == nil ||
		len(keepReply.RevisionDiff.AddedSteps) == 0 || len(keepReply.RevisionDiff.RemovedSteps) == 0 || len(keepReply.RevisionDiff.RenamedSteps) == 0 || !keepReply.RevisionDiff.Reordered {
		t.Fatalf("KeepPlanning 应回传 Accept=false、Action=keep_planning 与完整结构化 RevisionDiff(加/删/改/调序)，got=%+v", keepReply)
	}
	if st := plans.Get(sess.ID); st == nil || st.Plan.Phase != workflow.PhaseReviewing {
		t.Fatalf("点击继续规划后应切入 PhaseReviewing，got=%+v", st)
	}

	// 模拟 AI Review 二次调用 submit_plan：保留用户修订步骤，并新增一条建议步骤标 Suggested=true。
	reviewDraft := plans.Get(sess.ID).Plan.Clone()
	reviewDraft.Phase = workflow.PhaseDraft
	reviewDraft.Steps = append(reviewDraft.Steps, workflow.PlanStep{
		ID: "ai-sug-1", Title: "补充无障碍键盘导航校验", Suggested: true, State: workflow.TodoPending,
	})
	payloadRaw2, _ := json.Marshal(statewf.PlanPayload{
		Title: reviewDraft.Title, Plan: reviewDraft.RenderMarkdown(), Draft: reviewDraft,
	})
	reqCtx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	respCh2 := make(chan workflow.HumanResponse, 1)
	go func() {
		resp, _ := requester(reqCtx2, workflow.HumanRequest{
			ID: "plan-req-r2", SessionID: sess.ID, Kind: workflow.HumanKindPlan,
			Title: reviewDraft.Title, Payload: payloadRaw2,
		})
		respCh2 <- resp
	}()
	h.applyUntil("AI Review 二次 submit_plan 合并回 Draft", func() bool {
		st := plans.Get(sess.ID)
		return st != nil && st.Plan != nil && st.Plan.Phase == workflow.PhaseDraft && st.RequestID == "plan-req-r2"
	})
	if h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) != nil {
		t.Fatal("AI Review 二次 submit_plan 到达时绝不应自动弹出右侧计划侧边栏")
	}
	h.app.Signals.Notify()
	h.tester.Frame()
	if !h.tester.Animating() {
		t.Fatalf("AI Review 新建议步骤到达时应激活流现与浅光洗入动效")
	}
	h.tester.Advance(1200 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("定义统一计划与 Diff 协议") || !h.tester.HasText("补充无障碍键盘导航校验") || !h.tester.HasText("AI 建议") {
		t.Fatalf("AI Review 合并后应保留用户修改并标出「AI 建议」步骤，texts=%q", h.tester.Texts())
	}

	// 3. 点击「批准执行」：同实例原地无缝变形进入 PhaseRunning（卡片 X 坐标零漂移、Draft 按钮平滑切换为执行态）。
	headDraft, ok := h.tester.Find("统一计划全链路落地")
	if !ok {
		headDraft, ok = h.tester.Find("打通 Draft 编辑、AI Review、原地执行与完成报告")
	}
	if !ok {
		t.Fatalf("未找到 Draft 计划顶栏，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("批准执行"); err != nil {
		t.Fatalf("点击「批准执行」失败: %v", err)
	}
	h.tester.Frame()
	if !h.tester.Animating() {
		t.Fatalf("点击「批准执行」后同实例原地变形应播放平滑过渡动画")
	}
	h.tester.Advance(260 * time.Millisecond)
	h.tester.Frame()

	select {
	case resp := <-respCh2:
		var pr statewf.PlanReply
		_ = json.Unmarshal(resp.Payload, &pr)
		if !pr.Accept || pr.Action != workflow.PlanDecisionApprove {
			t.Fatalf("批准执行应回传 Accept=true & Action=approve，got=%+v", pr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待批准执行响应超时")
	}
	if st := plans.Get(sess.ID); st == nil || st.Plan.Phase != workflow.PhaseRunning {
		t.Fatalf("批准后计划应原地切入 PhaseRunning，got=%+v", st)
	}
	headRunning, ok := h.tester.Find("打通 Draft 编辑、AI Review、原地执行与完成报告")
	if !ok {
		t.Fatalf("进入 PhaseRunning 后应展示计划卡片，texts=%q", h.tester.Texts())
	}
	// 宽屏下（stageW >= 1000）执行态计划卡落位至右上角独立栏，窄屏则留在输入框正上方。
	if h.app.MainWindow().EnvCard.RightPlanDocked {
		if headRunning.X <= headDraft.X+100 {
			t.Fatalf("宽屏执行态计划卡应停靠在右上角独立栏：draft=%+v running=%+v", headDraft, headRunning)
		}
	} else if math.Abs(float64(headRunning.X-headDraft.X)) > 1.5 {
		t.Fatalf("窄屏原地变形后计划卡片水平坐标应零瞬移：draft=%+v running=%+v", headDraft, headRunning)
	}
	if h.tester.HasText("批准执行") || h.tester.HasText("添加步骤") || h.tester.HasText("正在执行第") || h.tester.HasText("暂停") {
		t.Fatalf("进入 PhaseRunning 后 Draft 操作栏与执行态底栏均不应存在，texts=%q", h.tester.Texts())
	}
	if h.app.Panels.PanelOpen {
		t.Fatal("批准进入 PhaseRunning 后绝不应自动弹出右侧计划侧边栏")
	}
	wideDockedBeforeDone := h.app.MainWindow().EnvCard.RightPlanDocked
	baseDockHBeforeDone := cp.EnsureComposerDockH().Peek()

	// 4. 推进全部步骤完成进入 PhaseDone：计划卡片平滑退场消失、绝不渲染总报告/验证结论/查看完整报告，dockH 精准归回纯输入框高度！
	curSteps := plans.Get(sess.ID).Plan.Steps
	doneTodos := make([]workflow.TodoItem, len(curSteps))
	for i, sp := range curSteps {
		doneTodos[i] = workflow.TodoItem{ID: sp.ID, Content: sp.Title, Status: workflow.TodoCompleted, DurationSec: 12}
	}
	doneDetails, _ := json.Marshal(workflow.TodoDetails{
		Goal:  draftPlan.Goal,
		Todos: doneTodos,
	})
	plans.SyncFromToolDone(sess.ID, draftPlan.Goal, "todo_write", doneDetails, nil)
	h.app.Signals.Notify()
	h.tester.Advance(320 * time.Millisecond)
	h.settle()

	for _, banned := range []string{
		"全部 4 步均已落地并通过门禁验证。",
		"查看完整报告",
		"展开要点",
		"验证结论",
		"go test -race 全绿",
		"打通 Draft 编辑、AI Review、原地执行与完成报告",
	} {
		if h.tester.HasText(banned) {
			t.Fatalf("PhaseDone 后计划卡片与总报告必须彻底消失，不应残留 %q，texts=%q", banned, h.tester.Texts())
		}
	}
	if h.app.Panels.PanelOpen {
		t.Fatal("PhaseDone 后绝不应自动打开右侧计划面板")
	}
	if h.app.MainWindow().EnvCard.RightPlanDocked {
		t.Fatal("PhaseDone 退场后右侧独立栏 RightPlanDocked 应归为 false")
	}
	if !wideDockedBeforeDone {
		if doneDockH := cp.EnsureComposerDockH().Peek(); baseDockHBeforeDone > 0 && doneDockH >= baseDockHBeforeDone-20 {
			t.Fatalf("PhaseDone 退场后底部 dockH 应显著回落（移除停靠计划卡高度），before=%.1f after=%.1f", baseDockHBeforeDone, doneDockH)
		}
	}

	// 5. #016 ItemAgentStatus 同屏共存验证：计划完成消失后子智能体状态胶囊仍正常清晰渲染。
	spyStatus := &spy006AgentStatusPlugin{
		enabled: true,
		snap: &agentstatus.Snapshot{
			State: agentstatus.StateWorking, Headline: "2 个子智能体运行中", Activity: "并行回归测试",
			HeaderSummary: "2 个子智能体", Elapsed: "12s", Progress: 0.5,
			Items: []agentstatus.AgentItem{{ID: "sa-1", Title: "核验双栏联动", Role: "verify", Avatar: display.Avatar{Color: "blue"}, MascotState: mascot.StateWriting, State: agentstatus.StateWorking}},
		},
	}
	if h.app.RT.Ext.Plugins == nil {
		h.app.RT.Ext.Plugins = stateplugins.NewRegistry()
	}
	if err := h.app.RT.Ext.Plugins.Register(spyStatus); err != nil {
		t.Fatalf("注册 spy006AgentStatusPlugin 失败: %v", err)
	}
	if err := h.app.RT.Ext.Plugins.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatalf("激活 spy006AgentStatusPlugin 失败: %v", err)
	}
	h.app.Signals.Notify(kit.DomainPlugins, kit.DomainChat, kit.DomainPanel)
	h.settle()

	if _, ok := h.tester.AccessByRole(ui.RoleRegion, "Agent status"); !ok {
		t.Fatalf("计划完成消失后 #016 ItemAgentStatus 应正常渲染，texts=%q", h.tester.Texts())
	}
}

func TestAutoModeTodoWriteSkipsDraftAndDefaultsCollapsed006And018(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.tester.Resize(1200, 820)

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	view := &state.SessionView{
		Id:     sess.ID,
		Cancel: func() {},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "自动执行重构任务", Done: true},
			{Id: 2, Seq: 1, Text: "开始自动按计划推进。", Done: false},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.AgentRuntime.Workflow.EnsureInit()

	// 普通自动模式 todo_write 直接跳过 Draft 进入 PhaseRunning，且默认收起（#018-3）。
	todoRaw, _ := json.Marshal(workflow.TodoDetails{
		Goal: "自动重构数据库连接池",
		Todos: []workflow.TodoItem{
			{ID: "a1", Content: "梳理连接池配置", Status: workflow.TodoCompleted, DurationSec: 6},
			{ID: "a2", Content: "引入连接健康检查", Status: workflow.TodoInProgress},
			{ID: "a3", Content: "运行并发压测", Status: workflow.TodoPending},
		},
	})
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "自动重构数据库连接池", "todo_write", todoRaw, nil)
	h.app.Signals.Notify()
	h.settle()

	st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID)
	if st == nil || st.Plan == nil || st.Plan.Phase != workflow.PhaseRunning {
		t.Fatalf("自动模式 todo_write 应跳过 Draft 直接进入 PhaseRunning，got=%+v", st)
	}
	// #013 Q2：自动运行态无折叠直呈步骤列表且绝不自动弹右侧计划栏；用户主动点击执行中步骤后精准打开右侧 panel/plan。
	if !h.tester.HasText("自动重构数据库连接池") || !h.tester.HasText("1/3") || !h.tester.HasText("引入连接健康检查") || h.tester.HasText("批准执行") {
		t.Fatalf("自动运行态计划卡应无折叠直呈步骤且无 Draft 批准按钮，画面=%q", h.tester.Texts())
	}
	if h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) != nil {
		t.Fatalf("自动模式计划卡首次出现绝不应自动弹出右侧计划栏：open=%v tab=%+v",
			h.app.Panels.PanelOpen, h.app.FindPanelTabByKind(state.PanelPlan))
	}
	if err := h.tester.Click("引入连接健康检查"); err != nil {
		t.Fatalf("点击自动模式计划步骤失败: %v", err)
	}
	h.tester.Advance(120 * time.Millisecond)
	h.tester.Frame()
	if !h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) == nil {
		t.Fatalf("用户主动点击运行中计划步骤应打开右侧计划详情面板：open=%v tab=%+v",
			h.app.Panels.PanelOpen, h.app.FindPanelTabByKind(state.PanelPlan))
	}
	if cur := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID); cur == nil || cur.SelectedStepID != "a2" {
		t.Fatalf("点击步骤后应高亮选中 a2，got=%+v", cur)
	}

	// 普通 bash 审批卡依然可以正常弹出在输入框上方且不破坏对话流计划卡。
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req:       agent.ApprovalRequest{ID: "bash-auto-1", SessionID: sess.ID, ToolName: "bash", Title: "允许执行 go test"},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}}
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("允许执行 go test") || !h.tester.HasText("自动重构数据库连接池") {
		t.Fatalf("普通工具审批浮卡与对话流计划卡应互不干扰，画面=%q", h.tester.Texts())
	}
}

func TestUnifiedPlanDualPaneHostWiring006(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.tester.Resize(1280, 820)

	tmpDir := t.TempDir()
	relFile := filepath.Join("pkg", "demo.go")
	absFile := filepath.Join(tmpDir, relFile)
	if err := os.MkdirAll(filepath.Dir(absFile), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(absFile, []byte("package pkg\n"), 0o600); err != nil {
		t.Fatalf("write demo file: %v", err)
	}

	sess, err := h.app.RT.Data.Store.CreateWithOptions(context.Background(), session.CreateOptions{CWD: tmpDir})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{Id: sess.ID}
	h.app.CurrentID = sess.ID
	h.app.AgentRuntime.Workflow.EnsureInit()

	// 1. 核验 panel/plan.Host 全部 6 个联动回调已由 shell 壳层装配非空。
	ph := h.app.panels.plan
	if ph.OnOpenFile == nil || ph.OnRetryStep == nil || ph.OnSkipStep == nil ||
		ph.OnKeepPlanning == nil || ph.OnApprovePlan == nil || ph.OnOpenSubagent == nil {
		t.Fatalf("panel/plan.Host 6 项联动回调须全部非空: %+v", ph)
	}

	// 2. 核验 Draft 态点击步骤标题原地编辑不自动弹右侧栏，而用户主动点击顶栏「详情」精准打开右侧计划面板（#013 Q2）。
	reqID := "plan-dual-1"
	draft := &workflow.UnifiedPlan{
		PlanID: "plan-dual", Title: "双栏联动核验计划", Goal: "双栏联动核验计划", Phase: workflow.PhaseDraft,
		Steps: []workflow.PlanStep{
			{ID: "s1", Title: "核验右侧编辑", DetailMarkdown: "详细方案", Files: []string{relFile}, State: workflow.TodoPending},
			{ID: "s2", Title: "核验执行档案", State: workflow.TodoPending},
		},
	}
	payload := &statewf.PlanPayload{Title: draft.Title, Plan: draft.RenderMarkdown(), File: "/tmp/orig-plan.md", Draft: draft}
	h.app.Views[sess.ID].Messages = []*state.ChatMessage{
		{Id: 1, Seq: 0, Mine: true, Text: "核验双栏计划面板联动", Done: true},
		{Id: 2, Seq: 1, Text: "已生成草案。", Done: true},
	}
	h.app.AgentRuntime.Workflow.Plans.LoadDraftFromPayload(sess.ID, reqID, "Claude", "anthropic", payload)
	h.app.Panels.PanelOpen = false
	h.app.Signals.Notify(kit.DomainChat, kit.DomainPanel)
	h.settle()
	if err := h.tester.Click("核验执行档案"); err != nil {
		t.Fatalf("点击计划草案步骤标题失败: %v (texts=%q)", err, h.tester.Texts())
	}
	h.settle()
	if h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) != nil {
		t.Fatalf("Draft 态点击步骤标题原地编辑绝不应自动弹出右侧计划侧边栏：open=%v tab=%+v",
			h.app.Panels.PanelOpen, h.app.FindPanelTabByKind(state.PanelPlan))
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if err := h.tester.Click("详情"); err != nil {
		t.Fatalf("点击计划卡顶栏详情按钮失败: %v (texts=%q)", err, h.tester.Texts())
	}
	h.settle()
	if !h.app.Panels.PanelOpen || h.app.FindPanelTabByKind(state.PanelPlan) == nil {
		t.Fatal("主动点击顶栏详情按钮应打开右侧计划面板")
	}
	h.app.openPlanPanel(sess.ID, reqID, payload.Title, "/tmp/orig-plan.md", "# 原始方案")
	if firstTab := h.app.FindPanelTabByKind(state.PanelPlan); firstTab == nil || firstTab.Plan == nil {
		t.Fatal("显式调用 openPlanPanel 应能打开计划面板")
	}

	// 3. 验证 OnKeepPlanning 与 OnApprovePlan 完整送达等待中的 submit_plan。
	keepCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindPlan, PlanPayload: payload,
		Req:         agent.ApprovalRequest{ID: reqID, SessionID: sess.ID, ToolName: "submit_plan"},
		HumanRespCh: keepCh,
		ExpiresAt:   time.Now().Add(5 * time.Minute),
	}}
	h.app.AgentRuntime.Workflow.Plans.UpdateStepComments(sess.ID, "s1", []string{"请补充边界用例"})
	ph.OnKeepPlanning()
	select {
	case resp := <-keepCh:
		var reply statewf.PlanReply
		if err := json.Unmarshal(resp.Payload, &reply); err != nil || reply.Action != workflow.PlanDecisionKeepPlanning {
			t.Fatalf("OnKeepPlanning 应回传 keep_planning 决策: err=%v reply=%+v", err, reply)
		}
	case <-time.After(time.Second):
		t.Fatal("等待 OnKeepPlanning 回传超时")
	}
	if st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID); st == nil || st.Plan.Phase != workflow.PhaseReviewing {
		t.Fatalf("OnKeepPlanning 后计划应切入 PhaseReviewing，got=%+v", st)
	}

	reqID2 := "plan-dual-2"
	h.app.AgentRuntime.Workflow.Plans.LoadDraftFromPayload(sess.ID, reqID2, "Claude", "anthropic", payload)
	approveCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindPlan, PlanPayload: payload,
		Req:         agent.ApprovalRequest{ID: reqID2, SessionID: sess.ID, ToolName: "submit_plan"},
		HumanRespCh: approveCh,
		ExpiresAt:   time.Now().Add(5 * time.Minute),
	}}
	ph.OnApprovePlan()
	select {
	case resp := <-approveCh:
		var reply statewf.PlanReply
		if err := json.Unmarshal(resp.Payload, &reply); err != nil || !reply.Accept || reply.Action != workflow.PlanDecisionApprove {
			t.Fatalf("OnApprovePlan 应回传 approve 决策: err=%v reply=%+v", err, reply)
		}
	case <-time.After(time.Second):
		t.Fatal("等待 OnApprovePlan 回传超时")
	}
	if st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID); st == nil || st.Plan.Phase != workflow.PhaseRunning {
		t.Fatalf("OnApprovePlan 后计划应原地切入 PhaseRunning，got=%+v", st)
	}

	// 4. 验证 OnRetryStep / OnSkipStep 与中栏同语义更新步骤状态并生成续跑提示词。
	h.app.AgentRuntime.Workflow.Plans.UpdateStepState(sess.ID, "s2", workflow.TodoFailed, "boom")
	var captured []string
	turnhost.TriggerPlanStepAction(&h.app.App, sess.ID, "s2", false, func(_, p string) { captured = append(captured, p) })
	if sp := h.app.AgentRuntime.Workflow.Plans.ActivePlan(sess.ID).Steps[1]; sp.State != workflow.TodoInProgress {
		t.Fatalf("Retry 后步骤 s2 应置为 in_progress，got=%s", sp.State)
	}
	turnhost.TriggerPlanStepAction(&h.app.App, sess.ID, "s2", true, func(_, p string) { captured = append(captured, p) })
	if sp := h.app.AgentRuntime.Workflow.Plans.ActivePlan(sess.ID).Steps[1]; sp.State != workflow.TodoSkipped {
		t.Fatalf("Skip 后步骤 s2 应置为 skipped，got=%s", sp.State)
	}
	if len(captured) != 2 || !strings.Contains(captured[0], "重试") || !strings.Contains(captured[1], "s2") {
		t.Fatalf("Retry/Skip 合成提示词异常: %q", captured)
	}

	// 5. 验证 OnOpenFile 自动解析会话相对路径并打开预览面板。
	ph.OnOpenFile(relFile)
	prevTab := h.app.ActivePanelTab()
	if prevTab == nil || prevTab.Kind != state.PanelPreview || prevTab.Preview == nil || filepath.Clean(prevTab.Preview.Path) != filepath.Clean(absFile) {
		t.Fatalf("OnOpenFile 应基于会话 CWD 打开预览标签页：tab=%+v", prevTab)
	}

	// 6. 验证 OnOpenSubagent 支持按 ToolCallID 反查并精准聚焦子 Agent 面板。
	if rawPlugin, ok := h.app.RT.Ext.Plugins.Plugin(subagentsdomain.PluginID); ok {
		if saPlugin, ok := rawPlugin.(*collabsubagents.Plugin); ok {
			_ = saPlugin.Registry().Store().SaveTaskMemory(subagentsdomain.TaskRecord{
				ID: "task-dual-9", ParentID: sess.ID, SessionID: "child-sess-9",
				ToolCallID: "tc-sub-9", Agent: "reviewer", Description: "审查双栏接线", State: subagentsdomain.TaskDone,
			})
			ph.OnOpenSubagent("tc-sub-9")
			act := h.app.ActivePanelTab()
			if !h.app.Panels.PanelOpen || act == nil || act.Kind != state.PanelTabKind("subagents") {
				t.Fatalf("OnOpenSubagent 应打开并聚焦 subagents 面板：open=%v active=%+v", h.app.Panels.PanelOpen, act)
			}
		}
	}
}

var _ = s.Px
var _ = strings.Contains
