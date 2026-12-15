// scale_fade.go 提供纯 GPU 离屏缩放淡入淡出效果，
// 以及对齐旧版 Plume overlay.css 的对话框标准时长、缓动曲线与通用遮罩/入场缩放原语。
package theme

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
)

const (
	// DialogEnterDuration 对齐旧 Plume theme.css 的 --plume-t-base（200ms）。
	DialogEnterDuration = 200 * time.Millisecond
	// DialogExitDuration 在 150ms 内配合柔和减速曲线完成自然消散收尾，避免倒数第 2 帧残余过高。
	DialogExitDuration = 150 * time.Millisecond
	// CardEnterDuration 对齐环境卡片等紧凑浮层的快速入场时长（150ms）。
	CardEnterDuration = 150 * time.Millisecond
	// CardExitDuration 对齐环境卡片等紧凑浮层的快速退场时长（120ms）。
	CardExitDuration = 120 * time.Millisecond
	// DialogStartScale 对齐旧 Plume overlay.css 的 scale(0.98)：只缩 2%，读起来像在原地长出来。
	DialogStartScale float32 = 0.98
	// dialogEffectEpsilon 用于判定弹窗淡入/淡出透明度是否已收敛到不可见或满不透明。
	dialogEffectEpsilon float32 = 0.001
	// dialogEnterFirstFrameLead 为入场首帧预置半帧（8ms）轻柔起步，
	// 消除点击后首帧仍停在 cur=0 白顿一帧的延迟感，同时将首帧浓度克制在 ~0.11（<0.15 无硬弹）。
	dialogEnterFirstFrameLead = 8 * time.Millisecond
	// dialogMaxPendingDefer 允许冷启动/重负载首帧构建最多顺延 1 秒起点，杜绝慢首帧吞掉整段打开动效。
	dialogMaxPendingDefer = time.Second
)

var (
	// EasePlumeOut 对齐旧 Plume theme.css 的 --plume-e-out。
	EasePlumeOut = ui.CubicBezier(0.165, 0.84, 0.44, 1)
	// EasePlumeIn 对齐旧 Plume theme.css 的 --plume-e-in（浮层/弹窗退场镜像曲线）。
	EasePlumeIn = ui.CubicBezier(0.55, 0, 1, 0.45)
	// EaseDialogEnter 用于常驻弹窗入场的柔和非线性缓出曲线（CSS easeOutQuad，与 EaseDialogExit 双向同源）：
	// 首帧轻盈跟手起步（backdrop ~0.08 / 复合 card ~0.12），中段平滑推进（最大单帧步幅 <=0.21），尾帧柔和落定 100%。
	EaseDialogEnter = ui.CubicBezier(0.25, 0.46, 0.45, 0.94)
	// EaseDialogExit 用于弹窗关闭退场的柔和减速收敛曲线：首帧迅速响应，尾帧平滑归零无断崖硬切。
	EaseDialogExit = ui.CubicBezier(0.25, 0.46, 0.45, 0.94)
	// DialogEffectMargin 为弹窗离屏缩放留足双层投影（offsetY=8, blur=22 → 1.5*blur+offsetY≈42）外扩边距，
	// 避免动画期间投影边缘被裁切，且与稳态 Cache 的 ink 边距一致不触发纹理重分配。
	DialogEffectMargin = ui.Point{X: 44, Y: 44}

	dialogBackdropFadeAttr  = motion.OverlayBackdrop().Attr()
	dialogSurfaceMotionAttr = motion.OverlayDialog().Attr()
)

// scaleFadeEffect 将元素的离屏缓存位图围绕元素几何中心做缩放与透明混合。
type scaleFadeEffect struct {
	scale   float32
	opacity float32
	margin  ui.Point
}

// ScaleFadeEffect 返回用于弹窗原地微缩放淡入/淡出的离屏效果；margin 应覆盖外投影范围（如 DialogEffectMargin）。
func ScaleFadeEffect(scale, opacity float32, margin ui.Point) ui.ElementEffect {
	return scaleFadeEffect{scale: scale, opacity: opacity, margin: margin}
}

func (e scaleFadeEffect) EffectMargin() ui.Point { return e.margin }

func (e scaleFadeEffect) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	paintScaleFadeAt(p, box, content, inset, e.scale, e.opacity, 0.5, 0.5)
}

func paintScaleFadeAt(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point, scale, opacity, originX, originY float32) {
	if content == nil || opacity <= dialogEffectEpsilon || scale <= 0 {
		return
	}
	pixelScale := p.Scale()
	if pixelScale <= 0 {
		pixelScale = 1
	}
	w, h := content.Size()
	if w <= 0 || h <= 0 {
		return
	}
	from := ui.Rect{
		X: box.X - inset.X/pixelScale,
		Y: box.Y - inset.Y/pixelScale,
		W: float32(w) / pixelScale,
		H: float32(h) / pixelScale,
	}
	px := box.X + box.W*originX
	py := box.Y + box.H*originY
	var opts ui.ImageOptions
	if opacity < 1-dialogEffectEpsilon {
		alpha := min(float32(1), max(float32(0), opacity))
		opts.Tint = s.RGBA(255, 255, 255, alpha)
	}
	if p.Accelerated() {
		p.Transform(ui.Scaling(scale, scale).Around(px, py), func() {
			p.ImageRegion(content, ui.Rect{}, from, opts)
		})
		return
	}
	dst := ui.Rect{
		X: px + (from.X-px)*scale,
		Y: py + (from.Y-py)*scale,
		W: from.W * scale,
		H: from.H * scale,
	}
	p.ImageRegion(content, ui.Rect{}, dst, opts)
}

// DialogMotionTrack 追踪常驻弹窗（如设置、Cmd+K、换肤工坊）的开关动画轨迹，
// 让 200ms 入场与 150ms 退场的中间帧在 Painter 阶段按实时时钟采样，仅走纯重绘，
// 同时支持首帧对齐、半途平滑折返与三态 ReduceMotion。
type DialogMotionTrack struct {
	initialized, open, startPending bool
	from, to                        float32
	startScale                      float32
	openAt, startAt                 time.Time
	duration                        time.Duration
	ease                            ui.Easing
}

// Sync 同步弹窗开关目标（默认 200ms 入场 / 150ms 退场），返回当前进度、过渡态与剩余时长。
func (t *DialogMotionTrack) Sync(now time.Time, open, reduced bool) (progress float32, moving bool, remaining time.Duration) {
	return t.SyncWithSurface(now, open, reduced, DialogEnterDuration, DialogExitDuration, DialogStartScale)
}

// SyncWithDuration 按自定义入场与退场时长同步浮层/卡片开关目标，
// 支持半途平滑折返与减弱动效瞬切；若入参时长非正值则回退标准弹窗时长。
func (t *DialogMotionTrack) SyncWithDuration(now time.Time, open, reduced bool, enterDur, exitDur time.Duration) (progress float32, moving bool, remaining time.Duration) {
	return t.SyncWithSurface(now, open, reduced, enterDur, exitDur, DialogStartScale)
}

// SyncWithSurface 按自定义入退场时长与起始缩放比例同步浮层/卡片开关目标；
// 开合边沿快照缩放比例，半途折返沿用当前比例避免视觉跳变。
func (t *DialogMotionTrack) SyncWithSurface(
	now time.Time,
	open, reduced bool,
	enterDur, exitDur time.Duration,
	startScale float32,
) (progress float32, moving bool, remaining time.Duration) {
	if enterDur <= 0 {
		enterDur = DialogEnterDuration
	}
	if exitDur <= 0 {
		exitDur = DialogExitDuration
	}
	if startScale <= 0 || startScale > 1 {
		startScale = DialogStartScale
	}
	target := float32(0)
	if open {
		target = 1
	}
	if !t.initialized {
		t.initialized = true
		t.open = open
		t.startScale = startScale
		if !open || reduced {
			t.from, t.to, t.duration, t.ease = target, target, 0, nil
			t.startPending = false
			return target, false, 0
		}
		t.from = 0
		t.to = 1
		t.openAt = now
		t.startAt = now
		t.startPending = true
		t.duration = enterDur
		t.ease = EaseDialogEnter
		return 0, true, enterDur
	}
	if reduced {
		t.open = open
		t.startScale = startScale
		t.from, t.to, t.duration, t.ease = target, target, 0, nil
		t.startPending = false
		return target, false, 0
	}
	if open != t.open {
		cur, _, _, _ := t.Status(now)
		t.open = open
		t.from = cur
		t.to = target
		t.openAt = now
		t.startAt = now
		t.startPending = (open && cur <= dialogEffectEpsilon) || (!open && cur >= 1-dialogEffectEpsilon)
		if t.startPending {
			t.startScale = startScale
		}
		if cur == target {
			t.duration, t.ease = 0, nil
			t.startPending = false
			return target, false, 0
		}
		if open {
			t.duration = enterDur
			t.ease = EaseDialogEnter
		} else {
			t.duration = exitDur
			t.ease = EaseDialogExit
		}
		return cur, true, t.duration
	}
	p, moving, rem, _ := t.Status(now)
	return p, moving, rem
}

func (t *DialogMotionTrack) effectiveStartScale() float32 {
	if t == nil || t.startScale <= 0 || t.startScale > 1 {
		return DialogStartScale
	}
	return t.startScale
}

// Status 非破坏性查询给定时刻的动画进度、过渡态、剩余时长与是否仍在等待首帧绘制；
// 供定时器与生命周期门控检查，绝不提前消费 startPending 误吞或腰斩动画。
func (t *DialogMotionTrack) Status(now time.Time) (progress float32, moving bool, remaining time.Duration, pending bool) {
	if t == nil {
		return 1, false, 0, false
	}
	if t.duration <= 0 || t.from == t.to {
		return t.to, false, 0, false
	}
	if t.startPending {
		return t.from, true, t.duration, true
	}
	p, moving, rem := t.evalAt(now)
	return p, moving, rem, false
}

// Sample 在真正进入绘制帧时采样开关进度 [0, 1]、是否仍在过渡及剩余时长；
// 入场首帧锁定实际起点并预置轻柔半帧起步消除白顿，退场首帧锚定起点保持 1.0 连贯衔接。
func (t *DialogMotionTrack) Sample(now time.Time) (progress float32, moving bool, remaining time.Duration) {
	if t == nil {
		return 1, false, 0
	}
	if t.duration <= 0 || t.from == t.to {
		return t.to, false, 0
	}
	if t.startPending {
		t.anchorStart(now)
	}
	return t.evalAt(now)
}

func (t *DialogMotionTrack) anchorStart(now time.Time) {
	if t.to > t.from {
		lead := min(dialogEnterFirstFrameLead, t.duration/4)
		if !now.Before(t.openAt) && now.Sub(t.openAt) < dialogMaxPendingDefer {
			t.startAt = now.Add(-lead)
		} else if now.Before(t.openAt) {
			t.startAt = t.openAt.Add(-lead)
		}
		t.startPending = false
		return
	}
	if now.After(t.openAt) {
		if now.Sub(t.openAt) < t.duration {
			t.startAt = now
		}
		t.startPending = false
	}
}

// AwaitingFirstPaint 报告轨迹是否仍应等待首绘锚定起点，供模态宿主定时器非破坏性查询。
func (t *DialogMotionTrack) AwaitingFirstPaint(now time.Time) bool {
	if t == nil || !t.startPending {
		return false
	}
	limit := dialogMaxPendingDefer
	if t.to <= t.from && t.duration > 0 {
		limit = t.duration
	}
	return !now.After(t.openAt) || now.Sub(t.openAt) < limit
}

func (t *DialogMotionTrack) evalAt(now time.Time) (progress float32, moving bool, remaining time.Duration) {
	elapsed := now.Sub(t.startAt)
	if elapsed <= 0 {
		return t.from, true, t.duration
	}
	if elapsed >= t.duration {
		return t.to, false, 0
	}
	u := float32(elapsed.Seconds() / t.duration.Seconds())
	k := u
	if t.ease != nil {
		k = t.ease(u)
	}
	p := min(float32(1), max(float32(0), t.from+(t.to-t.from)*k))
	return p, true, t.duration - elapsed
}

type dialogTrackScaleFadeEffect struct {
	track   *DialogMotionTrack
	originX float32
	originY float32
	margin  ui.Point
}

// DialogScaleFadeEffect 返回由 DialogMotionTrack 驱动、围绕几何中心缩放的纯重绘淡变效果。
func DialogScaleFadeEffect(track *DialogMotionTrack, margin ui.Point) ui.ElementEffect {
	return DialogScaleFadeEffectAt(track, 0.5, 0.5, margin)
}

// DialogScaleFadeEffectAt 返回由 DialogMotionTrack 驱动、围绕自定义比例锚点 (originX, originY) 缩放的纯重绘淡变效果。
func DialogScaleFadeEffectAt(track *DialogMotionTrack, originX, originY float32, margin ui.Point) ui.ElementEffect {
	return dialogTrackScaleFadeEffect{track: track, originX: originX, originY: originY, margin: margin}
}

func (e dialogTrackScaleFadeEffect) EffectMargin() ui.Point { return e.margin }

func (e dialogTrackScaleFadeEffect) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	cur, moving, _ := e.track.Sample(p.Now())
	if moving {
		p.RepaintNext()
	}
	if cur <= dialogEffectEpsilon {
		return
	}
	startScale := e.track.effectiveStartScale()
	scale := startScale + (1-startScale)*cur
	paintScaleFadeAt(p, box, content, inset, scale, cur, e.originX, e.originY)
}
