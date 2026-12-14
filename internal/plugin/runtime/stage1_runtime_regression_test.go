// stage1_runtime_regression_test.go 验证 Stage 1 运行时侧核心隔离与校验：
// 覆盖真实手势校验器（未注入/伪造/错代际/复用的严格拦截与单次消费放行）、
// SetUIHTMLPublishCallback 与 SetHTMLStateSyncCallback 独立解耦、以及 deliverSnapshot/OnAction 精确五元透传。
package pluginruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/ui/engines/pluginsurface"
)

func findUIBatchDoc(batch *pluginhost.UIBatch, pluginID, docID string) (pluginhost.PublishedDocument, bool) {
	if batch == nil {
		return pluginhost.PublishedDocument{}, false
	}
	for _, d := range batch.Snapshot() {
		if d.PluginID == pluginID && d.Document.ID == docID {
			return d, true
		}
	}
	return pluginhost.PublishedDocument{}, false
}

type testSurfaceMountKey struct {
	rt        *Runtime
	pluginID  string
	surfaceID string
}

type testSurfaceMountRecord struct {
	instGenNum uint64
	genTag     string
	seq        uint64
}

var (
	testSurfaceMountMu sync.Mutex
	testSurfaceMounts  = map[testSurfaceMountKey]testSurfaceMountRecord{}
)

func recordTestSurfaceMount(rt *Runtime, pluginID, surfaceID, genTag string, seq uint64) {
	if rt == nil || pluginID == "" || surfaceID == "" || genTag == "" || seq == 0 {
		return
	}
	testSurfaceMountMu.Lock()
	testSurfaceMounts[testSurfaceMountKey{rt: rt, pluginID: pluginID, surfaceID: surfaceID}] = testSurfaceMountRecord{
		instGenNum: rt.InstanceGen(pluginID),
		genTag:     genTag,
		seq:        seq,
	}
	testSurfaceMountMu.Unlock()
}

func isStaticUnmountedTestRPC(method string) bool {
	switch strings.TrimSpace(method) {
	case "slot.invoke", "link.open", "session.deleteNote", "panel.beforeClose", "terminal.open", "terminal.run",
		"sidechat.set_default_model", "sidechat.open_session",
		"subagents.select_task", "subagents.stop_task",
		"usage.query", "usage.exportCsv",
		pluginapi.MediaGalleryRPCList, pluginapi.MediaGalleryRPCDetail, pluginapi.MediaGalleryRPCAction:
		return true
	default:
		return false
	}
}

func ensureTestSurfaceMounted(t *testing.T, ctx context.Context, rt *Runtime, pluginID, surfaceID, sessionID, method string) (string, uint64) {
	t.Helper()
	if isStaticUnmountedTestRPC(method) {
		return "", 0
	}
	key := testSurfaceMountKey{rt: rt, pluginID: pluginID, surfaceID: surfaceID}
	curGenNum := rt.InstanceGen(pluginID)

	testSurfaceMountMu.Lock()
	rec, ok := testSurfaceMounts[key]
	testSurfaceMountMu.Unlock()
	if ok && curGenNum > 0 && rec.instGenNum == curGenNum && rec.genTag != "" && rec.seq > 0 {
		return rec.genTag, rec.seq
	}

	kind := pluginapi.UISlotPage
	slotID := surfaceID
	for _, e := range rt.CatalogSnapshot() {
		if e.ID != pluginID {
			continue
		}
		for _, sl := range e.UISlots {
			if sl.ID == surfaceID {
				kind = sl.Kind
				slotID = sl.ID
				break
			}
		}
		if slotID == surfaceID && len(e.UISlots) > 0 && kind == pluginapi.UISlotPage {
			for _, sl := range e.UISlots {
				if sl.Kind == pluginapi.UISlotPanel || sl.Kind == pluginapi.UISlotPage ||
					sl.Kind == pluginapi.UISlotToolCard || sl.Kind == pluginapi.UISlotNativeSettings ||
					sl.Kind == pluginapi.UISlotComposerChip || sl.Kind == pluginapi.UISlotSettings {
					kind = sl.Kind
					if slotID == "" {
						slotID = sl.ID
					}
					break
				}
			}
		}
		break
	}
	nextSeq := rec.seq + 1
	if nextSeq == 0 {
		nextSeq = 1
	}
	_, genTag, err := rt.MountUI(ctx, pluginID, pluginapi.UIMountRequest{
		Kind:      kind,
		SurfaceID: surfaceID,
		SlotID:    slotID,
		SessionID: sessionID,
		MountSeq:  nextSeq,
	})
	e2eMust(t, err, "ensureTestSurfaceMounted "+pluginID+"/"+surfaceID)
	recordTestSurfaceMount(rt, pluginID, surfaceID, genTag, nextSeq)
	return genTag, nextSeq
}

func TestStage1RuntimeGestureVerifierStateSyncDecouplingAndActionRouting(t *testing.T) {
	const pid = "plume.stage1.rtprobe"
	ctx := context.Background()

	var (
		receivedActionsMu sync.Mutex
		receivedActions   []pluginapi.UIActionRequest
	)

	rt := NewWithConfig(pluginhost.Config{
		DataDir: t.TempDir(),
	}, func(fn func()) { fn() })
	t.Cleanup(func() { _ = rt.Close(ctx) })

	var (
		htmlPublishCh = make(chan struct {
			pluginID string
			gen      string
			body     pluginapi.UIPublishBody
		}, 8)
		stateSyncCh = make(chan struct {
			pluginID string
			topic    string
			payload  any
		}, 8)
		hostActCount atomic.Int32
	)
	rt.SetUIHTMLPublishCallback(func(pluginID, instanceGen string, body pluginapi.UIPublishBody) {
		htmlPublishCh <- struct {
			pluginID string
			gen      string
			body     pluginapi.UIPublishBody
		}{pluginID: pluginID, gen: instanceGen, body: body}
	})
	rt.SetHTMLStateSyncCallback(func(pluginID, topic string, payload any) {
		stateSyncCh <- struct {
			pluginID string
			topic    string
			payload  any
		}{pluginID: pluginID, topic: topic, payload: payload}
	})
	rt.SetHostActionBridge(func(_ context.Context, _ string, _ uischema.HostAction) (json.RawMessage, error) {
		hostActCount.Add(1)
		return json.RawMessage(`{"ok":true}`), nil
	})

	var (
		surfMu   sync.Mutex
		surfaces []pluginsurface.Surface
	)
	rt.Attach(func(s []pluginsurface.Surface) {
		surfMu.Lock()
		surfaces = append([]pluginsurface.Surface(nil), s...)
		surfMu.Unlock()
	})

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              pid,
		Version:         "1.0.0",
		DisplayName:     "Stage1 RT Probe",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUIPublish, Reason: "publish docs and events"},
			{Name: pluginapi.CapUIHostAction, Reason: "invoke host action"},
			{Name: pluginapi.CapSettingsWrite, Reason: "write settings"},
			{Name: pluginapi.CapSettingsRead, Reason: "read settings"},
		},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotPanel, ID: "probe-panel", Title: "Probe"},
			{Kind: pluginapi.UISlotComposerChip, ID: "probe-chip-slot", Title: "Chip"},
		},
	}

	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: manifest,
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: pid, Version: "1.0.0"})
			_ = srv.OnUIMount(func(c context.Context, req pluginapi.UIMountRequest, h *pluginsdk.Host) error {
				rawDoc, _ := json.Marshal(uischema.Document{
					SchemaVersion: uischema.SchemaVersion,
					Slot:          uischema.SlotComposerChip,
					ID:            "chip-doc",
					Title:         "Probe Chip",
					Nodes: []uischema.Node{
						{Kind: uischema.NodeButton, ID: "btn-go", Label: "Go"},
						{Kind: uischema.NodeButton, ID: "btn-fail", Label: "Fail"},
					},
				})
				if err := h.PublishUI(c, pluginapi.UIPublishBody{
					SurfaceID: "session:sess-rt:chip-a",
					SlotID:    "probe-chip-slot",
					Revision:  1,
					Document:  rawDoc,
				}); err != nil {
					return err
				}
				return h.PublishUI(c, pluginapi.UIPublishBody{
					SurfaceID: req.SurfaceID,
					SlotID:    req.SlotID,
					MountSeq:  req.MountSeq,
					Revision:  1,
					Event:     "probe.mounted",
					Payload:   json.RawMessage(`{"ok":true}`),
				})
			})
			_ = srv.OnUIRPC(func(c context.Context, req pluginapi.UIRPCRequest, h *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
				var in struct {
					Kind         string `json:"kind"`
					Target       string `json:"target"`
					GestureToken string `json:"gestureToken"`
				}
				_ = json.Unmarshal(req.Args, &in)
				if err := h.HostAction(c, uischema.HostAction{
					Kind:         uischema.HostActionKind(in.Kind),
					Target:       in.Target,
					GestureToken: in.GestureToken,
				}); err != nil {
					return pluginapi.UIRPCResponse{}, err
				}
				return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"dispatched":true}`)}, nil
			})
			_ = srv.OnUIAction(func(_ context.Context, req pluginapi.UIActionRequest, _ *pluginsdk.Host) error {
				receivedActionsMu.Lock()
				receivedActions = append(receivedActions, req)
				receivedActionsMu.Unlock()
				if req.ActionID == "btn-fail" {
					return pluginapi.NewError(pluginapi.CodeHandlerError, "simulated action error")
				}
				return nil
			})
			return srv.RunStream(runCtx, r, w)
		},
	}), "register probe plugin")

	// 1. 挂载并核验 OnUIHTMLPublish 收到真实实例代际与 MountSeq，不串入 stateSyncCh。
	_, gen, err := rt.MountUI(ctx, pid, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotPanel,
		SurfaceID: "probe-surf-1",
		SlotID:    "probe-panel",
		MountSeq:  3,
	})
	e2eMust(t, err, "MountUI probe")
	if gen == "" {
		t.Fatal("expected non-empty instanceGeneration from MountUI")
	}

	select {
	case ev := <-htmlPublishCh:
		if ev.pluginID != pid || ev.gen != gen || ev.body.SurfaceID != "probe-surf-1" || ev.body.MountSeq != 3 || ev.body.Event != "probe.mounted" {
			t.Fatalf("unexpected UIHTMLPublish event: %+v (want gen=%q)", ev, gen)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UIHTMLPublish")
	}
	select {
	case unexpected := <-stateSyncCh:
		t.Fatalf("ui.publish must not leak into HTMLStateSyncCallback, got %+v", unexpected)
	default:
	}

	// 2. settings.write 触发 state.sync 仅投递至 SetHTMLStateSyncCallback，绝不串投至 SetUIHTMLPublishCallback。
	_, err = rt.InvokeCapability(ctx, pid, pluginapi.CapSettingsWrite, "set", "", json.RawMessage(`{"key":"k1","value":"v1"}`))
	e2eMust(t, err, "settings.write")
	select {
	case st := <-stateSyncCh:
		if st.pluginID != pid || st.topic != "settings" {
			t.Fatalf("unexpected HTMLStateSync event: %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HTMLStateSyncCallback")
	}
	select {
	case unexpected := <-htmlPublishCh:
		t.Fatalf("state.sync must not leak into SetUIHTMLPublishCallback, got %+v", unexpected)
	default:
	}

	// 3. 未注入 SetHostActionGestureVerifier 时，即使传入非空伪造手势令牌，RequiresGesture 动作也必须被拒返 CodePermissionDenied。
	callHostAct := func(kind uischema.HostActionKind, target, tok string) error {
		raw, _ := json.Marshal(map[string]any{"kind": string(kind), "target": target, "gestureToken": tok})
		_, rerr := rt.InvokeUIRPC(ctx, pid, gen, 3, pluginapi.UIRPCRequest{
			SurfaceID: "probe-surf-1",
			Method:    "trigger_host_action",
			Args:      raw,
		})
		return rerr
	}
	var perr *pluginapi.Error
	if err := callHostAct(uischema.HostActionOpenPanel, "probe-panel", "forged-non-empty-token"); !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("RequiresGesture without verifier must fail with CodePermissionDenied, got %v", err)
	}
	// 非手势动作（HostActionNotify）不受手势验证器阻塞。
	if err := callHostAct(uischema.HostActionNotify, "", ""); err != nil {
		t.Fatalf("non-gesture HostActionNotify should succeed without verifier: %v", err)
	}

	// 4. 注入真实单次消费验证器：错令牌拒绝、匹配 6 参放行一次、二次复用拒绝。
	var (
		tokMu       sync.Mutex
		validTokens = map[string]bool{"tok-real-once": true}
		seenCall    struct {
			pluginID, gen, surfaceID, actionID, targetID, token string
		}
	)
	rt.SetHostActionGestureVerifier(func(pluginID, generation, surfaceID, actionID, targetID, token string) bool {
		tokMu.Lock()
		defer tokMu.Unlock()
		seenCall = struct{ pluginID, gen, surfaceID, actionID, targetID, token string }{
			pluginID: pluginID, gen: generation, surfaceID: surfaceID, actionID: actionID, targetID: targetID, token: token,
		}
		if pluginID != pid || generation != gen || surfaceID != "probe-surf-1" || actionID != string(uischema.HostActionOpenPanel) || targetID != "probe-panel" {
			return false
		}
		if !validTokens[token] {
			return false
		}
		delete(validTokens, token)
		return true
	})

	if err := callHostAct(uischema.HostActionOpenPanel, "probe-panel", "wrong-token"); !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("forged gesture token must be rejected with CodePermissionDenied, got %v", err)
	}
	if err := callHostAct(uischema.HostActionOpenPanel, "probe-panel", "tok-real-once"); err != nil {
		t.Fatalf("valid single-use gesture token must succeed, got %v (seen=%+v)", err, seenCall)
	}
	if err := callHostAct(uischema.HostActionOpenPanel, "probe-panel", "tok-real-once"); !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("reused gesture token must be rejected with CodePermissionDenied, got %v", err)
	}
	if hostActCount.Load() != 2 {
		t.Fatalf("expected exactly 2 host actions executed (1 notify + 1 verified open_panel), got %d", hostActCount.Load())
	}

	// 5. deliverSnapshot 透传真实 SurfaceID，5 参 OnAction 精准派发并回填真实 SurfaceID/SlotID/SessionID，
	//    且 SetActionResultCallback 在成功、插件处理器报错与宿主拒绝三类路径下均按精确身份触发。
	type actionAck struct {
		owner, gen, surfaceID, sessionID, docID string
		revision                                uint64
		success                                 bool
	}
	ackCh := make(chan actionAck, 8)
	rt.SetActionResultCallback(func(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool) {
		ackCh <- actionAck{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID,
			docID: docID, revision: revision, success: success,
		}
	})

	var gotSurf pluginsurface.Surface
	e2eWaitUntil(t, 2*time.Second, "deliverSnapshot populated Surface.SurfaceID", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, s := range surfaces {
			if s.Owner == pid && s.Document.ID == "chip-doc" {
				gotSurf = s
				return true
			}
		}
		return false
	})
	if gotSurf.SurfaceID != "session:sess-rt:chip-a" || gotSurf.SessionID != "sess-rt" || gotSurf.Generation != gen {
		t.Fatalf("deliverSnapshot Surface identity mismatch: %+v (want gen=%q)", gotSurf, gen)
	}
	e2eMust(t, rt.OnAction(gotSurf.Owner, gotSurf.Generation, gotSurf.SurfaceID, gotSurf.SessionID, uischema.ActionEvent{
		DocumentID: gotSurf.Document.ID,
		Slot:       uischema.SlotComposerChip,
		Revision:   gotSurf.Revision,
		ActionID:   "btn-go",
	}), "rt.OnAction")

	e2eWaitUntil(t, 2*time.Second, "plugin received OnUIAction with exact identity", func() bool {
		receivedActionsMu.Lock()
		defer receivedActionsMu.Unlock()
		return len(receivedActions) == 1
	})
	receivedActionsMu.Lock()
	act := receivedActions[0]
	receivedActionsMu.Unlock()
	if act.SurfaceID != "session:sess-rt:chip-a" || act.SlotID != "probe-chip-slot" || act.SessionID != "sess-rt" || act.ActionID != "btn-go" {
		t.Fatalf("OnUIAction mismatch: %+v", act)
	}
	select {
	case ack := <-ackCh:
		if !ack.success || ack.owner != pid || ack.gen != gen || ack.surfaceID != gotSurf.SurfaceID || ack.sessionID != gotSurf.SessionID || ack.docID != "chip-doc" || ack.revision != gotSurf.Revision {
			t.Fatalf("unexpected success ActionResultCallback: %+v", ack)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for success ActionResultCallback")
	}

	// 插件处理器返回错误时，SetActionResultCallback 必须收到 success=false。
	e2eMust(t, rt.OnAction(gotSurf.Owner, gotSurf.Generation, gotSurf.SurfaceID, gotSurf.SessionID, uischema.ActionEvent{
		DocumentID: gotSurf.Document.ID,
		Slot:       uischema.SlotComposerChip,
		Revision:   gotSurf.Revision,
		ActionID:   "btn-fail",
	}), "rt.OnAction btn-fail")
	select {
	case ack := <-ackCh:
		if ack.success || ack.owner != pid || ack.gen != gen || ack.surfaceID != gotSurf.SurfaceID || ack.sessionID != gotSurf.SessionID || ack.docID != "chip-doc" || ack.revision != gotSurf.Revision {
			t.Fatalf("unexpected handler-error ActionResultCallback: %+v", ack)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for handler-error ActionResultCallback")
	}

	// 宿主因 revision 过期或 surfaceID 不匹配拒绝时，SetActionResultCallback 同样必须收到 success=false。
	e2eMust(t, rt.OnAction(gotSurf.Owner, gotSurf.Generation, "wrong-surface", gotSurf.SessionID, uischema.ActionEvent{
		DocumentID: gotSurf.Document.ID,
		Slot:       uischema.SlotComposerChip,
		Revision:   gotSurf.Revision,
		ActionID:   "btn-go",
	}), "rt.OnAction host-reject")
	select {
	case ack := <-ackCh:
		if ack.success || ack.owner != pid || ack.gen != gen || ack.surfaceID != "wrong-surface" || ack.sessionID != gotSurf.SessionID || ack.docID != "chip-doc" || ack.revision != gotSurf.Revision {
			t.Fatalf("unexpected host-reject ActionResultCallback: %+v", ack)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for host-reject ActionResultCallback")
	}
}
