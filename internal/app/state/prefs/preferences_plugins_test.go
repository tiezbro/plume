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

	type sampleCfg struct {
		MaxConcurrent int    `json:"maxConcurrent"`
		DefaultModel  string `json:"defaultModel"`
	}
	dst := sampleCfg{MaxConcurrent: 4, DefaultModel: "default"}
	if err := p.LoadPluginSettings("plume.subagents", &dst); err != nil {
		t.Fatalf("load unset settings should succeed: %v", err)
	}
	if dst.MaxConcurrent != 4 || dst.DefaultModel != "default" {
		t.Fatalf("load unset settings must preserve caller defaults: %+v", dst)
	}

	p.SetPluginEnabled("plume.subagents", false)
	if p.PluginEnabled("plume.subagents", true) {
		t.Fatal("expected disabled after SetPluginEnabled(false)")
	}
	if err := p.SavePluginSettings("plume.subagents", sampleCfg{MaxConcurrent: 8, DefaultModel: "fast"}); err != nil {
		t.Fatalf("SavePluginSettings failed: %v", err)
	}
	// 写设置不应覆盖启停标记。
	if p.PluginEnabled("plume.subagents", true) {
		t.Fatal("SavePluginSettings must preserve Enabled=false")
	}
	// 改启停不应覆盖设置。
	p.SetPluginEnabled("plume.subagents", true)
	if !p.PluginEnabled("plume.subagents", false) {
		t.Fatal("expected enabled after SetPluginEnabled(true)")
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
	var got sampleCfg
	if err := loaded.LoadPluginSettings("plume.subagents", &got); err != nil {
		t.Fatalf("LoadPluginSettings after reload failed: %v", err)
	}
	if got.MaxConcurrent != 8 || got.DefaultModel != "fast" {
		t.Fatalf("round-trip settings mismatch: %+v", got)
	}
	if loaded.ResolvedChatSplitRatio() != 0.65 {
		t.Fatalf("round-trip ChatSplitRatio = %v, want 0.65", loaded.ResolvedChatSplitRatio())
	}

	// 校验空指针与空 ID 防护。
	if err := loaded.LoadPluginSettings("plume.subagents", nil); err == nil {
		t.Fatal("expected error for nil dst")
	}
	if err := loaded.SavePluginSettings("", got); err == nil {
		t.Fatal("expected error for empty plugin id")
	}
	if err := loaded.SavePluginSettings("plume.subagents", nil); err != nil {
		t.Fatalf("clearing settings with nil should succeed: %v", err)
	}
	if !loaded.PluginEnabled("plume.subagents", false) {
		t.Fatal("clearing settings must preserve Enabled=true")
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
