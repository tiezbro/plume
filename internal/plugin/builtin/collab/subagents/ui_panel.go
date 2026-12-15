// ui_panel.go 实现右侧子智能体面板（覆盖本地子会话与无 ChildSessionID 的
// provider_native 只读详情）、ui.mount/ui.unmount/ui.action 路由与 child_session.state / subagents.select_task / stop_task RPC。
package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
		surfID := firstNonEmpty(req.SurfaceID, SettingsSlotID)
		s.mu.Lock()
		if prev, ok := s.mountedSettings[surfID]; ok && req.MountSeq > 0 && prev.MountSeq > req.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedSettings[surfID] = mountedSettingsSurface{
			SurfaceID: surfID,
			SlotID:    firstNonEmpty(req.SlotID, SettingsSlotID),
			MountSeq:  req.MountSeq,
		}
		s.mu.Unlock()
		return nil

	case req.Kind == pluginapi.UISlotPanel || req.SlotID == PanelSlotID:
		mountTaskID, mountParentID := parsePanelMountContext(req.Context)
		parentID := firstNonEmpty(mountParentID, req.SessionID)
		multiPrefix := "ext:" + PluginID + ":" + PanelSlotID + ":"
		panel := mountedPanel{
			SurfaceID: req.SurfaceID,
			SlotID:    firstNonEmpty(req.SlotID, PanelSlotID),
			SessionID: parentID,
			TaskID:    mountTaskID,
			MultiTab:  strings.HasPrefix(strings.TrimSpace(req.SurfaceID), multiPrefix),
			MountSeq:  req.MountSeq,
		}
		s.mu.Lock()
		if prev, ok := s.mountedPanels[req.SurfaceID]; ok {
			if req.MountSeq > 0 && prev.MountSeq > req.MountSeq {
				s.mu.Unlock()
				return nil
			}
			if panel.TaskID == "" && prev.SessionID == parentID {
				panel.TaskID = prev.TaskID
			}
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

	case req.Kind == pluginapi.UISlotEnvironmentSection || req.SlotID == EnvSectionSlotID:
		sid := strings.TrimSpace(req.SessionID)
		if sid == "" {
			if parsed, ok := parseSessionSurface(req.SurfaceID, EnvSectionSlotID); ok {
				sid = parsed
			}
		}
		if sid != "" {
			s.mu.Lock()
			s.mountedEnv[sid] = true
			s.mu.Unlock()
		}
		return s.publishEnvironmentSection(ctx, targetHost, sid)

	case req.Kind == pluginapi.UISlotAgentDelivery || req.SlotID == DeliverySlotID:
		deliv := parseMountedDelivery(req)
		s.mu.Lock()
		if prev, ok := s.mountedDeliveries[req.SurfaceID]; ok && req.MountSeq > 0 && prev.MountSeq > req.MountSeq {
			s.mu.Unlock()
			return nil
		}
		s.mountedDeliveries[req.SurfaceID] = deliv
		s.mu.Unlock()
		return s.publishDeliverySurface(ctx, targetHost, deliv)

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
	if prev, ok := s.mountedSettings[sid]; ok && (body.MountSeq == 0 || body.MountSeq >= prev.MountSeq) {
		delete(s.mountedSettings, sid)
	}
	if prev, ok := s.mountedDeliveries[sid]; ok && (body.MountSeq == 0 || body.MountSeq >= prev.MountSeq) {
		delete(s.mountedDeliveries, sid)
	}
	delete(s.envBindings, sid)
	if parsedSID, ok := parseSessionSurface(sid, EnvSectionSlotID); ok {
		delete(s.mountedEnv, parsedSID)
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
	case rpcChildSessionState:
		return s.handleChildSessionStateRPC(ctx, targetHost, req)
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

func (s *subagentsService) handleChildSessionStateRPC(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.UIRPCRequest,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SurfaceID string `json:"surfaceId"`
		SessionID string `json:"sessionId"`
		TaskID    string `json:"taskId"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid child_session.state args")
		}
	}
	surfID := firstNonEmpty(args.SurfaceID, req.SurfaceID)
	parentID := firstNonEmpty(args.SessionID, req.SessionID)
	preferredTaskID := strings.TrimSpace(args.TaskID)
	if surfID != "" {
		s.mu.Lock()
		if p, ok := s.mountedPanels[surfID]; ok {
			if parentID == "" {
				parentID = p.SessionID
			}
			if preferredTaskID == "" {
				preferredTaskID = p.TaskID
			} else if p.TaskID != preferredTaskID {
				p.TaskID = preferredTaskID
				s.mountedPanels[surfID] = p
			}
		}
		s.mu.Unlock()
	}
	tasks := s.listTasksForSession(ctx, host, parentID)
	return encodeRPCResult(s.buildPanelPayloadForTask(ctx, host, parentID, preferredTaskID, tasks))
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
	surfID := strings.TrimSpace(req.SurfaceID)
	var targeted *mountedPanel
	if surfID != "" {
		s.mu.Lock()
		if p, ok := s.mountedPanels[surfID]; ok {
			p.SessionID = effectiveParent
			p.TaskID = task.ID
			s.mountedPanels[surfID] = p
			s.selectedTasks[effectiveParent] = task.ID
			cp := p
			targeted = &cp
		}
		s.mu.Unlock()
	}
	if targeted != nil {
		_ = s.publishPanel(ctx, host, *targeted)
	} else {
		s.selectTaskAndRebindPanels(effectiveParent, task.ID)
		s.refreshPanelsForParent(ctx, host, effectiveParent)
	}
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

	actionID := strings.TrimSpace(req.ActionID)
	parentID := strings.TrimSpace(req.SessionID)
	gesture := ""
	if ev, err := pluginsdk.DecodeUIActionEvent(req); err == nil {
		actionID = firstNonEmpty(actionID, ev.ActionID)
		gesture = strings.TrimSpace(ev.GestureToken)
	}
	if handled, err := s.handleEnvAction(ctx, targetHost, req, actionID, gesture); handled {
		return err
	}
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
				if targeted := s.selectTaskForSurface(req.SurfaceID, effParent, task.ID); targeted != nil {
					_ = s.publishPanel(ctx, targetHost, *targeted)
				} else {
					s.selectTaskAndRebindPanels(effParent, task.ID)
					s.refreshPanelsForParent(ctx, targetHost, effParent)
				}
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
	s.refreshEnvironmentSections(ctx, host, parentSessionID)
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

// selectTaskForSurface 在明确指向某个已挂载多标签表面时，仅更新该表面绑定，不扰动兄弟标签。
func (s *subagentsService) selectTaskForSurface(surfaceID, parentID, taskID string) *mountedPanel {
	surfID := strings.TrimSpace(surfaceID)
	if surfID == "" {
		return nil
	}
	pid, tid := strings.TrimSpace(parentID), strings.TrimSpace(taskID)
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.mountedPanels[surfID]
	if !ok {
		return nil
	}
	if pid != "" {
		p.SessionID = pid
		if tid != "" {
			s.selectedTasks[pid] = tid
		}
	}
	if tid != "" {
		p.TaskID = tid
	}
	s.mountedPanels[surfID] = p
	cp := p
	return &cp
}

// selectTaskAndRebindPanels 更新会话选中任务：对单实例或常规面板表面同步重绑会话与任务，
// 对多实例独立标签表面（带 ext:plume.subagents:subagents:<tabID> 前缀）保留既有专属任务绑定，避免跨标签串扰。
func (s *subagentsService) selectTaskAndRebindPanels(parentID, taskID string) {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return
	}
	tid := strings.TrimSpace(taskID)
	s.mu.Lock()
	if tid != "" {
		s.selectedTasks[pid] = tid
	}
	for surfID, p := range s.mountedPanels {
		if !p.MultiTab {
			p.SessionID = pid
			if tid != "" {
				p.TaskID = tid
			}
			s.mountedPanels[surfID] = p
		} else if p.SessionID == "" {
			p.SessionID = pid
			if p.TaskID == "" && tid != "" {
				p.TaskID = tid
			}
			s.mountedPanels[surfID] = p
		}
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
