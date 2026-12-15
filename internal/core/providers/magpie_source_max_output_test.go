// magpie_source_max_output_test.go 验证 Magpie 托管源能正确解析、持久化与回读各模型真实 MaxOutputTokens。
package providers

import (
	"testing"

	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
)

func TestMagpieSourcePreservesAndResolvesMaxOutputTokens(t *testing.T) {
	dataDir := t.TempDir()
	if err := magpie.Setup(dataDir); err != nil {
		t.Fatalf("magpie.Setup: %v", err)
	}
	src := NewMagpieSource(dataDir)
	err := src.Save(llm.ProviderConfig{
		ID:      MagpieProviderID,
		Name:    "Magpie",
		API:     llm.APIOpenAIChat,
		BaseURL: "https://gateway.example.com",
		APIKey:  "sk-test",
		Enabled: true,
		Models: []llm.ProviderModel{
			{ModelID: "qwen4", Name: "Qwen 4", ContextWindow: 256000, MaxOutputTokens: 32768},
			{ModelID: "custom-default", Name: "Custom Default", ContextWindow: 128000, MaxOutputTokens: 0},
		},
	})
	if err != nil {
		t.Fatalf("MagpieSource.Save: %v", err)
	}

	listed, err := src.List()
	if err != nil || len(listed) != 1 || len(listed[0].Models) != 2 {
		t.Fatalf("MagpieSource.List 异常：err=%v listed=%+v", err, listed)
	}
	if got := listed[0].Models[0].MaxOutputTokens; got != 32768 {
		t.Fatalf("持久化后的 qwen4 MaxOutputTokens = %d, want 32768", got)
	}
	if got := listed[0].Models[1].MaxOutputTokens; got < llm.DefaultMaxOutputTokens {
		t.Fatalf("缺省模型 MaxOutputTokens = %d, want >= %d", got, llm.DefaultMaxOutputTokens)
	}
}
