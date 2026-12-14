// ui_dispatch_publish.go 定义 dispatch_task 确认卡业务详情、派生目标会话枚举及 card.updated 表面推送。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

// DispatchCardAction 描述 dispatch_task 确认卡可供用户触发的动作按钮（排队/插话/立即发送/忽略）。
type DispatchCardAction struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	Tone      string         `json:"tone,omitempty"`
	RPCMethod string         `json:"rpcMethod,omitempty"`
	RPCArgs   map[string]any `json:"rpcArgs,omitempty"`
}

// DispatchPeerInfo 描述 dispatch_task 确认卡去向 #2 可继续投递的未归档顶层派生会话摘要。
type DispatchPeerInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	IsChild  bool   `json:"isChild,omitempty"`
	CallIn   string `json:"callIn,omitempty"`
}

// DispatchCardDetails 序列化写入 dispatch_task 的 ToolResult.Details 与 card.updated 实时业务载荷。
type DispatchCardDetails struct {
	Mode            string               `json:"mode"`
	CallID          string               `json:"callId,omitempty"`
	TaskID          string               `json:"taskId"`
	QueueItemID     string               `json:"queueItemId,omitempty"`
	ParentID        string               `json:"parentId"`
	ChildID         string               `json:"childId"`
	Title           string               `json:"title"`
	Instruction     string               `json:"instruction"`
	Status          string               `json:"status"`
	Destination     string               `json:"destination,omitempty"`
	TargetSessionID string               `json:"targetSessionId,omitempty"`
	TargetTitle     string               `json:"targetTitle,omitempty"`
	ErrorText       string               `json:"errorText,omitempty"`
	Peers           []DispatchPeerInfo   `json:"peers,omitempty"`
	SpawnedSessions []DispatchPeerInfo   `json:"spawnedSessions,omitempty"`
	Actions         []DispatchCardAction `json:"actions,omitempty"`
}

func (s *sideChatService) buildDispatchCardDetailsWithPeers(
	ctx context.Context,
	host *pluginsdk.Host,
	rec dispatchRecord,
) DispatchCardDetails {
	det := buildDispatchCardDetails(s.currentLocale(host), rec)
	if host != nil && rec.ParentID != "" {
		peers := s.listDispatchPeers(ctx, host, rec.ParentID, rec.ChildID)
		if len(peers) > 0 {
			det.Peers = peers
			det.SpawnedSessions = peers
		}
	}
	return det
}

// listDispatchPeers 筛选同父未归档顶层派生会话（排除父会话自身与子会话，按 CallIn 过滤其他侧聊专属派生）。
func (s *sideChatService) listDispatchPeers(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, childID string,
) []DispatchPeerInfo {
	all, err := listAllSessions(ctx, host)
	if err != nil || len(all) == 0 {
		return nil
	}
	s.mu.Lock()
	tracked := append([]string(nil), s.spawnedBySide[childID]...)
	s.mu.Unlock()
	trackedSet := make(map[string]bool, len(tracked))
	for _, id := range tracked {
		trackedSet[id] = true
	}

	seen := make(map[string]bool)
	var out []DispatchPeerInfo
	for _, sm := range all {
		id := strings.TrimSpace(sm.ID)
		if id == "" || id == parentID || seen[id] || sm.Archived || !sm.isTopLevelSession() {
			continue
		}
		callIn := sm.spawnCallIn()
		origin := sm.spawnOriginID()
		inThisSide := trackedSet[id] || (childID != "" && callIn == childID)
		sameParentSpawn := origin == parentID && (callIn == "" || childID == "" || callIn == childID)
		if !inThisSide && !sameParentSpawn {
			continue
		}
		seen[id] = true
		out = append(out, DispatchPeerInfo{
			ID:     id,
			Title:  firstNonEmpty(sm.Title, id),
			CallIn: callIn,
		})
	}
	return out
}

func buildDispatchCardDetails(locale string, rec dispatchRecord) DispatchCardDetails {
	txt := textsForLocale(locale)
	det := DispatchCardDetails{
		Mode:            rec.Mode,
		CallID:          rec.CallID,
		TaskID:          rec.TaskID,
		QueueItemID:     rec.QueueItemID,
		ParentID:        rec.ParentID,
		ChildID:         rec.ChildID,
		Title:           rec.Title,
		Instruction:     rec.Instruction,
		Status:          rec.Status,
		Destination:     rec.Destination,
		TargetSessionID: rec.TargetSessionID,
		TargetTitle:     rec.TargetTitle,
		ErrorText:       rec.ErrorText,
	}

	if rec.Status == "pending" {
		makeArgs := func(act string) map[string]any {
			return map[string]any{
				"action":          act,
				"callId":          rec.CallID,
				"taskId":          rec.TaskID,
				"parentSessionId": rec.ParentID,
				"childSessionId":  rec.ChildID,
			}
		}
		det.Actions = []DispatchCardAction{
			{ID: "enqueue", Label: txt.dispatchActionQueue, Tone: "primary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("enqueue")},
			{ID: "steer", Label: txt.dispatchActionSteer, Tone: "secondary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("steer")},
			{ID: "send", Label: txt.dispatchActionSend, Tone: "secondary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("send")},
			{ID: "dismiss", Label: txt.dispatchActionDrop, Tone: "ghost", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("dismiss")},
		}
	}
	return det
}

func (s *sideChatService) parseMountedDispatchCard(req pluginapi.UIMountRequest) mountedCardState {
	st := mountedCardState{
		SurfaceID: req.SurfaceID,
		SlotID:    firstNonEmpty(req.SlotID, DispatchCardSlotID),
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
	}
	trimmed := bytes.TrimSpace(req.Context)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st
	}
	var env struct {
		CallID  string          `json:"callId"`
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(trimmed, &env) == nil {
		st.CallID = strings.TrimSpace(env.CallID)
		if len(bytes.TrimSpace(env.Details)) > 0 {
			var det DispatchCardDetails
			if json.Unmarshal(env.Details, &det) == nil {
				st.TaskID = strings.TrimSpace(det.TaskID)
				if st.CallID == "" {
					st.CallID = strings.TrimSpace(det.CallID)
				}
			}
		}
	}
	return st
}

func (s *sideChatService) publishDispatchCardSurface(ctx context.Context, host *pluginsdk.Host, st mountedCardState) error {
	if host == nil {
		return nil
	}
	rec, ok := s.findDispatch(st.TaskID, st.CallID)
	if !ok {
		return nil
	}
	det := s.buildDispatchCardDetailsWithPeers(ctx, host, rec)
	raw, err := json.Marshal(det)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[st.SurfaceID]++
	rev := s.revs[st.SurfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: st.SurfaceID,
		SlotID:    st.SlotID,
		MountSeq:  st.MountSeq,
		Revision:  rev,
		Event:     eventCardUpdated,
		Payload:   raw,
	})
}

func (s *sideChatService) refreshMountedCardsForDispatch(ctx context.Context, host *pluginsdk.Host, rec dispatchRecord) {
	if host == nil {
		return
	}
	s.mu.Lock()
	var targets []mountedCardState
	for _, c := range s.mountedCards {
		if (rec.TaskID != "" && c.TaskID == rec.TaskID) || (rec.CallID != "" && c.CallID == rec.CallID) {
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()
	for _, c := range targets {
		_ = s.publishDispatchCardSurface(ctx, host, c)
	}
}
