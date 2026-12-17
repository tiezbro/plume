// reveal_handoff_e2e_test.go 端到端复现高速模型长回复播尾期间插话与普通排队抢跑缺陷，验证全链路先快收尾播完再出队且无双打字。
package shell

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
)

type fastBurstStreamModel struct {
	chunk1Sent   chan struct{}
	burstRelease chan struct{}
	step2Entered chan struct{}
	chunk1       string
	chunkRest    string
	calls        atomic.Int32
}

func (m *fastBurstStreamModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *fastBurstStreamModel) StreamWithOptions(
	_ context.Context,
	_ []llm.Message,
	_ llm.StreamOptions,
	cb llm.StreamCallbacks,
) (llm.Message, error) {
	n := m.calls.Add(1)
	if n == 1 {
		if cb.OnText != nil {
			cb.OnText(m.chunk1)
		}
		close(m.chunk1Sent)
		<-m.burstRelease
		if cb.OnText != nil {
			cb.OnText(m.chunkRest)
		}
		full := m.chunk1 + m.chunkRest
		return llm.Message{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: full}},
			StopReason: llm.StopDone,
		}, nil
	}
	select {
	case m.step2Entered <- struct{}{}:
	default:
	}
	reply2 := "好的，那就先到这里。"
	if cb.OnText != nil {
		cb.OnText(reply2)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: reply2}},
		StopReason: llm.StopDone,
	}, nil
}

func runMountedReplyRevealHandoffE2E(t *testing.T, steered bool) {
	t.Helper()
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "off"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	chunk1 := "12 月 13 日（周日）澳门多云有微风，以下是气象局预报与实况对比："
	chunkRest := strings.Repeat("气象局四日预报、七日预报 XML 与实况站点读数对比说明，细节完整记录。", 16)
	fullReply := chunk1 + chunkRest
	bm := &fastBurstStreamModel{
		chunk1Sent:   make(chan struct{}),
		burstRelease: make(chan struct{}),
		step2Entered: make(chan struct{}, 1),
		chunk1:       chunk1,
		chunkRest:    chunkRest,
	}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return bm }

	h.sendByEnter("12 月 13 号呢")
	h.applyUntil("首片文本到达并挂载前台流式回复", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && len(v.Messages) >= 2 && v.Messages[1].Text == chunk1
	})
	select {
	case <-bm.chunk1Sent:
	case <-time.After(3 * time.Second):
		t.Fatal("首片流式文本未发出")
	}

	view := h.app.CurrentView()
	firstReply := view.Messages[1]
	// applyUntil 末尾已执行 Frame，此时前台转录流式回复组件必然已挂载。
	if firstReply.RevealGate.LiveMounts != 1 {
		t.Fatalf("首片渲染后前台流式回复 LiveMounts 应为 1，got=%d", firstReply.RevealGate.LiveMounts)
	}

	if steered {
		if !h.app.turns.EnqueueSteeredToView(view, "好的", nil) {
			t.Fatal("运行中入队插话项失败")
		}
	} else {
		h.app.turns.EnqueueToView(view, "好的", nil)
	}
	// 放行高速尾段突发吐完并结束第 1 步流，模拟极速模型提前 2–3 秒收尾。
	close(bm.burstRelease)

	h.applyUntil("第 1 步全文到达并切入快收尾门控", func() bool {
		return firstReply.Text == fullReply && firstReply.RevealGate.FastTail
	})
	h.tester.Advance(32 * time.Millisecond)
	h.tester.Frame()
	drainUpdates(h.updates)

	if firstReply.RevealedPrefix >= len(fullReply) {
		t.Fatalf("测试前提不成立：首轮回复在 32ms 时应仍在播尾，revealed=%d/%d", firstReply.RevealedPrefix, len(fullReply))
	}
	if len(view.Queue) != 1 || view.Queue[0].Text != "好的" {
		t.Fatalf("首轮回复尚未播完前排队条不得提前清空：queue=%+v", view.Queue)
	}
	if hasUserMessageText(view.Messages, "好的") {
		t.Fatalf("首轮回复尚未播完前「好的」气泡不得提前插入消息流：messages=%d", len(view.Messages))
	}
	select {
	case <-bm.step2Entered:
		t.Fatal("首轮回复尚未播完前下一条模型请求不应提前启动")
	default:
	}

	// 持续推进虚拟帧直到首轮回复快收尾显影完毕并驱动下一条顺利完成。
	nextAppearedAfterReveal := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.tester.Advance(32 * time.Millisecond)
		h.tester.Frame()
		drainUpdates(h.updates)
		if !nextAppearedAfterReveal && hasUserMessageText(view.Messages, "好的") {
			if firstReply.Pace != nil || firstReply.RevealedPrefix < len(fullReply) {
				t.Fatalf("「好的」插入时首轮回复必须已全部显影：pace=%v revealed=%d/%d", firstReply.Pace != nil, firstReply.RevealedPrefix, len(fullReply))
			}
			nextAppearedAfterReveal = true
		}
		if view.Cancel == nil && !view.RevealPump.Pending && len(view.Queue) == 0 && bm.calls.Load() >= 2 {
			break
		}
		select {
		case fn := <-h.updates:
			if fn != nil {
				fn()
			}
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !nextAppearedAfterReveal || view.Cancel != nil || view.RevealPump.Pending || len(view.Queue) != 0 || bm.calls.Load() < 2 {
		t.Fatalf("播完后应顺利完成续发：appeared=%v running=%v revealPending=%v queue=%d calls=%d",
			nextAppearedAfterReveal, view.Cancel != nil, view.RevealPump.Pending, len(view.Queue), bm.calls.Load())
	}
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := h.tester.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
	if ow := h.tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestSteeredMessageWaitsForMountedReplyRevealEndToEnd(t *testing.T) {
	runMountedReplyRevealHandoffE2E(t, true)
}

func TestQueuedMessageWaitsForMountedReplyRevealEndToEnd(t *testing.T) {
	runMountedReplyRevealHandoffE2E(t, false)
}

func drainUpdates(ch chan func()) {
	for {
		select {
		case fn := <-ch:
			if fn != nil {
				fn()
			}
		default:
			return
		}
	}
}

func hasUserMessageText(msgs []*state.ChatMessage, text string) bool {
	for _, m := range msgs {
		if m != nil && m.Mine && m.Text == text {
			return true
		}
	}
	return false
}
