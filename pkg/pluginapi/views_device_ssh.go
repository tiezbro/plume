// views_device_ssh.go 定义 ops.ssh 受控能力枚举与动作名、terminal_session 标准 ui.rpc 方法
// 以及脱敏 SSH/SFTP/审批 DTO（结构上绝不含出线密码或私钥字段；校验方法见 views_device_ssh_validate.go）。
package pluginapi

// CapSSH 与 SSH/terminal_session 常量定义能力位、动作名与标准 ui.rpc 方法。
const (
	CapSSH                            Capability = "ops.ssh"
	SSHActionListHosts                           = "list_hosts"
	SSHActionSaveHost                            = "save_host"
	SSHActionRemoveHost                          = "remove_host"
	SSHActionToggleFavorite                      = "toggle_favorite"
	SSHActionImportHosts                         = "import_hosts"
	SSHActionTrustHostKey                        = "trust_host_key"
	SSHActionConnect                             = "connect"
	SSHActionDisconnect                          = "disconnect"
	SSHActionListSessions                        = "list_sessions"
	SSHActionRun                                 = "run"
	SSHActionListApprovals                       = "list_approvals"
	SSHActionResolveApproval                     = "resolve_approval"
	SSHActionListFiles                           = "list_files"
	SSHActionUpload                              = "upload"
	SSHActionDownload                            = "download"
	SSHActionListTransfers                       = "list_transfers"
	SSHActionCancelTransfer                      = "cancel_transfer"
	SSHActionRename                              = "rename"
	SSHActionDelete                              = "delete"
	SSHActionMkdir                               = "mkdir"
	SSHActionSetMetricsActive                    = "set_metrics_active"
	SSHActionListLocalConfig                     = "list_local_config"
	SSHActionTestHost                            = "test_host"
	TerminalSessionRPCState                      = "terminal_session.state"
	TerminalSessionRPCConnect                    = "terminal_session.connect"
	TerminalSessionRPCDisconnect                 = "terminal_session.disconnect"
	TerminalSessionRPCSaveHost                   = "terminal_session.save_host"
	TerminalSessionRPCRemoveHost                 = "terminal_session.remove_host"
	TerminalSessionRPCToggleFavorite             = "terminal_session.toggle_favorite"
	TerminalSessionRPCTrustHostKey               = "terminal_session.trust_host_key"
	TerminalSessionRPCImportHosts                = "terminal_session.import_hosts"
	TerminalSessionRPCResolveApproval            = "terminal_session.resolve_approval"
	TerminalSessionRPCSFTPList                   = "terminal_session.sftp_list"
	TerminalSessionRPCSFTPUpload                 = "terminal_session.sftp_upload"
	TerminalSessionRPCSFTPDownload               = "terminal_session.sftp_download"
	TerminalSessionRPCSFTPRename                 = "terminal_session.sftp_rename"
	TerminalSessionRPCSFTPDelete                 = "terminal_session.sftp_delete"
	TerminalSessionRPCSFTPCancel                 = "terminal_session.sftp_cancel"
	TerminalSessionRPCVisibility                 = "terminal_session.visibility"
	TerminalSessionRPCAction                     = "terminal_session.action"
)

type (
	// SSHMetricsSnapshot 描述单台远端主机最近一次采集的 CPU、内存、磁盘与网速只读快照。
	SSHMetricsSnapshot struct {
		CPUPercent     float64 `json:"cpuPercent"`
		MemUsedBytes   uint64  `json:"memUsedBytes"`
		MemTotalBytes  uint64  `json:"memTotalBytes"`
		DiskUsedBytes  uint64  `json:"diskUsedBytes"`
		DiskTotalBytes uint64  `json:"diskTotalBytes"`
		NetRxBps       float64 `json:"netRxBps"`
		NetTxBps       float64 `json:"netTxBps"`
		UpdatedAt      int64   `json:"updatedAt"`
		Err            string  `json:"err,omitempty"`
	}
	// SSHHostView 描述面向插件与界面的脱敏主机视图，结构上彻底不含密码、口令或私钥内容。
	SSHHostView struct {
		ID              string   `json:"id"`
		Name            string   `json:"name"`
		Group           string   `json:"group,omitempty"`
		Address         string   `json:"address"`
		Port            int      `json:"port"`
		User            string   `json:"user"`
		AuthType        string   `json:"authType,omitempty"`
		KeyPath         string   `json:"keyPath,omitempty"`
		HasPassphrase   bool     `json:"hasPassphrase,omitempty"`
		ProxyJump       string   `json:"proxyJump,omitempty"`
		HasPassword     bool     `json:"hasPassword"`
		Tags            []string `json:"tags,omitempty"`
		Favorite        bool     `json:"favorite,omitempty"`
		Notes           string   `json:"notes,omitempty"`
		LastConnectedAt int64    `json:"lastConnectedAt,omitempty"`
		Fingerprint     string   `json:"fingerprint,omitempty"`
	}
	// SSHHostSaveRequest 描述新建或更新主机的写入请求载荷（仅作写入入参，绝不作为响应出线）。
	SSHHostSaveRequest struct {
		ID         string   `json:"id,omitempty"`
		Name       string   `json:"name"`
		Group      string   `json:"group,omitempty"`
		Address    string   `json:"address"`
		Port       int      `json:"port,omitempty"`
		User       string   `json:"user"`
		AuthType   string   `json:"authType,omitempty"`
		Password   string   `json:"password,omitempty"`
		KeyPath    string   `json:"keyPath,omitempty"`
		Passphrase string   `json:"passphrase,omitempty"`
		ProxyJump  string   `json:"proxyJump,omitempty"`
		Tags       []string `json:"tags,omitempty"`
		Favorite   bool     `json:"favorite,omitempty"`
		Notes      string   `json:"notes,omitempty"`
	}
	// SSHHostListRequest 描述分页检索脱敏主机列表的请求载荷。
	SSHHostListRequest struct {
		Group  string `json:"group,omitempty"`
		Query  string `json:"query,omitempty"`
		Offset int    `json:"offset,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}
	// SSHHostListResponse 描述分页检索脱敏主机列表与分组摘要的响应载荷。
	SSHHostListResponse struct {
		Items           []SSHHostView `json:"items"`
		Groups          []string      `json:"groups,omitempty"`
		Total           int           `json:"total"`
		Offset          int           `json:"offset"`
		Limit           int           `json:"limit"`
		HasMore         bool          `json:"hasMore"`
		RecoveredNotice string        `json:"recoveredNotice,omitempty"`
	}
	// SSHHostRemoveRequest 描述删除指定主机的请求载荷。
	SSHHostRemoveRequest struct {
		HostID string `json:"hostId"`
	}
	// SSHHostFavoriteRequest 描述切换指定主机收藏状态的请求载荷。
	SSHHostFavoriteRequest struct {
		HostID string `json:"hostId"`
	}
	// SSHHostImportRow 描述批量导入主机时的单条写入行（仅作写入入参）。
	SSHHostImportRow struct {
		Name      string   `json:"name"`
		Address   string   `json:"address"`
		Port      int      `json:"port,omitempty"`
		User      string   `json:"user"`
		AuthType  string   `json:"authType,omitempty"`
		Password  string   `json:"password,omitempty"`
		KeyPath   string   `json:"keyPath,omitempty"`
		ProxyJump string   `json:"proxyJump,omitempty"`
		Group     string   `json:"group,omitempty"`
		Tags      []string `json:"tags,omitempty"`
		Notes     string   `json:"notes,omitempty"`
	}
	// SSHHostImportResultRow 描述批量导入预览或结果中的单行脱敏回执，结构上绝不含密码字段。
	SSHHostImportResultRow struct {
		RowNum     int      `json:"rowNum"`
		Name       string   `json:"name,omitempty"`
		Address    string   `json:"address,omitempty"`
		Port       int      `json:"port,omitempty"`
		User       string   `json:"user,omitempty"`
		Group      string   `json:"group,omitempty"`
		Tags       []string `json:"tags,omitempty"`
		Notes      string   `json:"notes,omitempty"`
		HasFormula bool     `json:"hasFormula,omitempty"`
		Duplicate  bool     `json:"duplicate,omitempty"`
		Selectable bool     `json:"selectable,omitempty"`
		Selected   bool     `json:"selected,omitempty"`
		Reason     string   `json:"reason,omitempty"`
	}
	// SSHHostImportRequest 描述通过受控本地文件或结构化行预览/提交批量导入主机的请求载荷。
	SSHHostImportRequest struct {
		FilePath        string             `json:"filePath,omitempty"`
		GestureToken    string             `json:"gestureToken,omitempty"`
		Rows            []SSHHostImportRow `json:"rows,omitempty"`
		SelectedRowNums []int              `json:"selectedRowNums,omitempty"`
		Commit          bool               `json:"commit,omitempty"`
	}
	// SSHHostImportResponse 描述批量导入预览与落盘统计的脱敏响应载荷。
	SSHHostImportResponse struct {
		Rows           []SSHHostImportResultRow `json:"rows"`
		ValidCount     int                      `json:"validCount"`
		FormulaCount   int                      `json:"formulaCount"`
		ErrorCount     int                      `json:"errorCount"`
		DuplicateCount int                      `json:"duplicateCount"`
		Imported       int                      `json:"imported"`
		Skipped        int                      `json:"skipped"`
	}
	// SSHTrustHostKeyRequest 描述 TOFU 首次核对或显式替换已变更主机公钥指纹的请求载荷。
	SSHTrustHostKeyRequest struct {
		HostID      string `json:"hostId,omitempty"`
		Addr        string `json:"addr"`
		KeyType     string `json:"keyType"`
		Fingerprint string `json:"fingerprint"`
		Replace     bool   `json:"replace,omitempty"`
	}
	// SSHConnectionRef 描述单条活跃 SSH 连接的脱敏引用与最新主机监控快照。
	SSHConnectionRef struct {
		ConnectionID string              `json:"connectionId"`
		HostID       string              `json:"hostId"`
		HostName     string              `json:"hostName"`
		Group        string              `json:"group,omitempty"`
		User         string              `json:"user"`
		Addr         string              `json:"addr"`
		Fingerprint  string              `json:"fingerprint,omitempty"`
		Connected    bool                `json:"connected"`
		ConnectedAt  int64               `json:"connectedAt,omitempty"`
		Metrics      *SSHMetricsSnapshot `json:"metrics,omitempty"`
	}
	// SSHConnectRequest 描述按主机 ID 与初始终端尺寸建立 SSH 会话的请求载荷。
	SSHConnectRequest struct {
		HostID string `json:"hostId"`
		Cols   int    `json:"cols,omitempty"`
		Rows   int    `json:"rows,omitempty"`
	}
	// SSHConnectResponse 描述建连成功会话、TOFU 未知公钥挑战或指纹变更告警的响应载荷。
	SSHConnectResponse struct {
		Session             SSHConnectionRef `json:"session,omitempty"`
		HostKeyUnknown      bool             `json:"hostKeyUnknown,omitempty"`
		HostKeyMismatch     bool             `json:"hostKeyMismatch,omitempty"`
		ExpectedFingerprint string           `json:"expectedFingerprint,omitempty"`
		Addr                string           `json:"addr,omitempty"`
		KeyType             string           `json:"keyType,omitempty"`
		Fingerprint         string           `json:"fingerprint,omitempty"`
	}
	// SSHDisconnectRequest 描述断开指定 SSH 连接的请求载荷。
	SSHDisconnectRequest struct {
		ConnectionID string `json:"connectionId"`
	}
	// SSHSessionListResponse 描述当前租约下全部活跃 SSH 会话的脱敏列表响应载荷。
	SSHSessionListResponse struct {
		Sessions []SSHConnectionRef `json:"sessions"`
	}
	// SSHRunRequest 描述经强制人工审批后在目标 SSH 连接执行远端命令的请求载荷。
	SSHRunRequest struct {
		ConnectionID string `json:"connectionId"`
		Command      string `json:"command"`
		TimeoutSec   int    `json:"timeoutSec,omitempty"`
		CallID       string `json:"callId,omitempty"`
	}
	// SSHRunResponse 描述远端命令审批与执行结果的脱敏响应载荷。
	SSHRunResponse struct {
		ConnectionID    string `json:"connectionId"`
		HostName        string `json:"hostName,omitempty"`
		User            string `json:"user,omitempty"`
		Addr            string `json:"addr,omitempty"`
		ProposedCommand string `json:"proposedCommand,omitempty"`
		ExecutedCommand string `json:"executedCommand,omitempty"`
		Output          string `json:"output,omitempty"`
		ExitCode        int    `json:"exitCode"`
		Unknown         bool   `json:"unknown,omitempty"`
		UnknownWhy      string `json:"unknownWhy,omitempty"`
		Truncated       bool   `json:"truncated,omitempty"`
		Denied          bool   `json:"denied,omitempty"`
		DenyReason      string `json:"denyReason,omitempty"`
		DurationMs      int64  `json:"durationMs,omitempty"`
	}
	// SSHApprovalView 描述一条等待人工确认的远端命令审批单脱敏视图。
	SSHApprovalView struct {
		ApprovalID   string `json:"approvalId"`
		CallID       string `json:"callId,omitempty"`
		SessionID    string `json:"sessionId,omitempty"`
		ConnectionID string `json:"connectionId"`
		HostID       string `json:"hostId"`
		HostName     string `json:"hostName"`
		User         string `json:"user"`
		Addr         string `json:"addr"`
		Fingerprint  string `json:"fingerprint,omitempty"`
		Command      string `json:"command"`
		CreatedAt    int64  `json:"createdAt,omitempty"`
	}
	// SSHApprovalListResponse 描述当前租约下全部待审批命令单的响应载荷。
	SSHApprovalListResponse struct {
		Approvals []SSHApprovalView `json:"approvals"`
	}
	// SSHApprovalResolveRequest 描述人工批准（可改写命令）或拒绝命令审批单的请求载荷。
	SSHApprovalResolveRequest struct {
		ApprovalID    string `json:"approvalId"`
		Approved      bool   `json:"approved"`
		EditedCommand string `json:"editedCommand,omitempty"`
		RejectReason  string `json:"rejectReason,omitempty"`
	}
	// SSHFileEntry 描述 SFTP 目录列表中的单个远端文件或目录条目。
	SSHFileEntry struct {
		Name        string `json:"name"`
		Path        string `json:"path"`
		Size        uint64 `json:"size"`
		IsDir       bool   `json:"isDir,omitempty"`
		Mode        uint32 `json:"mode,omitempty"`
		ModTimeUnix int64  `json:"modTimeUnix,omitempty"`
	}
	// SSHFileListRequest 描述分页列举远端 SFTP 目录的请求载荷。
	SSHFileListRequest struct {
		ConnectionID string `json:"connectionId"`
		Path         string `json:"path,omitempty"`
		Offset       int    `json:"offset,omitempty"`
		Limit        int    `json:"limit,omitempty"`
	}
	// SSHFileListResponse 描述远端 SFTP 目录分页列举结果与家目录路径的响应载荷。
	SSHFileListResponse struct {
		ConnectionID string         `json:"connectionId"`
		Path         string         `json:"path"`
		HomeDir      string         `json:"homeDir,omitempty"`
		Items        []SSHFileEntry `json:"items"`
		Total        int            `json:"total"`
		Offset       int            `json:"offset"`
		Limit        int            `json:"limit"`
		HasMore      bool           `json:"hasMore"`
	}
	// SSHTransferView 描述单条后台 SFTP 上传或下载任务的进度与状态快照。
	SSHTransferView struct {
		TransferID    string `json:"transferId"`
		ConnectionID  string `json:"connectionId"`
		Direction     string `json:"direction"`
		RemotePath    string `json:"remotePath"`
		LocalPath     string `json:"localPath"`
		BytesDone     int64  `json:"bytesDone"`
		TotalBytes    int64  `json:"totalBytes"`
		State         string `json:"state"`
		Error         string `json:"error,omitempty"`
		UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
	}
	// SSHUploadRequest 描述将已手势授权本地文件上传至远端目录的请求载荷。
	SSHUploadRequest struct {
		ConnectionID string `json:"connectionId"`
		LocalPath    string `json:"localPath"`
		RemoteDir    string `json:"remoteDir"`
		GestureToken string `json:"gestureToken,omitempty"`
		Wait         bool   `json:"wait,omitempty"`
	}
	// SSHDownloadRequest 描述将远端文件下载至已手势授权本地目录的请求载荷。
	SSHDownloadRequest struct {
		ConnectionID string `json:"connectionId"`
		RemotePath   string `json:"remotePath"`
		LocalDir     string `json:"localDir"`
		GestureToken string `json:"gestureToken,omitempty"`
		Wait         bool   `json:"wait,omitempty"`
	}
	// SSHTransferListRequest 描述按连接或传输 ID 查询后台 SFTP 传输列表的请求载荷。
	SSHTransferListRequest struct {
		ConnectionID string `json:"connectionId,omitempty"`
		TransferID   string `json:"transferId,omitempty"`
	}
	// SSHTransferListResponse 描述后台 SFTP 传输任务快照列表的响应载荷。
	SSHTransferListResponse struct {
		Transfers []SSHTransferView `json:"transfers"`
	}
	// SSHCancelTransferRequest 描述取消指定后台 SFTP 传输任务的请求载荷。
	SSHCancelTransferRequest struct {
		TransferID string `json:"transferId"`
	}
	// SSHRenameRequest 描述远端 SFTP 文件或目录重命名的请求载荷。
	SSHRenameRequest struct {
		ConnectionID string `json:"connectionId"`
		OldPath      string `json:"oldPath"`
		NewPath      string `json:"newPath"`
	}
	// SSHDeleteRequest 描述删除远端文件或空目录的请求载荷。
	SSHDeleteRequest struct {
		ConnectionID string `json:"connectionId"`
		RemotePath   string `json:"remotePath"`
		IsDir        bool   `json:"isDir,omitempty"`
	}
	// SSHMkdirRequest 描述在远端 SFTP 创建新目录的请求载荷。
	SSHMkdirRequest struct {
		ConnectionID string `json:"connectionId"`
		RemotePath   string `json:"remotePath"`
	}
	// SSHLocalConfigHost 描述从本机 ~/.ssh/config 安全解析出的单条脱敏主机元数据（绝不含私钥正文）。
	SSHLocalConfigHost struct {
		Alias        string `json:"alias"`
		HostName     string `json:"hostName"`
		Port         int    `json:"port"`
		User         string `json:"user"`
		IdentityFile string `json:"identityFile,omitempty"`
		ProxyJump    string `json:"proxyJump,omitempty"`
		Duplicate    bool   `json:"duplicate,omitempty"`
	}
	// SSHLocalConfigListResponse 描述本机 ~/.ssh/config 解析出的脱敏主机列表响应载荷。
	SSHLocalConfigListResponse struct {
		Hosts []SSHLocalConfigHost `json:"hosts"`
	}
	// SSHTestHostRequest 描述非持久化测试单台主机连通性与认证状态的请求载荷。
	SSHTestHostRequest struct {
		HostID     string `json:"hostId,omitempty"`
		Address    string `json:"address,omitempty"`
		Port       int    `json:"port,omitempty"`
		User       string `json:"user,omitempty"`
		AuthType   string `json:"authType,omitempty"`
		Password   string `json:"password,omitempty"`
		KeyPath    string `json:"keyPath,omitempty"`
		Passphrase string `json:"passphrase,omitempty"`
		ProxyJump  string `json:"proxyJump,omitempty"`
	}
	// SSHTestHostResponse 描述主机连通性测试结果与可选 TOFU/指纹告警状态。
	SSHTestHostResponse struct {
		OK                  bool   `json:"ok"`
		LatencyMs           int64  `json:"latencyMs,omitempty"`
		Message             string `json:"message,omitempty"`
		HostKeyUnknown      bool   `json:"hostKeyUnknown,omitempty"`
		HostKeyMismatch     bool   `json:"hostKeyMismatch,omitempty"`
		ExpectedFingerprint string `json:"expectedFingerprint,omitempty"`
		Addr                string `json:"addr,omitempty"`
		KeyType             string `json:"keyType,omitempty"`
		Fingerprint         string `json:"fingerprint,omitempty"`
	}
	// SSHMetricsActiveRequest 描述按页面可见性与焦点状态启停远端指标轮询的请求载荷。
	SSHMetricsActiveRequest struct {
		Active       bool   `json:"active"`
		ConnectionID string `json:"connectionId,omitempty"`
	}
	// TerminalSessionStateRequest 描述 terminal_session.state 全量脱敏视图状态拉取请求载荷。
	TerminalSessionStateRequest struct {
		Group        string `json:"group,omitempty"`
		Query        string `json:"query,omitempty"`
		ConnectionID string `json:"connectionId,omitempty"`
		SFTPPath     string `json:"sftpPath,omitempty"`
		Offset       int    `json:"offset,omitempty"`
		Limit        int    `json:"limit,omitempty"`
	}
	// TerminalSessionStateResponse 描述 terminal_session.state 返回的主机、会话、审批与传输汇总状态。
	TerminalSessionStateResponse struct {
		Hosts              []SSHHostView      `json:"hosts"`
		Groups             []string           `json:"groups,omitempty"`
		TotalHosts         int                `json:"totalHosts"`
		Sessions           []SSHConnectionRef `json:"sessions"`
		Approvals          []SSHApprovalView  `json:"approvals"`
		Transfers          []SSHTransferView  `json:"transfers"`
		ActiveConnectionID string             `json:"activeConnectionId,omitempty"`
		MetricsPaused      bool               `json:"metricsPaused,omitempty"`
		RecoveredNotice    string             `json:"recoveredNotice,omitempty"`
	}
	// TerminalSessionVisibilityRequest 描述 terminal_session.visibility 视图可见性与焦点变更通知载荷。
	TerminalSessionVisibilityRequest struct {
		Visible      bool   `json:"visible"`
		Focused      bool   `json:"focused"`
		ConnectionID string `json:"connectionId,omitempty"`
	}
	// TerminalSessionActionRequest 描述 terminal_session.action 受控自定义视图动作请求载荷。
	TerminalSessionActionRequest struct {
		ActionID     string            `json:"actionId"`
		ConnectionID string            `json:"connectionId,omitempty"`
		HostID       string            `json:"hostId,omitempty"`
		Text         string            `json:"text,omitempty"`
		Params       map[string]string `json:"params,omitempty"`
	}
	// TerminalSessionActionResponse 描述 terminal_session.* 写动作与状态变更的标准确认响应载荷。
	TerminalSessionActionResponse struct {
		OK            bool   `json:"ok"`
		Message       string `json:"message,omitempty"`
		Refresh       bool   `json:"refresh,omitempty"`
		OpenSessionID string `json:"openSessionId,omitempty"`
		DraftText     string `json:"draftText,omitempty"`
	}
)
