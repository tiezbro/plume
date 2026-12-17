// native_scroll_horizontal.go 提供带「触控板橡皮筋回弹 + 鼠标滚轮零回弹」的横向原生滚动挂载与容器封装。
// MyGo 1.0 的 Element.OnScroll 仅挂接滚轮通道，不干扰指针点击与 ui.Selectable 跨段落选区，因此直接绑定至滚动容器。
package layout

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

// NativeScrollHorizontalOptions 配置横向原生滚动物理挂载行为。
type NativeScrollHorizontalOptions struct {
	DisableBounce bool                         // 显式禁用横向越界橡皮筋回弹
	OnScroll      func(ev ui.ScrollEvent) bool // 可选前置滚轮钩子（如标签条将普通滚轮转为横滚）
}

// AttachNativeHorizontalPhysics 为任意横向 ui.ScrollView 挂载水平原生滚动物理，返回实时水平越界位移只读信号：
//   - 调用方在内部内容块上挂 ui.LivePose(func() s.Transform { return s.Transform{X: -overX.Get()} }) 即可实现零重排 GPU 橡皮筋；
//   - 触控板双指横向滑动抵边时平滑拉出橡皮筋并临界阻尼归零；
//   - 所有鼠标滚轮（机械滚轮、侧滚轮、Shift+滚轮、Logi/Mos 平滑滚轮）抵边直接停稳，零回弹。
func AttachNativeHorizontalPhysics(
	sc ui.Element, st *ui.ScrollState, opts NativeScrollHorizontalOptions,
) ui.Reader[float32] {
	if st == nil {
		st = ui.NewScrollState()
		sc.TrackScroll(st)
	}
	drv := mountScrollPhysics("hscroll", sc, st, true)
	themeReduced := theme.Reduced()
	drv.reducedFn = func() bool {
		return ui.Untrack(themeReduced)
	}
	claim := sharedScrollClaim(ui.Current())

	sc.OnScroll(func(ev ui.ScrollEvent) bool {
		now := drv.c.Now()
		reduced := drv.isReduced()
		if ev.DX == 0 && ev.DY == 0 {
			if drv.ph.handleTouchEnded(now, drv.axis.pos(), drv.ph.touch.observe(now, ev), !reduced && !opts.DisableBounce) {
				drv.afterScroll(now)
				return true
			}
			return false
		}
		if opts.OnScroll != nil && opts.OnScroll(ev) {
			if drv.ph.hasOverscroll() {
				drv.cancel()
			}
			return true
		}
		took := drv.ph.handleHorizontalScroll(now, ev, drv.axis, sc.Bounds().W, reduced, opts.DisableBounce, claim)
		if took {
			drv.afterScroll(now)
		}
		return took
	})
	return drv.overSig
}

// NativeScrollHorizontal 构建带横向原生滚动物理的水平滚动容器，自动为内部内容块应用纯 GPU 横向越界平移。
func NativeScrollHorizontal(
	key string, st *ui.ScrollState, opts NativeScrollHorizontalOptions,
	configure func(sc ui.Element), children func(),
) ui.Element {
	sc := ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Key(key)
	if st != nil {
		sc.TrackScroll(st)
	}
	if configure != nil {
		configure(sc)
	}
	overX := AttachNativeHorizontalPhysics(sc, st, opts)
	sc.Children(func() {
		inner := ui.Row().Key(key+"-native-hbody").Style(
			s.MinWidth(s.Percent(100)),
			ui.LivePose(func() s.Transform {
				rx := float32(math.Round(float64(-overX.Get())))
				if rx == 0 {
					return s.Transform{}
				}
				return s.Transform{X: rx}
			}),
		)
		inner.Children(children)
	})
	return sc
}

func (ph *nativeScrollPhysics) handleHorizontalScroll(
	now time.Time, ev ui.ScrollEvent, axis scrollAxis, viewW float32,
	reduced, disableBounce bool, claim *innerScrollClaim,
) bool {
	if axis.pos == nil || axis.maxPos == nil {
		return false
	}
	gesture := ph.touch.observe(now, ev)
	if ev.DX == 0 {
		// Shift + 鼠标滚轮转横滚：永远视为鼠标滚轮，若存在残余触控板横向回弹则立即打断归零并放行给 MyGo 原生横滚。
		if ev.Mods&ui.Shift != 0 && ev.DY != 0 {
			if ph.hasOverscroll() {
				ph.cancelBounce()
			}
			return false
		}
		return ph.handleTouchEnded(now, axis.pos(), gesture, !reduced && !disableBounce)
	}
	if ev.Mods&(ui.Ctrl|ui.Cmd) != 0 || abs32(ev.DY) > abs32(ev.DX) {
		return false
	}
	if axis.scrolling != nil && axis.scrolling() {
		ph.cancelBounce()
		ph.momentumBouncedDir = 0
		return false
	}
	if claim != nil && claim.matched(now, ev) {
		return false
	}
	maxX := axis.maxPos()
	if maxX <= 0.5 {
		ph.cancelBounce()
		ph.momentumBouncedDir = 0
		return false
	}
	dt := ph.sampleDeltaTime(now)
	if gesture.allowBounce {
		return ph.handleAxisTrackpad(axis, maxX, ev.DX, viewW, dt, now, ev, gesture, trackpadScrollPolicy{
			allowBounce: !reduced && !disableBounce,
		}, claim)
	}
	return ph.handleAxisMouse(axis, maxX, ev.DX, now, ev, mouseScrollPolicy{reduced: reduced}, claim)
}
