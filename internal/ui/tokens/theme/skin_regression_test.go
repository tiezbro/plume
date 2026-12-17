// skin_regression_test.go 覆盖启用皮肤时对比度/强调色响应与 ApplyContextWithFont 全部语义色通道缓存更新回归。
package theme

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestResolveWithSkinRespondsToContrastAndFallbackAccent(t *testing.T) {
	skin := &SkinOverride{
		Key:   "workshop-demo",
		Dark:  false,
		Shell: s.Hex("#f5f5f5"),
	}
	accent := ui.NewSignal(s.Hex("#339cff"))
	contrast := ui.NewSignal(1.0)
	var pal *Resolver
	tester := ui.NewTester(func() {
		pal = NewResolver(func() Target {
			return Target{
				Dark:     false,
				Accent:   accent.Get(),
				Contrast: contrast.Get(),
				Skin:     skin,
				Reduced:  true,
			}
		})
	}, 400, 300)

	tester.Frame()
	p1 := pal.Peek()

	// 1. 提高对比度后，未由皮肤硬写的衍生前景/边线色必须随 contrast 改变，不得命中旧缓存。
	contrast.Set(1.6)
	tester.Frame()
	p2 := pal.Peek()
	if p2.InkMuted == p1.InkMuted && p2.Line == p1.Line {
		t.Fatalf("启用皮肤后调整对比度应重算色板，却命中旧缓存：p1=%+v p2=%+v", p1, p2)
	}

	// 2. 皮肤未覆写 Accent（Alpha==0）时，调整用户强调色应实时反映到 Accent。
	accent.Set(s.Hex("#e04f5f"))
	tester.Frame()
	p3 := pal.Peek()
	if p3.Accent == p2.Accent {
		t.Fatalf("皮肤未覆写 Accent 时调整用户强调色应生效：p2.Accent=%+v p3.Accent=%+v", p2.Accent, p3.Accent)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
}

func TestApplyContextWithFontUpdatesAllCustomChannels(t *testing.T) {
	base := Compute(false, s.Hex("#339cff"), 1.0)
	base.HasSkin = true
	cur := ui.NewSignal(base)
	var applied ui.Theme
	tester := ui.NewTester(func() {
		c := ui.Current()
		var syncer contextThemeSyncer
		ui.Effect(func() {
			p := cur.Get()
			ui.Untrack(func() struct{} {
				syncer.apply(c, p, "Inter")
				applied = *c.Theme()
				return struct{}{}
			})
		})
	}, 400, 300)

	tester.Frame()

	// 仅改变此前缓存键漏检的 5 个通道，验证原生 ui.Theme 必须同步更新。
	next := base
	next.CardHover = s.Hex("#e1e4ea")
	next.Elevated = s.Hex("#d5d9e2")
	next.Line = s.Hex("#b8beca")
	next.InkMuted = s.Hex("#4b5563")
	next.OnAccent = s.Hex("#111111")
	cur.Set(next)
	tester.Frame()

	if applied.SurfaceHover != next.CardHover ||
		applied.SurfacePressed != next.Elevated ||
		applied.Border != next.Line ||
		applied.TextMuted != next.InkMuted ||
		applied.AccentText != next.OnAccent {
		t.Fatalf("ApplyContextWithFont 缓存未检测到次级语义色通道变更：got=%+v want=(%v,%v,%v,%v,%v)",
			applied, next.CardHover, next.Elevated, next.Line, next.InkMuted, next.OnAccent)
	}
}

func TestSettingsSurfaceTokensFollowLightSkinAndCustomColors(t *testing.T) {
	// 1. 默认浅色保持 Airy Light 像素基线（#fafbfc / #f3f4f7 / #ffffff）。
	defLight := Compute(false, AccentBlue, 0.6)
	if defLight.SettingsBg != s.RGB(250, 251, 252) ||
		defLight.SettingsNav != s.RGB(243, 244, 247) ||
		defLight.SettingsCard != s.RGB(255, 255, 255) {
		t.Fatalf("默认浅色设置表面色偏离基线：bg=%+v nav=%+v card=%+v", defLight.SettingsBg, defLight.SettingsNav, defLight.SettingsCard)
	}

	// 2. 浅色皮肤（如 Mint Morning）必须将设置页画布、左导航与卡片跟随皮肤色值，不能停留在默认浅色。
	mint := SkinOverride{
		Key:      "light-mint",
		Dark:     false,
		Shell:    s.Hex("#F6FBF8"),
		Sidebar:  s.Hex("#EEF7F1"),
		Card:     s.Hex("#EDF6F0"),
		Float:    s.Hex("#FFFFFF"),
		LineSoft: s.Hex("#DCECE2"),
		Accent:   s.Hex("#0C875D"),
	}
	mintPal := ApplySkin(Compute(false, mint.Accent, 0.6), mint)
	if mintPal.SettingsBg != mint.Shell ||
		mintPal.SettingsNav != mint.Sidebar ||
		mintPal.SettingsCard != mint.Card ||
		mintPal.SettingsBorder != mint.LineSoft ||
		mintPal.SettingsCardBorder != mint.LineSoft ||
		mintPal.SettingsNavActive != mint.Shell {
		t.Fatalf("浅色皮肤设置表面未跟随皮肤色板：got=(bg=%+v nav=%+v active=%+v card=%+v border=%+v)",
			mintPal.SettingsBg, mintPal.SettingsNav, mintPal.SettingsNavActive, mintPal.SettingsCard, mintPal.SettingsBorder)
	}

	// 3. 当浅色皮肤的 Shell 与 Sidebar 同色时，导航选中态应回退到 Float 或 CardHover 保持可区分。
	flat := mint
	flat.Sidebar = flat.Shell
	flatPal := ApplySkin(Compute(false, flat.Accent, 0.6), flat)
	if flatPal.SettingsNavActive == flatPal.SettingsNav {
		t.Fatalf("同底浅色皮肤的导航选中态应与导航栏区分：active=%+v nav=%+v", flatPal.SettingsNavActive, flatPal.SettingsNav)
	}

	// 4. Oklab 过渡中段应连续插值，不在过渡末帧突变。
	mid := Mix(defLight, mintPal, 0.5)
	if mid.SettingsBg == defLight.SettingsBg || mid.SettingsBg == mintPal.SettingsBg {
		t.Fatalf("默认浅色到浅色皮肤过渡中段 SettingsBg 应连续插值：mid=%+v", mid.SettingsBg)
	}

	// 5. 自定义浅色基底色应同步更新设置表面；仅自定义深色基底时浅色模式仍保持默认浅色表面。
	customLight := ComputeWithColors(false, AccentBlue, 0.6, BaseColors{LightBg: s.Hex("#F8F4EC"), LightFg: s.Hex("#2C2A29")})
	if customLight.SettingsBg != s.Hex("#F8F4EC") || customLight.SettingsNav != customLight.Sidebar || customLight.SettingsCard != customLight.Card {
		t.Fatalf("自定义浅色基底未应用到设置表面：bg=%+v nav=%+v card=%+v", customLight.SettingsBg, customLight.SettingsNav, customLight.SettingsCard)
	}
	darkOnlyCustom := ComputeWithColors(false, AccentBlue, 0.6, BaseColors{DarkBg: s.Hex("#121614")})
	if darkOnlyCustom.SettingsBg != defLight.SettingsBg || darkOnlyCustom.SettingsCard != defLight.SettingsCard {
		t.Fatalf("仅自定义深色基底不应改动浅色模式默认设置表面：got=(%+v,%+v) want=(%+v,%+v)",
			darkOnlyCustom.SettingsBg, darkOnlyCustom.SettingsCard, defLight.SettingsBg, defLight.SettingsCard)
	}
}
