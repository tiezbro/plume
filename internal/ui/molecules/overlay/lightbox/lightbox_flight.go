// Package lightbox 提供对标 Satin lightbox.js 的 L2 通用图片灯箱分子：
// 单层连续状态机（Opening 320ms SatinOpen / Resetting 220ms SatinInOut / Closing 260ms SatinBack）、
// 单击图片本体切换缩放（1×→2×、放大/平移态回正 1×）、单击暗幕原位回飞关闭、中途折返、滚动裁切 seenPart 还原与纯 GPU 零白闪渲染。
//
// 本文件实现零 UI 副作用的单层连续飞行状态机、多图横滑状态机与纯 GPU 解析圆角裁切绘制原语。
package lightbox

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

const (
	fallbackEnterDuration = 240 * time.Millisecond
	fallbackExitDuration  = 200 * time.Millisecond
	fallbackEnterScale    = float32(0.94)
	fallbackExitScale     = float32(0.96)
	slideDuration         = 300 * time.Millisecond
	slideGap              = float32(48)
	flightEpsilon         = float32(0.001)
)

// Phase 描述单层连续灯箱状态机的六个生命周期阶段。
type Phase uint8

const (
	PhaseIdle      Phase = iota // 空闲未打开
	PhaseOpening                // 原位可见区 320ms SatinOpen 展开中
	PhaseSettled                // 居中稳定预览/缩放/平移态
	PhaseResetting              // 放大/平移态关闭前 220ms SatinInOut 平滑回正至 1×
	PhaseClosing                // 260ms SatinBack 原位回飞（或无源图时 200ms EaseIn 轻缩淡出）
)

// Origin 描述源缩略图在窗口局部坐标系下的几何外框、圆角与祖先滚动容器可见裁切距离。
type Origin struct {
	Rect   ui.Rect
	Clip   motion.FlightClip
	Radius float32
}

// Valid 报告源矩形是否具有正宽高且未被滚动容器完全裁切。
func (o Origin) Valid() bool {
	if o.Rect.W <= 0 || o.Rect.H <= 0 {
		return false
	}
	visW := o.Rect.W - o.Clip.Left - o.Clip.Right
	visH := o.Rect.H - o.Clip.Top - o.Clip.Bottom
	return visW > 4 && visH > 4
}

func toFlightRect(r ui.Rect) motion.FlightRect {
	return motion.FlightRect{X: r.X, Y: r.Y, W: r.W, H: r.H}
}

func fromFlightRect(r motion.FlightRect) ui.Rect {
	return ui.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H}
}

func scaleFlightRect(r motion.FlightRect, factor float32) motion.FlightRect {
	w, h := r.W*factor, r.H*factor
	return motion.FlightRect{
		X: r.X + (r.W-w)*0.5,
		Y: r.Y + (r.H-h)*0.5,
		W: w,
		H: h,
	}
}

func clamp01(v float32) float32 {
	return min(float32(1), max(float32(0), v))
}

// TransformedPose 计算灯箱处于给定缩放和平移时图片当前在屏幕上的可视姿态。
func TransformedPose(rest ui.Rect, radius, scale, offX, offY float32) motion.FlightPose {
	if scale <= 0 {
		scale = 1
	}
	cx := rest.X + rest.W*0.5 + offX
	cy := rest.Y + rest.H*0.5 + offY
	w, h := rest.W*scale, rest.H*scale
	return motion.FlightPose{
		Rect:    motion.FlightRect{X: cx - w*0.5, Y: cy - h*0.5, W: w, H: h},
		Radius:  radius * scale,
		Opacity: 1,
	}
}

// IsTransformed 报告当前缩放/平移状态是否偏离 1× 居中基准态。
func IsTransformed(scale, offX, offY float32) bool {
	if scale <= 0 {
		scale = 1
	}
	return math.Abs(float64(scale-1)) > 0.01 || math.Abs(float64(offX)) > 1 || math.Abs(float64(offY)) > 1
}

// FlightController 持有单张图片在展开、回正、原位回飞与中途折返期间的全部连续状态。
// 调用方无需在飞行层、静止层与关闭层之间定时切换，彻底消除交接白闪。
type FlightController struct {
	Phase Phase

	fromPose motion.FlightPose
	toPose   motion.FlightPose
	restPose motion.FlightPose

	closeTarget Origin
	fadeOnly    bool

	startAt      time.Time
	startPending bool
	duration     time.Duration

	backdropStart float32
	backdropDur   time.Duration
	backdropAt    time.Time
	backdropOpen  bool
}

// StartOpen 启动 320ms SatinOpen 原位展开；首帧延后定锚以吸收布局/解码开销；reduced 为 true 时单帧落定。
func (fc *FlightController) StartOpen(now time.Time, origin Origin, reduced bool) {
	if reduced {
		*fc = FlightController{
			Phase:         PhaseSettled,
			backdropStart: 1,
			backdropOpen:  true,
		}
		return
	}
	fadeOnly := !origin.Valid()
	dur := motion.DurationLightboxOpen
	if fadeOnly {
		dur = fallbackEnterDuration
	}
	*fc = FlightController{
		Phase: PhaseOpening,
		fromPose: motion.FlightPose{
			Rect:    toFlightRect(origin.Rect),
			Radius:  origin.Radius,
			Clip:    origin.Clip,
			Opacity: 1,
		},
		fadeOnly:      fadeOnly,
		startAt:       now,
		startPending:  true,
		duration:      dur,
		backdropStart: 0,
		backdropDur:   motion.DurationLightboxBackdrop,
		backdropAt:    now,
		backdropOpen:  true,
	}
}

// SetTarget 在展开阶段登记由真实舞台布局测得的 1× 居中目标矩形与圆角。
func (fc *FlightController) SetTarget(rest ui.Rect, radius float32) {
	if rest.W <= 0 || rest.H <= 0 {
		return
	}
	target := motion.FlightPose{Rect: toFlightRect(rest), Radius: radius, Opacity: 1}
	fc.restPose = target
	if fc.Phase == PhaseOpening {
		fc.toPose = target
		if fc.fadeOnly {
			fc.fromPose = motion.FlightPose{
				Rect:    scaleFlightRect(target.Rect, fallbackEnterScale),
				Radius:  radius * fallbackEnterScale,
				Opacity: 0,
			}
		}
	}
}

// Settle 将进行中的展开飞行直接收口到稳态（如多图横滑切换时调用）。
func (fc *FlightController) Settle() {
	if fc.Phase == PhaseOpening {
		fc.Phase = PhaseSettled
		fc.startPending = false
		fc.duration = 0
		fc.backdropStart = 1
		fc.backdropDur = 0
		fc.backdropOpen = true
	}
}

// Reset 彻底复位状态机至空闲态。
func (fc *FlightController) Reset() {
	*fc = FlightController{}
}

// Active 报告灯箱是否处于任何非空闲阶段（含展开、稳态、回正与回飞）。
func (fc *FlightController) Active() bool {
	return fc.Phase != PhaseIdle
}

// Animating 报告是否处于连续飞行/回正动画期（此时由单一连续绘制层渲染图片）。
func (fc *FlightController) Animating() bool {
	return fc.Phase == PhaseOpening || fc.Phase == PhaseResetting || fc.Phase == PhaseClosing
}

// StartClose 触发优雅关闭：
//   - reduced 时单帧归零；
//   - Opening 中途折返：直接从当前实时插值姿态原地反向飞回 latestOrigin，零跳回起点；
//   - Settled 且放大/平移态：先 220ms SatinInOut 平滑回正至 1×，到点同帧无缝衔接 260ms SatinBack 回飞；
//   - Settled 且 1× 居中态：直接 260ms SatinBack 原位回飞（无有效源矩形则 200ms EaseIn 轻缩淡出）。
func (fc *FlightController) StartClose(
	now time.Time,
	rest ui.Rect,
	restRadius, scale, offX, offY float32,
	latestOrigin Origin,
	reduced bool,
) {
	if reduced {
		fc.Reset()
		return
	}
	if fc.Phase == PhaseResetting || fc.Phase == PhaseClosing {
		return
	}
	// 1. 展开中途折返：采集此刻真实视觉姿态与暗幕透明度，立刻反向回飞。
	if fc.Phase == PhaseOpening {
		curPose, bgAlpha, _, _, ok := fc.Sample(now)
		if !ok || !curPose.Rect.Valid() {
			fc.Reset()
			return
		}
		fc.enterClosing(now, curPose, bgAlpha, latestOrigin)
		return
	}
	if rest.W <= 0 || rest.H <= 0 {
		if fc.restPose.Rect.Valid() {
			rest = fromFlightRect(fc.restPose.Rect)
			if restRadius <= 0 {
				restRadius = fc.restPose.Radius
			}
		} else {
			fc.Reset()
			return
		}
	}
	restPose := motion.FlightPose{Rect: toFlightRect(rest), Radius: restRadius, Opacity: 1}
	fc.restPose = restPose

	// 2. 放大或平移态关闭：先 220ms SatinInOut 平滑回正到 1×，再无缝转 260ms SatinBack 原位回飞。
	if IsTransformed(scale, offX, offY) {
		fc.Phase = PhaseResetting
		fc.fromPose = TransformedPose(rest, restRadius, scale, offX, offY)
		fc.toPose = restPose
		fc.closeTarget = latestOrigin
		fc.fadeOnly = !latestOrigin.Valid()
		fc.startAt = now
		fc.startPending = false
		fc.duration = motion.DurationLightboxReset
		fc.backdropStart = 1
		fc.backdropAt = now
		fc.backdropDur = motion.DurationLightboxReset + motion.DurationLightboxBack
		fc.backdropOpen = false
		return
	}

	// 3. 1× 居中态关闭：直接 260ms SatinBack 原位回飞（或无源图时 200ms 轻缩淡出）。
	fc.enterClosing(now, restPose, 1, latestOrigin)
}

func (fc *FlightController) enterClosing(now time.Time, fromPose motion.FlightPose, bgAlpha float32, target Origin) {
	fadeOnly := !target.Valid()
	fc.Phase = PhaseClosing
	fc.fromPose = fromPose
	fc.closeTarget = target
	fc.fadeOnly = fadeOnly
	fc.startAt = now
	fc.startPending = false
	if fadeOnly {
		fc.duration = fallbackExitDuration
		fc.toPose = motion.FlightPose{
			Rect:    scaleFlightRect(fromPose.Rect, fallbackExitScale),
			Radius:  fromPose.Radius * fallbackExitScale,
			Opacity: 0,
		}
	} else {
		fc.duration = motion.DurationLightboxBack
		fc.toPose = motion.FlightPose{
			Rect:    toFlightRect(target.Rect),
			Radius:  target.Radius,
			Clip:    target.Clip,
			Opacity: 1,
		}
	}
	fc.backdropStart = clamp01(bgAlpha)
	fc.backdropAt = now
	fc.backdropDur = motion.DurationLightboxBackdrop
	if fadeOnly {
		fc.backdropDur = fallbackExitDuration
	}
	fc.backdropOpen = false
}

func (fc *FlightController) elapsed(now time.Time) time.Duration {
	if fc.duration <= 0 {
		return 0
	}
	if fc.startPending && now.After(fc.startAt) {
		fc.startAt = now
		fc.backdropAt = now
		fc.startPending = false
	}
	if !now.After(fc.startAt) {
		return 0
	}
	return now.Sub(fc.startAt)
}

// BackdropAlpha 返回时刻 now 对应的暗幕不透明度 [0, 1] 及是否仍在渐变。
func (fc *FlightController) BackdropAlpha(now time.Time) (float32, bool) {
	switch fc.Phase {
	case PhaseIdle:
		return 0, false
	case PhaseSettled:
		return 1, false
	}
	if fc.startPending && !now.After(fc.startAt) {
		return fc.backdropStart, true
	}
	if fc.backdropDur <= 0 {
		if fc.backdropOpen {
			return 1, false
		}
		return 0, false
	}
	if !now.After(fc.backdropAt) {
		return fc.backdropStart, true
	}
	el := now.Sub(fc.backdropAt)
	if el >= fc.backdropDur {
		if fc.backdropOpen {
			return 1, false
		}
		return 0, false
	}
	u := clamp01(float32(el.Seconds() / fc.backdropDur.Seconds()))
	if fc.backdropOpen {
		k := clamp01(motion.EaseOut(u))
		return fc.backdropStart + (1-fc.backdropStart)*k, true
	}
	k := clamp01(motion.SatinBack(u))
	return fc.backdropStart * (1 - k), true
}

// Sample 在时刻 now 推进并采样连续飞行状态机，返回：
//   - pose: 当前应绘制的图片姿态（矩形、圆角、四边裁切与不透明度）
//   - bgAlpha: 当前暗幕透明度
//   - moving: 是否仍需继续驱动下一帧
//   - finishedClose: 是否恰在此帧完成回飞关闭（调用方须同帧恢复源缩略图可见再卸载浮层，零白闪）
//   - ok: pose 是否可绘制
func (fc *FlightController) Sample(now time.Time) (
	pose motion.FlightPose, bgAlpha float32, moving, finishedClose, ok bool,
) {
	if fc == nil || fc.Phase == PhaseIdle {
		return motion.FlightPose{}, 0, false, false, false
	}
	if fc.Phase == PhaseSettled {
		return fc.restPose, 1, false, false, fc.restPose.Rect.Valid()
	}

	el := fc.elapsed(now)
	bgAlpha, bgMoving := fc.BackdropAlpha(now)

	switch fc.Phase {
	case PhaseOpening:
		if !fc.toPose.Rect.Valid() {
			return motion.FlightPose{}, bgAlpha, true, false, false
		}
		if el >= fc.duration {
			fc.Phase = PhaseSettled
			fc.backdropStart = 1
			fc.backdropDur = 0
			return fc.toPose, 1, false, false, true
		}
		u := clamp01(float32(el.Seconds() / fc.duration.Seconds()))
		k := clamp01(motion.SatinOpen(u))
		return motion.InterpolateFlightPose(fc.fromPose, fc.toPose, k), bgAlpha, true, false, true

	case PhaseResetting:
		if el >= fc.duration {
			// 220ms 回正到点：同帧无缝转入 260ms SatinBack 原位回飞，零断帧！
			fc.enterClosing(now, fc.toPose, bgAlpha, fc.closeTarget)
			return fc.fromPose, bgAlpha, true, false, fc.fromPose.Rect.Valid()
		}
		u := clamp01(float32(el.Seconds() / fc.duration.Seconds()))
		k := clamp01(motion.SatinInOut(u))
		return motion.InterpolateFlightPose(fc.fromPose, fc.toPose, k), bgAlpha, true, false, true

	case PhaseClosing:
		if !fc.fromPose.Rect.Valid() {
			fc.Reset()
			return motion.FlightPose{}, 0, false, true, false
		}
		if el >= fc.duration {
			endPose := fc.toPose
			fc.Reset()
			return endPose, 0, false, true, !fc.fadeOnly && endPose.Rect.Valid()
		}
		u := clamp01(float32(el.Seconds() / fc.duration.Seconds()))
		ease := motion.SatinBack
		if fc.fadeOnly {
			ease = motion.EaseIn
		}
		k := clamp01(ease(u))
		return motion.InterpolateFlightPose(fc.fromPose, fc.toPose, k), bgAlpha, true || bgMoving, false, true
	}
	return motion.FlightPose{}, bgAlpha, bgMoving, false, false
}

// SlideTrack 驱动多图灯箱切图时的 300ms SatinOpen 同屏水平滑动过渡。
type SlideTrack struct {
	Active        bool
	Delta         int
	ViewportW     float32
	Distance      float32
	StartAt       time.Time
	StartPending  bool
	Duration      time.Duration
	PartingSource ui.ImageSource
	PartingStart  ui.Rect
	PartingRadius float32
}

// slideExitDistance 计算将离场图按方向完全移出视口边缘所需的最小位移（含防贴边间距）。
func slideExitDistance(viewportW float32, parting ui.Rect, dir int) float32 {
	needExit := parting.X + parting.W
	if dir < 0 {
		needExit = viewportW - parting.X
	}
	return max(parting.W, needExit) + slideGap
}

// slideEnterDistance 计算让进场图在 k=0 时从视口边缘外起滑所需的最小位移（含防贴边间距）。
func slideEnterDistance(viewportW float32, entering ui.Rect, dir int) float32 {
	if entering.W <= 0 || viewportW <= 0 {
		return 0
	}
	needEnter := viewportW - entering.X
	if dir < 0 {
		needEnter = entering.X + entering.W
	}
	return needEnter + slideGap
}

// EnsureEntering 在滑行首帧尚未起跑（StartPending）前按进场图居中矩形补齐步距，
// 确保宽图接窄图时 k=0 从视口外平滑入场且与离场图全程零重叠。
func (st *SlideTrack) EnsureEntering(entering ui.Rect) {
	if st == nil || !st.Active || !st.StartPending {
		return
	}
	if need := slideEnterDistance(st.ViewportW, entering, st.Delta); need > st.Distance {
		st.Distance = need
	}
}

// PartingRectAt 计算在时刻 now 发起新一轮切图时当前图片的真实起滑矩形（兼容滑行中途连点与放大平移态）。
func (st *SlideTrack) PartingRectAt(now time.Time, rest ui.Rect, radius, scale, offX, offY float32) ui.Rect {
	if st != nil && st.Active {
		_, enterDX, _ := st.SampleOffsets(now)
		rest.X += enterDX
		return rest
	}
	if IsTransformed(scale, offX, offY) {
		p := TransformedPose(rest, radius, scale, offX, offY)
		return ui.Rect{X: p.Rect.X, Y: p.Rect.Y, W: p.Rect.W, H: p.Rect.H}
	}
	return rest
}

// Start 启动一次同屏横滑切图：按视口宽度与离场图几何计算可完全出屏的步距，reduced 为 true 时跳过动画。
func (st *SlideTrack) Start(
	now time.Time, delta int, viewportW float32,
	partingSrc ui.ImageSource, partingStart ui.Rect, partingRadius float32, reduced bool,
) {
	if reduced || delta == 0 || viewportW <= 0 || partingSrc == nil || partingStart.W <= 0 || partingStart.H <= 0 {
		st.Reset()
		return
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	*st = SlideTrack{
		Active:        true,
		Delta:         dir,
		ViewportW:     viewportW,
		Distance:      slideExitDistance(viewportW, partingStart, dir),
		StartAt:       now,
		StartPending:  true,
		Duration:      slideDuration,
		PartingSource: partingSrc,
		PartingStart:  partingStart,
		PartingRadius: partingRadius,
	}
}

// Reset 清除横滑状态并释放离场图引用。
func (st *SlideTrack) Reset() { *st = SlideTrack{} }

// SampleOffsets 返回离场图与进场图在时刻 now 的水平偏移量以及是否仍在滑动。
func (st *SlideTrack) SampleOffsets(now time.Time) (partingDX, enteringDX float32, moving bool) {
	if st == nil || !st.Active || st.Duration <= 0 {
		return 0, 0, false
	}
	if st.StartPending && now.After(st.StartAt) {
		st.StartAt = now
		st.StartPending = false
	}
	if !now.After(st.StartAt) {
		return 0, float32(st.Delta) * st.Distance, true
	}
	el := now.Sub(st.StartAt)
	if el >= st.Duration {
		return -float32(st.Delta) * st.Distance, 0, false
	}
	u := clamp01(float32(el.Seconds() / st.Duration.Seconds()))
	k := clamp01(motion.SatinOpen(u))
	dir := float32(st.Delta)
	return -dir * st.Distance * k, dir * st.Distance * (1 - k), true
}

// CoverCropRect 计算将 bmpW×bmpH 位图以 Cover 模式填满 dstW×dstH 时的源像素裁切区域。
func CoverCropRect(bmpW, bmpH int, dstW, dstH float32) ui.Rect {
	if bmpW <= 0 || bmpH <= 0 || dstW <= 0 || dstH <= 0 {
		return ui.Rect{}
	}
	fw, fh := float32(bmpW), float32(bmpH)
	if fw/fh > dstW/dstH {
		cropW := fh * (dstW / dstH)
		return ui.Rect{X: (fw - cropW) / 2, Y: 0, W: cropW, H: fh}
	}
	cropH := fw / (dstW / dstH)
	return ui.Rect{X: 0, Y: (fh - cropH) / 2, W: fw, H: cropH}
}

// PaintPoseImage 以零 Transform 的纯 GPU 解析圆角裁切绘制飞行中的图片，
// 同时支持 seenPart 四边裁切（外层裁切框为可见交集，内部原图按完整 Rect 排版不畸变拉伸），彻底杜绝 CPU ClipMask。
func PaintPoseImage(p *ui.Painter, src ui.ImageSource, pose motion.FlightPose) {
	if p == nil || src == nil || !pose.Rect.Valid() || pose.Opacity <= flightEpsilon {
		return
	}
	fullRect := fromFlightRect(pose.Rect)
	clipRect := ui.Rect{
		X: fullRect.X + pose.Clip.Left,
		Y: fullRect.Y + pose.Clip.Top,
		W: fullRect.W - pose.Clip.Left - pose.Clip.Right,
		H: fullRect.H - pose.Clip.Top - pose.Clip.Bottom,
	}
	if clipRect.W <= 0.5 || clipRect.H <= 0.5 {
		return
	}
	alpha := clamp01(pose.Opacity)
	p.Clip(clipRect, max(float32(0), pose.Radius), func() {
		if bmp, ok := src.(*ui.Bitmap); ok && bmp != nil {
			bw, bh := bmp.Size()
			if bw <= 0 || bh <= 0 {
				return
			}
			var opts ui.ImageOptions
			if alpha < 1-flightEpsilon {
				opts.Tint = s.RGBA(255, 255, 255, alpha)
			}
			p.ImageRegion(bmp, CoverCropRect(bw, bh, fullRect.W, fullRect.H), fullRect, opts)
			return
		}
		p.Image(src, fullRect, ui.Cover)
	})
}
