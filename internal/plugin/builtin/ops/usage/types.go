// types.go 定义使用统计纯契约插件的常量、筛选条件、KPI 指标、堆叠柱状图、构成环图、缓存未命中与热力图模型。
package usage

import (
	"time"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	// PluginID 为使用统计内置插件的保留标识。
	PluginID = "plume.usage"
	// DefaultVersion 为未显式指定发行版本时的默认插件版本号。
	DefaultVersion = "1.0.0"
	// SettingsSlotID 为使用统计在 UISlotSettings 中声明的槽位标识。
	SettingsSlotID = "usage"
	// SettingsSlotEntry 为嵌入静态资源中的统计页面 HTML 入口路径。
	SettingsSlotEntry = "ui/index.html"
	// MinStreamMS 为计入有效吐字速度（stream_ms）的最小流式时长阈值（毫秒）。
	MinStreamMS int64 = 100
	// OtherSeriesKey 标识堆叠柱状图中前 8 名之外合并的「其他」系列键。
	OtherSeriesKey = "__other__"
	// MaxStackedSeries 为堆叠柱状图保留的最大独立系列数（超出合入「其他」）。
	MaxStackedSeries = 8
	// CacheMissThreshold 为缓存未命中统计的噪声下限（与账本采集口径保持一致）。
	CacheMissThreshold = 1024
	// HeatmapWeeks 为年度热力图固定周列数。
	HeatmapWeeks = 53
)

// CacheMissCause 枚举缓存前缀未命中归因分类（与账本 miss_cause 口径保持一致）。
type CacheMissCause string

// MissCauseTools 等常量枚举导致模型 Prompt 缓存未命中的 8 类归因。
const (
	MissCauseTools      CacheMissCause = "tools"
	MissCausePrompt     CacheMissCause = "prompt"
	MissCauseRewrite    CacheMissCause = "rewrite"
	MissCauseProvider   CacheMissCause = "provider"
	MissCauseUnknown    CacheMissCause = "unknown"
	MissCauseCompaction CacheMissCause = "compaction"
	MissCauseRewind     CacheMissCause = "rewind"
	MissCauseModel      CacheMissCause = "model"
)

// RangePreset 枚举使用统计页的时间区间预设。
type RangePreset string

// RangeToday 等常量定义使用统计页支持的时间区间预设枚举。
const (
	RangeToday  RangePreset = "today"
	Range7D     RangePreset = "7d"
	Range30D    RangePreset = "30d"
	RangeAll    RangePreset = "all"
	RangeCustom RangePreset = "custom"
)

// ChartMetric 枚举堆叠柱状图纵轴度量维度。
type ChartMetric string

// MetricTokens 等常量定义堆叠柱状图支持的 4 类度量维度。
const (
	MetricTokens   ChartMetric = "tokens"
	MetricCost     ChartMetric = "cost"
	MetricRequests ChartMetric = "requests"
	MetricSpeed    ChartMetric = "speed"
)

// GroupBy 枚举堆叠柱状图的系列分组维度。
type GroupBy string

// GroupModel 等常量定义堆叠柱状图支持的 3 类系列分组维度。
const (
	GroupModel         GroupBy = "model"
	GroupModelProvider GroupBy = "model_provider"
	GroupProvider      GroupBy = "provider"
)

// Filter 描述一次使用统计查询与聚合的完整筛选条件。
type Filter struct {
	Range       RangePreset    `json:"range"`
	CustomStart string         `json:"customStart,omitempty"` // YYYY-MM-DD（仅 RangeCustom 生效）
	CustomEnd   string         `json:"customEnd,omitempty"`   // YYYY-MM-DD（仅 RangeCustom 生效）
	Provider    string         `json:"provider,omitempty"`    // 空串表示全部供应商
	Query       string         `json:"query,omitempty"`       // 模型或供应商子串搜索（大小写不敏感）
	Metric      ChartMetric    `json:"metric"`
	GroupBy     GroupBy        `json:"groupBy"`
	Now         time.Time      `json:"-"`
	Location    *time.Location `json:"-"`
}

// KPIStats 汇总顶部 5 格核心指标。
type KPIStats struct {
	TotalTokens      int64 `json:"totalTokens"` // 严格为 input + output + cacheWrite（不含 cacheRead）
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`

	RequestCount    int     `json:"requestCount"`
	AvgTokensPerReq float64 `json:"avgTokensPerReq"`
	AvgCostPerReq   float64 `json:"avgCostPerReq"`

	TotalCost     float64 `json:"totalCost"`
	HasUnpriced   bool    `json:"hasUnpriced"` // 存在任意 priced=false 记录时置真，前端标「≥」
	UnpricedCount int     `json:"unpricedCount"`

	CacheHitRate  float64 `json:"cacheHitRate"` // cacheRead / (input + cacheRead + cacheWrite)
	CacheHitValid bool    `json:"cacheHitValid"`

	OutputSpeedTPS  float64 `json:"outputSpeedTps"` // 有效 stream_ms >= MinStreamMS 样本的 sum(output)/(sum(stream_ms)/1000)
	AvgFirstTokenMS float64 `json:"avgFirstTokenMs"`
	SpeedSamples    int     `json:"speedSamples"`
	FirstTokenCount int     `json:"firstTokenCount"`
}

// StackedBucket 描述堆叠柱状图的单个时间桶（小时或天）。
type StackedBucket struct {
	Key        string             `json:"key"`
	Label      string             `json:"label"`
	StartMs    int64              `json:"startMs"`
	EndMs      int64              `json:"endMs"`
	Values     map[string]float64 `json:"values"`
	Total      float64            `json:"total"`
	Requests   int                `json:"requests"`
	Tokens     int64              `json:"tokens"`
	Cost       float64            `json:"cost"`
	SpeedTPS   float64            `json:"speedTps"`
	HasUnprice bool               `json:"hasUnpriced"`
}

// StackedChart 描述堆叠柱状图的时间桶序列与最多 Top 8 +「其他」的系列列表。
type StackedChart struct {
	Hourly  bool               `json:"hourly"`
	Metric  ChartMetric        `json:"metric"`
	GroupBy GroupBy            `json:"groupBy"`
	Series  []string           `json:"series"`
	Totals  map[string]float64 `json:"totals"`
	Shares  map[string]float64 `json:"shares,omitempty"` // 仅可加总指标（Tokens/Cost/Requests）计算各系列占总计比例；Speed 为 nil
	Buckets []StackedBucket    `json:"buckets"`
}

// PartSlice 描述 10 类 Token 构成或 4 段耗时构成中的单个分段。
type PartSlice struct {
	Key   string  `json:"key"`
	Value float64 `json:"value"`
	Share float64 `json:"share"`
}

// TokenBreakdown 汇总 10 类 Token 构成与输入缓存三项占比（缓存读取、缓存写入、未缓存）。
type TokenBreakdown struct {
	Slices             []PartSlice `json:"slices"`
	TotalParts         float64     `json:"totalParts"`
	PromptTotal        int64       `json:"promptTotal"`
	CacheReadTokens    int64       `json:"cacheReadTokens"`
	CacheWriteTokens   int64       `json:"cacheWriteTokens"`
	UncachedTokens     int64       `json:"uncachedTokens"`
	CacheInputShare    float64     `json:"cacheInputShare"`    // cacheRead / (input + cacheRead + cacheWrite)
	CacheWriteShare    float64     `json:"cacheWriteShare"`    // cacheWrite / (input + cacheRead + cacheWrite)
	UncachedInputShare float64     `json:"uncachedInputShare"` // input / (input + cacheRead + cacheWrite)
}

// TimingBreakdown 汇总 4 段耗时构成以及会话/轮次/工具计数。
type TimingBreakdown struct {
	WaitFirstMS      int64       `json:"waitFirstMs"`
	ThinkingMS       int64       `json:"thinkingMs"`
	ReplyMS          int64       `json:"replyMs"`
	ToolMS           int64       `json:"toolMs"`
	TotalMS          int64       `json:"totalMs"`
	Slices           []PartSlice `json:"slices"`
	SessionCount     int         `json:"sessionCount"` // 含已归档会话
	ArchivedSessions int         `json:"archivedSessions"`
	TotalTurns       int         `json:"totalTurns"`
	TotalTools       int         `json:"totalTools"`
	TotalToolErrors  int         `json:"totalToolErrors"`
}

// CacheMissCauseStat 汇总单类缓存未命中原因的次数、漏命 Token、占比与多花美元。
type CacheMissCauseStat struct {
	Cause      CacheMissCause `json:"cause"`
	Count      int            `json:"count"`
	MissTokens int64          `json:"missTokens"`
	Share      float64        `json:"share"`
	MissCost   float64        `json:"missCost"`
}

// CacheMissSummary 汇总缓存未命中分析（仅计入 MissTokens >= 1024 样本）。
type CacheMissSummary struct {
	Threshold       int                  `json:"threshold"`
	MissCount       int                  `json:"missCount"`
	TotalMissTokens int64                `json:"totalMissTokens"`
	TotalPrompt     int64                `json:"totalPrompt"`
	MissRate        float64              `json:"missRate"`
	TotalMissCost   float64              `json:"totalMissCost"`
	ByCause         []CacheMissCauseStat `json:"byCause"`
}

// HeatmapCell 描述 53 周按天热力图中的单日格子。
type HeatmapCell struct {
	Date     string  `json:"date"`     // YYYY-MM-DD
	Week     int     `json:"week"`     // 0..52
	Weekday  int     `json:"weekday"`  // 0=周日 .. 6=周六
	InFuture bool    `json:"inFuture"` // 未来日期不渲染活跃值
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
	Requests int     `json:"requests"`
	Level    int     `json:"level"` // 0..4 热度等级
}

// HeatmapMonthLabel 标记月份起始列索引。
type HeatmapMonthLabel struct {
	Week  int `json:"week"`
	Month int `json:"month"`
}

// Heatmap 描述 53 周按天热力图（不受时间区间筛选影响，仅受供应商/搜索筛选）。
type Heatmap struct {
	Weeks       int                 `json:"weeks"`
	Cells       []HeatmapCell       `json:"cells"`
	MonthLabels []HeatmapMonthLabel `json:"monthLabels"`
	MaxTokens   int64               `json:"maxTokens"`
	ActiveDays  int                 `json:"activeDays"`
}

// Report 汇聚一次使用统计查询的完整聚合视图。
// FilteredRows 仅供包内导出与单测消费，JSON 序列化时省略以避免超过 ui.rpc 256 KiB 线协议载荷上限。
type Report struct {
	Filter        Filter                       `json:"filter"`
	RangeStartMs  int64                        `json:"rangeStartMs"`
	RangeEndMs    int64                        `json:"rangeEndMs"`
	RangeValid    bool                         `json:"rangeValid"`
	Providers     []string                     `json:"providers"`
	FilteredCount int                          `json:"filteredCount"`
	FilteredRows  []pluginsdk.UsageSpendRecord `json:"-"`
	KPI           KPIStats                     `json:"kpi"`
	Stacked       StackedChart                 `json:"stacked"`
	TokenParts    TokenBreakdown               `json:"tokenParts"`
	Timing        TimingBreakdown              `json:"timing"`
	CacheMiss     CacheMissSummary             `json:"cacheMiss"`
	Heatmap       Heatmap                      `json:"heatmap"`
}
