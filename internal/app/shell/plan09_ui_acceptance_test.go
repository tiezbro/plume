// plan09_ui_acceptance_test.go 在无头 ui.NewTester + 虚拟时钟中端到端验证 Plan 09 全部验收标准：
//  1. 临时真实 Git 仓库：开启工作树首轮自动建树并按新工作树 .plume/config.json 重算收紧权限、归档收回/取消归档恢复、
//     脏树删会话警告（含停用 plume.worktree 后仍生效）、停用插件后既有工作树会话继续正常聊天与 Git 面板 Diff 评论直连投递；
//  2. 在 plume.scheduled 未冷启动前提下，虚拟时钟驱动宿主 ScheduledTaskScheduler 准时触发到期任务、同 TaskID 并发单飞零叠跑，
//     以及定时任务失败在宿主活动栏通知中心产生未读条目并支持点击消红；
//  3. 窗口与面板连续缩放期间零 Git 进程调用与零磁盘重新探测；
//  4. 1,000 个工作树与 1,000 个定时任务无头连续滚动基准，记录 P50/P95/P99 并断言 P95 ≤ 8.33ms；
//
// 全程零 time.Sleep，逐项断言 Untracked / OwnedWrites / StaticEffects 诊断为空。
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattools "plume/internal/app/chat/tools"
	deskoverlays "plume/internal/app/desktop/overlays"
	"plume/internal/app/shell/pluginops/collab"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

type plan09ToolCallModel struct {
	calls atomic.Int32
}

func (m *plan09ToolCallModel) Stream(_ context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	const text = "plain-ok"
	if onText != nil {
		onText(text)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: text}},
		StopReason: llm.StopDone,
		Timestamp:  time.Now().UnixMilli(),
	}, nil
}

func (m *plan09ToolCallModel) StreamWithOptions(_ context.Context, _ []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	if m.calls.Add(1) == 1 {
		rawArgs := json.RawMessage(`{"path":"perm_probe.txt","content":"check tightened permission"}`)
		return llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type:  "tool_use",
				ID:    "tc-plan09-perm-1",
				Name:  "write",
				Input: rawArgs,
			}},
			StopReason: llm.StopToolUse,
			Timestamp:  time.Now().UnixMilli(),
		}, nil
	}
	const reply = "worktree-turn-completed"
	if cb.OnText != nil {
		cb.OnText(reply)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: reply}},
		StopReason: llm.StopDone,
		Timestamp:  time.Now().UnixMilli(),
	}, nil
}

type noopTimerStopper struct{}

func (noopTimerStopper) Stop() bool { return true }

func initPlan09GitRepoWithConfig(t *testing.T, permMode string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "plan09-repo")
	if err := os.MkdirAll(filepath.Join(dir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Plan09 Test",
			"GIT_AUTHOR_EMAIL=plan09@plume.local",
			"GIT_COMMITTER_NAME=Plan09 Test",
			"GIT_COMMITTER_EMAIL=plan09@plume.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("plan09\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".plume", "config.json"), []byte(`{"permissionMode":"`+permMode+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md", ".plume/config.json")
	runGit("commit", "-m", "initial commit with plume config")
	return dir
}

func setupPlan09Harness(t *testing.T, configure func(a *app) error) (*harness, *pluginruntime.Runtime) {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"
	autoTitle := false
	h.app.Prefs.AutoTitle = &autoTitle

	if configure != nil {
		if err := configure(h.app); err != nil {
			t.Fatalf("configure plan09 harness 失败: %v", err)
		}
	}

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins 失败: %v", err)
	}
	unregV2, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 失败: %v", err)
	}
	t.Cleanup(unregV2)

	h.tester.SetLocale("zh-Hans")
	h.tester.Resize(1360, 860)
	h.settle()
	return h, pluginRT
}

func TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled(t *testing.T) {
	repo := initPlan09GitRepoWithConfig(t, "ask")
	h, _ := setupPlan09Harness(t, nil)

	// 全局权限设为 auto，但仓库 .plume/config.json 收紧为 ask，用于验证新工作树首轮权限重算生效。
	h.app.Prefs.PermissionMode = string(agent.PermissionAuto)
	proj := project.Project{ID: "proj-p09", Name: "Plan09Repo", Path: repo}
	h.app.Projects = []project.Project{proj}
	h.app.Prefs.SelectedProjectID = proj.ID

	toolModel := &plan09ToolCallModel{}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return toolModel }

	// 1. 开启项目工作树勾选并发送首条消息：自动建树 + 重算权限拦截写操作生成审批单。
	h.app.worktreeCoord.SetPickForProject(proj.ID, true)
	h.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
	h.settle()

	h.sendByEnter("首轮工作树权限重算验证")
	h.applyUntil("新工作树 .plume/config.json 收紧权限触发审批拦截", func() bool {
		return len(h.app.AgentRuntime.Approvals) > 0
	})
	sid := h.app.CurrentID
	if sid == "" {
		t.Fatal("首轮发送后 CurrentID 不得为空")
	}
	if !h.app.worktreeCoord.HasActiveWorktree(sid) {
		t.Fatalf("首轮勾选工作树后会话 %q 应具备活跃工作树", sid)
	}
	if h.app.worktreeCoord.PickForProject(proj.ID) {
		t.Fatal("首轮建树后项目勾选态应自动复位为 false")
	}
	snap, ok := h.app.worktreeCoord.SnapshotOf(sid)
	if !ok || snap.Record.CWD == "" || snap.Record.CWD == repo {
		t.Fatalf("工作树目录应与主仓隔离：snap=%+v repo=%q", snap, repo)
	}
	wtCWD := snap.Record.CWD
	if persisted, err := h.store.Get(context.Background(), sid); err != nil || persisted.CWD != wtCWD {
		t.Fatalf("持久化会话 CWD 应已更新为工作树目录 %q，实际=%+v err=%v", wtCWD, persisted, err)
	}
	// 拒绝该审批单并等待首轮自然完成。
	reqID := h.app.AgentRuntime.Approvals[0].Req.ID
	chattools.ResolveApproval(&h.app.App, reqID, agent.DecisionDeny)
	h.applyUntil("首轮在拒批后收尾完成", func() bool {
		v := h.app.Views[sid]
		return v != nil && v.Cancel == nil
	})
	h.settle()

	// 2. 在工作树提交 1 个干净改动后归档：干净工作树目录自动收回且保留分支；取消归档后自动原处检出恢复。
	if err := os.WriteFile(filepath.Join(wtCWD, "feature.txt"), []byte("committed work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runWtGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = wtCWD
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Plan09 Test",
			"GIT_AUTHOR_EMAIL=plan09@plume.local",
			"GIT_COMMITTER_NAME=Plan09 Test",
			"GIT_COMMITTER_EMAIL=plan09@plume.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败: %v\n%s", args, err, out)
		}
	}
	runWtGit("add", "feature.txt")
	runWtGit("commit", "-m", "worktree feature commit")

	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sid, true)
	h.applyUntil("归档后干净工作树自动收回", func() bool {
		s, exists := h.app.worktreeCoord.SnapshotOf(sid)
		return exists && s.Detached
	})
	if _, statErr := os.Stat(wtCWD); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("归档收回后工作树目录应已移除，statErr=%v", statErr)
	}

	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sid, false)
	h.applyUntil("取消归档后工作树目录自动原处恢复", func() bool {
		s, exists := h.app.worktreeCoord.SnapshotOf(sid)
		_, statErr := os.Stat(filepath.Join(wtCWD, "feature.txt"))
		return exists && !s.Detached && statErr == nil
	})
	h.settle()

	// 3. 在工作树写入未提交脏文件：启用态与热停用 plume.worktree 后均必须触发删会话脏树风险告警。
	if err := os.WriteFile(filepath.Join(wtCWD, "dirty_plan09.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum, found := h.app.FindSession(sid)
	if !found {
		t.Fatalf("会话列表缺少 %q", sid)
	}
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, sum)
	h.applyUntil("启用态删会话确认框后台探测完成", func() bool {
		return h.app.SessionList.ConfirmDelete != nil && !h.app.SessionList.ConfirmDelete.Probing
	})
	if h.app.SessionList.ConfirmDelete == nil || !h.app.SessionList.ConfirmDelete.HasWorktree ||
		!slices.Contains(h.app.SessionList.ConfirmDelete.WorktreeUncommitted, "dirty_plan09.txt") {
		t.Fatalf("启用态删会话确认框应包含脏工作树文件告警，实际=%+v", h.app.SessionList.ConfirmDelete)
	}
	h.app.SessionList.ConfirmDelete = nil

	// 热停用 plume.worktree：验证删会话告警仍由宿主 Coordinator 兜底触发，且既有工作树会话可继续正常聊天。
	if err := h.app.actions.SetPluginEnabled(vcsworktree.PluginID, false); err != nil {
		t.Fatalf("停用 plume.worktree 失败: %v", err)
	}
	h.settle()

	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, sum)
	h.applyUntil("停用态删会话确认框后台探测完成", func() bool {
		return h.app.SessionList.ConfirmDelete != nil && !h.app.SessionList.ConfirmDelete.Probing
	})
	if h.app.SessionList.ConfirmDelete == nil || !h.app.SessionList.ConfirmDelete.HasWorktree ||
		!slices.Contains(h.app.SessionList.ConfirmDelete.WorktreeUncommitted, "dirty_plan09.txt") {
		t.Fatalf("停用 plume.worktree 后删会话确认框仍应告警脏文件，实际=%+v", h.app.SessionList.ConfirmDelete)
	}
	h.settle()
	if !h.tester.HasText("dirty_plan09.txt") {
		t.Fatalf("删除确认弹窗 UI 应渲染未提交文件名 dirty_plan09.txt，texts=%q", h.tester.Texts())
	}
	h.app.SessionList.ConfirmDelete = nil
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	// 停用 plume.worktree 后，既有工作树会话继续正常聊天且保持在工作树目录。
	h.app.sessions.OpenSession(sid)
	h.settle()
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return &captureReplyModel{} }
	h.sendByEnter("停用工作树插件后继续对话")
	h.applyUntil("停用插件后既有工作树会话续聊完成", func() bool {
		v := h.app.Views[sid]
		return v != nil && v.Cancel == nil && len(v.Messages) >= 4
	})
	if gotCWD := h.app.SessionCWD(sid); gotCWD != wtCWD {
		t.Fatalf("停用插件后既有会话 CWD 应继续保持工作树目录 %q，实际=%q", wtCWD, gotCWD)
	}

	// 4. 停用 plume.worktree 后，Git 面板 Diff 评论仍经宿主直连送达（空框直发一次 + 弹出窗切主窗 + 已有草稿仅追加不投递）。
	var focusedMain bool
	h.app.Host.FocusMainWindow = func() { focusedMain = true }
	diffModel := &captureReplyModel{notify: func() { h.app.RT.Dispatch(func() {}) }}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return diffModel }
	beforeRecords, err := h.store.Messages(context.Background(), sid)
	if err != nil {
		t.Fatalf("读取发送 Diff 评论前会话记录失败: %v", err)
	}
	h.app.Composer.Input = ""
	h.app.panels.git.SendDiffCommentsToAgent(sid, "(1) `a.go:10`\n检查边界\n(2) `b.go:20`\n补齐错误", true)
	h.applyUntil("停用 plume.worktree 后 Diff 评论空框直发完成", func() bool {
		v := h.app.Views[sid]
		return len(diffModel.promptsCopy()) == 1 && v != nil && v.Cancel == nil
	})
	h.app.RT.FlushDB()
	h.settle()
	promptsAfterSend := diffModel.promptsCopy()
	if !focusedMain || len(promptsAfterSend) != 1 || !strings.Contains(promptsAfterSend[0], "检查边界") {
		t.Fatalf("停用 plume.worktree 后 Diff 评论空框直发与切主窗失败: focused=%v prompts=%v", focusedMain, promptsAfterSend)
	}
	afterSendRecords, err := h.store.Messages(context.Background(), sid)
	if err != nil {
		t.Fatalf("读取发送 Diff 评论后会话记录失败: %v", err)
	}
	if len(afterSendRecords) != len(beforeRecords)+2 || !strings.Contains(afterSendRecords[len(beforeRecords)].Text(), "检查边界") {
		t.Fatalf("空框发 Diff 评论应仅投递一次并落库一条用户消息与回复：before=%d after=%d", len(beforeRecords), len(afterSendRecords))
	}

	focusedMain = false
	h.app.Composer.Input = "已有草稿"
	h.app.panels.git.SendDiffCommentsToAgent(sid, "(1) `c.go:5`\n追加一条建议", false)
	h.app.RT.FlushDB()
	h.settle()
	if focusedMain {
		t.Fatal("主窗内发起 Diff 评论不应触发弹出窗切焦")
	}
	if !strings.Contains(h.app.Composer.Input, "已有草稿") || !strings.Contains(h.app.Composer.Input, "追加一条建议") {
		t.Fatalf("已有草稿时 Diff 评论应追加到草稿而非覆盖，got=%q", h.app.Composer.Input)
	}
	if gotPrompts := diffModel.promptsCopy(); len(gotPrompts) != 1 {
		t.Fatalf("已有草稿时 Diff 评论只能追加不得再次投递，got prompts=%v", gotPrompts)
	}
	afterAppendRecords, err := h.store.Messages(context.Background(), sid)
	if err != nil {
		t.Fatalf("读取追加草稿后会话记录失败: %v", err)
	}
	if len(afterAppendRecords) != len(afterSendRecords) {
		t.Fatalf("已有草稿追加后不得写入新会话记录：want=%d got=%d", len(afterSendRecords), len(afterAppendRecords))
	}
	assertTesterDiagnosticsClean(t, h.tester)
}

func TestPlan09ScheduledColdStartGuardVirtualClockSingleFlightAndNotifications(t *testing.T) {
	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowUnixNano atomic.Int64
	nowUnixNano.Store(baseTime.UnixNano())
	clock := func() time.Time { return time.Unix(0, nowUnixNano.Load()).UTC() }

	tickCh := make(chan time.Time, 8)
	checkDoneCh := make(chan int, 8)

	var startTurnOverride collab.StartTurnFunc
	h, pluginRT := setupPlan09Harness(t, func(a *app) error {
		return a.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{
			Clock:               clock,
			StartupCatchupDelay: -1,
			AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopTimerStopper{} },
			TickCh:              tickCh,
			OnCheckDone:         func(n int) { checkDoneCh <- n },
		}, func(view *state.SessionView, text string, imgs []llm.Content, isContinue bool, mdl state.ComposerModel, files ...llm.FileAttachment) bool {
			if startTurnOverride != nil {
				return startTurnOverride(view, text, imgs, isContinue, mdl, files...)
			}
			return a.turns.StartTurn(view, text, imgs, isContinue, mdl, files...)
		})
	})
	m := locales.In("zh-Hans")

	// 1. 明确断言 plume.scheduled 未冷启动（Phase == "stopped"，InstanceGen == 0），宿主调度器已独立运行。
	assertScheduledNotColdStarted := func(stage string) {
		t.Helper()
		snap := pluginRT.CatalogSnapshot()
		idx := slices.IndexFunc(snap, func(e pluginruntime.PluginEntry) bool { return e.ID == scheduledplugin.PluginID })
		if idx < 0 || snap[idx].Status != "enabled" {
			t.Fatalf("%s: plume.scheduled 应为已启用目录项，idx=%d snap=%+v", stage, idx, snap)
		}
		entry := snap[idx]
		if entry.Phase != "stopped" || pluginRT.InstanceGen(scheduledplugin.PluginID) != 0 {
			t.Fatalf("%s: plume.scheduled 绝不应冷启动，phase=%q gen=%d", stage, entry.Phase, pluginRT.InstanceGen(scheduledplugin.PluginID))
		}
	}
	assertScheduledNotColdStarted("启动完成")
	if !h.app.collab.Scheduled().Scheduler().IsRunning() {
		t.Fatal("宿主 ScheduledTaskScheduler 应在 plume.scheduled 未冷启动时正常运行")
	}

	// 消耗启动即刻触发的首次空检查（StartupCatchupDelay < 0）。
	select {
	case <-checkDoneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待调度器启动补跑检查超时")
	}

	// 2. 注入定时任务并推进虚拟时钟：在插件保持未冷启动前提下准时触发到期任务。
	var turnMu sync.Mutex
	var launchedSIDs []string
	var keepRunningOnStart atomic.Bool
	startTurnOverride = func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		if keepRunningOnStart.Load() && view != nil {
			view.Cancel = func() {}
		}
		turnMu.Lock()
		launchedSIDs = append(launchedSIDs, view.Id)
		turnMu.Unlock()
		return true
	}

	saveRes, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:            "虚拟时钟巡检",
			Prompt:          "执行定时健康检查",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 10,
			LastRunAt:       baseTime.Add(-2 * time.Minute).UnixMilli(),
		},
	})
	if err != nil || saveRes.Task.ID == "" {
		t.Fatalf("保存定时任务失败: res=%+v err=%v", saveRes, err)
	}
	taskID := saveRes.Task.ID

	// 未到期时不触发。
	tickCh <- clock()
	select {
	case n := <-checkDoneCh:
		if n != 0 {
			t.Fatalf("未到期任务不应触发，triggered=%d", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待未到期检查超时")
	}

	// 推进虚拟时钟 +12 分钟超过间隔，发送 tick 触发到期执行。
	nowUnixNano.Store(baseTime.Add(12 * time.Minute).UnixNano())
	tickCh <- clock()
	var triggered int
	h.applyUntil("虚拟时钟到期任务准时拉起顶层会话", func() bool {
		select {
		case triggered = <-checkDoneCh:
			return true
		default:
			return false
		}
	})
	if triggered != 1 {
		t.Fatalf("虚拟时钟推进后应精准触发 1 次，实际=%d", triggered)
	}
	turnMu.Lock()
	firstSID := ""
	if len(launchedSIDs) == 1 {
		firstSID = launchedSIDs[0]
	}
	turnMu.Unlock()
	if firstSID == "" {
		t.Fatalf("应拉起恰好 1 个定时任务会话，实际=%v", launchedSIDs)
	}
	cause, hasCause := h.app.RT.Collab.Causes().Current(firstSID)
	if !hasCause || cause.By != delivery.CauseRuntime || cause.PluginID != capext.ScheduledPluginID {
		t.Fatalf("定时任务会话应标记 CauseRuntime，got has=%v cause=%+v", hasCause, cause)
	}
	assertScheduledNotColdStarted("虚拟时钟触发后")

	// 3. 同 TaskID 并发 RunNow + CheckDue 单飞互斥：零叠跑。
	nowUnixNano.Store(baseTime.Add(30 * time.Minute).UnixNano())
	turnMu.Lock()
	launchedSIDs = nil
	turnMu.Unlock()
	keepRunningOnStart.Store(true)

	const contenders = 6
	var wg sync.WaitGroup
	var runNowOK, runNowBusy atomic.Int32
	var checkDueTriggered atomic.Int32
	startBarrier := make(chan struct{})
	for i := range contenders {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startBarrier
			if idx%2 == 0 {
				_, runErr := h.app.collab.Scheduled().Scheduler().RunNow(context.Background(), taskID)
				if runErr == nil {
					runNowOK.Add(1)
				} else if errors.Is(runErr, capext.ErrScheduledTaskAlreadyRunning) {
					runNowBusy.Add(1)
				}
			} else {
				n := h.app.collab.Scheduled().Scheduler().CheckDue(context.Background())
				checkDueTriggered.Add(int32(n))
			}
		}(i)
	}
	close(startBarrier)
	doneConc := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneConc)
	}()
	h.applyUntil("并发单飞竞争全部结束", func() bool {
		select {
		case <-doneConc:
			return true
		default:
			return false
		}
	})
	turnMu.Lock()
	concurrentLaunches := len(launchedSIDs)
	latestSID := ""
	if concurrentLaunches > 0 {
		latestSID = launchedSIDs[0]
	}
	turnMu.Unlock()
	if concurrentLaunches != 1 || runNowOK.Load()+checkDueTriggered.Load() != 1 {
		t.Fatalf("同 TaskID 并发 RunNow/CheckDue 必须严格单飞零叠跑：launches=%d runNowOK=%d checkDue=%d busy=%d",
			concurrentLaunches, runNowOK.Load(), checkDueTriggered.Load(), runNowBusy.Load())
	}
	assertScheduledNotColdStarted("并发单飞竞争后")

	// 4. 模拟失败：在 plume.scheduled 仍未冷启动前提下，宿主活动栏通知中心产生未读条目且支持点击跳转与消红。
	if v := h.app.Views[latestSID]; v != nil {
		v.Cancel = nil
		v.Messages = append(v.Messages, &state.ChatMessage{Mine: false, Failed: "scheduled backend failure"})
	}
	h.app.publishTurnFinished(latestSID, "failed")
	h.settle()
	assertScheduledNotColdStarted("任务失败写入未看告警后")

	if unread := deskoverlays.UnreadNotificationCount(&h.app.App, &h.app.desktop.overlays); unread < 1 {
		t.Fatalf("未冷启动插件时活动栏通知中心仍应计入失败未读数，实际=%d", unread)
	}
	h.app.MainWindow().NotifyOpen = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !h.tester.HasText("虚拟时钟巡检") || !h.tester.HasText(m.NotifyStatusFailed()) {
		t.Fatalf("通知中心应展示定时任务名称与失败状态，texts=%q", h.tester.Texts())
	}
	items := h.app.desktop.overlays.NotificationItems(m)
	if len(items) == 0 || items[0].OnClick == nil {
		t.Fatalf("通知中心应提供可点击的定时任务失败条目，items=%+v", items)
	}
	items[0].OnClick()
	h.settle()
	if len(h.app.collab.Scheduled().Scheduler().UnseenFailures()) != 0 {
		t.Fatalf("点击通知条目后应标记已看，剩余未看=%d", len(h.app.collab.Scheduled().Scheduler().UnseenFailures()))
	}
	if h.app.CurrentID != latestSID {
		t.Fatalf("点击通知条目应跳转至失败任务会话 %q，实际=%q", latestSID, h.app.CurrentID)
	}
	assertScheduledNotColdStarted("点击通知消红后")
	assertTesterDiagnosticsClean(t, h.tester)
}

func TestPlan09ResizeZeroGitTraversalAndZeroDiskIO(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary unavailable")
	}
	repo := initPlan09GitRepoWithConfig(t, "ask")
	h, _ := setupPlan09Harness(t, nil)

	proj := project.Project{ID: "proj-resize", Name: "ResizeRepo", Path: repo}
	h.app.Projects = []project.Project{proj}
	h.app.Prefs.SelectedProjectID = proj.ID

	// 创建真实工作树并预热探针快照。
	activeSID := "wt-resize-active-1"
	h.app.worktreeCoord.SetPickForProject(proj.ID, true)
	wsRes, err := h.app.worktreeCoord.PrepareTurnWorkspace(t.Context(), wt.TurnWorkspaceRequest{
		SessionID: activeSID, ProjectID: proj.ID, ProjectRoot: repo, FallbackCWD: repo, IsNewSession: true,
	})
	if err != nil || !wsRes.Created {
		t.Fatalf("准备缩放测试工作树失败: res=%+v err=%v", wsRes, err)
	}
	h.app.Sessions = []session.Summary{{ID: activeSID, ProjectID: proj.ID, CWD: wsRes.CWD, Title: "缩放测试工作树会话", UpdatedAt: time.Now().UnixMilli()}}
	for i := range 50 {
		sid := fmt.Sprintf("wt-resize-cached-%02d", i)
		h.app.worktreeCoord.SetRecordSnapshot(sid, wt.SessionRecord{
			Project: proj.ID, Root: filepath.Join(wsRes.Record.Root, sid), CWD: filepath.Join(wsRes.Record.Root, sid),
			Branch: fmt.Sprintf("plume/session-%08d", i), Base: "main",
		}, &wt.ProbeStatus{Exists: true})
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID: sid, ProjectID: proj.ID, CWD: filepath.Join(wsRes.Record.Root, sid), Title: fmt.Sprintf("工作树会话 %d", i), UpdatedAt: time.Now().UnixMilli(),
		})
	}
	h.app.CurrentID = activeSID
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Signals.Notify()
	h.settle()

	// 在 PATH 最前方注入轻量 git 包装脚本统计缩放期间任意 git 子进程调用，并记录探测快照时间戳基线。
	wrapDir := t.TempDir()
	logFile := filepath.Join(wrapDir, "git_invocations.log")
	wrapper := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nexec %q \"$@\"\n", logFile, realGit)
	if err := os.WriteFile(filepath.Join(wrapDir, "git"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrapDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	beforeSnap, ok := h.app.worktreeCoord.SnapshotOf(activeSID)
	if !ok {
		t.Fatal("缺少活跃工作树快照基线")
	}
	beforeProbedAt := beforeSnap.ProbedAt

	// 连续 24 次缩放窗口宽度、高度、侧栏宽与右侧面板宽，全程断言零 Git 调用、零快照重探。
	drainUpdates := func() {
		for {
			select {
			case fn := <-h.updates:
				fn()
			default:
				return
			}
		}
	}
	for step := range 24 {
		winW := float32(960 + (step%8)*80)
		winH := float32(680 + (step%6)*60)
		h.app.Prefs.SidebarWidth = state.NormalizeSidebarWidth(float32(220 + (step%5)*28))
		h.app.Prefs.PanelWidth = state.NormalizePanelWidth(float32(340 + (step%6)*40))
		h.tester.Resize(winW, winH)
		h.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar, kit.DomainPanel)
		drainUpdates()
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		// 验证热路径查询为纯内存读取。
		if br, _, _, markOK := h.app.sidebar.rail.SessionWorktreeMark(activeSID); !markOK || br == "" {
			t.Fatalf("缩放第 %d 步 SessionWorktreeMark 异常: br=%q ok=%v", step, br, markOK)
		}
	}

	if rawLog, readErr := os.ReadFile(logFile); readErr == nil && strings.TrimSpace(string(rawLog)) != "" {
		t.Fatalf("窗口/面板连续缩放期间不得触发任何 Git 子进程遍历，实际调用：\n%s", string(rawLog))
	}
	afterSnap, ok := h.app.worktreeCoord.SnapshotOf(activeSID)
	if !ok || !afterSnap.ProbedAt.Equal(beforeProbedAt) {
		t.Fatalf("缩放期间不得重新探测磁盘或刷新快照时间戳：before=%v after=%v", beforeProbedAt, afterSnap.ProbedAt)
	}
	assertTesterDiagnosticsClean(t, h.tester)
}

func computePlan09Percentiles(samples []time.Duration) (p50, p95, p99 float64) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	at := func(q float64) float64 {
		idx := int(math.Floor(float64(len(sorted)-1) * q))
		return float64(sorted[idx].Microseconds()) / 1000.0
	}
	return at(0.50), at(0.95), at(0.99)
}

func seedPlan09ThousandScheduledTasksFile(t *testing.T, dataDir string, count int) {
	t.Helper()
	tasks := make([]pluginapi.ScheduledTask, 0, count)
	baseMs := time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC).UnixMilli()
	for i := range count {
		tasks = append(tasks, pluginapi.ScheduledTask{
			ID:              fmt.Sprintf("sched-p09-%04d", i),
			Name:            fmt.Sprintf("巡检任务 #%04d", i),
			Prompt:          fmt.Sprintf("检查服务 #%04d 状态与错误日志", i),
			Enabled:         i%3 != 0,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 15 + (i % 45),
			LastStatus:      pluginapi.ScheduledTaskStatusDone,
			CreatedAt:       baseMs + int64(i)*1000,
			UpdatedAt:       baseMs + int64(i)*1000,
		})
	}
	path := capext.ScheduledTasksStorePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"version": 1, "tasks": tasks})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
}

func measureVirtualizedScroll(
	t *testing.T,
	name string,
	build func(scrollSt *ui.ScrollState),
) (p50, p95, p99 float64) {
	t.Helper()
	scrollSt := ui.NewScrollState()
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		p := palSig.Peek()
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(8)).Children(func() {
			build(scrollSt)
		})
	}, 960, 720)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()

	pt := ui.Point{X: 480, Y: 360}
	// 预热往返 40 帧使字形图集与首轮虚拟列表池达到稳态。
	for i := range 40 {
		dy := float32(180)
		if i >= 20 {
			dy = -180
		}
		tt.Scroll(pt, 0, dy)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	const measureFrames = 120
	samples := make([]time.Duration, 0, measureFrames)
	movedSteps := 0
	for i := range measureFrames {
		dy := float32(220)
		if i >= measureFrames/2 {
			dy = -220
		}
		beforeY := scrollSt.Y()
		t0 := time.Now()
		tt.Scroll(pt, 0, dy)
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		samples = append(samples, time.Since(t0))
		if math.Abs(float64(scrollSt.Y()-beforeY)) > 0.5 {
			movedSteps++
		}
	}
	if movedSteps < 40 {
		t.Fatalf("%s 滚动基准空测告警：120 帧仅移动 %d 步 (y=%.1f maxY=%.1f)", name, movedSteps, scrollSt.Y(), scrollSt.MaxY())
	}
	p50, p95, p99 = computePlan09Percentiles(samples)
	t.Logf("%s（1,000 行 / 120 帧）: P50=%.2fms P95=%.2fms P99=%.2fms (moved=%d)", name, p50, p95, p99, movedSteps)
	if p95 > 8.33 {
		t.Fatalf("%s 连续滚动帧耗时 P95=%.2fms 超过 8.33ms 上限（P50=%.2fms P99=%.2fms）", name, p95, p50, p99)
	}
	return p50, p95, p99
}

func TestPlan09Scroll1000WorktreesAndScheduledTasksP95(t *testing.T) {
	const itemCount = 1000
	dataDir := t.TempDir()

	// 1. 1,000 个受管工作树会话（基于真实 *wt.Coordinator 原子快照热路径读取）。
	coord := wt.NewCoordinator(dataDir)
	wtIDs := make([]string, 0, itemCount)
	for i := range itemCount {
		sid := fmt.Sprintf("wt-bench-%04d", i)
		wtIDs = append(wtIDs, sid)
		coord.SetRecordSnapshot(sid, wt.SessionRecord{
			Project:  "proj-bench",
			Root:     fmt.Sprintf("/virtual/worktrees/%s", sid),
			CWD:      fmt.Sprintf("/virtual/worktrees/%s", sid),
			Branch:   fmt.Sprintf("plume/session-%04d", i),
			Base:     "main",
			Detached: i%7 == 0,
		}, &wt.ProbeStatus{
			Exists:        i%7 != 0,
			Conflicted:    i%19 == 0,
			UnmergedCount: i % 4,
			BehindCount:   i % 3,
		})
	}
	measureVirtualizedScroll(t, "1,000 工作树虚拟列表滚动", func(scrollSt *ui.ScrollState) {
		r := theme.Reader()
		wrap := ui.Box().Key("p09-wt-wrap").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
		wrap.Children(func() {
			listEl := ui.List(func() []string { return wtIDs }, func(id string) string { return id }, func(id string, _ ui.ListRow) {
				branch, detached, conflict, _ := coord.SessionMark(id)
				badge := "活跃"
				if detached {
					badge = "已收回"
				} else if conflict {
					badge = "冲突"
				}
				p := r.Peek()
				ui.Row().Key("wt-row-"+id).Style(
					s.Width(s.Fill), s.Height(36), s.Padding(0, 12), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.BorderWidth(1), s.BorderColor(p.LineSoft),
				).Children(func() {
					ui.Text(branch).Style(s.FontSize(theme.FontSmall), s.TextColor(p.Ink), s.SingleLine(true))
					ui.Text(badge).Style(s.FontSize(theme.FontCaption), s.TextColor(p.InkMuted), s.SingleLine(true))
				})
			})
			listEl.Key("p09-wt-list").Style(s.Width(s.Fill), s.Height(s.Fill))
			listEl.TrackScroll(scrollSt).Scrollbars(false)
			layout.AttachNativeListPhysics("p09-wt-list", wrap, listEl.Element, scrollSt, layout.NativeScrollOptions{})
		})
	})

	// 2. 1,000 个持久化定时任务（真实磁盘 1,000 条 tasks.json 加载到 ScheduledTaskScheduler）。
	seedPlan09ThousandScheduledTasksFile(t, dataDir, itemCount)
	sched, err := capext.NewScheduledTaskScheduler(dataDir, nil, capext.ScheduledSchedulerOptions{
		StartupCatchupDelay: -1,
		AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopTimerStopper{} },
	})
	if err != nil {
		t.Fatalf("加载 1,000 条定时任务失败: %v", err)
	}
	tasks := sched.ListTasks()
	if len(tasks) != itemCount {
		t.Fatalf("加载定时任务数量不符：got=%d want=%d", len(tasks), itemCount)
	}
	measureVirtualizedScroll(t, "1,000 定时任务虚拟列表滚动", func(scrollSt *ui.ScrollState) {
		r := theme.Reader()
		wrap := ui.Box().Key("p09-sched-wrap").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip))
		wrap.Children(func() {
			listEl := ui.List(func() []pluginapi.ScheduledTask { return tasks }, func(task pluginapi.ScheduledTask) string { return task.ID }, func(task pluginapi.ScheduledTask, _ ui.ListRow) {
				stateText := "已停用"
				if task.Enabled {
					stateText = fmt.Sprintf("每 %d 分钟", task.IntervalMinutes)
				}
				p := r.Peek()
				ui.Row().Key("sched-row-"+task.ID).Style(
					s.Width(s.Fill), s.Height(40), s.Padding(0, 12), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.BorderWidth(1), s.BorderColor(p.LineSoft),
				).Children(func() {
					ui.Text(task.Name).Style(s.FontSize(theme.FontSmall), s.TextColor(p.Ink), s.SingleLine(true))
					ui.Text(stateText).Style(s.FontSize(theme.FontCaption), s.TextColor(p.InkMuted), s.SingleLine(true))
				})
			})
			listEl.Key("p09-sched-list").Style(s.Width(s.Fill), s.Height(s.Fill))
			listEl.TrackScroll(scrollSt).Scrollbars(false)
			layout.AttachNativeListPhysics("p09-sched-list", wrap, listEl.Element, scrollSt, layout.NativeScrollOptions{})
		})
	})
}
