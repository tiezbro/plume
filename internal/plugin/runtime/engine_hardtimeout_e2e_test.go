// engine_hardtimeout_e2e_test.go 端到端验证真实 HostTransport 与 pluginsdk.Server 联通下：
// 人工/MCP 挂起期间宿主暂停 hardTimer 且插件侧不被 env.TimeoutMs 提前自杀，释放后恢复硬超时能精准中止挂死回合。
package pluginruntime

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"

	"plume/internal/plugin/host/transport"
)

type pipeSDKChild struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	cancel  context.CancelFunc
	done    chan error
}

func (c *pipeSDKChild) PID() int              { return 1 }
func (c *pipeSDKChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *pipeSDKChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *pipeSDKChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *pipeSDKChild) Kill() error {
	c.cancel()
	_ = c.stdinW.Close()
	_ = c.stdoutR.Close()
	_ = c.stderrR.Close()
	return nil
}
func (c *pipeSDKChild) Wait() error { return <-c.done }

func TestHostTransportAndPluginSDKHardTimeoutPauseResumeEndToEnd(t *testing.T) {
	const (
		pluginID  = "com.e2e.hardpause"
		pluginVer = "1.0.0"
		engineID  = "demo"
	)

	turnStarted := make(chan string, 4)
	releaseOK := make(chan struct{})
	hangCanceled := make(chan error, 1)

	srv := pluginsdk.New(pluginapi.Identity{ID: pluginID, Version: pluginVer})
	if err := srv.Engine(engineID, pluginsdk.EngineHandler{
		ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *pluginsdk.Host) (pluginapi.EngineModelsResponse, error) {
			return pluginapi.EngineModelsResponse{Models: []pluginapi.EngineModel{{ModelID: "m1", Name: "M1"}}}, nil
		},
		RunTurn: func(ctx context.Context, run pluginsdk.EngineTurnRun) (pluginapi.EngineTurnResult, error) {
			turnStarted <- run.Request.TurnID
			if run.Request.TurnID == "turn-e2e-pause-ok" {
				select {
				case <-releaseOK:
					return pluginapi.EngineTurnResult{StopReason: "done", Text: "survived-hard-pause"}, nil
				case <-ctx.Done():
					return pluginapi.EngineTurnResult{}, ctx.Err()
				}
			}
			// 挂死回合持续发出心跳事件刷新宿主 idleTimer，验证最终是恢复后的 hardTimer 将其终止。
			tk := time.NewTicker(15 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					hangCanceled <- ctx.Err()
					return pluginapi.EngineTurnResult{}, ctx.Err()
				case <-tk.C:
					_ = run.Emit(ctx, pluginapi.EngineTurnEvent{Kind: "text", Text: "."})
				}
			}
		},
	}); err != nil {
		t.Fatalf("register engine failed: %v", err)
	}

	hostToPlugR, hostToPlugW := io.Pipe()
	plugToHostR, plugToHostW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	_ = stderrW.Close()

	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		err := srv.Serve(srvCtx, hostToPlugR, plugToHostW)
		_ = plugToHostW.Close()
		srvDone <- err
	}()

	child := &pipeSDKChild{
		stdinW:  hostToPlugW,
		stdoutR: plugToHostR,
		stderrR: stderrR,
		cancel:  srvCancel,
		done:    srvDone,
	}
	tr := transport.NewHostTransport(child, transport.Callbacks{
		PluginID:              pluginID,
		Generation:            "inst:1",
		EngineTurnIdleTimeout: 45 * time.Millisecond,
		EngineTurnHardTimeout: 90 * time.Millisecond,
	})
	t.Cleanup(func() {
		tr.CloseClean()
		_ = child.Kill()
		<-srvDone
	})

	helloCtx, helloCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer helloCancel()
	if _, err := tr.Hello(helloCtx, pluginapi.HelloRequest{
		PluginID:       pluginID,
		PluginVersion:  pluginVer,
		ManifestSHA256: strings.Repeat("a", 64),
		API:            pluginapi.HostAPIRange,
		Nonce:          "0123456789abcdef0123456789abcdef",
		Concurrency:    2,
	}); err != nil {
		t.Fatalf("HostTransport.Hello failed: %v", err)
	}

	// 1. 宿主带外 HoldEngineTurnActivity（模拟 mcpbridge/submit_plan 人工等待）超过 2.5 倍硬超时：
	//    HostTransport 与真实 pluginsdk.Server 两侧均不得提前超时取消，释放后必须正常收束。
	type turnOutcome struct {
		res pluginapi.EngineTurnResult
		err error
	}
	okCh := make(chan turnOutcome, 1)
	go func() {
		res, err := tr.StartEngineTurn(context.Background(), pluginapi.EngineTurnRequest{
			TurnID: "turn-e2e-pause-ok", SessionID: "s-e2e", EngineID: engineID, Text: "wait for plan approval",
		}, nil)
		okCh <- turnOutcome{res: res, err: err}
	}()

	select {
	case tid := <-turnStarted:
		if tid != "turn-e2e-pause-ok" {
			t.Fatalf("unexpected started turnId %q", tid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn-e2e-pause-ok start")
	}

	releaseHold := tr.HoldEngineTurnActivity("turn-e2e-pause-ok")
	holdTimer := time.NewTimer(240 * time.Millisecond)
	select {
	case out := <-okCh:
		holdTimer.Stop()
		releaseHold()
		t.Fatalf("real HostTransport + pluginsdk.Server terminated during active cap hold: res=%+v err=%v", out.res, out.err)
	case <-holdTimer.C:
	}
	releaseHold()
	close(releaseOK)

	select {
	case out := <-okCh:
		if out.err != nil || out.res.Text != "survived-hard-pause" {
			t.Fatalf("expected clean completion after hold release, got res=%+v err=%v", out.res, out.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn-e2e-pause-ok completion")
	}

	// 2. 释放活跃能力后插件若持续发事件规避 idleTimer 但永不完成，恢复后的 hardTimer 必须超时并驱动插件取消。
	hangErrCh := make(chan error, 1)
	go func() {
		_, err := tr.StartEngineTurn(context.Background(), pluginapi.EngineTurnRequest{
			TurnID: "turn-e2e-expire", SessionID: "s-e2e", EngineID: engineID, Text: "hang after approval",
		}, nil)
		hangErrCh <- err
	}()

	select {
	case tid := <-turnStarted:
		if tid != "turn-e2e-expire" {
			t.Fatalf("unexpected started turnId %q", tid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn-e2e-expire start")
	}

	releaseHold2 := tr.HoldEngineTurnActivity("turn-e2e-expire")
	holdTimer2 := time.NewTimer(150 * time.Millisecond)
	select {
	case err := <-hangErrCh:
		holdTimer2.Stop()
		releaseHold2()
		t.Fatalf("turn-e2e-expire terminated early during active cap hold: %v", err)
	case <-holdTimer2.C:
	}
	releaseHold2()

	select {
	case err := <-hangErrCh:
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeDeadlineExceeded {
			t.Fatalf("expected CodeDeadlineExceeded after resumed hardTimer expires, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resumed hardTimer did not fire for real pluginsdk.Server")
	}

	select {
	case cerr := <-hangCanceled:
		if !errors.Is(cerr, context.Canceled) {
			t.Fatalf("expected plugin RunTurn ctx canceled by host abort, got %v", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("real pluginsdk.Server RunTurn ctx was not canceled after host hardTimer abort")
	}
}
