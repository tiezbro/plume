package shell

import (
	"plume/internal/app/shell/appearancehost"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

// TestT2ShellFontSyncAccentAndZeroRebuildAcrossTransitions 在真实主窗口验证纯字体同步、
// 190ms 过渡、64ms 折返、强调色切换、窗口失焦与减弱动效瞬切全过程 0 根重建与 0 信号违规。
func TestT2ShellFontSyncAccentAndZeroRebuildAcrossTransitions(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.tester.SetDark(false)
	h.settle()

	if h.viewRuns != 1 {
		t.Fatalf("初始挂载根构建次数应为 1，got=%d", h.viewRuns)
	}
	initFont := ui.Untrack(h.ctx.Theme).Font
	if initFont != "" {
		t.Fatalf("默认初始 UI 字体应为空，got=%q", initFont)
	}

	// 1. 纯切换浅色模式 UI 字体（明暗/强调色/对比度均不变）：窗口原生 ui.Theme.Font 必须实时更新且零重建。
	h.app.Prefs.LightUIFont = "SF Pro Text"
	h.app.Signals.Notify(kit.DomainTheme)
	h.tester.Frame()
	if got := ui.Untrack(h.ctx.Theme).Font; !strings.Contains(got, "SF Pro Text") {
		t.Fatalf("纯切换 UIFont 后主窗 ui.Theme.Font 未同步：got=%q", got)
	}
	if h.viewRuns != 1 {
		t.Fatalf("纯切换 UIFont 触发了根重建：viewRuns=%d", h.viewRuns)
	}

	h.app.Prefs.LightUIFont = "Helvetica"
	h.app.Signals.Notify(kit.DomainTheme)
	h.tester.Frame()
	if got := ui.Untrack(h.ctx.Theme).Font; !strings.Contains(got, "Helvetica") {
		t.Fatalf("二次切换 UIFont 后主窗 ui.Theme.Font 未同步：got=%q", got)
	}

	// 2. 190ms 浅→深过渡中帧 + 64ms 折返 + 落定 + 失焦 + 强调色切换 + 减弱动效瞬切，全程 0 重建。
	chatX, chatY := int(kit.RailWidth+kit.SidebarDefaultWidth)+60, 140
	lightPx := h.tester.Image().RGBAAt(chatX, chatY)

	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.Advance(64 * time.Millisecond)
	midPx := h.tester.Image().RGBAAt(chatX, chatY)
	if pixelLuma(midPx) >= pixelLuma(lightPx)-20 {
		t.Fatalf("64ms 浅→深过渡中亮度应显著下降：light=%v mid=%v", lightPx, midPx)
	}

	// 64ms 折返浅色
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.Advance(64 * time.Millisecond)
	revPx := h.tester.Image().RGBAAt(chatX, chatY)
	if pixelLuma(revPx) <= pixelLuma(midPx)+8 {
		t.Fatalf("64ms 折返浅色亮度应回升：mid=%v rev=%v", midPx, revPx)
	}

	// 落定深色
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	darkPx := h.tester.Image().RGBAAt(chatX, chatY)
	darkPal := kit.PlumePalette(true, h.app.Prefs.ResolvedAccentColorFor(true), h.app.Prefs.ContrastValueFor(true))
	if darkPx.R != darkPal.Shell.R || darkPx.G != darkPal.Shell.G || darkPx.B != darkPal.Shell.B {
		t.Fatalf("落定深色底色异常：got=%v want=%+v", darkPx, darkPal.Shell)
	}

	// 失焦与重新聚焦
	h.tester.SetWindowActive(false)
	h.tester.Frame()
	h.tester.SetWindowActive(true)
	h.tester.Frame()

	// 强调色切换（AccentEmerald #10B981）
	h.app.Prefs.DarkAccentColor = "#10B981"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.tester.Advance(200 * time.Millisecond)
	h.tester.Frame()
	if got := ui.Untrack(h.ctx.Theme).Accent; got != theme.AccentEmerald {
		t.Fatalf("强调色切换后主窗 ui.Theme.Accent 未落定：got=%+v want=%+v", got, theme.AccentEmerald)
	}

	// 减弱动效单帧瞬切浅色
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.tester.Frame()
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.Frame()
	snapPx := h.tester.Image().RGBAAt(chatX, chatY)
	if snapPx.R != lightPx.R || snapPx.G != lightPx.G || snapPx.B != lightPx.B {
		t.Fatalf("减弱动效单帧瞬切浅色未一步到位：got=%v want=%v", snapPx, lightPx)
	}

	if h.viewRuns != 1 {
		t.Fatalf("全过程根构建次数应恒为 1，got=%d", h.viewRuns)
	}
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked=%v", u)
	}
	if w := h.tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("OwnedWrites=%v", w)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("StaticEffects=%v", se)
	}
}

// TestT2ShellAppearanceThemedBoxCardsStayIsolated 验证设置外观页中浅/深主题 ThemedBox 预览卡
// 在主窗明暗切换、失焦与字体切换下互不串色且零重建。
func TestT2ShellAppearanceThemedBoxCardsStayIsolated(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.notifyAll()
	h.tester.SetDark(false)
	h.settle()

	lightCardRect, okL := h.tester.Find("浅色")
	darkCardRect, okD := h.tester.Find("深色")
	if !okL || !okD {
		t.Fatalf("外观页浅色/深色主题预览卡未找到：light=%v dark=%v", okL, okD)
	}

	sampleCardPreview := func(r ui.Rect) float64 {
		// 取预览卡迷你窗口右下对话主区的纯色留白（避开上方 AI 骨架线与下方输入框）。
		x := int(r.X + r.W*0.72)
		y := int(r.Y + r.H*0.45)
		return pixelLuma(h.tester.Image().RGBAAt(x, y))
	}

	lumaLightInLightWin := sampleCardPreview(lightCardRect)
	lumaDarkInLightWin := sampleCardPreview(darkCardRect)
	if lumaLightInLightWin < 180 || lumaDarkInLightWin > 80 {
		t.Fatalf("浅色主窗下浅/深预览卡亮度异常：lightCard=%.1f darkCard=%.1f", lumaLightInLightWin, lumaDarkInLightWin)
	}

	// 切换主窗为深色并失焦再恢复，同时切换 UI 字体：浅色预览卡仍亮、深色预览卡仍暗。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	h.tester.SetWindowActive(false)
	h.tester.Frame()
	h.app.Prefs.DarkUIFont = "Menlo"
	h.app.Signals.Notify(kit.DomainTheme)
	h.tester.Frame()

	lumaLightInDarkWin := sampleCardPreview(lightCardRect)
	lumaDarkInDarkWin := sampleCardPreview(darkCardRect)
	if lumaLightInDarkWin < 180 || lumaDarkInDarkWin > 80 {
		t.Fatalf("深色失焦主窗下浅/深预览卡发生串色：lightCard=%.1f darkCard=%.1f", lumaLightInDarkWin, lumaDarkInDarkWin)
	}
	if h.viewRuns != 1 {
		t.Fatalf("外观页预览与切主题/字体期间发生根重建：viewRuns=%d", h.viewRuns)
	}
}

// TestT2ShellSidebarReduceMotionBidirectionalHotToggle 验证以 ReduceMotion=on 启动后，
// 运行中热切为 ReduceMotion=off 时常驻侧栏分组折叠能恢复平滑动画（不再被挂载期 bool 永久冻死）。
func TestT2ShellSidebarReduceMotionBidirectionalHotToggle(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	seedTestSession(t, h, "双向热切减弱动效会话", nil)
	h.settle()

	// 1. ReduceMotion=on 下折叠「对话」分组：必须单帧瞬切无持续动画。
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.SectionKeyRecent)
	h.tester.Frame()
	if h.tester.Animating() {
		t.Fatalf("ReduceMotion=on 折叠侧栏分组不应产生动画")
	}

	// 2. 热切 ReduceMotion=off 后再次展开同一常驻侧栏分组：必须恢复 240ms 平滑折叠动画！
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.tester.Frame()

	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.SectionKeyRecent)
	h.tester.Frame()
	if !h.tester.Animating() {
		t.Fatalf("从 ReduceMotion=on 热切为 off 后，常驻侧栏分组展开应恢复动画，却仍被静态冻结")
	}

	h.tester.Advance(260 * time.Millisecond)
	h.tester.Frame()
	if h.viewRuns != 1 {
		t.Fatalf("侧栏 ReduceMotion 双向热切期间不应重建根树：viewRuns=%d", h.viewRuns)
	}
}
