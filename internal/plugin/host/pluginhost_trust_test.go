// pluginhost_trust_test.go 覆盖签名信任策略、版本与沙箱隔离、特权能力拒绝及本地插件信任审批与 UI 资产暂存测试。
package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

func TestTrustVersionIsolationAndPermissionNegatives(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)
	_, unknownPriv := generateTestKeypair(t)
	revokedPub, revokedPriv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	// 1. 合法签名插件（用于生产默认 DenySandboxLauncher 测试）。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.good", KeyID: "k-good", PrivateKey: priv,
	})
	// 2. 缺签（即使设置 PLUME_ALLOW_UNSIGNED_PLUGINS=1，常规构建必须拒绝）。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.unsigned", SkipSig: true,
	})
	// 3. 坏签（真正篡改 Base64 签名字节）。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.badsig", KeyID: "k-good", PrivateKey: priv,
		MutateSig: func(b []byte) []byte {
			var sf SignatureFile
			_ = json.Unmarshal(b, &sf)
			if sf.Sig[0] == 'A' {
				sf.Sig = "B" + sf.Sig[1:]
			} else {
				sf.Sig = "A" + sf.Sig[1:]
			}
			out, _ := json.Marshal(sf)
			return out
		},
	})
	// 4. 改一字节清单（签名不再匹配）。
	tamperDir := installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.tampermanifest", KeyID: "k-good", PrivateKey: priv,
	})
	mBytes, _ := os.ReadFile(filepath.Join(tamperDir, "manifest.json"))
	mBytes = append(mBytes, ' ')
	_ = os.WriteFile(filepath.Join(tamperDir, "manifest.json"), mBytes, 0o600)

	// 5. 改一字节二进制（清单签名有效，但 staging 逐字节 SHA-256 必须拒绝）。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.tamperbin", KeyID: "k-good", PrivateKey: priv,
		MutateBin: func(b []byte) []byte {
			cp := append([]byte(nil), b...)
			cp[len(cp)-1] ^= 0xff
			return cp
		},
	})
	// 6. 未知 key。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.unknownkey", KeyID: "k-unknown", PrivateKey: unknownPriv,
	})
	// 7. 已撤销 key。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.revokedkey", KeyID: "k-revoked", PrivateKey: revokedPriv,
	})
	// 8. 错误 target。
	wrongTarget := "windows-amd64"
	if CurrentPlatform() == "windows-amd64" {
		wrongTarget = "linux-arm64"
	}
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.wrongtarget", Target: wrongTarget, KeyID: "k-good", PrivateKey: priv,
	})
	// 9. 目录名不符。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		DirName: "fixture.wrongdir", ID: "fixture.realname", KeyID: "k-good", PrivateKey: priv,
	})
	// 10. 版本不交。
	installTestPlugin(t, pluginsDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID: "fixture.incompat", KeyID: "k-good", PrivateKey: priv,
		MutateJSON: func(s string) string {
			return strings.Replace(s, `"minMinor": 0`, `"minMinor": 2`, 1)
		},
	})
	// 11. 符号链接插件目录。
	_ = os.Symlink(filepath.Join(pluginsDir, "fixture.good"), filepath.Join(pluginsDir, "fixture.symlink"))

	t.Setenv(DevAllowUnsignedEnv, "1")

	policy := TrustPolicy{
		AllowUnsignedDev: true, // 非 plumeplugindev 构建下必须无效
		Keys: []TrustedKey{
			{KeyID: "k-good", PublicKey: pub, AllowedPrefixes: []string{"fixture."}},
			{KeyID: "k-revoked", PublicKey: revokedPub, AllowedPrefixes: []string{"fixture."}, Revoked: true},
		},
	}

	// A. 真实生产默认装配（无 Launcher，默认 DenySandboxLauncher）：
	// 对完全合法签名的 fixture.good，目录不暴露可执行工具，显式调用返回 isolation_unavailable、零 PID。
	prodHost := New(Config{
		DataDir:     dataDir,
		StagingDir:  stagingDir,
		TrustPolicy: policy,
	})
	defer prodHost.Close(context.Background())

	cat, err := prodHost.Refresh(context.Background())
	if err != nil {
		t.Fatalf("prod Refresh failed: %v", err)
	}
	if len(cat.Tools) != 0 {
		t.Fatalf("production DenySandboxLauncher must not expose external tools in executable catalog: %+v", cat.Tools)
	}
	_, err = prodHost.Call(context.Background(), "fixture.good/echo", json.RawMessage(`{"text":"hi"}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeIsolationUnavailable {
		t.Fatalf("expected isolation_unavailable on production host, got %v", err)
	}
	if prodHost.Stats().LaunchAttempts != 0 || prodHost.Stats().RunningProcs != 0 {
		t.Fatalf("production host must have zero launches/PIDs: %+v", prodHost.Stats())
	}

	// B. 注入受控测试启动器，逐项核验全部反例均零启动，且合法进程请求特权能力一律 permission_denied。
	launcher := newTestControlledLauncher(stagingDir, binSHA)
	testHost := New(Config{
		DataDir:     dataDir,
		StagingDir:  stagingDir,
		Launcher:    launcher,
		TrustPolicy: policy,
	})
	t.Cleanup(func() {
		_ = testHost.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})
	if _, err := testHost.Refresh(context.Background()); err != nil {
		t.Fatalf("testHost Refresh failed: %v", err)
	}

	rejectedTools := []struct {
		tool     string
		wantCode pluginapi.Code
	}{
		{"fixture.unsigned/echo", pluginapi.CodeUntrusted},
		{"fixture.badsig/echo", pluginapi.CodeUntrusted},
		{"fixture.tampermanifest/echo", pluginapi.CodeUntrusted},
		{"fixture.tamperbin/echo", pluginapi.CodeUntrusted},
		{"fixture.unknownkey/echo", pluginapi.CodeUntrusted},
		{"fixture.revokedkey/echo", pluginapi.CodeUntrusted},
		{"fixture.wrongtarget/echo", pluginapi.CodeIncompatible},
		{"fixture.wrongdir/echo", pluginapi.CodeInvalidManifest},
		{"fixture.incompat/echo", pluginapi.CodeInvalidManifest}, // minMinor=2 > maxMinor=0
		{"fixture.symlink/echo", pluginapi.CodeUntrusted},
	}
	for _, tc := range rejectedTools {
		_, err := testHost.Call(context.Background(), tc.tool, json.RawMessage(`{"text":"x"}`))
		var gotErr *pluginapi.Error
		if !errors.As(err, &gotErr) || gotErr.Code != tc.wantCode {
			t.Errorf("tool %s expected %s, got %v", tc.tool, tc.wantCode, err)
		}
	}
	if testHost.Stats().LaunchAttempts != 0 {
		t.Fatalf("no rejected plugin may ever be launched, got %d launches", testHost.Stats().LaunchAttempts)
	}

	// C. 空 keyring 一律拒绝。
	emptyKeyHost := New(Config{DataDir: dataDir, StagingDir: stagingDir, Launcher: launcher, TrustPolicy: TrustPolicy{}})
	defer emptyKeyHost.Close(context.Background())
	_, _ = emptyKeyHost.Refresh(context.Background())
	if _, err := emptyKeyHost.Call(context.Background(), "fixture.good/echo", json.RawMessage(`{"text":"x"}`)); !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("empty keyring must reject with untrusted, got %v", err)
	}

	// D. 受控启动的合法进程请求 workspace.read 与 approval.request（清单已声明）仍一律 permission_denied。
	for _, capName := range []string{"workspace.read", "approval.request"} {
		res, err := testHost.Call(context.Background(), "fixture.good/req_cap", json.RawMessage(fmt.Sprintf(`{"capability":%q}`, capName)))
		if err != nil {
			t.Fatalf("req_cap(%s) failed: %v", capName, err)
		}
		var out struct {
			Denied bool   `json:"denied"`
			Code   string `json:"code"`
		}
		_ = json.Unmarshal(res.Output, &out)
		if !out.Denied || out.Code != string(pluginapi.CodePermissionDenied) {
			t.Fatalf("capability %s must be permission_denied, got %+v", capName, out)
		}
	}
	if testHost.Stats().DeniedCaps < 2 {
		t.Fatalf("expected DeniedCaps >= 2, got %d", testHost.Stats().DeniedCaps)
	}
}

func TestApproveLocalTrustUIAssetsStagingAndRevoke(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	dataDir := t.TempDir()
	envDir := filepath.Join(dataDir, "env-plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	writeLocalDemo := func(htmlBody string) string {
		t.Helper()
		htmlBytes := []byte(htmlBody)
		sum := sha256.Sum256(htmlBytes)
		uiSHA := hex.EncodeToString(sum[:])

		pluginDir := filepath.Join(envDir, "local.demo")
		if err := os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), htmlBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		return installTestPlugin(t, envDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID:      "local.demo",
			SkipSig: true,
			MutateJSON: func(s string) string {
				uiBlock := fmt.Sprintf(`"uiAssets": [{"path": "ui/index.html", "sha256": %q, "size": %d}],`, uiSHA, len(htmlBytes))
				s = strings.Replace(s, `"tools": [`, uiBlock+"\n  \"tools\": [", 1)
				settingsSlot := `{ "kind": "settings", "id": "demo_settings", "title": "Demo Settings", "entry": "ui/index.html" },`
				return strings.Replace(s, `"uiSlots": [`, "\"uiSlots\": [\n    "+settingsSlot, 1)
			},
		})
	}
	writeLocalDemo("<html><body>v1</body></html>")

	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:     dataDir,
		PluginRoots: []PluginRoot{{Origin: OriginEnvPath, Dir: envDir}},
		StagingDir:  stagingDir,
		Launcher:    launcher,
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})

	// 1. 首次扫描未审批本地插件：标记 LocalTrustPending 与 local_approval_required，且零启动。
	cat, err := host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if len(cat.Plugins) != 1 {
		t.Fatalf("expected 1 local plugin, got %d", len(cat.Plugins))
	}
	p0 := cat.Plugins[0]
	if p0.Status != StatusDisabled || !p0.LocalTrustPending || p0.DisabledReason != LocalTrustReasonRequired || !p0.HasSettings {
		t.Fatalf("unexpected pending local plugin entry: %+v", p0)
	}
	_, err = host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"blocked"}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("unapproved local plugin expected untrusted, got %v", err)
	}
	if host.Stats().LaunchAttempts != 0 {
		t.Fatalf("unapproved local plugin must not launch, got %d", host.Stats().LaunchAttempts)
	}

	// 2. 审阅通过（非 DevMode）：持久化 trusted-local.json、就绪、不可变 UIAssets staging 核验通过且可调用。
	if err := host.ApproveLocalTrust(context.Background(), "local.demo", LocalTrustApproveOptions{}); err != nil {
		t.Fatalf("ApproveLocalTrust(false) failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "trusted-local.json")); err != nil {
		t.Fatalf("expected trusted-local.json to be persisted: %v", err)
	}
	cat = host.List()
	if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].LocalTrustPending || !cat.Plugins[0].HasSettings {
		t.Fatalf("approved local plugin expected enabled, got %+v", cat.Plugins)
	}
	uiDir, gen, assets, ok := host.StagedUIAssets("local.demo")
	if !ok || uiDir == "" || gen == "" || len(assets) != 1 || assets[0].Path != "ui/index.html" {
		t.Fatalf("unexpected StagedUIAssets result: dir=%q gen=%q assets=%+v ok=%v", uiDir, gen, assets, ok)
	}
	stagedHTML, err := os.ReadFile(filepath.Join(uiDir, "index.html"))
	if err != nil || string(stagedHTML) != "<html><body>v1</body></html>" {
		t.Fatalf("staged ui/index.html mismatch: got=%q err=%v", string(stagedHTML), err)
	}
	if _, err := host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"trusted"}`)); err != nil {
		t.Fatalf("approved local plugin call failed: %v", err)
	}
	if _, alive := host.RunningPID("local.demo"); !alive {
		t.Fatal("expected running PID after approved local call")
	}

	// 3. 非开发模式下本地文件摘要变更：Refresh 立即停用运行实例并标记 local_digest_changed。
	writeLocalDemo("<html><body>v2-mutated</body></html>")
	cat, err = host.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh after local mutation failed: %v", err)
	}
	if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled || !cat.Plugins[0].LocalTrustPending || cat.Plugins[0].DisabledReason != LocalTrustReasonDigestChanged {
		t.Fatalf("expected local_digest_changed pending entry, got %+v", cat.Plugins)
	}
	if _, alive := host.RunningPID("local.demo"); alive {
		t.Fatal("mutated non-dev local plugin process must be terminated immediately on Refresh")
	}

	// 4. 以 DevMode 重新审批后允许热更新，随后 RevokeLocalTrust 立即停机并回到待审批状态。
	if err := host.ApproveLocalTrust(context.Background(), "local.demo", LocalTrustApproveOptions{DevMode: true}); err != nil {
		t.Fatalf("ApproveLocalTrust(devMode=true) failed: %v", err)
	}
	if _, err := host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"dev_ok"}`)); err != nil {
		t.Fatalf("devMode local plugin call failed: %v", err)
	}
	writeLocalDemo("<html><body>v3-dev</body></html>")
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled {
		t.Fatalf("devMode plugin should stay enabled after local rebuild: cat=%+v err=%v", cat.Plugins, err)
	}
	uiDirV3, _, _, ok := host.StagedUIAssets("local.demo")
	if !ok {
		t.Fatal("expected StagedUIAssets ok after devMode rebuild")
	}
	stagedV3, err := os.ReadFile(filepath.Join(uiDirV3, "index.html"))
	if err != nil || string(stagedV3) != "<html><body>v3-dev</body></html>" {
		t.Fatalf("expected v3 staged html, got=%q err=%v", string(stagedV3), err)
	}
	if _, err := host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"dev_v3"}`)); err != nil {
		t.Fatalf("devMode v3 call failed: %v", err)
	}

	if err := host.RevokeLocalTrust(context.Background(), "local.demo"); err != nil {
		t.Fatalf("RevokeLocalTrust failed: %v", err)
	}
	cat = host.List()
	if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled || !cat.Plugins[0].LocalTrustPending || cat.Plugins[0].DisabledReason != LocalTrustReasonRequired {
		t.Fatalf("revoked local plugin expected pending approval, got %+v", cat.Plugins)
	}
	if _, alive := host.RunningPID("local.demo"); alive {
		t.Fatal("RevokeLocalTrust must immediately stop running plugin process")
	}
}

func TestOriginLocalDirectTrustHotReloadAndTamperQuarantine(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	writeLocalDirect := func(htmlBody string) string {
		t.Helper()
		htmlBytes := []byte(htmlBody)
		sum := sha256.Sum256(htmlBytes)
		uiSHA := hex.EncodeToString(sum[:])

		pluginDir := filepath.Join(localDir, "local.direct")
		if err := os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), htmlBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		return installTestPlugin(t, localDir, binBytes, binSHA, tpl, fixtureInstallOpts{
			ID:      "local.direct",
			SkipSig: true,
			MutateJSON: func(s string) string {
				uiBlock := fmt.Sprintf(`"uiAssets": [{"path": "ui/index.html", "sha256": %q, "size": %d}],`, uiSHA, len(htmlBytes))
				s = strings.Replace(s, `"tools": [`, uiBlock+"\n  \"tools\": [", 1)
				settingsSlot := `{ "kind": "settings", "id": "direct_settings", "title": "Direct Settings", "entry": "ui/index.html" },`
				return strings.Replace(s, `"uiSlots": [`, "\"uiSlots\": [\n    "+settingsSlot, 1)
			},
		})
	}
	pluginDir := writeLocalDirect("<html><body>v1</body></html>")

	launcher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		Launcher:   launcher,
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		launcher.assertZeroResidualProcesses(t)
	})

	// 1. local-plugins 下无签名插件无需审批即可启用、暂存 UI 并调用。
	cat, err := host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].LocalTrustPending {
		t.Fatalf("local-plugins plugin expected enabled directly, got cat=%+v err=%v", cat.Plugins, err)
	}
	uiDir, _, _, ok := host.StagedUIAssets("local.direct")
	if !ok {
		t.Fatal("expected StagedUIAssets ok for local-plugins plugin")
	}
	if got, err := os.ReadFile(filepath.Join(uiDir, "index.html")); err != nil || string(got) != "<html><body>v1</body></html>" {
		t.Fatalf("staged v1 ui mismatch: got=%q err=%v", string(got), err)
	}
	if _, err := host.Call(context.Background(), "local.direct/echo", json.RawMessage(`{"text":"v1"}`)); err != nil {
		t.Fatalf("local-plugins plugin call failed: %v", err)
	}

	// 2. 重新编译/覆盖写入一致的新清单与 UI 资产时，免复审无感热更新。
	writeLocalDirect("<html><body>v2</body></html>")
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || cat.Plugins[0].LocalTrustPending {
		t.Fatalf("local-plugins rebuild expected seamless hot-reload, got cat=%+v err=%v", cat.Plugins, err)
	}
	uiDirV2, _, _, ok := host.StagedUIAssets("local.direct")
	if !ok {
		t.Fatal("expected StagedUIAssets ok after v2 rebuild")
	}
	if got, err := os.ReadFile(filepath.Join(uiDirV2, "index.html")); err != nil || string(got) != "<html><body>v2</body></html>" {
		t.Fatalf("staged v2 ui mismatch: got=%q err=%v", string(got), err)
	}
	if _, err := host.Call(context.Background(), "local.direct/echo", json.RawMessage(`{"text":"v2"}`)); err != nil {
		t.Fatalf("v2 call failed: %v", err)
	}

	// 3. 磁盘资产被篡改（与 manifest SHA-256 不符）时必须立即隔离并强杀存活实例。
	if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), []byte("<html><body>tampered</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err = host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled || cat.Plugins[0].DisabledCode != pluginapi.CodeUntrusted {
		t.Fatalf("tampered local-plugins asset must quarantine plugin, got cat=%+v err=%v", cat.Plugins, err)
	}
	if _, alive := host.RunningPID("local.direct"); alive {
		t.Fatal("tampered local-plugins process must be force-killed on Refresh")
	}
}

func TestApproveLocalTrustOptionsDirectAndTOCTOU(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	dataDir := t.TempDir()
	localDir := filepath.Join(dataDir, "local-plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	htmlBytes := []byte("<html><body>direct-v1</body></html>")
	uiSum := sha256.Sum256(htmlBytes)
	uiSHA := hex.EncodeToString(uiSum[:])
	pluginDir := filepath.Join(localDir, "vendor.direct-local")
	if err := os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), htmlBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	installTestPlugin(t, localDir, binBytes, binSHA, tpl, fixtureInstallOpts{
		ID:      "vendor.direct-local",
		SkipSig: true,
		MutateJSON: func(s string) string {
			s = strings.Replace(s, `"runtime": "native-bin",`, `"runtime": "native-bin", "execution": "direct",`, 1)
			uiBlock := fmt.Sprintf(`"uiAssets": [{"path": "ui/index.html", "sha256": %q, "size": %d}],`, uiSHA, len(htmlBytes))
			s = strings.Replace(s, `"tools": [`, uiBlock+"\n  \"tools\": [", 1)
			settingsSlot := `{ "kind": "settings", "id": "direct_settings", "title": "Direct Settings", "entry": "ui/index.html" },`
			return strings.Replace(s, `"uiSlots": [`, "\"uiSlots\": [\n    "+settingsSlot, 1)
		},
	})
	rawMan, err := os.ReadFile(filepath.Join(pluginDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	manSum := sha256.Sum256(rawMan)
	wantManSHA := hex.EncodeToString(manSum[:])
	wantUIDigest, err := trust.VerifyUIAssets(pluginDir, []pluginapi.AssetDigest{{
		Path: "ui/index.html", SHA256: uiSHA, Size: int64(len(htmlBytes)),
	}})
	if err != nil {
		t.Fatalf("VerifyUIAssets failed: %v", err)
	}

	directLauncher := newTestControlledLauncher(stagingDir, binSHA)
	host := New(Config{
		DataDir:        dataDir,
		StagingDir:     stagingDir,
		Launcher:       DenySandboxLauncher{},
		DirectLauncher: directLauncher,
	})
	t.Cleanup(func() {
		_ = host.Close(context.Background())
		directLauncher.assertZeroResidualProcesses(t)
	})

	cat, err := host.Refresh(context.Background())
	if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled || !cat.Plugins[0].LocalTrustPending {
		t.Fatalf("unsigned direct local plugin must start pending trust, got cat=%+v err=%v", cat.Plugins, err)
	}

	assertErr := func(label string, got error, wantCode pluginapi.Code, wantSubstr string) {
		t.Helper()
		var pe *pluginapi.Error
		if !errors.As(got, &pe) || pe.Code != wantCode || (wantSubstr != "" && !strings.Contains(pe.Message, wantSubstr)) {
			t.Fatalf("%s: got %v, want %s (%q)", label, got, wantCode, wantSubstr)
		}
	}

	// 1. 严禁 AllowDirect && DevMode 组合。
	assertErr("AllowDirect+DevMode", host.ApproveLocalTrust(context.Background(), "vendor.direct-local", LocalTrustApproveOptions{
		AllowDirect: true,
		DevMode:     true,
	}), pluginapi.CodeInvalidArgument, "")

	// 2. 清单声明 execution="direct" 但调用方未显式授权 AllowDirect，必须拒绝。
	assertErr("missing AllowDirect", host.ApproveLocalTrust(context.Background(), "vendor.direct-local", LocalTrustApproveOptions{
		AllowDirect: false,
	}), pluginapi.CodePermissionDenied, "")

	// 3. 防 TOCTOU：ExpectedDir / ExpectedManifest / ExpectedArtifact / ExpectedUIAssets 任一不一致均返 local_digest_changed。
	for _, tc := range []struct {
		name string
		opts LocalTrustApproveOptions
	}{
		{"wrong dir", LocalTrustApproveOptions{AllowDirect: true, ExpectedDir: filepath.Join(t.TempDir(), "other")}},
		{"wrong manifest", LocalTrustApproveOptions{AllowDirect: true, ExpectedDir: pluginDir, ExpectedManifest: strings.Repeat("0", 64)}},
		{"wrong artifact", LocalTrustApproveOptions{AllowDirect: true, ExpectedDir: pluginDir, ExpectedManifest: wantManSHA, ExpectedArtifact: strings.Repeat("f", 64)}},
		{"wrong uiAssets", LocalTrustApproveOptions{AllowDirect: true, ExpectedDir: pluginDir, ExpectedManifest: wantManSHA, ExpectedArtifact: binSHA, ExpectedUIAssets: strings.Repeat("a", 64)}},
	} {
		assertErr(tc.name, host.ApproveLocalTrust(context.Background(), "vendor.direct-local", tc.opts), pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)
	}

	// 4. 完整匹配快照 + AllowDirect=true 批准通过，直跑插件就绪并经 DirectLauncher 可调用，随后撤销恢复待审。
	if err := host.ApproveLocalTrust(context.Background(), "vendor.direct-local", LocalTrustApproveOptions{
		AllowDirect:      true,
		ExpectedDir:      pluginDir,
		ExpectedManifest: wantManSHA,
		ExpectedArtifact: binSHA,
		ExpectedUIAssets: wantUIDigest,
	}); err != nil {
		t.Fatalf("ApproveLocalTrust with exact snapshot failed: %v", err)
	}
	cat = host.List()
	if len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled ||
		cat.Plugins[0].Execution != pluginapi.ExecutionDirect ||
		cat.Plugins[0].TrustSource != TrustSourceLocalFingerprint ||
		!cat.Plugins[0].DirectAuthorized {
		t.Fatalf("approved local direct plugin entry unexpected: %+v", cat.Plugins)
	}
	if _, err := host.Call(context.Background(), "vendor.direct-local/echo", json.RawMessage(`{"text":"direct-ok"}`)); err != nil {
		t.Fatalf("approved local direct plugin call failed: %v", err)
	}
	if err := host.RevokeLocalTrust(context.Background(), "vendor.direct-local"); err != nil {
		t.Fatalf("RevokeLocalTrust failed: %v", err)
	}
	cat = host.List()
	if len(cat.Plugins) != 1 || !cat.Plugins[0].LocalTrustPending || cat.Plugins[0].DirectAuthorized {
		t.Fatalf("revoked local direct plugin should return to pending: %+v", cat.Plugins)
	}
}
