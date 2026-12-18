package shell

import (
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/ui/molecules/overlay"
)

func assertNear(t *testing.T, name string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1.5 {
		t.Fatalf("%s = %.2f, want %.2f (±1.5)", name, got, want)
	}
}

func TestPopoverComposerAnchoringAndNoOverlap(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	// 准备 Git 仓库项目与收紧配置，顺带验证项目选择、分支切换与权限菜单。
	repo := initTempGitRepo(t)
	runTempGit(t, repo, "branch", "feature-pop")
	if err := os.MkdirAll(filepath.Join(repo, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".plume", "config.json"), []byte(`{"permissionMode":"ask"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, repo)
	h.applyUntil("项目配置与 Git 状态就绪", func() bool {
		cwd := h.app.CurrentSessionCWD()
		_, cfgOK := h.app.ProjectCfgFor(cwd)
		st, gitOK := h.app.GitStatusFor(cwd)
		return cfgOK && gitOK && st.IsRepo
	})

	// 种子一条带用量统计的会话，让上下文圆环按钮出现。
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "弹层几何校验", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查弹层位置"}}, Timestamp: now - 2000},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "好的"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 1000,
			Usage:      &llm.Usage{Input: 2400, Output: 600, CacheRead: 1200, Total: 4200},
		},
	})
	h.app.sessions.OpenSession(s.ID)
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0) // company/a 带 400K 上下文窗口，使上下文圆环按钮显示
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, s.ID, h.app.Projects[0].ID)
	h.applyUntil("会话与项目配置加载完成", func() bool {
		v := h.app.Views[s.ID]
		eff, tightened, _ := sidebarproj.EffectivePermission(&h.app.App)
		cwd := h.app.CurrentSessionCWD()
		_, cfgOK := h.app.ProjectCfgFor(cwd)
		st, gitOK := h.app.GitStatusFor(cwd)
		return v != nil && !v.Loading && len(v.Messages) == 2 &&
			cfgOK && tightened && eff == "ask" &&
			gitOK && st.IsRepo
	})
	h.settle()

	// 1. 权限菜单（即使包含项目收紧横幅导致高度变高，也必须紧贴触发按钮上方 8px、右对齐且零遮挡）。
	permBtn, ok := h.tester.Find("权限模式：请求批准")
	if !ok {
		t.Fatalf("找不到权限模式触发按钮，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("权限模式：请求批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	permCard, ok := h.tester.Find("选择权限模式")
	if !ok {
		t.Fatal("点击权限按钮后未弹出权限菜单")
	}
	assertNear(t, "权限菜单宽度", permCard.W, overlay.PopoverWidthWide)
	assertNear(t, "权限菜单右对齐触发器", permCard.X+permCard.W, permBtn.X+permBtn.W)
	assertNear(t, "权限菜单底边与触发器顶边间距", permCard.Y+permCard.H, permBtn.Y-overlay.PopoverGap)

	// 再点一次触发按钮应直接关闭，不能被 PressedOutside 抢关后又重新打开。
	if err := h.tester.Click("权限模式：请求批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.ActivePaneScope().PermOpen {
		t.Fatal("再次点击权限触发按钮应关闭权限菜单")
	}

	// 2. 极简单层输入框已移除顶部工作区条（不再显示项目签与分支签）。
	if _, ok := h.tester.Find("项目：" + filepath.Base(repo)); ok {
		t.Fatal("极简输入框不应再渲染顶部项目签")
	}
	if _, ok := h.tester.Find("Git 分支：main"); ok {
		t.Fatal("极简输入框不应再渲染顶部 Git 分支签")
	}

	// 3. 推理强度（思考档位）弹层。
	thinkBtn, ok := h.tester.Find("推理强度：关")
	if !ok {
		t.Fatalf("找不到推理强度按钮，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("推理强度：关"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	thinkCard, ok := h.tester.Find("推理强度")
	if !ok {
		t.Fatal("未弹出推理强度弹层")
	}
	assertNear(t, "推理强度弹层宽度", thinkCard.W, overlay.PopoverWidthDefault)
	assertNear(t, "推理强度底边与触发器顶边间距", thinkCard.Y+thinkCard.H, thinkBtn.Y-overlay.PopoverGap)

	// 5. 上下文用量弹层。
	ctxBtn, ok := h.tester.Find("上下文用量")
	if !ok {
		t.Fatal("找不到上下文用量按钮")
	}
	if err := h.tester.Click("上下文用量"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	ctxCard, ok := h.tester.Find("上下文窗口用量")
	if !ok {
		t.Fatal("未弹出上下文窗口用量弹层")
	}
	assertNear(t, "上下文弹层宽度", ctxCard.W, overlay.PopoverWidthPanel)
	assertNear(t, "上下文弹层底边与触发器顶边间距", ctxCard.Y+ctxCard.H, ctxBtn.Y-overlay.PopoverGap)

	// 6. 模型菜单：输入框向上弹出（底边距 28px 高的模型按钮顶边 8px；模型按钮与权限按钮同处底栏同行）。
	modelText, ok := h.tester.Find(testGateway.Models[0].Name)
	if !ok {
		t.Fatalf("找不到模型触发按钮，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click(testGateway.Models[0].Name); err != nil {
		t.Fatal(err)
	}
	h.settle()
	modelCard, ok := h.tester.Find("选择模型")
	if !ok {
		t.Fatal("点击模型按钮后未弹出模型菜单")
	}
	assertNear(t, "模型菜单宽度", modelCard.W, overlay.PopoverWidthWide)
	assertNear(t, "模型菜单底边与模型按钮顶边间距", modelCard.Y+modelCard.H, permBtn.Y-overlay.PopoverGap)
	if modelCard.Y+modelCard.H >= modelText.Y {
		t.Fatalf("模型菜单不应遮挡模型按钮文字：card=%v text=%v", modelCard, modelText)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
}

func TestPopoverRailSidebarAndPointAnchors(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projDir := filepath.Join(t.TempDir(), "side-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, projDir)

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "侧栏弹层会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "hello"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.settle()

	// 1. 侧栏左下角底栏通知按钮：点击弹出通知菜单且停在按钮上方，不越出窗口边界。
	notifyBtn, ok := h.tester.Find("通知")
	if !ok {
		t.Fatal("找不到侧栏底栏通知按钮")
	}
	if err := h.tester.Click("通知"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	notifyCard, ok := h.tester.Find("暂无待查看通知")
	if !ok {
		t.Fatal("点击底栏通知按钮后未弹出通知菜单")
	}
	if notifyCard.Y+notifyCard.H > notifyBtn.Y+1 {
		t.Fatalf("底栏通知菜单应位于按钮上方：card=%v btn=%v", notifyCard, notifyBtn)
	}
	if notifyCard.Y < overlay.PopoverEdgeMargin-1 || notifyCard.Y+notifyCard.H > 760-overlay.PopoverEdgeMargin+1 {
		t.Fatalf("通知菜单越出窗口上下边界：card=%v", notifyCard)
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 2. 顶行标题右侧「⋯」会话菜单：贴在 28×28 按钮下方 8px、左缘对齐。
	titleBtn, ok := h.tester.Find("会话操作")
	if !ok {
		t.Fatal("找不到顶行会话操作按钮")
	}
	assertNear(t, "顶行会话操作按钮宽度", titleBtn.W, 28)
	assertNear(t, "顶行会话操作按钮高度", titleBtn.H, 28)
	if err := h.tester.Click("会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	titleMenu, ok := h.tester.Find("会话选项")
	if !ok {
		t.Fatal("点击顶行会话操作按钮未弹出会话菜单")
	}
	assertNear(t, "顶行会话菜单宽度", titleMenu.W, overlay.PopoverWidthCompact)
	assertNear(t, "顶行会话菜单左对齐操作按钮", titleMenu.X, titleBtn.X)
	assertNear(t, "顶行会话菜单顶边距按钮底边间距", titleMenu.Y, titleBtn.Y+titleBtn.H+overlay.PopoverGap)
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 3. 侧栏会话行「⋯」菜单：贴在「⋯」按钮右侧 8px。
	rowRect := findSidebarSessionRow(t, h, "侧栏弹层会话")
	h.tester.MoveTo(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	moreBtn, ok := h.tester.Find("「侧栏弹层会话」的会话操作")
	if !ok {
		t.Fatal("悬停会话行后找不到「⋯」按钮")
	}
	if err := h.tester.Click("「侧栏弹层会话」的会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	sideMenu, ok := h.tester.Find("会话选项")
	if !ok {
		t.Fatal("点击「⋯」后未弹出会话菜单")
	}
	assertNear(t, "侧栏会话菜单宽度", sideMenu.W, overlay.PopoverWidthCompact)
	assertNear(t, "侧栏会话菜单贴在触发器右侧 8px", sideMenu.X, moreBtn.X+moreBtn.W+overlay.PopoverGap)

	// 4. 侧栏项目行「⋯」菜单：贴在「⋯」按钮右侧 8px，宽度 190px。
	projRow, ok := h.tester.Find("项目 side-proj")
	if !ok {
		t.Fatal("侧栏找不到项目行 side-proj")
	}
	h.tester.MoveTo(ui.Point{X: projRow.X + 24, Y: projRow.Y + projRow.H/2})
	h.settle()
	projMore, ok := h.tester.Find("「side-proj」的项目操作")
	if !ok {
		t.Fatal("悬停项目行后找不到「⋯」按钮")
	}
	if err := h.tester.Click("「side-proj」的项目操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	projMenu, ok := h.tester.Find("项目操作")
	if !ok {
		t.Fatal("点击项目「⋯」未弹出项目操作菜单")
	}
	assertNear(t, "项目操作菜单宽度", projMenu.W, overlay.PopoverWidthCompact)
	assertNear(t, "项目操作菜单贴在触发器右侧 8px", projMenu.X, projMore.X+projMore.W+overlay.PopoverGap)

	// 5. 收起侧栏使锚点元素消失时，项目操作菜单应自动关闭而不是跳去左上角。
	h.app.SidebarOpen = false
	h.notifyAll()
	h.tester.Frame() // 触发收起动画
	h.settle()       // 推进时钟直至侧栏完全收起
	if h.app.Workspace.ProjectMenu != nil {
		t.Fatal("锚点元素随侧栏收起消失后，浮层应自动关闭")
	}
	if _, still := h.tester.Find("项目操作"); still {
		t.Fatal("锚点消失后不应残留浮层")
	}

	// 6. 窗口底部的右键点锚点应自动向上翻，完整落在窗口内。
	sidebarsess.OpenSessionMenuAtPoint(&h.app.App, s.ID, ui.Point{X: 160, Y: 740})
	h.tester.Frame() // 启动入场动画
	h.settle()       // 等入场动画落定
	ctxMenu, ok := h.tester.Find("会话选项")
	if !ok {
		t.Fatal("右键点锚点未弹出会话菜单")
	}
	if ctxMenu.Y < overlay.PopoverEdgeMargin-1 || ctxMenu.Y+ctxMenu.H > 760-overlay.PopoverEdgeMargin+1 {
		t.Fatalf("窗口底部右键菜单应完整落在窗口内：menu=%v", ctxMenu)
	}
	if ctxMenu.Y+ctxMenu.H > 740+1 {
		t.Fatalf("窗口底部右键菜单应向上翻至指针上方：menu=%v", ctxMenu)
	}
}

func TestPopoverFlipAndColumnBounds(t *testing.T) {
	// 1. 顶部空间不足时，首选 popoverTop 的弹层应自动翻到触发器下方 8px。
	open := ui.NewSignal(true)
	var anchor ui.Element
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16, 40)).Children(func() {
			ui.ButtonBase().Key("top-trigger").Style(s.Width(100), s.Height(28)).Label("顶部按钮").Ref(&anchor)
		})
		ui.Show(open, func() {
			overlay.Popover(overlay.PopoverSpec{
				Key:       "flip-test",
				Anchor:    anchor,
				Placement: overlay.PlacementTop,
				Align:     overlay.AlignStart,
				Width:     overlay.PopoverWidthDefault,
				Label:     func() string { return "自动翻边测试" },
				OnClose:   func() { open.Set(false) },
				Body: func(_ ui.Element) {
					ui.Box().Style(s.Width(s.Fill), s.Height(140))
				},
			})
		})
	}, 480, 360)
	tt.Frame()
	tt.Frame()
	triggerRect, ok := tt.Find("顶部按钮")
	if !ok {
		t.Fatal("找不到顶部按钮")
	}
	cardRect, ok := tt.Find("自动翻边测试")
	if !ok {
		t.Fatal("找不到自动翻边测试弹层")
	}
	assertNear(t, "顶部空间不足时应翻到按钮下方 8px", cardRect.Y, triggerRect.Y+triggerRect.H+overlay.PopoverGap)

	// 2. 右侧边面板打开时，输入框弹层应受主对话列边界约束，不溢进右侧面板。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, magpie.Gateway{
		Connected: true,
		BaseURL:   "http://127.0.0.1:1",
		APIKey:    "k",
		Models: []magpie.Model{
			{ID: "anthropic/claude-sonnet-4-6", Name: "Sonnet 4.6", Context: 200_000},
			{ID: "openai/gpt-5", Name: "GPT-5", Context: 200_000},
			{ID: "google/gemini-2.5-pro", Name: "Gemini 2.5 Pro", Context: 1_000_000},
			{ID: "anthropic/claude-opus-4-6", Name: "Opus 4.6", Context: 200_000},
			{ID: "openai/gpt-5-mini", Name: "GPT-5 Mini", Context: 200_000},
			{ID: "deepseek/deepseek-r1", Name: "DeepSeek R1", Context: 128_000},
			{ID: "anthropic/claude-haiku-4-5", Name: "Haiku 4.5", Context: 200_000},
			{ID: "openai/o3", Name: "o3", Context: 200_000},
		},
		DefaultModel: "anthropic/claude-sonnet-4-6",
	})
	if err := h.tester.Click("打开面板"); err != nil {
		t.Fatal(err)
	}
	h.settle()

	// 找到聊天列与右侧面板分界，然后打开宽度 380px 的模型菜单。
	if _, ok := h.tester.Find("收起面板"); !ok {
		t.Fatal("右侧面板应已打开")
	}
	if err := h.tester.Click("Sonnet 4.6"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	modelCard, ok := h.tester.Find("选择模型")
	if !ok {
		t.Fatal("未弹出 380px 模型菜单")
	}
	// 1200 窗宽 - 420 默认面板宽 - 4 外边距 = 776，对话列右缘约为 776。
	// 模型菜单右缘不应越过对话列右缘进入右侧面板。
	if modelCard.X+modelCard.W > 776 {
		t.Fatalf("右侧面板展开时模型菜单不应跨进右侧面板：card=%v (right=%.1f)", modelCard, modelCard.X+modelCard.W)
	}
}

func TestSessionMoveSubmenuRightPlacementAndInteraction(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	projA := filepath.Join(t.TempDir(), "alpha-proj")
	projB := filepath.Join(t.TempDir(), "beta-proj")
	for _, dir := range []string{projA, projB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, dir)
	}
	pA := h.app.Projects[0]

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "移到项目子菜单测试", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.settle()

	// 1. 打开侧栏会话菜单，悬停「打开方式」后子菜单浮在右侧且不撑高父菜单。
	rowRect := findSidebarSessionRow(t, h, "移到项目子菜单测试")
	h.tester.RightClickAt(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()

	parentBefore, ok := h.tester.Find("会话选项")
	if !ok {
		t.Fatal("右键未弹出会话菜单")
	}
	openInRow, ok := h.tester.Find("打开方式")
	if !ok {
		t.Fatalf("会话菜单缺少「打开方式」项，画面上是 %q", h.tester.Texts())
	}
	if _, subEarly := h.tester.Find("新窗口"); subEarly {
		t.Fatal("未悬停或点击「打开方式」前不应弹出子菜单")
	}

	h.tester.MoveTo(ui.Point{X: openInRow.X + openInRow.W/2, Y: openInRow.Y + openInRow.H/2})
	h.settle()

	parentAfter, ok := h.tester.Find("会话选项")
	if !ok {
		t.Fatal("悬停「打开方式」后父菜单不应关闭")
	}
	assertNear(t, "子菜单右侧弹出不应改变父菜单高度", parentAfter.H, parentBefore.H)

	newWinRow, ok := h.tester.Find("新窗口")
	if !ok {
		t.Fatal("悬停「打开方式」后应在右侧弹出包含「新窗口」的子菜单")
	}
	// #013 Q6：取消历史 -5px 负偏置后，子菜单外框顶边自然对齐「打开方式」行（首行位于触发行 + 内边距 4 + 描边 1 = +5px）。
	assertNear(t, "子菜单外框顶边应自然对齐「打开方式」（首行偏置 PopoverMenuInset+1）", newWinRow.Y, openInRow.Y+5)

	// 2. 指针从「打开方式」经间隙移进子菜单（< 160ms）应保持打开。
	gapX := (parentAfter.X + parentAfter.W + newWinRow.X) / 2
	h.tester.MoveTo(ui.Point{X: gapX, Y: openInRow.Y + openInRow.H/2})
	h.tester.Advance(80 * time.Millisecond)
	if h.app.SessionList.Menu == nil || !h.app.SessionList.Menu.OpenInSubmenu {
		t.Fatal("在 160ms 宽限内穿过间隙时「打开方式」子菜单不应提前关闭")
	}
	h.tester.MoveTo(ui.Point{X: newWinRow.X + newWinRow.W/2, Y: newWinRow.Y + newWinRow.H/2})
	h.settle()
	if h.app.SessionList.Menu == nil || !h.app.SessionList.Menu.OpenInSubmenu {
		t.Fatal("指针进入「打开方式」子菜单后应保持打开")
	}

	// 3. 离开子菜单移回父菜单其他项，超过 160ms 后仅收起子菜单，父菜单保持打开。
	renameRow, ok := h.tester.Find("重命名")
	if !ok {
		t.Fatal("找不到「重命名」菜单项")
	}
	h.tester.MoveTo(ui.Point{X: renameRow.X + renameRow.W/2, Y: renameRow.Y + renameRow.H/2})
	h.tester.Advance(200 * time.Millisecond)
	h.settle()
	if h.app.SessionList.Menu == nil || h.app.SessionList.Menu.OpenInSubmenu {
		t.Fatal("离开子菜单超过 160ms 后应自动关闭「打开方式」子菜单且保留父菜单")
	}
	if _, still := h.tester.Find("新窗口"); still {
		t.Fatal("子菜单关闭后不应残留浮层")
	}

	// 4. 再次悬停打开子菜单，按一次 Escape 仅关子菜单，再按一次关父菜单。
	h.tester.MoveTo(ui.Point{X: openInRow.X + openInRow.W/2, Y: openInRow.Y + openInRow.H/2})
	h.settle()
	if h.app.SessionList.Menu == nil || !h.app.SessionList.Menu.OpenInSubmenu {
		t.Fatal("再次悬停「打开方式」应重新打开子菜单")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SessionList.Menu == nil || h.app.SessionList.Menu.OpenInSubmenu {
		t.Fatal("首次按 Escape 应关闭子菜单且保留父级会话菜单")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.SessionList.Menu != nil {
		t.Fatal("再次按 Escape 应关闭父级会话菜单")
	}

	// 5. 「项目」原地切换页：支持返回、选择项目、显示当前项目、以及「从 X 中移除」（不再有「无项目」）。
	h.tester.RightClickAt(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	projEntry, ok := h.tester.AccessByRole(ui.RoleMenuItem, "项目")
	if !ok {
		t.Fatalf("会话菜单缺少「项目」项，画面上是 %q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: projEntry.Bounds.X + projEntry.Bounds.W/2, Y: projEntry.Bounds.Y + projEntry.Bounds.H/2})
	h.settle()
	if h.tester.HasText("无项目") {
		t.Fatal("「项目」页不应再出现「无项目」项")
	}
	if !h.tester.HasText("返回") {
		t.Fatalf("「项目」页应显示「返回」项，画面上是 %q", h.tester.Texts())
	}
	projItem, ok := h.tester.AccessByRole(ui.RoleMenuItem, "alpha-proj")
	if !ok {
		t.Fatal("「项目」页中找不到 RoleMenuItem「alpha-proj」")
	}
	h.tester.ClickAt(ui.Point{X: projItem.Bounds.X + projItem.Bounds.W/2, Y: projItem.Bounds.Y + projItem.Bounds.H/2})
	h.applyUntil("会话已移到 alpha-proj", func() bool {
		cur, found := h.app.FindSession(s.ID)
		return found && cur.ProjectID == pA.ID
	})
	h.settle()
	if h.app.SessionList.Menu != nil {
		t.Fatal("选中目标项目后应关闭菜单")
	}

	// 再次进入「项目」页：当前项目置灰带提示，并出现「从 alpha-proj 中移除」。
	rowRect = findSidebarSessionRow(t, h, "移到项目子菜单测试")
	h.tester.RightClickAt(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	projEntry, ok = h.tester.AccessByRole(ui.RoleMenuItem, "项目")
	if !ok {
		t.Fatal("再次打开会话菜单找不到「项目」")
	}
	h.tester.ClickAt(ui.Point{X: projEntry.Bounds.X + projEntry.Bounds.W/2, Y: projEntry.Bounds.Y + projEntry.Bounds.H/2})
	h.settle()
	if !h.tester.HasText("当前项目") {
		t.Fatalf("已归属项目时应标出「当前项目」，画面上是 %q", h.tester.Texts())
	}
	removeItem, ok := h.tester.AccessByRole(ui.RoleMenuItem, "从 alpha-proj 中移除")
	if !ok {
		t.Fatalf("已归属项目时应显示「从 alpha-proj 中移除」，画面上是 %q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: removeItem.Bounds.X + removeItem.Bounds.W/2, Y: removeItem.Bounds.Y + removeItem.Bounds.H/2})
	h.applyUntil("会话已从 alpha-proj 移出", func() bool {
		cur, found := h.app.FindSession(s.ID)
		return found && cur.ProjectID == ""
	})
	h.settle()

	// 6. 靠近窗口右边缘时，「打开方式」子菜单应自动翻到父菜单左侧而不溢出窗口。
	sidebarsess.OpenSessionMenuAtPoint(&h.app.App, s.ID, ui.Point{X: 1120, Y: 200})
	h.tester.Frame()
	h.settle()
	openInRow, ok = h.tester.Find("打开方式")
	if !ok {
		t.Fatal("右侧菜单中找不到「打开方式」")
	}
	h.tester.MoveTo(ui.Point{X: openInRow.X + openInRow.W/2, Y: openInRow.Y + openInRow.H/2})
	h.settle()
	flippedNewWin, ok := h.tester.Find("新窗口")
	if !ok {
		t.Fatal("窗口右侧打开「打开方式」子菜单失败")
	}
	if flippedNewWin.X+flippedNewWin.W > openInRow.X {
		t.Fatalf("右侧空间不足时子菜单应翻到触发行左侧：sub=%v row=%v", flippedNewWin, openInRow)
	}
	if flippedNewWin.X < overlay.PopoverEdgeMargin-1 {
		t.Fatalf("翻到左侧后的子菜单不应越过窗口左边界：sub=%v", flippedNewWin)
	}
}

func TestPopoverCloseDoesNotFocusComposer(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	repo := initTempGitRepo(t)
	runTempGit(t, repo, "branch", "feature-focus")
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, repo)
	h.applyUntil("项目与 Git 状态就绪", func() bool {
		st, ok := h.app.GitStatusFor(h.app.CurrentSessionCWD())
		return ok && st.IsRepo
	})

	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "浮层关闭焦点回归", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查焦点"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, "")
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0)
	h.applyUntil("会话就绪", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && h.app.CurrentProject() == nil
	})
	h.settle()

	// 先点对话区空白使消息输入框失焦（附带正例校验 Focused("消息") 可被测出 true/false）。
	if !h.tester.Focused("消息") {
		t.Fatal("初始进入会话时消息输入框应处于聚焦态（正例校验）")
	}
	h.tester.ClickAt(ui.Point{X: 450, Y: 120})
	h.settle()
	if h.tester.Focused("消息") {
		t.Fatal("点击空白后消息输入框应失焦")
	}

	// 1. 权限菜单：点开 -> 再点一次关闭，不应聚焦消息输入框。
	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.app.ActivePaneScope().PermOpen {
		t.Fatal("点击权限按钮应打开权限菜单")
	}
	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.ActivePaneScope().PermOpen {
		t.Fatal("再次点击权限按钮应关闭权限菜单")
	}
	if h.tester.Focused("消息") {
		t.Fatal("再次点击权限按钮关闭菜单后不应聚焦消息输入框")
	}

	// 2. 打开权限菜单后点外部空白关闭、或选中权限项关闭，都不应聚焦消息输入框。
	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.tester.ClickAt(ui.Point{X: 450, Y: 120})
	h.settle()
	if h.app.ActivePaneScope().PermOpen {
		t.Fatal("点击外部空白应关闭权限菜单")
	}
	if h.tester.Focused("消息") {
		t.Fatal("点击外部关闭权限菜单后不应聚焦消息输入框")
	}

	if err := h.tester.Click("权限模式：帮我批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("请求批准"); err != nil {
		t.Fatalf("点击权限项「请求批准」失败：%v", err)
	}
	h.settle()
	if h.app.ActivePaneScope().PermOpen {
		t.Fatal("选中权限项后应关闭权限菜单")
	}
	if h.tester.Focused("消息") {
		t.Fatal("选中权限项关闭权限菜单后不应聚焦消息输入框")
	}

	// 3. 打开权限菜单后转点推理强度按钮，焦点不应被抢回消息输入框；再点一次推理强度按钮关闭也不应抢焦。
	if err := h.tester.Click("权限模式：请求批准"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("推理强度：关"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.ActivePaneScope().PermOpen || !h.app.ActivePaneScope().ThinkingOpen {
		t.Fatalf("转点推理强度应关闭权限菜单并打开推理强度菜单：perm=%v think=%v", h.app.ActivePaneScope().PermOpen, h.app.ActivePaneScope().ThinkingOpen)
	}
	if h.tester.Focused("消息") {
		t.Fatal("从权限菜单转点推理强度按钮后不应聚焦消息输入框")
	}
	if err := h.tester.Click("推理强度：关"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.app.ActivePaneScope().ThinkingOpen {
		t.Fatal("再次点击推理强度按钮应关闭菜单")
	}
	if h.tester.Focused("消息") {
		t.Fatal("再次点击推理强度按钮关闭菜单后不应聚焦消息输入框")
	}

	// 4. 模型菜单：点开 -> 按真实触发按钮坐标再点一次关闭（避免误点弹层内同名模型行），不应聚焦消息输入框。
	modelBtnRect := h.app.Composer.Panes.Primary.ModelBtnHandle.Bounds()
	if modelBtnRect.W <= 0 || modelBtnRect.H <= 0 {
		t.Fatalf("模型触发按钮未完成布局：%v", modelBtnRect)
	}
	clickModelTrigger := func() {
		h.tester.Press(modelBtnRect.Center(), 0)
		h.tester.Frame()
		h.tester.Release(modelBtnRect.Center())
		h.settle()
	}
	clickModelTrigger()
	if !h.app.ActivePaneScope().ModelMenu.Open {
		t.Fatal("点击模型按钮应打开模型菜单")
	}
	clickModelTrigger()
	if h.app.ActivePaneScope().ModelMenu.Open {
		t.Fatal("再次点击模型按钮应关闭模型菜单")
	}
	if h.tester.Focused("消息") {
		t.Fatal("再次点击模型按钮关闭模型菜单后不应聚焦消息输入框")
	}
}
