// mustfix_regression_test.go 覆盖 Stage 3.5 修复的 spawnsession 全部关键回归点：
// fail-closed 自动派生、session.closed 保留挂起 Offer 与 links、按 TurnID 限 3 次与历史恢复、
// archive_session 不污染 AutoArchive、*string 重置模型/思考、Offer 审批队列入队与结案、
// 环境区 ForkedFrom 合并且无 16 条截断、以及 Cmd+K 关联会话跳转命令（零 time.Sleep）。
package spawnsession

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestCheckCanAutoSpawnFailClosed(t *testing.T) {
	cases := []struct {
		name        string
		sessPayload map[string]any
		wantErr     bool
	}{
		{
			name: "missing canAutoSpawn fails closed",
			sessPayload: map[string]any{
				"id": "sess-1", "title": "Origin", "isTopLevel": true,
			},
			wantErr: true,
		},
		{
			name: "non-human peer cause fails closed",
			sessPayload: map[string]any{
				"id": "sess-1", "title": "Origin", "isTopLevel": true,
				"canAutoSpawn": false, "turnCause": "peer",
			},
			wantErr: true,
		},
		{
			name: "explicit human cause allowed",
			sessPayload: map[string]any{
				"id": "sess-1", "title": "Origin", "isTopLevel": true,
				"canAutoSpawn": true, "turnCause": "human",
			},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := NewServer(pluginapi.Identity{ID: PluginID})
			h := plugintest.New(t, srv,
				plugintest.WithAllCapabilities(),
				plugintest.WithSessionID("sess-1"),
				plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
					raw, _ := json.Marshal(map[string]any{"session": tc.sessPayload})
					return pluginapi.CapabilityResult{Data: raw}, nil
				}),
				plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
					if req.Action == pluginapi.SubsessionActionLaunch {
						raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
							OK: true, SessionID: "sess-child", ParentSessionID: "sess-1", Title: "T",
						})
						return pluginapi.CapabilityResult{Data: raw}, nil
					}
					return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
				}),
			)
			out, err := h.CallTool(ToolSpawnSession, map[string]any{
				"initiation": "user_asked",
				"title":      "Check auto spawn",
				"background": testLongBackground,
				"prompt":     "Do work",
			})
			if err != nil {
				t.Fatalf("CallTool transport err: %v", err)
			}
			if tc.wantErr && !out.Result.IsError {
				t.Fatalf("expected fail-closed error, got success: %+v", out.Result)
			}
			if !tc.wantErr && out.Result.IsError {
				t.Fatalf("expected allowed launch, got error: %+v", out.Result)
			}
		})
	}
}

func TestSessionClosedPreservesOfferAndLinksWhileDeletedCleansUp(t *testing.T) {
	offerReady := make(chan PendingOffer, 2)
	var (
		mu          sync.Mutex
		offerEvents []string
	)
	var svc *spawnService
	srv, _ := newServerWithOptions(
		pluginapi.Identity{ID: PluginID},
		nil,
		func(s *spawnService) { svc = s },
		withOfferPendingHook(func(o PendingOffer) {
			offerReady <- o
		}),
	)

	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-origin"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"session": map[string]any{
					"id": "sess-origin", "title": "Origin", "isTopLevel": true,
					"canAutoSpawn": true, "turnCause": "human",
				},
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			mu.Lock()
			offerEvents = append(offerEvents, req.Action)
			mu.Unlock()
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)

	svc.mu.Lock()
	svc.links["sess-child-keep"] = SpawnLink{
		ChildSessionID:  "sess-child-keep",
		OriginSessionID: "sess-origin",
		Title:           "Running Sibling",
		Status:          "running",
	}
	svc.mu.Unlock()

	doneCh := make(chan plugintest.ToolCallOutcome, 1)
	go func() {
		out, _ := h.CallTool(ToolSpawnSession, map[string]any{
			"initiation": "offer",
			"title":      "Offer Surviving Tab Switch",
			"summary":    "Must survive session.closed",
			"background": testLongBackground,
			"prompt":     "Investigate issue",
		})
		doneCh <- out
	}()

	pending := <-offerReady

	// 1. 切页触发 session.closed（来源与子会话均切走）：不得取消挂起 Offer，不得删除 s.links。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionClosed,
		EventID:   "ev-closed-1",
		SessionID: "sess-origin",
	}); err != nil {
		t.Fatalf("emit session.closed origin: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionClosed,
		EventID:   "ev-closed-2",
		SessionID: "sess-child-keep",
	}); err != nil {
		t.Fatalf("emit session.closed child: %v", err)
	}
	svc.mu.Lock()
	_, offerStillPending := svc.pendingOffers[pending.ID]
	_, linkStillExists := svc.links["sess-child-keep"]
	svc.mu.Unlock()
	if !offerStillPending || !linkStillExists {
		t.Fatalf("session.closed must preserve pending offer (%v) and links (%v)", offerStillPending, linkStillExists)
	}

	// 2. 删除触发 session.deleted：必须取消来源挂起 Offer 并清理被删子会话的 link。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-1",
		SessionID: "sess-origin",
	}); err != nil {
		t.Fatalf("emit session.deleted origin: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-2",
		SessionID: "sess-child-keep",
	}); err != nil {
		t.Fatalf("emit session.deleted child: %v", err)
	}
	res := <-doneCh
	if !strings.Contains(res.Result.Content, "declined") && !res.Result.IsError {
		t.Logf("offer terminated after session.deleted: %+v", res.Result)
	}
	svc.mu.Lock()
	_, offerAfterDel := svc.pendingOffers[pending.ID]
	_, linkAfterDel := svc.links["sess-child-keep"]
	svc.mu.Unlock()
	if offerAfterDel || linkAfterDel {
		t.Fatalf("session.deleted must clean up offer (%v) and links (%v)", offerAfterDel, linkAfterDel)
	}

	mu.Lock()
	gotActions := append([]string(nil), offerEvents...)
	mu.Unlock()
	hasPending, hasResolved := false, false
	for _, a := range gotActions {
		if a == "offer_pending" {
			hasPending = true
		}
		if a == "offer_resolved" {
			hasResolved = true
		}
	}
	if !hasPending || !hasResolved {
		t.Fatalf("expected offer_pending and offer_resolved calls, got %v", gotActions)
	}
}

func TestTurnLimitResetOptionsArchiveHistoryRecoveryEnvAndCmdK(t *testing.T) {
	var svc *spawnService
	srv, _ := newServerWithOptions(pluginapi.Identity{ID: PluginID}, nil, func(s *spawnService) { svc = s })

	// 构造历史消息：1 条待恢复 spawn_session、1 条被 dismiss_task 撤回的提案，以及 18 条 ForkedFrom 关联会话。
	histMsgs := []map[string]any{
		{
			"role":      "assistant",
			"createdAt": int64(100),
			"content": []map[string]any{
				{
					"type": "tool_use",
					"id":   "call-hist-1",
					"name": "plume.spawn-session/spawn_session",
					"input": map[string]any{
						"initiation": "own_initiative",
						"title":      "Recovered Task",
						"summary":    "Recovered summary",
						"background": testLongBackground,
						"prompt":     "Do recovered work",
					},
				},
				{
					"type": "tool_use",
					"id":   "call-hist-withdrawn",
					"name": "plume.spawn-session/spawn_session",
					"input": map[string]any{
						"initiation": "own_initiative",
						"title":      "Withdrawn Task",
						"summary":    "Will be dismissed",
						"background": testLongBackground,
						"prompt":     "Never run",
					},
				},
				{
					"type": "tool_use",
					"id":   "call-dismiss-1",
					"name": "plume.spawn-session/dismiss_task",
					"input": map[string]any{
						"proposal_id": "call-hist-withdrawn",
					},
				},
				{
					"type": "tool_use",
					"id":   "call-handoff-hist",
					"name": "plume.spawn-session/hand_off_to_session",
					"input": map[string]any{
						"title": "Historical Handoff",
					},
				},
			},
		},
		{
			"role":      "user",
			"createdAt": int64(150),
			"content": []map[string]any{
				{"type": "text", "text": "Start a brand new user turn"},
			},
		},
	}

	listedSessions := make([]map[string]any, 0, 20)
	listedSessions = append(listedSessions, map[string]any{
		"id":    "sess-handoff-target",
		"title": "Historical Handoff",
		"spawnedFromMeta": map[string]any{
			"sessionId":  "sess-origin",
			"toolCallId": "call-handoff-hist",
		},
	})
	for i := 1; i <= 18; i++ {
		listedSessions = append(listedSessions, map[string]any{
			"id":         fmt.Sprintf("sess-fork-%02d", i),
			"title":      fmt.Sprintf("Fork Child %02d", i),
			"forkedFrom": "sess-origin",
			"status":     "idle",
		})
	}

	var lastLaunchReq pluginapi.SubsessionLaunchRequest
	h := plugintest.New(t, srv,
		plugintest.WithAllCapabilities(),
		plugintest.WithSessionID("sess-origin"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "messages":
				raw, _ := json.Marshal(map[string]any{"messages": histMsgs, "hasMore": false})
				return pluginapi.CapabilityResult{Data: raw}, nil
			case "list":
				raw, _ := json.Marshal(map[string]any{"sessions": listedSessions, "hasMore": false})
				return pluginapi.CapabilityResult{Data: raw}, nil
			default:
				raw, _ := json.Marshal(map[string]any{
					"session": map[string]any{
						"id": "sess-origin", "title": "Origin", "cwd": "/repo/app",
						"projectId": "proj-1", "isTopLevel": true, "createdAt": int64(200),
						"worktreeSupported": true, "canAutoSpawn": true, "turnCause": "human",
					},
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsSubsession, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == pluginapi.SubsessionActionLaunch {
				_ = json.Unmarshal(req.Payload, &lastLaunchReq)
				raw, _ := json.Marshal(pluginapi.SubsessionLaunchResponse{
					OK: true, SessionID: "sess-new-child", ParentSessionID: "sess-origin", Title: lastLaunchReq.Title,
				})
				return pluginapi.CapabilityResult{Data: raw}, nil
			}
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true}`)}, nil
		}),
	)

	// 1. 按 TurnID 限 3 次：turn-A 连续 3 次成功、第 4 次拒；切到 turn-B 后恢复额度。
	svc.recordTurnStartFromPayload("sess-origin", json.RawMessage(`{"turnId":"turn-A","canAutoSpawn":true,"turnCause":"human"}`))
	var firstPropID string
	for i := 1; i <= 3; i++ {
		out, err := h.CallTool(ToolSpawnSession, map[string]any{
			"initiation": "own_initiative",
			"title":      fmt.Sprintf("Proposal A%d", i),
			"summary":    "Summary",
			"background": testLongBackground,
			"prompt":     "Do task",
		})
		if err != nil || out.Result.IsError {
			t.Fatalf("turn-A proposal %d failed: %+v err=%v", i, out.Result, err)
		}
		if i == 1 {
			var det SpawnToolDetails
			_ = json.Unmarshal(out.Result.Details, &det)
			firstPropID = det.ProposalID
		}
	}
	overOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "own_initiative",
		"title":      "Proposal A4 Over Limit",
		"summary":    "Summary",
		"background": testLongBackground,
		"prompt":     "Do task",
	})
	if err != nil || !overOut.Result.IsError {
		t.Fatalf("4th own_initiative in same turn must fail, got %+v err=%v", overOut.Result, err)
	}
	svc.recordTurnStartFromPayload("sess-origin", json.RawMessage(`{"turnId":"turn-B","canAutoSpawn":true,"turnCause":"human"}`))
	turnBOut, err := h.CallTool(ToolSpawnSession, map[string]any{
		"initiation": "own_initiative",
		"title":      "Proposal B1 New Turn",
		"summary":    "Summary",
		"background": testLongBackground,
		"prompt":     "Do task",
	})
	if err != nil || turnBOut.Result.IsError {
		t.Fatalf("new turn-B must reset 3-proposal cap, got %+v err=%v", turnBOut.Result, err)
	}

	// 2. *string 重置模型与思考档位：先覆盖再显式置 ""，最终 Launch 必须为空字符串。
	setArgs, _ := json.Marshal(map[string]any{
		"proposalId": firstPropID, "model": "claude-opus-4", "thinkingEffort": "high",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-1", Method: rpcProposalOptions, SessionID: "sess-origin", Args: setArgs,
	}); err != nil {
		t.Fatalf("set options: %v", err)
	}
	resetArgs, _ := json.Marshal(map[string]any{
		"proposalId": firstPropID, "model": "", "thinkingEffort": "",
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-1", Method: rpcProposalOptions, SessionID: "sess-origin", Args: resetArgs,
	}); err != nil {
		t.Fatalf("reset options: %v", err)
	}
	approveArgs, _ := json.Marshal(map[string]any{"proposalId": firstPropID})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "surf-1", Method: rpcProposalApprove, SessionID: "sess-origin", Args: approveArgs,
	}); err != nil {
		t.Fatalf("approve after reset: %v", err)
	}
	if lastLaunchReq.Model != "" || lastLaunchReq.ThinkingEffort != "" || lastLaunchReq.PinModel {
		t.Fatalf("explicit empty reset must clear model/effort overrides, got %+v", lastLaunchReq)
	}

	// 3. archive_session 只置当轮 pendingArchive，不污染长期 link.AutoArchive。
	svc.mu.Lock()
	svc.links["sess-sub-arch"] = SpawnLink{
		ChildSessionID:  "sess-sub-arch",
		OriginSessionID: "sess-origin",
		Status:          "running",
		AutoArchive:     false,
	}
	svc.mu.Unlock()
	archOut, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-arch",
		Tool:      ToolArchiveSession,
		SessionID: "sess-sub-arch",
		Input:     json.RawMessage(`{"reason":"done for now"}`),
	})
	if err != nil || archOut.Result.IsError {
		t.Fatalf("archive_session failed: %+v err=%v", archOut.Result, err)
	}
	svc.mu.Lock()
	gotPendingArch := svc.pendingArchive["sess-sub-arch"]
	gotLinkAutoArch := svc.links["sess-sub-arch"].AutoArchive
	svc.mu.Unlock()
	if !gotPendingArch || gotLinkAutoArch {
		t.Fatalf("archive_session must set pendingArchive=true without mutating link.AutoArchive (pending=%v auto=%v)", gotPendingArch, gotLinkAutoArch)
	}

	// 4. 历史提案 + dismiss_task 恢复 + HandOff 按 ToolCallID 查找目标会话回退。
	svc.recoverSessionHistory(context.Background(), svc.resolveHost(nil), "sess-origin")
	svc.mu.Lock()
	recProp, hasRec := svc.proposals["call-hist-1"]
	wdProp, hasWd := svc.proposals["call-hist-withdrawn"]
	svc.mu.Unlock()
	if !hasRec || recProp.Status != ProposalPending {
		t.Fatalf("expected recovered pending proposal, got %+v ok=%v", recProp, hasRec)
	}
	if !hasWd || wdProp.Status != ProposalWithdrawn {
		t.Fatalf("expected recovered withdrawn proposal via dismiss_task, got %+v ok=%v", wdProp, hasWd)
	}
	hoDet, ok := svc.resolveHandOffDetailsForMount(context.Background(), svc.resolveHost(nil), mountedCard{
		SessionID:  "sess-origin",
		ProposalID: "call-handoff-hist",
		ToolName:   ToolHandOffToSession,
		RawContext: json.RawMessage(`{"callId":"call-handoff-hist"}`),
	})
	if !ok || hoDet.StartedSessionID != "sess-handoff-target" {
		t.Fatalf("expected handoff ToolCallID fallback to sess-handoff-target, got %+v ok=%v", hoDet, ok)
	}

	// 5. 环境区合并 ForkedFrom、突破 16 条截断并显示等待审批状态。
	svc.mu.Lock()
	svc.links["sess-wait-1"] = SpawnLink{
		ChildSessionID:  "sess-wait-1",
		OriginSessionID: "sess-origin",
		Title:           "Needs Approval",
		Status:          "running",
		WaitingApproval: true,
	}
	svc.mu.Unlock()
	children := svc.collectEnvironmentChildren(context.Background(), svc.resolveHost(nil), "sess-origin")
	doc, _ := buildEnvironmentSectionDocument("zh-Hans", children)
	rawDoc, _ := json.Marshal(doc)
	docStr := string(rawDoc)
	if !strings.Contains(docStr, "Fork Child 18") || !strings.Contains(docStr, "Needs Approval") {
		t.Fatalf("environment section must include >16 forked children and waiting-approval child: %s", docStr)
	}

	// 6. Cmd+K 动态命令列表与跳转指令。
	decls, err := svc.handleCommandList(context.Background(), svc.resolveHost(nil))
	if err != nil {
		t.Fatalf("handleCommandList: %v", err)
	}
	foundViewLinked, foundDynamicOpen := false, false
	for _, d := range decls {
		if d.Name == CmdViewLinked {
			foundViewLinked = true
		}
		if d.Name == CmdOpenPrefix+"1" {
			foundDynamicOpen = true
		}
	}
	if !foundViewLinked || !foundDynamicOpen {
		t.Fatalf("expected CmdViewLinked and dynamic child open command, got %+v", decls)
	}
	cmdResp, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command:   CmdViewLinked,
		SessionID: "sess-origin",
	})
	if err != nil || !cmdResp.Handled || !strings.Contains(string(cmdResp.Data), `"action":"open_session"`) {
		t.Fatalf("unexpected view-linked command resp: %+v err=%v", cmdResp, err)
	}
}
