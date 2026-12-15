package dialog_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func encodeEditorIconTestPNG(t *testing.T, size int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

func countRectColorPixels(img *image.RGBA, box ui.Rect, match func(color.RGBA) bool) int {
	n := 0
	x0 := max(img.Bounds().Min.X, int(box.X))
	y0 := max(img.Bounds().Min.Y, int(box.Y))
	x1 := min(img.Bounds().Max.X, int(box.X+box.W))
	y1 := min(img.Bounds().Max.Y, int(box.Y+box.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if match(img.RGBAAt(x, y)) {
				n++
			}
		}
	}
	return n
}

func TestSettingsPreferredEditorShowsIconAndSwitches(t *testing.T) {

	vsPNG := encodeEditorIconTestPNG(t, 32, color.NRGBA{R: 0x00, G: 0x88, B: 0xff, A: 0xff})
	xcPNG := encodeEditorIconTestPNG(t, 32, color.NRGBA{R: 0x18, G: 0xc8, B: 0x48, A: 0xff})
	testEditors := []kit.DetectedEditor{
		{ID: "vscode", Name: "VS Code", AppName: "Visual Studio Code", AppPath: "/Applications/Visual Studio Code.app"},
		{ID: "xcode", Name: "Xcode", AppName: "Xcode", AppPath: "/Applications/Xcode.app"},
	}
	kit.HydrateEditorIcons(testEditors, func(path string, _ int) ([]byte, error) {
		if path == "/Applications/Visual Studio Code.app" {
			return vsPNG, nil
		}
		return xcPNG, nil
	})
	h := newSettingsHarness(t)
	h.app.Prefs.PreferredEditor = "vscode"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.settle()
	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 320)
	h.settle()
	if _, ready := kit.CachedInstalledEditors(); ready || !h.tester.HasExactText("VS Code") {
		t.Fatalf("预热前设置页只应显示已知名称，不应触发探测：ready=%t", ready)
	}
	t.Cleanup(kit.SetEditorsCacheForTest(nil))
	h.app.Signals.Notify(kit.DomainEditors)
	h.tester.Frame()
	if !h.tester.HasExactText(locales.In("zh-Hans").SettingsPreferredEditorNotInstalled("VS Code")) {
		t.Fatal("完成探测后应显示未安装状态")
	}
	t.Cleanup(kit.SetEditorsCacheForTest(testEditors))
	h.app.Signals.Notify(kit.DomainEditors)
	h.tester.Frame()

	var box ui.Rect
	foundSelect := false
	for _, info := range h.tester.AccessAll() {
		if info.Name == "默认外部编辑器" && info.HasPopup != ui.PopupNone {
			box = info.Bounds
			foundSelect = true
			break
		}
	}
	if !foundSelect {
		t.Fatalf("设置通用页未找到「默认外部编辑器」下拉框按钮，texts=%v", h.tester.Texts())
	}
	// 仅采样触发框左侧图标槽（前 36px），避免误命中右侧文字或焦点描边。
	iconSlot := ui.Rect{X: box.X, Y: box.Y, W: min(float32(36), box.W), H: box.H}
	isBlue := func(px color.RGBA) bool { return px.B > 200 && px.R < 60 && px.G > 80 }
	isGreen := func(px color.RGBA) bool { return px.G > 160 && px.R < 70 && px.B < 110 }

	if got := countRectColorPixels(h.tester.Image(), iconSlot, isBlue); got < 50 {
		t.Fatalf("选中 VS Code 时触发框左侧未绘制蓝色图标像素：got=%d box=%+v", got, box)
	}

	h.tester.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	menuItems := h.tester.Menu()
	for _, want := range []string{"自动（优先 Zed）", "VS Code", "Xcode"} {
		if !slices.Contains(menuItems, want) {
			t.Fatalf("下拉菜单缺少项 %q，实际=%v", want, menuItems)
		}
	}
	if err := h.tester.ChooseMenuItem("Xcode"); err != nil {
		t.Fatalf("选择 Xcode 菜单项失败：%v", err)
	}
	h.settle()

	if h.app.Prefs.PreferredEditor != "xcode" {
		t.Fatalf("PreferredEditor = %q, want %q", h.app.Prefs.PreferredEditor, "xcode")
	}
	if got := countRectColorPixels(h.tester.Image(), iconSlot, isGreen); got < 50 {
		t.Fatalf("切换到 Xcode 后触发框左侧未绘制绿色图标像素：got=%d box=%+v", got, box)
	}

	h.tester.ClickAt(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	if err := h.tester.ChooseMenuItem("自动（优先 Zed）"); err != nil {
		t.Fatalf("切换回自动模式失败：%v", err)
	}
	h.settle()
	if h.app.Prefs.PreferredEditor != "" {
		t.Fatalf("切回自动后 PreferredEditor = %q, want empty", h.app.Prefs.PreferredEditor)
	}
	if got := countRectColorPixels(h.tester.Image(), iconSlot, isGreen); got != 0 {
		t.Fatalf("切回自动后触发框左侧不应残留绿色编辑器图标：got=%d", got)
	}
	assertCleanDialogTestSignals(t, h.tester)
}
