// dto.go 定义 plume.usage 原生设置页消费的 usage.query / usage.exportCsv 线协议 DTO、
// 筛选常量、坐标轴刻度规整（niceMax）与数值/文案格式化辅助函数。
package usage

import (
	"fmt"
	"math"
	"strings"
	"time"

	"plume/internal/infra/locales"
)

const (
	rpcMethodQuery     = "usage.query"
	rpcMethodExportCSV = "usage.exportCsv"

	otherSeriesKey           = "__other__"
	defaultHeatmapWeeks      = 53
	searchDebounceDelay      = 180 * time.Millisecond
	refreshSlowSkeletonDelay = 600 * time.Millisecond
	exportSuccessBannerTTL   = 6 * time.Second
)

type rangePreset string

const (
	rangeToday  rangePreset = "today"
	range7D     rangePreset = "7d"
	range30D    rangePreset = "30d"
	rangeAll    rangePreset = "all"
	rangeCustom rangePreset = "custom"
)

const (
	rangeIdxToday  = 0
	rangeIdx7D     = 1
	rangeIdx30D    = 2
	rangeIdxAll    = 3
	rangeIdxCustom = 4
)

type chartMetric string

const (
	metricTokens   chartMetric = "tokens"
	metricCost     chartMetric = "cost"
	metricRequests chartMetric = "requests"
	metricSpeed    chartMetric = "speed"
)

type groupBy string

const (
	groupModel         groupBy = "model"
	groupModelProvider groupBy = "model_provider"
	groupProvider      groupBy = "provider"
)

var (
	rangeOrder   = []rangePreset{rangeToday, range7D, range30D, rangeAll, rangeCustom}
	metricOrder  = []chartMetric{metricTokens, metricCost, metricRequests, metricSpeed}
	groupOrder   = []groupBy{groupModel, groupModelProvider, groupProvider}
	refreshSteps = []int{0, 5, 30, 60}
	niceSteps    = []float64{1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10}
)

type filterPayload struct {
	Range       rangePreset `json:"range"`
	CustomStart string      `json:"customStart,omitempty"`
	CustomEnd   string      `json:"customEnd,omitempty"`
	Provider    string      `json:"provider,omitempty"`
	Query       string      `json:"query,omitempty"`
	Metric      chartMetric `json:"metric"`
	GroupBy     groupBy     `json:"groupBy"`
}

type queryRPCRequest struct {
	Filter filterPayload `json:"filter"`
}

type queryRPCResponse struct {
	Locale    string      `json:"locale"`
	Providers []string    `json:"providers"`
	Report    usageReport `json:"report"`
}

type exportCSVRPCRequest struct {
	Dir    string        `json:"dir"`
	Filter filterPayload `json:"filter"`
}

type exportCSVRPCResponse struct {
	Path     string `json:"path"`
	Filename string `json:"filename"`
	Rows     int    `json:"rows"`
	Size     int64  `json:"size"`
}

type kpiStats struct {
	TotalTokens      int64   `json:"totalTokens"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	RequestCount     int     `json:"requestCount"`
	AvgTokensPerReq  float64 `json:"avgTokensPerReq"`
	AvgCostPerReq    float64 `json:"avgCostPerReq"`
	TotalCost        float64 `json:"totalCost"`
	HasUnpriced      bool    `json:"hasUnpriced"`
	UnpricedCount    int     `json:"unpricedCount"`
	CacheHitRate     float64 `json:"cacheHitRate"`
	CacheHitValid    bool    `json:"cacheHitValid"`
	OutputSpeedTPS   float64 `json:"outputSpeedTps"`
	AvgFirstTokenMS  float64 `json:"avgFirstTokenMs"`
	SpeedSamples     int     `json:"speedSamples"`
	FirstTokenCount  int     `json:"firstTokenCount"`
}

type stackedBucket struct {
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

type stackedChart struct {
	Hourly  bool               `json:"hourly"`
	Metric  chartMetric        `json:"metric"`
	GroupBy groupBy            `json:"groupBy"`
	Series  []string           `json:"series"`
	Totals  map[string]float64 `json:"totals"`
	Shares  map[string]float64 `json:"shares,omitempty"`
	Buckets []stackedBucket    `json:"buckets"`
}

type partSlice struct {
	Key   string  `json:"key"`
	Value float64 `json:"value"`
	Share float64 `json:"share"`
}

type tokenBreakdown struct {
	Slices             []partSlice `json:"slices"`
	TotalParts         float64     `json:"totalParts"`
	PromptTotal        int64       `json:"promptTotal"`
	CacheReadTokens    int64       `json:"cacheReadTokens"`
	CacheWriteTokens   int64       `json:"cacheWriteTokens"`
	UncachedTokens     int64       `json:"uncachedTokens"`
	CacheInputShare    float64     `json:"cacheInputShare"`
	CacheWriteShare    float64     `json:"cacheWriteShare"`
	UncachedInputShare float64     `json:"uncachedInputShare"`
}

type timingBreakdown struct {
	WaitFirstMS      int64       `json:"waitFirstMs"`
	ThinkingMS       int64       `json:"thinkingMs"`
	ReplyMS          int64       `json:"replyMs"`
	ToolMS           int64       `json:"toolMs"`
	TotalMS          int64       `json:"totalMs"`
	Slices           []partSlice `json:"slices"`
	SessionCount     int         `json:"sessionCount"`
	ArchivedSessions int         `json:"archivedSessions"`
	TotalTurns       int         `json:"totalTurns"`
	TotalTools       int         `json:"totalTools"`
	TotalToolErrors  int         `json:"totalToolErrors"`
}

type cacheMissCauseStat struct {
	Cause      string  `json:"cause"`
	Count      int     `json:"count"`
	MissTokens int64   `json:"missTokens"`
	Share      float64 `json:"share"`
	MissCost   float64 `json:"missCost"`
}

type cacheMissSummary struct {
	Threshold       int                  `json:"threshold"`
	MissCount       int                  `json:"missCount"`
	TotalMissTokens int64                `json:"totalMissTokens"`
	TotalPrompt     int64                `json:"totalPrompt"`
	MissRate        float64              `json:"missRate"`
	TotalMissCost   float64              `json:"totalMissCost"`
	ByCause         []cacheMissCauseStat `json:"byCause"`
}

type heatmapCell struct {
	Date     string  `json:"date"`
	Week     int     `json:"week"`
	Weekday  int     `json:"weekday"`
	InFuture bool    `json:"inFuture"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
	Requests int     `json:"requests"`
	Level    int     `json:"level"`
}

type heatmapMonthLabel struct {
	Week  int `json:"week"`
	Month int `json:"month"`
}

type heatmapData struct {
	Weeks       int                 `json:"weeks"`
	Cells       []heatmapCell       `json:"cells"`
	MonthLabels []heatmapMonthLabel `json:"monthLabels"`
	MaxTokens   int64               `json:"maxTokens"`
	ActiveDays  int                 `json:"activeDays"`
}

type usageReport struct {
	Filter        filterPayload    `json:"filter"`
	RangeStartMs  int64            `json:"rangeStartMs"`
	RangeEndMs    int64            `json:"rangeEndMs"`
	RangeValid    bool             `json:"rangeValid"`
	Providers     []string         `json:"providers"`
	FilteredCount int              `json:"filteredCount"`
	KPI           kpiStats         `json:"kpi"`
	Stacked       stackedChart     `json:"stacked"`
	TokenParts    tokenBreakdown   `json:"tokenParts"`
	Timing        timingBreakdown  `json:"timing"`
	CacheMiss     cacheMissSummary `json:"cacheMiss"`
	Heatmap       heatmapData      `json:"heatmap"`
}

func trimTrailingZeros(str string) string {
	if !strings.Contains(str, ".") {
		return str
	}
	out := strings.TrimRight(str, "0")
	return strings.TrimRight(out, ".")
}

// niceMax 将坐标轴上限规整为干净整数刻度（如 12M / 9M / 6M / 3M / 0），避免 10.91M / 8.18M 怪小数。
func niceMax(rawMax float64, tickCount int) float64 {
	count := max(1, tickCount)
	if math.IsNaN(rawMax) || math.IsInf(rawMax, 0) || rawMax <= 0 {
		return float64(count)
	}
	rawStep := rawMax / float64(count)
	mag := math.Pow(10, math.Floor(math.Log10(rawStep)))
	norm := rawStep / mag
	niceNorm := niceSteps[len(niceSteps)-1]
	for _, step := range niceSteps {
		if norm <= step+1e-9 {
			niceNorm = step
			break
		}
	}
	return niceNorm * mag * float64(count)
}

func formatCompactInt(n int64) string {
	return formatCompactFloat(float64(n))
}

func formatCompactFloat(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	av := math.Abs(v)
	switch {
	case av >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", v/1_000_000_000)
	case av >= 1_000_000:
		return fmt.Sprintf("%.2fM", v/1_000_000)
	case av >= 1_000:
		return fmt.Sprintf("%.1fK", v/1_000)
	default:
		return fmt.Sprintf("%.0f", math.Round(v))
	}
}

func formatAxisCompact(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
		return "0"
	}
	av := math.Abs(v)
	switch {
	case av >= 1_000_000_000:
		return trimTrailingZeros(fmt.Sprintf("%.2f", v/1_000_000_000)) + "B"
	case av >= 1_000_000:
		return trimTrailingZeros(fmt.Sprintf("%.2f", v/1_000_000)) + "M"
	case av >= 1_000:
		return trimTrailingZeros(fmt.Sprintf("%.1f", v/1_000)) + "K"
	default:
		return trimTrailingZeros(fmt.Sprintf("%.1f", v))
	}
}

func formatCost(v float64, unpriced bool) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		v = 0
	}
	prefix := "$"
	if unpriced {
		prefix = "≥ $"
	}
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("%s%.4f", prefix, v)
	}
	return fmt.Sprintf("%s%.2f", prefix, v)
}

func formatAxisCost(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "$0"
	}
	if v < 0.01 {
		return "$" + trimTrailingZeros(fmt.Sprintf("%.4f", v))
	}
	if v >= 10 {
		return "$" + trimTrailingZeros(fmt.Sprintf("%.1f", v))
	}
	return "$" + trimTrailingZeros(fmt.Sprintf("%.2f", v))
}

func formatDurationMS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
	}
	return fmt.Sprintf("%.1fm", float64(ms)/60_000.0)
}

func formatMetricValue(metric chartMetric, v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	switch metric {
	case metricCost:
		return formatCost(v, false)
	case metricRequests:
		return fmt.Sprintf("%.0f", math.Round(v))
	case metricSpeed:
		return fmt.Sprintf("%.0f t/s", math.Round(v))
	default:
		return formatCompactFloat(v)
	}
}

func formatAxisMetricValue(metric chartMetric, v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	switch metric {
	case metricCost:
		return formatAxisCost(v)
	case metricRequests:
		return formatAxisCompact(math.Round(v))
	case metricSpeed:
		return fmt.Sprintf("%.0f t/s", math.Round(v))
	default:
		return formatAxisCompact(v)
	}
}

func formatMonthLabel(m locales.Messages, month int) string {
	idx := max(1, min(12, month)) - 1
	parts := strings.Split(m.UsageMonthsShort(), ",")
	if idx >= 0 && idx < len(parts) {
		if label := strings.TrimSpace(parts[idx]); label != "" {
			return label
		}
	}
	return fmt.Sprintf("%d", idx+1)
}

func truncateLabel(text string, maxRunes int) string {
	rs := []rune(text)
	if len(rs) <= maxRunes || maxRunes <= 0 {
		return text
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(rs[:maxRunes-1]) + "…"
}

func tokenPartLabel(m locales.Messages, key string) string {
	switch key {
	case "system":
		return m.UsagePartSystem()
	case "instructions":
		return m.UsagePartInstructions()
	case "skills":
		return m.UsagePartSkills()
	case "tool_defs":
		return m.UsagePartToolDefs()
	case "user":
		return m.UsagePartUser()
	case "injected":
		return m.UsagePartInjected()
	case "assistant":
		return m.UsagePartAssistant()
	case "tool_results":
		return m.UsagePartToolResults()
	case "output_thinking":
		return m.UsagePartOutputThinking()
	default:
		return m.UsagePartOutputReply()
	}
}

func timingStageLabel(m locales.Messages, key string) string {
	switch key {
	case "wait_first":
		return m.UsageTimingWaitFirst()
	case "thinking":
		return m.UsageTimingThinking()
	case "reply":
		return m.UsageTimingReply()
	default:
		return m.UsageTimingTools()
	}
}

func missCauseLabel(m locales.Messages, cause string) string {
	switch strings.TrimSpace(cause) {
	case "tools":
		return m.UsageMissCauseTools()
	case "prompt":
		return m.UsageMissCausePrompt()
	case "rewrite":
		return m.UsageMissCauseRewrite()
	case "provider":
		return m.UsageMissCauseProvider()
	case "compaction":
		return m.UsageMissCauseCompaction()
	case "rewind":
		return m.UsageMissCauseRewind()
	case "model":
		return m.UsageMissCauseModel()
	default:
		return m.UsageMissCauseUnknown()
	}
}
