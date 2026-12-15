// lightbox_view.go 实现 Satin 标杆级单层连续灯箱视图：
// 同一 Overlay 容器连续承载展开/稳态/回正/回飞全过程（废除三层定时切换），
// 支持单击图片本体切换缩放（1×→2×、放大/平移态回正 1×）、单击暗幕原位回飞关闭、
// 滚轮/触控板与捏合按比例缩放、放大态拖拽不误关与同帧显隐零白闪。
package lightbox

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	dragThresholdPx float32 = 5
	zoomPoseDur             = 140 * time.Millisecond
	minZoomScale    float32 = 0.25
	maxZoomScale    float32 = 5.0
)

// scrollZoomFactor 将滚轮/触控板滚动事件转换为单帧缩放比例；
// 忽略触控板松手后的惯性滚动（Momentum）与横向主导的双指划动，避免失控缩放。
func scrollZoomFactor(ev ui.ScrollEvent) (float32, bool) {
	if ev.Momentum || ev.DY == 0 {
		return 1, false
	}
	if ev.Precise && math.Abs(float64(ev.DX)) > math.Abs(float64(ev.DY)) {
		return 1, false
	}
	// 指数映射按 delta 比例缩放：macOS 滚轮一格 DY≈40 DIP → 每格 ≈1.09×；
	// 触控板精确小 DY 高频事件平滑累积无跳档。单事件 factor 夹在 [0.5, 2] 防御异常大 delta。
	factor := float32(math.Exp(float64(-ev.DY) * 0.0022))
	return min(float32(2), max(float32(0.5), factor)), true
}

// anchoredZoomOffset 计算以窗口坐标 (anchorX, anchorY) 为焦点从 oldScale 缩放到 newScale 时的新平移偏移。
// 焦点先钳位到当前图片可见边界内，结果偏移亦钳位在放大后图片溢出范围内，防止在暗幕角落缩放时把图甩出视口。
func anchoredZoomOffset(rest ui.Rect, oldScale, newScale, oldOffX, oldOffY, anchorX, anchorY float32) (float32, float32) {
	if newScale <= 1.01 || oldScale <= 0 || rest.W <= 0 || rest.H <= 0 {
		return 0, 0
	}
	cx0, cy0 := rest.X+rest.W*0.5, rest.Y+rest.H*0.5
	halfW, halfH := rest.W*oldScale*0.5, rest.H*oldScale*0.5
	px := min(oldOffX+halfW, max(oldOffX-halfW, anchorX-cx0))
	py := min(oldOffY+halfH, max(oldOffY-halfH, anchorY-cy0))
	ratio := newScale / oldScale
	newOffX := px - (px-oldOffX)*ratio
	newOffY := py - (py-oldOffY)*ratio
	maxOffX := rest.W * (newScale - 1) * 0.5
	maxOffY := rest.H * (newScale - 1) * 0.5
	return min(maxOffX, max(-maxOffX, newOffX)), min(maxOffY, max(-maxOffY, newOffY))
}

var (
	lbFullAbs  = s.Of(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0))
	lbPoseSpec = ui.Animation{Duration: zoomPoseDur, Ease: motion.EaseOutStrong}
)

// Labels 提供灯箱无障碍标签读取器（由上层业务按当前语言动态读取，支持中英文零重建切换）。
type Labels struct {
	DialogLabel func() string
}

// ViewSpec 描述单层连续图片灯箱的受控状态、源图解析、手势回调与外挂毛玻璃控件插槽。
type ViewSpec struct {
	Key string

	// Flight 与 Slide 为受控连续状态机，建议由调用方按窗口维度持有以跨帧维持连续轨迹。
	Flight *FlightController
	Slide  *SlideTrack

	// Open 报告灯箱逻辑上是否处于打开态（关闭时 Open 立即变 false，若 Flight 正在回正/回飞则继续渲染至结束同帧）。
	Open func() bool
	// Reduced 响应式报告是否开启减弱动效。
	Reduced func() bool

	// Index、Count、Scale、OffsetX、OffsetY 提供当前受控视图姿态。
	Index   func() int
	Count   func() int
	Scale   func() float32
	OffsetX func() float32
	OffsetY func() float32

	// RenderRevision 保留内容与资源两条额外版本（如覆盖层变化与位图完成），触发主图区域重算。
	RenderRevision func() [2]uint64

	// ResolveSource 返回当前图片源与是否正在异步加载，以及当前图片用于回退提示的标题。
	ResolveSource func(index int) (src ui.ImageSource, loading bool, title string)
	// FallbackView 当图片尚在加载或解码失败时渲染占位提示卡片。
	FallbackView func(loading bool, title string)

	// OnRestRectUpdated 在居中舞台布局确定或变更时回传真实目标矩形，供状态机精确定锚。
	OnRestRectUpdated func(rest ui.Rect)
	// OnFitScaleChanged 当图片 1× 适配自然像素比例变化时回调（供底部缩放百分比展示）。
	OnFitScaleChanged func(fitScale float32)
	// OnRequestClose 在用户单击暗幕或按 Esc 时回调（单击图片本体只切换缩放，不触发关闭）。
	OnRequestClose func()
	// OnSetScale 请求调整缩放倍率（滚轮/触控板、捏合、单击/双击图片本体、快捷键 +/-）。
	OnSetScale func(nextScale float32)
	// OnPanDelta 请求累加平移偏移量（放大态拖拽）。
	OnPanDelta func(dx, dy float32)
	// OnResetTransform 请求将缩放与平移复原为 1× 居中态（快捷键 0、单击/双击放大或平移态图片本体）。
	OnResetTransform func()
	// OnStepIndex 请求切换上/下一张图片（快捷键 ←/→，delta 为 -1 或 +1）。
	OnStepIndex func(delta int)
	// OnCloseComplete 在回飞动画结束的同一帧触发：调用方应先恢复源缩略图可见性，再收口收尾状态。
	OnCloseComplete func()
	// OnFlightSettled 在展开飞行落定到 PhaseSettled 时通知宿主同步动画标志。
	OnFlightSettled func()
	// OnSlideSettled 在多图横滑结束时通知宿主同步滑动标志。
	OnSlideSettled func()

	// AnimatingSig 与 SlidingSig 可选由宿主共享，用于在飞行/横滑期临时隐藏静态 ui.Image 避免双影重叠。
	AnimatingSig *ui.Signal[bool]
	SlidingSig   *ui.Signal[bool]
	// LastSource 指向当前主图 ImageSource 缓存，供飞行与关闭回飞帧直接绘制。
	LastSource *ui.ImageSource
	// LastRest 指向当前居中目标矩形缓存，供横滑与回飞起跳使用。
	LastRest *ui.Rect

	// Labels 提供灯箱对话层无障碍名称。
	Labels Labels
	// RenderChrome 在打开态渲染顶栏操作条、缩放条与翻页控件（关闭回飞瞬间立即淡出卸载）。
	RenderChrome func(zoomIn, zoomOut func())
}

// View 挂载 Satin 标杆级单层连续灯箱视图：
// 同一 Overlay 连续承载 Opening / Settled / Resetting / Closing 全部阶段，零层间切换白闪、零 CPU ClipMask。
func View(spec ViewSpec) {
	if spec.Flight == nil || spec.Open == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	winSize := c.Size()
	dprSig := ui.NewSignal[float32](1)
	animSig := spec.AnimatingSig
	if animSig == nil {
		animSig = ui.NewSignal(spec.Flight.Animating())
	}
	slideSig := spec.SlidingSig
	if slideSig == nil {
		slideSig = ui.NewSignal(spec.Slide != nil && spec.Slide.Active)
	}
	mounted := ui.NewMemo(func() bool {
		return spec.Open() || animSig.Get() || spec.Flight.Active()
	})

	ui.Show(mounted, func() {
		buildContinuousOverlay(c, r, winSize, dprSig, animSig, slideSig, spec)
	})
}

func buildContinuousOverlay(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	winSize ui.Reader[ui.Size],
	dprSig *ui.Signal[float32],
	animSig, slideSig *ui.Signal[bool],
	spec ViewSpec,
) {
	key := spec.Key
	if key == "" {
		key = "lightbox"
	}
	readReduced := func() bool { return spec.Reduced != nil && spec.Reduced() }
	readScale := func() float32 {
		if spec.Scale == nil {
			return 1
		}
		if sc := spec.Scale(); sc > 0 {
			return sc
		}
		return 1
	}
	readOffX := func() float32 {
		if spec.OffsetX == nil {
			return 0
		}
		return spec.OffsetX()
	}
	readOffY := func() float32 {
		if spec.OffsetY == nil {
			return 0
		}
		return spec.OffsetY()
	}
	readIdx := func() int {
		if spec.Index == nil {
			return 0
		}
		return spec.Index()
	}

	animX := ui.NewAnimated(ui.Untrack(readOffX), lbPoseSpec)
	animY := ui.NewAnimated(ui.Untrack(readOffY), lbPoseSpec)
	animScale := ui.NewAnimated(ui.Untrack(readScale), lbPoseSpec)
	// instantPose 仅由主线程手势回调置位：触控板捏合、精密滚动与放大拖拽直通 Jump 零滞后，
	// 单击图片本体、离散滚轮与快捷键/按钮仍保持 140ms EaseOutStrong 丝滑补间。
	instantPose := false

	type poseSnap struct {
		x, y, sc float32
		reduced  bool
	}
	ui.Watch(func() poseSnap {
		return poseSnap{x: readOffX(), y: readOffY(), sc: readScale(), reduced: readReduced()}
	}, func(next, prev poseSnap) {
		if next == prev {
			return
		}
		jump := next.reduced || instantPose
		instantPose = false
		if jump {
			animX.Jump(next.x)
			animY.Jump(next.y)
			animScale.Jump(next.sc)
			return
		}
		animX.Animate(next.x, lbPoseSpec)
		animY.Animate(next.y, lbPoseSpec)
		animScale.Animate(next.sc, lbPoseSpec)
	})

	applyAnchoredZoom := func(nextScale, anchorX, anchorY float32, hasAnchor, instant bool) {
		if spec.OnSetScale == nil || spec.Flight.Animating() {
			return
		}
		oldScale := ui.Untrack(readScale)
		oldOffX, oldOffY := ui.Untrack(readOffX), ui.Untrack(readOffY)
		clamped := min(maxZoomScale, max(minZoomScale, nextScale))
		if instant {
			instantPose = true
		}
		spec.OnSetScale(clamped)
		if !hasAnchor || spec.OnPanDelta == nil || spec.LastRest == nil {
			return
		}
		if clamped <= 1.01 {
			// 调用方的 OnSetScale 未必在 1× 以下自动归零偏移，L2 自行确保缩回基准态时居中无残偏。
			curOffX, curOffY := ui.Untrack(readOffX), ui.Untrack(readOffY)
			if math.Abs(float64(curOffX)) > 0.25 || math.Abs(float64(curOffY)) > 0.25 {
				if instant {
					instantPose = true
				}
				spec.OnPanDelta(-curOffX, -curOffY)
			}
			return
		}
		newOffX, newOffY := anchoredZoomOffset(*spec.LastRest, oldScale, clamped, oldOffX, oldOffY, anchorX, anchorY)
		dx, dy := newOffX-oldOffX, newOffY-oldOffY
		if math.Abs(float64(dx)) > 0.25 || math.Abs(float64(dy)) > 0.25 {
			if instant {
				instantPose = true
			}
			spec.OnPanDelta(dx, dy)
		}
	}
	panInstant := func(dx, dy float32) {
		if spec.OnPanDelta == nil || spec.Flight.Animating() {
			return
		}
		instantPose = true
		spec.OnPanDelta(dx, dy)
	}

	closeReq := func() {
		if spec.OnRequestClose != nil {
			spec.OnRequestClose()
		}
	}
	zoomIn := func() {
		if spec.OnSetScale != nil {
			spec.OnSetScale(ui.Untrack(readScale) * 1.25)
		}
	}
	zoomOut := func() {
		if spec.OnSetScale != nil {
			spec.OnSetScale(ui.Untrack(readScale) / 1.25)
		}
	}
	resetTx := func() {
		if spec.OnResetTransform != nil {
			spec.OnResetTransform()
		}
	}
	stepIdx := func(delta int) {
		if spec.OnStepIndex != nil {
			spec.OnStepIndex(delta)
		}
	}

	isOpen := spec.Open

	// 1. 常驻连续画布 Overlay（永不挂 Modal，始终 IgnoreInput + AccessHidden）：
	//    全程连续绘制暗幕与 Opening / Resetting / Closing / Sliding 飞行图片，
	//    不随 open→closing 卸载重建，保证视觉 0 帧白闪且退场期绝不阻断底层交互！
	ui.Overlay(func() {
		canvasRoot := ui.Box().Key(key + "-canvas-root").Style(lbFullAbs).IgnoreInput(true).AccessHidden(true)
		canvasRoot.Children(func() {
			buildContinuousFlightCanvas(c, r, dprSig, animSig, slideSig, spec)
		})
	})

	// 2. 打开态专属 Modal 交互 Overlay：承载键盘焦点作用域、暗幕点击热区、舞台手势与毛玻璃工具条；
	//    关闭触发当帧即刻卸载 Modal，确保回正/回飞期间底层页面立即可点击、无障碍树瞬间恢复。
	ui.Show(isOpen, func() {
		ui.Overlay(func() {
			dlg := ui.Box().Key(key + "-dialog").Style(lbFullAbs).Role(ui.RoleDialog).Modal()
			if spec.Labels.DialogLabel != nil {
				dlg.Label(spec.Labels.DialogLabel)
			}
			dlg.OverlayShortcut(0, ui.KeyEscape, closeReq)
			for _, mod := range []ui.Modifiers{0, ui.Cmd} {
				dlg.OverlayShortcut(mod, ui.KeyEqual, zoomIn)
				dlg.OverlayShortcut(mod, ui.KeyMinus, zoomOut)
				dlg.OverlayShortcut(mod, ui.Key0, resetTx)
			}
			dlg.OverlayShortcut(0, ui.KeyLeft, func() { stepIdx(-1) })
			dlg.OverlayShortcut(0, ui.KeyRight, func() { stepIdx(1) })
			// 滚轮与触控板捏合绑定在全屏 dlg 上：指针位于图片四周暗幕或缩小时仍全程可缩放，
			// 且始终消费滚动事件避免穿透到底层对话流。
			dlg.OnScroll(func(ev ui.ScrollEvent) bool {
				if factor, ok := scrollZoomFactor(ev); ok {
					applyAnchoredZoom(ui.Untrack(readScale)*factor, ev.X, ev.Y, true, ev.Precise)
				}
				return true
			})
			dlg.OnPinch(func(ev ui.Pinch) {
				if ev.Scale <= 0 {
					return
				}
				factor := min(float32(2), max(float32(0.5), ev.Scale))
				applyAnchoredZoom(ui.Untrack(readScale)*factor, ev.X, ev.Y, true, true)
			})
			dlg.Children(func() {
				// 透明点击接收层承载暗幕空白区点击关闭（暗幕像素由连续画布层同步绘制，零断层）。
				hitBg := ui.Box().Key(key + "-backdrop-hit").Style(lbFullAbs)
				hitBg.OnClick(closeReq)

				buildLightboxStage(
					c, r, winSize, dprSig, animSig, slideSig,
					animX, animY, animScale,
					readIdx, readScale, readOffX, readOffY,
					spec, resetTx, applyAnchoredZoom, panInstant,
				)
				if spec.RenderChrome != nil {
					spec.RenderChrome(zoomIn, zoomOut)
				}
			})
		})
	})
}

func buildLightboxStage(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	winSize ui.Reader[ui.Size],
	dprSig *ui.Signal[float32],
	animSig, slideSig *ui.Signal[bool],
	animX, animY, animScale *ui.Animated,
	readIdx func() int,
	readScale, readOffX, readOffY func() float32,
	spec ViewSpec,
	resetTx func(),
	applyAnchoredZoom func(nextScale, anchorX, anchorY float32, hasAnchor, instant bool),
	panInstant func(dx, dy float32),
) {
	controlCursor := theme.ControlCursor()
	key := spec.Key
	if key == "" {
		key = "lightbox"
	}
	maxWFn := func() s.Length { return s.Px(max(float32(200), winSize.Get().Width-120)) }
	maxHFn := func() s.Length { return s.Px(max(float32(200), winSize.Get().Height-140)) }

	ui.Box().Key(key+"-stage-wrap").Style(
		lbFullAbs, s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
	).PassThrough(true).Children(func() {
		// 严禁在带 LivePose Scale 的节点上挂 Overflow(Clip)+Radius，避免触发 CPU ClipMask。
		stage := ui.Box().Key(key+"-stage").Style(
			s.MaxWidth(maxWFn), s.MaxHeight(maxHFn),
			s.Cursor(func() s.CursorShape {
				if readScale() > 1.01 {
					return s.CursorGrab
				}
				return controlCursor()
			}),
			ui.LivePose(ui.AnimatedPose{X: animX, Y: animY, Scale: animScale}),
		)
		stage.Draw(func(_ *ui.Painter, rect ui.Rect) {
			if spec.LastRest != nil {
				*spec.LastRest = rect
			}
			if spec.OnRestRectUpdated != nil {
				spec.OnRestRectUpdated(rect)
			}
			if spec.Flight.Phase == PhaseOpening {
				spec.Flight.SetTarget(rect, r.Peek().RCard)
			}
		})
		bindLightboxStagePointer(stage, readScale, readOffX, readOffY, spec, resetTx, applyAnchoredZoom, panInstant)
		stage.Children(func() {
			buildLightboxStageMedia(c, r, winSize, dprSig, animSig, slideSig, readIdx, maxWFn, maxHFn, spec)
		})
	})
}

func bindLightboxStagePointer(
	stage ui.Element,
	readScale, readOffX, readOffY func() float32,
	spec ViewSpec,
	resetTx func(),
	applyAnchoredZoom func(nextScale, anchorX, anchorY float32, hasAnchor, instant bool),
	panInstant func(dx, dy float32),
) {
	var pressing, dragging, dragged bool
	var downX, downY, lastX, lastY float32
	stage.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 || spec.Flight.Animating() {
				return
			}
			if ev.Clicks >= 2 {
				// 双击的第二击仅清拖拽态：单击缩放/回正已在第一击 release 完成，
				// 若第二击 release 再触发切换会相互抵消；双击净效果与单击切换一致。
				pressing, dragging, dragged = false, false, false
				return
			}
			pressing, dragged = true, false
			downX, downY = ev.Window.X, ev.Window.Y
			lastX, lastY = ev.Window.X, ev.Window.Y
			dragging = ui.Untrack(readScale) > 1.01
		case ui.PointerMove:
			if !pressing {
				return
			}
			if !dragged {
				dx, dy := ev.Window.X-downX, ev.Window.Y-downY
				if dx*dx+dy*dy >= dragThresholdPx*dragThresholdPx {
					dragged = true
				}
			}
			if dragging {
				dx, dy := ev.Window.X-lastX, ev.Window.Y-lastY
				lastX, lastY = ev.Window.X, ev.Window.Y
				if dx != 0 || dy != 0 {
					panInstant(dx, dy)
				}
			}
		case ui.PointerRelease:
			wasPress, wasDragged := pressing, dragged
			pressing, dragging, dragged = false, false, false
			if !wasPress || wasDragged || spec.Flight.Animating() {
				return
			}
			// 单击图片本体切换缩放：1× 居中态以点击位置为焦点放大到 2×，放大或平移态回正 1× 居中；
			// 关闭仅由单击暗幕、Esc 或顶栏关闭按钮触发（单击图片不再关闭）。
			if IsTransformed(ui.Untrack(readScale), ui.Untrack(readOffX), ui.Untrack(readOffY)) {
				resetTx()
				return
			}
			applyAnchoredZoom(2.0, ev.Window.X, ev.Window.Y, true, false)
		case ui.PointerCancel:
			pressing, dragging, dragged = false, false, false
		}
	})
}

func buildLightboxStageMedia(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	winSize ui.Reader[ui.Size],
	dprSig *ui.Signal[float32],
	animSig, slideSig *ui.Signal[bool],
	readIdx func() int,
	maxWFn, maxHFn func() s.Length,
	spec ViewSpec,
) {
	type stageKey struct {
		rev             [2]uint64
		idx             int
		dpr, winW, winH float32
	}
	ui.DynamicOn(func() stageKey {
		var rev [2]uint64
		if spec.RenderRevision != nil {
			rev = spec.RenderRevision()
		}
		ws := winSize.Get()
		return stageKey{
			rev:  rev,
			idx:  readIdx(),
			dpr:  dprSig.Get(),
			winW: ws.Width,
			winH: ws.Height,
		}
	}, func(k stageKey) {
		if spec.ResolveSource == nil {
			return
		}
		var source ui.ImageSource
		var loading bool
		var title string
		ui.Untrack(func() struct{} {
			source, loading, title = spec.ResolveSource(k.idx)
			return struct{}{}
		})
		if source != nil {
			maxW, maxH := max(float32(200), k.winW-120), max(float32(200), k.winH-140)
			pxW, pxH, isVec := SourceIntrinsicSize(source)
			dispW, dispH, fit := ComputeDisplaySize(pxW, pxH, isVec, k.dpr, maxW, maxH)
			// 因为画布 Overlay 先于舞台绘制，构建期先写入新图居中矩形，避免切图首帧沿用旧图 LastRest 裁切新图。
			syncResolvedMediaCache(spec, source, centeredRestRect(k.winW, k.winH, dispW, dispH))
			if spec.OnFitScaleChanged != nil {
				f := fit
				c.Post(func() { spec.OnFitScaleChanged(f) })
			}
			boxAttr := s.Of(s.MaxWidth(maxWFn), s.MaxHeight(maxHFn))
			if dispW > 0 && dispH > 0 {
				boxAttr = s.Of(s.Width(s.Px(dispW)), s.Height(s.Px(dispH)))
			}
			ui.Box().Style(boxAttr).Children(func() {
				ui.Show(func() bool { return !animSig.Get() && !slideSig.Get() }, func() {
					ui.Image(func() ui.ImageSource { return source }).Fit(ui.Contain).Style(
						s.Width(s.Fill), s.Height(s.Fill),
						s.Radius(func() float32 { return r.Get().RCard }),
					)
				})
			})
			return
		}
		syncResolvedMediaCache(spec, nil, ui.Rect{})
		if spec.FallbackView != nil {
			spec.FallbackView(loading, title)
		}
	})
}

func buildContinuousFlightCanvas(
	c *ui.Context,
	r ui.Reader[theme.Palette],
	dprSig *ui.Signal[float32],
	animSig, slideSig *ui.Signal[bool],
	spec ViewSpec,
) {
	key := spec.Key
	if key == "" {
		key = "lightbox"
	}
	var lastDPR float32 = 1

	// 暗幕底层（ZIndex -1）：全程连续绘制背景遮罩，不因 open→closing 切换闪断。
	backdrop := ui.Box().Key(key+"-scrim-canvas").Style(lbFullAbs, s.ZIndex(-1)).IgnoreInput(true).AccessHidden(true)
	backdrop.Draw(func(painter *ui.Painter, rect ui.Rect) {
		if sc := painter.Scale(); sc > 0 && math.Abs(float64(sc-lastDPR)) > 0.01 {
			lastDPR = sc
			c.Post(func() { dprSig.Set(sc) })
		}
		alpha, moving := spec.Flight.BackdropAlpha(painter.Now())
		if moving {
			painter.AnimationFrame()
		}
		if alpha > flightEpsilon {
			painter.Fill(rect, s.RGBA(0, 0, 0, 0.72*alpha), 0)
		}
	})

	// 飞行与横滑顶层画布（ZIndex 2）：仅在飞行/回正/回飞或横滑期间逐帧纯 GPU 绘制图片，落地同帧收口零白闪。
	showMotionCanvas := ui.NewMemo(func() bool { return animSig.Get() || slideSig.Get() })
	ui.Show(showMotionCanvas, func() {
		canvas := ui.Box().Key(key+"-flight-canvas").Style(lbFullAbs, s.ZIndex(2)).IgnoreInput(true).AccessHidden(true)
		canvas.Draw(func(painter *ui.Painter, _ ui.Rect) {
			now := painter.Now()
			if spec.Flight.Animating() {
				pose, _, moving, finishedClose, ok := spec.Flight.Sample(now)
				if moving {
					painter.AnimationFrame()
				}
				if ok && spec.LastSource != nil && *spec.LastSource != nil {
					PaintPoseImage(painter, *spec.LastSource, pose)
				}
				if finishedClose {
					// 回飞落地后经 c.Post 同帧先恢复源缩略图可见性，再卸载灯箱浮层（严守 Draw 零 Signal.Set 红线且杜绝白闪）。
					c.Post(func() {
						if spec.OnCloseComplete != nil {
							spec.OnCloseComplete()
						}
						if !spec.Flight.Animating() {
							animSig.Set(false)
						}
					})
				} else if !moving && spec.Flight.Phase == PhaseSettled {
					c.Post(func() {
						if !spec.Flight.Animating() {
							animSig.Set(false)
							if spec.OnFlightSettled != nil {
								spec.OnFlightSettled()
							}
						}
					})
				}
				return
			}
			if spec.Slide != nil && spec.Slide.Active {
				partDX, enterDX, moving := spec.Slide.SampleOffsets(now)
				if moving {
					painter.AnimationFrame()
				} else {
					spec.Slide.Reset()
					c.Post(func() {
						slideSig.Set(false)
						if spec.OnSlideSettled != nil {
							spec.OnSlideSettled()
						}
					})
				}
				if spec.Slide.PartingSource != nil {
					pr := spec.Slide.PartingStart
					pr.X += partDX
					PaintPoseImage(painter, spec.Slide.PartingSource, motion.FlightPose{
						Rect: toFlightRect(pr), Radius: spec.Slide.PartingRadius, Opacity: 1,
					})
				}
				if spec.LastSource != nil && *spec.LastSource != nil && spec.LastRest != nil && spec.LastRest.W > 0 && spec.LastRest.H > 0 {
					er := *spec.LastRest
					er.X += enterDX
					PaintPoseImage(painter, *spec.LastSource, motion.FlightPose{
						Rect: toFlightRect(er), Radius: r.Peek().RCard, Opacity: 1,
					})
				}
			}
		})
	})
}
