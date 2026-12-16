// rpc_hosts.go 处理本机 ~/.ssh/config 发现导入、主机测试连接与 SFTP 新建目录等扩展视图动作。
package ssh

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	viewActionListLocalConfig   = "list_local_config"
	viewActionImportLocalConfig = "import_local_config"
	viewActionTestHost          = "test_host"
	viewActionSFTPMkdir         = "sftp_mkdir"
)

func (p *sshPlugin) handleExtraViewAction(
	ctx context.Context,
	req pluginapi.TerminalSessionActionRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	switch strings.TrimSpace(req.ActionID) {
	case viewActionListLocalConfig:
		resp, err := host.SSH().ListLocalConfig(ctx)
		if err != nil {
			return pluginapi.TerminalSessionActionResponse{}, err
		}
		raw, _ := json.Marshal(resp)
		return pluginapi.TerminalSessionActionResponse{OK: true, DraftText: string(raw)}, nil

	case viewActionImportLocalConfig:
		return p.handleImportLocalConfigAction(ctx, req, host)

	case viewActionTestHost:
		return p.handleTestHostAction(ctx, req, host)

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

func (p *sshPlugin) handleTestHostAction(
	ctx context.Context,
	req pluginapi.TerminalSessionActionRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	testReq := pluginapi.SSHTestHostRequest{HostID: strings.TrimSpace(req.HostID)}
	if strings.TrimSpace(req.Text) != "" {
		_ = json.Unmarshal([]byte(req.Text), &testReq)
		if testReq.HostID == "" {
			testReq.HostID = strings.TrimSpace(req.HostID)
		}
	} else if req.Params != nil {
		testReq.Address = strings.TrimSpace(req.Params["address"])
		if port, err := strconv.Atoi(strings.TrimSpace(req.Params["port"])); err == nil {
			testReq.Port = port
		}
		testReq.User = strings.TrimSpace(req.Params["user"])
		testReq.AuthType = strings.TrimSpace(req.Params["authType"])
		testReq.KeyPath = strings.TrimSpace(req.Params["keyPath"])
		testReq.ProxyJump = strings.TrimSpace(req.Params["proxyJump"])
	}
	res, err := host.SSH().TestHost(ctx, testReq)
	if err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	raw, _ := json.Marshal(res)
	return pluginapi.TerminalSessionActionResponse{
		OK:        res.OK,
		Message:   res.Message,
		DraftText: string(raw),
	}, nil
}
