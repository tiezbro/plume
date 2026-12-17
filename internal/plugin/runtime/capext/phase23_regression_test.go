package capext

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
)

type stubWorktreeOps struct {
	WorktreeOps
	items []pluginapi.WorktreeManagedItem
}

func (s stubWorktreeOps) Status(_ context.Context, req pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error) {
	return pluginapi.WorktreeStatusResponse{SessionID: req.SessionID}, nil
}

func (s stubWorktreeOps) List(_ context.Context, _ pluginapi.WorktreeListRequest) (pluginapi.WorktreeListResponse, error) {
	return pluginapi.WorktreeListResponse{Items: s.items}, nil
}

func (s stubWorktreeOps) Remove(_ context.Context, req pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error) {
	return pluginapi.WorktreeRemoveResponse{OK: true, SessionID: req.SessionID}, nil
}

func TestCancelTaskReportsStopErrors(t *testing.T) {
	ctx := context.Background()
	ledger := delivery.NewTaskLedger()
	_ = ledger.UpsertMemory(delivery.TaskRecord{ID: "t-1", ParentSessionID: "p-1", ChildSessionID: "c-1", Owner: "dev.example.bots", State: delivery.TaskRunning})
	_ = ledger.UpsertMemory(delivery.TaskRecord{ID: "t-2", ParentSessionID: "p-1", ChildSessionID: "c-2", Owner: "dev.example.bots", State: delivery.TaskRunning})
	coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
		TaskLedger: ledger,
		StopSession: func(_ context.Context, sid string) error {
			if sid == "c-1" {
				return errors.New("stop rpc timeout")
			}
			return nil
		},
	})
	resp, err := coord.CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
		ParentSessionID: "p-1", CancelAll: true, StopSession: true, Reason: "abort",
	})
	if err != nil {
		t.Fatalf("CancelTask failed: %v", err)
	}
	if resp.Cancelled != 2 || resp.StopErrors["c-1"] != "stop rpc timeout" || resp.StopErrors["c-2"] != "" {
		t.Fatalf("expected StopErrors[c-1]=stop rpc timeout, got %+v", resp)
	}
}

func TestWorktreeOwnedScopeIsolation(t *testing.T) {
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ownSum, _ := st.CreateWithOptions(ctx, session.CreateOptions{Owner: "dev.example.bots", Title: "own"})
	otherSum, _ := st.CreateWithOptions(ctx, session.CreateOptions{Owner: "dev.example.other", Title: "other"})

	caller := capgate.CallerIdentity{
		PluginID: "dev.example.bots",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapWorktree, Scope: "owned"},
			{Name: pluginapi.CapSessionsSubsession, Scope: "owned-worktree"},
		},
	}
	deps := Deps{
		Store: st,
		WorktreeOps: stubWorktreeOps{items: []pluginapi.WorktreeManagedItem{
			{SessionID: ownSum.ID}, {SessionID: otherSum.ID},
		}},
	}

	// list 仅返回归属本插件的工作树。
	raw, err := handleWorktreeAction(ctx, deps, capgate.Request{Caller: caller, Action: pluginapi.WorktreeActionList})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	var listResp pluginapi.WorktreeListResponse
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Items) != 1 || listResp.Items[0].SessionID != ownSum.ID {
		t.Fatalf("expected only owned item, got %+v err=%v", listResp, err)
	}
	// status/remove 跨插件或 merge 均被拒绝。
	if _, err := handleWorktreeAction(ctx, deps, capgate.Request{Caller: caller, Action: pluginapi.WorktreeActionStatus, SessionID: otherSum.ID}); err == nil {
		t.Fatal("expected cross-plugin status denied")
	}
	if _, err := handleWorktreeAction(ctx, deps, capgate.Request{Caller: caller, Action: pluginapi.WorktreeActionRemove, SessionID: otherSum.ID}); err == nil {
		t.Fatal("expected cross-plugin remove denied")
	}
	if _, err := handleWorktreeAction(ctx, deps, capgate.Request{Caller: caller, Action: pluginapi.WorktreeActionMerge, SessionID: ownSum.ID}); err == nil {
		t.Fatal("expected merge denied under owned scope")
	}
	if err := capgate.CheckAccess(caller, pluginapi.CapWorktree, pluginapi.WorktreeActionMerge, nil); err == nil {
		t.Fatal("expected capgate merge denied under owned scope")
	}
	if err := capgate.CheckAccess(caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, nil); err != nil {
		t.Fatalf("expected capgate status allowed, got %v", err)
	}
	// owned-worktree 写会话必须 useWorktree=true。
	if _, _, err := prepareScopedLaunch(ctx, caller, pluginapi.SubsessionLaunchRequest{ReadOnly: false, UseWorktree: false}); err == nil {
		t.Fatal("expected writable launch without useWorktree denied")
	}
	lctx, _, err := prepareScopedLaunch(ctx, caller, pluginapi.SubsessionLaunchRequest{ReadOnly: false, UseWorktree: true})
	if err != nil || !subsessionScopeFlags(lctx).RequireWorktree {
		t.Fatalf("expected RequireWorktree flag set, err=%v flags=%+v", err, subsessionScopeFlags(lctx))
	}
}
