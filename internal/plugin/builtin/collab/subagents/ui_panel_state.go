// ui_panel_state.go 构建右侧子智能体面板的实时状态快照（panelPayload / ChildSessionViewState）与任务选中策略。
package subagents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type panelPayload struct {
	pluginapi.ChildSessionViewState
	Tasks        []pluginapi.CollabTaskSnapshot `json:"tasks,omitempty"`
	Resumable    bool                           `json:"resumable,omitempty"`
	ResumedCount int                            `json:"resumedCount,omitempty"`
	StopReason   string                         `json:"stopReason,omitempty"`
	Incomplete   bool                           `json:"incomplete,omitempty"`
	FinishedAt   int64                          `json:"finishedAt,omitempty"`
}

func (s *subagentsService) publishPanel(ctx context.Context, host *pluginsdk.Host, panel mountedPanel) error {
	if host == nil {
		return nil
	}
	parentID := strings.TrimSpace(panel.SessionID)
	tasks := s.listTasksForSession(ctx, host, parentID)
	payload := s.buildPanelPayload(ctx, host, parentID, tasks)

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

func (s *subagentsService) buildPanelPayload(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	tasks []pluginapi.CollabTaskSnapshot,
) panelPayload {
	state := s.buildChildSessionViewState(ctx, host, parentID, tasks)
	out := panelPayload{
		ChildSessionViewState: state,
		Tasks:                 tasks,
	}
	if len(tasks) > 0 {
		sel := s.pickSelectedTask(parentID, tasks)
		out.Resumable = sel.Resumable
		out.ResumedCount = sel.ResumedCount
		out.StopReason = sel.StopReason
		out.Incomplete = sel.State == pluginapi.CollabTaskStateStopped || sel.State == pluginapi.CollabTaskStateFailed
		out.FinishedAt = sel.FinishedAt
	}
	return out
}

func (s *subagentsService) buildChildSessionViewState(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	tasks []pluginapi.CollabTaskSnapshot,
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

	sel := s.pickSelectedTask(parentID, tasks)
	tabs := make([]pluginapi.ChildSessionTabItem, 0, len(tasks))
	for _, t := range tasks {
		_, tone := txt.stateAppearance(t.State)
		tabs = append(tabs, pluginapi.ChildSessionTabItem{
			ID:        t.ID,
			SessionID: t.ChildSessionID,
			TaskID:    t.ID,
			Title:     firstNonEmpty(t.Description, "@"+t.Agent, t.ID),
			Subtitle:  "@" + firstNonEmpty(t.Agent, "agent"),
			Icon:      "bot",
			State:     t.State,
			Tone:      string(tone),
		})
	}

	stateLabel, stateTone := txt.stateAppearance(sel.State)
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
		base.ClaimApprovals = true
		base.ClaimOwner = PanelSlotID
	}

	base.TaskID = sel.ID
	base.Title = firstNonEmpty(sel.Description, "@"+sel.Agent, sel.ID)
	base.Subtitle = "@" + firstNonEmpty(sel.Agent, "agent")
	base.State = sel.State
	base.MascotState = mascotStateForTask(sel.State)
	base.Tabs = tabs
	base.ActiveTabID = sel.ID
	base.SelectTabActionID = "select_task"
	base.Badges = badges
	base.Prompt = sel.Prompt
	base.CurrentActivity = sel.CurrentActivity
	base.ActivityLog = slices.Clone(sel.ActivityLog)
	base.ResultText = firstNonEmpty(sel.ResultText, BuildReportCopyText(sel))
	base.ErrorText = sel.Error
	base.Yielded = append(json.RawMessage(nil), sel.Yielded...)
	base.YieldWarnings = slices.Clone(sel.YieldWarnings)
	if sel.State.IsActive() {
		base.HeaderActions = []pluginapi.ChildSessionAction{{
			ID:    "stop_task:" + sel.ID,
			Label: txt.stopTask,
			Icon:  "square",
			Tone:  "danger",
		}}
	}
	return base
}

func (s *subagentsService) pickSelectedTask(parentID string, tasks []pluginapi.CollabTaskSnapshot) pluginapi.CollabTaskSnapshot {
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

func mascotStateForTask(st pluginapi.CollabTaskState) string {
	switch st {
	case pluginapi.CollabTaskStateQueued, pluginapi.CollabTaskStateRunning:
		return "working"
	case pluginapi.CollabTaskStateDone:
		return "done"
	case pluginapi.CollabTaskStateFailed:
		return "error"
	default:
		return "idle"
	}
}
