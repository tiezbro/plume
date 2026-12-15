// surface_skeleton.go 为冷启动中的隔离 HTML 插件视图提供原生统一骨架屏覆盖层，
// 绘制于 ui.WebView 的 scene.OpHole 之后以彻底消除首帧白框闪烁，就绪卸载后严格 0fps 停钟。
package pluginui

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/theme"
)

const usageSettingsInitialHeight float32 = 640

func settingsFallbackHeight(pluginID string) float32 {
	if pluginID == "plume.usage" {
		return usageSettingsInitialHeight
	}
	return defaultSettingsHeight
}

func renderSurfaceLoadingSkeleton(r ui.Reader[theme.Palette], desc SurfaceDescriptor) {
	keyPrefix := "ext-wv-sk-" + desc.SurfaceID
	ui.Column().Key(keyPrefix).Role(ui.RoleStatus).Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		s.Width(s.Fill), s.Height(s.Fill), s.Gap(14), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := cur.Shell
			if desc.Slot == uischema.SlotSettings {
				bg = settingsCanvasColor(cur)
			}
			return s.Background(bg)
		}),
	).Children(func() {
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
		return s.Of(
			s.Background(surfaceCardColor(cur)),
			s.BorderColor(surfaceBorderColor(cur)),
			s.Radius(cur.RCard),
		)
	})

	// 顶部筛选工具条骨架（双行极简胶囊）
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(2, 2, 0, 2)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg1", Shape: feedback.SkeletonPill, Width: s.Px(220), Height: 28})
			ui.Spacer()
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-seg2", Shape: feedback.SkeletonPill, Width: s.Px(120), Height: 28})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn1", Shape: feedback.SkeletonPill, Width: s.Px(54), Height: 28})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-btn2", Shape: feedback.SkeletonPill, Width: s.Px(74), Height: 28})
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-sel", Shape: feedback.SkeletonRect, Width: s.Px(140), Height: 30, Radius: 8})
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-search", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 30, Radius: 8})
			})
		})
	})

	// 5 张 KPI 骨架卡（柔边纯净，无重线）
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		valPcts := []float32{66, 52, 60, 56, 62}
		for i, pct := range valPcts {
			ui.Column().Style(
				s.Grow(1), s.MinWidth(0), s.Padding(11, 12), s.Gap(6), s.BorderWidth(1), cardStyle,
			).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kl-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(46), Height: 10})
				feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-kv-%d", prefix, i), Shape: feedback.SkeletonRect, Width: s.Percent(pct), Height: 20, Radius: 5})
				feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-ks-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(74), Height: 10})
			})
		}
	})

	// 用量趋势堆叠柱图骨架卡（去底部多余横线，仅柔和柱条与图例）
	ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-ct", Shape: feedback.SkeletonText, Width: s.Px(88), Height: 14})
			ui.Spacer()
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs1", Shape: feedback.SkeletonPill, Width: s.Px(156), Height: 24})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-cs2", Shape: feedback.SkeletonPill, Width: s.Px(116), Height: 24})
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(168), s.Align(s.End), s.Justify(s.SpaceAround), s.Padding(12, 24, 4, 36)).Children(func() {
			barHeights := []float32{64, 108, 56, 134, 86, 102, 76}
			for i, h := range barHeights {
				feedback.Skeleton(feedback.SkeletonSpec{
					Key: fmt.Sprintf("%s-bar-%d", prefix, i), Shape: feedback.SkeletonRect,
					Width: s.Px(26), Height: h, Radius: 5,
				})
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg1", Shape: feedback.SkeletonPill, Width: s.Px(132), Height: 20})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg2", Shape: feedback.SkeletonPill, Width: s.Px(104), Height: 20})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-lg3", Shape: feedback.SkeletonPill, Width: s.Px(84), Height: 20})
		})
	})

	// 下方双环形图骨架卡（零分割横线）
	ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		for i := range 2 {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(14, 16), s.Gap(12), s.BorderWidth(1), cardStyle).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-dt-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Px(110), Height: 14})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(14)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{
						Key: fmt.Sprintf("%s-dr-%d", prefix, i), Shape: feedback.SkeletonRing,
						Width: s.Px(108), Height: 108, RingWidth: 15,
					})
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						feedback.SkeletonLines(fmt.Sprintf("%s-dl-%d", prefix, i), 4, 10, 9)
					})
				})
			})
		}
	})
}
