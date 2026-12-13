// mock_engine_integration_test.go 通过真实回环 HTTP mcpbridge.Server 端到端实证：
// 1. 声明 NativeTools 不含 subagents（且 L1 能力全 false）的 Mock 外部引擎全矩阵差集过滤、顶层/子会话隔离与父回合取消级联；
// 2. 8 组原生工具差集映射完整性（含 schedule 的 cron_* 前缀匹配）；
// 3. 三项安全与可用性加固（PlanMode submit_plan 放行、pluginID/instanceGen 令牌轮换、纯资源桥不断连）及并发竞态回归。
package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/workspace/resources"
)

func registerAllEightGroupTools(t *testing.T, reg *agent.Registry, taskExec func(ctx context.Context, tc *agent.ToolContext, in json.RawMessage) agent.ToolOutput) {
	t.Helper()
	// 1. fs
	reg.RegisterTool(&stubTool{name: "read", readOnly: true})
	reg.RegisterTool(&stubTool{name: "write", readOnly: false})
	reg.RegisterTool(&stubTool{name: "edit", readOnly: false})
	reg.RegisterTool(&stubTool{name: "ls", readOnly: true})
	// 2. shell
	reg.RegisterTool(&stubTool{name: "bash", readOnly: false})
	reg.RegisterTool(&stubTool{name: "bash_output", readOnly: true})
	// 3. search
	reg.RegisterTool(&stubTool{name: "glob", readOnly: true})
	reg.RegisterTool(&stubTool{name: "grep", readOnly: true})
	// 4. monitor
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "monitor", readOnly: true}, topLevelOnly: true})
	// 5. subagents（顶层 task/stop_subagent，子会话 yield）
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "task", readOnly: false, exec: taskExec}, topLevelOnly: true})
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "stop_subagent", readOnly: false}, topLevelOnly: true})
	reg.RegisterTool(&stubTool{name: "yield", readOnly: false})
	// 6. web
	reg.RegisterTool(&stubTool{name: "web_search", readOnly: true})
	reg.RegisterTool(&stubTool{name: "web_fetch", readOnly: true})
	// 7. interaction
	reg.RegisterTool(&stubTool{name: "ask_user", readOnly: true})
	reg.RegisterTool(&stubTool{name: "todo_write", readOnly: false})
	// 8. schedule
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "schedule_wakeup", readOnly: false}, topLevelOnly: true})
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "cron_create", readOnly: false}, topLevelOnly: true})
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "cron_list", readOnly: true}, topLevelOnly: true})
	reg.RegisterTool(&topLevelStubTool{stubTool: stubTool{name: "cron_delete", readOnly: false}, topLevelOnly: true})
}

func toolNamesFromList(t *testing.T, client *http.Client, ep Endpoint) []string {
	t.Helper()
	resp, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%s", resp.StatusCode, body)
	}
	tools := decodeToolList(t, body)
	names := make([]string, 0, len(tools))
	for _, tl := range tools {
		names = append(names, tl.Name)
	}
	slices.Sort(names)
	return names
}

func TestMockExternalEngineMissingSubagentsFullMatrixAndCascadeCancel(t *testing.T) {
	// 模拟一个 L1 能力全 false、NativeTools 声明含 fs/shell/search 但缺少 subagents 的外部引擎。
	mockDecl := pluginapi.EngineDecl{
		ID:           "mock-minimal",
		DisplayName:  "Mock Minimal Engine",
		ModelMode:    pluginapi.EngineModelModeOwnModels,
		Capabilities: pluginapi.EngineCapabilities{}, // L1 能力全部为 false
		NativeTools:  []string{GroupFS, GroupShell, GroupSearch},
	}
	if mockDecl.Capabilities.NativeSubagents || mockDecl.Capabilities.MCPBridge {
		t.Fatalf("expected all L1 capabilities false, got %+v", mockDecl.Capabilities)
	}

	taskStarted := make(chan struct{})
	taskCancelled := make(chan struct{})
	reg := agent.NewRegistry()
	registerAllEightGroupTools(t, reg, func(ctx context.Context, _ *agent.ToolContext, in json.RawMessage) agent.ToolOutput {
		if strings.Contains(string(in), `"hold":true`) {
			close(taskStarted)
			<-ctx.Done()
			close(taskCancelled)
			return agent.ToolOutput{Content: "subagent cancelled", IsError: true, Status: "stopped"}
		}
		return agent.ToolOutput{Content: "dispatched:" + string(in)}
	})
	reg.RegisterTool(&stubTool{name: "memory_search", readOnly: true})

	ag := agent.NewKernel(nil, reg)
	srv := NewServer(ServerConfig{Registry: reg, ToolExecutor: ag.ExecuteExternalTool})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	client := newLoopbackHTTPClient()

	// 1. 顶层会话：fs/shell/search 全部过滤掉；未声明的 subagents 自动补齐 task + stop_subagent（不含 yield），
	//    同时未声明的 monitor/web/interaction/schedule 与非分组工具 memory_search 均可见。
	epTop, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "mock-top",
		TurnID:      "turn-top-1",
		PluginID:    "vendor.mock-engine",
		InstanceGen: 1,
		NativeTools: mockDecl.NativeTools,
		IsTopLevel:  true,
		ToolCtx:     ag.NewExternalToolContext(context.Background(), agent.TurnRequest{SessionID: "mock-top", TurnID: "turn-top-1"}, false, true),
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn top failed: ok=%v err=%v", ok, err)
	}

	gotTop := toolNamesFromList(t, client, epTop)
	for _, excluded := range []string{"read", "write", "edit", "ls", "bash", "bash_output", "glob", "grep", "yield"} {
		if slices.Contains(gotTop, excluded) {
			t.Fatalf("top-level tools/list must exclude %q, got %v", excluded, gotTop)
		}
	}
	for _, want := range []string{"task", "stop_subagent", "monitor", "web_search", "web_fetch", "ask_user", "todo_write", "schedule_wakeup", "cron_create", "cron_list", "cron_delete", "memory_search"} {
		if !slices.Contains(gotTop, want) {
			t.Fatalf("top-level tools/list missing %q, got %v", want, gotTop)
		}
	}

	// 顶层可调用 task 与 stop_subagent，但调用被过滤掉的 read 与子会话专属 yield 均返回 -32602。
	_, body := postJSONRPC(t, client, epTop, map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": "tools/call",
		"params": map[string]any{"name": "task", "arguments": map[string]any{"role": "explore"}},
	})
	if res := decodeCallResult(t, body); res.IsError || !strings.Contains(fmt.Sprint(res.Content[0]["text"]), "dispatched:") {
		t.Fatalf("expected top-level task call to succeed, got %+v", res)
	}
	for _, forbidden := range []string{"read", "bash", "grep", "yield"} {
		_, body = postJSONRPC(t, client, epTop, map[string]any{
			"jsonrpc": "2.0", "id": 11, "method": "tools/call",
			"params": map[string]any{"name": forbidden, "arguments": map[string]any{}},
		})
		if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
			t.Fatalf("expected -32602 for forbidden top-level tool %q, got %s", forbidden, body)
		}
	}

	// 2. 子会话：NativeTools 声明其余 7 组但仍不含 subagents，子会话仅暴露 yield，绝不暴露 task/stop_subagent。
	epChild, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "mock-child",
		TurnID:      "turn-child-1",
		PluginID:    "vendor.mock-engine",
		InstanceGen: 1,
		NativeTools: []string{GroupFS, GroupShell, GroupSearch, GroupMonitor, GroupWeb, GroupInteraction, GroupSchedule},
		IsTopLevel:  false,
		ToolCtx:     ag.NewExternalToolContext(context.Background(), agent.TurnRequest{SessionID: "mock-child", TurnID: "turn-child-1"}, false, false),
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn child failed: ok=%v err=%v", ok, err)
	}
	gotChild := toolNamesFromList(t, client, epChild)
	if !slices.Equal(gotChild, []string{"memory_search", "yield"}) {
		t.Fatalf("child session must expose only [memory_search yield], got %v", gotChild)
	}
	_, body = postJSONRPC(t, client, epChild, map[string]any{
		"jsonrpc": "2.0", "id": 20, "method": "tools/call",
		"params": map[string]any{"name": "yield", "arguments": map[string]any{"summary": "done"}},
	})
	if res := decodeCallResult(t, body); res.IsError || res.Content[0]["text"] != "ok:yield" {
		t.Fatalf("expected child yield call to succeed, got %+v", res)
	}
	for _, forbidden := range []string{"task", "stop_subagent", "read", "web_search", "ask_user", "cron_create"} {
		_, body = postJSONRPC(t, client, epChild, map[string]any{
			"jsonrpc": "2.0", "id": 21, "method": "tools/call",
			"params": map[string]any{"name": forbidden, "arguments": map[string]any{}},
		})
		if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
			t.Fatalf("expected -32602 for forbidden child tool %q, got %s", forbidden, body)
		}
	}

	// 3. 父回合 UnbindTurn 必须经 turnCtx 级联取消在途子代理 task 工具调用。
	callResCh := make(chan callResultWire, 1)
	go func() {
		_, respBody := postJSONRPC(t, client, epTop, map[string]any{
			"jsonrpc": "2.0", "id": 30, "method": "tools/call",
			"params": map[string]any{"name": "task", "arguments": map[string]any{"hold": true}},
		})
		callResCh <- decodeCallResult(t, respBody)
	}()
	select {
	case <-taskStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight task call to start")
	}
	srv.UnbindTurn("mock-top", "turn-top-1")
	select {
	case <-taskCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("UnbindTurn failed to cascade cancel in-flight task call via turnCtx")
	}
	select {
	case res := <-callResCh:
		if !res.IsError {
			t.Fatalf("expected cancelled in-flight task to return isError=true, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled task HTTP response")
	}
}

func TestEightGroupNativeToolsDeclarativeMatrix(t *testing.T) {
	if groups := AllNativeToolGroups(); len(groups) != 8 {
		t.Fatalf("expected 8 canonical groups, got %v", groups)
	}
	for _, g := range AllNativeToolGroups() {
		if !pluginapi.ValidEngineNativeToolGroup(g) {
			t.Fatalf("group %q not in pluginapi whitelist", g)
		}
	}

	reg := agent.NewRegistry()
	registerAllEightGroupTools(t, reg, nil)
	reg.RegisterTool(&stubTool{name: "cron_custom_job", readOnly: true})

	// 显式空切片 []string{}：引擎无任何原生工具，顶层应补齐除 yield 外的全部 8 组工具。
	defsEmpty := CollectAllowedToolsWithOptions(reg, "s1", ToolFilterOptions{
		IsTopLevel:  true,
		NativeTools: []string{},
	})
	namesEmpty := make([]string, 0, len(defsEmpty))
	for _, d := range defsEmpty {
		namesEmpty = append(namesEmpty, d.Name)
	}
	if len(namesEmpty) != 20 || slices.Contains(namesEmpty, "yield") {
		t.Fatalf("explicit empty NativeTools should expose all 20 top-level grouped tools (excluding yield), got %d: %v", len(namesEmpty), namesEmpty)
	}

	groupTools := map[string][]string{
		GroupFS:          {"read", "write", "edit", "ls"},
		GroupShell:       {"bash", "bash_output"},
		GroupSearch:      {"glob", "grep"},
		GroupMonitor:     {"monitor"},
		GroupSubagents:   {"task", "stop_subagent"},
		GroupWeb:         {"web_search", "web_fetch"},
		GroupInteraction: {"ask_user", "todo_write"},
		GroupSchedule:    {"schedule_wakeup", "cron_create", "cron_list", "cron_delete", "cron_custom_job"},
	}
	for grp, wantHidden := range groupTools {
		defs := CollectAllowedToolsWithOptions(reg, "s1", ToolFilterOptions{
			IsTopLevel:  true,
			NativeTools: []string{grp},
		})
		got := make(map[string]bool, len(defs))
		for _, d := range defs {
			got[d.Name] = true
		}
		for _, hidden := range wantHidden {
			if got[hidden] {
				t.Fatalf("group %q excluded, but tool %q still visible", grp, hidden)
			}
		}
		if len(got) != 20-len(wantHidden) {
			t.Fatalf("group %q excluded: expected %d remaining tools, got %d", grp, 20-len(wantHidden), len(got))
		}
	}

	// 声明全部 8 组后，8 组内置工具全部被过滤清零。
	defsAll := CollectAllowedToolsWithOptions(reg, "s1", ToolFilterOptions{
		IsTopLevel:  true,
		NativeTools: AllNativeToolGroups(),
	})
	if len(defsAll) != 0 {
		t.Fatalf("expected 0 tools when all 8 groups declared native, got %+v", defsAll)
	}
}

func TestHardening1PlanModeAllowsSubmitPlanTopLevelOnly(t *testing.T) {
	var execCalls atomic.Int32
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{
		name:     "submit_plan",
		readOnly: false, // 明确 ReadOnly()==false，模拟真实 submitPlanTool
		exec: func(_ context.Context, _ *agent.ToolContext, in json.RawMessage) agent.ToolOutput {
			execCalls.Add(1)
			return agent.ToolOutput{Content: "plan_submitted:" + string(in)}
		},
	})
	reg.RegisterTool(&stubTool{name: "custom_write", readOnly: false})
	reg.RegisterTool(&stubTool{name: "custom_read", readOnly: true})

	for _, useKernel := range []bool{false, true} {
		t.Run(fmt.Sprintf("kernel=%v", useKernel), func(t *testing.T) {
			var execFn ToolExecutor
			var ag *agent.Kernel
			if useKernel {
				ag = agent.NewKernel(nil, reg)
				execFn = ag.ExecuteExternalTool
			}
			srv := NewServer(ServerConfig{Registry: reg, ToolExecutor: execFn})
			t.Cleanup(func() { _ = srv.Close(context.Background()) })
			client := newLoopbackHTTPClient()

			// 1. 顶层 PlanMode=true + ReadOnly=true：submit_plan 必须可见且可调用，普通写工具仍禁止。
			var topTC *agent.ToolContext
			if ag != nil {
				topTC = ag.NewExternalToolContext(context.Background(), agent.TurnRequest{SessionID: "s-plan-top", TurnID: "t1"}, true, true)
			}
			epPlan, ok, err := srv.BindTurn(TurnBinding{
				SessionID:  "s-plan-top",
				TurnID:     "t1",
				IsTopLevel: true,
				ReadOnly:   true,
				PlanMode:   true,
				ToolCtx:    topTC,
			})
			if err != nil || !ok {
				t.Fatalf("BindTurn plan top failed: ok=%v err=%v", ok, err)
			}
			names := toolNamesFromList(t, client, epPlan)
			if !slices.Equal(names, []string{"custom_read", "submit_plan"}) {
				t.Fatalf("top-level PlanMode tools/list want [custom_read submit_plan], got %v", names)
			}
			before := execCalls.Load()
			_, body := postJSONRPC(t, client, epPlan, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{"title": "Refactor"}},
			})
			if res := decodeCallResult(t, body); res.IsError || !strings.Contains(fmt.Sprint(res.Content[0]["text"]), "plan_submitted:") {
				t.Fatalf("expected submit_plan allowed in top-level PlanMode, got %+v", res)
			}
			if execCalls.Load() != before+1 {
				t.Fatalf("expected submit_plan executed once")
			}
			_, body = postJSONRPC(t, client, epPlan, map[string]any{
				"jsonrpc": "2.0", "id": 2, "method": "tools/call",
				"params": map[string]any{"name": "custom_write", "arguments": map[string]any{}},
			})
			if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
				t.Fatalf("expected custom_write still blocked in PlanMode, got %s", body)
			}

			// 2. 顶层普通 ReadOnly=true（PlanMode=false）：submit_plan 必须隐藏且禁止调用。
			epRO, ok, err := srv.BindTurn(TurnBinding{
				SessionID:  "s-ro-noplan",
				TurnID:     "t1",
				IsTopLevel: true,
				ReadOnly:   true,
				PlanMode:   false,
			})
			if err != nil || !ok {
				t.Fatalf("BindTurn ro failed: ok=%v err=%v", ok, err)
			}
			if names := toolNamesFromList(t, client, epRO); slices.Contains(names, "submit_plan") {
				t.Fatalf("submit_plan must not appear when PlanMode=false, got %v", names)
			}
			_, body = postJSONRPC(t, client, epRO, map[string]any{
				"jsonrpc": "2.0", "id": 3, "method": "tools/call",
				"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{}},
			})
			if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
				t.Fatalf("expected submit_plan rejected when PlanMode=false, got %s", body)
			}

			// 3. 子会话即使 PlanMode=true 也严禁列出或调用 submit_plan。
			epChild, ok, err := srv.BindTurn(TurnBinding{
				SessionID:  "s-plan-child",
				TurnID:     "t1",
				IsTopLevel: false,
				ReadOnly:   true,
				PlanMode:   true,
			})
			if err != nil || !ok {
				t.Fatalf("BindTurn child plan failed: ok=%v err=%v", ok, err)
			}
			if names := toolNamesFromList(t, client, epChild); slices.Contains(names, "submit_plan") {
				t.Fatalf("child session must never list submit_plan, got %v", names)
			}
			_, body = postJSONRPC(t, client, epChild, map[string]any{
				"jsonrpc": "2.0", "id": 4, "method": "tools/call",
				"params": map[string]any{"name": "submit_plan", "arguments": map[string]any{}},
			})
			if env := decodeRPCReply(t, body); env.Error == nil || env.Error.Code != rpcCodeInvalidParams {
				t.Fatalf("child session must reject submit_plan call, got %s", body)
			}
		})
	}
}

func TestHardening2BearerTokenRotationOnPluginSwitchOrGenerationChange(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(&stubTool{name: "collab_echo", readOnly: true})

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })
	client := newLoopbackHTTPClient()

	// 同插件同代际复用同一 Bearer 令牌。
	epA1, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "sess-rot", TurnID: "t1", PluginID: "vendor.alpha", InstanceGen: 1, IsTopLevel: true,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn alpha#1 failed: ok=%v err=%v", ok, err)
	}
	epA1Next, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "sess-rot", TurnID: "t2", PluginID: "vendor.alpha", InstanceGen: 1, IsTopLevel: true,
	})
	if err != nil || !ok || epA1Next.Headers["Authorization"] != epA1.Headers["Authorization"] {
		t.Fatalf("same (pluginID, instanceGen) should reuse bearer token: ep1=%+v ep2=%+v err=%v", epA1, epA1Next, err)
	}

	// 1. 插件热重载换代（instanceGen 1 -> 2）：立即轮换 Bearer 令牌，旧令牌 401。
	epA2, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "sess-rot", TurnID: "t3", PluginID: "vendor.alpha", InstanceGen: 2, IsTopLevel: true,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn alpha#2 failed: ok=%v err=%v", ok, err)
	}
	if epA2.Headers["Authorization"] == epA1.Headers["Authorization"] {
		t.Fatal("instanceGen change must rotate bearer token")
	}
	if resp, _ := postJSONRPC(t, client, epA1, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale token after instanceGen bump expected 401, got %d", resp.StatusCode)
	}
	if resp, _ := postJSONRPC(t, client, epA2, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "ping"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("new token after instanceGen bump expected 200, got %d", resp.StatusCode)
	}
	// 同插件旧代际（instanceGen 1 < 2）必须被拒绝且不得轮换新代际令牌。
	if _, okStale, errStale := srv.BindTurn(TurnBinding{
		SessionID: "sess-rot", TurnID: "t3-stale", PluginID: "vendor.alpha", InstanceGen: 1, IsTopLevel: true,
	}); errStale == nil || okStale {
		t.Fatalf("stale instanceGen 1 after 2 must be rejected, got ok=%v err=%v", okStale, errStale)
	} else {
		var perr *pluginapi.Error
		if !errors.As(errStale, &perr) || perr.Code != pluginapi.CodeProcessExited {
			t.Fatalf("stale instanceGen error = %v, want CodeProcessExited", errStale)
		}
	}
	if resp, _ := postJSONRPC(t, client, epA2, map[string]any{"jsonrpc": "2.0", "id": 21, "method": "ping"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("gen2 token must remain valid after rejected stale gen1 bind, got %d", resp.StatusCode)
	}

	// 2. 同会话切换插件（vendor.alpha -> vendor.beta）：立即轮换 Bearer 令牌，旧插件令牌 401。
	epB1, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "sess-rot", TurnID: "t4", PluginID: "vendor.beta", InstanceGen: 1, IsTopLevel: true,
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn beta#1 failed: ok=%v err=%v", ok, err)
	}
	if epB1.Headers["Authorization"] == epA2.Headers["Authorization"] {
		t.Fatal("pluginID switch must rotate bearer token")
	}
	if resp, _ := postJSONRPC(t, client, epA2, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale token after plugin switch expected 401, got %d", resp.StatusCode)
	}
	if resp, _ := postJSONRPC(t, client, epB1, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "ping"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("new token after plugin switch expected 200, got %d", resp.StatusCode)
	}

	// 3. 并发换代与请求竞态回归：确保 -race 零数据竞争，乱序落后的同插件旧代际返回 CodeProcessExited。
	var (
		wg          sync.WaitGroup
		succeeded   atomic.Int64
		staleReject atomic.Int64
	)
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			c := newLoopbackHTTPClient()
			for i := range 15 {
				ep, ok, berr := srv.BindTurn(TurnBinding{
					SessionID:   "sess-rot-race",
					TurnID:      fmt.Sprintf("t-%d-%d", id, i),
					PluginID:    fmt.Sprintf("vendor.p%d", i%2),
					InstanceGen: uint64(i + 1),
					IsTopLevel:  true,
				})
				if berr != nil {
					var perr *pluginapi.Error
					if errors.As(berr, &perr) && perr.Code == pluginapi.CodeProcessExited && !ok {
						staleReject.Add(1)
						continue
					}
					t.Errorf("concurrent BindTurn unexpected failure: ok=%v err=%v", ok, berr)
					return
				}
				if !ok {
					t.Errorf("concurrent BindTurn returned ok=false with nil error")
					return
				}
				succeeded.Add(1)
				req, _ := http.NewRequest(http.MethodPost, ep.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", ep.Headers["Authorization"])
				resp, derr := c.Do(req)
				if derr != nil {
					t.Errorf("concurrent ping failed: %v", derr)
					return
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusUnauthorized {
					t.Errorf("unexpected status %d during concurrent rotation", resp.StatusCode)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if succeeded.Load() == 0 {
		t.Fatalf("expected concurrent BindTurn rotations to succeed at least once (staleReject=%d)", staleReject.Load())
	}
}

func TestHardening3PureResourceBridgeWhenZeroToolsAllowed(t *testing.T) {
	reg := agent.NewRegistry()
	registerAllEightGroupTools(t, reg, nil)

	router := resources.NewRouter()
	for _, spec := range []struct {
		scheme, uri, body string
	}{
		{resources.SchemeSkill, "skill://review", "skill body"},
		{resources.SchemeAgent, "agent://sa-42", "agent output"},
		{resources.SchemeArtifact, "artifact://out-1", "artifact payload"},
		{resources.SchemeScratch, "scratch://notes.md", "scratch memo"},
	} {
		sp := spec
		if err := router.Register(&resources.FuncHandler{
			SchemeName: sp.scheme,
			Desc:       sp.scheme + " resources",
			ListFn: func(context.Context, resources.Scope) ([]resources.Entry, error) {
				return []resources.Entry{{Value: sp.uri, Description: sp.scheme}}, nil
			},
			ResolveFn: func(_ context.Context, parsed resources.ParsedURL, _ resources.Scope) (resources.Resource, error) {
				if parsed.Raw != sp.uri {
					return resources.Resource{}, resources.ErrNotFound
				}
				return resources.Resource{URL: sp.uri, Content: sp.body, ContentType: "text/plain"}, nil
			},
		}); err != nil {
			t.Fatalf("register %s: %v", sp.scheme, err)
		}
	}

	srv := NewServer(ServerConfig{Registry: reg})
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	// 1. 声明全部 8 组且无资源路由器（或空路由器）时，仍短路不启监听。
	emptyRouter := resources.NewRouter()
	for _, tc := range []*agent.ToolContext{nil, {}, {Resources: emptyRouter}} {
		if ep, ok, err := srv.BindTurn(TurnBinding{
			SessionID:   "sess-zero",
			TurnID:      "t1",
			NativeTools: AllNativeToolGroups(),
			IsTopLevel:  true,
			ToolCtx:     tc,
		}); err != nil || ok || ep.URL != "" {
			t.Fatalf("expected short-circuit without readable resources, got ep=%+v ok=%v err=%v", ep, ok, err)
		}
	}

	// 2. 即使全部 8 组都被差集过滤掉（len(defs)==0），只要绑定了可读资源路由器仍建桥成功。
	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID:   "sess-res-bridge",
		TurnID:      "t1",
		PluginID:    "vendor.full-native",
		InstanceGen: 1,
		NativeTools: AllNativeToolGroups(),
		IsTopLevel:  true,
		ToolCtx:     &agent.ToolContext{SessionID: "sess-res-bridge", Resources: router},
	})
	if err != nil || !ok || ep.ToolCount != 0 || ep.URL == "" {
		t.Fatalf("expected pure-resource bridge active with ToolCount=0, got ep=%+v ok=%v err=%v", ep, ok, err)
	}

	client := newLoopbackHTTPClient()
	// tools/list 返回空列表。
	if names := toolNamesFromList(t, client, ep); len(names) != 0 {
		t.Fatalf("expected 0 tools in pure-resource bridge, got %v", names)
	}
	// resources/list 暴露 4 种协议资源。
	_, body := postJSONRPC(t, client, ep, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/list"})
	var listRes mcpResourcesListResult
	if err := json.Unmarshal(decodeRPCReply(t, body).Result, &listRes); err != nil {
		t.Fatalf("decode resources/list: %v", err)
	}
	if len(listRes.Resources) != 4 {
		t.Fatalf("expected 4 readable resources, got %+v", listRes.Resources)
	}
	// resources/read 可读取 skill:// / agent:// / artifact:// / scratch://。
	for i, tc := range []struct{ uri, want string }{
		{"skill://review", "skill body"},
		{"agent://sa-42", "agent output"},
		{"artifact://out-1", "artifact payload"},
		{"scratch://notes.md", "scratch memo"},
	} {
		_, body = postJSONRPC(t, client, ep, map[string]any{
			"jsonrpc": "2.0", "id": 10 + i, "method": "resources/read",
			"params": map[string]any{"uri": tc.uri},
		})
		env := decodeRPCReply(t, body)
		if env.Error != nil {
			t.Fatalf("resources/read %s failed: %+v", tc.uri, env.Error)
		}
		var readRes mcpReadResourceResult
		if err := json.Unmarshal(env.Result, &readRes); err != nil || len(readRes.Contents) != 1 || readRes.Contents[0].Text != tc.want {
			t.Fatalf("resources/read %s unexpected: %+v", tc.uri, readRes)
		}
	}

	// 即使 Server.reg == nil（纯资源桥），也允许建桥并读取资源。
	resOnlySrv := NewServer(ServerConfig{})
	t.Cleanup(func() { _ = resOnlySrv.Close(context.Background()) })
	epNilReg, ok, err := resOnlySrv.BindTurn(TurnBinding{
		SessionID:  "sess-nil-reg",
		TurnID:     "t1",
		IsTopLevel: true,
		ToolCtx:    &agent.ToolContext{SessionID: "sess-nil-reg", Resources: router},
	})
	if err != nil || !ok || epNilReg.ToolCount != 0 {
		t.Fatalf("expected nil-registry pure-resource bridge ok=true, got ep=%+v ok=%v err=%v", epNilReg, ok, err)
	}
	_, body = postJSONRPC(t, client, epNilReg, map[string]any{
		"jsonrpc": "2.0", "id": 20, "method": "resources/read",
		"params": map[string]any{"uri": "skill://review"},
	})
	if env := decodeRPCReply(t, body); env.Error != nil {
		t.Fatalf("nil-registry resources/read failed: %+v", env.Error)
	}
}
