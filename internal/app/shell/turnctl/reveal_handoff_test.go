package turnctl

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

func setupRevealHandoffEnv(t *testing.T, model agent.Model) (*Controller, *state.App, *state.SessionView, string, chan func()) {
	t.Helper()
	dir := t.TempDir()
	st, err := session.Open(context.Background(), filepath.Join(dir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	updates := make(chan func(), 256)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Store:    st,
		Dispatch: func(fn func()) { updates <- fn },
	})
	if rt.Agent == nil {
		rt.Agent = agent.NewKernel(st, agent.NewRegistry())
	}
	t.Cleanup(func() { rt.Close(2*time.Second, nil, nil) })
	prefs := state.DefaultPreferences()
	prefs.ReduceMotion = "off"
	a := &state.App{
		RT:       rt,
		DataDir:  dir,
		Prefs:    prefs,
		NewModel: func(magpie.Gateway, string) agent.Model { return model },
		Models: []state.ComposerModel{{
			Id:         "magpie/fast",
			Name:       "Fast Model",
			ProviderID: "magpie",
			ModelID:    "fast",
		}},
		ModelIdx: 0,
		Views:    map[string]*state.SessionView{},
		History:  []string{""},
	}
	sc := sessionctl.New(a)
	tc := New(a, sc)
	tc.TurnHost = &turnhost.Host{
		TurnOps: turnhost.TurnOps{
			CreateTurnModel: func(state.ComposerModel) agent.Model { return model },
		},
	}
	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{
		Id:            sum.ID,
		GroupExpanded: map[string]bool{},
	}
	a.AttachSessionView(sum.ID, view)
	a.CurrentID = sum.ID
	return tc, a, view, sum.ID, updates
}

type blockingStubModel struct {
	started chan struct{}
	release chan struct{}
}

func (m *blockingStubModel) Stream(ctx context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	if m.started != nil {
		select {
		case m.started <- struct{}{}:
		default:
		}
	}
	if m.release != nil {
		select {
		case <-m.release:
		case <-ctx.Done():
			return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopAborted}, nil
		}
	}
	if onText != nil {
		onText("ok")
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "ok"}},
		StopReason: llm.StopDone,
	}, nil
}

func newMountedPacingReply(text string) *state.ChatMessage {
	m := &state.ChatMessage{
		Id:             2,
		Mine:           false,
		Text:           text,
		Streamed:       true,
		RevealedPrefix: 12,
		Pace:           &anim.StreamPace{},
	}
	m.AcquireLiveRevealMount()
	return m
}

func TestFinishReplyDefersQueuePumpUntilMountedReplyReveals(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	tc, _, view, _, updates := setupRevealHandoffEnv(t, &blockingStubModel{started: started, release: release})

	longText := strings.Repeat("澳门气象实况与预报对比说明，", 30)
	reply := newMountedPacingReply(longText)
	view.Messages = []*state.ChatMessage{
		{Id: 1, Mine: true, Text: "12 月 13 号呢", Done: true},
		reply,
	}
	tc.EnqueueToView(view, "好的", nil)

	// 后端回复完成时，前台仍在逐字播尾：排队项不得抢跑出队，须先切入快收尾等待播完。
	tc.FinishReply(view, reply, agent.TurnResult{
		Reply: llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: longText}}, StopReason: llm.StopDone},
	}, nil)

	if !view.RevealPump.Pending {
		t.Fatal("前台仍在播尾时 FinishReply 应挂起 RevealPump 等待播完")
	}
	if !reply.RevealGate.FastTail {
		t.Fatal("挂起出队时应自动为上一条回复开启 FastTail 快收尾")
	}
	if len(view.Queue) != 1 || view.Queue[0].Text != "好的" {
		t.Fatalf("上一条未播完前排队项不应提前出队：queue=%+v", view.Queue)
	}
	if view.Cancel != nil {
		t.Fatal("上一条未播完前不应提前启动下一轮请求")
	}

	// 模拟前端快收尾播完：立即自动出队并启动下一轮。
	reply.Pace = nil
	reply.RevealedPrefix = len(reply.Text)
	reply.SetLiveRevealSettled(true, nil)

	if view.RevealPump.Pending {
		t.Fatal("回复播完后 RevealPump.Pending 应归零")
	}
	if len(view.Queue) != 0 {
		t.Fatalf("回复播完后排队项应立即出队：queue=%+v", view.Queue)
	}
	if view.Cancel == nil {
		t.Fatal("回复播完后应启动下一轮请求")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("等待下一轮模型启动超时")
	}
	tc.StopSession(view.Id)
	waitCond(t, updates, "等待下一轮停止收敛", func() bool { return view.Cancel == nil })
}

func TestFinishReplyDeferredPumpRespectsDeleteStopUnmountAndBackground(t *testing.T) {
	t.Run("等待播尾期间删除排队项后不再发出", func(t *testing.T) {
		started := make(chan struct{}, 1)
		tc, _, view, _, _ := setupRevealHandoffEnv(t, &blockingStubModel{started: started})
		reply := newMountedPacingReply(strings.Repeat("正文内容，", 40))
		view.Messages = []*state.ChatMessage{{Id: 1, Mine: true, Text: "问", Done: true}, reply}
		tc.EnqueueToView(view, "可撤销排队项", nil)

		tc.FinishReply(view, reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
		if !view.RevealPump.Pending || len(view.Queue) != 1 {
			t.Fatalf("应处于等待播尾状态：pending=%v queue=%+v", view.RevealPump.Pending, view.Queue)
		}
		if _, ok := tc.TakeQueueItem(view, view.Queue[0].ID); !ok {
			t.Fatal("等待播尾期间应允许用户删除排队项")
		}
		reply.Pace = nil
		reply.RevealedPrefix = len(reply.Text)
		reply.SetLiveRevealSettled(true, nil)

		if view.Cancel != nil {
			t.Fatal("排队项已被删除，播完后绝不可启动新回合")
		}
		if len(view.Messages) != 2 {
			t.Fatalf("播完后不应插入已删除的排队消息，got=%d", len(view.Messages))
		}
	})

	t.Run("等待播尾期间点击停止取消自动续发", func(t *testing.T) {
		tc, _, view, _, _ := setupRevealHandoffEnv(t, &blockingStubModel{})
		reply := newMountedPacingReply(strings.Repeat("正文内容，", 40))
		view.Messages = []*state.ChatMessage{{Id: 1, Mine: true, Text: "问", Done: true}, reply}
		tc.EnqueueToView(view, "待暂停排队项", nil)

		tc.FinishReply(view, reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
		tc.StopSession(view.Id)
		if view.RevealPump.Pending {
			t.Fatal("StopSession 应立即取消 RevealPump 等待")
		}
		reply.Pace = nil
		reply.RevealedPrefix = len(reply.Text)
		reply.SetLiveRevealSettled(true, nil)

		if view.Cancel != nil || len(view.Queue) != 1 {
			t.Fatalf("停止后播完不应自动出队：cancel=%v queue=%+v", view.Cancel != nil, view.Queue)
		}
	})

	t.Run("等待播尾期间切换会话卸载后立即释放不卡死", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		defer close(release)
		tc, _, view, _, updates := setupRevealHandoffEnv(t, &blockingStubModel{started: started, release: release})
		reply := newMountedPacingReply(strings.Repeat("正文内容，", 40))
		view.Messages = []*state.ChatMessage{{Id: 1, Mine: true, Text: "问", Done: true}, reply}
		tc.EnqueueToView(view, "切走后继续", nil)

		tc.FinishReply(view, reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
		reply.ReleaseLiveRevealMount(nil)

		if view.RevealPump.Pending || len(view.Queue) != 0 || view.Cancel == nil {
			t.Fatalf("前台卸载后应立即释放排队出队：pending=%v queue=%d running=%v", view.RevealPump.Pending, len(view.Queue), view.Cancel != nil)
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("切走卸载后下一轮未启动")
		}
		tc.StopSession(view.Id)
		waitCond(t, updates, "等待卸载后停止收敛", func() bool { return view.Cancel == nil })
	})

	t.Run("后台未挂载与减少动效零延迟直接出队", func(t *testing.T) {
		for _, reduced := range []bool{false, true} {
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			tc, a, view, _, updates := setupRevealHandoffEnv(t, &blockingStubModel{started: started, release: release})
			if reduced {
				a.Prefs.ReduceMotion = "on"
			} else {
				a.Prefs.ReduceMotion = "off"
			}
			reply := &state.ChatMessage{
				Id:             2,
				Mine:           false,
				Text:           strings.Repeat("后台或无动效正文，", 30),
				RevealedPrefix: 0,
				Pace:           &anim.StreamPace{},
			}
			if reduced {
				reply.AcquireLiveRevealMount()
			}
			view.Messages = []*state.ChatMessage{{Id: 1, Mine: true, Text: "问", Done: true}, reply}
			tc.EnqueueToView(view, "立刻发", nil)

			tc.FinishReply(view, reply, agent.TurnResult{Reply: llm.Message{StopReason: llm.StopDone}}, nil)
			if view.RevealPump.Pending || len(view.Queue) != 0 || view.Cancel == nil {
				close(release)
				t.Fatalf("reduced=%v 应零等待直接出队：pending=%v queue=%d running=%v", reduced, view.RevealPump.Pending, len(view.Queue), view.Cancel != nil)
			}
			close(release)
			tc.StopSession(view.Id)
			waitCond(t, updates, "等待后台停止收敛", func() bool { return view.Cancel == nil })
		}
	})
}

func TestSteerRevealConsumerWaitsForMountedReplyAndRespectsDeleteAndCancel(t *testing.T) {
	t.Run("前台播尾期间插话消费等待播完后再出队", func(t *testing.T) {
		tc, a, view, sid, updates := setupRevealHandoffEnv(t, &blockingStubModel{})
		curReply := newMountedPacingReply(strings.Repeat("第一步回复内容，", 30))
		view.Messages = []*state.ChatMessage{{Id: 1, Mine: true, Text: "问", Done: true}, curReply}
		item := session.QueueItem{ID: "st-1", Text: "好的", Steered: true}
		a.RT.Agent.DeliveryBus().PushSteered(sid, item)

		snap := &turnLaunchSnapshot{
			rt:              a.RT,
			view:            view,
			UpdateAndNotify: func(fn func()) { a.RT.Dispatch(fn) },
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		consumer := tc.buildSteerRevealConsumer(ctx, snap, sid, &curReply)

		type resT struct {
			item session.QueueItem
			ok   bool
		}
		out := make(chan resT, 1)
		go func() {
			got, confirm, ok := consumer()
			if confirm != nil {
				confirm()
			}
			out <- resT{got, ok}
		}()

		waitCond(t, updates, "等待插话消费门控进入快收尾", func() bool {
			return curReply.Done && curReply.RevealGate.FastTail
		})
		select {
		case got := <-out:
			t.Fatalf("上一条回复尚未播完前插话不应提前消费：got=%+v", got)
		default:
		}

		curReply.Pace = nil
		curReply.RevealedPrefix = len(curReply.Text)
		curReply.SetLiveRevealSettled(true, nil)

		select {
		case got := <-out:
			if !got.ok || got.item.ID != "st-1" || got.item.Text != "好的" {
				t.Fatalf("回复播完后应消费原插话项：got=%+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("回复播完后插话消费未唤醒")
		}
	})

	t.Run("等待播尾期间用户删除插话后不再消费", func(t *testing.T) {
		tc, a, view, sid, updates := setupRevealHandoffEnv(t, &blockingStubModel{})
		curReply := newMountedPacingReply(strings.Repeat("第一步回复内容，", 30))
		item := session.QueueItem{ID: "st-del", Text: "撤销我", Steered: true}
		a.RT.Agent.DeliveryBus().PushSteered(sid, item)

		snap := &turnLaunchSnapshot{
			rt:              a.RT,
			view:            view,
			UpdateAndNotify: func(fn func()) { a.RT.Dispatch(fn) },
		}
		consumer := tc.buildSteerRevealConsumer(context.Background(), snap, sid, &curReply)
		out := make(chan bool, 1)
		go func() {
			_, _, ok := consumer()
			out <- ok
		}()

		waitCond(t, updates, "等待插话进入播尾等待", func() bool {
			return curReply.Done && curReply.RevealGate.FastTail
		})
		a.RT.Agent.DeliveryBus().RemoveSteered(sid, item.ID)
		curReply.Pace = nil
		curReply.RevealedPrefix = len(curReply.Text)
		curReply.SetLiveRevealSettled(true, nil)

		select {
		case ok := <-out:
			if ok {
				t.Fatal("等待期间被用户删除的插话绝不可被消费发出")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("删除插话后等待未返回")
		}
	})

	t.Run("等待播尾期间取消上下文立即退出", func(t *testing.T) {
		tc, a, view, sid, updates := setupRevealHandoffEnv(t, &blockingStubModel{})
		curReply := newMountedPacingReply(strings.Repeat("第一步回复内容，", 30))
		a.RT.Agent.DeliveryBus().PushSteered(sid, session.QueueItem{ID: "st-cancel", Text: "取消", Steered: true})

		snap := &turnLaunchSnapshot{
			rt:              a.RT,
			view:            view,
			UpdateAndNotify: func(fn func()) { a.RT.Dispatch(fn) },
		}
		ctx, cancel := context.WithCancel(context.Background())
		consumer := tc.buildSteerRevealConsumer(ctx, snap, sid, &curReply)
		out := make(chan bool, 1)
		go func() {
			_, _, ok := consumer()
			out <- ok
		}()

		waitCond(t, updates, "等待插话进入播尾等待", func() bool {
			return curReply.Done && curReply.RevealGate.FastTail
		})
		cancel()
		select {
		case ok := <-out:
			if ok {
				t.Fatal("上下文取消后插话消费应返回 false")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("上下文取消后插话消费未立即退出")
		}
	})
}
