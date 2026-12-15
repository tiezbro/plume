// skeleton_test.go 验证原生统一骨架屏原子在明暗主题、全部形状变体、减弱动效静息与卸载 0fps 停钟下的行为契约。
package feedback

import (
	"image"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func skeletonImagesDiffer(a, b *image.RGBA) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return true
	}
	for i := 0; i < len(a.Pix); i += 4 {
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			return true
		}
	}
	return false
}

func TestSkeletonShapesShimmerReducedAndUnmountStop(t *testing.T) {
	// 1. 正常动效态：挂载即动、像素真实扫光推进；卸载后立即停钟（稳态 0fps）。
	showSig := ui.NewSignal(true)
	lightPal := theme.Compute(false, s.Hex("#339cff"), 0.6)
	tt := ui.NewTester(func() {
		theme.With(lightPal, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10), s.Background(lightPal.Shell)).Children(func() {
				ui.Show(showSig.Get, func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
						Skeleton(SkeletonSpec{Key: "sk-circle", Shape: SkeletonCircle, Height: 36})
						Skeleton(SkeletonSpec{Key: "sk-ring", Shape: SkeletonRing, Height: 64})
						Skeleton(SkeletonSpec{Key: "sk-pill", Shape: SkeletonPill, Width: s.Px(84), Height: 24})
					})
					SkeletonCard("sk-card", 3)
				})
			})
		})
	}, 420, 280)

	tt.Frame()
	if !tt.FrameRequested() {
		t.Fatal("正常动效下挂载骨架屏应启动扫光帧循环")
	}
	img0 := tt.Image()
	tt.Advance(550 * time.Millisecond)
	tt.Frame()
	img1 := tt.Image()
	if !skeletonImagesDiffer(img0, img1) {
		t.Fatal("骨架屏扫光推进 550ms 后应产生真实像素变化")
	}

	// 卸载骨架屏：立即停钟 0fps，不得残留帧循环。
	showSig.Set(false)
	tt.Frame()
	tt.Frame()
	if tt.FrameRequested() {
		t.Fatal("骨架屏卸载退出后必须立即停钟（稳态 0fps）")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("owned writes: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}

	// 2. 暗色主题 + 减弱动效：静态柔和占位、首帧零 FrameRequested()；热切关闭减弱动效后可恢复扫光。
	reducedSig := ui.NewSignal(true)
	darkPal := theme.Compute(true, s.Hex("#339cff"), 0.6)
	ttDark := ui.NewTester(func() {
		theme.With(darkPal, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10), s.Background(darkPal.Shell)).Children(func() {
				Skeleton(SkeletonSpec{Key: "sk-dark-rect", Shape: SkeletonRect, Height: 20, Reduced: reducedSig.Get})
				Skeleton(SkeletonSpec{Key: "sk-dark-ring", Shape: SkeletonRing, Height: 64, Reduced: reducedSig.Get})
			})
		})
	}, 360, 180)

	ttDark.Frame()
	if ttDark.FrameRequested() {
		t.Fatal("减弱动效开启时骨架屏必须保持静态柔底，零帧循环")
	}
	reducedSig.Set(false)
	ttDark.Frame()
	if !ttDark.FrameRequested() {
		t.Fatal("运行期热切关闭减弱动效后骨架屏应恢复扫光动效")
	}
	reducedSig.Set(true)
	ttDark.Frame()
	ttDark.Frame()
	if ttDark.FrameRequested() {
		t.Fatal("运行期热切开启减弱动效后骨架屏应立刻收敛停钟")
	}
}
