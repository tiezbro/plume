// worktree_collab_ops_test.go 覆盖 workspace.worktree 9 动作真实 Git 仓库闭环、
// scheduled.Store 兼容落盘/回滚、scheduled.Scheduler 零休眠单飞调度与 wakeups.schedule 5 动作路由。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext/scheduled"
	"plume/internal/plugin/runtime/capimpl"
)

func testWorktreeCollabCaller(pluginID string) capgate.CallerIdentity {
	return capgate.CallerIdentity{
		PluginID: pluginID,
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapWorktree},
			{Name: pluginapi.CapWakeupsSchedule},
		},
	}
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Plume Test",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=Plume Test",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitCmd(t, dir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGitCmd(t, dir, "add", "README.md")
	runGitCmd(t, dir, "commit", "-m", "initial")
	return dir
}

func TestCapWorktreeAllNineActionsRealGitRepo(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)
	dataDir := t.TempDir()

	coord := wt.NewCoordinator(dataDir)
	var runningMu sync.Mutex
	runningSess := map[string]bool{}
	activeSess := map[string]bool{}
	var changeCalls atomic.Int32

	ops := NewCoordinatorWorktreeOps(coord, CoordinatorWorktreeHooks{
		IsSessionRunning: func(_ context.Context, sid string) bool {
			runningMu.Lock()
			defer runningMu.Unlock()
			return runningSess[sid]
		},
		ActiveSessionIDs: func(_ context.Context) map[string]bool {
			runningMu.Lock()
			defer runningMu.Unlock()
			cp := make(map[string]bool, len(activeSess))
			for k, v := range activeSess {
				cp[k] = v
			}
			return cp
		},
		OnChanged: func(_ context.Context, _ string) { changeCalls.Add(1) },
	})

	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{WorktreeOps: ops})
	caller := testWorktreeCollabCaller("plume.worktree")

	// 1. get_config & 2. save_config
	raw, err := invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionGetConfig, "", map[string]any{})
	if err != nil {
		t.Fatalf("get_config: %v", err)
	}
	var cfgResp pluginapi.WorktreeConfigResponse
	if err := json.Unmarshal(raw, &cfgResp); err != nil || cfgResp.ResolvedRootDir == "" {
		t.Fatalf("unexpected get_config resp: %s err=%v", raw, err)
	}

	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSaveConfig, "", pluginapi.WorktreeSaveConfigRequest{
		Config: pluginapi.WorktreeConfig{AutoClean: true, KeepLimit: 1, FetchFirst: false},
	})
	if err != nil {
		t.Fatalf("save_config: %v", err)
	}
	if err := json.Unmarshal(raw, &cfgResp); err != nil || !cfgResp.Config.AutoClean || cfgResp.Config.KeepLimit != 1 {
		t.Fatalf("unexpected save_config resp: %+v err=%v", cfgResp, err)
	}

	// 3. set_project_pick & project-only status
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSetProjectPick, "", pluginapi.WorktreeSetProjectPickRequest{
		ProjectID: "proj-1", Enabled: true,
	})
	if err != nil {
		t.Fatalf("set_project_pick: %v", err)
	}
	var pickResp pluginapi.WorktreeSetProjectPickResponse
	if err := json.Unmarshal(raw, &pickResp); err != nil || !pickResp.Enabled || pickResp.ProjectID != "proj-1" {
		t.Fatalf("unexpected set_project_pick resp: %+v err=%v", pickResp, err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, "", pluginapi.WorktreeStatusRequest{ProjectID: "proj-1"})
	if err != nil {
		t.Fatalf("project status: %v", err)
	}
	var stResp pluginapi.WorktreeStatusResponse
	if err := json.Unmarshal(raw, &stResp); err != nil || !stResp.ProjectPicked {
		t.Fatalf("expected projectPicked=true, got %+v err=%v", stResp, err)
	}

	// 通过 Coordinator 为 sess-merge 与两个待清理工作树创建真实工作树
	sel := true
	ws1, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "sess-merge", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !ws1.Created || ws1.CWD == "" {
		t.Fatalf("PrepareTurnWorkspace sess-merge: %+v err=%v", ws1, err)
	}
	ws2, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "sess-clean-old", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !ws2.Created {
		t.Fatalf("PrepareTurnWorkspace sess-clean-old: %+v err=%v", ws2, err)
	}
	ws3, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "sess-clean-new", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !ws3.Created {
		t.Fatalf("PrepareTurnWorkspace sess-clean-new: %+v err=%v", ws3, err)
	}
	// 让 sess-clean-old 的更新时间早于 sess-clean-new，使 KeepLimit=1 时确定淘汰 sess-clean-old。
	if rec, ok, gErr := coord.Engine().Store().GetSession("sess-clean-old"); gErr == nil && ok {
		rec.CreatedAt = 1000
		rec.UpdatedAt = 1000
		_ = coord.Engine().Store().PutSession("sess-clean-old", rec)
	}
	activeSess["sess-merge"] = true

	// 4. status（cached & refreshed）以及失败记录错误保留
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, "sess-merge", pluginapi.WorktreeStatusRequest{Refresh: true})
	if err != nil {
		t.Fatalf("status refresh: %v", err)
	}
	stResp = pluginapi.WorktreeStatusResponse{}
	if err := json.Unmarshal(raw, &stResp); err != nil || !stResp.HasActiveWorktree || stResp.Base != "main" || !stResp.Exists {
		t.Fatalf("unexpected active status: %+v err=%v", stResp, err)
	}

	// 写入失败记录，验证 Refresh: true 仍保留 Error，随后 remove(ClearErrorOnly) 清空。
	if err := coord.Engine().Store().PutSession("sess-err", wt.SessionRecord{
		Project: "proj-1", RepoRoot: repo, Error: "init hook failed", UpdatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatalf("PutSession err rec: %v", err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, "", pluginapi.WorktreeStatusRequest{
		SessionID: "sess-err", Refresh: true,
	})
	if err != nil {
		t.Fatalf("status error record: %v", err)
	}
	stResp = pluginapi.WorktreeStatusResponse{}
	if err := json.Unmarshal(raw, &stResp); err != nil || stResp.HasActiveWorktree || stResp.Error != "init hook failed" {
		t.Fatalf("expected preserved error record on refresh, got %+v err=%v", stResp, err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionRemove, "", pluginapi.WorktreeRemoveRequest{
		SessionID: "sess-err", ClearErrorOnly: true,
	})
	if err != nil {
		t.Fatalf("remove ClearErrorOnly: %v", err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, "", pluginapi.WorktreeStatusRequest{SessionID: "sess-err"})
	stResp = pluginapi.WorktreeStatusResponse{}
	if err != nil || json.Unmarshal(raw, &stResp) != nil || stResp.Error != "" {
		t.Fatalf("expected cleared error record, got %+v err=%v", stResp, err)
	}

	// 5. list
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionList, "", pluginapi.WorktreeListRequest{Refresh: true})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var listResp pluginapi.WorktreeListResponse
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Items) < 2 {
		t.Fatalf("unexpected list resp: %+v err=%v", listResp, err)
	}

	// 6. sync（运行中拒绝 -> 正常同步 -> 冲突 + Abort）
	runningMu.Lock()
	runningSess["sess-merge"] = true
	runningMu.Unlock()
	_, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "sess-merge", pluginapi.WorktreeSyncRequest{})
	assertSessErrCode(t, err, pluginapi.CodeBusy)
	_, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionMerge, "sess-merge", pluginapi.WorktreeMergeRequest{})
	assertSessErrCode(t, err, pluginapi.CodeBusy)
	runningMu.Lock()
	runningSess["sess-merge"] = false
	runningMu.Unlock()

	if err := os.WriteFile(filepath.Join(repo, "upstream.txt"), []byte("from-main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "upstream.txt")
	runGitCmd(t, repo, "commit", "-m", "main adds upstream")

	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "sess-merge", pluginapi.WorktreeSyncRequest{})
	if err != nil {
		t.Fatalf("sync normal: %v", err)
	}
	var syncResp pluginapi.WorktreeSyncResponse
	if err := json.Unmarshal(raw, &syncResp); err != nil || syncResp.AlreadyUpToDate || syncResp.Commits < 1 || syncResp.Conflicted {
		t.Fatalf("unexpected sync resp: %+v err=%v", syncResp, err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "sess-merge", pluginapi.WorktreeSyncRequest{})
	syncResp = pluginapi.WorktreeSyncResponse{}
	if err != nil || json.Unmarshal(raw, &syncResp) != nil || !syncResp.AlreadyUpToDate {
		t.Fatalf("expected AlreadyUpToDate on second sync, got %+v err=%v", syncResp, err)
	}

	// 制造 main 与 worktree 冲突并测试 sync Abort
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("main-conflict\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repo, "add", "README.md")
	runGitCmd(t, repo, "commit", "-m", "main edits README")
	if err := os.WriteFile(filepath.Join(ws1.CWD, "README.md"), []byte("wt-conflict\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, ws1.CWD, "add", "README.md")
	runGitCmd(t, ws1.CWD, "commit", "-m", "wt edits README")

	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "sess-merge", pluginapi.WorktreeSyncRequest{})
	if err != nil {
		t.Fatalf("sync conflict should return response with Conflicted=true, err=%v", err)
	}
	syncResp = pluginapi.WorktreeSyncResponse{}
	if err := json.Unmarshal(raw, &syncResp); err != nil || !syncResp.Conflicted || !slices.Contains(syncResp.ConflictFiles, "README.md") {
		t.Fatalf("expected conflict on README.md, got %+v err=%v", syncResp, err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "sess-merge", pluginapi.WorktreeSyncRequest{Abort: true})
	syncResp = pluginapi.WorktreeSyncResponse{}
	if err != nil || json.Unmarshal(raw, &syncResp) != nil || !syncResp.Aborted {
		t.Fatalf("expected sync abort success, got %+v err=%v", syncResp, err)
	}

	// 7. merge（在干净无冲突工作树上提交文件并合并回 main；未提交改动先被拒绝）
	wsMerge, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "sess-merge-clean", ProjectID: "proj-1", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !wsMerge.Created {
		t.Fatalf("PrepareTurnWorkspace sess-merge-clean: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsMerge.CWD, "feature.txt"), []byte("hello-feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionMerge, "sess-merge-clean", pluginapi.WorktreeMergeRequest{}); err == nil {
		t.Fatal("dirty worktree merge should fail")
	}
	runGitCmd(t, wsMerge.CWD, "add", "feature.txt")
	runGitCmd(t, wsMerge.CWD, "commit", "-m", "add feature")

	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionMerge, "sess-merge-clean", pluginapi.WorktreeMergeRequest{})
	if err != nil {
		t.Fatalf("merge clean worktree: %v", err)
	}
	var mergeResp pluginapi.WorktreeMergeResponse
	if err := json.Unmarshal(raw, &mergeResp); err != nil || mergeResp.Commits < 1 || mergeResp.BaseBranch != "main" {
		t.Fatalf("unexpected merge resp: %+v err=%v", mergeResp, err)
	}
	mergedContent, err := os.ReadFile(filepath.Join(repo, "feature.txt"))
	if err != nil || string(mergedContent) != "hello-feature\n" {
		t.Fatalf("expected merged feature.txt in main repo, got %q err=%v", mergedContent, err)
	}

	// 8. remove（RemoveSafe 拒绝脏工作树，Force 强制移除）
	if err := os.WriteFile(filepath.Join(ws1.CWD, "dirty.tmp"), []byte("untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionRemove, "sess-merge", pluginapi.WorktreeRemoveRequest{}); err == nil {
		t.Fatal("safe remove should reject dirty worktree")
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionRemove, "sess-merge", pluginapi.WorktreeRemoveRequest{Force: true})
	if err != nil {
		t.Fatalf("force remove: %v", err)
	}
	var remResp pluginapi.WorktreeRemoveResponse
	if err := json.Unmarshal(raw, &remResp); err != nil || !remResp.OK || !strings.HasPrefix(remResp.Branch, gitutil.DefaultWorktreeBranchPrefix) {
		t.Fatalf("unexpected remove resp: %+v err=%v", remResp, err)
	}

	// 9. clean（KeepLimit=1 且 sess-clean-old 为最旧的非活跃干净工作树，验证被自动清理）
	_, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSaveConfig, "", pluginapi.WorktreeSaveConfigRequest{
		Config: pluginapi.WorktreeConfig{AutoClean: false, KeepLimit: 1},
	})
	if err != nil {
		t.Fatalf("save_config KeepLimit=1: %v", err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionClean, "", pluginapi.WorktreeCleanRequest{
		IgnoreAutoCleanFlag: true,
	})
	if err != nil {
		t.Fatalf("clean: %v", err)
	}
	var cleanResp pluginapi.WorktreeCleanResponse
	if err := json.Unmarshal(raw, &cleanResp); err != nil || !slices.Contains(cleanResp.CleanedSessionIDs, "sess-clean-old") {
		t.Fatalf("expected sess-clean-old cleaned, got %+v err=%v", cleanResp, err)
	}
	if changeCalls.Load() == 0 {
		t.Fatal("expected OnChanged hook to fire on mutations")
	}

	// 未知动作、非法 ID 与未配置 capability 错误码校验
	_, err = invokeSess(t, router, caller, pluginapi.CapWorktree, "unknown_op", "", map[string]any{})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSetProjectPick, "", pluginapi.WorktreeSetProjectPickRequest{ProjectID: "../bad"})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)

	unconfigured := capimpl.New(capimpl.Config{})
	RegisterAll(unconfigured, Deps{})
	_, err = invokeSess(t, unconfigured, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionGetConfig, "", map[string]any{})
	assertSessErrCode(t, err, pluginapi.CodeUnsupported)
}

type fakeTimerStopper struct {
	stopped atomic.Bool
}

func (f *fakeTimerStopper) Stop() bool {
	return f.stopped.CompareAndSwap(false, true)
}

type stubScheduledHost struct {
	mu         sync.Mutex
	busy       map[string]bool
	launchFn   func(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error)
	launches   []string
	changedCnt atomic.Int32
}

func (h *stubScheduledHost) IsSessionBusy(_ context.Context, sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy[sessionID]
}

func (h *stubScheduledHost) LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
	h.mu.Lock()
	h.launches = append(h.launches, task.ID)
	fn := h.launchFn
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, task)
	}
	return "sess-" + task.ID, "agent-default", nil
}

func (h *stubScheduledHost) OnTasksChanged() { h.changedCnt.Add(1) }

func (h *stubScheduledHost) launchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.launches)
}

func TestScheduledTaskStoreLegacyCompatAndAtomicRollback(t *testing.T) {
	dataDir := t.TempDir()
	path := scheduled.StorePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// 写入包含历史格式任务 + 损坏条目的 tasks.json，验证无损兼容并忽略坏条目。
	legacy := `{
  "version": 1,
  "tasks": [
    {
      "id": "sched-daily-1",
      "name": "晨报",
      "prompt": "总结昨日进展",
      "projectId": "proj-a",
      "agentId": "claude-code",
      "kind": "daily",
      "dailyTime": "09:30",
      "enabled": true,
      "createdAt": 1700000000000,
      "updatedAt": 1700000000000,
      "lastRunAt": 1700003600000,
      "lastSessionId": "s-old-1",
      "lastStatus": "failed",
      "lastError": "network timeout",
      "unseenFailure": true
    },
    {"id": "corrupt-bad-time", "name": "Bad", "prompt": "p", "kind": "daily", "dailyTime": "99:99"},
    {"id": "", "name": "NoID", "prompt": "p", "kind": "interval", "intervalMinutes": 5}
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 4, 10, 8, 0, 0, 0, time.Local)
	store, err := scheduled.NewStore(dataDir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("scheduled.NewStore: %v", err)
	}
	list := store.ListTasks()
	if len(list) != 1 {
		t.Fatalf("expected 1 valid legacy task, got %d (%+v)", len(list), list)
	}
	got := list[0]
	if got.ID != "sched-daily-1" || got.AgentID != "claude-code" || got.LastSessionID != "s-old-1" || !got.UnseenFailure || got.NextRunAt <= 0 {
		t.Fatalf("legacy task fields mismatch: %+v", got)
	}

	// 将目标文件替换为非空目录以稳定触发原子写盘失败，验证内存状态严格回滚。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(pluginapi.ScheduledTask{
		Name: "WillFail", Prompt: "ping", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 10, Enabled: true,
	}); err == nil {
		t.Fatal("expected Save to fail when target path is a non-empty directory")
	}
	if len(store.ListTasks()) != 1 {
		t.Fatalf("Save failure must roll back in-memory tasks, got %d", len(store.ListTasks()))
	}
	if err := store.Delete("sched-daily-1"); err == nil {
		t.Fatal("expected Delete to fail when target path is blocked")
	}
	if _, ok := store.Get("sched-daily-1"); !ok {
		t.Fatal("Delete failure must roll back in-memory task")
	}
}

func TestScheduledTaskSchedulerSingleFlightZeroSleepAndPluginIndependent(t *testing.T) {
	var clockMu sync.Mutex
	curTime := time.Date(2026, 4, 10, 9, 0, 0, 0, time.Local)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	var (
		afterMu   sync.Mutex
		catchupFn func()
		stopper   = &fakeTimerStopper{}
	)
	tickCh := make(chan time.Time, 4)
	checkDoneCh := make(chan int, 8)
	host := &stubScheduledHost{busy: map[string]bool{}}

	// 独立宿主调度器：未加载/未冷启动任何插件。
	sched, err := scheduled.NewScheduler(t.TempDir(), host, scheduled.SchedulerOptions{
		Clock:               nowFn,
		StartupCatchupDelay: 5 * time.Second,
		AfterFunc: func(_ time.Duration, fn func()) scheduled.TimerStopper {
			afterMu.Lock()
			catchupFn = fn
			afterMu.Unlock()
			return stopper
		},
		TickCh:      tickCh,
		OnCheckDone: func(n int) { checkDoneCh <- n },
	})
	if err != nil {
		t.Fatalf("scheduled.NewScheduler: %v", err)
	}

	created, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "每 10 分钟巡检", Prompt: "check status", Kind: pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 10, Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	taskID := created.Task.ID

	// 1. 后台循环启动后，推进 35 分钟（跳过 3 个周期），仅在启动补跑时补跑 1 次。
	advance(35 * time.Minute)
	sched.Start(context.Background())
	if !sched.IsRunning() {
		t.Fatal("expected scheduler IsRunning=true")
	}
	afterMu.Lock()
	fn := catchupFn
	afterMu.Unlock()
	if fn == nil {
		t.Fatal("expected startup AfterFunc registered synchronously during Start")
	}
	fn()
	select {
	case n := <-checkDoneCh:
		if n != 1 {
			t.Fatalf("startup catchup should trigger once after missed periods, got %d", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for startup catchup")
	}
	// 立即补发 tick 不得重跑（尚未到下一个 10 分钟周期）。
	tickCh <- nowFn()
	if n := <-checkDoneCh; n != 0 {
		t.Fatalf("same period tick should trigger 0, got %d", n)
	}

	// 2. 会话处于忙碌/等待审批态时，即使到期也必须跳过，不得叠跑。
	advance(11 * time.Minute)
	snap, _ := sched.Get(taskID)
	host.mu.Lock()
	host.busy[snap.LastSessionID] = true
	host.mu.Unlock()
	tickCh <- nowFn()
	if n := <-checkDoneCh; n != 0 {
		t.Fatalf("busy session should skip trigger, got %d", n)
	}
	if _, err := sched.RunNow(context.Background(), taskID); !errors.Is(err, scheduled.ErrTaskAlreadyRunning) {
		t.Fatalf("RunNow on busy session should return scheduled.ErrTaskAlreadyRunning, got %v", err)
	}

	// 3. 并发 RunNow + CheckDue 同 TaskID 严格单飞互斥（用通道精确同步，零 sleep）。
	host.mu.Lock()
	host.busy[snap.LastSessionID] = false
	entered := make(chan struct{})
	release := make(chan struct{})
	var seq atomic.Int32
	host.launchFn = func(_ context.Context, task pluginapi.ScheduledTask) (string, string, error) {
		if seq.Add(1) == 1 {
			close(entered)
			<-release
		}
		return "sess-singleflight", "claude-code", nil
	}
	host.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		_, firstErr = sched.RunNow(context.Background(), taskID)
	}()
	<-entered
	if _, err := sched.RunNow(context.Background(), taskID); !errors.Is(err, scheduled.ErrTaskAlreadyRunning) {
		t.Fatalf("concurrent RunNow must fail with scheduled.ErrTaskAlreadyRunning, got %v", err)
	}
	if got := sched.CheckDue(context.Background()); got != 0 {
		t.Fatalf("concurrent CheckDue must skip in-flight task, got %d", got)
	}
	close(release)
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("first RunNow failed: %v", firstErr)
	}
	if seq.Load() != 1 {
		t.Fatalf("expected exactly 1 launch under single-flight, got %d", seq.Load())
	}

	// 4. 宿主预登记 + 快失败竞态保护，以及删会话时保留 AgentID。
	host.mu.Lock()
	host.launchFn = func(_ context.Context, task pluginapi.ScheduledTask) (string, string, error) {
		if _, err := sched.RecordRunStarted(task.ID, "sess-fastfail", "codex"); err != nil {
			return "", "", err
		}
		if _, _, err := sched.OnTurnFinished("sess-fastfail", true, "provider down"); err != nil {
			return "", "", err
		}
		return "sess-fastfail", "codex", nil
	}
	host.mu.Unlock()

	resTask, err := sched.RunNow(context.Background(), taskID)
	if err != nil {
		t.Fatalf("RunNow fast-fail race: %v", err)
	}
	if resTask.LastStatus != pluginapi.ScheduledTaskStatusFailed || !resTask.UnseenFailure || resTask.AgentID != "codex" {
		t.Fatalf("fast-fail status must not be overwritten to running: %+v", resTask)
	}
	// 快失败结算后重复送达完成通知不得覆盖既有失败状态、时间或错误原因。
	fastFailChangedBefore := host.changedCnt.Load()
	if _, matched, dupErr := sched.OnTurnFinished("sess-fastfail", false, ""); dupErr != nil || matched {
		t.Fatalf("duplicate finish after fast-fail must be ignored: matched=%v err=%v", matched, dupErr)
	}
	if host.changedCnt.Load() != fastFailChangedBefore {
		t.Fatalf("duplicate finish must not emit OnTasksChanged: before=%d after=%d", fastFailChangedBefore, host.changedCnt.Load())
	}
	afterDupFastFail, _ := sched.Get(taskID)
	if afterDupFastFail.LastStatus != pluginapi.ScheduledTaskStatusFailed || afterDupFastFail.LastError != "provider down" ||
		!afterDupFastFail.UnseenFailure || afterDupFastFail.LastRunAt != resTask.LastRunAt {
		t.Fatalf("duplicate finish altered fast-fail record: got=%+v want=%+v", afterDupFastFail, resTask)
	}

	// 同会话 ID 复用且预登记+快失败时，commitRunStarted 仍不得把终态写回 running。
	advance(time.Minute)
	host.mu.Lock()
	host.launchFn = func(_ context.Context, task pluginapi.ScheduledTask) (string, string, error) {
		if _, err := sched.RecordRunStarted(task.ID, "sess-fastfail", "codex"); err != nil {
			return "", "", err
		}
		if _, _, err := sched.OnTurnFinished("sess-fastfail", true, "reused sid fastfail"); err != nil {
			return "", "", err
		}
		return "sess-fastfail", "codex", nil
	}
	host.mu.Unlock()
	reusedRes, err := sched.RunNow(context.Background(), taskID)
	if err != nil {
		t.Fatalf("RunNow reused-session fast-fail: %v", err)
	}
	if reusedRes.LastStatus != pluginapi.ScheduledTaskStatusFailed || reusedRes.LastError != "reused sid fastfail" || !reusedRes.UnseenFailure {
		t.Fatalf("reused-session fast-fail must not be overwritten to running: %+v", reusedRes)
	}

	cleared, err := sched.OnSessionDeleted("sess-fastfail")
	if err != nil || cleared != 1 {
		t.Fatalf("OnSessionDeleted: cleared=%d err=%v", cleared, err)
	}
	afterDel, _ := sched.Get(taskID)
	if afterDel.LastSessionID != "" || afterDel.AgentID != "codex" {
		t.Fatalf("OnSessionDeleted must clear LastSessionID and keep AgentID: %+v", afterDel)
	}

	// 5. 同名任务再触发：上轮迟到结果与本轮重复通知均不得覆盖最近运行结果和未读提醒。
	advance(time.Minute)
	host.mu.Lock()
	host.launchFn = func(_ context.Context, _ pluginapi.ScheduledTask) (string, string, error) {
		return "sess-run-old", "codex", nil
	}
	host.mu.Unlock()
	runOld, err := sched.RunNow(context.Background(), taskID)
	if err != nil || runOld.LastSessionID != "sess-run-old" || runOld.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		t.Fatalf("RunNow old run unexpected: task=%+v err=%v", runOld, err)
	}

	advance(time.Minute)
	host.mu.Lock()
	host.launchFn = func(_ context.Context, _ pluginapi.ScheduledTask) (string, string, error) {
		return "sess-run-new", "codex", nil
	}
	host.mu.Unlock()
	runNew, err := sched.RunNow(context.Background(), taskID)
	if err != nil || runNew.LastSessionID != "sess-run-new" || runNew.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		t.Fatalf("RunNow new run unexpected: task=%+v err=%v", runNew, err)
	}

	changedBeforeLate := host.changedCnt.Load()
	if _, matched, lateErr := sched.OnTurnFinished("sess-run-old", true, "late old failure"); lateErr != nil || matched {
		t.Fatalf("late finish from previous run must be ignored: matched=%v err=%v", matched, lateErr)
	}
	if host.changedCnt.Load() != changedBeforeLate {
		t.Fatalf("late finish must not emit OnTasksChanged: before=%d after=%d", changedBeforeLate, host.changedCnt.Load())
	}
	midNew, _ := sched.Get(taskID)
	if midNew.LastSessionID != "sess-run-new" || midNew.LastStatus != pluginapi.ScheduledTaskStatusRunning || midNew.LastRunAt != runNew.LastRunAt {
		t.Fatalf("late finish corrupted current running task: got=%+v", midNew)
	}

	doneNew, matched, finErr := sched.OnTurnFinished("sess-run-new", false, "")
	if finErr != nil || !matched || doneNew.LastStatus != pluginapi.ScheduledTaskStatusDone || doneNew.UnseenFailure {
		t.Fatalf("current run finish should settle once to done: task=%+v matched=%v err=%v", doneNew, matched, finErr)
	}
	changedBeforeDup := host.changedCnt.Load()
	if _, dupMatched, dupErr := sched.OnTurnFinished("sess-run-new", true, "duplicate late error"); dupErr != nil || dupMatched {
		t.Fatalf("duplicate finish for settled run must be ignored: matched=%v err=%v", dupMatched, dupErr)
	}
	if host.changedCnt.Load() != changedBeforeDup {
		t.Fatalf("duplicate finish must not emit OnTasksChanged: before=%d after=%d", changedBeforeDup, host.changedCnt.Load())
	}
	afterDupNew, _ := sched.Get(taskID)
	if afterDupNew.LastStatus != pluginapi.ScheduledTaskStatusDone || afterDupNew.LastError != "" ||
		afterDupNew.UnseenFailure || afterDupNew.LastRunAt != runNew.LastRunAt {
		t.Fatalf("duplicate finish altered settled run: got=%+v", afterDupNew)
	}

	// 6. 任务运行中被删除后，迟到收尾通知必须安全忽略，不得复活任务或新增未读失败。
	advance(time.Minute)
	host.mu.Lock()
	host.launchFn = func(_ context.Context, _ pluginapi.ScheduledTask) (string, string, error) {
		return "sess-before-delete", "codex", nil
	}
	host.mu.Unlock()
	if _, err := sched.RunNow(context.Background(), taskID); err != nil {
		t.Fatalf("RunNow before delete: %v", err)
	}
	if err := sched.RemoveTask(taskID); err != nil {
		t.Fatalf("RemoveTask: %v", err)
	}
	changedBeforePostDel := host.changedCnt.Load()
	if _, matched, delFinErr := sched.OnTurnFinished("sess-before-delete", true, "after delete"); delFinErr != nil || matched {
		t.Fatalf("finish after task deletion must be ignored: matched=%v err=%v", matched, delFinErr)
	}
	if host.changedCnt.Load() != changedBeforePostDel {
		t.Fatalf("finish after delete must not emit OnTasksChanged: before=%d after=%d", changedBeforePostDel, host.changedCnt.Load())
	}
	if _, exists := sched.Get(taskID); exists || len(sched.UnseenFailures()) != 0 {
		t.Fatalf("finish after delete must not resurrect task or unseen failure: unseen=%d", len(sched.UnseenFailures()))
	}

	// 7. 模拟重启重载磁盘遗留 running 状态：旧进程会话的后续轮次不得误结算，重启后新发起的调度仍可正常单次结算。
	restartDir := t.TempDir()
	restartHost := &stubScheduledHost{busy: map[string]bool{}}
	preRestart, err := scheduled.NewScheduler(restartDir, restartHost, scheduled.SchedulerOptions{Clock: nowFn})
	if err != nil {
		t.Fatalf("scheduled.NewScheduler preRestart: %v", err)
	}
	savedRestart, err := preRestart.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "重启隔离验证", Prompt: "check", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 15, Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("SaveTask restart: %v", err)
	}
	restartHost.mu.Lock()
	restartHost.launchFn = func(_ context.Context, _ pluginapi.ScheduledTask) (string, string, error) {
		return "sess-pre-restart", "codex", nil
	}
	restartHost.mu.Unlock()
	if _, err := preRestart.RunNow(context.Background(), savedRestart.Task.ID); err != nil {
		t.Fatalf("RunNow preRestart: %v", err)
	}
	postRestart, err := scheduled.NewScheduler(restartDir, restartHost, scheduled.SchedulerOptions{Clock: nowFn})
	if err != nil {
		t.Fatalf("scheduled.NewScheduler postRestart: %v", err)
	}
	if _, matched, err := postRestart.OnTurnFinished("sess-pre-restart", true, "manual after restart"); err != nil || matched {
		t.Fatalf("stale running task reloaded from disk must not settle on post-restart turn: matched=%v err=%v", matched, err)
	}
	reloadedSnap, _ := postRestart.Get(savedRestart.Task.ID)
	if reloadedSnap.UnseenFailure || reloadedSnap.LastError != "" || reloadedSnap.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		t.Fatalf("post-restart turn altered stale reloaded task: %+v", reloadedSnap)
	}
	restartHost.mu.Lock()
	restartHost.launchFn = func(_ context.Context, _ pluginapi.ScheduledTask) (string, string, error) {
		return "sess-post-restart", "codex", nil
	}
	restartHost.mu.Unlock()
	if _, err := postRestart.RunNow(context.Background(), savedRestart.Task.ID); err != nil {
		t.Fatalf("RunNow postRestart: %v", err)
	}
	if settled, matched, err := postRestart.OnTurnFinished("sess-post-restart", false, ""); err != nil || !matched || settled.LastStatus != pluginapi.ScheduledTaskStatusDone {
		t.Fatalf("fresh post-restart run should settle once: task=%+v matched=%v err=%v", settled, matched, err)
	}

	sched.Stop()
	if sched.IsRunning() {
		t.Fatal("expected scheduler stopped cleanly")
	}
}

func TestCapWakeupsScheduleFiveTaskActionsAndLegacySessionWakeupCompat(t *testing.T) {
	now := time.Date(2026, 4, 10, 10, 0, 0, 0, time.Local)
	host := &stubScheduledHost{busy: map[string]bool{}}
	sched, err := scheduled.NewScheduler(t.TempDir(), host, scheduled.SchedulerOptions{
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 即使 SessionOps 为 nil，5 个持久化任务动作仍正常工作。
	routerTasksOnly := capimpl.New(capimpl.Config{})
	RegisterAll(routerTasksOnly, Deps{ScheduledOps: sched})
	caller := testWorktreeCollabCaller(scheduled.PluginID)

	// save (create)
	raw, err := invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionSave, "", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "日报", Prompt: "生成日报", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:30", Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("wakeups.schedule save create: %v", err)
	}
	var saveResp pluginapi.ScheduledTaskSaveResponse
	if err := json.Unmarshal(raw, &saveResp); err != nil || saveResp.Task.ID == "" || saveResp.Task.NextRunAt <= 0 {
		t.Fatalf("unexpected save resp: %+v err=%v", saveResp, err)
	}
	tid := saveResp.Task.ID

	// list (scope=="tasks")
	raw, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionList, "", pluginapi.ScheduledTaskListRequest{
		Scope: pluginapi.WakeupScopeTasks,
	})
	if err != nil {
		t.Fatalf("wakeups.schedule list tasks: %v", err)
	}
	var listResp pluginapi.ScheduledTaskListResponse
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Tasks) != 1 || listResp.ServerNowUnixMs != now.UnixMilli() {
		t.Fatalf("unexpected list tasks resp: %+v err=%v", listResp, err)
	}

	// run_now
	raw, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionRunNow, "", pluginapi.ScheduledTaskRunNowRequest{
		TaskID: tid,
	})
	if err != nil {
		t.Fatalf("wakeups.schedule run_now: %v", err)
	}
	var runResp pluginapi.ScheduledTaskRunNowResponse
	if err := json.Unmarshal(raw, &runResp); err != nil || runResp.SessionID == "" || runResp.Task.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		t.Fatalf("unexpected run_now resp: %+v err=%v", runResp, err)
	}

	// 标记失败后测 save(markSeen) 与 save(toggleEnabled) 与 check_due
	_, _, _ = sched.OnTurnFinished(runResp.SessionID, true, "oops")
	raw, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionCheckDue, "", pluginapi.ScheduledTaskCheckDueRequest{})
	if err != nil {
		t.Fatalf("wakeups.schedule check_due: %v", err)
	}
	var dueResp pluginapi.ScheduledTaskCheckDueResponse
	if err := json.Unmarshal(raw, &dueResp); err != nil || dueResp.UnseenFailureCount != 1 {
		t.Fatalf("unexpected check_due resp: %+v err=%v", dueResp, err)
	}
	toggleOff := false
	raw, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionSave, "", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{ID: tid}, MarkSeen: true, ToggleEnabled: &toggleOff,
	})
	saveResp = pluginapi.ScheduledTaskSaveResponse{}
	if err != nil || json.Unmarshal(raw, &saveResp) != nil || saveResp.MarkedCount != 1 || saveResp.Task.Enabled || saveResp.Task.UnseenFailure {
		t.Fatalf("unexpected markSeen+toggle resp: %+v err=%v", saveResp, err)
	}

	// 校验错误码映射
	_, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionSave, "", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{Name: "Bad", Prompt: "p", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "25:00"},
	})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionRemove, "", pluginapi.ScheduledTaskRemoveRequest{
		TaskID: "missing-id",
	})
	assertSessErrCode(t, err, pluginapi.CodeNotFound)

	// remove
	raw, err = invokeSess(t, routerTasksOnly, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionRemove, "", pluginapi.ScheduledTaskRemoveRequest{
		TaskID: tid,
	})
	if err != nil {
		t.Fatalf("wakeups.schedule remove: %v", err)
	}
	var rmResp pluginapi.ScheduledTaskRemoveResponse
	if err := json.Unmarshal(raw, &rmResp); err != nil || !rmResp.OK || rmResp.TaskID != tid {
		t.Fatalf("unexpected remove resp: %+v err=%v", rmResp, err)
	}

	// 2. 会话级 wakeups.schedule（无 scope 的 list / schedule / cancel）100% 保持原语义不回归。
	fakeOps := &fakeSessionOps{}
	routerBoth := capimpl.New(capimpl.Config{})
	RegisterAll(routerBoth, Deps{SessionOps: fakeOps, ScheduledOps: sched})

	raw, err = invokeSess(t, routerBoth, caller, pluginapi.CapWakeupsSchedule, "schedule", "sess-legacy", map[string]any{
		"prompt": "check build", "delaySeconds": 60, "reason": "ci",
	})
	if err != nil {
		t.Fatalf("legacy wakeups.schedule schedule: %v", err)
	}
	var legSched struct {
		OK       bool       `json:"ok"`
		WakeupID string     `json:"wakeupId"`
		Wakeup   WakeupInfo `json:"wakeup"`
	}
	if err := json.Unmarshal(raw, &legSched); err != nil || !legSched.OK || legSched.WakeupID == "" {
		t.Fatalf("unexpected legacy schedule resp: %s err=%v", raw, err)
	}
	raw, err = invokeSess(t, routerBoth, caller, pluginapi.CapWakeupsSchedule, "list", "sess-legacy", map[string]any{})
	if err != nil {
		t.Fatalf("legacy wakeups.schedule list: %v", err)
	}
	var legList struct {
		SessionID string `json:"sessionId"`
		Wakeups   []any  `json:"wakeups"`
	}
	if err := json.Unmarshal(raw, &legList); err != nil || legList.SessionID != "sess-legacy" || len(legList.Wakeups) == 0 {
		t.Fatalf("unexpected legacy list resp: %s err=%v", raw, err)
	}
	if _, err := invokeSess(t, routerBoth, caller, pluginapi.CapWakeupsSchedule, "cancel", "sess-legacy", map[string]any{"wakeupId": legSched.WakeupID}); err != nil {
		t.Fatalf("legacy wakeups.schedule cancel: %v", err)
	}
}

func TestScheduledTaskCheckDueTOCTOUAndEditPreservesProjectID(t *testing.T) {
	var clockMu sync.Mutex
	curTime := time.Date(2026, 4, 10, 9, 0, 0, 0, time.Local)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	dataDir := t.TempDir()
	host := &stubScheduledHost{busy: map[string]bool{}}
	sched, err := scheduled.NewScheduler(dataDir, host, scheduled.SchedulerOptions{Clock: nowFn})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 编辑存量任务：未改 CWD 且未传 ProjectID 时兜底保留原 ProjectID；改动 CWD 后不再沿用旧 ProjectID。
	saved, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "项目巡检", Prompt: "check", ProjectID: "proj-keep", CWD: "/repo/alpha",
			Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 10, Enabled: true,
		},
	})
	if err != nil || saved.Task.ProjectID != "proj-keep" {
		t.Fatalf("create task with projectId failed: %+v err=%v", saved, err)
	}
	editedSameCWD, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID: saved.Task.ID, Name: "项目巡检-改名", Prompt: "check v2", ProjectID: "", CWD: "/repo/alpha",
			Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 15, Enabled: true,
		},
	})
	if err != nil || editedSameCWD.Task.ProjectID != "proj-keep" {
		t.Fatalf("editing task with unchanged CWD must preserve ProjectID, got %+v err=%v", editedSameCWD.Task, err)
	}
	// 重载磁盘确认 ProjectID 已真实持久化。
	reloaded, err := scheduled.NewStore(dataDir, nowFn)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reloaded.Get(saved.Task.ID); !ok || got.ProjectID != "proj-keep" {
		t.Fatalf("reloaded task must preserve ProjectID, got %+v ok=%v", got, ok)
	}
	editedNewCWD, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID: saved.Task.ID, Name: "项目巡检-换目录", Prompt: "check v3", ProjectID: "", CWD: "/repo/beta",
			Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 15, Enabled: true,
		},
	})
	if err != nil || editedNewCWD.Task.ProjectID != "" {
		t.Fatalf("editing task with new CWD and empty ProjectID should clear stale ProjectID, got %+v err=%v", editedNewCWD.Task, err)
	}
	if err := sched.RemoveTask(saved.Task.ID); err != nil {
		t.Fatal(err)
	}

	// 2. TOCTOU 回归：CheckDue 已拍齐 [gate, fastFail, fastDone, midDisabled] 四个到期任务快照后：
	//    在 gate 执行期间，并发抢先对 fastFail 执行 RunNow（失败且 LastSessionID==""）、
	//    对 fastDone 执行 RunNow（立即 OnTurnFinished 结束且 IsSessionBusy==false）、
	//    并将 midDisabled 停用；CheckDue 继续扫描剩余三项时全部必须跳过（零双跑、不误触发停用任务）。
	makeTask := func(id, name string) string {
		res, sErr := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				ID: id, Name: name, Prompt: "run " + name,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 5, Enabled: true,
			},
		})
		if sErr != nil {
			t.Fatalf("create %s: %v", id, sErr)
		}
		advance(time.Second)
		return res.Task.ID
	}
	idGate := makeTask("t-1-gate", "Gate")
	idFastFail := makeTask("t-2-fastfail", "FastFail")
	idFastDone := makeTask("t-3-fastdone", "FastDone")
	idDisabled := makeTask("t-4-disabled", "DisabledMidScan")

	advance(10 * time.Minute)
	var countsMu sync.Mutex
	launchCounts := map[string]int{}
	host.mu.Lock()
	host.launchFn = func(ctx context.Context, task pluginapi.ScheduledTask) (string, string, error) {
		countsMu.Lock()
		launchCounts[task.ID]++
		countsMu.Unlock()
		switch task.ID {
		case idGate:
			// 并发执行 RunNow(fastFail) 与 RunNow(fastDone)，并中途停用 midDisabled。
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, _ = sched.RunNow(ctx, idFastFail)
			}()
			go func() {
				defer wg.Done()
				if _, rErr := sched.RunNow(ctx, idFastDone); rErr != nil {
					t.Errorf("RunNow(fastDone) failed: %v", rErr)
				}
			}()
			wg.Wait()
			off := false
			if _, sErr := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
				Task: pluginapi.ScheduledTask{ID: idDisabled}, ToggleEnabled: &off,
			}); sErr != nil {
				t.Errorf("disable midDisabled failed: %v", sErr)
			}
			return "sess-gate", "agent-1", nil
		case idFastFail:
			return "", "", errors.New("immediate provider failure")
		case idFastDone:
			if _, recErr := sched.RecordRunStarted(task.ID, "sess-fastdone", "agent-1"); recErr != nil {
				return "", "", recErr
			}
			if _, _, finErr := sched.OnTurnFinished("sess-fastdone", false, ""); finErr != nil {
				return "", "", finErr
			}
			return "sess-fastdone", "agent-1", nil
		default:
			return "sess-" + task.ID, "agent-1", nil
		}
	}
	host.mu.Unlock()

	triggered := sched.CheckDue(context.Background())
	if triggered != 1 {
		t.Fatalf("CheckDue should count only gate (1), got %d (counts=%v)", triggered, launchCounts)
	}
	countsMu.Lock()
	defer countsMu.Unlock()
	if launchCounts[idGate] != 1 || launchCounts[idFastFail] != 1 || launchCounts[idFastDone] != 1 || launchCounts[idDisabled] != 0 {
		t.Fatalf("TOCTOU violation: expected gate=1 fastFail=1 fastDone=1 disabled=0, got %v", launchCounts)
	}
}

func TestWorktreeMustFixStatusHooksStartupCleanDirtyPayloadAndScheduledEnvSessionStatus(t *testing.T) {
	ctx := context.Background()
	repo := initTestGitRepo(t)
	dataDir := t.TempDir()
	coord := wt.NewCoordinator(dataDir)

	ops := NewCoordinatorWorktreeOps(coord, CoordinatorWorktreeHooks{
		IsSessionRunning:  func(_ context.Context, sid string) bool { return sid == "s-active" },
		IsSessionArchived: func(_ context.Context, sid string) bool { return sid == "s-active" },
		ProjectNames:      func(_ context.Context) map[string]string { return map[string]string{"proj-custom": "Plume Core"} },
		ActiveSessionIDs:  func(_ context.Context) map[string]bool { return map[string]bool{"s-active": true} },
	})
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{WorktreeOps: ops})
	caller := testWorktreeCollabCaller("plume.worktree")

	sel := true
	wsAct, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "s-active", ProjectID: "proj-custom", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !wsAct.Created {
		t.Fatalf("PrepareTurnWorkspace s-active: %+v err=%v", wsAct, err)
	}
	wsOrphan, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "s-orphan", ProjectID: "proj-custom", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !wsOrphan.Created {
		t.Fatalf("PrepareTurnWorkspace s-orphan: %+v err=%v", wsOrphan, err)
	}

	// 1. Status 回填 Running/Archived，List 回填自定义 ProjectName。
	raw, err := invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionStatus, "s-active", pluginapi.WorktreeStatusRequest{})
	if err != nil {
		t.Fatalf("status s-active: %v", err)
	}
	var stResp pluginapi.WorktreeStatusResponse
	if err := json.Unmarshal(raw, &stResp); err != nil || !stResp.Running || !stResp.Archived {
		t.Fatalf("expected Running=true Archived=true, got %+v err=%v", stResp, err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionList, "", pluginapi.WorktreeListRequest{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var listResp pluginapi.WorktreeListResponse
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Items) < 2 {
		t.Fatalf("unexpected list resp: %+v err=%v", listResp, err)
	}
	foundName := false
	for _, it := range listResp.Items {
		if it.SessionID == "s-active" && it.ProjectName == "Plume Core" {
			foundName = true
		}
	}
	if !foundName {
		t.Fatalf("expected ProjectName=Plume Core in list items, got %+v", listResp.Items)
	}

	// 2. 脏工作树 Sync 返回结构化 UncommittedCount=2；Merge 返回带精确文件数的错误。
	if err := os.WriteFile(filepath.Join(wsOrphan.CWD, "d1.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsOrphan.CWD, "d2.txt"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionSync, "s-orphan", pluginapi.WorktreeSyncRequest{})
	if err != nil {
		t.Fatalf("dirty sync should return structured response, got err=%v", err)
	}
	var syncResp pluginapi.WorktreeSyncResponse
	if err := json.Unmarshal(raw, &syncResp); err != nil || syncResp.UncommittedCount != 2 {
		t.Fatalf("expected structured UncommittedCount=2, got %+v err=%v", syncResp, err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapWorktree, pluginapi.WorktreeActionMerge, "s-orphan", pluginapi.WorktreeMergeRequest{}); err == nil || !strings.Contains(err.Error(), "(2 uncommitted files)") {
		t.Fatalf("dirty merge error should include exact uncommitted count, got %v", err)
	}

	// 3. 启动维护：传入真实 session.Store（仅含 s-kept），验证清理干净孤儿 s-dead-clean 且保留现存会话。
	sessStore, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	t.Cleanup(func() { _ = sessStore.Close() })
	keptSess, err := sessStore.Create(ctx)
	if err != nil {
		t.Fatalf("Create kept session: %v", err)
	}
	wsKept, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: keptSess.ID, ProjectID: "proj-custom", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !wsKept.Created {
		t.Fatalf("PrepareTurnWorkspace kept: %+v err=%v", wsKept, err)
	}
	wsCleanOrphan, err := coord.PrepareTurnWorkspace(ctx, wt.TurnWorkspaceRequest{
		SessionID: "s-dead-clean", ProjectID: "proj-custom", ProjectRoot: repo,
		FallbackCWD: repo, IsNewSession: true, WorktreeSelected: &sel,
	})
	if err != nil || !wsCleanOrphan.Created {
		t.Fatalf("PrepareTurnWorkspace s-dead-clean: %+v err=%v", wsCleanOrphan, err)
	}
	if _, err := StartupMaintainWorktrees(ctx, coord, sessStore); err != nil {
		t.Fatalf("StartupMaintainWorktrees: %v", err)
	}
	if _, ok := LookupWorktreeRecord(coord, "s-dead-clean"); ok {
		t.Fatal("StartupMaintainWorktrees should prune clean orphan session s-dead-clean")
	}
	if _, ok := LookupWorktreeRecord(coord, keptSess.ID); !ok {
		t.Fatalf("StartupMaintainWorktrees must keep existing session %s", keptSess.ID)
	}

	// 4. 定时任务：新建空环境任务捕获当前会话环境，且 List 透传宿主精确 SessionStatuses。
	captureCalls := 0
	now := time.Date(2026, 6, 10, 9, 0, 0, 0, time.Local)
	host := &stubScheduledHost{busy: map[string]bool{}}
	sched, err := scheduled.NewScheduler(t.TempDir(), host, scheduled.SchedulerOptions{
		Clock: func() time.Time { return now },
		CaptureNewTaskEnv: func() (string, string, string) {
			captureCalls++
			return "proj-live", "/workspace/live-repo", "claude-code"
		},
		InspectTaskSessions: func(_ context.Context, ids []string) map[string]pluginapi.ScheduledTaskSessionStatus {
			out := make(map[string]pluginapi.ScheduledTaskSessionStatus, len(ids))
			for _, id := range ids {
				out[id] = pluginapi.ScheduledTaskSessionStatus{Exists: true, Running: true, WaitingApproval: true}
			}
			return out
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	schedRouter := capimpl.New(capimpl.Config{})
	RegisterAll(schedRouter, Deps{ScheduledOps: sched})
	schedCaller := testWorktreeCollabCaller(scheduled.PluginID)

	created, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "新任务", Prompt: "check", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		},
	})
	if err != nil {
		t.Fatalf("SaveTask create: %v", err)
	}
	if created.Task.ProjectID != "proj-live" || created.Task.CWD != "/workspace/live-repo" || created.Task.AgentID != "claude-code" || captureCalls != 1 {
		t.Fatalf("new empty-env task should capture active session env once, got task=%+v calls=%d", created.Task, captureCalls)
	}
	// 编辑已有任务或显式指定 CWD 时不再调用 CaptureNewTaskEnv。
	if _, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID: created.Task.ID, Name: "改名", Prompt: "check", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		},
	}); err != nil {
		t.Fatalf("SaveTask edit: %v", err)
	}
	if _, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name: "显式目录", Prompt: "check", CWD: "/custom/dir", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		},
	}); err != nil {
		t.Fatalf("SaveTask explicit CWD: %v", err)
	}
	if captureCalls != 1 {
		t.Fatalf("CaptureNewTaskEnv should only run for new tasks with empty env, calls=%d", captureCalls)
	}

	if _, err := sched.RecordRunStarted(created.Task.ID, "sess-beyond-200", "claude-code"); err != nil {
		t.Fatalf("RecordRunStarted: %v", err)
	}
	raw, err = invokeSess(t, schedRouter, schedCaller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionList, "", pluginapi.ScheduledTaskListRequest{
		Scope: pluginapi.WakeupScopeTasks,
	})
	if err != nil {
		t.Fatalf("wakeups.schedule list: %v", err)
	}
	var schedList pluginapi.ScheduledTaskListResponse
	if err := json.Unmarshal(raw, &schedList); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	st := schedList.SessionStatuses["sess-beyond-200"]
	if !st.Exists || !st.Running || !st.WaitingApproval {
		t.Fatalf("expected host-projected SessionStatuses for sess-beyond-200, got %+v", schedList.SessionStatuses)
	}
}
