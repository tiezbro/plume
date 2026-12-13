// sync_barrier_budget_test.go 验证 4 动作 SessionSyncBarrier 与异步超时 BudgetWatcher 防自锁行为。
package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/plugin/runtime/extproviders"
)

func TestSessionSyncBarrierFourActions(t *testing.T) {
	ctx := context.Background()

	t.Run("on_session_deleted_clears_store_once_without_duplicate_per_plugin_clear", func(t *testing.T) {
		runner := newTestRunner()
		resets := &ResetTracker{}
		resets.Mark("sess-del-1")
		reg := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{})
		_, _ = reg.SyncPlugin("plug.a", extproviders.EnginePluginMeta{}, []pluginapi.EngineDecl{{ID: "coder-a", DisplayName: "Coder A"}})
		regRunner := &runnerWithRegistry{testRunner: runner, reg: reg}
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			RunnerFn: func() Runner { return regRunner },
			Resets:   resets,
		})

		barrier.OnSessionDeleted(ctx, "sess-del-1")
		if !slices.Equal(runner.clearedAll, []string{"sess-del-1"}) {
			t.Fatalf("expected ClearPluginSessionStore called once, got %v", runner.clearedAll)
		}
		if len(runner.clearedByPlugin) != 0 {
			t.Fatalf("OnSessionDeleted must not redundantly call ClearPluginSessionStoreForPlugin after ClearPluginSessionStore, got %v", runner.clearedByPlugin)
		}
		if !slices.Equal(runner.deletedMCPIDs, []string{"sess-del-1"}) {
			t.Fatalf("expected DeleteSessionMCPBridge called, got %v", runner.deletedMCPIDs)
		}
		if resets.Take("sess-del-1") {
			t.Fatal("deleted session reset flag must be cleared")
		}
	})

	t.Run("on_workspace_mutated_emits_notice_and_consumes_only_when_accepted", func(t *testing.T) {
		st := openTestStore(t)
		ws := t.TempDir()
		sum, err := st.CreateInProject(ctx, "p1", ws)
		if err != nil {
			t.Fatal(err)
		}
		uiDirty := workspace.NewWorkspaceDirtyTracker()
		runner := newTestRunner()
		resets := &ResetTracker{}
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			StoreFn:      func() *session.Store { return st },
			RunnerFn:     func() Runner { return runner },
			Resets:       resets,
			DirtyTracker: func(bool) *workspace.WorkspaceDirtyTracker { return uiDirty },
		})
		barrier.OnWorkspaceMutated(ws, "a.go", "b.go")
		if !uiDirty.HasDirty(ws) {
			t.Fatal("expected WorkspaceDirtyTracker marked dirty on UI thread")
		}

		eng := NewPluginTurnEngine(PluginEngineConfig{
			Runner:  runner,
			Deps:    Deps{Store: st},
			Resets:  resets,
			Barrier: barrier,
			Model:   ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		})

		// 第一次尝试在受理前直接失败（含返回 StopReason=error 且零事件/零输出）：绝不能消标或消耗 ResetSession！
		resets.Mark(sum.ID)
		var firstSys string
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			firstSys = req.SystemPromptAppend
			return pluginapi.EngineTurnResult{StopReason: "error", ErrorMessage: "boot failed"}, nil
		}
		if _, err := eng.RunTurn(ctx, nil, agent.TurnRequest{SessionID: sum.ID, Text: "try 1", Scope: workspace.Scope{CWD: ws}}, agent.TurnCallbacks{}); err == nil || !strings.Contains(err.Error(), "boot failed") {
			t.Fatalf("pre-start stopReason=error should surface boot failed error, got %v", err)
		}
		if !strings.Contains(firstSys, "<workspace_reverted_notice>") || !strings.Contains(firstSys, "a.go") {
			t.Fatalf("expected <workspace_reverted_notice> on first turn, got %q", firstSys)
		}
		if !uiDirty.HasDirtyForSession(ws, sum.ID) {
			t.Fatal("pre-start StopReason=error turn must NOT consume dirty workspace markers")
		}
		if !resets.Take(sum.ID) {
			t.Fatal("pre-start StopReason=error turn must NOT consume ResetSession")
		}

		// 第二次尝试成功受理，并在回合执行期间并发追加新脏路径 c.go：仅推进 sum.ID 水位保留 c.go，且同 CWD 分屏 paneB 仍独立可见 a.go/b.go/c.go！
		paneB, _ := st.CreateInProject(ctx, "p1", ws)
		var secondSys string
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			secondSys = req.SystemPromptAppend
			barrier.OnWorkspaceMutated(ws, "c.go")
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "accepted"})
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "accepted"}, nil
		}
		if _, err := eng.RunTurn(ctx, nil, agent.TurnRequest{SessionID: sum.ID, Text: "try 2", Scope: workspace.Scope{CWD: ws}}, agent.TurnCallbacks{}); err != nil {
			t.Fatalf("second turn failed: %v", err)
		}
		if !strings.Contains(secondSys, "<workspace_reverted_notice>") || !strings.Contains(secondSys, "b.go") {
			t.Fatalf("expected notice resent on retry, got %q", secondSys)
		}
		remA := uiDirty.PeekDirtyForSession(ws, sum.ID).Paths
		if !slices.Equal(remA, []string{"c.go"}) {
			t.Fatalf("expected sum.ID to consume a.go/b.go and preserve concurrent c.go, got %v", remA)
		}
		remB := uiDirty.PeekDirtyForSession(ws, paneB.ID).Paths
		if !slices.Equal(remB, []string{"a.go", "b.go", "c.go"}) {
			t.Fatalf("expected split-pane paneB to independently receive a.go/b.go/c.go, got %v", remB)
		}
	})

	t.Run("async_ui_dispatch_isolates_dirty_tracker_sync", func(t *testing.T) {
		ws := t.TempDir()
		uiDirty := workspace.NewWorkspaceDirtyTracker()
		var queued []func()
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			DirtyTracker:  func(bool) *workspace.WorkspaceDirtyTracker { return uiDirty },
			DispatchUI:    func(fn func()) { queued = append(queued, fn) },
			HasDispatchUI: func() bool { return true },
		})

		barrier.OnWorkspaceMutated(ws, "x.go")
		snap := barrier.PeekDirtyForSession(ws, "sess-async")
		if len(snap.Paths) != 1 || snap.Paths[0] != "x.go" {
			t.Fatalf("expected dirty mirror snap [x.go], got %+v", snap)
		}
		if !barrier.ConsumeDirtyIfAcceptedForSession(ws, "sess-async", snap) {
			t.Fatal("expected consume to advance dirty mirror")
		}
		// 主线程回调未执行前，uiDirty 仍未跨线程被直接改写。
		if !uiDirty.HasDirtyForSession(ws, "sess-async") || len(queued) != 1 {
			t.Fatalf("expected uiDirty sync deferred via DispatchUI, queued=%d", len(queued))
		}
		queued[0]()
		if uiDirty.HasDirtyForSession(ws, "sess-async") {
			t.Fatal("expected uiDirty consumed after running DispatchUI callback")
		}
	})

	t.Run("dirty_tracker_ensure_only_on_ui_mutation_path", func(t *testing.T) {
		ws := t.TempDir()
		var uiDirty *workspace.WorkspaceDirtyTracker
		var ensureCalls []bool
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			DirtyTracker: func(ensure bool) *workspace.WorkspaceDirtyTracker {
				ensureCalls = append(ensureCalls, ensure)
				if ensure && uiDirty == nil {
					uiDirty = workspace.NewWorkspaceDirtyTracker()
				}
				return uiDirty
			},
		})

		// 读路径与清理路径一律传 ensure=false，严禁触发主线程无锁状态的惰性初始化。
		if snap := barrier.PeekDirtyForSession(ws, "sess-1"); len(snap.Paths) != 0 {
			t.Fatalf("expected empty snapshot before mutation, got %+v", snap)
		}
		barrier.ForgetSessionOnUI("sess-1")
		barrier.OnSessionDeleted(ctx, "sess-1")
		if uiDirty != nil {
			t.Fatal("PeekDirtyForSession/ForgetSessionOnUI/OnSessionDeleted must not initialize WorkspaceDirtyTracker")
		}
		if !slices.Equal(ensureCalls, []bool{false, false, false}) {
			t.Fatalf("expected only ensure=false on read/cleanup paths, got %v", ensureCalls)
		}

		// 仅 UI 主线程写入口 OnWorkspaceMutated 传 ensure=true 触发初始化。
		barrier.OnWorkspaceMutated(ws, "changed.go")
		if uiDirty == nil || !uiDirty.HasDirty(ws) {
			t.Fatal("OnWorkspaceMutated must initialize and mark WorkspaceDirtyTracker dirty")
		}
		if !slices.Equal(ensureCalls, []bool{false, false, false, true}) {
			t.Fatalf("expected OnWorkspaceMutated to pass ensure=true, got %v", ensureCalls)
		}

		// 回合受理后的同步路径同样只能传 ensure=false。
		snap := barrier.PeekDirtyForSession(ws, "sess-2")
		if !barrier.ConsumeDirtyIfAcceptedForSession(ws, "sess-2", snap) {
			t.Fatal("expected ConsumeDirtyIfAcceptedForSession to consume dirty snapshot")
		}
		if !slices.Equal(ensureCalls, []bool{false, false, false, true, false}) {
			t.Fatalf("expected ConsumeDirtyIfAcceptedForSession to pass ensure=false, got %v", ensureCalls)
		}

		// 异步 DispatchUI 同步回调路径亦仅传 ensure=false。
		var asyncCalls []bool
		var queued []func()
		asyncBarrier := NewSessionSyncBarrier(SyncBarrierDeps{
			DirtyTracker: func(ensure bool) *workspace.WorkspaceDirtyTracker {
				asyncCalls = append(asyncCalls, ensure)
				return uiDirty
			},
			DispatchUI:    func(fn func()) { queued = append(queued, fn) },
			HasDispatchUI: func() bool { return true },
		})
		asyncBarrier.OnWorkspaceMutated(ws, "async.go")
		asyncSnap := asyncBarrier.PeekDirtyForSession(ws, "sess-3")
		asyncBarrier.ConsumeDirtyIfAcceptedForSession(ws, "sess-3", asyncSnap)
		for _, fn := range queued {
			fn()
		}
		if !slices.Equal(asyncCalls, []bool{true, false}) {
			t.Fatalf("expected async OnWorkspaceMutated=true then DispatchUI sync=false, got %v", asyncCalls)
		}
	})

	t.Run("on_session_truncated_single_vs_mixed_and_no_revert_cap", func(t *testing.T) {
		st := openTestStore(t)
		runner := newTestRunner()
		resets := &ResetTracker{}
		capsByAgent := map[string]pluginapi.EngineCapabilities{
			"eng-a": {Revert: true, Fork: true},
			"eng-b": {Revert: false, Fork: false},
		}
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			StoreFn:      func() *session.Store { return st },
			RunnerFn:     func() Runner { return runner },
			Resets:       resets,
			CapsLookupFn: func(aid string) (pluginapi.EngineCapabilities, bool) { c, ok := capsByAgent[aid]; return c, ok },
		})

		// 1. 单连续外部 AgentID 且支持 Revert -> 发原生 action="revert"。
		s1, _ := st.Create(ctx)
		_, _ = st.AppendRecord(ctx, s1.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "u1"}}}})
		_, _ = st.AppendRecord(ctx, s1.ID, session.Record{FromPlugin: "eng-a", Message: llm.Message{Role: llm.RoleAssistant, Provider: "eng-a", Content: []llm.Content{{Type: "text", Text: "a1"}}}})
		barrier.OnSessionTruncated(ctx, s1.ID)
		if len(runner.runCalls) != 1 || runner.runCalls[0].Action != "revert" || runner.runCalls[0].KeepTurns != 1 {
			t.Fatalf("expected native revert action, got %+v", runner.runCalls)
		}
		if resets.Take(s1.ID) || len(runner.clearedByPlugin) != 0 {
			t.Fatalf("successful native revert must not reset session or clear store")
		}

		// 2. 混合 A -> B -> A 历史（即使 A 支持 Revert！）-> 清理涉及的全部外部引擎插件（plug.a 与 plug.b），绝不调用全局清库。
		s2, _ := st.Create(ctx)
		for _, pair := range [][2]string{{"u1", "eng-a"}, {"u2", "eng-b"}, {"u3", "eng-a"}} {
			_, _ = st.AppendRecord(ctx, s2.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: pair[0]}}}})
			_, _ = st.AppendRecord(ctx, s2.ID, session.Record{FromPlugin: pair[1], Message: llm.Message{Role: llm.RoleAssistant, Provider: pair[1], Content: []llm.Content{{Type: "text", Text: "ok"}}}})
		}
		beforeCalls := len(runner.runCalls)
		barrier.OnSessionTruncated(ctx, s2.ID)
		if len(runner.runCalls) != beforeCalls {
			t.Fatalf("mixed A->B->A history must NOT call native revert, got %+v", runner.runCalls[beforeCalls:])
		}
		if !resets.Take(s2.ID) {
			t.Fatal("mixed A->B->A truncate must set ResetSession=true")
		}
		if !slices.Equal(runner.clearedByPlugin, []string{"plug.a:" + s2.ID, "plug.b:" + s2.ID}) || len(runner.clearedAll) != 0 {
			t.Fatalf("mixed history truncate must clear all involved external engine plugins without global clear, got byPlugin=%v all=%v", runner.clearedByPlugin, runner.clearedAll)
		}

		// 3. 单连续引擎但不支持 Capabilities.Revert -> 仅清目标插件 plug.b 并置 ResetSession=true。
		s3, _ := st.Create(ctx)
		_, _ = st.AppendRecord(ctx, s3.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "u1"}}}})
		_, _ = st.AppendRecord(ctx, s3.ID, session.Record{FromPlugin: "eng-b", Message: llm.Message{Role: llm.RoleAssistant, Provider: "eng-b", Content: []llm.Content{{Type: "text", Text: "b1"}}}})
		barrier.OnSessionTruncated(ctx, s3.ID)
		if !resets.Take(s3.ID) || runner.clearedByPlugin[len(runner.clearedByPlugin)-1] != "plug.b:"+s3.ID {
			t.Fatalf("engine without Revert cap must target-clear plug.b and set ResetSession, cleared=%v", runner.clearedByPlugin)
		}

		// 4. 纯直连会话无任何外部引擎关联 -> 严禁退回无差别全局 ClearPluginSessionStore，避免误伤非引擎插件。
		sDirect, _ := st.Create(ctx)
		_, _ = st.AppendRecord(ctx, sDirect.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}})
		_, _ = st.AppendRecord(ctx, sDirect.ID, session.Record{Message: llm.Message{Role: llm.RoleAssistant, Provider: "anthropic", Content: []llm.Content{{Type: "text", Text: "hello"}}}})
		beforeScoped := len(runner.clearedByPlugin)
		barrier.OnSessionTruncated(ctx, sDirect.ID)
		if len(runner.clearedAll) != 0 || len(runner.clearedByPlugin) != beforeScoped {
			t.Fatalf("direct-only session truncate must not clear any plugin store, byPlugin=%v all=%v", runner.clearedByPlugin, runner.clearedAll)
		}
	})

	t.Run("on_session_forked_native_vs_briefing", func(t *testing.T) {
		st := openTestStore(t)
		runner := newTestRunner()
		capsByAgent := map[string]pluginapi.EngineCapabilities{
			"eng-a": {Fork: true},
			"eng-b": {Fork: false},
		}
		barrier := NewSessionSyncBarrier(SyncBarrierDeps{
			StoreFn:      func() *session.Store { return st },
			RunnerFn:     func() Runner { return runner },
			Resets:       &ResetTracker{},
			CapsLookupFn: func(aid string) (pluginapi.EngineCapabilities, bool) { c, ok := capsByAgent[aid]; return c, ok },
		})

		src, _ := st.Create(ctx)
		_, _ = st.AppendRecord(ctx, src.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "u1"}}}})
		_, _ = st.AppendRecord(ctx, src.ID, session.Record{FromPlugin: "eng-a", Message: llm.Message{Role: llm.RoleAssistant, Provider: "eng-a", Content: []llm.Content{{Type: "text", Text: "a1"}}}})
		dst, err := st.Fork(ctx, src.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		barrier.OnSessionForked(ctx, src.ID, dst.ID)
		if len(runner.runCalls) != 1 || runner.runCalls[0].Action != "fork" || runner.runCalls[0].SourceSessionID != src.ID || runner.runCalls[0].KeepTurns != 1 {
			t.Fatalf("expected native fork action for eng-a, got %+v", runner.runCalls)
		}

		// 不支持 Fork 能力时静默留待首轮 Briefing 交接，不发 action="fork"。
		srcB, _ := st.Create(ctx)
		_, _ = st.AppendRecord(ctx, srcB.ID, session.Record{Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "u1"}}}})
		_, _ = st.AppendRecord(ctx, srcB.ID, session.Record{FromPlugin: "eng-b", Message: llm.Message{Role: llm.RoleAssistant, Provider: "eng-b", Content: []llm.Content{{Type: "text", Text: "b1"}}}})
		dstB, _ := st.Fork(ctx, srcB.ID, 1)
		barrier.OnSessionForked(ctx, srcB.ID, dstB.ID)
		if len(runner.runCalls) != 1 {
			t.Fatalf("engine without Fork cap must fall back to briefing without sending fork RPC, got %+v", runner.runCalls)
		}
	})
}

func TestBudgetWatcherAsyncNonDeadlockingSteerWithTimeout(t *testing.T) {
	// 模拟 stdio 事件读取循环持锁同步调用 ObserveEvent；SteerTurn 反向等待同一锁释放，
	// 若 BudgetWatcher 同步调用 SteerTurn 必然死锁；异步独立 goroutine 必须零阻塞返回并成功执行。
	var pumpMu sync.Mutex
	var steerCalls atomic.Int32
	steerDone := make(chan bool, 1)

	w := NewBudgetWatcher(BudgetWatcherConfig{
		ParentCtx:    context.Background(),
		SoftLimit:    2,
		SteerTimeout: 200 * time.Millisecond,
		SteerFn: func(ctx context.Context, prompt string) error {
			steerCalls.Add(1)
			// 必须在独立 goroutine 中运行，等事件循环释放 pumpMu 后才能获取成功。
			pumpMu.Lock()
			pumpMu.Unlock()
			_, hasDeadline := ctx.Deadline()
			steerDone <- hasDeadline && strings.Contains(prompt, "budget")
			return nil
		},
	})
	defer w.Close()

	pumpMu.Lock()
	w.ObserveEvent(pluginapi.EngineTurnEvent{Kind: "tool_start"})
	if w.Triggered() {
		pumpMu.Unlock()
		t.Fatal("must not trigger before reaching soft limit")
	}
	// 第二步触发软上限：如果此处同步调 SteerFn，会在 pumpMu.Lock() 处直接自锁。
	w.ObserveEvent(pluginapi.EngineTurnEvent{Kind: "step_start"})
	// 第三步不得重复触发。
	w.ObserveEvent(pluginapi.EngineTurnEvent{Kind: "tool_start"})
	pumpMu.Unlock()

	select {
	case ok := <-steerDone:
		if !ok {
			t.Fatal("expected timeout-bounded ctx and budget prompt")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async budget steer")
	}
	w.Wait()
	if steerCalls.Load() != 1 {
		t.Fatalf("budget steer must fire exactly once, got %d", steerCalls.Load())
	}

	// 验证 SteerTimeout 生效：卡死的 SteerTurn 会按时收到 ctx.Done()。
	timedOut := make(chan error, 1)
	w2 := NewBudgetWatcher(BudgetWatcherConfig{
		ParentCtx:    context.Background(),
		SoftLimit:    1,
		SteerTimeout: 40 * time.Millisecond,
		SteerFn: func(ctx context.Context, _ string) error {
			<-ctx.Done()
			timedOut <- ctx.Err()
			return ctx.Err()
		},
	})
	defer w2.Close()
	w2.ObserveStep()
	select {
	case err := <-timedOut:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded from bounded steer timeout, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bounded steer timeout")
	}
	w2.Wait()
}

func TestBudgetWatcherConcurrentObserveCloseWaitRace(t *testing.T) {
	for range 32 {
		var steerCalls atomic.Int32
		w := NewBudgetWatcher(BudgetWatcherConfig{
			ParentCtx:    context.Background(),
			SoftLimit:    2,
			SteerTimeout: 50 * time.Millisecond,
			SteerFn: func(ctx context.Context, _ string) error {
				steerCalls.Add(1)
				return ctx.Err()
			},
		})
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.ObserveStep()
				_ = w.Triggered()
				_ = w.Steps()
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Close()
			w.Close()
		}()
		wg.Wait()
		w.Wait()
		if got := steerCalls.Load(); got > 1 {
			t.Fatalf("expected steer to fire at most once, got %d", got)
		}
	}
}

func TestSessionSyncBarrierDirtyMirrorConcurrentRace(t *testing.T) {
	ws := t.TempDir()
	barrier := NewSessionSyncBarrier(SyncBarrierDeps{})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 40 {
				if id%2 == 0 {
					barrier.OnWorkspaceMutated(ws, "a.go", "b.go")
				} else {
					snap := barrier.PeekDirty(ws)
					if len(snap) > 0 && i%2 == 0 {
						barrier.ConsumeDirtyIfAccepted(ws, snap)
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

type runnerWithRegistry struct {
	*testRunner
	reg *extproviders.AgentRegistry
}

func (r *runnerWithRegistry) AgentRegistry() *extproviders.AgentRegistry { return r.reg }

func TestTurnOnlyTightenedDisablesPreseededAlwaysAllowInUnifiedApproval(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	ws := t.TempDir()
	sum, err := st.CreateInProject(ctx, "p1", ws)
	if err != nil {
		t.Fatal(err)
	}
	k := agent.NewKernel(st, agent.NewRegistry())
	alwaysStore := agent.NewAlwaysAllowStore(ws + "/always.json")
	if err := alwaysStore.Grant(agent.AlwaysAllowGrant{Plugin: "plug.codex", Subject: "exec:git push"}); err != nil {
		t.Fatal(err)
	}
	k.SetAlwaysAllowStore(alwaysStore)

	runner := newTestRunner()
	var approverCalls int
	var gotAllowAlways bool
	runner.onRun = func(runCtx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		tc := runner.boundTC[req.TurnID]
		if tc == nil {
			return pluginapi.EngineTurnResult{}, errors.New("missing bound ToolContext")
		}
		dec, aerr := tc.ApproveDecision(runCtx, agent.ApprovalRequest{
			Plugin:      "plug.codex",
			ToolName:    "exec",
			Subject:     "exec:git push",
			AllowAlways: true,
		})
		if aerr != nil {
			return pluginapi.EngineTurnResult{}, aerr
		}
		if dec != agent.DecisionAllowOnce {
			return pluginapi.EngineTurnResult{}, errors.New("expected DecisionAllowOnce (not AlwaysAllow) in tightened turn_only mode")
		}
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}

	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		Deps:         Deps{Store: st},
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{ApprovalGranularity: pluginapi.EngineApprovalTurnOnly},
	})
	_, err = eng.RunTurn(ctx, k, agent.TurnRequest{
		SessionID:           sum.ID,
		Text:                "push",
		Scope:               workspace.Scope{CWD: ws},
		Permission:          agent.PermissionAuto,
		PermissionTightened: true,
		Approver: func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			approverCalls++
			gotAllowAlways = req.AllowAlways
			return agent.DecisionAlwaysAllow, nil
		},
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if approverCalls != 1 {
		t.Fatalf("pre-seeded AlwaysAllowGrant must NOT bypass human approver in tightened turn_only mode, calls=%d", approverCalls)
	}
	if gotAllowAlways {
		t.Fatal("tightened turn_only mode must clear req.AllowAlways before prompting human")
	}
}

func TestRunOneshotTextStrictTerminalAndEphemeralSessionID(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	runner := newTestRunner()
	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		Deps:         Deps{Store: st},
		AgentID:      "eng-a",
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{OneshotText: true},
	})

	// 1. 非 "done" 终态（max_turns / stalled / 空串）一律返回错误，同时保留真实 Token 用量。
	for _, badReason := range []string{"max_turns", "stalled", "", "error"} {
		runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "partial"})
			return pluginapi.EngineTurnResult{StopReason: badReason, InputTokens: 42, OutputTokens: 9}, nil
		}
		txt, usage, err := eng.RunOneshotText(ctx, "sess-1", "/repo", "m1", "sys", "prompt")
		if err == nil || txt != "" {
			t.Fatalf("stopReason=%q must fail oneshot and return empty text, got txt=%q err=%v", badReason, txt, err)
		}
		if usage.InputTokens != 42 || usage.OutputTokens != 9 {
			t.Fatalf("stopReason=%q must still return real token usage, got %+v", badReason, usage)
		}
	}

	// 2. sessionID 为空（脱离会话直接开 Git 面板）时分配临时隔离协议 ID（绝不写入会话库），StopReason=="done" 成功。
	var gotReq pluginapi.EngineTurnRequest
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotReq = req
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "feat: commit msg", InputTokens: 15, OutputTokens: 5}, nil
	}
	txt, usage, err := eng.RunOneshotText(ctx, "", "/repo", "m1", "sys", "diff")
	if err != nil || txt != "feat: commit msg" || usage.InputTokens != 15 || usage.OutputTokens != 5 {
		t.Fatalf("sessionless oneshot failed: txt=%q usage=%+v err=%v", txt, usage, err)
	}
	if !strings.HasPrefix(gotReq.SessionID, "oneshot-") || !gotReq.ReadOnly || gotReq.Action != "oneshot" {
		t.Fatalf("sessionless oneshot must synthesize ephemeral isolated sessionID, got %+v", gotReq)
	}
	if list, _ := st.List(ctx); len(list) != 0 {
		t.Fatalf("ephemeral oneshot sessionID must never be written to session store, got %+v", list)
	}
}

type mcpSpyRunner struct {
	*testRunner
	bindCalls   int
	unbindCalls int
}

func (m *mcpSpyRunner) BindTurnMCPBridge(_, _, _ string, _ uint64, _, _, _ bool, _ []string, _ *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	m.bindCalls++
	return pluginapi.EngineMCPServer{Name: "plume", URL: "http://127.0.0.1:9999/mcp"}, true, nil
}
func (m *mcpSpyRunner) UnbindTurnMCPBridge(_, _ string) { m.unbindCalls++ }
func (m *mcpSpyRunner) DeleteSessionMCPBridge(_ string) {}

func TestPluginTurnEngineGatesMCPBridgeOnCapability(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	k := agent.NewKernel(st, agent.NewRegistry())

	// 1. Capabilities.MCPBridge == false 时严禁绑定或下发 MCP 桥端点。
	spyOff := &mcpSpyRunner{testRunner: newTestRunner()}
	var gotServersOff []pluginapi.EngineMCPServer
	spyOff.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotServersOff = req.MCPServers
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}
	engOff := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       spyOff,
		Deps:         Deps{Store: st},
		AgentID:      "eng-a",
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{MCPBridge: false},
	})
	if _, err := engOff.RunTurn(ctx, k, agent.TurnRequest{SessionID: sum.ID, Text: "hi"}, agent.TurnCallbacks{}); err != nil {
		t.Fatal(err)
	}
	if spyOff.bindCalls != 0 || len(gotServersOff) != 0 {
		t.Fatalf("MCPBridge=false must not bind/send MCP servers: bindCalls=%d servers=%+v", spyOff.bindCalls, gotServersOff)
	}

	// 2. Capabilities.MCPBridge == true 时正常绑定并在回合结束后解绑。
	spyOn := &mcpSpyRunner{testRunner: newTestRunner()}
	var gotServersOn []pluginapi.EngineMCPServer
	spyOn.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		gotServersOn = req.MCPServers
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
	}
	engOn := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       spyOn,
		Deps:         Deps{Store: st},
		AgentID:      "eng-a",
		Model:        ModelSpec{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{MCPBridge: true},
	})
	if _, err := engOn.RunTurn(ctx, k, agent.TurnRequest{SessionID: sum.ID, Text: "hi again"}, agent.TurnCallbacks{}); err != nil {
		t.Fatal(err)
	}
	if spyOn.bindCalls != 1 || spyOn.unbindCalls != 1 || len(gotServersOn) != 1 {
		t.Fatalf("MCPBridge=true must bind+unbind MCP server: bind=%d unbind=%d servers=%+v", spyOn.bindCalls, spyOn.unbindCalls, gotServersOn)
	}
}
