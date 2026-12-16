// 宿主与外部插件双向 LF-JSON stdio v2 线协议帧类型、全部 v2 Op 常量与入站读取解码。
package pluginapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// FrameKind 表示线协议信封的三种类型。
type FrameKind string

// KindRequest、KindResponse 与 KindNotify 定义 JSON-RPC 线协议帧方向类型。
const (
	KindRequest  FrameKind = "request"
	KindResponse FrameKind = "response"
	KindNotify   FrameKind = "notify"
)

// Op 表示 Plume v2 线协议定义的全部 36 个操作名（含 v2.1 引擎、受控子进程流与 v2.4 供应商取令牌操作）。
type Op string

// OpHello 等常量定义宿主与插件进程间全部双向线协议操作码（Op）。
const (
	OpHello             Op = "hello"
	OpPing              Op = "ping"
	OpShutdown          Op = "shutdown"
	OpCancel            Op = "cancel"
	OpStateSync         Op = "state.sync"
	OpToolCall          Op = "tool.call"
	OpToolProgress      Op = "tool.progress"
	OpToolsSync         Op = "tools.sync"
	OpHookEvent         Op = "hook.event"
	OpHookIntercept     Op = "hook.intercept"
	OpCapabilityRequest Op = "capability.request"
	OpCommandList       Op = "command.list"
	OpCommandExec       Op = "command.exec"
	OpMentionQuery      Op = "mention.query"
	OpProviderList      Op = "provider.list"
	OpProviderSave      Op = "provider.save"
	OpProviderRemove    Op = "provider.remove"
	OpProviderFailed    Op = "provider.failed"
	OpProviderChanged   Op = "provider.changed"
	OpProviderToken     Op = "provider.token"
	OpResourceList      Op = "resource.list"
	OpResourceRead      Op = "resource.read"
	OpServiceCall       Op = "service.call"
	OpSessionEvent      Op = "session.event"
	OpUIMount           Op = "ui.mount"
	OpUIUnmount         Op = "ui.unmount"
	OpUIRPC             Op = "ui.rpc"
	OpUIPublish         Op = "ui.publish"
	OpUIAction          Op = "ui.action"
	OpUIHostAction      Op = "ui.host_action"
	OpEngineModels      Op = "engine.models"
	OpEngineTurnStart   Op = "engine.turn_start"
	OpEngineTurnSteer   Op = "engine.turn_steer"
	OpEngineTurnCancel  Op = "engine.turn_cancel"
	OpEngineTurnEvent   Op = "engine.turn_event"
	OpProcessStdioEvent Op = "process.stdio_event"
)

// IsNotifyOp 报告 op 是否允许作为 notify 帧发送。
func IsNotifyOp(op Op) bool {
	switch op {
	case OpCancel, OpStateSync, OpToolProgress, OpToolsSync, OpHookEvent,
		OpProviderChanged, OpSessionEvent, OpUIMount, OpUIUnmount, OpUIPublish,
		OpEngineTurnCancel, OpEngineTurnEvent, OpProcessStdioEvent:
		return true
	default:
		return false
	}
}

// ValidOp 报告 op 是否属于 v2 线协议冻结的 36 个操作之一。
func ValidOp(op Op) bool {
	switch op {
	case OpHello, OpPing, OpShutdown, OpCancel, OpStateSync,
		OpToolCall, OpToolProgress, OpToolsSync,
		OpHookEvent, OpHookIntercept, OpCapabilityRequest,
		OpCommandList, OpCommandExec, OpMentionQuery,
		OpProviderList, OpProviderSave, OpProviderRemove, OpProviderFailed, OpProviderChanged, OpProviderToken,
		OpResourceList, OpResourceRead, OpServiceCall, OpSessionEvent,
		OpUIMount, OpUIUnmount, OpUIRPC, OpUIPublish, OpUIAction, OpUIHostAction,
		OpEngineModels, OpEngineTurnStart, OpEngineTurnSteer,
		OpEngineTurnCancel, OpEngineTurnEvent, OpProcessStdioEvent:
		return true
	default:
		return false
	}
}

// Envelope 是 Plume v2 双向 stdio 线协议的单帧信封。
type Envelope struct {
	V         int             `json:"v"`
	Kind      FrameKind       `json:"kind"`
	ID        string          `json:"id,omitempty"`
	Op        Op              `json:"op,omitempty"`
	TimeoutMs int             `json:"timeoutMs,omitempty"`
	OK        *bool           `json:"ok,omitempty"`
	Body      json.RawMessage `json:"body,omitempty"`
	Error     *Error          `json:"error,omitempty"`
}

// HelloRequest 是宿主向刚启动的插件发送的 v2 首请求载荷。
type HelloRequest struct {
	PluginID       string       `json:"pluginId"`
	PluginVersion  string       `json:"pluginVersion"`
	ManifestSHA256 string       `json:"manifestSha256"`
	API            VersionRange `json:"api"`
	Nonce          string       `json:"nonce"`
	Concurrency    int          `json:"concurrency,omitempty"`
	Features       []string     `json:"features,omitempty"`
}

// HelloResponse 是插件对 hello 请求的握手应答载荷。
type HelloResponse struct {
	PluginID       string   `json:"pluginId"`
	PluginVersion  string   `json:"pluginVersion"`
	ManifestSHA256 string   `json:"manifestSha256"`
	Selected       Version  `json:"selected"`
	Nonce          string   `json:"nonce"`
	Concurrency    int      `json:"concurrency,omitempty"`
	Features       []string `json:"features,omitempty"`
}

// CancelBody 是双向 cancel 通知的载荷。
type CancelBody struct {
	RequestID string `json:"requestId"`
}

// StateSyncBody 是双向 state.sync 状态同步通知载荷。
type StateSyncBody struct {
	Scope     string          `json:"scope"`
	SessionID string          `json:"sessionId,omitempty"`
	Revision  uint64          `json:"revision,omitempty"`
	Data      json.RawMessage `json:"data"`
}

// ParseRequestID 解析并校验请求 ID（必须形如 "h:<pos>" 或 "p:<pos>"，无前导零，正十进制 uint64）。
func ParseRequestID(id string) (prefix byte, seq uint64, ok bool) {
	if len(id) < 3 || (id[0] != 'h' && id[0] != 'p') || id[1] != ':' {
		return 0, 0, false
	}
	num := id[2:]
	if num[0] < '1' || num[0] > '9' {
		return 0, 0, false
	}
	for i := 1; i < len(num); i++ {
		if num[i] < '0' || num[i] > '9' {
			return 0, 0, false
		}
	}
	v, err := strconv.ParseUint(num, 10, 64)
	if err != nil || v == 0 {
		return 0, 0, false
	}
	return id[0], v, true
}

// FormatRequestID 构造规范请求 ID（prefix 只能是 'h' 或 'p'，seq 必须 >= 1）。
func FormatRequestID(prefix byte, seq uint64) string {
	return string([]byte{prefix, ':'}) + strconv.FormatUint(seq, 10)
}

// BoolPtr 返回指向布尔值的指针，用于构造响应信封的 OK 字段。
func BoolPtr(v bool) *bool { return &v }

// ReadFrame 从 bufio.Reader 中有界读取并严格校验单条 LF 终止的 UTF-8 JSON 帧。
func ReadFrame(r *bufio.Reader) (Envelope, error) {
	if r == nil {
		return Envelope{}, NewError(CodeProtocolError, "nil reader")
	}
	line, err := readBoundedLine(r, MaxFrameBytes)
	if err != nil {
		return Envelope{}, err
	}
	return DecodeFrame(line)
}

func readBoundedLine(r *bufio.Reader, maxLen int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf)+len(chunk) > maxLen {
				return nil, NewError(CodeProtocolError, "frame exceeds 1 MiB limit")
			}
			buf = append(buf, chunk...)
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) == 0 && len(chunk) == 0 {
					return nil, io.EOF
				}
				return nil, NewError(CodeProtocolError, "unexpected EOF before LF frame terminator")
			}
			return nil, err
		}
		if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
			chunk = chunk[:len(chunk)-1]
		}
		total := len(buf) + len(chunk)
		if total == 0 {
			return nil, NewError(CodeProtocolError, "empty frame line")
		}
		if total > maxLen {
			return nil, NewError(CodeProtocolError, "frame exceeds 1 MiB limit")
		}
		if len(buf) == 0 {
			out := make([]byte, len(chunk))
			copy(out, chunk)
			return out, nil
		}
		return append(buf, chunk...), nil
	}
}

// DecodeFrame 严格解析并校验单帧 UTF-8 JSON 字节（不含末尾 LF）。
func DecodeFrame(line []byte) (Envelope, error) {
	if len(line) == 0 {
		return Envelope{}, NewError(CodeProtocolError, "empty frame")
	}
	if len(line) > MaxFrameBytes {
		return Envelope{}, NewError(CodeProtocolError, "frame exceeds 1 MiB limit")
	}
	if bytes.IndexByte(line, '\n') >= 0 || bytes.IndexByte(line, '\r') >= 0 {
		return Envelope{}, NewError(CodeProtocolError, "frame must be a single LF-terminated line")
	}
	root, err := strictjson.Parse(line, MaxJSONDepth)
	if err != nil {
		return Envelope{}, NewError(CodeProtocolError, err.Error())
	}
	if root.Kind != strictjson.KindObject {
		return Envelope{}, NewError(CodeProtocolError, "frame must be a single JSON object")
	}
	return decodeEnvelopeNode(root)
}

var (
	envelopeRequired = []string{"v", "kind"}
	envelopeOptional = []string{"id", "op", "timeoutMs", "ok", "body", "error"}
)

func decodeEnvelopeNode(root *strictjson.Node) (Envelope, error) {
	if err := root.CheckObjectFields(envelopeRequired, envelopeOptional); err != nil {
		return Envelope{}, NewError(CodeProtocolError, err.Error())
	}
	if vInt, err := root.Get("v").AsInt64(); err != nil || vInt != ProtocolVersion {
		return Envelope{}, NewError(CodeProtocolError, "envelope v must be integer 2")
	}
	kindStr, err := root.ReqString("kind")
	if err != nil {
		return Envelope{}, NewError(CodeProtocolError, "envelope kind must be a string")
	}
	env := Envelope{V: ProtocolVersion, Kind: FrameKind(kindStr)}

	switch env.Kind {
	case KindRequest:
		if root.Get("ok") != nil || root.Get("error") != nil {
			return Envelope{}, NewError(CodeProtocolError, "request envelope must not contain ok or error")
		}
		id, err := root.ReqString("id")
		if err != nil {
			return Envelope{}, NewError(CodeProtocolError, "request envelope requires string id")
		}
		if _, _, ok := ParseRequestID(id); !ok {
			return Envelope{}, NewError(CodeProtocolError, "invalid request id format")
		}
		opStr, err := root.ReqString("op")
		if err != nil || !isValidOpName(opStr) {
			return Envelope{}, NewError(CodeProtocolError, "request envelope requires valid op")
		}
		tm, ok, err := root.OptInt64("timeoutMs")
		if err != nil || !ok || tm < MinTimeoutMs || tm > MaxTimeoutMs {
			return Envelope{}, NewError(CodeProtocolError, fmt.Sprintf("request timeoutMs must be integer %d..%d", MinTimeoutMs, MaxTimeoutMs))
		}
		bodyNode := root.Get("body")
		if bodyNode == nil || bodyNode.Kind != strictjson.KindObject {
			return Envelope{}, NewError(CodeProtocolError, "request envelope requires JSON object body")
		}
		env.ID, env.Op, env.TimeoutMs, env.Body = id, Op(opStr), int(tm), bodyNode.CloneRaw()
		return env, nil

	case KindResponse:
		if root.Get("op") != nil || root.Get("timeoutMs") != nil {
			return Envelope{}, NewError(CodeProtocolError, "response envelope must not contain op or timeoutMs")
		}
		id, err := root.ReqString("id")
		if err != nil {
			return Envelope{}, NewError(CodeProtocolError, "response envelope requires string id")
		}
		if _, _, ok := ParseRequestID(id); !ok {
			return Envelope{}, NewError(CodeProtocolError, "invalid response id format")
		}
		okNode := root.Get("ok")
		if okNode == nil {
			return Envelope{}, NewError(CodeProtocolError, "response envelope requires boolean ok")
		}
		okVal, err := okNode.AsBool()
		if err != nil {
			return Envelope{}, NewError(CodeProtocolError, "response ok must be boolean")
		}
		env.ID, env.OK = id, BoolPtr(okVal)
		if okVal {
			if root.Get("error") != nil {
				return Envelope{}, NewError(CodeProtocolError, "ok=true response must not contain error")
			}
			bodyNode := root.Get("body")
			if bodyNode == nil || bodyNode.Kind != strictjson.KindObject {
				return Envelope{}, NewError(CodeProtocolError, "ok=true response requires JSON object body")
			}
			env.Body = bodyNode.CloneRaw()
		} else {
			if root.Get("body") != nil {
				return Envelope{}, NewError(CodeProtocolError, "ok=false response must not contain body")
			}
			errNode := root.Get("error")
			if errNode == nil {
				return Envelope{}, NewError(CodeProtocolError, "ok=false response requires error object")
			}
			parsedErr, err := decodeErrorNode(errNode)
			if err != nil {
				return Envelope{}, err
			}
			env.Error = &parsedErr
		}
		return env, nil

	case KindNotify:
		if root.Get("id") != nil || root.Get("timeoutMs") != nil || root.Get("ok") != nil || root.Get("error") != nil {
			return Envelope{}, NewError(CodeProtocolError, "notify envelope must not contain id, timeoutMs, ok, or error")
		}
		opStr, err := root.ReqString("op")
		if err != nil {
			return Envelope{}, NewError(CodeProtocolError, "notify envelope requires string op")
		}
		op := Op(opStr)
		if !IsNotifyOp(op) {
			return Envelope{}, NewError(CodeProtocolError, fmt.Sprintf("unsupported notify op %q", op))
		}
		bodyNode := root.Get("body")
		if bodyNode == nil || bodyNode.Kind != strictjson.KindObject {
			return Envelope{}, NewError(CodeProtocolError, "notify envelope requires JSON object body")
		}
		env.Op, env.Body = op, bodyNode.CloneRaw()
		return env, nil

	default:
		return Envelope{}, NewError(CodeProtocolError, fmt.Sprintf("unknown envelope kind %q", kindStr))
	}
}
