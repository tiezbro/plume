// kpi.go 渲染顶部 5 张核心 KPI 指标卡片（原地零重建数值刷新）与缓存未命中分析卡片（4px 柔和单色占比条）。
package usage

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

const (
	missBarGrowDuration = 220 * time.Millisecond
	missBarMaxStagger   = 72 * time.Millisecond
	missBarStaggerStep  = 24 * time.Millisecond
)

// buildKPIGridSection 仅单次挂载 5 张等宽 KPI 卡片，后续数据刷新全部原地更新文案，
// 彻底杜绝销毁重建与延迟渐显造成的白洞闪烁。
func buildKPIGridSection(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	inkOf := func(cur theme.Palette) s.Color { return cur.Ink }
	okOf := func(cur theme.Palette) s.Color { return usageToneSuccess(cur) }
	accOf := func(cur theme.Palette) s.Color { return usageToneAccent(cur) }

	cards := []struct {
		key     string
		titleFn func() string
		valueFn func() string
		subFn   func() string
		accent  func(theme.Palette) s.Color
	}{
		{
			key:     "tokens",
			titleFn: func() string { return liveMsgs(c).UsageKpiTokens() },
			valueFn: func() string {
				_ = st.reportRevSig.Get()
				return formatCompactInt(st.report.KPI.TotalTokens)
			},
			subFn:  func() string { return liveMsgs(c).UsageKpiTokensSub() },
			accent: inkOf,
		},
		{
			key:     "reqs",
			titleFn: func() string { return liveMsgs(c).UsageKpiRequests() },
			valueFn: func() string {
				_ = st.reportRevSig.Get()
				return fmt.Sprintf("%d", st.report.KPI.RequestCount)
			},
			subFn: func() string {
				_ = st.reportRevSig.Get()
				return fmt.Sprintf("avg %s / req", formatCompactFloat(st.report.KPI.AvgTokensPerReq))
			},
			accent: inkOf,
		},
		{
			key:     "cost",
			titleFn: func() string { return liveMsgs(c).UsageKpiCost() },
			valueFn: func() string {
				_ = st.reportRevSig.Get()
				k := st.report.KPI
				return formatCost(k.TotalCost, k.HasUnpriced)
			},
			subFn: func() string {
				_ = st.reportRevSig.Get()
				k := st.report.KPI
				if k.HasUnpriced {
					return liveMsgs(c).UsageKpiUnpricedHint()
				}
				return fmt.Sprintf("avg %s / req", formatCost(k.AvgCostPerReq, false))
			},
			accent: inkOf,
		},
		{
			key:     "hit",
			titleFn: func() string { return liveMsgs(c).UsageKpiCacheHit() },
			valueFn: func() string {
				_ = st.reportRevSig.Get()
				k := st.report.KPI
				if !k.CacheHitValid {
					return "—"
				}
				return fmt.Sprintf("%.1f%%", k.CacheHitRate*100)
			},
			subFn: func() string {
				_ = st.reportRevSig.Get()
				return fmt.Sprintf("read %s", formatCompactInt(st.report.KPI.CacheReadTokens))
			},
			accent: okOf,
		},
		{
			key:     "speed",
			titleFn: func() string { return liveMsgs(c).UsageKpiSpeed() },
			valueFn: func() string {
				_ = st.reportRevSig.Get()
				k := st.report.KPI
				if k.SpeedSamples <= 0 {
					return "—"
				}
				return fmt.Sprintf("%.1f tok/s", k.OutputSpeedTPS)
			},
			subFn: func() string {
				_ = st.reportRevSig.Get()
				k := st.report.KPI
				if k.FirstTokenCount <= 0 {
					return "TTFT —"
				}
				return fmt.Sprintf("TTFT %s", formatDurationMS(int64(math.Round(k.AvgFirstTokenMS))))
			},
			accent: accOf,
		},
	}

	ui.Row().Key("usage-kpi-grid").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8)).Children(func() {
		for _, item := range cards {
			card := item
			hovered := ui.NewSignal(false)
			ui.Column().Key("usage-kpi-"+card.key).Style(
				s.Grow(1), s.Basis(136), s.MinWidth(136), s.MinHeight(88),
				s.Padding(11, 12), s.Gap(theme.Space4), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					borderCol := usageCardBorder(cur)
					if hovered.Get() {
						borderCol = cur.LineSoft.Mix(seriesColorAt(cur, 0), 0.32)
					}
					return s.Of(
						s.Radius(cur.RCard),
						s.Background(usageCardBg(cur)),
						s.BorderColor(borderCol),
						theme.HoverAttr(cur.Animating || cur.Reduced),
					)
				}),
			).OnHover(func(in bool) {
				if hovered.Peek() != in {
					hovered.Set(in)
				}
			}).Children(func() {
				ui.Text(card.titleFn).Style(
					s.FontSize(theme.FontLabel), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				ui.Text(card.valueFn).Style(
					s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
					s.FontFeatures("tnum"),
					s.TextColor(theme.ColorOf(r, card.accent)), s.SingleLine(true),
				)
				ui.Text(card.subFn).Style(
					s.FontSize(theme.FontMicro), s.SingleLine(true),
					s.FontFeatures("tnum"),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
		}
	})
}

func buildCacheMissCard(st *usageViewState, c *ui.Context) {
	r := theme.Reader()
	ui.Column().Key("usage-miss-card").Style(
		s.Width(s.Fill), s.Padding(14, 16), s.Gap(theme.Space12), s.BorderWidth(1),
		usageCardStyle(r),
	).Children(func() {
		ui.DynamicOn(st.reportRevSig.Get, func(uint64) {
			cm := st.report.CacheMiss
			instant := st.lastRevealInstant
			ui.Row().Key("usage-miss-hdr").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true),
			).Children(func() {
				ui.Text(func() string { return liveMsgs(c).UsageMissTitle() }).Style(
					s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.Grow(1), s.MinWidth(0),
				)
				if cm.MissCount > 0 {
					buildSoftBadge("usage-miss-tokens-badge", func() string {
						return fmt.Sprintf("%s (%.1f%%)", formatCompactInt(cm.TotalMissTokens), cm.MissRate*100)
					}, softBadgeWarning)
					buildSoftBadge("usage-miss-cost-badge", func() string {
						return fmt.Sprintf("+%s", formatCost(cm.TotalMissCost, false))
					}, softBadgeDanger)
				}
			})

			if cm.MissCount == 0 {
				ui.Text(func() string { return liveMsgs(c).UsageMissEmpty() }).Style(
					s.FontSize(theme.FontSmall),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				return
			}

			ui.Column().Key("usage-miss-list").Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
				rowIdx := 0
				for i, rowStat := range cm.ByCause {
					if rowStat.Count == 0 {
						continue
					}
					buildCacheMissRow(r, c, i, rowIdx, rowStat, instant)
					rowIdx++
				}
			})
		})
	})
}

func buildCacheMissRow(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	origIdx, rowIdx int,
	rowStat cacheMissCauseStat,
	instant bool,
) {
	cause := rowStat.Cause
	frac := max(float32(0.02), min(float32(1), float32(rowStat.Share)))
	hovered := ui.NewSignal(false)

	ui.Column().Key(fmt.Sprintf("usage-miss-row-%d", origIdx)).Style(
		s.Width(s.Fill), s.Padding(6, 8), s.Radius(8), s.Gap(5),
		s.Dynamic(func() s.Attr {
			cur := r.Get()
			// 显式传入 set=true 的零透明度底色，避免悬停移出后过渡底色残留。
			bg := cur.Ink.Alpha(0)
			if hovered.Get() {
				bg = cur.Ink.Alpha(0.04)
			}
			return s.Of(s.Background(bg), theme.HoverAttr(cur.Animating || cur.Reduced))
		}),
	).OnHover(func(in bool) {
		if hovered.Peek() != in {
			hovered.Set(in)
		}
	}).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Text(func() string { return missCauseLabel(liveMsgs(c), cause) }).Style(
				s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			)
			ui.Text(fmt.Sprintf("%dx · %s (%.1f%%) · +%s",
				rowStat.Count, formatCompactInt(rowStat.MissTokens), rowStat.Share*100, formatCost(rowStat.MissCost, false),
			)).Style(
				s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				s.NoWrap(true), s.NoShrink(true),
			)
		})
		drawSlimMissBar(r, fmt.Sprintf("usage-miss-bar-%d", origIdx), frac, rowIdx, instant, hovered)
	})
}

// drawSlimMissBar 绘制 4px 纤细单色缓存未命中占比条（220ms 紧凑错峰横向生长，稳态 0fps）。
func drawSlimMissBar(
	r ui.Reader[theme.Palette],
	key string,
	frac float32,
	rowIdx int,
	instant bool,
	hovered *ui.Signal[bool],
) {
	bar := ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(4))
	theme.RepaintOn(bar, r)
	firstHover := true
	ui.Watch(hovered.Get, func(_, _ bool) {
		if firstHover {
			firstHover = false
			return
		}
		bar.Repaint()
	})
	delay := min(missBarMaxStagger, time.Duration(rowIdx)*missBarStaggerStep)
	totalDur := delay + missBarGrowDuration
	delayFrac := float32(delay.Seconds() / totalDur.Seconds())
	readProg := startEntranceProgress(bar, totalDur, instant, theme.ReducedOf(r))

	bar.Draw(func(pt *ui.Painter, rect ui.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		cur := r.Peek()
		rad := rect.H * 0.5
		pt.Fill(rect, cur.Ink.Alpha(0.05), rad)

		u := readProg()
		scaleX := float32(1)
		alpha := float32(1)
		if u < 1 {
			localU := float32(0)
			if delayFrac < 1 && u > delayFrac {
				localU = (u - delayFrac) / (1 - delayFrac)
			}
			eased := usageEaseOut(localU)
			scaleX = 0.15 + 0.85*eased
			alpha = 0.92 + 0.08*eased
		}
		fillW := max(rect.H, rect.W*frac*scaleX)
		if fillW > rect.W {
			fillW = rect.W
		}
		fillCol := usageMissBarColor(cur)
		if hovered.Peek() {
			alpha *= 0.90
		}
		pt.Fill(ui.Rect{X: rect.X, Y: rect.Y, W: fillW, H: rect.H}, fillCol.Alpha(alpha), rad)
	})
}
