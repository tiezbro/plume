// ui_cards.go 实现 task 工具业务详情卡片载荷（card.updated）、开始页任务摘要项（start_pane_item）
// 以及宿主协作任务账本查询与 UI 展示文本规范化辅助。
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

// TaskToolDetails 写入 task 工具的 ToolResult.Details 与 tool_card 的 card.updated 事件载荷。
type TaskToolDetails struct {
	TaskID          string                     `json:"taskId"`
	ParentSessionID string                     `json:"parentSessionId,omitempty"`
	SessionID       string                     `json:"sessionId,omitempty"`
	ChildSessionID  string                     `json:"childSessionId,omitempty"`
	ToolCallID      string                     `json:"toolCallId,omitempty"`
	Agent           string                     `json:"agent"`
	Description     string                     `json:"description,omitempty"`
	Prompt          string                     `json:"prompt,omitempty"`
	State           string                     `json:"state"`
	Origin          pluginapi.CollabTaskOrigin `json:"origin,omitempty"`
	Provider        string                     `json:"provider,omitempty"`
	Model           string                     `json:"model,omitempty"`
	CurrentActivity string                     `json:"currentActivity,omitempty"`
	ResultText      string                     `json:"resultText,omitempty"`
	Error           string                     `json:"error,omitempty"`
	ToolCallCount   int                        `json:"toolCallCount,omitempty"`
	WaitingApproval bool                       `json:"waitingApproval,omitempty"`
	RoleSlot        int                        `json:"roleSlot,omitempty"`
}

func (s *subagentsService) buildTaskToolResult(_ *pluginsdk.Host, snap pluginapi.CollabTaskSnapshot, content string) pluginapi.ToolResult {
	details := buildTaskDetails(snap)
	details.RoleSlot = s.cachedTaskRoleSlot(snap.ParentSessionID, snap.ID, snap.Agent)
	rawDetails, _ := json.Marshal(details)
	return pluginapi.ToolResult{
		Content: content,
		Summary: fmt.Sprintf("@%s · %s", firstNonEmpty(snap.Agent, "agent"), firstNonEmpty(snap.Description, snap.ID)),
		Details: rawDetails,
	}
}

func (s *subagentsService) cachedTaskRoleSlot(parentID, taskID, agent string) int {
	pid := strings.TrimSpace(parentID)
	s.mu.Lock()
	var list []pluginapi.CollabTaskSnapshot
	for _, t := range s.taskSnapshot {
		if pid == "" || t.ParentSessionID == pid {
			list = append(list, t)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(list, func(a, b pluginapi.CollabTaskSnapshot) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt < b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return computeTaskRoleSlot(list, taskID, agent)
}

func buildTaskDetails(snap pluginapi.CollabTaskSnapshot) TaskToolDetails {
	return TaskToolDetails{
		TaskID:          snap.ID,
		ParentSessionID: snap.ParentSessionID,
		SessionID:       snap.ChildSessionID,
		ChildSessionID:  snap.ChildSessionID,
		ToolCallID:      snap.ToolCallID,
		Agent:           snap.Agent,
		Description:     snap.Description,
		Prompt:          snap.Prompt,
		State:           string(snap.State),
		Origin:          snap.Origin,
		Provider:        snap.Provider,
		Model:           snap.Model,
		CurrentActivity: snap.CurrentActivity,
		ResultText:      firstNonEmpty(snap.ResultText, BuildReportCopyText(snap)),
		Error:           strings.TrimSpace(snap.Error),
		ToolCallCount:   snap.ToolCallCount,
	}
}

func (s *subagentsService) listTasksForSession(ctx context.Context, host *pluginsdk.Host, parentSessionID string) []pluginapi.CollabTaskSnapshot {
	pid := strings.TrimSpace(parentSessionID)
	if host != nil {
		req := pluginapi.SubsessionListTasksRequest{ParentSessionID: pid}
		if pid == "" {
			req.IncludeAll = true
		}
		if resp, err := host.Subsessions().ListTasks(ctx, req); err == nil {
			out := make([]pluginapi.CollabTaskSnapshot, 0, len(resp.Tasks))
			for _, t := range resp.Tasks {
				if isSubagentLedgerTask(t) {
					out = append(out, t)
					s.cacheTaskSnapshot(t)
				}
			}
			return out
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]pluginapi.CollabTaskSnapshot, 0, len(s.taskSnapshot))
	for _, t := range s.taskSnapshot {
		if pid != "" && t.ParentSessionID != pid {
			continue
		}
		if isSubagentLedgerTask(t) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b pluginapi.CollabTaskSnapshot) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt < b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func isSubagentLedgerTask(t pluginapi.CollabTaskSnapshot) bool {
	if t.Origin == pluginapi.CollabTaskOriginSideChat || t.Origin == pluginapi.CollabTaskOriginSpawn {
		return false
	}
	if t.Owner != "" && t.Owner != PluginID && !t.IsProviderNative() {
		return false
	}
	return true
}

func (s *subagentsService) lookupTaskByRef(ctx context.Context, host *pluginsdk.Host, parentSessionID, ref string) (pluginapi.CollabTaskSnapshot, bool) {
	q := strings.TrimSpace(ref)
	if q == "" {
		return pluginapi.CollabTaskSnapshot{}, false
	}
	if host != nil {
		if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{
			TaskID:          q,
			ParentSessionID: strings.TrimSpace(parentSessionID),
			Query:           q,
		}); err == nil && resp.Found && resp.Task != nil {
			s.cacheTaskSnapshot(*resp.Task)
			return *resp.Task, true
		}
	}

	s.mu.Lock()
	if snap, ok := s.taskSnapshot[q]; ok {
		s.mu.Unlock()
		return snap, true
	}
	for _, snap := range s.taskSnapshot {
		if snap.ChildSessionID == q || snap.ToolCallID == q {
			s.mu.Unlock()
			return snap, true
		}
	}
	s.mu.Unlock()

	for _, t := range s.listTasksForSession(ctx, host, parentSessionID) {
		if t.ID == q || t.ChildSessionID == q || t.ToolCallID == q {
			return t, true
		}
	}
	return pluginapi.CollabTaskSnapshot{}, false
}

// isChildSession 判断给定会话是否为子会话（含本插件子智能体及侧聊等其他非顶层会话），
// 用于在 session.opened 中避免将单实例右侧面板误重绑到子会话。所有宿主能力查询均在锁外执行。
func (s *subagentsService) isChildSession(ctx context.Context, host *pluginsdk.Host, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	s.mu.Lock()
	if s.runBySession[sid] != nil {
		s.mu.Unlock()
		return true
	}
	for _, snap := range s.taskSnapshot {
		if snap.ChildSessionID == sid {
			s.mu.Unlock()
			return true
		}
	}
	s.mu.Unlock()

	if host == nil {
		return false
	}
	if resp, err := host.Subsessions().GetTask(ctx, pluginapi.SubsessionGetTaskRequest{ChildSessionID: sid}); err == nil && resp.Found && resp.Task != nil {
		return true
	}
	rawReq, err := json.Marshal(map[string]string{"sessionId": sid})
	if err != nil {
		return false
	}
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "get", "", sid, rawReq)
	if err != nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return false
	}
	var env struct {
		Session struct {
			ParentID        string `json:"parentId"`
			ParentSessionID string `json:"parentSessionId"`
			Owner           string `json:"owner"`
			Kind            string `json:"kind"`
			IsTopLevel      *bool  `json:"isTopLevel"`
		} `json:"session"`
	}
	if json.Unmarshal(res.Data, &env) != nil {
		return false
	}
	sess := env.Session
	if strings.TrimSpace(sess.ParentID) != "" || strings.TrimSpace(sess.ParentSessionID) != "" || strings.TrimSpace(sess.Owner) != "" {
		return true
	}
	if sess.IsTopLevel != nil && !*sess.IsTopLevel {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(sess.Kind)) {
	case "child", "subsession", "subagent", "sidechat":
		return true
	}
	return false
}

func (s *subagentsService) publishStartPaneItems(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil || strings.TrimSpace(parentSessionID) == "" {
		return
	}
	tasks := s.listTasksForSession(ctx, host, parentSessionID)
	txt := textsForLocale(s.currentLocale(host))

	const maxStartItems = 8
	if len(tasks) > maxStartItems {
		tasks = tasks[len(tasks)-maxStartItems:]
	}

	nextIDs := make(map[string]string, len(tasks))
	for idx, t := range tasks {
		safeID := sanitizeUIID(t.ID)
		itemID := "sub_" + safeID
		actionID := "select_" + safeID
		stateLabel, stateTone := txt.stateAppearance(t.State)
		title := truncateRunes(sanitizeSingleLine(firstNonEmpty(t.Description, "@"+t.Agent, t.ID)), 80)
		item := uischema.StartPaneItem{
			ID:           itemID,
			Kind:         "subagent",
			Title:        title,
			Subtitle:     truncateRunes(sanitizeSingleLine("@"+firstNonEmpty(t.Agent, "agent")), 120),
			Badge:        truncateRunes(sanitizeSingleLine(stateLabel), 40),
			Icon:         "bot",
			Tone:         stateTone,
			TargetSlotID: PanelSlotID,
			SessionID:    parentSessionID,
			ActionID:     actionID,
			Order:        pluginPriority + idx,
			UpdatedAt:    maxInt64(t.UpdatedAt, 0),
		}
		nextIDs[itemID] = title

		surfaceKey := "session:" + parentSessionID + ":" + itemID
		s.publishMu.Lock()
		rev := s.nextRev(surfaceKey)
		_ = host.PublishStartPaneItem(ctx, rev, item)
		s.publishMu.Unlock()
	}

	s.mu.Lock()
	prev := s.startItems[parentSessionID]
	s.startItems[parentSessionID] = nextIDs
	s.mu.Unlock()

	for staleID, staleTitle := range prev {
		if _, kept := nextIDs[staleID]; !kept {
			s.publishDisabledStartPaneItem(ctx, host, parentSessionID, staleID, staleTitle)
		}
	}
}

func (s *subagentsService) clearSessionStartPaneItems(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil || strings.TrimSpace(parentSessionID) == "" {
		return
	}
	s.mu.Lock()
	prev := s.startItems[parentSessionID]
	delete(s.startItems, parentSessionID)
	s.mu.Unlock()
	for itemID, title := range prev {
		s.publishDisabledStartPaneItem(ctx, host, parentSessionID, itemID, title)
	}
}

func (s *subagentsService) publishDisabledStartPaneItem(ctx context.Context, host *pluginsdk.Host, sessionID, itemID, title string) {
	item := &uischema.StartPaneItem{
		ID:        itemID,
		Kind:      "subagent",
		Title:     firstNonEmpty(title, itemID),
		Icon:      "bot",
		SessionID: sessionID,
	}
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            itemID,
		Title:         item.Title,
		Icon:          "bot",
		Disabled:      true,
		StartPaneItem: item,
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return
	}
	surfaceKey := "session:" + sessionID + ":" + itemID
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(surfaceKey)
	_ = host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceKey,
		SlotID:    string(uischema.SlotStartPaneItem),
		Revision:  rev,
		Document:  rawDoc,
	})
}

func (s *subagentsService) refreshAllToolCards(ctx context.Context, host *pluginsdk.Host) {
	s.refreshToolCardsForParent(ctx, host, "")
}

func (s *subagentsService) refreshToolCardsForParent(ctx context.Context, host *pluginsdk.Host, parentSessionID string) {
	if host == nil {
		return
	}
	s.mu.Lock()
	cards := make([]mountedToolCard, 0, len(s.mountedCards))
	for _, c := range s.mountedCards {
		if parentSessionID == "" || c.SessionID == "" || c.SessionID == parentSessionID {
			cards = append(cards, c)
		}
	}
	s.mu.Unlock()
	for _, c := range cards {
		_ = s.publishToolCard(ctx, host, c)
	}
}

func (s *subagentsService) publishToolCard(ctx context.Context, host *pluginsdk.Host, card mountedToolCard) error {
	if host == nil {
		return nil
	}
	ref := firstNonEmpty(card.TaskID, card.ToolCallID)
	snap, found := s.lookupTaskByRef(ctx, host, card.SessionID, ref)
	if !found {
		snap = pluginapi.CollabTaskSnapshot{
			ID:              firstNonEmpty(card.TaskID, card.SurfaceID),
			ParentSessionID: card.SessionID,
			ToolCallID:      card.ToolCallID,
			Agent:           firstNonEmpty(card.Role, "general"),
			Description:     card.Desc,
			State:           pluginapi.CollabTaskStateRunning,
		}
	}
	det := buildTaskDetails(snap)
	if snap.State.IsActive() && !snap.IsProviderNative() && strings.TrimSpace(snap.ChildSessionID) != "" {
		if appr, ok := s.queryChildPendingApproval(ctx, host, snap.ChildSessionID); ok && appr.Waiting {
			det.WaitingApproval = true
		}
	}
	if parentID := firstNonEmpty(snap.ParentSessionID, card.SessionID); parentID != "" && snap.ID != "" {
		det.RoleSlot = computeTaskRoleSlot(s.listTasksForSession(ctx, host, parentID), snap.ID, snap.Agent)
	}
	raw, err := json.Marshal(det)
	if err != nil {
		return err
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	rev := s.nextRev(card.SurfaceID)
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: card.SurfaceID,
		SlotID:    firstNonEmpty(card.SlotID, ToolCardSlotID),
		MountSeq:  card.MountSeq,
		Revision:  rev,
		Event:     cardUpdatedEvt,
		Payload:   raw,
	})
}

func parseMountedToolCard(req pluginapi.UIMountRequest) mountedToolCard {
	card := mountedToolCard{
		SurfaceID: req.SurfaceID,
		SlotID:    firstNonEmpty(req.SlotID, ToolCardSlotID),
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
	}
	if raw := bytes.TrimSpace(req.Context); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		var env struct {
			TaskID      string          `json:"taskId"`
			ToolCallID  string          `json:"toolCallId"`
			CallID      string          `json:"callId"`
			Agent       string          `json:"agent"`
			Description string          `json:"description"`
			Details     json.RawMessage `json:"details"`
		}
		if json.Unmarshal(raw, &env) == nil {
			card.TaskID = strings.TrimSpace(env.TaskID)
			card.ToolCallID = firstNonEmpty(env.ToolCallID, env.CallID)
			card.Role = strings.TrimSpace(env.Agent)
			card.Desc = strings.TrimSpace(env.Description)
			if len(bytes.TrimSpace(env.Details)) > 0 {
				var det TaskToolDetails
				if json.Unmarshal(env.Details, &det) == nil {
					card.TaskID = firstNonEmpty(card.TaskID, det.TaskID)
					card.Role = firstNonEmpty(card.Role, det.Agent)
					card.Desc = firstNonEmpty(card.Desc, det.Description)
				}
			}
		}
	}
	return card
}

func sanitizeUIID(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "_-")
	if s == "" {
		s = "item"
	}
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

func sanitizeSingleLine(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(s)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
