// motion_scroll.go 透传滚动锚点、手势与两级吸顶原语，并提供换句防闪保持与数字递增显示。
package anim

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// ApplyPlumeThemeContextWithFont 透传 theme.ApplyContextWithFont 同步窗口主题与字体。
func ApplyPlumeThemeContextWithFont(p theme.Palette, uiFont string) {
	theme.ApplyContextWithFont(p, uiFont)
}

// ResizeScrollAnchor 透传 L2 原子层虚拟列表宽度拖拽重排阅读锚点锁定器。
type ResizeScrollAnchor = layout.ResizeScrollAnchor

// NewResizeScrollAnchor 创建用于虚拟列表宽度拖拽重排的阅读锚点锁定器。
func NewResizeScrollAnchor() *ResizeScrollAnchor { return layout.NewResizeScrollAnchor() }

// ScrollPhase 与 ScrollGestureInfo 透传 L2 原子层滚动手势阶段类型与常量，供壳层桥接平台监听器。
type (
	ScrollPhase           = layout.ScrollPhase
	ScrollGestureInfo     = layout.ScrollGestureInfo
	ScrollGestureResolver = layout.ScrollGestureResolver
)

const (
	ScrollPhaseNone       = layout.ScrollPhaseNone
	ScrollPhaseBegan      = layout.ScrollPhaseBegan
	ScrollPhaseStationary = layout.ScrollPhaseStationary
	ScrollPhaseChanged    = layout.ScrollPhaseChanged
	ScrollPhaseEnded      = layout.ScrollPhaseEnded
	ScrollPhaseCancelled  = layout.ScrollPhaseCancelled
	ScrollPhaseMayBegin   = layout.ScrollPhaseMayBegin
)

// SetScrollGestureResolver 注册全局只读滚动手势解析器并返回恢复函数。
func SetScrollGestureResolver(fn ScrollGestureResolver) func() {
	return layout.SetScrollGestureResolver(fn)
}

// BindWindowScrollClaim 在窗口根作用域登记并托管当前窗口的滚动认领条目，窗口卸载时自动释放。
func BindWindowScrollClaim(c *ui.Context) {
	layout.BindWindowScrollClaim(c)
}

// PlumeEdgeFadeGradient 透传 layout.EdgeFadeGradient。
func PlumeEdgeFadeGradient(base s.Color, angle float32) ui.LinearGradient {
	return layout.EdgeFadeGradient(base, angle)
}

// StickyBand、StickyLayout、StickyPair 与 TwoLevelStickyController 透传 L2 两级透明吸顶与硬件裁剪原语。
type (
	StickyBand               = layout.StickyBand
	StickyLayout             = layout.StickyLayout
	StickyPair               = layout.StickyPair
	TwoLevelStickyController = layout.TwoLevelStickyController
)

// NewTwoLevelStickyController 透传 layout.NewTwoLevelStickyController 创建两级透明吸顶控制器。
func NewTwoLevelStickyController(scroll *ui.ScrollState, revFn func() uint64) *TwoLevelStickyController {
	return layout.NewTwoLevelStickyController(scroll, revFn)
}

// ComputeTwoLevelSticky 透传 layout.ComputeTwoLevelSticky 计算两级透明吸顶布局与裁剪参数。
func ComputeTwoLevelSticky(topY, scrollY, maxY float32, l1s, l2s []StickyBand) StickyLayout {
	return layout.ComputeTwoLevelSticky(topY, scrollY, maxY, l1s, l2s)
}

// PlumeHeldKey 对齐旧 Plume useHeldKey：短语变化后至少保持 hold（650ms）再切，避免连续快工具引起运行行/组标题频闪。
// 返回响应式 Reader[string]，在组件卸载时自动取消挂起定时器。
func PlumeHeldKey[T ui.StringValue](current T, hold time.Duration, reduced bool) ui.Reader[string] {
	readCurrent, staticCurrent, isStatic := stringValueReader(current)
	if isStatic || hold <= 0 {
		if isStatic {
			return ui.NewSignal(staticCurrent)
		}
		return ui.NewMemo(readCurrent)
	}
	c := ui.Current()
	initVal := ui.Untrack(readCurrent)
	shown := ui.NewSignal(initVal)
	since := c.Now()
	pending := ""
	var cancel func()
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stopTimer)

	ui.Watch(readCurrent, func(next, _ string) {
		now := c.Now()
		cur := shown.Peek()
		if reduced || theme.Peek().Reduced || cur == "" || next == "" {
			stopTimer()
			pending = ""
			since = now
			shown.Set(next)
			return
		}
		if next == cur {
			stopTimer()
			pending = ""
			return
		}
		elapsed := now.Sub(since)
		if elapsed >= hold {
			stopTimer()
			pending = ""
			since = now
			shown.Set(next)
			return
		}
		pending = next
		stopTimer()
		cancel = c.After(hold-elapsed, func() {
			cancel = nil
			since = c.Now()
			shown.Set(pending)
			pending = ""
		})
	})
	return shown
}

// PlumeCountUp 对齐旧 Plume useCountUp：驱动 token 数单调缓走（520ms）与 tok/s 双向缓走（240ms）。
func PlumeCountUp[V motion.Float32Value](target V, dur time.Duration, bidirectional, reduced bool) ui.Reader[float32] {
	readTarget, staticTarget, isStatic := motion.Float32ValueReader(target)
	if isStatic || dur <= 0 {
		if isStatic {
			return ui.NewSignal(staticTarget)
		}
		return ui.NewMemo(readTarget)
	}
	high := ui.Untrack(readTarget)
	return theme.AnimateToOrJump(func() float32 {
		v := readTarget()
		if !bidirectional {
			if v < high {
				return high
			}
			high = v
		}
		return v
	}, ui.Animation{Duration: dur, Ease: EasePlumeOut, NonMotion: true}, reducedReader(reduced))
}
