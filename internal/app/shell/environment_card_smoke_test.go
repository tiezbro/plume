package shell

import (
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatfilelink "plume/internal/app/chat/filelink"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func seedEnvironmentSession(t *testing.T, h *harness, title, cwd string, msgs []llm.Message) string {
	t.Helper()
	s := seedTestSession(t, h, title, msgs)
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == s.ID {
			h.app.Sessions[i].CWD = cwd
		}
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载环境卡片测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == len(msgs)
	})
	h.settle()
	return s.ID
}

// TestEnvironmentCardToggleLayoutAndClickThrough 验证：
// 1. 欢迎页无顶栏环境开关；打开会话后出现开关，点击浮出右上角环境卡片且消息流列宽与输入框位置不变；
// 2. 卡片打开时，点击卡片下方空白列区可穿透命中下方用户消息气泡操作按钮。
func TestEnvironmentCardToggleLayoutAndClickThrough(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()
	h.settle()

	m := locales.In("zh-Hans")
	if _, ok := h.tester.Find(m.EnvToggleLabel()); ok {
		t.Fatalf("欢迎页顶栏不应出现环境卡片开关按钮")
	}

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	seedEnvironmentSession(t, h, "环境卡片开关与点击穿透", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一轮问题，用于把第二轮气泡推到环境卡片下方区域。"}}, Timestamp: now - 10_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "第一轮回复。\n\n第二段内容确保纵向留足间距，让下一条用户气泡位于环境卡片底部之下。"}}, StopReason: llm.StopDone, Timestamp: now - 8_000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第二轮用户气泡位于右侧环境卡片下方，用于验证点击穿透。"}}, Timestamp: now - 4_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到。"}}, StopReason: llm.StopDone, Timestamp: now - 2_000},
	})

	if _, ok := h.tester.Find(m.EnvToggleLabel()); !ok {
		t.Fatalf("打开会话后顶栏应出现环境开关 %q，画面=%q", m.EnvToggleLabel(), h.tester.Texts())
	}

	view := h.app.CurrentView()
	listWBefore := view.SelQuote.ListRect.W
	composerBefore, ok := h.tester.Find(m.ChatComposerLabel())
	if !ok {
		t.Fatalf("找不到底部输入框")
	}

	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("点击顶栏环境开关失败: %v", err)
	}
	h.settle()

	revealLabel := kit.PreferredEditorRevealLabel(m)
	openInRect, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("打开环境卡片后应显示 openIn 行 %q，画面=%q", revealLabel, h.tester.Texts())
	}
	if diff := math.Abs(float64(view.SelQuote.ListRect.W - listWBefore)); diff > 0.5 {
		t.Fatalf("打开环境卡片不得挤压消息流列宽: before=%.2f after=%.2f", listWBefore, view.SelQuote.ListRect.W)
	}
	composerAfter, ok := h.tester.Find(m.ChatComposerLabel())
	if !ok {
		t.Fatalf("打开环境卡片后找不到底部输入框")
	}
	if math.Abs(float64(composerAfter.X-composerBefore.X)) > 0.5 ||
		math.Abs(float64(composerAfter.Y-composerBefore.Y)) > 0.5 ||
		math.Abs(float64(composerAfter.W-composerBefore.W)) > 0.5 {
		t.Fatalf("打开环境卡片不得改变输入框几何位置: before=%+v after=%+v", composerBefore, composerAfter)
	}

	// 在 env-card-lane 下方空白区域命中第二轮用户消息的「编辑并重发」按钮（横向落在卡片列内、纵向位于卡片下方）。
	lastUser := view.Messages[2]
	editRect, ok := h.tester.Find(m.ChatEditResendLabel())
	if !ok {
		t.Fatalf("找不到用户消息编辑按钮 %q", m.ChatEditResendLabel())
	}
	// 当会话有两轮时 Find 返回第一轮或第二轮的编辑按钮；若命中第一轮则使用第二轮用户气泡文本右下位置悬停再查。
	secondBubbleRect, ok := h.tester.Find("第二轮用户气泡位于右侧环境卡片下方，用于验证点击穿透。")
	if !ok {
		t.Fatalf("找不到第二轮用户气泡")
	}
	// 确保点击目标位于环境卡片实底矩形下方且横向落于环境卡片 280px 通道内。
	cardBottom := openInRect.Y + openInRect.H + 8
	cardLeft := openInRect.X - 6
	if secondBubbleRect.Y <= cardBottom {
		t.Fatalf("测试夹具期望第二轮气泡在卡片下方: bubbleY=%.1f cardBottom=%.1f", secondBubbleRect.Y, cardBottom)
	}
	// 悬停到第二轮用户气泡触发其底部操作行，再点击紧邻右下角的编辑按钮。
	h.tester.MoveTo(ui.Point{X: secondBubbleRect.X + secondBubbleRect.W - 10, Y: secondBubbleRect.Y + secondBubbleRect.H/2})
	h.settle()
	// 第二轮操作行位于气泡底部下方约 16px，编辑按钮靠气泡右端。
	// 从右向左扫描找到最后一个匹配区域或直接定位右侧操作按钮（时间、复制、撤回、编辑、分叉：编辑为倒数第二颗 26px 按钮）。
	editX := secondBubbleRect.X + secondBubbleRect.W - 44
	editY := secondBubbleRect.Y + secondBubbleRect.H + 17
	if editX < cardLeft || editY <= cardBottom {
		t.Fatalf("穿透点击坐标应落在卡片下方空白通道内: click=(%.1f,%.1f) cardLeft=%.1f cardBottom=%.1f editRect=%+v",
			editX, editY, cardLeft, cardBottom, editRect)
	}
	h.tester.ClickAt(ui.Point{X: editX, Y: editY})
	h.settle()
	if !lastUser.InlineEditing {
		t.Fatalf("点击环境卡片下方空白通道应穿透命中下方用户消息编辑按钮（click=(%.1f,%.1f)）", editX, editY)
	}
}

func TestEnvironmentCardRefreshesOpenEditorMenu(t *testing.T) {
	t.Cleanup(kit.SetEditorsCacheForTest(nil))
	host := newHarness(t)
	host.app.Prefs.ReduceMotion = "on"
	host.app.Prefs.PreferredEditor = ""
	setproviders.SetGateway(&host.app.App, &host.app.settings.providers, testGateway)
	seedEnvironmentSession(t, host, "编辑器预热", t.TempDir(), []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "打开工作区"}}},
	})
	messages := locales.In("zh-Hans")
	if err := host.tester.Click(messages.EnvToggleLabel()); err != nil {
		t.Fatal(err)
	}
	host.settle()
	card := &host.app.MainWindow().EnvCard
	card.OpenInMenu = true
	card.Touch()
	host.tester.Frame()
	if !host.tester.HasExactText(kit.PreferredEditorRevealLabel(messages)) {
		t.Fatal("空列表应保留文件管理器选项")
	}
	t.Cleanup(kit.SetEditorsCacheForTest([]kit.DetectedEditor{{ID: "test", Name: "Test Editor"}}))
	host.app.Signals.Notify(kit.DomainEditors)
	host.tester.Frame()
	if !host.tester.HasExactText(messages.EnvOpenInApp("Test Editor")) || !host.tester.HasExactText("Test Editor") {
		t.Fatalf("环境卡片与已展开的打开方式菜单未同步：%q", host.tester.Texts())
	}
}

// TestEnvironmentCardRightClickMenuAndPersistence 验证宽屏并排态下右键菜单隐藏/恢复分区与 preferences.json 持久化往返。
func TestEnvironmentCardRightClickMenuAndPersistence(t *testing.T) {
	h := newHarness(t)
	h.app.SidebarOpen = false
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	seedEnvironmentSession(t, h, "环境卡片菜单与持久化", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查环境卡片持久化"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("打开环境卡片失败: %v", err)
	}
	h.settle()

	revealLabel := kit.PreferredEditorRevealLabel(m)
	openInRect, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("卡片展开后应显示 %q", revealLabel)
	}

	// 右键卡片打开「显示哪些内容」菜单。
	h.tester.RightClickAt(ui.Point{X: openInRect.X + openInRect.W/2, Y: openInRect.Y + openInRect.H/2})
	h.settle()
	if !h.app.MainWindow().EnvCard.SectionsMenu {
		t.Fatalf("右键环境卡片应打开「显示哪些内容」菜单")
	}
	if _, ok := h.tester.Find(m.EnvSectionsTitle()); !ok {
		t.Fatalf("应渲染菜单标题 %q，画面=%q", m.EnvSectionsTitle(), h.tester.Texts())
	}

	// 取消勾选「快捷入口」与「打开方式」：全部可见分区隐藏后卡片进入空态「选择显示的内容」，菜单保持打开，偏好记录隐藏项。
	if err := h.tester.Click("快捷入口"); err != nil {
		t.Fatalf("点击菜单项「快捷入口」失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click(m.EnvSectionOpenIn()); err != nil {
		t.Fatalf("点击菜单项 %q 失败: %v", m.EnvSectionOpenIn(), err)
	}
	h.settle()
	if h.app.Prefs.EnvironmentCard == nil || !h.app.Prefs.EnvironmentCard.IsHidden(envview.SectionOpenIn) {
		t.Fatalf("取消勾选后 prefs.EnvironmentCard 应隐藏 openIn: %+v", h.app.Prefs.EnvironmentCard)
	}
	if !h.app.MainWindow().EnvCard.SectionsMenu {
		t.Fatalf("勾选后「显示哪些内容」菜单应保持打开便于连续勾选")
	}
	if !h.tester.HasText(m.EnvChooseSections()) {
		t.Fatalf("全部内容隐藏后应切换为空态按钮 %q，画面=%q", m.EnvChooseSections(), h.tester.Texts())
	}

	// 验证隐藏态落盘可被 loadPreferences 完整读回（等待后台 prefsWriter 落盘）。
	h.applyUntil("preferences.json 写入隐藏 openIn", func() bool {
		reloaded, err := state.LoadPreferences(h.app.DataDir)
		return err == nil && reloaded.EnvironmentCard != nil &&
			reloaded.EnvironmentCard.Open &&
			reloaded.EnvironmentCard.IsHidden(envview.SectionOpenIn)
	})

	// 再次点击「全部显示」一键恢复全部可见分区，并验证落盘后重读恢复。
	if err := h.tester.Click("全部显示"); err != nil {
		t.Fatalf("点击「全部显示」失败: %v", err)
	}
	h.settle()
	if h.app.Prefs.EnvironmentCard == nil || h.app.Prefs.EnvironmentCard.IsHidden(envview.SectionOpenIn) {
		t.Fatalf("点击全部显示后应恢复 openIn 显示: %+v", h.app.Prefs.EnvironmentCard)
	}
	if !h.tester.HasText(revealLabel) {
		t.Fatalf("恢复后卡片应重新展示 %q，画面=%q", revealLabel, h.tester.Texts())
	}

	h.app.RT.Data.PrefsWriter.Close()
	reloaded, err := state.LoadPreferences(h.app.DataDir)
	if err != nil {
		t.Fatalf("重读 preferences.json 失败: %v", err)
	}
	if reloaded.EnvironmentCard == nil || !reloaded.EnvironmentCard.Open || len(reloaded.EnvironmentCard.Hidden) != 0 {
		t.Fatalf("重读后的 EnvironmentCard 偏好异常: %+v", reloaded.EnvironmentCard)
	}
}

// TestEnvironmentCardDarkModeAndReducedMotion 验证暗黑主题渲染与减弱动效单帧瞬切无 panic。
func TestEnvironmentCardDarkModeAndReducedMotion(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	seedEnvironmentSession(t, h, "暗黑与减弱动效", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查暗黑与减弱动效"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "完成。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	m := locales.In("zh-Hans")
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Signals.Notify()
	h.settle()

	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("暗黑+减弱动效下打开环境卡片失败: %v", err)
	}
	// 减弱动效下仅需 1 帧即完全展开，无需等待 150ms 过渡。
	h.tester.Frame()
	revealLabel := kit.PreferredEditorRevealLabel(m)
	cardRect, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("减弱动效打开后首帧应立即可见 %q", revealLabel)
	}
	img := h.tester.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatalf("暗黑主题渲染输出为空")
	}
	cardLuma := regionMeanLuma(img, int(cardRect.X), int(cardRect.Y), int(cardRect.X+cardRect.W), int(cardRect.Y+cardRect.H))
	if cardLuma > 95 {
		t.Fatalf("暗黑模式下环境卡片应呈深色实底（luma<=95），实际=%.1f", cardLuma)
	}

	// 再次点击关闭：减弱动效下首帧即瞬切卸载，不再残留卡片内容。
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("暗黑+减弱动效下关闭环境卡片失败: %v", err)
	}
	h.tester.Frame()
	if h.tester.HasText(revealLabel) {
		t.Fatalf("减弱动效关闭后首帧应立即卸载卡片，画面仍含 %q", revealLabel)
	}
}

// TestEnvironmentCardReflowPerfBudget 复用 10 节长回复场景，分别测量环境卡片关闭态与打开态下
// 26 帧右侧面板展开重排耗时（打印 avg/max/>16ms/>33ms）。
func TestEnvironmentCardReflowPerfBudget(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tmpFile := filepath.Join(cwd, "app_view.go")
	reply := buildLongUniqueMarkdownReply(10)

	for _, cardOpen := range []bool{false, true} {
		name := "CardClosed"
		if cardOpen {
			name = "CardOpen"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.app.SidebarOpen = false
			h.app.Prefs.AutoTitle = state.BoolPtr(false)
			h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
			h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: cardOpen}
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			h.app.Signals.Notify()

			now := time.Now().UnixMilli()
			seedEnvironmentSession(t, h, "环境卡片重排探针", cwd, []llm.Message{
				{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请做一次完整架构评审"}}, Timestamp: now - 5000},
				{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: reply}}, StopReason: llm.StopDone, Timestamp: now - 1000},
			})

			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			deadline := time.After(3 * time.Second)
			for chatfilelink.MarkdownWorkspaceIndexes.Revision.Load() == 0 {
				h.tester.Frame()
				select {
				case <-ticker.C:
				case <-deadline:
					t.Fatal("等待工作区文件索引就绪超时")
				}
			}
			h.settle()

			m := locales.In("zh-Hans")
			if cardOpen && !h.tester.HasText(kit.PreferredEditorRevealLabel(m)) {
				t.Fatalf("CardOpen 测量前环境卡片应处于完全打开稳态")
			}

			view := h.app.CurrentView()
			closedListW := view.SelQuote.ListRect.W
			panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, tmpFile)

			var total, maxD time.Duration
			over16, over33 := 0, 0
			const frames = 26
			for i := 0; i < frames; i++ {
				if i > 0 {
					h.tester.Advance(16 * time.Millisecond)
				}
				t0 := time.Now()
				h.tester.Frame()
				dt := time.Since(t0)
				total += dt
				if dt > maxD {
					maxD = dt
				}
				if dt > 16*time.Millisecond {
					over16++
				}
				if dt > 33*time.Millisecond {
					over33++
				}
			}
			h.settle()
			settledOpenW := view.SelQuote.ListRect.W
			if settledOpenW >= closedListW-100 {
				t.Fatalf("%s 展开后列表宽度应明显收缩: closed=%.1f open=%.1f", name, closedListW, settledOpenW)
			}
			t.Logf("ENV_CARD_REFLOW %s avg=%.2fms max=%.2fms >16ms=%d/%d >33ms=%d/%d (closedW=%.1f -> openW=%.1f)",
				name,
				float64(total.Microseconds())/float64(frames)/1000.0,
				float64(maxD.Microseconds())/1000.0,
				over16, frames, over33, frames,
				closedListW, settledOpenW)
		})
	}
}

// TestEnvironmentCardResponsiveDockOverlayAndShadow 验证响应式双态与阴影真渲染回归：
// 1. 宽屏（stageW>=1000）打开环境卡片进入右侧独立并排栏，消息流与输入框自动让出右栏、点外部不关闭，且卡片底边带真渲染阴影；
// 2. 展开侧栏跌破阈值后自动收起并保留 Prefs.Open=true；
// 3. 窄屏下点顶栏开关弹出带阴影悬浮浮层（不挤压消息流），支持点外部/再点开关/Esc 关闭且不污染 Prefs.Open；
// 4. 重新收起侧栏回到宽屏后，自动恢复右侧并排显示。
func TestEnvironmentCardResponsiveDockOverlayAndShadow(t *testing.T) {
	h := newHarness(t)
	h.app.SidebarOpen = false
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	seedEnvironmentSession(t, h, "响应式环境卡片双态与阴影", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查环境卡片宽屏并排与窄屏悬浮切换"}}, Timestamp: now - 4000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "这是一段正文，用来验证宽屏并排不遮挡、窄屏悬浮点外部自动关闭。"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
	})

	m := locales.In("zh-Hans")
	revealLabel := kit.PreferredEditorRevealLabel(m)
	view := h.app.CurrentView()

	// 1. 宽屏下点击顶栏开关：滚动容器保持全画布宽度（滚动条稳贴最右边缘绝不插进画布中间），
	// 同时对话正文与底部输入框平滑向左避让右侧环境卡片不重叠，且卡片底边外侧渲染出阴影。
	wideListClosed := view.SelQuote.ListRect.W
	msgClosed, ok := h.tester.Find("检查环境卡片宽屏并排与窄屏悬浮切换")
	if !ok {
		t.Fatalf("宽屏关闭态找不到消息文本")
	}
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("宽屏点击环境开关失败: %v", err)
	}
	h.settle()
	if !h.app.Prefs.EnvironmentCardPrefs().Open || !h.app.MainWindow().EnvCard.DockedActive {
		t.Fatalf("宽屏打开后应持久化 Prefs.Open 且进入并排态: prefs=%+v docked=%v", h.app.Prefs.EnvironmentCardPrefs(), h.app.MainWindow().EnvCard.DockedActive)
	}
	dockedOpenIn, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("宽屏并排态应显示 %q，画面=%q", revealLabel, h.tester.Texts())
	}
	wideListDocked := view.SelQuote.ListRect.W
	if math.Abs(float64(wideListClosed-wideListDocked)) > 2 {
		t.Fatalf("宽屏并排态滚动容器应保持全画布宽以确保滚动条紧贴最右缘: closed=%.1f docked=%.1f", wideListClosed, wideListDocked)
	}
	msgDocked, ok := h.tester.Find("检查环境卡片宽屏并排与窄屏悬浮切换")
	if !ok {
		t.Fatalf("宽屏并排态找不到消息文本")
	}
	if msgDocked.X+msgDocked.W > dockedOpenIn.X {
		t.Fatalf("宽屏并排态消息正文不应与右侧环境卡片重叠: msgRight=%.1f cardX=%.1f", msgDocked.X+msgDocked.W, dockedOpenIn.X)
	}
	if msgClosed.X-msgDocked.X < 60 {
		t.Fatalf("宽屏并排态正文列应向左平移让出右栏空间: closedX=%.1f dockedX=%.1f", msgClosed.X, msgDocked.X)
	}
	assertCardBottomHasShadow(t, h, dockedOpenIn, "宽屏并排态")

	// 宽屏并排态下点击左栏消息区不会关闭卡片。
	msgRect, ok := h.tester.Find("检查环境卡片宽屏并排与窄屏悬浮切换")
	if !ok {
		t.Fatalf("找不到消息文本")
	}
	h.tester.ClickAt(ui.Point{X: msgRect.X + 10, Y: msgRect.Y + msgRect.H/2})
	h.settle()
	if !h.app.MainWindow().EnvCard.DockedActive || !h.tester.HasText(revealLabel) {
		t.Fatalf("宽屏并排态点击左栏正文不应关闭环境卡片")
	}

	// 2. 展开左侧边栏（stageW 跌破 1000px）：自动收起且不覆写 Prefs.Open。
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.settle()
	if h.tester.HasText(revealLabel) || h.app.MainWindow().EnvCard.DockedActive || h.app.MainWindow().EnvCard.OverlayOpen {
		t.Fatalf("跌破并排阈值后应自动收起环境卡片: docked=%v overlay=%v", h.app.MainWindow().EnvCard.DockedActive, h.app.MainWindow().EnvCard.OverlayOpen)
	}
	if !h.app.Prefs.EnvironmentCardPrefs().Open {
		t.Fatalf("跌破并排阈值自动收起不得改写宽屏持久化偏好 Prefs.Open")
	}

	// 3. 窄屏下点击顶栏开关：以带阴影浮层弹出且不挤压消息流宽度。
	narrowListBefore := view.SelQuote.ListRect.W
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("窄屏点击环境开关失败: %v", err)
	}
	h.settle()
	if !h.app.MainWindow().EnvCard.OverlayOpen || h.app.MainWindow().EnvCard.DockedActive {
		t.Fatalf("窄屏点击开关应进入悬浮态: overlay=%v docked=%v", h.app.MainWindow().EnvCard.OverlayOpen, h.app.MainWindow().EnvCard.DockedActive)
	}
	overlayOpenIn, ok := h.tester.Find(revealLabel)
	if !ok {
		t.Fatalf("窄屏悬浮态应渲染 %q", revealLabel)
	}
	if math.Abs(float64(view.SelQuote.ListRect.W-narrowListBefore)) > 0.5 {
		t.Fatalf("窄屏悬浮态不得挤压消息流宽度: before=%.1f after=%.1f", narrowListBefore, view.SelQuote.ListRect.W)
	}
	assertCardBottomHasShadow(t, h, overlayOpenIn, "窄屏悬浮态")

	// 窄屏悬浮态点击卡片外部消息区自动关闭。
	msgRect, ok = h.tester.Find("检查环境卡片宽屏并排与窄屏悬浮切换")
	if !ok {
		t.Fatalf("窄屏找不到消息文本")
	}
	h.tester.ClickAt(ui.Point{X: msgRect.X + 10, Y: msgRect.Y + msgRect.H/2})
	h.settle()
	if h.app.MainWindow().EnvCard.OverlayOpen || h.tester.HasText(revealLabel) {
		t.Fatalf("窄屏悬浮态点击卡片外部应自动关闭")
	}

	// 窄屏悬浮态再次点开后，再点顶栏开关应直接关闭（不被 PressedOutside 抢关重开）。
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("窄屏再次打开悬浮卡片失败: %v", err)
	}
	h.settle()
	if !h.app.MainWindow().EnvCard.OverlayOpen {
		t.Fatalf("窄屏再次点击开关应打开悬浮卡片")
	}
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("窄屏再次点击开关关闭失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().EnvCard.OverlayOpen || h.tester.HasText(revealLabel) {
		t.Fatalf("窄屏再次点击顶栏开关应直接关闭悬浮卡片，不得重开")
	}

	// 窄屏悬浮态按 Esc 关闭，且宽屏偏好 Prefs.Open 依然保留 true。
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("窄屏打开悬浮卡片测 Esc 失败: %v", err)
	}
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().EnvCard.OverlayOpen || h.tester.HasText(revealLabel) {
		t.Fatalf("窄屏悬浮态按 Esc 应关闭悬浮卡片")
	}
	if !h.app.Prefs.EnvironmentCardPrefs().Open {
		t.Fatalf("窄屏悬浮开关与关闭过程不得污染宽屏偏好 Prefs.Open")
	}

	// 4. 重新收起左侧边栏回到宽屏：自动恢复并排显示。
	h.app.SidebarOpen = false
	h.app.Signals.Notify()
	h.settle()
	if !h.app.MainWindow().EnvCard.DockedActive || !h.tester.HasText(revealLabel) {
		t.Fatalf("回到宽屏后应依据 Prefs.Open=true 自动恢复并排显示: docked=%v texts=%q", h.app.MainWindow().EnvCard.DockedActive, h.tester.Texts())
	}

	// 5. 关闭减弱动效验证宽屏开关时中间正文列的平滑弹簧过渡（非单帧瞬跳），同时滚动容器始终稳居全宽。
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify()
	h.settle()
	findMsgX := func() float32 {
		r, ok := h.tester.Find("检查环境卡片宽屏并排与窄屏悬浮切换")
		if !ok {
			t.Fatal("找不到平滑过渡参照消息")
		}
		return r.X
	}
	openMsgX := findMsgX()
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("关闭宽屏环境卡片测平滑过渡失败: %v", err)
	}
	h.tester.Advance(90 * time.Millisecond)
	h.tester.Frame()
	midCloseX := findMsgX()
	h.settle()
	closedMsgX := findMsgX()
	if !(midCloseX > openMsgX+10 && midCloseX < closedMsgX-10) {
		t.Fatalf("宽屏关闭时正文列位置应平滑舒展而非单帧瞬跳: openX=%.1f mid90ms=%.1f closedX=%.1f", openMsgX, midCloseX, closedMsgX)
	}

	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("重新打开宽屏环境卡片测平滑过渡失败: %v", err)
	}
	h.tester.Advance(90 * time.Millisecond)
	h.tester.Frame()
	midOpenX := findMsgX()
	h.settle()
	reopenedX := findMsgX()
	if !(midOpenX < closedMsgX-10 && midOpenX > reopenedX+10) {
		t.Fatalf("宽屏打开时正文列位置应平滑让位而非单帧瞬跳: closedX=%.1f mid90ms=%.1f openX=%.1f", closedMsgX, midOpenX, reopenedX)
	}
}

func assertCardBottomHasShadow(t *testing.T, h *harness, openInRect ui.Rect, label string) {
	t.Helper()
	img := h.tester.Image()
	if img == nil || img.Bounds().Empty() {
		t.Fatalf("%s 渲染图像为空", label)
	}
	cardTopY := openInRect.Y
	if titleRect, ok := h.tester.Find("概览"); ok {
		cardTopY = titleRect.Y - 8
	}
	cardBottomY := int(math.Round(float64(cardTopY + h.app.MainWindow().EnvCard.LastCardHeight)))
	sampleX0 := int(math.Round(float64(openInRect.X + 16)))
	sampleX1 := int(math.Round(float64(openInRect.X + openInRect.W - 16)))
	// 采样卡片底边下方 1..5px 的柔和阴影带，并与更下方 28..34px 的纯背景对比亮度。
	shadowLuma := regionMeanLuma(img, sampleX0, cardBottomY+1, sampleX1, cardBottomY+5)
	bgLuma := regionMeanLuma(img, sampleX0, cardBottomY+28, sampleX1, cardBottomY+34)
	if shadowLuma >= bgLuma-0.8 {
		t.Fatalf("%s 环境卡片底边应可见柔和阴影（shadowLuma < bgLuma-0.8）: shadowLuma=%.2f bgLuma=%.2f cardBottomY=%d",
			label, shadowLuma, bgLuma, cardBottomY)
	}
}
