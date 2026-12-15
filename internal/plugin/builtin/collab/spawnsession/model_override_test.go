// model_override_test.go 验证 spawn_session 与 hand_off_to_session 的可选 model/thinking_effort 透传、
// 建议卡/询问卡预填与用户显式清空优先边界，以及非法参数校验（零 time.Sleep）。
package spawnsession

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestSpawnSessionAndHandOffModelOverrideFlow(t *testing.T) {
	var mu sync.Mutex
	var launches []pluginapi.SubsessionLaunchRequest
	offerReady := make(chan PendingOffer, 2)

	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		withOfferPendingHook(func(o PendingOffer) {
			offerReady <- o
		}),
	)
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-origin"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "get" {
				return pluginapi.CapabilityResult{
					Data: json.RawMessage(`{"session":{"id":"sess-origin","title":"Origin","cwd":"/repo","isTopLevel":true,"canAutoSpawn":true,"turnCause":"human"}}`),
				}, nil
			}
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"sessions":[],"messages":[]}`)}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == pluginapi.SubsessionActionLaunch {
				var lr pluginapi.SubsessionLaunchRequest
				_ = json.Unmarshal(req.Payload, &lr)
				mu.Lock()
				launches = append(launches, lr)
				idx := len(launches)
				mu.Unlock()
				raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
					OK: true, SessionID: fmt.Sprintf("sess-spawn-%d", idx), ParentSessionID: "sess-origin", Title: lr.Title, Model: lr.Model,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)

	// 1. user_asked 直接透传外部引擎模型与思考档位。
	out, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":      "user_asked",
		"title":           "Audit auth with Codex",
		"background":      testLongBackground,
		"prompt":          "Review authentication boundary and report risks.",
		"model":           "codex/gpt-5.4",
		"thinking_effort": "high",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("user_asked with model failed: %+v err=%v", out.Result, err)
	}
	mu.Lock()
	got1 := launches[len(launches)-1]
	mu.Unlock()
	if got1.Model != "codex/gpt-5.4" || !got1.PinModel || got1.ThinkingEffort != "high" {
		t.Fatalf("user_asked must pin requested model and effort, got %+v", got1)
	}

	// 2. own_initiative 仅预填建议卡不自动启动，用户批准时沿用预填模型。
	propOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":      "own_initiative",
		"title":           "Plan refactor with Gemini",
		"summary":         "Draft a standalone migration plan.",
		"background":      testLongBackground,
		"prompt":          "Outline phased migration steps.",
		"model":           "gemini/default",
		"thinking_effort": "medium",
	})
	if err != nil || propOut.Result.IsError {
		t.Fatalf("own_initiative with model failed: %+v err=%v", propOut.Result, err)
	}
	mu.Lock()
	launchCountBeforeApprove := len(launches)
	mu.Unlock()
	if launchCountBeforeApprove != 1 {
		t.Fatalf("own_initiative must not auto-launch, launches=%d", launchCountBeforeApprove)
	}
	var propDet SpawnToolDetails
	_ = json.Unmarshal(propOut.Result.Details, &propDet)
	if propDet.Model != "gemini/default" || propDet.ThinkingEffort != "medium" {
		t.Fatalf("proposal card must prefill model/effort, got %+v", propDet)
	}
	approveArgs, _ := json.Marshal(map[string]any{"proposalId": propDet.ProposalID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-prop", Method: rpcProposalApprove, SessionID: "sess-origin", Args: approveArgs,
	}); err != nil {
		t.Fatalf("approve prefilled proposal failed: %v", err)
	}
	mu.Lock()
	got2 := launches[len(launches)-1]
	mu.Unlock()
	if got2.Model != "gemini/default" || !got2.PinModel || got2.ThinkingEffort != "medium" {
		t.Fatalf("approved proposal must keep prefilled model/effort, got %+v", got2)
	}

	// 3. offer 预填模型后，若用户在询问卡显式清空模型（""），二步补简报严禁回写模型。
	offerDone := make(chan pluginapi.ToolResult, 1)
	go func() {
		res, _ := h.CallToolContext(context.Background(), pluginapi.ToolCall{
			CallID:    "call-offer-model",
			Tool:      ToolSpawnSession,
			SessionID: "sess-origin",
			Input: json.RawMessage(`{
				"initiation":"offer",
				"title":"Review API with OpenCode",
				"model":"opencode/claude-sonnet-4",
				"thinking_effort":"high"
			}`),
		})
		offerDone <- res.Result
	}()
	var pending PendingOffer
	select {
	case pending = <-offerReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pending offer")
	}
	if pending.Model != "opencode/claude-sonnet-4" || pending.ThinkingEffort != "high" {
		t.Fatalf("pending offer must prefill model/effort, got %+v", pending)
	}
	acceptArgs, _ := json.Marshal(map[string]any{
		"offerId": "call-offer-model", "sessionId": "sess-origin", "model": "", "thinkingEffort": "",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-offer", Method: rpcOfferAccept, SessionID: "sess-origin", Args: acceptArgs,
	}); err != nil {
		t.Fatalf("accept offer RPC failed: %v", err)
	}
	select {
	case <-offerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for offer step 1 completion")
	}
	step2Out, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":      "offer",
		"proposal_id":     "call-offer-model",
		"background":      testLongBackground,
		"prompt":          "Inspect API handlers.",
		"model":           "opencode/claude-sonnet-4",
		"thinking_effort": "high",
	})
	if err != nil || step2Out.Result.IsError {
		t.Fatalf("offer step 2 failed: %+v err=%v", step2Out.Result, err)
	}
	mu.Lock()
	got3 := launches[len(launches)-1]
	mu.Unlock()
	if got3.Model != "" || got3.PinModel || got3.ThinkingEffort != "" {
		t.Fatalf("user explicit empty reset on offer card must not be overwritten in step 2, got %+v", got3)
	}

	// 4. hand_off_to_session 透传 model / thinking_effort，并拦截非法思考档位与超长模型名。
	hoOut, err := h.CallTool(ToolHandOffToSession, map[string]any{
		"title":           "Continue migration in Kiro",
		"plan":            "Finish remaining unit tests and verify CI.",
		"model":           "kiro/default",
		"thinking_effort": "low",
	})
	if err != nil || hoOut.Result.IsError {
		t.Fatalf("hand_off_to_session with model failed: %+v err=%v", hoOut.Result, err)
	}
	mu.Lock()
	got4 := launches[len(launches)-1]
	mu.Unlock()
	if got4.Model != "kiro/default" || !got4.PinModel || got4.ThinkingEffort != "low" {
		t.Fatalf("hand_off_to_session must forward model/effort, got %+v", got4)
	}

	badEffortOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":      "user_asked",
		"title":           "Bad effort",
		"background":      testLongBackground,
		"prompt":          "Run task",
		"thinking_effort": "turbo",
	})
	if err == nil && !badEffortOut.Result.IsError {
		t.Fatalf("invalid thinking_effort must be rejected by schema or handler, got %+v err=%v", badEffortOut.Result, err)
	}

	badModelOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "user_asked",
		"title":      "Overlong model",
		"background": testLongBackground,
		"prompt":     "Run task",
		"model":      strings.Repeat("m", ModelMax+1),
	})
	if err != nil || !badModelOut.Result.IsError {
		t.Fatalf("overlong model must be rejected, got %+v err=%v", badModelOut.Result, err)
	}
}
