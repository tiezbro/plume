package transcript

import (
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/ui/tokens/theme"
)

func TestUserBubbleReusesChipsUntilLocaleChanges(t *testing.T) {
	app := newWiringTestApp()
	pane := app.Composer.Panes.Primary
	pane.SessionID = "bubble"
	message := &state.ChatMessage{
		Id: 1, Mine: true, Text: "【图片 1】与【Image 1】",
		Images: []llm.Content{{Type: "image", Name: "shot.png"}},
	}
	session := &state.SessionView{Id: pane.SessionID, Messages: []*state.ChatMessage{message}}
	app.Views[session.Id] = session
	chips := map[ui.Element]map[int]string{}
	tester := ui.NewTester(func() {
		newView(app, &Host{}).buildUserBubbleFor(session, pane, message,
			func() bool { return true }, func() bool { return false }, false, nil, nil,
			func() float32 { return 520 }, chips, nil)
	}, 640, 320)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if len(chips) != 1 || !tester.HasExactText("图片 1") {
		t.Fatalf("首次挂载未匹配中文芯片：%q", tester.Texts())
	}
	for paragraph := range chips {
		app.Signals.Notify(kit.DomainChat)
		tester.Frame()
		if _, reused := chips[paragraph]; !reused {
			t.Fatal("无关聊天更新重建了气泡段落")
		}
	}
	tester.SetLocale("en")
	tester.Frame()
	if len(chips) != 1 || !tester.HasExactText("Image 1") {
		t.Fatalf("切换语言后未更新自动编号芯片：%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}

func TestUserBubbleHoverHitExcludesLeftBlankArea(t *testing.T) {
	app := newWiringTestApp()
	app.Prefs.ReduceMotion = "on"
	cp := app.Composer.Panes.Primary
	cp.SessionID = "bubble-hover"
	msg := &state.ChatMessage{
		Id: 7, Seq: 1, Mine: true, Text: "短消息", Done: true,
		CreatedAt: time.Date(2026, 12, 18, 10, 6, 0, 0, time.Local),
	}
	sv := &state.SessionView{Id: cp.SessionID, Messages: []*state.ChatMessage{msg}}
	app.Views[sv.Id] = sv
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
			newView(app, &Host{}).buildUserBubbleFor(sv, cp, msg,
				func() bool { return true }, func() bool { return false }, true, nil, nil,
				func() float32 { return 560 }, nil, nil)
		})
	}, 640, 180)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()

	bubbleRect, ok := tt.Find("短消息")
	if !ok {
		t.Fatalf("未找到用户气泡文本，texts=%q", tt.Texts())
	}
	var copyRect ui.Rect
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && strings.Contains(acc.Name, "复制") {
			copyRect = acc.Bounds
			break
		}
	}
	if copyRect.W <= 0 || copyRect.H <= 0 {
		t.Fatalf("未找到复制按钮边界，texts=%q", tt.Texts())
	}
	countInk := func(r ui.Rect) int {
		img := tt.Image()
		b := img.Bounds()
		x0, y0 := max(b.Min.X, int(math.Floor(float64(r.X)))), max(b.Min.Y, int(math.Floor(float64(r.Y))))
		x1, y1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W)))), min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H))))
		n := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				off := img.PixOffset(x, y)
				if (int(img.Pix[off])+int(img.Pix[off+1])+int(img.Pix[off+2]))/3 < 235 {
					n++
				}
			}
		}
		return n
	}

	// 悬停在气泡左侧空白区，操作条必须保持不可见。
	tt.MoveTo(ui.Point{X: 12, Y: bubbleRect.Y + bubbleRect.H/2})
	tt.Frame()
	if ink := countInk(copyRect); ink != 0 {
		t.Fatalf("悬停在气泡左侧空白区不应显示操作条：ink=%d copyRect=%+v bubbleRect=%+v", ink, copyRect, bubbleRect)
	}

	// 悬停到气泡本体，操作条应显现。
	tt.MoveTo(ui.Point{X: bubbleRect.X + bubbleRect.W/2, Y: bubbleRect.Y + bubbleRect.H/2})
	tt.Frame()
	if ink := countInk(copyRect); ink == 0 {
		t.Fatalf("悬停在气泡本体时操作条应可见：copyRect=%+v", copyRect)
	}

	// 向下移到复制按钮，操作条仍保持可见。
	tt.MoveTo(ui.Point{X: copyRect.X + copyRect.W/2, Y: copyRect.Y + copyRect.H/2})
	tt.Frame()
	if ink := countInk(copyRect); ink == 0 {
		t.Fatalf("从气泡移至复制按钮时操作条应保持可见：copyRect=%+v", copyRect)
	}
	assertCleanReactive(t, tt)
}
