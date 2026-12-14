// launch_report_test.go 验证提案审批卡原子调用 host.Subsessions().Launch（含 worktree、模型/档位覆盖与失败无污染回滚）、
// offer 审批卡交互流、hand_off_to_session 及 turn.finished 自动 400 字摘要回传与归档。
package spawnsession

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestProposalApprovalLaunchWorktreeFailureRollbackAndRetry(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{ID: PluginID})

	var (
		mu         sync.Mutex
		launchReqs []pluginapi.SubsessionLaunchRequest
		failFirst  = true
	)
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-origin"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{
					"id":         "sess-origin",
					"title":      "Origin Feature",
					"cwd":        "/repo/app",
					"projectId":  "proj-main",
					"isTopLevel": true,
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action != pluginapi.SubsessionActionLaunch {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unexpected action")
			}
			var lr pluginapi.SubsessionLaunchRequest
			if err := json.Unmarshal(req.Payload, &lr); err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			mu.Lock()
			launchReqs = append(launchReqs, lr)
			shouldFail := failFirst
			failFirst = false
			mu.Unlock()
			if shouldFail {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "worktree init script failed")
			}
			raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
				OK:              true,
				SessionID:       "sess-child-1",
				ParentSessionID: lr.ParentSessionID,
				Title:           lr.Title,
				Name:            lr.Name,
				Model:           lr.Model,
				WorktreePath:    "/wt/clean-api",
				WorktreeBranch:  "plume/clean-api",
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 生成 own_initiative 提案并挂载 tool_card。
	propOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":   "own_initiative",
		"title":        "Refactor API Layer",
		"summary":      "Extract shared request helpers into an isolated branch.",
		"background":   testLongBackground,
		"prompt":       "Refactor request helpers and add unit tests.",
		"use_worktree": false,
	})
	if err != nil || propOut.Result.IsError {
		t.Fatalf("own_initiative failed: res=%+v err=%v", propOut.Result, err)
	}
	var propDet SpawnToolDetails
	if err := json.Unmarshal(propOut.Result.Details, &propDet); err != nil {
		t.Fatalf("unmarshal proposal details: %v", err)
	}

	cardSurf := "tool-card:" + propDet.ProposalID
	ctxRaw, _ := json.Marshal(map[string]any{"proposalId": propDet.ProposalID, "sessionId": "sess-origin"})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: cardSurf,
		SlotID:    SpawnToolCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "sess-origin",
		MountSeq:  7,
		Context:   ctxRaw,
	}); err != nil {
		t.Fatalf("MountUI proposal tool card failed: %v", err)
	}

	// 验证普通无提案卡片或已移除的 conversation_card 挂载不会伪造空白待审批卡。
	noPropCtx, _ := json.Marshal(map[string]any{"callId": "call-without-proposal", "sessionId": "sess-origin"})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "tool-card:no-proposal",
		SlotID:    SpawnToolCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "sess-origin",
		Context:   noPropCtx,
	}); err != nil {
		t.Fatalf("MountUI non-proposal tool card failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "conv-card:ordinary",
		SlotID:    SpawnToolCardSlotID,
		Kind:      pluginapi.UISlotConversationCard,
		SessionID: "sess-origin",
	}); err != nil {
		t.Fatalf("MountUI conversation card failed: %v", err)
	}
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == "tool-card:no-proposal" || pub.SurfaceID == "conv-card:ordinary" {
			t.Fatalf("non-proposal card mount must not publish placeholder card: %+v", pub)
		}
	}

	// 已移除的旧别名 RPC（proposal.start / session.open）必须返回 CodeNotFound。
	for _, obsolete := range []string{"proposal.start", "session.open"} {
		_, obsErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: cardSurf,
			Method:    obsolete,
			SessionID: "sess-origin",
		})
		var perr *pluginapi.Error
		if !errors.As(obsErr, &perr) || perr.Code != pluginapi.CodeNotFound {
			t.Fatalf("obsolete RPC %q must return CodeNotFound, got %v", obsolete, obsErr)
		}
	}

	// 2. 在卡片上勾选独立工作树、覆盖模型与思考档位，再点击批准启动；首次模拟宿主 Launch 失败。
	optArgs, _ := json.Marshal(map[string]any{
		"proposalId":     propDet.ProposalID,
		"useWorktree":    true,
		"model":          "claude-sonnet-4",
		"thinkingEffort": "high",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurf,
		Method:    rpcProposalOptions,
		SessionID: "sess-origin",
		Args:      optArgs,
	}); err != nil {
		t.Fatalf("proposal.update_options failed: %v", err)
	}

	approveArgs, _ := json.Marshal(map[string]any{"proposalId": propDet.ProposalID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurf,
		Method:    rpcProposalApprove,
		SessionID: "sess-origin",
		Args:      approveArgs,
	}); err == nil {
		t.Fatal("expected first proposal.approve to surface Launch failure")
	}

	// 核验失败后无状态污染：card.updated 携带匹配 MountSeq 与清晰错误，状态仍为 pending，未写入 startedSessionId。
	pubs := h.PublishedUIs()
	var (
		failedPub  pluginapi.UIPublishBody
		failedCard SpawnToolDetails
	)
	for i := len(pubs) - 1; i >= 0; i-- {
		if pubs[i].SurfaceID == cardSurf && len(pubs[i].Payload) > 0 {
			failedPub = pubs[i]
			_ = json.Unmarshal(pubs[i].Payload, &failedCard)
			break
		}
	}
	if failedPub.Event != cardEventUpdated || failedPub.MountSeq != 7 {
		t.Fatalf("expected card.updated with MountSeq=7, got event=%q mountSeq=%d", failedPub.Event, failedPub.MountSeq)
	}
	if failedCard.Status != string(ProposalPending) || failedCard.StartedSessionID != "" {
		t.Fatalf("failed launch must not pollute proposal state, got %+v", failedCard)
	}
	if !strings.Contains(failedCard.ErrorText, "worktree init script failed") {
		t.Fatalf("expected clear launch error echoed on card, got %+v", failedCard)
	}

	// 3. 重试批准启动成功，校验透传至 host.Subsessions().Launch 的完整参数（worktree/init/model/effort/reportBack）。
	rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurf,
		Method:    rpcProposalApprove,
		SessionID: "sess-origin",
		Args:      approveArgs,
	})
	if err != nil {
		t.Fatalf("retry proposal.approve failed: %v", err)
	}
	var okBody struct {
		OK             bool   `json:"ok"`
		SessionID      string `json:"sessionId"`
		WorktreePath   string `json:"worktreePath"`
		WorktreeBranch string `json:"worktreeBranch"`
	}
	if err := json.Unmarshal(rpcResp.Result, &okBody); err != nil || !okBody.OK || okBody.SessionID != "sess-child-1" {
		t.Fatalf("unexpected retry approve response: %s err=%v", string(rpcResp.Result), err)
	}

	mu.Lock()
	if len(launchReqs) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 launch attempts, got %d", len(launchReqs))
	}
	req := launchReqs[1]
	mu.Unlock()
	if !req.UseWorktree || !req.RunWorktreeInit || !req.ReportBack || !req.StartTurn {
		t.Fatalf("expected useWorktree/runWorktreeInit/reportBack/startTurn all true, got %+v", req)
	}
	if req.Model != "claude-sonnet-4" || req.ThinkingEffort != "high" || !req.PinModel {
		t.Fatalf("expected model/thinking overrides propagated, got %+v", req)
	}
	if req.ParentSessionID != "sess-origin" || req.ProjectID != "proj-main" || req.CWD != "/repo/app" {
		t.Fatalf("unexpected origin lineage on launch request: %+v", req)
	}
	if !strings.Contains(req.Prompt, "Background (from the session that started this one):") {
		t.Fatalf("fresh proposal must format FreshMessage prompt, got %q", req.Prompt)
	}

	// 4. 重复点击批准启动返回幂等 alreadyStarted，不再次调用 Launch。
	dupResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurf,
		Method:    rpcProposalApprove,
		SessionID: "sess-origin",
		Args:      approveArgs,
	})
	if err != nil || !strings.Contains(string(dupResp.Result), `"alreadyStarted":true`) {
		t.Fatalf("expected idempotent alreadyStarted, got %s err=%v", string(dupResp.Result), err)
	}
	mu.Lock()
	finalCalls := len(launchReqs)
	mu.Unlock()
	if finalCalls != 2 {
		t.Fatalf("idempotent re-approve must not invoke Launch again, got %d calls", finalCalls)
	}
}

func TestOfferTwoStepFlowAndHandOffLaunch(t *testing.T) {
	offerReady := make(chan PendingOffer, 2)
	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		withOfferPendingHook(func(o PendingOffer) {
			offerReady <- o
		}),
	)

	var (
		mu         sync.Mutex
		launchReqs []pluginapi.SubsessionLaunchRequest
	)
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-main"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{"id": "sess-main", "title": "Main", "cwd": "/repo", "isTopLevel": true, "canAutoSpawn": true},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "offer_pending" || req.Action == "offer_resolved" {
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
			}
			var lr pluginapi.SubsessionLaunchRequest
			_ = json.Unmarshal(req.Payload, &lr)
			mu.Lock()
			launchReqs = append(launchReqs, lr)
			idx := len(launchReqs)
			mu.Unlock()
			raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
				OK:        true,
				SessionID: "sess-spawned-" + string(rune('0'+idx)),
				Title:     lr.Title,
				Name:      lr.Name,
				Model:     lr.Model,
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	// 1. 发起两步法 initiation="offer"（首轮仅 title），由审批卡 RPC 批准并附带 worktree/model/effort 覆写。
	offerDone := make(chan plugintest.ToolCallOutcome, 1)
	offerErrCh := make(chan error, 1)
	go func() {
		out, err := h.CallTool(ToolSpawnSession, map[string]any{
			"initiation": "offer",
			"title":      "Audit SQL Queries",
		})
		offerErrCh <- err
		offerDone <- out
	}()

	var pending PendingOffer
	select {
	case pending = <-offerReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pending offer")
	}

	acceptArgs, _ := json.Marshal(map[string]any{
		"offerId":        pending.ID,
		"useWorktree":    true,
		"model":          "gpt-5",
		"thinkingEffort": "medium",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "req:" + pending.ID,
		Method:    rpcOfferAccept,
		SessionID: "sess-main",
		Args:      acceptArgs,
	}); err != nil {
		t.Fatalf("offer.accept RPC failed: %v", err)
	}

	if err := <-offerErrCh; err != nil {
		t.Fatalf("offer tool call error: %v", err)
	}
	step1 := <-offerDone
	if step1.Result.IsError || !strings.Contains(step1.Result.Content, pending.ID) {
		t.Fatalf("unexpected offer step1 output: %+v", step1.Result)
	}

	// 2. 二次带 proposal_id 补填简报（允许省略 title），自动继承用户批准时的 worktree/model/effort 覆写。
	step2, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation":  "offer",
		"proposal_id": pending.ID,
		"background":  testLongBackground,
		"prompt":      "Inspect all SQL queries for missing indexes.",
	})
	if err != nil || step2.Result.IsError {
		t.Fatalf("offer step2 failed: res=%+v err=%v", step2.Result, err)
	}

	// 3. hand_off_to_session 自动走 ForkFromSessionID + HandOffMessage。
	hoOut, err := h.CallTool(ToolHandOffToSession, map[string]any{
		"title":        "Finish Cache Migration",
		"plan":         "Step 1 done; wire LRU eviction and tests.",
		"use_worktree": true,
	})
	if err != nil || hoOut.Result.IsError {
		t.Fatalf("hand_off_to_session failed: res=%+v err=%v", hoOut.Result, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(launchReqs) != 2 {
		t.Fatalf("expected 2 launches (offer step2 + handoff), got %d", len(launchReqs))
	}
	if launchReqs[0].Title != "Audit SQL Queries" || !launchReqs[0].UseWorktree || launchReqs[0].Model != "gpt-5" || launchReqs[0].ThinkingEffort != "medium" {
		t.Fatalf("offer step2 launch request mismatch: %+v", launchReqs[0])
	}
	if launchReqs[1].ForkFromSessionID != "sess-main" || !strings.Contains(launchReqs[1].Prompt, "Remaining plan:") || !launchReqs[1].UseWorktree {
		t.Fatalf("handoff launch request mismatch: %+v", launchReqs[1])
	}
}

type sentReportBackReq struct {
	SessionID      string `json:"sessionId"`
	Outcome        string `json:"outcome"`
	Summary        string `json:"summary"`
	PeerReadOrigin bool   `json:"peerReadOrigin"`
}

func TestTurnFinishedReportBack400RunesAndAutoArchive(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{ID: PluginID})

	reportBackCh := make(chan sentReportBackReq, 4)
	archivedCh := make(chan string, 4)

	longReply := "结论：已完成全部索引重构与基准校验。" + strings.Repeat("详细变更记录与性能对比数据，", 45)
	if utf8.RuneCountInString(longReply) <= ReportMaxRunes {
		t.Fatalf("test fixture reply must exceed %d runes", ReportMaxRunes)
	}

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-src"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "messages" {
				raw, _ := json.Marshal(map[string]any{
					"messages": []map[string]any{
						{"role": "assistant", "text": longReply},
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			var in struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{
					"id":           firstNonEmpty(in.SessionID, req.SessionID),
					"title":        "Session " + firstNonEmpty(in.SessionID, req.SessionID),
					"isTopLevel":   true,
					"canAutoSpawn": true,
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case pluginapi.SubsessionActionLaunch:
				var lr pluginapi.SubsessionLaunchRequest
				_ = json.Unmarshal(req.Payload, &lr)
				raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
					OK:        true,
					SessionID: "sess-derived-1",
					Title:     lr.Title,
					Name:      lr.Name,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case pluginapi.SubsessionActionReport:
				return pluginapi.CapabilityResult{}, errors.New("fallback to session messages")
			case "report_back":
				var rb sentReportBackReq
				_ = json.Unmarshal(req.Payload, &rb)
				reportBackCh <- rb
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true,"reported":true}`)}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "report_back must not use PeerSessions().Send")
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsWrite, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "archive" {
				var in struct {
					SessionID string `json:"sessionId"`
					Archived  bool   `json:"archived"`
				}
				_ = json.Unmarshal(req.Payload, &in)
				if in.Archived {
					archivedCh <- firstNonEmpty(in.SessionID, req.SessionID)
				}
				raw, _ := json.Marshal(map[string]any{"ok": true})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported write action")
		}),
	)

	// 1. 源会话通过 user_asked 派生 sess-derived-1（绑定 ReportBack=true）。
	spawnOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "user_asked",
		"title":      "Rebuild Search Index",
		"context":    "fork",
		"prompt":     "Rebuild index and summarize results.",
	})
	if err != nil || spawnOut.Result.IsError {
		t.Fatalf("user_asked spawn failed: res=%+v err=%v", spawnOut.Result, err)
	}

	// 2. 派生会话调用 archive_session 仅登记当轮归档，绝不污染 link.AutoArchive。
	rawArchive, _ := json.Marshal(map[string]any{"reason": "index rebuilt"})
	archOut, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool:      ToolArchiveSession,
		SessionID: "sess-derived-1",
		Input:     rawArchive,
	})
	if err != nil || archOut.Result.IsError || archOut.Result.Terminate != "done" {
		t.Fatalf("archive_session failed: res=%+v err=%v", archOut.Result, err)
	}

	// 3. 取消回合：既不向源会话回传也不归档，且消耗当轮 pendingArchive 不污染后续轮次。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-cancel",
		SessionID: "sess-derived-1",
		TurnID:    "turn-cancel",
		Outcome:   pluginapi.OutcomeCancelled,
	}); err != nil {
		t.Fatalf("EmitHook cancelled turn error: %v", err)
	}
	if err := h.Ping(context.Background()); err != nil {
		t.Fatalf("Ping barrier after cancel failed: %v", err)
	}
	select {
	case msg := <-reportBackCh:
		t.Fatalf("cancelled turn must not send report, got %+v", msg)
	default:
	}
	select {
	case sid := <-archivedCh:
		t.Fatalf("cancelled turn must not archive session %q", sid)
	default:
	}

	// 4. 失败回合：经专用 report_back 回传 failed 摘要（截断至 <= 400 字），且不触发归档。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-fail",
		SessionID: "sess-derived-1",
		TurnID:    "turn-fail",
		Outcome:   pluginapi.OutcomeFailed,
	}); err != nil {
		t.Fatalf("EmitHook failed turn error: %v", err)
	}
	select {
	case rb := <-reportBackCh:
		if rb.SessionID != "sess-derived-1" || rb.Outcome != string(pluginapi.OutcomeFailed) {
			t.Fatalf("unexpected failed report_back request: %+v", rb)
		}
		if utf8.RuneCountInString(rb.Summary) > ReportMaxRunes {
			t.Fatalf("report summary must be <= %d runes, got %d: %q", ReportMaxRunes, utf8.RuneCountInString(rb.Summary), rb.Summary)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for failed turn report_back")
	}
	if err := h.Ping(context.Background()); err != nil {
		t.Fatalf("Ping barrier failed: %v", err)
	}
	select {
	case sid := <-archivedCh:
		t.Fatalf("failed turn must not archive session %q", sid)
	default:
	}

	// 5. 下一轮重新调用 archive_session 后正常完成：回传精炼摘要（<= 400 字）并触发当轮归档。
	if _, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool:      ToolArchiveSession,
		SessionID: "sess-derived-1",
		Input:     rawArchive,
	}); err != nil {
		t.Fatalf("second archive_session failed: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-done",
		SessionID: "sess-derived-1",
		TurnID:    "turn-done",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook completed turn error: %v", err)
	}
	select {
	case rb := <-reportBackCh:
		if rb.SessionID != "sess-derived-1" || rb.Outcome != string(pluginapi.OutcomeCompleted) {
			t.Fatalf("unexpected completed report_back request: %+v", rb)
		}
		if utf8.RuneCountInString(rb.Summary) > ReportMaxRunes || !strings.HasPrefix(rb.Summary, "结论：已完成") {
			t.Fatalf("completed report body invalid (runes=%d): %q", utf8.RuneCountInString(rb.Summary), rb.Summary)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for completed turn report_back")
	}
	select {
	case archivedSID := <-archivedCh:
		if archivedSID != "sess-derived-1" {
			t.Fatalf("expected sess-derived-1 archived, got %q", archivedSID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auto archive on completed turn")
	}
}

func TestOfferTimeoutExpiresCleanly(t *testing.T) {
	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		withOfferTimeout(15*time.Millisecond),
	)
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-timeout"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{"id": "sess-timeout", "isTopLevel": true, "canAutoSpawn": true},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)
	out, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "offer",
		"title":      "Check Disk Usage",
	})
	if err != nil {
		t.Fatalf("offer call transport error: %v", err)
	}
	if !out.Result.IsError || !strings.Contains(out.Result.Content, "expired") {
		t.Fatalf("expected expired offer error result, got %+v", out.Result)
	}
}

func TestSessionMetaParentIDAndSpawnedFromMetaCompat(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{ID: PluginID})
	reportBackCh := make(chan sentReportBackReq, 2)

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-child-wire"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			sid := firstNonEmpty(in.SessionID, req.SessionID)
			switch sid {
			case "sess-child-wire":
				// 仅返回 core/session/store.go 真实序列化键 parentId（无 parentSessionId、无 isTopLevel）。
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":       sid,
						"title":    "Subagent Child",
						"parentId": "sess-main-parent",
						"owner":    "plume.subagents",
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "sess-recovered-wire":
				// 仅返回 core/session/store.go 真实序列化键 spawnedFromMeta（无 spawnedFrom）。
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":    sid,
						"title": "Recovered Spawn",
						"spawnedFromMeta": map[string]any{
							"sessionId":  "sess-origin-wire",
							"callIn":     "sess-origin-wire",
							"name":       "recovered-spawn",
							"reportBack": true,
						},
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown session")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "report_back" {
				var rb sentReportBackReq
				_ = json.Unmarshal(req.Payload, &rb)
				reportBackCh <- rb
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true,"reported":true}`)}, nil
			}
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported")
		}),
	)

	// 1. 携带 parentId 的子会话调用 spawn_session 必须被拒绝。
	subOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "user_asked",
		"title":      "Forbidden Nested Spawn",
		"context":    "fork",
		"prompt":     "Do nested work.",
	})
	if err != nil {
		t.Fatalf("CallTool transport error: %v", err)
	}
	if !subOut.Result.IsError || !strings.Contains(subOut.Result.Content, "Only a main conversation") {
		t.Fatalf("expected parentId child session rejected, got %+v", subOut.Result)
	}

	// 2. 无内存链路缓存时，turn.finished 通过 sessions.read/get 的 spawnedFromMeta 主路径恢复并经 report_back 回传源会话。
	payload, _ := json.Marshal(map[string]any{"summary": "Recovered report via spawnedFromMeta."})
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev-recover-wire",
		SessionID: "sess-recovered-wire",
		TurnID:    "turn-1",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   payload,
	}); err != nil {
		t.Fatalf("EmitHook recover failed: %v", err)
	}

	select {
	case rb := <-reportBackCh:
		if rb.SessionID != "sess-recovered-wire" || !strings.Contains(rb.Summary, "Recovered report via spawnedFromMeta.") {
			t.Fatalf("unexpected recovered report_back: %+v", rb)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for recovered report from spawnedFromMeta")
	}
}

func TestReportBackLongHistoryOver20MessagesTailExtraction(t *testing.T) {
	allMsgs := make([]map[string]any, 0, 36)
	for i := 0; i < 18; i++ {
		allMsgs = append(allMsgs,
			map[string]any{"role": "user", "text": "question"},
			map[string]any{"role": "assistant", "text": "old reply #" + string(rune('A'+i))},
		)
	}
	latestReply := "FINAL_TAIL_ASSISTANT_REPLY_36"
	allMsgs[len(allMsgs)-1]["text"] = latestReply

	t.Run("prefers_peer_tail_read", func(t *testing.T) {
		srv, _ := NewServer(pluginapi.Identity{ID: PluginID})
		var (
			mu          sync.Mutex
			peerReads   []pluginapi.PeerReadRequest
			msgReadHits int
		)
		sentCh := make(chan sentReportBackReq, 2)

		h := plugintest.New(t, srv,
			plugintest.WithAllCapabilities(),
			plugintest.WithSessionID("sess-tail-origin"),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				if req.Action == "messages" {
					mu.Lock()
					msgReadHits++
					mu.Unlock()
					raw, _ := json.Marshal(map[string]any{"messages": allMsgs[:20], "total": len(allMsgs), "offset": 0, "limit": 20, "hasMore": true})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":    "sess-tail-child",
						"title": "Long History Child",
						"spawnedFromMeta": map[string]any{
							"sessionId":  "sess-tail-origin",
							"reportBack": true,
						},
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				if req.Action == "report_back" {
					var rb sentReportBackReq
					_ = json.Unmarshal(req.Payload, &rb)
					sentCh <- rb
					return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true,"reported":true}`)}, nil
				}
				return pluginapi.CapabilityResult{}, errors.New("force tail fallback")
			}),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				if req.Action == "read" {
					var rr pluginapi.PeerReadRequest
					_ = json.Unmarshal(req.Payload, &rr)
					mu.Lock()
					peerReads = append(peerReads, rr)
					mu.Unlock()
					raw, _ := json.Marshal(pluginapi.PeerReadResponse{
						Messages: []pluginapi.PeerReadMessage{
							{Role: "assistant", Text: latestReply},
						},
					})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported")
			}),
		)

		if err := h.EmitHook(pluginapi.HookEvent{
			Name:      pluginapi.EventTurnFinished,
			EventID:   "ev-tail-peer",
			SessionID: "sess-tail-child",
			TurnID:    "turn-36",
			Outcome:   pluginapi.OutcomeCompleted,
		}); err != nil {
			t.Fatalf("EmitHook failed: %v", err)
		}

		select {
		case rb := <-sentCh:
			if !strings.Contains(rb.Summary, latestReply) {
				t.Fatalf("expected latest tail reply %q, got %q", latestReply, rb.Summary)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for report_back")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(peerReads) != 1 || peerReads[0].Start != "tail" || msgReadHits != 0 {
			t.Fatalf("expected PeerSessions().Read(Start:\"tail\") before sessions.read/messages, peerReads=%+v msgReadHits=%d", peerReads, msgReadHits)
		}
	})

	t.Run("messages_fallback_fetches_tail_page_by_total", func(t *testing.T) {
		srv, _ := NewServer(pluginapi.Identity{ID: PluginID})
		var (
			mu      sync.Mutex
			offsets []int
		)
		sentCh := make(chan sentReportBackReq, 2)

		h := plugintest.New(t, srv,
			plugintest.WithAllCapabilities(),
			plugintest.WithSessionID("sess-page-origin"),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				if req.Action == "messages" {
					var in struct {
						Limit  int `json:"limit"`
						Offset int `json:"offset"`
					}
					_ = json.Unmarshal(req.Payload, &in)
					mu.Lock()
					offsets = append(offsets, in.Offset)
					mu.Unlock()
					limit := in.Limit
					if limit <= 0 {
						limit = 20
					}
					start := min(max(in.Offset, 0), len(allMsgs))
					end := min(start+limit, len(allMsgs))
					raw, _ := json.Marshal(map[string]any{
						"messages": allMsgs[start:end],
						"total":    len(allMsgs),
						"limit":    limit,
						"offset":   start,
						"hasMore":  end < len(allMsgs),
					})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id":    "sess-page-child",
						"title": "Paged History Child",
						"spawnedFromMeta": map[string]any{
							"sessionId":  "sess-page-origin",
							"reportBack": true,
						},
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				if req.Action == "report_back" {
					var rb sentReportBackReq
					_ = json.Unmarshal(req.Payload, &rb)
					sentCh <- rb
					return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true,"reported":true}`)}, nil
				}
				return pluginapi.CapabilityResult{}, errors.New("force messages fallback")
			}),
			plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "peer read unavailable")
			}),
		)

		if err := h.EmitHook(pluginapi.HookEvent{
			Name:      pluginapi.EventTurnFinished,
			EventID:   "ev-tail-page",
			SessionID: "sess-page-child",
			TurnID:    "turn-36",
			Outcome:   pluginapi.OutcomeCompleted,
		}); err != nil {
			t.Fatalf("EmitHook failed: %v", err)
		}

		select {
		case rb := <-sentCh:
			if !strings.Contains(rb.Summary, latestReply) {
				t.Fatalf("expected tail-page latest reply %q (not stale head reply), got %q", latestReply, rb.Summary)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for paged fallback report_back")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(offsets) < 2 || offsets[0] != 0 || offsets[1] != len(allMsgs)-20 {
			t.Fatalf("expected second messages fetch at tail offset %d, got offsets=%v", len(allMsgs)-20, offsets)
		}
	})
}
