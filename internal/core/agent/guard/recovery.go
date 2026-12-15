// Package guard 提供 Agent 多步循环的自愈恢复、重复死循环检测、工具参数强转校验与后台等待防空转守护。
// recovery.go 实现 4 类模型异常自愈计数与 20 步进度汇报提醒。
package guard

import "plume/internal/infra/locales"

const (
	// DefaultMaxSteps 单轮对话默认最大推演步数（对齐 Electron v0.9.7）。
	DefaultMaxSteps = 200
	// MaxOutputContinuations 达到 max_tokens 后自动续写的最大次数。
	MaxOutputContinuations = 3
	// MaxEmptyRetries 连续空回复自动催促的最大次数。
	MaxEmptyRetries = 3
	// MaxTruncatedRetries 工具参数因长度截断后拆小重跑的最大次数。
	MaxTruncatedRetries = 3
	// MaxArgsLostRetries 批量工具调用丢失必填参数时的最大重试次数（第 3 步停）。
	MaxArgsLostRetries = 2
	// ProgressNudgeSteps 连续无面向用户进度汇报达到该步数后注入内部提醒。
	ProgressNudgeSteps = 20
)

const (
	// OutputContinueNote 在模型输出触达 max_tokens 时的内部续写指令。
	OutputContinueNote = "Your previous response was cut off at the output token limit. Continue immediately from where you stopped without repeating completed content."
	// ThinkingLimitContinueNote 在模型仅在内部思考阶段就耗尽 max_tokens、尚未产生任何正文或工具调用时的收敛续写指令。
	ThinkingLimitContinueNote = "Your previous step exhausted the output token limit while still in internal reasoning before producing any user-visible answer or tool call. Keep internal reasoning very brief and immediately output your concrete answer or next tool call now."
	// EmptyReplyNote 在模型返回完全空白回复时的内部催促指令。
	EmptyReplyNote = "Your last response was empty. Either continue the task with the next concrete step or summarize what has been completed for the user."
	// TruncatedCallsNote 在工具调用参数被截断时的内部拆小重跑指令。
	TruncatedCallsNote = "One or more tool calls were truncated because the response hit the output token limit. Split large writes/edits into smaller incremental calls and retry."
	// ArgumentsLostNote 在同一步批量工具调用丢失必填参数时的整批重试指令。
	ArgumentsLostNote = "Multiple tool calls in this step omitted required arguments, so none were executed. Re-issue only the calls you need with all required parameters explicitly populated."
	// ProgressNudgeNote 连续多步工具执行未向用户汇报时的轻量提醒。
	ProgressNudgeNote = "You have run many consecutive tool steps without updating the user. Briefly report current progress and next steps before continuing."
)

// RecoveryTracker 追踪单轮对话内的异常自愈与进度提醒计数。
type RecoveryTracker struct {
	outputContinues  int
	emptyReplies     int
	truncatedCalls   int
	argsLost         int
	stepsSinceReport int
}

// NewRecoveryTracker 创建一轮新的自愈追踪器。
func NewRecoveryTracker() *RecoveryTracker {
	return &RecoveryTracker{}
}

// ResetNormalProgress 在出现正常文本/工具推进后清零连续异常计数。
func (r *RecoveryTracker) ResetNormalProgress() {
	r.outputContinues = 0
	r.emptyReplies = 0
	r.truncatedCalls = 0
	r.argsLost = 0
}

// TickStep 记录一步执行；若连续 20 步无面向用户的文字输出，返回一次进度提醒并重置计数。
func (r *RecoveryTracker) TickStep(hasUserText bool) string {
	if hasUserText {
		r.stepsSinceReport = 0
		return ""
	}
	r.stepsSinceReport++
	if r.stepsSinceReport >= ProgressNudgeSteps {
		r.stepsSinceReport = 0
		return ProgressNudgeNote
	}
	return ""
}

// OnMaxTokens 记录一次输出长度截断；未超上限时返回续写指令，超限时返回 exhausted=true 与中文提示。
func (r *RecoveryTracker) OnMaxTokens() (prompt string, exhausted bool, reason string) {
	r.outputContinues++
	if r.outputContinues > MaxOutputContinuations {
		return "", true, locales.LoopOutputLimit()
	}
	return OutputContinueNote, false, ""
}

// OnThinkingMaxTokens 记录一次纯思考阶段耗尽输出上限（无正文且无工具调用）；与 OnMaxTokens 共享续写上限，返回收敛思考提示。
func (r *RecoveryTracker) OnThinkingMaxTokens() (prompt string, exhausted bool, reason string) {
	r.outputContinues++
	if r.outputContinues > MaxOutputContinuations {
		return "", true, locales.LoopOutputLimit()
	}
	return ThinkingLimitContinueNote, false, ""
}

// OnEmptyReply 记录一次完全空回复；若存在后台等待者提示优先采用该提示。
func (r *RecoveryTracker) OnEmptyReply(waiterHint string) (prompt string, exhausted bool, reason string) {
	r.emptyReplies++
	if r.emptyReplies > MaxEmptyRetries {
		return "", true, locales.LoopEmptyReplies()
	}
	if waiterHint != "" {
		return waiterHint, false, ""
	}
	return EmptyReplyNote, false, ""
}

// OnTruncatedToolCalls 记录一次因输出截断导致的工具参数损坏；最多自动重跑 3 次，第 4 次停轮。
func (r *RecoveryTracker) OnTruncatedToolCalls() (prompt string, exhausted bool, reason string) {
	r.truncatedCalls++
	if r.truncatedCalls > MaxTruncatedRetries {
		return "", true, locales.LoopTruncatedCalls()
	}
	return TruncatedCallsNote, false, ""
}

// OnArgumentsLost 记录一次同批 ≥2 个工具调用缺失必填参数；前 2 次整批拦回重跑，第 3 步停轮。
func (r *RecoveryTracker) OnArgumentsLost() (prompt string, exhausted bool, reason string) {
	r.argsLost++
	if r.argsLost > MaxArgsLostRetries {
		return "", true, locales.LoopArgumentsLost()
	}
	return ArgumentsLostNote, false, ""
}
