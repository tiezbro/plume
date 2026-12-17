// workflow_cards_render_test.go 真渲染验证 P4-06/P4-07 UI：待办浮卡、ask_user 问答卡、choices 选择卡、/plan 计划芯片、计划审批卡与右侧计划面板评论同步。
package shell

import (
	"context"
	"encoding/json"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

func TestPhase4TodoCardChoicesAndAskUserRender(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}

	todoDet, _ := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "完成设计文档", Status: workflow.TodoCompleted},
			{ID: "2", Content: "实现核心逻辑", Status: workflow.TodoInProgress},
		},
	})
	choicesMD := "请决定下一步：\n```choices\n{\"question\":\"先做哪一步？\",\"choices\":[{\"label\":\"立刻实现\",\"description\":\"直接写代码\",\"send\":\"开始实现\",\"recommended\":true},{\"label\":\"先写单测\",\"send\":\"先写单测\"}]}\n```"

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "帮我规划任务", Done: true},
			{
				Id:   2,
				Seq:  1,
				Text: choicesMD,
				Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-todo", Name: "todo_write", Done: true, Details: todoDet},
				},
			},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.TodoOpen[view.UiKey()] = true

	h.app.Signals.Notify()
	h.settle()

	if !h.tester.HasText("计划") || !h.tester.HasText("1/2") || !h.tester.HasText("实现核心逻辑") {
		t.Fatalf("应渲染 Arc Agent Plan 待办清单顶栏、进度计数与进行中条目，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("停在第 2 步") {
		t.Fatalf("执行态计划卡不应再渲染已取消的状态底栏，画面=%q", h.tester.Texts())
	}
	dockHead, ok := h.tester.Find("1/2")
	if !ok {
		t.Fatalf("默认底部停靠模式应找到待办停靠卡进度计数 1/2，画面=%q", h.tester.Texts())
	}
	if dockHead.Y < 300 {
		t.Fatalf("默认模式待办卡片应停靠在底部输入框正上方而非右上角（Y>=300），实际=%+v", dockHead)
	}

	// 切换「待办清单位置 = 会话末尾」后，卡片应嵌进消息流末尾（位于回复下方，随对话流向上滚动区定位）。
	h.app.Prefs.TodoPosition = "transcript"
	h.app.Signals.Notify()
	h.settle()
	embHead, ok := h.tester.Find("1/2")
	if !ok {
		t.Fatalf("会话末尾模式应将待办清单嵌进消息流末尾，画面=%q", h.tester.Texts())
	}
	if embHead.Y >= dockHead.Y-40 {
		t.Fatalf("会话末尾模式待办卡片应嵌入消息流正文下方而非停留在底部输入框停靠槽：dock=%+v embedded=%+v", dockHead, embHead)
	}
	h.app.Prefs.TodoPosition = ""
	h.app.Signals.Notify()
	h.settle()

	// 随后推入一条 30 分钟 ask_user 问答卡片：问答卡与决策选择卡清晰呈现，且底部停靠待办卡自动避让不与问答卡叠罗汉。
	respCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindQuestion,
		Req: agent.ApprovalRequest{
			ID:        "ask-1",
			SessionID: sess.ID,
			Title:     "使用哪种数据库？",
			ToolName:  "ask_user",
		},
		HumanRespCh: respCh,
		AskPayload: &statewf.AskUserPayload{
			Question:      "使用哪种数据库？",
			SelectionMode: "single",
			AllowSkip:     true,
			Options: []statewf.AskUserOption{
				{Label: "SQLite", Recommended: true},
				{Label: "PostgreSQL"},
			},
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("先做哪一步？") || !h.tester.HasText("立刻实现") {
		t.Fatalf("应渲染 ```choices 决策选择卡，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("使用哪种数据库？") || !h.tester.HasText("SQLite") {
		t.Fatalf("应渲染 ask_user 问答卡片，画面=%q", h.tester.Texts())
	}

	// 验证选择卡被用户发出的匹配消息后转为 Electron 已选态：保留问题并展示选中答案，隐藏其余选项按钮与关闭按钮。
	view.Messages = append(view.Messages, &state.ChatMessage{
		Id: 3, Seq: 2, Mine: true, Text: "开始实现", Done: true,
	})
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("先做哪一步？") || !h.tester.HasText("立刻实现") || h.tester.HasText("先写单测") || h.tester.Click("关闭") == nil {
		t.Fatalf("后续消息匹配 send 后选择卡应转为已选态（保留问题+答案、隐藏其余按钮与关闭），画面=%q", h.tester.Texts())
	}

	// 验证全部待办勾选完成后待办浮卡自动隐藏。
	doneDet, _ := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "完成设计文档", Status: workflow.TodoCompleted},
			{ID: "2", Content: "实现核心逻辑", Status: workflow.TodoCompleted},
		},
	})
	view.Messages[1].ToolCalls[0].Details = doneDet
	h.app.Signals.Notify()
	h.settle()
	if h.tester.HasText("2/2") || h.tester.HasText("完成设计文档") {
		t.Fatalf("全部待办完成后待办浮卡应自动隐藏，画面=%q", h.tester.Texts())
	}
}

func TestPhase4PlanChipApprovalCardAndPanelCommentSync(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	planDet, _ := json.Marshal(workflow.PlanDetails{
		Title:  "历史已批计划",
		Plan:   "## Goal\n历史目标",
		File:   "/tmp/old-plan.md",
		Status: "approved",
	})
	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "规划改造", Done: true},
			{
				Id: 2, Seq: 1, Text: "历史已批准。", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "sp-0", Name: "submit_plan", Done: true, Details: planDet},
				},
			},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.Signals.Notify()

	// 极简输入框底栏已移除「计划」按钮，通过 /plan 命令或 TogglePlanModeFor 切换计划模式依然生效。
	h.settle()
	if _, ok := h.tester.Find("计划"); ok {
		t.Fatalf("极简输入框底栏不应再渲染「计划」模式芯片，画面=%q", h.tester.Texts())
	}
	turnhost.TogglePlanModeFor(&h.app.App, h.app.CurrentID)
	if !h.app.AgentRuntime.Workflow.PlanModeBySess[sess.ID] {
		t.Fatalf("TogglePlanMode 应开启会话计划模式")
	}

	// 注入待审批计划卡片，并点「展开计划」打开隐藏的右侧计划面板。
	reqID := "plan-req-1"
	h.app.AgentRuntime.Workflow.PlanReviews[reqID] = &statewf.PlanReviewState{
		RequestID: reqID,
		Comments: []statewf.PlanComment{
			{ID: "c1", Quote: "阶段二", Note: "请补充回滚方案"},
		},
	}
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindPlan,
		Req: agent.ApprovalRequest{
			ID:        reqID,
			SessionID: sess.ID,
			Title:     "核心重构计划",
			ToolName:  "submit_plan",
		},
		HumanRespCh: make(chan workflow.HumanResponse, 1),
		PlanPayload: &statewf.PlanPayload{
			Title: "核心重构计划",
			Plan:  "## Goal\n完成模块重构\n## Approach\n分阶段落地",
			File:  "/tmp/plan-20261204.md",
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()

	// #006 统一计划草案直接内嵌在对话流正文下方，默认展开呈现 Draft 步骤列表与「添加步骤 / 继续规划 / 批准执行」，绝不浮于输入框上方。
	for _, want := range []string{"计划", "完成模块重构", "添加步骤", "继续规划", "批准执行"} {
		if !h.tester.HasText(want) {
			t.Fatalf("对话流统一计划草案缺少预期元素 %q，画面=%q", want, h.tester.Texts())
		}
	}
	// #013 Q2：计划草案点击步骤标题仅原地改名，绝不自动打开右侧计划侧边栏（按需可点顶栏「详情」）。
	if err := h.tester.Click("核心重构计划"); err != nil {
		t.Fatalf("点击计划步骤原地编辑失败: %v", err)
	}
	h.settle()
	if tab, ok := h.findPanelTab(state.PanelPlan); h.app.panelCtrl.IsPanelOpen() || ok {
		t.Fatalf("点击计划草案步骤原地编辑绝不应自动打开右侧计划面板：open=%v tab=%+v",
			h.app.panelCtrl.IsPanelOpen(), tab)
	}
}

func TestPlanApprovalCardElectronAlignment(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}

	view := &state.SessionView{
		Id:     sess.ID,
		Cancel: func() {},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请先调研方案", Done: true},
			{
				Id: 2, Seq: 1, Text: "这是调研结论摘要。", Done: false,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-plan-1", Name: "submit_plan", Done: false},
				},
			},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.setPanelOpen(false)
	h.app.AgentRuntime.Workflow.EnsureInit()

	reqID := "plan-align-1"
	respCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindPlan,
		Req: agent.ApprovalRequest{
			ID:        reqID,
			SessionID: sess.ID,
			Title:     "侧边栏调研方案",
			ToolName:  "submit_plan",
		},
		HumanRespCh: respCh,
		PlanPayload: &statewf.PlanPayload{
			Title: "侧边栏调研方案",
			Plan:  "## 目标\n完成侧边栏会话列表完整梳理\n## 方案\n只读调研不改代码",
			File:  "/tmp/plan-align.md",
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()

	// 1. 宽屏（1200×800）：统一计划草案落位在对话流回复/状态行之下、底部主输入框之上（绝不压盖输入框），且不渲染裸 ## 源码。
	replyRect, ok := h.tester.Find("这是调研结论摘要。")
	if !ok {
		t.Fatalf("未找到回复正文，画面=%q", h.tester.Texts())
	}
	approveAcc, ok := h.tester.AccessByRole(ui.RoleButton, "批准执行")
	if !ok {
		t.Fatalf("统一计划草案应渲染「批准执行」主按钮，画面=%q", h.tester.Texts())
	}
	composerRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatalf("未找到底部主输入框，画面=%q", h.tester.Texts())
	}
	if approveAcc.Bounds.Y <= replyRect.Y {
		t.Fatalf("统一计划草案应位于回复正文下方：reply=%+v approve=%+v", replyRect, approveAcc.Bounds)
	}
	if approveAcc.Bounds.Y+approveAcc.Bounds.H > composerRect.Y {
		t.Fatalf("统一计划草案绝不得压盖底部输入框：approve=%+v composer=%+v", approveAcc.Bounds, composerRect)
	}
	if h.tester.HasText("## 目标") {
		t.Fatalf("计划草案卡片内不应直接输出裸 ## 源码，画面=%q", h.tester.Texts())
	}

	// 2. 验证窄窗口下新到达的 submit_plan 请求不会自动展开盖住卡片的右侧计划面板。
	h.replaceTester(func() *ui.Tester { return ui.NewTester(h.app.view, 680, 800) })
	h.settle()
	requester := turnhost.BuildHumanRequester(&h.app.App, &h.app.turnHost, sess.ID)
	compactPayload, _ := json.Marshal(statewf.PlanPayload{Title: "窄窗自动开板守卫", Plan: "## Goal\n不自动开板"})
	reqCtx, cancelReq := context.WithCancel(context.Background())
	reqErrCh := make(chan error, 1)
	go func() {
		_, rerr := requester(reqCtx, workflow.HumanRequest{
			ID: "plan-compact-guard", SessionID: sess.ID, Kind: workflow.HumanKindPlan,
			Title: "窄窗自动开板守卫", Payload: compactPayload,
		})
		reqErrCh <- rerr
	}()
	h.applyUntil("窄窗入队待批计划", func() bool {
		return h.app.AgentRuntime.Workflow.PlanReviews["plan-compact-guard"] != nil
	})
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("窄窗口（LastWinW=%.0f < 760）收到 submit_plan 时不应自动展开右侧计划面板", h.app.MainWindow().LastWinW)
	}
	cancelReq()
	<-reqErrCh
	h.applyUntil("取消窄窗计划请求后清理", func() bool {
		return h.app.AgentRuntime.Workflow.PlanReviews["plan-compact-guard"] == nil
	})

	// 3. 点击「批准执行」应回传 Accept=true 并原地把计划切入 PhaseRunning。
	h.replaceTester(func() *ui.Tester { return ui.NewTester(h.app.view, 1200, 800) })
	h.settle()
	if err := h.tester.Click("批准执行"); err != nil {
		t.Fatalf("点击「批准执行」失败: %v", err)
	}
	h.settle()
	select {
	case resp := <-respCh:
		var pr statewf.PlanReply
		if err := json.Unmarshal(resp.Payload, &pr); err != nil {
			t.Fatalf("解析 PlanReply 失败: %v", err)
		}
		if !pr.Accept || pr.Action != workflow.PlanDecisionApprove {
			t.Fatalf("点击「批准执行」应回传 Accept=true & Action=approve：%+v", pr)
		}
	default:
		t.Fatal("点击「批准执行」应提交批准响应")
	}
	if st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID); st == nil || st.Plan == nil || st.Plan.Phase != workflow.PhaseRunning {
		t.Fatalf("点击「批准执行」后计划应原地切入 PhaseRunning，实际=%+v", st)
	}

	// 4. 点击「继续规划」应回传 Accept=false & Decision=keep_planning 并将计划置为 PhaseReviewing。
	reqID2 := "plan-align-2"
	respCh2 := make(chan workflow.HumanResponse, 1)
	p2 := &statewf.PlanPayload{Title: "二次规划校验", Plan: "## 目标\n测试继续规划\n## 步骤\n1. 首步"}
	h.app.AgentRuntime.Workflow.Plans.LoadDraftFromPayload(sess.ID, reqID2, "模型 B", "", p2)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind:        statewf.RequestKindPlan,
		Req:         agent.ApprovalRequest{ID: reqID2, SessionID: sess.ID, Title: "二次规划校验", ToolName: "submit_plan"},
		HumanRespCh: respCh2,
		PlanPayload: p2,
		ExpiresAt:   time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("继续规划"); err != nil {
		t.Fatalf("点击「继续规划」失败: %v", err)
	}
	h.settle()
	select {
	case resp := <-respCh2:
		var pr statewf.PlanReply
		if err := json.Unmarshal(resp.Payload, &pr); err != nil {
			t.Fatalf("解析 PlanReply 失败: %v", err)
		}
		if pr.Accept || pr.Action != workflow.PlanDecisionKeepPlanning {
			t.Fatalf("点击「继续规划」应回传 Accept=false & Action=keep_planning：%+v", pr)
		}
	default:
		t.Fatalf("点击「继续规划」应提交 KeepPlanning 响应")
	}
	if st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID); st == nil || st.Plan == nil || st.Plan.Phase != workflow.PhaseReviewing {
		t.Fatalf("点击「继续规划」后计划应切入 PhaseReviewing，实际=%+v", st)
	}
}

func TestAskUserCardElectronParity(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{Id: sess.ID}
	h.app.CurrentID = sess.ID

	defIdx := 0
	longQ := "这张截图是我上一条架构梳理回复的末尾片段（左右都被裁切，只剩每行中段）。可见部分的加粗、行内代码、分段都正常，你想让我基于这张图做什么？"
	respCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindQuestion,
		Req: agent.ApprovalRequest{
			ID:        "ask-parity-1",
			SessionID: sess.ID,
			Title:     longQ,
			ToolName:  "ask_user",
		},
		HumanRespCh: respCh,
		AskPayload: &statewf.AskUserPayload{
			Question:           longQ,
			SelectionMode:      "single",
			AllowCustomInput:   true,
			AllowSkip:          true,
			DefaultOptionIndex: &defIdx,
			Options: []statewf.AskUserOption{
				{Label: "展开讲某段内容", Description: "指明具体段落深入展开", Recommended: true},
				{Label: "聊天区渲染有问题", Description: "说明期望与实际表现"},
			},
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()

	// 1. 紧凑顶栏直接呈现完整问题正文（不再堆叠独立「需要你的意见 / 这是业务提问…」说明行）、
	// 渲染顺排数字键帽 1/2/3、推荐徽标、自定义行与右上角关闭「取消」及底栏「跳过此步 / 确认选择」。
	for _, want := range []string{
		longQ,
		"展开讲某段内容",
		"推荐",
		"聊天区渲染有问题",
		"1",
		"2",
		"3",
		"其他",
		"跳过此步",
		"取消",
		"确认选择",
		"跳过将采用：展开讲某段内容",
	} {
		if !h.tester.HasText(want) {
			t.Fatalf("ask_user 卡片应渲染紧凑风格文案与数字键帽 %q，实际画面=%q", want, h.tester.Texts())
		}
	}
	if h.tester.HasText("这是业务提问。完全访问免除操作审批，仍需你决定问题的答案。") {
		t.Fatalf("紧凑问答卡不应再在顶栏下堆砌冗长说明行，画面=%q", h.tester.Texts())
	}

	// 2. 右上角关闭按钮「取消」位于卡片顶部，底栏「跳过此步」紧邻主按钮「确认选择」靠右排布，按钮高度紧凑对齐 28px 工具栏。
	skipRect, okSkip := h.tester.Find("跳过此步")
	cancelAcc, okCancel := h.tester.AccessNamed("取消")
	submitRect, okSubmit := h.tester.Find("确认选择")
	if !okSkip || !okCancel || !okSubmit {
		t.Fatalf("未找到动作按钮：skip=%v cancel=%v submit=%v", okSkip, okCancel, okSubmit)
	}
	if !(cancelAcc.Bounds.Y < skipRect.Y && skipRect.X < submitRect.X) {
		t.Fatalf("关闭按钮应居顶栏右侧、「跳过此步」应位于「确认选择」左侧：cancel=%+v skip=%+v submit=%+v", cancelAcc.Bounds, skipRect, submitRect)
	}
	if submitBtn, ok := h.tester.AccessByRole(ui.RoleButton, "确认选择"); !ok || submitBtn.Bounds.H > 29 {
		t.Fatalf("问答主操作按钮高度应紧凑对齐 28px 输入框工具栏，actual=%+v ok=%v", submitBtn.Bounds, ok)
	}

	// 3. 选中「其他」输入时，主按钮文案切换为「发送回答」，输入后点击提交可回传自定义答案。
	if err := h.tester.Click("其他"); err != nil {
		t.Fatalf("点击「其他」失败: %v", err)
	}
	h.settle()
	if !h.tester.HasText("发送回答") || h.tester.HasText("确认选择") {
		t.Fatalf("选中「其他」后主按钮应切换为「发送回答」，实际画面=%q", h.tester.Texts())
	}
	h.tester.Type("只看顶栏与选项区差异")
	h.settle()
	if err := h.tester.Click("发送回答"); err != nil {
		t.Fatalf("点击「发送回答」失败: %v", err)
	}
	h.settle()
	select {
	case resp := <-respCh:
		var ar statewf.AskUserReply
		if err := json.Unmarshal(resp.Payload, &ar); err != nil {
			t.Fatalf("解析 AskUserReply 失败: %v", err)
		}
		if ar.Answer != "只看顶栏与选项区差异" {
			t.Fatalf("自定义回答提交结果不符：%+v", ar)
		}
	default:
		t.Fatal("点击「发送回答」应提交自定义回答")
	}

	// 4. DefaultOptionIndex 预选：新挂一张卡不点任何选项，直接按 Enter 接受默认项（兼测深色模式渲染）。
	h.app.Prefs.Theme = "dark"
	respCh2 := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind:        statewf.RequestKindQuestion,
		Req:         agent.ApprovalRequest{ID: "ask-parity-2", SessionID: sess.ID, Title: "默认预选测试", ToolName: "ask_user"},
		HumanRespCh: respCh2,
		AskPayload: &statewf.AskUserPayload{
			Question:           "默认预选测试",
			SelectionMode:      "single",
			AllowSkip:          true,
			DefaultOptionIndex: &defIdx,
			Options:            []statewf.AskUserOption{{Label: "默认方案"}, {Label: "备选方案"}},
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	select {
	case resp := <-respCh2:
		var ar statewf.AskUserReply
		_ = json.Unmarshal(resp.Payload, &ar)
		if ar.Answer != "默认方案" {
			t.Fatalf("DefaultOptionIndex 预选后按 Enter 应提交默认项，实际=%+v", ar)
		}
	default:
		t.Fatal("DefaultOptionIndex 预选后直接按 Enter 应提交默认项")
	}
}
