// openai_wire.go 提供 OpenAI Chat Completions 与 Responses 协议共享的消息编码、tool_result 多模态图片适配与 Data URI 辅助。
package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func encodeOpenAIChatMessages(system string, history []llm.Message, mediaDir string, supportsImages bool) ([]map[string]any, error) {
	return encodeOpenAIChatMessagesCompat(system, history, mediaDir, supportsImages, llm.ReasoningReplayAll, false, nil)
}

func encodeOpenAIChatMessagesCompat(
	system string,
	history []llm.Message,
	mediaDir string,
	supportsImages bool,
	replay llm.ReasoningReplay,
	padMissing bool,
	codec *llm.ToolNameCodec,
) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(history)+1)
	if strings.TrimSpace(system) != "" {
		out = append(out, map[string]any{"role": "system", "content": system})
	}
	for _, msg := range llm.SanitizeHistory(history) {
		switch msg.Role {
		case llm.RoleUser:
			msgImgCount := countOpenAIMessageImages(msg.Content)
			var parts []map[string]any
			var toolResults []llm.Content
			for _, c := range msg.Content {
				switch c.Type {
				case "text":
					if c.Text != "" {
						parts = append(parts, map[string]any{"type": "text", "text": c.Text})
					}
				case "image":
					if !supportsImages {
						parts = append(parts, map[string]any{"type": "text", "text": llm.VisionOmittedPlaceholder})
						continue
					}
					dataURI, _, err := encodeImageDataURIWithMIME(c, mediaDir, msgImgCount)
					if err != nil {
						return nil, err
					}
					if dataURI != "" {
						parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURI}})
					}
				case "tool_result":
					if c.ToolUseID != "" {
						toolResults = append(toolResults, c)
					}
				}
			}
			var hoistedToolImages []map[string]any
			for _, tr := range toolResults {
				contentText := tr.Result
				if len(tr.Images) > 0 {
					for _, img := range tr.Images {
						if !supportsImages {
							contentText = appendLineText(contentText, llm.VisionOmittedPlaceholder)
							continue
						}
						dataURI, mt, err := encodeImageDataURIWithMIME(img, mediaDir, msgImgCount)
						if err != nil {
							return nil, err
						}
						if dataURI == "" {
							continue
						}
						contentText = appendLineText(contentText, fmt.Sprintf("[image %s: attached in the next message]", mt))
						hoistedToolImages = append(hoistedToolImages, map[string]any{
							"type":      "image_url",
							"image_url": map[string]any{"url": dataURI},
						})
					}
				}
				out = append(out, map[string]any{
					"role":         "tool",
					"tool_call_id": tr.ToolUseID,
					"content":      contentText,
				})
			}
			if len(hoistedToolImages) > 0 {
				imgMsgParts := make([]map[string]any, 0, 1+len(hoistedToolImages)+len(parts))
				imgMsgParts = append(imgMsgParts, map[string]any{
					"type": "text",
					"text": "Image(s) returned by the tool results above:",
				})
				imgMsgParts = append(imgMsgParts, hoistedToolImages...)
				// 若同一条 user 消息既含带图 tool_result 又含用户追问，合并为单条 user 消息避免连续双 user 触网关 400。
				imgMsgParts = append(imgMsgParts, parts...)
				out = append(out, map[string]any{"role": "user", "content": imgMsgParts})
			} else if len(parts) == 1 && parts[0]["type"] == "text" {
				out = append(out, map[string]any{"role": "user", "content": parts[0]["text"]})
			} else if len(parts) > 0 {
				out = append(out, map[string]any{"role": "user", "content": parts})
			}
		case llm.RoleAssistant:
			var text strings.Builder
			var toolCalls []map[string]any
			for _, c := range msg.Content {
				switch c.Type {
				case "text":
					text.WriteString(c.Text)
				case "tool_use":
					if c.ID != "" && c.Name != "" {
						toolCalls = append(toolCalls, map[string]any{
							"id":   c.ID,
							"type": "function",
							"function": map[string]any{
								"name":      codec.Encode(c.Name),
								"arguments": string(llm.ReplayToolArguments(c)),
							},
						})
					}
				}
			}
			if text.Len() == 0 && len(toolCalls) == 0 {
				continue
			}
			item := map[string]any{
				"role":    "assistant",
				"content": text.String(),
			}
			if len(toolCalls) > 0 {
				item["tool_calls"] = toolCalls
			}
			attachChatAssistantReasoning(item, msg, len(toolCalls) > 0, replay, padMissing)
			out = append(out, item)
		}
	}
	return out, nil
}

func encodeOpenAIResponsesInput(history []llm.Message, mediaDir string, supportsImages bool, imageMode string, toolNamespace string) ([]map[string]any, error) {
	return encodeOpenAIResponsesInputCompat(history, mediaDir, supportsImages, imageMode, toolNamespace, "", llm.ReasoningReplayAll, nil)
}

func encodeOpenAIResponsesInputCompat(
	history []llm.Message,
	mediaDir string,
	supportsImages bool,
	imageMode string,
	toolNamespace string,
	curProvider string,
	replay llm.ReasoningReplay,
	codec *llm.ToolNameCodec,
) ([]map[string]any, error) {
	lifted := strings.EqualFold(strings.TrimSpace(imageMode), "lifted")
	out := make([]map[string]any, 0, len(history))
	for _, msg := range llm.SanitizeHistory(history) {
		switch msg.Role {
		case llm.RoleUser:
			msgImgCount := countOpenAIMessageImages(msg.Content)
			var parts []map[string]any
			var liftedImages []map[string]any
			for _, c := range msg.Content {
				switch c.Type {
				case "text":
					if c.Text != "" {
						parts = append(parts, map[string]any{"type": "input_text", "text": c.Text})
					}
				case "image":
					if !supportsImages {
						parts = append(parts, map[string]any{"type": "input_text", "text": llm.ResponsesVisionOmittedPlaceholder})
						continue
					}
					dataURI, _, err := encodeImageDataURIWithMIME(c, mediaDir, msgImgCount)
					if err != nil {
						return nil, err
					}
					if dataURI != "" {
						parts = append(parts, map[string]any{"type": "input_image", "image_url": dataURI})
					}
				case "tool_result":
					if c.ToolUseID == "" {
						continue
					}
					outputVal, extraImgs, err := encodeResponsesToolResultOutput(c, mediaDir, responsesImageOpts{
						supportsImages: supportsImages,
						lifted:         lifted,
						batchCount:     msgImgCount,
					})
					if err != nil {
						return nil, err
					}
					out = append(out, map[string]any{
						"type":    "function_call_output",
						"call_id": c.ToolUseID,
						"output":  outputVal,
					})
					liftedImages = append(liftedImages, extraImgs...)
				}
			}
			if len(liftedImages) > 0 {
				msgParts := make([]map[string]any, 0, 1+len(liftedImages)+len(parts))
				msgParts = append(msgParts, map[string]any{
					"type": "input_text",
					"text": "Image(s) returned by the tool results above:",
				})
				msgParts = append(msgParts, liftedImages...)
				msgParts = append(msgParts, parts...)
				out = append(out, map[string]any{"type": "message", "role": "user", "content": msgParts})
			} else if len(parts) > 0 {
				out = append(out, map[string]any{"type": "message", "role": "user", "content": parts})
			}
		case llm.RoleAssistant:
			var parts []map[string]any
			flushAssistantText := func() {
				if len(parts) > 0 {
					out = append(out, map[string]any{"type": "message", "role": "assistant", "content": parts})
					parts = nil
				}
			}
			for _, c := range msg.Content {
				switch c.Type {
				case "thinking":
					if rItem, ok := encodeResponsesReasoningItem(c, replay, msg.API, msg.Provider, curProvider); ok {
						flushAssistantText()
						out = append(out, rItem)
					}
				case "text":
					if c.Text != "" {
						parts = append(parts, map[string]any{"type": "output_text", "text": c.Text})
					}
				case "tool_use":
					if c.ID != "" && c.Name != "" {
						// 保持原始块顺序：先输出之前的助手文本消息，再追加 function_call，避免块序倒置。
						flushAssistantText()
						callItem := map[string]any{
							"type":      "function_call",
							"call_id":   c.ID,
							"name":      codec.Encode(c.Name),
							"arguments": string(llm.ReplayToolArguments(c)),
						}
						if toolNamespace != "" {
							callItem["namespace"] = toolNamespace
						}
						out = append(out, callItem)
					}
				}
			}
			flushAssistantText()
		}
	}
	return out, nil
}

func countOpenAIMessageImages(parts []llm.Content) int {
	n := 0
	for _, p := range parts {
		if p.Type == "image" {
			n++
		} else if p.Type == "tool_result" {
			n += len(p.Images)
		}
	}
	return max(1, n)
}

type responsesImageOpts struct {
	supportsImages bool
	lifted         bool
	batchCount     int
}

func encodeResponsesToolResultOutput(tr llm.Content, mediaDir string, opts responsesImageOpts) (any, []map[string]any, error) {
	if len(tr.Images) == 0 {
		return tr.Result, nil, nil
	}
	if !opts.supportsImages {
		text := tr.Result
		for range tr.Images {
			text = appendLineText(text, llm.ResponsesVisionOmittedPlaceholder)
		}
		return text, nil, nil
	}
	if opts.lifted {
		text := tr.Result
		var hoisted []map[string]any
		for _, img := range tr.Images {
			dataURI, mt, err := encodeImageDataURIWithMIME(img, mediaDir, opts.batchCount)
			if err != nil {
				return nil, nil, err
			}
			if dataURI == "" {
				continue
			}
			text = appendLineText(text, fmt.Sprintf("[image %s: attached in the next message]", mt))
			hoisted = append(hoisted, map[string]any{"type": "input_image", "image_url": dataURI})
		}
		return text, hoisted, nil
	}

	var items []map[string]any
	if tr.Result != "" {
		items = append(items, map[string]any{"type": "input_text", "text": tr.Result})
	}
	hasImage := false
	for _, img := range tr.Images {
		dataURI, _, err := encodeImageDataURIWithMIME(img, mediaDir, opts.batchCount)
		if err != nil {
			return nil, nil, err
		}
		if dataURI == "" {
			continue
		}
		hasImage = true
		items = append(items, map[string]any{"type": "input_image", "image_url": dataURI})
	}
	if !hasImage {
		return tr.Result, nil, nil
	}
	return items, nil, nil
}

func encodeImageDataURIWithMIME(part llm.Content, mediaDir string, batchCount int) (string, string, error) {
	mt, data, err := llm.ResolveWireImageBase64Budget(part, mediaDir, batchCount)
	if err != nil || data == "" {
		return "", "", err
	}
	return "data:" + mt + ";base64," + data, mt, nil
}

func appendLineText(base, extra string) string {
	if base == "" {
		return extra
	}
	return base + "\n" + extra
}

func combineSSEErrorMessage(errCode, errType, message string) string {
	msg := strings.TrimSpace(message)
	if errType == "" || strings.EqualFold(errCode, errType) || strings.Contains(strings.ToLower(msg), strings.ToLower(errType)) {
		return msg
	}
	if msg == "" {
		return errType
	}
	return errType + ": " + msg
}

type httpStatusCoder interface {
	HTTPStatusCode() int
}

func resolveResponsesBearer(ctx context.Context, staticKey string, source func(context.Context) (string, error)) (string, error) {
	if source == nil {
		return staticKey, nil
	}
	tok, err := source(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) || errors.Is(err, context.DeadlineExceeded) {
			return "", llm.ClassifyTransportError(err)
		}
		var statusErr httpStatusCoder
		if errors.As(err, &statusErr) {
			code := statusErr.HTTPStatusCode()
			if code == http.StatusTooManyRequests || code >= 500 {
				return "", llm.ClassifyHTTPFailure(code, http.StatusText(code), nil, err.Error())
			}
		}
		return "", llm.Failure{Kind: llm.FailureFatal, Summary: locales.LlmAuthFailed(http.StatusUnauthorized), Detail: err.Error(), StatusCode: http.StatusUnauthorized}
	}
	return strings.TrimSpace(tok), nil
}

func buildResponsesToolsPayload(tools []llm.ToolDefinition, isChatGPTPlan bool, codec *llm.ToolNameCodec) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	wireTools := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		wireTools = append(wireTools, map[string]any{
			"type":        "function",
			"name":        codec.Encode(t.Name),
			"description": t.Description,
			"parameters":  t.InputSchema,
		})
	}
	if isChatGPTPlan {
		return []map[string]any{{
			"type":        "namespace",
			"name":        "plume",
			"description": "Tools available in this Plume session.",
			"tools":       wireTools,
		}}
	}
	return wireTools
}
