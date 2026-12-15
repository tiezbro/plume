package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type providerReentryLauncher struct {
	nextPID atomic.Int32
}

func (l *providerReentryLauncher) Available() bool { return true }

func (l *providerReentryLauncher) Launch(_ context.Context, _ VerifiedImage, _ LaunchPolicy) (Child, error) {
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	child := &inProcMockChild{
		pid:    int(210000 + l.nextPID.Add(1)),
		stdinR: stdinR, stdinW: stdinW, stdoutR: stdoutR, stdoutW: stdoutW, stderrR: stderrR, stderrW: stderrW,
		stopCh: make(chan struct{}), doneCh: make(chan struct{}),
	}
	go func() {
		var writeMu sync.Mutex
		writeEnv := func(env pluginapi.Envelope) {
			writeMu.Lock()
			defer writeMu.Unlock()
			_ = pluginapi.WriteFrame(child.stdoutW, env)
		}
		replyOK := func(id string, body any) {
			raw, _ := json.Marshal(body)
			writeEnv(pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: id,
				OK: pluginapi.BoolPtr(true), Body: raw,
			})
		}
		defer func() {
			_ = child.stdinR.Close()
			_ = child.stdoutW.Close()
			_ = child.stderrW.Close()
			close(child.doneCh)
		}()
		br := bufio.NewReaderSize(child.stdinR, 64*1024)
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return
				}
				sel, nerr := pluginapi.Negotiate(req.API, pluginapi.V2_3Range)
				if nerr != nil {
					return
				}
				replyOK(env.ID, pluginapi.HelloResponse{
					PluginID: req.PluginID, PluginVersion: req.PluginVersion, ManifestSHA256: req.ManifestSHA256,
					Selected: sel, Nonce: req.Nonce, Concurrency: req.Concurrency,
				})
			case pluginapi.OpPing:
				replyOK(env.ID, struct{}{})
			case pluginapi.OpShutdown:
				replyOK(env.ID, struct{}{})
				return
			case pluginapi.OpUIMount:
				// 复现真实插件行为：先推送 provider.changed 通知，再回包 ui.mount。
				rawNotify, _ := json.Marshal(pluginapi.ProviderChangedBody{Reason: "settings_updated"})
				writeEnv(pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpProviderChanged,
					Body: rawNotify,
				})
				replyOK(env.ID, struct{}{})
			case pluginapi.OpEngineModels:
				replyOK(env.ID, pluginapi.EngineModelsResponse{
					Models: []pluginapi.EngineModel{{EngineID: "eng-reentry", ModelID: "m-1", Name: "Model One"}},
				})
			}
		}
	}()
	return child, nil
}

// TestProviderChangedCallbackReentryDoesNotDeadlockReadLoop 验证插件发出 provider.changed 后，
// 宿主 OnProviderChanged 回调立刻对同一插件发起 ListEngineModels 不会阻塞 readStdoutLoop 引发自锁。
func TestProviderChangedCallbackReentryDoesNotDeadlockReadLoop(t *testing.T) {
	dir := t.TempDir()
	pluginsDir := filepath.Join(dir, "plugins")
	pub, priv := generateTestKeypair(t)
	installSignedManifestPlugin(t, filepath.Join(pluginsDir, "demo.reentry"), pluginapi.Manifest{
		ID:          "demo.reentry",
		Version:     "1.0.0",
		API:         pluginapi.V2_3Range,
		DisplayName: "Reentry Engine",
		Engines:     []pluginapi.EngineDecl{{ID: "eng-reentry", DisplayName: "Reentry Engine"}},
		UISlots:     []pluginapi.UISlotDecl{{Kind: pluginapi.UISlotNativeSettings, ID: "cfg", Title: "Config"}},
	}, "k1", priv)

	host := New(Config{
		DataDir:     dir,
		PluginsDir:  pluginsDir,
		Launcher:    &providerReentryLauncher{},
		TrustPolicy: TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"demo."}}}},
	})
	defer func() { _ = host.Close(context.Background()) }()

	reloadedCh := make(chan pluginapi.EngineModelsResponse, 1)
	reloadErrCh := make(chan error, 1)
	host.SetProviderChangedCallback(func(pluginID string, _ pluginapi.ProviderChangedBody) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		resp, err := host.ListEngineModels(ctx, pluginID, pluginapi.EngineModelsRequest{})
		if err != nil {
			reloadErrCh <- err
			return
		}
		reloadedCh <- resp
	})

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	mountCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, gen, err := host.MountUI(mountCtx, "demo.reentry", pluginapi.UIMountRequest{
		SurfaceID: "ext:demo.reentry:cfg",
		SlotID:    "cfg",
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil || gen == "" {
		t.Fatalf("MountUI deadlocked or failed: gen=%q err=%v", gen, err)
	}

	select {
	case err := <-reloadErrCh:
		t.Fatalf("re-entrant ListEngineModels inside OnProviderChanged failed: %v", err)
	case resp := <-reloadedCh:
		if len(resp.Models) != 1 || resp.Models[0].ModelID != "m-1" {
			t.Fatalf("unexpected reloaded models: %+v", resp.Models)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for re-entrant ListEngineModels from OnProviderChanged")
	}
}
