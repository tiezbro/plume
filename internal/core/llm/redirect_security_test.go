package llm

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestRejectCrossOriginRedirectCases(t *testing.T) {
	mustReq := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}

	via := []*http.Request{mustReq("https://api.example.com/v1/messages")}
	if err := RejectCrossOriginRedirect(mustReq("https://api.example.com:443/v2/messages"), via); err != nil {
		t.Fatalf("expected same origin with explicit default port to pass, got %v", err)
	}
	for _, target := range []string{
		"http://api.example.com/v1/messages",
		"https://evil.example.com/v1/messages",
		"https://api.example.com:8443/v1/messages",
	} {
		if err := RejectCrossOriginRedirect(mustReq(target), via); err != http.ErrUseLastResponse {
			t.Fatalf("expected ErrUseLastResponse for %s, got %v", target, err)
		}
	}

	wrapped := WrapProviderHTTPClient(nil, 15*time.Second)
	if wrapped.Transport != DefaultStreamHTTPClient.Transport {
		t.Fatal("expected WrapProviderHTTPClient(nil, timeout) to reuse shared Transport")
	}
}

func BenchmarkRejectCrossOriginRedirect(b *testing.B) {
	u1, _ := url.Parse("https://api.example.com/v1/messages")
	u2, _ := url.Parse("https://api.example.com:443/v2/messages")
	via := []*http.Request{{URL: u1}}
	req := &http.Request{URL: u2}
	b.ResetTimer()
	for b.Loop() {
		if err := RejectCrossOriginRedirect(req, via); err != nil {
			b.Fatal(err)
		}
	}
}
