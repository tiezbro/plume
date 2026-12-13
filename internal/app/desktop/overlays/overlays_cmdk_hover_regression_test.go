// overlays_cmdk_hover_regression_test.go 回归测试 Cmd+K 全局命令面板的鼠标悬停高亮跟随与键盘防抢焦。
package overlays

import (
	"image"
	"image/color"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func sampleCmdKStripe(img *image.RGBA, r ui.Rect) color.RGBA {
	y := min(img.Bounds().Max.Y-1, max(img.Bounds().Min.Y, int(r.Y)+3))
	x0 := max(img.Bounds().Min.X, int(r.X)+14)
	x1 := min(img.Bounds().Max.X-1, int(r.X+r.W)-14)
	counts := map[color.RGBA]int{}
	var best color.RGBA
	bestN := 0
	for x := x0; x <= x1; x++ {
		c := img.RGBAAt(x, y)
		counts[c]++
		if counts[c] > bestN {
			bestN = counts[c]
			best = c
		}
	}
	return best
}

func cmdKColorDiff(a, b color.RGBA) int {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
}

func TestCmdKHoverFollowAndKeyboardLock(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "on"
	win := a.MainWindow()
	win.CmdK.Open = true
	win.CmdK.Active = 0
	h := &Host{
		SessionActionsHost: SessionActionsHost{
			ProjectNameForSession: func(session.Summary) string { return "" },
		},
	}
	v := newView(a, h)
	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildCmdKOverlay(win)
	}, 760, 620)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	entries := CmdKEntries(a, h, locales.In("zh-Hans"), "")
	if len(entries) < 4 {
		t.Fatalf("Cmd+K 至少应有 4 条入口供测试，got=%d", len(entries))
	}

	rowRect := func(title string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(title)
		if !ok {
			t.Fatalf("找不到 Cmd+K 行 %q，texts=%q", title, tt.Texts())
		}
		return r
	}
	r0 := rowRect(entries[0].Title)
	r1 := rowRect(entries[1].Title)
	r2 := rowRect(entries[2].Title)

	img0 := tt.Image()
	bgActiveRef := sampleCmdKStripe(img0, r0)
	bgIdleRef := sampleCmdKStripe(img0, r1)
	if cmdKColorDiff(bgActiveRef, bgIdleRef) < 8 {
		t.Fatalf("初始第 0 行高亮色(%v)应明显区别于非高亮第 1 行(%v)", bgActiveRef, bgIdleRef)
	}

	// 1. 打开后光标直接落入列表区域并滑过第 1、2、0 行（无需移回顶部搜索栏）：active 与背景色实时跟手。
	for _, tc := range []struct {
		wantIdx int
		rect    ui.Rect
		other   ui.Rect
	}{
		{1, r1, r0},
		{2, r2, r1},
		{0, r0, r2},
	} {
		tt.MoveTo(tc.rect.Center())
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		if win.CmdK.Active != tc.wantIdx {
			t.Fatalf("鼠标移至 Cmd+K 第 %d 行后 CmdKActive 应为 %d，got=%d", tc.wantIdx, tc.wantIdx, win.CmdK.Active)
		}
		img := tt.Image()
		if got := sampleCmdKStripe(img, tc.rect); cmdKColorDiff(got, bgActiveRef) > 4 {
			t.Fatalf("Cmd+K 第 %d 行悬停后背景色应为 %v，got=%v", tc.wantIdx, bgActiveRef, got)
		}
		if got := sampleCmdKStripe(img, tc.other); cmdKColorDiff(got, bgIdleRef) > 4 {
			t.Fatalf("离开行后背景色应恢复 %v，got=%v", bgIdleRef, got)
		}
	}

	// 2. 停在第 1 行后按键盘 ↓ 切至第 2 行：静止鼠标、修饰键、滚屏 rehover 与 1px 微抖均不抢焦。
	pt1 := r1.Center()
	tt.MoveTo(pt1)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if win.CmdK.Active != 1 {
		t.Fatalf("移至第 1 行后 CmdKActive 应为 1，got=%d", win.CmdK.Active)
	}
	tt.Key(0, ui.KeyDown)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if win.CmdK.Active != 2 {
		t.Fatalf("按 ↓ 后 CmdKActive 应为 2，got=%d", win.CmdK.Active)
	}
	win.CmdK.Scroll.ScrollTo(0, 34)
	tt.Frame()
	win.CmdK.Scroll.ScrollTo(0, 0)
	tt.Frame()
	tt.HoldModifiers(ui.Cmd)
	tt.HoldModifiers(0)
	tt.MoveTo(ui.Point{X: pt1.X + 1, Y: pt1.Y})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if win.CmdK.Active != 2 {
		t.Fatalf("键盘锁定时静止/微抖鼠标不应抢焦，CmdKActive 应保持 2，got=%d", win.CmdK.Active)
	}
	imgLocked := tt.Image()
	if got := sampleCmdKStripe(imgLocked, r2); cmdKColorDiff(got, bgActiveRef) > 4 {
		t.Fatalf("键盘锁定时第 2 行应保持高亮背景 %v，got=%v", bgActiveRef, got)
	}
	if got := sampleCmdKStripe(imgLocked, r1); cmdKColorDiff(got, bgIdleRef) > 4 {
		t.Fatalf("键盘锁定时静止鼠标所在第 1 行不应双亮，应为 %v，got=%v", bgIdleRef, got)
	}

	// 3. 鼠标真实移动 >= 2px 后立刻解锁切回鼠标跟随（绝不因 NativeScroll 截断而永久死锁）。
	tt.MoveTo(ui.Point{X: pt1.X + 4, Y: pt1.Y})
	tt.Frame()
	if win.CmdK.Active != 1 {
		t.Fatalf("鼠标真实移动 >= 2px 后应立即切回第 1 行，got=%d", win.CmdK.Active)
	}
	tt.MoveTo(r0.Center())
	tt.Frame()
	if win.CmdK.Active != 0 {
		t.Fatalf("解锁后移至第 0 行应实时跟随，got=%d", win.CmdK.Active)
	}

	assertReactiveClean(t, tt)
}
