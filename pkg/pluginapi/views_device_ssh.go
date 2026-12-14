// views_device_ssh.go 定义 ops.ssh 受控能力枚举与动作名、terminal_session 通用宿主原生视图原型、
// 脱敏 SSH/SFTP/审批 DTO 及远端路径与边界校验函数（结构上绝不含出线密码或私钥字段）。
package pluginapi

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
)

// CapSSH、NativeViewTerminalSession 与 SSH/terminal_session 常量定义能力位、动作名与标准 ui.rpc 方法。
const (
	CapSSH                            Capability     = "ops.ssh"
	NativeViewTerminalSession         NativeViewKind = "terminal_session"
	SSHActionListHosts                               = "list_hosts"
	SSHActionSaveHost                                = "save_host"
	SSHActionRemoveHost                              = "remove_host"
	SSHActionToggleFavorite                          = "toggle_favorite"
	SSHActionImportHosts                             = "import_hosts"
	SSHActionTrustHostKey                            = "trust_host_key"
	SSHActionConnect                                 = "connect"
	SSHActionDisconnect                              = "disconnect"
	SSHActionListSessions                            = "list_sessions"
	SSHActionRun                                     = "run"
	SSHActionListApprovals                           = "list_approvals"
	SSHActionResolveApproval                         = "resolve_approval"
	SSHActionListFiles                               = "list_files"
	SSHActionUpload                                  = "upload"
	SSHActionDownload                                = "download"
	SSHActionListTransfers                           = "list_transfers"
	SSHActionCancelTransfer                          = "cancel_transfer"
	SSHActionRename                                  = "rename"
	SSHActionDelete                                  = "delete"
	SSHActionSetMetricsActive                        = "set_metrics_active"
	TerminalSessionRPCState                          = "terminal_session.state"
	TerminalSessionRPCConnect                        = "terminal_session.connect"
	TerminalSessionRPCDisconnect                     = "terminal_session.disconnect"
	TerminalSessionRPCSaveHost                       = "terminal_session.save_host"
	TerminalSessionRPCRemoveHost                     = "terminal_session.remove_host"
	TerminalSessionRPCToggleFavorite                 = "terminal_session.toggle_favorite"
	TerminalSessionRPCTrustHostKey                   = "terminal_session.trust_host_key"
	TerminalSessionRPCImportHosts                    = "terminal_session.import_hosts"
	TerminalSessionRPCResolveApproval                = "terminal_session.resolve_approval"
	TerminalSessionRPCSFTPList                       = "terminal_session.sftp_list"
	TerminalSessionRPCSFTPUpload                     = "terminal_session.sftp_upload"
	TerminalSessionRPCSFTPDownload                   = "terminal_session.sftp_download"
	TerminalSessionRPCSFTPRename                     = "terminal_session.sftp_rename"
	TerminalSessionRPCSFTPDelete                     = "terminal_session.sftp_delete"
	TerminalSessionRPCSFTPCancel                     = "terminal_session.sftp_cancel"
	TerminalSessionRPCVisibility                     = "terminal_session.visibility"
	TerminalSessionRPCAction                         = "terminal_session.action"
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
	// SSHHostView 描述面向插件与界面的脱敏主机视图，结构上彻底不含密码或私钥字段。
	SSHHostView struct {
		ID              string   `json:"id"`
		Name            string   `json:"name"`
		Group           string   `json:"group,omitempty"`
		Address         string   `json:"address"`
		Port            int      `json:"port"`
		User            string   `json:"user"`
		HasPassword     bool     `json:"hasPassword"`
		Tags            []string `json:"tags,omitempty"`
		Favorite        bool     `json:"favorite,omitempty"`
		Notes           string   `json:"notes,omitempty"`
		LastConnectedAt int64    `json:"lastConnectedAt,omitempty"`
		Fingerprint     string   `json:"fingerprint,omitempty"`
	}
	// SSHHostSaveRequest 描述新建或更新主机的写入请求载荷（仅作写入入参，绝不作为响应出线）。
	SSHHostSaveRequest struct {
		ID       string   `json:"id,omitempty"`
		Name     string   `json:"name"`
		Group    string   `json:"group,omitempty"`
		Address  string   `json:"address"`
		Port     int      `json:"port,omitempty"`
		User     string   `json:"user"`
		Password string   `json:"password,omitempty"`
		Tags     []string `json:"tags,omitempty"`
		Favorite bool     `json:"favorite,omitempty"`
		Notes    string   `json:"notes,omitempty"`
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
		Items   []SSHHostView `json:"items"`
		Groups  []string      `json:"groups,omitempty"`
		Total   int           `json:"total"`
		Offset  int           `json:"offset"`
		Limit   int           `json:"limit"`
		HasMore bool          `json:"hasMore"`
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
		Name     string   `json:"name"`
		Address  string   `json:"address"`
		Port     int      `json:"port,omitempty"`
		User     string   `json:"user"`
		Password string   `json:"password,omitempty"`
		Group    string   `json:"group,omitempty"`
		Tags     []string `json:"tags,omitempty"`
		Notes    string   `json:"notes,omitempty"`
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
		FilePath     string             `json:"filePath,omitempty"`
		GestureToken string             `json:"gestureToken,omitempty"`
		Rows         []SSHHostImportRow `json:"rows,omitempty"`
		Commit       bool               `json:"commit,omitempty"`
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
	// SSHTrustHostKeyRequest 描述 TOFU 首次核对后信任远端主机公钥指纹的请求载荷。
	SSHTrustHostKeyRequest struct {
		HostID      string `json:"hostId,omitempty"`
		Addr        string `json:"addr"`
		KeyType     string `json:"keyType"`
		Fingerprint string `json:"fingerprint"`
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
	// SSHConnectResponse 描述建连成功会话或 TOFU 未知公钥核验挑战的响应载荷。
	SSHConnectResponse struct {
		Session        SSHConnectionRef `json:"session,omitempty"`
		HostKeyUnknown bool             `json:"hostKeyUnknown,omitempty"`
		Addr           string           `json:"addr,omitempty"`
		KeyType        string           `json:"keyType,omitempty"`
		Fingerprint    string           `json:"fingerprint,omitempty"`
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

// IsSafeSSHRemotePath 校验远端 POSIX/SFTP 路径安全（非空、≤ 1024 字节，拒绝反斜杠、控制字符与 ".." 路径段）。
func IsSafeSSHRemotePath(p string) bool { return isSafeSSHPath(p, 1024, false) }

func isSafeSSHPath(p string, maxBytes int, allowSlash bool) bool {
	if len(p) == 0 || (!allowSlash && strings.ContainsRune(p, '\\')) || !validViewChars(p, maxBytes, false) {
		return false
	}
	return !strings.Contains("/"+strings.ReplaceAll(p, "\\", "/")+"/", "/../")
}
func isRef(s string) bool              { return manifestcheck.IsValidOpaqueRef(s) }
func isDisp(s string, max int) bool    { return manifestcheck.IsValidDisplayText(s, 1, max) }
func isOptDisp(s string, max int) bool { return s == "" || isDisp(s, max) }
func isSSHAddr(s string) bool          { return isDisp(s, 256) && !strings.ContainsAny(s, " \t") }
func isOptAddr(s string) bool          { return s == "" || isSSHAddr(s) }
func isOptRem(p string) bool           { return p == "" || IsSafeSSHRemotePath(p) }
func isOptLoc(p string) bool           { return p == "" || isSafeSSHPath(p, 4096, true) }
func isSafeNonNeg(n int64) bool        { return n >= 0 && n <= MaxSafeInt }
func isSafeUint(n uint64) bool         { return n <= uint64(MaxSafeInt) }
func isFinitePos(f float64) bool       { return !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 }
func isSSHPage(off, lim int) bool      { return ValidateViewPage(off, lim) == nil }
func isSSHCmd(s string) bool           { return strings.TrimSpace(s) != "" && isOptText(s, 65536) }
func isSSHOut(s string) bool {
	return len(s) <= MaxViewTextBytes && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func sshOK(ok bool, msg string) error        { return noSSHV.ok(ok, msg).err }
func sshID(id string) error                  { return sshOK(isRef(id), "invalid identifier") }
func sshOptID(a, b string) error             { return sshOK(isOptID(a) && isOptID(b), "invalid identifier") }
func sshList[T viewValidatable](s []T) error { return checkSSHSlice(noSSHV, s, MaxViewListLimit).err }

type sshV struct{ err error }

var noSSHV sshV

func (v sshV) ok(cond bool, msg string) sshV {
	if v.err == nil && !cond {
		v.err = NewError(CodeInvalidArgument, msg)
	}
	return v
}
func (v sshV) sub(cond bool, item viewValidatable) sshV {
	if v.err == nil && cond {
		v.err = item.Validate()
	}
	return v
}
func (v sshV) strs(vals []string, maxN, maxR int, msg string) sshV {
	v = v.ok(len(vals) <= maxN, msg)
	for _, s := range vals {
		v = v.ok(isDisp(s, maxR), msg)
	}
	return v
}
func checkSSHSlice[T viewValidatable](v sshV, items []T, max int) sshV {
	v = v.ok(len(items) <= max, "items exceeds max length")
	for _, item := range items {
		v = v.sub(true, item)
	}
	return v
}
func sshHost(idReq bool, id, name, grp, addr, user, pwd, notes, fp string, port, minP int, lastConn int64, tags []string) error {
	return noSSHV.ok((!idReq && isOptID(id)) || (idReq && isRef(id)), "invalid host id").
		ok(isDisp(name, 256) && isSSHAddr(addr) && port >= minP && port <= 65535 && isDisp(user, 128), "invalid host").
		ok(isOptDisp(grp, 256) && isOptDisp(fp, 256) && isSafeNonNeg(lastConn) && isOptText(notes, MaxViewTextBytes), "invalid host meta").
		ok(pwd == "" || validViewChars(pwd, 4096, false), "invalid host password").strs(tags, 32, 64, "invalid host tags").err
}
func sshXfer(connID, tok, remote, local string) error {
	return sshOK(isRef(connID) && isOptID(tok) && IsSafeSSHRemotePath(remote) && isSafeSSHPath(local, 4096, true), "unsafe transfer")
}

// Validate 校验主机监控快照的有限浮点值、非负字节计数与错误文案边界。
func (m SSHMetricsSnapshot) Validate() error {
	okR := isFinitePos(m.CPUPercent) && isFinitePos(m.NetRxBps) && isFinitePos(m.NetTxBps) && isSafeNonNeg(m.UpdatedAt) && isOptDisp(m.Err, 256)
	return sshOK(okR && isSafeUint(m.MemUsedBytes) && isSafeUint(m.MemTotalBytes) && isSafeUint(m.DiskUsedBytes) && isSafeUint(m.DiskTotalBytes), "bad metrics")
}

// Validate 校验脱敏主机视图的标识、端口、地址、标签与时间戳边界。
func (h SSHHostView) Validate() error {
	return sshHost(true, h.ID, h.Name, h.Group, h.Address, h.User, "", h.Notes, h.Fingerprint, h.Port, 1, h.LastConnectedAt, h.Tags)
}

// Validate 校验主机写入请求的核心字段与可选密码字符边界。
func (r SSHHostSaveRequest) Validate() error {
	return sshHost(false, r.ID, r.Name, r.Group, r.Address, r.User, r.Password, r.Notes, "", r.Port, 0, 0, r.Tags)
}

// Validate 校验主机列表分页与过滤请求参数。
func (r SSHHostListRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, "", "", r.Group, r.Query)
}

// Validate 校验主机列表分页响应及全部脱敏主机条目边界。
func (r SSHHostListResponse) Validate() error {
	return checkSSHSlice(noSSHV.ok(r.Total >= 0 && isSSHPage(r.Offset, r.Limit), "invalid page").strs(r.Groups, 200, 256, "invalid groups"), r.Items, 200).err
}

// Validate 校验主机删除请求的 hostId 合法性。
func (r SSHHostRemoveRequest) Validate() error { return sshID(r.HostID) }

// Validate 校验主机收藏切换请求的 hostId 合法性。
func (r SSHHostFavoriteRequest) Validate() error { return sshID(r.HostID) }

// Validate 校验单条主机导入写入行的主机字段与可选密码字符边界。
func (r SSHHostImportRow) Validate() error {
	return sshHost(false, "", r.Name, r.Group, r.Address, r.User, r.Password, r.Notes, "", r.Port, 0, 0, r.Tags)
}

// Validate 校验单条主机导入脱敏回执行的行号、端口与文案边界。
func (r SSHHostImportResultRow) Validate() error {
	return noSSHV.ok(r.RowNum >= 0 && r.Port >= 0 && r.Port <= 65535 && isOptDisp(r.User, 128) && isOptDisp(r.Name, 256) && isOptDisp(r.Address, 256), "bad row").
		ok(isOptDisp(r.Group, 256) && isOptDisp(r.Reason, 256) && isOptText(r.Notes, MaxViewTextBytes), "invalid text").strs(r.Tags, 32, 64, "invalid tags").err
}

// Validate 校验批量导入请求的本地路径、手势令牌与结构化行集合边界。
func (r SSHHostImportRequest) Validate() error {
	return checkSSHSlice(noSSHV.ok((r.FilePath != "" || len(r.Rows) > 0) && isOptLoc(r.FilePath) && isOptID(r.GestureToken), "invalid import"), r.Rows, 1000).err
}

// Validate 校验批量导入脱敏响应的计数与结果行集合边界。
func (r SSHHostImportResponse) Validate() error {
	v := noSSHV.ok(r.ValidCount >= 0 && r.FormulaCount >= 0 && r.ErrorCount >= 0 && r.DuplicateCount >= 0 && r.Imported >= 0 && r.Skipped >= 0, "invalid counts")
	return checkSSHSlice(v, r.Rows, 1000).err
}

// Validate 校验 TOFU 信任主机公钥指纹请求的地址、算法与指纹字段。
func (r SSHTrustHostKeyRequest) Validate() error {
	return sshOK(isOptID(r.HostID) && isSSHAddr(r.Addr) && isDisp(r.KeyType, 64) && isDisp(r.Fingerprint, 256), "invalid host key")
}

// Validate 校验活跃 SSH 连接引用的标识、主机元数据与可选指标快照边界。
func (c SSHConnectionRef) Validate() error {
	return noSSHV.ok(isRef(c.ConnectionID) && isRef(c.HostID) && isSafeNonNeg(c.ConnectedAt) && isDisp(c.HostName, 256), "invalid connection").
		ok(isDisp(c.User, 128) && isSSHAddr(c.Addr) && isOptDisp(c.Group, 256) && isOptDisp(c.Fingerprint, 256), "invalid target").sub(c.Metrics != nil, c.Metrics).err
}

// Validate 校验建连请求的主机 ID 与可选终端行列尺寸范围。
func (r SSHConnectRequest) Validate() error {
	return sshOK(isRef(r.HostID) && r.Cols >= 0 && r.Cols <= 1000 && r.Rows >= 0 && r.Rows <= 500, "invalid connect")
}

// Validate 校验建连响应（已知主机校验活跃会话，TOFU 未知公钥校验地址、算法与指纹）。
func (r SSHConnectResponse) Validate() error {
	if r.HostKeyUnknown {
		return noSSHV.ok(isSSHAddr(r.Addr) && isDisp(r.KeyType, 64) && isDisp(r.Fingerprint, 256), "invalid host key").sub(r.Session.ConnectionID != "", r.Session).err
	}
	return sshV{r.Session.Validate()}.ok(isOptAddr(r.Addr) && isOptDisp(r.KeyType, 64) && isOptDisp(r.Fingerprint, 256), "invalid connect").err
}

// Validate 校验断开连接请求的 connectionId 合法性。
func (r SSHDisconnectRequest) Validate() error { return sshID(r.ConnectionID) }

// Validate 校验活跃会话列表响应的全部会话引用边界。
func (r SSHSessionListResponse) Validate() error { return sshList(r.Sessions) }

// Validate 校验远端命令执行请求的连接 ID、非空命令与超时范围。
func (r SSHRunRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && isOptID(r.CallID) && r.TimeoutSec >= 0 && r.TimeoutSec <= 1800 && isSSHCmd(r.Command), "invalid run")
}

// Validate 校验远端命令执行响应的标识、输出字节上限与耗时边界。
func (r SSHRunResponse) Validate() error {
	return noSSHV.ok(isRef(r.ConnectionID) && isOptAddr(r.Addr) && isOptDisp(r.HostName, 256) && isOptDisp(r.User, 128), "invalid run target").
		ok(isOptDisp(r.UnknownWhy, 64) && isOptDisp(r.DenyReason, 256) && isOptText(r.ProposedCommand, MaxViewTextBytes), "invalid run meta").
		ok(isOptText(r.ExecutedCommand, MaxViewTextBytes) && isSSHOut(r.Output) && isSafeNonNeg(r.DurationMs), "invalid run output").err
}

// Validate 校验待审批命令单脱敏视图的全部身份与命令字段边界。
func (a SSHApprovalView) Validate() error {
	return noSSHV.ok(isRef(a.ApprovalID) && isRef(a.ConnectionID) && isRef(a.HostID) && isOptID(a.CallID) && isOptID(a.SessionID), "invalid approval id").
		ok(isDisp(a.HostName, 256) && isDisp(a.User, 128) && isSSHAddr(a.Addr) && isOptDisp(a.Fingerprint, 256), "invalid approval host").
		ok(isSafeNonNeg(a.CreatedAt) && isSSHCmd(a.Command), "invalid approval command").err
}

// Validate 校验待审批命令列表响应边界。
func (r SSHApprovalListResponse) Validate() error { return sshList(r.Approvals) }

// Validate 校验命令审批决策请求的 approvalId、改写命令与拒绝原因边界。
func (r SSHApprovalResolveRequest) Validate() error {
	return sshOK(isRef(r.ApprovalID) && isOptText(r.EditedCommand, MaxViewTextBytes) && isOptDisp(r.RejectReason, 256), "invalid resolve")
}

// Validate 校验单个 SFTP 文件条目的名称、远端路径、尺寸与时间戳边界。
func (e SSHFileEntry) Validate() error {
	return noSSHV.ok(isDisp(e.Name, 256) && !strings.ContainsAny(e.Name, `/\`) && e.Name != "." && e.Name != "..", "invalid entry name").
		ok(IsSafeSSHRemotePath(e.Path) && isSafeUint(e.Size) && isSafeNonNeg(e.ModTimeUnix), "invalid entry stats").err
}

// Validate 校验远端 SFTP 目录列举请求的连接 ID、可选路径与分页范围。
func (r SSHFileListRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && isOptRem(r.Path) && isSSHPage(r.Offset, r.Limit), "invalid file list")
}

// Validate 校验远端 SFTP 目录分页响应及全部条目安全边界。
func (r SSHFileListResponse) Validate() error {
	v := noSSHV.ok(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.Path) && isOptRem(r.HomeDir) && r.Total >= 0 && isSSHPage(r.Offset, r.Limit), "invalid files")
	return checkSSHSlice(v, r.Items, MaxViewListLimit).err
}

// Validate 校验单条后台 SFTP 传输快照的方向/状态枚举、路径与进度计数边界。
func (t SSHTransferView) Validate() error {
	okSt := t.State == "pending" || t.State == "running" || t.State == "completed" || t.State == "cancelled" || t.State == "failed"
	return noSSHV.ok(isRef(t.TransferID) && isRef(t.ConnectionID) && (t.Direction == "upload" || t.Direction == "download") && okSt, "invalid transfer state").
		ok(IsSafeSSHRemotePath(t.RemotePath) && isSafeSSHPath(t.LocalPath, 4096, true) && isOptDisp(t.Error, 256), "unsafe transfer path").
		ok(isSafeNonNeg(t.BytesDone) && isSafeNonNeg(t.TotalBytes) && isSafeNonNeg(t.UpdatedAtUnix), "invalid transfer stats").err
}

// Validate 校验 SFTP 上传请求的连接 ID、本地路径、远端目录与可选手势令牌。
func (r SSHUploadRequest) Validate() error {
	return sshXfer(r.ConnectionID, r.GestureToken, r.RemoteDir, r.LocalPath)
}

// Validate 校验 SFTP 下载请求的连接 ID、远端文件路径、本地目录与可选手势令牌。
func (r SSHDownloadRequest) Validate() error {
	return sshXfer(r.ConnectionID, r.GestureToken, r.RemotePath, r.LocalDir)
}

// Validate 校验 SFTP 传输列表查询请求的可选连接与传输过滤 ID。
func (r SSHTransferListRequest) Validate() error { return sshOptID(r.ConnectionID, r.TransferID) }

// Validate 校验 SFTP 传输列表响应的全部传输快照边界。
func (r SSHTransferListResponse) Validate() error { return sshList(r.Transfers) }

// Validate 校验取消 SFTP 传输请求的 transferId 合法性。
func (r SSHCancelTransferRequest) Validate() error { return sshID(r.TransferID) }

// Validate 校验远端重命名请求的连接 ID 与新旧安全路径。
func (r SSHRenameRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.OldPath) && IsSafeSSHRemotePath(r.NewPath), "invalid rename")
}

// Validate 校验远端删除请求的连接 ID 与安全路径（拒绝删除根目录 "/"）。
func (r SSHDeleteRequest) Validate() error {
	return sshOK(isRef(r.ConnectionID) && IsSafeSSHRemotePath(r.RemotePath) && r.RemotePath != "/", "invalid delete")
}

// Validate 校验指标轮询启停请求的可选 connectionId。
func (r SSHMetricsActiveRequest) Validate() error { return sshOptID(r.ConnectionID, "") }

// Validate 校验 terminal_session.state 请求的过滤、路径与分页参数。
func (r TerminalSessionStateRequest) Validate() error {
	return sshOK(isOptDisp(r.Group, 256) && isOptDisp(r.Query, 256) && isOptID(r.ConnectionID) && isOptRem(r.SFTPPath) && isSSHPage(r.Offset, r.Limit), "bad state")
}

// Validate 校验 terminal_session.state 汇总响应的全部嵌套脱敏视图边界。
func (r TerminalSessionStateResponse) Validate() error {
	v := noSSHV.ok(r.TotalHosts >= 0 && isOptID(r.ActiveConnectionID) && isOptDisp(r.RecoveredNotice, 256), "invalid state").strs(r.Groups, 200, 256, "bad groups")
	return checkSSHSlice(checkSSHSlice(checkSSHSlice(checkSSHSlice(v, r.Hosts, 200), r.Sessions, 200), r.Approvals, 200), r.Transfers, 200).err
}

// Validate 校验 terminal_session.visibility 通知的可选 connectionId。
func (r TerminalSessionVisibilityRequest) Validate() error { return sshOptID(r.ConnectionID, "") }

// Validate 校验 terminal_session.action 请求的动作标识、可选目标、文本与参数边界。
func (r TerminalSessionActionRequest) Validate() error {
	v := viewCheck{err: sshOK(isRef(r.ActionID) && isOptID(r.ConnectionID) && isOptID(r.HostID) && isOptText(r.Text, MaxViewTextBytes), "invalid action")}
	v.meta(r.Params)
	return v.err
}

// Validate 校验 terminal_session.* 标准动作确认响应的文案、会话引用与草稿文本边界。
func (r TerminalSessionActionResponse) Validate() error {
	return validateActionResp(r.Message, "", r.DraftText, "", r.OpenSessionID, "", "", "", nil)
}
