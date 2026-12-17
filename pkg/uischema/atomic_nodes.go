// atomic_nodes.go 定义 v2.5 三类不可替代的通用原生原子节点（card_grid、image、file_drop）的数据契约、严格解码与校验。
package uischema

import (
	"fmt"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// FileDropFieldStatus 等常量定义 NodeFileDrop 异步完成选图/拖放后经 ActionEvent.Values 回传的固定结果键名。
const (
	FileDropFieldStatus       = "status"
	FileDropFieldImageRef     = "image_ref"
	FileDropFieldFileName     = "file_name"
	FileDropFieldErrorMessage = "error_message"
)

// SwatchPreview 仅承载纯十六进制语义色值，供宿主在不同卡片布局下绘制双栏色块或缩略图，零脚本、零自由样式。
type SwatchPreview struct {
	Bg           string `json:"bg"`
	Sidebar      string `json:"sidebar"`
	Accent       string `json:"accent"`
	InkMuted     string `json:"inkMuted,omitempty"`
	InkFaint     string `json:"inkFaint,omitempty"`
	BackdropFrom string `json:"backdropFrom,omitempty"`
	BackdropTo   string `json:"backdropTo,omitempty"`
}

// Clone 返回 SwatchPreview 的值拷贝副本。
func (p *SwatchPreview) Clone() *SwatchPreview {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// CardCornerAction 描述卡片右上角的受控角标操作按钮（每卡最多 3 个，点击独立派发不穿透整卡）。
type CardCornerAction struct {
	ID              string `json:"id"`
	Icon            string `json:"icon"`
	Tooltip         string `json:"tooltip,omitempty"`
	Danger          bool   `json:"danger,omitempty"`
	RequiresGesture bool   `json:"requiresGesture,omitempty"`
}

// CardAddSpec 描述卡片网格尾部的虚线新增动作卡。
type CardAddSpec struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Icon            string `json:"icon,omitempty"`
	RequiresGesture bool   `json:"requiresGesture,omitempty"`
}

// Clone 返回 CardAddSpec 的值拷贝副本。
func (a *CardAddSpec) Clone() *CardAddSpec {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

// CardGridItem 描述卡片网格中的单张受控卡片条目（按业务 ID 作为渲染稳定键）。
type CardGridItem struct {
	ID              string             `json:"id"`
	Title           string             `json:"title"`
	Subtitle        string             `json:"subtitle,omitempty"`
	Selected        bool               `json:"selected,omitempty"`
	BadgeIcon       string             `json:"badgeIcon,omitempty"`
	BadgeTooltip    string             `json:"badgeTooltip,omitempty"`
	ActionID        string             `json:"actionId"`
	RequiresGesture bool               `json:"requiresGesture,omitempty"`
	Preview         *SwatchPreview     `json:"preview,omitempty"`
	CornerActions   []CardCornerAction `json:"cornerActions,omitempty"`
}

// Clone 返回 CardGridItem 的深拷贝。
func (it CardGridItem) Clone() CardGridItem {
	out := it
	if it.Preview != nil {
		out.Preview = it.Preview.Clone()
	}
	if len(it.CornerActions) > 0 {
		out.CornerActions = make([]CardCornerAction, len(it.CornerActions))
		copy(out.CornerActions, it.CornerActions)
	}
	return out
}

// CardGridSpec 描述原生虚拟化多列卡片网格节点配置。
type CardGridSpec struct {
	Layout       string         `json:"layout,omitempty"`
	Columns      int            `json:"columns,omitempty"`
	MinCardWidth int            `json:"minCardWidth,omitempty"`
	Gap          int            `json:"gap,omitempty"`
	ThumbHeight  int            `json:"thumbHeight,omitempty"`
	Items        []CardGridItem `json:"items"`
	AddCard      *CardAddSpec   `json:"addCard,omitempty"`
}

// EffectiveLayout 返回卡片网格生效布局（"compact" 或默认 "card"）。
func (g CardGridSpec) EffectiveLayout() string {
	if g.Layout == "compact" {
		return "compact"
	}
	return "card"
}

// Clone 返回 CardGridSpec 的深拷贝。
func (g *CardGridSpec) Clone() *CardGridSpec {
	if g == nil {
		return nil
	}
	cp := *g
	if len(g.Items) > 0 {
		cp.Items = make([]CardGridItem, len(g.Items))
		for i := range g.Items {
			cp.Items[i] = g.Items[i].Clone()
		}
	}
	if g.AddCard != nil {
		cp.AddCard = g.AddCard.Clone()
	}
	return &cp
}

// ImageSpec 描述受控不透明引用图片展示节点（仅接受宿主颁发的不透明 ImageRef，零任意本地路径）。
type ImageSpec struct {
	ImageRef     string `json:"imageRef"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Fit          string `json:"fit,omitempty"`
	FallbackIcon string `json:"fallbackIcon,omitempty"`
}

// Clone 返回 ImageSpec 的值拷贝副本。
func (im *ImageSpec) Clone() *ImageSpec {
	if im == nil {
		return nil
	}
	cp := *im
	return &cp
}

// FileDropSpec 描述受控本地文件选图与拖放导入区节点。
// 点击上传按钮或拖放文件由宿主异步完成校验与落盘，随后经新一轮 ActionEvent 回传不透明结果。
type FileDropSpec struct {
	ID          string `json:"id"`
	Accept      string `json:"accept"`
	DropHint    string `json:"dropHint,omitempty"`
	UploadLabel string `json:"uploadLabel"`
	ActionID    string `json:"actionId"`
}

// Clone 返回 FileDropSpec 的值拷贝副本。
func (fd *FileDropSpec) Clone() *FileDropSpec {
	if fd == nil {
		return nil
	}
	cp := *fd
	return &cp
}

func isValidOpaqueImageRef(s string) bool {
	if len(s) == 0 || len(s) > MaxImageRefLen {
		return false
	}
	return isValidGestureToken(s)
}

func decodeCardGridSpec(n *strictjson.Node) (*CardGridSpec, error) {
	if err := n.CheckObjectFields([]string{"items"}, []string{"layout", "columns", "minCardWidth", "gap", "thumbHeight", "addCard"}); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	spec := &CardGridSpec{Layout: r.OptStr("layout")}
	if r.Err != nil {
		return nil, r.Err
	}
	if v, ok, err := n.OptInt64("columns"); err != nil {
		return nil, fmt.Errorf("columns: %w", err)
	} else if ok {
		spec.Columns = int(v)
	}
	if v, ok, err := n.OptInt64("minCardWidth"); err != nil {
		return nil, fmt.Errorf("minCardWidth: %w", err)
	} else if ok {
		spec.MinCardWidth = int(v)
	}
	if v, ok, err := n.OptInt64("gap"); err != nil {
		return nil, fmt.Errorf("gap: %w", err)
	} else if ok {
		spec.Gap = int(v)
	}
	if v, ok, err := n.OptInt64("thumbHeight"); err != nil {
		return nil, fmt.Errorf("thumbHeight: %w", err)
	} else if ok {
		spec.ThumbHeight = int(v)
	}
	itemsNode := n.Get("items")
	if itemsNode == nil || itemsNode.Kind != strictjson.KindArray {
		return nil, fmt.Errorf("cardGrid requires array items")
	}
	if len(itemsNode.Elems) > MaxCardGridItemsTotal {
		return nil, fmt.Errorf("cardGrid items exceeds %d", MaxCardGridItemsTotal)
	}
	spec.Items = make([]CardGridItem, len(itemsNode.Elems))
	for i, elem := range itemsNode.Elems {
		it, err := decodeCardGridItem(elem)
		if err != nil {
			return nil, fmt.Errorf("items[%d]: %w", i, err)
		}
		spec.Items[i] = it
	}
	if an := n.Get("addCard"); an != nil {
		addSpec, err := decodeCardAddSpec(an)
		if err != nil {
			return nil, fmt.Errorf("addCard: %w", err)
		}
		spec.AddCard = addSpec
	}
	return spec, nil
}

func decodeCardGridItem(n *strictjson.Node) (CardGridItem, error) {
	req := []string{"id", "title", "actionId"}
	opt := []string{"subtitle", "selected", "badgeIcon", "badgeTooltip", "requiresGesture", "preview", "cornerActions"}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return CardGridItem{}, err
	}
	r := strictjson.FieldReader{Node: n}
	it := CardGridItem{
		ID:              r.ReqStr("id"),
		Title:           r.ReqStr("title"),
		Subtitle:        r.OptStr("subtitle"),
		Selected:        r.OptBool("selected"),
		BadgeIcon:       r.OptStr("badgeIcon"),
		BadgeTooltip:    r.OptStr("badgeTooltip"),
		ActionID:        r.ReqStr("actionId"),
		RequiresGesture: r.OptBool("requiresGesture"),
	}
	if r.Err != nil {
		return CardGridItem{}, r.Err
	}
	if pn := n.Get("preview"); pn != nil {
		pv, err := decodeSwatchPreview(pn)
		if err != nil {
			return CardGridItem{}, fmt.Errorf("preview: %w", err)
		}
		it.Preview = pv
	}
	if cn := n.Get("cornerActions"); cn != nil {
		if cn.Kind != strictjson.KindArray {
			return CardGridItem{}, fmt.Errorf("cornerActions must be an array")
		}
		if len(cn.Elems) > MaxCardCornerActions {
			return CardGridItem{}, fmt.Errorf("cornerActions exceeds %d", MaxCardCornerActions)
		}
		it.CornerActions = make([]CardCornerAction, len(cn.Elems))
		for i, elem := range cn.Elems {
			ca, err := decodeCardCornerAction(elem)
			if err != nil {
				return CardGridItem{}, fmt.Errorf("cornerActions[%d]: %w", i, err)
			}
			it.CornerActions[i] = ca
		}
	}
	return it, nil
}

func decodeSwatchPreview(n *strictjson.Node) (*SwatchPreview, error) {
	req := []string{"bg", "sidebar", "accent"}
	opt := []string{"inkMuted", "inkFaint", "backdropFrom", "backdropTo"}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	pv := &SwatchPreview{
		Bg:           r.ReqStr("bg"),
		Sidebar:      r.ReqStr("sidebar"),
		Accent:       r.ReqStr("accent"),
		InkMuted:     r.OptStr("inkMuted"),
		InkFaint:     r.OptStr("inkFaint"),
		BackdropFrom: r.OptStr("backdropFrom"),
		BackdropTo:   r.OptStr("backdropTo"),
	}
	return pv, r.Err
}

func decodeCardCornerAction(n *strictjson.Node) (CardCornerAction, error) {
	if err := n.CheckObjectFields([]string{"id", "icon"}, []string{"tooltip", "danger", "requiresGesture"}); err != nil {
		return CardCornerAction{}, err
	}
	r := strictjson.FieldReader{Node: n}
	ca := CardCornerAction{
		ID:              r.ReqStr("id"),
		Icon:            r.ReqStr("icon"),
		Tooltip:         r.OptStr("tooltip"),
		Danger:          r.OptBool("danger"),
		RequiresGesture: r.OptBool("requiresGesture"),
	}
	return ca, r.Err
}

func decodeCardAddSpec(n *strictjson.Node) (*CardAddSpec, error) {
	if err := n.CheckObjectFields([]string{"id", "label"}, []string{"icon", "requiresGesture"}); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &CardAddSpec{
		ID:              r.ReqStr("id"),
		Label:           r.ReqStr("label"),
		Icon:            r.OptStr("icon"),
		RequiresGesture: r.OptBool("requiresGesture"),
	}
	return out, r.Err
}

func decodeImageSpec(n *strictjson.Node) (*ImageSpec, error) {
	if err := n.CheckObjectFields([]string{"imageRef"}, []string{"width", "height", "fit", "fallbackIcon"}); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &ImageSpec{
		ImageRef:     r.ReqStr("imageRef"),
		Fit:          r.OptStr("fit"),
		FallbackIcon: r.OptStr("fallbackIcon"),
	}
	if r.Err != nil {
		return nil, r.Err
	}
	if v, ok, err := n.OptInt64("width"); err != nil {
		return nil, fmt.Errorf("width: %w", err)
	} else if ok {
		out.Width = int(v)
	}
	if v, ok, err := n.OptInt64("height"); err != nil {
		return nil, fmt.Errorf("height: %w", err)
	} else if ok {
		out.Height = int(v)
	}
	return out, nil
}

func decodeFileDropSpec(n *strictjson.Node) (*FileDropSpec, error) {
	req := []string{"id", "accept", "uploadLabel", "actionId"}
	opt := []string{"dropHint"}
	if err := n.CheckObjectFields(req, opt); err != nil {
		return nil, err
	}
	r := strictjson.FieldReader{Node: n}
	out := &FileDropSpec{
		ID:          r.ReqStr("id"),
		Accept:      r.ReqStr("accept"),
		DropHint:    r.OptStr("dropHint"),
		UploadLabel: r.ReqStr("uploadLabel"),
		ActionID:    r.ReqStr("actionId"),
	}
	return out, r.Err
}

func validateCardGridNode(n Node, path string, st *docValidateState) error {
	if n.CardGrid == nil {
		return fmt.Errorf("%s: card_grid node requires cardGrid spec", path)
	}
	g := n.CardGrid
	if g.Layout != "" && g.Layout != "compact" && g.Layout != "card" {
		return fmt.Errorf("%s: unsupported cardGrid layout %q", path, g.Layout)
	}
	if g.Columns < 0 || g.Columns > 8 {
		return fmt.Errorf("%s: cardGrid columns %d out of range [0..8]", path, g.Columns)
	}
	if g.MinCardWidth != 0 && (g.MinCardWidth < 80 || g.MinCardWidth > 480) {
		return fmt.Errorf("%s: cardGrid minCardWidth %d out of range [80..480]", path, g.MinCardWidth)
	}
	if g.Gap < 0 || g.Gap > MaxGapPx {
		return fmt.Errorf("%s: cardGrid gap %d out of range [0..%d]", path, g.Gap, MaxGapPx)
	}
	if g.ThumbHeight != 0 && (g.ThumbHeight < 16 || g.ThumbHeight > 240) {
		return fmt.Errorf("%s: cardGrid thumbHeight %d out of range [16..240]", path, g.ThumbHeight)
	}
	st.cardGridItems += len(g.Items)
	if st.cardGridItems > MaxCardGridItemsTotal {
		return fmt.Errorf("%s: total card_grid items exceeds %d", path, MaxCardGridItemsTotal)
	}
	seenItemIDs := make(map[string]struct{}, len(g.Items))
	for i, it := range g.Items {
		itemPath := fmt.Sprintf("%s.cardGrid.items[%d]", path, i)
		if !isValidID(it.ID) {
			return fmt.Errorf("%s: invalid item id %q", itemPath, it.ID)
		}
		if _, dup := seenItemIDs[it.ID]; dup {
			return fmt.Errorf("%s: duplicate item id %q", itemPath, it.ID)
		}
		seenItemIDs[it.ID] = struct{}{}
		if !isValidLabel(it.Title) {
			return fmt.Errorf("%s: invalid item title", itemPath)
		}
		if it.Subtitle != "" && !isValidTooltip(it.Subtitle) {
			return fmt.Errorf("%s: invalid item subtitle", itemPath)
		}
		if it.BadgeIcon != "" && !isValidIcon(it.BadgeIcon) {
			return fmt.Errorf("%s: invalid badgeIcon %q", itemPath, it.BadgeIcon)
		}
		if it.BadgeTooltip != "" && !isValidTooltip(it.BadgeTooltip) {
			return fmt.Errorf("%s: invalid badgeTooltip", itemPath)
		}
		if err := registerInteractiveID(it.ActionID, itemPath, st); err != nil {
			return err
		}
		if it.Preview != nil {
			if err := validateSwatchPreview(it.Preview, itemPath+".preview"); err != nil {
				return err
			}
		}
		if len(it.CornerActions) > MaxCardCornerActions {
			return fmt.Errorf("%s: cornerActions exceeds %d", itemPath, MaxCardCornerActions)
		}
		for j, ca := range it.CornerActions {
			caPath := fmt.Sprintf("%s.cornerActions[%d]", itemPath, j)
			if err := registerInteractiveID(ca.ID, caPath, st); err != nil {
				return err
			}
			if !isValidIcon(ca.Icon) {
				return fmt.Errorf("%s: invalid cornerAction icon %q", caPath, ca.Icon)
			}
			if ca.Tooltip != "" && !isValidTooltip(ca.Tooltip) {
				return fmt.Errorf("%s: invalid cornerAction tooltip", caPath)
			}
		}
	}
	if g.AddCard != nil {
		addPath := path + ".cardGrid.addCard"
		if err := registerInteractiveID(g.AddCard.ID, addPath, st); err != nil {
			return err
		}
		if !isValidLabel(g.AddCard.Label) {
			return fmt.Errorf("%s: invalid addCard label", addPath)
		}
		if g.AddCard.Icon != "" && !isValidIcon(g.AddCard.Icon) {
			return fmt.Errorf("%s: invalid addCard icon %q", addPath, g.AddCard.Icon)
		}
	}
	return nil
}

func validateSwatchPreview(pv *SwatchPreview, path string) error {
	if !isValidHexColor(pv.Bg) || !isValidHexColor(pv.Sidebar) || !isValidHexColor(pv.Accent) {
		return fmt.Errorf("%s: bg, sidebar, and accent must be valid hex colors", path)
	}
	if pv.InkMuted != "" && !isValidHexColor(pv.InkMuted) {
		return fmt.Errorf("%s: invalid inkMuted hex color", path)
	}
	if pv.InkFaint != "" && !isValidHexColor(pv.InkFaint) {
		return fmt.Errorf("%s: invalid inkFaint hex color", path)
	}
	if (pv.BackdropFrom == "") != (pv.BackdropTo == "") {
		return fmt.Errorf("%s: backdropFrom and backdropTo must be set together", path)
	}
	if pv.BackdropFrom != "" && (!isValidHexColor(pv.BackdropFrom) || !isValidHexColor(pv.BackdropTo)) {
		return fmt.Errorf("%s: invalid backdrop gradient hex colors", path)
	}
	return nil
}

func validateImageNode(n Node, path string) error {
	if n.Image == nil {
		return fmt.Errorf("%s: image node requires image spec", path)
	}
	im := n.Image
	if !isValidOpaqueImageRef(im.ImageRef) {
		return fmt.Errorf("%s: invalid imageRef %q", path, im.ImageRef)
	}
	if im.Width != 0 && (im.Width < 16 || im.Width > 1024) {
		return fmt.Errorf("%s: image width %d out of range [16..1024]", path, im.Width)
	}
	if im.Height != 0 && (im.Height < 16 || im.Height > 1024) {
		return fmt.Errorf("%s: image height %d out of range [16..1024]", path, im.Height)
	}
	if im.Fit != "" && im.Fit != "cover" && im.Fit != "contain" {
		return fmt.Errorf("%s: unsupported image fit %q", path, im.Fit)
	}
	if im.FallbackIcon != "" && !isValidIcon(im.FallbackIcon) {
		return fmt.Errorf("%s: invalid image fallbackIcon %q", path, im.FallbackIcon)
	}
	return nil
}

func validateFileDropNode(n Node, path string, st *docValidateState) error {
	if n.FileDrop == nil {
		return fmt.Errorf("%s: file_drop node requires fileDrop spec", path)
	}
	fd := n.FileDrop
	if !isValidID(fd.ID) {
		return fmt.Errorf("%s: invalid fileDrop id %q", path, fd.ID)
	}
	if fd.Accept != "image" {
		return fmt.Errorf("%s: unsupported fileDrop accept %q (only \"image\" is allowed)", path, fd.Accept)
	}
	if !isValidLabel(fd.UploadLabel) {
		return fmt.Errorf("%s: invalid fileDrop uploadLabel", path)
	}
	if fd.DropHint != "" && !isValidTooltip(fd.DropHint) {
		return fmt.Errorf("%s: invalid fileDrop dropHint", path)
	}
	if err := registerInteractiveID(fd.ActionID, path+".fileDrop.actionId", st); err != nil {
		return err
	}
	if fd.ID != fd.ActionID {
		if err := registerInteractiveID(fd.ID, path+".fileDrop.id", st); err != nil {
			return err
		}
	}
	return nil
}
