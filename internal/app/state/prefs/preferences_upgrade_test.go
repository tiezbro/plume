// preferences_upgrade_test.go 验证旧版 preferences.json 历史双轨字段、旧插件开关及历史协作面板标签的无损升级与纯净新格式回写。
package prefs

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"plume/internal/core/llm"
	"plume/internal/ui/tokens/theme"
)

func TestLoadPreferencesUpgradesAllFiveLegacyGroupsAndRewritesCleanJSON(t *testing.T) {
	dir := t.TempDir()
	// 构造含全部 5 组历史双轨字段的旧版 preferences.json。
	oldJSON := `{
  "theme": "dark",
  "accent": 2,
  "accentColor": "#ff5500",
  "uiFont": "Inter, sans-serif",
  "contrast": 0.78,
  "codeTheme": "catppuccin",
  "retryEnabled": true,
  "retryMaxAttempts": 5
}`
	if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
		t.Fatalf("写入旧偏好失败: %v", err)
	}

	got, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences 失败: %v", err)
	}

	if got.Theme != "dark" {
		t.Fatalf("升级应保留原有主题: got=%q want=dark", got.Theme)
	}
	if got.AccentHexFor(false) != "#FF5500" || got.AccentHexFor(true) != "#FF5500" {
		t.Fatalf("旧 accentColor 升级失败: light=%q dark=%q", got.AccentHexFor(false), got.AccentHexFor(true))
	}
	if got.UiFontStackFor(false) != "Inter, sans-serif" || got.UiFontStackFor(true) != "Inter, sans-serif" {
		t.Fatalf("旧 uiFont 升级失败: light=%q dark=%q", got.UiFontStackFor(false), got.UiFontStackFor(true))
	}
	if got.ContrastValueFor(false) != 0.78 || got.ContrastValueFor(true) != 0.78 {
		t.Fatalf("旧 contrast 升级失败: light=%v dark=%v", got.ContrastValueFor(false), got.ContrastValueFor(true))
	}
	if got.CodeLightThemeID() != "catppuccin-latte" || got.CodeDarkThemeID() != "catppuccin-mocha" {
		t.Fatalf("旧 codeTheme 升级失败: light=%q dark=%q", got.CodeLightThemeID(), got.CodeDarkThemeID())
	}
	rp := got.ResolvedRetryPolicy()
	if rp.Network.Retries == nil || *rp.Network.Retries != 5 || rp.Upstream.Retries == nil || *rp.Upstream.Retries != 5 {
		t.Fatalf("旧 retryMaxAttempts 升级失败: %+v", rp)
	}

	// 验证磁盘文件已自动回写为纯净新格式，零残余旧字段键。
	rewritten, err := os.ReadFile(PreferencesPath(dir))
	if err != nil {
		t.Fatalf("读取回写后偏好文件失败: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rewritten, &rawMap); err != nil {
		t.Fatalf("回写后 JSON 无效: %v", err)
	}
	for _, oldKey := range []string{"accent", "accentColor", "uiFont", "contrast", "codeTheme", "retryEnabled", "retryMaxAttempts"} {
		if _, exists := rawMap[oldKey]; exists {
			t.Fatalf("回写后 preferences.json 不应残留旧字段 %q: %s", oldKey, string(rewritten))
		}
	}

	// 真实二次加载应保留首次升级后的全部偏好，再次检测也不应触发迁移。
	check, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("回写后二次加载失败: %v", err)
	}
	if !reflect.DeepEqual(check, got) {
		t.Fatalf("回写后二次加载丢失偏好: got=%+v want=%+v", check, got)
	}
	upgradedAgain, err := UpgradeRawPreferences(rewritten, &check)
	if err != nil || upgradedAgain {
		t.Fatalf("纯净新格式二次检测不应再触发升级: upgraded=%v err=%v", upgradedAgain, err)
	}
}

func TestUpgradeRawPreferencesAccentIndexAndDisabledRetryAndPreservesExplicitNewFields(t *testing.T) {
	// 1. 仅含旧 accent 预设下标（2=Emerald）+ retryEnabled=false，且已有部分新字段不应被旧字段覆盖。
	raw := []byte(`{
  "accent": 2,
  "lightAccentColor": "#123456",
  "uiFont": "OldFont",
  "darkUiFont": "NewDarkFont",
  "contrast": 0.4,
  "lightContrast": 0.9,
  "codeTheme": "one",
  "codeDarkTheme": "github-dark",
  "retryEnabled": false
}`)
	p := DefaultPreferences()
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	upgraded, err := UpgradeRawPreferences(raw, &p)
	if err != nil || !upgraded {
		t.Fatalf("期望触发升级: upgraded=%v err=%v", upgraded, err)
	}
	emeraldHex := theme.ColorToHex(AccentPresets[2].Color)
	if p.AccentHexFor(false) != "#123456" || p.AccentHexFor(true) != emeraldHex {
		t.Fatalf("accent 升级应保留显式 light 并补齐 dark: light=%q dark=%q wantDark=%q",
			p.AccentHexFor(false), p.AccentHexFor(true), emeraldHex)
	}
	if p.UiFontStackFor(false) != "OldFont" || p.UiFontStackFor(true) != "NewDarkFont" {
		t.Fatalf("uiFont 升级应保留显式 dark: light=%q dark=%q", p.UiFontStackFor(false), p.UiFontStackFor(true))
	}
	if p.ContrastValueFor(false) != 0.9 || p.ContrastValueFor(true) != 0.4 {
		t.Fatalf("contrast 升级应保留显式 light: light=%v dark=%v", p.ContrastValueFor(false), p.ContrastValueFor(true))
	}
	if p.CodeLightThemeID() != "one-light" || p.CodeDarkThemeID() != "github-dark" {
		t.Fatalf("codeTheme 升级应保留显式 dark: light=%q dark=%q", p.CodeLightThemeID(), p.CodeDarkThemeID())
	}
	wantNoRetry := llm.NoRetryPolicy()
	gotRP := p.ResolvedRetryPolicy()
	if gotRP.Network.Retries == nil || *gotRP.Network.Retries != *wantNoRetry.Network.Retries ||
		gotRP.Upstream.Retries == nil || *gotRP.Upstream.Retries != *wantNoRetry.Upstream.Retries {
		t.Fatalf("retryEnabled=false 应升级为 NoRetryPolicy: got=%+v want=%+v", gotRP, wantNoRetry)
	}
}

func TestLoadPreferencesUpgradesAccentFallbacks(t *testing.T) {
	emeraldHex := theme.ColorToHex(AccentPresets[2].Color)
	defaultHex := theme.ColorToHex(AccentPresets[0].Color)
	cases := []struct {
		name        string
		raw         string
		light, dark string
	}{
		{
			name:  "invalid modes inherit legacy custom color",
			raw:   `{"accent":2,"accentColor":"#ff5500","lightAccentColor":"not-a-color","darkAccentColor":"#GGGGGG"}`,
			light: "#FF5500",
			dark:  "#FF5500",
		},
		{
			name:  "valid light mode keeps precedence",
			raw:   `{"accentColor":"#ff5500","lightAccentColor":"  #abc  ","darkAccentColor":"#12"}`,
			light: "#AABBCC",
			dark:  "#FF5500",
		},
		{
			name:  "invalid light mode inherits legacy preset",
			raw:   `{"accent":2,"accentColor":"bad-color","lightAccentColor":"#1234","darkAccentColor":"123456"}`,
			light: emeraldHex,
			dark:  "#123456",
		},
		{
			name:  "invalid legacy colors keep default",
			raw:   `{"accent":-1,"accentColor":"bad-color","lightAccentColor":"#12","darkAccentColor":"#GGGGGG"}`,
			light: defaultHex,
			dark:  defaultHex,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := WritePreferences(dir, []byte(tc.raw)); err != nil {
				t.Fatal(err)
			}
			got, err := LoadPreferences(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got.AccentHexFor(false) != tc.light || got.AccentHexFor(true) != tc.dark {
				t.Fatalf("升级后强调色回退错误: light=%q dark=%q want=%q/%q",
					got.AccentHexFor(false), got.AccentHexFor(true), tc.light, tc.dark)
			}
			if theme.ColorToHex(got.ResolvedAccentColorFor(false)) != tc.light ||
				theme.ColorToHex(got.ResolvedAccentColorFor(true)) != tc.dark {
				t.Fatalf("实际主题强调色与迁移预期不符: want=%q/%q", tc.light, tc.dark)
			}
			reloaded, err := LoadPreferences(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(reloaded, got) {
				t.Fatalf("二次加载丢失强调色迁移结果: got=%+v want=%+v", reloaded, got)
			}
		})
	}
}

func TestLoadPreferencesMigratesLegacySplitViewPluginIdempotently(t *testing.T) {
	t.Run("disabled_preserves_other_plugins", func(t *testing.T) {
		dir := t.TempDir()
		oldJSON := `{
  "plugins": {
    "plume.split-view": {"enabled": false},
    "plume.side-chat": {"enabled": false}
  }
}`
		if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.IsSplitViewEnabled() {
			t.Fatal("迁移旧 plugins[\"plume.split-view\"].enabled=false 后应关闭内建分屏")
		}
		if _, exists := got.Plugins[SplitViewMigratedPluginID]; exists {
			t.Fatal("迁移后应移除 plugins 中的 plume.split-view 旧键")
		}
		if got.PluginEnabled("plume.side-chat", true) {
			t.Fatal("迁移分屏偏好不得破坏其他插件记录")
		}

		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rewritten, &rawMap); err != nil {
			t.Fatal(err)
		}
		if v, ok := rawMap["splitViewEnabled"].(bool); !ok || v {
			t.Fatalf("回写 JSON 应包含 splitViewEnabled=false: %s", string(rewritten))
		}
		if pluginsMap, ok := rawMap["plugins"].(map[string]any); !ok {
			t.Fatalf("回写 JSON 应保留其他插件 plugins 映射: %s", string(rewritten))
		} else if _, exists := pluginsMap[SplitViewMigratedPluginID]; exists {
			t.Fatalf("回写 JSON 不应残留 plume.split-view 键: %s", string(rewritten))
		}

		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reloaded, got) {
			t.Fatalf("二次加载结果不一致: got=%+v want=%+v", reloaded, got)
		}
		upgradedAgain, err := UpgradeRawPreferences(rewritten, &reloaded)
		if err != nil || upgradedAgain {
			t.Fatalf("回写后二次升级必须幂等: upgraded=%v err=%v", upgradedAgain, err)
		}
	})

	t.Run("explicit_new_field_wins_and_cleans_only_legacy_entry", func(t *testing.T) {
		dir := t.TempDir()
		oldJSON := `{
  "splitViewEnabled": true,
  "plugins": {
    "plume.split-view": {"enabled": false}
  }
}`
		if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.IsSplitViewEnabled() {
			t.Fatal("显式 splitViewEnabled=true 不应被旧插件键覆盖")
		}
		if len(got.Plugins) != 0 {
			t.Fatalf("仅含旧分屏键的 plugins 映射清理后应为空，got=%+v", got.Plugins)
		}
	})
}

func TestNormalizeLegacyPanelKind(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		changed bool
	}{
		{raw: "side-chat", want: "ext:plume.side-chat:side-chat", changed: true},
		{raw: "  side-chat \t", want: "ext:plume.side-chat:side-chat", changed: true},
		{raw: "subagents", want: "ext:plume.subagents:subagents", changed: true},
		{raw: " subagents ", want: "ext:plume.subagents:subagents", changed: true},
		{raw: "ext:plume.side-chat:side-chat", want: "ext:plume.side-chat:side-chat", changed: false},
		{raw: "ext:plume.subagents:subagents", want: "ext:plume.subagents:subagents", changed: false},
		{raw: "browser", want: "browser", changed: false},
		{raw: "preview", want: "preview", changed: false},
		{raw: "web-preview", want: "web-preview", changed: false},
		{raw: "pull-requests", want: "pull-requests", changed: false},
		{raw: "image", want: "image", changed: false},
		{raw: "ssh", want: "ssh", changed: false},
		{raw: "files", want: "files", changed: false},
		{raw: "skin-studio", want: "skin-studio", changed: false},
		{raw: "ext:demo:board", want: "ext:demo:board", changed: false},
		{raw: "SIDE-CHAT", want: "SIDE-CHAT", changed: false},
		{raw: "", want: "", changed: false},
	}
	for _, tc := range cases {
		got, changed := NormalizeLegacyPanelKind(tc.raw)
		if got != tc.want || changed != tc.changed {
			t.Errorf("NormalizeLegacyPanelKind(%q) = (%q, %v), want (%q, %v)",
				tc.raw, got, changed, tc.want, tc.changed)
		}
	}
}

func TestLoadPreferencesNormalizesLegacyCollabPanelKindsIdempotently(t *testing.T) {
	t.Run("normalizes_side_chat_and_subagents_and_rewrites_clean_json", func(t *testing.T) {
		dir := t.TempDir()
		oldJSON := `{
  "theme": "dark",
  "plugins": {
    "plume.side-chat": {
      "enabled": true,
      "settings": {"defaultModelId": "fast"}
    },
    "plume.browser": {
      "enabled": false
    }
  },
  "panelSessions": {
    "s-1": {
      "open": true,
      "width": 460,
      "activeIdx": 1,
      "tabs": [
        {"kind": "files", "dir": "/repo"},
        {"kind": "side-chat", "title": "侧边聊天"},
        {"kind": "subagents", "title": "子智能体"},
        {"kind": "browser", "title": "浏览器"},
        {"kind": "preview", "filePath": "/repo/README.md"},
        {"kind": "web-preview", "title": "交互预览"},
        {"kind": "pull-requests", "title": "PR"},
        {"kind": "image", "title": "画廊"},
        {"kind": "ssh", "title": "SSH"}
      ]
    },
    "s-2": {
      "open": false,
      "activeIdx": 0,
      "tabs": [
        {"kind": "subagents"},
        {"kind": "ext:demo:board", "title": "外部看板"}
      ]
    }
  }
}`
		if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
			t.Fatalf("写入旧偏好失败: %v", err)
		}

		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("LoadPreferences 失败: %v", err)
		}

		wantS1Kinds := []string{
			"files",
			"ext:plume.side-chat:side-chat",
			"ext:plume.subagents:subagents",
			"browser",
			"preview",
			"web-preview",
			"pull-requests",
			"image",
			"ssh",
		}
		s1 := got.PanelSessions["s-1"]
		if !s1.Open || s1.ActiveKey != CanonicalPanelKindSideChat || len(s1.Tabs) != len(wantS1Kinds) {
			t.Fatalf("s-1 升级后元数据异常: %+v", s1)
		}
		for i, wantKind := range wantS1Kinds {
			if s1.Tabs[i].Kind != wantKind {
				t.Fatalf("s-1 tab[%d].Kind = %q, want %q", i, s1.Tabs[i].Kind, wantKind)
			}
		}
		if s1.Tabs[1].Title != "侧边聊天" || s1.Tabs[2].Title != "子智能体" {
			t.Fatalf("归一化后应保留原标签标题: side-chat=%q subagents=%q", s1.Tabs[1].Title, s1.Tabs[2].Title)
		}
		if s1.Tabs[0].Key != "files" || s1.Tabs[0].Owner != BuiltinPanelOwner || s1.Tabs[0].RestoreVersion != 1 ||
			string(s1.Tabs[0].RestoreBlob) != `{"dir":"/repo"}` {
			t.Fatalf("s-1 files 标签应无损打包 RestoreBlob: %+v", s1.Tabs[0])
		}
		if s1.Tabs[1].Key != CanonicalPanelKindSideChat || s1.Tabs[1].Owner != "plume.side-chat" ||
			s1.Tabs[2].Key != CanonicalPanelKindSubagents || s1.Tabs[2].Owner != "plume.subagents" {
			t.Fatalf("s-1 协作插件标签 Key/Owner 归一化异常: %+v / %+v", s1.Tabs[1], s1.Tabs[2])
		}
		if s1.Tabs[4].Key != "preview:/repo/README.md" || s1.Tabs[4].Owner != BuiltinPanelOwner ||
			s1.Tabs[4].RestoreVersion != 1 || string(s1.Tabs[4].RestoreBlob) != `{"filePath":"/repo/README.md"}` {
			t.Fatalf("s-1 preview 标签应无损打包 RestoreBlob 与稳定 Key: %+v", s1.Tabs[4])
		}

		s2 := got.PanelSessions["s-2"]
		if s2.Open || s2.ActiveKey != CanonicalPanelKindSubagents || len(s2.Tabs) != 2 ||
			s2.Tabs[0].Kind != CanonicalPanelKindSubagents || s2.Tabs[1].Kind != "ext:demo:board" ||
			s2.Tabs[1].Owner != "demo" {
			t.Fatalf("s-2 升级后标签异常: %+v", s2)
		}

		// 非目标插件启停必须完好保留，历史 settings 应一次性提炼到内存并在落盘结构中剥离。
		if !got.PluginEnabled("plume.side-chat", false) || got.PluginEnabled("plume.browser", true) {
			t.Fatalf("升级历史面板标签不得篡改插件启停偏好: %+v", got.Plugins)
		}
		legacySettings := got.LegacyPluginSettings()
		if len(legacySettings) != 1 || len(legacySettings["plume.side-chat"]) == 0 {
			t.Fatalf("LegacyPluginSettings 应准确提取 plume.side-chat 历史设置: %+v", legacySettings)
		}
		var sideCfg struct {
			DefaultModelID string `json:"defaultModelId"`
		}
		if found, err := got.DecodeLegacyPluginSetting("plume.side-chat", &sideCfg); err != nil || !found || sideCfg.DefaultModelID != "fast" {
			t.Fatalf("DecodeLegacyPluginSetting 未能提取历史插件设置: found=%v cfg=%+v err=%v", found, sideCfg, err)
		}

		// 消费迁移前：磁盘已同步升级新面板格式，但仍应保留待迁移的 plugins["plume.side-chat"].settings，
		// 确保在插件接收前进程退出后重启不会丢失旧设置。
		beforeConsumeRaw, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatalf("读取回写后偏好失败: %v", err)
		}
		var beforeMap map[string]any
		if err := json.Unmarshal(beforeConsumeRaw, &beforeMap); err != nil {
			t.Fatalf("回写后 JSON 解析失败: %v", err)
		}
		beforePlugins, ok := beforeMap["plugins"].(map[string]any)
		if !ok {
			t.Fatalf("消费前磁盘 JSON 应保留 plugins 映射: %s", string(beforeConsumeRaw))
		}
		if sideEntry, _ := beforePlugins["plume.side-chat"].(map[string]any); sideEntry == nil || sideEntry["settings"] == nil {
			t.Fatalf("消费前磁盘 preferences.json 应保留待迁移的 plume.side-chat settings: %s", string(beforeConsumeRaw))
		}
		var diskPrefs Preferences
		if err := json.Unmarshal(beforeConsumeRaw, &diskPrefs); err != nil {
			t.Fatalf("回写后 JSON 解析失败: %v", err)
		}
		if diskPrefs.PanelSessions["s-1"].Tabs[1].Kind != "ext:plume.side-chat:side-chat" ||
			diskPrefs.PanelSessions["s-1"].Tabs[2].Kind != "ext:plume.subagents:subagents" ||
			diskPrefs.PanelSessions["s-1"].Tabs[3].Kind != "browser" {
			t.Fatalf("回写磁盘内容未落地新格式或误改非目标标签: %+v", diskPrefs.PanelSessions["s-1"].Tabs)
		}

		interruptedReload, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("消费前模拟重启加载失败: %v", err)
		}
		if len(interruptedReload.LegacyPluginSettings()) != 1 {
			t.Fatalf("消费前模拟重启仍应读出待迁移插件设置: %+v", interruptedReload.LegacyPluginSettings())
		}

		// 模拟插件 KV 确认导入后消费并落盘：磁盘应彻底剥离 plugins.*.settings 且保留 enabled，二次升级严格幂等。
		got.ConsumeLegacyPluginSettings()
		cleanBody, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("消费后序列化偏好失败: %v", err)
		}
		if err := WritePreferences(dir, cleanBody); err != nil {
			t.Fatalf("消费后写盘失败: %v", err)
		}
		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatalf("读取消费后偏好失败: %v", err)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rewritten, &rawMap); err != nil {
			t.Fatalf("消费后 JSON 解析失败: %v", err)
		}
		pluginsMap, ok := rawMap["plugins"].(map[string]any)
		if !ok {
			t.Fatalf("消费后磁盘 JSON 应保留 plugins 启停映射: %s", string(rewritten))
		}
		for pluginID, rawEntry := range pluginsMap {
			entryMap, ok := rawEntry.(map[string]any)
			if !ok {
				t.Fatalf("消费后 plugins[%q] 格式异常: %#v", pluginID, rawEntry)
			}
			if _, hasSettings := entryMap["settings"]; hasSettings {
				t.Fatalf("消费后磁盘 preferences.json 不应残留 plugins[%q].settings: %s", pluginID, string(rewritten))
			}
		}

		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("消费后二次加载失败: %v", err)
		}
		if !reflect.DeepEqual(reloaded.PanelSessions, got.PanelSessions) {
			t.Fatalf("二次加载 PanelSessions 不一致: got=%+v want=%+v", reloaded.PanelSessions, got.PanelSessions)
		}
		if !reloaded.PluginEnabled("plume.side-chat", false) || reloaded.PluginEnabled("plume.browser", true) {
			t.Fatalf("二次加载插件启停状态不一致: %+v", reloaded.Plugins)
		}
		if legacyAfterReload := reloaded.LegacyPluginSettings(); len(legacyAfterReload) != 0 {
			t.Fatalf("消费后二次加载 LegacyPluginSettings 应为空: %+v", legacyAfterReload)
		}
		var reloadedSideCfg struct {
			DefaultModelID string `json:"defaultModelId"`
		}
		if found, err := reloaded.DecodeLegacyPluginSetting("plume.side-chat", &reloadedSideCfg); err != nil || found {
			t.Fatalf("消费后二次加载不应再残留历史插件设置: found=%v cfg=%+v err=%v", found, reloadedSideCfg, err)
		}
		upgradedAgain, err := UpgradeRawPreferences(rewritten, &reloaded)
		if err != nil || upgradedAgain {
			t.Fatalf("纯净新格式二次检测必须幂等: upgraded=%v err=%v", upgradedAgain, err)
		}
	})

	t.Run("non_target_panel_kinds_do_not_trigger_upgrade", func(t *testing.T) {
		raw := []byte(`{
  "panelSessions": {
    "s-clean": {
      "open": true,
      "activeKey": "files",
      "tabs": [
        {"key": "files", "kind": "files", "owner": "builtin"},
        {"key": "browser", "kind": "browser"},
        {
          "key": "preview:/repo/a.md",
          "kind": "preview",
          "owner": "builtin",
          "restoreVersion": 1,
          "restoreBlob": {"filePath": "/repo/a.md"}
        },
        {"key": "pull-requests", "kind": "pull-requests"},
        {"key": "image", "kind": "image"},
        {"key": "ssh", "kind": "ssh"},
        {"key": "ext:plume.side-chat:side-chat", "kind": "ext:plume.side-chat:side-chat", "owner": "plume.side-chat"},
        {"key": "ext:plume.subagents:subagents", "kind": "ext:plume.subagents:subagents", "owner": "plume.subagents"}
      ]
    }
  }
}`)
		p := DefaultPreferences()
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		upgraded, err := UpgradeRawPreferences(raw, &p)
		if err != nil || upgraded {
			t.Fatalf("不含历史面板字段与旧协作标签的纯净新格式不应触发升级: upgraded=%v err=%v", upgraded, err)
		}
	})

	t.Run("direct_NormalizeLegacyPanelSessions_nil_empty_and_idempotent", func(t *testing.T) {
		var nilPrefs *Preferences
		if nilPrefs.NormalizeLegacyPanelSessions() {
			t.Fatal("nil Preferences 不应返回 changed=true")
		}
		empty := DefaultPreferences()
		if empty.NormalizeLegacyPanelSessions() {
			t.Fatal("空 PanelSessions 不应返回 changed=true")
		}
		p := Preferences{
			PanelSessions: map[string]SavedPanelState{
				"s-mem": {
					Open: true,
					Tabs: []SavedPanelTab{
						{Kind: "side-chat"},
						{Kind: "browser"},
					},
				},
			},
		}
		if !p.NormalizeLegacyPanelSessions() {
			t.Fatal("首次归一化应返回 true")
		}
		gotSess := p.PanelSessions["s-mem"]
		if gotSess.ActiveKey != CanonicalPanelKindSideChat ||
			gotSess.Tabs[0].Kind != CanonicalPanelKindSideChat ||
			gotSess.Tabs[0].Key != CanonicalPanelKindSideChat ||
			gotSess.Tabs[0].Owner != "plume.side-chat" ||
			gotSess.Tabs[1].Kind != "browser" ||
			gotSess.Tabs[1].Key != "browser" ||
			gotSess.Tabs[1].Owner != "" {
			t.Fatalf("内存归一化结果异常: %+v", gotSess)
		}
		if p.NormalizeLegacyPanelSessions() {
			t.Fatal("二次归一化应严格幂等返回 false")
		}
	})
}

func TestLoadPreferencesExtractsAndStripsMultipleLegacyPluginSettings(t *testing.T) {
	t.Run("extracts_multi_plugins_strips_disk_and_cleans_nil_enabled", func(t *testing.T) {
		dir := t.TempDir()
		oldJSON := `{
  "theme": "light",
  "plugins": {
    "plume.side-chat": {
      "enabled": true,
      "settings": {"defaultModelId": "fast", "confirmCloseTab": false}
    },
    "plume.review": {
      "settings": {"defaultEffort": "high"}
    },
    "  plume.spawn-session  ": {
      "enabled": false,
      "settings": {"offers": false}
    },
    "plume.null-only": {
      "settings": null
    },
    "plume.enabled-with-null": {
      "enabled": true,
      "settings": null
    },
    "plume.clean": {
      "enabled": false
    }
  }
}`
		if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
			t.Fatalf("写入旧偏好失败: %v", err)
		}

		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("LoadPreferences 失败: %v", err)
		}

		legacy := got.LegacyPluginSettings()
		if len(legacy) != 3 {
			t.Fatalf("期望提取 3 组非空非 null 历史设置，实际 got=%d: %+v", len(legacy), legacy)
		}
		for _, wantID := range []string{"plume.side-chat", "plume.review", "plume.spawn-session"} {
			if len(legacy[wantID]) == 0 {
				t.Fatalf("缺少历史插件设置 %q: %+v", wantID, legacy)
			}
		}
		// 篡改返回切片不得污染 Preferences 内部状态。
		legacy["plume.review"][0] = 'X'

		var sideCfg struct {
			DefaultModelID  string `json:"defaultModelId"`
			ConfirmCloseTab *bool  `json:"confirmCloseTab"`
		}
		if found, err := got.DecodeLegacyPluginSetting("plume.side-chat", &sideCfg); err != nil || !found ||
			sideCfg.DefaultModelID != "fast" || sideCfg.ConfirmCloseTab == nil || *sideCfg.ConfirmCloseTab {
			t.Fatalf("解码 plume.side-chat 失败: found=%v cfg=%+v err=%v", found, sideCfg, err)
		}
		var reviewCfg struct {
			DefaultEffort string `json:"defaultEffort"`
		}
		if found, err := got.DecodeLegacyPluginSetting("plume.review", &reviewCfg); err != nil || !found || reviewCfg.DefaultEffort != "high" {
			t.Fatalf("解码 plume.review 失败（外部改写返回切片不应影响内部拷贝）: found=%v cfg=%+v err=%v", found, reviewCfg, err)
		}
		var spawnCfg struct {
			Offers *bool `json:"offers"`
		}
		if found, err := got.DecodeLegacyPluginSetting("plume.spawn-session", &spawnCfg); err != nil || !found || spawnCfg.Offers == nil || *spawnCfg.Offers {
			t.Fatalf("解码 plume.spawn-session 失败: found=%v cfg=%+v err=%v", found, spawnCfg, err)
		}

		// 验证内存 Plugins：保留显式 enabled（含空白键归一化）、清理 Enabled==nil 空条目。
		if _, exists := got.Plugins["plume.review"]; exists {
			t.Fatalf("Enabled 为 nil 的 plume.review 应在内存 Plugins 中清理: %+v", got.Plugins)
		}
		if _, exists := got.Plugins["plume.null-only"]; exists {
			t.Fatalf("仅含 null settings 且 Enabled 为 nil 的 plume.null-only 应删除: %+v", got.Plugins)
		}
		if !got.PluginEnabled("plume.side-chat", false) ||
			!got.PluginEnabled("plume.enabled-with-null", false) ||
			got.PluginEnabled("plume.spawn-session", true) ||
			got.PluginEnabled("plume.clean", true) {
			t.Fatalf("剥离历史 settings 不得破坏任何插件的 enabled 状态: %+v", got.Plugins)
		}

		// 消费前即使触发 LoadPreferences 回写（因存在 null 条目与空白键）或保存其他偏好，
		// 磁盘上 3 组有效待迁移 settings 仍须完好保留，null 空条目应已提前清理。
		got.Theme = "dark"
		earlyBody, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("消费前保存其他偏好序列化失败: %v", err)
		}
		if err := WritePreferences(dir, earlyBody); err != nil {
			t.Fatalf("消费前写盘失败: %v", err)
		}
		reloadedBeforeConsume, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("消费前重启加载失败: %v", err)
		}
		if reloadedBeforeConsume.Theme != "dark" || len(reloadedBeforeConsume.LegacyPluginSettings()) != 3 {
			t.Fatalf("消费前保存其他偏好后重启应保留全部 3 组待迁移设置与新主题: theme=%q legacy=%+v",
				reloadedBeforeConsume.Theme, reloadedBeforeConsume.LegacyPluginSettings())
		}
		if reloadedBeforeConsume.PluginEnabled("plume.spawn-session", true) {
			t.Fatalf("消费前重启不得丢失归一化键的 enabled=false 状态: %+v", reloadedBeforeConsume.Plugins)
		}

		// 消费并落盘后，验证磁盘回写为纯净 JSON（无 settings、无 Enabled==nil 空条目），且二次加载严格幂等。
		got.ConsumeLegacyPluginSettings()
		cleanBody, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("消费后序列化失败: %v", err)
		}
		if err := WritePreferences(dir, cleanBody); err != nil {
			t.Fatalf("消费后写盘失败: %v", err)
		}
		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatalf("读取回写磁盘偏好失败: %v", err)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rewritten, &rawMap); err != nil {
			t.Fatalf("回写 JSON 解析失败: %v", err)
		}
		pluginsMap, ok := rawMap["plugins"].(map[string]any)
		if !ok {
			t.Fatalf("回写 JSON 应保留有 enabled 标记的 plugins 映射: %s", string(rewritten))
		}
		if _, exists := pluginsMap["plume.review"]; exists {
			t.Fatalf("回写磁盘 JSON 不应保留空条目 plume.review: %s", string(rewritten))
		}
		if _, exists := pluginsMap["plume.null-only"]; exists {
			t.Fatalf("回写磁盘 JSON 不应保留空条目 plume.null-only: %s", string(rewritten))
		}
		for id, rawEntry := range pluginsMap {
			entryMap, ok := rawEntry.(map[string]any)
			if !ok {
				t.Fatalf("plugins[%q] 结构异常: %#v", id, rawEntry)
			}
			if _, hasSettings := entryMap["settings"]; hasSettings {
				t.Fatalf("回写磁盘 JSON 不应残留 plugins[%q].settings: %s", id, string(rewritten))
			}
		}

		// 二次 LoadPreferences 必须严格幂等且无残留历史设置。
		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("二次 LoadPreferences 失败: %v", err)
		}
		if len(reloaded.LegacyPluginSettings()) != 0 {
			t.Fatalf("二次加载 LegacyPluginSettings 必须为空: %+v", reloaded.LegacyPluginSettings())
		}
		upgradedAgain, err := UpgradeRawPreferences(rewritten, &reloaded)
		if err != nil || upgradedAgain {
			t.Fatalf("二次升级检测必须严格幂等: upgraded=%v err=%v", upgradedAgain, err)
		}
	})

	t.Run("only_nil_enabled_entries_omit_plugins_field_on_disk", func(t *testing.T) {
		dir := t.TempDir()
		oldJSON := `{
  "theme": "dark",
  "plugins": {
    "plume.only-settings": {"settings": {"limit": 5}},
    "plume.only-null": {"settings": null}
  }
}`
		if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.Plugins != nil {
			t.Fatalf("全部插件条目清理后 Plugins 应为 nil: %+v", got.Plugins)
		}
		var cfg struct {
			Limit int `json:"limit"`
		}
		if found, err := got.DecodeLegacyPluginSetting("plume.only-settings", &cfg); err != nil || !found || cfg.Limit != 5 {
			t.Fatalf("期望提取 plume.only-settings: found=%v cfg=%+v err=%v", found, cfg, err)
		}
		if len(got.LegacyPluginSettings()) != 1 {
			t.Fatalf("null settings 不应进入 LegacyPluginSettings: %+v", got.LegacyPluginSettings())
		}

		// 消费前磁盘仅剔除 null 空条目，仍保留 plume.only-settings 待迁入插件 KV。
		beforeConsume, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(beforeConsume.LegacyPluginSettings()) != 1 {
			t.Fatalf("消费前重启仍应保留 plume.only-settings: %+v", beforeConsume.LegacyPluginSettings())
		}

		// 消费并落盘后，全部空条目清理干净且磁盘 JSON 不再残留 plugins 键。
		got.ConsumeLegacyPluginSettings()
		cleanBody, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := WritePreferences(dir, cleanBody); err != nil {
			t.Fatal(err)
		}
		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rewritten, &rawMap); err != nil {
			t.Fatal(err)
		}
		if _, exists := rawMap["plugins"]; exists {
			t.Fatalf("全部空条目清理后磁盘 JSON 不应残留 plugins 键: %s", string(rewritten))
		}
		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Plugins != nil || len(reloaded.LegacyPluginSettings()) != 0 {
			t.Fatalf("二次加载应保持纯净: plugins=%+v legacy=%+v", reloaded.Plugins, reloaded.LegacyPluginSettings())
		}
	})

	t.Run("raw_overlay_works_without_in_memory_plugin_settings", func(t *testing.T) {
		raw := []byte(`{
  "plugins": {
    "plume.future": {"settings": {"mode": "strict"}},
    "plume.keep": {"enabled": true, "settings": {"mode": "fast"}}
  }
}`)
		p := DefaultPreferences()
		p.Plugins = map[string]PluginPref{
			"plume.future": {Enabled: nil},
			"plume.keep":   {Enabled: BoolPtr(true)},
		}
		upgraded, err := UpgradeRawPreferences(raw, &p)
		if err != nil || !upgraded {
			t.Fatalf("overlay 应独立检测并提取历史 settings: upgraded=%v err=%v", upgraded, err)
		}
		if _, exists := p.Plugins["plume.future"]; exists {
			t.Fatalf("仅通过 overlay 发现的 Enabled==nil 项也应清理: %+v", p.Plugins)
		}
		if !p.PluginEnabled("plume.keep", false) {
			t.Fatalf("应保留 plume.keep 的 enabled 标记: %+v", p.Plugins)
		}
		var futureCfg, keepCfg struct {
			Mode string `json:"mode"`
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.future", &futureCfg); err != nil || !found || futureCfg.Mode != "strict" {
			t.Fatalf("overlay 提取 plume.future 失败: found=%v cfg=%+v err=%v", found, futureCfg, err)
		}
		if found, err := p.DecodeLegacyPluginSetting("plume.keep", &keepCfg); err != nil || !found || keepCfg.Mode != "fast" {
			t.Fatalf("overlay 提取 plume.keep 失败: found=%v cfg=%+v err=%v", found, keepCfg, err)
		}
	})
}
