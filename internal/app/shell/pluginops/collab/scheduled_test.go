package collab

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime/capext"
)

type noopScheduledTimer struct{}

func (noopScheduledTimer) Stop() bool { return true }

type asyncUIDriver struct {
	ch   chan func()
	stop chan struct{}
	done chan struct{}
}

func startAsyncUIDriver(t *testing.T) *asyncUIDriver {
	t.Helper()
	d := &asyncUIDriver{
		ch:   make(chan func(), 64),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go func() {
		defer close(d.done)
		for {
			select {
			case fn := <-d.ch:
				if fn != nil {
					fn()
				}
			case <-d.stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(d.stop)
		<-d.done
	})
	return d
}

func (d *asyncUIDriver) dispatch(fn func()) {
	select {
	case d.ch <- fn:
	case <-d.stop:
	}
}

func (d *asyncUIDriver) runSync(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	d.dispatch(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fake UI loop")
	}
}

func newScheduledTestApp(t *testing.T, driver *asyncUIDriver) (*state.App, *state.Runtime, *session.Store, string) {
	t.Helper()
	dataDir := t.TempDir()
	projDir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var dispatch func(func())
	if driver != nil {
		dispatch = driver.dispatch
	}
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Store:    store,
		Dispatch: dispatch,
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:       rt,
		DataDir:  dataDir,
		Views:    map[string]*state.SessionView{},
		Projects: []project.Project{{ID: "proj-sched", Name: "SchedProj", Path: projDir}},
		Models: []state.ComposerModel{
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5", Name: "GPT-5"},
		},
		ModelIdx: 0,
	}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.FileChanges = rt.Data.FileChanges
	return a, rt, store, projDir
}

func TestScheduledLaunchCancelRaceDoesNotDeleteStartedSession(t *testing.T) {
	ctx := context.Background()

	t.Run("cancel_concurrent_with_start_turn_keeps_started_session", func(t *testing.T) {
		driver := startAsyncUIDriver(t)
		a, rt, store, projDir := newScheduledTestApp(t, driver)

		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		var startedCalls atomic.Int32
		sched, err := NewScheduled(ScheduledDeps{
			App:     a,
			Runtime: rt,
			DataDir: a.DataDir,
			StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				startedCalls.Add(1)
				// A010：在主线程成功启动首轮的瞬间触发并发取消，模拟取消与发轮成功同时发生。
				cancel()
				return true
			},
			SchedulerOptions: capext.ScheduledSchedulerOptions{
				StartupCatchupDelay: time.Hour,
				AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopScheduledTimer{} },
				TickCh:              make(chan time.Time),
			},
		})
		if err != nil {
			t.Fatalf("NewScheduled: %v", err)
		}
		t.Cleanup(sched.Close)

		saved, err := sched.Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name:            "A010 并发取消竞态",
				Prompt:          "run check",
				ProjectID:       "proj-sched",
				CWD:             projDir,
				Kind:            pluginapi.ScheduledTaskKindInterval,
				IntervalMinutes: 30,
				Enabled:         true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}

		ran, runErr := sched.Scheduler().RunNow(runCtx, saved.Task.ID)
		if runErr != nil {
			t.Fatalf("主线程已成功发轮后，迟到取消不应导致 RunNow 报错或回滚: err=%v task=%+v", runErr, ran)
		}
		if startedCalls.Load() != 1 || ran.LastSessionID == "" {
			t.Fatalf("期望启动 1 次并保留新会话 ID: calls=%d task=%+v", startedCalls.Load(), ran)
		}
		if _, err := store.Get(ctx, ran.LastSessionID); err != nil {
			t.Fatalf("已成功启动的定时任务会话绝不可被 rollback 误删: %v", err)
		}
		driver.runSync(t, func() {
			if a.Views[ran.LastSessionID] == nil {
				t.Fatalf("已启动会话视图应保留在主线程 Views 中: %q", ran.LastSessionID)
			}
			if !slices.ContainsFunc(a.Sessions, func(s session.Summary) bool { return s.ID == ran.LastSessionID }) {
				t.Fatalf("已启动会话应保留在主线程 Sessions 列表中: %q", ran.LastSessionID)
			}
		})
		snap, ok := sched.Scheduler().Get(saved.Task.ID)
		if !ok || snap.LastSessionID != ran.LastSessionID {
			t.Fatalf("任务记录应继续引用已启动会话: ok=%v snap=%+v", ok, snap)
		}
	})

	t.Run("cancel_before_start_turn_rolls_back_empty_session", func(t *testing.T) {
		driver := startAsyncUIDriver(t)
		a, rt, store, projDir := newScheduledTestApp(t, driver)

		var startedCalls atomic.Int32
		sched, err := NewScheduled(ScheduledDeps{
			App:     a,
			Runtime: rt,
			DataDir: a.DataDir,
			StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				startedCalls.Add(1)
				return true
			},
			SchedulerOptions: capext.ScheduledSchedulerOptions{
				StartupCatchupDelay: time.Hour,
				AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopScheduledTimer{} },
				TickCh:              make(chan time.Time),
			},
		})
		if err != nil {
			t.Fatalf("NewScheduled: %v", err)
		}
		t.Cleanup(sched.Close)

		saved, err := sched.Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name:            "取消前置回滚",
				Prompt:          "run check",
				ProjectID:       "proj-sched",
				CWD:             projDir,
				Kind:            pluginapi.ScheduledTaskKindInterval,
				IntervalMinutes: 30,
				Enabled:         true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}

		// 利用受控阻塞把第二次 CallUI（真正启动首轮前）卡住，在入 UI 前取消 ctx 验证精确回滚。
		runCtx, cancel := context.WithCancel(ctx)
		enteredFirstUI := make(chan struct{})
		releaseFirstUI := make(chan struct{})
		resultCh := make(chan error, 1)

		go func() {
			_, _, launchErr := sched.LaunchScheduledTask(runCtx, saved.Task)
			resultCh <- launchErr
		}()

		// 阻塞 UI 循环的时机点：等第一段 resolve CallUI 执行完、store.CreateWithOptions 期间抢占 UI 线程。
		go func() {
			for {
				list, _ := store.List(ctx)
				if len(list) > 0 {
					driver.dispatch(func() {
						close(enteredFirstUI)
						<-releaseFirstUI
					})
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()

		select {
		case <-enteredFirstUI:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting to block UI before startTurn")
		}
		cancel()
		close(releaseFirstUI)

		select {
		case launchErr := <-resultCh:
			if !errors.Is(launchErr, context.Canceled) {
				t.Fatalf("发轮前取消应返回 context.Canceled，实际 %v", launchErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("LaunchScheduledTask timed out after cancel")
		}

		if startedCalls.Load() != 0 {
			t.Fatalf("发轮前已取消时不应调用 StartTurn，实际 %d", startedCalls.Load())
		}
		remaining, err := store.List(ctx)
		if err != nil {
			t.Fatalf("list sessions: %v", err)
		}
		if len(remaining) != 0 {
			t.Fatalf("发轮前取消必须回滚删除空会话，实际残留 %+v", remaining)
		}
		snap, ok := sched.Scheduler().Get(saved.Task.ID)
		if !ok || snap.LastSessionID != "" {
			t.Fatalf("发轮前取消必须清理任务 LastSessionID 引用: ok=%v snap=%+v", ok, snap)
		}
	})

	t.Run("start_turn_rejected_by_undo_rolls_back_session_and_ref", func(t *testing.T) {
		a, rt, store, projDir := newScheduledTestApp(t, nil)
		sched, err := NewScheduled(ScheduledDeps{
			App:     a,
			Runtime: rt,
			DataDir: a.DataDir,
			StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				return false
			},
			SchedulerOptions: capext.ScheduledSchedulerOptions{
				StartupCatchupDelay: time.Hour,
				AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopScheduledTimer{} },
				TickCh:              make(chan time.Time),
			},
		})
		if err != nil {
			t.Fatalf("NewScheduled: %v", err)
		}
		t.Cleanup(sched.Close)

		saved, err := sched.Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
			Task: pluginapi.ScheduledTask{
				Name:            "撤销期拒启",
				Prompt:          "run check",
				ProjectID:       "proj-sched",
				CWD:             projDir,
				Kind:            pluginapi.ScheduledTaskKindInterval,
				IntervalMinutes: 30,
				Enabled:         true,
			},
		})
		if err != nil {
			t.Fatalf("SaveTask: %v", err)
		}

		releaseUndo, err := rt.Data.FileChanges.Lock.BeginUndoFor(projDir)
		if err != nil {
			t.Fatalf("BeginUndoFor: %v", err)
		}
		defer releaseUndo()

		_, runErr := sched.Scheduler().RunNow(ctx, saved.Task.ID)
		if !errors.Is(runErr, filechanges.ErrUndoBusy) {
			t.Fatalf("撤销期拒启应返回 ErrUndoBusy，实际 %v", runErr)
		}
		remaining, _ := store.List(ctx)
		if len(remaining) != 0 || len(a.Sessions) != 0 || len(a.Views) != 0 {
			t.Fatalf("拒启后应清理空会话、列表项与视图: store=%d sessions=%d views=%d", len(remaining), len(a.Sessions), len(a.Views))
		}
	})
}

func TestScheduledLifecycleHotDisableTurnFinishAndNotifications(t *testing.T) {
	ctx := context.Background()
	driver := startAsyncUIDriver(t)
	a, rt, store, projDir := newScheduledTestApp(t, driver)
	sessCtl := sessionctl.New(a)

	var (
		railOpened    atomic.Value
		pageEventJSON atomic.Value
	)
	sched, err := NewScheduled(ScheduledDeps{
		App:      a,
		Runtime:  rt,
		DataDir:  a.DataDir,
		Sessions: sessCtl,
		StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
			return true
		},
		OpenRailPage: func(pageID string) { railOpened.Store(pageID) },
		NotifyPageChange: func(payload json.RawMessage) {
			pageEventJSON.Store(string(payload))
		},
		SchedulerOptions: capext.ScheduledSchedulerOptions{
			StartupCatchupDelay: time.Hour,
			AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopScheduledTimer{} },
			TickCh:              make(chan time.Time),
		},
	})
	if err != nil {
		t.Fatalf("NewScheduled: %v", err)
	}
	t.Cleanup(sched.Close)

	if !sched.Scheduler().IsRunning() {
		t.Fatal("启用态构造后调度循环应已启动")
	}

	saved, err := sched.Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:            "巡检任务",
			Prompt:          "check",
			ProjectID:       "proj-sched",
			CWD:             projDir,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 30,
			Enabled:         true,
		},
	})
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	ran, err := sched.Scheduler().RunNow(ctx, saved.Task.ID)
	if err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	sid := ran.LastSessionID

	// 追踪运行态 -> 结束失败结算 -> 通知条目与原生页回调。
	sched.OnTurnStarted(sid)
	if !sched.IsSessionTracked(sid) || !sched.IsSessionBusy(ctx, sid) {
		t.Fatal("OnTurnStarted 后应判定会话处于追踪忙碌态")
	}
	driver.runSync(t, func() {
		a.Views[sid].Messages = append(a.Views[sid].Messages, &state.ChatMessage{Mine: false, Failed: "upstream 502"})
		sched.OnTurnFinished(nil, sid, "failed")
	})
	if sched.IsSessionTracked(sid) {
		t.Fatal("OnTurnFinished 后应清除运行索引")
	}
	snap, ok := sched.Scheduler().Get(saved.Task.ID)
	if !ok || snap.LastStatus != pluginapi.ScheduledTaskStatusFailed || snap.LastError != "upstream 502" || !snap.UnseenFailure {
		t.Fatalf("失败结算不符合预期: ok=%v snap=%+v", ok, snap)
	}
	if got, _ := pageEventJSON.Load().(string); got != "{}" {
		t.Fatalf("NotifyAndSync 应触发原生页刷新回调，实际 %q", got)
	}

	driver.runSync(t, func() {
		items := sched.NotificationItems(locales.In("zh-Hans"))
		if len(items) != 1 || items[0].ID != "scheduled-fail-"+saved.Task.ID || !items[0].Unread {
			t.Fatalf("未读失败通知条目不符合预期: %+v", items)
		}
		// 打开对应会话应将匹配的未读失败标为已读。
		sched.OnSessionOpened(sid)
	})
	if len(sched.Scheduler().UnseenFailures()) != 0 {
		t.Fatal("OnSessionOpened 应将匹配会话的未读失败标为已读")
	}

	// 会话删除后清除 LastSessionID。
	driver.runSync(t, func() {
		sched.OnSessionDeleted(nil, sid)
	})
	snapAfterDel, _ := sched.Scheduler().Get(saved.Task.ID)
	if snapAfterDel.LastSessionID != "" {
		t.Fatalf("OnSessionDeleted 应清空 LastSessionID，实际 %q", snapAfterDel.LastSessionID)
	}
	_ = store.Delete(ctx, sid)

	// 无关联会话的失败任务（例如绑定引擎缺失）：点击通知条目应标为已读并跳转定时任务活动栏页。
	savedNoSess, err := sched.Scheduler().SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:            "缺失引擎任务",
			Prompt:          "check missing",
			AgentID:         "missing-engine",
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 30,
			Enabled:         true,
		},
	})
	if err != nil {
		t.Fatalf("SaveTask missing engine: %v", err)
	}
	if _, runErr := sched.Scheduler().RunNow(ctx, savedNoSess.Task.ID); runErr == nil {
		t.Fatal("绑定缺失引擎的任务应启动失败")
	}
	driver.runSync(t, func() {
		items := sched.NotificationItems(locales.In("zh-Hans"))
		if len(items) != 1 || items[0].ID != "scheduled-fail-"+savedNoSess.Task.ID {
			t.Fatalf("缺失引擎失败通知条目不符: %+v", items)
		}
		items[0].OnClick()
	})
	if got, _ := railOpened.Load().(string); got != ScheduledRailPageKey {
		t.Fatalf("无会话失败通知点击应跳转定时任务活动栏页，实际 %q", got)
	}
	if len(sched.Scheduler().UnseenFailures()) != 0 {
		t.Fatal("点击失败通知后应标为已读")
	}

	// 热停用插件：停止后台循环、退出活动栏定时页并清空通知投影。
	driver.runSync(t, func() {
		a.MainWindow().ActivePluginRailPage = ScheduledRailPageKey
	})
	sched.OnPluginDisabled(capext.ScheduledPluginID)
	if sched.Enabled() || sched.Scheduler().IsRunning() {
		t.Fatal("OnPluginDisabled 后调度循环必须停止且 enabled 为 false")
	}
	driver.runSync(t, func() {
		if a.MainWindow().ActivePluginRailPage != "" {
			t.Fatalf("停用后应自动离开定时任务活动栏页，实际 %q", a.MainWindow().ActivePluginRailPage)
		}
		if got := sched.NotificationItems(locales.In("zh-Hans")); len(got) != 0 {
			t.Fatalf("停用后不应再输出通知条目: %+v", got)
		}
	})
	// Close 重复调用必须安全幂等。
	sched.Close()
	sched.Close()
}
