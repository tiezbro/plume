// slide_view.go 实现 1:1 复刻 GlassSlideToConfirm 的 MyGo 1.0 Retained 组件壳层、响应式信号绑定、OnPointer 指针手势与 OnFrame 物理步进。
package liquidglass

import (
	"math"
	"plume/internal/ui/tokens/theme"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SlideSpec 定义液态玻璃滑动确认控件的展示文案、响应式信号来源与回调。
type SlideSpec struct {
	Key          string
	Palette      ui.Reader[Palette] // 可选：响应式色板来源；为空时回退使用 BuildSlideToConfirm 的 lp 参数
	Label        func() string      // 轨道提示文字读取器（nil 视为空串；支持语言热更新）
	PendingLabel func() string      // 收拢态左侧文字读取器（nil 视为空串）
	MaxWidth     func() float32     // 最大宽度读取器（nil 默认 0 -> slideDefaultW）
	Reduced      func() bool        // 减弱动效标志读取器（nil 默认 false）
	OnSweepStart func(origin ui.Point)
}

// slideSpill 为液态玻璃扩展渲染留出的 28px 溢出空间，避免阴影与折射边缘被裁剪。
const slideSpill float32 = 28

func (s *SlideState) setViewWake(fn *func()) { s.viewWake = fn }
func (s *SlideState) clearViewWake(fn *func()) {
	if s != nil && s.viewWake == fn {
		s.viewWake = nil
	}
}
func (s *SlideState) setHostWake(fn *func()) { s.hostWake = fn }
func (s *SlideState) clearHostWake(fn *func()) {
	if s != nil && s.hostWake == fn {
		s.hostWake = nil
	}
}

func slideGeometry(maxWidth float32) (trackW, trackH, scaleRatio, pad, thumbD float32, travel float64) {
	trackW = slideDefaultW
	if maxWidth > 0 && maxWidth < trackW {
		trackW = max(float32(280), maxWidth)
	}
	scaleRatio = trackW / slideDefaultW
	trackH = float32(math.Round(float64(slideDefaultH * scaleRatio)))
	pad = max(float32(3), slidePad*scaleRatio)
	thumbD = trackH - 2*pad
	travel = float64(trackW - trackH)
	return
}

func (spec SlideSpec) peekPalette(fallback Palette) Palette {
	if spec.Palette != nil {
		return spec.Palette.Peek()
	}
	return fallback
}

func (spec SlideSpec) peekLabel() string {
	if spec.Label != nil {
		return ui.Untrack(spec.Label)
	}
	return ""
}

func (spec SlideSpec) peekPending() string {
	if spec.PendingLabel != nil {
		return ui.Untrack(spec.PendingLabel)
	}
	return ""
}

func (spec SlideSpec) peekMaxWidth() float32 {
	if spec.MaxWidth != nil {
		return ui.Untrack(spec.MaxWidth)
	}
	return 0
}

func (spec SlideSpec) peekReduced() bool {
	if spec.Reduced != nil {
		return ui.Untrack(spec.Reduced)
	}
	return false
}

// BuildSlideToConfirm 构建 384x96px（窄窗等比自适应）液态玻璃滑动确认控件（MyGo 1.0 Retained + Signals）。
func BuildSlideToConfirm(lp Palette, st *SlideState, spec SlideSpec) {
	if st == nil {
		return
	}
	sizeAttrs := slideSizeAttrs(spec)

	var host ui.Element
	host = ui.Box().Key(spec.Key).
		Style(s.Of(sizeAttrs...), s.NoShrink(true), s.Cursor(theme.ControlCursor())).
		Role(ui.RoleButton).
		Ref(&host).
		Ref(&st.Element)
	if spec.Label != nil {
		host.Label(spec.Label)
	} else {
		host.Label("")
	}

	attachSlidePointer(host, st, spec)

	// 1.0 帧循环：按需步进全部阻尼谐振子，Reduced 静止态与完成态自动暂停零空转。
	loop := ui.OnFrame(func(f ui.Frame) bool {
		_, _, _, _, _, travel := slideGeometry(spec.peekMaxWidth())
		reduced := spec.peekReduced()
		animating, triggerSweep := st.Step(f.Now, travel, reduced)
		if triggerSweep && spec.OnSweepStart != nil {
			origin := st.ThumbCenter
			if origin.X == 0 && origin.Y == 0 {
				origin = host.Bounds().Center()
			}
			spec.OnSweepStart(origin)
		}
		host.Repaint()
		return animating || (!reduced && st.Phase == SlideIdle)
	})

	wakeFn := func() {
		loop.Start()
		host.Repaint()
	}
	st.setViewWake(&wakeFn)
	ui.OnCleanup(func() { st.clearViewWake(&wakeFn) })
	watchSlideReaders(spec, wakeFn)

	lensVals := LensShader.NewValues()
	shimmerVals := ShimmerShader.NewValues()
	host.Draw(func(painter *ui.Painter, r ui.Rect) {
		drawSlideControl(painter, r, spec.peekPalette(lp), st, spec, lensVals, shimmerVals)
	})
}

func slideSizeAttrs(spec SlideSpec) []s.Attr {
	if spec.MaxWidth != nil {
		return []s.Attr{
			s.Width(func() s.Length {
				w, _, _, _, _, _ := slideGeometry(spec.MaxWidth())
				return s.Px(w + 2*slideSpill)
			}),
			s.Height(func() s.Length {
				_, h, _, _, _, _ := slideGeometry(spec.MaxWidth())
				return s.Px(h + 2*slideSpill)
			}),
		}
	}
	trackW, trackH, _, _, _, _ := slideGeometry(0)
	return []s.Attr{s.Width(trackW + 2*slideSpill), s.Height(trackH + 2*slideSpill)}
}

func attachSlidePointer(host ui.Element, st *SlideState, spec SlideSpec) {
	c := ui.Current()
	var (
		pressed  bool
		lastWinX float32
	)
	host.OnPointer(func(ev ui.PointerEvent) {
		now := c.Now()
		_, _, _, _, _, travel := slideGeometry(spec.peekMaxWidth())
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			pressed = true
			lastWinX = ev.Window.X
			st.BeginDrag(now)
		case ui.PointerMove:
			if !pressed || !st.Dragging {
				return
			}
			dx := float64(ev.Window.X - lastWinX)
			lastWinX = ev.Window.X
			st.UpdateDrag(dx, travel, now)
		case ui.PointerRelease:
			if !pressed {
				return
			}
			pressed = false
			st.EndDrag(travel, now)
		case ui.PointerCancel:
			pressed = false
			st.CancelDrag(now)
		}
	})
}

func watchSlideReaders(spec SlideSpec, wake func()) {
	if spec.Palette == nil && spec.Label == nil && spec.PendingLabel == nil && spec.MaxWidth == nil && spec.Reduced == nil {
		return
	}
	winSize := ui.Current().Size()
	ui.Effect(func() {
		_ = winSize.Get()
		if spec.Palette != nil {
			spec.Palette.Get()
		}
		if spec.Label != nil {
			spec.Label()
		}
		if spec.PendingLabel != nil {
			spec.PendingLabel()
		}
		if spec.MaxWidth != nil {
			spec.MaxWidth()
		}
		if spec.Reduced != nil {
			spec.Reduced()
		}
		wake()
	})
}
