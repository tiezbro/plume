// types.go 定义 sshhost 特权引擎的租约模型、脱敏主机与会话快照、审批单、传输状态及哨兵错误。
package sshhost

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// PluginID 为 SSH 运维台保留插件标识，与既有 vault.PluginSecrets 命名空间保持一致。
	PluginID = "plume.ssh"
	// DefaultSSHPort 为默认 SSH 端口。
	DefaultSSHPort = 22
	// DefaultExecOutputLimit 为单次远端命令输出截断上限（64 KiB）。
	DefaultExecOutputLimit = 64 * 1024
	// DefaultExecTimeout 为单次远端命令默认超时时间。
	DefaultExecTimeout = 60 * time.Second
	// DefaultDialTimeout 为 SSH TCP 建连默认超时时间。
	DefaultDialTimeout = 15 * time.Second
	// DefaultTransferProgressInterval 为 SFTP 后台传输进度回调默认节流间隔（50ms）。
	DefaultTransferProgressInterval = 50 * time.Millisecond
)

var (
	// ErrInvalidLease 表示调用方未提供合法插件租约（缺少 PluginID）。
	ErrInvalidLease = errors.New("sshhost: invalid plugin lease")
	// ErrLeaseRevoked 表示调用方所持插件租约已撤销或宿主服务已关闭。
	ErrLeaseRevoked = errors.New("sshhost: plugin lease revoked")
	// ErrLeaseMismatch 表示目标连接、审批单或传输任务不属于当前调用方租约。
	ErrLeaseMismatch = errors.New("sshhost: resource lease mismatch")
	// ErrServiceClosed 表示特权 SSH 宿主服务已关闭。
	ErrServiceClosed = errors.New("sshhost: service closed")
	// ErrHostNotFound 表示目标主机 ID 在加密主机库中不存在。
	ErrHostNotFound = errors.New("sshhost: host not found")
	// ErrSessionNotFound 表示目标 SSH 活跃会话不存在或已断开。
	ErrSessionNotFound = errors.New("sshhost: session not found")
	// ErrPTYUnavailable 表示目标 SSH 会话未开启交互式 PTY 通道。
	ErrPTYUnavailable = errors.New("sshhost: pty unavailable on session")
	// ErrInvalidHost 表示主机必填字段或端口非法。
	ErrInvalidHost = errors.New("sshhost: invalid host config")
	// ErrInvalidArgument 表示请求参数为空或格式非法。
	ErrInvalidArgument = errors.New("sshhost: invalid argument")
	// ErrHostKeyUnknown 表示首次连接尚未在 KnownHosts 中登记指纹。
	ErrHostKeyUnknown = errors.New("sshhost: unknown host key fingerprint")
	// ErrHostKeyMismatch 表示远端主机密钥指纹与 KnownHosts 既有记录不符，拒绝连接。
	ErrHostKeyMismatch = errors.New("sshhost: host key fingerprint mismatch")
	// ErrIdentityChanged 表示审批确认后目标主机账号、地址、指纹或连接状态已发生变更，中止执行。
	ErrIdentityChanged = errors.New("sshhost: target identity changed after confirmation")
	// ErrFolderUploadBlocked 表示 SFTP 上传拒绝目录。
	ErrFolderUploadBlocked = errors.New("sshhost: uploading directories is not allowed")
	// ErrNonRegularUploadBlocked 表示 SFTP 上传拒绝 FIFO、设备文件等非常规文件。
	ErrNonRegularUploadBlocked = errors.New("sshhost: uploading non-regular files is not allowed")
	// ErrUnsafePath 表示路径或文件名包含非法穿越段、分隔符、符号链接逃逸或控制字符。
	ErrUnsafePath = errors.New("sshhost: unsafe path or filename")
	// ErrPathNotAuthorized 表示本地文件或目录未经宿主手势授权，拒绝读写访问。
	ErrPathNotAuthorized = errors.New("sshhost: local path not authorized")
	// ErrSFTPReqIDMismatch 表示 SFTP 响应包的 reqID 与请求 ID 不匹配。
	ErrSFTPReqIDMismatch = errors.New("sshhost: sftp response request id mismatch")
	// ErrNotEmptyDir 表示 SFTP 仅允许删除文件或空目录。
	ErrNotEmptyDir = errors.New("sshhost: directory is not empty")
	// ErrTransferNotFound 表示指定的 SFTP 后台传输任务不存在。
	ErrTransferNotFound = errors.New("sshhost: transfer not found")
	// ErrApprovalUnavailable 表示强制审批通道不可用，拒绝绕过直接执行。
	ErrApprovalUnavailable = errors.New("sshhost: mandatory approval gate unavailable")
	// ErrApprovalDenied 表示操作员拒绝了远端命令审批。
	ErrApprovalDenied = errors.New("sshhost: command denied by operator")
	// ErrApprovalInvalid 表示批准记录缺失最终执行命令或状态不合法。
	ErrApprovalInvalid = errors.New("sshhost: invalid approval record")
)

// Lease 标识一次插件运行实例的租约归属，用于在插件停用、重载或卸载时精准回收资源。
type Lease struct {
	PluginID    string `json:"pluginId"`
	InstanceGen uint64 `json:"instanceGen,omitempty"`
}

// Normalized 返回裁剪首尾空白后的规范化租约副本。
func (l Lease) Normalized() Lease {
	return Lease{
		PluginID:    strings.TrimSpace(l.PluginID),
		InstanceGen: l.InstanceGen,
	}
}

// Valid 报告租约是否包含非空 PluginID。
func (l Lease) Valid() bool {
	return strings.TrimSpace(l.PluginID) != ""
}

// Matches 报告当前租约与 other 是否匹配：须 PluginID 相同，且当任一方 InstanceGen > 0 时要求两者相等。
func (l Lease) Matches(other Lease) bool {
	a := l.Normalized()
	b := other.Normalized()
	if a.PluginID == "" || b.PluginID == "" || a.PluginID != b.PluginID {
		return false
	}
	if a.InstanceGen > 0 || b.InstanceGen > 0 {
		return a.InstanceGen == b.InstanceGen
	}
	return true
}

// HostKeyUnknownError 携带首次连接时的目标地址、密钥算法与 SHA256 指纹，供界面核对后决定是否信任。
type HostKeyUnknownError struct {
	Addr        string
	KeyType     string
	Fingerprint string
}

// Error 返回包含目标地址、密钥算法与指纹的提示文本。
func (e *HostKeyUnknownError) Error() string {
	return fmt.Sprintf("首次连接主机 %s（%s），请核对指纹：%s", e.Addr, e.KeyType, e.Fingerprint)
}

// Unwrap 返回对应的哨兵错误 ErrHostKeyUnknown。
func (e *HostKeyUnknownError) Unwrap() error { return ErrHostKeyUnknown }

// HostKeyMismatchError 携带历史已信任指纹与当前远端指纹，严格阻断潜在中间人攻击。
type HostKeyMismatchError struct {
	Addr       string
	KeyType    string
	ExpectedFP string
	ActualFP   string
}

// Error 返回包含期望指纹与实际指纹的阻断提示文本。
func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("主机 %s 指纹发生变更（已信任 %s，当前 %s），已拒绝连接", e.Addr, e.ExpectedFP, e.ActualFP)
}

// Unwrap 返回对应的哨兵错误 ErrHostKeyMismatch。
func (e *HostKeyMismatchError) Unwrap() error { return ErrHostKeyMismatch }

// MapPluginError 将 sshhost 哨兵错误映射为稳定的 pluginapi.Error 错误码。
func MapPluginError(err error) *pluginapi.Error {
	if err == nil {
		return nil
	}
	var apiErr *pluginapi.Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	switch {
	case errors.Is(err, ErrPathNotAuthorized),
		errors.Is(err, ErrLeaseRevoked),
		errors.Is(err, ErrLeaseMismatch),
		errors.Is(err, ErrApprovalDenied),
		errors.Is(err, ErrApprovalUnavailable),
		errors.Is(err, ErrHostKeyUnknown),
		errors.Is(err, ErrHostKeyMismatch),
		errors.Is(err, ErrIdentityChanged):
		return pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	case errors.Is(err, ErrHostNotFound),
		errors.Is(err, ErrSessionNotFound),
		errors.Is(err, ErrTransferNotFound):
		return pluginapi.NewError(pluginapi.CodeNotFound, err.Error())
	case errors.Is(err, ErrInvalidLease),
		errors.Is(err, ErrInvalidHost),
		errors.Is(err, ErrInvalidArgument),
		errors.Is(err, ErrUnsafePath),
		errors.Is(err, ErrFolderUploadBlocked),
		errors.Is(err, ErrNonRegularUploadBlocked),
		errors.Is(err, ErrNotEmptyDir),
		errors.Is(err, ErrXLSXLimitExceeded):
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	case errors.Is(err, ErrServiceClosed):
		return pluginapi.NewError(pluginapi.CodeProcessExited, err.Error())
	default:
		return pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
}

// Host 保存加密主机库内部记录（含仅用于宿主建连认证的密码与密钥口令，对外绝不直接返回）。
type Host struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Group           string   `json:"group,omitempty"`
	Address         string   `json:"address"`
	Port            int      `json:"port"`
	User            string   `json:"user"`
	AuthType        string   `json:"authType,omitempty"`
	Password        string   `json:"password,omitempty"`
	KeyPath         string   `json:"keyPath,omitempty"`
	Passphrase      string   `json:"passphrase,omitempty"`
	ProxyJump       string   `json:"proxyJump,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	Favorite        bool     `json:"favorite,omitempty"`
	Notes           string   `json:"notes,omitempty"`
	LastConnectedAt int64    `json:"lastConnectedAt,omitempty"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`
}

// JoinEndpoint 规范化拼装 host:port（域名小写归一），兼容 IPv4、域名与带/不带方括号的 IPv6 地址。
func JoinEndpoint(address string, port int) string {
	if port <= 0 {
		port = DefaultSSHPort
	}
	addr := strings.TrimSpace(address)
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		addr = addr[1 : len(addr)-1]
	}
	addr = strings.ToLower(addr)
	return net.JoinHostPort(addr, strconv.Itoa(port))
}

// Endpoint 返回主机的规范化 host:port 地址。
func (h Host) Endpoint() string {
	return JoinEndpoint(h.Address, h.Port)
}

// PublicHost 是面向插件、界面与 AI 工具的脱敏主机视图，结构上彻底不含任何密码、口令或私钥内容。
type PublicHost struct {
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

// Endpoint 返回脱敏主机的规范化 host:port 地址。
func (h PublicHost) Endpoint() string {
	return JoinEndpoint(h.Address, h.Port)
}

// KnownHost 记录经 TOFU 核验信任的远端主机公钥指纹。
type KnownHost struct {
	Addr        string `json:"addr"`
	KeyType     string `json:"keyType"`
	Fingerprint string `json:"fingerprint"`
	AddedAt     int64  `json:"addedAt"`
}

// HostInput 描述新建或编辑主机的提交表单（编辑时 Password/Passphrase 为空表示保持原密文不变）。
type HostInput struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name"`
	Group      string   `json:"group,omitempty"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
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

// MetricsSnapshot 保存单台远端主机最近一次采集的 CPU/内存/磁盘/网速快照。
type MetricsSnapshot struct {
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

// SFTPEntry 描述 SFTP 目录列表中的单个文件或目录条目。
type SFTPEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    uint64    `json:"size"`
	IsDir   bool      `json:"isDir"`
	Mode    uint32    `json:"mode"`
	ModTime time.Time `json:"modTime"`
}

// ImportRow 描述宿主内解析 Excel 批量导入预览中的单行校验结果（含仅在宿主内消费的密码）。
type ImportRow struct {
	RowNum     int
	Name       string
	Address    string
	Port       int
	User       string
	Password   string
	Group      string
	Tags       []string
	Notes      string
	HasFormula bool
	Duplicate  bool
	Selectable bool
	Selected   bool
	Reason     string
}

// PublicImportRow 描述对外返回的脱敏 Excel 导入预览行，结构上彻底不含密码字段。
type PublicImportRow struct {
	RowNum      int      `json:"rowNum"`
	Name        string   `json:"name"`
	Address     string   `json:"address"`
	Port        int      `json:"port"`
	User        string   `json:"user"`
	HasPassword bool     `json:"hasPassword"`
	Group       string   `json:"group,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	HasFormula  bool     `json:"hasFormula,omitempty"`
	Duplicate   bool     `json:"duplicate,omitempty"`
	Selectable  bool     `json:"selectable"`
	Selected    bool     `json:"selected"`
	Reason      string   `json:"reason,omitempty"`
}

// ImportPreview 汇总一次宿主内 .xlsx 解析预览结果。
type ImportPreview struct {
	Path         string
	Rows         []ImportRow
	ValidCount   int
	FormulaCount int
	ErrorCount   int
	DuplicateCnt int
}

// PublicImportPreview 汇总一次对外可见的脱敏 .xlsx 解析预览结果（零密码字段）。
type PublicImportPreview struct {
	Path         string            `json:"path"`
	Rows         []PublicImportRow `json:"rows"`
	ValidCount   int               `json:"validCount"`
	FormulaCount int               `json:"formulaCount"`
	ErrorCount   int               `json:"errorCount"`
	DuplicateCnt int               `json:"duplicateCount"`
}

// ImportCommitResult 汇总一次主机批量导入落盘的结果（零密码字段）。
type ImportCommitResult struct {
	Imported int          `json:"imported"`
	Skipped  int          `json:"skipped"`
	Hosts    []PublicHost `json:"hosts,omitempty"`
}

// SessionSnapshot 描述一条活跃 SSH 会话的只读脱敏快照（绑定租约且绝不含明文凭据）。
type SessionSnapshot struct {
	ConnectionID string          `json:"connectionId"`
	Lease        Lease           `json:"lease"`
	HostID       string          `json:"hostId"`
	Name         string          `json:"name"`
	Group        string          `json:"group,omitempty"`
	User         string          `json:"user"`
	Addr         string          `json:"addr"`
	Fingerprint  string          `json:"fingerprint"`
	Connected    bool            `json:"connected"`
	ConnectedAt  int64           `json:"connectedAt"`
	Metrics      MetricsSnapshot `json:"metrics,omitempty"`
}

// ApprovalStatus 表示远端命令强制审批单的生命周期状态。
type ApprovalStatus string

const (
	// ApprovalPending 表示审批单正在等待人工裁决。
	ApprovalPending ApprovalStatus = "pending"
	// ApprovalApproved 表示操作员已批准执行并锁定 FinalCommand。
	ApprovalApproved ApprovalStatus = "approved"
	// ApprovalDenied 表示操作员拒绝、连接断开或租约撤销导致审批被拒绝。
	ApprovalDenied ApprovalStatus = "denied"
	// ApprovalCanceled 表示请求上下文取消导致审批中止。
	ApprovalCanceled ApprovalStatus = "canceled"
)

// ApprovalRequest 描述一条等待人工确认的远端命令审批单，完整锁定租约、连接身份、指纹与命令。
type ApprovalRequest struct {
	ApprovalID      string `json:"approvalId"`
	CallID          string `json:"callId,omitempty"`
	Lease           Lease  `json:"lease"`
	SessionID       string `json:"sessionId,omitempty"`
	ConnectionID    string `json:"connectionId"`
	HostID          string `json:"hostId"`
	HostName        string `json:"hostName"`
	User            string `json:"user"`
	Addr            string `json:"addr"`
	Fingerprint     string `json:"fingerprint"`
	ProposedCommand string `json:"proposedCommand"`
	FinalCommand    string `json:"finalCommand,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
}

// ApprovalRecord 持久化锁定单条审批单的完整身份快照、批准后的 FinalCommand 与裁决状态。
type ApprovalRecord struct {
	ApprovalID      string         `json:"approvalId"`
	CallID          string         `json:"callId,omitempty"`
	Lease           Lease          `json:"lease"`
	SessionID       string         `json:"sessionId,omitempty"`
	ConnectionID    string         `json:"connectionId"`
	HostID          string         `json:"hostId"`
	HostName        string         `json:"hostName"`
	User            string         `json:"user"`
	Addr            string         `json:"addr"`
	Fingerprint     string         `json:"fingerprint"`
	ProposedCommand string         `json:"proposedCommand"`
	FinalCommand    string         `json:"finalCommand,omitempty"`
	CreatedAt       int64          `json:"createdAt"`
	ResolvedAt      int64          `json:"resolvedAt,omitempty"`
	Status          ApprovalStatus `json:"status"`
	RejectReason    string         `json:"rejectReason,omitempty"`
}

// ApprovalDecision 描述人工在审批卡上提交的决策（批准时允许修改最终实际执行命令）。
type ApprovalDecision struct {
	Approved      bool   `json:"approved"`
	EditedCommand string `json:"editedCommand,omitempty"`
	RejectReason  string `json:"rejectReason,omitempty"`
}

// ExecOutcome 描述单次远端命令执行结果，精确区分明确完成与「未知（unknown）」状态。
type ExecOutcome struct {
	Output     string
	ExitCode   int
	Unknown    bool
	UnknownWhy string
	Truncated  bool
	DurationMS int64
	Err        error
}

// RunCommandRequest 描述通过特权引擎发起的一次强制审批远端命令执行请求。
type RunCommandRequest struct {
	Lease        Lease         `json:"lease"`
	CallID       string        `json:"callId,omitempty"`
	SessionID    string        `json:"sessionId,omitempty"`
	ConnectionID string        `json:"connectionId"`
	Command      string        `json:"command"`
	Timeout      time.Duration `json:"timeout,omitempty"`
	MaxBytes     int           `json:"maxBytes,omitempty"`
}

// RunCommandResult 描述经强制审批与发前二次核验后执行远端命令的结构化脱敏结果。
type RunCommandResult struct {
	Approval        ApprovalRecord `json:"approval"`
	ConnectionID    string         `json:"connectionId"`
	HostID          string         `json:"hostId"`
	HostName        string         `json:"hostName"`
	User            string         `json:"user"`
	Addr            string         `json:"addr"`
	Fingerprint     string         `json:"fingerprint"`
	ProposedCommand string         `json:"proposedCommand"`
	ExecutedCommand string         `json:"executedCommand"`
	Status          string         `json:"status"`
	Output          string         `json:"output,omitempty"`
	ExitCode        int            `json:"exitCode"`
	Unknown         bool           `json:"unknown,omitempty"`
	UnknownWhy      string         `json:"unknownWhy,omitempty"`
	Truncated       bool           `json:"truncated,omitempty"`
	DurationMS      int64          `json:"durationMs"`
	Error           string         `json:"error,omitempty"`
}

// TransferDirection 标识后台 SFTP 流式传输方向。
type TransferDirection string

const (
	// TransferUpload 表示本地文件向远端目录的流式上传。
	TransferUpload TransferDirection = "upload"
	// TransferDownload 表示远端文件向本地授权目录的流式下载。
	TransferDownload TransferDirection = "download"
)

// TransferState 标识后台 SFTP 流式传输任务状态。
type TransferState string

const (
	// TransferPending 表示传输任务已登记待启动。
	TransferPending TransferState = "pending"
	// TransferRunning 表示传输任务正在流式收发数据。
	TransferRunning TransferState = "running"
	// TransferCompleted 表示传输任务已成功完成。
	TransferCompleted TransferState = "completed"
	// TransferFailed 表示传输任务因 I/O 或协议错误失败。
	TransferFailed TransferState = "failed"
	// TransferCanceled 表示传输任务因主动取消、断连或租约撤销而中止。
	TransferCanceled TransferState = "cancelled"
)

// IsTerminal 报告该传输状态是否为终态（completed / failed / cancelled）。
func (s TransferState) IsTerminal() bool {
	return s == TransferCompleted || s == TransferFailed || s == TransferCanceled
}

// TransferSnapshot 描述一条后台 SFTP 流式传输任务的只读快照。
type TransferSnapshot struct {
	TransferID    string            `json:"transferId"`
	ConnectionID  string            `json:"connectionId"`
	Lease         Lease             `json:"lease"`
	Direction     TransferDirection `json:"direction"`
	RemotePath    string            `json:"remotePath"`
	LocalPath     string            `json:"localPath"`
	BytesDone     int64             `json:"bytesDone"`
	TotalBytes    int64             `json:"totalBytes"`
	State         TransferState     `json:"state"`
	Error         string            `json:"error,omitempty"`
	UpdatedAtUnix int64             `json:"updatedAtUnix"`
}

// TransferProgressCallback 在后台 SFTP 传输状态变更或达到节流周期时回调通知宿主。
type TransferProgressCallback func(TransferSnapshot)

// ToPluginAPI 将主机监控快照转换为 pluginapi 线协议脱敏视图。
func (m MetricsSnapshot) ToPluginAPI() pluginapi.SSHMetricsSnapshot {
	return pluginapi.SSHMetricsSnapshot{
		CPUPercent:     m.CPUPercent,
		MemUsedBytes:   m.MemUsedBytes,
		MemTotalBytes:  m.MemTotalBytes,
		DiskUsedBytes:  m.DiskUsedBytes,
		DiskTotalBytes: m.DiskTotalBytes,
		NetRxBps:       m.NetRxBps,
		NetTxBps:       m.NetTxBps,
		UpdatedAt:      m.UpdatedAt,
		Err:            m.Err,
	}
}

// ToPluginAPI 将传输任务快照转换为 pluginapi 线协议脱敏视图。
func (t TransferSnapshot) ToPluginAPI() pluginapi.SSHTransferView {
	return pluginapi.SSHTransferView{
		TransferID:    t.TransferID,
		ConnectionID:  t.ConnectionID,
		Direction:     string(t.Direction),
		RemotePath:    t.RemotePath,
		LocalPath:     t.LocalPath,
		BytesDone:     max(int64(0), t.BytesDone),
		TotalBytes:    max(int64(0), t.TotalBytes),
		State:         string(t.State),
		Error:         t.Error,
		UpdatedAtUnix: max(int64(0), t.UpdatedAtUnix),
	}
}
