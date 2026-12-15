// streaming_test.go 验证流式对话偏好配置的默认值加载、JSON 持久化往返与合法 0 值保留。
package prefs

import (
	"encoding/json"
	"testing"

	"plume/internal/ui/engines/markdown/syntax"
)

func TestPreferencesStreamTextPersistenceRoundtrip(t *testing.T) {
	def := DefaultPreferences()
	if got := def.ResolvedStreamText(); got != syntax.DefaultStreamTextConfig() {
		t.Fatalf("未设置 StreamText 时应返回默认配置: got=%+v", got)
	}

	custom := syntax.DefaultStreamTextConfig()
	custom.Effect = syntax.StreamEffectBlurIn
	custom.WaitIndicator = syntax.StreamWaitBrand
	custom.SoftEdge.Tint = 0
	custom.PixelTrail.Particles = 0
	custom.BlurIn.Blur = 0
	custom.BlurIn.Duration = 650
	custom.BlurIn.Unit = syntax.StreamUnitPhrase
	custom.BlurIn.Speed = 180
	custom.Rise.Distance = 0
	def.SetStreamText(custom)

	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatalf("Marshal 失败: %v", err)
	}
	var decoded Preferences
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal 失败: %v", err)
	}
	got := decoded.ResolvedStreamText()
	if got != custom.Normalized() {
		t.Fatalf("JSON 往返后流式配置不一致:\ngot =%+v\nwant=%+v", got, custom.Normalized())
	}
}
