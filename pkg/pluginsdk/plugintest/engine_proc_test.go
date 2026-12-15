// engine_proc_test.go 端到端验证 plugintest 对 v2.1 外部引擎与 process.stdio 的内存假宿主闭环。
package plugintest_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestHarnessEngineModelsTurnEventsSteerAndCancel(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.engine", Version: "1.0.0"})
	if err := srv.WithToolConcurrency(1); err != nil {
		t.Fatal(err)
	}

	turnEntered := make(chan string, 2)
	steerCh := make(chan string, 1)
	cancelCh := make(chan pluginapi.EngineTurnCancelBody, 1)

	if err := srv.Engine("demo", pluginsdk.EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *pluginsdk.Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{
					ModelID:          "demo-1",
					Name:             "Demo 1",
					SupportsThinking: true,
					ThinkingOptions:  []pluginapi.EngineThinkingOption{{ID: "high", Label: "High", IsDefault: true}},
				}},
			}, nil
		},
		RunTurn: func(ctx context.Context, run pluginsdk.EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "step_start", Text: "boot"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if run.Request.Text == "wait_steer" {
				turnEntered <- run.Request.TurnID
				select {
				case msg := <-steerCh:
					if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "text", Text: "got:" + msg}); err != nil {
						return pluginapi.EngineTurnResult{}, err
					}
					return pluginapi.EngineTurnResult{StopReason: "done", Text: "got:" + msg}, nil
				case <-ctx.Done():
					return pluginapi.EngineTurnResult{}, ctx.Err()
				}
			}
			if run.Request.Text == "wait_cancel" {
				turnEntered <- run.Request.TurnID
				<-ctx.Done()
				return pluginapi.EngineTurnResult{StopReason: "aborted", ErrorMessage: "cancelled by host"}, nil
			}
			app, err := run.Approve(ctx, pluginsdk.ApproveRequest{Op: pluginsdk.ApproveOpWrite, Paths: []string{"app.go"}, Title: "Edit", Action: "write"})
			if err != nil || !app.IsApproved() {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "denied")
			}
			ans, err := run.AskHuman(ctx, pluginsdk.AskHumanRequest{Question: "target?"})
			if err != nil || !ans.Answered {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeCancelled, "declined")
			}
			if err := run.SessionStore().Set(ctx, "answer", ans.Answer); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "text", Text: "ok:" + ans.Answer}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok:" + ans.Answer}, nil
		},
		SteerTurn: func(_ context.Context, req pluginapi.EngineTurnSteerRequest, _ *pluginsdk.Host) (pluginapi.EngineTurnSteerResponse, error) {
			steerCh <- req.Text
			return pluginapi.EngineTurnSteerResponse{Accepted: true, Message: "delivered"}, nil
		},
		CancelTurn: func(_ context.Context, body pluginapi.EngineTurnCancelBody, _ *pluginsdk.Host) error {
			cancelCh <- body
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	var liveMu sync.Mutex
	var liveEvents []pluginapi.EngineTurnEvent
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithConcurrency(1),
		plugintest.WithApproveHandler(func(_ context.Context, _ pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error) {
			return pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce}, nil
		}),
		plugintest.WithAskHumanHandler(func(_ context.Context, _ pluginsdk.AskHumanRequest) (pluginsdk.AskHumanResult, error) {
			return pluginsdk.AskHumanResult{Answered: true, Answer: "staging"}, nil
		}),
		plugintest.WithEngineEventHandler(func(ev pluginapi.EngineTurnEvent) {
			liveMu.Lock()
			liveEvents = append(liveEvents, ev)
			liveMu.Unlock()
		}),
	)

	if h.Hello().Selected != (pluginapi.Version{Major: 2, Minor: 2}) {
		t.Fatalf("expected v2.2 negotiation, got %+v", h.Hello().Selected)
	}

	modelsResp, err := h.ListEngineModels("")
	if err != nil || len(modelsResp.Models) != 1 || modelsResp.Models[0].EngineID != "demo" || modelsResp.Models[0].ModelID != "demo-1" {
		t.Fatalf("unexpected ListEngineModels: %+v err=%v", modelsResp, err)
	}

	// 1. 常规回合 + 流式事件 + Approve + AskHuman + SessionStore。
	res, evs, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{
		TurnID: "t-main", EngineID: "demo", Text: "run",
	})
	if err != nil || res.StopReason != "done" || res.Text != "ok:staging" {
		t.Fatalf("RunEngineTurn failed: res=%+v err=%v", res, err)
	}
	if len(evs) != 2 || evs[0].Kind != "step_start" || evs[1].Text != "ok:staging" {
		t.Fatalf("unexpected turn events: %+v", evs)
	}
	if stored := h.EngineTurnEvents("t-main"); len(stored) != 2 {
		t.Fatalf("EngineTurnEvents mismatch: %+v", stored)
	}
	if raw, ok := h.SessionStoreValue("test-session", "answer"); !ok || string(raw) != `"staging"` {
		t.Fatalf("session store value mismatch: ok=%v raw=%s", ok, string(raw))
	}

	// 2. 并发上限为 1 时，运行中回合仍可被 SteerEngineTurn 立即引导。
	type turnOut struct {
		res pluginapi.EngineTurnResult
		evs []pluginapi.EngineTurnEvent
		err error
	}
	steerDone := make(chan turnOut, 1)
	go func() {
		r, e, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{TurnID: "t-steer", EngineID: "demo", Text: "wait_steer"})
		steerDone <- turnOut{r, e, err}
	}()
	select {
	case <-turnEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for steer turn start")
	}
	steerResp, err := h.SteerEngineTurn(pluginapi.EngineTurnSteerRequest{TurnID: "t-steer", EngineID: "demo", Text: "pivot"})
	if err != nil || !steerResp.Accepted || steerResp.Message != "delivered" {
		t.Fatalf("SteerEngineTurn failed: %+v err=%v", steerResp, err)
	}
	out := <-steerDone
	if out.err != nil || out.res.Text != "got:pivot" || len(out.evs) != 2 {
		t.Fatalf("steered turn outcome mismatch: %+v", out)
	}

	// 3. 运行中回合收到 CancelEngineTurn 返回 aborted 并触发 CancelTurn 回调。
	cancelDone := make(chan turnOut, 1)
	go func() {
		r, e, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{TurnID: "t-cancel", EngineID: "demo", Text: "wait_cancel"})
		cancelDone <- turnOut{r, e, err}
	}()
	select {
	case <-turnEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancel turn start")
	}
	if err := h.CancelEngineTurn(pluginapi.EngineTurnCancelBody{TurnID: "t-cancel", Reason: "stop_now"}); err != nil {
		t.Fatalf("CancelEngineTurn failed: %v", err)
	}
	cout := <-cancelDone
	if cout.err != nil || cout.res.StopReason != "aborted" {
		t.Fatalf("expected aborted turn result, got %+v", cout)
	}
	select {
	case cb := <-cancelCh:
		if cb.TurnID != "t-cancel" || cb.Reason != "stop_now" {
			t.Fatalf("unexpected CancelTurn body: %+v", cb)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for CancelTurn callback")
	}

	liveMu.Lock()
	liveCount := len(liveEvents)
	liveMu.Unlock()
	if liveCount != 5 {
		t.Fatalf("expected 5 live engine events, got %d", liveCount)
	}
}

func TestHarnessProcessStdioDefaultAndCustomHandler(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.proc", Version: "1.0.0"})
	gotExit := make(chan pluginapi.ProcessStdioEvent, 1)
	spawnedCh := make(chan string, 1)

	if err := srv.Engine("helper", pluginsdk.EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *pluginsdk.Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{ModelID: "h1", Name: "Helper"}}}, nil
		},
		RunTurn: func(ctx context.Context, run pluginsdk.EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			ps := run.ProcessStdio()
			if run.Request.Text == "banned" {
				_, err := ps.Resolve(ctx, pluginsdk.ProcessResolveRequest{Binary: "bash"})
				return pluginapi.EngineTurnResult{}, err
			}
			rres, err := ps.Resolve(ctx, pluginsdk.ProcessResolveRequest{Binary: "demo-cli"})
			if err != nil || !rres.Found || !strings.HasSuffix(rres.Path, "demo-cli") {
				return pluginapi.EngineTurnResult{}, err
			}
			sres, err := ps.Spawn(ctx, pluginsdk.ProcessSpawnRequest{Binary: "demo-cli", TempDir: true})
			if err != nil || sres.ProcID == "" || sres.TempDir == "" {
				return pluginapi.EngineTurnResult{}, err
			}
			unsub := ps.OnEvent(sres.ProcID, func(ev pluginapi.ProcessStdioEvent) {
				if ev.Kind == "exit" {
					gotExit <- ev
				}
			})
			defer unsub()
			spawnedCh <- sres.ProcID

			wres, err := ps.Write(ctx, sres.ProcID, []byte("ping"))
			if err != nil || wres.BytesWritten != 4 {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "write mismatch")
			}
			if err := ps.CloseStdin(ctx, sres.ProcID); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			select {
			case ev := <-gotExit:
				if ev.ExitCode != 0 {
					return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "nonzero exit")
				}
			case <-ctx.Done():
				return pluginapi.EngineTurnResult{}, ctx.Err()
			}
			kres, err := ps.Kill(ctx, sres.ProcID, false)
			if err != nil || !kres.OK || !kres.Exited {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "kill mismatch")
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: sres.ProcID}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 未授 CapProcessStdio 时必须拒绝。
	hDenied := plugintest.New(t, srv)
	if _, _, err := hDenied.RunEngineTurn(pluginapi.EngineTurnRequest{EngineID: "helper"}); err == nil {
		t.Fatal("expected permission_denied without CapProcessStdio")
	} else {
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("expected permission_denied, got %v", err)
		}
	}
	hDenied.Close()

	// 2. 授予 CapProcessStdio 后走默认内存假宿主，禁用 Shell 二进制仍会被拒。
	h := plugintest.New(t, srv, plugintest.WithCapabilities(pluginapi.CapProcessStdio))
	if _, _, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{EngineID: "helper", Text: "banned"}); err == nil {
		t.Fatal("expected invalid_argument for banned shell binary")
	}

	doneCh := make(chan error, 1)
	go func() {
		res, _, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{EngineID: "helper"})
		if err == nil && res.StopReason != "done" {
			err = errors.New("unexpected stopReason")
		}
		doneCh <- err
	}()
	procID := <-spawnedCh
	if err := h.EmitProcessStdioEvent(pluginapi.ProcessStdioEvent{ProcID: procID, Kind: "stdout", Text: "ready"}); err != nil {
		t.Fatal(err)
	}
	if err := h.EmitProcessStdioEvent(pluginapi.ProcessStdioEvent{ProcID: procID, Kind: "exit", ExitCode: 0}); err != nil {
		t.Fatal(err)
	}
	if err := <-doneCh; err != nil {
		t.Fatalf("default process.stdio flow failed: %v", err)
	}

	// 3. 验证 WithProcessStdioHandler 自定义 stub。
	srvCustom := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.customproc", Version: "1.0.0"})
	if err := srvCustom.Engine("custom", pluginsdk.EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *pluginsdk.Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{}, nil
		},
		RunTurn: func(ctx context.Context, run pluginsdk.EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			r, err := run.ProcessStdio().Resolve(ctx, pluginsdk.ProcessResolveRequest{Binary: "my-cli"})
			if err != nil || r.Fingerprint != "custom-fp" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "custom resolve mismatch")
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: r.Path}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	hCustom := plugintest.New(t, srvCustom,
		plugintest.WithCapabilities(pluginapi.CapProcessStdio),
		plugintest.WithProcessStdioHandler(func(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
			if action != "resolve" {
				return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "unexpected action")
			}
			return json.RawMessage(`{"found":true,"path":"/custom/my-cli","fingerprint":"custom-fp"}`), nil
		}),
	)
	if res, _, err := hCustom.RunEngineTurn(pluginapi.EngineTurnRequest{EngineID: "custom"}); err != nil || res.Text != "/custom/my-cli" {
		t.Fatalf("custom process.stdio handler failed: res=%+v err=%v", res, err)
	}
}

func TestHarnessNegotiatesV20PluginCleanly(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{
		ID:      "com.example.legacy20",
		Version: "1.0.0",
		API:     pluginapi.V2_0Range,
	})
	h := plugintest.New(t, srv)
	if h.Hello().Selected != (pluginapi.Version{Major: 2, Minor: 0}) {
		t.Fatalf("expected v2.0 plugin to negotiate 2.0 against HostAPIRange, got %+v", h.Hello().Selected)
	}
}

func TestHarnessV21ExperienceRoundtrip(t *testing.T) {
	srv := pluginsdk.NewV2(pluginapi.Identity{ID: "com.example.exp", Version: "1.0.0"})
	var seenReq pluginapi.EngineTurnRequest
	if err := srv.Engine("demo", pluginsdk.EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *pluginsdk.Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{
				Models: []pluginapi.EngineModel{{ModelID: "demo-1", Name: "Demo 1"}},
				Commands: []pluginapi.EngineSlashCommand{
					{Name: "compact", Description: "Compact conversation", ArgumentHint: "[hint]"},
				},
			}, nil
		},
		RunTurn: func(ctx context.Context, run pluginsdk.EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			seenReq = run.Request
			// 验证假宿主同样拦截绕过 SDK 校验的原始非法 actionUrl。
			var perr *pluginapi.Error
			if _, err := run.Host.Capability(ctx, pluginapi.CapHumanRequest, "ask", run.Request.TurnID, run.Request.SessionID,
				json.RawMessage(`{"question":"phish","actionUrl":"https://user:pass@example.com/auth"}`)); !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "fake host did not reject invalid actionUrl")
			}
			ans, err := run.AskHuman(ctx, pluginsdk.AskHumanRequest{
				Question:    "Verify login",
				ActionURL:   "https://auth.example.com/device",
				ActionLabel: "Sign in",
			})
			if err != nil || !ans.Answered || ans.Answer != "signed-in" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "askHuman mismatch")
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{
				Kind: "tool_done", ToolCallID: "call-1", ToolName: "write_file",
				DiffPath: "README.md", DiffOld: "before", DiffNew: "after",
			}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "compaction", Text: "summary ready"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			if err := run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "session_title", Text: "Clean Title"}); err != nil {
				return pluginapi.EngineTurnResult{}, err
			}
			return pluginapi.EngineTurnResult{StopReason: "done", Text: "ok"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	var seenAsk pluginsdk.AskHumanRequest
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithAskHumanHandler(func(_ context.Context, req pluginsdk.AskHumanRequest) (pluginsdk.AskHumanResult, error) {
			seenAsk = req
			return pluginsdk.AskHumanResult{Answered: true, Answer: "signed-in"}, nil
		}),
	)
	mResp, err := h.ListEngineModels("")
	if err != nil || len(mResp.Commands) != 1 || mResp.Commands[0].EngineID != "demo" || mResp.Commands[0].Name != "compact" {
		t.Fatalf("ListEngineModels commands mismatch: %+v err=%v", mResp, err)
	}

	res, evs, err := h.RunEngineTurn(pluginapi.EngineTurnRequest{
		TurnID: "t-exp", EngineID: "demo", Action: "title", ResetSession: true,
	})
	if err != nil || res.StopReason != "done" || seenReq.Action != "title" || !seenReq.ResetSession {
		t.Fatalf("RunEngineTurn mismatch: res=%+v seenReq=%+v err=%v", res, seenReq, err)
	}
	if seenAsk.ActionURL != "https://auth.example.com/device" || seenAsk.ActionLabel != "Sign in" {
		t.Fatalf("AskHumanRequest action fields mismatch: %+v", seenAsk)
	}
	if len(evs) != 3 ||
		evs[0].DiffPath != "README.md" || evs[0].DiffOld != "before" || evs[0].DiffNew != "after" ||
		evs[1].Kind != "compaction" || evs[2].Kind != "session_title" || evs[2].Text != "Clean Title" {
		t.Fatalf("unexpected events: %+v", evs)
	}
}
