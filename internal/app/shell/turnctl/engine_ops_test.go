package turnctl

import (
	"context"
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

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

type actionEngineCall struct {
	pluginID     string
	req          pluginapi.EngineTurnRequest
	action       string
	resetSession bool
}

type mockActionResetEngineRunner struct {
	*mockEngineRunner
	actionMu    sync.Mutex
	actionCalls []actionEngineCall
	clearedIDs  []string
	clearErr    error
	onAction    func(ctx context.Context, pluginID string, req pluginapi.EngineTurnRequest, action string, resetSession bool, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error)
}

func newMockActionResetEngineRunner() *mockActionResetEngineRunner {
	return &mockActionResetEngineRunner{
		mockEngineRunner: newMockEngineRunner(),
	}
}

func (m *mockActionResetEngineRunner) ClearPluginSessionStore(_ context.Context, sessionID string) error {
	m.actionMu.Lock()
	m.clearedIDs = append(m.clearedIDs, sessionID)
	err := m.clearErr
	m.actionMu.Unlock()
	return err
}

func (m *mockActionResetEngineRunner) ClearPluginSessionStoreForPlugin(_ context.Context, _ string, sessionID string) error {
	return m.ClearPluginSessionStore(context.Background(), sessionID)
}

func (m *mockActionResetEngineRunner) RunEngineTurn(
	ctx context.Context,
	pluginID string,
	req pluginapi.EngineTurnRequest,
	onEvent func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	if req.Action == "" && m.onAction == nil {
		return m.mockEngineRunner.RunEngineTurn(ctx, pluginID, req, onEvent)
	}
	m.actionMu.Lock()
	m.actionCalls = append(m.actionCalls, actionEngineCall{
		pluginID:     pluginID,
		req:          req,
		action:       req.Action,
		resetSession: req.ResetSession,
	})
	fn := m.onAction
	m.actionMu.Unlock()
	if fn != nil {
		return fn(ctx, pluginID, req, req.Action, req.ResetSession, onEvent)
	}
	return pluginapi.EngineTurnResult{StopReason: "done"}, nil
}

func (m *mockActionResetEngineRunner) snapshotActionCalls() []actionEngineCall {
	m.actionMu.Lock()
	defer m.actionMu.Unlock()
	return append([]actionEngineCall(nil), m.actionCalls...)
}

func (m *mockActionResetEngineRunner) snapshotClearedIDs() []string {
	m.actionMu.Lock()
	defer m.actionMu.Unlock()
	return append([]string(nil), m.clearedIDs...)
}

func TestEngineSessionResetOnTruncateAndAtomicConsume(t *testing.T) {
	t.Run("mark_and_concurrent_atomic_take", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		tc, _, _, _, _, _ := newEngineTestHarness(t, runner)

		tc.MarkEngineSessionReset(context.Background(), "sess-reset-1")
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 || cleared[0] != "sess-reset-1" {
			t.Fatalf("MarkEngineSessionReset 应立即清理插件会话存储，got=%v", cleared)
		}

		// 并发抢占 TakeEngineSessionReset，确保一次性标志严格仅被消费 1 次。
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if tc.TakeEngineSessionReset("sess-reset-1") {
					wins.Add(1)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("TakeEngineSessionReset 必须严格原子消费 1 次，got=%d", wins.Load())
		}
		if tc.TakeEngineSessionReset("sess-reset-1") {
			t.Fatal("已消费的重置标记不得再次返回 true")
		}
	})

	t.Run("truncate_and_run_turn_clears_binding_before_next_turn", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		var sawPendingOnStart atomic.Bool
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			if tcPending := req.SessionID; tcPending != "" {
				sawPendingOnStart.Store(true)
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "新分支回复"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "旧问题"}}})
		if err != nil {
			t.Fatal(err)
		}
		seq1, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "旧回答"}}})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{
			Id: sum.ID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: seq0, Mine: true, Text: "旧问题", Done: true},
				{Id: 2, Seq: seq1, Mine: false, Text: "旧回答", Done: true},
			},
		}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view

		var resetSeenInsideRun atomic.Bool
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			resetSeenInsideRun.Store(req.ResetSession && !tc.TakeEngineSessionReset(req.SessionID))
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "重发完成"}, nil
		}

		tc.TruncateAndRunTurn(view, seq0, "修改后的问题", nil, engModel)
		waitCond(t, updates, "截断重发完成", func() bool {
			return !view.Truncating && view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 || cleared[0] != sum.ID {
			t.Fatalf("SQLite 截断成功后应调用 ClearPluginSessionStore，got=%v", cleared)
		}
		if !resetSeenInsideRun.Load() {
			t.Fatal("新回合启动时必须能消费到一次性 pendingEngineResets 标记")
		}
	})

	t.Run("truncate_db_failure_does_not_reset_engine_session", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{
			Id:       sum.ID,
			Messages: []*state.ChatMessage{{Id: 1, Seq: 0, Mine: true, Text: "保留消息", Done: true}},
		}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view
		_ = st.Close() // 令 TruncateFrom 确定性失败

		tc.TruncateAndRunTurn(view, 0, "重发文本", nil, engModel)
		waitCond(t, updates, "截断失败回滚完成", func() bool {
			return !view.Truncating && len(view.Messages) == 1
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 0 {
			t.Fatalf("写库失败不得清理插件会话存储，got=%v", cleared)
		}
		if tc.TakeEngineSessionReset(sum.ID) {
			t.Fatal("写库失败不得设置 pendingEngineResets")
		}
	})
}

func TestEngineNativeCompactRoutingSuccessFallbackAndError(t *testing.T) {
	t.Run("action_runner_success_persists_context_and_updates_view", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		runner.onAction = func(_ context.Context, pluginID string, req pluginapi.EngineTurnRequest, action string, resetSession bool, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			if pluginID != "demo.engine.plugin" || action != "compact" || resetSession || !req.Continue {
				t.Errorf("原生压缩路由参数异常: plugin=%q action=%q reset=%v continue=%v", pluginID, action, resetSession, req.Continue)
			}
			if req.Text != "/compact 保留接口设计" {
				t.Errorf("压缩提示词不符: %q", req.Text)
			}
			emit(pluginapi.EngineTurnEvent{Kind: "compaction", UsedTokens: 6400, WindowTokens: 128000})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		var providerModelCalls atomic.Int32
		a.NewProviderModel = func(state.ComposerModel) agent.Model {
			providerModelCalls.Add(1)
			return stubTitleModel{}
		}
		ctx := context.Background()
		ws := t.TempDir()
		sum, err := st.CreateInProject(ctx, "proj-c", ws)
		if err != nil {
			t.Fatal(err)
		}
		sum.Model = engModel.Id
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{
			Id: sum.ID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "第一轮", Done: true},
				{Id: 2, Seq: 1, Mine: false, Text: "回复", Done: true, FinishedAt: time.Now()},
			},
		}
		a.Views[sum.ID] = view

		draftCleared := false
		var toasts []ui.Toast
		tc.ExecuteCompactForSession(sum.ID, "保留接口设计", func() { draftCleared = true }, func(toast ui.Toast) {
			toasts = append(toasts, toast)
		})
		if !draftCleared || !view.Compacting || len(view.CompactionRuns) != 1 || view.CompactionRuns[0].Status != "running" {
			t.Fatalf("手动压缩启动态异常: cleared=%v compacting=%v runs=%+v", draftCleared, view.Compacting, view.CompactionRuns)
		}

		waitCond(t, updates, "外部引擎手动压缩完成", func() bool {
			return !view.Compacting
		})
		if providerModelCalls.Load() != 0 {
			t.Fatalf("外部引擎压缩不应构造本地 API 模型，calls=%d", providerModelCalls.Load())
		}
		if len(toasts) != 0 {
			t.Fatalf("压缩成功不应弹出错误 Toast: %+v", toasts)
		}
		if len(view.CompactionRuns) != 1 || view.CompactionRuns[0].Status != "done" || !view.CompactionRuns[0].Manual || view.CompactionRuns[0].Via != "engine" || view.CompactionRuns[0].AfterSeq != 1 || view.CompactionRuns[0].Note != "保留接口设计" {
			t.Fatalf("内存 CompactionRun 不符: %+v", view.CompactionRuns)
		}
		if view.ContextEstimate == nil || !view.ContextEstimate.Compacted || view.ContextEstimate.Messages != 6400 {
			t.Fatalf("内存 ContextEstimate 未更新: %+v", view.ContextEstimate)
		}
		calls := runner.snapshotActionCalls()
		if len(calls) != 1 || calls[0].req.CWD != ws {
			t.Fatalf("压缩请求应携带会话工作区 CWD=%q，got=%+v", ws, calls)
		}

		ctxRec, err := st.Context(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(ctxRec.Runs) != 1 || ctxRec.Runs[0].Via != "engine" || ctxRec.Runs[0].Status != "done" {
			t.Fatalf("SQLite 未持久化引擎压缩记录: %+v", ctxRec.Runs)
		}
		if ctxRec.Estimate == nil || !ctxRec.Estimate.Compacted || ctxRec.Estimate.Messages != 6400 {
			t.Fatalf("SQLite 未持久化 Compacted 估算: %+v", ctxRec.Estimate)
		}
	})

	t.Run("plain_engine_runner_fallback", func(t *testing.T) {
		runner := newMockEngineRunner()
		var gotReq pluginapi.EngineTurnRequest
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			gotReq = req
			emit(pluginapi.EngineTurnEvent{Kind: "context_estimate", UsedTokens: 3200, WindowTokens: 128000})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, _, st, _, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		run, est, err := tc.ExecuteEngineCompact(context.Background(), sum.ID, engModel, "")
		if err != nil {
			t.Fatalf("回落 RunEngineTurn 应成功: %v", err)
		}
		if gotReq.Text != "/compact" || !gotReq.Continue || run.Via != "engine" || !run.Manual || est == nil || !est.Compacted || est.Messages != 3200 {
			t.Fatalf("回落压缩结果异常: req=%+v run=%+v est=%+v", gotReq, run, est)
		}
	})

	t.Run("plugin_error_surfaces_toast_and_cleans_running_row", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		runner.onAction = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ string, _ bool, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			return pluginapi.EngineTurnResult{}, errors.New("upstream compact unsupported")
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		sum, err := st.Create(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		sum.Model = engModel.Id
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		var toasts []ui.Toast
		tc.ExecuteCompactForSession(sum.ID, "", nil, func(toast ui.Toast) {
			toasts = append(toasts, toast)
		})
		waitCond(t, updates, "外部引擎压缩失败回流", func() bool {
			return !view.Compacting
		})
		if len(view.CompactionRuns) != 0 {
			t.Fatalf("压缩失败后应移除 running 占位行: %+v", view.CompactionRuns)
		}
		if len(toasts) != 1 || toasts[0].Type != "error" || !strings.Contains(toasts[0].Title, "upstream compact unsupported") {
			t.Fatalf("压缩失败应弹出包含原因的错误 Toast: %+v", toasts)
		}
		if ctxRec, err := st.Context(context.Background(), sum.ID); err != nil || len(ctxRec.Runs) != 0 {
			t.Fatalf("压缩失败不得落盘伪完成记录: runs=%+v err=%v", ctxRec.Runs, err)
		}
	})

	t.Run("preserves_persisted_window_tokens_when_compact_event_omits_it", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		runner.onAction = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ string, _ bool, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "compaction", UsedTokens: 12000, WindowTokens: 0})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateContext(ctx, sum.ID, func(cur *session.ContextRecord) {
			cur.Estimate = &session.ContextEstimate{Messages: 450000, WindowTokens: 1048576, At: time.Now().UnixMilli()}
		}); err != nil {
			t.Fatal(err)
		}
		sum.Model = engModel.Id
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{
			Id:              sum.ID,
			ContextEstimate: &session.ContextEstimate{Messages: 450000, WindowTokens: 1048576},
		}
		a.Views[sum.ID] = view

		tc.ExecuteCompactForSession(sum.ID, "", nil, nil)
		waitCond(t, updates, "外部引擎压缩保留 WindowTokens", func() bool {
			return !view.Compacting
		})
		if view.ContextEstimate == nil || view.ContextEstimate.WindowTokens != 1048576 || view.ContextEstimate.Messages != 12000 {
			t.Fatalf("内存 ContextEstimate 必须继承已有 WindowTokens=1048576: %+v", view.ContextEstimate)
		}
		ctxRec, err := st.Context(ctx, sum.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ctxRec.Estimate == nil || ctxRec.Estimate.WindowTokens != 1048576 || ctxRec.Estimate.Messages != 12000 || !ctxRec.Estimate.Compacted {
			t.Fatalf("SQLite 持久化 ContextEstimate 必须继承已有 WindowTokens=1048576: %+v", ctxRec.Estimate)
		}
	})
}

func TestEngineAutoTitleTriggerCleaningAndTitleEditedGuard(t *testing.T) {
	t.Run("first_turn_triggers_engine_auto_title_and_updates_sidebar", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		titleDone := make(chan actionEngineCall, 1)
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "主回合完成"}, nil
		}
		runner.onAction = func(_ context.Context, pluginID string, req pluginapi.EngineTurnRequest, action string, resetSession bool, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			titleDone <- actionEngineCall{pluginID: pluginID, req: req, action: action, resetSession: resetSession}
			emit(pluginapi.EngineTurnEvent{
				Kind: "session_title",
				Text: "<think>先想想怎么概括</think>\n```markdown\n标题：\"重构会话压缩管线\"。\n```\n额外说明行",
			})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		a.Prefs.TitleModel = ""
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{sum}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		longPrompt := "请帮我重构整个会话压缩管线并确保并发写库安全无竞态"
		tc.StartTurn(view, longPrompt, nil, false, engModel)

		select {
		case call := <-titleDone:
			if call.action != "title" || !call.req.ReadOnly || call.req.Text != longPrompt || call.req.SessionID != sum.ID {
				t.Fatalf("外部引擎自动标题参数不符: %+v", call)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("等待首轮触发外部引擎自动标题超时")
		}

		waitCond(t, updates, "主回合与自动标题全部落位", func() bool {
			cur, ok := a.FindSession(sum.ID)
			return view.Cancel == nil && view.TitleCancel == nil && ok && cur.Title == "重构会话压缩管线"
		})
		persisted, err := st.Get(ctx, sum.ID)
		if err != nil || persisted.Title != "重构会话压缩管线" || persisted.TitleEdited {
			t.Fatalf("SQLite 自动标题落盘异常: summary=%+v err=%v", persisted, err)
		}
	})

	t.Run("respects_title_edited_and_never_overwrites_manual_rename", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		tc, _, a, st, _, _ := newEngineTestHarness(t, runner)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		renamed, err := st.Rename(ctx, sum.ID, "用户手工命名的标题")
		if err != nil {
			t.Fatal(err)
		}
		a.Sessions = []session.Summary{renamed}
		view := &state.SessionView{Id: sum.ID}
		a.Views[sum.ID] = view

		_, applied, err := tc.ApplyEngineSessionTitle(ctx, st, view, sum.ID, "外部引擎新标题", func(fn func()) { fn() })
		if err != nil || applied {
			t.Fatalf("TitleEdited==true 时绝不得覆盖标题: applied=%v err=%v", applied, err)
		}
		got, err := st.Get(ctx, sum.ID)
		if err != nil || got.Title != "用户手工命名的标题" || !got.TitleEdited {
			t.Fatalf("手工标题被篡改: %+v err=%v", got, err)
		}
		if s, ok := a.FindSession(sum.ID); !ok || s.Title != "用户手工命名的标题" {
			t.Fatalf("侧边栏手工标题被篡改: %+v", s)
		}
	})

	t.Run("skips_when_independent_title_model_or_disabled_or_short", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		tc, _, a, _, _, engModel := newEngineTestHarness(t, runner)
		fastModel := state.ComposerModel{Id: "p/fast", ProviderID: "p", ModelID: "fast", Name: "Fast"}
		a.Models = []state.ComposerModel{engModel, fastModel}
		longText := "请帮我详细梳理一次高并发会话生命周期管理方案"

		a.Prefs.TitleModel = fastModel.Id
		if tc.shouldStartEngineAutoTitle("", longText, engModel) {
			t.Fatal("已配置独立 API TitleModel 时不应走外部引擎起标题")
		}
		a.Prefs.TitleModel = "p/unavailable"
		if tc.shouldStartEngineAutoTitle("", longText, engModel) {
			t.Fatal("显式配置了失效 TitleModel 时不应静默回落到外部引擎起标题")
		}
		a.Prefs.TitleModel = ""
		if tc.shouldStartEngineAutoTitle("", "你好", engModel) {
			t.Fatal("短文本未超过门槛不应触发外部引擎起标题")
		}
		off := false
		a.Prefs.AutoTitle = &off
		if tc.shouldStartEngineAutoTitle("", longText, engModel) {
			t.Fatal("关闭 AutoTitle 开关时不应触发外部引擎起标题")
		}
	})

	t.Run("clean_title_strips_noise_and_truncates", func(t *testing.T) {
		if got := turnengine.CleanSessionTitle("**\"会话压缩排查\"**！"); got != "会话压缩排查" {
			t.Fatalf("清洗 Markdown 与引号失败: got=%q", got)
		}
		if got := turnengine.CleanSessionTitle("a"); got != "" {
			t.Fatalf("单字符标题应过滤为空: got=%q", got)
		}
		longRaw := strings.Repeat("字", 45)
		if got := turnengine.CleanSessionTitle(longRaw); len([]rune(got)) != 30 {
			t.Fatalf("超长标题应截断至 %d 字，got=%d (%q)", 30, len([]rune(got)), got)
		}
	})
}

func TestAllTruncateFromPathsResetExternalEngineSession(t *testing.T) {
	wireReset := func(a *state.App, tc *Controller) {
		a.RT.Ext.OnSessionTruncated = func(sid string) {
			tc.MarkEngineSessionReset(context.Background(), sid)
		}
	}

	t.Run("revert_files_edit_resend_with_file_changes", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		var resetSeen atomic.Bool
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			resetSeen.Store(req.ResetSession)
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "编辑重发完成"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		wireReset(a, tc)
		ws := t.TempDir()
		target := filepath.Join(ws, "main.go")
		if err := os.WriteFile(target, []byte("package main\n// v0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		sum, err := st.CreateInProject(ctx, "proj-rf", ws)
		if err != nil {
			t.Fatal(err)
		}
		sum.Model = engModel.Id
		seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "改 main.go"}}})
		if err != nil {
			t.Fatal(err)
		}
		seq1, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已修改"}}})
		if err != nil {
			t.Fatal(err)
		}
		fcMgr := a.RT.Data.FileChanges
		a.AgentRuntime.Workflow.FileChanges = fcMgr
		rel, beforePtr, beforeStat, warn, err := fcMgr.CaptureBeforeToolWrite(target, a.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("package main\n// v1\n"), 0o644); err != nil {
			rel()
			t.Fatal(err)
		}
		ref := fcMgr.RecordAfterToolWrite(sum.ID, ws, target, beforePtr, beforeStat, "package main\n// v1\n", warn)
		rel()

		userMsg := &state.ChatMessage{Id: 1, Seq: seq0, Mine: true, Text: "改 main.go", Done: true}
		replyMsg := &state.ChatMessage{
			Id: 2, Seq: seq1, Mine: false, Text: "已修改", Done: true,
			ToolCalls: []*state.ToolCallEntry{{Id: "call-1", Name: "write", Done: true, Changes: ref}},
		}
		view := &state.SessionView{Id: sum.ID, Messages: []*state.ChatMessage{userMsg, replyMsg}}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view

		turnhost.RequestEditResendWithFilesFor(a, tc.TurnHost, sum.ID, userMsg, "换个方案改 main.go", nil)
		waitCond(t, updates, "文件回滚预演完成", func() bool {
			return a.AgentRuntime.Workflow.RevertModal != nil && !a.AgentRuntime.Workflow.RevertModal.Checking
		})
		turnhost.ExecuteRevertWithFiles(a, tc.TurnHost, true, tc.StartTurn)
		waitCond(t, updates, "带文件变更编辑重发完成", func() bool {
			return !view.Truncating && view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done && view.Messages[0].Text == "换个方案改 main.go"
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 || cleared[0] != sum.ID {
			t.Fatalf("带文件变更编辑重发截断成功后必须清理插件会话存储，got=%v", cleared)
		}
		if !resetSeen.Load() {
			t.Fatal("带文件变更编辑重发后新回合必须携带 ResetSession=true")
		}
		if raw, err := os.ReadFile(target); err != nil || string(raw) != "package main\n// v0\n" {
			t.Fatalf("编辑重发连文件撤回后磁盘应还原为 v0: got=%q err=%v", string(raw), err)
		}
	})

	t.Run("session_revert_confirm_resets_engine_session", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		var resetSeen atomic.Bool
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			resetSeen.Store(req.ResetSession)
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "撤回后再发完成"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		wireReset(a, tc)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "旧消息"}}})
		if err != nil {
			t.Fatal(err)
		}
		seq1, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "旧回复"}}})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{
			Id: sum.ID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: seq0, Mine: true, Text: "旧消息", Done: true},
				{Id: 2, Seq: seq1, Mine: false, Text: "旧回复", Done: true},
			},
		}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view
		a.MainWindow().Confirms.Revert = &state.RevertConfirmState{SessionID: sum.ID, Seq: seq0, Restore: "旧消息"}

		sessionops.ConfirmRevertMessage(a)
		waitCond(t, updates, "普通撤回截断完成", func() bool {
			return !view.Truncating && len(view.Messages) == 0
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 || cleared[0] != sum.ID {
			t.Fatalf("普通撤回截断成功后必须清理插件会话存储，got=%v", cleared)
		}
		tc.StartTurn(view, "重新提问", nil, false, engModel)
		waitCond(t, updates, "撤回后新回合完成", func() bool {
			return view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done
		})
		if !resetSeen.Load() {
			t.Fatal("普通撤回后下一次外部引擎回合必须携带 ResetSession=true")
		}
	})

	t.Run("model_switch_resend_resets_engine_session", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		var resetSeen atomic.Bool
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			resetSeen.Store(req.ResetSession)
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "切模型重发完成"}, nil
		}

		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		wireReset(a, tc)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "重试这个问题"}}})
		if err != nil {
			t.Fatal(err)
		}
		seq1, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "超时失败"}}})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{
			Id: sum.ID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: seq0, Mine: true, Text: "重试这个问题", Done: true},
				{Id: 2, Seq: seq1, Mine: false, Text: "超时失败", Done: true},
			},
		}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view

		tc.ExecuteModelResend(view, &state.PendingModelResend{
			MsgID:   1,
			Seq:     seq0,
			Text:    "重试这个问题",
			ModelID: engModel.Id,
		})
		waitCond(t, updates, "切模型重发完成", func() bool {
			return !view.Truncating && view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done && view.Messages[1].Text == "切模型重发完成"
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 || cleared[0] != sum.ID {
			t.Fatalf("切模型重发截断成功后必须清理插件会话存储，got=%v", cleared)
		}
		if !resetSeen.Load() {
			t.Fatal("切模型重发后新回合必须携带 ResetSession=true")
		}
	})

	t.Run("truncate_and_run_turn_avoids_duplicate_reset_when_rt_wired", func(t *testing.T) {
		runner := newMockActionResetEngineRunner()
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
		}
		tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
		wireReset(a, tc)
		ctx := context.Background()
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "q1"}}})
		if err != nil {
			t.Fatal(err)
		}
		view := &state.SessionView{Id: sum.ID, Messages: []*state.ChatMessage{{Id: 1, Seq: seq0, Mine: true, Text: "q1", Done: true}}}
		a.Sessions = []session.Summary{sum}
		a.Views[sum.ID] = view

		tc.TruncateAndRunTurn(view, seq0, "q2", nil, engModel)
		waitCond(t, updates, "截断重发完成", func() bool {
			return !view.Truncating && view.Cancel == nil && len(view.Messages) == 2 && view.Messages[1].Done
		})
		if cleared := runner.snapshotClearedIDs(); len(cleared) != 1 {
			t.Fatalf("TruncateAndRunTurn 在 Runtime 已装配 OnSessionTruncated 时不得重复触发清理，got=%v", cleared)
		}
	})
}

func TestSharedSendAndDequeueRefuseFallbackOnRemovedExternalEngine(t *testing.T) {
	runner := newMockActionResetEngineRunner()
	tc, _, a, st, _, _ := newEngineTestHarness(t, runner)
	ctx := context.Background()

	// 会话绑定外部引擎 eng-codex，随后卸载该外部引擎，a.Models 仅剩收费直连模型 openai/gpt-5。
	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Title:     "Sidechat Codex",
		Owner:     "plume.side-chat",
		Model:     "eng-codex/gpt-5.4",
		HarnessID: "eng-codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{sum}
	a.CurrentID = sum.ID
	a.Models = []state.ComposerModel{
		{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5", Name: "Paid GPT-5"},
	}
	a.ModelIdx = 0
	view := &state.SessionView{
		Id:    sum.ID,
		Queue: []session.QueueItem{{ID: "q-1", Text: "queued follow-up"}},
	}
	a.Views[sum.ID] = view

	// 1. 共享出队入口 PumpIdleQueueHead 必须拒绝消费且保留队列项，绝不回退 openai/gpt-5。
	if id, started := tc.PumpIdleQueueHead(view); started || id != "" {
		t.Fatalf("PumpIdleQueueHead must refuse dequeuing when bound external engine is uninstalled: id=%q started=%v", id, started)
	}
	if len(view.Queue) != 1 || view.Queue[0].ID != "q-1" || view.Cancel != nil {
		t.Fatalf("blocked PumpIdleQueueHead must preserve queue item and not start turn: queue=%+v cancel=%v", view.Queue, view.Cancel != nil)
	}

	// 2. 共享发送入口 SendMessageToViewWithDelivery 同样必须拦截并提示错误 Toast，绝不入队或启动回合。
	beforeToasts := len(a.PendingToasts)
	tc.SendMessageToViewWithDelivery(view, false, "direct send on uninstalled engine", nil, nil, "", false)
	if view.Cancel != nil || len(view.Queue) != 1 {
		t.Fatalf("SendMessageToViewWithDelivery must not send/enqueue on uninstalled external engine: cancel=%v queue=%+v", view.Cancel != nil, view.Queue)
	}
	if len(a.PendingToasts) <= beforeToasts {
		t.Fatal("expected error toast notifying user of unavailable external engine")
	}
}

func TestRetryAndContinueRejectRemovedEngineBeforeTruncation(t *testing.T) {
	_, _, a, _, _, _ := newEngineTestHarness(t, newMockActionResetEngineRunner())
	a.Sessions = []session.Summary{{ID: "bound", Model: "external/old", HarnessID: "external"}}
	a.Models = []state.ComposerModel{{Id: "native/other"}}
	a.Views["bound"] = &state.SessionView{Id: "bound", Messages: []*state.ChatMessage{{Mine: true, Seq: 0, Text: "原始输入"}}}
	sessionops.RetryLastTurnFor(a, "bound", func(_ *state.SessionView, _ int, _ string, _ []llm.Content, _ state.ComposerModel, _ ...llm.FileAttachment) {
		t.Error("引擎已移除，仍触发截断")
	})
	sessionops.ContinueSession(a, "bound", func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		t.Error("引擎已移除，仍触发继续执行")
		return false
	})
}

func TestRemovedEngineKeepsComposerAndPendingQueue(t *testing.T) {
	tc, _, a, _, _, _ := newEngineTestHarness(t, newMockActionResetEngineRunner())
	a.CurrentID = "bound"
	a.Sessions = []session.Summary{{ID: a.CurrentID, Model: "external/old", HarnessID: "external"}}
	a.Models = []state.ComposerModel{{Id: "native/other"}}
	view := &state.SessionView{Id: a.CurrentID}
	a.Views[view.Id] = view
	a.Composer.Input = "保留待发送的内容"
	a.Composer.Quotes = []state.DraftQuote{{Id: "q1", Text: "引用"}}
	tc.Sessions.SaveCurrentDraft()
	tc.SubmitComposer(a.Composer.Input, false, nil)
	if a.Composer.Input != "保留待发送的内容" || len(a.Composer.Quotes) != 1 || !a.HasSessionDraft(view.Id) {
		t.Error("引擎不可用时主窗清空了输入或草稿")
	}
	if len(a.PendingToasts) == 0 || view.Cancel != nil {
		t.Fatal("引擎不可用时应提示并拒绝启动")
	}
	view.Queue = []session.QueueItem{{ID: "head", Text: "等待中"}}
	view.PendingSendNow = &session.QueueItem{ID: "now", Text: "马上发送"}
	tc.FinishReply(view, &state.ChatMessage{}, agent.TurnResult{}, nil)
	if view.Cancel != nil || len(view.Queue) != 2 || view.Queue[0].ID != "now" || view.Queue[1].ID != "head" {
		t.Fatalf("引擎移除后自动续发应保留队列及插发顺序 %+v", view.Queue)
	}
}
