// engine_models_concurrent_test.go 验证多引擎全量探测并发执行、单引擎故障/panic 隔离、全败汇总及 AskHumanResult.Expired 编解码。
package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestEngineModelsFullProbeConcurrentAndFaultIsolated(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.multi", Version: "1.0.0"})

	entered := make(chan string, 3)
	release := make(chan struct{})

	// alpha 与 gamma 通过栅栏相互确认真正并发进入，beta 模拟单引擎故障、delta 模拟 panic。
	mustNoErr(t, srv.Engine("alpha", EngineHandler{
		ListModels: func(ctx context.Context, req pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			entered <- req.EngineID
			select {
			case <-release:
			case <-ctx.Done():
				return pluginapi.EngineModelsResponse{}, ctx.Err()
			}
			return pluginapi.EngineModelsResponse{
				Models:   []pluginapi.EngineModel{{ModelID: "a-1", Name: "Alpha 1"}},
				Commands: []pluginapi.EngineSlashCommand{{Name: "alpha-cmd", Description: "alpha"}},
			}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("beta", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "beta cli not installed")
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("delta", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			panic("delta unexpected panic")
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("gamma", EngineHandler{
		ListModels: func(ctx context.Context, req pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			entered <- req.EngineID
			select {
			case <-release:
			case <-ctx.Done():
				return pluginapi.EngineModelsResponse{}, ctx.Err()
			}
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{ModelID: "g-1", Name: "Gamma 1"}},
			}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.multi", "1.0.0", pluginapi.HostAPIRange, 4)

	// 1. 全量探测（engineId == ""）：alpha 与 gamma 必须并发进入，且 beta 报错与 delta panic 不拖垮结果。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineModels, TimeoutMs: 5000,
		Body: json.RawMessage(`{}`),
	})
	seen := map[string]bool{}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for len(seen) < 2 {
		select {
		case id := <-entered:
			seen[id] = true
		case <-timer.C:
			t.Fatalf("全量 engine.models 未并发执行，已进入=%v", seen)
		}
	}
	close(release)

	resp := h.read()
	if resp.OK == nil || !*resp.OK {
		t.Fatalf("部分引擎可用时全量探测应成功，got err=%+v", resp.Error)
	}
	parsed, err := pluginapi.DecodeEngineModelsResponse(resp.Body)
	if err != nil {
		t.Fatalf("DecodeEngineModelsResponse 失败：%v", err)
	}
	if len(parsed.Models) != 2 || parsed.Models[0].EngineID != "alpha" || parsed.Models[1].EngineID != "gamma" {
		t.Fatalf("期望按排序输出 [alpha, gamma] 有效模型，got=%+v", parsed.Models)
	}
	if len(parsed.Commands) != 1 || parsed.Commands[0].EngineID != "alpha" || parsed.Commands[0].Name != "alpha-cmd" {
		t.Fatalf("期望保留 alpha 命令并补齐 EngineID，got=%+v", parsed.Commands)
	}

	// 2. 定向单引擎（engineId == "beta"）：保留原样直接返回该引擎错误。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{"engineId":"beta"}`),
	})
	singleResp := h.read()
	if singleResp.OK == nil || *singleResp.OK || singleResp.Error == nil || !strings.Contains(singleResp.Error.Message, "beta cli not installed") {
		t.Fatalf("定向单引擎失败应直返该引擎错误，got=%+v err=%+v", singleResp, singleResp.Error)
	}
}

func TestEngineModelsFullProbeReturnsSummaryWhenAllFail(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.allfail", Version: "1.0.0"})
	mustNoErr(t, srv.Engine("eng-a", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "a missing")
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("eng-b", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{}, errors.New("raw internal secret path must not leak")
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.allfail", "1.0.0", pluginapi.HostAPIRange, 2)
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{}`),
	})
	resp := h.read()
	if resp.OK == nil || *resp.OK || resp.Error == nil {
		t.Fatalf("全部引擎失败时应返回汇总错误，got=%+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "eng-a: a missing") || !strings.Contains(resp.Error.Message, "eng-b: plugin handler failed") {
		t.Fatalf("汇总错误应包含各引擎安全错误摘要，got=%q", resp.Error.Message)
	}
	if strings.Contains(resp.Error.Message, "secret path") {
		t.Fatalf("汇总错误严禁泄漏未分类普通 Go error 原文，got=%q", resp.Error.Message)
	}
}

func TestAskHumanResultExpiredJSONRoundTrip(t *testing.T) {
	raw := []byte(`{"answered":false,"expired":true}`)
	var res AskHumanResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal AskHumanResult failed: %v", err)
	}
	if res.Answered || !res.Expired || res.Declined || res.Skipped {
		t.Fatalf("unexpected AskHumanResult: %+v", res)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal AskHumanResult failed: %v", err)
	}
	if !strings.Contains(string(encoded), `"expired":true`) {
		t.Fatalf("encoded AskHumanResult missing expired: %s", string(encoded))
	}
}

func TestEngineTurnStartDoesNotSelfCancelOnEnvelopeTimeout(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.turnlife", Version: "1.0.0"})
	turnStarted := make(chan struct{}, 1)
	turnCanceled := make(chan error, 1)

	mustNoErr(t, srv.Engine("slow", EngineHandler{
		ListModels: noopEngineHandler().ListModels,
		RunTurn: func(ctx context.Context, _ EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			if _, hasDeadline := ctx.Deadline(); hasDeadline {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "OpEngineTurnStart must not attach fixed wall-clock deadline")
			}
			turnStarted <- struct{}{}
			<-ctx.Done()
			turnCanceled <- ctx.Err()
			return pluginapi.EngineTurnResult{}, ctx.Err()
		},
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.turnlife", "1.0.0", pluginapi.HostAPIRange, 2)
	// 发送极短 TimeoutMs=30；插件侧不得在 30ms 墙钟到达时自杀，必须等待宿主显式取消。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 30,
		Body: json.RawMessage(`{"turnId":"turn-no-wall-timeout","sessionId":"s1","engineId":"slow"}`),
	})

	select {
	case <-turnStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for RunTurn start")
	}

	waitTimer := time.NewTimer(110 * time.Millisecond)
	select {
	case err := <-turnCanceled:
		waitTimer.Stop()
		t.Fatalf("RunTurn must not self-cancel on env.TimeoutMs=30ms, got %v", err)
	case <-waitTimer.C:
	}

	// 宿主发送 OpEngineTurnCancel 后插件侧必须立即取消并返回。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpEngineTurnCancel,
		Body: json.RawMessage(`{"turnId":"turn-no-wall-timeout","sessionId":"s1","reason":"max_duration"}`),
	})
	select {
	case err := <-turnCanceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after OpEngineTurnCancel, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunTurn did not cancel after OpEngineTurnCancel")
	}
	resp := h.read()
	if resp.OK == nil || *resp.OK || resp.Error == nil || resp.Error.Code != pluginapi.CodeCancelled {
		t.Fatalf("expected CodeCancelled response, got %+v err=%+v", resp, resp.Error)
	}
}
