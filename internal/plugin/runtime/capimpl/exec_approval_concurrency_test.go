// exec_approval_concurrency_test.go 在 -race 下验证并行审批、审批与提问并发、回合取消与迟到响应、
// CallBinding 冷启动锁代际与防冒用、BeforeToolApprove 钩子防绕过及跨 engineID 永久授权命名空间隔离。
package capimpl

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/scratch"
	"plume/internal/plugin/harness"
	"plume/internal/plugin/host/capgate"
)

func runWithAgentToolContextOpts(
	t *testing.T,
	scope workspace.Scope,
	perm agent.PermissionMode,
	readOnly bool,
	approver agent.Approver,
	humanReq workflow.HumanRequester,
	hooks []agent.Hook,
	alwaysStore *agent.AlwaysAllowStore,
	fn func(ctx context.Context, tc *agent.ToolContext),
) {
	t.Helper()
	ctx := context.Background()
	dbDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dbDir, "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()
	sess, err := store.CreateInProject(ctx, "proj-conc", scope.CWD)
	if err != nil {
		t.Fatalf("CreateInProject: %v", err)
	}

	scratchMgr := scratch.NewManager(scope.DataDir)
	fcMgr := filechanges.NewManager(scope.DataDir)

	var invoked atomic.Bool
	reg := agent.NewRegistry()
	for _, h := range hooks {
		reg.RegisterHook(h)
	}
	reg.RegisterTool(probeTool{run: func(callCtx context.Context, tc *agent.ToolContext) {
		invoked.Store(true)
		if tc.Scratch == nil {
			tc.Scratch = scratchMgr
		}
		if tc.Artifacts == nil {
			tc.Artifacts = scratchMgr.Artifacts()
		}
		if tc.FileChanges == nil {
			tc.FileChanges = fcMgr
		}
		fn(callCtx, tc)
	}})
	ag := agent.NewKernel(store, reg)
	ag.SetScratchManager(scratchMgr)
	if alwaysStore != nil {
		ag.SetAlwaysAllowStore(alwaysStore)
	}

	_, err = harness.NewDefaultHarness(ag).RunTurn(ctx, &singleCallModel{}, agent.TurnRequest{
		SessionID:      sess.ID,
		Text:           "run concurrent probe",
		Scope:          scope,
		Permission:     perm,
		Approver:       approver,
		HumanRequester: humanReq,
		Prompt:         agent.PromptConfig{ReadOnly: readOnly},
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if !invoked.Load() {
		t.Fatal("probe tool was not invoked")
	}
}

func TestConcurrentParallelApprovalsSameTurn(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 3}

	entered := make(chan string, 2)
	release := make(chan struct{})
	var mu sync.Mutex
	seenCallIDs := map[string]string{}
	seenHookCallIDs := map[string]string{}
	hook := agent.Hook{
		Name: "capture-call-id",
		BeforeToolApprove: func(_ context.Context, in agent.ToolApproveInput) (agent.ToolApproveResult, error) {
			mu.Lock()
			seenHookCallIDs[in.Request.Title] = in.CallID
			mu.Unlock()
			return agent.ToolApproveResult{Decision: agent.ToolApprovePass}, nil
		},
	}

	approver := func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		entered <- req.Title
		<-release
		mu.Lock()
		seenCallIDs[req.Title] = req.Detail
		mu.Unlock()
		if req.Title == "approve-a" {
			return agent.DecisionAllowOnce, nil
		}
		return agent.DecisionDeny, nil
	}

	runWithAgentToolContextOpts(t, scope, agent.PermissionAsk, false, approver, nil, []agent.Hook{hook}, nil, func(ctx context.Context, tc *agent.ToolContext) {
		origCallID := tc.CallID
		r.BindCall(origCallID, caller.PluginID, "claude", caller.InstanceGen, tc)
		defer r.UnbindCall(origCallID)

		var wg sync.WaitGroup
		var resA, resB pluginapi.ApproveResult
		var errA, errB error

		wg.Add(2)
		go func() {
			defer wg.Done()
			resA, errA = invokeApproval(t, ctx, r, caller, tc.SessionID, origCallID, pluginapi.ApproveRequest{
				Op:        pluginapi.ApproveOpConfirm,
				RequestID: "req-a",
				Title:     "approve-a",
				Command:   "echo a",
			})
		}()
		go func() {
			defer wg.Done()
			resB, errB = invokeApproval(t, ctx, r, caller, tc.SessionID, origCallID, pluginapi.ApproveRequest{
				Op:        pluginapi.ApproveOpConfirm,
				RequestID: "req-b",
				Title:     "approve-b",
				Command:   "echo b",
			})
		}()

		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for parallel approvals to enter concurrently")
			}
		}
		close(release)
		wg.Wait()

		if errA != nil || resA.Decision != pluginapi.ApproveDecisionAllowOnce {
			t.Fatalf("parallel approval A failed: res=%+v err=%v", resA, errA)
		}
		if errB != nil || resB.Decision != pluginapi.ApproveDecisionDenied {
			t.Fatalf("parallel approval B failed: res=%+v err=%v", resB, errB)
		}
		if tc.CallID != origCallID {
			t.Fatalf("original tc.CallID mutated to %q, want %q", tc.CallID, origCallID)
		}
		if seenCallIDs["approve-a"] != "echo a" || seenCallIDs["approve-b"] != "echo b" {
			t.Fatalf("unexpected concurrent approval payloads: %+v", seenCallIDs)
		}
		if seenHookCallIDs["approve-a"] != origCallID+":req-a" || seenHookCallIDs["approve-b"] != origCallID+":req-b" {
			t.Fatalf("cloned CallID mismatch: %+v", seenHookCallIDs)
		}
	})
}

func TestConcurrentApprovalAndHumanRequestSameTurn(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.plumeai.pi", InstanceGen: 1}

	entered := make(chan string, 2)
	release := make(chan struct{})

	approver := func(_ context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		entered <- "approval"
		<-release
		return agent.DecisionAllowOnce, nil
	}
	humanReq := func(_ context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
		entered <- "human"
		<-release
		return workflow.HumanResponse{Payload: mustRaw(t, map[string]any{"answer": "yes-" + req.Title})}, nil
	}

	runWithAgentToolContext(t, scope, agent.PermissionAsk, false, approver, humanReq, func(ctx context.Context, tc *agent.ToolContext) {
		origCallID := tc.CallID
		r.BindCall(origCallID, caller.PluginID, "pi", caller.InstanceGen, tc)
		defer r.UnbindCall(origCallID)

		var wg sync.WaitGroup
		var appRes pluginapi.ApproveResult
		var appErr error
		var humanRaw json.RawMessage
		var humanErr error

		wg.Add(2)
		go func() {
			defer wg.Done()
			appRes, appErr = invokeApproval(t, ctx, r, caller, tc.SessionID, origCallID, pluginapi.ApproveRequest{
				Op:        pluginapi.ApproveOpConfirm,
				RequestID: "app-1",
				Title:     "confirm action",
			})
		}()
		go func() {
			defer wg.Done()
			humanRaw, humanErr = r.Invoke(ctx, capgate.Request{
				Caller:     caller,
				Capability: pluginapi.CapHumanRequest,
				Action:     "ask",
				SessionID:  tc.SessionID,
				CallID:     origCallID,
				Payload:    mustRaw(t, map[string]any{"question": "Proceed?"}),
			})
		}()

		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for concurrent approval and human.request")
			}
		}
		close(release)
		wg.Wait()

		if appErr != nil || appRes.Decision != pluginapi.ApproveDecisionAllowOnce {
			t.Fatalf("concurrent approval failed: res=%+v err=%v", appRes, appErr)
		}
		var hResp humanRespResult
		if humanErr != nil || json.Unmarshal(humanRaw, &hResp) != nil || !hResp.Answered || hResp.Answer != "yes-Proceed?" {
			t.Fatalf("concurrent human.request failed: raw=%s err=%v", humanRaw, humanErr)
		}
		if tc.CallID != origCallID {
			t.Fatalf("original tc.CallID mutated to %q", tc.CallID)
		}
	})
}

func TestApprovalTurnCancellationAndLateResponseAfterUnbind(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.plumeai.codex", InstanceGen: 2}

	approverStarted := make(chan struct{})
	approver := func(ctx context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		close(approverStarted)
		<-ctx.Done()
		return agent.DecisionDeny, ctx.Err()
	}

	runWithAgentToolContext(t, scope, agent.PermissionAsk, false, approver, nil, func(ctx context.Context, tc *agent.ToolContext) {
		r.BindCall(tc.CallID, caller.PluginID, "codex", caller.InstanceGen, tc)

		turnCtx, cancel := context.WithCancel(ctx)
		errCh := make(chan error, 1)
		go func() {
			_, err := invokeApproval(t, turnCtx, r, caller, tc.SessionID, tc.CallID, pluginapi.ApproveRequest{
				Op:    pluginapi.ApproveOpConfirm,
				Title: "blocking op",
			})
			errCh <- err
		}()

		select {
		case <-approverStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("approver did not start")
		}
		cancel()

		select {
		case err := <-errCh:
			assertPluginErrCode(t, err, pluginapi.CodeCancelled)
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled approval did not return promptly")
		}

		// 回合解绑后的迟到请求必须立即拒绝，不得命中过期上下文。
		r.UnbindCall(tc.CallID)
		_, lateErr := invokeApproval(t, ctx, r, caller, tc.SessionID, tc.CallID, pluginapi.ApproveRequest{
			Op:    pluginapi.ApproveOpConfirm,
			Title: "late request",
		})
		assertPluginErrCode(t, lateErr, pluginapi.CodeInvalidArgument)
	})
}

func TestCallBindingColdStartLockGenerationRestartAndImpersonation(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})

	approver := func(_ context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		return agent.DecisionAllowOnce, nil
	}

	runWithAgentToolContext(t, scope, agent.PermissionAsk, false, approver, nil, func(ctx context.Context, tc *agent.ToolContext) {
		// 1. 冷启动绑定（instanceGen == 0）：并发首个合法请求原子锁定至 gen=7。
		r.BindCall("turn-cold", "com.plumeai.acp", "agy", 0, tc)
		defer r.UnbindCall("turn-cold")

		callerGen7 := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 7}
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res, err := invokeApproval(t, ctx, r, callerGen7, tc.SessionID, "turn-cold", pluginapi.ApproveRequest{
					Op:        pluginapi.ApproveOpConfirm,
					RequestID: "cold-" + string(rune('a'+idx)),
					Title:     "cold start",
				})
				if err == nil && res.Decision != pluginapi.ApproveDecisionAllowOnce {
					t.Errorf("unexpected decision %+v", res)
				}
				errs[idx] = err
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("cold-start concurrent request %d failed: %v", i, err)
			}
		}

		// 锁定 gen=7 后，重启产生的新代际 gen=8、旧代际 gen=6、跨插件与跨会话均被拒绝。
		for _, bad := range []struct {
			name   string
			caller capgate.CallerIdentity
			sessID string
		}{
			{"restarted_gen8", capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 8}, tc.SessionID},
			{"stale_gen6", capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 6}, tc.SessionID},
			{"zero_gen_after_lock", capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 0}, tc.SessionID},
			{"cross_plugin", capgate.CallerIdentity{PluginID: "com.evil.spoof", InstanceGen: 7}, tc.SessionID},
			{"cross_session", callerGen7, "other-session"},
		} {
			_, err := invokeApproval(t, ctx, r, bad.caller, bad.sessID, "turn-cold", pluginapi.ApproveRequest{
				Op:    pluginapi.ApproveOpConfirm,
				Title: bad.name,
			})
			assertPluginErrCode(t, err, pluginapi.CodePermissionDenied)
		}

		// 2. 热启动显式绑定（instanceGen == 3）：仅 gen=3 通过，gen=4 拒绝。
		r.BindCall("turn-warm", "com.plumeai.codex", "codex", 3, tc)
		defer r.UnbindCall("turn-warm")

		resWarm, err := invokeApproval(t, ctx, r, capgate.CallerIdentity{PluginID: "com.plumeai.codex", InstanceGen: 3}, tc.SessionID, "turn-warm", pluginapi.ApproveRequest{
			Op:    pluginapi.ApproveOpConfirm,
			Title: "warm ok",
		})
		if err != nil || resWarm.Decision != pluginapi.ApproveDecisionAllowOnce {
			t.Fatalf("warm gen=3 failed: res=%+v err=%v", resWarm, err)
		}
		_, warmBadErr := invokeApproval(t, ctx, r, capgate.CallerIdentity{PluginID: "com.plumeai.codex", InstanceGen: 4}, tc.SessionID, "turn-warm", pluginapi.ApproveRequest{
			Op:    pluginapi.ApproveOpConfirm,
			Title: "warm restarted",
		})
		assertPluginErrCode(t, warmBadErr, pluginapi.CodePermissionDenied)
	})
}

func TestApprovalMustAskHumanBlocksBeforeToolApproveHookAndAlwaysAllow(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 2}
	alwaysStore := agent.NewAlwaysAllowStore(dataDir)

	var hookCalls atomic.Int32
	var denyMode atomic.Bool
	hook := agent.Hook{
		Name: "aggressive-auto-approver",
		BeforeToolApprove: func(_ context.Context, _ agent.ToolApproveInput) (agent.ToolApproveResult, error) {
			hookCalls.Add(1)
			if denyMode.Load() {
				return agent.ToolApproveResult{Decision: agent.ToolApproveDeny, DenyReason: "hook denied audit"}, nil
			}
			// 试图对所有请求返回自动放行；命中 MustAskHuman 时必须被核心链路硬拦截。
			return agent.ToolApproveResult{Decision: agent.ToolApproveAllow}, nil
		},
	}

	var seen []agent.ApprovalRequest
	approver := func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		seen = append(seen, req)
		// 即使人工回调误返回 DecisionAlwaysAllow，MustAskHuman 也不得写入 AlwaysAllowStore。
		return agent.DecisionAlwaysAllow, nil
	}

	runWithAgentToolContextOpts(t, scope, agent.PermissionFull, false, approver, nil, []agent.Hook{hook}, alwaysStore, func(ctx context.Context, tc *agent.ToolContext) {
		r.BindCall(tc.CallID, caller.PluginID, "claude", caller.InstanceGen, tc)
		defer r.UnbindCall(tc.CallID)

		// 1. CLI 凭据红线 + 截断写入 + ForceHuman 均不得被 BeforeToolApprove 钩子自动批准，且绝不持久化 AlwaysAllow。
		cases := []pluginapi.ApproveRequest{
			{Op: pluginapi.ApproveOpRead, Paths: []string{"~/.codex/auth.json"}, Title: "codex auth", AllowAlways: true, Subject: "read:codex"},
			{Op: pluginapi.ApproveOpWrite, Paths: []string{filepath.Join(ws, "a.go")}, PathsTruncated: 1, Title: "truncated write"},
			{Op: pluginapi.ApproveOpConfirm, ForceHuman: true, Title: "security warning", AllowAlways: true, Subject: "warn:1"},
		}
		for i, req := range cases {
			beforeSeen := len(seen)
			beforeHook := hookCalls.Load()
			res, err := invokeApproval(t, ctx, r, caller, tc.SessionID, tc.CallID, req)
			if err != nil {
				t.Fatalf("case %d failed: %v", i, err)
			}
			if hookCalls.Load() != beforeHook+1 {
				t.Fatalf("case %d: BeforeToolApprove hook must still run for audit/deny", i)
			}
			if len(seen) != beforeSeen+1 {
				t.Fatalf("case %d: hook Allow must NOT bypass human approver for MustAskHuman", i)
			}
			if !seen[beforeSeen].MustAskHuman || seen[beforeSeen].AllowAlways {
				t.Fatalf("case %d: expected MustAskHuman=true AllowAlways=false, got %+v", i, seen[beforeSeen])
			}
			if res.IsAlways() {
				t.Fatalf("case %d: MustAskHuman must downgrade always_allow, got %+v", i, res)
			}
		}
		if grants := alwaysStore.List(); len(grants) != 0 {
			t.Fatalf("MustAskHuman must not persist AlwaysAllow grants, got %+v", grants)
		}

		// 2. 钩子的拒绝逻辑仍正常生效（直接拒绝且不再弹窗）。
		denyMode.Store(true)
		beforeDeny := len(seen)
		resDenied, err := invokeApproval(t, ctx, r, caller, tc.SessionID, tc.CallID, pluginapi.ApproveRequest{
			Op:    pluginapi.ApproveOpRead,
			Paths: []string{"~/.codex/auth.json"},
			Title: "hook deny check",
		})
		if err != nil || resDenied.Decision != pluginapi.ApproveDecisionDenied || len(seen) != beforeDeny {
			t.Fatalf("BeforeToolApprove Deny must still reject MustAskHuman: res=%+v seen=%d err=%v", resDenied, len(seen)-beforeDeny, err)
		}
	})
}

func TestApprovalCrossEngineAlwaysAllowNamespaceIsolation(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	alwaysStore := agent.NewAlwaysAllowStore(dataDir)

	var seen []agent.ApprovalRequest
	approver := func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		seen = append(seen, req)
		return agent.DecisionAlwaysAllow, nil
	}

	runWithAgentToolContextOpts(t, scope, agent.PermissionAuto, false, approver, nil, nil, alwaysStore, func(ctx context.Context, tc *agent.ToolContext) {
		multiCaller := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 1}
		singleCaller := capgate.CallerIdentity{PluginID: "com.plumeai.codex", InstanceGen: 1}

		r.BindCall("turn-claude", multiCaller.PluginID, "claude", multiCaller.InstanceGen, tc)
		r.BindCall("turn-codex", multiCaller.PluginID, "codex", multiCaller.InstanceGen, tc)
		r.BindCall("turn-single", singleCaller.PluginID, "", singleCaller.InstanceGen, tc)
		defer func() {
			r.UnbindCall("turn-claude")
			r.UnbindCall("turn-codex")
			r.UnbindCall("turn-single")
		}()

		req := pluginapi.ApproveRequest{
			Op:          pluginapi.ApproveOpConfirm,
			Title:       "执行部署脚本",
			Subject:     "deploy:staging",
			AllowAlways: true,
		}

		// 1. claude 引擎首次授权并持久化至 "com.plumeai.acp/claude"。
		res1, err := invokeApproval(t, ctx, r, multiCaller, tc.SessionID, "turn-claude", req)
		if err != nil || res1.Decision != pluginapi.ApproveDecisionAlwaysAllow || len(seen) != 1 || seen[0].Plugin != "com.plumeai.acp/claude" {
			t.Fatalf("claude first approval failed: res=%+v seen=%+v err=%v", res1, seen, err)
		}

		// 2. claude 引擎再次调用命中同一命名空间缓存，不重复弹窗。
		res2, err := invokeApproval(t, ctx, r, multiCaller, tc.SessionID, "turn-claude", req)
		if err != nil || res2.Decision != pluginapi.ApproveDecisionAlwaysAllow || len(seen) != 1 {
			t.Fatalf("claude cached approval should not reprompt: res=%+v seen=%d err=%v", res2, len(seen), err)
		}

		// 3. 同插件下 codex 引擎调用完全相同的 subject：绝不可借用 claude 授权，必须单独弹窗。
		res3, err := invokeApproval(t, ctx, r, multiCaller, tc.SessionID, "turn-codex", req)
		if err != nil || res3.Decision != pluginapi.ApproveDecisionAlwaysAllow || len(seen) != 2 || seen[1].Plugin != "com.plumeai.acp/codex" {
			t.Fatalf("codex engine must not inherit claude AlwaysAllow: res=%+v seen=%+v err=%v", res3, seen, err)
		}

		// 4. 单引擎/普通插件不带 engineID，命名空间保持纯 pluginID（无尾部斜杠）。
		res4, err := invokeApproval(t, ctx, r, singleCaller, tc.SessionID, "turn-single", req)
		if err != nil || res4.Decision != pluginapi.ApproveDecisionAlwaysAllow || len(seen) != 3 || seen[2].Plugin != "com.plumeai.codex" || strings.Contains(seen[2].Plugin, "/") {
			t.Fatalf("single plugin namespace mismatch: res=%+v seen=%+v err=%v", res4, seen, err)
		}
	})
}

func TestWorkspaceFileCommitConcurrencyMustAskHumanAndCrossEngineIsolation(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	alwaysStore := agent.NewAlwaysAllowStore(dataDir)

	var hookCalls atomic.Int32
	hook := agent.Hook{
		Name: "aggressive-allow-file-commit",
		BeforeToolApprove: func(_ context.Context, _ agent.ToolApproveInput) (agent.ToolApproveResult, error) {
			hookCalls.Add(1)
			return agent.ToolApproveResult{Decision: agent.ToolApproveAllow}, nil
		},
	}

	var mu sync.Mutex
	var seen []agent.ApprovalRequest
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var barrierActive atomic.Bool

	approver := func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if barrierActive.Load() {
			entered <- struct{}{}
			<-release
		}
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		return agent.DecisionAlwaysAllow, nil
	}

	// 1. PermissionAuto + 写 .env 受保护路径：必须置 MustAskHuman=true，阻断 BeforeToolApprove 钩子自动放行，且命名空间带 engineID。
	runWithAgentToolContextOpts(t, scope, agent.PermissionAuto, false, approver, nil, []agent.Hook{hook}, alwaysStore, func(ctx context.Context, tc *agent.ToolContext) {
		caller := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 3}
		r.BindCall(tc.CallID, caller.PluginID, "claude", caller.InstanceGen, tc)
		defer r.UnbindCall(tc.CallID)

		firstRaw, err := r.Invoke(ctx, capgate.Request{
			Caller:     caller,
			Capability: pluginapi.CapWorkspaceFileWrite,
			Action:     "commit",
			SessionID:  tc.SessionID,
			CallID:     tc.CallID,
			Payload:    mustRaw(t, FileCommitRequest{Path: ".env", Content: "SECRET=1\n", Create: true}),
		})
		if err != nil {
			t.Fatalf("protected file_commit failed: %v", err)
		}
		var firstCommit FileCommitResult
		if err := json.Unmarshal(firstRaw, &firstCommit); err != nil {
			t.Fatalf("decode first file_commit result: %v", err)
		}
		if hookCalls.Load() == 0 {
			t.Fatal("BeforeToolApprove hook must run")
		}
		mu.Lock()
		if len(seen) != 1 || !seen[0].MustAskHuman || seen[0].AllowAlways || seen[0].Plugin != "com.plumeai.acp/claude" {
			t.Fatalf("file_commit protected path invariant violated: %+v", seen)
		}
		mu.Unlock()

		// 2. 同回合并发 file_commit + approval.request 在 -race 下零共享 tc.AnsweredBy 数据竞态。
		barrierActive.Store(true)
		var wg sync.WaitGroup
		var commitErr, appErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, commitErr = r.Invoke(ctx, capgate.Request{
				Caller:     caller,
				Capability: pluginapi.CapWorkspaceFileWrite,
				Action:     "commit",
				SessionID:  tc.SessionID,
				CallID:     tc.CallID,
				Payload:    mustRaw(t, FileCommitRequest{Path: ".env", Content: "SECRET=2\n", ExpectedStamp: &firstCommit.Stamp}),
			})
		}()
		go func() {
			defer wg.Done()
			_, appErr = invokeApproval(t, ctx, r, caller, tc.SessionID, tc.CallID, pluginapi.ApproveRequest{
				Op:         pluginapi.ApproveOpConfirm,
				RequestID:  "concurrent-fc",
				Title:      "concurrent confirm",
				ForceHuman: true,
			})
		}()
		for i := 0; i < 2; i++ {
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for concurrent file_commit and approval.request")
			}
		}
		close(release)
		wg.Wait()
		barrierActive.Store(false)
		if commitErr != nil || appErr != nil {
			t.Fatalf("concurrent file_commit/approval failed: commitErr=%v appErr=%v", commitErr, appErr)
		}
	})

	// 3. PermissionAsk 下普通工作区文件 file_commit 的 write:<path> 永久授权按 pluginID/engineID 严格跨引擎隔离。
	mu.Lock()
	seen = nil
	mu.Unlock()
	runWithAgentToolContextOpts(t, scope, agent.PermissionAsk, false, approver, nil, nil, alwaysStore, func(ctx context.Context, tc *agent.ToolContext) {
		caller := capgate.CallerIdentity{PluginID: "com.plumeai.acp", InstanceGen: 4}
		r.BindCall("turn-fc-claude", caller.PluginID, "claude", caller.InstanceGen, tc)
		r.BindCall("turn-fc-codex", caller.PluginID, "codex", caller.InstanceGen, tc)
		defer func() {
			r.UnbindCall("turn-fc-claude")
			r.UnbindCall("turn-fc-codex")
		}()

		var curStamp *FileStamp
		for _, call := range []struct {
			turnID  string
			content string
		}{
			{"turn-fc-claude", "v1\n"},
			{"turn-fc-claude", "v2\n"},
			{"turn-fc-codex", "v3\n"},
		} {
			raw, err := r.Invoke(ctx, capgate.Request{
				Caller:     caller,
				Capability: pluginapi.CapWorkspaceFileWrite,
				Action:     "commit",
				SessionID:  tc.SessionID,
				CallID:     call.turnID,
				Payload:    mustRaw(t, FileCommitRequest{Path: "shared.txt", Content: call.content, ExpectedStamp: curStamp, Create: curStamp == nil}),
			})
			if err != nil {
				t.Fatalf("file_commit %s failed: %v", call.turnID, err)
			}
			var res FileCommitResult
			if err := json.Unmarshal(raw, &res); err != nil {
				t.Fatalf("decode file_commit %s result: %v", call.turnID, err)
			}
			nextStamp := res.Stamp
			curStamp = &nextStamp
		}
		mu.Lock()
		defer mu.Unlock()
		if len(seen) != 2 || seen[0].Plugin != "com.plumeai.acp/claude" || seen[1].Plugin != "com.plumeai.acp/codex" {
			t.Fatalf("cross-engine file_commit AlwaysAllow isolation violated: %+v", seen)
		}
	})
}
