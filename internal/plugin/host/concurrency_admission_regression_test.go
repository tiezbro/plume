// concurrency_admission_regression_test.go 覆盖全局并发准入上限、v2 四通道零阻塞与取消宽限回归测试。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// P0-1a：两个不同插件并发冷启动、上限设为 1 时，原子名额预留确保仅 1 个成功、另 1 个返 busy、存活进程严格为 1。
func TestP0_1_ConcurrentGlobalAdmissionMaxOne(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{ID: "fixture.one", KeyID: "k1", PrivateKey: priv})
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{ID: "fixture.two", KeyID: "k1", PrivateKey: priv})

	base := newTestControlledLauncher(stagingDir, binSHA)
	firstEntered := make(chan struct{}, 2)
	releaseFirst := make(chan struct{})
	var enteredOnce sync.Once

	gl := &gatedLauncher{
		inner: base,
		onLaunch: func(ctx context.Context, _ VerifiedImage) error {
			enteredOnce.Do(func() { firstEntered <- struct{}{} })
			select {
			case <-releaseFirst:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   gl,
		MaxRunning: 1,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		base.assertZeroResidualProcesses(t)
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	errCh1 := make(chan error, 1)
	go func() {
		_, err := host.Call(context.Background(), "fixture.one/echo", json.RawMessage(`{"text":"first"}`))
		errCh1 <- err
	}()
	// 确保 fixture.one 正在 Starting（尚未完成 Launch/Handshake）。
	<-firstEntered

	// 此时第二个不同插件并发冷启动：因全局上限=1 已被原子预留，必须立刻返回 busy。
	_, err2 := host.Call(context.Background(), "fixture.two/echo", json.RawMessage(`{"text":"second"}`))
	close(releaseFirst)
	err1 := <-errCh1

	if err1 != nil {
		t.Fatalf("first plugin cold start expected success, got %v", err1)
	}
	var perr *pluginapi.Error
	if !errors.As(err2, &perr) || perr.Code != pluginapi.CodeBusy {
		t.Fatalf("second concurrent plugin with max=1 expected busy, got %v", err2)
	}
	if got := gl.launched.Load(); got != 1 {
		t.Fatalf("expected exactly 1 child launched with max=1, got %d", got)
	}
	if got := host.Stats().RunningProcs; got != 1 {
		t.Fatalf("expected live processes == 1, got %d", got)
	}
}

// P0-1c：v2 四通道有界并发验证：
// 1. 清单声明 maxToolConcurrency=2 时，2 个慢工具可同时并发进入插件且不互阻；
// 2. 第 3 个并发工具超额时立即返回可重试 busy（retryAfterMs:100）；
// 3. 工具槽全满阻塞期间，界面通道 InvokeUIRPC 与事件通道 Emit 均零阻塞完成派发。
func TestP0_1_FourChannelConcurrencyAndZeroBlocking(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")

	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "fixture.conc"), pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "fixture.conc",
		Version:         "2.0.0",
		DisplayName:     "Concurrent External",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Tools: []pluginapi.ToolDef{{
			Name:        "echo",
			Title:       "Echo",
			Description: "Concurrent blocking echo tool",
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string"}},"required":["text"]}`),
		}},
		Events: []pluginapi.EventHook{pluginapi.EventSessionOpened},
		Limits: &pluginapi.ResourceLimits{MaxToolConcurrency: 2},
	}, "k1", priv)

	toolEntered := make(chan string, 4)
	toolRelease := make(chan struct{})
	hookStarted := make(chan struct{}, 1)
	hookRelease := make(chan struct{})
	var (
		hookDone         atomic.Int32
		closeToolRelease sync.Once
		closeHookRelease sync.Once
	)
	t.Cleanup(func() {
		closeToolRelease.Do(func() { close(toolRelease) })
		closeHookRelease.Do(func() { close(hookRelease) })
	})

	launcher := &inProcMockLauncher{
		apiRange:        pluginapi.V2_0Range,
		toolConcurrency: 2,
		onTool: func(stopCh <-chan struct{}, _ VerifiedImage, call pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error) {
			toolEntered <- string(call.Input)
			select {
			case <-toolRelease:
			case <-stopCh:
				return nil, pluginapi.NewError(pluginapi.CodeCancelled, "stopped")
			}
			return call.Input, nil
		},
		onUIRPC: func(_ <-chan struct{}, _ VerifiedImage, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, *pluginapi.Error) {
			res, _ := json.Marshal(map[string]any{"ok": true, "method": req.Method})
			return pluginapi.UIRPCResponse{Result: res}, nil
		},
		onHook: func(stopCh <-chan struct{}, _ VerifiedImage, _ pluginapi.HookEvent) {
			select {
			case hookStarted <- struct{}{}:
			default:
			}
			select {
			case <-hookRelease:
			case <-stopCh:
				return
			}
			hookDone.Add(1)
		},
	}

	host := New(Config{
		DataDir:  dataDir,
		Launcher: launcher,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 1. 启动 2 个阻塞工具调用，验证两者可同时并发进入插件处理逻辑。
	call1Done := make(chan error, 1)
	call2Done := make(chan error, 1)
	go func() {
		_, err := host.Call(context.Background(), "fixture.conc/echo", json.RawMessage(`{"text":"first"}`))
		call1Done <- err
	}()
	go func() {
		_, err := host.Call(context.Background(), "fixture.conc/echo", json.RawMessage(`{"text":"second"}`))
		call2Done <- err
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-toolEntered:
		case <-time.After(2 * time.Second):
			t.Fatalf("expected 2 concurrent tool calls to enter plugin simultaneously, only saw %d", i)
		}
	}

	// 2. 工具并发槽已满（2/2）：第 3 个并发工具必须立刻返回可重试 CodeBusy。
	_, thirdErr := host.Call(context.Background(), "fixture.conc/echo", json.RawMessage(`{"text":"third"}`))
	var perr *pluginapi.Error
	if !errors.As(thirdErr, &perr) || perr.Code != pluginapi.CodeBusy || !perr.Retryable || perr.RetryAfterMs != 100 {
		t.Fatalf("third simultaneous call over concurrency limit expected busy, got %v", thirdErr)
	}

	// 3. 在 2 个慢工具占满全部工具槽期间，界面通道 MountUI 与 InvokeUIRPC 必须零阻塞立刻完成。
	rpcCtx, rpcCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer rpcCancel()
	_, mountGen, mountErr := host.MountUI(rpcCtx, "fixture.conc", pluginapi.UIMountRequest{
		SurfaceID: "panel-1",
		SlotID:    "panel",
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	})
	if mountErr != nil || mountGen == "" {
		t.Fatalf("MountUI blocked or failed during full tool slots: gen=%q err=%v", mountGen, mountErr)
	}
	rpcResp, rpcErr := host.InvokeUIRPC(rpcCtx, "fixture.conc", mountGen, 1, pluginapi.UIRPCRequest{
		SurfaceID: "panel-1",
		Method:    "status.ping",
		Args:      json.RawMessage(`{}`),
	})
	if rpcErr != nil || !json.Valid(rpcResp.Result) {
		t.Fatalf("InvokeUIRPC blocked or failed during full tool slots: resp=%+v err=%v", rpcResp, rpcErr)
	}

	// 4. 在 2 个慢工具仍占满全部工具槽期间，事件通道 Emit 立即返回且真实送达插件 OnHook。
	t0 := time.Now()
	host.Emit(pluginapi.HookEvent{Name: pluginapi.EventSessionOpened, EventID: "e-conc", SessionID: "s1"})
	if elapsed := time.Since(t0); elapsed > 50*time.Millisecond {
		t.Fatalf("Emit blocked while tool slots full: elapsed=%v", elapsed)
	}
	select {
	case <-hookStarted:
	case <-time.After(1 * time.Second):
		t.Fatal("async hook did not reach plugin while tool slots were occupied")
	}
	closeHookRelease.Do(func() { close(hookRelease) })
	waitUntil(t, 1*time.Second, func() bool { return hookDone.Load() == 1 }, "slow hook completion during full tool slots")

	// 5. 放行 2 个并发工具，确认全部成功且仅启动过 1 个进程。
	closeToolRelease.Do(func() { close(toolRelease) })
	if err := <-call1Done; err != nil {
		t.Fatalf("first concurrent tool call failed: %v", err)
	}
	if err := <-call2Done; err != nil {
		t.Fatalf("second concurrent tool call failed: %v", err)
	}
	if host.Stats().LaunchAttempts != 1 {
		t.Fatalf("expected exactly 1 process launch, got %d", host.Stats().LaunchAttempts)
	}
}

// P0-2a：对端在宿主截止前返回 deadline_exceeded / cancelled 终态错误时，必须立即释放业务槽，绝不卡死后续调用。
func TestP0_2_PeerTerminalDeadlineAndCancelledReleaseSlot(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{ID: "fixture.term", KeyID: "k1", PrivateKey: priv})

	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:     dataDir,
		StagingDir:  stagingDir,
		Launcher:    launcher,
		CancelGrace: 50 * time.Millisecond,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 连续测试 4 次对端直接返回 deadline_exceeded 与 cancelled：每次后不仅立刻可用，也不应错误触发熔断。
	for i, code := range []pluginapi.Code{
		pluginapi.CodeDeadlineExceeded,
		pluginapi.CodeCancelled,
		pluginapi.CodeDeadlineExceeded,
		pluginapi.CodeDeadlineExceeded,
	} {
		_, err := host.Call(context.Background(), "fixture.term/return_err", json.RawMessage(fmt.Sprintf(`{"code":%q}`, code)))
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != code {
			t.Fatalf("case %d expected peer terminal %s, got %v", i, code, err)
		}
		if i == 0 {
			// 即便跨过 50ms CancelGrace 宽限期，也不应出现槽位残留或误杀进程（以跨窗口真实 RPC 代替裸 sleep 验证进程与 PID 持续存活）。
			pidBefore, ok := host.RunningPID("fixture.term")
			if !ok {
				t.Fatal("expected running PID after peer terminal error")
			}
			probeRes, probeErr := host.Call(context.Background(), "fixture.term/echo", json.RawMessage(`{"text":"across_grace","delay_ms":80}`))
			if probeErr != nil {
				t.Fatalf("echo spanning CancelGrace window failed (spurious kill or leaked slot): %v", probeErr)
			}
			var probeOut struct {
				Text string `json:"text"`
				PID  int    `json:"pid"`
			}
			if uerr := json.Unmarshal(probeRes.Output, &probeOut); uerr != nil || probeOut.Text != "across_grace" || probeOut.PID != pidBefore {
				t.Fatalf("expected same PID=%d across CancelGrace window, got out=%+v err=%v", pidBefore, probeOut, uerr)
			}
		}
		res, err := host.Call(context.Background(), "fixture.term/echo", json.RawMessage(`{"text":"fresh"}`))
		if err != nil {
			t.Fatalf("fresh echo after peer terminal %s failed (slot leaked or tripped breaker): %v", code, err)
		}
		if string(res.Output) == "" {
			t.Fatal("empty echo output")
		}
	}
}

// P0-2b：预先已取消的 context 冷调用零启动、不计熔断；握手期用户主动取消同样中性不计熔断。
func TestP0_2_PreCancelledAndHandshakeCancelAreNeutral(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{ID: "fixture.cancel", KeyID: "k1", PrivateKey: priv})

	base := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   base,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		base.assertZeroResidualProcesses(t)
	})
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 1. 连续 3 次传入预先已取消的 ctx 冷调用：必须返回 cancelled、LaunchAttempts == 0、不触发熔断。
	for i := 0; i < 3; i++ {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := host.Call(cctx, "fixture.cancel/echo", json.RawMessage(`{"text":"never"}`))
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCancelled {
			t.Fatalf("pre-cancelled call #%d expected cancelled, got %v", i, err)
		}
	}
	if got := host.Stats().LaunchAttempts; got != 0 {
		t.Fatalf("pre-cancelled cold calls must have 0 launch attempts, got %d", got)
	}

	// 随后普通调用必须正常成功（绝不 circuit_open）。
	res, err := host.Call(context.Background(), "fixture.cancel/echo", json.RawMessage(`{"text":"ok"}`))
	if err != nil {
		t.Fatalf("ordinary call after 3 pre-cancelled requests failed: %v", err)
	}
	if string(res.Output) == "" {
		t.Fatal("empty echo output")
	}

	// 2. 握手期连续 3 次用户主动取消：同样中性不计入熔断。
	base.setPluginEnv("fixture.cancel", "FIXTURE_MODE=hang_hello")
	_ = host.Close(context.Background())

	helloSent := make(chan struct{}, 4)
	host2 := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   &helloWriteNotifyLauncher{inner: base, onHelloWrite: helloSent},
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"fixture."}}},
		},
	})
	t.Cleanup(func() { _ = host2.Close(context.Background()) })
	if _, err := host2.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		hctx, hcancel := context.WithCancel(context.Background())
		callDone := make(chan struct{})
		go func() {
			select {
			case <-helloSent:
				hcancel()
			case <-callDone:
			}
		}()
		_, err := host2.Call(hctx, "fixture.cancel/echo", json.RawMessage(`{"text":"hs"}`))
		close(callDone)
		hcancel()
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeCancelled {
			t.Fatalf("handshake caller cancel #%d expected cancelled, got %v", i, err)
		}
	}
	base.setPluginEnv("fixture.cancel") // 恢复正常模式
	if _, err := host2.Call(context.Background(), "fixture.cancel/echo", json.RawMessage(`{"text":"after_hs_cancel"}`)); err != nil {
		t.Fatalf("ordinary call after 3 handshake caller cancels must succeed (not circuit_open): %v", err)
	}
}
