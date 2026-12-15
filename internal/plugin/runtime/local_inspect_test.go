// local_inspect_test.go 验证 InspectLocalDir 本地目录唯一审阅真源的清单解析、产物/UI 资产 SHA-256 核验与防软链防超限拦截。
package pluginruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

func TestInspectLocalDirValidationAndFingerprints(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local-demo")
	jsBytes := []byte("export default {};\n")
	htmlBytes := []byte("<!doctype html><html><body>settings</body></html>")
	jsSHA := e2eSHA256Hex(jsBytes)
	htmlSHA := e2eSHA256Hex(htmlBytes)

	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)
	e2eWriteFile(t, filepath.Join(dir, "ui", "settings.html"), htmlBytes, 0o600)
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.localinspect",
		Version:         "1.3.0",
		DisplayName:     "Local Inspect Demo",
		Description:     "Inspects local plugin directory",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNode,
		Observe:         pluginapi.StewardObserveAll,
		Manage:          pluginapi.StewardManageSessions,
		Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		UIAssets:        []pluginapi.AssetDigest{{Path: "ui/settings.html", SHA256: htmlSHA, Size: int64(len(htmlBytes))}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapNetFetch, Domains: []string{"b.example.com", "a.example.com"}},
			{Name: pluginapi.CapSettingsRead},
		},
		UISlots: []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotSettings, ID: "prefs", Title: "Prefs", Entry: "ui/settings.html"}},
	}
	e2eWriteManifest(t, filepath.Join(dir, "manifest.json"), manifest)
	rawMan, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	e2eMust(t, err, "read manifest")

	got, err := InspectLocalDir(dir)
	e2eMust(t, err, "InspectLocalDir")
	if got.ID != "vendor.localinspect" || got.DisplayName != "Local Inspect Demo" || got.Version != "1.3.0" ||
		got.Description != "Inspects local plugin directory" || got.Runtime != "node" || got.ProtocolVersion != 2 ||
		got.Observe != "all" || got.Manage != "sessions" || !got.HasSettings ||
		got.ArtifactPath != "dist/index.mjs" || got.ArtifactSHA256 != jsSHA ||
		got.ManifestSHA256 != e2eSHA256Hex(rawMan) || got.UIAssetsDigest == "" ||
		!slices.Equal(got.Capabilities, []string{"net.fetch", "settings.read"}) ||
		!slices.Equal(got.Domains, []string{"a.example.com", "b.example.com"}) {
		t.Fatalf("unexpected LocalInspectResult: %+v", got)
	}

	// 产物篡改与 UI 资产篡改均必须拒绝。
	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), []byte("tampered"), 0o600)
	if _, err := InspectLocalDir(dir); err == nil {
		t.Fatal("expected tampered artifact to fail InspectLocalDir")
	}
	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)

	e2eWriteFile(t, filepath.Join(dir, "ui", "settings.html"), []byte("tampered-ui"), 0o600)
	if _, err := InspectLocalDir(dir); err == nil {
		t.Fatal("expected tampered uiAsset to fail InspectLocalDir")
	}
	e2eWriteFile(t, filepath.Join(dir, "ui", "settings.html"), htmlBytes, 0o600)

	// 软链目录、软链 manifest.json 与软链 uiAssets 均必须拒绝。
	linkDir := filepath.Join(t.TempDir(), "symlink-dir")
	if err := os.Symlink(dir, linkDir); err == nil {
		if _, err := InspectLocalDir(linkDir); err == nil {
			t.Fatal("expected symlink directory to be rejected")
		}
	}
	symManDir := filepath.Join(t.TempDir(), "symlink-manifest")
	e2eMust(t, os.MkdirAll(symManDir, 0o700), "mkdir symManDir")
	if err := os.Symlink(filepath.Join(dir, "manifest.json"), filepath.Join(symManDir, "manifest.json")); err == nil {
		if _, err := InspectLocalDir(symManDir); err == nil {
			t.Fatal("expected symlink manifest.json to be rejected")
		}
	}

	// 超出 128 KiB 的 manifest.json 与非法路径均必须拒绝。
	bigDir := filepath.Join(t.TempDir(), "oversized-manifest")
	e2eWriteFile(t, filepath.Join(bigDir, "manifest.json"), make([]byte, pluginapi.MaxManifestBytes+1), 0o600)
	if _, err := InspectLocalDir(bigDir); err == nil {
		t.Fatal("expected oversized manifest.json to be rejected")
	}
	if _, err := InspectLocalDir(""); err == nil {
		t.Fatal("expected empty dir to be rejected")
	}
}

func TestInspectLocalDirV21EnginesAndProcessStdio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v21-engine-demo")
	jsBytes := []byte("export default {};\n")
	jsSHA := e2eSHA256Hex(jsBytes)
	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.v21engine",
		Version:         "2.1.0",
		DisplayName:     "External Engine Plugin",
		Description:     "Declares v2.3 engines and process.stdio allowlist",
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNode,
		Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		Engines: []pluginapi.EngineDecl{
			{ID: "alpha-eng", DisplayName: "Alpha Engine", Description: "Primary engine"},
			{ID: "beta-eng", DisplayName: "beta-eng"},
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapProcessStdio, Binaries: []string{"z-runner", "a-runner"}},
			{Name: pluginapi.CapNetFetch, Domains: []string{"api.example.com"}},
		},
	}
	e2eWriteManifest(t, filepath.Join(dir, "manifest.json"), manifest)

	got, err := InspectLocalDir(dir)
	e2eMust(t, err, "InspectLocalDir v2.1")
	if !slices.Equal(got.Engines, []string{"Alpha Engine (alpha-eng)", "beta-eng"}) {
		t.Fatalf("unexpected Engines: %v", got.Engines)
	}
	if !slices.Equal(got.ProcessBinaries, []string{"a-runner", "z-runner"}) {
		t.Fatalf("unexpected ProcessBinaries: %v", got.ProcessBinaries)
	}
	if !slices.Equal(got.Capabilities, []string{"process.stdio", "net.fetch"}) {
		t.Fatalf("unexpected Capabilities: %v", got.Capabilities)
	}
	if !slices.Equal(got.Domains, []string{"api.example.com"}) {
		t.Fatalf("unexpected Domains: %v", got.Domains)
	}

	// 声明禁用的通用 Shell 解释器必须被 InspectLocalDir 清单校验拦截。
	badDir := filepath.Join(t.TempDir(), "v21-bad-shell")
	e2eWriteFile(t, filepath.Join(badDir, "dist", "index.mjs"), jsBytes, 0o600)
	manifest.Capabilities = []pluginapi.CapabilityGrant{
		{Name: pluginapi.CapProcessStdio, Binaries: []string{"bash"}},
	}
	badRaw, err := json.Marshal(manifest)
	e2eMust(t, err, "marshal bad manifest")
	e2eWriteFile(t, filepath.Join(badDir, "manifest.json"), badRaw, 0o600)
	if _, err := InspectLocalDir(badDir); err == nil {
		t.Fatal("expected banned shell binary in process.stdio to be rejected")
	}
}

func TestInspectLocalDirRejectsRetiredAndEmptyEntryMountableSlots(t *testing.T) {
	jsBytes := []byte("export default {};\n")
	jsSHA := e2eSHA256Hex(jsBytes)

	// 1. 合法第二层轻槽位（native_settings / composer_chip / start_pane_item）省略 Entry 应正常通过。
	okDir := filepath.Join(t.TempDir(), "light-slots-ok")
	e2eWriteFile(t, filepath.Join(okDir, "dist", "index.mjs"), jsBytes, 0o600)
	okManifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.lightslots",
		Version:         "1.0.0",
		DisplayName:     "Light Slots",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNode,
		Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotNativeSettings, ID: "prefs", Title: "Prefs"},
			{Kind: pluginapi.UISlotComposerChip, ID: "chip", Title: "Chip"},
			{Kind: pluginapi.UISlotStartPaneItem, ID: "start", Title: "Start"},
		},
	}
	e2eWriteManifest(t, filepath.Join(okDir, "manifest.json"), okManifest)
	if got, err := InspectLocalDir(okDir); err != nil || !got.HasSettings {
		t.Fatalf("expected declarative light slots accepted, got=%+v err=%v", got, err)
	}

	// 2. I21 反例：外置包携带无 Entry 的大页/面板/设置/工具卡/请求卡或废弃 host_native/nativeView 必须明确拒载。
	badPayloads := []struct {
		name string
		raw  string
	}{
		{
			name: "empty_entry_page",
			raw:  `{"manifestVersion":2,"id":"vendor.bad1","version":"1.0.0","displayName":"Bad1","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"page","id":"p1","title":"Page"}]}`,
		},
		{
			name: "empty_entry_panel",
			raw:  `{"manifestVersion":2,"id":"vendor.bad2","version":"1.0.0","displayName":"Bad2","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"panel","id":"p1","title":"Panel"}]}`,
		},
		{
			name: "empty_entry_settings",
			raw:  `{"manifestVersion":2,"id":"vendor.bad3","version":"1.0.0","displayName":"Bad3","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"settings","id":"s1","title":"Settings"}]}`,
		},
		{
			name: "empty_entry_tool_card",
			raw:  `{"manifestVersion":2,"id":"vendor.bad4","version":"1.0.0","displayName":"Bad4","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"tool_card","id":"t1","tools":["demo"]}]}`,
		},
		{
			name: "empty_entry_request_card",
			raw:  `{"manifestVersion":2,"id":"vendor.bad5","version":"1.0.0","displayName":"Bad5","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"request_card","id":"r1"}]}`,
		},
		{
			name: "retired_host_native",
			raw:  `{"manifestVersion":2,"id":"vendor.bad6","version":"1.0.0","displayName":"Bad6","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"panel","id":"p1","presentation":"host_native"}]}`,
		},
		{
			name: "retired_native_view",
			raw:  `{"manifestVersion":2,"id":"vendor.bad7","version":"1.0.0","displayName":"Bad7","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"page","id":"p1","presentation":"host_native","nativeView":"diff_workspace"}]}`,
		},
	}
	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			d := filepath.Join(t.TempDir(), tc.name)
			e2eWriteFile(t, filepath.Join(d, "dist", "index.mjs"), jsBytes, 0o600)
			e2eWriteFile(t, filepath.Join(d, "manifest.json"), []byte(tc.raw), 0o600)
			_, err := InspectLocalDir(d)
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidManifest {
				t.Fatalf("%s want CodeInvalidManifest, got %v", tc.name, err)
			}
		})
	}
}

func TestInspectLocalDirDirectExecutionPendingAndTamperRejected(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local-direct-demo")
	jsBytes := []byte("export default { direct: true };\n")
	htmlBytes := []byte("<!doctype html><html><body>direct</body></html>")
	jsSHA := e2eSHA256Hex(jsBytes)
	htmlSHA := e2eSHA256Hex(htmlBytes)

	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)
	e2eWriteFile(t, filepath.Join(dir, "ui", "settings.html"), htmlBytes, 0o600)
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.localdirect",
		Version:         "1.0.0",
		DisplayName:     "Local Direct Demo",
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNode,
		Execution:       pluginapi.ExecutionDirect,
		Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		UIAssets:        []pluginapi.AssetDigest{{Path: "ui/settings.html", SHA256: htmlSHA, Size: int64(len(htmlBytes))}},
		UISlots:         []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotSettings, ID: "prefs", Title: "Prefs", Entry: "ui/settings.html"}},
	}
	e2eWriteManifest(t, filepath.Join(dir, "manifest.json"), manifest)
	rawMan, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	e2eMust(t, err, "read direct manifest")

	// 1. 无签名直跑本地插件在产物与 UI 资产校验通过时，应放行进入审阅弹窗并返回 Execution="direct" 与完整指纹。
	got, err := InspectLocalDir(dir)
	e2eMust(t, err, "InspectLocalDir direct pending")
	if got.Execution != string(pluginapi.ExecutionDirect) ||
		got.ArtifactSHA256 != jsSHA ||
		got.ManifestSHA256 != e2eSHA256Hex(rawMan) ||
		got.UIAssetsDigest == "" {
		t.Fatalf("unexpected direct LocalInspectResult: %+v", got)
	}

	// 2. 产物被篡改的直跑插件绝不能借待审逻辑放行，仍必须报错拒绝。
	e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), []byte("tampered-direct"), 0o600)
	if _, err := InspectLocalDir(dir); err == nil {
		t.Fatal("expected tampered direct plugin artifact to fail InspectLocalDir")
	}

	// 3. 省略 execution 字段的普通本地插件默认返回 Execution="sandbox"。
	sbxDir := filepath.Join(t.TempDir(), "local-sbx-default")
	e2eWriteFile(t, filepath.Join(sbxDir, "dist", "index.mjs"), jsBytes, 0o600)
	e2eWriteFile(t, filepath.Join(sbxDir, "ui", "settings.html"), htmlBytes, 0o600)
	manifest.Execution = ""
	manifest.ID = "vendor.localsbx"
	e2eWriteManifest(t, filepath.Join(sbxDir, "manifest.json"), manifest)
	sbxRes, err := InspectLocalDir(sbxDir)
	e2eMust(t, err, "InspectLocalDir default sandbox")
	if sbxRes.Execution != string(pluginapi.ExecutionSandbox) {
		t.Fatalf("expected default execution=sandbox, got %q", sbxRes.Execution)
	}
}

func TestInspectLocalDirApproveLocalDirectAndRevokeWithTOCTOU(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	directDir := filepath.Join(dataDir, "local-plugins", "vendor.detaildirect")
	sbxDir := filepath.Join(dataDir, "local-plugins", "vendor.detailsbx")
	jsBytes := []byte("export default { direct: true };\n")
	jsSHA := e2eSHA256Hex(jsBytes)

	writePlugin := func(dir, id string, execMode pluginapi.ExecutionMode) {
		t.Helper()
		e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)
		m := pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              id,
			Version:         "1.0.0",
			DisplayName:     id,
			API:             pluginapi.V2_3Range,
			Runtime:         pluginapi.RuntimeNode,
			Execution:       execMode,
			Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: jsSHA, Size: int64(len(jsBytes))}},
		}
		e2eWriteManifest(t, filepath.Join(dir, "manifest.json"), m)
	}
	writePlugin(directDir, "vendor.detaildirect", pluginapi.ExecutionDirect)
	writePlugin(sbxDir, "vendor.detailsbx", "")

	rt := NewWithOptions(dataDir, func(fn func()) { fn() }, nil)
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync")

	find := func(id string) PluginEntry {
		t.Helper()
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("plugin %q not found in catalog", id)
		return PluginEntry{}
	}
	if got := find("vendor.detaildirect"); !got.LocalTrustPending || got.Status != "unavailable" || got.Execution != "direct" {
		t.Fatalf("expected pending unavailable direct plugin before approve, got=%+v", got)
	}

	// 1. 普通沙箱插件调用 ApproveLocalDirect 必须被拒绝（防止误授直跑）。
	var perr *pluginapi.Error
	if err := rt.ApproveLocalDirect(ctx, "vendor.detailsbx"); !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied for sandbox plugin, got=%v", err)
	}

	// 2. 发现后、审批前替换清单与产物（TOCTOU 掉包）：即使落盘文件自身完整，因与宿主已审阅候选摘要不一致，仍须被拒绝。
	tamperedJS := []byte("export default { direct: 'tampered' };\n")
	tamperedSHA := e2eSHA256Hex(tamperedJS)
	e2eWriteFile(t, filepath.Join(directDir, "dist", "index.mjs"), tamperedJS, 0o600)
	tamperedMan := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.detaildirect",
		Version:         "1.0.0",
		DisplayName:     "vendor.detaildirect",
		API:             pluginapi.V2_3Range,
		Runtime:         pluginapi.RuntimeNode,
		Execution:       pluginapi.ExecutionDirect,
		Artifacts:       map[string]pluginapi.Artifact{"any": {Path: "dist/index.mjs", SHA256: tamperedSHA, Size: int64(len(tamperedJS))}},
	}
	e2eWriteManifest(t, filepath.Join(directDir, "manifest.json"), tamperedMan)
	err := rt.ApproveLocalDirect(ctx, "vendor.detaildirect")
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeUntrusted || perr.Message != pluginhost.LocalTrustReasonDigestChanged {
		t.Fatalf("expected TOCTOU digest_changed rejection, got=%v", err)
	}
	if got := find("vendor.detaildirect"); !got.LocalTrustPending || got.Status != "unavailable" {
		t.Fatalf("TOCTOU rejected plugin must remain pending/unavailable, got=%+v", got)
	}

	// 3. 恢复审阅时的原始内容后，ApproveLocalDirect 携带完整指纹审批成功并切换为 local_fingerprint 启用态。
	writePlugin(directDir, "vendor.detaildirect", pluginapi.ExecutionDirect)
	e2eMust(t, rt.ApproveLocalDirect(ctx, "vendor.detaildirect"), "ApproveLocalDirect")
	if got := find("vendor.detaildirect"); got.LocalTrustPending || got.Status != "enabled" || got.TrustSource != "local_fingerprint" {
		t.Fatalf("expected enabled local_fingerprint after ApproveLocalDirect, got=%+v", got)
	}

	// 4. RevokeLocalTrust 立即撤销信任并退回待审批不可用态。
	e2eMust(t, rt.RevokeLocalTrust(ctx, "vendor.detaildirect"), "RevokeLocalTrust")
	if got := find("vendor.detaildirect"); !got.LocalTrustPending || got.Status != "unavailable" || got.TrustSource != "" {
		t.Fatalf("expected pending unavailable after RevokeLocalTrust, got=%+v", got)
	}
}
