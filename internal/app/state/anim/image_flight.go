// image_flight.go 提供画廊详情与全屏灯箱共用的图片 FLIP 飞行状态机、几何插值及跨层隐藏源图协调原语。
package anim

import (
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const (
	// 对齐旧版 Electron GalleryDetail.tsx 与 ImageViewer.tsx 的标准飞行与淡变时长。
	GalleryFlightDuration            = 300 * time.Millisecond
	GalleryBackdropDuration          = theme.DialogEnterDuration
	GalleryChromeDelay               = 70 * time.Millisecond
	GalleryChromeEnterDuration       = theme.DialogEnterDuration
	GalleryChromeExitDuration        = theme.DialogExitDuration
	LightboxFlightDuration           = 260 * time.Millisecond
	ImageFlightFallbackEnterDuration = 200 * time.Millisecond
	ImageFlightFallbackExitDuration  = 160 * time.Millisecond
	ImageFlightFallbackEnterScale    = float32(0.92)
	ImageFlightFallbackExitScale     = float32(0.96)
)

// ImageFlightPhase 描述图片 FLIP 飞行动画的生命周期阶段。
type ImageFlightPhase uint8

const (
	ImageFlightIdle ImageFlightPhase = iota
	ImageFlightOpening
	ImageFlightSettled
	ImageFlightClosing
)

// ImageFlightRect 表示窗口 DIP 坐标系下带圆角的图片矩形。
type ImageFlightRect struct {
	Rect   ui.Rect
	Radius float32
}

// Valid 报告矩形宽高是否均有效。
func (r ImageFlightRect) Valid() bool { return r.Rect.W > 0 && r.Rect.H > 0 }

// ImageFlightTrack 驱动单张图片在源矩形与目标矩形之间的打开/关闭 FLIP 飞行轨迹。
// 首次从不可见态打开时遵循首帧延后定锚规则，避免首帧布局/解码吃掉前半段缓动曲线。
type ImageFlightTrack struct {
	Phase        ImageFlightPhase
	From         ImageFlightRect
	To           ImageFlightRect
	StartAt      time.Time
	StartPending bool
	Duration     time.Duration
	FadeOnly     bool
}

// StartOpen 开始一段打开飞行；reduced 为 true 时直接落定到 ImageFlightSettled。
func (t *ImageFlightTrack) StartOpen(now time.Time, from ImageFlightRect, flightDur, fallbackDur time.Duration, reduced bool) {
	if reduced {
		*t = ImageFlightTrack{Phase: ImageFlightSettled, From: from, StartAt: now}
		return
	}
	fadeOnly := !from.Valid()
	dur := flightDur
	if fadeOnly {
		dur = fallbackDur
	}
	if dur <= 0 {
		dur = ImageFlightFallbackEnterDuration
	}
	*t = ImageFlightTrack{Phase: ImageFlightOpening, From: from, StartAt: now, StartPending: true, Duration: dur, FadeOnly: fadeOnly}
}

// StartClose 开始一段关闭飞行（飞回 target 或原位轻缩淡出）；reduced 为 true 或起点无效时立即归零。
func (t *ImageFlightTrack) StartClose(now time.Time, current, target ImageFlightRect, flightDur, fallbackDur time.Duration, reduced bool) {
	if reduced || !current.Valid() {
		t.Reset()
		return
	}
	fadeOnly := !target.Valid()
	dur := flightDur
	if fadeOnly {
		dur = fallbackDur
	}
	if dur <= 0 {
		dur = ImageFlightFallbackExitDuration
	}
	// 关闭瞬间内容已在屏上，立即开始计时以支持半途折返平滑衔接。
	*t = ImageFlightTrack{Phase: ImageFlightClosing, From: current, To: target, StartAt: now, Duration: dur, FadeOnly: fadeOnly}
}

// SetTarget 在打开阶段登记由真实布局得到的目标矩形与圆角。
func (t *ImageFlightTrack) SetTarget(rect ui.Rect, radius float32) {
	if rect.W > 0 && rect.H > 0 {
		t.To = ImageFlightRect{Rect: rect, Radius: radius}
	}
}

// Settle 将进行中的打开飞行立即收口为稳态。
func (t *ImageFlightTrack) Settle() {
	if t.Phase == ImageFlightOpening {
		t.Phase, t.StartPending, t.Duration = ImageFlightSettled, false, 0
	}
}

// Reset 彻底复位轨迹到空闲态。
func (t *ImageFlightTrack) Reset() { *t = ImageFlightTrack{} }

// Elapsed 返回距离动画实际起点已经过的时长，并在首个更晚时刻完成首帧延后定锚。
func (t *ImageFlightTrack) Elapsed(now time.Time) time.Duration {
	if t == nil || t.Duration <= 0 {
		return 0
	}
	if t.StartPending && now.After(t.StartAt) {
		t.StartAt = now
		t.StartPending = false
	}
	if !now.After(t.StartAt) {
		return 0
	}
	return now.Sub(t.StartAt)
}

func clamp01(v float32) float32 { return min(float32(1), max(float32(0), v)) }

// Sample 按实时时钟采样当前飞行进度 k∈[0,1]、是否仍在运动及剩余时长。
func (t *ImageFlightTrack) Sample(now time.Time) (k float32, moving bool, remaining time.Duration) {
	if t == nil || (t.Phase != ImageFlightOpening && t.Phase != ImageFlightClosing) || t.Duration <= 0 {
		return 1, false, 0
	}
	elapsed := t.Elapsed(now)
	if elapsed <= 0 {
		return 0, true, t.Duration
	}
	if elapsed >= t.Duration {
		return 1, false, 0
	}
	u := float32(elapsed.Seconds() / t.Duration.Seconds())
	ease := theme.EasePlumeOut
	if t.FadeOnly && t.Phase == ImageFlightClosing {
		ease = theme.EasePlumeIn
	}
	return clamp01(ease(u)), true, t.Duration - elapsed
}

// SyncBuild 在视图构建阶段推进状态机并在过渡期内调度落定重建，返回当前是否仍处于飞行期。
func (t *ImageFlightTrack) SyncBuild(c *ui.Context, onTick ...func()) bool {
	if t == nil || (t.Phase != ImageFlightOpening && t.Phase != ImageFlightClosing) {
		return false
	}
	if c == nil {
		c = ui.Current()
	}
	_, moving, remaining := t.Sample(c.Now())
	if !moving {
		if t.Phase == ImageFlightOpening {
			t.Phase = ImageFlightSettled
		} else {
			t.Reset()
		}
		return false
	}
	if remaining > 0 {
		cb := func() {}
		if len(onTick) > 0 && onTick[0] != nil {
			cb = onTick[0]
		}
		c.After(remaining, cb)
	}
	return true
}

// SampleVisual 计算时刻 now 下飞行图片应绘制的屏幕矩形、圆角、透明度以及是否仍在运动。
func (t *ImageFlightTrack) SampleVisual(now time.Time) (cur ImageFlightRect, alpha float32, moving bool, ok bool) {
	if t == nil || (t.Phase != ImageFlightOpening && t.Phase != ImageFlightClosing) {
		return ImageFlightRect{}, 0, false, false
	}
	k, mov, _ := t.Sample(now)
	if t.Phase == ImageFlightOpening {
		if !t.To.Valid() {
			return ImageFlightRect{}, 0, mov, false
		}
		if t.FadeOnly {
			return LerpFlightRect(ScaleFlightRect(t.To, ImageFlightFallbackEnterScale), t.To, k), k, mov, true
		}
		return LerpFlightRect(t.From, t.To, k), 1, mov, true
	}
	if !t.From.Valid() {
		return ImageFlightRect{}, 0, mov, false
	}
	if t.FadeOnly {
		return LerpFlightRect(t.From, ScaleFlightRect(t.From, ImageFlightFallbackExitScale), k), 1 - k, mov, true
	}
	return LerpFlightRect(t.From, t.To, k), 1, mov, true
}

// BackdropAlpha 返回遮罩层在时刻 now 下对应的透明度进度 [0, 1] 及是否仍在变化。
func (t *ImageFlightTrack) BackdropAlpha(now time.Time, fadeDur time.Duration) (float32, bool) {
	if t == nil || t.Phase == ImageFlightIdle {
		return 0, false
	}
	if t.Phase == ImageFlightSettled {
		return 1, false
	}
	opening := t.Phase == ImageFlightOpening
	endVal := func(on bool) float32 {
		if on {
			return 1
		}
		return 0
	}
	if fadeDur <= 0 {
		return endVal(opening), false
	}
	elapsed := t.Elapsed(now)
	if elapsed <= 0 {
		return endVal(!opening), true
	}
	if elapsed >= fadeDur {
		return endVal(opening), false
	}
	k := clamp01(theme.EasePlumeOut(float32(elapsed.Seconds() / fadeDur.Seconds())))
	if opening {
		return k, true
	}
	return 1 - k, true
}

// LerpFlightRect 线性插值两个带圆角的矩形。
func LerpFlightRect(a, b ImageFlightRect, k float32) ImageFlightRect {
	k = clamp01(k)
	return ImageFlightRect{
		Rect: ui.Rect{
			X: a.Rect.X + (b.Rect.X-a.Rect.X)*k,
			Y: a.Rect.Y + (b.Rect.Y-a.Rect.Y)*k,
			W: max(float32(0), a.Rect.W+(b.Rect.W-a.Rect.W)*k),
			H: max(float32(0), a.Rect.H+(b.Rect.H-a.Rect.H)*k),
		},
		Radius: max(float32(0), a.Radius+(b.Radius-a.Radius)*k),
	}
}

// ScaleFlightRect 围绕矩形几何中心等比缩放。
func ScaleFlightRect(r ImageFlightRect, scale float32) ImageFlightRect {
	w, h := r.Rect.W*scale, r.Rect.H*scale
	return ImageFlightRect{Rect: ui.Rect{X: r.Rect.X + (r.Rect.W-w)/2, Y: r.Rect.Y + (r.Rect.H-h)/2, W: w, H: h}, Radius: r.Radius * scale}
}

// ContainImageBox 按等比不放大原则计算图片在 maxW×maxH 空间内 Contain 布局的精确尺寸。
func ContainImageBox(natW, natH, maxW, maxH float32) (float32, float32) {
	if natW <= 0 || natH <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	w := min(natW, maxW)
	h := w * natH / natW
	if h > maxH {
		h = maxH
		w = h * natW / natH
	}
	return w, h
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

// LightboxChromeTransition 返回全屏灯箱顶栏、缩放条与翻页控件的 260ms 纯淡入淡出过渡（遵循三态 ReduceMotion）。
// reduced 为 true 时以负时长关闭过渡并省略出入场样式，避免 MyGo 零时长退化为 500ms 默认弹簧。
func LightboxChromeTransition(reduced bool) motion.Spec {
	if reduced {
		return motion.Spec{
			Transition: ui.Transition{
				Animation:    ui.Animation{Duration: -1},
				Opacity:      true,
				Pose:         true,
				ExitDuration: -1,
			},
		}
	}
	return motion.Spec{
		Transition: ui.Transition{
			Animation:    ui.Animation{Duration: motion.DurationLightboxBackdrop, Ease: motion.EaseOut},
			Opacity:      true,
			Pose:         true,
			ExitDuration: motion.DurationLightboxBackdrop,
			ExitEase:     motion.SatinBack,
		},
		Enter: s.Opacity(0), Exit: s.Opacity(0), HasEnter: true, HasExit: true,
	}
}

var lightboxOwnedByCtx sync.Map // *ui.Context -> *ui.Signal[string]

// BindWindowLightboxOwnership 在窗口根作用域登记当前窗口的灯箱来源归属信号，并在窗口根卸载时释放。
// 子树内的读写函数仅查找或按需创建，绝不在列表行或 Show 分支注册窗口级清理。
func BindWindowLightboxOwnership(c *ui.Context) {
	if c == nil {
		c = ui.Current()
	}
	if c == nil {
		return
	}
	sig := lightboxOwnedSignal(c)
	ui.OnCleanup(func() {
		lightboxOwnedByCtx.CompareAndDelete(c, sig)
	})
}

func lightboxOwnedSignal(c *ui.Context) *ui.Signal[string] {
	if c == nil {
		return nil
	}
	if v, ok := lightboxOwnedByCtx.Load(c); ok {
		return v.(*ui.Signal[string])
	}
	sig := ui.NewSignal("")
	actual, _ := lightboxOwnedByCtx.LoadOrStore(c, sig)
	return actual.(*ui.Signal[string])
}

// SetLightboxOwnedSource 记录当前窗口由灯箱视觉接管（飞行中或展示中）的来源媒体路径。
func SetLightboxOwnedSource(c *ui.Context, media string) {
	if c == nil {
		c = ui.Current()
	}
	if sig := lightboxOwnedSignal(c); sig != nil && sig.Peek() != media {
		sig.Set(media)
	}
}

// LightboxOwnsSource 响应式查询当前窗口灯箱是否正在视觉接管指定来源媒体路径。
func LightboxOwnsSource(c *ui.Context, media string) bool {
	if media == "" {
		return false
	}
	if c == nil {
		c = ui.Current()
	}
	if sig := lightboxOwnedSignal(c); sig != nil {
		return sig.Get() == media
	}
	return false
}
