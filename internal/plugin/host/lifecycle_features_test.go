package pluginhost

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type diagRecord struct {
	op       string
	pluginID string
	err      error
}

func manifestWithLifecycle(
	id, name string,
	mode pluginapi.ActivationMode,
	observe pluginapi.StewardObserveScope,
) pluginapi.Manifest {
	m := versionedEchoManifest(id, "1.0.0", name)
	if mode != "" {
		m.Activation = pluginapi.ActivationSpec{Mode: mode, Reason: "test activation"}
	}
	m.Observe = observe
	if observe == pluginapi.StewardObserveAll {
		m.Capabilities = []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionObserveAll}}
	}
	return m
}

func installSignedNodePlugin(t *testing.T, pluginDir, id, keyID string, priv ed25519.PrivateKey) string {
	t.Helper()
	script := []byte("export default {};\n")
	sum := sha256.Sum256(script)
	artPath := "dist/index.mjs"
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, script, 0o600); err != nil {
		t.Fatal(err)
	}
	m := versionedEchoManifest(id, "1.0.0", "Node Plugin")
	m.Runtime = pluginapi.RuntimeNode
	m.Artifacts = map[string]pluginapi.Artifact{
		"any": {
			Path:   artPath,
			SHA256: hex.EncodeToString(sum[:]),
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sig, err := SignManifest(raw, keyID, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sig, 0o600); err != nil {
		t.Fatal(err)
	}
	return pluginDir
}

func TestInitialEnabledFnReplaysDisabledStateOnColdStart(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.keep"),
		manifestWithLifecycle("vendor.keep", "Keep", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.off"),
		manifestWithLifecycle("vendor.off", "Off", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone), "k1", priv)

	host := New(Config{
		DataDir:  dataDir,
		Launcher: &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		InitialEnabledFn: func(pluginID string) bool {
			return pluginID != "vendor.off"
		},
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if st, ok := host.State("vendor.off"); !ok || st != StateDisabledByUser {
		t.Fatalf("vendor.off state = (%v, %v), want StateDisabledByUser", st, ok)
	}
	if st, ok := host.State("vendor.keep"); !ok || st != StateDiscovered {
		t.Fatalf("vendor.keep state = (%v, %v), want StateDiscovered", st, ok)
	}
	for _, p := range cat.Plugins {
		if p.ID == "vendor.off" && (p.Status != StatusDisabled || !p.UserDisabled) {
			t.Fatalf("vendor.off catalog entry should be disabled by user, got %+v", p)
		}
		if p.ID == "vendor.keep" && (p.Status != StatusEnabled || p.UserDisabled) {
			t.Fatalf("vendor.keep catalog entry should be enabled, got %+v", p)
		}
	}
	if _, err := host.Call(context.Background(), "vendor.off/echo", json.RawMessage(`{}`)); err == nil {
		t.Fatal("disabled plugin call must fail")
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("expected permission_denied for cold-disabled plugin, got %v", err)
		}
	}
	if host.Stats().LaunchAttempts != 0 {
		t.Fatalf("cold-disabled onStartup plugin must never auto-launch, got %d attempts", host.Stats().LaunchAttempts)
	}

	// 显式启用后即使再次 Refresh，InitialEnabledFn 绝不覆写已存在的用户选择。
	if err := host.SetUserEnabled(context.Background(), "vendor.off", true); err != nil {
		t.Fatalf("SetUserEnabled(true) failed: %v", err)
	}
	if _, err := host.Call(context.Background(), "vendor.off/echo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("call after explicit re-enable failed: %v", err)
	}
	cat2, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("second Refresh failed: %v", err)
	}
	for _, p := range cat2.Plugins {
		if p.ID == "vendor.off" && (p.Status != StatusEnabled || p.UserDisabled) {
			t.Fatalf("Refresh must not overwrite explicit SetUserEnabled(true), got %+v", p)
		}
	}
}

func TestActivationOnStartupPrewarmMaxRunningDepsAndServiceConflict(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.auto1"),
		manifestWithLifecycle("vendor.auto1", "Auto 1", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.auto2"),
		manifestWithLifecycle("vendor.auto2", "Auto 2", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.auto3"),
		manifestWithLifecycle("vendor.auto3", "Auto 3", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.demand"),
		manifestWithLifecycle("vendor.demand", "Demand", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)

	var (
		diagMu sync.Mutex
		diags  []diagRecord
	)
	recordDiag := func(op, pluginID string, err error) {
		diagMu.Lock()
		diags = append(diags, diagRecord{op: op, pluginID: pluginID, err: err})
		diagMu.Unlock()
	}
	hasDiag := func(op, pluginID string) bool {
		diagMu.Lock()
		defer diagMu.Unlock()
		for _, d := range diags {
			if d.op == op && d.pluginID == pluginID {
				return true
			}
		}
		return false
	}

	host := New(Config{
		DataDir:      dataDir,
		MaxRunning:   2,
		Launcher:     &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		OnDiagnostic: recordDiag,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	// Refresh 异步触发 StartAutoPlugins：前 2 个常驻插件就绪，第 3 个受 MaxRunning=2 限流并记诊断，onDemand 不启动。
	waitUntil(t, 2*time.Second, func() bool {
		_, alive1 := host.RunningPID("vendor.auto1")
		_, alive2 := host.RunningPID("vendor.auto2")
		return alive1 && alive2 && hasDiag("auto_start", "vendor.auto3")
	}, "auto1 & auto2 ready and auto3 MaxRunning diagnostic")

	if _, alive := host.RunningPID("vendor.auto3"); alive {
		t.Fatal("vendor.auto3 must not exceed MaxRunning=2")
	}
	if _, alive := host.RunningPID("vendor.demand"); alive {
		t.Fatal("onDemand plugin must not be started by StartAutoPlugins")
	}

	// 将 auto2 置入 waiting_deps 释放进程名额后，再次调用 StartAutoPlugins 拉起 auto3，同时保留 auto2 停机。
	host.SetWaitingDeps("vendor.auto2", true, "missing services: svc.core")
	if _, alive := host.RunningPID("vendor.auto2"); alive {
		t.Fatal("SetWaitingDeps(true) must stop vendor.auto2")
	}
	host.StartAutoPlugins(context.Background())
	if _, alive := host.RunningPID("vendor.auto3"); !alive {
		t.Fatal("StartAutoPlugins should launch vendor.auto3 once a slot is freed")
	}
	if st, _ := host.State("vendor.auto2"); st != StateWaitingDeps {
		t.Fatalf("vendor.auto2 expected StateWaitingDeps, got %v", st)
	}

	// 状态未变化时重复调用 SetWaitingDeps 不得触发无意义的目录变更通知风暴。
	var catalogNotifs atomic.Int32
	host.SetCatalogChangedCallback(func() { catalogNotifs.Add(1) })
	host.SetWaitingDeps("vendor.auto2", true, "missing services: svc.core")
	host.SetWaitingDeps("vendor.demand", false, "")
	if got := catalogNotifs.Load(); got != 0 {
		t.Fatalf("no-op SetWaitingDeps must not notify catalog changed, got %d", got)
	}
	host.SetWaitingDeps("vendor.auto2", false, "")
	if got := catalogNotifs.Load(); got != 1 {
		t.Fatalf("transitioning SetWaitingDeps(false) should notify once, got %d", got)
	}
	host.SetCatalogChangedCallback(nil)

	// 记录与清除命名服务冲突诊断：重复相同内容不重复告警，清空后从快照移除。
	host.SetServiceConflict("svc.shared", "service claimed by alpha and beta")
	host.SetServiceConflict("svc.shared", "service claimed by alpha and beta")
	conflicts := host.ServiceConflicts()
	if conflicts["svc.shared"] != "service claimed by alpha and beta" {
		t.Fatalf("ServiceConflicts() = %v, want recorded diagnostic", conflicts)
	}
	diagMu.Lock()
	conflictCount := 0
	for _, d := range diags {
		if d.op == "service_conflict" && d.pluginID == "svc.shared" {
			conflictCount++
		}
	}
	diagMu.Unlock()
	if conflictCount != 1 {
		t.Fatalf("expected exactly 1 deduplicated service_conflict diagnostic, got %d", conflictCount)
	}
	host.SetServiceConflict("svc.shared", "")
	if got := host.ServiceConflicts(); len(got) != 0 {
		t.Fatalf("expected ServiceConflicts cleared, got %v", got)
	}
}

func TestEmitSessionEventToTargetedDeliveryOnly(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.obs-a"),
		manifestWithLifecycle("vendor.obs-a", "Obs A", pluginapi.ActivationOnDemand, pluginapi.StewardObserveAll), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.obs-b"),
		manifestWithLifecycle("vendor.obs-b", "Obs B", pluginapi.ActivationOnDemand, pluginapi.StewardObserveAll), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.obs-idle"),
		manifestWithLifecycle("vendor.obs-idle", "Obs Idle", pluginapi.ActivationOnDemand, pluginapi.StewardObserveAll), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.no-obs"),
		manifestWithLifecycle("vendor.no-obs", "No Obs", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)

	gotA := make(chan pluginapi.SessionEventBody, 4)
	gotB := make(chan pluginapi.SessionEventBody, 4)
	launcher := &inProcMockLauncher{
		apiRange: pluginapi.V2_0Range,
		onSessionEvent: func(_ <-chan struct{}, img VerifiedImage, ev pluginapi.SessionEventBody) {
			switch img.PluginID {
			case "vendor.obs-a":
				gotA <- ev
			case "vendor.obs-b":
				gotB <- ev
			}
		},
	}

	host := New(Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	for _, id := range []string{"vendor.obs-a", "vendor.obs-b", "vendor.no-obs"} {
		if _, err := host.Call(context.Background(), id+"/echo", json.RawMessage(`{}`)); err != nil {
			t.Fatalf("boot %s failed: %v", id, err)
		}
	}

	// 定向发往 obs-a，随后定向发往 obs-b：验证 obs-b 收到的第一条即专属事件，零交叉广播。
	evA := pluginapi.SessionEventBody{Event: "draft.updated", SessionID: "s-only-a", Draft: "hello-a"}
	if err := host.EmitSessionEventTo("vendor.obs-a", evA); err != nil {
		t.Fatalf("EmitSessionEventTo(obs-a) failed: %v", err)
	}
	evB := pluginapi.SessionEventBody{Event: "draft.updated", SessionID: "s-only-b", Draft: "hello-b"}
	if err := host.EmitSessionEventTo("vendor.obs-b", evB); err != nil {
		t.Fatalf("EmitSessionEventTo(obs-b) failed: %v", err)
	}

	select {
	case got := <-gotA:
		if got.SessionID != "s-only-a" || got.Draft != "hello-a" {
			t.Fatalf("obs-a received unexpected event: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for obs-a session event")
	}
	select {
	case got := <-gotB:
		if got.SessionID != "s-only-b" || got.Draft != "hello-b" {
			t.Fatalf("obs-b received unexpected event (possible cross-broadcast): %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for obs-b session event")
	}

	// 未运行的观察者不冷启动、直接返回 nil。
	if err := host.EmitSessionEventTo("vendor.obs-idle", evA); err != nil {
		t.Fatalf("EmitSessionEventTo on idle plugin expected nil, got %v", err)
	}
	if _, alive := host.RunningPID("vendor.obs-idle"); alive {
		t.Fatal("EmitSessionEventTo must not cold-start idle plugin")
	}

	// 未声明 observe=all 或未知插件必须返回明确错误码。
	if err := host.EmitSessionEventTo("vendor.no-obs", evA); err == nil {
		t.Fatal("expected permission_denied for non-observer plugin")
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("expected CodePermissionDenied, got %v", err)
		}
	}
	if err := host.EmitSessionEventTo("vendor.missing", evA); err == nil {
		t.Fatal("expected not_found for unknown plugin")
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
			t.Fatalf("expected CodeNotFound, got %v", err)
		}
	}
}

func TestRestartPluginOnDemandAndOnStartup(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.demand"),
		manifestWithLifecycle("vendor.demand", "Demand", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.resident"),
		manifestWithLifecycle("vendor.resident", "Resident", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone), "k1", priv)

	host := New(Config{
		DataDir:  dataDir,
		Launcher: &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	waitUntil(t, 2*time.Second, func() bool {
		_, alive := host.RunningPID("vendor.resident")
		return alive
	}, "resident auto-start")
	pidRes1, _ := host.RunningPID("vendor.resident")

	if _, err := host.Call(context.Background(), "vendor.demand/echo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("boot demand plugin failed: %v", err)
	}
	pidDem1, ok := host.RunningPID("vendor.demand")
	if !ok {
		t.Fatal("expected running PID for vendor.demand")
	}

	// onDemand 插件重启后优雅停机、不立即拉起，待下次调用懒启动新 PID。
	if err := host.RestartPlugin(context.Background(), "vendor.demand"); err != nil {
		t.Fatalf("RestartPlugin(demand) failed: %v", err)
	}
	if _, alive := host.RunningPID("vendor.demand"); alive {
		t.Fatal("onDemand plugin must remain stopped after RestartPlugin until next call")
	}
	if _, err := host.Call(context.Background(), "vendor.demand/echo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("lazy restart call failed: %v", err)
	}
	pidDem2, ok := host.RunningPID("vendor.demand")
	if !ok || pidDem2 == pidDem1 {
		t.Fatalf("expected fresh PID after demand restart, prev=%d got=%d ok=%v", pidDem1, pidDem2, ok)
	}

	// ActivationOnStartup 插件重启后优雅回收旧 PID 并立刻拉起新 PID。
	if err := host.RestartPlugin(context.Background(), "vendor.resident"); err != nil {
		t.Fatalf("RestartPlugin(resident) failed: %v", err)
	}
	pidRes2, ok := host.RunningPID("vendor.resident")
	if !ok || pidRes2 == pidRes1 {
		t.Fatalf("expected resident plugin relaunched with new PID, prev=%d got=%d ok=%v", pidRes1, pidRes2, ok)
	}

	// 处于 waiting_deps 的常驻插件重启仅确保停机，绝不重新拉起。
	host.SetWaitingDeps("vendor.resident", true, "missing svc.upstream")
	if err := host.RestartPlugin(context.Background(), "vendor.resident"); err != nil {
		t.Fatalf("RestartPlugin(waiting_deps) failed: %v", err)
	}
	if _, alive := host.RunningPID("vendor.resident"); alive {
		t.Fatal("waiting_deps plugin must not relaunch during RestartPlugin")
	}
}

func TestNodeBinaryResolverContextInterruptedByHostClose(t *testing.T) {
	pub, priv := generateTestKeypair(t)

	// NodeBinaryResolver(ctx) 必须透传启动 startCtx，Host.Close() 可即时打断阻塞下载。
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	installSignedNodePlugin(t, filepath.Join(pluginsDir, "vendor.node"), "vendor.node", "k1", priv)

	resolverEntered := make(chan struct{})
	resolverCtxCancelled := make(chan struct{})
	host := New(Config{
		DataDir:  dataDir,
		Launcher: &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	host.SetNodeBinaryResolver(func(ctx context.Context) (string, error) {
		close(resolverEntered)
		<-ctx.Done()
		close(resolverCtxCancelled)
		return "", ctx.Err()
	})

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	callErrCh := make(chan error, 1)
	go func() {
		_, err := host.Call(context.Background(), "vendor.node/echo", json.RawMessage(`{}`))
		callErrCh <- err
	}()

	select {
	case <-resolverEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for NodeBinaryResolver(ctx) to be invoked")
	}

	if err := host.Close(context.Background()); err != nil {
		t.Fatalf("Host.Close during blocked NodeBinaryResolver failed: %v", err)
	}
	select {
	case <-resolverCtxCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("NodeBinaryResolver ctx was not cancelled by Host.Close")
	}
	callErr := <-callErrCh
	var perr *pluginapi.Error
	if !errors.As(callErr, &perr) || perr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("expected CodeProcessExited after Host.Close, got %v", callErr)
	}
	if host.Stats().LaunchAttempts != 0 {
		t.Fatalf("aborted node resolution must have 0 launch attempts, got %d", host.Stats().LaunchAttempts)
	}
}

func TestMaxRunningRepeatedCodeBusyDoesNotSpamCatalogChanged(t *testing.T) {
	if defaultMaxRunningProcesses < 16 {
		t.Fatalf("expected defaultMaxRunningProcesses >= 16, got %d", defaultMaxRunningProcesses)
	}

	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.busy1"),
		manifestWithLifecycle("vendor.busy1", "Busy 1", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "vendor.busy2"),
		manifestWithLifecycle("vendor.busy2", "Busy 2", pluginapi.ActivationOnDemand, pluginapi.StewardObserveNone), "k1", priv)

	var catalogChanges atomic.Int32
	host := New(Config{
		DataDir:          dataDir,
		MaxRunning:       1,
		Launcher:         &inProcMockLauncher{apiRange: pluginapi.V2_0Range},
		OnCatalogChanged: func() { catalogChanges.Add(1) },
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if _, err := host.Call(context.Background(), "vendor.busy1/echo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("vendor.busy1 Call failed: %v", err)
	}

	before := catalogChanges.Load()
	for i := 0; i < 6; i++ {
		_, err := host.Call(context.Background(), "vendor.busy2/echo", json.RawMessage(`{}`))
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeBusy {
			t.Fatalf("attempt %d: expected CodeBusy, got %v", i, err)
		}
	}
	// 首次命中 CodeBusy 最多更新 1 次目录以呈现故障诊断，后续重复命中必须零广播，严禁产生目录风暴。
	if delta := catalogChanges.Load() - before; delta > 1 {
		t.Fatalf("repeated CodeBusy retries must emit at most 1 catalog change, got %d", delta)
	}
}

func TestQuarantinedOnStartupPluginBlockedFromAutoStartAndCalls(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	plugDir := filepath.Join(pluginsDir, "vendor.quarantine-auto")

	// 先以未授权密钥签名安装，使 Refresh 在触发任何 StartAutoPlugins 前即自然落入 StateQuarantined（零竞态）。
	_, roguePriv := generateTestKeypair(t)
	m := manifestWithLifecycle("vendor.quarantine-auto", "Quarantine Auto", pluginapi.ActivationOnStartup, pluginapi.StewardObserveNone)
	installSignedManifestPlugin(t, plugDir, m, "k1", roguePriv)

	launcher := &inProcMockLauncher{
		apiRange: pluginapi.V2_0Range,
	}
	host := New(Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	host.StartAutoPlugins(context.Background())
	if starts := launcher.nextPID.Load(); starts != 0 {
		t.Fatalf("quarantined onStartup plugin must not auto-start, starts=%d", starts)
	}
	// M4a: 手工停用再启用绝不得绕过隔离态。
	if err := host.SetUserEnabled(context.Background(), "vendor.quarantine-auto", false); err != nil {
		t.Fatalf("SetUserEnabled(false) on quarantined: %v", err)
	}
	if err := host.SetUserEnabled(context.Background(), "vendor.quarantine-auto", true); err != nil {
		t.Fatalf("SetUserEnabled(true) on quarantined: %v", err)
	}
	host.StartAutoPlugins(context.Background())
	if starts := launcher.nextPID.Load(); starts != 0 {
		t.Fatalf("toggle disable->enable must not bypass quarantine, starts=%d", starts)
	}
	_, err := host.Call(context.Background(), "vendor.quarantine-auto/echo", json.RawMessage(`{}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("quarantined plugin call must be rejected with CodeUntrusted, got %v", err)
	}
	if starts := launcher.nextPID.Load(); starts != 0 {
		t.Fatalf("quarantined plugin call must not launch process, starts=%d", starts)
	}

	// M4b: 恢复可信签名后刷新目录，即使安装代际与源码相同也必须重新核验并解除隔离。
	installSignedManifestPlugin(t, plugDir, m, "k1", priv)
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh after trust restore failed: %v", err)
	}
	if _, err := host.Call(context.Background(), "vendor.quarantine-auto/echo", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("restored plugin must recover from quarantine on Refresh, got %v", err)
	}
}
