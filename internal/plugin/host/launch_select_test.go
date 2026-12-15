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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

type labeledMockLauncher struct {
	label     string
	available bool
	inner     *inProcMockLauncher
	mu        sync.Mutex
	launched  []string
	beforeRun func(ctx context.Context, img VerifiedImage) error
}

func newLabeledMockLauncher(label string, available bool) *labeledMockLauncher {
	l := &labeledMockLauncher{
		label:     label,
		available: available,
	}
	l.inner = &inProcMockLauncher{
		apiRange: pluginapi.V2_3Range,
		onTool: func(_ <-chan struct{}, img VerifiedImage, _ pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error) {
			raw, _ := json.Marshal(map[string]string{
				"launcher": l.label,
				"plugin":   img.PluginID,
			})
			return raw, nil
		},
	}
	return l
}

func (l *labeledMockLauncher) Available() bool { return l.available }

func (l *labeledMockLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	if !l.available {
		return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, l.label+" launcher unavailable")
	}
	if l.beforeRun != nil {
		if err := l.beforeRun(ctx, img); err != nil {
			return nil, err
		}
	}
	l.mu.Lock()
	l.launched = append(l.launched, img.PluginID)
	l.mu.Unlock()
	return l.inner.Launch(ctx, img, policy)
}

func (l *labeledMockLauncher) count(pluginID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, id := range l.launched {
		if id == pluginID {
			n++
		}
	}
	return n
}

func writeMockNativePlugin(
	t *testing.T,
	parentDir, id, version string,
	execution pluginapi.ExecutionMode,
	activation pluginapi.ActivationMode,
	binBody []byte,
	keyID string,
	priv ed25519.PrivateKey,
) (pluginDir, manifestSHA, artifactSHA string) {
	t.Helper()
	pluginDir = filepath.Join(parentDir, id)
	target := CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBody, 0o700); err != nil {
		t.Fatal(err)
	}
	artSum := sha256.Sum256(binBody)
	artifactSHA = hex.EncodeToString(artSum[:])

	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     "Mock " + id,
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Execution:       execution,
		Artifacts: map[string]pluginapi.Artifact{
			target: {Path: artPath, SHA256: artifactSHA, Size: int64(len(binBody))},
		},
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Description: "Ping mock plugin",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}
	if activation != "" {
		m.Activation = pluginapi.ActivationSpec{Mode: activation, Reason: "test resident"}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manSum := sha256.Sum256(raw)
	manifestSHA = hex.EncodeToString(manSum[:])

	sigPath := filepath.Join(pluginDir, "manifest.sig")
	if priv != nil {
		sig, serr := SignManifest(raw, keyID, priv)
		if serr != nil {
			t.Fatal(serr)
		}
		if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		_ = os.Remove(sigPath)
	}
	return pluginDir, manifestSHA, artifactSHA
}

func findCatalogEntry(cat Catalog, id string) (PluginEntry, bool) {
	for _, p := range cat.Plugins {
		if p.ID == id {
			return p, true
		}
	}
	return PluginEntry{}, false
}

func TestLauncherSelection2x2Matrix(t *testing.T) {
	officialPub, officialPriv := generateTestKeypair(t)

	cases := []struct {
		name         string
		sandboxAvail bool
		directAvail  bool
		nilDirect    bool
	}{
		{"sandbox_off_direct_off", false, false, true},
		{"sandbox_on_direct_off", true, false, true},
		{"sandbox_off_direct_on", false, true, false},
		{"sandbox_on_direct_on", true, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			marketDir := filepath.Join(dataDir, "plugins")
			writeMockNativePlugin(t, marketDir, "com.plumeai.sb", "1.0.0", "", pluginapi.ActivationOnStartup, []byte("sb-bin"), "k-official", officialPriv)
			writeMockNativePlugin(t, marketDir, "com.plumeai.dir", "1.0.0", pluginapi.ExecutionDirect, pluginapi.ActivationOnStartup, []byte("dir-bin"), "k-official", officialPriv)

			sbLauncher := newLabeledMockLauncher("sandbox", tc.sandboxAvail)
			var dirLauncher *labeledMockLauncher
			var cfgDirect SandboxLauncher
			if !tc.nilDirect {
				dirLauncher = newLabeledMockLauncher("direct", tc.directAvail)
				cfgDirect = dirLauncher
			}
			var cfgSandbox SandboxLauncher = sbLauncher
			if !tc.sandboxAvail {
				cfgSandbox = DenySandboxLauncher{}
			}

			host := New(Config{
				DataDir:        dataDir,
				Launcher:       cfgSandbox,
				DirectLauncher: cfgDirect,
				TrustPolicy: TrustPolicy{
					Keys: []TrustedKey{{
						KeyID:                "k-official",
						PublicKey:            officialPub,
						AllowedPrefixes:      []string{"com.plumeai"},
						AllowDirectExecution: true,
					}},
				},
			})
			t.Cleanup(func() { _ = host.Close(context.Background()) })

			cat, err := host.Refresh(context.Background())
			if err != nil {
				t.Fatalf("Refresh failed: %v", err)
			}

			sbEntry, ok := findCatalogEntry(cat, "com.plumeai.sb")
			if !ok {
				t.Fatal("missing com.plumeai.sb in catalog")
			}
			if sbEntry.Execution != pluginapi.ExecutionSandbox || sbEntry.TrustSource != TrustSourceSandboxDefault || sbEntry.DirectAuthorized {
				t.Fatalf("unexpected sandbox entry metadata: %+v", sbEntry)
			}

			dirEntry, ok := findCatalogEntry(cat, "com.plumeai.dir")
			if !ok {
				t.Fatal("missing com.plumeai.dir in catalog")
			}
			if dirEntry.Execution != pluginapi.ExecutionDirect || dirEntry.TrustSource != TrustSourceOfficialKey || !dirEntry.DirectAuthorized {
				t.Fatalf("unexpected direct entry metadata: %+v", dirEntry)
			}

			// 校验沙箱插件行为。
			if tc.sandboxAvail {
				if sbEntry.Status != StatusEnabled {
					t.Fatalf("expected sandbox plugin enabled, got %+v", sbEntry)
				}
				waitUntil(t, 2*time.Second, func() bool {
					_, alive := host.RunningPID("com.plumeai.sb")
					return alive
				}, "sandbox resident auto-started")
				res, callErr := host.Call(context.Background(), "com.plumeai.sb/ping", nil)
				if callErr != nil {
					t.Fatalf("sandbox Call failed: %v", callErr)
				}
				if !strings.Contains(string(res.Output), `"launcher":"sandbox"`) {
					t.Fatalf("sandbox plugin did not run on sandbox launcher: %s", string(res.Output))
				}
			} else {
				if sbEntry.Status != StatusDisabled || sbEntry.DisabledCode != pluginapi.CodeIsolationUnavailable || sbEntry.Phase != PhaseFaulted {
					t.Fatalf("expected sandbox plugin disabled/faulted with isolation_unavailable, got %+v", sbEntry)
				}
				_, callErr := host.Call(context.Background(), "com.plumeai.sb/ping", nil)
				var perr *pluginapi.Error
				if !errors.As(callErr, &perr) || perr.Code != pluginapi.CodeIsolationUnavailable {
					t.Fatalf("expected CodeIsolationUnavailable for sandbox plugin, got %v", callErr)
				}
				if dirLauncher != nil && dirLauncher.count("com.plumeai.sb") != 0 {
					t.Fatal("sandbox plugin must NEVER launch on directLauncher")
				}
			}

			// 校验可信直跑插件行为。
			if tc.directAvail {
				if dirEntry.Status != StatusEnabled {
					t.Fatalf("expected direct plugin enabled even when sandbox=%v, got %+v", tc.sandboxAvail, dirEntry)
				}
				waitUntil(t, 2*time.Second, func() bool {
					_, alive := host.RunningPID("com.plumeai.dir")
					return alive
				}, "direct resident auto-started")
				res, callErr := host.Call(context.Background(), "com.plumeai.dir/ping", nil)
				if callErr != nil {
					t.Fatalf("direct Call failed: %v", callErr)
				}
				if !strings.Contains(string(res.Output), `"launcher":"direct"`) {
					t.Fatalf("direct plugin did not run on direct launcher: %s", string(res.Output))
				}
				if sbLauncher.count("com.plumeai.dir") != 0 {
					t.Fatal("direct plugin must NEVER launch on sandbox launcher")
				}
				if err := host.RestartPlugin(context.Background(), "com.plumeai.dir"); err != nil {
					t.Fatalf("RestartPlugin on direct plugin failed: %v", err)
				}
				if dirLauncher.count("com.plumeai.dir") < 2 {
					t.Fatalf("expected RestartPlugin to relaunch direct plugin on directLauncher, launches=%d", dirLauncher.count("com.plumeai.dir"))
				}
			} else {
				if dirEntry.Status != StatusDisabled || dirEntry.DisabledCode != pluginapi.CodeIsolationUnavailable || dirEntry.Phase != PhaseFaulted {
					t.Fatalf("expected direct plugin disabled/faulted when directLauncher unavailable, got %+v", dirEntry)
				}
				_, callErr := host.Call(context.Background(), "com.plumeai.dir/ping", nil)
				var perr *pluginapi.Error
				if !errors.As(callErr, &perr) || perr.Code != pluginapi.CodeIsolationUnavailable {
					t.Fatalf("expected CodeIsolationUnavailable for direct plugin, got %v", callErr)
				}
				if sbLauncher.count("com.plumeai.dir") != 0 {
					t.Fatal("direct plugin must NEVER silently fall back to sandbox launcher")
				}
			}
		})
	}

	// 单点 fail-closed 断言：未获 DirectAuthorized 的直跑候选在 selectLauncherFor 必被拒绝。
	h := New(Config{
		Launcher:       newLabeledMockLauncher("sandbox", true),
		DirectLauncher: newLabeledMockLauncher("direct", true),
	})
	t.Cleanup(func() { _ = h.Close(context.Background()) })
	_, selErr := h.selectLauncherFor(&trust.DiscoveredPlugin{
		ID:               "vendor.unauth",
		Origin:           OriginLocal,
		Execution:        pluginapi.ExecutionDirect,
		DirectAuthorized: false,
	})
	if selErr == nil || selErr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("expected CodeUntrusted for unauthorized direct candidate, got %v", selErr)
	}
}

func TestDirectPluginTrustRevocationAndTamperImmediateShutdown(t *testing.T) {
	officialPub, officialPriv := generateTestKeypair(t)
	thirdPub, thirdPriv := generateTestKeypair(t)

	t.Run("signed_direct_key_loses_allow_direct", func(t *testing.T) {
		dataDir := t.TempDir()
		marketDir := filepath.Join(dataDir, "plugins")
		writeMockNativePlugin(t, marketDir, "com.plumeai.revokedir", "1.0.0", pluginapi.ExecutionDirect, "", []byte("bin-v1"), "k-official", officialPriv)

		dirLauncher := newLabeledMockLauncher("direct", true)
		host := New(Config{
			DataDir:        dataDir,
			Launcher:       DenySandboxLauncher{},
			DirectLauncher: dirLauncher,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{
					KeyID:                "k-official",
					PublicKey:            officialPub,
					AllowedPrefixes:      []string{"com.plumeai"},
					AllowDirectExecution: true,
				}},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "com.plumeai.revokedir/ping", nil); err != nil {
			t.Fatalf("initial direct Call failed: %v", err)
		}
		if _, alive := host.RunningPID("com.plumeai.revokedir"); !alive {
			t.Fatal("expected live running direct instance")
		}

		// 仅剥夺 AllowDirectExecution（不吊销密钥），Refresh 必须立刻终止活跃直跑实例并清空 stagedImage。
		host.cfg.TrustPolicy.Keys[0].AllowDirectExecution = false
		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		entry, ok := findCatalogEntry(cat, "com.plumeai.revokedir")
		if !ok || entry.Status != StatusDisabled || entry.DisabledCode != pluginapi.CodeUntrusted || entry.DirectAuthorized {
			t.Fatalf("expected disabled/untrusted after losing AllowDirectExecution, got %+v", entry)
		}
		if _, alive := host.RunningPID("com.plumeai.revokedir"); alive || host.Stats().RunningProcs != 0 {
			t.Fatalf("expected direct process terminated immediately, running=%d", host.Stats().RunningProcs)
		}
		host.mu.RLock()
		ep := host.externals["com.plumeai.revokedir"]
		host.mu.RUnlock()
		ep.mu.Lock()
		stagedNil := ep.stagedImage == nil
		ep.mu.Unlock()
		if !stagedNil {
			t.Fatal("expected stagedImage cleared after direct trust loss")
		}
	})

	t.Run("signed_direct_sig_deleted_or_replaced_with_third_party", func(t *testing.T) {
		dataDir := t.TempDir()
		localDir := filepath.Join(dataDir, "local-plugins")
		marketDir := filepath.Join(dataDir, "plugins")
		locPluginDir, _, _ := writeMockNativePlugin(t, localDir, "com.plumeai.locsig", "1.0.0", pluginapi.ExecutionDirect, "", []byte("loc-bin"), "k-official", officialPriv)
		writeMockNativePlugin(t, marketDir, "com.plumeai.mktsig", "1.0.0", pluginapi.ExecutionDirect, "", []byte("mkt-bin"), "k-official", officialPriv)

		host := New(Config{
			DataDir:        dataDir,
			Launcher:       DenySandboxLauncher{},
			DirectLauncher: newLabeledMockLauncher("direct", true),
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{
					{
						KeyID:                "k-official",
						PublicKey:            officialPub,
						AllowedPrefixes:      []string{"com.plumeai"},
						AllowDirectExecution: true,
					},
					{
						KeyID:                "k-third",
						PublicKey:            thirdPub,
						AllowedPrefixes:      []string{"com.plumeai"},
						AllowDirectExecution: false,
					},
				},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "com.plumeai.locsig/ping", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "com.plumeai.mktsig/ping", nil); err != nil {
			t.Fatal(err)
		}

		// 1) 删除 OriginLocal 已签名直跑包的 manifest.sig（降级为 LocalTrustPending）；
		// 2) 将 OriginMarket 直跑包改签为非官方密钥 k-third。
		if err := os.Remove(filepath.Join(locPluginDir, "manifest.sig")); err != nil {
			t.Fatal(err)
		}
		writeMockNativePlugin(t, marketDir, "com.plumeai.mktsig", "1.0.1", pluginapi.ExecutionDirect, "", []byte("mkt-bin-2"), "k-third", thirdPriv)

		cat, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		locEntry, _ := findCatalogEntry(cat, "com.plumeai.locsig")
		mktEntry, _ := findCatalogEntry(cat, "com.plumeai.mktsig")
		if locEntry.Status != StatusDisabled || !locEntry.LocalTrustPending || locEntry.DirectAuthorized {
			t.Fatalf("expected locsig quarantined as pending after deleting sig, got %+v", locEntry)
		}
		if mktEntry.Status != StatusDisabled || mktEntry.DisabledCode != pluginapi.CodeUntrusted || mktEntry.DirectAuthorized {
			t.Fatalf("expected mktsig quarantined after third-party re-sign, got %+v", mktEntry)
		}
		if host.Stats().RunningProcs != 0 {
			t.Fatalf("expected both compromised direct processes killed immediately, running=%d", host.Stats().RunningProcs)
		}
		for _, id := range []string{"com.plumeai.locsig", "com.plumeai.mktsig"} {
			host.mu.RLock()
			ep := host.externals[id]
			host.mu.RUnlock()
			ep.mu.Lock()
			staged := ep.stagedImage
			ep.mu.Unlock()
			if staged != nil {
				t.Fatalf("expected stagedImage cleared for %s", id)
			}
		}
	})

	t.Run("origin_local_direct_revoke_and_tamper_no_bypass", func(t *testing.T) {
		dataDir := t.TempDir()
		localDir := filepath.Join(dataDir, "local-plugins")
		store, err := OpenLocalTrustStore(filepath.Join(dataDir, "trusted-local.json"))
		if err != nil {
			t.Fatal(err)
		}
		pluginDir, manSHA, artSHA := writeMockNativePlugin(t, localDir, "vendor.locdirect", "1.0.0", pluginapi.ExecutionDirect, "", []byte("v1-bin"), "", nil)

		host := New(Config{
			DataDir:        dataDir,
			LocalTrust:     store,
			Launcher:       DenySandboxLauncher{},
			DirectLauncher: newLabeledMockLauncher("direct", true),
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		// 未批准前挂起。
		cat0, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e0, _ := findCatalogEntry(cat0, "vendor.locdirect")
		if e0.Status != StatusDisabled || !e0.LocalTrustPending || e0.Execution != pluginapi.ExecutionDirect || e0.DirectAuthorized {
			t.Fatalf("expected unsigned local direct pending approval, got %+v", e0)
		}

		// 完整指纹批准直跑后可正常启动。
		if err := store.Approve(LocalTrustRecord{
			PluginID:       "vendor.locdirect",
			OriginDir:      pluginDir,
			ManifestSHA256: manSHA,
			ArtifactSHA256: artSHA,
			AllowDirect:    true,
		}); err != nil {
			t.Fatal(err)
		}
		cat1, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e1, _ := findCatalogEntry(cat1, "vendor.locdirect")
		if e1.Status != StatusEnabled || e1.TrustSource != TrustSourceLocalFingerprint || !e1.DirectAuthorized {
			t.Fatalf("expected approved local direct enabled, got %+v", e1)
		}
		if _, err := host.Call(context.Background(), "vendor.locdirect/ping", nil); err != nil {
			t.Fatalf("local direct Call failed: %v", err)
		}
		if _, alive := host.RunningPID("vendor.locdirect"); !alive {
			t.Fatal("expected running local direct instance")
		}

		// 撤销本地信任：OriginLocal 直跑绝不短路 return true，Refresh 立即停机并清空 staging。
		if err := store.Revoke("vendor.locdirect"); err != nil {
			t.Fatal(err)
		}
		cat2, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e2, _ := findCatalogEntry(cat2, "vendor.locdirect")
		if e2.Status != StatusDisabled || !e2.LocalTrustPending || e2.DirectAuthorized {
			t.Fatalf("expected local direct disabled after revoke, got %+v", e2)
		}
		if host.Stats().RunningProcs != 0 {
			t.Fatalf("expected local direct stopped immediately after revoke, running=%d", host.Stats().RunningProcs)
		}

		// 重新批准并拉起后，重建修改产物与清单 → Refresh 立即停机并标 local_digest_changed。
		if err := store.Approve(LocalTrustRecord{
			PluginID:       "vendor.locdirect",
			OriginDir:      pluginDir,
			ManifestSHA256: manSHA,
			ArtifactSHA256: artSHA,
			AllowDirect:    true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := host.Call(context.Background(), "vendor.locdirect/ping", nil); err != nil {
			t.Fatal(err)
		}
		writeMockNativePlugin(t, localDir, "vendor.locdirect", "1.0.1", pluginapi.ExecutionDirect, "", []byte("v2-mutated-bin"), "", nil)
		cat3, err := host.Refresh(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		e3, _ := findCatalogEntry(cat3, "vendor.locdirect")
		if e3.Status != StatusDisabled || !e3.LocalTrustPending || e3.DisabledReason != LocalTrustReasonDigestChanged || e3.DirectAuthorized {
			t.Fatalf("expected digest changed quarantine after local direct rebuild, got %+v", e3)
		}
		if host.Stats().RunningProcs != 0 {
			t.Fatalf("expected local direct stopped immediately after digest change, running=%d", host.Stats().RunningProcs)
		}
	})

	t.Run("in_flight_direct_start_cancelled_on_allow_direct_revocation", func(t *testing.T) {
		dataDir := t.TempDir()
		marketDir := filepath.Join(dataDir, "plugins")
		writeMockNativePlugin(t, marketDir, "com.plumeai.inflight", "1.0.0", pluginapi.ExecutionDirect, "", []byte("inflight-bin"), "k-official", officialPriv)

		enteredLaunch := make(chan struct{})
		var enteredOnce sync.Once
		dirLauncher := newLabeledMockLauncher("direct", true)
		dirLauncher.beforeRun = func(ctx context.Context, _ VerifiedImage) error {
			enteredOnce.Do(func() { close(enteredLaunch) })
			<-ctx.Done()
			return ctx.Err()
		}

		host := New(Config{
			DataDir:        dataDir,
			Launcher:       DenySandboxLauncher{},
			DirectLauncher: dirLauncher,
			TrustPolicy: TrustPolicy{
				Keys: []TrustedKey{{
					KeyID:                "k-official",
					PublicKey:            officialPub,
					AllowedPrefixes:      []string{"com.plumeai"},
					AllowDirectExecution: true,
				}},
			},
		})
		t.Cleanup(func() { _ = host.Close(context.Background()) })

		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		callErrCh := make(chan error, 1)
		go func() {
			_, err := host.Call(context.Background(), "com.plumeai.inflight/ping", nil)
			callErrCh <- err
		}()
		select {
		case <-enteredLaunch:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for in-flight direct launch")
		}

		// 剥夺 AllowDirectExecution 后 Refresh：isStartingStillTrustedLocked 返回 false 并立即取消在途启动。
		host.cfg.TrustPolicy.Keys[0].AllowDirectExecution = false
		if _, err := host.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-callErrCh:
			if err == nil {
				t.Fatal("expected in-flight direct call to fail after AllowDirectExecution revoked")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("in-flight direct start was not cancelled promptly on revocation")
		}
		if host.Stats().RunningProcs != 0 {
			t.Fatalf("expected 0 running procs after cancelling in-flight start, got %d", host.Stats().RunningProcs)
		}
	})
}

func TestCandidateChangedSwitchesBetweenSandboxAndDirect(t *testing.T) {
	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	store, err := OpenLocalTrustStore(filepath.Join(dataDir, "trusted-local.json"))
	if err != nil {
		t.Fatal(err)
	}
	sbLauncher := newLabeledMockLauncher("sandbox", true)
	dirLauncher := newLabeledMockLauncher("direct", true)
	var directCalls atomic.Int32
	origTool := dirLauncher.inner.onTool
	dirLauncher.inner.onTool = func(stopCh <-chan struct{}, img VerifiedImage, call pluginapi.ToolCall) (json.RawMessage, *pluginapi.Error) {
		directCalls.Add(1)
		return origTool(stopCh, img, call)
	}

	writeMockNativePlugin(t, localDir, "vendor.switch", "1.0.0", "", "", []byte("same-bin"), "", nil)
	host := New(Config{
		DataDir:        dataDir,
		LocalTrust:     store,
		Launcher:       sbLauncher,
		DirectLauncher: dirLauncher,
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	res1, err := host.Call(context.Background(), "vendor.switch/ping", nil)
	if err != nil || !strings.Contains(string(res1.Output), `"launcher":"sandbox"`) {
		t.Fatalf("expected initial sandbox call, got out=%s err=%v", string(res1.Output), err)
	}

	// 升级为 direct 并批准完整指纹 → Refresh 触发换代并切换至 directLauncher。
	pluginDir, manSHA, artSHA := writeMockNativePlugin(t, localDir, "vendor.switch", "1.0.0", pluginapi.ExecutionDirect, "", []byte("same-bin"), "", nil)
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "vendor.switch",
		OriginDir:      pluginDir,
		ManifestSHA256: manSHA,
		ArtifactSHA256: artSHA,
		AllowDirect:    true,
	}); err != nil {
		t.Fatal(err)
	}
	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := findCatalogEntry(cat, "vendor.switch")
	if entry.Status != StatusEnabled || entry.Execution != pluginapi.ExecutionDirect || entry.TrustSource != TrustSourceLocalFingerprint || !entry.DirectAuthorized {
		t.Fatalf("expected switched direct entry, got %+v", entry)
	}
	res2, err := host.Call(context.Background(), "vendor.switch/ping", nil)
	if err != nil || !strings.Contains(string(res2.Output), `"launcher":"direct"`) || directCalls.Load() != 1 {
		t.Fatalf("expected switched direct call, got out=%s calls=%d err=%v", string(res2.Output), directCalls.Load(), err)
	}
}
