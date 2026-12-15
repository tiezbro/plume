// workspace_guard.go 实现工作区读写路径边界守卫、软链逃逸检测、受保护路径审批、FileStamp 计算与目录 stat/list 辅助。
package capimpl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/plugin/host/capgate"
)

type fileStatResult struct {
	Path          string `json:"path"`
	Exists        bool   `json:"exists"`
	IsDir         bool   `json:"isDir,omitempty"`
	Size          int64  `json:"size,omitempty"`
	MtimeUnixNano int64  `json:"mtimeUnixNano,omitempty"`
}

type listEntry struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	IsDir         bool   `json:"isDir"`
	Size          int64  `json:"size,omitempty"`
	MtimeUnixNano int64  `json:"mtimeUnixNano,omitempty"`
}

type writeTargetInfo struct {
	abs              string
	effectiveDataDir string
	inDataDir        bool
	inScratch        bool
	mustAskHuman     bool
	isSensitive      bool
}

func (r *Router) validateReadTarget(scope workspace.Scope, rawPath string) (string, error) {
	if _, escaped := workspace.CheckSymlinkWriteEscape(scope, rawPath); escaped {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "symlink escapes workspace boundary")
	}
	abs := workspace.ExpandAndAbs(scope.CWD, rawPath)
	if abs == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid workspace path")
	}
	if workspace.IsSecretPath(abs) || workspace.IsDataDirSecretPath(scope.DataDir, abs) || workspace.IsDataDirSecretPath(r.dataDir, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "reading secret path is forbidden")
	}
	if workspace.IsScratchPath(scope.ScratchDirs, abs) {
		return abs, nil
	}
	if workspace.IsDataDirPath(scope.DataDir, abs) || workspace.IsDataDirPath(r.dataDir, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "reading Plume data directory is forbidden")
	}
	if !isWithinReadBoundary(scope, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "path is outside workspace read boundary")
	}
	return abs, nil
}

func isWithinReadBoundary(scope workspace.Scope, abs string) bool {
	if scope.CWD != "" && workspace.WithinOrIs(scope.CWD, abs) {
		return true
	}
	for _, extra := range scope.ExtraRoots {
		if extra != "" && workspace.WithinOrIs(extra, abs) {
			return true
		}
	}
	return workspace.IsAllowedReadPath(scope.AllowedPaths, abs)
}

func (r *Router) validateWriteTarget(scope workspace.Scope, rawPath string) (writeTargetInfo, error) {
	if _, escaped := workspace.CheckSymlinkWriteEscape(scope, rawPath); escaped {
		return writeTargetInfo{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "symlink escapes workspace boundary")
	}
	lexical := lexicalTargetPath(scope.CWD, rawPath)
	if err := capgate.RejectSymlinkNode(lexical); err != nil {
		return writeTargetInfo{}, err
	}
	abs := workspace.ExpandAndAbs(scope.CWD, rawPath)
	if abs == "" {
		return writeTargetInfo{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid workspace path")
	}
	if err := capgate.RejectSymlinkNode(abs); err != nil {
		return writeTargetInfo{}, err
	}
	effectiveDataDir := firstNonEmpty(scope.DataDir, r.dataDir)
	inScratch := workspace.IsScratchPath(scope.ScratchDirs, abs)
	inDataDir := !inScratch && (workspace.IsDataDirPath(scope.DataDir, abs) || workspace.IsDataDirPath(r.dataDir, abs))

	roots := make([]string, 0, 3+len(scope.ScratchDirs))
	if scope.CWD != "" {
		roots = append(roots, scope.CWD)
	}
	if scope.DataDir != "" {
		roots = append(roots, scope.DataDir)
	}
	if r.dataDir != "" {
		roots = append(roots, r.dataDir)
	}
	roots = append(roots, scope.ScratchDirs...)
	if err := rejectSymlinkSegmentsWithinRoots(roots, lexical); err != nil {
		return writeTargetInfo{}, err
	}

	wDec := workspace.CheckWrite(scope, rawPath)
	if wDec.SymlinkEscape {
		return writeTargetInfo{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "symlink escapes workspace boundary")
	}
	if !inScratch && !inDataDir {
		if scope.CWD == "" || !workspace.WithinOrIs(scope.CWD, abs) {
			return writeTargetInfo{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "path is outside workspace write boundary")
		}
	}
	return writeTargetInfo{
		abs:              abs,
		effectiveDataDir: effectiveDataDir,
		inDataDir:        inDataDir,
		inScratch:        inScratch,
		mustAskHuman:     !inScratch && (wDec.IsSecret || wDec.MustAskHuman),
		isSensitive:      !inScratch && (wDec.IsSecret || wDec.IsSensitiveWrite),
	}, nil
}

func (r *Router) approveFileCommit(ctx context.Context, tc *agent.ToolContext, caller capgate.CallerIdentity, engineID string, target writeTargetInfo, content string) error {
	perm := agent.NormalizePermissionMode(tc.Permission)
	needProtectedAsk := target.inDataDir || target.mustAskHuman || (target.isSensitive && perm != agent.PermissionFull)
	if needProtectedAsk {
		if !isSafePluginID(caller.PluginID) {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
		}
		reason := "插件请求写入受保护文件"
		if target.inDataDir {
			reason = "插件请求写入 Plume 数据目录，必须人工确认"
		}
		approved, err := tc.Approve(ctx, agent.ApprovalRequest{
			ToolName:     string(pluginapi.CapWorkspaceFileWrite),
			Title:        "确认写入受保护文件",
			Summary:      workspace.DisplayPath(tc.Scope.CWD, target.abs),
			Reason:       reason,
			Detail:       target.abs,
			DiffPath:     target.abs,
			DiffNew:      content,
			Plugin:       agent.FormatPluginGrantNamespace(caller.PluginID, engineID),
			AllowAlways:  false,
			MustAskHuman: target.mustAskHuman || target.inDataDir,
		})
		if err != nil {
			return mapApproveError(ctx, err)
		}
		if !approved {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "write to protected path denied by user")
		}
		return nil
	}
	if !target.inScratch && agent.NormalizePermissionMode(tc.Permission) == agent.PermissionAsk {
		if !isSafePluginID(caller.PluginID) {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
		}
		allowAlways := !caller.StewardActive
		subject := ""
		if allowAlways {
			subject = "write:" + target.abs
		}
		approved, err := tc.Approve(ctx, agent.ApprovalRequest{
			ToolName:    string(pluginapi.CapWorkspaceFileWrite),
			Title:       "确认写入工作区文件",
			Summary:     workspace.DisplayPath(tc.Scope.CWD, target.abs),
			Reason:      "当前会话处于请求批准模式",
			Detail:      target.abs,
			DiffPath:    target.abs,
			DiffNew:     content,
			Subject:     subject,
			Plugin:      agent.FormatPluginGrantNamespace(caller.PluginID, engineID),
			AllowAlways: allowAlways,
		})
		if err != nil {
			return mapApproveError(ctx, err)
		}
		if !approved {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "write denied by user")
		}
	}
	return nil
}

func readWorkspaceFile(abs string) (json.RawMessage, error) {
	content, stamp, err := readFileAndStamp(abs)
	if err != nil {
		return nil, err
	}
	if !stamp.Exists {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "workspace file not found")
	}
	return marshalJSON(FileReadResult{Path: abs, Content: content, Stamp: stamp})
}

func statWorkspacePath(abs string) (json.RawMessage, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return marshalJSON(fileStatResult{Path: abs, Exists: false})
		}
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "stat failed: "+err.Error())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "refusing symlink target")
	}
	return marshalJSON(fileStatResult{
		Path:          abs,
		Exists:        true,
		IsDir:         info.IsDir(),
		Size:          info.Size(),
		MtimeUnixNano: info.ModTime().UnixNano(),
	})
}

func listWorkspaceDir(scope workspace.Scope, routerDataDir, abs string) (json.RawMessage, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "workspace directory not found")
		}
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "stat directory failed: "+err.Error())
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "path is not a regular directory")
	}
	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "read directory failed: "+err.Error())
	}
	items := make([]listEntry, 0, min(len(dirEntries), maxWorkspaceListItems))
	for _, de := range dirEntries {
		if len(items) >= maxWorkspaceListItems {
			break
		}
		child := filepath.Join(abs, de.Name())
		if de.Type()&os.ModeSymlink != 0 {
			continue
		}
		if workspace.IsSecretPath(child) || workspace.IsDataDirPath(scope.DataDir, child) || workspace.IsDataDirPath(routerDataDir, child) {
			continue
		}
		entry := listEntry{Name: de.Name(), Path: child, IsDir: de.IsDir()}
		if fi, iErr := de.Info(); iErr == nil {
			entry.Size = fi.Size()
			entry.MtimeUnixNano = fi.ModTime().UnixNano()
		}
		items = append(items, entry)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return marshalJSON(map[string]any{"path": abs, "entries": items})
}

func readFileAndStamp(abs string) (string, FileStamp, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", FileStamp{Path: abs, Exists: false}, nil
		}
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeHandlerError, "stat file failed: "+err.Error())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "refusing symlink target")
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "path is not a regular file")
	}
	if info.Size() > maxWorkspaceReadBytes {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "file exceeds 2 MiB read limit")
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeHandlerError, "open file failed: "+err.Error())
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxWorkspaceReadBytes+1))
	if err != nil {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeHandlerError, "read file failed: "+err.Error())
	}
	if int64(len(raw)) > maxWorkspaceReadBytes {
		return "", FileStamp{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "file exceeds 2 MiB read limit")
	}
	sum := sha256.Sum256(raw)
	return string(raw), FileStamp{
		Path:          abs,
		Exists:        true,
		MtimeUnixNano: info.ModTime().UnixNano(),
		Size:          info.Size(),
		SHA256:        hex.EncodeToString(sum[:]),
	}, nil
}

func computeFileStamp(abs string) (FileStamp, error) {
	_, stamp, err := readFileAndStamp(abs)
	return stamp, err
}

func verifyCommitStamp(scopeCWD string, cur FileStamp, expected *FileStamp, create bool) bool {
	if expected == nil {
		return create && !cur.Exists
	}
	wantExists := expected.Exists || expected.SHA256 != "" || expected.MtimeUnixNano != 0 || expected.Size > 0
	if cur.Exists != wantExists {
		return false
	}
	if expected.Path != "" {
		expCanon := workspace.ExpandAndAbs(scopeCWD, expected.Path)
		if !workspace.SameFilePath(expCanon, workspace.Canonical(cur.Path)) {
			return false
		}
	}
	if !cur.Exists {
		return true
	}
	return cur.MtimeUnixNano == expected.MtimeUnixNano && cur.Size == expected.Size && cur.SHA256 == expected.SHA256
}

func lexicalTargetPath(cwd, raw string) string {
	p := strings.TrimSpace(workspace.NormalizeWindowsPath(raw, runtime.GOOS))
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[1:])
		}
	}
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

func rejectSymlinkSegmentsWithinRoots(roots []string, lexical string) error {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		canonRoot := workspace.Canonical(root)
		for _, base := range []string{filepath.Clean(root), canonRoot} {
			rel, err := filepath.Rel(base, lexical)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				continue
			}
			cur := canonRoot
			for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
				if seg == "" || seg == "." {
					continue
				}
				cur = filepath.Join(cur, seg)
				if err := capgate.RejectSymlinkNode(cur); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return nil
}
