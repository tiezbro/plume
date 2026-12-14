package trust

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func writeSignedPluginFixture(t *testing.T, pluginDir, id, version, displayName string, priv ed25519.PrivateKey) {
	t.Helper()
	target := CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("stub-" + id + "-" + version)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(pluginDir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         version,
		DisplayName:     displayName,
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{
			target: {
				Path:   artPath,
				SHA256: hex.EncodeToString(sum[:]),
			},
		},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		sig, err := SignManifest(raw, "k-test", priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pluginDir, "manifest.sig"), sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiscoverPluginRootsPriorityShadowsAndDirectEnvDir(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	directEnvDir := filepath.Join(base, "my-direct-workspace")
	envParentDir := filepath.Join(base, "env-parent")
	localDir := filepath.Join(base, "local-plugins")
	marketDir := filepath.Join(base, "plugins")

	// 直接指向单个插件项目目录（目录名与 manifest.id 不同），仍须按 env 最高优先级生效并遮蔽 local/market。
	writeSignedPluginFixture(t, directEnvDir, "vendor.direct", "3.0.0", "Direct Env", priv)
	writeSignedPluginFixture(t, filepath.Join(localDir, "vendor.direct"), "vendor.direct", "2.0.0", "Direct Local", priv)
	writeSignedPluginFixture(t, filepath.Join(marketDir, "vendor.direct"), "vendor.direct", "1.0.0", "Direct Market", priv)

	// env 父目录 > local > market 三层同名冲突。
	writeSignedPluginFixture(t, filepath.Join(envParentDir, "vendor.shared"), "vendor.shared", "3.0.0", "Shared Env", priv)
	writeSignedPluginFixture(t, filepath.Join(localDir, "vendor.shared"), "vendor.shared", "2.0.0", "Shared Local", priv)
	writeSignedPluginFixture(t, filepath.Join(marketDir, "vendor.shared"), "vendor.shared", "1.0.0", "Shared Market", priv)

	// local > market 两层冲突与仅 market 插件。
	writeSignedPluginFixture(t, filepath.Join(localDir, "vendor.local"), "vendor.local", "2.0.0", "Local Winner", priv)
	writeSignedPluginFixture(t, filepath.Join(marketDir, "vendor.local"), "vendor.local", "1.0.0", "Market Shadowed", priv)
	writeSignedPluginFixture(t, filepath.Join(marketDir, "vendor.market"), "vendor.market", "1.0.0", "Market Only", priv)

	// 点开头隐藏目录、.stage-* 与 .bak-* 临时目录必须跳过。
	writeSignedPluginFixture(t, filepath.Join(envParentDir, ".hidden-plugin"), "vendor.hidden", "9.9.9", "Hidden", priv)
	writeSignedPluginFixture(t, filepath.Join(localDir, ".stage-vendor.shared"), "vendor.shared", "9.9.9", "Stage", priv)
	writeSignedPluginFixture(t, filepath.Join(localDir, ".vendor.shared.bak-12345"), "vendor.shared", "9.9.9", "Backup", priv)

	policy := TrustPolicy{
		Keys: []TrustedKey{{
			KeyID:           "k-test",
			PublicKey:       pub,
			AllowedPrefixes: []string{"vendor."},
		}},
	}
	roots := []PluginRoot{
		{Origin: OriginEnvPath, Dir: directEnvDir},
		{Origin: OriginEnvPath, Dir: envParentDir},
		{Origin: OriginLocal, Dir: localDir},
		{Origin: OriginMarket, Dir: marketDir},
		// 重复目录与不存在目录均应安全忽略，不产生自遮蔽。
		{Origin: OriginMarket, Dir: marketDir},
		{Origin: OriginLocal, Dir: filepath.Join(base, "does-not-exist")},
	}

	got, err := DiscoverPluginRoots(roots, NewVerifier(), policy, pluginapi.V2_0Range, CurrentPlatform())
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 unique discovered plugins, got %d", len(got))
	}

	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}

	direct := byID["vendor.direct"]
	if direct == nil || direct.Disabled() || direct.Origin != OriginEnvPath || direct.Manifest.Version != "3.0.0" || direct.DirPath != directEnvDir {
		t.Fatalf("unexpected direct env plugin: %+v", direct)
	}
	wantDirectShadows := []string{
		"local:" + filepath.Join(localDir, "vendor.direct"),
		"market:" + filepath.Join(marketDir, "vendor.direct"),
	}
	if !slices.Equal(direct.Shadows, wantDirectShadows) {
		t.Fatalf("vendor.direct shadows mismatch: got=%v want=%v", direct.Shadows, wantDirectShadows)
	}

	shared := byID["vendor.shared"]
	if shared == nil || shared.Disabled() || shared.Origin != OriginEnvPath || shared.Manifest.Version != "3.0.0" || shared.DirPath != filepath.Join(envParentDir, "vendor.shared") {
		t.Fatalf("unexpected shared env plugin: %+v", shared)
	}
	wantSharedShadows := []string{
		"local:" + filepath.Join(localDir, "vendor.shared"),
		"market:" + filepath.Join(marketDir, "vendor.shared"),
	}
	if !slices.Equal(shared.Shadows, wantSharedShadows) {
		t.Fatalf("vendor.shared shadows mismatch: got=%v want=%v", shared.Shadows, wantSharedShadows)
	}

	localOnly := byID["vendor.local"]
	if localOnly == nil || localOnly.Disabled() || localOnly.Origin != OriginLocal || localOnly.Manifest.Version != "2.0.0" {
		t.Fatalf("unexpected local plugin: %+v", localOnly)
	}
	wantLocalShadows := []string{"market:" + filepath.Join(marketDir, "vendor.local")}
	if !slices.Equal(localOnly.Shadows, wantLocalShadows) {
		t.Fatalf("vendor.local shadows mismatch: got=%v want=%v", localOnly.Shadows, wantLocalShadows)
	}

	marketOnly := byID["vendor.market"]
	if marketOnly == nil || marketOnly.Disabled() || marketOnly.Origin != OriginMarket || marketOnly.Manifest.Version != "1.0.0" || len(marketOnly.Shadows) != 0 {
		t.Fatalf("unexpected market plugin: %+v", marketOnly)
	}
}

func TestDiscoverPluginRootsLocalTrustAndNodeRuntime(t *testing.T) {
	base := t.TempDir()
	localRoot := filepath.Join(base, "local-plugins")
	localDir := filepath.Join(localRoot, "vendor.localdirect")
	localRaw, localArtSHA, localUIDigest := writeNodePluginDir(t, localDir, "vendor.localdirect", "1.0.0",
		[]byte("export default { direct: true };\n"),
		map[string][]byte{"ui/index.html": []byte("<div>direct</div>")},
	)
	localManSHA := sha256HexBytes(localRaw)

	envRoot := filepath.Join(base, "env-plugins")
	pluginDir := filepath.Join(envRoot, "vendor.nodeui")

	rawManifest, artSHA, uiDigest := writeNodePluginDir(t, pluginDir, "vendor.nodeui", "1.2.0",
		[]byte("export default {};\n"),
		map[string][]byte{"ui/index.html": []byte("<div>ok</div>")},
	)
	manifestSHA := sha256HexBytes(rawManifest)

	store, err := OpenLocalTrustStore(filepath.Join(base, "trusted-local.json"))
	if err != nil {
		t.Fatal(err)
	}
	policy := TrustPolicy{LocalTrust: store}

	// 0) OriginLocal 无需信任表记录，完整性校验通过后直接启用。
	gotLocal, err := DiscoverPluginRoots([]PluginRoot{{Origin: OriginLocal, Dir: localRoot}}, NewVerifier(), policy, pluginapi.V2_0Range, CurrentPlatform())
	if err != nil || len(gotLocal) != 1 {
		t.Fatalf("DiscoverPluginRoots(OriginLocal) failed: len=%d err=%v", len(gotLocal), err)
	}
	lp := gotLocal[0]
	if lp.Disabled() || !lp.LocalTrusted || !lp.LocalDevMode || lp.LocalTrustPending ||
		lp.ArtifactSHA256 != localArtSHA || lp.UIAssetsDigest != localUIDigest ||
		lp.Generation != localManSHA+":"+localArtSHA+":"+localUIDigest {
		t.Fatalf("expected OriginLocal plugin enabled directly, got %+v", lp)
	}

	roots := []PluginRoot{{Origin: OriginEnvPath, Dir: envRoot}}

	// 1) OriginEnvPath 未审批前：处于 LocalTrustPending，保留解析后的清单与摘要以供权限审阅界面展示。
	got, err := DiscoverPluginRoots(roots, NewVerifier(), policy, pluginapi.V2_0Range, CurrentPlatform())
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(got))
	}
	p := got[0]
	if !p.Disabled() || p.DisabledCode != pluginapi.CodeUntrusted || !p.LocalTrustPending ||
		!strings.Contains(p.DisabledReason, LocalTrustReasonRequired) {
		t.Fatalf("expected pending local approval, got %+v", p)
	}
	if p.Manifest.ID != "vendor.nodeui" || p.ArtifactSHA256 != artSHA || p.UIAssetsDigest != uiDigest {
		t.Fatalf("expected metadata preserved for approval prompt, got %+v", p)
	}

	// 2) 审批通过后重新发现：启用，LocalTrusted=true，含 Node 产物与 UI 摘要。
	if err := store.Approve(LocalTrustRecord{
		PluginID:       "vendor.nodeui",
		OriginDir:      pluginDir,
		ManifestSHA256: manifestSHA,
		ArtifactSHA256: artSHA,
		UIAssetsDigest: uiDigest,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = DiscoverPluginRoots(roots, NewVerifier(), policy, pluginapi.V2_0Range, CurrentPlatform())
	if err != nil {
		t.Fatalf("DiscoverPluginRoots after approve failed: %v", err)
	}
	p = got[0]
	if p.Disabled() || !p.LocalTrusted || p.LocalTrustPending || p.Artifact.Path != "dist/index.mjs" || p.UIAssetsDigest != uiDigest {
		t.Fatalf("expected enabled local node plugin, got %+v", p)
	}
	if wantGen := manifestSHA + ":" + artSHA + ":" + uiDigest; p.Generation != wantGen {
		t.Fatalf("generation mismatch: got=%q want=%q", p.Generation, wantGen)
	}
}

func TestDiscoverPluginRootsRejectsSymlinkRoot(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real-plugins")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "symlink-plugins")
	if err := os.Symlink(realDir, linkDir); err != nil {
		if runtime.GOOS == "windows" {
			return
		}
		t.Fatalf("create symlink failed: %v", err)
	}

	_, err := DiscoverPluginRoots(
		[]PluginRoot{{Origin: OriginLocal, Dir: linkDir}},
		NewVerifier(),
		TrustPolicy{},
		pluginapi.V2_0Range,
		CurrentPlatform(),
	)
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
		t.Fatalf("expected CodeUntrusted for symlink root, got %v", err)
	}
}

func TestDiscoverPluginRootsSkipsBuiltinDataDirsInMarketRoot(t *testing.T) {
	base := t.TempDir()
	marketDir := filepath.Join(base, "plugins")
	localDir := filepath.Join(base, "local-plugins")

	// 1. <DataDir>/plugins 下无 manifest.json 的 plume.* 内置插件数据目录应直接跳过。
	for _, rel := range []string{
		filepath.Join("plume.subagents", "subagents.json"),
		filepath.Join("plume.side-chat", "bindings.json"),
		filepath.Join("plume.scheduled", "tasks.json"),
	} {
		full := filepath.Join(marketDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 2. 配对正例：带 manifest.json 的保留命名空间伪造包、普通第三方无清单坏目录、以及 local-plugins 下的 plume.* 仍须检出报错。
	for _, spec := range []struct {
		path string
		body string
	}{
		{filepath.Join(marketDir, "plume.forged", "manifest.json"), `{"manifestVersion":2,"id":"plume.forged"}`},
		{filepath.Join(marketDir, "vendor.broken", "readme.txt"), `missing manifest`},
		{filepath.Join(localDir, "plume.local-bad", "data.json"), `{}`},
	} {
		if err := os.MkdirAll(filepath.Dir(spec.path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(spec.path, []byte(spec.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := DiscoverPluginRoots(
		[]PluginRoot{
			{Origin: OriginLocal, Dir: localDir},
			{Origin: OriginMarket, Dir: marketDir},
		},
		NewVerifier(),
		TrustPolicy{},
		pluginapi.V2_0Range,
		CurrentPlatform(),
	)
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}

	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, cand := range got {
		byID[cand.ID] = cand
	}
	for _, skipped := range []string{"plume.subagents", "plume.side-chat", "plume.scheduled"} {
		if cand, exists := byID[skipped]; exists {
			t.Fatalf("expected builtin data dir %q in market root to be skipped, got %+v", skipped, cand)
		}
	}
	for _, wantErrID := range []string{"plume.forged", "vendor.broken", "plume.local-bad"} {
		cand := byID[wantErrID]
		if cand == nil || !cand.Disabled() {
			t.Fatalf("expected %q to be reported as disabled diagnostic entry, got %+v", wantErrID, cand)
		}
	}
}

func TestDiscoverPluginRootsReservedPlumeNamespace(t *testing.T) {
	officialPub, officialPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thirdPub, thirdPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	envRoot := filepath.Join(base, "env")
	localRoot := filepath.Join(base, "local")
	marketRoot := filepath.Join(base, "market")

	writeSignedWithKey := func(dir, id, version, keyID string, priv ed25519.PrivateKey) {
		t.Helper()
		writeSignedPluginFixture(t, dir, id, version, "Fixture "+id, nil)
		raw, rerr := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		sig, serr := SignManifest(raw, keyID, priv)
		if serr != nil {
			t.Fatal(serr)
		}
		if werr := os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600); werr != nil {
			t.Fatal(werr)
		}
	}

	// 1. OriginMarket + 官方授权签名 → 放行并透传 ReservedPlumeAuthorized=true。
	writeSignedWithKey(filepath.Join(marketRoot, "plume.official"), "plume.official", "2.0.0", "k-official", officialPriv)
	// 2. OriginMarket + 第三方有效签名（无 AllowReservedPlume）→ CodeInvalidManifest。
	writeSignedWithKey(filepath.Join(marketRoot, "plume.third"), "plume.third", "2.0.0", "k-third", thirdPriv)
	// 3. OriginMarket + 官方签名但目录名不匹配 → CodeInvalidManifest 且保持目录名。
	writeSignedWithKey(filepath.Join(marketRoot, "plume.wrongdir"), "plume.official", "2.0.0", "k-official", officialPriv)
	// 4. OriginLocal / OriginEnvPath 即便带官方有效签名 → 一律 CodeInvalidManifest。
	writeSignedWithKey(filepath.Join(localRoot, "plume.local-official"), "plume.local-official", "2.0.0", "k-official", officialPriv)
	writeSignedWithKey(filepath.Join(envRoot, "plume.env-official"), "plume.env-official", "2.0.0", "k-official", officialPriv)

	policy := TrustPolicy{
		Keys: []TrustedKey{
			{
				KeyID:              "k-official",
				PublicKey:          officialPub,
				AllowedPrefixes:    []string{"plume"},
				AllowReservedPlume: true,
			},
			{
				KeyID:              "k-third",
				PublicKey:          thirdPub,
				AllowedPrefixes:    []string{"plume"},
				AllowReservedPlume: false,
			},
		},
	}

	got, err := DiscoverPluginRoots(
		[]PluginRoot{
			{Origin: OriginEnvPath, Dir: envRoot},
			{Origin: OriginLocal, Dir: localRoot},
			{Origin: OriginMarket, Dir: marketRoot},
		},
		NewVerifier(),
		policy,
		pluginapi.V2_0Range,
		CurrentPlatform(),
	)
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}

	okCand := byID["plume.official"]
	if okCand == nil || okCand.Disabled() || okCand.Origin != OriginMarket || !okCand.ReservedPlumeAuthorized {
		t.Fatalf("expected official market plume.official enabled with ReservedPlumeAuthorized=true, got %+v", okCand)
	}
	for _, rejected := range []string{"plume.third", "plume.wrongdir", "plume.local-official", "plume.env-official"} {
		cand := byID[rejected]
		if cand == nil || !cand.Disabled() || cand.DisabledCode != pluginapi.CodeInvalidManifest || cand.ReservedPlumeAuthorized {
			t.Fatalf("expected %q disabled with CodeInvalidManifest and ReservedPlumeAuthorized=false, got %+v", rejected, cand)
		}
	}
}

func TestDiscoverPluginRootsRejectsExternalEmptyEntryAndRetiredFields(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	localRoot := filepath.Join(base, "local")
	marketRoot := filepath.Join(base, "market")
	jsBytes := []byte("export default {};\n")
	jsSum := sha256.Sum256(jsBytes)
	jsSHA := hex.EncodeToString(jsSum[:])

	writeNodePkg := func(dir string, rawManifest string, sign bool) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "dist"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(rawManifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if sign {
			sig, serr := SignManifest([]byte(rawManifest), "k-official", priv)
			if serr != nil {
				t.Fatal(serr)
			}
			if werr := os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600); werr != nil {
				t.Fatal(werr)
			}
		}
	}

	writeNodePkg(
		filepath.Join(localRoot, "com.acme.noentry"),
		`{"manifestVersion":2,"id":"com.acme.noentry","version":"1.0.0","displayName":"NoEntry","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"`+jsSHA+`"}},"uiSlots":[{"kind":"page","id":"ops","title":"Ops"}]}`,
		false,
	)
	writeNodePkg(
		filepath.Join(localRoot, "com.acme.legacy"),
		`{"manifestVersion":2,"id":"com.acme.legacy","version":"1.0.0","displayName":"Legacy","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"`+jsSHA+`"}},"uiSlots":[{"kind":"panel","id":"p1","presentation":"host_native","nativeView":"diff_workspace"}]}`,
		false,
	)
	writeNodePkg(
		filepath.Join(marketRoot, "plume.noentry"),
		`{"manifestVersion":2,"id":"plume.noentry","version":"2.0.0","displayName":"Plume NoEntry","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"`+jsSHA+`"}},"uiSlots":[{"kind":"settings","id":"prefs","title":"Prefs"}]}`,
		true,
	)

	policy := TrustPolicy{
		Keys: []TrustedKey{{
			KeyID:              "k-official",
			PublicKey:          pub,
			AllowedPrefixes:    []string{"plume"},
			AllowReservedPlume: true,
		}},
	}
	got, err := DiscoverPluginRoots(
		[]PluginRoot{
			{Origin: OriginLocal, Dir: localRoot},
			{Origin: OriginMarket, Dir: marketRoot},
		},
		NewVerifier(),
		policy,
		pluginapi.V2_2Range,
		CurrentPlatform(),
	)
	if err != nil {
		t.Fatalf("DiscoverPluginRoots failed: %v", err)
	}
	byID := make(map[string]*DiscoveredPlugin, len(got))
	for _, p := range got {
		byID[p.ID] = p
	}
	for _, id := range []string{"com.acme.noentry", "com.acme.legacy", "plume.noentry"} {
		cand := byID[id]
		if cand == nil || !cand.Disabled() || cand.DisabledCode != pluginapi.CodeInvalidManifest {
			t.Fatalf("expected %q disabled with CodeInvalidManifest, got %+v", id, cand)
		}
	}
}
