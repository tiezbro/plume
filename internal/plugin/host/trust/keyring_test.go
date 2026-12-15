package trust

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func withInjectedReleaseKeys(t *testing.T, raw string) {
	t.Helper()
	prev := releaseKeysJSON
	releaseKeysJSON = raw
	t.Cleanup(func() {
		releaseKeysJSON = prev
	})
}

func withBuiltinReleaseEntries(t *testing.T, entries []KeyringEntry) {
	t.Helper()
	prev := releaseKeyringEntries
	releaseKeyringEntries = append([]KeyringEntry(nil), entries...)
	t.Cleanup(func() {
		releaseKeyringEntries = prev
	})
}

func withBuiltinRevocations(t *testing.T, ids []string, pubs [][]byte) {
	t.Helper()
	prevIDs := builtinRevokedKeyIDs
	prevPubs := builtinRevokedPubKeys
	nextIDs := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		nextIDs[id] = struct{}{}
	}
	builtinRevokedKeyIDs = nextIDs
	builtinRevokedPubKeys = append([][]byte(nil), pubs...)
	t.Cleanup(func() {
		builtinRevokedKeyIDs = prevIDs
		builtinRevokedPubKeys = prevPubs
	})
}

func TestReleasePolicyRejectsTestVectorKeysAndProtectsRevocations(t *testing.T) {
	pol := ReleasePolicy()
	if pol.AllowUnsignedDev {
		t.Fatal("正式发行策略默认绝不可开启 AllowUnsignedDev")
	}
	for _, k := range pol.Keys {
		if IsKnownInsecureTestKey(k.PublicKey) {
			t.Fatalf("安全违规：正式发行 keyring 禁止包含公开测试向量公钥 %s", k.KeyID)
		}
	}

	// 核查仓库 mygo.json 同样禁止包含已知公开测试向量公钥（P0-1 回归门禁）。
	mygoRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "mygo.json"))
	if err != nil {
		t.Fatalf("读取根目录 mygo.json 失败：%v", err)
	}
	if strings.Contains(string(mygoRaw), "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=") {
		t.Fatal("安全违规：mygo.json 严禁硬编码 RFC 8032 公开测试向量公钥")
	}

	// 验证 ParseKeyringJSON 拒绝 RFC 8032 测试公钥。
	rfcJSON, _ := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:           "rfc-test",
			PublicKeyBase64: "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=",
			AllowedPrefixes: []string{"com.plume."},
		}},
	})
	if _, err := ParseKeyringJSON(rfcJSON); err == nil {
		t.Fatal("ParseKeyringJSON 必须拒绝已知公开测试向量公钥")
	}

	// 验证 MergeKeyring：
	// 1) 不可复活已吊销 KeyID；
	// 2) 不可换用新 KeyID 复活已吊销公钥字节；
	// 3) 不可覆盖内置活跃 KeyID 的公钥或扩大授权前缀。
	pubRevoked, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubActive, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubEvil, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubPartner, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	base := []TrustedKey{
		{
			KeyID:           "revoked-old",
			PublicKey:       pubRevoked,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         true,
		},
		{
			KeyID:           "active-official",
			PublicKey:       pubActive,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
	}
	extraJSON, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{
			{
				KeyID:           "revoked-old",
				PublicKeyBase64: base64.StdEncoding.EncodeToString(pubRevoked),
				AllowedPrefixes: []string{"com.plume."},
				Revoked:         false,
			},
			{
				KeyID:           "renamed-revoked-bypass",
				PublicKeyBase64: base64.StdEncoding.EncodeToString(pubRevoked),
				AllowedPrefixes: []string{"com.plume."},
				Revoked:         false,
			},
			{
				KeyID:           "active-official",
				PublicKeyBase64: base64.StdEncoding.EncodeToString(pubEvil),
				AllowedPrefixes: []string{"com."},
				Revoked:         false,
			},
			{
				KeyID:           "partner-new",
				PublicKeyBase64: base64.StdEncoding.EncodeToString(pubPartner),
				AllowedPrefixes: []string{"com.partner."},
				Revoked:         false,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	extra, err := ParseKeyringJSON(extraJSON)
	if err != nil {
		t.Fatalf("ParseKeyringJSON 失败：%v", err)
	}
	merged := MergeKeyring(base, extra)
	if len(merged) != 3 {
		t.Fatalf("合并后期望 3 条（2 内置 + 1 合法新增，换名吊销公钥必被拦截），got=%d", len(merged))
	}
	if !merged[0].Revoked {
		t.Fatal("安全违规：外部 keyring 配置复活了内置已吊销密钥")
	}
	if !bytes.Equal(merged[1].PublicKey, pubActive) || len(merged[1].AllowedPrefixes) != 1 || merged[1].AllowedPrefixes[0] != "com.plume." {
		t.Fatalf("安全违规：外部 keyring 篡改了内置活跃 KeyID 的公钥或权限范围：%+v", merged[1])
	}
	if merged[2].KeyID != "partner-new" || merged[2].Revoked {
		t.Fatalf("新增伙伴公钥未正确合并：%+v", merged[2])
	}
}

func TestReleasePolicyIncludesBuiltinOfficialMarketKey(t *testing.T) {
	withInjectedReleaseKeys(t, "")
	pol := ReleasePolicy()
	if pol.AllowUnsignedDev {
		t.Fatal("默认正式策略绝不可开启 AllowUnsignedDev")
	}
	if len(pol.Keys) != 1 {
		t.Fatalf("期望内置 1 枚官方市场公钥，got=%+v", pol.Keys)
	}
	got := pol.Keys[0]
	if got.KeyID != "plume-official-v2" || got.Revoked || !got.AllowReservedPlume || !got.AllowDirectExecution {
		t.Fatalf("内置官方市场公钥元数据不符：%+v", got)
	}
	if base64.StdEncoding.EncodeToString(got.PublicKey) != "vfH9uw2as+YQH7GmZJGXyV7x8k3/iFO+0sJBfsdJS1w=" {
		t.Fatalf("内置官方市场公钥内容不符")
	}
	if !got.allowsPluginID("com.plumeai.acp") ||
		!got.allowsPluginID("com.plumeai.codex") ||
		!got.allowsPluginID("plume.usage") ||
		got.allowsPluginID("plumeevil.plugin") ||
		got.allowsPluginID("com.evil.plugin") {
		t.Fatalf("内置官方市场公钥授权前缀边界异常：%+v", got.AllowedPrefixes)
	}

	// 与 CI 注入相同 KeyID 时去重为 1 条。
	dupJSON, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:           "plume-official-v2",
			PublicKeyBase64: "vfH9uw2as+YQH7GmZJGXyV7x8k3/iFO+0sJBfsdJS1w=",
			AllowedPrefixes: []string{"com.plumeai"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(dupJSON))
	if dupPol := ReleasePolicy(); len(dupPol.Keys) != 1 || dupPol.Keys[0].KeyID != "plume-official-v2" {
		t.Fatalf("注入同 KeyID 公钥时应幂等去重，got=%+v", dupPol.Keys)
	}

	// CI 应急注入 Revoked=true 时必须可吊销内置公钥。
	revJSON, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:           "plume-official-v2",
			PublicKeyBase64: "vfH9uw2as+YQH7GmZJGXyV7x8k3/iFO+0sJBfsdJS1w=",
			AllowedPrefixes: []string{"com.plumeai"},
			Revoked:         true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(revJSON))
	if revPol := ReleasePolicy(); len(revPol.Keys) != 0 {
		t.Fatalf("CI 应急吊销内置公钥后必须返回空 Keyring，got=%+v", revPol.Keys)
	}
}

func TestReleasePolicyInjectedValidKeysAndDefaultFailClosed(t *testing.T) {
	// 无内置条目且无注入时默认返回空 Keyring（严格 fail-closed）。
	withBuiltinReleaseEntries(t, nil)
	withInjectedReleaseKeys(t, "")
	emptyPol := ReleasePolicy()
	if len(emptyPol.Keys) != 0 || emptyPol.AllowUnsignedDev {
		t.Fatalf("未注入发版公钥时必须返回空 Keyring 且关闭 AllowUnsignedDev：%+v", emptyPol)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal([]KeyringEntry{{
		KeyID:           "plume-release-2026",
		PublicKeyHex:    hex.EncodeToString(pub),
		AllowedPrefixes: []string{"com.plume."},
		Revoked:         false,
	}})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(payload))

	pol := ReleasePolicy()
	if pol.AllowUnsignedDev {
		t.Fatal("正式发版策略绝不可开启 AllowUnsignedDev")
	}
	if len(pol.Keys) != 1 || pol.Keys[0].KeyID != "plume-release-2026" || !bytes.Equal(pol.Keys[0].PublicKey, pub) {
		t.Fatalf("合法注入公钥解析结果不符：%+v", pol.Keys)
	}

	// 验证真实 Ed25519 验签闭环（合法前缀放行，越权前缀拒绝）。
	rawManifest := []byte(`{"manifestVersion":2,"id":"com.plume.demo","version":"1.0.0","displayName":"Demo","api":{"major":2,"minMinor":0,"maxMinor":0},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}}}`)
	sig, err := SignManifest(rawManifest, "plume-release-2026", priv)
	if err != nil {
		t.Fatalf("SignManifest 失败：%v", err)
	}
	verified, err := NewVerifier().Verify(rawManifest, sig, pol)
	if err != nil {
		t.Fatalf("合法发版密钥验签失败：%v", err)
	}
	if verified.KeyID != "plume-release-2026" || verified.Unsigned {
		t.Fatalf("验签结果身份不符：%+v", verified)
	}

	// 同时兼容 KeyringFile 对象形态注入。
	filePayload, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:           "plume-release-file",
			PublicKeyHex:    hex.EncodeToString(pub),
			AllowedPrefixes: []string{"com.plume."},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(filePayload))
	filePol := ReleasePolicy()
	if len(filePol.Keys) != 1 || filePol.Keys[0].KeyID != "plume-release-file" {
		t.Fatalf("KeyringFile 对象格式注入解析失败：%+v", filePol.Keys)
	}
}

func TestReleasePolicyBadJSONFailClosed(t *testing.T) {
	badInputs := []string{
		`{not-valid-json`,
		`"just-a-string"`,
		`{"version":2,"keys":[]}`,
		`[{"keyId":"","publicKeyHex":"` + strings.Repeat("11", 32) + `"}]`,
		`[{"keyId":"k1","publicKeyHex":"not-hex"}]`,
		`[{"keyId":"k1","publicKeyHex":"abcd"}]`,
		`[{"keyId":"k1"}]`,
	}
	for _, raw := range badInputs {
		withInjectedReleaseKeys(t, raw)
		pol := ReleasePolicy()
		if len(pol.Keys) != 0 {
			t.Fatalf("坏注入配置 %q 必须 fail-closed 返回空 Keyring，got=%+v", raw, pol.Keys)
		}
	}
}

func TestReleasePolicyHardRejectsForbiddenTestKeysAndRevokedEntries(t *testing.T) {
	withBuiltinReleaseEntries(t, nil)
	pubGood, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubRevoked, privRevoked, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 混入 RFC 8032 测试公钥、全零种子公钥、已吊销密钥、换名企图复活项，以及 1 个合法正式公钥。
	entries := []KeyringEntry{
		{
			KeyID:           "rfc8032-vec1",
			PublicKeyHex:    hex.EncodeToString(knownForbiddenTestPubKeys[0]),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "rfc8032-vec2",
			PublicKeyHex:    hex.EncodeToString(knownForbiddenTestPubKeys[1]),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "all-zero-seed",
			PublicKeyHex:    hex.EncodeToString(knownForbiddenTestPubKeys[3]),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "official-revoked",
			PublicKeyHex:    hex.EncodeToString(pubRevoked),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         true,
		},
		{
			KeyID:           "official-revoked-alias-bypass",
			PublicKeyHex:    hex.EncodeToString(pubRevoked),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "official-active",
			PublicKeyHex:    hex.EncodeToString(pubGood),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(raw))

	pol := ReleasePolicy()
	if len(pol.Keys) != 1 || pol.Keys[0].KeyID != "official-active" || !bytes.Equal(pol.Keys[0].PublicKey, pubGood) {
		t.Fatalf("加载期必须硬剔除全部测试公钥与已吊销密钥，仅保留 official-active，got=%+v", pol.Keys)
	}

	// 验证被吊销密钥签出的清单在 ReleasePolicy 下必被拒绝。
	rawManifest := []byte(`{"manifestVersion":2,"id":"com.plume.demo","version":"1.0.0","displayName":"Demo","api":{"major":2,"minMinor":0,"maxMinor":0},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("b", 64) + `"}}}`)
	revSig, err := SignManifest(rawManifest, "official-revoked", privRevoked)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewVerifier().Verify(rawManifest, revSig, pol); err == nil {
		t.Fatal("已吊销密钥绝不可通过 ReleasePolicy 验签")
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted {
			t.Fatalf("期望 CodeUntrusted，got=%v", err)
		}
	}

	// 验证外部配置不可复活注入吊销密钥（原 KeyID 与换新 KeyID 均须拦截）。
	merged := MergeKeyring(pol.Keys, []TrustedKey{
		{
			KeyID:           "official-revoked",
			PublicKey:       pubRevoked,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "external-revive-by-alias",
			PublicKey:       pubRevoked,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
	})
	if len(merged) != 1 || merged[0].KeyID != "official-active" {
		t.Fatalf("安全违规：外部配置复活了 releaseKeysJSON 中已吊销的密钥：%+v", merged)
	}
}

func TestBuiltinRevokedKeysCannotBeResurrectedByInjectionOrMerge(t *testing.T) {
	withBuiltinReleaseEntries(t, nil)
	pubBuiltinRev, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubClean, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	withBuiltinRevocations(t, []string{"builtin-revoked-id"}, [][]byte{pubBuiltinRev})

	raw, err := json.Marshal([]KeyringEntry{
		{
			KeyID:           "builtin-revoked-id",
			PublicKeyHex:    hex.EncodeToString(pubBuiltinRev),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "fresh-id-same-revoked-pub",
			PublicKeyHex:    hex.EncodeToString(pubBuiltinRev),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "clean-key",
			PublicKeyHex:    hex.EncodeToString(pubClean),
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(raw))

	pol := ReleasePolicy()
	if len(pol.Keys) != 1 || pol.Keys[0].KeyID != "clean-key" {
		t.Fatalf("内置吊销 KeyID/公钥不可通过注入复活：%+v", pol.Keys)
	}

	merged := MergeKeyring(pol.Keys, []TrustedKey{
		{
			KeyID:           "builtin-revoked-id",
			PublicKey:       pubClean,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
		{
			KeyID:           "another-alias",
			PublicKey:       pubBuiltinRev,
			AllowedPrefixes: []string{"com.plume."},
			Revoked:         false,
		},
	})
	if len(merged) != 1 || merged[0].KeyID != "clean-key" {
		t.Fatalf("内置吊销 KeyID/公钥不可通过 MergeKeyring 复活：%+v", merged)
	}
}

func TestAllowReservedPlumeKeyringIsolation(t *testing.T) {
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

	// 1. 编译期注入的官方密钥保留 AllowReservedPlume=true。
	injectedRaw, err := json.Marshal([]KeyringEntry{{
		KeyID:              "plume-official-v3",
		PublicKeyHex:       hex.EncodeToString(pubInjected),
		AllowedPrefixes:    []string{"com.plumeai", "plume"},
		AllowReservedPlume: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	withInjectedReleaseKeys(t, string(injectedRaw))
	pol := ReleasePolicy()
	var gotV2, gotV3 *TrustedKey
	for i := range pol.Keys {
		switch pol.Keys[i].KeyID {
		case "plume-official-v2":
			gotV2 = &pol.Keys[i]
		case "plume-official-v3":
			gotV3 = &pol.Keys[i]
		}
	}
	if gotV2 == nil || !gotV2.AllowReservedPlume || gotV3 == nil || !gotV3.AllowReservedPlume {
		t.Fatalf("内置与构建期注入官方密钥均须保留 AllowReservedPlume=true，got=%+v", pol.Keys)
	}

	// 2. 外部 ParseKeyringJSON 即使声明 allowReservedPlume=true 也恒强制清除为 false。
	extJSON, err := json.Marshal(KeyringFile{
		Version: 1,
		Keys: []KeyringEntry{{
			KeyID:              "ext-partner",
			PublicKeyHex:       hex.EncodeToString(pubExternal),
			AllowedPrefixes:    []string{"plume", "com.partner"},
			AllowReservedPlume: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	extKeys, err := ParseKeyringJSON(extJSON)
	if err != nil || len(extKeys) != 1 {
		t.Fatalf("ParseKeyringJSON failed: keys=%+v err=%v", extKeys, err)
	}
	if extKeys[0].AllowReservedPlume {
		t.Fatalf("安全违规：外部 ParseKeyringJSON 绝不可保留 AllowReservedPlume=true：%+v", extKeys[0])
	}

	// 3. MergeKeyring 保留 base 的 AllowReservedPlume，同时强制剥离 extra 的 AllowReservedPlume，且禁止通过 extra 提权已有 base 密钥。
	base := append(pol.Keys, TrustedKey{
		KeyID:              "base-normal",
		PublicKey:          pubBaseNormal,
		AllowedPrefixes:    []string{"plume"},
		AllowReservedPlume: false,
	})
	extra := []TrustedKey{
		{
			KeyID:              "base-normal",
			PublicKey:          pubBaseNormal,
			AllowedPrefixes:    []string{"plume"},
			AllowReservedPlume: true,
		},
		{
			KeyID:              "extra-direct-struct",
			PublicKey:          pubExternal,
			AllowedPrefixes:    []string{"plume"},
			AllowReservedPlume: true,
		},
		{
			KeyID:              "plume-official-v3",
			PublicKey:          pubInjected,
			AllowedPrefixes:    []string{"plume"},
			Revoked:            true,
			AllowReservedPlume: false,
		},
	}
	merged := MergeKeyring(base, extra)
	byID := make(map[string]TrustedKey, len(merged))
	for _, k := range merged {
		byID[k.KeyID] = k
	}
	if !byID["plume-official-v2"].AllowReservedPlume || byID["plume-official-v2"].Revoked {
		t.Fatalf("MergeKeyring 应保留 base 官方密钥的 AllowReservedPlume=true：%+v", byID["plume-official-v2"])
	}
	if !byID["plume-official-v3"].Revoked {
		t.Fatalf("MergeKeyring 应允许单向吊销 base 官方密钥：%+v", byID["plume-official-v3"])
	}
	if byID["base-normal"].AllowReservedPlume {
		t.Fatalf("安全违规：extra 绝不可为已有 base 密钥提权 AllowReservedPlume：%+v", byID["base-normal"])
	}
	if extMerged, ok := byID["extra-direct-struct"]; !ok || extMerged.AllowReservedPlume {
		t.Fatalf("安全违规：MergeKeyring 必须强制清除 extra 的 AllowReservedPlume=false：%+v", extMerged)
	}
}
