package magpie

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestFetchModelsRejectsCrossOriginRedirect(t *testing.T) {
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

	models, err := FetchModels(context.Background(), Gateway{
		BaseURL: origin.URL,
		APIKey:  "sk-magpie-secret",
	}, nil)
	if err == nil {
		t.Fatalf("expected error on cross-origin redirect, got models=%v", models)
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("cross-origin target received %d request(s); API key leaked", got)
	}
}
