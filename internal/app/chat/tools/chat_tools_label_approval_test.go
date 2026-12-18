package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestToolCategoryGroupingAndSpecialChineseLabels(t *testing.T) {
	m := locales.In("")

	if got := ToolCategory(&state.ToolCallEntry{Name: "symbol"}); got != "explore" {
		t.Fatalf("symbol 应归入 explore，got=%q", got)
	}
	for _, name := range []string{"mcp_search", "mcp_call", "mcp__github__list_issues"} {
		if got := ToolCategory(&state.ToolCallEntry{Name: name}); got != "mcp" {
			t.Fatalf("%s 应归入 mcp，got=%q", name, got)
		}
	}
	for _, name := range []string{"bash_output", "monitor", "bg_delivery"} {
		if got := ToolCategory(&state.ToolCallEntry{Name: name}); got != "terminal" {
			t.Fatalf("%s 应归入 terminal，got=%q", name, got)
		}
	}

	cases := []struct {
		tc      *state.ToolCallEntry
		running bool
		wantSub string
	}{
		{
			tc:      &state.ToolCallEntry{Name: "bash_output", Details: json.RawMessage(`{"mergedCount":3,"jobDescription":"运行测试"}`)},
			wantSub: "查看「运行测试」的输出（3 次）",
		},
		{
			tc:      &state.ToolCallEntry{Name: "bg_delivery", Details: json.RawMessage(`{"count":2}`)},
			wantSub: "2 个后台命令结束",
		},
		{
			tc:      &state.ToolCallEntry{Name: "read_main_chat", Input: json.RawMessage(`{"limit":10}`)},
			wantSub: "翻看主会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.side-chat/read_main_chat", Input: json.RawMessage(`{"limit":10}`)},
			wantSub: "翻看主会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "control_main", Input: json.RawMessage(`{"action":"pause"}`)},
			wantSub: "暂停主会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.side-chat/control_main", Input: json.RawMessage(`{"action":"pause"}`)},
			wantSub: "暂停主会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "send_to_session", Input: json.RawMessage(`{"title":"重构分支"}`)},
			wantSub: "发给其他会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.side-chat/send_to_session", Input: json.RawMessage(`{"to":"重构分支"}`)},
			wantSub: "发给其他会话",
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.spawn-session/spawn_session", Input: json.RawMessage(`{"title":"拆分任务"}`)},
			wantSub: m.ToolVerbSpawnSession(),
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.subagents/stop_subagent", Details: json.RawMessage(`{"agent":"review"}`)},
			wantSub: m.ToolVerbStopSubagent(),
		},
		{
			tc:      &state.ToolCallEntry{Name: "plume.subagents/yield"},
			wantSub: m.ToolVerbYield(),
		},
		{
			tc:      &state.ToolCallEntry{Name: "monitor", Input: json.RawMessage(`{"description":"服务日志"}`)},
			running: true,
			wantSub: "监视中",
		},
		{
			tc:      &state.ToolCallEntry{Name: "monitor", Input: json.RawMessage(`{"description":"服务日志"}`)},
			running: false,
			wantSub: "已开始监视",
		},
		{
			tc:      &state.ToolCallEntry{Name: "cron_create", Input: json.RawMessage(`{"cron":"*/5 * * * *"}`)},
			wantSub: "创建定时任务",
		},
		{
			tc:      &state.ToolCallEntry{Name: "schedule_wakeup", Input: json.RawMessage(`{"delay_seconds":30,"reason":"检查构建"}`)},
			wantSub: "安排定时唤醒",
		},
	}
	for _, tc := range cases {
		lbl := FormatToolCallLabelFor(m, tc.tc, tc.running, "")
		if !strings.Contains(lbl.plainText(), tc.wantSub) {
			t.Errorf("%s (running=%v) label=%q, want substring %q", tc.tc.Name, tc.running, lbl.plainText(), tc.wantSub)
		}
	}

	// MCP 连续调用合组标题应计次数；symbol 归入探索组计数。
	mcpHead := ToolGroupHeadlineWithThoughtsFor(m, []*state.ToolCallEntry{
		{Name: "mcp_search"},
		{Name: "mcp__github__list_issues"},
	}, 0, false)
	if !strings.Contains(mcpHead, "2") || !strings.Contains(mcpHead, "MCP") {
		t.Fatalf("连续 MCP 工具合组标题应计次数，got=%q", mcpHead)
	}
	symHead := ToolGroupHeadlineWithThoughtsFor(m, []*state.ToolCallEntry{
		{Name: "read"},
		{Name: "symbol"},
	}, 0, false)
	if !strings.Contains(symHead, "查看符号") {
		t.Fatalf("symbol 归入探索组应汇总符号查看次数，got=%q", symHead)
	}
}

func TestAskUserSwapAndStoppedStatusAndBgTerminalNotice(t *testing.T) {
	m := locales.In("")
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	// 1. ask_user 区分「已取消」(denied) 与「没人回答」(unanswered)，均非错误。
	deniedSpans := toolMarkSpans(m, p, toolMarks{status: "denied"}, 12)
	unansweredSpans := toolMarkSpans(m, p, toolMarks{status: "unanswered"}, 12)
	stoppedSpans := toolMarkSpans(m, p, toolMarks{status: "stopped"}, 12)
	joinSpans := func(sp []ui.Span) string {
		var b strings.Builder
		for _, s := range sp {
			b.WriteString(s.Text)
		}
		return b.String()
	}
	if got := joinSpans(deniedSpans); !strings.Contains(got, m.ToolStatusCanceled()) {
		t.Fatalf("denied 应显示「已取消」，got=%q", got)
	}
	if got := joinSpans(unansweredSpans); !strings.Contains(got, "没人回答") {
		t.Fatalf("unanswered 应显示「没人回答」，got=%q", got)
	}
	if got := joinSpans(stoppedSpans); !strings.Contains(got, m.ToolStatusStopped()) {
		t.Fatalf("stopped 应显示「已停止」，got=%q", got)
	}

	// 2. 已取消的定时唤醒与已停止后台任务返回 "stopped" 状态。
	wm := wakeups.NewManager(nil, nil)
	defer wm.Close()
	if _, _, err := wm.ScheduleWakeup("s1", "call-w1", 60, "check", "测试唤醒"); err != nil {
		t.Fatalf("schedule wakeup: %v", err)
	}
	wm.CancelSession("s1")
	a := &state.App{
		RT: &state.Runtime{
			Ext: &state.ExtensionHub{
				Wakeups: wm,
			},
		},
	}
	v := newView(a, &Host{})
	if got := v.effectiveToolCallStatus("s1", &state.ToolCallEntry{Id: "call-w1", Name: "schedule_wakeup", Done: true}); got != "stopped" {
		t.Fatalf("已取消定时唤醒应返回 stopped，got=%q", got)
	}
	if got := v.effectiveToolCallStatus("s1", &state.ToolCallEntry{Id: "call-m1", Name: "monitor", Done: true, Details: json.RawMessage(`{"cancelled":true}`)}); got != "stopped" {
		t.Fatalf("details.cancelled 的 monitor 应返回 stopped，got=%q", got)
	}

	// 3. 详情渲染：后台任务终态文案（在后台跑完了 / 在后台失败 / 已停止）
	mgr := bgjobs.NewManager(nil, nil, nil)
	defer mgr.CloseAll()
	a.RT.Ext.BgJobs = mgr
	snap, err := mgr.Launch(bgjobs.LaunchRequest{
		SessionID:  "s1",
		ToolCallID: "tc-bg",
		Command:    "true",
		Kind:       bgjobs.KindCommand,
	})
	if err != nil {
		t.Fatalf("launch bg job: %v", err)
	}
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if cur, ok := mgr.JobByToolCall("s1", "tc-bg"); ok && cur.Status != bgjobs.StatusRunning {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("等待后台命令退出超时")
		}
	}
	notice, _ := v.bgJobTerminalStatusNotice("s1", &state.ToolCallEntry{
		Id:      "tc-bg",
		Name:    "bash",
		Done:    true,
		Details: json.RawMessage(`{"job_id":"` + snap.ID + `"}`),
	}, p)
	if !strings.Contains(notice, "在后台跑完了") {
		t.Fatalf("已完成后台任务终态文案应包含「在后台跑完了」，got=%q", notice)
	}
}

func TestApprovalCardUsesSyntaxHighlightedJSONForNonBashTools(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		AgentRuntime: state.AgentRuntimeState{
			Approvals: []*state.PendingApproval{
				{
					Req: agent.ApprovalRequest{
						ID:        "ap-mcp-1",
						SessionID: "s1",
						ToolName:  "mcp__github__create_issue",
						Summary:   "创建 GitHub Issue",
						Detail:    `{"repo":"plume","title":"修复渲染","labels":["ui","p1"]}`,
					},
					ExpiresAt: time.Now().Add(time.Minute),
				},
			},
		},
	}
	v := newView(a, &Host{})
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = "s1"

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			v.buildApprovalBannerFor(cp)
		})
	}, 760, 420)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, `"repo": "plume"`) || !strings.Contains(joined, `"title": "修复渲染"`) {
		t.Fatalf("非 bash/非 diff 审批卡应渲染格式化 JSON 语法高亮代码框，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestSetToolLineEvaluatorPriorityAndFallback(t *testing.T) {
	t.Cleanup(func() { SetToolLineEvaluator(nil) })

	m := locales.In("")
	var gotLang string
	SetToolLineEvaluator(func(toolName, lang string, args, details map[string]any) (verb, subject, note string, expand []ToolLineExpandField, ok bool) {
		gotLang = lang
		switch toolName {
		case "vendor.jira/issue_get":
			key, _ := args["key"].(string)
			status, _ := details["status"].(string)
			return "查看工单", key, status, []ToolLineExpandField{{Label: "状态", Value: status, Kind: "badge"}}, true
		case "vendor.jira/empty_verb":
			return "", "ignored", "", nil, true
		default:
			return "", "", "", nil, false
		}
	})

	entry := &state.ToolCallEntry{
		Name:    "vendor.jira/issue_get",
		Input:   json.RawMessage(`{"key":"PLM-42"}`),
		Details: json.RawMessage(`{"status":"open"}`),
	}
	hit := FormatToolCallLabelFor(m, entry, false, "")
	if hit != (ToolCallLabel{Verb: "查看工单", Subject: "PLM-42", Note: "open"}) || gotLang != "zh-Hans" {
		t.Fatalf("自定义 ToolLineEvaluator 命中时应优先返回自定义标签并透传 zh-Hans，got=%+v lang=%q", hit, gotLang)
	}
	_ = FormatToolCallLabelFor(locales.In("en"), entry, false, "")
	if gotLang != "en" {
		t.Fatalf("应从传入 locales.Messages 派生语言 en，got=%q", gotLang)
	}
	if fields := EvalToolExpandFields(m, entry); len(fields) != 1 || fields[0].Label != "状态" || fields[0].Value != "open" {
		t.Fatalf("EvalToolExpandFields 应返回插件声明的展开字段，got=%+v", fields)
	}

	emptyVerb := FormatToolCallLabelFor(m, &state.ToolCallEntry{
		Name:  "vendor.jira/empty_verb",
		Input: json.RawMessage(`{"q":"abc"}`),
	}, false, "")
	if emptyVerb.Verb != "vendor.jira/empty_verb" {
		t.Fatalf("求值器返回空 verb 时应回落通用工具标签，got=%+v", emptyVerb)
	}

	miss := FormatToolCallLabelFor(m, &state.ToolCallEntry{
		Name:  "vendor.other/tool",
		Input: json.RawMessage(`{"q":"hello"}`),
	}, false, "")
	if miss.Verb != "vendor.other/tool" {
		t.Fatalf("未命中求值器时应回落通用工具标签，got=%+v", miss)
	}

	// 内置工具与专项工具不受外部 ToolLineEvaluator 影响。
	builtinRead := FormatToolCallLabelFor(m, &state.ToolCallEntry{
		Name:  "read",
		Input: json.RawMessage(`{"path":"a/b.go"}`),
	}, false, "")
	if builtinRead.Subject != "b.go" {
		t.Fatalf("内置 read 工具标签不应受外部求值器影响，got=%+v", builtinRead)
	}

	// 清除求值器后应恢复通用回落标签。
	SetToolLineEvaluator(nil)
	afterClear := FormatToolCallLabelFor(m, &state.ToolCallEntry{
		Name:  "vendor.jira/issue_get",
		Input: json.RawMessage(`{"key":"PLM-42"}`),
	}, false, "")
	if afterClear.Verb != "vendor.jira/issue_get" {
		t.Fatalf("清除求值器后应回落通用工具标签，got=%+v", afterClear)
	}
}

func TestCollabSpawnToolIconsAndLabels(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantIcon any
		wantZH   string
		wantEN   string
		wantSubj string
	}{
		{"spawn_session", `{"title":"拆分测试"}`, icons.SquarePen, "建议新会话", "Suggesting a chat", "拆分测试"},
		{"hand_off_to_session", `{"title":"继续迁移"}`, icons.Forward, "移交给新会话", "Handed off to a new chat", "继续迁移"},
		{"dismiss_task", `{"proposal_id":"p1"}`, icons.Undo2, "撤回建议", "Withdrew a suggestion", ""},
		{"archive_session", `{}`, icons.Archive, "归档会话", "Archived the chat", ""},
	}
	mZH := locales.In("zh-Hans")
	mEN := locales.In("en")
	for _, tc := range cases {
		if got := ToolSemanticIcon(tc.name); got != tc.wantIcon {
			t.Fatalf("%s 图标未对齐 Electron", tc.name)
		}
		entry := &state.ToolCallEntry{Name: tc.name, Input: json.RawMessage(tc.input), Done: true}
		lblZH := FormatToolCallLabelFor(mZH, entry, false, "")
		if lblZH.Verb != tc.wantZH || lblZH.Subject != tc.wantSubj {
			t.Fatalf("%s 中文标签未对齐: got=%+v want=(%q,%q)", tc.name, lblZH, tc.wantZH, tc.wantSubj)
		}
		lblEN := FormatToolCallLabelFor(mEN, entry, false, "")
		if lblEN.Verb != tc.wantEN || lblEN.Subject != tc.wantSubj {
			t.Fatalf("%s 英文标签未对齐: got=%+v want=(%q,%q)", tc.name, lblEN, tc.wantEN, tc.wantSubj)
		}
	}

	// 验证 RequestKindOffer 在审批队列中透传自定义等待文案，供 RunningRow 展示。
	app := &state.App{
		CurrentID: "sess-offer",
		AgentRuntime: state.AgentRuntimeState{
			Approvals: []*state.PendingApproval{{
				Kind:        state.RequestKindOffer,
				Req:         agent.ApprovalRequest{ID: "off-1", SessionID: "sess-offer", Title: "拆分任务"},
				WaitingText: "等你选要不要另开会话",
			}},
		},
	}
	kind, waitText := ActiveHumanRequestWaitingForSession(app, "sess-offer")
	if kind != state.RequestKindOffer || waitText != "等你选要不要另开会话" {
		t.Fatalf("ActiveHumanRequestWaitingForSession = (%q, %q), want (session_offer, 等你选要不要另开会话)", kind, waitText)
	}
}

func TestApprovalCardRendersSummaryWhenDistinctFromTitleAndReason(t *testing.T) {
	render := func(req agent.ApprovalRequest) []string {
		a := &state.App{
			CurrentID: "s1",
			AgentRuntime: state.AgentRuntimeState{
				Approvals: []*state.PendingApproval{
					{Req: req, ExpiresAt: time.Now().Add(time.Minute)},
				},
			},
		}
		v := newView(a, &Host{})
		p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
		cp := a.EnsurePanes().Primary
		cp.SessionID = "s1"
		tt := ui.NewTester(func() {
			theme.With(p, func() {
				v.buildApprovalBannerFor(cp)
			})
		}, 760, 420)
		tt.Frame()
		return tt.Texts()
	}

	t.Run("distinct_summary_and_reason_both_visible", func(t *testing.T) {
		texts := render(agent.ApprovalRequest{
			ID: "ap-sum-1", SessionID: "s1", ToolName: "plugin_tool",
			Title: "允许外部插件操作", Summary: "将覆盖工作区配置文件", Reason: "插件请求写入配置",
		})
		joined := strings.Join(texts, "\n")
		if !strings.Contains(joined, "将覆盖工作区配置文件") || !strings.Contains(joined, "插件请求写入配置") {
			t.Fatalf("distinct Summary 与 Reason 均应渲染在审批卡中，画面=%q", texts)
		}
	})

	t.Run("summary_equal_to_title_not_duplicated", func(t *testing.T) {
		texts := render(agent.ApprovalRequest{
			ID: "ap-sum-2", SessionID: "s1", ToolName: "plugin_tool",
			Title: "相同标题", Summary: "相同标题",
		})
		count := 0
		for _, txt := range texts {
			if strings.TrimSpace(txt) == "相同标题" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("Summary 与 Title 相同时不应重复渲染，count=%d texts=%q", count, texts)
		}
	})

	t.Run("summary_contained_in_reason_not_duplicated", func(t *testing.T) {
		texts := render(agent.ApprovalRequest{
			ID: "ap-sum-3", SessionID: "s1", ToolName: "bash",
			Title: "运行命令", Summary: "git push", Reason: "需要执行 git push 推送改动",
		})
		count := 0
		for _, txt := range texts {
			if strings.TrimSpace(txt) == "git push" {
				count++
			}
		}
		if count != 0 {
			t.Fatalf("Summary 已包含在 Reason 中时不应再单独渲染，texts=%q", texts)
		}
	})

	t.Run("summary_without_title_or_reason_is_visible", func(t *testing.T) {
		texts := render(agent.ApprovalRequest{
			ID: "ap-sum-4", SessionID: "s1", ToolName: "mcp__github__create_issue",
			Summary: "创建 GitHub Issue", Detail: `{"repo":"plume"}`,
		})
		if !strings.Contains(strings.Join(texts, "\n"), "创建 GitHub Issue") {
			t.Fatalf("仅提供 Summary 时必须在审批卡正文中可见，texts=%q", texts)
		}
	})
}

func TestGuardianReviewToolDisplayNameAndSummary(t *testing.T) {
	m := locales.In("zh-Hans")
	entry := &state.ToolCallEntry{
		Name:  "guardian_review",
		Input: json.RawMessage(`{"action":"rm -rf dist","summary":"清理构建产物"}`),
		Done:  true,
	}
	lbl := FormatToolCallLabelFor(m, entry, false, "")
	if lbl.Verb != "自动审批审查" || lbl.Subject != "rm -rf dist" {
		t.Fatalf("guardian_review 标签异常: got=%+v want=(Verb=自动审批审查 Subject=rm -rf dist)", lbl)
	}
	entrySummaryOnly := &state.ToolCallEntry{
		Name:  "guardian_review",
		Input: json.RawMessage(`{"summary":"检查敏感路径写入"}`),
		Done:  true,
	}
	lbl2 := FormatToolCallLabelFor(m, entrySummaryOnly, false, "")
	if lbl2.Verb != "自动审批审查" || lbl2.Subject != "检查敏感路径写入" {
		t.Fatalf("guardian_review summary 兜底异常: got=%+v", lbl2)
	}
}

// TestPendingToolsWithoutPathsNeverProduceBlankHeadline 验证流式工具参数尚未抵达路径字段时，
// 工具胶囊标题与并行运行描述绝不回退为空串（#021-6c）。
func TestPendingToolsWithoutPathsNeverProduceBlankHeadline(t *testing.T) {
	m := locales.In("zh-Hans")
	for _, toolName := range []string{"read", "write", "edit", "grep", "bash", "subagent"} {
		entries := []*state.ToolCallEntry{{Id: "p-" + toolName, Name: toolName, Pending: true}}
		head := strings.TrimSpace(ToolGroupHeadlineWithThoughtsFor(m, entries, 0, true))
		if head == "" {
			t.Fatalf("pending 工具 %q 未带参数时 ToolGroupHeadlineWithThoughtsFor 不得返回空串", toolName)
		}
		runningDesc := strings.TrimSpace(DescribeRunningCallsFor(m, entries, ""))
		if runningDesc == "" {
			t.Fatalf("pending 工具 %q DescribeRunningCallsFor 不得返回空串", toolName)
		}
	}
}

func TestIsProtectedRequestCardBlocksMustAskHuman(t *testing.T) {
	v := newView(&state.App{DataDir: t.TempDir()}, nil)
	mustAsk := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:           "ap-must-ask",
			SessionID:    "s1",
			ToolName:     "acp.permission",
			MustAskHuman: true,
			IsEscalation: false,
		},
	}
	if !v.isProtectedRequestCard(mustAsk) {
		t.Fatal("MustAskHuman=true 的非提权审批卡必须禁止外部 request_card 插件接管")
	}
	normal := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:        "ap-normal",
			SessionID: "s1",
			ToolName:  "bash",
			Summary:   "go test ./...",
		},
	}
	if v.isProtectedRequestCard(normal) {
		t.Fatal("普通非受保护审批卡不应被误判为受保护卡片")
	}
	offer := &state.PendingApproval{
		Kind: statewf.RequestKindOffer,
		Req:  agent.ApprovalRequest{ID: "ap-offer", SessionID: "s1"},
	}
	if v.isProtectedRequestCard(offer) {
		t.Fatal("普通 offer 卡片不应被误判为受保护卡片")
	}
}

func TestApprovalCardNarrowSidebarNoTitleWrapOrButtonClip(t *testing.T) {
	cases := []struct {
		name  string
		width float32
	}{
		{name: "w290", width: 290},
		{name: "w340", width: 340},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			width := tc.width
			a := &state.App{
				CurrentID: "s1",
				AgentRuntime: state.AgentRuntimeState{
					Approvals: []*state.PendingApproval{
						{
							Req: agent.ApprovalRequest{
								ID:          "ap-narrow-1",
								SessionID:   "s1",
								ToolName:    "read",
								Title:       "允许读取文件？",
								Reason:      "模型请求读取当前工作区之外的文件",
								Detail:      `C:\Users\Administrator\.ssh\super-long-workspace-config-path\hosts.conf`,
								AllowAlways: true,
								Subject:     "read:C:\\Users\\Administrator\\.ssh",
							},
							ExpiresAt: time.Now().Add(5 * time.Minute),
						},
					},
				},
			}
			v := newView(a, &Host{})
			p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
			cp := a.EnsurePanes().Primary
			cp.SessionID = "s1"

			tt := ui.NewTester(func() {
				theme.With(p, func() {
					v.buildApprovalBannerFor(cp)
				})
			}, width, 420)
			tt.Frame()
			tt.Frame()

			titleBox, ok := tt.Find("允许读取文件？")
			if !ok {
				t.Fatalf("窄侧栏(%.0fpx)未渲染审批标题，texts=%v", width, tt.Texts())
			}
			if titleBox.H > 26 {
				t.Fatalf("窄侧栏(%.0fpx)标题发生折行：height=%.1f (期望单行<=26)", width, titleBox.H)
			}
			for _, label := range []string{locales.ApprovalDeny(), locales.ApprovalAllowAlways(), locales.ApprovalAllowOnce()} {
				box, found := tt.Find(label)
				if !found {
					t.Fatalf("窄侧栏(%.0fpx)缺少操作按钮 %q，texts=%v", width, label, tt.Texts())
				}
				if box.X+box.W > width+1 {
					t.Fatalf("窄侧栏(%.0fpx)按钮 %q 右边缘越界裁切：right=%.1f > %.1f", width, label, box.X+box.W, width)
				}
			}
			assertCleanReactive(t, tt)
		})
	}
}

func TestToolGroupCallsOnlyAndTodoWriteMerge(t *testing.T) {
	zh, en := locales.In("zh-Hans"), locales.In("en")
	onlyOther := []*state.ToolCallEntry{
		{Id: "1", Name: "custom_a"},
		{Id: "2", Name: "custom_b"},
		{Id: "3", Name: "custom_c"},
		{Id: "4", Name: "custom_d"},
	}
	if got := ToolGroupHeadlineWithThoughtsFor(zh, onlyOther, 0, false); got != "4 个调用" {
		t.Fatalf("纯 other 调用中文应显示「4 个调用」，got=%q", got)
	}
	if got := ToolGroupHeadlineWithThoughtsFor(en, onlyOther, 0, false); got != "4 calls" {
		t.Fatalf("纯 other 调用英文应显示「4 calls」，got=%q", got)
	}
	if got := DescribeRunningCallsFor(zh, onlyOther[:2], ""); strings.Contains(got, "另外") {
		t.Fatalf("纯 other 并行运行文案不应包含「另外」，got=%q", got)
	}
	mixed := append([]*state.ToolCallEntry{{Id: "r1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)}}, onlyOther[0])
	if got := ToolGroupHeadlineWithThoughtsFor(zh, mixed, 0, false); got != "查看 1 个文件，另外 1 个调用" {
		t.Fatalf("混排 other 调用应保留「另外」与中文逗号，got=%q", got)
	}
	if !ToolCategoryMerges("todo_write") {
		t.Fatal("todo_write 应允许并入相邻工具组，避免打散连续文件胶囊")
	}
	withTodo := []*state.ToolCallEntry{
		{Id: "r1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)},
		{Id: "t1", Name: "todo_write"},
		{Id: "e1", Name: "edit", Input: json.RawMessage(`{"path":"b.go"}`)},
	}
	if got := ToolGroupHeadlineWithThoughtsFor(zh, withTodo, 0, false); got != "查看 1 个文件，修改 1 个文件" {
		t.Fatalf("todo_write 与文件操作混排应静默归并并使用中文逗号，got=%q", got)
	}
	if got := ToolGroupHeadlineWithThoughtsFor(zh, []*state.ToolCallEntry{{Id: "t1", Name: "todo_write"}}, 0, false); got != zh.ToolVerbTodoWrite() {
		t.Fatalf("仅含 todo_write 时应显示更新待办，got=%q", got)
	}
}
