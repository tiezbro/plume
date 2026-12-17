// extensions_elicitation_queue.go 为 ElicitationState 提供真正的 FIFO 排队、唯一令牌精准取消与多会话清理能力，避免并发请求互相覆写导致先到协程挂死。
package extensions

import (
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/content"
)

type queuedElicitation struct {
	token     uint64
	req       mcp.ElicitContext
	onResolve func(mcp.ElicitAnswer) error
}

// Enqueue 将新的 MCP Elicitation 请求加入 FIFO 队列，返回可用于精准取消的唯一令牌 ID。
// 当前无活跃请求时立即激活；已有活跃请求时压入队尾并更新 QueuedCount，绝不覆写正在填写的表单。
func (s *ElicitationState) Enqueue(req mcp.ElicitContext, onResolve func(mcp.ElicitAnswer) error) uint64 {
	if s == nil {
		return 0
	}
	s.nextToken++
	entry := queuedElicitation{
		token:     s.nextToken,
		req:       cloneElicitContext(req),
		onResolve: onResolve,
	}
	if s.Active == nil {
		s.activateEntry(entry)
		return entry.token
	}
	s.queue = append(s.queue, entry)
	s.QueuedCount = len(s.queue)
	return entry.token
}

// CancelByToken 按 Enqueue 返回的唯一令牌精准取消对应请求（无论当前活跃还是在队列中等待）。
// 若取消的是当前活跃请求，自动出队激活下一条排队请求。
func (s *ElicitationState) CancelByToken(token uint64) bool {
	if s == nil || token == 0 {
		return false
	}
	if s.Active != nil && s.activeToken == token {
		s.Close()
		return true
	}
	for i, item := range s.queue {
		if item.token == token {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			s.QueuedCount = len(s.queue)
			return true
		}
	}
	return false
}

// CancelRequest 按 (serverID, sessionID) 取消当前活跃项或队中首个匹配项；取消活跃项时自动出队激活下一条。
func (s *ElicitationState) CancelRequest(serverID, sessionID string) bool {
	if s == nil {
		return false
	}
	if s.Active != nil && s.Active.ServerID == serverID && s.Active.SessionID == sessionID {
		s.Close()
		return true
	}
	for i, item := range s.queue {
		if item.req.ServerID == serverID && item.req.SessionID == sessionID {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			s.QueuedCount = len(s.queue)
			return true
		}
	}
	return false
}

// CancelSession 取消指定会话的全部待答请求（含当前活跃与队列中排队项），逐一以 ElicitCancel 回调唤醒协程防挂死，并自动激活后续其他会话请求。
func (s *ElicitationState) CancelSession(sessionID string) int {
	if s == nil || sessionID == "" {
		return 0
	}
	var canceledCallbacks []func(mcp.ElicitAnswer) error
	kept := s.queue[:0]
	for _, item := range s.queue {
		if item.req.SessionID == sessionID {
			if item.onResolve != nil {
				canceledCallbacks = append(canceledCallbacks, item.onResolve)
			}
			continue
		}
		kept = append(kept, item)
	}
	s.queue = kept
	activeCanceled := false
	if s.Active != nil && s.Active.SessionID == sessionID {
		activeCanceled = true
		if s.OnResolve != nil {
			canceledCallbacks = append(canceledCallbacks, s.OnResolve)
		}
		s.Close()
	} else {
		s.QueuedCount = len(s.queue)
	}
	for _, cb := range canceledCallbacks {
		// 仅用于解除等待通道阻塞，取消路径的返回错误无需阻断后续清理。
		_ = cb(mcp.ElicitAnswer{Action: mcp.ElicitCancel})
	}
	count := len(canceledCallbacks)
	if activeCanceled && count == 0 {
		count = 1
	}
	return count
}

// ActiveToken 返回当前活跃请求的唯一令牌（无活跃请求时返回 0）。
func (s *ElicitationState) ActiveToken() uint64 {
	if s == nil || s.Active == nil {
		return 0
	}
	return s.activeToken
}

// QueueLen 返回当前 FIFO 队列中等待出队的请求数量。
func (s *ElicitationState) QueueLen() int {
	if s == nil {
		return 0
	}
	return len(s.queue)
}

func cloneElicitContext(req mcp.ElicitContext) mcp.ElicitContext {
	cp := req
	cp.Request.Fields = append([]content.FormField(nil), req.Request.Fields...)
	return cp
}
