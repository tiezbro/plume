// usage_test.go 验证使用统计核心聚合、5 格 KPI、Top8+其他堆叠分桶、10 类构成、4 段耗时、8 类缓存未命中、53 周热力图与防公式注入 CSV 导出。
package usage

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func iPtr(v int) *int           { return &v }
func i64Ptr(v int64) *int64     { return &v }
func f64Ptr(v float64) *float64 { return &v }
func sPtr(v string) *string     { return &v }

func TestUsageAggregateKPIBreakdownTimingAndMiss(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 5, 15, 30, 0, 0, loc)
	todayTs := time.Date(2026, 12, 5, 10, 0, 0, 0, loc).UnixMilli()
	oldTs := time.Date(2026, 10, 1, 9, 0, 0, 0, loc).UnixMilli()

	records := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "s1", CreatedAtMS: todayTs, Provider: "anthropic", Model: "claude-4",
			InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 4000, CacheWriteTokens: 200,
			CostUSD: 0.12, Priced: true,
			DurationMS: i64Ptr(3000), FirstTokenMS: i64Ptr(400), StreamMS: i64Ptr(2000), ThinkingMS: i64Ptr(600),
			Turns: iPtr(2), Tools: iPtr(3), ToolErrors: iPtr(1), ToolMS: i64Ptr(800),
			Parts: &pluginsdk.UsageSpendParts{
				System: f64Ptr(500), Instructions: f64Ptr(300), Skills: f64Ptr(200), ToolDefs: f64Ptr(400),
				User: f64Ptr(1000), Injected: f64Ptr(200), Assistant: f64Ptr(1200), ToolResults: f64Ptr(1400),
				OutputThinking: f64Ptr(150), OutputReply: f64Ptr(350),
			},
			MissTokens: iPtr(2000), MissCost: f64Ptr(0.05), MissCause: sPtr(string(MissCauseTools)),
		},
		{
			// priced=false 应触发 HasUnpriced=true；stream_ms=50 < 100 不计入速度；miss=800 < 1024 忽略。
			ID: 2, SessionID: "s2", CreatedAtMS: todayTs + 3600*1000, Provider: "openai", Model: "gpt-5",
			InputTokens: 300, OutputTokens: 100, CacheReadTokens: 0, CacheWriteTokens: 0,
			CostUSD: 0, Priced: false,
			DurationMS: i64Ptr(500), FirstTokenMS: i64Ptr(200), StreamMS: i64Ptr(50),
			Turns:      iPtr(1),
			MissTokens: iPtr(800), MissCost: f64Ptr(0.01), MissCause: sPtr(string(MissCausePrompt)),
		},
		{
			// 历史记录：不在 Today 区间内，但应出现在 53 周热力图里。
			ID: 3, SessionID: "s3", CreatedAtMS: oldTs, Provider: "anthropic", Model: "claude-4",
			InputTokens: 5000, OutputTokens: 1000, CacheReadTokens: 0, CacheWriteTokens: 0,
			CostUSD: 0.5, Priced: true,
		},
	}
	sessions := []pluginsdk.SessionSummary{
		{ID: "s1", Updated: todayTs, Status: "active"},
		{ID: "s2", Updated: todayTs, Status: "archived"},
		{ID: "s3", Updated: oldTs, Status: "archived"},
	}

	rep := Aggregate(records, sessions, Filter{
		Range:    RangeToday,
		Metric:   MetricTokens,
		GroupBy:  GroupModel,
		Now:      now,
		Location: loc,
	})

	// 1. 有效 Token 不含 cacheRead：(1000+500+200) + (300+100+0) = 2100
	if rep.KPI.TotalTokens != 2100 {
		t.Fatalf("有效 Token 应排除 cacheRead，期望 2100，got=%d", rep.KPI.TotalTokens)
	}
	if rep.KPI.RequestCount != 2 || !rep.KPI.HasUnpriced || rep.KPI.UnpricedCount != 1 {
		t.Fatalf("请求数或未定价标识异常: %+v", rep.KPI)
	}
	// 缓存命中率：4000 / (1000+4000+200 + 300) = 4000 / 5500
	wantHit := 4000.0 / 5500.0
	if !rep.KPI.CacheHitValid || math.Abs(rep.KPI.CacheHitRate-wantHit) > 1e-6 {
		t.Fatalf("缓存命中率期望 %.6f，got=%.6f", wantHit, rep.KPI.CacheHitRate)
	}
	// 速度仅计入 stream_ms>=100 的记录 1：500 / 2.0s = 250 tok/s
	if rep.KPI.SpeedSamples != 1 || math.Abs(rep.KPI.OutputSpeedTPS-250.0) > 1e-6 {
		t.Fatalf("速度过滤 MinStreamMS=100 异常: samples=%d tps=%.2f", rep.KPI.SpeedSamples, rep.KPI.OutputSpeedTPS)
	}
	// 首字均值：(400+200)/2 = 300ms
	if math.Abs(rep.KPI.AvgFirstTokenMS-300.0) > 1e-6 {
		t.Fatalf("首字时间均值期望 300ms，got=%.2f", rep.KPI.AvgFirstTokenMS)
	}

	// 2. 今天必须按 24 小时分桶
	if !rep.Stacked.Hourly || len(rep.Stacked.Buckets) != 24 {
		t.Fatalf("今天应按 24 小时分桶: hourly=%v len=%d", rep.Stacked.Hourly, len(rep.Stacked.Buckets))
	}

	// 3. 10 类 Token 构成、输入三项缓存占比与 4 段耗时构成 + 含归档会话数
	if len(rep.TokenParts.Slices) != 10 {
		t.Fatalf("Token 构成应为 10 类，got=%d", len(rep.TokenParts.Slices))
	}
	// 输入总量 = 1000+4000+200 + 300 = 5500：读取 4000，写入 200，未缓存 1300
	if rep.TokenParts.CacheReadTokens != 4000 || rep.TokenParts.CacheWriteTokens != 200 || rep.TokenParts.UncachedTokens != 1300 {
		t.Fatalf("输入三项 Token 计数异常: %+v", rep.TokenParts)
	}
	if math.Abs(rep.TokenParts.CacheInputShare-4000.0/5500.0) > 1e-6 ||
		math.Abs(rep.TokenParts.CacheWriteShare-200.0/5500.0) > 1e-6 ||
		math.Abs(rep.TokenParts.UncachedInputShare-1300.0/5500.0) > 1e-6 {
		t.Fatalf("输入三项缓存占比异常: read=%.6f write=%.6f uncached=%.6f",
			rep.TokenParts.CacheInputShare, rep.TokenParts.CacheWriteShare, rep.TokenParts.UncachedInputShare)
	}
	// 堆叠柱状图可加总指标（Tokens）应给出各系列百分比占比：claude-4 = 1700/2100，gpt-5 = 400/2100
	if math.Abs(rep.Stacked.Shares["claude-4"]-1700.0/2100.0) > 1e-6 ||
		math.Abs(rep.Stacked.Shares["gpt-5"]-400.0/2100.0) > 1e-6 {
		t.Fatalf("堆叠柱状图 Tokens 占比异常: %+v", rep.Stacked.Shares)
	}
	// 速度指标不可加总，Shares 必须为空
	repSpeed := Aggregate(records, sessions, Filter{
		Range: RangeToday, Metric: MetricSpeed, GroupBy: GroupModel, Now: now, Location: loc,
	})
	if len(repSpeed.Stacked.Shares) != 0 {
		t.Fatalf("Speed 指标不应计算百分比占比，got=%+v", repSpeed.Stacked.Shares)
	}
	if len(rep.Timing.Slices) != 4 || rep.Timing.SessionCount != 2 || rep.Timing.ArchivedSessions != 1 || rep.Timing.TotalTurns != 3 || rep.Timing.TotalTools != 3 {
		t.Fatalf("耗时与会话统计异常: %+v", rep.Timing)
	}
	// 记录 1 回复段 = 3000 - 400 - 600 = 2000，记录 2 回复段 = 500 - 200 = 300，合计 2300
	if rep.Timing.WaitFirstMS != 600 || rep.Timing.ThinkingMS != 600 || rep.Timing.ReplyMS != 2300 || rep.Timing.ToolMS != 800 {
		t.Fatalf("4 段耗时明细异常: %+v", rep.Timing)
	}

	// 4. 缓存未命中仅计入 >= 1024 阈值
	if rep.CacheMiss.MissCount != 1 || rep.CacheMiss.TotalMissTokens != 2000 || math.Abs(rep.CacheMiss.TotalMissCost-0.05) > 1e-6 {
		t.Fatalf("缓存未命中聚合异常: %+v", rep.CacheMiss)
	}

	// 5. 53 周热力图不受 RangeToday 限制，应包含 10-01 的历史记录
	if rep.Heatmap.Weeks != 53 || len(rep.Heatmap.Cells) != 53*7 {
		t.Fatalf("热力图网格尺寸应为 53x7，got weeks=%d cells=%d", rep.Heatmap.Weeks, len(rep.Heatmap.Cells))
	}
	if rep.Heatmap.ActiveDays != 2 {
		t.Fatalf("热力图不受区间限制，期望 2 个活跃日（含 10-01 与今日），got=%d", rep.Heatmap.ActiveDays)
	}

	// 6. 供应商筛选同样应作用于热力图（筛 openai 后仅剩今日 1 天）
	repOpenAI := Aggregate(records, sessions, Filter{
		Range: RangeToday, Provider: "openai", Now: now, Location: loc,
	})
	if repOpenAI.Heatmap.ActiveDays != 1 {
		t.Fatalf("热力图应受供应商筛选，筛 openai 后期望 1 活跃日，got=%d", repOpenAI.Heatmap.ActiveDays)
	}
}

func TestUsageStackedTop8AndOther(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, loc)
	var rows []pluginsdk.UsageSpendRecord
	for i := 1; i <= 11; i++ {
		rows = append(rows, pluginsdk.UsageSpendRecord{
			ID: int64(i), CreatedAtMS: now.UnixMilli(),
			Provider: "p", Model: fmt.Sprintf("model-%02d", i),
			InputTokens: i * 100, OutputTokens: 10, Priced: true,
		})
	}
	rep := Aggregate(rows, nil, Filter{
		Range: Range7D, Metric: MetricTokens, GroupBy: GroupModel, Now: now, Location: loc,
	})
	if len(rep.Stacked.Series) != MaxStackedSeries+1 {
		t.Fatalf("11 个模型应折叠为 Top 8 + 其他（共 9 系列），got=%d (%v)", len(rep.Stacked.Series), rep.Stacked.Series)
	}
	if rep.Stacked.Series[len(rep.Stacked.Series)-1] != OtherSeriesKey {
		t.Fatalf("最后一个系列应为 OtherSeriesKey，got=%q", rep.Stacked.Series[len(rep.Stacked.Series)-1])
	}
	// 后 3 名（model-01, model-02, model-03）有效 token 为 (110+210+310)=630
	if math.Abs(rep.Stacked.Totals[OtherSeriesKey]-630) > 1e-6 {
		t.Fatalf("其他系列总计期望 630，got=%.2f", rep.Stacked.Totals[OtherSeriesKey])
	}
}

func TestUsageExportCSVFormulaProtectionAndRFC4180(t *testing.T) {
	rows := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "=CMD|' /C calc'!A0", Provider: "+evil", Model: "@model,\"quoted\"\nline",
			InputTokens: 100, OutputTokens: 20, CostUSD: 0.01, Priced: true,
			CreatedAtMS: time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC).UnixMilli(),
			MissCause:   sPtr("=SUM(A1:A2)"),
		},
	}
	raw, err := ExportCSV(rows, time.UTC)
	if err != nil {
		t.Fatalf("ExportCSV 失败: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("ExportCSV 应包含 UTF-8 BOM")
	}
	if !bytes.Contains(raw, []byte("\r\n")) {
		t.Fatal("ExportCSV 应遵循 RFC4180 使用 CRLF 换行")
	}
	r := csv.NewReader(bytes.NewReader(raw[3:]))
	parsed, err := r.ReadAll()
	if err != nil || len(parsed) != 2 {
		t.Fatalf("RFC4180 解析失败: len=%d err=%v", len(parsed), err)
	}
	wantHeader := []string{
		"id", "timestamp", "session_id", "provider", "model",
		"tokens_effective", "input", "output", "cache_read", "cache_write",
		"cost_usd", "priced", "duration_ms", "first_token_ms", "stream_ms",
		"thinking_ms", "turns", "tools", "tool_errors", "tool_ms",
		"miss_tokens", "miss_cost_usd", "miss_cause",
	}
	if !slices.Equal(parsed[0], wantHeader) {
		t.Fatalf("CSV 表头顺序与原契约不一致:\ngot =%v\nwant=%v", parsed[0], wantHeader)
	}
	row := parsed[1]
	if row[1] != "2026-12-05T08:00:00Z" || row[5] != "120" || row[10] != "0.010000" || row[11] != "1" {
		t.Fatalf("CSV 数值或时间列格式异常: %v", row)
	}
	if !strings.HasPrefix(row[2], "'=") {
		t.Fatalf("session_id 公式前缀未被防护: %q", row[2])
	}
	if !strings.HasPrefix(row[3], "'+") {
		t.Fatalf("provider 公式前缀未被防护: %q", row[3])
	}
	if !strings.HasPrefix(row[4], "'@") {
		t.Fatalf("model 公式前缀未被防护: %q", row[4])
	}
	if !strings.HasPrefix(row[22], "'=") {
		t.Fatalf("miss_cause 公式前缀未被防护: %q", row[22])
	}
	if SanitizeCSVCell("-12.5") != "-12.5" {
		t.Fatalf("合法负数不应误加单引号: %q", SanitizeCSVCell("-12.5"))
	}
	if SanitizeCSVCell("-1+2") != "'-1+2" {
		t.Fatalf("危险减号公式应加单引号: %q", SanitizeCSVCell("-1+2"))
	}
	// 前导空白/控制符（\t \r \n \v \f）与 -Inf/-NaN 必须全部加前导单引号防护。
	for _, payload := range []string{
		" =CMD()", " +1+1", " -1+2", " -12.5", " @SUM(1,2)",
		"\tfoo", "\rfoo", "\nfoo", "\n=1+1", "\v=1+1", "\f-1", "-Inf", "-NaN",
	} {
		got := SanitizeCSVCell(payload)
		if !strings.HasPrefix(got, "'") {
			t.Fatalf("载荷 %q 未被加单引号防护，got=%q", payload, got)
		}
	}
}

func TestUsageAggregateFiltersNaNInfAndNegativeCosts(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, loc)
	nanV := math.NaN()
	infV := math.Inf(1)
	negV := -5.0
	rows := []pluginsdk.UsageSpendRecord{
		{ID: 1, CreatedAtMS: now.UnixMilli(), Provider: "p1", Model: "m1", InputTokens: 100, OutputTokens: 50, CostUSD: 1.25, Priced: true, MissTokens: iPtr(2000), MissCost: &nanV},
		{ID: 2, CreatedAtMS: now.UnixMilli(), Provider: "p1", Model: "m1", InputTokens: 100, OutputTokens: 50, CostUSD: math.NaN(), Priced: true, MissTokens: iPtr(2000), MissCost: &infV},
		{ID: 3, CreatedAtMS: now.UnixMilli(), Provider: "p1", Model: "m1", InputTokens: 100, OutputTokens: 50, CostUSD: math.Inf(1), Priced: true, MissTokens: iPtr(2000), MissCost: &negV},
		{ID: 4, CreatedAtMS: now.UnixMilli(), Provider: "p1", Model: "m1", InputTokens: 100, OutputTokens: 50, CostUSD: math.Inf(-1), Priced: true},
		{ID: 5, CreatedAtMS: now.UnixMilli(), Provider: "p1", Model: "m1", InputTokens: 100, OutputTokens: 50, CostUSD: -10.0, Priced: true},
	}
	rep := Aggregate(rows, nil, Filter{Range: Range7D, Metric: MetricCost, GroupBy: GroupModel, Now: now, Location: loc})
	if math.IsNaN(rep.KPI.TotalCost) || math.IsInf(rep.KPI.TotalCost, 0) || math.Abs(rep.KPI.TotalCost-1.25) > 1e-9 {
		t.Fatalf("KPI.TotalCost 应过滤 NaN/Inf/负值并等于 1.25，got=%v", rep.KPI.TotalCost)
	}
	if math.IsNaN(rep.Stacked.Totals["m1"]) || math.Abs(rep.Stacked.Totals["m1"]-1.25) > 1e-9 {
		t.Fatalf("Stacked.Totals 应过滤异常费用并等于 1.25，got=%v", rep.Stacked.Totals["m1"])
	}
	if math.IsNaN(rep.CacheMiss.TotalMissCost) || rep.CacheMiss.TotalMissCost != 0 {
		t.Fatalf("CacheMiss.TotalMissCost 应过滤异常值，got=%v", rep.CacheMiss.TotalMissCost)
	}
	raw, err := ExportCSV(rows, loc)
	if err != nil {
		t.Fatalf("ExportCSV 失败：%v", err)
	}
	if bytes.Contains(raw, []byte("NaN")) || bytes.Contains(raw, []byte("Inf")) {
		t.Fatalf("ExportCSV 不应输出 NaN 或 Inf：%s", string(raw))
	}
}
