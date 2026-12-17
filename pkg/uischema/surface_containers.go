// surface_containers.go 定义 v2.5 侧栏底槽（FooterSpec）与单表面两层原生模态窗（ModalSpec / SubDialogSpec）的声明式契约、解码与校验。
package uischema

import (
	"fmt"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// MaxModalHeaderActions 限定原生模态窗标题栏允许声明的最大动作节点数。
const MaxModalHeaderActions = 6

// FooterSpec 描述 sidebar_footer_item 槽位的底栏图标按钮与悬停浮层头部元信息。
type FooterSpec struct {
	Icon                        string `json:"icon,omitempty"`
	Label                       string `json:"label,omitempty"`
	Tooltip                     string `json:"tooltip,omitempty"`
	ClickActionID               string `json:"clickActionId,omitempty"`
	PopoverTitle                string `json:"popoverTitle,omitempty"`
	PopoverWidth                int    `json:"popoverWidth,omitempty"`
	PopoverMaxHeight            int    `json:"popoverMaxHeight,omitempty"`
	HeaderActionLabel           string `json:"headerActionLabel,omitempty"`
	HeaderActionID              string `json:"headerActionId,omitempty"`
	HeaderActionRequiresGesture bool   `json:"headerActionRequiresGesture,omitempty"`
}

// Clone 返回 FooterSpec 的值拷贝副本。
func (f *FooterSpec) Clone() *FooterSpec {
	if f == nil {
		return nil
	}
	cp := *f
	return &cp
}

// ModalSpec 描述 modal 槽位居中原生模态窗的尺寸、半透明暗幕风格、头部操作按钮与异步关闭回调 ID。
type ModalSpec struct {
	MaxWidth        int    `json:"maxWidth,omitempty"`
	MaxHeight       int    `json:"maxHeight,omitempty"`
	BackdropStyle   string `json:"backdropStyle,omitempty"`
	HeaderActions   []Node `json:"headerActions,omitempty"`
	DismissActionID string `json:"dismissActionId,omitempty"`
}

// Clone 返回 ModalSpec 的深拷贝。
func (m *ModalSpec) Clone() *ModalSpec {
	if m == nil {
		return nil
	}
	cp := *m
	if len(m.HeaderActions) > 0 {
		cp.HeaderActions = make([]Node, len(m.HeaderActions))
		for i := range m.HeaderActions {
			cp.HeaderActions[i] = m.HeaderActions[i].Clone()
		}
	}
	return &cp
}

// SubDialogSpec 描述同一 modal 文档中内嵌的二级表单或二次确认子弹窗。
// 取消/关闭动作由宿主直接释放 UI 且绕过必填字段校验，再异步通知 DismissActionID。
type SubDialogSpec struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	ConfirmLabel    string `json:"confirmLabel,omitempty"`
	CancelLabel     string `json:"cancelLabel,omitempty"`
	Danger          bool   `json:"danger,omitempty"`
	Nodes           []Node `json:"nodes,omitempty"`
	SubmitActionID  string `json:"submitActionId,omitempty"`
	DismissActionID string `json:"dismissActionId,omitempty"`
	RequiresGesture bool   `json:"requiresGesture,omitempty"`
}

// Clone 返回 SubDialogSpec 的深拷贝。
func (sd *SubDialogSpec) Clone() *SubDialogSpec {
	if sd == nil {
		return nil
	}
	cp := *sd
	if len(sd.Nodes) > 0 {
		cp.Nodes = make([]Node, len(sd.Nodes))
		for i := range sd.Nodes {
			cp.Nodes[i] = sd.Nodes[i].Clone()
		}
	}
	return &cp
}

func decodeFooterSpec(n *strictjson.Node) (*FooterSpec, error) {
	opt := []string{
		"icon", "label", "tooltip", "clickActionId",
		"popoverTitle", "popoverWidth", "popoverMaxHeight",
		"headerActionLabel", "headerActionId", "headerActionRequiresGesture",
	}
	if err := n.CheckObjectFields(nil, opt); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &FooterSpec{
		Icon:                        r.OptStr("icon"),
		Label:                       r.OptStr("label"),
		Tooltip:                     r.OptStr("tooltip"),
		ClickActionID:               r.OptStr("clickActionId"),
		PopoverTitle:                r.OptStr("popoverTitle"),
		HeaderActionLabel:           r.OptStr("headerActionLabel"),
		HeaderActionID:              r.OptStr("headerActionId"),
		HeaderActionRequiresGesture: r.OptBool("headerActionRequiresGesture"),
	}
	if r.Err != nil {
		return nil, r.Err
	}
	if v, ok, err := n.OptInt64("popoverWidth"); err != nil {
		return nil, fmt.Errorf("popoverWidth: %w", err)
	} else if ok {
		out.PopoverWidth = int(v)
	}
	if v, ok, err := n.OptInt64("popoverMaxHeight"); err != nil {
		return nil, fmt.Errorf("popoverMaxHeight: %w", err)
	} else if ok {
		out.PopoverMaxHeight = int(v)
	}
	return out, nil
}

func decodeModalSpec(n *strictjson.Node, st *nodeDecodeState) (*ModalSpec, error) {
	opt := []string{"maxWidth", "maxHeight", "backdropStyle", "headerActions", "dismissActionId"}
	if err := n.CheckObjectFields(nil, opt); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &ModalSpec{
		BackdropStyle:   r.OptStr("backdropStyle"),
		DismissActionID: r.OptStr("dismissActionId"),
	}
	if r.Err != nil {
		return nil, r.Err
	}
	if v, ok, err := n.OptInt64("maxWidth"); err != nil {
		return nil, fmt.Errorf("maxWidth: %w", err)
	} else if ok {
		out.MaxWidth = int(v)
	}
	if v, ok, err := n.OptInt64("maxHeight"); err != nil {
		return nil, fmt.Errorf("maxHeight: %w", err)
	} else if ok {
		out.MaxHeight = int(v)
	}
	if hn := n.Get("headerActions"); hn != nil {
		nodes, err := decodeNodeList(hn, 1, st)
		if err != nil {
			return nil, fmt.Errorf("headerActions: %w", err)
		}
		out.HeaderActions = nodes
	}
	return out, nil
}

func decodeSubDialogSpec(n *strictjson.Node, st *nodeDecodeState) (*SubDialogSpec, error) {
	req := []string{"id", "title"}
	opt := []string{"confirmLabel", "cancelLabel", "danger", "nodes", "submitActionId", "dismissActionId", "requiresGesture"}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &SubDialogSpec{
		ID:              r.ReqStr("id"),
		Title:           r.ReqStr("title"),
		ConfirmLabel:    r.OptStr("confirmLabel"),
		CancelLabel:     r.OptStr("cancelLabel"),
		Danger:          r.OptBool("danger"),
		SubmitActionID:  r.OptStr("submitActionId"),
		DismissActionID: r.OptStr("dismissActionId"),
		RequiresGesture: r.OptBool("requiresGesture"),
	}
	if r.Err != nil {
		return nil, r.Err
	}
	if nn := n.Get("nodes"); nn != nil {
		nodes, err := decodeNodeList(nn, 1, st)
		if err != nil {
			return nil, fmt.Errorf("nodes: %w", err)
		}
		out.Nodes = nodes
	}
	return out, nil
}

func validateFooterSpec(f *FooterSpec, st *docValidateState) error {
	if f.Icon != "" && !isValidIcon(f.Icon) {
		return fmt.Errorf("footer: invalid icon %q", f.Icon)
	}
	if f.Label != "" && !isValidLabel(f.Label) {
		return fmt.Errorf("footer: invalid label")
	}
	if f.Tooltip != "" && !isValidTooltip(f.Tooltip) {
		return fmt.Errorf("footer: invalid tooltip")
	}
	if f.PopoverTitle != "" && !isValidLabel(f.PopoverTitle) {
		return fmt.Errorf("footer: invalid popoverTitle")
	}
	if f.PopoverWidth != 0 && (f.PopoverWidth < 200 || f.PopoverWidth > 560) {
		return fmt.Errorf("footer: popoverWidth %d out of range [200..560]", f.PopoverWidth)
	}
	if f.PopoverMaxHeight != 0 && (f.PopoverMaxHeight < 160 || f.PopoverMaxHeight > 640) {
		return fmt.Errorf("footer: popoverMaxHeight %d out of range [160..640]", f.PopoverMaxHeight)
	}
	if f.ClickActionID != "" {
		if err := registerInteractiveID(f.ClickActionID, "footer.clickActionId", st); err != nil {
			return err
		}
	}
	if (f.HeaderActionLabel != "") != (f.HeaderActionID != "") {
		return fmt.Errorf("footer: headerActionLabel and headerActionId must be set together")
	}
	if f.HeaderActionLabel != "" {
		if !isValidLabel(f.HeaderActionLabel) {
			return fmt.Errorf("footer: invalid headerActionLabel")
		}
		if err := registerInteractiveID(f.HeaderActionID, "footer.headerActionId", st); err != nil {
			return err
		}
	}
	return nil
}

func validateModalSpec(m *ModalSpec, st *docValidateState) error {
	if m.MaxWidth != 0 && (m.MaxWidth < 320 || m.MaxWidth > 1200) {
		return fmt.Errorf("modal: maxWidth %d out of range [320..1200]", m.MaxWidth)
	}
	if m.MaxHeight != 0 && (m.MaxHeight < 240 || m.MaxHeight > 960) {
		return fmt.Errorf("modal: maxHeight %d out of range [240..960]", m.MaxHeight)
	}
	if m.BackdropStyle != "" && m.BackdropStyle != "standard" && m.BackdropStyle != "translucent" {
		return fmt.Errorf("modal: unsupported backdropStyle %q", m.BackdropStyle)
	}
	if len(m.HeaderActions) > MaxModalHeaderActions {
		return fmt.Errorf("modal: headerActions exceeds %d items", MaxModalHeaderActions)
	}
	for i, nd := range m.HeaderActions {
		if nd.Kind != NodeButton && nd.Kind != NodeBadge && nd.Kind != NodeText {
			return fmt.Errorf("modal.headerActions[%d]: only button, badge, or text nodes are allowed", i)
		}
	}
	if err := validateNodeSlice(m.HeaderActions, 1, "modal.headerActions", st); err != nil {
		return err
	}
	if m.DismissActionID != "" {
		if err := registerInteractiveID(m.DismissActionID, "modal.dismissActionId", st); err != nil {
			return err
		}
	}
	return nil
}

func validateSubDialogSpec(sd *SubDialogSpec, st *docValidateState) error {
	if !isValidID(sd.ID) {
		return fmt.Errorf("subDialog: invalid id %q", sd.ID)
	}
	if !isValidLabel(sd.Title) {
		return fmt.Errorf("subDialog: invalid title")
	}
	if sd.ConfirmLabel != "" && !isValidLabel(sd.ConfirmLabel) {
		return fmt.Errorf("subDialog: invalid confirmLabel")
	}
	if sd.CancelLabel != "" && !isValidLabel(sd.CancelLabel) {
		return fmt.Errorf("subDialog: invalid cancelLabel")
	}
	if sd.SubmitActionID != "" {
		if err := registerInteractiveID(sd.SubmitActionID, "subDialog.submitActionId", st); err != nil {
			return err
		}
	}
	if sd.DismissActionID != "" {
		if err := registerInteractiveID(sd.DismissActionID, "subDialog.dismissActionId", st); err != nil {
			return err
		}
	}
	return validateNodeSlice(sd.Nodes, 1, "subDialog.nodes", st)
}
