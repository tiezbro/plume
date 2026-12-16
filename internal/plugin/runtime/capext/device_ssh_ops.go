// device_ssh_ops.go 实现 ops.ssh（CapSSH）受控能力网关、全部 20 项脱敏动作分发、租约准入/回滚与错误码映射。
// 核心入口为 registerSSHHandlers。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/redact"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/plugin/runtime/capimpl"
)

const (
	sshLeaseCleanupKey = "sshhost.lease"
	maxSSHImportRows   = 1000
)

type sshValidatable interface{ Validate() error }

type sshCapHandler struct {
	svc        *sshhost.Service
	regCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool
}

// sshErrGroups 按优先级将 sshhost 哨兵错误映射为 pluginapi.Code；
// 租约撤销/服务关闭必须排在审批拒绝之前，防止撤销联动拒绝被误判为普通权限拒绝。
var sshErrGroups = []struct {
	code pluginapi.Code
	errs []error
}{
	{pluginapi.CodeProcessExited, []error{sshhost.ErrLeaseRevoked, sshhost.ErrServiceClosed}},
	{pluginapi.CodePermissionDenied, []error{
		sshhost.ErrPathNotAuthorized, sshhost.ErrLeaseMismatch, sshhost.ErrInvalidLease,
		sshhost.ErrHostKeyMismatch, sshhost.ErrHostKeyUnknown, sshhost.ErrIdentityChanged,
		sshhost.ErrApprovalDenied, sshhost.ErrApprovalUnavailable,
	}},
	{pluginapi.CodeNotFound, []error{sshhost.ErrSessionNotFound, sshhost.ErrHostNotFound, sshhost.ErrTransferNotFound}},
	{pluginapi.CodeInvalidArgument, []error{
		sshhost.ErrInvalidArgument, sshhost.ErrInvalidHost, sshhost.ErrUnsafePath,
		sshhost.ErrFolderUploadBlocked, sshhost.ErrNonRegularUploadBlocked, sshhost.ErrNotEmptyDir,
		sshhost.ErrXLSXLimitExceeded, sshhost.ErrApprovalInvalid,
	}},
}

func registerSSHHandlers(r *capimpl.Router, deps Deps) {
	if r != nil {
		h := &sshCapHandler{svc: deps.SSHHost, regCleanup: deps.RegisterInstanceCleanup}
		registerAudited(r, deps, pluginapi.CapSSH, h.handle)
	}
}

func (h *sshCapHandler) handle(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if h.svc == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "ops.ssh host service unavailable")
	}
	lease := sshhost.Lease{PluginID: strings.TrimSpace(req.Caller.PluginID), InstanceGen: req.Caller.InstanceGen}.Normalized()
	if !lease.Valid() {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, sshhost.ErrInvalidLease.Error())
	}
	if h.svc.IsLeaseRevoked(lease) {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, sshhost.ErrLeaseRevoked.Error())
	}

	switch strings.TrimSpace(req.Action) {
	case pluginapi.SSHActionListHosts:
		return h.listHosts(req.Payload)
	case pluginapi.SSHActionSaveHost:
		return runSSHResp(ctx, h, req.Payload, func(in pluginapi.SSHHostSaveRequest) (pluginapi.SSHHostView, error) {
			pub, err := h.svc.Store().Upsert(sshhost.HostInput{
				ID: in.ID, Name: in.Name, Group: in.Group, Address: in.Address, Port: in.Port, User: in.User,
				AuthType: in.AuthType, Password: in.Password, KeyPath: in.KeyPath, Passphrase: in.Passphrase,
				ProxyJump: in.ProxyJump, Tags: in.Tags, Favorite: in.Favorite, Notes: in.Notes,
			})
			return publicHostToView(pub), err
		})
	case pluginapi.SSHActionRemoveHost:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHHostRemoveRequest) error {
			h.svc.DisconnectByHostID(lease, in.HostID)
			return h.svc.Store().Delete(in.HostID)
		})
	case pluginapi.SSHActionToggleFavorite:
		return runSSHResp(ctx, h, req.Payload, func(in pluginapi.SSHHostFavoriteRequest) (pluginapi.SSHHostView, error) {
			pub, err := h.svc.Store().ToggleFavorite(in.HostID)
			return publicHostToView(pub), err
		})
	case pluginapi.SSHActionImportHosts:
		return h.importHosts(ctx, lease, req.Payload)
	case pluginapi.SSHActionListLocalConfig:
		return h.listLocalConfig(ctx)
	case pluginapi.SSHActionTestHost:
		return h.testHost(ctx, lease, req.Payload)
	case pluginapi.SSHActionTrustHostKey:
		return h.trustHostKey(ctx, req.Payload)
	case pluginapi.SSHActionConnect:
		return h.connect(ctx, lease, req.Payload)
	case pluginapi.SSHActionDisconnect:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHDisconnectRequest) error { return h.svc.Disconnect(lease, in.ConnectionID) })
	case pluginapi.SSHActionListSessions:
		return h.listSessions(ctx, lease)
	case pluginapi.SSHActionRun:
		return h.run(ctx, lease, req)
	case pluginapi.SSHActionListApprovals:
		return h.listApprovals(ctx, lease)
	case pluginapi.SSHActionResolveApproval:
		return h.resolveApproval(ctx, lease, req.Payload)
	case pluginapi.SSHActionListFiles:
		return h.listFiles(ctx, lease, req.Payload)
	case pluginapi.SSHActionUpload:
		return h.transfer(ctx, lease, req.Payload, true)
	case pluginapi.SSHActionDownload:
		return h.transfer(ctx, lease, req.Payload, false)
	case pluginapi.SSHActionListTransfers:
		return h.listTransfers(lease, req.Payload)
	case pluginapi.SSHActionCancelTransfer:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHCancelTransferRequest) error { return h.svc.CancelTransfer(lease, in.TransferID) })
	case pluginapi.SSHActionRename:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHRenameRequest) error {
			return h.svc.SFTPRename(ctx, lease, in.ConnectionID, in.OldPath, in.NewPath)
		})
	case pluginapi.SSHActionDelete:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHDeleteRequest) error {
			return h.svc.SFTPDelete(ctx, lease, in.ConnectionID, in.RemotePath, in.IsDir)
		})
	case pluginapi.SSHActionMkdir:
		return runSSHOK(ctx, h, req.Payload, func(in pluginapi.SSHMkdirRequest) error {
			return h.svc.SFTPMkdir(ctx, lease, in.ConnectionID, in.RemotePath)
		})
	case pluginapi.SSHActionSetMetricsActive:
		return h.setMetricsActive(ctx, lease, req.Payload)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unsupported ops.ssh action %q", req.Action))
	}
}

// runStateful 在有状态操作前预登记 sshhost.lease 清理闭包，并在完成后复检回滚，防止插件停用/重启遗留连接或传输。
func (h *sshCapHandler) runStateful(lease sshhost.Lease, fn func() (json.RawMessage, error)) (json.RawMessage, error) {
	if h.svc.IsLeaseRevoked(lease) {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, sshhost.ErrLeaseRevoked.Error())
	}
	var cleanup func()
	if lease.InstanceGen > 0 && h.regCleanup != nil {
		cleanup = func() { h.svc.RevokeLease(lease) }
		if !h.regCleanup(lease.PluginID, lease.InstanceGen, sshLeaseCleanupKey, cleanup) {
			h.svc.RevokeLease(lease)
			return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
		}
	}
	res, err := fn()
	if err != nil {
		return nil, err
	}
	if cleanup != nil && !h.regCleanup(lease.PluginID, lease.InstanceGen, sshLeaseCleanupKey, cleanup) {
		// 操作在途期间若实例租约恰被撤销，立即回滚回收刚创建的连接、传输或指标目标。
		h.svc.RevokeLease(lease)
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
	}
	return res, nil
}

func (h *sshCapHandler) listHosts(raw json.RawMessage) (json.RawMessage, error) {
	return withSSHReq(raw, func(in pluginapi.SSHHostListRequest) (json.RawMessage, error) {
		limit, offset, err := clampPage(in.Limit, in.Offset, pluginapi.MaxViewListLimit, pluginapi.MaxViewListLimit)
		if err != nil {
			return nil, err
		}
		all := h.svc.Store().ListPublic(in.Group, in.Query)
		items := mapSSHSlice(slicePage(all, offset, limit), publicHostToView)
		return marshalValidatedSSH(pluginapi.SSHHostListResponse{
			Items: items, Groups: capSlice(h.svc.Store().Groups(), pluginapi.MaxViewListLimit),
			Total: len(all), Offset: offset, Limit: limit, HasMore: offset+len(items) < len(all),
			RecoveredNotice: h.svc.Store().RecoveredNotice(),
		})
	})
}

func (h *sshCapHandler) importHosts(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return runStatefulReq(h, lease, raw, func(in pluginapi.SSHHostImportRequest) (json.RawMessage, error) {
		if in.FilePath != "" && len(in.Rows) > 0 {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "import_hosts accepts either filePath or rows, not both")
		}
		if in.FilePath != "" {
			preview, err := h.svc.PreviewXLSXFromFile(lease, in.FilePath)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			resp := publicPreviewToResp(preview)
			if in.Commit {
				res, err := h.svc.ImportXLSXFromFile(lease, in.FilePath, in.SelectedRowNums)
				if err != nil {
					return nil, h.mapErr(ctx, err)
				}
				resp.Imported, resp.Skipped = res.Imported, res.Skipped
			}
			return marshalValidatedSSH(resp)
		}
		inputs := mapSSHSlice(in.Rows, func(r pluginapi.SSHHostImportRow) sshhost.HostInput {
			return sshhost.HostInput{
				Name: r.Name, Address: r.Address, Port: r.Port, User: r.User, AuthType: r.AuthType,
				Password: r.Password, KeyPath: r.KeyPath, ProxyJump: r.ProxyJump, Group: r.Group, Tags: r.Tags, Notes: r.Notes,
			}
		})
		resp := publicPreviewToResp(h.svc.PreviewStructuredInputs(inputs))
		if in.Commit {
			res, err := h.svc.ImportStructuredRowsSelected(lease, inputs, in.SelectedRowNums)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			resp.Imported, resp.Skipped = res.Imported, res.Skipped
		}
		return marshalValidatedSSH(resp)
	})
}

func (h *sshCapHandler) trustHostKey(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	return runSSHOK(ctx, h, raw, func(in pluginapi.SSHTrustHostKeyRequest) error {
		if in.HostID != "" {
			pub, ok := h.svc.Store().GetPublic(in.HostID)
			if !ok {
				return sshhost.ErrHostNotFound
			}
			if !strings.EqualFold(pub.Endpoint(), strings.TrimSpace(in.Addr)) {
				return pluginapi.NewError(pluginapi.CodeInvalidArgument, "hostId endpoint does not match addr")
			}
		}
		if in.Replace {
			return h.svc.Store().TrustHostKey(in.Addr, in.KeyType, in.Fingerprint)
		}
		// 默认使用 TrustHostKeyIfAbsent 防止 TOFU 确认链路中的并发指纹覆写。
		return h.svc.Store().TrustHostKeyIfAbsent(in.Addr, in.KeyType, in.Fingerprint)
	})
}

func (h *sshCapHandler) listLocalConfig(ctx context.Context) (json.RawMessage, error) {
	raw, err := h.svc.ListLocalConfig()
	if err != nil {
		return nil, h.mapErr(ctx, err)
	}
	items := make([]pluginapi.SSHLocalConfigHost, 0, len(raw))
	for _, item := range capSlice(raw, pluginapi.MaxViewListLimit) {
		v := pluginapi.SSHLocalConfigHost{
			Alias: clampSSHDisp(item.Alias, 256), HostName: clampSSHDisp(item.HostName, 256), Port: item.Port,
			User: clampSSHDisp(item.User, 128), IdentityFile: item.IdentityFile, ProxyJump: clampSSHDisp(item.ProxyJump, 256),
			Duplicate: item.Duplicate,
		}
		if v.Validate() == nil {
			items = append(items, v)
		}
	}
	return marshalValidatedSSH(pluginapi.SSHLocalConfigListResponse{Hosts: items})
}

func (h *sshCapHandler) testHost(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return runSSHResp(ctx, h, raw, func(in pluginapi.SSHTestHostRequest) (pluginapi.SSHTestHostResponse, error) {
		res, err := h.svc.TestHost(ctx, lease, sshhost.TestHostInput{
			HostID: in.HostID, Address: in.Address, Port: in.Port, User: in.User, AuthType: in.AuthType,
			Password: in.Password, KeyPath: in.KeyPath, Passphrase: in.Passphrase, ProxyJump: in.ProxyJump,
		})
		if err != nil {
			return pluginapi.SSHTestHostResponse{}, err
		}
		return pluginapi.SSHTestHostResponse{
			OK: res.OK, LatencyMs: max(0, res.LatencyMs), Message: clampSSHDisp(res.Message, 512),
			HostKeyUnknown: res.HostKeyUnknown, HostKeyMismatch: res.HostKeyMismatch,
			ExpectedFingerprint: clampSSHDisp(res.ExpectedFingerprint, 256),
			Addr:                res.Addr, KeyType: clampSSHDisp(res.KeyType, 64), Fingerprint: clampSSHDisp(res.Fingerprint, 256),
		}, nil
	})
}

func (h *sshCapHandler) connect(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return runStatefulReq(h, lease, raw, func(in pluginapi.SSHConnectRequest) (json.RawMessage, error) {
		ls, err := h.svc.Connect(ctx, lease, in.HostID, sshhost.ConnectOptions{Cols: in.Cols, Rows: in.Rows})
		if err != nil {
			var unk *sshhost.HostKeyUnknownError
			if errors.As(err, &unk) && unk != nil {
				return marshalValidatedSSH(pluginapi.SSHConnectResponse{
					HostKeyUnknown: true, Addr: unk.Addr, KeyType: unk.KeyType, Fingerprint: unk.Fingerprint,
				})
			}
			return nil, h.mapErr(ctx, err)
		}
		return marshalValidatedSSH(pluginapi.SSHConnectResponse{Session: sessionSnapToRef(ls.Snapshot())})
	})
}

func (h *sshCapHandler) listSessions(ctx context.Context, lease sshhost.Lease) (json.RawMessage, error) {
	snaps, err := h.svc.ListSessions(lease)
	if err != nil {
		return nil, h.mapErr(ctx, err)
	}
	return marshalValidatedSSH(pluginapi.SSHSessionListResponse{
		Sessions: mapSSHSlice(capSlice(snaps, pluginapi.MaxViewListLimit), sessionSnapToRef),
	})
}

func (h *sshCapHandler) run(ctx context.Context, lease sshhost.Lease, req capgate.Request) (json.RawMessage, error) {
	return runStatefulReq(h, lease, req.Payload, func(in pluginapi.SSHRunRequest) (json.RawMessage, error) {
		res, err := h.svc.RunCommand(ctx, sshhost.RunCommandRequest{
			Lease: lease, CallID: pickFirst(in.CallID, req.CallID), SessionID: strings.TrimSpace(req.SessionID),
			ConnectionID: in.ConnectionID, Command: in.Command, Timeout: time.Duration(in.TimeoutSec) * time.Second,
		})
		prop, _ := sanitizeSSHOutput(res.ProposedCommand, pluginapi.MaxViewTextBytes)
		resp := pluginapi.SSHRunResponse{
			ConnectionID: pickFirst(res.ConnectionID, in.ConnectionID), HostName: res.HostName,
			User: res.User, Addr: res.Addr, ProposedCommand: prop, DurationMs: max(0, res.DurationMS),
		}
		if err != nil {
			if errors.Is(err, sshhost.ErrLeaseRevoked) || errors.Is(err, sshhost.ErrServiceClosed) {
				return nil, h.mapErr(ctx, err)
			}
			if errors.Is(err, sshhost.ErrApprovalDenied) {
				resp.Denied = true
				resp.DenyReason = clampSSHDisp(pickFirst(res.Error, err.Error()), 256)
				return marshalValidatedSSH(resp)
			}
			return nil, h.mapErr(ctx, err)
		}
		resp.ExecutedCommand, _ = sanitizeSSHOutput(res.ExecutedCommand, pluginapi.MaxViewTextBytes)
		var cut bool
		resp.Output, cut = sanitizeSSHOutput(res.Output, pluginapi.MaxViewTextBytes)
		resp.ExitCode = res.ExitCode
		resp.Unknown, resp.Truncated = res.Unknown || cut, res.Truncated || cut
		resp.UnknownWhy = clampSSHDisp(res.UnknownWhy, 64)
		if cut && resp.UnknownWhy == "" {
			resp.UnknownWhy = "output_limit"
		}
		return marshalValidatedSSH(resp)
	})
}

func (h *sshCapHandler) listApprovals(ctx context.Context, lease sshhost.Lease) (json.RawMessage, error) {
	pending, err := h.svc.PendingApprovals(lease)
	if err != nil {
		return nil, h.mapErr(ctx, err)
	}
	items := mapSSHSlice(capSlice(pending, pluginapi.MaxViewListLimit), func(a sshhost.ApprovalRequest) pluginapi.SSHApprovalView {
		return pluginapi.SSHApprovalView{
			ApprovalID: a.ApprovalID, CallID: a.CallID, SessionID: a.SessionID, ConnectionID: a.ConnectionID,
			HostID: a.HostID, HostName: a.HostName, User: a.User, Addr: a.Addr,
			Fingerprint: a.Fingerprint, Command: a.ProposedCommand, CreatedAt: max(0, a.CreatedAt),
		}
	})
	return marshalValidatedSSH(pluginapi.SSHApprovalListResponse{Approvals: items})
}

func (h *sshCapHandler) resolveApproval(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return withSSHReq(raw, func(in pluginapi.SSHApprovalResolveRequest) (json.RawMessage, error) {
		ok, err := h.svc.ResolveApprovalForLease(lease, in.ApprovalID, sshhost.ApprovalDecision{
			Approved: in.Approved, EditedCommand: in.EditedCommand, RejectReason: in.RejectReason,
		})
		if err != nil {
			return nil, h.mapErr(ctx, err)
		}
		if !ok {
			return nil, pluginapi.NewError(pluginapi.CodeNotFound, "ssh approval not found")
		}
		return json.RawMessage(`{"ok":true,"resolved":true}`), nil
	})
}

func (h *sshCapHandler) listFiles(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return withSSHReq(raw, func(in pluginapi.SSHFileListRequest) (json.RawMessage, error) {
		limit, offset, err := clampPage(in.Limit, in.Offset, pluginapi.MaxViewListLimit, pluginapi.MaxViewListLimit)
		if err != nil {
			return nil, err
		}
		dir, homeDir := strings.TrimSpace(in.Path), ""
		if dir == "" {
			if homeDir, err = h.svc.SFTPHomeDir(ctx, lease, in.ConnectionID); err != nil {
				return nil, h.mapErr(ctx, err)
			}
			dir = pickFirst(homeDir, "/")
		}
		rawEntries, err := h.svc.SFTPListDir(ctx, lease, in.ConnectionID, dir)
		if err != nil {
			return nil, h.mapErr(ctx, err)
		}
		all := make([]pluginapi.SSHFileEntry, 0, len(rawEntries))
		for _, e := range rawEntries {
			var modUnix int64
			if !e.ModTime.IsZero() {
				modUnix = max(int64(0), e.ModTime.Unix())
			}
			item := pluginapi.SSHFileEntry{Name: e.Name, Path: e.Path, Size: e.Size, IsDir: e.IsDir, Mode: e.Mode, ModTimeUnix: modUnix}
			if item.Validate() == nil {
				all = append(all, item)
			}
		}
		page := slicePage(all, offset, limit)
		return marshalValidatedSSH(pluginapi.SSHFileListResponse{
			ConnectionID: in.ConnectionID, Path: dir, HomeDir: homeDir, Items: page,
			Total: len(all), Offset: offset, Limit: limit, HasMore: offset+len(page) < len(all),
		})
	})
}

func (h *sshCapHandler) transfer(ctx context.Context, lease sshhost.Lease, raw json.RawMessage, isUpload bool) (json.RawMessage, error) {
	finish := func(wait bool, start func(context.Context) (sshhost.TransferSnapshot, error)) (json.RawMessage, error) {
		return h.runStateful(lease, func() (json.RawMessage, error) {
			startCtx := ctx
			if !wait {
				// 异步 SFTP 传输在单次 RPC 返回后继续运行，须剥离请求取消信号，由 CancelTransfer/Disconnect/RevokeLease 控制生命周期。
				startCtx = context.WithoutCancel(ctx)
			}
			snap, err := start(startCtx)
			if err != nil {
				return nil, h.mapErr(ctx, err)
			}
			if wait {
				if snap, err = h.svc.WaitTransfer(ctx, snap.TransferID); err != nil {
					return nil, h.mapErr(ctx, err)
				}
			}
			return marshalValidatedSSH(transferSnapToView(snap))
		})
	}
	if isUpload {
		return withSSHReq(raw, func(in pluginapi.SSHUploadRequest) (json.RawMessage, error) {
			return finish(in.Wait, func(startCtx context.Context) (sshhost.TransferSnapshot, error) {
				return h.svc.StartUpload(startCtx, lease, in.ConnectionID, in.LocalPath, in.RemoteDir, nil)
			})
		})
	}
	return withSSHReq(raw, func(in pluginapi.SSHDownloadRequest) (json.RawMessage, error) {
		return finish(in.Wait, func(startCtx context.Context) (sshhost.TransferSnapshot, error) {
			return h.svc.StartDownload(startCtx, lease, in.ConnectionID, in.RemotePath, in.LocalDir, nil)
		})
	})
}

func (h *sshCapHandler) listTransfers(lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return withSSHReq(raw, func(in pluginapi.SSHTransferListRequest) (json.RawMessage, error) {
		var snaps []sshhost.TransferSnapshot
		if in.TransferID != "" {
			if snap, ok := h.svc.GetTransfer(lease, in.TransferID); ok && (in.ConnectionID == "" || snap.ConnectionID == in.ConnectionID) {
				snaps = []sshhost.TransferSnapshot{snap}
			}
		} else {
			snaps = h.svc.ListTransfers(lease, in.ConnectionID)
			if len(snaps) > pluginapi.MaxViewListLimit {
				snaps = snaps[len(snaps)-pluginapi.MaxViewListLimit:]
			}
		}
		return marshalValidatedSSH(pluginapi.SSHTransferListResponse{Transfers: mapSSHSlice(snaps, transferSnapToView)})
	})
}

func (h *sshCapHandler) setMetricsActive(ctx context.Context, lease sshhost.Lease, raw json.RawMessage) (json.RawMessage, error) {
	return runStatefulReq(h, lease, raw, func(in pluginapi.SSHMetricsActiveRequest) (json.RawMessage, error) {
		if err := h.svc.SetMetricsActive(lease, in.Active, in.ConnectionID); err != nil {
			return nil, h.mapErr(ctx, err)
		}
		return MarshalJSON(map[string]any{"ok": true, "paused": h.svc.MetricsPaused()})
	})
}

func (h *sshCapHandler) mapErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	clean := func(s string) string {
		if h.svc != nil && h.svc.Store() != nil {
			s = h.svc.Store().RedactHostSecrets(s)
		}
		return redact.Text(s)
	}
	var apiErr *pluginapi.Error
	if errors.As(err, &apiErr) && apiErr != nil {
		return pluginapi.NewError(apiErr.Code, clean(apiErr.Message))
	}
	msg := clean(err.Error())
	for _, grp := range sshErrGroups {
		for _, target := range grp.errs {
			if errors.Is(err, target) {
				return pluginapi.NewError(grp.code, msg)
			}
		}
	}
	mapped := MapErr(ctx, err)
	if errors.As(mapped, &apiErr) && apiErr != nil {
		return pluginapi.NewError(apiErr.Code, clean(apiErr.Message))
	}
	return pluginapi.NewError(pluginapi.CodeHandlerError, clean(mapped.Error()))
}

func withSSHReq[T sshValidatable](raw json.RawMessage, fn func(T) (json.RawMessage, error)) (json.RawMessage, error) {
	var in T
	if err := DecodePayload(raw, &in); err != nil {
		return nil, err
	}
	if err := in.Validate(); err != nil {
		return nil, err
	}
	return fn(in)
}

func runStatefulReq[T sshValidatable](h *sshCapHandler, lease sshhost.Lease, raw json.RawMessage, fn func(T) (json.RawMessage, error)) (json.RawMessage, error) {
	return withSSHReq(raw, func(in T) (json.RawMessage, error) {
		return h.runStateful(lease, func() (json.RawMessage, error) { return fn(in) })
	})
}

func runSSHOK[T sshValidatable](ctx context.Context, h *sshCapHandler, raw json.RawMessage, fn func(T) error) (json.RawMessage, error) {
	return withSSHReq(raw, func(in T) (json.RawMessage, error) {
		if err := fn(in); err != nil {
			return nil, h.mapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	})
}

func runSSHResp[Req, Resp sshValidatable](ctx context.Context, h *sshCapHandler, raw json.RawMessage, fn func(Req) (Resp, error)) (json.RawMessage, error) {
	return withSSHReq(raw, func(in Req) (json.RawMessage, error) {
		resp, err := fn(in)
		if err != nil {
			return nil, h.mapErr(ctx, err)
		}
		return marshalValidatedSSH(resp)
	})
}

func marshalValidatedSSH(v sshValidatable) (json.RawMessage, error) {
	if err := v.Validate(); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "invalid ops.ssh response: "+err.Error())
	}
	return MarshalJSON(v)
}

func capSlice[T any](s []T, maxLen int) []T {
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

func mapSSHSlice[A, B any](src []A, fn func(A) B) []B {
	out := make([]B, len(src))
	for i, v := range src {
		out[i] = fn(v)
	}
	return out
}

func publicHostToView(pub sshhost.PublicHost) pluginapi.SSHHostView {
	return pluginapi.SSHHostView{
		ID: pub.ID, Name: pub.Name, Group: pub.Group, Address: pub.Address, Port: pub.Port, User: pub.User,
		AuthType: pub.AuthType, KeyPath: pub.KeyPath, HasPassphrase: pub.HasPassphrase, ProxyJump: pub.ProxyJump,
		HasPassword: pub.HasPassword, Tags: pub.Tags, Favorite: pub.Favorite,
		Notes: pub.Notes, LastConnectedAt: max(0, pub.LastConnectedAt), Fingerprint: pub.Fingerprint,
	}
}

func sessionSnapToRef(sp sshhost.SessionSnapshot) pluginapi.SSHConnectionRef {
	ref := pluginapi.SSHConnectionRef{
		ConnectionID: sp.ConnectionID, HostID: sp.HostID, HostName: sp.Name, Group: sp.Group,
		User: sp.User, Addr: sp.Addr, Fingerprint: sp.Fingerprint, Connected: sp.Connected, ConnectedAt: max(0, sp.ConnectedAt),
	}
	if sp.Metrics.UpdatedAt > 0 || sp.Metrics.Err != "" {
		ref.Metrics = &pluginapi.SSHMetricsSnapshot{
			CPUPercent: max(0.0, finiteFloat64(sp.Metrics.CPUPercent)), MemUsedBytes: sp.Metrics.MemUsedBytes,
			MemTotalBytes: sp.Metrics.MemTotalBytes, DiskUsedBytes: sp.Metrics.DiskUsedBytes,
			DiskTotalBytes: sp.Metrics.DiskTotalBytes, NetRxBps: max(0.0, finiteFloat64(sp.Metrics.NetRxBps)),
			NetTxBps: max(0.0, finiteFloat64(sp.Metrics.NetTxBps)), UpdatedAt: max(0, sp.Metrics.UpdatedAt),
			Err: clampSSHDisp(sp.Metrics.Err, 256),
		}
	}
	return ref
}

func transferSnapToView(sp sshhost.TransferSnapshot) pluginapi.SSHTransferView {
	return pluginapi.SSHTransferView{
		TransferID: sp.TransferID, ConnectionID: sp.ConnectionID, Direction: string(sp.Direction),
		RemotePath: sp.RemotePath, LocalPath: sp.LocalPath, BytesDone: max(0, sp.BytesDone),
		TotalBytes: max(0, sp.TotalBytes), State: string(sp.State),
		Error: clampSSHDisp(sp.Error, 256), UpdatedAtUnix: max(0, sp.UpdatedAtUnix),
	}
}

func publicPreviewToResp(p sshhost.PublicImportPreview) pluginapi.SSHHostImportResponse {
	rows := mapSSHSlice(capSlice(p.Rows, maxSSHImportRows), func(r sshhost.PublicImportRow) pluginapi.SSHHostImportResultRow {
		return sanitizeImportRow(pluginapi.SSHHostImportResultRow{
			RowNum: r.RowNum, Name: r.Name, Address: r.Address, Port: r.Port, User: r.User, Group: r.Group,
			Tags: r.Tags, Notes: r.Notes, HasFormula: r.HasFormula, Duplicate: r.Duplicate,
			Selectable: r.Selectable, Selected: r.Selected, Reason: r.Reason,
		})
	})
	return pluginapi.SSHHostImportResponse{
		Rows: rows, ValidCount: max(0, p.ValidCount), FormulaCount: max(0, p.FormulaCount),
		ErrorCount: max(0, p.ErrorCount), DuplicateCount: max(0, p.DuplicateCnt),
	}
}

func sanitizeImportRow(r pluginapi.SSHHostImportResultRow) pluginapi.SSHHostImportResultRow {
	r.RowNum, r.Reason = max(0, r.RowNum), clampSSHDisp(r.Reason, 256)
	r.Name, r.Address = clampSSHDisp(r.Name, 256), clampSSHDisp(r.Address, 256)
	r.User, r.Group = clampSSHDisp(r.User, 128), clampSSHDisp(r.Group, 256)
	r.Notes, _ = sanitizeSSHOutput(r.Notes, pluginapi.MaxViewTextBytes)
	if r.Port < 0 || r.Port > 65535 {
		r.Port = 0
	}
	var cleanTags []string
	for _, raw := range capSlice(r.Tags, 32) {
		if c := clampSSHDisp(raw, 64); c != "" {
			cleanTags = append(cleanTags, c)
		}
	}
	r.Tags = cleanTags
	return r
}

func clampSSHDisp(raw string, maxRunes int) string {
	s := redact.Text(strings.ToValidUTF8(raw, ""))
	var b strings.Builder
	for n := 0; len(s) > 0 && n < maxRunes; n++ {
		r, sz := utf8.DecodeRuneInString(s)
		s = s[sz:]
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func sanitizeSSHOutput(raw string, maxBytes int) (string, bool) {
	s := strings.ReplaceAll(strings.ToValidUTF8(raw, ""), "\x00", "")
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
