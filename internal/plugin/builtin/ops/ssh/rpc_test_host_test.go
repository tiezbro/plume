// rpc_test_host_test.go 验证私有 ssh.test_host RPC 的严格 JSON 解码、强类型直出响应及废弃视图动作拒绝语义。
package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestSSHTestHostRPCStrictDecodeAndDirectResponse(t *testing.T) {
	var (
		capCalls int
		gotReq   pluginapi.SSHTestHostRequest
		nextResp pluginapi.SSHTestHostResponse
		nextErr  error
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action != pluginapi.SSHActionTestHost {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected action "+req.Action)
			}
			capCalls++
			var in pluginapi.SSHTestHostRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				t.Fatalf("unmarshal test_host capability payload: %v", err)
			}
			gotReq = in
			if nextErr != nil {
				return pluginapi.CapabilityResult{}, nextErr
			}
			return marshalCapData(t, nextResp), nil
		}),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "side-test-host",
		SlotID:    SidebarSlotID,
		Kind:      pluginapi.UISlotPageSidebar,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI failed: %v", err)
	}

	decodeStrictTestHostResp := func(raw json.RawMessage) pluginapi.SSHTestHostResponse {
		t.Helper()
		if strings.Contains(string(raw), `"draftText"`) {
			t.Fatalf("ssh.test_host 响应严禁包裹 draftText: %s", string(raw))
		}
		var out pluginapi.SSHTestHostResponse
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&out); err != nil {
			t.Fatalf("strict decode SSHTestHostResponse failed: %v raw=%s", err, string(raw))
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			t.Fatalf("unexpected trailing data in SSHTestHostResponse: %v raw=%s", err, string(raw))
		}
		return out
	}

	// 1. 表单临时连接参数直调 ssh.test_host，保留密文前后空格并直接返回 SSHTestHostResponse。
	nextResp = pluginapi.SSHTestHostResponse{
		OK:        true,
		LatencyMs: 42,
		Message:   "connected",
	}
	args1, err := json.Marshal(pluginapi.SSHTestHostRequest{
		Address:    " 198.51.100.25 ",
		Port:       2222,
		User:       " deploy ",
		AuthType:   " password ",
		Password:   " pw-with-edge-space ",
		KeyPath:    " ~/.ssh/id_ed25519 ",
		Passphrase: " pass-edge ",
		ProxyJump:  " bastion ",
	})
	if err != nil {
		t.Fatal(err)
	}
	res1, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "side-test-host",
		Method:    rpcMethodSSHTestHost,
		Args:      args1,
	})
	if err != nil {
		t.Fatalf("ssh.test_host form call failed: %v", err)
	}
	if capCalls != 1 {
		t.Fatalf("expected 1 CapSSH call, got %d", capCalls)
	}
	if gotReq.Address != "198.51.100.25" || gotReq.Port != 2222 || gotReq.User != "deploy" ||
		gotReq.AuthType != "password" || gotReq.Password != " pw-with-edge-space " ||
		gotReq.KeyPath != "~/.ssh/id_ed25519" || gotReq.Passphrase != " pass-edge " ||
		gotReq.ProxyJump != "bastion" {
		t.Fatalf("forwarded SSHTestHostRequest mismatch: %+v", gotReq)
	}
	out1 := decodeStrictTestHostResp(res1.Result)
	if !out1.OK || out1.LatencyMs != 42 || out1.Message != "connected" {
		t.Fatalf("unexpected SSHTestHostResponse: %+v", out1)
	}

	// 2. HostKey 变更探活直出 HostKeyMismatch 与新指纹字段。
	nextResp = pluginapi.SSHTestHostResponse{
		OK:                  false,
		HostKeyMismatch:     true,
		ExpectedFingerprint: "SHA256:oldfp111",
		Addr:                "198.51.100.25:2222",
		KeyType:             "ssh-ed25519",
		Fingerprint:         "SHA256:newfp222",
		Message:             "host key fingerprint mismatch",
	}
	res2, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "side-test-host",
		Method:    rpcMethodSSHTestHost,
		Args:      json.RawMessage(`{"hostId":"h-changed"}`),
	})
	if err != nil {
		t.Fatalf("ssh.test_host hostKey probe failed: %v", err)
	}
	if gotReq.HostID != "h-changed" {
		t.Fatalf("expected hostId=h-changed, got %+v", gotReq)
	}
	out2 := decodeStrictTestHostResp(res2.Result)
	if out2.OK || !out2.HostKeyMismatch || out2.Addr != "198.51.100.25:2222" ||
		out2.KeyType != "ssh-ed25519" || out2.Fingerprint != "SHA256:newfp222" ||
		out2.ExpectedFingerprint != "SHA256:oldfp111" {
		t.Fatalf("unexpected HostKey probe response: %+v", out2)
	}

	// 3. 线协议端到端拒绝未知字段、类型错误、空/null 载荷与缺必填项，且绝不穿透至 CapSSH。
	beforeBad := capCalls
	wireBadPayloads := []string{
		`{"hostId":"h-1","unknownField":1}`,
		`{"hostId":"h-1","port":"22"}`,
		``,
		`null`,
		`{}`,
	}
	for _, bad := range wireBadPayloads {
		_, callErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "side-test-host",
			Method:    rpcMethodSSHTestHost,
			Args:      json.RawMessage(bad),
		})
		if callErr == nil {
			t.Fatalf("expected ssh.test_host to reject invalid wire payload %q", bad)
		}
		var pErr *pluginapi.Error
		if !errors.As(callErr, &pErr) || pErr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument for wire payload %q, got %v", bad, callErr)
		}
	}
	if capCalls != beforeBad {
		t.Fatalf("invalid ssh.test_host payloads must not invoke CapSSH: before=%d after=%d", beforeBad, capCalls)
	}

	// 4. 直调 handleTestHostRPC 验证尾随数据、畸形 JSON、未知字段与空载荷的严格解码拒绝。
	directPlugin := &sshPlugin{}
	dummyHost := &pluginsdk.Host{}
	directBadCases := []struct {
		name    string
		payload string
		wantMsg string
	}{
		{name: "unknown_field", payload: `{"hostId":"h-1","unknownField":1}`, wantMsg: "unknown field"},
		{name: "trailing_object", payload: `{"hostId":"h-1"}{"extra":true}`, wantMsg: "trailing data"},
		{name: "trailing_scalar", payload: `{"hostId":"h-1"} 123`, wantMsg: "trailing data"},
		{name: "malformed_json", payload: `{"hostId":"h-1"`, wantMsg: "invalid ssh.test_host args"},
		{name: "wrong_type", payload: `{"hostId":"h-1","port":"22"}`, wantMsg: "invalid ssh.test_host args"},
		{name: "empty", payload: ``, wantMsg: "empty payload"},
		{name: "whitespace", payload: `   `, wantMsg: "empty payload"},
		{name: "null", payload: `null`, wantMsg: "empty payload"},
	}
	for _, tc := range directBadCases {
		_, callErr := directPlugin.handleTestHostRPC(context.Background(), pluginapi.UIRPCRequest{
			SurfaceID: "side-test-host",
			Method:    rpcMethodSSHTestHost,
			Args:      json.RawMessage(tc.payload),
		}, dummyHost)
		if callErr == nil {
			t.Fatalf("case %s: expected error for payload %q", tc.name, tc.payload)
		}
		var pErr *pluginapi.Error
		if !errors.As(callErr, &pErr) || pErr.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("case %s: expected CodeInvalidArgument, got %v", tc.name, callErr)
		}
		if !strings.Contains(pErr.Message, tc.wantMsg) {
			t.Fatalf("case %s: expected message containing %q, got %q", tc.name, tc.wantMsg, pErr.Message)
		}
	}

	// 5. 宿主能力错误原样向上传播。
	nextErr = pluginapi.NewError(pluginapi.CodeHandlerError, "dial tcp timeout")
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "side-test-host",
		Method:    rpcMethodSSHTestHost,
		Args:      json.RawMessage(`{"hostId":"h-timeout"}`),
	}); err == nil || !strings.Contains(err.Error(), "dial tcp timeout") {
		t.Fatalf("expected capability error propagated, got %v", err)
	}
}

func TestLegacySSHViewActionsReturnUnsupported(t *testing.T) {
	var forbiddenCapCalls int
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case pluginapi.SSHActionSetMetricsActive:
				return pluginapi.CapabilityResult{}, nil
			case pluginapi.SSHActionListSessions:
				return marshalCapData(t, pluginapi.SSHSessionListResponse{}), nil
			default:
				forbiddenCapCalls++
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected capability call "+req.Action)
			}
		}),
	)

	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: "page-legacy-check",
		SlotID:    RailPageID,
		Kind:      pluginapi.UISlotPage,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI failed: %v", err)
	}

	legacyReqs := []pluginapi.TerminalSessionActionRequest{
		{ActionID: "list_local_config"},
		{ActionID: "test_host", HostID: "h-1"},
		{ActionID: "test_host", HostID: "h-1", Text: `{"hostId":"h-1","address":"198.51.100.1","port":22,"user":"ops"}`},
	}
	for _, actionReq := range legacyReqs {
		raw, err := json.Marshal(actionReq)
		if err != nil {
			t.Fatal(err)
		}
		_, callErr := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "page-legacy-check",
			Method:    pluginapi.TerminalSessionRPCAction,
			Args:      raw,
		})
		if callErr == nil {
			t.Fatalf("legacy action %q must be rejected", actionReq.ActionID)
		}
		var pErr *pluginapi.Error
		if !errors.As(callErr, &pErr) || pErr.Code != pluginapi.CodeUnsupported {
			t.Fatalf("legacy action %q must return CodeUnsupported, got %v", actionReq.ActionID, callErr)
		}
	}
	if forbiddenCapCalls != 0 {
		t.Fatalf("legacy actions must not call CapSSH, got %d calls", forbiddenCapCalls)
	}

	// 确认 ask_ai 仍保留正常的聊天草稿 DraftText 语义。
	askRaw, err := json.Marshal(pluginapi.TerminalSessionActionRequest{
		ActionID: viewActionAskAI,
		Text:     "oom-killer triggered",
	})
	if err != nil {
		t.Fatal(err)
	}
	askResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "page-legacy-check",
		Method:    pluginapi.TerminalSessionRPCAction,
		Args:      askRaw,
	})
	if err != nil {
		t.Fatalf("ask_ai action failed: %v", err)
	}
	var act pluginapi.TerminalSessionActionResponse
	if err := json.Unmarshal(askResp.Result, &act); err != nil || !act.OK || !strings.Contains(act.DraftText, "oom-killer triggered") {
		t.Fatalf("ask_ai must preserve DraftText chat draft, got %+v err=%v", act, err)
	}
}
