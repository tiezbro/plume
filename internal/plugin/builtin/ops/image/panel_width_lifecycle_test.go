// panel_width_lifecycle_test.go 回归验证 I26（image.get/set_panel_width、Store.SetPanelWidth 写盘失败不脏内存）、
// I30（冷态 OnUIMount / OnUIUnmount 槽位校验、序号隔离与卸载取消在途只读请求），
// 以及 MF-08（stop_session 经 sessions.write/stop 对接宿主停止会话）与 MF-11（image.detail_meta 与 download 校验）。
package image

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestPanelWidthRPCValidationPersistenceAndWriteFailureAtomicity(t *testing.T) {
	var failStoreWrite atomic.Bool
	kvData := map[string]json.RawMessage{}

	srv, _, svc := newServerAndService(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapStoreRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				Key string `json:"key"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			val, found := kvData[in.Key]
			if !found {
				raw, _ := json.Marshal(map[string]any{"found": false})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			raw, _ := json.Marshal(map[string]any{"found": true, "value": json.RawMessage(val)})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapStoreWrite, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if failStoreWrite.Load() {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "simulated kv disk full")
			}
			var in struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			if req.Action == "delete" {
				delete(kvData, in.Key)
			} else {
				kvData[in.Key] = append(json.RawMessage(nil), in.Value...)
			}
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)

	// 1. 初始未设置时 image.get_panel_width 返回 {"width":0}，且非法参数被严格拒绝。
	getResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodGetPanelWidth,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("get_panel_width failed: %v", err)
	}
	if strings.TrimSpace(string(getResp.Result)) != `{"width":0}` {
		t.Fatalf("initial get_panel_width = %s, want {\"width\":0}", string(getResp.Result))
	}
	for _, badGet := range []string{`{"extra":1}`, `[]`, `{bad`} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: gallerySlotID,
			Method:    rpcMethodGetPanelWidth,
			Args:      json.RawMessage(badGet),
		}); err == nil {
			t.Fatalf("get_panel_width(%s) should fail", badGet)
		}
	}

	// 2. image.set_panel_width 严格校验有限正值。
	badSetArgs := []string{
		``,
		`{}`,
		`{"width":0}`,
		`{"width":-120}`,
		`{"width":1e308}`,
		`{"width":"340"}`,
		`{"width":340,"extra":true}`,
		`[340]`,
	}
	for _, bad := range badSetArgs {
		_, setErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: gallerySlotID,
			Method:    rpcMethodSetPanelWidth,
			Args:      json.RawMessage(bad),
		})
		if setErr == nil {
			t.Fatalf("set_panel_width(%s) should reject invalid width", bad)
		}
		var perr *pluginapi.Error
		if !errors.As(setErr, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("set_panel_width(%s) err = %v, want CodeInvalidArgument", bad, setErr)
		}
	}

	// 3. 合法写入持久化成功后再提交内存，重读与冷重启实例均可读回 400。
	setResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodSetPanelWidth,
		Args:      json.RawMessage(`{"width":400}`),
	})
	if err != nil {
		t.Fatalf("set_panel_width(400) failed: %v", err)
	}
	var gotSet panelWidthResponse
	if err := json.Unmarshal(setResp.Result, &gotSet); err != nil || gotSet.Width != 400 {
		t.Fatalf("set_panel_width response = %s err=%v, want width=400", string(setResp.Result), err)
	}
	if svc.store.PanelWidth() != 400 {
		t.Fatalf("store.PanelWidth() = %v, want 400", svc.store.PanelWidth())
	}

	// 4. 关键回归：KV 写盘失败时必须返回错误且内存保持原值 400，不得提前脏改内存。
	failStoreWrite.Store(true)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodSetPanelWidth,
		Args:      json.RawMessage(`{"width":480}`),
	}); err == nil {
		t.Fatal("set_panel_width must fail when KV write fails")
	}
	if svc.store.PanelWidth() != 400 {
		t.Fatalf("memory panelWidth mutated on KV write failure: got %v, want 400", svc.store.PanelWidth())
	}
	getAfterFail, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodGetPanelWidth,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("get_panel_width after failed write: %v", err)
	}
	var gotAfterFail panelWidthResponse
	if err := json.Unmarshal(getAfterFail.Result, &gotAfterFail); err != nil || gotAfterFail.Width != 400 {
		t.Fatalf("get_panel_width after failed write = %s, want 400", string(getAfterFail.Result))
	}

	// 5. 公共 MediaGalleryListResponse 不得混入 panelWidth / width 私有业务字段。
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
	})
	if err != nil {
		t.Fatalf("media_gallery.list failed: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(listResp.Result, &rawMap); err != nil {
		t.Fatalf("decode list raw map: %v", err)
	}
	if _, hasPW := rawMap["panelWidth"]; hasPW {
		t.Fatalf("MediaGalleryListResponse must not contain panelWidth: %s", string(listResp.Result))
	}
	if _, hasW := rawMap["width"]; hasW {
		t.Fatalf("MediaGalleryListResponse must not contain width: %s", string(listResp.Result))
	}

	// 6. 新实例冷加载 KV 后还原已持久化的 panelWidth=400。
	reloadKV := map[string]any{}
	for k, v := range kvData {
		reloadKV[k] = v
	}
	srv2, _ := NewServer(pluginapi.Identity{})
	h2 := plugintest.New(t, srv2,
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithStore(reloadKV),
	)
	getReload, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodGetPanelWidth,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("reloaded get_panel_width failed: %v", err)
	}
	var gotReload panelWidthResponse
	if err := json.Unmarshal(getReload.Result, &gotReload); err != nil || gotReload.Width != 400 {
		t.Fatalf("reloaded get_panel_width = %s, want 400", string(getReload.Result))
	}
}

func TestImageUILifecycleColdMountUnmountStaleSeqAndCleanup(t *testing.T) {
	srv, _, svc := newServerAndService(pluginapi.Identity{}, Record{
		ID:        "img-dl",
		Kind:      RecordKindDrawn,
		SessionID: "sess-1",
		Prompt:    "sunrise over bay",
		Model:     "gpt-image-1",
		MediaPath: "media://sess-1/bay.png",
		MediaType: "image/png",
		Width:     1024,
		Height:    768,
		CreatedAt: time.Unix(1700001000, 0).UTC(),
	})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(allImageCapabilities()...),
	)

	// 1. 冷态挂载未知槽位或空 SurfaceID 必须明确报错。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "",
		SlotID:    gallerySlotID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  1,
	}); err == nil {
		t.Fatal("empty surfaceId must be rejected")
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.image:bad",
		SlotID:    "unknown-slot",
		Kind:      pluginapi.UISlotPage,
		MountSeq:  1,
	}); err == nil {
		t.Fatal("unknown slotId must be rejected")
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.image:settings",
		SlotID:    "settings",
		Kind:      pluginapi.UISlotSettings,
		MountSeq:  1,
	}); err == nil {
		t.Fatal("unsupported slot kind must be rejected")
	}

	// 2. 冷态挂载 gallery（page）与 image-card（tool_card）均成功并登记。
	galSurf := "ext:plume.image:gallery"
	cardSurf := "ext:plume.image:image-card:call-1"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: galSurf,
		SlotID:    gallerySlotID,
		Kind:      pluginapi.UISlotPage,
		SessionID: "sess-1",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("cold mount gallery failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: cardSurf,
		SlotID:    toolCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "sess-1",
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("cold mount image-card failed: %v", err)
	}
	mounted, mounts, unmounts := svc.lifecycleCounts()
	if mounted != 2 || mounts != 2 || unmounts != 0 {
		t.Fatalf("after cold mounts: mounted=%d mounts=%d unmounts=%d, want 2/2/0", mounted, mounts, unmounts)
	}

	// 3. 绑定只读查询上下文，同表面重挂（MountSeq=2）必须取消旧挂载上下文并保留新挂载。
	readCtx1, release1 := svc.bindSurfaceContext(context.Background(), galSurf)
	defer release1()
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: galSurf,
		SlotID:    gallerySlotID,
		Kind:      pluginapi.UISlotPage,
		SessionID: "sess-1",
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("remount gallery seq=2 failed: %v", err)
	}
	select {
	case <-readCtx1.Done():
	case <-time.After(time.Second):
		t.Fatal("remounting surface must cancel previous mount context")
	}
	snap, ok := svc.surfaceSnapshot(galSurf)
	if !ok || snap.mountSeq != 2 {
		t.Fatalf("expected gallery mountSeq=2, got ok=%v snap=%+v", ok, snap)
	}

	// 4. 迟到旧卸载（MountSeq=1 < 当前 2）不得误杀新挂载。
	readCtx2, release2 := svc.bindSurfaceContext(context.Background(), galSurf)
	defer release2()
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: galSurf,
		MountSeq:  1,
		Reason:    "stale_unmount",
	}); err != nil {
		t.Fatalf("stale unmount failed: %v", err)
	}
	if readCtx2.Err() != nil {
		t.Fatal("stale unmount seq=1 must not cancel active mount seq=2")
	}
	if _, stillMounted := svc.surfaceSnapshot(galSurf); !stillMounted {
		t.Fatal("stale unmount seq=1 must not remove active mount seq=2")
	}

	// 5. 精确卸载（MountSeq=2）注销表面并立即取消在途上下文，随后落后于卸载水位的旧挂载（seq=2）被忽略。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: galSurf,
		MountSeq:  2,
		Reason:    "page_closed",
	}); err != nil {
		t.Fatalf("unmount gallery seq=2 failed: %v", err)
	}
	select {
	case <-readCtx2.Done():
	case <-time.After(time.Second):
		t.Fatal("unmount must cancel bound in-flight surface context")
	}
	if _, exists := svc.surfaceSnapshot(galSurf); exists {
		t.Fatal("gallery surface should be removed after unmount seq=2")
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: galSurf,
		SlotID:    gallerySlotID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("stale mount seq=2 returned error: %v", err)
	}
	if _, exists := svc.surfaceSnapshot(galSurf); exists {
		t.Fatal("stale mount seq=2 must not resurrect unmounted surface")
	}

	// 6. 卸载 image-card 后活跃挂载归零，同时验证 download 与 attachToSession 动作增量。
	dlResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-dl",
		ActionID: galleryActionDownload,
	})
	if !dlResp.OK || dlResp.SelectItemID != "img-dl" {
		t.Fatalf("unexpected download action response: %+v", dlResp)
	}
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: cardSurf,
		MountSeq:  1,
		Reason:    "card_scrolled_out",
	}); err != nil {
		t.Fatalf("unmount image-card failed: %v", err)
	}
	mounted, mounts, unmounts = svc.lifecycleCounts()
	if mounted != 0 || mounts != 3 || unmounts != 2 {
		t.Fatalf("final lifecycle counts: mounted=%d mounts=%d unmounts=%d, want 0/3/2", mounted, mounts, unmounts)
	}
}

func TestImageDetailMetaAndStopSessionAndDownloadActions(t *testing.T) {
	baseTime := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	seed := []Record{
		{
			ID:            "batch-1",
			Kind:          RecordKindDrawn,
			SessionID:     "sess-edit",
			SessionTitle:  "海报迭代",
			ProjectName:   "Brand Studio",
			ToolCallID:    "tc-batch",
			Prompt:        "minimalist poster",
			RevisedPrompt: "minimalist poster with soft morning light",
			Model:         "gpt-image-1",
			ModelName:     "GPT Image 1",
			Quality:       "high",
			DurationMs:    4200,
			BatchIndex:    0,
			BatchCount:    2,
			MediaPath:     "media://sess-edit/b1.png",
			MediaType:     "image/png",
			Width:         1024,
			Height:        1024,
			CreatedAt:     baseTime,
		},
		{
			ID:           "batch-2",
			Kind:         RecordKindDrawn,
			SessionID:    "sess-edit",
			SessionTitle: "海报迭代",
			ProjectName:  "Brand Studio",
			ToolCallID:   "tc-batch",
			Prompt:       "minimalist poster",
			Model:        "gpt-image-1",
			Quality:      "high",
			DurationMs:   4200,
			BatchIndex:   1,
			BatchCount:   2,
			MediaPath:    "media://sess-edit/b2.png",
			MediaType:    "image/png",
			Width:        1024,
			Height:       1024,
			CreatedAt:    baseTime,
		},
		{
			ID:         "legacy-a",
			Kind:       RecordKindDrawn,
			SessionID:  "sess-edit",
			ToolCallID: "tc-legacy",
			Prompt:     "legacy batch",
			MediaPath:  "media://sess-edit/la.png",
			MediaType:  "image/png",
			CreatedAt:  baseTime.Add(time.Second),
		},
		{
			ID:         "legacy-b",
			Kind:       RecordKindDrawn,
			SessionID:  "sess-edit",
			ToolCallID: "tc-legacy",
			Prompt:     "legacy batch",
			MediaPath:  "media://sess-edit/lb.png",
			MediaType:  "image/png",
			CreatedAt:  baseTime.Add(2 * time.Second),
		},
		{
			ID:        "ref-1",
			Kind:      RecordKindGiven,
			SessionID: "sess-edit",
			MediaPath: "media://sess-edit/ref.png",
			MediaType: "image/png",
			CreatedAt: baseTime.Add(-time.Minute),
		},
	}

	var stoppedSessions []string
	var failStop atomic.Bool
	srv, _ := NewServer(pluginapi.Identity{}, seed...)
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-edit"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsWrite, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action != "stop" {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action "+req.Action)
			}
			if failStop.Load() {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "host stop failed")
			}
			var in struct {
				SessionID string `json:"sessionId"`
			}
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			stoppedSessions = append(stoppedSessions, in.SessionID)
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)

	// 1. MF-11: image.detail_meta 返回完整 6 字段且严格拒绝非法入参与未知条目。
	metaResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodDetailMeta,
		Args:      json.RawMessage(`{"id":"batch-1"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta(batch-1) failed: %v", err)
	}
	var gotMeta imageDetailMetaResponse
	if err := json.Unmarshal(metaResp.Result, &gotMeta); err != nil {
		t.Fatalf("decode detail_meta: %v raw=%s", err, string(metaResp.Result))
	}
	if gotMeta.ProjectName != "Brand Studio" ||
		gotMeta.RevisedPrompt != "minimalist poster with soft morning light" ||
		gotMeta.Quality != "high" ||
		gotMeta.DurationMs != 4200 ||
		gotMeta.BatchIndex != 0 ||
		gotMeta.BatchCount != 2 {
		t.Fatalf("unexpected detail_meta(batch-1): %+v", gotMeta)
	}

	// 同批第二张返回 batchIndex=1, batchCount=2；旧索引缺省 batchCount 时按 toolCallId 推导 2 张。
	meta2Resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodDetailMeta,
		Args:      json.RawMessage(`{"id":"batch-2"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta(batch-2) failed: %v", err)
	}
	var gotMeta2 imageDetailMetaResponse
	if err := json.Unmarshal(meta2Resp.Result, &gotMeta2); err != nil || gotMeta2.BatchIndex != 1 || gotMeta2.BatchCount != 2 {
		t.Fatalf("unexpected detail_meta(batch-2): %+v err=%v", gotMeta2, err)
	}
	legacyResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodDetailMeta,
		Args:      json.RawMessage(`{"id":"legacy-b"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta(legacy-b) failed: %v", err)
	}
	var gotLegacy imageDetailMetaResponse
	if err := json.Unmarshal(legacyResp.Result, &gotLegacy); err != nil || gotLegacy.BatchIndex != 1 || gotLegacy.BatchCount != 2 {
		t.Fatalf("expected inferred batch 1/2 for legacy-b, got %+v err=%v", gotLegacy, err)
	}

	// 参考图（given）不携带生成批次计数。
	refMetaResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodDetailMeta,
		Args:      json.RawMessage(`{"id":"ref-1"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta(ref-1) failed: %v", err)
	}
	var gotRef imageDetailMetaResponse
	if err := json.Unmarshal(refMetaResp.Result, &gotRef); err != nil || gotRef.BatchIndex != 0 || gotRef.BatchCount != 0 {
		t.Fatalf("given record should have zero batch info, got %+v err=%v", gotRef, err)
	}

	for _, badArgs := range []string{``, `{}`, `{"id":""}`, `{"id":"batch-1","extra":true}`, `[]`} {
		_, badErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: gallerySlotID,
			Method:    rpcMethodDetailMeta,
			Args:      json.RawMessage(badArgs),
		})
		var perr *pluginapi.Error
		if !errors.As(badErr, &perr) || perr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("detail_meta(%s) err=%v, want CodeInvalidArgument", badArgs, badErr)
		}
	}
	_, notFoundErr := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    rpcMethodDetailMeta,
		Args:      json.RawMessage(`{"id":"missing-id"}`),
	})
	var nfErr *pluginapi.Error
	if !errors.As(notFoundErr, &nfErr) || nfErr.Code != pluginapi.CodeNotFound {
		t.Fatalf("detail_meta(missing-id) err=%v, want CodeNotFound", notFoundErr)
	}

	// 2. MF-08: stop_session 经 CapSessionsWrite/stop 对接宿主停止会话，支持显式 sessionId 与从 itemId 推导。
	stopResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "batch-1",
		ActionID: galleryActionStopSession,
		Params:   map[string]string{"sessionId": "sess-edit"},
	})
	if !stopResp.OK || stopResp.OpenSessionID != "" {
		t.Fatalf("unexpected stop_session response: %+v", stopResp)
	}
	stopFromItem := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "batch-1",
		ActionID: galleryActionStopSession,
	})
	if !stopFromItem.OK {
		t.Fatalf("stop_session derived from itemId failed: %+v", stopFromItem)
	}
	if len(stoppedSessions) != 2 || stoppedSessions[0] != "sess-edit" || stoppedSessions[1] != "sess-edit" {
		t.Fatalf("expected 2 CapSessionsWrite stop calls for sess-edit, got %+v", stoppedSessions)
	}

	// 缺失 sessionId 且条目不存在时拒绝；宿主返回错误时透传失败。
	badStopArgs, _ := json.Marshal(pluginapi.MediaGalleryActionRequest{
		ItemID:   "unknown-item",
		ActionID: galleryActionStopSession,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      badStopArgs,
	}); err == nil {
		t.Fatal("stop_session with no resolvable sessionId must fail")
	}
	failStop.Store(true)
	failStopArgs, _ := json.Marshal(pluginapi.MediaGalleryActionRequest{
		ItemID:   "batch-1",
		ActionID: galleryActionStopSession,
		Params:   map[string]string{"sessionId": "sess-edit"},
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      failStopArgs,
	}); err == nil {
		t.Fatal("stop_session must surface host stop failure")
	}
	failStop.Store(false)

	// 3. download 校验存在性，open_in_tab 强制真实 gestureToken 后触发 HostActionOpenPanel(file_preview)。
	missingDLArgs, _ := json.Marshal(pluginapi.MediaGalleryActionRequest{
		ItemID:   "does-not-exist",
		ActionID: galleryActionDownload,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      missingDLArgs,
	}); err == nil {
		t.Fatal("download for unknown item must be rejected")
	}
	noTokTabArgs, _ := json.Marshal(pluginapi.MediaGalleryActionRequest{
		ItemID:   "batch-1",
		ActionID: galleryActionOpenInTab,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      noTokTabArgs,
	}); err == nil {
		t.Fatal("open_in_tab without gestureToken must be rejected")
	}
	tabResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "batch-1",
		ActionID: galleryActionOpenInTab,
		Params:   map[string]string{"gestureToken": "gesture-tab-1"},
	})
	if !tabResp.OK || tabResp.SelectItemID != "batch-1" {
		t.Fatalf("unexpected open_in_tab response: %+v", tabResp)
	}
	acts := h.HostActions()
	if len(acts) != 1 || acts[0].Kind != uischema.HostActionOpenPanel || acts[0].Target != "file_preview" || acts[0].Payload["path"] != "media://sess-edit/b1.png" {
		t.Fatalf("expected HostActionOpenPanel(file_preview) for open_in_tab, got %+v", acts)
	}
}
