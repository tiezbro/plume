package anthropic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"plume/internal/core/llm"
)

func TestAnthropicRejectsCrossOriginRedirectWithAPIKeyAndBody(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var targetHits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				_, _ = io.ReadAll(r.Body)
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()

			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target.URL+"/v1/messages")
				w.WriteHeader(status)
			}))
			defer origin.Close()

			provider := NewAnthropic(AnthropicConfig{
				BaseURL: origin.URL,
				APIKey:  "sk-ant-secret-redirect-test",
				Model:   "claude-sonnet-4-6",
			})
			noRetry := llm.NoRetryPolicy()
			_, err := provider.StreamWithOptions(
				context.Background(),
				[]llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}},
				llm.StreamOptions{Retry: &noRetry},
				llm.StreamCallbacks{},
			)
			if err == nil {
				t.Fatalf("expected error on cross-origin %d redirect, got nil", status)
			}
			if got := targetHits.Load(); got != 0 {
				t.Fatalf("cross-origin target received %d request(s); x-api-key/body leaked on %d redirect", got, status)
			}
		})
	}
}

func TestAnthropicAllowsSameOriginRedirect(t *testing.T) {
	var finalHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages" {
			w.Header().Set("Location", "/v2/messages")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		finalHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	provider := NewAnthropic(AnthropicConfig{
		BaseURL: srv.URL,
		APIKey:  "sk-ant-same-origin",
		Model:   "claude-sonnet-4-6",
	})
	msg, err := provider.Stream(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("expected same-origin redirect to succeed, got %v", err)
	}
	if finalHits.Load() != 1 || msg.Text() != "ok" {
		t.Fatalf("unexpected same-origin redirect result: hits=%d text=%q", finalHits.Load(), msg.Text())
	}
}
