// trace_history.go 提供启用诊断库前历史会话消息向只读调用轨迹观测事件的还原能力，并导出子 Agent 条目类型别名。
package diagnostics

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"

	statediag "plume/internal/app/state/diagnostics"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/infra/locales"
)

// 子 Agent 卡片状态与结构别名，供外层 frame 装配 TasksHost 时免越层新增包导入。
type (
	SubagentItem      = statediag.SubagentItem
	SubagentTaskState = statediag.SubagentTaskState
)

const (
	SubagentQueued  = statediag.SubagentQueued
	SubagentRunning = statediag.SubagentRunning
	SubagentDone    = statediag.SubagentDone
	SubagentFailed  = statediag.SubagentFailed
	SubagentStopped = statediag.SubagentStopped
)

// ChildTaskSnapshot 描述来自 ChildTaskTracker 的只读子任务摘要。
type ChildTaskSnapshot struct {
	ID          string
	ChildID     string
	Title       string
	Instruction string
	Status      string
	UpdatedAt   time.Time
}

// SubagentSessionSnapshot 描述会话库中历史子智能体会话的只读摘要。
type SubagentSessionSnapshot struct {
	ID        string
	Title     string
	Running   bool
	CreatedAt int64
	UpdatedAt int64
}

// BuildSubagentItems 合并活跃 ChildTasks 与历史子智能体会话并去重生成面板卡片条目。
func BuildSubagentItems(tasks []ChildTaskSnapshot, sessions []SubagentSessionSnapshot) []SubagentItem {
	var out []SubagentItem
	seenTask := make(map[string]bool, len(tasks))
	seenChild := make(map[string]bool, len(tasks))
	for _, tk := range tasks {
		if tk.ID == "" {
			continue
		}
		seenTask[tk.ID] = true
		if tk.ChildID != "" {
			seenChild[tk.ChildID] = true
		}
		title := strings.TrimSpace(tk.Title)
		if title == "" {
			title = strings.TrimSpace(tk.Instruction)
		}
		if title == "" {
			title = tk.ID
		}
		item := SubagentItem{ID: tk.ID, Title: title, State: MapChildTaskState(tk.Status)}
		if !tk.UpdatedAt.IsZero() {
			ts := tk.UpdatedAt
			if item.Active() {
				item.StartedAt = &ts
			} else {
				item.FinishedAt = &ts
			}
		}
		out = append(out, item)
	}
	for _, s := range sessions {
		if s.ID == "" || seenTask[s.ID] || seenChild[s.ID] {
			continue
		}
		st := SubagentDone
		if s.Running {
			st = SubagentRunning
		}
		item := SubagentItem{ID: s.ID, Title: strings.TrimSpace(s.Title), State: st}
		if s.CreatedAt > 0 {
			ts := time.UnixMilli(s.CreatedAt)
			item.StartedAt = &ts
		}
		if !item.Active() && s.UpdatedAt > 0 {
			ts := time.UnixMilli(s.UpdatedAt)
			item.FinishedAt = &ts
		}
		out = append(out, item)
	}
	return out
}

// MapChildTaskState 将 ChildTask 状态字符串归一化为面板 SubagentTaskState。
func MapChildTaskState(raw string) SubagentTaskState {
	switch raw {
	case "queued":
		return SubagentQueued
	case "running":
		return SubagentRunning
	case "done":
		return SubagentDone
	case "failed":
		return SubagentFailed
	default:
		return SubagentStopped
	}
}

// HistoryUsage 描述历史会话消息中的 Token 用量快照。
type HistoryUsage struct {
	Input      int
	Output     int
	CacheRead  int
	CacheWrite int
}

// HistoryBlock 描述历史消息内的单个内容块（text / thinking / tool_use / tool_result）。
type HistoryBlock struct {
	Type       string
	Text       string
	Thinking   string
	ID         string
	Name       string
	Input      string
	ToolUseID  string
	Result     string
	Summary    string
	Status     string
	IsError    bool
	DurationMs int64
}

// HistoryMessage 描述从会话库读取的单条历史消息，用于无诊断库记录时的只读调用轨迹还原。
type HistoryMessage struct {
	Role           string
	SpokenText     string
	Text           string
	ThinkingText   string
	Synthetic      bool
	ToolResultOnly bool
	Timestamp      int64
	StartedAt      int64
	FinishedAt     int64
	Provider       string
	Model          string
	StopReason     string
	ErrorMessage   string
	Usage          *HistoryUsage
	Blocks         []HistoryBlock
}

// BuildHistoryObservations 将会话历史消息还原为只读 []corediag.Observation，供调用轨迹面板兼容展示启用前旧会话。
func BuildHistoryObservations(sessionID string, msgs []HistoryMessage) []corediag.Observation {
	if len(msgs) == 0 {
		return nil
	}
	var (
		out       []corediag.Observation
		seq       int64
		callNames = map[string]string{}
	)
	nextSeq := func() int64 {
		seq++
		return seq
	}

	for _, msg := range msgs {
		ts := msg.FinishedAt
		if ts <= 0 {
			ts = msg.Timestamp
		}
		started := msg.StartedAt
		if started <= 0 {
			started = ts
		}
		dur := max(int64(0), ts-started)

		switch msg.Role {
		case "user":
			if !msg.ToolResultOnly {
				spoken := strings.TrimSpace(msg.SpokenText)
				if spoken == "" {
					spoken = strings.TrimSpace(msg.Text)
				}
				if spoken != "" {
					src := corediag.SourceUser
					sum := firstLineSummary(spoken, 120)
					if msg.Synthetic {
						src = corediag.SourceContext
						if sum == "" {
							sum = "injected context"
						}
					} else if sum == "" {
						sum = "user message"
					}
					out = append(out, corediag.Observation{
						Seq:       nextSeq(),
						SessionID: sessionID,
						At:        ts,
						Source:    src,
						Status:    corediag.StatusDone,
						Summary:   sum,
						Input:     corediag.ClipText(spoken, corediag.MaxSnippetRunes),
					})
				}
			}
			for _, blk := range msg.Blocks {
				if blk.Type != "tool_result" {
					continue
				}
				toolName := strings.TrimSpace(blk.Name)
				if toolName == "" {
					toolName = callNames[blk.ToolUseID]
				}
				status := corediag.StatusDone
				switch blk.Status {
				case "stopped":
					status = corediag.StatusInterrupted
				case "denied":
					status = corediag.StatusCancelled
				default:
					if blk.IsError {
						status = corediag.StatusError
					}
				}
				sum := strings.TrimSpace(blk.Summary)
				if sum == "" {
					if toolName != "" {
						sum = fmt.Sprintf("%s %s", toolName, status)
					} else {
						sum = fmt.Sprintf("tool result %s", status)
					}
				}
				out = append(out, corediag.Observation{
					Seq:        nextSeq(),
					SessionID:  sessionID,
					At:         ts,
					Source:     corediag.SourceToolResult,
					Status:     status,
					Summary:    corediag.ClipText(sum, 240),
					Output:     corediag.ClipText(blk.Result, corediag.MaxSnippetRunes),
					ToolName:   toolName,
					CallID:     blk.ToolUseID,
					DurationMs: max(int64(0), blk.DurationMs),
				})
			}

		case "assistant":
			if thinking := strings.TrimSpace(msg.ThinkingText); thinking != "" {
				out = append(out, corediag.Observation{
					Seq:        nextSeq(),
					SessionID:  sessionID,
					At:         ts,
					Source:     corediag.SourceThinking,
					Status:     corediag.StatusDone,
					Summary:    fmt.Sprintf("thinking (%d chars)", utf8.RuneCountInString(thinking)),
					Output:     corediag.ClipText(thinking, corediag.MaxSnippetRunes),
					Provider:   msg.Provider,
					Model:      msg.Model,
					StartedAt:  started,
					FinishedAt: ts,
					DurationMs: dur,
				})
			}
			body := strings.TrimSpace(msg.Text)
			errMsg := strings.TrimSpace(msg.ErrorMessage)
			if body != "" || errMsg != "" {
				status := corediag.StatusDone
				switch msg.StopReason {
				case "error":
					status = corediag.StatusError
				case "aborted":
					status = corediag.StatusCancelled
				}
				sum := "assistant reply"
				if msg.StopReason != "" {
					sum = fmt.Sprintf("assistant reply (%s)", msg.StopReason)
				}
				var usage *corediag.UsageSnapshot
				if msg.Usage != nil {
					usage = &corediag.UsageSnapshot{
						Input:      msg.Usage.Input,
						Output:     msg.Usage.Output,
						CacheRead:  msg.Usage.CacheRead,
						CacheWrite: msg.Usage.CacheWrite,
					}
				}
				out = append(out, corediag.Observation{
					Seq:        nextSeq(),
					SessionID:  sessionID,
					At:         ts,
					Source:     corediag.SourceAssistant,
					Status:     status,
					Summary:    sum,
					Detail:     corediag.ClipText(errMsg, corediag.MaxSnippetRunes),
					Output:     corediag.ClipText(body, corediag.MaxSnippetRunes),
					Provider:   msg.Provider,
					Model:      msg.Model,
					StartedAt:  started,
					FinishedAt: ts,
					DurationMs: dur,
					Usage:      usage,
				})
			}
			for _, blk := range msg.Blocks {
				if blk.Type != "tool_use" {
					continue
				}
				if blk.ID != "" && blk.Name != "" {
					callNames[blk.ID] = blk.Name
				}
				out = append(out, corediag.Observation{
					Seq:       nextSeq(),
					SessionID: sessionID,
					At:        ts,
					Source:    corediag.SourceToolCall,
					Status:    corediag.StatusDone,
					Summary:   "tool " + blk.Name,
					Input:     corediag.ClipText(blk.Input, corediag.MaxSnippetRunes),
					ToolName:  blk.Name,
					CallID:    blk.ID,
					Provider:  msg.Provider,
					Model:     msg.Model,
					StartedAt: started,
				})
			}
		}
	}
	return out
}

func firstLineSummary(text string, maxRunes int) string {
	line := strings.TrimSpace(text)
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	return corediag.ClipText(line, maxRunes)
}

// SaveTraceExport 通过宿主保存对话框将调用轨迹 JSON/Markdown 写入磁盘。
func SaveTraceExport(dialog func(mygo.SaveDialogOptions) (string, error), format, filename string, data []byte) error {
	if dialog == nil {
		return fmt.Errorf("save dialog unavailable")
	}
	ext := "json"
	if format == "md" {
		ext = "md"
	}
	dst, err := dialog(mygo.SaveDialogOptions{
		Title:       locales.DiagExportTraceTitle(),
		DefaultPath: filename,
		Filters:     []mygo.FileFilter{{Name: strings.ToUpper(ext), Extensions: []string{ext}}},
	})
	if err != nil || strings.TrimSpace(dst) == "" {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}
