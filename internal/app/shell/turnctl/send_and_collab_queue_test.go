// send_and_collab_queue_test.go 覆盖 SendToSession（N009/S154）、RunOneshotText（S109）、
// MakeSyncOpenPanelsWithBarrier（S113）、SendCollabQueueItemNow（S136）与 TransferCollabQueueItem（S137-S138/A003）。
package turnctl

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
)

func TestSendToSessionValidationDeliveryModesAndDirectAcceptance(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	turnStarted := make(chan struct{}, 2)
	releaseTurn := make(chan struct{})
	var (
		mu       sync.Mutex
		executed []string
	)
	runner.onRun = func(runCtx context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		mu.Lock()
		executed = append(executed, req.SessionID+":"+req.Text)
		count := len(executed)
		mu.Unlock()
		if count == 1 {
			turnStarted <- struct{}{}
			select {
			case <-releaseTurn:
			case <-runCtx.Done():
			}
		}
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	// 1. 参数与投递模式校验。
	if _, err := tc.SendToSession("", "   ", commands.DeliveryDefault); err == nil {
		t.Fatal("空文本应报错")
	}
	if _, err := tc.SendToSession("", "hello", commands.Delivery("invalid")); err == nil {
		t.Fatal("非法投递模式应报错")
	}

	// 2. 无可用模型、忙碌态与撤销锁校验（且拒绝时不得污染 a.Views）。
	savedModels := a.Models
	a.Models = nil
	if _, err := tc.SendToSession("s-nomodel", "hello", commands.DeliveryDefault); err == nil {
		t.Fatal("无可用模型应报错")
	}
	if a.Views["s-nomodel"] != nil {
		t.Fatal("无模型拒启不得在 a.Views 残留空壳视图")
	}
	a.Models = savedModels

	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID, Loading: true}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view
	if _, err := tc.SendToSession(sum.ID, "loading-msg", commands.DeliveryDefault); err == nil {
		t.Fatal("Loading 状态应拒绝发送")
	}
	view.Loading = false
	view.Compacting = true
	if _, err := tc.SendToSession(sum.ID, "compact-msg", commands.DeliveryDefault); err == nil {
		t.Fatal("Compacting 状态应拒绝发送")
	}
	view.Compacting = false

	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tc.SendToSession(sum.ID, "undo-msg", commands.DeliveryDefault); err == nil {
		t.Fatal("文件撤销锁定中应拒绝发送")
	}
	releaseUndo()

	// 3. 正常启动 + 运行中 FollowUp 排队，均直接消费 bool 受理结果并返回 turn-<sid>-<id>。
	turnID, err := tc.SendToSession(sum.ID, "第一轮", commands.DeliveryDefault)
	if err != nil || !strings.HasPrefix(turnID, "turn-"+sum.ID+"-") {
		t.Fatalf("首轮 SendToSession 异常：turnID=%q err=%v", turnID, err)
	}
	<-turnStarted

	followID, err := tc.SendToSession(sum.ID, "后续排队", commands.DeliveryFollowUp)
	if err != nil || !strings.HasPrefix(followID, "turn-"+sum.ID+"-") {
		t.Fatalf("FollowUp SendToSession 异常：turnID=%q err=%v", followID, err)
	}
	if len(view.Queue) != 1 || view.Queue[0].Steered || view.Queue[0].Text != "后续排队" {
		t.Fatalf("FollowUp 应以普通排队入队：queue=%+v", view.Queue)
	}

	close(releaseTurn)
	waitCond(t, updates, "等待首轮与后续排队全部执行完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 2 && view.Cancel == nil && len(view.Queue) == 0
	})

	// 4. 空白页创建草稿发送（sessionID == "" && CurrentID == ""）。
	a.CurrentID = ""
	a.ActivePane().SessionID = ""
	a.Draft = nil
	draftTurnID, err := tc.SendToSession("", "空白页首句", commands.DeliveryDefault)
	if err != nil || !strings.HasPrefix(draftTurnID, "turn-") || a.Draft == nil {
		t.Fatalf("空白页 SendToSession 应创建草稿并返回 turn ID：turnID=%q draft=%v err=%v", draftTurnID, a.Draft, err)
	}
	waitCond(t, updates, "等待空白页草稿首轮完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 3 && a.Draft == nil
	})
}

func TestRunOneshotTextDirectAndExternalEngineAndCanceledCtx(t *testing.T) {
	runner := newMockEngineRunner()
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, emit func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		if req.Action != "oneshot" {
			t.Errorf("期望 oneshot action，实际=%q", req.Action)
		}
		emit(pluginapi.EngineTurnEvent{Kind: "text", Text: "oneshot-external-ok"})
		return pluginapi.EngineTurnResult{StopReason: "done", InputTokens: 12, OutputTokens: 8}, nil
	}
	tc, _, a, _, updates, engModel := newEngineTestHarness(t, runner)

	// 1. 外部引擎直接走 Runner。
	out, usage, err := tc.RunOneshotText(context.Background(), engModel, "s-one", "/tmp", "sys", "hello")
	if err != nil || out != "oneshot-external-ok" || usage.InputTokens != 12 || usage.OutputTokens != 8 {
		t.Fatalf("外部引擎 RunOneshotText 异常：out=%q usage=%+v err=%v", out, usage, err)
	}

	// 2. 非外部引擎通过 CallUI 构造模型并优先消费注入的 ResolveComposerModelPricing。
	pricingCalled := false
	tc.ResolveComposerModelPricing = func(m state.ComposerModel) *llm.ModelPricing {
		pricingCalled = m.ModelID == "direct-v1"
		return &llm.ModelPricing{Input: 1.5, Output: 3.0}
	}
	directModel := state.ComposerModel{
		Id: "anthropic/direct-v1", ProviderID: "anthropic", ModelID: "direct-v1", Name: "Direct",
	}
	a.NewProviderModel = func(state.ComposerModel) agent.Model {
		return oneshotStubModel{reply: "direct-reply-ok"}
	}
	done := make(chan struct{})
	var (
		directOut string
		directErr error
	)
	go func() {
		defer close(done)
		directOut, _, directErr = tc.RunOneshotText(context.Background(), directModel, "", "", "sys", "hi")
	}()
	deadline := time.After(5 * time.Second)
	for done != nil {
		select {
		case fn := <-updates:
			fn()
		case <-done:
			done = nil
		case <-deadline:
			t.Fatal("等待直接模型 RunOneshotText 完成超时")
		}
	}
	if directErr != nil || directOut != "direct-reply-ok" || !pricingCalled {
		t.Fatalf("直接模型 RunOneshotText 异常：out=%q pricingCalled=%v err=%v", directOut, pricingCalled, directErr)
	}

	// 3. 已取消上下文直接失败返回 context.Canceled。
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := tc.RunOneshotText(cctx, directModel, "", "", "sys", "hi"); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消上下文应返回 context.Canceled，实际=%v", err)
	}
}

type oneshotStubModel struct{ reply string }

func (m oneshotStubModel) Stream(_ context.Context, _ []llm.Message, onDelta func(string)) (llm.Message, error) {
	if onDelta != nil {
		onDelta(m.reply)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: m.reply}},
		StopReason: llm.StopDone,
	}, nil
}

func TestMakeSyncOpenPanelsWithBarrierDetectsBranchMutation(t *testing.T) {
	tc, _, a, _, _, _ := newEngineTestHarness(t, newMockEngineRunner())
	cwd := t.TempDir()
	a.Sessions = []session.Summary{{ID: "s-br", CWD: cwd}}
	a.CurrentID = "s-br"
	e := a.WorkspaceCacheEntryFor(cwd)
	e.HasBranch = true
	e.Branches = gitutil.BranchList{Current: "main"}

	var (
		syncForces []bool
		mutated    []string
	)
	syncFn := tc.MakeSyncOpenPanelsWithBarrier(
		func(force bool) { syncForces = append(syncForces, force) },
		func(dir string) { mutated = append(mutated, dir) },
	)

	// 首次观测只记录初始分支，不误报分支变更。
	syncFn(false)
	if len(syncForces) != 1 || syncForces[0] || len(mutated) != 0 {
		t.Fatalf("首次同步不应触发分支变更通知：forces=%v mutated=%v", syncForces, mutated)
	}
	// 同分支重复同步不触发变更。
	syncFn(true)
	if len(syncForces) != 2 || !syncForces[1] || len(mutated) != 0 {
		t.Fatalf("同分支重复同步不应触发变更：forces=%v mutated=%v", syncForces, mutated)
	}
	// 分支切换到 feature/x 触发一次变更回调。
	e.Branches = gitutil.BranchList{
		Current: "feature/x",
	}
	syncFn(false)
	if !slices.Equal(mutated, []string{cwd}) {
		t.Fatalf("分支切换应上报变更目录 %q，实际=%v", cwd, mutated)
	}
}

func TestSendCollabQueueItemNowDispatchesAndGuardsErrors(t *testing.T) {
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
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	sum, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID()})
	if err != nil {
		t.Fatal(err)
	}
	q1, err := st.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-now-1", Text: "立刻发送项"})
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID, Queue: []session.QueueItem{q1}}
	a.Sessions = []session.Summary{sum}
	a.Views[sum.ID] = view

	runSync := func(fn func() error) error {
		ch := make(chan error, 1)
		go func() { ch <- fn() }()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				u()
			case out := <-ch:
				return out
			case <-deadline:
				t.Fatal("等待 UI 同步调用返回超时")
			}
		}
	}

	// 1. 撤销锁期间拒绝立即派发并保留队列项。
	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := runSync(func() error { return tc.SendCollabQueueItemNow(ctx, sum.ID, q1.ID) }); err == nil {
		t.Fatal("撤销锁期间 SendCollabQueueItemNow 应返回错误")
	}
	if len(view.Queue) != 1 {
		t.Fatalf("拒启后队列项应保留：queue=%+v", view.Queue)
	}
	releaseUndo()

	// 2. 释放撤销锁后成功立即派发。
	if err := runSync(func() error { return tc.SendCollabQueueItemNow(ctx, sum.ID, q1.ID) }); err != nil {
		t.Fatalf("SendCollabQueueItemNow 应成功派发：%v", err)
	}
	waitCond(t, updates, "等待立即派发轮次完成", func() bool {
		mu.Lock()
		n := len(executed)
		mu.Unlock()
		return n == 1 && view.Cancel == nil && len(view.Queue) == 0
	})
}

func TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var (
		mu           sync.Mutex
		childRunCnt  atomic.Int32
		capturedReqs []pluginapi.EngineTurnRequest
	)
	runner.onRun = func(_ context.Context, _ string, req pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		childRunCnt.Add(1)
		mu.Lock()
		capturedReqs = append(capturedReqs, req)
		mu.Unlock()
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges

	parentSum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	childSum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		ParentID:  parentSum.ID,
		Owner:     "plume.side-chat",
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	unrelatedSum, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Model:     engModel.Id,
		HarnessID: engModel.EngineMeta().HarnessID(),
	})
	if err != nil {
		t.Fatal(err)
	}

	refPath := filepath.Join(t.TempDir(), "notes.go")
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	q1, err := st.Enqueue(ctx, parentSum.ID, session.QueueItem{
		ID:   "q-xfer-1",
		Text: "转交任务一",
		Attachments: []llm.Content{{
			Type:      "image",
			MediaType: "image/png",
			Path:      imgPath,
			Name:      "shot.png",
		}},
		FileRefs: []llm.FileAttachment{{
			Name:      "notes.go",
			Path:      refPath,
			Kind:      "file",
			MediaType: "text/plain",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	q2, err := st.Enqueue(ctx, parentSum.ID, session.QueueItem{
		ID:   "q-xfer-2",
		Text: "留在父队列的新项",
	})
	if err != nil {
		t.Fatal(err)
	}

	parentView := &state.SessionView{Id: parentSum.ID, Queue: []session.QueueItem{q1, q2}}
	a.Sessions = []session.Summary{parentSum, childSum, unrelatedSum}
	a.Views[parentSum.ID] = parentView

	runTransfer := func(pid, cid, iid string) error {
		ch := make(chan error, 1)
		go func() { ch <- tc.TransferCollabQueueItem(ctx, pid, cid, iid) }()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				u()
			case out := <-ch:
				return out
			case <-deadline:
				t.Fatal("等待 TransferCollabQueueItem 返回超时")
			}
		}
	}

	// 1. 非父子关系必须拒绝，来源项保持完好。
	if err := runTransfer(parentSum.ID, unrelatedSum.ID, q1.ID); err == nil || errors.Is(err, ErrTransferSourceCleanupFailed) {
		t.Fatalf("非父子会话转交应被拒且不得标为来源清理失败：err=%v", err)
	}
	if len(parentView.Queue) != 2 || childRunCnt.Load() != 0 {
		t.Fatalf("非父子拒交后不得改动队列或发送：queue=%d runs=%d", len(parentView.Queue), childRunCnt.Load())
	}

	// 2. 目标受理被拒（撤销锁）：区分未受理错误，来源内存与 SQLite 队列均保持完整。
	releaseUndo, err := a.RT.Data.FileChanges.Lock.BeginUndoFor(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := runTransfer(parentSum.ID, childSum.ID, q1.ID); err == nil || errors.Is(err, ErrTransferSourceCleanupFailed) {
		t.Fatalf("目标被拒应返回未受理错误，而非清理失败：err=%v", err)
	}
	if len(parentView.Queue) != 2 || childRunCnt.Load() != 0 {
		t.Fatalf("目标拒收不得移除来源队列项：queue=%d runs=%d", len(parentView.Queue), childRunCnt.Load())
	}
	releaseUndo()

	// 3. A003：目标受理后模拟 SQLite 来源清理失败 -> 返回 ErrTransferSourceCleanupFailed，
	//    来源内存项已移除且 QueueOpGen 已推进，目标已收到附件与 FileRefs 且仅执行 1 次。
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_transfer_source_delete
		BEFORE DELETE ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_transfer_delete');
		END;
	`)
	genBefore := parentView.QueueOpGen
	err = runTransfer(parentSum.ID, childSum.ID, q1.ID)
	if !errors.Is(err, ErrTransferSourceCleanupFailed) {
		t.Fatalf("目标受理后来源删库失败应返回 ErrTransferSourceCleanupFailed，实际=%v", err)
	}
	waitCond(t, updates, "等待子会话完成首次转发轮次", func() bool {
		cv := a.Views[childSum.ID]
		return childRunCnt.Load() == 1 && cv != nil && cv.Cancel == nil
	})
	if parentView.QueueOpGen <= genBefore || len(parentView.Queue) != 1 || parentView.Queue[0].ID != q2.ID {
		t.Fatalf("目标受理后父内存队列应移除 q1、保留 q2 并推进 QueueOpGen：gen=%d->%d queue=%+v", genBefore, parentView.QueueOpGen, parentView.Queue)
	}
	// 验证附件与 FileRefs 已完整转发到子会话用户气泡。
	childView := a.Views[childSum.ID]
	if childView == nil || len(childView.Messages) < 1 || len(childView.Messages[0].Images) != 1 ||
		childView.Messages[0].Images[0].Path != imgPath || len(childView.Messages[0].FileRefs) != 1 ||
		childView.Messages[0].FileRefs[0].Path != refPath {
		t.Fatalf("转发消息必须完整保留图片附件与 FileRefs：msgs=%+v", childView.Messages)
	}
	// 此时 SQLite 中仍残留 q1 与 q2。
	persistedBeforeRetry, err := st.ListQueue(ctx, parentSum.ID)
	if err != nil || len(persistedBeforeRetry) != 2 {
		t.Fatalf("删库失败后 SQLite 应仍残留 2 条记录：items=%+v err=%v", persistedBeforeRetry, err)
	}

	// 4. 解除删库故障并重试同一转交：只补清来源 SQLite，绝不向子会话重复发送（runs 保持 1），也不误删 q2。
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_transfer_source_delete;`)
	if err := runTransfer(parentSum.ID, childSum.ID, q1.ID); err != nil {
		t.Fatalf("重试补清来源失败：%v", err)
	}
	if childRunCnt.Load() != 1 {
		t.Fatalf("A003 重试只允许补清来源，严禁重复向子会话发送：runs=%d", childRunCnt.Load())
	}
	persistedAfterRetry, err := st.ListQueue(ctx, parentSum.ID)
	if err != nil || len(persistedAfterRetry) != 1 || persistedAfterRetry[0].ID != q2.ID {
		t.Fatalf("重试补清后 SQLite 应仅剩 q2：items=%+v err=%v", persistedAfterRetry, err)
	}
	if len(parentView.Queue) != 1 || parentView.Queue[0].ID != q2.ID {
		t.Fatalf("重试补清不得误删父队列中的 q2：queue=%+v", parentView.Queue)
	}

	// 5. 清理闭环后再次调用同一 itemID，不再存在待补清记录，返回未找到。
	if err := runTransfer(parentSum.ID, childSum.ID, q1.ID); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("已结清条目再次转交应返回 not found，实际=%v", err)
	}
	if childRunCnt.Load() != 1 {
		t.Fatalf("已结清条目重复调用严禁再次发轮：runs=%d", childRunCnt.Load())
	}
	mu.Lock()
	if len(capturedReqs) != 1 || capturedReqs[0].SessionID != childSum.ID {
		t.Fatalf("子会话请求记录应精确命中 %q 且仅 1 次：reqs=%+v", childSum.ID, capturedReqs)
	}
	mu.Unlock()

	// 6. 父视图未加载（仅在 SQLite 队列中）同样满足 A003 两阶段补清重试。
	delete(a.Views, parentSum.ID)
	execQueueTriggerSQL(t, st.Path(), `
		CREATE TRIGGER fail_transfer_store_delete
		BEFORE DELETE ON queue
		BEGIN
			SELECT RAISE(ABORT, 'disk_full_store_delete');
		END;
	`)
	if err := runTransfer(parentSum.ID, childSum.ID, q2.ID); !errors.Is(err, ErrTransferSourceCleanupFailed) {
		t.Fatalf("纯存储来源项删库失败应返回 ErrTransferSourceCleanupFailed，实际=%v", err)
	}
	waitCond(t, updates, "等待纯存储转发轮次完成", func() bool {
		cv := a.Views[childSum.ID]
		return childRunCnt.Load() == 2 && cv != nil && cv.Cancel == nil
	})
	execQueueTriggerSQL(t, st.Path(), `DROP TRIGGER fail_transfer_store_delete;`)
	if err := runTransfer(parentSum.ID, childSum.ID, q2.ID); err != nil {
		t.Fatalf("纯存储来源项补清重试失败：%v", err)
	}
	if childRunCnt.Load() != 2 {
		t.Fatalf("纯存储补清重试不得重复向子会话发送：runs=%d", childRunCnt.Load())
	}
	if rem, err := st.ListQueue(ctx, parentSum.ID); err != nil || len(rem) != 0 {
		t.Fatalf("纯存储补清后父队列应为空：rem=%+v err=%v", rem, err)
	}

	// 补清前同一 ID 被不同附件的新消息复用，重试不能删掉新消息或再次发轮。
	if _, err := st.Enqueue(ctx, parentSum.ID, q2); err != nil {
		t.Fatal(err)
	}
	execQueueTriggerSQL(t, st.Path(), `CREATE TRIGGER fail_reused_id BEFORE DELETE ON queue
        BEGIN SELECT RAISE(ABORT, 'fail_reused_id'); END;`)
	if err := runTransfer(parentSum.ID, childSum.ID, q2.ID); !errors.Is(err, ErrTransferSourceCleanupFailed) {
		t.Fatalf("未进入待补清状态：%v", err)
	}
	waitCond(t, updates, "第三轮已结束", func() bool {
		return childRunCnt.Load() == 3 && a.Views[childSum.ID].Cancel == nil
	})
	execQueueTriggerSQL(t, st.Path(), "DROP TRIGGER fail_reused_id;")
	if err := st.RemoveQueueItem(ctx, parentSum.ID, q2.ID); err != nil {
		t.Fatal(err)
	}
	newer := q2
	newer.FileRefs = []llm.FileAttachment{{Path: refPath}}
	if _, err := st.Enqueue(ctx, parentSum.ID, newer); err != nil {
		t.Fatal(err)
	}
	parentView.Queue = []session.QueueItem{newer}
	a.Views[parentSum.ID] = parentView
	if err := runTransfer(parentSum.ID, childSum.ID, q2.ID); err != nil {
		t.Fatal(err)
	}
	rem, err := st.ListQueue(ctx, parentSum.ID)
	if err != nil || len(rem) != 1 || !rem[0].SameQueuedMessage(newer) || len(parentView.Queue) != 1 || childRunCnt.Load() != 3 {
		t.Fatalf("重试误伤同 ID 新消息，数据库 %d 条，内存 %d 条，发轮 %d 次，err=%v", len(rem), len(parentView.Queue), childRunCnt.Load(), err)
	}
}

func TestConcurrentTransferConsumesQueueItemOnce(t *testing.T) {
	ctx := context.Background()
	runner := newMockEngineRunner()
	var childRunCnt atomic.Int32
	runner.onRun = func(context.Context, string, pluginapi.EngineTurnRequest, func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		childRunCnt.Add(1)
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	a.AgentRuntime.Workflow.FileChanges = a.RT.Data.FileChanges
	create := func(parent, owner string) session.Summary {
		item, err := st.CreateWithOptions(ctx, session.CreateOptions{Model: engModel.Id, HarnessID: engModel.EngineMeta().HarnessID(), ParentID: parent, Owner: owner})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	parentSum := create("", "")
	childSum := create(parentSum.ID, "plume.side-chat")
	q1, err := st.Enqueue(ctx, parentSum.ID, session.QueueItem{ID: "review-transfer", Text: "单次转交"})
	if err != nil {
		t.Fatal(err)
	}
	a.Sessions = []session.Summary{parentSum, childSum}
	a.Views[parentSum.ID] = &state.SessionView{Id: parentSum.ID, Queue: []session.QueueItem{q1}}
	// 两个请求同时排入 UI，待首次转交完成删库后再执行迟到的第二个请求。
	replies := make(chan error, 2)
	startRequest := func() func() {
		go func() { replies <- tc.TransferCollabQueueItem(ctx, parentSum.ID, childSum.ID, q1.ID) }()
		select {
		case fn := <-updates:
			return fn
		case <-time.After(3 * time.Second):
			t.Fatal("等待 UI 回调超时")
			return nil
		}
	}
	first := startRequest()
	second := startRequest()
	first()
	select {
	case err := <-replies:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("首次转交未完成")
	}
	waitCond(t, updates, "首次发轮结束", func() bool {
		return childRunCnt.Load() == 1 && a.Views[childSum.ID].Cancel == nil
	})
	second()
	select {
	case err := <-replies:
		if err == nil {
			t.Fatal("过期的重复请求不能被再次受理")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("第二次转交未完成")
	}
	waitCond(t, updates, "再次发轮结束", func() bool { return a.Views[childSum.ID].Cancel == nil })
	if childRunCnt.Load() != 1 {
		t.Fatalf("同一条父队列消息到达子会话引擎 %d 次", childRunCnt.Load())
	}
}
