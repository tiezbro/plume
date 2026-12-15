// skeleton_crossfade.go 提供全站通用的原生骨架屏交叉淡出容器（SkeletonCrossFade），
// 在加载期间挂载结构化骨架占位并防止误闪空态；数据就绪后骨架执行 180ms EaseOutCubic 淡出卸载，
// 下层真实内容同步以 200ms EaseEnter + 4px 微升柔和显影；支持二次刷新防快闪延迟、减弱动效瞬切与稳态 0fps 停钟。
package feedback

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	defaultSkeletonFadeDur   = 180 * time.Millisecond
	defaultContentRevealDur  = 200 * time.Millisecond
	defaultContentRevealOffY = float32(4)
	skeletonFadeSnapEpsilon  = float32(0.015)
)

// SkeletonCrossFadeSpec 配置通用骨架屏交叉淡出与防快闪延迟参数。
type SkeletonCrossFadeSpec struct {
	Key            string
	Loading        func() bool
	Skeleton       func()
	Content        func()
	FadeDuration   time.Duration               // 骨架淡出时长，<=0 默认 180ms
	RevealDuration time.Duration               // 真实内容显影时长，<=0 默认 200ms
	RevealOffsetY  float32                     // 真实内容入场微升位移，0 默认 4px，负值表示无位移
	DelayShow      time.Duration               // 已展示内容后二次刷新超过该阈值才切出骨架（防快闪）
	FillHeight     bool                        // true 时容器铺满父高（Grow(1) + Height(Fill)）
	OverlayBg      func(theme.Palette) s.Color // 淡出遮罩层底色，空时默认 cur.Shell
	Reduced        func() bool                 // 可选额外减弱动效读源（自动与 theme.ReducedOf 叠加）
}

// easeOutCubicEaseEnter 近似 Arc UI EaseEnter (0.16, 1, 0.3, 1) 的快速平滑前载曲线，
// 零额外跨包依赖且保证 t∈[0,1] 单调平滑收敛至 1。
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

// SkeletonCrossFade 渲染支持首屏零误闪、180ms 骨架交叉淡出与 4px 内容显影的通用容器。
// 稳态（展示内容且淡出结束）严格 0fps 停钟，淡出遮罩层设置 PassThrough(true) 不拦截点击与滚轮。
func SkeletonCrossFade(spec SkeletonCrossFadeSpec) ui.Element {
	if spec.Loading == nil {
		if spec.Content != nil {
			spec.Content()
		}
		return ui.Element{}
	}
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

	initLoading := ui.Untrack(spec.Loading)
	showSkeletonSig := ui.NewSignal(initLoading)
	overlayMountedSig := ui.NewSignal(false)
	overlayAlphaSig := ui.NewSignal(float32(0))
	contentAlphaSig := ui.NewSignal(float32(1))
	contentYSig := ui.NewSignal(float32(0))

	// 状态机变量仅在主线程 OnFrame 与 Watch 回调读写，零锁。
	var (
		hasShownContent = !initLoading
		delayWaiting    bool
		delayElapsed    time.Duration
		fading          bool
		fadeElapsed     time.Duration
		revealing       bool
		revealElapsed   time.Duration
	)

	loop := ui.OnFrame(func(f ui.Frame) bool {
		dt := f.Delta
		if dt < 0 {
			dt = 0
		}
		if delayWaiting {
			delayElapsed += dt
			if delayElapsed >= spec.DelayShow {
				delayWaiting = false
				delayElapsed = 0
				fading = false
				revealing = false
				overlayMountedSig.Set(false)
				overlayAlphaSig.Set(0)
				contentAlphaSig.Set(1)
				contentYSig.Set(0)
				showSkeletonSig.Set(true)
				return false
			}
			return true
		}

		needNext := false
		if fading {
			if ui.Untrack(isReduced) {
				fading = false
				overlayAlphaSig.Set(0)
				overlayMountedSig.Set(false)
			} else {
				fadeElapsed += dt
				t := float32(fadeElapsed.Seconds() / fadeDur.Seconds())
				inv := max(float32(0), 1-t)
				alpha := inv * inv * inv
				if t >= 1 || alpha <= skeletonFadeSnapEpsilon {
					fading = false
					overlayAlphaSig.Set(0)
					overlayMountedSig.Set(false)
				} else {
					overlayAlphaSig.Set(alpha)
					needNext = true
				}
			}
		}

		if revealing {
			if ui.Untrack(isReduced) {
				revealing = false
				contentAlphaSig.Set(1)
				contentYSig.Set(0)
			} else {
				revealElapsed += dt
				t := float32(revealElapsed.Seconds() / revealDur.Seconds())
				if t >= 1 {
					revealing = false
					contentAlphaSig.Set(1)
					contentYSig.Set(0)
				} else {
					p := easeRevealProgress(t)
					contentAlphaSig.Set(0.28 + 0.72*p)
					contentYSig.Set(revealOffY * (1 - p))
					needNext = true
				}
			}
		}

		return needNext
	})
	loop.Stop()

	prevLoading := initLoading
	firstWatch := true
	ui.Watch(spec.Loading, func(nowLoading, _ bool) {
		if firstWatch {
			firstWatch = false
			prevLoading = nowLoading
			return
		}
		if nowLoading == prevLoading {
			return
		}
		prevLoading = nowLoading

		if nowLoading {
			fading = false
			revealing = false
			overlayMountedSig.Set(false)
			overlayAlphaSig.Set(0)
			contentAlphaSig.Set(1)
			contentYSig.Set(0)
			if hasShownContent && spec.DelayShow > 0 {
				delayWaiting = true
				delayElapsed = 0
				loop.Start()
				return
			}
			delayWaiting = false
			loop.Stop()
			showSkeletonSig.Set(true)
			return
		}

		// loading: true -> false
		hasShownContent = true
		if delayWaiting {
			delayWaiting = false
			delayElapsed = 0
			loop.Stop()
			return
		}
		wasShowingSkeleton := showSkeletonSig.Peek()
		showSkeletonSig.Set(false)
		if !wasShowingSkeleton || ui.Untrack(isReduced) {
			fading = false
			revealing = false
			loop.Stop()
			overlayMountedSig.Set(false)
			overlayAlphaSig.Set(0)
			contentAlphaSig.Set(1)
			contentYSig.Set(0)
			return
		}
		fading = true
		fadeElapsed = 0
		revealing = true
		revealElapsed = 0
		overlayAlphaSig.Set(1)
		overlayMountedSig.Set(true)
		contentAlphaSig.Set(0.28)
		contentYSig.Set(revealOffY)
		loop.Start()
	})
	ui.OnCleanup(func() {
		delayWaiting = false
		fading = false
		revealing = false
		loop.Stop()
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
		ui.DynamicOn(showSkeletonSig.Get, func(showSk bool) {
			if showSk {
				if spec.Skeleton != nil {
					wrapAttrs := []s.Attr{s.Width(s.Fill)}
					if spec.FillHeight {
						wrapAttrs = append(wrapAttrs, s.Grow(1), s.Height(s.Fill), s.MinHeight(0))
					}
					ui.Box().Key(spec.Key + "-sk-live").Role(ui.RoleStatus).Style(wrapAttrs...).Children(spec.Skeleton)
				}
				return
			}
			contentAttrs := []s.Attr{
				s.Width(s.Fill),
				s.Dynamic(func() s.Attr {
					a := contentAlphaSig.Get()
					y := contentYSig.Get()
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
		})

		ui.Show(overlayMountedSig.Get, func() {
			bgFn := spec.OverlayBg
			if bgFn == nil {
				bgFn = func(cur theme.Palette) s.Color { return cur.Shell }
			}
			overlayAttrs := []s.Attr{
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
				s.Width(s.Fill), s.ZIndex(4),
				s.Background(theme.ColorOf(r, bgFn)),
				s.Dynamic(func() s.Attr {
					return s.Opacity(overlayAlphaSig.Get())
				}),
			}
			// 仅定高铺满容器裁剪到底部；自适应高度列表（如骨架淡出到短空态）按骨架自然高度完整淡出，防止腰斩截断。
			if spec.FillHeight {
				overlayAttrs = append(overlayAttrs, s.Bottom(0), s.Height(s.Fill), s.Overflow(s.Clip))
			}
			ui.Box().Key(spec.Key + "-sk-fade").Role(ui.RoleStatus).PassThrough(true).Style(overlayAttrs...).Children(func() {
				if spec.Skeleton != nil {
					spec.Skeleton()
				}
			})
		})
	})
	return root
}
