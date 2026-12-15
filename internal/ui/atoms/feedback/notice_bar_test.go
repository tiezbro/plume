// notice_bar_test.go 验证 feedback.NoticeBar 的语义级别渲染、明确中文/英文热切动作按钮、点击回调与双主题零重建。
package feedback

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func TestNoticeBarLocaleSwitchActionClickAndThemeSync(t *testing.T) {
	palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5))
	msgSig := ui.NewSignal("本轮执行已停止，可按需继续")
	actSig := ui.NewSignal("继续")
	clicked := 0
	rootBuilds := 0

	tt := ui.NewTester(func() {
		rootBuilds++
		theme.Bind(palSig)
		ui.Column().Style(s.Width(420), s.Padding(12)).Children(func() {
			NoticeBar(NoticeBarSpec{
				Key:         "resume-notice",
				Tone:        NoticeWarning,
				Text:        msgSig.Get,
				ActionLabel: actSig.Get,
				OnAction:    func() { clicked++ },
				Compact:     true,
			})
		})
	}, 440, 120)
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("本轮执行已停止，可按需继续") || !tt.HasText("继续") {
		t.Fatalf("初始中文提示条文案或按钮未命中, texts=%v", tt.Texts())
	}
	if err := tt.Click("继续"); err != nil || clicked != 1 {
		t.Fatalf("点击继续按钮失败: err=%v clicked=%d", err, clicked)
	}

	lightPx := tt.Image().RGBAAt(20, 20)
	msgSig.Set("Turn stopped, continue when ready")
	actSig.Set("Continue")
	palSig.Set(theme.Compute(true, theme.AccentBlue, 0.5))
	tt.Frame()

	if rootBuilds != 1 {
		t.Fatalf("切语言与主题不应触发根重建, rootBuilds=%d", rootBuilds)
	}
	if !tt.HasText("Turn stopped, continue when ready") || !tt.HasText("Continue") {
		t.Fatalf("切换英文后提示条未原地更新, texts=%v", tt.Texts())
	}
	if err := tt.Click("Continue"); err != nil || clicked != 2 {
		t.Fatalf("英文态点击按钮失败: err=%v clicked=%d", err, clicked)
	}
	darkPx := tt.Image().RGBAAt(20, 20)
	if lightPx == darkPx {
		t.Fatalf("切深色主题后 NoticeBar 像素未变化: light=%v dark=%v", lightPx, darkPx)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects: %v", got)
	}
}

func TestNoticeBarInlineHugsShortTextAndClampsLongText(t *testing.T) {
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	var shortEl, longEl, narrowEl ui.Element

	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Column().Style(s.Width(640), s.Padding(12), s.Gap(12)).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.MaxWidth(620)).Children(func() {
					shortEl = NoticeBar(NoticeBarSpec{
						Key:         "inline-short",
						Tone:        NoticeNeutral,
						Text:        func() string { return "已暂停" },
						ActionLabel: func() string { return "继续" },
						OnAction:    func() {},
						Compact:     true,
						Inline:      true,
					})
				})
				ui.Box().Style(s.Width(s.Fill), s.MaxWidth(620)).Children(func() {
					longEl = NoticeBar(NoticeBarSpec{
						Key:  "inline-long",
						Tone: NoticeWarning,
						Text: func() string {
							return "智能体在重复操作中停滞，已主动停止；你可以先查看上方工具输出再决定继续或重新生成"
						},
						ActionLabel: func() string { return "继续" },
						OnAction:    func() {},
						Compact:     true,
						Inline:      true,
					})
				})
				ui.Box().Style(s.Width(280)).Children(func() {
					narrowEl = NoticeBar(NoticeBarSpec{
						Key:         "inline-narrow",
						Tone:        NoticeWarning,
						Text:        func() string { return "智能体在重复操作中停滞，已主动停止，请检查后再继续" },
						ActionLabel: func() string { return "继续" },
						OnAction:    func() {},
						Compact:     true,
						Inline:      true,
					})
				})
			})
		})
	}, 680, 260)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	shortBox := shortEl.Bounds()
	if shortBox.W <= 0 || shortBox.W >= 320 {
		t.Fatalf("Inline 短文案提示条应贴合内容而非撑满 620px，got W=%.1f", shortBox.W)
	}
	longBox := longEl.Bounds()
	if longBox.W <= shortBox.W || longBox.W > 620.5 {
		t.Fatalf("Inline 长文案提示条应随内容展开并受 620px 封顶约束，got short=%.1f long=%.1f", shortBox.W, longBox.W)
	}
	narrowBox := narrowEl.Bounds()
	if narrowBox.W <= 0 || narrowBox.W > 280.5 {
		t.Fatalf("Inline 窄容器提示条不应溢出 280px 父宽，got W=%.1f", narrowBox.W)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects: %v", got)
	}
}
