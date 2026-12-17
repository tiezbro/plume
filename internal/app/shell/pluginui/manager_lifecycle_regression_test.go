// manager_lifecycle_regression_test.go 补充 Manager.Close 按身份解绑 BridgeReceiver、
// teardownInstance 取消在途 MountUI、UnmountMatching 锁外执行回调的回归测试及高度更新性能基准。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type blockingMountRuntime struct {
	mountStarted  chan pluginapi.UIMountRequest
	mountReturned chan error
	unmountCh     chan pluginapi.UIUnmountBody
}

func newBlockingMountRuntime() *blockingMountRuntime {
	return &blockingMountRuntime{
		mountStarted:  make(chan pluginapi.UIMountRequest, 4),
		mountReturned: make(chan error, 4),
		unmountCh:     make(chan pluginapi.UIUnmountBody, 4),
	}
}

func (r *blockingMountRuntime) StagedUIAssets(string) (string, string, []pluginapi.AssetDigest, bool) {
	return "", "", nil, false
}

func (r *blockingMountRuntime) MountUI(ctx context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	r.mountStarted <- req
	<-ctx.Done()
	r.mountReturned <- ctx.Err()
	return nil, "", ctx.Err()
}

func (r *blockingMountRuntime) UnmountUI(_ context.Context, _ string, _ string, body pluginapi.UIUnmountBody) error {
	r.unmountCh <- body
	return nil
}

func (r *blockingMountRuntime) InvokeUIRPC(context.Context, string, string, uint64, pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	return pluginapi.UIRPCResponse{}, nil
}

func (r *blockingMountRuntime) InvokeCapability(context.Context, string, pluginapi.Capability, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func TestManagerCloseClearsOnlyOwnBridgeReceiver(t *testing.T) {
	orig := currentBridgeReceiver()
	t.Cleanup(func() { SetBridgeReceiver(orig) })

	m1 := NewManager(ManagerConfig{})
	SetBridgeReceiver(m1)
	if currentBridgeReceiver() != m1 {
		t.Fatal("expected m1 bound as active BridgeReceiver")
	}
	m1.Close()
	if currentBridgeReceiver() != nil {
		t.Fatal("m1.Close() must clear global BridgeReceiver when m1 is active")
	}

	mOld := NewManager(ManagerConfig{})
	mNew := NewManager(ManagerConfig{})
	t.Cleanup(mNew.Close)
	SetBridgeReceiver(mOld)
	SetBridgeReceiver(mNew)
	mOld.Close()
	if currentBridgeReceiver() != mNew {
		t.Fatal("stale mOld.Close() must not clear newer active BridgeReceiver mNew")
	}
	mNew.Close()
	if currentBridgeReceiver() != nil {
		t.Fatal("mNew.Close() must clear global BridgeReceiver when mNew is active")
	}
}

func TestTeardownCancelsInFlightMountUI(t *testing.T) {
	rt := newBlockingMountRuntime()
	var errCount atomic.Int32
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		OnError: func(string, error) { errCount.Add(1) },
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			return newFakeWebView(opts), nil
		},
	})
	t.Cleanup(mgr.Close)

	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.cancel", SurfaceID: "surf-inflight", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	}); err != nil {
		t.Fatalf("EnsureMounted failed: %v", err)
	}

	select {
	case req := <-rt.mountStarted:
		if req.SurfaceID != "surf-inflight" {
			t.Fatalf("unexpected MountUI surfaceID: %q", req.SurfaceID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async MountUI to start")
	}

	mgr.UnmountSurface("surf-inflight", "user_closed")

	select {
	case mountErr := <-rt.mountReturned:
		if !errors.Is(mountErr, context.Canceled) {
			t.Fatalf("expected in-flight MountUI canceled by teardownInstance, got %v", mountErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight MountUI cancellation")
	}

	select {
	case body := <-rt.unmountCh:
		if body.SurfaceID != "surf-inflight" || body.Reason != "user_closed" {
			t.Fatalf("unexpected UnmountUI payload: %+v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UnmountUI notification")
	}

	if errCount.Load() != 0 {
		t.Fatalf("expected context.Canceled not to trigger OnError, got %d", errCount.Load())
	}
}

func TestUnmountMatchingRunsPredicateOutsideLock(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	for _, id := range []string{"match-1", "keep-1"} {
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.pred", SurfaceID: id, Slot: uischema.SlotPanel,
		}); err != nil {
			t.Fatalf("mount %s: %v", id, err)
		}
	}

	removed := mgr.UnmountMatching(func(desc SurfaceDescriptor) bool {
		// 若持锁调用 pred，这里获取写锁会立即死锁。
		mgr.SetSlotBadge("com.demo.pred", "badge-reentry", 3)
		return desc.SurfaceID == "match-1"
	}, "filtered")
	if removed != 1 {
		t.Fatalf("expected 1 surface unmounted, got %d", removed)
	}
	if _, ok := mgr.Instance("match-1"); ok {
		t.Fatal("match-1 should be unmounted")
	}
	if _, ok := mgr.Instance("keep-1"); !ok {
		t.Fatal("keep-1 should remain mounted")
	}
	if got := mgr.SlotBadgeCount("com.demo.pred", "badge-reentry", 0); got != 3 {
		t.Fatalf("expected re-entrant badge update=3, got %d", got)
	}
}

type recordingMountSeqRuntime struct {
	mountCh   chan pluginapi.UIMountRequest
	unmountCh chan pluginapi.UIUnmountBody
}

func newRecordingMountSeqRuntime() *recordingMountSeqRuntime {
	return &recordingMountSeqRuntime{
		mountCh:   make(chan pluginapi.UIMountRequest, 8),
		unmountCh: make(chan pluginapi.UIUnmountBody, 8),
	}
}

func (r *recordingMountSeqRuntime) StagedUIAssets(string) (string, string, []pluginapi.AssetDigest, bool) {
	return "", "", nil, false
}

func (r *recordingMountSeqRuntime) MountUI(_ context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	r.mountCh <- req
	return json.RawMessage(`{}`), "inst-seq-1", nil
}

func (r *recordingMountSeqRuntime) UnmountUI(_ context.Context, _ string, _ string, body pluginapi.UIUnmountBody) error {
	r.unmountCh <- body
	return nil
}

func (r *recordingMountSeqRuntime) InvokeUIRPC(context.Context, string, string, uint64, pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	return pluginapi.UIRPCResponse{}, nil
}

func (r *recordingMountSeqRuntime) InvokeCapability(context.Context, string, pluginapi.Capability, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func TestNativeMountSnapshotsSessionAndContextBeforeReuse(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	view := NativeViewContext{
		PluginID:       "com.demo.native",
		SurfaceID:      "composer",
		SlotID:         "above",
		Slot:           pluginapi.UISlotComposerAbove,
		OwnerSessionID: "owner-a",
		InitialContext: json.RawMessage(`{"draft":"a"}`),
	}
	seq, ok := mgr.EnsureNativeViewMounted(view)
	if !ok || seq == 0 {
		t.Fatal("首次挂载失败")
	}
	// 界面在异步挂载完成前复用同一视图，新的会话信息应留给下次重挂。
	view.SessionID = "session-b"
	view.OwnerSessionID = "owner-b"
	view.InitialContext = json.RawMessage(`{"draft":"b"}`)
	if reused, ok := mgr.EnsureNativeViewMounted(view); !ok || reused != seq {
		t.Fatalf("复用视图时挂载序号应保持为 %d，实际 %d", seq, reused)
	}
	checkMount := func(wantSeq uint64, sessionID, initialContext string) {
		t.Helper()
		select {
		case req := <-rt.mountCh:
			if req.MountSeq != wantSeq || req.SessionID != sessionID || string(req.Context) != initialContext {
				t.Fatalf("期望挂载 %d 使用会话 %q 和上下文 %s，实际为 %d %q %s",
					wantSeq, sessionID, initialContext, req.MountSeq, req.SessionID, req.Context)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("等待挂载序号 %d 超时", wantSeq)
		}
	}
	checkMount(seq, "owner-a", `{"draft":"a"}`)
	mgr.SyncNativeViewMountSeq(view.SurfaceID, "popout", seq+1)
	checkMount(seq+1, "session-b", `{"draft":"b"}`)
}

func TestEnsureMountedReplaceAndDelayedTeardownUseOriginalMountSeq(t *testing.T) {
	rt := newRecordingMountSeqRuntime()
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			return newFakeWebView(opts), nil
		},
	})
	t.Cleanup(mgr.Close)

	// 1. 首次挂载实例 A：同步分配 mountSeq >= 1，异步 MountUI 携带该原序号。
	instA, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.seq", Generation: "gen-1", SurfaceID: "surf-seq", SlotID: "main",
		Slot: uischema.SlotPanel, Entry: "ui/v1.html",
	})
	if err != nil {
		t.Fatalf("mount A failed: %v", err)
	}
	if instA.mountSeq == 0 {
		t.Fatal("expected instA.mountSeq >= 1")
	}
	select {
	case req := <-rt.mountCh:
		if req.SurfaceID != "surf-seq" || req.MountSeq != instA.mountSeq {
			t.Fatalf("expected MountUI(A) mountSeq=%d, got %+v", instA.mountSeq, req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MountUI(A)")
	}

	// 2. 同实例复用保持原 mountSeq 不变，且不重复触发 MountUI。
	reusedA, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.seq", Generation: "gen-1", SurfaceID: "surf-seq", SlotID: "main",
		Slot: uischema.SlotPanel, Entry: "ui/v1.html", InitialContext: json.RawMessage(`{"refresh":true}`),
	})
	if err != nil {
		t.Fatalf("reuse A failed: %v", err)
	}
	if reusedA.mountSeq != instA.mountSeq {
		t.Fatalf("reused instance must preserve mountSeq=%d, got %d", instA.mountSeq, reusedA.mountSeq)
	}

	// 3. 切换代际触发替换挂载实例 B：旧实例 A 卸载携带 instA.mountSeq，新实例 B 分配更大 mountSeq。
	instB, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.seq", Generation: "gen-2", SurfaceID: "surf-seq", SlotID: "main",
		Slot: uischema.SlotPanel, Entry: "ui/v2.html",
	})
	if err != nil {
		t.Fatalf("replace mount B failed: %v", err)
	}
	if instB.mountSeq <= instA.mountSeq {
		t.Fatalf("expected instB.mountSeq (%d) > instA.mountSeq (%d)", instB.mountSeq, instA.mountSeq)
	}
	select {
	case body := <-rt.unmountCh:
		if body.SurfaceID != "surf-seq" || body.Reason != "replaced" || body.MountSeq != instA.mountSeq {
			t.Fatalf("replaced unmount must carry old instA.mountSeq=%d, got %+v", instA.mountSeq, body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for replaced UnmountUI(A)")
	}
	select {
	case req := <-rt.mountCh:
		if req.SurfaceID != "surf-seq" || req.MountSeq != instB.mountSeq {
			t.Fatalf("expected MountUI(B) mountSeq=%d, got %+v", instB.mountSeq, req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MountUI(B)")
	}

	// 4. 在 B 已活跃且全局 mountSeq 已推进后，即使延迟执行对旧实例 A 的 teardownInstance，发送的仍是 A 的原序号。
	mgr.teardownInstance(instA, "delayed_old_teardown")
	select {
	case body := <-rt.unmountCh:
		if body.MountSeq != instA.mountSeq || body.MountSeq == instB.mountSeq {
			t.Fatalf("delayed teardown of A must send original instA.mountSeq=%d (not B=%d), got %+v", instA.mountSeq, instB.mountSeq, body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for delayed teardown UnmountUI(A)")
	}

	// 5. 主动卸载当前活跃表面 B 携带 instB.mountSeq。
	mgr.UnmountSurface("surf-seq", "user_closed")
	select {
	case body := <-rt.unmountCh:
		if body.SurfaceID != "surf-seq" || body.Reason != "user_closed" || body.MountSeq != instB.mountSeq {
			t.Fatalf("expected UnmountUI(B) mountSeq=%d, got %+v", instB.mountSeq, body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UnmountUI(B)")
	}
}

func TestEnsureMountedDelayedLRUEvictAsyncNonBlockingReuseAndClose(t *testing.T) {
	extractFlushToken := func(scripts []string) string {
		const needle = `"token":"`
		for _, js := range scripts {
			if idx := strings.Index(js, needle); idx >= 0 {
				rest := js[idx+len(needle):]
				if end := strings.IndexByte(rest, '"'); end > 0 {
					return rest[:end]
				}
			}
		}
		return ""
	}
	waitFlushToken := func(t *testing.T, fw *fakeWebView) string {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			fw.mu.Lock()
			tok := extractFlushToken(fw.evalScripts)
			fw.mu.Unlock()
			if tok != "" {
				return tok
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatal("timed out waiting for beforeUnmount flush token")
		return ""
	}

	// 场景 1：非卡片页面触发 LRU 驱逐时 EnsureMounted 立即返回（不阻塞 120ms），收到 flush_ack 后异步卸载。
	rt := newRecordingMountSeqRuntime()
	var created []*fakeWebView
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			fw := newFakeWebView(opts)
			fw.pg = new(mygo.Page)
			created = append(created, fw)
			return fw, nil
		},
	})
	defer mgr.Close()

	for i := 0; i < MaxActivePanelWebViews; i++ {
		sid := fmt.Sprintf("panel-%d", i)
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.flush.ui", SurfaceID: sid, Slot: uischema.SlotPanel,
		}); err != nil {
			t.Fatalf("mount %s: %v", sid, err)
		}
		mgr.MarkSurfaceReady(sid)
	}
	start := time.Now()
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.flush.ui", SurfaceID: "panel-overflow", Slot: uischema.SlotPanel,
	}); err != nil {
		t.Fatalf("mount panel-overflow: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= lruFlushHandshakeTimeout {
		t.Fatalf("EnsureMounted must not block UI thread for flush handshake, took %v", elapsed)
	}
	if _, _, panels := mgr.ActiveCounts(); panels != MaxActivePanelWebViews {
		t.Fatalf("active panel cap must stay <= %d during async flush, got %d", MaxActivePanelWebViews, panels)
	}
	tok := waitFlushToken(t, created[0])
	if _, err := mgr.HandleBridgeCall(context.Background(), "com.flush.ui", "panel-0", created[0].pg, BridgeRequest{
		Kind: "surface.flush_ack", Target: tok,
	}); err != nil {
		t.Fatalf("surface.flush_ack: %v", err)
	}
	select {
	case body := <-rt.unmountCh:
		if body.SurfaceID != "panel-0" || body.Reason != "lru_evicted" {
			t.Fatalf("expected panel-0 lru_evicted, got %+v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async lru_evicted UnmountUI")
	}
	if !created[0].IsDestroyed() {
		t.Fatal("evicted panel-0 handle must be destroyed after flush_ack")
	}

	// 场景 2：在驱逐握手窗口内重新打开同名页面，新实例独立存活，旧实例落盘后仅销毁自身不误伤新实例。
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.flush.ui", SurfaceID: "panel-overflow-2", Slot: uischema.SlotPanel,
	}); err != nil {
		t.Fatalf("mount panel-overflow-2: %v", err)
	}
	tok2 := waitFlushToken(t, created[1])
	oldPanel1 := created[1]
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.flush.ui", SurfaceID: "panel-1", Slot: uischema.SlotPanel,
	}); err != nil {
		t.Fatalf("remount panel-1 during flush window: %v", err)
	}
	newPanel1 := created[len(created)-1]
	if _, err := mgr.HandleBridgeCall(context.Background(), "com.flush.ui", "panel-1", oldPanel1.pg, BridgeRequest{
		Kind: "surface.flush_ack", Target: tok2,
	}); err != nil {
		t.Fatalf("surface.flush_ack old panel-1: %v", err)
	}
	select {
	case body := <-rt.unmountCh:
		if body.SurfaceID != "panel-1" || body.Reason != "lru_evicted" {
			t.Fatalf("expected old panel-1 lru_evicted, got %+v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for old panel-1 async UnmountUI")
	}
	if !oldPanel1.IsDestroyed() {
		t.Fatal("old panel-1 handle must be destroyed after flush_ack")
	}
	if cur, ok := mgr.Instance("panel-1"); !ok || cur.handle != newPanel1 || newPanel1.IsDestroyed() {
		t.Fatal("newly mounted panel-1 must remain active and intact after old page finishes flush")
	}

	// 场景 3：握手等待期间调用 Close 必须立即清空 flushWaiters 与 flushingPages 且销毁句柄、无死锁。
	mgr.Close()
	mgr.mu.Lock()
	remainingWaiters := len(mgr.st.flushWaiters)
	remainingFlushing := len(mgr.st.flushingPages)
	mgr.mu.Unlock()
	if remainingWaiters != 0 || remainingFlushing != 0 {
		t.Fatalf("Close must drain flushWaiters and flushingPages, got waiters=%d flushing=%d", remainingWaiters, remainingFlushing)
	}
}

func BenchmarkPluginUIManagerUpdateHeight(b *testing.B) {
	var factoryMu sync.Mutex
	mgr := NewManager(ManagerConfig{
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			factoryMu.Lock()
			defer factoryMu.Unlock()
			return newFakeWebView(opts), nil
		},
	})
	defer mgr.Close()

	// 预置多张活跃卡片、面板、槽位元数据与手势记录，模拟真实运行期多表负载。
	for i := 1; i <= MaxActiveCardWebViews; i++ {
		inst, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.bench.ui", SurfaceID: fmt.Sprintf("card-%d", i), Slot: uischema.SlotToolCard,
		})
		if err != nil {
			b.Fatalf("mount card-%d: %v", i, err)
		}
		if _, err := mgr.IssueGestureToken("com.bench.ui", fmt.Sprintf("card-%d", i), inst.Page(), "click"); err != nil {
			b.Fatalf("issue gesture: %v", err)
		}
	}
	for i := 1; i <= MaxActivePanelWebViews; i++ {
		sid := fmt.Sprintf("panel-%d", i)
		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.bench.ui", SurfaceID: sid, Slot: uischema.SlotPanel,
		}); err != nil {
			b.Fatalf("mount %s: %v", sid, err)
		}
		mgr.SetSlotBadge("com.bench.ui", sid, i)
		mgr.SetSlotTitle("com.bench.ui", sid, "Panel "+sid)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mgr.handleResize("card-1", float64(120+(i%400))); err != nil {
			b.Fatal(err)
		}
	}
}
