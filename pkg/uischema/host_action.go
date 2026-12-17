// host_action.go 定义插件发起的宿主动作契约（HostAction）、敏感动作手势令牌规则与严格解码校验。
package uischema

import (
	"fmt"
	"math"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// MaxHostActionPayloadKeys 等常量限定 HostAction 载荷键数、深度与尺寸调整上限。
const (
	// MaxHostActionPayloadKeys 是 HostAction.Payload 顶层允许的最大键数。
	MaxHostActionPayloadKeys = 32
	// MaxHostActionPayloadDepth 是 HostAction.Payload 允许的最大递归深度。
	MaxHostActionPayloadDepth = 8
	// MaxHostActionArrayLen 是 HostAction.Payload 内部单个数组允许的最大元素数。
	MaxHostActionArrayLen = 64
	// MaxGestureTokenLen 是短期点击手势令牌的最大长度。
	MaxGestureTokenLen = 128
	// MinResizeHeight 与 MaxResizeHeight 限定 resize 宿主动作的合法像素高度范围。
	MinResizeHeight = 32
	MaxResizeHeight = 2400
)

// HostActionKind 表示插件可经 ui.host_action 或 window.plume 桥接触发的 12 类受控宿主动作。
type HostActionKind string

// HostActionNotify 等常量定义插件通过 UI Schema 触发的受控宿主动作类型枚举。
const (
	HostActionNotify         HostActionKind = "notify"
	HostActionOpenPanel      HostActionKind = "openPanel"
	HostActionClosePanel     HostActionKind = "closePanel"
	HostActionOpenSession    HostActionKind = "openSession"
	HostActionOpenExternal   HostActionKind = "openExternal"
	HostActionDraftInSession HostActionKind = "draftInSession"
	HostActionSend           HostActionKind = "send"
	HostActionPickDirectory  HostActionKind = "pickDirectory"
	HostActionSetBadge       HostActionKind = "setBadge"
	HostActionSetTitle       HostActionKind = "setTitle"
	HostActionSetUnread      HostActionKind = "setUnread"
	HostActionResize         HostActionKind = "resize"
	HostActionOpenModal      HostActionKind = "openModal"
	HostActionCloseModal     HostActionKind = "closeModal"
)

// Valid 报告宿主动作类型是否属于 v2 支持的白名单动作。
func (k HostActionKind) Valid() bool {
	switch k {
	case HostActionNotify, HostActionOpenPanel, HostActionClosePanel, HostActionOpenSession,
		HostActionOpenExternal, HostActionDraftInSession, HostActionSend, HostActionPickDirectory,
		HostActionSetBadge, HostActionSetTitle, HostActionSetUnread, HostActionResize,
		HostActionOpenModal, HostActionCloseModal:
		return true
	default:
		return false
	}
}

// RequiresGesture 报告该宿主动作是否属于敏感交互动作，必须携带非空短期用户点击手势令牌。
func (k HostActionKind) RequiresGesture() bool {
	switch k {
	case HostActionOpenPanel, HostActionOpenSession, HostActionOpenExternal,
		HostActionDraftInSession, HostActionSend, HostActionPickDirectory, HostActionOpenModal:
		return true
	default:
		return false
	}
}

// HostAction 描述插件请求宿主执行的导航、通知、状态更新或尺寸调整动作。
type HostAction struct {
	Kind         HostActionKind `json:"kind"`
	Target       string         `json:"target,omitempty"`
	Payload      map[string]any `json:"payload,omitempty"`
	GestureToken string         `json:"gestureToken,omitempty"`
}

// RequiresGesture 报告当前宿主动作是否强制要求非空手势令牌。
func (a HostAction) RequiresGesture() bool {
	return a.Kind.RequiresGesture()
}

// Validate 校验宿主动作类型、手势令牌、目标参数与载荷安全边界。
func (a HostAction) Validate() error {
	if !a.Kind.Valid() {
		return fmt.Errorf("unsupported host action kind %q", a.Kind)
	}
	if a.RequiresGesture() {
		if a.GestureToken == "" {
			return fmt.Errorf("host action %q requires a non-empty gestureToken", a.Kind)
		}
	}
	if a.GestureToken != "" && !isValidGestureToken(a.GestureToken) {
		return fmt.Errorf("host action %q has invalid gestureToken", a.Kind)
	}
	if a.Target != "" && !isValidBoundedText(a.Target, MaxURIRunes, false) {
		return fmt.Errorf("host action %q has invalid target", a.Kind)
	}
	if err := validateHostActionPayload(a.Payload); err != nil {
		return fmt.Errorf("host action %q payload: %w", a.Kind, err)
	}
	return validateHostActionSemantics(a)
}

func validateHostActionSemantics(a HostAction) error {
	switch a.Kind {
	case HostActionOpenExternal:
		uri := a.Target
		if uri == "" && a.Payload != nil {
			if raw, ok := a.Payload["url"].(string); ok {
				uri = raw
			}
		}
		if uri == "" {
			return fmt.Errorf("host action openExternal requires target or payload.url")
		}
		if !isValidSafeURI(uri) {
			return fmt.Errorf("host action openExternal rejects unsafe URI %q", uri)
		}
		if a.Target != "" && a.Payload != nil {
			if raw, exists := a.Payload["url"]; exists {
				s, ok := raw.(string)
				if !ok || !isValidSafeURI(s) {
					return fmt.Errorf("host action openExternal payload.url is invalid")
				}
			}
		}
	case HostActionOpenPanel, HostActionOpenSession, HostActionOpenModal:
		if a.Target == "" {
			return fmt.Errorf("host action %q requires non-empty target", a.Kind)
		}
	case HostActionResize:
		if a.Payload == nil {
			return fmt.Errorf("host action resize requires payload.height")
		}
		h, ok := extractFiniteNumber(a.Payload["height"])
		if !ok || h < MinResizeHeight || h > MaxResizeHeight {
			return fmt.Errorf("host action resize height must be in [%d..%d]", MinResizeHeight, MaxResizeHeight)
		}
	}
	return nil
}

func validateHostActionPayload(payload map[string]any) error {
	if len(payload) == 0 {
		return nil
	}
	if len(payload) > MaxHostActionPayloadKeys {
		return fmt.Errorf("exceeds %d keys", MaxHostActionPayloadKeys)
	}
	return validatePayloadMap(payload, 1)
}

func validatePayloadMap(m map[string]any, depth int) error {
	if depth > MaxHostActionPayloadDepth {
		return fmt.Errorf("nesting depth exceeds %d", MaxHostActionPayloadDepth)
	}
	if len(m) > MaxHostActionPayloadKeys {
		return fmt.Errorf("object exceeds %d keys", MaxHostActionPayloadKeys)
	}
	for k, v := range m {
		if k == "" || len(k) > MaxIDLen || !isValidBoundedText(k, MaxIDLen, false) {
			return fmt.Errorf("invalid key %q", k)
		}
		if err := validatePayloadValue(v, depth+1); err != nil {
			return fmt.Errorf("key %q: %w", k, err)
		}
	}
	return nil
}

func validatePayloadValue(v any, depth int) error {
	if depth > MaxHostActionPayloadDepth {
		return fmt.Errorf("nesting depth exceeds %d", MaxHostActionPayloadDepth)
	}
	switch x := v.(type) {
	case nil, bool:
		return nil
	case string:
		if !isValidText(x) {
			return fmt.Errorf("invalid string value")
		}
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return fmt.Errorf("non-finite float64")
		}
		return nil
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return fmt.Errorf("non-finite float32")
		}
		return nil
	case int, int32, int64, uint, uint32, uint64:
		return nil
	case []string:
		if len(x) > MaxHostActionArrayLen {
			return fmt.Errorf("array exceeds %d elements", MaxHostActionArrayLen)
		}
		for i, elem := range x {
			if !isValidText(elem) {
				return fmt.Errorf("[%d]: invalid string value", i)
			}
		}
		return nil
	case []any:
		if len(x) > MaxHostActionArrayLen {
			return fmt.Errorf("array exceeds %d elements", MaxHostActionArrayLen)
		}
		for i, elem := range x {
			if err := validatePayloadValue(elem, depth+1); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		return nil
	case map[string]any:
		return validatePayloadMap(x, depth)
	default:
		return fmt.Errorf("unsupported payload value type %T", v)
	}
}

func extractFiniteNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	default:
		return 0, false
	}
}

// DecodeHostAction 严格解码线协议中的 ui.host_action 请求体并执行完整校验。
func DecodeHostAction(raw []byte) (HostAction, error) {
	if len(raw) == 0 {
		return HostAction{}, fmt.Errorf("host action is empty")
	}
	if len(raw) > MaxDocumentBytes {
		return HostAction{}, fmt.Errorf("host action exceeds 64 KiB limit")
	}
	root, err := strictjson.Parse(raw, MaxJSONDepth)
	if err != nil {
		return HostAction{}, err
	}
	if root.Kind != strictjson.KindObject {
		return HostAction{}, fmt.Errorf("host action must be a JSON object")
	}
	allowed := map[string]bool{
		"kind":         false,
		"target":       false,
		"payload":      false,
		"gestureToken": false,
	}
	for _, f := range root.Fields {
		if _, ok := allowed[f.Key]; !ok {
			return HostAction{}, fmt.Errorf("unknown host action field %q", f.Key)
		}
		if f.Value.Kind == strictjson.KindNull {
			return HostAction{}, fmt.Errorf("host action field %q must not be null", f.Key)
		}
		allowed[f.Key] = true
	}
	if !allowed["kind"] {
		return HostAction{}, fmt.Errorf("missing required host action field \"kind\"")
	}
	kindStr, err := root.Get("kind").AsString()
	if err != nil {
		return HostAction{}, fmt.Errorf("host action kind must be a string")
	}
	act := HostAction{Kind: HostActionKind(kindStr)}
	if tn := root.Get("target"); tn != nil {
		targetStr, err := tn.AsString()
		if err != nil {
			return HostAction{}, fmt.Errorf("host action target must be a string")
		}
		act.Target = targetStr
	}
	if gn := root.Get("gestureToken"); gn != nil {
		tokStr, err := gn.AsString()
		if err != nil {
			return HostAction{}, fmt.Errorf("host action gestureToken must be a string")
		}
		act.GestureToken = tokStr
	}
	if pn := root.Get("payload"); pn != nil {
		if pn.Kind != strictjson.KindObject {
			return HostAction{}, fmt.Errorf("host action payload must be a JSON object")
		}
		val, err := pn.ToAny()
		if err != nil {
			return HostAction{}, fmt.Errorf("host action payload: %w", err)
		}
		act.Payload = val.(map[string]any)
	}
	if err := act.Validate(); err != nil {
		return HostAction{}, err
	}
	return act, nil
}
