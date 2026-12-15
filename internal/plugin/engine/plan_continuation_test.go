// plan_continuation_test.go 验证外部引擎同会话批准 Plan 后自动衔接唯一一次可写续跑、恢复 FileObserver、防死循环与 Fork 15s 超时。
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
)

func TestPluginTurnEnginePlanApprovalAutoContinuationAndFileObserver(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateContext(ctx, sum.ID, func(cur *session.ContextRecord) {
		cur.PlanMode = true
	}); err != nil {
		t.Fatal(err)
	}

	ws, dataDir := t.TempDir(), t.TempDir()
	target := filepath.Join(ws, "app.txt")
	if err := os.WriteFile(target, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fcMgr := filechanges.NewManager(dataDir)
	reg := agent.NewRegistry()
	kernel := agent.NewKernel(st, reg)
	kernel.SetFileChangesManager(fcMgr)

	runner := newTestRunner()
	runner.enableMCP = true
	var roundNum atomic.Int32
	var stepStartCalls atomic.Int32
	var stepStartAtRound2Start atomic.Int32
	var outerApproved atomic.Bool

	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		n := roundNum.Add(1)
		switch n {
		case 1:
			if !req.ReadOnly {
				t.Errorf("round 1 must run with ReadOnly=true")
			}
			// 模拟外部引擎在规划回合通过 MCP submit_plan 触发同会话批准（开启 auto）。
			runner.mu.Lock()
			tc := runner.boundTC[req.TurnID]
			runner.mu.Unlock()
			if tc == nil || tc.OnPlanApproved == nil {
				t.Errorf("round 1 ToolContext missing OnPlanApproved wrapper")
			} else {
				tc.OnPlanApproved(true)
			}
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "Plan submitted and approved."})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		case 2:
			stepStartAtRound2Start.Store(stepStartCalls.Load())
			if req.ReadOnly || !req.Continue {
				t.Errorf("round 2 must run as writable continuation: readOnly=%v continue=%v", req.ReadOnly, req.Continue)
			}
			if req.PermissionMode != string(agent.PermissionAuto) {
				t.Errorf("enableAuto=true should upgrade round 2 permission to auto, got %q", req.PermissionMode)
			}
			// 模拟外部引擎在可写续跑回合修改工作区文件，验证 FileObserver 已正常启动并记录快照。
			emit(pluginapi.EngineTurnEvent{
				Kind: "tool_start", ToolCallID: "tc-edit-1", ToolName: "edit",
				ToolInput: json.RawMessage(`{"path":"app.txt"}`),
			})
			if werr := os.WriteFile(target, []byte("after plan execution\n"), 0o644); werr != nil {
				return pluginapi.EngineTurnResult{}, werr
			}
			emit(pluginapi.EngineTurnEvent{
				Kind: "tool_done", ToolCallID: "tc-edit-1", ToolName: "edit",
				DiffPath: "app.txt", DiffOld: "before\n", DiffNew: "after plan execution\n",
				PreImageState: pluginapi.EngineFilePreImagePresent,
			})
			emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "Implemented plan."})
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		default:
			t.Errorf("unexpected extra continuation round %d", n)
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
	}

	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:       runner,
		AgentID:      "eng-a",
		Model:        ModelSpec{ProviderID: "eng-a", ModelID: "m1"},
		Capabilities: pluginapi.EngineCapabilities{MCPBridge: true},
		Deps:         Deps{Store: st, FileChanges: fcMgr, DataDir: dataDir},
	})

	res, err := eng.RunTurn(ctx, kernel, agent.TurnRequest{
		SessionID:  sum.ID,
		Text:       "请先制定实现计划再修改 app.txt",
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir},
		Permission: agent.PermissionAsk,
		Prompt:     agent.PromptConfig{ReadOnly: true},
		OnPlanApproved: func(_ bool) {
			outerApproved.Store(true)
		},
	}, agent.TurnCallbacks{
		OnStepStart: func(_ int, _ int) {
			stepStartCalls.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if roundNum.Load() != 2 {
		t.Fatalf("expected exactly 2 rounds (plan + writable continuation), got %d", roundNum.Load())
	}
	if !outerApproved.Load() {
		t.Fatal("expected original req.OnPlanApproved callback to fire")
	}
	if stepStartAtRound2Start.Load() != 1 {
		t.Fatalf("expected OnStepStart called once before round 2 starts, got %d", stepStartAtRound2Start.Load())
	}
	if stepStartCalls.Load() < 1 {
		t.Fatalf("expected OnStepStart called during continuation, got %d", stepStartCalls.Load())
	}
	if len(runner.mcpBindCalls) != 2 || !runner.mcpBindCalls[0].readOnly || !runner.mcpBindCalls[0].planMode ||
		runner.mcpBindCalls[1].readOnly || runner.mcpBindCalls[1].planMode {
		t.Fatalf("unexpected MCP bind transitions: %+v", runner.mcpBindCalls)
	}
	if res.Reply.FileChanges == nil || len(res.Reply.FileChanges.IDs) != 1 {
		t.Fatalf("continuation turn must activate FileObserver and record 1 file change, got %+v", res.Reply.FileChanges)
	}
	if _, err := fcMgr.UndoFiles(sum.ID, ws, res.Reply.FileChanges.IDs, nil); err != nil {
		t.Fatalf("UndoFiles failed: %v", err)
	}
	gotDisk, err := os.ReadFile(target)
	if err != nil || string(gotDisk) != "before\n" {
		t.Fatalf("undo after continuation edit must restore original content, got=%q err=%v", string(gotDisk), err)
	}

	// 验证不会重复追加用户消息（仅首轮落库 1 条用户消息）。
	msgs, err := st.Messages(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	userCount := 0
	for _, m := range msgs {
		if m.Role == "user" && !m.IsToolResultOnly() {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("continuation turn must not duplicate user message, got userCount=%d", userCount)
	}
}

func TestPluginTurnEnginePlanContinuationCappedAndSkippedOnError(t *testing.T) {
	ctx := context.Background()

	t.Run("max_one_continuation_anti_loop", func(t *testing.T) {
		st := openTestStore(t)
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		runner := newTestRunner()
		var calls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			calls.Add(1)
			runner.mu.Lock()
			tc := runner.boundTC[req.TurnID]
			runner.mu.Unlock()
			if tc != nil && tc.OnPlanApproved != nil {
				tc.OnPlanApproved(false)
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
		}
		eng := NewPluginTurnEngine(PluginEngineConfig{
			Runner:  runner,
			AgentID: "eng-a",
			Model:   ModelSpec{ProviderID: "eng-a", ModelID: "m1"},
			Deps:    Deps{Store: st},
		})
		_, err = eng.RunTurn(ctx, nil, agent.TurnRequest{
			SessionID: sum.ID,
			Text:      "plan loop guard",
			Prompt:    agent.PromptConfig{ReadOnly: true},
		}, agent.TurnCallbacks{})
		if err != nil {
			t.Fatalf("RunTurn failed: %v", err)
		}
		if calls.Load() != 2 {
			t.Fatalf("continuation must be capped at 1 (total 2 rounds), got %d", calls.Load())
		}
	})

	t.Run("no_continuation_when_planning_round_fails", func(t *testing.T) {
		st := openTestStore(t)
		sum, err := st.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		runner := newTestRunner()
		var calls atomic.Int32
		runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
			calls.Add(1)
			runner.mu.Lock()
			tc := runner.boundTC[req.TurnID]
			runner.mu.Unlock()
			if tc != nil && tc.OnPlanApproved != nil {
				tc.OnPlanApproved(false)
			}
			return pluginapi.EngineTurnResult{StopReason: "error"}, errors.New("plan round aborted")
		}
		eng := NewPluginTurnEngine(PluginEngineConfig{
			Runner:  runner,
			AgentID: "eng-a",
			Model:   ModelSpec{ProviderID: "eng-a", ModelID: "m1"},
			Deps:    Deps{Store: st},
		})
		if _, err := eng.RunTurn(ctx, nil, agent.TurnRequest{
			SessionID: sum.ID,
			Text:      "fail after approve",
			Prompt:    agent.PromptConfig{ReadOnly: true},
		}, agent.TurnCallbacks{}); err == nil {
			t.Fatal("expected error from failed round 1")
		}
		if calls.Load() != 1 {
			t.Fatalf("failed/cancelled planning round must not trigger continuation, got calls=%d", calls.Load())
		}
	})
}

func TestOnSessionForkedTimeoutAlignedTo15Seconds(t *testing.T) {
	runner := newTestRunner()
	var remaining time.Duration
	runner.onRun = func(ctx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if req.Action != "fork" {
			t.Errorf("expected action=fork, got %q", req.Action)
		}
		dl, ok := ctx.Deadline()
		if !ok {
			t.Error("expected OnSessionForked context to carry deadline")
		} else {
			remaining = time.Until(dl)
		}
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	eng := NewPluginTurnEngine(PluginEngineConfig{
		Runner:  runner,
		AgentID: "eng-a",
		Model:   ModelSpec{ProviderID: "eng-a", ModelID: "m1"},
	})
	if err := eng.OnSessionForked(context.Background(), "src-s", "dst-s", 3); err != nil {
		t.Fatalf("OnSessionForked failed: %v", err)
	}
	if remaining < 12*time.Second || remaining > 16*time.Second {
		t.Fatalf("OnSessionForked timeout must align to 15s (exceeding 10s plugin RPC), got remaining=%v", remaining)
	}
}
