// human_wait_elapsed_regression_test.go 回归验证等待审批/ask_user 人工确认期间运行秒表暂停扣除，
// 防止将 5 分钟（或多次等待）人工耗时错误累加到后续工具命令上。
package running_test

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatrun "plume/internal/app/chat/running"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/ui/tokens/theme"
)

func TestRunningIndicatorExcludesHumanWaitDuration(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := &state.App{CurrentID: "sess-wait-deduct"}
	cp := a.EnsurePanes().Primary
	cp.SessionID = "sess-wait-deduct"

	m1 := &state.ChatMessage{
		Id:           100,
		Seq:          1,
		Done:         false,
		CreatedAt:    now,
		StartedAt:    now,
		RunStartedAt: now,
		Thinking:     "分析问题中",
	}
	sv := &state.SessionView{
		Id:       "sess-wait-deduct",
		Cancel:   func() {},
		Messages: []*state.ChatMessage{m1},
	}
	a.Views = map[string]*state.SessionView{sv.Id: sv}

	var c *ui.Context
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	tt := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				chatrun.BuildRunningIndicatorForLive(a, sv, cp, func() []*state.ChatMessage {
					return []*state.ChatMessage{m1}
				}, func() *state.ChatMessage {
					return m1
				})
			})
		})
	}, 640, 120)
	tt.SetLocale("zh-Hans")
	m1.CreatedAt = c.Now()
	m1.StartedAt = c.Now()
	m1.RunStartedAt = c.Now()
	sv.TurnRun = state.TurnRunMetrics{}
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()

	// 1. 正常运行 12 秒。
	tt.Advance(12 * time.Second)
	tt.Frame()
	if !tt.HasText("12s") {
		t.Fatalf("运行 12 秒后应显示 12s，实际 texts=%q", tt.Texts())
	}

	// 2. 进入 ask_user 等待人工回答态，推进虚拟时钟 5 分钟（300 秒）。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req:  agent.ApprovalRequest{ID: "ask-deduct-1", SessionID: sv.Id, Title: "选哪一项？", ToolName: "ask_user"},
		AskPayload: &statewf.AskUserPayload{
			Question: "选哪一项？",
			Options:  []statewf.AskUserOption{{Label: "方案 A", Recommended: true}, {Label: "方案 B"}},
		},
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	if !tt.HasText("等待你的回答") {
		t.Fatalf("等待 ask_user 时运行行应切到「等待你的回答」，实际 texts=%q", tt.Texts())
	}
	tt.Advance(5 * time.Minute)
	tt.Frame()

	// 3. 人工等待结束后再运行 8 秒：净耗时应为 12s + 8s = 20s，绝非 5m 20s。
	a.AgentRuntime.Approvals = nil
	m1.ToolCalls = []*state.ToolCallEntry{{
		Id:        "tc-cmd-1",
		Name:      "bash",
		Input:     []byte(`{"command":"make check-fast","description":"执行快速校验"}`),
		StartedAt: c.Now(),
	}}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainChat)
	tt.Frame()
	tt.Advance(8 * time.Second)
	tt.Frame()
	if !tt.HasText("20s") {
		t.Fatalf("扣除 5 分钟人工等待后运行耗时应为 20s，实际 texts=%q", tt.Texts())
	}
	if tt.HasText("5m") {
		t.Fatalf("运行耗时不应包含 5 分钟等待人工时长，实际 texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 读取: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects: %v", se)
	}
}

func TestSyncHumanWaitMetricsDeductsWhileSessionUnmounted(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	a := &state.App{CurrentID: "other-session"}
	m := &state.ChatMessage{Id: 55, Seq: 1, StartedAt: t0, RunStartedAt: t0}
	sv := &state.SessionView{
		Id:       "bg-session",
		Cancel:   func() {},
		Messages: []*state.ChatMessage{{Id: 54, Seq: 0, Mine: true, Done: true}, m},
	}
	a.Views = map[string]*state.SessionView{sv.Id: sv}

	// 用户停留在别的会话，bg-session 运行 10s 后挂入 ask_user，等 3 分钟后超时恢复，再运行 15s。
	a.AgentRuntime.Approvals = []*state.PendingApproval{{
		Kind: statewf.RequestKindQuestion,
		Req:  agent.ApprovalRequest{ID: "ask-bg-1", SessionID: sv.Id, ToolName: "ask_user"},
	}}
	a.SyncHumanWaitMetrics(sv.Id, t0.Add(10*time.Second))

	a.AgentRuntime.Approvals = nil
	a.SyncHumanWaitMetrics(sv.Id, t0.Add(3*time.Minute+10*time.Second))

	got := sv.TurnRun.ActiveElapsed(t0, t0.Add(3*time.Minute+25*time.Second))
	if got != 25*time.Second {
		t.Fatalf("后台会话扣除 3 分钟人工等待后净耗时应为 25s，实际=%v", got)
	}
}
