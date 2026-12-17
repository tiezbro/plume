// regression_ui_smoke_test.go 提供真渲染级常驻冒烟回归套件：覆盖暗黑终端像素亮度、侧栏无进行中与悬停零重影、Toast 文本按钮与独立关闭、减少动态效果真瞬切及存量默认偏好。
package shell

import (
	"context"
	"fmt"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	panelframe "plume/internal/app/panel/frame"
	panelterminal "plume/internal/app/panel/terminal"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func TestRegressionSmokeTerminalDarkRenderPixels(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	var capturedOpts terminal.Options
	origFactory := h.app.panels.terminal.NewTerminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		capturedOpts = opts
		return origFactory(opts)
	}

	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	h.app.SidebarOpen = false
	h.setPanelOpen(true)
	h.app.Signals.Notify()
	tab, ok := panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
	if !ok || !panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID) {
		t.Fatalf("新建终端标签失败：ok=%v tab=%+v", ok, tab)
	}
	if capturedOpts.DarkTheme == nil || capturedOpts.DarkTheme.Background.R > 60 {
		t.Fatalf("终端初始化 Options.DarkTheme 应为深色底，实际=%+v", capturedOpts.DarkTheme)
	}

	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	img := h.tester.Image()
	b := img.Bounds()
	// 采样右侧终端画布中腹区域（避开顶栏、边框与顶部几行 prompt）。
	darkLuma := regionMeanLuma(img, b.Dx()-260, b.Dy()/2, b.Dx()-60, b.Dy()/2+120)
	if darkLuma > 55 {
		t.Fatalf("暗黑模式下右侧终端画布背景应为深色（luma<=55），实际=%.1f（疑似仍为纯白背景）", darkLuma)
	}

	// 切换至浅色模式，终端画布应同步变为浅白底。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	imgLight := h.tester.Image()
	lightLuma := regionMeanLuma(imgLight, b.Dx()-260, b.Dy()/2, b.Dx()-60, b.Dy()/2+120)
	if lightLuma < 210 {
		t.Fatalf("浅色模式下右侧终端画布背景应为浅白（luma>=210），实际=%.1f", lightLuma)
	}
}

func TestRegressionSmokeSidebarNoInProgressAndHoverZeroOverlap(t *testing.T) {
	for _, rm := range []string{"off", "on"} {
		t.Run("reduceMotion="+rm, func(t *testing.T) {
			h := newHarness(t)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			h.app.Prefs.ReduceMotion = rm
			now := time.Now().UnixMilli()
			s := session.Summary{
				ID:           "s-hover-overlap",
				Title:        "项目架构梳理：入口、核心模块与渲染链路",
				MessageCount: 2,
				UpdatedAt:    now,
			}
			h.app.Sessions = []session.Summary{s}
			h.app.CurrentID = ""
			h.app.Views[s.ID] = &state.SessionView{Id: s.ID, Cancel: func() {}}
			h.app.Signals.Notify()
			h.settle()

			if h.tester.HasText("进行中") {
				t.Fatalf("侧栏不应恢复已删除的「进行中」镜像分区，画面上是 %q", h.tester.Texts())
			}

			rowRect, ok := h.tester.Find(s.Title)
			if !ok {
				t.Fatalf("找不到侧栏会话行，画面上是 %q", h.tester.Texts())
			}
			// 悬停到会话行中心，仅推 1 帧检查按钮浮出与行尾「刚刚」彻底互斥（零重影叠加）。
			h.tester.MoveTo(ui.Point{X: rowRect.X + rowRect.W/2, Y: rowRect.Y + rowRect.H/2})
			h.tester.Frame()
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()

			if _, ok := h.tester.Find("置顶会话「" + s.Title + "」"); !ok {
				t.Fatalf("悬停会话行应浮出置顶按钮，画面上是 %q", h.tester.Texts())
			}
			if h.tester.HasText("刚刚") {
				t.Fatalf("reduceMotion=%s 悬停会话行显示三按钮时，行尾时间「刚刚」不应继续残留在按钮后方重叠，画面上是 %q", rm, h.tester.Texts())
			}
		})
	}
}

func TestRegressionSmokeToastTextActionDismissAndWarning(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()

	// 1. 两条不同 ID 但同标题的 Toast：关闭后一条不应把前一条藏起来再原地弹回，且各自保留完整文本操作钮。
	act1, act2 := false, false
	h.app.PushToast(ui.Toast{
		ID:       "exp-1",
		Title:    "已导出",
		Action:   "在 Finder 中显示",
		OnAction: func() { act1 = true },
	})
	h.app.PushToast(ui.Toast{
		ID:       "exp-2",
		Title:    "已导出",
		Action:   "查看明细",
		OnAction: func() { act2 = true },
	})
	// 2. error Toast 不强行注入会关闭设置页的「排查」/「+」按钮。
	h.app.PushToast(ui.Toast{
		Title: "连接网关失败",
		Type:  "error",
	})
	h.tester.Frame()
	h.tester.Advance(16 * time.Millisecond)
	h.tester.Frame()

	if !h.tester.HasText("在 Finder 中显示") {
		t.Fatalf("Toast 应保留清晰可读的文本动作按钮「在 Finder 中显示」，实际=%q", h.tester.Texts())
	}
	if !h.tester.HasText("查看明细") {
		t.Fatalf("不同 ID 的两条 Toast 均应独立可见，不应按标题隐藏其中一条，实际=%q", h.tester.Texts())
	}
	if h.tester.HasText("排查") {
		t.Fatalf("无自定义动作的 error Toast 不应强行注入「排查」按钮，实际=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find("排查"); ok {
		t.Fatalf("error Toast 不应强行注入隐藏标签为「排查」的图标按钮")
	}

	if err := h.tester.Click("查看明细"); err != nil {
		t.Fatalf("点击第二条 Toast 动作按钮失败：%v", err)
	}
	h.tester.Frame()
	if !act2 || act1 {
		t.Fatalf("应仅触发第二条 Toast 的 OnAction：act1=%v act2=%v", act1, act2)
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("常规 Toast 操作不应误关设置弹窗")
	}

	// 3. 关闭第一条后两条都彻底关闭，不会原地弹回。
	if err := h.tester.Click("关闭提示"); err != nil {
		t.Fatalf("点击关闭提示失败：%v", err)
	}
	h.tester.Frame()
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("已导出") {
		t.Fatalf("所有「已导出」Toast 关闭后不应再弹回，实际=%q", h.tester.Texts())
	}
}

func TestRegressionSmokeReducedMotionInstantNo500msSpring(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"
	h.app.SidebarOpen = true
	h.app.Signals.Notify()
	h.settle()

	// 确认初始侧栏展开（存在「新对话」按钮）。
	if !h.tester.HasText("新对话") {
		t.Fatalf("初始侧栏应展开显示「新对话」，实际=%q", h.tester.Texts())
	}

	// 关闭侧栏后仅推 1 帧（16ms）：ReduceMotion=on 必须真正瞬切，不得退化为 500ms 弹簧仍停在展开态。
	h.app.SidebarOpen = false
	h.app.Signals.Notify()
	h.tester.Frame()
	h.tester.Advance(16 * time.Millisecond)
	h.tester.Frame()

	if _, ok := h.tester.Find("新对话"); ok {
		t.Fatal("ReduceMotion=on 关闭侧栏后应在首帧瞬切收起，不应走 500ms 默认弹簧残留可见")
	}
}

func TestRegressionSmokeDefaultsAndModelThinkingPreserved(t *testing.T) {
	def := state.DefaultPreferences()
	if got := def.ResolvedThinkingEffort(); got != "" {
		t.Fatalf("未设置 ThinkingEffort 时 thinkingEffort() 应返回空串以尊重模型默认档位，实际=%q", got)
	}
	if got := def.ResolvedProjectSortMode(); got != "created" {
		t.Fatalf("项目默认排序应与旧版一致为 created，实际=%q", got)
	}
	if def.DiffWrapEnabled() {
		t.Fatal("Git Diff 默认应保持队友基线不折行（false）")
	}

	// 带 IsDefault=true（medium）的模型在用户未手动设档时，应解析到 medium 而非被强压到 off。
	h := newHarness(t)
	h.app.Models = []state.ComposerModel{{
		Id:               "p/reasoner",
		Name:             "Reasoner",
		SupportsThinking: true,
		ThinkingOptions: []llm.ThinkingOption{
			{ID: llm.ThinkingOff},
			{ID: llm.ThinkingLow},
			{ID: llm.ThinkingMedium, IsDefault: true},
			{ID: llm.ThinkingHigh},
		},
	}}
	h.app.ModelIdx = 0
	model := h.app.CurrentComposerModel(0)
	gotEffort := llm.EffectiveThinking(chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu), model.SupportsThinking, model.ThinkingOptions)
	if gotEffort != llm.ThinkingMedium {
		t.Fatalf("未设全局思考偏好时 EffectiveThinking 应命中模型默认档位 medium，实际=%q", gotEffort)
	}

	// 宽屏对话固定 1120px，深色毛玻璃 WindowTint 保持 0.42 半透明通透度。
	h.app.Prefs.WideChat = true
	h.app.MainWindow().LastWinW = 1240
	if got := h.app.ChatMaxWidth(); math.Abs(float64(got-kit.ContentWideMaxWidth)) > 0.5 {
		t.Fatalf("宽屏对话最大宽应保持 %v，实际=%v", kit.ContentWideMaxWidth, got)
	}
	darkPal := theme.Compute(true, theme.AccentBlue, 0.6)
	wantAlpha := uint8(math.Round(0.76 * 255))
	if math.Abs(float64(int(darkPal.WindowTint.A)-int(wantAlpha))) > 2 {
		t.Fatalf("深色模式毛玻璃 WindowTint.A 应保持 0.76（~%d），实际=%d", wantAlpha, darkPal.WindowTint.A)
	}
}

// TestRegressionSmokeClickDoesNotLockListDrag 验证普通 0px 单击松手不会令侧栏项目/会话拖拽态永久卡死。
func TestRegressionSmokeClickDoesNotLockListDrag(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	p1 := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "ProjAlpha", []string{dir1})
	_ = sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "ProjBeta", []string{dir2})
	s1, err := h.store.CreateInProject(ctx, p1.ID, dir1)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.Append(ctx, s1.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: time.Now().UnixMilli()})
	_, _ = h.store.Rename(ctx, s1.ID, "项目内会话一")
	s2, err := h.store.CreateInProject(ctx, p1.ID, dir1)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.Append(ctx, s2.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi2"}}, Timestamp: time.Now().UnixMilli()})
	_, _ = h.store.Rename(ctx, s2.ID, "项目内会话二")
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.settle()

	// 普通原地单击项目内会话，松手帧不得残留 sessDrag.active。
	rowRect := findSidebarSessionRow(t, h, "项目内会话一")
	h.tester.ClickAt(ui.Point{X: rowRect.X + rowRect.W/2, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	if h.app.SessionList.SessDrag.Active {
		t.Fatalf("普通单击会话后 sessDrag.active 必须立刻清零，否则后续拖拽全部瘫痪：%#v", h.app.SessionList.SessDrag)
	}

	// 普通原地单击项目头，松手帧不得残留 projDrag.active。
	projRect, ok := h.tester.Find(p1.Name)
	if !ok {
		t.Fatalf("找不到项目行 %q", p1.Name)
	}
	h.tester.ClickAt(ui.Point{X: projRect.X + projRect.W/2, Y: projRect.Y + projRect.H/2})
	h.settle()
	if h.app.SessionList.ProjDrag.Active {
		t.Fatalf("普通单击项目后 projDrag.active 必须立刻清零，否则后续项目拖拽瘫痪：%#v", h.app.SessionList.ProjDrag)
	}
}

// TestRegressionSmokeModelResendTruncatesAfterSeqBackfill 验证连接期确认切模型重发时，
// 即使确认瞬间 user.seq 仍为 -1，待旧轮回填 seq 后仍会真正截断 SQLite，不产生重复用户消息。
func TestRegressionSmokeModelResendTruncatesAfterSeqBackfill(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Frame()
	if len(h.app.Models) < 2 {
		t.Fatalf("testGateway 应至少提供 2 个模型，实际=%d", len(h.app.Models))
	}
	targetModelID := h.app.Models[0].Id
	h.app.ModelIdx = 1
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, s.ID, llm.Message{
		Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "重试前的提问"}},
	}); err != nil {
		t.Fatal(err)
	}
	initialRecs, err := h.store.Records(ctx, s.ID)
	if err != nil || len(initialRecs) != 1 {
		t.Fatalf("预写用户消息失败：recs=%d err=%v", len(initialRecs), err)
	}
	seq := initialRecs[0].Seq
	view := &state.SessionView{Id: s.ID, ViewKey: s.ID}
	h.app.Views[s.ID] = view
	userMsg := &state.ChatMessage{Id: 101, Mine: true, Seq: -1, Text: "重试前的提问"}
	view.Messages = []*state.ChatMessage{userMsg}
	h.app.CurrentID = s.ID

	// 模拟连接期间用户确认切模型：此时 user.seq 尚未回填（为 -1），仅挂起 resend。
	canceled := false
	view.Cancel = func() { canceled = true }
	h.app.MainWindow().Confirms.ModelSwitch = &state.ModelSwitchConfirmState{SessionID: s.ID, ModelID: targetModelID, ModelIdx: 0}
	chatmodelmenu.ConfirmModelSwitchAndResend(&h.app.App, &h.app.chat.modelmenu)
	if !canceled || view.PendingResend == nil || view.PendingResend.MsgID != 101 {
		t.Fatalf("确认切模型重发应取消旧轮并记录 msgID=101，got=%+v", view.PendingResend)
	}

	// 模拟旧轮 SendTurn 返回时回填真实 seq，随后 finishReply 执行 executeModelResend。
	userMsg.Seq = seq
	view.Cancel = nil
	req := view.PendingResend
	view.PendingResend = nil
	h.app.turns.ExecuteModelResend(view, req)
	h.applyUntil("切模型重发完成截断并发出新轮", func() bool {
		return !view.Truncating && view.Cancel != nil
	})
	h.model.next <- "新模型回答"
	close(h.model.next)
	h.applyUntil("新轮回复完成", func() bool { return view.Cancel == nil })

	recs, err := h.store.Records(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	userCount := 0
	for _, r := range recs {
		if r.Message.Role == llm.RoleUser {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("切模型原位重发后 SQLite 中用户消息应恰有 1 条（不重复落库），实际=%d", userCount)
	}
}

// TestRegressionSmokeSidebarThreadHoverCardAndSticky 覆盖迁移收尾的三项真渲染布局回归：
// 1. 后续会话与父行等宽，L 形连线完整落在高亮块内部；
// 2. 暗色模式下悬停卡在行右侧弹出、不与行重叠且不出界；
// 3. 项目标题行在各自项目组内吸顶，滚过上一组时被下一组项目标题顶走。
func TestRegressionSmokeSidebarThreadHoverCardAndSticky(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	now := time.Now().UnixMilli()

	// 1. 后续会话与父行等宽、L 形连线不画到高亮块外部。
	parent := seedTestSession(t, h, "父行宽度基线", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "p"}}, Timestamp: now - 6000},
		{
			Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "r"}}, StopReason: llm.StopDone,
			Usage: &llm.Usage{Input: 1000, Output: 500, CacheRead: 600}, Timestamp: now - 5000,
		},
	})
	child := session.Summary{
		ID: "smoke-child-1", Title: "子行高亮对齐", ForkedFrom: parent.ID, MessageCount: 2,
		CreatedAt: now - 4000, UpdatedAt: now - 3000,
	}
	h.app.Sessions = append(h.app.Sessions, child)
	h.app.Signals.Notify()
	h.settle()

	parentBtn, okP := h.tester.AccessByRole(ui.RoleButton, "父行宽度基线")
	childBtn, okC := h.tester.AccessByRole(ui.RoleButton, "子行高亮对齐")
	if !okP || !okC {
		t.Fatalf("找不到父/子会话行按钮：okP=%v okC=%v", okP, okC)
	}
	assertNear(t, "子行左边界应与父行一致（不再外缩进 14px）", childBtn.Bounds.X, parentBtn.Bounds.X)
	assertNear(t, "子行宽度应与父行一致", childBtn.Bounds.W, parentBtn.Bounds.W)

	// 2. 暗色模式下悬停卡在行右侧弹出、不与行重叠、不越过窗口边界。
	h.tester.MoveTo(ui.Point{X: parentBtn.Bounds.X + 24, Y: parentBtn.Bounds.Y + parentBtn.Bounds.H/2})
	h.tester.Advance(500 * time.Millisecond)
	h.tester.Frame()
	h.applyUntil("暗色悬停卡统计加载", func() bool {
		return h.app.SessionList.HoverCard.StatsCache[parent.ID].Loaded
	})
	summaryRect, okT := h.tester.Find("1 轮 · 1 步 · 1.5k tokens")
	if !okT {
		t.Fatalf("暗色模式下未渲染极简会话悬停卡，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("未定价") || h.tester.HasText("读缓存") || h.tester.HasText("主会话缓存命中") {
		t.Fatalf("极简悬停卡不应包含已移除的冗余报表字段，画面上是 %q", h.tester.Texts())
	}
	if summaryRect.X <= parentBtn.Bounds.X+parentBtn.Bounds.W {
		t.Fatalf("暗色悬停卡应位于会话行右侧不重叠：cardX=%.1f rowRight=%.1f", summaryRect.X, parentBtn.Bounds.X+parentBtn.Bounds.W)
	}
	h.tester.MoveTo(ui.Point{X: 900, Y: 300})
	h.settle()

	// 3. 项目名吸顶：两个项目各 20 条会话并展开分页，滚过项目 A 时项目 A 吸顶，继续滚过项目 A 后被项目 B 顶走。
	dA, dB := t.TempDir(), t.TempDir()
	pA := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "吸顶项目A", []string{dA})
	pB := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "吸顶项目B", []string{dB})
	h.app.SessionList.ShownByProject[pA.ID] = 25
	h.app.SessionList.ShownByProject[pB.ID] = 25
	for i := 0; i < 20; i++ {
		h.app.Sessions = append(h.app.Sessions,
			session.Summary{
				ID: fmt.Sprintf("sticky-a-%d", i), Title: fmt.Sprintf("A会话%d", i),
				ProjectID: pA.ID, CWD: dA, MessageCount: 2, CreatedAt: now - int64(i)*1000, UpdatedAt: now - int64(i)*1000,
			},
			session.Summary{
				ID: fmt.Sprintf("sticky-b-%d", i), Title: fmt.Sprintf("B会话%d", i),
				ProjectID: pB.ID, CWD: dB, MessageCount: 2, CreatedAt: now - int64(40+i)*1000, UpdatedAt: now - int64(40+i)*1000,
			},
		)
	}
	h.app.Signals.Notify()
	h.settle()

	headA0, okA := h.tester.Find("吸顶项目A")
	headB0, okB := h.tester.Find("吸顶项目B")
	if !okA || !okB {
		t.Fatalf("找不到吸顶项目标题：okA=%v okB=%v", okA, okB)
	}
	// 向下滚动 220px（落在项目 A 中部）：项目 A 标题应吸顶不随内容滚出视口，项目 B 上移。
	h.app.SidebarScroll.ScrollTo(0, 220)
	h.tester.Frame()
	h.tester.Frame()
	headA1, okA1 := h.tester.Find("吸顶项目A")
	headB1, okB1 := h.tester.Find("吸顶项目B")
	if !okA1 || !okB1 {
		t.Fatalf("滚到项目 A 中部后项目标题应仍可见：okA1=%v okB1=%v", okA1, okB1)
	}
	if headA1.Y < headA0.Y-80 {
		t.Fatalf("滚过 220px 时项目 A 标题应吸顶而不是线性滚走：y0=%.1f y1=%.1f", headA0.Y, headA1.Y)
	}
	if headB1.Y >= headB0.Y {
		t.Fatalf("滚动后项目 B 应向上移动：y0=%.1f y1=%.1f", headB0.Y, headB1.Y)
	}
	// 继续滚过项目 A 全部会话（800px）：项目 B 标题顶上并吸顶。
	h.app.SidebarScroll.ScrollTo(0, 800)
	h.tester.Frame()
	h.tester.Frame()
	headB2, okB2 := h.tester.Find("吸顶项目B")
	if !okB2 {
		t.Fatal("滚过项目 A 后项目 B 标题应吸顶可见")
	}
	if headB2.Y > headA1.Y+2 {
		t.Fatalf("滚过项目 A 后项目 B 应顶替吸顶位：bY=%.1f aStickyY=%.1f", headB2.Y, headA1.Y)
	}
}
