// portability_helper_test.go 提供跨波次复用的官方 Ed25519 签名 plume.* 市场包接替测试辅助，
// 直接复用同包既有的 buildOutOfRepoPortablePlugin、preparePortableExternalPlugin、newRealSandboxLauncher、
// e2eWaitUntil 与 e2eFindEntry，避免重复定义构建与目录准备逻辑。
package pluginruntime

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
)

// newOfficialPlumeTrustPolicy 生成测试用官方 Ed25519 密钥对与带 AllowReservedPlume=true 的验签策略。
func newOfficialPlumeTrustPolicy(t *testing.T, keyID string, prefixes []string) (pluginhost.TrustPolicy, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "generate official plume ed25519 key")
	if strings.TrimSpace(keyID) == "" {
		keyID = "plume-official-test"
	}
	if len(prefixes) == 0 {
		prefixes = []string{"plume.", "com.plumeai."}
	}
	policy := pluginhost.TrustPolicy{
		Keys: []pluginhost.TrustedKey{{
			KeyID:              keyID,
			PublicKey:          pub,
			AllowedPrefixes:    slices.Clone(prefixes),
			AllowReservedPlume: true,
		}},
	}
	return policy, priv
}

// addThirdPartyTrustKey 向验签策略追加不持有 AllowReservedPlume 的第三方测试 Ed25519 密钥并返回对应私钥。
func addThirdPartyTrustKey(t *testing.T, policy *pluginhost.TrustPolicy, keyID string, prefixes []string) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "generate third-party ed25519 key")
	if strings.TrimSpace(keyID) == "" {
		keyID = "third-party-test"
	}
	policy.Keys = append(policy.Keys, pluginhost.TrustedKey{
		KeyID:              keyID,
		PublicKey:          pub,
		AllowedPrefixes:    slices.Clone(prefixes),
		AllowReservedPlume: false,
	})
	return priv
}

// installOfficialSignedPlumePlugin 复用 preparePortableExternalPlugin 写入产物与可选 UI 资产，
// 在绕开外部非保留域名校验但保留其余全部 v2 清单校验的前提下写入原始 plume.* manifest.json，
// 并经 pluginhost.SignManifest 写入指定密钥的 Ed25519 manifest.sig。
func installOfficialSignedPlumePlugin(
	t *testing.T,
	pluginsDir string,
	manifest pluginapi.Manifest,
	binBytes []byte,
	binSHA string,
	uiFS fs.FS,
	keyID string,
	priv ed25519.PrivateKey,
) string {
	t.Helper()
	if strings.TrimSpace(manifest.ID) == "" {
		t.Fatal("installOfficialSignedPlumePlugin requires non-empty manifest.ID")
	}
	if strings.TrimSpace(keyID) == "" || len(priv) != ed25519.PrivateKeySize {
		t.Fatalf("installOfficialSignedPlumePlugin requires valid keyID and Ed25519 private key")
	}

	// 因为升级或对抗替换同一 pluginID 时需要清空旧版产物与残留资产，所以先清理目标子目录再写入新包。
	e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, manifest.ID)), "clean plugin dir "+manifest.ID)

	pluginDir, ready := preparePortableExternalPlugin(t, pluginsDir, manifest, binBytes, binSHA, uiFS, priv)
	if pluginapi.IsBuiltinNamespace(ready.ID) {
		aliasCheck := ready
		aliasCheck.ID = "b." + strings.TrimPrefix(ready.ID, "plume.")
		e2eMust(t, aliasCheck.Validate(), "manifest.Validate (reserved alias) "+ready.ID)
	} else {
		e2eMust(t, ready.Validate(), "manifest.Validate "+ready.ID)
	}

	rawManifest, err := json.Marshal(ready)
	e2eMust(t, err, "marshal official manifest "+ready.ID)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600)

	sigRaw, err := pluginhost.SignManifest(rawManifest, keyID, priv)
	e2eMust(t, err, "sign official manifest "+ready.ID)
	e2eWriteFile(t, filepath.Join(pluginDir, "manifest.sig"), sigRaw, 0o600)
	return pluginDir
}

func findCatalogSnapshotEntry(rt *Runtime, pluginID string) (ExternalPluginEntry, bool) {
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			return e, true
		}
	}
	return ExternalPluginEntry{}, false
}

// assertOfficialMarketSupersedesBuiltin 断言官方签名高版本市场包已接替内置契约插件，
// 并经真实 SandboxLauncher 启动为独立外部进程（RunningPID > 0），返回启动后的外部进程 PID。
func assertOfficialMarketSupersedesBuiltin(t *testing.T, rt *Runtime, pluginID, wantVersion string) int {
	t.Helper()
	entry, ok := e2eFindEntry(rt, pluginID)
	if !ok {
		t.Fatalf("expected %q in host catalog after official market supersede", pluginID)
	}
	if entry.Origin != pluginhost.OriginMarket ||
		entry.Version != wantVersion ||
		entry.Status != pluginhost.StatusEnabled ||
		!entry.ReservedPlumeAuthorized {
		t.Fatalf("expected %q superseded by official market %s (enabled, ReservedPlumeAuthorized=true), got %+v",
			pluginID, wantVersion, entry)
	}
	wantShadow := string(pluginhost.OriginBuiltin) + ":" + pluginID
	if !slices.Contains(entry.Shadows, wantShadow) {
		t.Fatalf("expected %q Shadows to record %q, got %v", pluginID, wantShadow, entry.Shadows)
	}

	snap, snapOK := findCatalogSnapshotEntry(rt, pluginID)
	if !snapOK ||
		snap.Origin != string(pluginhost.OriginMarket) ||
		snap.Version != wantVersion ||
		snap.Status != "enabled" {
		t.Fatalf("expected %q CatalogSnapshot market %s enabled, got ok=%v entry=%+v",
			pluginID, wantVersion, snapOK, snap)
	}

	var extPID int
	e2eWaitUntil(t, 12*time.Second, pluginID+" official market reaches PhaseReady with SandboxLauncher PID > 0", func() bool {
		cur, found := e2eFindEntry(rt, pluginID)
		if !found ||
			cur.Origin != pluginhost.OriginMarket ||
			cur.Version != wantVersion ||
			cur.Status != pluginhost.StatusEnabled ||
			!cur.ReservedPlumeAuthorized ||
			cur.Phase != pluginhost.PhaseReady {
			return false
		}
		curSnap, curSnapOK := findCatalogSnapshotEntry(rt, pluginID)
		if !curSnapOK || curSnap.Phase != string(pluginhost.PhaseReady) {
			return false
		}
		pid, running := rt.Host().RunningPID(pluginID)
		if !running || pid <= 0 || pid == os.Getpid() {
			return false
		}
		extPID = pid
		return true
	})
	return extPID
}

// assertFallbackToBuiltinInProcess 断言卸载或损坏外部市场包并刷新后，
// 目标插件已自动停止外部进程（RunningPID == 0）并无损回落为进程内 OriginBuiltin 契约插件。
func assertFallbackToBuiltinInProcess(t *testing.T, rt *Runtime, pluginID, wantVersion string) {
	t.Helper()
	entry, ok := e2eFindEntry(rt, pluginID)
	if !ok {
		t.Fatalf("expected %q in host catalog after fallback to builtin", pluginID)
	}
	if entry.Origin != pluginhost.OriginBuiltin ||
		entry.Version != wantVersion ||
		entry.Status != pluginhost.StatusEnabled ||
		entry.ReservedPlumeAuthorized ||
		entry.Phase == pluginhost.PhaseFaulted {
		t.Fatalf("expected %q lossless fallback to builtin %s (enabled, ReservedPlumeAuthorized=false), got %+v",
			pluginID, wantVersion, entry)
	}

	snap, snapOK := findCatalogSnapshotEntry(rt, pluginID)
	if !snapOK ||
		snap.Origin != string(pluginhost.OriginBuiltin) ||
		snap.Version != wantVersion ||
		snap.Status != "enabled" {
		t.Fatalf("expected %q CatalogSnapshot builtin %s enabled, got ok=%v entry=%+v",
			pluginID, wantVersion, snapOK, snap)
	}

	e2eWaitUntil(t, 8*time.Second, pluginID+" external PID reclaimed to 0 on builtin fallback", func() bool {
		pid, _ := rt.Host().RunningPID(pluginID)
		if pid != 0 {
			return false
		}
		cur, found := e2eFindEntry(rt, pluginID)
		return found &&
			cur.Origin == pluginhost.OriginBuiltin &&
			cur.Version == wantVersion &&
			cur.Status == pluginhost.StatusEnabled &&
			!cur.ReservedPlumeAuthorized
	})
}
