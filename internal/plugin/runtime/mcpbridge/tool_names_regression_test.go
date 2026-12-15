package mcpbridge

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"plume/internal/core/agent"
)

func TestWireToolNameBridge(t *testing.T) {
	const canonical = "plume.subagents/task"
	const reserved = "plume_subagents__task_516af4dc"
	const wire = "plume_subagents__task_e1ed40eb"
	const stop = "plume_subagents__stop_subagent_cfa46e14"
	const spawn = "plume_spawn-session__spawn_session_69d2cc43"
	const yield = "plume_subagents__yield_06a7efb6"
	const other = "other_plugin__task_eee60a64"
	reg := agent.NewRegistry()
	for _, name := range []string{
		canonical, reserved, "plume.subagents/stop_subagent", "plume.subagents/yield",
		"plume.spawn-session/spawn_session", "other.plugin/task", "submit_plan",
	} {
		reg.RegisterTool(stubBridgeTool{name: name})
	}
	srv := NewServer(ServerConfig{
		Registry: reg,
		ToolExecutor: func(_ context.Context, _ *agent.ToolContext, name string, _ json.RawMessage) agent.ToolOutput {
			return agent.ToolOutput{Content: name}
		},
	})
	defer srv.Close(context.Background())
	client := newLoopbackHTTPClient()
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		session      string
		top          bool
		native       []string
		want         []string
		instructions []string
	}{
		{"top", true, nil, []string{wire, reserved, stop, spawn, other, "submit_plan"}, []string{
			wire + ": dispatch", "Use " + stop + " to cancel", spawn + ": open", "submit_plan: submit",
		}},
		{"child", false, nil, []string{yield, reserved, spawn, other}, []string{yield + ": submit"}},
		{"native", true, []string{GroupSubagents}, []string{reserved, spawn, other, "submit_plan"}, nil},
	} {
		t.Run(tc.session, func(t *testing.T) {
			ep, ok, err := srv.BindTurn(TurnBinding{
				SessionID: tc.session, TurnID: "turn", IsTopLevel: tc.top, NativeTools: tc.native,
			})
			if err != nil || !ok {
				t.Fatalf("BindTurn 失败 ok=%v err=%v", ok, err)
			}
			slices.Sort(tc.want)
			if got := toolNamesFromList(t, client, ep); !slices.Equal(got, tc.want) {
				t.Errorf("tools/list = %v，期望 %v", got, tc.want)
			}
			instructions := fetchInitializeInstructions(t, ep)
			for _, want := range append(tc.want, tc.instructions...) {
				if !strings.Contains(instructions, want) {
					t.Errorf("initialize 缺少 %q，得到 %s", want, instructions)
					break
				}
			}
			for _, name := range []string{wire, canonical, reserved} {
				_, body := postJSONRPC(t, client, ep, map[string]any{
					"jsonrpc": "2.0", "id": 1, "method": "tools/call",
					"params": map[string]any{"name": name, "arguments": map[string]any{}},
				})
				if tc.session != "top" && name != reserved {
					if resp := decodeRPCReply(t, body); resp.Error == nil || resp.Error.Code != rpcCodeInvalidParams {
						t.Errorf("应拒绝调用 %q，得到 %s", name, body)
					}
					continue
				}
				want := canonical
				if name == reserved {
					want = reserved
				}
				res := decodeCallResult(t, body)
				if res.IsError || len(res.Content) != 1 || res.Content[0]["text"] != want {
					t.Errorf("执行 %q 得到 %+v，期望 %q", name, res, want)
				}
			}
		})
	}
}

func TestWireToolNameSubagentGroup(t *testing.T) {
	for _, name := range []string{"task", "stop_subagent", "yield"} {
		if group, ok := ToolGroup("plume.subagents/" + name); !ok || group != GroupSubagents {
			t.Errorf("官方工具 %s 未归入 subagents", name)
		}
		if _, ok := ToolGroup("other.plugin/" + name); ok {
			t.Errorf("第三方工具 %s 被误归入原生组", name)
		}
	}
}

func TestWireToolNameEffectiveReadOnly(t *testing.T) {
	const canonical = "plume.browser/browser_act"
	const wire = "plume_browser__browser_act_dc7d5aa8"
	reg := agent.NewRegistry()
	reg.RegisterTool(&inputAwareStubTool{
		stubTool:    stubTool{name: canonical},
		readOnlyFor: func(input json.RawMessage) bool { return string(input) == "{}" },
	})
	// 隐藏的写工具与可见工具的首选编码同名，不能占用当前清单的 wire 名。
	reg.RegisterTool(&stubTool{name: wire})
	srv := NewServer(ServerConfig{Registry: reg})
	defer srv.Close(context.Background())
	ep, ok, err := srv.BindTurn(TurnBinding{
		SessionID: "readonly", TurnID: "turn", IsTopLevel: true,
		ToolCtx: &agent.ToolContext{EffectiveReadOnly: true},
	})
	if err != nil || !ok {
		t.Fatalf("BindTurn 失败 ok=%v err=%v", ok, err)
	}
	client := newLoopbackHTTPClient()
	defer client.CloseIdleConnections()
	if got := toolNamesFromList(t, client, ep); !slices.Equal(got, []string{wire}) {
		t.Errorf("只读清单工具名异常 %v", got)
	}
	for _, args := range []map[string]bool{{}, {"write": true}} {
		_, body := postJSONRPC(t, client, ep, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": wire, "arguments": args},
		})
		res := decodeCallResult(t, body)
		want := "ok:" + canonical
		if args["write"] {
			want = `tool "plume.browser/browser_act" is denied in read-only mode`
		}
		if res.IsError != args["write"] || len(res.Content) != 1 || res.Content[0]["text"] != want {
			t.Errorf("入参 %v 得到 %+v，期望 %q", args, res, want)
		}
	}
}
