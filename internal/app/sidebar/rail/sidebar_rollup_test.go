package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestSidebarSubsessionFilterSpawnedNestingAndStatusRollup(t *testing.T) {
	now := time.Now().UnixMilli()
	var opened []string
	a := &state.App{
		SidebarOpen: true,
		CurrentID:   "s-idle",
		Views: map[string]*state.SessionView{
			"s-run":      {Id: "s-run", Cancel: func() {}},
			"sub-active": {Id: "sub-active", Cancel: func() {}},
		},
		Sessions: []session.Summary{
			{ID: "s-idle", Title: "空闲主会话", MessageCount: 2, CreatedAt: now - 50_000, UpdatedAt: now - 50_000},
			{ID: "s-run", Title: "正在运行会话", MessageCount: 2, CreatedAt: now - 40_000, UpdatedAt: now - 10_000},
			{ID: "s-parent", Title: "派生父会话", MessageCount: 2, CreatedAt: now - 30_000, UpdatedAt: now - 20_000},
			// 顶层 SpawnedFromMeta 派生会话（非隐藏子会话），按 CreatedAt 升序嵌套在 s-parent 下。
			{ID: "s-spawn-2", Title: "较晚派生会话", SpawnedFromMeta: &session.SpawnedFromInfo{SessionID: "s-parent"}, MessageCount: 1, CreatedAt: now - 10_000, UpdatedAt: now - 5_000},
			{ID: "s-spawn-1", Title: "较早派生会话", SpawnedFromMeta: &session.SpawnedFromInfo{SessionID: "s-parent"}, MessageCount: 1, CreatedAt: now - 20_000, UpdatedAt: now - 15_000},
			// 隐藏子会话（subagent / sidechat）：严禁单独出现在侧栏，但状态必须冒泡至父会话 s-parent。
			{ID: "sub-active", Title: "隐藏子智能体", ParentSessionID: "s-parent", Owner: "plume.subagents", MessageCount: 3, CreatedAt: now - 12_000, UpdatedAt: now - 3_000},
			{ID: "sub-side", Title: "隐藏侧边聊", ParentSessionID: "s-parent", Owner: "plume.side-chat", MessageCount: 2, CreatedAt: now - 11_000, UpdatedAt: now - 2_000},
		},
		SessionList: sidebarsess.NewSessionListState(),
	}
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "ap-sub", SessionID: "sub-side", ToolName: "bash"}},
	}
	sessHost := &sidebarsess.Host{
		HasAnyOverlayOpen: func() bool { return false },
		HasPendingApprovalForSession: func(sid string) bool {
			for _, pa := range a.AgentRuntime.Approvals {
				if pa.Req.SessionID == sid {
					return true
				}
			}
			return false
		},
	}
	h := &Host{
		Sessions: sessHost,
		OpenSession: func(sid string) {
			opened = append(opened, sid)
			a.CurrentID = sid
			sidebarsess.MarkSessionViewed(a, sessHost, sid)
		},
		IsSessionHighlightedInSidebar: func(sid string) bool { return sid == a.CurrentID },
	}

	// 1. 验证子会话过滤与顶层 SpawnedFrom 会话按 CreatedAt 升序嵌套展开。
	groups := sidebarsess.SidebarGroups(a, sessHost)
	for _, s := range groups.Loose {
		if s.ID == "sub-active" || s.ID == "sub-side" {
			t.Fatalf("隐藏子会话不应出现在侧栏分组中：%s", s.ID)
		}
	}
	var parentNode *state.SessionTreeNode
	for i := range groups.LooseTree {
		if groups.LooseTree[i].Summary.ID == "s-parent" {
			parentNode = &groups.LooseTree[i]
			break
		}
	}
	if parentNode == nil {
		t.Fatalf("未在散聊树中找到 s-parent：%+v", groups.LooseTree)
	}
	if len(parentNode.Children) != 2 || parentNode.Children[0].ID != "s-spawn-1" || parentNode.Children[1].ID != "s-spawn-2" {
		t.Fatalf("顶层 SpawnedFrom 会话应保留在同分组并按 CreatedAt 升序嵌套：%+v", parentNode.Children)
	}

	// 2. 验证状态优先级冒泡：waiting > running > failed > done。
	rollup := sidebarsess.SessionStatusRollup(a, sessHost, "s-parent")
	if rollup.Mark != sidebarsess.GroupMarkApproval || rollup.WaitingCount != 1 || rollup.RunningCount != 1 {
		t.Fatalf("父会话应汇聚子会话待审批与运行状态且优先 waiting，got=%+v", rollup)
	}
	grpMark, grpCount := sidebarsess.GroupActivityOf(a, sessHost, groups.Loose)
	if grpMark != sidebarsess.GroupMarkApproval || grpCount != 1 {
		t.Fatalf("折叠分组徽章应经子会话冒泡为 GroupMarkApproval(1)，got=(%q,%d)", grpMark, grpCount)
	}

	// 清除子会话审批后降级为 GroupMarkRunning（来自隐藏子会话 sub-active）。
	a.AgentRuntime.Approvals = nil
	rollupRun := sidebarsess.SessionStatusRollup(a, sessHost, "s-parent")
	if rollupRun.Mark != sidebarsess.GroupMarkRunning || rollupRun.RunningCount != 1 {
		t.Fatalf("清除子会话审批后应降级为 GroupMarkRunning，got=%+v", rollupRun)
	}

	// 停止 sub-active 后设 sub-side 为 failed、s-parent 为 done，验证 failed > done。
	delete(a.Views, "sub-active")
	sidebarsess.SetSessionActivity(a, "s-parent", state.ActivityDone)
	sidebarsess.SetSessionActivity(a, "sub-side", state.ActivityFailed)
	if got := sidebarsess.SessionStatusRollup(a, sessHost, "s-parent").Mark; got != sidebarsess.GroupMarkFailed {
		t.Fatalf("状态优先级应遵循 failed > done，got=%q", got)
	}
	// 清掉 sub-side 失败后降级为 done。
	sidebarsess.SetSessionActivity(a, "sub-side", state.ActivityNone)
	if got := sidebarsess.SessionStatusRollup(a, sessHost, "s-parent").Mark; got != sidebarsess.GroupMarkDone {
		t.Fatalf("无失败时应降级为 done，got=%q", got)
	}

	// 恢复子会话待审批，验证侧栏真渲染：不恢复「进行中」分区（遵循 4447191e）、隐藏子会话不可见、折叠「聊天」分组展示待审批徽章。
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "ap-sub", SessionID: "sub-side", ToolName: "bash"}},
	}
	a.Prefs.CollapsedSections = []string{state.SectionKeyRecent}

	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(260), s.Height(540)).Children(func() {
			BuildSidebar(a, h, 260, 1, 0)
		})
	}, 280, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()
	tester.Frame()

	if tester.HasText("进行中") {
		t.Fatalf("应遵循 4447191e 不恢复侧栏顶部「进行中」分区，画面=%q", tester.Texts())
	}
	if tester.HasText("隐藏子智能体") || tester.HasText("隐藏侧边聊") {
		t.Fatalf("隐藏子会话标题不应出现在侧栏中，画面=%q", tester.Texts())
	}
	if _, ok := tester.Find(locales.In("zh-Hans").SidebarGroupApproval(1)); !ok {
		t.Fatalf("折叠「聊天」分组应经子会话审批冒泡展示待批准徽章，AccessAll=%+v", tester.AccessAll())
	}

	// 展开「聊天」分组，推进折叠展开动效并验证嵌套顶层 SpawnedFrom 会话可见且点击父会话正常跳转。
	a.Prefs.CollapsedSections = nil
	a.Signals.Notify(kit.DomainSidebar)
	tester.Frame()
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("较早派生会话") || !tester.HasText("较晚派生会话") {
		t.Fatalf("展开后应渲染顶层 SpawnedFrom 嵌套会话，画面=%q", tester.Texts())
	}
	if err := tester.Click("派生父会话"); err != nil {
		t.Fatalf("点击父会话失败: %v", err)
	}
	if len(opened) != 1 || opened[0] != "s-parent" {
		t.Fatalf("点击父会话应触发 OpenSession(s-parent)，actual=%v", opened)
	}
	assertCleanRailSignals(t, tester)
}
