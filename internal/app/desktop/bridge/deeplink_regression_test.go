package bridge

import (
	"strings"
	"testing"
)

func TestDeepLinkRejectsMalformedSessionIdentifiers(t *testing.T) {
	for _, raw := range []string{
		"plume://open-session?id=../data", "plume://open-session?id=abc%2Fdef",
		"plume://open-session?id=abc%00def", "plume://open-session?id=abc%20def",
		"plume://open-session?id=" + strings.Repeat("x", 257),
		"plume://open-session?id=a&id=b", "plume://open-session?id=a#other",
		"plume://unexpected/open-session?id=a", "plume://user@open-session?id=a",
		"plume://open-session/extra?id=a", "plume://open-session?id=%zz",
	} {
		if id, ok := ParseDeepLinkSessionID(raw); ok {
			t.Errorf("accepted malformed link %q as %q", raw, id)
		}
	}
	if id, ok := ParseDeepLinkSessionID("plume:///open-session?id=abc-123"); !ok || id != "abc-123" {
		t.Fatal("path-form deep link rejected")
	}
	for _, id := range []string{"abc-123", "audit_cold_target", "c62bec64-78ba-45d6-87b9-22a4fbb01ac6"} {
		if got, ok := ParseDeepLinkSessionID("plume://open-session?id=" + id); !ok || got != id {
			t.Errorf("valid id %q rejected", id)
		}
	}
}

func TestDeepLinkBufferReplaysColdStartAfterWindowReady(t *testing.T) {
	b := &DeepLinkBuffer{}
	b.Receive("plume://open-session?id=first")
	b.Receive("plume://open-session?id=target")
	b.Receive("plume://open-session?id=../invalid")
	var got []string
	b.Bind(func(raw string) { got = append(got, raw) })
	b.Receive("plume://open-session?id=warm")
	if len(got) != 2 || got[0] != "plume://open-session?id=target" || got[1] != "plume://open-session?id=warm" {
		t.Fatalf("unexpected navigation %v", got)
	}
}
