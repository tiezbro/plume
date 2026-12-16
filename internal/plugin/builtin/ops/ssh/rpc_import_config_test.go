// rpc_import_config_test.go 验证 import_local_config 动作转发 auto 认证与密钥/跳板字段，及导入/跳过/空结果文案。
package ssh

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestHandleImportLocalConfigActionMessagesAndFields(t *testing.T) {
	var gotRows []pluginapi.SSHHostImportRow
	var localHosts []pluginapi.SSHLocalConfigHost
	var impResp pluginapi.SSHHostImportResponse

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case pluginapi.SSHActionListLocalConfig:
				return marshalCapData(t, pluginapi.SSHLocalConfigListResponse{Hosts: localHosts}), nil
			case pluginapi.SSHActionImportHosts:
				var in pluginapi.SSHHostImportRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					t.Fatal(err)
				}
				gotRows = in.Rows
				return marshalCapData(t, impResp), nil
			default:
				return pluginapi.CapabilityResult{}, nil
			}
		}),
	)

	callImport := func() pluginapi.TerminalSessionActionResponse {
		t.Helper()
		raw, err := json.Marshal(pluginapi.TerminalSessionActionRequest{ActionID: viewActionImportLocalConfig})
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: "side-1",
			Method:    pluginapi.TerminalSessionRPCAction,
			Args:      raw,
		})
		if err != nil {
			t.Fatalf("CallUIRPC failed: %v", err)
		}
		var out pluginapi.TerminalSessionActionResponse
		if err := json.Unmarshal(res.Result, &out); err != nil {
			t.Fatalf("unmarshal response failed: %v raw=%s", err, string(res.Result))
		}
		return out
	}

	// 1. 正常导入无密码 auto 主机且透传 IdentityFile / ProxyJump。
	localHosts = []pluginapi.SSHLocalConfigHost{
		{Alias: "prod", HostName: "10.0.0.10", Port: 2222, User: "ubuntu", IdentityFile: "~/.ssh/id_ed25519", ProxyJump: "bastion"},
		{Alias: "dup", HostName: "10.0.0.11", Port: 22, User: "ops", Duplicate: true},
	}
	impResp = pluginapi.SSHHostImportResponse{Imported: 1, Skipped: 0}
	r1 := callImport()
	if !r1.OK || !r1.Refresh || !strings.Contains(r1.Message, "1") {
		t.Fatalf("期望导入 1 台并刷新: %+v", r1)
	}
	if len(gotRows) != 1 || gotRows[0].AuthType != "auto" || gotRows[0].Password != "" ||
		gotRows[0].KeyPath != "~/.ssh/id_ed25519" || gotRows[0].ProxyJump != "bastion" {
		t.Fatalf("转发给 ImportHosts 的字段不完整: %+v", gotRows)
	}

	// 2. 全部跳过时明确提示“已存在或被跳过”且不触发无效刷新。
	impResp = pluginapi.SSHHostImportResponse{Imported: 0, Skipped: 2}
	r2 := callImport()
	if !r2.OK || r2.Refresh || !strings.Contains(r2.Message, "2") || strings.Contains(r2.Message, "已导入 0") {
		t.Fatalf("全部跳过应返回清晰文案且 Refresh=false: %+v", r2)
	}

	// 3. 部分导入部分跳过同时汇报两数。
	impResp = pluginapi.SSHHostImportResponse{Imported: 2, Skipped: 1}
	r3 := callImport()
	if !r3.OK || !r3.Refresh || !strings.Contains(r3.Message, "2") || !strings.Contains(r3.Message, "1") {
		t.Fatalf("部分跳过应同时包含导入与跳过数量: %+v", r3)
	}

	// 4. 无可导入新主机。
	localHosts = []pluginapi.SSHLocalConfigHost{{Alias: "dup", HostName: "10.0.0.11", Port: 22, User: "ops", Duplicate: true}}
	r4 := callImport()
	if !r4.OK || r4.Refresh || r4.Message == "" {
		t.Fatalf("无新主机应返回提示文案: %+v", r4)
	}
}
