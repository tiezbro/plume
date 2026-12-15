// clients.go 定义核心宿主能力的类型化客户端与请求/响应模型（密钥、设置、KV、工作区 CAS、命令、审批、提问与网络代理）。
package pluginsdk

import (
	"context"
	"encoding/json"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// SecretsClient 封装插件隔离密钥库（secrets.seal / secrets.unseal）。
type SecretsClient struct {
	host      *Host
	callID    string
	sessionID string
}

// Seal 使用宿主按插件 ID 派生的子密钥加密明文，返回不透明密文串。
func (c *SecretsClient) Seal(ctx context.Context, plaintext string) (string, error) {
	var resp struct {
		Sealed string `json:"sealed"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapSecretsSeal, "seal", c.callID, c.sessionID, map[string]string{"plaintext": plaintext}, &resp)
	return resp.Sealed, err
}

// Unseal 解密此前由本插件 Seal 生成的密文串。
func (c *SecretsClient) Unseal(ctx context.Context, sealed string) (string, error) {
	var resp struct {
		Plaintext string `json:"plaintext"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapSecretsUnseal, "unseal", c.callID, c.sessionID, map[string]string{"sealed": sealed}, &resp)
	return resp.Plaintext, err
}

// SettingsClient 封装宿主持久化的插件配置（settings.read / settings.write）。
type SettingsClient struct {
	host      *Host
	callID    string
	sessionID string
}

// Get 读取指定设置项的原始 JSON 值及是否存在标记。
func (c *SettingsClient) Get(ctx context.Context, key string) (json.RawMessage, bool, error) {
	var resp struct {
		Found bool            `json:"found"`
		Value json.RawMessage `json:"value"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapSettingsRead, "get", c.callID, c.sessionID, map[string]string{"key": key}, &resp)
	return resp.Value, resp.Found, err
}

// Set 写入指定设置项的 JSON 值（由宿主按清单配置校验并原子落盘）。
func (c *SettingsClient) Set(ctx context.Context, key string, value any) error {
	return c.host.callCapabilityJSON(ctx, pluginapi.CapSettingsWrite, "set", c.callID, c.sessionID, map[string]any{"key": key, "value": value}, nil)
}

// KVClient 封装插件级持久化键值存储（store.read / store.write）。
type KVClient struct {
	host      *Host
	callID    string
	sessionID string
}

// Get 读取插件持久化 KV 中的原始 JSON 值及是否存在标记。
func (c *KVClient) Get(ctx context.Context, key string) (json.RawMessage, bool, error) {
	var resp struct {
		Found bool            `json:"found"`
		Value json.RawMessage `json:"value"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapStoreRead, "get", c.callID, c.sessionID, map[string]string{"key": key}, &resp)
	return resp.Value, resp.Found, err
}

// Set 写入插件持久化 KV 键值对。
func (c *KVClient) Set(ctx context.Context, key string, value any) error {
	return c.host.callCapabilityJSON(ctx, pluginapi.CapStoreWrite, "set", c.callID, c.sessionID, map[string]any{"key": key, "value": value}, nil)
}

// Delete 删除插件持久化 KV 中的指定键。
func (c *KVClient) Delete(ctx context.Context, key string) error {
	return c.host.callCapabilityJSON(ctx, pluginapi.CapStoreWrite, "delete", c.callID, c.sessionID, map[string]string{"key": key}, nil)
}

// SessionKVClient 封装绑定单个会话生命周期的临时键值存储（session_store.read / session_store.write）。
type SessionKVClient struct {
	host      *Host
	callID    string
	sessionID string
}

// Get 读取当前会话 KV 中的原始 JSON 值及是否存在标记。
func (c *SessionKVClient) Get(ctx context.Context, key string) (json.RawMessage, bool, error) {
	var resp struct {
		Found bool            `json:"found"`
		Value json.RawMessage `json:"value"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapSessionStoreRead, "get", c.callID, c.sessionID, map[string]string{"key": key}, &resp)
	return resp.Value, resp.Found, err
}

// Set 写入当前会话 KV 键值对。
func (c *SessionKVClient) Set(ctx context.Context, key string, value any) error {
	return c.host.callCapabilityJSON(ctx, pluginapi.CapSessionStoreWrite, "set", c.callID, c.sessionID, map[string]any{"key": key, "value": value}, nil)
}

// Delete 删除当前会话 KV 中的指定键。
func (c *SessionKVClient) Delete(ctx context.Context, key string) error {
	return c.host.callCapabilityJSON(ctx, pluginapi.CapSessionStoreWrite, "delete", c.callID, c.sessionID, map[string]string{"key": key}, nil)
}

// FileStamp 描述工作区文件乐观 CAS 提交使用的版本戳（mtime + size + sha256）。
type FileStamp struct {
	MtimeUnixNano int64  `json:"mtimeUnixNano"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
}

// FileReadResult 是工作区文件读取或乐观锁读取的返回结果。
type FileReadResult struct {
	Path    string    `json:"path"`
	Content string    `json:"content"`
	Stamp   FileStamp `json:"stamp"`
}

// FileCommitRequest 描述基于 FileStamp 的工作区文件乐观 CAS 写入请求。
type FileCommitRequest struct {
	Path          string     `json:"path"`
	Content       string     `json:"content"`
	ExpectedStamp *FileStamp `json:"expectedStamp,omitempty"`
	Create        bool       `json:"create,omitempty"`
}

// FileCommitResult 是工作区文件 CAS 写入成功后的最新文件版本戳。
type FileCommitResult struct {
	Path  string    `json:"path"`
	Stamp FileStamp `json:"stamp"`
}

// GitRequest 描述只读工作区 Git 查询请求（workspace.git）。
type GitRequest struct {
	Op     string   `json:"op"`
	CWD    string   `json:"cwd,omitempty"`
	Path   string   `json:"path,omitempty"`
	Staged bool     `json:"staged,omitempty"`
	Limit  int      `json:"limit,omitempty"`
	Args   []string `json:"args,omitempty"`
}

// GitResult 是只读工作区 Git 查询结果（所有 op 含 log 恒返回 JSON 对象）。
type GitResult struct {
	Output  string            `json:"output"`
	Branch  string            `json:"branch,omitempty"`
	Dirty   bool              `json:"dirty,omitempty"`
	Entries []json.RawMessage `json:"entries,omitempty"`
}

// WorkspaceClient 封装工作区文件读写 CAS、临时区写入、产物溢流与只读 Git 查询能力。
type WorkspaceClient struct {
	host      *Host
	callID    string
	sessionID string
}

// Read 只读工作区文件（workspace.read）。
func (c *WorkspaceClient) Read(ctx context.Context, path string) (FileReadResult, error) {
	var out FileReadResult
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapWorkspaceRead, "read", c.callID, c.sessionID, map[string]string{"path": path}, &out)
	return out, err
}

// FileReadLock 读取工作区文件并获取乐观 CAS 所需的 FileStamp（workspace.file_read_lock）。
func (c *WorkspaceClient) FileReadLock(ctx context.Context, path string) (FileReadResult, error) {
	var out FileReadResult
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapWorkspaceFileLock, "read_lock", c.callID, c.sessionID, map[string]string{"path": path}, &out)
	return out, err
}

// FileCommit 以乐观 CAS 提交工作区文件改动（workspace.file_commit）。
func (c *WorkspaceClient) FileCommit(ctx context.Context, req FileCommitRequest) (FileCommitResult, error) {
	var out FileCommitResult
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapWorkspaceFileWrite, "commit", c.callID, c.sessionID, req, &out)
	return out, err
}

// ScratchWrite 向当前会话临时区写入内容并返回 scratch:// 引用（scratch.write）。
func (c *WorkspaceClient) ScratchWrite(ctx context.Context, name, content string) (string, error) {
	var resp struct {
		URI string `json:"uri"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapScratchWrite, "write", c.callID, c.sessionID, map[string]string{"name": name, "content": content}, &resp)
	return resp.URI, err
}

// ArtifactSpill 将大体积工具输出外置到当前会话产物区并返回 artifact:// 引用（artifact.spill）。
func (c *WorkspaceClient) ArtifactSpill(ctx context.Context, name, content, mimeType string) (string, error) {
	var resp struct {
		URI string `json:"uri"`
	}
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapArtifactSpill, "spill", c.callID, c.sessionID, map[string]string{
		"name":     name,
		"content":  content,
		"mimeType": mimeType,
	}, &resp)
	return resp.URI, err
}

// Git 执行受控只读工作区 Git 查询（workspace.git）。
func (c *WorkspaceClient) Git(ctx context.Context, req GitRequest) (GitResult, error) {
	var out GitResult
	err := c.host.callCapabilityJSON(ctx, pluginapi.CapWorkspaceGit, "git", c.callID, c.sessionID, req, &out)
	return out, err
}

// ExecRequest 描述经宿主沙箱执行的命令请求（process.exec）。
type ExecRequest struct {
	Command       string            `json:"command"`
	Args          []string          `json:"args,omitempty"`
	CWD           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	TimeoutMs     int               `json:"timeoutMs,omitempty"`
	RecordChanges bool              `json:"recordChanges,omitempty"`
}

// ExecResult 是沙箱命令执行结果。
type ExecResult struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

// ApproveOpKind 等类型透明重导出自 pluginapi，确保插件 SDK 与宿主共享唯一审批契约。
type (
	ApproveOpKind       = pluginapi.ApproveOpKind
	ApproveEnforcement  = pluginapi.ApproveEnforcement
	ApproveDecisionKind = pluginapi.ApproveDecisionKind
	ApproveRequest      = pluginapi.ApproveRequest
	ApproveResult       = pluginapi.ApproveResult
)

// ApproveOpRead 等审批操作类别、执行约束层级与裁决结果常量透明重导出自 pluginapi。
const (
	ApproveOpRead    = pluginapi.ApproveOpRead
	ApproveOpWrite   = pluginapi.ApproveOpWrite
	ApproveOpBash    = pluginapi.ApproveOpBash
	ApproveOpNetwork = pluginapi.ApproveOpNetwork
	ApproveOpConfirm = pluginapi.ApproveOpConfirm

	EnforcementSandboxed           = pluginapi.EnforcementSandboxed
	EnforcementUnsandboxed         = pluginapi.EnforcementUnsandboxed
	EnforcementNativeAutoEscalated = pluginapi.EnforcementNativeAutoEscalated

	ApproveDecisionAutoAllowed = pluginapi.ApproveDecisionAutoAllowed
	ApproveDecisionAllowOnce   = pluginapi.ApproveDecisionAllowOnce
	ApproveDecisionAlwaysAllow = pluginapi.ApproveDecisionAlwaysAllow
	ApproveDecisionDenied      = pluginapi.ApproveDecisionDenied
	ApproveDecisionPolicyDeny  = pluginapi.ApproveDecisionPolicyDeny
)

// AskHumanRequest 描述非审批人工提问请求（human.request）。
type AskHumanRequest struct {
	Question         string   `json:"question"`
	Placeholder      string   `json:"placeholder,omitempty"`
	Options          []string `json:"options,omitempty"`
	SelectionMode    string   `json:"selectionMode,omitempty"`
	AllowCustomInput bool     `json:"allowCustomInput,omitempty"`
	AllowSkip        bool     `json:"allowSkip,omitempty"`
	Multiline        bool     `json:"multiline,omitempty"`
	ActionURL        string   `json:"actionUrl,omitempty"`
	ActionLabel      string   `json:"actionLabel,omitempty"`
}

// AskHumanResult 是人工提问通道返回的用户回答。
type AskHumanResult struct {
	Answered bool     `json:"answered"`
	Answer   string   `json:"answer,omitempty"`
	Answers  []string `json:"answers,omitempty"`
	Declined bool     `json:"declined,omitempty"`
	Skipped  bool     `json:"skipped,omitempty"`
	Expired  bool     `json:"expired,omitempty"`
}

// FetchRequest 描述经宿主网络代理发起的 HTTP(S) 请求（net.fetch）。
type FetchRequest struct {
	Method    string            `json:"method,omitempty"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	TimeoutMs int               `json:"timeoutMs,omitempty"`
}

// FetchResult 是宿主网络代理返回的 HTTP(S) 响应。
type FetchResult struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body"`
}
