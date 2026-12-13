// backdrop_wiring_regression_test.go 验证 L4-02/L3-11：背景层严格前置到底层不遮盖前景文字、双分屏按窗格独立判定作用域。
package shell

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
)

// TestBackdropLayerPrecedesForegroundAndSplitsPerPane 验证外圈与对话背景层均位于前景下方（不遮盖前景元素），
// 且双分屏下左右两屏各自根据本屏消息是否为空独立判定 new_chat 与 in_chat。
func TestBackdropLayerPrecedesForegroundAndSplitsPerPane(t *testing.T) {
	h := newHarness(t)

	// 1. 像素级真渲染验证：将 new_chat 背景层涂成纯红，若背景层错挂在前景之后会盖住欢迎页深色/白色控件；
	// 正确前置到底层后，输入框卡片（白色/卡片底色）中心像素保持卡片色而非被纯红盖掉。
	var scopes []string
	h.app.buildBackdropLayer = func(scope string) {
		scopes = append(scopes, scope)
		if scope == "new_chat" {
			ui.Box().Key("spy-backdrop-"+scope).Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.Background(s.RGB(230, 30, 30))).IgnoreInput(true)
		}
	}
	h.replaceTester(func() *ui.Tester {
		return ui.NewTester(func() {
			h.viewRuns++
			h.ctx = ui.Current()
			h.app.view()
		}, 1200, 760)
	})
	h.settle()

	if len(scopes) < 2 || scopes[0] != "outer" || scopes[1] != "new_chat" {
		t.Fatalf("期望先挂 outer 再挂 new_chat，实际调用顺序=%v", scopes)
	}
	inputRect, ok := h.tester.Find("消息")
	if !ok || inputRect.W <= 0 || inputRect.H <= 0 {
		t.Fatalf("未找到输入框文本域，texts=%q", h.tester.Texts())
	}
	img := h.tester.Image()
	cx := int(inputRect.X + inputRect.W/2)
	cy := int(inputRect.Y + inputRect.H/2)
	gotCol := color.RGBAModel.Convert(img.At(cx, cy)).(color.RGBA)
	if gotCol.R > 200 && gotCol.G < 80 && gotCol.B < 80 {
		t.Fatalf("背景层遮盖在前景输入框之上！输入框中心像素竟被涂红：%v (rect=%+v)", gotCol, inputRect)
	}

	// 2. 双分屏按单窗格独立判定作用域：左屏空会话 -> new_chat，右屏有消息 -> in_chat。
	scopes = nil
	h.app.buildBackdropLayer = func(scope string) {
		scopes = append(scopes, scope)
	}
	h.app.CurrentID = "empty-sess"
	h.app.Views["empty-sess"] = &state.SessionView{Id: "empty-sess"}
	h.app.Views["busy-sess"] = &state.SessionView{
		Id:       "busy-sess",
		Messages: []*state.ChatMessage{{Id: 1, Mine: true, Text: "hello", Done: true}},
	}
	if !h.app.stage.OpenSplit("busy-sess") {
		t.Fatal("未能打开内建双分屏")
	}
	h.app.stage.FocusPane(pane.PrimaryID)
	h.notifyAll()
	h.settle()

	foundNew, foundIn := false, false
	for _, sc := range scopes {
		if sc == "new_chat" {
			foundNew = true
		}
		if sc == "in_chat" {
			foundIn = true
		}
	}
	if !foundNew || !foundIn {
		t.Fatalf("双分屏下左右两屏应独立判定 new_chat 与 in_chat，实际 scopes=%v", scopes)
	}
}
