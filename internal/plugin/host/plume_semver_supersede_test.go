// plume_semver_supersede_test.go 覆盖三段 SemVer 比较、官方签名 plume.* 市场包接替内置契约插件、
// 预 staging 失败保底以及市场包损坏/卸载/密钥吊销后无损回落 OriginBuiltin 的全链路回归测试。
package pluginhost

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

func TestCompareSemverRelease(t *testing.T) {
	cases := []struct {
		a, b    string
		wantCmp int
		wantOK  bool
	}{
		{"1.0.0", "1.0.0", 0, true},
		{"1.10.0", "1.2.0", 1, true},
		{"1.2.0", "1.10.0", -1, true},
		{"2.0.0", "1.99.99", 1, true},
		{"1.2.4", "1.2.3", 1, true},
		{"0.0.1", "0.0.0", 1, true},
		{"2147483647.0.0", "1.0.0", 1, true},
		{"2147483648.0.0", "1.0.0", 0, false},
		{"1.0", "1.0.0", 0, false},
		{"1.0.0.0", "1.0.0", 0, false},
		{"01.0.0", "1.0.0", 0, false},
		{"1.02.0", "1.2.0", 0, false},
		{"1.0.0-alpha", "1.0.0", 0, false},
		{"1.0.0+build", "1.0.0", 0, false},
		{"v1.0.0", "1.0.0", 0, false},
		{"", "1.0.0", 0, false},
	}
	for _, tc := range cases {
		gotCmp, gotOK := compareSemverRelease(tc.a, tc.b)
		if gotCmp != tc.wantCmp || gotOK != tc.wantOK {
			t.Errorf("compareSemverRelease(%q, %q) = (%d, %v), want (%d, %v)", tc.a, tc.b, gotCmp, gotOK, tc.wantCmp, tc.wantOK)
		}
	}
}

func installSignedFixtureWithUI(
	t *testing.T,
	pluginsRoot string,
	binBytes []byte,
	binSHA string,
	tpl string,
	id, version, keyID string,
	priv ed25519.PrivateKey,
	uiFiles map[string][]byte,
) string {
	t.Helper()
	pluginDir := filepath.Join(pluginsRoot, id)
	if err := os.RemoveAll(pluginDir); err != nil {
		t.Fatal(err)
	}
	target := CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}

	var uiAssets []pluginapi.AssetDigest
	for rel, content := range uiFiles {
		fullUI := filepath.Join(pluginDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(fullUI), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullUI, content, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		uiAssets = append(uiAssets, pluginapi.AssetDigest{
			Path:   rel,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(content)),
		})
	}

	rendered := strings.NewReplacer(
		"{{ID}}", id,
		"{{VERSION}}", version,
		"{{DISPLAY_NAME}}", "Market "+id+" "+version,
		"{{TARGET}}", target,
		"{{ARTIFACT_PATH}}", artPath,
		"{{ARTIFACT_SHA256}}", binSHA,
	).Replace(tpl)

	if len(uiAssets) > 0 {
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rendered), &top); err != nil {
			t.Fatal(err)
		}
		rawAssets, err := json.Marshal(uiAssets)
		if err != nil {
			t.Fatal(err)
		}
		top["uiAssets"] = rawAssets
		rawSlots, err := json.Marshal([]pluginapi.UISlotDecl{{
			Kind:  pluginapi.UISlotPanel,
			ID:    "main",
			Title: "Market Panel",
			Entry: "ui/index.html",
		}})
		if err != nil {
			t.Fatal(err)
		}
		top["uiSlots"] = rawSlots
		rebuilt, err := json.Marshal(top)
		if err != nil {
			t.Fatal(err)
		}
		rendered = string(rebuilt)
	}

	rawManifest := []byte(rendered)
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		sig, err := SignManifest(rawManifest, keyID, priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return pluginDir
}

func TestOfficialMarketPlumeSupersedesBuiltinAndFallsBack(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	officialPub, officialPriv := generateTestKeypair(t)
	thirdPub, thirdPriv := generateTestKeypair(t)

	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	marketDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	launcher := newTestControlledLauncher(stagingDir, binSHA)

	host := New(Config{
		DataDir:       dataDir,
		StagingDir:    stagingDir,
		Launcher:      launcher,
		ShutdownGrace: 500 * time.Millisecond,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{
				{
					KeyID:              "plume-official-test",
					PublicKey:          officialPub,
					AllowedPrefixes:    []string{"com.plumeai", "plume"},
					AllowReservedPlume: true,
				},
				{
					KeyID:              "third-party-test",
					PublicKey:          thirdPub,
					AllowedPrefixes:    []string{"plume"},
					AllowReservedPlume: false,
				},
			},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})

	builtinExited := make(chan struct{}, 4)
	var builtinCalls atomic.Int32
	builtinManifest := makeBuiltinEchoManifest("plume.demo", "Builtin Demo", pluginapi.ActivationOnDemand)
	builtinManifest.Version = "1.2.0"
	builtinManifest.UISlots = []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotPanel, ID: "main", Title: "Builtin", Entry: "ui/index.html"}}
	builtinUIFS := fstest.MapFS{"ui/index.html": {Data: []byte("<div>builtin</div>")}}
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: builtinManifest,
		RunStream: makeInProcRunStream(testInProcServerOpts{
			onToolCall: func(_ context.Context, call pluginapi.ToolCall, _ func(pluginapi.Op, any) error) (pluginapi.ToolResult, error) {
				builtinCalls.Add(1)
				raw, _ := json.Marshal(map[string]any{"source": "builtin", "input": json.RawMessage(call.Input)})
				return pluginapi.ToolResult{Output: raw}, nil
			},
			onExitWait: func() {
				builtinExited <- struct{}{}
			},
		}),
		UIFiles: builtinUIFS,
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin failed: %v", err)
	}

	// 1. 初始内置运行正常（InMemoryTransport，零外部进程）。
	res, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil || !strings.Contains(string(res.Output), `"source":"builtin"`) {
		t.Fatalf("expected builtin echo, res=%s err=%v", string(res.Output), err)
	}
	if host.Stats().RunningProcs != 0 {
		t.Fatalf("builtin plugin must not consume external proc slot, stats=%+v", host.Stats())
	}
	builtinGen, ok := host.InstanceGen("plume.demo")
	if !ok || builtinGen == 0 {
		t.Fatal("expected active builtin instanceGen")
	}

	// 2. 同版本（1.2.0）、更低版本（1.1.9）、第三方密钥高版本（2.0.0）均不得接替且绝不隔离内置，且不中断已运行内置实例。
	for _, neg := range []struct {
		name    string
		root    string
		version string
		keyID   string
		priv    ed25519.PrivateKey
	}{
		{"equal_version", marketDir, "1.2.0", "plume-official-test", officialPriv},
		{"older_version", marketDir, "1.1.9", "plume-official-test", officialPriv},
		{"third_party_newer", marketDir, "2.0.0", "third-party-test", thirdPriv},
		{"local_origin_official_newer", localDir, "2.0.0", "plume-official-test", officialPriv},
	} {
		_ = os.RemoveAll(filepath.Join(marketDir, "plume.demo"))
		_ = os.RemoveAll(filepath.Join(localDir, "plume.demo"))
		installSignedFixtureWithUI(t, neg.root, binBytes, binSHA, tpl, "plume.demo", neg.version, neg.keyID, neg.priv, nil)
		cat, rerr := host.Refresh(context.Background())
		if rerr != nil {
			t.Fatalf("[%s] Refresh failed: %v", neg.name, rerr)
		}
		entry := findEntry(t, cat, "plume.demo")
		if entry.Origin != OriginBuiltin || entry.Version != "1.2.0" || entry.Status != StatusEnabled || entry.Phase != PhaseReady {
			t.Fatalf("[%s] expected builtin kept active, got %+v", neg.name, entry)
		}
		if curGen, alive := host.InstanceGen("plume.demo"); !alive || curGen != builtinGen {
			t.Fatalf("[%s] builtin instance disrupted: before=%d after=%d alive=%v", neg.name, builtinGen, curGen, alive)
		}
	}
	_ = os.RemoveAll(filepath.Join(localDir, "plume.demo"))

	// 3. 官方签名更高 SemVer（1.10.0 > 1.2.0）市场包接替内置：
	// 正确挂接 stagedImage、将 builtin 记入 Shadows、停止旧内置实例、经 SandboxLauncher 运行外部子进程。
	marketUI := map[string][]byte{"ui/index.html": []byte("<div>market-1.10.0</div>")}
	installSignedFixtureWithUI(t, marketDir, binBytes, binSHA, tpl, "plume.demo", "1.10.0", "plume-official-test", officialPriv, marketUI)

	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh for market supersede failed: %v", err)
	}
	entry := findEntry(t, cat, "plume.demo")
	if entry.Origin != OriginMarket || entry.Version != "1.10.0" || entry.Status != StatusEnabled || entry.StagedUIDir == "" || !entry.ReservedPlumeAuthorized {
		t.Fatalf("expected official market 1.10.0 active with StagedUIDir and ReservedPlumeAuthorized=true, got %+v", entry)
	}
	if !slices.Contains(entry.Shadows, "builtin:plume.demo") {
		t.Fatalf("expected builtin:plume.demo in Shadows, got %v", entry.Shadows)
	}
	if _, _, bOK := host.BuiltinUIAssetsFS("plume.demo"); bOK {
		t.Fatal("BuiltinUIAssetsFS must return false while superseded by market package")
	}
	if _, _, _, sOK := host.StagedUIAssets("plume.demo"); !sOK {
		t.Fatal("StagedUIAssets must return true right after Refresh supersede")
	}
	select {
	case <-builtinExited:
	case <-time.After(2 * time.Second):
		t.Fatal("old builtin instance did not stop after market supersede")
	}

	mRes, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"market-call"}`))
	if err != nil {
		t.Fatalf("Call on market plume.demo failed: %v", err)
	}
	var mOut struct {
		Text string `json:"text"`
		PID  int    `json:"pid"`
	}
	if err := json.Unmarshal(mRes.Output, &mOut); err != nil || mOut.Text != "market-call" || mOut.PID <= 0 || mOut.PID == os.Getpid() {
		t.Fatalf("expected external sandbox process response, got %s", string(mRes.Output))
	}
	if host.Stats().RunningProcs != 1 {
		t.Fatalf("expected 1 external running proc, got %+v", host.Stats())
	}

	// 连续 Refresh 无变化时不得打断已运行的市场进程。
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("idempotent Refresh failed: %v", err)
	}
	if pidAfter, alive := host.RunningPID("plume.demo"); !alive || pidAfter != mOut.PID {
		t.Fatalf("idempotent Refresh disrupted market PID: before=%d after=%d alive=%v", mOut.PID, pidAfter, alive)
	}

	// 4. 磁盘市场包产物损坏后 Refresh：自动停止外部进程并无损回落 OriginBuiltin（绝不隔离内置）。
	target := CurrentPlatform()
	artRel := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artRel += ".exe"
	}
	if err := os.WriteFile(filepath.Join(marketDir, "plume.demo", filepath.FromSlash(artRel)), []byte("corrupted"), 0o700); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh after market corruption failed: %v", err)
	}
	entry = findEntry(t, cat, "plume.demo")
	if entry.Origin != OriginBuiltin || entry.Version != "1.2.0" || entry.Status != StatusEnabled || entry.Phase == PhaseFaulted || entry.StagedUIDir != "" || entry.ReservedPlumeAuthorized {
		t.Fatalf("expected lossless fallback to builtin after corruption, got %+v", entry)
	}
	if host.Stats().RunningProcs != 0 {
		t.Fatalf("external market proc must stop after corruption fallback, stats=%+v", host.Stats())
	}
	resBack, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"after-corrupt"}`))
	if err != nil || !strings.Contains(string(resBack.Output), `"source":"builtin"`) {
		t.Fatalf("expected builtin handling after corruption fallback, res=%s err=%v", string(resBack.Output), err)
	}

	// 5. 恢复市场包接替并启动外部进程，随后卸载市场包再 Refresh：停止外部进程并清空 Shadows 无损回落 OriginBuiltin。
	installSignedFixtureWithUI(t, marketDir, binBytes, binSHA, tpl, "plume.demo", "1.10.0", "plume-official-test", officialPriv, marketUI)
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"reinstalled"}`)); err != nil {
		t.Fatal(err)
	}
	if host.Stats().RunningProcs != 1 {
		t.Fatalf("expected 1 running market proc before uninstall, stats=%+v", host.Stats())
	}
	if err := os.RemoveAll(filepath.Join(marketDir, "plume.demo")); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh after uninstall failed: %v", err)
	}
	entry = findEntry(t, cat, "plume.demo")
	if entry.Origin != OriginBuiltin || entry.Version != "1.2.0" || entry.Status != StatusEnabled || len(entry.Shadows) != 0 {
		t.Fatalf("expected clean builtin restoration with empty Shadows after uninstall, got %+v", entry)
	}
	if host.Stats().RunningProcs != 0 {
		t.Fatalf("external proc must stop after uninstall fallback, stats=%+v", host.Stats())
	}
	resAfterUninstall, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"after-uninstall"}`))
	if err != nil || !strings.Contains(string(resAfterUninstall.Output), `"source":"builtin"`) {
		t.Fatalf("expected builtin echo after uninstall, res=%s err=%v", string(resAfterUninstall.Output), err)
	}

	// 6. 市场包运行且正处于忙调用期间，吊销官方公钥后 Refresh：立即强杀外部进程并无损回落 OriginBuiltin。
	installSignedFixtureWithUI(t, marketDir, binBytes, binSHA, tpl, "plume.demo", "2.0.0", "plume-official-test", officialPriv, marketUI)
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"v2"}`)); err != nil {
		t.Fatal(err)
	}
	busyDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, cerr := host.Call(ctx, "plume.demo/wait_cancel", json.RawMessage(`{}`))
		busyDone <- cerr
	}()
	waitUntil(t, 2*time.Second, func() bool {
		host.mu.RLock()
		ep := host.externals["plume.demo"]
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
	}, "market v2.0.0 entered busy wait_cancel")

	host.cfg.TrustPolicy.Keys[0].Revoked = true
	cat, err = host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh after revocation failed: %v", err)
	}
	select {
	case cerr := <-busyDone:
		if cerr == nil {
			t.Fatal("busy call on revoked market plume.* must be aborted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revoked market plume.* busy call was not terminated promptly")
	}
	entry = findEntry(t, cat, "plume.demo")
	if entry.Origin != OriginBuiltin || entry.Version != "1.2.0" || entry.Status != StatusEnabled || entry.Phase == PhaseFaulted {
		t.Fatalf("expected immediate fallback to builtin after key revocation, got %+v", entry)
	}
	if host.Stats().RunningProcs != 0 {
		t.Fatalf("revoked market proc must exit completely, stats=%+v", host.Stats())
	}
	resRevoked, err := host.Call(context.Background(), "plume.demo/echo", json.RawMessage(`{"text":"after-revoke"}`))
	if err != nil || !strings.Contains(string(resRevoked.Output), `"source":"builtin"`) {
		t.Fatalf("expected builtin handling after revocation fallback, res=%s err=%v", string(resRevoked.Output), err)
	}
}

func TestOfficialMarketPlumeStagingFailureKeepsBuiltinUnquarantined(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	officialPub, officialPriv := generateTestKeypair(t)

	dataDir := t.TempDir()
	marketDir := filepath.Join(dataDir, "plugins")
	// 刻意将 StagingDir 指向一个普通文件，使锁外 prepareStagedImage 确定性失败。
	badStagingFile := filepath.Join(dataDir, "staging-is-a-file")
	if err := os.WriteFile(badStagingFile, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}

	installSignedFixtureWithUI(t, marketDir, binBytes, binSHA, tpl, "plume.stagefail", "2.0.0", "plume-official-test", officialPriv, nil)

	host := New(Config{
		DataDir:    dataDir,
		StagingDir: badStagingFile,
		Launcher:   newTestControlledLauncher(dataDir, binSHA),
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{
				KeyID:              "plume-official-test",
				PublicKey:          officialPub,
				AllowedPrefixes:    []string{"plume"},
				AllowReservedPlume: true,
			}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	mBuiltin := makeBuiltinEchoManifest("plume.stagefail", "Builtin Safe", pluginapi.ActivationOnDemand)
	mBuiltin.Version = "1.0.0"
	if err := host.RegisterInProcessPlugin(InProcessPluginSpec{
		Manifest: mBuiltin,
		RunStream: makeInProcRunStream(testInProcServerOpts{
			onToolCall: func(_ context.Context, _ pluginapi.ToolCall, _ func(pluginapi.Op, any) error) (pluginapi.ToolResult, error) {
				return pluginapi.ToolResult{Output: json.RawMessage(`{"source":"builtin"}`)}, nil
			},
		}),
	}); err != nil {
		t.Fatal(err)
	}

	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	entry := findEntry(t, cat, "plume.stagefail")
	if entry.Origin != OriginBuiltin || entry.Version != "1.0.0" || entry.Status != StatusEnabled || entry.Phase == PhaseFaulted {
		t.Fatalf("staging failure must preserve OriginBuiltin without quarantine, got %+v", entry)
	}
	if len(entry.Shadows) != 1 || !strings.HasPrefix(entry.Shadows[0], "market:") {
		t.Fatalf("expected failed market candidate recorded in builtin Shadows, got %v", entry.Shadows)
	}
	res, err := host.Call(context.Background(), "plume.stagefail/echo", json.RawMessage(`{"text":"still-ok"}`))
	if err != nil || !strings.Contains(string(res.Output), `"source":"builtin"`) {
		t.Fatalf("builtin plugin must remain callable after market staging failure, res=%s err=%v", string(res.Output), err)
	}
}

func TestOfficialMarketPlumeNewExternalAttachesStagedImage(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	officialPub, officialPriv := generateTestKeypair(t)

	dataDir := t.TempDir()
	marketDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	launcher := newTestControlledLauncher(stagingDir, binSHA)

	installSignedFixtureWithUI(
		t, marketDir, binBytes, binSHA, tpl,
		"plume.newep", "2.0.0", "plume-official-test", officialPriv,
		map[string][]byte{"ui/index.html": []byte("<div>fresh-market</div>")},
	)

	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   launcher,
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{
				KeyID:              "plume-official-test",
				PublicKey:          officialPub,
				AllowedPrefixes:    []string{"plume"},
				AllowReservedPlume: true,
			}},
		},
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})

	// 直接在 builtinSpecs 放置内置规格而不预先创建 h.externals[id]，验证 Refresh 新建 ep 分支同样挂接 stagedImage。
	mBuiltin := makeBuiltinEchoManifest("plume.newep", "Builtin Spec Only", pluginapi.ActivationOnDemand)
	mBuiltin.Version = "1.0.0"
	manifest, tmpl, err := validateAndBuildInProcessTemplate(host.cfg.HostAPI, InProcessPluginSpec{
		Manifest:  mBuiltin,
		RunStream: makeInProcRunStream(testInProcServerOpts{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	host.builtinSpecs[manifest.ID] = &builtinSpecRecord{
		spec:     InProcessPluginSpec{Manifest: manifest, RunStream: makeInProcRunStream(testInProcServerOpts{})},
		template: tmpl,
	}
	host.mu.Unlock()

	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	entry := findEntry(t, cat, "plume.newep")
	if entry.Origin != OriginMarket || entry.Version != "2.0.0" || entry.Status != StatusEnabled || entry.StagedUIDir == "" || !entry.ReservedPlumeAuthorized {
		t.Fatalf("new ep superseded by official market must attach StagedUIDir and ReservedPlumeAuthorized=true immediately, got %+v", entry)
	}
	if !slices.Contains(entry.Shadows, "builtin:plume.newep") {
		t.Fatalf("expected builtin:plume.newep in Shadows, got %v", entry.Shadows)
	}
	if _, _, _, ok := host.StagedUIAssets("plume.newep"); !ok {
		t.Fatal("StagedUIAssets must be ready on newly created ep")
	}
	// 同时校验 candidateChanged 覆盖 Origin 与 ReservedPlumeAuthorized。
	a := &trust.DiscoveredPlugin{Origin: OriginBuiltin, Generation: "g1", ReservedPlumeAuthorized: false}
	b := &trust.DiscoveredPlugin{Origin: OriginMarket, Generation: "g1", ReservedPlumeAuthorized: false}
	c := &trust.DiscoveredPlugin{Origin: OriginBuiltin, Generation: "g1", ReservedPlumeAuthorized: true}
	if !candidateChanged(a, b) || !candidateChanged(a, c) {
		t.Fatal("candidateChanged must detect Origin and ReservedPlumeAuthorized transitions")
	}
}
