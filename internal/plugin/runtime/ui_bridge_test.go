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
