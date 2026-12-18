// preferences_keepawake_test.go 验证 KeepAwakePolicy 单轨防休眠策略解析、JSON 序列化及对历史 keepAwake 键的忽略行为。
package prefs

import (
	"encoding/json"
	"testing"
)

func TestPreferencesKeepAwakePolicyResolution(t *testing.T) {
	cases := []struct {
		name        string
		rawPolicy   string
		wantPolicy  string
		wantEnabled bool
		wantDisplay bool
	}{
		{
			name:        "off",
			rawPolicy:   KeepAwakePolicyOff,
			wantPolicy:  KeepAwakePolicyOff,
			wantEnabled: false,
			wantDisplay: false,
		},
		{
			name:        "system",
			rawPolicy:   KeepAwakePolicySystem,
			wantPolicy:  KeepAwakePolicySystem,
			wantEnabled: true,
			wantDisplay: false,
		},
		{
			name:        "display",
			rawPolicy:   KeepAwakePolicyDisplay,
			wantPolicy:  KeepAwakePolicyDisplay,
			wantEnabled: true,
			wantDisplay: true,
		},
		{
			name:        "empty_defaults_to_system",
			rawPolicy:   "",
			wantPolicy:  KeepAwakePolicySystem,
			wantEnabled: true,
			wantDisplay: false,
		},
		{
			name:        "trimmed_case_insensitive_display",
			rawPolicy:   " DISPLAY ",
			wantPolicy:  KeepAwakePolicyDisplay,
			wantEnabled: true,
			wantDisplay: true,
		},
		{
			name:        "unknown_falls_back_to_system",
			rawPolicy:   "invalid",
			wantPolicy:  KeepAwakePolicySystem,
			wantEnabled: true,
			wantDisplay: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Preferences{KeepAwakePolicy: tc.rawPolicy}
			if got := p.ResolvedKeepAwakePolicy(); got != tc.wantPolicy {
				t.Fatalf("ResolvedKeepAwakePolicy() = %q, want %q", got, tc.wantPolicy)
			}
			if got := p.KeepAwakeEnabled(); got != tc.wantEnabled {
				t.Fatalf("KeepAwakeEnabled() = %v, want %v", got, tc.wantEnabled)
			}
			if got := p.KeepAwakeDisplayEnabled(); got != tc.wantDisplay {
				t.Fatalf("KeepAwakeDisplayEnabled() = %v, want %v", got, tc.wantDisplay)
			}
		})
	}
}

func TestPreferencesKeepAwakeJSONSingleTrack(t *testing.T) {
	// 1. 序列化 Preferences 时不得输出历史 keepAwake 键。
	for _, policy := range []string{"", KeepAwakePolicyOff, KeepAwakePolicySystem, KeepAwakePolicyDisplay} {
		p := DefaultPreferences()
		p.KeepAwakePolicy = policy
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("Marshal(%q) 失败：%v", policy, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("Unmarshal(%q) 失败：%v", policy, err)
		}
		if _, exists := obj["keepAwake"]; exists {
			t.Fatalf("序列化结果不应包含历史 keepAwake 键：%s", string(raw))
		}
		if policy == "" {
			if _, exists := obj["keepAwakePolicy"]; exists {
				t.Fatalf("空 keepAwakePolicy 应由 omitempty 省略：%s", string(raw))
			}
		} else if got, _ := obj["keepAwakePolicy"].(string); got != policy {
			t.Fatalf("keepAwakePolicy 序列化异常：got=%q want=%q raw=%s", got, policy, string(raw))
		}
	}

	// 2. 反序列化仅含历史 {"keepAwake":false} 的旧 JSON 时，静默忽略并回退到 system。
	legacyRaw := []byte(`{"keepAwake":false}`)
	var p Preferences
	if err := json.Unmarshal(legacyRaw, &p); err != nil {
		t.Fatalf("反序列化旧 keepAwake JSON 不应报错：%v", err)
	}
	if got := p.ResolvedKeepAwakePolicy(); got != KeepAwakePolicySystem {
		t.Fatalf("仅含历史 keepAwake=false 时应回退为 %q，实际=%q", KeepAwakePolicySystem, got)
	}
	if !p.KeepAwakeEnabled() || p.KeepAwakeDisplayEnabled() {
		t.Fatalf("回退为 system 后状态异常：enabled=%v display=%v", p.KeepAwakeEnabled(), p.KeepAwakeDisplayEnabled())
	}

	// 3. 经 LoadPreferences 从磁盘加载仅含 {"keepAwake":false} 时同样静默忽略并回退到 system。
	dir := t.TempDir()
	if err := WritePreferences(dir, legacyRaw); err != nil {
		t.Fatalf("写入测试偏好文件失败：%v", err)
	}
	loaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences 加载含旧 keepAwake 文件失败：%v", err)
	}
	if got := loaded.ResolvedKeepAwakePolicy(); got != KeepAwakePolicySystem {
		t.Fatalf("LoadPreferences 回退策略异常：got=%q want=%q", got, KeepAwakePolicySystem)
	}
	if !loaded.KeepAwakeEnabled() || loaded.KeepAwakeDisplayEnabled() {
		t.Fatalf("LoadPreferences 防休眠状态异常：enabled=%v display=%v", loaded.KeepAwakeEnabled(), loaded.KeepAwakeDisplayEnabled())
	}

	// 4. 同时存在旧 keepAwake 与显式 keepAwakePolicy 时，完全以 keepAwakePolicy 为准。
	var mixed Preferences
	if err := json.Unmarshal([]byte(`{"keepAwake":false,"keepAwakePolicy":"display"}`), &mixed); err != nil {
		t.Fatalf("反序列化混合 JSON 失败：%v", err)
	}
	if mixed.ResolvedKeepAwakePolicy() != KeepAwakePolicyDisplay || !mixed.KeepAwakeDisplayEnabled() {
		t.Fatalf("显式 display 策略不应受旧 keepAwake 影响：policy=%q display=%v",
			mixed.ResolvedKeepAwakePolicy(), mixed.KeepAwakeDisplayEnabled())
	}
}
