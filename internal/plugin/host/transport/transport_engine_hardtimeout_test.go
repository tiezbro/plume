// transport_engine_hardtimeout_test.go 验证人工审批/提问/带外工具挂起期间同步暂停引擎回合 hardTimer 并在结束后按剩余预算恢复。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestStartEngineTurnHardTimeoutPausedDuringActiveCapAndResumed(t *testing.T) {
	h := newMockPipeHarness(t, Callbacks{PluginID: "com.example.hard", Generation: "inst:1"})
	h.tr.engineTurnIdleTimeout = 40 * time.Millisecond
	h.tr.engineTurnHardTimeout = 90 * time.Millisecond

	started := make(chan string, 4)
	releaseOK := make(chan struct{})
	go func() {
		for {
			env, err := pluginapi.ReadFrame(h.inR)
			if err != nil {
				return
			}
			if env.Kind != pluginapi.KindRequest || env.Op != pluginapi.OpEngineTurnStart {
				continue
			}
			req, derr := pluginapi.DecodeEngineTurnRequest(env.Body)
			if derr != nil {
				continue
			}
			started <- req.TurnID
			if req.TurnID == "turn-hard-pause-ok" {
				go func(reqID string) {
					<-releaseOK
					resBody, _ := json.Marshal(pluginapi.EngineTurnResult{StopReason: "done", Text: "resumed-ok"})
					_ = h.writePluginFrame(pluginapi.Envelope{
						V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: reqID,
						OK: pluginapi.BoolPtr(true), Body: resBody,
					})
				}(env.ID)
			}
		}
	}()

	// 1. 活跃能力挂起超过 2.5 倍 hardTimeout 期间不得被 max_duration 误杀，释放后迅速完成应成功。
	okErrCh := make(chan error, 1)
	go func() {
		_, err := h.tr.StartEngineTurn(context.Background(), pluginapi.EngineTurnRequest{
			TurnID: "turn-hard-pause-ok", SessionID: "sess-1", EngineID: "demo", Text: "review plan",
		}, nil)
		okErrCh <- err
	}()

	select {
	case tid := <-started:
		if tid != "turn-hard-pause-ok" {
			t.Fatalf("unexpected turnId %q", tid)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for turn-hard-pause-ok")
	}

	releaseCap := h.tr.HoldEngineTurnActivity("turn-hard-pause-ok")
	holdTimer := time.NewTimer(230 * time.Millisecond)
	select {
	case err := <-okErrCh:
		holdTimer.Stop()
		releaseCap()
		t.Fatalf("hardTimer must pause while active cap is held, got early exit: %v", err)
	case <-holdTimer.C:
	}
	releaseCap()
	close(releaseOK)

	select {
	case err := <-okErrCh:
		if err != nil {
			t.Fatalf("turn should complete cleanly after active cap released, got: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for turn-hard-pause-ok completion")
	}

	// 2. 释放活跃能力后若持续发送心跳事件（规避 idle timeout）但永不结束，恢复后的 hardTimer 必须按剩余预算终止回合。
	hangErrCh := make(chan error, 1)
	go func() {
		_, err := h.tr.StartEngineTurn(context.Background(), pluginapi.EngineTurnRequest{
			TurnID: "turn-hard-resume-expire", SessionID: "sess-2", EngineID: "demo", Text: "hang after approve",
		}, nil)
		hangErrCh <- err
	}()

	select {
	case tid := <-started:
		if tid != "turn-hard-resume-expire" {
			t.Fatalf("unexpected turnId %q", tid)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for turn-hard-resume-expire")
	}

	releaseCap2 := h.tr.HoldEngineTurnActivity("turn-hard-resume-expire")
	pauseTimer := time.NewTimer(160 * time.Millisecond)
	select {
	case err := <-hangErrCh:
		pauseTimer.Stop()
		releaseCap2()
		t.Fatalf("turn terminated prematurely during cap hold: %v", err)
	case <-pauseTimer.C:
	}
	releaseCap2()

	// 发送高频事件持续续期 idleTimer，确认触发的是 hardTimer 而非 idleTimer。
	stopPulse := make(chan struct{})
	go func() {
		tk := time.NewTicker(15 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopPulse:
				return
			case <-tk.C:
				evBody, _ := json.Marshal(pluginapi.EngineTurnEvent{
					TurnID: "turn-hard-resume-expire", SessionID: "sess-2", Kind: "text", Text: ".",
				})
				_ = h.writePluginFrame(pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpEngineTurnEvent, Body: evBody,
				})
			}
		}
	}()
	defer close(stopPulse)

	select {
	case err := <-hangErrCh:
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeDeadlineExceeded {
			t.Fatalf("expected CodeDeadlineExceeded after resumed hardTimer expires, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resumed hardTimer did not fire after active cap ended")
	}
}
