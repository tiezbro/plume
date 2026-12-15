// local_inspect.go 实现本地/开发插件目录的唯一审阅真源：严格读取 ≤128 KiB 非软链 manifest.json，
// 经 pluginapi.ParseManifest 与宿主双轨校验器（底层复用 trust.VerifyArtifactFile 与 trust.VerifyUIAssets）
// 核验当前平台产物与 UI 资产完整性及防软链穿越，返回不可变审阅元数据与 SHA-256 指纹。
package pluginruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
)

// LocalInspectResult 汇总本地插件目录经严格清单解析与产物/UI 资产核验后的不可变审阅元数据与 SHA-256 指纹。
type LocalInspectResult struct {
	Dir             string
	ID              string
	DisplayName     string
	Version         string
	Description     string
	Runtime         string
	Execution       string
	ProtocolVersion int
	Observe         string
	Manage          string
	Capabilities    []string
	Domains         []string
	Engines         []string
	ProcessBinaries []string
	ManifestSHA256  string
	ArtifactPath    string
	ArtifactSHA256  string
	UIAssetsDigest  string
	HasSettings     bool
}

// InspectLocalDir 严格校验指定本地插件目录的 manifest.json、当前平台产物与 uiAssets 完整性，
// 拒绝目录或任意子路径中的符号链接与路径穿越，绝不启动外部子进程或改写本地信任表。
func InspectLocalDir(dir string) (LocalInspectResult, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "plugin directory path is empty")
	}
	cleanDir := filepath.Clean(trimmed)
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("plugin directory unavailable: %v", err))
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeUntrusted, "plugin directory must not be a symlink")
	}
	if !dirInfo.IsDir() {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "plugin path is not a directory")
	}

	rawManifest, err := readLocalManifestNoSymlink(filepath.Join(cleanDir, "manifest.json"))
	if err != nil {
		return LocalInspectResult{}, err
	}
	manifestSum := sha256.Sum256(rawManifest)
	manifestSHA := hex.EncodeToString(manifestSum[:])

	manifest, err := pluginapi.ParseManifest(rawManifest)
	if err != nil {
		return LocalInspectResult{}, err
	}
	if pluginapi.IsBuiltinNamespace(manifest.ID) {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "external plugin cannot occupy reserved plume.* namespace")
	}
	if _, err := pluginapi.Negotiate(pluginapi.HostAPIRange, manifest.API); err != nil {
		return LocalInspectResult{}, err
	}

	// 复用宿主 OriginLocal 完整性核验（内部直接执行清单解析、防软链及 trust.VerifyArtifactFile / trust.VerifyUIAssets）。
	// 对无签 execution="direct" 本地插件，若仅因待用户审批返回 LocalTrustPending 且产物摘要已完成校验，放行进入审阅弹窗。
	verified, verifyErr := pluginhost.NewVerifier().VerifyForOrigin(pluginhost.OriginLocal, cleanDir, rawManifest, nil, pluginhost.TrustPolicy{})
	if verifyErr != nil && !(pluginhost.IsLocalTrustPendingErr(verifyErr) && verified.ArtifactSHA256 != "") {
		return LocalInspectResult{}, verifyErr
	}
	if verified.ArtifactSHA256 == "" {
		return LocalInspectResult{}, pluginapi.NewError(pluginapi.CodeUntrusted, "plugin artifact verification failed")
	}

	artPath := resolveLocalArtifactPath(manifest)
	caps, domains, binaries := collectManifestCapabilities(manifest.Capabilities)
	engines := collectManifestEngines(manifest.Engines)
	displayName := strings.TrimSpace(manifest.DisplayName)
	if displayName == "" {
		displayName = manifest.ID
	}
	return LocalInspectResult{
		Dir:             cleanDir,
		ID:              manifest.ID,
		DisplayName:     displayName,
		Version:         manifest.Version,
		Description:     manifest.Description,
		Runtime:         string(manifest.Runtime),
		Execution:       string(manifest.EffectiveExecution()),
		ProtocolVersion: manifest.ManifestVersion,
		Observe:         string(manifest.Observe),
		Manage:          string(manifest.Manage),
		Capabilities:    caps,
		Domains:         domains,
		Engines:         engines,
		ProcessBinaries: binaries,
		ManifestSHA256:  manifestSHA,
		ArtifactPath:    artPath,
		ArtifactSHA256:  verified.ArtifactSHA256,
		UIAssetsDigest:  verified.UIAssetsDigest,
		HasSettings:     hasManifestSettingsSlot(manifest.UISlots),
	}, nil
}

func readLocalManifestNoSymlink(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("manifest.json unavailable: %v", err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "manifest.json must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "manifest.json must be a regular file")
	}
	if info.Size() > pluginapi.MaxManifestBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("manifest.json exceeds %d byte limit", pluginapi.MaxManifestBytes))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("open manifest.json: %v", err))
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("stat manifest.json: %v", err))
	}
	if !fi.Mode().IsRegular() || fi.Size() > pluginapi.MaxManifestBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "manifest.json changed or exceeds 128 KiB limit")
	}
	raw, err := io.ReadAll(io.LimitReader(f, pluginapi.MaxManifestBytes+1))
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("read manifest.json: %v", err))
	}
	if int64(len(raw)) > pluginapi.MaxManifestBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("manifest.json exceeds %d byte limit", pluginapi.MaxManifestBytes))
	}
	return raw, nil
}

func resolveLocalArtifactPath(m pluginapi.Manifest) string {
	if m.Runtime == pluginapi.RuntimeNode {
		return m.Artifacts["any"].Path
	}
	return m.Artifacts[pluginhost.CurrentPlatform()].Path
}

func collectManifestCapabilities(grants []pluginapi.CapabilityGrant) (caps, domains, binaries []string) {
	if len(grants) == 0 {
		return nil, nil, nil
	}
	caps = make([]string, 0, len(grants))
	domainSet := make(map[string]struct{})
	binarySet := make(map[string]struct{})
	for _, g := range grants {
		if name := strings.TrimSpace(string(g.Name)); name != "" {
			caps = append(caps, name)
		}
		for _, d := range g.Domains {
			if clean := strings.TrimSpace(d); clean != "" {
				domainSet[clean] = struct{}{}
			}
		}
		if g.Name == pluginapi.CapProcessStdio {
			for _, b := range g.Binaries {
				if clean := strings.TrimSpace(b); clean != "" {
					binarySet[clean] = struct{}{}
				}
			}
		}
	}
	if len(caps) == 0 {
		caps = nil
	}
	domains = sortedStringSet(domainSet)
	binaries = sortedStringSet(binarySet)
	return caps, domains, binaries
}

func sortedStringSet(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for item := range set {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

func collectManifestEngines(engines []pluginapi.EngineDecl) []string {
	if len(engines) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(engines))
	out := make([]string, 0, len(engines))
	for _, eng := range engines {
		id := strings.TrimSpace(eng.ID)
		disp := strings.TrimSpace(eng.DisplayName)
		label := id
		if disp != "" && disp != id {
			if id != "" {
				label = disp + " (" + id + ")"
			} else {
				label = disp
			}
		}
		if label == "" {
			continue
		}
		if _, dup := seen[label]; dup {
			continue
		}
		seen[label] = struct{}{}
		out = append(out, label)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hasManifestSettingsSlot(slots []pluginapi.UISlotDecl) bool {
	for _, s := range slots {
		if s.Kind == pluginapi.UISlotSettings || s.Kind == pluginapi.UISlotNativeSettings {
			return true
		}
	}
	return false
}
