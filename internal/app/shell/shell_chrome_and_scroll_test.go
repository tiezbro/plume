// shell_chrome_and_scroll_test.go 验证侧栏拖拽调宽、主壳层顶栏结构布局以及回到底部悬浮按钮定位与平滑滚回。
package shell

import (
	"os"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func TestSidebarResize(t *testing.T) {
	h := newHarness(t)
	h.settle()

	waitSavedWidth := func(want float32) {
		t.Helper()
		if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
			saved, err := state.LoadPreferences(h.app.DataDir)
			return err == nil && saved.SidebarWidth == want
		}) {
			raw, _ := os.ReadFile(state.PreferencesPath(h.app.DataDir))
			t.Fatalf("落盘侧栏宽度应为 %v，文件是 %s", want, raw)
		}
	}

	// 悬停在分界处显示左右调宽光标，移开恢复默认。
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth, Y: 300})
	if got := h.tester.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("悬停侧栏边界应显示调宽光标，实际是 %v", got)
	}
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth + 40, Y: 100})
	if got := h.tester.Cursor(); got != s.CursorDefault {
		t.Fatalf("移开后应恢复默认光标，实际是 %v", got)
	}

	// 拖宽 100px，侧栏开关保持固定在顶行左端，松手后落盘。
	toggleBefore, ok := h.tester.Find("收起侧边栏 (" + kit.ShortcutLabel("B") + ")")
	if !ok {
		t.Fatal("找不到侧栏开关")
	}
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth, Y: 300})
	h.tester.Press(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth, Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth + 100, Y: 300})
	if h.app.Prefs.SidebarWidth != kit.SidebarDefaultWidth+100 {
		t.Fatalf("拖宽后宽度应为 %v，实际 %v", kit.SidebarDefaultWidth+100, h.app.Prefs.SidebarWidth)
	}
	toggleAfter, ok := h.tester.Find("收起侧边栏 (" + kit.ShortcutLabel("B") + ")")
	if !ok || toggleAfter.X != toggleBefore.X {
		t.Fatalf("侧栏开关应固定在顶行左端不随宽度移动：之前 %v，之后 %v", toggleBefore, toggleAfter)
	}
	h.tester.Release(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth + 100, Y: 300})
	waitSavedWidth(kit.SidebarDefaultWidth + 100)

	// 拖过上限后回拉：指针回到边界内之前保持上限，过线后重新跟手。
	startX := kit.RailWidth + h.app.Prefs.SidebarWidth
	h.tester.Press(ui.Point{X: startX, Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarMaxWidth + 40, Y: 300})
	if h.app.Prefs.SidebarWidth != kit.SidebarMaxWidth {
		t.Fatalf("拖过上限应夹在 %v，实际 %v", kit.SidebarMaxWidth, h.app.Prefs.SidebarWidth)
	}
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + kit.SidebarMaxWidth + 20, Y: 300})
	if h.app.Prefs.SidebarWidth != kit.SidebarMaxWidth {
		t.Fatalf("指针还在上限外侧时不应提前回缩，实际 %v", h.app.Prefs.SidebarWidth)
	}
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 400, Y: 300})
	if h.app.Prefs.SidebarWidth != 400 {
		t.Fatalf("指针回到边界内后应跟到 400，实际 %v", h.app.Prefs.SidebarWidth)
	}
	h.tester.Release(ui.Point{X: kit.RailWidth + 400, Y: 300})
	waitSavedWidth(400)

	// 窗口缩窄只临时收窄实际显示宽度，不改写偏好；窗口拉宽后恢复。
	h.tester.Resize(760, 760)
	h.tester.Frame()
	if h.app.Prefs.SidebarWidth != 400 {
		t.Fatalf("窗口缩窄不应改写偏好宽度，实际 %v", h.app.Prefs.SidebarWidth)
	}
	if shown, _ := sidebarrail.SidebarWidthFor(&h.app.App, 760); shown != 336 {
		t.Fatalf("760px 窗口下扣除内容最小宽与边距后侧栏显示宽度应夹到 336，实际 %v", shown)
	}
	h.tester.MoveTo(ui.Point{X: 336, Y: 300})
	if got := h.tester.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("窄窗下侧栏分界应在 336，实际光标 %v", got)
	}
	h.tester.Resize(1240, 760)
	h.tester.Frame()
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 400, Y: 300})
	if got := h.tester.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("窗口拉宽后侧栏分界应回到 %v，实际光标 %v", kit.RailWidth+400, got)
	}

	// 拖过下限夹在 sidebarMinWidth。
	h.tester.Press(ui.Point{X: kit.RailWidth + 400, Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 180, Y: 300})
	if h.app.Prefs.SidebarWidth != kit.SidebarMinWidth {
		t.Fatalf("拖过下限应夹在 %v，实际 %v", kit.SidebarMinWidth, h.app.Prefs.SidebarWidth)
	}
	h.tester.Release(ui.Point{X: kit.RailWidth + 180, Y: 300})
	waitSavedWidth(kit.SidebarMinWidth)

	// 双击边界恢复默认宽度。
	h.tester.ClickCount(ui.Point{X: kit.RailWidth + kit.SidebarMinWidth, Y: 300}, 2)
	if h.app.Prefs.SidebarWidth != kit.SidebarDefaultWidth {
		t.Fatalf("双击边界应恢复默认宽度 %v，实际 %v", kit.SidebarDefaultWidth, h.app.Prefs.SidebarWidth)
	}
	waitSavedWidth(kit.SidebarDefaultWidth)

	// 先拖到 310，再收起侧栏：收起后边界不再响应，重新展开后保持 310。
	h.tester.Press(ui.Point{X: kit.RailWidth + kit.SidebarDefaultWidth, Y: 300}, 0)
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 310, Y: 300})
	h.tester.Release(ui.Point{X: kit.RailWidth + 310, Y: 300})
	waitSavedWidth(310)

	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 310, Y: 300})
	if got := h.tester.Cursor(); got == s.CursorResizeColumn {
		t.Fatal("侧栏收起后不应再命中调宽热区")
	}
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	if h.app.Prefs.SidebarWidth != 310 {
		t.Fatalf("重新展开后宽度应保持 310，实际 %v", h.app.Prefs.SidebarWidth)
	}
	h.tester.MoveTo(ui.Point{X: kit.RailWidth + 310, Y: 300})
	if got := h.tester.Cursor(); got != s.CursorResizeColumn {
		t.Fatalf("重新展开后侧栏分界应在 %v，实际光标 %v", kit.RailWidth+310, got)
	}
}

func TestShellStructureAndTopBar(t *testing.T) {
	h := newHarness(t)
	h.tester.SetTitleBar(ui.TitleBar{Height: 40, Left: 72})
	h.app.Sessions = []session.Summary{{ID: "s1", Title: "外壳测试会话", UpdatedAt: time.Now().UnixMilli()}}
	h.app.Views["s1"] = &state.SessionView{Id: "s1"}
	h.app.CurrentID = "s1"
	h.notifyAll()
	h.settle()

	// 无左侧 48px 活动栏：不再渲染旧活动栏「对话」按钮，设置入口固定置底在侧栏左下角。
	if _, ok := h.tester.Find("对话"); ok {
		t.Fatal("已移除左侧活动栏，不应再渲染旧活动栏「对话」按钮")
	}
	sidebarSettings, ok := h.tester.Find("设置")
	if !ok {
		t.Fatal("找不到侧栏左下角设置按钮")
	}
	if sidebarSettings.X < 0 || sidebarSettings.X+sidebarSettings.W > kit.SidebarDefaultWidth {
		t.Fatalf("设置按钮应位于左侧栏内：settings=%v", sidebarSettings)
	}
	if sidebarSettings.Y < 680 {
		t.Fatalf("设置按钮应固定贴底于侧栏左下角：settings=%v", sidebarSettings)
	}

	// 顶行按钮：[侧栏开关] [后退] [前进] [搜索] 固定排在红绿灯右侧，位置不随侧栏开合变化。
	toggle, ok := h.tester.Find("收起侧边栏 (" + kit.ShortcutLabel("B") + ")")
	if !ok {
		t.Fatal("找不到侧栏开关")
	}
	back, ok := h.tester.Find("后退")
	if !ok {
		t.Fatal("找不到后退按钮")
	}
	forward, ok := h.tester.Find("前进")
	if !ok {
		t.Fatal("找不到前进按钮")
	}
	search, ok := h.tester.Find("搜索")
	if !ok {
		t.Fatal("找不到顶栏搜索按钮")
	}
	if toggle.X != 82 || back.X != toggle.X+28+2 || forward.X != back.X+28+2 || search.X != forward.X+28+2 {
		t.Fatalf("顶栏按钮应按 [侧栏] [后退] [前进] [搜索] 紧挨红绿灯右侧固定排列（x=82 起，间距 2）：toggle=%v back=%v forward=%v search=%v", toggle, back, forward, search)
	}
	if back.Y != toggle.Y || forward.Y != toggle.Y || search.Y != toggle.Y {
		t.Fatalf("顶栏四个导航按钮应垂直对齐：toggle=%v back=%v forward=%v search=%v", toggle, back, forward, search)
	}

	// 对话标题位于卡片外圈的 40px 顶行中：展开时左缘紧跟侧栏右侧 10px 留白（无多余文件夹图标），右侧紧跟 28×28 的「⋯」按钮。
	var titleOpen ui.Rect
	foundTitleOpen := false
	for _, info := range h.tester.AccessAll() {
		if info.Name == "外壳测试会话" && info.Bounds.Y < kit.MainToolbarHeight {
			titleOpen = info.Bounds
			foundTitleOpen = true
			break
		}
	}
	if !foundTitleOpen {
		t.Fatal("找不到顶行对话标题")
	}
	if titleOpen.Y >= kit.MainToolbarHeight || titleOpen.X != kit.SidebarDefaultWidth+10 {
		t.Fatalf("展开时对话标题应位于顶行且紧跟侧栏右侧 10px 留白：title=%v", titleOpen)
	}
	titleActionOpen, ok := h.tester.Find("会话操作")
	if !ok || titleActionOpen.Y >= kit.MainToolbarHeight || titleActionOpen.W != 28 || titleActionOpen.H != 28 || titleActionOpen.X != titleOpen.X+titleOpen.W+6 {
		t.Fatalf("展开时会话操作按钮应为 28×28 并位于标题右侧 6px：title=%v action=%v", titleOpen, titleActionOpen)
	}

	// 侧栏展开时，侧栏内「新对话」落在顶行下方的外置左侧栏内。
	newChat, ok := h.tester.Find("新对话")
	if !ok {
		t.Fatal("找不到侧栏内的新对话按钮")
	}
	if newChat.X < 0 || newChat.X+newChat.W > kit.SidebarDefaultWidth || newChat.Y < kit.MainToolbarHeight {
		t.Fatalf("新对话按钮应在顶行下方的外置侧栏内：newChat=%v", newChat)
	}

	// 点击侧栏左下角的设置按钮打开设置弹窗。
	if err := h.tester.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("点击侧栏左下角设置按钮应打开设置弹窗")
	}
	h.app.Settings.SettingsOpen = false
	h.notifyAll()
	h.settle()

	// 收起侧栏：顶栏四个按钮位置全部不变，顶行标题左移并避开搜索按钮右侧 10px；左侧栏完全收起。
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	backCollapsed, ok := h.tester.Find("后退")
	if !ok || backCollapsed.X != back.X {
		t.Fatalf("收起后后退按钮位置不应变化：before=%v after=%v", back, backCollapsed)
	}
	toggleCollapsed, ok := h.tester.Find("展开侧边栏 (" + kit.ShortcutLabel("B") + ")")
	if !ok || toggleCollapsed.X != toggle.X {
		t.Fatalf("收起后侧栏开关位置不应变化：before=%v after=%v", toggle, toggleCollapsed)
	}
	searchCollapsed, ok := h.tester.Find("搜索")
	if !ok || searchCollapsed.X != search.X {
		t.Fatalf("收起后顶栏搜索按钮位置不应变化：before=%v after=%v", search, searchCollapsed)
	}
	titleCollapsed, ok := h.tester.Find("外壳测试会话")
	if !ok || titleCollapsed.Y >= kit.MainToolbarHeight || titleCollapsed.X != searchCollapsed.X+searchCollapsed.W+10 {
		t.Fatalf("收起后标题应留在顶行且在搜索按钮右侧 10px 留白之后：search=%v title=%v", searchCollapsed, titleCollapsed)
	}
	if _, ok := h.tester.Find("设置"); ok {
		t.Fatal("收起侧栏后左下角侧栏设置按钮应随侧栏一同收起")
	}

	// 收起侧栏状态下，点击顶栏「搜索」图标应打开 Cmd+K 命令面板。
	if err := h.tester.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.app.MainWindow().CmdK.Open {
		t.Fatal("点击顶栏搜索图标应打开命令面板")
	}
	h.app.MainWindow().CmdK.Open = false
	h.notifyAll()
	h.settle()

	// 重新展开侧栏，确认顶行保持无多余竖向分隔线的极简外观，右侧独立白卡左边框清晰可辨。
	h.tester.Key(ui.Cmd, ui.KeyB)
	h.settle()
	openImg := h.tester.Image()
	outerBg := openImg.RGBAAt(int(kit.SidebarDefaultWidth)-20, 20)
	if got := openImg.RGBAAt(int(kit.SidebarDefaultWidth), 20); got != outerBg {
		t.Fatalf("极简两栏顶行不应绘制多余竖向分隔线：got=%v outerBg=%v", got, outerBg)
	}
	sidebarPx := openImg.RGBAAt(int(kit.SidebarDefaultWidth)-20, 300)
	chatPx := openImg.RGBAAt(int(kit.SidebarDefaultWidth)+20, 300)
	if sidebarPx == chatPx {
		t.Fatalf("外置侧栏与右侧悬浮主卡片应有清晰层次区分：sidebar=%v chat=%v", sidebarPx, chatPx)
	}
}

func TestBackToLatestButtonPositionAndGlide(t *testing.T) {
	h := newHarness(t)
	h.tester.SetDark(true)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	// 准备一段足够长、可滚多屏的对话，使列表初始停在底部。
	view := &state.SessionView{Id: "long-chat"}
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	for i := range 24 {
		mine := i%2 == 0
		text := "这是一条用于填充消息流高度的历史消息，用来保证对话高度远超一屏。\n第二行内容继续撑开高度，让向上滚动超过阈值后可以验证回到底部按钮的位置与滑行。"
		if i == 0 {
			text = "最早一条消息"
		}
		if i == 23 {
			text = "最新一条消息"
		}
		view.Messages = append(view.Messages, &state.ChatMessage{
			Id:        i + 1,
			Mine:      mine,
			Text:      text,
			Done:      true,
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		})
	}
	h.app.Views[view.Id] = view
	h.app.CurrentID = view.Id
	h.notifyAll()
	h.settle()

	if view.ListEl == nil || !view.ListEl.AtEnd() {
		t.Fatal("初始应停在消息流底部")
	}
	if _, ok := h.tester.Find("回到底部"); ok {
		t.Fatal("在底部时不应显示回到底部按钮")
	}

	// 在对话区中央向上轻滚一格（<= 160px）：离开底部但未达显现门槛，按钮不应出现。
	paneLeft := kit.RailWidth + kit.SidebarDefaultWidth
	paneRight := float32(1240) - kit.CardInset - 1
	paneCenterX := (paneLeft + paneRight) / 2
	h.tester.MoveTo(ui.Point{X: paneCenterX, Y: 320})
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -80)
	h.tester.Frame()
	if view.ListEl != nil && view.ListEl.AtEnd() {
		t.Fatal("向上滚动 80px 后应离开底部")
	}
	if _, ok := h.tester.Find("回到底部"); ok {
		t.Fatal("距底部未超过 160px 时不应显示回到底部按钮")
	}

	// 再向上滚出一大截（远超 160px）：按钮出现，且水平居中在对话区底部（而非靠右）。
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -900)
	h.tester.Advance(300 * time.Millisecond)
	back, ok := h.tester.Find("回到底部")
	if !ok {
		t.Fatal("距底部超过 160px 后应显示回到底部按钮")
	}
	if back.W != 32 || back.H != 32 {
		t.Fatalf("回到底部按钮尺寸应为 32×32，实际 %v", back)
	}
	btnCenterX := back.X + back.W/2
	if diff := btnCenterX - paneCenterX; diff < -2 || diff > 2 {
		t.Fatalf("回到底部按钮应水平居中在对话区（期望中心 %.1f，实际 %.1f，rect=%v）", paneCenterX, btnCenterX, back)
	}
	// 居中容器设了 PassThrough，按钮左右空白处滚轮仍能正常滚到消息流。
	beforePassY := kit.ScrollY(view.ScrollState)
	h.tester.Scroll(ui.Point{X: back.X - 60, Y: back.Y + back.H/2}, 0, -40)
	h.tester.Frame()
	if kit.ScrollY(view.ScrollState) >= beforePassY {
		t.Fatalf("按钮旁空白区域应穿透滚轮事件：before=%.1f after=%.1f", beforePassY, kit.ScrollY(view.ScrollState))
	}

	// 点击回到底部：按钮立即开始原地退场，列表在 420ms 内按三次缓出单调平滑滑行而不是单帧瞬跳。
	btnSampleX, btnSampleY := int(back.X+back.W/2), int(back.Y)+2
	beforeExitR := h.tester.Image().RGBAAt(btnSampleX, btnSampleY).R
	startY := kit.ScrollY(view.ScrollState)
	targetY := kit.ScrollMaxY(view.ScrollState)
	if err := h.tester.Click("回到底部"); err != nil {
		t.Fatal(err)
	}
	if view.ListEl != nil && view.ListEl.AtEnd() {
		t.Fatal("点击回到底部后应平滑滑行，不应在点击当帧瞬跳到底部")
	}
	if _, ok := h.tester.Find("回到底部"); ok {
		t.Fatal("点击回到底部后按钮应立即进入退场，不应继续留在交互层")
	}

	// 逐段推进检查单调性与三次缓出节奏（前快后慢，无回跳），并在第 1 步（30ms）验证按钮副本留在原位淡出而非塌陷下移。
	prevY := startY
	var halfY float32
	for step := 1; step <= 14; step++ {
		if step == 1 {
			h.tester.Frame()
		} else {
			h.tester.Advance(14 * time.Millisecond)
		}
		if step == 1 {
			img := h.tester.Image()
			fading := 0
			minR := uint8(255)
			for _, off := range [][2]int{{0, 0}, {-3, 0}, {3, 0}, {-6, 2}, {6, 2}, {-10, 8}, {10, 8}, {0, 27}} {
				r := img.RGBAAt(btnSampleX+off[0], btnSampleY+off[1]).R
				if r < minR {
					minR = r
				}
				if r > 26 && r < beforeExitR {
					fading++
				}
			}
			if fading < 2 {
				t.Fatalf("点击后 30ms 按钮应在原像素位置淡出（期望多点亮度介于底色 25 与原值 %d 之间，命中 %d/8，minR=%d）", beforeExitR, fading, minR)
			}
		}
		curY := kit.ScrollY(view.ScrollState)
		if curY < prevY-0.5 {
			t.Fatalf("第 %d 步（%dms）滑行出现回跳：prev=%.1f cur=%.1f", step, step*30, prevY, curY)
		}
		prevY = curY
		if step == 7 { // 210ms = 420ms 一半
			halfY = curY
			if view.ListEl != nil && view.ListEl.AtEnd() {
				t.Fatalf("滑行到一半（210ms）不应已经落底：y=%.1f max=%.1f", curY, kit.ScrollMaxY(view.ScrollState))
			}
		}
	}
	// 三次缓出在 50% 时间处走了 1 - 0.5^3 = 87.5%，应明显超过线性中点 50% 且未越界。
	progressAtHalf := (halfY - startY) / (targetY - startY)
	if progressAtHalf < 0.70 || progressAtHalf > 0.96 {
		t.Fatalf("210ms 处应符合三次缓出节奏（约 0.875），实际进度 %.3f（start=%.1f half=%.1f target=%.1f）", progressAtHalf, startY, halfY, targetY)
	}
	h.tester.Advance(80 * time.Millisecond)
	if view.ListEl == nil || !view.ListEl.AtEnd() || view.Returning || view.ScrollState.Scrolling() {
		t.Fatalf("滑行结束后应准确落底并恢复跟随：atEnd=%v returning=%v scrolling=%v y=%.1f max=%.1f",
			view.ListEl != nil && view.ListEl.AtEnd(), view.Returning, view.ScrollState.Scrolling(), kit.ScrollY(view.ScrollState), kit.ScrollMaxY(view.ScrollState))
	}

	// 滑行途中流式输出拉长最后一条回复，仍应平滑追到新的真实底部。
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -900)
	h.tester.Advance(300 * time.Millisecond)
	if err := h.tester.Click("回到底部"); err != nil {
		t.Fatal(err)
	}
	h.tester.Advance(150 * time.Millisecond)
	lastMsg := view.Messages[len(view.Messages)-1]
	lastMsg.Done = false
	for range 12 {
		lastMsg.Text += "\n流式新增的一行回复内容，用来在回底滑行途中撑高消息流底部。"
	}
	h.app.Signals.Notify(kit.DomainChat)
	h.tester.Frame()
	h.tester.Advance(400 * time.Millisecond)
	if view.ListEl == nil || !view.ListEl.AtEnd() || view.Returning {
		t.Fatalf("滑行途中内容继续长高，结束后仍应落到新的真实底部：atEnd=%v returning=%v y=%.1f max=%.1f",
			view.ListEl != nil && view.ListEl.AtEnd(), view.Returning, kit.ScrollY(view.ScrollState), kit.ScrollMaxY(view.ScrollState))
	}
	lastMsg.Done = true
	h.app.Signals.Notify(kit.DomainChat)
	h.tester.Frame()

	// 窗口调宽重排（清除旧行高缓存）后再从高处点击回到底部，滑行途中测量变高行也不应卡在半路。
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -1400)
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Resize(1020, 760)
	h.tester.Frame()
	if err := h.tester.Click("回到底部"); err != nil {
		t.Fatal(err)
	}
	h.tester.Advance(500 * time.Millisecond)
	if view.ListEl == nil || !view.ListEl.AtEnd() || view.Returning {
		t.Fatalf("重排清缓存后点击回到底部仍应准确落底：atEnd=%v returning=%v y=%.1f max=%.1f",
			view.ListEl != nil && view.ListEl.AtEnd(), view.Returning, kit.ScrollY(view.ScrollState), kit.ScrollMaxY(view.ScrollState))
	}
	h.tester.Resize(1240, 760)
	h.tester.Frame()

	// 滑行途中用户向上滚动应立即打断，不再继续拉回底部。
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -900)
	h.tester.Advance(300 * time.Millisecond)
	if err := h.tester.Click("回到底部"); err != nil {
		t.Fatal(err)
	}
	h.tester.Advance(120 * time.Millisecond)
	h.tester.Scroll(ui.Point{X: paneCenterX, Y: 320}, 0, -60)
	h.tester.Advance(600 * time.Millisecond)
	if view.ListEl != nil && view.ListEl.AtEnd() {
		t.Fatal("滑行途中用户向上滚动应打断回底，不应再被拉到底部")
	}

	// 开启减少动态效果时，点击直接一步到位。
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Frame()
	if err := h.tester.Click("回到底部"); err != nil {
		t.Fatal(err)
	}
	if view.ListEl == nil || !view.ListEl.AtEnd() {
		t.Fatal("减少动态效果下点击回到底部应一步到位")
	}

	// 退场过渡原地纯淡出（不往下掉），入场从下方 6px 上浮淡入。
	tr := anim.BackToLatestTransition()
	if !tr.HasEnter || s.Resolve(tr.Enter) != s.Resolve(s.Of(s.Y(6), s.Opacity(0))) {
		t.Fatalf("入场过渡应从下方 6px 淡入，实际 %+v", tr.Enter)
	}
	if !tr.HasExit || s.Resolve(tr.Exit) != s.Resolve(s.Opacity(0)) {
		t.Fatalf("退场过渡应原地纯淡出（Y=0），实际 %+v", tr.Exit)
	}
}
