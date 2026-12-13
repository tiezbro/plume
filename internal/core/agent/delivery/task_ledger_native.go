// task_ledger_native.go 实现外部执行引擎原生子任务向 TaskLedger 的直写投影（ApplyEngineEvent / FinishEngineTurn），
// 内聚 Codex/ACP 入参宽容解析、确定性 ns-<sha256[:6]> 主键生成与 120 行/32 KiB 有界活动日志裁剪。
package delivery

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"
)

const (
	maxEngineActivityLines = 120
	maxEngineActivityBytes = 32 * 1024
)

// EngineTaskEvent 描述外部执行引擎推送的单条原生子任务工具流事件（纯值类型，可跨协程传递）。
type EngineTaskEvent struct {
	ParentSessionID string
	TurnID          string
	Kind            string
	ToolCallID      string
	Provider        string
	ToolInput       json.RawMessage
	ToolOutput      string
	IsError         bool
}

type parsedEngineTaskInput struct {
	provider    string
	nativeID    string
	agent       string
	label       string
	description string
	prompt      string
	model       string
	thinking    string
	status      string
	activity    string
	toolCalls   int
}

// EngineNativeTaskID 为外部引擎原生子任务 (parentID, toolCallID/nativeID) 生成确定性主键 ns-<sha256[:6]>。
func EngineNativeTaskID(parentID, toolCallID, nativeID string) string {
	key := strings.TrimSpace(toolCallID)
	if key == "" {
		key = strings.TrimSpace(nativeID)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(parentID) + "\x00" + key))
	return "ns-" + hex.EncodeToString(sum[:6])
}

// ApplyEngineEvent 将外部执行引擎推送的单条原生子任务流事件直写投影入 TaskLedger；
// 强制保持 ChildSessionID 为空、Origin=TaskOriginProviderNative、Resumable=false，并在锁外通知订阅者。
func (l *TaskLedger) ApplyEngineEvent(ev EngineTaskEvent) (TaskRecord, bool) {
	if l == nil {
		return TaskRecord{}, false
	}
	parentID := strings.TrimSpace(ev.ParentSessionID)
	if parentID == "" {
		return TaskRecord{}, false
	}
	parsed := parseEngineTaskInput(ev.ToolInput, ev.Provider)
	toolCallID := strings.TrimSpace(ev.ToolCallID)
	if toolCallID == "" && parsed.nativeID == "" {
		return TaskRecord{}, false
	}
	taskID := EngineNativeTaskID(parentID, toolCallID, parsed.nativeID)

	l.mu.Lock()
	rec, exists := l.tasks[taskID]
	now := l.nowMsLocked()
	if !exists {
		if !isSupportedEngineEventKind(ev.Kind) {
			l.mu.Unlock()
			return TaskRecord{}, false
		}
		rec = TaskRecord{
			ID:              taskID,
			ParentSessionID: parentID,
			ChildSessionID:  "",
			ToolCallID:      toolCallID,
			Origin:          TaskOriginProviderNative,
			State:           TaskRunning,
			Resumable:       false,
			CreatedAt:       now,
			StartedAt:       now,
		}
	} else {
		rec = rec.Clone()
	}

	oldParent := rec.ParentSessionID
	rec.ParentSessionID = parentID
	rec.ChildSessionID = ""
	rec.Origin = TaskOriginProviderNative
	rec.Resumable = false
	if toolCallID != "" {
		rec.ToolCallID = toolCallID
	}
	if turnID := strings.TrimSpace(ev.TurnID); turnID != "" {
		rec.NativeTurnID = turnID
	}
	mergeParsedEngineMeta(&rec, parsed)

	shouldFlush := !exists
	switch ev.Kind {
	case "tool_use_start", "tool_start":
		if applyEngineStartStatus(&rec, parsed.status, now) {
			shouldFlush = true
		}
	case "tool_output_delta":
		var latest string
		rec.ActivityLog, latest = appendBoundedActivity(rec.ActivityLog, ev.ToolOutput)
		if parsed.activity == "" && latest != "" {
			rec.CurrentActivity = latest
		}
		if rec.State != TaskRunning && !rec.State.IsTerminal() {
			rec.State = TaskRunning
		}
	case "tool_done":
		applyEngineDoneOutcome(&rec, ev, parsed, now)
		shouldFlush = true
	}

	if rec.Agent == "" {
		rec.Agent = cmp.Or(sanitizeEngineAgentSlug(rec.Provider), "subagent")
	}
	if rec.Description == "" {
		rec.Description = cmp.Or(parsed.label, firstEngineNonEmptyLine(rec.Prompt, 72), "Subagent")
	}
	rec.UpdatedAt = now

	if !exists {
		l.order = append(l.order, rec.ID)
	}
	l.tasks[rec.ID] = rec.Clone()
	parents := collectDistinctParents(oldParent, rec.ParentSessionID)
	l.invalidateParentsLocked(parents...)
	if shouldFlush {
		l.flushBestEffortLocked("apply_engine_event")
	}
	subs := l.snapshotSubsLocked()
	result := rec.Clone()
	l.mu.Unlock()

	notifySubscribers(subs, parents)
	return result, true
}

// FinishEngineTurn 在父会话外部引擎回合正常结束或中止时，将本回合仍处于活跃态的原生子任务收敛为终态。
func (l *TaskLedger) FinishEngineTurn(parentID, turnID string, aborted bool) int {
	pid := strings.TrimSpace(parentID)
	if l == nil || pid == "" {
		return 0
	}
	tid := strings.TrimSpace(turnID)

	l.mu.Lock()
	now := l.nowMsLocked()
	updated := 0
	for _, id := range l.order {
		rec, ok := l.tasks[id]
		if !ok || rec.ParentSessionID != pid || !rec.IsProviderNative() || !rec.State.IsActive() {
			continue
		}
		if tid != "" && rec.NativeTurnID != "" && rec.NativeTurnID != tid {
			continue
		}
		rec = rec.Clone()
		rec.CurrentActivity = ""
		rec.FinishedAt = now
		rec.UpdatedAt = now
		if aborted {
			reported := false
			rec.State = TaskStopped
			rec.StopReason = TaskStopAborted
			rec.Reported = &reported
		} else {
			reported := true
			rec.State = TaskDone
			rec.StopReason = TaskStopDone
			rec.Reported = &reported
		}
		l.tasks[id] = rec
		updated++
	}
	if updated == 0 {
		l.mu.Unlock()
		return 0
	}
	l.invalidateParentsLocked(pid)
	l.flushBestEffortLocked("finish_engine_turn")
	subs := l.snapshotSubsLocked()
	l.mu.Unlock()

	notifySubscribers(subs, []string{pid})
	return updated
}

func isSupportedEngineEventKind(kind string) bool {
	switch kind {
	case "tool_use_start", "tool_start", "tool_output_delta", "tool_done":
		return true
	default:
		return false
	}
}

func parseEngineTaskInput(raw json.RawMessage, fallbackProvider string) parsedEngineTaskInput {
	fbProvider := strings.TrimSpace(fallbackProvider)
	if len(strings.TrimSpace(string(raw))) == 0 {
		if fbProvider == "" {
			return parsedEngineTaskInput{}
		}
		return parsedEngineTaskInput{
			provider: fbProvider,
			agent:    deriveEngineAgentName("", fbProvider),
		}
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		if fbProvider == "" {
			return parsedEngineTaskInput{}
		}
		return parsedEngineTaskInput{
			provider: fbProvider,
			agent:    deriveEngineAgentName("", fbProvider),
		}
	}
	out := parsedEngineTaskInput{
		provider:    cmp.Or(firstJSONMapString(m, "provider", "engine"), fbProvider),
		nativeID:    firstJSONMapString(m, "childSessionId", "childThreadId", "threadId", "nativeId", "id"),
		agent:       firstJSONMapString(m, "agent", "role", "agentType", "subagent_type"),
		label:       firstJSONMapString(m, "label", "title", "nickname"),
		description: firstJSONMapString(m, "description", "summary"),
		prompt:      firstJSONMapString(m, "prompt", "instruction"),
		model:       firstJSONMapString(m, "model"),
		thinking:    firstJSONMapString(m, "thinking", "effort", "reasoningEffort"),
		status:      strings.ToLower(firstJSONMapString(m, "status", "state")),
		activity:    firstJSONMapString(m, "activity", "currentActivity"),
		toolCalls:   firstJSONMapInt(m, "toolCalls", "tool_calls", "toolCallCount"),
	}
	if out.description == "" {
		out.description = out.label
	}
	if out.agent == "" {
		out.agent = deriveEngineAgentName(out.label, out.provider)
	} else {
		out.agent = sanitizeEngineAgentSlug(out.agent)
	}
	return out
}

func mergeParsedEngineMeta(rec *TaskRecord, parsed parsedEngineTaskInput) {
	if parsed.provider != "" {
		rec.Provider = parsed.provider
	}
	if parsed.nativeID != "" {
		rec.NativeID = parsed.nativeID
	}
	if parsed.agent != "" && (rec.Agent == "" || rec.Agent == "subagent" || rec.Agent == sanitizeEngineAgentSlug(rec.Provider)) {
		rec.Agent = parsed.agent
	}
	if parsed.description != "" && (rec.Description == "" || strings.HasPrefix(rec.Description, "Subagent ") || parsed.description != parsed.label) {
		rec.Description = parsed.description
	}
	if parsed.prompt != "" {
		rec.Prompt = parsed.prompt
	}
	if parsed.model != "" {
		rec.Model = parsed.model
	}
	if parsed.thinking != "" {
		rec.Thinking = parsed.thinking
	}
	if parsed.activity != "" {
		rec.CurrentActivity = parsed.activity
	}
	if parsed.toolCalls > rec.ToolCallCount {
		rec.ToolCallCount = parsed.toolCalls
	}
}

func applyEngineStartStatus(rec *TaskRecord, status string, now int64) bool {
	switch status {
	case "queued", "pending", "pending_init":
		if rec.State != TaskQueued {
			rec.State = TaskQueued
			return true
		}
	case "running", "working", "in_progress", "inprogress", "":
		changed := rec.State != TaskRunning
		rec.State = TaskRunning
		rec.StopReason = ""
		rec.FinishedAt = 0
		if rec.StartedAt == 0 {
			rec.StartedAt = now
		}
		return changed
	}
	return false
}

func applyEngineDoneOutcome(rec *TaskRecord, ev EngineTaskEvent, parsed parsedEngineTaskInput, now int64) {
	out := strings.TrimSpace(ev.ToolOutput)
	rec.CurrentActivity = ""
	rec.FinishedAt = now
	if rec.StartedAt == 0 {
		rec.StartedAt = rec.CreatedAt
	}
	switch {
	case ev.IsError || parsed.status == "failed" || parsed.status == "errored" || parsed.status == "error":
		reported := false
		rec.State = TaskFailed
		rec.StopReason = TaskStopError
		rec.Reported = &reported
		if out != "" {
			rec.Error = out
		} else if rec.Error == "" {
			rec.Error = "Subagent failed"
		}
	case parsed.status == "stopped" || parsed.status == "cancelled" || parsed.status == "canceled" || parsed.status == "interrupted" || parsed.status == "shutdown":
		reported := false
		rec.State = TaskStopped
		rec.StopReason = TaskStopAborted
		rec.Reported = &reported
		if out != "" {
			rec.ResultText = out
		}
	default:
		reported := true
		rec.State = TaskDone
		rec.StopReason = TaskStopDone
		rec.Reported = &reported
		if out != "" {
			rec.ResultText = out
		}
	}
}

func appendBoundedActivity(existing []string, chunk string) ([]string, string) {
	if strings.TrimSpace(chunk) == "" {
		return existing, ""
	}
	out := append([]string(nil), existing...)
	latest := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(chunk, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		latest = line
		if len(out) > 0 && out[len(out)-1] == line {
			continue
		}
		out = append(out, line)
	}
	return trimBoundedActivity(out), latest
}

func trimBoundedActivity(lines []string) []string {
	if len(lines) > maxEngineActivityLines {
		lines = lines[len(lines)-maxEngineActivityLines:]
	}
	total := 0
	for _, l := range lines {
		total += len(l) + 1
	}
	for len(lines) > 1 && total > maxEngineActivityBytes {
		total -= len(lines[0]) + 1
		lines = lines[1:]
	}
	return lines
}

func firstJSONMapString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func firstJSONMapInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if v > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		case int64:
			if v > 0 {
				return int(v)
			}
		}
	}
	return 0
}

func deriveEngineAgentName(label, provider string) string {
	if idx := strings.Index(label, " ("); idx > 0 {
		label = label[:idx]
	}
	if slug := sanitizeEngineAgentSlug(label); slug != "" && !strings.HasPrefix(slug, "subagent-") {
		return slug
	}
	if slug := sanitizeEngineAgentSlug(provider); slug != "" {
		return slug
	}
	return "subagent"
}

func sanitizeEngineAgentSlug(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(trimmed) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == ' ' || r == '/' || r == ':' || r == '.':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 28 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func firstEngineNonEmptyLine(s string, maxRunes int) string {
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > maxRunes {
			return string(runes[:maxRunes-1]) + "…"
		}
		return trimmed
	}
	return ""
}
