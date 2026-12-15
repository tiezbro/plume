// subagent_tabs_test.go 验证子智能体多标签页独立绑定、自动生成任务标题、重名区分、精准未读点与尾标签关闭抑制态。
package turnhost

import (
	"strings"
	"testing"
	"time"

	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
)

func TestSubagentMultiTabsAutoTitlesAndDisambiguation(t *testing.T) {
	b := NewSubagentTabBinder()
	now := time.Now().UnixMilli()
	mZH, mEN := locales.In("zh-Hans"), locales.In("en")

	// 1. 无任务时标题统一为「子智能体 / Sub-agents」。
	emptyZH := b.BuildPanelTabMeta(99, "parent-1", "", 0, nil, nil, nil, mZH)
	if emptyZH.Title != "子智能体" || strings.Contains(emptyZH.Title, "子 Agent") {
		t.Fatalf("空态中文标签标题应为「子智能体」，got=%+v", emptyZH)
	}
	emptyEN := b.BuildPanelTabMeta(99, "parent-1", "", 0, nil, nil, nil, mEN)
	if emptyEN.Title != "Sub-agents" {
		t.Fatalf("空态英文标签标题应为 Sub-agents，got=%+v", emptyEN)
	}

	// 2. 4 路并发子智能体：Description / Prompt 首句提炼 / @agent 回退 + 精准待审批 Unread 与 Tooltip。
	tasks := []delivery.TaskRecord{
		{ID: "sa-us", ParentSessionID: "parent-1", ChildSessionID: "child-us", Agent: "explore", Description: "核查美国AI实验室动态", State: delivery.TaskRunning, CreatedAt: now - 4000, StartedAt: now - 4000},
		{ID: "sa-cn", ParentSessionID: "parent-1", ChildSessionID: "child-cn", Agent: "explore", Description: "核查中国AI行业动态", State: delivery.TaskRunning, CreatedAt: now - 3000, StartedAt: now - 3000},
		{ID: "sa-chip", ParentSessionID: "parent-1", ChildSessionID: "child-chip", Agent: "review", Description: "", Prompt: "## 分析 AI 芯片与算力新闻。\n\n给出结构化摘要。", State: delivery.TaskRunning, CreatedAt: now - 2000, StartedAt: now - 2000},
		{ID: "sa-fallback", ParentSessionID: "parent-1", ChildSessionID: "child-fb", Agent: "verify", Description: "", Prompt: "", State: delivery.TaskDone, CreatedAt: now - 1000, FinishedAt: now - 500},
	}
	tabIDs := []int{11, 12, 13, 14}
	for i, tk := range tasks {
		b.BindTab(tabIDs[i], "parent-1", tk.ID)
	}
	pendingFn := func(childSID string) (bool, string) {
		if childSID == "child-cn" {
			return true, "检索中文新闻"
		}
		return false, ""
	}

	wantTitles := []string{"核查美国AI实验室动态", "核查中国AI行业动态", "分析 AI 芯片与算力新闻", "@verify"}
	wantUnread := []bool{false, true, false, false}
	for i, id := range tabIDs {
		meta := b.BuildPanelTabMeta(id, "parent-1", "", tabIDs[0], tabIDs, tasks, pendingFn, mZH)
		if meta.Title != wantTitles[i] {
			t.Fatalf("第 %d 个标签标题错误：got=%q want=%q", i, meta.Title, wantTitles[i])
		}
		if meta.Unread != wantUnread[i] {
			t.Fatalf("第 %d 个标签 Unread 错误：got=%v want=%v", i, meta.Unread, wantUnread[i])
		}
		if !strings.Contains(meta.Tooltip, wantTitles[i]) {
			t.Fatalf("第 %d 个标签 Tooltip 应包含完整标题，got=%q", i, meta.Tooltip)
		}
	}
	metaCN := b.BuildPanelTabMeta(12, "parent-1", "", 11, tabIDs, tasks, pendingFn, mZH)
	if !strings.Contains(metaCN.Tooltip, "检索中文新闻") {
		t.Fatalf("待审批标签 Tooltip 应包含审批内容，got=%q", metaCN.Tooltip)
	}

	// 3. 关闭单个标签不置位 manualClosed，关闭最后一个标签才记录 manualClosed。
	b.CleanupTab(11, "parent-1", true)
	if b.IsManualClosed("parent-1") {
		t.Fatal("仍有其他子智能体标签时不应置位 manualClosed")
	}
	b.CleanupTab(14, "parent-1", false)
	if !b.IsManualClosed("parent-1") {
		t.Fatal("关闭最后一个子智能体标签后应置位 manualClosed")
	}
}

func TestSubagentDuplicateTitleDisambiguationAndUnboundClaim(t *testing.T) {
	b := NewSubagentTabBinder()
	now := time.Now().UnixMilli()
	mZH := locales.In("zh-Hans")

	dupTasks := []delivery.TaskRecord{
		{ID: "d-1", ParentSessionID: "parent-1", ChildSessionID: "c1", Agent: "explore", Description: "排查日志", State: delivery.TaskRunning, CreatedAt: now - 3000},
		{ID: "d-2", ParentSessionID: "parent-1", ChildSessionID: "c2", Agent: "review", Description: "排查日志", State: delivery.TaskRunning, CreatedAt: now - 2000},
		{ID: "d-3", ParentSessionID: "parent-1", ChildSessionID: "c3", Agent: "explore", Description: "排查日志", State: delivery.TaskRunning, CreatedAt: now - 1000},
	}
	siblings := []int{101, 102, 103}
	got := make([]string, 0, 3)
	for _, id := range siblings {
		meta := b.BuildPanelTabMeta(id, "parent-1", "", 101, siblings, dupTasks, nil, mZH)
		got = append(got, meta.Title)
	}
	want := []string{"排查日志 · @explore #1", "排查日志 · @review", "排查日志 · @explore #2"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("重名区分标题不符：got=%v want=%v", got, want)
		}
	}
}
