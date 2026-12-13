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
		if !s1.Open || s1.ActiveIdx != 1 || len(s1.Tabs) != len(wantS1Kinds) {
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

		s2 := got.PanelSessions["s-2"]
		if s2.Open || len(s2.Tabs) != 2 || s2.Tabs[0].Kind != "ext:plume.subagents:subagents" || s2.Tabs[1].Kind != "ext:demo:board" {
			t.Fatalf("s-2 升级后标签异常: %+v", s2)
		}

		// 非目标插件启停与专属设置必须完好保留。
		if !got.PluginEnabled("plume.side-chat", false) || got.PluginEnabled("plume.browser", true) {
			t.Fatalf("升级历史面板标签不得篡改插件启停偏好: %+v", got.Plugins)
		}
		var sideCfg struct {
			DefaultModelID string `json:"defaultModelId"`
		}
		if err := got.LoadPluginSettings("plume.side-chat", &sideCfg); err != nil || sideCfg.DefaultModelID != "fast" {
			t.Fatalf("升级历史面板标签不得丢失插件设置: cfg=%+v err=%v", sideCfg, err)
		}

		// 验证磁盘已原子回写为纯净新格式，且二次升级严格幂等。
		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatalf("读取回写后偏好失败: %v", err)
		}
		var diskPrefs Preferences
		if err := json.Unmarshal(rewritten, &diskPrefs); err != nil {
			t.Fatalf("回写后 JSON 解析失败: %v", err)
		}
		if diskPrefs.PanelSessions["s-1"].Tabs[1].Kind != "ext:plume.side-chat:side-chat" ||
			diskPrefs.PanelSessions["s-1"].Tabs[2].Kind != "ext:plume.subagents:subagents" ||
			diskPrefs.PanelSessions["s-1"].Tabs[3].Kind != "browser" {
			t.Fatalf("回写磁盘内容未落地新格式或误改非目标标签: %+v", diskPrefs.PanelSessions["s-1"].Tabs)
		}

		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("二次加载失败: %v", err)
		}
		if !reflect.DeepEqual(reloaded.PanelSessions, got.PanelSessions) {
			t.Fatalf("二次加载 PanelSessions 不一致: got=%+v want=%+v", reloaded.PanelSessions, got.PanelSessions)
		}
		var reloadedSideCfg struct {
			DefaultModelID string `json:"defaultModelId"`
		}
		if !reloaded.PluginEnabled("plume.side-chat", false) || reloaded.PluginEnabled("plume.browser", true) {
			t.Fatalf("二次加载插件启停状态不一致: %+v", reloaded.Plugins)
		}
		if err := reloaded.LoadPluginSettings("plume.side-chat", &reloadedSideCfg); err != nil || reloadedSideCfg.DefaultModelID != "fast" {
			t.Fatalf("二次加载插件设置不一致: cfg=%+v err=%v", reloadedSideCfg, err)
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
      "tabs": [
        {"kind": "files"},
        {"kind": "browser"},
        {"kind": "preview", "filePath": "/repo/a.md"},
        {"kind": "pull-requests"},
        {"kind": "image"},
        {"kind": "ssh"},
        {"kind": "ext:plume.side-chat:side-chat"},
        {"kind": "ext:plume.subagents:subagents"}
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
			t.Fatalf("不含历史面板标签的偏好不应触发升级: upgraded=%v err=%v", upgraded, err)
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
		if p.PanelSessions["s-mem"].Tabs[0].Kind != "ext:plume.side-chat:side-chat" ||
			p.PanelSessions["s-mem"].Tabs[1].Kind != "browser" {
			t.Fatalf("内存归一化结果异常: %+v", p.PanelSessions["s-mem"].Tabs)
		}
		if p.NormalizeLegacyPanelSessions() {
			t.Fatal("二次归一化应严格幂等返回 false")
		}
	})
}
