// tool_media_lightbox_test.go 回归验证仅有内联 Data（Path 为空）的工具结果图片可响应点击并向灯箱传递完整 Data。
package cards

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/llm"
	"plume/internal/ui/tokens/theme"
)

func TestToolMediaInlineDataOnlyImageOpensLightbox(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 160, B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())

	a := &state.App{}
	cp := pane.NewChatPane("popout:s1", pane.ModePopout)
	cp.SessionID = "s1"
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	msgImages := []llm.Content{
		{Type: "image", Name: "纯内联图", MediaType: "image/png", Data: b64},
	}

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildToolMediaStrip(a, nil, cp, "s1", "grp-1", nil, msgImages)
			})
		})
	}, 480, 220)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if err := tester.Click("纯内联图"); err != nil {
		t.Fatalf("点击纯 Data 工具结果图缩略图失败：%v", err)
	}
	lb := a.WindowForPaneID("popout:s1").Lightbox.Active
	if lb == nil {
		t.Fatal("仅有 Data 的工具结果图片点击后必须打开灯箱")
	}
	if a.MainWindow().Lightbox.Active != nil {
		t.Fatal("独立会话窗打开图片灯箱不应污染主窗口灯箱状态")
	}
	if lb.PaneID != "popout:s1" {
		t.Fatalf("灯箱窗格归属错误：got=%q want=%q", lb.PaneID, "popout:s1")
	}
	if len(lb.Images) != 1 || lb.Images[0].Path != "" || lb.Images[0].Data != b64 {
		t.Fatalf("灯箱项未完整透传内联 Data：got=%+v", lb.Images)
	}
	assertCleanReactive(t, tester)
}
