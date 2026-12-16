// source_validate.go 提供托管供应商源的严格路由校验、只读连接锁定检查与深拷贝辅助。
package providers

import (
	"fmt"
	"net/url"
	"strings"

	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
)

func isExactChatGPTBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if !strings.EqualFold(u.Host, "api.openai.com") {
		return false
	}
	return strings.TrimRight(u.Path, "/") == "/v1"
}

func normalizeManagedProvider(src ProviderSource, raw llm.ProviderConfig) (llm.ProviderConfig, error) {
	raw.ManagedBy = src.ID()
	clean, err := llm.ValidateProvider(raw)
	if err != nil {
		return llm.ProviderConfig{}, err
	}
	clean.ManagedBy = src.ID()
	// 托管供应商常将凭据留在插件侧并通过 TokenSource 按需拉取，不可用空 APIKey 覆写 HasKey。
	clean.HasKey = strings.TrimSpace(clean.APIKey) != "" || raw.HasKey || clean.TokenSource != nil

	if clean.Route == llm.ProviderRouteChatGPTPlan {
		if clean.API != llm.APIOpenAIResponses {
			return llm.ProviderConfig{}, fmt.Errorf("%w: api must be %s", ErrInvalidChatGPTPlan, llm.APIOpenAIResponses)
		}
		if !isExactChatGPTBaseURL(clean.BaseURL) {
			return llm.ProviderConfig{}, fmt.Errorf("%w: baseUrl must be %s", ErrInvalidChatGPTPlan, ChatGPTBaseURL)
		}
		capable, ok := src.(FailureCapableSource)
		if !ok || !capable.SupportsFailureCallback() {
			return llm.ProviderConfig{}, fmt.Errorf("%w: source must support failure pause callback", ErrInvalidChatGPTPlan)
		}
		clean.BaseURL = ChatGPTBaseURL
		clean.ReadOnlyConnection = true
		// chatgpt-plan 订阅模型强制记为全 0 价（不回填目录价），使 spend 统计记 cost=0, priced=1。
		for i := range clean.Models {
			clean.Models[i].Pricing = llm.ZeroPricing()
		}
		return clean, nil
	}

	// 非套餐托管供应商：先清洗非法/NaN 价格，若无有效价格则按目录自动补价。
	for i := range clean.Models {
		clean.Models[i].Pricing = llm.SanitizePricing(clean.Models[i].Pricing)
		if clean.Models[i].Pricing == nil {
			if entry, ok := catalog.CatalogModelFor(clean.BaseURL, clean.Models[i].ModelID); ok {
				clean.Models[i].Pricing = catalog.CatalogPricing(entry.Model)
			}
		}
	}
	return clean, nil
}

func prepareManagedSave(existing llm.ProviderConfig, hasExisting bool, incoming llm.ProviderConfig) (llm.ProviderConfig, error) {
	if !hasExisting {
		return llm.ProviderConfig{}, ErrSourceNotFound
	}
	isPlan := existing.Route == llm.ProviderRouteChatGPTPlan
	if existing.ReadOnlyConnection || isPlan {
		inURL := strings.TrimRight(strings.TrimSpace(incoming.BaseURL), "/")
		exURL := strings.TrimRight(strings.TrimSpace(existing.BaseURL), "/")
		inKey := strings.TrimSpace(incoming.APIKey)
		if (inURL != "" && !strings.EqualFold(inURL, exURL)) ||
			(incoming.API != "" && incoming.API != existing.API) ||
			(incoming.Route != "" && incoming.Route != existing.Route) ||
			(inKey != "" && inKey != existing.APIKey) {
			return llm.ProviderConfig{}, ErrReadOnlyConnection
		}
		incoming.BaseURL = existing.BaseURL
		incoming.API = existing.API
		incoming.Route = existing.Route
		incoming.APIKey = existing.APIKey
		incoming.ReadOnlyConnection = true
		if isPlan {
			for i := range incoming.Models {
				incoming.Models[i].Pricing = llm.ZeroPricing()
			}
		}
		return llm.ValidateProvider(incoming)
	}

	// 禁止将非套餐托管源篡改为 chatgpt-plan。
	if strings.TrimSpace(incoming.Route) == llm.ProviderRouteChatGPTPlan {
		return llm.ProviderConfig{}, ErrInvalidChatGPTPlan
	}
	// 非只读托管源在用户仅改名/启停/调整模型时由注册中心显式保留原有 apiKey。
	if strings.TrimSpace(incoming.APIKey) == "" && existing.APIKey != "" {
		incoming.APIKey = existing.APIKey
	}
	return llm.ValidateProvider(incoming)
}

func findProviderByID(list []llm.ProviderConfig, id string) (llm.ProviderConfig, bool) {
	for _, p := range list {
		if p.ID == id {
			return cloneProvider(p), true
		}
	}
	return llm.ProviderConfig{}, false
}

func cloneProviders(list []llm.ProviderConfig) []llm.ProviderConfig {
	out := make([]llm.ProviderConfig, len(list))
	for i, p := range list {
		out[i] = cloneProvider(p)
	}
	return out
}

func cloneProvider(p llm.ProviderConfig) llm.ProviderConfig {
	if len(p.Models) > 0 {
		models := make([]llm.ProviderModel, len(p.Models))
		for i, m := range p.Models {
			m.Pricing = llm.SanitizePricing(m.Pricing)
			if m.ImageOutput != nil {
				v := *m.ImageOutput
				m.ImageOutput = &v
			}
			if len(m.ThinkingOptions) > 0 {
				m.ThinkingOptions = append([]byte(nil), m.ThinkingOptions...)
			}
			models[i] = m
		}
		p.Models = models
	}
	return p
}
