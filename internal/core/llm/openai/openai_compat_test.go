package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"plume/internal/core/llm"
)

func TestOpenAIChat_CompatDowngradePaddingAndThinkTagRoundtrip(t *testing.T) {
	llm.ResetCompatForTest()
	defer llm.ResetCompatForTest()

	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		bodies = append(bodies, payload)
		mu.Unlock()

		// 第 1 次：拒绝 prompt_cache_key -> 应自动降级重发。
		if _, hasKey := payload["prompt_cache_key"]; hasKey {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unknown parameter: 'prompt_cache_key'"}}`))
			return
		}
		// 第 2 次：检查带 tool_calls 的历史助手轮缺少 reasoning_content -> 触发补空串自愈。
		msgs, _ := payload["messages"].([]any)
		for _, raw := range msgs {
			m, _ := raw.(map[string]any)
			if m["role"] == "assistant" && m["tool_calls"] != nil {
				if _, ok := m["reasoning_content"]; !ok {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API."}}`))
					return
				}
			}
		}

		w.Header().Set("content-type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"content":"<thi"}}]}`,
			`{"choices":[{"delta":{"content":"nk>inner thought</thi"}}]}`,
			`{"choices":[{"delta":{"content":"nk>\n\nHello world"}}]}`,
			`{"choices":[{"finish_reason":"stop","delta":{}}]}`,
		}
		for _, ch := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ch)
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIChat(OpenAIChatConfig{
		BaseURL:  srv.URL,
		APIKey:   "k",
		Model:    "deepseek-reasoner",
		Provider: "ds-test",
	})
	history := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "run"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "c1", Name: "echo", Input: json.RawMessage(`{}`)}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "c1", Result: "ok"}}},
	}

	var gotThink, gotText string
	var resets int
	reply, err := client.StreamWithOptions(context.Background(), history, llm.StreamOptions{
		SessionID: "sess-1",
	}, llm.StreamCallbacks{
		OnThinking: func(s string) { gotThink += s },
		OnText:     func(s string) { gotText += s },
		OnReset:    func() { resets++ },
	})
	if err != nil {
		t.Fatalf("StreamWithOptions failed: %v", err)
	}
	if resets != 2 {
		t.Fatalf("expected 2 compat resets (cache-key + reasoning padding), got %d", resets)
	}
	if gotThink != "inner thought" || gotText != "Hello world" {
		t.Fatalf("unexpected split: think=%q text=%q", gotThink, gotText)
	}
	if len(reply.Content) < 2 || reply.Content[0].ReasoningField != llm.ThinkTagField {
		t.Fatalf("expected thinking block tagged with <think>, got %+v", reply.Content)
	}

	// 验证编码下一轮历史时把 <think> 块原样包回 content 前。
	nextMsgs, err := encodeOpenAIChatMessagesCompat("", append(history, reply), "", false, llm.ReasoningReplayAll, true, nil)
	if err != nil {
		t.Fatalf("encode next turn: %v", err)
	}
	last := nextMsgs[len(nextMsgs)-1]
	if got, _ := last["content"].(string); got != "<think>inner thought</think>\nHello world" {
		t.Fatalf("expected inline <think> replayed in content, got %q", got)
	}
}

func TestOpenAIResponses_CompatSummaryDowngradeAndEncryptedRoundtrip(t *testing.T) {
	llm.ResetCompatForTest()
	defer llm.ResetCompatForTest()

	var mu sync.Mutex
	var captured []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		captured = append(captured, payload)
		mu.Unlock()

		if rObj, _ := payload["reasoning"].(map[string]any); rObj != nil && rObj["summary"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Your organization must be verified to generate reasoning summaries."}}`))
			return
		}

		w.Header().Set("content-type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"rs_123\",\"type\":\"reasoning\",\"encrypted_content\":\"enc_payload_xyz\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIResponses(OpenAIResponsesConfig{
		BaseURL:  srv.URL,
		APIKey:   "k",
		Model:    "gpt-5",
		Provider: "oai-resp-test",
	})
	supports := true
	history := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}
	reply, err := client.StreamWithOptions(context.Background(), history, llm.StreamOptions{
		Thinking:         llm.ThinkingMedium,
		SupportsThinking: &supports,
	}, llm.StreamCallbacks{})
	if err != nil {
		t.Fatalf("StreamWithOptions failed: %v", err)
	}
	if len(reply.Content) < 2 || reply.Content[0].EncryptedContent != "enc_payload_xyz" || reply.Content[0].Signature != "rs_123" {
		t.Fatalf("expected encrypted_content preserved on thinking block, got %+v", reply.Content)
	}
	// 验证请求体确实携带了 include: ["reasoning.encrypted_content"]。
	mu.Lock()
	inc, _ := captured[0]["include"].([]any)
	mu.Unlock()
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("expected include=[reasoning.encrypted_content], got %+v", inc)
	}

	// 验证第 2 轮把 encrypted_content 作为 reasoning input item 原样回传。
	nextInput, err := encodeOpenAIResponsesInputCompat(append(history, reply), "", false, "", "", "oai-resp-test", llm.ReasoningReplayAll, nil)
	if err != nil {
		t.Fatalf("encodeOpenAIResponsesInputCompat: %v", err)
	}
	foundReasoning := false
	for _, it := range nextInput {
		if it["type"] == "reasoning" && it["encrypted_content"] == "enc_payload_xyz" && it["id"] == "rs_123" {
			foundReasoning = true
		}
	}
	if !foundReasoning {
		t.Fatalf("expected reasoning item with encrypted_content in next input, got %+v", nextInput)
	}

	// 切换到不同供应商或 Anthropic 历史思考块时，禁止跨协议/跨供应商泄漏签名或密文。
	crossProv, err := encodeOpenAIResponsesInputCompat(append(history, reply), "", false, "", "", "other-provider", llm.ReasoningReplayAll, nil)
	if err != nil {
		t.Fatalf("crossProv encode: %v", err)
	}
	for _, it := range crossProv {
		if it["type"] == "reasoning" {
			t.Fatalf("foreign provider Responses reasoning handle must not leak, got %+v", it)
		}
	}
	claudeHist := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}},
		{
			Role: llm.RoleAssistant, API: string(llm.APIAnthropicMessages), Provider: "anthropic",
			Content: []llm.Content{
				{Type: "thinking", Thinking: "claude thought", Signature: "ErUB_claude_base64_sig"},
				{Type: "text", Text: "hello"},
			},
		},
	}
	fromClaude, err := encodeOpenAIResponsesInputCompat(claudeHist, "", false, "", "", "openai", llm.ReasoningReplayAll, nil)
	if err != nil {
		t.Fatalf("fromClaude encode: %v", err)
	}
	for _, it := range fromClaude {
		if it["type"] == "reasoning" {
			t.Fatalf("Anthropic thinking signature must not be encoded as OpenAI Responses reasoning item: %+v", it)
		}
	}

	// 验证 chatgpt-plan 路由默认也携带 include: ["reasoning.encrypted_content"]（遇拒再降级）。
	planPayload, _, err := buildResponsesPayload("chatgpt-plan", "gpt-5", llm.ProviderRouteChatGPTPlan, 4096, history, llm.StreamOptions{
		Thinking: llm.ThinkingMedium, SupportsThinking: &supports,
	}, nil)
	if err != nil {
		t.Fatalf("buildResponsesPayload chatgpt-plan: %v", err)
	}
	if planInc, _ := planPayload["include"].([]string); len(planInc) != 1 || planInc[0] != "reasoning.encrypted_content" {
		t.Fatalf("expected chatgpt-plan to request reasoning.encrypted_content by default, got %+v", planPayload["include"])
	}
}

func TestOpenAIResponses_MultiReasoningItemsPreservePerItemPairing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_1\",\"output_index\":0,\"delta\":\"first thought\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\",\"encrypted_content\":\"enc_1\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"id\":\"rs_2\",\"type\":\"reasoning\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"id\":\"rs_2\",\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"second thought\"}]}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"answer\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
	}))
	defer srv.Close()

	client := NewOpenAIResponses(OpenAIResponsesConfig{BaseURL: srv.URL, APIKey: "k", Model: "gpt-5", Provider: "openai"})
	reply, err := client.StreamWithOptions(context.Background(), []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}},
	}, llm.StreamOptions{}, llm.StreamCallbacks{})
	if err != nil {
		t.Fatalf("StreamWithOptions: %v", err)
	}
	var thinks []llm.Content
	for _, c := range reply.Content {
		if c.Type == "thinking" {
			thinks = append(thinks, c)
		}
	}
	if len(thinks) != 2 {
		t.Fatalf("expected 2 separate thinking blocks, got %+v", thinks)
	}
	if thinks[0].Signature != "rs_1" || thinks[0].EncryptedContent != "enc_1" || thinks[0].Thinking != "first thought" {
		t.Fatalf("item 0 corrupted: %+v", thinks[0])
	}
	if thinks[1].Signature != "rs_2" || thinks[1].EncryptedContent != "" || thinks[1].Thinking != "second thought" {
		t.Fatalf("item 1 must not inherit item 0 encrypted_content: %+v", thinks[1])
	}
}

func TestOpenAIChat_ReasoningFieldPreservationAndPlainTextPadding(t *testing.T) {
	hist := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "q1"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "thinking", Thinking: "openrouter chain", ReasoningField: "reasoning"},
			{Type: "text", Text: "a1"},
		}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "q2"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "text", Text: "compacted plain ack"},
		}},
	}
	msgs, err := encodeOpenAIChatMessagesCompat("", hist, "", false, llm.ReasoningReplayAll, true, nil)
	if err != nil {
		t.Fatalf("encodeOpenAIChatMessagesCompat: %v", err)
	}
	if got, _ := msgs[1]["reasoning"].(string); got != "openrouter chain" {
		t.Fatalf("expected reasoning field preserved as 'reasoning', got %+v", msgs[1])
	}
	if _, hasWrong := msgs[1]["reasoning_content"]; hasWrong {
		t.Fatalf("must not overwrite with reasoning_content when original field was 'reasoning': %+v", msgs[1])
	}
	if val, ok := msgs[3]["reasoning_content"]; !ok || val != "" {
		t.Fatalf("expected plain-text assistant turn padded with empty reasoning_content, got %+v", msgs[3])
	}
}

func TestOpenAIThinkingAutoExpandsMaxTokens(t *testing.T) {
	supports := true
	chatClient := NewOpenAIChat(OpenAIChatConfig{
		BaseURL: "https://example.com", APIKey: "k", Model: "qwen4", Provider: "magpie",
	})
	respClient := NewOpenAIResponses(OpenAIResponsesConfig{
		BaseURL: "https://example.com", APIKey: "k", Model: "qwen4", Provider: "magpie",
	})
	hist := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}

	decodeBody := func(t *testing.T, req *http.Request) map[string]any {
		t.Helper()
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		return body
	}

	// 1. 高思考档位下，OpenAI Chat 与 Responses 均自动扩容至 >= 32768（24576 预算 + 8192 正文留余）。
	chatReq, _, err := chatClient.newRequestCompat(context.Background(), "magpie", hist, llm.StreamOptions{
		Thinking: llm.ThinkingHigh, SupportsThinking: &supports,
	}, nil)
	if err != nil {
		t.Fatalf("chat newRequestCompat: %v", err)
	}
	if got := decodeBody(t, chatReq)["max_tokens"]; got != float64(32768) {
		t.Fatalf("OpenAI Chat high thinking max_tokens = %v, want 32768", got)
	}
	respReq, _, err := respClient.newRequestCompat(context.Background(), "magpie", hist, llm.StreamOptions{
		Thinking: llm.ThinkingHigh, SupportsThinking: &supports,
	}, nil)
	if err != nil {
		t.Fatalf("responses newRequestCompat: %v", err)
	}
	if got := decodeBody(t, respReq)["max_output_tokens"]; got != float64(32768) {
		t.Fatalf("OpenAI Responses high thinking max_output_tokens = %v, want 32768", got)
	}

	// 2. 关闭思考保持 DefaultMaxTokens (16384)；短探活（<=1024）绝不被扩容。
	offReq, _, err := chatClient.newRequestCompat(context.Background(), "magpie", hist, llm.StreamOptions{
		Thinking: llm.ThinkingOff, SupportsThinking: &supports,
	}, nil)
	if err != nil {
		t.Fatalf("chat off newRequestCompat: %v", err)
	}
	if got := decodeBody(t, offReq)["max_tokens"]; got != float64(llm.DefaultMaxTokens) {
		t.Fatalf("OpenAI Chat off thinking max_tokens = %v, want %d", got, llm.DefaultMaxTokens)
	}
	probeReq, _, err := chatClient.newRequestCompat(context.Background(), "magpie", hist, llm.StreamOptions{
		Thinking: llm.ThinkingHigh, SupportsThinking: &supports, MaxTokens: 256,
	}, nil)
	if err != nil {
		t.Fatalf("chat probe newRequestCompat: %v", err)
	}
	if got := decodeBody(t, probeReq)["max_tokens"]; got != float64(256) {
		t.Fatalf("short probe max_tokens must stay 256, got %v", got)
	}

	// 3. 模型本身显式配置更大上限（65536）时绝不被缩水。
	largeReq, _, err := chatClient.newRequestCompat(context.Background(), "magpie", hist, llm.StreamOptions{
		Thinking: llm.ThinkingHigh, SupportsThinking: &supports, MaxTokens: 65536,
	}, nil)
	if err != nil {
		t.Fatalf("chat large newRequestCompat: %v", err)
	}
	if got := decodeBody(t, largeReq)["max_tokens"]; got != float64(65536) {
		t.Fatalf("explicit large max_tokens must stay 65536, got %v", got)
	}
}

func TestFinalizeOpenAIReplyAndRequestBuildCancelParity(t *testing.T) {
	// 1. 公共回复收尾：同一时刻 Timestamp==FinishedAt、空内容占位、用量四项合计与仅 StopError 写入 ErrorMessage。
	base := llm.Message{
		Role:  llm.RoleAssistant,
		Usage: &llm.Usage{Input: 10, Output: 20, CacheRead: 3, CacheWrite: 4},
	}
	errMsg := finalizeOpenAIReply(base, nil, llm.StopError, fmt.Errorf("boom"))
	if errMsg.Timestamp <= 0 || errMsg.Timestamp != errMsg.FinishedAt {
		t.Fatalf("Timestamp 与 FinishedAt 必须相等且大于 0：ts=%d fin=%d", errMsg.Timestamp, errMsg.FinishedAt)
	}
	if len(errMsg.Content) != 1 || errMsg.Content[0].Type != "text" || errMsg.Content[0].Text != "" {
		t.Fatalf("空内容应补单条空文本占位：got=%+v", errMsg.Content)
	}
	if errMsg.Usage.Total != 37 {
		t.Fatalf("Usage.Total 应为四项合计 37，got=%d", errMsg.Usage.Total)
	}
	if errMsg.StopReason != llm.StopError || errMsg.ErrorMessage != "boom" {
		t.Fatalf("StopError 应记录错误消息：stop=%q err=%q", errMsg.StopReason, errMsg.ErrorMessage)
	}
	abortBase := llm.Message{Role: llm.RoleAssistant, Usage: &llm.Usage{Input: 1, Output: 2}}
	abortMsg := finalizeOpenAIReply(abortBase, []llm.Content{{Type: "text", Text: "hi"}}, llm.StopAborted, fmt.Errorf("ignored"))
	if abortMsg.ErrorMessage != "" || abortMsg.Usage.Total != 3 || len(abortMsg.Content) != 1 || abortMsg.Content[0].Text != "hi" {
		t.Fatalf("StopAborted 不得写入 ErrorMessage 且须保留既有正文与合计：got=%+v", abortMsg)
	}

	// 2. 请求构造失败差异：已取消上下文下 Chat 直接报 StopError，Responses 仍先检查取消返回 StopAborted。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	hist := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}

	chat := NewOpenAIChat(OpenAIChatConfig{BaseURL: "://bad-url", Model: "gpt-4o"})
	chatMsg, _, _, chatErr := chat.streamOnce(canceledCtx, hist, llm.StreamOptions{}, llm.StreamCallbacks{}, time.Now())
	if chatErr == nil || chatMsg.StopReason != llm.StopError || chatMsg.ErrorMessage == "" {
		t.Fatalf("Chat 请求构造失败应直接报错 StopError：stop=%q errMsg=%q err=%v", chatMsg.StopReason, chatMsg.ErrorMessage, chatErr)
	}
	if chatMsg.Timestamp != chatMsg.FinishedAt || len(chatMsg.Content) != 1 || chatMsg.Content[0].Type != "text" {
		t.Fatalf("Chat 失败回复应保持统一收尾契约：got=%+v", chatMsg)
	}

	resp := NewOpenAIResponses(OpenAIResponsesConfig{BaseURL: "://bad-url", Model: "gpt-5"})
	respMsg, _, _, respErr := resp.streamOnce(canceledCtx, hist, llm.StreamOptions{}, llm.StreamCallbacks{}, time.Now())
	if respErr != nil || respMsg.StopReason != llm.StopAborted || respMsg.ErrorMessage != "" {
		t.Fatalf("Responses 请求构造失败在已取消上下文下应返回 StopAborted：stop=%q errMsg=%q err=%v", respMsg.StopReason, respMsg.ErrorMessage, respErr)
	}
	if respMsg.Timestamp != respMsg.FinishedAt || len(respMsg.Content) != 1 || respMsg.Content[0].Type != "text" {
		t.Fatalf("Responses 取消回复应保持统一收尾契约：got=%+v", respMsg)
	}
}
