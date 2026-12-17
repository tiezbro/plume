// terminal_mount_test.go 专项验证受管直连 SSH 终端挂载生命周期与 A016 防竞态：
// 覆盖隐藏/换代/实例升级/卸载后迟到终端附件即时释放且不影响新连接、重挂保活与热同步、
// 断连/撤销/Close 停止读泵以及按租约和实例代际定向投递实时事件。
package ssh

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

// fakeTerminalPTY 满足 pluginui.TerminalConn 且全程零互斥锁，用于确定性驱动终端挂载测试。
type fakeTerminalPTY struct {
	pr     *io.PipeReader
	pw     *io.PipeWriter
	closed atomic.Bool
}

func newFakeTerminalPTY() *fakeTerminalPTY {
	pr, pw := io.Pipe()
	return &fakeTerminalPTY{pr: pr, pw: pw}
}

func (f *fakeTerminalPTY) Read(p []byte) (int, error) { return f.pr.Read(p) }
func (f *fakeTerminalPTY) Write(p []byte) (int, error) {
	if f.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}
func (f *fakeTerminalPTY) Resize(_, _ int) error { return nil }
func (f *fakeTerminalPTY) Close() error {
	f.closed.Store(true)
	// 测试桩双向关闭管道，重复关闭误差无害。
	_ = f.pw.Close()
	return f.pr.Close()
}

type fakeAttachRecord struct {
	pty         *fakeTerminalPTY
	detached    atomic.Bool
	detachedCh  chan struct{}
	detachOnce  sync.Once
	onDetachVal atomic.Value // func()
}

func newFakeAttachRecord() (*fakeAttachRecord, *terminalAttach) {
	rec := &fakeAttachRecord{
		pty:        newFakeTerminalPTY(),
		detachedCh: make(chan struct{}),
	}
	triggerDetach := func() {
		rec.detachOnce.Do(func() {
			rec.detached.Store(true)
			_ = rec.pty.Close()
			close(rec.detachedCh)
			if fn, ok := rec.onDetachVal.Load().(func()); ok && fn != nil {
				fn()
			}
		})
	}
	att := &terminalAttach{
		pty: rec.pty,
		exitCode: func() (int, bool) {
			return 0, false
		},
		onDetach: func(fn func()) func() {
			rec.onDetachVal.Store(fn)
			return func() {
				rec.onDetachVal.Store((func())(nil))
			}
		},
		detach: triggerDetach,
	}
	return rec, att
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("检测到未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("检测到非法 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("检测到非法 StaticEffects: %v", se)
	}
}

func waitUntil(t *testing.T, tt *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if tt != nil {
			tt.Frame()
		}
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待条件超时: %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBuildTerminalStaleAttachReleasedWhenHidden(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)
	if h.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	rec1, att1 := newFakeAttachRecord()
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		close(entered)
		<-release
		return att1, nil
	}

	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID, Shown: shown}, opsssh.PluginID, "conn-hide", nil)
	}, 800, 500)
	tt.Frame()

	<-entered
	// 视图隐藏后再放行在途旧附件，旧附件必须立即释放且绝不绑定到 Manager。
	shown.Set(false)
	tt.Frame()
	close(release)

	waitUntil(t, tt, "旧附件在隐藏后立即释放", func() bool { return rec1.detached.Load() })
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-hide"); got != nil {
		t.Fatalf("隐藏后迟到附件不得绑定为宿主终端，got=%p", got)
	}
	assertNoReactiveIssues(t, tt)
}

func TestBuildTerminalStaleAttachAfterHideReshowDoesNotOverwriteNewConn(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)
	if h.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	var calls atomic.Int32
	attach1Entered := make(chan struct{})
	attach1Release := make(chan struct{})
	rec1, att1 := newFakeAttachRecord()
	rec2, att2 := newFakeAttachRecord()
	t.Cleanup(func() { _ = rec2.pty.Close() })

	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		if calls.Add(1) == 1 {
			close(attach1Entered)
			<-attach1Release
			return att1, nil
		}
		return att2, nil
	}

	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID, Shown: shown}, opsssh.PluginID, "conn-race", nil)
	}, 800, 500)
	tt.Frame()

	// 1. 首次挂载在途，此时切隐藏再切显示触发第二代附着并成功建立新终端。
	<-attach1Entered
	shown.Set(false)
	tt.Frame()
	shown.Set(true)
	tt.Frame()

	var term2 *terminal.Terminal
	waitUntil(t, tt, "新代际终端完成绑定", func() bool {
		term2 = mgr.GetHostedTerminal(opsssh.PluginID, "conn-race")
		return term2 != nil
	})

	// 2. 放行迟到的第一代旧附件：必须立即释放旧附件与管道，绝不覆盖或破坏新连接。
	close(attach1Release)
	waitUntil(t, tt, "迟到旧附件被释放", func() bool { return rec1.detached.Load() })

	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-race"); got != term2 {
		t.Fatalf("迟到旧附件不得覆盖新连接终端: got=%p want=%p", got, term2)
	}
	if rec2.detached.Load() || rec2.pty.closed.Load() {
		t.Fatal("迟到旧附件释放时不得误关新连接附件或 PTY")
	}

	// 3. 验证新终端仍在正常接收新 PTY 输出。
	go func() { _, _ = rec2.pty.pw.Write([]byte("fresh-conn-alive\r\n")) }()
	waitUntil(t, tt, "新连接终端收到实时输出", func() bool {
		return strings.Contains(term2.Text(), "fresh-conn-alive")
	})
	assertNoReactiveIssues(t, tt)
}

func TestBuildTerminalStaleAttachAfterInstanceGenChangeReleasedWithoutTouchingNew(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	pluginRT := pluginruntime.New(dataDir, nil)
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)

	h := New(Deps{
		App:           a,
		RT:            rt,
		DataDir:       dataDir,
		Manager:       mgr,
		PluginRuntime: func() *pluginruntime.Runtime { return pluginRT },
	})
	t.Cleanup(h.Close)
	svc := h.EnsureService(dataDir)
	if svc == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}
	pluginRT.BindExtendedCapabilities(capext.Deps{DataDir: dataDir, SSHHost: svc})

	manifest, run := opsssh.ContractSpec(pluginapi.Identity{ID: opsssh.PluginID, Version: "1.0.0"})
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: run,
	}); err != nil {
		t.Fatalf("注册内置 ssh 插件失败: %v", err)
	}
	ctx := context.Background()
	if err := pluginRT.SetPluginEnabled(ctx, opsssh.PluginID, true); err != nil {
		t.Fatalf("启用 ssh 插件失败: %v", err)
	}
	if _, _, err := pluginRT.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
		SurfaceID: RailBadgeTarget,
		SlotID:    opsssh.RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("首次 MountUI 拉起内置 ssh 插件失败: %v", err)
	}
	gen1 := pluginRT.InstanceGen(opsssh.PluginID)
	if gen1 == 0 {
		t.Fatal("启用并挂载内置 ssh 插件后 InstanceGen 必须大于 0")
	}

	var calls atomic.Int32
	gen1Entered := make(chan struct{})
	gen1Release := make(chan struct{})
	rec1, att1 := newFakeAttachRecord()
	rec2, att2 := newFakeAttachRecord()
	t.Cleanup(func() { _ = rec2.pty.Close() })

	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, lease sshhost.Lease, _ string) (*terminalAttach, error) {
		if calls.Add(1) == 1 {
			if lease.InstanceGen != gen1 {
				t.Errorf("首次附着租约代际应为 %d，got=%d", gen1, lease.InstanceGen)
			}
			close(gen1Entered)
			<-gen1Release
			return att1, nil
		}
		return att2, nil
	}

	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID, Shown: shown}, opsssh.PluginID, "conn-gen", nil)
	}, 800, 500)
	tt.Frame()

	<-gen1Entered
	// 停用再重新启用插件并重新挂载，使真实 pluginruntime.InstanceGen 换代升级。
	if err := pluginRT.SetPluginEnabled(ctx, opsssh.PluginID, false); err != nil {
		t.Fatalf("停用 ssh 插件失败: %v", err)
	}
	if err := pluginRT.SetPluginEnabled(ctx, opsssh.PluginID, true); err != nil {
		t.Fatalf("重新启用 ssh 插件失败: %v", err)
	}
	if _, _, err := pluginRT.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
		SurfaceID: RailBadgeTarget,
		SlotID:    opsssh.RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("重启用后 MountUI 拉起内置 ssh 插件失败: %v", err)
	}
	gen2 := pluginRT.InstanceGen(opsssh.PluginID)
	if gen2 <= gen1 {
		t.Fatalf("重启用后 InstanceGen 应递增: gen1=%d gen2=%d", gen1, gen2)
	}

	// 在 gen2 状态下重显触发新附着并成功绑定新终端，随后放行迟到的 gen1 附件。
	shown.Set(false)
	tt.Frame()
	shown.Set(true)
	tt.Frame()

	var term2 *terminal.Terminal
	waitUntil(t, tt, "gen2 终端完成绑定", func() bool {
		term2 = mgr.GetHostedTerminal(opsssh.PluginID, "conn-gen")
		return term2 != nil
	})

	close(gen1Release)
	waitUntil(t, tt, "gen1 迟到旧附件被释放", func() bool { return rec1.detached.Load() })

	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-gen"); got != term2 {
		t.Fatalf("gen1 迟到附件不得覆盖 gen2 新终端: got=%p want=%p", got, term2)
	}
	if rec2.detached.Load() {
		t.Fatal("gen2 新连接附件不得受旧代际释放影响")
	}
	assertNoReactiveIssues(t, tt)
}

func TestBuildTerminalStaleAttachAfterUnmountAndRemountPreservesHistory(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)
	if h.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	// 1. 在途附着期间卸载视图：迟到附件立即释放。
	entered := make(chan struct{})
	release := make(chan struct{})
	recStale, attStale := newFakeAttachRecord()
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		close(entered)
		<-release
		return attStale, nil
	}

	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, func() {
			h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID}, opsssh.PluginID, "conn-unmount", nil)
		})
	}, 800, 500)
	t.Cleanup(tt.Close)
	tt.Frame()
	<-entered

	mounted.Set(false)
	tt.Frame()
	close(release)
	waitUntil(t, tt, "卸载后迟到附件被释放", func() bool { return recStale.detached.Load() })
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-unmount"); got != nil {
		t.Fatalf("卸载后迟到附件不得绑定终端，got=%p", got)
	}

	// 2. 正常挂载 -> 输出文本 -> 卸载旧视图（存活终端仍由 Manager 保留）-> 重挂复用同一终端且保留输出与热同步。
	recLive, attLive := newFakeAttachRecord()
	t.Cleanup(func() { _ = recLive.pty.Close() })
	var attachCalls atomic.Int32
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		attachCalls.Add(1)
		return attLive, nil
	}

	settingsRev := ui.NewSignal(uint64(0))
	mounted2 := ui.NewSignal(true)
	var deps viewsssh.Deps
	tt2 := ui.NewTester(func() {
		ui.Show(mounted2.Get, func() {
			v := pluginsurface.View{PluginID: opsssh.PluginID}
			deps = h.NativeDeps(v)
			h.BuildTerminal(mgr, v, opsssh.PluginID, "conn-keep", settingsRev)
		})
	}, 800, 500)
	t.Cleanup(tt2.Close)
	tt2.Frame()

	var term1 *terminal.Terminal
	waitUntil(t, tt2, "首次终端完成挂载", func() bool {
		term1 = mgr.GetHostedTerminal(opsssh.PluginID, "conn-keep")
		return term1 != nil
	})
	go func() { _, _ = recLive.pty.pw.Write([]byte("history-line-1\r\n")) }()
	waitUntil(t, tt2, "终端写入历史行", func() bool {
		return strings.Contains(term1.Text(), "history-line-1")
	})

	// 切页卸载视图，Manager 仍持有同一终端；再次挂载须直接复用不重新调用 attach。
	mounted2.Set(false)
	tt2.Frame()
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-keep"); got != term1 {
		t.Fatalf("切页卸载视图不应销毁存活终端: got=%p want=%p", got, term1)
	}

	mounted2.Set(true)
	tt2.Frame()
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-keep"); got != term1 {
		t.Fatalf("重挂应复用同一终端实例: got=%p want=%p", got, term1)
	}
	if attachCalls.Load() != 1 {
		t.Fatalf("重挂复用存活终端不应重复发起 AttachTerminal，calls=%d", attachCalls.Load())
	}
	if tail := deps.CaptureTerminalTail("conn-keep", 10); !strings.Contains(tail, "history-line-1") {
		t.Fatalf("重挂后 CaptureTerminalTail 应保留输出历史，got=%q", tail)
	}

	// 热同步字号修订与主题信号不应重建终端实例。
	a.Prefs.CodeFontSize = 16
	settingsRev.Set(1)
	tt2.Frame()
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-keep"); got != term1 {
		t.Fatalf("字号热同步不应重建终端: got=%p want=%p", got, term1)
	}

	// Host.Close() 必须停止读泵并释放常驻终端，且关闭后再次挂载绝不发起后台附着且无反应式违例。
	h.Close()
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-keep"); got != nil {
		t.Fatalf("Close 后常驻终端必须释放，got=%p", got)
	}
	if !recLive.detached.Load() {
		t.Fatal("Close 释放常驻终端时必须触发旧附件 detach")
	}

	callsBeforeClosedMount := attachCalls.Load()
	ttClosed := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID}, opsssh.PluginID, "conn-after-close", nil)
	}, 800, 500)
	t.Cleanup(ttClosed.Close)
	ttClosed.Frame()
	if attachCalls.Load() != callsBeforeClosedMount {
		t.Fatalf("Close 后 BuildTerminal 严禁发起新附着，calls=%d", attachCalls.Load())
	}
	if !ttClosed.HasText(sshhost.ErrServiceClosed.Error()) {
		t.Fatal("Close 后 BuildTerminal 应显示服务已关闭提示")
	}

	assertNoReactiveIssues(t, tt)
	assertNoReactiveIssues(t, tt2)
	assertNoReactiveIssues(t, ttClosed)
}

func TestBuildTerminalOnDetachAndErrorRendering(t *testing.T) {
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)
	if h.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	// 1. 远端断连触发 OnDetach 时，必须停止 Manager 读泵并释放终端，同时清空视图句柄。
	rec, att := newFakeAttachRecord()
	t.Cleanup(func() { _ = rec.pty.Close() })
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		return att, nil
	}

	tt := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID}, opsssh.PluginID, "conn-detach", nil)
	}, 800, 500)
	t.Cleanup(tt.Close)
	tt.Frame()

	waitUntil(t, tt, "终端完成绑定", func() bool {
		return mgr.GetHostedTerminal(opsssh.PluginID, "conn-detach") != nil
	})

	att.safeDetach()
	waitUntil(t, tt, "OnDetach 触发后释放宿主终端", func() bool {
		return mgr.GetHostedTerminal(opsssh.PluginID, "conn-detach") == nil
	})
	assertNoReactiveIssues(t, tt)

	// 2. 异步 AttachTerminal 报错时渲染错误文本且不绑定终端。
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		return nil, errors.New("pty open failed")
	}
	ttErr := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID}, opsssh.PluginID, "conn-err", nil)
	}, 800, 500)
	t.Cleanup(ttErr.Close)
	waitUntil(t, ttErr, "错误提示渲染完成", func() bool {
		return ttErr.HasText("pty open failed")
	})
	if got := mgr.GetHostedTerminal(opsssh.PluginID, "conn-err"); got != nil {
		t.Fatalf("附着报错时不得绑定终端，got=%p", got)
	}
	assertNoReactiveIssues(t, ttErr)
}

func TestBuildTerminalReshowAndBindRejectionCleanup(t *testing.T) {
	// 1. 首帧隐藏不发起附着；切可见后走共用 resolveMount 发起附着，再隐藏重显直接复用。
	a, rt, dataDir := newStandaloneAppAndRT(t, nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr})
	t.Cleanup(h.Close)
	if h.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}

	var calls atomic.Int32
	rec1, att1 := newFakeAttachRecord()
	t.Cleanup(func() { _ = rec1.pty.Close() })
	h.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		calls.Add(1)
		return att1, nil
	}

	shown := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		h.BuildTerminal(mgr, pluginsurface.View{PluginID: opsssh.PluginID, Shown: shown}, opsssh.PluginID, "conn-reshow", nil)
	}, 800, 500)
	t.Cleanup(tt.Close)
	tt.Frame()
	if calls.Load() != 0 {
		t.Fatalf("首帧隐藏不得触发附着，calls=%d", calls.Load())
	}

	shown.Set(true)
	tt.Frame()
	var term1 *terminal.Terminal
	waitUntil(t, tt, "重显后终端完成绑定", func() bool {
		term1 = mgr.GetHostedTerminal(opsssh.PluginID, "conn-reshow")
		return term1 != nil
	})
	shown.Set(false)
	tt.Frame()
	shown.Set(true)
	tt.Frame()
	if calls.Load() != 1 || mgr.GetHostedTerminal(opsssh.PluginID, "conn-reshow") != term1 {
		t.Fatalf("再次重显应复用既有终端且不重复附着: calls=%d got=%p want=%p", calls.Load(), mgr.GetHostedTerminal(opsssh.PluginID, "conn-reshow"), term1)
	}
	assertNoReactiveIssues(t, tt)

	// 2. 在途期间 Manager 关闭导致 BindHostedTerminal 拒绝：abortBind 必须关闭新建终端并释放附件。
	mgr2 := pluginui.NewManager(pluginui.ManagerConfig{})
	h2 := New(Deps{App: a, RT: rt, DataDir: dataDir, Manager: mgr2})
	t.Cleanup(h2.Close)
	if h2.EnsureService(dataDir) == nil {
		t.Fatal("EnsureService 应返回非 nil")
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	rec2, att2 := newFakeAttachRecord()
	h2.attachTerminalFn = func(_ context.Context, _ *sshhost.Service, _ sshhost.Lease, _ string) (*terminalAttach, error) {
		close(entered)
		<-release
		return att2, nil
	}
	ttReject := ui.NewTester(func() {
		h2.BuildTerminal(mgr2, pluginsurface.View{PluginID: opsssh.PluginID}, opsssh.PluginID, "conn-reject", nil)
	}, 800, 500)
	t.Cleanup(ttReject.Close)
	ttReject.Frame()
	<-entered
	mgr2.Close()
	close(release)
	waitUntil(t, ttReject, "BindHostedTerminal 拒绝后释放本次附件", func() bool { return rec2.detached.Load() })
	assertNoReactiveIssues(t, ttReject)
}
