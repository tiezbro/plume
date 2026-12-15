// tools_manage.go 实现 hand_off_to_session、dismiss_task、archive_session 工具处理器
// 以及跨工具共享的顶层会话校验、简报参数检查与提案状态查询辅助函数。
package spawnsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *spawnService) handleHandOffToSession(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	meta, errRes := s.verifyTopLevelSession(ctx, run.Host, sid, false)
	if errRes != nil {
		return *errRes, nil
	}
	if meta.Archived {
		return toolErrResult("An archived conversation cannot hand off tasks."), nil
	}
	if !s.checkCanAutoSpawn(sid, meta) {
		return toolErrResult("This turn was started by another session's message, not by the person, so you cannot start or offer a session here. Use initiation own_initiative to suggest it instead."), nil
	}

	var in struct {
		Title          string `json:"title"`
		Plan           string `json:"plan,omitempty"`
		Prompt         string `json:"prompt,omitempty"`
		Name           string `json:"name,omitempty"`
		UseWorktree    bool   `json:"use_worktree,omitempty"`
		Model          string `json:"model,omitempty"`
		ThinkingEffort string `json:"thinking_effort,omitempty"`
	}
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return toolErrResult("invalid hand_off_to_session arguments: " + err.Error()), nil
	}
	in.Title = strings.TrimSpace(in.Title)
	plan := firstNonEmpty(in.Plan, in.Prompt)
	in.Name = strings.TrimSpace(in.Name)
	in.Model = strings.TrimSpace(in.Model)
	parsedEffort, effortErr := parseToolThinkingEffort(in.ThinkingEffort)
	if effortErr != nil {
		return *effortErr, nil
	}
	if in.Title == "" || plan == "" {
		return toolErrResult("title and plan are required and must be non-empty text."), nil
	}
	if n := utf8.RuneCountInString(in.Title); n > TitleMax {
		return toolErrResult(fmt.Sprintf("title is %d characters; keep it to %d.", n, TitleMax)), nil
	}
	if n := utf8.RuneCountInString(plan); n > PromptMax {
		return toolErrResult(fmt.Sprintf("plan is %d characters; keep it to %d.", n, PromptMax)), nil
	}
	if n := utf8.RuneCountInString(in.Model); n > ModelMax {
		return toolErrResult(fmt.Sprintf("model is %d characters; keep it to %d.", n, ModelMax)), nil
	}
	if in.Name != "" && !IsValidSpawnName(in.Name) {
		return toolErrResult("name must be lowercase letters, digits and hyphens, at most 24 characters."), nil
	}

	name := DeriveSpawnName(in.Name, in.Title)
	resp, err := s.launchSpawnedSession(ctx, run.Host, launchRequestSpec{
		OriginSessionID: sid,
		OriginInfo:      meta,
		ToolCallID:      run.Call.CallID,
		Initiation:      InitiationUserAsked,
		Title:           in.Title,
		Prompt:          HandOffMessage(plan),
		Context:         ContextFork,
		Name:            name,
		UseWorktree:     in.UseWorktree,
		Model:           in.Model,
		ThinkingEffort:  parsedEffort,
		ReportBack:      true,
	})
	if err != nil {
		return toolErrResult("failed to hand off session: " + err.Error()), nil
	}

	finalTitle := firstNonEmpty(resp.Title, in.Title)
	finalName := firstNonEmpty(resp.Name, name)
	det := HandOffToolDetails{
		ProposalID:       run.Call.CallID,
		Title:            finalTitle,
		Prompt:           plan,
		Name:             finalName,
		UseWorktree:      in.UseWorktree || strings.TrimSpace(resp.WorktreePath) != "",
		OriginSessionID:  sid,
		StartedSessionID: resp.SessionID,
		WorktreePath:     resp.WorktreePath,
		WorktreeBranch:   resp.WorktreeBranch,
		CreatedAt:        s.now().UnixMilli(),
		StartedStatus:    "running",
	}
	detRaw, _ := json.Marshal(det)

	return pluginapi.ToolResult{
		Content: fmt.Sprintf(`Handed %q off to %s. Stop working on that task in this session. Don't repeat the introduction; answer their latest message now.`, finalTitle, formatSessionHandle(finalName, resp.SessionID)),
		Summary: "已移交至新会话：" + finalTitle,
		Details: detRaw,
	}, nil
}

func (s *spawnService) handleDismissTask(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	if _, errRes := s.verifyTopLevelSession(ctx, run.Host, sid, false); errRes != nil {
		return *errRes, nil
	}

	var in struct {
		ProposalID string `json:"proposal_id"`
	}
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return toolErrResult("invalid dismiss_task arguments: " + err.Error()), nil
	}
	pid := strings.TrimSpace(in.ProposalID)
	if pid == "" {
		return toolErrResult("proposal_id is required."), nil
	}

	prop, found := s.lookupOwnedProposal(sid, pid)
	if !found && run.Host != nil {
		s.recoverSessionHistory(ctx, run.Host, sid)
		prop, found = s.lookupOwnedProposal(sid, pid)
	}
	if !found {
		return toolErrResult("spawnsession: proposal not found in current session"), nil
	}
	status := s.effectiveProposalStatus(prop, sid)
	if status == ProposalStarted {
		return pluginapi.ToolResult{
			Content: fmt.Sprintf("Already started as %s.", formatSessionHandle(prop.Name, prop.StartedSessionID)),
		}, nil
	}
	if status == ProposalInherited {
		return toolErrResult("spawnsession: proposal cannot be withdrawn from forked session"), nil
	}

	s.mu.Lock()
	s.withdrawnIDs[pid] = true
	if prop.ID != "" {
		s.withdrawnIDs[prop.ID] = true
	}
	if prop.ToolCallID != "" {
		s.withdrawnIDs[prop.ToolCallID] = true
	}
	prop.Status = ProposalWithdrawn
	s.proposals[prop.ID] = prop
	if prop.ToolCallID != "" {
		s.proposals[prop.ToolCallID] = prop
	}
	s.dismissed.Add(prop.ID)
	if prop.ToolCallID != "" && prop.ToolCallID != prop.ID {
		s.dismissed.Add(prop.ToolCallID)
	}
	s.mu.Unlock()

	_ = s.persistSettings(ctx, run.Host)
	_ = s.persistState(ctx, run.Host)
	s.refreshProposalMountedCards(ctx, run.Host, prop.ID, prop.ToolCallID)
	_ = s.publishSettings(ctx, run.Host)

	detRaw, _ := json.Marshal(map[string]any{
		"kind":       "session_dismissed",
		"proposalId": prop.ID,
		"dismissed":  true,
		"withdrawn":  true,
	})
	return pluginapi.ToolResult{
		Content: "Withdrawn. The card is gone and nothing was started; do the step yourself if it still applies.",
		Summary: "已撤回建议卡",
		Details: detRaw,
	}, nil
}

func (s *spawnService) handleArchiveSession(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	if _, errRes := s.verifyTopLevelSession(ctx, run.Host, sid, true); errRes != nil {
		return *errRes, nil
	}

	var in struct {
		Reason string `json:"reason,omitempty"`
	}
	if len(run.Call.Input) > 0 {
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return toolErrResult("invalid archive_session arguments: " + err.Error()), nil
		}
		in.Reason = strings.TrimSpace(in.Reason)
		if n := utf8.RuneCountInString(in.Reason); n > ReasonMax {
			return toolErrResult(fmt.Sprintf("reason is %d characters; keep it to %d.", n, ReasonMax)), nil
		}
	}

	// archive_session 仅标记本轮正常收尾后自动归档，绝不覆写 link.AutoArchive 长期配置。
	s.mu.Lock()
	s.pendingArchive[sid] = true
	s.mu.Unlock()

	det := map[string]any{
		"kind":           "session_archive",
		"sessionId":      sid,
		"pendingArchive": true,
	}
	if in.Reason != "" {
		det["reason"] = in.Reason
	}
	detRaw, _ := json.Marshal(det)

	return pluginapi.ToolResult{
		Content:   "This conversation is archived as soon as this turn ends, which is now. The person can restore it from Settings › Archived chats.",
		Summary:   "本轮结束后自动归档",
		Terminate: "done",
		Details:   detRaw,
	}, nil
}

func (s *spawnService) verifyTopLevelSession(ctx context.Context, host *pluginsdk.Host, sid string, forArchive bool) (sessionMeta, *pluginapi.ToolResult) {
	denyMsg := "Only a main conversation can start sessions; a sub-agent, side chat or plugin-owned session cannot."
	if forArchive {
		denyMsg = "Only the conversation itself can archive itself; a sub-agent or plugin-owned session cannot."
	}
	if strings.TrimSpace(sid) == "" {
		res := toolErrResult(denyMsg)
		return sessionMeta{}, &res
	}
	meta, err := s.fetchSessionMeta(ctx, host, sid)
	if err != nil {
		var pErr *pluginapi.Error
		if errors.As(err, &pErr) && pErr.Code == pluginapi.CodePermissionDenied {
			res := toolErrResult(denyMsg)
			return sessionMeta{}, &res
		}
		// 若宿主未注册会话记录（如离线单测最小环境），以当前 sessionID 兜底继续。
		return sessionMeta{ID: sid}, nil
	}
	if !meta.isTopLevelAllowed() {
		res := toolErrResult(denyMsg)
		return sessionMeta{}, &res
	}
	return meta, nil
}

func validateSpawnLengths(in spawnSessionInput) *pluginapi.ToolResult {
	if n := utf8.RuneCountInString(in.Title); n > TitleMax {
		res := toolErrResult(fmt.Sprintf("title is %d characters; keep it to %d.", n, TitleMax))
		return &res
	}
	if n := utf8.RuneCountInString(in.Summary); n > SummaryMax {
		res := toolErrResult(fmt.Sprintf("summary is %d characters; keep it to %d.", n, SummaryMax))
		return &res
	}
	if n := utf8.RuneCountInString(in.Prompt); n > PromptMax {
		res := toolErrResult(fmt.Sprintf("prompt is %d characters; keep it to %d.", n, PromptMax))
		return &res
	}
	if n := utf8.RuneCountInString(in.Background); n > PromptMax {
		res := toolErrResult(fmt.Sprintf("background is %d characters; keep it to %d.", n, PromptMax))
		return &res
	}
	if n := utf8.RuneCountInString(in.Model); n > ModelMax {
		res := toolErrResult(fmt.Sprintf("model is %d characters; keep it to %d.", n, ModelMax))
		return &res
	}
	return nil
}

func parseToolThinkingEffort(raw string) (string, *pluginapi.ToolResult) {
	v := normalizeEffortValue(raw)
	switch v {
	case "", "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return v, nil
	default:
		res := toolErrResult(`thinking_effort must be one of "off", "minimal", "low", "medium", "high", "xhigh", "max", or "ultra".`)
		return "", &res
	}
}

func validateBriefing(in spawnSessionInput, requireSummary bool) *pluginapi.ToolResult {
	if in.Prompt == "" {
		res := toolErrResult("prompt is required and must be non-empty text.")
		return &res
	}
	if requireSummary && in.Summary == "" {
		res := toolErrResult("summary is required and must be non-empty text.")
		return &res
	}
	if in.Context != ContextFork {
		if in.Background == "" {
			res := toolErrResult(`background is required with context "fresh": the goal, decisions and constraints so far, and where this piece fits.`)
			return &res
		}
		if utf8.RuneCountInString(in.Background) < BackgroundMin {
			res := toolErrResult(fmt.Sprintf("background is too short to act on; give at least %d characters of context.", BackgroundMin))
			return &res
		}
	}
	return nil
}

func (s *spawnService) saveAcceptedOffer(offerID string, acc acceptedOffer) {
	id := strings.TrimSpace(offerID)
	if id == "" {
		return
	}
	s.mu.Lock()
	if prev, exists := s.acceptedOffers[id]; !exists || prev.SessionID == acc.SessionID {
		s.acceptedOffers[id] = acc
	}
	s.mu.Unlock()
}

func (s *spawnService) peekAcceptedOffer(sessionID, offerID string) (acceptedOffer, bool) {
	sid, id := strings.TrimSpace(sessionID), strings.TrimSpace(offerID)
	if id == "" {
		return acceptedOffer{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.acceptedOffers[id]
	if !ok {
		return acceptedOffer{}, false
	}
	if sid != "" && acc.SessionID != "" && acc.SessionID != sid {
		return acceptedOffer{}, false
	}
	return acc, true
}

func (s *spawnService) consumeAcceptedOffer(sessionID, offerID string) (acceptedOffer, bool) {
	sid, id := strings.TrimSpace(sessionID), strings.TrimSpace(offerID)
	if id == "" {
		return acceptedOffer{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	acc, ok := s.acceptedOffers[id]
	if !ok {
		return acceptedOffer{}, false
	}
	if sid != "" && acc.SessionID != "" && acc.SessionID != sid {
		return acceptedOffer{}, false
	}
	delete(s.acceptedOffers, id)
	return acc, true
}

func (s *spawnService) hasOwnedProposalOrOffer(sessionID, pid string) bool {
	if _, ok := s.peekAcceptedOffer(sessionID, pid); ok {
		return true
	}
	_, ok := s.lookupOwnedProposal(sessionID, pid)
	return ok
}

func (s *spawnService) lookupOwnedProposal(sessionID, pid string) (Proposal, bool) {
	sid, id := strings.TrimSpace(sessionID), strings.TrimSpace(pid)
	if id == "" {
		return Proposal{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prop, ok := s.proposals[id]
	if !ok {
		return Proposal{}, false
	}
	if sid != "" && prop.OriginSessionID != "" && prop.OriginSessionID != sid {
		return Proposal{}, false
	}
	return prop, true
}

func (s *spawnService) lookupProposalAny(pid string) (Proposal, bool) {
	id := strings.TrimSpace(pid)
	if id == "" {
		return Proposal{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prop, ok := s.proposals[id]
	return prop, ok
}

func (s *spawnService) startedSessionForProposal(pid string) string {
	id := strings.TrimSpace(pid)
	if id == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startedByProposal[id]
}

func (s *spawnService) effectiveProposalStatus(prop Proposal, currentSessionID string) ProposalStatus {
	curSID := strings.TrimSpace(currentSessionID)
	// 来自 fork 源会话的继承态优先级严格高于 started，防止在子会话误把原会话已启动或未启动卡当成当前会话提案。
	if prop.Status == ProposalInherited || (prop.OriginSessionID != "" && curSID != "" && prop.OriginSessionID != curSID) {
		return ProposalInherited
	}
	if prop.StartedSessionID != "" || s.startedSessionForProposal(prop.ID) != "" || s.startedSessionForProposal(prop.ToolCallID) != "" {
		return ProposalStarted
	}
	if prop.Status == ProposalOfferAccepted || prop.Status == ProposalOfferDeclined {
		return prop.Status
	}
	s.mu.Lock()
	withdrawn := s.withdrawnIDs[prop.ID] || (prop.ToolCallID != "" && s.withdrawnIDs[prop.ToolCallID])
	dismissed := s.dismissed.Has(prop.ID) || (prop.ToolCallID != "" && s.dismissed.Has(prop.ToolCallID))
	s.mu.Unlock()

	if withdrawn || prop.Status == ProposalWithdrawn {
		return ProposalWithdrawn
	}
	if dismissed || prop.Status == ProposalDismissed {
		return ProposalDismissed
	}
	if prop.IsExpired(s.now()) {
		return ProposalExpired
	}
	return ProposalPending
}

func toolErrResult(msg string) pluginapi.ToolResult {
	return pluginapi.ToolResult{
		Content: msg,
		IsError: true,
	}
}
