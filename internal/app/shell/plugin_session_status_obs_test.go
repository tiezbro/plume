// plugin_session_status_obs_test.go 验证待审批与会话状态观察事件推送、结构化回合生命周期载荷、
// observe="all" 插件进入 PhaseReady 的定向初态补发，以及 session_mark 快照更新对侧栏信号的即时驱动。
package shell

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
)

func makeShellObserverStream(
	events chan<- pluginapi.SessionEventBody,
	publishCh <-chan uischema.Document,
	starts *atomic.Int32,
) func(context.Context, io.Reader, io.Writer) error {
	return func(_ context.Context, in io.Reader, out io.Writer) error {
		if starts != nil {
			starts.Add(1)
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
				req, derr := pluginapi.DecodeHelloRequest(env.Body)
				if derr != nil {
					return derr
				}
				resp, _ := json.Marshal(pluginapi.HelloResponse{
					PluginID:       req.PluginID,
					PluginVersion:  req.PluginVersion,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       pluginapi.Version{Major: 2, Minor: 0},
					Nonce:          req.Nonce,
					Concurrency:    req.Concurrency,
				})
				if werr := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: resp,
				}); werr != nil {
					return werr
				}
				if publishCh != nil {
					select {
					case doc := <-publishCh:
						docRaw, _ := json.Marshal(doc)
						pubRaw, _ := json.Marshal(pluginapi.UIPublishBody{
							SurfaceID: "session:sess-mark:row",
							SlotID:    string(pluginapi.UISlotSessionMark),
							Revision:  1,
							Document:  docRaw,
						})
						_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
							V: pluginapi.ProtocolVersion, Kind: pluginapi.KindNotify, Op: pluginapi.OpUIPublish, Body: pubRaw,
						})
					default:
					}
				}
			case pluginapi.OpPing:
				if werr := pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				}); werr != nil {
					return werr
				}
			case pluginapi.OpShutdown:
				_ = pluginapi.WriteFrame(out, pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, ID: env.ID, Kind: pluginapi.KindResponse, OK: &okTrue, Body: json.RawMessage(`{}`),
				})
				return nil
			case pluginapi.OpSessionEvent:
				var body pluginapi.SessionEventBody
				if json.Unmarshal(env.Body, &body) == nil && events != nil {
					events <- body
				}
			}
		}
	}
}

func registerShellObserverPlugin(
	t *testing.T,
	rt *pluginruntime.Runtime,
	id string,
	mode pluginapi.ActivationMode,
	obs pluginapi.StewardObserveScope,
	ch chan pluginapi.SessionEventBody,
	publishCh chan uischema.Document,
	starts *atomic.Int32,
) {
	t.Helper()
	var caps []pluginapi.CapabilityGrant
	if obs == pluginapi.StewardObserveAll {
		caps = append(caps, pluginapi.CapabilityGrant{Name: pluginapi.CapSessionObserveAll})
	}
	if publishCh != nil {
		caps = append(caps, pluginapi.CapabilityGrant{Name: pluginapi.CapUIPublish})
	}
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              id,
			Version:         "1.0.0",
			DisplayName:     id,
			API:             pluginapi.V2_0Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: mode},
			Observe:         obs,
			Capabilities:    caps,
		},
		RunStream: makeShellObserverStream(ch, publishCh, starts),
	}); err != nil {
		t.Fatalf("register observer plugin %s: %v", id, err)
	}
}

func drainDispatches(updates <-chan func()) {
	for {
		select {
		case fn := <-updates:
			if fn != nil {
				fn()
			}
		default:
			return
		}
	}
}

func waitForObserverEvent(
	t *testing.T,
	ch <-chan pluginapi.SessionEventBody,
	updates <-chan func(),
	match func(pluginapi.SessionEventBody) bool,
	desc string,
) pluginapi.SessionEventBody {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainDispatches(updates)
		select {
		case ev := <-ch:
			if match(ev) {
				return ev
			}
		case fn := <-updates:
			if fn != nil {
				fn()
			}
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for %s", desc)
	return pluginapi.SessionEventBody{}
}

func TestSessionStatusObservationWaitingLifecycleAndInitialSnapshot(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	updates := make(chan func(), 256)
	a := newApp(dataDir, store, state.DefaultPreferences(), func(fn func()) { updates <- fn })
	t.Cleanup(a.close)
	a.RT.Ext.Plugins = stateplugins.NewRegistry()

	pluginRT := pluginruntime.New(dataDir, a.RT.Dispatch)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })
	a.pluginRT.Store(pluginRT)

	unwire := a.wirePluginRuntimeV2(pluginRT, store)
	t.Cleanup(unwire)

	// 注册常驻观察插件 A 与按需未启动的观察插件 idle（验证绝不冷启）。
	evA := make(chan pluginapi.SessionEventBody, 64)
	evIdle := make(chan pluginapi.SessionEventBody, 16)
	var idleStarts atomic.Int32
	registerShellObserverPlugin(t, pluginRT, "plume.obs-alpha", pluginapi.ActivationOnStartup, pluginapi.StewardObserveAll, evA, nil, nil)
	registerShellObserverPlugin(t, pluginRT, "plume.obs-idle", pluginapi.ActivationOnDemand, pluginapi.StewardObserveAll, evIdle, nil, &idleStarts)

	// 等待 alpha 进入 PhaseReady。
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainDispatches(updates)
		ready, _ := pluginRT.DiffReadyObservers(nil)
		if ready["plume.obs-alpha"] > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drainDispatches(updates)

	// 1. 待审批 WaitingCount 0 -> 1 -> 0 变化时准确推送 "session.status" 观察事件并携带起止时间戳。
	runStart := time.UnixMilli(1700001000000)
	a.Views["s-wait"] = &state.SessionView{
		Id:      "s-wait",
		Cancel:  func() {},
		TurnRun: state.TurnRunMetrics{StartedAt: runStart},
	}
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "ap-1", SessionID: "s-wait", ToolName: "bash"}},
	}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)

	ev1 := waitForObserverEvent(t, evA, updates, func(ev pluginapi.SessionEventBody) bool {
		if ev.Event != "session.status" || ev.SessionID != "s-wait" {
			return false
		}
		var snap pluginruntime.SessionStatusSnapshot
		return json.Unmarshal(ev.Payload, &snap) == nil && snap.WaitingCount == 1
	}, "waitingCount 0 -> 1")
	var snap1 pluginruntime.SessionStatusSnapshot
	if err := json.Unmarshal(ev1.Payload, &snap1); err != nil {
		t.Fatalf("decode snap1: %v", err)
	}
	if !snap1.Running || snap1.WaitingCount != 1 || snap1.StartedAtMs != runStart.UnixMilli() || snap1.ObservedAtMs <= 0 {
		t.Fatalf("unexpected waiting=1 snapshot: %+v", snap1)
	}

	// 审批解除（WaitingCount 1 -> 0）且回合完成转入 Done。
	finishAt := time.UnixMilli(1700001045000)
	a.AgentRuntime.Approvals = nil
	a.Views["s-wait"].Cancel = nil
	a.Views["s-wait"].Messages = []*state.ChatMessage{{
		Done:         true,
		RunStartedAt: runStart,
		FinishedAt:   finishAt,
	}}
	a.SessionList.Activity["s-wait"] = state.ActivityDone
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)

	ev0 := waitForObserverEvent(t, evA, updates, func(ev pluginapi.SessionEventBody) bool {
		if ev.Event != "session.status" || ev.SessionID != "s-wait" {
			return false
		}
		var snap pluginruntime.SessionStatusSnapshot
		return json.Unmarshal(ev.Payload, &snap) == nil && snap.WaitingCount == 0 && snap.Done
	}, "waitingCount 1 -> 0 and done")
	var snap0 pluginruntime.SessionStatusSnapshot
	if err := json.Unmarshal(ev0.Payload, &snap0); err != nil {
		t.Fatalf("decode snap0: %v", err)
	}
	if snap0.Running || snap0.WaitingCount != 0 || !snap0.Done || snap0.FinishedAtMs != finishAt.UnixMilli() {
		t.Fatalf("unexpected waiting=0/done snapshot: %+v", snap0)
	}

	// 2. EventTurnStarted 与 EventTurnFinished 携带精确 timestampMs、outcome、turnId 及兼容 text 字段。
	turnStartTS := time.UnixMilli(1700002000123)
	turnEndTS := time.UnixMilli(1700002012456)
	a.RT.Ext.Plugins.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnStarted,
		SessionID: "s-turn",
		TurnID:    "turn-42",
		Timestamp: turnStartTS,
	})
	a.RT.Ext.Plugins.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: "s-turn",
		TurnID:    "turn-42",
		Outcome:   "completed",
		Timestamp: turnEndTS,
	})

	startEv := waitForObserverEvent(t, evA, updates, func(ev pluginapi.SessionEventBody) bool {
		return ev.Event == string(stateplugins.EventTurnStarted) && ev.SessionID == "s-turn"
	}, "turn.started event")
	var startPayload map[string]any
	if err := json.Unmarshal(startEv.Payload, &startPayload); err != nil {
		t.Fatalf("decode turn.started payload: %v", err)
	}
	if int64(startPayload["timestampMs"].(float64)) != turnStartTS.UnixMilli() || startPayload["turnId"] != "turn-42" {
		t.Fatalf("unexpected turn.started payload: %+v", startPayload)
	}

	endEv := waitForObserverEvent(t, evA, updates, func(ev pluginapi.SessionEventBody) bool {
		return ev.Event == string(stateplugins.EventTurnFinished) && ev.SessionID == "s-turn"
	}, "turn.finished event")
	var endPayload map[string]any
	if err := json.Unmarshal(endEv.Payload, &endPayload); err != nil {
		t.Fatalf("decode turn.finished payload: %v", err)
	}
	if int64(endPayload["timestampMs"].(float64)) != turnEndTS.UnixMilli() ||
		endPayload["outcome"] != "completed" || endPayload["text"] != "completed" || endPayload["turnId"] != "turn-42" {
		t.Fatalf("unexpected turn.finished payload: %+v", endPayload)
	}

	// 3. 预设待审批、运行中与已完成会话后，新注册的 observe="all" 插件 B 进入 PhaseReady 时立即收到定向初始快照；
	//    同时不得向已就绪的插件 A 重复广播，且不得冷启 idle 插件。
	a.Views["s-run-init"] = &state.SessionView{
		Id:      "s-run-init",
		Cancel:  func() {},
		TurnRun: state.TurnRunMetrics{StartedAt: time.UnixMilli(1700003000000)},
	}
	a.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "ap-init", SessionID: "s-run-init", ToolName: "bash"}},
	}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
	// 先消费掉 alpha 对 s-run-init 的正常增量通知。
	_ = waitForObserverEvent(t, evA, updates, func(ev pluginapi.SessionEventBody) bool {
		return ev.Event == "session.status" && ev.SessionID == "s-run-init"
	}, "alpha delta for s-run-init")

	evB := make(chan pluginapi.SessionEventBody, 64)
	registerShellObserverPlugin(t, pluginRT, "plume.obs-beta", pluginapi.ActivationOnStartup, pluginapi.StewardObserveAll, evB, nil, nil)

	gotInit := map[string]pluginruntime.SessionStatusSnapshot{}
	initDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(initDeadline) && (len(gotInit) < 2) {
		drainDispatches(updates)
		select {
		case ev := <-evB:
			if ev.Event == "session.status" {
				var snap pluginruntime.SessionStatusSnapshot
				if json.Unmarshal(ev.Payload, &snap) == nil {
					gotInit[ev.SessionID] = snap
				}
			}
		case fn := <-updates:
			if fn != nil {
				fn()
			}
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !gotInit["s-run-init"].Running || gotInit["s-run-init"].WaitingCount != 1 {
		t.Fatalf("beta initial snapshot missing waiting/running s-run-init: %+v", gotInit)
	}
	if !gotInit["s-wait"].Done || gotInit["s-wait"].FinishedAtMs != finishAt.UnixMilli() {
		t.Fatalf("beta initial snapshot missing done s-wait: %+v", gotInit)
	}

	// 验证 alpha 没有因为 beta 就绪收到重复补发，idle 插件零冷启。
	select {
	case dup := <-evA:
		t.Fatalf("already-ready alpha must not receive duplicate initial snapshot when beta becomes ready: %+v", dup)
	case <-time.After(60 * time.Millisecond):
	}
	if idleStarts.Load() != 0 {
		t.Fatalf("idle onDemand observe=all plugin must not be cold-started, starts=%d", idleStarts.Load())
	}

	// 4. 热停用再热启用 beta 后，重新进入 PhaseReady 必须再次收到初始快照。
	if err := pluginRT.SetPluginEnabled(ctx, "plume.obs-beta", false); err != nil {
		t.Fatalf("disable beta: %v", err)
	}
	drainDispatches(updates)
	if err := pluginRT.SetPluginEnabled(ctx, "plume.obs-beta", true); err != nil {
		t.Fatalf("re-enable beta: %v", err)
	}
	reEv := waitForObserverEvent(t, evB, updates, func(ev pluginapi.SessionEventBody) bool {
		return ev.Event == "session.status" && ev.SessionID == "s-run-init"
	}, "beta re-enabled initial snapshot")
	var reSnap pluginruntime.SessionStatusSnapshot
	if err := json.Unmarshal(reEv.Payload, &reSnap); err != nil || reSnap.WaitingCount != 1 {
		t.Fatalf("unexpected re-enabled initial snapshot: %+v err=%v", reSnap, err)
	}
}

func TestObsSessionMarkSurfacePublishNotifiesSidebarSignal(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	updates := make(chan func(), 256)
	a := newApp(dataDir, store, state.DefaultPreferences(), func(fn func()) { updates <- fn })
	t.Cleanup(a.close)
	a.RT.Ext.Plugins = stateplugins.NewRegistry()

	pluginRT := pluginruntime.New(dataDir, a.RT.Dispatch)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })
	a.pluginRT.Store(pluginRT)

	unwire := a.wirePluginRuntimeV2(pluginRT, store)
	t.Cleanup(unwire)

	beforeSidebarRev := a.Signals.Signal(kit.DomainSidebar).Peek()
	pubCh := make(chan uischema.Document, 1)
	pubCh <- uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotSessionMark,
		ID:            "row:sess-mark",
		SessionMark: &uischema.SessionMarkSpec{
			Tone:              uischema.ToneWarning,
			PillText:          "00:42",
			PillMono:          true,
			TrailingIcon:      "circle-help",
			HideLeadingStatus: true,
			HideUpdatedAt:     true,
		},
	}

	evCh := make(chan pluginapi.SessionEventBody, 8)
	registerShellObserverPlugin(t, pluginRT, "plume.mark-pub", pluginapi.ActivationOnStartup, pluginapi.StewardObserveAll, evCh, pubCh, nil)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		drainDispatches(updates)
		if dec, ok := a.PluginSurfaces.SessionRowDecoration("sess-mark"); ok && dec.PillText == "00:42" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	dec, ok := a.PluginSurfaces.SessionRowDecoration("sess-mark")
	if !ok || dec.Tone != "warning" || dec.PillText != "00:42" || dec.TrailingIcon != "circle-help" {
		t.Fatalf("expected published session_mark decoration in PluginSurfaces, got ok=%v dec=%+v", ok, dec)
	}
	if afterSidebarRev := a.Signals.Signal(kit.DomainSidebar).Peek(); afterSidebarRev <= beforeSidebarRev {
		t.Fatalf("expected DomainSidebar signal bumped on session_mark surface update: before=%d after=%d", beforeSidebarRev, afterSidebarRev)
	}
}
