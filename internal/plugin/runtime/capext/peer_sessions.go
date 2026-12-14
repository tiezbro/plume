// peer_sessions.go 实现同伴会话互通能力（sessions.peer）的 list/read/send/receipts 四个动作网关入口，
// 编排统一谱系可见性校验、分页按需实时状态查询、汇报防双份守卫、投递后扣费限流与来信账本回执查询。
package capext

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

const (
	peerDefaultListLimit  = 50
	peerMaxListLimit      = 200
	peerDefaultReadChars  = 12000
	peerMaxReadChars      = 100000
	peerPreviewMaxRunes   = 120
	peerToolInputMaxRunes = 300
)

var (
	errPeerEmptyTarget     = errors.New("sessions.peer: target session cannot be empty")
	errPeerTargetNotFound  = errors.New("sessions.peer: target session not found or not visible")
	errPeerAmbiguousTarget = errors.New("sessions.peer: target session reference is ambiguous")
)

type peerSessionHandler struct {
	deps Deps
}

func registerPeerSessionHandlers(r *capimpl.Router, deps Deps) {
	if r == nil {
		return
	}
	h := &peerSessionHandler{deps: deps}
	registerAudited(r, deps, pluginapi.CapSessionPeer, h.handlePeer)
}

func (h *peerSessionHandler) handlePeer(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "list":
		return h.peerList(ctx, req)
	case "read":
		return h.peerRead(ctx, req)
	case "send":
		return h.peerSend(ctx, req)
	case "receipts":
		return h.peerReceipts(ctx, req)
	case PeerActionMarkReplied:
		return h.peerMarkReplied(ctx, req)
	case PeerActionStats:
		return h.peerStats(ctx, req)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown sessions.peer action %q", req.Action))
	}
}

func (h *peerSessionHandler) requireStore() (*session.Store, error) {
	if h.deps.Store == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "session store is not configured")
	}
	return h.deps.Store, nil
}

func (h *peerSessionHandler) now() time.Time {
	if h.deps.PeerClock != nil {
		return h.deps.PeerClock()
	}
	return time.Now()
}

func (h *peerSessionHandler) commonDirFn() func(ctx context.Context, cwd string) (string, error) {
	if h.deps.CommonDirFn != nil {
		return h.deps.CommonDirFn
	}
	return gitutil.CommonDir
}

func (h *peerSessionHandler) resolveCaller(ctx context.Context, store *session.Store, rawSessionID string) (session.Summary, []session.Summary, error) {
	sid := strings.TrimSpace(rawSessionID)
	if !IsSafeID(sid) {
		return session.Summary{}, nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "sessions.peer requires an active top-level caller session")
	}
	all, err := store.List(ctx)
	if err != nil {
		return session.Summary{}, nil, MapErr(ctx, err)
	}
	for _, s := range all {
		if s.ID == sid {
			if !peerIsTopLevelVisible(s) {
				return session.Summary{}, nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "sessions.peer is restricted to active unarchived top-level sessions")
			}
			return s, all, nil
		}
	}
	return session.Summary{}, nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "caller session is not visible or does not exist")
}

func (h *peerSessionHandler) peerList(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in pluginapi.PeerListRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	limit, offset, err := clampPage(in.Limit, in.Offset, peerDefaultListLimit, peerMaxListLimit)
	if err != nil {
		return nil, err
	}
	self, all, err := h.resolveCaller(ctx, store, req.SessionID)
	if err != nil {
		return nil, err
	}

	linkedGroup := peerLinkedGroup(self, all)
	linkedSet := make(map[string]bool, len(linkedGroup))
	for _, s := range linkedGroup {
		if s.ID != self.ID {
			linkedSet[s.ID] = true
		}
	}

	var peers []session.Summary
	if in.Linked {
		peers = make([]session.Summary, 0, max(0, len(linkedGroup)-1))
		for _, s := range linkedGroup {
			if s.ID != self.ID {
				peers = append(peers, s)
			}
		}
	} else {
		peers = peerVisiblePeers(ctx, self, all, linkedSet, h.commonDirFn())
	}

	terms := peerSplitQueryTerms(strings.TrimSpace(in.Query))
	filtered := peers
	if len(terms) > 0 {
		filtered = make([]session.Summary, 0, len(peers))
		for _, p := range peers {
			if peerMatchesFilter(p, terms) {
				filtered = append(filtered, p)
			}
		}
	}

	total := len(filtered)
	page := slicePage(filtered, offset, limit)

	// 因为上千条同伴会话全量查询实时状态与记录会破坏亚毫秒级分页目标，
	// 所以仅对当前调用会话自身及当前页内的会话批量查询实时状态与按需提取当前 todo。
	var liveMap map[string]PeerLiveInfo
	if h.deps.PeerOps != nil {
		ids := make([]string, 0, len(page)+1)
		ids = append(ids, self.ID)
		for _, p := range page {
			ids = append(ids, p.ID)
		}
		liveMap = h.deps.PeerOps.LiveStatuses(ctx, ids)
	}

	selfCtx := buildPeerSelfContext(self, all, liveMap[self.ID])
	items := make([]pluginapi.PeerSessionInfo, 0, len(page))
	for _, p := range page {
		live := liveMap[p.ID]
		todo := strings.TrimSpace(live.CurrentTodo)
		if todo == "" && p.MessageCount > 0 {
			if recs, rErr := store.Records(ctx, p.ID); rErr == nil && len(recs) > 0 {
				todo = peerCurrentTodoFromRecords(recs)
			}
		}
		status, label := peerStatusAndLabel(live)
		items = append(items, pluginapi.PeerSessionInfo{
			ID:            p.ID,
			Address:       peerSessionAddress(p),
			Name:          peerSpawnName(p),
			Title:         strings.TrimSpace(p.Title),
			Linked:        linkedSet[p.ID],
			Status:        status,
			StatusLabel:   label,
			WaitingReason: strings.TrimSpace(live.WaitingReason),
			CurrentTodo:   todo,
			ProjectID:     strings.TrimSpace(p.ProjectID),
			CWD:           strings.TrimSpace(p.CWD),
			UpdatedAtUnix: p.UpdatedAt / 1000,
		})
	}

	return MarshalJSON(pluginapi.PeerListResponse{
		Self:    selfCtx,
		Items:   items,
		Total:   total,
		Offset:  offset,
		Limit:   limit,
		HasMore: offset+len(items) < total,
	})
}

func (h *peerSessionHandler) peerRead(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in pluginapi.PeerReadRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.To) == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.peer read requires non-empty to")
	}
	if in.Offset < 0 || in.Limit < 0 || in.MaxChars < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "offset, limit and maxChars must be non-negative")
	}
	self, all, err := h.resolveCaller(ctx, store, req.SessionID)
	if err != nil {
		return nil, err
	}
	target, err := h.resolveVisibleTarget(ctx, self, all, in.To)
	if err != nil {
		return nil, err
	}
	recs, err := store.Records(ctx, target.ID)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	return MarshalJSON(peerReadSessionRecords(target, recs, in))
}

func (h *peerSessionHandler) peerSend(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	store, err := h.requireStore()
	if err != nil {
		return nil, err
	}
	var in pluginapi.PeerSendRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	to := strings.TrimSpace(in.To)
	msg := strings.TrimSpace(in.Message)
	if to == "" || msg == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.peer send requires non-empty to and message")
	}
	self, all, err := h.resolveCaller(ctx, store, req.SessionID)
	if err != nil {
		return nil, err
	}
	target, err := h.resolveVisibleTarget(ctx, self, all, to)
	if err != nil {
		return nil, err
	}

	// 汇报防双份守卫：reportBack && callIn=="" 且本轮由 origin 的来信唤醒时，阻断重复回寄来处。
	if h.deps.CauseTracker != nil {
		if cause, ok := h.deps.CauseTracker.Current(self.ID); ok && peerShouldBlockReportBackReply(self, target.ID, cause) {
			return nil, pluginapi.NewError(
				pluginapi.CodePermissionDenied,
				fmt.Sprintf("blocked duplicate reply to origin session %s: reportBack is enabled for this peer-woken turn", peerSessionAddress(target)),
			)
		}
	}

	// 发送前先只读校验长度、30s 去重与令牌桶，绝不在投递确认前扣费。
	if h.deps.PeerPacer != nil {
		if err := h.deps.PeerPacer.Check(self.ID, target.ID, in.Message); err != nil {
			return nil, mapPeerPacerErr(err)
		}
	}

	fromLabel := peerSessionLabel(self)
	if strings.TrimSpace(req.Caller.PluginID) == "plume.side-chat" {
		fromLabel += "（侧边聊天）"
	}
	letter := delivery.PeerLetter{
		ID:            newPeerLetterID(),
		FromSessionID: self.ID,
		FromLabel:     fromLabel,
		ToSessionID:   target.ID,
		Text:          in.Message,
		CWD:           self.CWD,
		SentAt:        h.now(),
	}
	receipt, err := h.deliverPeerLetter(ctx, letter)
	if err != nil {
		return nil, MapErr(ctx, err)
	}

	// 仅在投递确认成功后扣除令牌、写入去重窗口并自动结清对方此前来信为已回复。
	if h.deps.PeerPacer != nil {
		h.deps.PeerPacer.Commit(self.ID, target.ID, in.Message)
	}
	if h.deps.LetterLedger != nil {
		peerMarkLettersReplied(h.deps.LetterLedger, self.ID, target.ID, letter.ID)
	}
	if h.deps.PeerOps != nil {
		h.deps.PeerOps.OnLetterSent(letter, receipt)
	}

	sentAt := receipt.Letter.SentAt
	if sentAt.IsZero() {
		sentAt = letter.SentAt
	}
	return MarshalJSON(pluginapi.PeerSendResponse{
		LetterID:    letter.ID,
		FromSession: self.ID,
		ToSession:   target.ID,
		ToAddress:   peerSessionAddress(target),
		ToLabel:     peerSessionLabel(target),
		ToName:      peerSpawnName(target),
		Preview:     truncatePeerRunes(firstPeerLine(msg), peerPreviewMaxRunes),
		Fate:        string(receipt.Fate),
		Reason:      strings.TrimSpace(receipt.Reason),
		SentAtUnix:  sentAt.Unix(),
	})
}

func (h *peerSessionHandler) peerReceipts(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in pluginapi.PeerReceiptsRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	if in.Limit < 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "limit must be non-negative")
	}
	limit := in.Limit
	if limit == 0 || limit > delivery.FatesKept {
		limit = delivery.FatesKept
	}

	reqSID := strings.TrimSpace(req.SessionID)
	reqCallID := strings.TrimSpace(req.CallID)
	inSID := strings.TrimSpace(in.SessionID)
	if inSID != "" && !IsSafeID(inSID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId")
	}

	var (
		rawRecs    []delivery.LetterReceipt
		labelCache = map[string]session.Summary{}
	)
	if reqSID != "" || reqCallID != "" {
		// 会话作用域调用必须先核验调用方未归档顶层资格，并按谱系可见集合严格拦截越权查询。
		store, err := h.requireStore()
		if err != nil {
			return nil, err
		}
		self, all, err := h.resolveCaller(ctx, store, reqSID)
		if err != nil {
			return nil, err
		}
		for _, s := range all {
			labelCache[s.ID] = s
		}
		visible := h.peerVisibleIDSet(ctx, self, all)
		if inSID != "" && !visible[inSID] {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "target session receipts are not visible to caller")
		}
		if h.deps.LetterLedger != nil {
			if len(in.LetterIDs) > 0 {
				var checkErr error
				rawRecs, checkErr = h.collectReceiptsByIDs(in.LetterIDs, limit, visible)
				if checkErr != nil {
					return nil, checkErr
				}
			} else {
				targetSID := cmp.Or(inSID, self.ID)
				rawRecs = clampLatestReceipts(h.deps.LetterLedger.ListForSession(targetSID), limit)
			}
		}
	} else if h.deps.LetterLedger != nil {
		// 插件级无会话作用域查询（如设置页统计）：允许按 ID、指定会话或汇总全仓活跃回执。
		switch {
		case len(in.LetterIDs) > 0:
			rawRecs, _ = h.collectReceiptsByIDs(in.LetterIDs, limit, nil)
		case inSID != "":
			rawRecs = clampLatestReceipts(h.deps.LetterLedger.ListForSession(inSID), limit)
		default:
			var listErr error
			rawRecs, listErr = h.collectAllGlobalReceipts(ctx, limit, labelCache)
			if listErr != nil {
				return nil, listErr
			}
		}
	}

	lookupTarget := func(targetID string) (label, name string) {
		if targetID == "" || h.deps.Store == nil {
			return targetID, ""
		}
		sum, ok := labelCache[targetID]
		if !ok {
			if fetched, err := h.deps.Store.Get(ctx, targetID); err == nil {
				sum = fetched
			}
			labelCache[targetID] = sum
		}
		if sum.ID != "" {
			return peerSessionLabel(sum), peerSpawnName(sum)
		}
		return targetID, ""
	}

	out := make([]pluginapi.PeerReceipt, 0, len(rawRecs))
	for _, rec := range rawRecs {
		toLabel, toName := lookupTarget(strings.TrimSpace(rec.Letter.ToSessionID))
		out = append(out, pluginapi.PeerReceipt{
			LetterID:      rec.Letter.ID,
			FromSession:   rec.Letter.FromSessionID,
			ToSession:     rec.Letter.ToSessionID,
			ToLabel:       toLabel,
			ToName:        toName,
			Preview:       truncatePeerRunes(firstPeerLine(rec.Letter.Text), peerPreviewMaxRunes),
			Fate:          string(rec.Fate),
			Reason:        strings.TrimSpace(rec.Reason),
			UpdatedAtUnix: rec.UpdatedAt.Unix(),
		})
	}
	return MarshalJSON(pluginapi.PeerReceiptsResponse{Receipts: out})
}

func (h *peerSessionHandler) peerVisibleIDSet(ctx context.Context, self session.Summary, all []session.Summary) map[string]bool {
	linked := peerLinkedGroup(self, all)
	linkedSet := make(map[string]bool, len(linked))
	for _, s := range linked {
		if s.ID != self.ID {
			linkedSet[s.ID] = true
		}
	}
	peers := peerVisiblePeers(ctx, self, all, linkedSet, h.commonDirFn())
	visible := make(map[string]bool, len(peers)+1)
	visible[self.ID] = true
	for _, p := range peers {
		visible[p.ID] = true
	}
	return visible
}

func (h *peerSessionHandler) collectReceiptsByIDs(letterIDs []string, limit int, visible map[string]bool) ([]delivery.LetterReceipt, error) {
	seen := make(map[string]struct{}, len(letterIDs))
	var out []delivery.LetterReceipt
	for _, rawID := range letterIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		rec, ok := h.deps.LetterLedger.Get(id)
		if !ok {
			continue
		}
		if visible != nil {
			fromVis := visible[strings.TrimSpace(rec.Letter.FromSessionID)]
			toVis := visible[strings.TrimSpace(rec.Letter.ToSessionID)]
			if !fromVis && !toVis {
				return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "letter receipt is not visible to caller")
			}
		}
		out = append(out, rec)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (h *peerSessionHandler) collectAllGlobalReceipts(
	ctx context.Context,
	limit int,
	labelCache map[string]session.Summary,
) ([]delivery.LetterReceipt, error) {
	if h.deps.Store == nil {
		return nil, nil
	}
	allSessions, err := h.deps.Store.List(ctx)
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	seen := make(map[string]struct{})
	var out []delivery.LetterReceipt
	for _, s := range allSessions {
		labelCache[s.ID] = s
		for _, rec := range h.deps.LetterLedger.ListForSession(s.ID) {
			id := strings.TrimSpace(rec.Letter.ID)
			if id != "" {
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
			}
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b delivery.LetterReceipt) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Letter.ID, b.Letter.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func clampLatestReceipts(recs []delivery.LetterReceipt, limit int) []delivery.LetterReceipt {
	if len(recs) > limit {
		return recs[len(recs)-limit:]
	}
	return recs
}

func (h *peerSessionHandler) resolveVisibleTarget(ctx context.Context, self session.Summary, all []session.Summary, to string) (session.Summary, error) {
	linked := peerLinkedGroup(self, all)
	linkedSet := make(map[string]bool, len(linked))
	for _, s := range linked {
		if s.ID != self.ID {
			linkedSet[s.ID] = true
		}
	}
	visible := peerVisiblePeers(ctx, self, all, linkedSet, h.commonDirFn())
	target, err := peerResolveTarget(to, visible)
	if err != nil {
		if errors.Is(err, errPeerAmbiguousTarget) || errors.Is(err, errPeerEmptyTarget) {
			return session.Summary{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
		}
		// 对不存在、跨项目、已归档或非顶层目标统一返回 CodePermissionDenied，防止探测隔离边界外的会话存在性。
		return session.Summary{}, pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	}
	return target, nil
}

func (h *peerSessionHandler) deliverPeerLetter(ctx context.Context, letter delivery.PeerLetter) (delivery.LetterReceipt, error) {
	if h.deps.PeerOps != nil {
		handled, err := h.deps.PeerOps.DeliverLetter(ctx, letter)
		if err != nil {
			return delivery.LetterReceipt{}, err
		}
		if handled {
			if h.deps.LetterLedger != nil {
				if existing, ok := h.deps.LetterLedger.Get(letter.ID); ok {
					return existing, nil
				}
				return h.deps.LetterLedger.Record(letter, delivery.LetterQueued), nil
			}
			return delivery.LetterReceipt{Letter: letter, Fate: delivery.LetterQueued, UpdatedAt: h.now()}, nil
		}
	}
	if h.deps.CollabHub == nil {
		return delivery.LetterReceipt{}, pluginapi.NewError(pluginapi.CodeUnsupported, "collaboration delivery hub unavailable")
	}
	var receipt delivery.LetterReceipt
	if h.deps.LetterLedger != nil {
		receipt = h.deps.LetterLedger.Record(letter, delivery.LetterQueued)
	} else {
		receipt = delivery.LetterReceipt{Letter: letter, Fate: delivery.LetterQueued, UpdatedAt: h.now()}
	}
	h.deps.CollabHub.EnqueueLetter(letter)
	if h.deps.LetterLedger != nil {
		if latest, ok := h.deps.LetterLedger.Get(letter.ID); ok {
			receipt = latest
		}
	}
	return receipt, nil
}

func mapPeerPacerErr(err error) error {
	switch {
	case errors.Is(err, guard.ErrPeerRateLimited):
		return pluginapi.NewRetryableError(pluginapi.CodeQuotaExceeded, err.Error(), 2000)
	case errors.Is(err, guard.ErrPeerDuplicate):
		return pluginapi.NewError(pluginapi.CodeQuotaExceeded, err.Error())
	default:
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
}

func newPeerLetterID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("let-%d", time.Now().UnixNano())
	}
	return "let-" + hex.EncodeToString(b[:])
}
