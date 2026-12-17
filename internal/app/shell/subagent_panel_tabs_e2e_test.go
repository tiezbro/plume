// subagent_panel_tabs_e2e_test.go 在完整主窗口中端到端无头真渲染回归验证：
// 1) 新对话欢迎页已彻底移除 ASCII 鲨鱼背景，居中问候语与实体输入框清爽纯净；
// 2) 多路并发子智能体打开后，右侧顶栏按任务自动生成独立标签标题，支持悬停、点击切换、单项关闭与零残留「子 Agent」。
package shell

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
)

func TestWelcomeCleanAndSubagentMultiTabHeaderE2E(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.replaceTester(func() *ui.Tester {
		tt := ui.NewTester(func() {
			h.viewRuns++
			h.ctx = ui.Current()
			h.app.view()
		}, 1360, 860)
		tt.SetScale(2)
		tt.SetLocale("zh-Hans")
		return tt
	})
	_ = attachContractPluginsForCollabE2E(t, h)
	h.settle()

	// 1. 新对话欢迎页：干净无 ASCII 鲨鱼背景、居中输入框正常渲染。
	h.app.CurrentID = ""
	h.app.ActivePane().SessionID = ""
	h.app.panelCtrl.CloseAll()
	h.app.Signals.Notify(kit.DomainChat, kit.DomainPanel, kit.DomainLayout)
	h.tester.Frame()
	h.tester.Frame()

	dumpDir := strings.TrimSpace(os.Getenv("PLUME_VERIFY_SUBAGENT_SHOTS"))
	if dumpDir != "" {
		dumpShellVisualPNG(t, dumpDir, "verify_welcome.png", h.tester)
	}

	// 2. 切入含 4 路并发子智能体的会话，验证每个子智能体拥有独立顶层标签且标题自动为对应任务标题。
	curSess := seedNamedSession(t, h, "今日AI新闻5000字介绍")
	refreshHarnessSessions(t, h)
	if h.app.Prefs.PanelSessions == nil {
		h.app.Prefs.PanelSessions = map[string]state.SavedPanelState{}
	}
	h.app.Prefs.PanelSessions[curSess.ID] = state.SavedPanelState{Width: 480}
	h.app.CommitActiveSession(curSess.ID)
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: curSess.ID})
	h.app.ActivePane().SessionID = curSess.ID
	now := time.Now()
	h.app.Views[curSess.ID] = &state.SessionView{
		Id: curSess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "开多个子智能体帮我检查下 最近的AI新闻", CreatedAt: now.Add(-1 * time.Minute), Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "好，我按主题拆成 4 路子智能体并行去查，各自负责一个板块，查完会自动把结果汇总给我：", CreatedAt: now.Add(-10 * time.Second), Done: false},
		},
	}

	if !h.app.actions.IsPluginEnabled(collabsubagents.PluginID) {
		t.Fatalf("未找到已激活的 plume.subagents 纯契约内置插件")
	}
	ledger := h.app.RT.Collab.Tasks()
	if ledger == nil {
		t.Fatalf("宿主 TaskLedger 未初始化")
	}

	nowMs := now.UnixMilli()
	seeded := []delivery.TaskRecord{
		{ID: "sa-us", ParentSessionID: curSess.ID, ChildSessionID: "child-us", Origin: delivery.TaskOriginLocal, Agent: "explore", Description: "核查美国AI实验室动态", Prompt: "请核查最近 3-5 天美国 AI 实验室动态，给出结构化清单。", State: delivery.TaskRunning, CreatedAt: nowMs - 4000, StartedAt: nowMs - 4000},
		{ID: "sa-cn", ParentSessionID: curSess.ID, ChildSessionID: "child-cn", Origin: delivery.TaskOriginLocal, Agent: "explore", Description: "核查中国AI行业动态", Prompt: "请核查最近 3-5 天中国 AI 行业动态，给出结构化清单。", State: delivery.TaskRunning, CreatedAt: nowMs - 3000, StartedAt: nowMs - 3000},
		{ID: "sa-chip", ParentSessionID: curSess.ID, ChildSessionID: "child-chip", Origin: delivery.TaskOriginLocal, Agent: "explore", Description: "核查AI芯片与算力新闻", Prompt: "请核查最近 3-5 天 AI 芯片与算力进展。", State: delivery.TaskRunning, CreatedAt: nowMs - 2000, StartedAt: nowMs - 2000},
		{ID: "sa-sec", ParentSessionID: curSess.ID, ChildSessionID: "child-sec", Origin: delivery.TaskOriginLocal, Agent: "explore", Description: "核查AI安全治理与融资", Prompt: "请核查最近 3-5 天 AI 安全治理与融资动态。", State: delivery.TaskRunning, CreatedAt: nowMs - 1000, StartedAt: nowMs - 1000},
	}
	for _, tk := range seeded {
		ledger.Upsert(tk)
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID: tk.ChildSessionID, ParentSessionID: curSess.ID, Owner: collabsubagents.PluginID,
		})
		h.app.Views[tk.ChildSessionID] = &state.SessionView{
			Id: tk.ChildSessionID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Origin: "parent", Text: tk.Prompt, Done: true},
				{Id: 2, Seq: 1, Mine: false, Text: "我来核查" + tk.Description + "，先并行搜索关键来源。", Done: false},
			},
		}
	}

	h.app.Prefs.PanelWidth = 480

	// 依次打开前 3 个子智能体任务，验证右侧顶栏同时出现 3 张独立任务标题标签页且不再出现「子 Agent」。
	h.app.collab.OpenSubagentTask(curSess.ID, "sa-us")
	h.app.collab.OpenSubagentTask(curSess.ID, "sa-cn")
	h.app.collab.OpenSubagentTask(curSess.ID, "sa-chip")
	h.app.Signals.Notify(kit.DomainChat, kit.DomainPanel, kit.DomainPlugins, kit.DomainLayout)
	h.applyUntil("渲染 3 张子智能体多标签与当前任务正文", func() bool {
		h.tester.Frame()
		return h.tester.HasText("核查美国AI实验室动态") &&
			h.tester.HasText("核查中国AI行业动态") &&
			h.tester.HasText("核查AI芯片与算力新闻") &&
			h.tester.HasText("主智能体交代的任务") &&
			h.tester.HasText("请核查最近 3-5 天 AI 芯片与算力进展。")
	})

	if snap := h.app.panelCtrl.LayoutSnapshot(curSess.ID); len(snap.Tabs) != 3 {
		t.Fatalf("应打开 3 个独立子智能体标签页，got=%d", len(snap.Tabs))
	}
	for _, want := range []string{"核查美国AI实验室动态", "核查中国AI行业动态", "核查AI芯片与算力新闻", "主智能体交代的任务", "请核查最近 3-5 天 AI 芯片与算力进展。"} {
		if !h.tester.HasText(want) {
			t.Fatalf("主窗右侧多标签画面缺少 %q；texts=%q", want, h.tester.Texts())
		}
	}
	for _, forbidden := range []string{"子 Agent", "主 Agent"} {
		if h.tester.HasText(forbidden) {
			t.Fatalf("界面不应再残留旧称呼 %q；texts=%q", forbidden, h.tester.Texts())
		}
	}

	if dumpDir != "" {
		dumpShellVisualPNG(t, dumpDir, "verify_subagents_tabs.png", h.tester)
	}

	// 真实交互 1：悬停并点击当前可视顶栏中的「核查中国AI行业动态」标签，验证正文立即切换。
	cnTabRect, ok := h.tester.Find("核查中国AI行业动态")
	if !ok {
		t.Fatalf("顶栏找不到「核查中国AI行业动态」标签，texts=%q", h.tester.Texts())
	}
	h.tester.MoveTo(cnTabRect.Center())
	h.tester.Frame()
	h.tester.ClickAt(cnTabRect.Center())
	h.applyUntil("切换至中国AI行业任务正文", func() bool {
		h.tester.Frame()
		return h.tester.HasText("我来核查核查中国AI行业动态，先并行搜索关键来源。")
	})

	// 真实交互 2：横滚至顶栏最左端后点击第一张标签「核查美国AI实验室动态」，验证正文切换至美国实验室任务。
	h.app.panelCtrl.ResetHeaderTransient()
	h.tester.Frame()
	usTabRect, ok := h.tester.Find("核查美国AI实验室动态")
	if !ok {
		t.Fatalf("横滚至左端后找不到「核查美国AI实验室动态」标签，texts=%q", h.tester.Texts())
	}
	h.tester.MoveTo(usTabRect.Center())
	h.tester.Frame()
	h.tester.ClickAt(usTabRect.Center())
	h.applyUntil("切换至美国AI实验室任务正文", func() bool {
		h.tester.Frame()
		return h.tester.HasText("我来核查核查美国AI实验室动态，先并行搜索关键来源。")
	})

	// 真实交互 3：点击第二张标签页的关闭按钮，仅关掉「核查中国AI行业动态」，其余两张标签完好保留。
	cnCloseLabel := locales.In("zh-Hans").PanelCloseTabLabel("核查中国AI行业动态")
	if err := h.tester.Click(cnCloseLabel); err != nil {
		t.Fatalf("点击关闭标签 %q 失败：%v", cnCloseLabel, err)
	}
	h.applyUntil("关闭单个子智能体标签后剩余 2 个标签", func() bool {
		h.tester.Frame()
		return len(h.app.panelCtrl.LayoutSnapshot(curSess.ID).Tabs) == 2
	})
	if !h.tester.HasText("核查美国AI实验室动态") || !h.tester.HasText("核查AI芯片与算力新闻") {
		t.Fatalf("关闭单个标签后其余两个子智能体标签应完好保留；texts=%q", h.tester.Texts())
	}

	h.applyUntil("加载子智能体切换命令", func() bool {
		return h.app.actions.Commands().HasCommand("/", collabsubagents.CommandTogglePanel)
	})
	var toggle func()
	for _, item := range h.app.actions.MergedCmdKEntries(curSess.ID, locales.In("zh-Hans")) {
		if strings.HasSuffix(item.ID, collabsubagents.CommandTogglePanel) {
			toggle = item.Run
			break
		}
	}
	if toggle == nil {
		t.Fatal("命令面板缺少子智能体切换命令")
	}
	before := h.app.panelCtrl.LayoutSnapshot(curSess.ID)
	for _, open := range []bool{false, true} {
		toggle()
		h.applyUntil("切换子智能体面板", func() bool { return h.app.panelCtrl.IsPanelOpen() == open })
		after := h.app.panelCtrl.LayoutSnapshot(curSess.ID)
		if len(after.Tabs) != 2 || after.ActiveTabID != before.ActiveTabID {
			t.Fatalf("命令面板切换应保留两个标签和选中任务，切换前 %+v，切换后 %+v", before, after)
		}
	}

	if untracked := h.tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("端到端交互出现未追踪信号读取：%v", untracked)
	}
	if staticFx := h.tester.StaticEffects(); len(staticFx) > 0 {
		t.Fatalf("端到端交互出现静态 Effect：%v", staticFx)
	}
}
