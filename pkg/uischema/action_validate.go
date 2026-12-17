// action_validate.go 实现原生轻槽位动作事件解码（DecodeActionEvent）与递归控件校验（ValidateAction）。
package uischema

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

type actionTargetSpec struct {
	disabled        bool
	requiresGesture bool
}

type collectedControls struct {
	actions   map[string]actionTargetSpec
	autoSub   map[string]Node
	fileDrops map[string]bool
	fields    []Node
}

func newCollectedControls() collectedControls {
	return collectedControls{
		actions:   make(map[string]actionTargetSpec),
		autoSub:   make(map[string]Node),
		fileDrops: make(map[string]bool),
	}
}

func collectDocumentControls(nodes []Node, out *collectedControls) {
	for _, nd := range nodes {
		switch nd.Kind {
		case NodeButton:
			out.actions[nd.ID] = actionTargetSpec{disabled: nd.Disabled, requiresGesture: nd.RequiresGesture}
		case NodeInput, NodeToggle, NodeSelect, NodeShortcut:
			out.fields = append(out.fields, nd)
			if nd.SubmitOnChange {
				out.autoSub[nd.ID] = nd
			}
		case NodeCardGrid:
			if nd.CardGrid != nil {
				for _, it := range nd.CardGrid.Items {
					out.actions[it.ActionID] = actionTargetSpec{requiresGesture: it.RequiresGesture}
					for _, ca := range it.CornerActions {
						out.actions[ca.ID] = actionTargetSpec{requiresGesture: ca.RequiresGesture}
					}
				}
				if nd.CardGrid.AddCard != nil {
					out.actions[nd.CardGrid.AddCard.ID] = actionTargetSpec{requiresGesture: nd.CardGrid.AddCard.RequiresGesture}
				}
			}
		case NodeFileDrop:
			if nd.FileDrop != nil {
				out.fileDrops[nd.FileDrop.ActionID] = nd.Disabled
			}
		}
		if len(nd.Children) > 0 {
			collectDocumentControls(nd.Children, out)
		}
	}
}

// ValidateAction 校验用户提交的动作事件是否严格匹配当前已验证的 v2 原生轻槽位文档。
// 要求 documentId、slot、revision、actionId 与手势令牌合法，且 values 有且仅有对应作用域表单控件并类型匹配；
// 模态窗/子弹窗关闭动作跳过必填校验，NodeFileDrop 动作校验受控选图结果字段。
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

	// 取消/关闭动作绝不经过必填表单预校验，保障宿主始终可立即释放模态窗或子弹窗。
	if (doc.Modal != nil && doc.Modal.DismissActionID != "" && event.ActionID == doc.Modal.DismissActionID) ||
		(doc.SubDialog != nil && doc.SubDialog.DismissActionID != "" && event.ActionID == doc.SubDialog.DismissActionID) {
		if len(event.Values) != 0 {
			return fmt.Errorf("dismiss action %q must carry empty values", event.ActionID)
		}
		return nil
	}

	// 若命中内嵌子弹窗作用域，仅校验子弹窗内表单控件，避免与主弹窗表单互相干扰。
	if doc.SubDialog != nil {
		subCtrl := newCollectedControls()
		collectDocumentControls(doc.SubDialog.Nodes, &subCtrl)
		if doc.SubDialog.SubmitActionID != "" {
			subCtrl.actions[doc.SubDialog.SubmitActionID] = actionTargetSpec{requiresGesture: doc.SubDialog.RequiresGesture}
		}
		if matched, err := tryValidateScopedAction(event, subCtrl); matched {
			return err
		}
	}

	mainCtrl := newCollectedControls()
	collectDocumentControls(doc.Nodes, &mainCtrl)
	if doc.Footer != nil {
		if doc.Footer.ClickActionID != "" {
			mainCtrl.actions[doc.Footer.ClickActionID] = actionTargetSpec{}
		}
		if doc.Footer.HeaderActionID != "" {
			mainCtrl.actions[doc.Footer.HeaderActionID] = actionTargetSpec{requiresGesture: doc.Footer.HeaderActionRequiresGesture}
		}
	}
	if doc.Modal != nil && len(doc.Modal.HeaderActions) > 0 {
		collectDocumentControls(doc.Modal.HeaderActions, &mainCtrl)
	}
	if matched, err := tryValidateScopedAction(event, mainCtrl); matched {
		return err
	}

	if len(mainCtrl.actions) == 0 && len(mainCtrl.autoSub) == 0 && len(mainCtrl.fileDrops) == 0 {
		// start_pane_item 允许声明独立于文档 ID 的点击动作标识 actionId。
		if doc.StartPaneItem != nil && doc.StartPaneItem.ActionID != "" && event.ActionID == doc.StartPaneItem.ActionID {
			return validateActionValues(mainCtrl.fields, event.Values)
		}
		// 无按钮与即时提交子节点的极简轻槽位（如 composer_item / composer_chip / reply_action）允许直接触发文档自身 ID。
		if event.ActionID == doc.ID {
			return validateActionValues(mainCtrl.fields, event.Values)
		}
	}
	return fmt.Errorf("unknown actionId %q", event.ActionID)
}

func tryValidateScopedAction(event ActionEvent, ctrl collectedControls) (bool, error) {
	if disabled, ok := ctrl.fileDrops[event.ActionID]; ok {
		if disabled {
			return true, fmt.Errorf("file drop %q is disabled", event.ActionID)
		}
		return true, validateFileDropResultValues(event.ActionID, event.Values)
	}
	if act, ok := ctrl.actions[event.ActionID]; ok {
		if act.disabled {
			return true, fmt.Errorf("action button %q is disabled", event.ActionID)
		}
		if act.requiresGesture && event.GestureToken == "" {
			return true, fmt.Errorf("action button %q requires non-empty gestureToken", event.ActionID)
		}
		return true, validateActionValues(ctrl.fields, event.Values)
	}
	if ctl, ok := ctrl.autoSub[event.ActionID]; ok {
		if ctl.Disabled {
			return true, fmt.Errorf("action control %q is disabled", event.ActionID)
		}
		if ctl.RequiresGesture && event.GestureToken == "" {
			return true, fmt.Errorf("action control %q requires non-empty gestureToken", event.ActionID)
		}
		return true, validateActionValues(ctrl.fields, event.Values)
	}
	return false, nil
}

func validateFileDropResultValues(actionID string, values map[string]json.RawMessage) error {
	rawStatus, ok := values[FileDropFieldStatus]
	if !ok {
		return fmt.Errorf("file drop %q requires %q value", actionID, FileDropFieldStatus)
	}
	stNode, err := strictjson.Parse(rawStatus, MaxJSONDepth)
	if err != nil {
		return fmt.Errorf("file drop %q status invalid JSON: %w", actionID, err)
	}
	status, err := stNode.AsString()
	if err != nil || (status != "ok" && status != "canceled" && status != "error") {
		return fmt.Errorf("file drop %q status must be ok, canceled, or error", actionID)
	}
	for k, raw := range values {
		switch k {
		case FileDropFieldStatus:
		case FileDropFieldImageRef:
			n, err := strictjson.Parse(raw, MaxJSONDepth)
			if err != nil {
				return fmt.Errorf("file drop %q image_ref invalid JSON: %w", actionID, err)
			}
			ref, err := n.AsString()
			if err != nil || (ref != "" && !isValidOpaqueImageRef(ref)) {
				return fmt.Errorf("file drop %q has invalid image_ref", actionID)
			}
		case FileDropFieldFileName:
			n, err := strictjson.Parse(raw, MaxJSONDepth)
			if err != nil {
				return fmt.Errorf("file drop %q file_name invalid JSON: %w", actionID, err)
			}
			name, err := n.AsString()
			if err != nil || (name != "" && !isValidLabel(name)) {
				return fmt.Errorf("file drop %q has invalid file_name", actionID)
			}
		case FileDropFieldErrorMessage:
			n, err := strictjson.Parse(raw, MaxJSONDepth)
			if err != nil {
				return fmt.Errorf("file drop %q error_message invalid JSON: %w", actionID, err)
			}
			msg, err := n.AsString()
			if err != nil || (msg != "" && !isValidTooltip(msg)) {
				return fmt.Errorf("file drop %q has invalid error_message", actionID)
			}
		default:
			return fmt.Errorf("file drop %q received unknown value field %q", actionID, k)
		}
	}
	if status == "ok" {
		rawRef, hasRef := values[FileDropFieldImageRef]
		if !hasRef || string(rawRef) == `""` {
			return fmt.Errorf("file drop %q status=ok requires non-empty image_ref", actionID)
		}
	}
	return nil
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
			if s == "" && fld.Presentation != "" && !fld.Required {
				continue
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
