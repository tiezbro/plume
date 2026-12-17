// markdown_contrast_test.go 验证宿主外观底座对代码/行内代码合成对比度、非法排版建议以及外部清单 markdown 建议的严格校验与提取。
package appearance

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func sampleMarkdownTestSkin() ResolvedSkin {
	return ResolvedSkin{
		ID:   "sample-light",
		Name: "Sample Light",
		Base: "light",
		Colors: map[string]string{
			"root":       "#F7F7F8",
			"shell":      "#FFFFFF",
			"sidebar":    "#F0F0F2",
			"card":       "#FAFAFA",
			"ink":        "#27272A",
			"ink-muted":  "#5F5F68",
			"ink-faint":  "#71717B",
			"accent":     "#1B4ED8",
			"accent-dim": "#E0E6F7",
			"line":       "#E4E4E7",
		},
	}
}

func TestValidateResolvedSkinRejectsLowCodeContrastAndInvalidMarkdown(t *testing.T) {
	lowInline := sampleMarkdownTestSkin()
	lowInline.Colors["inline-code-bg"] = "#27272A0D"
	lowInline.Colors["inline-code-fg"] = "#EAEAEA"
	if _, err := ValidateResolvedSkin(lowInline); ErrorCodeOf(err) != ErrLowContrast {
		t.Fatalf("期望低对比度 inline-code-fg 返回 ErrLowContrast，got=%v", err)
	}

	lowCode := sampleMarkdownTestSkin()
	lowCode.Colors["code-bg"] = "#F4F4F5"
	lowCode.Colors["code-fg"] = "#D8D8DC"
	if _, err := ValidateResolvedSkin(lowCode); ErrorCodeOf(err) != ErrLowContrast {
		t.Fatalf("期望低对比度 code-fg 返回 ErrLowContrast，got=%v", err)
	}

	tint := 5
	badMD := sampleMarkdownTestSkin()
	badMD.Markdown = &MarkdownSuggestion{Preset: "minimal", InlineStyle: "none", InlineTintPct: &tint}
	if _, err := ValidateResolvedSkin(badMD); ErrorCodeOf(err) != ErrInvalidMarkdown {
		t.Fatalf("期望非法 markdown 建议返回 ErrInvalidMarkdown，got=%v", err)
	}

	good := sampleMarkdownTestSkin()
	good.Colors["inline-code-ring"] = "#27272A1A"
	cs, lh, tr := float32(13.5), float32(1.55), float32(-0.002)
	good.CodeSize = &cs
	good.CodeLineHeight = &lh
	good.CodeTrackingEm = &tr
	goodTint := 6
	good.Markdown = &MarkdownSuggestion{Preset: "codex", InlineStyle: "pill", InlineTintPct: &goodTint}
	validated, err := ValidateResolvedSkin(good)
	if err != nil {
		t.Fatalf("合法代码排版与 markdown 建议应通过校验，got=%v", err)
	}
	if validated.Colors["inline-code-ring"] != "#27272A1A" || validated.CodeSize == nil || *validated.CodeSize != 13.5 || validated.Markdown == nil || validated.Markdown.Preset != "codex" {
		t.Fatalf("已校验皮肤未保留代码排版或 markdown 字段：%+v", validated)
	}
}

func TestExternalManifestMarkdownSuggestionMapping(t *testing.T) {
	sm, err := uischema.DecodeSkinManifest([]byte(`{"id":"ext-read","name":"Ext Read","light":{"bg":"#FFFFFF","fg":"#1F2328"},"markdown":{"preset":"codex","inlineStyle":"pill","inlineTintPct":6}}`))
	if err != nil {
		t.Fatal(err)
	}
	extSkins, err := ConvertPluginSkinManifest("com.example.theme", sm)
	if err != nil || len(extSkins) != 1 || extSkins[0].Skin.Markdown == nil || extSkins[0].Skin.Markdown.Preset != "codex" {
		t.Fatalf("外部皮肤 markdown 建议映射失败：err=%v skins=%+v", err, extSkins)
	}
	v := View{StaticSkins: extSkins}
	got := v.ExternalMarkdownPresets()
	if len(got) != 1 || got[0].SkinID != "ext-read" || got[0].PluginID != "com.example.theme" {
		t.Fatalf("ExternalMarkdownPresets 返回异常：%+v", got)
	}
	if found, ok := v.FindExternalMarkdownPreset("com.example.theme", "ext-read"); !ok || found.Markdown.Preset != "codex" {
		t.Fatalf("FindExternalMarkdownPreset 查找失败：ok=%v found=%+v", ok, found)
	}
}
