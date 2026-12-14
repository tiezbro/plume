// shutdown_race_test.go 回归验证 Serve 并发停机（ctx 取消）与高频入站请求、通知、OnStarted 及引擎取消同时发生时无 WaitGroup 数据竞争与 panic。
package pluginsdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func buildHelloFrame(id, version string) []byte {
	body, _ := json.Marshal(pluginapi.HelloRequest{
		PluginID:       id,
		PluginVersion:  version,
		ManifestSHA256: testManifestSHA,
		API:            pluginapi.V2_2Range,
		Nonce:          testNonce,
		Concurrency:    4,
	})
	var buf bytes.Buffer
	_ = pluginapi.WriteFrame(&buf, pluginapi.Envelope{
		V:         pluginapi.ProtocolVersion,
		Kind:      pluginapi.KindRequest,
		ID:        "h:1",
		Op:        pluginapi.OpHello,
		TimeoutMs: 5000,
		Body:      body,
	})
	return buf.Bytes()
}

func TestServeConcurrentShutdownWithInboundTraffic(t *testing.T) {
	const rounds = 40
	const burstPerRound = 80

	// 预先编码一批请求与通知帧，使 runReadLoop 在停机窗口内能全速连续派发。
	var burst bytes.Buffer
	reqSeq := 2
	for i := 0; i < burstPerRound; i++ {
		_ = pluginapi.WriteFrame(&burst, pluginapi.Envelope{
			V:         pluginapi.ProtocolVersion,
			Kind:      pluginapi.KindRequest,
			ID:        fmt.Sprintf("h:%d", reqSeq),
			Op:        pluginapi.OpUIRPC,
			TimeoutMs: 5000,
			Body:      json.RawMessage(`{"surfaceId":"s1","method":"ping"}`),
		})
		reqSeq++
		_ = pluginapi.WriteFrame(&burst, pluginapi.Envelope{
			V:    pluginapi.ProtocolVersion,
			Kind: pluginapi.KindNotify,
			Op:   pluginapi.OpSessionEvent,
			Body: json.RawMessage(`{"event":"turn.started","sessionId":"sess-race"}`),
		})
		_ = pluginapi.WriteFrame(&burst, pluginapi.Envelope{
			V:    pluginapi.ProtocolVersion,
			Kind: pluginapi.KindNotify,
			Op:   pluginapi.OpStateSync,
			Body: json.RawMessage(`{"scope":"store","revision":1,"data":{"k":"v"}}`),
		})
		_ = pluginapi.WriteFrame(&burst, pluginapi.Envelope{
			V:    pluginapi.ProtocolVersion,
			Kind: pluginapi.KindNotify,
			Op:   pluginapi.OpEngineTurnCancel,
			Body: json.RawMessage(`{"turnId":"turn-race","sessionId":"sess-race"}`),
		})
	}
	helloBytes := buildHelloFrame("fixture.shutdown.race", "2.0.0")
	burstBytes := burst.Bytes()

	for round := 0; round < rounds; round++ {
		srv := NewV2(pluginapi.Identity{ID: "fixture.shutdown.race", Version: "2.0.0"})
		var triggered atomic.Bool
		firstHit := make(chan struct{})
		signalHit := func() {
			if triggered.CompareAndSwap(false, true) {
				close(firstHit)
			}
		}

		mustNoErr(t, srv.OnStarted(func(_ context.Context, _ *Host) {}))
		mustNoErr(t, srv.OnUIRPC(func(_ context.Context, _ pluginapi.UIRPCRequest, _ *Host) (pluginapi.UIRPCResponse, error) {
			signalHit()
			return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
		}))
		mustNoErr(t, srv.OnSessionEvent(func(_ context.Context, _ pluginapi.SessionEventBody) error {
			signalHit()
			return nil
		}))
		mustNoErr(t, srv.OnStateSync(func(_ context.Context, _ pluginapi.StateSyncBody) error {
			signalHit()
			return nil
		}))
		mustNoErr(t, srv.Engine("race-eng", EngineHandler{
			ListModels: func(_ context.Context, _ pluginapi.EngineModelsRequest, _ *Host) (pluginapi.EngineModelsResponse, error) {
				return pluginapi.EngineModelsResponse{}, nil
			},
			RunTurn: func(_ context.Context, _ EngineTurnRun) (pluginapi.EngineTurnResult, error) {
				return pluginapi.EngineTurnResult{}, nil
			},
			CancelTurn: func(_ context.Context, _ pluginapi.EngineTurnCancelBody, _ *Host) error {
				signalHit()
				return nil
			},
		}))

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())

		serveDone := make(chan error, 1)
		go func() {
			err := srv.Serve(ctx, inR, outW)
			_ = outW.Close()
			serveDone <- err
		}()

		var auxWG sync.WaitGroup
		auxWG.Add(1)
		go func() {
			defer auxWG.Done()
			if _, err := inW.Write(helloBytes); err != nil {
				return
			}
			_, _ = inW.Write(burstBytes)
		}()

		br := bufio.NewReader(outR)
		resp, err := pluginapi.ReadFrame(br)
		if err != nil || resp.ID != "h:1" || resp.OK == nil || !*resp.OK {
			cancel()
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
			t.Fatalf("round %d hello failed: resp=%+v err=%v", round, resp, err)
		}

		// 在持续排空输出流的同时，一旦首个入站帧触发处理立即并发取消 Serve，直接撞击 businessWG 竞态窗口。
		auxWG.Add(1)
		go func() {
			defer auxWG.Done()
			_, _ = io.Copy(io.Discard, br)
		}()

		select {
		case <-firstHit:
		case <-time.After(3 * time.Second):
			cancel()
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
			t.Fatalf("round %d timed out waiting for inbound traffic", round)
		}
		cancel()

		select {
		case <-serveDone:
		case <-time.After(3 * time.Second):
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
			t.Fatalf("round %d Serve did not exit after cancel", round)
		}
		_ = inW.Close()
		_ = inR.Close()
		_ = outR.Close()
		auxWG.Wait()
	}
}

func TestServeConcurrentShutdownDuringOnStarted(t *testing.T) {
	const rounds = 60
	helloBytes := buildHelloFrame("fixture.started.race", "2.0.0")

	for round := 0; round < rounds; round++ {
		srv := NewV2(pluginapi.Identity{ID: "fixture.started.race", Version: "2.0.0"})
		mustNoErr(t, srv.OnStarted(func(_ context.Context, _ *Host) {}))

		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())

		serveDone := make(chan error, 1)
		go func() {
			err := srv.Serve(ctx, inR, outW)
			_ = outW.Close()
			serveDone <- err
		}()

		var writeWG sync.WaitGroup
		writeWG.Add(1)
		go func() {
			defer writeWG.Done()
			_, _ = inW.Write(helloBytes)
		}()

		br := bufio.NewReader(outR)
		resp, err := pluginapi.ReadFrame(br)
		if err != nil || resp.ID != "h:1" || resp.OK == nil || !*resp.OK {
			cancel()
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
			t.Fatalf("round %d hello failed: resp=%+v err=%v", round, resp, err)
		}
		// 刚收到 hello 响应立刻取消，精准撞击 handleHello 发送 OK 与派生 onStarted 协程之间的竞态窗口。
		cancel()

		select {
		case <-serveDone:
		case <-time.After(3 * time.Second):
			_ = inW.Close()
			_ = inR.Close()
			_ = outR.Close()
			t.Fatalf("round %d Serve did not exit after cancel", round)
		}
		_ = inW.Close()
		_ = inR.Close()
		_ = outR.Close()
		writeWG.Wait()
	}
}
