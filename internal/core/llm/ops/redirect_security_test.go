package ops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"plume/internal/core/llm"
)

func TestFetchProviderModelsRejectsCrossOriginRedirect(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{"data":[{"id":"leaked"}]}`))
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL+"/v1/models")
		w.WriteHeader(http.StatusFound)
	}))
	defer origin.Close()

	res := FetchProviderModels(context.Background(), llm.ProviderConfig{
		ID:      "anthropic-proxy",
		API:     llm.APIAnthropicMessages,
		BaseURL: origin.URL,
		APIKey:  "sk-ant-models-secret",
	}, nil)
	if res.OK {
		t.Fatalf("expected FetchProviderModels to fail on cross-origin redirect, got OK=%v models=%v", res.OK, res.Models)
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("cross-origin target received %d request(s); x-api-key leaked", got)
	}
}
