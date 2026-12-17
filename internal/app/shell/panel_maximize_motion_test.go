package shell

import (
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"runtime"
	"testing"
	"time"

	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"

	"github.com/egoist/mygo/ui"
)

func TestSidePanelMaximizeAndRestoreSmoothMotion(t *testing.T) {
	newWideHarness := func(t *testing.T, reduceMotion string) (*harness, float32, float32, float32) {
		t.Helper()
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		h.app.Prefs.ReduceMotion = reduceMotion
		h.app.Signals.Notify(kit.DomainTheme)
		h.tester.Resize(1240, 760)
		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "面板展开动画验证", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查展开动画"}}, Timestamp: now - 2000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "正在确认侧边面板平滑展开与收起。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
		h.settle()
		openPreviewTabs(t, h, "motion.go")
		h.settle()

		normalPanelW := h.panelRect().W
		normalChatW := h.app.ActivePane().PaneRect.W
		fullBtn, ok := h.tester.Find("全屏")
		if !ok {
			t.Fatal("前置条件失败：找不到全屏按钮")
		}
		if !h.tester.HasText("检查展开动画") {
			t.Fatal("前置条件失败：主聊天正文应可见")
		}
		if normalPanelW < 280 || normalChatW < 300 {
			t.Fatalf("前置条件失败：常规分栏宽度异常 panelW=%.1f chatW=%.1f", normalPanelW, normalChatW)
		}
		return h, normalPanelW, normalChatW, fullBtn.X
	}

	t.Run("HorizontalExpandAndRestoreGlidesSmoothly", func(t *testing.T) {
		h, normalPanelW, normalChatW, normalFullBtnX := newWideHarness(t, "off")

		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("点击全屏失败：%v", err)
		}
		expandWidths := make([]float32, 0, 26)
		for step := 0; step < 26; step++ {
			if step > 0 {
				h.tester.Frame()
			}
			expandWidths = append(expandWidths, h.panelRect().W)
			if btn, ok := h.tester.Find("退出全屏"); ok {
				if diff := math.Abs(float64(btn.X - normalFullBtnX)); diff > 1.5 {
					t.Fatalf("展开动画第 %d 帧右上角按钮横向漂移：got=%.1f want=%.1f", step, btn.X, normalFullBtnX)
				}
			}
			if h.panelRect().W < normalPanelW-1.5 {
				t.Fatalf("展开动画第 %d 帧面板宽度不应缩窄到常规宽以下：got=%.1f base=%.1f", step, h.panelRect().W, normalPanelW)
			}
			// 展开覆盖期间主聊天列保持原定宽裁剪，不被挤压成极窄条。
			if h.tester.HasText("检查展开动画") {
				if chatW := h.app.ActivePane().PaneRect.W; chatW > 0 && chatW < normalChatW-4 {
					t.Fatalf("展开动画第 %d 帧主聊天区被挤窄重排：got=%.1f want>=%.1f", step, chatW, normalChatW-4)
				}
			}
		}
		h.settle()
		fullPanelW := h.panelRect().W
		if fullPanelW < normalPanelW+300 {
			t.Fatalf("全屏落位后面板宽度应明显增大：normal=%.1f full=%.1f", normalPanelW, fullPanelW)
		}
		if h.tester.HasText("检查展开动画") {
			t.Fatal("全屏落位后应卸载主聊天正文")
		}
		if h.tester.FrameRequested() {
			t.Fatal("全屏落位后不应残留 FramePending")
		}
		midExpand := map[int]bool{}
		for _, w := range expandWidths {
			if w > normalPanelW+12 && w < fullPanelW-12 {
				midExpand[int(math.Round(float64(w)))] = true
			}
		}
		t.Logf("EXPAND_WIDTHS normal=%.1f full=%.1f midCount=%d samples=%.1f", normalPanelW, fullPanelW, len(midExpand), expandWidths[:14])
		if len(midExpand) < 4 {
			t.Fatalf("点击全屏展开期间应观察到至少 4 个平滑中间宽度帧，实际仅 %d 个（normal=%.1f full=%.1f samples=%.1f）", len(midExpand), normalPanelW, fullPanelW, expandWidths[:min(8, len(expandWidths))])
		}

		// 点击退出全屏：应平滑缩回常规分栏宽度。
		if err := h.tester.Click("退出全屏"); err != nil {
			t.Fatalf("点击退出全屏失败：%v", err)
		}
		restoreWidths := make([]float32, 0, 26)
		for step := 0; step < 26; step++ {
			if step > 0 {
				h.tester.Frame()
			}
			restoreWidths = append(restoreWidths, h.panelRect().W)
			if btn, ok := h.tester.Find("全屏"); ok {
				if diff := math.Abs(float64(btn.X - normalFullBtnX)); diff > 1.5 {
					t.Fatalf("还原动画第 %d 帧右上角按钮横向漂移：got=%.1f want=%.1f", step, btn.X, normalFullBtnX)
				}
			}
			if h.tester.HasText("检查展开动画") {
				if chatW := h.app.ActivePane().PaneRect.W; chatW > 0 && chatW < normalChatW-4 {
					t.Fatalf("还原动画第 %d 帧主聊天区被挤窄重排：got=%.1f want>=%.1f", step, chatW, normalChatW-4)
				}
			}
		}
		h.settle()
		if diff := math.Abs(float64(h.panelRect().W - normalPanelW)); diff > 1.5 {
			t.Fatalf("退出全屏落位后应恢复原面板宽度：got=%.1f want=%.1f", h.panelRect().W, normalPanelW)
		}
		if !h.tester.HasText("检查展开动画") {
			t.Fatal("退出全屏落位后应恢复主聊天正文")
		}
		if h.tester.FrameRequested() {
			t.Fatal("退出全屏落位后不应残留 FramePending")
		}
		midRestore := map[int]bool{}
		for _, w := range restoreWidths {
			if w > normalPanelW+12 && w < fullPanelW-12 {
				midRestore[int(math.Round(float64(w)))] = true
			}
		}
		t.Logf("RESTORE_WIDTHS normal=%.1f full=%.1f midCount=%d samples=%.1f", normalPanelW, fullPanelW, len(midRestore), restoreWidths[:14])
		if len(midRestore) < 4 {
			t.Fatalf("点击退出全屏期间应观察到至少 4 个平滑中间宽度帧，实际仅 %d 个（normal=%.1f full=%.1f samples=%.1f）", len(midRestore), normalPanelW, fullPanelW, restoreWidths[:min(8, len(restoreWidths))])
		}
	})

	t.Run("CollapsedSidebarTrafficLightClearanceDuringExpand", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("红绿灯与顶栏避让仅适用于 macOS")
		}
		h, _, _, _ := newWideHarness(t, "off")
		h.app.SidebarOpen = false
		h.notifyAll()
		h.settle()

		toggleRect, ok := h.tester.Find("展开侧边栏 (⌘B)")
		if !ok {
			t.Fatal("收起侧栏后找不到展开侧边栏按钮")
		}
		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("点击全屏失败：%v", err)
		}
		for step := 0; step < 26; step++ {
			if step > 0 {
				h.tester.Frame()
			}
			tabRect, ok := h.tester.Find("motion.go")
			if !ok {
				t.Fatalf("展开动画第 %d 帧找不到面板标签", step)
			}
			if tabRect.X < toggleRect.X+toggleRect.W+4 {
				t.Fatalf("展开动画第 %d 帧面板标签侵入左上角导航区：tab=%+v toggle=%+v", step, tabRect, toggleRect)
			}
		}
	})

	t.Run("MidFlightReverseRestoresSmoothly", func(t *testing.T) {
		h, normalPanelW, _, _ := newWideHarness(t, "off")
		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("点击全屏失败：%v", err)
		}
		for range 5 {
			h.tester.Frame()
		}
		midW := h.panelRect().W
		if midW <= normalPanelW+15 || midW >= normalPanelW+500 {
			t.Fatalf("展开中途宽度应处于起点与全屏之间：mid=%.1f normal=%.1f", midW, normalPanelW)
		}
		if err := h.tester.Click("退出全屏"); err != nil {
			t.Fatalf("中途点击退出全屏失败：%v", err)
		}
		h.settle()
		if h.app.panelCtrl.IsMaximized() {
			t.Fatal("中途反向后 Maximized 应为 false")
		}
		if diff := math.Abs(float64(h.panelRect().W - normalPanelW)); diff > 1.5 {
			t.Fatalf("中途反向落位后应回到原宽度：got=%.1f want=%.1f", h.panelRect().W, normalPanelW)
		}
		if h.tester.FrameRequested() {
			t.Fatal("中途反向落位后不应残留 FramePending")
		}
	})

	t.Run("CloseWhileMaximizedSlidesOutWithoutSnap", func(t *testing.T) {
		h, normalPanelW, _, _ := newWideHarness(t, "off")
		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("点击全屏失败：%v", err)
		}
		h.settle()
		fullW := h.panelRect().W
		if err := h.tester.Click("收起面板"); err != nil {
			t.Fatalf("全屏态点击收起面板失败：%v", err)
		}
		// 首帧应从全屏宽平滑起步（300ms 临界阻尼弹簧首帧收缩约 40–50px），绝不瞬缩回常规分栏宽。
		if firstW := h.panelRect().W; firstW < fullW-60 || firstW < normalPanelW+(fullW-normalPanelW)*0.85 {
			t.Fatalf("全屏态收起面板首帧不应瞬缩回常规宽：first=%.1f full=%.1f normal=%.1f", firstW, fullW, normalPanelW)
		}
		sawMid := false
		for range 24 {
			h.tester.Frame()
			if w := h.panelRect().W; w > 20 && w < fullW-20 {
				sawMid = true
			}
		}
		if !sawMid {
			t.Fatal("全屏态收起面板期间应观察到平滑收缩中间帧")
		}
		h.settle()
		if h.app.panelCtrl.IsPanelOpen() || h.app.panelCtrl.IsMaximized() || h.panelRect().W > 1 {
			t.Fatalf("全屏态收起面板落位异常：open=%v max=%v rect=%+v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized(), h.panelRect())
		}
	})

	t.Run("ReduceMotionJumpsInstantly", func(t *testing.T) {
		h, normalPanelW, _, _ := newWideHarness(t, "on")
		panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, true)
		h.tester.Frame()
		h.tester.Frame()
		h.tester.Frame()
		if h.panelRect().W < normalPanelW+300 {
			t.Fatalf("开启减少动态效果时全屏应 0ms 立即到位：got=%.1f normal=%.1f", h.panelRect().W, normalPanelW)
		}
		if h.tester.FrameRequested() {
			t.Fatal("开启减少动态效果全屏到位后不应残留动画帧")
		}
		panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, false)
		h.tester.Frame()
		h.tester.Frame()
		h.tester.Frame()
		if diff := math.Abs(float64(h.panelRect().W - normalPanelW)); diff > 1.5 {
			t.Fatalf("开启减少动态效果时退出全屏应 0ms 立即恢复原宽：got=%.1f want=%.1f", h.panelRect().W, normalPanelW)
		}
		if h.tester.FrameRequested() {
			t.Fatal("开启减少动态效果退出全屏后不应残留动画帧")
		}
	})

	t.Run("NarrowWindowStackedMaximizeAndRestoreGlidesVertically", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		h.app.Prefs.ReduceMotion = "off"
		// 无左侧 48px 活动栏时，760px（>= CompactWindowWidth 保留全屏按钮）展开侧栏后主卡片可用宽 504px (< 720px)，触发单屏上下堆叠。
		h.app.SidebarOpen = true
		h.setPanelOpen(false)
		h.notifyAll()
		h.tester.Resize(760, 660)
		h.settle()
		chatBefore := h.app.ActivePane().PaneRect

		if err := h.tester.Click("打开面板"); err != nil {
			t.Fatalf("打开窄窗面板失败：%v", err)
		}
		h.settle()
		normalH := h.panelRect().H
		if normalH < 150 {
			t.Fatalf("前置条件失败：窄窗底部面板高度异常 %.1f", normalH)
		}

		initialShell := h.app.panelCtrl.PanelHandle()
		initialInput := h.app.ActivePane().EnsureComposer().InputHandle
		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("窄窗点击全屏失败：%v", err)
		}
		expandHeights := make([]float32, 0, 26)
		for step := 0; step < 26; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
			}
			h.tester.Frame()
			if h.app.panelCtrl.PanelHandle() != initialShell || !initialInput.Valid() {
				t.Fatal("窄窗放大还原销毁了面板或主输入框")
			}
			pr := h.panelRect()
			expandHeights = append(expandHeights, pr.H)
			if pr.W > 0 && pr.W < chatBefore.W-4 {
				t.Fatalf("窄窗全屏展开第 %d 帧面板不应缩窄为右侧列宽：got=%.1f want>=%.1f", step, pr.W, chatBefore.W-4)
			}
		}
		h.settle()
		fullH := h.panelRect().H
		if fullH < normalH+200 {
			t.Fatalf("窄窗全屏落位后面板高度应明显增大：normal=%.1f full=%.1f", normalH, fullH)
		}
		midUp := map[int]bool{}
		for _, hh := range expandHeights {
			if hh > normalH+12 && hh < fullH-12 {
				midUp[int(math.Round(float64(hh)))] = true
			}
		}
		t.Logf("STACKED_EXPAND_H normal=%.1f full=%.1f midCount=%d samples=%.1f", normalH, fullH, len(midUp), expandHeights[:14])
		if len(midUp) < 4 {
			t.Fatalf("窄窗全屏展开应观察到至少 4 个平滑竖向中间高度帧，实际仅 %d 个（normal=%.1f full=%.1f）", len(midUp), normalH, fullH)
		}

		if err := h.tester.Click("退出全屏"); err != nil {
			t.Fatalf("窄窗点击退出全屏失败：%v", err)
		}
		restoreHeights := make([]float32, 0, 26)
		for step := 0; step < 26; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
			}
			h.tester.Frame()
			if h.app.panelCtrl.PanelHandle() != initialShell || !initialInput.Valid() {
				t.Fatal("窄窗放大还原销毁了面板或主输入框")
			}
			pr := h.panelRect()
			restoreHeights = append(restoreHeights, pr.H)
			if pr.W > 0 && pr.W < chatBefore.W-4 {
				t.Fatalf("窄窗退出全屏第 %d 帧面板不应缩窄为右侧列宽：got=%.1f want>=%.1f", step, pr.W, chatBefore.W-4)
			}
		}
		h.settle()
		if diff := math.Abs(float64(h.panelRect().H - normalH)); diff > 2 {
			t.Fatalf("窄窗退出全屏落位后应恢复底部面板原高度：got=%.1f want=%.1f", h.panelRect().H, normalH)
		}
		midDown := map[int]bool{}
		for _, hh := range restoreHeights {
			if hh > normalH+12 && hh < fullH-12 {
				midDown[int(math.Round(float64(hh)))] = true
			}
		}
		t.Logf("STACKED_RESTORE_H normal=%.1f full=%.1f midCount=%d samples=%.1f", normalH, fullH, len(midDown), restoreHeights[:14])
		if len(midDown) < 4 {
			t.Fatalf("窄窗退出全屏应观察到至少 4 个平滑竖向中间高度帧，实际仅 %d 个（normal=%.1f full=%.1f）", len(midDown), normalH, fullH)
		}
	})
}

func TestSideChatMaximizeAndRestoreNoLagClipAndCenteredWide(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	h.tester.SetLocale("zh-Hans")
	h.app.Prefs.ReduceMotion = "off"
	h.app.Prefs.WideChat = false
	h.notifyAll()
	h.tester.Resize(1440, 760)

	now := time.Now().UnixMilli()
	mainSess := seedTestSession(t, h, "主对话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "主会话问题"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(mainSess.ID)
	waitSessionLoaded(t, h, mainSess.ID)
	h.settle()

	// 打开侧边聊天面板（⌥⌘S），并激活新建侧聊子会话以验证 ModeChild 子窗格展开/收起逐帧几何不变量。
	h.tester.Key(ui.Cmd|ui.Alt, ui.KeyS)
	h.settle()
	if tab, ok := h.activePanelTab(); !h.app.panelCtrl.IsPanelOpen() || !ok || tab.Kind != string(prefs.CanonicalPanelKindSideChat) {
		t.Fatalf("应打开纯契约 side-chat 面板，open=%v tab=%+v", h.app.panelCtrl.IsPanelOpen(), tab)
	}
	h.app.collab.OpenSideChatSession(mainSess.ID, "")
	h.applyUntil("等待纯契约 side-chat 子窗格挂载就绪", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		return len(h.app.Composer.VisibleChildPanes) == 1
	})
	if len(h.app.Composer.VisibleChildPanes) != 1 {
		t.Fatalf("应登记 1 个可见侧边聊天子窗格，got=%d", len(h.app.Composer.VisibleChildPanes))
	}
	sidePane := h.app.Composer.VisibleChildPanes[0]
	normalPanelW := h.panelRect().W
	wantPanelRight := float32(1440) - kit.CardInset - 1
	sendLabel := locales.In("zh-Hans").CommonSend()

	findRightmostAccessWithin := func(label string, container ui.Rect) (ui.Rect, bool) {
		var best ui.Rect
		found := false
		for _, info := range h.tester.AccessAll() {
			if info.Name != label || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
				continue
			}
			cx := info.Bounds.X + info.Bounds.W/2
			cy := info.Bounds.Y + info.Bounds.H/2
			if cx >= container.X && cx <= container.X+container.W && cy >= container.Y && cy <= container.Y+container.H {
				if !found || info.Bounds.X > best.X {
					best = info.Bounds
					found = true
				}
			}
		}
		return best, found
	}

	assertFrameInvariants := func(phase string, step int) {
		t.Helper()
		pr := h.panelRect()
		if pr.W <= 0 {
			return
		}
		// 1. 面板右缘必须始终紧贴主卡片右内缘，不得被主舞台裁剪层顶出窗口。
		if diff := math.Abs(float64((pr.X + pr.W) - wantPanelRight)); diff > 2 {
			t.Fatalf("%s 第 %d 帧面板右缘漂移/顶出窗口：right=%.1f want=%.1f panel=%+v", phase, step, pr.X+pr.W, wantPanelRight, pr)
		}
		// 2. 子窗格宽度必须与当前帧面板内宽同步，不得出现 1 帧滞后导致的右溢裁切或右侧空黑边。
		paneR := sidePane.PaneRect
		if paneR.W > 0 {
			if diff := math.Abs(float64(paneR.W - pr.W)); diff > 2.5 {
				t.Fatalf("%s 第 %d 帧侧边聊天窗格宽度与面板不同步（存在帧滞后）：paneW=%.1f panelW=%.1f", phase, step, paneR.W, pr.W)
			}
			if paneR.X+paneR.W > pr.X+pr.W+1.5 {
				t.Fatalf("%s 第 %d 帧侧边聊天窗格右缘溢出面板：pane=%+v panel=%+v", phase, step, paneR, pr)
			}
		}
		// 3. 发送按钮必须完整留在面板内部，且符合窄栏 16px 贴边或宽屏 864px 居中预期。
		sendR, ok := findRightmostAccessWithin(sendLabel, pr)
		if !ok {
			t.Fatalf("%s 第 %d 帧侧边聊天发送按钮缺失或溢出面板：panel=%+v", phase, step, pr)
		}
		if sendR.X+sendR.W > pr.X+pr.W-16 {
			t.Fatalf("%s 第 %d 帧发送按钮右缘贴边/被裁切：send=%+v panel=%+v", phase, step, sendR, pr)
		}
		// 卡片右内边距 16px + 1px 边框 + 面板左/右外边距；窄栏时发送按钮距面板右缘为 33px，宽屏居中时为 (bodyW-864)/2 + 17px。
		bodyW := paneR.W
		if bodyW <= 0 {
			bodyW = pr.W - 1
		}
		wantSendRightGap := float32(33)
		if bodyW > kit.ContentMaxWidth+32 {
			wantSendRightGap = (bodyW-kit.ContentMaxWidth)/2 + 17
		}
		gotSendRightGap := (pr.X + pr.W) - (sendR.X + sendR.W)
		if diff := math.Abs(float64(gotSendRightGap - wantSendRightGap)); diff > 2.5 {
			t.Fatalf("%s 第 %d 帧发送按钮右距偏离（存在黑边或裁切）：gotGap=%.1f wantGap=%.1f send=%+v panel=%+v", phase, step, gotSendRightGap, wantSendRightGap, sendR, pr)
		}
	}

	// 展开过程逐帧检验。
	if err := h.tester.Click("全屏"); err != nil {
		t.Fatalf("点击全屏失败：%v", err)
	}
	for step := 0; step < 26; step++ {
		if step > 0 {
			h.tester.Advance(16 * time.Millisecond)
		}
		h.tester.Frame()
		assertFrameInvariants("展开", step)
	}
	h.settle()
	assertFrameInvariants("展开落位", 99)

	// 展开落位后（1440px 窗口，面板宽约 1139px）：输入框应按 ChatMaxWidth(864px) 居中，不拉满整行。
	fullPR := h.panelRect()
	if fullPR.W < 1050 {
		t.Fatalf("1440px 窗口展开后侧边面板应宽于 1050px，实际=%+v", fullPR)
	}
	sendFull, ok := findRightmostAccessWithin(sendLabel, fullPR)
	if !ok {
		t.Fatal("展开落位后找不到侧边聊天发送按钮")
	}
	attachFull, ok := findRightmostAccessWithin(locales.In("zh-Hans").AppAttachDialogTitle(), fullPR)
	if !ok {
		t.Fatal("展开落位后找不到侧边聊天附件按钮")
	}
	// 卡片内左右按钮外沿之和（左内边距 12 + 右内边距 16）对应卡片宽约 864px，且左右对称居中。
	approxCardLeft := attachFull.X - 12
	approxCardRight := sendFull.X + sendFull.W + 16
	approxCardW := approxCardRight - approxCardLeft
	if diff := math.Abs(float64(approxCardW - kit.ContentMaxWidth)); diff > 4 {
		t.Fatalf("展开落位后侧边聊天输入框宽度应收束在 %.0fpx 左右，实际=%.1f（panelW=%.1f）", kit.ContentMaxWidth, approxCardW, fullPR.W)
	}
	leftMargin := approxCardLeft - fullPR.X
	rightMargin := (fullPR.X + fullPR.W) - approxCardRight
	if math.Abs(float64(leftMargin-rightMargin)) > 4 || leftMargin < 80 {
		t.Fatalf("展开落位后侧边聊天输入框应水平居中且留出对称边距：left=%.1f right=%.1f panel=%+v", leftMargin, rightMargin, fullPR)
	}

	// 还原过程逐帧检验。
	if err := h.tester.Click("退出全屏"); err != nil {
		t.Fatalf("点击退出全屏失败：%v", err)
	}
	for step := 0; step < 26; step++ {
		if step > 0 {
			h.tester.Advance(16 * time.Millisecond)
		}
		h.tester.Frame()
		assertFrameInvariants("还原", step)
	}
	h.settle()
	assertFrameInvariants("还原落位", 99)
	if diff := math.Abs(float64(h.panelRect().W - normalPanelW)); diff > 2 {
		t.Fatalf("还原落位后面板应回到初始分栏宽：got=%.1f want=%.1f", h.panelRect().W, normalPanelW)
	}
}

func TestExpandedMarkdownPreviewCentersAtReadingWidth(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"
	h.notifyAll()
	h.tester.Resize(1440, 760)
	h.settle()

	mdPath := filepath.Join(t.TempDir(), "guide.md")
	content := "# 居中阅读标题\n\n这是一段用于验证全屏展开后 Markdown 预览区居中限宽的正文段落内容。\n"
	if err := os.WriteFile(mdPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, mdPath)
	h.applyUntil("Markdown 预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("居中阅读标题")
	})
	h.settle()

	panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, true)
	h.settle()
	fullPR := h.panelRect()
	if fullPR.W < 1050 {
		t.Fatalf("全屏展开后面板应宽于 1050px，实际=%+v", fullPR)
	}
	headingR, ok := h.tester.Find("居中阅读标题")
	if !ok {
		t.Fatalf("全屏展开后找不到 Markdown 标题，texts=%q", h.tester.Texts())
	}
	// 1139px 宽面板中对齐 Electron FileViewer（px-3 py-3 全宽铺满），标题起点应在 panelX + 12 附近。
	wantHeadingX := fullPR.X + 12
	if diff := math.Abs(float64(headingR.X - wantHeadingX)); diff > 8 {
		t.Fatalf("全屏 Markdown 预览标题应按全宽 12px 内边距左对齐，gotX=%.1f wantX≈%.1f panel=%+v", headingR.X, wantHeadingX, fullPR)
	}
}

func TestSidebarToggleKeepsUndraggedRightPanelWidthStable(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Prefs.SidebarWidth = 297
	h.app.SidebarOpen = true
	h.notifyAll()
	h.tester.Resize(1508, 946)

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "侧栏收起稳定性验证", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查收起侧边栏时右侧面板宽度"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "右侧面板应保持稳定。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()
	openPreviewTabs(t, h, "main.go")
	h.settle()

	openPanelW := h.panelRect().W
	openChatW := h.app.ActivePane().PaneRect.W
	if openPanelW < 300 || openChatW < 400 {
		t.Fatalf("前置条件失败：panelW=%.1f chatW=%.1f", openPanelW, openChatW)
	}

	assertPanelStable := func(phase string, steps int) {
		t.Helper()
		for step := 0; step < steps; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
			}
			h.tester.Frame()
			if diff := math.Abs(float64(h.panelRect().W - openPanelW)); diff > 1.5 {
				t.Fatalf("%s 第 %d 帧右侧面板宽度发生跳变：got=%.1f want=%.1f", phase, step, h.panelRect().W, openPanelW)
			}
		}
		h.settle()
		if diff := math.Abs(float64(h.panelRect().W - openPanelW)); diff > 1.5 {
			t.Fatalf("%s 落位后右侧面板宽度变化：got=%.1f want=%.1f", phase, h.panelRect().W, openPanelW)
		}
	}

	// 收起侧栏：动画全程及落位后右侧面板宽度不变，释放的宽度全部分配给中间对话区。
	h.app.SidebarOpen = false
	h.notifyAll()
	assertPanelStable("收起侧栏", 24)
	if gotChatW := h.app.ActivePane().PaneRect.W; gotChatW < openChatW+250 {
		t.Fatalf("收起侧栏后释放空间应给对话区：before=%.1f after=%.1f", openChatW, gotChatW)
	}

	// 再次展开侧栏：动画全程及落位后右侧面板宽度仍不变。
	h.app.SidebarOpen = true
	h.notifyAll()
	assertPanelStable("展开侧栏", 24)
}
