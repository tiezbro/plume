// panel_preview_video.go 实现视频播放器纯值辅助与主线程响应式控制器状态机（videoPlayerCtrl，零互斥锁）。
package preview

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/motion"
)

const (
	defaultVideoVolume   = 0.8
	restoreVideoVolume   = 0.5
	videoIdleDelay       = 2000 * time.Millisecond
	videoBufferDelay     = 300 * time.Millisecond
	videoHudDelay        = 700 * time.Millisecond
	videoSeekAnimDur     = 150 * time.Millisecond
	videoSeekThrottle    = 60 * time.Millisecond
	videoCtrlFadeDur     = 300 * time.Millisecond
	videoBigPlayFadeDur  = 200 * time.Millisecond
	videoHudInDur        = 80 * time.Millisecond
	videoHudOutDur       = 160 * time.Millisecond
	videoSpinnerPeriodMS = 750.0
	videoSeekStep        = 5 * time.Second
	videoVolumeStep      = 0.1
	videoVolumeFineStep  = 0.05
	videoDragThreshold   = 3.0
	videoNarrowWidth     = 380
	videoVeryNarrowWidth = 320
	videoBigPlaySize     = 64
	videoMinScale        = 0.01 // MyGo Transform.Scale 为 0 时表示保持原尺寸，缩放动画下限须大于 0
	videoHideAlphaEps    = 0.004
)

var videoPlaybackRates = []float64{0.5, 0.75, 1, 1.25, 1.5, 2}

func formatVideoDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}

func nextVideoRate(cur float64) float64 {
	if math.IsNaN(cur) || math.IsInf(cur, 0) || cur <= 0 {
		cur = 1
	}
	for _, r := range videoPlaybackRates {
		if r > cur+0.01 {
			return r
		}
	}
	return videoPlaybackRates[0]
}

func formatVideoRate(r float64) string {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		r = 1
	}
	return strconv.FormatFloat(r, 'f', -1, 64) + "x"
}

func videoVolumeLevel(muted bool, vol float64) int {
	if muted || math.IsNaN(vol) || vol <= 0.001 {
		return 0
	}
	if vol < 0.5 {
		return 1
	}
	return 2
}

func clampVideoFraction(x, width float32) float64 {
	if width <= 0 || math.IsNaN(float64(x)) {
		return 0
	}
	return min(1, max(0, float64(x)/float64(width)))
}

func clampVideoVolume(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return defaultVideoVolume
	}
	return min(1, max(0, v))
}

func videoTooltipWithKey(label, key string) string {
	if key == "" {
		return label
	}
	return fmt.Sprintf("%s (%s)", label, key)
}

func stopVideoTimer(cancel *func()) {
	if cancel != nil && *cancel != nil {
		(*cancel)()
		*cancel = nil
	}
}

// watchVideoAfterFirst 跳过 ui.Watch 挂载期同步触发的首帧，仅响应后续真实变更。
func watchVideoAfterFirst[T comparable](read func() T, apply func(T)) {
	first := true
	ui.Watch(read, func(v, _ T) {
		if first {
			first = false
			return
		}
		apply(v)
	})
}

// videoPlayerCtrl 独占单个视频预览视图的主线程响应式状态机（零互斥锁），
// 弥合 MyGo VideoPlayer 非响应式 getter（Muted/Volume/Rate/Loop）与 250ms 位置发布节拍。
type videoPlayerCtrl struct {
	vp          *ui.VideoPlayer
	ctx         *ui.Context
	title       string
	readReduced func() bool
	onRetry     func()
	onOpenExt   func()
	alive       bool

	mutedSig          *ui.Signal[bool]
	volumeSig         *ui.Signal[float64]
	lastNonZeroVol    float64
	rateSig           *ui.Signal[float64]
	loopSig           *ui.Signal[bool]
	fullscreenSig     *ui.Signal[bool]
	fsMountedSig      *ui.Signal[bool]
	fsOriginSig       *ui.Signal[videoFlightOrigin]
	fsFlightAnim      *ui.Animated
	fsBackdropAnim    *ui.Animated
	hoverCtrlSig      *ui.Signal[bool]
	hoverVolSig       *ui.Signal[bool]
	focusVolSig       *ui.Signal[bool]
	scrubbingSig      *ui.Signal[bool]
	volDraggingSig    *ui.Signal[bool]
	idleSig           *ui.Signal[bool]
	bufferingShownSig *ui.Signal[bool]
	hudTextSig        *ui.Signal[string]
	hudVisibleSig     *ui.Signal[bool]
	hoverTimeSig      *ui.Signal[time.Duration]
	hoverFracSig      *ui.Signal[float64]
	scrubHoverSig     *ui.Signal[bool]
	displayPosSig     *ui.Signal[time.Duration]
	durSig            *ui.Signal[time.Duration]
	playingSig        *ui.Signal[bool]

	isPlayingMemo *ui.Memo[bool]
	loadingMemo   *ui.Memo[bool]
	hasErrMemo    *ui.Memo[bool]
	errTextMemo   *ui.Memo[string]
	timeTextMemo  *ui.Memo[string]

	anchorPos      time.Duration
	anchorAt       time.Time
	seekAnimActive bool
	seekAnimFrom   time.Duration
	seekAnimTo     time.Duration
	seekAnimAt     time.Time
	lastSeekSentAt time.Time
	scrubDown      bool
	scrubDownX     float32
	scrubTarget    time.Duration
	frameLoop      *ui.FrameLoop
	inlineRoot     ui.Element

	cancelIdle      func()
	cancelHud       func()
	cancelBuf       func()
	cancelFsUnmount func()
}

func newVideoPlayerCtrl(vp *ui.VideoPlayer, title string, readReduced func() bool, onRetry, onOpenExt func()) *videoPlayerCtrl {
	initVol, initMuted, initRate, initLoop := defaultVideoVolume, false, 1.0, false
	var initPos, initDur time.Duration
	initPlaying := false
	if vp != nil {
		initVol = clampVideoVolume(vp.Volume())
		initMuted = vp.Muted()
		if r := vp.Rate(); r > 0 {
			initRate = r
		}
		initLoop = vp.Loop()
		// 在构建体初始化期间通过 ui.Untrack 读取播放器信号，避免产生 Untracked 诊断。
		initPos = max(time.Duration(0), ui.Untrack(vp.Position))
		initDur = max(time.Duration(0), ui.Untrack(vp.Duration))
		initPlaying = ui.Untrack(vp.IsPlaying)
	}
	lastNZ := initVol
	if lastNZ <= 0.001 {
		lastNZ = defaultVideoVolume
	}
	ctrl := &videoPlayerCtrl{
		vp:                vp,
		title:             title,
		readReduced:       readReduced,
		onRetry:           onRetry,
		onOpenExt:         onOpenExt,
		alive:             true,
		mutedSig:          ui.NewSignal(initMuted),
		volumeSig:         ui.NewSignal(initVol),
		lastNonZeroVol:    lastNZ,
		rateSig:           ui.NewSignal(initRate),
		loopSig:           ui.NewSignal(initLoop),
		fullscreenSig:     ui.NewSignal(false),
		fsMountedSig:      ui.NewSignal(false),
		fsOriginSig:       ui.NewSignal(videoFlightOrigin{}),
		hoverCtrlSig:      ui.NewSignal(false),
		hoverVolSig:       ui.NewSignal(false),
		focusVolSig:       ui.NewSignal(false),
		scrubbingSig:      ui.NewSignal(false),
		volDraggingSig:    ui.NewSignal(false),
		idleSig:           ui.NewSignal(false),
		bufferingShownSig: ui.NewSignal(false),
		hudTextSig:        ui.NewSignal(""),
		hudVisibleSig:     ui.NewSignal(false),
		hoverTimeSig:      ui.NewSignal(time.Duration(0)),
		hoverFracSig:      ui.NewSignal(0.0),
		scrubHoverSig:     ui.NewSignal(false),
		displayPosSig:     ui.NewSignal(initPos),
		durSig:            ui.NewSignal(initDur),
		playingSig:        ui.NewSignal(initPlaying),
		anchorPos:         initPos,
	}
	ctrl.isPlayingMemo = ui.NewMemo(func() bool {
		return ctrl.vp != nil && ctrl.vp.IsPlaying()
	})
	ctrl.loadingMemo = ui.NewMemo(func() bool {
		return ctrl.vp != nil && ((!ctrl.vp.Ready() && ctrl.vp.Err() == nil) || ctrl.vp.Buffering())
	})
	ctrl.hasErrMemo = ui.NewMemo(func() bool {
		return ctrl.vp != nil && ctrl.vp.Err() != nil
	})
	ctrl.errTextMemo = ui.NewMemo(func() string {
		if ctrl.vp == nil {
			return ""
		}
		if err := ctrl.vp.Err(); err != nil {
			return err.Error()
		}
		return ""
	})
	ctrl.timeTextMemo = ui.NewMemo(func() string {
		return formatVideoDuration(ctrl.displayPosSig.Get()) + " / " + formatVideoDuration(ctrl.durSig.Get())
	})
	return ctrl
}

func (ctrl *videoPlayerCtrl) now() time.Time {
	if ctrl.ctx != nil {
		return ctrl.ctx.Now()
	}
	return time.Now()
}

func (ctrl *videoPlayerCtrl) isReduced() bool {
	return ctrl.readReduced != nil && ui.Untrack(ctrl.readReduced)
}

func (ctrl *videoPlayerCtrl) bind(c *ui.Context) {
	ctrl.ctx = c
	ctrl.anchorAt = ctrl.now()
	ctrl.fsFlightAnim = ui.NewAnimated(float32(0), motion.FlightOpenAnim(false))
	ctrl.fsBackdropAnim = ui.NewAnimated(float32(0), motion.FlightBackdropAnim(true, false))
	if ctrl.vp == nil {
		return
	}

	watchVideoAfterFirst(ctrl.isPlayingMemo.Get, func(playing bool) {
		if !ctrl.alive {
			return
		}
		ctrl.playingSig.Set(playing)
		if !ctrl.scrubbingSig.Peek() {
			ctrl.anchorTo(max(time.Duration(0), ui.Untrack(ctrl.vp.Position)))
		}
		if playing {
			ctrl.ensureClock()
			ctrl.wake()
			return
		}
		stopVideoTimer(&ctrl.cancelIdle)
		ctrl.idleSig.Set(false)
	})
	watchVideoAfterFirst(ctrl.vp.Duration, func(dur time.Duration) {
		if !ctrl.alive {
			return
		}
		dur = max(time.Duration(0), dur)
		ctrl.durSig.Set(dur)
		if dur <= 0 {
			ctrl.anchorTo(0)
			ctrl.displayPosSig.Set(0)
		}
	})
	watchVideoAfterFirst(ctrl.vp.Position, func(pos time.Duration) {
		if !ctrl.alive || ctrl.scrubbingSig.Peek() {
			return
		}
		ctrl.anchorTo(max(time.Duration(0), pos))
		if !ctrl.seekAnimActive {
			ctrl.displayPosSig.Set(ctrl.anchorPos)
		}
	})
	watchVideoAfterFirst(ctrl.loadingMemo.Get, func(loading bool) {
		if ctrl.alive {
			ctrl.syncBuffering(loading)
		}
	})
	watchVideoAfterFirst(ctrl.hasErrMemo.Get, func(failed bool) {
		if ctrl.alive && failed {
			stopVideoTimer(&ctrl.cancelIdle)
			stopVideoTimer(&ctrl.cancelBuf)
			ctrl.bufferingShownSig.Set(false)
			ctrl.idleSig.Set(false)
		}
	})

	// 挂载期单次创建帧循环；stepFrame 仅通过返回值控制续帧，绝不在返回 false 前自调 Start。
	ctrl.frameLoop = ui.OnFrame(func(f ui.Frame) bool {
		return ctrl.stepFrame(f.Now)
	})

	// 构建体末尾仅启动定时器，不在此同步写任何 Signal。
	if ui.Untrack(ctrl.loadingMemo.Get) {
		ctrl.startBufferTimer()
	}
	if ctrl.playingSig.Peek() {
		ctrl.scheduleIdle()
	}
}

func (ctrl *videoPlayerCtrl) dispose() {
	ctrl.alive = false
	stopVideoTimer(&ctrl.cancelIdle)
	stopVideoTimer(&ctrl.cancelHud)
	stopVideoTimer(&ctrl.cancelBuf)
	stopVideoTimer(&ctrl.cancelFsUnmount)
	if ctrl.frameLoop != nil {
		ctrl.frameLoop.Stop()
	}
	ctrl.scrubDown = false
	ctrl.seekAnimActive = false
}

func (ctrl *videoPlayerCtrl) anchorTo(pos time.Duration) {
	dur := ctrl.durSig.Peek()
	pos = max(time.Duration(0), pos)
	if dur > 0 && pos > dur {
		pos = dur
	}
	ctrl.anchorPos = pos
	ctrl.anchorAt = ctrl.now()
}

func (ctrl *videoPlayerCtrl) ensureClock() {
	if ctrl.alive && ctrl.frameLoop != nil {
		ctrl.frameLoop.Start()
	}
}

func (ctrl *videoPlayerCtrl) stepFrame(now time.Time) bool {
	if !ctrl.alive || ctrl.vp == nil || ctrl.scrubbingSig.Peek() {
		return false
	}
	dur := ctrl.durSig.Peek()
	playing := ctrl.playingSig.Peek() && !ui.Untrack(ctrl.hasErrMemo.Get) && !ui.Untrack(ctrl.loadingMemo.Get)
	var shown time.Duration
	needNext := false

	if ctrl.seekAnimActive {
		k := float64(now.Sub(ctrl.seekAnimAt)) / float64(videoSeekAnimDur)
		if k >= 1 {
			ctrl.seekAnimActive = false
			shown = ctrl.seekAnimTo
		} else {
			k = max(0, k)
			ease := 1 - math.Pow(1-k, 3)
			shown = ctrl.seekAnimFrom + time.Duration(float64(ctrl.seekAnimTo-ctrl.seekAnimFrom)*ease)
			needNext = true
		}
	} else {
		shown = ctrl.anchorPos
		if playing && !ctrl.anchorAt.IsZero() && now.After(ctrl.anchorAt) {
			rate := ctrl.rateSig.Peek()
			if rate <= 0 {
				rate = 1
			}
			shown += time.Duration(float64(now.Sub(ctrl.anchorAt)) * rate)
		}
	}

	if dur > 0 && shown >= dur {
		shown = dur
	} else if playing {
		needNext = true
	}
	shown = max(time.Duration(0), shown)
	if ctrl.displayPosSig.Peek() != shown {
		ctrl.displayPosSig.Set(shown)
	}
	return needNext
}

func (ctrl *videoPlayerCtrl) displayFraction() float32 {
	dur := ctrl.durSig.Peek()
	if dur <= 0 {
		return 0
	}
	return min(float32(1), max(float32(0), float32(float64(ctrl.displayPosSig.Peek())/float64(dur))))
}

func (ctrl *videoPlayerCtrl) togglePlay() {
	if ctrl.vp == nil || ui.Untrack(ctrl.hasErrMemo.Get) {
		return
	}
	if ctrl.vp.Playing() {
		ctrl.vp.Pause()
		ctrl.playingSig.Set(false)
		stopVideoTimer(&ctrl.cancelIdle)
		ctrl.idleSig.Set(false)
		return
	}
	// MyGo VideoPlayer.Play 内部在 Ended 态会自动 seekEngine(0)，此处不再重复 Seek(0)。
	ctrl.vp.Play()
	ctrl.playingSig.Set(true)
	ctrl.anchorTo(max(time.Duration(0), ui.Untrack(ctrl.vp.Position)))
	ctrl.ensureClock()
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) seekTo(target time.Duration, smooth bool) {
	dur := ctrl.durSig.Peek()
	if ctrl.vp == nil || dur <= 0 {
		return
	}
	target = min(dur, max(time.Duration(0), target))
	from := ctrl.displayPosSig.Peek()
	ctrl.vp.Seek(target)
	ctrl.lastSeekSentAt = ctrl.now()
	ctrl.anchorTo(target)
	if smooth && !ctrl.isReduced() && from != target {
		ctrl.seekAnimActive = true
		ctrl.seekAnimFrom = from
		ctrl.seekAnimTo = target
		ctrl.seekAnimAt = ctrl.now()
		ctrl.ensureClock()
		return
	}
	ctrl.seekAnimActive = false
	ctrl.displayPosSig.Set(target)
}

func (ctrl *videoPlayerCtrl) seekBy(delta time.Duration) {
	if ctrl.vp == nil || ctrl.durSig.Peek() <= 0 {
		return
	}
	base := ctrl.displayPosSig.Peek()
	if ctrl.seekAnimActive {
		base = ctrl.seekAnimTo
	}
	ctrl.seekTo(base+delta, true)
	if delta > 0 {
		ctrl.showHud(locales.PreviewVideoSeekForward())
	} else {
		ctrl.showHud(locales.PreviewVideoSeekBack())
	}
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) resyncPosition() {
	if ctrl.vp == nil {
		return
	}
	ctrl.seekAnimActive = false
	ctrl.anchorTo(max(time.Duration(0), ui.Untrack(ctrl.vp.Position)))
	ctrl.displayPosSig.Set(ctrl.anchorPos)
	if ctrl.playingSig.Peek() {
		ctrl.ensureClock()
	}
}

func (ctrl *videoPlayerCtrl) setVolume(v float64, mute bool) {
	vol := clampVideoVolume(v)
	muted := mute || vol <= 0.001
	if vol > 0.001 {
		ctrl.lastNonZeroVol = vol
	}
	if ctrl.vp != nil {
		ctrl.vp.SetVolume(vol)
		ctrl.vp.SetMuted(muted)
	}
	ctrl.volumeSig.Set(vol)
	ctrl.mutedSig.Set(muted)
}

func (ctrl *videoPlayerCtrl) effectiveVolume() float64 {
	if ctrl.mutedSig.Peek() {
		return 0
	}
	return ctrl.volumeSig.Peek()
}

func (ctrl *videoPlayerCtrl) toggleMute(withHud bool) {
	if ctrl.mutedSig.Peek() || ctrl.volumeSig.Peek() <= 0.001 {
		target := ctrl.lastNonZeroVol
		if target <= 0.001 {
			target = restoreVideoVolume
		}
		ctrl.setVolume(target, false)
		if withHud {
			ctrl.showHud(locales.PreviewVideoUnmuted())
		}
		ctrl.wake()
		return
	}
	ctrl.setVolume(ctrl.volumeSig.Peek(), true)
	if ctrl.isReduced() {
		ctrl.showHud(locales.PreviewVideoMutedReducedHint())
	} else if withHud {
		ctrl.showHud(locales.PreviewVideoMuted())
	}
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) stepVolume(delta float64) {
	wasMuted := ctrl.mutedSig.Peek()
	ctrl.setVolume(ctrl.effectiveVolume()+delta, false)
	if ctrl.mutedSig.Peek() {
		if !wasMuted && ctrl.isReduced() {
			ctrl.showHud(locales.PreviewVideoMutedReducedHint())
		} else {
			ctrl.showHud(locales.PreviewVideoMuted())
		}
	} else {
		pct := int(math.Round(ctrl.volumeSig.Peek() * 100))
		ctrl.showHud(fmt.Sprintf("%s %d%%", locales.PreviewVideoVolumeLabel(), pct))
	}
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) cycleRate() {
	next := nextVideoRate(ctrl.rateSig.Peek())
	if ctrl.vp != nil {
		ctrl.vp.SetRate(next)
	}
	if !ctrl.seekAnimActive {
		ctrl.anchorTo(ctrl.displayPosSig.Peek())
	}
	ctrl.rateSig.Set(next)
	ctrl.showHud(formatVideoRate(next))
	ctrl.wake()
}

func (ctrl *videoPlayerCtrl) toggleLoop() {
	next := !ctrl.loopSig.Peek()
	if ctrl.vp != nil {
		ctrl.vp.SetLoop(next)
	}
	ctrl.loopSig.Set(next)
	if ctrl.hudVisibleSig.Peek() {
		stopVideoTimer(&ctrl.cancelHud)
		ctrl.hudVisibleSig.Set(false)
	}
	ctrl.wake()
}
