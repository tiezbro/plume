// tools.go 实现 ssh_sessions 与 ssh_run 两个 Agent 工具及 InterceptModelContext 运维助手提示段注入。
package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	defaultSessionsHostLimit = 50
	maxToolJSONBytes         = 220 * 1024
	promptSectionRoleID      = "ssh:ops-assistant-role"
	promptSectionSessionsID  = "ssh:live-sessions"
	unknownNoRetryWarning    = "Outcome is UNKNOWN (remote command may still be running or partially applied). NEVER automatically retry; confirm with the operator and inspect remote state first."
)

// PromptSection 是面向宿主 InterceptModelContext Patch 的系统提示段结构（id/category/text）。
type PromptSection struct {
	ID       string `json:"id"`
	Category string `json:"category,omitempty"`
	Text     string `json:"text"`
}

// ModelContextPatch 描述 model.context 同步拦截返回的提示词增量补丁载荷。
type ModelContextPatch struct {
	RemoveSections []string        `json:"removeSections,omitempty"`
	AddSections    []PromptSection `json:"addSections,omitempty"`
}

type sshSessionsInput struct {
	Group  string `json:"group,omitempty"`
	Query  string `json:"query,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type sshSessionsToolOutput struct {
	ActiveSessions []pluginapi.SSHConnectionRef `json:"activeSessions"`
	SavedHosts     []pluginapi.SSHHostView      `json:"savedHosts"`
	Groups         []string                     `json:"groups,omitempty"`
	TotalHosts     int                          `json:"totalHosts"`
	Offset         int                          `json:"offset"`
	Limit          int                          `json:"limit"`
	HasMoreHosts   bool                         `json:"hasMoreHosts"`
}

type sshRunInput struct {
	SessionID    string `json:"session_id"`
	ConnectionID string `json:"connection_id"`
	Command      string `json:"command"`
	TimeoutSec   int    `json:"timeout_sec"`
}

type sshRunToolOutput struct {
	ConnectionID    string `json:"connectionId"`
	SessionID       string `json:"sessionId"`
	HostName        string `json:"hostName,omitempty"`
	User            string `json:"user,omitempty"`
	Addr            string `json:"addr,omitempty"`
	ProposedCommand string `json:"proposedCommand"`
	ExecutedCommand string `json:"executedCommand"`
	Edited          bool   `json:"edited,omitempty"`
	ExitCode        int    `json:"exitCode"`
	Output          string `json:"output"`
	Unknown         bool   `json:"unknown"`
	UnknownWhy      string `json:"unknownWhy,omitempty"`
	Warning         string `json:"warning,omitempty"`
	Denied          bool   `json:"denied"`
	DenyReason      string `json:"denyReason,omitempty"`
	Truncated       bool   `json:"truncated"`
	DurationMs      int64  `json:"durationMs"`
}

func (p *sshPlugin) isSSHAssistantSession(ctx context.Context, host *pluginsdk.Host, callID, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || host == nil {
		return false
	}
	payload, err := json.Marshal(map[string]string{"sessionId": sid})
	if err != nil {
		return false
	}
	// 因为 SSH 运维提示词与远端命令工具仅允许在专属隐藏助手会话内生效，所以查询失败一律按拒绝处理（fail-closed）。
	res, err := host.Capability(ctx, pluginapi.CapSessionsRead, "get", callID, sid, payload)
	if err != nil || len(bytes.TrimSpace(res.Data)) == 0 {
		return false
	}
	var env struct {
		Owner   string `json:"owner"`
		Session *struct {
			Owner string `json:"owner"`
		} `json:"session"`
	}
	if err := json.Unmarshal(res.Data, &env); err != nil {
		return false
	}
	owner := strings.TrimSpace(env.Owner)
	if env.Session != nil && strings.TrimSpace(env.Session.Owner) != "" {
		owner = strings.TrimSpace(env.Session.Owner)
	}
	return owner == AssistantOwnerID
}

func (p *sshPlugin) handleSessionsTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	targetHost := p.resolveHost(run.Host)
	if !p.isSSHAssistantSession(ctx, targetHost, run.Call.CallID, run.Call.SessionID) {
		return pluginapi.ToolResult{
			Content:    "ssh_sessions is restricted to the dedicated SSH Ops Assistant session (owner=plume.ssh)",
			IsError:    true,
			Uneventful: true,
		}, nil
	}
	var in sshSessionsInput
	if len(bytes.TrimSpace(run.Call.Input)) > 0 {
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{
				Content:    "invalid ssh_sessions arguments: " + err.Error(),
				IsError:    true,
				Uneventful: true,
			}, nil
		}
	}

	limit := in.Limit
	if limit <= 0 {
		limit = defaultSessionsHostLimit
	}
	if limit > pluginapi.MaxViewListLimit {
		limit = pluginapi.MaxViewListLimit
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}

	sshCli := run.SSH()
	sessResp, err := sshCli.ListSessions(ctx)
	if err != nil {
		return pluginapi.ToolResult{
			Content: "failed to list active SSH sessions: " + err.Error(),
			IsError: true,
		}, nil
	}
	hostsResp, err := sshCli.ListHosts(ctx, pluginapi.SSHHostListRequest{
		Group:  strings.TrimSpace(in.Group),
		Query:  strings.TrimSpace(in.Query),
		Offset: offset,
		Limit:  limit,
	})
	if err != nil {
		return pluginapi.ToolResult{
			Content: "failed to list saved SSH hosts: " + err.Error(),
			IsError: true,
		}, nil
	}

	payload := sshSessionsToolOutput{
		ActiveSessions: sessResp.Sessions,
		SavedHosts:     hostsResp.Items,
		Groups:         hostsResp.Groups,
		TotalHosts:     hostsResp.Total,
		Offset:         hostsResp.Offset,
		Limit:          hostsResp.Limit,
		HasMoreHosts:   hostsResp.HasMore,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	if len(raw) > maxToolJSONBytes {
		raw, err = json.Marshal(payload)
		if err != nil {
			return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
		}
	}
	details, _ := json.Marshal(map[string]any{
		"activeSessions": len(payload.ActiveSessions),
		"savedHosts":     len(payload.SavedHosts),
		"totalHosts":     payload.TotalHosts,
		"hasMoreHosts":   payload.HasMoreHosts,
	})
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: fmt.Sprintf("%d active SSH sessions, %d/%d saved hosts", len(payload.ActiveSessions), len(payload.SavedHosts), payload.TotalHosts),
		Details: details,
	}, nil
}

func (p *sshPlugin) handleRunTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	targetHost := p.resolveHost(run.Host)
	if !p.isSSHAssistantSession(ctx, targetHost, run.Call.CallID, run.Call.SessionID) {
		return pluginapi.ToolResult{
			Content:    "ssh_run is restricted to the dedicated SSH Ops Assistant session (owner=plume.ssh)",
			IsError:    true,
			Uneventful: true,
		}, nil
	}
	var in sshRunInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content:    "invalid ssh_run arguments: " + err.Error(),
			IsError:    true,
			Uneventful: true,
		}, nil
	}

	connID := firstNonEmpty(in.SessionID, in.ConnectionID)
	proposedCmd := strings.TrimSpace(in.Command)
	if connID == "" || proposedCmd == "" {
		return pluginapi.ToolResult{
			Content:    "session_id (or connection_id) and command are required",
			IsError:    true,
			Uneventful: true,
		}, nil
	}

	timeoutSec := in.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = p.currentSettings().DefaultTimeoutSec
	}
	if timeoutSec > MaxCommandTimeoutSec {
		timeoutSec = MaxCommandTimeoutSec
	}

	resp, err := run.SSH().Run(ctx, pluginapi.SSHRunRequest{
		ConnectionID: connID,
		Command:      proposedCmd,
		TimeoutSec:   timeoutSec,
		CallID:       run.Call.CallID,
	})
	p.refreshApprovalBadge(ctx, targetHost)
	if err != nil {
		return pluginapi.ToolResult{
			Content: "ssh_run failed: " + err.Error(),
			IsError: true,
		}, nil
	}

	out := buildSSHRunToolOutput(proposedCmd, resp)
	raw, err := marshalBoundedRunOutput(&out, maxToolJSONBytes)
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}

	summary := formatSSHRunSummary(out)
	isErr := out.Denied || out.Unknown || out.ExitCode != 0
	return pluginapi.ToolResult{
		Content: string(raw),
		Summary: summary,
		Details: raw,
		IsError: isErr,
	}, nil
}

func buildSSHRunToolOutput(fallbackProposed string, resp pluginapi.SSHRunResponse) sshRunToolOutput {
	proposed := strings.TrimSpace(resp.ProposedCommand)
	if proposed == "" {
		proposed = fallbackProposed
	}
	executed := strings.TrimSpace(resp.ExecutedCommand)
	if executed == "" && !resp.Denied {
		executed = proposed
	}
	out := sshRunToolOutput{
		ConnectionID:    resp.ConnectionID,
		SessionID:       resp.ConnectionID,
		HostName:        resp.HostName,
		User:            resp.User,
		Addr:            resp.Addr,
		ProposedCommand: proposed,
		ExecutedCommand: executed,
		Edited:          executed != "" && executed != proposed,
		ExitCode:        resp.ExitCode,
		Output:          resp.Output,
		Unknown:         resp.Unknown,
		UnknownWhy:      resp.UnknownWhy,
		Denied:          resp.Denied,
		DenyReason:      resp.DenyReason,
		Truncated:       resp.Truncated,
		DurationMs:      resp.DurationMs,
	}
	if out.Unknown {
		out.Warning = unknownNoRetryWarning
	}
	return out
}

func marshalBoundedRunOutput(out *sshRunToolOutput, maxBytes int) ([]byte, error) {
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(raw) <= maxBytes {
		return raw, nil
	}
	raw, err = json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if len(raw) <= maxBytes {
		return raw, nil
	}
	// 当输出导致整体 JSON 超出线协议上限时，按 UTF-8 边界截断 output 并标记 truncated=true。
	excess := len(raw) - maxBytes + 64
	if excess < len(out.Output) {
		out.Output = truncateUTF8Bytes(out.Output, len(out.Output)-excess)
	} else {
		out.Output = ""
	}
	out.Truncated = true
	return json.Marshal(out)
}

func formatSSHRunSummary(out sshRunToolOutput) string {
	target := firstNonEmpty(out.HostName, out.ConnectionID)
	switch {
	case out.Denied:
		return fmt.Sprintf("%s: ssh_run denied", target)
	case out.Unknown:
		why := firstNonEmpty(out.UnknownWhy, "unknown")
		return fmt.Sprintf("%s: ssh_run unknown (%s) - do not retry", target, why)
	default:
		return fmt.Sprintf("%s: exit %d", target, out.ExitCode)
	}
}

func (p *sshPlugin) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.HookInterceptResponse{}, err
	}
	targetHost := p.resolveHost(host)
	// 严格核验当前会话归属 plume.ssh；普通聊天会话或空会话直接返回空补丁，绝不泄露运维提示词与主机摘要。
	if !p.isSSHAssistantSession(ctx, targetHost, "", req.SessionID) {
		return pluginapi.HookInterceptResponse{}, nil
	}

	var sessions []pluginapi.SSHConnectionRef
	if targetHost != nil {
		if resp, err := targetHost.SSH().ListSessions(ctx); err == nil {
			sessions = resp.Sessions
		}
	}

	patch := buildSSHModelContextPatch(sessions)
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: rawPatch}, nil
}

func buildSSHModelContextPatch(sessions []pluginapi.SSHConnectionRef) ModelContextPatch {
	add := []PromptSection{
		{
			ID:       promptSectionRoleID,
			Category: "ssh",
			Text: "You are Plume's SSH Operations Assistant. " +
				"Always call `ssh_sessions` first to inspect active SSH sessions and saved hosts before calling `ssh_run`. " +
				"Never ask for, store, or echo passwords or private keys. " +
				"Every `ssh_run` invocation requires explicit human approval and the operator may edit the command before execution. " +
				"If `ssh_run` returns `unknown: true` (timeout, disconnect, or truncated output), NEVER automatically retry; explain the uncertainty and ask the operator to verify remote state first.",
		},
	}

	if len(sessions) > 0 {
		var b strings.Builder
		b.WriteString("Active SSH sessions (sanitized, no passwords):\n")
		for _, s := range sessions {
			groupSuffix := ""
			if g := strings.TrimSpace(s.Group); g != "" {
				groupSuffix = fmt.Sprintf(" group=%s", g)
			}
			fmt.Fprintf(
				&b,
				"- session_id=%s host_id=%s host=%s (%s@%s)%s connected=%v\n",
				s.ConnectionID, s.HostID, s.HostName, s.User, s.Addr, groupSuffix, s.Connected,
			)
		}
		add = append(add, PromptSection{
			ID:       promptSectionSessionsID,
			Category: "ssh",
			Text:     strings.TrimSpace(b.String()),
		})
	}

	return ModelContextPatch{
		RemoveSections: []string{promptSectionRoleID, promptSectionSessionsID},
		AddSections:    add,
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) == 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
