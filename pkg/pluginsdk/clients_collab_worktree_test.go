// clients_collab_worktree_test.go 验证 WorktreeClient 全部 9 动作、WakeupsClient 全部 5 动作、参数早校验与能力鉴权。
package pluginsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func assertPluginErrCode(t *testing.T, err error, want pluginapi.Code, desc ...string) {
	t.Helper()
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != want {
		if len(desc) > 0 && desc[0] != "" {
			t.Fatalf("%s: expected error code %q, got %v", desc[0], want, err)
		}
		t.Fatalf("expected plugin error code %q, got %v", want, err)
	}
}

func TestWorktreeClientEndToEndAndValidation(t *testing.T) {
	var seenActions []string
	var seenSessionIDs []string

	emptySchema := json.RawMessage(`{"type":"object"}`)
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.worktree", Version: "1.0.0"})
	if err := srv.Tool("wt_probe", emptySchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 1. 必填 ID 参数早校验，不应向宿主发出任何请求。
		_, err := run.Worktree().SetProjectPick(ctx, pluginapi.WorktreeSetProjectPickRequest{ProjectID: "   ", Enabled: true})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty projectId in SetProjectPick")
		_, err = run.Worktree().Sync(ctx, pluginapi.WorktreeSyncRequest{SessionID: ""})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty sessionId in Sync")
		_, err = run.Worktree().Merge(ctx, pluginapi.WorktreeMergeRequest{SessionID: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty sessionId in Merge")
		_, err = run.Worktree().Remove(ctx, pluginapi.WorktreeRemoveRequest{SessionID: ""})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty sessionId in Remove")

		var nilWT *pluginsdk.WorktreeClient
		_, err = nilWT.GetConfig(ctx)
		assertPluginErrCode(t, err, pluginapi.CodeProcessExited, "nil WorktreeClient")

		// 2. 依次调用全部 9 个动作（覆盖 ToolRun.Worktree 与 Host.Worktree）。
		st, err := run.Worktree().Status(ctx, pluginapi.WorktreeStatusRequest{SessionID: "sess-1", ProjectID: "proj-1", Refresh: true})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		listed, err := run.Worktree().List(ctx, pluginapi.WorktreeListRequest{Refresh: true})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		cfg, err := run.Host.Worktree().GetConfig(ctx)
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		savedCfg, err := run.Host.Worktree().SaveConfig(ctx, pluginapi.WorktreeSaveConfigRequest{
			Config: pluginapi.WorktreeConfig{RootDir: "~/wt", FetchFirst: true, AutoClean: true, KeepLimit: 12},
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		pick, err := run.Worktree().SetProjectPick(ctx, pluginapi.WorktreeSetProjectPickRequest{ProjectID: "proj-1", Enabled: true})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		synced, err := run.Worktree().Sync(ctx, pluginapi.WorktreeSyncRequest{SessionID: "sess-1", Abort: false})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		merged, err := run.Host.Worktree().Merge(ctx, pluginapi.WorktreeMergeRequest{SessionID: "sess-1"})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		removed, err := run.Worktree().Remove(ctx, pluginapi.WorktreeRemoveRequest{SessionID: "sess-1", Force: false})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		cleaned, err := run.Host.Worktree().Clean(ctx, pluginapi.WorktreeCleanRequest{IgnoreAutoCleanFlag: true})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"status":   st,
			"list":     listed,
			"config":   cfg,
			"savedCfg": savedCfg,
			"pick":     pick,
			"sync":     synced,
			"merge":    merged,
			"remove":   removed,
			"clean":    cleaned,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(pluginapi.CapWorktree),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			seenSessionIDs = append(seenSessionIDs, req.SessionID)
			switch req.Action {
			case pluginapi.WorktreeActionStatus:
				b, _ := json.Marshal(pluginapi.WorktreeStatusResponse{
					SessionID: "sess-1", ProjectID: "proj-1", ProjectPicked: true,
					HasActiveWorktree: true, Branch: "plume/session-sess-1", Base: "main", Exists: true,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionList:
				b, _ := json.Marshal(pluginapi.WorktreeListResponse{
					Items:           []pluginapi.WorktreeManagedItem{{SessionID: "sess-1", Branch: "plume/session-sess-1", Active: true}},
					Config:          pluginapi.WorktreeConfig{KeepLimit: 15},
					ResolvedRootDir: "/var/tmp/wt",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionGetConfig:
				b, _ := json.Marshal(pluginapi.WorktreeConfigResponse{
					Config:          pluginapi.WorktreeConfig{KeepLimit: 15},
					ResolvedRootDir: "/var/tmp/wt",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionSaveConfig:
				var in pluginapi.WorktreeSaveConfigRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				b, _ := json.Marshal(pluginapi.WorktreeConfigResponse{Config: in.Config, ResolvedRootDir: "/var/tmp/wt-custom"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionSetProjectPick:
				var in pluginapi.WorktreeSetProjectPickRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				b, _ := json.Marshal(pluginapi.WorktreeSetProjectPickResponse{ProjectID: in.ProjectID, Enabled: in.Enabled})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionSync:
				b, _ := json.Marshal(pluginapi.WorktreeSyncResponse{Commits: 2, BaseBranch: "main"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionMerge:
				b, _ := json.Marshal(pluginapi.WorktreeMergeResponse{Commits: 3, MergedCommit: "abc123", Method: "in-place", BaseBranch: "main", SourceBranch: "plume/session-sess-1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionRemove:
				b, _ := json.Marshal(pluginapi.WorktreeRemoveResponse{OK: true, SessionID: "sess-1", Branch: "plume/session-sess-1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WorktreeActionClean:
				b, _ := json.Marshal(pluginapi.WorktreeCleanResponse{CleanedSessionIDs: []string{"sess-old"}, SkippedDirty: 1, SkippedActive: 1})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("wt_probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool wt_probe failed: %v", err)
	}
	wantActions := []string{
		"status", "list", "get_config", "save_config",
		"set_project_pick", "sync", "merge", "remove", "clean",
	}
	if len(seenActions) != len(wantActions) {
		t.Fatalf("seenActions = %v, want %v", seenActions, wantActions)
	}
	for i, a := range wantActions {
		if seenActions[i] != a {
			t.Fatalf("seenActions[%d] = %q, want %q", i, seenActions[i], a)
		}
		if seenSessionIDs[i] != "sess-1" {
			t.Fatalf("seenSessionIDs[%d] = %q, want sess-1", i, seenSessionIDs[i])
		}
	}

	var decoded struct {
		Status   pluginapi.WorktreeStatusResponse         `json:"status"`
		List     pluginapi.WorktreeListResponse           `json:"list"`
		Config   pluginapi.WorktreeConfigResponse         `json:"config"`
		SavedCfg pluginapi.WorktreeConfigResponse         `json:"savedCfg"`
		Pick     pluginapi.WorktreeSetProjectPickResponse `json:"pick"`
		Sync     pluginapi.WorktreeSyncResponse           `json:"sync"`
		Merge    pluginapi.WorktreeMergeResponse          `json:"merge"`
		Remove   pluginapi.WorktreeRemoveResponse         `json:"remove"`
		Clean    pluginapi.WorktreeCleanResponse          `json:"clean"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal tool output: %v", err)
	}
	if !decoded.Status.HasActiveWorktree || len(decoded.List.Items) != 1 || decoded.Config.Config.KeepLimit != 15 ||
		decoded.SavedCfg.Config.KeepLimit != 12 || !decoded.Pick.Enabled || decoded.Sync.Commits != 2 ||
		decoded.Merge.MergedCommit != "abc123" || !decoded.Remove.OK || len(decoded.Clean.CleanedSessionIDs) != 1 {
		t.Fatalf("unexpected decoded worktree results: %+v", decoded)
	}
}

func TestWakeupsClientEndToEndAndValidation(t *testing.T) {
	var seenActions []string
	var seenListScope string

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.wakeups", Version: "1.0.0"})
	if err := srv.Tool("wakeup_probe", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 1. 必填字段与空客户端防御（不得触达宿主）。
		_, err := run.Wakeups().RemoveTask(ctx, pluginapi.ScheduledTaskRemoveRequest{TaskID: "  "})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty taskId in RemoveTask")
		_, err = run.Wakeups().RunNow(ctx, pluginapi.ScheduledTaskRunNowRequest{TaskID: ""})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty taskId in RunNow")
		_, err = run.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{Name: " ", Prompt: "p"}})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty task.name in SaveTask")
		_, err = run.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{Task: pluginapi.ScheduledTask{Name: "n", Prompt: "  "}})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty task.prompt in SaveTask")
		_, err = run.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{MarkSeen: true})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty task.id with MarkSeen")
		toggle := false
		_, err = run.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{ToggleEnabled: &toggle})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument, "empty task.id with ToggleEnabled")

		var nilWakeups *pluginsdk.WakeupsClient
		_, err = nilWakeups.ListTasks(ctx)
		assertPluginErrCode(t, err, pluginapi.CodeProcessExited, "nil WakeupsClient")

		// 2. 完整 5 动作 + MarkAllSeen / ToggleEnabled 路径。
		listed, err := run.Wakeups().ListTasks(ctx)
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		saved, err := run.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name:      "Daily Digest",
				Prompt:    "summarize updates",
				Enabled:   true,
				Kind:      pluginapi.ScheduledTaskKindDaily,
				DailyTime: "09:00",
			},
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		markedAll, err := run.Host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{MarkAllSeen: true})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		toggled, err := run.Host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
			Task:          pluginapi.ScheduledTask{ID: saved.Task.ID},
			ToggleEnabled: &toggle,
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		runRes, err := run.Wakeups().RunNow(ctx, pluginapi.ScheduledTaskRunNowRequest{TaskID: saved.Task.ID})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		dueRes, err := run.Host.Wakeups().CheckDue(ctx)
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		remRes, err := run.Wakeups().RemoveTask(ctx, pluginapi.ScheduledTaskRemoveRequest{TaskID: saved.Task.ID})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"listed":    listed,
			"saved":     saved,
			"markedAll": markedAll,
			"toggled":   toggled,
			"runNow":    runRes,
			"checkDue":  dueRes,
			"removed":   remRes,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	sampleTask := pluginapi.ScheduledTask{
		ID:        "task-42",
		Name:      "Daily Digest",
		Prompt:    "summarize updates",
		Enabled:   true,
		Kind:      pluginapi.ScheduledTaskKindDaily,
		DailyTime: "09:00",
		CreatedAt: 1700000000000,
		UpdatedAt: 1700000000000,
		NextRunAt: 1700086400000,
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-2"),
		plugintest.WithCapabilities(pluginapi.CapWakeupsSchedule),
		plugintest.WithCapabilityHandler(pluginapi.CapWakeupsSchedule, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			switch req.Action {
			case pluginapi.WakeupActionList:
				var in pluginapi.ScheduledTaskListRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				seenListScope = in.Scope
				b, _ := json.Marshal(pluginapi.ScheduledTaskListResponse{
					Tasks:              []pluginapi.ScheduledTask{sampleTask},
					UnseenFailureCount: 1,
					ServerNowUnixMs:    1700000050000,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WakeupActionSave:
				var in pluginapi.ScheduledTaskSaveRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				if in.MarkAllSeen {
					b, _ := json.Marshal(pluginapi.ScheduledTaskSaveResponse{MarkedCount: 2})
					return pluginapi.CapabilityResult{Data: b}, nil
				}
				outTask := sampleTask
				if in.ToggleEnabled != nil {
					outTask.Enabled = *in.ToggleEnabled
				}
				b, _ := json.Marshal(pluginapi.ScheduledTaskSaveResponse{Task: outTask})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WakeupActionRunNow:
				b, _ := json.Marshal(pluginapi.ScheduledTaskRunNowResponse{Task: sampleTask, SessionID: "sess-run-1"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WakeupActionCheckDue:
				b, _ := json.Marshal(pluginapi.ScheduledTaskCheckDueResponse{Triggered: 1, Tasks: []pluginapi.ScheduledTask{sampleTask}, UnseenFailureCount: 0})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.WakeupActionRemove:
				b, _ := json.Marshal(pluginapi.ScheduledTaskRemoveResponse{OK: true, TaskID: "task-42"})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("wakeup_probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool wakeup_probe failed: %v", err)
	}
	if seenListScope != pluginapi.WakeupScopeTasks {
		t.Fatalf("ListTasks sent scope=%q, want %q", seenListScope, pluginapi.WakeupScopeTasks)
	}
	wantActions := []string{"list", "save", "save", "save", "run_now", "check_due", "remove"}
	if len(seenActions) != len(wantActions) {
		t.Fatalf("seenActions = %v, want %v", seenActions, wantActions)
	}
	for i, a := range wantActions {
		if seenActions[i] != a {
			t.Fatalf("seenActions[%d] = %q, want %q", i, seenActions[i], a)
		}
	}

	var decoded struct {
		Listed    pluginapi.ScheduledTaskListResponse     `json:"listed"`
		Saved     pluginapi.ScheduledTaskSaveResponse     `json:"saved"`
		MarkedAll pluginapi.ScheduledTaskSaveResponse     `json:"markedAll"`
		Toggled   pluginapi.ScheduledTaskSaveResponse     `json:"toggled"`
		RunNow    pluginapi.ScheduledTaskRunNowResponse   `json:"runNow"`
		CheckDue  pluginapi.ScheduledTaskCheckDueResponse `json:"checkDue"`
		Removed   pluginapi.ScheduledTaskRemoveResponse   `json:"removed"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if len(decoded.Listed.Tasks) != 1 || decoded.Saved.Task.ID != "task-42" ||
		decoded.MarkedAll.MarkedCount != 2 || decoded.Toggled.Task.Enabled ||
		decoded.RunNow.SessionID != "sess-run-1" || decoded.CheckDue.Triggered != 1 || !decoded.Removed.OK {
		t.Fatalf("unexpected decoded wakeups results: %+v", decoded)
	}
}

func TestWorktreeAndWakeupsRequireCapabilityGrant(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.collabdeny", Version: "1.0.0"})
	if err := srv.Tool("try_wt", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.Worktree().GetConfig(ctx)
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}
	if err := srv.Tool("try_wakeups", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.Wakeups().ListTasks(ctx)
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatalf("Tool register: %v", err)
	}

	h := plugintest.New(t, srv)
	_, err := h.CallTool("try_wt", json.RawMessage(`{}`))
	assertPluginErrCode(t, err, pluginapi.CodePermissionDenied, "worktree without grant")
	_, err = h.CallTool("try_wakeups", json.RawMessage(`{}`))
	assertPluginErrCode(t, err, pluginapi.CodePermissionDenied, "wakeups without grant")
}
