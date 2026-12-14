// kpi.go 渲染顶部 5 张核心 KPI 指标卡片与缓存未命中分析卡片（>= 1024 Token 归因及水平占比条）。
package usage

import (
	"fmt"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

func buildKPIGridSection(st *usageViewState, c *ui.Context) {
	ui.DynamicOn(st.reportRevSig.Get, func(uint64) {
		buildKPIGrid(c, st.report.KPI)
	})
}

func buildKPIGrid(c *ui.Context, k kpiStats) {
	r := theme.Reader()
	costVal := formatCost(k.TotalCost, k.HasUnpriced)
	costSubFn := func() string {
		if k.HasUnpriced {
			return liveMsgs(c).UsageKpiUnpricedHint()
		}
		return fmt.Sprintf("avg %s / req", formatCost(k.AvgCostPerReq, false))
	}
	hitVal := "—"
	if k.CacheHitValid {
		hitVal = fmt.Sprintf("%.1f%%", k.CacheHitRate*100)
	}
	hitSub := fmt.Sprintf("read %s", formatCompactInt(k.CacheReadTokens))

	speedVal := "—"
	if k.SpeedSamples > 0 {
		speedVal = fmt.Sprintf("%.1f tok/s", k.OutputSpeedTPS)
	}
	ttftSub := "TTFT —"
	if k.FirstTokenCount > 0 {
		ttftSub = fmt.Sprintf("TTFT %s", formatDurationMS(int64(math.Round(k.AvgFirstTokenMS))))
	}

	inkOf := func(cur theme.Palette) s.Color { return cur.Ink }
	okOf := func(cur theme.Palette) s.Color { return cur.Ok }
	accOf := func(cur theme.Palette) s.Color { return cur.Accent }

	cards := []struct {
		key     string
		titleFn func() string
		value   string
		subFn   func() string
		accent  func(theme.Palette) s.Color
	}{
		{
			key:     "tokens",
			titleFn: func() string { return liveMsgs(c).UsageKpiTokens() },
			value:   formatCompactInt(k.TotalTokens),
			subFn:   func() string { return liveMsgs(c).UsageKpiTokensSub() },
			accent:  inkOf,
		},
		{
			key:     "reqs",
			titleFn: func() string { return liveMsgs(c).UsageKpiRequests() },
			value:   fmt.Sprintf("%d", k.RequestCount),
			subFn:   func() string { return fmt.Sprintf("avg %s / req", formatCompactFloat(k.AvgTokensPerReq)) },
			accent:  inkOf,
		},
		{
			key:     "cost",
			titleFn: func() string { return liveMsgs(c).UsageKpiCost() },
			value:   costVal,
			subFn:   costSubFn,
			accent:  inkOf,
		},
		{
			key:     "hit",
			titleFn: func() string { return liveMsgs(c).UsageKpiCacheHit() },
			value:   hitVal,
			subFn:   func() string { return hitSub },
			accent:  okOf,
		},
		{
			key:     "speed",
			titleFn: func() string { return liveMsgs(c).UsageKpiSpeed() },
			value:   speedVal,
			subFn:   func() string { return ttftSub },
			accent:  accOf,
		},
	}

	ui.Row().Key("usage-kpi-grid").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8)).Children(func() {
		for _, item := range cards {
			card := item
			ui.Column().Key("usage-kpi-"+card.key).Style(
				s.Grow(1), s.Basis(136), s.MinWidth(136),
				s.Padding(theme.Space12), s.Gap(theme.Space4), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Text(card.titleFn).Style(
					s.FontSize(theme.FontLabel), s.SingleLine(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				ui.Text(card.value).Style(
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
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space12), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.DynamicOn(st.reportRevSig.Get, func(uint64) {
			cm := st.report.CacheMiss
			ui.Row().Key("usage-miss-hdr").Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true),
			).Children(func() {
				ui.Text(func() string { return liveMsgs(c).UsageMissTitle() }).Style(
					s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.Grow(1), s.MinWidth(0),
				)
				if cm.MissCount > 0 {
					display.Badge(display.BadgeSpec{
						Key: "usage-miss-tokens-badge",
						Text: func() string {
							return fmt.Sprintf("%s (%.1f%%)", formatCompactInt(cm.TotalMissTokens), cm.MissRate*100)
						},
						Tone: display.BadgeWarning,
					})
					display.Badge(display.BadgeSpec{
						Key:  "usage-miss-cost-badge",
						Text: func() string { return fmt.Sprintf("+%s", formatCost(cm.TotalMissCost, false)) },
						Tone: display.BadgeDanger,
					})
				}
			})

			if cm.MissCount == 0 {
				ui.Text(func() string { return liveMsgs(c).UsageMissEmpty() }).Style(
					s.FontSize(theme.FontSmall),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				return
			}

			ui.Column().Key("usage-miss-list").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				for i, rowStat := range cm.ByCause {
					if rowStat.Count == 0 {
						continue
					}
					cause := rowStat.Cause
					pct := max(float32(2), min(float32(100), float32(rowStat.Share*100)))
					ui.Column().Key(fmt.Sprintf("usage-miss-row-%d", i)).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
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
						ui.Box().Style(
							s.Width(s.Fill), s.Height(6), s.Radius(3), s.Overflow(s.Clip),
							s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink.Alpha(0.08) })),
						).Children(func() {
							ui.Box().Style(
								s.Height(s.Fill), s.Width(s.Percent(pct)), s.Radius(3),
								s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
							)
						})
					})
				}
			})
		})
	})
}
