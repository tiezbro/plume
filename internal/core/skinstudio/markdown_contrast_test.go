// markdown_contrast_test.go 验证 12 套内置皮肤全部满足合成后代码对比度，以及低对比度/非法 markdown 建议会被拒绝。
package skinstudio

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestAllBuiltinPresetsPassCodeContrast(t *testing.T) {
	presets := BuiltinPresets()
	if len(presets) != 12 {
		t.Fatalf("期望 12 套内置皮肤，got=%d", len(presets))
	}
	for _, sk := range presets {
		if _, err := ValidateSkin(sk.ToSkin()); err != nil {
			t.Fatalf("内置皮肤 %s (%s) 未通过校验：%v", sk.ID, sk.Name, err)
		}
	}
}

func TestValidateSkinRejectsLowCodeContrastAndInvalidMarkdown(t *testing.T) {
	base := BuiltinPresets()[0].ToSkin()
	base.Tokens = map[string]string{
		"inline-code-bg": "color-mix(in srgb, var(--plume-ink) 5%, transparent)",
		"inline-code-fg": "#EAEAEA", // 极低对比度
	}
	if _, err := ValidateSkin(base); ErrorCodeOf(err) != ErrLowContrast {
		t.Fatalf("期望低对比度 inline-code-fg 返回 ErrLowContrast，got=%v", err)
	}

	base2 := BuiltinPresets()[0].ToSkin()
	base2.Tokens = map[string]string{
		"code-bg": "#F4F4F5",
		"code-fg": "#D8D8DC",
	}
	if _, err := ValidateSkin(base2); ErrorCodeOf(err) != ErrLowContrast {
		t.Fatalf("期望低对比度 code-fg 返回 ErrLowContrast，got=%v", err)
	}

	tint := 5
	badMD := BuiltinPresets()[0].ToSkin()
	badMD.Markdown = &MarkdownSuggestion{Preset: "minimal", InlineStyle: "none", InlineTintPct: &tint}
	if _, err := ValidateSkin(badMD); ErrorCodeOf(err) != ErrInvalidMarkdown {
		t.Fatalf("期望非法 markdown 建议返回 ErrInvalidMarkdown，got=%v", err)
	}

	// 外部插件清单映射测试
	sm, err := uischema.DecodeSkinManifest([]byte(`{"id":"ext-read","name":"Ext Read","light":{"bg":"#FFFFFF","fg":"#1F2328"},"markdown":{"preset":"codex","inlineStyle":"pill","inlineTintPct":6}}`))
	if err != nil {
		t.Fatal(err)
	}
	extSkins, err := ConvertPluginSkinManifest("com.example.theme", sm)
	if err != nil || len(extSkins) != 1 || extSkins[0].Markdown == nil || extSkins[0].Markdown.Preset != "codex" {
		t.Fatalf("外部皮肤 markdown 建议映射失败：err=%v skins=%+v", err, extSkins)
	}
	v := View{Skins: extSkins}
	if got := v.ExternalMarkdownPresets(); len(got) != 1 || got[0].SkinID != "ext-read" {
		t.Fatalf("ExternalMarkdownPresets 返回异常：%+v", got)
	}
}
