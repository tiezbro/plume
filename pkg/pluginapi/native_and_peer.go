// native_and_peer.go 定义可挂载视图槽位呈现形态校验与同伴会话互通能力（sessions.peer）强类型契约。
package pluginapi

import "fmt"

// UISlotPresentation 表示可挂载视图槽位显式声明的宿主呈现形态（当前仅允许隔离 HTML）。
type UISlotPresentation string

// PresentationHTML 定义视图槽位允许显式声明的隔离 HTML 呈现方式。
const (
	PresentationHTML UISlotPresentation = "html"
)

// ValidUISlotPresentation 报告 p 是否为合法的视图槽位显式呈现形态枚举值。
func ValidUISlotPresentation(p UISlotPresentation) bool {
	return p == PresentationHTML
}

// IsMountableViewSlot 报告 k 是否属于第一层可挂载视图槽位（外置插件须提供隔离 HTML 入口，内置可信插件由宿主静态绑定承载）。
func IsMountableViewSlot(k UISlotKind) bool {
	switch k {
	case UISlotPage, UISlotPanel, UISlotSettings, UISlotToolCard, UISlotRequestCard,
		UISlotCodeBlock, UISlotDocumentViewer, UISlotAgentDelivery, UISlotConversationCard:
		return true
	default:
		return false
	}
}

// validateUISlotPresentation 校验单个 UISlotDecl 的 presentation 与 entry/kind 组合约束。
func validateUISlotPresentation(s UISlotDecl) error {
	if s.Presentation != "" && !ValidUISlotPresentation(s.Presentation) {
		return fmt.Errorf("uiSlot %q has invalid presentation %q", s.ID, s.Presentation)
	}
	if s.Presentation == PresentationHTML {
		if !IsMountableViewSlot(s.Kind) {
			return fmt.Errorf("uiSlot %q (%s) does not support html presentation", s.ID, s.Kind)
		}
		if s.Entry == "" {
			return fmt.Errorf("uiSlot %q (html) requires html entry", s.ID)
		}
	}
	switch s.Kind {
	case UISlotStartPaneItem, UISlotSidebarFooter, UISlotModal:
		if s.Entry != "" {
			return fmt.Errorf("uiSlot %q (%s) must not declare html entry", s.ID, s.Kind)
		}
	}
	return nil
}

// validateExternalUISlots 拒绝外置插件声明无 HTML 入口的第一层可挂载视图槽位。
func validateExternalUISlots(slots []UISlotDecl) error {
	for _, s := range slots {
		if IsMountableViewSlot(s.Kind) && s.Entry == "" {
			return fmt.Errorf("external uiSlot %q (%s) requires html entry", s.ID, s.Kind)
		}
	}
	return nil
}

// CapSessionPeer 授权插件遵循统一谱系可见性规则列举、只读、发信及查询同伴会话回执（sessions.peer）。
const CapSessionPeer Capability = "sessions.peer"

// PeerSelfContext 描述发起同伴会话操作的当前调用会话身份与派生来源上下文。
type PeerSelfContext struct {
	SessionID      string `json:"sessionId"`
	Address        string `json:"address,omitempty"`
	Name           string `json:"name,omitempty"`
	Title          string `json:"title,omitempty"`
	OriginID       string `json:"originId,omitempty"`
	OriginAddress  string `json:"originAddress,omitempty"`
	OriginTitle    string `json:"originTitle,omitempty"`
	ReportBack     bool   `json:"reportBack,omitempty"`
	CallIn         string `json:"callIn,omitempty"`
	WorktreeBranch string `json:"worktreeBranch,omitempty"`
}

// PeerSessionInfo 描述对当前会话可见的单条同伴会话状态与运行摘要。
type PeerSessionInfo struct {
	ID            string `json:"id"`
	Address       string `json:"address"`
	Name          string `json:"name,omitempty"`
	Title         string `json:"title,omitempty"`
	Linked        bool   `json:"linked,omitempty"`
	Status        string `json:"status"`
	StatusLabel   string `json:"statusLabel,omitempty"`
	WaitingReason string `json:"waitingReason,omitempty"`
	CurrentTodo   string `json:"currentTodo,omitempty"`
	ProjectID     string `json:"projectId,omitempty"`
	CWD           string `json:"cwd,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

// PeerListRequest 描述分页检索可见同伴会话列表的请求载荷（sessions.peer/list）。
type PeerListRequest struct {
	Linked bool   `json:"linked,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Query  string `json:"query,omitempty"`
}

// PeerListResponse 描述可见同伴会话分页检索的响应载荷（sessions.peer/list）。
type PeerListResponse struct {
	Self    PeerSelfContext   `json:"self"`
	Items   []PeerSessionInfo `json:"items"`
	Total   int               `json:"total"`
	Offset  int               `json:"offset"`
	Limit   int               `json:"limit"`
	HasMore bool              `json:"hasMore"`
}

// PeerReadRequest 描述无打扰分页只读目标同伴会话消息历史的请求载荷（sessions.peer/read）。
type PeerReadRequest struct {
	To       string `json:"to"`
	Start    string `json:"start,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	MaxChars int    `json:"maxChars,omitempty"`
	Query    string `json:"query,omitempty"`
}

// PeerReadMessage 描述分页只读结果中的单条消息记录。
type PeerReadMessage struct {
	Seq           int    `json:"seq"`
	Role          string `json:"role"`
	Text          string `json:"text"`
	CreatedAtUnix int64  `json:"createdAtUnix,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
}

// PeerReadResponse 描述目标同伴会话分页只读的元信息、消息条目与格式化文本（sessions.peer/read）。
type PeerReadResponse struct {
	SessionID     string            `json:"sessionId"`
	Address       string            `json:"address,omitempty"`
	Label         string            `json:"label,omitempty"`
	Title         string            `json:"title,omitempty"`
	Start         string            `json:"start"`
	Offset        int               `json:"offset"`
	Returned      int               `json:"returned"`
	TotalMatched  int               `json:"totalMatched"`
	TotalMessages int               `json:"totalMessages"`
	HasMore       bool              `json:"hasMore"`
	NextOffset    int               `json:"nextOffset,omitempty"`
	Messages      []PeerReadMessage `json:"messages"`
	Formatted     string            `json:"formatted,omitempty"`
}

// PeerSendRequest 描述向可见同伴会话投递单向来信的请求载荷（sessions.peer/send）。
type PeerSendRequest struct {
	To      string `json:"to"`
	Message string `json:"message"`
}

// PeerSendResponse 描述单向跨会话来信被宿主受理后的投递回执（sessions.peer/send）。
type PeerSendResponse struct {
	LetterID    string `json:"letterId"`
	FromSession string `json:"fromSession"`
	ToSession   string `json:"toSession"`
	ToAddress   string `json:"toAddress,omitempty"`
	ToLabel     string `json:"toLabel,omitempty"`
	ToName      string `json:"toName,omitempty"`
	Preview     string `json:"preview,omitempty"`
	Fate        string `json:"fate"`
	Reason      string `json:"reason,omitempty"`
	SentAtUnix  int64  `json:"sentAtUnix,omitempty"`
}

// PeerReceiptsRequest 描述按会话或来信 ID 批量查询跨会话投递回执的请求载荷（sessions.peer/receipts）。
type PeerReceiptsRequest struct {
	SessionID string   `json:"sessionId,omitempty"`
	LetterIDs []string `json:"letterIds,omitempty"`
	Limit     int      `json:"limit,omitempty"`
}

// PeerReceipt 描述单条跨会话来信的最新投递命运与状态快照。
type PeerReceipt struct {
	LetterID      string `json:"letterId"`
	FromSession   string `json:"fromSession"`
	ToSession     string `json:"toSession"`
	ToLabel       string `json:"toLabel,omitempty"`
	ToName        string `json:"toName,omitempty"`
	Preview       string `json:"preview,omitempty"`
	Fate          string `json:"fate"`
	Reason        string `json:"reason,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

// PeerReceiptsResponse 描述跨会话来信投递回执列表响应（sessions.peer/receipts）。
type PeerReceiptsResponse struct {
	Receipts []PeerReceipt `json:"receipts"`
}
