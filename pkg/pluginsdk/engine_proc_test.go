// engine_proc_test.go 验证 v2.1 外部智能体引擎注册、模型查询、回合流、并发引导、中止与 process.stdio 客户端保序收发。
package pluginsdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func (h *pipeHarness) handshakeAPI(id, version string, api pluginapi.VersionRange, reqConc int) pluginapi.HelloResponse {
	h.t.Helper()
	body, _ := json.Marshal(pluginapi.HelloRequest{
		PluginID:       id,
		PluginVersion:  version,
		ManifestSHA256: testManifestSHA,
		API:            api,
		Nonce:          testNonce,
		Concurrency:    reqConc,
	})
	h.send(pluginapi.Envelope{
		V: pluginapi.ProtocolVersion, Kind: pluginapi.KindRequest, ID: "h:1", Op: pluginapi.OpHello, TimeoutMs: 3000, Body: body,
	})
	resp := h.read()
	if resp.Kind != pluginapi.KindResponse || resp.ID != "h:1" || resp.OK == nil || !*resp.OK {
		h.t.Fatalf("hello failed: %+v err=%+v", resp, resp.Error)
	}
	hr, err := pluginapi.DecodeHelloResponse(resp.Body)
	if err != nil {
		h.t.Fatalf("DecodeHelloResponse failed: %v", err)
	}
	return hr
}

func noopEngineHandler() EngineHandler {
	return EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{ModelID: "m1", Name: "Model 1"}},
			}, nil
		},
		RunTurn: func(_ context.Context, _ EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			return pluginapi.EngineTurnResult{StopReason: "done"}, nil
		},
	}
}

func TestEngineRegistrationValidation(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.engreg", Version: "1.0.0"})

	for _, badID := range []string{"", "BadID", "/slash", "$dollar", "1num", "dot.name", strings.Repeat("a", 33)} {
		if err := srv.Engine(badID, noopEngineHandler()); err == nil {
			t.Fatalf("expected invalid engine id %q to be rejected", badID)
		}
	}
	if err := srv.Engine("missing_list", EngineHandler{RunTurn: noopEngineHandler().RunTurn}); err == nil {
		t.Fatal("expected nil ListModels to be rejected")
	}
	if err := srv.Engine("missing_run", EngineHandler{ListModels: noopEngineHandler().ListModels}); err == nil {
		t.Fatal("expected nil RunTurn to be rejected")
	}

	mustNoErr(t, srv.Engine("eng-0", noopEngineHandler()))
	if err := srv.Engine("eng-0", noopEngineHandler()); err == nil {
		t.Fatal("expected duplicate engine id to be rejected")
	}
	for i := 1; i < pluginapi.MaxEnginesPerManifest; i++ {
		mustNoErr(t, srv.Engine(fmt.Sprintf("eng-%d", i), noopEngineHandler()))
	}
	if err := srv.Engine("eng-overflow", noopEngineHandler()); err == nil {
		t.Fatal("expected exceeding MaxEnginesPerManifest to be rejected")
	}

	// 运行中禁止再注册新引擎。
	srvRun := New(pluginapi.Identity{ID: "fixture.englive", Version: "1.0.0"})
	h := startServer(t, srvRun)
	hr := h.handshakeAPI("fixture.englive", "1.0.0", pluginapi.HostAPIRange, 2)
	if hr.Selected != (pluginapi.Version{Major: 2, Minor: 2}) {
		t.Fatalf("expected negotiated version 2.2, got %+v", hr.Selected)
	}
	if err := srvRun.Engine("late", noopEngineHandler()); err == nil {
		t.Fatal("expected registering engine while serving to fail")
	}
}

func TestEngineModelsFilterAggregateAndErrors(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.models", Version: "1.0.0"})
	mustNoErr(t, srv.Engine("beta", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{ModelID: "beta-v1", Name: "Beta V1", ContextWindow: 64000}}}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("alpha", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{EngineID: "alpha", ModelID: "alpha-v1", Name: "Alpha V1", SupportsTools: true}}}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srv.Engine("bad-out", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{EngineID: "BAD_ID", ModelID: "x", Name: "X"}}}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.models", "1.0.0", pluginapi.HostAPIRange, 2)

	// 按 engineId 过滤且自动补齐空 EngineID。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{"engineId":"beta"}`),
	})
	resp := h.read()
	if !*resp.OK {
		t.Fatalf("engine.models(beta) failed: %+v", resp.Error)
	}
	parsed, err := pluginapi.DecodeEngineModelsResponse(resp.Body)
	if err != nil || len(parsed.Models) != 1 || parsed.Models[0].EngineID != "beta" || parsed.Models[0].ModelID != "beta-v1" {
		t.Fatalf("unexpected beta models: %+v err=%v", parsed, err)
	}

	// 不存在引擎返回 CodeNotFound。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{"engineId":"ghost"}`),
	})
	if r := h.read(); *r.OK || r.Error.Code != pluginapi.CodeNotFound {
		t.Fatalf("expected not_found for ghost engine, got %+v err=%+v", r, r.Error)
	}

	// 响应违反 v2.1 schema 时返回 CodeInvalidResult。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{"engineId":"bad-out"}`),
	})
	if r := h.read(); *r.OK || r.Error.Code != pluginapi.CodeInvalidResult {
		t.Fatalf("expected invalid_result for bad-out engine, got %+v err=%+v", r, r.Error)
	}

	// 独立服务器验证全量按引擎名排序汇总。
	srvAll := New(pluginapi.Identity{ID: "fixture.allmodels", Version: "1.0.0"})
	mustNoErr(t, srvAll.Engine("zeta", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{ModelID: "z1", Name: "Z1"}}}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	mustNoErr(t, srvAll.Engine("alpha", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{ModelID: "a1", Name: "A1"}}}, nil
		},
		RunTurn: noopEngineHandler().RunTurn,
	}))
	hAll := startServer(t, srvAll)
	hAll.handshakeAPI("fixture.allmodels", "1.0.0", pluginapi.HostAPIRange, 2)
	hAll.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{}`),
	})
	allResp := hAll.read()
	allModels, err := pluginapi.DecodeEngineModelsResponse(allResp.Body)
	if err != nil || len(allModels.Models) != 2 || allModels.Models[0].EngineID != "alpha" || allModels.Models[1].EngineID != "zeta" {
		t.Fatalf("unexpected aggregated models: %+v err=%v", allModels, err)
	}
}

func TestEngineTurnEventsApproveAskHumanAndAutoCallID(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.turn", Version: "1.0.0"})
	mustNoErr(t, srv.Engine("runner", EngineHandler{
		ListModels: noopEngineHandler().ListModels,
		RunTurn: func(ctx context.Context, run EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "thinking", Text: "planning"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			app, err := run.Approve(ctx, ApproveRequest{Op: ApproveOpBash, Command: "ls", Title: "Run command", Action: "exec"})
			if err != nil || !app.IsApproved() {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "denied")
			}
			ans, err := run.AskHuman(context.Background(), AskHumanRequest{Question: "proceed?"})
			if err != nil || !ans.Answered || ans.Answer != "go" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "ask mismatch")
			}
			if err := run.SessionStore().Set(ctx, "last", "ok"); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "text", Text: "done:" + ans.Answer}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			return pluginapi.EngineTurnResult{
				StopReason:   "done",
				Text:         "done:" + ans.Answer,
				InputTokens:  10,
				OutputTokens: 20,
			}, nil
		},
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.turn", "1.0.0", pluginapi.HostAPIRange, 2)

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 10000,
		Body: json.RawMessage(`{"turnId":"turn-42","sessionId":"sess-7","engineId":"runner","text":"hello"}`),
	})

	// 1. 第一条 engine.turn_event 自动补齐 turnId 与 sessionId。
	ev1Env := h.read()
	if ev1Env.Kind != pluginapi.KindNotify || ev1Env.Op != pluginapi.OpEngineTurnEvent {
		t.Fatalf("expected engine.turn_event, got %+v", ev1Env)
	}
	ev1, err := pluginapi.DecodeEngineTurnEvent(ev1Env.Body)
	if err != nil || ev1.TurnID != "turn-42" || ev1.SessionID != "sess-7" || ev1.Kind != "thinking" || ev1.Text != "planning" {
		t.Fatalf("unexpected ev1: %+v err=%v", ev1, err)
	}

	// 2. approval.request 自动绑定 callId == turnId 且 sessionId == sess-7。
	appEnv := h.read()
	appCap, err := pluginapi.DecodeCapabilityRequest(appEnv.Body)
	if err != nil || appCap.Capability != pluginapi.CapApprovalRequest || appCap.CallID != "turn-42" || appCap.SessionID != "sess-7" {
		t.Fatalf("unexpected approval.request: %+v err=%v", appCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: appEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"decision":"allow_once"}}`)})

	// 3. human.request 自动绑定 callId == turnId 且使用 30m 预算。
	askEnv := h.read()
	askCap, err := pluginapi.DecodeCapabilityRequest(askEnv.Body)
	if err != nil || askCap.Capability != pluginapi.CapHumanRequest || askCap.CallID != "turn-42" || askCap.SessionID != "sess-7" || askEnv.TimeoutMs != pluginapi.MaxTimeoutMs {
		t.Fatalf("unexpected human.request: env=%+v cap=%+v err=%v", askEnv, askCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: askEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"answered":true,"answer":"go"}}`)})

	// 4. session_store.write 同样绑定 callId == turnId 与 sessionId == sess-7。
	kvEnv := h.read()
	kvCap, err := pluginapi.DecodeCapabilityRequest(kvEnv.Body)
	if err != nil || kvCap.Capability != pluginapi.CapSessionStoreWrite || kvCap.CallID != "turn-42" || kvCap.SessionID != "sess-7" {
		t.Fatalf("unexpected session_store.write: %+v err=%v", kvCap, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: kvEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"ok":true}}`)})

	// 5. 第二条 engine.turn_event 与终态响应。
	ev2Env := h.read()
	ev2, err := pluginapi.DecodeEngineTurnEvent(ev2Env.Body)
	if err != nil || ev2.Kind != "text" || ev2.Text != "done:go" {
		t.Fatalf("unexpected ev2: %+v err=%v", ev2, err)
	}
	turnResp := h.read()
	if turnResp.ID != "h:2" || !*turnResp.OK {
		t.Fatalf("turn failed: %+v err=%+v", turnResp, turnResp.Error)
	}
	res, err := pluginapi.DecodeEngineTurnResult(turnResp.Body)
	if err != nil || res.StopReason != "done" || res.OutputTokens != 20 {
		t.Fatalf("unexpected turn result: %+v err=%v", res, err)
	}
}

func TestEngineSteerNonBlockingAtConcurrencyOneAndCancel(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.steer", Version: "1.0.0"})
	mustNoErr(t, srv.WithToolConcurrency(1))

	turnStarted := make(chan string, 2)
	steerGot := make(chan string, 1)
	cancelGot := make(chan pluginapi.EngineTurnCancelBody, 1)

	mustNoErr(t, srv.Engine("interactive", EngineHandler{
		ListModels: noopEngineHandler().ListModels,
		RunTurn: func(ctx context.Context, run EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			turnStarted <- run.Request.TurnID
			select {
			case msg := <-steerGot:
				return pluginapi.EngineTurnResult{StopReason: "done", Text: "steered:" + msg}, nil
			case <-ctx.Done():
				return pluginapi.EngineTurnResult{}, ctx.Err()
			}
		},
		SteerTurn: func(_ context.Context, req pluginapi.EngineTurnSteerRequest, _ *Host) (pluginapi.EngineTurnSteerResponse, error) {
			steerGot <- req.Text
			return pluginapi.EngineTurnSteerResponse{Accepted: true, Message: "queued"}, nil
		},
		CancelTurn: func(_ context.Context, body pluginapi.EngineTurnCancelBody, _ *Host) error {
			cancelGot <- body
			return nil
		},
	}))
	mustNoErr(t, srv.Engine("nosteer", noopEngineHandler()))

	h := startServer(t, srv)
	hr := h.handshakeAPI("fixture.steer", "1.0.0", pluginapi.HostAPIRange, 1)
	if hr.Concurrency != 1 {
		t.Fatalf("expected concurrency 1, got %d", hr.Concurrency)
	}

	// 1. 启动 turn-1 占满唯一的 channelTool 槽位。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 5000,
		Body: json.RawMessage(`{"turnId":"turn-1","sessionId":"s1","engineId":"interactive","text":"start"}`),
	})
	if got := waitChan(t, turnStarted, "turn-1 start"); got != "turn-1" {
		t.Fatalf("unexpected turn started: %s", got)
	}

	// 2. 第二个并行 turn 必须命中 CodeBusy，但 models 与 steer（走 channelSyncHook）立刻受理不阻塞。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 5000,
		Body: json.RawMessage(`{"turnId":"turn-busy","sessionId":"s1","engineId":"interactive"}`),
	})
	if busy := h.read(); busy.ID != "h:3" || *busy.OK || busy.Error.Code != pluginapi.CodeBusy {
		t.Fatalf("expected CodeBusy for concurrent turn at concurrency=1, got %+v err=%+v", busy, busy.Error)
	}

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:4", Op: pluginapi.OpEngineModels, TimeoutMs: 1000,
		Body: json.RawMessage(`{"engineId":"interactive"}`),
	})
	if r := h.read(); r.ID != "h:4" || !*r.OK {
		t.Fatalf("engine.models blocked while tool channel full: %+v err=%+v", r, r.Error)
	}

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:5", Op: pluginapi.OpEngineTurnSteer, TimeoutMs: 1000,
		Body: json.RawMessage(`{"turnId":"turn-1","sessionId":"s1","engineId":"interactive","text":"focus"}`),
	})
	// turn-1 收到 steer 后也会很快回包，两者按落线顺序读取校验。
	gotSteerResp, gotTurn1Resp := false, false
	for !(gotSteerResp && gotTurn1Resp) {
		f := h.read()
		switch f.ID {
		case "h:5":
			sr, err := pluginapi.DecodeEngineTurnSteerResponse(f.Body)
			if err != nil || !sr.Accepted || sr.Message != "queued" {
				t.Fatalf("unexpected steer resp: %+v err=%v", sr, err)
			}
			gotSteerResp = true
		case "h:2":
			tr, err := pluginapi.DecodeEngineTurnResult(f.Body)
			if err != nil || tr.StopReason != "done" || tr.Text != "steered:focus" {
				t.Fatalf("unexpected turn-1 resp: %+v err=%v", tr, err)
			}
			gotTurn1Resp = true
		default:
			t.Fatalf("unexpected frame: %+v", f)
		}
	}

	// 未实现 SteerTurn 的引擎返回 accepted=false。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:6", Op: pluginapi.OpEngineTurnSteer, TimeoutMs: 1000,
		Body: json.RawMessage(`{"turnId":"t-x","sessionId":"s1","engineId":"nosteer","text":"ping"}`),
	})
	noSteer := h.read()
	nsr, err := pluginapi.DecodeEngineTurnSteerResponse(noSteer.Body)
	if err != nil || nsr.Accepted {
		t.Fatalf("expected accepted=false for nosteer engine, got %+v err=%v", nsr, err)
	}

	// 3. 启动 turn-2 后发 engine.turn_cancel 通知：同步取消 ctx 并异步调用 CancelTurn。
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:7", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 5000,
		Body: json.RawMessage(`{"turnId":"turn-2","sessionId":"s1","engineId":"interactive"}`),
	})
	if got := waitChan(t, turnStarted, "turn-2 start"); got != "turn-2" {
		t.Fatalf("unexpected turn started: %s", got)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpEngineTurnCancel,
		Body: json.RawMessage(`{"turnId":"turn-2","sessionId":"s1","reason":"user_stop"}`),
	})
	cancelResp := h.read()
	if cancelResp.ID != "h:7" || *cancelResp.OK || cancelResp.Error == nil || cancelResp.Error.Code != pluginapi.CodeCancelled {
		t.Fatalf("expected CodeCancelled for turn-2, got %+v err=%+v", cancelResp, cancelResp.Error)
	}
	cb := waitChan(t, cancelGot, "CancelTurn callback")
	if cb.TurnID != "turn-2" || cb.SessionID != "s1" || cb.Reason != "user_stop" {
		t.Fatalf("unexpected CancelTurn body: %+v", cb)
	}
}

func TestProcessStdioClientAndOrderedEvents(t *testing.T) {
	const totalEvents = 64
	srv := New(pluginapi.Identity{ID: "fixture.proc", Version: "1.0.0"})

	eventsReady := make(chan struct{})
	var mu sync.Mutex
	var gotSeq []string
	var unsubHit atomic.Int32

	mustNoErr(t, srv.Engine("proc-eng", EngineHandler{
		ListModels: noopEngineHandler().ListModels,
		RunTurn: func(ctx context.Context, run EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			ps := run.ProcessStdio()

			res, err := ps.Resolve(ctx, ProcessResolveRequest{Binary: "demo-cli", OverridePath: "/opt/demo-cli"})
			if err != nil || !res.Found || res.Path != "/opt/demo-cli" || res.SSHEnvVar != "SSH_AUTH_SOCK" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "resolve mismatch")
			}

			spawned, err := ps.Spawn(ctx, ProcessSpawnRequest{
				Binary: "demo-cli", Args: []string{"--serve"}, CWD: "/repo", CWDMode: "workspace",
				Env: map[string]string{"FOO": "bar"}, StripEnv: []string{"SECRET"},
				SandboxMode: "workspace-write", AllowWriteDirs: []string{"/repo"},
				TempDir: true, TempDirEnvKey: "DEMO_TMP",
			})
			if err != nil || spawned.ProcID != "proc-1" || spawned.PID != 4242 || spawned.TempDir != "/tmp/demo" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "spawn mismatch")
			}

			// 超过 MaxStdioChunkBytes 必须在本地立即拒绝，不得发上 wire。
			oversize := make([]byte, pluginapi.MaxStdioChunkBytes+1)
			var perr *pluginapi.Error
			if _, err := ps.Write(ctx, spawned.ProcID, oversize); !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "oversize write not rejected")
			}

			// 先注册一个会 panic 的监听器、一个收到第一条后自注销的监听器、以及保序收集监听器。
			ps.OnEvent(spawned.ProcID, func(_ pluginapi.ProcessStdioEvent) {
				panic("listener panic must not break read loop")
			})
			var selfUnsub func()
			selfUnsub = ps.OnEvent(spawned.ProcID, func(_ pluginapi.ProcessStdioEvent) {
				unsubHit.Add(1)
				selfUnsub()
			})
			unsubCollector := ps.OnEvent(spawned.ProcID, func(ev pluginapi.ProcessStdioEvent) {
				mu.Lock()
				gotSeq = append(gotSeq, fmt.Sprintf("%s:%s:%d", ev.Kind, ev.Text, ev.ExitCode))
				done := len(gotSeq) == totalEvents
				mu.Unlock()
				if done {
					close(eventsReady)
				}
			})
			defer unsubCollector()

			wres, err := ps.Write(ctx, spawned.ProcID, []byte("hello-stdin\n"))
			if err != nil || wres.BytesWritten != 12 {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "write mismatch")
			}
			if err := ps.CloseStdin(ctx, spawned.ProcID); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}

			select {
			case <-eventsReady:
			case <-ctx.Done():
				return pluginapi.EngineTurnResult{}, ctx.Err()
			}

			kres, err := ps.Kill(ctx, spawned.ProcID, true)
			if err != nil || !kres.OK || !kres.Exited || kres.ExitCode != 0 {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "kill mismatch")
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "proc-ok"}, nil
		},
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.proc", "1.0.0", pluginapi.HostAPIRange, 2)
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 10000,
		Body: json.RawMessage(`{"turnId":"t-proc","sessionId":"s-proc","engineId":"proc-eng"}`),
	})

	// 1. resolve
	env := h.read()
	capReq, err := pluginapi.DecodeCapabilityRequest(env.Body)
	if err != nil || capReq.Capability != pluginapi.CapProcessStdio || capReq.Action != "resolve" || capReq.CallID != "t-proc" {
		t.Fatalf("unexpected resolve cap req: %+v err=%v", capReq, err)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
		Body: json.RawMessage(`{"data":{"found":true,"path":"/opt/demo-cli","fingerprint":"sha256:abc","sshEnvVar":"SSH_AUTH_SOCK","platform":"darwin"}}`),
	})

	// 2. spawn
	env = h.read()
	capReq, err = pluginapi.DecodeCapabilityRequest(env.Body)
	if err != nil || capReq.Action != "spawn" || !strings.Contains(string(capReq.Payload), `"tempDir":true`) || !strings.Contains(string(capReq.Payload), `"tempDirEnvKey":"DEMO_TMP"`) {
		t.Fatalf("unexpected spawn cap req: %+v err=%v", capReq, err)
	}
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
		Body: json.RawMessage(`{"data":{"procId":"proc-1","pid":4242,"resolvedCwd":"/repo","tempDir":"/tmp/demo"}}`),
	})

	// 3. write（校验 Base64 自动编码内容）
	env = h.read()
	capReq, err = pluginapi.DecodeCapabilityRequest(env.Body)
	if err != nil || capReq.Action != "write" {
		t.Fatalf("unexpected write cap req: %+v err=%v", capReq, err)
	}
	var writeIn struct {
		ProcID     string `json:"procId"`
		DataBase64 string `json:"dataBase64"`
	}
	if err := json.Unmarshal(capReq.Payload, &writeIn); err != nil || writeIn.ProcID != "proc-1" {
		t.Fatalf("bad write payload: %s err=%v", string(capReq.Payload), err)
	}
	decodedBytes, err := base64.StdEncoding.DecodeString(writeIn.DataBase64)
	if err != nil || !bytes.Equal(decodedBytes, []byte("hello-stdin\n")) {
		t.Fatalf("write base64 mismatch: %q err=%v", string(decodedBytes), err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"bytesWritten":12}}`)})

	// 4. close_stdin
	env = h.read()
	capReq, err = pluginapi.DecodeCapabilityRequest(env.Body)
	if err != nil || capReq.Action != "close_stdin" || !strings.Contains(string(capReq.Payload), `"procId":"proc-1"`) {
		t.Fatalf("unexpected close_stdin cap req: %+v err=%v", capReq, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"ok":true}}`)})

	// 5. 连续推送 64 条 process.stdio_event（零丢帧、严格保序）。
	for i := 0; i < totalEvents-1; i++ {
		kind := "stdout"
		if i == totalEvents-2 {
			kind = "stderr"
		}
		evRaw, _ := json.Marshal(pluginapi.ProcessStdioEvent{ProcID: "proc-1", Kind: kind, Text: fmt.Sprintf("chunk-%02d", i)})
		h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpProcessStdioEvent, Body: evRaw})
	}
	exitRaw, _ := json.Marshal(pluginapi.ProcessStdioEvent{ProcID: "proc-1", Kind: "exit", ExitCode: 0})
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpProcessStdioEvent, Body: exitRaw})

	// 6. kill
	env = h.read()
	capReq, err = pluginapi.DecodeCapabilityRequest(env.Body)
	if err != nil || capReq.Action != "kill" || !strings.Contains(string(capReq.Payload), `"force":true`) {
		t.Fatalf("unexpected kill cap req: %+v err=%v", capReq, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"ok":true,"exited":true,"exitCode":0}}`)})

	done := h.read()
	if done.ID != "h:2" || !*done.OK || !strings.Contains(string(done.Body), `"proc-ok"`) {
		t.Fatalf("expected proc-ok turn response, got %+v err=%+v", done, done.Error)
	}

	// 验证全部 64 帧严格保序且自注销监听器仅收到 1 次。
	if got := unsubHit.Load(); got != 1 {
		t.Fatalf("expected self-unsubscribing listener to run once, got %d", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotSeq) != totalEvents {
		t.Fatalf("expected %d events, got %d", totalEvents, len(gotSeq))
	}
	for i := 0; i < totalEvents-2; i++ {
		want := fmt.Sprintf("stdout:chunk-%02d:0", i)
		if gotSeq[i] != want {
			t.Fatalf("out-of-order event at %d: got %q want %q", i, gotSeq[i], want)
		}
	}
	if gotSeq[totalEvents-2] != fmt.Sprintf("stderr:chunk-%02d:0", totalEvents-2) || gotSeq[totalEvents-1] != "exit::0" {
		t.Fatalf("unexpected tail events: %q %q", gotSeq[totalEvents-2], gotSeq[totalEvents-1])
	}
}

func TestEngineTurnEventWrongDirectionRejected(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.v21dir", Version: "1.0.0"})
	h := startServer(t, srv)
	h.handshakeAPI("fixture.v21dir", "1.0.0", pluginapi.HostAPIRange, 2)
	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindNotify, Op: pluginapi.OpEngineTurnEvent,
		Body: json.RawMessage(`{"turnId":"t1","sessionId":"s1","kind":"text","text":"illegal"}`),
	})
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server termination on wrong-direction notify")
	}
	var perr *pluginapi.Error
	if !errors.As(h.serveErr(), &perr) || perr.Code != pluginapi.CodeProtocolError {
		t.Fatalf("expected protocol_error for H->P engine.turn_event, got %v", h.serveErr())
	}
}

func TestEngineModelsCommandsTurnActionResetAndDiffEvents(t *testing.T) {
	srv := New(pluginapi.Identity{ID: "fixture.v21ext", Version: "1.0.0"})
	var gotAction string
	var gotReset bool
	mustNoErr(t, srv.Engine("ext", EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{ModelID: "m-ext", Name: "Ext Model"}},
				Commands: []pluginapi.EngineSlashCommand{
					{Name: "compact", Description: "Compact session history", ArgumentHint: "[focus]"},
					{EngineID: "ext", Name: "review", Description: "Review changes"},
				},
			}, nil
		},
		RunTurn: func(ctx context.Context, run EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			gotAction = run.Request.Action
			gotReset = run.Request.ResetSession
			var perr *pluginapi.Error
			if _, err := run.AskHuman(ctx, AskHumanRequest{Question: "bad url", ActionURL: "http://example.com/auth"}); !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "invalid actionUrl not rejected locally")
			}
			if _, err := run.AskHuman(ctx, AskHumanRequest{Question: "bad label", ActionLabel: strings.Repeat("x", 81)}); !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "invalid actionLabel not rejected locally")
			}
			ans, err := run.AskHuman(ctx, AskHumanRequest{
				Question:    "Please verify browser login",
				ActionURL:   "https://auth.example.com/verify?code=123",
				ActionLabel: "Open login",
			})
			if err != nil || !ans.Answered || ans.Answer != "verified" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "askHuman action roundtrip failed")
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{
				Kind: "tool_done", ToolCallID: "tc-diff", ToolName: "edit_file", ToolOutput: "ok",
				DiffPath: "pkg/a.go", DiffOld: "old\n", DiffNew: "new\n",
			}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "compaction", Text: "compacted"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "session_title", Text: "Refactor API"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
		},
	}))

	h := startServer(t, srv)
	h.handshakeAPI("fixture.v21ext", "1.0.0", pluginapi.HostAPIRange, 2)

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpEngineModels, TimeoutMs: 2000,
		Body: json.RawMessage(`{"engineId":"ext"}`),
	})
	mResp := h.read()
	if !*mResp.OK {
		t.Fatalf("engine.models failed: %+v", mResp.Error)
	}
	parsed, err := pluginapi.DecodeEngineModelsResponse(mResp.Body)
	if err != nil || len(parsed.Commands) != 2 || parsed.Commands[0].EngineID != "ext" || parsed.Commands[0].Name != "compact" || parsed.Commands[0].ArgumentHint != "[focus]" {
		t.Fatalf("unexpected commands response: %+v err=%v", parsed, err)
	}

	h.send(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:3", Op: pluginapi.OpEngineTurnStart, TimeoutMs: 5000,
		Body: json.RawMessage(`{"turnId":"t-ext","sessionId":"s-ext","engineId":"ext","action":"compact","resetSession":true}`),
	})
	askEnv := h.read()
	askCap, err := pluginapi.DecodeCapabilityRequest(askEnv.Body)
	if err != nil || askCap.Capability != pluginapi.CapHumanRequest {
		t.Fatalf("unexpected human.request env: %+v err=%v", askCap, err)
	}
	askBody, err := pluginapi.DecodeAskHumanRequest(askCap.Payload)
	if err != nil || askBody.ActionURL != "https://auth.example.com/verify?code=123" || askBody.ActionLabel != "Open login" {
		t.Fatalf("unexpected human.request payload: %+v err=%v", askBody, err)
	}
	h.send(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: askEnv.ID, OK: pluginapi.BoolPtr(true), Body: json.RawMessage(`{"data":{"answered":true,"answer":"verified"}}`)})

	evDiff, err := pluginapi.DecodeEngineTurnEvent(h.read().Body)
	if err != nil || evDiff.DiffPath != "pkg/a.go" || evDiff.DiffOld != "old\n" || evDiff.DiffNew != "new\n" {
		t.Fatalf("unexpected diff event: %+v err=%v", evDiff, err)
	}
	evCompact, err := pluginapi.DecodeEngineTurnEvent(h.read().Body)
	if err != nil || evCompact.Kind != "compaction" || evCompact.Text != "compacted" {
		t.Fatalf("unexpected compaction event: %+v err=%v", evCompact, err)
	}
	evTitle, err := pluginapi.DecodeEngineTurnEvent(h.read().Body)
	if err != nil || evTitle.Kind != "session_title" || evTitle.Text != "Refactor API" {
		t.Fatalf("unexpected session_title event: %+v err=%v", evTitle, err)
	}
	doneResp := h.read()
	if doneResp.ID != "h:3" || !*doneResp.OK {
		t.Fatalf("turn failed: %+v err=%+v", doneResp, doneResp.Error)
	}
	if gotAction != "compact" || !gotReset {
		t.Fatalf("expected action=compact resetSession=true, got action=%q reset=%v", gotAction, gotReset)
	}
}

func TestEngineProcStateBuffersEarlyEventsInFIFOOrder(t *testing.T) {
	st := newEngineProcState()
	st.dispatchProcEvent(pluginapi.ProcessStdioEvent{ProcID: "p-early", Kind: "stdout", Text: "v1.5.22\n"})
	st.dispatchProcEvent(pluginapi.ProcessStdioEvent{ProcID: "p-early", Kind: "exit", ExitCode: 0})

	var mu sync.Mutex
	var got []string
	earlyDone := make(chan struct{})
	unsub := st.subscribeProc("p-early", func(ev pluginapi.ProcessStdioEvent) {
		mu.Lock()
		got = append(got, ev.Kind+":"+ev.Text)
		done := len(got) == 2
		mu.Unlock()
		if done {
			close(earlyDone)
		}
	})
	defer unsub()

	waitChan(t, earlyDone, "early stdout+exit replay")
	mu.Lock()
	if len(got) != 2 || got[0] != "stdout:v1.5.22\n" || got[1] != "exit:" {
		mu.Unlock()
		t.Fatalf("expected early stdout+exit replayed in FIFO order, got %v", got)
	}
	mu.Unlock()

	// 早到事件超限时仍保留终态 exit 不丢失。
	for i := 0; i < maxEarlyProcEvents+10; i++ {
		st.dispatchProcEvent(pluginapi.ProcessStdioEvent{ProcID: "p-cap", Kind: "stdout", Text: "x"})
	}
	st.dispatchProcEvent(pluginapi.ProcessStdioEvent{ProcID: "p-cap", Kind: "exit", ExitCode: 0})
	sawExitCh := make(chan struct{})
	unsubCap := st.subscribeProc("p-cap", func(ev pluginapi.ProcessStdioEvent) {
		if ev.Kind == "exit" {
			close(sawExitCh)
		}
	})
	defer unsubCap()
	waitChan(t, sawExitCh, "terminal exit event preserved when early buffer is capped")
}
