// queue_ops.go 提供内存中队列的安全插话排序、防越界拖拽校验、延迟出队发送原语，以及步骤边界插话请求副本说明构造。
package delivery

import (
	"strings"

	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// SteeringMode 区分运行中步骤边界插话与用户「现在就发」主动打断两类上下文说明语义。
type SteeringMode uint8

const (
	// SteeringNone 表示无需向本步请求副本附加插话或打断说明。
	SteeringNone SteeringMode = iota
	// SteeringInline 表示模型运行中在步骤边界无缝插入的普通插话。
	SteeringInline
	// SteeringInterrupted 表示用户通过「现在就发」主动打断上一轮并立刻发起的新指令。
	SteeringInterrupted
)

const (
	// SteerNoteText 附加在步骤边界刚接入的插话用户消息之前，提醒模型结合新要求调整接下来的步骤。
	SteerNoteText = "[The user sent a steering message while you were working. Incorporate this new direction into your next step without losing valid work already done.]"
	// SteerAfterNoteText 附加在步骤边界插话用户消息之后，收束插话范围并提醒模型沿新方向继续当前轮次。
	SteerAfterNoteText = "[End of steering message. Continue from your current progress while following this updated instruction.]"
	// InterruptedBeforeNoteText 附加在用户主动打断上一轮并立刻发送新消息之前，告知前文停在半截且未完工具已取消。
	InterruptedBeforeNoteText = "[The user interrupted your previous turn with 'Send now' to redirect you. Your previous response stopped mid-way, and any unfinished tool calls were canceled and must not be assumed to have succeeded.]"
	// InterruptedAfterNoteText 附加在用户主动打断后的新消息之后，引导模型直接响应最新指令。
	InterruptedAfterNoteText = "[End of redirecting message. Address the user's latest request directly without continuing canceled work unless asked.]"
	// InterruptedPrevReplyNoteText 当被打断的前文停在半截或工具被中止时，附加在前一条助手消息副本末尾标明其中断。
	InterruptedPrevReplyNoteText = "[Interrupted by the user before completion; any unfinished tool calls from this turn were canceled.]"
)

// WithSteeringNote 在发往模型的消息切片副本中，按插话或主动打断语义在消息前后附加轻量上下文说明；
// 原切片与磁盘记录保持完全不变。
func WithSteeringNote(messages []llm.Message, mode SteeringMode) []llm.Message {
	if len(messages) == 0 || mode == SteeringNone {
		return messages
	}
	targetIdx := findSteeringTargetIndex(messages, mode)
	if targetIdx < 0 {
		return messages
	}
	beforeNote, afterNote := SteerNoteText, SteerAfterNoteText
	if mode == SteeringInterrupted {
		beforeNote, afterNote = InterruptedBeforeNoteText, InterruptedAfterNoteText
	}
	out := make([]llm.Message, len(messages))
	copy(out, messages)
	if mode == SteeringInterrupted {
		if prevIdx := findInterruptedAssistantIndex(out, targetIdx); prevIdx >= 0 {
			out[prevIdx] = withInterruptedAssistantMarker(out[prevIdx])
		}
	}
	msg := out[targetIdx]
	content := make([]llm.Content, 0, len(msg.Content)+2)
	content = append(content, llm.Content{Type: "text", Text: beforeNote})
	content = append(content, msg.Content...)
	content = append(content, llm.Content{Type: "text", Text: afterNote})
	msg.Content = content
	out[targetIdx] = msg
	return out
}

func findSteeringTargetIndex(messages []llm.Message, mode SteeringMode) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == llm.RoleUser && !messages[i].IsToolResultOnly() && !messages[i].Synthetic {
			if mode == SteeringInterrupted || messages[i].Steered {
				return i
			}
			return -1
		}
	}
	return -1
}

// findInterruptedAssistantIndex 在 targetIdx 之前的上一轮片段中寻找停在半截、含已取消工具或存在未配对 tool_use 的最近助手消息。
func findInterruptedAssistantIndex(messages []llm.Message, targetIdx int) int {
	hasCanceledTool := false
	var seenToolResults map[string]struct{}
	for i := targetIdx - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role == llm.RoleUser {
			if !msg.IsToolResultOnly() {
				return -1
			}
			for _, blk := range msg.Content {
				if blk.Type == "tool_result" && blk.ToolUseID != "" {
					if seenToolResults == nil {
						seenToolResults = make(map[string]struct{})
					}
					seenToolResults[blk.ToolUseID] = struct{}{}
				}
			}
			if hasCanceledToolResult(msg) {
				hasCanceledTool = true
			}
			continue
		}
		if msg.Role == llm.RoleAssistant {
			if msg.StopReason == llm.StopAborted || hasCanceledTool || hasUnpairedToolUse(msg, seenToolResults) {
				return i
			}
			return -1
		}
	}
	return -1
}

func hasUnpairedToolUse(msg llm.Message, seenToolResults map[string]struct{}) bool {
	for _, tu := range msg.ToolUses() {
		if _, ok := seenToolResults[tu.ID]; !ok {
			return true
		}
	}
	return false
}

func hasCanceledToolResult(msg llm.Message) bool {
	for _, blk := range msg.Content {
		if blk.Type != "tool_result" {
			continue
		}
		if blk.Status == "stopped" {
			return true
		}
		if blk.IsError && (strings.Contains(blk.Result, "已中止") ||
			strings.Contains(blk.Result, "已停止") ||
			strings.Contains(blk.Result, "已取消") ||
			strings.Contains(strings.ToLower(blk.Result), "interrupt") ||
			strings.Contains(strings.ToLower(blk.Result), "cancel")) {
			return true
		}
	}
	return false
}

// withInterruptedAssistantMarker 在不打乱 tool_use 顺序的前提下，为停在半截的助手消息副本追加中断标记。
func withInterruptedAssistantMarker(msg llm.Message) llm.Message {
	marker := llm.Content{Type: "text", Text: InterruptedPrevReplyNoteText}
	insertAt := len(msg.Content)
	for i, blk := range msg.Content {
		if blk.Type == "tool_use" {
			insertAt = i
			break
		}
	}
	content := make([]llm.Content, 0, len(msg.Content)+1)
	content = append(content, msg.Content[:insertAt]...)
	content = append(content, marker)
	content = append(content, msg.Content[insertAt:]...)
	msg.Content = content
	return msg
}

// InsertSteeredInSlice 将插话项插入切片内所有已有 Steered 项之后、所有普通排队项之前，保持相对顺序稳定。
func InsertSteeredInSlice(queue []session.QueueItem, item session.QueueItem) []session.QueueItem {
	item.Steered = true
	// 若同 ID 已存在，先移除旧位置再按插话段尾重插。
	filtered := make([]session.QueueItem, 0, len(queue)+1)
	for _, it := range queue {
		if item.ID != "" && it.ID == item.ID {
			continue
		}
		filtered = append(filtered, it)
	}
	insertAt := 0
	for insertAt < len(filtered) && filtered[insertAt].Steered {
		insertAt++
	}
	out := make([]session.QueueItem, 0, len(filtered)+1)
	out = append(out, filtered[:insertAt]...)
	out = append(out, item)
	out = append(out, filtered[insertAt:]...)
	return out
}

// PromoteInSlice 将指定 ID 项提升为插话项（steer=true 移至插话段尾）或普通队列首（steer=false）。
func PromoteInSlice(queue []session.QueueItem, itemID string, steer bool) ([]session.QueueItem, session.QueueItem, bool) {
	idx := -1
	for i := range queue {
		if queue[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return queue, session.QueueItem{}, false
	}
	picked := queue[idx]
	picked.Steered = steer
	rest := make([]session.QueueItem, 0, len(queue)-1)
	rest = append(rest, queue[:idx]...)
	rest = append(rest, queue[idx+1:]...)

	insertAt := 0
	for insertAt < len(rest) && rest[insertAt].Steered {
		insertAt++
	}
	out := make([]session.QueueItem, 0, len(queue))
	out = append(out, rest[:insertAt]...)
	out = append(out, picked)
	out = append(out, rest[insertAt:]...)
	return out, picked, true
}

// CanMoveItemInSlice 报告队列项是否允许移动以及允许移动的最小下标（Steered 项禁止拖动，普通项不能越过 Steered 区）。
func CanMoveItemInSlice(queue []session.QueueItem, itemID string) (idx int, minIdx int, movable bool) {
	idx = -1
	steeredCount := 0
	for i := range queue {
		if queue[i].Steered {
			steeredCount++
		}
		if queue[i].ID == itemID {
			idx = i
		}
	}
	if idx < 0 || queue[idx].Steered {
		return idx, steeredCount, false
	}
	return idx, steeredCount, len(queue)-steeredCount > 1
}

// SafeSendNow 先校验条件并执行 dispatch，仅在确认能够发出后才从队列移除目标项，杜绝提前 take 导致的消息丢失。
func SafeSendNow(queue []session.QueueItem, itemID string, dispatch func(item session.QueueItem) bool) ([]session.QueueItem, bool) {
	idx := -1
	for i := range queue {
		if queue[i].ID == itemID {
			idx = i
			break
		}
	}
	if idx < 0 || dispatch == nil {
		return queue, false
	}
	picked := queue[idx]
	if !dispatch(picked) {
		return queue, false
	}
	out := make([]session.QueueItem, 0, len(queue)-1)
	out = append(out, queue[:idx]...)
	out = append(out, queue[idx+1:]...)
	return out, true
}
