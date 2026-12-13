// types.go 定义 Phase 4 高阶能力网关（SessionAccess、Steward 代管、模型/媒体/资源/Git/变更/回收站）的共享依赖接口与总装入口。
package capext

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/resources"
	"plume/internal/plugin/runtime/capimpl"
	"plume/internal/plugin/runtime/extproviders"
)

// CapEngineList 直接复用公共契约 pluginapi.CapEngineList（"engine.list"）。
const CapEngineList = pluginapi.CapEngineList

// EngineLister 抽象只读智能体引擎注册表查询源（*extproviders.AgentRegistry 天然实现此接口）。
type EngineLister interface {
	ListAgents() []extproviders.AgentInfo
	CachedModelsForAgent(agentID string) []extproviders.AgentModel
}

var _ EngineLister = (*extproviders.AgentRegistry)(nil)

// EngineModelSummary 描述 engine.list 返回的单条只读脱敏模型摘要（绝不含密钥、BaseURL 或本地私有路径）。
type EngineModelSummary struct {
	ModelID          string `json:"modelId"`
	Name             string `json:"name"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	MaxOutputTokens  int    `json:"maxOutputTokens,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
	SupportsImages   bool   `json:"supportsImages,omitempty"`
	SupportsTools    bool   `json:"supportsTools,omitempty"`
}

// EngineListItem 描述 engine.list 返回的单条只读脱敏已注册智能体引擎摘要。
type EngineListItem struct {
	ID           string                       `json:"id"`
	PluginID     string                       `json:"pluginId,omitempty"`
	EngineID     string                       `json:"engineId,omitempty"`
	Builtin      bool                         `json:"builtin,omitempty"`
	DisplayName  string                       `json:"displayName"`
	Description  string                       `json:"description,omitempty"`
	Icon         string                       `json:"icon,omitempty"`
	ModelMode    pluginapi.EngineModelMode    `json:"modelMode"`
	Capabilities pluginapi.EngineCapabilities `json:"capabilities"`
	NativeTools  []string                     `json:"nativeTools,omitempty"`
	Status       string                       `json:"status"`
	ModelCount   int                          `json:"modelCount"`
	Models       []EngineModelSummary         `json:"models,omitempty"`
	ErrorSummary string                       `json:"errorSummary,omitempty"`
}

// AuditEntry 描述 capext 能力网关单次调用的脱敏审计日志记录（带脱敏 turnId / rootSessionID，绝不记录明文载荷）。
type AuditEntry struct {
	PluginID      string `json:"pluginId"`
	Capability    string `json:"capability"`
	Action        string `json:"action,omitempty"`
	TurnID        string `json:"turnId,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	RootSessionID string `json:"rootSessionId,omitempty"`
	OK            bool   `json:"ok"`
	ErrorCode     string `json:"errorCode,omitempty"`
	ErrorSummary  string `json:"errorSummary,omitempty"`
}

// WakeupScheduleRequest 描述插件为指定会话创建延迟唤醒或定时轮询的参数。
type WakeupScheduleRequest struct {
	SessionID    string `json:"sessionId,omitempty"`
	CallID       string `json:"callId,omitempty"`
	Prompt       string `json:"prompt"`
	Reason       string `json:"reason,omitempty"`
	DelaySeconds int    `json:"delaySeconds,omitempty"`
	CronExpr     string `json:"cron,omitempty"`
	Recurring    bool   `json:"recurring,omitempty"`
}

// WakeupInfo 描述已成功创建的会话唤醒项快照。
type WakeupInfo struct {
	ID        string `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	Kind      string `json:"kind,omitempty"`
	CronExpr  string `json:"cron,omitempty"`
	Recurring bool   `json:"recurring,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
	Reason    string `json:"reason,omitempty"`
	NextAt    string `json:"nextAt,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Clamped   bool   `json:"clamped,omitempty"`
}

// SessionOps 抽象宿主侧超出只读 session.Store 的动态会话与子会话控制操作。
type SessionOps interface {
	ListJobs(ctx context.Context, sessionID string) (any, error)
	StopJob(ctx context.Context, sessionID, jobID string) error
	JobOutput(ctx context.Context, sessionID, jobID string) (string, error)
	ScratchDir(ctx context.Context, sessionID string) (string, error)
	ListWakeups(ctx context.Context, sessionID string) (any, error)
	ScheduleWakeup(ctx context.Context, req WakeupScheduleRequest) (WakeupInfo, error)
	CancelWakeup(ctx context.Context, sessionID, wakeupID string) error
	CompactSession(ctx context.Context, sessionID, instructions string) (any, error)
	LaunchSession(ctx context.Context, params json.RawMessage) (any, error)
	StartSession(ctx context.Context, sessionID, prompt string) (any, error)
	WaitSession(ctx context.Context, sessionID string, timeout time.Duration) (any, error)
	ReportSession(ctx context.Context, sessionID string) (any, error)
	SteerSession(ctx context.Context, sessionID, text string) error
	SendSession(ctx context.Context, sessionID, text string) (turnID string, err error)
	DraftSession(ctx context.Context, sessionID, text string) error
	StopSession(ctx context.Context, sessionID string) error
	ListModels(ctx context.Context) (any, error)
	ListProjects(ctx context.Context) (any, error)
	PendingApproval(ctx context.Context, sessionID string) (any, error)
}

// StewardOps 抽象 Steward 独占代管激活后的受控写操作（强制标注未核实来源、永禁 always_allow）。
type StewardOps interface {
	PostMessage(ctx context.Context, pluginID, sessionID, text, sourceNotice string) (any, error)
	RespondApproval(ctx context.Context, pluginID, sessionID, approvalID, decision string) error
	AnswerHuman(ctx context.Context, pluginID, sessionID, requestID string, answer json.RawMessage) error
	StopSession(ctx context.Context, pluginID, sessionID string) error
}

// ModelOps 抽象模型文本补全、生图与用量扫描代理（插件绝不接触明文 API Key）。
type ModelOps interface {
	Complete(ctx context.Context, req ModelCompleteRequest) (ModelCompleteResponse, error)
	GenerateImage(ctx context.Context, req ModelImageRequest) (ModelImageResponse, error)
	ScanUsage(ctx context.Context, req UsageScanRequest) (json.RawMessage, error)
}

// ModelCompleteRequest 描述插件通过宿主模型管线发起的一次文本补全请求。
type ModelCompleteRequest struct {
	Model       string        `json:"model,omitempty"`
	System      string        `json:"system,omitempty"`
	Messages    []llm.Message `json:"messages"`
	MaxTokens   int           `json:"maxTokens,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
}

// ModelCompleteResponse 返回脱敏后的模型补全文本与用量计数。
type ModelCompleteResponse struct {
	Text         string `json:"text"`
	Model        string `json:"model,omitempty"`
	InputTokens  int    `json:"inputTokens,omitempty"`
	OutputTokens int    `json:"outputTokens,omitempty"`
}

// ModelImageRequest 描述插件发起的图像生成请求（含可选调用方会话 ID 以便落盘至对应会话媒体目录）。
type ModelImageRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Prompt    string `json:"prompt"`
	Model     string `json:"model,omitempty"`
	Size      string `json:"size,omitempty"`
}

// ImageResult 描述模型生图返回的单张落盘媒体元信息（对齐 model.image 线协议 images 数组条目）。
type ImageResult struct {
	Ref     string `json:"ref"`
	MIME    string `json:"mime,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Caption string `json:"caption,omitempty"`
}

// ModelImageResponse 返回经宿主落盘后的媒体引用列表；同时兼容仅填充单张 MediaRef/MIME 的实现。
type ModelImageResponse struct {
	Images   []ImageResult `json:"images,omitempty"`
	MediaRef string        `json:"mediaRef,omitempty"`
	MIME     string        `json:"mime,omitempty"`
}

// UsageScanRequest 描述插件发起的花销/用量统计查询条件，同时兼容 Unix 秒与 RFC3339 时间戳。
type UsageScanRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	SinceRFC  string `json:"since,omitempty"`
	UntilRFC  string `json:"until,omitempty"`
	SinceUnix int64  `json:"sinceUnix,omitempty"`
	UntilUnix int64  `json:"untilUnix,omitempty"`
}

// MediaOps 抽象会话媒体目录的安全读写接口。
type MediaOps interface {
	Save(ctx context.Context, sessionID, mime string, data []byte) (mediaRef string, err error)
	Read(ctx context.Context, sessionID, mediaRef string) (mime string, data []byte, err error)
	List(ctx context.Context, sessionID string) ([]string, error)
}

// ResourceBridge 抽象向插件后端转发只读自定义 scheme:// 列表与读取的桥接回调。
type ResourceBridge interface {
	ListResources(ctx context.Context, pluginID, scheme, prefix string) (json.RawMessage, error)
	ReadResource(ctx context.Context, pluginID, uri string) (mime string, content []byte, err error)
}

// GitOps 抽象只读工作区 Git 状态/差异/日志查询。
type GitOps interface {
	Status(ctx context.Context, cwd string) (any, error)
	Diff(ctx context.Context, cwd string, staged bool, path string) (string, error)
	Log(ctx context.Context, cwd string, limit int) (any, error)
}

// ChangesOps 抽象会话文件变更追踪查询与撤销代理。
type ChangesOps interface {
	List(ctx context.Context, sessionID string) (any, error)
	Include(ctx context.Context, sessionID, path string) error
	Revert(ctx context.Context, sessionID, path string) error
}

// Deps 汇集 Phase 4 高阶能力网关依赖，允许按需局部注入并在单测中精准替身。
type Deps struct {
	Store                   *session.Store
	SessionOps              SessionOps
	StewardOps              StewardOps
	ModelOps                ModelOps
	MediaOps                MediaOps
	Resources               *resources.Router
	ResourceBridge          ResourceBridge
	GitOps                  GitOps
	ChangesOps              ChangesOps
	DesktopOps              DesktopOps
	Agents                  EngineLister
	AuditLog                func(AuditEntry)
	TrashFn                 func(ctx context.Context, path string) error
	RegisterInstanceCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool
	DataDir                 string
}

// RegisterAll 将 SessionAccess、Steward 代管、engine.list 及模型/媒体/资源/Git/变更/回收站全部能力处理器注册到 capimpl.Router。
func RegisterAll(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	registerSessionHandlers(r, deps)
	registerStewardHandlers(r, deps)
	registerEngineListHandler(r, deps)
	registerModelMediaExtHandlers(r, deps)
	registerDesktopHandlers(r, deps)
}
