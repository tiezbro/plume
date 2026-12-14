// ui_slots.go 实现会话环境区子智能体分区（UISlotEnvironmentSection，Order=20）、
// 子智能体投递行（UISlotAgentDelivery）状态载荷与 Cmd+K 快速命令（切换面板 / 停止全部活跃任务）。
package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	envActionOpenPrefix = "env_open_"
	envActionStopPrefix = "env_stop_"
)

// SubagentDeliveryEntry 描述对话流投递行中单条子智能体回报的展示元信息。
type SubagentDeliveryEntry struct {
	TaskID      string `json:"taskId"`
	SessionID   string `json:"sessionId,omitempty"`
	Agent       string `json:"agent"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status,omitempty"`
	StopReason  string `json:"stopReason,omitempty"`
}

type mountedDelivery struct {
	SurfaceID     string
	SlotID        string
	SessionID     string
	SourceSession string
	ToolCallID    string
	DeliveryKind  string
	Status        string
	Summary       string
	Details       json.RawMessage
	MountSeq      uint64
}

func buildSubagentCommands(locale string) []pluginapi.CommandDecl {
	txt := textsForLocale(locale)
	return []pluginapi.CommandDecl{
		{
			Name:        CommandTogglePanel,
			Prefix:      "/",
			Title:       txt.cmdToggleTitle,
			Description: txt.cmdToggleDesc,
			Usage:       "/" + CommandTogglePanel,
		},
		{
			Name:        CommandStopAll,
			Prefix:      "/",
			Title:       txt.cmdStopAllTitle,
			Description: txt.cmdStopAllDesc,
			Usage:       "/" + CommandStopAll,
		},
	}
}

func (s *subagentsService) handleCommandList(ctx context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	return buildSubagentCommands(s.currentLocale(s.currentHost(host))), nil
}

func (s *subagentsService) handleTogglePanelCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.currentHost(host)
	txt := textsForLocale(s.currentLocale(targetHost))
	sid := strings.TrimSpace(req.SessionID)

	s.mu.Lock()
	hasOpenPanel := len(s.mountedPanels) > 0
	s.mu.Unlock()

	if hasOpenPanel && targetHost != nil {
		_ = targetHost.HostAction(ctx, uischema.HostAction{
			Kind:   uischema.HostActionClosePanel,
			Target: PanelSlotID,
		})
		return pluginapi.CommandExecResponse{
			Handled: true,
			Output:  txt.cmdPanelToggled,
		}, nil
	}

	data, _ := json.Marshal(map[string]any{
		"panelSlotId": PanelSlotID,
		"sessionId":   sid,
	})
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  txt.cmdPanelToggled,
		Data:    data,
	}, nil
}

func (s *subagentsService) handleStopAllCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.currentHost(host)
	txt := textsForLocale(s.currentLocale(targetHost))
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return pluginapi.CommandExecResponse{Handled: true, Output: txt.cmdNoActiveToStop}, nil
	}

	activeCount, _ := s.pendingSummary(ctx, targetHost, sid)
	if activeCount == 0 {
		return pluginapi.CommandExecResponse{Handled: true, Output: txt.cmdNoActiveToStop}, nil
	}
	s.cancelParentTasks(ctx, targetHost, sid, "stopped_by_command")
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  fmt.Sprintf(txt.cmdStoppedAllFmt, activeCount),
	}, nil
}

func sessionScopedSurfaceID(sid, slotID string) string {
	scoped := "session:" + strings.TrimSpace(sid) + ":" + slotID
	if len(scoped) <= maxOpaqueSurfaceLen && !strings.ContainsAny(scoped, " \t\r\n") {
		return scoped
	}
	return slotID
}

func parseSessionSurface(surfaceID, slotID string) (string, bool) {
	const prefix = "session:"
	suffix := ":" + slotID
	if !strings.HasPrefix(surfaceID, prefix) || !strings.HasSuffix(surfaceID, suffix) {
		return "", false
	}
	sid := strings.TrimSpace(surfaceID[len(prefix) : len(surfaceID)-len(suffix)])
	return sid, sid != ""
}

func (s *subagentsService) publishEnvironmentSection(ctx context.Context, host *pluginsdk.Host, parentSessionID string) error {
	sid := strings.TrimSpace(parentSessionID)
	if host == nil || sid == "" {
		return nil
	}
	tasks := s.listTasksForSession(ctx, host, sid)
	approvals := s.queryPendingApprovals(ctx, host, tasks)
	doc, bindings := buildEnvironmentSectionDocument(s.currentLocale(host), tasks, approvals)
	surfID := sessionScopedSurfaceID(sid, EnvSectionSlotID)

	s.mu.Lock()
	if len(bindings) > 0 {
		s.envBindings[surfID] = bindings
	} else {
		delete(s.envBindings, surfID)
	}
	s.mu.Unlock()

	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(surfID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfID,
		SlotID:    EnvSectionSlotID,
		Revision:  rev,
		Document:  rawDoc,
	})
}

func buildEnvironmentSectionDocument(
	locale string,
	tasks []pluginapi.CollabTaskSnapshot,
	approvals map[string]pendingApprovalSummary,
) (uischema.Document, map[string]string) {
	txt := textsForLocale(locale)
	if len(tasks) == 0 {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotEnvSection,
			ID:            EnvSectionSlotID,
			Title:         txt.envTitle,
			Position:      uischema.EnvPositionAfterTools,
			Priority:      pluginPriority,
			Icon:          "bot",
			Disabled:      true,
		}, nil
	}

	bindings := make(map[string]string, len(tasks)*2)
	rows := make([]uischema.Node, 0, min(len(tasks), 16))
	activeCount := 0
	for _, t := range tasks {
		if t.State.IsActive() {
			activeCount++
		}
	}

	// 活跃任务置前展示，最多呈现 16 条以遵守 UI Schema 节点上限。
	ordered := make([]pluginapi.CollabTaskSnapshot, 0, len(tasks))
	for _, t := range tasks {
		if t.State.IsActive() {
			ordered = append(ordered, t)
		}
	}
	for _, t := range tasks {
		if !t.State.IsActive() {
			ordered = append(ordered, t)
		}
	}

	limit := min(len(ordered), 16)
	for i := range limit {
		t := ordered[i]
		openActID := fmt.Sprintf("%s%d", envActionOpenPrefix, i)
		bindings[openActID] = t.ID

		stateLabel, stateTone := txt.stateAppearance(t.State)
		if approvals[strings.TrimSpace(t.ChildSessionID)].Waiting {
			stateLabel, stateTone = txt.stateWaiting, uischema.ToneInfo
		}
		title := truncateRunes(sanitizeSingleLine(firstNonEmpty(t.Description, "@"+t.Agent, t.ID)), 64)
		rowChildren := []uischema.Node{
			{Kind: uischema.NodeText, Text: fmt.Sprintf("@%s · %s", firstNonEmpty(t.Agent, "agent"), title)},
			{Kind: uischema.NodeBadge, Text: stateLabel, Tone: stateTone},
			{
				Kind:            uischema.NodeButton,
				ID:              openActID,
				Label:           txt.openPanel,
				Icon:            "arrow-up-right",
				Style:           uischema.StyleGhost,
				RequiresGesture: true,
			},
		}
		if t.State.IsActive() && !t.IsProviderNative() {
			stopActID := fmt.Sprintf("%s%d", envActionStopPrefix, i)
			bindings[stopActID] = t.ID
			rowChildren = append(rowChildren, uischema.Node{
				Kind:  uischema.NodeButton,
				ID:    stopActID,
				Label: txt.stopTask,
				Icon:  "square",
				Style: uischema.StyleDanger,
			})
		}
		rows = append(rows, uischema.Node{
			Kind:     uischema.NodeRow,
			Gap:      6,
			Align:    "center",
			Wrap:     true,
			Children: rowChildren,
		})
	}

	badge := fmt.Sprintf("%d", len(tasks))
	if activeCount > 0 {
		badge = fmt.Sprintf("%d/%d", activeCount, len(tasks))
	}
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotEnvSection,
		ID:            EnvSectionSlotID,
		Title:         txt.envTitle,
		Badge:         badge,
		Position:      uischema.EnvPositionAfterTools,
		Priority:      pluginPriority,
		Icon:          "bot",
		Nodes: []uischema.Node{
			{
				Kind:     uischema.NodeStack,
				Gap:      6,
				Children: rows,
			},
		},
	}, bindings
}

func (s *subagentsService) handleEnvAction(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.UIActionRequest,
	actionID, gesture string,
) (bool, error) {
	surfID := strings.TrimSpace(req.SurfaceID)
	s.mu.Lock()
	var taskID string
	if m := s.envBindings[surfID]; m != nil {
		taskID = m[actionID]
	}
	s.mu.Unlock()
	if taskID == "" {
		return false, nil
	}
	parentID := strings.TrimSpace(req.SessionID)
	if parentID == "" {
		if parsed, ok := parseSessionSurface(surfID, EnvSectionSlotID); ok {
			parentID = parsed
		}
	}
	task, found := s.lookupTaskByRef(ctx, host, parentID, taskID)
	if !found {
		return true, nil
	}
	effParent := firstNonEmpty(task.ParentSessionID, parentID)
	switch {
	case strings.HasPrefix(actionID, envActionStopPrefix):
		_, err := s.stopTask(ctx, host, effParent, task, "stopped_from_env")
		return true, err
	case strings.HasPrefix(actionID, envActionOpenPrefix):
		s.selectTaskAndRebindPanels(effParent, task.ID)
		s.refreshPanelsForParent(ctx, host, effParent)
		if host != nil && strings.TrimSpace(gesture) != "" {
			_ = host.HostAction(ctx, uischema.HostAction{
				Kind:         uischema.HostActionOpenPanel,
				Target:       PanelSlotID,
				GestureToken: strings.TrimSpace(gesture),
			})
		}
		return true, nil
	default:
		return false, nil
	}
}

func parseMountedDelivery(req pluginapi.UIMountRequest) mountedDelivery {
	deliv := mountedDelivery{
		SurfaceID: req.SurfaceID,
		SlotID:    firstNonEmpty(req.SlotID, DeliverySlotID),
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
	}
	if raw := bytes.TrimSpace(req.Context); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		var env struct {
			SessionID     string          `json:"sessionId"`
			SourceSession string          `json:"sourceSession"`
			ToolCallID    string          `json:"toolCallId"`
			DeliveryKind  string          `json:"deliveryKind"`
			Status        string          `json:"status"`
			Summary       string          `json:"summary"`
			Details       json.RawMessage `json:"details"`
		}
		if json.Unmarshal(raw, &env) == nil {
			deliv.SessionID = firstNonEmpty(deliv.SessionID, env.SessionID)
			deliv.SourceSession = strings.TrimSpace(env.SourceSession)
			deliv.ToolCallID = strings.TrimSpace(env.ToolCallID)
			deliv.DeliveryKind = strings.TrimSpace(env.DeliveryKind)
			deliv.Status = strings.TrimSpace(env.Status)
			deliv.Summary = strings.TrimSpace(env.Summary)
			deliv.Details = append(json.RawMessage(nil), env.Details...)
		}
	}
	return deliv
}

// ParseSubagentDeliveryEntries 兼容解析批量 reports 数组与单条对象格式的子智能体投递详情。
func ParseSubagentDeliveryEntries(raw json.RawMessage) []SubagentDeliveryEntry {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var batch struct {
		Reports []SubagentDeliveryEntry `json:"reports"`
	}
	if json.Unmarshal(trimmed, &batch) == nil && len(batch.Reports) > 0 {
		return batch.Reports
	}
	var single SubagentDeliveryEntry
	if json.Unmarshal(trimmed, &single) == nil &&
		(single.TaskID != "" || single.Agent != "" || single.SessionID != "" || single.Description != "") {
		return []SubagentDeliveryEntry{single}
	}
	return nil
}

func (s *subagentsService) publishDeliverySurface(ctx context.Context, host *pluginsdk.Host, deliv mountedDelivery) error {
	if host == nil {
		return nil
	}
	entries := ParseSubagentDeliveryEntries(deliv.Details)
	if len(entries) == 0 {
		ref := firstNonEmpty(deliv.ToolCallID, deliv.SourceSession)
		if snap, ok := s.lookupTaskByRef(ctx, host, deliv.SessionID, ref); ok {
			entries = []SubagentDeliveryEntry{{
				TaskID:      snap.ID,
				SessionID:   snap.ChildSessionID,
				Agent:       snap.Agent,
				Description: snap.Description,
				Status:      string(snap.State),
				StopReason:  snap.StopReason,
			}}
		}
	}
	raw, err := json.Marshal(map[string]any{
		"sessionId":    deliv.SessionID,
		"deliveryKind": firstNonEmpty(deliv.DeliveryKind, PluginID),
		"entries":      entries,
	})
	if err != nil {
		return err
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(deliv.SurfaceID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: deliv.SurfaceID,
		SlotID:    firstNonEmpty(deliv.SlotID, DeliverySlotID),
		MountSeq:  deliv.MountSeq,
		Revision:  rev,
		Event:     deliveryUpdatedEvt,
		Payload:   raw,
	})
}

func (s *subagentsService) refreshEnvironmentSections(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil {
		return
	}
	pid := strings.TrimSpace(parentSessionID)
	s.mu.Lock()
	var sids []string
	if pid != "" {
		if s.mountedEnv[pid] {
			sids = append(sids, pid)
		}
	} else {
		for k := range s.mountedEnv {
			sids = append(sids, k)
		}
	}
	s.mu.Unlock()
	for _, sid := range sids {
		_ = s.publishEnvironmentSection(ctx, host, sid)
	}
}

func detachedContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	qCtx, cancel := context.WithTimeout(context.Background(), timeout)
	if parent == nil {
		return qCtx, cancel
	}
	if parent.Err() != nil {
		cancel()
		return qCtx, cancel
	}
	stop := context.AfterFunc(parent, cancel)
	return qCtx, func() {
		stop()
		cancel()
	}
}
