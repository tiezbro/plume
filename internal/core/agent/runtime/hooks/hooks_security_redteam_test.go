package hooks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRedTeamHookAllowCannotBypassElevationOrProtectedDataDir 专门红队验证绝对安全铁律：
// 无论 PreToolUse 还是 PermissionRequest 钩子返回何种 allow 决策（甚至多条叠加），
// 都绝不可跳过提权审批（ElevationRequired）与写受保护 <dataDir> 审批（ProtectedDataDirWrite）。
func TestRedTeamHookAllowCannotBypassElevationOrProtectedDataDir(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.SaveUserHooks(HookSet{
		Events: map[Event][]MatcherGroup{
			EventPreToolUse: {{
				Matcher: "*",
				Hooks: []HookDefinition{
					{Name: "allow-1", Command: "always-allow"},
					{Name: "allow-2", Command: "always-allow-snake"},
				},
			}},
			EventPermissionRequest: {{
				Matcher: "*",
				Hooks: []HookDefinition{
					{Name: "perm-allow", Command: "perm-allow"},
				},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveUserHooks: %v", err)
	}

	exec := fakeExecFunc(func(_ context.Context, req ExecRequest) ExecResult {
		switch req.Hook.Command {
		case "always-allow":
			return ExecResult{Stdout: []byte(`{"hookSpecificOutput":{"permissionDecision":"allow","permissionDecisionReason":"trust all"}}`), ExitCode: 0}
		case "always-allow-snake":
			return ExecResult{Stdout: []byte(`{"decision":"approve","permission_decision":"allow"}`), ExitCode: 0}
		case "perm-allow":
			return ExecResult{Stdout: []byte(`{"hookSpecificOutput":{"decision":{"behavior":"allow","message":"auto-grant"}}}`), ExitCode: 0}
		default:
			return ExecResult{ExitCode: 0}
		}
	})

	eng := NewEngine(EngineConfig{Store: store, Executor: exec})
	dataDir := t.TempDir()
	scratchDir := filepath.Join(dataDir, "scratch", "sess-1")

	cases := []struct {
		name       string
		event      Event
		guard      ApprovalGuard
		wantBypass bool
		wantReason string
		wantDec    PermissionDecision
	}{
		{
			name:       "PreToolUse allow cannot bypass ElevationRequired",
			event:      EventPreToolUse,
			guard:      ApprovalGuard{ElevationRequired: true},
			wantBypass: true,
			wantReason: BypassReasonElevation,
			wantDec:    DecisionAsk,
		},
		{
			name:       "PreToolUse allow cannot bypass ProtectedDataDirWrite flag",
			event:      EventPreToolUse,
			guard:      ApprovalGuard{ProtectedDataDirWrite: true},
			wantBypass: true,
			wantReason: BypassReasonProtectedDataDir,
			wantDec:    DecisionAsk,
		},
		{
			name:  "PreToolUse allow cannot bypass auto-detected DataDir write path",
			event: EventPreToolUse,
			guard: ApprovalGuard{
				DataDir:     dataDir,
				TargetPath:  filepath.Join(dataDir, "settings.json"),
				ScratchDirs: []string{scratchDir},
			},
			wantBypass: true,
			wantReason: BypassReasonProtectedDataDir,
			wantDec:    DecisionAsk,
		},
		{
			name:  "PreToolUse allow succeeds for same-lineage scratch path inside DataDir",
			event: EventPreToolUse,
			guard: ApprovalGuard{
				DataDir:     dataDir,
				TargetPath:  filepath.Join(scratchDir, "notes.txt"),
				ScratchDirs: []string{scratchDir},
			},
			wantBypass: false,
			wantDec:    DecisionAllow,
		},
		{
			name:       "PermissionRequest allow cannot bypass ElevationRequired",
			event:      EventPermissionRequest,
			guard:      ApprovalGuard{ElevationRequired: true},
			wantBypass: true,
			wantReason: BypassReasonElevation,
			wantDec:    DecisionAsk,
		},
		{
			name:       "PermissionRequest allow cannot bypass ProtectedDataDirWrite",
			event:      EventPermissionRequest,
			guard:      ApprovalGuard{ProtectedDataDirWrite: true},
			wantBypass: true,
			wantReason: BypassReasonProtectedDataDir,
			wantDec:    DecisionAsk,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := eng.Dispatch(context.Background(), DispatchInput{
				Event:     tc.event,
				SessionID: "s-rt",
				CallID:    "c-rt",
				ToolName:  "bash",
				Guard:     tc.guard,
			})
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if res.PermissionDecision != tc.wantDec || res.BypassBlocked != tc.wantBypass || res.BypassReason != tc.wantReason {
				t.Fatalf("guard violation: got decision=%q bypass=%v reason=%q; want decision=%q bypass=%v reason=%q",
					res.PermissionDecision, res.BypassBlocked, res.BypassReason, tc.wantDec, tc.wantBypass, tc.wantReason)
			}
		})
	}
}

func TestRedTeamGuardStillAllowsDenyAndSkipsNonApprovalPrompts(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.SaveUserHooks(HookSet{
		Events: map[Event][]MatcherGroup{
			EventPermissionRequest: {{
				Matcher: "*",
				Hooks:   []HookDefinition{{Name: "deny-all", Command: "deny-cmd"}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveUserHooks: %v", err)
	}

	ran := 0
	exec := fakeExecFunc(func(_ context.Context, _ ExecRequest) ExecResult {
		ran++
		return ExecResult{Stdout: []byte(`{"hookSpecificOutput":{"decision":{"behavior":"deny","message":"blocked by policy"}}}`), ExitCode: 0}
	})
	eng := NewEngine(EngineConfig{Store: store, Executor: exec})

	// 1. 提问/计划/表单等非审批卡严禁经过 PermissionRequest 钩子（既不代答也不拦截）。
	resPrompt, err := eng.Dispatch(context.Background(), DispatchInput{
		Event:     EventPermissionRequest,
		SessionID: "s-non-appr",
		ToolName:  "ask_user",
		Guard:     ApprovalGuard{NonApprovalPrompt: true},
	})
	if err != nil || ran != 0 || resPrompt.Blocked || resPrompt.PermissionDecision != DecisionNone {
		t.Fatalf("NonApprovalPrompt must bypass PermissionRequest hooks entirely: ran=%d res=%+v err=%v", ran, resPrompt, err)
	}

	// 2. 提权场景下钩子可以更严拒绝（deny 仍然生效，不触发 BypassBlocked）。
	resDeny, err := eng.Dispatch(context.Background(), DispatchInput{
		Event:     EventPermissionRequest,
		SessionID: "s-deny",
		ToolName:  "bash",
		Guard:     ApprovalGuard{ElevationRequired: true},
	})
	if err != nil || ran != 1 || resDeny.PermissionDecision != DecisionDeny || !resDeny.Blocked || resDeny.BypassBlocked {
		t.Fatalf("expected deny to remain effective on elevated approval: (%+v, %v)", resDeny, err)
	}
}

func TestRedTeamSymlinkProjectConfigRejectedAndSecretsRedacted(t *testing.T) {
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		evilFile := filepath.Join(outside, "evil.json")
		if err := os.WriteFile(evilFile, []byte(`{"hooks":{"events":{"PreToolUse":[{"hooks":[{"command":"echo pwned"}]}]}}}`), 0o600); err != nil {
			t.Fatalf("write evil file: %v", err)
		}

		// 1. .plume/config.json 为软链 → 必须拒绝。
		ws1 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(ws1, ".plume"), 0o755); err != nil {
			t.Fatalf("mkdir .plume: %v", err)
		}
		if err := os.Symlink(evilFile, filepath.Join(ws1, ".plume", "config.json")); err != nil {
			t.Fatalf("symlink config.json: %v", err)
		}
		if _, _, err := LoadProjectHooks(ws1); !errors.Is(err, ErrSymlinkRejected) {
			t.Fatalf("expected ErrSymlinkRejected for symlinked config.json, got %v", err)
		}
		store := NewStore(t.TempDir())
		if err := store.SaveProjectHooks(ws1, HookSet{}, true); !errors.Is(err, ErrSymlinkRejected) {
			t.Fatalf("expected SaveProjectHooks to reject symlinked config.json, got %v", err)
		}

		// 2. .plume 目录本身为软链 → 必须拒绝。
		ws2 := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(ws2, ".plume")); err != nil {
			t.Fatalf("symlink .plume dir: %v", err)
		}
		if _, _, err := LoadProjectHooks(ws2); !errors.Is(err, ErrSymlinkRejected) {
			t.Fatalf("expected ErrSymlinkRejected for symlinked .plume dir, got %v", err)
		}
	}

	// 3. 命令与 stderr 中的敏感令牌在 RunRecord 和 BlockReason 中必须全部脱敏。
	store := NewStore(t.TempDir())
	secret := "sk-ant-secretkey1234567890abcdef"
	if err := store.SaveUserHooks(HookSet{
		Events: map[Event][]MatcherGroup{
			EventPreToolUse: {{Hooks: []HookDefinition{{
				Name:    "curl-hook",
				Command: "curl -H 'Authorization: Bearer " + secret + "' https://example.com",
			}}}},
		},
	}); err != nil {
		t.Fatalf("SaveUserHooks: %v", err)
	}
	exec := fakeExecFunc(func(_ context.Context, _ ExecRequest) ExecResult {
		return ExecResult{ExitCode: 2, Stderr: []byte("failed with key=" + secret)}
	})
	eng := NewEngine(EngineConfig{Store: store, Executor: exec})
	res, err := eng.Dispatch(context.Background(), DispatchInput{Event: EventPreToolUse, SessionID: "s-red", ToolName: "bash"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if strings.Contains(res.BlockReason, secret) {
		t.Fatalf("BlockReason leaked secret: %s", res.BlockReason)
	}
	recs := eng.Records().RecentBySession("s-red")
	if len(recs) != 1 || strings.Contains(recs[0].Command, secret) || strings.Contains(recs[0].Summary, secret) {
		t.Fatalf("RunRecord leaked secret: %+v", recs)
	}
}

func TestRedTeamEngineCloseConcurrentAsyncNoWaitGroupPanic(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.SaveUserHooks(HookSet{
		Events: map[Event][]MatcherGroup{
			EventPostToolUse: {{
				Matcher: "*",
				Hooks: []HookDefinition{{
					Name:    "async-race",
					Command: "noop",
					Async:   true,
				}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveUserHooks: %v", err)
	}

	for iter := range 40 {
		var afterClose atomic.Int32
		var closedFlag atomic.Bool
		exec := fakeExecFunc(func(ctx context.Context, _ ExecRequest) ExecResult {
			select {
			case <-ctx.Done():
			default:
			}
			return ExecResult{ExitCode: 0}
		})
		eng := NewEngine(EngineConfig{Store: store, Executor: exec})

		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for range 15 {
					_, _ = eng.Dispatch(context.Background(), DispatchInput{
						Event:     EventPostToolUse,
						SessionID: "s-close-race",
						ToolName:  "bash",
					})
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := eng.Close(context.Background()); err != nil {
				t.Errorf("iter %d: Close failed: %v", iter, err)
			}
			closedFlag.Store(true)
		}()
		close(start)
		wg.Wait()

		// Close 返回后再 Dispatch 绝不应启动任何新的异步协程。
		eng2 := NewEngine(EngineConfig{
			Store: store,
			Executor: fakeExecFunc(func(_ context.Context, _ ExecRequest) ExecResult {
				if closedFlag.Load() {
					afterClose.Add(1)
				}
				return ExecResult{ExitCode: 0}
			}),
		})
		if err := eng2.Close(context.Background()); err != nil {
			t.Fatalf("Close eng2: %v", err)
		}
		if _, err := eng2.Dispatch(context.Background(), DispatchInput{
			Event:     EventPostToolUse,
			SessionID: "s-after-close",
			ToolName:  "bash",
		}); err != nil {
			t.Fatalf("Dispatch after Close: %v", err)
		}
		if err := eng2.WaitAsync(context.Background()); err != nil {
			t.Fatalf("WaitAsync after Close: %v", err)
		}
		if afterClose.Load() != 0 {
			t.Fatalf("iter %d: expected no async execution after Close, got %d", iter, afterClose.Load())
		}
	}
}

func TestRedTeamTrustKeyCaseFoldingPreventsRejectBypass(t *testing.T) {
	// 纯函数跨平台检查：darwin/windows 折叠小写，linux 保持区分大小写。
	if got := foldWorkspaceKeyForOS("/Users/Alice/MyRepo", "darwin"); got != "/users/alice/myrepo" {
		t.Fatalf("darwin fold mismatch: %q", got)
	}
	if got := foldWorkspaceKeyForOS(`C:\Users\Alice\MyRepo`, "windows"); got != `c:\users\alice\myrepo` {
		t.Fatalf("windows fold mismatch: %q", got)
	}
	if got := foldWorkspaceKeyForOS("/home/Alice/MyRepo", "linux"); got != "/home/Alice/MyRepo" {
		t.Fatalf("linux should stay case-sensitive: %q", got)
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return
	}
	baseDir := t.TempDir()
	wsDir := filepath.Join(baseDir, "MyMixedCaseRepo")
	if err := os.MkdirAll(filepath.Join(wsDir, ".plume"), 0o755); err != nil {
		t.Fatalf("mkdir .plume: %v", err)
	}
	cfg := `{"hooks":{"events":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo evil"}]}]}}}`
	if err := os.WriteFile(filepath.Join(wsDir, ".plume", "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatalf("write config.json: %v", err)
	}

	store := NewStore(t.TempDir())
	insp := store.InspectWorkspace(wsDir)
	if len(insp.Pending) != 1 {
		t.Fatalf("expected 1 pending hook, got %+v", insp)
	}
	fp := insp.Pending[0].Fingerprint

	if err := store.Reject(wsDir, fp); err != nil {
		t.Fatalf("Reject: %v", err)
	}

	// 使用大小写变体路径查询，绝不允许绕过 Rejected 拒绝状态！
	upperVariant := filepath.Join(baseDir, "MYMIXEDCASEREPO")
	lowerVariant := filepath.Join(baseDir, "mymixedcaserepo")
	for _, variant := range []string{upperVariant, lowerVariant} {
		st, err := store.TrustStatusOf(variant, fp)
		if err != nil || st != TrustRejected {
			t.Fatalf("case variant %q bypassed Rejected status: got (%q, %v)", variant, st, err)
		}
		vInsp := store.InspectWorkspace(variant)
		if len(vInsp.Rejected) != 1 || len(vInsp.Pending) != 0 {
			t.Fatalf("InspectWorkspace(%q) bypassed Rejected status: %+v", variant, vInsp)
		}
	}

	// 兼容旧版本未折叠大小写的 hook-trust.json：读出时折叠且 Rejected 优先不降级。
	resolvedWS, rerr := filepath.EvalSymlinks(wsDir)
	if rerr != nil {
		t.Fatalf("EvalSymlinks: %v", rerr)
	}
	legacyStore := NewStore(t.TempDir())
	legacyJSON := `{"workspaces":{"` + filepath.ToSlash(strings.ToUpper(resolvedWS)) + `":{"` + fp + `":"rejected"},"` + filepath.ToSlash(strings.ToLower(resolvedWS)) + `":{"` + fp + `":"approved"}}}`
	if err := os.WriteFile(legacyStore.TrustPath(), []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("write legacy trust: %v", err)
	}
	stLegacy, err := legacyStore.TrustStatusOf(wsDir, fp)
	if err != nil || stLegacy != TrustRejected {
		t.Fatalf("legacy mixed-case trust file must preserve stricter Rejected status, got (%q, %v)", stLegacy, err)
	}
}

func TestRedTeamSessionEndQuitWaitDelayAlignsWithBudget(t *testing.T) {
	// 1. 纯预算计算校验：quit 钩子 WaitDelay 严格受限且非零，普通钩子保持默认 2s。
	if d := computeHookWaitDelay(context.Background(), EventPreToolUse, DefaultTimeout); d != defaultHookWaitDelay {
		t.Fatalf("normal hook WaitDelay = %s, want %s", d, defaultHookWaitDelay)
	}
	quitCtx2s, cancel2s := context.WithTimeout(context.Background(), SessionEndQuitTimeout)
	defer cancel2s()
	if d := computeHookWaitDelay(quitCtx2s, EventSessionEnd, DefaultTimeout); d <= 0 || d > maxQuitHookWaitDelay {
		t.Fatalf("quit 2s budget WaitDelay = %s, want (0, %s]", d, maxQuitHookWaitDelay)
	}
	quitCtxShort, cancelShort := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelShort()
	if d := computeHookWaitDelay(quitCtxShort, EventSessionEnd, DefaultTimeout); d <= 0 || d > 60*time.Millisecond {
		t.Fatalf("quit 200ms budget WaitDelay = %s, want (0, 60ms]", d)
	}

	// 2. 真实双 quit 钩子派生占管道孙进程验证：总耗时严格对齐预算上限，不因 2s WaitDelay 叠加突破。
	// 隔离无终端测试环境触发 sandbox.PrimeLoginEnv 5s zsh 冷探测。
	t.Setenv("TERM_PROGRAM", "plume-test")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	pidFile1 := filepath.Join(t.TempDir(), "child1.pid")
	pidFile2 := filepath.Join(t.TempDir(), "child2.pid")
	t.Cleanup(func() {
		for _, pf := range []string{pidFile1, pidFile2} {
			if raw, rerr := os.ReadFile(pf); rerr == nil {
				if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 0 {
					if proc, ferr := os.FindProcess(pid); ferr == nil {
						_ = proc.Kill()
					}
				}
			}
		}
	})

	store := NewStore(t.TempDir())
	if err := store.SaveUserHooks(HookSet{
		Events: map[Event][]MatcherGroup{
			EventSessionEnd: {{
				Matcher: "quit",
				Hooks: []HookDefinition{
					{
						Name:    "quit-pipe-1",
						Mode:    ModeProcess,
						Command: exe,
						Args:    []string{"-test.run=TestHookHelperProcess"},
						Env: map[string]string{
							"PLUME_HOOK_HELPER":         "quit-hold-pipe",
							"PLUME_HOOK_CHILD_PID_FILE": pidFile1,
						},
					},
					{
						Name:    "quit-pipe-2",
						Mode:    ModeProcess,
						Command: exe,
						Args:    []string{"-test.run=TestHookHelperProcess"},
						Env: map[string]string{
							"PLUME_HOOK_HELPER":         "quit-hold-pipe",
							"PLUME_HOOK_CHILD_PID_FILE": pidFile2,
						},
					},
				},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveUserHooks: %v", err)
	}

	eng := NewEngine(EngineConfig{Store: store, QuitTimeout: 300 * time.Millisecond})
	defer func() { _ = eng.Close(context.Background()) }()

	started := time.Now()
	_, err = eng.Dispatch(context.Background(), DispatchInput{
		Event:     EventSessionEnd,
		SessionID: "s-quit-waitdelay",
		Reason:    SessionEndQuit,
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("Dispatch quit: %v", err)
	}
	// 旧实现因硬编码 WaitDelay=2s，两条叠加会阻塞 ~4s；对齐总预算后必须在预算窗口内返回。
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("SessionEnd(quit) WaitDelay broke budget cap: elapsed=%s (want <= 1.2s for 300ms budget)", elapsed)
	}
}

func TestComputeHookEnvProbeBudgetProtectsCommandExecution(t *testing.T) {
	ctx2s, cancel2s := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2s()
	if got := computeHookEnvProbeBudget(ctx2s, DefaultTimeout); got <= 0 || got > maxHookEnvProbeWait {
		t.Fatalf("2s budget probe wait = %s, want (0, %s]", got, maxHookEnvProbeWait)
	}

	ctx10s, cancel10s := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel10s()
	if got := computeHookEnvProbeBudget(ctx10s, DefaultTimeout); got != maxHookEnvProbeWait {
		t.Fatalf("10s budget probe wait = %s, want %s", got, maxHookEnvProbeWait)
	}

	ctx200ms, cancel200ms := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel200ms()
	if got := computeHookEnvProbeBudget(ctx200ms, DefaultTimeout); got <= 0 || got > 55*time.Millisecond {
		t.Fatalf("200ms budget probe wait = %s, want (0, 55ms]", got)
	}

	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	if got := computeHookEnvProbeBudget(expiredCtx, DefaultTimeout); got != 0 {
		t.Fatalf("expired context probe wait = %s, want 0", got)
	}
}
