// host_key_retry_test.go 验证主舞台 HostKey 变更重试直调 ssh.test_host、单次解码并执行 Replace=true 信任与重连。
package ssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func TestSSHReplaceChangedHostKeyUsesSSHTestHostRPC(t *testing.T) {
	h := newFakeSSHPageHarness("win-hostkey-retry")

	var (
		testReqs       []pluginapi.SSHTestHostRequest
		trustedReqs    []pluginapi.SSHTrustHostKeyRequest
		actionHits     int
		connectAttempt int
		failTestHost   bool
	)

	h.rpcHandler = func(method string, args json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				Hosts: []pluginapi.SSHHostView{
					{ID: "h-changed", Name: "edge-09", Address: "198.51.100.9", Port: 22, User: "ops"},
				},
				TotalHosts: 1,
			}), nil
		case pluginapi.TerminalSessionRPCAction:
			actionHits++
			return nil, errors.New("hostKey retry must not call terminal_session.action")
		case rpcMethodSSHTestHost:
			var req pluginapi.SSHTestHostRequest
			dec := json.NewDecoder(bytes.NewReader(args))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				t.Fatalf("decode ssh.test_host args failed: %v raw=%s", err, string(args))
			}
			if err := dec.Decode(&struct{}{}); err != io.EOF {
				t.Fatalf("unexpected trailing data in ssh.test_host args: %v", err)
			}
			testReqs = append(testReqs, req)
			if failTestHost {
				return nil, errors.New("probe host unreachable")
			}
			return marshalJSON(pluginapi.SSHTestHostResponse{
				OK:                  false,
				HostKeyMismatch:     true,
				ExpectedFingerprint: "SHA256:oldfp111",
				Addr:                "198.51.100.9:22",
				KeyType:             "ssh-ed25519",
				Fingerprint:         "SHA256:rotatedkey999",
				Message:             "host key changed",
			}), nil
		case pluginapi.TerminalSessionRPCTrustHostKey:
			var req pluginapi.SSHTrustHostKeyRequest
			if err := json.Unmarshal(args, &req); err != nil {
				t.Fatalf("decode trust_host_key args failed: %v", err)
			}
			trustedReqs = append(trustedReqs, req)
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		case pluginapi.TerminalSessionRPCConnect:
			var req pluginapi.SSHConnectRequest
			if err := json.Unmarshal(args, &req); err != nil {
				t.Fatalf("decode connect args failed: %v", err)
			}
			connectAttempt++
			if connectAttempt == 1 {
				return nil, errors.New("host key fingerprint mismatch for 198.51.100.9:22")
			}
			return marshalJSON(pluginapi.SSHConnectResponse{
				Session: pluginapi.SSHConnectionRef{
					ConnectionID: "conn-reconnected",
					HostID:       req.HostID,
					HostName:     "edge-09",
					User:         "ops",
					Addr:         "198.51.100.9:22",
					Connected:    true,
				},
			}), nil
		default:
			return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
		}
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1100, 760, func() {
		BuildPage(h.view(), h.deps())
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	ws := sshWorkspaces["win:win-hostkey-retry"]
	ws.RequestConnectHost("h-changed", true)
	tt.Frame()

	if !tt.HasText("host key fingerprint mismatch") || !tt.HasText(m.SshHostReplaceKeyReconnect()) {
		t.Fatalf("指纹变更错误应展示替换公钥并重连按钮，texts=%v", tt.Texts())
	}

	// 1. 先验证 ssh.test_host 探活失败路径：保留错误提示且不调用 trust_host_key。
	failTestHost = true
	if err := tt.Click(m.SshHostReplaceKeyReconnect()); err != nil {
		t.Fatalf("点击替换公钥并重连失败: %v", err)
	}
	tt.Frame()
	if len(testReqs) != 1 || testReqs[0].HostID != "h-changed" || len(trustedReqs) != 0 {
		t.Fatalf("探活失败时应仅发出 ssh.test_host 且不信任旧指纹: testReqs=%+v trustedReqs=%+v", testReqs, trustedReqs)
	}
	if !tt.HasText("probe host unreachable") {
		t.Fatalf("探活错误应展示在横幅中，texts=%v", tt.Texts())
	}

	// 2. 再次触发指纹变更错误后点击替换公钥并重连：直调 ssh.test_host -> trust_host_key(Replace=true) -> connect 恢复终端。
	failTestHost = false
	connectAttempt = 0
	ws.RequestConnectHost("h-changed", true)
	tt.Frame()
	if err := tt.Click(m.SshHostReplaceKeyReconnect()); err != nil {
		t.Fatalf("二次点击替换公钥并重连失败: %v", err)
	}
	tt.Frame()

	if actionHits != 0 {
		t.Fatalf("HostKey 变更探活绝不得调用 terminal_session.action，hits=%d", actionHits)
	}
	if len(testReqs) != 2 || testReqs[1].HostID != "h-changed" {
		t.Fatalf("二次探活应向 ssh.test_host 传入 hostId=h-changed，got=%+v", testReqs)
	}
	if len(trustedReqs) != 1 || !trustedReqs[0].Replace ||
		trustedReqs[0].HostID != "h-changed" ||
		trustedReqs[0].Addr != "198.51.100.9:22" ||
		trustedReqs[0].KeyType != "ssh-ed25519" ||
		trustedReqs[0].Fingerprint != "SHA256:rotatedkey999" {
		t.Fatalf("替换公钥信任请求不符: %+v", trustedReqs)
	}
	if !tt.HasText("TERM:conn-reconnected") || tt.HasText("host key fingerprint mismatch") {
		t.Fatalf("替换公钥重连后应挂载新终端并清空错误，texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}
