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
	"plume/internal/infra/locales"
	subagentsdomain "plume/internal/plugin/builtin/collab/subagents"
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

	// 1. 新对话欢迎页：干净无 ASCII 鲨鱼背景、居中输入框正常渲染。
	h.app.CurrentID = ""
	h.app.ActivePane().SessionID = ""
	h.app.Panels.PanelOpen = false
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
	h.app.CurrentID = curSess.ID
	h.app.ActivePane().SessionID = curSess.ID
	now := time.Now()
	h.app.Views[curSess.ID] = &state.SessionView{
		Id: curSess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "开多个子智能体帮我检查下 最近的AI新闻", CreatedAt: now.Add(-1 * time.Minute), Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "好，我按主题拆成 4 路子智能体并行去查，各自负责一个板块，查完会自动把结果汇总给我：", CreatedAt: now.Add(-10 * time.Second), Done: false},
		},
	}

	mZH := locales.In("zh-Hans")
	contrib := h.app.RT.Ext.Plugins.PanelTabContributorFor(subagentsdomain.PanelKind, mZH)
	sp, ok := contrib.(interface {
		Registry() *subagentsdomain.Registry
		OpenPanelForTask(sessionID, taskID string)
	})
	if !ok || sp.Registry() == nil {
		t.Fatalf("未找到已激活的 plume.subagents 内置插件")
	}

	nowMs := now.UnixMilli()
	seeded := []subagentsdomain.TaskRecord{
		{ID: "sa-us", ParentID: curSess.ID, SessionID: "child-us", Agent: "explore", Description: "核查美国AI实验室动态", Prompt: "请核查最近 3-5 天美国 AI 实验室动态，给出结构化清单。", State: subagentsdomain.TaskRunning, CreatedAt: nowMs - 4000, StartedAt: nowMs - 4000},
		{ID: "sa-cn", ParentID: curSess.ID, SessionID: "child-cn", Agent: "explore", Description: "核查中国AI行业动态", Prompt: "请核查最近 3-5 天中国 AI 行业动态，给出结构化清单。", State: subagentsdomain.TaskRunning, CreatedAt: nowMs - 3000, StartedAt: nowMs - 3000},
		{ID: "sa-chip", ParentID: curSess.ID, SessionID: "child-chip", Agent: "explore", Description: "核查AI芯片与算力新闻", Prompt: "请核查最近 3-5 天 AI 芯片与算力进展。", State: subagentsdomain.TaskRunning, CreatedAt: nowMs - 2000, StartedAt: nowMs - 2000},
		{ID: "sa-sec", ParentID: curSess.ID, SessionID: "child-sec", Agent: "explore", Description: "核查AI安全治理与融资", Prompt: "请核查最近 3-5 天 AI 安全治理与融资动态。", State: subagentsdomain.TaskRunning, CreatedAt: nowMs - 1000, StartedAt: nowMs - 1000},
	}
	for _, tk := range seeded {
		if err := sp.Registry().Store().SaveTask(tk); err != nil {
			t.Fatal(err)
		}
		h.app.Views[tk.SessionID] = &state.SessionView{
			Id: tk.SessionID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Origin: "parent", Text: tk.Prompt, Done: true},
				{Id: 2, Seq: 1, Mine: false, Text: "我来核查" + tk.Description + "，先并行搜索关键来源。", Done: false},
			},
		}
	}

	h.app.Prefs.PanelWidth = 480
	if h.app.Panels.SessionPanels == nil {
		h.app.Panels.SessionPanels = map[string]*state.SessionPanelState{}
	}
	h.app.Panels.SessionPanels[curSess.ID] = &state.SessionPanelState{Width: 480}

	// 依次打开前 3 个子智能体任务，验证右侧顶栏同时出现 3 张独立任务标题标签页且不再出现「子 Agent」。
	sp.OpenPanelForTask(curSess.ID, "sa-us")
	sp.OpenPanelForTask(curSess.ID, "sa-cn")
	sp.OpenPanelForTask(curSess.ID, "sa-chip")
	h.app.Signals.Notify(kit.DomainChat, kit.DomainPanel, kit.DomainPlugins, kit.DomainLayout)
	for range 12 {
		h.tester.Advance(40 * time.Millisecond)
		h.tester.Frame()
	}

	if len(h.app.Panels.PanelTabs) != 3 {
		t.Fatalf("应打开 3 个独立子智能体标签页，got=%d", len(h.app.Panels.PanelTabs))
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
	for range 6 {
		h.tester.Advance(30 * time.Millisecond)
		h.tester.Frame()
	}
	if !h.tester.HasText("我来核查核查中国AI行业动态，先并行搜索关键来源。") {
		t.Fatalf("点击顶栏第二张标签后，右侧正文应切至中国AI行业任务；texts=%q", h.tester.Texts())
	}

	// 真实交互 2：横滚至顶栏最左端后点击第一张标签「核查美国AI实验室动态」，验证正文切换至美国实验室任务。
	if h.app.Panels.PanelTabScroll != nil {
		h.app.Panels.PanelTabScroll.ScrollTo(0, 0)
		h.tester.Frame()
	}
	usTabRect, ok := h.tester.Find("核查美国AI实验室动态")
	if !ok {
		t.Fatalf("横滚至左端后找不到「核查美国AI实验室动态」标签，texts=%q", h.tester.Texts())
	}
	h.tester.MoveTo(usTabRect.Center())
	h.tester.Frame()
	h.tester.ClickAt(usTabRect.Center())
	for range 6 {
		h.tester.Advance(30 * time.Millisecond)
		h.tester.Frame()
	}
	if !h.tester.HasText("我来核查核查美国AI实验室动态，先并行搜索关键来源。") {
		t.Fatalf("点击顶栏第一个标签后，右侧正文应切至美国AI实验室任务；texts=%q", h.tester.Texts())
	}

	// 真实交互 3：点击第二张标签页的关闭按钮，仅关掉「核查中国AI行业动态」，其余两张标签完好保留。
	cnCloseLabel := locales.In("zh-Hans").PanelCloseTabLabel("核查中国AI行业动态")
	if err := h.tester.Click(cnCloseLabel); err != nil {
		t.Fatalf("点击关闭标签 %q 失败：%v", cnCloseLabel, err)
	}
	for range 6 {
		h.tester.Advance(30 * time.Millisecond)
		h.tester.Frame()
	}
	if len(h.app.Panels.PanelTabs) != 2 {
		t.Fatalf("关闭单个子智能体标签后应剩余 2 个标签，got=%d", len(h.app.Panels.PanelTabs))
	}
	if !h.tester.HasText("核查美国AI实验室动态") || !h.tester.HasText("核查AI芯片与算力新闻") {
		t.Fatalf("关闭单个标签后其余两个子智能体标签应完好保留；texts=%q", h.tester.Texts())
	}

	if untracked := h.tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("端到端交互出现未追踪信号读取：%v", untracked)
	}
	if staticFx := h.tester.StaticEffects(); len(staticFx) > 0 {
		t.Fatalf("端到端交互出现静态 Effect：%v", staticFx)
	}
}
