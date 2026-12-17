// ui_appearance_bridge.go 为外观能力网关提供与 ui.host_action 共用的统一手势核验与暂存 uiAssets 防穿越安全读取。
package pluginruntime

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/appearance/background"
)

// VerifyGesture 复用宿主 pluginui.Manager 注入的单次消费手势登记表核验敏感操作手势令牌。
func (rt *Runtime) VerifyGesture(pluginID, generation, surfaceID, actionKind, targetID, token string) bool {
	if rt == nil {
		return false
	}
	rt.mu.RLock()
	verifier := rt.hostActionGestureVerifier
	rt.mu.RUnlock()
	if verifier == nil {
		return false
	}
	tok := strings.TrimSpace(token)
	if tok == "" {
		return false
	}
	return verifier(
		strings.TrimSpace(pluginID),
		strings.TrimSpace(generation),
		strings.TrimSpace(surfaceID),
		strings.TrimSpace(actionKind),
		strings.TrimSpace(targetID),
		tok,
	)
}

// readStagedAppearanceAsset 仅允许读取已登记在清单 uiAssets 白名单且经宿主 SHA-256 校验暂存的常规文件，
// 严格拒绝路径穿越、软链逃逸与超限大文件。
func (rt *Runtime) readStagedAppearanceAsset(pluginID, assetPath string) ([]byte, error) {
	if rt == nil || rt.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	cleanAsset := strings.TrimSpace(assetPath)
	if !pluginapi.IsSafeRelativePath(cleanAsset) || !strings.HasPrefix(cleanAsset, "ui/") {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsafe staged assetPath %q", assetPath))
	}
	stagedDir, _, assets, ok := rt.host.StagedUIAssets(strings.TrimSpace(pluginID))
	if !ok || strings.TrimSpace(stagedDir) == "" {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "staged uiAssets not available for plugin")
	}
	declared := false
	for _, a := range assets {
		if a.Path == cleanAsset {
			declared = true
			break
		}
	}
	if !declared {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("assetPath %q is not declared in manifest uiAssets", cleanAsset))
	}
	cleanRoot := filepath.Clean(stagedDir)
	relUnderUI := strings.TrimPrefix(cleanAsset, "ui/")
	if relUnderUI == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsafe staged assetPath %q", assetPath))
	}
	fullPath := filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(relUnderUI)))
	rel, err := filepath.Rel(cleanRoot, fullPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "staged assetPath escapes staging root")
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "staging root unavailable")
	}
	linfo, err := os.Lstat(fullPath)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "staged asset file not found")
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "staged asset must be a regular non-symlink file")
	}
	realParent, err := filepath.EvalSymlinks(filepath.Dir(fullPath))
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "staged asset parent path invalid")
	}
	parentRel, err := filepath.Rel(filepath.Clean(realRoot), filepath.Clean(realParent))
	if err != nil || parentRel == ".." || strings.HasPrefix(parentRel, ".."+string(filepath.Separator)) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "staged asset parent escapes staging root via symlink")
	}
	if linfo.Size() <= 0 || linfo.Size() > background.MaxGlobalFileBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "staged asset size out of allowed image bounds")
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "failed to open staged asset")
	}
	defer func() { _ = f.Close() }() // 只读文件关闭错误不影响已读内容
	raw, err := io.ReadAll(io.LimitReader(f, background.MaxGlobalFileBytes+1))
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to read staged asset")
	}
	if int64(len(raw)) > background.MaxGlobalFileBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "staged asset exceeds 20 MiB limit")
	}
	return raw, nil
}
