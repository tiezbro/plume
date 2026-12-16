// openai_responses.go 实现 OpenAI Responses 协议（/v1/responses）的流式调用客户端。
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

// errResponsesStreamDone 用于在收到终态 SSE 事件（response.completed/incomplete）后立即停止读取，
// 避免上游在终态事件后关闭或重置连接把已成功回复误判为流中断。
var errResponsesStreamDone = errors.New("responses stream done")

// OpenAIResponsesConfig 描述一个 OpenAI Responses 协议端点。
type OpenAIResponsesConfig struct {
	BaseURL     string
	APIKey      string
	TokenSource func(context.Context) (string, error)
	Model       string
	Provider    string
	Route       string
	MaxTokens   int
	Client      *http.Client
	Retry       *llm.RetryPolicy
	Sleep       func(context.Context, time.Duration) error
}

// OpenAIResponses 使用 `/v1/responses` 流式调用模型。
type OpenAIResponses struct {
	config OpenAIResponsesConfig
}

// NewOpenAIResponses 构造 OpenAI Responses 客户端。
func NewOpenAIResponses(config OpenAIResponsesConfig) *OpenAIResponses {
	return &OpenAIResponses{config: config}
}

// Stream 以默认选项流式调用模型。
func (o *OpenAIResponses) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return o.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

// StreamWithOptions 发起带思考档位、多模态工具结果、运行期 400 降级自愈与双轨热生效重试的 Responses 流式请求。
func (o *OpenAIResponses) StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	providerID := o.config.Provider
	if providerID == "" {
		providerID = "openai"
	}
	return runWithCompatRetry(ctx, providerID, o.config.Model, o.config.Retry, opts.Retry, opts.RetrySource, o.config.Sleep, cb,
		func(startedAt time.Time) (llm.Message, bool, llm.SentParams, error) {
			return o.streamOnce(ctx, history, opts, cb, startedAt)
		},
		func(errText string, sent *llm.SentParams) bool {
			return llm.LearnDroppedParam(providerID, o.config.Model, errText, sent)
		},
	)
}

func (o *OpenAIResponses) streamOnce(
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
		API:       string(llm.APIOpenAIResponses),
		Provider:  providerName,
		Model:     o.config.Model,
		Usage:     &llm.Usage{},
		StartedAt: startedAt.UnixMilli(),
	}

	var textBuf, refusalBuf strings.Builder
	var reasoning respReasoningTracker
	var sentParams llm.SentParams
	var toolOrder []string
	toolsByItem := map[string]*respToolAccum{}
	emitted := false

	finish := func(stopReason string, err error) (llm.Message, bool, llm.SentParams, error) {
		nowMs := time.Now().UnixMilli()
		reply.Timestamp = nowMs
		reply.FinishedAt = nowMs
		content := reasoning.toContents()
		if textBuf.Len() > 0 {
			content = append(content, llm.Content{Type: "text", Text: textBuf.String()})
		}
		for _, itemID := range toolOrder {
			tc := toolsByItem[itemID]
			if tc == nil || tc.name == "" {
				continue
			}
			content = append(content, tc.toContent())
		}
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

	codec := llm.NewToolNameCodec(opts.Tools, history)
	req, sent, err := o.newRequestCompat(ctx, providerName, history, opts, codec)
	sentParams = sent
	if err != nil {
		return failed(err)
	}
	client := o.config.Client
	if client == nil {
		client = llm.DefaultStreamHTTPClient
	}
	route := strings.TrimSpace(opts.Route)
	if route == "" {
		route = strings.TrimSpace(o.config.Route)
	}
	if route == llm.ProviderRouteChatGPTPlan && client.CheckRedirect == nil {
		// 因为 chatgpt-plan 携带 OAuth Bearer 令牌与对话正文，所以浅拷贝客户端并禁止自动跟随重定向，防止凭据外泄且不影响全局中转客户端。
		cloned := *client
		cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &cloned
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
	if ct := strings.TrimSpace(resp.Header.Get("content-type")); ct != "" {
		mediaType, _, parseErr := mime.ParseMediaType(ct)
		if parseErr != nil || !strings.EqualFold(mediaType, "text/event-stream") {
			return failed(llm.Failure{
				Kind:       llm.FailureUpstream,
				Summary:    locales.LlmServiceError(),
				Detail:     fmt.Sprintf("unexpected responses content-type: %s", ct),
				StatusCode: resp.StatusCode,
			})
		}
	}

	status, incompleteReason := "", ""
	err = llm.ReadEventsWithTimeout(ctx, resp.Body, opts.IdleTimeout, func(event string, data []byte) error {
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		var ev openAIResponsesEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return llm.Failure{
				Kind:    llm.FailureUpstream,
				Summary: locales.LlmStreamInterrupted(),
				Detail:  "invalid JSON in SSE event",
			}
		}
		evType := ev.Type
		if evType == "" {
			evType = event
		}
		switch evType {
		case "response.output_text.delta":
			if ev.Delta != "" {
				if reply.FirstWordAt == 0 {
					reply.FirstWordAt = time.Now().UnixMilli()
				}
				emitted = true
				textBuf.WriteString(ev.Delta)
				if cb.OnText != nil {
					cb.OnText(ev.Delta)
				}
			}
		case "response.refusal.delta":
			if ev.Delta != "" {
				emitted = true
				refusalBuf.WriteString(ev.Delta)
			}
		case "response.reasoning_summary_part.added":
			reasoning.addSeparator(ev.ItemID, ev.OutputIndex, cb)
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			reasoning.addDelta(ev.ItemID, ev.OutputIndex, ev.Delta, &emitted, cb)
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "reasoning" {
				reasoning.applyOutputItem(ev.OutputIndex, *ev.Item)
			}
			if ev.Item != nil && ev.Item.Type == "function_call" {
				itemID := ev.Item.ID
				if itemID == "" {
					itemID = ev.Item.CallID
				}
				tc := &respToolAccum{itemID: itemID, callID: ev.Item.CallID, name: codec.Decode(ev.Item.Name)}
				initArgs := strings.TrimSpace(ev.Item.Arguments)
				if initArgs != "" && initArgs != "null" && !llm.IsEmptyJSONObject([]byte(initArgs)) {
					tc.args.WriteString(initArgs)
				}
				toolsByItem[itemID] = tc
				toolOrder = append(toolOrder, itemID)
				emitted = true
				if cb.OnToolUseStart != nil && tc.name != "" {
					cb.OnToolUseStart(tc.resolvedID(), tc.name)
				}
			}
		case "response.function_call_arguments.delta":
			if tc := toolsByItem[ev.ItemID]; tc != nil && ev.Delta != "" {
				emitted = true
				tc.args.WriteString(ev.Delta)
				if cb.OnToolUseDelta != nil {
					cb.OnToolUseDelta(tc.resolvedID(), ev.Delta)
				}
			}
		case "response.function_call_arguments.done":
			if tc := toolsByItem[ev.ItemID]; tc != nil && ev.Arguments != "" && tc.args.Len() == 0 {
				tc.args.WriteString(ev.Arguments)
			}
		case "response.output_item.done":
			if ev.Item != nil && ev.Item.Type == "reasoning" {
				reasoning.applyOutputItem(ev.OutputIndex, *ev.Item)
			}
			if ev.Item != nil && ev.Item.Type == "function_call" {
				itemID := ev.Item.ID
				if itemID == "" {
					itemID = ev.Item.CallID
				}
				tc := toolsByItem[itemID]
				if tc == nil {
					tc = &respToolAccum{itemID: itemID, callID: ev.Item.CallID, name: codec.Decode(ev.Item.Name)}
					toolsByItem[itemID] = tc
					toolOrder = append(toolOrder, itemID)
				} else {
					if tc.callID == "" && ev.Item.CallID != "" {
						tc.callID = ev.Item.CallID
					}
					if tc.name == "" && ev.Item.Name != "" {
						tc.name = codec.Decode(ev.Item.Name)
					}
				}
				if ev.Item.Arguments != "" && tc.args.Len() == 0 {
					tc.args.WriteString(ev.Item.Arguments)
				}
				if !tc.emitted && tc.name != "" {
					emitted = true
					tc.emitted = true
					if cb.OnToolUse != nil {
						cb.OnToolUse(tc.toContent())
					}
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				for i, item := range ev.Response.Output {
					if item.Type == "reasoning" {
						idx := i
						reasoning.applyOutputItem(&idx, item)
					}
				}
				status = ev.Response.Status
				if ev.Response.IncompleteDetails != nil {
					incompleteReason = ev.Response.IncompleteDetails.Reason
				}
				if ev.Response.Usage != nil {
					u := ev.Response.Usage
					cacheRead, cacheWrite := 0, u.CacheWriteTokens
					if u.InputTokensDetails != nil {
						cacheRead = u.InputTokensDetails.CachedTokens
						if u.InputTokensDetails.CacheWriteTokens > 0 {
							cacheWrite = u.InputTokensDetails.CacheWriteTokens
						}
					}
					*reply.Usage = llm.NormalizeOpenAIUsage(u.InputTokens, u.OutputTokens, cacheRead, cacheWrite, nil)
				}
			}
			if status == "" {
				if evType == "response.incomplete" {
					status = "incomplete"
				} else {
					status = "completed"
				}
			}
			return errResponsesStreamDone
		case "response.failed":
			if ev.Response != nil && ev.Response.Error != nil {
				e := ev.Response.Error
				errCode := strings.TrimSpace(e.Code)
				errType := strings.TrimSpace(e.Type)
				if errCode == "" {
					errCode = errType
				}
				msg := combineSSEErrorMessage(errCode, errType, e.Message)
				if errCode != "" || msg != "" {
					return llm.ClassifyStreamEventError(errCode, msg)
				}
			}
			return llm.Failure{Kind: llm.FailureUpstream, Summary: locales.LlmDisconnectedNoStop()}
		case "error":
			if ev.Error != nil && (ev.Error.Message != "" || ev.Error.Code != "" || ev.Error.Type != "") {
				errCode := strings.TrimSpace(ev.Error.Code)
				errType := strings.TrimSpace(ev.Error.Type)
				if errCode == "" {
					errCode = errType
				}
				return llm.ClassifyStreamEventError(errCode, combineSSEErrorMessage(errCode, errType, ev.Error.Message))
			}
			// 兼容 OpenAI Responses 规范的扁平 ResponseErrorEvent（顶层 code/message 无嵌套 error 对象）。
			if strings.TrimSpace(ev.Code) != "" || strings.TrimSpace(ev.Message) != "" {
				return llm.ClassifyStreamEventError(strings.TrimSpace(ev.Code), ev.Message)
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errResponsesStreamDone) {
		return failed(err)
	}
	if refusalBuf.Len() > 0 && textBuf.Len() == 0 && len(toolOrder) == 0 {
		return failed(llm.Failure{Kind: llm.FailureFatal, Summary: locales.LlmServiceError(), Detail: strings.TrimSpace(refusalBuf.String())})
	}
	if status == "incomplete" && incompleteReason == "content_filter" {
		return failed(llm.Failure{Kind: llm.FailureFatal, Summary: locales.LlmServiceError(), Detail: "content_filter"})
	}
	if status == "incomplete" && incompleteReason != "max_output_tokens" {
		detail := strings.TrimSpace(incompleteReason)
		if detail == "" {
			detail = "response incomplete"
		}
		return failed(llm.Failure{
			Kind:    llm.FailureUpstream,
			Code:    "response_incomplete",
			Summary: locales.LlmStreamInterrupted(),
			Detail:  detail,
		})
	}
	if status == "" {
		return failed(llm.Failure{Kind: llm.FailureUpstream, Summary: locales.LlmDisconnectedNoStop()})
	}
	if cb.OnToolUse != nil {
		for _, itemID := range toolOrder {
			if tc := toolsByItem[itemID]; tc != nil && tc.name != "" && !tc.emitted {
				tc.emitted = true
				cb.OnToolUse(tc.toContent())
			}
		}
	}
	if len(toolOrder) > 0 {
		if status == "incomplete" && incompleteReason == "max_output_tokens" {
			return finish(llm.StopLength, nil)
		}
		return finish(llm.StopToolUse, nil)
	}
	if status == "incomplete" && incompleteReason == "max_output_tokens" {
		return finish(llm.StopLength, nil)
	}
	return finish(llm.StopDone, nil)
}

func (o *OpenAIResponses) newRequest(ctx context.Context, history []llm.Message, opts llm.StreamOptions) (*http.Request, error) {
	codec := llm.NewToolNameCodec(opts.Tools, history)
	req, _, err := o.newRequestCompat(ctx, o.config.Provider, history, opts, codec)
	return req, err
}

func (o *OpenAIResponses) newRequestCompat(
	ctx context.Context,
	providerID string,
	history []llm.Message,
	opts llm.StreamOptions,
	codec *llm.ToolNameCodec,
) (*http.Request, llm.SentParams, error) {
	maxTokens := resolveOpenAIMaxTokens(o.config.MaxTokens, opts)

	route := strings.TrimSpace(opts.Route)
	if route == "" {
		route = strings.TrimSpace(o.config.Route)
	}
	payload, sent, err := buildResponsesPayload(providerID, o.config.Model, route, maxTokens, history, opts, codec)
	if err != nil {
		return nil, sent, err
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, sent, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, llm.JoinURL(o.config.BaseURL, "/v1/responses"), bytes.NewReader(body))
	if err != nil {
		return nil, sent, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "text/event-stream")
	req.Header.Set("user-agent", "Plume")
	bearer, err := resolveResponsesBearer(ctx, o.config.APIKey, o.config.TokenSource)
	if err != nil {
		return nil, sent, err
	}
	if bearer != "" {
		req.Header.Set("authorization", "Bearer "+bearer)
	}
	return req, sent, nil
}
