package shell

import (
	"image"
	"image/color"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func TestPointerPreferenceSwitchAndResetUpdateMountedApplication(t *testing.T) {
	h := newHarness(t)
	h.setPanelOpen(true)
	h.app.Signals.Notify()
	h.settle()
	rootRuns := h.viewRuns

	setAppearance := func() {
		h.app.Settings.SettingsOpen = true
		h.app.Settings.SettingsSection = state.SecAppearance
		h.app.Signals.Notify()
		h.settle()
	}
	findByRole := func(role ui.AccessRole, name string) (ui.Rect, bool) {
		var bounds ui.Rect
		found := false
		for _, item := range h.tester.AccessAll() {
			if item.Role == role && item.Name == name {
				bounds = item.Bounds
				found = true
			}
		}
		return bounds, found
	}
	assertCursorAt := func(on bool, desc string, bounds ui.Rect, want s.CursorShape) {
		t.Helper()
		h.tester.MoveTo(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
		h.tester.Frame()
		if got := h.tester.Cursor(); got != want {
			t.Errorf("enabled=%v %s cursor=%v want=%v", on, desc, got, want)
		}
	}
	clickVisible := func(label string, isSwitch bool) {
		role := ui.RoleButton
		if isSwitch {
			role = ui.RoleSwitch
		}
		bounds, found := findByRole(role, label)
		if !found {
			t.Fatalf("missing %s", label)
		}
		h.app.Settings.SettingsScroll.ScrollTo(0, h.app.Settings.SettingsScroll.Y()+bounds.Y-360)
		h.settle()
		if b2, ok := findByRole(role, label); ok {
			bounds = b2
		}
		h.tester.ClickAt(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
		h.settle()
	}
	assertMain := func(on bool) {
		h.app.Settings.SettingsOpen = false
		h.app.Signals.Notify()
		h.settle()
		wantControl := s.CursorDefault
		if on {
			wantControl = s.CursorPointer
		}
		for _, label := range []string{"新对话", "设置", "插件市场", "消息", "调整侧边栏宽度"} {
			bounds, ok := h.tester.Find(label)
			if !ok {
				t.Fatalf("missing %s", label)
			}
			want := wantControl
			switch label {
			case "消息":
				want = s.CursorText
			case "调整侧边栏宽度":
				want = s.CursorResizeColumn
			}
			assertCursorAt(on, label, bounds, want)
		}
		// 右侧面板标签页（RoleTab）应与全局指针光标开关同步。
		var tabFound bool
		for _, item := range h.tester.AccessAll() {
			if item.Role == ui.RoleTab && item.Bounds.W > 0 && item.Bounds.H > 0 {
				assertCursorAt(on, "panel-tab:"+item.Name, item.Bounds, wantControl)
				tabFound = true
				break
			}
		}
		if !tabFound {
			t.Fatal("missing visible panel RoleTab")
		}
	}
	assertSettingsControls := func(on bool) {
		setAppearance()
		wantControl := s.CursorDefault
		if on {
			wantControl = s.CursorPointer
		}
		if navBounds, ok := findByRole(ui.RoleButton, locales.In("zh-Hans").SettingsNavGeneral()); ok {
			assertCursorAt(on, "settings-nav-general", navBounds, wantControl)
		}
		if swBounds, ok := findByRole(ui.RoleSwitch, "使用指针光标"); ok {
			h.app.Settings.SettingsScroll.ScrollTo(0, h.app.Settings.SettingsScroll.Y()+swBounds.Y-360)
			h.settle()
			if b2, ok2 := findByRole(ui.RoleSwitch, "使用指针光标"); ok2 {
				assertCursorAt(on, "settings-pointer-switch", b2, wantControl)
			}
		}
	}

	assertMain(false)
	assertSettingsControls(false)
	clickVisible("使用指针光标", true)
	if !h.app.Prefs.UsePointerCursorEnabled() {
		t.Fatal("switch did not enable pointer")
	}
	assertSettingsControls(true)
	assertMain(true)
	setAppearance()
	clickVisible(locales.SettingsResetAppearanceButton(), false)
	if h.app.Prefs.UsePointerCursorEnabled() {
		t.Fatal("reset did not restore arrow")
	}
	assertMain(false)
	if h.viewRuns != rootRuns {
		t.Fatalf("pointer preference rebuilt root: %d -> %d", rootRuns, h.viewRuns)
	}
}

func TestPointerPreferenceMarkdownControlsAndLinks(t *testing.T) {
	enabled := ui.NewSignal(false)
	img := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 48; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 80, G: 120, B: 200, A: 255})
		}
	}
	bmp := ui.NewBitmap(img)
	src := "[Plume Link](https://example.com)\n\n- [ ] 待办勾选\n\n![预览示例图](local.png)\n\n```go\nprintln(1)\n```\n"

	opts := &markdown.Options{
		OnLink:       func(string) {},
		OnTask:       func(int, bool) {},
		OnImageClick: func(string, string) {},
		LoadImage:    func(string) (ui.ImageSource, error) { return bmp, nil },
	}
	tt := ui.NewTester(func() {
		theme.BindPointerCursor(enabled)
		markdown.View(src, opts)
	}, 480, 420)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	imageReady := func() bool {
		if opts.ImageRevision() == 0 {
			return false
		}
		rect, ok := tt.Find("预览示例图")
		// ImageLoading 骨架屏固定为 240x180（4:3），真实 48x32（3:2）可点击图片就绪后尺寸必定脱离骨架屏。
		return ok && rect.W > 0 && rect.H > 0 && (rect.W != 240 || rect.H != 180)
	}
	if !imageReady() {
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for !imageReady() {
			select {
			case <-deadline.C:
				rect, ok := tt.Find("预览示例图")
				t.Fatalf("markdown image did not reach ImageReady before timeout: rev=%d found=%v rect=%+v", opts.ImageRevision(), ok, rect)
			case <-ticker.C:
				tt.Frame()
			}
		}
	}

	for _, on := range []bool{false, true, false} {
		enabled.Set(on)
		tt.Frame()
		wantControl := s.CursorDefault
		if on {
			wantControl = s.CursorPointer
		}
		// 1. Markdown 任务复选框跟随全局开关。
		var cbFound bool
		for _, item := range tt.AccessAll() {
			if item.Role == ui.RoleCheckBox && item.Bounds.W > 0 && item.Bounds.H > 0 {
				tt.MoveTo(ui.Point{X: item.Bounds.X + item.Bounds.W/2, Y: item.Bounds.Y + item.Bounds.H/2})
				tt.Frame()
				if got := tt.Cursor(); got != wantControl {
					t.Errorf("enabled=%v markdown checkbox cursor=%v want=%v", on, got, wantControl)
				}
				cbFound = true
				break
			}
		}
		if !cbFound {
			t.Fatal("missing markdown task checkbox")
		}
		// 2. Markdown 可点击图片跟随全局开关。
		imgRect, ok := tt.Find("预览示例图")
		if !ok {
			t.Fatal("missing markdown image")
		}
		tt.MoveTo(ui.Point{X: imgRect.X + imgRect.W/2, Y: imgRect.Y + imgRect.H/2})
		tt.Frame()
		if got := tt.Cursor(); got != wantControl {
			t.Errorf("enabled=%v markdown image cursor=%v want=%v", on, got, wantControl)
		}
		// 3. Markdown 超链接始终保持手型指针（RichText 段落宽度占满容器，命中左侧链接文本区域）。
		linkRect, ok := tt.Find("Plume Link")
		if !ok {
			t.Fatal("missing markdown link")
		}
		tt.MoveTo(ui.Point{X: linkRect.X + 16, Y: linkRect.Y + linkRect.H/2})
		tt.Frame()
		if got := tt.Cursor(); got != s.CursorPointer {
			t.Errorf("enabled=%v markdown link cursor=%v want=CursorPointer", on, got)
		}
	}
	if len(tt.Untracked()) > 0 {
		t.Errorf("untracked: %v", tt.Untracked())
	}
	if len(tt.StaticEffects()) > 0 {
		t.Errorf("static effects: %v", tt.StaticEffects())
	}
}
