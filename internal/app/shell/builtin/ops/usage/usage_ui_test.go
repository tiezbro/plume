// usage_ui_test.go 使用 ui.NewTester 对 plume.usage 设置页进行无头渲染、筛选切换、图例显隐、Overlay 与停用回归测试。
package usage

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/usage"
	"plume/internal/ui/tokens/theme"
)

func iPtr(v int) *int                                       { return &v }
func i64Ptr(v int64) *int64                                 { return &v }
func f64Ptr(v float64) *float64                             { return &v }
func cPtr(v session.CacheMissCause) *session.CacheMissCause { return &v }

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

func TestUsageSettingsPageHeadlessRenderAndInteractions(t *testing.T) {
	app := &state.App{DataDir: t.TempDir()}
	plug := New(app)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate 失败: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.Local)
	recs := []session.SpendRecord{
		{
			ID: 1, SessionID: "s1", Timestamp: now.UnixMilli(), Provider: "anthropic", Model: "claude-4",
			Input: 1200, Output: 400, CacheRead: 3600, CacheWrite: 300, Cost: 0.25, Priced: true,
			DurationMS: i64Ptr(2600), FirstTokenMS: i64Ptr(350), StreamMS: i64Ptr(1800), ThinkingMS: i64Ptr(500),
			Turns: iPtr(2), Tools: iPtr(2), ToolMS: i64Ptr(400),
			Parts: session.SpendParts{
				System: f64Ptr(600), Instructions: f64Ptr(400), Skills: f64Ptr(200), ToolDefs: f64Ptr(300),
				User: f64Ptr(900), Injected: f64Ptr(200), Assistant: f64Ptr(1200), ToolResults: f64Ptr(1300),
				OutputThinking: f64Ptr(120), OutputReply: f64Ptr(280),
			},
			MissTokens: iPtr(1800), MissCost: f64Ptr(0.04), MissCause: cPtr(session.MissCausePrompt),
		},
		{
			ID: 2, SessionID: "s2", Timestamp: now.AddDate(0, 0, -2).UnixMilli(), Provider: "openai", Model: "gpt-5",
			Input: 800, Output: 200, Cost: 0, Priced: false,
			DurationMS: i64Ptr(1200), FirstTokenMS: i64Ptr(200), StreamMS: i64Ptr(900),
			Turns: iPtr(1),
		},
	}
	sums := []session.Summary{
		{ID: "s1", UpdatedAt: now.UnixMilli(), Archived: false},
		{ID: "s2", UpdatedAt: now.AddDate(0, 0, -2).UnixMilli(), Archived: true},
	}
	plug.SetTestData(recs, sums, now)

	// 1. 浅色与深色过渡态均可完整渲染全部卡片、≥ 未定价标记、堆叠柱状图、双环图、缓存未命中与热力图。
	for _, mix := range []float32{0, 0.5, 1} {
		dark := mix > 0.5
		pal := theme.Compute(dark, theme.AccentBlue, 0.6)
		pal.DarkMix = mix
		pal.Reduced = true
		tester := ui.NewTester(func() {
			plug.BuildSettingsBody(locales.In("zh-Hans"))
			plug.BuildSettingsOverlays(locales.In("zh-Hans"))
		}, 920, 1400)
		tester.SetLocale("zh-Hans")
		tester.Frame()
		tester.Frame()
		for _, want := range []string{"有效 Token", "≥ $0.25", "用量趋势", "Token 构成", "缓存读取", "缓存写入", "未缓存", "耗时构成", "缓存未命中分析", "年度活动热力图"} {
			if !tester.HasText(want) {
				t.Fatalf("darkMix=%.1f 缺少文案 %q，实际文本=%v", mix, want, tester.Texts())
			}
		}
		// 堆叠柱状图图例在 Tokens 维度下必须携带百分比占比（claude-4: 1900/2900=65.5%，gpt-5: 1000/2900=34.5%）。
		if !tester.HasText("65.5%") || !tester.HasText("34.5%") {
			t.Fatalf("darkMix=%.1f 堆叠图例缺少百分比占比，实际文本=%v", mix, tester.Texts())
		}
		assertCleanReactive(t, tester)
	}

	// 2. 切换至「自定义」区间展开日期选择器，打开供应商浮层时 HasSettingsOverlay 必须为真。
	plug.rangeIdx = 4
	plug.filter.Range = domain.RangeCustom
	plug.recomputeReport()
	plug.setProviderMenuOpen(true)
	if !plug.HasSettingsOverlay() {
		t.Fatal("打开供应商下拉菜单后 HasSettingsOverlay 应为 true")
	}
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		plug.BuildSettingsBody(locales.In("zh-Hans"))
		plug.BuildSettingsOverlays(locales.In("zh-Hans"))
	}, 920, 1400)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !tester.HasText("anthropic") || !tester.HasText("openai") {
		t.Fatalf("供应商下拉浮层未渲染候选项: %v", tester.Texts())
	}
	// 点击筛选 anthropic 后验证供应商过滤响应并收起浮层。
	if err := tester.Click("anthropic"); err != nil {
		t.Fatalf("点击供应商选项 anthropic 失败: %v", err)
	}
	tester.Frame()
	if plug.filter.Provider != "anthropic" || plug.HasSettingsOverlay() {
		t.Fatalf("选择供应商后状态异常: provider=%q overlay=%v", plug.filter.Provider, plug.HasSettingsOverlay())
	}
	// 点击堆叠图例切换系列显隐与点击热力图层级图例 L1 均保持零信号违例。
	if err := tester.Click("L1"); err != nil {
		t.Fatalf("点击热力图层级图例 L1 失败: %v", err)
	}
	tester.Frame()
	if !plug.hiddenHeatLvl[1] {
		t.Fatal("点击 L1 后应切换 hiddenHeatLvl[1]=true")
	}
	plug.ResetSettingsOverlays()
	if plug.HasSettingsOverlay() {
		t.Fatal("ResetSettingsOverlays 后 HasSettingsOverlay 应为 false")
	}
	assertCleanReactive(t, tester)

	// 3. 验证英文态全量文案与三路缓存占比徽标，以及切换至 MetricSpeed 时堆叠图例不展示百分比。
	en := locales.In("en")
	testerEn := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		plug.BuildSettingsBody(en)
		plug.BuildSettingsOverlays(en)
	}, 920, 1400)
	testerEn.SetLocale("en")
	defer testerEn.SetLocale("")
	// 恢复全部区间与供应商（取消上一步 RangeCustom 与 anthropic 过滤），便于验证双模型堆叠占比与 Speed 切换。
	plug.filter.Range = domain.RangeAll
	plug.rangeIdx = 3
	plug.filter.Provider = ""
	plug.filter.Metric = domain.MetricTokens
	plug.metricIdx = 0
	plug.recomputeReport()
	testerEn.Frame()
	testerEn.Frame()
	for _, want := range []string{en.UsageStackedTitle(), en.UsageTokenPartsTitle(), en.UsageCacheReadShare(), en.UsageCacheWriteShare(), en.UsageUncachedInputShare(), "65.5%", "34.5%"} {
		if !testerEn.HasText(want) {
			t.Fatalf("英文态缺少预期文案 %q，texts=%v", want, testerEn.Texts())
		}
	}
	for _, txt := range testerEn.Texts() {
		for _, r := range txt {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文态用量页残留中文文本 %q", txt)
			}
		}
	}
	// 点击切换至速度指标（Speed），堆叠图例必须仅展示 t/s 速率，不得出现百分比后缀。
	if err := testerEn.Click(en.UsageMetricSpeed()); err != nil {
		t.Fatalf("点击切换速度指标失败: %v", err)
	}
	testerEn.Frame()
	testerEn.Frame()
	if plug.filter.Metric != domain.MetricSpeed {
		t.Fatalf("点击速度分段后 Metric 应切为 MetricSpeed，got=%q", plug.filter.Metric)
	}
	foundSpeedLegend := false
	for _, txt := range testerEn.Texts() {
		if strings.Contains(txt, "t/s") {
			if txt != "0 t/s" {
				foundSpeedLegend = true
			}
			if strings.Contains(txt, "%") {
				t.Fatalf("MetricSpeed 图例不得包含百分比占比: %q", txt)
			}
		}
	}
	if !foundSpeedLegend {
		t.Fatalf("切换至 MetricSpeed 后未找到非零 t/s 堆叠图例文本: %v", testerEn.Texts())
	}
	assertCleanReactive(t, testerEn)

	// 4. 停用后不再渲染页面内容。
	if err := plug.Deactivate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testerOff := ui.NewTester(func() {
		plug.BuildSettingsBody(locales.In("zh-Hans"))
	}, 920, 900)
	testerOff.Frame()
	if testerOff.HasText("有效 Token") {
		t.Fatal("停用插件后不应再渲染使用统计设置页主体")
	}
	assertCleanReactive(t, testerOff)
}

func TestUsageAutoRefreshVisibleSyncNoDataRace(t *testing.T) {
	app := &state.App{DataDir: t.TempDir()}
	plug := New(app)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate 失败: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()
	plug.refreshSec.Store(1)

	// 模拟后台并发读可见态与主线程高频切换设置页状态，验证 -race 下无数据竞争。
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = plug.isUsagePageVisible()
				plug.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnFinished})
			}
		}
	}()

	for i := 0; i < 60; i++ {
		app.Settings.SettingsOpen = i%2 == 0
		if i%3 == 0 {
			app.Settings.SettingsSection = state.SecUsage
		} else {
			app.Settings.SettingsSection = state.SecGeneral
		}
		_ = plug.HasSettingsOverlay()
		if !app.Settings.SettingsOpen {
			plug.ResetSettingsOverlays()
		}
	}
	close(stop)
	wg.Wait()

	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = state.SecUsage
	_ = plug.HasSettingsOverlay()
	if !plug.isUsagePageVisible() {
		t.Fatal("同步后可见态应为 true")
	}
	plug.ResetSettingsOverlays()
	if plug.isUsagePageVisible() {
		t.Fatal("ResetSettingsOverlays 后可见态应为 false")
	}
}
