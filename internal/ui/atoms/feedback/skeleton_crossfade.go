// skeleton_crossfade.go 提供全站通用的原生骨架屏加载容器（SkeletonCrossFade），
// 采用首屏 120ms 零帧率宽限期防止本地快加载闪现骨架或误闪空态；真实慢加载完成后通过原位退场再显影
// 的串行交接杜绝跨形状双曝光重影，支持二次刷新防快闪、减弱动效瞬切与稳态 0fps 停钟。
package feedback

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	defaultSkeletonInitialDelay = 120 * time.Millisecond
	defaultSkeletonFadeDur      = 90 * time.Millisecond
	defaultContentRevealDur     = 130 * time.Millisecond
	defaultContentRevealOffY    = float32(4)
	skeletonFadeSnapEpsilon     = float32(0.015)
)

// skeletonPhase 描述骨架屏加载容器的互斥状态机阶段，仅在 UI 主线程读写。
type skeletonPhase uint8

const (
	skeletonPhasePending   skeletonPhase = iota // 首屏宽限期：占位空白，既不闪空态也不闪骨架
	skeletonPhaseSkeleton                       // 慢加载态：展示活跃骨架屏
	skeletonPhaseExiting                        // 原位退场：同一骨架子树原地淡出至 0
	skeletonPhaseRevealing                      // 内容显影：骨架退净后真实内容柔和淡入
	skeletonPhaseContent                        // 稳态内容：0fps 停钟
)

// skeletonSlotKind 驱动唯一 ui.DynamicOn 的槽位分支，避免 Skeleton→Exiting 与 Revealing→Content 时重建子树。
type skeletonSlotKind uint8

const (
	skeletonSlotPending skeletonSlotKind = iota
	skeletonSlotSkeleton
	skeletonSlotContent
)

func slotForPhase(ph skeletonPhase) skeletonSlotKind {
	switch ph {
	case skeletonPhasePending:
		return skeletonSlotPending
	case skeletonPhaseSkeleton, skeletonPhaseExiting:
		return skeletonSlotSkeleton
	default:
		return skeletonSlotContent
	}
}

// SkeletonCrossFadeSpec 配置通用骨架屏防快闪宽限期与原位串行交接参数。
type SkeletonCrossFadeSpec struct {
	Key            string
	Loading        func() bool
	Skeleton       func()
	Content        func()
	InitialDelay   time.Duration // 首屏防快闪宽限期：0 默认 120ms，<0 首帧立即展示骨架
	DelayShow      time.Duration // 已有内容后的二次刷新宽限期：0 默认 120ms，<0 立即切换骨架
	FadeDuration   time.Duration // 骨架原位退场时长，<=0 默认 90ms
	RevealDuration time.Duration // 骨架退净后内容显影时长，<=0 默认 130ms
	RevealOffsetY  float32       // 内容显影微升位移，0 默认 4px，<0 无位移
	FillHeight     bool          // true 时容器铺满父高（Grow(1) + Height(Fill)）
	Reduced        func() bool   // 可选额外减弱动效读源（自动与 theme.ReducedOf 叠加）
}

func resolveGraceDelay(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if d == 0 {
		return defaultSkeletonInitialDelay
	}
	return d
}

// easeRevealProgress 近似 Arc UI EaseEnter (0.16, 1, 0.3, 1) 的平滑前载曲线，保证 t∈[0,1] 单调收敛至 1。
func easeRevealProgress(t float32) float32 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	inv := float64(1 - t)
	return float32(1 - math.Pow(inv, 3.6))
}

type crossFadeCtrl struct {
	ctx          *ui.Context
	isReduced    func() bool
	initialDelay time.Duration
	reloadDelay  time.Duration
	fadeDur      time.Duration
	revealDur    time.Duration
	revealOffY   float32

	slotSig         *ui.Signal[skeletonSlotKind]
	skAlphaSig      *ui.Signal[float32]
	contentAlphaSig *ui.Signal[float32]
	contentYSig     *ui.Signal[float32]
	loop            *ui.FrameLoop

	// 状态机字段仅在主线程 OnFrame、Watch 与 c.After 回调读写，零锁。
	phase           skeletonPhase
	hasShownContent bool
	disposed        bool
	cancelTimer     func()
	elapsed         time.Duration
}

func (ctrl *crossFadeCtrl) stopTimer() {
	if ctrl.cancelTimer != nil {
		ctrl.cancelTimer()
		ctrl.cancelTimer = nil
	}
}

func (ctrl *crossFadeCtrl) setPhase(next skeletonPhase) {
	ctrl.phase = next
	nextSlot := slotForPhase(next)
	if ctrl.slotSig.Peek() != nextSlot {
		ctrl.slotSig.Set(nextSlot)
	}
}

func (ctrl *crossFadeCtrl) settleContent() {
	ctrl.stopTimer()
	ctrl.elapsed = 0
	ctrl.hasShownContent = true
	ctrl.skAlphaSig.Set(1)
	ctrl.contentAlphaSig.Set(1)
	ctrl.contentYSig.Set(0)
	ctrl.setPhase(skeletonPhaseContent)
	ctrl.loop.Stop()
}

func (ctrl *crossFadeCtrl) enterSkeleton() {
	ctrl.stopTimer()
	ctrl.elapsed = 0
	ctrl.skAlphaSig.Set(1)
	ctrl.contentAlphaSig.Set(1)
	ctrl.contentYSig.Set(0)
	ctrl.setPhase(skeletonPhaseSkeleton)
	ctrl.loop.Stop()
}

func (ctrl *crossFadeCtrl) scheduleTimer(delay time.Duration, expectPhase skeletonPhase) {
	ctrl.stopTimer()
	if delay <= 0 || ctrl.ctx == nil {
		ctrl.enterSkeleton()
		return
	}
	ctrl.cancelTimer = ctrl.ctx.After(delay, func() {
		ctrl.cancelTimer = nil
		if ctrl.disposed || ctrl.phase != expectPhase {
			return
		}
		ctrl.enterSkeleton()
	})
}

func (ctrl *crossFadeCtrl) onLoadingChanged(nowLoading bool) {
	if nowLoading {
		if ctrl.phase == skeletonPhaseExiting {
			// 骨架尚未退场即被新一轮加载打断，原位恢复骨架不重建子树。
			ctrl.enterSkeleton()
			return
		}
		if ctrl.phase == skeletonPhaseRevealing {
			ctrl.settleContent()
		}
		if ctrl.hasShownContent {
			ctrl.scheduleTimer(ctrl.reloadDelay, skeletonPhaseContent)
			return
		}
		if ctrl.phase == skeletonPhasePending || ctrl.phase == skeletonPhaseSkeleton {
			return
		}
		ctrl.setPhase(skeletonPhasePending)
		ctrl.scheduleTimer(ctrl.initialDelay, skeletonPhasePending)
		return
	}

	// loading: true -> false
	switch ctrl.phase {
	case skeletonPhasePending:
		// 宽限期内已返回：直接呈现内容，零骨架闪现且不叠加外层切页显影。
		ctrl.settleContent()
	case skeletonPhaseContent:
		// 二次刷新在宽限期内完成：取消延迟计时并保持原内容 0fps。
		ctrl.stopTimer()
	case skeletonPhaseSkeleton:
		if ui.Untrack(ctrl.isReduced) {
			ctrl.settleContent()
			return
		}
		ctrl.stopTimer()
		ctrl.elapsed = 0
		ctrl.skAlphaSig.Set(1)
		ctrl.setPhase(skeletonPhaseExiting)
		ctrl.loop.Start()
	}
}

func (ctrl *crossFadeCtrl) onFrame(f ui.Frame) bool {
	dt := f.Delta
	if dt < 0 {
		dt = 0
	}
	switch ctrl.phase {
	case skeletonPhaseExiting:
		if ui.Untrack(ctrl.isReduced) {
			ctrl.settleContent()
			return false
		}
		ctrl.elapsed += dt
		t := float32(ctrl.elapsed.Seconds() / ctrl.fadeDur.Seconds())
		inv := max(float32(0), 1-t)
		alpha := inv * inv
		if t >= 1 || alpha <= skeletonFadeSnapEpsilon {
			ctrl.elapsed = 0
			ctrl.hasShownContent = true
			ctrl.skAlphaSig.Set(1)
			ctrl.contentAlphaSig.Set(0)
			ctrl.contentYSig.Set(ctrl.revealOffY)
			ctrl.setPhase(skeletonPhaseRevealing)
			return true
		}
		ctrl.skAlphaSig.Set(alpha)
		return true

	case skeletonPhaseRevealing:
		if ui.Untrack(ctrl.isReduced) {
			ctrl.settleContent()
			return false
		}
		ctrl.elapsed += dt
		t := float32(ctrl.elapsed.Seconds() / ctrl.revealDur.Seconds())
		if t >= 1 {
			ctrl.settleContent()
			return false
		}
		p := easeRevealProgress(t)
		ctrl.contentAlphaSig.Set(p)
		ctrl.contentYSig.Set(ctrl.revealOffY * (1 - p))
		return true

	default:
		return false
	}
}

// SkeletonCrossFade 渲染支持首屏 120ms 防快闪宽限期、原位退场再显影（零双曝光重影）
// 与减弱动效零帧瞬切的通用骨架屏容器；宽限期与稳态均严格 0fps 停钟。
func SkeletonCrossFade(spec SkeletonCrossFadeSpec) ui.Element {
	if spec.Loading == nil {
		if spec.Content != nil {
			spec.Content()
		}
		return ui.Element{}
	}
	c := ui.Current()
	r := theme.Reader()
	palReduced := theme.ReducedOf(r)
	isReduced := func() bool {
		if spec.Reduced != nil && spec.Reduced() {
			return true
		}
		return palReduced()
	}

	fadeDur := spec.FadeDuration
	if fadeDur <= 0 {
		fadeDur = defaultSkeletonFadeDur
	}
	revealDur := spec.RevealDuration
	if revealDur <= 0 {
		revealDur = defaultContentRevealDur
	}
	revealOffY := spec.RevealOffsetY
	if revealOffY == 0 {
		revealOffY = defaultContentRevealOffY
	} else if revealOffY < 0 {
		revealOffY = 0
	}
	initDelay := resolveGraceDelay(spec.InitialDelay)
	reloadDelay := resolveGraceDelay(spec.DelayShow)

	initLoading := ui.Untrack(spec.Loading)
	initPhase := skeletonPhaseContent
	if initLoading {
		if initDelay > 0 && c != nil {
			initPhase = skeletonPhasePending
		} else {
			initPhase = skeletonPhaseSkeleton
		}
	}

	ctrl := &crossFadeCtrl{
		ctx:             c,
		isReduced:       isReduced,
		initialDelay:    initDelay,
		reloadDelay:     reloadDelay,
		fadeDur:         fadeDur,
		revealDur:       revealDur,
		revealOffY:      revealOffY,
		slotSig:         ui.NewSignal(slotForPhase(initPhase)),
		skAlphaSig:      ui.NewSignal(float32(1)),
		contentAlphaSig: ui.NewSignal(float32(1)),
		contentYSig:     ui.NewSignal(float32(0)),
		phase:           initPhase,
		hasShownContent: !initLoading,
	}
	ctrl.loop = ui.OnFrame(ctrl.onFrame)
	ctrl.loop.Stop()

	if initPhase == skeletonPhasePending {
		ctrl.scheduleTimer(initDelay, skeletonPhasePending)
	}

	// 因为 ui.Watch 挂载期会同步回调一次首帧，所以用 firstWatch 跳过初始态避免构建期写信号。
	prevLoading := initLoading
	firstWatch := true
	ui.Watch(spec.Loading, func(nowLoading, _ bool) {
		if firstWatch {
			firstWatch = false
			prevLoading = nowLoading
			return
		}
		if nowLoading == prevLoading || ctrl.disposed {
			return
		}
		prevLoading = nowLoading
		ctrl.onLoadingChanged(nowLoading)
	})
	ui.OnCleanup(func() {
		ctrl.disposed = true
		ctrl.stopTimer()
		ctrl.loop.Stop()
	})

	boxAttrs := []s.Attr{s.Width(s.Fill), s.Position(s.Relative)}
	if spec.FillHeight {
		boxAttrs = append(boxAttrs, s.Grow(1), s.Height(s.Fill), s.MinHeight(0))
	}
	root := ui.Box()
	if spec.Key != "" {
		root.Key(spec.Key)
	}
	root.Style(boxAttrs...).Children(func() {
		ui.DynamicOn(ctrl.slotSig.Get, func(slot skeletonSlotKind) {
			switch slot {
			case skeletonSlotPending:
				pendingAttrs := []s.Attr{s.Width(s.Fill)}
				if spec.FillHeight {
					pendingAttrs = append(pendingAttrs, s.Grow(1), s.Height(s.Fill), s.MinHeight(0))
				}
				ui.Box().Key(spec.Key + "-sk-pending").Style(pendingAttrs...)

			case skeletonSlotSkeleton:
				if spec.Skeleton == nil {
					return
				}
				wrapAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						a := ctrl.skAlphaSig.Get()
						if a >= 0.999 {
							return s.Of()
						}
						return s.Opacity(a)
					}),
				}
				if spec.FillHeight {
					wrapAttrs = append(wrapAttrs, s.Grow(1), s.Height(s.Fill), s.MinHeight(0))
				}
				ui.Box().Key(spec.Key + "-sk-live").Role(ui.RoleStatus).Style(wrapAttrs...).Children(spec.Skeleton)

			default:
				contentAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						a := ctrl.contentAlphaSig.Get()
						y := ctrl.contentYSig.Get()
						if a >= 0.999 && y == 0 {
							return s.Of()
						}
						return s.Of(s.Opacity(a), s.Y(y))
					}),
				}
				if spec.FillHeight {
					contentAttrs = append(contentAttrs, s.Grow(1), s.Height(s.Fill), s.MinHeight(0))
				}
				ui.Box().Key(spec.Key + "-content").Style(contentAttrs...).Children(func() {
					if spec.Content != nil {
						spec.Content()
					}
				})
			}
		})
	})
	return root
}
