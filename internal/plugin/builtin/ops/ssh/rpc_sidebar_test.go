// rpc_sidebar_test.go 验证全部 17 类 terminal_session.* ui.rpc、ui.publish 零密码事件推送、
// visibility/OnUIMount/OnUIUnmount 与 set_metrics_active 联动，以及 1,000 台主机下 page_sidebar 合法性与 < 64 KiB 约束。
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
				User: in.User, HasPassword: in.Password != "", Tags: in.Tags, Favorite: in.Favorite, Notes: in.Notes,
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

		case pluginapi.SSHActionToggleFavorite:
			var in pluginapi.SSHHostFavoriteRequest
			_ = json.Unmarshal(req.Payload, &in)
			for i := range f.hosts {
				if f.hosts[i].ID == in.HostID {
					f.hosts[i].Favorite = !f.hosts[i].Favorite
					return marshalCapData(t, f.hosts[i]), nil
				}
			}
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "host not found")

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
		Items:   append([]pluginapi.SSHHostView(nil), matched[offset:end]...),
		Groups:  groups,
		Total:   len(matched),
		Offset:  offset,
		Limit:   limit,
		HasMore: end < len(matched),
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

	// 1. MountUI(page) -> 必须调用 set_metrics_active(active=true) 并发布侧栏文档。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "page-ssh-1",
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
	}); err != nil {
		t.Fatalf("MountUI page failed: %v", err)
	}
	waitForPublishedDoc(t, h, "sidebar after page mount", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar
	})

	// 2. 依次调用全部 17 类 terminal_session.* RPC。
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
	assertEventMapKeys(t, evSaved, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")

	// (2) toggle_favorite
	callRPC(pluginapi.TerminalSessionRPCToggleFavorite, pluginapi.SSHHostFavoriteRequest{HostID: savedHost.ID})
	evUpdated := waitForPublishedEvent(t, h, "host_updated event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventHostUpdated
	})
	assertEventMapKeys(t, evUpdated, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")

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

	// (6) state
	stateResp := callRPC(pluginapi.TerminalSessionRPCState, pluginapi.TerminalSessionStateRequest{ConnectionID: connID})
	var st pluginapi.TerminalSessionStateResponse
	if err := json.Unmarshal(stateResp.Result, &st); err != nil || st.ActiveConnectionID != connID || len(st.Sessions) != 1 || len(st.Approvals) != 1 {
		t.Fatalf("unexpected state response: %+v err=%v", st, err)
	}

	// (7) resolve_approval
	callRPC(pluginapi.TerminalSessionRPCResolveApproval, pluginapi.SSHApprovalResolveRequest{ApprovalID: "appr-1", Approved: true})
	evAppr := waitForPublishedEvent(t, h, "approval_resolved event", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1" && pub.Event == eventApprovalResolved
	})
	assertEventMapKeys(t, evAppr, map[string]any{"approvalId": "appr-1", "approved": true, "refresh": true}, "addr", "fingerprint")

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

	// (14) action：支持 select_session / ask_ai / refresh / set_search / filter_group
	askResp := callRPC(pluginapi.TerminalSessionRPCAction, pluginapi.TerminalSessionActionRequest{
		ActionID: viewActionAskAI, ConnectionID: connID, Text: "ERROR: disk full",
	})
	var askAct pluginapi.TerminalSessionActionResponse
	if err := json.Unmarshal(askResp.Result, &askAct); err != nil || !strings.Contains(askAct.DraftText, "ERROR: disk full") {
		t.Fatalf("unexpected ask_ai response: %+v", askAct)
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
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: "page-ssh-1", Reason: "closed"}); err != nil {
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

	// 核验全部 ui.publish 载荷严格零密码泄露。
	for _, pub := range h.PublishedUIs() {
		if strings.Contains(string(pub.Document), rawSecret) || strings.Contains(string(pub.Payload), rawSecret) {
			t.Fatalf("ui.publish leaked raw password: %+v", pub)
		}
	}
}

func TestPageSidebar1000HostsBoundedAndInteractive(t *testing.T) {
	// 构造 1,000 台主机、跨越 50 个分组（故意超过 uischema.MaxOptions=32 与 MaxNodes=128 上限）。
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
			Favorite:    i < 3,
			Fingerprint: "SHA256:hostfp",
		}
	}

	// 1. 直接验证 buildBoundedSidebarDocument 面对全量 1,000 台主机输入仍合法且远小于 64 KiB。
	built := buildBoundedSidebarDocument(sidebarDocInput{
		Locale: "zh-Hans",
		HostsResp: pluginapi.SSHHostListResponse{
			Items:   hosts,
			Groups:  groups,
			Total:   len(hosts),
			Limit:   sidebarPageSize,
			HasMore: true,
		},
	})
	if err := built.doc.Validate(); err != nil {
		t.Fatalf("1000-host sidebar doc.Validate failed: %v", err)
	}
	raw, err := json.Marshal(built.doc)
	if err != nil {
		t.Fatalf("marshal 1000-host sidebar doc: %v", err)
	}
	if len(raw) >= uischema.MaxDocumentBytes {
		t.Fatalf("1000-host sidebar doc size=%d must be < %d bytes", len(raw), uischema.MaxDocumentBytes)
	}
	if _, err := uischema.DecodeDocument(raw); err != nil {
		t.Fatalf("1000-host sidebar DecodeDocument failed: %v", err)
	}

	// 2. 通过 plugintest 端到端验证 1,000 台主机下的挂载、翻页、分组折叠/展开、搜索、点击建连/切换与收藏切换。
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
	}); err != nil {
		t.Fatalf("MountUI page failed: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: sidebarSlotID,
		SlotID:    sidebarSlotID,
		Kind:      pluginapi.UISlotPageSidebar,
	}); err != nil {
		t.Fatalf("MountUI sidebar failed: %v", err)
	}

	pub1, doc1 := waitForPublishedDoc(t, h, "1000-host initial sidebar", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && strings.Contains(doc.Badge, "1000")
	})
	if len(pub1.Document) >= uischema.MaxDocumentBytes {
		t.Fatalf("published 1000-host sidebar size=%d >= 64 KiB", len(pub1.Document))
	}

	// 翻到下一页（第 2 页）。
	if err := h.TriggerUIAction(makeUIActionReq(t, doc1, pub1.Revision, actionSidebarNext, nil)); err != nil {
		t.Fatalf("TriggerUIAction next page: %v", err)
	}
	pub2, doc2 := waitForPublishedDoc(t, h, "sidebar page 2", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && pub.Revision > pub1.Revision && strings.Contains(string(pub.Document), "2 / ")
	})

	// 翻回第 1 页并折叠收藏分组。
	if err := h.TriggerUIAction(makeUIActionReq(t, doc2, pub2.Revision, actionSidebarPrev, nil)); err != nil {
		t.Fatalf("TriggerUIAction prev page: %v", err)
	}
	pub3, doc3 := waitForPublishedDoc(t, h, "sidebar page 1", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && pub.Revision > pub2.Revision && strings.Contains(string(pub.Document), "1 / ")
	})
	pinnedToggleID := prefixGroupToggle + shortControlHash(secKeyPinned)
	if err := h.TriggerUIAction(makeUIActionReq(t, doc3, pub3.Revision, pinnedToggleID, nil)); err != nil {
		t.Fatalf("TriggerUIAction collapse pinned group: %v", err)
	}
	pub4, doc4 := waitForPublishedDoc(t, h, "collapsed pinned group", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && pub.Revision > pub3.Revision && strings.Contains(string(pub.Document), "▸ ")
	})

	// 展开后搜索特定主机 host-0555，并点击建连、再次点击切换焦点、切换收藏。
	if err := h.TriggerUIAction(makeUIActionReq(t, doc4, pub4.Revision, actionSidebarSearchGo, map[string]any{
		ctrlSidebarSearch: "prod-node-0555",
	})); err != nil {
		t.Fatalf("TriggerUIAction search: %v", err)
	}
	pub5, doc5 := waitForPublishedDoc(t, h, "search prod-node-0555", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && pub.Revision > pub4.Revision && strings.Contains(string(pub.Document), "prod-node-0555")
	})

	host555ConnID := prefixHostConnect + shortControlHash("host-0555")
	host555FavID := prefixHostFavorite + shortControlHash("host-0555")

	// 首次点击触发 TOFU 挑战 -> 验证嵌套 hostKeyUnknown 载荷且顶层无裸 addr/fingerprint。
	eng.mu.Lock()
	eng.hostKeyUnknown = true
	eng.mu.Unlock()
	if err := h.TriggerUIAction(makeUIActionReq(t, doc5, pub5.Revision, host555ConnID, nil)); err != nil {
		t.Fatalf("TriggerUIAction connect host-0555 tofu: %v", err)
	}
	evSidebarTofu := waitForPublishedEvent(t, h, "sidebar tofu host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventHostKeyUnknown
	})
	assertTOFUEventPayload(t, evSidebarTofu, "host-0555", "198.51.100.20:22", "ssh-ed25519", "SHA256:newfingerprint")

	// 信任后再次点击 -> 建立新连接并向挂载视图广播规范 connected 载荷（activeConnectionId + session + refresh）。
	eng.mu.Lock()
	eng.hostKeyUnknown = false
	eng.mu.Unlock()
	if err := h.TriggerUIAction(makeUIActionReq(t, doc5, pub5.Revision, host555ConnID, nil)); err != nil {
		t.Fatalf("TriggerUIAction connect host-0555: %v", err)
	}
	evSideConn := waitForPublishedEvent(t, h, "connected host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventConnected && strings.Contains(string(pub.Payload), "host-0555")
	})
	assertConnectedEventPayload(t, evSideConn, "conn-1", "host-0555")
	pub6, doc6 := waitForPublishedDoc(t, h, "sidebar after connect", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotPageSidebar && pub.Revision > pub5.Revision && strings.Contains(string(pub.Document), "● ")
	})

	// 再次点击已连接主机 -> 切换焦点而非重复建连，载荷仅含 activeConnectionId + refresh。
	if err := h.TriggerUIAction(makeUIActionReq(t, doc6, pub6.Revision, host555ConnID, nil)); err != nil {
		t.Fatalf("TriggerUIAction focus host-0555: %v", err)
	}
	evSideFocus := waitForPublishedEvent(t, h, "focus host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventFocusSession
	})
	assertEventMapKeys(t, evSideFocus, map[string]any{"activeConnectionId": "conn-1", "refresh": true}, "hostId", "addr", "fingerprint")
	eng.mu.Lock()
	sessCount := len(eng.sessions)
	eng.mu.Unlock()
	if sessCount != 1 {
		t.Fatalf("clicking already-connected host must focus existing session, got %d sessions", sessCount)
	}

	// 切换收藏 -> 同步更新宿主并推送带 host + refresh 的 host_updated 事件。
	if err := h.TriggerUIAction(makeUIActionReq(t, doc6, pub6.Revision, host555FavID, nil)); err != nil {
		t.Fatalf("TriggerUIAction favorite host-0555: %v", err)
	}
	evSideFav := waitForPublishedEvent(t, h, "favorite host-0555", func(pub pluginapi.UIPublishBody) bool {
		return pub.SurfaceID == "page-ssh-1k" && pub.Event == eventHostUpdated && strings.Contains(string(pub.Payload), `"favorite":true`)
	})
	assertEventMapKeys(t, evSideFav, map[string]any{"refresh": true}, "addr", "fingerprint", "hostId")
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
