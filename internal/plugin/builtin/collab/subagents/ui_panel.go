// ui_panel.go 实现右侧子智能体面板（NativeViewChildSession，覆盖本地子会话与无 ChildSessionID 的
// provider_native 只读详情）、ui.mount/ui.unmount/ui.action 路由与 subagents.select_task / stop_task RPC。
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

func (s *subagentsService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == SettingsSlotID:
		s.mu.Lock()
		s.settingsMount = true
		s.mu.Unlock()
		return s.publishSettings(ctx, targetHost)

	case req.Kind == pluginapi.UISlotPanel || req.SlotID == PanelSlotID:
		mountTaskID, mountParentID := parsePanelMountContext(req.Context)
		parentID := firstNonEmpty(mountParentID, req.SessionID)
		panel := mountedPanel{
			SurfaceID: req.SurfaceID,
			SlotID:    firstNonEmpty(req.SlotID, PanelSlotID),
			SessionID: parentID,
			MountSeq:  req.MountSeq,
		}
		s.mu.Lock()
		if prev, ok := s.mountedPanels[req.SurfaceID]; ok && req.MountSeq > 0 && prev.MountSeq > req.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedPanels[req.SurfaceID] = panel
		if mountTaskID != "" && parentID != "" {
			s.selectedTasks[parentID] = mountTaskID
		}
		s.mu.Unlock()
		return s.publishPanel(ctx, targetHost, panel)

	case req.Kind == pluginapi.UISlotToolCard || req.SlotID == ToolCardSlotID:
		card := parseMountedToolCard(req)
		s.mu.Lock()
		if prev, ok := s.mountedCards[req.SurfaceID]; ok && req.MountSeq > 0 && prev.MountSeq > req.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedCards[req.SurfaceID] = card
		s.mu.Unlock()
		return s.publishToolCard(ctx, targetHost, card)

	case req.Kind == pluginapi.UISlotStartPaneItem || req.SlotID == StartPaneSlotID:
		s.publishStartPaneItems(ctx, targetHost, strings.TrimSpace(req.SessionID))
		return nil

	default:
		return nil
	}
}

func (s *subagentsService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	if prev, ok := s.mountedPanels[sid]; ok && (body.MountSeq == 0 || body.MountSeq >= prev.MountSeq) {
		delete(s.mountedPanels, sid)
	}
	if prev, ok := s.mountedCards[sid]; ok && (body.MountSeq == 0 || body.MountSeq >= prev.MountSeq) {
		delete(s.mountedCards, sid)
	}
	s.mu.Unlock()
	return nil
}

func (s *subagentsService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := s.currentHost(host)
	switch strings.TrimSpace(req.Method) {
	case "slot.invoke":
		return s.handleSlotInvokeRPC(ctx, targetHost, req)
	case RPCSelectTask:
		return s.handleSelectTaskRPC(ctx, targetHost, req)
	case RPCStopTask:
		return s.handleStopTaskRPC(ctx, targetHost, req)
	case RPCListRoles, RPCSaveRole, RPCDeleteRole, RPCSetChoice, RPCSetDisabled:
		return s.handleSettingsRPC(ctx, targetHost, req)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui rpc method %q", req.Method))
	}
}

func (s *subagentsService) handleSlotInvokeRPC(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SlotID       string          `json:"slotId"`
		SlotKind     string          `json:"slotKind"`
		ActionID     string          `json:"actionId"`
		SessionID    string          `json:"sessionId"`
		GestureToken string          `json:"gestureToken"`
		Payload      json.RawMessage `json:"payload"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid slot.invoke args")
		}
	}
	actionID := strings.TrimSpace(args.ActionID)
	if actionID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "slot.invoke requires actionId")
	}

	var payload struct {
		TaskID          string `json:"taskId"`
		TabID           string `json:"tabId"`
		SessionID       string `json:"sessionId"`
		ParentSessionID string `json:"parentSessionId"`
		GestureToken    string `json:"gestureToken"`
	}
	if len(bytes.TrimSpace(args.Payload)) > 0 && !bytes.Equal(bytes.TrimSpace(args.Payload), []byte("null")) {
		_ = json.Unmarshal(args.Payload, &payload)
	}
	parentID := firstNonEmpty(payload.ParentSessionID, req.SessionID, args.SessionID)
	gesture := firstNonEmpty(args.GestureToken, payload.GestureToken)

	switch {
	case args.SlotID == SettingsSlotID || args.SlotKind == string(pluginapi.UISlotNativeSettings):
		if err := s.handleSettingsAction(ctx, host, pluginapi.UIActionRequest{
			SurfaceID: SettingsSlotID,
			SlotID:    SettingsSlotID,
			ActionID:  actionID,
			SessionID: parentID,
			Payload:   args.Payload,
		}); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeRPCResult(map[string]any{"ok": true, "actionId": actionID})

	case strings.HasPrefix(actionID, "stop_task:"):
		taskID := strings.TrimSpace(strings.TrimPrefix(actionID, "stop_task:"))
		task, found := s.lookupTaskByRef(ctx, host, parentID, firstNonEmpty(taskID, payload.TaskID))
		if !found {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "subagent task not found")
		}
		stopped, err := s.stopTask(ctx, host, firstNonEmpty(task.ParentSessionID, parentID), task, "stopped_from_panel")
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return encodeRPCResult(map[string]any{"ok": true, "actionId": actionID, "taskId": stopped.ID, "state": stopped.State})

	case actionID == "select_task" || strings.HasPrefix(actionID, "select_"):
		ref := firstNonEmpty(payload.TaskID, payload.TabID, payload.SessionID)
		if ref == "" && strings.HasPrefix(actionID, "select_") {
			sanitized := strings.TrimPrefix(actionID, "select_")
			for _, t := range s.listTasksForSession(ctx, host, parentID) {
				if sanitizeUIID(t.ID) == sanitized {
					ref = t.ID
					break
				}
			}
		}
		task, found := s.lookupTaskByRef(ctx, host, parentID, ref)
		if !found {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "subagent task not found")
		}
		effParent := firstNonEmpty(task.ParentSessionID, parentID)
		s.selectTaskAndRebindPanels(effParent, task.ID)
		s.refreshPanelsForParent(ctx, host, effParent)
		if host != nil && gesture != "" && args.SlotKind == string(pluginapi.UISlotStartPaneItem) {
			_ = host.HostAction(ctx, uischema.HostAction{
				Kind:         uischema.HostActionOpenPanel,
				Target:       PanelSlotID,
				GestureToken: gesture,
			})
		}
		return encodeRPCResult(map[string]any{"ok": true, "actionId": actionID, "taskId": task.ID, "parentSessionId": effParent})

	default:
		return encodeRPCResult(map[string]any{"ok": false, "actionId": actionID})
	}
}

func encodeRPCResult(v any) (pluginapi.UIRPCResponse, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func parsePanelMountContext(raw json.RawMessage) (taskID, parentSessionID string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", ""
	}
	var env struct {
		TaskID          string `json:"taskId"`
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
	return firstNonEmpty(env.TaskID, env.Payload.TaskID), firstNonEmpty(env.ParentSessionID, env.Payload.ParentSessionID, env.SessionID)
}

func (s *subagentsService) handleSelectTaskRPC(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		TaskID          string `json:"taskId"`
		SessionID       string `json:"sessionId"`
		ChildSessionID  string `json:"childSessionId"`
		ToolCallID      string `json:"toolCallId"`
		Role            string `json:"role"`
		Agent           string `json:"agent"`
		ParentSessionID string `json:"parentSessionId"`
		OpenPanel       bool   `json:"openPanel"`
		GestureToken    string `json:"gestureToken"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid subagents.select_task args")
		}
	}

	parentID := firstNonEmpty(args.ParentSessionID, req.SessionID)
	task, found := s.resolveSelectionTask(ctx, host, parentID, args.TaskID, firstNonEmpty(args.ChildSessionID, args.SessionID), args.ToolCallID, firstNonEmpty(args.Role, args.Agent))
	if !found {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "matching subagent task not found")
	}

	effectiveParent := firstNonEmpty(task.ParentSessionID, parentID)
	s.selectTaskAndRebindPanels(effectiveParent, task.ID)

	s.refreshPanelsForParent(ctx, host, effectiveParent)
	if args.OpenPanel && host != nil {
		if tok := strings.TrimSpace(args.GestureToken); tok != "" {
			_ = host.HostAction(ctx, uischema.HostAction{
				Kind:         uischema.HostActionOpenPanel,
				Target:       PanelSlotID,
				GestureToken: tok,
			})
		}
	}

	mode := pluginapi.ChildSessionModeSingle
	if task.IsProviderNative() || strings.TrimSpace(task.ChildSessionID) == "" {
		mode = pluginapi.ChildSessionModeReadOnlyDetail
	}
	encoded, _ := json.Marshal(map[string]any{
		"ok":              true,
		"taskId":          task.ID,
		"parentSessionId": effectiveParent,
		"sessionId":       task.ChildSessionID,
		"mode":            mode,
		"task":            task,
	})
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *subagentsService) handleStopTaskRPC(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		TaskID          string `json:"taskId"`
		ParentSessionID string `json:"parentSessionId"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid subagents.stop_task args")
		}
	}
	parentID := firstNonEmpty(args.ParentSessionID, req.SessionID)
	task, found := s.lookupTaskByRef(ctx, host, parentID, args.TaskID)
	if !found {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "subagent task not found")
	}
	stopped, err := s.stopTask(ctx, host, firstNonEmpty(task.ParentSessionID, parentID), task, "stopped_from_ui")
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	encoded, _ := json.Marshal(map[string]any{"ok": true, "task": stopped})
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *subagentsService) resolveSelectionTask(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, taskID, childSessionID, toolCallID, roleName string,
) (pluginapi.CollabTaskSnapshot, bool) {
	if t := strings.TrimSpace(taskID); t != "" {
		if snap, ok := s.lookupTaskByRef(ctx, host, parentID, t); ok {
			return snap, true
		}
	}
	if cs := strings.TrimSpace(childSessionID); cs != "" {
		if host != nil {
			if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{
				ParentSessionID: parentID,
				ChildSessionID:  cs,
			}); err == nil && resp.Found && resp.Task != nil {
				s.cacheTaskSnapshot(*resp.Task)
				return *resp.Task, true
			}
		}
		if snap, ok := s.lookupTaskByRef(ctx, host, parentID, cs); ok {
			return snap, true
		}
	}
	if cid := strings.TrimSpace(toolCallID); cid != "" {
		if host != nil {
			if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{
				ParentSessionID: parentID,
				ToolCallID:      cid,
			}); err == nil && resp.Found && resp.Task != nil {
				s.cacheTaskSnapshot(*resp.Task)
				return *resp.Task, true
			}
		}
		if snap, ok := s.lookupTaskByRef(ctx, host, parentID, cid); ok {
			return snap, true
		}
	}

	tasks := s.listTasksForSession(ctx, host, parentID)
	wantRole := normalizeRoleName(roleName)
	if wantRole != "" {
		for i := len(tasks) - 1; i >= 0; i-- {
			if normalizeRoleName(tasks[i].Agent) == wantRole {
				return tasks[i], true
			}
		}
	}
	if len(tasks) > 0 {
		return tasks[len(tasks)-1], true
	}
	return pluginapi.CollabTaskSnapshot{}, false
}

func (s *subagentsService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)

	if req.SlotID == SettingsSlotID || req.SlotID == string(uischema.SlotNativeSettings) || req.SurfaceID == SettingsSlotID {
		return s.handleSettingsAction(ctx, targetHost, req)
	}

	actionID := strings.TrimSpace(req.ActionID)
	parentID := strings.TrimSpace(req.SessionID)
	switch {
	case strings.HasPrefix(actionID, "stop_task:"):
		taskID := strings.TrimPrefix(actionID, "stop_task:")
		if task, ok := s.lookupTaskByRef(ctx, targetHost, parentID, taskID); ok {
			_, err := s.stopTask(ctx, targetHost, firstNonEmpty(task.ParentSessionID, parentID), task, "stopped_from_panel")
			return err
		}
	case actionID == "select_task" || strings.HasPrefix(actionID, "select_"):
		var body struct {
			TaskID       string `json:"taskId"`
			TabID        string `json:"tabId"`
			GestureToken string `json:"gestureToken"`
		}
		if len(bytes.TrimSpace(req.Payload)) > 0 {
			_ = json.Unmarshal(req.Payload, &body)
		}
		ref := firstNonEmpty(body.TaskID, body.TabID)
		if ref == "" && strings.HasPrefix(actionID, "select_") {
			sanitized := strings.TrimPrefix(actionID, "select_")
			for _, t := range s.listTasksForSession(ctx, targetHost, parentID) {
				if sanitizeUIID(t.ID) == sanitized {
					ref = t.ID
					break
				}
			}
		}
		if ref != "" {
			if task, ok := s.lookupTaskByRef(ctx, targetHost, parentID, ref); ok {
				effParent := firstNonEmpty(task.ParentSessionID, parentID)
				s.selectTaskAndRebindPanels(effParent, task.ID)
				s.refreshPanelsForParent(ctx, targetHost, effParent)
				if targetHost != nil && strings.TrimSpace(body.GestureToken) != "" {
					_ = targetHost.HostAction(ctx, uischema.HostAction{
						Kind:         uischema.HostActionOpenPanel,
						Target:       PanelSlotID,
						GestureToken: strings.TrimSpace(body.GestureToken),
					})
				}
			}
		}
	}
	return nil
}

func (s *subagentsService) refreshSessionSurfaces(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil || strings.TrimSpace(parentSessionID) == "" {
		return
	}
	s.refreshPanelsForParent(ctx, host, parentSessionID)
	s.publishStartPaneItems(ctx, host, parentSessionID)
	s.refreshToolCardsForParent(ctx, host, parentSessionID)
}

func (s *subagentsService) refreshAllPanels(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	s.mu.Lock()
	panels := make([]mountedPanel, 0, len(s.mountedPanels))
	for _, p := range s.mountedPanels {
		panels = append(panels, p)
	}
	s.mu.Unlock()
	for _, p := range panels {
		_ = s.publishPanel(ctx, host, p)
	}
}

// selectTaskAndRebindPanels 将单实例右侧面板重绑到目标主会话，并在指定任务时更新选中任务。
// 因为 ext:plume.subagents:subagents 共享固定 surfaceID 且切会话时不重发 ui.mount，必须先更新 p.SessionID 再刷新面板。
func (s *subagentsService) selectTaskAndRebindPanels(parentID, taskID string) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return
	}
	s.mu.Lock()
	if tid := strings.TrimSpace(taskID); tid != "" {
		s.selectedTasks[pid] = tid
	}
	for surfID, p := range s.mountedPanels {
		p.SessionID = pid
		s.mountedPanels[surfID] = p
	}
	s.mu.Unlock()
}

func (s *subagentsService) refreshPanelsForParent(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil {
		return
	}
	s.mu.Lock()
	panels := make([]mountedPanel, 0, len(s.mountedPanels))
	for _, p := range s.mountedPanels {
		if parentSessionID == "" || p.SessionID == "" || p.SessionID == parentSessionID {
			panels = append(panels, p)
		}
	}
	s.mu.Unlock()
	for _, p := range panels {
		_ = s.publishPanel(ctx, host, p)
	}
}

func (s *subagentsService) publishPanel(ctx context.Context, host *pluginsdk.Host, panel mountedPanel) error {
	if host == nil {
		return nil
	}
	parentID := strings.TrimSpace(panel.SessionID)
	tasks := s.listTasksForSession(ctx, host, parentID)
	state := s.buildChildSessionViewState(ctx, host, parentID, tasks)

	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(panel.SurfaceID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: panel.SurfaceID,
		SlotID:    firstNonEmpty(panel.SlotID, PanelSlotID),
		Revision:  rev,
		Event:     childSessionEvt,
		Payload:   raw,
	})
}

func (s *subagentsService) buildChildSessionViewState(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
	tasks []pluginapi.CollabTaskSnapshot,
) pluginapi.ChildSessionViewState {
	txt := textsForLocale(s.currentLocale(host))
	base := pluginapi.ChildSessionViewState{
		ViewKind:        pluginapi.NativeViewChildSession,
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
