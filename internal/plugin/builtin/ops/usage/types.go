// Package usage 提供 plume.usage 使用统计内置插件的纯 Go 领域聚合、图表分桶、53 周热力图与防公式注入 CSV 导出。
// 本包零 GUI 依赖，归属 DOMAIN_OR_BASE，供 L3 设置页与单测直接消费。
//
// types.go 定义使用统计筛选条件、KPI 指标、堆叠柱状图、构成环图、缓存未命中与热力图纯值模型。
package usage

import (
	"time"

	"plume/internal/core/session"
)

const (
	// PluginID 为使用统计内置插件的保留标识。
	PluginID = "plume.usage"
	// OtherSeriesKey 标识堆叠柱状图中前 8 名之外合并的「其他」系列键。
	OtherSeriesKey = "__other__"
	// MaxStackedSeries 为堆叠柱状图保留的最大独立系列数（超出合入「其他」）。
	MaxStackedSeries = 8
	// CacheMissThreshold 为缓存未命中统计的噪声下限（与账本采集口径保持一致）。
	CacheMissThreshold = 1024
	// HeatmapWeeks 为年度热力图固定周列数。
	HeatmapWeeks = 53
)

// RangePreset 枚举使用统计页的时间区间预设。
type RangePreset string

const (
	RangeToday  RangePreset = "today"
	Range7D     RangePreset = "7d"
	Range30D    RangePreset = "30d"
	RangeAll    RangePreset = "all"
	RangeCustom RangePreset = "custom"
)

// ChartMetric 枚举堆叠柱状图纵轴度量维度。
type ChartMetric string

const (
	MetricTokens   ChartMetric = "tokens"
	MetricCost     ChartMetric = "cost"
	MetricRequests ChartMetric = "requests"
	MetricSpeed    ChartMetric = "speed"
)

// GroupBy 枚举堆叠柱状图的系列分组维度。
type GroupBy string

const (
	GroupModel         GroupBy = "model"
	GroupModelProvider GroupBy = "model_provider"
	GroupProvider      GroupBy = "provider"
)

// Filter 描述一次使用统计查询与聚合的完整筛选条件。
type Filter struct {
	Range       RangePreset
	CustomStart string // YYYY-MM-DD（仅 RangeCustom 生效）
	CustomEnd   string // YYYY-MM-DD（仅 RangeCustom 生效）
	Provider    string // 空串表示全部供应商
	Query       string // 模型或供应商子串搜索（大小写不敏感）
	Metric      ChartMetric
	GroupBy     GroupBy
	Now         time.Time
	Location    *time.Location
}

// KPIStats 汇总顶部 5 格核心指标。
type KPIStats struct {
	TotalTokens      int64 // 严格为 input + output + cacheWrite（不含 cacheRead）
	InputTokens      int64
	OutputTokens     int64
	CacheWriteTokens int64
	CacheReadTokens  int64

	RequestCount    int
	AvgTokensPerReq float64
	AvgCostPerReq   float64

	TotalCost     float64
	HasUnpriced   bool // 存在任意 priced=0 记录时置真，前端标「≥」
	UnpricedCount int

	CacheHitRate  float64 // cacheRead / (input + cacheRead + cacheWrite)
	CacheHitValid bool

	OutputSpeedTPS  float64 // 有效 stream_ms >= MinStreamMS 样本的 sum(output)/(sum(stream_ms)/1000)
	AvgFirstTokenMS float64
	SpeedSamples    int
	FirstTokenCount int
}

// StackedBucket 描述堆叠柱状图的单个时间桶（小时或天）。
type StackedBucket struct {
	Key        string
	Label      string
	StartMs    int64
	EndMs      int64
	Values     map[string]float64
	Total      float64
	Requests   int
	Tokens     int64
	Cost       float64
	SpeedTPS   float64
	HasUnprice bool
}

// StackedChart 描述堆叠柱状图的时间桶序列与最多 Top 8 +「其他」的系列列表。
type StackedChart struct {
	Hourly  bool
	Metric  ChartMetric
	GroupBy GroupBy
	Series  []string
	Totals  map[string]float64
	Shares  map[string]float64 // 仅可加总指标（Tokens/Cost/Requests）计算各系列占总计比例；Speed 为 nil
	Buckets []StackedBucket
}

// PartSlice 描述 10 类 Token 构成或 4 段耗时构成中的单个分段。
type PartSlice struct {
	Key   string
	Value float64
	Share float64
}

// TokenBreakdown 汇总 10 类 Token 构成与输入缓存三项占比（缓存读取、缓存写入、未缓存）。
type TokenBreakdown struct {
	Slices             []PartSlice
	TotalParts         float64
	PromptTotal        int64
	CacheReadTokens    int64
	CacheWriteTokens   int64
	UncachedTokens     int64
	CacheInputShare    float64 // cacheRead / (input + cacheRead + cacheWrite)
	CacheWriteShare    float64 // cacheWrite / (input + cacheRead + cacheWrite)
	UncachedInputShare float64 // input / (input + cacheRead + cacheWrite)
}

// TimingBreakdown 汇总 4 段耗时构成以及会话/轮次/工具计数。
type TimingBreakdown struct {
	WaitFirstMS      int64
	ThinkingMS       int64
	ReplyMS          int64
	ToolMS           int64
	TotalMS          int64
	Slices           []PartSlice
	SessionCount     int // 含已归档会话
	ArchivedSessions int
	TotalTurns       int
	TotalTools       int
	TotalToolErrors  int
}

// CacheMissCauseStat 汇总单类缓存未命中原因的次数、漏命 Token、占比与多花美元。
type CacheMissCauseStat struct {
	Cause      session.CacheMissCause
	Count      int
	MissTokens int64
	Share      float64
	MissCost   float64
}

// CacheMissSummary 汇总缓存未命中分析（仅计入 MissTokens >= 1024 样本）。
type CacheMissSummary struct {
	Threshold       int
	MissCount       int
	TotalMissTokens int64
	TotalPrompt     int64
	MissRate        float64
	TotalMissCost   float64
	ByCause         []CacheMissCauseStat
}

// HeatmapCell 描述 53 周按天热力图中的单日格子。
type HeatmapCell struct {
	Date     string // YYYY-MM-DD
	Week     int    // 0..52
	Weekday  int    // 0=周日 .. 6=周六
	InFuture bool
	Tokens   int64
	Cost     float64
	Requests int
	Level    int // 0..4 热度等级
}

// HeatmapMonthLabel 标记月份起始列索引。
type HeatmapMonthLabel struct {
	Week  int
	Month int
}

// Heatmap 描述 53 周按天热力图（不受时间区间筛选影响，仅受供应商/搜索筛选）。
type Heatmap struct {
	Weeks       int
	Cells       []HeatmapCell
	MonthLabels []HeatmapMonthLabel
	MaxTokens   int64
	ActiveDays  int
}

// Report 汇聚一次使用统计查询的完整聚合视图。
type Report struct {
	Filter       Filter
	RangeStartMs int64
	RangeEndMs   int64
	RangeValid   bool
	Providers    []string
	FilteredRows []session.SpendRecord
	KPI          KPIStats
	Stacked      StackedChart
	TokenParts   TokenBreakdown
	Timing       TimingBreakdown
	CacheMiss    CacheMissSummary
	Heatmap      Heatmap
}
