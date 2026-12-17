// settings_unified_visual_test.go 验证统一设置规范下的多页面渲染无异常，并在设置 PLUME_POLISH_SNAP_DIR 时导出全站设置弹窗真渲染快照供视觉审查。
package dialog

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestSettingsUnifiedSystemSnapshots(t *testing.T) {
	snapDir := os.Getenv("PLUME_POLISH_SNAP_DIR")
	app := newNarrowSettingsApp(t)
	app.Prefs.ReduceMotion = "off"
	app.Prefs.Model = "claude-opus-4-6"
	darkSig := ui.NewSignal(false)
	host := newNarrowSettingsHost()
	host.Appearance.ResolvedDarkTarget = func() bool { return darkSig.Peek() }
	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(darkSig.Get(), s.RGB(59, 130, 246), 0)
		})
		theme.ApplyContextWithFont(ui.Untrack(pal.Get), "")
		theme.Bind(pal)
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			theme.ApplyContextWithFont(cur, "")
		})
		ui.Current().Root().Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Background(cur.Shell)
		}))
		BuildSettingsOverlay(app, host)
	}, 1180, 860)
	defer tt.Close()

	save := func(name string) {
		if snapDir == "" {
			return
		}
		if err := os.MkdirAll(snapDir, 0o755); err != nil {
			t.Fatalf("创建截图目录失败: %v", err)
		}
		f, err := os.Create(filepath.Join(snapDir, name))
		if err != nil {
			t.Fatalf("创建 PNG 失败: %v", err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatalf("编码 PNG 失败: %v", err)
		}
	}

	switchTo := func(sec state.SettingsSectionID, dark bool, loc string, advanceSteps int) {
		darkSig.Set(dark)
		tt.SetLocale(loc)
		app.Settings.SettingsSection = sec
		app.SyncSettingsSignals()
		tt.Frame()
		tt.Frame()
		for range advanceSteps {
			tt.Advance(25 * time.Millisecond)
			tt.Frame()
		}
	}

	// 1. 流式对话页（浅色中文）：默认模糊聚焦置首、统一页头、5 款可视化等待指示器卡片。
	switchTo(state.SecStreaming, false, "zh-Hans", 10)
	save("01_dialog_streaming_light_zh.png")
	// 1b. 向下轻滚完整展示底部 5 款实时可视化等待指示器卡片网格（浅色中文）。
	kit.EnsureScroll(&app.Settings.SettingsScroll).ScrollTo(0, 260)
	tt.Frame()
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	save("06_dialog_streaming_wait_cards_light_zh.png")
	kit.EnsureScroll(&app.Settings.SettingsScroll).ScrollTo(0, 0)

	// 2. 流式对话页（深色英文）：推进足够帧让纯英文流式正文进入视野，并校验绝不残留旧中文「灯塔」。
	switchTo(state.SecStreaming, true, "en", 36)
	save("02_dialog_streaming_dark_en.png")
	// 2b. 深色英文底部 5 款等待指示器卡片网格完整特写。
	kit.EnsureScroll(&app.Settings.SettingsScroll).ScrollTo(0, 260)
	tt.Frame()
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	save("07_dialog_streaming_wait_cards_dark_en.png")
	kit.EnsureScroll(&app.Settings.SettingsScroll).ScrollTo(0, 0)

	// 3. 常规设置页（浅色中文）：统一图标徽章页头 + 分组卡片微投影 + 左导航层次。
	switchTo(state.SecGeneral, false, "zh-Hans", 2)
	save("03_dialog_general_light_zh.png")

	// 4. 外观设置页与交互动效页（浅色中文 & 深色中文）：验证圆润主题卡、交互动效微型工作台与丝滑调参台。
	switchTo(state.SecAppearance, false, "zh-Hans", 2)
	save("04_dialog_appearance_light_zh.png")
	switchTo(state.SecAppearance, true, "zh-Hans", 2)
	save("09_dialog_appearance_dark_zh.png")
	switchTo(state.SecMotion, false, "zh-Hans", 4)
	save("10_dialog_motion_light_zh.png")
	switchTo(state.SecMotion, true, "zh-Hans", 4)
	save("11_dialog_motion_dark_zh.png")

	// 5. 默认模型页（深色中文）：统一页头 + 图标引导 + 下拉框对比度。
	switchTo(state.SecDefaultModels, true, "zh-Hans", 2)
	save("05_dialog_defaultmodels_dark_zh.png")

	// 6. 默认模型页（浅色中文）：重点核对无隔线雪白浮卡、云灰无竖线导航、行首图标与整体 Airy Light 质感。
	switchTo(state.SecDefaultModels, false, "zh-Hans", 2)
	save("08_dialog_defaultmodels_light_zh.png")

	if len(tt.Untracked()) > 0 || len(tt.OwnedWrites()) > 0 || len(tt.StaticEffects()) > 0 {
		t.Fatalf("统一设置页渲染发现响应式异常: untracked=%v owned=%v static=%v", tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestSettingsDialogBackgroundFollowsLightSkin(t *testing.T) {
	app := newNarrowSettingsApp(t)
	app.Prefs.ReduceMotion = "on"
	app.Settings.SettingsSection = state.SecGeneral
	skinSig := ui.NewSignal[*theme.SkinOverride](nil)
	host := newNarrowSettingsHost()
	host.Appearance.ResolvedDarkTarget = func() bool { return false }
	host.Appearance.ActiveSkinOverride = func() *theme.SkinOverride { return skinSig.Peek() }

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			base := theme.Compute(false, s.RGB(59, 130, 246), 0.6)
			if sk := skinSig.Get(); sk != nil {
				return theme.ApplySkin(base, *sk)
			}
			return base
		})
		theme.ApplyContextWithFont(ui.Untrack(pal.Get), "")
		theme.Bind(pal)
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			theme.ApplyContextWithFont(cur, "")
		})
		ui.Current().Root().Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Background(cur.Shell)
		}))
		BuildSettingsOverlay(app, host)
	}, 1180, 860)
	defer tt.Close()

	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	dlg, ok := tt.AccessByRole(ui.RoleDialog, locales.In("zh-Hans").SettingsTitle())
	if !ok || dlg.Bounds.W <= 300 || dlg.Bounds.H <= 200 {
		t.Fatalf("未找到有效的设置弹窗 Dialog 节点: ok=%v bounds=%+v", ok, dlg.Bounds)
	}
	// 1180×860 宽窗下左侧导航固定宽 240 DIP，右侧内容区最大宽 740 DIP 居中，两端留白可稳定采样背景像素。
	navPt := image.Pt(int(dlg.Bounds.X+120), int(dlg.Bounds.Y+dlg.Bounds.H-12))
	rightPt := image.Pt(int(dlg.Bounds.X+dlg.Bounds.W-16), int(dlg.Bounds.Y+dlg.Bounds.H-16))

	expectPixelNear := func(stage string, got color.RGBA, want s.Color) {
		t.Helper()
		absDiff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		if absDiff(got.R, want.R) > 2 || absDiff(got.G, want.G) > 2 || absDiff(got.B, want.B) > 2 {
			t.Fatalf("%s 像素不符: got=rgb(%d,%d,%d) want=rgb(%d,%d,%d)", stage, got.R, got.G, got.B, want.R, want.G, want.B)
		}
	}

	// 1. 默认浅色保持云灰左导航 #f3f4f7 与珍珠白画布 #fafbfc。
	imgDefault := tt.Image()
	expectPixelNear("默认浅色左导航", imgDefault.RGBAAt(navPt.X, navPt.Y), s.RGB(243, 244, 247))
	expectPixelNear("默认浅色右侧画布", imgDefault.RGBAAt(rightPt.X, rightPt.Y), s.RGB(250, 251, 252))

	// 2. 切换浅色皮肤（模拟 Peach Cream）后，左导航与右侧画布像素必须跟随皮肤 Sidebar/Shell。
	peach := &theme.SkinOverride{
		Key:      "light-peach",
		Dark:     false,
		Shell:    s.RGB(255, 248, 246),
		Sidebar:  s.RGB(253, 238, 236),
		Card:     s.RGB(252, 238, 235),
		LineSoft: s.RGB(243, 221, 216),
		Accent:   s.RGB(201, 66, 106),
	}
	skinSig.Set(peach)
	tt.Frame()
	tt.Frame()
	imgPeach := tt.Image()
	expectPixelNear("浅色皮肤左导航", imgPeach.RGBAAt(navPt.X, navPt.Y), peach.Sidebar)
	expectPixelNear("浅色皮肤右侧画布", imgPeach.RGBAAt(rightPt.X, rightPt.Y), peach.Shell)

	// 3. 撤下皮肤后平滑恢复默认浅色背景。
	skinSig.Set(nil)
	tt.Frame()
	tt.Frame()
	imgRestored := tt.Image()
	expectPixelNear("恢复默认浅色左导航", imgRestored.RGBAAt(navPt.X, navPt.Y), s.RGB(243, 244, 247))
	expectPixelNear("恢复默认浅色右侧画布", imgRestored.RGBAAt(rightPt.X, rightPt.Y), s.RGB(250, 251, 252))

	if len(tt.Untracked()) > 0 || len(tt.OwnedWrites()) > 0 || len(tt.StaticEffects()) > 0 {
		t.Fatalf("浅色皮肤切换存在响应式异常: untracked=%v owned=%v static=%v", tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}
