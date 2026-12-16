// pluginhost_trust_test.go 覆盖签名信任策略、版本与启动器边界、特权能力拒绝及本地/开发目录默认信任与 UI 资产暂存测试。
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
)

func TestTrustVersionIsolationAndPermissionNegatives(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)
	pub, priv := generateTestKeypair(t)
	_, unknownPriv := generateTestKeypair(t)
	revokedPub, revokedPriv := generateTestKeypair(t)

	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")

	// 1. 合法签名插件（用于生产默认 DenyProcessLauncher 测试）。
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

	// A. 真实生产默认装配（无 Launcher，默认 DenyProcessLauncher）：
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
		t.Fatalf("production DenyProcessLauncher must not expose external tools in executable catalog: %+v", cat.Tools)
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

func TestOriginLocalAndEnvDefaultTrustHotReloadAndTamperQuarantine(t *testing.T) {
	binBytes, binSHA, tpl := buildExternalFixture(t)

	for _, tc := range []struct {
		name     string
		origin   PluginOrigin
		subDir   string
		explicit bool
	}{
		{"origin_local", OriginLocal, "local-plugins", false},
		{"origin_env_path", OriginEnvPath, "env-plugins", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			rootDir := filepath.Join(dataDir, tc.subDir)
			stagingDir := filepath.Join(dataDir, ".plugin-staging")

			writeDemo := func(htmlBody string) string {
				t.Helper()
				htmlBytes := []byte(htmlBody)
				sum := sha256.Sum256(htmlBytes)
				uiSHA := hex.EncodeToString(sum[:])

				pluginDir := filepath.Join(rootDir, "local.demo")
				if err := os.MkdirAll(filepath.Join(pluginDir, "ui"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), htmlBytes, 0o600); err != nil {
					t.Fatal(err)
				}
				return installTestPlugin(t, rootDir, binBytes, binSHA, tpl, fixtureInstallOpts{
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
			pluginDir := writeDemo("<html><body>v1</body></html>")

			launcher := newTestControlledLauncher(stagingDir, binSHA)
			cfg := Config{
				DataDir:    dataDir,
				StagingDir: stagingDir,
				Launcher:   launcher,
			}
			if tc.explicit {
				cfg.PluginRoots = []PluginRoot{{Origin: tc.origin, Dir: rootDir}}
			}
			host := New(cfg)
			t.Cleanup(func() {
				_ = host.Close(context.Background())
				launcher.assertZeroResidualProcesses(t)
			})

			// 1. 无签名本地/开发目录插件默认信任，无需审批即可启用、暂存 UI 并调用。
			cat, err := host.Refresh(context.Background())
			if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled || !cat.Plugins[0].HasSettings {
				t.Fatalf("%s plugin expected enabled directly, got cat=%+v err=%v", tc.name, cat.Plugins, err)
			}
			uiDir, _, _, ok := host.StagedUIAssets("local.demo")
			if !ok {
				t.Fatalf("expected StagedUIAssets ok for %s plugin", tc.name)
			}
			if got, err := os.ReadFile(filepath.Join(uiDir, "index.html")); err != nil || string(got) != "<html><body>v1</body></html>" {
				t.Fatalf("staged v1 ui mismatch: got=%q err=%v", string(got), err)
			}
			if _, err := host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"v1"}`)); err != nil {
				t.Fatalf("%s plugin call failed: %v", tc.name, err)
			}

			// 2. 重新编译/覆盖写入一致的新清单与 UI 资产时，无感热更新。
			writeDemo("<html><body>v2</body></html>")
			cat, err = host.Refresh(context.Background())
			if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusEnabled {
				t.Fatalf("%s rebuild expected seamless hot-reload, got cat=%+v err=%v", tc.name, cat.Plugins, err)
			}
			uiDirV2, _, _, ok := host.StagedUIAssets("local.demo")
			if !ok {
				t.Fatal("expected StagedUIAssets ok after v2 rebuild")
			}
			if got, err := os.ReadFile(filepath.Join(uiDirV2, "index.html")); err != nil || string(got) != "<html><body>v2</body></html>" {
				t.Fatalf("staged v2 ui mismatch: got=%q err=%v", string(got), err)
			}
			if _, err := host.Call(context.Background(), "local.demo/echo", json.RawMessage(`{"text":"v2"}`)); err != nil {
				t.Fatalf("v2 call failed: %v", err)
			}

			// 3. 磁盘资产被篡改（与 manifest SHA-256 不符）时必须立即隔离并强杀存活实例。
			if err := os.WriteFile(filepath.Join(pluginDir, "ui", "index.html"), []byte("<html><body>tampered</body></html>"), 0o600); err != nil {
				t.Fatal(err)
			}
			cat, err = host.Refresh(context.Background())
			if err != nil || len(cat.Plugins) != 1 || cat.Plugins[0].Status != StatusDisabled || cat.Plugins[0].DisabledCode != pluginapi.CodeUntrusted {
				t.Fatalf("tampered %s asset must quarantine plugin, got cat=%+v err=%v", tc.name, cat.Plugins, err)
			}
			if _, alive := host.RunningPID("local.demo"); alive {
				t.Fatalf("tampered %s process must be force-killed on Refresh", tc.name)
			}
		})
	}
}
