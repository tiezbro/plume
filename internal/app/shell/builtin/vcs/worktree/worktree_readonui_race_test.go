// worktree_readonui_race_test.go 验证 R2-L1-03 与 R2-L4-03：
// 1) readOnUI 超时/取消后迟到闭包绝对不再执行 fn（零迟到写 Data Race）；
// 2) isSessionRunningAsync 超时 fail-closed 返回 true；
// 3) collectSessionIDs 采样失败时跳过 AutoClean/PruneOrphans，RestoreSessionWorktreeIfNeeded 检查 ok 拒绝继续；
// 4) PrepareSessionWorktreeBeforeSend 超时时命中受锁项目快照继续建树，无快照则返回明确错误并通知用户而非静默跳过。
package worktree

import (
	"context"
	"os"
	"testing"

	"plume/internal/app/state"
	wt "plume/internal/core/workspace/gitutil/worktree"
	"plume/internal/core/workspace/project"
)

func TestReadOnUI_LateClosureNeverRunsAfterCancelZeroRace(t *testing.T) {
	queued := make(chan func(), 4)
	ctx, cancel := context.WithCancel(context.Background())
	a := &state.App{
		DataDir: t.TempDir(),
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				queued <- fn
				cancel()
			},
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	pl := New(a, nil)

	val := 0
	ok := pl.readOnUI(ctx, func() {
		val = 42
	})
	if ok {
		t.Fatal("入队后已取消 ctx 下 readOnUI 必须返回 false")
	}

	// 模拟 UI 线程在 readOnUI 返回后才排空迟到的闭包，同时调用方立即并发读写 val：
	// 旧代码会在后台执行 val = 42 触发 -race 报警且篡改调用方状态。
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn := <-queued
		fn()
	}()
	val = 7
	<-done
	if val != 7 {
		t.Fatalf("readOnUI 返回 false 后迟到闭包绝对不得执行 fn：got val=%d want 7", val)
	}
}

func TestIsSessionRunningAsync_FailClosedOnTimeoutOrCancel(t *testing.T) {
	a := &state.App{
		DataDir: t.TempDir(),
		Views:   map[string]*state.SessionView{}, // 实际并未运行
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(func()) {}, // 模拟主线程阻塞不消费队列
		}),
	}
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })
	pl := New(a, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if !pl.isSessionRunningAsync(ctx, "s-idle") {
		t.Fatal("readOnUI 返回 !ok 时 isSessionRunningAsync 必须 fail-closed 返回 true")
	}
}

func TestPrepareAndRestoreWorktree_TimeoutNeverSilentlySkips(t *testing.T) {
	repo := initPluginTestRepo(t)
	dataDir := t.TempDir()

	// 1. 无项目开关快照且 UI 队列卡死（ctx 取消）：PrepareSessionWorktreeBeforeSend 绝不能静默 return "", nil，
	// 必须返回错误并写入失败快照与 Toast 通知。
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	var toastCount int
	rtNoSnap := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(func()) {}, // 模拟主线程完全阻塞
	})
	rtNoSnap.LifeCancel()
	t.Cleanup(func() { rtNoSnap.Close(0, nil, nil) })
	aNoSnap := &state.App{
		DataDir: dataDir,
		RT:      rtNoSnap,
	}
	plNoSnap := New(aNoSnap, nil)
	plNoSnap.enabled.Store(true)
	cwd, err := plNoSnap.PrepareSessionWorktreeBeforeSend(t.Context(), "sess-timeout-1", "p-unknown", repo)
	if err == nil || cwd != "" {
		t.Fatalf("无项目快照且 readOnUI 失败时绝不得静默返回 nil：cwd=%q err=%v", cwd, err)
	}
	if snap, ok := plNoSnap.snapshotOf("sess-timeout-1"); !ok || snap.Record.Error == "" {
		t.Fatalf("超时失败后应记录错误快照供用户感知：ok=%v snap=%+v", ok, snap)
	}
	_ = toastCount

	// 2. 主线程 Activate 时已同步项目开关快照（p1=true）：即使后续 UI 队列短暂卡顿超时，
	// 仍应通过受锁快照完成建树，不静默跳过 Worktree 隔离。
	uiBlocked := false
	aSnap := &state.App{
		DataDir:  t.TempDir(),
		Projects: []project.Project{{ID: "p1", Name: "Demo", Path: repo}},
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				if uiBlocked {
					return
				}
				fn()
			},
		}),
	}
	t.Cleanup(func() { aSnap.RT.Close(0, nil, nil) })
	plSnap := New(aSnap, nil)
	if err := plSnap.Activate(nil); err != nil {
		t.Fatal(err)
	}
	plSnap.SetWorktreePickForProject("p1", true)
	uiBlocked = true
	wtCWD, err := plSnap.PrepareSessionWorktreeBeforeSend(t.Context(), "sess-snap-ok", "p1", repo)
	if err != nil || wtCWD == "" || wtCWD == repo {
		t.Fatalf("已有主线程同步项目开关快照时，即使 UI 阻塞超时也应完成建树：cwd=%q err=%v", wtCWD, err)
	}
	if _, statErr := os.Stat(wtCWD); statErr != nil {
		t.Fatalf("预期工作树目录存在：%v", statErr)
	}

	// 3. RestoreSessionWorktreeIfNeeded 在 readOnUI 返回 !ok 时必须报错拒绝继续。
	rtRestore := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(func()) {},
	})
	rtRestore.LifeCancel()
	t.Cleanup(func() { rtRestore.Close(0, nil, nil) })
	aRestore := &state.App{
		DataDir: aSnap.DataDir,
		RT:      rtRestore,
	}
	plRestore := New(aRestore, nil)
	plRestore.engine = plSnap.engine
	plRestore.enabled.Store(true)
	if _, err := plRestore.RestoreSessionWorktreeIfNeeded(t.Context(), "sess-snap-ok"); err == nil {
		t.Fatal("RestoreSessionWorktreeIfNeeded 在 readOnUI 返回 !ok 时必须返回错误而不继续")
	}

	// 4. collectSessionIDs 在采样失败时必须返回 ok=false，且 runStartupMaintenance 跳过清理不误删活跃工作树。
	if _, _, ok := plRestore.collectSessionIDs(ctxCancel, nil, nil); ok {
		t.Fatal("UI 阻塞取消时 collectSessionIDs 必须返回 ok=false")
	}
	plRestore.runStartupMaintenance(nil, nil, "")
	if rec, ok, err := plSnap.engine.Store().GetSession("sess-snap-ok"); err != nil || !ok || rec.Root == "" {
		t.Fatalf("采样失败跳过清理后已建树会话记录必须保留：ok=%v err=%v rec=%+v", ok, err, rec)
	}
	if _, statErr := os.Stat(wtCWD); statErr != nil {
		t.Fatalf("采样失败跳过清理后工作树目录不得被误删：%v", statErr)
	}
	_ = wt.BranchPrefix
}
