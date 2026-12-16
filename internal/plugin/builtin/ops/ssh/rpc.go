// rpc.go 实现 terminal_session.* 全部 17 类强类型 ui.rpc 处理器、宿主特权引擎委托与脱敏状态事件广播。
package ssh

import (
	"context"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	eventConnected        = "terminal_session.connected"
	eventDisconnected     = "terminal_session.disconnected"
	eventHostSaved        = "terminal_session.host_saved"
	eventHostRemoved      = "terminal_session.host_removed"
	eventHostUpdated      = "terminal_session.host_updated"
	eventHostKeyUnknown   = "terminal_session.host_key_unknown"
	eventHostKeyTrusted   = "terminal_session.host_key_trusted"
	eventHostsImported    = "terminal_session.hosts_imported"
	eventApprovalResolved = "terminal_session.approval_resolved"
	eventTransferUpdated  = "terminal_session.transfer_updated"
	eventTransferCanceled = "terminal_session.transfer_cancelled"
	eventSFTPChanged      = "terminal_session.sftp_changed"
	eventVisibility       = "terminal_session.visibility"
	eventFocusSession     = "terminal_session.focus_session"
	eventRefresh          = "terminal_session.refresh"
	eventSettingsUpdated  = "terminal_session.settings_updated"

	viewActionSelectSession = "select_session"
	viewActionFocusSession  = "focus_session"
	viewActionAskAI         = "ask_ai"
	viewActionRefresh       = "refresh"
	viewActionSetSearch     = "set_search"
	viewActionFilterGroup   = "filter_group"
)

func (p *sshPlugin) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	targetHost := p.resolveHost(host)
	if resp, handled, err := pluginsdk.DispatchTerminalSessionRPC(ctx, req, targetHost, p.terminalSessionHandlers()); handled {
		return resp, err
	}
	return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "unknown ui rpc method")
}

func (p *sshPlugin) terminalSessionHandlers() pluginsdk.TerminalSessionRPCHandlers {
	return pluginsdk.TerminalSessionRPCHandlers{
		State:           p.rpcState,
		Connect:         p.rpcConnect,
		Disconnect:      p.rpcDisconnect,
		SaveHost:        p.rpcSaveHost,
		RemoveHost:      p.rpcRemoveHost,
		ToggleFavorite:  p.rpcToggleFavorite,
		TrustHostKey:    p.rpcTrustHostKey,
		ImportHosts:     p.rpcImportHosts,
		ResolveApproval: p.rpcResolveApproval,
		SFTPList:        p.rpcSFTPList,
		SFTPUpload:      p.rpcSFTPUpload,
		SFTPDownload:    p.rpcSFTPDownload,
		SFTPRename:      p.rpcSFTPRename,
		SFTPDelete:      p.rpcSFTPDelete,
		SFTPCancel:      p.rpcSFTPCancel,
		Visibility:      p.rpcVisibility,
		Action:          p.rpcAction,
	}
}

func (p *sshPlugin) rpcState(
	ctx context.Context,
	req pluginapi.TerminalSessionStateRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionStateResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = defaultSessionsHostLimit
	}
	if limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	sshCli := host.SSH()

	hostsResp, err := sshCli.ListHosts(ctx, pluginapi.SSHHostListRequest{
		Group:  req.Group,
		Query:  req.Query,
		Offset: req.Offset,
		Limit:  limit,
	})
	if err != nil {
		return pluginapi.TerminalSessionStateResponse{}, err
	}
	sessResp, err := sshCli.ListSessions(ctx)
	if err != nil {
		return pluginapi.TerminalSessionStateResponse{}, err
	}
	apprResp, err := sshCli.ListApprovals(ctx)
	if err != nil {
		return pluginapi.TerminalSessionStateResponse{}, err
	}
	xferResp, err := sshCli.ListTransfers(ctx, pluginapi.SSHTransferListRequest{
		ConnectionID: req.ConnectionID,
	})
	if err != nil {
		return pluginapi.TerminalSessionStateResponse{}, err
	}

	p.mu.Lock()
	activeConn := selectActiveConnection(req.ConnectionID, p.activeConnID, sessResp.Sessions)
	p.activeConnID = activeConn
	metricsPaused := !p.metricsActive
	p.mu.Unlock()

	p.syncApprovalBadge(ctx, host, len(apprResp.Approvals))

	recoveredNotice := strings.TrimSpace(hostsResp.RecoveredNotice)
	if strings.HasPrefix(recoveredNotice, "ssh-hosts.vault.bad-") {
		recoveredNotice = textsForLocale(p.currentLocale(host)).msgVaultRecovered
	}

	return pluginapi.TerminalSessionStateResponse{
		Hosts:              hostsResp.Items,
		Groups:             hostsResp.Groups,
		TotalHosts:         hostsResp.Total,
		Sessions:           sessResp.Sessions,
		Approvals:          apprResp.Approvals,
		Transfers:          xferResp.Transfers,
		ActiveConnectionID: activeConn,
		MetricsPaused:      metricsPaused,
		RecoveredNotice:    recoveredNotice,
	}, nil
}

func (p *sshPlugin) rpcConnect(
	ctx context.Context,
	req pluginapi.SSHConnectRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHConnectResponse, error) {
	resp, err := host.SSH().Connect(ctx, req)
	if err != nil {
		return pluginapi.SSHConnectResponse{}, err
	}
	if resp.HostKeyUnknown {
		// 仅发送嵌套 hostKeyUnknown，严禁在顶层裸放 addr/fingerprint 造成视图误判。
		_ = p.publishTerminalEvent(ctx, host, eventHostKeyUnknown, map[string]any{
			"hostKeyUnknown": map[string]any{
				"hostId":      req.HostID,
				"addr":        resp.Addr,
				"keyType":     resp.KeyType,
				"fingerprint": resp.Fingerprint,
			},
		})
		return resp, nil
	}

	p.mu.Lock()
	p.activeConnID = resp.Session.ConnectionID
	shouldActivate := p.pageVisible && (p.pageFocused || !p.settings.AutoPauseMetricsOnBlur)
	p.mu.Unlock()

	if shouldActivate {
		_ = p.setMetricsActive(ctx, host, true, resp.Session.ConnectionID)
	}
	_ = p.publishTerminalEvent(ctx, host, eventConnected, map[string]any{
		"activeConnectionId": resp.Session.ConnectionID,
		"session":            resp.Session,
		"refresh":            true,
	})
	return resp, nil
}

func (p *sshPlugin) rpcDisconnect(
	ctx context.Context,
	req pluginapi.SSHDisconnectRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().Disconnect(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	p.mu.Lock()
	if p.activeConnID == req.ConnectionID {
		p.activeConnID = ""
	}
	p.mu.Unlock()

	p.refreshApprovalBadge(ctx, host)
	txt := textsForLocale(p.currentLocale(host))
	_ = p.publishTerminalEvent(ctx, host, eventDisconnected, map[string]any{
		"disconnectedConnectionId": req.ConnectionID,
		"refresh":                  true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgDisconnected,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcSaveHost(
	ctx context.Context,
	req pluginapi.SSHHostSaveRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHHostView, error) {
	// 密码仅透传至宿主特权引擎加密入库，后续广播严格只使用脱敏 SSHHostView。
	saved, err := host.SSH().SaveHost(ctx, req)
	if err != nil {
		return pluginapi.SSHHostView{}, err
	}
	_ = p.publishTerminalEvent(ctx, host, eventHostSaved, map[string]any{
		"host":    saved,
		"refresh": true,
	})
	return saved, nil
}

func (p *sshPlugin) rpcRemoveHost(
	ctx context.Context,
	req pluginapi.SSHHostRemoveRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().RemoveHost(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	txt := textsForLocale(p.currentLocale(host))
	_ = p.publishTerminalEvent(ctx, host, eventHostRemoved, map[string]any{
		"removedHostId": req.HostID,
		"refresh":       true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgHostRemoved,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcToggleFavorite(
	ctx context.Context,
	req pluginapi.SSHHostFavoriteRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHHostView, error) {
	updated, err := host.SSH().ToggleFavorite(ctx, req)
	if err != nil {
		return pluginapi.SSHHostView{}, err
	}
	_ = p.publishTerminalEvent(ctx, host, eventHostUpdated, map[string]any{
		"host":    updated,
		"refresh": true,
	})
	return updated, nil
}

func (p *sshPlugin) rpcTrustHostKey(
	ctx context.Context,
	req pluginapi.SSHTrustHostKeyRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().TrustHostKey(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	txt := textsForLocale(p.currentLocale(host))
	// 仅下发 clearTofu + refresh，严禁携带裸 addr/fingerprint 导致界面重弹 TOFU 条。
	_ = p.publishTerminalEvent(ctx, host, eventHostKeyTrusted, map[string]any{
		"clearTofu": true,
		"refresh":   true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgHostKeyTrusted,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcImportHosts(
	ctx context.Context,
	req pluginapi.SSHHostImportRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHHostImportResponse, error) {
	resp, err := host.SSH().ImportHosts(ctx, req)
	if err != nil {
		return pluginapi.SSHHostImportResponse{}, err
	}
	if req.Commit && resp.Imported > 0 {
		_ = p.publishTerminalEvent(ctx, host, eventHostsImported, map[string]any{
			"imported":   resp.Imported,
			"skipped":    resp.Skipped,
			"validCount": resp.ValidCount,
			"refresh":    true,
		})
	}
	return resp, nil
}

func (p *sshPlugin) rpcResolveApproval(
	ctx context.Context,
	req pluginapi.SSHApprovalResolveRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().ResolveApproval(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	p.refreshApprovalBadge(ctx, host)
	txt := textsForLocale(p.currentLocale(host))
	msg := txt.msgApprovalRejected
	if req.Approved {
		msg = txt.msgApprovalApproved
	}
	_ = p.publishTerminalEvent(ctx, host, eventApprovalResolved, map[string]any{
		"approvalId": req.ApprovalID,
		"approved":   req.Approved,
		"refresh":    true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: msg,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcSFTPList(
	ctx context.Context,
	req pluginapi.SSHFileListRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHFileListResponse, error) {
	return host.SSH().ListFiles(ctx, req)
}

func (p *sshPlugin) rpcSFTPUpload(
	ctx context.Context,
	req pluginapi.SSHUploadRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHTransferView, error) {
	xfer, err := host.SSH().Upload(ctx, req)
	if err != nil {
		return pluginapi.SSHTransferView{}, err
	}
	_ = p.publishTerminalEvent(ctx, host, eventTransferUpdated, map[string]any{
		"transfer": xfer,
		"refresh":  true,
	})
	return xfer, nil
}

func (p *sshPlugin) rpcSFTPDownload(
	ctx context.Context,
	req pluginapi.SSHDownloadRequest,
	host *pluginsdk.Host,
) (pluginapi.SSHTransferView, error) {
	xfer, err := host.SSH().Download(ctx, req)
	if err != nil {
		return pluginapi.SSHTransferView{}, err
	}
	_ = p.publishTerminalEvent(ctx, host, eventTransferUpdated, map[string]any{
		"transfer": xfer,
		"refresh":  true,
	})
	return xfer, nil
}

func (p *sshPlugin) rpcSFTPRename(
	ctx context.Context,
	req pluginapi.SSHRenameRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().Rename(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	txt := textsForLocale(p.currentLocale(host))
	_ = p.publishTerminalEvent(ctx, host, eventSFTPChanged, map[string]any{
		"connectionId": req.ConnectionID,
		"sftpRefresh":  true,
		"refresh":      true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgRenamed,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcSFTPDelete(
	ctx context.Context,
	req pluginapi.SSHDeleteRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().Delete(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	txt := textsForLocale(p.currentLocale(host))
	_ = p.publishTerminalEvent(ctx, host, eventSFTPChanged, map[string]any{
		"connectionId": req.ConnectionID,
		"sftpRefresh":  true,
		"refresh":      true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgDeleted,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcSFTPCancel(
	ctx context.Context,
	req pluginapi.SSHCancelTransferRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := host.SSH().CancelTransfer(ctx, req); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}
	txt := textsForLocale(p.currentLocale(host))
	_ = p.publishTerminalEvent(ctx, host, eventTransferCanceled, map[string]any{
		"transferId": req.TransferID,
		"refresh":    true,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Message: txt.msgTransferCancelled,
		Refresh: true,
	}, nil
}

func (p *sshPlugin) rpcVisibility(
	ctx context.Context,
	req pluginapi.TerminalSessionVisibilityRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	if err := p.applyMetricsVisibility(ctx, host, visibilityState{
		Visible:      req.Visible,
		Focused:      req.Focused,
		ConnectionID: req.ConnectionID,
	}); err != nil {
		return pluginapi.TerminalSessionActionResponse{}, err
	}

	p.mu.Lock()
	active := p.metricsActive
	connID := p.activeConnID
	p.mu.Unlock()

	_ = p.publishTerminalEvent(ctx, host, eventVisibility, map[string]any{
		"visible":       req.Visible,
		"focused":       req.Focused,
		"metricsActive": active,
		"metricsPaused": !active,
		"connectionId":  connID,
	})
	return pluginapi.TerminalSessionActionResponse{
		OK:      true,
		Refresh: false,
	}, nil
}

func (p *sshPlugin) rpcAction(
	ctx context.Context,
	req pluginapi.TerminalSessionActionRequest,
	host *pluginsdk.Host,
) (pluginapi.TerminalSessionActionResponse, error) {
	txt := textsForLocale(p.currentLocale(host))
	switch strings.TrimSpace(req.ActionID) {
	case viewActionSelectSession, viewActionFocusSession:
		connID := strings.TrimSpace(req.ConnectionID)
		if connID == "" {
			return pluginapi.TerminalSessionActionResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "connectionId is required")
		}
		p.mu.Lock()
		p.activeConnID = connID
		active := p.metricsActive
		p.mu.Unlock()
		if active {
			_ = p.setMetricsActive(ctx, host, true, connID)
		}
		_ = p.publishTerminalEvent(ctx, host, eventFocusSession, map[string]any{
			"activeConnectionId": connID,
			"refresh":            true,
		})
		return pluginapi.TerminalSessionActionResponse{
			OK:            true,
			OpenSessionID: connID,
			Refresh:       true,
		}, nil

	case viewActionAskAI:
		hostName, user, addr := p.resolveAskAITarget(ctx, host, req)
		draft := buildAskAIDraft(txt, req.ConnectionID, hostName, user, addr, req.Text)
		return pluginapi.TerminalSessionActionResponse{
			OK:        true,
			DraftText: draft,
		}, nil

	case viewActionRefresh:
		_ = p.publishTerminalEvent(ctx, host, eventRefresh, map[string]any{
			"reason":  "manual",
			"refresh": true,
		})
		return pluginapi.TerminalSessionActionResponse{
			OK:      true,
			Message: txt.msgRefreshed,
			Refresh: true,
		}, nil

	case viewActionSetSearch, viewActionFilterGroup:
		return pluginapi.TerminalSessionActionResponse{
			OK:      true,
			Refresh: true,
		}, nil

	case viewActionListLocalConfig, viewActionImportLocalConfig, viewActionTestHost, viewActionSFTPMkdir:
		return p.handleExtraViewAction(ctx, req, host)

	default:
		return pluginapi.TerminalSessionActionResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported terminal_session action")
	}
}

func selectActiveConnection(preferred, current string, sessions []pluginapi.SSHConnectionRef) string {
	hasConn := func(id string) bool {
		if id == "" {
			return false
		}
		for _, s := range sessions {
			if s.ConnectionID == id {
				return true
			}
		}
		return false
	}
	if id := strings.TrimSpace(preferred); hasConn(id) {
		return id
	}
	if id := strings.TrimSpace(current); hasConn(id) {
		return id
	}
	for _, s := range sessions {
		if s.Connected {
			return s.ConnectionID
		}
	}
	if len(sessions) > 0 {
		return sessions[0].ConnectionID
	}
	return ""
}

func (p *sshPlugin) resolveAskAITarget(
	ctx context.Context,
	host *pluginsdk.Host,
	req pluginapi.TerminalSessionActionRequest,
) (hostName, user, addr string) {
	cid := strings.TrimSpace(req.ConnectionID)
	if cid != "" && host != nil {
		if resp, err := host.SSH().ListSessions(ctx); err == nil {
			for _, s := range resp.Sessions {
				if s.ConnectionID == cid {
					hostName = strings.TrimSpace(s.HostName)
					user = strings.TrimSpace(s.User)
					addr = strings.TrimSpace(s.Addr)
					break
				}
			}
		}
	}
	if req.Params != nil {
		hostName = firstNonEmpty(hostName, req.Params["hostName"])
		user = firstNonEmpty(user, req.Params["user"])
		addr = firstNonEmpty(addr, req.Params["addr"])
	}
	return hostName, user, addr
}

func buildAskAIDraft(txt sshTexts, connID, hostName, user, addr, excerpt string) string {
	var b strings.Builder
	cid := strings.TrimSpace(connID)
	hn := strings.TrimSpace(hostName)
	endpoint := ""
	if u, a := strings.TrimSpace(user), strings.TrimSpace(addr); u != "" && a != "" {
		endpoint = u + "@" + a
	} else if a := strings.TrimSpace(addr); a != "" {
		endpoint = a
	}
	switch {
	case cid != "" && (hn != "" || endpoint != ""):
		target := strings.TrimSpace(strings.Join([]string{hn, endpoint}, " "))
		if hn != "" && endpoint != "" {
			target = fmt.Sprintf("%s，%s", hn, endpoint)
			if txt.english {
				target = fmt.Sprintf("%s, %s", hn, endpoint)
			}
		}
		if txt.english {
			fmt.Fprintf(&b, "Please analyze the following sanitized SSH terminal output (host %s, session_id=%s):\n\n", target, cid)
		} else {
			fmt.Fprintf(&b, "请结合当前 SSH 终端上下文（主机 %s，session_id=%s）帮我分析以下脱敏输出：\n\n", target, cid)
		}
	case cid != "":
		if txt.english {
			fmt.Fprintf(&b, "Please analyze the following sanitized SSH terminal output (session_id=%s):\n\n", cid)
		} else {
			fmt.Fprintf(&b, "请结合当前 SSH 终端会话（session_id=%s）分析以下脱敏输出：\n\n", cid)
		}
	case txt.english:
		b.WriteString("Please analyze the following sanitized SSH terminal output:\n\n")
	default:
		b.WriteString("请分析以下脱敏后的 SSH 终端输出：\n\n")
	}
	clean := sanitizeMultiline(excerpt, pluginapi.MaxViewTextBytes-512)
	if clean != "" {
		b.WriteString("```text\n")
		b.WriteString(clean)
		b.WriteString("\n```")
	}
	return b.String()
}
