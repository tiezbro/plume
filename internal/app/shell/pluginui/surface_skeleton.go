// surface_skeleton.go 为冷启动中的隔离 HTML 插件视图提供原生统一骨架屏覆盖层，
// 绘制于 ui.WebView 的 scene.OpHole 之后以彻底消除首帧白框闪烁，就绪后以 180ms 丝滑淡出卸载并严格 0fps 停钟。
package pluginui

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/theme"
)

const (
	// usageSettingsInitialHeight 贴近使用统计页真实全量高度，避免首次就绪时外层设置滚动条剧烈抽搐。
	usageSettingsInitialHeight float32 = 1180
	surfaceSkeletonFadeDur             = 180 * time.Millisecond
)

func settingsFallbackHeight(pluginID string) float32 {
	if pluginID == "plume.usage" {
		return usageSettingsInitialHeight
	}
	return defaultSettingsHeight
}

// renderSurfaceLoadingOverlay 在 WebView 未就绪时叠加原生骨架屏，并在 IsSurfaceReady 置位后
// 执行 180ms EaseOutCubic 平滑交叉淡出（减弱动效下零帧瞬切），淡出结束彻底卸载确保稳态 0fps。
func renderSurfaceLoadingOverlay(
	r ui.Reader[theme.Palette],
	mgr *Manager,
	ver *ui.Signal[uint64],
	desc SurfaceDescriptor,
) {
	initialReady := mgr.IsSurfaceReady(desc.SurfaceID)
	mounted := ui.NewSignal(!initialReady)
	fadeAlpha := ui.NewSignal(float32(1))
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
		t := float32(elapsed.Seconds() / surfaceSkeletonFadeDur.Seconds())
		inv := max(float32(0), 1-t)
		alpha := inv * inv * inv
		if t >= 1 || alpha <= 0.015 {
			fading = false
			fadeAlpha.Set(0)
			mounted.Set(false)
			return false
		}
		// EaseOutCubic：前段轻快掀开，尾段低于 1.5% 立刻吸附归零并卸载停钟，杜绝残留极微 alpha。
		fadeAlpha.Set(alpha)
		return true
	})
	loop.Stop()

	prevReady := initialReady
	firstWatch := true
	ui.Watch(ver.Get, func(_, _ uint64) {
		if firstWatch {
			firstWatch = false
			return
		}
		nowReady := mgr.IsSurfaceReady(desc.SurfaceID)
		if nowReady == prevReady {
			return
		}
		prevReady = nowReady
		if !nowReady {
			fading = false
			elapsed = 0
			loop.Stop()
			fadeAlpha.Set(1)
			mounted.Set(true)
			return
		}
		if !mounted.Peek() {
			return
		}
		if ui.Untrack(reducedFn) {
			fading = false
			loop.Stop()
			fadeAlpha.Set(0)
			mounted.Set(false)
			return
		}
		fading = true
		elapsed = 0
		loop.Start()
	})
	ui.OnCleanup(func() {
		fading = false
		loop.Stop()
	})

	ui.Show(mounted.Get, func() {
		renderSurfaceLoadingSkeletonWithOpacity(r, desc, fadeAlpha)
	})
}

func renderSurfaceLoadingSkeleton(r ui.Reader[theme.Palette], desc SurfaceDescriptor) {
	renderSurfaceLoadingSkeletonWithOpacity(r, desc, nil)
}

func renderSurfaceLoadingSkeletonWithOpacity(
	r ui.Reader[theme.Palette],
	desc SurfaceDescriptor,
	fadeAlpha *ui.Signal[float32],
) {
	keyPrefix := "ext-wv-sk-" + desc.SurfaceID
	attrs := []s.Attr{
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := cur.Shell
			if desc.Slot == uischema.SlotSettings {
				bg = settingsCanvasColor(cur)
			}
			return s.Background(bg)
		}),
	}
	if fadeAlpha != nil {
		attrs = append(attrs, s.Dynamic(func() s.Attr {
			return s.Opacity(fadeAlpha.Get())
		}))
	}
	ui.Column().Key(keyPrefix).Role(ui.RoleStatus).Style(attrs...).Children(func() {
		if desc.PluginID == "plume.usage" {
			renderUsageNativeSkeleton(r, keyPrefix)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space4, 0), s.Gap(theme.Space12)).Children(func() {
			feedback.SkeletonCard(keyPrefix+"-c1", 3)
			feedback.SkeletonCard(keyPrefix+"-c2", 2)
		})
	})
}

func renderUsageNativeSkeleton(r ui.Reader[theme.Palette], prefix string) {
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		// 骨架卡片略微提清浅色边框对比度，使 5 张 KPI 骨架卡与趋势卡轮廓清晰利落、与真实卡片 1:1 对齐。
		borderCol := s.RGBA(15, 23, 42, 0.075).Mix(cur.LineSoft, cur.DarkMix)
		return s.Of(
			s.Background(surfaceCardColor(cur)),
			s.BorderColor(borderCol),
			s.Radius(cur.RCard),
		)
	})
	btnRad := r.Peek().RBtn

	// 外层精确复刻 usage/ui 的 .usage-root { padding: 2px 2px 12px; gap: 14px; }，实现首屏零位移衔接。
	ui.Column().Style(s.Width(s.Fill), s.Padding(2, 2, 12, 2), s.Gap(14)).Children(func() {
		// 顶部筛选工具条骨架：2 行、31px + 8px + 30px = 69px（与真实 .segmented 精确对齐，使 KPI 顶沿同为 85px）。
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(31), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg1", Shape: feedback.SkeletonRect, Width: s.Px(244), Height: 30, Radius: btnRad})
				ui.Spacer()
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg2", Shape: feedback.SkeletonRect, Width: s.Px(138), Height: 30, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn1", Shape: feedback.SkeletonRect, Width: s.Px(46), Height: 28, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn2", Shape: feedback.SkeletonRect, Width: s.Px(76), Height: 28, Radius: btnRad})
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-sel", Shape: feedback.SkeletonRect, Width: s.Px(140), Height: 30, Radius: btnRad})
				ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-search", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 30, Radius: btnRad})
				})
			})
		})

		// 5 张等宽 KPI 骨架卡（精确 88px 高，与真实 .kpi-card 像素级对齐）
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			valPcts := []float32{64, 48, 58, 54, 62}
			for i, pct := range valPcts {
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.Height(88), s.Padding(11, 12), s.Justify(s.SpaceBetween), s.BorderWidth(1), cardStyle,
				).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kl-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(48), Height: 11})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kv-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Percent(pct), Height: 22, Radius: 5})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ks-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(72), Height: 10})
				})
			}
		})

		// 用量趋势堆叠柱图骨架卡（header 28px + 柱区 207px + 图例 24px = 精确对齐真实 313px 卡片）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Align(s.Center), s.Gap(8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ct", Shape: feedback.SkeletonText, Width: s.Px(68), Height: 14})
				ui.Spacer()
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs1", Shape: feedback.SkeletonRect, Width: s.Px(192), Height: 26, Radius: btnRad})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs2", Shape: feedback.SkeletonRect, Width: s.Px(174), Height: 26, Radius: btnRad})
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(207), s.Align(s.End), s.Justify(s.SpaceAround), s.Padding(14, 24, 22, 48)).Children(func() {
				barHeights := []float32{74, 126, 66, 154, 98, 118, 86}
				for i, h := range barHeights {
					feedback.Skeleton(feedback.SkeletonSpec{
						Key: fmt.Sprintf("%s-bar-%d", prefix, i), Shape: feedback.SkeletonRect,
						Width: s.Px(28), Height: h, Radius: 5,
					})
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Gap(6)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg1", Shape: feedback.SkeletonRect, Width: s.Px(148), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg2", Shape: feedback.SkeletonRect, Width: s.Px(118), Height: 22, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg3", Shape: feedback.SkeletonRect, Width: s.Px(96), Height: 22, Radius: 6})
			})
		})

		// 下方双环形图骨架卡（2 列等高，零分割横线）
		ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			for i := range 2 {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-dt-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Px(116), Height: 14})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14)).Children(func() {
						feedback.Skeleton(feedback.SkeletonSpec{
							Key: fmt.Sprintf("%s-dr-%d", prefix, i), Shape: feedback.SkeletonRing,
							Width: s.Px(120), Height: 120, RingWidth: 16,
						})
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							feedback.SkeletonLines(fmt.Sprintf("%s-dl-%d", prefix, i), 5, 11, 9)
						})
					})
				})
			}
		})

		// 缓存未命中与年度热力图占位卡（撑住完整页面纵深，防止外层滚动条突跳）
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-mt", Shape: feedback.SkeletonText, Width: s.Px(168), Height: 14})
			feedback.SkeletonLines(prefix+"-ml", 3, 11, 14)
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ht", Shape: feedback.SkeletonText, Width: s.Px(160), Height: 14})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-hg", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 104, Radius: 8})
		})
	})
}
