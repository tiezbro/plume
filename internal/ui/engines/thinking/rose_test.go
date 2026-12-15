// rose_test.go 验证三叶玫瑰曲线 r = cos 3θ 几何闭合性、减弱动效冻结与无头帧渲染稳定性。
package thinking

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestRoseCurveGeometryAndReducedMotion(t *testing.T) {
	x0, y0 := RosePoint(0)
	xPi, yPi := RosePoint(math.Pi)
	if math.Abs(x0-xPi) > 1e-6 || math.Abs(y0-yPi) > 1e-6 {
		t.Fatalf("三叶玫瑰在 [0, π] 应闭合: start=(%v,%v) end=(%v,%v)", x0, y0, xPi, yPi)
	}
	active := BuildRoseSegments(1.25, false, nil)
	if len(active) <= roseGuideSegments {
		t.Fatalf("动态玫瑰应同时包含底轨与追踪拖尾段，got=%d", len(active))
	}
	// 轨迹越靠近头部（末尾段）线宽越粗、不透明度越高。
	firstTrail := active[roseGuideSegments]
	lastTrail := active[len(active)-1]
	if lastTrail.Radius <= firstTrail.Radius || lastTrail.Alpha <= firstTrail.Alpha {
		t.Fatalf("拖尾应从尾到头递增粗细与不透明度: first=%+v last=%+v", firstTrail, lastTrail)
	}

	reduced := BuildRoseSegments(1.25, true, nil)
	if len(reduced) != roseGuideSegments {
		t.Fatalf("减弱动效下应仅绘制静态玫瑰底轨，got=%d want=%d", len(reduced), roseGuideSegments)
	}
}

func TestDrawRoseWaitHeadlessRender(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Padding(12), s.Background(s.RGB(255, 255, 255))).Children(func() {
			DrawRoseWait(
				"test-rose-wait",
				func() string { return "Thinking" },
				13,
				func() s.Color { return s.RGB(20, 20, 20) },
				func() s.Color { return s.RGBA(20, 20, 20, 0.52) },
				func() bool { return false },
			)
		})
	}, 240, 80)
	defer tt.Close()

	tt.Advance(200 * time.Millisecond)
	if len(tt.Untracked()) > 0 {
		t.Fatalf("存在未追踪信号读取: %v", tt.Untracked())
	}
	if len(tt.StaticEffects()) > 0 {
		t.Fatalf("存在静态 Effect: %v", tt.StaticEffects())
	}
}
