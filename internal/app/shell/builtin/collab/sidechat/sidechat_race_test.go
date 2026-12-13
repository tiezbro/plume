// sidechat_race_test.go 回归验证带真实异步 UI 调度器时后台 Status / ClearChildQueue / OnTruncated 零数据竞态。
package sidechat

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
)

type sideRaceHostCtx struct {
	app *state.App
}

func (h *sideRaceHostCtx) Context() context.Context                            { return h.app.RT.LifeCtx }
func (h *sideRaceHostCtx) PluginID() string                                    { return sidechatdomain.PluginID }
func (h *sideRaceHostCtx) Prefs() stateplugins.PluginPrefStore                 { return nil }
func (h *sideRaceHostCtx) DataDir() string                                     { return h.app.DataDir }
func (h *sideRaceHostCtx) IsPluginEnabled(string) bool                         { return true }
func (h *sideRaceHostCtx) OpenSession(string, stateplugins.OpenSessionOptions) {}
func (h *sideRaceHostCtx) EmitEvent(stateplugins.SessionEvent)                 {}
func (h *sideRaceHostCtx) NotifyToast(string, bool)                            {}
func (h *sideRaceHostCtx) RequestRepaint()                                     {}
func (h *sideRaceHostCtx) RegisterAgentTool(agent.Tool)                        {}
func (h *sideRaceHostCtx) RegisterAgentHook(agent.Hook)                        {}

func TestSideChatBackgroundControllerAndTruncateRaceFree(t *testing.T) {
	dir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	uiCh := make(chan func(), 128)
	pumpDone := make(chan struct{})
	go func() {
		defer close(pumpDone)
		for fn := range uiCh {
			fn()
		}
	}()

	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: dir,
		Store:   store,
		Dispatch: func(fn func()) {
			defer func() { _ = recover() }()
			uiCh <- fn
		},
	})
	t.Cleanup(func() {
		rt.Close(time.Second, nil, nil)
		close(uiCh)
		<-pumpDone
	})

	parent, err := store.CreateInProject(context.Background(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.CreateWithOptions(context.Background(), session.CreateOptions{
		ParentID: parent.ID,
		Owner:    sidechatdomain.OwnerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendRecord(context.Background(), child.ID, session.Record{
		Message: llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "tool_use", ID: "call-1", Name: "dispatch_work"},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	savedChildItem, err := store.Enqueue(context.Background(), parent.ID, session.QueueItem{
		ID:     "q-child-1",
		Origin: "child",
		Text:   "子任务 1",
	})
	if err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		RT:       rt,
		DataDir:  dir,
		Prefs:    state.DefaultPreferences(),
		Sessions: []session.Summary{parent, child},
		Views: map[string]*state.SessionView{
			parent.ID: {
				Id: parent.ID,
				Queue: []session.QueueItem{
					savedChildItem,
					{ID: "q-user-1", Origin: "user", Text: "用户消息"},
				},
			},
		},
	}
	a.AgentRuntime.Workflow.EnsureInit()
	a.AgentRuntime.Workflow.PlanModeBySess[parent.ID] = true
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "a1", SessionID: parent.ID}},
	}

	p := New(a, &Host{})
	if err := p.Activate(&sideRaceHostCtx{app: a}); err != nil {
		t.Fatal(err)
	}
	rt.CallUI(context.Background(), func() {
		p.dispatchCards["dispatch-"+child.ID+"-call-1"] = &dispatchCardUIState{DispatchedTask: "q-child-1"}
	})

	ctrl := &appParentController{plugin: p}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			st := ctrl.Status(parent.ID)
			if !st.PlanMode {
				t.Errorf("期望主会话 PlanMode=true，got=%+v", st)
			}
			_ = p.AllowToolForSession(child.ID, sidechatdomain.ToolControlMain)
		}
	}()
	go func() {
		defer wg.Done()
		cleared, cErr := ctrl.ClearChildQueue(context.Background(), parent.ID)
		if cErr != nil || cleared != 1 {
			t.Errorf("ClearChildQueue 应准确返回清理数量 1，got cleared=%d err=%v", cleared, cErr)
		}
		_, _ = store.TruncateFrom(context.Background(), child.ID, 0)
	}()
	for i := 0; i < 15; i++ {
		rt.Dispatch(func() {
			a.Sessions = append([]session.Summary{parent, child}, session.Summary{ID: "tmp"})
		})
	}
	wg.Wait()
	var remainingCards int
	rt.CallUI(context.Background(), func() {
		remainingCards = len(p.dispatchCards)
	})
	if remainingCards != 0 {
		t.Fatalf("OnTruncated 后 dispatchCards 应被主线程清空，got=%d", remainingCards)
	}
}

func TestSideChatClearChildQueueRespectsCancelAndPreservesNewItems(t *testing.T) {
	dir := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	uiCh := make(chan func(), 16)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Store:    store,
		Dispatch: func(fn func()) { uiCh <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	parent, err := store.CreateInProject(context.Background(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Enqueue(context.Background(), parent.ID, session.QueueItem{
		ID:     "q-db-1",
		Origin: "child",
		Text:   "已落盘子任务",
	})
	if err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		RT:      rt,
		DataDir: dir,
		Prefs:   state.DefaultPreferences(),
		Views: map[string]*state.SessionView{
			parent.ID: {
				Id: parent.ID,
				Queue: []session.QueueItem{
					saved,
					{ID: "q-new-2", Origin: "child", Text: "并发新入队子任务"},
					{ID: "q-user-1", Origin: "user", Text: "用户消息"},
				},
			},
		},
	}
	p := New(a, &Host{})
	ctrl := &appParentController{plugin: p}

	// 1. 暂停 UI 消费、取消 ctx，确认 ClearChildQueue 传播取消错误且后续排空不会改动 v.Queue。
	cancelCtx, cancel := context.WithCancel(context.Background())
	type clearRes struct {
		n   int
		err error
	}
	resCh := make(chan clearRes, 1)
	go func() {
		n, cErr := ctrl.ClearChildQueue(cancelCtx, parent.ID)
		resCh <- clearRes{n: n, err: cErr}
	}()
	var queued func()
	select {
	case queued = <-uiCh:
	case <-time.After(2 * time.Second):
		t.Fatal("ClearChildQueue 未投递 UI 回调")
	}
	cancel()
	select {
	case r := <-resCh:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("取消 ClearChildQueue 应返回 context.Canceled，got=%v", r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消 ClearChildQueue 后未及时返回")
	}
	queued()
	if len(a.Views[parent.ID].Queue) != 3 {
		t.Fatalf("已取消的 ClearChildQueue 回调事后不得修改 v.Queue，got=%d", len(a.Views[parent.ID].Queue))
	}

	// 2. 正常清理时，仅按 DB 实际删除的 ID 清理 UI 队列，不误删期间并发新入队的子任务 q-new-2。
	saved2, err := store.Enqueue(context.Background(), parent.ID, session.QueueItem{
		ID:     "q-db-2",
		Origin: "child",
		Text:   "待删除子任务 2",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.Views[parent.ID].Queue = []session.QueueItem{
		saved2,
		{ID: "q-new-2", Origin: "child", Text: "并发新入队子任务"},
		{ID: "q-user-1", Origin: "user", Text: "用户消息"},
	}
	resCh2 := make(chan clearRes, 1)
	go func() {
		n, cErr := ctrl.ClearChildQueue(context.Background(), parent.ID)
		resCh2 <- clearRes{n: n, err: cErr}
	}()
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("ClearChildQueue 未投递 UI 清理回调")
	}
	r2 := <-resCh2
	if r2.err != nil || r2.n != 1 {
		t.Fatalf("ClearChildQueue 应准确删除 1 项，got n=%d err=%v", r2.n, r2.err)
	}
	gotQueue := a.Views[parent.ID].Queue
	if len(gotQueue) != 2 || gotQueue[0].ID != "q-new-2" || gotQueue[1].ID != "q-user-1" {
		t.Fatalf("ClearChildQueue 仅应移除已删库项并保留并发新入队项 q-new-2，got=%+v", gotQueue)
	}
}
