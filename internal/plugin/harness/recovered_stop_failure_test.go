// recovered_stop_failure_test.go 验证硬中断草稿在应用装配时派发一次 interrupted 通知，重复绑定及重启不会重发。
package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/tools/ext"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"strconv"
	"testing"
)

func TestRecoveredDraftDispatchesStopFailureOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := session.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := store.UpdateDraft(ctx, sum.ID, session.DraftHead{TurnID: "hard-interrupted-turn", CWD: cwd, Permission: "plan"}, []llm.Content{{Type: "text", Text: "partial"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = session.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := ext.NewBundle(ext.BundleConfig{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close(ctx)
	output := filepath.Join(t.TempDir(), "interrupted.json")
	hs := hooks.HookSet{Events: map[hooks.Event][]hooks.MatcherGroup{hooks.EventStopFailure: {{Matcher: "interrupted", Hooks: []hooks.HookDefinition{{Name: "recovered", Command: "/bin/cat >> " + strconv.Quote(output)}}}}}}
	if err := bundle.HooksStore.SaveUserHooks(hs); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ext.BindAgentLifecycle(agent.NewKernel(store, agent.NewRegistry()), bundle)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = session.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ext.BindAgentLifecycle(agent.NewKernel(store, agent.NewRegistry()), bundle)
	payload, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		SessionID  string `json:"session_id"`
		TurnID     string `json:"turn_id"`
		Reason     string `json:"reason"`
		CWD        string `json:"cwd"`
		Permission string `json:"permission_mode"`
	}
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("通知重复或JSON无效：%v payload=%s", err, payload)
	}
	if got.SessionID != sum.ID || got.TurnID != "hard-interrupted-turn" || got.Reason != "interrupted" || got.CWD != cwd || got.Permission != "plan" {
		t.Fatalf("恢复通知元数据错误：%s", payload)
	}
	rec, err := store.Context(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.PendingStopFailure != nil || rec.Stop == nil || rec.Stop.Reason != session.StopReasonInterrupted {
		t.Fatalf("一次认领后的持久化状态错误：%+v", rec)
	}
}
