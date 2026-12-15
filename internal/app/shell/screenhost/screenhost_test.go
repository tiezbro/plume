package screenhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/platform/screencap"
	"plume/internal/plugin/runtime/capext"
)

type fakeBinder struct {
	mu       sync.Mutex
	handlers map[string]func()
	failAcc  string
}

func newFakeBinder() *fakeBinder {
	return &fakeBinder{handlers: map[string]func(){}}
}

func (f *fakeBinder) Register(acc string, fn func()) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAcc == acc {
		return errors.New("hotkey already taken")
	}
	f.handlers[acc] = fn
	return nil
}

func (f *fakeBinder) Unregister(acc string) {
	f.mu.Lock()
	delete(f.handlers, acc)
	f.mu.Unlock()
}

func (f *fakeBinder) trigger(acc string) {
	f.mu.Lock()
	fn := f.handlers[acc]
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

type fakeWin struct {
	mu       sync.Mutex
	closed   bool
	onClosed []func()
}

func (w *fakeWin) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	cbs := append([]func(){}, w.onClosed...)
	w.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}
func (w *fakeWin) Focus() {}
func (w *fakeWin) OnClosed(fn func()) func() {
	w.mu.Lock()
	w.onClosed = append(w.onClosed, fn)
	w.mu.Unlock()
	return func() {}
}

func TestShortcutsSuspendConflictAndPluginCleanup(t *testing.T) {
	binder := newFakeBinder()
	var triggered []pluginapi.ShortcutTriggeredEvent
	svc := New(Config{
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, ev pluginapi.ShortcutTriggeredEvent) {
			triggered = append(triggered, ev)
		},
		IssueGesture: func(pluginID, actionID string) string {
			return pluginID + ":" + actionID
		},
	})
	ctx := context.Background()

	st, err := svc.RegisterShortcut(ctx, "com.plumeai.screenshot", "capture", "option + a", 1)
	if err != nil || !st.Registered || st.Accelerator != "Alt+A" {
		t.Fatalf("RegisterShortcut failed: st=%+v err=%v", st, err)
	}
	// 跨插件抢占同一组合键应返回冲突。
	st2, err := svc.RegisterShortcut(ctx, "com.other.plugin", "capture", "Alt+A", 1)
	if err != nil || !st2.Conflict || st2.Registered {
		t.Fatalf("expected cross-plugin conflict, got st=%+v err=%v", st2, err)
	}

	binder.trigger("Alt+A")
	if len(triggered) != 1 || triggered[0].ID != "capture" || triggered[0].GestureToken == "" {
		t.Fatalf("unexpected trigger events: %+v", triggered)
	}

	// 引导期挂起后，原热键解绑；恢复后自动重绑。
	svc.SetShortcutsSuspended(true)
	binder.trigger("Alt+A")
	if len(triggered) != 1 {
		t.Fatal("suspended shortcut must not fire")
	}
	svc.SetShortcutsSuspended(false)
	binder.trigger("Alt+A")
	if len(triggered) != 2 {
		t.Fatalf("expected shortcut to re-fire after resume, got %d", len(triggered))
	}

	// 停用插件自动清理热键。
	svc.ClosePlugin("com.plumeai.screenshot")
	binder.trigger("Alt+A")
	if len(triggered) != 2 {
		t.Fatal("shortcut must be unregistered after ClosePlugin")
	}
}

func TestScreenHostGestureIssuerNeverFabricatesTokens(t *testing.T) {
	binder := newFakeBinder()
	var gotEvents []pluginapi.ShortcutTriggeredEvent
	noIssuer := New(Config{
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, ev pluginapi.ShortcutTriggeredEvent) {
			gotEvents = append(gotEvents, ev)
		},
	})
	if st, err := noIssuer.RegisterShortcut(context.Background(), "com.plumeai.screenshot", "capture", "Alt+B", 1); err != nil || !st.Registered {
		t.Fatalf("RegisterShortcut failed: st=%+v err=%v", st, err)
	}
	binder.trigger("Alt+B")
	if len(gotEvents) != 1 || gotEvents[0].GestureToken != "" {
		t.Fatalf("without IssueGesture, screenhost must not fabricate a fake token, got %+v", gotEvents)
	}

	var issued []string
	winCreated := make(chan struct{}, 1)
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	withIssuer := New(Config{
		PermissionAllowedFn: func() bool { return true },
		SaveMedia:           func(_ context.Context, _ string, _ []byte) (string, error) { return "media://_screencap/1.png", nil },
		CaptureScreenFn: func(context.Context) (*screencap.CaptureResult, error) {
			return &screencap.CaptureResult{Image: img, Bounds: img.Bounds(), Scale: 1}, nil
		},
		WindowFactory: func(mygo.WindowOptions) WindowHandle {
			winCreated <- struct{}{}
			return &fakeWin{}
		},
		IssueGesture: func(pluginID, actionID string) string {
			issued = append(issued, pluginID+":"+actionID)
			return "0123456789abcdef0123456789abcdef"
		},
	})
	doneCh := make(chan capext.CaptureInteractiveResult, 1)
	go func() {
		res, err := withIssuer.CaptureInteractive(context.Background(), "com.plumeai.screenshot", capext.CaptureInteractiveRequest{})
		if err != nil {
			t.Errorf("CaptureInteractive error: %v", err)
		}
		doneCh <- res
	}()
	<-winCreated
	withIssuer.closeCaptureWindow(captureOutcome{action: "copy", png: []byte{1, 2, 3}, width: 16, height: 16})
	res := <-doneCh
	if res.GestureToken != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("CaptureInteractive GestureToken = %q, want issued token", res.GestureToken)
	}
	if len(issued) != 1 || issued[0] != "com.plumeai.screenshot:capture:copy" {
		t.Fatalf("unexpected IssueGesture calls: %+v", issued)
	}
}

func TestExportAllowlistAndPinIsolation(t *testing.T) {
	dataDir := t.TempDir()
	allowedDir := t.TempDir()
	unauthDir := t.TempDir()

	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	pngBytes := buf.Bytes()

	var wins []*fakeWin
	svc := New(Config{
		DataDir: dataDir,
		ReadMedia: func(_ context.Context, ref string) (string, []byte, error) {
			if ref != "media://s/shot.png" {
				return "", nil, os.ErrNotExist
			}
			return "image/png", pngBytes, nil
		},
		WindowFactory: func(_ mygo.WindowOptions) WindowHandle {
			w := &fakeWin{}
			wins = append(wins, w)
			return w
		},
	})
	ctx := context.Background()

	// 未授权目录必须拒绝。
	if _, err := svc.ExportMediaFile(ctx, "com.plumeai.screenshot", "media://s/shot.png", unauthDir, "a.png"); err == nil {
		t.Fatal("expected unauthorized dir export to fail")
	}
	// 授权后允许导出且重启后从持久化文件恢复。
	if err := svc.AllowExportDir("com.plumeai.screenshot", allowedDir); err != nil {
		t.Fatalf("AllowExportDir: %v", err)
	}
	res, err := svc.ExportMediaFile(ctx, "com.plumeai.screenshot", "media://s/shot.png", allowedDir, "../evil.png")
	if err != nil {
		t.Fatalf("ExportMediaFile authorized: %v", err)
	}
	if filepath.Dir(res.Path) != allowedDir && filepath.Base(res.Path) != "evil.png" {
		t.Fatalf("unexpected export path: %q", res.Path)
	}

	// 新实例读取持久化的 plugin-export-dirs.json 也应放行。
	svc2 := New(Config{
		DataDir: dataDir,
		ReadMedia: func(_ context.Context, _ string) (string, []byte, error) {
			return "image/png", pngBytes, nil
		},
	})
	if _, err := svc2.ExportMediaFile(ctx, "com.plumeai.screenshot", "media://s/shot.png", allowedDir, "b.png"); err != nil {
		t.Fatalf("persisted export dir should remain authorized: %v", err)
	}

	// 受控字节导出：未授权目录拒绝、危险扩展名拒绝、已授权目录写入 .csv 并剥离路径穿越。
	csvBytes := []byte("id,cost\n1,0.42\n")
	if _, err := svc.ExportFileBytes(ctx, "com.plumeai.screenshot", unauthDir, "usage.csv", csvBytes); err == nil {
		t.Fatal("expected unauthorized dir csv export to fail")
	}
	if _, err := svc.ExportFileBytes(ctx, "com.plumeai.screenshot", allowedDir, "evil.sh", csvBytes); err == nil {
		t.Fatal("expected disallowed .sh export extension to fail")
	}
	csvRes, err := svc.ExportFileBytes(ctx, "com.plumeai.screenshot", allowedDir, "../plume-usage.csv", csvBytes)
	if err != nil {
		t.Fatalf("ExportFileBytes authorized csv failed: %v", err)
	}
	if filepath.Base(csvRes.Path) != "plume-usage.csv" || csvRes.Size != int64(len(csvBytes)) {
		t.Fatalf("unexpected csv export result: %+v", csvRes)
	}
	if got, rerr := os.ReadFile(csvRes.Path); rerr != nil || string(got) != string(csvBytes) {
		t.Fatalf("exported csv mismatch: got=%q err=%v", got, rerr)
	}

	// Pin 归属隔离与 ClosePlugin 自动关闭。
	pinID, err := svc.OpenPin(ctx, "com.plumeai.screenshot", capext.ScreenPinOpenRequest{
		MediaRef: "media://s/shot.png", X: 10, Y: 20, Width: 100, Height: 80,
	})
	if err != nil || pinID == "" || len(wins) != 1 {
		t.Fatalf("OpenPin failed: id=%q wins=%d err=%v", pinID, len(wins), err)
	}
	if err := svc.ClosePin(ctx, "com.other.plugin", pinID); err == nil {
		t.Fatal("expected cross-plugin ClosePin to fail")
	}
	svc.ClosePlugin("com.plumeai.screenshot")
	if !wins[0].closed {
		t.Fatal("expected pin window to close on ClosePlugin")
	}
}

// fakeMainLoop 模拟 MyGo 单线程事件循环，供测试复现 onMain 同步切主线程与 PostUI 异步排队的真实行为。
type fakeMainLoop struct {
	mu     sync.Mutex
	queue  []func()
	notify chan struct{}
	stop   chan struct{}
	done   chan struct{}
}

func newFakeMainLoop() *fakeMainLoop {
	l := &fakeMainLoop{
		notify: make(chan struct{}, 1),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go l.pump()
	return l
}

func (l *fakeMainLoop) pump() {
	defer close(l.done)
	for {
		for {
			l.mu.Lock()
			if len(l.queue) == 0 {
				l.mu.Unlock()
				break
			}
			fn := l.queue[0]
			l.queue = l.queue[1:]
			l.mu.Unlock()
			l.runFakeMainTask(fn)
		}
		select {
		case <-l.notify:
		case <-l.stop:
			return
		}
	}
}

// runFakeMainTask 作为主线程栈帧标记，用于辨别调用是否已在模拟主线程执行。
func (l *fakeMainLoop) runFakeMainTask(fn func()) {
	if fn != nil {
		fn()
	}
}

func isOnFakeMainLoop() bool {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		f, more := frames.Next()
		if strings.Contains(f.Function, "runFakeMainTask") {
			return true
		}
		if !more {
			break
		}
	}
	return false
}

func (l *fakeMainLoop) post(fn func()) {
	l.mu.Lock()
	l.queue = append(l.queue, fn)
	l.mu.Unlock()
	select {
	case l.notify <- struct{}{}:
	default:
	}
}

func (l *fakeMainLoop) onMain(fn func()) {
	if isOnFakeMainLoop() {
		fn()
		return
	}
	done := make(chan struct{})
	l.post(func() {
		defer close(done)
		fn()
	})
	<-done
}

func (l *fakeMainLoop) flush() {
	done := make(chan struct{})
	l.post(func() { close(done) })
	<-done
}

func (l *fakeMainLoop) close() {
	close(l.stop)
	<-l.done
}

// mainSyncBinder 模拟 mygo.GlobalShortcut：非主线程调用会通过 onMain 同步等待主线程执行。
type mainSyncBinder struct {
	loop         *fakeMainLoop
	mu           sync.Mutex
	handlers     map[string]func()
	offMainCalls atomic.Int32
}

func (b *mainSyncBinder) Register(acc string, fn func()) error {
	if !isOnFakeMainLoop() {
		b.offMainCalls.Add(1)
	}
	b.loop.onMain(func() {
		b.mu.Lock()
		b.handlers[acc] = fn
		b.mu.Unlock()
	})
	return nil
}

func (b *mainSyncBinder) Unregister(acc string) {
	if !isOnFakeMainLoop() {
		b.offMainCalls.Add(1)
	}
	b.loop.onMain(func() {
		b.mu.Lock()
		delete(b.handlers, acc)
		b.mu.Unlock()
	})
}

func (b *mainSyncBinder) trigger(acc string) {
	b.mu.Lock()
	fn := b.handlers[acc]
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func TestShortcutsConcurrentRegisterAndMainThreadSuspendNoDeadlock(t *testing.T) {
	loop := newFakeMainLoop()
	defer loop.close()

	binder := &mainSyncBinder{
		loop:     loop,
		handlers: map[string]func(){},
	}
	var triggered atomic.Int32
	svc := New(Config{
		PostUI:       loop.post,
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, _ pluginapi.ShortcutTriggeredEvent) {
			triggered.Add(1)
		},
	})

	ctx := context.Background()
	const rounds = 40
	done := make(chan error, 3)

	// 后台插件 RPC 协程高频注册/替换/注销快捷键。
	go func() {
		for i := range rounds {
			acc := "Alt+A"
			if i%2 == 1 {
				acc = "Alt+B"
			}
			if _, err := svc.RegisterShortcut(ctx, "com.test.shot", "capture", acc, 1); err != nil {
				done <- err
				return
			}
			if i%5 == 0 {
				if err := svc.UnregisterShortcut(ctx, "com.test.shot", "capture", 1); err != nil {
					done <- err
					return
				}
			}
		}
		done <- nil
	}()

	// 另一后台协程并发查询 ShortcutStatus，验证 RLock 无数据竞态。
	go func() {
		for range rounds * 2 {
			if _, err := svc.ShortcutStatus(ctx, "com.test.shot", "capture"); err != nil {
				done <- err
				return
			}
			runtime.Gosched()
		}
		done <- nil
	}()

	// 主线程并发高频挂起/恢复快捷键（模拟引导页开关触发）。
	go func() {
		for i := range rounds {
			suspended := i%2 == 0
			stepDone := make(chan struct{})
			loop.post(func() {
				svc.SetShortcutsSuspended(suspended)
				close(stepDone)
			})
			<-stepDone
		}
		done <- nil
	}()

	deadline := time.After(5 * time.Second)
	for range 3 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("concurrent shortcut operation failed: %v", err)
			}
		case <-deadline:
			t.Fatal("deadlock detected between background RegisterShortcut and main-thread SetShortcutsSuspended")
		}
	}

	// 恢复非挂起态并确认最终热键可用，且全部 HotkeyBinder 调用均已收敛在主线程。
	loop.onMain(func() { svc.SetShortcutsSuspended(false) })
	loop.flush()
	if got := binder.offMainCalls.Load(); got != 0 {
		t.Fatalf("expected all HotkeyBinder calls on main thread, got %d off-main calls", got)
	}
	st, err := svc.RegisterShortcut(ctx, "com.test.shot", "capture", "Alt+C", 1)
	if err != nil || !st.Registered || st.Accelerator != "Alt+C" {
		t.Fatalf("final RegisterShortcut failed: st=%+v err=%v", st, err)
	}
	binder.trigger("Alt+C")
	if triggered.Load() == 0 {
		t.Fatal("expected final registered shortcut to trigger")
	}
}

func TestShortcutsMainThreadSyncReleaseNoDeadlockAndGenIsolation(t *testing.T) {
	loop := newFakeMainLoop()
	defer loop.close()

	binder := &mainSyncBinder{
		loop:     loop,
		handlers: map[string]func(){},
	}
	var triggered atomic.Int32
	svc := New(Config{
		PostUI:       loop.post,
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, _ pluginapi.ShortcutTriggeredEvent) {
			triggered.Add(1)
		},
	})

	ctx := context.Background()
	const (
		pid  = "com.plumeai.screenshot"
		sid  = "capture"
		gen1 = uint64(1)
		gen2 = uint64(2)
	)

	// 1. gen1 注册热键后，在模拟 UI 主线程回调中直接同步调用 ReleaseShortcut（模拟停用插件触发 lease.Revoke），
	// 严禁发生主线程自锁，且在主循环下一拍完成后必须彻底解绑。
	st, err := svc.RegisterShortcut(ctx, pid, sid, "Alt+A", gen1)
	if err != nil || !st.Registered || st.Accelerator != "Alt+A" {
		t.Fatalf("gen1 RegisterShortcut failed: st=%+v err=%v", st, err)
	}
	binder.trigger("Alt+A")
	if triggered.Load() != 1 {
		t.Fatalf("expected gen1 shortcut to trigger once, got %d", triggered.Load())
	}

	releaseDone := make(chan struct{})
	loop.post(func() {
		svc.ReleaseShortcut(pid, sid, gen1)
		close(releaseDone)
	})
	select {
	case <-releaseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock detected when ReleaseShortcut is called synchronously on UI main thread")
	}
	loop.flush()

	statusAfter, err := svc.ShortcutStatus(ctx, pid, sid)
	if err != nil || statusAfter.Registered {
		t.Fatalf("expected gen1 shortcut released after main-thread flush, got st=%+v err=%v", statusAfter, err)
	}
	binder.trigger("Alt+A")
	if triggered.Load() != 1 {
		t.Fatalf("released gen1 shortcut must not fire, got %d triggers", triggered.Load())
	}

	// 2. gen2 接管同名热键后，在模拟主线程回调中同步调用旧代 ReleaseShortcut(..., gen1) 绝不误删 gen2 热键。
	if _, err := svc.RegisterShortcut(ctx, pid, sid, "Alt+A", gen1); err != nil {
		t.Fatalf("re-register gen1 failed: %v", err)
	}
	st2, err := svc.RegisterShortcut(ctx, pid, sid, "Alt+B", gen2)
	if err != nil || !st2.Registered || st2.Accelerator != "Alt+B" {
		t.Fatalf("gen2 takeover RegisterShortcut failed: st=%+v err=%v", st2, err)
	}

	staleReleaseDone := make(chan struct{})
	loop.post(func() {
		svc.ReleaseShortcut(pid, sid, gen1)
		close(staleReleaseDone)
	})
	select {
	case <-staleReleaseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock detected during stale gen1 main-thread ReleaseShortcut")
	}
	loop.flush()

	statusGen2, err := svc.ShortcutStatus(ctx, pid, sid)
	if err != nil || !statusGen2.Registered || statusGen2.Accelerator != "Alt+B" {
		t.Fatalf("stale gen1 ReleaseShortcut must preserve gen2 shortcut Alt+B, got st=%+v err=%v", statusGen2, err)
	}
	binder.trigger("Alt+A")
	if triggered.Load() != 1 {
		t.Fatalf("old gen1 accelerator Alt+A must stay unbound, got %d triggers", triggered.Load())
	}
	binder.trigger("Alt+B")
	if triggered.Load() != 2 {
		t.Fatalf("gen2 accelerator Alt+B must still fire after stale gen1 release, got %d triggers", triggered.Load())
	}

	// 3. 主线程同步释放 gen2 后解绑，且全过程 HotkeyBinder 调用均收敛在主线程。
	gen2ReleaseDone := make(chan struct{})
	loop.post(func() {
		svc.ReleaseShortcut(pid, sid, gen2)
		close(gen2ReleaseDone)
	})
	select {
	case <-gen2ReleaseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock detected during gen2 main-thread ReleaseShortcut")
	}
	loop.flush()

	statusFinal, err := svc.ShortcutStatus(ctx, pid, sid)
	if err != nil || statusFinal.Registered {
		t.Fatalf("expected gen2 shortcut released, got st=%+v err=%v", statusFinal, err)
	}
	if got := binder.offMainCalls.Load(); got != 0 {
		t.Fatalf("expected all HotkeyBinder calls on main thread, got %d off-main calls", got)
	}
}

func TestShortcutsCrossGenConcurrentInterleavingAndReleaseRace(t *testing.T) {
	loop := newFakeMainLoop()
	defer loop.close()

	binder := &mainSyncBinder{
		loop:     loop,
		handlers: map[string]func(){},
	}
	var triggered atomic.Int32
	svc := New(Config{
		PostUI:       loop.post,
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, _ pluginapi.ShortcutTriggeredEvent) {
			triggered.Add(1)
		},
	})

	ctx := context.Background()
	const (
		pid  = "com.plumeai.screenshot"
		sid  = "capture"
		gen1 = uint64(1)
		gen2 = uint64(2)
	)

	// 1. 确定性跨代拦截：gen2 注册后，迟到 gen1 的非空注册、空串注销注册与显式注销全部返回 CodeProcessExited。
	st2, err := svc.RegisterShortcut(ctx, pid, sid, "Alt+2", gen2)
	if err != nil || !st2.Registered || st2.Accelerator != "Alt+2" {
		t.Fatalf("gen2 RegisterShortcut failed: st=%+v err=%v", st2, err)
	}
	assertProcessExited := func(op string, gotErr error) {
		t.Helper()
		var perr *pluginapi.Error
		if !errors.As(gotErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
			t.Fatalf("%s must return CodeProcessExited, got %v", op, gotErr)
		}
	}
	_, err = svc.RegisterShortcut(ctx, pid, sid, "Alt+1", gen1)
	assertProcessExited("late gen1 RegisterShortcut(Alt+1)", err)
	_, err = svc.RegisterShortcut(ctx, pid, sid, "", gen1)
	assertProcessExited("late gen1 RegisterShortcut(empty)", err)
	err = svc.UnregisterShortcut(ctx, pid, sid, gen1)
	assertProcessExited("late gen1 UnregisterShortcut", err)

	binder.trigger("Alt+2")
	if triggered.Load() != 1 {
		t.Fatalf("gen2 shortcut Alt+2 must keep firing after late gen1 calls, got %d", triggered.Load())
	}

	// 2. 跨代并发交错：多协程并发发起 gen1 覆写/空串注销/显式注销/主线程释放与 gen2 刷新，gen2 必须始终完好。
	for round := range 30 {
		var wg sync.WaitGroup
		errCh := make(chan error, 4)
		wg.Add(5)
		go func() {
			defer wg.Done()
			if _, rerr := svc.RegisterShortcut(ctx, pid, sid, "Alt+1", gen1); rerr == nil {
				errCh <- errors.New("stale gen1 RegisterShortcut unexpectedly succeeded")
			}
		}()
		go func() {
			defer wg.Done()
			if _, rerr := svc.RegisterShortcut(ctx, pid, sid, "", gen1); rerr == nil {
				errCh <- errors.New("stale gen1 empty RegisterShortcut unexpectedly succeeded")
			}
		}()
		go func() {
			defer wg.Done()
			if uerr := svc.UnregisterShortcut(ctx, pid, sid, gen1); uerr == nil {
				errCh <- errors.New("stale gen1 UnregisterShortcut unexpectedly succeeded")
			}
		}()
		go func() {
			defer wg.Done()
			stepDone := make(chan struct{})
			loop.post(func() {
				svc.ReleaseShortcut(pid, sid, gen1)
				close(stepDone)
			})
			<-stepDone
		}()
		go func() {
			defer wg.Done()
			if _, rerr := svc.RegisterShortcut(ctx, pid, sid, "Alt+2", gen2); rerr != nil {
				errCh <- rerr
			}
		}()
		wg.Wait()
		close(errCh)
		for cerr := range errCh {
			t.Fatalf("round %d cross-gen race error: %v", round, cerr)
		}
		loop.flush()

		st, stErr := svc.ShortcutStatus(ctx, pid, sid)
		if stErr != nil || !st.Registered || st.Accelerator != "Alt+2" {
			t.Fatalf("round %d gen2 shortcut corrupted: st=%+v err=%v", round, st, stErr)
		}
	}
	beforeTrig := triggered.Load()
	binder.trigger("Alt+2")
	if triggered.Load() != beforeTrig+1 {
		t.Fatal("gen2 shortcut Alt+2 failed to trigger after concurrent cross-gen interleaving")
	}

	// 3. 同代并发交错：gen 并发执行 RegisterShortcut 与 ReleaseShortcut，配合注册后复检补投释放，无竞态且零残留。
	const ephemeralID = "ephemeral"
	for round := range 30 {
		gen := uint64(100 + round)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = svc.RegisterShortcut(ctx, pid, ephemeralID, "Alt+E", gen)
		}()
		go func() {
			defer wg.Done()
			stepDone := make(chan struct{})
			loop.post(func() {
				svc.ReleaseShortcut(pid, ephemeralID, gen)
				close(stepDone)
			})
			<-stepDone
		}()
		wg.Wait()
		// 模拟 capext 注册返回后复检发现租约已撤时补投的非阻塞 ReleaseShortcut。
		svc.ReleaseShortcut(pid, ephemeralID, gen)
		loop.flush()

		st, stErr := svc.ShortcutStatus(ctx, pid, ephemeralID)
		if stErr != nil || st.Registered {
			t.Fatalf("round %d same-gen race leaked shortcut: st=%+v err=%v", round, st, stErr)
		}
	}
	if got := binder.offMainCalls.Load(); got != 0 {
		t.Fatalf("expected all HotkeyBinder calls on main thread, got %d off-main calls", got)
	}
}

func TestAllowExportDirAtomicFailureAndCorruptJSONProtection(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.NRGBA{G: 200, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	pngBytes := pngBuf.Bytes()
	readMedia := func(_ context.Context, _ string) (string, []byte, error) {
		return "image/png", pngBytes, nil
	}

	// 1. 写盘失败时必须返回错误且绝不污染内存 exportDirs。
	dataDir := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()
	svc := New(Config{DataDir: dataDir, ReadMedia: readMedia})
	if err := svc.AllowExportDir("com.test.shot", dirA); err != nil {
		t.Fatalf("initial AllowExportDir(dirA) failed: %v", err)
	}

	// 将目标落盘路径替换为同名目录，稳定触发跨平台（含 root）原子重命名失败。
	storePath := filepath.Join(dataDir, exportDirsFileName)
	if err := os.Remove(storePath); err != nil {
		t.Fatalf("remove store file: %v", err)
	}
	if err := os.Mkdir(storePath, 0o700); err != nil {
		t.Fatalf("mkdir blocker at store path: %v", err)
	}
	if err := svc.AllowExportDir("com.test.shot", dirB); err == nil {
		t.Fatal("expected AllowExportDir to fail when persistence target is a directory")
	}

	// 写盘失败后 dirB 不得进入内存授权表，而既有 dirA 必须保持有效。
	ctx := context.Background()
	if _, err := svc.ExportMediaFile(ctx, "com.test.shot", "media://s/shot.png", dirB, "blocked.png"); err == nil {
		t.Fatal("failed AllowExportDir must not pollute in-memory exportDirs")
	}
	if _, err := svc.ExportMediaFile(ctx, "com.test.shot", "media://s/shot.png", dirA, "ok.png"); err != nil {
		t.Fatalf("previously authorized dirA should remain valid: %v", err)
	}

	// 2. 读取损坏 plugin-export-dirs.json 必须返回错误、不置 exportLoaded 且不覆盖原文件。
	corruptDataDir := t.TempDir()
	corruptPath := filepath.Join(corruptDataDir, exportDirsFileName)
	corruptBody := "{not-valid-json"
	if err := os.WriteFile(corruptPath, []byte(corruptBody), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	svcCorrupt := New(Config{DataDir: corruptDataDir, ReadMedia: readMedia})
	if err := svcCorrupt.AllowExportDir("com.test.shot", dirA); err == nil {
		t.Fatal("expected AllowExportDir to fail on corrupt plugin-export-dirs.json")
	}
	if svcCorrupt.exportLoaded {
		t.Fatal("exportLoaded must stay false after JSON unmarshal error")
	}
	rawAfter, err := os.ReadFile(corruptPath)
	if err != nil {
		t.Fatalf("read corrupt file after failure: %v", err)
	}
	if string(rawAfter) != corruptBody {
		t.Fatalf("corrupt export file must not be overwritten: got=%q want=%q", string(rawAfter), corruptBody)
	}
	if _, err := svcCorrupt.ExportMediaFile(ctx, "com.test.shot", "media://s/shot.png", dirA, "denied.png"); err == nil {
		t.Fatal("expected ExportMediaFile to surface corrupt JSON read error")
	}

	// 修复磁盘 JSON 后应能重新懒加载恢复（验证失败后未误标 exportLoaded=true）。
	realDirA, err := resolveSafeDir(dirA)
	if err != nil {
		t.Fatalf("resolveSafeDir(dirA): %v", err)
	}
	fixedJSON, err := json.Marshal(map[string][]string{"com.test.shot": {realDirA}})
	if err != nil {
		t.Fatalf("marshal fixed json: %v", err)
	}
	if err := os.WriteFile(corruptPath, fixedJSON, 0o600); err != nil {
		t.Fatalf("write fixed json: %v", err)
	}
	if _, err := svcCorrupt.ExportMediaFile(ctx, "com.test.shot", "media://s/shot.png", dirA, "recovered.png"); err != nil {
		t.Fatalf("expected ExportMediaFile to recover after JSON repaired: %v", err)
	}
}
