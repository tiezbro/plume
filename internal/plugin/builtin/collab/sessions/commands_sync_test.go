// commands_sync_test.go 覆盖 plume.sessions 的实时回执推送、回合结束已回复结算、Cmd+K 状态命令、限流对统计与关联名册完整翻页。
package sessions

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
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestSessionsLiveReceiptsMarkRepliedInspectAndFullRosterPagination(t *testing.T) {
	var (
		mu          sync.Mutex
		receiptFate = "queued"
	)
	markRepliedCh := make(chan map[string]any, 4)

	srv, manifest := NewServer(pluginapi.Identity{ID: PluginID, Version: "1.0.0"})
	if len(manifest.Commands) != 1 || manifest.Commands[0].Name != InspectStatusCommandName {
		t.Fatalf("expected inspect status command in manifest, got %+v", manifest.Commands)
	}

	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(pluginapi.CapSessionPeer, pluginapi.CapUIPublish, pluginapi.CapUIHostAction),
		plugintest.WithSessionID("s-origin"),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch strings.ToLower(strings.TrimSpace(req.Action)) {
			case "stats":
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"activePairs":7,"maxPairs":256}`)}, nil
			case "mark_replied":
				var body map[string]any
				_ = json.Unmarshal(req.Payload, &body)
				mu.Lock()
				receiptFate = "replied"
				mu.Unlock()
				select {
				case markRepliedCh <- body:
				default:
				}
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{"ok":true,"marked":1}`)}, nil
			case "receipts":
				mu.Lock()
				fate := receiptFate
				mu.Unlock()
				data, _ := json.Marshal(pluginapi.PeerReceiptsResponse{
					Receipts: []pluginapi.PeerReceipt{
						{LetterID: "let-live-1", FromSession: "s-origin", ToSession: "s-peer", ToLabel: "Peer", Fate: fate},
					},
				})
				return pluginapi.CapabilityResult{Data: data}, nil
			case "list":
				var in pluginapi.PeerListRequest
				_ = json.Unmarshal(req.Payload, &in)
				// 构造 2 页共 55 条关联会话以验证 >50 完整翻页汇聚。
				const totalPeers = 55
				pageSize := 30
				if in.Offset >= totalPeers {
					data, _ := json.Marshal(pluginapi.PeerListResponse{Total: totalPeers})
					return pluginapi.CapabilityResult{Data: data}, nil
				}
				end := min(in.Offset+pageSize, totalPeers)
				items := make([]pluginapi.PeerSessionInfo, 0, end-in.Offset)
				for i := in.Offset; i < end; i++ {
					items = append(items, pluginapi.PeerSessionInfo{
						ID:      fmt.Sprintf("s-linked-%02d", i+1),
						Address: fmt.Sprintf("peer-%02d [s-linked-%02d]", i+1, i+1),
						Title:   fmt.Sprintf("Peer %02d", i+1),
						Linked:  true,
					})
				}
				data, _ := json.Marshal(pluginapi.PeerListResponse{
					Self:    pluginapi.PeerSelfContext{SessionID: "s-origin", Title: "Origin"},
					Items:   items,
					Total:   totalPeers,
					HasMore: end < totalPeers,
				})
				return pluginapi.CapabilityResult{Data: data}, nil
			default:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			}
		}),
	)

	// 1. 设置页文档应包含限流对统计 7 / 256。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI(settings) failed: %v", err)
	}
	foundPairs := false
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == SettingsSlotID && len(pub.Document) > 0 {
			var doc uischema.Document
			if json.Unmarshal(pub.Document, &doc) == nil && strings.Contains(string(pub.Document), "7 / 256") {
				foundPairs = true
			}
		}
	}
	if !foundPairs {
		t.Fatalf("expected activePairs/maxPairs (7 / 256) in settings document")
	}

	// 2. Cmd+K 状态检查命令可执行并汇总可见同伴、关联数与限流对。
	cmds, err := h.ListCommands()
	if err != nil || len(cmds.Commands) != 1 || cmds.Commands[0].Name != InspectStatusCommandName {
		t.Fatalf("unexpected ListCommands: %+v err=%v", cmds, err)
	}
	cmdResp, err := h.ExecCommand(pluginapi.CommandExecRequest{
		Command:   InspectStatusCommandName,
		SessionID: "s-origin",
	})
	if err != nil || !cmdResp.Handled || !strings.Contains(cmdResp.Output, "55") || !strings.Contains(cmdResp.Output, "7/256") {
		t.Fatalf("unexpected inspect command response: %+v err=%v", cmdResp, err)
	}

	// 3. InterceptModelContext 应按 HasMore 完整翻页汇聚全部 55 条关联会话。
	icResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-origin",
		Payload:   json.RawMessage(`{"sections":[]}`),
	})
	if err != nil || !strings.Contains(string(icResp.Patch), "s-linked-55") {
		t.Fatalf("expected full paginated linked roster containing s-linked-55, got patch=%s err=%v", string(icResp.Patch), err)
	}

	// 4. 挂载回执卡后，receipts.changed RPC 应立即推送最新已回复态。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "card-let-1",
		SlotID:    SendMessageCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "s-origin",
		MountSeq:  2,
		Context:   json.RawMessage(`{"details":{"letterId":"let-live-1","toSession":"s-peer","fate":"queued"}}`),
	}); err != nil {
		t.Fatalf("MountUI(card) failed: %v", err)
	}
	mu.Lock()
	receiptFate = "replied"
	mu.Unlock()
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SendMessageCardSlotID,
		Method:    RPCReceiptsChanged,
		Args:      json.RawMessage(`{"letterId":"let-live-1","fromSession":"s-origin","toSession":"s-peer","fate":"replied"}`),
	}); err != nil {
		t.Fatalf("CallUIRPC(receipts.changed) failed: %v", err)
	}
	gotReplied := false
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == "card-let-1" && pub.Event == cardUpdateEvt && strings.Contains(string(pub.Payload), `"fate":"replied"`) {
			gotReplied = true
		}
	}
	if !gotReplied {
		t.Fatalf("expected card.updated with status=replied after receipts.changed RPC")
	}

	// 5. EventTurnFinished 应触发 mark_replied 动作结清来源来信。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev:turn-9",
		SessionID: "s-peer",
		TurnID:    "turn-9",
		Outcome:   pluginapi.OutcomeCompleted,
		Payload:   json.RawMessage(`{"reportTo":"s-origin"}`),
	}); err != nil {
		t.Fatalf("EmitHook(EventTurnFinished) failed: %v", err)
	}
	var gotMark map[string]any
	select {
	case gotMark = <-markRepliedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for mark_replied capability call on turn finished")
	}
	if gotMark["sessionId"] != "s-peer" || gotMark["reportTo"] != "s-origin" {
		t.Fatalf("expected mark_replied capability call on turn finished, got %+v", gotMark)
	}
}
