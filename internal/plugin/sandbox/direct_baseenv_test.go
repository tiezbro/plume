// direct_baseenv_test.go 验证 DirectLauncher 注入自定义 BaseEnv 时生效且仍强制经过敏感键净化与回环 NO_PROXY 硬化。
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

func TestDirectLauncherCustomBaseEnvInjectedAndSanitized(t *testing.T) {
	probeBin := buildDirectProbeBytes(t)
	stagedBin := stageProbeCopy(t, probeBin)
	tempDir := t.TempDir()

	var ctxSeen bool
	launcher := &DirectLauncher{
		BaseEnv: func(ctx context.Context) []string {
			ctxSeen = ctx != nil
			return []string{
				directProbeModeEnv + "=inspect",
				"PATH=/custom/login/bin:/usr/bin",
				"HTTPS_PROXY=http://login-proxy.example.com:8080",
				"LOGIN_SHELL_API_KEY=from-login-shell",
				"DYLD_INSERT_LIBRARIES=/evil/injected.dylib",
				"LD_PRELOAD=/evil/injected.so",
				"NODE_OPTIONS=--require=/evil/preload.js",
				"BASH_ENV=/evil/bash_env.sh",
				"no_proxy=corp.example.com",
				"PLUME_PLUGIN_ID=spoofed.plugin",
			}
		},
	}

	child, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.acp",
		Generation: "g-baseenv",
		Runtime:    pluginapi.RuntimeNativeBin,
		StagedPath: stagedBin,
	}, pluginhost.LaunchPolicy{
		PluginID:   "com.plumeai.acp",
		Generation: "g-baseenv",
		Runtime:    pluginapi.RuntimeNativeBin,
		TempDir:    tempDir,
		Locale:     "zh-Hans",
	})
	if err != nil {
		t.Fatalf("DirectLauncher with custom BaseEnv failed: %v", err)
	}
	outBytes, _ := io.ReadAll(child.Stdout())
	errBytes, _ := io.ReadAll(child.Stderr())
	if waitErr := child.Wait(); waitErr != nil {
		t.Fatalf("probe exited with error: %v stderr=%s", waitErr, string(errBytes))
	}
	if !ctxSeen {
		t.Fatal("expected BaseEnv to receive non-nil context")
	}

	var rep struct {
		Env []string `json:"env"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(outBytes), &rep); err != nil {
		t.Fatalf("parse probe output failed: %v raw=%q", err, string(outBytes))
	}
	kv := make(map[string]string, len(rep.Env))
	for _, entry := range rep.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if k == "no_proxy" {
				t.Fatal("lowercase no_proxy must be stripped even with custom BaseEnv")
			}
			kv[k] = v
		}
	}
	if kv["PATH"] != "/custom/login/bin:/usr/bin" ||
		kv["HTTPS_PROXY"] != "http://login-proxy.example.com:8080" ||
		kv["LOGIN_SHELL_API_KEY"] != "from-login-shell" {
		t.Fatalf("custom BaseEnv variables were not propagated: %v", kv)
	}
	for _, forbidden := range []string{"DYLD_INSERT_LIBRARIES", "LD_PRELOAD", "NODE_OPTIONS", "BASH_ENV"} {
		if _, exists := kv[forbidden]; exists {
			t.Fatalf("dangerous key %q from custom BaseEnv must still be stripped", forbidden)
		}
	}
	noProxyNorm := "," + strings.ToLower(kv["NO_PROXY"]) + ","
	for _, want := range []string{"corp.example.com", "127.0.0.1", "localhost", "::1"} {
		if !strings.Contains(noProxyNorm, ","+want+",") {
			t.Fatalf("NO_PROXY=%q missing %q", kv["NO_PROXY"], want)
		}
	}
	if kv[envPlumePluginID] != "com.plumeai.acp" {
		t.Fatalf("host PLUME_PLUGIN_ID must override spoofed value, got %q", kv[envPlumePluginID])
	}
}
