// 外部插件多级目录发现扫描、优先级遮蔽去重、v2 来源分流验签与资产初检。
package trust

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// DiscoverPlugins 扫描单个插件安装根目录的一级真实子目录，绝不启动进程。
func DiscoverPlugins(pluginsRoot string, verifier Verifier, policy TrustPolicy, hostAPI pluginapi.VersionRange, target string) ([]*DiscoveredPlugin, error) {
	if strings.TrimSpace(pluginsRoot) == "" {
		return nil, nil
	}
	return DiscoverPluginRoots([]PluginRoot{{Origin: OriginMarket, Dir: pluginsRoot}}, verifier, policy, hostAPI, target)
}

// DiscoverPluginRoots 按 roots 给定优先级顺序扫描存在的真实插件目录，拒绝根目录软链并跳过隐藏目录、.stage-* 与 .bak-* 临时目录。
// 同一插件 ID 由最先命中的高优先级目录生效，低优先级同名目录按 origin:dir 记录到 Shadows；绝不启动进程。
func DiscoverPluginRoots(roots []PluginRoot, verifier Verifier, policy TrustPolicy, hostAPI pluginapi.VersionRange, target string) ([]*DiscoveredPlugin, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	seenRoots := make(map[string]struct{}, len(roots))
	byID := make(map[string]*DiscoveredPlugin)
	var out []*DiscoveredPlugin

	record := func(cand *DiscoveredPlugin) {
		if existing, dup := byID[cand.ID]; dup {
			existing.Shadows = append(existing.Shadows, string(cand.Origin)+":"+cand.DirPath)
			return
		}
		byID[cand.ID] = cand
		out = append(out, cand)
	}

	for _, root := range roots {
		rawDir := strings.TrimSpace(root.Dir)
		if rawDir == "" {
			continue
		}
		cleanDir := filepath.Clean(rawDir)
		if _, dup := seenRoots[cleanDir]; dup {
			continue
		}
		seenRoots[cleanDir] = struct{}{}

		origin := root.Origin
		if origin == "" {
			origin = OriginMarket
		}

		info, err := os.Lstat(cleanDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "plugins root must not be a symlink")
		}
		if !info.IsDir() {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "plugins root is not a directory")
		}

		// PLUME_PLUGIN_PATHS 允许直接指向单个插件项目目录（根下直接含 manifest.json）或包含多个插件子目录的父目录。
		if origin == OriginEnvPath {
			if _, merr := os.Lstat(filepath.Join(cleanDir, "manifest.json")); merr == nil {
				record(inspectPluginDir(filepath.Base(cleanDir), cleanDir, origin, true, verifier, policy, hostAPI, target))
				continue
			}
		}

		cands, err := scanPluginRootDir(cleanDir, origin, verifier, policy, hostAPI, target)
		if err != nil {
			return nil, err
		}
		for _, cand := range cands {
			record(cand)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func scanPluginRootDir(
	pluginsRoot string,
	origin PluginOrigin,
	verifier Verifier,
	policy TrustPolicy,
	hostAPI pluginapi.VersionRange,
	target string,
) ([]*DiscoveredPlugin, error) {
	entries, err := os.ReadDir(pluginsRoot)
	if err != nil {
		return nil, err
	}
	if len(entries) > MaxDiscoveredPlugins {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("plugins directory exceeds limit of %d entries", MaxDiscoveredPlugins))
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []*DiscoveredPlugin
	for _, de := range entries {
		name := de.Name()
		if strings.HasPrefix(name, ".") {
			// 跳过点开头隐藏目录与原子替换临时目录（如 .DS_Store / .stage-* / .bak-*）。
			continue
		}
		fullPath := filepath.Join(pluginsRoot, name)
		linfo, lerr := os.Lstat(fullPath)
		if lerr != nil {
			out = append(out, &DiscoveredPlugin{
				DirName:        name,
				ID:             name,
				DirPath:        fullPath,
				Origin:         origin,
				DisabledCode:   pluginapi.CodeUntrusted,
				DisabledReason: "failed to stat plugin entry",
			})
			continue
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			out = append(out, &DiscoveredPlugin{
				DirName:        name,
				ID:             name,
				DirPath:        fullPath,
				Origin:         origin,
				DisabledCode:   pluginapi.CodeUntrusted,
				DisabledReason: "symlink plugin directory is forbidden",
			})
			continue
		}
		if !linfo.IsDir() {
			// 跳过根目录下的非目录杂项。
			continue
		}
		if origin == OriginMarket && pluginapi.IsBuiltinNamespace(name) && isMissingManifest(fullPath) {
			// 跳过内置插件在 <DataDir>/plugins/<plume.*> 下的持久化数据目录，避免误判为损坏的外部插件。
			continue
		}
		out = append(out, inspectPluginDir(name, fullPath, origin, false, verifier, policy, hostAPI, target))
	}
	return out, nil
}

func isMissingManifest(dirPath string) bool {
	_, err := os.Lstat(filepath.Join(dirPath, "manifest.json"))
	return errors.Is(err, os.ErrNotExist)
}

func inspectPluginDir(
	dirName, dirPath string,
	origin PluginOrigin,
	allowDirNameMismatch bool,
	verifier Verifier,
	policy TrustPolicy,
	hostAPI pluginapi.VersionRange,
	target string,
) *DiscoveredPlugin {
	cand := &DiscoveredPlugin{
		DirName: dirName,
		DirPath: dirPath,
		Origin:  origin,
		ID:      dirName,
	}

	manifestPath := filepath.Join(dirPath, "manifest.json")
	rawManifest, err := readBoundedRegularFile(manifestPath, pluginapi.MaxManifestBytes)
	if err != nil {
		cand.DisabledCode = CodeFromErr(err, pluginapi.CodeInvalidManifest)
		cand.DisabledReason = err.Error()
		return cand
	}

	sigBytes, sigErr := readOptionalSignatureFile(filepath.Join(dirPath, "manifest.sig"))
	if sigErr != nil {
		cand.DisabledCode = CodeFromErr(sigErr, pluginapi.CodeUntrusted)
		cand.DisabledReason = sigErr.Error()
		return cand
	}

	verified, verifyErr := verifier.verifyForOriginWithTarget(origin, dirPath, rawManifest, sigBytes, policy, target)
	pendingTrust := verifyErr != nil && IsLocalTrustPendingErr(verifyErr)
	if verifyErr != nil && !pendingTrust {
		cand.DisabledCode = CodeFromErr(verifyErr, pluginapi.CodeUntrusted)
		cand.DisabledReason = verifyErr.Error()
		return cand
	}

	if !allowDirNameMismatch && dirName != verified.Manifest.ID {
		// 保持 cand.ID = dirName，防止恶意目录伪造其他合法插件 ID 造成索引碰撞。
		cand.DisabledCode = pluginapi.CodeInvalidManifest
		cand.DisabledReason = fmt.Sprintf("directory name %q does not match manifest id %q", dirName, verified.Manifest.ID)
		return cand
	}
	cand.ID = verified.Manifest.ID
	if pluginapi.IsBuiltinNamespace(verified.Manifest.ID) && !(origin == OriginMarket && verified.ReservedPlumeAuthorized) {
		cand.DisabledCode = pluginapi.CodeInvalidManifest
		cand.DisabledReason = "external plugin cannot occupy reserved plume.* namespace"
		return cand
	}
	if _, err := pluginapi.Negotiate(hostAPI, verified.Manifest.API); err != nil {
		cand.DisabledCode = pluginapi.CodeIncompatible
		cand.DisabledReason = err.Error()
		return cand
	}

	art, _, err := resolveArtifactForTarget(verified.Manifest, target)
	if err != nil {
		cand.DisabledCode = CodeFromErr(err, pluginapi.CodeIncompatible)
		cand.DisabledReason = err.Error()
		return cand
	}

	cand.Manifest = verified.Manifest
	cand.ManifestSHA256 = verified.ManifestSHA256
	cand.Artifact = art
	cand.ArtifactSHA256 = verified.ArtifactSHA256
	cand.UIAssetsDigest = verified.UIAssetsDigest
	cand.KeyID = verified.KeyID
	cand.Unsigned = verified.Unsigned
	cand.LocalTrusted = verified.LocalTrusted
	cand.LocalDevMode = verified.LocalDevMode
	cand.ReservedPlumeAuthorized = verified.ReservedPlumeAuthorized
	cand.Execution = verified.Execution
	cand.TrustSource = verified.TrustSource
	cand.DirectAuthorized = verified.DirectAuthorized
	cand.Generation = buildGeneration(verified.ManifestSHA256, verified.ArtifactSHA256, verified.UIAssetsDigest)

	if pendingTrust {
		cand.LocalTrustPending = true
		cand.DisabledCode = CodeFromErr(verifyErr, pluginapi.CodeUntrusted)
		cand.DisabledReason = verifyErr.Error()
	}
	return cand
}

func readOptionalSignatureFile(sigPath string) ([]byte, error) {
	sigInfo, err := os.Lstat(sigPath)
	if err != nil {
		if os.IsNotExist(err) {
			// 缺失签名：返回 nil，交由 Verifier 按来源策略判定。
			return nil, nil
		}
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "failed to stat manifest.sig")
	}
	if sigInfo.Mode()&os.ModeSymlink != 0 || !sigInfo.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "manifest.sig must be a regular file, not a symlink")
	}
	sigBytes, err := readBoundedRegularFile(sigPath, MaxSignatureBytes)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, err.Error())
	}
	if sigBytes == nil {
		// 空文件仍代表存在坏签名，绝不当作缺失签名。
		return []byte{}, nil
	}
	return sigBytes, nil
}

func buildGeneration(manifestSHA, artifactSHA, uiDigest string) string {
	if uiDigest == "" {
		return manifestSHA + ":" + artifactSHA
	}
	return manifestSHA + ":" + artifactSHA + ":" + uiDigest
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "symlink file is forbidden")
	}
	if !info.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "non-regular file is forbidden")
	}
	if info.Size() > maxBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("file exceeds %d byte limit", maxBytes))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, "file changed or exceeds limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("file exceeds %d byte limit", maxBytes))
	}
	return data, nil
}

// CodeFromErr 从结构化 pluginapi.Error 中提取稳定错误码，非结构化错误时回落到 fallback。
func CodeFromErr(err error, fallback pluginapi.Code) pluginapi.Code {
	var perr *pluginapi.Error
	if errors.As(err, &perr) && pluginapi.ValidCode(perr.Code) {
		return perr.Code
	}
	return fallback
}
