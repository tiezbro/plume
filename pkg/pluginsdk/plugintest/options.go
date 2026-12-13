// options.go 定义 plugintest.Harness 的构造选项（权限、初始存储、虚拟工作区与能力 stub）及状态检查辅助方法。
package plugintest

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type harnessConfig struct {
	timeout       time.Duration
	sessionID     string
	cwd           string
	concurrency   int
	onEngineEvent func(pluginapi.EngineTurnEvent)
	backend       *fakeBackend
}

// Option 配置纯内存假宿主 Harness 的初始状态与能力 stub。
type Option func(*harnessConfig)

// WithCapabilities 为测试插件授予指定受控宿主能力列表（默认零授权，未授权返回 CodePermissionDenied）。
func WithCapabilities(caps ...pluginapi.Capability) Option {
	return func(c *harnessConfig) {
		for _, cap := range caps {
			c.backend.grantedCaps[cap] = true
		}
	}
}

// WithAllCapabilities 放行全部能力检查，便于聚焦业务主路径测试。
func WithAllCapabilities() Option {
	return func(c *harnessConfig) {
		c.backend.allowAllCaps = true
	}
}

// WithConcurrency 设置握手阶段宿主侧建议的工具通道并发上限（1..8）。
func WithConcurrency(n int) Option {
	return func(c *harnessConfig) {
		c.concurrency = n
	}
}

// WithTimeout 设置测试请求的默认超时时间。
func WithTimeout(d time.Duration) Option {
	return func(c *harnessConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithSessionID 设置测试默认会话 ID。
func WithSessionID(id string) Option {
	return func(c *harnessConfig) {
		if id != "" {
			c.sessionID = id
		}
	}
}

// WithCWD 设置测试默认工作区路径。
func WithCWD(cwd string) Option {
	return func(c *harnessConfig) {
		if cwd != "" {
			c.cwd = cwd
		}
	}
}

// WithSettings 预置内存插件设置项。
func WithSettings(initial map[string]any) Option {
	return func(c *harnessConfig) {
		for k, v := range initial {
			if raw, err := json.Marshal(v); err == nil {
				c.backend.settings[k] = raw
			}
		}
	}
}

// WithStore 预置内存插件持久化 KV 数据。
func WithStore(initial map[string]any) Option {
	return func(c *harnessConfig) {
		for k, v := range initial {
			if raw, err := json.Marshal(v); err == nil {
				c.backend.store[k] = raw
			}
		}
	}
}

// WithSessionStore 为指定会话预置会话级 KV 数据。
func WithSessionStore(sessionID string, initial map[string]any) Option {
	return func(c *harnessConfig) {
		if sessionID == "" {
			sessionID = "default"
		}
		bucket := c.backend.sessionStore[sessionID]
		if bucket == nil {
			bucket = make(map[string]json.RawMessage)
			c.backend.sessionStore[sessionID] = bucket
		}
		for k, v := range initial {
			if raw, err := json.Marshal(v); err == nil {
				bucket[k] = raw
			}
		}
	}
}

// WithWorkspaceFiles 预置虚拟工作区文件及其初始 CAS FileStamp。
func WithWorkspaceFiles(files map[string]string) Option {
	return func(c *harnessConfig) {
		for path, content := range files {
			c.backend.setWorkspaceFile(path, content)
		}
	}
}

// WithSessions 预置可供 sessions.read 查询的内存会话列表。
func WithSessions(sessions ...pluginsdk.SessionSummary) Option {
	return func(c *harnessConfig) {
		for _, s := range sessions {
			if s.ID != "" {
				c.backend.sessions[s.ID] = s
			}
		}
	}
}

// WithApproveHandler 注册自定义人工审批 stub（approval.request）。
func WithApproveHandler(fn func(context.Context, pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error)) Option {
	return func(c *harnessConfig) { c.backend.approveFn = fn }
}

// WithAskHumanHandler 注册自定义人工提问 stub（human.request）。
func WithAskHumanHandler(fn func(context.Context, pluginsdk.AskHumanRequest) (pluginsdk.AskHumanResult, error)) Option {
	return func(c *harnessConfig) { c.backend.askHumanFn = fn }
}

// WithFetchHandler 注册自定义网络代理 stub（net.fetch）。
func WithFetchHandler(fn func(context.Context, pluginsdk.FetchRequest) (pluginsdk.FetchResult, error)) Option {
	return func(c *harnessConfig) { c.backend.fetchFn = fn }
}

// WithExecHandler 注册自定义沙箱命令执行 stub（process.exec）。
func WithExecHandler(fn func(context.Context, pluginsdk.ExecRequest) (pluginsdk.ExecResult, error)) Option {
	return func(c *harnessConfig) { c.backend.execFn = fn }
}

// WithGitHandler 注册自定义工作区只读 Git stub（workspace.git）。
func WithGitHandler(fn func(context.Context, pluginsdk.GitRequest) (pluginsdk.GitResult, error)) Option {
	return func(c *harnessConfig) { c.backend.gitFn = fn }
}

// WithModelCompleteHandler 注册自定义模型补全 stub（model.complete）。
func WithModelCompleteHandler(fn func(context.Context, pluginsdk.ModelCompleteRequest) (pluginsdk.ModelCompleteResult, error)) Option {
	return func(c *harnessConfig) { c.backend.modelCompleteFn = fn }
}

// WithUsageScanHandler 注册自定义用量账本扫描 stub（usage.scan），便于单测覆盖完整明细与游标分页。
func WithUsageScanHandler(fn func(context.Context, pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error)) Option {
	return func(c *harnessConfig) { c.backend.usageScanFn = fn }
}

// WithServiceHandler 注册假宿主中可被插件经 service.call 调用的命名服务 stub。
func WithServiceHandler(service string, fn func(context.Context, pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)) Option {
	return func(c *harnessConfig) { c.backend.serviceFns[service] = fn }
}

// WithCapabilityHandler 覆盖指定能力的默认内存后端实现。
func WithCapabilityHandler(cap pluginapi.Capability, fn func(context.Context, pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error)) Option {
	return func(c *harnessConfig) { c.backend.capFns[cap] = fn }
}

// WithProcessStdioHandler 注册自定义受控子进程 stdio 能力 stub（process.stdio）。
func WithProcessStdioHandler(fn func(context.Context, string, json.RawMessage) (json.RawMessage, error)) Option {
	return func(c *harnessConfig) { c.backend.processStdioFn = fn }
}

// WithEngineEventHandler 注册实时监听插件 engine.turn_event 流式通知的测试回调。
func WithEngineEventHandler(fn func(pluginapi.EngineTurnEvent)) Option {
	return func(c *harnessConfig) { c.onEngineEvent = fn }
}

// WithHostActionHandler 注册自定义 ui.host_action 处理回调，可返回自定义响应 JSON（如 pickDirectory 路径）。
func WithHostActionHandler(fn func(context.Context, uischema.HostAction) (json.RawMessage, error)) Option {
	return func(c *harnessConfig) { c.backend.hostActionFn = fn }
}

// WorkspaceFile 读取虚拟工作区中当前文件内容及其 CAS FileStamp。
func (h *Harness) WorkspaceFile(path string) (string, pluginsdk.FileStamp, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	vf, ok := h.backend.workspace[path]
	return vf.content, vf.stamp, ok
}

// SetWorkspaceFile 写入或更新虚拟工作区文件并返回最新 CAS FileStamp（便于模拟并发修改触发冲突）。
func (h *Harness) SetWorkspaceFile(path, content string) pluginsdk.FileStamp {
	return h.backend.setWorkspaceFile(path, content)
}

// ScratchFile 读取虚拟会话临时区中写入的内容。
func (h *Harness) ScratchFile(name string) (string, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	v, ok := h.backend.scratch[name]
	return v, ok
}

// Artifact 读取虚拟会话产物溢流区中写入的内容。
func (h *Harness) Artifact(name string) (string, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	v, ok := h.backend.artifacts[name]
	return v, ok
}

// SettingValue 读取内存插件设置项的当前原始 JSON 值。
func (h *Harness) SettingValue(key string) (json.RawMessage, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	v, ok := h.backend.settings[key]
	if !ok {
		return nil, false
	}
	cp := make(json.RawMessage, len(v))
	copy(cp, v)
	return cp, true
}

// StoreValue 读取内存插件持久化 KV 的当前原始 JSON 值。
func (h *Harness) StoreValue(key string) (json.RawMessage, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	v, ok := h.backend.store[key]
	if !ok {
		return nil, false
	}
	cp := make(json.RawMessage, len(v))
	copy(cp, v)
	return cp, true
}

// SessionStoreValue 读取指定会话 KV 的当前原始 JSON 值。
func (h *Harness) SessionStoreValue(sessionID, key string) (json.RawMessage, bool) {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	bucket := h.backend.sessionStore[sessionID]
	if bucket == nil {
		return nil, false
	}
	v, ok := bucket[key]
	if !ok {
		return nil, false
	}
	cp := make(json.RawMessage, len(v))
	copy(cp, v)
	return cp, true
}
