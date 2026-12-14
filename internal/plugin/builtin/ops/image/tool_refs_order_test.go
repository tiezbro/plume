// tool_refs_order_test.go 验证 #1/#2 参考图聚合画廊索引与 media.rw/list_meta 的由新到旧确定性顺序，
// 确保 #1 恒为当前会话最新一张图片且同时间戳条目保序。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestHashRefOrderAggregatesGalleryAndSessionMediaNewestFirst(t *testing.T) {
	pngA := makeTestPNGBytes(t, 30, 30, 10, 20, 30)
	pngB := makeTestPNGBytes(t, 40, 20, 40, 50, 60)
	pngC := makeTestPNGBytes(t, 50, 50, 70, 80, 90)
	pngOut := makeTestPNGBytes(t, 60, 40, 200, 100, 50)

	// 画廊索引中已有本会话在 t=2000 生成的 gen-C.png；
	// media.rw/list_meta 返回旧消息同时间戳 t=1000 的两张上传图 upload-A.png、upload-B.png。
	seed := []Record{{
		ID:        "rec-gen-c",
		Kind:      RecordKindDrawn,
		SessionID: "sess-order",
		Prompt:    "initial generated",
		Model:     "gpt-image-1",
		MediaPath: "media://sess-order/gen-C.png",
		MediaType: "image/png",
		Width:     50,
		Height:    50,
		CreatedAt: time.Unix(2000, 0).UTC(),
	}}

	mediaData := map[string]string{
		"media://sess-order/upload-A.png": base64.StdEncoding.EncodeToString(pngA),
		"media://sess-order/upload-B.png": base64.StdEncoding.EncodeToString(pngB),
		"media://sess-order/gen-C.png":    base64.StdEncoding.EncodeToString(pngC),
		"media://sess-order/edit-1.png":   base64.StdEncoding.EncodeToString(pngOut),
		"media://sess-order/edit-2.png":   base64.StdEncoding.EncodeToString(pngOut),
	}

	var genCall int
	srv, _ := NewServer(pluginapi.Identity{}, seed...)
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-order"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "list_meta":
				raw, _ := json.Marshal(pluginapi.MediaListMetaResponse{
					SessionID: "sess-order",
					Items: []pluginapi.MediaMetaItem{
						{
							MediaRef:      "media://sess-order/upload-A.png",
							SessionID:     "sess-order",
							MIME:          "image/png",
							Width:         30,
							Height:        30,
							UpdatedAtUnix: 1000,
						},
						{
							MediaRef:      "media://sess-order/upload-B.png",
							SessionID:     "sess-order",
							MIME:          "image/png",
							Width:         40,
							Height:        20,
							UpdatedAtUnix: 1000,
						},
						{
							// 非图片媒体必须被忽略，不占用 #N 槽位。
							MediaRef:      "media://sess-order/notes.pdf",
							SessionID:     "sess-order",
							MIME:          "application/pdf",
							UpdatedAtUnix: 9999,
						},
					},
					Total: 3,
					Limit: pluginapi.MaxViewListLimit,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "read":
				var in struct {
					URI string `json:"uri"`
				}
				_ = json.Unmarshal(req.Payload, &in)
				b64, ok := mediaData[in.URI]
				if !ok {
					return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
				}
				raw, _ := json.Marshal(pluginsdk.MediaObject{URI: in.URI, MimeType: "image/png", DataBase64: b64})
				return pluginapi.CapabilityResult{Data: raw}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected media action")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			genCall++
			ref := "media://sess-order/edit-1.png"
			if genCall == 2 {
				ref = "media://sess-order/edit-2.png"
			}
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{{Ref: ref, Mime: "image/png", Width: 60, Height: 40}},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// #1 必须解析为最新生成的 gen-C.png，并关联 ParentImageID = rec-gen-c；
	// #2 必须解析为 upload-A.png，#3 必须解析为 upload-B.png（同时间戳保序）。
	out1, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"combine all three","images":["#1","#2","#3"]}`))
	if err != nil || out1.Result.IsError {
		t.Fatalf("CallTool with #1/#2/#3 failed: err=%v res=%+v", err, out1.Result)
	}
	var det1 ToolOutputDetails
	if err := json.Unmarshal(out1.Result.Details, &det1); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	wantOrder := []string{
		"media://sess-order/gen-C.png",
		"media://sess-order/upload-A.png",
		"media://sess-order/upload-B.png",
	}
	if len(det1.SourceMedias) != 3 ||
		det1.SourceMedias[0] != wantOrder[0] ||
		det1.SourceMedias[1] != wantOrder[1] ||
		det1.SourceMedias[2] != wantOrder[2] {
		t.Fatalf("unexpected #1/#2/#3 order: got %v, want %v", det1.SourceMedias, wantOrder)
	}
	if len(det1.Records) != 1 || det1.Records[0].ParentImageID != "rec-gen-c" {
		t.Fatalf("expected #1 parent rec-gen-c, got %+v", det1.Records)
	}

	// 新生成 edit-1.png 后，下一次调用中 #1 必须自动更新为最新的 edit-1.png。
	out2, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"polish latest","images":["#1"]}`))
	if err != nil || out2.Result.IsError {
		t.Fatalf("second CallTool with #1 failed: err=%v res=%+v", err, out2.Result)
	}
	var det2 ToolOutputDetails
	if err := json.Unmarshal(out2.Result.Details, &det2); err != nil {
		t.Fatalf("decode second details: %v", err)
	}
	if len(det2.SourceMedias) != 1 || det2.SourceMedias[0] != "media://sess-order/edit-1.png" {
		t.Fatalf("expected #1 to advance to edit-1.png, got %v", det2.SourceMedias)
	}
	if det2.Records[0].ParentImageID != det1.Records[0].ID {
		t.Fatalf("expected second edit ParentImageID=%q, got %q", det1.Records[0].ID, det2.Records[0].ParentImageID)
	}

	// 越界引用 #99 必须明确报错。
	outOOB, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"oob","images":["#99"]}`))
	if err != nil {
		t.Fatalf("oob rpc error: %v", err)
	}
	if !outOOB.Result.IsError {
		t.Fatalf("expected #99 out of range error, got %+v", outOOB.Result)
	}
}
