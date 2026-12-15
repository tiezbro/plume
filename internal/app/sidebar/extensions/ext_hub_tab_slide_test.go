// ext_hub_tab_slide_test.go 验证插件市场「插件 / 技能 / 连接器」切换的物理滑轨左右方向过渡、
// 页头静止、连点打断/折返承接、减弱动效瞬切、高切矮不截断、多实例隔离与筛选条「更多」句柄不串扰。
package extensions

import (
	"fmt"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/ui/tokens/theme"
)

type hubSlideFixture struct {
	hub       *stateext.HubState
	host      HubHost
	openedIDs []string
}

func newHubSlideFixture(pluginCount int, includeConnectors, extraShelves bool) *hubSlideFixture {
	fx := &hubSlideFixture{
		hub: &stateext.HubState{ActiveTab: stateext.TabPlugins},
	}
	fx.hub.EnsureInit()
	fx.hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	fx.hub.Market.SetFilter(stateext.TabSkills, stateext.FilterAll)
	fx.hub.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)

	shelves := []string{"开发", "工作流", "工具", "文档", "数据", "安全", "设计"}
	entries := make([]coremarket.Entry, 0, pluginCount+12)
	for i := range max(3, pluginCount) {
		cat := "开发"
		if extraShelves {
			cat = shelves[i%len(shelves)]
		}
		entries = append(entries, coremarket.Entry{
			ID: fmt.Sprintf("plg-%02d", i+1), Kind: coremarket.KindPlugin,
			Name: fmt.Sprintf("Alpha Plugin %02d", i+1), Description: "插件目录测试卡片", Version: "1.0.0", Author: "Plume", Category: cat,
		})
	}
	skillCount := 3
	if extraShelves {
		skillCount = len(shelves)
	}
	for i := range skillCount {
		cat := "工具"
		if extraShelves {
			cat = shelves[i%len(shelves)]
		}
		entries = append(entries, coremarket.Entry{
			ID: fmt.Sprintf("skl-%02d", i+1), Kind: coremarket.KindSkill,
			Name: fmt.Sprintf("Beta Skill %d", i+1), Description: "技能目录测试卡片", Version: "1.0.0", Author: "Plume", Category: cat, SkillsCount: 2,
		})
	}
	if includeConnectors {
		for i := range 3 {
			entries = append(entries, coremarket.Entry{
				ID: fmt.Sprintf("conn-%02d", i+1), Kind: coremarket.KindConnector,
				Name: fmt.Sprintf("Gamma Connector %d", i+1), Description: "连接器目录测试卡片", Version: "1.0.0", Author: "Plume", Category: "云与运维",
			})
		}
	}
	fx.hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: entries, Loaded: true}
	fx.host = HubHost{
		WorkspaceContextHost: WorkspaceContextHost{HasTopWindowHeader: true},
		MarketOpsHost: MarketOpsHost{
			OnLoadMarketReadme: func(e coremarket.Entry) { fx.openedIDs = append(fx.openedIDs, e.ID) },
		},
	}
	return fx
}

func newHubSlideTester(hub *stateext.HubState, host HubHost, reduced bool, w, h int) *ui.Tester {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = reduced
	host.Reduced = reduced
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildHubPage(hub, host)
	}, float32(w), float32(h))
	tester.Frame()
	tester.Frame()
	return tester
}

func hubMustFind(t *testing.T, tester *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tester.Find(label)
	if !ok {
		t.Fatalf("未找到控件 %q，当前文本=%v", label, tester.Texts())
	}
	return r
}

func hubMustClick(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("点击 %q 失败：%v", label, err)
	}
}

func hubStepFrame(tester *ui.Tester, d time.Duration) {
	if d > 0 {
		tester.Advance(d)
	}
	tester.Frame()
}

func hubAssertRectNear(t *testing.T, label string, got, want ui.Rect, tol float64) {
	t.Helper()
	if math.Abs(float64(got.X-want.X)) > tol || math.Abs(float64(got.Y-want.Y)) > tol || math.Abs(float64(got.W-want.W)) > tol {
		t.Fatalf("%s 坐标应静止/归位：got=%+v want=%+v tol=%.1f", label, got, want, tol)
	}
}

func hubAssertVisibleShiftedLeft(t *testing.T, label string, cur, rest ui.Rect) {
	t.Helper()
	if cur.W <= 0 || cur.H <= 0 || cur.X >= rest.X-40 {
		t.Fatalf("%s 应在视口内明显向左滑出：cur=%+v rest=%+v", label, cur, rest)
	}
}

func hubAssertVisibleShiftedRight(t *testing.T, label string, cur, rest ui.Rect, clipRight float32) {
	t.Helper()
	if cur.W <= 0 || cur.H <= 0 || cur.X <= rest.X+40 || cur.X >= clipRight {
		t.Fatalf("%s 应在视口内明显向右偏移：cur=%+v rest=%+v clipRight=%.1f", label, cur, rest, clipRight)
	}
}

func TestHubTabSlideDirectionAndStaticHeader(t *testing.T) {
	const winW, winH = 1160, 760
	fx := newHubSlideFixture(3, true, false)
	tester := newHubSlideTester(fx.hub, fx.host, false, winW, winH)
	hubStepFrame(tester, 400*time.Millisecond)

	tabPluginsRest := hubMustFind(t, tester, "插件")
	tabSkillsRest := hubMustFind(t, tester, "技能")
	tabConnRest := hubMustFind(t, tester, "连接器")
	col1Rest := hubMustFind(t, tester, "Alpha Plugin 01")
	col3Rest := hubMustFind(t, tester, "Alpha Plugin 03")

	assertHeaderStatic := func(phase string) {
		t.Helper()
		hubAssertRectNear(t, phase+" 顶栏「插件」", hubMustFind(t, tester, "插件"), tabPluginsRest, 0.5)
		hubAssertRectNear(t, phase+" 顶栏「技能」", hubMustFind(t, tester, "技能"), tabSkillsRest, 0.5)
		hubAssertRectNear(t, phase+" 顶栏「连接器」", hubMustFind(t, tester, "连接器"), tabConnRest, 0.5)
	}

	// 1. 向右切：插件(0) -> 技能(1)，取第 3 列退场卡 + 第 1 列入场卡确保 80ms 时双层均完整位于视口内。
	hubMustClick(t, tester, "技能")
	hubStepFrame(tester, 80*time.Millisecond)
	outPlugin3, inSkill1 := hubMustFind(t, tester, "Alpha Plugin 03"), hubMustFind(t, tester, "Beta Skill 1")
	hubAssertVisibleShiftedLeft(t, "插件->技能 退场层", outPlugin3, col3Rest)
	hubAssertVisibleShiftedRight(t, "插件->技能 入场层", inSkill1, col1Rest, float32(winW))
	if outPlugin3.X+outPlugin3.W >= inSkill1.X {
		t.Fatalf("向右切时退场卡片应严格位于入场卡片左侧（零重叠）：out=%+v in=%+v", outPlugin3, inSkill1)
	}
	assertHeaderStatic("插件->技能中段")

	hubStepFrame(tester, 450*time.Millisecond)
	if _, still := tester.Find("Alpha Plugin 01"); still {
		t.Fatal("插件->技能 收敛后插件退场层应彻底移除")
	}
	skillCol1Rest := hubMustFind(t, tester, "Beta Skill 1")
	skillCol3Rest := hubMustFind(t, tester, "Beta Skill 3")
	// 技能卡保持横排左图标（相对 Arc 垂直三段插件卡标题缩进固定差值），列宽步距与静止归位均须严格一致。
	if math.Abs(float64((skillCol3Rest.X-skillCol1Rest.X)-(col3Rest.X-col1Rest.X))) > 0.5 {
		t.Fatalf("技能收敛后 3 列网格步距应与插件一致：skill=(%.1f..%.1f) plugin=(%.1f..%.1f)", skillCol1Rest.X, skillCol3Rest.X, col1Rest.X, col3Rest.X)
	}
	hubStepFrame(tester, 200*time.Millisecond)
	hubAssertRectNear(t, "技能收敛静止归位", hubMustFind(t, tester, "Beta Skill 1"), skillCol1Rest, 0.5)

	// 2. 继续向右切：技能(1) -> 连接器(2)
	hubMustClick(t, tester, "连接器")
	hubStepFrame(tester, 80*time.Millisecond)
	outSkill3, inConn1 := hubMustFind(t, tester, "Beta Skill 3"), hubMustFind(t, tester, "Gamma Connector 1")
	hubAssertVisibleShiftedLeft(t, "技能->连接器 退场层", outSkill3, skillCol3Rest)
	hubAssertVisibleShiftedRight(t, "技能->连接器 入场层", inConn1, skillCol1Rest, float32(winW))
	if outSkill3.X+outSkill3.W >= inConn1.X {
		t.Fatalf("技能->连接器 中段应零重叠：out=%+v in=%+v", outSkill3, inConn1)
	}
	assertHeaderStatic("技能->连接器中段")

	hubStepFrame(tester, 450*time.Millisecond)
	if _, still := tester.Find("Beta Skill 1"); still {
		t.Fatal("技能->连接器 收敛后技能退场层应彻底移除")
	}
	connCol1Rest := hubMustFind(t, tester, "Gamma Connector 1")
	if math.Abs(float64(connCol1Rest.X-col1Rest.X)) > 0.5 {
		t.Fatalf("连接器收敛后应归位：got=%+v rest=%+v", connCol1Rest, col1Rest)
	}

	// 3. 向左切回：连接器(2) -> 插件(0)，取第 1 列退场卡 + 第 3 列入场卡确保 80ms 时双层均完整位于视口内。
	hubMustClick(t, tester, "插件")
	hubStepFrame(tester, 80*time.Millisecond)
	outConn1, inPlugin3 := hubMustFind(t, tester, "Gamma Connector 1"), hubMustFind(t, tester, "Alpha Plugin 03")
	hubAssertVisibleShiftedRight(t, "连接器->插件 退场层", outConn1, connCol1Rest, float32(winW))
	hubAssertVisibleShiftedLeft(t, "连接器->插件 入场层", inPlugin3, col3Rest)
	if inPlugin3.X+inPlugin3.W >= outConn1.X {
		t.Fatalf("向左切时入场卡片应严格位于退场卡片左侧：in=%+v out=%+v", inPlugin3, outConn1)
	}
	assertHeaderStatic("连接器->插件中段")

	hubStepFrame(tester, 450*time.Millisecond)
	if _, still := tester.Find("Gamma Connector 1"); still {
		t.Fatal("连接器->插件 收敛后连接器退场层应彻底移除")
	}
	hubAssertRectNear(t, "连接器->插件收敛归位", hubMustFind(t, tester, "Alpha Plugin 01"), col1Rest, 0.5)

	// 验证收敛后点击卡片仍正常进入详情页。
	hubMustClick(t, tester, "Alpha Plugin 01")
	tester.Frame()
	if fx.hub.Market.FocusedEntryID != "plg-01" {
		t.Fatalf("收敛后点击卡片应正常打开详情页，focused=%q", fx.hub.Market.FocusedEntryID)
	}
}

func TestHubTabSlideRapidInterruptAndTurnaround(t *testing.T) {
	const winW, winH = 1160, 760
	fx := newHubSlideFixture(3, true, false)
	tester := newHubSlideTester(fx.hub, fx.host, false, winW, winH)
	hubStepFrame(tester, 400*time.Millisecond)
	col1Rest := hubMustFind(t, tester, "Alpha Plugin 01")
	col3Rest := hubMustFind(t, tester, "Alpha Plugin 03")

	// 1. 三页连点打断：插件(0) -> 技能(1) -> [80ms] -> 连接器(2)
	hubMustClick(t, tester, "技能")
	hubStepFrame(tester, 80*time.Millisecond)
	skillMid1 := hubMustFind(t, tester, "Beta Skill 1")
	hubAssertVisibleShiftedRight(t, "中段技能第 1 列", skillMid1, col1Rest, float32(winW))

	hubMustClick(t, tester, "连接器")
	skillInterrupt1 := hubMustFind(t, tester, "Beta Skill 1")
	if math.Abs(float64(skillInterrupt1.X-skillMid1.X)) > 2 {
		t.Fatalf("连点打断瞬间技能应承接当前中段位置而非闪回原点：mid=%+v interrupt=%+v", skillMid1, skillInterrupt1)
	}
	hubStepFrame(tester, 80*time.Millisecond)
	skillOut3, connIn1 := hubMustFind(t, tester, "Beta Skill 3"), hubMustFind(t, tester, "Gamma Connector 1")
	if skillOut3.W <= 0 || connIn1.W <= 0 || connIn1.X <= col1Rest.X+40 || skillOut3.X+skillOut3.W >= connIn1.X {
		t.Fatalf("三页连点中段退场技能应位于入场连接器左侧且零重叠：skill=%+v conn=%+v", skillOut3, connIn1)
	}

	hubStepFrame(tester, 450*time.Millisecond)
	if _, hasPlg := tester.Find("Alpha Plugin 01"); hasPlg {
		t.Fatal("三页连点收敛后不应残留插件层")
	}
	if _, hasSkl := tester.Find("Beta Skill 1"); hasSkl {
		t.Fatal("三页连点收敛后不应残留技能层")
	}
	connDone := hubMustFind(t, tester, "Gamma Connector 1")
	if math.Abs(float64(connDone.X-col1Rest.X)) > 0.5 {
		t.Fatalf("三页连点收敛后连接器应精准归位：got=%+v rest=%+v", connDone, col1Rest)
	}

	// 2. 快速折返打断（插件 -> 连接器 -> [80ms] -> 插件）
	hubMustClick(t, tester, "插件")
	hubStepFrame(tester, 450*time.Millisecond)

	hubMustClick(t, tester, "连接器")
	hubStepFrame(tester, 80*time.Millisecond)
	connMid1, plgMid3 := hubMustFind(t, tester, "Gamma Connector 1"), hubMustFind(t, tester, "Alpha Plugin 03")
	hubAssertVisibleShiftedRight(t, "折返前连接器入场", connMid1, col1Rest, float32(winW))
	hubAssertVisibleShiftedLeft(t, "折返前插件退场", plgMid3, col3Rest)

	hubMustClick(t, tester, "插件")
	connRev0, plgRev0 := hubMustFind(t, tester, "Gamma Connector 1"), hubMustFind(t, tester, "Alpha Plugin 03")
	if math.Abs(float64(connRev0.X-connMid1.X)) > 2 || math.Abs(float64(plgRev0.X-plgMid3.X)) > 2 {
		t.Fatalf("折返瞬间两层均应承接原位零跳变：conn %+v->%+v, plg %+v->%+v", connMid1, connRev0, plgMid3, plgRev0)
	}

	hubStepFrame(tester, 60*time.Millisecond)
	connRev60, plgRev60 := hubMustFind(t, tester, "Gamma Connector 1"), hubMustFind(t, tester, "Alpha Plugin 03")
	if connRev60.W <= 0 || plgRev60.W <= 0 || !(connRev60.X > connRev0.X+10 && plgRev60.X > plgRev0.X+10) {
		t.Fatalf("折返 60ms 两层均应在视口内向右推回原位：conn %+v->%+v, plg %+v->%+v", connRev0, connRev60, plgRev0, plgRev60)
	}

	hubStepFrame(tester, 450*time.Millisecond)
	if _, stillConn := tester.Find("Gamma Connector 1"); stillConn {
		t.Fatal("折返收敛后连接器退场层应彻底消失")
	}
	hubAssertRectNear(t, "折返收敛插件归位", hubMustFind(t, tester, "Alpha Plugin 01"), col1Rest, 0.5)
}

func TestHubTabSlideSameTabNoOpAndReducedMotionInstantCut(t *testing.T) {
	// 1. 重复点击当前页签全程零位移。
	fx := newHubSlideFixture(3, true, false)
	tester := newHubSlideTester(fx.hub, fx.host, false, 1160, 760)
	hubStepFrame(tester, 400*time.Millisecond)
	cardRest := hubMustFind(t, tester, "Alpha Plugin 01")
	hubMustClick(t, tester, "插件")
	for _, step := range []time.Duration{0, 40 * time.Millisecond, 80 * time.Millisecond, 200 * time.Millisecond} {
		hubStepFrame(tester, step)
		hubAssertRectNear(t, "重复点当前页签静止", hubMustFind(t, tester, "Alpha Plugin 01"), cardRest, 0.5)
	}

	// 2. 减弱动效下切换即刻瞬切，无退场残留层。
	fxRed := newHubSlideFixture(3, true, false)
	redTester := newHubSlideTester(fxRed.hub, fxRed.host, true, 1160, 760)
	redRest := hubMustFind(t, redTester, "Alpha Plugin 01")

	hubMustClick(t, redTester, "技能")
	redTester.Frame()
	if _, still := redTester.Find("Alpha Plugin 01"); still {
		t.Fatal("减弱动效切换后不应残留插件退场层")
	}
	skillNow := hubMustFind(t, redTester, "Beta Skill 1")
	hubStepFrame(redTester, 300*time.Millisecond)
	hubAssertRectNear(t, "减弱动效切换技能零位移静止", hubMustFind(t, redTester, "Beta Skill 1"), skillNow, 0.5)
	hubMustClick(t, redTester, "连接器")
	redTester.Frame()
	connNow := hubMustFind(t, redTester, "Gamma Connector 1")
	if math.Abs(float64(connNow.X-redRest.X)) > 0.5 {
		t.Fatalf("减弱动效切换连接器应即刻对齐同结构插件列原点：got=%+v rest=%+v", connNow, redRest)
	}
}

func TestHubTabSlideTallToShortNoVerticalChopAndPopoverIsolation(t *testing.T) {
	// 1. 插件页 12 张单货架卡片（4 行，第 4 行在 Y≈590px、位于 760px 视口内且远低于空连接器页高度）切往空连接器页：
	// 验证中段滑出时下方第 4 行右侧卡片不被视口高度提前截断，且不产生多余滚动条。
	fx := newHubSlideFixture(12, false, false)
	tester := newHubSlideTester(fx.hub, fx.host, false, 1160, 760)
	hubStepFrame(tester, 400*time.Millisecond)

	row4Col3Rest := hubMustFind(t, tester, "Alpha Plugin 12")
	if row4Col3Rest.H <= 0 || row4Col3Rest.Y < 500 || row4Col3Rest.Y+row4Col3Rest.H >= 760 {
		t.Fatalf("前置条件：第 4 行卡片应位于 Y>=500 且完整处于 760px 视口内，got=%+v", row4Col3Rest)
	}
	hubMustClick(t, tester, "连接器")
	hubStepFrame(tester, 80*time.Millisecond)

	row4Col3Mid := hubMustFind(t, tester, "Alpha Plugin 12")
	hubAssertVisibleShiftedLeft(t, "高切矮中段第 4 行卡片", row4Col3Mid, row4Col3Rest)
	if fx.hub.HubScrollState().MaxY() > 1 {
		t.Fatalf("切到矮页过渡期间不应产生多余滚动条，got MaxY=%.1f", fx.hub.HubScrollState().MaxY())
	}

	hubStepFrame(tester, 450*time.Millisecond)
	if _, still := tester.Find("Alpha Plugin 12"); still {
		t.Fatal("高切矮收敛后插件退场层应彻底移除")
	}

	// 2. 插件页与技能页均含 7 个货架（触发「更多」按钮）切换后点击「更多」：退场层不得抢占 MoreShelvesAnchor。
	fxMore := newHubSlideFixture(7, true, true)
	moreTester := newHubSlideTester(fxMore.hub, fxMore.host, false, 1160, 760)
	hubStepFrame(moreTester, 400*time.Millisecond)

	hubMustClick(t, moreTester, "技能")
	hubStepFrame(moreTester, 450*time.Millisecond)
	hubMustClick(t, moreTester, "更多")
	moreTester.Frame()
	if fxMore.hub.Market.OpenMenu != "more-shelves" {
		t.Fatalf("技能页收敛后点击「更多」应正常展开弹层，got=%q", fxMore.hub.Market.OpenMenu)
	}
	if _, ok := moreTester.Find("安全"); !ok {
		t.Fatalf("「更多」弹层应展示溢出货架「安全」，texts=%v", moreTester.Texts())
	}
}
