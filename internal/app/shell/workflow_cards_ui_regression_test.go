// workflow_cards_ui_regression_test.go 集中验证波次 4 修复的 UI 回归项：选择卡作用域/多卡持久化/错误反馈、问答卡焦点守卫与多窗隔离、计划自动开板/新会话模型交接/会话清理与审核面板刷新。
package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestWave4ChoiceCardScopingMultiDismissAndErrorState(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}

	userChoiceMD := "```choices\n{\"question\":\"用户气泡不应渲染\",\"choices\":[{\"label\":\"不应出现A\",\"send\":\"xa\"},{\"label\":\"不应出现B\",\"send\":\"xb\"}]}\n```"
	asstChoicesMD := "卡一：\n```choices\n{\"question\":\"问题一\",\"choices\":[{\"label\":\"选项甲一\",\"send\":\"甲一\"},{\"label\":\"选项甲二\",\"send\":\"甲二\"}]}\n```\n\n卡二：\n```choices\n{\"question\":\"问题二\",\"choices\":[{\"label\":\"选项乙一\",\"send\":\"乙一\"},{\"label\":\"选项乙二\",\"send\":\"乙二\"}]}\n```"

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: userChoiceMD, Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: asstChoicesMD, Done: true},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()

	texts := h.tester.Texts()
	if slices.Contains(texts, "不应出现A") || !slices.Contains(texts, "复制代码") {
		t.Fatalf("用户气泡中的 choices 围栏应回退为普通代码块而非渲染独立选择卡按钮，画面=%q", texts)
	}
	if !slices.Contains(texts, "选项甲一") || !slices.Contains(texts, "选项乙一") {
		t.Fatalf("顶层助手消息中的两张 choices 卡片都应渲染，画面=%q", texts)
	}

	// 点击第一张卡上的关闭按钮，第二张卡必须保持可见，且稳定键（seq:1:idx:...）持久化到 sessions.context。
	if err := h.tester.Click("关闭"); err != nil {
		t.Fatalf("应可点击第一张选择卡的关闭按钮: %v", err)
	}
	h.settle()
	if slices.Contains(h.tester.Texts(), "选项甲一") {
		t.Fatalf("关闭第一张卡后选项甲一应隐藏，画面=%q", h.tester.Texts())
	}
	if !slices.Contains(h.tester.Texts(), "选项乙一") {
		t.Fatalf("关闭第一张卡不得误藏第二张卡，画面=%q", h.tester.Texts())
	}
	h.app.RT.WaitTurns()
	h.app.RT.FlushDB()
	ctxRec, err := h.app.RT.Data.Store.Context(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("load context: %v", err)
	}
	firstKey := ctxRec.DismissedChoiceCard
	if firstKey == "" || firstKey[:6] != "seq:1:" {
		t.Fatalf("关闭的选择卡稳定键应以 seq:1: 开头并落库，实际=%+v", ctxRec)
	}

	// 再点击第二张卡上的关闭按钮，验证逗号集合累积而非覆写。
	if err := h.tester.Click("关闭"); err != nil {
		t.Fatalf("应可点击第二张选择卡的关闭按钮: %v", err)
	}
	h.settle()
	h.app.RT.WaitTurns()
	h.app.RT.FlushDB()
	ctxRec, err = h.app.RT.Data.Store.Context(context.Background(), sess.ID)
	if err != nil || ctxRec.DismissedChoiceCard == firstKey || !slices.Contains(h.tester.Texts(), "卡二：") {
		t.Fatalf("第二张卡关闭失败或未累积写入: ctxRec=%+v err=%v", ctxRec, err)
	}
	if slices.Contains(h.tester.Texts(), "选项乙一") {
		t.Fatalf("关闭第二张卡后选项乙一应隐藏，画面=%q", h.tester.Texts())
	}
	if len(ctxRec.DismissedChoiceCard) <= len(firstKey)+1 || ctxRec.DismissedChoiceCard[:len(firstKey)+1] != firstKey+"," {
		t.Fatalf("多张关闭卡应以逗号集合持久累积，first=%q actual=%q", firstKey, ctxRec.DismissedChoiceCard)
	}

	// 验证会话正在加载等不可发送状态下点击选择卡报错并记录 ChoiceError。
	view.Loading = true
	cardKey := sess.ID + ":seq:1:idx:9"
	turnhost.SendChoiceCardMessage(&h.app.App, &h.app.turnHost, cardKey, "重试发送")
	if h.app.AgentRuntime.Workflow.ChoiceError[cardKey] == "" {
		t.Fatalf("会话加载中发送选择卡应写入 ChoiceError 提示")
	}
	view.Loading = false

	// 对齐 Electron：会话运行中点击选择卡可正常排队发送（入队后不写入 ChoiceError）。
	view.Cancel = func() {}
	runCardKey := sess.ID + ":seq:1:idx:10"
	turnhost.SendChoiceCardMessage(&h.app.App, &h.app.turnHost, runCardKey, "排队发送")
	if h.app.AgentRuntime.Workflow.ChoiceError[runCardKey] != "" {
		t.Fatalf("会话运行中发送选择卡应允许入队而非报错，err=%q", h.app.AgentRuntime.Workflow.ChoiceError[runCardKey])
	}
	if len(view.Queue) != 1 || view.Queue[0].Text != "排队发送" {
		t.Fatalf("会话运行中发送选择卡应排入队列，actual=%+v", view.Queue)
	}
	view.Cancel = nil
	view.Queue = nil
}

func TestWave4HumanCardFocusGuardAndCollapsedEscape(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s1, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	s2, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}
	h.app.Sessions = []session.Summary{s1, s2}
	h.app.Views[s1.ID] = &state.SessionView{Id: s1.ID}
	h.app.Views[s2.ID] = &state.SessionView{Id: s2.ID}
	h.app.CurrentID = s1.ID

	respCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindQuestion,
		Req: agent.ApprovalRequest{
			ID:        "ask-focus-1",
			SessionID: s1.ID,
			Title:     "选择构建目标",
			ToolName:  "ask_user",
		},
		HumanRespCh: respCh,
		AskPayload: &statewf.AskUserPayload{
			Question:      "选择构建目标",
			SelectionMode: "single",
			AllowSkip:     true,
			Options: []statewf.AskUserOption{
				{Label: "macOS", Recommended: true},
				{Label: "Windows"},
			},
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()

	// 会话隔离检查：s1 有问答卡，s2 无待响应请求。
	if got := chattools.ActiveHumanRequestKindForSession(&h.app.App, s1.ID); got != statewf.RequestKindQuestion {
		t.Fatalf("s1 应返回 RequestKindQuestion，实际=%q", got)
	}
	if got := chattools.ActiveHumanRequestKindForSession(&h.app.App, s2.ID); got != "" {
		t.Fatalf("s2 不应串看到 s1 的问答请求，实际=%q", got)
	}
	if !chattools.HasActiveHumanCardForCurrent(&h.app.App) {
		t.Fatalf("展开中的问答卡应报告 HasActiveHumanCardForCurrent=true")
	}

	// 聚焦主输入框后按 1 和 Esc，问答卡不得抢吞快捷键或意外跳过。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦主输入框失败: %v", err)
	}
	h.tester.Type("1")
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	select {
	case resp := <-respCh:
		t.Fatalf("主输入框聚焦时问答卡不得抢吞快捷键并提交响应：%+v", resp)
	default:
	}
	if h.app.Composer.Input != "1" {
		t.Fatalf("主输入框聚焦时按 1 应正常键入输入框，实际=%q", h.app.Composer.Input)
	}

	// 折叠问答卡后 HasActiveHumanCardForCurrent 应返回 false，不阻断全局 Esc。
	h.app.ActivePane().CollapsedApprovalID = "ask-focus-1"
	if chattools.HasActiveHumanCardForCurrent(&h.app.App) {
		t.Fatalf("折叠后的问答卡不应阻止全局 Esc")
	}
}

func TestWave4PlanAutoOpenHandoffModelAndCleanup(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{Id: sess.ID}
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()

	// 1. BuildHumanRequester 收到 HumanKindPlan 时应入队并载入 UnifiedPlanManager Draft，绝不自动弹出右侧计划面板（#010-D），并在 ctx 取消后自动清理。
	requester := turnhost.BuildHumanRequester(&h.app.App, &h.app.turnHost, sess.ID)
	payload, _ := json.Marshal(statewf.PlanPayload{
		Title: "计划草案入队测试",
		Plan:  "## Goal\n验证草案由对话流承载且不自动弹右侧栏",
		File:  "/tmp/auto-open-plan.md",
	})
	reqCtx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, rerr := requester(reqCtx, workflow.HumanRequest{
			ID:        "plan-auto-1",
			SessionID: sess.ID,
			Kind:      workflow.HumanKindPlan,
			Title:     "计划草案入队测试",
			Payload:   payload,
		})
		errCh <- rerr
	}()
	h.applyUntil("计划草案入队并载入 Draft", func() bool {
		st := h.app.AgentRuntime.Workflow.Plans.Get(sess.ID)
		return st != nil && st.Plan != nil && st.Plan.Phase == workflow.PhaseDraft && st.RequestID == "plan-auto-1"
	})
	if tab, ok := h.findPanelTab(state.PanelPlan); h.app.panelCtrl.IsPanelOpen() || ok {
		t.Fatalf("#010-D 计划草案到达时绝不应自动展开右侧计划面板：open=%v tab=%+v",
			h.app.panelCtrl.IsPanelOpen(), tab)
	}
	cancel()
	if rerr := <-errCh; rerr == nil {
		t.Fatalf("取消 ctx 后 BuildHumanRequester 应返回 ctx.Err()")
	}
	h.applyUntil("取消后清理待批计划", func() bool {
		return len(h.app.AgentRuntime.Approvals) == 0 && h.app.AgentRuntime.Workflow.PlanReviews["plan-auto-1"] == nil
	})

	// 2. 新会话交接应精准命中指定的 HandoffModel（company/a，区别于默认 company/b）。
	var launchedModelID string
	var launchedSessionID string
	launcher := turnhost.BuildPlanSessionLauncher(&h.app.App, &h.app.turnHost, func(v *state.SessionView, text string, _ []llm.Content, _ bool, model state.ComposerModel, _ ...llm.FileAttachment) bool {
		launchedSessionID = v.Id
		launchedModelID = model.ModelID
		return true
	})
	handoffDone := make(chan string, 1)
	handoffErr := make(chan error, 1)
	go func() {
		newID, herr := launcher(context.Background(), workflow.PlanHandoffRequest{
			SourceSessionID: sess.ID,
			Title:           "交接执行会话",
			Prompt:          "<approved-plan>ok</approved-plan>",
			ModelID:         "company/a",
		})
		handoffErr <- herr
		handoffDone <- newID
	}()
	h.applyUntil("等待新会话交接启动", func() bool {
		return launchedSessionID != ""
	})
	if herr := <-handoffErr; herr != nil {
		t.Fatalf("新会话交接失败: %v", herr)
	}
	newID := <-handoffDone
	if launchedSessionID != newID {
		t.Fatalf("交接启动会话 ID 不一致: launched=%q returned=%q", launchedSessionID, newID)
	}
	if launchedModelID != "company/a" {
		t.Fatalf("新会话交接应命中选定的 HandoffModel=company/a，实际=%q", launchedModelID)
	}
	if h.app.CurrentID != newID {
		t.Fatalf("交接后主窗口应切换到新会话 %q，实际=%q", newID, h.app.CurrentID)
	}

	// 3. 验证 CleanupSession 彻底清理会话级工作流缓存。
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.TodoOpen[sess.ID] = true
	h.app.AgentRuntime.Workflow.TodoCache[sess.ID] = statewf.TodoCacheEntry{Signature: "sig"}
	h.app.AgentRuntime.Workflow.ApprovedPlansCache[sess.ID] = statewf.ApprovedPlansCacheEntry{Signature: "sig"}
	h.app.AgentRuntime.Workflow.PlanModeBySess[sess.ID] = true
	h.app.AgentRuntime.Workflow.ChoiceDismissed[sess.ID] = "seq:1:idx:0"
	h.app.AgentRuntime.Workflow.CleanupSession(sess.ID, sess.ID)
	if len(h.app.AgentRuntime.Workflow.TodoCache) != 0 ||
		len(h.app.AgentRuntime.Workflow.ApprovedPlansCache) != 0 ||
		h.app.AgentRuntime.Workflow.PlanModeBySess[sess.ID] ||
		h.app.AgentRuntime.Workflow.ChoiceDismissed[sess.ID] != "" {
		t.Fatalf("CleanupSession 应彻底清空会话缓存，实际=%+v", h.app.AgentRuntime.Workflow)
	}
}

func TestWave4ReviewPanelRefreshAfterUndo(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	cwd := t.TempDir()

	_, view, absPath, _ := seedSessionWithFileChange(t, h, cwd, "src/config.go", "package src\nconst V = 1\n", "package src\nconst V = 2\n")
	h.settle()
	h.applyUntil("等待异步交付卡摘要", func() bool {
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e != nil && len(e.Summary.Files) > 0 && e.PendingSig == "" {
				return true
			}
		}
		return false
	})
	h.settle()
	if err := h.tester.Click("审核"); err != nil {
		t.Fatalf("点击审核失败: %v", err)
	}
	h.settle()

	revTab, ok := h.findPanelTab(state.PanelReview)
	if !ok {
		t.Fatalf("打开审核面板后应存在 PanelReview 标签，实际=%+v", h.panelTabs())
	}
	var entry *statewf.DeliveryEntry
	for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
		if e != nil && len(e.Summary.Files) == 1 && e.Summary.Files[0].CanUndo {
			entry = e
			break
		}
	}
	if entry == nil {
		t.Fatalf("打开审核面板后应包含 1 个可撤销文件，实际 tab=%+v", revTab)
	}
	f := entry.Summary.Files[0]
	turnhost.RequestDeliveryUndo(&h.app.App, view.Id, cwd, entry.TurnKey, f.DisplayPath, f.ChangeIDs)
	turnhost.ExecuteDeliveryUndo(&h.app.App, &h.app.turnHost)
	h.applyUntil("撤销并异步刷新审核面板", func() bool {
		raw, err := os.ReadFile(absPath)
		if err != nil || string(raw) != "package src\nconst V = 1\n" {
			return false
		}
		return !entry.Undoing && len(entry.Summary.Files) == 1 && !entry.Summary.Files[0].CanUndo
	})
}

func TestWave4Round2AdversarialRegressions(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}

	// 1. 思考过程块中的 ```choices 不得渲染成可交互选择卡。
	thinkChoiceMD := "```choices\n{\"question\":\"思考草稿\",\"choices\":[{\"label\":\"思考选项A\",\"send\":\"a\"},{\"label\":\"思考选项B\",\"send\":\"b\"}]}\n```"
	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请分析", Done: true},
			{Id: 2, Seq: 1, Mine: false, Thinking: thinkChoiceMD, ThinkingOpen: true, Text: "分析完成。", Done: true},
		},
	}
	h.app.Prefs.ShowThinking = true
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.Signals.Notify()
	h.settle()
	if slices.Contains(h.tester.Texts(), "思考选项A") {
		t.Fatalf("思考过程块内的 choices 不应渲染成交互选择卡按钮，画面=%q", h.tester.Texts())
	}

	// 2. TruncateFrom(0) 清空所有消息后 sessions.context 仍保留 PlanMode=true。
	if err := h.app.RT.Data.Store.Append(context.Background(), sess.ID, llm.Message{
		Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.app.RT.Data.Store.UpdateContext(context.Background(), sess.ID, func(cur *session.ContextRecord) {
		cur.PlanMode = true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.app.RT.Data.Store.TruncateFrom(context.Background(), sess.ID, 0); err != nil {
		t.Fatal(err)
	}
	ctxRec, err := h.app.RT.Data.Store.Context(context.Background(), sess.ID)
	if err != nil || !ctxRec.PlanMode {
		t.Fatalf("TruncateFrom(0) 清空全部消息后仍须保留 PlanMode=true，实际=%+v err=%v", ctxRec, err)
	}

	// 3. 计划草案存在评审评论时，点击「继续规划」必须回传 KeepPlanning（含评审评论）且绝不误置 Accept=true。
	reqID := "plan-rev-guard-1"
	planRespCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.PlanReviews[reqID] = &statewf.PlanReviewState{
		SessionID: sess.ID,
		RequestID: reqID,
		Revising:  false,
		Comments:  []statewf.PlanComment{{ID: "c1", Quote: "步骤一", Note: "补充测试"}},
	}
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindPlan,
		Req: agent.ApprovalRequest{
			ID: reqID, SessionID: sess.ID, Title: "防误批计划", ToolName: "submit_plan",
		},
		HumanRespCh: planRespCh,
		PlanPayload: &statewf.PlanPayload{Title: "防误批计划", Plan: "## Goal\n测试"},
		ExpiresAt:   time.Now().Add(30 * time.Minute),
	})
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("继续规划"); err != nil {
		t.Fatalf("点击「继续规划」失败: %v", err)
	}
	h.settle()
	select {
	case resp := <-planRespCh:
		var pr statewf.PlanReply
		_ = json.Unmarshal(resp.Payload, &pr)
		if pr.Accept || !strings.Contains(pr.Feedback, "补充测试") {
			t.Fatalf("已有评审评论时点击「继续规划」严禁误批准并须回传评审评论，实际=%+v", pr)
		}
	default:
		t.Fatalf("已有评审评论时点击「继续规划」应提交修订反馈")
	}

	// 4. 非模态 Popover（如 ModelMenuOpen）打开时 ask_user 卡片不得抢吞 1/Enter。
	askCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind: statewf.RequestKindQuestion,
		Req: agent.ApprovalRequest{
			ID: "ask-pop-1", SessionID: sess.ID, Title: "选环境", ToolName: "ask_user",
		},
		HumanRespCh: askCh,
		AskPayload: &statewf.AskUserPayload{
			Question: "选环境", SelectionMode: "single", AllowCustomInput: true, AllowSkip: true,
			Options: []statewf.AskUserOption{{Label: "Dev"}, {Label: "Prod"}},
		},
		ExpiresAt: time.Now().Add(30 * time.Minute),
	})
	h.app.ActivePaneScope().ModelMenu.Open = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(0, ui.Key1)
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	select {
	case resp := <-askCh:
		t.Fatalf("非模态菜单打开时问答卡不得抢吞 1/Enter，实际=%+v", resp)
	default:
	}
	h.app.ActivePaneScope().ModelMenu.Open = false
	h.app.Signals.Notify()

	// 4b. ask_user 自定义输入框聚焦后按第一次 Esc 必须真正失焦退出编辑，第二次 Esc 才跳过问答卡（验证 FocusBind 失焦不死锁）。
	h.settle()
	h.tester.Key(0, ui.Key0) // 按 0 聚焦自定义输入框
	h.settle()
	h.tester.Type("abc")
	h.settle()
	h.tester.Key(0, ui.KeyEscape) // 第一次 Esc：仅失焦，不得跳过问答卡
	h.settle()
	select {
	case resp := <-askCh:
		t.Fatalf("自定义输入框聚焦时首次 Esc 应仅失焦而非直接跳过问答卡：%+v", resp)
	default:
	}
	h.tester.Key(0, ui.KeyEscape) // 第二次 Esc：已失焦，此时应成功跳过问答卡
	h.settle()
	select {
	case resp := <-askCh:
		var ar statewf.AskUserReply
		_ = json.Unmarshal(resp.Payload, &ar)
		if !ar.Skipped {
			t.Fatalf("首次 Esc 失焦后二次 Esc 应成功跳过问答卡，实际=%+v", ar)
		}
	default:
		t.Fatalf("首次 Esc 失焦后二次 Esc 应提交跳过（不得因 CancelFocus 空操作卡死）")
	}

	// 4c. 独立计划窗属其他会话时，当前会话打开计划绝不得跨会话覆写独立窗。
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{}
	}
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "other-session-id"})
	h.app.turnHost.OpenPlanPanel("other-session-id", "", "会话A旧计划", "", "old")
	otherTab, ok := h.findPanelTab(state.PanelPlan)
	if !ok {
		t.Fatal("应为 other-session-id 打开计划标签")
	}
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, otherTab.ID)
	otherPop := deskwin.FindPanelWindowByTabID(&h.app.desktop.windows, otherTab.ID)
	if otherPop == nil {
		t.Fatal("应弹出 other-session-id 的独立计划窗")
	}
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sess.ID})
	h.app.turnHost.OpenPlanPanel(sess.ID, "", "会话B新计划", "", "## B")
	if got := h.panelTabLabel(otherPop.TabRef); got != "会话A旧计划" {
		t.Fatalf("打开当前会话计划不得跨会话覆写其他会话的独立计划窗：actual=%q", got)
	}
	deskwin.ClosePanelWindow(&h.app.App, &h.app.desktop.windows, otherPop, true)

	// 5. 删除带待审批与 PlanReviews 的会话后同步清理 Approvals 与 PlanReviews，且重置 EnvCard。
	h.app.AgentRuntime.Workflow.PlanReviews["plan-orphan"] = &statewf.PlanReviewState{SessionID: sess.ID, RequestID: "plan-orphan"}
	h.app.MainWindow().EnvCard.ActiveSessionID = sess.ID
	h.app.MainWindow().EnvCard.LastCardHeight = 260
	h.app.DismissApprovalsForSession(sess.ID)
	h.app.AgentRuntime.Workflow.CleanupSession(sess.ID, view.UiKey())
	if len(h.app.AgentRuntime.Approvals) != 0 || h.app.AgentRuntime.Workflow.PlanReviews["plan-orphan"] != nil {
		t.Fatalf("清理会话后 Approvals 与 PlanReviews 均应归零：approvals=%d reviews=%+v", len(h.app.AgentRuntime.Approvals), h.app.AgentRuntime.Workflow.PlanReviews)
	}
}

func TestMergeParityEditQueueItemRestoresInlineChipsAndFileRefs(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.sessions.OpenSession(sess.ID)
	h.settle()

	view := h.app.CurrentView()
	if view == nil {
		t.Fatal("当前会话视图应已就绪")
	}

	// 1. 构造主输入框原有旧图片草稿，随后构造一条带图片和文本文件的排队项。
	dir := t.TempDir()
	notePath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(notePath, []byte("hello queue file"), 0o644); err != nil {
		t.Fatal(err)
	}
	noteAtt, err := deskmedia.LoadFileAttachment(&h.app.App, notePath)
	if err != nil {
		t.Fatalf("加载文本附件失败: %v", err)
	}
	queuedImg := state.PendingAttachment{
		Id: "att-queued-img", Name: "queued.png", Kind: kit.AttachmentKindImage,
		IsImage: true, MediaType: "image/png", MediaPath: "queued.png",
	}
	outText, imgs := deskmedia.ComposeOutgoingPayloadWithQuotes("请处理 【notes.md】 【图片 1】", nil, []state.PendingAttachment{noteAtt, queuedImg})
	fileRefs := state.ExtractFileAttachmentRefs([]state.PendingAttachment{noteAtt, queuedImg})
	h.app.turns.EnqueueToView(view, outText, imgs, fileRefs...)
	if len(view.Queue) != 1 {
		t.Fatalf("应入队 1 条消息，实际 %d", len(view.Queue))
	}
	if view.Queue[0].DisplayText != "请处理 【notes.md】 【图片 1】" {
		t.Fatalf("带附件队列项应剥离围栏块写入 DisplayText，got=%q", view.Queue[0].DisplayText)
	}

	// 预先在草稿放置一张旧图，验证编辑排队项时必须整批替换并重置芯片池，绝不把旧图混绑到【图片 1】。
	h.app.Composer.Attachments = []state.PendingAttachment{{
		Id: "att-stale-old", Name: "old.png", Kind: kit.AttachmentKindImage,
		IsImage: true, MediaType: "image/png", MediaPath: "old.png",
	}}
	h.app.Composer.AttachmentChips.Inserted = map[string]bool{"att-stale-old": true}

	h.app.turns.EditQueueItem(view, view.Queue[0].ID)
	h.settle()

	if strings.Contains(h.app.Composer.Input, "// 附件：") || !strings.Contains(h.app.Composer.Input, "请处理") {
		t.Fatalf("编辑排队项后正文应剥离附件围栏并保留用户正文，got=%q", h.app.Composer.Input)
	}
	if len(h.app.Composer.Attachments) != 2 {
		t.Fatalf("编辑排队项应完整替换而非追加旧附件（期望 2 项），实际=%+v", h.app.Composer.Attachments)
	}
	var gotImg, gotNote *state.PendingAttachment
	for i := range h.app.Composer.Attachments {
		att := &h.app.Composer.Attachments[i]
		if att.MediaPath == "old.png" {
			t.Fatalf("原草稿旧图片不应残留或串台：%+v", h.app.Composer.Attachments)
		}
		if att.IsImage && att.MediaPath == "queued.png" {
			gotImg = att
		}
		if !att.IsImage && att.SourcePath == filepath.Clean(notePath) {
			gotNote = att
		}
	}
	if gotImg == nil || gotImg.Kind != kit.AttachmentKindImage {
		t.Fatalf("排队图片应恢复且保留 Kind=image，actual=%+v", h.app.Composer.Attachments)
	}
	if gotNote == nil || gotNote.TextBody != "hello queue file" {
		t.Fatalf("排队文件附件应恢复 SourcePath 与完整 TextBody，actual=%+v", h.app.Composer.Attachments)
	}
	present := h.app.Composer.ComposerField.PresentChipIDs()
	if len(present) != 2 {
		t.Fatalf("编辑排队项恢复后正文内联芯片应完整重生（期望 2 枚），got=%v", present)
	}
}
