// native_scroll.go 提供带 macOS 原生滚动物理与独立统一 Overlay 滚动块的竖向滚动容器与虚拟列表挂载入口。
package layout

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

// NativeScrollOptions 配置原生滚动容器与虚拟列表物理包装的可选参数。
type NativeScrollOptions struct {
	// 尺寸模式（全部为 0 时默认弹性填充 Width(Fill) + Grow(1) + Shrink(1) + MinHeight(0)）。
	Height     float32 // 固定高度模式（如命令面板列表）
	MaxHeight  float32 // 自适应最大高度模式（内容少时紧凑，超出后滚动；配合 Grow 可弹性填充至 MaxHeight）
	MinHeight  float32 // 最小高度约束（<=0 时按 0 防止 Flex 溢出）
	Grow       bool    // 显式开启 Grow(1)（在 MaxHeight 模式下仍需填满可用空间时使用）
	Shrink     bool    // 在 MaxHeight 模式下开启 Shrink(1) 允许随外层压缩
	FitContent bool    // 紧凑随内容收缩模式（仅 Shrink(1)+MinHeight(0)，不主动 Grow(1)）
	Label      string  // 无障碍标签，透传给内部 ui.ScrollView

	// 物理与滚轮策略。
	DisableBounce bool // 禁用越界橡皮筋回弹（常用于内嵌小容器）
	DisableWheel  bool // 禁用自定义鼠标滚轮策略（退回 MyGo 默认滚轮）
	GuardNested   bool // 内嵌防穿透锁：不回弹、自身可滚时认领不让外层抢跑、单次滑到底不穿透外层

	// 独立 Overlay 滚动条样式与内缩。
	HideScrollbar  bool           // 隐藏独立 Overlay 滚动条
	AlwaysShowBar  bool           // 常驻显示滚动条（如长日志）
	ShowBarOnHover bool           // 悬停滚动容器任意区域时以柔和透明度浮现滚动条，提高可滚动可发现性
	TopInset       float32        // 滚动条顶部内缩
	BottomInset    func() float32 // 响应式底部内缩，nil 时为零
	RightInset     float32        // 滚动条右侧内缩
	EdgeFadeColor  func() s.Color // 可选上下渐隐虚化遮罩底色读取器（nil 时不绘制，支持主题零重建同步）
	EdgeFadeHeight float32        // 上下渐隐遮罩高度（<=0 时默认 26）

	// Sticky 绑定需与滚动内容严格同帧同步的两级吸顶控制器（可选）。
	// 绑定后 NativeScroll 在绘制前同步推进滚轮滑行、触控板位移与滑块拖拽，
	// 并立即刷新吸顶槽、ClipInset 与 Overlay 滚动条，消除 ScrollState 帧末回写导致的 1 帧滞后虚影。
	Sticky *TwoLevelStickyController
	// OnScrollElement 可选回调，允许调用方在内部 ui.ScrollView 上附加自定义样式或读取几何。
	OnScrollElement func(sc ui.Element)
	// OnScrollEvent 可选只读回调，在每次滚轮输入到达时通知业务层（如取消自动跟随）。
	OnScrollEvent func(ev ui.ScrollEvent)
	// OnUserDrag 可选回调，在用户按下滚动条滑块或点击轨道翻页的第 0 帧触发（如立即解除自动跟底）。
	OnUserDrag func()
	// OnDragState 可选回调，在用户开始或结束拖拽滚动条滑块时同步拖拽态。
	OnDragState func(dragging bool)
	// OnOverflow 可选只读回调，在竖向溢出状态（st.MaxY() > 1）变化时通知调用方。
	OnOverflow func(overflow bool)
	// listWheelGlide 仅供 AttachNativeListPhysics 内部启用虚拟列表外接鼠标滚轮 150ms 平滑滑行。
	listWheelGlide bool
	// syncScroll 仅供 NativeScroll 绑定 Sticky 时内部启用帧前同步滚轮与触控板驱动。
	syncScroll bool
}

// attachVerticalScrollChrome 为竖向滚动容器与虚拟列表统一挂载物理驱动、右缘悬停探测、滚轮入口与 Overlay 滚动条。
func attachVerticalScrollChrome(
	key string, wrap, scrollEl ui.Element, st *ui.ScrollState, opts NativeScrollOptions, liveMetrics func() (float32, float32),
) (*scrollPhysicsDriver, func() float32, func() bool) {
	claim := sharedScrollClaim(ui.Current())
	palReader := theme.Reader()
	reducedFn := theme.ReducedOf(palReader)
	effOpts := opts
	if effOpts.GuardNested {
		effOpts.DisableBounce = true
	}

	drv := mountScrollPhysics(key, scrollEl, st, false)
	drv.reducedFn = func() bool { return ui.Untrack(reducedFn) }
	if effOpts.Sticky != nil && liveMetrics != nil {
		effOpts.syncScroll = true
		drv.syncScroll = true
		drv.liveY = ui.NewSignal(ui.Untrack(st.Y))
		drv.liveMaxY = ui.NewSignal(ui.Untrack(st.MaxY))
		effOpts.Sticky.bindLivePos(liveMetrics)
		drv.axis = scrollAxis{
			pos: func() float32 {
				y, _ := liveMetrics()
				return y
			},
			maxPos: func() float32 {
				_, maxY := liveMetrics()
				return maxY
			},
			scrolling: func() bool { return ui.Untrack(st.Scrolling) },
			setPos: func(v float32) {
				curX := ui.Untrack(st.X)
				if scrollEl.Valid() {
					scrollEl.ScrollTo(curX, v)
				} else {
					st.ScrollTo(curX, v)
				}
				y, maxY := liveMetrics()
				if scrollEl.Valid() {
					v = y
				}
				if drv.liveY.Peek() != v {
					drv.liveY.Set(v)
				}
				if drv.liveMaxY.Peek() != maxY {
					drv.liveMaxY.Set(maxY)
				}
				effOpts.Sticky.SyncAt(v, maxY)
			},
		}
	}
	hostHoveredSig := ui.NewSignal(false)
	edgeHotSig := ui.NewSignal(false)
	var scrollIntentDir int
	var scrollIntentAt time.Time
	noteIntent := func(dy float32, now time.Time) {
		if d := scrollDir(dy); d != 0 {
			scrollIntentDir, scrollIntentAt = d, now
		}
	}
	targetSize := scrollEl.Size()
	wrapSize := wrap.Size()

	viewDims := func() (float32, float32) {
		sb := scrollEl.Bounds()
		w, h := sb.W, sb.H
		if w <= 0 || h <= 0 {
			wb := wrap.Bounds()
			if w <= 0 {
				w = wb.W
			}
			if h <= 0 {
				h = wb.H
			}
		}
		return w, h
	}
	viewHeightFn := func() float32 {
		if h := targetSize.Get().Height; h > 0 {
			return h
		}
		return wrapSize.Get().Height
	}

	// 挂在 wrap 上保证内层可滚控件（如 TextAreaBase）在 Pass 1 天然优先消费，且绝不覆盖 ui.List 内置滚动处理器。
	wrap.OnHover(func(in bool) {
		hostHoveredSig.Set(in)
		if !in && drv.ph.edgeHot {
			drv.ph.edgeHot = false
			edgeHotSig.Set(false)
		}
	})
	wrap.OnPointerMove(func(x, y float32) {
		viewW, viewH := viewDims()
		if drv.ph.handleEdgeHover(x, y, st, viewW, viewH, effOpts) {
			edgeHotSig.Set(drv.ph.edgeHot)
		}
	})
	wrap.OnScroll(func(ev ui.ScrollEvent) bool {
		if opts.OnScrollEvent != nil {
			opts.OnScrollEvent(ev)
		}
		now := drv.c.Now()
		if ev.DY != 0 && ev.Mods&(ui.Ctrl|ui.Cmd) == 0 && !(ev.Mods&ui.Shift != 0 && ev.DX == 0) && abs32(ev.DX) <= abs32(ev.DY) {
			noteIntent(ev.DY, now)
		}
		reduced := drv.isReduced()
		if (effOpts.listWheelGlide || effOpts.syncScroll) && !reduced && !effOpts.DisableWheel && !effOpts.GuardNested &&
			!ev.Precise && ev.DY != 0 && ev.Mods&(ui.Ctrl|ui.Cmd) == 0 && !(ev.Mods&ui.Shift != 0 && ev.DX == 0) && abs32(ev.DX) <= abs32(ev.DY) {
			if drv.handleListWheel(now, ev, claim) {
				return true
			}
		}
		// 触控板或反向非列表滑行接管竖向滚动时立即中止旧鼠标滚轮滑行，避免双源争抢。
		if drv.wheelActive && ev.DY != 0 && ev.Mods&(ui.Ctrl|ui.Cmd) == 0 && !(ev.Mods&ui.Shift != 0 && ev.DX == 0) && abs32(ev.DX) <= abs32(ev.DY) {
			drv.stopWheelGlide()
		}
		_, viewH := viewDims()
		took := drv.ph.handleScroll(now, ev, drv.axis, viewH, reduced, effOpts, claim)
		if took {
			drv.afterScroll(now)
		}
		return took
	})

	if !opts.HideScrollbar {
		var liveYFn, liveMaxYFn func() float32
		var onJumpScroll func(float32)
		if drv.syncScroll && drv.liveY != nil && drv.liveMaxY != nil {
			liveYFn = drv.liveY.Get
			liveMaxYFn = drv.liveMaxY.Get
			onJumpScroll = drv.axis.setPos
		}
		OverlayScrollbar(OverlayScrollbarSpec{
			Key:           key + "-sb",
			State:         st,
			ScrollElement: scrollEl,
			ViewHeight:    viewHeightFn,
			LiveY:         liveYFn,
			LiveMaxY:      liveMaxYFn,
			OnJumpScroll:  onJumpScroll,
			Overscroll:    drv.overSig.Get,
			HostHovered:   hostHoveredSig.Get,
			EdgeHovered:   func() bool { return edgeHotSig.Get() && hostHoveredSig.Get() },
			TopInset:      opts.TopInset,
			BottomInset:   opts.BottomInset,

			RightInset:  opts.RightInset,
			AlwaysShow:  opts.AlwaysShowBar,
			ShowOnHover: opts.ShowBarOnHover,
			OnUserDrag: func() {
				drv.cancel()
				if opts.OnUserDrag != nil {
					opts.OnUserDrag()
				}
			},
			OnDragState: opts.OnDragState,
			ScrollIntentFn: func() (int, time.Time) {
				if drv.wheelActive && drv.wheelTotal != 0 {
					return scrollDir(drv.wheelTotal), drv.c.Now()
				}
				return scrollIntentDir, scrollIntentAt
			},
		})
	}
	return drv, viewHeightFn, reducedFn
}

// NativeScroll 构建带 macOS 原生滚动物理（中段直通原生引擎 + 边界橡皮筋回弹）与独立统一 Overlay 滚动条的竖向滚动容器。
// 返回外层裁剪容器 Element，调用方可在其上追加外边距、边框或圆角等装饰。
func NativeScroll(key string, st *ui.ScrollState, opts NativeScrollOptions, children func()) ui.Element {
	wrap := ui.Column().Key(key + "-native-wrap").Style(nativeWrapStyle(opts)...)
	if st == nil {
		st = ui.NewScrollState()
	}
	wrap.Children(func() {
		sc := ui.ScrollView().Key(key).TrackScroll(st).Scrollbars(false).Style(nativeInnerStyle(opts)...)
		if opts.Label != "" {
			sc.Label(opts.Label)
		}
		if opts.OnScrollElement != nil {
			opts.OnScrollElement(sc)
		}
		var content ui.Element
		var liveMetrics func() (float32, float32)
		if opts.Sticky != nil {
			liveMetrics = func() (float32, float32) {
				if sc.Valid() && content.Valid() {
					sb, cb := sc.LayoutBounds(), content.LayoutBounds()
					if sb.H > 0 {
						return max(float32(0), sb.Y-cb.Y), max(float32(0), cb.H-sb.H)
					}
				}
				return ui.Untrack(st.Y), ui.Untrack(st.MaxY)
			}
		}
		drv, viewHeightFn, _ := attachVerticalScrollChrome(key, wrap, sc, st, opts, liveMetrics)

		sc.Children(func() {
			content = ui.Column().Key(key+"-native-body").Style(
				s.Width(s.Fill),
				ui.LivePose(func() s.Transform {
					ry := float32(math.Round(float64(-drv.overSig.Get())))
					if ry == 0 {
						return s.Transform{}
					}
					return s.Transform{Y: ry}
				}),
			)
			content.Children(children)
		})

		if opts.OnOverflow != nil {
			ui.Watch(func() bool { return st.MaxY() > 1 }, func(ov, _ bool) {
				opts.OnOverflow(ov)
			})
		}

		if opts.EdgeFadeColor != nil {
			bgFn := opts.EdgeFadeColor
			baseFadeH := opts.EdgeFadeHeight
			if baseFadeH <= 0 {
				baseFadeH = 26
			}
			ui.Show(func() bool { return st.MaxY() > 1 }, func() {
				fadeH := func() float32 {
					h := baseFadeH
					if vh := viewHeightFn(); vh > 0 && h > vh*0.36 {
						h = max(float32(10), vh*0.36)
					}
					return h
				}
				VerticalEdgeFadeDynamic(
					key+"-edge", bgFn, fadeH,
					func() bool { return st.Y() > 0.5 },
					func() bool { return st.MaxY()-st.Y() > 0.5 },
				)
			})
		}
	})
	return wrap
}

func nativeWrapStyle(opts NativeScrollOptions) []s.Attr {
	attrs := []s.Attr{s.Width(s.Fill), s.Overflow(s.Clip)}
	minH := max(float32(0), opts.MinHeight)
	switch {
	case opts.Height > 0:
		attrs = append(attrs, s.Height(opts.Height))
	case opts.MaxHeight > 0:
		attrs = append(attrs, s.MaxHeight(opts.MaxHeight), s.MinHeight(minH))
		if opts.Grow {
			attrs = append(attrs, s.Grow(1))
		}
		if opts.Shrink {
			attrs = append(attrs, s.Shrink(1))
		}
	case opts.FitContent:
		attrs = append(attrs, s.Shrink(1), s.MinHeight(minH))
	default:
		attrs = append(attrs, s.Grow(1), s.Shrink(1), s.MinHeight(minH))
	}
	return attrs
}

func nativeInnerStyle(opts NativeScrollOptions) []s.Attr {
	minH := max(float32(0), opts.MinHeight)
	if opts.FitContent {
		return []s.Attr{s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)}
	}
	if opts.Height > 0 || opts.MaxHeight == 0 || opts.Grow {
		return []s.Attr{s.Width(s.Fill), s.Grow(1), s.Shrink(1), s.MinHeight(0)}
	}
	return []s.Attr{s.Width(s.Fill), s.Shrink(1), s.MaxHeight(opts.MaxHeight), s.MinHeight(minH)}
}

// AttachNativeListPhysics 为虚拟列表（ui.List）无侵入挂载纯 GPU 橡皮筋弹性回弹与独立统一 Overlay 滚动条，
// 返回实时越界位移只读信号。滚轮拦截绑定在 wrap 上，绝不覆盖 listEl 内置虚拟列表滚动处理器。
func AttachNativeListPhysics(
	key string,
	wrap, listEl ui.Element, st *ui.ScrollState, opts NativeScrollOptions,
) ui.Reader[float32] {
	if st == nil {
		return ui.NewSignal(float32(0))
	}
	opts.listWheelGlide = true
	drv, _, _ := attachVerticalScrollChrome(key, wrap, listEl, st, opts, nil)
	listEl.Style(ui.LivePose(func() s.Transform {
		ry := float32(math.Round(float64(-drv.overSig.Get())))
		if ry == 0 {
			return s.Transform{}
		}
		return s.Transform{Y: ry}
	}))
	return drv.overSig
}

func (ph *nativeScrollPhysics) nestedHitBoundary(now time.Time, ev ui.ScrollEvent, dir int) bool {
	if ph.nestedLockDir != dir {
		ph.resetNested()
		return false
	}
	gap := now.Sub(ph.nestedLastAt)
	if ev.Momentum {
		if gap < nestedMomentumGap {
			ph.nestedLastAt, ph.nestedWasMomentum = now, true
			return true
		}
		ph.resetNested()
		return false
	}
	if ph.nestedWasMomentum || gap >= nestedIdleGap {
		ph.resetNested()
		return false
	}
	ph.nestedLastAt, ph.nestedWasMomentum = now, false
	return true
}

func (ph *nativeScrollPhysics) handleNested(
	now time.Time, ev ui.ScrollEvent, axis scrollAxis, reduced bool, opts NativeScrollOptions, claim *innerScrollClaim,
) bool {
	dir := scrollDir(ev.DY)
	curY := axis.pos()
	maxY := axis.maxPos()
	effPos := curY
	if !ev.Precise && !reduced && ph.glideDir == dir && now.Before(ph.glideUntil) {
		if dir > 0 && ph.glideTarget > effPos {
			effPos = ph.glideTarget
		} else if dir < 0 && ph.glideTarget < effPos {
			effPos = ph.glideTarget
		}
	}
	canMove := (dir > 0 && effPos < maxY-0.5) || (dir < 0 && effPos > 0.5)
	if canMove {
		ph.nestedLockDir, ph.nestedLastAt, ph.nestedWasMomentum = dir, now, ev.Momentum
		if !ev.Precise && !reduced {
			ph.glideDir = dir
			ph.glideTarget = max(float32(0), min(effPos+ev.DY, maxY))
			ph.glideUntil = now.Add(nestedWheelGlideWindow)
		} else {
			ph.glideDir = 0
		}
		if claim != nil {
			claim.mark(now, ev)
		}
		if reduced && !ev.Precise && !opts.DisableWheel {
			nextY := max(float32(0), min(maxY, curY+ev.DY))
			if axis.setPos != nil {
				axis.setPos(nextY)
			}
			ph.lastY = nextY
			return true
		}
		return false
	}
	return ph.nestedHitBoundary(now, ev, dir)
}

// handleEdgeHover 在 OnPointerMove 上零开销监测右缘 10px 悬停跨线：
// 仅在指针跨入或跨出右缘边线那 1 帧返回 true 通知信号更新，内容区日常晃动鼠标恒返回 false。
func (ph *nativeScrollPhysics) handleEdgeHover(
	x, y float32, st *ui.ScrollState, viewW, viewH float32, opts NativeScrollOptions,
) bool {
	if opts.HideScrollbar || st == nil || ui.Untrack(st.MaxY) <= 1 {
		if ph.edgeHot {
			ph.edgeHot = false
			return true
		}
		return false
	}
	topInset := max(float32(0), opts.TopInset)
	bottomInset := float32(0)
	if opts.BottomInset != nil {
		bottomInset = max(float32(0), ui.Untrack(opts.BottomInset))
	}
	inEdge := viewW > overlayBarWakeWidth &&
		x >= viewW-overlayBarWakeWidth &&
		y >= topInset &&
		y <= viewH-bottomInset
	if inEdge == ph.edgeHot {
		return false
	}
	ph.edgeHot = inEdge
	return true
}
