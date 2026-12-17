// openai_compat.go 实现 OpenAI Chat/Responses 协议的运行期 400 参数降级重试、
// 回复终态收束、reasoning_content/<think> 跨轮回放与 Responses encrypted_content 往返编解码。
package openai

import (
	"context"
	"errors"
	"strings"
	"time"

	"plume/internal/core/llm"
)

const compatRetryBudget = 12

// finalizeOpenAIReply 统一收束已组装好的 OpenAI 回复：写入同一时刻的时间戳、空内容占位、用量四项合计、停止原因与错误消息。
func finalizeOpenAIReply(reply llm.Message, content []llm.Content, stopReason string, err error) llm.Message {
	nowMs := time.Now().UnixMilli()
	reply.Timestamp = nowMs
	reply.FinishedAt = nowMs
	if len(content) == 0 {
		content = []llm.Content{{Type: "text", Text: ""}}
	}
	reply.Content = content
	if reply.Usage != nil {
		reply.Usage.Total = reply.Usage.Input + reply.Usage.Output + reply.Usage.CacheRead + reply.Usage.CacheWrite
	}
	reply.StopReason = stopReason
	if err != nil && stopReason == llm.StopError {
		reply.ErrorMessage = err.Error()
	}
	return reply
}

// runWithCompatRetry 在常规瞬时流式重试外层包装 400 请求形状自愈循环：
// 仅在尚未吐出任何有效输出且学到新的参数/推理降级规则时重置并重发，最多尝试 compatRetryBudget 次。
func runWithCompatRetry(
	ctx context.Context,
	providerID, modelID string,
	cfgRetry, optsRetry *llm.RetryPolicy,
	retrySource func() llm.RetryPolicy,
	sleep func(context.Context, time.Duration) error,
	cb llm.StreamCallbacks,
	runOnce func(startedAt time.Time) (llm.Message, bool, llm.SentParams, error),
	alsoLearn func(errText string, sent *llm.SentParams) bool,
) (llm.Message, error) {
	var lastMsg llm.Message
	var lastErr error
	for attempt := 0; attempt < compatRetryBudget; attempt++ {
		var sent llm.SentParams
		var emittedAny bool
		msg, err := llm.RunWithStreamRetry(ctx, cfgRetry, optsRetry, retrySource, sleep, cb, func(startedAt time.Time) (llm.Message, bool, error) {
			m, em, sp, e := runOnce(startedAt)
			sent = sp
			emittedAny = em
			return m, em, e
		})
		if err == nil || emittedAny || ctx.Err() != nil {
			return msg, err
		}
		lastMsg, lastErr = msg, err
		var fail llm.Failure
		if !errors.As(err, &fail) || fail.IsContextTooLong() {
			return msg, err
		}
		errText := strings.TrimSpace(fail.Summary + " " + fail.Detail)
		moved := false
		if alsoLearn != nil {
			moved = alsoLearn(errText, &sent)
		}
		if !moved {
			moved = llm.LearnReasoningCompat(providerID, modelID, errText)
		}
		if !moved {
			return msg, err
		}
		if cb.OnReset != nil {
			cb.OnReset()
		}
	}
	return lastMsg, lastErr
}

const (
	openaiThinkingOutputHeadroom = 8192
	openaiMaxAutoThinkingTokens  = 65536
)

// resolveOpenAIMaxTokens 计算 OpenAI Chat / Responses 请求的输出上限：
// 开启思考档位时为内部推理预算预留至少 8K 正文留余（安全上限 64K），避免高思考在默认小上限下耗尽正文空间；
// 小额短请求（<=1024，如探活/提交信息）或未开启思考时保持原值不变。
func resolveOpenAIMaxTokens(configuredMax int, opts llm.StreamOptions) int {
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = configuredMax
	}
	if maxTokens <= 0 {
		maxTokens = llm.DefaultMaxTokens
	}
	if opts.MaxTokens > 0 && opts.MaxTokens <= 1024 {
		return maxTokens
	}
	supportsThinking := opts.SupportsThinking == nil || *opts.SupportsThinking
	effort := llm.EffectiveThinking(opts.Thinking, supportsThinking, opts.ThinkingOptions)
	if !supportsThinking || effort == llm.ThinkingOff {
		return maxTokens
	}
	budget := 0
	for _, option := range opts.ThinkingOptions {
		if option.ID == effort {
			budget = option.BudgetTokens
			break
		}
	}
	if budget <= 0 {
		budget = llm.ThinkingBudget(effort)
	}
	if budget <= 0 {
		return maxTokens
	}
	needed := min(budget+openaiThinkingOutputHeadroom, openaiMaxAutoThinkingTokens)
	if maxTokens < needed {
		maxTokens = needed
	}
	return maxTokens
}

func applyChatCompatParams(payload map[string]any, providerID, modelID string, opts llm.StreamOptions) llm.SentParams {
	var sent llm.SentParams
	if sid := strings.TrimSpace(opts.SessionID); sid != "" && !llm.IsParamDropped(providerID, modelID, llm.ParamCacheKey) {
		payload["prompt_cache_key"] = sid
	}
	supportsThinking := opts.SupportsThinking == nil || *opts.SupportsThinking
	effort := llm.EffectiveThinking(opts.Thinking, supportsThinking, opts.ThinkingOptions)
	if supportsThinking && effort != llm.ThinkingOff {
		payload["reasoning_effort"] = string(effort)
	} else if supportsThinking &&
		!llm.ThinkingAlwaysOn(modelID) &&
		!llm.ChatRefusesThinkingNone(modelID) &&
		!llm.IsParamDropped(providerID, modelID, llm.ParamReasoningOff) &&
		opts.SupportsThinking != nil {
		payload["reasoning_effort"] = "none"
		sent.ReasoningOff = true
	}
	return sent
}

func applyResponsesCompatParams(payload map[string]any, providerID, modelID string, opts llm.StreamOptions, isChatGPTPlan bool) llm.SentParams {
	var sent llm.SentParams
	if sid := strings.TrimSpace(opts.SessionID); sid != "" && !llm.IsParamDropped(providerID, modelID, llm.ParamCacheKey) {
		payload["prompt_cache_key"] = sid
	}
	supportsThinking := opts.SupportsThinking == nil || *opts.SupportsThinking
	effort := llm.EffectiveThinking(opts.Thinking, supportsThinking, opts.ThinkingOptions)
	if supportsThinking && effort != llm.ThinkingOff {
		reasoning := map[string]any{"effort": string(effort)}
		if !llm.IsParamDropped(providerID, modelID, llm.ParamReasoningSummary) {
			reasoning["summary"] = "auto"
		}
		payload["reasoning"] = reasoning
		if !llm.IsParamDropped(providerID, modelID, llm.ParamIncludeEncrypted) {
			payload["include"] = []string{"reasoning.encrypted_content"}
		}
	} else if supportsThinking &&
		!llm.ThinkingAlwaysOn(modelID) &&
		!llm.ResponsesRefusesThinkingNone(modelID) &&
		!llm.IsParamDropped(providerID, modelID, llm.ParamReasoningOff) &&
		opts.SupportsThinking != nil {
		payload["reasoning"] = map[string]any{"effort": "none"}
		sent.ReasoningOff = true
	}
	return sent
}

// attachChatAssistantReasoning 按当前推理回放档位为 Chat Completions 助手消息原样回放或补空 reasoning 字段 / <think>。
func attachChatAssistantReasoning(item map[string]any, msg llm.Message, _ bool, replay llm.ReasoningReplay, padMissing bool) {
	if replay == llm.ReasoningReplayOmit {
		return
	}
	var thinkText, inlineThink strings.Builder
	fieldName := ""
	hasHandle := false
	for _, c := range msg.Content {
		if c.Type != "thinking" || c.Thinking == "" {
			continue
		}
		if c.Signature != "" || c.EncryptedContent != "" {
			hasHandle = true
		}
		if c.ReasoningField == llm.ThinkTagField {
			if inlineThink.Len() > 0 {
				inlineThink.WriteString("\n")
			}
			inlineThink.WriteString(c.Thinking)
		} else {
			if fieldName == "" {
				switch c.ReasoningField {
				case "reasoning", "reasoning_text", "reasoning_content":
					fieldName = c.ReasoningField
				}
			}
			if thinkText.Len() > 0 {
				thinkText.WriteString("\n")
			}
			thinkText.WriteString(c.Thinking)
		}
	}
	if replay == llm.ReasoningReplayHandled && !hasHandle {
		return
	}
	if inlineThink.Len() > 0 && replay == llm.ReasoningReplayAll {
		existing, _ := item["content"].(string)
		wrapped := "<think>" + inlineThink.String() + "</think>"
		if existing != "" {
			item["content"] = wrapped + "\n" + existing
		} else {
			item["content"] = wrapped
		}
		return
	}
	if thinkText.Len() > 0 {
		if fieldName == "" {
			fieldName = "reasoning_content"
		}
		item[fieldName] = thinkText.String()
		return
	}
	if padMissing && replay == llm.ReasoningReplayAll {
		item["reasoning_content"] = ""
	}
}

// encodeResponsesReasoningItem 按当前回放档位将同源 Responses 助手 thinking 块编码为 reasoning input item，
// 严格拦截 Anthropic 签名或异源供应商密文跨协议串漏。
func encodeResponsesReasoningItem(c llm.Content, replay llm.ReasoningReplay, msgAPI, msgProvider, curProvider string) (map[string]any, bool) {
	if replay == llm.ReasoningReplayOmit {
		return nil, false
	}
	sameAPI := msgAPI == "" || msgAPI == string(llm.APIOpenAIResponses)
	sameProv := msgProvider == "" || curProvider == "" || strings.EqualFold(strings.TrimSpace(msgProvider), strings.TrimSpace(curProvider))
	if !sameAPI || !sameProv {
		return nil, false
	}
	id := ""
	if strings.HasPrefix(c.Signature, "rs_") {
		id = c.Signature
	}
	enc := c.EncryptedContent
	if id == "" && enc == "" {
		return nil, false
	}
	item := map[string]any{"type": "reasoning"}
	if id != "" {
		item["id"] = id
	}
	if enc != "" {
		item["encrypted_content"] = enc
	}
	summary := []map[string]any{}
	if strings.TrimSpace(c.Thinking) != "" {
		summary = append(summary, map[string]any{"type": "summary_text", "text": c.Thinking})
	}
	item["summary"] = summary
	return item, true
}

// applyChatThinkSegments 将流式 <think> 拆分结果统一写入 thinkBuf/textBuf 并触发对应流式回调。
func applyChatThinkSegments(
	segs []llm.ThinkSegment,
	thinkBuf, textBuf *strings.Builder,
	thinkField *string,
	firstWordAt *int64,
	emitted *bool,
	cb llm.StreamCallbacks,
) {
	for _, seg := range segs {
		*emitted = true
		if seg.Thinking {
			*thinkField = llm.ThinkTagField
			thinkBuf.WriteString(seg.Text)
			if cb.OnThinking != nil {
				cb.OnThinking(seg.Text)
			}
			continue
		}
		if *firstWordAt == 0 {
			*firstWordAt = time.Now().UnixMilli()
		}
		textBuf.WriteString(seg.Text)
		if cb.OnText != nil {
			cb.OnText(seg.Text)
		}
	}
}

// buildResponsesPayload 构造 OpenAI Responses /v1/responses 请求体并返回 SentParams 供 400 降级守卫使用。
func buildResponsesPayload(
	providerID, modelID, route string,
	maxTokens int,
	history []llm.Message,
	opts llm.StreamOptions,
	codec *llm.ToolNameCodec,
) (map[string]any, llm.SentParams, error) {
	isChatGPTPlan := route == llm.ProviderRouteChatGPTPlan
	toolNamespace := ""
	if isChatGPTPlan {
		toolNamespace = "plume"
	}
	replay := llm.GetReasoningReplay(providerID, modelID)
	input, err := encodeOpenAIResponsesInputCompat(
		history, opts.MediaDir, llm.SupportsImagesFlag(opts.SupportsImages), opts.ResponsesImageMode,
		toolNamespace, providerID, replay, codec,
	)
	if err != nil {
		return nil, llm.SentParams{}, err
	}
	payload := map[string]any{
		"model":  modelID,
		"input":  input,
		"stream": true,
		"store":  false,
	}
	// chatgpt-plan 订阅通道禁止发送 max_output_tokens / temperature / top_p。
	if !isChatGPTPlan {
		payload["max_output_tokens"] = maxTokens
	}
	if strings.TrimSpace(opts.System) != "" {
		payload["instructions"] = opts.System
	}
	sent := applyResponsesCompatParams(payload, providerID, modelID, opts, isChatGPTPlan)
	if wireTools := buildResponsesToolsPayload(opts.Tools, isChatGPTPlan, codec); len(wireTools) > 0 {
		payload["tools"] = wireTools
	}
	return payload, sent, nil
}
