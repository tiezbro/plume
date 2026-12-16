package state

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
)

func TestResolveScheduledWorkspace(t *testing.T) {
	alphaDir := filepath.Join(t.TempDir(), "alpha")
	betaDir := filepath.Join(t.TempDir(), "beta")
	projects := []project.Project{
		{ID: "proj-alpha", Name: "Alpha", Path: alphaDir},
		{ID: "proj-beta", Name: "Beta", Path: betaDir},
	}

	tests := []struct {
		name    string
		inPID   string
		inCWD   string
		wantPID string
		wantCWD string
	}{
		{
			name:    "project_id_fills_missing_cwd",
			inPID:   "proj-alpha",
			inCWD:   "",
			wantPID: "proj-alpha",
			wantCWD: alphaDir,
		},
		{
			name:    "project_id_keeps_explicit_cwd",
			inPID:   "proj-alpha",
			inCWD:   betaDir,
			wantPID: "proj-alpha",
			wantCWD: betaDir,
		},
		{
			name:    "path_lookup_resolves_project_id",
			inPID:   "",
			inCWD:   alphaDir + string(filepath.Separator),
			wantPID: "proj-alpha",
			wantCWD: alphaDir + string(filepath.Separator),
		},
		{
			name:    "unknown_project_and_path_passthrough",
			inPID:   "proj-missing",
			inCWD:   "/tmp/custom-dir",
			wantPID: "proj-missing",
			wantCWD: "/tmp/custom-dir",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotPID, gotCWD := ResolveScheduledWorkspace(projects, tc.inPID, tc.inCWD)
			if gotPID != tc.wantPID || gotCWD != tc.wantCWD {
				t.Fatalf("ResolveScheduledWorkspace(%q, %q) = (%q, %q), want (%q, %q)",
					tc.inPID, tc.inCWD, gotPID, gotCWD, tc.wantPID, tc.wantCWD)
			}
		})
	}
}

func TestResolveScheduledModel(t *testing.T) {
	codexA := ComposerModel{Id: "codex/gpt-5.4", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.4"}
	codexB := ComposerModel{Id: "codex/gpt-5.5", AgentID: "codex", ProviderID: "codex", ModelID: "gpt-5.5"}
	paidA := ComposerModel{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}
	paidB := ComposerModel{Id: "anthropic/claude-sonnet", ProviderID: "anthropic", ModelID: "claude-sonnet"}

	tests := []struct {
		name        string
		models      []ComposerModel
		in          ScheduledModelInput
		wantID      string
		wantErrIs   error
		wantErrPart string
	}{
		{
			name:   "task_agent_exact_match_with_last_model",
			models: []ComposerModel{codexA, codexB, paidA},
			in: ScheduledModelInput{
				TaskAgentID:      "codex",
				LastModelID:      "codex/gpt-5.5",
				PreferredModelID: paidA.Id,
				ActiveModelIndex: 2,
			},
			wantID: codexB.Id,
		},
		{
			name:   "same_engine_model_switch_when_previous_model_removed",
			models: []ComposerModel{paidA, codexB},
			in: ScheduledModelInput{
				TaskAgentID:      "codex",
				LastModelID:      "codex/gpt-5.4",
				PreferredModelID: paidA.Id,
				ActiveModelIndex: 0,
			},
			wantID: codexB.Id,
		},
		{
			name:   "external_engine_removed_refuses_paid_fallback",
			models: []ComposerModel{paidA, paidB},
			in: ScheduledModelInput{
				TaskAgentID:      "codex",
				LastModelID:      "codex/gpt-5.4",
				ActiveModelIndex: 0,
			},
			wantErrIs:   ErrScheduledBoundEngineMissing,
			wantErrPart: "codex",
		},
		{
			name:   "last_session_harness_removed_refuses_fallback",
			models: []ComposerModel{paidA},
			in: ScheduledModelInput{
				LastHarnessID:    "codex",
				LastModelID:      "codex/gpt-5.4",
				ActiveModelIndex: 0,
			},
			wantErrIs:   ErrScheduledBoundEngineMissing,
			wantErrPart: "codex",
		},
		{
			name:   "default_harness_normalized_to_host_chain",
			models: []ComposerModel{paidA, paidB},
			in: ScheduledModelInput{
				TaskAgentID:      "plume.default-harness",
				PreferredModelID: paidB.Id,
				ActiveModelIndex: 0,
			},
			wantID: paidB.Id,
		},
		{
			name:   "missing_preferred_model_refuses_silent_fallback",
			models: []ComposerModel{paidA},
			in: ScheduledModelInput{
				PreferredModelID: "agy/claude-sonnet",
				LastModelID:      paidA.Id,
				ActiveModelIndex: 0,
			},
			wantErrIs:   ErrScheduledBoundEngineMissing,
			wantErrPart: "agy/claude-sonnet",
		},
		{
			name:   "missing_last_session_model_refuses_silent_fallback",
			models: []ComposerModel{paidA},
			in: ScheduledModelInput{
				LastModelID:      "codex/gpt-5.4",
				ActiveModelIndex: 0,
			},
			wantErrIs:   ErrScheduledBoundEngineMissing,
			wantErrPart: "codex/gpt-5.4",
		},
		{
			name:   "model_id_short_name_matches_when_full_id_differs",
			models: []ComposerModel{paidA, paidB},
			in: ScheduledModelInput{
				LastModelID:      "claude-sonnet",
				ActiveModelIndex: 0,
			},
			wantID: paidB.Id,
		},
		{
			name:   "active_model_used_when_unbound",
			models: []ComposerModel{paidA, paidB},
			in: ScheduledModelInput{
				ActiveModelIndex: 1,
			},
			wantID: paidB.Id,
		},
		{
			name:   "out_of_range_active_index_falls_back_to_first_model",
			models: []ComposerModel{paidA, paidB},
			in: ScheduledModelInput{
				ActiveModelIndex: -1,
			},
			wantID: paidA.Id,
		},
		{
			name:      "empty_model_catalog_returns_no_available_model",
			models:    nil,
			in:        ScheduledModelInput{ActiveModelIndex: -1},
			wantErrIs: ErrNoAvailableModel,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveScheduledModel(tc.models, tc.in)
			if tc.wantErrIs != nil {
				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("ResolveScheduledModel() err = %v, want %v", err, tc.wantErrIs)
				}
				if tc.wantErrPart != "" && !strings.Contains(err.Error(), tc.wantErrPart) {
					t.Fatalf("ResolveScheduledModel() err = %q, want substring %q", err.Error(), tc.wantErrPart)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveScheduledModel() unexpected err = %v", err)
			}
			if got.Id != tc.wantID {
				t.Fatalf("ResolveScheduledModel() = %q, want %q", got.Id, tc.wantID)
			}
		})
	}
}

func TestDeriveChildSessionLiveMeta(t *testing.T) {
	t.Run("empty_session_id_returns_zero", func(t *testing.T) {
		got := DeriveChildSessionLiveMeta("  ", []*PendingApproval{{Req: agent.ApprovalRequest{SessionID: "c1"}}}, nil)
		if got != (ChildSessionLiveMeta{}) {
			t.Fatalf("expected zero meta, got %+v", got)
		}
	})

	t.Run("approval_reconnecting_active_tool_and_writing", func(t *testing.T) {
		approvals := []*PendingApproval{
			nil,
			{Req: agent.ApprovalRequest{SessionID: "other"}},
			{Req: agent.ApprovalRequest{SessionID: "child-1"}},
		}
		msgs := []*ChatMessage{
			{Mine: true, Text: "start"},
			{
				Mine:  false,
				Retry: &llm.RetryNotice{Attempt: 2},
				ToolCalls: []*ToolCallEntry{
					{Name: "read_file", Done: true, Summary: "done read"},
					{Name: "bash", Done: false, Input: json.RawMessage(`{"description":"running tests"}`), Summary: "fallback"},
				},
			},
		}
		got := DeriveChildSessionLiveMeta("child-1", approvals, msgs)
		if !got.WaitingApproval || !got.Reconnecting || got.CurrentActivity != "running tests" || !got.Writing {
			t.Fatalf("unexpected meta: %+v", got)
		}
		if msgs[1].ToolCalls[1].ParsedArgs.Valid {
			t.Fatal("DeriveChildSessionLiveMeta 不得改写输入 ToolCallEntry.ParsedArgs 缓存")
		}
	})

	t.Run("assistant_text_only_marks_writing_without_active_tool", func(t *testing.T) {
		msgs := []*ChatMessage{{Mine: false, Text: "streaming reply"}}
		got := DeriveChildSessionLiveMeta("child-2", nil, msgs)
		if got.WaitingApproval || got.Reconnecting || got.CurrentActivity != "" || !got.Writing {
			t.Fatalf("unexpected meta: %+v", got)
		}
	})

	t.Run("last_user_message_without_active_tool_not_writing", func(t *testing.T) {
		msgs := []*ChatMessage{
			{Mine: false, Text: "done", ToolCalls: []*ToolCallEntry{{Name: "bash", Done: true}}},
			{Mine: true, Text: "follow up"},
		}
		got := DeriveChildSessionLiveMeta("child-3", nil, msgs)
		if got.Writing || got.CurrentActivity != "" || got.WaitingApproval || got.Reconnecting {
			t.Fatalf("unexpected meta: %+v", got)
		}
	})
}

func TestEvalSessionLiveState(t *testing.T) {
	tests := []struct {
		name        string
		facts       SessionLiveFacts
		wantRunning bool
		wantWaiting bool
	}{
		{
			name:        "idle_session",
			facts:       SessionLiveFacts{},
			wantRunning: false,
			wantWaiting: false,
		},
		{
			name:        "self_running_and_waiting",
			facts:       SessionLiveFacts{SelfRunning: true, SelfWaitingApproval: true},
			wantRunning: true,
			wantWaiting: true,
		},
		{
			name:        "tracked_running_blocks_without_waiting",
			facts:       SessionLiveFacts{TrackedRunning: true},
			wantRunning: true,
			wantWaiting: false,
		},
		{
			name:        "subagent_waiting_only",
			facts:       SessionLiveFacts{AnySubagentWaiting: true},
			wantRunning: false,
			wantWaiting: true,
		},
		{
			name:        "subagent_running_or_pending_collab",
			facts:       SessionLiveFacts{PendingCollab: true},
			wantRunning: true,
			wantWaiting: false,
		},
		{
			name: "oneshot_command_running_blocks",
			facts: SessionLiveFacts{
				BgJobs: []ScheduledBgJobFact{{Status: "running", Kind: "command", Command: "go test ./..."}},
			},
			wantRunning: true,
			wantWaiting: false,
		},
		{
			name: "oneshot_command_stopping_blocks",
			facts: SessionLiveFacts{
				BgJobs: []ScheduledBgJobFact{{Status: "stopping", Kind: "command", Command: "make build"}},
			},
			wantRunning: true,
			wantWaiting: false,
		},
		{
			name: "standing_monitor_advertised_wakeup_finished_do_not_block",
			facts: SessionLiveFacts{
				BgJobs: []ScheduledBgJobFact{
					{Status: "running", Kind: "command", Standing: true, Command: "npm run dev"},
					{Status: "running", Kind: "monitor", Command: "tail -f app.log"},
					{Status: "running", Kind: "command", HasAdvertised: true, Command: "python3 -m http.server"},
					{Status: "running", Kind: "command", Command: "schedule_wakeup --after 60"},
					{Status: "running", Kind: "command", Finished: true, Command: "echo done"},
					{Status: "exited", Kind: "command", Command: "echo exited"},
				},
			},
			wantRunning: false,
			wantWaiting: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotRunning, gotWaiting := EvalSessionLiveState(tc.facts)
			if gotRunning != tc.wantRunning || gotWaiting != tc.wantWaiting {
				t.Fatalf("EvalSessionLiveState(%+v) = (%v, %v), want (%v, %v)",
					tc.facts, gotRunning, gotWaiting, tc.wantRunning, tc.wantWaiting)
			}
		})
	}
}
