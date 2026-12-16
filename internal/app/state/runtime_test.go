package state

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
)

func TestRuntimeCloseReleasesSubscriptionsExactlyOnce(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	unregister := rt.OnClose(func() { t.Error("已注销的解绑动作仍执行") })
	callback := rt.closeCallbacks[0]
	unregister()
	unregister()
	if callback.fn != nil || len(rt.closeCallbacks) != 0 {
		t.Fatal("注销后应移除关闭回调并释放捕获")
	}
	var calls atomic.Int32
	var registrations sync.WaitGroup
	start := make(chan struct{})
	for range 32 {
		registrations.Go(func() {
			<-start
			rt.OnClose(func() { calls.Add(1) })
		})
	}
	close(start)
	rt.Close(time.Second, nil, nil)
	registrations.Wait()
	rt.Close(time.Second, nil, nil)
	rt.OnClose(func() {
		calls.Add(1)
		rt.OnClose(func() { calls.Add(1) })
	})
	if got := calls.Load(); got != 34 {
		t.Fatalf("关闭及并发注册的解绑动作应各执行一次，实际=%d", got)
	}
	if len(rt.closeCallbacks) != 0 {
		t.Error("关闭后 Runtime 仍持有订阅清理闭包")
	}
}

func TestNewRuntimeInitializesAllServicesEagerly(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: RuntimeConfig{
			RetryPolicy: llm.DefaultRetryPolicy(),
		},
	})
	defer rt.Close(time.Second, nil, nil)

	if rt.LifeCtx == nil || rt.LifeCancel == nil || rt.UI == nil || rt.UI.PopoutFocus == nil ||
		rt.Data == nil || rt.Collab == nil || rt.Ext == nil ||
		rt.Data.DBWriter == nil || rt.Data.ProjectWriter == nil ||
		rt.Data.PrefsWriter == nil || rt.Data.AlwaysAllow == nil || rt.Data.PromptPresets == nil ||
		rt.Data.ScratchMgr == nil || rt.Data.FileChanges == nil ||
		rt.Collab.Coordinator == nil || rt.Collab.Hub() == nil || rt.Collab.Causes() == nil ||
		rt.Collab.Ledger() == nil || rt.Collab.SpawnedReports() == nil || rt.Collab.ChildTasks() == nil ||
		rt.Collab.PeerPacer == nil || rt.Collab.Waiters == nil || rt.Collab.ApprovalClaims == nil {
		t.Fatal("NewRuntime 应一次性初始化全部后台并发与协作运行时句柄")
	}

	rt.Collab.ChildTasks().Enqueue(delivery.ChildTask{ID: "ct-1", ParentID: "p1", ChildID: "c1", Title: "代码检索"})
	if cnt, sum := rt.Collab.Waiters.PendingSummary("p1"); cnt != 1 || sum != "代码检索" {
		t.Fatalf("默认 Waiters 应透传 ChildTasks 挂起摘要：cnt=%d sum=%q", cnt, sum)
	}

	// PublishConfig 单向发布快照生效。
	custom := llm.DefaultRetryPolicy()
	custom.Network.IntervalMs = 1234
	rt.PublishConfig(RuntimeConfig{RetryPolicy: custom})
	if got := rt.RetryPolicy().Network.IntervalMs; got != 1234 {
		t.Fatalf("PublishConfig 未生效：got=%d want=1234", got)
	}
}

func TestRuntimeStartupDispatchBufferFlushesFIFOOnBind(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	defer rt.Close(time.Second, nil, nil)

	var order []int
	rt.Dispatch(func() { order = append(order, 1) })
	rt.Dispatch(func() { order = append(order, 2) })
	rt.Dispatch(func() { order = append(order, 3) })
	if len(order) != 0 {
		t.Fatalf("BindDispatch 前不应直接执行回调，got=%v", order)
	}

	rt.BindDispatch(func(fn func()) { fn() })
	if !slices.Equal(order, []int{1, 2, 3}) {
		t.Fatalf("BindDispatch 应按 FIFO 冲刷启动期回调，got=%v want=[1 2 3]", order)
	}
}

func TestRuntimeCloseUnbindsDispatchBeforeDrainingWritersNoABBADeadlock(t *testing.T) {
	// 构造一个已停止消费的无缓冲通道调度器：若 Close 未先解绑 dispatch，DBWriter 回调调用 Dispatch 将永久阻塞。
	unpumped := make(chan func())
	rt := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		Dispatch: func(fn func()) {
			unpumped <- fn
		},
	})

	gate := make(chan struct{})
	rt.Data.DBWriter.Submit(func() {
		<-gate
		rt.Dispatch(func() {})
	})

	done := make(chan struct{})
	go func() {
		rt.Close(500*time.Millisecond, func() { close(gate) }, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Runtime.Close 在通道型调度器停泵后发生 ABBA 死锁")
	}
	if rt.HasDispatch() {
		t.Fatal("Runtime.Close 后 HasDispatch 必须为 false")
	}
}

func TestRuntimeCallUIExecutesAndUnblocksOnClose(t *testing.T) {
	// 1. 未绑定调度器时同步内联执行。
	rtSync := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	defer rtSync.Close(time.Second, nil, nil)
	ran := false
	if !rtSync.CallUI(context.Background(), func() { ran = true }) || !ran {
		t.Fatal("未绑定调度器时 CallUI 应同步内联执行")
	}

	// 2. 绑定异步主线程泵时同步等待执行完成。
	ch := make(chan func(), 4)
	rtAsync := NewRuntime(RuntimeOptions{
		DataDir:  t.TempDir(),
		Dispatch: func(fn func()) { ch <- fn },
	})
	stopPump := make(chan struct{})
	go func() {
		for {
			select {
			case fn := <-ch:
				fn()
			case <-stopPump:
				return
			}
		}
	}()
	gotVal := 0
	if !rtAsync.CallUI(context.Background(), func() { gotVal = 42 }) || gotVal != 42 {
		t.Fatalf("绑定调度器时 CallUI 应等待主线程回调完成，got=%d", gotVal)
	}
	close(stopPump)

	// 3. 停泵后 CallUI 在 Runtime.Close 时立即解除阻塞返回 false。
	resCh := make(chan bool, 1)
	go func() {
		resCh <- rtAsync.CallUI(context.Background(), func() {})
	}()
	rtAsync.Close(500*time.Millisecond, nil, nil)
	select {
	case ok := <-resCh:
		if ok {
			t.Fatal("Runtime.Close 取消后 CallUI 应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Runtime.Close 后 CallUI 未及时解除阻塞")
	}
}

func TestRuntimeCallUICancelPreventsLateExecution(t *testing.T) {
	ch := make(chan func(), 4)
	rt := NewRuntime(RuntimeOptions{
		DataDir:  t.TempDir(),
		Dispatch: func(fn func()) { ch <- fn },
	})
	defer rt.Close(time.Second, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	ran := false
	resCh := make(chan bool, 1)
	go func() {
		resCh <- rt.CallUI(ctx, func() { ran = true })
	}()

	var queued func()
	select {
	case queued = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("CallUI 未将回调投递至调度队列")
	}
	cancel()
	select {
	case ok := <-resCh:
		if ok {
			t.Fatal("ctx 取消时 CallUI 应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 CallUI 发生阻塞")
	}
	// 恢复 UI 消费后，已取消的闭包不得执行，也不得写调用方栈变量。
	queued()
	if ran {
		t.Fatal("已取消的 CallUI 闭包在 UI 恢复消费后仍被执行")
	}
}

func TestRuntimeCallUICancelBeforeWorkerWakePreventsLateExecution(t *testing.T) {
	ch := make(chan func(), 4)
	rt := NewRuntime(RuntimeOptions{
		DataDir:  t.TempDir(),
		Dispatch: func(fn func()) { ch <- fn },
	})
	defer rt.Close(time.Second, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	ran := false
	resCh := make(chan bool, 1)
	go func() {
		resCh <- rt.CallUI(ctx, func() { ran = true })
	}()

	var queued func()
	select {
	case queued = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("CallUI 未将回调投递至调度队列")
	}
	// 主线程取消后不等待后台协程唤醒，立刻消费队列中的回调，仍不得执行 fn。
	cancel()
	queued()
	if ran {
		t.Fatal("ctx 已取消时主线程先于后台唤醒消费回调，CallUI 仍误执行了闭包")
	}
	select {
	case ok := <-resCh:
		if ok {
			t.Fatal("ctx 已取消且闭包未执行时 CallUI 应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 CallUI 未及时返回")
	}
}

func TestRuntimeCallUICloseBeforeWorkerWakePreventsLateExecution(t *testing.T) {
	ch := make(chan func(), 4)
	rt := NewRuntime(RuntimeOptions{
		DataDir:  t.TempDir(),
		Dispatch: func(fn func()) { ch <- fn },
	})
	defer rt.Close(time.Second, nil, nil)

	ran := false
	resCh := make(chan bool, 1)
	go func() {
		resCh <- rt.CallUI(context.Background(), func() { ran = true })
	}()

	var queued func()
	select {
	case queued = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("CallUI 未将回调投递至调度队列")
	}
	// 仅关闭 UIDispatcher（模拟 Runtime.Close Step 1 尚未取消 LifeCtx 的窗口）后立刻消费队列回调，仍不得执行 fn。
	rt.UI.Close()
	queued()
	if ran {
		t.Fatal("UIDispatcher 已关闭但 LifeCtx 尚未取消时，主线程先于后台唤醒消费回调仍误执行了闭包")
	}
	select {
	case ok := <-resCh:
		if ok {
			t.Fatal("UIDispatcher 已关闭且闭包未执行时 CallUI 应返回 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UIDispatcher 关闭后 CallUI 未及时返回")
	}
}

func TestRuntimeExpectAsyncDispatchBuffersStartupAndDropsAfterClose(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	rt.ExpectAsyncDispatch()

	var order []int
	rt.PostUI(func() { order = append(order, 1) })
	callDone := make(chan bool, 1)
	go func() {
		callDone <- rt.CallUI(context.Background(), func() { order = append(order, 2) })
	}()

	// 绑定真窗口前，PostUI 与 CallUI 必须进入启动缓冲而非在后台线程内联执行。
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		rt.UI.dispatchMu.Lock()
		n := len(rt.UI.pending)
		rt.UI.dispatchMu.Unlock()
		if n == 2 {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("等待启动缓冲入队超时，got=%d", n)
		}
	}
	if len(order) != 0 {
		t.Fatalf("ExpectAsyncDispatch 模式下 BindDispatch 前不应内联执行，got=%v", order)
	}

	rt.BindDispatch(func(fn func()) { fn() })
	select {
	case ok := <-callDone:
		if !ok {
			t.Fatal("BindDispatch 回放后 CallUI 应返回 true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BindDispatch 回放后 CallUI 未解除阻塞")
	}
	if !slices.Equal(order, []int{1, 2}) {
		t.Fatalf("BindDispatch 应按 FIFO 回放启动期 PostUI 与 CallUI，got=%v", order)
	}

	// Close 后 PostUI 与 CallUI 均不得在后台线程内联执行。
	rt.Close(time.Second, nil, nil)
	afterCloseRan := false
	rt.PostUI(func() { afterCloseRan = true })
	if rt.CallUI(context.Background(), func() { afterCloseRan = true }) {
		t.Fatal("Runtime.Close 后 CallUI 必须返回 false")
	}
	if afterCloseRan {
		t.Fatal("Runtime.Close 后 PostUI/CallUI 不得内联执行")
	}
}

func TestBuildRuntimeConfigPluginEnabledSnapshot(t *testing.T) {
	alphaEnabled := true
	p := Preferences{
		Plugins: map[string]prefs.PluginPref{
			" plume.alpha ": {Enabled: &alphaEnabled},
			"plume.beta":    {Enabled: BoolPtr(false)},
			"plume.nil":     {Enabled: nil},
			"   ":           {Enabled: BoolPtr(true)},
		},
	}
	rt := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: BuildRuntimeConfig(p),
	})
	defer rt.Close(time.Second, nil, nil)

	snap := rt.Config()
	if !snap.IsPluginEnabled("plume.alpha", false) || !snap.IsPluginEnabled("  plume.alpha  ", false) {
		t.Fatal("BuildRuntimeConfig 应对键修剪空格并保留显式 true")
	}
	if snap.IsPluginEnabled("plume.beta", true) {
		t.Fatal("BuildRuntimeConfig 应保留显式 false")
	}
	if !snap.IsPluginEnabled("plume.nil", true) || snap.IsPluginEnabled("plume.nil", false) {
		t.Fatal("Enabled 为 nil 时应回退 defaultEnabled")
	}
	if !snap.IsPluginEnabled("plume.missing", true) || snap.IsPluginEnabled("plume.missing", false) {
		t.Fatal("未记录插件时应回退 defaultEnabled")
	}
	if snap.IsPluginEnabled("   ", false) {
		t.Fatal("空键条目不应写入只读快照")
	}

	// 主线程后续修改原 Preferences.Plugins 与指针值不得影响已发布快照。
	alphaEnabled = false
	p.SetPluginEnabled("plume.beta", true)
	p.SetPluginEnabled("plume.added", true)
	delete(p.Plugins, " plume.alpha ")

	afterMutate := rt.Config()
	if !afterMutate.IsPluginEnabled("plume.alpha", false) {
		t.Fatal("修改原指针与 map 不得影响已发布快照中的 alpha 状态")
	}
	if afterMutate.IsPluginEnabled("plume.beta", true) {
		t.Fatal("修改原 Preferences.Plugins 不得影响已发布快照中的 beta 状态")
	}
	if afterMutate.IsPluginEnabled("plume.added", false) {
		t.Fatal("新增到原 Preferences.Plugins 的条目不得泄露到旧快照")
	}

	// SyncRuntimeConfig 发布新快照后，后台可读到最新偏好。
	a := &App{RT: rt, Prefs: p}
	a.SyncRuntimeConfig()
	synced := rt.Config()
	if !synced.IsPluginEnabled("plume.beta", false) || !synced.IsPluginEnabled("plume.added", false) {
		t.Fatal("SyncRuntimeConfig 应发布主线程最新插件启停状态")
	}
}

func TestUIDispatcherEvictsPendingCallUIWakesAndReturnsFalse(t *testing.T) {
	rt := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	defer rt.Close(time.Second, nil, nil)
	rt.ExpectAsyncDispatch()

	var evictedRan atomic.Bool
	resCh := make(chan bool, 1)
	go func() {
		resCh <- rt.CallUI(context.Background(), func() { evictedRan.Store(true) })
	}()

	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		rt.UI.dispatchMu.Lock()
		n := len(rt.UI.pending)
		rt.UI.dispatchMu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("等待 CallUI 入启动缓冲超时，got=%d", n)
		}
	}

	var postCount atomic.Int32
	for range maxPendingStartupDispatches {
		rt.PostUI(func() { postCount.Add(1) })
	}

	select {
	case ok := <-resCh:
		if ok {
			t.Fatal("启动队列满额淘汰 CallUI 时必须返回 false，不得误报 true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("启动队列满额淘汰 CallUI 时未立即唤醒等待方")
	}

	rt.BindDispatch(func(fn func()) { fn() })
	if evictedRan.Load() {
		t.Fatal("被淘汰的 CallUI 回调在 BindDispatch 后不得执行")
	}
	if got := postCount.Load(); got != maxPendingStartupDispatches {
		t.Fatalf("剩余启动队列回调应全部回放，got=%d want=%d", got, maxPendingStartupDispatches)
	}
}
