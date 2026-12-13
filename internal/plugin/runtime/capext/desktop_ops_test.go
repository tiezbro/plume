package capext

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

type fakeDesktopOps struct {
	lastPlugin   string
	lastGen      uint64
	lastPinID    string
	lastExport   string
	regCalls     int
	unregCalls   int
	releaseCalls int
	releasedID   string
	releasedGen  uint64
}

func (f *fakeDesktopOps) RegisterShortcut(_ context.Context, pid, _ string, acc string, gen uint64) (ShortcutStatus, error) {
	f.lastPlugin = pid
	f.lastGen = gen
	f.regCalls++
	return ShortcutStatus{Registered: true, Accelerator: acc}, nil
}
func (f *fakeDesktopOps) UnregisterShortcut(_ context.Context, pid, _ string, gen uint64) error {
	f.lastPlugin = pid
	f.lastGen = gen
	f.unregCalls++
	return nil
}
func (f *fakeDesktopOps) ReleaseShortcut(pid, id string, gen uint64) {
	f.lastPlugin = pid
	f.releaseCalls++
	f.releasedID = id
	f.releasedGen = gen
}
func (f *fakeDesktopOps) ShortcutStatus(_ context.Context, _, _ string) (ShortcutStatus, error) {
	return ShortcutStatus{Registered: true, Accelerator: "Alt+A"}, nil
}
func (f *fakeDesktopOps) ScreenPermissionCheck(_ context.Context) (ScreenPermission, error) {
	return ScreenPermission{Granted: true, Platform: "darwin"}, nil
}
func (f *fakeDesktopOps) ScreenPermissionGuide(_ context.Context) (ScreenPermission, error) {
	return ScreenPermission{Granted: false, Platform: "darwin"}, nil
}
func (f *fakeDesktopOps) CaptureInteractive(_ context.Context, pid string, _ CaptureInteractiveRequest) (CaptureInteractiveResult, error) {
	f.lastPlugin = pid
	return CaptureInteractiveResult{Action: "copy", MediaRef: "media://s/a.png", GestureToken: "tok-1"}, nil
}
func (f *fakeDesktopOps) ShowOverlayToast(_ context.Context, _ OverlayToastRequest) error { return nil }
func (f *fakeDesktopOps) OpenPin(_ context.Context, pid string, _ ScreenPinOpenRequest) (string, error) {
	f.lastPlugin = pid
	f.lastPinID = "pin-1"
	return "pin-1", nil
}
func (f *fakeDesktopOps) ClosePin(_ context.Context, _, pinID string) error {
	f.lastPinID = pinID
	return nil
}
func (f *fakeDesktopOps) CloseAllPins(_ context.Context, _ string) error       { return nil }
func (f *fakeDesktopOps) WriteClipboardText(_ context.Context, _ string) error { return nil }
func (f *fakeDesktopOps) WriteClipboardImage(_ context.Context, _ string) error {
	return nil
}
func (f *fakeDesktopOps) ExportMediaFile(_ context.Context, pid, ref, dir, name string) (ExportFileResult, error) {
	f.lastPlugin = pid
	f.lastExport = dir + "/" + name
	return ExportFileResult{Path: f.lastExport, Size: 128}, nil
}
func (f *fakeDesktopOps) ExportFileBytes(_ context.Context, pid, dir, name string, data []byte) (ExportFileResult, error) {
	f.lastPlugin = pid
	f.lastExport = dir + "/" + name
	return ExportFileResult{Path: f.lastExport, Size: int64(len(data))}, nil
}

func TestDesktopCapabilityHandlers(t *testing.T) {
	r := capimpl.New(capimpl.Config{})
	ops := &fakeDesktopOps{}
	RegisterAll(r, Deps{DesktopOps: ops})

	caller := capgate.CallerIdentity{PluginID: "com.plumeai.screenshot"}
	ctx := context.Background()

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+A"}`),
	}); err != nil {
		t.Fatalf("global.shortcut register: %v", err)
	}
	if ops.lastPlugin != "com.plumeai.screenshot" {
		t.Fatalf("unexpected caller plugin: %q", ops.lastPlugin)
	}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapScreenCapture, Action: "interactive",
		Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("screen.capture interactive: %v", err)
	}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapScreenPin, Action: "open",
		Payload: json.RawMessage(`{"mediaRef":"file:///etc/passwd"}`),
	}); err == nil {
		t.Fatal("expected non-media:// ref to be rejected")
	}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapFilesExport, Action: "save",
		Payload: json.RawMessage(`{"mediaRef":"media://s/1.png","dir":"/tmp/out","filename":"a.png"}`),
	}); err != nil {
		t.Fatalf("files.export save: %v", err)
	}
	if ops.lastExport != "/tmp/out/a.png" {
		t.Fatalf("unexpected export target: %q", ops.lastExport)
	}
	// contentBase64 CSV 字节导出及互斥校验。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapFilesExport, Action: "save",
		Payload: json.RawMessage(`{"contentBase64":"YSxiCjEsMgo=","dir":"/tmp/out","filename":"report.csv"}`),
	}); err != nil {
		t.Fatalf("files.export save contentBase64: %v", err)
	}
	if ops.lastExport != "/tmp/out/report.csv" {
		t.Fatalf("unexpected csv export target: %q", ops.lastExport)
	}
	for _, bad := range []string{
		`{"dir":"/tmp/out","filename":"report.csv"}`,
		`{"mediaRef":"media://s/1.png","contentBase64":"YSxi","dir":"/tmp/out","filename":"report.csv"}`,
		`{"contentBase64":"YSxi","dir":"/tmp/out"}`,
		`{"contentBase64":"!!!bad-b64!!!","dir":"/tmp/out","filename":"report.csv"}`,
	} {
		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapFilesExport, Action: "save",
			Payload: json.RawMessage(bad),
		}); err == nil {
			t.Fatalf("expected invalid files.export payload %s to be rejected", bad)
		}
	}
}

func TestGlobalShortcutLeasePreCheckAndInFlightRevokeRollback(t *testing.T) {
	ctx := context.Background()
	caller := capgate.CallerIdentity{PluginID: "com.plumeai.screenshot", InstanceGen: 7}

	// 1. 预检阶段租约已撤销：直接返回 CodeProcessExited，绝不调用 RegisterShortcut。
	opsRevoked := &fakeDesktopOps{}
	rRevoked := capimpl.New(capimpl.Config{})
	RegisterAll(rRevoked, Deps{
		DesktopOps: opsRevoked,
		RegisterInstanceCleanup: func(string, uint64, string, func()) bool {
			return false
		},
	})
	_, err := rRevoked.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+A"}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("pre-check revoked must return CodeProcessExited, got %v", err)
	}
	if opsRevoked.regCalls != 0 || opsRevoked.releaseCalls != 0 {
		t.Fatalf("pre-check revoked must not touch ops, got reg=%d release=%d", opsRevoked.regCalls, opsRevoked.releaseCalls)
	}

	// 2. 注册在途期间实例租约被撤销：复检返回 false，触发非阻塞 ReleaseShortcut 回滚且绝不调用阻塞 UnregisterShortcut。
	opsInFlight := &fakeDesktopOps{}
	rInFlight := capimpl.New(capimpl.Config{})
	var regCleanupCount int
	RegisterAll(rInFlight, Deps{
		DesktopOps: opsInFlight,
		RegisterInstanceCleanup: func(string, uint64, string, func()) bool {
			regCleanupCount++
			return regCleanupCount == 1
		},
	})
	_, err = rInFlight.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+A"}`),
	})
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("in-flight revoked must return CodeProcessExited, got %v", err)
	}
	if opsInFlight.regCalls != 1 || opsInFlight.lastGen != 7 {
		t.Fatalf("expected 1 register call with gen=7, got reg=%d gen=%d", opsInFlight.regCalls, opsInFlight.lastGen)
	}
	if opsInFlight.releaseCalls != 1 || opsInFlight.releasedID != "capture" || opsInFlight.releasedGen != 7 {
		t.Fatalf("expected non-blocking ReleaseShortcut(capture, 7), got calls=%d id=%q gen=%d",
			opsInFlight.releaseCalls, opsInFlight.releasedID, opsInFlight.releasedGen)
	}
	if opsInFlight.unregCalls != 0 {
		t.Fatalf("in-flight rollback must not call blocking UnregisterShortcut, got %d", opsInFlight.unregCalls)
	}

	// 3. 活跃注册后登记的清理闭包在撤销时仅调用非阻塞 ReleaseShortcut；显式 unregister 透传 instanceGen。
	opsActive := &fakeDesktopOps{}
	rActive := capimpl.New(capimpl.Config{})
	var savedCleanup func()
	var savedKey string
	RegisterAll(rActive, Deps{
		DesktopOps: opsActive,
		RegisterInstanceCleanup: func(_ string, _ uint64, key string, fn func()) bool {
			savedKey = key
			savedCleanup = fn
			return true
		},
	})
	if _, err := rActive.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapGlobalShortcut, Action: "register",
		Payload: json.RawMessage(`{"id":"capture","accelerator":"Alt+A"}`),
	}); err != nil {
		t.Fatalf("active register failed: %v", err)
	}
	if savedKey != "screenhost.shortcut:capture" || savedCleanup == nil {
		t.Fatalf("unexpected cleanup registration key=%q fnNil=%v", savedKey, savedCleanup == nil)
	}
	savedCleanup()
	if opsActive.releaseCalls != 1 || opsActive.unregCalls != 0 || opsActive.releasedGen != 7 {
		t.Fatalf("cleanup must invoke ReleaseShortcut only, got release=%d unreg=%d gen=%d",
			opsActive.releaseCalls, opsActive.unregCalls, opsActive.releasedGen)
	}
	if _, err := rActive.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapGlobalShortcut, Action: "unregister",
		Payload: json.RawMessage(`{"id":"capture"}`),
	}); err != nil {
		t.Fatalf("explicit unregister failed: %v", err)
	}
	if opsActive.unregCalls != 1 || opsActive.lastGen != 7 {
		t.Fatalf("explicit unregister must forward gen=7, got calls=%d gen=%d", opsActive.unregCalls, opsActive.lastGen)
	}
}
