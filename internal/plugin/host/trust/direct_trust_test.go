package trust

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestAllowDirectExecutionKeyringIsolation(t *testing.T) {
	pubInjected, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubExternal, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubBaseNormal, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 内置 plume-official-v2 与构建期注入的官方密钥保留 AllowDirectExecution=true。
	injectedRaw, err := json.Marshal([]KeyringEntry{
		{
			KeyID:                "plume-official-direct",
			PublicKeyHex:         hex.EncodeToString(pubInjected),
			AllowedPrefixes:      []string{"com.plumeai"},
			AllowDirectExecution: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(injectedRaw))
	pol := ReleasePolicy()
	byID := make(map[string]TrustedKey, len(pol.Keys))
	for _, k := range pol.Keys {
		byID[k.KeyID] = k
	}
	if !byID["plume-official-v2"].AllowDirectExecution || !byID["plume-official-direct"].AllowDirectExecution {
		t.Fatalf("内置与构建期注入官方密钥均须保留 AllowDirectExecution=true，got=%+v", pol.Keys)
	}

	// 2. 外部 ParseKeyringJSON 即使声明 allowDirectExecution=true 也强制剥离为 false。
	extJSON, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:                "ext-partner",
			PublicKeyHex:         hex.EncodeToString(pubExternal),
			AllowedPrefixes:      []string{"com.partner"},
			AllowDirectExecution: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	extKeys, err := ParseKeyringJSON(extJSON)
	if err != nil || len(extKeys) != 1 {
		t.Fatalf("ParseKeyringJSON failed: keys=%+v err=%v", extKeys, err)
	}
	if extKeys[0].AllowDirectExecution {
		t.Fatalf("安全违规：外部 ParseKeyringJSON 绝不可保留 AllowDirectExecution=true：%+v", extKeys[0])
	}

	// 3. MergeKeyring 保留 base 官方密钥的 AllowDirectExecution，强制剥离 extra 并禁止为已有 base 密钥提权。
	base := append(pol.Keys, TrustedKey{
		KeyID:                "base-sandbox-only",
		PublicKey:            pubBaseNormal,
		AllowedPrefixes:      []string{"com.partner"},
		AllowDirectExecution: false,
	})
	extra := []TrustedKey{
		{
			KeyID:                "base-sandbox-only",
			PublicKey:            pubBaseNormal,
			AllowedPrefixes:      []string{"com.partner"},
			AllowDirectExecution: true,
		},
		{
			KeyID:                "extra-struct-direct",
			PublicKey:            pubExternal,
			AllowedPrefixes:      []string{"com.partner"},
			AllowDirectExecution: true,
		},
		{
			KeyID:                "plume-official-direct",
			PublicKey:            pubInjected,
			AllowedPrefixes:      []string{"com.plumeai"},
			Revoked:              true,
			AllowDirectExecution: false,
		},
	}
	merged := MergeKeyring(base, extra)
	mergedByID := make(map[string]TrustedKey, len(merged))
	for _, k := range merged {
		mergedByID[k.KeyID] = k
	}
	if !mergedByID["plume-official-v2"].AllowDirectExecution || mergedByID["plume-official-v2"].Revoked {
		t.Fatalf("MergeKeyring 应保留 base 官方密钥的 AllowDirectExecution=true：%+v", mergedByID["plume-official-v2"])
	}
	if !mergedByID["plume-official-direct"].Revoked {
		t.Fatalf("MergeKeyring 应允许单向吊销 base 官方直跑密钥：%+v", mergedByID["plume-official-direct"])
	}
	if mergedByID["base-sandbox-only"].AllowDirectExecution {
		t.Fatalf("安全违规：extra 绝不可为已有 base 密钥提权 AllowDirectExecution：%+v", mergedByID["base-sandbox-only"])
	}
	if gotExt, ok := mergedByID["extra-struct-direct"]; !ok || gotExt.AllowDirectExecution {
		t.Fatalf("安全违规：MergeKeyring 必须强制清除 extra 的 AllowDirectExecution=false：%+v", gotExt)
	}
}

func TestLocalTrustStoreAllowDirectAndForbidsDevMode(t *testing.T) {
	base := t.TempDir()
	storePath := filepath.Join(base, "trusted-local.json")
	store, err := OpenLocalTrustStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	pluginDir := filepath.Join(base, "vendor.direct")
	mSHA := strings.Repeat("a", 64)
	aSHA := strings.Repeat("b", 64)
	uSHA := strings.Repeat("c", 64)

	// 1. Approve 严禁 AllowDirect && DevMode。
	err = store.Approve(LocalTrustRecord{
		PluginID:       "vendor.direct",
		OriginDir:      pluginDir,
		ManifestSHA256: mSHA,
		ArtifactSHA256: aSHA,
		UIAssetsDigest: uSHA,
		DevMode:        true,
		AllowDirect:    true,
	})
	assertPluginErr(t, err, pluginapi.CodeInvalidArgument, "")
	if _, ok := store.Lookup("vendor.direct"); ok {
		t.Fatal("非法 AllowDirect && DevMode 记录绝不可写入内存或落盘")
	}

	// 2. AllowDirect 缺少目录或核心摘要时拒绝写入。
	for _, incomplete := range []LocalTrustRecord{
		{PluginID: "vendor.direct", OriginDir: "", ManifestSHA256: mSHA, ArtifactSHA256: aSHA, AllowDirect: true},
		{PluginID: "vendor.direct", OriginDir: pluginDir, ManifestSHA256: "", ArtifactSHA256: aSHA, AllowDirect: true},
		{PluginID: "vendor.direct", OriginDir: pluginDir, ManifestSHA256: mSHA, ArtifactSHA256: "", AllowDirect: true},
	} {
		err = store.Approve(incomplete)
		assertPluginErr(t, err, pluginapi.CodeInvalidArgument, "")
	}

	// 3. 合法完整指纹 AllowDirect 批准、重开与完整四元组校验。
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "vendor.direct",
		OriginDir:      pluginDir,
		ManifestSHA256: mSHA,
		ArtifactSHA256: aSHA,
		UIAssetsDigest: uSHA,
		AllowDirect:    true,
	}); err != nil {
		t.Fatalf("Approve valid direct record failed: %v", err)
	}
	reopened, err := OpenLocalTrustStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := reopened.Verify("vendor.direct", pluginDir, mSHA, aSHA, uSHA)
	if err != nil || !rec.AllowDirect || rec.DevMode {
		t.Fatalf("expected AllowDirect verify pass, got rec=%+v err=%v", rec, err)
	}
	// 任一维度变更即拒绝。
	_, err = reopened.Verify("vendor.direct", filepath.Join(base, "other"), mSHA, aSHA, uSHA)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonRequired)
	_, err = reopened.Verify("vendor.direct", pluginDir, strings.Repeat("1", 64), aSHA, uSHA)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)
	_, err = reopened.Verify("vendor.direct", pluginDir, mSHA, strings.Repeat("2", 64), uSHA)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)
	_, err = reopened.Verify("vendor.direct", pluginDir, mSHA, aSHA, strings.Repeat("3", 64))
	assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)

	// 4. 即使磁盘文件被人为篡改为 allowDirect=true + devMode=true，Verify 也必须硬拒绝。
	tamperedRaw, err := json.Marshal(localTrustFile{
		Version: localTrustFileVersion,
		Records: []LocalTrustRecord{{
			PluginID:       "vendor.direct",
			OriginDir:      pluginDir,
			ManifestSHA256: mSHA,
			ArtifactSHA256: aSHA,
			UIAssetsDigest: uSHA,
			DevMode:        true,
			AllowDirect:    true,
			ApprovedAt:     "2026-01-01T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storePath, tamperedRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	tamperedStore, err := OpenLocalTrustStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tamperedStore.Verify("vendor.direct", pluginDir, mSHA, aSHA, uSHA)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, "")
	if IsLocalTrustPendingErr(err) {
		t.Fatalf("篡改的 AllowDirect && DevMode 记录不应被归类为普通待审错误：%v", err)
	}
}

func writeNodePluginDirWithExecution(
	t *testing.T,
	pluginDir, id, version string,
	execution pluginapi.ExecutionMode,
	bundle []byte,
	uiFiles map[string][]byte,
) (rawManifest []byte, artSHA, uiDigest string) {
	t.Helper()
	distPath := filepath.Join(pluginDir, "dist", "index.mjs")
	if err := os.MkdirAll(filepath.Dir(distPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(distPath, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	var assets []pluginapi.AssetDigest
	for rel, content := range uiFiles {
		full := filepath.Join(pluginDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatal(err)
		}
		assets = append(assets, pluginapi.AssetDigest{
			Path:   rel,
			SHA256: sha256HexBytes(content),
			Size:   int64(len(content)),
		})
	}
	artSHA = sha256HexBytes(bundle)
	m := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     "Test " + id,
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNode,
		Execution:       execution,
		Artifacts: map[string]pluginapi.Artifact{
			"any": {
				Path:   "dist/index.mjs",
				SHA256: artSHA,
				Size:   int64(len(bundle)),
			},
		},
		UIAssets: assets,
	}
	var err error
	rawManifest, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	uiDigest, err = VerifyUIAssets(pluginDir, assets)
	if err != nil {
		t.Fatal(err)
	}
	return rawManifest, artSHA, uiDigest
}

func TestVerifyForOriginDirectExecutionMatrix(t *testing.T) {
	officialPub, officialPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	extPub, extPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	directDir := filepath.Join(base, "com.plumeai.engine")
	sandboxDir := filepath.Join(base, "com.plumeai.sandboxed")
	uiFiles := map[string][]byte{"ui/index.html": []byte("<h1>ui</h1>")}
	directRaw, directArtSHA, directUIDigest := writeNodePluginDirWithExecution(
		t, directDir, "com.plumeai.engine", "1.0.0", pluginapi.ExecutionDirect, []byte("export default 1;\n"), uiFiles,
	)
	directManSHA := sha256HexBytes(directRaw)
	sandboxRaw, _, _ := writeNodePluginDirWithExecution(
		t, sandboxDir, "com.plumeai.sandboxed", "1.0.0", "", []byte("export default 2;\n"), uiFiles,
	)

	officialDirectSig, err := SignManifest(directRaw, "k-official", officialPriv)
	if err != nil {
		t.Fatal(err)
	}
	officialSandboxSig, err := SignManifest(sandboxRaw, "k-official", officialPriv)
	if err != nil {
		t.Fatal(err)
	}
	extDirectSig, err := SignManifest(directRaw, "k-external", extPriv)
	if err != nil {
		t.Fatal(err)
	}

	store, err := OpenLocalTrustStore(filepath.Join(base, "trusted-local.json"))
	if err != nil {
		t.Fatal(err)
	}
	// 通过 MergeKeyring 构造策略：官方 base 持有 AllowDirectExecution=true，外部 extra 即便请求直跑也被剥离为 false。
	keys := MergeKeyring(
		[]TrustedKey{{
			KeyID:                "k-official",
			PublicKey:            officialPub,
			AllowedPrefixes:      []string{"com.plumeai"},
			AllowDirectExecution: true,
		}},
		[]TrustedKey{{
			KeyID:                "k-external",
			PublicKey:            extPub,
			AllowedPrefixes:      []string{"com.plumeai"},
			AllowDirectExecution: true,
		}},
	)
	t.Setenv(DevAllowUnsignedEnv, "1")
	policy := TrustPolicy{
		Keys:             keys,
		AllowUnsignedDev: true,
		LocalTrust:       store,
	}

	// 1. 官方签名直跑：OriginMarket / OriginLocal / OriginEnvPath 均放行且 TrustSource=official_key, DirectAuthorized=true。
	for _, origin := range []PluginOrigin{OriginMarket, OriginLocal, OriginEnvPath} {
		vm, err := VerifyForOrigin(origin, directDir, directRaw, officialDirectSig, policy)
		if err != nil {
			t.Fatalf("official signed direct (%s) failed: %v", origin, err)
		}
		if vm.Execution != pluginapi.ExecutionDirect || vm.TrustSource != TrustSourceOfficialKey || !vm.DirectAuthorized || vm.KeyID != "k-official" {
			t.Fatalf("unexpected official direct VerifiedManifest (%s): %+v", origin, vm)
		}
	}

	// 2. 官方签名沙箱（省略 execution）：保持 TrustSource=sandbox_default, DirectAuthorized=false。
	vmOfficialSB, err := VerifyForOrigin(OriginMarket, sandboxDir, sandboxRaw, officialSandboxSig, policy)
	if err != nil {
		t.Fatalf("official signed sandbox failed: %v", err)
	}
	if vmOfficialSB.Execution != pluginapi.ExecutionSandbox || vmOfficialSB.TrustSource != TrustSourceSandboxDefault || vmOfficialSB.DirectAuthorized {
		t.Fatalf("unexpected official sandbox VerifiedManifest: %+v", vmOfficialSB)
	}

	// 3. 外部 MergeKeyring 签名声明直跑：全 Origin 均拒返 CodeUntrusted，绝不静默降级为沙箱。
	for _, origin := range []PluginOrigin{OriginMarket, OriginLocal, OriginEnvPath} {
		_, err := VerifyForOrigin(origin, directDir, directRaw, extDirectSig, policy)
		assertPluginErr(t, err, pluginapi.CodeUntrusted, directExecutionUntrustedMsg)
	}

	// 4. 无签名 OriginMarket 声明直跑（即使 AllowUnsignedDev=true）：绝不放行。
	_, err = VerifyForOrigin(OriginMarket, directDir, directRaw, nil, policy)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, directExecutionUntrustedMsg)

	// 5. 无签名 OriginLocal 沙箱：保持既有免审批体验不受影响。
	vmLocalSB, err := VerifyForOrigin(OriginLocal, sandboxDir, sandboxRaw, nil, TrustPolicy{Keys: keys})
	if err != nil {
		t.Fatalf("unsigned OriginLocal sandbox must still pass without approval: %v", err)
	}
	if !vmLocalSB.LocalTrusted || !vmLocalSB.LocalDevMode || vmLocalSB.Execution != pluginapi.ExecutionSandbox ||
		vmLocalSB.TrustSource != TrustSourceSandboxDefault || vmLocalSB.DirectAuthorized {
		t.Fatalf("unexpected unsigned OriginLocal sandbox result: %+v", vmLocalSB)
	}

	// 6. 无签名 OriginLocal / OriginEnvPath 直跑：未审批前均挂起（local_approval_required），且保留 partial 元数据供审阅。
	for _, origin := range []PluginOrigin{OriginLocal, OriginEnvPath} {
		partial, err := VerifyForOrigin(origin, directDir, directRaw, nil, policy)
		assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonRequired)
		if !IsLocalTrustPendingErr(err) || partial.Execution != pluginapi.ExecutionDirect || partial.DirectAuthorized ||
			partial.TrustSource != "" || partial.ManifestSHA256 != directManSHA ||
			partial.ArtifactSHA256 != directArtSHA || partial.UIAssetsDigest != directUIDigest {
			t.Fatalf("unexpected pending partial for %s: partial=%+v err=%v", origin, partial, err)
		}
	}

	// 7. 仅有沙箱授权（AllowDirect=false，含 DevMode=true）绝不能放行无签名直跑。
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "com.plumeai.engine",
		OriginDir:      directDir,
		ManifestSHA256: directManSHA,
		ArtifactSHA256: directArtSHA,
		UIAssetsDigest: directUIDigest,
		DevMode:        true,
		AllowDirect:    false,
	}); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []PluginOrigin{OriginLocal, OriginEnvPath} {
		_, err := VerifyForOrigin(origin, directDir, directRaw, nil, policy)
		assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonRequired)
	}

	// 8. 显式批准完整指纹直跑（AllowDirect=true, DevMode=false）后，无签名 OriginLocal / OriginEnvPath 均放行。
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "com.plumeai.engine",
		OriginDir:      directDir,
		ManifestSHA256: directManSHA,
		ArtifactSHA256: directArtSHA,
		UIAssetsDigest: directUIDigest,
		AllowDirect:    true,
	}); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []PluginOrigin{OriginLocal, OriginEnvPath} {
		vm, err := VerifyForOrigin(origin, directDir, directRaw, nil, policy)
		if err != nil {
			t.Fatalf("approved local direct (%s) failed: %v", origin, err)
		}
		if !vm.LocalTrusted || vm.LocalDevMode || vm.Execution != pluginapi.ExecutionDirect ||
			vm.TrustSource != TrustSourceLocalFingerprint || !vm.DirectAuthorized {
			t.Fatalf("unexpected approved local direct result (%s): %+v", origin, vm)
		}
	}

	// 9. 即便本地指纹已批准，带外部非官方签名的直跑包仍必须拒绝（绝不回退至本地审批）。
	_, err = VerifyForOrigin(OriginLocal, directDir, directRaw, extDirectSig, policy)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, directExecutionUntrustedMsg)

	// 10. 本地直跑包重建导致摘要变化 → 立即失效挂起 local_digest_changed。
	directRawV2, _, _ := writeNodePluginDirWithExecution(
		t, directDir, "com.plumeai.engine", "1.0.1", pluginapi.ExecutionDirect, []byte("export default 99;\n"), uiFiles,
	)
	for _, origin := range []PluginOrigin{OriginLocal, OriginEnvPath} {
		_, err := VerifyForOrigin(origin, directDir, directRawV2, nil, policy)
		assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonDigestChanged)
	}

	// 11. 撤销本地信任 → 回到 local_approval_required。
	if err := store.Revoke("com.plumeai.engine"); err != nil {
		t.Fatal(err)
	}
	_, err = VerifyForOrigin(OriginLocal, directDir, directRawV2, nil, policy)
	assertPluginErr(t, err, pluginapi.CodeUntrusted, LocalTrustReasonRequired)
}

func TestDiscoverPluginRootsDirectExecutionAndPolicyRecheck(t *testing.T) {
	officialPub, officialPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thirdPub, thirdPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	revokedPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	marketRoot := filepath.Join(base, "market")
	localRoot := filepath.Join(base, "local")

	// 市场官方直跑包
	offDir := filepath.Join(marketRoot, "com.plumeai.offdirect")
	offRaw, _, _ := writeNodePluginDirWithExecution(t, offDir, "com.plumeai.offdirect", "1.0.0", pluginapi.ExecutionDirect, []byte("export default 1;\n"), nil)
	offSig, err := SignManifest(offRaw, "k-official", officialPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(offDir, "manifest.sig"), offSig, 0o600); err != nil {
		t.Fatal(err)
	}

	// 市场第三方签名直跑包（必被拒）
	thirdDir := filepath.Join(marketRoot, "com.third.direct")
	thirdRaw, _, _ := writeNodePluginDirWithExecution(t, thirdDir, "com.third.direct", "1.0.0", pluginapi.ExecutionDirect, []byte("export default 2;\n"), nil)
	thirdSig, err := SignManifest(thirdRaw, "k-third", thirdPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(thirdDir, "manifest.sig"), thirdSig, 0o600); err != nil {
		t.Fatal(err)
	}

	// 本地无签名直跑包
	locDirectDir := filepath.Join(localRoot, "vendor.localdirect")
	locDirectRaw, locDirectArt, locDirectUI := writeNodePluginDirWithExecution(t, locDirectDir, "vendor.localdirect", "1.0.0", pluginapi.ExecutionDirect, []byte("export default 3;\n"), nil)
	locDirectMan := sha256HexBytes(locDirectRaw)

	// 本地无签名沙箱包
	locSandboxDir := filepath.Join(localRoot, "vendor.localsandbox")
	writeNodePluginDirWithExecution(t, locSandboxDir, "vendor.localsandbox", "1.0.0", "", []byte("export default 4;\n"), nil)

	store, err := OpenLocalTrustStore(filepath.Join(base, "trusted-local.json"))
	if err != nil {
		t.Fatal(err)
	}
	policy := TrustPolicy{
		LocalTrust: store,
		Keys: []TrustedKey{
			{
				KeyID:                "k-official",
				PublicKey:            officialPub,
				AllowedPrefixes:      []string{"com.plumeai", "plume"},
				AllowReservedPlume:   true,
				AllowDirectExecution: true,
			},
			{
				KeyID:                "k-official-no-reserved",
				PublicKey:            officialPub,
				AllowedPrefixes:      []string{"plume"},
				AllowReservedPlume:   false,
				AllowDirectExecution: true,
			},
			{
				KeyID:                "k-third",
				PublicKey:            thirdPub,
				AllowedPrefixes:      []string{"com.third"},
				AllowDirectExecution: false,
			},
			{
				KeyID:                "k-revoked-direct",
				PublicKey:            revokedPub,
				AllowedPrefixes:      []string{"com.plumeai"},
				Revoked:              true,
				AllowDirectExecution: true,
			},
		},
	}
	roots := []PluginRoot{
		{Origin: OriginLocal, Dir: localRoot},
		{Origin: OriginMarket, Dir: marketRoot},
	}

	// 首轮发现：官方直跑与本地沙箱放行；第三方直跑硬拒；本地直跑挂起待审并保留 Execution=direct。
	got, err := DiscoverPluginRoots(roots, NewVerifier(), policy, pluginapi.HostAPIRange, CurrentPlatform())
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}
	if p := byID["com.plumeai.offdirect"]; p == nil || p.Disabled() || p.Execution != pluginapi.ExecutionDirect ||
		p.TrustSource != TrustSourceOfficialKey || !p.DirectAuthorized {
		t.Fatalf("unexpected official direct candidate: %+v", p)
	}
	if p := byID["com.third.direct"]; p == nil || !p.Disabled() || p.DisabledCode != pluginapi.CodeUntrusted ||
		p.LocalTrustPending || p.DirectAuthorized {
		t.Fatalf("expected third-party direct rejected hard, got: %+v", p)
	}
	if p := byID["vendor.localsandbox"]; p == nil || p.Disabled() || p.Execution != pluginapi.ExecutionSandbox ||
		p.TrustSource != TrustSourceSandboxDefault || p.DirectAuthorized {
		t.Fatalf("unexpected local sandbox candidate: %+v", p)
	}
	if p := byID["vendor.localdirect"]; p == nil || !p.Disabled() || !p.LocalTrustPending ||
		p.DisabledCode != pluginapi.CodeUntrusted || p.Execution != pluginapi.ExecutionDirect ||
		p.TrustSource != "" || p.DirectAuthorized || p.ManifestSHA256 != locDirectMan || p.ArtifactSHA256 != locDirectArt {
		t.Fatalf("expected local direct pending with preserved metadata, got: %+v", p)
	}

	// 批准本地直跑指纹后重新发现：启用并置 TrustSourceLocalFingerprint + DirectAuthorized=true。
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "vendor.localdirect",
		OriginDir:      locDirectDir,
		ManifestSHA256: locDirectMan,
		ArtifactSHA256: locDirectArt,
		UIAssetsDigest: locDirectUI,
		AllowDirect:    true,
	}); err != nil {
		t.Fatal(err)
	}
	got2, err := DiscoverPluginRoots(roots, NewVerifier(), policy, pluginapi.HostAPIRange, CurrentPlatform())
	if err != nil {
		t.Fatalf("DiscoverPluginRoots after approve failed: %v", err)
	}
	for _, p := range got2 {
		if p.ID == "vendor.localdirect" {
			if p.Disabled() || p.LocalTrustPending || p.Execution != pluginapi.ExecutionDirect ||
				p.TrustSource != TrustSourceLocalFingerprint || !p.DirectAuthorized {
				t.Fatalf("expected approved local direct enabled, got: %+v", p)
			}
		}
	}

	// 已暂存映像策略复核：IsPolicyTrustingDirectManifest 必须核验 AllowDirectExecution、未吊销、非未签与 plume.* 保留权。
	if !IsPolicyTrustingDirectManifest(policy, "k-official", "com.plumeai.offdirect", false) {
		t.Fatal("expected active official key trusted for direct execution")
	}
	if !IsPolicyTrustingDirectManifest(policy, "k-official", "plume.usage", false) {
		t.Fatal("expected active official key with AllowReservedPlume trusted for plume.* direct execution")
	}
	if IsPolicyTrustingDirectManifest(policy, "k-official-no-reserved", "plume.usage", false) {
		t.Fatal("expected key without AllowReservedPlume rejected for plume.* direct execution")
	}
	if IsPolicyTrustingDirectManifest(policy, "k-third", "com.third.direct", false) {
		t.Fatal("expected third-party key without AllowDirectExecution rejected")
	}
	if !IsPolicyTrustingManifest(policy, "k-third", "com.third.direct", false) {
		t.Fatal("expected third-party key still valid for sandbox execution")
	}
	if IsPolicyTrustingDirectManifest(policy, "k-revoked-direct", "com.plumeai.offdirect", false) {
		t.Fatal("expected revoked direct key rejected")
	}
	devPolicy := policy
	devPolicy.AllowUnsignedDev = true
	t.Setenv(DevAllowUnsignedEnv, "1")
	if IsPolicyTrustingDirectManifest(devPolicy, "", "com.plumeai.offdirect", true) {
		t.Fatal("expected unsigned direct manifest always rejected even under devPolicy")
	}
}
