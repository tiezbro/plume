// rpc_hosts.go 实现私有 ssh.test_host ui.rpc 处理器，以及本机 ~/.ssh/config 导入与 SFTP 新建目录等扩展视图动作。
package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	rpcMethodSSHTestHost = "ssh.test_host"

	viewActionImportLocalConfig = "import_local_config"
	viewActionSFTPMkdir         = "sftp_mkdir"
)

func (p *sshPlugin) handleExtraViewAction(
	ctx context.Context,
	req pluginapi.TerminalSessionActionRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	switch strings.TrimSpace(req.ActionID) {
	case viewActionImportLocalConfig:
		return p.handleImportLocalConfigAction(ctx, req, host)

	case viewActionSFTPMkdir:
		connID := strings.TrimSpace(req.ConnectionID)
		remotePath := strings.TrimSpace(req.Text)
		if remotePath == "" && req.Params != nil {
			remotePath = strings.TrimSpace(req.Params["remotePath"])
		}
		if err := host.SSH().Mkdir(ctx, pluginapi.SSHMkdirRequest{
			ConnectionID: connID,
			RemotePath:   remotePath,
		}); err != nil {
			return pluginapi.TerminalSessionActionResponse{}, err
		}
		_ = p.publishTerminalEvent(ctx, host, eventSFTPChanged, map[string]any{
			"connectionId": connID,
			"sftpRefresh":  true,
			"refresh":      true,
		})
		return pluginapi.TerminalSessionActionResponse{OK: true, Refresh: true}, nil

	default:
		return pluginapi.TerminalSessionActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported terminal_session action")
	}
}

func (p *sshPlugin) handleImportLocalConfigAction(
	ctx context.Context,
	req pluginapi.TerminalSessionActionRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	localResp, err := host.SSH().ListLocalConfig(ctx)
	if err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	allow := map[string]bool{}
	if req.Params != nil {
		if rawAliases := strings.TrimSpace(req.Params["aliases"]); rawAliases != "" {
			for _, a := range strings.Split(rawAliases, ",") {
				if t := strings.ToLower(strings.TrimSpace(a)); t != "" {
					allow[t] = true
				}
			}
		}
	}
	var rows []pluginapi.SSHHostImportRow
	for _, h := range localResp.Hosts {
		if h.Duplicate {
			continue
		}
		if len(allow) > 0 && !allow[strings.ToLower(h.Alias)] {
			continue
		}
		rows = append(rows, pluginapi.SSHHostImportRow{
			Name:      h.Alias,
			Address:   h.HostName,
			Port:      h.Port,
			User:      h.User,
			AuthType:  "auto",
			KeyPath:   h.IdentityFile,
			ProxyJump: h.ProxyJump,
			Group:     "SSH Config",
		})
	}
	if len(rows) == 0 {
		txt := textsForLocale(p.currentLocale(host))
		msg := "未在 ~/.ssh/config 中发现新的可导入主机"
		if txt.english {
			msg = "No new hosts found in ~/.ssh/config"
		}
		return pluginapi.TerminalSessionActionResponse{OK: true, Message: msg}, nil
	}
	impResp, err := host.SSH().ImportHosts(ctx, pluginapi.SSHHostImportRequest{
		Rows:   rows,
		Commit: true,
	})
	if err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	if impResp.Imported > 0 {
		_ = p.publishTerminalEvent(ctx, host, eventHostsImported, map[string]any{
			"imported":   impResp.Imported,
			"skipped":    impResp.Skipped,
			"validCount": impResp.ValidCount,
			"refresh":    true,
		})
	}
	txt := textsForLocale(p.currentLocale(host))
	var msg string
	switch {
	case impResp.Imported == 0 && impResp.Skipped > 0:
		msg = fmt.Sprintf("未导入新主机（%d 台已存在或被跳过）", impResp.Skipped)
		if txt.english {
			msg = fmt.Sprintf("No new hosts imported (%d already existed or skipped)", impResp.Skipped)
		}
	case impResp.Imported == 0:
		msg = "未在 ~/.ssh/config 中发现新的可导入主机"
		if txt.english {
			msg = "No new hosts found in ~/.ssh/config"
		}
	case impResp.Skipped > 0:
		msg = fmt.Sprintf("已从 ~/.ssh/config 导入 %d 台主机，跳过 %d 台", impResp.Imported, impResp.Skipped)
		if txt.english {
			msg = fmt.Sprintf("Imported %d host(s) from ~/.ssh/config (%d skipped)", impResp.Imported, impResp.Skipped)
		}
	default:
		msg = fmt.Sprintf("已从 ~/.ssh/config 导入 %d 台主机", impResp.Imported)
		if txt.english {
			msg = fmt.Sprintf("Imported %d host(s) from ~/.ssh/config", impResp.Imported)
		}
	}
	return pluginapi.TerminalSessionActionResponse{OK: true, Message: msg, Refresh: impResp.Imported > 0}, nil
}

// handleTestHostRPC 严格解码 ssh.test_host 参数并经 CapSSH 测试主机连通性，直接返回强类型 SSHTestHostResponse。
func (p *sshPlugin) handleTestHostRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	trimmed := bytes.TrimSpace(req.Args)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ssh.test_host args: empty payload")
	}

	var testReq pluginapi.SSHTestHostRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&testReq); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ssh.test_host args: "+err.Error())
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ssh.test_host args: trailing data")
	}

	testReq.HostID = strings.TrimSpace(testReq.HostID)
	testReq.Address = strings.TrimSpace(testReq.Address)
	testReq.User = strings.TrimSpace(testReq.User)
	testReq.AuthType = strings.TrimSpace(testReq.AuthType)
	testReq.KeyPath = strings.TrimSpace(testReq.KeyPath)
	testReq.ProxyJump = strings.TrimSpace(testReq.ProxyJump)

	res, err := host.SSH().TestHost(ctx, testReq)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}
