// session_state.go 承载按会话作用域隔离的权限覆写、草稿附件判定、触达文件追踪与队列/重试纯辅助逻辑。
package sessionops

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

var nextQueueItemSeq atomic.Uint64

// SetSessionPermissionOverride 在主线程为指定会话记录会话级权限覆写（归属 SessionView，零锁无泄漏）。
func SetSessionPermissionOverride(a *state.App, sessionID string, mode agent.PermissionMode) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	v := a.Views[sessionID]
	if v == nil {
		return
	}
	v.PermOverride = agent.NormalizePermissionMode(mode)
	a.Signals.Notify(kit.DomainComposer)
}

// SessionPermissionOverride 在主线程查询指定会话是否存在会话级权限覆写。
func SessionPermissionOverride(a *state.App, sessionID string) (agent.PermissionMode, bool) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return "", false
	}
	v := a.Views[sessionID]
	if v == nil || v.PermOverride == "" {
		return "", false
	}
	return v.PermOverride, true
}

// ClearSessionPermissionOverride 在主线程清理已销毁或已删除会话的权限覆写。
func ClearSessionPermissionOverride(a *state.App, sessionID string) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if v := a.Views[sessionID]; v != nil {
		v.PermOverride = ""
		a.Signals.Notify(kit.DomainComposer)
	}
}

// ResolveSessionBasePermission 计算目标会话的基础权限档位：存在会话级权限覆写（含计划批准或交接继承）时优先采用，否则取全局偏好。
func ResolveSessionBasePermission(a *state.App, sessionID string) agent.PermissionMode {
	if a == nil {
		return agent.PermissionAuto
	}
	if override, ok := SessionPermissionOverride(a, sessionID); ok {
		return agent.NormalizePermissionMode(override)
	}
	return a.Prefs.ResolvedPermissionMode()
}

// SessionHasDraftAttachments 判断指定会话自身草稿上下文是否包含待发送附件或引用，不串读其他会话的输入框草稿。
func SessionHasDraftAttachments(a *state.App, sessionID string) bool {
	if a == nil {
		return false
	}
	draft := a.SnapshotSessionDraft(sessionID)
	return len(draft.Attachments) > 0 || len(draft.Quotes) > 0
}

// ApplyPersistedChatWorkspace 在主线程将存储已确认的散聊工作区路径补写到内存会话摘要。
// 仅当会话仍存在、未归属项目、原工作目录为空且 cwd 非空时经 PatchSessionSummary 提交，返回是否实际发生更新。
func ApplyPersistedChatWorkspace(a *state.App, sessionID, cwd string) bool {
	sid := strings.TrimSpace(sessionID)
	dir := strings.TrimSpace(cwd)
	if a == nil || sid == "" || dir == "" {
		return false
	}
	cur, ok := a.FindSession(sid)
	if !ok || strings.TrimSpace(cur.ProjectID) != "" || strings.TrimSpace(cur.CWD) != "" {
		return false
	}
	updated := false
	return a.PatchSessionSummary(sid, func(row *session.Summary) {
		if strings.TrimSpace(row.ProjectID) != "" || strings.TrimSpace(row.CWD) != "" {
			return
		}
		row.CWD = dir
		updated = true
	}) && updated
}

// RecordTouchedFile 将本轮工具读写涉及的文件规范路径记入目标会话视图，供文件签快路径识别。
func RecordTouchedFile(view *state.SessionView, cwd, toolName string, input json.RawMessage, diffPath string) {
	if view == nil {
		return
	}
	raw := diffPath
	if raw == "" && (toolName == "read" || toolName == "write" || toolName == "edit") {
		raw = chattools.ExtractToolJSONString(input, "path")
	}
	if raw == "" {
		return
	}
	abs := raw
	if !filepath.IsAbs(abs) {
		if cwd == "" {
			return
		}
		abs = filepath.Join(cwd, filepath.FromSlash(raw))
	}
	abs = filepath.Clean(abs)
	if view.TouchedFiles == nil {
		view.TouchedFiles = map[string]bool{}
	}
	view.TouchedFiles[abs] = true
}

// NewQueueItem 构造带唯一递增序号与内联附件展示文本的排队消息项。
func NewQueueItem(text string, images []llm.Content, fileRefs ...llm.FileAttachment) session.QueueItem {
	seq := nextQueueItemSeq.Add(1)
	display := ""
	if len(fileRefs) > 0 {
		if stripped := kit.StripInlineAttachmentBlocks(text); stripped != "" && stripped != text {
			display = stripped
		}
	}
	if stripped := kit.StripTrailingInterfaceValues(text); display == "" && stripped != text {
		display = stripped
	}
	return session.QueueItem{
		ID:          fmt.Sprintf("q-%d-%d", time.Now().UnixNano(), seq),
		Text:        text,
		DisplayText: display,
		Attachments: images,
		FileRefs:    append([]llm.FileAttachment(nil), fileRefs...),
		CreatedAt:   time.Now().UnixMilli(),
	}
}

// RemoveQueueItemMemory 从目标会话内存队列中按 ID 移除指定条目，并推进 QueueOpGen 防止旧写败回读复活已消费项。
func RemoveQueueItemMemory(view *state.SessionView, itemID string) {
	if view == nil || itemID == "" {
		return
	}
	for i := range view.Queue {
		if view.Queue[i].ID == itemID {
			view.Queue = append(view.Queue[:i], view.Queue[i+1:]...)
			view.QueueOpGen++
			return
		}
	}
}

// RecordRetryWaiting 记录或合并单条助手消息最近一次请求波动的等待重试状态。
func RecordRetryWaiting(m *state.ChatMessage, notice llm.RetryNotice, now time.Time) {
	if m == nil {
		return
	}
	delay := notice.Delay
	if delay < time.Second {
		delay = time.Second
	}
	if n := len(m.Retries); n > 0 && m.Retries[n-1].Outcome == "waiting" {
		prev := m.Retries[n-1]
		if strings.TrimSpace(prev.Reason) == strings.TrimSpace(notice.Reason) {
			prev.Repeated++
		} else {
			prev.Repeated = 1
		}
		prev.Attempt = notice.Attempt
		prev.MaxTries = notice.MaxAttempts
		prev.Reason = notice.Reason
		prev.Detail = notice.Detail
		prev.Hint = ClassifyFailureHint(notice.Reason + " " + notice.Detail)
		prev.Deadline = now.Add(delay)
		return
	}
	m.Retries = append(m.Retries, &state.RetryEntry{
		Outcome:  "waiting",
		Attempt:  notice.Attempt,
		MaxTries: notice.MaxAttempts,
		Reason:   notice.Reason,
		Detail:   notice.Detail,
		Hint:     ClassifyFailureHint(notice.Reason + " " + notice.Detail),
		Repeated: 1,
		Deadline: now.Add(delay),
	})
}

// MarkWaitingRetries 将所有等待中的重试记录批量收口为指定终态（recovered / stopped / gave_up）。
func MarkWaitingRetries(m *state.ChatMessage, outcome string) {
	if m == nil {
		return
	}
	for _, r := range m.Retries {
		if r.Outcome == "waiting" {
			r.Outcome = outcome
		}
	}
}

// ClassifyFailureHint 根据失败错误文本归类快捷排查提示类型（check-key / check-model）。
func ClassifyFailureHint(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "401") || strings.Contains(lower, "403") ||
		strings.Contains(lower, "api key") || strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "authentication") || strings.Contains(lower, "disconnected") ||
		strings.Contains(lower, "密钥") || strings.Contains(lower, "鉴权") || strings.Contains(lower, "未连接"):
		return "check-key"
	case strings.Contains(lower, "model") && (strings.Contains(lower, "not found") ||
		strings.Contains(lower, "invalid") ||
		strings.Contains(lower, "不支持") ||
		strings.Contains(lower, "不存在")):
		return "check-model"
	default:
		return ""
	}
}

// StoredMessage 将持久化会话记录转换为界面可渲染的 ChatMessage 视图模型。
func StoredMessage(a *state.App, rec session.Record) *state.ChatMessage {
	msg := rec.Message
	var createdAt time.Time
	if msg.Timestamp > 0 {
		createdAt = time.UnixMilli(msg.Timestamp)
	}
	a.NextMsgID++
	m := &state.ChatMessage{
		Id:             a.NextMsgID,
		Seq:            rec.Seq,
		ClientID:       rec.ClientID,
		Mine:           msg.Role == llm.RoleUser,
		Text:           msg.Text(),
		DisplayText:    msg.DisplayText,
		CreatedAt:      createdAt,
		ThinkingPinned: true,
		Steered:        msg.Steered,
		ModelID:        msg.Model,
		Thinking:       msg.ThinkingText(),
		Images:         msg.Images(),
		Done:           true,
		Stopped:        msg.StopReason == llm.StopAborted,
		Failed:         msg.ErrorMessage,
		Origin:         rec.Origin,
		FromPlugin:     rec.FromPlugin,
		AnsweredBy:     rec.AnsweredBy,
		Delivery:       rec.Delivery,
		Peer:           rec.Peer,
	}
	if len(msg.Attachments) > 0 {
		m.FileRefs = append([]llm.FileAttachment(nil), msg.Attachments...)
	}
	for _, tu := range msg.ToolUses() {
		m.ToolCalls = append(m.ToolCalls, &state.ToolCallEntry{
			Id:    tu.ID,
			Name:  tu.Name,
			Input: tu.Input,
			Done:  true,
		})
	}
	if m.Failed != "" {
		m.FailedHint = ClassifyFailureHint(m.Failed)
	}
	if msg.StartedAt > 0 {
		m.StartedAt = time.UnixMilli(msg.StartedAt)
	}
	if msg.FirstWordAt > 0 {
		m.FirstWordAt = time.UnixMilli(msg.FirstWordAt)
	}
	if msg.FinishedAt > 0 {
		m.FinishedAt = time.UnixMilli(msg.FinishedAt)
	}
	if msg.Usage != nil {
		u := *msg.Usage
		m.Usage = &u
		m.OutputTokens = msg.Usage.Output
	}
	if msg.FileChanges != nil {
		fc := *msg.FileChanges
		m.FileChanges = &fc
	}
	return m
}

// FindTurnToolCall 在当前步及本轮前置助手消息中按 callID 逆序定位已注册的工具调用条目，支持并发/跨步回填。
func FindTurnToolCall(view *state.SessionView, cur *state.ChatMessage, callID string) (*state.ChatMessage, *state.ToolCallEntry) {
	if callID == "" {
		return cur, nil
	}
	if cur != nil {
		for _, tc := range cur.ToolCalls {
			if tc != nil && tc.Id == callID {
				return cur, tc
			}
		}
	}
	if view == nil {
		return cur, nil
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		m := view.Messages[i]
		if m == nil || m == cur {
			continue
		}
		if m.Mine {
			if !m.Steered && m.Delivery == nil && m.Peer == nil {
				break
			}
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc != nil && tc.Id == callID {
				return m, tc
			}
		}
	}
	return cur, nil
}
