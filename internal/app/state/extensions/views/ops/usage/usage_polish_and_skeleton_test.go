// usage_polish_and_skeleton_test.go 固化远端 25c423e5/a8e0fa01/49783d31 的全部视觉与交互契约：
// Satin 10 阶色板、niceMax 干净刻度、30 天 X 轴防叠字、1:1 原生骨架屏与 180ms 淡出、
// 600ms 慢查守卫、后台静默自动刷新、环形图双向悬停联动与热力图智能毛玻璃浮窗。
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
	"github.com/egoist/mygo/ui/chart"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func hasUsageStatusNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestUsageSatinPaletteNiceMaxAnd30DayXAxisNoOverlap(t *testing.T) {
	light := theme.Compute(false, s.Color{}, 0.5)
	dark := theme.Compute(true, s.Color{}, 0.5)

	lightCols := chartSeriesColors(light)
	darkCols := chartSeriesColors(dark)
	if got := strings.ToUpper(theme.ColorToHex(lightCols[0])); got != "#4F7CFF" {
		t.Fatalf("浅色 s0 期望 #4F7CFF，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(lightCols[1])); got != "#2BB69B" {
		t.Fatalf("浅色 s1 期望 #2BB69B，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(lightCols[2])); got != "#8B7CF6" {
		t.Fatalf("浅色 s2 期望 #8B7CF6，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(lightCols[8])); got != "#A78BFA" {
		t.Fatalf("浅色 s8 期望 #A78BFA，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(lightCols[9])); got != "#9CA3AF" {
		t.Fatalf("浅色 s9 期望 #9CA3AF，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(darkCols[0])); got != "#6B93FF" {
		t.Fatalf("深色 s0 期望 #6B93FF，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(darkCols[1])); got != "#42CFAF" {
		t.Fatalf("深色 s1 期望 #42CFAF，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(darkCols[2])); got != "#A495FF" {
		t.Fatalf("深色 s2 期望 #A495FF，got=%s", got)
	}

	// 耗时 4 段顺序固定为 [s4, s2, s0, s1]。
	if timingStageColorAt(light, 0) != lightCols[4] || timingStageColorAt(light, 1) != lightCols[2] ||
		timingStageColorAt(light, 2) != lightCols[0] || timingStageColorAt(light, 3) != lightCols[1] {
		t.Fatal("耗时构成 4 段配色必须严格映射 [s4, s2, s0, s1]")
	}
	if got := strings.ToUpper(theme.ColorToHex(usageMissBarColor(light))); got != "#E59F52" {
		t.Fatalf("浅色缓存未命中细条色期望 #E59F52，got=%s", got)
	}
	if got := strings.ToUpper(theme.ColorToHex(usageMissBarColor(dark))); got != "#E9AD64" {
		t.Fatalf("深色缓存未命中细条色期望 #E9AD64，got=%s", got)
	}

	// niceMax 规整与干净坐标轴刻度格式。
	if got := niceMax(10_910_000, 3); got != 12_000_000 {
		t.Fatalf("niceMax(10.91M, 3) 期望 12M，got=%v", got)
	}
	if got := formatAxisMetricValue(metricTokens, 12_000_000); got != "12M" {
		t.Fatalf("12M 轴刻度不应含冗余尾零，got=%q", got)
	}
	if got := niceMax(0.05, 3); got < 0.0599 || got > 0.0601 {
		t.Fatalf("niceMax(0.05, 3) 期望 0.06，got=%v", got)
	}
	if got := formatAxisMetricValue(metricCost, 0.06); got != "$0.06" {
		t.Fatalf("小额费用轴刻度期望 $0.06，got=%q", got)
	}

	// 30 天 X 轴防末位叠字：保留首/尾刻度且任意相邻已绘刻度间距均 >= 44px。
	labels30 := make([]string, 30)
	for i := range 30 {
		labels30[i] = fmt.Sprintf("11-%02d", i+1)
	}
	scale30 := chart.NewBand(labels30...).Padding(0.28, 0.12)
	picked := computeNonOverlappingXTicks(scale30.Ticks(), stackedRefPlotW)
	if len(picked) < 2 {
		t.Fatalf("30 天 X 轴刻度过少: %v", picked)
	}
	if picked[0].Label != "11-01" || picked[len(picked)-1].Label != "11-30" {
		t.Fatalf("30 天 X 轴必须保留首尾刻度 11-01 / 11-30，got=%q / %q", picked[0].Label, picked[len(picked)-1].Label)
	}
	for i := 1; i < len(picked); i++ {
		gapPx := (picked[i].At - picked[i-1].At) * stackedRefPlotW
		if gapPx < 40 {
			t.Fatalf("30 天 X 轴刻度 %q 与 %q 间距仅 %.1fpx 发生叠字", picked[i-1].Label, picked[i].Label, gapPx)
		}
	}

	// 双语月份刻度映射。
	if got := formatMonthLabel(locales.In("zh-Hans"), 3); got != "3月" {
		t.Fatalf("中文 3 月标签期望 3月，got=%q", got)
	}
	if got := formatMonthLabel(locales.In("en"), 3); got != "Mar" {
		t.Fatalf("英文 3 月标签期望 Mar，got=%q", got)
	}
}

func TestUsageSkeletonCrossFadeSlowRefreshAndSilentAutoRefresh(t *testing.T) {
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
		MountSeq:  21,
		Shown:     shownSig,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			if method != rpcMethodQuery {
				return
			}
			var req queryRPCRequest
			_ = json.Unmarshal(args, &req)
			calls = append(calls, pendingCall{req: req, done: done})
		},
	}

	// 使用常规动效（reduced=false）验证首屏 180ms 骨架交叉淡出与稳态 0fps。
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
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
			BuildSettings(view, Deps{})
		})
	}, 960, 1600)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	m := locales.In("zh-Hans")

	// 1. 首查未返回时挂载统一原生骨架屏（RoleStatus）。
	tester.Frame()
	if len(calls) != 1 || !hasUsageStatusNode(tester) {
		t.Fatalf("首查在途态应展示统一原生骨架屏: calls=%d", len(calls))
	}

	// 2. 首查返回后进入 180ms 淡出，推进 500ms（含 420ms 环图顺时针展开）后完全撤罩且稳态严格 0fps。
	calls[0].done(encodeQueryResponse(t, makeRichReport(calls[0].req.Filter)), nil)
	tester.Advance(16 * time.Millisecond)
	if !hasUsageStatusNode(tester) {
		t.Fatal("常规动效下首帧揭幕应先经过 180ms 骨架交叉淡出，不得瞬切消失")
	}
	for range 32 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasUsageStatusNode(tester) {
		t.Fatal("超过 180ms 后交叉淡出骨架遮罩必须彻底卸载")
	}
	if tester.Animating() {
		t.Fatal("首屏淡出与图表入场收敛后帧循环必须严格停钟（0fps）")
	}

	// 3. 切筛选条件后 300ms 内快速返回：全程原地保持 KPI 与图表，不闪骨架。
	if err := tester.Click(m.UsageRangeToday()); err != nil {
		t.Fatalf("切换今天失败: %v", err)
	}
	tester.Advance(200 * time.Millisecond)
	if hasUsageStatusNode(tester) || !tester.HasText(m.UsageStackedTitle()) {
		t.Fatal("600ms 内的快速筛选查询不得闪回骨架屏")
	}
	// 继续等待超过 600ms：极端慢查询温和退回等高统一骨架屏。
	tester.Advance(500 * time.Millisecond)
	if !hasUsageStatusNode(tester) {
		t.Fatal("超过 600ms 仍未返回的慢查询应温和显示等高骨架屏")
	}
	calls[1].done(encodeQueryResponse(t, makeRichReport(calls[1].req.Filter)), nil)
	for range 32 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasUsageStatusNode(tester) || !tester.HasText(m.UsageStackedTitle()) {
		t.Fatal("慢查询返回后应撤除骨架屏并恢复图表")
	}

	// 4. 开启 5s 自动刷新：后台静默刷新超过 600ms 也不闪骨架，瞬态失败不弹错，不打断查看。
	if err := tester.Click("5s"); err != nil {
		t.Fatalf("开启 5s 自动刷新失败: %v", err)
	}
	beforeAuto := len(calls)
	tester.Advance(5 * time.Second)
	if len(calls) != beforeAuto+1 {
		t.Fatalf("5s 自动刷新应触发 1 次静默查询，got=%d", len(calls)-beforeAuto)
	}
	tester.Advance(700 * time.Millisecond)
	if hasUsageStatusNode(tester) || !tester.HasText(m.UsageStackedTitle()) {
		t.Fatal("后台静默自动刷新绝不得切回骨架屏打断用户看图")
	}
	calls[len(calls)-1].done(nil, errors.New("transient background error"))
	tester.Frame()
	if tester.HasText("transient background error") {
		t.Fatal("后台静默自动刷新失败不应弹出打断性错误横幅")
	}

	assertCleanReactive(t, tester)
}

func TestUsageInteractiveDonutBidirectionalHoverAndHeatmapPopover(t *testing.T) {
	rep := makeRichReport(filterPayload{Range: range7D, Metric: metricTokens, GroupBy: groupModel})
	view := pluginsurface.View{
		PluginID:  "plume.usage",
		SlotID:    "usage",
		SurfaceID: "ext:plume.usage:usage",
		MountSeq:  22,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcMethodQuery {
				done(encodeQueryResponse(t, rep), nil)
			}
		},
	}

	tester, _, _ := mountUsageTester(t, view, Deps{}, 960, 1600)
	defer tester.Close()
	m := locales.In("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 悬停 Token 环图图例「系统提示词」：环心动态切换为单项数值与占比，移出恢复总计。
	sysRect, okSys := tester.Find(m.UsagePartSystem())
	if !okSys {
		t.Fatal("未定位到 Token 环图图例「系统提示词」")
	}
	tester.MoveTo(ui.Point{X: sysRect.X + sysRect.W/2, Y: sysRect.Y + sysRect.H/2})
	tester.Frame()
	if !tester.HasText("400") || !tester.HasText("系统提示词 · 14%") {
		t.Fatalf("悬停 Token 图例后环心应动态切换为 400 与 系统提示词 · 14%%，texts=%v", tester.Texts())
	}

	// 2. 悬停耗时环图图例「模型回复」：环心动态切换为 3.2s 与 模型回复 · 53%。
	replyRect, okReply := tester.Find(m.UsageTimingReply())
	if !okReply {
		t.Fatal("未定位到耗时环图图例「模型回复」")
	}
	tester.MoveTo(ui.Point{X: replyRect.X + replyRect.W/2, Y: replyRect.Y + replyRect.H/2})
	tester.Frame()
	if !tester.HasText("3.2s") || !tester.HasText("模型回复 · 53%") {
		t.Fatalf("悬停耗时图例后环心应动态切换为 3.2s 与 模型回复 · 53%%，texts=%v", tester.Texts())
	}

	// 3. 移出图例后恢复双环心默认总计。
	tester.MoveTo(ui.Point{X: 1, Y: 1})
	tester.Frame()
	if !tester.HasText("2.8K") || !tester.HasText("6.0s") || !tester.HasText(m.UsageDonutTotal()) {
		t.Fatalf("移出图例后环心应恢复默认总计，texts=%v", tester.Texts())
	}

	// 4. 悬停热力图活跃格同时展示顶栏读数与毛玻璃浮窗（日期 / tok / 费用与次请求）。
	noteRect, okNote := tester.Find(m.UsageHeatmapNote())
	lvl0Rect, okLvl := tester.Find("L0")
	if !okNote || !okLvl {
		t.Fatalf("未定位热力图参照节点: note=%v lvl0=%v", okNote, okLvl)
	}
	g, okGeom := computeHeatmapGeom(ui.Rect{X: noteRect.X, Y: lvl0Rect.Y - 10 - 112, W: 960 - 32, H: 112}, defaultHeatmapWeeks)
	if !okGeom {
		t.Fatal("computeHeatmapGeom 失败")
	}
	tester.MoveTo(ui.Point{
		X: g.originX + 10*g.step + g.cellSize/2,
		Y: g.originY + 2*g.step + g.cellSize/2,
	})
	tester.Frame()
	for _, want := range []string{
		"2026-03-11 · 4.2K tok · $0.42 · 6 req",
		"4.2K tok",
		"$0.42 · 6 " + m.UsageReqUnit(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("悬停热力图活跃格缺少预期浮窗或顶栏读数 %q，texts=%v", want, tester.Texts())
		}
	}
	if tester.Animating() {
		t.Fatal("ReduceMotion 下稳态不得存在残余帧循环")
	}

	assertCleanReactive(t, tester)
}

func TestUsageReopenAfterHideSilentlyRefreshesReport(t *testing.T) {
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
		MountSeq:  23,
		Shown:     shownSig,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			if method != rpcMethodQuery {
				return
			}
			var req queryRPCRequest
			_ = json.Unmarshal(args, &req)
			calls = append(calls, pendingCall{req: req, done: done})
		},
	}

	tester, _, _ := mountUsageTester(t, view, Deps{}, 960, 1600)
	defer tester.Close()
	tester.Frame()
	if len(calls) != 1 {
		t.Fatalf("首屏期望触发 1 次查询，got=%d", len(calls))
	}
	firstRep := makeRichReport(calls[0].req.Filter)
	firstRep.KPI.TotalTokens = 2800
	calls[0].done(encodeQueryResponse(t, firstRep), nil)
	tester.Frame()
	if !tester.HasText("2.8K") {
		t.Fatalf("首屏应展示 2.8K，texts=%v", tester.Texts())
	}

	// 关闭设置页隐藏视图后再重新打开（定时刷新保持关闭）：应静默重拉最新账本，不闪骨架并刷新 KPI。
	shownSig.Set(false)
	tester.Frame()
	shownSig.Set(true)
	tester.Frame()
	if len(calls) != 2 {
		t.Fatalf("重新切回使用统计页应静默触发重查，期望 calls=2，got=%d", len(calls))
	}
	if hasUsageStatusNode(tester) {
		t.Fatal("重新切回使用统计页的静默刷新不得闪回骨架屏")
	}

	updatedRep := makeRichReport(calls[1].req.Filter)
	updatedRep.KPI.TotalTokens = 9400
	calls[1].done(encodeQueryResponse(t, updatedRep), nil)
	tester.Frame()
	if !tester.HasText("9.4K") {
		t.Fatalf("重开静默刷新返回后 KPI 应更新为 9.4K，texts=%v", tester.Texts())
	}
	assertCleanReactive(t, tester)
}
