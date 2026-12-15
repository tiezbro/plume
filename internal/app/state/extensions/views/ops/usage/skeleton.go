// skeleton.go 提供 plume.usage 1:1 等比例原生统一骨架屏与首屏 180ms EaseOutCubic 交叉淡出覆盖层，
// 与真实 KPI、堆叠柱图、双环图、缓存未命中和 53 周热力图像素级对齐，减弱动效下零帧瞬切且稳态 0fps。
package usage

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/theme"
)

const usageSkeletonFadeDur = 180 * time.Millisecond

// buildUsageSkeleton 渲染与真实数据面板 1:1 等高的统一原生骨架屏（5 卡 KPI + 7 柱趋势 + 双环图 + 缓存未命中 + 53 周热力图）。
func buildUsageSkeleton(r ui.Reader[theme.Palette], prefix string) {
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(
			s.Background(usageCardBg(cur)),
			s.BorderColor(usageSkeletonCardBorder(cur)),
			s.Radius(cur.RCard),
		)
	})
	btnRad := r.Peek().RBtn

	ui.Column().Key(prefix).Role(ui.RoleStatus).Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		// 5 张等宽 KPI 骨架卡（精确 88px 高，与真实 KPI 卡片 1:1 对齐）
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8)).Children(func() {
			valPcts := []float32{64, 48, 58, 54, 62}
			for i, pct := range valPcts {
				ui.Column().Style(
					s.Grow(1), s.Basis(136), s.MinWidth(136), s.Height(88),
					s.Padding(11, 12), s.Justify(s.SpaceBetween), s.BorderWidth(1), cardStyle,
				).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kl-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(48), Height: 11})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kv-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Percent(pct), Height: 22, Radius: 5})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ks-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(72), Height: 10})
				})
			}
		})

		// 用量趋势堆叠柱图骨架卡（标题 28px + 7 柱舞台 207px + 图例 24px）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1), cardStyle).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ct", Shape: feedback.SkeletonText, Width: s.Px(68), Height: 14})
				ui.Spacer()
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs1", Shape: feedback.SkeletonRect, Width: s.Px(172), Height: 26, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs2", Shape: feedback.SkeletonRect, Width: s.Px(124), Height: 26, Radius: btnRad})
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(207), s.Align(s.End), s.Justify(s.SpaceAround), s.Padding(16, 24, 22, 48)).Children(func() {
				barHeights := []float32{74, 126, 66, 154, 98, 118, 86}
				for i, h := range barHeights {
					feedback.Skeleton(feedback.SkeletonSpec{
						Key: fmt.Sprintf("%s-bar-%d", prefix, i), Shape: feedback.SkeletonRect,
						Width: s.Px(28), Height: h, Radius: 5,
					})
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg1", Shape: feedback.SkeletonRect, Width: s.Px(148), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg2", Shape: feedback.SkeletonRect, Width: s.Px(112), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg3", Shape: feedback.SkeletonRect, Width: s.Px(88), Height: 22, Radius: 6})
			})
		})

		// 双环形图骨架卡（2 列等高，零多余横线）
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space12)).Children(func() {
			for i := range 2 {
				ui.Column().Style(
					s.Grow(1), s.Basis(280), s.MinWidth(280),
					s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1), cardStyle,
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-dt-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Px(116), Height: 14})
						if i == 0 {
							ui.Spacer()
							feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-db0", Shape: feedback.SkeletonPill, Width: s.Px(68), Height: 19})
							feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-db1", Shape: feedback.SkeletonPill, Width: s.Px(68), Height: 19})
						}
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14)).Children(func() {
						feedback.Skeleton(feedback.SkeletonSpec{
							Key: fmt.Sprintf("%s-dr-%d", prefix, i), Shape: feedback.SkeletonRing,
							Width: s.Px(120), Height: 120, RingWidth: 17,
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							feedback.SkeletonLines(fmt.Sprintf("%s-dl-%d", prefix, i), 5, 11, 10)
						})
					})
				})
			}
		})

		// 缓存未命中骨架卡（3 条错落占比条）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1), cardStyle).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-mt", Shape: feedback.SkeletonText, Width: s.Px(168), Height: 14})
			barPcts := []float32{76, 52, 30}
			lblPcts := []float32{28, 24, 22}
			ui.Column().Style(s.Width(s.Fill), s.Gap(15)).Children(func() {
				for i := range barPcts {
					ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
							feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ml-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(lblPcts[i]), Height: 11})
							ui.Spacer()
							feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ms-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Px(96), Height: 11})
						})
						feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-mb-%d", prefix, i), Shape: feedback.SkeletonPill, Width: s.Percent(barPcts[i]), Height: 7})
					})
				}
			})
		})

		// 53 周年度热力图骨架卡
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1), cardStyle).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ht", Shape: feedback.SkeletonText, Width: s.Percent(44), Height: 14})
					feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-hn", Shape: feedback.SkeletonText, Width: s.Percent(76), Height: 11})
				})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-hr", Shape: feedback.SkeletonText, Width: s.Px(132), Height: 14})
			})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-hg", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 104, Radius: 8})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space6)).Children(func() {
				for i := range 5 {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-sw-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Px(24), Height: 12, Radius: 3})
				}
			})
		})
	})
}

// buildSkeletonCrossFadeOverlay 在骨架屏切入真实数据面板时执行 180ms EaseOutCubic 平滑交叉淡出，
// 减弱动效下零帧跳过；淡出完毕立刻卸载并停止帧循环，确保稳态 0fps 且不拦截鼠标交互。
func buildSkeletonCrossFadeOverlay(r ui.Reader[theme.Palette], modeGet func() contentMode) {
	mounted := ui.NewSignal(false)
	fadeAlpha := ui.NewSignal(float32(0))
	reducedFn := theme.ReducedOf(r)

	fading := false
	var elapsed time.Duration
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if !fading {
			return false
		}
		if ui.Untrack(reducedFn) {
			fading = false
			fadeAlpha.Set(0)
			mounted.Set(false)
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
		}
		t := float32(elapsed.Seconds() / usageSkeletonFadeDur.Seconds())
		inv := max(float32(0), 1-t)
		alpha := inv * inv * inv
		if t >= 1 || alpha <= 0.015 {
			fading = false
			fadeAlpha.Set(0)
			mounted.Set(false)
			return false
		}
		fadeAlpha.Set(alpha)
		return true
	})
	loop.Stop()

	prevMode := ui.Untrack(modeGet)
	firstWatch := true
	ui.Watch(modeGet, func(cur, _ contentMode) {
		if firstWatch {
			firstWatch = false
			return
		}
		wasLoading := prevMode == modeInitialLoading
		prevMode = cur
		if cur == modeInitialLoading {
			fading = false
			elapsed = 0
			loop.Stop()
			fadeAlpha.Set(0)
			mounted.Set(false)
			return
		}
		if !wasLoading || ui.Untrack(reducedFn) {
			return
		}
		fadeAlpha.Set(1)
		mounted.Set(true)
		fading = true
		elapsed = 0
		loop.Start()
	})
	ui.OnCleanup(func() {
		fading = false
		loop.Stop()
	})

	ui.Show(mounted.Get, func() {
		ui.Box().Key("usage-skeleton-crossfade").PassThrough(true).Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
			s.ZIndex(30), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Background(usageSettingsCanvasBg(cur))
			}),
			s.Dynamic(func() s.Attr {
				return s.Opacity(fadeAlpha.Get())
			}),
		).Children(func() {
			buildUsageSkeleton(r, "usage-loading-skeleton-fade")
		})
	})
}
