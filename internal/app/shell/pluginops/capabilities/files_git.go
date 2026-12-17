// files_git.go 实现只读 Git 能力代理 GitOps 与面向文件预览的严格路径安全解析 ResolveFilePreviewPath，
// 覆盖控制字符校验、父目录穿越拦截、media:// 跨会话授权与软链/祖先软链/悬空软链逃逸防护。
package capabilities

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/plugin/runtime/capext"
)

// GitOps 实现面向插件能力网关的只读 Git 状态、日志与有界差异查询（capext.GitOps）。
type GitOps struct{}

var _ capext.GitOps = GitOps{}

// Status 探测工作区目录的 Git 仓库状态快照。
func (GitOps) Status(ctx context.Context, cwd string) (any, error) {
	return gitutil.Inspect(ctx, cwd)
}

// Log 读取工作区目录的最近提交日志（受 limit 限制）。
func (GitOps) Log(ctx context.Context, cwd string, limit int) (any, error) {
	return gitutil.Log(ctx, cwd, limit)
}

// Diff 以禁用外部 diff/textconv 的安全只读方式读取最多 1 MiB 的工作区或暂存区差异。
func (GitOps) Diff(ctx context.Context, cwd string, staged bool, path string) (string, error) {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	if strings.TrimSpace(path) != "" {
		args = append(args, "--", path)
	}
	return gitutil.RunSafeReadLimited(ctx, cwd, 1<<20, args...)
}

type extraPreviewCandidate struct {
	root string
	cand string
}

// ResolveFilePreviewPath 须在主线程调用：按目标会话的隔离 scratch 目录、工作区 CWD 与项目授权附加目录
// 解析并校验 file_preview 路径（同时支持经授权校验的 media:// 引用），拦截控制字符、父目录穿越、
// 跨会话 scratch 访问以及文件/祖先/悬空/循环符号链接逃逸。
func ResolveFilePreviewPath(a *state.App, sessionID, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return "", errors.New("file_preview requires a valid path")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("file_preview path contains control characters")
		}
	}
	if hasParentDirSegment(trimmed) {
		return "", errors.New("file_preview path must not traverse parent directories")
	}

	sid := strings.TrimSpace(sessionID)
	dataDir := ""
	scratchBase := ""
	cwd := ""
	var extraDirs []string
	if a != nil {
		sid = cmp.Or(sid, a.ActiveSessionID(), a.CurrentID)
		dataDir = ResolveAppDataDir(a)
		scratchBase = hostScratchBaseDir(a)
		cwd = strings.TrimSpace(a.SessionCWD(sid))
		if cwd == "" {
			cwd = strings.TrimSpace(a.CurrentSessionCWD())
		}
		if proj := a.ProjectForSession(sid); proj != nil {
			for _, dir := range proj.ExtraFolders() {
				clean := strings.TrimSpace(dir)
				if clean != "" && clean != cwd && !slices.Contains(extraDirs, clean) {
					extraDirs = append(extraDirs, clean)
				}
			}
		}
	}

	if strings.HasPrefix(trimmed, "media://") {
		if _, _, err := capext.ValidateAuthorizedMediaRef(sid, trimmed); err != nil {
			return "", err
		}
		absPath, _, err := (sessionops.PluginMediaStore{DataDir: dataDir}).ResolveMediaFile(trimmed)
		return absPath, err
	}

	scratchDir := ""
	if scratchBase != "" && sid != "" && !strings.ContainsAny(sid, `/\`) && sid != "." && sid != ".." {
		scratchDir = filepath.Clean(filepath.Join(scratchBase, sid))
	}

	native := filepath.FromSlash(trimmed)
	if filepath.IsAbs(native) {
		cleanAbs := filepath.Clean(native)
		// 因为 file_preview 可由任意具备 ui.host_action 的插件触发，绝对路径仅放行当前会话 scratchDir、
		// 工作区 cwd 与所属项目已授权附加目录，严禁放行跨会话 scratchBase。
		allowedRoots := make([]string, 0, 2+len(extraDirs))
		allowedRoots = append(allowedRoots, scratchDir, cwd)
		allowedRoots = append(allowedRoots, extraDirs...)
		if isSafePathWithinAny(cleanAbs, allowedRoots...) {
			return cleanAbs, nil
		}
		return "", errors.New("file_preview absolute path is outside allowed session roots")
	}

	slashRel := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.HasPrefix(slashRel, "/") || strings.Contains(slashRel, ":") {
		return "", errors.New("file_preview relative path is invalid")
	}
	scratchCand := joinSafeRelativePreviewPath(scratchDir, slashRel)
	cwdCand := joinSafeRelativePreviewPath(cwd, slashRel)
	extraCands := make([]extraPreviewCandidate, 0, len(extraDirs))
	for _, root := range extraDirs {
		if cand := joinSafeRelativePreviewPath(root, slashRel); cand != "" {
			extraCands = append(extraCands, extraPreviewCandidate{root: root, cand: cand})
		}
	}

	// 先对所有候选强制做软链/祖先软链/悬空软链逃逸检查，任一候选逃逸直接拒绝，防止不存在文件或悬空软链经兜底分支绕过。
	if scratchCand != "" && !isSafePathWithinAny(scratchCand, scratchDir) {
		return "", errors.New("file_preview target escapes scratch root")
	}
	if cwdCand != "" && !isSafePathWithinAny(cwdCand, cwd) {
		return "", errors.New("file_preview target escapes workspace root")
	}
	for _, ec := range extraCands {
		if !isSafePathWithinAny(ec.cand, ec.root) {
			return "", errors.New("file_preview target escapes extra workspace root")
		}
	}

	if scratchCand != "" {
		if _, err := os.Stat(scratchCand); err == nil {
			return scratchCand, nil
		}
	}
	if cwdCand != "" {
		if _, err := os.Stat(cwdCand); err == nil {
			return cwdCand, nil
		}
	}
	for _, ec := range extraCands {
		if _, err := os.Stat(ec.cand); err == nil {
			return ec.cand, nil
		}
	}
	if strings.HasPrefix(slashRel, "review/") && scratchCand != "" {
		return scratchCand, nil
	}
	if cwdCand != "" {
		return cwdCand, nil
	}
	if scratchCand != "" {
		return scratchCand, nil
	}
	if len(extraCands) > 0 {
		return extraCands[0].cand, nil
	}
	return "", errors.New("file_preview cannot resolve relative path without session workspace")
}

func hostScratchBaseDir(a *state.App) string {
	if a != nil && a.RT != nil && a.RT.Data != nil && a.RT.Data.ScratchMgr != nil {
		if root := strings.TrimSpace(a.RT.Data.ScratchMgr.Root()); root != "" {
			return filepath.Clean(root)
		}
	}
	dataDir := ResolveAppDataDir(a)
	if dataDir == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(dataDir, "scratch"))
}

func hasParentDirSegment(raw string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func joinSafeRelativePreviewPath(base, slashRel string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	for _, seg := range strings.Split(slashRel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	cleanBase := filepath.Clean(base)
	joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(slashRel)))
	if !relPathWithin(cleanBase, joined) {
		return ""
	}
	return joined
}

func isSafePathWithinAny(target string, bases ...string) bool {
	realTarget, err := resolveSymlinkTargetStrict(target)
	if err != nil {
		return false
	}
	for _, base := range bases {
		base = strings.TrimSpace(base)
		if base == "" {
			continue
		}
		realBase, err := resolveSymlinkTargetStrict(base)
		if err != nil {
			continue
		}
		if relPathWithin(realBase, realTarget) {
			return true
		}
	}
	return false
}

func relPathWithin(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// ResolveExistingSymlinkPath 尽力展开路径中已存在的符号链接；无法展开时回退为清理后的规范路径。
func ResolveExistingSymlinkPath(p string) string {
	if resolved, err := resolveSymlinkTargetStrict(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

// resolveSymlinkTargetStrict 沿路径逐段展开已存在的软链（含祖先软链与悬空软链）以暴露真实落点；
// 遇软链循环或 Lstat 失败返回错误以便调用方默认拒绝。
func resolveSymlinkTargetStrict(p string) (string, error) {
	cur := filepath.Clean(p)
	if !filepath.IsAbs(cur) {
		abs, err := filepath.Abs(cur)
		if err != nil {
			return "", err
		}
		cur = filepath.Clean(abs)
	}
	const maxSymlinkHops = 40
	for hops := 0; hops <= maxSymlinkHops; hops++ {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(resolved), nil
		}
		expanded, didExpand, err := expandFirstExistingSymlink(cur)
		if err != nil {
			return "", err
		}
		if !didExpand {
			return cur, nil
		}
		cur = expanded
	}
	return "", errors.New("symlink loop detected")
}

func expandFirstExistingSymlink(absClean string) (string, bool, error) {
	vol := filepath.VolumeName(absClean)
	sep := string(filepath.Separator)
	trimmed := strings.TrimPrefix(strings.TrimPrefix(absClean, vol), sep)
	if trimmed == "" {
		return absClean, false, nil
	}
	parts := strings.Split(trimmed, sep)
	cur := vol + sep
	for i, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return absClean, false, nil
			}
			return "", false, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		linkTarget, err := os.Readlink(cur)
		if err != nil {
			return "", false, err
		}
		resolved := filepath.Clean(linkTarget)
		if !filepath.IsAbs(linkTarget) {
			resolved = filepath.Clean(filepath.Join(filepath.Dir(cur), linkTarget))
		}
		if i+1 < len(parts) {
			resolved = filepath.Clean(filepath.Join(append([]string{resolved}, parts[i+1:]...)...))
		}
		return resolved, true, nil
	}
	return absClean, false, nil
}
