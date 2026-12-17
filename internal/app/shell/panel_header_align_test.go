package shell

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatrun "plume/internal/app/chat/running"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
)

func openPreviewTabs(t *testing.T, h *harness, names ...string) []statewf.PanelTabRef {
	t.Helper()
	dir := t.TempDir()
	out := make([]statewf.PanelTabRef, 0, len(names))
	for _, name := range names {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("package demo\n// "+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, p)
		ref, ok := h.activePanelTab()
		if !ok {
			t.Fatalf("打开预览标签 %q 后未激活标签", name)
		}
		out = append(out, ref)
	}
	h.settle()
	return out
}

func TestSidePanelHeaderLayoutAndRightActionPartition(t *testing.T) {
	h := newHarness(t)
	h.settle()

	openPreviewTabs(t, h, "alpha.go")

	tabRect, ok := h.tester.Find("alpha.go")
	if !ok {
		t.Fatal("找不到 alpha.go 标签")
	}
	addRect, ok := h.tester.Find("添加面板")
	if !ok {
		t.Fatal("找不到 + 添加面板按钮")
	}
	popRect, ok := h.tester.Find("在独立窗口中打开")
	if !ok {
		t.Fatal("找不到弹出独立窗口按钮")
	}
	fullRect, ok := h.tester.Find("全屏")
	if !ok {
		t.Fatal("找不到全屏按钮")
	}
	toggleRect, ok := h.tester.Find("收起面板")
	if !ok {
		t.Fatal("找不到右上角收起面板开关")
	}

	assertNear(t, "+ 按钮宽度", addRect.W, 22)
	assertNear(t, "弹出按钮宽度", popRect.W, 20)
	assertNear(t, "全屏按钮宽度", fullRect.W, 20)

	// 1. + 紧跟在标签后面，右侧弹出与全屏按钮通过弹性留白靠右贴近收起面板开关。
	if gap := addRect.X - (tabRect.X + tabRect.W); gap < 0 || gap > 32 {
		t.Fatalf("+ 按钮应紧跟标签条右侧：tab=%v add=%v", tabRect, addRect)
	}
	if spacerW := popRect.X - (addRect.X + addRect.W); spacerW < 100 {
		t.Fatalf("标签很少时 + 与右端操作区之间应保留弹性拖拽留白：add=%v pop=%v", addRect, popRect)
	}
	assertNear(t, "弹出与全屏按钮间距 2px", fullRect.X-(popRect.X+popRect.W), 2)
	if rightGap := toggleRect.X - (fullRect.X + fullRect.W); rightGap < 4 || rightGap > 10 {
		t.Fatalf("全屏按钮应紧挨右上角面板开关左侧：full=%v toggle=%v", fullRect, toggleRect)
	}

	// 2. 点击标签最左缘内边距也能稳定选中该标签，不存在左缘死区。
	openPreviewTabs(t, h, "beta.go")
	if cur, ok := h.activePanelTab(); !ok || h.panelTabLabel(cur) != "beta.go" {
		t.Fatalf("当前应激活 beta.go，实际 %q", h.panelTabLabel(cur))
	}
	alphaRect, ok := h.tester.Find("alpha.go")
	if !ok {
		t.Fatal("找不到 alpha.go 标签")
	}
	h.tester.ClickAt(ui.Point{X: alphaRect.X + 2, Y: alphaRect.Y + alphaRect.H/2})
	h.tester.Frame()
	if cur, ok := h.activePanelTab(); !ok || h.panelTabLabel(cur) != "alpha.go" {
		t.Fatalf("点击标签左缘内边距应选中 alpha.go，实际 %q", h.panelTabLabel(cur))
	}

	// 3. 溢出多标签时，右端操作按钮位置纹丝不动，+ 按钮不会被挤出容器且标签条产生横向滚动量。
	openPreviewTabs(t, h,
		"0001-directory-layout.md",
		"0002-plugin-runtime.go",
		"0003-markdown-renderer.go",
		"0004-session-persistence.go",
	)
	popAfter, ok := h.tester.Find("在独立窗口中打开")
	if !ok {
		t.Fatal("多标签溢出后弹出按钮丢失")
	}
	fullAfter, ok := h.tester.Find("全屏")
	if !ok {
		t.Fatal("多标签溢出后全屏按钮丢失")
	}
	addAfter, ok := h.tester.Find("添加面板")
	if !ok {
		t.Fatal("多标签溢出后 + 按钮丢失")
	}
	assertNear(t, "溢出后弹出按钮横坐标不变", popAfter.X, popRect.X)
	assertNear(t, "溢出后全屏按钮横坐标不变", fullAfter.X, fullRect.X)
	if addAfter.X+addAfter.W > popAfter.X-3 {
		t.Fatalf("溢出后 + 按钮不应压到右侧操作区：add=%v pop=%v", addAfter, popAfter)
	}
	if ts := h.app.panelCtrl.TabScroll(); ts == nil || ts.MaxX() <= 20 {
		t.Fatalf("6 个长标签在默认面板宽下应产生横向溢出：MaxX=%v", ts.MaxX())
	}
}

func TestSidePanelTabsPlainWheelAutoRevealAndMiddleClickClose(t *testing.T) {
	h := newHarness(t)
	h.settle()

	tabs := openPreviewTabs(t, h,
		"file-one-longname.go",
		"file-two-longname.go",
		"file-three-longname.go",
		"file-four-longname.go",
		"file-five-longname.go",
		"file-six-longname.go",
	)
	tabScroll := h.app.panelCtrl.TabScroll()
	if tabScroll == nil || tabScroll.MaxX() <= 50 {
		t.Fatalf("前置条件失败：标签条未发生足够横向溢出 MaxX=%v", tabScroll.MaxX())
	}

	// 1. 新开的最后一个标签处于激活态，应自动滚入视野（X > 0）。
	if tabScroll.X() <= 0 {
		t.Fatalf("新增并激活末尾标签后应自动向右滚入视野，实际 X=%v MaxX=%v", tabScroll.X(), tabScroll.MaxX())
	}

	// 2. 切回第一个标签时，自动滚回左端视野。
	panelframe.SelectPanelTab(&h.app.App, &h.app.panels.frame, tabs[0].ID)
	h.settle()
	if tabScroll.X() > 1 {
		t.Fatalf("切换到首标签后应自动滚回最左端，实际 X=%v", tabScroll.X())
	}

	// 3. 普通鼠标垂直滚轮（不按 Shift）直接横向滚动标签条；Ctrl+滚轮与 Shift+滚轮不重复拦截。
	firstRect, ok := h.tester.Find("file-one-longname.go")
	if !ok {
		t.Fatal("找不到首标签")
	}
	if panelframe.HandlePanelTabScrollInput(&h.app.App, &h.app.panels.frame, ui.ScrollEvent{DY: 90, Mods: ui.Ctrl}, false) {
		t.Fatal("Ctrl+滚轮应放行给缩放，不应被标签条消费")
	}
	if panelframe.HandlePanelTabScrollInput(&h.app.App, &h.app.panels.frame, ui.ScrollEvent{DY: 90, Mods: ui.Shift}, false) {
		t.Fatal("Shift+滚轮应放行给 MyGo 原生横滚，避免重复滚动")
	}
	wheelX, wheelY := firstRect.X+20, firstRect.Y+firstRect.H/2
	h.tester.MoveTo(ui.Point{X: wheelX, Y: wheelY})
	h.tester.Wheel(ui.Point{X: wheelX, Y: wheelY}, 0, 90, false, 0)
	h.tester.Advance(300 * time.Millisecond)
	scrolledX := tabScroll.X()
	if scrolledX <= 20 {
		t.Fatalf("普通垂直滚轮应直接横向滚动标签条，实际 X=%v", scrolledX)
	}

	// 4. 后续帧重建不应强制把用户手动滚走的滚动条拉回当前标签。
	h.tester.Frame()
	h.tester.Frame()
	assertNear(t, "手动滚走后不应被强行拉回", tabScroll.X(), scrolledX)

	// 5. 触摸板原生横向滚动后的 250ms 窗口内，垂直分量不重复叠加；滚回 0 以便中键测试首标签。
	h.tester.Scroll(ui.Point{X: wheelX, Y: wheelY}, 15, 0)
	afterNativeX := tabScroll.X()
	h.tester.Scroll(ui.Point{X: wheelX, Y: wheelY}, 0, 40)
	assertNear(t, "触摸板横划窗口内垂直抖动不应叠加横滚", tabScroll.X(), afterNativeX)

	h.tester.Advance(300 * time.Millisecond)
	h.tester.Wheel(ui.Point{X: wheelX, Y: wheelY}, 0, -500, false, 0)
	h.tester.Advance(300 * time.Millisecond)
	if tabScroll.X() > 1 {
		t.Fatalf("反向滚轮应滚回左端，实际 X=%v", tabScroll.X())
	}

	// 6. 中键按下后拖出标签再松开不应关闭标签；在标签内完成中键点击应关闭该标签。
	secondRect, ok := h.tester.Find("file-two-longname.go")
	if !ok {
		t.Fatal("找不到第二个标签")
	}
	midX, midY := secondRect.X+secondRect.W/2, secondRect.Y+secondRect.H/2
	h.tester.PressButton(ui.Point{X: midX, Y: midY}, 2, 1)
	h.tester.MoveTo(ui.Point{X: midX, Y: midY + 120})
	h.tester.ReleaseButton(ui.Point{X: midX, Y: midY + 120}, 2)
	h.tester.Frame()
	if len(h.panelTabs()) != 6 {
		t.Fatalf("中键拖出标签外松开不应关闭标签，当前 tabs=%d", len(h.panelTabs()))
	}

	h.tester.PressButton(ui.Point{X: midX, Y: midY}, 2, 1)
	h.tester.ReleaseButton(ui.Point{X: midX, Y: midY}, 2)
	h.settle()
	if len(h.panelTabs()) != 5 {
		t.Fatalf("中键点击标签应关闭该标签，期望 5 个，实际 %d", len(h.panelTabs()))
	}
	for _, tab := range h.panelTabs() {
		if tab.ID == tabs[1].ID {
			t.Fatal("被中键关闭的 file-two-longname.go 仍残留在标签列表中")
		}
	}
}

func TestSidePanelFullScreenEscapeAndPerSessionLifecycle(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	// 先创建两个会话用于校验按会话隔离的全屏状态。
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "全屏会话 A", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 A"}}, Timestamp: now - 2000},
	})
	s2 := seedTestSession(t, h, "全屏会话 B", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 B"}}, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 A", func() bool { return !h.app.CurrentView().Loading })
	h.settle()

	openPreviewTabs(t, h, "fullscreen.go")

	// 1. 点击全屏：隐藏对话主区，面板顶栏铺满工作区且按钮切换为「退出全屏」。
	if err := h.tester.Click("全屏"); err != nil {
		t.Fatalf("点击全屏失败：%v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsMaximized() {
		t.Fatal("点击全屏后 panelHeader.maximized 应为 true")
	}
	if _, ok := h.tester.Find("退出全屏"); !ok {
		t.Fatal("全屏后按钮应切换为「退出全屏」")
	}
	if _, ok := h.tester.Find("发消息"); ok {
		t.Fatal("全屏模式下对话主区输入框应隐藏")
	}
	// 全屏时右侧面板调宽热区禁用。
	panelDividerX := float32(1240) - kit.CardInset - state.NormalizePanelWidth(h.app.Prefs.PanelWidth)
	h.tester.MoveTo(ui.Point{X: panelDividerX, Y: 300})
	if h.tester.Cursor() == s.CursorResizeColumn {
		t.Fatal("全屏模式下不应触发分栏调宽光标")
	}

	// 2. macOS 下全屏并收起侧栏时，顶行左侧自动避让左上角红绿灯与导航按钮，不重叠。
	if runtime.GOOS == "darwin" {
		h.tester.Key(ui.Cmd, ui.KeyB)
		h.settle()
		tabRect, ok := h.tester.Find("fullscreen.go")
		if !ok {
			t.Fatal("收起侧栏后找不到全屏标签")
		}
		sidebarToggle, ok := h.tester.Find("展开侧边栏 (⌘B)")
		if !ok {
			t.Fatal("找不到左上角展开侧边栏按钮")
		}
		if tabRect.X < sidebarToggle.X+sidebarToggle.W+6 {
			t.Fatalf("全屏且侧栏收起时标签应避开左上角导航栏：tab=%v toggle=%v", tabRect, sidebarToggle)
		}
		h.tester.Key(ui.Cmd, ui.KeyB)
		h.settle()
	}

	// 3. 切到会话 B 时不串用会话 A 的全屏态，切回会话 A 恢复全屏。
	h.app.sessions.OpenSession(s2.ID)
	h.settle()
	if h.app.panelCtrl.IsMaximized() || h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("切到会话 B 后应独立为非全屏收起态：open=%v max=%v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized())
	}
	h.app.sessions.OpenSession(s1.ID)
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() || !h.app.panelCtrl.IsMaximized() {
		t.Fatalf("切回会话 A 后应恢复全屏态：open=%v max=%v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized())
	}

	// 4. 在非终端全屏面板中按 Esc 退出全屏，恢复对话主区。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.panelCtrl.IsMaximized() || !h.app.panelCtrl.IsPanelOpen() {
		t.Fatalf("按 Esc 应退出全屏并保持面板打开：open=%v max=%v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized())
	}
	if _, ok := h.tester.Find("全屏"); !ok {
		t.Fatal("退出全屏后应恢复「全屏」按钮")
	}

	// 5. 终端全屏且焦点在终端 PTY 时，按 Esc 交给终端而不强制退出全屏。
	panelframe.AddTerminalTab(&h.app.App, &h.app.panels.frame)
	h.settle()
	if err := h.tester.Click("全屏"); err != nil {
		t.Fatalf("终端标签点击全屏失败：%v", err)
	}
	h.settle()
	// 点击终端正文区域聚焦 PTY。
	h.tester.ClickAt(ui.Point{X: 600, Y: 360})
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if !h.app.panelCtrl.IsMaximized() {
		t.Fatal("焦点在终端 PTY 内时按 Esc 不应抢占并退出全屏")
	}

	// 6. 全屏状态下点击「收起面板」应收起并重置全屏态，再次打开回到分栏模式。
	if err := h.tester.Click("收起面板"); err != nil {
		t.Fatalf("点击收起面板失败：%v", err)
	}
	h.settle()
	if h.app.panelCtrl.IsPanelOpen() || h.app.panelCtrl.IsMaximized() {
		t.Fatalf("收起面板应重置全屏态：open=%v max=%v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized())
	}
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatalf("重新打开面板失败：%v", err)
	}
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() || h.app.panelCtrl.IsMaximized() {
		t.Fatalf("重新打开后应回到常规分栏态：open=%v max=%v", h.app.panelCtrl.IsPanelOpen(), h.app.panelCtrl.IsMaximized())
	}

	// 7. 窄窗（< compactWindowWidth）下隐藏全屏按钮，拉宽后重新显示。
	h.tester.Resize(kit.CompactWindowWidth-60, 760)
	h.tester.Frame()
	if _, ok := h.tester.Find("全屏"); ok {
		t.Fatal("窄窗模式下不应显示全屏按钮")
	}
	h.tester.Resize(1240, 760)
	h.tester.Frame()
	if _, ok := h.tester.Find("全屏"); !ok {
		t.Fatal("恢复宽窗后应重新显示全屏按钮")
	}
}

func maxColorDeltaInRect(img interface {
	Bounds() image.Rectangle
	At(x, y int) color.Color
}, r ui.Rect, bg color.Color) int {
	b := img.Bounds()
	x0 := max(b.Min.X, int(r.X))
	y0 := max(b.Min.Y, int(r.Y))
	x1 := min(b.Max.X, int(r.X+r.W))
	y1 := min(b.Max.Y, int(r.Y+r.H))
	bgr, bgg, bgb, _ := bg.RGBA()
	bgR, bgG, bgB := int(bgr>>8), int(bgg>>8), int(bgb>>8)
	maxDelta := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			dr := int(cr>>8) - bgR
			if dr < 0 {
				dr = -dr
			}
			dg := int(cg>>8) - bgG
			if dg < 0 {
				dg = -dg
			}
			db := int(cb>>8) - bgB
			if db < 0 {
				db = -db
			}
			if d := max(dr, max(dg, db)); d > maxDelta {
				maxDelta = d
			}
		}
	}
	return maxDelta
}

// TestNarrowWindowStackedPanelCloseAndOpenNoTeleportOrRemount 复现小窗口下上下排面板开合的两类故障：
// 1. 点击收起面板时，面板不得在关闭动画中途瞬间切回右侧并排、挤窄对话列或让顶栏标签与右上角开关重叠，而应在底部平滑向下收起；
// 2. 窄窗开合面板时，对话/欢迎页不得因父容器切换被重挂载而重播首次入场动画（首帧芯片/副标题闪隐）；
// 3. 窄窗全屏态下收起面板，同样不得切回右侧并排与右上角开关重叠。
func TestNarrowWindowStackedPanelCloseAndOpenNoTeleportOrRemount(t *testing.T) {
	newNarrowHarness := func(t *testing.T) (*harness, ui.Rect, color.Color) {
		t.Helper()
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		h.app.Prefs.ReduceMotion = "off"
		h.app.SidebarOpen = true
		h.setPanelOpen(false)
		h.notifyAll()
		// 940x660 + 侧栏展开：非 compact（全屏按钮可见），右侧可用宽 940-248-8=684 < 720 且高度充足，触发单屏上下排。
		h.tester.Resize(940, 660)
		h.settle()
		chatBefore := h.app.ActivePane().PaneRect
		if chatBefore.W < 600 {
			t.Fatalf("初始窄窗对话区应占满主卡片宽度，实际=%+v", chatBefore)
		}
		shellBg := h.tester.Image().At(int(chatBefore.X+12), int(chatBefore.Y+12))
		return h, chatBefore, shellBg
	}

	t.Run("OpenStaysBottomWithoutRemountReplay", func(t *testing.T) {
		h, chatBefore, shellBg := newNarrowHarness(t)
		greetText := chatrun.Greeting(h.now())
		greetBefore, ok := h.tester.Find(greetText)
		if !ok {
			t.Fatalf("初始欢迎页应可见问候语 %q，texts=%q", greetText, h.tester.Texts())
		}
		if delta := maxColorDeltaInRect(h.tester.Image(), greetBefore, shellBg); delta < 25 {
			t.Fatalf("前置条件失败：静息欢迎页问候语应清晰可见，最大色差=%d", delta)
		}

		if err := h.tester.Click("打开面板"); err != nil {
			t.Fatalf("点击打开面板失败：%v", err)
		}
		h.tester.Frame()
		if greetNow, ok := h.tester.Find(greetText); ok {
			if delta := maxColorDeltaInRect(h.tester.Image(), greetNow, shellBg); delta < 25 {
				t.Fatalf("打开窄窗面板首帧问候语不应因重挂载回退到透明重播入场动画，最大色差=%d rect=%+v", delta, greetNow)
			}
		}
		for step := 0; step < 25; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
				h.tester.Frame()
			}
			chatR := h.app.ActivePane().PaneRect
			if chatR.W < chatBefore.W-4 {
				t.Fatalf("展开动画第 %d 帧对话列被横向挤窄：got=%.1f want>=%.1f panel=%+v", step, chatR.W, chatBefore.W-4, h.panelRect())
			}
			if pr := h.panelRect(); pr.W > 0 && pr.H > 0 && pr.Y < chatR.Y+chatR.H-2 {
				t.Fatalf("展开动画第 %d 帧面板应始终位于对话下方而非右侧：chat=%+v panel=%+v", step, chatR, pr)
			}
		}
	})

	t.Run("CloseSlidesDownWithoutRightTeleportOrHeaderOverlap", func(t *testing.T) {
		h, chatBefore, shellBg := newNarrowHarness(t)
		greetLabel := chatrun.Greeting(h.now())
		if err := h.tester.Click("打开面板"); err != nil {
			t.Fatalf("点击打开面板失败：%v", err)
		}
		h.settle()
		openPanelR := h.panelRect()
		if openPanelR.H < 150 || openPanelR.W < chatBefore.W-4 {
			t.Fatalf("展开落位后面板应占满底部区域：chat=%+v panel=%+v", chatBefore, openPanelR)
		}
		if greetOpen, ok := h.tester.Find(greetLabel); !ok || maxColorDeltaInRect(h.tester.Image(), greetOpen, shellBg) < 25 {
			t.Fatalf("前置条件失败：展开底部面板后上半区欢迎问候语 %q 应保持可见，ok=%v rect=%+v", greetLabel, ok, greetOpen)
		}

		if err := h.tester.Click("收起面板"); err != nil {
			t.Fatalf("点击收起面板失败：%v", err)
		}
		sawMidBottomSlide := false
		for step := 0; step < 30; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
			}
			h.tester.Frame()
			chatR := h.app.ActivePane().PaneRect
			pr := h.panelRect()
			if step == 0 {
				if greetNow, ok := h.tester.Find(greetLabel); !ok {
					t.Fatalf("收起窄窗面板首帧找不到欢迎问候语 %q", greetLabel)
				} else if delta := maxColorDeltaInRect(h.tester.Image(), greetNow, shellBg); delta < 25 {
					t.Fatalf("收起窄窗面板首帧欢迎问候语不应因重挂载回退到透明重播入场动画，最大色差=%d rect=%+v", delta, greetNow)
				}
			}
			if chatR.W < chatBefore.W-4 {
				t.Fatalf("收起动画第 %d 帧对话列被横向挤窄（面板瞬移到右侧）：chat=%.1f want>=%.1f panel=%+v", step, chatR.W, chatBefore.W-4, pr)
			}
			if pr.W > 0 && pr.H > 0 {
				if pr.Y < chatR.Y+chatR.H-2 {
					t.Fatalf("收起动画第 %d 帧面板瞬间跳到右侧并排：chat=%+v panel=%+v", step, chatR, pr)
				}
				if pr.W < chatBefore.W-4 {
					t.Fatalf("收起动画第 %d 帧底部面板宽度缩窄为侧栏宽：got=%.1f want>=%.1f", step, pr.W, chatBefore.W-4)
				}
				if pr.H > 5 && pr.H < openPanelR.H-5 {
					sawMidBottomSlide = true
				}
			}
			toggleR, hasToggle := h.tester.Find("打开面板")
			if tabR, ok := h.tester.Find("开始"); ok {
				if tabR.Y < 50 {
					t.Fatalf("收起动画第 %d 帧面板标签「开始」泄漏到窗口顶栏：tab=%+v toggle=%+v", step, tabR, toggleR)
				}
				if hasToggle && rectsOverlap(tabR, toggleR) {
					t.Fatalf("收起动画第 %d 帧面板标签与右上角开关重叠：tab=%+v toggle=%+v", step, tabR, toggleR)
				}
			}
		}
		if !sawMidBottomSlide {
			t.Fatal("收起动画期间应观察到底部面板平滑向下缩小的中间帧，而非单帧瞬消")
		}
		h.settle()
		if h.panelRect().H > 1 {
			t.Fatalf("收起落位后应清空 PanelRect，实际=%+v", h.panelRect())
		}
	})

	t.Run("CloseMaximizedInNarrowWindowDoesNotOverlapToggle", func(t *testing.T) {
		h, chatBefore, _ := newNarrowHarness(t)
		if err := h.tester.Click("打开面板"); err != nil {
			t.Fatalf("点击打开面板失败：%v", err)
		}
		h.settle()
		if err := h.tester.Click("全屏"); err != nil {
			t.Fatalf("点击全屏失败：%v", err)
		}
		h.settle()
		if err := h.tester.Click("收起面板"); err != nil {
			t.Fatalf("全屏态点击收起面板失败：%v", err)
		}
		for step := 0; step < 30; step++ {
			if step > 0 {
				h.tester.Advance(16 * time.Millisecond)
			}
			h.tester.Frame()
			chatR := h.app.ActivePane().PaneRect
			if chatR.W > 0 && chatR.W < chatBefore.W-4 {
				t.Fatalf("窄窗全屏收起第 %d 帧对话列被挤窄：chat=%.1f want>=%.1f panel=%+v", step, chatR.W, chatBefore.W-4, h.panelRect())
			}
			toggleR, hasToggle := h.tester.Find("打开面板")
			if tabR, ok := h.tester.Find("开始"); ok {
				if tabR.Y < 50 {
					t.Fatalf("窄窗全屏收起第 %d 帧面板标签泄漏到顶栏：tab=%+v toggle=%+v", step, tabR, toggleR)
				}
				if hasToggle && rectsOverlap(tabR, toggleR) {
					t.Fatalf("窄窗全屏收起第 %d 帧面板标签与开关重叠：tab=%+v toggle=%+v", step, tabR, toggleR)
				}
			}
		}
	})
}

func rectsOverlap(a, b ui.Rect) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}
