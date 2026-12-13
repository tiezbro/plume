// offer_approval.go 将 initiation="offer" 接入宿主统一审批队列（AgentRuntime.Approvals + RequestCardContributor），
// 复用侧栏等待黄点、运行行等待文案、桌面通知、+N 排队计数与工具审批互斥防叠层。
package spawnsession

import (
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/spawnsession"
)

// OnOfferPending 将挂起的另开会话询问推入宿主统一审批队列，并触发后台桌面通知。
func (h *hostAdapter) OnOfferPending(offer domain.PendingOffer) {
	if h == nil || h.p == nil || h.p.app == nil {
		return
	}
	p := h.p
	p.dispatchUI(func() {
		a := p.app
		if a == nil {
			return
		}
		msgs := locales.In(i18n.Locale())
		txt := stringsForMessages(msgs)
		var expiresAt time.Time
		if offer.ExpiresAt > 0 {
			expiresAt = time.UnixMilli(offer.ExpiresAt)
		}
		offerID := offer.ID
		pa := &state.PendingApproval{
			Kind: state.RequestKindOffer,
			Req: agent.ApprovalRequest{
				ID:        offerID,
				CallID:    offer.ToolCallID,
				SessionID: offer.SessionID,
				ToolName:  domain.ToolSpawnSession,
				Title:     offer.Title,
				Summary:   offer.Title,
			},
			WaitingText: txt.offerWaiting,
			ExpiresAt:   expiresAt,
			OnDismiss: func() {
				p.svc.CancelOfferByID(offerID)
			},
		}
		replaced := false
		for i, cur := range a.AgentRuntime.Approvals {
			if cur != nil && cur.Req.ID == offerID {
				a.AgentRuntime.Approvals[i] = pa
				replaced = true
				break
			}
		}
		if !replaced {
			a.AgentRuntime.Approvals = append(a.AgentRuntime.Approvals, pa)
		}
		body := strings.TrimSpace(offer.Title)
		if body == "" {
			body = txt.offerHeadline
		}
		a.NotifyApprovalDesktop(offer.SessionID, offerID, locales.NotifyDesktopApprovalTitle(), body)
		p.requestRepaint()
	})
}

// OnOfferSettled 将已作答、过期或取消的另开会话询问从宿主审批队列移除并清理草稿态。
func (h *hostAdapter) OnOfferSettled(offerID string) {
	if h == nil || h.p == nil || h.p.app == nil || strings.TrimSpace(offerID) == "" {
		return
	}
	p := h.p
	oid := strings.TrimSpace(offerID)
	p.dispatchUI(func() {
		a := p.app
		if a == nil {
			return
		}
		p.removeOfferApprovalLocked(a, oid)
		delete(p.offerOpts, oid)
		if p.collapsedOfferID == oid {
			p.collapsedOfferID = ""
		}
		p.requestRepaint()
	})
}

func (p *Plugin) removeOfferApprovalLocked(a *state.App, offerID string) {
	if a == nil || offerID == "" || len(a.AgentRuntime.Approvals) == 0 {
		return
	}
	kept := a.AgentRuntime.Approvals[:0]
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Req.ID == offerID {
			a.ClearCollapsedApprovalID(offerID)
			continue
		}
		kept = append(kept, pa)
	}
	a.AgentRuntime.Approvals = kept
}

func (p *Plugin) hasOfferInApprovals(offerID string) bool {
	if p == nil || p.app == nil || strings.TrimSpace(offerID) == "" {
		return false
	}
	for _, pa := range p.app.AgentRuntime.Approvals {
		if pa != nil && pa.Req.ID == offerID {
			return true
		}
	}
	return false
}

// --- RequestCardContributor & RequestCardCleanupContributor ---

// MatchRequestCard 接管宿主审批队列中 Kind == "session_offer" 的另开会话询问卡。
func (p *Plugin) MatchRequestCard(req stateplugins.RequestCardReq) bool {
	return p != nil && p.enabled.Load() && req.Kind == string(state.RequestKindOffer)
}

// BuildRequestCard 在宿主统一审批队列位置渲染磨砂 OfferCard，携带 +N 排队计数与倒计时。
func (p *Plugin) BuildRequestCard(req stateplugins.RequestCardReq) bool {
	if !p.enabled.Load() {
		return false
	}
	offer, ok := p.svc.PendingOfferByID(req.RequestID)
	if !ok {
		offer, ok = p.svc.PendingOfferFor(req.SessionID)
	}
	if !ok {
		return false
	}
	readExtra := req.ExtraCount
	if readExtra == nil {
		readExtra = func() int { return 0 }
	}
	p.buildOfferCard(locales.Messages{}, req.PaneID, offer, readExtra, req.HostManagedMotion)
	return true
}

// CleanupRequestCard 在宿主取消或关闭审批项时同步回收 OfferCard 草稿态并取消等待中的 Offer。
func (p *Plugin) CleanupRequestCard(requestID string) {
	if p == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	oid := strings.TrimSpace(requestID)
	delete(p.offerOpts, oid)
	if p.collapsedOfferID == oid {
		p.collapsedOfferID = ""
	}
	p.svc.CancelOfferByID(oid)
}
