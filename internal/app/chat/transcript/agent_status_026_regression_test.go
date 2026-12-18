// agent_status_026_regression_test.go 先红后绿回归验证 P0 #026：
//  1. 运行态（busy）下，无论末行是 ItemReply / ItemToolGroup / ItemThinking / ItemUser，
//     多智能体状态胶囊（ItemAgentStatus）均严格位于思考/运行状态行（ItemTail）正上方；
//  2. 非 busy 回合结束后，多智能体状态胶囊严格位于快捷操作栏（ItemFooter）正上方；
//  3. 无 ItemAgentStatus 时常规嵌入式 HasTail 行为完全无回归；
//  4. 拆分独立 ItemTail 严格保持 #016 行身份稳定（0 重建、0 漂移）与真渲染几何顺序（Status.Y < Tail.Y）。
package transcript

import (
	"context"
	"math"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

func indexOfItemKind(items []state.TranscriptItem, kind state.TranscriptItemKind) int {
	for i, it := range items {
		if it.Kind == kind {
			return i
		}
	}
	return -1
}

func TestIssue026LogicalOrderRunningStatusAboveTailAndIdleStatusAboveFooter(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

	makeHarness := func(sid string, tasks []TaskCapsuleItem) (*state.App, *view, *fakeTaskProjectionProvider) {
		a := newWiringTestApp()
		a.Prefs.ShowThinking = true
		a.RT = state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
		t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

		prov := newFakeTaskProjectionProvider()
		if len(tasks) > 0 {
			prov.SetTasks(sid, tasks)
		}
		return a, newView(a, &Host{TaskProjection: prov}), prov
	}

	// 场景 1：运行态（busy）下末行分别为 ItemReply / ItemToolGroup / ItemThinking / ItemUser / 空消息未分组，
	// 均必须满足 ItemAgentStatus 索引严格 < ItemTail 索引，且前置行不得残留 HasTail=true。
	busyCases := []struct {
		name     string
		msgs     []*state.ChatMessage
		tasks    []TaskCapsuleItem
		wantTool bool
	}{
		{
			name: "last_is_reply_round_anchored",
			msgs: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "请分析仓库", Done: true, CreatedAt: now},
				{Id: 2, Seq: 1, Mine: false, Text: "正在调度子智能体分析…", Done: false, CreatedAt: now, StartedAt: now},
			},
			tasks: []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning, CreatedAt: now.UnixMilli()}},
		},
		{
			name: "last_is_tool_group_round_anchored",
			msgs: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "并行扫描代码", Done: true, CreatedAt: now},
				{
					Id: 2, Seq: 1, Mine: false, Text: "开始派发工具", Done: false, CreatedAt: now, StartedAt: now,
					ToolCalls: []*state.ToolCallEntry{{Id: "tc-1", Name: "read_file", Done: true}},
				},
			},
			tasks:    []TaskCapsuleItem{{ID: "sa-1", ToolCallID: "tc-1", State: TaskCapsuleRunning, CreatedAt: now.UnixMilli()}},
			wantTool: true,
		},
		{
			name: "last_is_thinking_round_anchored",
			msgs: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "先推理再行动", Done: true, CreatedAt: now},
				{Id: 2, Seq: 1, Mine: false, Thinking: "正在思考并行拆分策略", Done: false, CreatedAt: now, StartedAt: now},
			},
			tasks: []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning, CreatedAt: now.UnixMilli()}},
		},
		{
			name: "last_is_user_with_standalone_tail",
			msgs: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "启动新任务", Done: true, CreatedAt: now},
			},
			tasks: []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning, CreatedAt: now.UnixMilli()}},
		},
		{
			name: "unmatched_active_task_with_standalone_tail",
			msgs: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "启动未匹配时间窗的活跃任务", Done: true, CreatedAt: now},
			},
			tasks: []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning}},
		},
		{
			name:  "ungrouped_status_with_standalone_tail",
			msgs:  nil,
			tasks: []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning}},
		},
	}

	for _, tc := range busyCases {
		t.Run(tc.name, func(t *testing.T) {
			sid := "sess-026-" + tc.name
			a, v, _ := makeHarness(sid, tc.tasks)
			sv := &state.SessionView{Id: sid, Messages: tc.msgs, Cancel: func() {}}
			a.CurrentID = sv.Id
			a.Views[sv.Id] = sv
			cp := a.ActivePane()
			cp.SessionID = sv.Id
			vp := a.TranscriptViewportFor(cp, sv)
			scrollSt := kit.EnsureScroll(&vp.ScrollState)

			snap := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
			statusIdx := indexOfItemKind(snap.items, state.ItemAgentStatus)
			tailIdx := indexOfItemKind(snap.items, state.ItemTail)
			if statusIdx < 0 || tailIdx < 0 {
				t.Fatalf("[%s] 运行态应同时存在 ItemAgentStatus(%d) 与独立 ItemTail(%d)，items=%+v", tc.name, statusIdx, tailIdx, snap.items)
			}
			if statusIdx >= tailIdx {
				t.Fatalf("[%s] 运行态 ItemAgentStatus(%d) 必须严格位于 ItemTail(%d) 正上方！items=%+v", tc.name, statusIdx, tailIdx, snap.items)
			}
			for i, it := range snap.items {
				if it.HasTail {
					t.Fatalf("[%s] 拆出独立 ItemTail 后任何前置行不得残留 HasTail=true（idx=%d kind=%v）", tc.name, i, it.Kind)
				}
			}
			if !snap.tail.running {
				t.Fatalf("[%s] 拆出独立 ItemTail 后 snap.tail.running 必须保持 true", tc.name)
			}
			if tc.wantTool {
				gk := ""
				for _, it := range snap.items {
					if it.Kind == state.ItemToolGroup {
						gk = it.GroupKey
					}
				}
				if gk == "" || !snap.groups[gk].tailLive {
					t.Fatalf("[%s] 拆出 ItemTail 后末行工具组 tailLive 必须保持 true，gk=%q groups=%+v", tc.name, gk, snap.groups)
				}
			}
			// 校验 listItems 中宿主行已剥离 TurnMessages，避免流式增长触发重建。
			for _, row := range snap.listItems {
				if row.Kind != state.ItemDelivery && len(row.TurnMessages) != 0 {
					t.Fatalf("[%s] listItems 非交付行不应残留 TurnMessages：row=%+v", tc.name, row)
				}
			}
		})
	}

	// 场景 2：非 busy 回合结束态，严格保持 正文 → ItemAgentStatus → ItemFooter（无 ItemTail）。
	t.Run("idle_settled_status_above_footer", func(t *testing.T) {
		const sid = "sess-026-idle"
		a, v, _ := makeHarness(sid, []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleDone, CreatedAt: now.UnixMilli()}})
		sv := &state.SessionView{
			Id: sid,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "请总结改动", Done: true, CreatedAt: now},
				{Id: 2, Seq: 1, Mine: false, Text: "全部核验通过。", Done: true, CreatedAt: now, StartedAt: now, FinishedAt: now.Add(time.Second)},
			},
		}
		a.CurrentID = sv.Id
		a.Views[sv.Id] = sv
		cp := a.ActivePane()
		cp.SessionID = sv.Id
		vp := a.TranscriptViewportFor(cp, sv)
		scrollSt := kit.EnsureScroll(&vp.ScrollState)

		snap := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
		statusIdx := indexOfItemKind(snap.items, state.ItemAgentStatus)
		footerIdx := indexOfItemKind(snap.items, state.ItemFooter)
		tailIdx := indexOfItemKind(snap.items, state.ItemTail)
		if statusIdx < 0 || footerIdx < 0 || statusIdx >= footerIdx {
			t.Fatalf("非 busy 回合结束态必须满足 ItemAgentStatus(%d) < ItemFooter(%d)，items=%+v", statusIdx, footerIdx, snap.items)
		}
		if tailIdx >= 0 {
			t.Fatalf("已正常结算回合不应出现 ItemTail，tailIdx=%d", tailIdx)
		}
	})

	// 场景 3：同时内嵌 ShowActions 与 HasTail（例如停止/有未完成待办），顺序为 正文 → ItemAgentStatus → ItemFooter → ItemTail。
	t.Run("both_footer_and_tail_split_after_status", func(t *testing.T) {
		const sid = "sess-026-stopped"
		a, v, _ := makeHarness(sid, []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleStopped, CreatedAt: now.UnixMilli()}})
		sv := &state.SessionView{
			Id:       sid,
			LastStop: &session.TurnStop{Reason: session.StopReasonAborted},
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "执行任务", Done: true, CreatedAt: now},
				{Id: 2, Seq: 1, Mine: false, Text: "部分完成。", Done: true, Stopped: true, CreatedAt: now},
			},
		}
		a.CurrentID = sv.Id
		a.Views[sv.Id] = sv
		cp := a.ActivePane()
		cp.SessionID = sv.Id
		vp := a.TranscriptViewportFor(cp, sv)
		scrollSt := kit.EnsureScroll(&vp.ScrollState)

		snap := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
		statusIdx := indexOfItemKind(snap.items, state.ItemAgentStatus)
		footerIdx := indexOfItemKind(snap.items, state.ItemFooter)
		tailIdx := indexOfItemKind(snap.items, state.ItemTail)
		if !(statusIdx >= 0 && footerIdx > statusIdx && tailIdx > footerIdx) {
			t.Fatalf("同时存在操作栏与续写尾槽时必须满足 status(%d) < footer(%d) < tail(%d)，items=%+v", statusIdx, footerIdx, tailIdx, snap.items)
		}
	})

	// 场景 4：无 ItemAgentStatus 时常规嵌入式 HasTail 行为 0 回归，且随后派发子智能体拆出 ItemTail 时宿主行 listItems 0 变化。
	t.Run("no_status_preserves_embedded_tail_and_split_keeps_row_identity", func(t *testing.T) {
		const sid = "sess-026-stable"
		a, v, prov := makeHarness(sid, nil)
		sv := &state.SessionView{
			Id:     sid,
			Cancel: func() {},
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "开始分析", Done: true, CreatedAt: now},
				{Id: 2, Seq: 1, Mine: false, Text: "初步查看上下文…", Done: false, CreatedAt: now, StartedAt: now},
			},
		}
		a.CurrentID = sv.Id
		a.Views[sv.Id] = sv
		cp := a.ActivePane()
		cp.SessionID = sv.Id
		vp := a.TranscriptViewportFor(cp, sv)
		scrollSt := kit.EnsureScroll(&vp.ScrollState)

		snapBefore := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
		lastBefore := snapBefore.items[len(snapBefore.items)-1]
		if lastBefore.Kind != state.ItemReply || !lastBefore.HasTail {
			t.Fatalf("无状态胶囊时末行回复应维持嵌入式 HasTail，got=%+v", lastBefore)
		}
		replyRowBefore, ok := findListItemByKey(snapBefore.listItems, "reply-2")
		if !ok {
			t.Fatal("未找到 reply-2")
		}

		// 随后派发子智能体，触发 HasTail 拆分为独立 ItemTail。
		prov.SetTasks(sid, []TaskCapsuleItem{{ID: "sa-1", State: TaskCapsuleRunning, CreatedAt: now.UnixMilli()}})
		snapAfter := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
		replyRowAfter, ok := findListItemByKey(snapAfter.listItems, "reply-2")
		if !ok {
			t.Fatal("拆分后未找到 reply-2")
		}
		if !reflect.DeepEqual(replyRowBefore, replyRowAfter) {
			t.Fatalf("拆分 ItemTail 不得改变 reply-2 的 listItems 身份：\nbefore=%+v\nafter=%+v", replyRowBefore, replyRowAfter)
		}
		statusRow1, ok1 := findListItemByKey(snapAfter.listItems, "agent-status-"+sv.UiKey()+"-r0")
		tailRow1, ok2 := findListItemByKey(snapAfter.listItems, "transcript-tail")
		if !ok1 || !ok2 {
			t.Fatalf("拆分后应存在稳定键 agent-status 与 transcript-tail：listItems=%+v", snapAfter.listItems)
		}

		// 紧接着追加工具调用，验证胶囊行与 ItemTail 行身份 0 变更（0 重建）。
		sv.Messages[1].ToolCalls = append(sv.Messages[1].ToolCalls, &state.ToolCallEntry{Id: "tc-2", Name: "grep", Done: true})
		snapWithTool := v.computeTranscriptSnap(sv, cp, vp, scrollSt, sv.Id, sv.UiKey(), false, now, 0)
		statusRow2, _ := findListItemByKey(snapWithTool.listItems, statusRow1.Key)
		tailRow2, _ := findListItemByKey(snapWithTool.listItems, tailRow1.Key)
		if !reflect.DeepEqual(statusRow1, statusRow2) || !reflect.DeepEqual(tailRow1, tailRow2) {
			t.Fatalf("流式追加工具调用期间胶囊与 ItemTail 行身份必须保持 0 变化：\nstatus: %+v vs %+v\ntail: %+v vs %+v",
				statusRow1, statusRow2, tailRow1, tailRow2)
		}
	})
}

func TestIssue026RenderedGeometryCapsuleStrictlyAboveRunningTailAndIdleFooter(t *testing.T) {
	a := newWiringTestApp()
	a.RT = state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir()})
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })

	const sid = "sess-026-geom"
	now := time.Now()
	prov := newFakeTaskProjectionProvider()
	prov.SetTasks(sid, []TaskCapsuleItem{
		{
			ID: "sa-1", ParentID: sid, ChildSessionID: "child-sa-1", ToolCallID: "tc-1",
			Description: "核验排序几何", Agent: "explore", State: TaskCapsuleRunning,
			CurrentActivity: "正在排查状态胶囊排序",
			Avatar:          display.Avatar{Color: "blue"},
			CreatedAt:       now.UnixMilli(), StartedAt: now.Add(-12 * time.Second).UnixMilli(),
		},
		{
			ID: "sa-2", ParentID: sid, ChildSessionID: "child-sa-2", ToolCallID: "tc-1",
			Description: "核验点阵脉冲", Agent: "verify", State: TaskCapsuleRunning,
			Avatar:    display.Avatar{Color: "violet"},
			CreatedAt: now.Add(time.Millisecond).UnixMilli(), StartedAt: now.Add(-10 * time.Second).UnixMilli(),
		},
	})

	var statusMounts atomic.Int32
	prevObs := testTaskCapsuleObserver
	testTaskCapsuleObserver = func(event, _ string) {
		if event == "mount" {
			statusMounts.Add(1)
		}
	}
	t.Cleanup(func() { testTaskCapsuleObserver = prevObs })

	sv := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请验证运行态胶囊位于思考状态行上方", Done: true, CreatedAt: now},
			{
				Id: 2, Seq: 1, Mine: false,
				Text:         "正在调度子智能体并行分析上下文，请稍候…",
				Done:         false,
				CreatedAt:    now,
				StartedAt:    now.Add(-4 * time.Second),
				FirstWordAt:  now.Add(-3 * time.Second),
				OutputTokens: 64,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-1", Name: "read_file", Done: true},
				},
			},
		},
	}
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sv.Cancel = cancel
	a.CurrentID = sv.Id
	a.Sessions = []session.Summary{{ID: sv.Id, Title: "#026 几何回归"}}
	a.Views[sv.Id] = sv
	cp := a.ActivePane()
	cp.SessionID = sv.Id

	p := kit.PlumePalette(false, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	h := &Host{
		Composer:       &composer.Host{},
		TaskProjection: prov,
	}

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				BuildChatPaneFor(a, h, cp)
			})
		})
	}, 960, 720)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	msgs := locales.In("zh-Hans")
	regionTitle := msgs.AgentStatusHeaderTitle()
	headerLabel := msgs.AgentStatusWorkingMany(2) + " · 正在排查状态胶囊排序"

	replyRect, ok := tt.Find("正在调度子智能体并行分析上下文，请稍候…")
	if !ok {
		t.Fatalf("未找到流式回复正文，texts=%q", tt.Texts())
	}
	statusAcc, ok := tt.AccessByRole(ui.RoleRegion, regionTitle)
	if !ok {
		t.Fatalf("未找到状态胶囊 RoleRegion(%q)，texts=%q", regionTitle, tt.Texts())
	}
	// 运行状态行必然渲染 tok/s 速率或运行态耗时读数。
	var runningTailRect ui.Rect
	foundRunningTail := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleText && acc.Bounds.W > 0 && acc.Bounds.H > 0 &&
			(strings.Contains(acc.Name, "tok/s") || strings.Contains(acc.Name, "tokens")) {
			runningTailRect = acc.Bounds
			foundRunningTail = true
			break
		}
	}
	if !foundRunningTail {
		t.Fatalf("运行态未找到思考/运行状态行（ItemTail），texts=%q", tt.Texts())
	}

	// 核心几何硬断言：正文 < 多智能体状态胶囊 < 思考/运行状态行，零垂直重叠！
	if statusAcc.Bounds.Y <= replyRect.Y {
		t.Fatalf("ItemAgentStatus 应位于正文下方：reply=%+v status=%+v", replyRect, statusAcc.Bounds)
	}
	if statusAcc.Bounds.Y+statusAcc.Bounds.H > runningTailRect.Y+0.5 {
		t.Fatalf("运行态 ItemAgentStatus 必须严格位于思考/运行状态行 (ItemTail) 正上方且零重叠！status=%+v tail=%+v",
			statusAcc.Bounds, runningTailRect)
	}

	// 验证点击胶囊展开浮层期间，文档流中胶囊与下方运行状态行 Y 坐标严格 0.0px 零顶飞。
	mountsBefore := statusMounts.Load()
	if mountsBefore == 0 {
		t.Fatal("首帧应触发至少 1 次状态胶囊挂载")
	}
	headerBtn, ok := tt.AccessByRole(ui.RoleButton, headerLabel)
	if !ok {
		t.Fatalf("未找到状态胶囊触发按钮(%q)，texts=%q", headerLabel, tt.Texts())
	}
	tt.ClickAt(headerBtn.Bounds.Center())
	tt.Frame()
	tt.Frame()
	statusAfterOpen, _ := tt.AccessByRole(ui.RoleRegion, regionTitle)
	if math.Abs(float64(statusAfterOpen.Bounds.Y-statusAcc.Bounds.Y)) > 0.01 ||
		math.Abs(float64(statusAfterOpen.Bounds.H-statusAcc.Bounds.H)) > 0.01 {
		t.Fatalf("展开正上方浮层严禁顶飞胶囊或改变文档流高度：before=%+v after=%+v", statusAcc.Bounds, statusAfterOpen.Bounds)
	}
	if statusMounts.Load() != mountsBefore {
		t.Fatalf("展开浮层期间胶囊严禁重建：before=%d after=%d", mountsBefore, statusMounts.Load())
	}

	// 先收拢浮层再结算回合（非 busy）：追加最终结算回复后，ItemTail 消失，快捷操作栏落于状态胶囊正下方（Status.Y < Footer.Y）。
	tt.ClickAt(headerBtn.Bounds.Center())
	tt.Frame()
	sv.Cancel = nil
	sv.Messages[1].Done = true
	sv.Messages[1].FinishedAt = time.Now()
	sv.Messages = append(sv.Messages, &state.ChatMessage{
		Id: 3, Seq: 2, Mine: false,
		Text:       "已完成全部核验结论。",
		Done:       true,
		CreatedAt:  time.Now(),
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
	})
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Frame()

	statusIdle, ok := tt.AccessByRole(ui.RoleRegion, regionTitle)
	if !ok {
		t.Fatalf("回合结束后状态胶囊丢失，texts=%q", tt.Texts())
	}
	foundCopy := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Name == "复制" && acc.Bounds.H > 0 &&
			acc.Bounds.Y > statusIdle.Bounds.Y+statusIdle.Bounds.H-1 {
			foundCopy = true
			break
		}
	}
	if !foundCopy {
		t.Fatalf("回合结束后未找到位于状态胶囊下方的快捷操作栏按钮，texts=%q", tt.Texts())
	}
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleText && strings.Contains(acc.Name, "tok/s") {
			t.Fatalf("非 busy 结算回合后不应继续显示运行状态行，acc=%+v", acc)
		}
	}
	if statusMounts.Load() != mountsBefore {
		t.Fatalf("从运行态结算到非 busy 态，状态胶囊应保持 0 重建：before=%d after=%d", mountsBefore, statusMounts.Load())
	}
	assertCleanReactive(t, tt)
}
