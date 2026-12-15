package turnctl

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"os"
	"path/filepath"
	turnengine "plume/internal/plugin/engine"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnhost"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/plugin/runtime/extproviders"
)

type stubTitleModel struct{}

func (stubTitleModel) Stream(context.Context, []llm.Message, func(string)) (llm.Message, error) {
	return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopDone}, nil
}

type mockEngineRunner struct {
	mu           sync.Mutex
	pluginID     string
	engineID     string
	bound        map[string]*agent.ToolContext
	unbound      map[string]bool
	runCalls     []pluginapi.EngineTurnRequest
	steerCalls   []pluginapi.EngineTurnSteerRequest
	cancelCalls  []string
	onRun        func(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
	onSteer      func(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (bool, string, error)
	onCancel     func(pluginID, turnID, sessionID, reason string) error
	cancelSignal chan string
	agentReg     *extproviders.AgentRegistry
}

func newMockEngineRunner() *mockEngineRunner {
	reg := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{})
	_, _ = reg.SyncPlugin("demo.engine.plugin", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "runner-main",
		DisplayName: "Coder Engine",
		ModelMode:   pluginapi.EngineModelModeOwnModels,
		Capabilities: pluginapi.EngineCapabilities{
			Compact: true, AutoTitle: true, OneshotText: true, Revert: true, Fork: true,
			Steer: true, CWDCommands: true, MCPBridge: true, ContextEstimate: true,
		},
	}})
	return &mockEngineRunner{
		pluginID:     "demo.engine.plugin",
		engineID:     "runner-main",
		bound:        map[string]*agent.ToolContext{},
		unbound:      map[string]bool{},
		cancelSignal: make(chan string, 4),
		agentReg:     reg,
	}
}

func (m *mockEngineRunner) AgentRegistry() *extproviders.AgentRegistry { return m.agentReg }

func (m *mockEngineRunner) ResolveEngine(agentID string) (string, string, bool) {
	if agentID == "" {
		return "", "", false
	}
	return m.pluginID, m.engineID, true
}
func (m *mockEngineRunner) BindTurnToolContext(turnID, _, _ string, _ uint64, tc *agent.ToolContext) {
	m.mu.Lock()
	m.bound[turnID] = tc
	m.mu.Unlock()
}
func (m *mockEngineRunner) UnbindTurnToolContext(turnID string) {
	m.mu.Lock()
	delete(m.bound, turnID)
	m.unbound[turnID] = true
	m.mu.Unlock()
}
func (m *mockEngineRunner) boundContext(turnID string) *agent.ToolContext {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bound[turnID]
}
func (m *mockEngineRunner) wasUnbound(turnID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.unbound[turnID] && m.bound[turnID] == nil
}

func (m *mockEngineRunner) RunEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	if req.Action == "title" {
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	m.mu.Lock()
	m.runCalls = append(m.runCalls, req)
	fn := m.onRun
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req, onEvent)
	}
	return pluginapi.EngineTurnResult{StopReason: "done"}, nil
}

func (m *mockEngineRunner) SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (bool, string, error) {
	m.mu.Lock()
	m.steerCalls = append(m.steerCalls, req)
	fn := m.onSteer
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req)
	}
	return false, "unsupported", nil
}

func (m *mockEngineRunner) CancelEngineTurn(pluginID, turnID, sessionID, reason string) error {
	m.mu.Lock()
	m.cancelCalls = append(m.cancelCalls, turnID+":"+reason)
	fn := m.onCancel
	m.mu.Unlock()
	select {
	case m.cancelSignal <- turnID + ":" + reason:
	default:
	}
	if fn != nil {
		return fn(pluginID, turnID, sessionID, reason)
	}
	return nil
}

func newEngineTestHarness(t *testing.T, runner turnengine.Runner) (*Controller, *sessionctl.Controller, *state.App, *session.Store, chan func(), state.ComposerModel) {
	t.Helper()
	dir := t.TempDir()
	st, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	updates := make(chan func(), 256)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Store:    st,
		Dispatch: func(fn func()) { updates <- fn },
	})
	if rt.Agent == nil {
		rt.Agent = agent.NewKernel(st, agent.NewRegistry())
	}
	t.Cleanup(func() { rt.Close(2*time.Second, nil, nil) })

	engModel := state.ComposerModel{
		Id: "eng-prov/coder-v1", ProviderID: "eng-prov", ModelID: "coder-v1", Name: "Coder Engine",
		Provider: "External Engine", ContextTokens: 128000, SupportsThinking: true, SupportsTools: true,
		AgentID: "eng-prov", PluginID: "demo.engine.plugin", ManagedBy: "demo.engine.plugin",
		EngineModelMode: pluginapi.EngineModelModeOwnModels,
		EngineCaps:      pluginapi.EngineCapabilities{Compact: true, AutoTitle: true, OneshotText: true, Revert: true, Fork: true, Steer: true, CWDCommands: true, MCPBridge: true, ContextEstimate: true},
	}
	a := &state.App{
		RT: rt, DataDir: dir, NewModel: func(magpie.Gateway, string) agent.Model { return stubTitleModel{} },
		Prefs: state.DefaultPreferences(), Models: []state.ComposerModel{engModel},
		Views: map[string]*state.SessionView{}, History: []string{""},
	}
	sc := sessionctl.New(a)
	tc := New(a, sc)
	tc.EngineRunner = runner
	tc.SidebarSess = &sidebarsess.Host{AllDisplayProviders: func() []llm.ProviderConfig { return a.Providers }}
	tc.TurnHost = &turnhost.Host{
		TurnOps: turnhost.TurnOps{
			CreateTurnModel: func(state.ComposerModel) agent.Model { return stubTitleModel{} },
		},
	}
	return tc, sc, a, st, updates, engModel
}

func waitCond(t *testing.T, updates chan func(), desc string, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatalf("等待超时: %s", desc)
		}
	}
}

func drainUpdates(updates chan func()) {
	for {
		select {
		case fn := <-updates:
			fn()
		default:
			return
		}
	}
}

func TestPluginEngineFullStreamingAndSQLiteReplay(t *testing.T) {
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, pluginID string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if pluginID != "demo.engine.plugin" || req.EngineID != "runner-main" || req.ModelID != "coder-v1" {
			t.Errorf("引擎路由参数不匹配: plugin=%q engine=%q model=%q", pluginID, req.EngineID, req.ModelID)
		}
		emit(pluginapi.EngineTurnEvent{Kind: "thinking", Text: "先分析"})
		emit(pluginapi.EngineTurnEvent{Kind: "thinking", Text: "依赖关系"})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_use_start", ToolCallID: "call-1", ToolName: "read"})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_use_delta", ToolCallID: "call-1", Text: `{"path":"main.go"}`})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-1", ToolName: "read", ToolInput: json.RawMessage(`{"path":"main.go"}`)})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_output_delta", ToolCallID: "call-1", ToolOutput: "package main\n"})
		emit(pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-1", ToolName: "read", ToolOutput: "package main\nfunc main(){}", IsError: false})
		emit(pluginapi.EngineTurnEvent{Kind: "retry", Attempt: 1, MaxAttempts: 3, RetryAfterMs: 1200, Text: "temporary busy"})
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 12345, WindowTokens: 128000})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已完成分析，"})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "一切正常。"})
		return pluginapi.EngineTurnResult{
			StopReason: "done", InputTokens: 1000, OutputTokens: 250, CacheReadTokens: 400, CacheWriteTokens: 50,
		}, nil
	}

	tc, sc, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "请帮我检查 main.go", nil, false, engModel)
	waitCond(t, updates, "外部引擎单轮完成", func() bool {
		return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
	})

	userMsg, toolStep, reply := view.Messages[0], view.Messages[1], view.Messages[2]
	if userMsg.Seq != 0 || toolStep.Seq != 1 || reply.Seq != 3 {
		t.Fatalf("消息序号落库异常: userSeq=%d toolStepSeq=%d replySeq=%d", userMsg.Seq, toolStep.Seq, reply.Seq)
	}
	if toolStep.Thinking != "先分析依赖关系" || toolStep.Text != "" || reply.Text != "已完成分析，一切正常。" || len(reply.ToolCalls) != 0 {
		t.Fatalf("流式思考或正文分步不一致: toolStep=(thinking=%q text=%q) reply=(text=%q tools=%d)", toolStep.Thinking, toolStep.Text, reply.Text, len(reply.ToolCalls))
	}
	if len(toolStep.ToolCalls) != 1 || toolStep.ToolCalls[0].Id != "call-1" || !toolStep.ToolCalls[0].Done || toolStep.ToolCalls[0].Result != "package main\nfunc main(){}" {
		t.Fatalf("工具卡状态异常: %+v", toolStep.ToolCalls)
	}
	if reply.Usage == nil || reply.Usage.Input != 1000 || reply.Usage.Output != 250 || reply.Usage.CacheRead != 400 || reply.Usage.CacheWrite != 50 || reply.Usage.Total != 1700 {
		t.Fatalf("Token 用量汇总异常: %+v", reply.Usage)
	}
	if view.ContextEstimate == nil || view.ContextEstimate.Messages != 12345 {
		t.Fatalf("上下文水位未更新: %+v", view.ContextEstimate)
	}

	// 验证 SQLite 持久化记录与重新加载会话回放一致：user -> assistant(thinking+tool_use) -> tool_result -> assistant(text)。
	stored, err := st.Messages(context.Background(), sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 4 || stored[0].Role != llm.RoleUser || stored[1].Role != llm.RoleAssistant || !stored[2].IsToolResultOnly() || stored[3].Role != llm.RoleAssistant {
		t.Fatalf("SQLite 持久化记录结构不符: len=%d", len(stored))
	}
	delete(a.Views, sum.ID)
	sc.ShowSession(sum.ID)
	waitCond(t, updates, "重开会话回放完成", func() bool {
		v := a.Views[sum.ID]
		return v != nil && !v.Loading
	})
	reloaded := a.Views[sum.ID]
	if len(reloaded.Messages) != 3 {
		t.Fatalf("回放消息数不符: got=%d", len(reloaded.Messages))
	}
	rTools, rReply := reloaded.Messages[1], reloaded.Messages[2]
	if rTools.Thinking != "先分析依赖关系" || len(rTools.ToolCalls) != 1 || rTools.ToolCalls[0].Result != "package main\nfunc main(){}" || rReply.Text != "已完成分析，一切正常。" || len(rReply.ToolCalls) != 0 {
		t.Fatalf("重开会话回放内容不完整: toolStep=(thinking=%q tools=%+v) reply=(text=%q tools=%+v)", rTools.Thinking, rTools.ToolCalls, rReply.Text, rReply.ToolCalls)
	}
	if reloaded.LastStop != nil {
		t.Fatalf("正常完成会话回放不应出现异常停机标记: %+v", reloaded.LastStop)
	}
}

func TestPluginEngineToolContextApprovalAndHumanBinding(t *testing.T) {
	runner := newMockEngineRunner()
	var (
		capturedTurnID  string
		gotApprovalReq  agent.ApprovalRequest
		gotApproved     bool
		gotHumanReq     workflow.HumanRequest
		gotHumanPayload string
	)
	runner.onRun = func(ctx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		capturedTurnID = req.TurnID
		bound := runner.boundContext(req.TurnID)
		if bound == nil {
			t.Fatal("RunEngineTurn 期间未绑定 ToolContext")
		}
		if bound.SessionID != req.SessionID || bound.CallID != req.TurnID || !bound.EffectiveReadOnly || bound.Scope.CWD != "/tmp/demo-ws" {
			t.Fatalf("ToolContext 字段绑定不完整: %+v", bound)
		}
		approved, err := bound.Approve(ctx, agent.ApprovalRequest{
			ToolName:    "shell",
			Title:       "允许运行检查命令",
			Summary:     "git status",
			Reason:      "查看当前改动状态",
			Subject:     "git-status",
			Plugin:      "demo.engine.plugin",
			AllowAlways: true,
		})
		if err != nil {
			t.Fatalf("Approve 返回错误: %v", err)
		}
		gotApproved = approved
		hResp, err := bound.AskHuman(ctx, workflow.HumanRequest{
			Kind:    workflow.HumanKindQuestion,
			Title:   "选择目标环境",
			Payload: json.RawMessage(`{"options":["staging","prod"]}`),
		})
		if err != nil {
			t.Fatalf("AskHuman 返回错误: %v", err)
		}
		gotHumanPayload = string(hResp.Payload)
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "审批与提问已完成"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID:  sum.ID,
		Text:       "请执行检查",
		Scope:      workspace.Scope{CWD: "/tmp/demo-ws"},
		Permission: agent.PermissionAsk,
		Prompt:     agent.PromptConfig{ReadOnly: true},
		Approver: func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			gotApprovalReq = req
			return agent.DecisionAlwaysAllow, nil
		},
		HumanRequester: func(_ context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
			gotHumanReq = req
			return workflow.HumanResponse{Payload: json.RawMessage(`{"answer":"staging"}`)}, nil
		},
	}, engModel, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("runPluginEngineTurn 失败: %v", err)
	}
	if !gotApproved || gotApprovalReq.Reason != "查看当前改动状态" || !gotApprovalReq.AllowAlways {
		t.Fatalf("审批卡字段未完整透传: approved=%v req=%+v", gotApproved, gotApprovalReq)
	}
	if gotHumanReq.Title != "选择目标环境" || gotHumanPayload != `{"answer":"staging"}` {
		t.Fatalf("提问卡交互未完整透传: req=%+v payload=%q", gotHumanReq, gotHumanPayload)
	}
	if capturedTurnID == "" || !runner.wasUnbound(capturedTurnID) {
		t.Fatalf("轮次结束后必须自动 UnbindTurnToolContext: turnID=%q", capturedTurnID)
	}
	if res.Reply.Text() != "审批与提问已完成" {
		t.Fatalf("终态兜底正文未写回: %q", res.Reply.Text())
	}
}

func TestPluginEngineLiveSteerAcceptedAndFallback(t *testing.T) {
	t.Run("accepted_removes_from_queue_without_duplicate_turn", func(t *testing.T) {
		runner := newMockEngineRunner()
		started := make(chan struct{})
		release := make(chan struct{})
		steerCalled := make(chan pluginapi.EngineTurnSteerRequest, 1)
		var runCount atomic.Int32
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			runCount.Add(1)
			close(started)
			<-release
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "已融合插话完成"}, nil
		}
		runner.onSteer = func(_ context.Context, _ string, req pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			steerCalled <- req
			return true, "accepted", nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "实现功能 A", nil, false, engModel)
		<-started

		tc.EnqueueSteeredToView(view, "顺便补上边界测试", nil)
		select {
		case sReq := <-steerCalled:
			if sReq.SessionID != sum.ID || sReq.EngineID != "runner-main" || sReq.Text != "顺便补上边界测试" {
				t.Fatalf("SteerEngineTurn 参数不匹配: %+v", sReq)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待 SteerEngineTurn 调用超时")
		}

		waitCond(t, updates, "受理插话后自动出队", func() bool { return len(view.Queue) == 0 })
		a.RT.FlushDB()
		persisted, err := st.ListQueue(context.Background(), sum.ID)
		if err != nil || len(persisted) != 0 {
			t.Fatalf("受理插话后 SQLite 队列应清空: len=%d err=%v", len(persisted), err)
		}

		close(release)
		waitCond(t, updates, "首轮结束", func() bool { return view.Cancel == nil })
		drainUpdates(updates)
		if runCount.Load() != 1 {
			t.Fatalf("已受理的插话不应在轮末重复启动新轮: runCount=%d", runCount.Load())
		}
	})

	t.Run("rejected_or_error_falls_back_to_queue_and_runs_next", func(t *testing.T) {
		runner := newMockEngineRunner()
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		steerDone := make(chan struct{}, 2)
		var (
			mu       sync.Mutex
			runTexts []string
			runCount atomic.Int32
		)
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			n := runCount.Add(1)
			mu.Lock()
			runTexts = append(runTexts, req.Text)
			mu.Unlock()
			if n == 1 {
				close(firstStarted)
				<-releaseFirst
				return pluginapi.EngineTurnResult{StopReason: "done", Text: "第一轮完成"}, nil
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "续发完成"}, nil
		}
		var steerAttempts atomic.Int32
		runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
			defer func() { steerDone <- struct{}{} }()
			if steerAttempts.Add(1) == 1 {
				return false, "not supported", nil
			}
			return false, "", errors.New("rpc unavailable")
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "第一轮任务", nil, false, engModel)
		<-firstStarted

		// 先入普通队列再提升为插话，覆盖 PromoteQueueItemToSteer + 拒绝回落路径。
		tc.EnqueueToView(view, "回落续发任务", nil)
		itemID := view.Queue[0].ID
		tc.PromoteQueueItemToSteer(view, itemID)
		select {
		case <-steerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("等待 Promote 触发 Steer 超时")
		}
		// 再触发一次报错的直接插话，确认同样保留在队列中。
		tc.EnqueueSteeredToView(view, "报错回落项", nil)
		select {
		case <-steerDone:
		case <-time.After(3 * time.Second):
			t.Fatal("等待 EnqueueSteered 触发 Steer 超时")
		}
		drainUpdates(updates)
		if len(view.Queue) != 2 {
			t.Fatalf("插话被拒绝或报错后应保留在队列中，实际 len=%d", len(view.Queue))
		}

		close(releaseFirst)
		waitCond(t, updates, "全部队列续发完成", func() bool {
			return runCount.Load() == 3 && view.Cancel == nil && len(view.Queue) == 0
		})
		mu.Lock()
		gotTexts := append([]string(nil), runTexts...)
		mu.Unlock()
		if len(gotTexts) != 3 || gotTexts[1] != "回落续发任务" || gotTexts[2] != "报错回落项" {
			t.Fatalf("轮末自动续发顺序不符: got=%v", gotTexts)
		}
	})
}

func TestPluginEngineCancelBeforeFirstTokenSkipsEmptyAssistant(t *testing.T) {
	runner := newMockEngineRunner()
	started := make(chan struct{})
	runner.onRun = func(ctx context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		close(started)
		<-ctx.Done()
		return pluginapi.EngineTurnResult{StopReason: "aborted"}, ctx.Err()
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "准备中止的请求", nil, false, engModel)
	<-started
	tc.StopSession(sum.ID)

	select {
	case sig := <-runner.cancelSignal:
		if sig == "" {
			t.Fatal("CancelEngineTurn 应收到有效取消信号")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后应立即触发 CancelEngineTurn")
	}

	waitCond(t, updates, "中止轮次收尾完成", func() bool {
		return view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done
	})
	reply := view.Messages[1]
	if !reply.Stopped || reply.Failed != "" {
		t.Fatalf("取消轮次应标记 Stopped 且无 Failed 报错: stopped=%v failed=%q", reply.Stopped, reply.Failed)
	}
	if view.LastStop == nil || view.LastStop.Reason != session.StopReasonAborted {
		t.Fatalf("LastStop 应为 aborted: %+v", view.LastStop)
	}
	stored, err := st.Messages(context.Background(), sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Role != llm.RoleUser {
		t.Fatalf("首字前取消不得落空白助手消息，实际 SQLite 记录数=%d", len(stored))
	}
}

func TestPluginEngineErrorStopReasonPersistsFailure(t *testing.T) {
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "upstream engine crashed"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{SessionID: sum.ID, Text: "触发错误"}, engModel, agent.TurnCallbacks{})
	if err == nil || err.Error() != "upstream engine crashed" {
		t.Fatalf("StopReason=error 且 err==nil 时必须返回错误: got=%v", err)
	}
	if res.Stop.Reason != session.StopReasonError || res.Stop.Error != "upstream engine crashed" {
		t.Fatalf("TurnStop 错误状态异常: %+v", res.Stop)
	}
	ctxRec, err := st.Context(context.Background(), sum.ID)
	if err != nil || ctxRec.Stop == nil || ctxRec.Stop.Reason != session.StopReasonError {
		t.Fatalf("错误 TurnStop 必须持久化到 SQLite: stop=%+v err=%v", ctxRec.Stop, err)
	}
}

func TestPluginEngineSkipsAutoTitleAndIdleCompaction(t *testing.T) {
	runner := newMockEngineRunner()
	tc, _, a, _, _, engModel := newEngineTestHarness(t, runner)
	fastModel := state.ComposerModel{Id: "p/fast", ProviderID: "p", ModelID: "fast", Name: "Fast"}
	a.Models = []state.ComposerModel{engModel, fastModel}
	var providerModelCalls atomic.Int32
	a.NewProviderModel = func(m state.ComposerModel) agent.Model {
		providerModelCalls.Add(1)
		return stubTitleModel{}
	}

	longText := "请帮我详细排查这套外部插件执行引擎在长对话中的消息持久化行为"
	// 1. 主模型为插件引擎且未设独立标题模型：跳过自动起标题且不构造 HTTP 客户端。
	a.Prefs.TitleModel = ""
	if mdl, _, _, _, ok := tc.ResolveAutoTitleTarget("", longText, engModel); ok || mdl != nil {
		t.Fatalf("主模型为插件引擎时应跳过自动起标题: ok=%v mdl=%v", ok, mdl)
	}
	// 2. 独立标题模型指向插件引擎：同样跳过。
	a.Prefs.TitleModel = engModel.Id
	if mdl, _, _, _, ok := tc.ResolveAutoTitleTarget("", longText, fastModel); ok || mdl != nil {
		t.Fatalf("独立标题模型为插件引擎时应跳过自动起标题: ok=%v mdl=%v", ok, mdl)
	}
	if providerModelCalls.Load() != 0 {
		t.Fatalf("跳过插件引擎标题时不得调用 CreateTurnModel: calls=%d", providerModelCalls.Load())
	}
	// 3. 独立标题模型为常规模型时仍正常放行。
	a.Prefs.TitleModel = fastModel.Id
	if _, _, mid, _, ok := tc.ResolveAutoTitleTarget("", longText, engModel); !ok || mid != "fast" {
		t.Fatalf("常规独立标题模型应正常解析: ok=%v mid=%q", ok, mid)
	}

	// 4. ScheduleIdleCompactionForView 对插件引擎模型安全跳过，不进入压缩也不构造 HTTP 客户端。
	providerModelCalls.Store(0)
	msgs := make([]*state.ChatMessage, 8)
	for i := range msgs {
		msgs[i] = &state.ChatMessage{Id: i + 1, Text: "m"}
	}
	view := &state.SessionView{
		Id:              "sess-idle-eng",
		Messages:        msgs,
		ContextEstimate: &session.ContextEstimate{Messages: 120000},
	}
	a.Sessions = []session.Summary{{ID: view.Id, Model: engModel.Id}}
	tc.ScheduleIdleCompactionForView(view)
	if view.Compacting || providerModelCalls.Load() != 0 {
		t.Fatalf("插件引擎会话应跳过空闲压缩: compacting=%v calls=%d", view.Compacting, providerModelCalls.Load())
	}
}

func TestPluginEngineHookSessionReadOnlyAndMediaResolution(t *testing.T) {
	runner := newMockEngineRunner()
	var (
		gotReq        pluginapi.EngineTurnRequest
		boundReadOnly bool
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotReq = req
		if bound := runner.boundContext(req.TurnID); bound != nil {
			boundReadOnly = bound.EffectiveReadOnly
		}
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "checked"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 注册模拟只读子智能体角色的 SessionReadOnly 钩子，确认即便 req.Prompt.ReadOnly=false 也会收紧为只读。
	a.RT.Agent.Registry().RegisterHook(agent.Hook{
		Name:            "test.subagent.ro",
		SessionReadOnly: func(sid string) bool { return sid == sum.ID },
	})

	mediaDir := filepath.Join(a.DataDir, "session-media")
	_, err = tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID,
		Text:      "检查截图",
		Options:   llm.StreamOptions{MediaDir: mediaDir},
		Attachments: []llm.Content{
			{Type: "image", Path: "clip123.png", MediaType: "image/png", Name: "screenshot.png"},
			{Type: "image", Path: filepath.Join(mediaDir, "local456.jpg"), SourcePath: "/tmp/orig.jpg", MediaType: "image/jpeg", Name: "photo.jpg"},
		},
		FileRefs: []llm.FileAttachment{
			{Path: "/workspace/README.md", MediaType: "text/markdown", Name: "README.md"},
		},
	}, engModel, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("runPluginEngineTurn failed: %v", err)
	}
	if !gotReq.ReadOnly || !boundReadOnly {
		t.Fatalf("Hook.SessionReadOnly 未强制收紧只读态: req.ReadOnly=%v boundReadOnly=%v", gotReq.ReadOnly, boundReadOnly)
	}
	if len(gotReq.Attachments) != 3 {
		t.Fatalf("附件数量不符: %+v", gotReq.Attachments)
	}
	if gotReq.Attachments[0].URI != filepath.Join(mediaDir, "clip123.png") || gotReq.Attachments[0].MediaURI != "media://_session/clip123.png" {
		t.Fatalf("剪贴板相对路径未正确解析: %+v", gotReq.Attachments[0])
	}
	if gotReq.Attachments[1].URI != filepath.Join(mediaDir, "local456.jpg") || gotReq.Attachments[1].MediaURI != "media://_session/local456.jpg" {
		t.Fatalf("session-media 绝对路径未补齐 MediaURI: %+v", gotReq.Attachments[1])
	}
	if gotReq.Attachments[2].URI != "/workspace/README.md" || gotReq.Attachments[2].MediaURI != "" {
		t.Fatalf("普通工作区文件附件不应带 _session MediaURI: %+v", gotReq.Attachments[2])
	}
}

func TestPluginEngineToolDoneDiffPreviewAndNonGitSnapshot(t *testing.T) {
	ws := t.TempDir()
	targetFile := filepath.Join(ws, "notes.txt")
	if err := os.WriteFile(targetFile, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		emit(pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-diff", ToolName: "edit", ToolInput: json.RawMessage(`{"path":"notes.txt"}`)})
		if err := os.WriteFile(filepath.Join(req.CWD, "notes.txt"), []byte("after\n"), 0o644); err != nil {
			return pluginapi.EngineTurnResult{}, err
		}
		emit(pluginapi.EngineTurnEvent{
			Kind:       "tool_done",
			ToolCallID: "call-diff",
			ToolName:   "edit",
			ToolOutput: "updated notes.txt",
			DiffPath:   "notes.txt",
			DiffOld:    "before\n",
			DiffNew:    "after\n",
		})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已更新 notes.txt"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sum, err := st.CreateInProject(context.Background(), "proj-nongit", ws)
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{sum}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "请修改 notes.txt", nil, false, engModel)
	waitCond(t, updates, "非 Git Diff 工具回合完成", func() bool {
		return view.Cancel == nil && len(view.Messages) == 3 && view.Messages[2].Done
	})
	drainUpdates(updates)

	if len(view.Messages[1].ToolCalls) != 1 {
		t.Fatalf("期望工具步含 1 条工具调用记录，got=%+v", view.Messages[1].ToolCalls)
	}
	gotTool := view.Messages[1].ToolCalls[0]
	if gotTool.DiffPath != "notes.txt" || gotTool.DiffOld != "before\n" || gotTool.DiffNew != "after\n" {
		t.Fatalf("OnToolDone 未透传 Diff 字段: %+v", gotTool)
	}
	if gotTool.DiffAdded != 1 || gotTool.DiffRemoved != 1 {
		t.Fatalf("行内 Diff 增删计数异常: added=%d removed=%d", gotTool.DiffAdded, gotTool.DiffRemoved)
	}
	replyStep := view.Messages[2]
	if len(replyStep.ToolCalls) != 0 || replyStep.FileChanges == nil || len(replyStep.FileChanges.IDs) != 1 {
		t.Fatalf("非 Git 目录应基于 DiffPath 在最终步 FileChanges 记录 1 条可撤回快照且不污染 ToolCalls: tools=%+v fc=%+v", replyStep.ToolCalls, replyStep.FileChanges)
	}

	stored, err := st.Messages(context.Background(), sum.ID)
	if err != nil || len(stored) != 4 {
		t.Fatalf("读取持久化消息失败: len=%d err=%v", len(stored), err)
	}
	resBlock := stored[2].Content[0]
	if resBlock.DiffPath != "notes.txt" || resBlock.DiffOld != "before\n" || resBlock.DiffNew != "after\n" {
		t.Fatalf("SQLite 持久化的 tool_result 缺少 Diff: %+v", resBlock)
	}
	if stored[3].FileChanges == nil || len(stored[3].FileChanges.IDs) != 1 {
		t.Fatalf("SQLite 持久化的最终步缺少 FileChanges: %+v", stored[3].FileChanges)
	}
	if _, err := a.RT.Data.FileChanges.UndoFiles(sum.ID, ws, stored[3].FileChanges.IDs, nil); err != nil {
		t.Fatalf("非 Git Diff 快照 UndoFiles 失败: %v", err)
	}
	if raw, err := os.ReadFile(targetFile); err != nil || string(raw) != "before\n" {
		t.Fatalf("UndoFiles 后文件未还原: got=%q err=%v", string(raw), err)
	}
}

func TestPluginEngineContextEstimateWindowTokensAndPersistence(t *testing.T) {
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 4096})
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", WindowTokens: 1048576})
		emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 8192})
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "1M 窗口估算已回报"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	var seenEstimates []session.ContextEstimate
	_, err = tc.runPluginEngineTurn(context.Background(), st, a.RT.Agent, agent.TurnRequest{
		SessionID: sum.ID, Text: "测试 1M 上下文估算",
	}, engModel, agent.TurnCallbacks{
		OnContextEstimate: func(est session.ContextEstimate) {
			seenEstimates = append(seenEstimates, est)
		},
	})
	if err != nil {
		t.Fatalf("runPluginEngineTurn 失败: %v", err)
	}
	if len(seenEstimates) != 3 {
		t.Fatalf("期望收到 3 次 OnContextEstimate，got=%+v", seenEstimates)
	}
	if seenEstimates[1].Messages != 4096 || seenEstimates[1].WindowTokens != 1048576 {
		t.Fatalf("仅更新 WindowTokens 时应保留既有 Messages: got=%+v", seenEstimates[1])
	}
	if seenEstimates[2].Messages != 8192 || seenEstimates[2].WindowTokens != 1048576 {
		t.Fatalf("后续仅更新 UsedTokens 时应保留既有 WindowTokens: got=%+v", seenEstimates[2])
	}
	ctxRec, err := st.Context(context.Background(), sum.ID)
	if err != nil || ctxRec.Estimate == nil || ctxRec.Estimate.Messages != 8192 || ctxRec.Estimate.WindowTokens != 1048576 {
		t.Fatalf("SQLite 持久化 ContextEstimate.WindowTokens 异常: rec=%+v err=%v", ctxRec.Estimate, err)
	}
	drainUpdates(updates)
}

func TestPluginEngineStreamedSessionTitleRespectsTitleEdited(t *testing.T) {
	t.Run("updates_title_when_not_manually_edited", func(t *testing.T) {
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "session_title", Text: "  修复外部引擎Diff预览  "})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已完成"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "请帮我修复 Diff 预览", nil, false, engModel)
		waitCond(t, updates, "流式 session_title 更新侧边栏与完成回合", func() bool {
			cur, ok := a.FindSession(sum.ID)
			return view.Cancel == nil && ok && cur.Title == "修复外部引擎Diff预览"
		})
		got, err := st.Get(ctx, sum.ID)
		if err != nil || got.Title != "修复外部引擎Diff预览" || got.TitleEdited {
			t.Fatalf("SQLite 自动标题落盘异常: %+v err=%v", got, err)
		}
	})

	t.Run("does_not_overwrite_when_title_edited", func(t *testing.T) {
		runner := newMockEngineRunner()
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "session_title", Text: "外部引擎推送的新标题"})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "已完成"})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		renamed, err := st.Rename(ctx, sum.ID, "手工固定标题")
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{renamed}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		tc.StartTurn(view, "继续执行", nil, false, engModel)
		waitCond(t, updates, "受保护标题回合完成", func() bool {
			return view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done
		})
		drainUpdates(updates)
		got, err := st.Get(ctx, sum.ID)
		if err != nil || got.Title != "手工固定标题" || !got.TitleEdited {
			t.Fatalf("TitleEdited==true 时 SQLite 标题不得被覆盖: %+v err=%v", got, err)
		}
		if cur, ok := a.FindSession(sum.ID); !ok || cur.Title != "手工固定标题" {
			t.Fatalf("TitleEdited==true 时侧边栏标题不得被覆盖: %+v", cur)
		}
	})
}

func TestPluginEngineMarkSessionResetConsumedOnceAndPreservedOnImmediateFailure(t *testing.T) {
	runner := newMockActionResetEngineRunner()
	var seenResets []bool
	attempt := 0
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		attempt++
		seenResets = append(seenResets, req.ResetSession)
		if attempt == 1 {
			return pluginapi.EngineTurnResult{}, errors.New("rpc transport unavailable")
		}
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}

	tc, _, a, st, _, engModel := newEngineTestHarness(t, runner)
	ctx := context.Background()
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tc.MarkEngineSessionReset(ctx, sum.ID)

	if _, err := tc.runPluginEngineTurn(ctx, st, a.RT.Agent, agent.TurnRequest{SessionID: sum.ID, Text: "首次失败"}, engModel, agent.TurnCallbacks{}); err == nil {
		t.Fatal("首次模拟传输失败应返回错误")
	}
	if _, err := tc.runPluginEngineTurn(ctx, st, a.RT.Agent, agent.TurnRequest{SessionID: sum.ID, Text: "重试成功"}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("第二次重试应成功: %v", err)
	}
	if _, err := tc.runPluginEngineTurn(ctx, st, a.RT.Agent, agent.TurnRequest{SessionID: sum.ID, Text: "后续普通回合"}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("第三次普通回合应成功: %v", err)
	}
	if len(seenResets) != 3 || !seenResets[0] || !seenResets[1] || seenResets[2] {
		t.Fatalf("ResetSession 应在零活动失败时保留、成功消费 1 次后归零: got=%v", seenResets)
	}
}

func TestPluginEngineInterruptedPrevInjectsNoticeAndScheduleIdleCompactionUsesPricingTier(t *testing.T) {
	runner := newMockEngineRunner()
	var gotSysAppend string
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotSysAppend = req.SystemPromptAppend
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	ctx := context.Background()
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 1. PluginTurnEngine 收到 InterruptedPrev=true 时向外部引擎追加中断说明。
	if _, err := tc.runPluginEngineTurn(ctx, st, a.RT.Agent, agent.TurnRequest{
		SessionID:       sum.ID,
		Text:            "立刻改做另一件事",
		InterruptedPrev: true,
	}, engModel, agent.TurnCallbacks{}); err != nil {
		t.Fatalf("插件引擎执行失败: %v", err)
	}
	if !strings.Contains(gotSysAppend, agent.InterruptedTurnNotice) {
		t.Fatalf("InterruptedPrev=true 时插件引擎 SystemPromptAppend 应包含中断说明，got=%q", gotSysAppend)
	}

	// 2. ScheduleIdleCompactionForView 按阶梯定价边界判断是否触发空闲压缩。
	tierModel := state.ComposerModel{
		Id:            "p/big-tier",
		ProviderID:    "p",
		ModelID:       "big-tier",
		Name:          "BigTier",
		ContextTokens: 1_000_000,
	}
	a.Models = []state.ComposerModel{tierModel}
	var displayProviders []llm.ProviderConfig
	tc.SidebarSess = &sidebarsess.Host{
		AllDisplayProviders: func() []llm.ProviderConfig { return displayProviders },
	}
	var compactCalls atomic.Int32
	a.NewProviderModel = func(state.ComposerModel) agent.Model {
		compactCalls.Add(1)
		return stubTitleModel{}
	}

	s2, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	msgs := make([]*state.ChatMessage, 8)
	now := time.Now()
	for i := range msgs {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = st.Append(ctx, s2.ID, llm.Message{
			Role:      role,
			Content:   []llm.Content{{Type: "text", Text: strings.Repeat("阶梯边界验证 ", 600)}},
			Timestamp: now.Add(time.Duration(i-15) * time.Second).UnixMilli(),
		})
		msgs[i] = &state.ChatMessage{Id: i + 1, Text: "m", Done: true, FinishedAt: now.Add(-15 * time.Second)}
	}
	view := &state.SessionView{
		Id:              s2.ID,
		Messages:        msgs,
		ContextEstimate: &session.ContextEstimate{Messages: 140_000},
	}
	a.Sessions = []session.Summary{{ID: s2.ID, Model: tierModel.Id}}
	a.Views[s2.ID] = view

	// 无阶梯定价时 140k < 75% * 1M，不应调度空闲压缩。
	tc.ScheduleIdleCompactionForView(view)
	drainUpdates(updates)
	if view.Compacting || compactCalls.Load() != 0 {
		t.Fatalf("无阶梯定价的 1M 模型在 140k 不应触发空闲压缩: compacting=%v calls=%d", view.Compacting, compactCalls.Load())
	}

	// 接入 200k 阶梯定价后，140k 跨过分档阈值，应经 ScheduleIdleCompactionForView 成功调度。
	displayProviders = []llm.ProviderConfig{{
		ID: "p",
		Models: []llm.ProviderModel{{
			ModelID: "big-tier",
			Pricing: &llm.ModelPricing{
				Input: 3, Output: 15,
				Tiers: []llm.PricingTier{{AboveTokens: 200_000, Input: 6, Output: 22.5}},
			},
		}},
	}}
	tc.ScheduleIdleCompactionForView(view)
	waitCond(t, updates, "等待阶梯定价触发的空闲压缩调度", func() bool {
		return compactCalls.Load() > 0 || len(view.CompactionRuns) > 0
	})
}
