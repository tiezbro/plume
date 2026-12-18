// ui_bridge_test.go 验证外部插件目录 Generation 透传、ToolLine 规则同步/清理、HostAction 桥接校验、供应商变更回调与观察事件投递。
package pluginruntime

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/ui/engines/pluginsurface"
)

func writeSignedPluginWithSlots(t *testing.T, dir, id string, slots []pluginapi.UISlotDecl, priv ed25519.PrivateKey) {
	t.Helper()
	target := pluginhost.CurrentPlatform()
	artPath := "bin/" + target + "/plugin"
	if strings.HasPrefix(target, "windows-") {
		artPath += ".exe"
	}
	binBytes := []byte("stub-binary-" + id)
	sum := sha256.Sum256(binBytes)
	fullArt := filepath.Join(dir, filepath.FromSlash(artPath))
	if err := os.MkdirAll(filepath.Dir(fullArt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullArt, binBytes, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id,
		Version:         "1.0.0",
		DisplayName:     "ToolLine Ext",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Artifacts: map[string]pluginapi.Artifact{
			target: {Path: artPath, SHA256: hex.EncodeToString(sum[:])},
		},
		UISlots: slots,
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sig, err := pluginhost.SignManifest(raw, "k1", priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.sig"), sig, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUIBridgeToolLineSyncAndGeneration(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedPluginWithSlots(t, filepath.Join(pluginsDir, "vendor.jira"), "vendor.jira", []pluginapi.UISlotDecl{
		{
			Kind:     pluginapi.UISlotToolLine,
			ID:       "jira-issue-line",
			ToolLine: json.RawMessage(`{"tool":"jira_query","verb":"Query issue","verbByLang":{"zh":"查询工单"},"targetExpr":"args.key"}`),
		},
		{
			Kind:  pluginapi.UISlotToolLine,
			ID:    "jira-sync-line",
			Title: "同步看板",
			Tools: []string{"jira_sync"},
		},
	}, priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	snap := rt.CatalogSnapshot()
	if len(snap) != 1 || snap[0].Generation == "" {
		t.Fatalf("expected CatalogSnapshot to carry non-empty Generation, got %+v", snap)
	}

	st := pluginsurface.NewState(nil)
	rt.AttachToolLineRules(st.SetToolLineRules)

	got, ok := st.EvalToolLineFor("jira_query", "zh-Hans", map[string]any{"key": "PLM-7"}, nil)
	if !ok || got.Verb != "查询工单" || got.Target != "PLM-7" {
		t.Fatalf("expected explicit toolLine rule synced immediately, got %+v ok=%v", got, ok)
	}
	gotSynth, ok := st.EvalToolLineFor("jira_sync", "zh", nil, nil)
	if !ok || gotSynth.Verb != "同步看板" {
		t.Fatalf("expected synthesized toolLine rule synced, got %+v ok=%v", gotSynth, ok)
	}

	if err := rt.SetPluginEnabled(context.Background(), "vendor.jira", false); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if _, ok := st.EvalToolLineFor("jira_query", "zh", nil, nil); ok {
		t.Fatal("disabled plugin tool_line rules must be cleared")
	}

	if err := rt.SetPluginEnabled(context.Background(), "vendor.jira", true); err != nil {
		t.Fatalf("re-enable failed: %v", err)
	}
	if _, ok := st.EvalToolLineFor("jira_query", "zh", nil, nil); !ok {
		t.Fatal("re-enabled plugin tool_line rules must be restored")
	}
}

func TestDecodeHostActionRequestAndBridgeCallbacks(t *testing.T) {
	// 1. SDK 形态（Payload 为完整 uischema.HostAction JSON）。
	sdkRaw, err := json.Marshal(uischema.HostAction{
		Kind:         uischema.HostActionOpenExternal,
		Target:       "https://example.com",
		GestureToken: "tok-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	act, err := decodeHostActionRequest(pluginapi.UIHostActionRequest{
		Action:       "openExternal",
		GestureToken: "tok-1",
		Payload:      sdkRaw,
	})
	if err != nil || act.Kind != uischema.HostActionOpenExternal || act.Target != "https://example.com" {
		t.Fatalf("unexpected decoded SDK host action: %+v err=%v", act, err)
	}

	// 2. 扁平载荷形态。
	flat, err := decodeHostActionRequest(pluginapi.UIHostActionRequest{
		Action:  "notify",
		Payload: json.RawMessage(`{"text":"hello"}`),
	})
	if err != nil || flat.Kind != uischema.HostActionNotify || flat.Payload["text"] != "hello" {
		t.Fatalf("unexpected decoded flat host action: %+v err=%v", flat, err)
	}

	// 3. 敏感动作缺手势令牌拒绝。
	_, err = decodeHostActionRequest(pluginapi.UIHostActionRequest{
		Action:  "openExternal",
		Payload: json.RawMessage(`{"target":"https://example.com"}`),
	})
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected permission_denied for missing gestureToken, got %v", err)
	}

	// 4. 损坏载荷拒绝。
	_, err = decodeHostActionRequest(pluginapi.UIHostActionRequest{
		Action:  "notify",
		Payload: json.RawMessage(`{invalid`),
	})
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
		t.Fatalf("expected invalid_argument for invalid JSON, got %v", err)
	}

	// 5. SetProvidersChangedCallback 与 PublishObservationEvent 零 panic 安全行为。
	rt := NewWithConfig(pluginhost.Config{DataDir: t.TempDir(), Launcher: noopAvailableLauncher{}}, nil)
	defer rt.Close(context.Background())

	var changed []string
	rt.SetProvidersChangedCallback(func(pluginID string) {
		changed = append(changed, pluginID)
	})
	rt.notifyProvidersChanged("vendor.llm")
	if len(changed) != 1 || changed[0] != "vendor.llm" {
		t.Fatalf("expected provider changed callback fired, got %v", changed)
	}

	rt.PublishObservationEvent("", "s1", "ignored", false)
	rt.PublishObservationEvent("message.appended", "", "ignored", false)
	rt.PublishObservationEvent("message.appended", "s1", "hello", false)
	rt.PublishObservationEvent("typing", "s1", "draft-text", true)
}

func makeInProcObsStream(events chan<- pluginapi.SessionEventBody, started *atomic.Int32) func(context.Context, io.Reader, io.Writer) error {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		if started != nil {
			started.Add(1)
		}
		okTrue := true
		br := bufio.NewReader(in)
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return err
			}
			switch env.Op {
			case pluginapi.OpHello:
				req, err := pluginapi.DecodeHelloRequest(env.Body)
				if err != nil {
					return err
				}
				resp, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID:       req.PluginID,
					PluginVersion:  req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       pluginapi.Version{Major: 2, Minor: 0},
					Nonce:          req.Nonce,
					Concurrency:    req.Concurrency,
				})
				if err := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: resp,
				}); err != nil {
					return err
				}
			case pluginapi.OpPing:
				if err := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				}); err != nil {
					return err
				}
			case pluginapi.OpShutdown:
				_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				})
				return nil
			case pluginapi.OpSessionEvent:
				var body pluginapi.SessionEventBody
				if err := json.Unmarshal(env.Body, &body); err == nil && events != nil {
					events <- body
				}
			}
		}
	}
}

func TestPublishAndEmitObservationPayloadIsolationAndNoColdStart(t *testing.T) {
	rt := NewWithConfig(pluginhost.Config{DataDir: t.TempDir(), Launcher: noopAvailableLauncher{}}, nil)
	defer rt.Close(context.Background())

	evA := make(chan pluginapi.SessionEventBody, 8)
	evB := make(chan pluginapi.SessionEventBody, 8)
	evIdle := make(chan pluginapi.SessionEventBody, 8)
	evNoObs := make(chan pluginapi.SessionEventBody, 8)
	var idleStarts atomic.Int32

	register := func(id string, mode pluginapi.ActivationMode, obs pluginapi.StewardObserveScope, ch chan pluginapi.SessionEventBody, starts *atomic.Int32) {
		t.Helper()
		m := pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              id,
			Version:         "1.0.0",
			DisplayName:     id,
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: mode},
			Observe:         obs,
		}
		if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
			Manifest:  m,
			RunStream: makeInProcObsStream(ch, starts),
		}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}

	register("plume.obs-a", pluginapi.ActivationOnStartup, pluginapi.StewardObserveAll, evA, nil)
	register("plume.obs-b", pluginapi.ActivationOnStartup, pluginapi.StewardObserveAll, evB, nil)
	register("plume.obs-idle", pluginapi.ActivationOnDemand, pluginapi.StewardObserveAll, evIdle, &idleStarts)
	register("plume.no-obs", pluginapi.ActivationOnStartup, "", evNoObs, nil)

	// 等待常驻观察插件进入 PhaseReady。
	deadline := time.Now().Add(3 * time.Second)
	var readyGen map[string]uint64
	for time.Now().Before(deadline) {
		next, _ := rt.DiffReadyObservers(nil)
		if next["plume.obs-a"] > 0 && next["plume.obs-b"] > 0 {
			readyGen = next
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(readyGen) != 2 || readyGen["plume.obs-a"] == 0 || readyGen["plume.obs-b"] == 0 {
		t.Fatalf("expected only ready observe=all plugins in DiffReadyObservers, got %+v", readyGen)
	}
	// 再次调用 DiffReadyObservers 不得重复报告已就绪插件。
	if _, newly := rt.DiffReadyObservers(readyGen); len(newly) != 0 {
		t.Fatalf("expected no newly ready observers when unchanged, got %v", newly)
	}

	// 1. PublishObservationPayload 广播结构化 JSON 给全部就绪 observe="all" 插件，绝不冷启 idle，也不发给 no-obs。
	rt.PublishObservationPayload("session.status", "s-1", SessionStatusSnapshot{
		Running:      true,
		WaitingCount: 2,
		Active:       true,
		StartedAtMs:  1700000001000,
		ObservedAtMs: 1700000002000,
	})
	for name, ch := range map[string]chan pluginapi.SessionEventBody{"obs-a": evA, "obs-b": evB} {
		select {
		case got := <-ch:
			var snap SessionStatusSnapshot
			if got.Event != "session.status" || got.SessionID != "s-1" || json.Unmarshal(got.Payload, &snap) != nil {
				t.Fatalf("%s received malformed event: %+v", name, got)
			}
			if !snap.Running || snap.WaitingCount != 2 || !snap.Active || snap.StartedAtMs != 1700000001000 {
				t.Fatalf("%s unexpected snapshot: %+v", name, snap)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for PublishObservationPayload on %s", name)
		}
	}

	// 2. EmitObservationPayloadTo 仅定向发给 plume.obs-a，不得广播给 plume.obs-b 或冷启 plume.obs-idle。
	rt.EmitObservationPayloadTo("plume.obs-a", "session.status", "s-init", SessionStatusSnapshot{
		Done:         true,
		FinishedAtMs: 1700000005000,
		ObservedAtMs: 1700000006000,
	})
	rt.EmitObservationPayloadTo("plume.obs-idle", "session.status", "s-init", SessionStatusSnapshot{Done: true})
	rt.EmitObservationPayloadTo("plume.no-obs", "session.status", "s-init", SessionStatusSnapshot{Done: true})

	select {
	case got := <-evA:
		var snap SessionStatusSnapshot
		if got.Event != "session.status" || got.SessionID != "s-init" || json.Unmarshal(got.Payload, &snap) != nil || !snap.Done {
			t.Fatalf("obs-a received unexpected directed snapshot: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for directed EmitObservationPayloadTo on obs-a")
	}

	select {
	case leak := <-evB:
		t.Fatalf("EmitObservationPayloadTo(obs-a) must not broadcast to obs-b, got %+v", leak)
	case leak := <-evIdle:
		t.Fatalf("idle plugin must not receive event, got %+v", leak)
	case leak := <-evNoObs:
		t.Fatalf("non-observer plugin must not receive event, got %+v", leak)
	case <-time.After(80 * time.Millisecond):
	}
	if idleStarts.Load() != 0 {
		t.Fatalf("observation delivery must never cold-start idle plugin, starts=%d", idleStarts.Load())
	}
}

func makeInProcHostActionStream(sendReqs <-chan pluginapi.UIHostActionRequest, results chan<- error) func(context.Context, io.Reader, io.Writer) error {
	return func(ctx context.Context, in io.Reader, out io.Writer) error {
		okTrue := true
		br := bufio.NewReader(in)
		var outMu = make(chan struct{}, 1)
		outMu <- struct{}{}
		writeEnv := func(env pluginapi.Envelope) error {
			<-outMu
			err := pluginapi.WriteFrame(out, env)
			outMu <- struct{}{}
			return err
		}
		pending := make(chan error, 1)
		go func() {
			var seq int
			for {
				select {
				case <-ctx.Done():
					return
				case req, ok := <-sendReqs:
					if !ok {
						return
					}
					seq++
					body, _ := json.Marshal(req)
					if err := writeEnv(pluginapi.Envelope{
						V:         pluginapi.ProtocolVersion,
						ID:        fmt.Sprintf("p:%d", seq),
						Kind:      pluginapi.KindRequest,
						Op:        pluginapi.OpUIHostAction,
						TimeoutMs: 2000,
						Body:      body,
					}); err != nil {
						results <- err
						return
					}
					select {
					case err := <-pending:
						results <- err
					case <-ctx.Done():
						return
					}
				}
			}
		}()
		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				return err
			}
			switch env.Kind {
			case pluginapi.KindResponse:
				if env.OK != nil && *env.OK {
					pending <- nil
				} else if env.Error != nil {
					pending <- env.Error
				} else {
					pending <- errors.New("host action rejected")
				}
			case pluginapi.KindRequest:
				switch env.Op {
				case pluginapi.OpHello:
					req, err := pluginapi.DecodeHelloRequest(env.Body)
					if err != nil {
						return err
					}
					resp, _ := json.Marshal(pluginapi.HelloResponse{
						PluginID: req.PluginID, PluginVersion: req.PluginVersion, ManifestSHA256: req.ManifestSHA256,
						Selected: pluginapi.Version{Major: 2, Minor: 0}, Nonce: req.Nonce, Concurrency: req.Concurrency,
					})
					if err := writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: resp}); err != nil {
						return err
					}
				case pluginapi.OpUIMount, pluginapi.OpUIUnmount, pluginapi.OpPing:
					if err := writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`)}); err != nil {
						return err
					}
				case pluginapi.OpShutdown:
					_ = writeEnv(pluginapi.Envelope{V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`)})
					return nil
				}
			}
		}
	}
}

func TestHostActionSendAllowedSlotRestrictionAndInstanceGeneration(t *testing.T) {
	rt := NewWithConfig(pluginhost.Config{DataDir: t.TempDir(), Launcher: noopAvailableLauncher{}}, nil)
	defer rt.Close(context.Background())

	sendReqs := make(chan pluginapi.UIHostActionRequest, 1)
	results := make(chan error, 1)
	const pid = "plume.send-guard"
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              pid,
			Version:         "1.0.0",
			DisplayName:     "Send Guard",
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Capabilities:    []pluginapi.CapabilityGrant{{Name: pluginapi.CapUIHostAction}},
			UISlots: []pluginapi.UISlotDecl{
				{Kind: pluginapi.UISlotPanel, ID: "side-panel"},
				{Kind: pluginapi.UISlotPage, ID: "main-page"},
				{Kind: pluginapi.UISlotSessionMenuItem, ID: "menu-item"},
				{Kind: pluginapi.UISlotQuoteAction, ID: "quote-act"},
				{Kind: pluginapi.UISlotToolCard, ID: "card-tool", Tools: []string{"t1"}},
				{Kind: pluginapi.UISlotRequestCard, ID: "card-req", Tools: []string{"t1"}},
				{Kind: pluginapi.UISlotConversationCard, ID: "card-conv"},
				{Kind: pluginapi.UISlotAgentDelivery, ID: "card-deliv"},
			},
		},
		RunStream: makeInProcHostActionStream(sendReqs, results),
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}

	var bridgeCalls atomic.Int32
	rt.SetHostActionGestureVerifier(func(pluginID, generation, surfaceID, actionID, targetID, token string) bool {
		return pluginID == pid && generation != "" && token == "valid-tok" && actionID == string(uischema.HostActionSend)
	})
	rt.SetHostActionBridge(func(_ context.Context, _ string, _ uischema.HostAction) (json.RawMessage, error) {
		bridgeCalls.Add(1)
		return json.RawMessage(`{"ok":true}`), nil
	})

	// 经 MountUI 触发就绪并登记动态自定义 SurfaceID 的挂载槽位类型。
	_, mountedGen, err := rt.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: "mounted-custom-card", SlotID: "card-tool", Kind: pluginapi.UISlotToolCard, MountSeq: 1,
	})
	if err != nil || mountedGen == "" {
		t.Fatalf("MountUI card failed: gen=%q err=%v", mountedGen, err)
	}
	if _, _, err := rt.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: "mounted-custom-panel", SlotID: "side-panel", Kind: pluginapi.UISlotPanel, MountSeq: 2,
	}); err != nil {
		t.Fatalf("MountUI panel failed: %v", err)
	}

	// 验证 Runtime.InstanceGeneration 返回活跃运行实例代际，不存在插件返回 ("", false)。
	if gotGen, alive := rt.InstanceGeneration(pid); !alive || gotGen != mountedGen {
		t.Fatalf("InstanceGeneration(%q) = (%q, %v), want (%q, true)", pid, gotGen, alive, mountedGen)
	}
	if gotGen, alive := rt.InstanceGeneration("plume.nonexistent"); alive || gotGen != "" {
		t.Fatalf("InstanceGeneration unknown plugin = (%q, %v), want (\"\", false)", gotGen, alive)
	}

	sendAction := func(surfaceID string) error {
		t.Helper()
		sendReqs <- pluginapi.UIHostActionRequest{
			Action:       string(uischema.HostActionSend),
			SurfaceID:    surfaceID,
			SessionID:    "sess-1",
			GestureToken: "valid-tok",
			Payload:      json.RawMessage(`{"text":"hello"}`),
		}
		select {
		case err := <-results:
			return err
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for host action response on surface %q", surfaceID)
			return nil
		}
	}

	// 面板、独立页、静态菜单、划选槽、空表面、未声明表面及跨插件表面发起 send 一律拒绝。
	deniedSurfaces := []string{
		"",
		"ext:" + pid + ":side-panel",
		"ext:" + pid + ":side-panel:1",
		"mounted-custom-panel",
		"ext:" + pid + ":main-page",
		"menu-item",
		"quote-act",
		"ext:" + pid + ":unknown-slot",
		"ext:other.plugin:card-tool:c1",
	}
	for _, sid := range deniedSurfaces {
		err := sendAction(sid)
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("send from disallowed surface %q must return permission_denied, got %v", sid, err)
		}
	}
	if bridgeCalls.Load() != 0 {
		t.Fatalf("disallowed send must never reach host bridge, calls=%d", bridgeCalls.Load())
	}

	// 顶层对话/请求类卡片槽位（含已 MountUI 登记与清单 UISlots 匹配）携带有效手势应放行。
	allowedSurfaces := []string{
		"mounted-custom-card",
		"ext:" + pid + ":card-tool:call-1",
		"ext:" + pid + ":card-req:req-1",
		"ext:" + pid + ":card-conv:c1",
		"ext:" + pid + ":card-deliv:sess-1:1",
	}
	for _, sid := range allowedSurfaces {
		if err := sendAction(sid); err != nil {
			t.Fatalf("send from allowed card surface %q unexpectedly failed: %v", sid, err)
		}
	}
	if int(bridgeCalls.Load()) != len(allowedSurfaces) {
		t.Fatalf("expected %d allowed bridge calls, got %d", len(allowedSurfaces), bridgeCalls.Load())
	}
}

func TestSyncSubsystemsDispatchesManifestRulesOutsideSyncMu(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	writeSignedPluginWithSlots(t, filepath.Join(pluginsDir, "vendor.rules"), "vendor.rules", []pluginapi.UISlotDecl{
		{
			Kind:     pluginapi.UISlotToolLine,
			ID:       "ok-line",
			ToolLine: json.RawMessage(`{"tool":"demo_tool","verb":"Run demo"}`),
		},
		{
			Kind:     pluginapi.UISlotToolLine,
			ID:       "bad-line",
			ToolLine: json.RawMessage(`{"tool":""}`),
		},
		{
			Kind: pluginapi.UISlotSkin,
			ID:   "ok-skin",
			Skin: json.RawMessage(`{"id":"demo-skin","name":"Demo","light":{"bg":"#FFFFFF","fg":"#111111"}}`),
		},
		{
			Kind: pluginapi.UISlotSkin,
			ID:   "bad-skin",
			Skin: json.RawMessage(`{"id":""}`),
		},
		{
			Kind:           pluginapi.UISlotReplyTransform,
			ID:             "ok-rt",
			ReplyTransform: json.RawMessage(`{"id":"ok_rt","match":"foo","replace":"bar"}`),
		},
		{
			Kind:           pluginapi.UISlotReplyTransform,
			ID:             "bad-rt",
			ReplyTransform: json.RawMessage(`{"id":"bad_rt","match":"["}`),
		},
	}, priv)

	rt := NewWithConfig(pluginhost.Config{
		DataDir:  dataDir,
		Launcher: noopAvailableLauncher{},
		TrustPolicy: pluginhost.TrustPolicy{
			Keys: []pluginhost.TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	}, nil)
	defer rt.Close(context.Background())

	var toolCalls, skinCalls, replyCalls, errCalls atomic.Int32
	assertSyncMuUnlocked := func(stage string) {
		if !rt.syncMu.TryLock() {
			t.Fatalf("%s must be invoked after releasing syncMu", stage)
		}
		rt.syncMu.Unlock()
	}

	rt.SetErrorCallback(func(err error) {
		assertSyncMuUnlocked("onError:" + err.Error())
		errCalls.Add(1)
	})
	rt.AttachToolLineRules(func(_ string, _ []uischema.ToolLineRule) {
		assertSyncMuUnlocked("toolLineSetter")
		toolCalls.Add(1)
	})
	rt.AttachSkinManifests(func(_ string, _ []uischema.SkinManifest) {
		assertSyncMuUnlocked("skinSetter")
		skinCalls.Add(1)
	})
	rt.AttachReplyTransformRules(func(_ string, _ []uischema.ReplyTransformRule) {
		assertSyncMuUnlocked("replyTransformSetter")
		replyCalls.Add(1)
	})

	if _, err := rt.Host().Refresh(context.Background()); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if toolCalls.Load() == 0 || skinCalls.Load() == 0 || replyCalls.Load() == 0 || errCalls.Load() < 3 {
		t.Fatalf("expected callbacks and decode errors during refresh, got tool=%d skin=%d reply=%d err=%d",
			toolCalls.Load(), skinCalls.Load(), replyCalls.Load(), errCalls.Load())
	}

	// 停用插件时清空规则归属的回调同样不得在 syncMu 内执行。
	if err := rt.SetPluginEnabled(context.Background(), "vendor.rules", false); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
}
