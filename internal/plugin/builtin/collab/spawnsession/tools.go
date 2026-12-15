// tools.go 实现 spawn_session 工具主入口及其 offer、user_asked、own_initiative 与提案续跑分支。
package spawnsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type spawnSessionInput struct {
	Initiation     InitiationKind `json:"initiation"`
	Title          string         `json:"title,omitempty"`
	Prompt         string         `json:"prompt,omitempty"`
	Background     string         `json:"background,omitempty"`
	Summary        string         `json:"summary,omitempty"`
	Context        ContextMode    `json:"context,omitempty"`
	Name           string         `json:"name,omitempty"`
	UseWorktree    bool           `json:"use_worktree,omitempty"`
	Model          string         `json:"model,omitempty"`
	ThinkingEffort string         `json:"thinking_effort,omitempty"`
	ProposalID     string         `json:"proposal_id,omitempty"`
}

func (s *spawnService) handleSpawnSession(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	meta, errRes := s.verifyTopLevelSession(ctx, run.Host, sid, false)
	if errRes != nil {
		return *errRes, nil
	}
	if meta.Archived {
		return toolErrResult("An archived conversation cannot start new sessions."), nil
	}

	var in spawnSessionInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return toolErrResult("invalid spawn_session arguments: " + err.Error()), nil
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.Background = strings.TrimSpace(in.Background)
	in.Summary = strings.TrimSpace(in.Summary)
	in.Name = strings.TrimSpace(in.Name)
	in.Model = strings.TrimSpace(in.Model)
	in.ProposalID = strings.TrimSpace(in.ProposalID)
	parsedEffort, effortErr := parseToolThinkingEffort(in.ThinkingEffort)
	if effortErr != nil {
		return *effortErr, nil
	}
	in.ThinkingEffort = parsedEffort
	if in.Context == "" {
		in.Context = ContextFresh
	}
	if in.Context != ContextFresh && in.Context != ContextFork {
		return toolErrResult(`context must be "fresh" or "fork".`), nil
	}
	if in.Name != "" && !IsValidSpawnName(in.Name) {
		return toolErrResult("name must be lowercase letters, digits and hyphens, at most 24 characters."), nil
	}
	if bad := validateSpawnLengths(in); bad != nil {
		return *bad, nil
	}
	if in.Initiation != InitiationOffer && in.Initiation != InitiationUserAsked && in.Initiation != InitiationOwnInitiative {
		return toolErrResult(`initiation must be "offer", "user_asked" or "own_initiative".`), nil
	}

	// 带 proposal_id 启动旧提案或补填已批准 offer 简报（允许省略 title）；
	// 若 own_initiative 传入不属于当前会话的 proposal_id 且带 title，则回落为新建建议卡，防止跨会话碰撞冒充。
	if in.ProposalID != "" && (in.Initiation != InitiationOwnInitiative || in.Title == "" || s.hasOwnedProposalOrOffer(sid, in.ProposalID)) {
		return s.execProposalContinue(ctx, run, meta, in), nil
	}
	if in.Title == "" {
		return toolErrResult("title is required and must be non-empty text."), nil
	}

	switch in.Initiation {
	case InitiationOwnInitiative:
		return s.execOwnInitiative(ctx, run, in), nil
	case InitiationUserAsked:
		return s.execUserAsked(ctx, run, meta, in), nil
	default:
		return s.execOffer(ctx, run, meta, in), nil
	}
}

func (s *spawnService) execProposalContinue(ctx context.Context, run pluginsdk.ToolRun, meta sessionMeta, in spawnSessionInput) pluginapi.ToolResult {
	sid := strings.TrimSpace(run.Call.SessionID)
	if !s.checkCanAutoSpawn(sid, meta) {
		return toolErrResult("This turn was started by another session's message, not by the person, so you cannot start or offer a session here. Use initiation own_initiative to suggest it instead.")
	}
	if startedID := s.startedSessionForProposal(in.ProposalID); startedID != "" {
		return pluginapi.ToolResult{Content: fmt.Sprintf("Already started as %s.", startedID)}
	}

	if _, hasAccepted := s.peekAcceptedOffer(sid, in.ProposalID); hasAccepted {
		if in.Prompt == "" {
			return toolErrResult(`That offer has no brief yet: call again with proposal_id plus prompt and background (or context "fork").`)
		}
		if bad := validateBriefing(in, false); bad != nil {
			return *bad
		}
		acc, ok := s.consumeAcceptedOffer(sid, in.ProposalID)
		if !ok {
			return toolErrResult("That proposal is no longer available.")
		}
		in.Title = firstNonEmpty(in.Title, acc.Title)
		useWT := in.UseWorktree
		if acc.HasWorktreeSet {
			useWT = acc.UseWorktree
		}
		// 因为用户已在询问卡上做出明确选择（含显式清空回默认），HasModelSet/HasEffortSet 为真时严禁被二步补简报覆盖。
		model := acc.Model
		if !acc.HasModelSet && model == "" {
			model = in.Model
		}
		effort := acc.ThinkingEffort
		if !acc.HasEffortSet && effort == "" {
			effort = in.ThinkingEffort
		}
		return s.launchFromTool(ctx, run, meta, in, launchOverrides{
			Model:          model,
			ThinkingEffort: effort,
			UseWorktree:    useWT,
		})
	}

	prop, found := s.lookupOwnedProposal(sid, in.ProposalID)
	if !found && run.Host != nil {
		s.recoverSessionHistory(ctx, run.Host, sid)
		prop, found = s.lookupOwnedProposal(sid, in.ProposalID)
	}
	if !found {
		if in.Initiation == InitiationUserAsked && in.Title != "" && in.Prompt != "" {
			if bad := validateBriefing(in, false); bad != nil {
				return *bad
			}
			return s.launchFromTool(ctx, run, meta, in, launchOverrides{
				Model:          in.Model,
				ThinkingEffort: in.ThinkingEffort,
				UseWorktree:    in.UseWorktree,
			})
		}
		return toolErrResult("That proposal is no longer available.")
	}

	status := s.effectiveProposalStatus(prop, sid)
	switch status {
	case ProposalStarted:
		return pluginapi.ToolResult{Content: fmt.Sprintf("Already started as %s.", formatSessionHandle(prop.Name, prop.StartedSessionID))}
	case ProposalPending:
		in.Title = firstNonEmpty(in.Title, prop.Title)
		in.Prompt = firstNonEmpty(in.Prompt, prop.Prompt, prop.Background, prop.Summary, prop.Title)
		in.Background = firstNonEmpty(in.Background, prop.Background)
		in.Summary = firstNonEmpty(in.Summary, prop.Summary)
		if in.Name == "" {
			in.Name = prop.Name
		}
		if prop.Context != "" {
			in.Context = prop.Context
		}
		s.mu.Lock()
		draft := s.proposalDrafts[prop.ID]
		s.mu.Unlock()
		model := prop.Model
		if !draft.HasModelSet && model == "" {
			model = in.Model
		}
		effort := prop.ThinkingEffort
		if !draft.HasEffortSet && effort == "" {
			effort = in.ThinkingEffort
		}
		return s.launchFromTool(ctx, run, meta, in, launchOverrides{
			Model:          model,
			ThinkingEffort: effort,
			UseWorktree:    in.UseWorktree || prop.UseWorktree,
			ToolCallID:     firstNonEmpty(prop.ToolCallID, prop.ID),
		})
	case ProposalOfferAccepted:
		if in.Prompt == "" {
			return toolErrResult(`That offer has no brief yet: call again with proposal_id plus prompt and background (or context "fork").`)
		}
		if bad := validateBriefing(in, false); bad != nil {
			return *bad
		}
		in.Title = firstNonEmpty(in.Title, prop.Title)
		return s.launchFromTool(ctx, run, meta, in, launchOverrides{
			Model:          firstNonEmpty(prop.Model, in.Model),
			ThinkingEffort: firstNonEmpty(prop.ThinkingEffort, in.ThinkingEffort),
			UseWorktree:    in.UseWorktree || prop.UseWorktree,
			ToolCallID:     firstNonEmpty(prop.ToolCallID, prop.ID),
		})
	default:
		return toolErrResult(fmt.Sprintf("That proposal is closed (%s).", status))
	}
}

func (s *spawnService) execOwnInitiative(ctx context.Context, run pluginsdk.ToolRun, in spawnSessionInput) pluginapi.ToolResult {
	if bad := validateBriefing(in, true); bad != nil {
		return *bad
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	persistedCount := s.countCurrentTurnOwnInitiatives(ctx, run.Host, sid, run.Call.CallID)

	s.mu.Lock()
	turnKey := firstNonEmpty(s.activeTurnID[sid], "current")
	if s.turnProposals[sid] == nil {
		s.turnProposals[sid] = make(map[string]int)
	}
	effectiveCount := max(s.turnProposals[sid][turnKey], persistedCount)
	if effectiveCount >= MaxProposalsPerTurn {
		s.mu.Unlock()
		return toolErrResult(fmt.Sprintf("You already suggested %d sessions this turn. Mention any further ideas in your reply instead.", MaxProposalsPerTurn))
	}
	s.turnProposals[sid][turnKey] = effectiveCount + 1
	s.mu.Unlock()

	// 绝不信任模型传入的 proposal_id 作为新提案主键，防跨会话 ID 碰撞与远程撤回。
	pid := firstNonEmpty(run.Call.CallID, newShortID("prop"))
	name := DeriveSpawnName(in.Name, in.Title)
	nowMs := s.now().UnixMilli()

	prop := Proposal{
		ID:              pid,
		ToolCallID:      run.Call.CallID,
		OriginSessionID: sid,
		Initiation:      InitiationOwnInitiative,
		Title:           in.Title,
		Prompt:          in.Prompt,
		Background:      in.Background,
		Summary:         in.Summary,
		Context:         in.Context,
		Name:            name,
		UseWorktree:     in.UseWorktree,
		Model:           in.Model,
		ThinkingEffort:  in.ThinkingEffort,
		CreatedAt:       nowMs,
		Status:          ProposalPending,
	}

	s.mu.Lock()
	s.proposals[pid] = prop
	if run.Call.CallID != "" && run.Call.CallID != pid {
		s.proposals[run.Call.CallID] = prop
	}
	s.mu.Unlock()

	_ = s.persistState(ctx, run.Host)
	det := s.buildProposalDetails(prop)
	detRaw, _ := json.Marshal(det)

	return pluginapi.ToolResult{
		Content: fmt.Sprintf(`Suggested %q (proposal_id: %s). Nothing has started: a card is waiting, and the session begins only if the person clicks Start or asks you to start it. Carry on with the current task.`, in.Title, pid),
		Summary: "建议新会话：" + in.Title,
		Details: detRaw,
	}
}

func (s *spawnService) execUserAsked(ctx context.Context, run pluginsdk.ToolRun, meta sessionMeta, in spawnSessionInput) pluginapi.ToolResult {
	sid := strings.TrimSpace(run.Call.SessionID)
	if !s.checkCanAutoSpawn(sid, meta) {
		return toolErrResult("This turn was started by another session's message, not by the person, so you cannot start or offer a session here. Use initiation own_initiative to suggest it instead.")
	}
	if bad := validateBriefing(in, false); bad != nil {
		return *bad
	}
	return s.launchFromTool(ctx, run, meta, in, launchOverrides{
		Model:          in.Model,
		ThinkingEffort: in.ThinkingEffort,
		UseWorktree:    in.UseWorktree,
	})
}

func (s *spawnService) execOffer(ctx context.Context, run pluginsdk.ToolRun, meta sessionMeta, in spawnSessionInput) pluginapi.ToolResult {
	sid := strings.TrimSpace(run.Call.SessionID)
	if !s.checkCanAutoSpawn(sid, meta) {
		return toolErrResult("This turn was started by another session's message, not by the person, so you cannot start or offer a session here. Use initiation own_initiative to suggest it instead.")
	}
	offerID := firstNonEmpty(run.Call.CallID, newShortID("offer"))
	nowMs := s.now().UnixMilli()

	if !s.isOffersEnabled() {
		return s.buildOfferDeclinedResult(offerID, sid, in.Title, nowMs,
			fmt.Sprintf(`The person was not asked: they turned these offers off. Do %q here.`, in.Title),
			"已关闭另开会话询问",
		)
	}

	dec, err := s.awaitOffer(ctx, run.Host, PendingOffer{
		ID:             offerID,
		ToolCallID:     run.Call.CallID,
		SessionID:      sid,
		Title:          in.Title,
		Prompt:         in.Prompt,
		Background:     in.Background,
		Summary:        in.Summary,
		Context:        in.Context,
		Name:           in.Name,
		UseWorktree:    in.UseWorktree,
		Model:          in.Model,
		ThinkingEffort: in.ThinkingEffort,
		CreatedAt:      nowMs,
	})
	if err != nil {
		summary := "已取消询问"
		if errors.Is(err, errOfferExpired) {
			summary = "询问已超时"
		}
		return pluginapi.ToolResult{
			Content: fmt.Sprintf(`The person did not choose: the card was dismissed or expired with nobody at the keyboard. Nothing was started. Do %q here, and say in your reply that you asked and got no answer.`, in.Title),
			Summary: summary,
			IsError: true,
		}
	}

	switch dec.Action {
	case OfferNeverAsk:
		_ = s.setOffersEnabled(ctx, run.Host, false)
		return s.buildOfferDeclinedResult(offerID, sid, in.Title, nowMs,
			fmt.Sprintf(`The person does not want to be asked about separate sessions. Do %q here.`, in.Title),
			"在此会话继续（不再询问）",
		)
	case OfferAccept:
		useWT := in.UseWorktree
		hasWT := dec.UseWorktree != nil
		if hasWT {
			useWT = *dec.UseWorktree
		}
		// 询问卡若显式回传了模型或思考档位（含清空为默认），始终以用户在卡片上的确认为准，否则沿用建议预填值。
		model := in.Model
		if dec.HasModelSet {
			model = strings.TrimSpace(dec.Model)
		}
		effort := in.ThinkingEffort
		if dec.HasEffortSet {
			effort = strings.TrimSpace(dec.ThinkingEffort)
		}
		if in.Prompt != "" {
			return s.launchFromTool(ctx, run, meta, in, launchOverrides{
				Model:          model,
				ThinkingEffort: effort,
				UseWorktree:    useWT,
			})
		}

		s.saveAcceptedOffer(offerID, acceptedOffer{
			SessionID:      sid,
			Title:          in.Title,
			Model:          model,
			HasModelSet:    dec.HasModelSet,
			ThinkingEffort: effort,
			HasEffortSet:   dec.HasEffortSet,
			UseWorktree:    useWT,
			HasWorktreeSet: hasWT,
			AcceptedAt:     s.now(),
		})
		prop := Proposal{
			ID:              offerID,
			ToolCallID:      run.Call.CallID,
			OriginSessionID: sid,
			Initiation:      InitiationOffer,
			Title:           in.Title,
			Background:      in.Background,
			Summary:         in.Summary,
			Context:         in.Context,
			Name:            DeriveSpawnName(in.Name, in.Title),
			UseWorktree:     useWT,
			Model:           model,
			ThinkingEffort:  effort,
			CreatedAt:       nowMs,
			Status:          ProposalOfferAccepted,
		}
		s.mu.Lock()
		s.proposals[offerID] = prop
		s.mu.Unlock()
		_ = s.persistState(ctx, run.Host)

		det := s.buildProposalDetails(prop)
		detRaw, _ := json.Marshal(det)
		return pluginapi.ToolResult{
			Content: fmt.Sprintf(`The person wants %q in a new session. Call spawn_session now with proposal_id %q, prompt and background (or context "fork"), then tell them in one line and end your turn.`, in.Title, offerID),
			Summary: "用户同意开新会话",
			Details: detRaw,
		}
	default:
		return s.buildOfferDeclinedResult(offerID, sid, in.Title, nowMs,
			fmt.Sprintf(`The person wants %q done here. Do it in this conversation.`, in.Title),
			"在当前会话继续",
		)
	}
}

func (s *spawnService) buildOfferDeclinedResult(offerID, sid, title string, createdAt int64, content, summary string) pluginapi.ToolResult {
	prop := Proposal{
		ID:              offerID,
		OriginSessionID: sid,
		Initiation:      InitiationOffer,
		Title:           title,
		CreatedAt:       createdAt,
		Status:          ProposalOfferDeclined,
	}
	det := s.buildProposalDetails(prop)
	detRaw, _ := json.Marshal(det)
	return pluginapi.ToolResult{
		Content: content,
		Summary: summary,
		Details: detRaw,
	}
}

type launchOverrides struct {
	Model          string
	ThinkingEffort string
	UseWorktree    bool
	ToolCallID     string
}

func (s *spawnService) launchFromTool(
	ctx context.Context,
	run pluginsdk.ToolRun,
	meta sessionMeta,
	in spawnSessionInput,
	ov launchOverrides,
) pluginapi.ToolResult {
	name := DeriveSpawnName(in.Name, in.Title)
	promptText := in.Prompt
	if in.Context != ContextFork && in.Background != "" {
		promptText = FreshMessage(in.Background, in.Prompt)
	}

	resp, err := s.launchSpawnedSession(ctx, run.Host, launchRequestSpec{
		OriginSessionID: run.Call.SessionID,
		OriginInfo:      meta,
		ProposalID:      in.ProposalID,
		ToolCallID:      firstNonEmpty(ov.ToolCallID, in.ProposalID, run.Call.CallID),
		Initiation:      in.Initiation,
		Title:           in.Title,
		Prompt:          promptText,
		Background:      in.Background,
		Summary:         in.Summary,
		Context:         in.Context,
		Name:            name,
		UseWorktree:     ov.UseWorktree,
		Model:           ov.Model,
		ThinkingEffort:  ov.ThinkingEffort,
		ReportBack:      true,
	})
	if err != nil {
		if errors.Is(err, errProposalAlreadyStarted) && resp.SessionID != "" {
			return pluginapi.ToolResult{Content: fmt.Sprintf("Already started as %s.", formatSessionHandle(name, resp.SessionID))}
		}
		return toolErrResult("failed to spawn session: " + err.Error())
	}

	finalTitle := firstNonEmpty(resp.Title, in.Title)
	finalName := firstNonEmpty(resp.Name, name)
	prop := Proposal{
		ID:               firstNonEmpty(in.ProposalID, run.Call.CallID),
		ToolCallID:       run.Call.CallID,
		OriginSessionID:  run.Call.SessionID,
		Initiation:       in.Initiation,
		Title:            finalTitle,
		Prompt:           in.Prompt,
		Background:       in.Background,
		Summary:          in.Summary,
		Context:          in.Context,
		Name:             finalName,
		UseWorktree:      ov.UseWorktree || strings.TrimSpace(resp.WorktreePath) != "",
		Model:            firstNonEmpty(resp.Model, ov.Model),
		ThinkingEffort:   ov.ThinkingEffort,
		CreatedAt:        s.now().UnixMilli(),
		Status:           ProposalStarted,
		StartedSessionID: resp.SessionID,
		WorktreePath:     resp.WorktreePath,
		WorktreeBranch:   resp.WorktreeBranch,
	}
	det := s.buildProposalDetails(prop)
	detRaw, _ := json.Marshal(det)

	return pluginapi.ToolResult{
		Content: fmt.Sprintf(`Started %q as %s. It reports back here when a turn of it ends; do not wait for it or poll. Tell the person in one line.`, finalTitle, formatSessionHandle(finalName, resp.SessionID)),
		Summary: "已开启新会话：" + finalTitle,
		Details: detRaw,
	}
}
