// anthropic.go 实现 Anthropic Messages API 客户端配置、双轨流式调用入口与单次 SSE 流解析主循环。
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

// Anthropic 的 Messages 协议，`api` 字段记的名字和旧实现一致。
const anthropicAPI = "anthropic-messages"

// AnthropicConfig 是一个 Anthropic Messages 协议的端点。
type AnthropicConfig struct {
	// BaseURL 不带 `/v1/messages`；以 `/v1` 结尾也行。
	BaseURL string
	APIKey  string
	Model   string
	// Provider 记录写入消息与费用账本的供应商 ID；为空时默认 `"anthropic"`。
	Provider string
	// MaxTokens 为 0 时用 defaultMaxTokens。
	MaxTokens int
	// Client 为空时用带连接与响应头超时的 defaultStreamHTTPClient。
	Client *http.Client
	// Retry 为空时使用默认重试策略。
	Retry *llm.RetryPolicy
	// Sleep 可在测试中替换，避免真实等待。
	Sleep func(context.Context, time.Duration) error
}

// Anthropic 用 Messages 协议流式调模型。
type Anthropic struct {
	config AnthropicConfig
}

// NewAnthropic 根据指定配置构造 Anthropic Messages 协议流式客户端实例。
func NewAnthropic(config AnthropicConfig) *Anthropic {
	return &Anthropic{config: config}
}

// Stream 是默认选项下的流式调用入口，保持向后兼容。
func (a *Anthropic) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return a.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

// StreamWithOptions 发一次带缓存断点、思考块、多模态工具结果与双轨重试支持的流式请求。
func (a *Anthropic) StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	return llm.RunWithStreamRetry(ctx, a.config.Retry, opts.Retry, opts.RetrySource, a.config.Sleep, cb, func(startedAt time.Time) (llm.Message, bool, error) {
		return a.streamOnce(ctx, history, opts, cb, startedAt)
	})
}

type streamBlock struct {
	index       int
	kind        string // "text" | "thinking" | "tool_use"
	id          string
	name        string
	text        strings.Builder
	thinking    strings.Builder
	signature   strings.Builder
	inputJSON   strings.Builder
	toolEmitted bool
}

func (b *streamBlock) toToolUseContent() llm.Content {
	raw := b.inputJSON.String()
	normalized, malformed := llm.ParseToolArguments(raw)
	return llm.Content{
		Type:           "tool_use",
		ID:             b.id,
		Name:           b.name,
		Input:          normalized,
		RawInput:       strings.TrimSpace(raw),
		InputMalformed: malformed,
	}
}

func (a *Anthropic) streamOnce(
	ctx context.Context,
	history []llm.Message,
	opts llm.StreamOptions,
	cb llm.StreamCallbacks,
	startedAt time.Time,
) (llm.Message, bool, error) {
	provider := strings.TrimSpace(a.config.Provider)
	if provider == "" {
		provider = "anthropic"
	}
	reply := llm.Message{
		Role:      llm.RoleAssistant,
		API:       anthropicAPI,
		Provider:  provider,
		Model:     a.config.Model,
		Usage:     &llm.Usage{},
		StartedAt: startedAt.UnixMilli(),
	}
	var blocks []*streamBlock
	ensureBlock := func(index int, kind string) *streamBlock {
		for i := len(blocks) - 1; i >= 0; i-- {
			if blocks[i].index == index && blocks[i].kind == kind {
				return blocks[i]
			}
		}
		b := &streamBlock{index: index, kind: kind}
		blocks = append(blocks, b)
		return b
	}
	findLatestByIndex := func(index int) *streamBlock {
		for i := len(blocks) - 1; i >= 0; i-- {
			if blocks[i].index == index {
				return blocks[i]
			}
		}
		return nil
	}
	emitted := false

	buildContent := func() []llm.Content {
		var content []llm.Content
		for _, b := range blocks {
			switch b.kind {
			case "thinking":
				if b.thinking.Len() > 0 {
					content = append(content, llm.Content{
						Type:      "thinking",
						Thinking:  b.thinking.String(),
						Signature: b.signature.String(),
					})
				}
			case "tool_use":
				if b.id != "" && b.name != "" {
					content = append(content, b.toToolUseContent())
				}
			default:
				if b.text.Len() > 0 {
					content = append(content, llm.Content{Type: "text", Text: b.text.String()})
				}
			}
		}
		if len(content) == 0 {
			content = append(content, llm.Content{Type: "text", Text: ""})
		}
		return content
	}

	finish := func(stopReason string, err error) (llm.Message, bool, error) {
		nowMs := time.Now().UnixMilli()
		reply.Timestamp = nowMs
		reply.FinishedAt = nowMs
		reply.Content = buildContent()
		reply.Usage.Total = reply.Usage.Input + reply.Usage.Output + reply.Usage.CacheRead + reply.Usage.CacheWrite
		reply.StopReason = stopReason
		if err != nil && stopReason == llm.StopError {
			reply.ErrorMessage = err.Error()
		}
		return reply, emitted, err
	}
	failed := func(err error) (llm.Message, bool, error) {
		if ctx.Err() != nil {
			return finish(llm.StopAborted, nil)
		}
		return finish(llm.StopError, err)
	}

	codec := llm.NewToolNameCodec(opts.Tools, history)
	request, err := a.newRequestWithCodec(ctx, history, opts, codec)
	if err != nil {
		return finish(llm.StopError, err)
	}
	client := a.config.Client
	if client == nil {
		client = llm.DefaultStreamHTTPClient
	}
	response, err := client.Do(request)
	if err != nil {
		return failed(llm.ClassifyTransportError(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
		return failed(llm.ClassifyHTTPFailure(response.StatusCode, response.Status, response.Header, string(body)))
	}

	stopReason := ""
	err = llm.ReadEventsWithTimeout(ctx, response.Body, opts.IdleTimeout, func(event string, data []byte) error {
		var payload anthropicEvent
		if err := json.Unmarshal(data, &payload); err != nil {
			return llm.Failure{
				Kind:    llm.FailureUpstream,
				Summary: locales.LlmBadStreamEvent(event),
				Detail:  err.Error(),
			}
		}
		switch payload.Type {
		case "message_start":
			if usage := payload.Message.Usage; usage != nil {
				reply.Usage.Input = usage.InputTokens
				reply.Usage.CacheRead = usage.CacheReadInputTokens
				reply.Usage.CacheWrite = usage.CacheCreationInputTokens
				reply.Usage.Output = usage.OutputTokens
			}
		case "content_block_start":
			cbStart := payload.ContentBlock
			if cbStart != nil {
				b := ensureBlock(payload.Index, cbStart.Type)
				b.kind = cbStart.Type
				if cbStart.Type == "tool_use" {
					b.id = cbStart.ID
					b.name = codec.Decode(cbStart.Name)
					if cb.OnToolUseStart != nil && b.id != "" {
						cb.OnToolUseStart(b.id, b.name)
					}
					trimmedInput := bytes.TrimSpace(cbStart.Input)
					if len(trimmedInput) > 0 && !bytes.Equal(trimmedInput, []byte("null")) && !llm.IsEmptyJSONObject(trimmedInput) {
						b.inputJSON.Write(trimmedInput)
						if cb.OnToolUseDelta != nil && b.id != "" {
							cb.OnToolUseDelta(b.id, string(trimmedInput))
						}
					}
					emitted = true
				}
			}
		case "content_block_delta":
			switch payload.Delta.Type {
			case "text_delta":
				if payload.Delta.Text != "" {
					if reply.FirstWordAt == 0 {
						reply.FirstWordAt = time.Now().UnixMilli()
					}
					emitted = true
					b := ensureBlock(payload.Index, "text")
					b.text.WriteString(payload.Delta.Text)
					if cb.OnText != nil {
						cb.OnText(payload.Delta.Text)
					}
				}
			case "thinking_delta":
				if payload.Delta.Thinking != "" {
					emitted = true
					b := ensureBlock(payload.Index, "thinking")
					b.thinking.WriteString(payload.Delta.Thinking)
					if cb.OnThinking != nil {
						cb.OnThinking(payload.Delta.Thinking)
					}
				}
			case "signature_delta":
				if payload.Delta.Signature != "" {
					b := ensureBlock(payload.Index, "thinking")
					b.signature.WriteString(payload.Delta.Signature)
				}
			case "input_json_delta":
				if payload.Delta.PartialJSON != "" {
					emitted = true
					b := ensureBlock(payload.Index, "tool_use")
					b.inputJSON.WriteString(payload.Delta.PartialJSON)
					if cb.OnToolUseDelta != nil && b.id != "" {
						cb.OnToolUseDelta(b.id, payload.Delta.PartialJSON)
					}
				}
			}
		case "content_block_stop":
			if b := findLatestByIndex(payload.Index); b != nil && b.kind == "tool_use" && b.id != "" && b.name != "" && !b.toolEmitted {
				b.toolEmitted = true
				if cb.OnToolUse != nil {
					cb.OnToolUse(b.toToolUseContent())
				}
			}
		case "message_delta":
			if payload.Delta.StopReason != "" {
				stopReason = payload.Delta.StopReason
			}
			if payload.Usage != nil {
				reply.Usage.Output = payload.Usage.OutputTokens
			}
		case "error":
			return llm.ClassifyStreamEventError(payload.Error.Type, payload.Error.Message)
		}
		return nil
	})
	if err != nil {
		return failed(err)
	}
	if stopReason == "" {
		return failed(llm.Failure{Kind: llm.FailureUpstream, Summary: locales.LlmDisconnectedNoStop()})
	}
	// 仅在确认流正常到达终态（stopReason 非空）后，为省略 content_block_stop 的代理补发 OnToolUse。
	if cb.OnToolUse != nil {
		for _, b := range blocks {
			if b.kind == "tool_use" && b.id != "" && b.name != "" && !b.toolEmitted {
				b.toolEmitted = true
				cb.OnToolUse(b.toToolUseContent())
			}
		}
	}
	switch stopReason {
	case "tool_use":
		return finish(llm.StopToolUse, nil)
	case "max_tokens":
		return finish(llm.StopLength, nil)
	default:
		return finish(llm.StopDone, nil)
	}
}
