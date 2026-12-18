// types.go 定义 Phase 4 高阶能力网关（SessionAccess、Steward 代管、模型/媒体/资源/Git/变更/回收站）的共享依赖接口与总装入口。
package capext

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	_ "golang.org/x/image/webp"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/llm"
	"plume/internal/core/llm/images"
	"plume/internal/core/session"
	"plume/internal/core/workspace/resources"
	"plume/internal/infra/storage/atomicfile"
	"plume/internal/plugin/runtime/capext/appearancehost"
	"plume/internal/plugin/runtime/capext/scheduled"
	"plume/internal/plugin/runtime/capext/sshhost"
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

// ModelImageRequest 描述插件发起的图像生成或改图请求（含参考图、数量、宽高比、质量、背景与重试回调）。
type ModelImageRequest struct {
	SessionID          string                                          `json:"sessionId,omitempty"`
	Prompt             string                                          `json:"prompt"`
	ReferenceMediaRefs []string                                        `json:"referenceMediaRefs,omitempty"`
	Count              int                                             `json:"count,omitempty"`
	Model              string                                          `json:"model,omitempty"`
	AspectRatio        string                                          `json:"aspectRatio,omitempty"`
	Size               string                                          `json:"size,omitempty"`
	Quality            string                                          `json:"quality,omitempty"`
	Background         string                                          `json:"background,omitempty"`
	OnRetry            func(attempt int, delayMs int64, reason string) `json:"-"`
}

// ImageResult 描述模型生图返回的单张落盘媒体元信息（对齐 model.image 线协议 images 数组条目）。
type ImageResult struct {
	Ref           string `json:"ref"`
	MIME          string `json:"mime,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	RevisedPrompt string `json:"revisedPrompt,omitempty"`
	Caption       string `json:"caption,omitempty"`
}

// ModelImageResponse 返回经宿主落盘后的媒体引用列表及模型协议元数据；同时兼容仅填充单张 MediaRef/MIME 的实现。
type ModelImageResponse struct {
	Images   []ImageResult `json:"images,omitempty"`
	Model    string        `json:"model,omitempty"`
	Protocol string        `json:"protocol,omitempty"`
	MediaRef string        `json:"mediaRef,omitempty"`
	MIME     string        `json:"mime,omitempty"`
}

// ExecuteImageGeneration 统一执行宿主生图/改图桥接：加载已授权参考图字节、透传数量/比例/质量/背景与重试回调、
// 落盘全部返回图片并解码像素宽高，供 shell 侧 capextHost.GenerateImage 直接复用。
func ExecuteImageGeneration(
	ctx context.Context,
	req ModelImageRequest,
	client *images.Client,
	baseURL, apiKey, modelID, defaultSessionID string,
	media MediaOps,
) (ModelImageResponse, error) {
	if client == nil || strings.TrimSpace(baseURL) == "" || strings.TrimSpace(modelID) == "" {
		return ModelImageResponse{}, errors.New("no image generation model configured")
	}
	if media == nil {
		return ModelImageResponse{}, errors.New("media store unavailable")
	}
	sid := cmp.Or(strings.TrimSpace(req.SessionID), strings.TrimSpace(defaultSessionID))
	inputImgs := make([]images.InputImage, 0, len(req.ReferenceMediaRefs))
	for _, rawRef := range req.ReferenceMediaRefs {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			continue
		}
		_, fileName, err := ValidateAuthorizedMediaRef(sid, ref)
		if err != nil {
			return ModelImageResponse{}, err
		}
		mt, data, err := media.Read(ctx, sid, ref)
		if err != nil {
			return ModelImageResponse{}, err
		}
		inputImgs = append(inputImgs, images.InputImage{
			Name:      fileName,
			MediaType: cmp.Or(strings.TrimSpace(mt), "image/png"),
			Data:      data,
		})
	}
	cfg := images.Request{
		BaseURL:     baseURL,
		APIKey:      apiKey,
		ModelID:     modelID,
		Prompt:      req.Prompt,
		Count:       images.NormalizeCount(req.Count),
		AspectRatio: resolveImageAspectRatio(req.AspectRatio, req.Size),
		Quality:     images.NormalizeQuality(images.Quality(req.Quality)),
		Background:  images.NormalizeBackground(images.Background(req.Background)),
		Images:      inputImgs,
		OnRetry:     req.OnRetry,
	}
	res, err := client.Generate(ctx, cfg)
	if err != nil {
		return ModelImageResponse{}, err
	}
	if len(res.Images) == 0 {
		return ModelImageResponse{}, errors.New("image generation returned no images")
	}
	out := make([]ImageResult, 0, len(res.Images))
	for _, img := range res.Images {
		mt := cmp.Or(strings.TrimSpace(img.MediaType), "image/png")
		ref, saveErr := media.Save(ctx, sid, mt, img.Data)
		if saveErr != nil {
			return ModelImageResponse{}, saveErr
		}
		var w, h int
		if dim, _, decErr := image.DecodeConfig(bytes.NewReader(img.Data)); decErr == nil {
			w, h = dim.Width, dim.Height
		}
		rev := strings.TrimSpace(img.RevisedPrompt)
		out = append(out, ImageResult{
			Ref:           ref,
			MIME:          mt,
			Width:         w,
			Height:        h,
			RevisedPrompt: rev,
			Caption:       rev,
		})
	}
	return ModelImageResponse{
		Images:   out,
		Model:    cmp.Or(strings.TrimSpace(res.ModelID), modelID),
		Protocol: string(res.Protocol),
		MediaRef: out[0].Ref,
		MIME:     out[0].MIME,
	}, nil
}

func resolveImageAspectRatio(aspectRatio, size string) string {
	if ar := strings.TrimSpace(aspectRatio); ar != "" && !strings.EqualFold(ar, "auto") {
		return ar
	}
	switch strings.ToLower(strings.TrimSpace(size)) {
	case "", "auto":
		return ""
	case "1024x1024":
		return "1:1"
	case "1536x1024":
		return "16:9"
	case "1024x1536":
		return "9:16"
	case "1280x960":
		return "4:3"
	case "960x1280":
		return "3:4"
	case "1792x768":
		return "21:9"
	default:
		if strings.Contains(size, ":") {
			return strings.TrimSpace(size)
		}
		return ""
	}
}

// EncodeImageToPNG 将任意受支持格式的图片字节转为 PNG 字节流，供剪贴板图片写入原语复用。
func EncodeImageToPNG(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty image payload")
	}
	if http.DetectContentType(raw) == "image/png" {
		return raw, nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// PrepareReadOnlyWorkspaceFile 制备仅包含单一只读文件的隔离临时目录（清除其他残留文件并以 0600 原子写盘）。
func PrepareReadOnlyWorkspaceFile(dataDir, subDir, slug, fileName string, content []byte) (string, error) {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(slug) == "" || strings.ContainsAny(slug, `/\`) || slug == "." || slug == ".." {
		return "", errors.New("invalid temporary workspace path")
	}
	dirPath := filepath.Join(filepath.Clean(dataDir), subDir, slug)
	if err := os.MkdirAll(dirPath, 0o700); err != nil {
		return "", err
	}
	if ents, err := os.ReadDir(dirPath); err == nil {
		for _, e := range ents {
			if e.Name() != fileName {
				_ = os.RemoveAll(filepath.Join(dirPath, e.Name()))
			}
		}
	}
	if err := atomicfile.WritePrivate(filepath.Join(dirPath, fileName), content); err != nil {
		return "", err
	}
	return dirPath, nil
}

const (
	// DefaultUsageScanLimit 为 usage.scan 未指定 limit 时的默认单页记录上限。
	DefaultUsageScanLimit = 500
	// MaxUsageScanLimit 为 usage.scan 单次请求允许的最大分页记录上限。
	MaxUsageScanLimit = 1000
	// UsageScanMaxCursorLen 为 usage.scan 分页游标允许的最大字节长度。
	UsageScanMaxCursorLen = 128
)

// UsageScanRequest 描述插件发起的花销/用量统计查询与分页条件，同时兼容 Unix 秒与 RFC3339 时间戳。
type UsageScanRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	SinceRFC  string `json:"since,omitempty"`
	UntilRFC  string `json:"until,omitempty"`
	SinceUnix int64  `json:"sinceUnix,omitempty"`
	UntilUnix int64  `json:"untilUnix,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
}

// UsageSpendParts 保存单次模型请求提示词与输出各来源的 token 分摊估算（10 个可空列）。
type UsageSpendParts struct {
	System         *float64 `json:"system,omitempty"`
	Instructions   *float64 `json:"instructions,omitempty"`
	Skills         *float64 `json:"skills,omitempty"`
	ToolDefs       *float64 `json:"toolDefs,omitempty"`
	User           *float64 `json:"user,omitempty"`
	Injected       *float64 `json:"injected,omitempty"`
	Assistant      *float64 `json:"assistant,omitempty"`
	ToolResults    *float64 `json:"toolResults,omitempty"`
	OutputThinking *float64 `json:"outputThinking,omitempty"`
	OutputReply    *float64 `json:"outputReply,omitempty"`
}

// UsageSpendRecord 无损映射 session.SpendRecord 的全部 34 列账本字段，与 pkg/pluginsdk 线协议保持字节级一致。
type UsageSpendRecord struct {
	ID               int64            `json:"id"`
	SessionID        string           `json:"sessionId,omitempty"`
	CreatedAtMS      int64            `json:"createdAtMs"`
	Provider         string           `json:"provider,omitempty"`
	Model            string           `json:"model,omitempty"`
	InputTokens      int              `json:"inputTokens"`
	OutputTokens     int              `json:"outputTokens"`
	CacheReadTokens  int              `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int              `json:"cacheWriteTokens,omitempty"`
	CostUSD          float64          `json:"costUsd,omitempty"`
	Priced           bool             `json:"priced"`
	AttemptOutput    int              `json:"attemptOutput,omitempty"`
	StreamMS         *int64           `json:"streamMs,omitempty"`
	FirstTokenMS     *int64           `json:"firstTokenMs,omitempty"`
	DurationMS       *int64           `json:"durationMs,omitempty"`
	ThinkingMS       *int64           `json:"thinkingMs,omitempty"`
	Prompt           *int             `json:"prompt,omitempty"`
	Parts            *UsageSpendParts `json:"parts,omitempty"`
	Turns            *int             `json:"turns,omitempty"`
	Tools            *int             `json:"tools,omitempty"`
	ToolErrors       *int             `json:"toolErrors,omitempty"`
	ToolMS           *int64           `json:"toolMs,omitempty"`
	MissTokens       *int             `json:"missTokens,omitempty"`
	MissCost         *float64         `json:"missCost,omitempty"`
	MissCause        *string          `json:"missCause,omitempty"`
}

const usageScanCursorPrefix = "v1:"

func isSafeUsageCursor(cursor string) bool {
	if len(cursor) == 0 || len(cursor) > UsageScanMaxCursorLen {
		return false
	}
	for i := 0; i < len(cursor); i++ {
		if c := cursor[i]; c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// FormatUsageScanCursor 将账本确定性排序位点 (tsMs, id) 编码为稳定分页游标（v1:<tsMs>:<id>）。
func FormatUsageScanCursor(tsMs, id int64) string {
	return usageScanCursorPrefix + strconv.FormatInt(tsMs, 10) + ":" + strconv.FormatInt(id, 10)
}

// ParseUsageScanCursor 严格校验并解码由 FormatUsageScanCursor 生成的分页游标。
func ParseUsageScanCursor(raw string) (tsMs, id int64, err error) {
	cursor := strings.TrimSpace(raw)
	if !isSafeUsageCursor(cursor) || !strings.HasPrefix(cursor, usageScanCursorPrefix) {
		return 0, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan cursor")
	}
	rest := strings.TrimPrefix(cursor, usageScanCursorPrefix)
	tsPart, idPart, ok := strings.Cut(rest, ":")
	if !ok || strings.ContainsRune(idPart, ':') {
		return 0, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan cursor")
	}
	tsMs, err1 := strconv.ParseInt(tsPart, 10, 64)
	id, err2 := strconv.ParseInt(idPart, 10, 64)
	if err1 != nil || err2 != nil || id < 0 || FormatUsageScanCursor(tsMs, id) != cursor {
		return 0, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan cursor")
	}
	return tsMs, id, nil
}

func compareSpendRecordOrder(a, b session.SpendRecord) int {
	if a.Timestamp < b.Timestamp {
		return -1
	}
	if a.Timestamp > b.Timestamp {
		return 1
	}
	if a.ID < b.ID {
		return -1
	}
	if a.ID > b.ID {
		return 1
	}
	return 0
}

func finiteFloat64(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func cloneFiniteFloat64Ptr(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	v := *p
	return &v
}

func spendPartsToUsage(p session.SpendParts) *UsageSpendParts {
	out := &UsageSpendParts{
		System:         cloneFiniteFloat64Ptr(p.System),
		Instructions:   cloneFiniteFloat64Ptr(p.Instructions),
		Skills:         cloneFiniteFloat64Ptr(p.Skills),
		ToolDefs:       cloneFiniteFloat64Ptr(p.ToolDefs),
		User:           cloneFiniteFloat64Ptr(p.User),
		Injected:       cloneFiniteFloat64Ptr(p.Injected),
		Assistant:      cloneFiniteFloat64Ptr(p.Assistant),
		ToolResults:    cloneFiniteFloat64Ptr(p.ToolResults),
		OutputThinking: cloneFiniteFloat64Ptr(p.OutputThinking),
		OutputReply:    cloneFiniteFloat64Ptr(p.OutputReply),
	}
	if out.System == nil && out.Instructions == nil && out.Skills == nil && out.ToolDefs == nil &&
		out.User == nil && out.Injected == nil && out.Assistant == nil && out.ToolResults == nil &&
		out.OutputThinking == nil && out.OutputReply == nil {
		return nil
	}
	return out
}

func spendRecordToUsage(r session.SpendRecord) UsageSpendRecord {
	var missCause *string
	if r.MissCause != nil && *r.MissCause != "" {
		s := string(*r.MissCause)
		missCause = &s
	}
	return UsageSpendRecord{
		ID:               r.ID,
		SessionID:        r.SessionID,
		CreatedAtMS:      r.Timestamp,
		Provider:         r.Provider,
		Model:            r.Model,
		InputTokens:      r.Input,
		OutputTokens:     r.Output,
		CacheReadTokens:  r.CacheRead,
		CacheWriteTokens: r.CacheWrite,
		CostUSD:          finiteFloat64(r.Cost),
		Priced:           r.Priced,
		AttemptOutput:    r.AttemptOutput,
		StreamMS:         r.StreamMS,
		FirstTokenMS:     r.FirstTokenMS,
		DurationMS:       r.DurationMS,
		ThinkingMS:       r.ThinkingMS,
		Prompt:           r.Prompt,
		Parts:            spendPartsToUsage(r.Parts),
		Turns:            r.Turns,
		Tools:            r.Tools,
		ToolErrors:       r.ToolErrors,
		ToolMS:           r.ToolMS,
		MissTokens:       r.MissTokens,
		MissCost:         cloneFiniteFloat64Ptr(r.MissCost),
		MissCause:        missCause,
	}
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

// ToolMetaSummary 描述 tools.list 能力返回的单条会话可用工具只读元数据。
type ToolMetaSummary struct {
	Name     string `json:"name"`
	Kind     string `json:"kind,omitempty"`
	Plugin   string `json:"plugin,omitempty"`
	Category string `json:"category,omitempty"`
	Builtin  bool   `json:"builtin,omitempty"`
}

// PeerLiveInfo 描述同伴会话在宿主侧的实时运行态、待审批摘要、当前任务步与工作树分支。
type PeerLiveInfo struct {
	Running         bool
	WaitingApproval bool
	WaitingReason   string
	CurrentTodo     string
	WorktreeBranch  string
}

// PeerOps 抽象宿主侧为 sessions.peer 提供的批量实时状态查询与可选自定义来信投递回调。
// 当 DeliverLetter 返回 handled=false 且 err==nil 时，网关自动回落经 Deps.CollabHub 与 Deps.LetterLedger 投递。
type PeerOps interface {
	LiveStatuses(ctx context.Context, sessionIDs []string) map[string]PeerLiveInfo
	DeliverLetter(ctx context.Context, letter delivery.PeerLetter) (handled bool, err error)
	OnLetterSent(letter delivery.PeerLetter, receipt delivery.LetterReceipt)
}

// Deps 汇集 Phase 4 高阶能力网关依赖，允许按需局部注入并在单测中精准替身。
type Deps struct {
	Store                   *session.Store
	SessionOps              SessionOps
	OnSessionWrite          func(SessionWrite)
	PeerOps                 PeerOps
	CollabHub               *delivery.CollabHub
	LetterLedger            *delivery.LetterLedger
	CauseTracker            *delivery.CauseTracker
	PeerPacer               *guard.PeerPacer
	CommonDirFn             func(ctx context.Context, cwd string) (string, error)
	PeerClock               func() time.Time
	ListTools               func(ctx context.Context, sessionID string) ([]ToolMetaSummary, error)
	StewardOps              StewardOps
	ModelOps                ModelOps
	MediaOps                MediaOps
	Resources               *resources.Router
	ResourceBridge          ResourceBridge
	GitOps                  GitOps
	ChangesOps              ChangesOps
	DesktopOps              DesktopOps
	SSHHost                 *sshhost.Service
	WebHost                 WebHost
	Agents                  EngineLister
	AuditLog                func(AuditEntry)
	TrashFn                 func(ctx context.Context, path string) error
	RegisterInstanceCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool
	DataDir                 string
	WorktreeOps             WorktreeOps
	ScheduledOps            scheduled.Ops
	TaskLedger              *delivery.TaskLedger
	SpawnedReports          *delivery.SpawnedReportTracker
	CollabSubsessionOps     CollabSubsessionOps
	ParentQueueOps          ParentQueueOps
	Appearance              *appearancehost.Deps
}

// RegisterAll 将 SessionAccess、同伴会话互通、Steward 代管、engine.list 及模型/媒体/资源/Git/变更/回收站全部能力处理器注册到 capimpl.Router。
func RegisterAll(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	registerSessionHandlers(r, deps)
	registerPeerSessionHandlers(r, deps)
	registerStewardHandlers(r, deps)
	registerEngineListHandler(r, deps)
	registerModelMediaExtHandlers(r, deps)
	registerDesktopHandlers(r, deps)
	registerWorktreeCollabHandlers(r, deps)
	registerSSHHandlers(r, deps)
	registerWebHandlers(r, deps)
	appearancehost.Register(r, deps.Appearance)
}
