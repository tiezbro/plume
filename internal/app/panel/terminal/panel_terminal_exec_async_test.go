// panel_terminal_exec_async_test.go 模拟真机异步 postMain Update 队列，先红后绿回归验证托管终端执行器零死锁、ctx/LifeCtx 取消防护、StopTab 与退出回调。
package terminal

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
	"plume/internal/core/agent/runtime/bgjobs"
)

func TestExecutorAsyncUpdateQueueNoDeadlockStopTabAndExitCallback(t *testing.T) {
	// 模拟真机 mygo.Window.Update：异步排入单线程主循环队列，只有当前 UI 回调返回后才会执行排队任务。
	// 旧代码若在主线程中调用 runOnUI(Update + <-done) 必然 100% 永久死锁。
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	defer lifeCancel()

	uiQueue := make(chan func(), 64)
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}

	app := &state.App{
		RT:        state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }}),
		CurrentID: "s1",
		Panels: state.PanelHostState{
			SessionPanels: map[string]*state.SessionPanelState{},
		},
	}
	app.RT.LifeCtx = lifeCtx
	t.Cleanup(func() { app.RT.Close(time.Second, nil, nil) })

	var mu sync.Mutex
	terms := map[string]*fakePTYTerm{}
	exec := NewExecutorWithOptions(app, ExecutorOptions{
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellPOSIX },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			ft := newFakePTYTerm(dir, extraEnv)
			mu.Lock()
			terms[dir] = ft
			mu.Unlock()
			return ft, nil
		},
	})

	type exitEvent struct {
		sid, tabID string
		code       int
	}
	globalExitCh := make(chan exitEvent, 8)
	exec.SetOnTabExit(func(sessionID, tabID string, exitCode int) {
		globalExitCh <- exitEvent{sid: sessionID, tabID: tabID, code: exitCode}
	})

	// 1. 模拟在 UI 主线程回调内同步调用 RunFromUIWithExit、RevealTab、Reveal、CloseByTag、CloseByTagOnUI 与 StopTab：
	// 在 uiQueue 尚未被消费（同线程）时必须全部零阻塞返回！
	doneMain := make(chan struct{})
	var tab1ID, tab2ID, tab3ID string
	var exit1Calls, exit2Calls int
	go func() {
		defer close(doneMain)
		res1, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
			SessionID: "s1",
			CWD:       "/repo/dev1",
			Command:   "npm run dev",
			Tag:       "stop-on-archive",
			Reveal:    false,
		}, func(tabID string, exitCode int) {
			exit1Calls++
		})
		if err != nil {
			t.Errorf("UI 主线程 RunFromUIWithExit 失败：%v", err)
			return
		}
		tab1ID = res1.TabID

		res2, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
			SessionID: "s1",
			CWD:       "/repo/dev2",
			Command:   "pnpm watch",
			Tag:       "stop-on-archive",
			Reveal:    false,
		}, func(tabID string, exitCode int) {
			exit2Calls++
		})
		if err != nil {
			t.Errorf("UI 主线程启动第 2 个终端失败：%v", err)
			return
		}
		tab2ID = res2.TabID

		res3, err := exec.RunFromUI(context.Background(), bgjobs.TerminalRunOptions{
			SessionID: "s1",
			CWD:       "/repo/keep",
			Command:   "echo keep",
			Reveal:    false,
		})
		if err != nil {
			t.Errorf("UI 主线程启动普通终端失败：%v", err)
			return
		}
		tab3ID = res3.TabID

		// 主线程直跑 RevealTab 与异步 Reveal 均不得阻塞。
		exec.RevealTab("s1", tab1ID)
		if !app.Panels.PanelOpen || app.Panels.ActivePanelTabID != app.Panels.PanelTabs[0].Id {
			t.Errorf("RevealTab 应当帧激活目标标签：open=%v active=%d", app.Panels.PanelOpen, app.Panels.ActivePanelTabID)
		}
		exec.Reveal("s1", tab3ID)

		// 主线程调 StopTab 停止 tab1：PTY 立即关闭，且不阻塞等待 Update。
		if err := exec.StopTab("s1", tab1ID); err != nil {
			t.Errorf("StopTab 失败：%v", err)
		}
		if err := exec.StopTab("s1", tab1ID); !errors.Is(err, ErrTabNotFound) {
			t.Errorf("重复 StopTab 应返回 ErrTabNotFound，got=%v", err)
		}

		// 主线程直接调 CloseByTag（模拟 OnSessionArchived 在 UI 主线程直调）：绝不死锁！
		exec.CloseByTag("s1", "stop-on-archive")
		// CloseByTagOnUI 同样零阻塞安全幂等。
		exec.CloseByTagOnUI("s1", "stop-on-archive")
	}()

	select {
	case <-doneMain:
	case <-time.After(2 * time.Second):
		t.Fatal("主线程同步调用终端执行器方法发生死锁")
	}

	// 消费异步排队的 UI 任务，验证 tab1/tab2 已被摘除、仅剩 tab3，且退出回调恰好触发。
	drainUI()
	mu.Lock()
	dev1Closed := terms["/repo/dev1"].IsClosed()
	dev2Closed := terms["/repo/dev2"].IsClosed()
	keepClosed := terms["/repo/keep"].IsClosed()
	mu.Unlock()
	if !dev1Closed || !dev2Closed || keepClosed {
		t.Fatalf("PTY 关闭状态异常：dev1=%v dev2=%v keep=%v", dev1Closed, dev2Closed, keepClosed)
	}
	if len(app.Panels.PanelTabs) != 1 || app.Panels.ActivePanelTabID != app.Panels.PanelTabs[0].Id {
		t.Fatalf("消费 UI 队列后应仅剩普通标签 tab3：tabs=%d active=%d", len(app.Panels.PanelTabs), app.Panels.ActivePanelTabID)
	}
	if exit1Calls != 1 || exit2Calls != 1 {
		t.Fatalf("停止/归档关闭应各自触发 1 次 onExit 回调：exit1=%d exit2=%d", exit1Calls, exit2Calls)
	}
	if len(globalExitCh) != 2 {
		t.Fatalf("全局 SetOnTabExit 应收到 2 条退出事件，got=%d", len(globalExitCh))
	}
	for range 2 {
		<-globalExitCh
	}

	// 2. 验证 RunAsyncWithExit：后台协程通过安全 runOnUI 启动，泵出 uiQueue 后 onDone 在 UI 线程回调；
	// 且 WaitForExit 哨兵检测到退出码 7 时触发 onExit 与 SetOnTabExit。
	asyncDoneCh := make(chan bgjobs.TerminalRunResult, 1)
	sentinelExitCh := make(chan int, 1)
	exec.RunAsyncWithExit(context.Background(), bgjobs.TerminalRunOptions{
		SessionID:   "s1",
		CWD:         "/repo/async",
		Command:     "make build",
		WaitForExit: true,
	}, func(_ string, exitCode int) {
		sentinelExitCh <- exitCode
	}, func(res bgjobs.TerminalRunResult, err error) {
		if err != nil {
			t.Errorf("RunAsyncWithExit 失败：%v", err)
			return
		}
		asyncDoneCh <- res
	})

	var asyncRes bgjobs.TerminalRunResult
	deadline := time.After(3 * time.Second)
	for {
		select {
		case asyncRes = <-asyncDoneCh:
			goto gotAsync
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatal("等待 RunAsyncWithExit 完成超时")
		}
	}
gotAsync:
	mu.Lock()
	asyncTerm := terms["/repo/async"]
	mu.Unlock()
	sent := <-asyncTerm.onSendCh
	m := sentinelTokenRe.FindStringSubmatch(sent)
	if len(m) != 2 {
		t.Fatalf("RunAsyncWithExit 未注入退出码哨兵：%q", sent)
	}
	asyncTerm.AppendOutput("__PLUME_EXIT_"+m[1]+"__:7\n", "")
	select {
	case er := <-asyncRes.Completion:
		if !er.HasCode || er.ExitCode != 7 {
			t.Fatalf("哨兵退出码异常：%+v", er)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待哨兵完成超时")
	}
	for {
		select {
		case code := <-sentinelExitCh:
			if code != 7 {
				t.Fatalf("退出回调退出码应为 7，got=%d", code)
			}
			goto gotSentinelExit
		case fn := <-uiQueue:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("等待退出回调超时")
		}
	}
gotSentinelExit:
	ev := <-globalExitCh
	if ev.tabID != asyncRes.TabID || ev.code != 7 {
		t.Fatalf("全局退出事件不匹配：%+v want tab=%s code=7", ev, asyncRes.TabID)
	}

	// 3. 验证 runOnUI 在 Update 队列无人消费时支持 ctx 取消退出，且事后排空也不创建孤儿终端。
	tabsBeforeCancel := len(app.Panels.PanelTabs)
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := exec.Run(cancelCtx, bgjobs.TerminalRunOptions{
			SessionID: "s1",
			CWD:       "/repo/canceled",
			Command:   "echo never",
		})
		errCh <- err
	}()
	pendingUI := <-uiQueue
	cancelFn()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ctx 取消时 runOnUI 应返回 context.Canceled，got=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 runOnUI 发生阻塞未返回")
	}
	pendingUI()
	if len(app.Panels.PanelTabs) != tabsBeforeCancel {
		t.Fatalf("已取消的 runOnUI 闭包事后执行不得创建孤儿终端：before=%d after=%d", tabsBeforeCancel, len(app.Panels.PanelTabs))
	}

	// 4. 验证自然退出（底层 PTY Close）自动触发单次退出回调。
	resNat, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       "/repo/natural",
		Command:   "sleep 1",
	}, func(_ string, code int) {
		sentinelExitCh <- code
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	natTerm := terms["/repo/natural"]
	mu.Unlock()
	_ = natTerm.Close()
	for {
		select {
		case <-sentinelExitCh:
			goto gotNatural
		case fn := <-uiQueue:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("自然退出未触发 onExit 回调")
		}
	}
gotNatural:
	evNat := <-globalExitCh
	if evNat.tabID != resNat.TabID {
		t.Fatalf("自然退出全局事件 tabID 不匹配：got=%q want=%q", evNat.tabID, resNat.TabID)
	}

	// 5. 验证 app.LifeCtx 取消时，阻塞在 Update 队列中的 runOnUI 立即解除返回 context.Canceled。
	lifeErrCh := make(chan error, 1)
	go func() {
		_, err := exec.Run(context.Background(), bgjobs.TerminalRunOptions{
			SessionID: "s1",
			CWD:       "/repo/after-life",
			Command:   "echo bye",
		})
		lifeErrCh <- err
	}()
	pendingAfterLife := <-uiQueue
	lifeCancel()
	select {
	case err := <-lifeErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("LifeCtx 取消时 runOnUI 应立即返回 context.Canceled，got=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("LifeCtx 取消后 runOnUI 发生阻塞泄漏")
	}
	pendingAfterLife()
	_ = tab2ID
}

type nopWindowSyncer struct{}

func (nopWindowSyncer) NotifyPopoutWindows()                {}
func (nopWindowSyncer) SyncCurrentSessionPanelPersistence() {}

// TestExecutorReusePlainIdleTerminalCreateTermNilFiresOnExit 验证 UI P1-2（先红后绿）：
// 真机路径（createTerm == nil）下复用用户手动打开、未挂原生 Executor OnExit 的普通空闲终端运行项目脚本时，
// 必须仍经 watchTabDone 监听 PTY 退出并触发 onExit / SetOnTabExit 清理 RunningScripts[sid]；
// 而 openManagedTab 新建的原生托管终端（nativeExitHooked == true）仅触发 1 次回调不重复触发。
func TestExecutorReusePlainIdleTerminalCreateTermNilFiresOnExit(t *testing.T) {
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	defer lifeCancel()

	dir := t.TempDir()
	uiQueue := make(chan func(), 64)
	app := &state.App{
		RT:        state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }}),
		CurrentID: "s1",
		Panels: state.PanelHostState{
			SessionPanels: map[string]*state.SessionPanelState{},
			NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
				opts.Command = []string{"/bin/sh"}
				opts.Dir = dir
				opts.ShellIntegration = false
				return terminal.New(opts)
			},
		},
	}
	app.RT.LifeCtx = lifeCtx
	t.Cleanup(func() { app.RT.Close(time.Second, nil, nil) })
	h := &Host{WindowSyncer: nopWindowSyncer{}}

	// 1. 模拟用户手动打开一个普通空闲终端（走 startTerminal，没有挂 Executor 的原生 OnExit 钩子）。
	plainTab := &state.PanelTab{
		Id:     1,
		Kind:   state.PanelTerminal,
		Number: 1,
		Dir:    dir,
	}
	(&view{App: app, host: h}).startTerminal(plainTab)
	if plainTab.Term == nil {
		t.Fatalf("启动测试普通终端失败: %s", plainTab.InitErr)
	}
	defer func() {
		if plainTab.Term != nil {
			_ = plainTab.Term.Close()
		}
	}()
	app.Panels.NextPanelTabID = 1
	app.Panels.NextTerminalNum = 1
	app.Panels.PanelTabs = []*state.PanelTab{plainTab}

	// 2. 使用生产默认 NewExecutor(app, h)（createTerm == nil）。
	exec := NewExecutor(app, h)
	type exitEvt struct {
		sid, tabID string
	}
	globalCh := make(chan exitEvt, 4)
	exec.SetOnTabExit(func(sessionID, tabID string, _ int) {
		globalCh <- exitEvt{sid: sessionID, tabID: tabID}
	})

	onExitCh := make(chan string, 4)
	res, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       dir,
		Command:   "exit 0",
		Title:     "Reusable Script",
		ReuseIdle: true,
		Reveal:    true,
	}, func(tabID string, _ int) {
		onExitCh <- tabID
	})
	if err != nil {
		t.Fatalf("RunFromUIWithExit 复用普通空闲终端失败: %v", err)
	}
	if res.TabID != "term-1" || len(app.Panels.PanelTabs) != 1 {
		t.Fatalf("应复用已有普通空闲终端 term-1，got tabID=%q tabs=%d", res.TabID, len(app.Panels.PanelTabs))
	}

	// 泵出 UI 队列，等待 shell 执行 exit 0 自然退出后自动触发 onExit 与 SetOnTabExit。
	deadline := time.After(4 * time.Second)
	gotLocal, gotGlobal := false, false
	for !gotLocal || !gotGlobal {
		select {
		case tid := <-onExitCh:
			if tid != res.TabID {
				t.Fatalf("onExit tabID 不匹配: got=%q want=%q", tid, res.TabID)
			}
			gotLocal = true
		case ev := <-globalCh:
			if ev.sid != "s1" || ev.tabID != res.TabID {
				t.Fatalf("SetOnTabExit 事件不匹配: got=%+v want s1/%s", ev, res.TabID)
			}
			gotGlobal = true
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatalf("createTerm==nil 复用无 OnExit 钩子的普通空闲终端退出后未触发清理回调: local=%v global=%v", gotLocal, gotGlobal)
		}
	}

	// 3. 验证 openManagedTab 新开带 tag 终端（createTerm == nil）通过原生 OnExit 恰触发 1 次退出回调。
	managedExitCount := 0
	managedCh := make(chan string, 4)
	res2, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       dir,
		Command:   "exit 0",
		Tag:       "stop-on-archive",
		Reveal:    false,
	}, func(tabID string, _ int) {
		managedExitCount++
		managedCh <- tabID
	})
	if err != nil {
		t.Fatalf("RunFromUIWithExit 新建托管终端失败: %v", err)
	}
	defer func() {
		for _, pt := range app.Panels.PanelTabs {
			if pt != nil && pt.Term != nil {
				_ = pt.Term.Close()
			}
		}
	}()
	deadline2 := time.After(4 * time.Second)
	for managedExitCount == 0 {
		select {
		case tid := <-managedCh:
			if tid != res2.TabID {
				t.Fatalf("托管终端 onExit tabID 不匹配: got=%q want=%q", tid, res2.TabID)
			}
		case fn := <-uiQueue:
			fn()
		case <-deadline2:
			t.Fatal("openManagedTab 原生托管终端退出后未触发 onExit")
		}
	}
	// 消费可能残留的排队 UI 任务，确认不重复触发。
	drainDone := false
	for !drainDone {
		select {
		case fn := <-uiQueue:
			fn()
		default:
			drainDone = true
		}
	}
	if managedExitCount != 1 {
		t.Fatalf("原生托管终端退出回调应恰触发 1 次，实际=%d", managedExitCount)
	}
}
