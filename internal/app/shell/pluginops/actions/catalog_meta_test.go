// catalog_meta_test.go 验证 mapPluginOverview 对外部插件官方品牌 SVG 的复用及内置/未知插件隔离。
package actions

import (
	"testing"

	"plume/internal/app/state/kit"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/tokens/icons"
)

func TestMapPluginOverviewResolvesExternalBrandIcons(t *testing.T) {
	cases := []struct {
		id, name, origin string
		want             kit.ModelBrand
	}{
		{"antigravity-acp", "Antigravity (ACP)", "market", kit.BrandAntigravity},
		{"codex-cli", "Codex CLI", "market", kit.BrandOpenAI},
		{"gemini-cli-acp", "Gemini CLI (ACP)", "local", kit.BrandGemini},
		{"kiro-cli-acp", "Kiro CLI (ACP)", "market", kit.BrandKiro},
		{"opencode-acp", "OpenCode (ACP)", "env", kit.BrandOpenCode},
		{"pi-coding-agent", "Pi Coding Agent", "market", kit.BrandPi},
		{"qwen-code-acp", "Qwen Code (ACP)", "market", kit.BrandQwen},
		{"chatgpt-subscription", "ChatGPT 订阅", "market", kit.BrandOpenAI},
	}
	for _, tc := range cases {
		ov := mapPluginOverview(pluginruntime.PluginEntry{
			ID:     tc.id,
			Name:   tc.name,
			Origin: tc.origin,
		}, nil, false)
		wantSVG := kit.BrandMarks[tc.want].SVG
		if ov.Icon != wantSVG {
			t.Fatalf("外部插件 (%q, %q) 应命中品牌 %q 的 SVG，got=%v want=%v", tc.id, tc.name, tc.want, ov.Icon, wantSVG)
		}
	}

	unknown := mapPluginOverview(pluginruntime.PluginEntry{
		ID:     "acme.custom-tool",
		Name:   "Custom Utility",
		Origin: "local",
	}, nil, false)
	if unknown.Icon != nil {
		t.Fatalf("未知外部插件不应错误命中品牌 SVG，got=%v", unknown.Icon)
	}

	builtin := mapPluginOverview(pluginruntime.PluginEntry{
		ID:     "plume.browser",
		Name:   "Browser",
		Origin: "builtin",
	}, nil, false)
	if builtin.Icon != icons.Globe {
		t.Fatalf("内置插件应继续沿用 builtinPluginMeta 图标，got=%v", builtin.Icon)
	}
}
