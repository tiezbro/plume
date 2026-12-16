// trust_revocation_regression_test.go 覆盖跨代签名撤销与冷启动握手窗口期信任校验回归测试。
package pluginhost

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// P0-5b：签名撤销必须按各代自身 signerKeyID 精准处理：
// 1. 撤销旧代签名 key 时，即便旧代正处于忙退役（retired）也必须立即摘除停止，不等在途调用自然结束；
// 2. 在用当前代签名 key 仍受信时，磁盘出现用另一把已撤销 key 签名的新候选被拒，绝不可误停或退休仍在服务的受信当前代。
func TestP0_5_RefreshTrustAcrossGenerations(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)

	t.Run("retired_shutdown", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.retire", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		launcher := newTestControlledLauncher(stagingDir, binSHA)
		host := New(Config{
			DataDir:       dataDir,
			StagingDir:    stagingDir,
			Launcher:      launcher,
			ShutdownGrace: 500 * time.Millisecond,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}}},
			},
		})
		t.Cleanup(func() {
			_ = host.Close(context.Background())
			launcher.assertZeroResidualProcesses(t)
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}

		// 启动 v1.0.0 并发起一个不会自行结束的忙调用（wait_cancel）。
		if _, err := host.Call(context.Background(), "fixture.retire/echo", json.RawMessage(`{"text":"boot"}`)); err != nil {
			t.Fatalf("v1.0.0 boot failed: %v", err)
		}
		busyCallCh := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, err := host.Call(ctx, "fixture.retire/wait_cancel", json.RawMessage(`{}`))
			busyCallCh <- err
		}()
		waitUntil(t, 2*time.Second, func() bool {
			host.mu.RLock()
			ep := host.externals["fixture.retire"]
			host.mu.RUnlock()
			if ep == nil {
				return false
			}
			ep.mu.Lock()
			inst := ep.activeInst
			ep.mu.Unlock()
			if inst == nil {
				return false
			}
			inst.mu.Lock()
			busy := inst.isBusyLocked()
			inst.mu.Unlock()
			return busy
		}, "v1.0.0 entered busy wait_cancel call")

		// 升级到同密钥 keyA 签名的 v1.0.1 并 Refresh：忙中的 v1.0.0 进入 ep.retired 等待排干。
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.retire", Version: "1.0.1", KeyID: "keyA", PrivateKey: privA,
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		host.mu.RLock()
		ep := host.externals["fixture.retire"]
		host.mu.RUnlock()
		ep.mu.Lock()
		retiredCount := len(ep.retired)
		ep.mu.Unlock()
		if retiredCount != 1 {
			t.Fatalf("expected 1 busy retired generation before revoke, got %d", retiredCount)
		}

		// 撤销 keyA 并 Refresh：目录禁用且忙退役实例必须被立即摘除并停止。
		host.cfg.TrustPolicy.Keys[0].Revoked = true
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled {
			t.Fatalf("expected revoked plugin disabled in catalog, got %+v", cat.Plugins)
		}
		ep.mu.Lock()
		retiredAfter := len(ep.retired)
		ep.mu.Unlock()
		if retiredAfter != 0 {
			t.Fatalf("revoked retired generation was not removed and stopped: retired=%d", retiredAfter)
		}
		select {
		case err := <-busyCallCh:
			if err == nil {
				t.Fatal("busy call on revoked retired generation must fail")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("busy call on revoked retired generation was not terminated promptly")
		}
		if got := host.Stats().RunningProcs; got != 0 {
			t.Fatalf("expected 0 running procs after revoking retired generation, got %d", got)
		}
	})

	t.Run("retired_shutdown_keep_trusted_v2", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		pubB, privB := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.split", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		launcher := newTestControlledLauncher(stagingDir, binSHA)
		host := New(Config{
			DataDir:       dataDir,
			StagingDir:    stagingDir,
			Launcher:      launcher,
			ShutdownGrace: 500 * time.Millisecond,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{
					{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}},
					{KeyID: "keyB", PublicKey: pubB, AllowedPrefixes: []string{"fixture."}},
				},
			},
		})
		t.Cleanup(func() {
			_ = host.Close(context.Background())
			launcher.assertZeroResidualProcesses(t)
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "fixture.split/echo", json.RawMessage(`{"text":"v1"}`)); err != nil {
			t.Fatal(err)
		}
		busyCallCh := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, err := host.Call(ctx, "fixture.split/wait_cancel", json.RawMessage(`{}`))
			busyCallCh <- err
		}()
		waitUntil(t, 2*time.Second, func() bool {
			host.mu.RLock()
			ep := host.externals["fixture.split"]
			host.mu.RUnlock()
			if ep == nil {
				return false
			}
			ep.mu.Lock()
			inst := ep.activeInst
			ep.mu.Unlock()
			if inst == nil {
				return false
			}
			inst.mu.Lock()
			busy := inst.isBusyLocked()
			inst.mu.Unlock()
			return busy
		}, "v1.0.0 busy")

		// 用仍受信的 keyB 部署 v1.0.1，v1.0.0 (keyA) 退入 retired。
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.split", Version: "1.0.1", KeyID: "keyB", PrivateKey: privB,
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}

		// 仅撤销旧代 keyA，保留新代 keyB：v1.0.0 忙退役实例必须立即停止，而 v1.0.1 (keyB) 继续可用。
		host.cfg.TrustPolicy.Keys[0].Revoked = true
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].Version != "1.0.1" {
			t.Fatalf("trusted keyB v1.0.1 must remain enabled, got %+v", cat.Plugins)
		}
		select {
		case err := <-busyCallCh:
			if err == nil {
				t.Fatal("revoked keyA retired call must fail")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("revoked keyA retired instance was not terminated")
		}
		// keyB 的 v1.0.1 仍可正常调用。
		if _, err := host.Call(context.Background(), "fixture.split/echo", json.RawMessage(`{"text":"v2_ok"}`)); err != nil {
			t.Fatalf("trusted keyB v1.0.1 call failed: %v", err)
		}
	})

	t.Run("keep_trusted_current", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		pubB, privB := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.keep", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		launcher := newTestControlledLauncher(stagingDir, binSHA)
		host := New(Config{
			DataDir:    dataDir,
			StagingDir: stagingDir,
			Launcher:   launcher,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{
					{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}, Revoked: false},
					{KeyID: "keyB", PublicKey: pubB, AllowedPrefixes: []string{"fixture."}, Revoked: true},
				},
			},
		})
		t.Cleanup(func() {
			_ = host.Close(context.Background())
			launcher.assertZeroResidualProcesses(t)
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "fixture.keep/echo", json.RawMessage(`{"text":"v1"}`)); err != nil {
			t.Fatalf("initial trusted call failed: %v", err)
		}
		oldPID, ok := host.RunningPID("fixture.keep")
		if !ok || oldPID <= 0 {
			t.Fatal("expected live PID for trusted keyA v1.0.0")
		}
		oldGen, ok := host.InstanceGeneration("fixture.keep")
		if !ok {
			t.Fatal("expected instance generation for trusted keyA v1.0.0")
		}

		// 磁盘写入由已撤销 keyB 签名的新候选 v1.0.1，刷新必须仅拒绝候选，完整保留 keyA 的在用实例继续服务。
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.keep", Version: "1.0.1", KeyID: "keyB", PrivateKey: privB,
		})
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].Version != "1.0.0" {
			t.Fatalf("trusted keyA v1.0.0 must stay enabled in catalog after rejecting revoked keyB candidate, got %+v", cat.Plugins)
		}
		nowPID, alive := host.RunningPID("fixture.keep")
		nowGen, _ := host.InstanceGeneration("fixture.keep")
		if !alive || nowPID != oldPID || nowGen != oldGen {
			t.Fatalf("trusted current instance must not be stopped or retired: old=(%d,%s) now=(%d,%s,alive=%v)", oldPID, oldGen, nowPID, nowGen, alive)
		}
		host.mu.RLock()
		ep := host.externals["fixture.keep"]
		host.mu.RUnlock()
		ep.mu.Lock()
		retiredCount := len(ep.retired)
		ep.mu.Unlock()
		if retiredCount != 0 {
			t.Fatalf("trusted current instance must not be retired, got retired=%d", retiredCount)
		}

		res, err := host.Call(context.Background(), "fixture.keep/echo", json.RawMessage(`{"text":"still_trusted"}`))
		if err != nil {
			t.Fatalf("trusted keyA v1.0.0 must continue serving: %v", err)
		}
		var out struct {
			Text string `json:"text"`
			PID  int    `json:"pid"`
		}
		_ = json.Unmarshal(res.Output, &out)
		if out.PID != oldPID || out.Text != "still_trusted" {
			t.Fatalf("expected continued service from oldPID=%d, got %+v", oldPID, out)
		}
	})
}

// P0-5c：首次冷启动通过 prepareStagedImage 摘要复核后、尚未发布 Ready 的握手窗口期内：
// 1. 磁盘仅出现由已撤销 keyB 签名的更新候选时，Refresh 仅拒候选，保留受信 A 可用且不取消在途启动，原 echo 调用成功；
// 2. 撤销 A 自身 keyA 时，Refresh 立即取消 A 的在途启动、目录禁用、原调用失败；
// 3. 尚未完成 prepareStagedImage 摘要验证的映像绝不被视为可用旧版。
func TestP0_5_TrustedStartWithRejectedCandidateAndSelfRevoke(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)

	t.Run("keep_trusted_in_flight_start", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		pubB, privB := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.inflight", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		base := newTestControlledLauncher(stagingDir, binSHA)
		helloArrived := make(chan struct{})
		releaseHello := make(chan struct{})
		host := New(Config{
			DataDir:    dataDir,
			StagingDir: stagingDir,
			Launcher: &helloGateLauncher{
				inner:   base,
				arrived: helloArrived,
				release: releaseHello,
			},
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{
					{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}, Revoked: false},
					{KeyID: "keyB", PublicKey: pubB, AllowedPrefixes: []string{"fixture."}, Revoked: true},
				},
			},
		})
		t.Cleanup(func() {
			select {
			case <-releaseHello:
			default:
				close(releaseHello)
			}
			_ = host.Close(context.Background())
			base.assertZeroResidualProcesses(t)
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}

		type callResult struct {
			res pluginapi.ToolResult
			err error
		}
		callCh := make(chan callResult, 1)
		go func() {
			res, err := host.Call(context.Background(), "fixture.inflight/echo", json.RawMessage(`{"text":"hello_a"}`))
			callCh <- callResult{res: res, err: err}
		}()

		// 等待 A 完成 prepareStagedImage 摘要复核、拉起真实夹具且夹具已返回 hello，但宿主尚未发布 Ready。
		select {
		case <-helloArrived:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for fixture hello response")
		}
		if st, ok := host.State("fixture.inflight"); !ok || st != StateStarting {
			t.Fatalf("expected plugin in StateStarting before handshake release, got (%v, %v)", st, ok)
		}

		// 磁盘写入仅由已撤销 keyB 签名的更新候选 B，执行 Refresh。
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.inflight", Version: "1.0.1", KeyID: "keyB", PrivateKey: privB,
		})
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].Version != "1.0.0" {
			t.Fatalf("trusted in-flight A must stay enabled in catalog after rejecting revoked keyB candidate, got %+v", cat.Plugins)
		}
		host.mu.RLock()
		ep := host.externals["fixture.inflight"]
		host.mu.RUnlock()
		ep.mu.Lock()
		startStillActive := ep.startCancel != nil
		ep.mu.Unlock()
		if !startStillActive {
			t.Fatal("trusted in-flight start of A must NOT be cancelled by rejected candidate B")
		}

		// 放行握手响应，原 echo 调用必须正常完成且实例进入 Ready。
		close(releaseHello)
		got := <-callCh
		if got.err != nil {
			t.Fatalf("original echo call on trusted A failed after rejecting candidate B: %v", got.err)
		}
		var out struct {
			Text string `json:"text"`
			PID  int    `json:"pid"`
		}
		if err := json.Unmarshal(got.res.Output, &out); err != nil || out.Text != "hello_a" || out.PID <= 0 {
			t.Fatalf("unexpected echo output from trusted A: %s err=%v", string(got.res.Output), err)
		}
		if st, ok := host.State("fixture.inflight"); !ok || st != StateReady {
			t.Fatalf("expected plugin StateReady after call succeeded, got (%v, %v)", st, ok)
		}
	})

	t.Run("cancel_when_self_revoked_during_start", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.selfrev", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		base := newTestControlledLauncher(stagingDir, binSHA)
		helloArrived := make(chan struct{})
		releaseHello := make(chan struct{})
		host := New(Config{
			DataDir:    dataDir,
			StagingDir: stagingDir,
			Launcher: &helloGateLauncher{
				inner:   base,
				arrived: helloArrived,
				release: releaseHello,
			},
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}, Revoked: false}},
			},
		})
		t.Cleanup(func() {
			select {
			case <-releaseHello:
			default:
				close(releaseHello)
			}
			_ = host.Close(context.Background())
			base.assertZeroResidualProcesses(t)
		})
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}

		callErrCh := make(chan error, 1)
		go func() {
			_, err := host.Call(context.Background(), "fixture.selfrev/echo", json.RawMessage(`{"text":"must_abort"}`))
			callErrCh <- err
		}()

		select {
		case <-helloArrived:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for fixture hello response")
		}

		// 撤销 A 自身 keyA 后 Refresh：立即取消 A 的在途启动、目录禁用、原调用失败。
		host.cfg.TrustPolicy.Keys[0].Revoked = true
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled {
			t.Fatalf("self-revoked plugin must be disabled in catalog, got %+v", cat.Plugins)
		}
		select {
		case err := <-callErrCh:
			if err == nil {
				t.Fatal("original call must fail when A's own signing key is revoked during start")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("self-revoked in-flight start was not cancelled promptly")
		}
		waitUntil(t, 2*time.Second, func() bool {
			return host.Stats().RunningProcs == 0
		}, "self-revoked in-flight process reaped")
	})

	t.Run("unverified_image_not_treated_as_usable", func(t *testing.T) {
		pubA, privA := generateTestKeypair(t)
		pubB, privB := generateTestKeypair(t)
		dataDir := t.TempDir()
		pluginsDir := filepath.Join(dataDir, "plugins")
		stagingDir := filepath.Join(dataDir, ".plugin-staging")
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.unverified", Version: "1.0.0", KeyID: "keyA", PrivateKey: privA,
		})

		host := New(Config{
			DataDir:    dataDir,
			StagingDir: stagingDir,
			Launcher:   DenyProcessLauncher{},
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{
					{KeyID: "keyA", PublicKey: pubA, AllowedPrefixes: []string{"fixture."}, Revoked: false},
					{KeyID: "keyB", PublicKey: pubB, AllowedPrefixes: []string{"fixture."}, Revoked: true},
				},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}

		// 从未执行过 prepareStagedImage（未验摘要）的插件，磁盘被替换为已撤销 keyB 的候选时，绝不可保留未验旧版。
		installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID: "fixture.unverified", Version: "1.0.1", KeyID: "keyB", PrivateKey: privB,
		})
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled {
			t.Fatalf("unverified plugin without staged binary must become disabled on rejected candidate, got %+v", cat.Plugins)
		}
	})
}
