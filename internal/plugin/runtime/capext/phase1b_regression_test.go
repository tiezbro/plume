package capext

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
)

func TestObservationHubOwnedAndDeltaCoalesceAndFlush(t *testing.T) {
	var (
		mu   sync.Mutex
		got  map[string][]pluginapi.SessionEventBody = map[string][]pluginapi.SessionEventBody{}
		seqs []string
	)
	hub := NewObservationHub(func(pid string, body pluginapi.SessionEventBody) {
		mu.Lock()
		defer mu.Unlock()
		got[pid] = append(got[pid], body)
		seqs = append(seqs, pid+":"+body.Event+":"+body.Draft)
	})
	defer hub.Close()
	hub.SetSessionOwnerLookup(func(_ context.Context, sid string) string {
		if sid == "s-bots" {
			return "dev.example.bots"
		}
		if sid == "s-other" {
			return "dev.example.other"
		}
		return ""
	})
	hub.Subscribe("dev.example.bots", pluginapi.StewardObserveOwned, true)
	hub.Subscribe("dev.example.other", pluginapi.StewardObserveOwned, true)
	hub.Subscribe("plume.all", pluginapi.StewardObserveAll, true)

	// 1. 跨插件隐私隔离：s-other 与顶层会话事件绝不能推给 dev.example.bots。
	hub.Publish(pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: "s-other", Draft: "机密", Payload: json.RawMessage(`{"turnId":"t1"}`)})
	hub.Publish(pluginapi.SessionEventBody{Event: "turn.finished", SessionID: "s-other"})
	hub.Publish(pluginapi.SessionEventBody{Event: "turn.finished", SessionID: "s-top"})

	// 2. 50ms 窗口内多个中文 delta 拼合，且在 turn.finished 终态前自动冲刷。
	hub.Publish(pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: "s-bots", Draft: "你好，", Payload: json.RawMessage(`{"turnId":"t2"}`)})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: "s-bots", Draft: "世界！", Payload: json.RawMessage(`{"turnId":"t2"}`)})
	hub.Publish(pluginapi.SessionEventBody{Event: "turn.finished", SessionID: "s-bots", Payload: json.RawMessage(`{"turnId":"t2"}`)})

	mu.Lock()
	defer mu.Unlock()
	if len(got["dev.example.bots"]) != 2 {
		t.Fatalf("bots should receive exactly 2 events (merged delta + turn.finished), got %+v", got["dev.example.bots"])
	}
	if got["dev.example.bots"][0].Event != "draft.assistant.delta" || got["dev.example.bots"][0].Draft != "你好，世界！" {
		t.Fatalf("delta not merged before terminal flush: %+v", got["dev.example.bots"][0])
	}
	if got["dev.example.bots"][1].Event != "turn.finished" {
		t.Fatalf("expected turn.finished after flushed delta, got %+v", got["dev.example.bots"][1])
	}
	if len(got["dev.example.other"]) != 2 || got["dev.example.other"][0].SessionID != "s-other" {
		t.Fatalf("other plugin got unexpected events: %+v", got["dev.example.other"])
	}
	if len(got["plume.all"]) < 5 {
		t.Fatalf("observe=all should still receive all events, got %d", len(got["plume.all"]))
	}

	// 3. 超长中文 delta 按 UTF-8 安全边界切分，绝不截断多字节字符。
	big := strings.Repeat("汉", 25000) // 75,000 bytes
	var chunks []string
	emitDraftChunked(func(_ string, ev pluginapi.SessionEventBody) {
		if !utf8.ValidString(ev.Draft) || len(ev.Draft) > maxDraftChunkBytes {
			t.Fatalf("invalid utf8 or oversized chunk: len=%d valid=%v", len(ev.Draft), utf8.ValidString(ev.Draft))
		}
		chunks = append(chunks, ev.Draft)
	}, "p", pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: "s", Draft: big})
	if strings.Join(chunks, "") != big || len(chunks) < 2 {
		t.Fatalf("utf8 chunk join mismatch: chunks=%d len=%d", len(chunks), len(strings.Join(chunks, "")))
	}
}

func TestScopedLaunchOwnerAndRestrictedPolicy(t *testing.T) {
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	otherSum, err := st.CreateWithOptions(ctx, session.CreateOptions{Owner: "dev.example.other", Title: "other"})
	if err != nil {
		t.Fatal(err)
	}

	var order []string
	var applied RoleToolPolicy
	hasPol := false
	coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
		Store: st,
		ApplyRolePolicy: func(_ context.Context, p RoleToolPolicy) error {
			applied = p
			hasPol = true
			order = append(order, "policy")
			return nil
		},
		HasRolePolicy: func(string) bool { return hasPol },
		OnSessionCreated: func(_ context.Context, _ session.Summary) {
			order = append(order, "created")
		},
		StartTurn: func(_ context.Context, _ SubsessionTurnRequest) (string, error) {
			order = append(order, "start")
			return "turn-real-1", nil
		},
	})
	h := &sessionHandler{deps: Deps{Store: st, CollabSubsessionOps: coord}}
	caller := capgate.CallerIdentity{
		PluginID: "dev.example.bots",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSessionsRead, Scope: "owned"},
			{Name: pluginapi.CapSessionsWrite, Scope: "owned-lifecycle"},
			{Name: pluginapi.CapSessionsSubsession, Scope: "owned-readonly"},
		},
	}

	// 伪造 Owner、跨会话 parentSessionId、useWorktree 全部拒绝。
	for _, bad := range []string{
		`{"owner":"plume.subagents","title":"x"}`,
		`{"parentSessionId":"` + otherSum.ID + `"}`,
		`{"forkFromSessionId":"` + otherSum.ID + `"}`,
		`{"useWorktree":true}`,
	} {
		if _, err := h.handleSubsession(ctx, capgate.Request{Caller: caller, Action: "launch", Payload: json.RawMessage(bad)}); err == nil {
			t.Fatalf("expected launch payload %s rejected", bad)
		}
	}

	// 合法 launch（空 toolAllowlist 触发 StrictAllowlist=true），且 OnSessionCreated 先于 StartTurn。
	raw, err := h.handleSubsession(ctx, capgate.Request{
		Caller:  caller,
		Action:  "launch",
		Payload: json.RawMessage(`{"title":"bot","toolAllowlist":[],"startTurn":true,"prompt":"hi"}`),
	})
	if err != nil {
		t.Fatalf("valid launch failed: %v", err)
	}
	var lr pluginapi.SubsessionLaunchResponse
	_ = json.Unmarshal(raw, &lr)
	if !applied.ReadOnly || !applied.StrictAllowlist || len(applied.ToolAllowlist) != 0 {
		t.Fatalf("expected strict empty allowlist and ReadOnly, got %+v", applied)
	}
	if strings.Join(order, ",") != "policy,created,start" {
		t.Fatalf("expected policy->created->start order, got %v", order)
	}
	sum, _ := st.Get(ctx, lr.SessionID)
	if sum.Owner != "dev.example.bots" || !sum.Restricted || !sum.IsolatedContext {
		t.Fatalf("expected owner/restricted/isolated persisted, got %+v", sum)
	}

	// 跨插件读写 otherSum 拒绝。
	if _, err := h.handleRead(ctx, capgate.Request{Caller: caller, Action: "get", Payload: json.RawMessage(`{"sessionId":"` + otherSum.ID + `"}`)}); err == nil {
		t.Fatal("expected cross-plugin read denied")
	}
	if _, err := h.handleWrite(ctx, capgate.Request{Caller: caller, Action: "archive", Payload: json.RawMessage(`{"sessionId":"` + otherSum.ID + `"}`)}); err == nil {
		t.Fatal("expected cross-plugin archive denied")
	}

	// 模拟宿主重启/策略丢失：Start 必须 fail-closed 拒绝。
	hasPol = false
	if _, err := h.handleSubsession(ctx, capgate.Request{
		Caller:  caller,
		Action:  "start",
		Payload: json.RawMessage(`{"sessionId":"` + lr.SessionID + `","prompt":"again"}`),
	}); err == nil {
		t.Fatal("expected restricted session start rejected when policy missing")
	}
}
