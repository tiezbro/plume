// 线协议出站帧校验、单行 LF-JSON 编码与 v2 各业务通道请求/响应/通知载荷类型定义。
package pluginapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// ToolCall 是宿主发往插件的单次 v2 工具调用载荷。
type ToolCall struct {
	CallID         string          `json:"callId"`
	Tool           string          `json:"tool"`
	SessionID      string          `json:"sessionId,omitempty"`
	CWD            string          `json:"cwd,omitempty"`
	ReadOnly       bool            `json:"readOnly,omitempty"`
	PermissionMode string          `json:"permissionMode,omitempty"`
	Shell          string          `json:"shell,omitempty"`
	Input          json.RawMessage `json:"input"`
}

// ToolProgress 是插件发往宿主的 tool.progress 流式进度通知载荷。
type ToolProgress struct {
	CallID  string  `json:"callId"`
	Message string  `json:"message,omitempty"`
	Stage   string  `json:"stage,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	Stream  string  `json:"stream,omitempty"`
	Chunk   string  `json:"chunk,omitempty"`
}

// ToolsSyncBody 是插件运行期动态同步工具列表的 tools.sync 通知载荷。
type ToolsSyncBody struct {
	Tools []ToolDef `json:"tools"`
}

// MediaRef 表示经外置存储引用的媒体对象（如本地路径或 media://<id>）。
type MediaRef struct {
	URI      string `json:"uri"`
	MediaURI string `json:"mediaUri,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Alt      string `json:"alt,omitempty"`
}

// ToolResult 是 v2 插件返回给宿主的工具执行富结果。
type ToolResult struct {
	Content      string          `json:"content,omitempty"`
	Output       json.RawMessage `json:"output,omitempty"`
	Images       []MediaRef      `json:"images,omitempty"`
	ShownImages  []MediaRef      `json:"shownImages,omitempty"`
	Summary      string          `json:"summary,omitempty"`
	Details      json.RawMessage `json:"details,omitempty"`
	Terminate    string          `json:"terminate,omitempty"`
	Uneventful   bool            `json:"uneventful,omitempty"`
	Instructions string          `json:"instructions,omitempty"`
	IsError      bool            `json:"isError,omitempty"`
}

// CapabilityRequest 是插件发往宿主的受控能力请求载荷。
type CapabilityRequest struct {
	Capability Capability      `json:"capability"`
	Action     string          `json:"action,omitempty"`
	CallID     string          `json:"callId,omitempty"`
	SessionID  string          `json:"sessionId,omitempty"`
	Payload    json.RawMessage `json:"payload"`
}

// CapabilityResult 是宿主对受控能力请求的响应载荷。
type CapabilityResult struct {
	Data json.RawMessage `json:"data"`
}

// MentionQueryRequest 是 mention.query 候选补全请求载荷。
type MentionQueryRequest struct {
	Query     string `json:"query"`
	SessionID string `json:"sessionId,omitempty"`
	CWD       string `json:"cwd,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// MentionCandidate 表示单条 @ 提及候选项。
type MentionCandidate struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	InsertText  string `json:"insertText,omitempty"`
	Kind        string `json:"kind,omitempty"`
}

// MentionQueryResponse 是 mention.query 响应载荷。
type MentionQueryResponse struct {
	Items []MentionCandidate `json:"items"`
}

// ProviderInfo 描述插件提供的单个模型供应商条目。
type ProviderInfo struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Kind    string          `json:"kind,omitempty"`
	BaseURL string          `json:"baseUrl,omitempty"`
	Models  []string        `json:"models,omitempty"`
	Config  json.RawMessage `json:"config,omitempty"`
}

// ProviderListResponse 是 provider.list 响应载荷。
type ProviderListResponse struct {
	Providers []ProviderInfo `json:"providers"`
}

// ProviderSaveRequest 是 provider.save 请求载荷。
type ProviderSaveRequest struct {
	Provider ProviderInfo `json:"provider"`
}

// ProviderRemoveRequest 是 provider.remove 请求载荷。
type ProviderRemoveRequest struct {
	ProviderID string `json:"providerId"`
}

// ProviderFailedRequest 是 provider.failed 终局失败通知请求载荷。
type ProviderFailedRequest struct {
	ProviderID string `json:"providerId"`
	Model      string `json:"model,omitempty"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message"`
}

// ProviderChangedBody 是 provider.changed 通知载荷。
type ProviderChangedBody struct {
	Reason string `json:"reason,omitempty"`
}

// ProviderTokenRequest 是 provider.token 按需取令牌请求载荷。
type ProviderTokenRequest struct {
	ProviderID string `json:"providerId"`
	Model      string `json:"model,omitempty"`
	Force      bool   `json:"force,omitempty"`
}

// ProviderTokenResponse 是 provider.token 响应载荷（敏感令牌仅在运行期内存中短暂使用，绝不落盘或透传前端）。
type ProviderTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// ResourceEntry 描述插件暴露的单条自定义资源元信息。
type ResourceEntry struct {
	URI         string `json:"uri"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

// ResourceListRequest 是 resource.list 请求载荷。
type ResourceListRequest struct {
	Scheme    string `json:"scheme,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

// ResourceListResponse 是 resource.list 响应载荷。
type ResourceListResponse struct {
	Resources []ResourceEntry `json:"resources"`
}

// ResourceReadRequest 是 resource.read 请求载荷。
type ResourceReadRequest struct {
	URI       string `json:"uri"`
	SessionID string `json:"sessionId,omitempty"`
}

// ResourceReadResponse 是 resource.read 响应载荷。
type ResourceReadResponse struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	MediaURI string `json:"mediaUri,omitempty"`
}

// ServiceCallRequest 是双向跨插件命名服务调用 service.call 请求载荷。
type ServiceCallRequest struct {
	Service   string          `json:"service"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId,omitempty"`
	Payload   json.RawMessage `json:"payload"`
}

// ServiceCallResponse 是 service.call 响应载荷。
type ServiceCallResponse struct {
	Data json.RawMessage `json:"data"`
}

// FeatureUIMountSeq 宣告插件支持 ui.mount / ui.unmount 载荷中的实例级单调序号 mountSeq，
// 用于在异步替换与延迟卸载竞态下过滤过期的挂载或卸载消息。
const FeatureUIMountSeq = "ui.mount_seq"

// UIMountRequest 是宿主挂载 HTML 视图或原生槽位时发送的 ui.mount 载荷。
type UIMountRequest struct {
	SurfaceID string          `json:"surfaceId"`
	SlotID    string          `json:"slotId"`
	Kind      UISlotKind      `json:"kind"`
	SessionID string          `json:"sessionId,omitempty"`
	Context   json.RawMessage `json:"context,omitempty"`
	MountSeq  uint64          `json:"mountSeq,omitempty"`
}

// UIUnmountBody 是宿主销毁视图时发送的 ui.unmount 通知载荷。
type UIUnmountBody struct {
	SurfaceID string `json:"surfaceId"`
	Reason    string `json:"reason,omitempty"`
	MountSeq  uint64 `json:"mountSeq,omitempty"`
}

// UIRPCRequest 是 HTML 前端经 Bridge 发起并由宿主转发到插件后端的 ui.rpc 请求载荷。
type UIRPCRequest struct {
	SurfaceID string          `json:"surfaceId"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
}

// UIRPCResponse 是 ui.rpc 响应载荷。
type UIRPCResponse struct {
	Result json.RawMessage `json:"result"`
}

// UIPublishBody 是插件发往宿主的 ui.publish 通知载荷（支持原生轻槽位快照与 HTML/原生视图增量事件）。
type UIPublishBody struct {
	SurfaceID string          `json:"surfaceId"`
	SlotID    string          `json:"slotId,omitempty"`
	MountSeq  uint64          `json:"mountSeq,omitempty"`
	Revision  uint64          `json:"revision,omitempty"`
	Document  json.RawMessage `json:"document,omitempty"`
	Event     string          `json:"event,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// UIActionRequest 是原生轻槽位交互、菜单项点击或关闭守卫发往插件的 ui.action 请求载荷。
type UIActionRequest struct {
	SurfaceID string          `json:"surfaceId"`
	SlotID    string          `json:"slotId,omitempty"`
	ActionID  string          `json:"actionId"`
	SessionID string          `json:"sessionId,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// UIHostActionRequest 是插件请求触发宿主界面动作的 ui.host_action 请求载荷。
type UIHostActionRequest struct {
	Action       string          `json:"action"`
	SurfaceID    string          `json:"surfaceId,omitempty"`
	SessionID    string          `json:"sessionId,omitempty"`
	GestureToken string          `json:"gestureToken,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// EncodeFrame 校验信封并编码为单行紧凑 UTF-8 JSON（不含末尾 LF）。
func EncodeFrame(env Envelope) ([]byte, error) {
	if err := validateOutgoingEnvelope(env); err != nil {
		return nil, err
	}
	if len(env.Body) > 0 {
		if len(env.Body) > MaxFrameBytes {
			return nil, NewError(CodeProtocolError, "envelope body exceeds 1 MiB limit")
		}
		node, err := strictjson.Parse(env.Body, MaxJSONDepth-1)
		if err != nil {
			return nil, NewError(CodeProtocolError, "invalid envelope body: "+err.Error())
		}
		if node.Kind != strictjson.KindObject {
			return nil, NewError(CodeProtocolError, "envelope body must be a JSON object")
		}
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, env.Body); err != nil {
			return nil, NewError(CodeProtocolError, "failed to compact envelope body")
		}
		env.Body = compacted.Bytes()
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, NewError(CodeProtocolError, "failed to encode envelope")
	}
	if len(raw) > MaxFrameBytes {
		return nil, NewError(CodeProtocolError, "encoded frame exceeds 1 MiB limit")
	}
	if bytes.IndexByte(raw, '\n') >= 0 || bytes.IndexByte(raw, '\r') >= 0 || !utf8.Valid(raw) {
		return nil, NewError(CodeProtocolError, "encoded frame is not a valid single-line UTF-8 frame")
	}
	return raw, nil
}

// WriteFrame 校验信封并以单行 UTF-8 JSON + LF 写入 w。
func WriteFrame(w io.Writer, env Envelope) error {
	if w == nil {
		return NewError(CodeProtocolError, "nil writer")
	}
	raw, err := EncodeFrame(env)
	if err != nil {
		return err
	}
	frame := make([]byte, len(raw)+1)
	copy(frame, raw)
	frame[len(raw)] = '\n'
	n, err := w.Write(frame)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return nil
}

func validateOutgoingEnvelope(env Envelope) error {
	if env.V != ProtocolVersion {
		return NewError(CodeProtocolError, "envelope v must be 2")
	}
	switch env.Kind {
	case KindRequest:
		if _, _, ok := ParseRequestID(env.ID); !ok || !isValidOpName(string(env.Op)) {
			return NewError(CodeProtocolError, "invalid request id or op")
		}
		if env.TimeoutMs < MinTimeoutMs || env.TimeoutMs > MaxTimeoutMs {
			return NewError(CodeProtocolError, fmt.Sprintf("request timeoutMs out of range %d..%d", MinTimeoutMs, MaxTimeoutMs))
		}
		if env.OK != nil || env.Error != nil || len(env.Body) == 0 {
			return NewError(CodeProtocolError, "request requires body and forbids ok/error")
		}
		return nil
	case KindResponse:
		if _, _, ok := ParseRequestID(env.ID); !ok || env.Op != "" || env.TimeoutMs != 0 || env.OK == nil {
			return NewError(CodeProtocolError, "invalid response envelope fields")
		}
		if *env.OK {
			if env.Error != nil || len(env.Body) == 0 {
				return NewError(CodeProtocolError, "ok=true response requires body and forbids error")
			}
			return nil
		}
		if len(env.Body) != 0 || env.Error == nil {
			return NewError(CodeProtocolError, "ok=false response requires error and forbids body")
		}
		return env.Error.Validate()
	case KindNotify:
		if env.ID != "" || env.TimeoutMs != 0 || env.OK != nil || env.Error != nil {
			return NewError(CodeProtocolError, "notify must not set id, timeoutMs, ok, or error")
		}
		if !IsNotifyOp(env.Op) {
			return NewError(CodeProtocolError, fmt.Sprintf("unsupported notify op %q", env.Op))
		}
		if len(env.Body) == 0 {
			return NewError(CodeProtocolError, "notify requires body object")
		}
		return nil
	default:
		return NewError(CodeProtocolError, "invalid envelope kind")
	}
}

func isValidOpName(s string) bool {
	if len(s) == 0 || len(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}
