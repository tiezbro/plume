// prompt_readonly.go 实现侧聊发件人标签格式化、InterceptModelContext 提示词注入
// （旁路身份、主会话增量、Plan Mode 只读同步、父会话文件变动与取消说明）以及
// InterceptToolExecute（PhaseBefore）主会话 Plan Mode 写工具拦截与输入级只读豁免。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type promptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

type modelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []promptSection `json:"addSections,omitempty"`
}

// FormatSideChatSenderLabel 生成侧边聊天向外寄信时的发件人显示标签：「主会话名（侧边聊天）」。
func FormatSideChatSenderLabel(parentTitle, parentID string) string {
	name := strings.TrimSpace(parentTitle)
	if name == "" {
		name = strings.TrimSpace(parentID)
	}
	if name == "" {
		name = "Main Chat"
	}
	return name + "（侧边聊天）"
}

func (s *sideChatService) isParentPlanReadOnly(ctx context.Context, host *pluginsdk.Host, parentID string) bool {
	pid := strings.TrimSpace(parentID)
	if host == nil || pid == "" {
		return false
	}
	if meta, err := fetchSessionMeta(ctx, host, pid); err == nil && meta.PlanMode {
		return true
	}
	if rep, ok := fetchParentReportMeta(ctx, host, pid); ok && rep.PlanMode {
		return true
	}
	return false
}

// --- InterceptModelContext ---

func (s *sideChatService) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if host == nil || strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}
	meta, err := fetchSessionMeta(ctx, host, req.SessionID)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, nil
	}

	if meta.isSideChatChild(s.ownerID()) {
		return s.buildSideChildContextPatch(ctx, host, meta)
	}
	if meta.isTopLevelSession() {
		return s.buildParentChangesPatch(ctx, host, meta)
	}
	return pluginapi.HookInterceptResponse{}, nil
}

func (s *sideChatService) buildSideChildContextPatch(
	ctx context.Context,
	host *pluginsdk.Host,
	side sessionMeta,
) (pluginapi.HookInterceptResponse, error) {
	parentID := side.resolvedParentID()
	sections := []promptSection{{
		ID:       sectionIdentityID,
		Category: "identity",
		Text: "Side Chat Role:\n" +
			"You are a side-chat assistant attached alongside the user's main conversation without polluting the main transcript or interrupting its flow.\n" +
			"- Main-chat updates since your last turn are automatically supplied in <main-chat-delta>; call `read_main_chat` when you need older main-chat context.\n" +
			"- Call `control_main` only when the user asks to inspect, pause (optionally discarding side-chat queued tasks), clear the side-chat parent queue, or resume the main session.\n" +
			"- Call `dispatch_task` to hand off work: pass `direct: true` only when the user explicitly asks to queue straight to the main chat; otherwise omit `direct` so the user can choose enqueue, steer, send now, or dismiss.\n" +
			"- Call `send_to_session` to send a one-way peer letter to another visible top-level session.",
	}}

	if msgs, err := fetchSessionMessages(ctx, host, parentID); err == nil {
		s.mu.Lock()
		mark, ok := s.marks[side.ID]
		if !ok {
			mark = ReadMark{ParentID: parentID, LastSeq: -1}
		}
		s.mu.Unlock()

		delta := extractMainDelta(msgs, mark, MaxDeltaChars)
		s.mu.Lock()
		s.marks[side.ID] = delta.NextMark
		s.mu.Unlock()
		// 水位持久化失败仅导致下轮重注同一段增量，绝不阻断推理。
		_ = s.persistMarks(ctx, host)

		if delta.HasDelta {
			sections = append(sections, promptSection{
				ID:   sectionDeltaID,
				Text: "<main-chat-delta>\n" + delta.Text + "\n</main-chat-delta>",
			})
		}
	}

	if s.isParentPlanReadOnly(ctx, host, parentID) {
		sections = append(sections, promptSection{
			ID: sectionReadOnlyID,
			Text: "Read-Only Sync (Parent Plan Mode):\n" +
				"The parent main session is currently in Plan Mode (read-only). You are automatically synced to read-only mode: do not create or modify workspace files or run mutating commands.",
		})
	}

	raw, err := json.Marshal(modelContextPatch{
		RemoveSections: []string{sectionIdentityID, sectionDeltaID, sectionReadOnlyID},
		AddSections:    sections,
	})
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal sidechat model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: raw}, nil
}

func (s *sideChatService) buildParentChangesPatch(
	ctx context.Context,
	host *pluginsdk.Host,
	parent sessionMeta,
) (pluginapi.HookInterceptResponse, error) {
	s.mu.Lock()
	tabs := s.bindings.tabsForParent(parent.ID)
	cancelNote := s.parentCancelNotes[parent.ID]
	delete(s.parentCancelNotes, parent.ID)
	s.mu.Unlock()

	var sections []promptSection
	if len(tabs) > 0 {
		current := make(map[string]sideChangeState, len(tabs))
		for _, tab := range tabs {
			if tab.SideID == "" {
				continue
			}
			msgs, err := fetchSessionMessages(ctx, host, tab.SideID)
			if err != nil {
				continue
			}
			current[tab.SideID] = collectSideFileChanges(msgs)
		}
		s.mu.Lock()
		notice := s.changes.buildNotice(parent.ID, current)
		s.mu.Unlock()
		if notice != "" {
			sections = append(sections, promptSection{
				ID:   sectionChangesID,
				Text: notice,
			})
		}
	}

	if strings.TrimSpace(cancelNote) != "" {
		sections = append(sections, promptSection{
			ID:   sectionCancelNoticeID,
			Text: cancelNote,
		})
	}

	if len(sections) == 0 {
		return pluginapi.HookInterceptResponse{}, nil
	}

	raw, err := json.Marshal(modelContextPatch{
		RemoveSections: []string{sectionChangesID, sectionCancelNoticeID},
		AddSections:    sections,
	})
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal sidechat changes patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: raw}, nil
}

// --- InterceptToolExecute (PhaseBefore) ---

func (s *sideChatService) handleToolExecuteBefore(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if host == nil {
		return pluginapi.HookInterceptResponse{}, nil
	}
	var payload struct {
		Tool      string          `json:"tool"`
		SessionID string          `json:"sessionId"`
		ReadOnly  bool            `json:"readOnly"`
		Input     json.RawMessage `json:"input"`
	}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &payload)
	}
	sid := firstNonEmpty(req.SessionID, payload.SessionID)
	toolName := strings.TrimSpace(payload.Tool)
	if sid == "" || toolName == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}

	meta, err := fetchSessionMeta(ctx, host, sid)
	if err != nil || !meta.isSideChatChild(s.ownerID()) {
		return pluginapi.HookInterceptResponse{}, nil
	}

	parentRO := payload.ReadOnly || s.isParentPlanReadOnly(ctx, host, meta.resolvedParentID())
	if !parentRO {
		return pluginapi.HookInterceptResponse{}, nil
	}
	if isAllowedSideChatReadOnlyTool(toolName, payload.Input) {
		return pluginapi.HookInterceptResponse{
			Patch: json.RawMessage(`{"readOnly":true}`),
		}, nil
	}
	return pluginapi.HookInterceptResponse{
		Block:  true,
		Action: "block",
		Reason: "Parent main session is in Plan Mode (read-only); side-chat is automatically synced to read-only and blocked mutating tool " + toolName + ".",
		Patch:  json.RawMessage(`{"readOnly":true}`),
	}, nil
}

func isAllowedSideChatReadOnlyTool(name string, input json.RawMessage) bool {
	switch strings.TrimSpace(name) {
	case "read", "read_file", "ls", "list_dir", "glob", "grep", "search", "web_search", "fetch", ToolReadMainChat:
		return true
	case ToolControlMain:
		var args struct {
			Action string `json:"action"`
		}
		return json.Unmarshal(input, &args) == nil && strings.EqualFold(strings.TrimSpace(args.Action), "status")
	case ToolDispatchTask:
		var args struct {
			Direct bool `json:"direct"`
		}
		return json.Unmarshal(input, &args) == nil && !args.Direct
	case "bash", "shell", "run_command":
		var args struct {
			Command string `json:"command"`
		}
		return json.Unmarshal(input, &args) == nil && isReadOnlyShellCommand(args.Command)
	default:
		return false
	}
}

// isReadOnlyShellCommand 采用保守纯标准库白名单校验只读 Shell 命令，
// 拒绝重定向、命令替换、子 Shell、后台运行与写操作子命令；对 &&/||/;/| 连接的多段命令逐段校验，
// 任一段不属只读白名单即整体拦截，确保 Plan Mode 同步只读时无法经 Shell 绕过。
func isReadOnlyShellCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	for _, bad := range []string{">", "`", "$(", "(", ")", "\n", "\r"} {
		if strings.Contains(trimmed, bad) {
			return false
		}
	}
	segments, ok := splitShellReadOnlySegments(trimmed)
	if !ok || len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		if !isSingleReadOnlyShellSegment(seg) {
			return false
		}
	}
	return true
}

func splitShellReadOnlySegments(cmd string) ([]string, bool) {
	var segments []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(cmd) {
				cur.WriteByte(ch)
				i++
				cur.WriteByte(cmd[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			cur.WriteByte(ch)
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				seg := strings.TrimSpace(cur.String())
				if seg == "" {
					return nil, false
				}
				segments = append(segments, seg)
				cur.Reset()
				i++
			} else {
				// 单个 & 表示后台执行，在只读模式下拒绝。
				return nil, false
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				i++
			}
			seg := strings.TrimSpace(cur.String())
			if seg == "" {
				return nil, false
			}
			segments = append(segments, seg)
			cur.Reset()
		case ';':
			seg := strings.TrimSpace(cur.String())
			if seg == "" {
				return nil, false
			}
			segments = append(segments, seg)
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, false
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		segments = append(segments, tail)
	}
	return segments, len(segments) > 0
}

func isSingleReadOnlyShellSegment(seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) == 0 {
		return false
	}
	// 跳过纯环境变量赋值前缀（如 LANG=C git status）。
	idx := 0
	for idx < len(fields) && isEnvAssignToken(fields[idx]) {
		idx++
	}
	if idx >= len(fields) {
		return false
	}
	bin := fields[idx]
	rest := fields[idx+1:]
	switch bin {
	case "ls", "pwd", "cat", "head", "tail", "wc", "grep", "rg", "stat", "file", "which", "whoami", "uname", "date", "env", "printenv", "echo":
		return true
	case "find":
		for _, tok := range rest {
			lower := strings.ToLower(tok)
			if lower == "-delete" || lower == "-exec" || lower == "-execdir" || lower == "-ok" || lower == "-okdir" || lower == "-fprint" || lower == "-fprintf" {
				return false
			}
		}
		return true
	case "git":
		if len(rest) == 0 {
			return false
		}
		switch rest[0] {
		case "status", "diff", "log", "show", "rev-parse", "ls-files", "ls-tree", "cat-file", "blame", "describe", "shortlog":
			return true
		case "branch":
			for _, tok := range rest[1:] {
				if tok == "-d" || tok == "-D" || tok == "-m" || tok == "-M" || tok == "-c" || tok == "-C" || tok == "--delete" || tok == "--move" || !strings.HasPrefix(tok, "-") {
					return false
				}
			}
			return true
		default:
			return false
		}
	case "go":
		if len(rest) == 0 {
			return false
		}
		switch rest[0] {
		case "list", "doc", "version", "env":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func isEnvAssignToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := i > 0 && c >= '0' && c <= '9'
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}
