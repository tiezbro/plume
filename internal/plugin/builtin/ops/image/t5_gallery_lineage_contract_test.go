// t5_gallery_lineage_contract_test.go 覆盖旧 ParentImageID 持久化索引在插件 KV 中的解码、
// 谱系连通、追加保存与重启往返契约（零直接磁盘 IO）。
package image

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestT5LegacyParentImageIDIndexRoundTripAndMixedLineage(t *testing.T) {
	// 1. 构造旧格式 index.json 种子：省略 kind（按 drawn 兼容）且仅用 parentImageId 描述衍生关系，无 sourceMedia。
	legacyRaw := json.RawMessage(`{
  "version": 1,
  "records": [
    {
      "id": "img-root",
      "sessionId": "s1",
      "prompt": "a red fox",
      "model": "gpt-image-1",
      "mediaPath": "root-fox.png",
      "mediaType": "image/png",
      "createdAt": "2026-01-01T10:00:00Z"
    },
    {
      "id": "img-legacy-edit",
      "sessionId": "s1",
      "prompt": "a red fox in snow",
      "model": "gpt-image-1",
      "mediaPath": "snow-fox.png",
      "mediaType": "image/png",
      "parentImageId": "img-root",
      "createdAt": "2026-01-01T10:05:00Z"
    }
  ]
}`)

	srv1, _ := NewServer(pluginapi.Identity{})
	h1 := plugintest.New(t, srv1,
		plugintest.WithSessionID("s1"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithStore(map[string]any{
			StoreKVKey: legacyRaw,
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{{
					Ref:    "media://s1/lantern-fox.png",
					Mime:   "image/png",
					Width:  1024,
					Height: 1024,
				}},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 2. 通过 media_gallery.detail 验证旧 ParentImageID 谱系与 FamilySize 完整连通。
	detResp, err := h1.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCDetail,
		Args:      json.RawMessage(`{"itemId":"img-legacy-edit"}`),
	})
	if err != nil {
		t.Fatalf("detail img-legacy-edit failed: %v", err)
	}
	var det1 pluginapi.MediaGalleryDetailResponse
	if err := json.Unmarshal(detResp.Result, &det1); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if !slices.Equal(det1.Item.ParentIDs, []string{"img-root"}) || det1.Item.FamilySize != 2 {
		t.Fatalf("legacy ParentImageID lineage broken: item=%+v", det1.Item)
	}
	if len(det1.Edges) != 1 || det1.Edges[0].ParentID != "img-root" || det1.Edges[0].ChildID != "img-legacy-edit" {
		t.Fatalf("unexpected legacy edges: %+v", det1.Edges)
	}

	// 3. 在旧索引上以 #1（最新图 img-legacy-edit）继续改图，生成三代衍生节点并持久化回 KV。
	out, err := h1.CallTool(ToolName, json.RawMessage(`{"prompt":"a red fox in snow with lantern","images":["#1"]}`))
	if err != nil || out.Result.IsError {
		t.Fatalf("generate third generation failed: err=%v res=%+v", err, out.Result)
	}
	var toolDet ToolOutputDetails
	if err := json.Unmarshal(out.Result.Details, &toolDet); err != nil || len(toolDet.Records) != 1 {
		t.Fatalf("unexpected tool details: err=%v det=%+v", err, toolDet)
	}
	gen3ID := toolDet.Records[0].ID

	savedKV, ok := h1.StoreValue(StoreKVKey)
	if !ok {
		t.Fatalf("expected persisted KV %q after generation", StoreKVKey)
	}

	// 4. 使用新的 Server 实例重开相同 KV，验证三代谱系往返完全一致且无重复父边。
	srv2, _ := NewServer(pluginapi.Identity{})
	h2 := plugintest.New(t, srv2,
		plugintest.WithSessionID("s1"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithStore(map[string]any{
			StoreKVKey: savedKV,
		}),
	)

	detResp2, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCDetail,
		Args:      json.RawMessage(`{"itemId":"` + gen3ID + `"}`),
	})
	if err != nil {
		t.Fatalf("reopened detail failed: %v", err)
	}
	var det2 pluginapi.MediaGalleryDetailResponse
	if err := json.Unmarshal(detResp2.Result, &det2); err != nil {
		t.Fatalf("decode reopened detail: %v", err)
	}
	if !slices.Equal(det2.Item.ParentIDs, []string{"img-legacy-edit"}) {
		t.Fatalf("expected deduplicated single parent img-legacy-edit, got %v", det2.Item.ParentIDs)
	}
	if det2.Item.FamilySize != 3 || len(det2.Family) != 3 || len(det2.Edges) != 2 {
		t.Fatalf("expected 3-generation lineage after reopen, got family=%d edges=%+v", len(det2.Family), det2.Edges)
	}

	// 同时验证内存 Store.Lineage 与 IndexRecords 兼容三代混合谱系。
	var persisted persistedIndex
	if err := json.Unmarshal(savedKV, &persisted); err != nil {
		t.Fatalf("decode savedKV: %v", err)
	}
	reopenedStore := NewStore(persisted.Records...)
	anc, _ := reopenedStore.Lineage(gen3ID)
	if len(anc) != 2 || anc[0].ID != "img-root" || anc[1].ID != "img-legacy-edit" {
		t.Fatalf("reopened Store.Lineage broken: anc=%+v", anc)
	}
	if reopenedStore.ListTopLevelRecords()[0].CreatedAt.After(time.Now().Add(time.Minute)) {
		t.Fatal("unexpected record timestamp")
	}
}
