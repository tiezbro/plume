// engine_collab_steer_test.go 验证外部引擎运行期子智能体回报的实时 SteerEngineTurn 投递、
// 拒收放回 ready 队列并在回合结束竞态下兜底唤醒，以及取消态归一化后不被误判为错误。
package turnctl

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	turnengine "plume/internal/plugin/engine"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestTrySteerActiveEngineCollabAccepted(t *testing.T) {
	runner := newMockEngineRunner()
	started := make(chan struct{})
	release := make(chan struct{})
	steerCh := make(chan pluginapi.EngineTurnSteerRequest, 1)

	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, onEvent func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		onEvent(pluginapi.EngineTurnEvent{Kind: "text", Text: "已派发子智能体，等待结果。"})
		close(started)
		<-release
		onEvent(pluginapi.EngineTurnEvent{Kind: "text", Text: "已收到子智能体回报并汇总完成。"})
		return pluginapi.EngineTurnResult{StopReason: "done"}, nil
	}
	runner.onSteer = func(_ context.Context, _ string, req pluginapi.EngineTurnSteerRequest) (bool, string, error) {
		steerCh <- req
		return true, "accepted", nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	readyCh := make(chan struct{}, 2)
	a.RT.Collab.Close()
	a.RT.Collab.Coordinator = delivery.NewCoordinator(delivery.CoordinatorOptions{
		Hub: delivery.CollabHubOptions{
			Window: 10 * time.Millisecond,
			OnWake: func(string, delivery.ReadyKind) {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			},
		},
	})
	hub := a.RT.Collab.Hub()
	defer a.RT.Collab.Close()

	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "派一个 @explore 子智能体", nil, false, engModel)
	<-started
	waitCond(t, updates, "首段正文抵达", func() bool {
		return len(view.Messages) >= 2 && strings.Contains(view.Messages[1].Text, "已派发子智能体")
	})

	details, _ := json.Marshal(map[string]any{"taskId": "sa-demo", "agent": "explore", "status": "done"})
	hub.EnqueueReport(delivery.ReportItem{
		ID: "sa-demo", SessionID: sum.ID, ChildID: "child-1",
		Title: "@explore · 检查工作区", Summary: "<subagent_result id=\"sa-demo\">workspace empty</subagent_result>",
		Kind: "plume.subagents", Agent: "explore", Status: "done", Details: details,
	})
	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待超时: CollabHub 聚批进入 ready")
	}

	if !tc.TrySteerActiveEngineCollab(view, hub) {
		t.Fatal("expected TrySteerActiveEngineCollab to dispatch steer for active external engine")
	}
	select {
	case req := <-steerCh:
		if req.SessionID != sum.ID || !strings.Contains(req.Text, "workspace empty") {
			t.Fatalf("unexpected steer request: %+v", req)
		}
		if req.ReadOnly == nil || *req.ReadOnly {
			t.Fatalf("expected non-readonly steer matching turn, got %+v", req.ReadOnly)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SteerEngineTurn")
	}

	// 受理后应在转录流插入带 Delivery 元数据的回报行，且开启新一步流式气泡。
	waitCond(t, updates, "投递行落入 UI 消息流", func() bool {
		for _, m := range view.Messages {
			if m.Delivery != nil && m.Delivery.Kind == "plume.subagents" {
				return true
			}
		}
		return false
	})

	close(release)
	waitCond(t, updates, "主回合结束", func() bool { return view.Cancel == nil })
	drainUpdates(updates)

	recs, err := st.Records(context.Background(), sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundSynthetic := false
	for _, rec := range recs {
		if rec.Message.Synthetic && rec.Message.MidTurn && rec.Delivery != nil && strings.Contains(rec.Message.Text(), "workspace empty") {
			foundSynthetic = true
		}
	}
	if !foundSynthetic {
		t.Fatalf("expected persisted mid-turn synthetic delivery record, got %d records", len(recs))
	}
}

func TestTrySteerActiveEngineCollabRejectedRestoresReadyAndWakesOnTurnEndRace(t *testing.T) {
	runner := newMockEngineRunner()
	started := make(chan struct{})
	releaseRun := make(chan struct{})
	steerStarted := make(chan struct{})
	releaseSteer := make(chan struct{})

	runner.onRun = func(_ context.Context, _ string, _ pluginapi.EngineTurnRequest, _ func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
		close(started)
		<-releaseRun
		return pluginapi.EngineTurnResult{StopReason: "done", Text: "第一轮自然结束"}, nil
	}
	runner.onSteer = func(_ context.Context, _ string, _ pluginapi.EngineTurnSteerRequest) (bool, string, error) {
		close(steerStarted)
		<-releaseSteer
		return false, "activeTurnNotSteerable", nil
	}

	tc, _, a, st, updates, engModel := newEngineTestHarness(t, runner)
	readyCh := make(chan struct{}, 2)
	a.RT.Collab.Close()
	a.RT.Collab.Coordinator = delivery.NewCoordinator(delivery.CoordinatorOptions{
		Hub: delivery.CollabHubOptions{
			Window: 10 * time.Millisecond,
			OnWake: func(string, delivery.ReadyKind) {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			},
		},
	})
	hub := a.RT.Collab.Hub()
	defer a.RT.Collab.Close()

	var wokeCount atomic.Int32
	tc.WakeCollabSession = func(sid string) {
		if sid != "" && hub.ReadyCount(sid) > 0 {
			wokeCount.Add(1)
		}
	}

	sum, err := st.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{Id: sum.ID}
	a.Views[sum.ID] = view

	tc.StartTurn(view, "执行任务", nil, false, engModel)
	<-started

	hub.EnqueueReport(delivery.ReportItem{
		ID: "sa-race", SessionID: sum.ID, ChildID: "child-2",
		Title: "@explore · 竞态测试", Summary: "<subagent_result id=\"sa-race\">ok</subagent_result>",
		Kind: "plume.subagents", Agent: "explore", Status: "done",
	})
	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待超时: CollabHub 进入 ready")
	}

	if !tc.TrySteerActiveEngineCollab(view, hub) {
		t.Fatal("expected TrySteerActiveEngineCollab to start async steer")
	}
	<-steerStarted

	// 在 SteerEngineTurn 尚未返回拒收前让主回合先结束（此时 ReadyCount 为 0，FinishReply 无法唤醒）。
	close(releaseRun)
	waitCond(t, updates, "主回合先结束", func() bool { return view.Cancel == nil })
	if wokeCount.Load() != 0 {
		t.Fatalf("expected 0 wakes before steer rejection restores ready, got %d", wokeCount.Load())
	}

	// 放行 steer 拒收：应 RestoreReady 并检测到 view.Cancel==nil 后立即补发唤醒。
	close(releaseSteer)
	waitCond(t, updates, "拒收后恢复 ready 并立即触发补唤醒", func() bool {
		return hub.ReadyCount(sum.ID) == 1 && wokeCount.Load() == 1
	})
}

func TestResolveEngineStopOutcomeCancelledWrappedErrIsAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	wrappedCancel := errors.Join(errors.New("cancelled: engine turn cancelled"), context.Canceled)
	llmStop, stopReason, stopErr, finalErr := turnengine.ResolveStopOutcome(ctx, pluginapi.EngineTurnResult{}, wrappedCancel)
	if llmStop != llm.StopAborted || stopReason != session.StopReasonAborted || stopErr != "" || finalErr != nil {
		t.Fatalf("expected StopAborted on wrapped cancel, got llmStop=%q reason=%q err=%q finalErr=%v", llmStop, stopReason, stopErr, finalErr)
	}

	// 确认非取消场景的插件错误仍准确归类为 StopReasonError。
	llmStop, stopReason, stopErr, finalErr = turnengine.ResolveStopOutcome(context.Background(), pluginapi.EngineTurnResult{}, errors.New("deadline_exceeded: engine turn idle timeout exceeded"))
	if llmStop != llm.StopError || stopReason != session.StopReasonError || stopErr == "" || finalErr == nil {
		t.Fatalf("expected StopError on active ctx idle timeout, got llmStop=%q reason=%q err=%q finalErr=%v", llmStop, stopReason, stopErr, finalErr)
	}
}
