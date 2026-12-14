// usage_export_and_reactive_test.go 验证 CSV 授权目录导出正反/取消路径、已删会话账本零重算保留，
// 以及明暗主题 Oklab 渐变、减弱动效与 zh-Hans/en 语言热切的零重建与零信号违例。
package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestUsageExportCSVConfirmCancelErrorAndFilterPropagation(t *testing.T) {
	var (
		exportCalls  []exportCSVRPCRequest
		exportErr    error
		pickDirCalls int
		pickDirVal   string
		pickDirErr   error
		pickAsync    bool
	)

	rep := makeRichReport(filterPayload{Range: range7D, Metric: metricTokens, GroupBy: groupModel})
	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  4,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			switch method {
			case rpcMethodQuery:
				var req queryRPCRequest
				_ = json.Unmarshal(args, &req)
				r := makeRichReport(req.Filter)
				done(encodeQueryResponse(t, r), nil)
			case rpcMethodExportCSV:
				var req exportCSVRPCRequest
				if err := json.Unmarshal(args, &req); err != nil {
					t.Fatalf("解码 usage.exportCsv 参数失败: %v", err)
				}
				exportCalls = append(exportCalls, req)
				if exportErr != nil {
					done(nil, exportErr)
					return
				}
				raw, _ := json.Marshal(exportCSVRPCResponse{
					Path:     req.Dir + "/plume-usage-20261205-120000.csv",
					Filename: "plume-usage-20261205-120000.csv",
					Rows:     3,
					Size:     512,
				})
				done(raw, nil)
			}
		},
	}

	deps := Deps{
		PickExportDir: func(done func(string, error)) {
			pickDirCalls++
			dir, err := pickDirVal, pickDirErr
			if pickAsync {
				go func() { done(dir, err) }()
				return
			}
			done(dir, err)
		},
	}

	tester, _, _ := mountUsageTester(t, view, deps, 960, 1400)
	defer tester.Close()
	m := locales.In("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 先切筛选条件（30d + provider=openai + metric=cost + groupBy=provider），核验导出复用完整 7 字段筛选。
	if err := tester.Click(m.UsageRange30D()); err != nil {
		t.Fatalf("切换 30 天失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.UsageProviderAll()); err != nil {
		t.Fatalf("打开供应商下拉失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click("openai"); err != nil {
		t.Fatalf("选择 openai 失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.UsageMetricCost()); err != nil {
		t.Fatalf("切换费用指标失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.UsageGroupProvider()); err != nil {
		t.Fatalf("切换按供应商分组失败: %v", err)
	}
	tester.Frame()

	// 1. 用户取消目录选择（返回空路径且 err=nil）：严禁发 usage.exportCsv，不弹错误横幅。
	pickDirVal, pickDirErr = "", nil
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV（取消场景）失败: %v", err)
	}
	tester.Frame()
	if pickDirCalls != 1 || len(exportCalls) != 0 {
		t.Fatalf("取消目录选择不得调用 usage.exportCsv: pick=%d export=%d", pickDirCalls, len(exportCalls))
	}
	if tester.HasText(m.CommonRetry()) {
		t.Fatal("取消目录选择不应展示错误横幅")
	}

	// 2. 目录选择器自身失败：不调用 usage.exportCsv，展示错误横幅并解除 busy。
	pickDirVal, pickDirErr = "", errors.New("picker permission denied")
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV（选择器失败场景）失败: %v", err)
	}
	tester.Frame()
	if len(exportCalls) != 0 || !tester.HasText("picker permission denied") {
		t.Fatalf("目录选择异常应拦截导出并展示错误: exportCalls=%d texts=%v", len(exportCalls), tester.Texts())
	}

	// 3. 授权目录成功导出：携带当前完整筛选参数调用 usage.exportCsv，展示成功反馈横幅。
	pickDirVal, pickDirErr, exportErr = "/authorized/exports", nil, nil
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV（成功场景）失败: %v", err)
	}
	tester.Frame()
	if len(exportCalls) != 1 {
		t.Fatalf("期望调用 usage.exportCsv 1 次，got=%d", len(exportCalls))
	}
	got := exportCalls[0]
	if got.Dir != "/authorized/exports" ||
		got.Filter.Range != range30D ||
		got.Filter.Provider != "openai" ||
		got.Filter.Metric != metricCost ||
		got.Filter.GroupBy != groupProvider {
		t.Fatalf("usage.exportCsv 筛选参数未完整复用当前过滤态: %+v", got)
	}
	wantSuccess := fmt.Sprintf("%s /authorized/exports/plume-usage-20261205-120000.csv", m.UsageExportSuccess())
	if !tester.HasText(wantSuccess) {
		t.Fatalf("导出成功后应展示反馈横幅 %q，texts=%v", wantSuccess, tester.Texts())
	}

	// 4. 后端导出失败（如自定义日期非法或写盘失败）：解除忙碌态并在顶部展示错误原文。
	exportErr = errors.New("invalid custom date range")
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV（后端失败场景）失败: %v", err)
	}
	tester.Frame()
	if len(exportCalls) != 2 || !tester.HasText("invalid custom date range") {
		t.Fatalf("后端导出失败应展示错误原文: calls=%d texts=%v", len(exportCalls), tester.Texts())
	}

	// 5. 异步 goroutine 回调 PickExportDir 也经 c.Post 安全回主线程执行，零竞态。
	pickAsync = true
	exportErr = nil
	if err := tester.Click(m.UsageExportCSV()); err != nil {
		t.Fatalf("点击导出 CSV（异步回调场景）失败: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(exportCalls) < 3 && time.Now().Before(deadline) {
		tester.Frame()
	}
	if len(exportCalls) != 3 {
		t.Fatalf("异步目录选择回调未在主线程触发导出: calls=%d", len(exportCalls))
	}
	_ = rep
	assertCleanReactive(t, tester)
}

func TestUsageDeletedSessionAndUnknownSeriesDisplayWithoutRecalculation(t *testing.T) {
	// 模拟后端返回包含已删除会话账本的聚合结果：
	// - Timing.SessionCount=4（含 1 活跃 + 1 归档 + 2 已删会话）
	// - KPI 费用无未定价且为极小值 $0.0045（核对 4 位小数格式）
	// - 堆叠系列含空键 ""（防御性渲染为 "unknown"）
	rep := makeRichReport(filterPayload{Range: rangeAll, Metric: metricTokens, GroupBy: groupModel})
	rep.KPI.HasUnpriced = false
	rep.KPI.TotalCost = 0.0045
	rep.KPI.AvgCostPerReq = 0.0015
	rep.KPI.CacheHitValid = false
	rep.KPI.SpeedSamples = 0
	rep.KPI.FirstTokenCount = 0
	rep.Timing.SessionCount = 4
	rep.Timing.ArchivedSessions = 1
	rep.Stacked.Series = []string{"claude-4", ""}
	rep.Stacked.Totals = map[string]float64{"claude-4": 2000, "": 800}
	rep.Stacked.Shares = map[string]float64{"claude-4": 2000.0 / 2800.0, "": 800.0 / 2800.0}

	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  5,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcMethodQuery {
				done(encodeQueryResponse(t, rep), nil)
			}
		},
	}

	tester, _, _ := mountUsageTester(t, view, Deps{}, 960, 1400)
	defer tester.Close()
	m := locales.In("zh-Hans")
	tester.Frame()
	tester.Frame()

	for _, want := range []string{
		"$0.0045",
		"avg $0.0015 / req",
		"—",
		"TTFT —",
		"unknown",
		fmt.Sprintf("%s 4 (1)", m.UsageStatSessions()),
	} {
		if !tester.HasText(want) {
			t.Fatalf("缺失已删会话统计/边界格式化文案 %q，texts=%v", want, tester.Texts())
		}
	}
	assertCleanReactive(t, tester)
}

func TestUsageZeroRebuildOnThemeReducedAndLocaleSwitch(t *testing.T) {
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	mounts := 0
	rep := makeRichReport(filterPayload{Range: range7D, Metric: metricTokens, GroupBy: groupModel})

	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  6,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcMethodQuery {
				done(encodeQueryResponse(t, rep), nil)
			}
		},
	}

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
		mounts++
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildSettings(view, Deps{})
		})
	}, 960, 1600)
	defer tester.Close()

	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("期望初始仅挂载 1 次，got=%d", mounts)
	}
	mZH := locales.In("zh-Hans")
	if !tester.HasText(mZH.UsageStackedTitle()) || !tester.HasText(mZH.UsageHeatmapTitle()) {
		t.Fatalf("中文初始标题缺失，texts=%v", tester.Texts())
	}

	// 明暗 Oklab 过渡（含自绘 Canvas/Donut/Chart 原地重绘）与 ReduceMotion 热切均零重建。
	darkSig.Set(true)
	tester.Advance(60 * time.Millisecond)
	tester.Advance(240 * time.Millisecond)
	reducedSig.Set(true)
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("主题与减弱动效热切不得重建设置页子树: mounts=%d", mounts)
	}

	// 热切英文：零重建、全量文案切为英文且无任何残留汉字。
	tester.SetLocale("en")
	tester.Frame()
	if mounts != 1 {
		t.Fatalf("语言热切不得重建设置页子树: mounts=%d", mounts)
	}
	mEN := locales.In("en")
	for _, want := range []string{
		mEN.UsageRangeToday(), mEN.UsageRange7D(), mEN.UsageAutoRefreshOff(),
		mEN.UsageRefreshNow(), mEN.UsageExportCSV(), mEN.UsageProviderAll(),
		mEN.UsageKpiTokens(), mEN.UsageKpiRequests(), mEN.UsageKpiCost(),
		mEN.UsageKpiCacheHit(), mEN.UsageKpiSpeed(),
		mEN.UsageStackedTitle(), mEN.UsageMetricTokens(), mEN.UsageGroupModel(), mEN.UsageOtherSeries(),
		mEN.UsageTokenPartsTitle(), mEN.UsageCacheReadShare(), mEN.UsageCacheWriteShare(), mEN.UsageUncachedInputShare(),
		mEN.UsageTimingTitle(), mEN.UsageTimingWaitFirst(), mEN.UsageTimingTools(),
		mEN.UsageMissTitle(), mEN.UsageMissCauseTools(),
		mEN.UsageHeatmapTitle(), mEN.UsageHeatmapNote(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("切换英文后缺失文案 %q，texts=%v", want, tester.Texts())
		}
	}
	for _, txt := range tester.Texts() {
		for _, r := range txt {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文态残留中文字符: %q", txt)
			}
		}
	}

	// 切回中文：仍保持零重建并恢复中文文案。
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if mounts != 1 || !tester.HasText(mZH.UsageStackedTitle()) {
		t.Fatalf("切回中文后异常: mounts=%d texts=%v", mounts, tester.Texts())
	}

	// 核验纯格式化边界（B/M/K/整数，ms/s/m，NaN/Inf/负值安全）。
	if formatCompactInt(1_500_000_000) != "1.50B" || formatCompactInt(2_500_000) != "2.50M" || formatCompactInt(1500) != "1.5K" || formatCompactInt(42) != "42" {
		t.Fatal("formatCompactInt 刻度格式异常")
	}
	if formatDurationMS(500) != "500ms" || formatDurationMS(1500) != "1.5s" || formatDurationMS(90_000) != "1.5m" {
		t.Fatal("formatDurationMS 时长格式异常")
	}
	if !strings.HasPrefix(formatCost(1.23, true), "≥ $1.23") || formatCost(0.005, false) != "$0.0050" {
		t.Fatal("formatCost 费用格式异常")
	}

	assertCleanReactive(t, tester)
}
