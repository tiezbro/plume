package shell

import (
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

// TestRegressionLocaleSwitchKeepsWindowView 锁定「切换语言不重建整窗视图」：
// MyGo 1.0 中任一挂载态构建体直接读取 c.Locale() / i18n.Locale()，都会在语言变化时销毁并重跑整窗根视图
// （构建体内创建的信号、展开的菜单与弹窗状态全部丢失）。各界面打开后切换语言，根视图只允许执行挂载时的那一次，
// 且文案须原地切换到新语言。
func TestRegressionLocaleSwitchKeepsWindowView(t *testing.T) {
	en := locales.In("en")
	cases := []struct {
		name  string
		open  func(t *testing.T, h *harness, sessionID string)
		wants []string // 切换到英文后画面上应原地出现的文案（为空则只校验根视图未重建）
	}{
		{
			name: "右侧面板开始页",
			open: func(t *testing.T, h *harness, _ string) {
				clickOrFatal(t, h, "打开面板")
			},
		},
		{
			name: "右侧面板终端",
			open: func(t *testing.T, h *harness, _ string) {
				clickOrFatal(t, h, "打开面板")
				clickOrFatal(t, h, "终端")
			},
		},
		{
			name: "设置通用页",
			open: func(t *testing.T, h *harness, _ string) {
				h.app.Settings.SettingsOpen = true
				h.app.Settings.SettingsSection = state.SecGeneral
				h.app.Signals.Notify()
				h.settle()
			},
		},
		{
			name: "删除会话对话框",
			open: func(t *testing.T, h *harness, sessionID string) {
				h.app.SessionList.ConfirmDelete = &state.SessionDeleteState{
					SessionID: sessionID, Title: "locale probe", HasWorktree: true,
					WorktreeBranch: "feat/x", WorktreeUncommitted: []string{"a.go"},
				}
				h.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
				h.settle()
			},
			wants: []string{en.SessionDeleteTitle()},
		},
		{
			name: "当前会话审批卡",
			open: func(t *testing.T, h *harness, sessionID string) {
				h.app.CurrentID = sessionID
				h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
					Req: agent.ApprovalRequest{
						ID: "ap-locale-1", SessionID: sessionID, ToolName: "bash",
						Title: "Run command?", AllowAlways: true,
					},
					RespCh:    make(chan agent.ApprovalDecision, 1),
					ExpiresAt: h.now().Add(3 * time.Minute),
				}}
				h.app.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
				h.settle()
			},
			wants: []string{en.ApprovalDeny(), en.ApprovalAllowAlways(), en.ApprovalAllowOnce(), en.ApprovalKindCommand()},
		},
		{
			name: "他话待审横幅",
			open: func(t *testing.T, h *harness, sessionID string) {
				h.app.CurrentID = sessionID
				h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
					Req: agent.ApprovalRequest{
						ID: "ap-locale-other", SessionID: "s-other", ToolName: "bash",
						Title: "Run other command?",
					},
					RespCh: make(chan agent.ApprovalDecision, 1),
				}}
				h.app.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
				h.settle()
			},
			wants: []string{en.ApprovalJumpButton()},
		},
		{
			name: "压缩与模型切换分隔行",
			open: func(t *testing.T, h *harness, sessionID string) {
				now := h.now()
				h.app.CurrentID = sessionID
				h.app.Views[sessionID] = &state.SessionView{
					Messages: []*state.ChatMessage{
						{Id: 1, Seq: 0, Mine: true, Text: "q1", Done: true, CreatedAt: now},
						{Id: 2, Seq: 1, Mine: false, ModelID: "m1", Text: "a1", Done: true, CreatedAt: now, FinishedAt: now},
						{Id: 3, Seq: 2, Mine: false, ModelID: "m2", Text: "a2", Done: true, CreatedAt: now, FinishedAt: now},
					},
					CompactionRuns: []session.CompactionRun{
						{ID: "cmp-locale", Status: "done", Via: "fork", BeforeMsgs: 12, AfterMsgs: 4, AfterSeq: 1},
					},
				}
				h.app.Signals.Notify(kit.DomainChat)
				h.settle()
			},
			wants: []string{en.CompactDoneSummary(12, 4), en.ModelSwitchDivider("m1", "m2")},
		},
		{
			name: "统一计划草案卡与右侧总览",
			open: func(t *testing.T, h *harness, sessionID string) {
				now := h.now()
				h.app.CurrentID = sessionID
				h.app.Views[sessionID] = &state.SessionView{
					Id: sessionID,
					Messages: []*state.ChatMessage{
						{Id: 1, Seq: 0, Mine: true, Text: "make a plan", Done: true, CreatedAt: now},
					},
				}
				h.app.AgentRuntime.Workflow.EnsureInit()
				h.app.AgentRuntime.Workflow.Plans.LoadDraft(sessionID, "req-locale-plan", &corewf.UnifiedPlan{
					PlanID:    "plan-locale",
					SessionID: sessionID,
					Title:     "Locale Switch Plan",
					Goal:      "Verify zero-rebuild plan labels",
					ModelName: "Claude Sonnet 4.6",
					Phase:     corewf.PhaseDraft,
					Steps: []corewf.PlanStep{
						{
							ID:        "s1",
							Title:     "Wire reactive LabelsFunc",
							Suggested: true,
							Files:     []string{"a.go", "b.go"},
							Comments:  []string{"check zero rebuild"},
							State:     corewf.TodoPending,
						},
					},
				})
				h.app.AgentRuntime.Workflow.Plans.OpenOverviewView(sessionID)
				turnhost.OpenPlanPanel(&h.app.App, h.app.panelCtrl, &h.app.panels.plan, sessionID, "req-locale-plan", "Locale Switch Plan", "", "")
				h.app.Signals.Notify(kit.DomainChat, kit.DomainPanel, kit.DomainOverlays)
				h.settle()
			},
			wants: []string{
				en.TodoPlanTitle(),
				en.PlanDraftAddStep(),
				en.PlanDraftKeepPlanning(),
				en.PlanDraftApprove(),
				// #008 移除右侧「总览」Tab 监控后台后统一展示极简节点详情页，校验其全部响应式标题与计数原地切英文。
				en.PlanDetailStepCounter(1, 1),
				en.PlanNodeTitleLabel(),
				en.PlanNodeDesignHeading(),
				en.PlanNodeFilesHeading(),
				en.PlanNodeCommentsHeading(),
			},
		},
		{
			name: "关联会话投递行与代管横幅",
			open: func(t *testing.T, h *harness, sessionID string) {
				now := h.now()
				h.app.CurrentID = sessionID
				h.app.AgentRuntime.Steward = state.StewardBannerState{Active: true, DisplayName: "Keeper"}
				h.app.Views[sessionID] = &state.SessionView{
					Id: sessionID,
					Messages: []*state.ChatMessage{
						{Id: 1, Seq: 0, Mine: true, Text: "start", Done: true, CreatedAt: now},
						{
							Id: 2, Seq: 1, Mine: false, Done: true, CreatedAt: now, FinishedAt: now,
							ToolCalls: []*state.ToolCallEntry{{Id: "tc-1", Name: "bash", Done: true, AnsweredBy: "Keeper"}},
						},
						{
							Id: 3, Seq: 2, Mine: true, Done: true, CreatedAt: now,
							Delivery: &session.RecordDeliveryMeta{Kind: "report", SourceSession: "s-child", Summary: "Audit done", Status: "incomplete"},
						},
					},
				}
				h.app.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
				h.settle()
			},
			wants: []string{
				en.DeliveryFromLinkedSession(),
				en.DeliveryOutcomeIncomplete(),
				en.CollabAnsweredBy("Keeper"),
				en.StewardActiveNotice("Keeper"),
				en.StewardStopButton(),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			h.tester.SetLocale("zh-Hans")
			t.Cleanup(func() { h.tester.SetLocale("") })
			sum := session.Summary{ID: "s-locale", Title: "locale probe", UpdatedAt: time.Now().UnixMilli()}
			h.app.Sessions = []session.Summary{sum}
			h.app.Signals.Notify()
			h.settle()

			tc.open(t, h, sum.ID)
			before := h.viewRuns

			h.tester.SetLocale("en")
			h.settle()

			if h.viewRuns != before {
				t.Fatalf("切换语言后整窗根视图被重建：执行次数 %d -> %d（某个挂载态构建体直接读取了语言）", before, h.viewRuns)
			}
			for _, want := range tc.wants {
				if want != "" && !h.tester.HasText(want) {
					t.Fatalf("切换语言后文案应原地更新为 %q，画面上是 %q", want, h.tester.Texts())
				}
			}
		})
	}
}

func clickOrFatal(t *testing.T, h *harness, label string) {
	t.Helper()
	if err := h.tester.Click(label); err != nil {
		t.Fatalf("点击 %q 失败：%v", label, err)
	}
	h.settle()
}
