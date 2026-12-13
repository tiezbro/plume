// chat_alignment_nested_scroll_test.go 验证嵌套滚动锁状态机及工具卡片内嵌滚动二次激活防误截获机制。
package shell

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state/kit"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

func TestNestedScrollLockStateMachine(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time {
		return t0.Add(time.Duration(ms) * time.Millisecond)
	}
	ev := func(dy float32, precise, momentum bool) ui.ScrollEvent {
		return ui.ScrollEvent{
			DY:       dy,
			Precise:  precise,
			Momentum: momentum,
		}
	}

	// 1. 触控板一路滑到底：同波余量和惯性尾巴都拦截；惯性之后重新落指（Momentum=false）立即放行外层。
	var lock kit.NestedScrollLock
	if lock.HandleScroll(ev(60, true, false), at(0), 150, 200) {
		t.Fatal("内层尚未到底时不应拦截")
	}
	if !lock.HandleScroll(ev(40, true, false), at(16), 200, 200) {
		t.Fatal("同一波主动滑到底后的紧邻帧应锁在内层")
	}
	if !lock.HandleScroll(ev(25, true, true), at(32), 200, 200) {
		t.Fatal("滑到底后的惯性尾巴应锁在内层")
	}
	if !lock.HandleScroll(ev(12, true, true), at(48), 200, 200) {
		t.Fatal("后续惯性帧仍应锁在内层")
	}
	if lock.HandleScroll(ev(30, true, false), at(64), 200, 200) {
		t.Fatal("惯性阶段后再次主动滑动（Momentum=false）应立即放行给外层")
	}

	// 2. 无惯性慢慢推到底：停顿满阈值后再次主动滚才放行外层。
	lock = kit.NestedScrollLock{}
	if lock.HandleScroll(ev(50, true, false), at(0), 160, 200) {
		t.Fatal("内层还能滚时应放行给内层")
	}
	if !lock.HandleScroll(ev(20, true, false), at(20), 200, 200) {
		t.Fatal("刚推到底的连续帧应锁在内层")
	}
	if !lock.HandleScroll(ev(20, true, false), at(100), 200, 200) {
		t.Fatal("未达到停顿阈值时仍应锁在内层")
	}
	if lock.HandleScroll(ev(20, true, false), at(350), 200, 200) {
		t.Fatal("停顿超过阈值后再次主动滚应放行给外层")
	}

	// 3. 原本已在底/顶（未锁）直接主动滚或外层惯性路过：不拦截、不卡第一下。
	lock = kit.NestedScrollLock{}
	if lock.HandleScroll(ev(40, true, false), at(0), 200, 200) {
		t.Fatal("原本已在底部时首次主动向下滚应直接放行外层")
	}
	if lock.HandleScroll(ev(40, true, true), at(16), 200, 200) {
		t.Fatal("外层惯性路过本来就在底部的内层框时不应突然截断")
	}
	if lock.HandleScroll(ev(-40, true, false), at(32), 0, 200) {
		t.Fatal("原本已在顶部时首次主动向上滚应直接放行外层")
	}

	// 4. 撞底后立刻反方向往上滚：放行给内层并切换锁方向。
	lock = kit.NestedScrollLock{}
	_ = lock.HandleScroll(ev(60, true, false), at(0), 160, 200)
	if !lock.HandleScroll(ev(20, true, false), at(16), 200, 200) {
		t.Fatal("撞底同波向下帧应被拦截")
	}
	if lock.HandleScroll(ev(-30, true, false), at(32), 200, 200) {
		t.Fatal("反方向向上滚应立即放行给内层")
	}

	// 5. 鼠标滚轮平滑 glide 期间（150ms 内）连滚撞底：第二格提前识别已到底并拦截，停顿后放行。
	lock = kit.NestedScrollLock{}
	if lock.HandleScroll(ev(40, false, false), at(0), 180, 200) {
		t.Fatal("第一格滚轮把内层送向底部时应放行")
	}
	if !lock.HandleScroll(ev(40, false, false), at(40), 192, 200) {
		t.Fatal("第一格 glide 尚未播完但目标已到底时，紧跟的第二格不应提前穿透外层")
	}
	if lock.HandleScroll(ev(40, false, false), at(300), 200, 200) {
		t.Fatal("滚轮停顿超过阈值后再次滚动应放行外层")
	}

	// 6. 无竖向滚动条或 Shift 横向滚轮：始终不拦截。
	lock = kit.NestedScrollLock{}
	if lock.HandleScroll(ev(40, true, false), at(0), 0, 0) {
		t.Fatal("无竖向滚动空间时不应拦截")
	}
	shiftEv := ev(40, false, false)
	shiftEv.Mods = ui.Shift
	if lock.HandleScroll(shiftEv, at(0), 200, 200) {
		t.Fatal("Shift 横向滚轮不应纳入竖向边界锁")
	}

	// 7. editor 冒泡路径：子编辑器刚把位置推到底后，紧邻的冒泡帧与惯性帧应被拦截，再次主动滚放行。
	lock = kit.NestedScrollLock{}
	lock.ObservePosition(t0, 0)
	lock.ObservePosition(t0.Add(16*time.Millisecond), 180)
	if !lock.HandleBubbledScroll(ev(30, true, false), at(32), 200) {
		t.Fatal("editor 刚滚到底的紧邻冒泡帧应被拦截")
	}
	if !lock.HandleBubbledScroll(ev(20, true, true), at(48), 200) {
		t.Fatal("editor 撞底后的惯性冒泡帧应被拦截")
	}
	if lock.HandleBubbledScroll(ev(30, true, false), at(64), 200) {
		t.Fatal("editor 惯性后再次主动滚应放行给外层")
	}
}

func TestToolNestedScrollWaitsForSecondActiveScroll(t *testing.T) {
	var outLines []string
	for i := 1; i <= 40; i++ {
		outLines = append(outLines, fmt.Sprintf("nested-scroll-output-line-%02d: verifying boundary lock", i))
	}
	longOut := strings.Join(outLines, "\n")

	var edLines []string
	for i := 1; i <= 40; i++ {
		edLines = append(edLines, fmt.Sprintf("func nestedLine%02d() { println(%d) }", i, i))
	}
	edState := &editor.State{
		Buffer:          editor.NewBuffer(strings.Join(edLines, "\n")),
		ReadOnly:        true,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOn,
		NoFolding:       true,
		NoActiveLine:    true,
		NoScrollPastEnd: true,
		FitContent:      false,
		Font:            editor.Font{Family: "monospace", Size: 12},
		LineHeight:      1.5,
	}

	outerScroll := ui.NewScrollState()
	innerScroll := ui.NewScrollState()
	showEditor := ui.NewSignal(false)

	pal := theme.Compute(false, style.Hex("#339cff"), 0)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.ScrollView().Key("outer-scroll").Style(style.Width(style.Fill), style.Height(style.Fill)).TrackScroll(outerScroll).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(20), style.Gap(12)).Children(func() {
					for i := 0; i < 6; i++ {
						ui.Text("外层上方占位段落，用于提供充足的上下滚动空间。").Style(style.FontSize(14), style.LineHeight(1.6))
					}
					ui.Dynamic(func() {
						if !showEditor.Get() {
							layout.NativeScroll("inner-nested-scroll", innerScroll, layout.NativeScrollOptions{
								MaxHeight:   200,
								GuardNested: true,
								TopInset:    2,
								BottomInset: func() float32 { return 2 },
							}, func() {
								ui.Box().Style(style.Width(style.Fill), style.Padding(6)).Children(func() {
									ui.Text(longOut).Style(style.Font("monospace"), style.FontSize(12), style.LineHeight(1.5))
								})
							})
						} else {
							box := ui.Box().Key("inner-ed-box").Style(style.Width(style.Fill), style.Height(200), style.Overflow(style.Clip))
							kit.GuardNestedEditorScroll(box, edState.ScrollY)
							box.Children(func() {
								editor.View(edState).Style(style.Width(style.Fill), style.Height(style.Fill))
							})
						}
					})
					for i := 0; i < 24; i++ {
						ui.Text("外层下方占位段落，用于确保外层列表有充足的向下滚动余量。").Style(style.FontSize(14), style.LineHeight(1.6))
					}
				})
			})
		})
	}, 760, 640)
	tester.Frame()

	if outerScroll.MaxY() < 200 {
		t.Fatalf("外层滚动余量不足：maxY=%.1f", outerScroll.MaxY())
	}

	// 1. 内层 layout.NativeScroll（GuardNested: true）：同一波连续 Scroll 滑到底并继续推，外层不能跟着滚。
	outRect, ok := tester.Find(longOut)
	if !ok {
		t.Fatalf("找不到内层滚动文本区域，画面上是 %q", tester.Texts())
	}
	sx, sy := outRect.X+80, outRect.Y+60
	outerBefore := outerScroll.Y()
	for range 20 {
		tester.Scroll(ui.Point{X: sx, Y: sy}, 0, 120)
		tester.Advance(16 * time.Millisecond)
	}
	if innerScroll.Y() <= 100 {
		t.Fatalf("内层应先滚动到底部，实际 innerScroll.Y=%.1f", innerScroll.Y())
	}
	if math.Abs(float64(outerScroll.Y()-outerBefore)) > 0.5 {
		t.Fatalf("内层同波连续滚到底时不应穿透滚动外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}

	// 停顿后再次主动往下滚：此时外层应正常向下滚动。
	tester.Advance(300 * time.Millisecond)
	tester.Scroll(ui.Point{X: sx, Y: sy}, 0, 120)
	tester.Frame()
	if outerScroll.Y() <= outerBefore+20 {
		t.Fatalf("停顿后再次主动滚应开始滚动外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}

	// 2. 鼠标滚轮（Wheel，带 glide）：复位后再连滚到底同样不得穿透外层，停顿后再次滚轮才滚外层。
	tester.Advance(300 * time.Millisecond)
	outerScroll.ScrollTo(0, 0)
	innerScroll.ScrollTo(0, 0)
	tester.Frame()
	outRect, ok = tester.Find(longOut)
	if !ok {
		t.Fatalf("复位后找不到内层滚动区域")
	}
	sx, sy = outRect.X+80, outRect.Y+60
	outerBefore = outerScroll.Y()
	for range 12 {
		tester.Wheel(ui.Point{X: sx, Y: sy}, 0, 120, false, 0)
		tester.Advance(30 * time.Millisecond)
	}
	tester.Advance(250 * time.Millisecond)
	if math.Abs(float64(outerScroll.Y()-outerBefore)) > 0.5 {
		t.Fatalf("鼠标滚轮连滚到底（含 glide）不应提前穿透外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}
	tester.Wheel(ui.Point{X: sx, Y: sy}, 0, 120, false, 0)
	tester.Advance(250 * time.Millisecond)
	if outerScroll.Y() <= outerBefore+20 {
		t.Fatalf("鼠标滚轮停顿后再次滚动应滚动外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}

	// 3. GuardNestedEditorScroll（editor.View）：同波连续滚到底不穿透外层，停顿后再次主动滚才滚外层。
	tester.Advance(300 * time.Millisecond)
	outerScroll.ScrollTo(0, 0)
	showEditor.Set(true)
	tester.Frame()
	rx, ry := float32(200), float32(260)
	outerBefore = outerScroll.Y()
	for range 20 {
		tester.Scroll(ui.Point{X: rx, Y: ry}, 0, 120)
		tester.Advance(16 * time.Millisecond)
	}
	if got := edState.ScrollY(); got <= 100 {
		t.Fatalf("editor.View 内层应先滚到底部，实际 ScrollY=%.1f", got)
	}
	if math.Abs(float64(outerScroll.Y()-outerBefore)) > 0.5 {
		t.Fatalf("editor.View 同波连续滚到底时不应穿透外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}
	tester.Advance(300 * time.Millisecond)
	tester.Scroll(ui.Point{X: rx, Y: ry}, 0, 120)
	tester.Frame()
	if outerScroll.Y() <= outerBefore+20 {
		t.Fatalf("editor.View 停顿后再次主动滚应滚动外层：before=%.1f after=%.1f", outerBefore, outerScroll.Y())
	}
}
