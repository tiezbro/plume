package dialog_test

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

func TestCodeThemesCatalogAndLegacyMigration(t *testing.T) {
	if len(codetheme.LightThemes) != 9 || len(codetheme.DarkThemes) != 10 {
		t.Fatalf("代码主题数量不符：light=%d(want 9) dark=%d(want 10)", len(codetheme.LightThemes), len(codetheme.DarkThemes))
	}
	pLight := theme.Compute(false, s.Hex("#339cff"), 0.6)
	pDark := theme.Compute(true, s.Hex("#339cff"), 0.6)

	for _, spec := range codetheme.LightThemes {
		ct := codetheme.SyntaxColors(pLight, pLight.CodeBg, spec.ID, codetheme.DefaultDarkID)
		if ct.Added.A != 255 || ct.Deleted.A != 255 {
			t.Fatalf("浅色主题 %s 的 Added/Deleted 必须是不透明基色：added=%+v deleted=%+v", spec.ID, ct.Added, ct.Deleted)
		}
		if !spec.Inherit && ct.Background != s.Hex(spec.Background) {
			t.Fatalf("非 Inherit 浅色主题 %s 应使用自带底色：got=%+v want=%s", spec.ID, ct.Background, spec.Background)
		}
	}
	for _, spec := range codetheme.DarkThemes {
		ct := codetheme.SyntaxColors(pDark, pDark.CodeBg, codetheme.DefaultLightID, spec.ID)
		if ct.Added.A != 255 || ct.Deleted.A != 255 {
			t.Fatalf("深色主题 %s 的 Added/Deleted 必须是不透明基色：added=%+v deleted=%+v", spec.ID, ct.Added, ct.Deleted)
		}
		if !spec.Inherit && ct.Background != s.Hex(spec.Background) {
			t.Fatalf("非 Inherit 深色主题 %s 应使用自带底色：got=%+v want=%s", spec.ID, ct.Background, spec.Background)
		}
	}

	legacyCases := []struct {
		legacy    string
		wantLight string
		wantDark  string
	}{
		{"default", "plume-light", "plume-dark"},
		{"github", "github-light", "github-dark"},
		{"one", "one-light", "one-dark-pro"},
		{"catppuccin", "catppuccin-latte", "catppuccin-mocha"},
		{"tokyo", "plume-light", "plume-dark"},
	}
	for _, tc := range legacyCases {
		pr := state.DefaultPreferences()
		raw := []byte(`{"codeTheme":"` + tc.legacy + `"}`)
		if upgraded, err := state.UpgradeRawPreferences(raw, &pr); err != nil || !upgraded {
			t.Fatalf("旧值 %q 升级失败: upgraded=%v err=%v", tc.legacy, upgraded, err)
		}
		if got := pr.CodeLightThemeID(); got != tc.wantLight {
			t.Errorf("旧值 %q 浅色映射 got=%q want=%q", tc.legacy, got, tc.wantLight)
		}
		if got := pr.CodeDarkThemeID(); got != tc.wantDark {
			t.Errorf("旧值 %q 深色映射 got=%q want=%q", tc.legacy, got, tc.wantDark)
		}
	}
}

func TestReadableInkWCAGAndInlineCodeModes(t *testing.T) {
	samples := []string{"#FFFFFF", "#000000", "#F4F4F5", "#242424", "#339CFF", "#E6B800", "#6B21A8", "#10B981"}
	for _, bgHex := range samples {
		fgHex := codetheme.ReadableInk(bgHex)
		if _, ok := form.CanonicalHex(fgHex); !ok {
			t.Fatalf("ReadableInk(%s) 返回非法色值 %q", bgHex, fgHex)
		}
		ratio, ok := codetheme.ContrastRatioHex(bgHex, fgHex)
		if !ok || ratio < 4.5 {
			t.Errorf("ReadableInk(%s) -> %s 对比度 %.2f < 4.5", bgHex, fgHex, ratio)
		}
	}

	pDark := theme.Compute(true, s.Hex("#339cff"), 0.6)
	pr := state.Preferences{
		InlineCodeMode:   codetheme.InlineModeCustom,
		InlineCodeDarkBg: "#112233",
		InlineCodeDarkFg: "#AABBCC",
	}
	bg, fg := codetheme.ResolveInlineColors(pDark, pDark.CodeBg, codetheme.FindLight("plume-light"), codetheme.FindDark("dracula"), pr.InlineCodeSpec())
	if bg != s.Hex("#112233") || fg != s.Hex("#AABBCC") {
		t.Fatalf("自定义行内代码颜色解析错误：bg=%+v fg=%+v", bg, fg)
	}
}

func TestPreferencesBatch1BoundsAndDiffIndicators(t *testing.T) {
	pr := state.Preferences{FontSize: 11, CodeFontSize: 20, CodeLineHeight: 1.85, DiffMarkers: "symbols"}
	if pr.FontSizeValue() != 11 {
		t.Fatalf("UI 字号 11px 应生效，实际=%v", pr.FontSizeValue())
	}
	if pr.CodeFontSizeValue() != 20 {
		t.Fatalf("代码字号 20px 应生效，实际=%v", pr.CodeFontSizeValue())
	}
	if pr.CodeLineHeightValue() != 1.85 {
		t.Fatalf("代码行高 1.85 应生效，实际=%v", pr.CodeLineHeightValue())
	}
	if pr.DiffIndicators() != editor.DiffClassic {
		t.Fatalf("symbols 模式应映射到 DiffClassic，实际=%v", pr.DiffIndicators())
	}
	pr.DiffMarkers = "color"
	if pr.DiffIndicators() != editor.DiffBars {
		t.Fatalf("color 模式应映射到 DiffBars，实际=%v", pr.DiffIndicators())
	}
}

func TestSettingsBatch1HeadlessRenderAndPreferredEditorReveal(t *testing.T) {
	h := newSettingsHarness(t)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Prefs.InlineCodeMode = codetheme.InlineModeCustom
	h.app.Prefs.DiffMarkers = "symbols"
	h.app.Prefs.CodeLightTheme = "solarized-light"
	h.app.Prefs.CodeDarkTheme = "dracula"
	h.settle()

	for _, want := range []string{"代码外观", "Solarized Light", "Dracula", "差异标记", "代码行高", "浅色预览", "深色预览"} {
		if !h.tester.HasText(want) {
			t.Fatalf("外观页缺少预期文案 %q", want)
		}
	}

	// 切换到常规页验证默认权限模式、平台展示，且不可配置的“默认权限 / 始终开启”行已移除，同时未安装外部编辑器/reveal 目标保留。
	t.Cleanup(kit.SetEditorsCacheForTest([]kit.DetectedEditor{{ID: "zed", Name: "Zed"}}))
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	if _, ok := kit.PreferredEditorFor(h.app.Prefs.PreferredEditor); ok {
		t.Fatal("PreferredEditor=reveal 时 preferredEditor 不应回退到已安装编辑器")
	}
	h.settle()
	for _, want := range []string{"默认权限模式", "平台"} {
		if !h.tester.HasText(want) {
			t.Fatalf("常规页缺少预期文案 %q", want)
		}
	}
	if h.tester.HasExactText("默认权限") || h.tester.HasText("始终开启") {
		t.Fatalf("常规页不应再展示不可配置的“默认权限 / 始终开启”只读项")
	}

	h.app.Prefs.PreferredEditor = "cursor-missing-custom"
	h.settle()
	if !h.tester.HasText("cursor-missing-custom（未安装）") {
		t.Fatalf("未安装的外部编辑器应保留展示，实际未找到预期文案")
	}
	assertCleanDialogTestSignals(t, h.tester)
}
