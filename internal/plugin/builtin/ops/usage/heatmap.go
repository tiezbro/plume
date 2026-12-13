// heatmap.go 构建不受时间区间限制（仅受供应商与搜索筛选）的 53 周按天活动热力图与热度分档。
package usage

import (
	"slices"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type dayAggregate struct {
	tokens   int64
	cost     float64
	requests int
}

func buildHeatmap(rows []pluginsdk.UsageSpendRecord, now time.Time, loc *time.Location) Heatmap {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	// 末尾列（week=52）包含今天所在自然周（周日=0..周六=6），起始日向前推 52 周至周日。
	endWeekSunday := today.AddDate(0, 0, -int(today.Weekday()))
	startSunday := endWeekSunday.AddDate(0, 0, -(HeatmapWeeks-1)*7)

	byDay := map[string]*dayAggregate{}
	for _, r := range rows {
		d := time.UnixMilli(r.CreatedAtMS).In(loc).Format("2006-01-02")
		agg := byDay[d]
		if agg == nil {
			agg = &dayAggregate{}
			byDay[d] = agg
		}
		agg.tokens += EffectiveTokens(r)
		agg.cost += safeCost(r.CostUSD)
		agg.requests++
	}

	hm := Heatmap{
		Weeks: HeatmapWeeks,
		Cells: make([]HeatmapCell, 0, HeatmapWeeks*7),
	}
	var nonZero []int64
	lastMonth := -1

	for w := 0; w < HeatmapWeeks; w++ {
		weekStart := startSunday.AddDate(0, 0, w*7)
		if m := int(weekStart.Month()); m != lastMonth {
			hm.MonthLabels = append(hm.MonthLabels, HeatmapMonthLabel{Week: w, Month: m})
			lastMonth = m
		}
		for wd := 0; wd < 7; wd++ {
			day := weekStart.AddDate(0, 0, wd)
			dateStr := day.Format("2006-01-02")
			cell := HeatmapCell{
				Date:     dateStr,
				Week:     w,
				Weekday:  wd,
				InFuture: day.After(today),
			}
			if !cell.InFuture {
				if agg := byDay[dateStr]; agg != nil {
					cell.Tokens = agg.tokens
					cell.Cost = agg.cost
					cell.Requests = agg.requests
					if agg.tokens > 0 {
						hm.ActiveDays++
						nonZero = append(nonZero, agg.tokens)
						if agg.tokens > hm.MaxTokens {
							hm.MaxTokens = agg.tokens
						}
					}
				}
			}
			hm.Cells = append(hm.Cells, cell)
		}
	}

	q1, q2, q3 := heatmapThresholds(nonZero)
	for i := range hm.Cells {
		c := &hm.Cells[i]
		if c.InFuture || c.Tokens <= 0 {
			c.Level = 0
			continue
		}
		switch {
		case c.Tokens <= q1:
			c.Level = 1
		case c.Tokens <= q2:
			c.Level = 2
		case c.Tokens <= q3:
			c.Level = 3
		default:
			c.Level = 4
		}
	}
	return hm
}

func heatmapThresholds(values []int64) (q1, q2, q3 int64) {
	if len(values) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	pick := func(p float64) int64 {
		idx := int(float64(len(sorted)-1) * p)
		idx = max(0, min(len(sorted)-1, idx))
		return sorted[idx]
	}
	return pick(0.25), pick(0.50), pick(0.75)
}
