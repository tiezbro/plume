// visuals.go 定义 plume.usage 的 Satin 10 阶柔和色板、设置页融底卡片表面、
// 柔和状态徽标、毛玻璃跟随浮窗容器与稳态 0fps 图表入场缓出原语。
package usage

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// usageCardBg 返回与设置页原生卡片一致的连续明暗混合卡片底色（浅色纯白，深色平滑过渡至 cur.Card）。
func usageCardBg(cur theme.Palette) s.Color {
	return s.RGB(255, 255, 255).Mix(cur.Card, cur.DarkMix)
}

// usageCardBorder 返回与设置页原生卡片一致的柔和低对比度细边框色。
func usageCardBorder(cur theme.Palette) s.Color {
	return s.RGBA(15, 23, 42, 0.055).Mix(cur.LineSoft, cur.DarkMix)
}

// usageSkeletonCardBorder 略微提清浅色骨架卡片轮廓，使骨架屏与真实卡片边界清晰对齐。
func usageSkeletonCardBorder(cur theme.Palette) s.Color {
	return s.RGBA(15, 23, 42, 0.075).Mix(cur.LineSoft, cur.DarkMix)
}

// usageSettingsCanvasBg 返回与设置弹窗右侧画布一致的连续明暗混合底色，供骨架淡出层无缝融底。
func usageSettingsCanvasBg(cur theme.Palette) s.Color {
	return s.RGB(250, 251, 252).Mix(cur.Shell, cur.DarkMix)
}

func usageCardStyle(r ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(
			s.Radius(cur.RCard),
			s.Background(usageCardBg(cur)),
			s.BorderColor(usageCardBorder(cur)),
		)
	})
}

// chartSeriesColors 复用全站 10 阶 Satin 柔和色板令牌（Oklab 空间随 pal.DarkMix 平滑插值）。
func chartSeriesColors(pal theme.Palette) [10]s.Color {
	return theme.ChartColors10(pal)
}

func seriesColorAt(pal theme.Palette, idx int) s.Color {
	cols := chartSeriesColors(pal)
	if idx < 0 {
		idx = 0
	}
	return cols[idx%len(cols)]
}

// timingStageColorAt 返回耗时构成 4 段柔和配色：晴空蓝（s4）/ 薰衣草紫（s2）/ 沉稳靛蓝（s0）/ 海沫青（s1）。
func timingStageColorAt(pal theme.Palette, idx int) s.Color {
	cols := chartSeriesColors(pal)
	order := [4]s.Color{cols[4], cols[2], cols[0], cols[1]}
	if idx < 0 {
		idx = 0
	}
	return order[idx%len(order)]
}

func usageToneSuccess(pal theme.Palette) s.Color {
	return theme.ChartSoftTones(pal).Success
}

func usageToneAccent(pal theme.Palette) s.Color {
	return theme.ChartSoftTones(pal).Accent
}

func usageToneAmber(pal theme.Palette) s.Color {
	return theme.ChartSoftTones(pal).Amber
}

func usageToneCoral(pal theme.Palette) s.Color {
	return theme.ChartSoftTones(pal).Coral
}

func usageMissBarColor(pal theme.Palette) s.Color {
	return theme.ChartSoftTones(pal).MissBar
}

func usageGridLineColor(pal theme.Palette) s.Color {
	return pal.Ink.Alpha(theme.Lerp(0.06, 0.08, pal.DarkMix))
}

func usageHoverRailColor(pal theme.Palette) s.Color {
	return seriesColorAt(pal, 0).Alpha(theme.Lerp(0.07, 0.13, pal.DarkMix))
}

func usageHighlightColor(col s.Color, darkMix float32) s.Color {
	return col.MixOklab(s.RGB(255, 255, 255), theme.Lerp(0.05, 0.10, darkMix))
}

// heatmapLevelColors 生成 53 周活动热力图 5 档清透靛蓝梯度（空档低透墨灰，L1-L4 按 s0 与卡片底色逐阶混色）。
func heatmapLevelColors(pal theme.Palette) [5]s.Color {
	empty := pal.Ink.Alpha(theme.Lerp(0.06, 0.09, pal.DarkMix))
	s0 := seriesColorAt(pal, 0)
	card := usageCardBg(pal)
	return [5]s.Color{
		empty,
		card.Mix(s0, theme.Lerp(0.22, 0.26, pal.DarkMix)),
		card.Mix(s0, theme.Lerp(0.44, 0.48, pal.DarkMix)),
		card.Mix(s0, theme.Lerp(0.70, 0.72, pal.DarkMix)),
		s0,
	}
}

type softBadgeTone uint8

const (
	softBadgeNeutral softBadgeTone = iota
	softBadgeSuccess
	softBadgeInfo
	softBadgeWarning
	softBadgeDanger
)

func buildSoftBadge(key string, textFn func() string, tone softBadgeTone) {
	r := theme.Reader()
	ui.Row().Key(key).Style(
		s.Align(s.Center), s.Padding(2, 7), s.Radius(999), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg, fg := resolveSoftBadgeColors(cur, tone)
			return s.Of(s.Background(bg), s.TextColor(fg))
		}),
	).Children(func() {
		ui.Text(textFn).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.NoWrap(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				_, fg := resolveSoftBadgeColors(cur, tone)
				return fg
			})),
		)
	})
}

func resolveSoftBadgeColors(cur theme.Palette, tone softBadgeTone) (bg, fg s.Color) {
	switch tone {
	case softBadgeSuccess:
		fg = usageToneSuccess(cur)
		return fg.Alpha(0.14), fg
	case softBadgeInfo:
		fg = usageToneAccent(cur)
		return fg.Alpha(0.14), fg
	case softBadgeWarning:
		fg = usageToneAmber(cur)
		return fg.Alpha(0.16), fg
	case softBadgeDanger:
		fg = usageToneCoral(cur)
		return fg.Alpha(0.15), fg
	default:
		return cur.Ink.Alpha(0.06), cur.InkMuted
	}
}

// buildChartPopover 渲染毛玻璃跟随浮窗容器（PassThrough 零抢占悬停），供堆叠柱图与 53 周热力图复用。
func buildChartPopover(key string, left, top float32, children func()) {
	box := primitive.Surface(primitive.SurfaceSpec{
		Key:          key,
		Tone:         primitive.SurfaceGlass,
		CustomRadius: 9,
		Blur:         primitive.BlurSubtle,
		Border:       primitive.BorderFloat,
		Shadow:       primitive.ShadowPopover,
		Padding:      s.Padding(8, 10),
		Gap:          theme.Space4,
		ExtraStyle: []s.Attr{
			s.Position(s.Absolute),
			s.Left(left),
			s.Top(top),
			s.ZIndex(20),
			s.MinWidth(156),
			s.MaxWidth(248),
		},
		Children: children,
	})
	box.PassThrough(true).Role(ui.RoleStatus)
}

// usageEaseOut 以三次缓出近似 cubic-bezier(0.22, 1, 0.36, 1)。
func usageEaseOut(u float32) float32 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	inv := 1 - u
	return 1 - inv*inv*inv
}

// startEntranceProgress 为自绘图表提供单次 0→1 线性时间进度读取器（内部再按局部延迟映射缓出）：
// 首次静默揭幕或减弱动效下直接返回 1.0 且零帧循环；播放完毕达 1.0 立即返回 false 停钟（稳态严格 0fps）。
// 进度由主线程普通局部变量持有，Draw 回调严禁调用任何 Signal.Get()，避免订阅泄漏。
func startEntranceProgress(el ui.Element, dur time.Duration, instant bool, isReduced func() bool) func() float32 {
	if instant || dur <= 0 || (isReduced != nil && ui.Untrack(isReduced)) {
		return func() float32 { return 1 }
	}
	progress := float32(0)
	var elapsed time.Duration
	loop := ui.OnFrame(func(f ui.Frame) bool {
		if isReduced != nil && ui.Untrack(isReduced) {
			progress = 1
			el.Repaint()
			return false
		}
		if f.Delta > 0 {
			elapsed += f.Delta
		}
		u := float32(elapsed.Seconds() / dur.Seconds())
		if u >= 1 {
			progress = 1
			el.Repaint()
			return false
		}
		progress = u
		el.Repaint()
		return true
	})
	ui.OnCleanup(func() {
		loop.Stop()
	})
	return func() float32 { return progress }
}
