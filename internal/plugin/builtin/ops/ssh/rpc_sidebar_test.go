// rpc_sidebar_test.go 验证全部 17 类 terminal_session.* ui.rpc、ui.publish 零密码事件推送、
// visibility/OnUIMount/OnUIUnmount 与 set_metrics_active 联动，以及 page + page_sidebar 双原生表面按 MountSeq 定向接收事件且不发布旧声明式侧栏文档。
package ssh

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type fakeSSHHostEngine struct {
	mu              sync.Mutex
	hosts           []pluginapi.SSHHostView
	sessions        []pluginapi.SSHConnectionRef
	approvals       []pluginapi.SSHApprovalView
	transfers       []pluginapi.SSHTransferView
	actionsSeen     []string
	metricsCalls    []pluginapi.SSHMetricsActiveRequest
	hostKeyUnknown  bool
	recoveredNotice string
	nextConnSeq     int
	nextHostSeq     int
	nextTransferSeq int
}

func newFakeSSHHostEngine(initialHosts []pluginapi.SSHHostView) *fakeSSHHostEngine {
	return &fakeSSHHostEngine{
		hosts:     append([]pluginapi.SSHHostView(nil), initialHosts...),
		sessions:  []pluginapi.SSHConnectionRef{},
		approvals: []pluginapi.SSHApprovalView{},
		transfers: []pluginapi.SSHTransferView{},
	}
}

func (f *fakeSSHHostEngine) handleCap(t *testing.T) func(context.Context, pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	t.Helper()
	return func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.actionsSeen = append(f.actionsSeen, req.Action)

		switch req.Action {
		case pluginapi.SSHActionListHosts:
			var in pluginapi.SSHHostListRequest
			_ = json.Unmarshal(req.Payload, &in)
			return marshalCapData(t, f.listHostsLocked(in)), nil

		case pluginapi.SSHActionSaveHost:
			var in pluginapi.SSHHostSaveRequest
			_ = json.Unmarshal(req.Payload, &in)
			id := strings.TrimSpace(in.ID)
			if id == "" {
				f.nextHostSeq++
				id = fmt.Sprintf("host-%d", f.nextHostSeq)
			}
			port := in.Port
			if port <= 0 {
				port = 22
			}
			view := pluginapi.SSHHostView{
				ID: id, Name: in.Name, Group: in.Group, Address: in.Address, Port: port,
				User: in.User, HasPassword: in.Password != "", Tags: in.Tags, Notes: in.Notes,
			}
			replaced := false
			for i := range f.hosts {
				if f.hosts[i].ID == id {
					f.hosts[i] = view
					replaced = true
					break
				}
			}
			if !replaced {
				f.hosts = append(f.hosts, view)
			}
			return marshalCapData(t, view), nil

		case pluginapi.SSHActionRemoveHost:
			var in pluginapi.SSHHostRemoveRequest
			_ = json.Unmarshal(req.Payload, &in)
			kept := f.hosts[:0]
			for _, h := range f.hosts {
				if h.ID != in.HostID {
					kept = append(kept, h)
				}
			}
			f.hosts = kept
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		case pluginapi.SSHActionTrustHostKey:
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		case pluginapi.SSHActionImportHosts:
			var in pluginapi.SSHHostImportRequest
			_ = json.Unmarshal(req.Payload, &in)
			rows := make([]pluginapi.SSHHostImportResultRow, 0, len(in.Rows))
			imported := 0
			for idx, r := range in.Rows {
				port := r.Port
				if port <= 0 {
					port = 22
				}
				rows = append(rows, pluginapi.SSHHostImportResultRow{
					RowNum: idx + 1, Name: r.Name, Address: r.Address, Port: port,
					User: r.User, Group: r.Group, Selectable: true, Selected: true,
				})
				if in.Commit {
					f.nextHostSeq++
					f.hosts = append(f.hosts, pluginapi.SSHHostView{
						ID: fmt.Sprintf("imp-%d", f.nextHostSeq), Name: r.Name, Group: r.Group,
						Address: r.Address, Port: port, User: r.User, HasPassword: r.Password != "",
					})
					imported++
				}
			}
			return marshalCapData(t, pluginapi.SSHHostImportResponse{
				Rows: rows, ValidCount: len(rows), Imported: imported,
			}), nil

		case pluginapi.SSHActionConnect:
			var in pluginapi.SSHConnectRequest
			_ = json.Unmarshal(req.Payload, &in)
			if f.hostKeyUnknown {
				return marshalCapData(t, pluginapi.SSHConnectResponse{
					HostKeyUnknown: true,
					Addr:           "198.51.100.20:22",
					KeyType:        "ssh-ed25519",
					Fingerprint:    "SHA256:newfingerprint",
				}), nil
			}
			f.nextConnSeq++
			hostName, user, addr, grp := "host", "ops", "198.51.100.10:22", ""
			for _, h := range f.hosts {
				if h.ID == in.HostID {
					hostName, user, addr, grp = h.Name, h.User, fmt.Sprintf("%s:%d", h.Address, h.Port), h.Group
					break
				}
			}
			sess := pluginapi.SSHConnectionRef{
				ConnectionID: fmt.Sprintf("conn-%d", f.nextConnSeq),
				HostID:       in.HostID,
				HostName:     hostName,
				Group:        grp,
				User:         user,
				Addr:         addr,
				Fingerprint:  "SHA256:trustedfp",
				Connected:    true,
			}
			f.sessions = append(f.sessions, sess)
			return marshalCapData(t, pluginapi.SSHConnectResponse{Session: sess}), nil

		case pluginapi.SSHActionDisconnect:
			var in pluginapi.SSHDisconnectRequest
			_ = json.Unmarshal(req.Payload, &in)
			kept := f.sessions[:0]
			for _, s := range f.sessions {
				if s.ConnectionID != in.ConnectionID {
					kept = append(kept, s)
				}
			}
			f.sessions = kept
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		case pluginapi.SSHActionListSessions:
			return marshalCapData(t, pluginapi.SSHSessionListResponse{Sessions: append([]pluginapi.SSHConnectionRef(nil), f.sessions...)}), nil

		case pluginapi.SSHActionListApprovals:
			return marshalCapData(t, pluginapi.SSHApprovalListResponse{Approvals: append([]pluginapi.SSHApprovalView(nil), f.approvals...)}), nil

		case pluginapi.SSHActionResolveApproval:
			var in pluginapi.SSHApprovalResolveRequest
			_ = json.Unmarshal(req.Payload, &in)
			kept := f.approvals[:0]
			for _, a := range f.approvals {
				if a.ApprovalID != in.ApprovalID {
					kept = append(kept, a)
				}
			}
			f.approvals = kept
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		case pluginapi.SSHActionListFiles:
			var in pluginapi.SSHFileListRequest
			_ = json.Unmarshal(req.Payload, &in)
			path := in.Path
			if path == "" {
				path = "/home/ops"
			}
			return marshalCapData(t, pluginapi.SSHFileListResponse{
				ConnectionID: in.ConnectionID,
				Path:         path,
				HomeDir:      "/home/ops",
				Items: []pluginapi.SSHFileEntry{
					{Name: "app.log", Path: "/home/ops/app.log", Size: 256},
				},
				Total: 1,
				Limit: 50,
			}), nil

		case pluginapi.SSHActionUpload:
			var in pluginapi.SSHUploadRequest
			_ = json.Unmarshal(req.Payload, &in)
			f.nextTransferSeq++
			xfer := pluginapi.SSHTransferView{
				TransferID: fmt.Sprintf("xfer-%d", f.nextTransferSeq), ConnectionID: in.ConnectionID,
				Direction: "upload", RemotePath: in.RemoteDir + "/file.bin", LocalPath: in.LocalPath,
				BytesDone: 100, TotalBytes: 100, State: "completed",
			}
			f.transfers = append(f.transfers, xfer)
			return marshalCapData(t, xfer), nil

		case pluginapi.SSHActionDownload:
			var in pluginapi.SSHDownloadRequest
			_ = json.Unmarshal(req.Payload, &in)
			f.nextTransferSeq++
			xfer := pluginapi.SSHTransferView{
				TransferID: fmt.Sprintf("xfer-%d", f.nextTransferSeq), ConnectionID: in.ConnectionID,
				Direction: "download", RemotePath: in.RemotePath, LocalPath: in.LocalDir + "/file.bin",
				BytesDone: 100, TotalBytes: 100, State: "completed",
			}
			f.transfers = append(f.transfers, xfer)
			return marshalCapData(t, xfer), nil

		case pluginapi.SSHActionListTransfers:
			return marshalCapData(t, pluginapi.SSHTransferListResponse{Transfers: append([]pluginapi.SSHTransferView(nil), f.transfers...)}), nil

		case pluginapi.SSHActionCancelTransfer, pluginapi.SSHActionRename, pluginapi.SSHActionDelete:
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		case pluginapi.SSHActionSetMetricsActive:
			var in pluginapi.SSHMetricsActiveRequest
			_ = json.Unmarshal(req.Payload, &in)
			f.metricsCalls = append(f.metricsCalls, in)
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil

		default:
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action "+req.Action)
		}
	}
}

func (f *fakeSSHHostEngine) listHostsLocked(in pluginapi.SSHHostListRequest) pluginapi.SSHHostListResponse {
	q := strings.ToLower(strings.TrimSpace(in.Query))
	grp := strings.TrimSpace(in.Group)
	groupSet := make(map[string]struct{})
	var groups []string
	var matched []pluginapi.SSHHostView

	for _, h := range f.hosts {
		if h.Group != "" {
			if _, ok := groupSet[h.Group]; !ok {
				groupSet[h.Group] = struct{}{}
				groups = append(groups, h.Group)
			}
		}
		if grp != "" && h.Group != grp {
			continue
		}
		if q != "" {
			hay := strings.ToLower(h.Name + " " + h.Address + " " + h.User + " " + h.Group)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		matched = append(matched, h)
	}
	if len(groups) > 200 {
		groups = groups[:200]
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > len(matched) {
		offset = len(matched)
	}
	end := offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	return pluginapi.SSHHostListResponse{
		Items:           append([]pluginapi.SSHHostView(nil), matched[offset:end]...),
		Groups:          groups,
		Total:           len(matched),
		Offset:          offset,
		Limit:           limit,
		HasMore:         end < len(matched),
		RecoveredNotice: f.recoveredNotice,
	}
}

func TestAll17TerminalSessionRPCsAndMetricsVisibilityLifecycle(t *testing.T) {
	const rawSecret = "UltraSecretPassword#2026"
	eng := newFakeSSHHostEngine([]pluginapi.SSHHostView{
		{ID: "host-init", Name: "db-primary", Group: "db", Address: "198.51.100.10", Port: 22, User: "ops", HasPassword: true},
	})
	eng.approvals = []pluginapi.SSHApprovalView{
		{
			ApprovalID: "appr-1", ConnectionID: "conn-1", HostID: "host-init",
			HostName: "db-primary", User: "ops", Addr: "198.51.100.10:22", Command: "uptime",
		},
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, eng.handleCap(t)),
	)

	// 1. MountUI(page) -> 必须调用 set_metrics_active(active=true) 且不发布旧 page_sidebar 文档。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "page-ssh-1",
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI page failed: %v", err)
	}

	// 2. 依次调用全部 16 类 terminal_session.* RPC 及私有 ssh.ui_prefs。
	callRPC := func(method string, payload any) pluginapi.UIRPCResponse {
		t.Helper()
		var args json.RawMessage
		if payload != nil {
			b, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("marshal %s args: %v", method, err)
			}
			args = b
		}
		resp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "page-ssh-1",
			Method:    method,
			Args:      args,
		})
		if err != nil {
			t.Fatalf("CallUIRPC %s failed: %v", method, err)
		}
		return resp
	}

	// (1) save_host（带密码写入，确保出线与推送事件绝不含密码且带 refresh:true）
	saveResp := callRPC(pluginapi.TerminalSessionRPCSaveHost, pluginapi.SSHHostSaveRequest{
		Name: "app-01", Group: "web", Address: "198.51.100.20", Port: 2222, User: "deploy", Password: rawSecret,
	})
	var savedHost pluginapi.SSHHostView
	if err := json.Unmarshal(saveResp.Result, &savedHost); err != nil || !savedHost.HasPassword {
		t.Fatalf("unexpected save_host result: %s err=%v", string(saveResp.Result), err)
	}
	evSaved := waitForPublishedEvent(t, h, "host_saved event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostSaved
	})
	if evSaved.MountSeq != 1 || evSaved.Revision == 0 || evSaved.SlotID != RailPageID {
		t.Fatalf("host_saved event must carry mountSeq=1, revision>0, slotId=%q; got %+v", RailPageID, evSaved)
	}
	assertEventMapKeys(t, evSaved, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")

	// (2) ssh.ui_prefs（收藏置顶与分组折叠态写入插件私有 KV，零 ops.ssh 调用）
	pinResp := callRPC(rpcMethodSSHUIPrefs, map[string]any{"op": "toggle_pin", "hostId": savedHost.ID})
	var prefsOut sshUIPrefsResponse
	if err := json.Unmarshal(pinResp.Result, &prefsOut); err != nil || len(prefsOut.PinnedHostIDs) != 1 || prefsOut.PinnedHostIDs[0] != savedHost.ID {
		t.Fatalf("unexpected ssh.ui_prefs toggle_pin result: %s err=%v", string(pinResp.Result), err)
	}
	evPrefs := waitForPublishedEvent(t, h, "ui_prefs_updated event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventUIPrefsUpdated
	})
	if !strings.Contains(string(evPrefs.Payload), savedHost.ID) {
		t.Fatalf("ui_prefs_updated event must carry pinnedHostIds: %s", string(evPrefs.Payload))
	}

	// (3) import_hosts（提交模式）
	impResp := callRPC(pluginapi.TerminalSessionRPCImportHosts, pluginapi.SSHHostImportRequest{
		Rows:   []pluginapi.SSHHostImportRow{{Name: "batch-1", Address: "198.51.100.30", User: "ops", Password: rawSecret}},
		Commit: true,
	})
	if strings.Contains(string(impResp.Result), rawSecret) {
		t.Fatalf("import_hosts response leaked password")
	}
	evImported := waitForPublishedEvent(t, h, "hosts_imported event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostsImported
	})
	assertEventMapKeys(t, evImported, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")

	// (4) connect（首次未知指纹 TOFU 挑战 + trust_host_key + 正式建连）
	eng.mu.Lock()
	eng.hostKeyUnknown = true
	eng.mu.Unlock()
	tofuResp := callRPC(pluginapi.TerminalSessionRPCConnect, pluginapi.SSHConnectRequest{HostID: savedHost.ID, Cols: 120, Rows: 32})
	var connChallenge pluginapi.SSHConnectResponse
	if err := json.Unmarshal(tofuResp.Result, &connChallenge); err != nil || !connChallenge.HostKeyUnknown {
		t.Fatalf("expected HostKeyUnknown challenge, got %s", string(tofuResp.Result))
	}
	evTofu := waitForPublishedEvent(t, h, "host_key_unknown event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostKeyUnknown
	})
	assertTOFUEventPayload(t, evTofu, savedHost.ID, connChallenge.Addr, connChallenge.KeyType, connChallenge.Fingerprint)

	// (5) trust_host_key：仅发送 clearTofu + refresh，绝不含裸 addr/fingerprint
	callRPC(pluginapi.TerminalSessionRPCTrustHostKey, pluginapi.SSHTrustHostKeyRequest{
		HostID: savedHost.ID, Addr: connChallenge.Addr, KeyType: connChallenge.KeyType, Fingerprint: connChallenge.Fingerprint,
	})
	evTrusted := waitForPublishedEvent(t, h, "host_key_trusted event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostKeyTrusted
	})
	assertEventMapKeys(t, evTrusted, map[string]any{"clearTofu": true, "refresh": true}, "addr", "fingerprint", "hostId")

	eng.mu.Lock()
	eng.hostKeyUnknown = false
	eng.mu.Unlock()
	connResp := callRPC(pluginapi.TerminalSessionRPCConnect, pluginapi.SSHConnectRequest{HostID: savedHost.ID, Cols: 120, Rows: 32})
	var connected pluginapi.SSHConnectResponse
	if err := json.Unmarshal(connResp.Result, &connected); err != nil || connected.Session.ConnectionID == "" {
		t.Fatalf("expected active connection, got %s", string(connResp.Result))
	}
	connID := connected.Session.ConnectionID
	evConn := waitForPublishedEvent(t, h, "connected event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventConnected
	})
	assertConnectedEventPayload(t, evConn, connID, savedHost.ID)

	// (6) state：校验 RecoveredNotice 本地化填充与 HostActionSetBadge 活动栏角标同步（1 -> 0）。
	eng.mu.Lock()
	eng.recoveredNotice = "ssh-hosts.vault.bad-1700000001"
	eng.mu.Unlock()
	stateResp := callRPC(pluginapi.TerminalSessionRPCState, pluginapi.TerminalSessionStateRequest{ConnectionID: connID})
	var st pluginapi.TerminalSessionStateResponse
	if err := json.Unmarshal(stateResp.Result, &st); err != nil || st.ActiveConnectionID != connID || len(st.Sessions) != 1 || len(st.Approvals) != 1 {
		t.Fatalf("unexpected state response: %+v err=%v", st, err)
	}
	if st.RecoveredNotice == "" {
		t.Fatalf("expected localized RecoveredNotice populated in state response, got empty")
	}
	assertLastSetBadge := func(want int) {
		t.Helper()
		actions := h.HostActions()
		for i := len(actions) - 1; i >= 0; i-- {
			if actions[i].Kind == uischema.HostActionSetBadge && actions[i].Target == RailPageID {
				got, _ := actions[i].Payload["count"].(float64)
				if int(got) != want {
					t.Fatalf("expected HostActionSetBadge count=%d, got %v (payload=%+v)", want, actions[i].Payload["count"], actions[i].Payload)
				}
				return
			}
		}
		t.Fatalf("missing HostActionSetBadge for %q (want count=%d), actions=%+v", RailPageID, want, actions)
	}
	assertLastSetBadge(1)

	// (7) resolve_approval
	callRPC(pluginapi.TerminalSessionRPCResolveApproval, pluginapi.SSHApprovalResolveRequest{ApprovalID: "appr-1", Approved: true})
	evAppr := waitForPublishedEvent(t, h, "approval_resolved event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventApprovalResolved
	})
	assertEventMapKeys(t, evAppr, map[string]any{"approvalId": "appr-1", "approved": true, "refresh": true}, "addr", "fingerprint")
	assertLastSetBadge(0)

	// (8)-(13) SFTP 全操作：list / upload / download / rename / delete / cancel
	callRPC(pluginapi.TerminalSessionRPCSFTPList, pluginapi.SSHFileListRequest{ConnectionID: connID, Path: "/home/ops"})
	upResp := callRPC(pluginapi.TerminalSessionRPCSFTPUpload, pluginapi.SSHUploadRequest{
		ConnectionID: connID, LocalPath: "/tmp/local.bin", RemoteDir: "/home/ops",
	})
	var xfer pluginapi.SSHTransferView
	if err := json.Unmarshal(upResp.Result, &xfer); err != nil || xfer.TransferID == "" {
		t.Fatalf("unexpected sftp_upload result: %s", string(upResp.Result))
	}
	evUp := waitForPublishedEvent(t, h, "sftp upload transfer event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventTransferUpdated && strings.Contains(string(pub.Payload), `"direction":"upload"`)
	})
	assertTransferEventPayload(t, evUp, xfer.TransferID)

	dlResp := callRPC(pluginapi.TerminalSessionRPCSFTPDownload, pluginapi.SSHDownloadRequest{
		ConnectionID: connID, RemotePath: "/home/ops/app.log", LocalDir: "/tmp",
	})
	var dlXfer pluginapi.SSHTransferView
	if err := json.Unmarshal(dlResp.Result, &dlXfer); err != nil || dlXfer.TransferID == "" {
		t.Fatalf("unexpected sftp_download result: %s", string(dlResp.Result))
	}
	evDl := waitForPublishedEvent(t, h, "sftp download transfer event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventTransferUpdated && strings.Contains(string(pub.Payload), `"direction":"download"`)
	})
	assertTransferEventPayload(t, evDl, dlXfer.TransferID)

	callRPC(pluginapi.TerminalSessionRPCSFTPRename, pluginapi.SSHRenameRequest{
		ConnectionID: connID, OldPath: "/home/ops/a", NewPath: "/home/ops/b",
	})
	evRen := waitForPublishedEvent(t, h, "sftp rename event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventSFTPChanged
	})
	assertEventMapKeys(t, evRen, map[string]any{"connectionId": connID, "sftpRefresh": true, "refresh": true}, "addr", "fingerprint")

	callRPC(pluginapi.TerminalSessionRPCSFTPDelete, pluginapi.SSHDeleteRequest{
		ConnectionID: connID, RemotePath: "/home/ops/b",
	})
	evDel := waitForPublishedEvent(t, h, "sftp delete event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventSFTPChanged
	})
	assertEventMapKeys(t, evDel, map[string]any{"connectionId": connID, "sftpRefresh": true, "refresh": true}, "addr", "fingerprint")

	callRPC(pluginapi.TerminalSessionRPCSFTPCancel, pluginapi.SSHCancelTransferRequest{TransferID: xfer.TransferID})
	evCancel := waitForPublishedEvent(t, h, "sftp cancel event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventTransferCanceled
	})
	assertEventMapKeys(t, evCancel, map[string]any{"transferId": xfer.TransferID, "refresh": true}, "addr", "fingerprint")

	// (14) action：支持 select_session / ask_ai（含主机名与 user@addr） / refresh / set_search / filter_group
	askResp := callRPC(pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: viewActionAskAI, ConnectionID: connID, Text: "ERROR: disk full",
	})
	var askAct pluginapi.TerminalSessionActionResponse
	if err := json.Unmarshal(askResp.Result, &askAct); err != nil ||
		!strings.Contains(askAct.DraftText, "ERROR: disk full") ||
		!strings.Contains(askAct.DraftText, "app-01") ||
		!strings.Contains(askAct.DraftText, "deploy@198.51.100.20:2222") {
		t.Fatalf("unexpected ask_ai response (missing host/user@addr/excerpt): %+v", askAct)
	}
	callRPC(pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: viewActionSelectSession, ConnectionID: connID, HostID: savedHost.ID,
	})
	evFocus := waitForPublishedEvent(t, h, "focus_session event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventFocusSession
	})
	assertEventMapKeys(t, evFocus, map[string]any{"activeConnectionId": connID, "refresh": true}, "hostId", "addr", "fingerprint")

	callRPC(pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{ActionID: viewActionRefresh})

	// (15) visibility：失焦、隐藏均暂停监控，重新显示且聚焦恢复监控
	callRPC(pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{
		Visible: true, Focused: false, ConnectionID: connID,
	})
	callRPC(pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{
		Visible: false, Focused: true, ConnectionID: connID,
	})
	callRPC(pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{
		Visible: true, Focused: true, ConnectionID: connID,
	})

	// (16) disconnect & (17) remove_host
	callRPC(pluginapi.TerminalSessionRPCDisconnect, pluginapi.SSHDisconnectRequest{ConnectionID: connID})
	evDisc := waitForPublishedEvent(t, h, "disconnected event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventDisconnected
	})
	assertEventMapKeys(t, evDisc, map[string]any{"disconnectedConnectionId": connID, "refresh": true}, "addr", "fingerprint")

	callRPC(pluginapi.TerminalSessionRPCRemoveHost, pluginapi.SSHHostRemoveRequest{HostID: savedHost.ID})
	evRem := waitForPublishedEvent(t, h, "host_removed event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostRemoved
	})
	assertEventMapKeys(t, evRem, map[string]any{"removedHostId": savedHost.ID, "refresh": true}, "hostId", "addr", "fingerprint")

	// 3. UnmountUI(page) -> 必须调用 set_metrics_active(active=false) 暂停指标轮询。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "page-ssh-1", MountSeq: 1, Reason: "closed"}); err != nil {
		t.Fatalf("UnmountUI page failed: %v", err)
	}

	// 校验 set_metrics_active 完整状态转移序列：
	// mount(true) -> connect(true) -> select_session(true) -> blur(false) -> hide(false) -> show+focus(true) -> unmount(false)。
	eng.mu.Lock()
	mCalls := append([]pluginapi.SSHMetricsActiveRequest(nil), eng.metricsCalls...)
	eng.mu.Unlock()
	if len(mCalls) < 5 {
		t.Fatalf("expected >= 5 set_metrics_active calls, got %+v", mCalls)
	}
	if !mCalls[0].Active {
		t.Fatalf("first set_metrics_active on mount must be true, got %+v", mCalls)
	}
	n := len(mCalls)
	if mCalls[n-4].Active || mCalls[n-3].Active || !mCalls[n-2].Active || mCalls[n-1].Active {
		t.Fatalf("expected tail sequence [blur=false, hide=false, focus=true, unmount=false], got %+v", mCalls[n-4:])
	}

	// 核验全部 ui.publish 载荷严格零密码泄露且绝不发布旧 page_sidebar 声明式文档。
	for _, pub := range h.PublishedUIs() {
		if strings.Contains(string(pub.Document), rawSecret) || strings.Contains(string(pub.Payload), rawSecret) {
			t.Fatalf("ui.publish leaked raw password: %+v", pub)
		}
		if len(pub.Document) > 0 {
			doc, err := uischema.DecodeDocument(pub.Document)
			if err != nil {
				t.Fatalf("DecodeDocument failed: %v", err)
			}
			if doc.Slot == uischema.SlotPageSidebar {
				t.Fatalf("unexpected legacy page_sidebar document published: %s", string(pub.Document))
			}
		}
	}
}

func TestNativePageAndSidebarMountSeqEventDeliveryAndZeroLegacySidebarDoc(t *testing.T) {
	// 构造 1,000 台主机、跨越 50 个分组，验证分页 RPC 与 page / page_sidebar 双原生表面按 MountSeq 定向接收事件。
	hosts := make([]pluginapi.SSHHostView, 1000)
	groups := make([]string, 50)
	for g := 0; g < 50; g++ {
		groups[g] = fmt.Sprintf("cluster-region-%02d", g)
	}
	for i := 0; i < 1000; i++ {
		hosts[i] = pluginapi.SSHHostView{
			ID:          fmt.Sprintf("host-%04d", i),
			Name:        fmt.Sprintf("prod-node-%04d-very-descriptive-hostname", i),
			Group:       groups[i%len(groups)],
			Address:     fmt.Sprintf("198.51.%d.%d", (i/250)+1, (i%250)+1),
			Port:        22,
			User:        "opsadmin",
			HasPassword: true,
			Fingerprint: "SHA256:hostfp",
		}
	}

	eng := newFakeSSHHostEngine(hosts)
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, eng.handleCap(t)),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "page-ssh-1k",
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  11,
	}); err != nil {
		t.Fatalf("MountUI page failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "sidebar-ssh-1k",
		SlotID:    SidebarSlotID,
		Kind:      pluginapi.UISlotPageSidebar,
		MountSeq:  22,
	}); err != nil {
		t.Fatalf("MountUI sidebar failed: %v", err)
	}

	// 1. 分页查询与搜索通过 terminal_session.state 正常返回。
	stateRaw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-ssh-1k",
		Method:    pluginapi.TerminalSessionRPCState,
		Args:      json.RawMessage(`{"query":"prod-node-0555","limit":20}`),
	})
	if err != nil {
		t.Fatalf("terminal_session.state search failed: %v", err)
	}
	var st pluginapi.TerminalSessionStateResponse
	if err := json.Unmarshal(stateRaw.Result, &st); err != nil || st.TotalHosts != 1 || len(st.Hosts) != 1 || st.Hosts[0].ID != "host-0555" {
		t.Fatalf("unexpected search state: %+v err=%v", st, err)
	}

	// 2. 触发建连与收藏变更，验证 page 与 page_sidebar 双表面均收到携带各自 MountSeq 与递增 Revision 的事件。
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-ssh-1k",
		Method:    pluginapi.TerminalSessionRPCConnect,
		Args:      json.RawMessage(`{"hostId":"host-0555","cols":120,"rows":32}`),
	}); err != nil {
		t.Fatalf("terminal_session.connect failed: %v", err)
	}
	evPageConn := waitForPublishedEvent(t, h, "page connected host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventConnected
	})
	evSideConn := waitForPublishedEvent(t, h, "sidebar connected host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "sidebar-ssh-1k" && pub.Event == eventConnected
	})
	if evPageConn.SlotID != RailPageID || evPageConn.MountSeq != 11 || evPageConn.Revision == 0 {
		t.Fatalf("unexpected page event header: %+v", evPageConn)
	}
	if evSideConn.SlotID != SidebarSlotID || evSideConn.MountSeq != 22 || evSideConn.Revision == 0 {
		t.Fatalf("unexpected sidebar event header: %+v", evSideConn)
	}
	assertConnectedEventPayload(t, evPageConn, "conn-1", "host-0555")
	assertConnectedEventPayload(t, evSideConn, "conn-1", "host-0555")

	// 3. 迟到/错序卸载（mountSeq=1 != 22）绝不误伤当前活跃侧栏，匹配卸载（mountSeq=22）后停止向侧栏发事件。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "sidebar-ssh-1k", MountSeq: 1, Reason: "stale"}); err != nil {
		t.Fatalf("stale UnmountUI sidebar failed: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-ssh-1k",
		Method:    rpcMethodSSHUIPrefs,
		Args:      json.RawMessage(`{"op":"toggle_pin","hostId":"host-0555"}`),
	}); err != nil {
		t.Fatalf("ssh.ui_prefs toggle_pin after stale unmount failed: %v", err)
	}
	waitForPublishedEvent(t, h, "sidebar ui_prefs_updated after stale unmount", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "sidebar-ssh-1k" && pub.MountSeq == 22 && pub.Event == eventUIPrefsUpdated
	})

	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "sidebar-ssh-1k", MountSeq: 22, Reason: "closed"}); err != nil {
		t.Fatalf("matching UnmountUI sidebar failed: %v", err)
	}
	beforeCount := len(h.PublishedUIs())
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "page-ssh-1k",
		Method:    pluginapi.TerminalSessionRPCAction,
		Args:      json.RawMessage(`{"actionId":"refresh"}`),
	}); err != nil {
		t.Fatalf("refresh after sidebar unmount failed: %v", err)
	}
	waitForPublishedEvent(t, h, "page refresh after sidebar unmount", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventRefresh
	})
	for _, pub := range h.PublishedUIs()[beforeCount:] {
		if pub.SurfaceID == "sidebar-ssh-1k" {
			t.Fatalf("unmounted sidebar must not receive events: %+v", pub)
		}
	}
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) > 0 {
			doc, err := uischema.DecodeDocument(pub.Document)
			if err != nil {
				t.Fatalf("DecodeDocument failed: %v", err)
			}
			if doc.Slot == uischema.SlotPageSidebar {
				t.Fatalf("page_sidebar must never publish legacy declarative document: %s", string(pub.Document))
			}
		}
	}
}

func assertEventMapKeys(t *testing.T, pub pluginapi.UIPublishBody, want map[string]any, forbidden ...string) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(pub.Payload, &m); err != nil {
		t.Fatalf("event %q invalid JSON payload %s: %v", pub.Event, string(pub.Payload), err)
	}
	for k, exp := range want {
		got, ok := m[k]
		if !ok || got != exp {
			t.Fatalf("event %q key %q = %#v (present=%v), want %#v; raw=%s", pub.Event, k, got, ok, exp, string(pub.Payload))
		}
	}
	for _, fk := range forbidden {
		if _, exists := m[fk]; exists {
			t.Fatalf("event %q must not contain top-level forbidden key %q; raw=%s", pub.Event, fk, string(pub.Payload))
		}
	}
}

func assertTOFUEventPayload(t *testing.T, pub pluginapi.UIPublishBody, hostID, addr, keyType, fp string) {
	t.Helper()
	assertEventMapKeys(t, pub, nil, "addr", "fingerprint", "hostId", "keyType")
	var decoded struct {
		HostKeyUnknown *struct {
			HostID      string `json:"hostId"`
			Addr        string `json:"addr"`
			KeyType     string `json:"keyType"`
			Fingerprint string `json:"fingerprint"`
		} `json:"hostKeyUnknown"`
	}
	if err := json.Unmarshal(pub.Payload, &decoded); err != nil || decoded.HostKeyUnknown == nil {
		t.Fatalf("expected nested hostKeyUnknown object, raw=%s err=%v", string(pub.Payload), err)
	}
	got := decoded.HostKeyUnknown
	if got.HostID != hostID || got.Addr != addr || got.KeyType != keyType || got.Fingerprint != fp {
		t.Fatalf("unexpected hostKeyUnknown payload: %+v", got)
	}
}

func assertConnectedEventPayload(t *testing.T, pub pluginapi.UIPublishBody, connID, hostID string) {
	t.Helper()
	assertEventMapKeys(t, pub, map[string]any{"activeConnectionId": connID, "refresh": true}, "addr", "fingerprint", "hostId")
	var decoded struct {
		Session *pluginapi.SSHConnectionRef `json:"session"`
	}
	if err := json.Unmarshal(pub.Payload, &decoded); err != nil || decoded.Session == nil {
		t.Fatalf("expected nested session in connected event, raw=%s err=%v", string(pub.Payload), err)
	}
	if decoded.Session.ConnectionID != connID || decoded.Session.HostID != hostID {
		t.Fatalf("unexpected connected session payload: %+v", decoded.Session)
	}
}

func assertTransferEventPayload(t *testing.T, pub pluginapi.UIPublishBody, transferID string) {
	t.Helper()
	assertEventMapKeys(t, pub, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")
	var decoded struct {
		Transfer *pluginapi.SSHTransferView `json:"transfer"`
	}
	if err := json.Unmarshal(pub.Payload, &decoded); err != nil || decoded.Transfer == nil {
		t.Fatalf("expected nested transfer in transfer_updated event, raw=%s err=%v", string(pub.Payload), err)
	}
	if decoded.Transfer.TransferID != transferID {
		t.Fatalf("unexpected transfer payload: %+v", decoded.Transfer)
	}
}

func TestSSHUIPrefsPersistenceAndPruneOnRemove(t *testing.T) {
	eng := newFakeSSHHostEngine([]pluginapi.SSHHostView{
		{ID: "h-1", Name: "prod-1", Group: "prod", Address: "198.51.100.1", Port: 22, User: "ops"},
		{ID: "h-2", Name: "prod-2", Group: "prod", Address: "198.51.100.2", Port: 22, User: "ops"},
	})
	var sshCalls int
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			sshCalls++
			return eng.handleCap(t)(ctx, req)
		}),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "sidebar-prefs", SlotID: SidebarSlotID, Kind: pluginapi.UISlotPageSidebar, MountSeq: 1,
	}); err != nil {
		t.Fatalf("MountUI sidebar: %v", err)
	}

	// 1. toggle_pin / set_pin / set_group_collapsed 全部只走插件 KV，零 ops.ssh 调用。
	beforeCalls := sshCalls
	raw, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"toggle_pin","hostId":"h-1"}`),
	})
	if err != nil {
		t.Fatalf("toggle_pin h-1 failed: %v", err)
	}
	var got sshUIPrefsResponse
	if err := json.Unmarshal(raw.Result, &got); err != nil || len(got.PinnedHostIDs) != 1 || got.PinnedHostIDs[0] != "h-1" {
		t.Fatalf("unexpected toggle_pin result: %s err=%v", string(raw.Result), err)
	}

	raw, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"set_group_collapsed","groupKey":"grp-prod","collapsed":true}`),
	})
	if err != nil {
		t.Fatalf("set_group_collapsed failed: %v", err)
	}
	if err := json.Unmarshal(raw.Result, &got); err != nil || len(got.CollapsedGroups) != 1 || got.CollapsedGroups[0] != "grp-prod" {
		t.Fatalf("unexpected set_group_collapsed result: %s err=%v", string(raw.Result), err)
	}
	if sshCalls != beforeCalls {
		t.Fatalf("ssh.ui_prefs mutations must not invoke ops.ssh, calls delta=%d", sshCalls-beforeCalls)
	}

	// 2. 反例校验：未知字段、非法 op、缺失参数均拒绝。
	for _, bad := range []string{
		`{"op":"get","unknown":1}`,
		`{"op":"bad_op"}`,
		`{"op":"toggle_pin"}`,
		`{"op":"set_pin","hostId":"h-1"}`,
		`{"op":"set_group_collapsed","groupKey":"grp-prod"}`,
	} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(bad),
		}); err == nil {
			t.Fatalf("expected invalid ssh.ui_prefs rejected: %s", bad)
		}
	}

	// 3. 核验写入插件 KV 后，重启新实例可完整读回置顶与分组折叠态。
	rawKV, ok := h.StoreValue(uiPrefsKVKey)
	if !ok {
		t.Fatal("expected ssh.ui_prefs persisted in plugin KV")
	}
	var stored sshUIPrefs
	if err := json.Unmarshal(rawKV, &stored); err != nil {
		t.Fatalf("unmarshal stored ui prefs: %v", err)
	}
	srv2, _ := NewServer(pluginapi.Identity{})
	h2 := plugintest.New(t, srv2,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithStore(map[string]any{uiPrefsKVKey: stored}),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, eng.handleCap(t)),
	)
	raw2, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"get"}`),
	})
	if err != nil {
		t.Fatalf("reload ssh.ui_prefs get failed: %v", err)
	}
	var reloaded sshUIPrefsResponse
	if err := json.Unmarshal(raw2.Result, &reloaded); err != nil ||
		len(reloaded.PinnedHostIDs) != 1 || reloaded.PinnedHostIDs[0] != "h-1" ||
		len(reloaded.CollapsedGroups) != 1 || reloaded.CollapsedGroups[0] != "grp-prod" {
		t.Fatalf("reloaded ui prefs mismatch: %+v err=%v", reloaded, err)
	}

	// 4. 删除已置顶主机 h-1 时自动从 KV 清理置顶记录，但保留分组折叠态。
	if _, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: pluginapi.TerminalSessionRPCRemoveHost, Args: json.RawMessage(`{"hostId":"h-1"}`),
	}); err != nil {
		t.Fatalf("remove_host h-1 failed: %v", err)
	}
	rawAfter, err := h2.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"get"}`),
	})
	if err != nil {
		t.Fatalf("get ui prefs after remove failed: %v", err)
	}
	var after sshUIPrefsResponse
	if err := json.Unmarshal(rawAfter.Result, &after); err != nil || len(after.PinnedHostIDs) != 0 || len(after.CollapsedGroups) != 1 {
		t.Fatalf("remove_host must prune pinned hostId while preserving collapsed groups: %+v err=%v", after, err)
	}
}

func TestSSHUIPrefsSetPinVersioningChineseGroupAndReadErrorGuard(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv, plugintest.WithCapabilities(allSSHCapabilities()...))

	// 1. set_pin 幂等写入与单调版本号验证。
	rawPin, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"set_pin","hostId":"h-1","pinned":true}`),
	})
	if err != nil {
		t.Fatalf("set_pin true failed: %v", err)
	}
	var r1 sshUIPrefsResponse
	if err := json.Unmarshal(rawPin.Result, &r1); err != nil || len(r1.PinnedHostIDs) != 1 || r1.PinnedHostIDs[0] != "h-1" || r1.Version != 1 {
		t.Fatalf("unexpected set_pin true response: %+v err=%v", r1, err)
	}

	rawSame, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"set_pin","hostId":"h-1","pinned":true}`),
	})
	if err != nil {
		t.Fatalf("idempotent set_pin failed: %v", err)
	}
	var rSame sshUIPrefsResponse
	if err := json.Unmarshal(rawSame.Result, &rSame); err != nil || rSame.Version != r1.Version {
		t.Fatalf("idempotent set_pin must keep version=%d, got=%+v err=%v", r1.Version, rSame, err)
	}

	rawUnpin, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"set_pin","hostId":"h-1","pinned":false}`),
	})
	if err != nil {
		t.Fatalf("set_pin false failed: %v", err)
	}
	var r2 sshUIPrefsResponse
	if err := json.Unmarshal(rawUnpin.Result, &r2); err != nil || len(r2.PinnedHostIDs) != 0 || r2.Version <= r1.Version {
		t.Fatalf("set_pin false must clear pin and increment version, got=%+v err=%v", r2, err)
	}

	// 2. 超过 256 字节但在 260 字符内的中文分组名折叠键应正常持久化。
	longCNGroup := "grp-" + strings.Repeat("生产环境", 25)
	argsBytes, err := json.Marshal(sshUIPrefsRequest{
		Op:        "set_group_collapsed",
		GroupKey:  longCNGroup,
		Collapsed: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("marshal longCNGroup args: %v", err)
	}
	rawCN, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: argsBytes,
	})
	if err != nil {
		t.Fatalf("long Chinese groupKey (>256 bytes, <=260 runes) must succeed: %v", err)
	}
	var rCN sshUIPrefsResponse
	if err := json.Unmarshal(rawCN.Result, &rCN); err != nil || len(rCN.CollapsedGroups) != 1 || rCN.CollapsedGroups[0] != longCNGroup || rCN.Version <= r2.Version {
		t.Fatalf("unexpected Chinese group collapse response: %+v err=%v", rCN, err)
	}

	// 3. KV 读取失败时，get 与写入都必须报错，绝不得以空快照覆盖既有 KV。
	existing := sshUIPrefs{PinnedHostIDs: []string{"h-keep"}, CollapsedGroups: []string{"grp-keep"}}
	srvErr, _ := NewServer(pluginapi.Identity{})
	hErr := plugintest.New(t, srvErr,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithStore(map[string]any{uiPrefsKVKey: existing}),
		plugintest.WithCapabilityHandler(pluginapi.CapStoreRead, func(context.Context, pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			return pluginapi.CapabilityResult{}, fmt.Errorf("simulated kv read error")
		}),
	)
	if _, err := hErr.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"get"}`),
	}); err == nil {
		t.Fatal("KV read error must propagate from ssh.ui_prefs get")
	}
	if _, err := hErr.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "sidebar-prefs", Method: rpcMethodSSHUIPrefs, Args: json.RawMessage(`{"op":"toggle_pin","hostId":"h-new"}`),
	}); err == nil {
		t.Fatal("KV read error must block ssh.ui_prefs mutation instead of overwriting with empty state")
	}
	rawKV, ok := hErr.StoreValue(uiPrefsKVKey)
	if !ok {
		t.Fatal("existing KV entry must remain present after read error")
	}
	var still sshUIPrefs
	if err := json.Unmarshal(rawKV, &still); err != nil || len(still.PinnedHostIDs) != 1 || still.PinnedHostIDs[0] != "h-keep" {
		t.Fatalf("existing KV data must not be clobbered on read error, got=%+v err=%v", still, err)
	}
}

func boolPtr(v bool) *bool { return &v }
