// turnhost_races_test.go 端到端验证多会话并发 Turn 权限隔离、计划批准不污染全局权限与非激活会话动作作用域化。
package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

// scriptedToolModel 按调用轮次先发出单个工具调用、再返回最终文本，用于端到端验证权限审批与计划批准路径。
type scriptedToolModel struct {
	mu       sync.Mutex
	calls    int
	toolName string
	input    json.RawMessage
	finalTxt string
}

func (m *scriptedToolModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *scriptedToolModel) StreamWithOptions(_ context.Context, _ []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.mu.Lock()
	m.calls++
	step := m.calls
	m.mu.Unlock()
	if step == 1 {
		return llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type:  "tool_use",
				ID:    "tc-1",
				Name:  m.toolName,
				Input: m.input,
			}},
			StopReason: llm.StopToolUse,
		}, nil
	}
	if cb.OnText != nil {
		cb.OnText(m.finalTxt)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: m.finalTxt}},
		StopReason: llm.StopDone,
	}, nil
}

func writeProjectPermissionConfig(t *testing.T, dir, permMode string) {
	t.Helper()
	cfgDir := filepath.Join(dir, ".plume")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"permissionMode":"` + permMode + `"}`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentBackgroundTurnUsesTargetWorkspacePermission(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.PermissionMode = string(agent.PermissionAuto)

	projA := t.TempDir()
	projB := t.TempDir()
	// 项目 A 将权限收紧为 ask；项目 B 无收紧（应保持 auto）。
	writeProjectPermissionConfig(t, projA, "ask")

	ctx := context.Background()
	sA, err := h.store.CreateInProject(ctx, "pa", projA)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateInProject(ctx, "pb", projB)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{sA, sB}
	h.app.Views[sA.ID] = &state.SessionView{Id: sA.ID}
	h.app.Views[sB.ID] = &state.SessionView{Id: sB.ID}
	h.app.CurrentID = sA.ID

	// 加载激活会话 A 的项目配置，使 Bus.EffectivePermission() 返回 (ask, tightened=true)。
	sidebarproj.RefreshProjectConfigFor(&h.app.App, &h.app.sidebar.projects, projA)
	h.applyUntil("加载项目 A 配置", func() bool { return h.app.Workspace.ProjectCfgLoaded && h.app.Workspace.ProjectCfgCWD == projA })
	if mode, tight, _ := sidebarproj.EffectivePermission(&h.app.App); mode != agent.PermissionAsk || !tight {
		t.Fatalf("前置条件：激活会话 A 应为收紧态 ask，got mode=%q tight=%v", mode, tight)
	}
	if modeB, tightB, _ := h.app.turns.EffectivePermissionFor(projB); modeB != agent.PermissionAuto || tightB {
		t.Fatalf("EffectivePermissionFor(projB) 应返回未收紧的 auto，got mode=%q tight=%v", modeB, tightB)
	}

	// 在后台会话 B 跑一轮 write 工具：必须按项目 B 的 auto 权限免审批直接写入成功，不受激活会话 A 的 ask 收紧污染。
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &scriptedToolModel{
			toolName: "write",
			input:    []byte(`{"path":"b_out.txt","content":"written-by-b"}`),
			finalTxt: "B 完成写入",
		}
	}
	mdl, ok := h.app.ActiveModel()
	if !ok {
		t.Fatal("需要可用测试模型")
	}
	h.app.turns.StartTurn(h.app.Views[sB.ID], "写文件 B", nil, false, mdl)
	h.applyUntil("后台会话 B 免审批完成写入", func() bool {
		return h.app.Views[sB.ID].Cancel == nil && len(h.app.Views[sB.ID].Messages) >= 2 && h.app.Views[sB.ID].Messages[len(h.app.Views[sB.ID].Messages)-1].Done
	})
	if len(h.app.AgentRuntime.Approvals) != 0 {
		t.Fatalf("项目 B 为 auto 权限时不应触发审批卡（疑似误读了激活会话 A 的 ask 收紧）：approvals=%+v", h.app.AgentRuntime.Approvals)
	}
	got, err := os.ReadFile(filepath.Join(projB, "b_out.txt"))
	if err != nil || string(got) != "written-by-b" {
		t.Fatalf("后台会话 B 写入结果不符：err=%v content=%q", err, string(got))
	}
}

func TestPlanApprovalInBackgroundSessionDoesNotPolluteGlobalPermission(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.PermissionMode = string(agent.PermissionAsk)

	projA := t.TempDir()
	projB := t.TempDir()
	projLocked := t.TempDir()
	writeProjectPermissionConfig(t, projLocked, "ask")

	ctx := context.Background()
	sA, err := h.store.CreateInProject(ctx, "pa", projA)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateInProject(ctx, "pb", projB)
	if err != nil {
		t.Fatal(err)
	}
	sLocked, err := h.store.CreateInProject(ctx, "pc", projLocked)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{sA, sB, sLocked}
	h.app.Views[sA.ID] = &state.SessionView{Id: sA.ID}
	h.app.Views[sB.ID] = &state.SessionView{Id: sB.ID}
	h.app.Views[sLocked.ID] = &state.SessionView{Id: sLocked.ID}
	h.app.CurrentID = sA.ID

	turnhost.SetSessionPlanMode(&h.app.App, sB.ID, true)
	turnhost.SetSessionPlanMode(&h.app.App, sLocked.ID, true)
	h.app.RT.WaitTurns()

	// 1. 后台会话 B 提交计划，用户选择「接受并开启自动批准」(EnableAuto=true)。
	planInput, _ := json.Marshal(map[string]string{
		"title": "会话 B 改造计划",
		"plan":  "## Goal\nG\n## Approach\nA\n## Files\nF\n## Verification\nV\n## Risks\nR",
	})
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &scriptedToolModel{toolName: "submit_plan", input: planInput, finalTxt: "计划已批"}
	}
	mdl, _ := h.app.ActiveModel()
	h.app.turns.StartTurn(h.app.Views[sB.ID], "先出计划", nil, false, mdl)
	var planReqID string
	h.applyUntil("等待会话 B 计划审批卡入队", func() bool {
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa.Req.SessionID == sB.ID && pa.Kind == statewf.RequestKindPlan {
				planReqID = pa.Req.ID
				return true
			}
		}
		return false
	})
	turnhost.ResolvePlanApproval(&h.app.App, &h.app.turnHost, planReqID, statewf.PlanReply{Accept: true, EnableAuto: true})
	h.applyUntil("等待会话 B 计划回合收尾", func() bool {
		return h.app.Views[sB.ID].Cancel == nil
	})

	if h.app.Prefs.PermissionMode != string(agent.PermissionAsk) {
		t.Fatalf("批准后台会话 B 的计划严禁篡改全局 Prefs.PermissionMode：got=%q want=ask", h.app.Prefs.PermissionMode)
	}
	if turnhost.IsSessionPlanMode(&h.app.App, sB.ID) {
		t.Fatal("批准计划后会话 B 应退出计划模式")
	}
	if mode, ok := sessionops.SessionPermissionOverride(&h.app.App, sB.ID); !ok || mode != agent.PermissionAuto {
		t.Fatalf("会话 B 应获得会话级 PermissionAuto 覆写，got mode=%q ok=%v", mode, ok)
	}

	// 2. 验证全局仍是 ask：激活会话 A 执行 write 仍会弹审批卡，而会话 B 下一轮 write 免审批直接成功。
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &scriptedToolModel{
			toolName: "write",
			input:    []byte(`{"path":"next.txt","content":"ok"}`),
			finalTxt: "写入完成",
		}
	}
	h.app.turns.StartTurn(h.app.Views[sB.ID], "按计划写入", nil, false, mdl)
	h.applyUntil("会话 B 后续回合按会话级 auto 免审批写入", func() bool {
		return h.app.Views[sB.ID].Cancel == nil && len(h.app.Views[sB.ID].Messages) >= 4
	})
	if _, err := os.ReadFile(filepath.Join(projB, "next.txt")); err != nil {
		t.Fatalf("会话 B 后续回合应按会话级 auto 写入成功：%v", err)
	}

	h.app.turns.StartTurn(h.app.Views[sA.ID], "会话 A 尝试写入", nil, false, mdl)
	var approvalA string
	h.applyUntil("激活会话 A 仍应保持 ask 并弹出审批卡", func() bool {
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa.Req.SessionID == sA.ID {
				approvalA = pa.Req.ID
				return true
			}
		}
		return false
	})
	chattools.ResolveApproval(&h.app.App, approvalA, agent.DecisionDeny)
	h.applyUntil("等待会话 A 回合结束", func() bool { return h.app.Views[sA.ID].Cancel == nil })

	// 3. 项目配置显式锁定 permissionMode=ask 的会话 sLocked：即使 EnableAuto=true 也不得获得 auto 覆写。
	h.app.NewModel = func(magpie.Gateway, string) agent.Model {
		return &scriptedToolModel{toolName: "submit_plan", input: planInput, finalTxt: "锁定项目已批"}
	}
	h.app.turns.StartTurn(h.app.Views[sLocked.ID], "锁定项目计划", nil, false, mdl)
	var lockedReqID string
	h.applyUntil("等待锁定项目计划审批卡", func() bool {
		for _, pa := range h.app.AgentRuntime.Approvals {
			if pa.Req.SessionID == sLocked.ID && pa.Kind == statewf.RequestKindPlan {
				lockedReqID = pa.Req.ID
				return true
			}
		}
		return false
	})
	turnhost.ResolvePlanApproval(&h.app.App, &h.app.turnHost, lockedReqID, statewf.PlanReply{Accept: true, EnableAuto: true})
	h.applyUntil("等待锁定项目计划回合收尾", func() bool { return h.app.Views[sLocked.ID].Cancel == nil })
	if mode, ok := sessionops.SessionPermissionOverride(&h.app.App, sLocked.ID); ok {
		t.Fatalf("项目配置显式锁定 ask 时不得写入会话级 auto 覆写：mode=%q", mode)
	}

	// 4. 销毁会话 B 后应回收会话级权限覆写。
	h.app.sessions.DisposeSessionView(h.app.Views[sB.ID])
	if _, ok := sessionops.SessionPermissionOverride(&h.app.App, sB.ID); ok {
		t.Fatal("disposeSessionView 后应清理会话级权限覆写")
	}
}

func TestSessionScopedActionsAndQueueEditIsolateActiveSession(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()

	sA, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sA.Model = "magpie/company/a"
	sB.Model = "magpie/company/b"
	_ = h.store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "B 的原问题"}}})
	_ = h.store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "B 的原回答"}}})

	msgA := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Text: "A 的问题", Done: true}
	msgB := &state.ChatMessage{Id: 2, Seq: 0, Mine: true, Text: "B 的原问题", Done: true}
	replyB := &state.ChatMessage{Id: 3, Seq: 1, Mine: false, Text: "B 的原回答", Done: true}

	h.app.Sessions = []session.Summary{sA, sB}
	h.app.Views[sA.ID] = &state.SessionView{Id: sA.ID, Messages: []*state.ChatMessage{msgA}}
	h.app.Views[sB.ID] = &state.SessionView{Id: sB.ID, Messages: []*state.ChatMessage{msgB, replyB}}
	h.app.CurrentID = sA.ID
	h.app.Composer.Input = "A 的活跃草稿"

	// 1. 非激活会话 sB 行内编辑与提交使用 sB 自己的模型（company/b），不污染 sA。
	var usedModelID string
	var mu sync.Mutex
	h.app.NewModel = func(_ magpie.Gateway, modelID string) agent.Model {
		mu.Lock()
		usedModelID = modelID
		mu.Unlock()
		return &scriptedToolModel{toolName: "", finalTxt: "重发完成"}
	}
	paneB := state.NewChatPane("secondary", state.ModeFull)
	paneB.SessionID = sB.ID
	h.app.chat.transcript.BeginInlineEdit(paneB, msgB)
	if !msgB.InlineEditing || msgA.InlineEditing {
		t.Fatalf("BeginInlineEdit 应仅开启 sB 消息编辑态：msgB=%v msgA=%v", msgB.InlineEditing, msgA.InlineEditing)
	}
	msgB.InlineEditDraft = "B 的编辑问题"
	h.app.NewModel = func(_ magpie.Gateway, modelID string) agent.Model {
		mu.Lock()
		usedModelID = modelID
		mu.Unlock()
		return compactStubModel{}
	}
	h.app.chat.transcript.SubmitInlineEdit(paneB, msgB)
	h.applyUntil("等待 sB 编辑重发完成", func() bool {
		v := h.app.Views[sB.ID]
		return !v.Truncating && v.Cancel == nil && len(v.Messages) >= 2 && strings.Contains(v.Messages[0].Text, "B 的编辑问题")
	})
	mu.Lock()
	gotModel := usedModelID
	mu.Unlock()
	if gotModel != "company/b" {
		t.Fatalf("SubmitInlineEditFor 应使用 sB 的模型 company/b 而非 sA 的模型，got=%q", gotModel)
	}

	// 2. 对非激活会话 sB 的排队项调用 editQueueItem：恢复到 sB 的草稿槽，绝不覆写 sA 输入框。
	h.app.turns.EnqueueToView(h.app.Views[sB.ID], "B 的排队内容", nil)
	qid := h.app.Views[sB.ID].Queue[0].ID
	h.app.turns.EditQueueItem(h.app.Views[sB.ID], qid)
	if h.app.Composer.Input != "A 的活跃草稿" || h.app.Composer.PendingDraftSet {
		t.Fatalf("编辑非激活会话 sB 排队项不得污染 sA 输入框：input=%q pendingSet=%v", h.app.Composer.Input, h.app.Composer.PendingDraftSet)
	}
	if h.app.SavedSessionDraft(sB.ID).Text != "B 的排队内容" {
		t.Fatalf("编辑 sB 排队项应写入 sB 专属草稿：got=%+v", h.app.SavedSessionDraft(sB.ID))
	}

	// 3. 非激活会话 sB 调用 RetryLastTurnFor 同样精准命中 sB 及其模型 company/b，不污染 sA。
	mu.Lock()
	usedModelID = ""
	mu.Unlock()
	h.app.desktop.overlays.RetryLastTurn(sB.ID)
	h.applyUntil("等待 sB RetryLastTurnFor 完成", func() bool {
		v := h.app.Views[sB.ID]
		return !v.Truncating && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[len(v.Messages)-1].Done
	})
	mu.Lock()
	gotRetryModel := usedModelID
	mu.Unlock()
	if gotRetryModel != "company/b" {
		t.Fatalf("RetryLastTurnFor(sB) 应使用 sB 的模型 company/b，got=%q", gotRetryModel)
	}

	// 4. 对非激活会话 sB 快捷撤回最后一条消息：恢复草稿至 sB，不污染 sA 输入框与消息。
	lastUserB := h.app.Views[sB.ID].Messages[0]
	h.app.chat.transcript.RequestRevertMessage(paneB, lastUserB, true)
	h.applyUntil("等待 sB 撤回写库完成", func() bool {
		return !h.app.Views[sB.ID].Truncating && len(h.app.Views[sB.ID].Messages) == 0
	})
	if h.app.Composer.Input != "A 的活跃草稿" || h.app.Composer.PendingDraftSet {
		t.Fatalf("撤回非激活会话 sB 不得污染 sA 输入框：input=%q pendingSet=%v", h.app.Composer.Input, h.app.Composer.PendingDraftSet)
	}
	if h.app.SavedSessionDraft(sB.ID).Text != "B 的编辑问题" {
		t.Fatalf("撤回 sB 后草稿应恢复到 sB 专属草稿槽：got=%+v", h.app.SavedSessionDraft(sB.ID))
	}
	if len(h.app.Views[sA.ID].Messages) != 1 {
		t.Fatalf("撤回 sB 不得影响 sA 消息列表：len=%d", len(h.app.Views[sA.ID].Messages))
	}

	// 5. 对非激活会话 sB 执行 ForkAtMessageFor：从 sB 消息分叉新会话而非误从激活会话 sA 分叉。
	_ = h.store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "B 分叉源问题"}}})
	_ = h.store.Append(ctx, sB.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "B 分叉源回答"}}})
	forkReplyB := &state.ChatMessage{Id: 30, Seq: 1, Mine: false, Text: "B 分叉源回答", Done: true}
	h.app.Views[sB.ID].Messages = []*state.ChatMessage{
		{Id: 29, Seq: 0, Mine: true, Text: "B 分叉源问题", Done: true},
		forkReplyB,
	}
	h.app.chat.transcript.ForkAtMessage(paneB, forkReplyB)
	h.applyUntil("等待 sB 分叉完成", func() bool {
		return !h.app.MainWindow().Confirms.ForkingSession && h.app.CurrentID != sA.ID
	})
	forkedID := h.app.CurrentID
	forkedMsgs, err := h.store.Messages(ctx, forkedID)
	if err != nil || len(forkedMsgs) != 2 || !strings.Contains(forkedMsgs[0].Content[0].Text, "B 分叉源问题") {
		t.Fatalf("ForkAtMessageFor(sB) 应复制 sB 的消息而非 sA：err=%v msgs=%+v", err, forkedMsgs)
	}
}

func TestExecuteCompactForNonActiveSessionIgnoresActiveAttachments(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return compactStubModel{} }
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/m1", ProviderID: "magpie", ModelID: "m1", Name: "Model A", ContextTokens: 32_000},
	}

	ctx := context.Background()
	sA, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = h.store.Append(ctx, sB.ID, llm.Message{
			Role:    role,
			Content: []llm.Content{{Type: "text", Text: strings.Repeat("非激活会话历史上下文 ", 350)}},
		})
	}
	h.app.Sessions = []session.Summary{sA, sB}
	h.app.Views[sA.ID] = &state.SessionView{Id: sA.ID}
	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("加载 sB 消息", func() bool {
		v := h.app.Views[sB.ID]
		return v != nil && !v.Loading && len(v.Messages) == 8
	})
	// 切回 sA 并在 sA 挂入附件与引用；对非激活 sB 触发 ExecuteCompactForSession 绝不应因 sA 附件被拒。
	h.app.CurrentID = sA.ID
	h.app.Composer.Attachments = []state.PendingAttachment{{Id: "att-a", Name: "a.txt"}}
	h.app.Composer.Quotes = []state.DraftQuote{{Id: "q-a", Text: "quote A"}}
	cleared := false
	h.app.turns.ExecuteCompactForSession(sB.ID, "后台压缩", func() { cleared = true }, nil)
	if !cleared {
		t.Fatal("非激活会话 sB 自身无附件时，ExecuteCompactForSession 不应因激活会话 sA 的附件被拒")
	}
	h.applyUntil("等待非激活会话 sB 压缩完成", func() bool {
		v := h.app.Views[sB.ID]
		return !v.Compacting && v.ContextEstimate != nil && v.ContextEstimate.Compacted
	})
}
