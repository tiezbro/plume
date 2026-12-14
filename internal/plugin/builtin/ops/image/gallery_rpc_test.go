// gallery_rpc_test.go 通过 plugintest 验证 media_gallery.{list,detail,action} 全部标准 RPC：
// 1,050 条分页与分片 KV 重载、多词搜索与 EmptyLibrary 区分、连通谱系树与全部 6 类交互动作。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestMediaGalleryListPagination1050ItemsSearchAndEmptyState(t *testing.T) {
	emptySrv, _ := NewServer(pluginapi.Identity{})
	emptyH := plugintest.New(t, emptySrv, plugintest.WithCapabilities(allImageCapabilities()...))
	emptyResp, err := emptyH.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
	})
	if err != nil {
		t.Fatalf("empty list failed: %v", err)
	}
	var emptyList pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(emptyResp.Result, &emptyList); err != nil || !emptyList.EmptyLibrary || emptyList.Total != 0 || len(emptyList.Items) != 0 {
		t.Fatalf("expected EmptyLibrary=true on empty store, got %+v err=%v", emptyList, err)
	}

	const totalCount = 1050
	seed := make([]Record, totalCount)
	baseTime := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < totalCount; i++ {
		sid := "sess-alpha"
		prompt := fmt.Sprintf("mountain landscape scene %04d", i)
		if i%10 == 0 {
			sid = "sess-beta"
			prompt = fmt.Sprintf("cyberpunk neon alley %04d", i)
		}
		seed[i] = Record{
			ID:           fmt.Sprintf("img-%04d", i),
			Kind:         RecordKindDrawn,
			SessionID:    sid,
			SessionTitle: "Session " + sid,
			Prompt:       prompt,
			Model:        "gpt-image-1",
			MediaPath:    fmt.Sprintf("media://%s/img-%04d.png", sid, i),
			MediaType:    "image/png",
			Width:        1024,
			Height:       1024,
			CreatedAt:    baseTime.Add(time.Duration(i) * time.Second),
		}
	}

	srv, _ := NewServer(pluginapi.Identity{}, seed...)
	h := plugintest.New(t, srv, plugintest.WithCapabilities(allImageCapabilities()...))

	seenIDs := make(map[string]bool, totalCount)
	cursor := ""
	pages := 0
	for {
		args, _ := json.Marshal(pluginapi.MediaGalleryListRequest{
			Cursor: cursor,
			Limit:  200,
		})
		resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: gallerySlotID,
			Method:    pluginapi.MediaGalleryRPCList,
			Args:      args,
		})
		if err != nil {
			t.Fatalf("page %d (cursor=%q) failed: %v", pages, cursor, err)
		}
		var page pluginapi.MediaGalleryListResponse
		if err := json.Unmarshal(resp.Result, &page); err != nil {
			t.Fatalf("decode page %d: %v", pages, err)
		}
		if page.EmptyLibrary || page.Total != totalCount {
			t.Fatalf("page %d unexpected header: empty=%v total=%d", pages, page.EmptyLibrary, page.Total)
		}
		for _, it := range page.Items {
			if seenIDs[it.ID] {
				t.Fatalf("duplicate item %q across pages", it.ID)
			}
			seenIDs[it.ID] = true
		}
		pages++
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" {
			t.Fatalf("page %d HasMore=true but NextCursor empty", pages)
		}
		cursor = page.NextCursor
	}
	if len(seenIDs) != totalCount {
		t.Fatalf("collected %d unique items across %d pages, want %d", len(seenIDs), pages, totalCount)
	}

	// 验证分片 KV 持久化可由新实例完整还原。
	rawHeader, ok := h.StoreValue(StoreKVKey)
	if !ok {
		t.Fatal("expected KV index header persisted for 1,050 items")
	}
	var hdr persistedIndex
	if err := json.Unmarshal(rawHeader, &hdr); err != nil || hdr.ChunkCount < 2 {
		t.Fatalf("expected chunked KV header for 1,050 items, got %+v err=%v", hdr, err)
	}
	reloadedStore := map[string]any{StoreKVKey: rawHeader}
	for i := 0; i < hdr.ChunkCount; i++ {
		if ch, ok := h.StoreValue(kvChunkKey(i)); ok {
			reloadedStore[kvChunkKey(i)] = ch
		}
	}
	srvReload, _ := NewServer(pluginapi.Identity{})
	hReload := plugintest.New(t, srvReload,
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithStore(reloadedStore),
	)
	reloadResp, err := hReload.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
		Args:      json.RawMessage(`{"limit":10}`),
	})
	if err != nil {
		t.Fatalf("reloaded chunked list failed: %v", err)
	}
	var reloadPage pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(reloadResp.Result, &reloadPage); err != nil || reloadPage.Total != totalCount || len(reloadPage.Items) != 10 {
		t.Fatalf("chunked reload mismatch: %+v err=%v", reloadPage, err)
	}

	// 多词搜索 + sessionId 过滤 + 无匹配时 EmptyLibrary 必须为 false。
	searchResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
		Args:      json.RawMessage(`{"sessionId":"sess-beta","query":"NEON alley 0020"}`),
	})
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	var searchList pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(searchResp.Result, &searchList); err != nil || searchList.Total != 1 || searchList.Items[0].ID != "img-0020" {
		t.Fatalf("unexpected multi-word session search result: %+v err=%v", searchList, err)
	}

	noMatchResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
		Args:      json.RawMessage(`{"query":"nonexistent-unicorn-token"}`),
	})
	if err != nil {
		t.Fatalf("no-match search failed: %v", err)
	}
	var noMatch pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(noMatchResp.Result, &noMatch); err != nil || noMatch.Total != 0 || noMatch.EmptyLibrary {
		t.Fatalf("no-match search must report Total=0 and EmptyLibrary=false, got %+v err=%v", noMatch, err)
	}
}

func TestMediaGalleryDetailLineageAndAllActions(t *testing.T) {
	annotatedPNG := makeTestPNGBytes(t, 80, 60, 220, 40, 40)
	annotated2PNG := makeTestPNGBytes(t, 96, 72, 40, 200, 120)
	seed := []Record{
		{
			ID:           "img-base",
			Kind:         RecordKindDrawn,
			SessionID:    "sess-art",
			SessionTitle: "插画草稿",
			Prompt:       "a corgi on a hill",
			Model:        "gpt-image-1",
			MediaPath:    "media://sess-art/base.png",
			MediaType:    "image/png",
			Width:        1024,
			Height:       1024,
			CreatedAt:    time.Unix(1700000100, 0).UTC(),
		},
		{
			ID:            "img-v2",
			Kind:          RecordKindDrawn,
			SessionID:     "sess-art",
			SessionTitle:  "插画草稿",
			ToolCallID:    "call-v2",
			Prompt:        "a corgi on a hill wearing a red scarf",
			Model:         "gpt-image-1",
			MediaPath:     "media://sess-art/v2.png",
			MediaType:     "image/png",
			Width:         1024,
			Height:        1024,
			ParentImageID: "img-base",
			SourceMedia:   []string{"media://sess-art/base.png"},
			CreatedAt:     time.Unix(1700000200, 0).UTC(),
		},
	}

	mediaByRef := map[string][]byte{
		"media://sess-art/marked.png":  annotatedPNG,
		"media://sess-art/marked2.png": annotated2PNG,
	}

	srv, _ := NewServer(pluginapi.Identity{}, seed...)
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-art"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "read" {
				var in struct {
					URI string `json:"uri"`
				}
				_ = json.Unmarshal(req.Payload, &in)
				if b, ok := mediaByRef[in.URI]; ok {
					raw, _ := json.Marshal(pluginsdk.MediaObject{
						URI:        in.URI,
						MimeType:   "image/png",
						DataBase64: base64.StdEncoding.EncodeToString(b),
					})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}
			}
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
		}),
	)

	detResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCDetail,
		Args:      json.RawMessage(`{"itemId":"img-v2"}`),
	})
	if err != nil {
		t.Fatalf("detail failed: %v", err)
	}
	var det pluginapi.MediaGalleryDetailResponse
	if err := json.Unmarshal(detResp.Result, &det); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if det.Item.ID != "img-v2" || len(det.Family) != 2 || len(det.Edges) != 1 || det.Edges[0].ParentID != "img-base" || det.Edges[0].ChildID != "img-v2" {
		t.Fatalf("unexpected detail lineage: %+v", det)
	}
	if len(det.Actions) != 4 {
		t.Fatalf("expected 4 detail actions, got %+v", det.Actions)
	}

	selResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionSelect,
		Params:   map[string]string{"targetItemId": "img-base"},
	})
	if !selResp.OK || selResp.SelectItemID != "img-base" {
		t.Fatalf("unexpected select response: %+v", selResp)
	}

	attResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionAttach,
	})
	if !attResp.OK || len(attResp.AttachMediaRefs) != 1 || attResp.AttachMediaRefs[0] != "media://sess-art/v2.png" || attResp.DraftText != "" {
		t.Fatalf("plain attach must keep DraftText empty, got: %+v", attResp)
	}
	editMarkOnly := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionAttach,
		Params:   map[string]string{"mode": "edit", "extraMediaRef": "media://sess-art/doodle.png"},
	})
	if !editMarkOnly.OK || len(editMarkOnly.AttachMediaRefs) != 1 || editMarkOnly.AttachMediaRefs[0] != "media://sess-art/doodle.png" || editMarkOnly.DraftText != "" {
		t.Fatalf("edit with doodle only must replace original and keep DraftText empty, got: %+v", editMarkOnly)
	}
	editWithWords := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionAttach,
		Params:   map[string]string{"mode": "edit", "extraMediaRef": "media://sess-art/doodle.png", "draftText": "调亮天空"},
	})
	if !editWithWords.OK || len(editWithWords.AttachMediaRefs) != 1 || editWithWords.AttachMediaRefs[0] != "media://sess-art/doodle.png" || editWithWords.DraftText != "调亮天空" {
		t.Fatalf("edit with doodle and words failed: %+v", editWithWords)
	}

	cpResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionCopy,
	})
	if !cpResp.OK || cpResp.CopyMediaRef != "media://sess-art/v2.png" {
		t.Fatalf("unexpected copy response: %+v", cpResp)
	}

	annResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionAnnotate,
	})
	if !annResp.OK || annResp.AnnotateMediaRef != "media://sess-art/v2.png" {
		t.Fatalf("unexpected annotate response: %+v", annResp)
	}

	recResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionRecordAnnotation,
		Params: map[string]string{
			"mediaRef": "media://sess-art/marked.png",
			"askText":  "把围巾圈出来改成蓝色",
		},
	})
	if !recResp.OK || !recResp.Refresh || recResp.SelectItemID == "" {
		t.Fatalf("unexpected record_annotation response: %+v", recResp)
	}

	// 验证宿主灯箱保存回调发送 annotate + params.mediaRef 同样正确登记衍生节点与谱系边。
	hostAnnResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   "img-v2",
		ActionID: galleryActionAnnotate,
		Params: map[string]string{
			"mediaRef": "media://sess-art/marked2.png",
			"relation": "annotated",
		},
	})
	if !hostAnnResp.OK || !hostAnnResp.Refresh || hostAnnResp.SelectItemID == "" {
		t.Fatalf("unexpected host annotate callback response: %+v", hostAnnResp)
	}

	detResp2, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCDetail,
		Args:      json.RawMessage(`{"itemId":"` + recResp.SelectItemID + `"}`),
	})
	if err != nil {
		t.Fatalf("detail for annotated node failed: %v", err)
	}
	var det2 pluginapi.MediaGalleryDetailResponse
	if err := json.Unmarshal(detResp2.Result, &det2); err != nil {
		t.Fatalf("decode annotated detail: %v", err)
	}
	if det2.Item.Kind != RecordKindGiven || det2.Item.Width != 80 || det2.Item.Height != 60 || len(det2.Family) != 4 || len(det2.Edges) != 3 {
		t.Fatalf("unexpected annotated lineage detail: %+v", det2)
	}
	foundAnnEdge := false
	for _, e := range det2.Edges {
		if e.ParentID == "img-v2" && e.ChildID == recResp.SelectItemID && e.Relation == "annotation" {
			foundAnnEdge = true
		}
	}
	if !foundAnnEdge {
		t.Fatalf("missing annotation lineage edge: %+v", det2.Edges)
	}

	openResp := callGalleryAction(t, h, pluginapi.MediaGalleryActionRequest{
		ItemID:   recResp.SelectItemID,
		ActionID: galleryActionOpenSession,
	})
	if !openResp.OK || openResp.OpenSessionID != "sess-art" || openResp.SelectItemID != "img-v2" {
		t.Fatalf("unexpected open_session response (expected target drawn SelectItemID=img-v2): %+v", openResp)
	}

	metaResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    "image.detail_meta",
		Args:      json.RawMessage(`{"id":"img-v2"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta failed: %v", err)
	}
	var meta struct {
		ToolCallID string `json:"toolCallId"`
		MediaRef   string `json:"mediaRef"`
	}
	if err := json.Unmarshal(metaResp.Result, &meta); err != nil || meta.ToolCallID != "call-v2" || meta.MediaRef != "media://sess-art/v2.png" {
		t.Fatalf("expected image.detail_meta to return toolCallId and mediaRef, got %s err=%v", metaResp.Result, err)
	}
}

func callGalleryAction(t *testing.T, h *plugintest.Harness, req pluginapi.MediaGalleryActionRequest) pluginapi.MediaGalleryActionResponse {
	t.Helper()
	rawArgs, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal action args: %v", err)
	}
	resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCAction,
		Args:      rawArgs,
	})
	if err != nil {
		var perr *pluginapi.Error
		if errors.As(err, &perr) {
			t.Fatalf("media_gallery.action(%s) failed: code=%s msg=%s", req.ActionID, perr.Code, perr.Message)
		}
		t.Fatalf("media_gallery.action(%s) failed: %v", req.ActionID, err)
	}
	var out pluginapi.MediaGalleryActionResponse
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		t.Fatalf("decode media_gallery.action(%s) response: %v", req.ActionID, err)
	}
	return out
}
