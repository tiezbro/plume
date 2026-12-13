// clients_peer_test.go 验证 PeerSessionsClient、SessionSummary 扩展字段与 Host.PublishStartPaneItem 端到端行为。
package pluginsdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestPeerSessionsClientSessionSummaryAndPublishStartPaneItem(t *testing.T) {
	var seenActions []string
	var seenSessionIDs []string

	emptySchema := json.RawMessage(`{"type":"object"}`)
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.peer", Version: "1.0.0"})
	if err := srv.Tool("peer_probe", emptySchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		sum, err := run.Sessions().Get(ctx, "sess-1")
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		if !sum.IsTopLevel || sum.ProjectID != "proj-alpha" ||
			sum.ApprovedPlanTitle != "Plan 07" || sum.ApprovedPlanFile != "plans/plan07.md" ||
			len(sum.UserUtterances) != 2 || sum.UserUtterances[0] != "implement plan 07" {
			t.Errorf("unexpected extended SessionSummary: %+v", sum)
		}

		// 验证客户端参数防御（空 to / 空 message 不发往宿主）。
		if _, err := run.PeerSessions().Read(ctx, pluginapi.PeerReadRequest{To: "   "}); err == nil {
			t.Errorf("expected empty read to rejected")
		}
		if _, err := run.PeerSessions().Send(ctx, pluginapi.PeerSendRequest{To: "p1", Message: "  "}); err == nil {
			t.Errorf("expected empty send message rejected")
		}
		var nilPeer *pluginsdk.PeerSessionsClient
		if _, err := nilPeer.List(ctx, pluginapi.PeerListRequest{}); err == nil {
			t.Errorf("expected nil PeerSessionsClient rejected")
		}

		listed, err := run.PeerSessions().List(ctx, pluginapi.PeerListRequest{Linked: true, Limit: 20, Query: "rev"})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		readRes, err := run.PeerSessions().Read(ctx, pluginapi.PeerReadRequest{To: "reviewer", Start: "tail", MaxChars: 4000})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		sent, err := run.Host.PeerSessions().Send(ctx, pluginapi.PeerSendRequest{To: "reviewer", Message: "please review"})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		recs, err := run.Host.PeerSessions().Receipts(ctx, pluginapi.PeerReceiptsRequest{LetterIDs: []string{sent.LetterID}})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 验证 PublishStartPaneItem 会话作用域与全局作用域发布，及非法入参本地拦截。
		if err := run.Host.PublishStartPaneItem(ctx, 0, uischema.StartPaneItem{ID: "bad", Kind: "plan", Title: "Bad"}); err == nil {
			t.Errorf("expected revision=0 rejected")
		}
		if err := run.Host.PublishStartPaneItem(ctx, 1, uischema.StartPaneItem{
			ID: "bad-path", Kind: "review", Title: "Bad Path", TargetPath: "../escape.md",
		}); err == nil {
			t.Errorf("expected traversal targetPath rejected")
		}
		if err := run.Host.PublishStartPaneItem(ctx, 1, uischema.StartPaneItem{
			ID:           "review-intent",
			Kind:         "review",
			Title:        "Review Intent",
			Subtitle:     "review/intent.md",
			Badge:        "Ready",
			Icon:         "file-text",
			Tone:         uischema.ToneInfo,
			TargetSlotID: "review-card",
			TargetPath:   "review/intent.md",
			SessionID:    "sess-1",
			ActionID:     "open-intent",
			Order:        10,
			UpdatedAt:    1700000100,
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.Host.PublishStartPaneItem(ctx, 2, uischema.StartPaneItem{
			ID:    "global-note",
			Kind:  "summary",
			Title: "Global Summary",
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		out, _ := json.Marshal(map[string]any{
			"listed":   listed,
			"read":     readRes,
			"sent":     sent,
			"receipts": recs,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}); err != nil {
		t.Fatalf("HandleTool: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(pluginapi.CapSessionsRead, pluginapi.CapSessionPeer, pluginapi.CapUIPublish),
		plugintest.WithSessions(pluginsdk.SessionSummary{
			ID:                "sess-1",
			Title:             "Main",
			CWD:               "/workspace",
			Status:            "active",
			Updated:           1700000000,
			UserUtterances:    []string{"implement plan 07", "add tests"},
			ApprovedPlanTitle: "Plan 07",
			ApprovedPlanFile:  "plans/plan07.md",
			IsTopLevel:        true,
			ProjectID:         "proj-alpha",
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			seenSessionIDs = append(seenSessionIDs, req.SessionID)
			switch req.Action {
			case "list":
				b, _ := json.Marshal(pluginapi.PeerListResponse{
					Self:    pluginapi.PeerSelfContext{SessionID: req.SessionID, Name: "main"},
					Items:   []pluginapi.PeerSessionInfo{{ID: "sess-rev", Address: "reviewer [sess-rev]", Status: "idle", Linked: true}},
					Total:   1,
					Limit:   20,
					HasMore: false,
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case "read":
				b, _ := json.Marshal(pluginapi.PeerReadResponse{
					SessionID:     "sess-rev",
					Start:         "tail",
					Returned:      1,
					TotalMatched:  1,
					TotalMessages: 1,
					Messages:      []pluginapi.PeerReadMessage{{Seq: 1, Role: "assistant", Text: "ok"}},
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case "send":
				b, _ := json.Marshal(pluginapi.PeerSendResponse{
					LetterID:    "let-42",
					FromSession: req.SessionID,
					ToSession:   "sess-rev",
					Fate:        "queued",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			case "receipts":
				b, _ := json.Marshal(pluginapi.PeerReceiptsResponse{
					Receipts: []pluginapi.PeerReceipt{{
						LetterID:    "let-42",
						FromSession: req.SessionID,
						ToSession:   "sess-rev",
						Fate:        "delivered",
					}},
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	res, err := h.CallTool("peer_probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool peer_probe failed: %v", err)
	}
	if len(seenActions) != 4 || seenActions[0] != "list" || seenActions[1] != "read" || seenActions[2] != "send" || seenActions[3] != "receipts" {
		t.Fatalf("unexpected sessions.peer actions: %v", seenActions)
	}
	for i, sid := range seenSessionIDs {
		if sid != "sess-1" {
			t.Fatalf("seenSessionIDs[%d] = %q, want sess-1", i, sid)
		}
	}

	var decoded struct {
		Listed   pluginapi.PeerListResponse     `json:"listed"`
		Read     pluginapi.PeerReadResponse     `json:"read"`
		Sent     pluginapi.PeerSendResponse     `json:"sent"`
		Receipts pluginapi.PeerReceiptsResponse `json:"receipts"`
	}
	if err := json.Unmarshal(res.Result.Output, &decoded); err != nil {
		t.Fatalf("unmarshal tool output: %v", err)
	}
	if decoded.Listed.Self.SessionID != "sess-1" || len(decoded.Listed.Items) != 1 || decoded.Listed.Items[0].ID != "sess-rev" {
		t.Fatalf("unexpected listed response: %+v", decoded.Listed)
	}
	if decoded.Read.SessionID != "sess-rev" || len(decoded.Read.Messages) != 1 || decoded.Read.Messages[0].Text != "ok" {
		t.Fatalf("unexpected read response: %+v", decoded.Read)
	}
	if decoded.Sent.LetterID != "let-42" || len(decoded.Receipts.Receipts) != 1 || decoded.Receipts.Receipts[0].Fate != "delivered" {
		t.Fatalf("unexpected send/receipts response: sent=%+v recs=%+v", decoded.Sent, decoded.Receipts)
	}

	// 验证发布的 2 份 start_pane_item 文档全部通过严格解码。
	pubs := h.PublishedUIs()
	if len(pubs) != 2 {
		t.Fatalf("expected 2 published start_pane_item docs, got %d", len(pubs))
	}
	if pubs[0].SurfaceID != "session:sess-1:review-intent" || pubs[0].SlotID != string(uischema.SlotStartPaneItem) || pubs[0].Revision != 1 {
		t.Fatalf("unexpected scoped start_pane_item publish meta: %+v", pubs[0])
	}
	doc0, err := uischema.DecodeDocument(pubs[0].Document)
	if err != nil || doc0.StartPaneItem == nil || doc0.StartPaneItem.TargetPath != "review/intent.md" || doc0.StartPaneItem.ActionID != "open-intent" {
		t.Fatalf("unexpected scoped start_pane_item doc: doc=%+v err=%v", doc0, err)
	}
	if pubs[1].SurfaceID != "global-note" || pubs[1].SlotID != string(uischema.SlotStartPaneItem) || pubs[1].Revision != 2 {
		t.Fatalf("unexpected global start_pane_item publish meta: %+v", pubs[1])
	}
	doc1, err := uischema.DecodeDocument(pubs[1].Document)
	if err != nil || doc1.StartPaneItem == nil || doc1.StartPaneItem.ID != "global-note" {
		t.Fatalf("unexpected global start_pane_item doc: doc=%+v err=%v", doc1, err)
	}
}

func TestPeerSessionsClientRequiresCapabilityGrant(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.peerdeny", Version: "1.0.0"})
	if err := srv.Tool("try_list", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		_, err := run.PeerSessions().List(ctx, pluginapi.PeerListRequest{})
		return pluginapi.ToolResult{}, err
	}); err != nil {
		t.Fatalf("HandleTool: %v", err)
	}

	h := plugintest.New(t, srv) // 未授予 CapSessionPeer
	_, err := h.CallTool("try_list", json.RawMessage(`{}`))
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied without sessions.peer grant, got %v", err)
	}
}
