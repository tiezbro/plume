// extensions_memory_state.go 定义上下文弹层「记忆文件」只读预览抽屉/弹窗与 MEMORY.md 三级整理能力状态机。
package extensions

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/commands/memory"
)

// MemorySummarizeTier 表示 MEMORY.md 整理命中的能力层级。
type MemorySummarizeTier string

const (
	// MemorySummarizeTierDirect 表示第一级：直连 host_models LLM API。
	MemorySummarizeTierDirect MemorySummarizeTier = "direct"
	// MemorySummarizeTierOneshot 表示第二级：经外部引擎 action="oneshot" 执行纯文本整理。
	MemorySummarizeTierOneshot MemorySummarizeTier = "oneshot"
	// MemorySummarizeTierUnavailable 表示第三级：直连与外部 oneshot 均不可用。
	MemorySummarizeTierUnavailable MemorySummarizeTier = "unavailable"
)

// MemorySummarizeCapability 描述当前 MEMORY.md 整理的能力层级、选中目标与不可用原因。
type MemorySummarizeCapability struct {
	Tier    MemorySummarizeTier
	ModelID string
	AgentID string
	Reason  string
}

// CanSummarize 报告当前是否具备可用的 MEMORY.md 整理能力（第一级或第二级）。
func (c MemorySummarizeCapability) CanSummarize() bool {
	return c.Tier == MemorySummarizeTierDirect || c.Tier == MemorySummarizeTierOneshot
}

// ResolveMemorySummarizeCapability 按三级能力链路计算 MEMORY.md 整理的可用性与禁用原因：
// 1. 存在可用直连 host_models 模型 -> TierDirect；
// 2. 无直连模型但当前外部引擎声明 Capabilities.OneshotText 且执行器就绪 -> TierOneshot；
// 3. 两者均不可用 -> TierUnavailable 并提供清晰原因。
func ResolveMemorySummarizeCapability(
	hasDirect bool,
	directModelID string,
	hasActiveExternal bool,
	activeModelID, activeAgentID string,
	activeCaps pluginapi.EngineCapabilities,
	hasOneshotRunner bool,
) MemorySummarizeCapability {
	if hasDirect {
		return MemorySummarizeCapability{
			Tier:    MemorySummarizeTierDirect,
			ModelID: strings.TrimSpace(directModelID),
		}
	}
	if hasActiveExternal {
		agentID := strings.TrimSpace(activeAgentID)
		if !activeCaps.OneshotText {
			return MemorySummarizeCapability{
				Tier:    MemorySummarizeTierUnavailable,
				AgentID: agentID,
				Reason:  "当前外部引擎不支持单次纯文本整理（oneshot），且未配置可用的直连模型",
			}
		}
		if !hasOneshotRunner {
			return MemorySummarizeCapability{
				Tier:    MemorySummarizeTierUnavailable,
				AgentID: agentID,
				Reason:  "外部引擎单次文本执行器未就绪，且未配置可用的直连模型",
			}
		}
		return MemorySummarizeCapability{
			Tier:    MemorySummarizeTierOneshot,
			ModelID: strings.TrimSpace(activeModelID),
			AgentID: agentID,
		}
	}
	return MemorySummarizeCapability{
		Tier:   MemorySummarizeTierUnavailable,
		Reason: "未配置可用的直连模型或支持单次文本整理的外部引擎",
	}
}

// MemoryUpdateHint 描述后台项目记忆总结完成后挂在对应最近会话上的轻量提示信息（主线程零锁状态）。
type MemoryUpdateHint struct {
	SummaryPath     string
	FileName        string
	SummarizedCount int
	WrittenAt       int64
}

// MemoryPreviewState 维护上下文用量弹层中点击单份记忆文件后打开的只读查看抽屉、MEMORY.md 整理状态与最近会话轻提示。
type MemoryPreviewState struct {
	Open               bool
	Kind               string // "user" | "learned" | "summary"
	Title              string
	Path               string
	Content            string
	Chars              int
	LastPromptedAt     int64
	LoadError          string
	Scroll             *ui.ScrollState
	SummarizeCap       MemorySummarizeCapability
	Summarizing        bool
	LastUsage          pluginapi.EngineTurnUsage
	LastSummarizeError string
	SessionHints       map[string]MemoryUpdateHint
}

// SetSessionHint 记录某会话对应的最新项目记忆更新轻提示。
func (s *MemoryPreviewState) SetSessionHint(sessionID string, hint MemoryUpdateHint) {
	if s == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(hint.SummaryPath) == "" {
		return
	}
	if s.SessionHints == nil {
		s.SessionHints = map[string]MemoryUpdateHint{}
	}
	s.SessionHints[sessionID] = hint
}

// SessionHint 读取指定会话待展示的项目记忆更新轻提示。
func (s *MemoryPreviewState) SessionHint(sessionID string) (MemoryUpdateHint, bool) {
	if s == nil || sessionID == "" || len(s.SessionHints) == 0 {
		return MemoryUpdateHint{}, false
	}
	h, ok := s.SessionHints[sessionID]
	return h, ok
}

// DismissSessionHint 关闭并清除指定会话的项目记忆更新轻提示。
func (s *MemoryPreviewState) DismissSessionHint(sessionID string) {
	if s == nil || sessionID == "" || len(s.SessionHints) == 0 {
		return
	}
	delete(s.SessionHints, sessionID)
}

// SyncSummarizeCapability 同步最新的 MEMORY.md 三级整理能力快照到预览状态。
func (s *MemoryPreviewState) SyncSummarizeCapability(cap MemorySummarizeCapability) {
	if s == nil {
		return
	}
	s.SummarizeCap = cap
}

// CanTriggerSummarize 报告当前是否允许触发 MEMORY.md 整理（非进行中且具备一/二级能力）。
func (s *MemoryPreviewState) CanTriggerSummarize() bool {
	return s != nil && !s.Summarizing && s.SummarizeCap.CanSummarize()
}

// SummarizeDisabledReason 返回 MEMORY.md 整理不可触发时的清晰原因提示。
func (s *MemoryPreviewState) SummarizeDisabledReason() string {
	if s == nil {
		return "未配置可用的直连模型或支持单次文本整理的外部引擎"
	}
	if s.Summarizing {
		return "正在整理 MEMORY.md，请稍候"
	}
	if s.SummarizeCap.CanSummarize() {
		return ""
	}
	if reason := strings.TrimSpace(s.SummarizeCap.Reason); reason != "" {
		return reason
	}
	return "未配置可用的直连模型或支持单次文本整理的外部引擎"
}

// BeginSummarize 尝试进入 MEMORY.md 整理运行态；第三级不可用或已在进行中时拒绝触发并返回 false。
func (s *MemoryPreviewState) BeginSummarize() bool {
	if !s.CanTriggerSummarize() {
		return false
	}
	s.Summarizing = true
	s.LastSummarizeError = ""
	return true
}

// FinishSummarize 结束一次 MEMORY.md 整理并记录真实用量与可选错误信息。
func (s *MemoryPreviewState) FinishSummarize(usage pluginapi.EngineTurnUsage, errText string) {
	if s == nil {
		return
	}
	s.Summarizing = false
	if usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0 {
		s.LastUsage = usage
	}
	s.LastSummarizeError = strings.TrimSpace(errText)
}

// ScrollState 返回记忆文件预览抽屉的非空滚动状态（首次访问时惰性创建）。
func (s *MemoryPreviewState) ScrollState() *ui.ScrollState {
	if s == nil {
		return ui.NewScrollState()
	}
	return ensureScroll(&s.Scroll)
}

// Show 以指定的记忆文件引用与只读正文打开预览弹窗。
func (s *MemoryPreviewState) Show(ref memory.MemoryFileRef, title, content string) {
	if s == nil {
		return
	}
	resolvedTitle := strings.TrimSpace(title)
	if resolvedTitle == "" {
		resolvedTitle = defaultMemoryTitle(ref.Kind, ref.Path)
	}
	chars := ref.Chars
	if chars <= 0 && content != "" {
		chars = len([]rune(content))
	}
	s.Open = true
	s.Kind = ref.Kind
	s.Title = resolvedTitle
	s.Path = strings.TrimSpace(ref.Path)
	s.Content = content
	s.Chars = chars
	s.LastPromptedAt = ref.LastPromptedAt
	s.LoadError = ""
	resetScroll(&s.Scroll)
}

// ShowError 打开记忆文件预览弹窗并展示只读读取错误。
func (s *MemoryPreviewState) ShowError(ref memory.MemoryFileRef, title, errText string) {
	if s == nil {
		return
	}
	s.Show(ref, title, "")
	s.LoadError = strings.TrimSpace(errText)
}

// Close 关闭只读预览弹窗并重置滚动位置。
func (s *MemoryPreviewState) Close() {
	if s == nil {
		return
	}
	s.Open = false
	s.LoadError = ""
	resetScroll(&s.Scroll)
}

// LastPromptedTime 将 LastPromptedAt（兼容 Unix 秒或毫秒时间戳）转换为 time.Time；<=0 时返回零值。
func (s *MemoryPreviewState) LastPromptedTime() time.Time {
	if s == nil || s.LastPromptedAt <= 0 {
		return time.Time{}
	}
	return normalizeUnixTime(s.LastPromptedAt)
}

func normalizeUnixTime(ts int64) time.Time {
	// 1e12 以上按毫秒时间戳解析，否则按秒解析（兼容 core/commands/memory 中毫秒与秒混用场景）。
	if ts >= 1_000_000_000_000 {
		return time.UnixMilli(ts)
	}
	return time.Unix(ts, 0)
}

func defaultMemoryTitle(kind, path string) string {
	switch kind {
	case "user":
		return "个人记忆"
	case "learned":
		return "项目经验（learned.md）"
	case "summary":
		return "项目记忆摘要（MEMORY.md）"
	default:
		if clean := strings.TrimSpace(path); clean != "" {
			return filepath.Base(clean)
		}
		return "记忆文件"
	}
}
