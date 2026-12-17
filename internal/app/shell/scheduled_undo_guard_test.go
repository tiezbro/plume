// scheduled_undo_guard_test.go 回归验证文件撤销期间手动触发定时任务能反馈真实失败、清理新建空会话，
// 且撤销结束后重试成功、正常快失败的启动前登记结算不受影响。
package shell

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginops/collab"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/project"
	"plume/internal/plugin/runtime/capext"
)

func TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail(t *testing.T) {
	ctx := context.Background()

	t.Run("undo_rejects_launch_cleans_view_list_and_store_then_retries", func(t *testing.T) {
		h := newSplitE2EHarness(t)
		projDir := t.TempDir()
		h.app.Projects = []project.Project{{ID: "proj-undo", Name: "UndoProj", Path: projDir}}
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""

		// 包装真实 turns.StartTurn 统计启动成功次数，同时让撤销锁走生产拦截路径。
		var started atomic.Int32
		var (
			mu       sync.Mutex
			launched []string
		)
		origStart := h.app.turns.StartTurn
		var startTurnOverride collab.StartTurnFunc = func(view *state.SessionView, text string, imgs []llm.Content, isContinue bool, mdl state.ComposerModel, files ...llm.FileAttachment) bool {
			if !origStart(view, text, imgs, isContinue, mdl, files...) {
				return false
			}
			started.Add(1)
			mu.Lock()
			launched = append(launched, view.Id)
			mu.Unlock()
			return true
		}
		if err := h.app.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{}, func(view *state.SessionView, text string, imgs []llm.Content, isContinue bool, mdl state.ComposerModel, files ...llm.FileAttachment) bool {
			return startTurnOverride(view, text, imgs, isContinue, mdl, files...)
		}); err != nil {
			t.Fatalf("ConfigureScheduled: %v", err)
		}
		_ = attachContractPluginsForCollabE2E(t, h)

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "撤销期巡检", Prompt: "执行每日检查", ProjectID: "proj-undo", CWD: projDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}

		beforeStore, err := h.store.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		beforeSessions := len(h.app.Sessions)
		beforeViews := len(h.app.Views)

		releaseUndo, err := h.app.RT.Data.FileChanges.Lock.BeginUndoFor(projDir)
		if err != nil {
			t.Fatalf("BeginUndoFor: %v", err)
		}

		// 1. 撤销进行中触发定时任务：必须返回真实失败、记录失败态且彻底清理空会话。
		failedTask, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID)
		h.app.RT.FlushDB()
		h.settle()

		if runErr == nil || !errors.Is(runErr, filechanges.ErrUndoBusy) {
			t.Fatalf("撤销期触发定时任务应返回 ErrUndoBusy，实际 task=%+v err=%v", failedTask, runErr)
		}
		if started.Load() != 0 {
			t.Fatalf("撤销期不得真正启动定时任务回合，started=%d", started.Load())
		}
		snap, ok := h.app.collab.Scheduled().Scheduler().Get(saved.Task.ID)
		if !ok || snap.LastStatus != pluginapi.ScheduledTaskStatusFailed || !snap.UnseenFailure ||
			snap.LastSessionID != "" || !strings.Contains(snap.LastError, filechanges.ErrUndoBusy.Error()) {
			t.Fatalf("撤销期失败后的定时任务状态不符：ok=%v snap=%+v", ok, snap)
		}
		afterStore, err := h.store.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterStore) != len(beforeStore) || len(h.app.Sessions) != beforeSessions || len(h.app.Views) != beforeViews {
			t.Fatalf("拒启后应清理新建空会话与视图：store=%d(want %d) sessions=%d(want %d) views=%d(want %d)",
				len(afterStore), len(beforeStore), len(h.app.Sessions), beforeSessions, len(h.app.Views), beforeViews)
		}

		// 2. 撤销结束后重试：用不依赖外部网络的成功桩验证只启动 1 次并正确落库。
		releaseUndo()
		startTurnOverride = func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			if fc := h.app.AgentRuntime.Workflow.FileChanges; fc != nil && fc.Lock.IsUndoing() {
				return false
			}
			started.Add(1)
			mu.Lock()
			launched = append(launched, view.Id)
			mu.Unlock()
			return true
		}

		ranTask, retryErr := runScheduledNowWithHarness(t, h, saved.Task.ID)
		h.app.RT.FlushDB()
		h.settle()

		if retryErr != nil || started.Load() != 1 || ranTask.LastSessionID == "" || ranTask.LastStatus != pluginapi.ScheduledTaskStatusRunning {
			t.Fatalf("撤销结束后重试定时任务应成功进入运行态：task=%+v err=%v started=%d", ranTask, retryErr, started.Load())
		}
		if _, err := h.store.Get(ctx, ranTask.LastSessionID); err != nil {
			t.Fatalf("重试创建的定时任务会话应持久化存在：%v", err)
		}
		if !slices.ContainsFunc(h.app.Sessions, func(s session.Summary) bool { return s.ID == ranTask.LastSessionID }) ||
			h.app.Views[ranTask.LastSessionID] == nil {
			t.Fatalf("重试成功后主线程会话列表与视图应挂载新会话：%q", ranTask.LastSessionID)
		}
	})

	t.Run("fast_failure_during_start_keeps_settled_status", func(t *testing.T) {
		h := newSplitE2EHarness(t)
		projDir := t.TempDir()
		h.app.Projects = []project.Project{{ID: "proj-fast", Name: "FastFail", Path: projDir}}
		h.app.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		h.app.ModelIdx = 0
		h.app.Prefs.Model = ""

		// 模拟本轮已启动并在 LaunchScheduledTask 返回前极速失败结算，核验预登记保护不被回滚或覆写。
		if err := h.app.collab.ConfigureScheduled(capext.ScheduledSchedulerOptions{}, func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			view.Messages = append(view.Messages, &state.ChatMessage{Mine: false, Failed: "fast upstream error"})
			h.app.publishTurnFinished(view.Id, "failed")
			return true
		}); err != nil {
			t.Fatalf("ConfigureScheduled: %v", err)
		}
		_ = attachContractPluginsForCollabE2E(t, h)

		saved, err := h.app.collab.Scheduled().Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name: "极速失败保留结算", Prompt: "run fast", ProjectID: "proj-fast", CWD: projDir,
				Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30, Enabled: true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}

		ran, runErr := runScheduledNowWithHarness(t, h, saved.Task.ID)
		h.app.RT.FlushDB()
		h.settle()

		if runErr != nil {
			t.Fatalf("已启动但快速失败时 LaunchScheduledTask 应保留会话并返回启动句柄，got err=%v", runErr)
		}
		snap, ok := h.app.collab.Scheduled().Scheduler().Get(saved.Task.ID)
		if !ok || snap.LastStatus != pluginapi.ScheduledTaskStatusFailed || snap.LastError != "fast upstream error" ||
			!snap.UnseenFailure || snap.LastSessionID == "" || snap.LastSessionID != ran.LastSessionID {
			t.Fatalf("快速失败时应保留预登记接住的失败结算而不覆写为 running：ok=%v snap=%+v ran=%+v", ok, snap, ran)
		}
		if _, err := h.store.Get(ctx, snap.LastSessionID); err != nil {
			t.Fatalf("已启动快失败会话应保留供用户查看原因：%v", err)
		}
	})
}
