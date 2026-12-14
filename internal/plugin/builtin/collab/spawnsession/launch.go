// launch.go 实现经 host.Subsessions().Launch 原子派生会话（含防重启动与失败无污染回滚）、
// 源会话元信息拉取以及挂起 offer 审批通道管理。
package spawnsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

var (
	errProposalAlreadyStarted = errors.New("proposal has already started")
	errProposalStarting       = errors.New("proposal is already starting")
	errOfferExpired           = errors.New("offer expired")
	errOfferDismissed         = errors.New("offer dismissed")
)

type launchRequestSpec struct {
	OriginSessionID string
	OriginInfo      sessionMeta
	ProposalID      string
	ToolCallID      string
	Initiation      InitiationKind
	Title           string
	Prompt          string
	Background      string
	Summary         string
	Context         ContextMode
	Name            string
	UseWorktree     bool
	Model           string
	ThinkingEffort  string
	ReportBack      bool
	AutoArchive     bool
	CallIn          string
}

type sessionMeta struct {
	ID                string
	Title             string
	CWD               string
	ProjectID         string
	Status            string
	Archived          bool
	ParentSessionID   string
	Owner             string
	Kind              string
	IsTopLevel        *bool
	ForkedFrom        string
	CreatedAt         int64
	UpdatedAt         int64
	CanAutoSpawn      *bool
	TurnCause         string
	WorktreeSupported *bool
	OriginID          string
	ReportBack        bool
	AutoArchive       bool
	CallIn            string
	SpawnName         string
}

type spawnedFromWire struct {
	SessionID   string `json:"sessionId,omitempty"`
	ToolCallID  string `json:"toolCallId,omitempty"`
	Name        string `json:"name,omitempty"`
	ReportBack  bool   `json:"reportBack,omitempty"`
	AutoArchive bool   `json:"autoArchive,omitempty"`
	CallIn      string `json:"callIn,omitempty"`
}

func (m sessionMeta) isTopLevelAllowed() bool {
	if strings.TrimSpace(m.ParentSessionID) != "" || strings.TrimSpace(m.Owner) != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(m.Kind)) {
	case "child", "subsession", "subagent", "sidechat", "standalone":
		return false
	}
	if m.IsTopLevel != nil && !*m.IsTopLevel {
		return false
	}
	return true
}

func (s *spawnService) fetchSessionMeta(ctx context.Context, host *pluginsdk.Host, sessionID string) (sessionMeta, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return sessionMeta{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	if host == nil {
		return sessionMeta{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	rawReq, err := json.Marshal(map[string]string{"sessionId": sid})
	if err != nil {
		return sessionMeta{}, err
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "get", "", sid, rawReq)
	if err != nil {
		return sessionMeta{}, err
	}
	var env struct {
		Session struct {
			ID                string           `json:"id"`
			Title             string           `json:"title,omitempty"`
			CWD               string           `json:"cwd,omitempty"`
			ProjectID         string           `json:"projectId,omitempty"`
			Status            string           `json:"status,omitempty"`
			Archived          bool             `json:"archived,omitempty"`
			ParentID          string           `json:"parentId,omitempty"`
			ParentSessionID   string           `json:"parentSessionId,omitempty"`
			Owner             string           `json:"owner,omitempty"`
			Kind              string           `json:"kind,omitempty"`
			IsTopLevel        *bool            `json:"isTopLevel,omitempty"`
			ForkedFrom        string           `json:"forkedFrom,omitempty"`
			CreatedAt         int64            `json:"createdAt,omitempty"`
			UpdatedAt         int64            `json:"updatedAt,omitempty"`
			CanAutoSpawn      *bool            `json:"canAutoSpawn,omitempty"`
			TurnCause         string           `json:"turnCause,omitempty"`
			WorktreeSupported *bool            `json:"worktreeSupported,omitempty"`
			SpawnedFromMeta   *spawnedFromWire `json:"spawnedFromMeta,omitempty"`
			SpawnedFrom       *spawnedFromWire `json:"spawnedFrom,omitempty"`
		} `json:"session"`
	}
	if err := json.Unmarshal(res.Data, &env); err != nil {
		return sessionMeta{ID: sid}, nil
	}
	got := env.Session
	meta := sessionMeta{
		ID:                firstNonEmpty(got.ID, sid),
		Title:             strings.TrimSpace(got.Title),
		CWD:               strings.TrimSpace(got.CWD),
		ProjectID:         strings.TrimSpace(got.ProjectID),
		Status:            strings.TrimSpace(got.Status),
		Archived:          got.Archived,
		ParentSessionID:   firstNonEmpty(got.ParentID, got.ParentSessionID),
		Owner:             strings.TrimSpace(got.Owner),
		Kind:              strings.TrimSpace(got.Kind),
		IsTopLevel:        got.IsTopLevel,
		ForkedFrom:        strings.TrimSpace(got.ForkedFrom),
		CreatedAt:         got.CreatedAt,
		UpdatedAt:         got.UpdatedAt,
		CanAutoSpawn:      got.CanAutoSpawn,
		TurnCause:         strings.TrimSpace(got.TurnCause),
		WorktreeSupported: got.WorktreeSupported,
	}
	if got.WorktreeSupported != nil {
		b := *got.WorktreeSupported
		s.mu.Lock()
		s.worktreeSupport[meta.ID] = &b
		s.mu.Unlock()
	}
	sf := got.SpawnedFromMeta
	if sf == nil {
		sf = got.SpawnedFrom
	}
	if sf != nil {
		meta.OriginID = strings.TrimSpace(sf.SessionID)
		meta.SpawnName = strings.TrimSpace(sf.Name)
		meta.ReportBack = sf.ReportBack
		meta.AutoArchive = sf.AutoArchive
		meta.CallIn = strings.TrimSpace(sf.CallIn)
	}
	return meta, nil
}

// checkCanAutoSpawn 严格执行 fail-closed 防提权门禁：仅明确的人类触发回合放行自动派生或发起 Offer，
// 未知来源或非人类（同伴来信/汇报/定时/派生首轮）回合一律拒绝。
func (s *spawnService) checkCanAutoSpawn(sessionID string, meta sessionMeta) bool {
	if meta.CanAutoSpawn != nil {
		return *meta.CanAutoSpawn
	}
	if meta.TurnCause != "" {
		raw, _ := json.Marshal(map[string]string{"cause": meta.TurnCause})
		return parseTurnCauseFromPayload(raw) == turnCauseHuman
	}
	s.mu.Lock()
	cause := s.turnCauses[strings.TrimSpace(sessionID)]
	s.mu.Unlock()
	return cause == turnCauseHuman
}

func (s *spawnService) launchSpawnedSession(
	ctx context.Context,
	host *pluginsdk.Host,
	spec launchRequestSpec,
) (pluginapi.SubsessionLaunchResponse, error) {
	targetHost := s.resolveHost(host)
	if targetHost == nil {
		return pluginapi.SubsessionLaunchResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	originID := strings.TrimSpace(spec.OriginSessionID)
	if originID == "" {
		return pluginapi.SubsessionLaunchResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "origin sessionId is required")
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		return pluginapi.SubsessionLaunchResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "title is required")
	}
	name := DeriveSpawnName(spec.Name, title)
	if name != "" && !IsValidSpawnName(name) {
		return pluginapi.SubsessionLaunchResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid spawn name %q", name))
	}

	guardKey := firstNonEmpty(spec.ProposalID, spec.ToolCallID)
	if guardKey != "" {
		s.mu.Lock()
		if existing := firstNonEmpty(s.startedByProposal[spec.ProposalID], s.startedByProposal[spec.ToolCallID]); existing != "" {
			s.mu.Unlock()
			return pluginapi.SubsessionLaunchResponse{SessionID: existing}, errProposalAlreadyStarted
		}
		if s.startingProposals[guardKey] {
			s.mu.Unlock()
			return pluginapi.SubsessionLaunchResponse{}, errProposalStarting
		}
		s.startingProposals[guardKey] = true
		s.mu.Unlock()

		defer func() {
			s.mu.Lock()
			delete(s.startingProposals, guardKey)
			s.mu.Unlock()
		}()
	}

	originMeta := spec.OriginInfo
	if originMeta.ID == "" {
		if fetched, err := s.fetchSessionMeta(ctx, targetHost, originID); err == nil {
			originMeta = fetched
		}
	}

	forkFrom := ""
	if spec.Context == ContextFork {
		forkFrom = originID
	}
	promptText := strings.TrimSpace(spec.Prompt)
	model := strings.TrimSpace(spec.Model)
	effort := strings.TrimSpace(spec.ThinkingEffort)

	launchReq := pluginapi.SubsessionLaunchRequest{
		ParentSessionID:   originID,
		ProjectID:         originMeta.ProjectID,
		CWD:               originMeta.CWD,
		Owner:             s.identity.ID,
		Kind:              "spawn",
		Title:             title,
		Name:              name,
		Prompt:            promptText,
		StartTurn:         promptText != "",
		Model:             model,
		ThinkingEffort:    effort,
		PinModel:          model != "",
		ForkFromSessionID: forkFrom,
		UseWorktree:       spec.UseWorktree,
		RunWorktreeInit:   spec.UseWorktree,
		ReportBack:        spec.ReportBack,
		AutoArchive:       spec.AutoArchive,
		OriginLabel:       firstNonEmpty(originMeta.Title, originID),
		CallIn:            strings.TrimSpace(spec.CallIn),
		ToolCallID:        firstNonEmpty(spec.ToolCallID, spec.ProposalID),
		Description:       strings.TrimSpace(spec.Summary),
	}

	// 因为 Launch 可能执行建会话、Fork 历史与初始化 Git worktree，必须在释放全部内存锁后发起原子调用；
	// 若宿主返回失败则不修改提案已启动状态、不写入 SpawnLink，仅记录回显错误并保持可重试。
	resp, err := scopedRun(targetHost, originID).Subsessions().Launch(ctx, launchReq)
	if err != nil {
		s.recordProposalLaunchFailure(ctx, targetHost, spec.ProposalID, spec.ToolCallID, err.Error())
		return pluginapi.SubsessionLaunchResponse{}, err
	}
	if strings.TrimSpace(resp.SessionID) == "" {
		emptyErr := pluginapi.NewError(pluginapi.CodeInvalidResult, "sessions.subsession launch returned empty sessionId")
		s.recordProposalLaunchFailure(ctx, targetHost, spec.ProposalID, spec.ToolCallID, emptyErr.Error())
		return pluginapi.SubsessionLaunchResponse{}, emptyErr
	}

	nowMs := s.now().UnixMilli()
	childID := strings.TrimSpace(resp.SessionID)
	finalTitle := firstNonEmpty(resp.Title, title)
	finalName := firstNonEmpty(resp.Name, name)

	link := SpawnLink{
		ChildSessionID:  childID,
		OriginSessionID: originID,
		CallIn:          strings.TrimSpace(spec.CallIn),
		ProposalID:      strings.TrimSpace(spec.ProposalID),
		ToolCallID:      strings.TrimSpace(spec.ToolCallID),
		Name:            finalName,
		Title:           finalTitle,
		ReportBack:      spec.ReportBack,
		AutoArchive:     spec.AutoArchive,
		UseWorktree:     spec.UseWorktree || strings.TrimSpace(resp.WorktreePath) != "",
		WorktreePath:    strings.TrimSpace(resp.WorktreePath),
		WorktreeBranch:  strings.TrimSpace(resp.WorktreeBranch),
		Model:           firstNonEmpty(resp.Model, model),
		ThinkingEffort:  effort,
		CreatedAt:       nowMs,
		Status:          "running",
	}

	s.mu.Lock()
	s.links[childID] = link
	if spec.ProposalID != "" {
		s.startedByProposal[spec.ProposalID] = childID
	}
	if spec.ToolCallID != "" {
		s.startedByProposal[spec.ToolCallID] = childID
	}
	for _, key := range []string{spec.ProposalID, spec.ToolCallID} {
		k := strings.TrimSpace(key)
		if k == "" {
			continue
		}
		if prop, exists := s.proposals[k]; exists {
			prop.Status = ProposalStarted
			prop.StartedSessionID = childID
			prop.WorktreePath = link.WorktreePath
			prop.WorktreeBranch = link.WorktreeBranch
			prop.Model = link.Model
			prop.ThinkingEffort = link.ThinkingEffort
			prop.UseWorktree = link.UseWorktree
			prop.LastError = ""
			s.proposals[k] = prop
			if prop.ID != "" && prop.ID != k {
				s.proposals[prop.ID] = prop
			}
			if prop.ToolCallID != "" && prop.ToolCallID != k {
				s.proposals[prop.ToolCallID] = prop
			}
		}
	}
	s.mu.Unlock()

	_ = s.persistState(ctx, targetHost)
	s.refreshSessionSurfaces(ctx, targetHost, originID)
	s.refreshSessionSurfaces(ctx, targetHost, childID)
	s.refreshProposalMountedCards(ctx, targetHost, spec.ProposalID, spec.ToolCallID)
	_ = s.publishSettings(ctx, targetHost)
	return resp, nil
}

func (s *spawnService) recordProposalLaunchFailure(ctx context.Context, host *pluginsdk.Host, proposalID, toolCallID, errMsg string) {
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		return
	}
	changed := false
	s.mu.Lock()
	for _, key := range []string{proposalID, toolCallID} {
		k := strings.TrimSpace(key)
		if k == "" {
			continue
		}
		if prop, ok := s.proposals[k]; ok && prop.Status == ProposalPending {
			prop.LastError = msg
			s.proposals[k] = prop
			if prop.ID != "" && prop.ID != k {
				s.proposals[prop.ID] = prop
			}
			changed = true
		}
	}
	s.mu.Unlock()
	if changed {
		s.refreshProposalMountedCards(ctx, host, proposalID, toolCallID)
	}
}

func (s *spawnService) awaitOffer(ctx context.Context, host *pluginsdk.Host, offer PendingOffer) (OfferDecision, error) {
	if offer.ID == "" {
		offer.ID = newShortID("offer")
	}
	if offer.CreatedAt == 0 {
		offer.CreatedAt = s.now().UnixMilli()
	}

	s.mu.Lock()
	if offer.ExpiresAt == 0 && s.offerTimeout > 0 {
		offer.ExpiresAt = offer.CreatedAt + s.offerTimeout.Milliseconds()
	}
	waiter := &offerWaiter{
		offer:  offer,
		respCh: make(chan OfferDecision, 1),
	}
	if prevID := s.sessionOfferID[offer.SessionID]; prevID != "" {
		if prev := s.pendingOffers[prevID]; prev != nil && !prev.done {
			prev.done = true
			select {
			case prev.respCh <- OfferDecision{Action: OfferDecline}:
			default:
			}
		}
		delete(s.pendingOffers, prevID)
	}
	s.pendingOffers[offer.ID] = waiter
	s.sessionOfferID[offer.SessionID] = offer.ID
	s.mu.Unlock()

	s.notifyHostOfferPending(ctx, host, offer)
	_ = s.publishComposerAbove(ctx, host, offer.SessionID)
	s.refreshOfferMountedCards(ctx, host, offer.ID, offer.SessionID)
	if s.onOfferPending != nil {
		s.onOfferPending(offer)
	}

	resolveReason := "settled"
	defer func() {
		s.mu.Lock()
		if cur := s.pendingOffers[offer.ID]; cur == waiter {
			delete(s.pendingOffers, offer.ID)
		}
		if s.sessionOfferID[offer.SessionID] == offer.ID {
			delete(s.sessionOfferID, offer.SessionID)
		}
		s.mu.Unlock()
		cleanCtx := context.WithoutCancel(ctx)
		s.notifyHostOfferResolved(cleanCtx, host, offer, resolveReason)
		_ = s.publishComposerAbove(cleanCtx, host, offer.SessionID)
		s.refreshOfferMountedCards(cleanCtx, host, offer.ID, offer.SessionID)
	}()

	var timerCh <-chan time.Time
	if offer.ExpiresAt > 0 {
		rem := time.Duration(offer.ExpiresAt-s.now().UnixMilli()) * time.Millisecond
		if rem <= 0 {
			resolveReason = "expired"
			return OfferDecision{Action: OfferDecline}, errOfferExpired
		}
		tm := time.NewTimer(rem)
		defer tm.Stop()
		timerCh = tm.C
	}

	select {
	case dec := <-waiter.respCh:
		if dec.Action == OfferDismiss {
			resolveReason = "dismissed"
			return OfferDecision{Action: OfferDecline}, errOfferDismissed
		}
		resolveReason = string(dec.Action)
		return dec, nil
	case <-timerCh:
		resolveReason = "expired"
		return OfferDecision{Action: OfferDecline}, errOfferExpired
	case <-ctx.Done():
		resolveReason = "cancelled"
		return OfferDecision{Action: OfferDecline}, ctx.Err()
	}
}

func (s *spawnService) notifyHostOfferPending(ctx context.Context, host *pluginsdk.Host, offer PendingOffer) {
	targetHost := s.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(offer.ID) == "" || strings.TrimSpace(offer.SessionID) == "" {
		return
	}
	txt := textsForLocale(s.currentLocale(targetHost))
	rawReq, err := json.Marshal(map[string]any{
		"offerId":         offer.ID,
		"toolCallId":      offer.ToolCallID,
		"sessionId":       offer.SessionID,
		"title":           offer.Title,
		"waitingText":     txt.offerWaitingText,
		"expiresAtUnixMs": offer.ExpiresAt,
	})
	if err != nil {
		return
	}
	// 将 Offer 登记入宿主统一审批队列（AgentRuntime.Approvals）；纯后端无 UI 宿主不支持时静默跳过。
	_, _ = targetHost.Capability(ctx, pluginapi.CapSessionsSubsession, "offer_pending", offer.ToolCallID, offer.SessionID, rawReq)
}

func (s *spawnService) notifyHostOfferResolved(ctx context.Context, host *pluginsdk.Host, offer PendingOffer, reason string) {
	targetHost := s.resolveHost(host)
	if targetHost == nil || strings.TrimSpace(offer.ID) == "" {
		return
	}
	rawReq, err := json.Marshal(map[string]any{
		"offerId":   offer.ID,
		"sessionId": offer.SessionID,
		"reason":    strings.TrimSpace(reason),
	})
	if err != nil {
		return
	}
	_, _ = targetHost.Capability(ctx, pluginapi.CapSessionsSubsession, "offer_resolved", offer.ToolCallID, offer.SessionID, rawReq)
}

func (s *spawnService) resolveOffer(offerID string, dec OfferDecision) (PendingOffer, bool) {
	id := strings.TrimSpace(offerID)
	if id == "" {
		return PendingOffer{}, false
	}
	s.mu.Lock()
	w := s.pendingOffers[id]
	if w == nil || w.done {
		s.mu.Unlock()
		return PendingOffer{}, false
	}
	w.done = true
	offer := w.offer
	delete(s.pendingOffers, id)
	if s.sessionOfferID[offer.SessionID] == id {
		delete(s.sessionOfferID, offer.SessionID)
	}
	s.mu.Unlock()

	select {
	case w.respCh <- dec:
	default:
	}
	return offer, true
}

func (s *spawnService) pendingOfferForSession(sessionID string) (PendingOffer, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return PendingOffer{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	oid := s.sessionOfferID[sid]
	if oid == "" {
		return PendingOffer{}, false
	}
	w := s.pendingOffers[oid]
	if w == nil || w.done {
		return PendingOffer{}, false
	}
	return w.offer, true
}

func (s *spawnService) cancelOffersForSession(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	s.mu.Lock()
	oid := s.sessionOfferID[sid]
	var w *offerWaiter
	if oid != "" {
		w = s.pendingOffers[oid]
		delete(s.pendingOffers, oid)
		delete(s.sessionOfferID, sid)
		if w != nil {
			w.done = true
		}
	}
	s.mu.Unlock()

	if w != nil {
		select {
		case w.respCh <- OfferDecision{Action: OfferDismiss}:
		default:
		}
	}
}
