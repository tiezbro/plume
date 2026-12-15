package anthropic

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"plume/internal/core/llm"
)

func TestWireToolNameAnthropic(t *testing.T) {
	const canonical = "plume.browser/browser_act"
	const wire = "plume_browser__browser_act_dc7d5aa8"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body anthropicRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Tools) != 2 || body.Tools[0].Name != "read" || body.Tools[1].Name != wire || body.Tools[1].CacheControl == nil {
			t.Errorf("工具声明或缓存断点异常 %+v", body.Tools)
		}
		if len(body.Messages) < 2 || len(body.Messages[1].Content) != 1 || body.Messages[1].Content[0].Name != wire {
			t.Errorf("历史工具调用异常 %+v", body.Messages)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call","name":%q,"input":{}}}

data: {"type":"content_block_stop","index":0}

data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}

`, wire)
	}))
	defer server.Close()

	client := NewAnthropic(AnthropicConfig{BaseURL: server.URL})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "run"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", Name: canonical, ID: "old"}}},
	}
	opts := llm.StreamOptions{Tools: []llm.ToolDefinition{{Name: "read"}, {Name: canonical}}}
	var events []string
	reply, err := client.StreamWithOptions(t.Context(), history, opts, llm.StreamCallbacks{
		OnToolUseStart: func(id, name string) { events = append(events, "start:"+id+":"+name) },
		OnToolUse:      func(c llm.Content) { events = append(events, "use:"+c.ID+":"+c.Name) },
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"start:call:" + canonical, "use:call:" + canonical}
	if calls := reply.ToolUses(); !slices.Equal(events, want) || len(calls) != 1 || calls[0].Name != canonical {
		t.Errorf("回调 %v，回复中的工具调用 %+v", events, calls)
	}
}
