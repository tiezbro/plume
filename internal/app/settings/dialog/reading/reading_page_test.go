// reading_page_test.go 验证「设置 › 阅读排版」页面渲染、5 套预设切换、草稿零落盘、更多参数展开与预览切换。
package reading

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/prefs"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

func TestReadingPagePresetsDraftAndPreview(t *testing.T) {
	saved := prefs.DefaultMarkdownStyle()
	saveCount := 0
	var lastDraft prefs.MarkdownStyleDraftSnap

	host := Host{
		ReadPref:  func() prefs.MarkdownStylePref { return saved },
		SavePref:  func(p prefs.MarkdownStylePref) { saved = p; saveCount++ },
		ResetPref: func() { saved = prefs.DefaultMarkdownStyle(); saveCount++ },
		ReadInlineSpec: func() codetheme.InlineSpec {
			return codetheme.InlineSpec{
				Mode:    codetheme.InlineModeApp,
				LightBg: codetheme.DefaultInlineLightBg,
				LightFg: codetheme.DefaultInlineLightFg,
				DarkBg:  codetheme.DefaultInlineDarkBg,
				DarkFg:  codetheme.DefaultInlineDarkFg,
			}
		},
		SetDraft: func(d prefs.MarkdownStyleDraftSnap) { lastDraft = d },
	}
	st := NewState()
	m := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.55)
		pal.Reduced = true
		theme.With(pal, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Shell), s.Padding(16)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 920, 1200)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()

	for _, want := range []string{
		m.SettingsReadingTitle(),
		m.SettingsReadingPresetAiry(),
		m.SettingsReadingPresetCodex(),
		m.SettingsReadingPresetMinimal(),
		m.SettingsReadingPresetCompact(),
		m.SettingsReadingPresetCustom(),
		m.SettingsReadingMoreParams(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("阅读排版页缺少期望文案 %q", want)
		}
	}

	// 1. 拖动草稿零落盘，且草稿实时下发。
	st.PreviewParam(func(p *markdownstyle.Parameters) { p.LineHeightPct = 182 })
	tt.Frame()
	if saveCount != 0 {
		t.Fatalf("PreviewParam 不得触发落盘，saveCount=%d", saveCount)
	}
	if !lastDraft.Active || lastDraft.Params.LineHeightPct != 182 {
		t.Fatalf("草稿未正确下发：%+v", lastDraft)
	}

	// 2. 切预设与 Deactivate 自动收束草稿。
	st.SelectPreset(markdownstyle.PresetMinimal)
	tt.Frame()
	if saved.Source != prefs.MarkdownBuiltin || saved.Preset != markdownstyle.PresetMinimal {
		t.Fatalf("切换预设未生效：%+v", saved)
	}
	if lastDraft.Active {
		t.Fatalf("切换预设后应清空草稿")
	}

	// 3. 切换预览场景与展开更多参数（minimal 下悬浮极简隐藏顶栏；切回 airy 后应显示 python 顶栏）。
	if err := tt.Click(m.SettingsReadingPreviewSceneCode()); err != nil {
		t.Fatalf("切换代码块场景失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("python") {
		t.Fatalf("minimal 悬浮极简代码块不应渲染语言顶栏")
	}
	st.SelectPreset(markdownstyle.PresetAiry)
	tt.Frame()
	if !tt.HasText("python") {
		t.Fatalf("airy 顶栏卡片代码块场景未渲染 python 语言标识")
	}
	if err := tt.Click(m.SettingsReadingMoreParams()); err != nil {
		t.Fatalf("展开更多参数失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.SettingsReadingGroupElements()) {
		t.Fatalf("展开更多参数后未显示元素渲染细节分组")
	}

	// 4. Deactivate 应落盘并清空草稿。
	st.PreviewParam(func(p *markdownstyle.Parameters) { p.InlineTintPct = 9 })
	st.Deactivate()
	if lastDraft.Active {
		t.Fatalf("Deactivate 后草稿必须清空")
	}
	if saved.Source != prefs.MarkdownCustom || saved.Custom == nil || saved.Custom.InlineTintPct != 9 {
		t.Fatalf("Deactivate 应将未提交草稿落盘：%+v", saved)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects: %v", se)
	}
}

func dumpTesterPNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func paletteForBuiltinSkin(id string) theme.Palette {
	samples := map[string]theme.SkinOverride{
		"light-clawd": {
			Key: "light-clawd", Dark: false,
			Shell: s.Hex("#FAF9F5"), Card: s.Hex("#F0EEE6"), Line: s.Hex("#E5E3DA"), LineSoft: s.Hex("#E5E3DA"),
			Ink: s.Hex("#2B2A28"), InkMuted: s.Hex("#63625C"), InkFaint: s.Hex("#7B7A75"),
			Accent: s.Hex("#B65534"), AccentDim: s.Hex("#EDEBE3"),
		},
		"light-peach": {
			Key: "light-peach", Dark: false,
			Shell: s.Hex("#FFF8F6"), Card: s.Hex("#FCEEEB"), Line: s.Hex("#F3DDD8"), LineSoft: s.Hex("#F3DDD8"),
			Ink: s.Hex("#3F2522"), InkMuted: s.Hex("#75504B"), InkFaint: s.Hex("#8C6A65"),
			Accent: s.Hex("#C9426A"), AccentDim: s.Hex("#FBDCE6"),
		},
		"dark-clawd": {
			Key: "dark-clawd", Dark: true,
			Shell: s.Hex("#191919"), Card: s.Hex("#262626"), Line: s.Hex("#2E2E2E"), LineSoft: s.Hex("#2E2E2E"),
			Ink: s.Hex("#E4E3E0"), InkMuted: s.Hex("#A09F9A"), InkFaint: s.Hex("#848380"),
			Accent: s.Hex("#DA7A5B"), AccentDim: s.Hex("#5B2D1E"),
		},
	}
	if ov, ok := samples[id]; ok {
		base := theme.Compute(ov.Dark, theme.AccentBlue, 0.55)
		p := theme.ApplySkin(base, ov)
		p.Reduced = true
		return p
	}
	p := theme.Compute(false, theme.AccentBlue, 0.55)
	p.Reduced = true
	return p
}

// TestReadingPageDumpQASnapshots 仅在显式设置 PLUME_DUMP_QA_DIR 时导出阅读排版页多状态与多皮肤真渲染截图。
func TestReadingPageDumpQASnapshots(t *testing.T) {
	dir := os.Getenv("PLUME_DUMP_QA_DIR")
	if dir == "" {
		t.Skip("set PLUME_DUMP_QA_DIR to export QA PNGs")
	}
	renderWithPalette := func(pal theme.Palette, h int, fn func(*ui.Tester, *State, locales.Messages)) {
		saved := prefs.DefaultMarkdownStyle()
		st := NewState()
		m := locales.In("zh-Hans")
		host := Host{
			ReadPref:    func() prefs.MarkdownStylePref { return saved },
			SavePref:    func(p prefs.MarkdownStylePref) { saved = p },
			ResetPref:   func() { saved = prefs.DefaultMarkdownStyle() },
			InitialDark: func() bool { return pal.DarkMix >= 0.5 },
			ReadInlineSpec: func() codetheme.InlineSpec {
				return codetheme.InlineSpec{
					Mode:    codetheme.InlineModeApp,
					LightBg: codetheme.DefaultInlineLightBg,
					LightFg: codetheme.DefaultInlineLightFg,
					DarkBg:  codetheme.DefaultInlineDarkBg,
					DarkFg:  codetheme.DefaultInlineDarkFg,
				}
			},
		}
		tt := ui.NewTester(func() {
			theme.With(pal, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Shell), s.Padding(20)).Children(func() {
					BuildPage(m, st, host)
				})
			})
		}, 920, float32(h))
		defer tt.Close()
		tt.SetLocale("zh-Hans")
		tt.Frame()
		fn(tt, st, m)
	}

	light := theme.Compute(false, theme.AccentBlue, 0.55)
	light.Reduced = true
	renderWithPalette(light, 780, func(tt *ui.Tester, st *State, m locales.Messages) {
		dumpTesterPNG(t, dir, "01_reading_airy_light.png", tt)

		st.SelectPreset(markdownstyle.PresetCodex)
		tt.Frame()
		dumpTesterPNG(t, dir, "02_reading_codex_light.png", tt)

		st.SelectPreset(markdownstyle.PresetMinimal)
		tt.Frame()
		dumpTesterPNG(t, dir, "03_reading_minimal_light.png", tt)

		st.SelectPreset(markdownstyle.PresetCompact)
		st.previewSceneSig.Set(sceneDoc)
		tt.Frame()
		dumpTesterPNG(t, dir, "04_reading_compact_doc_light.png", tt)

		st.SelectPreset(markdownstyle.PresetAiry)
		st.previewSceneSig.Set(sceneCode)
		tt.Frame()
		dumpTesterPNG(t, dir, "05_reading_code_card_light.png", tt)

		st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeStyle = markdownstyle.CodeTerminal })
		st.previewDarkSig.Set(true)
		tt.Frame()
		dumpTesterPNG(t, dir, "06_reading_code_terminal_dark.png", tt)

		st.previewDarkSig.Set(false)
		st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeStyle = markdownstyle.CodeFloating })
		tt.Frame()
		dumpTesterPNG(t, dir, "07_reading_code_floating_light.png", tt)

		st.CommitParam(func(p *markdownstyle.Parameters) { p.CodeStyle = markdownstyle.CodeBorderless })
		tt.Frame()
		dumpTesterPNG(t, dir, "08_reading_code_borderless_light.png", tt)
	})

	renderWithPalette(light, 1960, func(tt *ui.Tester, st *State, m locales.Messages) {
		st.moreOpenSig.Set(true)
		st.CommitParam(func(p *markdownstyle.Parameters) { p.InlineColorMode = markdownstyle.ColorCustom })
		tt.Frame()
		dumpTesterPNG(t, dir, "09_reading_more_expanded_light.png", tt)
	})

	for _, tc := range []struct {
		id, file string
	}{
		{"light-clawd", "10_reading_clawd_light.png"},
		{"light-peach", "11_reading_peach_light.png"},
		{"dark-clawd", "12_reading_clawd_dark.png"},
	} {
		renderWithPalette(paletteForBuiltinSkin(tc.id), 780, func(tt *ui.Tester, st *State, m locales.Messages) {
			dumpTesterPNG(t, dir, tc.file, tt)
		})
	}
}
