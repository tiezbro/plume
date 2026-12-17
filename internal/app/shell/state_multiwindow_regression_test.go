// state_multiwindow_regression_test.go 覆盖本轮深度审查 P1-6/7/11/14/15/16/17 与 P2-3/4 的状态机与多窗口回归测试。
package shell

import (
	"context"
	"path/filepath"
	"plume/internal/app/state"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	setproviders "plume/internal/app/settings/providers"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type focusablePopoutWindow struct {
	*fakePopoutWindow
	isFocused bool
}

func (w *focusablePopoutWindow) IsFocused() bool { return w.isFocused }

// P1-6 & P1-7：StopAborted 不续发队列；删除运行中会话/切项目弃置草稿后 finishReply 绝不启幽灵 turn；adoptDraft 拒绝 disposed 草稿。
func TestFinishReplyStoppedAndDisposedOrphanNeverRestartsTurn(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	// 1. StopAborted 不得自动续发队列。
	s1 := seedTestSession(t, h, "停止不续发", nil)
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool { return !h.app.CurrentView().Loading })
	v1 := h.app.CurrentView()
	v1.Queue = []session.QueueItem{{ID: "q1", Text: "排队消息"}}
	reply1 := h.app.turns.NewMessage(false, "", time.Now())
	h.app.turns.FinishReply(v1, reply1, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopAborted}}, nil)
	if v1.Cancel != nil || len(v1.Queue) != 1 {
		t.Fatalf("StopAborted 不得续发或消耗排队消息：running=%v queue=%d", v1.Cancel != nil, len(v1.Queue))
	}

	// 2. 删除运行中会话后，孤儿视图即使挂着 pendingSendNow/queue，finishReply 也绝不能重启新轮。
	s2 := seedTestSession(t, h, "删除运行中", nil)
	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载 s2", func() bool { return !h.app.CurrentView().Loading })
	v2 := h.app.CurrentView()
	v2.PendingSendNow = &session.QueueItem{ID: "now", Text: "不应发出的幽灵消息"}
	v2.Queue = []session.QueueItem{{ID: "q2", Text: "也不应续发"}}
	canceled := false
	v2.Cancel = func() { canceled = true }
	sidebarsess.DeleteSession(&h.app.App, &h.app.sidebar.sessions, s2.ID)
	if !h.app.SessionList.PendingDeletes[s2.ID] || !canceled || v2.Disposed {
		t.Fatal("删除受理后应先隐藏并停轮，等待数据库确认")
	}
	h.applyUntil("删除提交后释放会话资源", func() bool {
		_, exists := h.app.FindSession(s2.ID)
		return !exists && !h.app.SessionList.PendingDeletes[s2.ID]
	})
	if !canceled || !v2.Disposed {
		t.Fatalf("deleteSession 应取消并标记 disposed：canceled=%v disposed=%v", canceled, v2.Disposed)
	}
	reply2 := h.app.turns.NewMessage(false, "", time.Now())
	h.app.turns.FinishReply(v2, reply2, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
	if v2.Cancel != nil || h.app.Views[s2.ID] != nil {
		t.Fatalf("已删会话的孤儿 finishReply 不得重启新轮或复活视图：cancel=%v mounted=%v", v2.Cancel != nil, h.app.Views[s2.ID] != nil)
	}

	// 3. 切项目弃置草稿后，迟到的 adoptDraft 不得把废弃草稿重新写回 a.views / a.sessions。
	orphanDraft := &state.SessionView{Disposed: true}
	sum, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	prevSessions := len(h.app.Sessions)
	h.app.turns.AdoptDraft(orphanDraft, sum)
	if h.app.Views[sum.ID] != nil || len(h.app.Sessions) != prevSessions {
		t.Fatalf("disposed 草稿不得在 adoptDraft 中写回 views/sessions：mounted=%v sessions=%d->%d",
			h.app.Views[sum.ID] != nil, prevSessions, len(h.app.Sessions))
	}
}

// P1-11：独立面板窗打开 Git 弹窗时不得误锁主窗口，且该独立窗自身应识别到 Git 弹窗。
func TestPopoutGitDialogIsolatedFromMainModalGuard(t *testing.T) {
	h := newHarness(t)
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{}
	}
	repoDir := initLocaleDiffRepo(t)
	panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, repoDir)
	gitTab, ok := h.findPanelTab(state.PanelGit)
	if !ok {
		t.Fatal("应已打开 Git 面板标签")
	}
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, gitTab.ID)
	pw := deskwin.FindPanelWindowByTabID(&h.app.desktop.windows, gitTab.ID)
	if pw == nil {
		t.Fatal("应已创建独立 Git 面板窗")
	}
	pwTester := ui.NewTester(func() { deskwin.BuildPanelWindowView(&h.app.App, &h.app.desktop.windows, pw) }, 560, 640)
	defer pwTester.Close()
	m := locales.In("zh-Hans")
	h.applyUntil("等待独立 Git 窗加载变更列表", func() bool {
		pwTester.Frame()
		return pwTester.HasText(m.GitOpenCommitDialog())
	})
	if err := pwTester.Click(m.GitOpenCommitDialog()); err != nil {
		t.Fatalf("点击独立 Git 窗提交按钮失败：%v，texts=%q", err, pwTester.Texts())
	}
	pwTester.Frame()

	if panelgit.HasMainGitDialog(&h.app.panels.git, h.app.panelCtrl.MainTabIDsByKind(state.PanelGit)) {
		t.Fatal("独立面板窗中的 Git 弹窗不应让 HasMainGitDialog 返回 true")
	}
	if deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("独立面板窗中的 Git 弹窗不应锁死主窗口 HasModalBackdropOpen")
	}
	if !panelgit.TabHasDialog(&h.app.panels.git, pw.TabRef.ID) {
		t.Fatal("独立面板窗自身应通过 TabHasDialog 识别 Git 弹窗以压暗 Windows 标题栏按钮")
	}
	deskwin.ClosePanelWindow(&h.app.App, &h.app.desktop.windows, pw, true)
}

// P1-14：断开 Magpie 后必须退出连接态并清零旧测速结果。
func TestDisconnectMagpieClearsSetupExpandedAndTestResult(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Settings.SettingsModels.ProviderTestResults = map[string]llm.ProviderTestResult{
		state.MagpieVirtualProviderID: {OK: true},
	}

	setproviders.DisconnectMagpie(&h.app.App, &h.app.settings.providers)
	if h.app.Gateway.Connected {
		t.Fatal("disconnectMagpie 应将 Gateway.Connected 置为 false")
	}
	if _, exists := h.app.Settings.SettingsModels.ProviderTestResults[state.MagpieVirtualProviderID]; exists {
		t.Fatal("disconnectMagpie 应清除残留的 magpie 测速结果")
	}
}

// P1-15 & P2：API Key 框按 Escape 同步清空底层缓冲，键入非法 Base URL 不应把校验错写进顶部 saveError。
func TestSettingsModelsAPIKeyEscapeClearsBufferAndBaseURLDraft(t *testing.T) {
	h := newHarness(t)
	h.app.Providers = []llm.ProviderConfig{{
		ID:      "p1",
		Name:    "Custom",
		API:     llm.APIOpenAIChat,
		BaseURL: "https://api.example.com/v1",
		Enabled: true,
		Models:  []llm.ProviderModel{{ModelID: "m1"}},
	}}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecModels
	setproviders.SelectSettingsProvider(&h.app.App, "p1")
	h.app.Signals.Notify()
	h.settle()

	// 1. 先单步追加合法后缀（验证不丢最后一个字符、立即落盘），再输入非法字符不把校验错写进顶部 saveError。
	urlNode, ok := h.tester.AccessByRole(ui.RoleTextField, "Base URL")
	if !ok {
		t.Fatalf("未找到 Base URL 输入框，当前节点：%v", h.tester.AccessAll())
	}
	h.tester.ClickAt(ui.Point{X: urlNode.Bounds.X + urlNode.Bounds.W - 8, Y: urlNode.Bounds.Y + urlNode.Bounds.H/2})
	h.tester.Frame()
	h.tester.Type("/next")
	h.tester.Frame()
	if h.app.Providers[0].BaseURL != "https://api.example.com/v1/next" {
		t.Fatalf("合法 Base URL 编辑必须完整落盘不丢最后一个字符：got=%q", h.app.Providers[0].BaseURL)
	}
	h.app.Settings.SettingsModels.DraftBaseURL = "http://"
	h.app.Signals.Notify()
	h.tester.Frame()
	h.tester.Type("bad host")
	h.tester.Frame()
	if h.app.Settings.SettingsModels.SaveError != "" {
		t.Fatalf("键入未完成 Base URL 时不应把校验错写入顶部 saveError：%q", h.app.Settings.SettingsModels.SaveError)
	}

	// 2. API Key 框键入后按 Escape，底层文本与 draftAPIKey 必须彻底清空。
	keyNode, ok := h.tester.AccessByRole(ui.RoleTextField, "API Key")
	if !ok {
		t.Fatalf("未找到 API Key 输入框，当前节点：%v", h.tester.AccessAll())
	}
	h.tester.ClickAt(ui.Point{X: keyNode.Bounds.X + 12, Y: keyNode.Bounds.Y + keyNode.Bounds.H/2})
	h.tester.Frame()
	h.tester.Type("sk-secret-temp")
	h.tester.Frame()
	if h.app.Settings.SettingsModels.DraftAPIKey == "" {
		t.Fatal("键入后 draftAPIKey 应非空")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	// 再次键入一个字符确认底层缓冲区已被 k.SetText("") 彻底清空而非残留旧文本。
	h.tester.Type("x")
	h.tester.Frame()
	if h.app.Settings.SettingsModels.DraftAPIKey != "x" {
		t.Fatalf("API Key 按 Escape 后底层输入缓冲未清空：got=%q want=%q", h.app.Settings.SettingsModels.DraftAPIKey, "x")
	}
}

// P1-16：独立会话窗加载中不吞字、主窗草稿同步到独立窗、Toast 路由与关窗迁回、无归属草稿面板收回不污染正式会话。
func TestSessionWindowLoadingNoSwallowBidirectionalDraftToastAndDock(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	var popouts []*focusablePopoutWindow
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
		fw := &focusablePopoutWindow{fakePopoutWindow: &fakePopoutWindow{opts: opts}}
		popouts = append(popouts, fw)
		return fw
	}

	s1 := seedTestSession(t, h, "多窗测试会话", nil)
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s1.ID)
	sw := h.app.SessionWindows[s1.ID]
	if sw == nil {
		t.Fatal("应已创建独立会话窗")
	}

	// 1. 加载中强制保持 loading=true，在独立窗内输入并按回车不得吞字。
	h.app.Views[s1.ID].Loading = true
	swDraft := sw.EnsurePane().EnsureComposer()
	swDraft.Input = "加载中输入的文字"
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.Frame()
	if err := swTester.Focus(locales.In("zh-Hans").ChatComposerLabel()); err != nil {
		t.Fatalf("聚焦独立窗输入框失败：%v，画面上是 %q", err, swTester.Texts())
	}
	swTester.Frame()
	swTester.Key(0, ui.KeyEnter)
	swTester.Frame()
	if swDraft.Input != "加载中输入的文字" {
		t.Fatalf("会话仍在 loading 时按回车不应清空吞字：got=%q", swDraft.Input)
	}

	// 2. 主窗推送草稿变更到独立会话窗（双向同步）。
	deskwin.PushDraftToSessionWindow(&h.app.App, s1.ID, "主窗编辑的新草稿")
	if swDraft.Input != "主窗编辑的新草稿" || !swDraft.PendingDraftSet {
		t.Fatalf("主窗草稿应同步写入独立窗：input=%q pendingSet=%v", swDraft.Input, swDraft.PendingDraftSet)
	}

	// 3. 独立会话窗聚焦时 pushToast 路由到它；关闭独立窗时未消费 Toast 迁回主窗。
	popouts[0].isFocused = true
	h.app.PushToast(ui.Toast{Title: "独立窗提示", Type: "info"})
	if len(sw.PendingToasts) != 1 || len(h.app.PendingToasts) != 0 {
		t.Fatalf("聚焦独立会话窗应接收 Toast：sw=%d main=%d", len(sw.PendingToasts), len(h.app.PendingToasts))
	}
	deskwin.CloseSessionWindow(&h.app.App, s1.ID)
	if len(h.app.PendingToasts) != 1 || h.app.PendingToasts[0].Title != "独立窗提示" {
		t.Fatalf("关闭独立会话窗时未消费 Toast 应迁回主窗：main=%+v", h.app.PendingToasts)
	}

	// 4. 收回 ownerSessionID=="" 的独立面板时若主窗已切至正式会话 s1，应放入 sessionPanels[""] 不污染 s1。
	h.app.Views[s1.ID].Loading = false
	h.app.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow {
		return &fakePopoutWindow{}
	}
	panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, t.TempDir(), nil)
	draftTab, ok := h.findPanelTab(state.PanelFiles)
	if !ok {
		t.Fatal("应在草稿会话打开文件面板")
	}
	deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, draftTab.ID)
	pw := deskwin.FindPanelWindowByTabID(&h.app.desktop.windows, draftTab.ID)
	if pw == nil {
		t.Fatal("应已弹出草稿文件面板")
	}
	h.app.sessions.OpenSession(s1.ID)
	deskwin.DockPanelWindow(&h.app.App, &h.app.desktop.windows, pw)
	if len(h.panelTabs()) != 0 {
		t.Fatalf("无归属草稿面板收回不应污染当前正式会话面板：len=%d", len(h.panelTabs()))
	}
	if snap := h.app.panelCtrl.LayoutSnapshot(""); len(snap.Tabs) != 1 || snap.Tabs[0].ID != draftTab.ID {
		t.Fatalf("无归属草稿面板应放回草稿作用域：got=%+v", snap)
	}
}

// P1-17：设置页开启且无子模态时 handleGlobalShortcuts 允许 Cmd+K / Cmd+N 切出，跨平台一致。
func TestSettingsGlobalShortcutsAllowCmdKAndCmdNWithoutChildModal(t *testing.T) {
	h := newHarness(t)
	s1 := seedTestSession(t, h, "旧会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()

	// 无子模态时按 Cmd+K 应关设置页并开命令面板。
	h.tester.Key(ui.Cmd, ui.KeyK)
	h.tester.Frame()
	if h.app.Settings.SettingsOpen || !h.app.MainWindow().CmdK.Open {
		t.Fatalf("设置页无子模态时按 Cmd+K 应切出到命令面板：settings=%v cmdK=%v", h.app.Settings.SettingsOpen, h.app.MainWindow().CmdK.Open)
	}

	// 重新打开设置页且无子模态时按 Cmd+N 应关设置页并开新对话。
	h.app.MainWindow().CmdK.Open = false
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyN)
	h.tester.Frame()
	if h.app.Settings.SettingsOpen || h.app.CurrentID != "" {
		t.Fatalf("设置页无子模态时按 Cmd+N 应切出并新建对话：settings=%v currentID=%q", h.app.Settings.SettingsOpen, h.app.CurrentID)
	}

	// 若设置页正开着子确认弹窗（如导出确认），Cmd+K 不得穿透。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecModels
	h.app.Settings.SettingsModels.ExportConfirm = true
	h.app.Signals.Notify()
	h.settle()
	h.tester.Key(ui.Cmd, ui.KeyK)
	h.tester.Frame()
	if !h.app.Settings.SettingsOpen || h.app.MainWindow().CmdK.Open {
		t.Fatalf("设置页有子模态时 Cmd+K 必须拦截：settings=%v cmdK=%v", h.app.Settings.SettingsOpen, h.app.MainWindow().CmdK.Open)
	}
}

// P2-3 & P2-4：侧栏费用优先取真实 spend 账本逐请求累计费用；truncateAndRunTurn 写库失败回滚内存消息。
func TestSessionSpendPreferredAndTruncateRollbackOnStoreError(t *testing.T) {
	// 1. 10 轮各 50k input（低于 200k 阶梯线）：账本真实总价 $1.50，聚合估算会误触 200k 高价档。
	tier := llm.PricingTier{AboveTokens: 200_000, Input: 10.0, Output: 30.0}
	providers := []llm.ProviderConfig{{
		ID:      "p",
		Enabled: true,
		Models: []llm.ProviderModel{{
			ModelID: "tiered",
			Pricing: &llm.ModelPricing{Input: 3.0, Output: 15.0, Tiers: []llm.PricingTier{tier}},
		}},
	}}
	stats := session.Stats{
		ByModel: map[string]session.Usage{"p/tiered": {Input: 500_000, Output: 0}},
	}
	spend := session.SpendSummary{Entries: 10, TotalCost: 1.50, UnpricedCount: 0}
	got, priced := sidebarsess.FormatSessionSpendOrEstimate(stats, spend, true, providers, locales.In("zh-Hans"))
	if !priced || got != "$1.50" {
		t.Fatalf("有已定价 spend 账本时必须使用真实逐请求累计费用 $1.50 而非误触阶梯价：got=%q priced=%v", got, priced)
	}

	// 2. truncateAndRunTurn 写库失败时必须回滚内存中的 view.messages。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, magpie.Gateway{})
	brokenStore, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "broken.db"))
	if err != nil {
		t.Fatal(err)
	}
	sum, err := brokenStore.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 立即关闭库，制造必败的 TruncateFrom 错误。
	_ = brokenStore.Close()
	h.app.RT.Data.Store = brokenStore

	m0 := &state.ChatMessage{Id: 1, Seq: 0, Mine: true, Text: "首条"}
	m1 := &state.ChatMessage{Id: 2, Seq: 1, Mine: false, Text: "回复"}
	view := &state.SessionView{Id: sum.ID, Messages: []*state.ChatMessage{m0, m1}}
	h.app.Views[sum.ID] = view

	h.app.turns.TruncateAndRunTurn(view, 1, "新消息", nil, state.ComposerModel{Id: "m", ModelID: "m"})
	h.applyUntil("写库失败回滚完成", func() bool { return !view.Truncating })
	if len(view.Messages) != 2 || view.Messages[1].Text != "回复" {
		t.Fatalf("TruncateFrom 失败时必须完整回滚内存消息：got len=%d", len(view.Messages))
	}
}
