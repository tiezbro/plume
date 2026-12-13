// server_test.go 通过 plugintest 真双工管道端到端验证 plume.sessions 纯契约插件的清单校验、
// list_sessions/read_session/send_message 工具、InterceptModelContext 零动态态注入、
// ui.mount 实时回执刷新、open_session 会话跳转、native_settings 统计面板与多语切换（纯事件驱动断言）。
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func waitForPublishedUI(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody) bool,
) pluginapi.UIPublishBody {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if match(pubs[i]) {
				return pubs[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published UI: %s (total=%d)", desc, len(h.PublishedUIs()))
		case <-ticker.C:
		}
	}
}

func marshalCap(t *testing.T, v any) pluginapi.CapabilityResult {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal capability response failed: %v", err)
	}
	return pluginapi.CapabilityResult{Data: raw}
}

func collectNodeTexts(nodes []uischema.Node) []string {
	var out []string
	var walk func(list []uischema.Node)
	walk = func(list []uischema.Node) {
		for _, n := range list {
			if n.Text != "" {
				out = append(out, n.Text)
			}
			if n.Label != "" {
				out = append(out, n.Label)
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)
	return out
}

func TestManifestDefaultsCapabilitiesSlotsAndExternalPortability(t *testing.T) {
	srv, m := NewServer(pluginapi.Identity{})
	if srv.Identity().ID != PluginID || srv.Identity().Version != "1.0.0" {
		t.Fatalf("unexpected default identity: %+v", srv.Identity())
	}
	if m.ManifestVersion != pluginapi.ManifestVersion || m.ID != PluginID || m.Runtime != pluginapi.RuntimeNativeBin {
		t.Fatalf("unexpected manifest header: %+v", m)
	}
	if !IsSessionTool(ToolListSessions) || !IsSessionTool(ToolReadSession) || !IsSessionTool(ToolSendMessage) || IsSessionTool("bash") {
		t.Fatal("IsSessionTool classification mismatch")
	}

	// 核验 5 项必需能力。
	wantCaps := map[pluginapi.Capability]bool{
		pluginapi.CapSessionPeer:  false,
		pluginapi.CapUIPublish:    false,
		pluginapi.CapUIHostAction: false,
		pluginapi.CapStoreRead:    false,
		pluginapi.CapStoreWrite:   false,
	}
	for _, cg := range m.Capabilities {
		if _, ok := wantCaps[cg.Name]; ok {
			wantCaps[cg.Name] = true
		}
	}
	for capName, seen := range wantCaps {
		if !seen {
			t.Fatalf("manifest missing required capability %q", capName)
		}
	}

	// 核验 3 个 TopLevelOnly 工具与 ReadOnly 属性。
	if len(m.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(m.Tools))
	}
	toolMap := make(map[string]pluginapi.ToolDef, len(m.Tools))
	for _, td := range m.Tools {
		toolMap[td.Name] = td
		if !td.TopLevelOnly {
			t.Fatalf("tool %q must declare TopLevelOnly=true", td.Name)
		}
	}
	if !toolMap[ToolListSessions].ReadOnly || !toolMap[ToolReadSession].ReadOnly || toolMap[ToolSendMessage].ReadOnly {
		t.Fatalf("unexpected ReadOnly flags: %+v", toolMap)
	}

	// 核验 InterceptModelContext Before Order=30。
	if len(m.Interceptors) != 1 ||
		m.Interceptors[0].Hook != pluginapi.InterceptModelContext ||
		m.Interceptors[0].Phase != pluginapi.PhaseBefore ||
		m.Interceptors[0].Order != 30 {
		t.Fatalf("unexpected interceptors: %+v", m.Interceptors)
	}

	// 核验 3 个生命周期事件。
	wantEvents := []pluginapi.EventHook{
		pluginapi.EventTurnFinished,
		pluginapi.EventSessionDeleted,
		pluginapi.EventSessionArchived,
	}
	for _, ev := range wantEvents {
		if !slices.Contains(m.Events, ev) {
			t.Fatalf("manifest missing event %q in %+v", ev, m.Events)
		}
	}

	// 核验 2 个 UI 槽位：host_native summary_card 的 send-message-card 与 native_settings。
	var gotCard, gotSettings bool
	for _, sl := range m.UISlots {
		switch sl.Kind {
		case pluginapi.UISlotToolCard:
			if sl.ID == SendMessageCardSlotID &&
				slices.Equal(sl.Tools, []string{ToolSendMessage}) &&
				sl.Presentation == pluginapi.PresentationHostNative &&
				sl.NativeView == pluginapi.NativeViewSummaryCard {
				gotCard = true
			}
		case pluginapi.UISlotNativeSettings:
			if sl.ID == SettingsSlotID {
				gotSettings = true
			}
		}
	}
	if !gotCard || !gotSettings {
		t.Fatalf("manifest uiSlots mismatch: gotCard=%v gotSettings=%v slots=%+v", gotCard, gotSettings, m.UISlots)
	}

	// 使用外部非保留发行 ID + 占位产物必须完整通过 pluginapi.Manifest.Validate。
	_, extM := NewServer(pluginapi.Identity{ID: "market.sessions", Version: "1.2.3"})
	extM.Artifacts = map[string]pluginapi.Artifact{
		"linux-amd64": {
			Path:   "bin/linux-amd64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   1024,
		},
	}
	if err := extM.Validate(); err != nil {
		t.Fatalf("external manifest validation failed: %v", err)
	}
}

func TestToolsListReadAndSendMessageWithSummaryCard(t *testing.T) {
	var (
		mu          sync.Mutex
		gotListReq  pluginapi.PeerListRequest
		gotReadReq  pluginapi.PeerReadRequest
		gotSendReq  pluginapi.PeerSendRequest
		sendFailErr error
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-origin"),
		plugintest.WithCapabilities(
			pluginapi.CapSessionPeer,
			pluginapi.CapUIPublish,
			pluginapi.CapUIHostAction,
			pluginapi.CapStoreRead,
			pluginapi.CapStoreWrite,
		),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "list":
				var in pluginapi.PeerListRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				mu.Lock()
				gotListReq = in
				mu.Unlock()
				return marshalCap(t, pluginapi.PeerListResponse{
					Self: pluginapi.PeerSelfContext{SessionID: req.SessionID, Name: "main", Title: "主协调"},
					Items: []pluginapi.PeerSessionInfo{
						{
							ID:          "s-worker-1",
							Address:     "worker-1 [s-worker-1]",
							Name:        "worker-1",
							Title:       "后端实现",
							Linked:      true,
							Status:      "working",
							StatusLabel: "干活",
							CurrentTodo: "补齐单测 (1/2)",
						},
						{
							ID:            "s-worker-2",
							Address:       "worker-2 [s-worker-2]",
							Name:          "worker-2",
							Title:         "安全评审",
							Linked:        true,
							Status:        "waiting",
							WaitingReason: "approval:bash",
						},
					},
					Total:   5,
					Offset:  in.Offset,
					Limit:   in.Limit,
					HasMore: true,
				}), nil

			case "read":
				var in pluginapi.PeerReadRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				mu.Lock()
				gotReadReq = in
				mu.Unlock()
				if in.To == "forbidden" {
					return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "target session not visible")
				}
				if in.Start == "tail" {
					// 模拟宿主不返回 Formatted 时，插件纯标准库回退格式化分页结果。
					return marshalCap(t, pluginapi.PeerReadResponse{
						SessionID:     "s-worker-1",
						Label:         "worker-1",
						Title:         "后端实现",
						Start:         "tail",
						Offset:        in.Offset,
						Returned:      2,
						TotalMatched:  4,
						TotalMessages: 10,
						HasMore:       true,
						NextOffset:    in.Offset + 2,
						Messages: []pluginapi.PeerReadMessage{
							{Seq: 8, Role: "user", Text: "检查 auth token 刷新"},
							{Seq: 9, Role: "assistant", Text: "已补齐 auth token 刷新逻辑", Truncated: true},
						},
					}), nil
				}
				return marshalCap(t, pluginapi.PeerReadResponse{
					SessionID:     "s-worker-1",
					Label:         "worker-1",
					Start:         "head",
					Offset:        0,
					Returned:      1,
					TotalMatched:  1,
					TotalMessages: 1,
					Formatted:     "Session: worker-1 [s-worker-1]\nPage: start=head offset=0 returned=1/1 hasMore=false\n\n--- #1 [assistant] ---\nhost formatted transcript",
				}), nil

			case "send":
				var in pluginapi.PeerSendRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				mu.Lock()
				gotSendReq = in
				fail := sendFailErr
				mu.Unlock()
				if fail != nil {
					return pluginapi.CapabilityResult{}, fail
				}
				return marshalCap(t, pluginapi.PeerSendResponse{
					LetterID:    "let-100",
					FromSession: req.SessionID,
					ToSession:   "s-worker-1",
					ToAddress:   "worker-1 [s-worker-1]",
					ToLabel:     "worker-1",
					ToName:      "worker-1",
					Preview:     "请核对接口字段",
					Fate:        "queued",
				}), nil

			case "receipts":
				return marshalCap(t, pluginapi.PeerReceiptsResponse{}), nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	// 1. list_sessions 分页与筛选参数透传及结构化 Details。
	listOut, err := h.CallTool(ToolListSessions, map[string]any{
		"linked": true,
		"offset": 1,
		"limit":  2,
		"query":  "worker",
	})
	if err != nil || listOut.Result.IsError {
		t.Fatalf("list_sessions failed: out=%+v err=%v", listOut, err)
	}
	mu.Lock()
	capturedList := gotListReq
	mu.Unlock()
	if !capturedList.Linked || capturedList.Offset != 1 || capturedList.Limit != 2 || capturedList.Query != "worker" {
		t.Fatalf("list_sessions did not forward pagination/filter args: %+v", capturedList)
	}
	for _, want := range []string{"Visible peer sessions (2/5)", "offset=1", "hasMore=true", "nextOffset=3", "worker-1 [s-worker-1]", "干活", "补齐单测 (1/2)", "worker-2 [s-worker-2]", "等人", "approval:bash"} {
		if !strings.Contains(listOut.Result.Content, want) {
			t.Fatalf("list_sessions content missing %q:\n%s", want, listOut.Result.Content)
		}
	}
	var listDet struct {
		Linked  bool            `json:"linked"`
		Total   int             `json:"total"`
		Offset  int             `json:"offset"`
		HasMore bool            `json:"hasMore"`
		Items   []ListedSession `json:"items"`
	}
	if err := json.Unmarshal(listOut.Result.Details, &listDet); err != nil {
		t.Fatalf("unmarshal list_sessions details: %v", err)
	}
	if !listDet.Linked || listDet.Total != 5 || listDet.Offset != 1 || !listDet.HasMore || len(listDet.Items) != 2 {
		t.Fatalf("unexpected list_sessions details: %+v", listDet)
	}

	// 2. read_session 宿主 Formatted 直出与纯标准库分页回退格式化。
	readHead, err := h.CallTool(ToolReadSession, map[string]any{"to": "worker-1"})
	if err != nil || readHead.Result.IsError {
		t.Fatalf("read_session head failed: out=%+v err=%v", readHead, err)
	}
	if !strings.Contains(readHead.Result.Content, "host formatted transcript") {
		t.Fatalf("expected host formatted transcript, got:\n%s", readHead.Result.Content)
	}

	readTail, err := h.CallTool(ToolReadSession, map[string]any{
		"to":       "worker-1",
		"start":    "tail",
		"offset":   2,
		"limit":    2,
		"maxChars": MaxReadChars + 5000,
		"query":    "auth token",
	})
	if err != nil || readTail.Result.IsError {
		t.Fatalf("read_session tail failed: out=%+v err=%v", readTail, err)
	}
	mu.Lock()
	capturedRead := gotReadReq
	mu.Unlock()
	if capturedRead.To != "worker-1" || capturedRead.Start != "tail" || capturedRead.Offset != 2 || capturedRead.Limit != 2 || capturedRead.MaxChars != MaxReadChars || capturedRead.Query != "auth token" {
		t.Fatalf("unexpected read_session forwarded args: %+v", capturedRead)
	}
	for _, want := range []string{"Session: worker-1 [s-worker-1]", "start=tail offset=2 returned=2/4", `query="auth token"`, "hasMore=true nextOffset=4", "--- #8 [user] ---", "--- #9 [assistant] (truncated) ---"} {
		if !strings.Contains(readTail.Result.Content, want) {
			t.Fatalf("read_session fallback content missing %q:\n%s", want, readTail.Result.Content)
		}
	}

	// 不可见目标错误以 IsError 工具输出优雅反馈给模型。
	readDenied, err := h.CallTool(ToolReadSession, map[string]any{"to": "forbidden"})
	if err != nil || !readDenied.Result.IsError || !strings.Contains(readDenied.Result.Content, "not visible") {
		t.Fatalf("expected IsError tool result on denied read, got out=%+v err=%v", readDenied, err)
	}

	// 3. send_message 返回兼容 SendMessageDetails 与通用 summaryCard（含 openSession 动作契约）。
	fullBody := "请核对接口字段\n第二行详细上下文"
	sendOut, err := h.CallTool(ToolSendMessage, map[string]any{
		"to":      "worker-1",
		"message": fullBody,
	})
	if err != nil || sendOut.Result.IsError {
		t.Fatalf("send_message failed: out=%+v err=%v", sendOut, err)
	}
	mu.Lock()
	capturedSend := gotSendReq
	mu.Unlock()
	if capturedSend.To != "worker-1" || capturedSend.Message != fullBody {
		t.Fatalf("unexpected send_message request: %+v", capturedSend)
	}

	var sendDet SendMessageDetails
	if err := json.Unmarshal(sendOut.Result.Details, &sendDet); err != nil {
		t.Fatalf("unmarshal send_message details failed: %v", err)
	}
	if sendDet.LetterID != "let-100" || sendDet.FromSession != "s-origin" || sendDet.ToSession != "s-worker-1" ||
		sendDet.ToLabel != "worker-1" || sendDet.ToName != "worker-1" || sendDet.Preview != "请核对接口字段" || sendDet.Fate != "queued" {
		t.Fatalf("unexpected SendMessageDetails fields: %+v", sendDet)
	}
	if sendDet.SummaryCard == nil {
		t.Fatal("send_message Details missing summaryCard")
	}
	card := sendDet.SummaryCard
	if card.Title != "发送至 worker-1" || card.Icon != "send" || card.Status != "排队中" || card.StatusTone != "info" ||
		card.Preview != "请核对接口字段" || card.Body != fullBody {
		t.Fatalf("unexpected summaryCard: %+v", card)
	}
	if card.PrimaryAction == nil ||
		card.PrimaryAction.ID != "jump-session" ||
		card.PrimaryAction.Label != "跳转会话" ||
		card.PrimaryAction.Icon != "arrow-up-right" ||
		card.PrimaryAction.HostAction != string(uischema.HostActionOpenSession) ||
		card.PrimaryAction.Target != "s-worker-1" ||
		card.PrimaryAction.TargetKind != "session" ||
		card.PrimaryAction.TargetSessionID != "s-worker-1" {
		t.Fatalf("unexpected summaryCard.primaryAction: %+v", card.PrimaryAction)
	}

	// 4. send_message 失败时返回 IsError 且附带未送达 summaryCard（无跳转按钮）。
	mu.Lock()
	sendFailErr = pluginapi.NewError(pluginapi.CodeInvalidArgument, "duplicate message within 30s")
	mu.Unlock()
	failOut, err := h.CallTool(ToolSendMessage, map[string]any{"to": "worker-1", "message": "dup"})
	if err != nil || !failOut.Result.IsError {
		t.Fatalf("expected failed send_message IsError=true, got out=%+v err=%v", failOut, err)
	}
	var failDet SendMessageDetails
	if err := json.Unmarshal(failOut.Result.Details, &failDet); err != nil || failDet.SummaryCard == nil {
		t.Fatalf("expected summaryCard on failed send_message, got det=%+v err=%v", failDet, err)
	}
	if failDet.SummaryCard.Status != "未送达" || failDet.SummaryCard.StatusTone != "danger" || !strings.Contains(failDet.SummaryCard.ErrorText, "duplicate") {
		t.Fatalf("unexpected failed summaryCard: %+v", failDet.SummaryCard)
	}
}

func TestInterceptModelContextOriginAndCacheSafeRoster(t *testing.T) {
	var phase atomic.Int32

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-worker-a"),
		plugintest.WithCapabilities(pluginapi.CapSessionPeer, pluginapi.CapUIPublish),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == "receipts" {
				return marshalCap(t, pluginapi.PeerReceiptsResponse{}), nil
			}
			if req.Action != "list" {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
			var in pluginapi.PeerListRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil || !in.Linked {
				t.Errorf("InterceptModelContext must query PeerListRequest{Linked:true}, got %s", string(req.Payload))
			}

			switch req.SessionID {
			case "s-child":
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "child sessions cannot access peers")
			case "s-solo":
				return marshalCap(t, pluginapi.PeerListResponse{
					Self:  pluginapi.PeerSelfContext{SessionID: "s-solo", Title: "独立散聊"},
					Items: nil,
				}), nil
			}

			// 故意在两次调用间剧烈变动动态态字段，验证 ROSTER_SECTION 字节级完全稳定。
			st, stLabel, waitReason, todo, updated := "working", "干活", "", "步骤一", int64(1700000100)
			if phase.Load() == 1 {
				st, stLabel, waitReason, todo, updated = "waiting", "等人", "rm -rf /tmp", "步骤二", int64(1700009999)
			}
			return marshalCap(t, pluginapi.PeerListResponse{
				Self: pluginapi.PeerSelfContext{
					SessionID:     "s-worker-a",
					Name:          "backend",
					Title:         "后端实现",
					OriginID:      "s-origin",
					OriginAddress: "主设计 [s-origin]",
					OriginTitle:   "主设计",
					ReportBack:    true,
				},
				Items: []pluginapi.PeerSessionInfo{
					{
						ID:            "s-origin",
						Address:       "主设计 [s-origin]",
						Title:         "主设计",
						Linked:        true,
						Status:        st,
						StatusLabel:   stLabel,
						WaitingReason: waitReason,
						CurrentTodo:   todo,
						UpdatedAtUnix: updated,
					},
					{
						ID:            "s-worker-b",
						Address:       "frontend [s-worker-b]",
						Name:          "frontend",
						Title:         "前端联调",
						Linked:        true,
						Status:        st,
						StatusLabel:   stLabel,
						WaitingReason: waitReason,
						CurrentTodo:   todo,
						UpdatedAtUnix: updated,
					},
				},
			}), nil
		}),
	)

	// 1. 首次调用（phase=0）：同时注入 ORIGIN_SECTION（含 reportBack 指引）与 ROSTER_SECTION，且带 removeSections 幂等清理。
	resp0, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-worker-a",
		Payload:   json.RawMessage(`{"sessionId":"s-worker-a","sections":[{"id":"identity","text":"You are Plume"}]}`),
	})
	if err != nil {
		t.Fatalf("Intercept phase 0 failed: %v", err)
	}
	var patch0 ModelContextPatch
	if err := json.Unmarshal(resp0.Patch, &patch0); err != nil {
		t.Fatalf("unmarshal patch0 failed: %v raw=%s", err, string(resp0.Patch))
	}
	if !slices.Equal(patch0.RemoveSections, []string{OriginSectionID, RosterSectionID}) {
		t.Fatalf("unexpected removeSections: %+v", patch0.RemoveSections)
	}
	if len(patch0.AddSections) != 2 || patch0.AddSections[0].ID != OriginSectionID || patch0.AddSections[1].ID != RosterSectionID {
		t.Fatalf("unexpected addSections: %+v", patch0.AddSections)
	}
	originText := patch0.AddSections[0].Text
	for _, want := range []string{"## Origin session", "主设计 [s-origin]", "read_session", "Automatic report-back is enabled", "send_message"} {
		if !strings.Contains(originText, want) {
			t.Fatalf("ORIGIN_SECTION missing %q:\n%s", want, originText)
		}
	}
	rosterText0 := patch0.AddSections[1].Text
	for _, want := range []string{"## Linked sessions", "主设计 [s-origin]", "frontend — 前端联调 [s-worker-b]"} {
		if !strings.Contains(rosterText0, want) {
			t.Fatalf("ROSTER_SECTION missing %q:\n%s", want, rosterText0)
		}
	}
	for _, forbidden := range []string{"working", "waiting", "idle", "干活", "等人", "闲着", "步骤一", "步骤二", "rm -rf", "1700000100", "1700009999"} {
		if strings.Contains(strings.ToLower(rosterText0), strings.ToLower(forbidden)) {
			t.Fatalf("ROSTER_SECTION leaked dynamic runtime state %q:\n%s", forbidden, rosterText0)
		}
	}

	// 2. 动态状态变化后再次拦截（phase=1）：响应 Patch 与 ROSTER_SECTION 必须字节级完全一致。
	phase.Store(1)
	resp1, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-worker-a",
		Payload:   json.RawMessage(`{"sessionId":"s-worker-a","sections":[{"id":"identity","text":"You are Plume"}]}`),
	})
	if err != nil {
		t.Fatalf("Intercept phase 1 failed: %v", err)
	}
	if string(resp0.Patch) != string(resp1.Patch) {
		t.Fatalf("InterceptModelContext patch changed across dynamic state transitions (breaks KV cache):\nbefore: %s\nafter:  %s", string(resp0.Patch), string(resp1.Patch))
	}

	// 3. 独立无关联会话不注入任何段（空 Patch）。
	soloResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-solo",
		Payload:   json.RawMessage(`{"sessionId":"s-solo","sections":[{"id":"identity","text":"You are Plume"}]}`),
	})
	if err != nil || len(soloResp.Patch) != 0 {
		t.Fatalf("solo session should produce empty patch, got resp=%+v err=%v", soloResp, err)
	}

	// 若历史段中曾残留旧 sessions:origin，但当前已无来源/关联会话，应通过 removeSections 清理。
	cleanupResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-solo",
		Payload:   json.RawMessage(`{"sessionId":"s-solo","sections":[{"id":"sessions:origin","text":"stale"}]}`),
	})
	if err != nil {
		t.Fatalf("stale cleanup intercept failed: %v", err)
	}
	var cleanupPatch ModelContextPatch
	if err := json.Unmarshal(cleanupResp.Patch, &cleanupPatch); err != nil {
		t.Fatalf("unmarshal cleanupPatch failed: %v", err)
	}
	if len(cleanupPatch.AddSections) != 0 || !slices.Equal(cleanupPatch.RemoveSections, []string{OriginSectionID, RosterSectionID}) {
		t.Fatalf("expected stale section removal patch, got %+v", cleanupPatch)
	}

	// 4. 子会话被拒权时优雅降级返回空响应，绝不报错阻断模型回合。
	childResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: "s-child",
		Payload:   json.RawMessage(`{"sessionId":"s-child"}`),
	})
	if err != nil || len(childResp.Patch) != 0 {
		t.Fatalf("child session intercept must degrade to no-op, got resp=%+v err=%v", childResp, err)
	}
}

func TestUIMountReceiptRefreshOpenSessionRPCAndNativeSettings(t *testing.T) {
	type recordedReceiptCall struct {
		reqSessionID     string
		reqCallID        string
		payloadSessionID string
		letterIDs        []string
	}
	var (
		mu           sync.Mutex
		receiptCalls []recordedReceiptCall
		receipts     = []pluginapi.PeerReceipt{
			{LetterID: "let-1", FromSession: "s-origin", ToSession: "s-worker", ToLabel: "worker-1", Preview: "检查构建", Fate: "queued"},
			{LetterID: "let-2", FromSession: "s-origin", ToSession: "s-qa", ToLabel: "qa", Preview: "暂停等待", Fate: "held", Reason: "session_stopped"},
			{LetterID: "let-3", FromSession: "s-origin", ToSession: "s-doc", ToLabel: "docs", Preview: "同步文档", Fate: "read"},
			{LetterID: "let-4", FromSession: "s-origin", ToSession: "s-rev", ToLabel: "reviewer", Preview: "审阅代码", Fate: "replied"},
			// 跨会话对回执用于验证全局设置页查询不会被单会话 req.SessionID 截断。
			{LetterID: "let-5", FromSession: "s-other-a", ToSession: "s-other-b", ToLabel: "old", Preview: "已归档", Fate: "closed", Reason: "session_archived"},
			// 重复 LetterID 验证去重计数不虚高。
			{LetterID: "let-4", FromSession: "s-origin", ToSession: "s-rev", ToLabel: "reviewer", Preview: "审阅代码", Fate: "replied"},
		}
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-origin"),
		plugintest.WithCapabilities(
			pluginapi.CapSessionPeer,
			pluginapi.CapUIPublish,
			pluginapi.CapUIHostAction,
			pluginapi.CapStoreRead,
			pluginapi.CapStoreWrite,
		),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "send":
				return marshalCap(t, pluginapi.PeerSendResponse{
					LetterID:    "let-1",
					FromSession: req.SessionID,
					ToSession:   "s-worker",
					ToLabel:     "worker-1",
					ToName:      "worker-1",
					Preview:     "检查构建",
					Fate:        "queued",
				}), nil
			case "receipts":
				var in pluginapi.PeerReceiptsRequest
				_ = json.Unmarshal(req.Payload, &in)
				mu.Lock()
				receiptCalls = append(receiptCalls, recordedReceiptCall{
					reqSessionID:     req.SessionID,
					reqCallID:        req.CallID,
					payloadSessionID: in.SessionID,
					letterIDs:        append([]string(nil), in.LetterIDs...),
				})
				snapshot := append([]pluginapi.PeerReceipt(nil), receipts...)
				mu.Unlock()

				belongsToSession := func(r pluginapi.PeerReceipt, sid string) bool {
					return r.FromSession == sid || r.ToSession == sid
				}

				// 严格按 2A 宿主契约过滤：有会话作用域时仅返回调用方可见回执，无作用域时支持插件级全局汇总。
				if req.SessionID != "" {
					if in.SessionID != "" && in.SessionID != req.SessionID {
						return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "cross-session receipt access denied")
					}
					var filtered []pluginapi.PeerReceipt
					for _, r := range snapshot {
						if len(in.LetterIDs) > 0 {
							if !slices.Contains(in.LetterIDs, r.LetterID) {
								continue
							}
							if !belongsToSession(r, req.SessionID) {
								return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "receipt not visible to caller session")
							}
							filtered = append(filtered, r)
							continue
						}
						if belongsToSession(r, req.SessionID) {
							filtered = append(filtered, r)
						}
					}
					return marshalCap(t, pluginapi.PeerReceiptsResponse{Receipts: filtered}), nil
				}

				if len(in.LetterIDs) > 0 {
					var filtered []pluginapi.PeerReceipt
					for _, r := range snapshot {
						if slices.Contains(in.LetterIDs, r.LetterID) {
							filtered = append(filtered, r)
						}
					}
					return marshalCap(t, pluginapi.PeerReceiptsResponse{Receipts: filtered}), nil
				}
				if in.SessionID != "" {
					var filtered []pluginapi.PeerReceipt
					for _, r := range snapshot {
						if belongsToSession(r, in.SessionID) {
							filtered = append(filtered, r)
						}
					}
					return marshalCap(t, pluginapi.PeerReceiptsResponse{Receipts: filtered}), nil
				}
				return marshalCap(t, pluginapi.PeerReceiptsResponse{Receipts: snapshot}), nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	// 1. 启动自动发布初始 native_settings；挂载 settings 时拉取最新五态回执统计并发布合规 uischema.Document。
	waitForPublishedUI(t, h, "initial native_settings", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == SettingsSlotID && len(pub.Document) > 0
	})

	beforeSettingsMount := len(h.PublishedUIs())
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "ext:plume.sessions:settings",
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		SessionID: "s-origin",
	}); err != nil {
		t.Fatalf("MountUI(settings) failed: %v", err)
	}
	mu.Lock()
	lastMountCall := receiptCalls[len(receiptCalls)-1]
	mu.Unlock()
	if lastMountCall.reqSessionID != "" || lastMountCall.reqCallID != "" || lastMountCall.payloadSessionID != "" || len(lastMountCall.letterIDs) != 0 {
		t.Fatalf("MountUI(settings) must issue global plugin-level receipts query without session scope, got %+v", lastMountCall)
	}
	pubs := h.PublishedUIs()
	if len(pubs) <= beforeSettingsMount {
		t.Fatal("MountUI(settings) did not publish refreshed settings document")
	}
	settingsDoc, err := uischema.DecodeDocument(pubs[len(pubs)-1].Document)
	if err != nil {
		t.Fatalf("DecodeDocument(settings) failed: %v", err)
	}
	if settingsDoc.Slot != uischema.SlotNativeSettings || settingsDoc.ID != SettingsSlotID || settingsDoc.Title != "会话互通" {
		t.Fatalf("unexpected settings doc header: %+v", settingsDoc)
	}
	allTexts := strings.Join(collectNodeTexts(settingsDoc.Nodes), "\n")
	for _, want := range []string{
		"活跃回执统计", "回执 5 / 500",
		"排队中 1", "等对方开口 1", "已送达 1", "已回复 1", "未送达 1",
		"可见性隔离规则", "仅允许未归档的顶层会话互通",
		"限流与防循环护栏", "单封上限 20,000 字", "30s 原文去重", "只读分页 12,000 字/页",
	} {
		if !strings.Contains(allTexts, want) {
			t.Fatalf("settings document missing %q in:\n%s", want, allTexts)
		}
	}

	// 2. 先经 send_message 写入完整原文缓存，再将账本推进为 replied，验证 ui.mount 挂载 send-message-card 实时刷新回执并保留原文。
	fullMsg := "检查构建\n请一并核对 Linux 与 Windows 交叉编译"
	if _, err := h.CallTool(ToolSendMessage, map[string]any{"to": "worker-1", "message": fullMsg}); err != nil {
		t.Fatalf("send_message failed: %v", err)
	}
	mu.Lock()
	receipts[0].Fate = "replied"
	mu.Unlock()

	cardSurfaceID := "ext:plume.sessions:send-message-card:call-1"
	mountCtx, _ := json.Marshal(map[string]any{
		"toolName": ToolSendMessage,
		"callId":   "call-1",
		"details": map[string]any{
			"letterId":  "let-1",
			"toSession": "s-worker",
			"toLabel":   "worker-1",
			"fate":      "queued",
		},
	})
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: cardSurfaceID,
		SlotID:    SendMessageCardSlotID,
		Kind:      pluginapi.UISlotToolCard,
		SessionID: "s-origin",
		Context:   mountCtx,
	}); err != nil {
		t.Fatalf("MountUI(send-message-card) failed: %v", err)
	}
	cardPub := waitForPublishedUI(t, h, "send-message-card replied refresh", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == cardSurfaceID && pub.Event == summaryCardUpdateEvt
	})
	var cardDet SendMessageDetails
	if err := json.Unmarshal(cardPub.Payload, &cardDet); err != nil || cardDet.SummaryCard == nil {
		t.Fatalf("unmarshal card ui.publish payload failed: %v raw=%s", err, string(cardPub.Payload))
	}
	if cardDet.Fate != "replied" || cardDet.SummaryCard.Status != "已回复" || cardDet.SummaryCard.StatusTone != "success" {
		t.Fatalf("expected live replied status after ui.mount, got %+v", cardDet)
	}
	if cardDet.SummaryCard.Body != fullMsg {
		t.Fatalf("expected full body preserved from cache, got %q want %q", cardDet.SummaryCard.Body, fullMsg)
	}

	// 3. 收到 turn.finished 生命周期事件后，已挂载卡片与设置页自动同步最新回执态（含 held 原因），
	// 且设置页必须发出 req.SessionID=="" 的全局统计查询而非按单事件 SessionID 过滤。
	mu.Lock()
	receipts[0].Fate = "held"
	receipts[0].Reason = "auto_wake_limit"
	callsBeforeHook := len(receiptCalls)
	mu.Unlock()
	settingsRevBeforeHook := pubs[len(pubs)-1].Revision
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventTurnFinished,
		EventID:   "ev:turn-1",
		SessionID: "s-worker",
		TurnID:    "turn:1",
		Outcome:   pluginapi.OutcomeCompleted,
	}); err != nil {
		t.Fatalf("EmitHook(turn.finished) failed: %v", err)
	}
	heldPub := waitForPublishedUI(t, h, "card refreshed to held on turn.finished", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != cardSurfaceID || pub.Revision <= cardPub.Revision {
			return false
		}
		var d SendMessageDetails
		return json.Unmarshal(pub.Payload, &d) == nil && d.Fate == "held"
	})
	hookSetPub := waitForPublishedUI(t, h, "settings refreshed globally on turn.finished", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == SettingsSlotID && pub.Revision > settingsRevBeforeHook && len(pub.Document) > 0
	})
	hookSetDoc, err := uischema.DecodeDocument(hookSetPub.Document)
	if err != nil {
		t.Fatalf("DecodeDocument(hook settings) failed: %v", err)
	}
	hookSetTexts := strings.Join(collectNodeTexts(hookSetDoc.Nodes), "\n")
	for _, want := range []string{"回执 5 / 500", "排队中 0", "等对方开口 2", "已送达 1", "已回复 1", "未送达 1"} {
		if !strings.Contains(hookSetTexts, want) {
			t.Fatalf("turn.finished settings refresh must aggregate global receipts (missing %q):\n%s", want, hookSetTexts)
		}
	}
	mu.Lock()
	hookReceiptCalls := append([]recordedReceiptCall(nil), receiptCalls[callsBeforeHook:]...)
	mu.Unlock()
	sawGlobalHookQuery := false
	for _, rc := range hookReceiptCalls {
		if len(rc.letterIDs) == 0 {
			if rc.reqSessionID != "" || rc.reqCallID != "" || rc.payloadSessionID != "" {
				t.Fatalf("lifecycle hook settings query must not carry session/call scope, got %+v", rc)
			}
			sawGlobalHookQuery = true
		}
	}
	if !sawGlobalHookQuery {
		t.Fatalf("expected global settings receipts query on turn.finished, got calls=%+v", hookReceiptCalls)
	}
	var heldDet SendMessageDetails
	if err := json.Unmarshal(heldPub.Payload, &heldDet); err != nil || heldDet.SummaryCard == nil {
		t.Fatalf("unmarshal held card payload failed: %v", err)
	}
	if heldDet.SummaryCard.Status != "等对方开口" || heldDet.SummaryCard.StatusTone != "warning" ||
		!strings.Contains(heldDet.SummaryCard.ErrorText, "10 轮") {
		t.Fatalf("unexpected held summaryCard: %+v", heldDet.SummaryCard)
	}

	// 4. 切换语言为 en：native_settings 与已挂载 send-message-card 同步切换为英文文案。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync(locale=en) failed: %v", err)
	}
	enSetPub := waitForPublishedUI(t, h, "english native_settings", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != SettingsSlotID || len(pub.Document) == 0 {
			return false
		}
		doc, decErr := uischema.DecodeDocument(pub.Document)
		return decErr == nil && doc.Title == "Session Messaging"
	})
	enDoc, _ := uischema.DecodeDocument(enSetPub.Document)
	enTextsJoined := strings.Join(collectNodeTexts(enDoc.Nodes), "\n")
	for _, want := range []string{"Active Receipt Statistics", "Visibility Isolation Rules", "Rate Limits & Safety Guardrails", "Waiting for user"} {
		if !strings.Contains(enTextsJoined, want) {
			t.Fatalf("english settings doc missing %q:\n%s", want, enTextsJoined)
		}
	}
	enCardPub := waitForPublishedUI(t, h, "english send-message-card", func(pub pluginapi.UIPublishBody) bool {
		if pub.SurfaceID != cardSurfaceID || pub.Revision <= heldPub.Revision {
			return false
		}
		var d SendMessageDetails
		return json.Unmarshal(pub.Payload, &d) == nil && d.SummaryCard != nil && d.SummaryCard.Title == "Sent to worker-1"
	})
	var enCardDet SendMessageDetails
	_ = json.Unmarshal(enCardPub.Payload, &enCardDet)
	if enCardDet.SummaryCard.Status != "Waiting for user" ||
		enCardDet.SummaryCard.PrimaryAction == nil ||
		enCardDet.SummaryCard.PrimaryAction.Label != "Jump to session" ||
		!strings.Contains(enCardDet.SummaryCard.ErrorText, "10-turn auto-wake limit") {
		t.Fatalf("unexpected english summaryCard: %+v", enCardDet.SummaryCard)
	}

	// 5. open_session RPC 经 HostAction(HostActionOpenSession) 导航至目标会话，并校验手势令牌与未知方法拒绝。
	rpcArgs, _ := json.Marshal(map[string]any{
		"sessionId":    "s-worker",
		"gestureToken": "gt-click-1",
	})
	rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurfaceID,
		Method:    rpcMethodOpenSession,
		SessionID: "s-origin",
		Args:      rpcArgs,
	})
	if err != nil {
		t.Fatalf("CallUIRPC(open_session) failed: %v", err)
	}
	var openRes struct {
		OK        bool   `json:"ok"`
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(rpcResp.Result, &openRes); err != nil || !openRes.OK || openRes.SessionID != "s-worker" {
		t.Fatalf("unexpected open_session response: %s err=%v", string(rpcResp.Result), err)
	}
	actions := h.HostActions()
	if len(actions) != 1 || actions[0].Kind != uischema.HostActionOpenSession || actions[0].Target != "s-worker" || actions[0].GestureToken != "gt-click-1" {
		t.Fatalf("unexpected HostActions after open_session: %+v", actions)
	}

	// 省略 sessionId 时自动回落至已挂载卡片的 ToSession；缺少 gestureToken 时严格拒收。
	fallbackArgs, _ := json.Marshal(map[string]any{"gestureToken": "gt-click-2"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurfaceID,
		Method:    rpcMethodOpenSession,
		Args:      fallbackArgs,
	}); err != nil {
		t.Fatalf("open_session fallback to mounted card target failed: %v", err)
	}
	if len(h.HostActions()) != 2 || h.HostActions()[1].Target != "s-worker" {
		t.Fatalf("expected second HostActionOpenSession to s-worker, got %+v", h.HostActions())
	}

	noTokenArgs, _ := json.Marshal(map[string]any{"sessionId": "s-worker"})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurfaceID,
		Method:    rpcMethodOpenSession,
		Args:      noTokenArgs,
	}); err == nil {
		t.Fatal("open_session without gestureToken must be rejected")
	}

	_, unknownErr := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: cardSurfaceID,
		Method:    "unknown_method",
	})
	var perr *pluginapi.Error
	if !errors.As(unknownErr, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("expected CodeNotFound for unknown ui.rpc method, got %v", unknownErr)
	}

	// 6. 卸载卡片后，后续事件不再向已卸载表面推送。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: cardSurfaceID, Reason: "closed"}); err != nil {
		t.Fatalf("UnmountUI failed: %v", err)
	}
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev:del-1",
		SessionID: "s-worker",
	}); err != nil {
		t.Fatalf("EmitHook(session.deleted) failed: %v", err)
	}
	// 等待 session.deleted 触发的 settings 刷新完成作为屏障，确认期间无发往 cardSurfaceID 的新推送。
	waitForPublishedUI(t, h, "settings refreshed after session.deleted", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == SettingsSlotID && pub.Revision > enSetPub.Revision
	})
	for _, pub := range h.PublishedUIs() {
		if pub.SurfaceID == cardSurfaceID && pub.Revision > enCardPub.Revision {
			t.Fatalf("unmounted card surface received unexpected publish: %+v", pub)
		}
	}
}

func TestContractSpecRestartAndConcurrentRaceSafety(t *testing.T) {
	manifest, runStream := ContractSpec(pluginapi.Identity{ID: PluginID, Version: "1.0.0"})
	if manifest.ID != PluginID || runStream == nil {
		t.Fatalf("unexpected ContractSpec result: manifest=%+v", manifest)
	}
	for round := 0; round < 2; round++ {
		h2pR, h2pW := io.Pipe()
		p2hR, p2hW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			err := runStream(ctx, h2pR, p2hW)
			_ = p2hW.Close()
			done <- err
		}()
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("ContractSpec round %d did not exit cleanly", round)
		}
	}

	// 并发竞态自检：同时执行工具调用、拦截器、UI 挂载与回执刷新，验证无数据竞态。
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("s-race"),
		plugintest.WithConcurrency(4),
		plugintest.WithAllCapabilities(),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionPeer, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case "list":
				return marshalCap(t, pluginapi.PeerListResponse{
					Self:  pluginapi.PeerSelfContext{SessionID: req.SessionID, OriginID: "s-root", OriginTitle: "Root"},
					Items: []pluginapi.PeerSessionInfo{{ID: "s-root", Address: "Root [s-root]", Title: "Root", Linked: true, Status: "idle"}},
					Total: 1,
				}), nil
			case "send":
				return marshalCap(t, pluginapi.PeerSendResponse{
					LetterID:    fmt.Sprintf("let-%s", req.CallID),
					FromSession: req.SessionID,
					ToSession:   "s-root",
					ToLabel:     "Root",
					Fate:        "queued",
				}), nil
			default:
				return marshalCap(t, pluginapi.PeerReceiptsResponse{}), nil
			}
		}),
	)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				if _, err := h.CallTool(ToolListSessions, map[string]any{"linked": true}); err != nil {
					t.Errorf("concurrent list_sessions failed: %v", err)
				}
				if _, err := h.CallTool(ToolSendMessage, map[string]any{"to": "s-root", "message": fmt.Sprintf("msg-%d-%d", gid, i)}); err != nil {
					t.Errorf("concurrent send_message failed: %v", err)
				}
				if _, err := h.Intercept(pluginapi.HookInterceptRequest{
					Hook:      pluginapi.InterceptModelContext,
					Phase:     pluginapi.PhaseBefore,
					SessionID: "s-race",
				}); err != nil {
					t.Errorf("concurrent intercept failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}
