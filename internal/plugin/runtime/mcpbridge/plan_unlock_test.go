// plan_unlock_test.go 验证 mcpbridge 基于原子状态动态解锁 Plan 只读态、submit_plan 续跑附注以及并发读写的零数据竞态。
package mcpbridge

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

type dynamicPlanStubTool struct {
	name string
	exec func(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput
}

func (t *dynamicPlanStubTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: t.name, Description: t.name}
}
func (t *dynamicPlanStubTool) ReadOnly() bool { return false }
func (t *dynamicPlanStubTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	return t.exec(ctx, tc, raw)
}

func TestBridgeDynamicUnlockAfterPlanApprovedAndSubmitNote(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "read_only_tool", readOnly: true})
	var lastWritePerm atomic.Value
	reg.RegisterTool(&dynamicPlanStubTool{
		name: "custom_write",
		exec: func(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			if tc != nil {
				lastWritePerm.Store(tc.Permission)
			}
			return agent.ToolOutput{Content: "write-ok"}
		},
	})
	reg.RegisterTool(&dynamicPlanStubTool{
		name: "submit_plan",
		exec: func(_ context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
			var in struct {
				Mode       string `json:"mode"`
				EnableAuto bool   `json:"enableAuto"`
			}
			_ = json.Unmarshal(raw, &in)
			switch in.Mode {
			case "approve":
				if tc != nil && tc.OnPlanApproved != nil {
					tc.OnPlanApproved(in.EnableAuto)
				}
				return agent.ToolOutput{Content: "Plan approved by user."}
			case "handoff":
				return agent.ToolOutput{Content: "Handed off to new session.", Terminate: "done"}
			default:
				return agent.ToolOutput{Content: "Keep planning."}
			}
		},
	})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	client := newLoopbackHTTPClient()

	var outerApproved atomic.Bool
	tc := &agent.ToolContext{
		SessionID:         "s-plan-unlock",
		TurnID:            "t-plan-1",
		IsTopLevel:        true,
		Permission:        agent.PermissionAsk,
		EffectiveReadOnly: true,
		OnPlanApproved: func(_ bool) {
			outerApproved.Store(true)
		},
	}

	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID:  "s-plan-unlock",
		TurnID:     "t-plan-1",
		IsTopLevel: true,
		ReadOnly:   true,
		PlanMode:   true,
		ToolCtx:    tc,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn failed: ok=%v err=%v", ok, err)
	}

	// 1. 批准前：custom_write 不可见且不可调用；submit_plan 走 Keep planning / Handoff 不附加续跑提示且保持只读。
	_, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	for _, tl := range decodeToolList(t, body) {
		if tl.Name == "custom_write" {
			t.Fatal("批准前 custom_write 不应出现在只读 Plan tools/list 中")
		}
	}
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{"mode": "keep"}},
	})
	keepRes := decodeCallResult(t, body)
	if keepRes.IsError || strings.Contains(string(body), externalPlanApprovedContinuationNote) {
		t.Fatalf("Keep planning 不应附注续跑提示：%s", body)
	}
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{"mode": "handoff"}},
	})
	if strings.Contains(string(body), externalPlanApprovedContinuationNote) {
		t.Fatalf("Handoff 新会话执行不应附注同会话续跑提示：%s", body)
	}

	// 2. 同会话批准 Plan：submit_plan 经原子状态解锁 mcpbridge 且不原地改写调用方共享的 tc 字段。
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{"mode": "approve", "enableAuto": true}},
	})
	approveRes := decodeCallResult(t, body)
	if approveRes.IsError || !strings.Contains(string(body), externalPlanApprovedContinuationNote) {
		t.Fatalf("同会话批准 Plan 必须附注结束规划回合提示，got=%s", body)
	}
	if !outerApproved.Load() {
		t.Fatal("期望上层 tc.OnPlanApproved 回调被转发触发")
	}
	if !tc.EffectiveReadOnly || tc.Permission != agent.PermissionAsk {
		t.Fatalf("调用方共享的 *agent.ToolContext 不得被原地改写：ro=%v perm=%q", tc.EffectiveReadOnly, tc.Permission)
	}

	// 3. 批准后无需重绑：tools/list 立即暴露 custom_write，且 tools/call 可正常执行写工具并继承 enableAuto。
	_, body = postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/list"})
	foundWrite := false
	for _, tl := range decodeToolList(t, body) {
		if tl.Name == "custom_write" {
			foundWrite = true
			break
		}
	}
	if !foundWrite {
		t.Fatalf("批准 Plan 解锁后 tools/list 应立即开放 custom_write：%s", body)
	}
	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
	})
	if env := decodeRPCReply(t, body); env.Error != nil {
		t.Fatalf("批准 Plan 解锁后 custom_write 不应报 RPC 错误：%s", body)
	}
	if res := decodeCallResult(t, body); res.IsError {
		t.Fatalf("批准 Plan 解锁后 custom_write 应允许执行，got=%s", body)
	}
	if gotPerm, _ := lastWritePerm.Load().(agent.PermissionMode); gotPerm != agent.PermissionAuto {
		t.Fatalf("enableAuto=true 解锁后写工具副本权限应升级为 auto，got=%q", gotPerm)
	}
}

func TestBridgeConcurrentPlanUnlockWithToolsListCallAndSharedToolContextRace(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "read_only_tool", readOnly: true})
	reg.RegisterTool(&stubTool{name: "custom_write", readOnly: false})
	approveEntered := make(chan struct{})
	releaseApprove := make(chan struct{})
	reg.RegisterTool(&dynamicPlanStubTool{
		name: "submit_plan",
		exec: func(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			close(approveEntered)
			<-releaseApprove
			if tc != nil && tc.OnPlanApproved != nil {
				tc.OnPlanApproved(true)
			}
			return agent.ToolOutput{Content: "Plan approved concurrently."}
		},
	})

	kernel := agent.NewKernel(nil, reg)
	var approvedCount atomic.Int32
	sharedTC := kernel.NewExternalToolContext(context.Background(), agent.TurnRequest{
		SessionID:  "s-race-plan",
		TurnID:     "t-race-1",
		Permission: agent.PermissionAsk,
		Prompt:     agent.PromptConfig{ReadOnly: true},
		OnPlanApproved: func(_ bool) {
			approvedCount.Add(1)
		},
	}, true, true)

	srv := NewServer(ServerConfig{Registry: reg, ToolExecutor: kernel.ExecuteExternalTool})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID:  "s-race-plan",
		TurnID:     "t-race-1",
		IsTopLevel: true,
		ReadOnly:   true,
		PlanMode:   true,
		ToolCtx:    sharedTC,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn failed: ok=%v err=%v", ok, err)
	}

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup

	// 并发 HTTP 协程持续请求 tools/list 与 tools/call（只读与写工具），叠加模拟 capimpl 并发拷贝共享 sharedTC。
	for g := range 3 {
		readerWG.Add(1)
		go func(workerID int) {
			defer readerWG.Done()
			cli := newLoopbackHTTPClient()
			for i := 0; ; i++ {
				select {
				case <-stopReaders:
					return
				default:
				}
				switch (workerID + i) % 3 {
				case 0:
					_, _ = postJSONRPC(t, cli, ep, map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/list"})
				case 1:
					_, _ = postJSONRPC(t, cli, ep, map[string]any{
						"jsonrpc": "2.0", "id": i + 1, "method": "tools/call",
						"params": map[string]any{"name": "read_only_tool", "arguments": map[string]any{}},
					})
				default:
					_, _ = postJSONRPC(t, cli, ep, map[string]any{
						"jsonrpc": "2.0", "id": i + 1, "method": "tools/call",
						"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
					})
				}
			}
		}(g)
	}

	// 模拟 capimpl.cloneToolContextForRequest 与 evaluateStructuredApproval 并发无锁读取共享 *agent.ToolContext。
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for {
			select {
			case <-stopReaders:
				return
			default:
				cp := *sharedTC
				if !cp.EffectiveReadOnly || cp.Permission != agent.PermissionAsk {
					t.Errorf("共享 external ToolContext 必须保持只读不可变，got ro=%v perm=%q", cp.EffectiveReadOnly, cp.Permission)
					return
				}
			}
		}
	}()

	approveDone := make(chan string, 1)
	go func() {
		cli := newLoopbackHTTPClient()
		_, body := postJSONRPC(t, cli, ep, map[string]any{
			"jsonrpc": "2.0", "id": 999, "method": "tools/call",
			"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{}},
		})
		approveDone <- string(body)
	}()

	<-approveEntered
	close(releaseApprove)
	approveBody := <-approveDone
	close(stopReaders)
	readerWG.Wait()

	if approvedCount.Load() != 1 {
		t.Fatalf("expected OnPlanApproved called once, got %d", approvedCount.Load())
	}
	if !strings.Contains(approveBody, externalPlanApprovedContinuationNote) {
		t.Fatalf("concurrent submit_plan approval missing continuation note: %s", approveBody)
	}

	// 并发收束后立即发起写工具调用验证已彻底解锁。
	cli := newLoopbackHTTPClient()
	_, body := postJSONRPC(t, cli, ep, map[string]any{
		"jsonrpc": "2.0", "id": 1000, "method": "tools/call",
		"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
	})
	if env := decodeRPCReply(t, body); env.Error != nil {
		t.Fatalf("post-approval custom_write returned RPC error: %s", body)
	}
	if res := decodeCallResult(t, body); res.IsError {
		t.Fatalf("post-approval custom_write must succeed, got %s", body)
	}
}

func TestBridgePlanApprovedRefusesAutoUpgradeWhenPermissionTightened(t *testing.T) {
	reg := agent.NewRegistry()
	var gotWritePerm atomic.Value
	reg.RegisterTool(&dynamicPlanStubTool{
		name: "custom_write",
		exec: func(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			if tc != nil {
				gotWritePerm.Store(tc.Permission)
			}
			return agent.ToolOutput{Content: "write-checked"}
		},
	})
	reg.RegisterTool(&dynamicPlanStubTool{
		name: "submit_plan",
		exec: func(_ context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
			if tc != nil && tc.OnPlanApproved != nil {
				tc.OnPlanApproved(true)
			}
			return agent.ToolOutput{Content: "Plan approved."}
		},
	})

	kernel := agent.NewKernel(nil, reg)
	// 模拟 step 粒度外部引擎（如 com.plumeai.acp）：PermissionTightened=true 且 DisableAlwaysAllow=false。
	tc := kernel.NewExternalToolContext(context.Background(), agent.TurnRequest{
		SessionID:           "s-tight-plan",
		TurnID:              "t-tight-1",
		Permission:          agent.PermissionAsk,
		PermissionTightened: true,
		Prompt:              agent.PromptConfig{ReadOnly: true},
	}, true, true)
	if !tc.PermissionTightened || tc.DisableAlwaysAllow {
		t.Fatalf("expected PermissionTightened=true and DisableAlwaysAllow=false, got tight=%v disableAlways=%v",
			tc.PermissionTightened, tc.DisableAlwaysAllow)
	}

	srv := NewServer(ServerConfig{Registry: reg, ToolExecutor: kernel.ExecuteExternalTool})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID:  "s-tight-plan",
		TurnID:     "t-tight-1",
		IsTopLevel: true,
		ReadOnly:   true,
		PlanMode:   true,
		ToolCtx:    tc,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn failed: ok=%v err=%v", ok, err)
	}

	client := newLoopbackHTTPClient()
	_, body := postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{}},
	})
	if decodeCallResult(t, body).IsError {
		t.Fatalf("submit_plan failed: %s", body)
	}

	_, body = postJSONRPC(t, client, ep, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
	})
	if decodeCallResult(t, body).IsError {
		t.Fatalf("custom_write failed: %s", body)
	}
	if perm, _ := gotWritePerm.Load().(agent.PermissionMode); perm != agent.PermissionAsk {
		t.Fatalf("PermissionTightened=true 时即使 enableAuto=true 也严禁静默提权到 auto，got=%q", perm)
	}
}
