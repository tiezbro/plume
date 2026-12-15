// prompt_mentions.go 实现 model.context 与 tool.execute 同步拦截器、@角色提及查询与 agent:// 只读资源协议。
package subagents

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
	sectionIDIdentity    = "identity"
	sectionIDRoster      = "subagents:roster"
	sectionIDInflight    = "subagents:inflight"
	sectionIDAwaitWatch  = "subagents:await-watch"
	sectionIDWorkingNote = "subagents:working-note"
	sectionIDSalvage     = "subagents:salvage"
)

type promptSectionPatch struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

type modelContextPatch struct {
	RemoveSections []string             `json:"removeSections,omitempty"`
	AddSections    []promptSectionPatch `json:"addSections,omitempty"`
}

func (s *subagentsService) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	targetHost := s.currentHost(host)

	var in struct {
		SessionID string `json:"sessionId"`
		CWD       string `json:"cwd"`
		ReadOnly  bool   `json:"readOnly"`
	}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		_ = json.Unmarshal(raw, &in)
	}
	sid := firstNonEmpty(req.SessionID, in.SessionID)
	cwd := firstNonEmpty(in.CWD, s.lookupSessionCWD(sid))
	if sid != "" && cwd != "" {
		s.recordSessionCWD(sid, cwd)
	}

	if role, salvage, isChild := s.lookupChildRole(ctx, targetHost, sid); isChild {
		patch := buildChildModelContextPatch(role, salvage)
		rawPatch, err := json.Marshal(patch)
		if err != nil {
			return pluginapi.HookInterceptResponse{}, err
		}
		return pluginapi.HookInterceptResponse{Patch: rawPatch}, nil
	}

	roles := s.enabledRoles(ctx, targetHost, "", sid, cwd)
	inflightCount, inflightSummary := s.pendingSummary(ctx, targetHost, sid)
	awaitReminder := s.observeParentAwait(sid, inflightCount, inflightSummary)
	patch, changed := buildParentModelContextPatch(roles, inflightCount, inflightSummary, awaitReminder)
	if !changed {
		return pluginapi.HookInterceptResponse{}, nil
	}
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	return pluginapi.HookInterceptResponse{Patch: rawPatch}, nil
}

func buildParentModelContextPatch(roles []RoleSpec, inflightCount int, inflightSummary, awaitReminder string) (modelContextPatch, bool) {
	var patch modelContextPatch
	if len(roles) > 0 {
		var b strings.Builder
		b.WriteString("Available Subagent Roles (dispatch via `task`, cancel via `stop_subagent`, inspect outputs via `agent://<id>[/<field.path>]`, and inspect available models/external CLI engines via `agent://models`; dispatched tasks run asynchronously and deliver `<subagent_result>` automatically — do not sleep or poll waiting for them):\n")
		for _, role := range roles {
			fmt.Fprintf(&b, "- `@%s`", role.Name)
			if isReadOnlyRole(role) {
				b.WriteString(" [read-only]")
			}
			if role.HasOutputSchema() {
				b.WriteString(" [structured yield]")
			}
			if desc := strings.TrimSpace(role.Description); desc != "" {
				b.WriteString(": ")
				b.WriteString(desc)
			}
			b.WriteByte('\n')
		}
		patch.RemoveSections = append(patch.RemoveSections, sectionIDRoster)
		patch.AddSections = append(patch.AddSections, promptSectionPatch{
			ID:       sectionIDRoster,
			Category: "subagents",
			Text:     strings.TrimSpace(b.String()),
		})
	}
	if inflightCount > 0 {
		patch.RemoveSections = append(patch.RemoveSections, sectionIDInflight, sectionIDAwaitWatch)
		patch.AddSections = append(patch.AddSections, promptSectionPatch{
			ID:       sectionIDInflight,
			Category: "subagents",
			Text: fmt.Sprintf(
				"In-flight subagents (%d active: %s): results will arrive automatically in `<subagent_result>`. Do not fabricate their findings or rush a final conclusion while they are still running.",
				inflightCount, inflightSummary,
			),
		})
		if reminder := strings.TrimSpace(awaitReminder); reminder != "" {
			patch.AddSections = append(patch.AddSections, promptSectionPatch{
				ID:       sectionIDAwaitWatch,
				Category: "subagents",
				Text:     reminder,
			})
		}
	} else if len(patch.AddSections) > 0 {
		patch.RemoveSections = append(patch.RemoveSections, sectionIDInflight, sectionIDAwaitWatch)
	}
	return patch, len(patch.AddSections) > 0
}

func buildChildModelContextPatch(role RoleSpec, salvage bool) modelContextPatch {
	identityText := fmt.Sprintf("Subagent Identity (@%s):\n%s", role.Name, strings.TrimSpace(role.Prompt))
	var work strings.Builder
	work.WriteString("Subagent Working Protocol:\n")
	fmt.Fprintf(&work, "- Checkpoint segment limit: %d steps (hard cap %d). Maintain a concise `todo_write` checklist and mark items completed as you finish them.\n",
		role.EffectiveCheckpointTurns(), HardCheckpointTurnsCap)
	work.WriteString("- Batch independent read-only searches and file reads in parallel to minimize round-trips.\n")
	work.WriteString("- Do not attempt to spawn nested subagents (`task`/`stop_subagent` are unavailable).\n")
	if isReadOnlyRole(role) {
		work.WriteString("- Strict read-only mode is enforced: never attempt file writes, edits, deletions, or shell commands.\n")
	}
	if role.HasOutputSchema() {
		fmt.Fprintf(&work, "- Finish by calling `yield` with a JSON object strictly matching this schema (mode=%s):\n```json\n%s\n```",
			role.EffectiveYieldMode(), strings.TrimSpace(string(role.OutputSchema)))
	}

	patch := modelContextPatch{
		RemoveSections: []string{sectionIDIdentity, sectionIDWorkingNote, sectionIDSalvage},
		AddSections: []promptSectionPatch{
			{ID: sectionIDIdentity, Category: "identity", Text: identityText},
			{ID: sectionIDWorkingNote, Category: "subagents", Text: strings.TrimSpace(work.String())},
		},
	}
	if salvage {
		schema := string(HandoffSchemaJSON)
		if role.HasOutputSchema() {
			schema = string(role.OutputSchema)
		}
		patch.AddSections = append(patch.AddSections, promptSectionPatch{
			ID:       sectionIDSalvage,
			Category: "subagents",
			Text: fmt.Sprintf(
				"Checkpoint salvage phase active (%d final steps remaining). Stop new work immediately and call `yield` with a valid JSON payload matching:\n```json\n%s\n```",
				SalvageSteps, strings.TrimSpace(schema),
			),
		})
	}
	return patch
}

func (s *subagentsService) handleToolExecuteIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	var in struct {
		SessionID string `json:"sessionId"`
		Tool      string `json:"tool"`
		Name      string `json:"name"`
	}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		_ = json.Unmarshal(raw, &in)
	}
	sid := firstNonEmpty(req.SessionID, in.SessionID)
	toolName := firstNonEmpty(in.Tool, in.Name)
	if sid == "" || toolName == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}

	role, salvage, isChild := s.lookupChildRole(ctx, s.currentHost(host), sid)
	if !isChild {
		s.noteParentToolStepWhileActive(sid)
		return pluginapi.HookInterceptResponse{}, nil
	}
	return evaluateToolExecuteIntercept(role, salvage, toolName), nil
}

// --- @ 提及候选查询（mention.query）---

func (s *subagentsService) handleMentionQuery(
	ctx context.Context,
	req pluginapi.MentionQueryRequest,
	host *pluginsdk.Host,
) (pluginapi.MentionQueryResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.MentionQueryResponse{}, err
	}
	targetHost := s.currentHost(host)
	cwd := firstNonEmpty(req.CWD, s.lookupSessionCWD(req.SessionID))
	roles := s.enabledRoles(ctx, targetHost, "", req.SessionID, cwd)

	query := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(req.Query), "@"))
	en := strings.HasPrefix(strings.ToLower(s.currentLocale(targetHost)), "en")
	limit := req.Limit
	if limit <= 0 {
		limit = len(roles)
	}

	items := make([]pluginapi.MentionCandidate, 0, len(roles))
	for _, r := range roles {
		label := r.Label
		desc := r.Description
		if !en {
			label = firstNonEmpty(r.LabelZH, r.Label, r.Name)
			desc = firstNonEmpty(r.DescriptionZH, r.Description)
		}
		if query != "" && !roleMatchesQuery(r, label, desc, query) {
			continue
		}
		items = append(items, pluginapi.MentionCandidate{
			ID:          r.Name,
			Label:       "@" + r.Name + " · " + label,
			Description: desc,
			InsertText:  "@" + r.Name + " ",
			Kind:        "subagent",
		})
		if len(items) >= limit {
			break
		}
	}
	return pluginapi.MentionQueryResponse{Items: items}, nil
}

func roleMatchesQuery(r RoleSpec, label, desc, q string) bool {
	fields := []string{r.Name, r.Label, r.LabelZH, r.Tag, label, desc}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

// --- agent:// 只读自定义资源（resource.list / resource.read）---

func (s *subagentsService) handleResourceList(
	ctx context.Context,
	req pluginapi.ResourceListRequest,
	host *pluginsdk.Host,
) ([]pluginapi.ResourceEntry, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	targetHost := s.currentHost(host)
	cwd := s.lookupSessionCWD(req.SessionID)
	prefix := strings.TrimSpace(req.Prefix)

	var entries []pluginapi.ResourceEntry
	if prefix == "" || strings.HasPrefix("agent://models", prefix) {
		entries = append(entries, pluginapi.ResourceEntry{
			URI:         "agent://models",
			Name:        "models",
			Description: "Available chat models and external CLI engines (ACP, Codex, Pi) usable for task or spawn_session model overrides.",
			MimeType:    "application/json",
		})
	}
	for _, r := range s.enabledRoles(ctx, targetHost, "", req.SessionID, cwd) {
		uri := "agent://roles/" + r.Name
		if prefix != "" && !strings.HasPrefix(uri, prefix) && !strings.HasPrefix("agent://"+r.Name, prefix) {
			continue
		}
		entries = append(entries, pluginapi.ResourceEntry{
			URI:         uri,
			Name:        "@" + r.Name,
			Description: firstNonEmpty(r.Description, r.Label),
			MimeType:    "application/json",
		})
	}

	tasks := s.listTasksForSession(ctx, targetHost, req.SessionID)
	for _, t := range tasks {
		uri := "agent://" + t.ID
		if prefix != "" && !strings.HasPrefix(uri, prefix) {
			continue
		}
		entries = append(entries, pluginapi.ResourceEntry{
			URI:         uri,
			Name:        firstNonEmpty(t.Description, t.Agent, t.ID),
			Description: fmt.Sprintf("@%s (%s)", t.Agent, t.State),
			MimeType:    "application/json",
		})
	}
	return entries, nil
}

func (s *subagentsService) handleResourceRead(
	ctx context.Context,
	req pluginapi.ResourceReadRequest,
	host *pluginsdk.Host,
) (pluginapi.ResourceReadResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.ResourceReadResponse{}, err
	}
	targetHost := s.currentHost(host)
	uri := strings.TrimSpace(req.URI)
	if !strings.HasPrefix(uri, "agent://") {
		return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "agent resource URI must start with agent://")
	}
	rest := strings.Trim(strings.TrimPrefix(uri, "agent://"), "/")
	cwd := s.lookupSessionCWD(req.SessionID)

	if rest == "models" {
		models, err := s.fetchAvailableModels(ctx, targetHost)
		if err != nil {
			return pluginapi.ResourceReadResponse{}, err
		}
		if models == nil {
			models = []settingsRPCModel{}
		}
		raw, err := json.MarshalIndent(map[string]any{"models": models}, "", "  ")
		if err != nil {
			return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal models catalog failed")
		}
		return pluginapi.ResourceReadResponse{
			URI:      uri,
			MimeType: "application/json",
			Text:     string(raw),
		}, nil
	}
	if rest == "" || rest == "roles" {
		roles := s.allRoles(ctx, targetHost, "", req.SessionID, cwd)
		raw, _ := json.MarshalIndent(roles, "", "  ")
		return pluginapi.ResourceReadResponse{
			URI:      uri,
			MimeType: "application/json",
			Text:     string(raw),
		}, nil
	}
	if strings.HasPrefix(rest, "roles/") {
		roleName := strings.TrimPrefix(rest, "roles/")
		role, found := s.resolveRole(ctx, targetHost, "", req.SessionID, cwd, roleName)
		if !found {
			return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("subagent role %q not found", roleName))
		}
		raw, _ := json.MarshalIndent(role, "", "  ")
		return pluginapi.ResourceReadResponse{
			URI:      uri,
			MimeType: "application/json",
			Text:     string(raw),
		}, nil
	}

	// 支持 agent://<taskId>[/<field.path>]；若未命中任务再兜底查询角色定义 agent://<roleName>。
	head, subPath, _ := strings.Cut(rest, "/")
	if task, found := s.lookupTaskByRef(ctx, targetHost, req.SessionID, head); found {
		return buildTaskResourceResponse(uri, task, subPath)
	}
	if subPath == "" {
		if role, found := s.resolveRole(ctx, targetHost, "", req.SessionID, cwd, head); found {
			raw, _ := json.MarshalIndent(role, "", "  ")
			return pluginapi.ResourceReadResponse{
				URI:      uri,
				MimeType: "application/json",
				Text:     string(raw),
			}, nil
		}
	}
	return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("agent resource %q not found", uri))
}

func buildTaskResourceResponse(uri string, task pluginapi.CollabTaskSnapshot, subPath string) (pluginapi.ResourceReadResponse, error) {
	if strings.TrimSpace(subPath) != "" {
		if len(bytes.TrimSpace(task.Yielded)) == 0 {
			return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("task %q has no structured yield payload", task.ID))
		}
		val, ok, err := LookupDotPath(task.Yielded, subPath)
		if err != nil {
			return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
		}
		if !ok {
			return pluginapi.ResourceReadResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("path %q not found in task %q output", subPath, task.ID))
		}
		return pluginapi.ResourceReadResponse{
			URI:      uri,
			MimeType: "application/json",
			Text:     string(val),
		}, nil
	}

	if len(bytes.TrimSpace(task.Yielded)) > 0 {
		var pretty bytes.Buffer
		if json.Indent(&pretty, task.Yielded, "", "  ") == nil {
			return pluginapi.ResourceReadResponse{
				URI:      uri,
				MimeType: "application/json",
				Text:     pretty.String(),
			}, nil
		}
	}
	if text := strings.TrimSpace(task.ResultText); text != "" {
		return pluginapi.ResourceReadResponse{
			URI:      uri,
			MimeType: "text/plain",
			Text:     text,
		}, nil
	}
	raw, _ := json.MarshalIndent(task, "", "  ")
	return pluginapi.ResourceReadResponse{
		URI:      uri,
		MimeType: "application/json",
		Text:     string(raw),
	}, nil
}

func (s *subagentsService) pendingSummary(ctx context.Context, host *pluginsdk.Host, parentSessionID string) (int, string) {
	pid := strings.TrimSpace(parentSessionID)
	if pid == "" {
		return 0, ""
	}
	tasks := s.listTasksForSession(ctx, host, pid)
	var parts []string
	for _, t := range tasks {
		if t.State.IsActive() {
			parts = append(parts, fmt.Sprintf("@%s(%s)", firstNonEmpty(t.Agent, "agent"), t.ID))
		}
	}
	if len(parts) > 0 {
		return len(parts), strings.Join(parts, ", ")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tid := range s.runningByPar[pid] {
		if run := s.runsByTask[tid]; run != nil {
			parts = append(parts, fmt.Sprintf("@%s(%s)", run.Role.Name, tid))
		}
	}
	for _, q := range s.queueByPar[pid] {
		parts = append(parts, fmt.Sprintf("@%s(%s,queued)", q.Role.Name, q.TaskID))
	}
	slices.Sort(parts)
	return len(parts), strings.Join(parts, ", ")
}
