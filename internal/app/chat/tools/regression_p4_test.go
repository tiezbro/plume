// regression_p4_test.go 回归验证 Phase P4 对 tools 包的按键卸载门控、实时输出原地更新与零异常信号读写。
package tools

import (
	"encoding/json"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveDiagnosticsP4(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("检测到 Untracked 信号读取: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("检测到 OwnedWrites 视图构建期写信号: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("检测到 StaticEffects 静态副作用: %v", got)
	}
}

func TestAskUserShortcutUnmountedWhenTextInputFocused(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "on"
	cp := state.NewChatPane("primary", state.ModeFull)
	cp.SessionID = "s-ask-p4"
	a.Composer.Panes.Primary = cp
	a.CurrentID = cp.SessionID

	var resolved statewf.AskUserReply
	resolvedCount := 0
	h := &Host{
		ResolveAskUser: func(_ string, reply statewf.AskUserReply) {
			resolved = reply
			resolvedCount++
		},
	}
	pa := &state.PendingApproval{
		Req:  agent.ApprovalRequest{ID: "req-ask-p4", SessionID: cp.SessionID},
		Kind: statewf.RequestKindQuestion,
		AskPayload: &statewf.AskUserPayload{
			Question:         "请选择构建目标",
			AllowCustomInput: true,
			Options: []statewf.AskUserOption{
				{Label: "桌面端"},
				{Label: "命令行"},
			},
		},
	}

	// 外层哨兵：
	// - MyGo v1.0.0-beta.11（#3263）起，FocusTakesText() 时所有无修饰字母/数字 ui.Shortcut 会自动让路给输入框，
	//   因此输入态按 Key1 既不应被 ask_user 消费、也不应触发外层 sentinelKey1；
	// - 用同组 ui.Show(canConsumeMemo) 内的非输入键 KeyEscape 验证 ask_user 确实在输入框获焦时整组卸载了快捷键。
	sentinelKey1 := 0
	sentinelEsc := 0
	extVal := ui.NewSignal("")
	var neutralBtn ui.Element
	tt := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		ui.Shortcut(0, ui.Key1, func() { sentinelKey1++ })
		ui.Shortcut(0, ui.KeyEscape, func() { sentinelEsc++ })
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				neutralBtn = ui.ButtonBase().Key("neutral-btn").Label("空白区域").Style(s.Width(80), s.Height(24)).Children(func() {
					ui.Text("空白区域")
				})
				ui.TextInputBase(extVal).Placeholder("主输入框").Ref(&cp.Composer.InputHandle).Style(s.Width(200), s.Height(24))
				newView(a, h).buildAskUserCardFor(cp, pa, nil)
			})
		})
	}, 640, 480)
	defer tt.Close()

	// 1. 聚焦提问卡自带的自定义输入框：按 Key1 必须让路给输入框（不截断 IME），且应能正常输入数字 123。
	if err := tt.Click("其他"); err != nil {
		t.Fatalf("点击 ask_user 自定义行失败: %v", err)
	}
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("点击「其他」后自定义输入框应处于文本输入激活态")
	}
	tt.Key(0, ui.Key1)
	if sentinelKey1 != 0 || resolvedCount != 0 {
		t.Fatalf("聚焦自定义输入框时 Key1 应让路给输入框而不触发窗口快捷键，sentinelKey1=%d resolvedCount=%d", sentinelKey1, resolvedCount)
	}
	tt.Type("123")
	if got := tt.TextInputState().Text; got != "123" {
		t.Fatalf("自定义输入框应正常写入数字 123，实际 TextInputState.Text=%q", got)
	}

	// 2. 聚焦同窗格主输入框：按 Key1 让路给输入框，按 KeyEscape 穿透到外层哨兵以验证 ask_user 已整组卸载快捷键，且可正常写入数字 9。
	if err := tt.Focus("主输入框"); err != nil {
		t.Fatalf("聚焦主输入框失败: %v", err)
	}
	tt.Key(0, ui.Key1)
	if sentinelKey1 != 0 {
		t.Fatalf("聚焦主输入框时 Key1 应让路给输入框而不触发窗口快捷键，实际 sentinelKey1=%d", sentinelKey1)
	}
	tt.Key(0, ui.KeyEscape)
	if sentinelEsc != 1 || resolvedCount != 0 {
		t.Fatalf("聚焦主输入框时 ask_user 应整组卸载快捷键（KeyEscape 应穿透到外层哨兵且不关闭提问卡），sentinelEsc=%d resolvedCount=%d", sentinelEsc, resolvedCount)
	}
	tt.Type("9")
	if got := extVal.Peek(); got != "9" {
		t.Fatalf("主输入框应收到输入 9，实际=%q", got)
	}

	// 3. 将焦点移回非输入控件后：按 Key1 应由 ask_user 消费选中选项 1（不穿透到外层哨兵），按 Enter 提交。
	neutralBtn.Focus()
	tt.Frame()
	tt.Key(0, ui.Key1)
	if sentinelKey1 != 0 {
		t.Fatalf("非输入态按 Key1 应由 ask_user 消费，不应穿透到外层哨兵，实际 sentinelKey1=%d", sentinelKey1)
	}
	tt.Key(0, ui.KeyEnter)
	if resolvedCount != 1 {
		t.Fatalf("非输入态按 1 + Enter 应提交选项 1，实际 resolvedCount=%d", resolvedCount)
	}
	if ans, _ := resolved.Answer.(string); ans != "桌面端" {
		t.Fatalf("期望选中提交「桌面端」，实际=%#v", resolved.Answer)
	}
	assertNoReactiveDiagnosticsP4(t, tt)
}

func TestPlanApprovalShortcutUnmountedWhenTextInputFocused(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "on"
	cp := state.NewChatPane("primary", state.ModeFull)
	cp.SessionID = "s-plan-p4"
	a.Composer.Panes.Primary = cp
	a.CurrentID = cp.SessionID

	var gotReply statewf.PlanReply
	resolved := 0
	h := &Host{
		ResolvePlanApproval: func(_ string, reply statewf.PlanReply) {
			gotReply = reply
			resolved++
		},
	}
	pa := &state.PendingApproval{
		Req:  agent.ApprovalRequest{ID: "req-plan-p4", SessionID: cp.SessionID},
		Kind: statewf.RequestKindPlan,
		PlanPayload: &statewf.PlanPayload{
			Title: "测试实施计划",
			Plan:  "# 计划\n\n1. 验证门控",
		},
	}

	sentinelCmdEnter := 0
	extVal := ui.NewSignal("")
	var neutralBtn ui.Element
	tt := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() { sentinelCmdEnter++ })
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				neutralBtn = ui.ButtonBase().Key("plan-neutral").Label("非输入区").Style(s.Width(80), s.Height(24)).Children(func() {
					ui.Text("非输入区")
				})
				ui.TextInputBase(extVal).Placeholder("主输入框").Ref(&cp.Composer.InputHandle).Style(s.Width(200), s.Height(24))
				BuildPlanApprovalCardFor(a, h, cp, pa, 0)
			})
		})
	}, 720, 520)
	defer tt.Close()

	// 1. 聚焦主输入框时：submit_plan 必须卸载 Cmd+Enter 快捷键。
	if err := tt.Focus("主输入框"); err != nil {
		t.Fatalf("聚焦主输入框失败: %v", err)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	if sentinelCmdEnter != 1 || resolved != 0 {
		t.Fatalf("聚焦主输入框时 submit_plan 应卸载 Cmd+Enter 快捷键，sentinel=%d resolved=%d", sentinelCmdEnter, resolved)
	}

	// 2. 1px 宽幅微调不应重建底部操作区或触发异常信号。
	beforeResize := tt.Stats()
	tt.Resize(721, 520)
	tt.Frame()
	if afterResize := tt.Stats(); afterResize.Made > beforeResize.Made {
		t.Fatalf("1px 宽幅微调不应重建计划卡操作按钮：beforeMade=%d afterMade=%d", beforeResize.Made, afterResize.Made)
	}

	// 3. 移焦到非输入控件后按 Cmd+Enter 正常同意计划。
	neutralBtn.Focus()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	if resolved != 1 || !gotReply.Accept {
		t.Fatalf("非输入态按 Cmd+Enter 应同意计划，resolved=%d reply=%+v", resolved, gotReply)
	}
	assertNoReactiveDiagnosticsP4(t, tt)
}

func TestToolCallDetailLiveOutputUpdatesInPlaceWithoutRebuild(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "on"
	bashIn, _ := json.Marshal(map[string]any{"command": "echo stream"})
	tc := &state.ToolCallEntry{
		Id:         "tc-live-p4",
		Name:       "bash",
		Input:      bashIn,
		LiveOutput: "line-1\n",
		StartedAt:  time.Now(),
		Done:       false,
	}

	tt := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				newView(a, &Host{}).buildToolCallDetail("s-live-p4", "item-live-p4", tc, "")
			})
		})
	}, 640, 360)
	defer tt.Close()

	if !tt.HasText("line-1") {
		t.Fatalf("首帧应渲染实时输出 line-1，实际=%v", tt.Texts())
	}
	firstStats := tt.Stats()

	// 连续追加实时输出并通知 DomainChat：正文应原地更新且不重建整卡。
	tc.LiveOutput = "line-1\nline-2\nline-3\n"
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()

	if !tt.HasText("line-3") {
		t.Fatalf("追加 LiveOutput 后应原地更新显示 line-3，实际=%v", tt.Texts())
	}
	afterStats := tt.Stats()
	if afterStats.Made > firstStats.Made {
		t.Fatalf("实时输出增量更新不应重建任何节点：beforeMade=%d afterMade=%d", firstStats.Made, afterStats.Made)
	}
	assertNoReactiveDiagnosticsP4(t, tt)
}
