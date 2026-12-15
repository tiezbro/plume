// usage_toolbar_test.go 提供 plume.usage 视图测试共用夹具，并固化顶部工具条筛选、
// 自定义日期校验、防抖搜索、querySeq 防乱序、错误重试、自动刷新及卸载清理断言。
package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在视图/绑定内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", se)
	}
}

func makeRichReport(f filterPayload) usageReport {
	if f.Range == "" {
		f.Range = range7D
	}
	if f.Metric == "" {
		f.Metric = metricTokens
	}
	if f.GroupBy == "" {
		f.GroupBy = groupModel
	}
	cells := make([]heatmapCell, 0, defaultHeatmapWeeks*7)
	for w := 0; w < defaultHeatmapWeeks; w++ {
		for wd := 0; wd < 7; wd++ {
			cell := heatmapCell{
				Date:    fmt.Sprintf("2026-%02d-%02d", (w%12)+1, (wd%28)+1),
				Week:    w,
				Weekday: wd,
			}
			if w == 52 && wd >= 5 {
				cell.InFuture = true
				cell.Date = "2026-12-31"
				cell.Tokens = 9999
				cell.Requests = 9
			} else if w == 10 && wd == 2 {
				cell.Date = "2026-03-11"
				cell.Tokens = 4200
				cell.Cost = 0.42
				cell.Requests = 6
				cell.Level = 3
			} else if w == 51 && wd == 1 {
				cell.Date = "2026-12-01"
				cell.Tokens = 1500
				cell.Cost = 0.15
				cell.Requests = 2
				cell.Level = 1
			}
			cells = append(cells, cell)
		}
	}

	series := []string{"claude-4", "gpt-5", otherSeriesKey}
	totals := map[string]float64{"claude-4": 1700, "gpt-5": 800, otherSeriesKey: 300}
	shares := map[string]float64{"claude-4": 1700.0 / 2800.0, "gpt-5": 800.0 / 2800.0, otherSeriesKey: 300.0 / 2800.0}
	b0Vals := map[string]float64{"claude-4": 1000, "gpt-5": 500, otherSeriesKey: 100}
	b1Vals := map[string]float64{"claude-4": 700, "gpt-5": 300, otherSeriesKey: 200}
	if f.Metric == metricSpeed {
		totals = map[string]float64{"claude-4": 120, "gpt-5": 85, otherSeriesKey: 40}
		shares = nil
		b0Vals = map[string]float64{"claude-4": 120, "gpt-5": 85}
		b1Vals = map[string]float64{"claude-4": 110, otherSeriesKey: 40}
	} else if f.Metric == metricCost {
		totals = map[string]float64{"claude-4": 0.30, "gpt-5": 0.15, otherSeriesKey: 0.05}
		shares = map[string]float64{"claude-4": 0.60, "gpt-5": 0.30, otherSeriesKey: 0.10}
		b0Vals = map[string]float64{"claude-4": 0.18, "gpt-5": 0.09}
		b1Vals = map[string]float64{"claude-4": 0.12, "gpt-5": 0.06, otherSeriesKey: 0.05}
	}
	if f.GroupBy == groupProvider {
		series = []string{"anthropic", "openai"}
		totals = map[string]float64{"anthropic": 1800, "openai": 1000}
		shares = map[string]float64{"anthropic": 1800.0 / 2800.0, "openai": 1000.0 / 2800.0}
		b0Vals = map[string]float64{"anthropic": 1100, "openai": 500}
		b1Vals = map[string]float64{"anthropic": 700, "openai": 500}
	}

	return usageReport{
		Filter:        f,
		RangeValid:    true,
		Providers:     []string{"anthropic", "openai"},
		FilteredCount: 3,
		KPI: kpiStats{
			TotalTokens:      2800,
			InputTokens:      1600,
			OutputTokens:     900,
			CacheWriteTokens: 300,
			CacheReadTokens:  4000,
			RequestCount:     3,
			AvgTokensPerReq:  933.3,
			AvgCostPerReq:    0.1667,
			TotalCost:        0.50,
			HasUnpriced:      true,
			UnpricedCount:    1,
			CacheHitRate:     4000.0 / 5900.0,
			CacheHitValid:    true,
			OutputSpeedTPS:   112.5,
			AvgFirstTokenMS:  320,
			SpeedSamples:     2,
			FirstTokenCount:  3,
		},
		Stacked: stackedChart{
			Metric:  f.Metric,
			GroupBy: f.GroupBy,
			Series:  series,
			Totals:  totals,
			Shares:  shares,
			Buckets: []stackedBucket{
				{Key: "2026-12-04", Label: "12-04", Values: b0Vals, Total: 1600, Requests: 2},
				{Key: "2026-12-05", Label: "12-05", Values: b1Vals, Total: 1200, Requests: 1},
			},
		},
		TokenParts: tokenBreakdown{
			TotalParts:         2800,
			CacheInputShare:    0.678,
			CacheWriteShare:    0.051,
			UncachedInputShare: 0.271,
			Slices: []partSlice{
				{Key: "system", Value: 400, Share: 400.0 / 2800.0},
				{Key: "instructions", Value: 200, Share: 200.0 / 2800.0},
				{Key: "skills", Value: 100, Share: 100.0 / 2800.0},
				{Key: "tool_defs", Value: 150, Share: 150.0 / 2800.0},
				{Key: "user", Value: 500, Share: 500.0 / 2800.0},
				{Key: "injected", Value: 50, Share: 50.0 / 2800.0},
				{Key: "assistant", Value: 450, Share: 450.0 / 2800.0},
				{Key: "tool_results", Value: 350, Share: 350.0 / 2800.0},
				{Key: "output_thinking", Value: 200, Share: 200.0 / 2800.0},
				{Key: "output_reply", Value: 400, Share: 400.0 / 2800.0},
			},
		},
		Timing: timingBreakdown{
			WaitFirstMS:      900,
			ThinkingMS:       1500,
			ReplyMS:          3200,
			ToolMS:           400,
			TotalMS:          6000,
			SessionCount:     3,
			ArchivedSessions: 1,
			TotalTurns:       7,
			TotalTools:       5,
			Slices: []partSlice{
				{Key: "wait_first", Value: 900, Share: 0.15},
				{Key: "thinking", Value: 1500, Share: 0.25},
				{Key: "reply", Value: 3200, Share: 3200.0 / 6000.0},
				{Key: "tools", Value: 400, Share: 400.0 / 6000.0},
			},
		},
		CacheMiss: cacheMissSummary{
			Threshold:       1024,
			MissCount:       2,
			TotalMissTokens: 3200,
			TotalPrompt:     5900,
			MissRate:        3200.0 / 5900.0,
			TotalMissCost:   0.08,
			ByCause: []cacheMissCauseStat{
				{Cause: "tools", Count: 1, MissTokens: 2000, Share: 0.625, MissCost: 0.05},
				{Cause: "prompt", Count: 1, MissTokens: 1200, Share: 0.375, MissCost: 0.03},
				{Cause: "rewrite", Count: 0},
			},
		},
		Heatmap: heatmapData{
			Weeks: defaultHeatmapWeeks,
			Cells: cells,
			MonthLabels: []heatmapMonthLabel{
				{Week: 0, Month: 1},
				{Week: 10, Month: 3},
				{Week: 50, Month: 12},
			},
			MaxTokens:  4200,
			ActiveDays: 2,
		},
	}
}

func encodeQueryResponse(t *testing.T, rep usageReport) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(queryRPCResponse{
		Locale:    "zh-Hans",
		Providers: rep.Providers,
		Report:    rep,
	})
	if err != nil {
		t.Fatalf("encode query response: %v", err)
	}
	return raw
}

func mountUsageTester(t *testing.T, v pluginsurface.View, deps Deps, w, h float32) (*ui.Tester, *ui.Signal[bool], *ui.Signal[bool]) {
	t.Helper()
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildSettings(v, deps)
		})
	}, w, h)
	tester.SetLocale("zh-Hans")
	return tester, darkSig, reducedSig
}

func TestUsageToolbarFiltersDebounceAutoRefreshAndOutOfOrderGuard(t *testing.T) {
	type pendingCall struct {
		req  queryRPCRequest
		done func(json.RawMessage, error)
	}
	var calls []pendingCall
	shownSig := ui.NewSignal(true)

	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  1,
		Shown:     shownSig,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			if method != rpcMethodQuery {
				t.Fatalf("意外的 RPC 方法: %q", method)
			}
			var req queryRPCRequest
			if err := json.Unmarshal(args, &req); err != nil {
				t.Fatalf("解码 usage.query 参数失败: %v", err)
			}
			calls = append(calls, pendingCall{req: req, done: done})
		},
	}

	tester, _, _ := mountUsageTester(t, view, Deps{}, 960, 1400)
	defer tester.Close()
	m := locales.In("zh-Hans")

	// 1. 首屏查询在途态：显示 1:1 原生统一骨架屏（RoleStatus），隐藏空态与内容面板。
	tester.Frame()
	if len(calls) != 1 || calls[0].req.Filter.Range != range7D || calls[0].req.Filter.Metric != metricTokens || calls[0].req.Filter.GroupBy != groupModel {
		t.Fatalf("首屏默认查询参数异常: calls=%d req=%+v", len(calls), calls)
	}
	if !hasUsageStatusNode(tester) {
		t.Fatalf("首查未返回时应展示原生统一骨架屏（RoleStatus），nodes=%v", tester.AccessAll())
	}
	if tester.HasText(m.UsageEmpty()) || tester.HasText(m.UsageStackedTitle()) {
		t.Fatalf("首查未返回时不得提前展示空态或内容面板，texts=%v", tester.Texts())
	}

	// 2. 首屏报错 → 错误横幅与「重试」按钮；点击重试清空错误并加载面板。
	calls[0].done(nil, errors.New("backend scan boom"))
	tester.Frame()
	if !tester.HasText("backend scan boom") || !tester.HasText(m.CommonRetry()) {
		t.Fatalf("查询失败应展示错误横幅与重试按钮，texts=%v", tester.Texts())
	}
	if err := tester.Click(m.CommonRetry()); err != nil {
		t.Fatalf("点击重试按钮失败: %v", err)
	}
	tester.Frame()
	if len(calls) != 2 || tester.HasText("backend scan boom") {
		t.Fatalf("点击重试后应发起第 2 次查询并清空旧错: calls=%d", len(calls))
	}
	calls[1].done(encodeQueryResponse(t, makeRichReport(calls[1].req.Filter)), nil)
	tester.Frame()
	if !tester.HasText(m.UsageStackedTitle()) {
		t.Fatalf("重试成功后应渲染完整统计面板，texts=%v", tester.Texts())
	}

	// 3. 切换今天与自定义区间，核验非法日期错误文案。
	if err := tester.Click(m.UsageRangeToday()); err != nil {
		t.Fatalf("点击今天区间失败: %v", err)
	}
	tester.Frame()
	if len(calls) != 3 || calls[2].req.Filter.Range != rangeToday {
		t.Fatalf("切换今天后应发送 range=today，got=%+v", calls[len(calls)-1].req.Filter)
	}
	calls[2].done(encodeQueryResponse(t, makeRichReport(calls[2].req.Filter)), nil)
	tester.Frame()

	if err := tester.Click(m.UsageRangeCustom()); err != nil {
		t.Fatalf("点击自定义区间失败: %v", err)
	}
	tester.Frame()
	invalidRep := makeRichReport(calls[3].req.Filter)
	invalidRep.RangeValid = false
	calls[3].done(encodeQueryResponse(t, invalidRep), nil)
	tester.Frame()
	foundDateErr := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "YYYY-MM-DD") {
			foundDateErr = true
			break
		}
	}
	if !foundDateErr {
		t.Fatalf("rangeValid=false 时应展示自定义日期格式错误，texts=%v", tester.Texts())
	}

	if err := tester.Click(m.UsageRange7D()); err != nil {
		t.Fatalf("切回 7 天失败: %v", err)
	}
	tester.Frame()
	calls[4].done(encodeQueryResponse(t, makeRichReport(calls[4].req.Filter)), nil)
	tester.Frame()

	// 4. 供应商下拉菜单选择 anthropic。
	if err := tester.Click(m.UsageProviderAll()); err != nil {
		t.Fatalf("打开供应商下拉失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("anthropic") || !tester.HasText("openai") {
		t.Fatalf("供应商下拉未渲染后端返回的选项: texts=%v", tester.Texts())
	}
	if err := tester.Click("anthropic"); err != nil {
		t.Fatalf("选择供应商 anthropic 失败: %v", err)
	}
	tester.Frame()
	if len(calls) != 6 || calls[5].req.Filter.Provider != "anthropic" {
		t.Fatalf("选择供应商后应带 provider=anthropic 查询，got=%+v", calls[len(calls)-1].req.Filter)
	}
	calls[5].done(encodeQueryResponse(t, makeRichReport(calls[5].req.Filter)), nil)
	tester.Frame()

	// 5. 搜索框 180ms 防抖与清除按钮即时重查。
	if err := tester.Click(m.UsageSearchPlaceholder()); err != nil {
		t.Fatalf("聚焦搜索框失败: %v", err)
	}
	tester.Type("clau")
	tester.Advance(80 * time.Millisecond)
	if len(calls) != 6 {
		t.Fatalf("80ms 内防抖期不应提前发出搜索查询，got=%d", len(calls))
	}
	tester.Type("de")
	tester.Advance(100 * time.Millisecond)
	if len(calls) != 6 {
		t.Fatalf("第二次键入后应重置 180ms 防抖计时器，got=%d", len(calls))
	}
	tester.Advance(120 * time.Millisecond)
	if len(calls) != 7 || calls[6].req.Filter.Query != "claude" {
		t.Fatalf("防抖到期后应合并发送 1 次 query=claude，calls=%d req=%+v", len(calls), calls[len(calls)-1].req.Filter)
	}
	calls[6].done(encodeQueryResponse(t, makeRichReport(calls[6].req.Filter)), nil)
	tester.Frame()

	if err := tester.Click(m.CommonClearSearch()); err != nil {
		t.Fatalf("点击搜索清除按钮失败: %v", err)
	}
	tester.Frame()
	if len(calls) != 8 || calls[7].req.Filter.Query != "" {
		t.Fatalf("点击清除按钮应立即触发空查询，calls=%d query=%q", len(calls), calls[len(calls)-1].req.Filter.Query)
	}
	calls[7].done(encodeQueryResponse(t, makeRichReport(calls[7].req.Filter)), nil)
	tester.Frame()

	// 6. querySeq 并发乱序保护。
	if err := tester.Click(m.UsageRefreshNow()); err != nil {
		t.Fatalf("手动刷新失败: %v", err)
	}
	tester.Frame()
	slowIdx := len(calls) - 1
	if err := tester.Click(m.UsageMetricCost()); err != nil {
		t.Fatalf("切换费用指标失败: %v", err)
	}
	tester.Frame()
	fastIdx := len(calls) - 1

	fastRep := makeRichReport(calls[fastIdx].req.Filter)
	fastRep.KPI.TotalTokens = 4321
	calls[fastIdx].done(encodeQueryResponse(t, fastRep), nil)
	tester.Frame()
	if !tester.HasText("4.3K") {
		t.Fatalf("快请求结果 4.3K 未生效，texts=%v", tester.Texts())
	}

	staleRep := makeRichReport(calls[slowIdx].req.Filter)
	staleRep.KPI.TotalTokens = 9999000
	calls[slowIdx].done(encodeQueryResponse(t, staleRep), nil)
	calls[slowIdx].done(nil, errors.New("stale error must drop"))
	tester.Frame()
	if !tester.HasText("4.3K") || tester.HasText("10.00M") || tester.HasText("stale error must drop") {
		t.Fatalf("迟到旧响应污染了最新状态，texts=%v", tester.Texts())
	}

	// 7. 自动刷新（5s）：可见时定时重查，隐藏（Shown=false）时立即停表。
	beforeAuto := len(calls)
	if err := tester.Click("5s"); err != nil {
		t.Fatalf("切换 5s 自动刷新失败: %v", err)
	}
	tester.Advance(5 * time.Second)
	if len(calls) != beforeAuto+1 {
		t.Fatalf("开启 5s 自动刷新经过 5s 后应触发 1 次查询，got=%d", len(calls)-beforeAuto)
	}
	calls[len(calls)-1].done(encodeQueryResponse(t, makeRichReport(calls[len(calls)-1].req.Filter)), nil)
	tester.Frame()

	shownSig.Set(false)
	tester.Frame()
	afterHide := len(calls)
	tester.Advance(12 * time.Second)
	if len(calls) != afterHide {
		t.Fatalf("视图隐藏后自动刷新必须停表，got 额外查询 %d 次", len(calls)-afterHide)
	}

	assertCleanReactive(t, tester)
}

func TestUsageUnmountCancelsTimersAndDropsLateCallbacks(t *testing.T) {
	mountedSig := ui.NewSignal(true)
	var pendingDone func(json.RawMessage, error)
	var queryCount int
	var unsubCalled bool

	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  9,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method != rpcMethodQuery {
				return
			}
			queryCount++
			if queryCount == 1 {
				done(encodeQueryResponse(t, makeRichReport(filterPayload{Range: range7D})), nil)
				return
			}
			pendingDone = done
		},
		Subscribe: func(_ func(string, json.RawMessage)) func() {
			return func() { unsubCalled = true }
		},
	}

	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		ui.Show(mountedSig.Get, func() {
			BuildSettings(view, Deps{})
		})
	}, 960, 1200)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if err := tester.Click("5s"); err != nil {
		t.Fatalf("开启 5s 自动刷新失败: %v", err)
	}
	m := locales.In("zh-Hans")
	if err := tester.Click(m.UsageRefreshNow()); err != nil {
		t.Fatalf("触发在途刷新失败: %v", err)
	}
	tester.Frame()
	beforeUnmount := queryCount

	// 卸载视图后：注销订阅、取消自动刷新定时器、安全丢弃迟到回调。
	mountedSig.Set(false)
	tester.Frame()
	if !unsubCalled {
		t.Fatal("卸载视图时必须调用 Subscribe 注销函数")
	}
	tester.Advance(10 * time.Second)
	if queryCount != beforeUnmount {
		t.Fatalf("卸载后自动刷新定时器不得继续触发，got=%d want=%d", queryCount, beforeUnmount)
	}
	if pendingDone != nil {
		pendingDone(encodeQueryResponse(t, makeRichReport(filterPayload{Range: range7D})), nil)
	}
	tester.Frame()
	assertCleanReactive(t, tester)
}
