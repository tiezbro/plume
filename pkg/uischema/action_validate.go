// action_validate.go 实现原生轻槽位动作事件解码（DecodeActionEvent）与递归控件校验（ValidateAction）。
package uischema

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

type collectedControls struct {
	buttons map[string]Node
	autoSub map[string]Node
	fields  []Node
}

func collectDocumentControls(nodes []Node, out *collectedControls) {
	for _, nd := range nodes {
		switch nd.Kind {
		case NodeButton:
			out.buttons[nd.ID] = nd
		case NodeInput, NodeToggle, NodeSelect, NodeShortcut:
			out.fields = append(out.fields, nd)
			if nd.SubmitOnChange {
				out.autoSub[nd.ID] = nd
			}
		}
		if len(nd.Children) > 0 {
			collectDocumentControls(nd.Children, out)
		}
	}
}

// ValidateAction 校验用户提交的动作事件是否严格匹配当前已验证的 v2 原生轻槽位文档。
// 要求 documentId、slot、revision、actionId 与手势令牌合法，且 values 有且仅有全部表单控件并类型匹配。
func ValidateAction(doc Document, event ActionEvent) error {
	if err := doc.Validate(); err != nil {
		return fmt.Errorf("invalid target document: %w", err)
	}
	if doc.Disabled {
		return fmt.Errorf("target document %q is disabled", doc.ID)
	}
	if event.DocumentID != doc.ID {
		return fmt.Errorf("action documentId %q does not match document %q", event.DocumentID, doc.ID)
	}
	if event.Slot != doc.Slot {
		return fmt.Errorf("action slot %q does not match document slot %q", event.Slot, doc.Slot)
	}
	if event.Revision < 1 || event.Revision > MaxRevision {
		return fmt.Errorf("action revision must be in 1..%d", MaxRevision)
	}
	if event.GestureToken != "" && !isValidGestureToken(event.GestureToken) {
		return fmt.Errorf("action gestureToken is invalid")
	}

	ctrl := collectedControls{
		buttons: make(map[string]Node),
		autoSub: make(map[string]Node),
	}
	collectDocumentControls(doc.Nodes, &ctrl)

	if err := validateActionTarget(doc, event, ctrl.buttons, ctrl.autoSub); err != nil {
		return err
	}
	return validateActionValues(ctrl.fields, event.Values)
}

func validateActionTarget(doc Document, event ActionEvent, buttons, autoSub map[string]Node) error {
	if btn, ok := buttons[event.ActionID]; ok {
		if btn.Disabled {
			return fmt.Errorf("action button %q is disabled", event.ActionID)
		}
		if btn.RequiresGesture && event.GestureToken == "" {
			return fmt.Errorf("action button %q requires non-empty gestureToken", event.ActionID)
		}
		return nil
	}
	if ctl, ok := autoSub[event.ActionID]; ok {
		if ctl.Disabled {
			return fmt.Errorf("action control %q is disabled", event.ActionID)
		}
		return nil
	}
	if len(buttons) == 0 && len(autoSub) == 0 {
		// start_pane_item 允许声明独立于文档 ID 的点击动作标识 actionId。
		if doc.StartPaneItem != nil && doc.StartPaneItem.ActionID != "" && event.ActionID == doc.StartPaneItem.ActionID {
			return nil
		}
		// 无按钮与即时提交子节点的极简轻槽位（如 composer_item / composer_chip / reply_action）允许直接触发文档自身 ID。
		if event.ActionID != doc.ID {
			return fmt.Errorf("unknown actionId %q", event.ActionID)
		}
		return nil
	}
	return fmt.Errorf("unknown actionId %q", event.ActionID)
}

func validateActionValues(fields []Node, values map[string]json.RawMessage) error {
	if len(values) != len(fields) {
		return fmt.Errorf("action values count %d does not match %d form controls", len(values), len(fields))
	}
	for _, fld := range fields {
		raw, ok := values[fld.ID]
		if !ok {
			return fmt.Errorf("missing value for control %q", fld.ID)
		}
		if len(raw) == 0 || len(raw) > MaxDocumentBytes {
			return fmt.Errorf("control %q value has invalid length", fld.ID)
		}
		valNode, err := strictjson.Parse(raw, MaxJSONDepth)
		if err != nil {
			return fmt.Errorf("control %q value invalid JSON: %w", fld.ID, err)
		}
		switch fld.Kind {
		case NodeInput:
			s, err := valNode.AsString()
			if err != nil {
				return fmt.Errorf("input %q requires string value", fld.ID)
			}
			if !isValidText(s) {
				return fmt.Errorf("input %q value invalid or exceeds %d runes", fld.ID, MaxTextRunes)
			}
			if fld.Required && strings.TrimSpace(s) == "" {
				return fmt.Errorf("required input %q must not be blank", fld.ID)
			}
		case NodeToggle:
			if valNode.Kind != strictjson.KindBool {
				return fmt.Errorf("toggle %q requires boolean value", fld.ID)
			}
		case NodeSelect:
			s, err := valNode.AsString()
			if err != nil {
				return fmt.Errorf("select %q requires string option id", fld.ID)
			}
			validOpt := false
			for _, opt := range fld.Options {
				if opt.ID == s {
					validOpt = true
					break
				}
			}
			if !validOpt {
				return fmt.Errorf("select %q value %q is not a declared option", fld.ID, s)
			}
		case NodeShortcut:
			s, err := valNode.AsString()
			if err != nil {
				return fmt.Errorf("shortcut %q requires string value", fld.ID)
			}
			if s != "" && !isValidLabel(s) {
				return fmt.Errorf("shortcut %q value invalid", fld.ID)
			}
		}
	}
	return nil
}

// DecodeActionEvent 严格解码线协议中的 ui.action 请求体为 ActionEvent。
func DecodeActionEvent(raw []byte) (ActionEvent, error) {
	if len(raw) == 0 {
		return ActionEvent{}, fmt.Errorf("action event is empty")
	}
	if len(raw) > MaxDocumentBytes {
		return ActionEvent{}, fmt.Errorf("action event exceeds 64 KiB limit")
	}
	root, err := strictjson.Parse(raw, MaxJSONDepth)
	if err != nil {
		return ActionEvent{}, err
	}
	if root.Kind != strictjson.KindObject {
		return ActionEvent{}, fmt.Errorf("action event must be a JSON object")
	}
	allowed := map[string]bool{
		"documentId":   false,
		"slot":         false,
		"revision":     false,
		"actionId":     false,
		"values":       false,
		"gestureToken": false,
	}
	for _, f := range root.Fields {
		if _, ok := allowed[f.Key]; !ok {
			return ActionEvent{}, fmt.Errorf("unknown action event field %q", f.Key)
		}
		if f.Value.Kind == strictjson.KindNull {
			return ActionEvent{}, fmt.Errorf("action event field %q must not be null", f.Key)
		}
		allowed[f.Key] = true
	}
	for _, k := range []string{"documentId", "slot", "revision", "actionId", "values"} {
		if !allowed[k] {
			return ActionEvent{}, fmt.Errorf("missing action event field %q", k)
		}
	}
	docID, err := root.Get("documentId").AsString()
	if err != nil || !isValidID(docID) {
		return ActionEvent{}, fmt.Errorf("invalid action documentId")
	}
	slotStr, err := root.Get("slot").AsString()
	if err != nil || !SlotKind(slotStr).IsNativeSlot() {
		return ActionEvent{}, fmt.Errorf("invalid action slot %q", slotStr)
	}
	rev, err := root.Get("revision").AsUint64()
	if err != nil || rev < 1 || rev > MaxRevision {
		return ActionEvent{}, fmt.Errorf("invalid action revision")
	}
	actID, err := root.Get("actionId").AsString()
	if err != nil || !isValidID(actID) {
		return ActionEvent{}, fmt.Errorf("invalid action actionId")
	}
	var gestureToken string
	if gn := root.Get("gestureToken"); gn != nil {
		tok, err := gn.AsString()
		if err != nil || !isValidGestureToken(tok) {
			return ActionEvent{}, fmt.Errorf("invalid action gestureToken")
		}
		gestureToken = tok
	}
	valsNode := root.Get("values")
	if valsNode.Kind != strictjson.KindObject {
		return ActionEvent{}, fmt.Errorf("action values must be an object")
	}
	if len(valsNode.Fields) > MaxControls {
		return ActionEvent{}, fmt.Errorf("action values exceeds %d fields", MaxControls)
	}
	vals := make(map[string]json.RawMessage, len(valsNode.Fields))
	for _, vf := range valsNode.Fields {
		if !isValidID(vf.Key) {
			return ActionEvent{}, fmt.Errorf("invalid action value field id %q", vf.Key)
		}
		if vf.Value.Kind != strictjson.KindString && vf.Value.Kind != strictjson.KindBool {
			return ActionEvent{}, fmt.Errorf("action value %q must be string or boolean", vf.Key)
		}
		vals[vf.Key] = vf.Value.CloneRaw()
	}
	return ActionEvent{
		DocumentID:   docID,
		Slot:         SlotKind(slotStr),
		Revision:     rev,
		ActionID:     actID,
		Values:       vals,
		GestureToken: gestureToken,
	}, nil
}
