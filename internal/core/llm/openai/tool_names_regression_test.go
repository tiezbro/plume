package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"plume/internal/core/llm"
)

func TestWireToolNameOpenAI(t *testing.T) {
	const canonical = "plume.browser/browser_act"
	// 历史里的合法名占用首选编码，声明、回放和回调都必须使用同一张映射表。
	const reserved = "plume_browser__browser_act_dc7d5aa8"
	const wire = "plume_browser__browser_act_0a1bb3c5"
	history := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "old", Name: canonical},
			{Type: "tool_use", ID: "other", Name: reserved},
		}},
	}
	for _, protocol := range []string{"chat", "responses", llm.ProviderRouteChatGPTPlan} {
		t.Run(protocol, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				type named struct{ Name string }
				type function struct{ Function named }
				var body struct {
					Tools []struct {
						Name     string
						Function named
						Tools    []named
					}
					Messages []struct {
						Calls []function `json:"tool_calls"`
					}
					Input []struct{ Name, Namespace string }
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Tools) != 1 {
					t.Errorf("工具声明异常 %v，%+v", err, body.Tools)
					return
				}
				tool := body.Tools[0]
				w.Header().Set("Content-Type", "text/event-stream")
				if protocol == "chat" {
					if tool.Function.Name != wire || len(body.Messages) == 0 || len(body.Messages[0].Calls) != 2 ||
						body.Messages[0].Calls[0].Function.Name != wire || body.Messages[0].Calls[1].Function.Name != reserved {
						t.Errorf("Chat 声明或回放工具名异常 %+v", body)
					}
					fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","function":{"name":"plume_browser__","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"browser_act_0a1bb3c5","arguments":"}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
					return
				}
				namespace := ""
				if protocol == llm.ProviderRouteChatGPTPlan {
					namespace = "plume"
					if tool.Name != namespace || len(tool.Tools) != 1 || tool.Tools[0].Name != wire {
						t.Errorf("命名空间工具声明异常 %+v", tool)
					}
				} else if tool.Name != wire {
					t.Errorf("Responses 工具名 %q，期望 %q", tool.Name, wire)
				}
				if len(body.Input) < 2 || body.Input[0].Namespace != namespace || body.Input[0].Name != wire || body.Input[1].Name != reserved {
					t.Errorf("Responses 回放异常 %+v", body.Input)
				}
				if protocol == "responses" {
					fmt.Fprintf(w, "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"call_id\":\"call\",\"name\":%q}}\n\n", wire)
				}
				fmt.Fprintf(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"call","name":%q,"arguments":"{}"}}

data: {"type":"response.completed"}

`, wire)
			}))
			defer server.Close()

			stream := NewOpenAIResponses(OpenAIResponsesConfig{BaseURL: server.URL, Route: protocol}).StreamWithOptions
			if protocol == "chat" {
				stream = NewOpenAIChat(OpenAIChatConfig{BaseURL: server.URL}).StreamWithOptions
			}
			opts := llm.StreamOptions{Tools: []llm.ToolDefinition{{Name: canonical}}}
			var events []string
			reply, err := stream(t.Context(), history, opts, llm.StreamCallbacks{
				OnToolUseStart: func(id, name string) { events = append(events, "start:"+id+":"+name) },
				OnToolUseDelta: func(id, delta string) { events = append(events, "delta:"+id+":"+delta) },
				OnToolUse:      func(c llm.Content) { events = append(events, "use:"+c.ID+":"+c.Name) },
			})
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if protocol != llm.ProviderRouteChatGPTPlan {
				want = append(want, "start:call:"+canonical)
			}
			if protocol == "chat" {
				want = append(want, "delta:call:{", "delta:call:}")
			}
			want = append(want, "use:call:"+canonical)
			if calls := reply.ToolUses(); !slices.Equal(events, want) || len(calls) != 1 || calls[0].Name != canonical {
				t.Errorf("回调 %v，回复中的工具调用 %+v", events, calls)
			}
		})
	}
}

func TestOpenAIChatPrefixToolStreamsIncrementallyOnArgsChunk(t *testing.T) {
	chunk2Release := make(chan struct{})
	started := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer missing Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_bash\",\"function\":{\"name\":\"bash\",\"arguments\":\"\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"command\\\":\"}}]}}]}\n\n")
		flusher.Flush()
		select {
		case <-chunk2Release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"ls\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		flusher.Flush()
	}))
	defer server.Close()

	client := NewOpenAIChat(OpenAIChatConfig{BaseURL: server.URL})
	opts := llm.StreamOptions{
		Tools: []llm.ToolDefinition{{Name: "bash"}, {Name: "bash_output"}},
	}
	var deltas []string
	reply, err := client.StreamWithOptions(t.Context(), nil, opts, llm.StreamCallbacks{
		OnToolUseStart: func(id, name string) {
			started <- id + ":" + name
			close(chunk2Release)
		},
		OnToolUseDelta: func(id, delta string) {
			deltas = append(deltas, delta)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-started:
		if got != "call_bash:bash" {
			t.Fatalf("期望提前收到 call_bash:bash，实际 %q", got)
		}
	default:
		t.Fatal("未在流结束前收到 bash 的 OnToolUseStart")
	}
	if !slices.Equal(deltas, []string{`{"command":`, `"ls"}`}) {
		t.Fatalf("期望增量收到两段参数 delta，实际 %v", deltas)
	}
	if calls := reply.ToolUses(); len(calls) != 1 || calls[0].Name != "bash" {
		t.Fatalf("最终工具调用异常 %+v", calls)
	}
}
