// provider_ops.go 实现设置页「拉取模型列表」与「测试连接 / 单模型连通性探测」（对齐 Electron providers.ts）。
package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"plume/internal/core/llm"
	"plume/internal/core/llm/anthropic"
	"plume/internal/core/llm/openai"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	providerListingTimeout = 15 * time.Second
	providerAnswerTimeout  = 30 * time.Second
)

// NewProviderClient 根据供应商协议格式构造对应流式客户端（满足 agent.Model 接口）。
func NewProviderClient(p llm.ProviderConfig, modelID string, maxTokens int, client *http.Client) interface {
	Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error)
	StreamWithOptions(ctx context.Context, history []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error)
} {
	switch p.API {
	case llm.APIOpenAIResponses:
		return openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
			BaseURL:     p.BaseURL,
			APIKey:      p.APIKey,
			TokenSource: p.TokenSource,
			Model:       modelID,
			Provider:    p.ID,
			Route:       p.Route,
			MaxTokens:   maxTokens,
			Client:      client,
		})
	case llm.APIOpenAIChat:
		return openai.NewOpenAIChat(openai.OpenAIChatConfig{
			BaseURL:   p.BaseURL,
			APIKey:    p.APIKey,
			Model:     modelID,
			Provider:  p.ID,
			MaxTokens: maxTokens,
			Client:    client,
		})
	default:
		return anthropic.NewAnthropic(anthropic.AnthropicConfig{
			BaseURL:   p.BaseURL,
			APIKey:    p.APIKey,
			Model:     modelID,
			Provider:  p.ID,
			MaxTokens: maxTokens,
			Client:    client,
		})
	}
}

// FetchProviderModels 请求供应商 `/v1/models` 并解析 OpenAI `data`、中转 `models` 或纯字符串数组三种返回格式。
func FetchProviderModels(ctx context.Context, p llm.ProviderConfig, client *http.Client) llm.FetchModelsResult {
	client = llm.WrapProviderHTTPClient(client, providerListingTimeout)
	reqCtx, cancel := context.WithTimeout(ctx, providerListingTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, llm.JoinURL(p.BaseURL, "/v1/models"), nil)
	if err != nil {
		return llm.FetchModelsResult{Error: err.Error()}
	}
	req.Header.Set("user-agent", "Plume")
	if p.API == llm.APIAnthropicMessages {
		req.Header.Set("anthropic-version", "2023-06-01")
		if p.APIKey != "" {
			req.Header.Set("x-api-key", p.APIKey)
		}
	} else if p.APIKey != "" {
		req.Header.Set("authorization", "Bearer "+p.APIKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return llm.FetchModelsResult{Error: err.Error()}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return llm.FetchModelsResult{Error: err.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		detail := strings.TrimSpace(string(raw))
		if len(detail) > 200 {
			detail = detail[:200]
		}
		if detail == "" {
			detail = resp.Status
		}
		return llm.FetchModelsResult{Error: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, detail)}
	}

	ids, err := parseModelListJSON(raw)
	if err != nil {
		return llm.FetchModelsResult{Error: err.Error()}
	}
	return llm.FetchModelsResult{OK: true, Models: ids}
}

func parseModelListJSON(raw []byte) ([]string, error) {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	var plain []string
	if err := json.Unmarshal(raw, &plain); err == nil {
		for _, id := range plain {
			add(id)
		}
		sort.Strings(ids)
		return ids, nil
	}

	var envelope struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	for _, item := range envelope.Data {
		add(item.ID)
	}
	for _, item := range envelope.Models {
		if item.ID != "" {
			add(item.ID)
		} else {
			add(item.Name)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// ResolveProviderProbeModel 解析供应商连接探测将要使用的目标模型：
// 指定 targetModelID 时精确匹配，否则优先选择首个可对话模型，全是生图模型时回退首个模型。
func ResolveProviderProbeModel(p llm.ProviderConfig, targetModelID string) *llm.ProviderModel {
	if targetModelID != "" {
		for i := range p.Models {
			if p.Models[i].ModelID == targetModelID {
				m := p.Models[i]
				return &m
			}
		}
		return nil
	}
	if len(p.Models) == 0 {
		return nil
	}
	for i := range p.Models {
		if !llm.IsImageModel(p.Models[i]) {
			m := p.Models[i]
			return &m
		}
	}
	m := p.Models[0]
	return &m
}

// TestProviderConnection 向供应商发送与真实对话同构的探测请求：收到首个增量即取消并返回首字延迟。
// 仅在未指定目标模型且供应商尚未配置模型时，才回退请求 `/v1/models` 判断连通性，避免已有模型时额外串行等待 15s。
func TestProviderConnection(ctx context.Context, p llm.ProviderConfig, targetModelID string, client *http.Client) llm.ProviderTestResult {
	started := time.Now()
	if p.TokenSource != nil {
		tok, err := p.TokenSource(ctx)
		if err != nil {
			return llm.ProviderTestResult{OK: false, LatencyMs: time.Since(started).Milliseconds(), Message: err.Error()}
		}
		p.APIKey = strings.TrimSpace(tok)
	}

	model := ResolveProviderProbeModel(p, targetModelID)
	if targetModelID != "" && model == nil {
		return llm.ProviderTestResult{OK: false, LatencyMs: time.Since(started).Milliseconds(), Message: "model not found"}
	}

	var listedModels []string
	if model == nil {
		if listed := FetchProviderModels(ctx, p, client); listed.OK && len(listed.Models) > 0 {
			if len(listed.Models) > 200 {
				listedModels = listed.Models[:200]
			} else {
				listedModels = listed.Models
			}
		}
		if len(listedModels) > 0 {
			return llm.ProviderTestResult{
				OK:        true,
				LatencyMs: time.Since(started).Milliseconds(),
				Message:   fmt.Sprintf("%d models listed", len(listedModels)),
				Models:    listedModels,
			}
		}
		return llm.ProviderTestResult{
			OK:        false,
			LatencyMs: time.Since(started).Milliseconds(),
			Message:   "add a model first or configure a reachable /v1/models endpoint",
		}
	}

	if llm.IsImageModel(*model) {
		return testImageProviderModel(ctx, p, model.ModelID, client)
	}

	probeCtx, cancel := context.WithTimeout(ctx, providerAnswerTimeout)
	defer cancel()

	var answered atomic.Bool
	var answeredLatency atomic.Int64
	probeStart := time.Now()
	onFirst := func() {
		if answered.CompareAndSwap(false, true) {
			answeredLatency.Store(max(int64(1), time.Since(probeStart).Milliseconds()))
			cancel()
		}
	}

	noRetry := llm.NoRetryPolicy()
	supportsThinking := model.SupportsThinking
	thinkingOpts := llm.ModelThinkingOptions(supportsThinking, model.ThinkingOptions)
	probeThinking := llm.ThinkingOff
	probeMaxTokens := 64
	if supportsThinking {
		probeThinking = defaultModelThinkingEffort(thinkingOpts)
		if p.API == llm.APIAnthropicMessages {
			probeThinking, thinkingOpts, probeMaxTokens = clampAnthropicProbeThinking(model, probeThinking, thinkingOpts)
		} else {
			// OpenAI 思考模型若只给 64 token 容易全耗在 reasoning 或被网关拒收，给足最小探测窗口（首字即取消）。
			probeMaxTokens = 256
			if model.MaxOutputTokens > 0 && model.MaxOutputTokens < probeMaxTokens {
				probeMaxTokens = model.MaxOutputTokens
			}
		}
	} else if model.MaxOutputTokens > 0 && model.MaxOutputTokens < probeMaxTokens {
		probeMaxTokens = model.MaxOutputTokens
	}
	streamClient := NewProviderClient(p, model.ModelID, probeMaxTokens, client)
	history := []llm.Message{{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: "hi"}},
		Timestamp: probeStart.UnixMilli(),
	}}
	reply, err := streamClient.StreamWithOptions(probeCtx, history, llm.StreamOptions{
		Thinking:         probeThinking,
		SupportsThinking: &supportsThinking,
		ThinkingOptions:  thinkingOpts,
		MaxTokens:        probeMaxTokens,
		Retry:            &noRetry,
		Route:            p.Route,
	}, llm.StreamCallbacks{
		OnText:         func(string) { onFirst() },
		OnThinking:     func(string) { onFirst() },
		OnToolUseStart: func(string, string) { onFirst() },
	})

	if answered.Load() {
		name := model.Name
		if name == "" {
			name = model.ModelID
		}
		return llm.ProviderTestResult{
			OK:        true,
			LatencyMs: answeredLatency.Load(),
			Message:   name,
			Models:    listedModels,
		}
	}
	latency := time.Since(probeStart).Milliseconds()
	if err == nil && reply.StopReason != llm.StopError && reply.StopReason != llm.StopAborted {
		name := model.Name
		if name == "" {
			name = model.ModelID
		}
		return llm.ProviderTestResult{OK: true, LatencyMs: max(int64(1), latency), Message: name, Models: listedModels}
	}
	msg := reply.ErrorMessage
	if msg == "" && err != nil {
		msg = err.Error()
	}
	if msg == "" {
		msg = "no response before timeout"
	}
	return llm.ProviderTestResult{OK: false, LatencyMs: latency, Message: msg, Models: listedModels}
}

func defaultModelThinkingEffort(options []llm.ThinkingOption) llm.ThinkingEffort {
	for _, opt := range options {
		if opt.IsDefault {
			return opt.ID
		}
	}
	if len(options) > 0 {
		return llm.ResolveThinkingOption(llm.ThinkingMedium, options).ID
	}
	return llm.ThinkingOff
}

// clampAnthropicProbeThinking 确保 Anthropic 探活请求满足 budget_tokens < max_tokens <= model.MaxOutputTokens，
// 避免小上限模型（如 8192）在默认 medium/high 档位下被自动抬高超过模型硬上限而返回 400。
func clampAnthropicProbeThinking(model *llm.ProviderModel, effort llm.ThinkingEffort, opts []llm.ThinkingOption) (llm.ThinkingEffort, []llm.ThinkingOption, int) {
	if effort == llm.ThinkingOff {
		maxTok := 64
		if model.MaxOutputTokens > 0 && model.MaxOutputTokens < maxTok {
			maxTok = model.MaxOutputTokens
		}
		return llm.ThinkingOff, opts, maxTok
	}
	limit := model.MaxOutputTokens
	if limit <= 0 {
		limit = llm.DefaultMaxOutputTokens
	}
	if limit <= 1088 {
		return llm.ThinkingOff, opts, min(limit, 64)
	}
	budget := llm.ThinkingBudget(effort)
	for _, opt := range opts {
		if opt.ID == effort && opt.BudgetTokens > 0 {
			budget = opt.BudgetTokens
			break
		}
	}
	maxBudget := limit - 64
	if budget <= 0 || budget > maxBudget {
		budget = min(1024, maxBudget)
		cloned := append([]llm.ThinkingOption(nil), opts...)
		updated := false
		for i := range cloned {
			if cloned[i].ID == effort {
				cloned[i].BudgetTokens = budget
				updated = true
				break
			}
		}
		if !updated {
			cloned = append(cloned, llm.ThinkingOption{ID: effort, BudgetTokens: budget})
		}
		opts = cloned
	}
	return effort, opts, min(limit, budget+64)
}
