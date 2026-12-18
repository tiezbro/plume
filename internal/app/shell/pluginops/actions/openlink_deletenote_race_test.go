package actions

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/engines/pluginsurface"
)

func serveUIRPCPluginStream(
	pluginID, version string,
	onUIRPC func(ctx context.Context, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error),
) func(ctx context.Context, r io.Reader, w io.Writer) error {
	return func(ctx context.Context, r io.Reader, w io.Writer) error {
		br := bufio.NewReader(r)
		var wmu sync.Mutex
		sendResp := func(id string, body any, pErr *pluginapi.Error) {
			env := pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: id}
			if pErr != nil {
				env.OK = pluginapi.BoolPtr(false)
				env.Error = pErr
			} else {
				env.OK = pluginapi.BoolPtr(true)
				if body != nil {
					env.Body, _ = json.Marshal(body)
				}
			}
			raw, err := json.Marshal(env)
			if err != nil {
				return
			}
			raw = append(raw, '\n')
			wmu.Lock()
			_, _ = w.Write(raw)
			wmu.Unlock()
		}
		var wg sync.WaitGroup
		defer wg.Wait()
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return nil
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				var req pluginapi.HelloRequest
				_ = json.Unmarshal(env.Body, &req)
				sendResp(env.ID, pluginapi.HelloResponse{
					PluginID:       pluginID,
					PluginVersion:  version,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       pluginapi.Version{Major: 2, Minor: 2},
					Nonce:          req.Nonce,
					Concurrency:    8,
				}, nil)
			case pluginapi.OpPing:
				sendResp(env.ID, map[string]any{"pong": true}, nil)
			case pluginapi.OpShutdown:
				sendResp(env.ID, map[string]any{"ok": true}, nil)
				return nil
			case pluginapi.OpUIRPC:
				reqEnv := env
				wg.Add(1)
				go func() {
					defer wg.Done()
					var req pluginapi.UIRPCRequest
					_ = json.Unmarshal(reqEnv.Body, &req)
					resp, rpcErr := onUIRPC(ctx, req)
					if rpcErr != nil {
						sendResp(reqEnv.ID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, rpcErr.Error()))
						return
					}
					sendResp(reqEnv.ID, resp, nil)
				}()
			default:
				sendResp(env.ID, map[string]any{}, nil)
			}
		}
	}
}

func TestOpenURLDoesNotDeadlockWhenLinkOpenerCallsMainThread(t *testing.T) {
	dataDir := t.TempDir()
	app, rt, _ := newTestAppWithSerialUI(t, dataDir)
	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	var mainThreadCallbackOK atomic.Bool
	var fallbackCalled atomic.Bool
	app.OpenExternalURL = func(string) error {
		fallbackCalled.Store(true)
		return nil
	}

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "plume.browser-link-probe",
		DisplayName:     "Browser Link Probe",
		Version:         "1.0.0",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		UISlots: []pluginapi.UISlotDecl{{
			Kind:  pluginapi.UISlotLinkOpener,
			ID:    "browser-link-opener",
			Title: "Browser",
		}},
	}
	onUIRPC := func(ctx context.Context, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		if req.Method != "link.open" {
			return pluginapi.UIRPCResponse{}, nil
		}
		// 模拟内置浏览器 win.NewWebView -> MyGo.onMain 同步等待 UI 主线程。
		ok := rt.CallUI(ctx, func() {
			mainThreadCallbackOK.Store(true)
		})
		if !ok {
			return pluginapi.UIRPCResponse{}, context.DeadlineExceeded
		}
		raw, _ := json.Marshal(map[string]any{"handled": true})
		return pluginapi.UIRPCResponse{Result: raw}, nil
	}
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: serveUIRPCPluginStream(manifest.ID, manifest.Version, onUIRPC),
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}
	if err := pluginRT.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync: %v", err)
	}

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)
	adapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{{
				PluginID:    manifest.ID,
				DisplayName: manifest.DisplayName,
				Slot:        manifest.UISlots[0],
			}}
		},
		CatalogVersionFn: func() uint64 { return 1 },
	})
	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		ExtUI:       func() *pluginui.ExternalUIAdapter { return adapter },
	})
	defer h.Close()

	clickDone := make(chan error, 1)
	rt.PostUI(func() {
		clickDone <- h.OpenURL("https://example.com/docs", "s1", false)
	})
	select {
	case err := <-clickDone:
		if err != nil {
			t.Fatalf("OpenURL returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UI click callback hung")
	}

	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) && !mainThreadCallbackOK.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !mainThreadCallbackOK.Load() {
		t.Fatalf("link.open blocked UI thread and timed out waiting for main thread callback (fallbackCalled=%v)", fallbackCalled.Load())
	}
	if fallbackCalled.Load() {
		t.Fatal("expected browser plugin to handle link without triggering external browser fallback")
	}
}

func TestDeleteNoteProbeDoesNotRaceWithUIPluginSurfacePublish(t *testing.T) {
	surfState := pluginsurface.NewState(nil)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)
	adapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager:  mgr,
		Surfaces: surfState,
	})
	h := New(Deps{
		ExtUI: func() *pluginui.ExternalUIAdapter { return adapter },
	})
	defer h.Close()

	// 主线程截取不可变快照并把纯 RPC 探测交由后台协程，验证与主线程高频发布 SetSurfaces 并行时 0 竞态。
	_, _, probeRPC := h.PrepareDeleteWarning("s1")
	if probeRPC == nil {
		t.Fatal("expected non-nil background RPC probe when no native delete_note surface exists")
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 200 {
			if i%2 == 0 {
				surfState.SetSurfaces([]pluginsurface.Surface{{
					Owner: "p1",
					Document: uischema.Document{
						ID:    "del-note",
						Slot:  uischema.SlotDeleteNote,
						Title: "Note",
					},
				}})
			} else {
				surfState.SetSurfaces(nil)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			_, _ = probeRPC()
		}
	}()
	wg.Wait()
}
