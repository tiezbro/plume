// aggregate.go 实现使用统计的区间解析、供应商/搜索过滤、核心汇总入口与 5 格 KPI 计算。
package usage

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func safeCost(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}

// ResolveRange 根据 Filter 解析闭区间 [fromMs, toMs]（0 表示不限）与是否按小时分桶。
func ResolveRange(f Filter) (fromMs, toMs int64, hourly bool, ok bool) {
	loc := f.Location
	if loc == nil {
		loc = time.Local
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.In(loc)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	dayEnd := dayStart.Add(24*time.Hour - time.Millisecond)

	switch f.Range {
	case RangeToday, "":
		return dayStart.UnixMilli(), dayEnd.UnixMilli(), true, true
	case Range7D:
		return dayStart.AddDate(0, 0, -6).UnixMilli(), dayEnd.UnixMilli(), false, true
	case Range30D:
		return dayStart.AddDate(0, 0, -29).UnixMilli(), dayEnd.UnixMilli(), false, true
	case RangeAll:
		return 0, 0, false, true
	case RangeCustom:
		s, err1 := time.ParseInLocation("2006-01-02", strings.TrimSpace(f.CustomStart), loc)
		e, err2 := time.ParseInLocation("2006-01-02", strings.TrimSpace(f.CustomEnd), loc)
		if err1 != nil || err2 != nil || e.Before(s) {
			return 0, 0, false, false
		}
		end := e.Add(24*time.Hour - time.Millisecond)
		return s.UnixMilli(), end.UnixMilli(), s.Equal(e), true
	default:
		return dayStart.AddDate(0, 0, -6).UnixMilli(), dayEnd.UnixMilli(), false, true
	}
}

// Aggregate 消费全量 spend 账本与会话摘要，输出受筛选后的全部统计面板与 53 周热力图。
func Aggregate(records []pluginsdk.UsageSpendRecord, sessions []pluginsdk.SessionSummary, f Filter) Report {
	loc := f.Location
	if loc == nil {
		loc = time.Local
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	f.Location = loc
	f.Now = now.In(loc)
	if f.Range == "" {
		f.Range = Range7D
	}
	if f.Metric == "" {
		f.Metric = MetricTokens
	}
	if f.GroupBy == "" {
		f.GroupBy = GroupModel
	}

	providers := collectProviders(records)
	fromMs, toMs, hourly, valid := ResolveRange(f)
	rep := Report{
		Filter:       f,
		RangeStartMs: fromMs,
		RangeEndMs:   toMs,
		RangeValid:   valid,
		Providers:    providers,
	}

	// 热力图不受时间区间限制，但受供应商与搜索条件筛选。
	heatRows := make([]pluginsdk.UsageSpendRecord, 0, len(records))
	filtered := make([]pluginsdk.UsageSpendRecord, 0, len(records))
	for _, r := range records {
		if !matchProviderAndQuery(r, f.Provider, f.Query) {
			continue
		}
		heatRows = append(heatRows, r)
		if !valid {
			continue
		}
		if fromMs > 0 && r.CreatedAtMS < fromMs {
			continue
		}
		if toMs > 0 && r.CreatedAtMS > toMs {
			continue
		}
		filtered = append(filtered, r)
	}

	rep.FilteredRows = filtered
	rep.FilteredCount = len(filtered)
	rep.KPI = computeKPI(filtered)
	rep.Stacked = buildStackedChart(filtered, f, fromMs, toMs, hourly)
	rep.TokenParts = computeTokenBreakdown(filtered)
	rep.Timing = computeTimingBreakdown(filtered, sessions, fromMs, toMs, f.Provider == "" && strings.TrimSpace(f.Query) == "")
	rep.CacheMiss = computeCacheMiss(filtered)
	rep.Heatmap = buildHeatmap(heatRows, f.Now, loc)
	return rep
}

// EffectiveTokens 返回单条账本记录的有效计费 Token（input + output + cacheWrite，不含 cacheRead）。
func EffectiveTokens(r pluginsdk.UsageSpendRecord) int64 {
	return int64(max(0, r.InputTokens) + max(0, r.OutputTokens) + max(0, r.CacheWriteTokens))
}

func collectProviders(records []pluginsdk.UsageSpendRecord) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range records {
		p := strings.TrimSpace(r.Provider)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func matchProviderAndQuery(r pluginsdk.UsageSpendRecord, provider, query string) bool {
	if p := strings.TrimSpace(provider); p != "" && !strings.EqualFold(strings.TrimSpace(r.Provider), p) {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(r.Model), q) ||
		strings.Contains(strings.ToLower(r.Provider), q)
}

func computeKPI(rows []pluginsdk.UsageSpendRecord) KPIStats {
	var k KPIStats
	var speedOut, speedMS, ttftSum int64

	for _, r := range rows {
		inT := int64(max(0, r.InputTokens))
		outT := int64(max(0, r.OutputTokens))
		cwT := int64(max(0, r.CacheWriteTokens))
		crT := int64(max(0, r.CacheReadTokens))
		k.InputTokens += inT
		k.OutputTokens += outT
		k.CacheWriteTokens += cwT
		k.CacheReadTokens += crT
		k.TotalTokens += inT + outT + cwT
		k.RequestCount++
		k.TotalCost += safeCost(r.CostUSD)
		if !r.Priced {
			k.HasUnpriced = true
			k.UnpricedCount++
		}
		if r.StreamMS != nil && *r.StreamMS >= MinStreamMS && outT > 0 {
			speedOut += outT
			speedMS += *r.StreamMS
			k.SpeedSamples++
		}
		if r.FirstTokenMS != nil && *r.FirstTokenMS >= 0 {
			ttftSum += *r.FirstTokenMS
			k.FirstTokenCount++
		}
	}
	if k.RequestCount > 0 {
		k.AvgTokensPerReq = float64(k.TotalTokens) / float64(k.RequestCount)
		k.AvgCostPerReq = k.TotalCost / float64(k.RequestCount)
	}
	promptTot := k.InputTokens + k.CacheReadTokens + k.CacheWriteTokens
	if promptTot > 0 {
		k.CacheHitRate = float64(k.CacheReadTokens) / float64(promptTot)
		k.CacheHitValid = true
	}
	if speedMS > 0 {
		k.OutputSpeedTPS = float64(speedOut) / (float64(speedMS) / 1000.0)
	}
	if k.FirstTokenCount > 0 {
		k.AvgFirstTokenMS = float64(ttftSum) / float64(k.FirstTokenCount)
	}
	return k
}
