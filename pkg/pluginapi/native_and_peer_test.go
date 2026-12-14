// native_and_peer_test.go 验证视图槽位呈现形态校验、I21 外置空入口拒载、start_pane_item 槽位与 sessions.peer 能力契约的正反例及编解码往返。
package pluginapi

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestUISlotPresentationAndExternalEntryValidation(t *testing.T) {
	if !ValidUISlotPresentation(PresentationHTML) {
		t.Fatal("expected html presentation valid")
	}
	for _, bad := range []UISlotPresentation{"", "host_native", "native", "webview"} {
		if ValidUISlotPresentation(bad) {
			t.Fatalf("expected presentation %q invalid", bad)
		}
	}

	if !ValidUISlotKind(UISlotStartPaneItem) {
		t.Fatal("expected UISlotStartPaneItem valid")
	}
	if IsMountableViewSlot(UISlotStartPaneItem) || IsMountableViewSlot(UISlotComposerItem) || IsMountableViewSlot(UISlotPageSidebar) {
		t.Fatal("light slots must not be treated as mountable view slots")
	}

	// 1. 合法隔离 HTML 槽位 + 合法轻槽位（start_pane_item / native_settings）+ CapSessionPeer 往返解析。
	m := baseManifestForSlotTest([]UISlotDecl{
		{
			Kind:         UISlotPanel,
			ID:           "html-panel",
			Title:        "HTML",
			Presentation: PresentationHTML,
			Entry:        "ui/panel.html",
		},
		{
			Kind:  UISlotPage,
			ID:    "html-page",
			Title: "Page",
			Entry: "ui/panel.html",
		},
		{
			Kind:  UISlotStartPaneItem,
			ID:    "start-summary",
			Title: "Summary",
			Icon:  "file-text",
		},
		{
			Kind:  UISlotNativeSettings,
			ID:    "prefs",
			Title: "Preferences",
		},
	})
	m.UIAssets = []AssetDigest{{Path: "ui/panel.html", SHA256: strings.Repeat("b", 64)}}
	m.Capabilities = []CapabilityGrant{{Name: CapSessionPeer, Reason: "peer coordination"}}

	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest valid html + start_pane_item failed: %v", err)
	}
	if len(parsed.UISlots) != 4 {
		t.Fatalf("expected 4 slots, got %d", len(parsed.UISlots))
	}
	if parsed.UISlots[0].Presentation != PresentationHTML || parsed.UISlots[0].Entry != "ui/panel.html" {
		t.Fatalf("unexpected parsed html slot: %+v", parsed.UISlots[0])
	}
	if parsed.UISlots[2].Kind != UISlotStartPaneItem {
		t.Fatalf("unexpected start_pane_item slot: %+v", parsed.UISlots[2])
	}

	// 2. 外置反例矩阵：拒绝废弃 presentation、无 Entry 的第一层可挂载槽位及轻槽位非法组合。
	badSlotCases := []struct {
		name string
		slot UISlotDecl
	}{
		{
			name: "retired host_native presentation",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: UISlotPresentation("host_native")},
		},
		{
			name: "invalid presentation value",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: "canvas", Entry: "ui/panel.html"},
		},
		{
			name: "html presentation without entry",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: PresentationHTML},
		},
		{
			name: "html presentation on non-mountable slot",
			slot: UISlotDecl{Kind: UISlotStartPaneItem, ID: "s1", Presentation: PresentationHTML},
		},
		{
			name: "start_pane_item with html entry",
			slot: UISlotDecl{Kind: UISlotStartPaneItem, ID: "s1", Entry: "ui/panel.html"},
		},
		{
			name: "external page without entry",
			slot: UISlotDecl{Kind: UISlotPage, ID: "p1", Title: "Page"},
		},
		{
			name: "external panel without entry",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "p1", Title: "Panel"},
		},
		{
			name: "external settings without entry",
			slot: UISlotDecl{Kind: UISlotSettings, ID: "s1", Title: "Settings"},
		},
		{
			name: "external tool_card without entry",
			slot: UISlotDecl{Kind: UISlotToolCard, ID: "t1", Tools: []string{"my_tool"}},
		},
		{
			name: "external request_card without entry",
			slot: UISlotDecl{Kind: UISlotRequestCard, ID: "r1"},
		},
		{
			name: "external code_block without entry",
			slot: UISlotDecl{Kind: UISlotCodeBlock, ID: "cb1", Languages: []string{"go"}},
		},
		{
			name: "external document_viewer without entry",
			slot: UISlotDecl{Kind: UISlotDocumentViewer, ID: "dv1", Extensions: []string{".md"}},
		},
		{
			name: "external agent_delivery without entry",
			slot: UISlotDecl{Kind: UISlotAgentDelivery, ID: "ad1"},
		},
		{
			name: "external conversation_card without entry",
			slot: UISlotDecl{Kind: UISlotConversationCard, ID: "cc1"},
		},
	}
	for _, tc := range badSlotCases {
		t.Run(tc.name, func(t *testing.T) {
			bm := baseManifestForSlotTest([]UISlotDecl{tc.slot})
			bm.UIAssets = []AssetDigest{{Path: "ui/panel.html", SHA256: strings.Repeat("b", 64)}}
			braw, err := json.Marshal(bm)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			_, err = ParseManifest(braw)
			if err == nil {
				t.Fatalf("expected ParseManifest error for %s, got nil", tc.name)
			}
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
				t.Fatalf("expected CodeInvalidManifest for %s, got %v", tc.name, err)
			}
		})
	}

	// 3. 显式空串 presentation 与废弃字段 nativeView / host_native 在严格解码与校验期一律拒绝。
	for _, badRaw := range []string{
		`{"manifestVersion":2,"id":"com.acme.empty","version":"1.0.0","displayName":"Empty","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"p1","presentation":""}]}`,
		`{"manifestVersion":2,"id":"com.acme.empty","version":"1.0.0","displayName":"Empty","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"p1","nativeView":""}]}`,
		`{"manifestVersion":2,"id":"com.acme.legacy","version":"1.0.0","displayName":"Legacy","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"p1","presentation":"host_native","nativeView":"diff"}]}`,
		`{"manifestVersion":2,"id":"com.acme.legacy2","version":"1.0.0","displayName":"Legacy2","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"tool_card","id":"c1","nativeView":"summary_card"}]}`,
	} {
		_, err := ParseManifest([]byte(badRaw))
		var perr *Error
		if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
			t.Fatalf("expected CodeInvalidManifest for %s, got %v", badRaw, err)
		}
	}

	// 4. I21 兼容：Manifest.Validate() 保持兼容 host/inproc.go 复用路径（内置清单省略 presentation/entry 合法）。
	inprocCompat := baseManifestForSlotTest([]UISlotDecl{
		{Kind: UISlotPage, ID: "builtin-page", Title: "Page"},
		{Kind: UISlotPanel, ID: "builtin-panel", Title: "Panel"},
		{Kind: UISlotSettings, ID: "builtin-settings", Title: "Settings"},
		{Kind: UISlotToolCard, ID: "builtin-card", Tools: []string{"tool_a"}},
		{Kind: UISlotRequestCard, ID: "builtin-req"},
	})
	if err := inprocCompat.Validate(); err != nil {
		t.Fatalf("Manifest.Validate must remain compatible with builtin empty-entry slots: %v", err)
	}
	// 但 Manifest.Validate() 仍拒绝废弃 presentation、无 entry 的显式 html 与 plume.* 保留命名空间。
	badBuiltinPres := baseManifestForSlotTest([]UISlotDecl{
		{Kind: UISlotPanel, ID: "p1", Presentation: UISlotPresentation("host_native")},
	})
	if err := badBuiltinPres.Validate(); err == nil {
		t.Fatal("Manifest.Validate must reject host_native presentation")
	}
	badHTMLNoEntry := baseManifestForSlotTest([]UISlotDecl{
		{Kind: UISlotPanel, ID: "p1", Presentation: PresentationHTML},
	})
	if err := badHTMLNoEntry.Validate(); err == nil {
		t.Fatal("Manifest.Validate must reject explicit html presentation without entry")
	}
	reserved := baseManifestForSlotTest([]UISlotDecl{
		{Kind: UISlotToolCard, ID: "c1"},
	})
	reserved.ID = "plume.review"
	if err := reserved.Validate(); err == nil || !strings.Contains(err.Error(), "reserved plume.* namespace") {
		t.Fatalf("expected reserved plume.* namespace rejection, got %v", err)
	}
}

func TestCapSessionPeerTypesAndManifestSchema(t *testing.T) {
	if !ValidCapability(CapSessionPeer) || CapSessionPeer != "sessions.peer" {
		t.Fatalf("unexpected CapSessionPeer: %q", CapSessionPeer)
	}

	listReq := PeerListRequest{Linked: true, Offset: 10, Limit: 50, Query: "review"}
	listResp := PeerListResponse{
		Self: PeerSelfContext{
			SessionID:      "sess-self",
			Address:        "worker [sess-self]",
			Name:           "worker",
			Title:          "Worker",
			OriginID:       "sess-root",
			OriginAddress:  "root [sess-root]",
			OriginTitle:    "Root",
			ReportBack:     true,
			CallIn:         "call-1",
			WorktreeBranch: "feat/plan07",
		},
		Items: []PeerSessionInfo{{
			ID:            "sess-peer",
			Address:       "reviewer [sess-peer]",
			Name:          "reviewer",
			Title:         "Reviewer",
			Linked:        true,
			Status:        "waiting",
			StatusLabel:   "等人",
			WaitingReason: "approval",
			CurrentTodo:   "audit diff (1/2)",
			ProjectID:     "proj-1",
			CWD:           "/repo",
			UpdatedAtUnix: 1700000100,
		}},
		Total:   1,
		Offset:  0,
		Limit:   50,
		HasMore: false,
	}
	readReq := PeerReadRequest{To: "reviewer", Start: "tail", Offset: 0, Limit: 20, MaxChars: 12000, Query: "diff"}
	readResp := PeerReadResponse{
		SessionID:     "sess-peer",
		Address:       "reviewer [sess-peer]",
		Label:         "reviewer",
		Title:         "Reviewer",
		Start:         "tail",
		Offset:        0,
		Returned:      1,
		TotalMatched:  2,
		TotalMessages: 5,
		HasMore:       true,
		NextOffset:    1,
		Messages: []PeerReadMessage{{
			Seq:           4,
			Role:          "assistant",
			Text:          "diff looks clean",
			CreatedAtUnix: 1700000200,
			Truncated:     true,
		}},
		Formatted: "Session: Reviewer [sess-peer]",
	}
	sendReq := PeerSendRequest{To: "reviewer", Message: "please check step 1"}
	sendResp := PeerSendResponse{
		LetterID:    "let-1",
		FromSession: "sess-self",
		ToSession:   "sess-peer",
		ToAddress:   "reviewer [sess-peer]",
		ToLabel:     "reviewer",
		ToName:      "reviewer",
		Preview:     "please check step 1",
		Fate:        "queued",
		Reason:      "",
		SentAtUnix:  1700000300,
	}
	recReq := PeerReceiptsRequest{SessionID: "sess-self", LetterIDs: []string{"let-1"}, Limit: 10}
	recResp := PeerReceiptsResponse{
		Receipts: []PeerReceipt{{
			LetterID:      "let-1",
			FromSession:   "sess-self",
			ToSession:     "sess-peer",
			ToLabel:       "reviewer",
			ToName:        "reviewer",
			Preview:       "please check step 1",
			Fate:          "delivered",
			Reason:        "accepted",
			UpdatedAtUnix: 1700000350,
		}},
	}

	assertRoundtrip := func(name string, in any, dst any, wantKeys ...string) {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		for _, k := range wantKeys {
			if !strings.Contains(string(b), `"`+k+`"`) {
				t.Fatalf("%s missing json key %q: %s", name, k, string(b))
			}
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
	}

	var gotListReq PeerListRequest
	assertRoundtrip("PeerListRequest", listReq, &gotListReq, "linked", "offset", "limit", "query")
	var gotListResp PeerListResponse
	assertRoundtrip("PeerListResponse", listResp, &gotListResp, "self", "originAddress", "reportBack", "callIn", "worktreeBranch", "statusLabel", "waitingReason", "currentTodo", "projectId", "updatedAtUnix", "hasMore")
	if gotListResp.Self != listResp.Self || len(gotListResp.Items) != 1 || gotListResp.Items[0] != listResp.Items[0] {
		t.Fatalf("PeerListResponse roundtrip mismatch: got=%+v", gotListResp)
	}
	var gotReadReq PeerReadRequest
	assertRoundtrip("PeerReadRequest", readReq, &gotReadReq, "to", "start", "maxChars", "query")
	var gotReadResp PeerReadResponse
	assertRoundtrip("PeerReadResponse", readResp, &gotReadResp, "sessionId", "totalMatched", "totalMessages", "nextOffset", "createdAtUnix", "truncated", "formatted")
	if gotReadResp.SessionID != readResp.SessionID || len(gotReadResp.Messages) != 1 || gotReadResp.Messages[0] != readResp.Messages[0] {
		t.Fatalf("PeerReadResponse roundtrip mismatch: got=%+v", gotReadResp)
	}
	var gotSendReq PeerSendRequest
	assertRoundtrip("PeerSendRequest", sendReq, &gotSendReq, "to", "message")
	var gotSendResp PeerSendResponse
	assertRoundtrip("PeerSendResponse", sendResp, &gotSendResp, "letterId", "fromSession", "toSession", "toAddress", "toLabel", "toName", "preview", "fate", "sentAtUnix")
	if gotSendResp != sendResp {
		t.Fatalf("PeerSendResponse roundtrip mismatch: got=%+v want=%+v", gotSendResp, sendResp)
	}
	var gotRecReq PeerReceiptsRequest
	assertRoundtrip("PeerReceiptsRequest", recReq, &gotRecReq, "sessionId", "letterIds", "limit")
	var gotRecResp PeerReceiptsResponse
	assertRoundtrip("PeerReceiptsResponse", recResp, &gotRecResp, "receipts", "updatedAtUnix")
	if len(gotRecResp.Receipts) != 1 || gotRecResp.Receipts[0] != recResp.Receipts[0] {
		t.Fatalf("PeerReceiptsResponse roundtrip mismatch: got=%+v", gotRecResp)
	}

	// 验证 manifest-v2.schema.json 同步清除了 host_native 与 nativeView，保留 sessions.peer 与 presentation=html。
	schemaBytes, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	if _, err := strictjson.Parse(schemaBytes, 24); err != nil {
		t.Fatalf("manifest-v2.schema.json invalid strict JSON: %v", err)
	}
	schemaText := string(schemaBytes)
	for _, token := range []string{`"sessions.peer"`, `"start_pane_item"`, `"presentation"`, `"html"`} {
		if !strings.Contains(schemaText, token) {
			t.Fatalf("manifest-v2.schema.json missing %s", token)
		}
	}
	for _, retired := range []string{`"host_native"`, `"nativeView"`, `"summary_card"`, `"diff_workspace"`, `"media_gallery"`, `"terminal_session"`, `"web_surface"`} {
		if strings.Contains(schemaText, retired) {
			t.Fatalf("manifest-v2.schema.json must not contain retired token %s", retired)
		}
	}
}
