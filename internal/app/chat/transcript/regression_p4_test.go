// regression_p4_test.go 验证 P4 核心修复：选区引用浮条滚动零重建、思考计时器延迟动态启停与内联编辑 Esc 不劫持。
package transcript

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func TestSelectionQuotePopoverScrollsWithoutRebuild(t *testing.T) {
	a := newWiringTestApp()
	cp := a.Composer.Panes.Primary
	cp.SessionID = "sess-sel"
	cp.PaneRect = ui.Rect{X: 0, Y: 0, W: 640, H: 480}
	sv := &state.SessionView{Id: "sess-sel"}
	sv.SelQuote.HasAnchor = true
	sv.SelQuote.Dismissed = false
	sv.SelQuote.AnchorLocalX = 160
	sv.SelQuote.AnchorTopDocY = 260
	sv.SelQuote.AnchorSpanH = 24
	a.Views["sess-sel"] = sv

	p := theme.Compute(false, s.Hex("#3b82f6"), 0)
	palSig := ui.NewSignal(p)
	scrollY := ui.NewSignal(float32(0))
	var quotes []string
	host := &Host{AddQuote: func(rawText, from string) { quotes = append(quotes, from+":"+rawText) }}

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		selHost := ui.Box().Key("sel-host").Style(s.Width(s.Fill), s.Height(s.Fill)).Focusable().AutoFocus()
		newView(a, host).buildSelectionQuoteHostCore(
			sv, cp, selHost,
			func() ui.Rect { return ui.Rect{X: 0, Y: 0, W: 640, H: 480} },
			func() ui.Rect { return ui.Rect{X: 20, Y: 260, W: 300, H: 24} },
			func() string { return "划选内容" },
			func() string { return "assistant" },
			scrollY.Get, nil, theme.Reader(),
		)
	}, 640, 480)
	tt.Frame()
	tt.Frame()

	beforeRect, ok := tt.Find("引用到输入框")
	if !ok {
		t.Fatalf("初始选区浮条应渲染「引用到输入框」，画面=%q", tt.Texts())
	}
	// 向上滚动 60px：浮条应原地跟移而不销毁重建。
	scrollY.Set(60)
	tt.Frame()
	afterRect, ok := tt.Find("引用到输入框")
	if !ok {
		t.Fatalf("滚动后选区浮条仍应可见，画面=%q", tt.Texts())
	}
	if afterRect.Y >= beforeRect.Y-20 {
		t.Fatalf("滚动 60px 后浮条应随 scrollY 向上移动：before=%+v after=%+v", beforeRect, afterRect)
	}
	if err := tt.Click("引用到输入框"); err != nil {
		t.Fatalf("点击引用按钮失败: %v", err)
	}
	if len(quotes) != 1 || quotes[0] != "assistant:划选内容" {
		t.Fatalf("点击后应添加引用，got=%v", quotes)
	}
	palSig.Set(theme.Compute(true, s.Hex("#3b82f6"), 0))
	tt.Frame()
	assertCleanReactive(t, tt)
}

func TestThinkingBlockTimerStartsDynamicallyWhenThinkingBegins(t *testing.T) {
	a := newWiringTestApp()
	cp := a.Composer.Panes.Primary
	cp.SessionID = "sess-think"
	msg := &state.ChatMessage{Id: 7, Thinking: "初始思考", Done: false} // 挂载首帧 ThinkingStartedAt 为零
	sv := &state.SessionView{Id: "sess-think", Messages: []*state.ChatMessage{msg}, Cancel: func() {}}
	a.Views["sess-think"] = sv

	p := theme.Compute(false, s.Hex("#3b82f6"), 0)
	palSig := ui.NewSignal(p)
	liveSig := ui.NewSignal(true)

	var mountNow time.Time
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		if mountNow.IsZero() {
			mountNow = ui.Current().Now()
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12)).Children(func() {
			newView(a, nil).buildThinkingBlockLiveFor(sv, cp, msg, liveSig.Get)
		})
	}, 640, 240)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 挂载之后思考时间戳才落定并通知 DomainChat：计时器必须动态启动！
	msg.ThinkingStartedAt = mountNow
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Advance(2200 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("2s") {
		t.Fatalf("思考开始后推进 2.2s 计时器应动态启动并展示 2s，画面=%q", tt.Texts())
	}

	// 思考结束后停表并转为总结文案。
	msg.Done = true
	msg.ThinkingDurationMs = 3000
	liveSig.Set(false)
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Advance(1500 * time.Millisecond)
	tt.Frame()
	assertCleanReactive(t, tt)
}

func TestInlineEditEscapeCancelsWithoutGlobalShortcutHijack(t *testing.T) {
	a := newWiringTestApp()
	cp := a.Composer.Panes.Primary
	cp.SessionID = "sess-edit"
	msg := &state.ChatMessage{Id: 9, Mine: true, Text: "原消息", InlineEditing: true, InlineEditDraft: "草稿内容", InlineEditFocus: true}
	sv := &state.SessionView{Id: "sess-edit", Messages: []*state.ChatMessage{msg}}
	a.Views["sess-edit"] = sv

	canceled := false
	host := &Host{CancelInlineEdit: func(m *state.ChatMessage) { canceled = true; m.InlineEditing = false }}
	p := theme.Compute(false, s.Hex("#3b82f6"), 0)

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12)).Children(func() {
			newView(a, host).buildUserBubbleFor(sv, cp, msg, func() bool { return true }, func() bool { return false }, false, nil, nil, func() float32 { return 520 }, nil, nil)
		})
	}, 640, 260)
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !canceled || msg.InlineEditing {
		t.Fatalf("编辑框内按 Esc 应正常取消内联编辑：canceled=%v editing=%v", canceled, msg.InlineEditing)
	}
	assertCleanReactive(t, tt)
}
