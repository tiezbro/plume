// native_and_peer_test.go 验证 host_native 原生视图原型、start_pane_item 槽位与 sessions.peer 能力契约的正反例及编解码往返。
package pluginapi

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestUISlotPresentationAndNativeViewValidation(t *testing.T) {
	if !ValidUISlotPresentation(PresentationHTML) || !ValidUISlotPresentation(PresentationHostNative) {
		t.Fatal("expected html and host_native presentations valid")
	}
	for _, bad := range []UISlotPresentation{"", "native", "webview"} {
		if ValidUISlotPresentation(bad) {
			t.Fatalf("expected presentation %q invalid", bad)
		}
	}

	allViews := []NativeViewKind{
		NativeViewSummaryCard,
		NativeViewDiff,
		NativeViewGallery,
		NativeViewChildSession,
		NativeViewTerminal,
		NativeViewWebSurface,
	}
	for _, v := range allViews {
		if !ValidNativeViewKind(v) {
			t.Fatalf("expected native view %q valid", v)
		}
	}
	for _, bad := range []NativeViewKind{"", "custom", "plume.review"} {
		if ValidNativeViewKind(bad) {
			t.Fatalf("expected native view %q invalid", bad)
		}
	}

	if !ValidUISlotKind(UISlotStartPaneItem) {
		t.Fatal("expected UISlotStartPaneItem valid")
	}
	if IsMountableViewSlot(UISlotStartPaneItem) || IsMountableViewSlot(UISlotComposerItem) || IsMountableViewSlot(UISlotPageSidebar) {
		t.Fatal("light slots must not be treated as mountable view slots")
	}

	// 1. 合法 host_native（全部 6 类原型）+ 合法 html + 合法 start_pane_item + CapSessionPeer 往返解析。
	m := baseManifestForSlotTest([]UISlotDecl{
		{
			Kind:         UISlotToolCard,
			ID:           "review-card",
			Title:        "Review Brief",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewSummaryCard,
			Tools:        []string{"review_brief"},
		},
		{
			Kind:         UISlotPanel,
			ID:           "diff-panel",
			Title:        "Diff",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewDiff,
		},
		{
			Kind:         UISlotConversationCard,
			ID:           "gallery-card",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewGallery,
		},
		{
			Kind:         UISlotAgentDelivery,
			ID:           "child-card",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewChildSession,
		},
		{
			Kind:         UISlotCodeBlock,
			ID:           "term-view",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewTerminal,
			Languages:    []string{"shell"},
		},
		{
			Kind:         UISlotPage,
			ID:           "web-page",
			Title:        "Browser",
			Presentation: PresentationHostNative,
			NativeView:   NativeViewWebSurface,
		},
		{
			Kind:         UISlotPanel,
			ID:           "html-panel",
			Title:        "HTML",
			Presentation: PresentationHTML,
			Entry:        "ui/panel.html",
		},
		{
			Kind:  UISlotStartPaneItem,
			ID:    "start-summary",
			Title: "Summary",
			Icon:  "file-text",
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
		t.Fatalf("ParseManifest valid host_native + start_pane_item failed: %v", err)
	}
	if len(parsed.UISlots) != 8 {
		t.Fatalf("expected 8 slots, got %d", len(parsed.UISlots))
	}
	if parsed.UISlots[0].Presentation != PresentationHostNative || parsed.UISlots[0].NativeView != NativeViewSummaryCard {
		t.Fatalf("unexpected parsed host_native slot: %+v", parsed.UISlots[0])
	}
	if parsed.UISlots[6].Presentation != PresentationHTML || parsed.UISlots[6].Entry != "ui/panel.html" {
		t.Fatalf("unexpected parsed html slot: %+v", parsed.UISlots[6])
	}
	if parsed.UISlots[7].Kind != UISlotStartPaneItem {
		t.Fatalf("unexpected start_pane_item slot: %+v", parsed.UISlots[7])
	}

	// 2. 反例矩阵：覆盖 host_native 缺 nativeView、带 entry、非可挂载槽位、非 host_native 写 nativeView 等全部非法组合。
	badSlotCases := []struct {
		name string
		slot UISlotDecl
	}{
		{
			name: "host_native missing nativeView",
			slot: UISlotDecl{Kind: UISlotToolCard, ID: "s1", Presentation: PresentationHostNative},
		},
		{
			name: "host_native invalid nativeView",
			slot: UISlotDecl{Kind: UISlotToolCard, ID: "s1", Presentation: PresentationHostNative, NativeView: "custom_view"},
		},
		{
			name: "host_native with html entry",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: PresentationHostNative, NativeView: NativeViewDiff, Entry: "ui/panel.html"},
		},
		{
			name: "host_native on composer_item light slot",
			slot: UISlotDecl{Kind: UISlotComposerItem, ID: "s1", Presentation: PresentationHostNative, NativeView: NativeViewSummaryCard},
		},
		{
			name: "host_native on start_pane_item light slot",
			slot: UISlotDecl{Kind: UISlotStartPaneItem, ID: "s1", Presentation: PresentationHostNative, NativeView: NativeViewSummaryCard},
		},
		{
			name: "host_native on page_sidebar light slot",
			slot: UISlotDecl{Kind: UISlotPageSidebar, ID: "s1", Presentation: PresentationHostNative, NativeView: NativeViewSummaryCard},
		},
		{
			name: "default presentation with nativeView",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Entry: "ui/panel.html", NativeView: NativeViewDiff},
		},
		{
			name: "html presentation with nativeView",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: PresentationHTML, Entry: "ui/panel.html", NativeView: NativeViewDiff},
		},
		{
			name: "invalid presentation value",
			slot: UISlotDecl{Kind: UISlotPanel, ID: "s1", Presentation: "canvas"},
		},
		{
			name: "html presentation on non-mountable slot",
			slot: UISlotDecl{Kind: UISlotStartPaneItem, ID: "s1", Presentation: PresentationHTML},
		},
		{
			name: "start_pane_item with html entry",
			slot: UISlotDecl{Kind: UISlotStartPaneItem, ID: "s1", Entry: "ui/panel.html"},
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

	// 3. 显式空串 presentation / nativeView 在 JSON 解码期即被拒绝。
	for _, badRaw := range []string{
		`{"manifestVersion":2,"id":"com.acme.empty","version":"1.0.0","displayName":"Empty","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"p1","presentation":""}]}`,
		`{"manifestVersion":2,"id":"com.acme.empty","version":"1.0.0","displayName":"Empty","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"p1","nativeView":""}]}`,
	} {
		if _, err := ParseManifest([]byte(badRaw)); err == nil {
			t.Fatalf("expected empty presentation/nativeView rejected: %s", badRaw)
		}
	}

	// 4. Manifest.Validate 仍严格拒绝外部声明 plume.* 保留命名空间。
	reserved := baseManifestForSlotTest([]UISlotDecl{
		{Kind: UISlotToolCard, ID: "c1", Presentation: PresentationHostNative, NativeView: NativeViewSummaryCard},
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

	// 验证 manifest-v2.schema.json 同步了全部新增枚举与字段且为合法严格 JSON。
	schemaBytes, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	if _, err := strictjson.Parse(schemaBytes, 24); err != nil {
		t.Fatalf("manifest-v2.schema.json invalid strict JSON: %v", err)
	}
	schemaText := string(schemaBytes)
	for _, token := range []string{
		`"sessions.peer"`, `"start_pane_item"`, `"presentation"`, `"host_native"`,
		`"nativeView"`, `"summary_card"`, `"diff"`, `"gallery"`, `"child_session"`, `"terminal"`, `"web_surface"`,
	} {
		if !strings.Contains(schemaText, token) {
			t.Fatalf("manifest-v2.schema.json missing %s", token)
		}
	}
}
