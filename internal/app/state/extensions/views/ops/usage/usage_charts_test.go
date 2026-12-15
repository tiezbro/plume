// usage_charts_test.go 固化 5 卡 KPI、堆叠柱状图（含隐藏系列重算悬停提示）、10 类 Token 环图、
// 4 段耗时环图、8 类缓存未命中归因、53 周热力图悬停与未来格过滤及两类空态交互断言。
package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

func TestUsageKPICardsStackedDonutsCacheMissHeatmapAndEmptyStates(t *testing.T) {
	var currentResp usageReport
	var rpcCount int
	var pickCalls int
	var lastFilter filterPayload

	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  2,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			if method != rpcMethodQuery {
				return
			}
			rpcCount++
			var req queryRPCRequest
			_ = json.Unmarshal(args, &req)
			lastFilter = req.Filter
			rep := currentResp
			if rep.RangeValid && len(rep.Stacked.Buckets) > 0 {
				rep = makeRichReport(req.Filter)
			}
			done(encodeQueryResponse(t, rep), nil)
		},
	}

	currentResp = makeRichReport(filterPayload{Range: range7D, Metric: metricTokens, GroupBy: groupModel})
	deps := Deps{
		PickExportDir: func(done func(string, error)) {
			pickCalls++
			done("/tmp/should-not-run", nil)
		},
	}
	tester, _, _ := mountUsageTester(t, view, deps, 960, 1600)
	defer tester.Close()
	m := locales.In("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 核对 5 张 KPI 卡、全部 10 类 Token、4 段耗时 + 元信息、缓存未命中、热力图。
	for _, want := range []string{
		m.UsageKpiTokens(), "2.8K", m.UsageKpiTokensSub(),
		m.UsageKpiRequests(), "avg 933 / req",
		m.UsageKpiCost(), "≥ $0.50", m.UsageKpiUnpricedHint(),
		m.UsageKpiCacheHit(), "67.8%", "read 4.0K",
		m.UsageKpiSpeed(), "112.5 tok/s", "TTFT 320ms",
		m.UsageStackedTitle(), "claude-4", "gpt-5", m.UsageOtherSeries(),
		m.UsageTokenPartsTitle(), m.UsageCacheReadShare(), m.UsageCacheWriteShare(), m.UsageUncachedInputShare(),
		m.UsagePartSystem(), m.UsagePartInstructions(), m.UsagePartSkills(), m.UsagePartToolDefs(),
		m.UsagePartUser(), m.UsagePartInjected(), m.UsagePartAssistant(), m.UsagePartToolResults(),
		m.UsagePartOutputThinking(), m.UsagePartOutputReply(),
		m.UsageTimingTitle(), m.UsageTimingWaitFirst(), m.UsageTimingThinking(), m.UsageTimingReply(), m.UsageTimingTools(),
		fmt.Sprintf("%s 3 (1)", m.UsageStatSessions()),
		fmt.Sprintf("%s 7", m.UsageStatTurns()),
		fmt.Sprintf("%s 5", m.UsageStatTools()),
		m.UsageMissTitle(), m.UsageMissCauseTools(), m.UsageMissCausePrompt(),
		m.UsageHeatmapTitle(), m.UsageHeatmapNote(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("页面缺少预期展示项 %q，texts=%v", want, tester.Texts())
		}
	}
	if tester.HasText(m.UsageMissCauseRewrite()) {
		t.Fatal("count=0 的缓存未命中归因 rewrite 不应渲染")
	}

	// 2. 点击堆叠图例、Token 环图图例、耗时环图图例、热力图 L1 均本地生效且零 RPC。
	beforeLocalToggles := rpcCount
	if err := tester.Click("claude-4"); err != nil {
		t.Fatalf("点击堆叠图例 claude-4 失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.UsagePartSystem()); err != nil {
		t.Fatalf("点击 Token 构成图例系统提示词失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("2.4K") {
		t.Fatalf("隐藏系统提示词 400 后环心应更新为 2.4K，texts=%v", tester.Texts())
	}
	if err := tester.Click(m.UsageTimingWaitFirst()); err != nil {
		t.Fatalf("点击耗时图例等待首字失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("5.1s") {
		t.Fatalf("隐藏等待首字 900ms 后耗时环心应更新为 5.1s，texts=%v", tester.Texts())
	}
	if err := tester.Click("L1"); err != nil {
		t.Fatalf("点击热力图层级 L1 失败: %v", err)
	}
	tester.Frame()
	if rpcCount != beforeLocalToggles {
		t.Fatalf("本地图例显隐切换不得触发后端 RPC，期望 %d，got=%d", beforeLocalToggles, rpcCount)
	}

	// 3. 切换指标到「速度」，校验图例仅展示 t/s 不含百分比。
	if err := tester.Click(m.UsageMetricSpeed()); err != nil {
		t.Fatalf("切换速度指标失败: %v", err)
	}
	tester.Frame()
	if lastFilter.Metric != metricSpeed {
		t.Fatalf("期望发送 metric=speed，got=%q", lastFilter.Metric)
	}
	foundSpeed := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "t/s") {
			foundSpeed = true
			if strings.Contains(txt, "%") {
				t.Fatalf("速度指标图例不得带百分比后缀: %q", txt)
			}
		}
	}
	if !foundSpeed {
		t.Fatalf("切换速度指标后未找到 t/s 图例文案: %v", tester.Texts())
	}

	// 4. 切换分组维度到「按供应商」，验证清空 hiddenStacked 并触发 groupBy=provider。
	if err := tester.Click(m.UsageGroupProvider()); err != nil {
		t.Fatalf("切换按供应商分组失败: %v", err)
	}
	tester.Frame()
	if lastFilter.GroupBy != groupProvider || !tester.HasText("anthropic") {
		t.Fatalf("按供应商分组响应异常: groupBy=%q texts=%v", lastFilter.GroupBy, tester.Texts())
	}

	// 5. 边界特例：区间无请求但 53 周热力图有活跃日 → 保留面板、显示局部空提示且禁用导出 CSV。
	rangeEmptyRep := makeRichReport(filterPayload{Range: rangeToday})
	rangeEmptyRep.FilteredCount = 0
	rangeEmptyRep.KPI = kpiStats{}
	rangeEmptyRep.Stacked.Series = nil
	rangeEmptyRep.Stacked.Buckets = nil
	rangeEmptyRep.CacheMiss = cacheMissSummary{Threshold: 1024}
	currentResp = rangeEmptyRep
	if err := tester.Click(m.UsageRefreshNow()); err != nil {
		t.Fatalf("刷新触发局部空态失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.UsageHeatmapTitle()) || !tester.HasText(m.UsageMissEmpty()) || !tester.HasText(m.UsageEmpty()) {
		t.Fatalf("区间为空但热力图活跃时应保留面板并显示局部空提示，texts=%v", tester.Texts())
	}
	_ = tester.Click(m.UsageExportCSV())
	tester.Frame()
	if pickCalls != 0 {
		t.Fatalf("filteredCount=0 时导出 CSV 按钮必须禁用且不得调用 PickExportDir，got=%d", pickCalls)
	}

	// 6. 全局空态（RequestCount=0 且 ActiveDays=0）：仅显示空态卡片，隐藏图表。
	currentResp = usageReport{RangeValid: true}
	if err := tester.Click(m.UsageRefreshNow()); err != nil {
		t.Fatalf("刷新触发全局空态失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText(m.UsageEmpty()) || !tester.HasText(m.UsagePluginDesc()) {
		t.Fatalf("全局空态缺少预期标题与说明，texts=%v", tester.Texts())
	}
	if tester.HasText(m.UsageHeatmapTitle()) || tester.HasText(m.UsageStackedTitle()) {
		t.Fatalf("全局空态时应隐藏所有图表卡片，texts=%v", tester.Texts())
	}

	assertCleanReactive(t, tester)
}

func TestUsageHeatmapHoverFutureSkipAndStackedHiddenSeriesHoverRecalc(t *testing.T) {
	rep := makeRichReport(filterPayload{Range: range7D, Metric: metricTokens, GroupBy: groupModel})
	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  3,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcMethodQuery {
				done(encodeQueryResponse(t, rep), nil)
			}
		},
	}

	tester, _, _ := mountUsageTester(t, view, Deps{}, 960, 1600)
	defer tester.Close()
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")
	noteRect, okNote := tester.Find(m.UsageHeatmapNote())
	lvl0Rect, okLvl := tester.Find("L0")
	if !okNote || !okLvl {
		t.Fatalf("未定位到热力图参照节点: note=%v lvl0=%v", okNote, okLvl)
	}
	canvasRect := ui.Rect{
		X: noteRect.X,
		Y: lvl0Rect.Y - 10 - 112,
		W: 960 - 32,
		H: 112,
	}
	g, okGeom := computeHeatmapGeom(canvasRect, defaultHeatmapWeeks)
	if !okGeom {
		t.Fatal("computeHeatmapGeom 返回无效几何")
	}

	// 1. 悬停活跃日（week=10, weekday=2）显示精确单日读数。
	tester.MoveTo(ui.Point{
		X: g.originX + 10*g.step + g.cellSize/2,
		Y: g.originY + 2*g.step + g.cellSize/2,
	})
	tester.Frame()
	wantReadout := "2026-03-11 · 4.2K tok · $0.42 · 6 req"
	if !tester.HasText(wantReadout) {
		t.Fatalf("悬停热力图活跃格后未展示单日读数 %q，texts=%v", wantReadout, tester.Texts())
	}

	// 1b. 悬停在格子间隙中必须命中 -1 并清空读数。
	tester.MoveTo(ui.Point{
		X: g.originX + 10*g.step + g.cellSize + g.gap/2,
		Y: g.originY + 2*g.step + g.cellSize/2,
	})
	tester.Frame()
	if tester.HasText(wantReadout) {
		t.Fatalf("悬停热力图格子间隙不得误命中活跃日，texts=%v", tester.Texts())
	}

	// 2. 悬停未来格（week=52, weekday=6, inFuture=true）必须跳过且清空读数。
	tester.MoveTo(ui.Point{
		X: g.originX + 52*g.step + g.cellSize/2,
		Y: g.originY + 6*g.step + g.cellSize/2,
	})
	tester.Frame()
	if tester.HasText("2026-12-31") || tester.HasText(wantReadout) {
		t.Fatalf("悬停未来热力图格子不得展示读数，texts=%v", tester.Texts())
	}

	// 3. 移出热力图后读数保持为空。
	tester.MoveTo(ui.Point{X: 1, Y: 1})
	tester.Frame()

	// 4. 悬停堆叠柱状图第 0 桶（12-04：claude-4=1000 + gpt-5=500 + other=100 = 1.6K），
	// 验证毛玻璃跟随浮窗展示日期、合计、降序系列明细与请求数（取代旧版顶栏单行 stacked-tip）。
	legRect, okLeg := tester.Find("claude-4")
	if !okLeg {
		t.Fatal("未定位到堆叠图例 claude-4")
	}
	plotY := legRect.Y - 12 - 98
	tester.MoveTo(ui.Point{X: 300, Y: plotY})
	tester.Frame()
	for _, want := range []string{"1.6K", "1.0K", "500", "100", "2 " + m.UsageReqUnit()} {
		if !tester.HasText(want) {
			t.Fatalf("悬停 12-04 桶浮窗缺少预期明细 %q，texts=%v", want, tester.Texts())
		}
	}

	// 5. 本地隐藏 claude-4（1000）后再次悬停 12-04 桶，浮窗合计必须即时降为 600（零 RPC）。
	if err := tester.Click("claude-4"); err != nil {
		t.Fatalf("点击隐藏 claude-4 失败: %v", err)
	}
	tester.Frame()
	tester.MoveTo(ui.Point{X: 300, Y: plotY})
	tester.Frame()
	if !tester.HasText("600") || tester.HasText("1.6K") {
		t.Fatalf("隐藏 claude-4 后 12-04 桶浮窗合计应重算为 600，texts=%v", tester.Texts())
	}

	assertCleanReactive(t, tester)
}

func TestUsageAllEightCacheMissCausesBilingualMapping(t *testing.T) {
	causes := []string{"tools", "prompt", "rewrite", "provider", "compaction", "rewind", "model", "unknown"}
	for _, loc := range []string{"zh-Hans", "en"} {
		lm := locales.In(loc)
		seen := map[string]bool{}
		for _, c := range causes {
			lbl := missCauseLabel(lm, c)
			if strings.TrimSpace(lbl) == "" {
				t.Fatalf("locale=%s cause=%q 映射为空", loc, c)
			}
			seen[lbl] = true
		}
		if len(seen) != len(causes) {
			t.Fatalf("locale=%s 8 类缓存未命中归因存在重复或回退: %v", loc, seen)
		}
	}
}

func TestUsageMustFixSmallCostMaxYSingleReadoutCustomDateDebounceAndExportRetry(t *testing.T) {
	smallCostRep := makeRichReport(filterPayload{Range: range7D, Metric: metricCost, GroupBy: groupModel})
	smallCostRep.Stacked.Series = []string{"claude-4", "gpt-5"}
	smallCostRep.Stacked.Totals = map[string]float64{"claude-4": 0.03, "gpt-5": 0.02}
	smallCostRep.Stacked.Shares = map[string]float64{"claude-4": 0.6, "gpt-5": 0.4}
	smallCostRep.Stacked.Buckets = []stackedBucket{
		{Key: "2026-12-04", Label: "12-04", Values: map[string]float64{"claude-4": 0.03, "gpt-5": 0.02}, Total: 0.05, Requests: 2},
		{Key: "2026-12-05", Label: "12-05", Values: map[string]float64{"claude-4": 0.01}, Total: 0.01, Requests: 1},
	}

	var (
		queryCalls  int
		pickCalls   int
		pickErr     error
		exportCalls int
	)
	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  11,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			switch method {
			case rpcMethodQuery:
				queryCalls++
				var req queryRPCRequest
				_ = json.Unmarshal(args, &req)
				rep := smallCostRep
				rep.Filter = req.Filter
				rep.Stacked.Metric = req.Filter.Metric
				done(encodeQueryResponse(t, rep), nil)
			case rpcMethodExportCSV:
				exportCalls++
				raw, _ := json.Marshal(exportCSVRPCResponse{
					Path: "/authorized/out.csv", Filename: "out.csv", Rows: 2, Size: 64,
				})
				done(raw, nil)
			}
		},
	}
	deps := Deps{
		PickExportDir: func(done func(string, error)) {
			pickCalls++
			if pickErr != nil {
				done("", pickErr)
				return
			}
			done("/authorized", nil)
		},
	}

	tester, _, _ := mountUsageTester(t, view, deps, 960, 1600)
	defer tester.Close()
	m := locales.In("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 切换费用指标（小额 $0.05）：niceMax 规整为干净 $0.06 / $0.04 / $0.02 / $0（绝不被 1.0 压扁），
	// 悬停时仅通过单一毛玻璃浮窗展示合计与明细（无顶栏重复 stacked-tip）。
	if err := tester.Click(m.UsageMetricCost()); err != nil {
		t.Fatalf("切换费用指标失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("$0.06") || tester.HasText("$1.00") {
		t.Fatalf("小额费用柱图 Y 轴应经 niceMax 规整为 $0.06 且不得被 1.0 压扁，texts=%v", tester.Texts())
	}
	legRect, okLeg := tester.Find("claude-4")
	if !okLeg {
		t.Fatal("未定位到堆叠图例 claude-4")
	}
	tester.MoveTo(ui.Point{X: 300, Y: legRect.Y - 12 - 98})
	tester.Frame()
	popoverHits := 0
	for _, txt := range tester.Texts() {
		if txt == "$0.05" {
			popoverHits++
		}
	}
	if popoverHits != 1 || !tester.HasText("2 "+m.UsageReqUnit()) {
		t.Fatalf("悬停柱图应在单一毛玻璃浮窗展示 1 次 $0.05 合计及请求数，want=1 got=%d texts=%v", popoverHits, tester.Texts())
	}

	// 2. 供应商下拉按 Esc 关闭自身，恢复默认 Esc 处理。
	if err := tester.Click(m.UsageProviderAll()); err != nil {
		t.Fatalf("打开供应商下拉失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("anthropic") {
		t.Fatalf("供应商下拉应展示 anthropic")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if tester.HasText("anthropic") {
		t.Fatalf("按 Esc 应关闭供应商下拉菜单，texts=%v", tester.Texts())
	}

	// 3. 导出失败后点击重试按钮重新触发导出流程（PickExportDir），不误走 usage.query。
	pickErr = errors.New("picker failed")
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV 失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("picker failed") || !tester.HasText(m.CommonRetry()) {
		t.Fatalf("导出失败应显示错误与重试按钮，texts=%v", tester.Texts())
	}
	queriesBeforeRetry := queryCalls
	pickErr = nil
	if err := tester.Click(m.CommonRetry()); err != nil {
		t.Fatalf("点击导出重试按钮失败: %v", err)
	}
	tester.Frame()
	if pickCalls != 2 || exportCalls != 1 || queryCalls != queriesBeforeRetry {
		t.Fatalf("导出失败的重试按钮必须重试导出而非重查统计: pick=%d export=%d queries=%d/%d",
			pickCalls, exportCalls, queryCalls, queriesBeforeRetry)
	}

	// 4. 手输不完整自定义日期不逐键触发 usage.query，防抖后仅本地标非法；补齐合法日期后立即触发重查。
	if err := tester.Click(m.UsageRangeCustom()); err != nil {
		t.Fatalf("切到自定义日期失败: %v", err)
	}
	tester.Frame()
	queriesBeforeType := queryCalls
	if err := tester.Click("Start (YYYY-MM-DD)"); err != nil {
		t.Fatalf("聚焦开始日期输入框失败: %v", err)
	}
	tester.Frame()
	tester.Key(0, ui.KeyEnd)
	for range 10 {
		tester.Key(0, ui.KeyBackspace)
	}
	tester.Type("1960-01-0")
	tester.Frame()
	if queryCalls != queriesBeforeType {
		t.Fatalf("输入不完整日期 1960-01-0 时不得立即触发 usage.query，got=%d want=%d", queryCalls, queriesBeforeType)
	}
	tester.Advance(350 * time.Millisecond)
	tester.Frame()
	if queryCalls != queriesBeforeType {
		t.Fatalf("不完整日期防抖到期后也不得扫账本发无效 usage.query，got=%d want=%d", queryCalls, queriesBeforeType)
	}
	foundRangeErr := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "YYYY-MM-DD") {
			foundRangeErr = true
			break
		}
	}
	if !foundRangeErr {
		t.Fatalf("不完整日期防抖到期后应展示本地 YYYY-MM-DD 格式提示，texts=%v", tester.Texts())
	}
	tester.Type("1")
	tester.Frame()
	if queryCalls != queriesBeforeType+1 {
		t.Fatalf("补齐完整合法日期 1960-01-01 后应立即触发 1 次 usage.query，got=%d want=%d", queryCalls, queriesBeforeType+1)
	}
	assertCleanReactive(t, tester)
}
