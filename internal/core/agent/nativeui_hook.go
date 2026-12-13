// nativeui_hook.go 实现原生界面块诊断存储、顶层静态提示词钩子、下轮诊断副本注入与会话工具过滤。
package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

const (
	// NativeUIPromptSectionID 为原生界面块与 :followup 静态系统提示词段标识（参与首轮冻结）。
	NativeUIPromptSectionID = "nativeui:rules"
	nativeUIDiagOpenTag     = "<native-ui-diagnostics>"
	nativeUIDiagCloseTag    = "</native-ui-diagnostics>"
)

// NativeUIDiagnosticItem 描述一条 ```ui 解析或门限校验失败的诊断记录。
type NativeUIDiagnosticItem struct {
	BlockKey string
	Message  string
}

// NativeUIDiagnostics 按会话线程安全维护待在下轮用户请求副本中回传给模型的诊断条目（每会话最多 8 条）。
type NativeUIDiagnostics struct {
	mu      sync.Mutex
	bySess  map[string][]NativeUIDiagnosticItem
	seenKey map[string]map[string]string // sessionID -> blockKey -> lastMessage，避免同一坏块每帧重复刷屏
}

// NewNativeUIDiagnostics 构造原生界面块诊断存储。
func NewNativeUIDiagnostics() *NativeUIDiagnostics {
	return &NativeUIDiagnostics{
		bySess:  map[string][]NativeUIDiagnosticItem{},
		seenKey: map[string]map[string]string{},
	}
}

// Record 记录指定会话的一条原生界面块诊断；同一块相同错误去重，超出 8 条保留最新 8 条。
func (s *NativeUIDiagnostics) Record(sessionID, blockKey, message string) {
	sid := strings.TrimSpace(sessionID)
	msg := strings.TrimSpace(message)
	if s == nil || sid == "" || msg == "" {
		return
	}
	bk := strings.TrimSpace(blockKey)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bySess == nil {
		s.bySess = map[string][]NativeUIDiagnosticItem{}
	}
	if s.seenKey == nil {
		s.seenKey = map[string]map[string]string{}
	}
	if bk != "" {
		if s.seenKey[sid] == nil {
			s.seenKey[sid] = map[string]string{}
		}
		if s.seenKey[sid][bk] == msg {
			return
		}
		s.seenKey[sid][bk] = msg
	}
	list := append(s.bySess[sid], NativeUIDiagnosticItem{BlockKey: bk, Message: msg})
	if len(list) > MaxNativeUIDiagnosticsPerSession {
		// 拷贝定长窗口切片，避免重复追加后底层数组持续保留旧诊断引用。
		trimmed := make([]NativeUIDiagnosticItem, MaxNativeUIDiagnosticsPerSession)
		copy(trimmed, list[len(list)-MaxNativeUIDiagnosticsPerSession:])
		list = trimmed
	}
	s.bySess[sid] = list
}

// TakeForModel 原子取出并清空指定会话积攒的诊断列表（至多 8 条），供下轮模型请求副本附带。
func (s *NativeUIDiagnostics) TakeForModel(sessionID string) []NativeUIDiagnosticItem {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.bySess[sid]
	if len(list) == 0 {
		return nil
	}
	out := make([]NativeUIDiagnosticItem, len(list))
	copy(out, list)
	delete(s.bySess, sid)
	return out
}

// PeekCount 返回指定会话当前待注入的诊断条目数（供测试与诊断检查）。
func (s *NativeUIDiagnostics) PeekCount(sessionID string) int {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return 0
	}
	s.mu.Lock()
	n := len(s.bySess[sid])
	s.mu.Unlock()
	return n
}

// Clear 清空指定会话的诊断与去重记录（用于会话删除、功能停用或重置）。
func (s *NativeUIDiagnostics) Clear(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if s == nil || sid == "" {
		return
	}
	s.mu.Lock()
	delete(s.bySess, sid)
	delete(s.seenKey, sid)
	s.mu.Unlock()
}

// ClearAll 清空全部会话的诊断状态（偏好停用时调用）。
func (s *NativeUIDiagnostics) ClearAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	clear(s.bySess)
	clear(s.seenKey)
	s.mu.Unlock()
}

type nativeUIPromptHook struct {
	enabled func() bool
}

var _ SessionPromptHook = (*nativeUIPromptHook)(nil)

func (h *nativeUIPromptHook) StaticPromptSections(pctx PromptHookContext) []prompt.Section {
	if (h.enabled != nil && !h.enabled()) || pctx.IsChild {
		return nil
	}
	body := strings.TrimSpace(`
When an interactive form, structured dashboard, sortable summary table, or native chart genuinely helps the user act faster in a top-level conversation, call ` + "`ui_help`" + ` first if you need exact syntax, then emit a fenced ` + "```ui" + ` block using only the 22 allowed native components and staying strictly within hard limits (Each <= 200, nodes <= 4000, Table <= 500x30, Chart <= 500x6).
When a top-level reply finishes (not ending on a tool call), you may optionally add one concise next-step suggestion on the very last line as:
:followup[concise next action]
Never emit :followup[...] inside code blocks or when ending with tool calls.`)
	return []prompt.Section{{
		ID:   NativeUIPromptSectionID,
		Text: "## Native UI Blocks & Follow-up Suggestions\n" + body,
	}}
}

func (*nativeUIPromptHook) DynamicPromptSections(_ PromptHookContext) []prompt.Section {
	return nil
}

// NewNativeUIHook 构造原生界面与 :followup 的 Agent 钩子：
// 1) 当 enabled 返回真且为顶层会话时，注入静态 Native UI 与 :followup 提示词规范；
// 2) 在 BeforeModel 阶段将上一轮坏块诊断（≤ 8 条）仅附加到发给模型的请求副本中，绝不修改持久化会话转录。
func NewNativeUIHook(diags *NativeUIDiagnostics, enabled func() bool) Hook {
	return Hook{
		Name:       "native-ui",
		PromptHook: &nativeUIPromptHook{enabled: enabled},
		BeforeModel: func(ctx context.Context, history []llm.Message) []llm.Message {
			if (enabled != nil && !enabled()) || diags == nil || len(history) == 0 {
				return history
			}
			sid := SessionIDFromContext(ctx)
			if sid == "" {
				return history
			}
			items := diags.TakeForModel(sid)
			if len(items) == 0 {
				return history
			}
			return AppendNativeUIDiagnosticsToCopy(history, items)
		},
	}
}

// AppendNativeUIDiagnosticsToCopy 在不修改原 history 及其 Content 切片的前提下，
// 将最多 8 条原生界面块诊断以 <native-ui-diagnostics> 块附加到最后一条用户消息请求副本末尾。
func AppendNativeUIDiagnosticsToCopy(history []llm.Message, diags []NativeUIDiagnosticItem) []llm.Message {
	if len(history) == 0 || len(diags) == 0 {
		return history
	}
	lastUserIdx := -1
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == llm.RoleUser {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return history
	}
	if len(diags) > MaxNativeUIDiagnosticsPerSession {
		diags = diags[len(diags)-MaxNativeUIDiagnosticsPerSession:]
	}
	var sb strings.Builder
	sb.WriteString(nativeUIDiagOpenTag)
	sb.WriteByte('\n')
	for _, d := range diags {
		if d.BlockKey != "" {
			fmt.Fprintf(&sb, "- [%s] %s\n", d.BlockKey, d.Message)
		} else {
			fmt.Fprintf(&sb, "- %s\n", d.Message)
		}
	}
	sb.WriteString(nativeUIDiagCloseTag)
	note := sb.String()

	cloned := make([]llm.Message, len(history))
	copy(cloned, history)
	msg := cloned[lastUserIdx]
	newContent := make([]llm.Content, len(msg.Content), len(msg.Content)+1)
	copy(newContent, msg.Content)
	newContent = append(newContent, llm.Content{Type: "text", Text: note})
	msg.Content = newContent
	cloned[lastUserIdx] = msg
	return cloned
}

// NativeUISessionToolFilter 返回按原生界面开关与顶层会话资格过滤 ui_help 工具的会话过滤器。
// 对非 ui_help 工具一律放行；对 ui_help 仅在 enabled 允许且会话为顶层时放行。
func NativeUISessionToolFilter(enabled func() bool, isTopLevel func(sessionID string) bool) SessionToolFilter {
	return func(sessionID string, t Tool) bool {
		if t == nil || t.Definition().Name != NativeUIHelpToolName {
			return true
		}
		if enabled != nil && !enabled() {
			return false
		}
		if isTopLevel != nil && !isTopLevel(sessionID) {
			return false
		}
		return true
	}
}
