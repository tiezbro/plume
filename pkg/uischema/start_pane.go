// start_pane.go 定义 start_pane_item 开始页通用摘要条目的数据结构、深拷贝、严格解码与路径安全校验。
package uischema

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// MaxStartPanePathLen 限定 StartPaneItem.TargetPath 允许的最大相对路径字节长度。
const MaxStartPanePathLen = 256

// StartPaneItem 描述右侧开始页通用制品、任务或摘要条目的声明式轻槽位契约。
// 仅允许且必须出现在 Slot == SlotStartPaneItem 的文档上，供宿主开始页无硬编码聚合与点击路由。
type StartPaneItem struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Subtitle     string `json:"subtitle,omitempty"`
	Badge        string `json:"badge,omitempty"`
	Icon         string `json:"icon,omitempty"`
	Tone         Tone   `json:"tone,omitempty"`
	TargetSlotID string `json:"targetSlotId,omitempty"`
	TargetPath   string `json:"targetPath,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	ActionID     string `json:"actionId,omitempty"`
	Order        int    `json:"order,omitempty"`
	UpdatedAt    int64  `json:"updatedAt,omitempty"`
}

// Clone 返回 StartPaneItem 的值拷贝副本。
func (s *StartPaneItem) Clone() *StartPaneItem {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// Validate 严格校验 StartPaneItem 的标识符、文本长度、语义色、安全相对路径与排序/时间戳边界。
func (s StartPaneItem) Validate() error {
	if !isValidID(s.ID) {
		return fmt.Errorf("invalid startPaneItem id %q", s.ID)
	}
	if !isValidID(s.Kind) {
		return fmt.Errorf("startPaneItem %q: invalid kind %q", s.ID, s.Kind)
	}
	if !isValidLabel(s.Title) {
		return fmt.Errorf("startPaneItem %q: invalid title", s.ID)
	}
	if s.Subtitle != "" && !isValidTooltip(s.Subtitle) {
		return fmt.Errorf("startPaneItem %q: invalid subtitle", s.ID)
	}
	if s.Badge != "" && !isValidLabel(s.Badge) {
		return fmt.Errorf("startPaneItem %q: invalid badge", s.ID)
	}
	if s.Icon != "" && !isValidIcon(s.Icon) {
		return fmt.Errorf("startPaneItem %q: invalid icon %q", s.ID, s.Icon)
	}
	if s.Tone != "" && !s.Tone.Valid() {
		return fmt.Errorf("startPaneItem %q: unsupported tone %q", s.ID, s.Tone)
	}
	if s.TargetSlotID != "" && !isValidID(s.TargetSlotID) {
		return fmt.Errorf("startPaneItem %q: invalid targetSlotId %q", s.ID, s.TargetSlotID)
	}
	if s.TargetPath != "" && !isSafeStartPanePath(s.TargetPath) {
		return fmt.Errorf("startPaneItem %q: unsafe targetPath %q", s.ID, s.TargetPath)
	}
	if s.SessionID != "" && !isValidGestureToken(s.SessionID) {
		return fmt.Errorf("startPaneItem %q: invalid sessionId %q", s.ID, s.SessionID)
	}
	if s.ActionID != "" && !isValidID(s.ActionID) {
		return fmt.Errorf("startPaneItem %q: invalid actionId %q", s.ID, s.ActionID)
	}
	if s.Order < MinSurfaceOrder || s.Order > MaxSurfaceOrder {
		return fmt.Errorf("startPaneItem %q: order %d out of range [%d..%d]", s.ID, s.Order, MinSurfaceOrder, MaxSurfaceOrder)
	}
	if s.UpdatedAt < 0 || uint64(s.UpdatedAt) > MaxRevision {
		return fmt.Errorf("startPaneItem %q: updatedAt %d out of range [0..%d]", s.ID, s.UpdatedAt, MaxRevision)
	}
	return nil
}

// isSafeStartPanePath 校验安全相对路径，拒绝绝对路径、反斜杠、冒号、控制字符、空段以及 "."/".." 穿越段。
func isSafeStartPanePath(p string) bool {
	if len(p) == 0 || len(p) > MaxStartPanePathLen || !utf8.ValidString(p) {
		return false
	}
	if p[0] == '/' || p[len(p)-1] == '/' || strings.ContainsAny(p, `\:`) {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func decodeStartPaneItem(node *strictjson.Node) (*StartPaneItem, error) {
	if node.Kind != strictjson.KindObject {
		return nil, fmt.Errorf("must be a JSON object")
	}
	allowed := map[string]bool{
		"id":           false,
		"kind":         false,
		"title":        false,
		"subtitle":     false,
		"badge":        false,
		"icon":         false,
		"tone":         false,
		"targetSlotId": false,
		"targetPath":   false,
		"sessionId":    false,
		"actionId":     false,
		"order":        false,
		"updatedAt":    false,
	}
	for _, f := range node.Fields {
		if _, ok := allowed[f.Key]; !ok {
			return nil, fmt.Errorf("unknown field %q", f.Key)
		}
		if f.Value.Kind == strictjson.KindNull {
			return nil, fmt.Errorf("field %q must not be null", f.Key)
		}
		allowed[f.Key] = true
	}
	for _, req := range []string{"id", "kind", "title"} {
		if !allowed[req] {
			return nil, fmt.Errorf("missing required field %q", req)
		}
	}

	sp := &StartPaneItem{}
	strFields := []struct {
		key string
		dst *string
	}{
		{"id", &sp.ID},
		{"kind", &sp.Kind},
		{"title", &sp.Title},
		{"subtitle", &sp.Subtitle},
		{"badge", &sp.Badge},
		{"icon", &sp.Icon},
		{"targetSlotId", &sp.TargetSlotID},
		{"targetPath", &sp.TargetPath},
		{"sessionId", &sp.SessionID},
		{"actionId", &sp.ActionID},
	}
	for _, sf := range strFields {
		if f := node.Get(sf.key); f != nil {
			s, err := f.AsString()
			if err != nil {
				return nil, fmt.Errorf("%s must be a string", sf.key)
			}
			*sf.dst = s
		}
	}
	if tn := node.Get("tone"); tn != nil {
		s, err := tn.AsString()
		if err != nil {
			return nil, fmt.Errorf("tone must be a string")
		}
		sp.Tone = Tone(s)
	}
	if on := node.Get("order"); on != nil {
		ov, err := on.AsInt64()
		if err != nil || ov < MinSurfaceOrder || ov > MaxSurfaceOrder {
			return nil, fmt.Errorf("order must be integer in [%d..%d]", MinSurfaceOrder, MaxSurfaceOrder)
		}
		sp.Order = int(ov)
	}
	if un := node.Get("updatedAt"); un != nil {
		uv, err := un.AsInt64()
		if err != nil || uv < 0 || uint64(uv) > MaxRevision {
			return nil, fmt.Errorf("updatedAt must be integer in [0..%d]", MaxRevision)
		}
		sp.UpdatedAt = uv
	}
	return sp, nil
}
