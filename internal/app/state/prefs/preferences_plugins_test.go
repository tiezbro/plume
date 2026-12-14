// preferences_plugins_test.go 验证内置插件启停/配置持久化读写回环与双会话分屏比例边界钳制。
package prefs

import (
	"encoding/json"
	"math"
	"testing"
)

func TestPluginPrefsDefaultsAndRoundTrip(t *testing.T) {
	p := DefaultPreferences()

	if !p.PluginEnabled("plume.side-chat", true) {
		t.Fatal("unset plugin should inherit defaultEnabled=true")
	}
	if p.PluginEnabled("plume.scheduled", false) {
		t.Fatal("unset plugin should inherit defaultEnabled=false")
	}

	p.SetPluginEnabled("plume.subagents", false)
	if p.PluginEnabled("plume.subagents", true) {
		t.Fatal("expected disabled after SetPluginEnabled(false)")
	}
	p.SetPluginEnabled("plume.subagents", true)
	if !p.PluginEnabled("plume.subagents", false) {
		t.Fatal("expected enabled after SetPluginEnabled(true)")
	}
	p.SetPluginEnabled("", false)
	if _, exists := p.Plugins[""]; exists {
		t.Fatal("SetPluginEnabled must ignore empty plugin id")
	}

	// JSON 落盘读写回环。
	p.ChatSplitRatio = 0.65
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal preferences failed: %v", err)
	}
	dir := t.TempDir()
	if err := WritePreferences(dir, raw); err != nil {
		t.Fatalf("WritePreferences failed: %v", err)
	}
	loaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences failed: %v", err)
	}
	if !loaded.PluginEnabled("plume.subagents", false) {
		t.Fatal("round-trip lost plugin enabled flag")
	}
	if loaded.ResolvedChatSplitRatio() != 0.65 {
		t.Fatalf("round-trip ChatSplitRatio = %v, want 0.65", loaded.ResolvedChatSplitRatio())
	}
}

func TestResolvedChatSplitRatioClamping(t *testing.T) {
	cases := []struct {
		name string
		in   float32
		want float32
	}{
		{"zero", 0, 0.5},
		{"negative", -0.3, 0.5},
		{"nan", float32(math.NaN()), 0.5},
		{"pos_inf", float32(math.Inf(1)), 0.5},
		{"neg_inf", float32(math.Inf(-1)), 0.5},
		{"below_min", 0.05, 0.2},
		{"exact_min", 0.2, 0.2},
		{"middle", 0.42, 0.42},
		{"exact_max", 0.8, 0.8},
		{"above_max", 0.95, 0.8},
	}
	for _, tc := range cases {
		p := Preferences{ChatSplitRatio: tc.in}
		if got := p.ResolvedChatSplitRatio(); got != tc.want {
			t.Errorf("%s: ResolvedChatSplitRatio(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestSplitViewPrefDefaultToggleAndMigration(t *testing.T) {
	p := DefaultPreferences()
	if !p.IsSplitViewEnabled() {
		t.Fatal("SplitViewEnabled should default to true")
	}
	if p.MigrateSplitViewPref() {
		t.Fatal("default preferences without legacy plugin entry should not migrate")
	}

	p.SetSplitViewEnabled(false)
	if p.IsSplitViewEnabled() {
		t.Fatal("SetSplitViewEnabled(false) should persist false")
	}
	p.SetSplitViewEnabled(true)
	if !p.IsSplitViewEnabled() {
		t.Fatal("SetSplitViewEnabled(true) should persist true")
	}

	// 旧插件记录 enabled=false：迁移继承关闭意图并清除旧键，保留其他插件记录，二次调用幂等。
	legacy := DefaultPreferences()
	legacy.SetPluginEnabled(SplitViewMigratedPluginID, false)
	legacy.SetPluginEnabled("plume.side-chat", false)
	if !legacy.MigrateSplitViewPref() {
		t.Fatal("expected MigrateSplitViewPref to migrate legacy disabled entry")
	}
	if legacy.IsSplitViewEnabled() {
		t.Fatal("legacy disabled plume.split-view must migrate to SplitViewEnabled=false")
	}
	if _, exists := legacy.Plugins[SplitViewMigratedPluginID]; exists {
		t.Fatal("legacy plume.split-view key must be deleted after migration")
	}
	if legacy.PluginEnabled("plume.side-chat", true) {
		t.Fatal("other plugin prefs must remain untouched during split-view migration")
	}
	if legacy.MigrateSplitViewPref() {
		t.Fatal("second MigrateSplitViewPref call must be a no-op")
	}
}

func TestNativeUIPrefDefaultToggleAndMigration(t *testing.T) {
	p := DefaultPreferences()
	if !p.IsNativeUIEnabled() {
		t.Fatal("NativeUIEnabled should default to true")
	}
	if p.MigrateNativeUIPref() {
		t.Fatal("default preferences without legacy plugin entry should not migrate")
	}

	p.SetNativeUIEnabled(false)
	if p.IsNativeUIEnabled() {
		t.Fatal("SetNativeUIEnabled(false) should persist false")
	}
	p.SetNativeUIEnabled(true)
	if !p.IsNativeUIEnabled() {
		t.Fatal("SetNativeUIEnabled(true) should persist true")
	}

	// 旧插件记录 enabled=false：迁移继承关闭意图并清除旧键，保留其他插件记录，二次调用幂等。
	legacy := DefaultPreferences()
	legacy.SetPluginEnabled(NativeUIMigratedPluginID, false)
	legacy.SetPluginEnabled("plume.side-chat", false)
	if !legacy.MigrateNativeUIPref() {
		t.Fatal("expected MigrateNativeUIPref to migrate legacy disabled entry")
	}
	if legacy.IsNativeUIEnabled() {
		t.Fatal("legacy disabled plume.native-ui must migrate to NativeUIEnabled=false")
	}
	if _, exists := legacy.Plugins[NativeUIMigratedPluginID]; exists {
		t.Fatal("legacy plume.native-ui key must be deleted after migration")
	}
	if legacy.PluginEnabled("plume.side-chat", true) {
		t.Fatal("other plugin prefs must remain untouched during native-ui migration")
	}
	if legacy.MigrateNativeUIPref() {
		t.Fatal("second MigrateNativeUIPref call must be a no-op")
	}
}

func TestLegacyPluginSettingsConsumeAndEdgeCases(t *testing.T) {
	t.Run("consume_once_clears_memory_and_nil_enabled_entries", func(t *testing.T) {
		var nilPrefs *Preferences
		if got := nilPrefs.ConsumeLegacyPluginSettings(); got != nil {
			t.Fatalf("nil receiver ConsumeLegacyPluginSettings 应返回 nil: %+v", got)
		}

		dir := t.TempDir()
		raw := `{
  "plugins": {
    "plume.side-chat": {
      "enabled": true,
      "settings": {"defaultModelId": "fast"}
    },
    "plume.mem-enabled": {
      "enabled": false,
      "settings": {"count": 3}
    },
    "plume.mem-nil-enabled": {
      "settings": {"flag": true}
    },
    "plume.mem-null": {
      "settings": null
    }
  }
}`
		if err := WritePreferences(dir, []byte(raw)); err != nil {
			t.Fatal(err)
		}
		p, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		// 同时插入仅含 Enabled==nil 的空条目以验证 Consume 清理。
		p.Plugins["plume.empty-entry"] = PluginPref{}

		consumed := p.ConsumeLegacyPluginSettings()
		if len(consumed) != 3 {
			t.Fatalf("期望首次消费返回 3 组有效历史设置，实际 %d: %+v", len(consumed), consumed)
		}
		if string(consumed["plume.side-chat"]) != `{"defaultModelId": "fast"}` &&
			string(consumed["plume.side-chat"]) != `{"defaultModelId":"fast"}` {
			t.Fatalf("plume.side-chat 消费载荷异常: %s", string(consumed["plume.side-chat"]))
		}
		if string(consumed["plume.mem-enabled"]) != `{"count": 3}` &&
			string(consumed["plume.mem-enabled"]) != `{"count":3}` {
			t.Fatalf("plume.mem-enabled 消费载荷异常: %s", string(consumed["plume.mem-enabled"]))
		}
		if string(consumed["plume.mem-nil-enabled"]) != `{"flag": true}` &&
			string(consumed["plume.mem-nil-enabled"]) != `{"flag":true}` {
			t.Fatalf("plume.mem-nil-enabled 消费载荷异常: %s", string(consumed["plume.mem-nil-enabled"]))
		}

		// 验证单次消费后清空所有历史设置与 Enabled==nil 条目，保留显式 Enabled。
		if second := p.ConsumeLegacyPluginSettings(); len(second) != 0 {
			t.Fatalf("二次 ConsumeLegacyPluginSettings 必须返回空: %+v", second)
		}
		if remaining := p.LegacyPluginSettings(); len(remaining) != 0 {
			t.Fatalf("消费后 LegacyPluginSettings 必须为空: %+v", remaining)
		}
		var dst map[string]any
		if found, err := p.DecodeLegacyPluginSetting("plume.side-chat", &dst); err != nil || found {
			t.Fatalf("消费后 DecodeLegacyPluginSetting 应返回 (false, nil): found=%v err=%v", found, err)
		}
		if !p.PluginEnabled("plume.side-chat", false) || p.PluginEnabled("plume.mem-enabled", true) {
			t.Fatalf("消费后应完整保留显式启停状态: %+v", p.Plugins)
		}
		for _, gone := range []string{"plume.mem-nil-enabled", "plume.mem-null", "plume.empty-entry"} {
			if _, exists := p.Plugins[gone]; exists {
				t.Fatalf("消费后应清理 Enabled==nil 的 %s: %+v", gone, p.Plugins)
			}
		}
	})

	t.Run("consume_sets_plugins_nil_when_all_entries_had_nil_enabled", func(t *testing.T) {
		p := Preferences{
			Plugins: map[string]PluginPref{
				"plume.only-a": {},
				"plume.only-b": {},
			},
			legacyPluginSettings: map[string]json.RawMessage{
				"plume.only-a": json.RawMessage(`{"a":1}`),
				"plume.only-b": json.RawMessage(`null`),
			},
		}
		consumed := p.ConsumeLegacyPluginSettings()
		if len(consumed) != 1 || string(consumed["plume.only-a"]) != `{"a":1}` {
			t.Fatalf("期望仅消费非 null 条目: %+v", consumed)
		}
		if p.Plugins != nil {
			t.Fatalf("全部空条目清理后 Plugins 应置 nil: %+v", p.Plugins)
		}
	})

	t.Run("invalid_empty_and_null_settings_handling", func(t *testing.T) {
		p := Preferences{
			legacyPluginSettings: map[string]json.RawMessage{
				"plume.empty":      json.RawMessage(""),
				"plume.whitespace": json.RawMessage(" \t\n "),
				"plume.null":       json.RawMessage("null"),
				"plume.null-ws":    json.RawMessage("  null  "),
				"plume.malformed":  json.RawMessage("{invalid-json"),
				"plume.wrong-type": json.RawMessage(`"not-an-object"`),
				"  plume.padded  ": json.RawMessage(`{"v": 7}`),
			},
		}

		// 空值与 null 不应出现在 LegacyPluginSettings 中，也不应覆盖调用方默认值。
		legacy := p.LegacyPluginSettings()
		for _, skipped := range []string{"plume.empty", "plume.whitespace", "plume.null", "plume.null-ws"} {
			if _, exists := legacy[skipped]; exists {
				t.Fatalf("空或 null 设置 %q 不应出现在 LegacyPluginSettings: %+v", skipped, legacy)
			}
			out := struct {
				V int `json:"v"`
			}{V: 42}
			if found, err := p.DecodeLegacyPluginSetting(skipped, &out); err != nil || found || out.V != 42 {
				t.Fatalf("解码空/null 设置 %q 异常: found=%v out=%+v err=%v", skipped, found, out, err)
			}
		}

		// dst == nil、空白 ID、未命中 ID 与非法 JSON 载荷错误校验。
		if found, err := p.DecodeLegacyPluginSetting("plume.padded", nil); err == nil || found {
			t.Fatalf("dst==nil 必须返回错误: found=%v err=%v", found, err)
		}
		var dst struct {
			V int `json:"v"`
		}
		if found, err := p.DecodeLegacyPluginSetting("   ", &dst); err != nil || found {
			t.Fatalf("空白插件 ID 应返回 (false, nil): found=%v err=%v", found, err)
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.missing", &dst); err != nil || found {
			t.Fatalf("不存在插件 ID 应返回 (false, nil): found=%v err=%v", found, err)
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.malformed", &dst); err == nil || found {
			t.Fatalf("非法 JSON 载荷必须返回反序列化错误: found=%v err=%v", found, err)
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.wrong-type", &dst); err == nil || found {
			t.Fatalf("类型不匹配 JSON 载荷必须返回反序列化错误: found=%v err=%v", found, err)
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.padded", &dst); err != nil || !found || dst.V != 7 {
			t.Fatalf("带空格键名的内存夹具应可解码: found=%v dst=%+v err=%v", found, dst, err)
		}
	})
}
