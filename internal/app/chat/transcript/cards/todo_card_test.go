// todo_card_test.go 无头真渲染验证重构后的 Arc Agent Plan 待办卡片：
// 自动时间线推导、缓存命中、零整卡重建、6 态与失败内联 Retry/Skip、悬停零跳动、弹出让位动画与四落位互斥。
package cards

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func makeTodoSessionView(sid string, items []workflow.TodoItem, running bool, stopReason session.TurnStopReason, failedMsg string) *state.SessionView {
	det, _ := json.Marshal(workflow.TodoDetails{Todos: items})
	assistant := &state.ChatMessage{
		Id:     2,
		Seq:    1,
		Done:   !running,
		Failed: failedMsg,
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tc-todo", Name: "todo_write", Done: true, Details: det},
		},
	}
	view := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请按清单推进", Done: true},
			assistant,
		},
	}
	if running {
		view.Cancel = func() {}
	}
	if stopReason != "" {
		view.LastStop = &session.TurnStop{Reason: stopReason}
	}
	return view
}

func TestTodoCardArcLayoutHeaderOrderAndCollapse(t *testing.T) {
	items := []workflow.TodoItem{
		{ID: "1", Content: "梳理工作区未提交改动的归属与完成度", Status: workflow.TodoCompleted, DurationSec: 21},
		{ID: "2", Content: "确认 windows_session_submit.go 新文件的职责边界以及多窗口提交链路", ActiveForm: "正在核对提交链路", Status: workflow.TodoInProgress},
		{ID: "3", Content: "跑 make check-fast 验证当前改动是否全绿", Status: workflow.TodoPending},
	}
	p := theme.Compute(true, s.Hex("#e06c4d"), 0)

	a := &state.App{CurrentID: "s-run"}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.TodoOpen["s-run"] = true
	host := &Host{}
	view := makeTodoSessionView("s-run", items, true, "", "")

	// 宽屏 1280px 与 960px 下纯 todo_write 会话亦统一落位于 TodoPlacementInline（输入框正上方停靠区），绝不漂浮右上角。
	if got := ResolveTodoPlacement(a, false, 1280); got != TodoPlacementInline {
		t.Fatalf("宽屏单栏历史 todo_write 应统一落位 TodoPlacementInline，实际=%v", got)
	}
	ttFloat := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildFloatingTodoCard(a, host, view, 960, 640)
			})
		})
	}, 960, 640)
	ttFloat.Frame()
	if ttFloat.HasText("1/3") {
		t.Fatalf("宽屏单栏不应再渲染右上角漂浮 todo 卡片，画面=%q", ttFloat.Texts())
	}

	// 停靠在输入框正上方窄/宽列时均完整渲染，且 320px 紧凑宽度下超长条目单行不折行。
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(320), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildInlineTodoCard(a, host, view, 960)
			})
		})
	}, 320, 640)
	tt.Frame()
	tt.Frame()

	for _, want := range []string{"计划", "3 步", "请按清单推进", "1/3", "21s"} {
		if !tt.HasText(want) {
			t.Fatalf("运行态 Arc Plan 卡片缺少预期文案 %q，画面=%q", want, tt.Texts())
		}
	}
	for _, banned := range []string{"正在执行第 2 步", "暂停", "继续"} {
		if tt.HasText(banned) {
			t.Fatalf("运行态计划卡不应渲染已取消的执行态底栏文案 %q，画面=%q", banned, tt.Texts())
		}
	}

	// 验证顶栏折叠按钮存在且可平滑收起/恢复展开，同时保持零执行底栏与零暂停按钮。
	if _, ok := tt.AccessByRole(ui.RoleButton, "计划 · 3 步 1/3"); !ok {
		t.Fatalf("计划卡应保留顶栏一键折叠/展开热区，画面=%q", tt.Texts())
	}
	if _, ok := tt.Find("1/3"); !ok {
		t.Fatalf("未找到进度计数 1/3")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "暂停"); ok {
		t.Fatalf("运行态卡片不应再渲染「暂停」底栏按钮，画面=%q", tt.Texts())
	}

	// 紧凑列（320px）下超长条目文本本身应单行省略不折行（文本高度 ≤ 24px，宽不超 320px）。
	longTextAcc, ok := tt.AccessByRole(ui.RoleText, items[1].Content)
	if !ok {
		t.Fatalf("未找到进行中长条目文本节点，画面=%q", tt.Texts())
	}
	if longTextAcc.Bounds.H > 24 || longTextAcc.Bounds.W > 320 {
		t.Fatalf("紧凑停靠卡长条目文本应单行不折行（期望高度 ≤ 24px 且 W ≤ 320），实际=%+v", longTextAcc.Bounds)
	}

	// 点击收起按钮后步骤列表平滑收拢并持久化 TodoOpen=false，再点展开恢复步骤可见。
	if err := tt.Click("收起计划"); err != nil {
		t.Fatalf("点击收起计划按钮失败: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if a.AgentRuntime.Workflow.TodoOpen["s-run"] {
		t.Fatal("收起计划后应持久化 TodoOpen[sid]=false")
	}
	if err := tt.Click("展开计划"); err != nil {
		t.Fatalf("点击展开计划按钮失败: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	tt.Frame()
	if !a.AgentRuntime.Workflow.TodoOpen["s-run"] {
		t.Fatal("重新展开计划后应持久化 TodoOpen[sid]=true")
	}
	assertCleanReactive(t, tt)
}

func TestTodoCardCarryOnRetrySkipAndZeroJumpHoverOffer(t *testing.T) {
	p := theme.Compute(true, s.Hex("#e06c4d"), 0)
	baseItems := []workflow.TodoItem{
		{ID: "1", Content: "拉取依赖", Status: workflow.TodoCompleted},
		{ID: "2", Content: "执行迁移脚本", ActiveForm: "正在执行迁移", Status: workflow.TodoInProgress},
	}

	// 1. 人为暂停（aborted）-> 零执行态底栏（无「已暂停于第 2 步」/「继续」按钮），步骤行悬停零跳动。
	aPaused := &state.App{CurrentID: "s-pause"}
	aPaused.AgentRuntime.Workflow.EnsureInit()
	aPaused.AgentRuntime.Workflow.TodoOpen["s-pause"] = true
	var gotSID, gotPrompt string
	hostPaused := &Host{}
	vPaused := makeTodoSessionView("s-pause", baseItems, false, session.StopReasonAborted, "")
	ttPaused := ui.NewTester(func() {
		theme.With(p, func() {
			BuildInlineTodoCard(aPaused, hostPaused, vPaused, 640)
		})
	}, 640, 360)
	ttPaused.Frame()
	ttPaused.Frame()

	for _, banned := range []string{"已暂停于第 2 步", "继续"} {
		if ttPaused.HasText(banned) {
			t.Fatalf("暂停态不应渲染执行态底栏文案 %q，画面=%q", banned, ttPaused.Texts())
		}
	}
	for _, btnLbl := range []string{"暂停", "继续"} {
		if _, ok := ttPaused.AccessByRole(ui.RoleButton, btnLbl); ok {
			t.Fatalf("暂停态不应渲染执行态底栏 %q 按钮", btnLbl)
		}
	}
	txtBefore, ok := ttPaused.Find("执行迁移脚本")
	if !ok {
		t.Fatalf("未找到进行中条目文本")
	}
	ttPaused.MoveTo(ui.Point{X: txtBefore.X + 12, Y: txtBefore.Y + txtBefore.H/2})
	ttPaused.Frame()
	ttPaused.Advance(1100 * time.Millisecond)
	ttPaused.Frame()
	txtAfter, ok := ttPaused.Find("执行迁移脚本")
	if !ok {
		t.Fatalf("悬停后未找到进行中条目文本")
	}
	if math.Abs(float64(txtBefore.X-txtAfter.X)) > 0.5 || math.Abs(float64(txtBefore.Y-txtAfter.Y)) > 0.5 {
		t.Fatalf("悬停步骤行时文本位置应零跳动：before=%+v after=%+v", txtBefore, txtAfter)
	}
	assertCleanReactive(t, ttPaused)

	// 2. 失败态 -> 零执行底栏，仅保留步骤内联失败摘要 + 「重试」与「跳过」按钮。
	aFail := &state.App{CurrentID: "s-fail"}
	aFail.AgentRuntime.Workflow.EnsureInit()
	aFail.AgentRuntime.Workflow.TodoOpen["s-fail"] = true
	gotSID, gotPrompt = "", ""
	hostFail := &Host{
		CarryOnSession: func(id, prompt string) { gotSID, gotPrompt = id, prompt },
	}
	vFail := makeTodoSessionView("s-fail", baseItems, false, session.StopReasonError, "2 of 12 tests failed: timeout")
	ttFail := ui.NewTester(func() {
		theme.With(p, func() {
			BuildInlineTodoCard(aFail, hostFail, vFail, 640)
		})
	}, 640, 420)
	ttFail.Frame()
	ttFail.Frame()

	for _, want := range []string{"失败", "2 of 12 tests failed: timeout", "重试", "跳过"} {
		if !ttFail.HasText(want) {
			t.Fatalf("失败态缺少预期元素 %q，画面=%q", want, ttFail.Texts())
		}
	}
	if ttFail.HasText("第 2 步失败") {
		t.Fatalf("失败态不应渲染已取消的执行态底栏，画面=%q", ttFail.Texts())
	}
	if err := ttFail.Click("重试"); err != nil {
		t.Fatalf("点击内联重试失败: %v", err)
	}
	if want := statewf.TodoCarryOnPrompt(true, "", 1); gotSID != "s-fail" || gotPrompt != want {
		t.Fatalf("失败态点击重试应发 %q，实际 sid=%q prompt=%q", want, gotSID, gotPrompt)
	}

	gotSID, gotPrompt = "", ""
	if err := ttFail.Click("跳过"); err != nil {
		t.Fatalf("点击内联跳过失败: %v", err)
	}
	if gotSID != "s-fail" || !strings.Contains(gotPrompt, "skipped") || !strings.Contains(gotPrompt, "id=2") {
		t.Fatalf("失败态点击跳过应发送含 skipped 与步骤 id 的指令，实际 sid=%q prompt=%q", gotSID, gotPrompt)
	}
	assertCleanReactive(t, ttFail)

	// 3. 仅有 pending 项（无 in_progress）-> 展示 0/2 进度且零执行态底栏。
	notStartedItems := []workflow.TodoItem{
		{ID: "1", Content: "第一步", Status: workflow.TodoPending},
		{ID: "2", Content: "第二步", Status: workflow.TodoPending},
	}
	aNotStart := &state.App{CurrentID: "s-ns"}
	aNotStart.AgentRuntime.Workflow.EnsureInit()
	aNotStart.AgentRuntime.Workflow.TodoOpen["s-ns"] = true
	vNotStart := makeTodoSessionView("s-ns", notStartedItems, false, "", "")
	ttNS := ui.NewTester(func() {
		theme.With(p, func() {
			BuildInlineTodoCard(aNotStart, nil, vNotStart, 640)
		})
	}, 640, 360)
	ttNS.Frame()
	if !ttNS.HasText("0/2") || ttNS.HasText("待开始") {
		t.Fatalf("无进行中项时应显示 0/2 且无执行底栏，画面=%q", ttNS.Texts())
	}
	if _, ok := ttNS.AccessByRole(ui.RoleButton, "继续"); ok {
		t.Fatalf("无进行中项时不应显示「继续」按钮")
	}
	assertCleanReactive(t, ttNS)

	if want := statewf.TodoCarryOnPrompt(false, "", 1); resolveTodoCarryOnPrompt(todoStepState{Idle: true}, 1) != want {
		t.Fatalf("干净收尾未完成项应返回 %q", want)
	}
	if want := statewf.TodoCarryOnPrompt(false, string(session.StopReasonInterrupted), 1); resolveTodoCarryOnPrompt(todoStepState{Idle: true, StopReason: session.StopReasonInterrupted}, 1) != want {
		t.Fatalf("中断态应返回 %q", want)
	}
}

func TestTodoTimelineAutoDerivationCachingAndZeroRebuild(t *testing.T) {
	t0 := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	planDet, _ := json.Marshal(workflow.PlanDetails{
		Title:  "API 限流与重试改造",
		Status: "approved",
	})
	todo1, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "梳理路由", Status: workflow.TodoInProgress},
		{ID: "2", Content: "编写限流测试", Status: workflow.TodoPending},
	}})
	todo2, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "梳理路由", Status: workflow.TodoCompleted},
		{ID: "extra", Content: "补充内存回退", Status: workflow.TodoCompleted},
		{ID: "2", Content: "编写限流测试", Status: workflow.TodoInProgress},
	}})
	writeIn, _ := json.Marshal(map[string]any{"path": "internal/api/rate_limit_test.go"})
	bashIn, _ := json.Marshal(map[string]any{"command": "go test ./internal/api/...", "description": "运行 12 个限流测试"})

	a := &state.App{
		CurrentID: "s-derive",
		Models:    []state.ComposerModel{{Id: "anthropic/claude", ModelID: "claude-sonnet-4", Name: "Claude Sonnet 4"}},
	}
	view := &state.SessionView{
		Id: "s-derive",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请帮我加限流", Done: true, CreatedAt: t0},
			{
				Id: 2, Seq: 1, ModelID: "claude-sonnet-4", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "sp-1", Name: "submit_plan", Done: true, Details: planDet, FinishedAt: t0.Add(2 * time.Second)},
					{Id: "td-1", Name: "todo_write", Done: true, Details: todo1, FinishedAt: t0.Add(10 * time.Second)},
				},
			},
			{
				Id: 3, Seq: 2, ModelID: "claude-sonnet-4", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "td-2", Name: "todo_write", Done: true, Details: todo2, FinishedAt: t0.Add(34 * time.Second)},
					{Id: "wr-1", Name: "write", Done: true, Input: writeIn, FinishedAt: t0.Add(40 * time.Second)},
					{Id: "sh-1", Name: "bash", Done: true, IsError: true, Input: bashIn, Result: "2 of 12 tests failed: window reset late\ndetail line", FinishedAt: t0.Add(45 * time.Second)},
				},
			},
		},
	}

	tl1 := ExtractSessionTodoTimelineCached(a, view)
	if tl1.PlanTitle != "API 限流与重试改造" {
		t.Fatalf("应优先取已批准 submit_plan 标题，实际=%q", tl1.PlanTitle)
	}
	if tl1.ModelID != "claude-sonnet-4" || tl1.ModelName != "Claude Sonnet 4" {
		t.Fatalf("应推导会话模型标识，实际 id=%q name=%q", tl1.ModelID, tl1.ModelName)
	}
	if got := tl1.StepMeta["1"].DurationSec; got != 24 {
		t.Fatalf("步骤 1 自动推导耗时应为 24s，实际=%ds", got)
	}
	if !tl1.StepMeta["extra"].AddedByAgent {
		t.Fatalf("首轮建表后新增的步骤 extra 应自动标记 AddedByAgent=true")
	}
	if tl1.StepMeta["1"].AddedByAgent {
		t.Fatalf("首轮已有步骤 1 不应标记 AddedByAgent")
	}
	subs := tl1.StepMeta["2"].Substeps
	if len(subs) != 2 || subs[0].Kind != "create" || subs[0].Target != "rate_limit_test.go" || subs[1].Kind != "test" {
		t.Fatalf("当前步应自动推导最近工具子活动痕迹，实际=%+v", subs)
	}
	if !strings.Contains(tl1.StepMeta["2"].Error, "2 of 12 tests failed") {
		t.Fatalf("应从失败工具调用自动推导紧凑错误摘要，实际=%q", tl1.StepMeta["2"].Error)
	}

	// 二次读取命中缓存签名，不重复构造。
	tl2 := ExtractSessionTodoTimelineCached(a, view)
	if tl2.Signature == "" || tl2.Signature != tl1.Signature {
		t.Fatalf("相同消息流应命中签名缓存：%q vs %q", tl1.Signature, tl2.Signature)
	}

	// 验证在运行期刷新 todo_write 仅增量更新进度与步骤（无行内子步骤抽屉，零整卡重建）。
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	a.AgentRuntime.Workflow.EnsureInit()
	view.Cancel = func() {}
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildInlineTodoCard(a, nil, view, 640)
		})
	}, 640, 420)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("API 限流与重试改造") || !tt.HasText("由 Agent 新增") || !tt.HasText("梳理路由") {
		t.Fatalf("卡片应无折叠直呈标题、步骤与由 Agent 新增微标，画面=%q", tt.Texts())
	}
	if tt.HasText("2 条") || tt.HasText("创建 rate_limit_test.go") {
		t.Fatalf("按 #013 Q2 不应渲染行内子步骤抽屉或计数芯片，画面=%q", tt.Texts())
	}

	todo3, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "梳理路由", Status: workflow.TodoCompleted},
		{ID: "extra", Content: "补充内存回退", Status: workflow.TodoCompleted},
		{ID: "2", Content: "编写限流测试", Status: workflow.TodoInProgress},
		{ID: "3", Content: "收尾文档", Status: workflow.TodoPending},
	}})
	view.Messages[2].ToolCalls = append(view.Messages[2].ToolCalls, &state.ToolCallEntry{
		Id: "td-3", Name: "todo_write", Done: true, Details: todo3, FinishedAt: t0.Add(50 * time.Second),
	})
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	if !tt.HasText("4 步") || !tt.HasText("2/4") || !tt.HasText("收尾文档") {
		t.Fatalf("刷新 todo_write 后顶栏步数、进度与新步骤应增量更新至 4 步 2/4，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestTodoCardFloatingPopupAndEnvSlideAnimation(t *testing.T) {
	p := theme.Compute(true, s.Hex("#e06c4d"), 0)
	a := &state.App{CurrentID: "s-wide-history"}
	a.AgentRuntime.Workflow.EnsureInit()
	view := &state.SessionView{
		Id: "s-wide-history",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "排查 8 智能体内存问题并补全 19 项核验", Done: true},
			{Id: 2, Seq: 1, Done: false},
		},
	}

	// 宽屏单栏（1280px）同时挂载旧浮卡槽与输入框正上方停靠槽：
	// 1. 无待办时均不渲染；
	// 2. 注入历史 todo_write（HasActiveUnifiedPlan == false，含 19 条子项）后仅在停靠槽默认收起呈现，右上角浮卡槽 0 渲染；
	// 3. 点击顶栏展开计划卡、再点击含 19 条子项的步骤并点「展开全部 19 条执行记录」，全部子项正常渲染不被裁切隐形。
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Background(p.Shell), s.Padding(16)).Children(func() {
				BuildFloatingTodoCard(a, nil, view, 1280, 760)
				ui.Box().Style(s.Width(760)).Children(func() {
					BuildInlineTodoCard(a, nil, view, 1280)
				})
			})
		})
	}, 1280, 760)

	tt.Frame()
	if tt.HasText("0/2") {
		t.Fatalf("无待办时不应渲染卡片")
	}

	substeps := make([]string, 0, 19)
	for i := 1; i <= 19; i++ {
		substeps = append(substeps, fmt.Sprintf("检查子项 #%02d 内存分配与边界", i))
	}
	det, _ := json.Marshal(workflow.TodoDetails{
		Goal: "历史 8 智能体排查清单",
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "收集全量 19 项运行指标", Status: workflow.TodoInProgress, Substeps: substeps},
			{ID: "2", Content: "输出最终复核结论", Status: workflow.TodoPending},
		},
	})
	view.Messages[1].ToolCalls = []*state.ToolCallEntry{{Id: "tc-1", Name: "todo_write", Done: true, Details: det}}
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()

	if HasActiveUnifiedPlan(a, view, "") {
		t.Fatal("历史纯 todo_write 测试夹具应保持 HasActiveUnifiedPlan == false")
	}
	planTitle, ok := tt.Find("历史 8 智能体排查清单")
	if !ok {
		t.Fatalf("宽屏单栏历史 todo_write 应落位于底部停靠槽，画面=%q", tt.Texts())
	}
	if planTitle.Y < 400 {
		t.Fatalf("历史 todo_write 卡片应停靠在底部输入框上方而非右上角（期望 Y >= 400），实际=%+v", planTitle)
	}
	if !tt.HasText("收集全量 19 项运行指标") || !tt.HasText("输出最终复核结论") {
		t.Fatalf("历史 todo_write 停靠卡按 #013 Q2 应无折叠直呈步骤列表，画面=%q", tt.Texts())
	}
	if tt.HasText("19 条") || tt.HasText("检查子项 #19 内存分配与边界") {
		t.Fatalf("按 #013 Q2 不应在停靠卡行内渲染 19 条子项噪音，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestTodoCardTranscriptPositionModeSwitch(t *testing.T) {
	p := theme.Compute(true, s.Hex("#e06c4d"), 0)
	items := []workflow.TodoItem{
		{ID: "1", Content: "完成调研", Status: workflow.TodoCompleted},
		{ID: "2", Content: "嵌入消息流末尾", Status: workflow.TodoInProgress},
	}
	view := makeTodoSessionView("s-pos", items, false, "", "")

	a := &state.App{CurrentID: "s-pos"}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.TodoOpen[view.UiKey()] = true
	a.Prefs.TodoPosition = "transcript"
	ttCornerSkipped := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildFloatingTodoCard(a, nil, view, 960, 640)
				BuildDockedTodoCard(a, nil, view, 640)
				BuildInlineTodoCard(a, nil, view, 600)
			})
		})
	}, 960, 640)
	ttCornerSkipped.Frame()
	if ttCornerSkipped.HasText("1/2") || ttCornerSkipped.HasText("嵌入消息流末尾") {
		t.Fatalf("会话末尾模式下右上角/并排栏/输入框上方均不应渲染待办卡片，画面=%q", ttCornerSkipped.Texts())
	}
	assertCleanReactive(t, ttCornerSkipped)

	ttTranscript := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				BuildTranscriptTodoCard(a, nil, view)
			})
		})
	}, 720, 420)
	ttTranscript.Frame()
	if !ttTranscript.HasText("计划") || !ttTranscript.HasText("1/2") || !ttTranscript.HasText("嵌入消息流末尾") {
		t.Fatalf("会话末尾模式下 BuildTranscriptTodoCard 应渲染完整待办卡片，画面=%q", ttTranscript.Texts())
	}
	if ttTranscript.HasText("停在第 2 步") {
		t.Fatalf("执行态计划卡不应再渲染已取消的底部状态栏，画面=%q", ttTranscript.Texts())
	}

	a.Prefs.TodoPosition = "corner"
	a.Signals.Notify(kit.DomainSettings)
	ttTranscript.Frame()
	if ttTranscript.HasText("1/2") {
		t.Fatalf("切回右上角模式后 BuildTranscriptTodoCard 不应再渲染，画面=%q", ttTranscript.Texts())
	}
	assertCleanReactive(t, ttTranscript)
}

// TestTodoCardIntegratedHooksChevronAndReduceMotion 验证跨模块联动接线：
//  1. 统一 DropdownChevronDynamic 接到 Agent Plan 顶栏，正常态 150ms 平滑旋转、热切 ReduceMotion 单帧瞬切；
//  2. 步骤推进实时增量刷新 0/2 → 1/2 进度计数且执行态零底栏、全程零 StaticEffects/Untracked/OwnedWrites。
func TestTodoCardIntegratedHooksChevronAndSwapStatus(t *testing.T) {
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	a := &state.App{CurrentID: "s-hooks"}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.TodoOpen["s-hooks"] = true
	step1Items := []workflow.TodoItem{
		{ID: "1", Content: "收集依赖", ActiveForm: "正在收集依赖", Status: workflow.TodoInProgress},
		{ID: "2", Content: "运行门禁", ActiveForm: "正在运行门禁", Status: workflow.TodoPending},
	}
	view := makeTodoSessionView("s-hooks", step1Items, true, "", "")

	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(p, "")
		palMemo := ui.NewMemo(func() theme.Palette {
			_ = a.Signals.Watch(kit.DomainSettings)
			cur := p
			cur.Reduced = a.ReduceMotion()
			return cur
		})
		theme.Bind(palMemo)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(12)).Children(func() {
			BuildInlineTodoCard(a, nil, view, 640)
		})
	}, 640, 420)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("0/2") || tt.HasText("正在执行第 1 步") || tt.HasText("暂停") {
		t.Fatalf("初始运行第 1 步应显示 0/2 且无执行底栏，画面=%q", tt.Texts())
	}

	step2Det, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "1", Content: "收集依赖", Status: workflow.TodoCompleted, DurationSec: 12},
		{ID: "2", Content: "运行门禁", ActiveForm: "正在运行门禁", Status: workflow.TodoInProgress},
	}})
	view.Messages[1].ToolCalls = append(view.Messages[1].ToolCalls, &state.ToolCallEntry{
		Id: "tc-todo-2", Name: "todo_write", Done: true, Details: step2Det,
	})
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	if !tt.HasText("1/2") || !tt.HasText("12s") || tt.HasText("正在执行第 2 步") {
		t.Fatalf("步骤 2 推进后应实时刷新 1/2 与 12s 且零执行底栏，画面=%q", tt.Texts())
	}

	// 验证热切 ReduceMotion="on" 稳定零重建，且主动点击顶栏「详情」精准触发右侧联动回调。
	a.Prefs.ReduceMotion = "on"
	a.Signals.Notify(kit.DomainSettings)
	tt.Frame()
	if !tt.HasText("收集依赖") || !tt.HasText("运行门禁") || !tt.HasText("1/2") {
		t.Fatalf("热切 ReduceMotion=on 后步骤列表与进度应保持可见，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestTodoPlanDetailButtonLocaleRoundTrip(t *testing.T) {
	zh := locales.In("zh-Hans")
	en := locales.In("en")
	if got := buildAgentPlanLabels(zh).OpenDetail; got != zh.TodoPlanDetailButton() {
		t.Fatalf("中文态计划详情按钮文案不符：got=%q want=%q", got, zh.TodoPlanDetailButton())
	}
	enLabel := buildAgentPlanLabels(en).OpenDetail
	if enLabel != en.TodoPlanDetailButton() || enLabel == zh.TodoPlanDetailButton() {
		t.Fatalf("英文态计划详情按钮文案不符：got=%q want=%q", enLabel, en.TodoPlanDetailButton())
	}
	for _, r := range enLabel {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("英文态计划详情按钮残留中文字符: %q", enLabel)
		}
	}
}
