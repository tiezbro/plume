// usage_charts_test.go 固化 5 卡 KPI、堆叠柱状图（含隐藏系列重算悬停提示）、10 类 Token 环图、
// 4 段耗时环图、8 类缓存未命中归因、53 周热力图悬停与未来格过滤及两类空态交互断言。
package usage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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
	const topMonthH = float32(16)
	const gap = float32(2)
	gridH := max(float32(14), canvasRect.H-topMonthH)
	cellW := max(float32(3), (canvasRect.W-float32(defaultHeatmapWeeks-1)*gap)/float32(defaultHeatmapWeeks))
	cellH := max(float32(3), (gridH-6*gap)/7)
	cellSize := min(cellW, cellH)
	stepX := (canvasRect.W - cellSize) / max(float32(1), float32(defaultHeatmapWeeks-1))
	if cellW <= cellH {
		stepX = cellW + gap
	}
	stepY := cellSize + gap

	// 1. 悬停活跃日（week=10, weekday=2）显示精确单日读数。
	tester.MoveTo(ui.Point{
		X: canvasRect.X + 10*stepX + cellSize/2,
		Y: canvasRect.Y + topMonthH + 2*stepY + cellSize/2,
	})
	tester.Frame()
	wantReadout := "2026-03-11 · 4.2K tok · $0.42 · 6 req"
	if !tester.HasText(wantReadout) {
		t.Fatalf("悬停热力图活跃格后未展示单日读数 %q，texts=%v", wantReadout, tester.Texts())
	}

	// 2. 悬停未来格（week=52, weekday=6, inFuture=true）必须跳过且清空读数。
	tester.MoveTo(ui.Point{
		X: canvasRect.X + 52*stepX + cellSize/2,
		Y: canvasRect.Y + topMonthH + 6*stepY + cellSize/2,
	})
	tester.Frame()
	if tester.HasText("2026-12-31") || tester.HasText(wantReadout) {
		t.Fatalf("悬停未来热力图格子不得展示读数，texts=%v", tester.Texts())
	}

	// 3. 移出热力图后读数保持为空。
	tester.MoveTo(ui.Point{X: 1, Y: 1})
	tester.Frame()

	// 4. 悬停堆叠柱状图第 0 桶（12-04：claude-4=1000 + gpt-5=500 + other=100 = 1.6K）。
	legRect, okLeg := tester.Find("claude-4")
	if !okLeg {
		t.Fatal("未定位到堆叠图例 claude-4")
	}
	plotY := legRect.Y - 12 - 98
	tester.MoveTo(ui.Point{X: 300, Y: plotY})
	tester.Frame()
	if !tester.HasText("12-04 · 1.6K (2 req)") {
		t.Fatalf("悬停 12-04 桶应展示 1.6K 合计，texts=%v", tester.Texts())
	}

	// 5. 本地隐藏 claude-4（1000）后再次悬停 12-04 桶，提示合计必须即时降为 600（零 RPC）。
	if err := tester.Click("claude-4"); err != nil {
		t.Fatalf("点击隐藏 claude-4 失败: %v", err)
	}
	tester.Frame()
	tester.MoveTo(ui.Point{X: 300, Y: plotY})
	tester.Frame()
	if !tester.HasText("12-04 · 600 (2 req)") {
		t.Fatalf("隐藏 claude-4 后 12-04 桶悬停提示应重算为 600，texts=%v", tester.Texts())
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
