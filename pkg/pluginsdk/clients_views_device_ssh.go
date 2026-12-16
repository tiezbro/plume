// clients_views_device_ssh.go 定义 ops.ssh 受控能力强类型客户端 SSHClient 与
// terminal_session 原生视图 ui.rpc 分发器 DispatchTerminalSessionRPC。
package pluginsdk

import (
	"context"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// SSH 返回绑定到当前 Host 的受控 SSH/SFTP 能力客户端（ops.ssh）。
func (h *Host) SSH() *SSHClient { return &SSHClient{host: h} }

// SSH 返回绑定当次工具调用上下文（callId / sessionId）的受控 SSH/SFTP 能力客户端（ops.ssh）。
func (r ToolRun) SSH() *SSHClient {
	return &SSHClient{host: r.Host, callID: r.Call.CallID, sessionID: r.Call.SessionID}
}

// SSHClient 封装 ops.ssh 全部 20 项受控能力动作的强类型脱敏调用，并在收发两端校验契约边界。
type SSHClient struct {
	host      *Host
	callID    string
	sessionID string
}

func callSSH[Req viewValidatable, Resp viewValidatable](
	ctx context.Context,
	c *SSHClient,
	action string,
	req Req,
	normalize func(*Resp),
) (Resp, error) {
	var zero Resp
	if c == nil || c.host == nil {
		return zero, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	var out Resp
	if err := c.host.callCapabilityJSON(ctx, pluginapi.CapSSH, action, c.callID, c.sessionID, req, &out); err != nil {
		return zero, err
	}
	if normalize != nil {
		normalize(&out)
	}
	if err := out.Validate(); err != nil {
		return zero, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	return out, nil
}

func callSSHNoReq[Resp viewValidatable](
	ctx context.Context,
	c *SSHClient,
	action string,
	normalize func(*Resp),
) (Resp, error) {
	var zero Resp
	if c == nil || c.host == nil {
		return zero, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	var out Resp
	if err := c.host.callCapabilityJSON(ctx, pluginapi.CapSSH, action, c.callID, c.sessionID, nil, &out); err != nil {
		return zero, err
	}
	if normalize != nil {
		normalize(&out)
	}
	if err := out.Validate(); err != nil {
		return zero, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	return out, nil
}

func callSSHVoid[Req viewValidatable](ctx context.Context, c *SSHClient, action string, req Req) error {
	if c == nil || c.host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := req.Validate(); err != nil {
		return err
	}
	return c.host.callCapabilityJSON(ctx, pluginapi.CapSSH, action, c.callID, c.sessionID, req, nil)
}

func normalizeSSHHostList(out *pluginapi.SSHHostListResponse) {
	if out.Items == nil {
		out.Items = []pluginapi.SSHHostView{}
	}
	if out.Groups == nil {
		out.Groups = []string{}
	}
}

func normalizeSSHImportResp(out *pluginapi.SSHHostImportResponse) {
	if out.Rows == nil {
		out.Rows = []pluginapi.SSHHostImportResultRow{}
	}
}

func normalizeSSHSessionList(out *pluginapi.SSHSessionListResponse) {
	if out.Sessions == nil {
		out.Sessions = []pluginapi.SSHConnectionRef{}
	}
}

func normalizeSSHApprovalList(out *pluginapi.SSHApprovalListResponse) {
	if out.Approvals == nil {
		out.Approvals = []pluginapi.SSHApprovalView{}
	}
}

func normalizeSSHFileList(out *pluginapi.SSHFileListResponse) {
	if out.Items == nil {
		out.Items = []pluginapi.SSHFileEntry{}
	}
}

func normalizeSSHTransferList(out *pluginapi.SSHTransferListResponse) {
	if out.Transfers == nil {
		out.Transfers = []pluginapi.SSHTransferView{}
	}
}

func normalizeTerminalSessionState(out *pluginapi.TerminalSessionStateResponse) {
	if out.Hosts == nil {
		out.Hosts = []pluginapi.SSHHostView{}
	}
	if out.Groups == nil {
		out.Groups = []string{}
	}
	if out.Sessions == nil {
		out.Sessions = []pluginapi.SSHConnectionRef{}
	}
	if out.Approvals == nil {
		out.Approvals = []pluginapi.SSHApprovalView{}
	}
	if out.Transfers == nil {
		out.Transfers = []pluginapi.SSHTransferView{}
	}
}

func normalizeSSHLocalConfigList(out *pluginapi.SSHLocalConfigListResponse) {
	if out.Hosts == nil {
		out.Hosts = []pluginapi.SSHLocalConfigHost{}
	}
}

// ListHosts 分页检索脱敏 SSH 主机列表与分组集合（ops.ssh/list_hosts）。
func (c *SSHClient) ListHosts(ctx context.Context, req pluginapi.SSHHostListRequest) (pluginapi.SSHHostListResponse, error) {
	return callSSH(ctx, c, pluginapi.SSHActionListHosts, req, normalizeSSHHostList)
}

// SaveHost 新建或更新加密主机库中的主机配置并返回脱敏视图（ops.ssh/save_host）。
func (c *SSHClient) SaveHost(ctx context.Context, req pluginapi.SSHHostSaveRequest) (pluginapi.SSHHostView, error) {
	return callSSH[pluginapi.SSHHostSaveRequest, pluginapi.SSHHostView](ctx, c, pluginapi.SSHActionSaveHost, req, nil)
}

// RemoveHost 从主机库中删除指定主机（ops.ssh/remove_host）。
func (c *SSHClient) RemoveHost(ctx context.Context, req pluginapi.SSHHostRemoveRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionRemoveHost, req)
}

// ToggleFavorite 切换指定主机收藏状态并返回最新脱敏视图（ops.ssh/toggle_favorite）。
func (c *SSHClient) ToggleFavorite(ctx context.Context, req pluginapi.SSHHostFavoriteRequest) (pluginapi.SSHHostView, error) {
	return callSSH[pluginapi.SSHHostFavoriteRequest, pluginapi.SSHHostView](ctx, c, pluginapi.SSHActionToggleFavorite, req, nil)
}

// ImportHosts 通过受控本地文件或结构化行预览/落盘批量导入主机（ops.ssh/import_hosts）。
func (c *SSHClient) ImportHosts(ctx context.Context, req pluginapi.SSHHostImportRequest) (pluginapi.SSHHostImportResponse, error) {
	return callSSH(ctx, c, pluginapi.SSHActionImportHosts, req, normalizeSSHImportResp)
}

// TrustHostKey 将用户核对后的首次主机公钥指纹写入 KnownHosts（ops.ssh/trust_host_key）。
func (c *SSHClient) TrustHostKey(ctx context.Context, req pluginapi.SSHTrustHostKeyRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionTrustHostKey, req)
}

// Connect 按主机 ID 建立受控 SSH 会话或返回 TOFU 未知指纹核验挑战（ops.ssh/connect）。
func (c *SSHClient) Connect(ctx context.Context, req pluginapi.SSHConnectRequest) (pluginapi.SSHConnectResponse, error) {
	return callSSH[pluginapi.SSHConnectRequest, pluginapi.SSHConnectResponse](ctx, c, pluginapi.SSHActionConnect, req, nil)
}

// Disconnect 断开指定活跃 SSH 连接并释放终端与在途任务（ops.ssh/disconnect）。
func (c *SSHClient) Disconnect(ctx context.Context, req pluginapi.SSHDisconnectRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionDisconnect, req)
}

// ListSessions 列举当前租约下全部活跃 SSH 会话脱敏快照（ops.ssh/list_sessions）。
func (c *SSHClient) ListSessions(ctx context.Context) (pluginapi.SSHSessionListResponse, error) {
	return callSSHNoReq(ctx, c, pluginapi.SSHActionListSessions, normalizeSSHSessionList)
}

// Run 经宿主强制人工审批后在目标 SSH 会话执行远端命令（ops.ssh/run）。
func (c *SSHClient) Run(ctx context.Context, req pluginapi.SSHRunRequest) (pluginapi.SSHRunResponse, error) {
	if c != nil && req.CallID == "" && c.callID != "" {
		req.CallID = c.callID
	}
	return callSSH[pluginapi.SSHRunRequest, pluginapi.SSHRunResponse](ctx, c, pluginapi.SSHActionRun, req, nil)
}

// ListApprovals 列举当前租约下全部待人工确认的命令审批单（ops.ssh/list_approvals）。
func (c *SSHClient) ListApprovals(ctx context.Context) (pluginapi.SSHApprovalListResponse, error) {
	return callSSHNoReq(ctx, c, pluginapi.SSHActionListApprovals, normalizeSSHApprovalList)
}

// ResolveApproval 提交人工对指定命令审批单的批准或拒绝决策（ops.ssh/resolve_approval）。
func (c *SSHClient) ResolveApproval(ctx context.Context, req pluginapi.SSHApprovalResolveRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionResolveApproval, req)
}

// ListFiles 分页列举远端 SFTP 目录条目（ops.ssh/list_files）。
func (c *SSHClient) ListFiles(ctx context.Context, req pluginapi.SSHFileListRequest) (pluginapi.SSHFileListResponse, error) {
	return callSSH(ctx, c, pluginapi.SSHActionListFiles, req, normalizeSSHFileList)
}

// Upload 启动或等待单文件 SFTP 上传任务并返回传输快照（ops.ssh/upload）。
func (c *SSHClient) Upload(ctx context.Context, req pluginapi.SSHUploadRequest) (pluginapi.SSHTransferView, error) {
	return callSSH[pluginapi.SSHUploadRequest, pluginapi.SSHTransferView](ctx, c, pluginapi.SSHActionUpload, req, nil)
}

// Download 启动或等待单文件 SFTP 下载任务并返回传输快照（ops.ssh/download）。
func (c *SSHClient) Download(ctx context.Context, req pluginapi.SSHDownloadRequest) (pluginapi.SSHTransferView, error) {
	return callSSH[pluginapi.SSHDownloadRequest, pluginapi.SSHTransferView](ctx, c, pluginapi.SSHActionDownload, req, nil)
}

// ListTransfers 查询当前租约下的后台 SFTP 传输任务快照列表（ops.ssh/list_transfers）。
func (c *SSHClient) ListTransfers(ctx context.Context, req pluginapi.SSHTransferListRequest) (pluginapi.SSHTransferListResponse, error) {
	return callSSH(ctx, c, pluginapi.SSHActionListTransfers, req, normalizeSSHTransferList)
}

// CancelTransfer 取消指定的在途 SFTP 传输任务（ops.ssh/cancel_transfer）。
func (c *SSHClient) CancelTransfer(ctx context.Context, req pluginapi.SSHCancelTransferRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionCancelTransfer, req)
}

// Rename 重命名远端 SFTP 文件或目录（ops.ssh/rename）。
func (c *SSHClient) Rename(ctx context.Context, req pluginapi.SSHRenameRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionRename, req)
}

// Delete 删除远端 SFTP 文件或空目录（ops.ssh/delete）。
func (c *SSHClient) Delete(ctx context.Context, req pluginapi.SSHDeleteRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionDelete, req)
}

// Mkdir 在远端 SFTP 创建目录（ops.ssh/mkdir）。
func (c *SSHClient) Mkdir(ctx context.Context, req pluginapi.SSHMkdirRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionMkdir, req)
}

// ListLocalConfig 安全只读解析本机 ~/.ssh/config 脱敏主机元数据（ops.ssh/list_local_config）。
func (c *SSHClient) ListLocalConfig(ctx context.Context) (pluginapi.SSHLocalConfigListResponse, error) {
	return callSSHNoReq(ctx, c, pluginapi.SSHActionListLocalConfig, normalizeSSHLocalConfigList)
}

// TestHost 测试指定已保存主机或临时连接参数的连通性与认证状态（ops.ssh/test_host）。
func (c *SSHClient) TestHost(ctx context.Context, req pluginapi.SSHTestHostRequest) (pluginapi.SSHTestHostResponse, error) {
	return callSSH[pluginapi.SSHTestHostRequest, pluginapi.SSHTestHostResponse](ctx, c, pluginapi.SSHActionTestHost, req, nil)
}

// SetMetricsActive 按页面可见性与焦点状态启停远端主机指标轮询（ops.ssh/set_metrics_active）。
func (c *SSHClient) SetMetricsActive(ctx context.Context, req pluginapi.SSHMetricsActiveRequest) error {
	return callSSHVoid(ctx, c, pluginapi.SSHActionSetMetricsActive, req)
}

// TerminalSessionRPCHandlers 汇总 terminal_session 原生视图的全部 17 类强类型 ui.rpc 处理器。
type TerminalSessionRPCHandlers struct {
	State           func(context.Context, pluginapi.TerminalSessionStateRequest, *Host) (pluginapi.TerminalSessionStateResponse, error)
	Connect         func(context.Context, pluginapi.SSHConnectRequest, *Host) (pluginapi.SSHConnectResponse, error)
	Disconnect      func(context.Context, pluginapi.SSHDisconnectRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	SaveHost        func(context.Context, pluginapi.SSHHostSaveRequest, *Host) (pluginapi.SSHHostView, error)
	RemoveHost      func(context.Context, pluginapi.SSHHostRemoveRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	ToggleFavorite  func(context.Context, pluginapi.SSHHostFavoriteRequest, *Host) (pluginapi.SSHHostView, error)
	TrustHostKey    func(context.Context, pluginapi.SSHTrustHostKeyRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	ImportHosts     func(context.Context, pluginapi.SSHHostImportRequest, *Host) (pluginapi.SSHHostImportResponse, error)
	ResolveApproval func(context.Context, pluginapi.SSHApprovalResolveRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	SFTPList        func(context.Context, pluginapi.SSHFileListRequest, *Host) (pluginapi.SSHFileListResponse, error)
	SFTPUpload      func(context.Context, pluginapi.SSHUploadRequest, *Host) (pluginapi.SSHTransferView, error)
	SFTPDownload    func(context.Context, pluginapi.SSHDownloadRequest, *Host) (pluginapi.SSHTransferView, error)
	SFTPRename      func(context.Context, pluginapi.SSHRenameRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	SFTPDelete      func(context.Context, pluginapi.SSHDeleteRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	SFTPCancel      func(context.Context, pluginapi.SSHCancelTransferRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	Visibility      func(context.Context, pluginapi.TerminalSessionVisibilityRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
	Action          func(context.Context, pluginapi.TerminalSessionActionRequest, *Host) (pluginapi.TerminalSessionActionResponse, error)
}

// DispatchTerminalSessionRPC 按 method 分发 terminal_session.* ui.rpc 请求并校验请求与响应边界。
// 命中 17 类标准方法时返回 handled=true；未命中时返回 handled=false 供调用方继续路由其余方法。
func DispatchTerminalSessionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *Host,
	h TerminalSessionRPCHandlers,
) (pluginapi.UIRPCResponse, bool, error) {
	switch req.Method {
	case pluginapi.TerminalSessionRPCState:
		return dispatchTypedViewRPC(ctx, req, host, h.State, normalizeTerminalSessionState)
	case pluginapi.TerminalSessionRPCConnect:
		return dispatchTypedViewRPC(ctx, req, host, h.Connect, nil)
	case pluginapi.TerminalSessionRPCDisconnect:
		return dispatchTypedViewRPC(ctx, req, host, h.Disconnect, nil)
	case pluginapi.TerminalSessionRPCSaveHost:
		return dispatchTypedViewRPC(ctx, req, host, h.SaveHost, nil)
	case pluginapi.TerminalSessionRPCRemoveHost:
		return dispatchTypedViewRPC(ctx, req, host, h.RemoveHost, nil)
	case pluginapi.TerminalSessionRPCToggleFavorite:
		return dispatchTypedViewRPC(ctx, req, host, h.ToggleFavorite, nil)
	case pluginapi.TerminalSessionRPCTrustHostKey:
		return dispatchTypedViewRPC(ctx, req, host, h.TrustHostKey, nil)
	case pluginapi.TerminalSessionRPCImportHosts:
		return dispatchTypedViewRPC(ctx, req, host, h.ImportHosts, normalizeSSHImportResp)
	case pluginapi.TerminalSessionRPCResolveApproval:
		return dispatchTypedViewRPC(ctx, req, host, h.ResolveApproval, nil)
	case pluginapi.TerminalSessionRPCSFTPList:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPList, normalizeSSHFileList)
	case pluginapi.TerminalSessionRPCSFTPUpload:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPUpload, nil)
	case pluginapi.TerminalSessionRPCSFTPDownload:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPDownload, nil)
	case pluginapi.TerminalSessionRPCSFTPRename:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPRename, nil)
	case pluginapi.TerminalSessionRPCSFTPDelete:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPDelete, nil)
	case pluginapi.TerminalSessionRPCSFTPCancel:
		return dispatchTypedViewRPC(ctx, req, host, h.SFTPCancel, nil)
	case pluginapi.TerminalSessionRPCVisibility:
		return dispatchTypedViewRPC(ctx, req, host, h.Visibility, nil)
	case pluginapi.TerminalSessionRPCAction:
		return dispatchTypedViewRPC(ctx, req, host, h.Action, nil)
	default:
		return pluginapi.UIRPCResponse{}, false, nil
	}
}
