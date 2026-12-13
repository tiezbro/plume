// scopes_test.go 覆盖主窗双分屏窗格级隔离（模型菜单/补全/思考/权限互不抢锚点）以及三类窗口（主窗/独立会话窗/独立面板窗）独立浮层与关窗零残留。
package state

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
)

func TestSplitPanesIndependentModelMenuAndAutocompleteIsolation(t *testing.T) {
	a := &App{
		Models: []ComposerModel{
			{Id: "openai/gpt-5", Provider: "OpenAI", Name: "GPT-5"},
			{Id: "anthropic/claude-opus-4", Provider: "Anthropic", Name: "Claude Opus 4"},
		},
		Views: map[string]*SessionView{
			"s-left":  {Id: "s-left"},
			"s-right": {Id: "s-right"},
		},
	}
	a.CommitActiveSession("s-left")
	mgr := a.EnsurePanes()
	leftPane := mgr.Primary
	rightPane, ok := mgr.OpenSecondary("s-right")
	if !ok || leftPane == nil || rightPane == nil {
		t.Fatalf("开启双分屏失败: left=%v right=%v ok=%v", leftPane, rightPane, ok)
	}

	mainWin := a.MainWindow()
	leftScope := mainWin.EnsurePane(leftPane)
	rightScope := mainWin.EnsurePane(rightPane)
	if leftScope == rightScope {
		t.Fatal("左右分屏必须绑定不同的持久 PaneScope 实例")
	}
	// 再次 EnsurePane 必须返回同一持久实例，绝不重建丢失状态。
	if mainWin.EnsurePane(leftPane) != leftScope || mainWin.EnsurePane(rightPane) != rightScope {
		t.Fatal("EnsurePane 必须复用持久 PaneScope 实例")
	}

	leftSig := leftScope.PaneSignals()
	rightSig := rightScope.PaneSignals()

	// 左屏打开模型菜单并输入过滤词，右屏打开自动补全与思考档位弹层。
	leftScope.ModelMenu.Open = true
	leftScope.ModelMenu.Query = "opus"
	leftScope.SyncModelMenuSignals()

	rightPane.EnsureComposer().Ac.Open = true
	rightScope.ThinkingOpen = true
	rightScope.ModelMenu.Open = true
	rightScope.ModelMenu.Query = "gpt"
	rightScope.SyncSignals()

	if !leftSig.ModelMenuOpen.Peek() || leftSig.ModelMenuQuery.Peek() != "opus" {
		t.Fatalf("左屏模型菜单信号异常: open=%v query=%q", leftSig.ModelMenuOpen.Peek(), leftSig.ModelMenuQuery.Peek())
	}
	if !rightSig.ModelMenuOpen.Peek() || rightSig.ModelMenuQuery.Peek() != "gpt" || !rightSig.ThinkingOpen.Peek() {
		t.Fatalf("右屏弹层信号异常: modelOpen=%v query=%q thinking=%v", rightSig.ModelMenuOpen.Peek(), rightSig.ModelMenuQuery.Peek(), rightSig.ThinkingOpen.Peek())
	}
	if leftPane.EnsureComposer().Ac.Open || !rightPane.EnsureComposer().Ac.Open {
		t.Fatalf("左右屏自动补全应互不串扰: left=%v right=%v", leftPane.EnsureComposer().Ac.Open, rightPane.EnsureComposer().Ac.Open)
	}

	// 仅关闭左屏临时弹层时，右屏的模型菜单、补全与思考弹层必须完整保留。
	leftScope.CloseTransientPopovers()
	if leftScope.ModelMenu.Open || leftSig.ModelMenuOpen.Peek() {
		t.Fatal("关闭左屏弹层后左屏 ModelMenu 应为关闭")
	}
	if !rightScope.ModelMenu.Open || !rightSig.ModelMenuOpen.Peek() || !rightScope.ThinkingOpen || !rightPane.EnsureComposer().Ac.Open {
		t.Fatalf("关闭左屏弹层不得影响右屏: modelOpen=%v thinking=%v ac=%v", rightScope.ModelMenu.Open, rightScope.ThinkingOpen, rightPane.EnsureComposer().Ac.Open)
	}

	// 检查 Overlay Key 隔离：primary 保持基准 key，secondary 自动加窗格前缀。
	if got := leftScope.ScopedOverlayKey("model-menu"); got != "model-menu" {
		t.Fatalf("primary key 应保持 model-menu，got=%q", got)
	}
	if got := rightScope.ScopedOverlayKey("model-menu"); got != "pane:"+pane.SecondaryID+":model-menu" {
		t.Fatalf("secondary key 应隔离，got=%q", got)
	}
}

func TestThreeWindowScopesIndependentOverlaysAndZeroLeakDispose(t *testing.T) {
	a := &App{
		Views: map[string]*SessionView{
			"s-main":   {Id: "s-main"},
			"s-popout": {Id: "s-popout"},
		},
	}
	a.CommitActiveSession("s-main")

	mainWin := a.MainWindow()
	mainPane := mainWin.EnsurePane(a.PrimaryPane())

	// 1. 独立会话副窗与独立面板副窗对称调用 EnsureWindow。
	sw := &SessionPopoutWindow{SessionID: "s-popout"}
	swPane := sw.EnsurePane()
	sessWinID := SessionWindowID("s-popout")
	sessWin := sw.EnsureScope(a)
	sessPane := sessWin.EnsurePane(swPane)

	pw := &PanelPopoutWindow{Id: 7, OwnerSessionID: "s-main"}
	panelWinID := PanelWindowID(pw.Id)
	panelWin := pw.EnsureScope(a)

	if mainWin.WindowID != MainWindowID || mainWin.Popout {
		t.Fatalf("主窗作用域异常: %+v", mainWin)
	}
	if sessWin.WindowID != sessWinID || !sessWin.Popout || a.Window(sessWinID) != sessWin {
		t.Fatalf("独立会话窗作用域未对称登记: %+v", sessWin)
	}
	if panelWin.WindowID != panelWinID || !panelWin.Popout || a.Window(panelWinID) != panelWin {
		t.Fatalf("独立面板窗作用域未对称登记: %+v", panelWin)
	}

	// 初始化三窗各自独立的响应式信号集合，确认互为独立指针。
	mainSig := mainWin.OverlaySignals()
	sessSig := sessWin.OverlaySignals()
	panelSig := panelWin.OverlaySignals()
	if mainSig == sessSig || mainSig == panelSig || sessSig == panelSig {
		t.Fatal("三类窗口必须持有各自独立的 OverlayReactiveSignals 实例")
	}

	// 三窗各自打开独立浮层、确认框、Cmd+K 与灯箱。
	mainWin.CmdK.Open = true
	mainWin.NotifyOpen = true
	mainPane.ModelMenu.Open = true
	mainWin.Confirms.FullAccess = true
	mainWin.OpenImageLightbox("", []LightboxImage{{Title: "main.png", Path: "main.png"}}, 0)
	// 重新打开主窗临时弹层（OpenImageLightbox 内部会先清理本窗临时弹层）
	mainWin.NotifyOpen = true
	mainPane.ModelMenu.Open = true
	mainWin.SyncOverlaySignals()

	sessWin.CmdK.Open = true
	sessWin.Confirms.FullAccess = true
	sessPane.ModelMenu.Open = true
	sessPane.PermOpen = true
	swPane.EnsureComposer().Ac.Open = true
	sessWin.EnvCard.OverlayOpen = true
	sessWin.OpenImageLightbox(swPane.ID, []LightboxImage{{Title: "popout.png", Path: "popout.png"}}, 0)
	sessPane.ModelMenu.Open = true
	sessPane.PermOpen = true
	swPane.EnsureComposer().Ac.Open = true
	sessWin.EnvCard.OverlayOpen = true
	sessWin.SyncOverlaySignals()

	panelWin.OpenImageLightbox(panelWinID, []LightboxImage{{Title: "panel.png", Path: "panel.png"}}, 0)
	panelWin.Confirms.TerminalClose = &TerminalCloseConfirmState{Title: "term-1", Popout: pw}
	panelWin.ShiftHeld = true
	panelWin.SyncOverlaySignals()

	// 主窗按下 Escape / 关闭主窗临时弹层，绝不得关闭独立会话窗或独立面板窗的浮层与灯箱。
	mainWin.CloseTransientPopovers()
	if mainWin.NotifyOpen || mainPane.ModelMenu.Open {
		t.Fatalf("主窗 CloseTransientPopovers 应关闭主窗临时弹层: notify=%v model=%v", mainWin.NotifyOpen, mainPane.ModelMenu.Open)
	}
	if !sessPane.ModelMenu.Open || !sessPane.PermOpen || !swPane.EnsureComposer().Ac.Open || !sessWin.EnvCard.OverlayOpen {
		t.Fatalf("主窗 CloseTransientPopovers 不得跨窗误关独立会话窗弹层: model=%v perm=%v ac=%v env=%v",
			sessPane.ModelMenu.Open, sessPane.PermOpen, swPane.EnsureComposer().Ac.Open, sessWin.EnvCard.OverlayOpen)
	}
	if sessWin.Lightbox.Active == nil || panelWin.Lightbox.Active == nil {
		t.Fatal("主窗 CloseTransientPopovers 不得关闭副窗灯箱")
	}

	// 独立会话窗关闭本窗灯箱与临时弹层，不得影响主窗与独立面板窗。
	sessWin.CloseImageLightbox()
	sessWin.CloseTransientPopovers()
	if sessWin.Lightbox.Active != nil || sessPane.ModelMenu.Open || swPane.EnsureComposer().Ac.Open {
		t.Fatal("会话副窗关闭灯箱与临时弹层后本窗状态应清空")
	}
	if mainWin.Lightbox.Active == nil || !mainWin.CmdK.Open || !mainSig.CmdKOpen.Peek() {
		t.Fatal("会话副窗关闭动作不得影响主窗灯箱或 Cmd+K")
	}
	if panelWin.Lightbox.Active == nil || panelWin.Confirms.TerminalClose == nil || !panelWin.ShiftHeld {
		t.Fatal("会话副窗关闭动作不得影响独立面板窗状态")
	}

	// 独立面板窗与独立会话窗依次 DisposeWindow，验证零残留且不影响主窗。
	a.DisposeWindow(panelWinID)
	if a.Window(panelWinID) != nil {
		t.Fatal("DisposeWindow 后独立面板窗不应残留在窗口表中")
	}
	if panelWin.Lightbox.Active != nil || panelWin.Confirms.TerminalClose != nil || panelSig.TerminalCloseConfirm.Peek() != nil {
		t.Fatal("DisposeWindow 后独立面板窗确认框/灯箱与信号应彻底清空")
	}

	a.DisposeWindow(sessWinID)
	if a.Window(sessWinID) != nil {
		t.Fatal("DisposeWindow 后独立会话窗不应残留在窗口表中")
	}
	if sessWin.CmdK.Open || sessSig.CmdKOpen.Peek() || len(sessWin.panes) != 0 {
		t.Fatal("DisposeWindow 后独立会话窗 Cmd+K/窗格表与信号应彻底清空")
	}

	// DisposeWindow(MainWindowID) 必须保护主窗不被误删。
	a.DisposeWindow(MainWindowID)
	if a.Window(MainWindowID) != mainWin || mainWin.Lightbox.Active == nil {
		t.Fatal("主窗作用域不可被 DisposeWindow 销毁")
	}
}

func TestWindowScopeBindContextAndDomainBridgeCleanup(t *testing.T) {
	a := &App{}
	mainWin := a.MainWindow()
	popWin := a.EnsureWindow(SessionWindowID("s-bridge"), true)

	var mainCtx, popCtx *ui.Context
	ttMain := ui.NewTester(func() {
		mainCtx = ui.Current()
		mainWin.BindOverlaysDomainBridge()
	}, 400, 300)
	ttPop := ui.NewTester(func() {
		popCtx = ui.Current()
		popWin.BindOverlaysDomainBridge()
	}, 400, 300)
	ttMain.Frame()
	ttPop.Frame()

	if a.WindowForContext(mainCtx) != mainWin {
		t.Fatal("主窗 ui.Context 应映射到 MainWindow")
	}
	if a.WindowForContext(popCtx) != popWin {
		t.Fatal("副窗 ui.Context 应映射到独立 WindowScope")
	}

	ttPop.Close()
	if popWin.UICtx != nil || popWin.domainBridgeOwner != nil {
		t.Fatal("副窗卸载后应自动清理 UICtx 与 domainBridgeOwner")
	}
	if a.WindowForContext(mainCtx) != mainWin {
		t.Fatal("副窗卸载不得影响主窗上下文绑定")
	}
	ttMain.Close()
}

func TestSharedConfirmWindowOwnershipAndMainWindowRecovery(t *testing.T) {
	a := &App{}
	mainWin := a.MainWindow()
	popID := SessionWindowID("s-pop")
	popWin := a.EnsureWindow(popID, true)
	mainSig := mainWin.OverlaySignals()
	popSig := popWin.OverlaySignals()

	// 副窗打开 Rename 与 RevertModal：主窗不得认领，且主窗自身 FullAccess 仍独立可用。
	popWin.SetConfirmTarget(popID, "s-pop")
	a.SessionList.Rename = &SessionRenameState{SessionID: "s-pop", WindowID: popID, Draft: "x"}
	a.AgentRuntime.Workflow.RevertModal = &statewf.RevertWithFilesState{SessionID: "s-pop", WindowID: popID}
	mainWin.Confirms.FullAccess = true
	mainWin.SyncConfirmDialogSignals()
	popWin.SyncConfirmDialogSignals()

	if mainWin.HasSessionDialog() || !popWin.HasSessionDialog() {
		t.Fatalf("Rename 应仅归属副窗：main=%v pop=%v", mainWin.HasSessionDialog(), popWin.HasSessionDialog())
	}
	if mainSig.WorkflowRevertOpen.Peek() || !popSig.WorkflowRevertOpen.Peek() {
		t.Fatalf("RevertModal 信号应仅在副窗为 true：main=%v pop=%v", mainSig.WorkflowRevertOpen.Peek(), popSig.WorkflowRevertOpen.Peek())
	}
	if !mainSig.FullAccessConfirm.Peek() {
		t.Fatal("副窗打开共享确认弹窗时不得压制主窗自身 FullAccess 确认")
	}

	// 副窗直接关闭并销毁后，主窗 TargetPaneID 未受污染，后续打开主窗 Rename/RevertModal 一切正常。
	a.SessionList.Rename = nil
	a.AgentRuntime.Workflow.RevertModal = nil
	a.DisposeWindow(popID)
	if mainWin.Confirms.TargetPaneID != "" {
		t.Fatalf("副窗打开/关闭确认弹窗不应污染主窗 TargetPaneID，got=%q", mainWin.Confirms.TargetPaneID)
	}
	a.SessionList.Rename = &SessionRenameState{SessionID: "s-main", WindowID: MainWindowID, Draft: "ok"}
	a.AgentRuntime.Workflow.RevertModal = &statewf.RevertWithFilesState{SessionID: "s-main", WindowID: MainWindowID}
	mainWin.SyncConfirmDialogSignals()
	if !mainWin.HasSessionDialog() || !mainSig.WorkflowRevertOpen.Peek() {
		t.Fatalf("副窗关闭后主窗共享确认弹窗必须正常可用：sessDlg=%v revert=%v", mainWin.HasSessionDialog(), mainSig.WorkflowRevertOpen.Peek())
	}
}

func TestOverlaySignalsLazyInitAndResolveConfirmWindowIDIsolation(t *testing.T) {
	a := &App{}
	mainWin := a.MainWindow()
	pop1ID := SessionWindowID("s-1")
	pop2ID := SessionWindowID("s-2")
	panelID := PanelWindowID(7)

	pop1 := a.EnsureWindow(pop1ID, true)
	panelWin := a.EnsureWindow(panelID, true)
	pop1.SetConfirmTarget(pop1ID, "s-1")
	a.AgentRuntime.Workflow.RevertModal = &statewf.RevertWithFilesState{SessionID: "s-1", WindowID: pop1ID}
	a.AgentRuntime.Workflow.UndoConfirm = &statewf.DeliveryUndoConfirm{SessionID: "s-1", WindowID: pop1ID}

	// 在 pop1 打开撤回/撤销弹窗期间新建 pop2，首次惰性调用 pop2.OverlaySignals() 必须初始化为 false/0，绝不误弹 pop1 弹窗。
	pop2 := a.EnsureWindow(pop2ID, true)
	pop2Sig := pop2.OverlaySignals()
	if pop2Sig.WorkflowRevertOpen.Peek() || pop2Sig.WorkflowUndoOpen.Peek() || pop2Sig.WorkflowRevertKey.Peek() != 0 {
		t.Fatalf("新建副窗惰性初始化 OverlaySignals 不得继承他窗确认弹窗：revert=%v undo=%v key=%d",
			pop2Sig.WorkflowRevertOpen.Peek(), pop2Sig.WorkflowUndoOpen.Peek(), pop2Sig.WorkflowRevertKey.Peek())
	}

	// 有活跃主窗 UI 上下文时，即便同会话副窗残留 TargetPaneID，主窗触发的确认弹窗也必须归属 MainWindowID。
	var gotMain, gotPanel, gotPop1 string
	ttMain := ui.NewTester(func() {
		mainWin.BindContext(ui.Current())
		gotMain = a.ResolveConfirmWindowID("s-1")
	}, 200, 120)
	ttMain.Frame()
	ttMain.Close()

	// 面板弹出窗本身不承载撤销弹窗，在面板弹出窗内点击撤销必须落回 MainWindowID 而非隐身。
	ttPanel := ui.NewTester(func() {
		panelWin.BindContext(ui.Current())
		gotPanel = a.ResolveConfirmWindowID("s-1")
	}, 200, 120)
	ttPanel.Frame()
	ttPanel.Close()

	// 独立会话副窗上下文下则精确归属该会话副窗。
	ttPop1 := ui.NewTester(func() {
		pop1.BindContext(ui.Current())
		gotPop1 = a.ResolveConfirmWindowID("s-1")
	}, 200, 120)
	ttPop1.Frame()
	ttPop1.Close()

	if gotMain != MainWindowID || gotPanel != MainWindowID || gotPop1 != pop1ID {
		t.Fatalf("ResolveConfirmWindowID 窗口归属异常：main=%q panel=%q pop1=%q", gotMain, gotPanel, gotPop1)
	}
}
