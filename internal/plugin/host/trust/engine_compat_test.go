package trust

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func writeEngineManifestPluginDir(
	t *testing.T,
	pluginDir, id string,
	apiRange pluginapi.VersionRange,
	engines []pluginapi.EngineDecl,
	execution pluginapi.ExecutionMode,
) []byte {
	t.Helper()
	bundle := []byte("export default {};\n")
	distPath := filepath.Join(pluginDir, "dist", "index.mjs")
	if err := os.MkdirAll(filepath.Dir(distPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(distPath, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         "1.0.0",
		DisplayName:     "Engine Fixture " + id,
		API:             apiRange,
		Runtime:         pluginapi.RuntimeNode,
		Execution:       execution,
		Artifacts: map[string]pluginapi.Artifact{
			"any": {
				Path:   "dist/index.mjs",
				SHA256: sha256HexBytes(bundle),
				Size:   int64(len(bundle)),
			},
		},
		Engines: engines,
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExternalEnginePluginRequiresAPI23(t *testing.T) {
	officialPub, officialPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thirdPub, thirdPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	marketRoot := filepath.Join(base, "market")
	localRoot := filepath.Join(base, "local")

	engines := []pluginapi.EngineDecl{{ID: "acp", DisplayName: "ACP Engine"}}
	policy := TrustPolicy{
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
				AllowedPrefixes:      []string{"com.third"},
				AllowDirectExecution: false,
			},
		},
	}

	// 1. 声明了 Engines 但 api.maxMinor < 3（2.1 / 2.2）：无论市场已签或本地无签均返 CodeIncompatible。
	for _, tc := range []struct {
		name string
		api  pluginapi.VersionRange
	}{
		{"v21-engine", pluginapi.V2_1Range},
		{"v22-engine", pluginapi.V2_2Range},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(marketRoot, "com.plumeai."+tc.name)
			raw := writeEngineManifestPluginDir(t, dir, "com.plumeai."+tc.name, tc.api, engines, "")
			sig, serr := SignManifest(raw, "k-official", officialPriv)
			if serr != nil {
				t.Fatal(serr)
			}
			_, err := VerifyForOrigin(OriginMarket, dir, raw, sig, policy)
			assertPluginErr(t, err, pluginapi.CodeIncompatible, "")

			// 坏签仍须优先返 CodeUntrusted，绝不绕过验签错误码。
			_, badErr := VerifyForOrigin(OriginMarket, dir, raw, flipSigByte(t, sig), policy)
			assertPluginErr(t, badErr, pluginapi.CodeUntrusted, "")

			// 无签名 OriginLocal 旧引擎直接返 CodeIncompatible（而非 LocalTrustPending）。
			_, locErr := VerifyForOrigin(OriginLocal, dir, raw, nil, policy)
			assertPluginErr(t, locErr, pluginapi.CodeIncompatible, "")
			if IsLocalTrustPendingErr(locErr) {
				t.Fatalf("incompatible <2.3 engine must not be treated as local trust pending: %v", locErr)
			}
		})
	}

	// 2. 第三方非官方密钥签名的 <2.3 直跑引擎：安全拒绝 CodeUntrusted 优先于兼容性错误。
	thirdDir := filepath.Join(marketRoot, "com.third.olddirect")
	thirdRaw := writeEngineManifestPluginDir(t, thirdDir, "com.third.olddirect", pluginapi.V2_2Range, engines, pluginapi.ExecutionDirect)
	thirdSig, err := SignManifest(thirdRaw, "k-third", thirdPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, err = VerifyForOrigin(OriginMarket, thirdDir, thirdRaw, thirdSig, policy)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, directExecutionUntrustedMsg)

	// 3. 升级至 api.maxMinor >= 3（2.3）的外部引擎插件放行；非引擎插件（Engines 为空）保持 2.0/2.1/2.2 兼容。
	okEngDir := filepath.Join(marketRoot, "com.plumeai.v23eng")
	okEngRaw := writeEngineManifestPluginDir(t, okEngDir, "com.plumeai.v23eng", pluginapi.V2_3Range, engines, pluginapi.ExecutionDirect)
	okEngSig, err := SignManifest(okEngRaw, "k-official", officialPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(okEngDir, "manifest.sig"), okEngSig, 0o600); err != nil {
		t.Fatal(err)
	}
	vmEng, err := VerifyForOrigin(OriginMarket, okEngDir, okEngRaw, okEngSig, policy)
	if err != nil || !vmEng.DirectAuthorized || vmEng.TrustSource != TrustSourceOfficialKey {
		t.Fatalf("v2.3 official direct engine should pass: vm=%+v err=%v", vmEng, err)
	}

	plainDir := filepath.Join(localRoot, "vendor.v22tool")
	plainRaw := writeEngineManifestPluginDir(t, plainDir, "vendor.v22tool", pluginapi.V2_2Range, nil, "")
	if _, err := VerifyForOrigin(OriginLocal, plainDir, plainRaw, nil, policy); err != nil {
		t.Fatalf("non-engine v2.2 plugin must remain compatible: %v", err)
	}

	// 4. DiscoverPluginRoots 端到端对旧 2.2 引擎标 CodeIncompatible。
	oldDiscDir := filepath.Join(localRoot, "vendor.oldeng")
	writeEngineManifestPluginDir(t, oldDiscDir, "vendor.oldeng", pluginapi.V2_2Range, engines, "")
	got, err := DiscoverPluginRoots(
		[]PluginRoot{{Origin: OriginLocal, Dir: localRoot}, {Origin: OriginMarket, Dir: marketRoot}},
		NewVerifier(),
		policy,
		pluginapi.HostAPIRange,
		CurrentPlatform(),
	)
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}
	if p := byID["vendor.oldeng"]; p == nil || !p.Disabled() || p.DisabledCode != pluginapi.CodeIncompatible || p.LocalTrustPending || !strings.Contains(p.DisabledReason, "2.3") {
		t.Fatalf("expected vendor.oldeng disabled with CodeIncompatible mentioning 2.3, got %+v", p)
	}
	if p := byID["com.plumeai.v23eng"]; p == nil || p.Disabled() || !p.DirectAuthorized {
		t.Fatalf("expected com.plumeai.v23eng enabled, got %+v", p)
	}
}
