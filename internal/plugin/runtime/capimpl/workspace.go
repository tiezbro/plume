// workspace.go 实现工作区只读访问（read/stat/list）与 FileStamp 两阶段乐观 CAS 提交（file_read_lock / file_commit）。
package capimpl

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/plugin/host/capgate"
)

const (
	maxWorkspaceReadBytes  int64 = 2 * 1024 * 1024 // 单次读取上限 2 MiB
	maxWorkspaceWriteBytes       = 4 * 1024 * 1024 // 单次 CAS 写入上限 4 MiB
	maxWorkspaceListItems        = 1000
)

// FileStamp 描述工作区文件乐观 CAS 提交使用的磁盘版本戳（path + exists + mtime + size + sha256）。
type FileStamp struct {
	Path          string `json:"path,omitempty"`
	Exists        bool   `json:"exists"`
	MtimeUnixNano int64  `json:"mtimeUnixNano"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
}

// FileReadResult 是 workspace.read 与 workspace.file_read_lock 的统一返回载荷。
type FileReadResult struct {
	Path    string    `json:"path"`
	Content string    `json:"content"`
	Stamp   FileStamp `json:"stamp"`
}

// FileCommitRequest 描述基于 FileStamp 的两阶段乐观 CAS 提交请求。
type FileCommitRequest struct {
	Path          string     `json:"path"`
	Content       string     `json:"content"`
	ExpectedStamp *FileStamp `json:"expectedStamp,omitempty"`
	Create        bool       `json:"create,omitempty"`
}

// FileCommitResult 是 workspace.file_commit 成功落盘后的最新文件版本戳。
type FileCommitResult struct {
	Path  string    `json:"path"`
	Stamp FileStamp `json:"stamp"`
}

func (r *Router) requireToolContext(callID string) (*agent.ToolContext, error) {
	tc, ok := r.LookupCall(callID)
	if !ok || tc == nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing active tool context for callId")
	}
	return tc, nil
}

func (r *Router) handleWorkspaceRead(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	tc := binding.ToolCtx
	var in struct {
		Path string `json:"path"`
	}
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "read"
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" {
		if action == "list" && tc.Scope.CWD != "" {
			rawPath = tc.Scope.CWD
		} else {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.read requires path")
		}
	}
	abs, err := r.validateReadTarget(tc.Scope, rawPath)
	if err != nil {
		return nil, err
	}
	switch action {
	case "read":
		return readWorkspaceFile(abs)
	case "stat":
		return statWorkspacePath(abs)
	case "list":
		return listWorkspaceDir(tc.Scope, r.dataDir, abs)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown workspace.read action %q", action))
	}
}

func (r *Router) handleWorkspaceFileReadLock(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	tc := binding.ToolCtx
	var in struct {
		Path string `json:"path"`
	}
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.file_read_lock requires path")
	}
	target, err := r.validateWriteTarget(tc.Scope, rawPath)
	if err != nil {
		return nil, err
	}
	if target.inDataDir || target.isSensitive {
		if !isSafePluginID(req.Caller.PluginID) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
		}
		tcCopy := cloneToolContextForRequest(tc, req.CallID, "")
		approved, aErr := tcCopy.Approve(ctx, agent.ApprovalRequest{
			ToolName:     string(pluginapi.CapWorkspaceFileLock),
			Title:        "确认读取受保护文件",
			Summary:      workspace.DisplayPath(tc.Scope.CWD, target.abs),
			Reason:       "插件请求锁定并读取受保护路径",
			Detail:       target.abs,
			Plugin:       agent.FormatPluginGrantNamespace(req.Caller.PluginID, binding.EngineID),
			AllowAlways:  false,
			MustAskHuman: true,
		})
		if aErr != nil {
			return nil, mapApproveError(ctx, aErr)
		}
		if !approved {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "read lock on protected path denied by user")
		}
	}
	content, stamp, err := readFileAndStamp(target.abs)
	if err != nil {
		return nil, err
	}
	return marshalJSON(FileReadResult{Path: target.abs, Content: content, Stamp: stamp})
}

func (r *Router) handleWorkspaceFileCommit(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	tc := cloneToolContextForRequest(binding.ToolCtx, req.CallID, "")
	var in FileCommitRequest
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	rawPath := strings.TrimSpace(in.Path)
	if rawPath == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.file_commit requires path")
	}
	if len(in.Content) > maxWorkspaceWriteBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "file_commit content exceeds 4 MiB limit")
	}
	if in.ExpectedStamp == nil && !in.Create {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "file_commit requires expectedStamp or create=true")
	}
	target, err := r.validateWriteTarget(tc.Scope, rawPath)
	if err != nil {
		return nil, err
	}
	if tc.EffectiveReadOnly {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "workspace is read-only")
	}
	if err := r.approveFileCommit(ctx, tc, req.Caller, binding.EngineID, target, in.Content); err != nil {
		return nil, err
	}

	unlock := r.lockFile(target.abs)
	defer unlock()

	// 持短锁后复核路径归属与软链状态，封堵审批等待期间的 TOCTOU 替换攻击。
	recheck, err := r.validateWriteTarget(tc.Scope, rawPath)
	if err != nil {
		return nil, err
	}
	if !workspace.SameFilePath(recheck.abs, target.abs) {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "target path changed during approval")
	}
	if tc.EffectiveReadOnly {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "workspace is read-only")
	}

	curStamp, err := computeFileStamp(target.abs)
	if err != nil {
		return nil, err
	}
	if !verifyCommitStamp(tc.Scope.CWD, curStamp, in.ExpectedStamp, in.Create) {
		return nil, pluginapi.NewError(pluginapi.CodeBusy, "file modified concurrently")
	}

	releaseFC, beforeSnap, beforeStat, preWarn, fcErr := tc.FileChanges.CaptureBeforeToolWrite(target.abs, target.effectiveDataDir)
	if fcErr != nil {
		return nil, pluginapi.NewError(pluginapi.CodeBusy, fcErr.Error())
	}
	defer releaseFC()

	if err := os.MkdirAll(filepath.Dir(target.abs), 0o755); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "create parent directory failed: "+err.Error())
	}
	perm := os.FileMode(0o644)
	if target.inDataDir || target.isSensitive {
		perm = 0o600
	}
	if info, serr := os.Lstat(target.abs); serr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "refusing to overwrite symlink")
		}
		perm = info.Mode().Perm()
	}
	if err := writeBytesAtomic(target.abs, []byte(in.Content), perm); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "commit write failed: "+err.Error())
	}
	tc.FileChanges.RecordAfterToolWrite(firstNonEmpty(tc.SessionID, req.SessionID), tc.Scope.CWD, target.abs, beforeSnap, beforeStat, in.Content, preWarn)

	newStamp, err := computeFileStamp(target.abs)
	if err != nil {
		return nil, err
	}
	return marshalJSON(FileCommitResult{Path: target.abs, Stamp: newStamp})
}
