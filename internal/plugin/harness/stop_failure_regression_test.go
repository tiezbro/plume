// stop_failure_regression_test.go 通过真实 SQLite、对话循环与 shell 钩子验证各类异常停轮。
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/tools/ext"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
)

type auditStopModel struct {
	kind   string
	cancel context.CancelFunc
	calls  int
}

func (m *auditStopModel) Stream(ctx context.Context, history []llm.Message, emit func(string)) (llm.Message, error) {
	m.calls++
	switch m.kind {
	case "error":
		return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopError}, errors.New("audit upstream failure")
	case "aborted-empty", "interrupted":
		m.cancel()
		return llm.Message{}, nil
	case "aborted-content":
		m.cancel()
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "partial"}}}, nil
	case "max_turns", "stalled":
		return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{{Type: "tool_use", ID: fmt.Sprintf("call-%d", m.calls), Name: "echo", Input: json.RawMessage(`{}`)}}}, nil
	default:
		return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopDone, Content: []llm.Content{{Type: "text", Text: "done"}}}, nil
	}
}

func TestStopFailureCanonicalReasons(t *testing.T) {
	for _, kind := range []string{"error", "aborted-empty", "aborted-content", "max_turns", "stalled", "interrupted", "done"} {
		t.Run(kind, func(t *testing.T) {
			store, sum := openStore(t)
			reg := agent.NewRegistry()
			reg.RegisterTool(noopTool{name: "echo"})
			k := agent.NewKernel(store, reg)
			var reasons []string
			b, err := ext.NewBundle(ext.BundleConfig{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := b.Close(context.Background()); err != nil {
					t.Error(err)
				}
			})
			wildcardPath := filepath.Join(t.TempDir(), "wildcard.json")
			canonicalPath := filepath.Join(t.TempDir(), "canonical.json")
			hs := hooks.HookSet{Events: map[hooks.Event][]hooks.MatcherGroup{hooks.EventStopFailure: {
				{Matcher: "*", Hooks: []hooks.HookDefinition{{Name: "audit-wildcard", Command: "/bin/cat >> " + strconv.Quote(wildcardPath)}}},
				{Matcher: "error|aborted|max_turns|stalled|interrupted", Hooks: []hooks.HookDefinition{{Name: "audit-canonical", Command: "/bin/cat >> " + strconv.Quote(canonicalPath)}}},
			}}}
			if err := b.HooksStore.SaveUserHooks(hs); err != nil {
				t.Fatal(err)
			}
			ext.BindAgentLifecycle(k, b)
			lc := k.TurnLifecycle()
			real := lc.OnStopFailure
			lc.OnStopFailure = func(ctx context.Context, sid, tid, cwd, perm, reason string) {
				reasons = append(reasons, reason)
				real(ctx, sid, tid, cwd, perm, reason)
			}
			k.SetTurnLifecycle(lc)
			ctx, cancelCause := context.WithCancelCause(context.Background())
			cancel := func() {
				if kind == "interrupted" {
					cancelCause(agent.ErrTurnInterrupted)
				} else {
					cancelCause(context.Canceled)
				}
			}
			defer cancel()
			m := &auditStopModel{kind: kind, cancel: cancel}
			steps := 20
			if kind == "max_turns" {
				steps = 1
			}
			res, err := NewDefaultHarness(k).RunTurn(ctx, m, agent.TurnRequest{SessionID: sum.ID, Text: "audit", MaxSteps: steps, Scope: workspace.Scope{CWD: t.TempDir()}, Permission: agent.PermissionAuto}, agent.TurnCallbacks{})
			wildcard, _ := os.ReadFile(wildcardPath)
			canonical, _ := os.ReadFile(canonicalPath)
			t.Logf("kind=%s stop=%s err=%v callback_reasons=%q model_calls=%d wildcard_hook_output=%s canonical_hook_output=%s", kind, res.Stop.Reason, err, reasons, m.calls, wildcard, canonical)
			if kind != "done" && len(canonical) == 0 {
				t.Errorf("真实 shell 标准原因规则未产生输出")
			}
			expected := kind
			if kind == "aborted-empty" || kind == "aborted-content" {
				expected = "aborted"
			}
			if kind == "done" {
				if len(reasons) != 0 {
					t.Errorf("normal finish invoked StopFailure")
				}
				return
			}
			if res.Stop.Reason != session.TurnStopReason(expected) {
				t.Errorf("fixture ended %s, expected %s", res.Stop.Reason, expected)
			}
			if len(reasons) != 1 || reasons[0] != expected {
				t.Errorf("want one canonical StopFailure(%q), got %q", expected, reasons)
			}
		})
	}
}
