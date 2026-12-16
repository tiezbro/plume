// mount_backoff_test.go 验证原生轻槽位与内置原生视图在 MountUI 失败时按指数退避冷却，且在成功、换代或清理后即时复位。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestEnsureNativeSlotMountedExponentialBackoffAndReset(t *testing.T) {
	rt := newFakeRuntime()
	var mountErrMu sync.Mutex
	var mountErr error = pluginapi.NewError(pluginapi.CodeBusy, "maximum running plugin processes reached")
	errReported := make(chan error, 16)

	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		mountErrMu.Lock()
		err := mountErr
		mountErrMu.Unlock()
		if err != nil {
			return nil, "", err
		}
		return json.RawMessage(`{"ok":true}`), "inst-1", nil
	}

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		OnError: func(_ string, err error) {
			errReported <- err
		},
	})
	t.Cleanup(mgr.Close)
	mgr.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	// 1. 首次失败后进入 2s 冷却，窗口内连续调用绝不重入 MountUI。
	mgr.EnsureNativeSlotMounted("com.demo.quote", "gen1", "welcome", "ext:com.demo.quote:welcome", pluginapi.UISlotWelcomeLine)
	<-rt.mountCh
	<-errReported

	for i := 0; i < 5; i++ {
		mgr.EnsureNativeSlotMounted("com.demo.quote", "gen1", "welcome", "ext:com.demo.quote:welcome", pluginapi.UISlotWelcomeLine)
	}
	select {
	case req := <-rt.mountCh:
		t.Fatalf("unexpected retry during 2s backoff window: %+v", req)
	case <-time.After(40 * time.Millisecond):
	}

	// 2. 满 2s 后允许第 2 次尝试；再失败则退避翻倍至 4s，前进 3s 仍不得重入。
	advance(mountBackoffBase)
	mgr.EnsureNativeSlotMounted("com.demo.quote", "gen1", "welcome", "ext:com.demo.quote:welcome", pluginapi.UISlotWelcomeLine)
	<-rt.mountCh
	<-errReported

	advance(3 * time.Second)
	mgr.EnsureNativeSlotMounted("com.demo.quote", "gen1", "welcome", "ext:com.demo.quote:welcome", pluginapi.UISlotWelcomeLine)
	select {
	case req := <-rt.mountCh:
		t.Fatalf("unexpected retry before 4s exponential backoff elapsed: %+v", req)
	case <-time.After(40 * time.Millisecond):
	}

	// 3. 换代或 ClearNativeMounts 必须立即清零冷却，允许即刻重新挂载。
	mgr.ClearNativeMounts("com.demo.quote", 0, 0)
	mountErrMu.Lock()
	mountErr = nil
	mountErrMu.Unlock()
	mgr.EnsureNativeSlotMounted("com.demo.quote", "gen1", "welcome", "ext:com.demo.quote:welcome", pluginapi.UISlotWelcomeLine)
	select {
	case <-rt.mountCh:
	case <-time.After(time.Second):
		t.Fatal("expected immediate MountUI retry after ClearNativeMounts")
	}
}

func TestEnsureNativeViewMountedBackoffOnMountFailure(t *testing.T) {
	rt := newFakeRuntime()
	var attempts atomic.Int32
	errReported := make(chan error, 8)
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		attempts.Add(1)
		return nil, "", pluginapi.NewError(pluginapi.CodeBusy, "maximum running plugin processes reached")
	}

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)

	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		OnError: func(_ string, err error) {
			errReported <- err
		},
	})
	t.Cleanup(mgr.Close)
	mgr.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	nvCtx := NativeViewContext{
		PluginID:   "com.demo.nv",
		Generation: "gen1",
		Slot:       pluginapi.UISlotPanel,
		SlotID:     "panel",
		SurfaceID:  "ext:com.demo.nv:panel:1",
	}
	if _, ok := mgr.EnsureNativeViewMounted(nvCtx); !ok {
		t.Fatal("expected initial EnsureNativeViewMounted to succeed")
	}
	<-rt.mountCh
	<-errReported

	// 冷却期内重复挂载直接被退避拦截，不再派生 MountUI 协程。
	if _, ok := mgr.EnsureNativeViewMounted(nvCtx); ok {
		t.Fatal("expected EnsureNativeViewMounted to be gated during backoff window")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 MountUI attempt during cooldown, got %d", got)
	}

	// 换代后立即放行重新挂载。
	nvCtx.Generation = "gen2"
	if _, ok := mgr.EnsureNativeViewMounted(nvCtx); !ok {
		t.Fatal("expected EnsureNativeViewMounted to retry immediately on new generation")
	}
	<-rt.mountCh
	<-errReported
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2nd MountUI attempt on gen2, got %d", got)
	}

	// 非限流瞬态错误允许内置原生视图立即重试 1 次，但连续第 2 次失败必须进入 2s 退避冷却。
	var transientAttempts atomic.Int32
	rt2 := newFakeRuntime()
	errCh2 := make(chan error, 8)
	rt2.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		transientAttempts.Add(1)
		return nil, "", errors.New("transient mount rejection")
	}
	mgr2 := NewManager(ManagerConfig{
		Runtime: rt2,
		OnError: func(_ string, err error) { errCh2 <- err },
	})
	t.Cleanup(mgr2.Close)
	mgr2.nowFn = func() time.Time { return now }

	transientCtx := NativeViewContext{
		PluginID: "plume.usage", Generation: "gen1", Slot: pluginapi.UISlotSettings, SlotID: "usage", SurfaceID: "ext:plume.usage:usage:transient",
	}
	if _, ok := mgr2.EnsureNativeViewMounted(transientCtx); !ok {
		t.Fatal("expected 1st transient attempt to start")
	}
	<-rt2.mountCh
	<-errCh2
	if _, ok := mgr2.EnsureNativeViewMounted(transientCtx); !ok {
		t.Fatal("expected 1 immediate retry for non-busy transient native view error")
	}
	<-rt2.mountCh
	<-errCh2
	if _, ok := mgr2.EnsureNativeViewMounted(transientCtx); ok {
		t.Fatal("expected backoff gating after 2 consecutive non-busy native view failures")
	}
	if got := transientAttempts.Load(); got != 2 {
		t.Fatalf("expected exactly 2 attempts before backoff, got %d", got)
	}
}
