package theme

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestComputeWithColorsAndEpochAndApplyContextFont(t *testing.T) {
	base := BaseColors{
		LightBg: s.Hex("#F8F4EC"),
		LightFg: s.Hex("#2C2A29"),
		DarkBg:  s.Hex("#121614"),
		DarkFg:  s.Hex("#E6F2EC"),
	}
	pl := ComputeWithColors(false, s.Hex("#3ECF8E"), 0.6, base)
	if !pl.HasCustomColors || pl.Shell != base.LightBg || pl.Ink != base.LightFg || pl.Input != base.LightBg {
		t.Fatalf("浅色自定义色板派生异常：%+v", pl)
	}
	pd := ComputeWithColors(true, s.Hex("#3ECF8E"), 0.6, base)
	if !pd.HasCustomColors || pd.Shell != base.DarkBg || pd.Ink != base.DarkFg {
		t.Fatalf("深色自定义色板派生异常：%+v", pd)
	}

	curBase := ui.NewSignal(BaseColors{})
	var pal *Resolver
	var gotThemeFont string
	var gotThemeBg s.Color
	tester := ui.NewTester(func() {
		c := ui.Current()
		pal = NewResolver(func() Target {
			return Target{
				Dark:     true,
				Accent:   s.Hex("#339cff"),
				Contrast: 0.6,
				Base:     curBase.Get(),
				Reduced:  true,
				UIFont:   "Inter, sans-serif",
			}
		})
		ui.Effect(func() {
			_ = pal.Get()
			th := c.Theme()
			gotThemeFont = th.Font
			gotThemeBg = th.Background
		})
	}, 320, 200)
	tester.Frame()
	ep0 := pal.Peek().Epoch

	curBase.Set(base)
	tester.Frame()
	if got := pal.Peek().Epoch; got <= ep0 {
		t.Fatalf("修改自定义基底色后 Epoch 应递增：before=%d after=%d", ep0, got)
	}
	if gotThemeFont != "Inter, sans-serif" {
		t.Fatalf("ApplyContextWithFont 应同步 ui.Theme.Font，实际=%q", gotThemeFont)
	}
	if gotThemeBg != base.DarkBg {
		t.Fatalf("ApplyContextWithFont 应同步自定义背景色到 ui.Theme.Background：got=%+v want=%+v", gotThemeBg, base.DarkBg)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestParseHexAndUnifiedPresetTokens(t *testing.T) {
	if col, ok := ParseHex(" #339cff "); !ok || col != AccentBlue {
		t.Fatalf("ParseHex(#339cff) 异常: ok=%v col=%+v want=%+v", ok, col, AccentBlue)
	}
	if col, ok := ParseHex("fff"); !ok || col != s.Hex(DefaultLightBgHex) {
		t.Fatalf("ParseHex(fff) 3 位简写解析异常: ok=%v col=%+v", ok, col)
	}
	if _, ok := ParseHex("not-a-color"); ok {
		t.Fatal("非法色串不应解析成功")
	}
	if got := ParseHexOr("xyz", AccentRose); got != AccentRose {
		t.Fatalf("ParseHexOr 非法输入应回退 fallback, got=%+v", got)
	}

	if len(LightAppearancePresets) != 4 || len(DarkAppearancePresets) != 4 {
		t.Fatalf("外观预设组数异常: light=%d dark=%d", len(LightAppearancePresets), len(DarkAppearancePresets))
	}
	for _, pr := range append(append([]AppearancePreset(nil), LightAppearancePresets...), DarkAppearancePresets...) {
		if _, ok := ParseHex(pr.Accent); !ok {
			t.Fatalf("预设 %s Accent Hex 非法: %q", pr.ID, pr.Accent)
		}
		if _, ok := ParseHex(pr.Bg); !ok {
			t.Fatalf("预设 %s Bg Hex 非法: %q", pr.ID, pr.Bg)
		}
		if _, ok := ParseHex(pr.Fg); !ok {
			t.Fatalf("预设 %s Fg Hex 非法: %q", pr.ID, pr.Fg)
		}
		if pr.Preview.A == 0 {
			t.Fatalf("预设 %s Preview 色透明", pr.ID)
		}
	}

	for name, tp := range map[string]TerminalPalette{"light": TerminalLightPalette, "dark": TerminalDarkPalette} {
		if tp.Background.A == 0 || tp.Foreground.A == 0 || tp.Selection.A == 0 {
			t.Fatalf("终端 %s 色板基础色缺失: %+v", name, tp)
		}
		for i, c := range tp.ANSI {
			if c.A == 0 {
				t.Fatalf("终端 %s ANSI[%d] 缺失", name, i)
			}
		}
	}
}

func TestSkinAccentForegroundPreservesReadableOverride(t *testing.T) {
	base := Compute(false, AccentBlue, 0.5)
	for _, tc := range []struct {
		background, preferred s.Color
		keep                  bool
	}{
		{s.RGB(255, 255, 255), s.RGB(20, 30, 40), true},
		{s.RGB(0, 0, 0), s.RGB(230, 240, 250), true},
		{AccentBlue, s.RGB(255, 255, 255), false},
		{AccentBlue, AccentBlue, false},
	} {
		p := ApplySkin(base, SkinOverride{Accent: tc.background, OnAccent: tc.preferred})
		if ratio := ContrastRatio(p.Accent, p.OnAccent); ratio < 4.5 {
			t.Errorf("皮肤对比度 %.3f", ratio)
		}
		if tc.keep && p.OnAccent != tc.preferred {
			t.Errorf("可读皮肤前景应保留 got=%v want=%v", p.OnAccent, tc.preferred)
		}
	}
}

func TestDarkWindowBgLighterThanShell(t *testing.T) {
	for _, contrast := range []float64{0, 0.6, 1.0} {
		dark := Compute(true, AccentBlue, contrast)
		if RelativeLuminance(dark.WindowBg) <= RelativeLuminance(dark.Shell) {
			t.Fatalf("深色默认主题 contrast=%.1f 外圈 WindowBg(%+v) 应略浅于对话主区 Shell(%+v)", contrast, dark.WindowBg, dark.Shell)
		}
		if dark.WindowTint != dark.WindowBg.Alpha(0.76) {
			t.Fatalf("深色默认主题 contrast=%.1f WindowTint=%+v, want %+v", contrast, dark.WindowTint, dark.WindowBg.Alpha(0.76))
		}
		light := Compute(false, AccentBlue, contrast)
		if RelativeLuminance(light.WindowBg) >= RelativeLuminance(light.Shell) {
			t.Fatalf("浅色默认主题 contrast=%.1f 外圈 WindowBg(%+v) 应略深于对话主区 Shell(%+v)", contrast, light.WindowBg, light.Shell)
		}
	}

	defCustom := ComputeWithColors(true, AccentBlue, 0.6, BaseColors{
		DarkBg: s.Hex(DefaultDarkBgHex),
		DarkFg: s.Hex(DefaultDarkFgHex),
	})
	defBuiltIn := Compute(true, AccentBlue, 0.6)
	if defCustom.WindowBg != defBuiltIn.WindowBg || defCustom.WindowTint != defBuiltIn.WindowTint {
		t.Fatalf("默认深色经 ComputeWithColors 与 Compute 派生的外圈色应一致：custom=(%+v,%+v) builtin=(%+v,%+v)",
			defCustom.WindowBg, defCustom.WindowTint, defBuiltIn.WindowBg, defBuiltIn.WindowTint)
	}

	for _, pr := range DarkAppearancePresets {
		bg, ok1 := ParseHex(pr.Bg)
		fg, ok2 := ParseHex(pr.Fg)
		if !ok1 || !ok2 {
			t.Fatalf("深色预设 %s 色值非法", pr.ID)
		}
		p := ComputeWithColors(true, AccentBlue, 0.6, BaseColors{DarkBg: bg, DarkFg: fg})
		if RelativeLuminance(p.WindowBg) <= RelativeLuminance(p.Shell) {
			t.Fatalf("深色预设 %s 外圈 WindowBg(%+v) 应略浅于对话主区 Shell(%+v)", pr.ID, p.WindowBg, p.Shell)
		}
	}
}
