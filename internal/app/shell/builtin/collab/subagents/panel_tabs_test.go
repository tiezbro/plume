// panel_tabs_test.go 验证子智能体多标签页独立绑定、自动生成任务标题、重名区分、精准未读点、弹出窗归属与快捷键切换。
package subagents

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/theme"
)

func TestSubagentMultiTabsAutoTitlesAndDisambiguation(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()
	now := time.Now().UnixMilli()
	mZH, mEN := locales.In("zh-Hans"), locales.In("en")

	// 1. 无任何子智能体任务时，标签标题回退「子智能体」/「Sub-agents」，绝不再显示「子 Agent」。
	if specs := h.plugin.PanelSpecs(mZH); len(specs) != 1 || !specs[0].Multiple || specs[0].Title != "子智能体" {
		t.Fatalf("PanelSpecs 应为多实例且中文标题为「子智能体」，got=%+v", specs)
	}
	emptyMetaZH, ok := h.plugin.PanelTabMeta(99, domain.PanelKind, mZH)
	if !ok || emptyMetaZH.Title != "子智能体" || strings.Contains(emptyMetaZH.Title, "子 Agent") {
		t.Fatalf("空态中文标签标题应为「子智能体」，got=%+v ok=%v", emptyMetaZH, ok)
	}
	emptyMetaEN, ok := h.plugin.PanelTabMeta(99, domain.PanelKind, mEN)
	if !ok || emptyMetaEN.Title != "Sub-agents" {
		t.Fatalf("空态英文标签标题应为 Sub-agents，got=%+v ok=%v", emptyMetaEN, ok)
	}

	// 2. 4 路并发子智能体：每个打开的子智能体拥有独立顶层标签页，标题直接为对应任务标题且重复点击不新建。
	tasks := []domain.TaskRecord{
		{ID: "sa-us", ParentID: "parent-1", SessionID: "child-us", Agent: "explore", Description: "核查美国AI实验室动态", State: domain.TaskRunning, CreatedAt: now - 4000, StartedAt: now - 4000},
		{ID: "sa-cn", ParentID: "parent-1", SessionID: "child-cn", Agent: "explore", Description: "核查中国AI行业动态", State: domain.TaskRunning, CreatedAt: now - 3000, StartedAt: now - 3000},
		{ID: "sa-chip", ParentID: "parent-1", SessionID: "child-chip", Agent: "review", Description: "", Prompt: "## 分析 AI 芯片与算力新闻。\n\n给出结构化摘要。", State: domain.TaskRunning, CreatedAt: now - 2000, StartedAt: now - 2000},
		{ID: "sa-fallback", ParentID: "parent-1", SessionID: "child-fb", Agent: "verify", Description: "", Prompt: "", State: domain.TaskDone, CreatedAt: now - 1000, FinishedAt: now - 500},
	}
	for _, tk := range tasks {
		if err := st.SaveTask(tk); err != nil {
			t.Fatal(err)
		}
		h.app.Views[tk.SessionID] = &state.SessionView{Id: tk.SessionID}
	}

	// 仅 sa-cn 挂起待审批，验证 Unread 精准落在该任务标签上，不误亮其他标签。
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{SessionID: "child-cn", ToolName: "web_search", Title: "检索中文新闻"},
	})

	h.plugin.OpenPanelForTask("parent-1", "sa-us")
	h.plugin.OpenPanelForTask("parent-1", "sa-cn")
	h.plugin.OpenPanelForTask("parent-1", "sa-chip")
	h.plugin.OpenPanelForTask("parent-1", "sa-fallback")

	if len(h.app.Panels.PanelTabs) != 4 {
		t.Fatalf("连续打开 4 个不同子智能体应创建 4 个独立顶层标签，got=%d", len(h.app.Panels.PanelTabs))
	}

	wantTitles := []string{"核查美国AI实验室动态", "核查中国AI行业动态", "分析 AI 芯片与算力新闻", "@verify"}
	wantUnread := []bool{false, true, false, false}
	for i, tab := range h.app.Panels.PanelTabs {
		meta, ok := h.plugin.PanelTabMeta(tab.Id, domain.PanelKind, mZH)
		if !ok {
			t.Fatalf("第 %d 个标签 PanelTabMeta 返回 ok=false", i)
		}
		if meta.Title != wantTitles[i] {
			t.Fatalf("第 %d 个标签标题错误：got=%q want=%q", i, meta.Title, wantTitles[i])
		}
		if meta.Unread != wantUnread[i] {
			t.Fatalf("第 %d 个标签 Unread 错误：got=%v want=%v (meta=%+v)", i, meta.Unread, wantUnread[i], meta)
		}
		if !strings.Contains(meta.Tooltip, wantTitles[i]) {
			t.Fatalf("第 %d 个标签 Tooltip 应包含完整任务标题，got=%q", i, meta.Tooltip)
		}
	}
	if metaCN, _ := h.plugin.PanelTabMeta(h.app.Panels.PanelTabs[1].Id, domain.PanelKind, mZH); !strings.Contains(metaCN.Tooltip, "检索中文新闻") {
		t.Fatalf("待审批子智能体标签 Tooltip 应说明审批内容，got=%q", metaCN.Tooltip)
	}

	// 再次点击已打开的 sa-us，应精准切回原标签而不重复新建。
	usTabID := h.app.Panels.PanelTabs[0].Id
	h.plugin.OpenPanelForTask("parent-1", "sa-us")
	if len(h.app.Panels.PanelTabs) != 4 || h.app.Panels.ActivePanelTabID != usTabID {
		t.Fatalf("重复点击已打开任务应激活原标签：len=%d active=%d want=%d", len(h.app.Panels.PanelTabs), h.app.Panels.ActivePanelTabID, usTabID)
	}

	// 3. 弹出为独立窗口后，即使主窗口切去其他会话，弹出标签依然保留原任务标题。
	popTab := h.app.Panels.PanelTabs[1]
	h.app.Panels.PanelTabs = append(h.app.Panels.PanelTabs[:1], h.app.Panels.PanelTabs[2:]...)
	h.app.Panels.PanelWindows = append(h.app.Panels.PanelWindows, &state.PanelPopoutWindow{
		Id: 1, OwnerSessionID: "parent-1", Tab: popTab,
	})
	h.app.CurrentID = "parent-other"
	h.app.Composer.Panes.Primary.SessionID = "parent-other"
	if popMeta, ok := h.plugin.PanelTabMeta(popTab.Id, domain.PanelKind, mZH); !ok || popMeta.Title != "核查中国AI行业动态" {
		t.Fatalf("主窗切换会话后独立弹出窗仍应显示原任务标题，got=%+v ok=%v", popMeta, ok)
	}
	h.app.CurrentID = "parent-1"
	h.app.Composer.Panes.Primary.SessionID = "parent-1"

	// 4. 关闭其中一个标签不置位 manualClosed，关闭最后一个标签才记录 manualClosed。
	firstTabID := h.app.Panels.PanelTabs[0].Id
	h.plugin.CleanupPanelTab(firstTabID, domain.PanelKind)
	if h.plugin.manualClosed["parent-1"] {
		t.Fatal("仍有其他子智能体标签打开时，关闭单个标签不应置位 manualClosed")
	}
	h.app.Panels.PanelTabs = h.app.Panels.PanelTabs[1:]
	for len(h.app.Panels.PanelTabs) > 1 {
		id := h.app.Panels.PanelTabs[0].Id
		h.plugin.CleanupPanelTab(id, domain.PanelKind)
		h.app.Panels.PanelTabs = h.app.Panels.PanelTabs[1:]
	}
	lastID := h.app.Panels.PanelTabs[0].Id
	h.plugin.CleanupPanelTab(lastID, domain.PanelKind)
	if !h.plugin.manualClosed["parent-1"] {
		t.Fatal("关闭最后一个子智能体标签后应记录 manualClosed")
	}
}

func TestSubagentDuplicateTitleDisambiguationAndUnboundClaim(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()
	now := time.Now().UnixMilli()
	mZH := locales.In("zh-Hans")

	// 重名任务：不同角色优先用 @role 区分；同角色重名按创建顺序附带 #1 / #2。
	dupTasks := []domain.TaskRecord{
		{ID: "d-1", ParentID: "parent-1", SessionID: "c1", Agent: "explore", Description: "排查日志", State: domain.TaskRunning, CreatedAt: now - 3000},
		{ID: "d-2", ParentID: "parent-1", SessionID: "c2", Agent: "review", Description: "排查日志", State: domain.TaskRunning, CreatedAt: now - 2000},
		{ID: "d-3", ParentID: "parent-1", SessionID: "c3", Agent: "explore", Description: "排查日志", State: domain.TaskRunning, CreatedAt: now - 1000},
	}
	for _, tk := range dupTasks {
		if err := st.SaveTask(tk); err != nil {
			t.Fatal(err)
		}
		h.app.Views[tk.SessionID] = &state.SessionView{Id: tk.SessionID}
	}

	// 模拟从「+」面板目录连续打开 3 个未预先绑定任务的 subagents 顶层标签，应自动依次认领不同任务且标题互不撞车。
	h.app.Panels.PanelOpen = true
	h.app.Panels.PanelTabs = []*state.PanelTab{
		{Id: 101, Kind: domain.PanelKind},
		{Id: 102, Kind: domain.PanelKind},
		{Id: 103, Kind: domain.PanelKind},
	}
	h.app.Panels.ActivePanelTabID = 101

	got := make([]string, 0, 3)
	for _, tab := range h.app.Panels.PanelTabs {
		meta, ok := h.plugin.PanelTabMeta(tab.Id, domain.PanelKind, mZH)
		if !ok {
			t.Fatalf("tab %d PanelTabMeta 失败", tab.Id)
		}
		got = append(got, meta.Title)
	}
	want := []string{"排查日志 · @explore #1", "排查日志 · @review", "排查日志 · @explore #2"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("重名区分标题不符：got=%v want=%v", got, want)
		}
	}

	// 验证各自面板正文渲染的就是各自绑定的任务，互不串扰。
	tester := ui.NewTester(func() {
		pal := theme.Compute(false, theme.AccentBlue, 0.6)
		pal.Reduced = true
		theme.Bind(ui.NewSignal(pal))
		h.plugin.BuildPanelBody(mZH, stateplugins.PanelBodyReq{
			TabID: 102, Kind: domain.PanelKind, SessionID: "parent-1", CWD: h.wsDir, PanelW: 380, PanelH: 520,
		})
	}, 380, 520)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()
	if !tester.HasText("@review") || !tester.HasText("排查日志") {
		t.Fatalf("Tab 102 正文应渲染绑定的 @review 任务，texts=%q", tester.Texts())
	}
	assertCleanReactiveChildPane(t, tester)
}

func TestSubagentTogglePanelFocusesExistingTabWithoutDuplicating(t *testing.T) {
	h := newUITestHarness(t)
	st := h.plugin.Registry().Store()
	if err := st.SaveTask(domain.TaskRecord{
		ID: "sa-one", ParentID: "parent-1", SessionID: "child-run",
		Agent: "explore", Description: "核查美国AI实验室动态", State: domain.TaskRunning,
	}); err != nil {
		t.Fatal(err)
	}

	h.plugin.OpenPanelForTask("parent-1", "sa-one")
	saTabID := h.app.Panels.ActivePanelTabID

	// 切换到终端标签后按 ⌥⌘U（TogglePanel），应切回已有子智能体标签而不是再新建一个。
	h.app.Panels.NextPanelTabID++
	termTab := &state.PanelTab{Id: h.app.Panels.NextPanelTabID, Kind: state.PanelTerminal}
	h.app.Panels.PanelTabs = append(h.app.Panels.PanelTabs, termTab)
	h.app.Panels.ActivePanelTabID = termTab.Id

	h.plugin.TogglePanel()
	if !h.app.Panels.PanelOpen || h.app.Panels.ActivePanelTabID != saTabID || len(h.app.Panels.PanelTabs) != 2 {
		t.Fatalf("TogglePanel 应激活已有子智能体标签而不重复新建：open=%v active=%d want=%d tabs=%d",
			h.app.Panels.PanelOpen, h.app.Panels.ActivePanelTabID, saTabID, len(h.app.Panels.PanelTabs))
	}

	// 再按一次 TogglePanel 收起面板。
	h.plugin.TogglePanel()
	if h.app.Panels.PanelOpen {
		t.Fatal("已聚焦子智能体标签时再次 TogglePanel 应收起面板")
	}
}
