// anthropic_wire.go 负责 Anthropic HTTP 请求构造、cache_control 断点、多模态 tool_result 编码与协议数据结构。
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"plume/internal/core/llm"
	"strings"
)

var ephemeralCacheControl = &anthropicCacheControl{Type: "ephemeral"}

func (a *Anthropic) newRequest(ctx context.Context, history []llm.Message, opts llm.StreamOptions) (*http.Request, error) {
	codec := llm.NewToolNameCodec(opts.Tools, history)
	return a.newRequestWithCodec(ctx, history, opts, codec)
}

func (a *Anthropic) newRequestWithCodec(
	ctx context.Context,
	history []llm.Message,
	opts llm.StreamOptions,
	codec *llm.ToolNameCodec,
) (*http.Request, error) {
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = a.config.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = llm.DefaultMaxTokens
	}

	supportsThinking := opts.SupportsThinking == nil || *opts.SupportsThinking
	effort := llm.EffectiveThinking(opts.Thinking, supportsThinking, opts.ThinkingOptions)
	var thinkingCfg *anthropicThinkingConfig
	var outputConfig *anthropicOutputConfig
	if supportsThinking && effort != llm.ThinkingOff {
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
		if llm.ThinkingEffortOnly(a.config.Model) || strings.Contains(strings.ToLower(a.config.Model), "glm-5.3") {
			outputConfig = &anthropicOutputConfig{Effort: llm.MapAnthropicEffort(effort)}
		} else if budget > 0 {
			thinkingCfg = &anthropicThinkingConfig{Type: "enabled", BudgetTokens: budget}
			if maxTokens <= budget {
				maxTokens = budget + llm.DefaultMaxTokens
			}
		}
	} else if supportsThinking && opts.SupportsThinking != nil && !llm.ThinkingAlwaysOn(a.config.Model) {
		thinkingCfg = &anthropicThinkingConfig{Type: "disabled"}
	}

	supportsImages := llm.SupportsImagesFlag(opts.SupportsImages)
	sanitized := llm.SanitizeHistory(history)
	messages := make([]anthropicMessage, 0, len(sanitized))
	for _, message := range sanitized {
		blocks, err := encodeAnthropicBlocks(message, opts.MediaDir, supportsImages, codec)
		if err != nil {
			return nil, err
		}
		if len(blocks) == 0 {
			continue
		}
		// 若中间某条纯图消息因磁盘文件缺失被跳过，重新合并可能相邻的同角色消息并保持 thinking 前置。
		if n := len(messages); n > 0 && messages[n-1].Role == message.Role {
			messages[n-1].Content = append(messages[n-1].Content, blocks...)
			if message.Role == llm.RoleAssistant {
				messages[n-1].Content = llm.OrderThinkingFirst(messages[n-1].Content, isWireThinkingBlock)
			}
			continue
		}
		messages = append(messages, anthropicMessage{
			Role:    message.Role,
			Content: blocks,
		})
	}

	// 按旧版契约：system、tools 末项与末尾至多 2 条对话消息各挂 1 处 ephemeral cache_control（上限 4 处）。
	applyAnthropicMessageCacheBreakpoints(messages, 2)

	var systemBlocks []anthropicSystemBlock
	if strings.TrimSpace(opts.System) != "" {
		systemBlocks = []anthropicSystemBlock{{
			Type:         "text",
			Text:         opts.System,
			CacheControl: ephemeralCacheControl,
		}}
	}
	var tools []anthropicTool
	if len(opts.Tools) > 0 {
		tools = make([]anthropicTool, len(opts.Tools))
		for i, t := range opts.Tools {
			tools[i] = anthropicTool{
				Name:        codec.Encode(t.Name),
				Description: t.Description,
				InputSchema: t.InputSchema,
			}
		}
		tools[len(tools)-1].CacheControl = ephemeralCacheControl
	}
	var meta *anthropicMetadata
	if strings.TrimSpace(opts.SessionID) != "" {
		meta = &anthropicMetadata{UserID: strings.TrimSpace(opts.SessionID)}
	}

	body, err := json.Marshal(anthropicRequest{
		Model:        a.config.Model,
		MaxTokens:    maxTokens,
		System:       systemBlocks,
		Stream:       true,
		Thinking:     thinkingCfg,
		OutputConfig: outputConfig,
		Tools:        tools,
		Messages:     messages,
		Metadata:     meta,
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, llm.JoinURL(a.config.BaseURL, "/v1/messages"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("content-type", "application/json")
	request.Header.Set("accept", "text/event-stream")
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("user-agent", "Plume")
	request.Header.Set("x-api-key", a.config.APIKey)
	return request, nil
}

func applyAnthropicMessageCacheBreakpoints(messages []anthropicMessage, maxBreakpoints int) {
	placed := 0
	for i := len(messages) - 1; i >= 0 && placed < maxBreakpoints; i-- {
		blocks := messages[i].Content
		for j := len(blocks) - 1; j >= 0; j-- {
			if blocks[j].Type == "thinking" || blocks[j].Type == "redacted_thinking" {
				continue
			}
			// Anthropic 禁止对空内容块挂 cache_control（如空 tool_result 或空 text）。
			if isEmptyAnthropicBlock(blocks[j]) {
				continue
			}
			blocks[j].CacheControl = ephemeralCacheControl
			placed++
			break
		}
	}
}

func isEmptyAnthropicBlock(b anthropicContentBlock) bool {
	switch b.Type {
	case "text":
		return strings.TrimSpace(b.Text) == ""
	case "tool_result":
		if s, ok := b.Content.(string); ok {
			return s == ""
		}
		return b.Content == nil
	default:
		return false
	}
}

func encodeAnthropicBlocks(
	message llm.Message, mediaDir string, supportsImages bool, codec *llm.ToolNameCodec,
) ([]anthropicContentBlock, error) {
	blocks := make([]anthropicContentBlock, 0, len(message.Content))
	var hoistedImages []anthropicContentBlock
	msgImageCount := countMessageImages(message.Content)

	for _, part := range message.Content {
		switch part.Type {
		case "thinking":
			if message.Role == llm.RoleAssistant && part.Thinking != "" && part.Signature != "" &&
				part.EncryptedContent == "" && part.ReasoningField == "" &&
				(message.API == "" || message.API == string(llm.APIAnthropicMessages)) &&
				!strings.HasPrefix(part.Signature, "rs_") {
				blocks = append(blocks, anthropicContentBlock{
					Type:      "thinking",
					Thinking:  part.Thinking,
					Signature: part.Signature,
				})
			}
		case "tool_use":
			if message.Role == llm.RoleAssistant && part.ID != "" && part.Name != "" {
				blocks = append(blocks, anthropicContentBlock{
					Type:  "tool_use",
					ID:    part.ID,
					Name:  codec.Encode(part.Name),
					Input: llm.ReplayToolArguments(part),
				})
			}
		case "tool_result":
			if message.Role == llm.RoleUser && part.ToolUseID != "" {
				block, hoisted, err := encodeAnthropicToolResult(part, mediaDir, supportsImages, msgImageCount)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, block)
				hoistedImages = append(hoistedImages, hoisted...)
			}
		case "image":
			if message.Role != llm.RoleUser {
				continue
			}
			if !supportsImages {
				blocks = append(blocks, anthropicContentBlock{Type: "text", Text: llm.VisionOmittedPlaceholder})
				continue
			}
			mt, data, err := llm.ResolveWireImageBase64Budget(part, mediaDir, msgImageCount)
			if err != nil {
				return nil, err
			}
			normMT, ok := llm.NormalizeAnthropicImageMediaType(mt)
			if !ok || data == "" {
				continue
			}
			blocks = append(blocks, anthropicContentBlock{
				Type: "image",
				Source: &anthropicImageSource{
					Type:      "base64",
					MediaType: normMT,
					Data:      data,
				},
			})
		case "text":
			if part.Text != "" {
				blocks = append(blocks, anthropicContentBlock{Type: "text", Text: part.Text})
			}
		}
	}
	if len(hoistedImages) > 0 {
		blocks = append(blocks, hoistedImages...)
	}
	return blocks, nil
}

func countMessageImages(parts []llm.Content) int {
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

func encodeAnthropicToolResult(part llm.Content, mediaDir string, supportsImages bool, batchCount int) (anthropicContentBlock, []anthropicContentBlock, error) {
	block := anthropicContentBlock{
		Type:      "tool_result",
		ToolUseID: part.ToolUseID,
		IsError:   part.IsError,
	}
	if len(part.Images) == 0 {
		text := part.Result
		if part.IsError && strings.TrimSpace(text) == "" {
			text = "Tool failed with no output."
		}
		block.Content = text
		return block, nil, nil
	}
	if !supportsImages {
		text := part.Result
		for range part.Images {
			if text != "" {
				text += "\n"
			}
			text += llm.VisionOmittedPlaceholder
		}
		block.Content = text
		return block, nil, nil
	}

	var imgBlocks []anthropicContentBlock
	var imgParts []anthropicToolResultPart
	for _, img := range part.Images {
		mt, data, err := llm.ResolveWireImageBase64Budget(img, mediaDir, batchCount)
		if err != nil {
			return anthropicContentBlock{}, nil, err
		}
		normMT, ok := llm.NormalizeAnthropicImageMediaType(mt)
		if !ok || data == "" {
			continue
		}
		src := &anthropicImageSource{Type: "base64", MediaType: normMT, Data: data}
		imgBlocks = append(imgBlocks, anthropicContentBlock{Type: "image", Source: src})
		imgParts = append(imgParts, anthropicToolResultPart{Type: "image", Source: src})
	}
	if len(imgParts) == 0 {
		text := part.Result
		if part.IsError && strings.TrimSpace(text) == "" {
			text = "Tool failed with no output."
		}
		block.Content = text
		return block, nil, nil
	}
	// Anthropic API 不允许 is_error=true 的 tool_result 内嵌图片块，必须提升至该 user 消息的 tool_result 之后。
	if part.IsError {
		text := part.Result
		if strings.TrimSpace(text) == "" {
			text = "Tool failed with no output."
		}
		block.Content = text
		return block, imgBlocks, nil
	}

	parts := make([]anthropicToolResultPart, 0, 1+len(imgParts))
	if part.Result != "" {
		parts = append(parts, anthropicToolResultPart{Type: "text", Text: part.Result})
	}
	parts = append(parts, imgParts...)
	block.Content = parts
	return block, nil, nil
}

func isWireThinkingBlock(b anthropicContentBlock) bool {
	return b.Type == "thinking"
}
