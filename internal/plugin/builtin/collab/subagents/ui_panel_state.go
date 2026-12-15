// ui_panel_state.go 构建右侧子智能体面板的实时状态快照（panelPayload / ChildSessionViewState）、
// 审批等待态探测与面板标签未读圆点（HostActionSetUnread）同步。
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
	"github.com/wJiaaa/plume/pkg/uischema"
)

type panelPayload struct {
	pluginapi.ChildSessionViewState
	Tasks           []pluginapi.CollabTaskSnapshot `json:"tasks,omitempty"`
	Resumable       bool                           `json:"resumable,omitempty"`
	ResumedCount    int                            `json:"resumedCount,omitempty"`
	StopReason      string                         `json:"stopReason,omitempty"`
	Incomplete      bool                           `json:"incomplete,omitempty"`
	WaitingApproval bool                           `json:"waitingApproval,omitempty"`
	Reconnecting    bool                           `json:"reconnecting,omitempty"`
	FinishedAt      int64                          `json:"finishedAt,omitempty"`
}

type pendingApprovalSummary struct {
	Waiting bool
	Detail  string
}

func (s *subagentsService) publishPanel(ctx context.Context, host *pluginsdk.Host, panel mountedPanel) error {
	if host == nil {
		return nil
	}
	parentID := strings.TrimSpace(panel.SessionID)
	tasks := s.listTasksForSession(ctx, host, parentID)
	approvals := s.queryPendingApprovals(ctx, host, tasks)
	payload := s.buildPanelPayloadWithApprovals(ctx, host, parentID, panel.TaskID, tasks, approvals)

	unread := len(approvals) > 0
	if strings.TrimSpace(panel.TaskID) != "" {
		unread = payload.WaitingApproval
	}
	s.syncPanelUnread(ctx, host, panel.SurfaceID, unread)

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(panel.SurfaceID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: panel.SurfaceID,
		SlotID:    firstNonEmpty(panel.SlotID, PanelSlotID),
		MountSeq:  panel.MountSeq,
		Revision:  rev,
		Event:     childSessionEvt,
		Payload:   raw,
	})
}

func (s *subagentsService) syncPanelUnread(ctx context.Context, host *pluginsdk.Host, surfaceID string, unread bool) {
	if host == nil || strings.TrimSpace(surfaceID) == "" {
		return
	}
	s.mu.Lock()
	cur, ok := s.mountedPanels[surfaceID]
	if !ok {
		s.mu.Unlock()
		return
	}
	needSync := !cur.HasSyncedUnread || cur.LastUnread != unread
	if needSync {
		cur.HasSyncedUnread = true
		cur.LastUnread = unread
		s.mountedPanels[surfaceID] = cur
	}
	s.mu.Unlock()

	if needSync {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:    uischema.HostActionSetUnread,
			Target:  surfaceID,
			Payload: map[string]any{"unread": unread},
		})
	}
}

func (s *subagentsService) queryPendingApprovals(
	ctx context.Context,
	host *pluginsdk.Host,
	tasks []pluginapi.CollabTaskSnapshot,
) map[string]pendingApprovalSummary {
	if host == nil || len(tasks) == 0 {
		return nil
	}
	var out map[string]pendingApprovalSummary
	for _, t := range tasks {
		if !t.State.IsActive() || t.IsProviderNative() {
			continue
		}
		cid := strings.TrimSpace(t.ChildSessionID)
		if cid == "" {
			continue
		}
		if info, ok := s.queryChildPendingApproval(ctx, host, cid); ok && info.Waiting {
			if out == nil {
				out = make(map[string]pendingApprovalSummary)
			}
			out[cid] = info
		}
	}
	return out
}

func (s *subagentsService) queryChildPendingApproval(
	ctx context.Context,
	host *pluginsdk.Host,
	childSessionID string,
) (pendingApprovalSummary, bool) {
	cid := strings.TrimSpace(childSessionID)
	if host == nil || cid == "" {
		return pendingApprovalSummary{}, false
	}
	reqPayload, _ := json.Marshal(map[string]string{"sessionId": cid})
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "approval", "", cid, reqPayload)
	if err != nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return pendingApprovalSummary{}, false
	}
	var env struct {
		Approval json.RawMessage `json:"approval"`
	}
	if json.Unmarshal(res.Data, &env) != nil {
		return pendingApprovalSummary{}, false
	}
	trimmed := bytes.TrimSpace(env.Approval)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return pendingApprovalSummary{}, false
	}
	type apprItem struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		ToolName string `json:"toolName"`
	}
	if trimmed[0] == '[' {
		var list []apprItem
		if json.Unmarshal(trimmed, &list) == nil && len(list) > 0 {
			return pendingApprovalSummary{
				Waiting: true,
				Detail:  firstNonEmpty(list[0].Title, list[0].ToolName),
			}, true
		}
		return pendingApprovalSummary{}, false
	}
	var single apprItem
	if json.Unmarshal(trimmed, &single) == nil && (single.ID != "" || single.Title != "" || single.ToolName != "") {
		return pendingApprovalSummary{
			Waiting: true,
			Detail:  firstNonEmpty(single.Title, single.ToolName),
		}, true
	}
	return pendingApprovalSummary{}, false
}

func (s *subagentsService) buildPanelPayload(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	tasks []pluginapi.CollabTaskSnapshot,
) panelPayload {
	return s.buildPanelPayloadForTask(ctx, host, parentID, "", tasks)
}

func (s *subagentsService) buildPanelPayloadForTask(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, preferredTaskID string,
	tasks []pluginapi.CollabTaskSnapshot,
) panelPayload {
	approvals := s.queryPendingApprovals(ctx, host, tasks)
	return s.buildPanelPayloadWithApprovals(ctx, host, parentID, preferredTaskID, tasks, approvals)
}

func (s *subagentsService) buildPanelPayloadWithApprovals(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, preferredTaskID string,
	tasks []pluginapi.CollabTaskSnapshot,
	approvals map[string]pendingApprovalSummary,
) panelPayload {
	state := s.buildChildSessionViewStateWithApprovals(ctx, host, parentID, preferredTaskID, tasks, approvals)
	out := panelPayload{
		ChildSessionViewState: state,
		Tasks:                 tasks,
	}
	if len(tasks) > 0 {
		sel := s.pickSelectedTask(parentID, preferredTaskID, tasks)
		out.Resumable = sel.Resumable
		out.ResumedCount = sel.ResumedCount
		out.StopReason = sel.StopReason
		out.Incomplete = isIncompleteTask(sel)
		out.FinishedAt = sel.FinishedAt
		if appr, ok := approvals[strings.TrimSpace(sel.ChildSessionID)]; ok && appr.Waiting {
			out.WaitingApproval = true
		}
	}
	return out
}

func isIncompleteTask(t pluginapi.CollabTaskSnapshot) bool {
	if t.State == pluginapi.CollabTaskStateStopped || t.State == pluginapi.CollabTaskStateFailed {
		return true
	}
	reason := strings.ToLower(strings.TrimSpace(t.StopReason))
	return reason != "" && reason != "done" && reason != "completed"
}

func (s *subagentsService) buildChildSessionViewState(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	tasks []pluginapi.CollabTaskSnapshot,
) pluginapi.ChildSessionViewState {
	approvals := s.queryPendingApprovals(ctx, host, tasks)
	return s.buildChildSessionViewStateWithApprovals(ctx, host, parentID, "", tasks, approvals)
}

func (s *subagentsService) buildChildSessionViewStateWithApprovals(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, preferredTaskID string,
	tasks []pluginapi.CollabTaskSnapshot,
	approvals map[string]pendingApprovalSummary,
) pluginapi.ChildSessionViewState {
	txt := textsForLocale(s.currentLocale(host))
	base := pluginapi.ChildSessionViewState{
		Mode:            pluginapi.ChildSessionModeSingle,
		PaneID:          PanelSlotID,
		ParentSessionID: parentID,
		Title:           txt.panelTitle,
		Icon:            "bot",
		UpdatedAtUnixMs: s.nowMs(),
	}
	if len(tasks) == 0 {
		base.ComposerDisabled = true
		base.EmptyTitle = txt.emptyTitle
		base.EmptyDescription = txt.emptyDesc
		return base
	}

	sel := s.pickSelectedTask(parentID, preferredTaskID, tasks)
	selAppr := approvals[strings.TrimSpace(sel.ChildSessionID)]
	tabs := make([]pluginapi.ChildSessionTabItem, 0, len(tasks))
	for _, t := range tasks {
		_, tone := txt.stateAppearance(t.State)
		waiting := approvals[strings.TrimSpace(t.ChildSessionID)].Waiting
		tabs = append(tabs, pluginapi.ChildSessionTabItem{
			ID:              t.ID,
			SessionID:       t.ChildSessionID,
			TaskID:          t.ID,
			Title:           firstNonEmpty(t.Description, "@"+t.Agent, t.ID),
			Subtitle:        "@" + firstNonEmpty(t.Agent, "agent"),
			Icon:            "bot",
			State:           t.State,
			Tone:            string(tone),
			WaitingApproval: waiting,
		})
	}

	stateLabel, stateTone := txt.stateAppearance(sel.State)
	if selAppr.Waiting {
		stateLabel, stateTone = txt.stateWaiting, uischema.ToneInfo
	}
	badges := []pluginapi.ChildSessionBadge{
		{ID: "state", Label: stateLabel, Tone: string(stateTone)},
		{ID: "role", Label: "@" + firstNonEmpty(sel.Agent, "agent"), Tone: "neutral"},
	}
	if role, ok := s.resolveRole(ctx, host, "", parentID, sel.CWD, sel.Agent); ok && isReadOnlyRole(role) {
		badges = append(badges, pluginapi.ChildSessionBadge{ID: "readonly", Label: txt.readOnlyBadge, Tone: "info"})
	}
	if strings.TrimSpace(sel.Model) != "" {
		modelLabel := sel.Model
		if sel.Thinking != "" {
			modelLabel += " · " + sel.Thinking
		}
		badges = append(badges, pluginapi.ChildSessionBadge{ID: "model", Label: modelLabel, Tone: "neutral"})
	}
	if sel.ToolCallCount > 0 {
		badges = append(badges, pluginapi.ChildSessionBadge{ID: "tools", Label: fmt.Sprintf("%d tools", sel.ToolCallCount), Tone: "neutral"})
	}

	isProviderNative := sel.IsProviderNative() || strings.TrimSpace(sel.ChildSessionID) == ""
	if isProviderNative {
		providerLabel := firstNonEmpty(sel.Provider, txt.providerNative)
		badges = append(badges, pluginapi.ChildSessionBadge{ID: "provider", Label: providerLabel, Tone: "info"})
		base.Mode = pluginapi.ChildSessionModeReadOnlyDetail
		base.SessionID = ""
		base.Origin = pluginapi.CollabTaskOriginProviderNative
		base.Provider = sel.Provider
		base.ReadOnly = true
		base.SteerMode = false
		base.ComposerDisabled = true
		base.ReadOnlyModelBadge = true
	} else {
		base.Mode = pluginapi.ChildSessionModeSingle
		base.SessionID = sel.ChildSessionID
		base.Origin = pluginapi.CollabTaskOriginLocal
		base.ReadOnly = false
		base.SteerMode = true
		base.ComposerDisabled = sel.State != pluginapi.CollabTaskStateRunning
		base.Placeholder = txt.steerPlaceholder
		base.ReadOnlyModelBadge = true
		// 子智能体审批必须冒泡到主对话输入框上方，绝不在侧栏认领困住审批卡。
		base.ClaimApprovals = false
		base.ClaimOwner = ""
	}

	curAct := sel.CurrentActivity
	if selAppr.Waiting && selAppr.Detail != "" {
		curAct = txt.stateWaiting + " · " + selAppr.Detail
	}

	base.TaskID = sel.ID
	base.Title = firstNonEmpty(sel.Description, "@"+sel.Agent, sel.ID)
	base.Subtitle = "@" + firstNonEmpty(sel.Agent, "agent")
	base.State = sel.State
	base.MascotState = mascotStateForPanel(sel.State, selAppr.Waiting, curAct)
	base.Tabs = tabs
	base.ActiveTabID = sel.ID
	base.SelectTabActionID = "select_task"
	base.Badges = badges
	base.Prompt = sel.Prompt
	base.CurrentActivity = curAct
	base.ActivityLog = slices.Clone(sel.ActivityLog)
	base.ResultText = firstNonEmpty(sel.ResultText, BuildReportCopyText(sel))
	base.ErrorText = sel.Error
	base.Yielded = append(json.RawMessage(nil), sel.Yielded...)
	base.YieldWarnings = slices.Clone(sel.YieldWarnings)
	// 仅对 Plume 托管的本地子会话渲染停止按钮；外部引擎原生子代理无独立单停控制，避免展示伪停止按钮。
	if sel.State.IsActive() && !isProviderNative {
		base.HeaderActions = []pluginapi.ChildSessionAction{{
			ID:    "stop_task:" + sel.ID,
			Label: txt.stopTask,
			Icon:  "square",
			Tone:  "danger",
		}}
	}
	return base
}

func (s *subagentsService) pickSelectedTask(parentID, preferredTaskID string, tasks []pluginapi.CollabTaskSnapshot) pluginapi.CollabTaskSnapshot {
	if pref := strings.TrimSpace(preferredTaskID); pref != "" {
		for _, t := range tasks {
			if t.ID == pref {
				return t
			}
		}
	}
	s.mu.Lock()
	selectedID := s.selectedTasks[parentID]
	s.mu.Unlock()

	if selectedID != "" {
		for _, t := range tasks {
			if t.ID == selectedID {
				return t
			}
		}
	}
	for i := len(tasks) - 1; i >= 0; i-- {
		if tasks[i].State.IsActive() {
			return tasks[i]
		}
	}
	return tasks[len(tasks)-1]
}

func mascotStateForPanel(st pluginapi.CollabTaskState, waiting bool, liveActivity string) string {
	if waiting {
		return "listening"
	}
	switch st {
	case pluginapi.CollabTaskStateQueued:
		return "listening"
	case pluginapi.CollabTaskStateRunning:
		if strings.TrimSpace(liveActivity) != "" {
			return "writing"
		}
		return "working"
	case pluginapi.CollabTaskStateDone:
		return "done"
	case pluginapi.CollabTaskStateFailed:
		return "error"
	case pluginapi.CollabTaskStateStopped:
		return "stopped"
	default:
		return "idle"
	}
}

func parsePanelMountContext(raw json.RawMessage) (taskID, parentSessionID string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", ""
	}
	var env struct {
		TaskID          string `json:"taskId"`
		TabKey          string `json:"tabKey"`
		ParentSessionID string `json:"parentSessionId"`
		SessionID       string `json:"sessionId"`
		Payload         struct {
			TaskID          string `json:"taskId"`
			ParentSessionID string `json:"parentSessionId"`
		} `json:"payload"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return "", ""
	}
	taskID = firstNonEmpty(env.TaskID, env.Payload.TaskID)
	if taskID == "" {
		taskID = extractTaskIDFromPanelTabKey(env.TabKey)
	}
	return taskID, firstNonEmpty(env.ParentSessionID, env.Payload.ParentSessionID, env.SessionID)
}

func extractTaskIDFromPanelTabKey(tabKey string) string {
	key := strings.TrimSpace(tabKey)
	prefix := "ext:" + PluginID + ":" + PanelSlotID + ":"
	if !strings.HasPrefix(key, prefix) {
		return ""
	}
	suffix := strings.TrimSpace(strings.TrimPrefix(key, prefix))
	if suffix == "" || isAllDigits(suffix) {
		return ""
	}
	return suffix
}

func isAllDigits(raw string) bool {
	if raw == "" {
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	return true
}
