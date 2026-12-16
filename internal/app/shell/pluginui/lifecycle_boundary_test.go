// lifecycle_boundary_test.go 验证 pluginui 按实例代际与 MountSeq 水位隔离清理，
// 防止旧实例迟到停止或异步停用回调误伤新代际原生视图、PTY 中继与外置 HTML 页面。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestClearNativeMountsIsolatesInstanceGenerationAndTerminalRelays(t *testing.T) {
	rt := newFakeRuntime()
	genCh := make(chan string, 4)
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		return nil, <-genCh, nil
	}
	mgr := NewManager(ManagerConfig{Runtime: rt})
	t.Cleanup(mgr.Close)

	const pid = "plume.ssh"
	const surfGen2 = "ext:plume.ssh:page"
	const surfInFlight = "ext:plume.ssh:sidebar"

	// 1. 挂载并提交一个绑定到 gen2 的原生视图，同时借用一条活跃 PTY 终端中继。
	genCh <- "inst:plume.ssh:2"
	seq2, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "v1", SurfaceID: surfGen2, SlotID: "page", Slot: pluginapi.UISlotPage,
	})
	if !ok || seq2 == 0 {
		t.Fatalf("expected gen2 native view mount, ok=%v seq=%d", ok, seq2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	gotGen, gotSeq, isNative, err := mgr.WaitSurfaceIdentity(ctx, pid, surfGen2)
	if err != nil || !isNative || gotGen != "inst:plume.ssh:2" || gotSeq != seq2 {
		t.Fatalf("unexpected committed identity: gen=%q seq=%d native=%v err=%v", gotGen, gotSeq, isNative, err)
	}

	pty := newFakePTYConn()
	t.Cleanup(func() { _ = pty.Close() })
	termConn := mgr.BorrowTerminalRelay(pid, "conn-gen2", pty)
	if termConn == nil {
		t.Fatal("BorrowTerminalRelay returned nil")
	}

	// 2. 启动另一个尚在途的挂载（未提交 instanceGeneration），模拟 gen2 刚打开第二张页时 gen1 迟到停止。
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		close(inFlightStarted)
		<-inFlightRelease
		return nil, "inst:plume.ssh:2", nil
	}
	seqFlight, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "v1", SurfaceID: surfInFlight, SlotID: "sidebar", Slot: pluginapi.UISlotPageSidebar,
	})
	if !ok || seqFlight == 0 {
		t.Fatalf("expected in-flight native view mount, ok=%v seq=%d", ok, seqFlight)
	}
	<-inFlightStarted

	// 3. 旧实例 gen1 迟到触发 ClearNativeMounts（分别模拟 activeGen=2 与短暂 activeGen=0）：
	// 均不得拆掉 gen2 已提交视图、不得取消在途新挂载，也不得切断 gen2 的 PTY 终端中继。
	mgr.ClearNativeMounts(pid, 1, 2)
	mgr.ClearNativeMounts(pid, 1, 0)

	if _, gen, seq, _, alive := mgr.ActiveSurfaceIdentity(surfGen2); !alive || gen != "inst:plume.ssh:2" || seq != seq2 {
		t.Fatalf("stale gen1 stop harmed gen2 native view: alive=%v gen=%q seq=%d", alive, gen, seq)
	}
	if mgr.NativeViewMountSeq(surfInFlight) != seqFlight {
		t.Fatal("stale gen1 stop must not cancel uncommitted newer native mount")
	}
	go func() { _, _ = pty.pw.Write([]byte("gen2-ok")) }()
	if got := readExactWithin(t, termConn, len("gen2-ok")); got != "gen2-ok" {
		t.Fatalf("stale gen1 stop must not break gen2 terminal relay, got=%q", got)
	}

	// 放行在途挂载并确认其顺利提交到 gen2。
	close(inFlightRelease)
	if g, s, _, wErr := mgr.WaitSurfaceIdentity(ctx, pid, surfInFlight); wErr != nil || g != "inst:plume.ssh:2" || s != seqFlight {
		t.Fatalf("in-flight gen2 mount should commit cleanly, got gen=%q seq=%d err=%v", g, s, wErr)
	}

	// 4. gen2 自身停止时清理 gen2 原生视图且重复清理幂等；终端中继由 sshhost.RevokeLease 或 UnmountPlugin 负责，此处不误杀。
	mgr.ClearNativeMounts(pid, 2, 0)
	mgr.ClearNativeMounts(pid, 2, 0)
	if _, _, _, _, alive := mgr.ActiveSurfaceIdentity(surfGen2); alive {
		t.Fatal("gen2 stop must clear gen2 committed native view")
	}
	if _, _, _, _, alive := mgr.ActiveSurfaceIdentity(surfInFlight); alive {
		t.Fatal("gen2 stop must clear all gen2 committed native views")
	}
	go func() { _, _ = pty.pw.Write([]byte("still")) }()
	if got := readExactWithin(t, termConn, len("still")); got != "still" {
		t.Fatalf("ClearNativeMounts must leave terminal relay ownership to ReleaseTerminalRelay / UnmountPlugin, got=%q", got)
	}

	// 5. 整插件停用 UnmountPlugin(pid, UnmountAllMountSeq) 必须兜底关闭残留终端中继（读端立即 EOF）。
	mgr.UnmountPlugin(pid, UnmountAllMountSeq)
	eofCh := make(chan error, 1)
	go func() {
		var buf [8]byte
		_, rErr := termConn.Read(buf[:])
		eofCh <- rErr
	}()
	select {
	case rErr := <-eofCh:
		if rErr != io.EOF {
			t.Fatalf("UnmountPlugin must close terminal relay with io.EOF, got %v", rErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UnmountPlugin must stop remaining plugin terminal relays")
	}
}

func TestUnmountPluginMountSeqWatermarkProtectsReEnabledMounts(t *testing.T) {
	mgr, _, created := newTestHarness(t)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgr})

	const pid = "com.demo.toggle"
	// 1. 停用前挂载旧 HTML 页面与旧原生视图并记录 SlotMeta。
	oldHTML, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: pid, SurfaceID: "ext:com.demo.toggle:old-html", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount old html: %v", err)
	}
	oldNativeSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "v1", SurfaceID: "ext:com.demo.toggle:old-native", SlotID: "old-native", Slot: pluginapi.UISlotPanel,
	})
	if !ok || oldNativeSeq == 0 {
		t.Fatal("mount old native failed")
	}
	cutoffSeq := mgr.CurrentMountSeq()

	// 2. 模拟在异步 UI 卸载执行前插件已快速重新启用并挂载新页面、新 SlotMeta 与关闭确认窗。
	newHTML, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: pid, SurfaceID: "ext:com.demo.toggle:new-html", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount new html: %v", err)
	}
	newNativeSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "v1", SurfaceID: "ext:com.demo.toggle:new-native", SlotID: "new-native", Slot: pluginapi.UISlotPanel,
	})
	if !ok || newNativeSeq <= cutoffSeq {
		t.Fatalf("expected new native mountSeq > cutoffSeq(%d), got %d", cutoffSeq, newNativeSeq)
	}
	mgr.SetSlotTitle(pid, "ext:com.demo.toggle:new-html", "Fresh Title")
	adapter.closePrompt.Store(&panelClosePrompt{pluginID: pid, tabID: 9, kind: "ext:com.demo.toggle:new-html"})

	// 3. 迟到的停用异步清理携带 cutoffSeq：必须拆除旧挂载，但完好保留新挂载、新 SlotMeta 与关闭弹窗。
	if clearedAll := adapter.CleanupPlugin(pid, cutoffSeq); clearedAll {
		t.Fatal("CleanupPlugin with newer mounts surviving must return clearedAll=false")
	}
	if !(*created)[0].IsDestroyed() || mgr.AuthorizeCallerPage(pid, "ext:com.demo.toggle:old-html", oldHTML.Page()) {
		t.Fatal("old HTML mount <= cutoffSeq must be destroyed")
	}
	if mgr.NativeViewMountSeq("ext:com.demo.toggle:old-native") != 0 {
		t.Fatal("old native mount <= cutoffSeq must be removed")
	}
	if (*created)[1].IsDestroyed() || !mgr.AuthorizeCallerPage(pid, "ext:com.demo.toggle:new-html", newHTML.Page()) {
		t.Fatal("new HTML mount > cutoffSeq must stay alive")
	}
	if mgr.NativeViewMountSeq("ext:com.demo.toggle:new-native") != newNativeSeq {
		t.Fatal("new native mount > cutoffSeq must stay alive")
	}
	if meta, ok := mgr.SlotMeta(pid, "ext:com.demo.toggle:new-html"); !ok || meta.Title != "Fresh Title" {
		t.Fatalf("new mount SlotMeta must be preserved, got ok=%v meta=%+v", ok, meta)
	}
	if adapter.closePrompt.Load() == nil {
		t.Fatal("new mount closePrompt must be preserved")
	}

	// 4. 无上界整插件清理（UnmountAllMountSeq）必须全量清空且重复调用幂等。
	if !adapter.CleanupPlugin(pid, UnmountAllMountSeq) {
		t.Fatal("unbounded CleanupPlugin must return clearedAll=true")
	}
	if !(*created)[1].IsDestroyed() || mgr.NativeViewMountSeq("ext:com.demo.toggle:new-native") != 0 {
		t.Fatal("unbounded CleanupPlugin must clear all mounts")
	}
	if adapter.closePrompt.Load() != nil {
		t.Fatal("unbounded CleanupPlugin must clear closePrompt")
	}
	if !adapter.CleanupPlugin(pid, UnmountAllMountSeq) {
		t.Fatal("duplicate CleanupPlugin must remain idempotent")
	}
}

func TestUnmountPluginZeroCutoffProtectsFirstReEnabledMount(t *testing.T) {
	mgr, _, created := newTestHarness(t)
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgr})

	const pid = "com.demo.zero-cutoff"
	// 应用启动后尚未挂载任何视图时采样水位为 0；随后快速重启用首次挂载产生 mountSeq=1/2，迟到清理不得误杀。
	cutoffSeq := mgr.CurrentMountSeq()
	if cutoffSeq != 0 {
		t.Fatalf("expected fresh manager CurrentMountSeq=0, got %d", cutoffSeq)
	}
	newHTML, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: pid, SurfaceID: "ext:com.demo.zero-cutoff:html", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted: %v", err)
	}
	newNativeSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "v1", SurfaceID: "ext:com.demo.zero-cutoff:native", SlotID: "native", Slot: pluginapi.UISlotPanel,
	})
	if !ok || newNativeSeq == 0 {
		t.Fatal("EnsureNativeViewMounted failed")
	}
	adapter.closePrompt.Store(&panelClosePrompt{pluginID: pid, tabID: 1, kind: "ext:com.demo.zero-cutoff:html"})

	if clearedAll := adapter.CleanupPlugin(pid, cutoffSeq); clearedAll {
		t.Fatal("CleanupPlugin with sampled cutoffSeq=0 must not clear newer mountSeq>=1")
	}
	if (*created)[0].IsDestroyed() || !mgr.AuthorizeCallerPage(pid, "ext:com.demo.zero-cutoff:html", newHTML.Page()) {
		t.Fatal("cutoffSeq=0 delayed cleanup harmed first HTML mount")
	}
	if mgr.NativeViewMountSeq("ext:com.demo.zero-cutoff:native") != newNativeSeq {
		t.Fatal("cutoffSeq=0 delayed cleanup harmed first native mount")
	}
	if adapter.closePrompt.Load() == nil {
		t.Fatal("cutoffSeq=0 delayed cleanup must keep newer closePrompt")
	}
}

func TestDispatchHTMLPublishEventRejectsStaleGenerationAndMountSeq(t *testing.T) {
	rt := newFakeRuntime()
	releaseMount := make(chan struct{})
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		<-releaseMount
		return nil, "inst:com.demo.html:2", nil
	}
	invalidated := make(chan struct{}, 8)
	var created []*fakeWebView
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		OnInvalidate: func() {
			select {
			case invalidated <- struct{}{}:
			default:
			}
		},
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			wv := newFakeWebView(opts)
			created = append(created, wv)
			return wv, nil
		},
	})
	t.Cleanup(mgr.Close)

	inst, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.demo.html", SurfaceID: "ext:com.demo.html:panel", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted: %v", err)
	}
	// 挂载在途（instanceGeneration 尚未提交）时，绝不放行旧代际迟到推送。
	if mgr.DispatchHTMLPublishEvent("com.demo.html", "inst:com.demo.html:1", pluginapi.UIPublishBody{
		SurfaceID: "ext:com.demo.html:panel", MountSeq: inst.mountSeq, Event: "early.stale", Payload: json.RawMessage(`{"v":0}`),
	}) {
		t.Fatal("uncommitted HTML surface must reject stale publish before generation commits")
	}
	close(releaseMount)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	gen, seq, isNative, err := mgr.WaitSurfaceIdentity(ctx, "com.demo.html", "ext:com.demo.html:panel")
	if err != nil || isNative || gen != "inst:com.demo.html:2" || seq != inst.mountSeq {
		t.Fatalf("unexpected html surface identity: gen=%q seq=%d native=%v err=%v", gen, seq, isNative, err)
	}

	before := created[0].evalCount()
	// 旧代际、空代际、零 MountSeq 与错 MountSeq 均被拦截。
	for _, tc := range []struct {
		gen string
		seq uint64
	}{
		{"inst:com.demo.html:1", seq},
		{"", seq},
		{"inst:com.demo.html:2", 0},
		{"inst:com.demo.html:2", seq + 1},
	} {
		if ok := mgr.DispatchHTMLPublishEvent("com.demo.html", tc.gen, pluginapi.UIPublishBody{
			SurfaceID: "ext:com.demo.html:panel", MountSeq: tc.seq, Event: "stale.event", Payload: json.RawMessage(`{"v":1}`),
		}); ok {
			t.Fatalf("expected stale HTML publish rejected for gen=%q seq=%d", tc.gen, tc.seq)
		}
	}
	if created[0].evalCount() != before {
		t.Fatalf("rejected HTML publishes must not eval script: before=%d after=%d", before, created[0].evalCount())
	}

	// 精确匹配的代际与 MountSeq 放行。
	if !mgr.DispatchHTMLPublishEvent("com.demo.html", "inst:com.demo.html:2", pluginapi.UIPublishBody{
		SurfaceID: "ext:com.demo.html:panel", MountSeq: seq, Event: "live.event", Payload: json.RawMessage(`{"v":2}`),
	}) {
		t.Fatal("valid HTML publish must be accepted")
	}
	if created[0].evalCount() != before+1 {
		t.Fatalf("valid HTML publish must eval once: before=%d after=%d", before, created[0].evalCount())
	}
}

func TestPluginUICodexRegressions(t *testing.T) {
	// 1. Codex #7: 在途 gen1 原生挂载在 ClearNativeMounts(pid, 1, 0) 后不得提交 gen1，必须拒绝并递增 NativeSurfaceClearEpoch。
	rt := newFakeRuntime()
	mountCalled := make(chan struct{}, 2)
	releaseGen1 := make(chan struct{})
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		mountCalled <- struct{}{}
		<-releaseGen1
		return nil, "inst:com.codex.ui:1", nil
	}
	invalidated := make(chan struct{}, 8)
	var created []*fakeWebView
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		OnInvalidate: func() {
			select {
			case invalidated <- struct{}{}:
			default:
			}
		},
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			wv := newFakeWebView(opts)
			created = append(created, wv)
			return wv, nil
		},
	})
	t.Cleanup(mgr.Close)

	const pid = "com.codex.ui"
	const nativeSurf = "ext:com.codex.ui:panel"
	seq1, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "g1", SlotID: "panel", SurfaceID: nativeSurf, Slot: pluginapi.UISlotPanel,
	})
	if !ok || seq1 == 0 {
		t.Fatal("EnsureNativeViewMounted failed")
	}
	select {
	case <-mountCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight native MountUI")
	}
	epochBefore := mgr.NativeSurfaceClearEpoch(nativeSurf)
	mgr.ClearNativeMounts(pid, 1, 0)
	close(releaseGen1)
	deadline := time.After(2 * time.Second)
	for mgr.NativeSurfaceClearEpoch(nativeSurf) == epochBefore {
		select {
		case <-invalidated:
		case <-deadline:
			t.Fatal("rejected in-flight revoked gen1 mount must increment NativeSurfaceClearEpoch")
		}
	}
	if got := mgr.NativeViewMountSeq(nativeSurf); got != 0 {
		t.Fatalf("revoked in-flight gen1 mount must not commit, got mountSeq=%d", got)
	}

	// 2. Codex #8: ClearNativeMounts(pid, 2, 3) 必须拆毁已绑 gen2 的 HTML WebView，防止同 Manifest Generation 复用死实例。
	var curInstGen atomic.Value
	curInstGen.Store("inst:com.codex.ui:2")
	rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		return nil, curInstGen.Load().(string), nil
	}
	htmlInst1, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: pid, Generation: "manifest-v1", SurfaceID: "ext:com.codex.ui:html", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted html gen2: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if gen, _, _, wErr := mgr.WaitSurfaceIdentity(ctx, pid, "ext:com.codex.ui:html"); wErr != nil || gen != "inst:com.codex.ui:2" {
		t.Fatalf("unexpected html gen2 identity: gen=%q err=%v", gen, wErr)
	}
	mgr.ClearNativeMounts(pid, 2, 3)
	if !created[0].IsDestroyed() {
		t.Fatal("ClearNativeMounts must destroy HTML WebView bound to stopped gen2")
	}
	curInstGen.Store("inst:com.codex.ui:3")
	htmlInst2, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: pid, Generation: "manifest-v1", SurfaceID: "ext:com.codex.ui:html", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil || htmlInst2.mountSeq <= htmlInst1.mountSeq || len(created) < 2 {
		t.Fatalf("re-mount after instance stop must create fresh WebView: seq1=%d seq2=%d count=%d err=%v",
			htmlInst1.mountSeq, htmlInst2.mountSeq, len(created), err)
	}
	if gen, _, _, wErr := mgr.WaitSurfaceIdentity(ctx, pid, "ext:com.codex.ui:html"); wErr != nil || gen != "inst:com.codex.ui:3" {
		t.Fatalf("unexpected html gen3 identity: gen=%q err=%v", gen, wErr)
	}

	// 3. Codex #9: 后台标签关闭（notifyUnmountedPanelClosed）必须携带已提交的 (instanceGen, mountSeq)，绝不发送零序号无界 UnmountUI。
	var unmountMu sync.Mutex
	var unmounts []struct {
		gen  string
		body pluginapi.UIUnmountBody
	}
	unmountCh := make(chan struct{}, 4)
	rt.unmountFn = func(_ string, gen string, body pluginapi.UIUnmountBody) error {
		if body.Reason != "panel_closed" {
			return nil
		}
		unmountMu.Lock()
		unmounts = append(unmounts, struct {
			gen  string
			body pluginapi.UIUnmountBody
		}{gen: gen, body: body})
		unmountMu.Unlock()
		select {
		case unmountCh <- struct{}{}:
		default:
		}
		return nil
	}
	const bgTabSurf = "ext:com.codex.ui:bg-panel:9"
	bgSeq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: pid, Generation: "g1", SlotID: "bg-panel", SurfaceID: bgTabSurf, Slot: pluginapi.UISlotPanel,
	})
	if !ok {
		t.Fatal("mount bg panel failed")
	}
	bgGen, _, _, err := mgr.WaitSurfaceIdentity(ctx, pid, bgTabSurf)
	if err != nil || bgGen != "inst:com.codex.ui:3" {
		t.Fatalf("wait bg panel identity failed: gen=%q err=%v", bgGen, err)
	}
	if !mgr.ReleaseNativeViewMount(bgTabSurf, bgSeq, "view_unmounted") {
		t.Fatal("ReleaseNativeViewMount failed")
	}
	// 清空普通切标签的 view_unmounted 记录，再模拟关闭后台标签触发 notifyUnmountedPanelClosed。
	unmountMu.Lock()
	unmounts = nil
	unmountMu.Unlock()
	mgr.notifyUnmountedPanelClosed(pid, bgTabSurf)
	select {
	case <-unmountCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notifyUnmountedPanelClosed UnmountUI")
	}
	unmountMu.Lock()
	gotUnmounts := append([]struct {
		gen  string
		body pluginapi.UIUnmountBody
	}(nil), unmounts...)
	unmountMu.Unlock()
	if len(gotUnmounts) != 1 || gotUnmounts[0].gen != "inst:com.codex.ui:3" || gotUnmounts[0].body.MountSeq != bgSeq || gotUnmounts[0].body.Reason != "panel_closed" {
		t.Fatalf("notifyUnmountedPanelClosed must carry stored (instanceGen, mountSeq), got %+v", gotUnmounts)
	}
	// 再次关闭未提交/已消费标签绝不补发零序号 UnmountUI。
	mgr.notifyUnmountedPanelClosed(pid, bgTabSurf)
	mgr.notifyUnmountedPanelClosed(pid, "ext:com.codex.ui:never-mounted:1")

	// 4. Codex #13: mountNativeView 在 ClearNativeMounts 重挂时若槽位 Origin 已切为非 builtin，绝不复用旧 builtin 渲染器。
	var builtinRenderCount atomic.Int32
	mgr.RegisterNativeView(NativeViewKey{PluginID: "plume.switch", Slot: pluginapi.UISlotPanel, SlotID: "demo"}, func(_ pluginsurface.View) {
		builtinRenderCount.Add(1)
		ui.Text("builtin-demo")
	})
	var currentOrigin atomic.Value
	currentOrigin.Store("builtin")
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "plume.switch", Origin: currentOrigin.Load().(string), DisplayName: "Switch", Generation: "v1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "demo", Title: "Demo"},
			}}
		},
	})
	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: s.Hex("#339cff"), Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		e := ExternalSlotEntry{
			PluginID: "plume.switch", Origin: "builtin", DisplayName: "Switch", Generation: "v1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "demo", Title: "Demo"},
		}
		adapter.mountNativeView(e, NativeViewContext{
			PluginID: "plume.switch", Generation: "v1", SlotID: "demo", SurfaceID: "ext:plume.switch:demo", Slot: pluginapi.UISlotPanel,
		})
	}, 400, 300)
	tt.Frame()
	if builtinRenderCount.Load() != 1 {
		t.Fatalf("expected initial builtin render once, got %d", builtinRenderCount.Load())
	}
	currentOrigin.Store("market")
	adapter.InvalidateCatalogCache()
	mgr.ClearNativeMounts("plume.switch", 0, 0)
	tt.Frame()
	if builtinRenderCount.Load() != 1 {
		t.Fatalf("remount after origin switched to market must not re-invoke stale builtin renderer, count=%d", builtinRenderCount.Load())
	}

	// 5. Codex #14: 部分 UnmountPlugin 必须清理被摘除旧表面的 SlotMeta 与旧 closePrompt，同时保护新挂载的 nativeMounts。
	const partialPID = "com.codex.partial"
	oldSurf := "ext:com.codex.partial:old-panel"
	newSurf := "ext:com.codex.partial:new-panel"
	if _, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: partialPID, Generation: "v1", SlotID: "old-panel", SurfaceID: oldSurf, Slot: pluginapi.UISlotPanel,
	}); !ok {
		t.Fatal("mount old-panel failed")
	}
	mgr.SetSlotTitle(partialPID, oldSurf, "Old Title")
	partialAdapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgr})
	cutoff := mgr.CurrentMountSeq()
	partialAdapter.closePrompt.Store(&panelClosePrompt{pluginID: partialPID, surfaceID: oldSurf, mountSeq: cutoff})
	if _, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: partialPID, Generation: "v1", SlotID: "new-panel", SurfaceID: newSurf, Slot: pluginapi.UISlotPanel,
	}); !ok {
		t.Fatal("mount new-panel failed")
	}
	mgr.SetSlotTitle(partialPID, newSurf, "New Title")
	mgr.EnsureNativeSlotMounted(partialPID, "v1", "rail", "ext:com.codex.partial:rail", pluginapi.UISlotRailMeter)
	if partialAdapter.CleanupPlugin(partialPID, cutoff) {
		t.Fatal("partial CleanupPlugin with newer mounts surviving must return false")
	}
	if _, exists := mgr.SlotMeta(partialPID, oldSurf); exists {
		t.Fatal("partial CleanupPlugin must clear removed old surface SlotMeta")
	}
	if partialAdapter.closePrompt.Load() != nil {
		t.Fatal("partial CleanupPlugin must clear closePrompt for removed old surface")
	}
	if meta, exists := mgr.SlotMeta(partialPID, newSurf); !exists || meta.Title != "New Title" {
		t.Fatalf("partial CleanupPlugin must preserve surviving new surface SlotMeta, got exists=%v meta=%+v", exists, meta)
	}
	mgr.mu.RLock()
	_, railSurvives := mgr.st.nativeMounts["ext:com.codex.partial:rail"]
	mgr.mu.RUnlock()
	if !railSurvives {
		t.Fatal("partial CleanupPlugin must preserve newer nativeMounts entry > cutoff")
	}

	// 6. H4b & M8: HTML MountUI 失败必须摘除失败对象以允许重试；旧页面 remote.call 在表面重挂后不得借新实例身份执行。
	rtHTML := newFakeRuntime()
	failOnce := atomic.Bool{}
	failOnce.Store(true)
	rtHTML.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		if failOnce.Swap(false) {
			return nil, "", errors.New("simulated html mount failure")
		}
		return nil, "inst:com.codex.html:2", nil
	}
	mgrHTML := NewManager(ManagerConfig{
		Runtime: rtHTML,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			return newFakeWebView(opts), nil
		},
	})
	t.Cleanup(mgrHTML.Close)

	const retrySurf = "ext:com.codex.html:retry"
	failedInst, err := mgrHTML.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.codex.html", Generation: "v1", SurfaceID: retrySurf, Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted first attempt: %v", err)
	}
	<-failedInst.mountDone
	if _, stillPresent := mgrHTML.Instance(retrySurf); stillPresent {
		t.Fatal("failed HTML MountUI must detach failed instance instead of keeping it reusable")
	}
	freshInst, err := mgrHTML.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.codex.html", Generation: "v1", SurfaceID: retrySurf, Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil || freshInst.mountSeq <= failedInst.mountSeq {
		t.Fatalf("subsequent EnsureMounted after mount failure must create fresh instance: err=%v seq1=%d seq2=%d",
			err, failedInst.mountSeq, freshInst.mountSeq)
	}
	<-freshInst.mountDone

	// H4b & H6: 在途旧页面 remote.call 等待期间表面被重挂替换时，必须拒绝执行而非借新页面身份转发 RPC；
	// 表面已换序号后，旧关闭确认框 confirmPanelCloseRPC 必须拒绝发送 panel.beforeClose(delete:true)。
	rtH4 := newFakeRuntime()
	blockOldMount := make(chan struct{})
	oldMountStarted := make(chan struct{}, 1)
	var h4MountCalls atomic.Int32
	var rpcCalls atomic.Int32
	rtH4.rpcFn = func(_ string, _ pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCalls.Add(1)
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}
	rtH4.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
		if h4MountCalls.Add(1) == 1 {
			select {
			case oldMountStarted <- struct{}{}:
			default:
			}
			<-blockOldMount
			return nil, "inst:com.codex.h4:1", nil
		}
		return nil, "inst:com.codex.h4:2", nil
	}
	mgrH4 := NewManager(ManagerConfig{
		Runtime: rtH4,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			return newFakeWebView(opts), nil
		},
	})
	t.Cleanup(mgrH4.Close)
	h4Adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{Manager: mgrH4})

	oldH4, err := mgrH4.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.codex.h4", Generation: "v1", SurfaceID: "ext:com.codex.h4:panel", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("EnsureMounted h4 old: %v", err)
	}
	<-oldMountStarted
	callDone := make(chan error, 1)
	go func() {
		_, cErr := mgrH4.HandleBridgeCall(context.Background(), "com.codex.h4", "ext:com.codex.h4:panel", oldH4.Page(), BridgeRequest{
			Kind: "remote.call", Method: "demo.op", Args: json.RawMessage(`{}`),
		})
		callDone <- cErr
	}()
	// 替换同表面为新挂载，随后放行旧 mountDone，确认旧页面请求被拒绝且零 RPC 发出。
	newH4, err := mgrH4.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "com.codex.h4", Generation: "v2", SurfaceID: "ext:com.codex.h4:panel", Slot: uischema.SlotPanel, Entry: "ui/index.html",
	})
	if err != nil || newH4.mountSeq <= oldH4.mountSeq {
		t.Fatalf("EnsureMounted h4 replacement failed: err=%v", err)
	}
	<-newH4.mountDone
	close(blockOldMount)
	if cErr := <-callDone; cErr == nil {
		t.Fatal("old page remote.call must fail when surface is replaced during wait")
	}
	if rpcCalls.Load() != 0 {
		t.Fatalf("replaced old page must not invoke RPC under newer surface identity, calls=%d", rpcCalls.Load())
	}

	stalePrompt := &panelClosePrompt{
		pluginID: "com.codex.h4", surfaceID: "ext:com.codex.h4:panel", kind: "ext:com.codex.h4:panel",
		instanceGen: "inst:com.codex.h4:1", mountSeq: oldH4.mountSeq, hadActiveSurface: true, isNative: false,
	}
	if h4Adapter.confirmPanelCloseRPC(stalePrompt, true) {
		t.Fatal("stale panelClosePrompt must abort confirmation after surface remounted")
	}
	if rpcCalls.Load() != 0 {
		t.Fatalf("stale panelClosePrompt must not send delete RPC to newer mount, calls=%d", rpcCalls.Load())
	}
}
