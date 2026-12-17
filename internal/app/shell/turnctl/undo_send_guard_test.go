// undo_send_guard_test.go 回归验证文件撤销锁定期间的直接发送、异步命令展开、队列立即发送、追加自动续发、
// 运行中插话、PendingSendNow 退回与模型不可用分支均只在真正启动或成功排队后才消费输入。
package turnctl

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	chatcomposer "plume/internal/app/chat/composer"
	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/session"
)

func attachUndoSendTestWiring(tc *Controller, a *state.App) {
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges
	tc.ChatComposer = &chatcomposer.Host{
		TurnQueueHost: chatcomposer.TurnQueueHost{
			SendMessageToViewWithDelivery: tc.SendMessageToViewWithDelivery,
		},
	}
}

func collectUserMessageTexts(t *testing.T, st *session.Store, sid string) []string {
	t.Helper()
	msgs, err := st.Messages(context.Background(), sid)
	if err != nil {
		t.Fatalf("Messages(%q): %v", sid, err)
	}
	var out []string
	for _, m := range msgs {
		if m.Role == "user" {
			out = append(out, strings.TrimSpace(m.SpokenText()))
		}
	}
	return out
}

func collectQueueTexts(items []session.QueueItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

func TestAsyncComposerSendRechecksOrigin(t *testing.T) {
	for _, change := range []string{"附件", "引文", "引擎卸载", "切入分屏"} {
		t.Run(change, func(t *testing.T) {
			tc, _, a, st, updates, model := newEngineTestHarness(t, newMockEngineRunner())
			sum, err := st.CreateWithOptions(context.Background(), session.CreateOptions{
				CWD: t.TempDir(), Model: model.Id, HarnessID: model.EngineMeta().HarnessID(),
			})
			if err != nil {
				t.Fatal(err)
			}
			view := &state.SessionView{Id: sum.ID}
			a.Sessions = []session.Summary{sum}
			a.Views[sum.ID] = view
			a.CurrentID = sum.ID
			a.ActivePane().SessionID = sum.ID
			origin := a.ActivePane().EnsureComposer()
			origin.Input = "/review"
			origin.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "notes.txt"}}
			origin.Quotes = []state.DraftQuote{{Id: "q-1", Text: "参考"}}
			tc.SubmitComposer(origin.Input, false, nil)
			if !origin.Ac.Expanding {
				t.Fatal("应先异步展开命令")
			}

			var secondary *state.ChatPane
			switch change {
			case "附件":
				origin.Attachments[0].Id = "att-2"
			case "引文":
				origin.Quotes[0].Id = "q-2"
			case "引擎卸载":
				a.Models = []state.ComposerModel{{Id: "native/other"}}
			case "切入分屏":
				var ok bool
				secondary, ok = a.Composer.Panes.OpenSecondary("other")
				if !ok {
					t.Fatal("无法创建副屏")
				}
				a.CurrentID = secondary.SessionID
				secondary.EnsureComposer().Ac.Expanding = true
			}
			wantAtts := slices.Clone(origin.Attachments)
			wantQuotes := slices.Clone(origin.Quotes)
			waitCond(t, updates, "等待原窗格解除展开状态", func() bool { return !origin.Ac.Expanding })
			if view.Cancel != nil || len(view.Messages) != 0 || len(view.Queue) != 0 || origin.Input != "/review" ||
				!slices.Equal(origin.Attachments, wantAtts) || !state.DraftQuotesEqual(origin.Quotes, wantQuotes) {
				t.Fatal("展开期间目标或草稿已变化，必须保留当前草稿且不投递")
			}
			if secondary != nil {
				if !secondary.Composer.Ac.Expanding {
					t.Fatal("主屏回调误解锁了副屏")
				}
				a.Composer.Panes.ClosePane(secondary.ID)
				a.CurrentID = sum.ID
				if a.ActivePane().EnsureComposer().Ac.Expanding {
					t.Fatal("切回单屏后仍然处于展开状态")
				}
			}
		})
	}
}

func TestUndoWindowPreservesDraftAndAsyncExpandThenRetriesOnce(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	attachUndoSendTestWiring(tc, a)

	ws := t.TempDir()
	cmdDir := filepath.Join(ws, ".plume", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "hello.md"), []byte("展开后的指令正文"), 0o644); err != nil {
		t.Fatal(err)
	}

	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		CWD:       ws,
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	a.CurrentID = sum.ID
	a.ActivePane().SessionID = sum.ID

	att := state.PendingAttachment{Id: "att-1", Name: "notes.txt", SourcePath: filepath.Join(ws, "notes.txt")}
	qt := state.DraftQuote{Id: "q-1", Text: "参考片段", From: "assistant"}

	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if err != nil {
		t.Fatalf("BeginUndoFor: %v", err)
	}
	defer func() {
		if releaseUndo != nil {
			releaseUndo()
		}
	}()

	// 1. 空闲会话同步直发（正文 + 附件 + 引用）：撤销中拒绝，完整保留草稿且 0 消息执行。
	a.Composer.Input = "撤销期草稿正文"
	a.Composer.Attachments = []state.PendingAttachment{att}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	a.RT.FlushDB()
	drainUpdates(updates)

	if a.Composer.Input != "撤销期草稿正文" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("同步发送被拒时必须保留完整草稿/附件/引用：input=%q atts=%d quotes=%d",
			a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	if len(view.Messages) != 0 || len(a.PendingToasts) == 0 {
		t.Fatalf("撤销期拒启应弹提示且不得追加消息：msgs=%d toasts=%+v", len(view.Messages), a.PendingToasts)
	}

	// 2. 异步命令展开（/hello）后遇撤销锁：解锁 Expanding 并保留未展开原稿、附件与引用。
	a.Composer.Input = "/hello"
	a.Composer.Attachments = []state.PendingAttachment{att}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	waitCond(t, updates, "等待异步命令展开回调完成", func() bool {
		return !a.ActivePane().EnsureComposer().Ac.Expanding
	})
	a.RT.FlushDB()
	drainUpdates(updates)

	if a.Composer.Input != "/hello" || len(a.Composer.Attachments) != 1 || len(a.Composer.Quotes) != 1 {
		t.Fatalf("异步展开后被撤销锁拒绝应保留未展开原稿：input=%q atts=%d quotes=%d",
			a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}

	// 3. 当用户草稿区已有新内容时，直接调用 SendMessageToViewWithDelivery 拒启绝不覆盖用户输入。
	a.Composer.Input = "用户后来新写的内容"
	a.Composer.Attachments = nil
	a.Composer.Quotes = nil
	if tc.SendMessageToViewWithDelivery(view, false, "旧草稿不应覆盖", []state.PendingAttachment{att}, []state.DraftQuote{qt}, commands.DeliveryDefault, false) {
		t.Fatal("撤销期空闲直发应返回 false")
	}
	if a.Composer.Input != "用户后来新写的内容" || len(a.Composer.Attachments) != 0 || len(a.Composer.Quotes) != 0 {
		t.Fatalf("拒启退稿不得覆盖用户已输入的新草稿：input=%q atts=%d quotes=%d",
			a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}

	mu.Lock()
	if len(executed) != 0 {
		t.Fatalf("撤销期间不得执行任何回合：executed=%v", executed)
	}
	mu.Unlock()

	// 4. 撤销结束后重试：仅执行 1 次、清空草稿、持久化消息与重开会话一致。
	releaseUndo()
	releaseUndo = nil
	a.Composer.Input = "/hello"
	a.Composer.Attachments = []state.PendingAttachment{att}
	a.Composer.Quotes = []state.DraftQuote{qt}
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	waitCond(t, updates, "等待异步展开并完成重试回合", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 1 && view.Cancel == nil && !a.ActivePane().EnsureComposer().Ac.Expanding
	})
	a.RT.FlushDB()
	drainUpdates(updates)

	if a.Composer.Input != "" || len(a.Composer.Attachments) != 0 || len(a.Composer.Quotes) != 0 {
		t.Fatalf("重试成功后应清空草稿：input=%q atts=%d quotes=%d",
			a.Composer.Input, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	mu.Lock()
	gotExec := slices.Clone(executed)
	mu.Unlock()
	if len(gotExec) != 1 || !strings.Contains(gotExec[0], "展开后的指令正文") {
		t.Fatalf("重试应仅执行 1 次展开后的指令：got=%v", gotExec)
	}
	if storedMsgs := collectUserMessageTexts(t, st, sum.ID); len(storedMsgs) != 1 || !strings.Contains(storedMsgs[0], "展开后的指令正文") {
		t.Fatalf("持久化用户消息不一致：got=%v", storedMsgs)
	}
}

func TestUndoWindowQueueSendNowAppendPumpAndRetryOrder(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.Text)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	attachUndoSendTestWiring(tc, a)

	ws := t.TempDir()
	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		CWD:       ws,
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	qA, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-a", Text: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	qB, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-b", Text: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID, Queue: []session.QueueItem{qA, qB}}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	a.CurrentID = sum.ID
	a.ActivePane().SessionID = sum.ID

	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(ws)
	if err != nil {
		t.Fatalf("BeginUndoFor: %v", err)
	}
	defer func() {
		if releaseUndo != nil {
			releaseUndo()
		}
	}()

	// 1. 撤销期间点击立即发送队首甲：保留内存与 SQLite 中的 [甲, 乙]，0 消息执行。
	tc.SendQueueItemNow(view, qA.ID)
	a.RT.FlushDB()
	drainUpdates(updates)

	if got := collectQueueTexts(view.Queue); !slices.Equal(got, []string{"甲", "乙"}) {
		t.Fatalf("立即发送甲被拒后内存队列应保持 [甲, 乙]，实际=%v", got)
	}
	persisted, err := st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := collectQueueTexts(persisted); !slices.Equal(got, []string{"甲", "乙"}) {
		t.Fatalf("立即发送甲被拒后 SQLite 队列应保持 [甲, 乙]，实际=%v", got)
	}
	if len(view.Messages) != 0 {
		t.Fatalf("撤销期拒启不得生成消息气泡，实际=%d", len(view.Messages))
	}

	// 2. 撤销期间追加丙并触发自动续发：丙排在乙后，原队首甲保留不丢，输入框消费丙。
	a.Composer.Input = "丙"
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	a.RT.FlushDB()
	drainUpdates(updates)

	if a.Composer.Input != "" {
		t.Fatalf("丙已成功追加到队尾，输入框应清空，实际=%q", a.Composer.Input)
	}
	if got := collectQueueTexts(view.Queue); !slices.Equal(got, []string{"甲", "乙", "丙"}) {
		t.Fatalf("追加丙遇撤销拒启后内存队列应为 [甲, 乙, 丙]，实际=%v", got)
	}
	persisted, err = st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := collectQueueTexts(persisted); !slices.Equal(got, []string{"甲", "乙", "丙"}) {
		t.Fatalf("追加丙遇撤销拒启后 SQLite 队列应为 [甲, 乙, 丙]，实际=%v", got)
	}

	// 3. 未走排队的空闲插发（DeliverySteer）在撤销期失败：返回 false 且保留在输入框。
	a.Composer.Input = "失败的直发"
	if tc.SendMessageToViewWithDelivery(view, false, "失败的直发", nil, nil, commands.DeliverySteer, false) {
		t.Fatal("撤销期不入队的 DeliverySteer 空闲直发应返回 false")
	}
	if a.Composer.Input != "失败的直发" {
		t.Fatalf("直发失败应保留输入框原文，实际=%q", a.Composer.Input)
	}

	// 4. 模型不可用分支：追加丙失败，丙留在输入框，队列仍为 [甲, 乙, 丙]。
	savedModels := a.Models
	a.Models = nil
	a.Composer.Input = "无模型待发"
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	a.RT.FlushDB()
	drainUpdates(updates)
	a.Models = savedModels
	if a.Composer.Input != "无模型待发" {
		t.Fatalf("模型不可用时应保留输入框内容，实际=%q", a.Composer.Input)
	}
	if got := collectQueueTexts(view.Queue); !slices.Equal(got, []string{"甲", "乙", "丙"}) {
		t.Fatalf("模型不可用不得破坏原队列，实际=%v", got)
	}

	// 5. 释放撤销锁并重试：依次按 甲 -> 乙 -> 丙 每条仅执行一次，重开会话队列为空、消息顺序一致。
	releaseUndo()
	releaseUndo = nil
	tc.SendQueueItemNow(view, qA.ID)
	waitCond(t, updates, "等待甲乙丙按序全部执行收敛", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 3 && view.Cancel == nil && len(view.Queue) == 0
	})
	a.RT.FlushDB()
	drainUpdates(updates)

	mu.Lock()
	gotExec := slices.Clone(executed)
	mu.Unlock()
	if !slices.Equal(gotExec, []string{"甲", "乙", "丙"}) {
		t.Fatalf("重试执行顺序或次数错误：got=%v", gotExec)
	}
	persisted, err = st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 0 {
		t.Fatalf("全部发送完毕后重开会话队列应为空，实际=%+v", persisted)
	}
	if storedMsgs := collectUserMessageTexts(t, st, sum.ID); !slices.Equal(storedMsgs, []string{"甲", "乙", "丙"}) {
		t.Fatalf("重开会话持久消息顺序不符：got=%v", storedMsgs)
	}
}

func TestUndoWindowRunningTurnSteerAndPendingSendNowFallback(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	turn1Entered := make(chan struct{})
	turn1Release := make(chan struct{})
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(runCtx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.Text)
		count := len(executed)
		mu.Unlock()
		if count == 1 {
			close(turn1Entered)
			select {
			case <-turn1Release:
			case <-runCtx.Done():
			}
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		}
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	attachUndoSendTestWiring(tc, a)

	wsRun := t.TempDir()
	wsOther := t.TempDir()
	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		CWD:       wsRun,
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	a.CurrentID = sum.ID
	a.ActivePane().SessionID = sum.ID

	// 启动只读首轮（无写盘 mutations 占位），模拟流式思考期遇无关项目文件撤销的真实窗口。
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.PlanModeBySess[sum.ID] = true
	if !tc.StartTurn(view, "首轮任务", nil, false, engModel) {
		t.Fatal("首轮应正常启动")
	}
	select {
	case <-turn1Entered:
	case <-time.After(3 * time.Second):
		t.Fatal("等待首轮进入执行超时")
	}

	// 1. 无关项目持有撤销锁时，运行中会话发送消息转为插话排队应成功受理并清空输入框。
	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(wsOther)
	if err != nil {
		t.Fatalf("BeginUndoFor(other): %v", err)
	}
	a.Composer.Input = "插话项甲"
	tc.SendFromComposerCore(a.Composer.Input, false, nil)
	a.Composer.Input = "排队项乙"
	tc.SendFromComposerCore(a.Composer.Input, true, nil)
	a.RT.FlushDB()
	drainUpdates(updates)

	if a.Composer.Input != "" {
		t.Fatalf("运行中转为插话/排队后输入框应清空，实际=%q", a.Composer.Input)
	}
	if len(view.Queue) != 2 || !view.Queue[0].Steered || view.Queue[0].Text != "插话项甲" || view.Queue[1].Text != "排队项乙" {
		t.Fatalf("运行中插话与后续排队状态不符：queue=%+v", view.Queue)
	}

	// 2. 撤销锁持期间点击 SendQueueItemNow 应拒绝打断当前轮，保留原队列顺序。
	tc.SendQueueItemNow(view, view.Queue[1].ID)
	if view.PendingSendNow != nil || !slices.Equal(collectQueueTexts(view.Queue), []string{"插话项甲", "排队项乙"}) {
		t.Fatalf("撤销期运行中点立即发送不应打断或打乱队列：pending=%+v queue=%+v", view.PendingSendNow, view.Queue)
	}

	// 3. 先释放锁让 SendQueueItemNow 挂起 PendingSendNow，再在旧轮 FinishReply 前拉起撤销锁：
	//    FinishReply 拒启 PendingSendNow 后必须将其洗白为普通项退回队首，且不得挪至队尾。
	releaseUndo()
	firstID := view.Queue[0].ID
	tc.SendQueueItemNow(view, firstID)
	if view.PendingSendNow == nil || view.PendingSendNow.ID != firstID {
		t.Fatalf("应挂起 PendingSendNow=%q，实际=%+v", firstID, view.PendingSendNow)
	}
	releaseUndo2, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(wsOther)
	if err != nil {
		t.Fatalf("BeginUndoFor(second): %v", err)
	}
	close(turn1Release)
	waitCond(t, updates, "等待旧轮收尾并退回 PendingSendNow", func() bool {
		return view.Cancel == nil && view.PendingSendNow == nil
	})
	a.RT.FlushDB()
	drainUpdates(updates)

	if got := collectQueueTexts(view.Queue); !slices.Equal(got, []string{"插话项甲", "排队项乙"}) || view.Queue[0].Steered {
		t.Fatalf("PendingSendNow 拒启后应退回普通队首 [插话项甲, 排队项乙]，实际=%+v", view.Queue)
	}
	persisted, err := st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := collectQueueTexts(persisted); !slices.Equal(got, []string{"插话项甲", "排队项乙"}) {
		t.Fatalf("PendingSendNow 退回队首后 SQLite 顺序应为 [插话项甲, 排队项乙]，实际=%v", got)
	}

	// 4. 释放撤销锁后自动续发按序发出，每条仅执行 1 次。
	releaseUndo2()
	a.AgentRuntime.Workflow.PlanModeBySess[sum.ID] = false
	if _, pumped := tc.PumpIdleQueueHead(view); !pumped {
		t.Fatal("撤销结束后 PumpIdleQueueHead 应成功续发队首")
	}
	waitCond(t, updates, "等待退回队首与后续排队全部完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 3 && view.Cancel == nil && len(view.Queue) == 0
	})
	a.RT.FlushDB()
	drainUpdates(updates)

	mu.Lock()
	gotExec := slices.Clone(executed)
	mu.Unlock()
	if !slices.Equal(gotExec, []string{"首轮任务", "插话项甲", "排队项乙"}) {
		t.Fatalf("最终执行序列不符：got=%v", gotExec)
	}
}
