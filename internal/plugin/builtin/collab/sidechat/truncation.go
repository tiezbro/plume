// truncation.go 实现 sidechat.session_truncated UI RPC，分别处理父会话截断（回退阅读水位与清理在途任务）
// 与侧聊子会话截断（标记文件变动提醒重发，并按 removedToolCallIds 精准撤回关联父队列任务与派单记录）。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (s *sideChatService) handleSessionTruncatedRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SessionID          string   `json:"sessionId"`
		ParentSessionID    string   `json:"parentSessionId"`
		ChildSessionID     string   `json:"childSessionId"`
		IsSideChat         bool     `json:"isSideChat"`
		RemovedToolCallIDs []string `json:"removedToolCallIds"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.session_truncated args")
		}
	}

	sid := firstNonEmpty(args.SessionID, req.SessionID)
	childID := strings.TrimSpace(args.ChildSessionID)
	parentID := strings.TrimSpace(args.ParentSessionID)

	isSide := args.IsSideChat || childID != "" || len(args.RemovedToolCallIDs) > 0
	if !isSide && sid != "" {
		s.mu.Lock()
		if tab, ok := s.bindings.tabForSide(sid); ok {
			isSide = true
			childID = sid
			if parentID == "" {
				parentID = tab.ParentID
			}
		}
		s.mu.Unlock()
		if !isSide {
			if meta, err := fetchSessionMeta(ctx, host, sid); err == nil && meta.isSideChatChild(s.ownerID()) {
				isSide = true
				childID = sid
				if parentID == "" {
					parentID = meta.resolvedParentID()
				}
			}
		}
	}

	if isSide {
		if childID == "" {
			childID = sid
		}
		if parentID == "" && childID != "" {
			s.mu.Lock()
			if tab, ok := s.bindings.tabForSide(childID); ok {
				parentID = tab.ParentID
			}
			s.mu.Unlock()
			if parentID == "" {
				if meta, err := fetchSessionMeta(ctx, host, childID); err == nil {
					parentID = meta.resolvedParentID()
				}
			}
		}
		return s.handleSideSessionTruncated(ctx, host, parentID, childID, args.RemovedToolCallIDs)
	}

	if parentID == "" {
		parentID = sid
	}
	if parentID == "" {
		return encodeRPCJSON(map[string]any{"ok": true, "handled": false})
	}
	return s.handleParentSessionTruncated(ctx, host, parentID)
}

func (s *sideChatService) handleSideSessionTruncated(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, childID string,
	removedCallIDs []string,
) (pluginapi.UIRPCResponse, error) {
	removedSet := make(map[string]bool, len(removedCallIDs))
	for _, cid := range removedCallIDs {
		if t := strings.TrimSpace(cid); t != "" {
			removedSet[t] = true
		}
	}

	var matched []dispatchRecord
	s.mu.Lock()
	if parentID != "" && childID != "" {
		s.changes.onSideTruncated(parentID, childID)
	}
	if len(removedSet) > 0 && childID != "" {
		for k, rec := range s.dispatches {
			if rec.ChildID == childID && removedSet[strings.TrimSpace(rec.CallID)] {
				rec.Status = "stopped"
				rec.Dismissed = true
				s.dispatches[k] = rec
				matched = append(matched, rec)
			}
		}
	}
	s.mu.Unlock()

	clearedQueue := 0
	cancelledTasks := 0
	if host != nil {
		for _, rec := range matched {
			targetParent := firstNonEmpty(rec.ParentID, parentID)
			qid := firstNonEmpty(rec.QueueItemID, rec.TaskID)
			if targetParent != "" && qid != "" {
				if cResp, err := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
					ParentSessionID: targetParent,
					SessionID:       targetParent,
					QueueItemID:     qid,
				}); err == nil {
					clearedQueue += cResp.Cleared
				}
			}
			if (rec.LedgerRegistered || rec.Mode == "direct") && strings.TrimSpace(rec.TaskID) != "" {
				if cResp, err := host.Subsessions().CancelTask(ctx, pluginapi.SubsessionCancelTaskRequest{
					TaskID:          strings.TrimSpace(rec.TaskID),
					ParentSessionID: targetParent,
					Reason:          "side_truncated",
					StopSession:     false,
					CancelAll:       false,
				}); err == nil {
					cancelledTasks += cResp.Cancelled
				}
			}
		}
	}

	if parentID != "" {
		_ = s.publishPanelsForParent(ctx, host, parentID)
	}
	for _, rec := range matched {
		s.refreshMountedCardsForDispatch(ctx, host, rec)
	}
	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"isSideChat":      true,
		"parentSessionId": parentID,
		"childSessionId":  childID,
		"cancelledCount":  len(matched),
		"clearedQueue":    clearedQueue,
		"cancelledTasks":  cancelledTasks,
	})
}

func (s *sideChatService) handleParentSessionTruncated(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID string,
) (pluginapi.UIRPCResponse, error) {
	marksUpdated := false
	if host != nil {
		if remaining, err := fetchSessionMessages(ctx, host, parentID); err == nil {
			marksUpdated = s.rewindMarksForParent(parentID, remaining)
			if marksUpdated {
				_ = s.persistMarks(ctx, host)
			}
		}
	}

	var updatedCards []dispatchRecord
	var stoppedTaskIDs []string
	s.mu.Lock()
	for k, rec := range s.dispatches {
		if rec.ParentID != parentID {
			continue
		}
		if rec.Status == "queued" || rec.Status == "running" || rec.Status == "steered" || rec.Status == "pending" {
			rec.Status = "stopped"
			rec.Dismissed = true
			s.dispatches[k] = rec
			updatedCards = append(updatedCards, rec)
			if (rec.LedgerRegistered || rec.Mode == "direct") && strings.TrimSpace(rec.TaskID) != "" {
				stoppedTaskIDs = append(stoppedTaskIDs, strings.TrimSpace(rec.TaskID))
			}
		}
	}
	s.mu.Unlock()

	clearedQueue := 0
	cancelledTasks := 0
	if host != nil {
		if cResp, err := host.ParentQueue().Clear(ctx, pluginapi.ParentEnqueueClearRequest{
			ParentSessionID: parentID,
			SessionID:       parentID,
			Origin:          "child",
		}); err == nil {
			clearedQueue = cResp.Cleared
		}
		cancelledTasks = s.cancelOwnedParentTasks(ctx, host.Subsessions(), parentID, "", stoppedTaskIDs, "parent_truncated")
	}

	_ = s.publishPanelsForParent(ctx, host, parentID)
	for _, rec := range updatedCards {
		s.refreshMountedCardsForDispatch(ctx, host, rec)
	}
	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"isSideChat":      false,
		"parentSessionId": parentID,
		"marksUpdated":    marksUpdated,
		"clearedQueue":    clearedQueue,
		"cancelledTasks":  cancelledTasks,
	})
}

// rewindMarksForParent 对齐 c9e681b7 MarkStore.OnParentTruncated，在主会话截断后将受影响水位回退至合法前缀。
func (s *sideChatService) rewindMarksForParent(parentID string, remaining []chatMessage) bool {
	maxSeq := -1
	for i, msg := range remaining {
		if seq := effectiveSeq(i, msg); seq > maxSeq {
			maxSeq = seq
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for sideID, mark := range s.marks {
		if mark.ParentID != parentID || mark.LastSeq < 0 {
			continue
		}
		curDigest := computeMessagesDigest(remaining, mark.LastSeq)
		if maxSeq < mark.LastSeq || (mark.LastDigest != "" && curDigest != mark.LastDigest) {
			nextSeq := min(mark.LastSeq, maxSeq)
			if maxSeq < 0 {
				nextSeq = -1
			}
			// 若更早位置被原位编辑导致哈希变更，回退到 -1 以便下轮从最新窗口重新对齐。
			if nextSeq >= 0 && mark.LastDigest != "" && computeMessagesDigest(remaining, nextSeq) != mark.LastDigest && maxSeq >= mark.LastSeq {
				nextSeq = -1
			}
			nextDigest := ""
			nextCount := 0
			if nextSeq >= 0 {
				nextDigest = computeMessagesDigest(remaining, nextSeq)
				for i, msg := range remaining {
					if effectiveSeq(i, msg) <= nextSeq {
						nextCount++
					}
				}
			}
			s.marks[sideID] = ReadMark{
				ParentID:   parentID,
				LastSeq:    nextSeq,
				LastCount:  nextCount,
				LastDigest: nextDigest,
			}
			changed = true
		}
	}
	return changed
}
