// tuning_slider_test.go 回归验证 L2 丝滑滑块的逐像素连续跟手、拖动期零全量提交、拖回原点零提交、
// 取消回退/提交策略、键盘/无障碍提交、外部权威重置隔离、松手 65ms 归位打断与稳态 0fps 停钟。
package form

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func assertCleanFormReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现 StaticEffects: %v", se)
	}
}

func TestTuningSliderContinuousFollowAndSingleCommit(t *testing.T) {
	valSig := ui.NewSignal(2.0)
	var previews []float64
	var commits []float64
	var ctrl *SliderInteraction

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(false, s.RGB(59, 130, 246), 0)
		})
		theme.Bind(pal)
		ui.Box().Style(s.Width(420), s.Padding(12)).Children(func() {
			TuningSliderRow(TuningSliderSpec{
				Key:          "blur",
				Label:        "Blur",
				Min:          0,
				Max:          8,
				Step:         0.5,
				DefaultValue: 2,
				ReadVal:      valSig.Get,
				FormatVal:    func(v float64) string { return "v" },
				OnPreview: func(v float64) {
					valSig.Set(v)
					previews = append(previews, v)
				},
				OnCommit: func(v float64) {
					commits = append(commits, v)
				},
				OnAttach: func(c *SliderInteraction) {
					ctrl = c
				},
			})
		})
	}, 460, 120)

	tt.Frame()
	if ctrl == nil {
		t.Fatalf("未捕获 SliderInteraction")
	}
	rect := ctrl.slider.Bounds()
	if rect.W < 100 {
		t.Fatalf("未找到 Blur 滑块或宽度异常: %+v", rect)
	}
	cy := rect.Y + rect.H/2
	innerW := rect.W - tuningPadX*2

	// 1. 同一刻度区间内连续逐像素拖动：视觉比例必须连续跟手，且拖动期 commits 始终为 0。
	startX := rect.X + tuningPadX + 0.25*innerW
	tt.Press(ui.Point{X: startX, Y: cy}, 0)
	tt.Frame()

	distinctRatios := make(map[int]struct{})
	for i := 1; i <= 120; i++ {
		x := startX + float32(i)*0.8
		tt.MoveTo(ui.Point{X: x, Y: cy})
		tt.Frame()
		distinctRatios[int(math.Round(float64(ctrl.VisualRatio()*1000)))] = struct{}{}
	}
	if len(distinctRatios) < 60 {
		t.Fatalf("逐像素拖动期间视觉比例应连续变化（非阶梯跳跃），distinct=%d", len(distinctRatios))
	}
	if len(commits) != 0 {
		t.Fatalf("拖动期间严禁提前落盘提交，got commits=%v", commits)
	}
	if len(previews) == 0 {
		t.Fatalf("跨越多个 0.5 步长后应产生预览更新")
	}

	// 2. 按住不动停顿 600ms，提交次数仍应为 0。
	for range 6 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}
	if len(commits) != 0 {
		t.Fatalf("按住不动期间不应自动提交，got commits=%v", commits)
	}

	// 3. 松手：提交恰好 1 次，并平滑归位到最近合法刻度后彻底停钟（0fps）。
	endX := startX + 120*0.8
	tt.Release(ui.Point{X: endX, Y: cy})
	tt.Frame()
	if len(commits) != 1 {
		t.Fatalf("松手后应恰好提交 1 次，got commits=%v", commits)
	}
	wantRatio := valueToRatio(commits[0], 0, 8)
	for range 8 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if math.Abs(float64(ctrl.VisualRatio()-wantRatio)) > 0.002 {
		t.Fatalf("松手归位后视觉比例应精确对齐刻度：got=%v want=%v", ctrl.VisualRatio(), wantRatio)
	}
	if tt.Animating() {
		t.Fatalf("归位完成后应彻底停钟 0fps")
	}

	// 4. 拖出去再拖回原刻度松手：0 次提交。
	originVal := valSig.Peek()
	originX := rect.X + tuningPadX + valueToRatio(originVal, 0, 8)*innerW
	tt.Press(ui.Point{X: originX, Y: cy}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: rect.X + rect.W - 2, Y: cy})
	tt.Frame()
	tt.MoveTo(ui.Point{X: originX, Y: cy})
	tt.Frame()
	tt.Release(ui.Point{X: originX, Y: cy})
	tt.Frame()
	if len(commits) != 1 {
		t.Fatalf("拖回原点松手不应触发新提交，got commits=%v", commits)
	}

	// 5. 拖出滑轨右侧边界释放：正确截断到 Max=8 并提交 1 次。
	tt.Press(ui.Point{X: originX, Y: cy}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: rect.X + rect.W + 120, Y: cy})
	tt.Frame()
	if ctrl.VisualRatio() != 1 {
		t.Fatalf("拖出右边界时视觉比例应截断为 1，got=%v", ctrl.VisualRatio())
	}
	tt.Release(ui.Point{X: rect.X + rect.W + 120, Y: cy})
	tt.Frame()
	if len(commits) != 2 || commits[1] != 8 {
		t.Fatalf("越界松手应截断并提交 Max=8，got commits=%v", commits)
	}
	assertCleanFormReactive(t, tt)
}

func TestSliderKeyboardExternalResetAndCancelRevert(t *testing.T) {
	valSig := ui.NewSignal(50.0)
	resetGen := ui.NewSignal(uint64(0))
	var previews []float64
	var commits []float64
	var ctrl *SliderInteraction

	tt := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			return theme.Compute(false, s.RGB(59, 130, 246), 0)
		})
		theme.Bind(pal)
		Slider(SliderSpec{
			Key:          "media-seek",
			Label:        "Seek",
			Value:        valSig,
			Min:          0,
			Max:          100,
			Step:         5,
			Width:        220,
			CancelPolicy: SliderCancelRevert,
			ResetGen:     resetGen,
			OnPreview:    func(v float64) { previews = append(previews, v) },
			OnCommit:     func(v float64) { commits = append(commits, v) },
			OnAttach:     func(c *SliderInteraction) { ctrl = c },
		})
	}, 300, 80)

	tt.Frame()
	rect, ok := tt.Find("Seek")
	if !ok {
		t.Fatalf("未找到 Seek 滑块")
	}
	cy := rect.Y + rect.H/2

	// 1. 取消回退策略：拖到 90 后 CancelPress，恢复原值 50 且 0 次提交。
	tt.Press(ui.Point{X: rect.X + rect.W*0.5, Y: cy}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: rect.X + rect.W*0.9, Y: cy})
	tt.Frame()
	tt.CancelPress()
	tt.Frame()
	if valSig.Peek() != 50 {
		t.Fatalf("CancelRevert 应恢复起始值 50，got=%v", valSig.Peek())
	}
	if len(commits) != 0 {
		t.Fatalf("CancelRevert 不应提交，got commits=%v", commits)
	}

	// 2. 键盘连续按右方向键 3 次后抬起：预览 3 次，松键提交 1 次（65）。
	if err := tt.Click("Seek"); err != nil {
		t.Fatalf("聚焦 Seek 失败: %v", err)
	}
	commits = nil
	previews = nil
	valSig.Set(50)
	tt.Frame()
	tt.KeyPress(0, ui.KeyRight)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyRight)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyRight)
	tt.Frame()
	if len(commits) != 0 {
		t.Fatalf("键盘按住连发期不应提前提交，got commits=%v", commits)
	}
	tt.KeyRelease(0, ui.KeyRight)
	tt.Frame()
	if len(commits) != 1 || commits[0] != 65 {
		t.Fatalf("KeyRelease 后应单次提交 65，got commits=%v", commits)
	}

	// 3. 缺失 KeyUp（如无障碍合成按键）时，180ms 尾部防抖收束提交。
	tt.KeyPress(0, ui.KeyRight)
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if len(commits) != 2 || commits[1] != 70 {
		t.Fatalf("尾部防抖应自动提交 70，got commits=%v", commits)
	}

	// 4. 拖动中途发生外部权威重置：旧手势剩余移动和释放不得覆盖重置后的权威值。
	tt.Press(ui.Point{X: rect.X + rect.W*0.7, Y: cy}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: rect.X + rect.W*0.9, Y: cy})
	tt.Frame()
	valSig.Set(20)
	resetGen.Set(resetGen.Peek() + 1)
	tt.Frame()
	tt.MoveTo(ui.Point{X: rect.X + rect.W*0.95, Y: cy})
	tt.Frame()
	tt.Release(ui.Point{X: rect.X + rect.W*0.95, Y: cy})
	tt.Frame()
	if valSig.Peek() != 20 {
		t.Fatalf("外部重置后旧手势不得覆写权威值 20，got=%v", valSig.Peek())
	}
	if math.Abs(float64(ctrl.VisualRatio()-0.2)) > 0.01 {
		t.Fatalf("外部重置后视觉比例应立刻对齐 0.2，got=%v", ctrl.VisualRatio())
	}
	if len(commits) != 2 {
		t.Fatalf("失效旧手势松手不应触发提交，got commits=%v", commits)
	}
	assertCleanFormReactive(t, tt)
}
