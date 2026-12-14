// worktree_collab_subsessions_collab_test.go 覆盖 Stage 3.5 修复的会话详情扩展、同伴回执同步与限流计数、
// Fork 按 ToolCallID 截断与剥离未配对 tool_use、report_back 直连 CollabHub 及 Offer 审批队列钩子（零 time.Sleep）。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/runtime/capimpl"
)

type stubProjectsSessionOps struct {
	fakeSessionOps
	projects any
}

func (s *stubProjectsSessionOps) ListProjects(_ context.Context) (any, error) {
	return s.projects, nil
}

type noopWorktreeOps struct{}

func (noopWorktreeOps) Status(context.Context, pluginapi.WorktreeStatusRequest) (pluginapi.WorktreeStatusResponse, error) {
	return pluginapi.WorktreeStatusResponse{}, nil
}
func (noopWorktreeOps) List(context.Context, pluginapi.WorktreeListRequest) (pluginapi.WorktreeListResponse, error) {
	return pluginapi.WorktreeListResponse{}, nil
}
func (noopWorktreeOps) GetConfig(context.Context) (pluginapi.WorktreeConfigResponse, error) {
	return pluginapi.WorktreeConfigResponse{}, nil
}
func (noopWorktreeOps) SaveConfig(context.Context, pluginapi.WorktreeSaveConfigRequest) (pluginapi.WorktreeConfigResponse, error) {
	return pluginapi.WorktreeConfigResponse{}, nil
}
func (noopWorktreeOps) SetProjectPick(context.Context, pluginapi.WorktreeSetProjectPickRequest) (pluginapi.WorktreeSetProjectPickResponse, error) {
	return pluginapi.WorktreeSetProjectPickResponse{}, nil
}
func (noopWorktreeOps) Sync(context.Context, pluginapi.WorktreeSyncRequest) (pluginapi.WorktreeSyncResponse, error) {
	return pluginapi.WorktreeSyncResponse{}, nil
}
func (noopWorktreeOps) Merge(context.Context, pluginapi.WorktreeMergeRequest) (pluginapi.WorktreeMergeResponse, error) {
	return pluginapi.WorktreeMergeResponse{}, nil
}
func (noopWorktreeOps) Remove(context.Context, pluginapi.WorktreeRemoveRequest) (pluginapi.WorktreeRemoveResponse, error) {
	return pluginapi.WorktreeRemoveResponse{}, nil
}
func (noopWorktreeOps) Clean(context.Context, pluginapi.WorktreeCleanRequest) (pluginapi.WorktreeCleanResponse, error) {
	return pluginapi.WorktreeCleanResponse{}, nil
}

type noopDeliveryTimer struct{}

func (noopDeliveryTimer) Stop() bool { return true }

func TestSessionReadGetMustFixFields(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)

	sess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-alpha",
		CWD:       "/repo/alpha",
		Title:     "Review Plan Session",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	noProjSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		CWD:   "/repo/alpha",
		Title: "Scratch Session",
	})
	if err != nil {
		t.Fatalf("create scratch session: %v", err)
	}
	if err := store.SaveContext(ctx, sess.ID, session.ContextRecord{PlanMode: true}); err != nil {
		t.Fatalf("SaveContext: %v", err)
	}
	longPlan := strings.Repeat("甲", 4205)
	planRaw, _ := json.Marshal(workflow.PlanDetails{
		Title:  "Refactor Core",
		File:   "plans/refactor.md",
		Status: "approved",
		Plan:   longPlan,
		Notes:  "keep backward compat",
	})
	if err := store.Append(ctx, sess.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:    "tool_result",
			Name:    "submit_plan",
			Result:  "approved",
			Details: planRaw,
		}},
		Timestamp: 10,
	}); err != nil {
		t.Fatalf("append plan: %v", err)
	}

	causes := delivery.NewCauseTracker()
	causes.SetCause(sess.ID, delivery.TurnCause{By: delivery.CauseHuman})
	causes.SetCause(noProjSess.ID, delivery.TurnCause{By: delivery.CausePeer})

	peerOps := &fakePeerOps{
		liveByID: map[string]PeerLiveInfo{
			sess.ID: {Running: true},
		},
	}
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store: store,
		SessionOps: &stubProjectsSessionOps{
			projects: []map[string]string{{"id": "proj-alpha", "name": "Plume Core"}},
		},
		PeerOps:      peerOps,
		CauseTracker: causes,
		WorktreeOps:  noopWorktreeOps{},
		CommonDirFn: func(_ context.Context, cwd string) (string, error) {
			if cwd == "/repo/alpha" {
				return "/repo/alpha/.git", nil
			}
			return "", errors.New("not a git repo")
		},
	})
	caller := testPeerCaller("plume.review")

	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", sess.ID, map[string]any{"sessionId": sess.ID})
	if err != nil {
		t.Fatalf("sessions.read/get failed: %v", err)
	}
	var got struct {
		Session struct {
			ProjectName       string `json:"projectName"`
			ApprovedPlanBody  string `json:"approvedPlanBody"`
			ApprovedPlanNotes string `json:"approvedPlanNotes"`
			CanAutoSpawn      *bool  `json:"canAutoSpawn"`
			TurnCause         string `json:"turnCause"`
			WorktreeSupported *bool  `json:"worktreeSupported"`
			PlanMode          bool   `json:"planMode"`
			Running           bool   `json:"running"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal get resp: %v", err)
	}
	if got.Session.ProjectName != "Plume Core" {
		t.Fatalf("projectName = %q, want Plume Core", got.Session.ProjectName)
	}
	if len([]rune(got.Session.ApprovedPlanBody)) != sessMaxApprovedPlanBody {
		t.Fatalf("approvedPlanBody runes = %d, want %d", len([]rune(got.Session.ApprovedPlanBody)), sessMaxApprovedPlanBody)
	}
	if got.Session.ApprovedPlanNotes != "keep backward compat" {
		t.Fatalf("approvedPlanNotes = %q", got.Session.ApprovedPlanNotes)
	}
	if got.Session.CanAutoSpawn == nil || !*got.Session.CanAutoSpawn || got.Session.TurnCause != string(delivery.CauseHuman) {
		t.Fatalf("unexpected human auto-spawn meta: can=%v cause=%q", got.Session.CanAutoSpawn, got.Session.TurnCause)
	}
	if got.Session.WorktreeSupported == nil || !*got.Session.WorktreeSupported {
		t.Fatalf("expected worktreeSupported=true, got %v", got.Session.WorktreeSupported)
	}
	if !got.Session.PlanMode || !got.Session.Running {
		t.Fatalf("expected planMode=true and running=true, got %+v", got.Session)
	}

	raw2, err := invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", noProjSess.ID, map[string]any{"sessionId": noProjSess.ID})
	if err != nil {
		t.Fatalf("sessions.read/get scratch failed: %v", err)
	}
	var got2 struct {
		Session struct {
			CanAutoSpawn      *bool  `json:"canAutoSpawn"`
			TurnCause         string `json:"turnCause"`
			WorktreeSupported *bool  `json:"worktreeSupported"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw2, &got2); err != nil {
		t.Fatalf("unmarshal scratch resp: %v", err)
	}
	if got2.Session.CanAutoSpawn == nil || *got2.Session.CanAutoSpawn || got2.Session.TurnCause != string(delivery.CausePeer) {
		t.Fatalf("peer turn must not allow auto spawn: %+v", got2.Session)
	}
	if got2.Session.WorktreeSupported == nil || *got2.Session.WorktreeSupported {
		t.Fatalf("scratch session without projectId must report worktreeSupported=false, got %v", got2.Session.WorktreeSupported)
	}
}

func TestPeerSessionsMarkRepliedStatsAndSideChatLabel(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)
	sA, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", Title: "Alpha"})
	if err != nil {
		t.Fatalf("create sA: %v", err)
	}
	sB, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "p1",
		Title:     "Beta",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  sA.ID,
			ToolCallID: "call-sb",
			ReportBack: true,
		},
	})
	if err != nil {
		t.Fatalf("create sB: %v", err)
	}

	ledger := delivery.NewLetterLedger()
	pacer := guard.NewPeerPacer()
	peerOps := &fakePeerOps{deliverHandle: true}

	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:        store,
		LetterLedger: ledger,
		PeerPacer:    pacer,
		PeerOps:      peerOps,
	})

	// 1. side-chat 通道发信必须自动追加「（侧边聊天）」后缀，且在 pacer 记账。
	sideCaller := testPeerCaller("plume.side-chat")
	if _, err := invokeSess(t, router, sideCaller, pluginapi.CapSessionPeer, "send", sA.ID, map[string]any{
		"sessionId": sA.ID,
		"to":        sB.ID,
		"message":   "please check tests",
	}); err != nil {
		t.Fatalf("side-chat peer send failed: %v", err)
	}
	peerOps.mu.Lock()
	if len(peerOps.delivered) != 1 || !strings.HasSuffix(peerOps.delivered[0].FromLabel, "（侧边聊天）") {
		got := peerOps.delivered
		peerOps.mu.Unlock()
		t.Fatalf("expected side-chat FromLabel suffix, got %+v", got)
	}
	letterID := peerOps.delivered[0].ID
	peerOps.mu.Unlock()

	// 2. stats 返回 activePairs=1 与 maxPairs=256。
	sessCaller := testPeerCaller("plume.sessions")
	statsRaw, err := invokeSess(t, router, sessCaller, pluginapi.CapSessionPeer, PeerActionStats, sA.ID, map[string]any{})
	if err != nil {
		t.Fatalf("peer stats failed: %v", err)
	}
	var statsResp PeerStatsResponse
	if err := json.Unmarshal(statsRaw, &statsResp); err != nil {
		t.Fatalf("unmarshal stats: %v", err)
	}
	if statsResp.ActivePairs != 1 || statsResp.MaxPairs != guard.PeerPairLRULimit {
		t.Fatalf("unexpected statsResp: %+v", statsResp)
	}

	// 3. 非完成态 mark_replied 不结清来信；完成态结清为 replied。
	ledger.SetFate(letterID, delivery.LetterRead, "")
	if _, err := invokeSess(t, router, sessCaller, pluginapi.CapSessionPeer, PeerActionMarkReplied, sB.ID, map[string]any{
		"sessionId": sB.ID,
		"outcome":   "failed",
	}); err != nil {
		t.Fatalf("mark_replied failed outcome: %v", err)
	}
	if rec, ok := ledger.Get(letterID); !ok || rec.Fate != delivery.LetterRead {
		t.Fatalf("failed outcome must keep read fate, got %+v ok=%v", rec, ok)
	}

	if _, err := invokeSess(t, router, sessCaller, pluginapi.CapSessionPeer, PeerActionMarkReplied, sB.ID, map[string]any{
		"sessionId": sB.ID,
		"outcome":   "completed",
		"replyRef":  "turn-done-1",
	}); err != nil {
		t.Fatalf("mark_replied completed: %v", err)
	}
	rec, ok := ledger.Get(letterID)
	if !ok || rec.Fate != delivery.LetterReplied {
		t.Fatalf("expected letter fate=replied, got %+v ok=%v", rec, ok)
	}
	payload := BuildPeerLetterChangedPayload(ctx, store, rec)
	if payload.LetterID != letterID || payload.Fate != string(delivery.LetterReplied) || payload.ToLabel != "Beta" {
		t.Fatalf("unexpected BuildPeerLetterChangedPayload: %+v", payload)
	}
}

func TestForkTruncatesByToolCallIDAndStripsUnmatchedToolUse(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)
	parent, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-fork",
		CWD:       "/repo/fork",
		Title:     "Origin",
	})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}

	messages := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "msg-0"}}, Timestamp: 1},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "msg-1"}}, Timestamp: 2},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "call-spawn-1", Name: "spawn_session"}}, Timestamp: 3},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "call-spawn-1", Result: "proposed"}}, Timestamp: 4},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "later-unrelated-turn"}}, Timestamp: 5},
	}
	for i, m := range messages {
		if err := store.Append(ctx, parent.ID, m); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{Store: store})
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{Store: store, CollabSubsessionOps: coord})
	caller := testSessCaller("plume.spawn-session")

	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, pluginapi.SubsessionActionLaunch, parent.ID, pluginapi.SubsessionLaunchRequest{
		ParentSessionID:   parent.ID,
		Title:             "Late Approved Fork",
		ForkFromSessionID: parent.ID,
		ToolCallID:        "call-spawn-1",
	})
	if err != nil {
		t.Fatalf("fork launch failed: %v", err)
	}
	var resp pluginapi.SubsessionLaunchResponse
	if err := json.Unmarshal(raw, &resp); err != nil || !resp.OK || resp.SessionID == "" {
		t.Fatalf("unexpected launch resp: %s err=%v", raw, err)
	}

	forkedMsgs, err := store.Messages(ctx, resp.SessionID)
	if err != nil {
		t.Fatalf("read forked messages: %v", err)
	}
	if len(forkedMsgs) != 2 {
		t.Fatalf("expected 2 messages (truncated at call-spawn-1 and unmatched tool_use stripped), got %d: %+v", len(forkedMsgs), forkedMsgs)
	}
	if forkedMsgs[0].Text() != "msg-0" || forkedMsgs[1].Text() != "msg-1" {
		t.Fatalf("unexpected forked message contents: %+v", forkedMsgs)
	}
}

func TestSubsessionReportBackAndOfferQueueHooks(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)

	origin, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "p1", Title: "Main Origin"})
	callInSide, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: origin.ID,
		Owner:    "side_chat",
		Title:    "Side Chat",
	})
	_ = store.Append(ctx, callInSide.ID, llm.Message{
		Role:      llm.RoleAssistant,
		Content:   []llm.Content{{Type: "tool_use", ID: "call-spawn-side", Name: "spawn_session"}},
		Timestamp: 1,
	})

	spawned, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "p1",
		Title:     "Investigate Race",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  origin.ID,
			CallIn:     callInSide.ID,
			ToolCallID: "call-spawn-side",
			Name:       "investigate-race",
			ReportBack: true,
		},
	})
	_ = store.Append(ctx, spawned.ID, llm.Message{
		Role:      llm.RoleAssistant,
		Content:   []llm.Content{{Type: "text", Text: "Root cause confirmed in scheduler lock."}},
		Timestamp: 2,
	})

	sibling, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "p1",
		Title:     "Sibling Task",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  origin.ID,
			CallIn:     callInSide.ID,
			ToolCallID: "call-spawn-sib",
			ReportBack: true,
		},
	})
	if err != nil {
		t.Fatalf("create sibling: %v", err)
	}

	reports := delivery.NewSpawnedReportTracker()
	reports.RegisterSibling(callInSide.ID, spawned.ID, "Investigate Race")
	reports.RegisterSibling(callInSide.ID, sibling.ID, "Sibling Task")
	reports.SetSiblingWaitingApproval(sibling.ID, true)

	ledger := delivery.NewLetterLedger()
	letter := delivery.PeerLetter{
		ID:            "let-side-1",
		FromSessionID: callInSide.ID,
		ToSessionID:   spawned.ID,
		Text:          "check lock order",
	}
	ledger.Record(letter, delivery.LetterQueued)
	ledger.SetFate(letter.ID, delivery.LetterRead, "")

	pacer := guard.NewPeerPacer()
	var (
		mu             sync.Mutex
		wokenSessions  []string
		pendingOffers  []SubsessionOfferPendingRequest
		resolvedOffers []SubsessionOfferResolvedRequest
		pendingTimers  []func()
	)
	hub := delivery.NewCollabHub(delivery.CollabHubOptions{
		AfterFunc: func(_ time.Duration, f func()) delivery.Timer {
			mu.Lock()
			pendingTimers = append(pendingTimers, f)
			mu.Unlock()
			return noopDeliveryTimer{}
		},
		Ledger: ledger,
		OnWake: func(sessionID string, _ delivery.ReadyKind) {
			mu.Lock()
			wokenSessions = append(wokenSessions, sessionID)
			mu.Unlock()
		},
	})
	defer hub.Close()

	causes := delivery.NewCauseTracker()
	causes.SetCause(spawned.ID, delivery.TurnCause{By: delivery.CauseLaunch, SourceID: callInSide.ID})

	coord := NewDefaultCollabSubsessionCoordinator(CollabSubsessionConfig{
		Store:          store,
		CollabHub:      hub,
		SpawnedReports: reports,
		CauseTracker:   causes,
		LetterLedger:   ledger,
		OnOfferPending: func(_ context.Context, req SubsessionOfferPendingRequest) error {
			mu.Lock()
			pendingOffers = append(pendingOffers, req)
			mu.Unlock()
			return nil
		},
		OnOfferResolved: func(_ context.Context, req SubsessionOfferResolvedRequest) error {
			mu.Lock()
			resolvedOffers = append(resolvedOffers, req)
			mu.Unlock()
			return nil
		},
	})
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:               store,
		CollabHub:           hub,
		SpawnedReports:      reports,
		CauseTracker:        causes,
		LetterLedger:        ledger,
		PeerPacer:           pacer,
		CollabSubsessionOps: coord,
	})
	caller := testSessCaller("plume.spawn-session")

	// 1. report_back 投递到 CallIn 侧聊子会话、附兄弟待审标签、不消耗 PeerPacer 且结算来信。
	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, SubsessionActionReportBack, spawned.ID, SubsessionReportBackRequest{
		SessionID: spawned.ID,
		Outcome:   "completed",
	})
	if err != nil {
		t.Fatalf("report_back failed: %v", err)
	}
	var rbResp SubsessionReportBackResponse
	if err := json.Unmarshal(raw, &rbResp); err != nil {
		t.Fatalf("unmarshal report_back: %v", err)
	}
	if !rbResp.OK || !rbResp.Reported || rbResp.DestSessionID != callInSide.ID || !rbResp.Wake {
		t.Fatalf("unexpected report_back resp: %+v", rbResp)
	}
	if pacer.PairCount() != 0 {
		t.Fatalf("report_back must bypass PeerPacer, got PairCount=%d", pacer.PairCount())
	}
	if rec, ok := ledger.Get(letter.ID); !ok || rec.Fate != delivery.LetterReplied {
		t.Fatalf("report_back must mark incoming letter replied, got %+v ok=%v", rec, ok)
	}
	mu.Lock()
	timers := append([]func(){}, pendingTimers...)
	pendingTimers = nil
	mu.Unlock()
	for _, fn := range timers {
		fn()
	}
	batch, ok := hub.ConsumeBoundary(callInSide.ID, true, nil, false)
	if !ok || len(batch.Items) != 1 || batch.Items[0].Spawned == nil {
		t.Fatalf("expected 1 enqueued spawned report on CallIn session, got ok=%v batch=%+v", ok, batch)
	}
	item := batch.Items[0].Spawned
	if !strings.Contains(item.Body, "Root cause confirmed") || item.ApprovalTail == "" || len(item.WaitingLabels) != 1 {
		t.Fatalf("unexpected SpawnedReportItem: %+v", item)
	}

	// 2. 来源 ToolCallID 已截断时静默跳过投递（origin_tool_call_truncated）。
	truncatedChild, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "p1",
		Title:     "Truncated Child",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  origin.ID,
			ToolCallID: "call-does-not-exist",
			ReportBack: true,
		},
	})
	rawSkip, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, SubsessionActionReportBack, truncatedChild.ID, SubsessionReportBackRequest{
		SessionID: truncatedChild.ID,
		Outcome:   "completed",
	})
	if err != nil {
		t.Fatalf("truncated report_back failed: %v", err)
	}
	var skipResp SubsessionReportBackResponse
	if err := json.Unmarshal(rawSkip, &skipResp); err != nil || skipResp.Reported || skipResp.Reason != "origin_tool_call_truncated" {
		t.Fatalf("expected origin_tool_call_truncated, got %+v err=%v", skipResp, err)
	}

	// 3. offer_pending 与 offer_resolved 正确回调宿主审批队列钩子。
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, SubsessionActionOfferPending, origin.ID, SubsessionOfferPendingRequest{
		OfferID:     "offer-1",
		ToolCallID:  "call-offer-1",
		SessionID:   origin.ID,
		Title:       "Isolate refactor",
		WaitingText: "等待确认另开会话",
	}); err != nil {
		t.Fatalf("offer_pending failed: %v", err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, SubsessionActionOfferResolved, origin.ID, SubsessionOfferResolvedRequest{
		OfferID:   "offer-1",
		SessionID: origin.ID,
		Reason:    "accepted",
	}); err != nil {
		t.Fatalf("offer_resolved failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pendingOffers) != 1 || pendingOffers[0].OfferID != "offer-1" || len(resolvedOffers) != 1 || resolvedOffers[0].Reason != "accepted" {
		t.Fatalf("offer hooks mismatch: pending=%+v resolved=%+v", pendingOffers, resolvedOffers)
	}
}
