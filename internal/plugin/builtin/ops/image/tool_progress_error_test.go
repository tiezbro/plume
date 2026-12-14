// tool_progress_error_test.go 验证 image_generate 流式 ToolProgress 通知、
// LastProgressPayload 解析、三类错误分类（billing / key / blocked）以及 StripAttachmentMarkers。
package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestToolProgressStreamAndClassifiedErrors(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-progress"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:         "s-progress",
			Title:      "海报设计",
			IsTopLevel: true,
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Images: []pluginsdk.GeneratedImage{{
					Ref:     "media://s-progress/harbor.png",
					Mime:    "image/png",
					Width:   1536,
					Height:  1024,
					Caption: "detailed misty harbor",
				}},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	outcome, err := h.CallTool(ToolName, json.RawMessage(`{"prompt":"harbor at dawn","aspect_ratio":"16:9","count":2,"quality":"high","model":"gpt-image-1"}`))
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if outcome.Result.IsError {
		t.Fatalf("unexpected tool error: %s", outcome.Result.Content)
	}
	if len(outcome.Progress) < 2 {
		t.Fatalf("expected streaming tool.progress events, got %d (%+v)", len(outcome.Progress), outcome.Progress)
	}
	if outcome.Progress[0].Stage != "generating" || outcome.Progress[0].Message == "" {
		t.Fatalf("expected first progress stage=generating, got %+v", outcome.Progress[0])
	}

	var rawChunks strings.Builder
	for _, p := range outcome.Progress {
		rawChunks.WriteString(p.Chunk)
	}
	last, ok := LastProgressPayload(rawChunks.String())
	if !ok || last.Model != "gpt-image-1" || last.Count != 1 || last.StartedAt <= 0 {
		t.Fatalf("unexpected LastProgressPayload: ok=%v payload=%+v", ok, last)
	}
	first, ok := LastProgressPayload(outcome.Progress[0].Chunk)
	if !ok || first.Stage != "generating" || first.Count != 2 || first.Quality != "high" || first.AspectRatio != "16:9" {
		t.Fatalf("unexpected initial ProgressPayload: ok=%v payload=%+v", ok, first)
	}

	var det ToolOutputDetails
	if err := json.Unmarshal(outcome.Result.Details, &det); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if det.Model != "gpt-image-1" || det.RequestedCount != 2 || len(det.Records) != 1 || det.DurationMs <= 0 {
		t.Fatalf("unexpected details metadata: %+v", det)
	}
	if det.RevisedPrompt != "detailed misty harbor" {
		t.Fatalf("expected revisedPrompt propagated, got %q", det.RevisedPrompt)
	}

	// 验证三类结构化错误分类端到端通过 image_generate 返回 ErrorInfo。
	errCases := []struct {
		name         string
		capErr       *pluginapi.Error
		wantHint     string
		wantRetryMin int64
	}{
		{
			name:         "billing",
			capErr:       pluginapi.NewRetryableError(pluginapi.CodeQuotaExceeded, "429 insufficient_quota", 90000),
			wantHint:     ErrorHintBilling,
			wantRetryMin: 90000,
		},
		{
			name:     "key",
			capErr:   pluginapi.NewError(pluginapi.CodeHandlerError, "403 invalid_api_key"),
			wantHint: ErrorHintKey,
		},
		{
			name:     "blocked",
			capErr:   pluginapi.NewError(pluginapi.CodeHandlerError, "400 content_policy rejected"),
			wantHint: ErrorHintBlocked,
		},
	}

	for _, ec := range errCases {
		t.Run(ec.name, func(t *testing.T) {
			esrv, _ := NewServer(pluginapi.Identity{})
			eh := plugintest.New(t, esrv,
				plugintest.WithSessionID("s-err"),
				plugintest.WithCapabilities(allImageCapabilities()...),
				plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
					return pluginapi.CapabilityResult{}, ec.capErr
				}),
			)
			eOut, err := eh.CallTool(ToolName, json.RawMessage(`{"prompt":"test"}`))
			if err != nil {
				t.Fatalf("CallTool transport err: %v", err)
			}
			if !eOut.Result.IsError {
				t.Fatalf("expected error tool result for %s", ec.name)
			}
			var eDet ToolOutputDetails
			if err := json.Unmarshal(eOut.Result.Details, &eDet); err != nil {
				t.Fatalf("decode error details: %v", err)
			}
			if eDet.ErrorInfo == nil || eDet.ErrorInfo.Hint != ec.wantHint {
				t.Fatalf("want hint %q, got %+v", ec.wantHint, eDet.ErrorInfo)
			}
			if ec.wantRetryMin > 0 && eDet.ErrorInfo.RetryAfterMs < ec.wantRetryMin {
				t.Fatalf("want retryAfterMs >= %d, got %d", ec.wantRetryMin, eDet.ErrorInfo.RetryAfterMs)
			}
		})
	}
}

func TestClassifyErrorMessageDirect(t *testing.T) {
	if got := ClassifyErrorMessage(pluginapi.CodeQuotaExceeded, "rate limit exceeded", 15000); got == nil || got.Hint != ErrorHintBilling || got.RetryAfterMs != 15000 {
		t.Fatalf("unexpected billing classification: %+v", got)
	}
	if got := ClassifyErrorMessage(pluginapi.CodePermissionDenied, "unauthorized", 0); got == nil || got.Hint != ErrorHintKey {
		t.Fatalf("unexpected key classification: %+v", got)
	}
	if got := ClassifyErrorMessage(pluginapi.CodeHandlerError, "request blocked by safety moderation", 0); got == nil || got.Hint != ErrorHintBlocked {
		t.Fatalf("unexpected blocked classification: %+v", got)
	}
	if got := ClassifyErrorMessage("", "", 0); got != nil {
		t.Fatalf("expected nil for empty error, got %+v", got)
	}
}

func TestStripAttachmentMarkersKeepsOrdinaryBrackets(t *testing.T) {
	got := StripAttachmentMarkers("把【图片 1】的背景改成【暮色蓝】，去掉路人", []string{"图片 1"})
	want := "把的背景改成【暮色蓝】，去掉路人"
	if got != want {
		t.Fatalf("StripAttachmentMarkers got %q, want %q", got, want)
	}
}

func TestImageGenerateForwardsFullParamsAndPopulatesProjectName(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	var gotReq pluginsdk.ImageGenRequest
	refPNG := makeTestPNGBytes(t, 64, 48, 80, 120, 200)
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-full"),
		plugintest.WithCapabilities(allImageCapabilities()...),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:          "s-full",
			Title:       "品牌设计",
			ProjectName: "Plume Brand",
			IsTopLevel:  true,
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapMediaRW, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "list":
				raw, _ := json.Marshal(map[string]any{"refs": []string{"media://s-full/ref-1.png"}})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "read":
				var in struct {
					URI string `json:"uri"`
				}
				_ = json.Unmarshal(req.Payload, &in)
				if in.URI == "media://s-full/ref-1.png" {
					raw, _ := json.Marshal(pluginsdk.MediaObject{
						URI:        in.URI,
						MimeType:   "image/png",
						DataBase64: base64.StdEncoding.EncodeToString(refPNG),
					})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}
			}
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapModelImage, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if err := json.Unmarshal(req.Payload, &gotReq); err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			raw, _ := json.Marshal(pluginsdk.ImageGenResult{
				Model:    "gpt-image-1.5",
				Protocol: "openai-images",
				Images: []pluginsdk.GeneratedImage{
					{Ref: "media://s-full/out-1.png", Mime: "image/png", Width: 1536, Height: 1024, RevisedPrompt: "revised shot 1"},
					{Ref: "media://s-full/out-2.png", Mime: "image/png", Width: 1536, Height: 1024, RevisedPrompt: "revised shot 2"},
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	outcome, err := h.CallTool(ToolName, json.RawMessage(`{
		"prompt":"neon studio badge",
		"images":["media://s-full/ref-1.png"],
		"count":2,
		"model":"gpt-image-1",
		"aspect_ratio":"16:9",
		"quality":"high",
		"background":"transparent"
	}`))
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if outcome.Result.IsError {
		t.Fatalf("unexpected tool error: %s", outcome.Result.Content)
	}
	if len(gotReq.ReferenceMediaRefs) != 1 || gotReq.ReferenceMediaRefs[0] != "media://s-full/ref-1.png" ||
		gotReq.Count != 2 || gotReq.Model != "gpt-image-1" || gotReq.AspectRatio != "16:9" ||
		gotReq.Quality != "high" || gotReq.Background != "transparent" {
		t.Fatalf("image_generate did not forward full params to model.image: %+v", gotReq)
	}

	var det ToolOutputDetails
	if err := json.Unmarshal(outcome.Result.Details, &det); err != nil {
		t.Fatalf("decode details: %v", err)
	}
	if det.Model != "gpt-image-1.5" || det.Protocol != "openai-images" || det.Count != 2 || len(det.Records) != 2 {
		t.Fatalf("unexpected multi-image details: %+v", det)
	}
	for i, rec := range det.Records {
		if rec.ProjectName != "Plume Brand" || rec.Width != 1536 || rec.Height != 1024 {
			t.Fatalf("record[%d] missing ProjectName or dimensions: %+v", i, rec)
		}
	}
	if det.Records[0].RevisedPrompt != "revised shot 1" || det.Records[1].RevisedPrompt != "revised shot 2" {
		t.Fatalf("per-image revisedPrompt lost: %+v", det.Records)
	}
	// 同时验证参考图衍生登记的 given 记录也继承了 ProjectName（通过 media_gallery.list + image.detail_meta 端到端核验）。
	givenListRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    pluginapi.MediaGalleryRPCList,
		Args:      json.RawMessage(`{"kind":"given"}`),
	})
	if err != nil {
		t.Fatalf("media_gallery.list(given) failed: %v", err)
	}
	var givenList pluginapi.MediaGalleryListResponse
	if err := json.Unmarshal(givenListRaw.Result, &givenList); err != nil || len(givenList.Items) == 0 {
		t.Fatalf("expected given record persisted for reference image, got %s err=%v", givenListRaw.Result, err)
	}
	metaRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: gallerySlotID,
		Method:    "image.detail_meta",
		Args:      json.RawMessage(`{"id":"` + givenList.Items[0].ID + `"}`),
	})
	if err != nil {
		t.Fatalf("image.detail_meta(given) failed: %v", err)
	}
	var givenMeta struct {
		ProjectName string `json:"projectName"`
	}
	if err := json.Unmarshal(metaRaw.Result, &givenMeta); err != nil || givenMeta.ProjectName != "Plume Brand" {
		t.Fatalf("given record missing ProjectName: %s err=%v", metaRaw.Result, err)
	}
}
