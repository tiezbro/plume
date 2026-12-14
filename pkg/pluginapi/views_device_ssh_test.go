// views_device_ssh_test.go 验证 ops.ssh 能力、terminal_session RPC 常量、零凭据出线结构守卫、
// IsSafeSSHRemotePath 以及全部 39 个 SSH/terminal_session DTO 的往返序列化与边界反例。
package pluginapi

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestSSHCapabilityAndConstants(t *testing.T) {
	if CapSSH != "ops.ssh" || !ValidCapability(CapSSH) {
		t.Fatalf("expected CapSSH=%q valid", CapSSH)
	}

	actions := map[string]string{
		"list_hosts": SSHActionListHosts, "save_host": SSHActionSaveHost,
		"remove_host": SSHActionRemoveHost, "toggle_favorite": SSHActionToggleFavorite,
		"import_hosts": SSHActionImportHosts, "trust_host_key": SSHActionTrustHostKey,
		"connect": SSHActionConnect, "disconnect": SSHActionDisconnect,
		"list_sessions": SSHActionListSessions, "run": SSHActionRun,
		"list_approvals": SSHActionListApprovals, "resolve_approval": SSHActionResolveApproval,
		"list_files": SSHActionListFiles, "upload": SSHActionUpload,
		"download": SSHActionDownload, "list_transfers": SSHActionListTransfers,
		"cancel_transfer": SSHActionCancelTransfer, "rename": SSHActionRename,
		"delete": SSHActionDelete, "set_metrics_active": SSHActionSetMetricsActive,
	}
	for want, got := range actions {
		if got != want {
			t.Fatalf("action constant mismatch: want %q, got %q", want, got)
		}
	}

	rpcs := map[string]string{
		"terminal_session.state":            TerminalSessionRPCState,
		"terminal_session.connect":          TerminalSessionRPCConnect,
		"terminal_session.disconnect":       TerminalSessionRPCDisconnect,
		"terminal_session.save_host":        TerminalSessionRPCSaveHost,
		"terminal_session.remove_host":      TerminalSessionRPCRemoveHost,
		"terminal_session.toggle_favorite":  TerminalSessionRPCToggleFavorite,
		"terminal_session.trust_host_key":   TerminalSessionRPCTrustHostKey,
		"terminal_session.import_hosts":     TerminalSessionRPCImportHosts,
		"terminal_session.resolve_approval": TerminalSessionRPCResolveApproval,
		"terminal_session.sftp_list":        TerminalSessionRPCSFTPList,
		"terminal_session.sftp_upload":      TerminalSessionRPCSFTPUpload,
		"terminal_session.sftp_download":    TerminalSessionRPCSFTPDownload,
		"terminal_session.sftp_rename":      TerminalSessionRPCSFTPRename,
		"terminal_session.sftp_delete":      TerminalSessionRPCSFTPDelete,
		"terminal_session.sftp_cancel":      TerminalSessionRPCSFTPCancel,
		"terminal_session.visibility":       TerminalSessionRPCVisibility,
		"terminal_session.action":           TerminalSessionRPCAction,
	}
	for want, got := range rpcs {
		if got != want {
			t.Fatalf("rpc constant mismatch: want %q, got %q", want, got)
		}
	}

	m := baseManifestForSlotTest([]UISlotDecl{{
		Kind:         UISlotPage,
		ID:           "ssh-console",
		Title:        "SSH Console",
		Presentation: PresentationHTML,
		Entry:        "ui/ssh.html",
	}})
	m.UIAssets = []AssetDigest{{Path: "ui/ssh.html", SHA256: strings.Repeat("b", 64)}}
	m.Capabilities = []CapabilityGrant{{Name: CapSSH, Reason: "manage ssh sessions"}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest with CapSSH failed: %v", err)
	}
	if len(parsed.UISlots) != 1 || parsed.UISlots[0].Entry != "ui/ssh.html" {
		t.Fatalf("unexpected parsed slots: %+v", parsed.UISlots)
	}
	if len(parsed.Capabilities) != 1 || parsed.Capabilities[0].Name != CapSSH {
		t.Fatalf("unexpected parsed capabilities: %+v", parsed.Capabilities)
	}

	badRaw := `{"manifestVersion":2,"id":"com.acme.ssh","version":"1.0.0","displayName":"SSH","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"page","id":"ssh-console","presentation":"host_native","nativeView":"terminal_session"}]}`
	if _, err := ParseManifest([]byte(badRaw)); err == nil {
		t.Fatal("expected retired host_native/terminal_session rejected")
	}
}

func TestSSHResponseDTOsStructurallyExcludeSecrets(t *testing.T) {
	outboundTypes := []reflect.Type{
		reflect.TypeOf(SSHMetricsSnapshot{}),
		reflect.TypeOf(SSHHostView{}),
		reflect.TypeOf(SSHHostListResponse{}),
		reflect.TypeOf(SSHHostImportResultRow{}),
		reflect.TypeOf(SSHHostImportResponse{}),
		reflect.TypeOf(SSHConnectionRef{}),
		reflect.TypeOf(SSHConnectResponse{}),
		reflect.TypeOf(SSHSessionListResponse{}),
		reflect.TypeOf(SSHRunResponse{}),
		reflect.TypeOf(SSHApprovalView{}),
		reflect.TypeOf(SSHApprovalListResponse{}),
		reflect.TypeOf(SSHFileEntry{}),
		reflect.TypeOf(SSHFileListResponse{}),
		reflect.TypeOf(SSHTransferView{}),
		reflect.TypeOf(SSHTransferListResponse{}),
		reflect.TypeOf(TerminalSessionStateResponse{}),
		reflect.TypeOf(TerminalSessionActionResponse{}),
	}
	for _, rt := range outboundTypes {
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			lowerName := strings.ToLower(f.Name)
			lowerTag := strings.ToLower(strings.Split(f.Tag.Get("json"), ",")[0])
			if lowerName == "password" || lowerTag == "password" ||
				strings.Contains(lowerName, "privatekey") || strings.Contains(lowerTag, "privatekey") ||
				strings.Contains(lowerName, "secret") || strings.Contains(lowerTag, "secret") {
				t.Fatalf("outbound DTO %s must not expose credential field %s (json:%q)", rt.Name(), f.Name, f.Tag.Get("json"))
			}
		}
	}
}

func TestIsSafeSSHRemotePath(t *testing.T) {
	for _, good := range []string{
		"/",
		".",
		"/home/ubuntu/app.log",
		"logs/2026/service..tar.gz",
		"/var/data/...",
		"/opt/my app/config.yaml",
	} {
		if !IsSafeSSHRemotePath(good) {
			t.Fatalf("expected valid remote path %q accepted", good)
		}
	}
	for _, bad := range []string{
		"",
		"..",
		"../etc/passwd",
		"/home/../etc/passwd",
		"sub/..",
		"/..",
		`sub\file.txt`,
		`/var\log`,
		"/tmp/bad\x00name",
		"/tmp/bad\nname",
		"/tmp/bad\x7fname",
		"/tmp/bad\u0085name",
		"/" + strings.Repeat("a", 1024),
		string([]byte{0xff, 0xfe}),
	} {
		if IsSafeSSHRemotePath(bad) {
			t.Fatalf("expected unsafe remote path %q rejected", bad)
		}
	}
}

func TestSSHDTORoundtrip(t *testing.T) {
	metrics := SSHMetricsSnapshot{
		CPUPercent:     23.5,
		MemUsedBytes:   1024 * 1024 * 512,
		MemTotalBytes:  1024 * 1024 * 4096,
		DiskUsedBytes:  1024 * 1024 * 10000,
		DiskTotalBytes: 1024 * 1024 * 50000,
		NetRxBps:       4096.25,
		NetTxBps:       2048.5,
		UpdatedAt:      1700000100000,
	}
	host := SSHHostView{
		ID:              "host-1",
		Name:            "prod-api-1",
		Group:           "prod",
		Address:         "198.51.100.10",
		Port:            22,
		User:            "ops",
		HasPassword:     true,
		Tags:            []string{"api", "linux"},
		Favorite:        true,
		Notes:           "Primary API node\nLine 2",
		LastConnectedAt: 1700000000000,
		Fingerprint:     "SHA256:abcdef123456",
	}
	conn := SSHConnectionRef{
		ConnectionID: "conn-1",
		HostID:       "host-1",
		HostName:     "prod-api-1",
		Group:        "prod",
		User:         "ops",
		Addr:         "198.51.100.10:22",
		Fingerprint:  "SHA256:abcdef123456",
		Connected:    true,
		ConnectedAt:  1700000050000,
		Metrics:      &metrics,
	}
	approval := SSHApprovalView{
		ApprovalID:   "appr-1",
		CallID:       "call-1",
		SessionID:    "sess-1",
		ConnectionID: "conn-1",
		HostID:       "host-1",
		HostName:     "prod-api-1",
		User:         "ops",
		Addr:         "198.51.100.10:22",
		Fingerprint:  "SHA256:abcdef123456",
		Command:      "systemctl status nginx",
		CreatedAt:    1700000060000,
	}
	fileEntry := SSHFileEntry{
		Name:        "nginx.conf",
		Path:        "/etc/nginx/nginx.conf",
		Size:        2048,
		IsDir:       false,
		Mode:        0o644,
		ModTimeUnix: 1700000070,
	}
	transfer := SSHTransferView{
		TransferID:    "xfer-1",
		ConnectionID:  "conn-1",
		Direction:     "upload",
		RemotePath:    "/tmp/release.tar.gz",
		LocalPath:     `C:\exports\release.tar.gz`,
		BytesDone:     1024,
		TotalBytes:    4096,
		State:         "running",
		UpdatedAtUnix: 1700000080,
	}

	assertDTOValidRoundtrip(t, "SSHMetricsSnapshot", metrics, &SSHMetricsSnapshot{}, "cpuPercent", "memUsedBytes", "netRxBps", "updatedAt")
	assertDTOValidRoundtrip(t, "SSHHostView", host, &SSHHostView{}, "hasPassword", "lastConnectedAt", "fingerprint")
	assertDTOValidRoundtrip(t, "SSHHostSaveRequest", SSHHostSaveRequest{
		ID: "host-1", Name: "prod-api-1", Group: "prod", Address: "198.51.100.10",
		Port: 2222, User: "ops", Password: "placeholder-secret", Tags: []string{"api"}, Favorite: true, Notes: "note",
	}, &SSHHostSaveRequest{}, "password", "favorite")
	assertDTOValidRoundtrip(t, "SSHHostListRequest", SSHHostListRequest{Group: "prod", Query: "api", Offset: 0, Limit: 50}, &SSHHostListRequest{}, "group", "limit")
	assertDTOValidRoundtrip(t, "SSHHostListResponse", SSHHostListResponse{
		Items: []SSHHostView{host}, Groups: []string{"prod"}, Total: 1, Offset: 0, Limit: 50, HasMore: false, RecoveredNotice: "ssh-hosts.vault.bad-1",
	}, &SSHHostListResponse{}, "items", "groups", "hasMore", "recoveredNotice")
	assertDTOValidRoundtrip(t, "SSHHostRemoveRequest", SSHHostRemoveRequest{HostID: "host-1"}, &SSHHostRemoveRequest{}, "hostId")
	assertDTOValidRoundtrip(t, "SSHHostFavoriteRequest", SSHHostFavoriteRequest{HostID: "host-1"}, &SSHHostFavoriteRequest{}, "hostId")
	assertDTOValidRoundtrip(t, "SSHHostImportRow", SSHHostImportRow{
		Name: "web-1", Address: "example.com", Port: 22, User: "deploy", Password: "placeholder-value", Group: "web", Tags: []string{"prod"},
	}, &SSHHostImportRow{}, "address", "user")
	assertDTOValidRoundtrip(t, "SSHHostImportResultRow", SSHHostImportResultRow{
		RowNum: 2, Name: "web-1", Address: "example.com", Port: 22, User: "deploy", Group: "web",
		HasFormula: false, Duplicate: false, Selectable: true, Selected: true, Reason: "ok",
	}, &SSHHostImportResultRow{}, "rowNum", "selectable", "selected")
	assertDTOValidRoundtrip(t, "SSHHostImportRequest.File", SSHHostImportRequest{
		FilePath: "/tmp/hosts.xlsx", GestureToken: "gest-1", SelectedRowNums: []int{2, 4}, Commit: false,
	}, &SSHHostImportRequest{}, "filePath", "gestureToken", "selectedRowNums")
	assertDTOValidRoundtrip(t, "SSHHostImportRequest.Rows", SSHHostImportRequest{
		Rows: []SSHHostImportRow{{Name: "web-1", Address: "example.com", User: "deploy"}}, Commit: true,
	}, &SSHHostImportRequest{}, "rows", "commit")
	assertDTOValidRoundtrip(t, "SSHHostImportResponse", SSHHostImportResponse{
		Rows: []SSHHostImportResultRow{{RowNum: 2, Name: "web-1", Selectable: true}}, ValidCount: 1, Imported: 1,
	}, &SSHHostImportResponse{}, "validCount", "formulaCount", "duplicateCount", "imported", "skipped")
	assertDTOValidRoundtrip(t, "SSHTrustHostKeyRequest", SSHTrustHostKeyRequest{
		HostID: "host-1", Addr: "198.51.100.10:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:abcdef123456",
	}, &SSHTrustHostKeyRequest{}, "keyType", "fingerprint")
	assertDTOValidRoundtrip(t, "SSHConnectionRef", conn, &SSHConnectionRef{}, "connectionId", "hostName", "metrics")
	assertDTOValidRoundtrip(t, "SSHConnectRequest", SSHConnectRequest{HostID: "host-1", Cols: 120, Rows: 40}, &SSHConnectRequest{}, "hostId", "cols", "rows")
	assertDTOValidRoundtrip(t, "SSHConnectResponse.Connected", SSHConnectResponse{Session: conn}, &SSHConnectResponse{}, "session")
	assertDTOValidRoundtrip(t, "SSHConnectResponse.TOFU", SSHConnectResponse{
		HostKeyUnknown: true, Addr: "198.51.100.10:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:newkey",
	}, &SSHConnectResponse{}, "hostKeyUnknown", "keyType", "fingerprint")
	assertDTOValidRoundtrip(t, "SSHDisconnectRequest", SSHDisconnectRequest{ConnectionID: "conn-1"}, &SSHDisconnectRequest{}, "connectionId")
	assertDTOValidRoundtrip(t, "SSHSessionListResponse", SSHSessionListResponse{Sessions: []SSHConnectionRef{conn}}, &SSHSessionListResponse{}, "sessions")
	assertDTOValidRoundtrip(t, "SSHRunRequest", SSHRunRequest{
		ConnectionID: "conn-1", Command: "uname -a\ndf -h", TimeoutSec: 60, CallID: "call-1",
	}, &SSHRunRequest{}, "connectionId", "command", "timeoutSec", "callId")
	assertDTOValidRoundtrip(t, "SSHRunResponse", SSHRunResponse{
		ConnectionID: "conn-1", HostName: "prod-api-1", User: "ops", Addr: "198.51.100.10:22",
		ProposedCommand: "ls", ExecutedCommand: "ls -la", Output: "\x1b[32mok\x1b[0m\n",
		ExitCode: 0, Unknown: false, Truncated: false, Denied: false, DurationMs: 42,
	}, &SSHRunResponse{}, "proposedCommand", "executedCommand", "exitCode", "durationMs")
	assertDTOValidRoundtrip(t, "SSHApprovalView", approval, &SSHApprovalView{}, "approvalId", "command", "createdAt")
	assertDTOValidRoundtrip(t, "SSHApprovalListResponse", SSHApprovalListResponse{Approvals: []SSHApprovalView{approval}}, &SSHApprovalListResponse{}, "approvals")
	assertDTOValidRoundtrip(t, "SSHApprovalResolveRequest", SSHApprovalResolveRequest{
		ApprovalID: "appr-1", Approved: true, EditedCommand: "systemctl is-active nginx",
	}, &SSHApprovalResolveRequest{}, "approvalId", "approved", "editedCommand")
	assertDTOValidRoundtrip(t, "SSHFileEntry", fileEntry, &SSHFileEntry{}, "name", "path", "modTimeUnix")
	assertDTOValidRoundtrip(t, "SSHFileListRequest", SSHFileListRequest{ConnectionID: "conn-1", Path: "/etc/nginx", Offset: 0, Limit: 50}, &SSHFileListRequest{}, "connectionId", "path")
	assertDTOValidRoundtrip(t, "SSHFileListResponse", SSHFileListResponse{
		ConnectionID: "conn-1", Path: "/etc/nginx", HomeDir: "/home/ops", Items: []SSHFileEntry{fileEntry}, Total: 1, Offset: 0, Limit: 50,
	}, &SSHFileListResponse{}, "homeDir", "items", "total")
	assertDTOValidRoundtrip(t, "SSHTransferView", transfer, &SSHTransferView{}, "transferId", "direction", "bytesDone", "totalBytes", "state")
	assertDTOValidRoundtrip(t, "SSHUploadRequest", SSHUploadRequest{
		ConnectionID: "conn-1", LocalPath: "/tmp/a.bin", RemoteDir: "/tmp", GestureToken: "gest-2", Wait: true,
	}, &SSHUploadRequest{}, "localPath", "remoteDir", "wait")
	assertDTOValidRoundtrip(t, "SSHDownloadRequest", SSHDownloadRequest{
		ConnectionID: "conn-1", RemotePath: "/var/log/app.log", LocalDir: "/tmp/downloads", GestureToken: "gest-3", Wait: false,
	}, &SSHDownloadRequest{}, "remotePath", "localDir")
	assertDTOValidRoundtrip(t, "SSHTransferListRequest", SSHTransferListRequest{ConnectionID: "conn-1", TransferID: "xfer-1"}, &SSHTransferListRequest{}, "transferId")
	assertDTOValidRoundtrip(t, "SSHTransferListResponse", SSHTransferListResponse{Transfers: []SSHTransferView{transfer}}, &SSHTransferListResponse{}, "transfers")
	assertDTOValidRoundtrip(t, "SSHCancelTransferRequest", SSHCancelTransferRequest{TransferID: "xfer-1"}, &SSHCancelTransferRequest{}, "transferId")
	assertDTOValidRoundtrip(t, "SSHRenameRequest", SSHRenameRequest{ConnectionID: "conn-1", OldPath: "/tmp/a", NewPath: "/tmp/b"}, &SSHRenameRequest{}, "oldPath", "newPath")
	assertDTOValidRoundtrip(t, "SSHDeleteRequest", SSHDeleteRequest{ConnectionID: "conn-1", RemotePath: "/tmp/b", IsDir: false}, &SSHDeleteRequest{}, "remotePath")
	assertDTOValidRoundtrip(t, "SSHMetricsActiveRequest", SSHMetricsActiveRequest{Active: true, ConnectionID: "conn-1"}, &SSHMetricsActiveRequest{}, "active", "connectionId")
	assertDTOValidRoundtrip(t, "TerminalSessionStateRequest", TerminalSessionStateRequest{
		Group: "prod", Query: "api", ConnectionID: "conn-1", SFTPPath: "/home/ops", Offset: 0, Limit: 50,
	}, &TerminalSessionStateRequest{}, "sftpPath", "connectionId")
	assertDTOValidRoundtrip(t, "TerminalSessionStateResponse", TerminalSessionStateResponse{
		Hosts: []SSHHostView{host}, Groups: []string{"prod"}, TotalHosts: 1,
		Sessions: []SSHConnectionRef{conn}, Approvals: []SSHApprovalView{approval},
		Transfers: []SSHTransferView{transfer}, ActiveConnectionID: "conn-1",
		MetricsPaused: true, RecoveredNotice: "vault recovered",
	}, &TerminalSessionStateResponse{}, "totalHosts", "activeConnectionId", "metricsPaused", "recoveredNotice")
	assertDTOValidRoundtrip(t, "TerminalSessionVisibilityRequest", TerminalSessionVisibilityRequest{
		Visible: true, Focused: false, ConnectionID: "conn-1",
	}, &TerminalSessionVisibilityRequest{}, "visible", "focused")
	assertDTOValidRoundtrip(t, "TerminalSessionActionRequest", TerminalSessionActionRequest{
		ActionID: "copy_output", ConnectionID: "conn-1", HostID: "host-1", Text: "hello\nworld", Params: map[string]string{"mode": "plain"},
	}, &TerminalSessionActionRequest{}, "actionId", "params")
	assertDTOValidRoundtrip(t, "TerminalSessionActionResponse", TerminalSessionActionResponse{
		OK: true, Message: "done", Refresh: true, OpenSessionID: "sess-1", DraftText: "check logs",
	}, &TerminalSessionActionResponse{}, "ok", "refresh", "openSessionId", "draftText")
}

func TestSSHValidationNegativeBounds(t *testing.T) {
	badCases := []struct {
		name string
		val  viewValidatable
	}{
		{"metrics NaN cpu", SSHMetricsSnapshot{CPUPercent: math.NaN()}},
		{"metrics Inf rx", SSHMetricsSnapshot{NetRxBps: math.Inf(1)}},
		{"metrics negative cpu", SSHMetricsSnapshot{CPUPercent: -1}},
		{"metrics negative updatedAt", SSHMetricsSnapshot{UpdatedAt: -1}},
		{"host view port 0", SSHHostView{ID: "h1", Name: "n", Address: "example.com", Port: 0, User: "ops"}},
		{"host view port overflow", SSHHostView{ID: "h1", Name: "n", Address: "example.com", Port: 65536, User: "ops"}},
		{"host view missing id", SSHHostView{Name: "n", Address: "example.com", Port: 22, User: "ops"}},
		{"host view address space", SSHHostView{ID: "h1", Name: "n", Address: "bad host", Port: 22, User: "ops"}},
		{"host save negative port", SSHHostSaveRequest{Name: "n", Address: "example.com", Port: -1, User: "ops"}},
		{"host save control password", SSHHostSaveRequest{Name: "n", Address: "example.com", User: "ops", Password: "a\x00b"}},
		{"host list limit overflow", SSHHostListRequest{Limit: MaxViewListLimit + 1}},
		{"host list negative offset", SSHHostListRequest{Offset: -1}},
		{"host remove empty id", SSHHostRemoveRequest{}},
		{"host favorite control id", SSHHostFavoriteRequest{HostID: "h\n1"}},
		{"import empty request", SSHHostImportRequest{}},
		{"import local traversal", SSHHostImportRequest{FilePath: "/tmp/../etc/passwd"}},
		{"import windows traversal", SSHHostImportRequest{FilePath: `C:\tmp\..\secret.xlsx`}},
		{"import zero selected row", SSHHostImportRequest{FilePath: "/tmp/hosts.xlsx", SelectedRowNums: []int{0}}},
		{"import negative selected row", SSHHostImportRequest{FilePath: "/tmp/hosts.xlsx", SelectedRowNums: []int{-1}}},
		{"import too many selected rows", SSHHostImportRequest{FilePath: "/tmp/hosts.xlsx", SelectedRowNums: make([]int, 1001)}},
		{"host list control recoveredNotice", SSHHostListResponse{RecoveredNotice: "bad\nnotice"}},
		{"import result negative row", SSHHostImportResultRow{RowNum: -1}},
		{"import resp negative count", SSHHostImportResponse{ErrorCount: -1}},
		{"trust key missing fingerprint", SSHTrustHostKeyRequest{Addr: "example.com:22", KeyType: "ssh-ed25519"}},
		{"connect negative cols", SSHConnectRequest{HostID: "h1", Cols: -1}},
		{"connect oversized rows", SSHConnectRequest{HostID: "h1", Rows: 9999}},
		{"connect resp tofu missing keyType", SSHConnectResponse{HostKeyUnknown: true, Addr: "example.com:22", Fingerprint: "SHA256:x"}},
		{"connect resp connected missing session", SSHConnectResponse{HostKeyUnknown: false}},
		{"disconnect empty id", SSHDisconnectRequest{}},
		{"run empty command", SSHRunRequest{ConnectionID: "c1", Command: "   "}},
		{"run timeout overflow", SSHRunRequest{ConnectionID: "c1", Command: "id", TimeoutSec: 1801}},
		{"run resp NUL output", SSHRunResponse{ConnectionID: "c1", Output: "ok\x00bad"}},
		{"run resp negative duration", SSHRunResponse{ConnectionID: "c1", DurationMs: -5}},
		{"approval empty command", SSHApprovalView{ApprovalID: "a1", ConnectionID: "c1", HostID: "h1", HostName: "n", User: "u", Addr: "a:22", Command: " "}},
		{"resolve missing approvalId", SSHApprovalResolveRequest{Approved: true}},
		{"file entry slash name", SSHFileEntry{Name: "a/b", Path: "/a/b"}},
		{"file entry dotdot name", SSHFileEntry{Name: "..", Path: "/a"}},
		{"file entry traversal path", SSHFileEntry{Name: "a", Path: "/home/../etc/passwd"}},
		{"file list unsafe path", SSHFileListRequest{ConnectionID: "c1", Path: `a\b`}},
		{"file list limit overflow", SSHFileListRequest{ConnectionID: "c1", Limit: MaxViewListLimit + 1}},
		{"transfer invalid direction", SSHTransferView{TransferID: "t1", ConnectionID: "c1", Direction: "sync", RemotePath: "/a", LocalPath: "/b", State: "running"}},
		{"transfer invalid state", SSHTransferView{TransferID: "t1", ConnectionID: "c1", Direction: "upload", RemotePath: "/a", LocalPath: "/b", State: "paused"}},
		{"transfer remote traversal", SSHTransferView{TransferID: "t1", ConnectionID: "c1", Direction: "upload", RemotePath: "/a/../b", LocalPath: "/b", State: "pending"}},
		{"transfer local traversal", SSHTransferView{TransferID: "t1", ConnectionID: "c1", Direction: "download", RemotePath: "/a", LocalPath: "/tmp/../b", State: "completed"}},
		{"transfer negative bytes", SSHTransferView{TransferID: "t1", ConnectionID: "c1", Direction: "upload", RemotePath: "/a", LocalPath: "/b", State: "failed", BytesDone: -1}},
		{"upload unsafe remoteDir", SSHUploadRequest{ConnectionID: "c1", LocalPath: "/tmp/a", RemoteDir: "/tmp/.."}},
		{"download unsafe localDir", SSHDownloadRequest{ConnectionID: "c1", RemotePath: "/tmp/a", LocalDir: "/tmp/../out"}},
		{"cancel empty transferId", SSHCancelTransferRequest{}},
		{"rename unsafe newPath", SSHRenameRequest{ConnectionID: "c1", OldPath: "/a", NewPath: `/b\c`}},
		{"delete root path", SSHDeleteRequest{ConnectionID: "c1", RemotePath: "/"}},
		{"delete traversal path", SSHDeleteRequest{ConnectionID: "c1", RemotePath: "/tmp/../etc"}},
		{"metrics active bad id", SSHMetricsActiveRequest{Active: true, ConnectionID: "bad\nid"}},
		{"state req unsafe sftpPath", TerminalSessionStateRequest{SFTPPath: "../secret"}},
		{"state req limit overflow", TerminalSessionStateRequest{Limit: MaxViewListLimit + 1}},
		{"state resp negative totalHosts", TerminalSessionStateResponse{TotalHosts: -1}},
		{"visibility bad connectionId", TerminalSessionVisibilityRequest{ConnectionID: "bad\x00id"}},
		{"action req missing actionId", TerminalSessionActionRequest{}},
		{"action resp invalid sessionId", TerminalSessionActionResponse{OK: true, OpenSessionID: "bad\nid"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.val.Validate()
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
				t.Fatalf("expected CodeInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}
}
