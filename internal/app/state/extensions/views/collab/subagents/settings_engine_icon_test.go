// settings_engine_icon_test.go 验证外部引擎设置图标对 opencode、kiro、qwen 的显式映射。
package subagents

import (
	"testing"

	"plume/internal/ui/tokens/icons"
)

func TestSettingsEngineIconCoversACPSlots(t *testing.T) {
	if got := settingsEngineIcon("opencode"); got != icons.Code {
		t.Fatalf("settingsEngineIcon(opencode) = %p, want icons.Code", got)
	}
	if got := settingsEngineIcon("kiro"); got != icons.Zap {
		t.Fatalf("settingsEngineIcon(kiro) = %p, want icons.Zap", got)
	}
	if got := settingsEngineIcon("qwen"); got != icons.Sparkles {
		t.Fatalf("settingsEngineIcon(qwen) = %p, want icons.Sparkles", got)
	}
}
