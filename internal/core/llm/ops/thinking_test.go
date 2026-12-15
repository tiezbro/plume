package ops

import (
	"encoding/json"
	"plume/internal/core/llm"
	"testing"
)

func TestThinkingOptionsCompatibilityAndNearestFallback(t *testing.T) {
	legacy := json.RawMessage(`["off","low","medium","custom"]`)
	options := llm.DecodeThinkingOptions(legacy)
	if len(options) != 4 || options[3].ID != llm.ThinkingEffort("custom") {
		t.Fatalf("legacy thinking options = %+v", options)
	}
	if got := llm.EffectiveThinking(llm.ThinkingHigh, true, options); got != llm.ThinkingMedium {
		t.Fatalf("missing high should fall back to medium, got %q", got)
	}
	if got := llm.EffectiveThinking(llm.ThinkingMedium, false, options); got != "" {
		t.Fatalf("unsupported model should omit thinking effort, got %q", got)
	}
	levels := llm.ThinkingOptionsWithLevels(nil, []llm.ThinkingEffort{llm.ThinkingLow, llm.ThinkingHigh})
	if len(levels) != 2 || !levels[1].IsDefault {
		t.Fatalf("default should choose the deeper nearest level: %+v", levels)
	}
}

func TestThinkingBudgets(t *testing.T) {
	cases := map[llm.ThinkingEffort]int{llm.ThinkingMinimal: 1024, llm.ThinkingLow: 4096, llm.ThinkingMedium: 12288, llm.ThinkingHigh: 24576, llm.ThinkingXHigh: 32768, llm.ThinkingMax: 65536, llm.ThinkingUltra: 131072}
	for level, want := range cases {
		if got := llm.ThinkingBudget(level); got != want {
			t.Errorf("ThinkingBudget(%q) = %d, want %d", level, got, want)
		}
	}
}
