// tool_progress_error_test.go 验证 image_generate 流式 ToolProgress 通知、
// LastProgressPayload 解析、三类错误分类（billing / key / blocked）以及 StripAttachmentMarkers。
package image

import (
	"context"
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
