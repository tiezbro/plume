// settings_appearance_presets_test.go 无头验证外观页浅/深独立主题预设、行内代码描边、代码字距、
// 指针光标开关、取色弹层以及整页「恢复默认」将 FontSmoothing 置为 false 并通知宿主，且全链路零信号违规。
package appearance

import (
	"slices"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertCleanSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func newAppearanceTestApp(darkTarget *bool) (*state.App, *Host, *[]bool) {
	var fontSmoothCalls []bool
	a := &state.App{
		Prefs: state.DefaultPreferences(),
	}
	a.Host.SetFontSmoothing = func(on bool) {
		fontSmoothCalls = append(fontSmoothCalls, on)
	}
	host := &Host{
		ActiveStudioSkinInfo: func(locales.Messages) (string, string, bool) { return "", "", false },
		ActiveSkinOverride:   func() *theme.SkinOverride { return nil },
		ApplySkinStudioID:    func(*string) bool { return false },
		ResolvedDarkTarget:   func() bool { return *darkTarget },
		SetThemeSource:       func(src mygo.ThemeSource) { a.Prefs.Theme = string(src) },
		NotifyPopoutWindows:  func() {},
		SetFontSmoothingPreference: func(on bool, _ string) {
			a.Prefs.FontSmoothing = state.BoolPtr(on)
			a.Host.SetFontSmoothing(on)
		},
		SetWindowVibrancy: func(on bool) {
			a.Prefs.Vibrancy = state.BoolPtr(on)
		},
	}
	return a, host, &fontSmoothCalls
}

func TestAppearanceIndependentPresetsControlsAndResetFontSmoothingFalse(t *testing.T) {
	darkMode := false
	a, host, fontSmoothCalls := newAppearanceTestApp(&darkMode)
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.ScrollView().Key("test-app-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildAppearancePage(a, host, m)
			})
		})
	}, 960, 2200)
	tester.Frame()

	// 1. 浅色模式下点选 Sage 预设，仅更新 Light*，绝不污染 Dark*。
	if err := tester.Click("Sage"); err != nil {
		t.Fatalf("浅色模式点击 Sage 预设失败：%v", err)
	}
	tester.Frame()
	if a.Prefs.LightAccentColor != "#1F9D6B" || a.Prefs.LightBackground != "#F4F9F6" || a.Prefs.DarkAccentColor != "" || a.Prefs.DarkBackground != "" {
		t.Fatalf("浅色预设不应写入 Dark*：light=(%q,%q) dark=(%q,%q)",
			a.Prefs.LightAccentColor, a.Prefs.LightBackground, a.Prefs.DarkAccentColor, a.Prefs.DarkBackground)
	}

	// 2. 切到深色模式并通知 Theme 域信号，点选 Moss 预设，仅更新 Dark*，保留浅色 Sage 配置。
	darkMode = true
	a.Signals.Notify(kit.DomainTheme)
	tester.Frame()
	if err := tester.Click("Moss"); err != nil {
		t.Fatalf("深色模式点击 Moss 预设失败：%v", err)
	}
	tester.Frame()
	if a.Prefs.DarkAccentColor != "#3ECF8E" || a.Prefs.DarkBackground != "#121614" || a.Prefs.LightAccentColor != "#1F9D6B" {
		t.Fatalf("深色预设应独立更新 Dark* 且保留 Light*：light=%q dark=(%q,%q)",
			a.Prefs.LightAccentColor, a.Prefs.DarkAccentColor, a.Prefs.DarkBackground)
	}

	// 3. 验证「使用指针光标」「代码字距」与迁出后的「阅读排版」跳转入口。
	clickSwitch := func(name string) {
		t.Helper()
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleSwitch && info.Name == name {
				tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
				return
			}
		}
		t.Fatalf("找不到 RoleSwitch %q", name)
	}
	if _, ok := tester.Find("阅读排版"); !ok {
		t.Fatalf("外观页应渲染「阅读排版」跳转入口，texts=%v", tester.Texts())
	}
	clickSwitch("使用指针光标")
	tester.Frame()
	if !a.Prefs.UsePointerCursorEnabled() {
		t.Fatal("开启使用指针光标后应返回 true")
	}
	if _, ok := tester.Find("代码字距"); !ok {
		t.Fatalf("外观页应渲染「代码字距」设置项，texts=%v", tester.Texts())
	}
	if err := tester.Click("会话末尾"); err != nil {
		t.Fatalf("点击待办清单位置「会话末尾」失败：%v", err)
	}
	tester.Frame()
	if !a.Prefs.TodoInTranscript() || a.Prefs.TodoPosition != "transcript" {
		t.Fatalf("切到会话末尾后 TodoPosition 应为 transcript，实际=%q", a.Prefs.TodoPosition)
	}

	// 4. 点击整页底部的「恢复默认」（页面上方代码区也有同名按钮，故选取最底部按钮），
	// 验证所有独立外观项复位（含背景图与磨砂）、先清空背景偏好再调 ApplySkinStudioID(nil) 清缓存，
	// 且 FontSmoothing 恢复为 false 并调用 SetFontSmoothing(false)。
	resetAppliedSkinNil := false
	bgClearedBeforeSkinClear := false
	host.ApplySkinStudioID = func(id *string) bool {
		if id == nil {
			resetAppliedSkinNil = true
			bgClearedBeforeSkinClear = a.Prefs.ChatBackground == nil && !a.Prefs.GrainEnabled()
		}
		return false
	}
	a.Prefs.CodeLetterSpacing = 0.06
	a.Prefs.FontSmoothing = state.BoolPtr(true)
	a.Prefs.Grain = "grain"
	a.Prefs.ChatBackground = &state.ChatBackgroundPrefs{
		File:      "chat-123.png",
		Fit:       "tile",
		Strength:  0.38,
		Effect:    "dither",
		OnNewChat: state.BoolPtr(true),
		InChat:    state.BoolPtr(true),
	}
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	var resetRect ui.Rect
	foundReset := false
	for _, info := range tester.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "恢复默认" {
			if !foundReset || info.Bounds.Y > resetRect.Y {
				resetRect = info.Bounds
				foundReset = true
			}
		}
	}
	if !foundReset {
		t.Fatal("找不到整页底部「恢复默认」按钮")
	}
	tester.ClickAt(ui.Point{X: resetRect.X + resetRect.W/2, Y: resetRect.Y + resetRect.H/2})
	tester.Frame()
	if a.Prefs.LightAccentColor != "" || a.Prefs.DarkAccentColor != "" || a.Prefs.CodeLetterSpacing != 0 || a.Prefs.InlineCodeBorderEnabled() || a.Prefs.UsePointerCursorEnabled() {
		t.Fatalf("恢复默认后新增外观偏好未清空：%+v", a.Prefs)
	}
	if a.Prefs.GrainEnabled() || a.Prefs.ChatBackground != nil {
		t.Fatalf("恢复默认后应同步清空磨砂与首页背景：grain=%v bg=%+v", a.Prefs.GrainEnabled(), a.Prefs.ChatBackground)
	}
	if !resetAppliedSkinNil || !bgClearedBeforeSkinClear {
		t.Fatalf("恢复默认应先清空背景偏好再经 ApplySkinStudioID(nil) 触发 ClearBackdropCache：called=%v clearedBefore=%v", resetAppliedSkinNil, bgClearedBeforeSkinClear)
	}
	if a.Prefs.FontSmoothing == nil || *a.Prefs.FontSmoothing != false || a.Prefs.FontSmoothingEnabled() {
		t.Fatalf("恢复默认后 FontSmoothing 应对齐 Electron 置为 false：got=%v", a.Prefs.FontSmoothing)
	}
	if !slices.Equal(*fontSmoothCalls, []bool{false}) {
		t.Fatalf("恢复默认应调用 SetFontSmoothing(false)，实际回调=%v", *fontSmoothCalls)
	}
	assertCleanSignals(t, tester)
}
