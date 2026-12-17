package shell

import (
	"encoding/json"
	"plume/internal/app/shell/appearancehost"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
)

func TestFontSmoothingPreferenceDefaultAndJSON(t *testing.T) {
	def := state.DefaultPreferences()
	if def.FontSmoothing != nil || !def.FontSmoothingEnabled() {
		t.Fatalf("默认偏好应启用字体平滑：FontSmoothing=%v enabled=%v", def.FontSmoothing, def.FontSmoothingEnabled())
	}

	raw, err := json.Marshal(state.Preferences{FontSmoothing: state.BoolPtr(false)})
	if err != nil {
		t.Fatalf("序列化偏好失败：%v", err)
	}
	var decoded state.Preferences
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("反序列化偏好失败：%v", err)
	}
	if decoded.FontSmoothing == nil || decoded.FontSmoothingEnabled() {
		t.Fatalf("fontSmoothing=false 反序列化后应保持关闭：got=%+v", decoded.FontSmoothing)
	}
}

func TestSetFontSmoothingPreferenceIdempotent(t *testing.T) {
	h := newHarness(t)
	var calls []bool
	h.app.Host.SetFontSmoothing = func(on bool) {
		calls = append(calls, on)
	}
	h.app.PendingToasts = nil

	// 初始默认为开启，再次传入 true 应为幂等空操作，不重复回调或弹 Toast。
	appearancehost.SetFontSmoothingPreference(&h.app.App, true, "重启后生效")
	if len(calls) != 0 || len(h.app.PendingToasts) != 0 {
		t.Fatalf("重复设置相同值不应触发回调或 Toast：calls=%v toasts=%v", calls, h.app.PendingToasts)
	}

	appearancehost.SetFontSmoothingPreference(&h.app.App, false, "重启后生效")
	if !slices.Equal(calls, []bool{false}) {
		t.Fatalf("setFontSmoothing 回调 = %v, want [false]", calls)
	}
	if len(h.app.PendingToasts) != 1 || h.app.PendingToasts[0].Title != "重启后生效" {
		t.Fatalf("切换后应入队重启生效提示 Toast，实际 %+v", h.app.PendingToasts)
	}
}

func TestSettingsAppearanceFontSmoothingSwitch(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("字体平滑开关仅在 macOS 上展示")
	}

	h := newHarness(t)
	var calls []bool
	h.app.Host.SetFontSmoothing = func(on bool) {
		calls = append(calls, on)
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Signals.Notify()
	h.settle()

	findSwitch := func() ui.Rect {
		for _, info := range h.tester.AccessAll() {
			if info.Role == ui.RoleSwitch && info.Name == "字体平滑" {
				return info.Bounds
			}
		}
		t.Fatalf("在外观设置中找不到 RoleSwitch「字体平滑」")
		return ui.Rect{}
	}

	waitPref := func(wantNil, wantEnabled bool) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(5 * time.Second)
		for {
			saved, err := state.LoadPreferences(h.app.DataDir)
			if err == nil && (saved.FontSmoothing == nil) == wantNil && saved.FontSmoothingEnabled() == wantEnabled {
				return
			}
			select {
			case <-deadline:
				t.Fatalf("preferences.json 未持久化预期状态：wantNil=%v wantEnabled=%v got=%+v err=%v", wantNil, wantEnabled, saved.FontSmoothing, err)
			case <-ticker.C:
			}
		}
	}

	swRect := findSwitch()
	if swRect.Y > 620 {
		h.app.Settings.SettingsScroll.ScrollTo(0, swRect.Y-360)
		h.settle()
		swRect = findSwitch()
	}
	h.tester.ClickAt(ui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + swRect.H/2})
	h.settle()
	if h.app.Prefs.FontSmoothingEnabled() {
		t.Fatal("点击开关后应关闭字体平滑")
	}
	if !slices.Equal(calls, []bool{false}) {
		t.Fatalf("setFontSmoothing 回调 = %v, want [false]", calls)
	}
	if !h.tester.HasText("重启 Plume 后生效") {
		t.Fatal("切换字体平滑后应提示重启 Plume 后生效")
	}
	waitPref(false, false)

	swRect = findSwitch()
	h.tester.ClickAt(ui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + swRect.H/2})
	h.settle()
	if !h.app.Prefs.FontSmoothingEnabled() {
		t.Fatal("再次点击开关后应重新开启字体平滑")
	}
	if !slices.Equal(calls, []bool{false, true}) {
		t.Fatalf("setFontSmoothing 回调 = %v, want [false true]", calls)
	}
	waitPref(false, true)

	// 先开启再点恢复默认，验证恢复外观默认对齐 Electron 将字体平滑恢复为关闭并同步宿主回调。
	appearancehost.SetFontSmoothingPreference(&h.app.App, true, "")
	h.settle()
	// 向下滚动外观设置页确保「恢复默认」按钮位于可视区域内。
	h.tester.Scroll(ui.Point{X: 700, Y: 400}, 0, 600)
	h.settle()
	if err := h.tester.Click("恢复默认"); err != nil {
		t.Fatalf("点击恢复默认按钮失败：%v", err)
	}
	h.settle()
	if h.app.Prefs.FontSmoothing == nil || h.app.Prefs.FontSmoothingEnabled() {
		t.Fatalf("恢复默认后应将 FontSmoothing 重置为关闭（false），实际 %+v", h.app.Prefs.FontSmoothing)
	}
	if !slices.Equal(calls, []bool{false, true, false}) {
		t.Fatalf("恢复默认后 setFontSmoothing 回调 = %v, want [false true false]", calls)
	}
	waitPref(false, false)
}
