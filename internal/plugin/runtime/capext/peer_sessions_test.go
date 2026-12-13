// peer_sessions_test.go 验证 sessions.read/get 扩展、tools.list、sessions.peer 可见性隔离、
// ReportBack 防重、PeerPacer 失败不记账、LetterLedger 自动标回复及 1,000 会话分页性能。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

func testPeerCaller(pluginID string) capgate.CallerIdentity {
	return capgate.CallerIdentity{
		PluginID: pluginID,
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSessionsRead},
			{Name: pluginapi.CapSessionsWrite},
			{Name: pluginapi.CapSessionPeer},
			{Name: pluginapi.CapToolsList},
		},
	}
}

type fakePeerOps struct {
	mu            sync.Mutex
	liveByID      map[string]PeerLiveInfo
	lastBatchSize atomic.Int64
	deliverErr    error
	deliverHandle bool
	delivered     []delivery.PeerLetter
	sentNotified  []delivery.LetterReceipt
}

func (f *fakePeerOps) LiveStatuses(_ context.Context, sessionIDs []string) map[string]PeerLiveInfo {
	f.lastBatchSize.Store(int64(len(sessionIDs)))
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]PeerLiveInfo, len(sessionIDs))
	for _, id := range sessionIDs {
		if info, ok := f.liveByID[id]; ok {
			out[id] = info
		}
	}
	return out
}

func (f *fakePeerOps) DeliverLetter(_ context.Context, letter delivery.PeerLetter) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deliverErr != nil {
		return true, f.deliverErr
	}
	if !f.deliverHandle {
		return false, nil
	}
	f.delivered = append(f.delivered, letter)
	return true, nil
}

func (f *fakePeerOps) OnLetterSent(_ delivery.PeerLetter, receipt delivery.LetterReceipt) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentNotified = append(f.sentNotified, receipt)
}

func TestSessionGetEnrichmentAndToolsList(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	top, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-review",
		CWD:       "/repo/demo",
		Title:     "Top Session",
	})
	if err != nil {
		t.Fatalf("create top: %v", err)
	}
	child, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: top.ID,
		Owner:    "subagent",
		Title:    "Child Session",
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}

	// 追加：合成消息、纯 tool_result 用户消息、15 条普通用户消息（含超 800 字符与总预算裁剪场景）及已批准计划。
	if err := store.Append(ctx, top.ID, llm.Message{
		Role:      llm.RoleUser,
		Synthetic: true,
		Content:   []llm.Content{{Type: "text", Text: "synthetic-ignored"}},
		Timestamp: 1,
	}); err != nil {
		t.Fatalf("append synthetic: %v", err)
	}
	if err := store.Append(ctx, top.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:   "tool_result",
			Name:   "read",
			Result: "file content",
		}},
		Timestamp: 2,
	}); err != nil {
		t.Fatalf("append tool_result only: %v", err)
	}
	for i := 1; i <= 15; i++ {
		body := fmt.Sprintf("utt-%02d ", i) + strings.Repeat("字", 850)
		if err := store.Append(ctx, top.ID, llm.Message{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: body}},
			Timestamp: int64(10 + i),
		}); err != nil {
			t.Fatalf("append utt %d: %v", i, err)
		}
	}
	planRaw, _ := json.Marshal(workflow.PlanDetails{
		Title:  "Auth Migration Plan",
		File:   "plans/auth-migration.md",
		Status: "approved",
		Plan:   "1. Migrate tokens\n2. Verify tests",
	})
	if err := store.Append(ctx, top.ID, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:    "tool_result",
			Name:    "submit_plan",
			Result:  "approved",
			Details: planRaw,
		}},
		Timestamp: 99,
	}); err != nil {
		t.Fatalf("append approved plan: %v", err)
	}

	var gotToolsSID string
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store: store,
		ListTools: func(_ context.Context, sid string) ([]ToolMetaSummary, error) {
			gotToolsSID = sid
			return []ToolMetaSummary{
				{Name: "delegate_task", Kind: "builtin", Category: "agent", Builtin: true},
				{Name: "plume.review/review_brief", Kind: "plugin", Plugin: "plume.review", Category: "collab"},
			}, nil
		},
	})
	caller := testPeerCaller("com.example.review")

	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", top.ID, map[string]any{"sessionId": top.ID})
	if err != nil {
		t.Fatalf("sessions.read/get failed: %v", err)
	}

	// 兼容旧的 session.Summary 直接反序列化，同时包含新增扩展字段。
	var compat struct {
		Session session.Summary `json:"session"`
	}
	if err := json.Unmarshal(raw, &compat); err != nil || compat.Session.ID != top.ID || compat.Session.ProjectID != "proj-review" {
		t.Fatalf("backwards compat decode failed: %+v err=%v", compat, err)
	}
	var enriched struct {
		Session struct {
			ID                string   `json:"id"`
			ProjectID         string   `json:"projectId"`
			UpdatedAtUnix     int64    `json:"updatedAtUnix"`
			UserUtterances    []string `json:"userUtterances"`
			ApprovedPlanTitle string   `json:"approvedPlanTitle"`
			ApprovedPlanFile  string   `json:"approvedPlanFile"`
			IsTopLevel        bool     `json:"isTopLevel"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &enriched); err != nil {
		t.Fatalf("decode enriched: %v", err)
	}
	if !enriched.Session.IsTopLevel {
		t.Fatalf("expected top session isTopLevel=true")
	}
	if enriched.Session.UpdatedAtUnix <= 0 {
		t.Fatalf("expected updatedAtUnix > 0, got %d", enriched.Session.UpdatedAtUnix)
	}
	if enriched.Session.ApprovedPlanTitle != "Auth Migration Plan" || enriched.Session.ApprovedPlanFile != "plans/auth-migration.md" {
		t.Fatalf("unexpected approved plan: title=%q file=%q", enriched.Session.ApprovedPlanTitle, enriched.Session.ApprovedPlanFile)
	}
	utts := enriched.Session.UserUtterances
	if len(utts) == 0 || len(utts) > sessMaxUtterancesKept {
		t.Fatalf("utterances count = %d, want (0, %d]", len(utts), sessMaxUtterancesKept)
	}
	totalRunes := 0
	for i, u := range utts {
		if strings.Contains(u, "synthetic-ignored") {
			t.Fatalf("synthetic utterance leaked at %d", i)
		}
		rLen := len([]rune(u))
		if rLen > sessMaxUtteranceRunes {
			t.Fatalf("utterance %d runes = %d > %d", i, rLen, sessMaxUtteranceRunes)
		}
		totalRunes += rLen
	}
	if totalRunes > sessMaxTotalUttRunes {
		t.Fatalf("total utterance runes = %d > %d", totalRunes, sessMaxTotalUttRunes)
	}
	if !strings.HasPrefix(utts[len(utts)-1], "utt-15 ") {
		t.Fatalf("expected latest utterance utt-15 at tail, got %q", utts[len(utts)-1][:min(20, len(utts[len(utts)-1]))])
	}

	// 子会话 isTopLevel 必须为 false。
	rawChild, err := invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", child.ID, map[string]any{"sessionId": child.ID})
	if err != nil {
		t.Fatalf("sessions.read/get child failed: %v", err)
	}
	var childResp struct {
		Session struct {
			IsTopLevel bool `json:"isTopLevel"`
		} `json:"session"`
	}
	if err := json.Unmarshal(rawChild, &childResp); err != nil || childResp.Session.IsTopLevel {
		t.Fatalf("expected child isTopLevel=false, raw=%s err=%v", rawChild, err)
	}

	// tools.list 验证。
	toolsRaw, err := invokeSess(t, router, caller, pluginapi.CapToolsList, "list", top.ID, map[string]any{"sessionId": top.ID})
	if err != nil {
		t.Fatalf("tools.list failed: %v", err)
	}
	var toolsResp struct {
		Tools []ToolMetaSummary `json:"tools"`
	}
	if err := json.Unmarshal(toolsRaw, &toolsResp); err != nil || len(toolsResp.Tools) != 2 || gotToolsSID != top.ID {
		t.Fatalf("unexpected tools.list resp: %+v gotSID=%q err=%v", toolsResp, gotToolsSID, err)
	}
	if toolsResp.Tools[0].Name != "delegate_task" || !toolsResp.Tools[0].Builtin || toolsResp.Tools[1].Plugin != "plume.review" {
		t.Fatalf("unexpected tool metadata: %+v", toolsResp.Tools)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapToolsList, "delete", top.ID, nil)
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
}

func TestPeerSessionsVisibilityIsolationAndRead(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	a1, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "Alpha One"})
	a2, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "Alpha Two"})
	b1, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-b", CWD: "/work/b", Title: "Beta One"})
	scatter1, _ := store.CreateWithOptions(ctx, session.CreateOptions{CWD: "/tmp/scatter-1", Title: "Scatter 1"})
	scatter2, _ := store.CreateWithOptions(ctx, session.CreateOptions{CWD: "/tmp/scatter-2", Title: "Scatter 2"})
	git1, _ := store.CreateWithOptions(ctx, session.CreateOptions{CWD: "/work/wt1", Title: "Git WT 1"})
	git2, _ := store.CreateWithOptions(ctx, session.CreateOptions{CWD: "/work/wt2", Title: "Git WT 2"})
	archived, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "Archived Peer"})
	if _, err := store.SetArchived(ctx, archived.ID, true); err != nil {
		t.Fatalf("archive peer: %v", err)
	}
	child, _ := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: a1.ID, Owner: "subagent", Title: "Child"})

	// 跨项目 3 跳派生链：chainRoot -> chainMid -> chainLeaf，双向 BFS 彼此可见且 linked=true。
	chainRoot, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-c1", Title: "Chain Root"})
	chainMid, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-c2",
		Title:     "Chain Mid",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  chainRoot.ID,
			Name:       "mid-worker",
			ToolCallID: "call-1",
			ReportBack: true,
		},
	})
	chainLeaf, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-c3",
		CWD:       "/work/leaf-wt",
		Title:     "Chain Leaf",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  chainMid.ID,
			Name:       "leaf-worker",
			ToolCallID: "call-2",
			ReportBack: true,
		},
	})

	// 为 a2 追加多条消息以验证 read 的 head/tail、offset/limit、query 与 maxChars 截断。
	for i := 1; i <= 5; i++ {
		txt := fmt.Sprintf("msg-%d alpha beta %s", i, strings.Repeat("x", 100))
		if i == 2 || i == 4 {
			txt = fmt.Sprintf("msg-%d special keyword %s", i, strings.Repeat("y", 100))
		}
		if err := store.Append(ctx, a2.ID, llm.Message{
			Role:      llm.RoleAssistant,
			Content:   []llm.Content{{Type: "text", Text: txt}},
			Timestamp: int64(i),
		}); err != nil {
			t.Fatalf("append a2 msg %d: %v", i, err)
		}
	}

	commonDirs := map[string]string{
		"/work/wt1": "/work/.git",
		"/work/wt2": "/work/.git",
	}
	ops := &fakePeerOps{
		liveByID: map[string]PeerLiveInfo{
			a2.ID:        {Running: true, CurrentTodo: "fix auth"},
			chainLeaf.ID: {WorktreeBranch: "feat/leaf"},
		},
	}
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:   store,
		PeerOps: ops,
		CommonDirFn: func(_ context.Context, cwd string) (string, error) {
			return commonDirs[cwd], nil
		},
	})
	caller := testPeerCaller("com.example.sessions")

	// 1. 同项目可见：a1 只见到 a2，不见 b1/archived/child。
	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", a1.ID, pluginapi.PeerListRequest{})
	if err != nil {
		t.Fatalf("peer list a1 failed: %v", err)
	}
	var listA1 pluginapi.PeerListResponse
	if err := json.Unmarshal(raw, &listA1); err != nil {
		t.Fatalf("unmarshal listA1: %v", err)
	}
	if listA1.Total != 1 || len(listA1.Items) != 1 || listA1.Items[0].ID != a2.ID || listA1.Items[0].Linked || listA1.Items[0].Status != "working" || listA1.Items[0].CurrentTodo != "fix auth" {
		t.Fatalf("unexpected listA1: %+v", listA1)
	}

	// 2. 散聊互不可见；同 Git CommonDir 可见。
	rawScatter, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", scatter1.ID, pluginapi.PeerListRequest{})
	if err != nil {
		t.Fatalf("peer list scatter1: %v", err)
	}
	var listScatter pluginapi.PeerListResponse
	if err := json.Unmarshal(rawScatter, &listScatter); err != nil || listScatter.Total != 0 {
		t.Fatalf("scatter1 should see 0 peers, got %+v err=%v", listScatter, err)
	}
	rawGit, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", git1.ID, pluginapi.PeerListRequest{})
	if err != nil {
		t.Fatalf("peer list git1: %v", err)
	}
	var listGit pluginapi.PeerListResponse
	if err := json.Unmarshal(rawGit, &listGit); err != nil || listGit.Total != 1 || listGit.Items[0].ID != git2.ID {
		t.Fatalf("git1 should see git2 via CommonDir, got %+v err=%v", listGit, err)
	}

	// 3. 双向 BFS 派生链（3 跳）+ Self 上下文校验。
	rawLeaf, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", chainLeaf.ID, pluginapi.PeerListRequest{Linked: true})
	if err != nil {
		t.Fatalf("peer list chainLeaf: %v", err)
	}
	var listLeaf pluginapi.PeerListResponse
	if err := json.Unmarshal(rawLeaf, &listLeaf); err != nil {
		t.Fatalf("unmarshal listLeaf: %v", err)
	}
	if listLeaf.Total != 2 || listLeaf.Self.OriginID != chainMid.ID || !listLeaf.Self.ReportBack || listLeaf.Self.WorktreeBranch != "feat/leaf" {
		t.Fatalf("unexpected chainLeaf list/self: %+v self=%+v", listLeaf, listLeaf.Self)
	}
	for _, it := range listLeaf.Items {
		if !it.Linked {
			t.Fatalf("expected linked=true for %s", it.ID)
		}
	}

	// 4. 子会话与归档会话作为调用方，以及跨项目/散聊/归档/子会话作为目标均返回 CodePermissionDenied。
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", child.ID, pluginapi.PeerListRequest{})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", archived.ID, pluginapi.PeerListRequest{})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", a1.ID, pluginapi.PeerReadRequest{To: b1.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", scatter1.ID, pluginapi.PeerReadRequest{To: scatter2.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", a1.ID, pluginapi.PeerReadRequest{To: archived.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", a1.ID, pluginapi.PeerReadRequest{To: child.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	// 5. read 分页、多词 AND 过滤、tail 起点与 maxChars 截断。
	rawRead, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", a1.ID, pluginapi.PeerReadRequest{
		To:       a2.ID,
		Start:    "tail",
		Limit:    1,
		MaxChars: 50,
		Query:    "special keyword",
	})
	if err != nil {
		t.Fatalf("peer read a2 failed: %v", err)
	}
	var readResp pluginapi.PeerReadResponse
	if err := json.Unmarshal(rawRead, &readResp); err != nil {
		t.Fatalf("unmarshal readResp: %v", err)
	}
	if readResp.TotalMatched != 2 || readResp.Returned != 1 || !readResp.HasMore || readResp.Formatted == "" {
		t.Fatalf("unexpected readResp: %+v", readResp)
	}
	if !strings.Contains(readResp.Messages[0].Text, "msg-4") || !readResp.Messages[0].Truncated {
		t.Fatalf("expected truncated msg-4 from tail, got %+v", readResp.Messages[0])
	}

	// 6. 重名歧义返回 CodeInvalidArgument。
	_, _ = store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "Alpha Two"})
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "read", a1.ID, pluginapi.PeerReadRequest{To: "Alpha Two"})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
}

func TestPeerSessionsSendGuardPacerLedgerAndReceipts(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	origin, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-send", Title: "Origin"})
	worker, _ := store.CreateWithOptions(ctx, session.CreateOptions{
		ProjectID: "proj-send",
		Title:     "Worker",
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  origin.ID,
			Name:       "worker-1",
			ToolCallID: "call-report",
			ReportBack: true,
		},
	})
	otherProj, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-other", Title: "Other"})

	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	ledger := delivery.NewLetterLedger()
	ledger.SetClock(clock)
	causes := delivery.NewCauseTracker()
	pacer := guard.NewPeerPacerWithClock(clock)
	ops := &fakePeerOps{deliverHandle: true}

	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:        store,
		LetterLedger: ledger,
		CauseTracker: causes,
		PeerPacer:    pacer,
		PeerOps:      ops,
		PeerClock:    clock,
	})
	caller := testPeerCaller("com.example.sessions")

	// 1. 跨项目发送直接拒绝。
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", origin.ID, pluginapi.PeerSendRequest{
		To: otherProj.ID, Message: "cross project",
	})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	// 2. ReportBack && CallIn=="" 在 CausePeer 回合中禁止向源会话再发信。
	causes.SetCause(worker.ID, delivery.TurnCause{By: delivery.CausePeer, SourceID: origin.ID})
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", worker.ID, pluginapi.PeerSendRequest{
		To: origin.ID, Message: "duplicate report",
	})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	// 3. 投递失败时不得 Commit 到 PeerPacer，恢复后立即重发同文应当成功。
	ops.mu.Lock()
	ops.deliverErr = errors.New("temporary delivery failure")
	ops.mu.Unlock()
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", origin.ID, pluginapi.PeerSendRequest{
		To: worker.ID, Message: "please check auth",
	})
	if err == nil {
		t.Fatalf("expected error when DeliverLetter fails")
	}
	if ledger.Len() != 0 {
		t.Fatalf("failed delivery should not record into ledger, len=%d", ledger.Len())
	}

	ops.mu.Lock()
	ops.deliverErr = nil
	ops.mu.Unlock()
	rawSent, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", origin.ID, pluginapi.PeerSendRequest{
		To: worker.ID, Message: "please check auth",
	})
	if err != nil {
		t.Fatalf("retry send after delivery recovery failed: %v", err)
	}
	var sentResp pluginapi.PeerSendResponse
	if err := json.Unmarshal(rawSent, &sentResp); err != nil || sentResp.LetterID == "" || sentResp.Fate != string(delivery.LetterQueued) {
		t.Fatalf("unexpected sentResp: %+v err=%v", sentResp, err)
	}
	if len(ops.sentNotified) != 1 || ops.sentNotified[0].Letter.ID != sentResp.LetterID {
		t.Fatalf("expected OnLetterSent callback once for %s", sentResp.LetterID)
	}

	// 4. 成功后立刻发同文触发 PeerPacer 去重拒绝。
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", origin.ID, pluginapi.PeerSendRequest{
		To: worker.ID, Message: "please check auth",
	})
	assertSessErrCode(t, err, pluginapi.CodeQuotaExceeded)

	// 5. 更新回执为 read，随后 worker 在人类回合回复 origin，自动把原信标为 replied。
	ledger.SetFate(sentResp.LetterID, delivery.LetterRead, "")
	causes.SetCause(worker.ID, delivery.TurnCause{By: delivery.CauseHuman})
	rawReply, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "send", worker.ID, pluginapi.PeerSendRequest{
		To: origin.ID, Message: "auth verified ok",
	})
	if err != nil {
		t.Fatalf("worker reply failed: %v", err)
	}
	var replyResp pluginapi.PeerSendResponse
	if err := json.Unmarshal(rawReply, &replyResp); err != nil || replyResp.LetterID == "" {
		t.Fatalf("unexpected replyResp: %+v err=%v", replyResp, err)
	}

	rawRec, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", origin.ID, pluginapi.PeerReceiptsRequest{
		LetterIDs: []string{sentResp.LetterID},
	})
	if err != nil {
		t.Fatalf("receipts query failed: %v", err)
	}
	var recResp pluginapi.PeerReceiptsResponse
	if err := json.Unmarshal(rawRec, &recResp); err != nil || len(recResp.Receipts) != 1 {
		t.Fatalf("unexpected receipts resp: %+v err=%v", recResp, err)
	}
	if recResp.Receipts[0].Fate != string(delivery.LetterReplied) {
		t.Fatalf("expected origin letter auto-marked replied, got fate=%q", recResp.Receipts[0].Fate)
	}
}

func TestPeerSessionsReceiptsIsolationAndGlobalAggregation(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions-receipts.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	a1, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "A1"})
	a2, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "A2"})
	b1, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-b", CWD: "/work/b", Title: "B1"})
	b2, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-b", CWD: "/work/b", Title: "B2"})
	scatter, _ := store.CreateWithOptions(ctx, session.CreateOptions{CWD: "/tmp/scatter-r", Title: "Scatter"})
	archived, _ := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-a", CWD: "/work/a", Title: "Archived"})
	if _, err := store.SetArchived(ctx, archived.ID, true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	child, _ := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: a1.ID, Owner: "subagent", Title: "Child"})

	curTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ledger := delivery.NewLetterLedger()
	ledger.SetClock(func() time.Time { return curTime })

	curTime = curTime.Add(time.Second)
	ledger.Record(delivery.PeerLetter{ID: "let-a1", FromSessionID: a1.ID, ToSessionID: a2.ID, Text: "proj-a hello", SentAt: curTime}, delivery.LetterQueued)
	curTime = curTime.Add(time.Second)
	ledger.Record(delivery.PeerLetter{ID: "let-b1", FromSessionID: b1.ID, ToSessionID: b2.ID, Text: "proj-b secret", SentAt: curTime}, delivery.LetterRead)
	curTime = curTime.Add(time.Second)
	ledger.Record(delivery.PeerLetter{ID: "let-a2", FromSessionID: a2.ID, ToSessionID: a1.ID, Text: "proj-a reply", SentAt: curTime}, delivery.LetterReplied)

	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:        store,
		LetterLedger: ledger,
		CommonDirFn:  func(_ context.Context, _ string) (string, error) { return "", nil },
	})
	caller := testPeerCaller("com.example.sessions")

	// 1. 跨项目、散聊、归档、子会话及无 sessionId 的工具调用越权查询 receipts 均须返回 CodePermissionDenied。
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", a1.ID, pluginapi.PeerReceiptsRequest{SessionID: b1.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", a1.ID, pluginapi.PeerReceiptsRequest{LetterIDs: []string{"let-b1"}})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", scatter.ID, pluginapi.PeerReceiptsRequest{SessionID: a1.ID})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", scatter.ID, pluginapi.PeerReceiptsRequest{LetterIDs: []string{"let-a1"}})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", archived.ID, pluginapi.PeerReceiptsRequest{})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", child.ID, pluginapi.PeerReceiptsRequest{})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = router.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionPeer,
		Action:     "receipts",
		CallID:     "tool-call-without-sid",
		Payload:    mustSessRaw(t, pluginapi.PeerReceiptsRequest{}),
	})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	// 2. 会话作用域合法查询：空入参查自身、查可见同伴 a2、查可见 letterId 均成功且不泄漏跨项目回执。
	rawSelf, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", a1.ID, pluginapi.PeerReceiptsRequest{})
	if err != nil {
		t.Fatalf("self receipts failed: %v", err)
	}
	var selfResp pluginapi.PeerReceiptsResponse
	if err := json.Unmarshal(rawSelf, &selfResp); err != nil || len(selfResp.Receipts) != 2 {
		t.Fatalf("unexpected self receipts: %+v err=%v", selfResp, err)
	}
	for _, r := range selfResp.Receipts {
		if r.LetterID == "let-b1" {
			t.Fatalf("cross-project receipt leaked into a1 self query")
		}
	}
	rawPeer, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", a1.ID, pluginapi.PeerReceiptsRequest{SessionID: a2.ID})
	if err != nil {
		t.Fatalf("visible peer receipts failed: %v", err)
	}
	var peerResp pluginapi.PeerReceiptsResponse
	if err := json.Unmarshal(rawPeer, &peerResp); err != nil || len(peerResp.Receipts) != 2 {
		t.Fatalf("unexpected visible peer receipts: %+v err=%v", peerResp, err)
	}

	// 3. 插件级无会话作用域全局汇总（req.SessionID=="" && req.CallID==""）：去重且按 UpdatedAt 降序并支持 Limit 截断。
	rawGlobal, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", "", pluginapi.PeerReceiptsRequest{Limit: delivery.FatesKept})
	if err != nil {
		t.Fatalf("global receipts failed: %v", err)
	}
	var globalResp pluginapi.PeerReceiptsResponse
	if err := json.Unmarshal(rawGlobal, &globalResp); err != nil || len(globalResp.Receipts) != 3 {
		t.Fatalf("unexpected global receipts: %+v err=%v", globalResp, err)
	}
	wantOrder := []string{"let-a2", "let-b1", "let-a1"}
	for i, wantID := range wantOrder {
		if globalResp.Receipts[i].LetterID != wantID {
			t.Fatalf("global receipts[%d] = %q, want %q", i, globalResp.Receipts[i].LetterID, wantID)
		}
	}

	rawLimited, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "receipts", "", pluginapi.PeerReceiptsRequest{Limit: 2})
	if err != nil {
		t.Fatalf("global receipts limit=2 failed: %v", err)
	}
	var limitedResp pluginapi.PeerReceiptsResponse
	if err := json.Unmarshal(rawLimited, &limitedResp); err != nil || len(limitedResp.Receipts) != 2 ||
		limitedResp.Receipts[0].LetterID != "let-a2" || limitedResp.Receipts[1].LetterID != "let-b1" {
		t.Fatalf("unexpected limited global receipts: %+v err=%v", limitedResp, err)
	}
}

func TestPeerSessionsListPagination1000AndLazyCommonDir(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions1000.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	callerSess, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-scale", CWD: "/repo/scale", Title: "Caller"})
	if err != nil {
		t.Fatalf("create caller: %v", err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID: "proj-scale",
			CWD:       "/repo/scale",
			Title:     fmt.Sprintf("Peer-%04d", i),
		}); err != nil {
			t.Fatalf("create peer %d: %v", i, err)
		}
	}

	var commonDirCalls atomic.Int64
	ops := &fakePeerOps{}
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:   store,
		PeerOps: ops,
		CommonDirFn: func(_ context.Context, _ string) (string, error) {
			commonDirCalls.Add(1)
			return "", nil
		},
	})
	caller := testPeerCaller("com.example.sessions")

	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionPeer, "list", callerSess.ID, pluginapi.PeerListRequest{
		Offset: 40,
		Limit:  20,
	})
	if err != nil {
		t.Fatalf("list 1000 peers failed: %v", err)
	}
	var resp pluginapi.PeerListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if resp.Total != 1000 || len(resp.Items) != 20 || !resp.HasMore || resp.Offset != 40 || resp.Limit != 20 {
		t.Fatalf("unexpected pagination resp: total=%d items=%d hasMore=%v offset=%d limit=%d",
			resp.Total, len(resp.Items), resp.HasMore, resp.Offset, resp.Limit)
	}
	if got := commonDirCalls.Load(); got != 0 {
		t.Fatalf("expected lazy CommonDir skip (0 calls) when ProjectID matches, got %d", got)
	}
	if got := ops.lastBatchSize.Load(); got != 21 {
		t.Fatalf("expected LiveStatuses batch size = 21 (self + 20 page peers), got %d", got)
	}
}

func BenchmarkPeerSessionsList1000(b *testing.B) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(b.TempDir(), "bench1000.db"))
	if err != nil {
		b.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	callerSess, err := store.CreateWithOptions(ctx, session.CreateOptions{ProjectID: "proj-bench", CWD: "/repo/bench", Title: "Caller"})
	if err != nil {
		b.Fatalf("create caller: %v", err)
	}
	for i := 0; i < 1000; i++ {
		if _, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ProjectID: "proj-bench",
			CWD:       "/repo/bench",
			Title:     fmt.Sprintf("Peer-%04d", i),
		}); err != nil {
			b.Fatalf("create peer %d: %v", i, err)
		}
	}

	ops := &fakePeerOps{}
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{
		Store:   store,
		PeerOps: ops,
		CommonDirFn: func(_ context.Context, _ string) (string, error) {
			return "", nil
		},
	})
	caller := testPeerCaller("com.example.sessions")
	payload, _ := json.Marshal(pluginapi.PeerListRequest{Offset: 20, Limit: 20})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := router.Invoke(ctx, capgate.Request{
			Caller:     caller,
			Capability: pluginapi.CapSessionPeer,
			Action:     "list",
			SessionID:  callerSess.ID,
			Payload:    payload,
		})
		if err != nil || len(raw) == 0 {
			b.Fatalf("invoke list failed: err=%v len=%d", err, len(raw))
		}
	}
}
