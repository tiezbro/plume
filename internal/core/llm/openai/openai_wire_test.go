// openai_wire_test.go 覆盖 OpenAI Responses OAuth 瞬态错误分类与助手历史块序编码白盒回归。
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"plume/internal/core/llm"
)

type fakeHTTPStatusErr struct {
	code int
	msg  string
}

func (e fakeHTTPStatusErr) Error() string       { return e.msg }
func (e fakeHTTPStatusErr) HTTPStatusCode() int { return e.code }

func TestResolveResponsesBearerClassifiesTransientHTTPAsRetryable(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable} {
		_, err := resolveResponsesBearer(context.Background(), "", func(context.Context) (string, error) {
			return "", fakeHTTPStatusErr{code: code, msg: "upstream temporary error"}
		})
		var f llm.Failure
		if !errors.As(err, &f) {
			t.Fatalf("status=%d 应返回 Failure，实际 %v", code, err)
		}
		if f.Kind == llm.FailureFatal || !f.Retryable() {
			t.Fatalf("status=%d 的 OAuth 瞬态失败不应被错判为不可重试 FailureFatal：%+v", code, f)
		}
	}

	// 令牌源内部超时（调用方 ctx 未取消）应归类为可重试 FailureNetwork 而非 401 FailureFatal。
	_, err := resolveResponsesBearer(context.Background(), "", func(context.Context) (string, error) {
		return "", context.DeadlineExceeded
	})
	var dlFail llm.Failure
	if !errors.As(err, &dlFail) || dlFail.Kind != llm.FailureNetwork || !dlFail.Retryable() {
		t.Fatalf("token source DeadlineExceeded 应归可重试 FailureNetwork：%+v (err=%v)", dlFail, err)
	}

	_, err = resolveResponsesBearer(context.Background(), "", func(context.Context) (string, error) {
		return "", fakeHTTPStatusErr{code: http.StatusUnauthorized, msg: "invalid_grant"}
	})
	var f llm.Failure
	if !errors.As(err, &f) || f.Kind != llm.FailureFatal || f.StatusCode != http.StatusUnauthorized {
		t.Fatalf("401 OAuth 失效仍应判为 FailureFatal(401)：%+v", f)
	}
}

func TestEncodeOpenAIResponsesInputPreservesAssistantBlockOrder(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "text", Text: "先读文件"},
			{Type: "tool_use", ID: "c1", Name: "read", Input: json.RawMessage(`{"p":"a"}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "c1", Result: "ok"}}},
	}
	encoded, err := encodeOpenAIResponsesInput(history, "", true, "", "")
	if err != nil || len(encoded) != 3 || encoded[0]["type"] != "message" || encoded[1]["type"] != "function_call" || encoded[2]["type"] != "function_call_output" {
		t.Fatalf("P1-6 回归：Responses 助手块序不应倒置：%#v err=%v", encoded, err)
	}
	emptyEncoded, err := encodeOpenAIResponsesInput(nil, "", true, "", "")
	if err != nil || emptyEncoded == nil || len(emptyEncoded) != 0 {
		t.Fatalf("空历史必须编码为非 nil 空切片以便 JSON 序列化为 []：%#v err=%v", emptyEncoded, err)
	}
}

func TestOpenAIChatThinkingDisableOmitsReasoningEffort(t *testing.T) {
	falseValue := false
	chat := NewOpenAIChat(OpenAIChatConfig{BaseURL: "https://example.com", Model: "gpt-5"})
	chatReq, err := chat.newRequest(t.Context(), nil, llm.StreamOptions{Thinking: llm.ThinkingOff, SupportsThinking: &falseValue})
	if err != nil {
		t.Fatal(err)
	}
	var chatBody map[string]any
	if err := json.NewDecoder(chatReq.Body).Decode(&chatBody); err != nil {
		t.Fatal(err)
	}
	if _, ok := chatBody["reasoning_effort"]; ok {
		t.Fatalf("unsupported model must not receive reasoning_effort: %+v", chatBody)
	}
}
