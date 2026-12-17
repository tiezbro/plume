// server_test.go 验证 plume.spawn-session 清单校验与外部身份移植、旧 Settings 一次性迁入 KV、
// 顶层与人类触发护栏、单轮 3 条提案上限、7 天过期、200 条 FIFO 已忽略清单、跨会话安全隔离及热重启收敛。
package spawnsession

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const testLongBackground = "We unified the token layout across light and dark themes and preserved existing exports so downstream modules stay untouched while we isolate this cleanup."

func TestManifestValidationAndExternalIdentityPortability(t *testing.T) {
	extID := pluginapi.Identity{
		ID:      "com.acme.spawn-session",
		Version: "2.3.4",
		API:     pluginapi.V2_2Range,
	}
	srv, manifest := NewServer(extID)
	if srv == nil {
		t.Fatal("NewServer returned nil server")
	}
	if manifest.ID != extID.ID || manifest.Version != extID.Version {
		t.Fatalf("unexpected manifest identity: %+v", manifest)
	}

	// 验证默认常量与零参数身份归一化，以及内置可挂载槽位不带旧 Presentation 声明。
	_, defManifest := NewServer(pluginapi.Identity{})
	if defManifest.ID != PluginID || defManifest.Version != DefaultVersion {
		t.Fatalf("default identity mismatch: id=%q ver=%q", defManifest.ID, defManifest.Version)
	}
	for _, sl := range defManifest.UISlots {
		if sl.Presentation != "" {
			t.Fatalf("builtin slot %q must not declare legacy presentation %q", sl.ID, sl.Presentation)
		}
	}

	manifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	rawRejected, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal rejected external manifest: %v", err)
	}
	if _, err := pluginapi.ParseManifest(rawRejected); err == nil {
		t.Fatal("external manifest with empty-entry request_card/tool_card must be rejected")
	}
	for i := range manifest.UISlots {
		if pluginapi.IsMountableViewSlot(manifest.UISlots[i].Kind) {
			entry := "ui/" + manifest.UISlots[i].ID + ".html"
			manifest.UISlots[i].Entry = entry
			manifest.UIAssets = append(manifest.UIAssets, pluginapi.AssetDigest{
				Path:   entry,
				SHA256: strings.Repeat("b", 64),
				Size:   128,
			})
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := pluginapi.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest failed for external identity: %v", err)
	}
	if len(parsed.Tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(parsed.Tools))
	}
	if len(parsed.UISlots) != 6 {
		t.Fatalf("expected 6 uiSlots, got %d", len(parsed.UISlots))
	}

	slotKinds := make(map[pluginapi.UISlotKind]pluginapi.UISlotDecl, len(parsed.UISlots))
	for _, sl := range parsed.UISlots {
		slotKinds[sl.Kind] = sl
	}
	if _, exists := slotKinds[pluginapi.UISlotConversationCard]; exists {
		t.Fatalf("manifest must not declare redundant UISlotConversationCard")
	}
	for _, want := range []pluginapi.UISlotKind{
		pluginapi.UISlotRequestCard,
		pluginapi.UISlotToolCard,
		pluginapi.UISlotComposerAbove,
		pluginapi.UISlotEnvironmentSection,
		pluginapi.UISlotNativeSettings,
		pluginapi.UISlotGeneralSettings,
	} {
		if _, ok := slotKinds[want]; !ok {
			t.Fatalf("missing required UISlot %q in manifest", want)
		}
	}
	if navGroup := slotKinds[pluginapi.UISlotNativeSettings].SettingsNavGroup; navGroup != "" {
		t.Fatalf("native_settings must omit SettingsNavGroup (general toggle embedded via general_settings), got %q", navGroup)
	}
	if genSlot := slotKinds[pluginapi.UISlotGeneralSettings]; genSlot.ID != GeneralSettingsSlotID || genSlot.SettingsNavGroup != "" {
		t.Fatalf("unexpected general_settings slot decl: %+v", genSlot)
	}
}

func TestLegacySettingsOneTimeMigrationToKV(t *testing.T) {
	// 1. 首次启动且 KV 为空：种子自动一次性写入 KV 并生效（同时应用 200 条 FIFO 裁剪与去重）。
	seedDismissed := make([]string, 0, MaxDismissedIDs+5)
	for i := 0; i < MaxDismissedIDs+5; i++ {
		seedDismissed = append(seedDismissed, fmt.Sprintf("old-%03d", i))
	}
	seed := &Settings{
		Offers:    BoolPtr(false),
		Dismissed: seedDismissed,
	}

	srv, _ := NewServer(pluginapi.Identity{ID: PluginID}, seed)
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{"id": firstNonEmpty(req.SessionID, "sess-mig"), "isTopLevel": true, "canAutoSpawn": true},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 经同步 Ping 与挂载确认 OnStarted 已执行完 KV 迁入。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI settings failed: %v", err)
	}

	rawKV, found := h.StoreValue(kvKeySettings)
	if !found {
		t.Fatal("expected legacy seed migrated into plugin KV")
	}
	var migrated Settings
	if err := json.Unmarshal(rawKV, &migrated); err != nil {
		t.Fatalf("unmarshal migrated settings: %v", err)
	}
	if migrated.OffersEnabled() {
		t.Fatalf("expected migrated offers=false, got true")
	}
	if len(migrated.Dismissed) != MaxDismissedIDs {
		t.Fatalf("expected dismissed FIFO trimmed to %d, got %d", MaxDismissedIDs, len(migrated.Dismissed))
	}
	if migrated.Dismissed[0] != "old-005" || migrated.Dismissed[MaxDismissedIDs-1] != "old-204" {
		t.Fatalf("unexpected FIFO bounds: first=%q last=%q", migrated.Dismissed[0], migrated.Dismissed[MaxDismissedIDs-1])
	}

	// 验证 offers=false 已生效：发起 initiation="offer" 直接被短路拒绝而不挂起。
	out, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "offer",
		"title":      "Check disabled offers",
	})
	if err != nil || out.Result.IsError {
		t.Fatalf("expected graceful declined output when offers disabled, got res=%+v err=%v", out.Result, err)
	}
	if !strings.Contains(out.Result.Content, "turned these offers off") {
		t.Fatalf("unexpected offer disabled message: %q", out.Result.Content)
	}

	// 2. 二次启动且 KV 已有用户保存配置：严禁被旧种子覆盖。
	existingKV := Settings{
		Offers:    BoolPtr(true),
		Dismissed: []string{"user-kept"},
	}
	srv2, _ := NewServer(pluginapi.Identity{ID: PluginID}, &Settings{
		Offers:    BoolPtr(false),
		Dismissed: []string{"stale-legacy"},
	})
	h2 := plugintest.New(t, srv2,
		plugintest.WithAllCapabilities(),
		plugintest.WithStore(map[string]any{kvKeySettings: existingKV}),
	)
	if err := h2.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI settings on second run failed: %v", err)
	}
	rawKV2, _ := h2.StoreValue(kvKeySettings)
	var persisted2 Settings
	if err := json.Unmarshal(rawKV2, &persisted2); err != nil {
		t.Fatalf("unmarshal KV2: %v", err)
	}
	if !persisted2.OffersEnabled() || len(persisted2.Dismissed) != 1 || persisted2.Dismissed[0] != "user-kept" {
		t.Fatalf("legacy seed must not overwrite existing KV, got %+v", persisted2)
	}
}

func TestTopLevelHumanGuardTurnLimitExpirationAndSecurity(t *testing.T) {
	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	nowTime := baseTime
	advance := func(d time.Duration) {
		clockMu.Lock()
		nowTime = nowTime.Add(d)
		clockMu.Unlock()
	}

	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		withClock(func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return nowTime
		}),
	)

	var launchCount int
	var launchMu sync.Mutex
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-top"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			switch in.SessionID {
			case "sess-child":
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":              "sess-child",
						"parentSessionId": "sess-top",
						"kind":            "subsession",
						"isTopLevel":      false,
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "sess-archived":
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":         "sess-archived",
						"isTopLevel": true,
						"archived":   true,
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			default:
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":         in.SessionID,
						"title":      "Main Chat",
						"cwd":        "/repo",
						"projectId":  "proj-1",
						"isTopLevel": true,
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			launchMu.Lock()
			launchCount++
			id := fmt.Sprintf("spawned-%d", launchCount)
			launchMu.Unlock()
			raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
				OK:        true,
				SessionID: id,
				Title:     "Launched",
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 非顶层子会话调用全部 4 个工具均被拒绝。
	for _, call := range []struct {
		tool  string
		input map[string]any
	}{
		{ToolSpawnSession, map[string]any{"initiation": "own_initiative", "title": "Child try", "summary": "s", "prompt": "p", "context": "fork"}},
		{ToolHandOffToSession, map[string]any{"title": "Child handoff", "plan": "step 2"}},
		{ToolDismissTask, map[string]any{"proposal_id": "p-1"}},
		{ToolArchiveSession, map[string]any{"reason": "done"}},
	} {
		rawIn, _ := json.Marshal(call.input)
		res, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
			Tool:      call.tool,
			SessionID: "sess-child",
			Input:     rawIn,
		})
		if err != nil || !res.Result.IsError {
			t.Fatalf("subsession call %s must return tool error, got res=%+v err=%v", call.tool, res.Result, err)
		}
	}

	// 2. 非人类触发回合（例如 peer 来信唤醒）：禁止 user_asked / offer / hand_off，仍允许 own_initiative。
	if _, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptPromptSubmit,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-top",
		Payload:   json.RawMessage(`{"cause":"peer"}`),
	}); err != nil {
		t.Fatalf("InterceptPromptSubmit peer failed: %v", err)
	}
	uaOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "user_asked",
		"title":      "Auto Spawn Denied",
		"context":    "fork",
		"prompt":     "Do background task",
	})
	if err != nil || !uaOut.Result.IsError || !strings.Contains(uaOut.Result.Content, "another session") {
		t.Fatalf("expected non-human user_asked rejected, got %+v err=%v", uaOut.Result, err)
	}
	hoOut, err := h.CallTool(ToolHandOffToSession, map[string]any{
		"title": "Handoff Denied",
		"plan":  "Continue work",
	})
	if err != nil || !hoOut.Result.IsError {
		t.Fatalf("expected non-human hand_off rejected, got %+v err=%v", hoOut.Result, err)
	}

	// 3. 单轮 own_initiative 提案上限为 3；非法简报不占用配额。
	badOut, _ := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "own_initiative",
		"title":      "Short bg",
		"summary":    "too short",
		"background": "short",
		"prompt":     "fix it",
	})
	if !badOut.Result.IsError {
		t.Fatalf("expected short background rejected")
	}

	var propIDs []string
	for i := 1; i <= MaxProposalsPerTurn; i++ {
		out, callErr := h.CallTool(ToolSpawnSession, map[string]any{
			"initiation": "own_initiative",
			"title":      fmt.Sprintf("Cleanup task %d", i),
			"summary":    fmt.Sprintf("Clean dead code part %d", i),
			"background": testLongBackground,
			"prompt":     fmt.Sprintf("Remove unused symbols %d", i),
		})
		if callErr != nil || out.Result.IsError {
			t.Fatalf("own_initiative #%d failed: res=%+v err=%v", i, out.Result, callErr)
		}
		var det SpawnToolDetails
		if err := json.Unmarshal(out.Result.Details, &det); err != nil || det.ProposalID == "" {
			t.Fatalf("invalid details for #%d: %s", i, string(out.Result.Details))
		}
		propIDs = append(propIDs, det.ProposalID)
	}
	fourthOut, _ := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "own_initiative",
		"title":      "Fourth suggestion",
		"summary":    "Should exceed cap",
		"context":    "fork",
		"prompt":     "Do extra work",
	})
	if !fourthOut.Result.IsError || !strings.Contains(fourthOut.Result.Content, "already suggested 3") {
		t.Fatalf("4th own_initiative must hit per-turn cap, got %+v", fourthOut.Result)
	}

	// 4. 跨会话隔离：其他会话不能冒充或撤回 sess-top 的提案。
	rawDismiss, _ := json.Marshal(map[string]any{"proposal_id": propIDs[0]})
	crossDismiss, _ := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool:      ToolDismissTask,
		SessionID: "sess-other",
		Input:     rawDismiss,
	})
	if !crossDismiss.Result.IsError {
		t.Fatalf("cross-session dismiss_task must fail, got %+v", crossDismiss.Result)
	}
	// 同会话撤回 propIDs[0] 成功并持久化进 KV dismissed 清单。
	ownDismiss, _ := h.CallTool(ToolDismissTask, map[string]any{"proposal_id": propIDs[0]})
	if ownDismiss.Result.IsError {
		t.Fatalf("same-session dismiss_task failed: %+v", ownDismiss.Result)
	}
	rawSettings, ok := h.StoreValue(kvKeySettings)
	if !ok || !strings.Contains(string(rawSettings), propIDs[0]) {
		t.Fatalf("dismissed proposal must be persisted in KV, got %s", string(rawSettings))
	}

	// 5. 切回人类回合：启动 propIDs[1] 成功，再次启动同一个 proposal_id 防重复启动（launchCount 不增加）。
	if _, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptPromptSubmit,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "sess-top",
		Payload:   json.RawMessage(`{"cause":"human"}`),
	}); err != nil {
		t.Fatalf("InterceptPromptSubmit human failed: %v", err)
	}
	start1, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":  "own_initiative",
		"proposal_id": propIDs[1],
	})
	if err != nil || start1.Result.IsError {
		t.Fatalf("starting propIDs[1] failed: res=%+v err=%v", start1.Result, err)
	}
	startDup, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":  "own_initiative",
		"proposal_id": propIDs[1],
	})
	if err != nil || startDup.Result.IsError || !strings.Contains(startDup.Result.Content, "Already started") {
		t.Fatalf("duplicate start must return Already started, got %+v err=%v", startDup.Result, err)
	}
	launchMu.Lock()
	gotLaunches := launchCount
	launchMu.Unlock()
	if gotLaunches != 1 {
		t.Fatalf("duplicate proposal start must not invoke Launch twice, got %d", gotLaunches)
	}

	// 6. 拨动时钟超过 7 天：未启动的 propIDs[2] 自动过期，禁止再启动。
	advance(ProposalTTL + time.Minute)
	expOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":  "own_initiative",
		"proposal_id": propIDs[2],
	})
	if err != nil || !expOut.Result.IsError || !strings.Contains(expOut.Result.Content, "expired") {
		t.Fatalf("proposal older than 7 days must fail as expired, got %+v err=%v", expOut.Result, err)
	}
}

func TestStreamedTitleExtractionAndContractSpecRepeatedRestart(t *testing.T) {
	if got := ExtractStreamedTitle(nil, `{"initiation":"own_initiative","title":"Refactor \"auth\"`); got != `Refactor "auth"` {
		t.Fatalf("ExtractStreamedTitle partial mismatch: %q", got)
	}
	if got := ExtractStreamedTitle(json.RawMessage(`{"title":"Clean API"}`), ""); got != "Clean API" {
		t.Fatalf("ExtractStreamedTitle full json mismatch: %q", got)
	}

	manifest, runStream := ContractSpec(pluginapi.Identity{ID: PluginID, Version: DefaultVersion}, &Settings{Offers: BoolPtr(true)})
	if manifest.ID != PluginID || runStream == nil {
		t.Fatalf("invalid ContractSpec result: %+v", manifest)
	}

	// 验证 ContractSpec 每次调用构造干净独立 Server，反复热停用重启无共享状态残留。
	for round := 0; round < 3; round++ {
		h2pR, h2pW := io.Pipe()
		p2hR, p2hW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runStream(ctx, h2pR, p2hW)
		}()
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		_ = p2hW.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("ContractSpec round %d did not exit cleanly", round)
		}
	}
}

func decodeLatestDocument(t *testing.T, pubs []pluginapi.UIPublishBody, surfaceID string) (uischema.Document, bool) {
	t.Helper()
	for i := len(pubs) - 1; i >= 0; i-- {
		if pubs[i].SurfaceID != surfaceID || len(pubs[i].Document) == 0 {
			continue
		}
		doc, err := uischema.DecodeDocument(pubs[i].Document)
		if err != nil {
			t.Fatalf("invalid published document for %q: %v", surfaceID, err)
		}
		return doc, true
	}
	return uischema.Document{}, false
}

func waitForPublishedDoc(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID, desc string,
	match func(doc uischema.Document) bool,
) uischema.Document {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pubs[i].SurfaceID != surfaceID || len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published document (%s): %v", desc, err)
			}
			if match(doc) {
				return doc
			}
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for published doc %q (%s), total=%d", surfaceID, desc, len(h.PublishedUIs()))
		case <-ticker.C:
		}
	}
}
