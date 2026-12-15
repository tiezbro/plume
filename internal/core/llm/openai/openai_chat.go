// openai_chat.go 实现 OpenAI Chat Completions 协议（/v1/chat/completions）的流式调用客户端与工具调用拼装。
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

// OpenAIChatConfig 描述一个 OpenAI Chat Completions 协议端点。
type OpenAIChatConfig struct {
	BaseURL   string
	APIKey    string
	Model     string
	Provider  string
	MaxTokens int
	Client    *http.Client
	Retry     *llm.RetryPolicy
	Sleep     func(context.Context, time.Duration) error
}

// OpenAIChat 使用 `/v1/chat/completions` 流式调用模型，支持文本、思考增量、多模态工具结果与双轨重试。
type OpenAIChat struct {
	config OpenAIChatConfig
}

// NewOpenAIChat 构造 OpenAI Chat Completions 客户端。
func NewOpenAIChat(config OpenAIChatConfig) *OpenAIChat {
	return &OpenAIChat{config: config}
}

// Stream 以默认选项流式调用模型。
func (o *OpenAIChat) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return o.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

// StreamWithOptions 发起带思考档位、工具声明、运行期 400 降级自愈与双轨热生效重试的 Chat Completions 流式请求。
func (o *OpenAIChat) StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	providerID := o.config.Provider
	if providerID == "" {
		providerID = "openai"
	}
	return runWithCompatRetry(ctx, providerID, o.config.Model, o.config.Retry, opts.Retry, opts.RetrySource, o.config.Sleep, cb,
		func(startedAt time.Time) (llm.Message, bool, llm.SentParams, error) {
			return o.streamOnce(ctx, history, opts, cb, startedAt)
		},
		func(errText string, sent *llm.SentParams) bool {
			return llm.LearnDroppedParam(providerID, o.config.Model, errText, sent) ||
				llm.LearnReasoningPadding(providerID, o.config.Model, errText)
		},
	)
}

func (o *OpenAIChat) streamOnce(
	ctx context.Context,
	history []llm.Message,
	opts llm.StreamOptions,
	cb llm.StreamCallbacks,
	startedAt time.Time,
) (llm.Message, bool, llm.SentParams, error) {
	providerName := o.config.Provider
	if providerName == "" {
		providerName = "openai"
	}
	reply := llm.Message{
		Role:      llm.RoleAssistant,
		API:       string(llm.APIOpenAIChat),
		Provider:  providerName,
		Model:     o.config.Model,
		Usage:     &llm.Usage{},
		StartedAt: startedAt.UnixMilli(),
	}

	var textBuf, thinkBuf, refusalBuf strings.Builder
	var thinkField string
	thinkSplitter := llm.NewThinkTagSplitter()
	var sentParams llm.SentParams
	codec := llm.NewToolNameCodec(opts.Tools, history)
	var toolSlots []*chatToolAccum
	slotByIndex := map[int]*chatToolAccum{}
	slotByID := map[string]*chatToolAccum{}
	emitted := false

	findToolSlot := func(indexPtr *int, id string) *chatToolAccum {
		if id != "" {
			if existing, ok := slotByID[id]; ok {
				return existing
			}
		}
		if indexPtr != nil {
			idx := *indexPtr
			if existing, ok := slotByIndex[idx]; ok {
				// 若同一 index 携带不同非空 id，强制新开槽位防止多工具串台覆盖。
				if id == "" || existing.id == "" || existing.id == id {
					if id != "" && existing.id == "" {
						existing.id = id
						slotByID[id] = existing
					}
					return existing
				}
			}
			acc := &chatToolAccum{slotIdx: len(toolSlots), id: id}
			toolSlots = append(toolSlots, acc)
			slotByIndex[idx] = acc
			if id != "" {
				slotByID[id] = acc
			}
			return acc
		}
		// 缺省 index 时：有新 id 开新槽位，无 id 续写最后一个槽位。
		if id == "" && len(toolSlots) > 0 {
			return toolSlots[len(toolSlots)-1]
		}
		acc := &chatToolAccum{slotIdx: len(toolSlots), id: id}
		toolSlots = append(toolSlots, acc)
		if id != "" {
			slotByID[id] = acc
		}
		return acc
	}

	startTool := func(acc *chatToolAccum, final bool) {
		if acc.started || acc.name == "" {
			return
		}
		// 代理可能把工具名和参数同时拆片。仅当名称仍可能是某个声明的前缀时才暂缓回调。
		if !final {
			for _, tool := range opts.Tools {
				wire := codec.Encode(tool.Name)
				if wire != acc.name && strings.HasPrefix(wire, acc.name) {
					return
				}
			}
		}
		acc.started = true
		acc.emittedID = acc.id
		if acc.emittedID == "" {
			acc.emittedID = fmt.Sprintf("call_%d", acc.slotIdx)
		}
		if cb.OnToolUseStart != nil {
			cb.OnToolUseStart(acc.emittedID, codec.Decode(acc.name))
		}
		if cb.OnToolUseDelta != nil && acc.args.Len() > 0 {
			cb.OnToolUseDelta(acc.emittedID, acc.args.String())
		}
	}

	collectTools := func() []llm.Content {
		var out []llm.Content
		for i, tc := range toolSlots {
			if tc.name == "" {
				continue
			}
			// 保持与 OnToolUseStart/OnToolUseDelta 已派发的 emittedID 严格一致。
			id := tc.emittedID
			if id == "" {
				id = tc.id
			}
			if id == "" {
				id = fmt.Sprintf("call_%d", i)
			}
			raw := tc.args.String()
			normalized, malformed := llm.ParseToolArguments(raw)
			out = append(out, llm.Content{
				Type:           "tool_use",
				ID:             id,
				Name:           codec.Decode(tc.name),
				Input:          normalized,
				RawInput:       strings.TrimSpace(raw),
				InputMalformed: malformed,
			})
		}
		return out
	}

	finish := func(stopReason string, err error) (llm.Message, bool, llm.SentParams, error) {
		nowMs := time.Now().UnixMilli()
		reply.Timestamp = nowMs
		reply.FinishedAt = nowMs
		var content []llm.Content
		if thinkBuf.Len() > 0 {
			content = append(content, llm.Content{Type: "thinking", Thinking: thinkBuf.String(), ReasoningField: thinkField})
		}
		if textBuf.Len() > 0 {
			content = append(content, llm.Content{Type: "text", Text: textBuf.String()})
		}
		content = append(content, collectTools()...)
		if len(content) == 0 {
			content = append(content, llm.Content{Type: "text", Text: ""})
		}
		reply.Content = content
		reply.Usage.Total = reply.Usage.Input + reply.Usage.Output + reply.Usage.CacheRead + reply.Usage.CacheWrite
		reply.StopReason = stopReason
		if err != nil && stopReason == llm.StopError {
			reply.ErrorMessage = err.Error()
		}
		return reply, emitted, sentParams, err
	}
	failed := func(err error) (llm.Message, bool, llm.SentParams, error) {
		if ctx.Err() != nil {
			return finish(llm.StopAborted, nil)
		}
		return finish(llm.StopError, err)
	}

	req, sent, err := o.newRequestCompat(ctx, providerName, history, opts, codec)
	sentParams = sent
	if err != nil {
		return finish(llm.StopError, err)
	}
	client := o.config.Client
	if client == nil {
		client = llm.DefaultStreamHTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return failed(llm.ClassifyTransportError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return failed(llm.ClassifyHTTPFailure(resp.StatusCode, resp.Status, resp.Header, string(body)))
	}

	finishReason := ""
	sawDone := false
	err = llm.ReadEventsWithTimeout(ctx, resp.Body, opts.IdleTimeout, func(_ string, data []byte) error {
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return nil
		}
		if trimmed == "[DONE]" {
			sawDone = true
			return nil
		}
		var chunk openAIChatChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return nil
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return llm.ClassifyStreamEventError(chunk.Error.Type, chunk.Error.Message)
		}
		if chunk.Usage != nil {
			applyOpenAIChatUsage(reply.Usage, chunk.Usage)
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			d := choice.Delta
			if d.Refusal != "" {
				emitted = true
				refusalBuf.WriteString(d.Refusal)
			}
			reasoning, rField := extractChatReasoningDelta(d.ReasoningContent, d.Reasoning, d.ReasoningText)
			if reasoning != "" && thinkField == "" {
				thinkField = rField
			}
			if reasoning != "" {
				emitted = true
				thinkBuf.WriteString(reasoning)
				if cb.OnThinking != nil {
					cb.OnThinking(reasoning)
				}
			}
			if d.Content != "" {
				if thinkField != "" && thinkField != llm.ThinkTagField {
					if reply.FirstWordAt == 0 {
						reply.FirstWordAt = time.Now().UnixMilli()
					}
					emitted = true
					textBuf.WriteString(d.Content)
					if cb.OnText != nil {
						cb.OnText(d.Content)
					}
				} else {
					applyChatThinkSegments(thinkSplitter.Push(d.Content), &thinkBuf, &textBuf, &thinkField, &reply.FirstWordAt, &emitted, cb)
				}
			}
			for _, tc := range d.ToolCalls {
				acc := findToolSlot(tc.Index, tc.ID)
				if tc.Function.Name != "" {
					emitted = true
					acc.name += tc.Function.Name
					startTool(acc, false)
				}
				if tc.Function.Arguments != "" {
					emitted = true
					// 后续分片仅携带参数不再追加工具名时，说明前缀重合的合法名（如 bash vs bash_output）已完整，立即放行流式回调。
					if tc.Function.Name == "" && !acc.started && acc.name != "" {
						startTool(acc, true)
					}
					acc.args.WriteString(tc.Function.Arguments)
					if cb.OnToolUseDelta != nil && acc.emittedID != "" {
						cb.OnToolUseDelta(acc.emittedID, tc.Function.Arguments)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return failed(err)
	}
	// 无参数且名称恰好是另一工具前缀的调用（如空参 bash），在流正常结束时补发暂缓的回调。
	for _, acc := range toolSlots {
		startTool(acc, true)
	}
	applyChatThinkSegments(thinkSplitter.End(), &thinkBuf, &textBuf, &thinkField, &reply.FirstWordAt, &emitted, cb)
	if refusalBuf.Len() > 0 && textBuf.Len() == 0 && len(toolSlots) == 0 {
		return failed(llm.Failure{Kind: llm.FailureFatal, Summary: locales.LlmServiceError(), Detail: strings.TrimSpace(refusalBuf.String())})
	}

	dispatchTools := func() {
		if cb.OnToolUse != nil {
			for _, tool := range collectTools() {
				cb.OnToolUse(tool)
			}
		}
	}

	switch finishReason {
	case "tool_calls", "function_call":
		dispatchTools()
		return finish(llm.StopToolUse, nil)
	case "length":
		dispatchTools()
		return finish(llm.StopLength, nil)
	case "content_filter":
		return failed(llm.Failure{Kind: llm.FailureFatal, Summary: locales.LlmServiceError(), Detail: "content_filter"})
	case "":
		if !sawDone {
			return failed(llm.Failure{Kind: llm.FailureUpstream, Summary: locales.LlmDisconnectedNoStop()})
		}
		if len(toolSlots) > 0 {
			dispatchTools()
			return finish(llm.StopToolUse, nil)
		}
		if !emitted {
			return failed(llm.Failure{Kind: llm.FailureUpstream, Summary: locales.LlmDisconnectedNoStop()})
		}
		return finish(llm.StopDone, nil)
	default:
		dispatchTools()
		return finish(llm.StopDone, nil)
	}
}

func (o *OpenAIChat) newRequest(ctx context.Context, history []llm.Message, opts llm.StreamOptions) (*http.Request, error) {
	codec := llm.NewToolNameCodec(opts.Tools, history)
	req, _, err := o.newRequestCompat(ctx, o.config.Provider, history, opts, codec)
	return req, err
}

func (o *OpenAIChat) newRequestCompat(
	ctx context.Context,
	providerID string,
	history []llm.Message,
	opts llm.StreamOptions,
	codec *llm.ToolNameCodec,
) (*http.Request, llm.SentParams, error) {
	maxTokens := resolveOpenAIMaxTokens(o.config.MaxTokens, opts)

	replay := llm.GetReasoningReplay(providerID, o.config.Model)
	padMissing := llm.PadsMissingReasoning(providerID, o.config.Model)
	msgs, err := encodeOpenAIChatMessagesCompat(
		opts.System, history, opts.MediaDir, llm.SupportsImagesFlag(opts.SupportsImages), replay, padMissing, codec,
	)
	if err != nil {
		return nil, llm.SentParams{}, err
	}
	payload := map[string]any{
		"model":          o.config.Model,
		"messages":       msgs,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"max_tokens":     maxTokens,
	}
	sent := applyChatCompatParams(payload, providerID, o.config.Model, opts)
	if len(opts.Tools) > 0 {
		tools := make([]map[string]any, 0, len(opts.Tools))
		for _, t := range opts.Tools {
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        codec.Encode(t.Name),
					"description": t.Description,
					"parameters":  t.InputSchema,
				},
			})
		}
		payload["tools"] = tools
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, sent, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, llm.JoinURL(o.config.BaseURL, "/v1/chat/completions"), bytes.NewReader(body))
	if err != nil {
		return nil, sent, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "text/event-stream")
	req.Header.Set("user-agent", "Plume")
	if o.config.APIKey != "" {
		req.Header.Set("authorization", "Bearer "+o.config.APIKey)
	}
	return req, sent, nil
}
