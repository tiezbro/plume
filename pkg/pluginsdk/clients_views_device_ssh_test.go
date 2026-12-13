// clients_views_device_ssh_test.go 验证 SSHClient 全部 20 项 ops.ssh 受控动作、长超时预算、
// 空切片归一化、收发双向校验以及 DispatchTerminalSessionRPC 全部 17 类 ui.rpc 分发路径。
package pluginsdk_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func sampleSSHHost() pluginapi.SSHHostView {
	return pluginapi.SSHHostView{
		ID: "host-1", Name: "prod-1", Group: "prod", Address: "198.51.100.10",
		Port: 22, User: "ops", HasPassword: true, Favorite: true, Fingerprint: "SHA256:abc",
	}
}

func sampleSSHConn() pluginapi.SSHConnectionRef {
	return pluginapi.SSHConnectionRef{
		ConnectionID: "conn-1", HostID: "host-1", HostName: "prod-1", Group: "prod",
		User: "ops", Addr: "198.51.100.10:22", Fingerprint: "SHA256:abc", Connected: true,
	}
}

func sampleSSHTransfer() pluginapi.SSHTransferView {
	return pluginapi.SSHTransferView{
		TransferID: "xfer-1", ConnectionID: "conn-1", Direction: "upload",
		RemotePath: "/tmp/a.bin", LocalPath: "/tmp/a.bin", BytesDone: 10, TotalBytes: 10, State: "completed",
	}
}

func TestSSHClientAllActionsAndValidation(t *testing.T) {
	var seenActions []string
	var seenRunCallID string
	var badMode string

	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.sshclient", Version: "1.0.0"})
	if err := srv.Tool("probe_ssh", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var nilClient *pluginsdk.SSHClient
		if _, err := nilClient.ListSessions(ctx); err == nil {
			t.Errorf("expected nil SSHClient rejected")
		}
		if err := nilClient.Disconnect(ctx, pluginapi.SSHDisconnectRequest{ConnectionID: "conn-1"}); err == nil {
			t.Errorf("expected nil SSHClient.Disconnect rejected")
		}

		// 本地请求校验拦截（不发往宿主）。
		if _, err := run.SSH().ListHosts(ctx, pluginapi.SSHHostListRequest{Limit: pluginapi.MaxViewListLimit + 1}); err == nil {
			t.Errorf("expected oversized ListHosts limit rejected locally")
		}
		if err := run.SSH().Delete(ctx, pluginapi.SSHDeleteRequest{ConnectionID: "conn-1", RemotePath: "/"}); err == nil {
			t.Errorf("expected root delete rejected locally")
		}

		sshCli := run.SSH()
		hostsResp, err := sshCli.ListHosts(ctx, pluginapi.SSHHostListRequest{Group: "prod"})
		if err != nil || hostsResp.Items == nil || hostsResp.Groups == nil {
			t.Fatalf("ListHosts failed or nil slice: %+v err=%v", hostsResp, err)
		}
		if _, err := sshCli.SaveHost(ctx, pluginapi.SSHHostSaveRequest{
			Name: "prod-1", Address: "198.51.100.10", User: "ops", Password: "placeholder-value",
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := sshCli.RemoveHost(ctx, pluginapi.SSHHostRemoveRequest{HostID: "host-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := sshCli.ToggleFavorite(ctx, pluginapi.SSHHostFavoriteRequest{HostID: "host-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		impResp, err := sshCli.ImportHosts(ctx, pluginapi.SSHHostImportRequest{
			Rows: []pluginapi.SSHHostImportRow{{Name: "n1", Address: "example.com", User: "ops"}},
		})
		if err != nil || impResp.Rows == nil {
			t.Fatalf("ImportHosts failed or nil rows: %+v err=%v", impResp, err)
		}
		if err := sshCli.TrustHostKey(ctx, pluginapi.SSHTrustHostKeyRequest{
			HostID: "host-1", Addr: "198.51.100.10:22", KeyType: "ssh-ed25519", Fingerprint: "SHA256:abc",
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := sshCli.Connect(ctx, pluginapi.SSHConnectRequest{HostID: "host-1", Cols: 80, Rows: 24}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := sshCli.Disconnect(ctx, pluginapi.SSHDisconnectRequest{ConnectionID: "conn-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		sessResp, err := sshCli.ListSessions(ctx)
		if err != nil || sessResp.Sessions == nil {
			t.Fatalf("ListSessions failed or nil slice: %+v err=%v", sessResp, err)
		}
		if _, err := sshCli.Run(ctx, pluginapi.SSHRunRequest{ConnectionID: "conn-1", Command: "id"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		apprResp, err := sshCli.ListApprovals(ctx)
		if err != nil || apprResp.Approvals == nil {
			t.Fatalf("ListApprovals failed or nil slice: %+v err=%v", apprResp, err)
		}
		if err := sshCli.ResolveApproval(ctx, pluginapi.SSHApprovalResolveRequest{ApprovalID: "appr-1", Approved: true}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		filesResp, err := sshCli.ListFiles(ctx, pluginapi.SSHFileListRequest{ConnectionID: "conn-1", Path: "/tmp"})
		if err != nil || filesResp.Items == nil {
			t.Fatalf("ListFiles failed or nil slice: %+v err=%v", filesResp, err)
		}
		if _, err := sshCli.Upload(ctx, pluginapi.SSHUploadRequest{ConnectionID: "conn-1", LocalPath: "/tmp/a.bin", RemoteDir: "/tmp"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := sshCli.Download(ctx, pluginapi.SSHDownloadRequest{ConnectionID: "conn-1", RemotePath: "/tmp/a.bin", LocalDir: "/tmp"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		xfersResp, err := sshCli.ListTransfers(ctx, pluginapi.SSHTransferListRequest{ConnectionID: "conn-1"})
		if err != nil || xfersResp.Transfers == nil {
			t.Fatalf("ListTransfers failed or nil slice: %+v err=%v", xfersResp, err)
		}
		if err := sshCli.CancelTransfer(ctx, pluginapi.SSHCancelTransferRequest{TransferID: "xfer-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := sshCli.Rename(ctx, pluginapi.SSHRenameRequest{ConnectionID: "conn-1", OldPath: "/tmp/a", NewPath: "/tmp/b"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := sshCli.Delete(ctx, pluginapi.SSHDeleteRequest{ConnectionID: "conn-1", RemotePath: "/tmp/b"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if err := run.Host.SSH().SetMetricsActive(ctx, pluginapi.SSHMetricsActiveRequest{Active: false, ConnectionID: "conn-1"}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 宿主返回畸形响应必须转为 CodeInvalidResult。
		badMode = pluginapi.SSHActionUpload
		_, badErr := sshCli.Upload(ctx, pluginapi.SSHUploadRequest{ConnectionID: "conn-1", LocalPath: "/tmp/a.bin", RemoteDir: "/tmp"})
		assertPluginErrCode(t, badErr, pluginapi.CodeInvalidResult)
		badMode = ""

		return pluginapi.ToolResult{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-1"),
		plugintest.WithCapabilities(pluginapi.CapSSH),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			seenActions = append(seenActions, req.Action)
			if badMode == req.Action {
				b, _ := json.Marshal(pluginapi.SSHTransferView{
					TransferID: "x1", ConnectionID: "conn-1", Direction: "invalid", RemotePath: "/a", LocalPath: "/a", State: "running",
				})
				return pluginapi.CapabilityResult{Data: b}, nil
			}
			switch req.Action {
			case pluginapi.SSHActionListHosts, pluginapi.SSHActionImportHosts,
				pluginapi.SSHActionListSessions, pluginapi.SSHActionListApprovals,
				pluginapi.SSHActionListTransfers:
				// 返回空对象以验证 SDK 自动将所有 nil 切片归一化为 []。
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			case pluginapi.SSHActionSaveHost, pluginapi.SSHActionToggleFavorite:
				b, _ := json.Marshal(sampleSSHHost())
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SSHActionConnect:
				b, _ := json.Marshal(pluginapi.SSHConnectResponse{Session: sampleSSHConn()})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SSHActionRun:
				var in pluginapi.SSHRunRequest
				_ = json.Unmarshal(req.Payload, &in)
				seenRunCallID = in.CallID
				b, _ := json.Marshal(pluginapi.SSHRunResponse{ConnectionID: "conn-1", Output: "uid=1000\n", ExitCode: 0})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SSHActionListFiles:
				b, _ := json.Marshal(pluginapi.SSHFileListResponse{ConnectionID: "conn-1", Path: "/tmp"})
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SSHActionUpload, pluginapi.SSHActionDownload:
				b, _ := json.Marshal(sampleSSHTransfer())
				return pluginapi.CapabilityResult{Data: b}, nil
			case pluginapi.SSHActionRemoveHost, pluginapi.SSHActionTrustHostKey, pluginapi.SSHActionDisconnect,
				pluginapi.SSHActionResolveApproval, pluginapi.SSHActionCancelTransfer,
				pluginapi.SSHActionRename, pluginapi.SSHActionDelete, pluginapi.SSHActionSetMetricsActive:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action")
			}
		}),
	)

	if _, err := h.CallTool("probe_ssh", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("CallTool probe_ssh failed: %v", err)
	}
	if len(seenActions) != 21 {
		t.Fatalf("expected 21 ops.ssh capability calls (20 actions + 1 bad response), got %d: %v", len(seenActions), seenActions)
	}
	if seenRunCallID == "" {
		t.Fatal("expected ToolRun.SSH().Run to auto-populate CallID")
	}
}

func TestSSHCapabilityTimeoutBudget(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.sshbudget", Version: "1.0.0"})
	if err := srv.Tool("check_budget", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 使用无截止时间上下文以直接核验 Host.Capability 为各动作分配的默认 budgetMs。
		noDeadline := context.WithoutCancel(ctx)
		if _, err := run.SSH().ListHosts(noDeadline, pluginapi.SSHHostListRequest{}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.SSH().Run(noDeadline, pluginapi.SSHRunRequest{ConnectionID: "c1", Command: "uptime"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.SSH().Upload(noDeadline, pluginapi.SSHUploadRequest{ConnectionID: "c1", LocalPath: "/tmp/a", RemoteDir: "/tmp"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.SSH().Download(noDeadline, pluginapi.SSHDownloadRequest{ConnectionID: "c1", RemotePath: "/tmp/a", LocalDir: "/tmp"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: "done"}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h2pR, h2pW := io.Pipe()
	p2hR, p2hW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, h2pR, p2hW) }()
	t.Cleanup(func() {
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		<-serveDone
	})

	br := bufio.NewReader(p2hR)
	sendEnv := func(env pluginapi.Envelope) {
		t.Helper()
		if err := pluginapi.WriteFrame(h2pW, env); err != nil {
			t.Fatalf("write frame: %v", err)
		}
	}
	readEnv := func() pluginapi.Envelope {
		t.Helper()
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		return env
	}

	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	nonce := "0123456789abcdef0123456789abcdef"
	helloBody, _ := json.Marshal(pluginapi.HelloRequest{
		PluginID: "com.example.sshbudget", PluginVersion: "1.0.0",
		ManifestSHA256: sha, API: pluginapi.HostAPIRange, Nonce: nonce,
	})
	sendEnv(pluginapi.Envelope{V: 2, Kind: pluginapi.KindRequest, ID: "h:1", Op: pluginapi.OpHello, TimeoutMs: 5000, Body: helloBody})
	if env := readEnv(); env.OK == nil || !*env.OK {
		t.Fatalf("hello failed: %+v", env)
	}

	sendEnv(pluginapi.Envelope{
		V: 2, Kind: pluginapi.KindRequest, ID: "h:2", Op: pluginapi.OpToolCall, TimeoutMs: pluginapi.MaxTimeoutMs,
		Body: json.RawMessage(`{"callId":"call-1","tool":"check_budget","sessionId":"s1","input":{}}`),
	})

	xferRaw, _ := json.Marshal(sampleSSHTransfer())
	runRaw, _ := json.Marshal(pluginapi.SSHRunResponse{ConnectionID: "c1", Output: "up\n"})
	expectations := []struct {
		action    string
		wantLong  bool
		respBytes json.RawMessage
	}{
		{pluginapi.SSHActionListHosts, false, json.RawMessage(`{"data":{}}`)},
		{pluginapi.SSHActionRun, true, json.RawMessage(`{"data":` + string(runRaw) + `}`)},
		{pluginapi.SSHActionUpload, true, json.RawMessage(`{"data":` + string(xferRaw) + `}`)},
		{pluginapi.SSHActionDownload, true, json.RawMessage(`{"data":` + string(xferRaw) + `}`)},
	}
	for _, exp := range expectations {
		env := readEnv()
		if env.Op != pluginapi.OpCapabilityRequest {
			t.Fatalf("expected capability.request for %s, got %+v", exp.action, env)
		}
		capReq, err := pluginapi.DecodeCapabilityRequest(env.Body)
		if err != nil || capReq.Capability != pluginapi.CapSSH || capReq.Action != exp.action {
			t.Fatalf("unexpected capability request: %+v err=%v", capReq, err)
		}
		if exp.wantLong && env.TimeoutMs != pluginapi.MaxTimeoutMs {
			t.Fatalf("expected %s long timeout budget=%d, got %d", exp.action, pluginapi.MaxTimeoutMs, env.TimeoutMs)
		}
		if !exp.wantLong && env.TimeoutMs != 10000 {
			t.Fatalf("expected %s regular 10000ms timeout budget, got %d", exp.action, env.TimeoutMs)
		}
		sendEnv(pluginapi.Envelope{V: 2, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: exp.respBytes})
	}
	if toolResp := readEnv(); toolResp.ID != "h:2" || toolResp.OK == nil || !*toolResp.OK {
		t.Fatalf("expected tool response ok, got %+v", toolResp)
	}
}

func TestDispatchTerminalSessionRPCAllMethods(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.sshview", Version: "1.0.0"})
	ack := func(_ context.Context, msg string) (pluginapi.TerminalSessionActionResponse, error) {
		return pluginapi.TerminalSessionActionResponse{OK: true, Message: msg, Refresh: true}, nil
	}

	handlers := pluginsdk.TerminalSessionRPCHandlers{
		State: func(_ context.Context, req pluginapi.TerminalSessionStateRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionStateResponse, error) {
			if req.Query == "bad-resp" {
				return pluginapi.TerminalSessionStateResponse{TotalHosts: -1}, nil
			}
			// 刻意返回 nil 切片以验证分发器自动归一化。
			return pluginapi.TerminalSessionStateResponse{TotalHosts: 0, MetricsPaused: true}, nil
		},
		Connect: func(_ context.Context, _ pluginapi.SSHConnectRequest, _ *pluginsdk.Host) (pluginapi.SSHConnectResponse, error) {
			return pluginapi.SSHConnectResponse{Session: sampleSSHConn()}, nil
		},
		Disconnect: func(ctx context.Context, _ pluginapi.SSHDisconnectRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "disconnected")
		},
		SaveHost: func(_ context.Context, _ pluginapi.SSHHostSaveRequest, _ *pluginsdk.Host) (pluginapi.SSHHostView, error) {
			return sampleSSHHost(), nil
		},
		RemoveHost: func(ctx context.Context, _ pluginapi.SSHHostRemoveRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "removed")
		},
		ToggleFavorite: func(_ context.Context, _ pluginapi.SSHHostFavoriteRequest, _ *pluginsdk.Host) (pluginapi.SSHHostView, error) {
			return sampleSSHHost(), nil
		},
		TrustHostKey: func(ctx context.Context, _ pluginapi.SSHTrustHostKeyRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "trusted")
		},
		ImportHosts: func(_ context.Context, _ pluginapi.SSHHostImportRequest, _ *pluginsdk.Host) (pluginapi.SSHHostImportResponse, error) {
			return pluginapi.SSHHostImportResponse{ValidCount: 1}, nil
		},
		ResolveApproval: func(ctx context.Context, _ pluginapi.SSHApprovalResolveRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "resolved")
		},
		SFTPList: func(_ context.Context, req pluginapi.SSHFileListRequest, _ *pluginsdk.Host) (pluginapi.SSHFileListResponse, error) {
			return pluginapi.SSHFileListResponse{ConnectionID: req.ConnectionID, Path: "/tmp"}, nil
		},
		SFTPUpload: func(_ context.Context, _ pluginapi.SSHUploadRequest, _ *pluginsdk.Host) (pluginapi.SSHTransferView, error) {
			return sampleSSHTransfer(), nil
		},
		SFTPDownload: func(_ context.Context, _ pluginapi.SSHDownloadRequest, _ *pluginsdk.Host) (pluginapi.SSHTransferView, error) {
			tr := sampleSSHTransfer()
			tr.Direction = "download"
			return tr, nil
		},
		SFTPRename: func(ctx context.Context, _ pluginapi.SSHRenameRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "renamed")
		},
		SFTPDelete: func(ctx context.Context, _ pluginapi.SSHDeleteRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "deleted")
		},
		SFTPCancel: func(ctx context.Context, _ pluginapi.SSHCancelTransferRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "cancelled")
		},
		Visibility: func(ctx context.Context, _ pluginapi.TerminalSessionVisibilityRequest, _ *pluginsdk.Host) (pluginapi.TerminalSessionActionResponse, error) {
			return ack(ctx, "visibility")
		},
		// 刻意留空 Action 以测试 CodeUnsupported。
	}

	if err := srv.OnUIRPC(func(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		if resp, handled, err := pluginsdk.DispatchTerminalSessionRPC(ctx, req, host, handlers); handled {
			return resp, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"fallback":true}`)}, nil
	}); err != nil {
		t.Fatalf("OnUIRPC: %v", err)
	}

	h := plugintest.New(t, srv, plugintest.WithSessionID("sess-1"))

	// 1. State 归一化检查。
	stateResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "ts", Method: pluginapi.TerminalSessionRPCState})
	if err != nil {
		t.Fatalf("terminal_session.state failed: %v", err)
	}
	var gotState pluginapi.TerminalSessionStateResponse
	if err := json.Unmarshal(stateResp.Result, &gotState); err != nil ||
		gotState.Hosts == nil || gotState.Sessions == nil || gotState.Approvals == nil || gotState.Transfers == nil {
		t.Fatalf("expected non-nil empty slices in state, raw=%s err=%v", string(stateResp.Result), err)
	}

	// 2. 其余已注册的 15 个方法全往返。
	calls := []struct {
		method string
		args   string
	}{
		{pluginapi.TerminalSessionRPCConnect, `{"hostId":"host-1","cols":80,"rows":24}`},
		{pluginapi.TerminalSessionRPCDisconnect, `{"connectionId":"conn-1"}`},
		{pluginapi.TerminalSessionRPCSaveHost, `{"name":"prod-1","address":"198.51.100.10","user":"ops"}`},
		{pluginapi.TerminalSessionRPCRemoveHost, `{"hostId":"host-1"}`},
		{pluginapi.TerminalSessionRPCToggleFavorite, `{"hostId":"host-1"}`},
		{pluginapi.TerminalSessionRPCTrustHostKey, `{"addr":"198.51.100.10:22","keyType":"ssh-ed25519","fingerprint":"SHA256:abc"}`},
		{pluginapi.TerminalSessionRPCImportHosts, `{"rows":[{"name":"n1","address":"example.com","user":"ops"}]}`},
		{pluginapi.TerminalSessionRPCResolveApproval, `{"approvalId":"appr-1","approved":true}`},
		{pluginapi.TerminalSessionRPCSFTPList, `{"connectionId":"conn-1","path":"/tmp"}`},
		{pluginapi.TerminalSessionRPCSFTPUpload, `{"connectionId":"conn-1","localPath":"/tmp/a","remoteDir":"/tmp"}`},
		{pluginapi.TerminalSessionRPCSFTPDownload, `{"connectionId":"conn-1","remotePath":"/tmp/a","localDir":"/tmp"}`},
		{pluginapi.TerminalSessionRPCSFTPRename, `{"connectionId":"conn-1","oldPath":"/tmp/a","newPath":"/tmp/b"}`},
		{pluginapi.TerminalSessionRPCSFTPDelete, `{"connectionId":"conn-1","remotePath":"/tmp/b"}`},
		{pluginapi.TerminalSessionRPCSFTPCancel, `{"transferId":"xfer-1"}`},
		{pluginapi.TerminalSessionRPCVisibility, `{"visible":true,"focused":true,"connectionId":"conn-1"}`},
	}
	for _, tc := range calls {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "ts", Method: tc.method, Args: json.RawMessage(tc.args),
		}); err != nil {
			t.Fatalf("%s failed: %v", tc.method, err)
		}
	}

	// 3. 反例：未注册 Action、未知字段、路径穿越、非法响应与穿透未命中方法。
	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ts", Method: pluginapi.TerminalSessionRPCAction, Args: json.RawMessage(`{"actionId":"copy"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeUnsupported)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ts", Method: pluginapi.TerminalSessionRPCState, Args: json.RawMessage(`{"unknownField":1}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ts", Method: pluginapi.TerminalSessionRPCSFTPDelete, Args: json.RawMessage(`{"connectionId":"conn-1","remotePath":"/"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ts", Method: pluginapi.TerminalSessionRPCState, Args: json.RawMessage(`{"query":"bad-resp"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeInvalidResult)

	fallback, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: "ts", Method: "custom.echo"})
	if err != nil || string(fallback.Result) != `{"fallback":true}` {
		t.Fatalf("expected fallthrough to custom handler, got raw=%s err=%v", string(fallback.Result), err)
	}
}
