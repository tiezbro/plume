// collab_worktree_test.go 验证 CapWorktree、CapWakeupsSchedule 动作常量、Manifest Schema 及全部 DTO 的 JSON 往返契约。
package pluginapi

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestCapWorktreeAndWakeupsCapabilitiesAndSchema(t *testing.T) {
	if CapWorktree != "workspace.worktree" || !ValidCapability(CapWorktree) {
		t.Fatalf("unexpected CapWorktree: %q valid=%v", CapWorktree, ValidCapability(CapWorktree))
	}
	// 确认只读 workspace.git 边界保持原样未受影响。
	if CapWorkspaceGit != "workspace.git" || !ValidCapability(CapWorkspaceGit) {
		t.Fatalf("unexpected CapWorkspaceGit: %q valid=%v", CapWorkspaceGit, ValidCapability(CapWorkspaceGit))
	}
	if CapWakeupsSchedule != "wakeups.schedule" || !ValidCapability(CapWakeupsSchedule) {
		t.Fatalf("unexpected CapWakeupsSchedule: %q valid=%v", CapWakeupsSchedule, ValidCapability(CapWakeupsSchedule))
	}

	wantWorktreeActions := []string{
		WorktreeActionStatus,
		WorktreeActionList,
		WorktreeActionGetConfig,
		WorktreeActionSaveConfig,
		WorktreeActionSetProjectPick,
		WorktreeActionSync,
		WorktreeActionMerge,
		WorktreeActionRemove,
		WorktreeActionClean,
	}
	expectWorktreeActions := []string{
		"status", "list", "get_config", "save_config",
		"set_project_pick", "sync", "merge", "remove", "clean",
	}
	if !reflect.DeepEqual(wantWorktreeActions, expectWorktreeActions) {
		t.Fatalf("worktree action constants mismatch: got=%v want=%v", wantWorktreeActions, expectWorktreeActions)
	}

	wantWakeupActions := []string{
		WakeupActionList,
		WakeupActionSave,
		WakeupActionRemove,
		WakeupActionRunNow,
		WakeupActionCheckDue,
	}
	expectWakeupActions := []string{"list", "save", "remove", "run_now", "check_due"}
	if !reflect.DeepEqual(wantWakeupActions, expectWakeupActions) {
		t.Fatalf("wakeup action constants mismatch: got=%v want=%v", wantWakeupActions, expectWakeupActions)
	}
	if WakeupScopeTasks != "tasks" {
		t.Fatalf("unexpected WakeupScopeTasks: %q", WakeupScopeTasks)
	}

	m := baseManifestForSlotTest(nil)
	m.Capabilities = []CapabilityGrant{
		{Name: CapWorktree, Reason: "manage isolated git worktrees"},
		{Name: CapWakeupsSchedule, Reason: "manage persistent scheduled turns"},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest with CapWorktree + CapWakeupsSchedule failed: %v", err)
	}
	if len(parsed.Capabilities) != 2 || parsed.Capabilities[0].Name != CapWorktree || parsed.Capabilities[1].Name != CapWakeupsSchedule {
		t.Fatalf("unexpected parsed capabilities: %+v", parsed.Capabilities)
	}

	schemaBytes, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	if _, err := strictjson.Parse(schemaBytes, 24); err != nil {
		t.Fatalf("manifest-v2.schema.json invalid strict JSON: %v", err)
	}
	schemaText := string(schemaBytes)
	for _, token := range []string{`"workspace.worktree"`, `"workspace.git"`, `"wakeups.schedule"`} {
		if !strings.Contains(schemaText, token) {
			t.Fatalf("manifest-v2.schema.json missing %s", token)
		}
	}
}

func TestWorktreeDTOJSONRoundtrip(t *testing.T) {
	assertRoundtrip := func(name string, in any, dst any, wantKeys ...string) {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		for _, k := range wantKeys {
			if !strings.Contains(string(b), `"`+k+`"`) {
				t.Fatalf("%s missing json key %q: %s", name, k, string(b))
			}
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
	}

	cfg := WorktreeConfig{
		RootDir:    "~/plume-wt",
		FetchFirst: true,
		AutoClean:  true,
		KeepLimit:  20,
	}
	var gotCfg WorktreeConfig
	assertRoundtrip("WorktreeConfig", cfg, &gotCfg, "rootDir", "fetchFirst", "autoClean", "keepLimit")
	if gotCfg != cfg {
		t.Fatalf("WorktreeConfig roundtrip mismatch: got=%+v want=%+v", gotCfg, cfg)
	}

	statusReq := WorktreeStatusRequest{SessionID: "sess-1", ProjectID: "proj-1", Refresh: true}
	var gotStatusReq WorktreeStatusRequest
	assertRoundtrip("WorktreeStatusRequest", statusReq, &gotStatusReq, "sessionId", "projectId", "refresh")
	if gotStatusReq != statusReq {
		t.Fatalf("WorktreeStatusRequest mismatch: got=%+v", gotStatusReq)
	}

	statusResp := WorktreeStatusResponse{
		SessionID:         "sess-1",
		ProjectID:         "proj-1",
		ProjectPicked:     true,
		HasActiveWorktree: true,
		Branch:            "plume/session-sess-1",
		Base:              "main",
		Root:              "/tmp/wt/sess-1",
		CWD:               "/tmp/wt/sess-1/sub",
		RepoRoot:          "/tmp/repo",
		SubDir:            "sub",
		Detached:          true,
		Error:             "probe warning",
		Exists:            true,
		Dirty:             true,
		Uncommitted:       []string{"a.go", "b.go"},
		UnmergedCount:     3,
		BehindCount:       2,
		Conflicted:        true,
		ConflictFiles:     []string{"a.go"},
		CurrentBranch:     "plume/session-sess-1",
		BranchExists:      true,
		BaseExists:        true,
		Running:           true,
		Archived:          true,
		CreatedAt:         1700000100,
		UpdatedAt:         1700000200,
	}
	var gotStatusResp WorktreeStatusResponse
	assertRoundtrip(
		"WorktreeStatusResponse",
		statusResp,
		&gotStatusResp,
		"sessionId", "projectId", "projectPicked", "hasActiveWorktree", "branch", "base",
		"root", "cwd", "repoRoot", "subDir", "detached", "error", "exists", "dirty",
		"uncommitted", "unmergedCount", "behindCount", "conflicted", "conflictFiles",
		"currentBranch", "branchExists", "baseExists", "running", "archived", "createdAt", "updatedAt",
	)
	if !reflect.DeepEqual(gotStatusResp, statusResp) {
		t.Fatalf("WorktreeStatusResponse mismatch:\ngot:  %+v\nwant: %+v", gotStatusResp, statusResp)
	}

	listReq := WorktreeListRequest{Refresh: true}
	var gotListReq WorktreeListRequest
	assertRoundtrip("WorktreeListRequest", listReq, &gotListReq, "refresh")
	if gotListReq != listReq {
		t.Fatalf("WorktreeListRequest mismatch: got=%+v", gotListReq)
	}

	listResp := WorktreeListResponse{
		Items: []WorktreeManagedItem{{
			SessionID:         "sess-1",
			ProjectID:         "proj-1",
			ProjectName:       "Plume Workspace",
			HasActiveWorktree: true,
			Branch:            "plume/session-sess-1",
			Base:              "main",
			Root:              "/tmp/wt/sess-1",
			CWD:               "/tmp/wt/sess-1",
			RepoRoot:          "/tmp/repo",
			SubDir:            "pkg",
			Exists:            true,
			Dirty:             true,
			Uncommitted:       []string{"main.go"},
			UnmergedCount:     1,
			BehindCount:       4,
			Conflicted:        false,
			CurrentBranch:     "plume/session-sess-1",
			BranchExists:      true,
			BaseExists:        true,
			CreatedAt:         1700000100,
			UpdatedAt:         1700000200,
			Active:            true,
		}},
		Config:          cfg,
		ResolvedRootDir: "/var/tmp/worktrees",
	}
	var gotListResp WorktreeListResponse
	assertRoundtrip("WorktreeListResponse", listResp, &gotListResp, "items", "config", "resolvedRootDir", "active", "projectName")
	if !reflect.DeepEqual(gotListResp, listResp) {
		t.Fatalf("WorktreeListResponse mismatch:\ngot:  %+v\nwant: %+v", gotListResp, listResp)
	}

	var gotGetCfg WorktreeGetConfigRequest
	assertRoundtrip("WorktreeGetConfigRequest", WorktreeGetConfigRequest{}, &gotGetCfg)

	saveCfgReq := WorktreeSaveConfigRequest{Config: cfg}
	var gotSaveCfgReq WorktreeSaveConfigRequest
	assertRoundtrip("WorktreeSaveConfigRequest", saveCfgReq, &gotSaveCfgReq, "config", "keepLimit")
	if gotSaveCfgReq != saveCfgReq {
		t.Fatalf("WorktreeSaveConfigRequest mismatch: got=%+v", gotSaveCfgReq)
	}

	cfgResp := WorktreeConfigResponse{Config: cfg, ResolvedRootDir: "/var/tmp/worktrees"}
	var gotCfgResp WorktreeConfigResponse
	assertRoundtrip("WorktreeConfigResponse", cfgResp, &gotCfgResp, "config", "resolvedRootDir")
	if gotCfgResp != cfgResp {
		t.Fatalf("WorktreeConfigResponse mismatch: got=%+v", gotCfgResp)
	}

	pickReq := WorktreeSetProjectPickRequest{ProjectID: "proj-1", Enabled: false}
	var gotPickReq WorktreeSetProjectPickRequest
	assertRoundtrip("WorktreeSetProjectPickRequest", pickReq, &gotPickReq, "projectId", "enabled")
	if gotPickReq != pickReq {
		t.Fatalf("WorktreeSetProjectPickRequest mismatch: got=%+v", gotPickReq)
	}

	pickResp := WorktreeSetProjectPickResponse{ProjectID: "proj-1", Enabled: true}
	var gotPickResp WorktreeSetProjectPickResponse
	assertRoundtrip("WorktreeSetProjectPickResponse", pickResp, &gotPickResp, "projectId", "enabled")
	if gotPickResp != pickResp {
		t.Fatalf("WorktreeSetProjectPickResponse mismatch: got=%+v", gotPickResp)
	}

	syncReq := WorktreeSyncRequest{SessionID: "sess-1", Abort: true}
	var gotSyncReq WorktreeSyncRequest
	assertRoundtrip("WorktreeSyncRequest", syncReq, &gotSyncReq, "sessionId", "abort")
	if gotSyncReq != syncReq {
		t.Fatalf("WorktreeSyncRequest mismatch: got=%+v", gotSyncReq)
	}

	syncResp := WorktreeSyncResponse{
		AlreadyUpToDate:  false,
		Commits:          2,
		UncommittedCount: 1,
		Conflicted:       true,
		ConflictFiles:    []string{"README.md"},
		BaseBranch:       "main",
		Aborted:          true,
	}
	var gotSyncResp WorktreeSyncResponse
	assertRoundtrip("WorktreeSyncResponse", syncResp, &gotSyncResp, "commits", "uncommittedCount", "conflicted", "conflictFiles", "baseBranch", "aborted")
	if !reflect.DeepEqual(gotSyncResp, syncResp) {
		t.Fatalf("WorktreeSyncResponse mismatch: got=%+v", gotSyncResp)
	}

	mergeReq := WorktreeMergeRequest{SessionID: "sess-1"}
	var gotMergeReq WorktreeMergeRequest
	assertRoundtrip("WorktreeMergeRequest", mergeReq, &gotMergeReq, "sessionId")
	if gotMergeReq != mergeReq {
		t.Fatalf("WorktreeMergeRequest mismatch: got=%+v", gotMergeReq)
	}

	mergeResp := WorktreeMergeResponse{
		AlreadyUpToDate:  false,
		Commits:          4,
		UncommittedCount: 0,
		ConflictFiles:    []string{"go.mod"},
		ElsewherePath:    "/tmp/other-wt",
		MergedCommit:     "deadbeef",
		Method:           "merge-tree",
		BaseBranch:       "main",
		SourceBranch:     "plume/session-sess-1",
	}
	var gotMergeResp WorktreeMergeResponse
	assertRoundtrip("WorktreeMergeResponse", mergeResp, &gotMergeResp, "commits", "conflictFiles", "elsewherePath", "mergedCommit", "method", "baseBranch", "sourceBranch")
	if !reflect.DeepEqual(gotMergeResp, mergeResp) {
		t.Fatalf("WorktreeMergeResponse mismatch: got=%+v", gotMergeResp)
	}

	remReq := WorktreeRemoveRequest{SessionID: "sess-1", Force: true, ClearErrorOnly: true}
	var gotRemReq WorktreeRemoveRequest
	assertRoundtrip("WorktreeRemoveRequest", remReq, &gotRemReq, "sessionId", "force", "clearErrorOnly")
	if gotRemReq != remReq {
		t.Fatalf("WorktreeRemoveRequest mismatch: got=%+v", gotRemReq)
	}

	remResp := WorktreeRemoveResponse{OK: true, SessionID: "sess-1", Branch: "plume/session-sess-1"}
	var gotRemResp WorktreeRemoveResponse
	assertRoundtrip("WorktreeRemoveResponse", remResp, &gotRemResp, "ok", "sessionId", "branch")
	if gotRemResp != remResp {
		t.Fatalf("WorktreeRemoveResponse mismatch: got=%+v", gotRemResp)
	}

	cleanReq := WorktreeCleanRequest{IgnoreAutoCleanFlag: true}
	var gotCleanReq WorktreeCleanRequest
	assertRoundtrip("WorktreeCleanRequest", cleanReq, &gotCleanReq, "ignoreAutoCleanFlag")
	if gotCleanReq != cleanReq {
		t.Fatalf("WorktreeCleanRequest mismatch: got=%+v", gotCleanReq)
	}

	cleanResp := WorktreeCleanResponse{
		CleanedSessionIDs: []string{"sess-2", "sess-3"},
		SkippedDirty:      1,
		SkippedActive:     2,
	}
	var gotCleanResp WorktreeCleanResponse
	assertRoundtrip("WorktreeCleanResponse", cleanResp, &gotCleanResp, "cleanedSessionIds", "skippedDirty", "skippedActive")
	if !reflect.DeepEqual(gotCleanResp, cleanResp) {
		t.Fatalf("WorktreeCleanResponse mismatch: got=%+v", gotCleanResp)
	}
}

func TestScheduledTaskDTOJSONRoundtripAndTasksJSONCompat(t *testing.T) {
	// 1. 验证与既有 plugins/plume.scheduled/tasks.json 磁盘条目 1:1 无损兼容。
	diskJSON := `{
		"id": "task-1",
		"name": "每日汇总",
		"prompt": "总结昨日进展",
		"projectId": "proj-1",
		"cwd": "/workspace/app",
		"agentId": "native",
		"enabled": true,
		"kind": "daily",
		"dailyTime": "09:30",
		"intervalMinutes": 0,
		"lastRunAt": 1700000100000,
		"lastSessionId": "sess-99",
		"lastStatus": "failed",
		"lastError": "provider timeout",
		"unseenFailure": true,
		"createdAt": 1700000000000,
		"updatedAt": 1700000100500
	}`
	var fromDisk ScheduledTask
	if err := json.Unmarshal([]byte(diskJSON), &fromDisk); err != nil {
		t.Fatalf("unmarshal tasks.json payload: %v", err)
	}
	if fromDisk.ID != "task-1" || fromDisk.Kind != ScheduledTaskKindDaily || fromDisk.DailyTime != "09:30" ||
		fromDisk.LastStatus != ScheduledTaskStatusFailed || !fromDisk.UnseenFailure || fromDisk.LastSessionID != "sess-99" ||
		fromDisk.CreatedAt != 1700000000000 || fromDisk.UpdatedAt != 1700000100500 || fromDisk.NextRunAt != 0 {
		t.Fatalf("unexpected decoded tasks.json task: %+v", fromDisk)
	}

	fromDisk.NextRunAt = 1700086400000
	reEncoded, err := json.Marshal(fromDisk)
	if err != nil {
		t.Fatalf("marshal ScheduledTask: %v", err)
	}
	for _, key := range []string{
		"id", "name", "prompt", "projectId", "cwd", "agentId", "enabled", "kind",
		"dailyTime", "lastRunAt", "lastSessionId", "lastStatus", "lastError",
		"unseenFailure", "createdAt", "updatedAt", "nextRunAt",
	} {
		if !strings.Contains(string(reEncoded), `"`+key+`"`) {
			t.Fatalf("ScheduledTask missing key %q: %s", key, string(reEncoded))
		}
	}
	var roundtripped ScheduledTask
	if err := json.Unmarshal(reEncoded, &roundtripped); err != nil {
		t.Fatalf("unmarshal roundtripped ScheduledTask: %v", err)
	}
	if roundtripped != fromDisk {
		t.Fatalf("ScheduledTask roundtrip mismatch: got=%+v want=%+v", roundtripped, fromDisk)
	}

	// 2. 验证 5 组持久化定时唤醒 DTO 往返与 ToggleEnabled 三态编码。
	listReq := ScheduledTaskListRequest{Scope: WakeupScopeTasks}
	listReqBytes, err := json.Marshal(listReq)
	if err != nil || string(listReqBytes) != `{"scope":"tasks"}` {
		t.Fatalf("unexpected ScheduledTaskListRequest json: %s err=%v", string(listReqBytes), err)
	}

	listResp := ScheduledTaskListResponse{
		Tasks:              []ScheduledTask{fromDisk},
		UnseenFailureCount: 1,
		ServerNowUnixMs:    1700000200000,
		SessionStatuses: map[string]ScheduledTaskSessionStatus{
			"sess-99": {Exists: true, Running: true, WaitingApproval: true},
		},
	}
	listRespBytes, err := json.Marshal(listResp)
	if err != nil {
		t.Fatalf("marshal ScheduledTaskListResponse: %v", err)
	}
	var gotListResp ScheduledTaskListResponse
	if err := json.Unmarshal(listRespBytes, &gotListResp); err != nil || !reflect.DeepEqual(gotListResp, listResp) {
		t.Fatalf("ScheduledTaskListResponse mismatch: got=%+v err=%v", gotListResp, err)
	}

	disabled := false
	saveReq := ScheduledTaskSaveRequest{
		Task:          ScheduledTask{ID: "task-1", Kind: ScheduledTaskKindInterval, IntervalMinutes: 30},
		MarkSeen:      true,
		MarkAllSeen:   false,
		ToggleEnabled: &disabled,
	}
	saveReqBytes, err := json.Marshal(saveReq)
	if err != nil {
		t.Fatalf("marshal ScheduledTaskSaveRequest: %v", err)
	}
	if !strings.Contains(string(saveReqBytes), `"toggleEnabled":false`) || !strings.Contains(string(saveReqBytes), `"markSeen":true`) {
		t.Fatalf("unexpected ScheduledTaskSaveRequest json: %s", string(saveReqBytes))
	}
	var gotSaveReq ScheduledTaskSaveRequest
	if err := json.Unmarshal(saveReqBytes, &gotSaveReq); err != nil || gotSaveReq.ToggleEnabled == nil || *gotSaveReq.ToggleEnabled != false {
		t.Fatalf("ScheduledTaskSaveRequest ToggleEnabled mismatch: got=%+v err=%v", gotSaveReq, err)
	}

	saveResp := ScheduledTaskSaveResponse{Task: fromDisk, MarkedCount: 3}
	saveRespBytes, _ := json.Marshal(saveResp)
	var gotSaveResp ScheduledTaskSaveResponse
	if err := json.Unmarshal(saveRespBytes, &gotSaveResp); err != nil || gotSaveResp != saveResp {
		t.Fatalf("ScheduledTaskSaveResponse mismatch: got=%+v err=%v", gotSaveResp, err)
	}

	remReq := ScheduledTaskRemoveRequest{TaskID: "task-1"}
	remResp := ScheduledTaskRemoveResponse{OK: true, TaskID: "task-1"}
	runReq := ScheduledTaskRunNowRequest{TaskID: "task-1"}
	runResp := ScheduledTaskRunNowResponse{Task: fromDisk, SessionID: "sess-100"}
	dueResp := ScheduledTaskCheckDueResponse{Triggered: 2, Tasks: []ScheduledTask{fromDisk}, UnseenFailureCount: 1}

	for name, pair := range map[string][2]any{
		"RemoveRequest":   {remReq, &ScheduledTaskRemoveRequest{}},
		"RemoveResponse":  {remResp, &ScheduledTaskRemoveResponse{}},
		"RunNowRequest":   {runReq, &ScheduledTaskRunNowRequest{}},
		"RunNowResponse":  {runResp, &ScheduledTaskRunNowResponse{}},
		"CheckDueRequest": {ScheduledTaskCheckDueRequest{}, &ScheduledTaskCheckDueRequest{}},
		"CheckDueResp":    {dueResp, &ScheduledTaskCheckDueResponse{}},
	} {
		b, err := json.Marshal(pair[0])
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := json.Unmarshal(b, pair[1]); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
	}
}
