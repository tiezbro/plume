// markdown_style_prefs_test.go 验证阅读排版偏好四来源优先级、0 边界保留、旧字段吸收与插件卸载回退。
package prefs

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/core/appearance"
	"plume/internal/ui/tokens/markdownstyle"
)

func TestMarkdownStylePrefsRoundTripAndZeroBoundary(t *testing.T) {
	dir := t.TempDir()
	raw := `{
		"markdownStyle": {
			"source": "custom",
			"preset": "codex",
			"localSource": "custom",
			"custom": {
				"base": "codex",
				"inlineStyle": "none",
				"inlineTintPct": 0,
				"inlineRadius": 0,
				"inlinePaddingX": 0,
				"codeRadius": 0
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "preferences.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := loaded.ResolvedMarkdownStyle()
	if got.Source != MarkdownCustom || got.Custom == nil {
		t.Fatalf("应保留 custom 来源：%+v", got)
	}
	if got.Custom.InlineStyle != markdownstyle.InlineNone || got.Custom.InlineTintPct != 0 ||
		got.Custom.InlineRadius != 0 || got.Custom.CodeRadius != 0 {
		t.Fatalf("0 边界字段被意外回退：%+v", got.Custom)
	}
	// 未在 JSON 中写出的字段应按 base=codex 补齐。
	if got.Custom.LineHeightPct != markdownstyle.Preset(markdownstyle.PresetCodex).LineHeightPct {
		t.Fatalf("缺省字段未按 base=codex 补齐：got=%d", got.Custom.LineHeightPct)
	}
}

func TestMarkdownStyleLegacySeedAndPluginReconcile(t *testing.T) {
	on := true
	p := Preferences{InlineCodeBorder: &on, InlineCodeMode: "syntax"}
	seeded := p.ResolvedMarkdownStyle()
	if seeded.Source != MarkdownCustom || seeded.Custom == nil ||
		seeded.Custom.InlineStyle != markdownstyle.InlineOutline ||
		seeded.Custom.InlineColorMode != markdownstyle.ColorSyntax {
		t.Fatalf("旧版 InlineCodeBorder/InlineCodeMode 未平滑吸收：%+v", seeded)
	}

	// 四来源解析与回退。
	activeID := "ext:plug.a:s1:light"
	tint := 7
	skin := appearance.ResolvedSkin{
		ID:             activeID,
		PluginID:       "plug.a",
		ManifestSkinID: "s1",
		Name:           "Paper",
		Base:           "light",
		Markdown: &appearance.MarkdownSuggestion{
			Preset:        "codex",
			InlineTintPct: &tint,
		},
	}
	sv := appearance.View{
		Active: appearance.ActiveState{
			Source:        appearance.SourceStatic,
			OwnerPluginID: "plug.a",
			Skin:          &skin,
		},
		StaticSkins: []appearance.StaticSkin{
			{
				ID:             activeID,
				PluginID:       "plug.a",
				ManifestSkinID: "s1",
				Name:           "Paper",
				Base:           "light",
				Skin:           skin,
			},
		},
	}
	var p2 Preferences
	p2.SetMarkdownStyle(MarkdownStylePref{
		Source:      MarkdownPlugin,
		Preset:      markdownstyle.PresetCompact,
		Plugin:      &MarkdownPluginRef{PluginID: "plug.a", SkinID: "s1"},
		LocalSource: MarkdownBuiltin,
	})
	prof, meta := ResolveMarkdownStyleSnapshot(p2.MarkdownStyleSnapshot(), sv)
	if meta.EffectiveSource != MarkdownPlugin || prof.Params.InlineTintPct != 7 {
		t.Fatalf("插件来源解析异常：meta=%+v prof=%+v", meta, prof.Params)
	}
	// 卸载 plug.a 后回退到 LocalSource (compact)。
	if !p2.ReconcileMarkdownPluginOwner("plug.a", appearance.View{}) {
		t.Fatalf("卸载后应触发回退对账")
	}
	if p2.ResolvedMarkdownStyle().Source != MarkdownBuiltin || p2.ResolvedMarkdownStyle().Preset != markdownstyle.PresetCompact {
		t.Fatalf("卸载后未回退至 LocalSource：%+v", p2.ResolvedMarkdownStyle())
	}
}
