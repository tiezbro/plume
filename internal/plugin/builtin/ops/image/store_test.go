// store_test.go 覆盖画廊 Store 的 EnsureGiven 幂等与子会话过滤语义，以及 image_generate 工具
// 元数据、AskText 清理截断、原生工具卡 Items 与 given 参考输入登记。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestStoreEnsureGivenAndTopLevelFiltering(t *testing.T) {
	st := NewStore(Record{
		ID:        "old-1",
		SessionID: "s1",
		Prompt:    "sunset",
		Model:     "gpt-image-1",
		MediaPath: "old1.png",
		MediaType: "image/png",
		CreatedAt: time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC),
	})
	if st.PanelWidth() != 0 {
		t.Fatalf("default PanelWidth = %v, want 0", st.PanelWidth())
	}
	if err := st.SetPanelWidth(context.Background(), nil, 380); err != nil {
		t.Fatalf("SetPanelWidth: %v", err)
	}
	if st.PanelWidth() != 380 {
		t.Fatalf("PanelWidth = %v, want 380", st.PanelWidth())
	}

	// EnsureGiven 幂等与冲突语义：已有 drawn 忽略、已有 given 仅补空 FromMedia/AskText。
	if _, changed := st.EnsureGiven(Record{MediaPath: "old1.png", AskText: "should ignore"}); changed {
		t.Fatal("EnsureGiven on existing drawn should not mutate")
	}
	if _, changed := st.EnsureGiven(Record{SessionID: "s1", MediaPath: "ref1.png", MediaType: "image/png"}); !changed {
		t.Fatal("EnsureGiven new should mutate")
	}
	if _, changed := st.EnsureGiven(Record{SessionID: "s1", MediaPath: "ref1.png", FromMedia: "old1.png", AskText: "圈出来改"}); !changed {
		t.Fatal("EnsureGiven fill empty fields should mutate")
	}
	if _, changed := st.EnsureGiven(Record{SessionID: "s1", MediaPath: "ref1.png", FromMedia: "other.png", AskText: "不应覆盖"}); changed {
		t.Fatal("EnsureGiven should preserve non-empty FromMedia/AskText")
	}
	st.Add(Record{ID: "sub-1", Kind: RecordKindDrawn, SessionID: "sub", ParentSessionID: "s1", MediaPath: "sub.png"})

	topAll := st.ListTopLevelRecords()
	if len(topAll) != 2 {
		t.Fatalf("ListTopLevelRecords len = %d, want 2 (1 drawn + 1 given)", len(topAll))
	}
	var givenRec Record
	for _, r := range topAll {
		if r.MediaPath == "ref1.png" {
			givenRec = r
		}
	}
	if givenRec.Kind != RecordKindGiven || givenRec.FromMedia != "old1.png" || givenRec.AskText != "圈出来改" {
		t.Fatalf("unexpected given record: %+v", givenRec)
	}
	dayGroups := st.ListTopLevelByDay("")
	totalDrawn := 0
	for _, g := range dayGroups {
		totalDrawn += len(g.Records)
	}
	if totalDrawn != 1 || dayGroups[0].Records[0].ID != "old-1" {
		t.Fatalf("ListTopLevelByDay must return only top-level drawn records, got %+v", dayGroups)
	}
}

func TestToolExecutePopulatesGalleryMetadataAndGivenInputs(t *testing.T) {
	wsPNG := makeTestPNGBytes(t, 32, 16, 12, 34, 56)
	uploadPNG := makeTestPNGBytes(t, 40, 20, 78, 90, 12)
	out1PNG := makeTestPNGBytes(t, 64, 32, 200, 10, 10)
	out2PNG := makeTestPNGBytes(t, 64, 32, 10, 200, 10)

	mediaStore := map[string]pluginsdk.MediaObject{
		"media://sess-poster/upload-1.png": {
			URI:        "media://sess-poster/upload-1.png",
			MimeType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(uploadPNG),
		},
		"media://sess-poster/out-1.png": {
			URI:        "media://sess-poster/out-1.png",
			MimeType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(out1PNG),
		},
		"media://sess-poster/out-2.png": {
			URI:        "media://sess-poster/out-2.png",
			MimeType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(out2PNG),
		},
	}

	longAsk := "把 【保留】 主角和配色融合 " + strings.Repeat("画", 700)
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-poster"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithWorkspaceFiles(map[string]string{
			"ref.png": base64.StdEncoding.EncodeToString(wsPNG),
		}),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:             "sess-poster",
			Title:          "海报会话",
			IsTopLevel:     true,
			UserUtterances: []string{longAsk},
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "list_meta":
				raw, _ := json.Marshal(pluginapi.MediaListMetaResponse{
					SessionID: "sess-poster",
					Items: []pluginapi.MediaMetaItem{{
						MediaRef:      "media://sess-poster/upload-1.png",
						SessionID:     "sess-poster",
						MIME:          "image/png",
						Width:         40,
						Height:        20,
						UpdatedAtUnix: 1700000100,
					}},
					Total: 1,
					Limit: pluginapi.MaxViewListLimit,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "save":
				var in pluginsdk.MediaSaveRequest
				_ = json.Unmarshal(req.Payload, &in)
				obj := pluginsdk.MediaObject{
					URI:        "media://sess-poster/ws-ref.png",
					MimeType:   in.MimeType,
					DataBase64: in.DataBase64,
				}
				mediaStore[obj.URI] = obj
				raw, _ := json.Marshal(obj)
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "read":
				var in struct {
					URI string `json:"uri"`
				}
				_ = json.Unmarshal(req.Payload, &in)
				obj, ok := mediaStore[in.URI]
				if !ok {
					return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
				}
				raw, _ := json.Marshal(obj)
				return pluginapi.CapabilityResult{Data: raw}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{
					{Ref: "media://sess-poster/out-1.png", Mime: "image/png"},
					{Ref: "media://sess-poster/out-2.png", Mime: "image/png"},
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	outcome, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"blend characters","images":["#1","ref.png","ref.png"],"count":2,"model":"gpt-image-1"}`))
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if outcome.Result.IsError {
		t.Fatalf("image_generate returned error: %s", outcome.Result.Content)
	}
	if len(outcome.Result.Images) != 2 {
		t.Fatalf("expected 2 output media refs, got %+v", outcome.Result.Images)
	}

	var det ToolOutputDetails
	if err := json.Unmarshal(outcome.Result.Details, &det); err != nil {
		t.Fatalf("unmarshal details: %v", err)
	}
	if len(det.Records) != 2 {
		t.Fatalf("got %d records, want 2", len(det.Records))
	}
	r0, r1 := det.Records[0], det.Records[1]
	if r0.Kind != RecordKindDrawn || r0.Width != 64 || r0.Height != 32 || r0.BatchIndex != 0 || r0.BatchCount != 2 || r1.BatchIndex != 1 || r1.BatchCount != 2 {
		t.Fatalf("unexpected batch/dimension metadata: r0=%+v r1=%+v", r0, r1)
	}
	if len(det.Items) != 2 || det.Items[0].MediaRef != "media://sess-poster/out-1.png" || det.StatusTone != "success" {
		t.Fatalf("expected tool card items populated for native media_gallery card, got %+v", det)
	}
	if len([]rune(r0.AskText)) != maxAskRunes || !strings.HasPrefix(r0.AskText, "把 【保留】 主角和配色融合 ") {
		t.Fatalf("unexpected AskText len=%d prefix=%q", len([]rune(r0.AskText)), r0.AskText[:min(40, len(r0.AskText))])
	}
	if len(r0.SourceMedia) != 2 {
		t.Fatalf("expected 2 deduplicated SourceMedia entries (#1 + ref.png), got %v", r0.SourceMedia)
	}

	rawKV, ok := h.StoreValue(StoreKVKey)
	if !ok {
		t.Fatalf("expected KV key %q persisted", StoreKVKey)
	}
	var persisted persistedIndex
	if err := json.Unmarshal(rawKV, &persisted); err != nil {
		t.Fatalf("decode persisted KV: %v", err)
	}
	idx := IndexRecords(persisted.Records)
	if len(idx.Drawn) != 2 {
		t.Fatalf("expected 2 drawn in KV index, got %d", len(idx.Drawn))
	}
	for _, src := range r0.SourceMedia {
		entry, exists := idx.ByMedia[src]
		if !exists || !entry.IsGiven() {
			t.Fatalf("expected source %q registered as given in KV store, got %+v exists=%v", src, entry, exists)
		}
	}
}
