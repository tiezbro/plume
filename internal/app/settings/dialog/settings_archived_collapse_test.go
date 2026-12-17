// settings_archived_collapse_test.go 验证设置页「已归档的聊天」分组展开/收起平滑高度过渡、途中拦截输入、反向折返与减弱动效三态。
package dialog_test

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

func archivedChevronRect(rowRect ui.Rect) image.Rectangle {
	// 箭头位于分组标题行左内边距 14px 处、垂直居中，取覆盖 12px 图标的紧凑采样框。
	x0 := int(rowRect.X) + 10
	y0 := int(rowRect.Y + rowRect.H/2 - 9)
	return image.Rect(x0, y0, x0+20, y0+18)
}

func seedArchivedCollapseGroups(h *settingsHarness) {
	now := time.Now().UnixMilli()
	h.app.Projects = []project.Project{
		{ID: "proj-plume", Name: "plume"},
		{ID: "proj-eim", Name: "Eim"},
	}
	h.app.Sessions = []session.Summary{
		{ID: "arch-p1", Title: "归档对话一", ProjectID: "proj-plume", MessageCount: 4, Archived: true, UpdatedAt: now - 1000},
		{ID: "arch-p2", Title: "归档对话二", ProjectID: "proj-plume", MessageCount: 2, Archived: true, UpdatedAt: now - 2000},
		{ID: "arch-e1", Title: "Eim 归档一", ProjectID: "proj-eim", MessageCount: 3, Archived: true, UpdatedAt: now - 3000},
		{ID: "arch-l1", Title: "零散归档一", MessageCount: 1, Archived: true, UpdatedAt: now - 4000},
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.Settings.ArchivedExpandedGroups = map[string]bool{}
}

func TestSettingsArchivedGroupSmoothCollapseExpandAndReverse(t *testing.T) {
	h := newSettingsHarness(t)
	h.tester.SetDark(false)
	seedArchivedCollapseGroups(h)

	var restoreCalls int
	h.app.dialogHost.SetSessionArchived = func(id string, archived bool) {
		if !archived {
			restoreCalls++
		}
	}
	h.settle()

	plumeBefore, ok := h.tester.Find("plume")
	if !ok {
		t.Fatalf("找不到「plume」分组行，画面上是 %q", h.tester.Texts())
	}
	eimBefore, ok := h.tester.Find("Eim")
	if !ok {
		t.Fatalf("找不到「Eim」分组行，画面上是 %q", h.tester.Texts())
	}
	t.Logf("initial: plume=%+v eim=%+v", plumeBefore, eimBefore)

	// MyGo 1.0 的 Tester.Advance(d) 末尾会补跑一帧（+16ms），扣除单帧时长确保采样落点准确。
	advanceBy := func(d time.Duration) {
		const frameStep = 16 * time.Millisecond
		if d > frameStep {
			h.tester.Advance(d - frameStep)
			return
		}
		h.tester.Frame()
	}

	// 1. 点击「plume」展开：下方兄弟分组「Eim」逐帧平滑下移且箭头处于 0°→90° 旋转途中。
	chevRect := archivedChevronRect(plumeBefore)
	chevClosed := regionPix(h.tester.Image(), chevRect)
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("点击「plume」展开失败：%v", err)
	}
	eimAt0, ok := h.tester.Find("Eim")
	if !ok {
		t.Fatal("展开首帧找不到「Eim」")
	}
	advanceBy(45 * time.Millisecond)
	eimAt45, _ := h.tester.Find("Eim")
	chevAt45 := regionPix(h.tester.Image(), chevRect)

	advanceBy(65 * time.Millisecond)
	eimAt110, _ := h.tester.Find("Eim")

	advanceBy(260 * time.Millisecond)
	eimSettled, _ := h.tester.Find("Eim")
	chevOpen := regionPix(h.tester.Image(), chevRect)
	t.Logf("expand Eim Y: before=%.1f t0=%.1f t45=%.1f t110=%.1f settled=%.1f",
		eimBefore.Y, eimAt0.Y, eimAt45.Y, eimAt110.Y, eimSettled.Y)

	deltaOpen := eimSettled.Y - eimBefore.Y
	if deltaOpen < 80 {
		t.Fatalf("「plume」两条会话完全展开后下方兄弟分组应下移至少 80px，实际=%.1f", deltaOpen)
	}
	if eimAt0.Y-eimBefore.Y > deltaOpen*0.35 {
		t.Fatalf("展开首帧兄弟分组不应瞬间跳到终态：before=%.1f t0=%.1f settled=%.1f", eimBefore.Y, eimAt0.Y, eimSettled.Y)
	}
	if !(eimAt45.Y > eimBefore.Y+2 && eimAt45.Y < eimSettled.Y-4) {
		t.Fatalf("展开 45ms 时兄弟分组应位于平滑过渡中段：before=%.1f t45=%.1f settled=%.1f", eimBefore.Y, eimAt45.Y, eimSettled.Y)
	}
	if !(eimAt110.Y > eimAt45.Y+1 && eimAt110.Y < eimSettled.Y-1) {
		t.Fatalf("展开 110ms 时兄弟分组应继续平滑推进：t45=%.1f t110=%.1f settled=%.1f", eimAt45.Y, eimAt110.Y, eimSettled.Y)
	}
	if bytes.Equal(chevAt45, chevClosed) || bytes.Equal(chevAt45, chevOpen) {
		t.Fatal("展开 45ms 时折叠箭头应处于 0°→90° 旋转途中，而非瞬间硬切")
	}
	if !h.tester.HasText("归档对话一") || !h.tester.HasText("归档对话二") {
		t.Fatalf("「plume」展开落定后应显示两条归档对话，画面上是 %q", h.tester.Texts())
	}

	// 2. 再次点击「plume」收起：55ms 时内容区仍在收起中且阻断内部点击，落定后彻底卸载且兄弟回位。
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("点击收起「plume」失败：%v", err)
	}
	eimClose0, _ := h.tester.Find("Eim")
	advanceBy(55 * time.Millisecond)
	eimClose55, _ := h.tester.Find("Eim")
	if math.Abs(float64(eimClose0.Y-eimBefore.Y)) < 10 {
		t.Fatalf("收起首帧兄弟分组不应瞬间塌回原位：t0=%.1f closed=%.1f open=%.1f", eimClose0.Y, eimBefore.Y, eimSettled.Y)
	}
	if !(eimClose55.Y < eimSettled.Y-4 && eimClose55.Y > eimBefore.Y+4) {
		t.Fatalf("收起 55ms 时兄弟分组应位于平滑回缩中段：t55=%.1f closed=%.1f open=%.1f", eimClose55.Y, eimBefore.Y, eimSettled.Y)
	}
	if !h.tester.HasText("归档对话一") {
		t.Fatal("收起 55ms 时「plume」会话内容不应瞬间卸载")
	}
	_ = h.tester.Click("取消归档")
	h.tester.Frame()
	if restoreCalls != 0 {
		t.Fatalf("收起动画途中内部「取消归档」不应响应点击，实际触发=%d", restoreCalls)
	}
	advanceBy(320 * time.Millisecond)
	eimClosed, _ := h.tester.Find("Eim")
	if math.Abs(float64(eimClosed.Y-eimBefore.Y)) > 1 {
		t.Fatalf("收起落定后「Eim」应回到初始纵坐标：got=%.1f want=%.1f", eimClosed.Y, eimBefore.Y)
	}
	if h.tester.HasText("归档对话一") {
		t.Fatal("收起落定后「plume」会话内容应彻底卸载")
	}

	// 3. 展开中途反向点击：从当前中间高度平滑折返，无先跳满再回弹。
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("再次展开「plume」失败：%v", err)
	}
	advanceBy(50 * time.Millisecond)
	eimMidOpen, _ := h.tester.Find("Eim")
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("展开中途反点「plume」失败：%v", err)
	}
	eimRev0, _ := h.tester.Find("Eim")
	advanceBy(40 * time.Millisecond)
	eimRev40, _ := h.tester.Find("Eim")
	midDelta := eimMidOpen.Y - eimBefore.Y
	if eimRev0.Y > eimMidOpen.Y+1.5 || eimMidOpen.Y-eimRev0.Y > midDelta*0.35 || eimRev0.Y <= eimBefore.Y+10 {
		t.Fatalf("中途反向收起首帧应衔接当前高度并平滑回落：closed=%.1f mid=%.1f rev0=%.1f", eimBefore.Y, eimMidOpen.Y, eimRev0.Y)
	}
	if !(eimRev40.Y < eimRev0.Y-2 && eimRev40.Y > eimBefore.Y+1) {
		t.Fatalf("中途反向收起 40ms 应继续平滑回落：rev0=%.1f rev40=%.1f closed=%.1f", eimRev0.Y, eimRev40.Y, eimBefore.Y)
	}
	advanceBy(320 * time.Millisecond)
	eimRevFinal, _ := h.tester.Find("Eim")
	if math.Abs(float64(eimRevFinal.Y-eimBefore.Y)) > 0.5 {
		t.Fatalf("中途反向收起落定后应回到原位：got=%.1f want=%.1f", eimRevFinal.Y, eimBefore.Y)
	}

	// 4. 多组同时展开与「全部收起」：展开 Eim 后再展开 plume，两组同时可见。
	if err := h.tester.Click("Eim"); err != nil {
		t.Fatalf("展开「Eim」失败：%v", err)
	}
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("同时展开「plume」失败：%v", err)
	}
	advanceBy(320 * time.Millisecond)
	if !h.tester.HasText("归档对话一") || !h.tester.HasText("Eim 归档一") {
		t.Fatalf("多组同时展开应保留所有已展开组内容，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("全部展开"); err != nil {
		t.Fatalf("点击「全部展开」失败：%v", err)
	}
	advanceBy(320 * time.Millisecond)
	if !h.tester.HasText("零散归档一") {
		t.Fatalf("点击「全部展开」后应展开全部组，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("全部收起"); err != nil {
		t.Fatalf("点击「全部收起」失败：%v", err)
	}
	advanceBy(320 * time.Millisecond)
	if h.tester.HasText("归档对话一") || h.tester.HasText("Eim 归档一") || h.tester.HasText("零散归档一") {
		t.Fatalf("点击「全部收起」落定后所有组会话应卸载，画面上是 %q", h.tester.Texts())
	}

	assertCleanDialogTestSignals(t, h.tester)
}

func TestSettingsArchivedGroupReduceMotionThreeStates(t *testing.T) {
	// 1. 应用内 ReduceMotion="on"：展开与收起单帧立刻到位。
	h := newSettingsHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: false})
	h.app.Prefs.ReduceMotion = "on"
	seedArchivedCollapseGroups(h)
	h.settle()

	eimBefore, ok := h.tester.Find("Eim")
	if !ok {
		t.Fatal("找不到「Eim」")
	}
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("点击展开「plume」失败：%v", err)
	}
	eimImmediate, _ := h.tester.Find("Eim")
	if eimImmediate.Y-eimBefore.Y < 80 {
		t.Fatalf("ReduceMotion=on 时展开应单帧到位：before=%.1f immediate=%.1f", eimBefore.Y, eimImmediate.Y)
	}
	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("点击收起「plume」失败：%v", err)
	}
	eimClosed, _ := h.tester.Find("Eim")
	if math.Abs(float64(eimClosed.Y-eimBefore.Y)) > 1 {
		t.Fatalf("ReduceMotion=on 时收起应单帧回到原位：before=%.1f closed=%.1f", eimBefore.Y, eimClosed.Y)
	}

	// 2. 应用内 ReduceMotion="off" 且系统开启 ReduceMotion：应覆盖系统偏好并完整播放平滑展开。
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Prefs.ReduceMotion = "off"
	h.app.SyncSettingsSignals()
	h.settle()

	if err := h.tester.Click("plume"); err != nil {
		t.Fatalf("ReduceMotion=off 点击展开「plume」失败：%v", err)
	}
	h.tester.Advance(45 * time.Millisecond)
	h.tester.Frame()
	eimOff45, _ := h.tester.Find("Eim")
	h.tester.Advance(320 * time.Millisecond)
	h.tester.Frame()
	eimOffSettled, _ := h.tester.Find("Eim")
	if !(eimOff45.Y > eimBefore.Y+2 && eimOff45.Y < eimOffSettled.Y-4) {
		t.Fatalf("ReduceMotion=off 应覆盖系统减少动态并播放平滑展开：before=%.1f t45=%.1f settled=%.1f",
			eimBefore.Y, eimOff45.Y, eimOffSettled.Y)
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestSettingsArchivedLargeGroupScrollSearchAndRemoveFirstGroup(t *testing.T) {
	h := newSettingsHarness(t)
	now := time.Now().UnixMilli()
	h.app.Projects = []project.Project{
		{ID: "proj-top", Name: "顶部项目"},
	}
	h.app.Sessions = append(h.app.Sessions, session.Summary{
		ID:           "arch-top-1",
		Title:        "顶部单条归档",
		ProjectID:    "proj-top",
		MessageCount: 2,
		Archived:     true,
		UpdatedAt:    now,
	})
	for i := 0; i < 80; i++ {
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID:           "arch-bulk-" + string(rune('a'+i/26)) + string(rune('a'+i%26)),
			Title:        "大列表归档 " + time.Duration(i).String(),
			MessageCount: i + 1,
			Archived:     true,
			UpdatedAt:    now - int64(i+1)*1000,
		})
	}
	h.app.Sessions[len(h.app.Sessions)-1].Title = "归档会话 79"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.Settings.ArchivedExpandedGroups = map[string]bool{}
	h.settle()

	if !h.tester.HasText("顶部项目") || !h.tester.HasText("未归属项目") {
		t.Fatalf("应展示两个折叠分组，画面上是 %q", h.tester.Texts())
	}

	// 展开大分组并验证可滚动。
	if err := h.tester.Click("未归属项目"); err != nil {
		t.Fatalf("点击展开「未归属项目」失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("大列表归档 0s") {
		t.Fatalf("展开后应渲染首屏条目，画面上是 %q", h.tester.Texts())
	}
	listRect, ok := h.tester.Find("大列表归档 0s")
	if !ok {
		t.Fatal("找不到首条归档会话用于滚动测试")
	}
	h.tester.Scroll(ui.Point{X: listRect.X + 40, Y: listRect.Y + 20}, 0, 320)
	h.settle()
	if h.app.Settings.ArchivedScroll == nil || h.app.Settings.ArchivedScroll.Y() <= 0 {
		t.Fatalf("展开 80 条归档会话后应可向下滚动，当前 scrollY=%.1f", func() float32 {
			if h.app.Settings.ArchivedScroll == nil {
				return -1
			}
			return h.app.Settings.ArchivedScroll.Y()
		}())
	}

	// 搜索过滤应命中最后一条并强制展开。
	h.app.Settings.ArchivedQuery = "归档会话 79"
	h.settle()
	if !h.tester.HasText("归档会话 79") {
		t.Fatalf("归档搜索过滤应命中「归档会话 79」，画面上是 %q", h.tester.Texts())
	}
	h.app.Settings.ArchivedQuery = ""
	h.settle()

	// 移除首组全部会话后，「未归属项目」自然晋升为首组且无渲染异常。
	h.app.Sessions = h.app.Sessions[1:]
	h.settle()
	if h.tester.HasText("顶部项目") || !h.tester.HasText("未归属项目") {
		t.Fatalf("首组清空后应仅保留「未归属项目」，画面上是 %q", h.tester.Texts())
	}
	assertCleanDialogTestSignals(t, h.tester)
}

func TestSettingsArchivedStickyHeaderScrollPushAndCollapse(t *testing.T) {
	h := newSettingsHarness(t)
	now := time.Now().UnixMilli()
	h.app.Projects = []project.Project{
		{ID: "proj-plume", Name: "plume"},
		{ID: "proj-eim", Name: "Eim"},
	}
	for i := 0; i < 14; i++ {
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID:           fmt.Sprintf("sticky-p-%02d", i),
			Title:        fmt.Sprintf("plume 归档 %02d", i),
			ProjectID:    "proj-plume",
			MessageCount: i + 1,
			Archived:     true,
			UpdatedAt:    now - int64(i)*1000,
		})
	}
	for i := 0; i < 14; i++ {
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID:           fmt.Sprintf("sticky-e-%02d", i),
			Title:        fmt.Sprintf("Eim 归档 %02d", i),
			ProjectID:    "proj-eim",
			MessageCount: i + 1,
			Archived:     true,
			UpdatedAt:    now - int64(20+i)*1000,
		})
	}
	h.app.Sessions = append(h.app.Sessions, session.Summary{
		ID:           "sticky-l-01",
		Title:        "零散末尾会话",
		MessageCount: 1,
		Archived:     true,
		UpdatedAt:    now - 100000,
	})
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.Settings.ArchivedExpandedGroups = map[string]bool{
		"proj-plume": true,
		"proj-eim":   true,
	}
	h.settle()

	plumeInitial, ok := h.tester.Find("plume")
	if !ok {
		t.Fatalf("找不到「plume」初始分组头，画面上是 %q", h.tester.Texts())
	}
	cardTopY := plumeInitial.Y

	// 1. 滚入「plume」中段：「plume」分组头应贴紧卡片顶边，不随列表滚出视口。
	h.app.Settings.ArchivedScroll.ScrollTo(0, 360)
	h.settle()
	plumeSticky, ok := h.tester.Find("plume")
	if !ok {
		t.Fatalf("滚入 plume 中段后应存在贴顶的「plume」分组头，画面上是 %q", h.tester.Texts())
	}
	assertNear(t, "plume 贴顶纵坐标", plumeSticky.Y, cardTopY)
	if !h.tester.HasText("plume 归档 07") {
		t.Fatalf("滚动到 360px 后应展示 plume 中段会话，画面上是 %q", h.tester.Texts())
	}

	// 2. 光标停在 38px 贴顶条上滚滚轮：应透传滚动而非死区。
	beforeWheelY := h.app.Settings.ArchivedScroll.Y()
	h.tester.Scroll(ui.Point{X: plumeSticky.X + 40, Y: plumeSticky.Y + plumeSticky.H/2}, 0, 120)
	h.settle()
	if h.app.Settings.ArchivedScroll.Y() <= beforeWheelY+10 {
		t.Fatalf("悬停贴顶条滚动应继续下滚：before=%.1f after=%.1f", beforeWheelY, h.app.Settings.ArchivedScroll.Y())
	}

	// 3. 继续滚入「Eim」中段：贴顶分组头应平滑切换为「Eim」。
	h.app.Settings.ArchivedScroll.ScrollTo(0, 1120)
	h.settle()
	eimSticky, ok := h.tester.Find("Eim")
	if !ok {
		t.Fatalf("滚入 Eim 中段后应由「Eim」接管贴顶，画面上是 %q", h.tester.Texts())
	}
	assertNear(t, "Eim 贴顶纵坐标", eimSticky.Y, cardTopY)

	// 4. 直接点击贴顶的「Eim」收起：平滑收起且视口锚回「Eim」分组头原位，收起落定后可原位再次展开。
	if err := h.tester.Click("Eim"); err != nil {
		t.Fatalf("点击贴顶「Eim」收起失败：%v", err)
	}
	h.tester.Advance(40 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("Eim 归档 00") {
		t.Fatalf("点击贴顶「Eim」收起 40ms 时内容区应仍在平滑收起中，画面上是 %q", h.tester.Texts())
	}
	h.tester.Advance(320 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("Eim 归档 00") {
		t.Fatalf("收起落定后「Eim」会话内容应卸载，画面上是 %q", h.tester.Texts())
	}
	eimAfterCollapse, ok := h.tester.Find("Eim")
	if !ok {
		t.Fatalf("点击贴顶收起后「Eim」分组头应留在视口内以便原位再展开，画面上是 %q", h.tester.Texts())
	}
	if eimAfterCollapse.Y < cardTopY-2 {
		t.Fatalf("收起后「Eim」分组头不应滚出视口上方：got=%.1f cardTop=%.1f", eimAfterCollapse.Y, cardTopY)
	}
	if err := h.tester.Click("Eim"); err != nil {
		t.Fatalf("原位再次点击「Eim」展开失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("Eim 归档 00") {
		t.Fatalf("原位再次展开后应显示「Eim 归档 00」，画面上是 %q", h.tester.Texts())
	}

	assertCleanDialogTestSignals(t, h.tester)
}
