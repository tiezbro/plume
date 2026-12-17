// popout_composer_parity_test.go 真渲染回归验证独立会话窗口复用完整主输入框与完整工具栏、多窗口浮层严格隔离、附件贴图、审批横幅与关窗清态。
package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func makeTinyTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func seedPopoutParityModels(a *app) {
	a.Models = []state.ComposerModel{
		{
			Id: "magpie/m1", ProviderID: "magpie", Provider: "Magpie",
			ModelID: "m1", Name: "Model Alpha", ContextTokens: 32_000,
			SupportsThinking: true,
		},
		{
			Id: "magpie/m2", ProviderID: "magpie", Provider: "Magpie",
			ModelID: "m2", Name: "Model Beta", ContextTokens: 64_000,
			SupportsThinking: true,
		},
	}
	a.ModelIdx = 0
}

func TestPopoutComposerFullToolbarAndNarrowDegradation(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	s, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "完整工具栏验证", TitleEdited: true, Model: "magpie/m1", ThinkingEffort: string(llm.ThinkingLow),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	h.app.Sessions = []session.Summary{s}
	h.app.Views[s.ID] = &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "你好", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, Text: "收到", Done: true, ModelID: "magpie/m1", Usage: &llm.Usage{Input: 4000, Output: 1000, Total: 5000}, CreatedAt: now, FinishedAt: now},
		},
	}
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.SessionWindows[s.ID]
	if sw == nil {
		t.Fatal("应已创建独立会话窗")
	}

	m := locales.In("zh-Hans")
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	// 1. 780px 正常宽度下完整渲染极简底部工具栏控件，不再出现旧版「0 字」和已移除的「计划」按钮。
	if swTester.HasText(m.WindowCharCount(0)) {
		t.Fatalf("独立窗切换为完整工具栏后不应再渲染旧版字数统计 %q，texts=%v", m.WindowCharCount(0), swTester.Texts())
	}
	for _, wantLabel := range []string{
		m.AppAttachDialogTitle(),
		m.ChatContextUsageLabel(),
		"Model Alpha",
		m.CommonSend(),
	} {
		if _, ok := swTester.Find(wantLabel); !ok && !swTester.HasText(wantLabel) {
			t.Fatalf("独立会话窗应渲染完整工具栏控件 %q，实际文本=%v", wantLabel, swTester.Texts())
		}
	}
	if _, ok := swTester.Find(m.PlanChipLabel()); ok {
		t.Fatalf("极简输入框底栏已移除「计划」按钮，独立会话窗不应再渲染 %q", m.PlanChipLabel())
	}
	if _, ok := swTester.Find(m.SkinStudioTitle()); ok {
		t.Fatalf("换肤工坊入口已迁至左侧活动栏，输入框工具栏不应再渲染 %q", m.SkinStudioTitle())
	}

	// 2. 460px 最小窗口宽度下自动分级退让，发送按钮必须完整留在输入框卡片内不溢出。
	narrow := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 460, 640)
	narrow.SetPreferences(ui.Preferences{ReduceMotion: true})
	narrow.Frame()
	sendEl, ok := narrow.Find(m.CommonSend())
	if !ok {
		t.Fatalf("460px 窄独立窗中发送按钮必须保持可见，texts=%v", narrow.Texts())
	}
	if sendEl.W <= 0 || sendEl.X+sendEl.W > 460 {
		t.Fatalf("460px 窄独立窗中发送按钮溢出视口：bounds=%+v", sendEl)
	}
}

func TestPopoutComposerPopoversIsolatedFromMainWindow(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	sA, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "主窗会话", TitleEdited: true, Model: "magpie/m1", ThinkingEffort: string(llm.ThinkingLow),
	})
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		Title: "独立窗会话", TitleEdited: true, Model: "magpie/m1", ThinkingEffort: string(llm.ThinkingLow),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{sB, sA}
	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("加载 sA", func() bool { return h.app.Views[sA.ID] != nil && !h.app.Views[sA.ID].Loading })

	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sB.ID)
	h.applyUntil("加载 sB", func() bool { return h.app.Views[sB.ID] != nil && !h.app.Views[sB.ID].Loading })
	sw := h.app.SessionWindows[sB.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()
	h.tester.Frame()

	m := locales.In("zh-Hans")

	// 1. 独立窗点开模型菜单：菜单仅在独立窗渲染，主窗不得串弹；切换为 Model Beta 后仅更新 sB，不改动 sA。
	if err := swTester.Click("Model Alpha"); err != nil {
		t.Fatalf("独立窗点击模型触发器失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText("Model Beta") {
		t.Fatalf("独立窗模型菜单应展示 Model Beta，texts=%v", swTester.Texts())
	}
	if h.tester.HasText("Model Beta") {
		t.Fatalf("独立窗展开模型菜单时主窗不得同步串弹该菜单，main texts=%v", h.tester.Texts())
	}
	if err := swTester.Click("Model Beta"); err != nil {
		t.Fatalf("独立窗选择 Model Beta 失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	gotB, _ := chatmodelmenu.ModelForPane(&h.app.App, &h.app.chat.modelmenu, sw.Pane)
	gotA, _ := chatmodelmenu.ModelForPane(&h.app.App, &h.app.chat.modelmenu, h.app.ActivePane())
	if gotB.Id != "magpie/m2" || gotA.Id != "magpie/m1" {
		t.Fatalf("独立窗切模型应只影响 sB：sB=%q sA=%q", gotB.Id, gotA.Id)
	}

	// 2. 独立窗点开推理强度菜单与权限菜单：均仅在独立窗渲染，主窗无对应弹层。
	if err := swTester.Click(m.EffortTriggerTooltip(m.SettingsThinkingLow())); err != nil {
		t.Fatalf("独立窗点击推理强度按钮失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.EffortFaster()) || !swTester.HasText(m.EffortSmarter()) {
		t.Fatalf("独立窗应弹出推理强度面板，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.EffortFaster()) || h.tester.HasText(m.EffortSmarter()) {
		t.Fatalf("独立窗展开推理强度时主窗不得串弹，main texts=%v", h.tester.Texts())
	}

	permLabel := m.PermTriggerLabel(m.SettingsPermissionAuto())
	if err := swTester.Click(permLabel); err != nil {
		t.Fatalf("独立窗点击权限按钮失败：%v", err)
	}
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.SettingsPermissionFull()) || !swTester.HasText(m.PermAskDetail()) {
		t.Fatalf("独立窗应弹出权限菜单，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.SettingsPermissionFull()) || h.tester.HasText(m.PermAskDetail()) {
		t.Fatalf("独立窗展开权限菜单时主窗不得串弹，main texts=%v", h.tester.Texts())
	}
	sw.EnsureScope(&h.app.App).CloseTransientPopovers()
	h.app.MainWindow().CloseTransientPopovers()

	// 3. 独立窗通过命令切换 Plan 模式仅作用于 sB，不开启 sA。
	h.app.chat.composer.SubmitPopoutComposer(sB.ID, "/plan", false, nil)
	h.app.AgentRuntime.Workflow.EnsureInit()
	if !h.app.AgentRuntime.Workflow.PlanModeBySess[sB.ID] || h.app.AgentRuntime.Workflow.PlanModeBySess[sA.ID] {
		t.Fatalf("独立窗 Plan 模式应按会话隔离：sB=%v sA=%v",
			h.app.AgentRuntime.Workflow.PlanModeBySess[sB.ID], h.app.AgentRuntime.Workflow.PlanModeBySess[sA.ID])
	}

	// 4. 独立窗输入 / 触发自动补全弹层，仅出现在独立窗而不串入主窗。
	if err := swTester.Focus(m.ChatComposerLabel()); err != nil {
		t.Fatalf("聚焦独立窗输入框失败：%v", err)
	}
	swTester.Frame()
	typeComposerRunes(swTester, "/")
	swTester.Frame()
	h.tester.Frame()
	if !swTester.HasText(m.AcGroupCommands()) {
		t.Fatalf("独立窗键入 / 应弹出斜杠命令补全，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.AcGroupCommands()) {
		t.Fatalf("独立窗自动补全不得串弹到主窗，main texts=%v", h.tester.Texts())
	}
}

func TestPopoutComposerAttachmentsPasteApprovalAndCloseCleanup(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	seedPopoutParityModels(h.app)

	ctx := context.Background()
	sA, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{sB, sA}
	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("加载 sA", func() bool { return h.app.Views[sA.ID] != nil && !h.app.Views[sA.ID].Loading })
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, sB.ID)
	h.applyUntil("加载 sB", func() bool { return h.app.Views[sB.ID] != nil && !h.app.Views[sB.ID].Loading })
	sw := h.app.SessionWindows[sB.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	// 1. 定向挂载文件附件与剪贴板贴图均只落入独立窗，不污染主窗。
	tmpFile := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(tmpFile, []byte("hello popout"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.sessions.AttachFilePathsFor(sw.Pane, []string{tmpFile})
	h.app.Host.ReadClipboardImage = func() []byte { return makeTinyTestPNG(t) }
	if !h.app.sessions.TryPasteClipboardImageFor(sw.Pane) {
		t.Fatal("独立窗粘贴剪贴板图片应返回 true")
	}
	if len(sw.Pane.Composer.Attachments) != 2 || len(h.app.Composer.Attachments) != 0 {
		t.Fatalf("附件应仅挂到独立窗：popout=%d main=%d", len(sw.Pane.Composer.Attachments), len(h.app.Composer.Attachments))
	}
	// 固定图片加载态，避免后台落盘速度影响回车和排队快捷键的验证。
	composer := sw.Pane.EnsureComposer()
	composer.Attachments[1].Loading = true
	if err := swTester.Focus(locales.ChatComposerLabel()); err != nil {
		t.Fatal(err)
	}
	swTester.Frame()
	typeComposerRunes(swTester, "图片说明")
	swTester.Frame()
	before := composer.Input
	for _, mods := range []ui.Modifiers{0, ui.Cmd} {
		swTester.Key(mods, ui.KeyEnter)
		swTester.Frame()
		view := h.app.Views[sB.ID]
		if len(view.Messages) != 0 || len(view.Queue) != 0 || composer.Input != before || len(composer.Attachments) != 2 {
			t.Fatalf("图片加载时按回车不得发出残缺消息或清稿，mods=%v input=%q", mods, composer.Input)
		}
	}
	composer.Attachments[1].Loading = false

	// 2. 审批横幅：独立窗展示本会话待审批卡，不展示无关会话审批。
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Req:       agent.ApprovalRequest{ID: "apr-other", SessionID: sA.ID, ToolName: "bash", Title: "主窗命令"},
			RespCh:    make(chan agent.ApprovalDecision, 1),
			ExpiresAt: time.Now().Add(time.Minute),
		},
	}
	h.notifyAll()
	swTester.Frame()
	if strings.Contains(strings.Join(swTester.Texts(), "\n"), "主窗命令") {
		t.Fatalf("独立窗不应展示无关会话审批横幅，texts=%v", swTester.Texts())
	}
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req:       agent.ApprovalRequest{ID: "apr-popout", SessionID: sB.ID, ToolName: "bash", Title: "独立窗执行命令"},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: time.Now().Add(time.Minute),
	})
	h.notifyAll()
	swTester.Frame()
	if !swTester.HasText("独立窗执行命令") {
		t.Fatalf("独立窗应展示归属本会话的审批卡，texts=%v", swTester.Texts())
	}

	// 3. 展开模型菜单与完全访问确认框期间关闭独立窗，必须清理独立窗作用域避免泄漏与锁死主窗。
	swWin := sw.EnsureScope(&h.app.App)
	swPS := swWin.EnsurePane(sw.Pane)
	swPS.ModelMenu.Open = true
	swPS.SyncModelMenuSignals()
	swWin.SetAnchorPane(sw.Pane)
	swWin.Confirms.FullAccess = true
	swWin.SetConfirmTarget(sw.Pane.ID, sB.ID)
	swWin.SyncConfirmDialogSignals()
	h.notifyAll()
	swTester.Frame()
	h.tester.Frame()
	m := locales.In("zh-Hans")
	if !swTester.HasText(m.PermFullConfirmTitle()) {
		t.Fatalf("独立窗触发的完全访问确认框应在独立窗内弹出，texts=%v", swTester.Texts())
	}
	if h.tester.HasText(m.PermFullConfirmTitle()) {
		t.Fatalf("独立窗触发的完全访问确认框不得同时渲染在主窗，main texts=%v", h.tester.Texts())
	}
	deskwin.CloseSessionWindow(&h.app.App, sB.ID)
	if h.app.Window(swWin.WindowID) != nil || swPS.ModelMenu.Open || swWin.AnchorPaneID != "" || swWin.Confirms.FullAccess || swWin.Confirms.TargetPaneID != "" {
		t.Fatalf("关闭独立窗应清空归属该窗的弹层与确认框态：winAlive=%v model=%v anchor=%q full=%v target=%q",
			h.app.Window(swWin.WindowID) != nil, swPS.ModelMenu.Open, swWin.AnchorPaneID, swWin.Confirms.FullAccess, swWin.Confirms.TargetPaneID)
	}
}
