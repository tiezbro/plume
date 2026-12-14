// commands_sync.go 实现 plume.sessions 的 Cmd+K 状态检查命令、LetterLedger 实时回执变更推送、
// 回合结束自动已回复结算、限流对计数查询与关联名册完整翻页汇聚。
package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	linkedRosterPageLimit = 200
	linkedRosterMaxPages  = 50
	peerActionMarkReplied = "mark_replied"
	peerActionStats       = "stats"
)

type receiptChangedArgs struct {
	LetterID      string `json:"letterId,omitempty"`
	FromSession   string `json:"fromSession,omitempty"`
	ToSession     string `json:"toSession,omitempty"`
	ToLabel       string `json:"toLabel,omitempty"`
	ToName        string `json:"toName,omitempty"`
	Preview       string `json:"preview,omitempty"`
	Fate          string `json:"fate,omitempty"`
	Reason        string `json:"reason,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

func (s *sessionsService) handleCommandList(ctx context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	return buildCommandDecls(s.currentLocale(host)), nil
}

func (s *sessionsService) handleInspectStatusCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.currentHost(host)
	locale := s.currentLocale(targetHost)
	english := strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en")

	qCtx, cancel := detachedGlobalQueryContext(ctx, settingsQueryTimeout)
	defer cancel()

	var stats ReceiptStats
	if targetHost != nil {
		if res, err := targetHost.PeerSessions().Receipts(qCtx, pluginapi.PeerReceiptsRequest{Limit: FatesKept}); err == nil {
			stats = computeReceiptStats(res.Receipts)
		}
		stats.ActivePairs, stats.MaxPairs = fetchPeerPairStats(qCtx, targetHost)
	}
	if stats.MaxPairs <= 0 {
		stats.MaxPairs = PeerPairLRULimit
	}

	visibleTotal := 0
	linkedTotal := 0
	if targetHost != nil && strings.TrimSpace(req.SessionID) != "" {
		if listResp, err := targetHost.PeerSessions().List(ctx, pluginapi.PeerListRequest{Limit: linkedRosterPageLimit}); err == nil {
			visibleTotal = max(listResp.Total, len(listResp.Items))
		}
		if linkedResp, err := fetchAllLinkedPeers(ctx, targetHost); err == nil {
			linkedTotal = len(linkedResp.Items)
		}
	}

	var output string
	if english {
		output = fmt.Sprintf(
			"Session Messaging: %d visible peers (%d linked) · receipts %d/%d (queued %d, held %d, delivered %d, replied %d, failed %d) · rate-limit pairs %d/%d",
			visibleTotal, linkedTotal, stats.Total, FatesKept,
			stats.Queued, stats.Held, stats.Delivered, stats.Replied, stats.Undelivered,
			stats.ActivePairs, stats.MaxPairs,
		)
	} else {
		output = fmt.Sprintf(
			"会话互通：可见同伴 %d 个（同组关联 %d 个）· 回执 %d/%d（排队 %d / 暂存 %d / 送达 %d / 已回复 %d / 未送达 %d）· 限流对 %d/%d",
			visibleTotal, linkedTotal, stats.Total, FatesKept,
			stats.Queued, stats.Held, stats.Delivered, stats.Replied, stats.Undelivered,
			stats.ActivePairs, stats.MaxPairs,
		)
	}
	raw, _ := json.Marshal(map[string]any{
		"visiblePeers": visibleTotal,
		"linkedPeers":  linkedTotal,
		"stats":        stats,
	})
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  output,
		Data:    raw,
	}, nil
}

func (s *sessionsService) handleReceiptsChangedRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args receiptChangedArgs
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid receipts.changed args")
		}
	}

	letterID := strings.TrimSpace(args.LetterID)
	if letterID != "" {
		s.recordSentLetter(sentLetterRecord{
			LetterID:    letterID,
			FromSession: strings.TrimSpace(args.FromSession),
			ToSession:   strings.TrimSpace(args.ToSession),
			ToLabel:     strings.TrimSpace(args.ToLabel),
			ToName:      strings.TrimSpace(args.ToName),
			Preview:     strings.TrimSpace(args.Preview),
			Fate:        strings.TrimSpace(args.Fate),
			Reason:      strings.TrimSpace(args.Reason),
		})
		s.refreshCardsForLetter(ctx, host, letterID, args)
	} else {
		s.refreshAllMountedCards(ctx, host)
	}

	s.mu.Lock()
	active := s.settingsActive
	s.mu.Unlock()
	if active && host != nil {
		// 账本实时推送后的统计文档更新属尽力而为，不阻断 RPC 确认。
		_ = s.refreshAndPublishSettings(ctx, host)
	}

	encoded, err := json.Marshal(map[string]any{"ok": true, "letterId": letterID})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode receipts.changed response failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *sessionsService) refreshCardsForLetter(ctx context.Context, host *pluginsdk.Host, letterID string, delta receiptChangedArgs) {
	if host == nil || letterID == "" {
		return
	}
	s.mu.Lock()
	targets := make([]mountedCardState, 0)
	for _, card := range s.mountedCards {
		if strings.TrimSpace(card.Ctx.LetterID) == letterID {
			if delta.FromSession != "" {
				card.Ctx.FromSession = firstNonEmpty(delta.FromSession, card.Ctx.FromSession)
			}
			if delta.ToSession != "" {
				card.Ctx.ToSession = firstNonEmpty(delta.ToSession, card.Ctx.ToSession)
			}
			if delta.ToLabel != "" {
				card.Ctx.ToLabel = firstNonEmpty(delta.ToLabel, card.Ctx.ToLabel)
			}
			if delta.ToName != "" {
				card.Ctx.ToName = firstNonEmpty(delta.ToName, card.Ctx.ToName)
			}
			if delta.Preview != "" {
				card.Ctx.Preview = firstNonEmpty(delta.Preview, card.Ctx.Preview)
			}
			if fate := strings.TrimSpace(delta.Fate); fate != "" {
				card.Ctx.Fate = fate
			}
			if delta.Reason != "" {
				card.Ctx.Reason = strings.TrimSpace(delta.Reason)
			}
			s.mountedCards[card.SurfaceID] = card
			targets = append(targets, card)
		}
	}
	s.mu.Unlock()

	slices.SortFunc(targets, func(a, b mountedCardState) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})
	for _, card := range targets {
		_ = s.refreshAndPublishCard(ctx, host, card)
	}
}

func (s *sessionsService) markRepliedOnTurnFinished(ctx context.Context, host *pluginsdk.Host, ev pluginapi.HookEvent) {
	sid := strings.TrimSpace(ev.SessionID)
	if host == nil || sid == "" {
		return
	}
	var payload struct {
		Outcome  string            `json:"outcome,omitempty"`
		TurnID   string            `json:"turnId,omitempty"`
		PeerTo   string            `json:"peerTo,omitempty"`
		ReportTo string            `json:"reportTo,omitempty"`
		LetterID string            `json:"letterId,omitempty"`
		Metadata map[string]string `json:"metadata,omitempty"`
	}
	if raw := bytes.TrimSpace(ev.Payload); len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &payload)
	}
	outcome := strings.ToLower(strings.TrimSpace(firstNonEmpty(string(ev.Outcome), payload.Outcome)))
	if outcome != "" && outcome != "completed" && outcome != "done" {
		return
	}
	reqBody := map[string]any{
		"sessionId": sid,
		"outcome":   outcome,
		"replyRef":  firstNonEmpty(ev.TurnID, payload.TurnID),
		"peerTo":    firstNonEmpty(payload.PeerTo, payload.Metadata["peerTo"]),
		"reportTo":  firstNonEmpty(payload.ReportTo, payload.Metadata["reportTo"]),
		"letterId":  firstNonEmpty(payload.LetterID, payload.Metadata["letterId"]),
	}
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return
	}
	// 回合收尾自动结清来信已回复属尽力而为，若宿主不支持 mark_replied 动作则静默跳过。
	_, _ = host.Capability(ctx, pluginapi.CapSessionPeer, peerActionMarkReplied, "", sid, rawReq)
}

func fetchPeerPairStats(ctx context.Context, host *pluginsdk.Host) (activePairs, maxPairs int) {
	maxPairs = PeerPairLRULimit
	if host == nil {
		return 0, maxPairs
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionPeer, peerActionStats, "", "", json.RawMessage(`{}`))
	if err != nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return 0, maxPairs
	}
	var out struct {
		ActivePairs int `json:"activePairs"`
		MaxPairs    int `json:"maxPairs"`
	}
	if json.Unmarshal(res.Data, &out) != nil {
		return 0, maxPairs
	}
	if out.MaxPairs > 0 {
		maxPairs = out.MaxPairs
	}
	return max(0, out.ActivePairs), maxPairs
}

func fetchAllLinkedPeers(ctx context.Context, host *pluginsdk.Host) (pluginapi.PeerListResponse, error) {
	var combined pluginapi.PeerListResponse
	seen := make(map[string]struct{})
	offset := 0
	for page := 0; page < linkedRosterMaxPages; page++ {
		resp, err := host.PeerSessions().List(ctx, pluginapi.PeerListRequest{
			Linked: true,
			Offset: offset,
			Limit:  linkedRosterPageLimit,
		})
		if err != nil {
			return pluginapi.PeerListResponse{}, err
		}
		if page == 0 {
			combined.Self = resp.Self
			combined.Total = resp.Total
		} else if resp.Total > combined.Total {
			combined.Total = resp.Total
		}
		added := 0
		for _, item := range resp.Items {
			id := strings.TrimSpace(item.ID)
			if id != "" {
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
			}
			combined.Items = append(combined.Items, item)
			added++
		}
		if !resp.HasMore || len(resp.Items) == 0 || added == 0 {
			break
		}
		offset += len(resp.Items)
	}
	combined.Total = max(combined.Total, len(combined.Items))
	return combined, nil
}
