// manager_approvals.go 管理浏览器按工作区会话隔离的站点、本地单 HTML 文件与页面脚本（eval）审批白名单。
package browser

import (
	"fmt"
	"path/filepath"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
)

// ApproveOrigin 将已通过用户审批的 http/https 站点 origin 记入指定会话工作区的获批白名单。
func (m *Manager) ApproveOrigin(sessionID, rawURL string) {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	set := m.approvedOrigins[sid]
	if set == nil {
		set = map[string]struct{}{}
		m.approvedOrigins[sid] = set
	}
	set[origin] = struct{}{}
	m.mu.Unlock()
}

// IsOriginApproved 判断给定 URL 或 origin 是否已位于指定会话工作区的已获批站点集合中（兼容官方规范镜像站点）。
func (m *Manager) IsOriginApproved(sessionID, rawURL string) bool {
	_, origin, _, ok := NormalizeOrigin(rawURL)
	if !ok {
		return false
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.approvedOrigins[sid]
	if set == nil {
		return false
	}
	if _, allowed := set[origin]; allowed {
		return true
	}
	for approvedOrigin := range set {
		if isCanonicalMirrorOrigin(approvedOrigin, origin) {
			return true
		}
	}
	return false
}

// ApproveFile 将已通过用户审批的本地单 .html 规范绝对路径记入指定会话工作区的获批文件白名单。
func (m *Manager) ApproveFile(sessionID, localPath string) {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	set := m.approvedFiles[sid]
	if set == nil {
		set = map[string]struct{}{}
		m.approvedFiles[sid] = set
	}
	set[canon] = struct{}{}
	m.mu.Unlock()
}

// IsFileApproved 判断给定本地文件路径是否已位于指定会话工作区的已获批文件集合中。
func (m *Manager) IsFileApproved(sessionID, localPath string) bool {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return false
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.approvedFiles[sid]
	if set == nil {
		return false
	}
	_, allowed := set[canon]
	return allowed
}

// ApproveEvalOrigin 记录指定会话工作区内已允许执行页面脚本（eval）的站点标识（严格按工作区与 Origin 隔离，不跨会话持久化）。
func (m *Manager) ApproveEvalOrigin(sessionID, siteLabel string) {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	set := m.approvedEvalOrigins[sid]
	if set == nil {
		set = map[string]struct{}{}
		m.approvedEvalOrigins[sid] = set
	}
	set[key] = struct{}{}
	m.mu.Unlock()
}

// IsEvalApproved 判断指定会话工作区是否已授予目标站点（同一 Origin 或同一本地 HTML）会话级脚本执行授权。
func (m *Manager) IsEvalApproved(sessionID, siteLabel string) bool {
	key := normalizeEvalSiteKey(siteLabel)
	if key == "" {
		return false
	}
	sid := m.resolvePoolSID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.approvedEvalOrigins[sid]
	if set == nil {
		return false
	}
	if _, ok := set[key]; ok {
		return true
	}
	if _, _, _, isHTTP := NormalizeOrigin(key); isHTTP {
		for approved := range set {
			if isCanonicalMirrorOrigin(approved, key) {
				return true
			}
		}
	}
	return false
}

func normalizeEvalSiteKey(siteLabel string) string {
	trimmed := strings.TrimSpace(siteLabel)
	if trimmed == "" {
		return ""
	}
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin
	}
	return workspace.CanonicalizePath(trimmed)
}

// checkPageApproved 统一复核当前页面（http/https origin 或本地 .html 规范路径）是否处于会话已获批集合，
// 并返回用于审批与 TOCTOU 严格比对的规范页面标识（origin 或规范本地路径）。
func (m *Manager) checkPageApproved(sessionID, curURL, infoLocalPath string) (string, bool) {
	trimmed := strings.TrimSpace(curURL)
	if _, origin, _, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		return origin, m.IsOriginApproved(sessionID, origin)
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		if extracted, ok := extractFileURLPath(trimmed); ok {
			canon := workspace.CanonicalizePath(extracted)
			return canon, canon != "" && m.IsFileApproved(sessionID, canon)
		}
		return trimmed, false
	}
	if strings.TrimSpace(infoLocalPath) != "" && (trimmed == "" || strings.HasPrefix(lower, LocalScheme+"://")) {
		canon := workspace.CanonicalizePath(infoLocalPath)
		return canon, canon != "" && m.IsFileApproved(sessionID, canon)
	}
	return trimmed, false
}

func denyUnapprovedPage(info TabInfo, handle PageHandle, msg, summary string) agent.ToolOutput {
	if !info.ActiveForBot && handle != nil {
		handle.SetAgentMode(false)
	}
	return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: summary}
}

func isFullAccessInteractive(tc *agent.ToolContext) bool {
	return tc != nil && !tc.EffectiveReadOnly && agent.NormalizePermissionMode(tc.Permission) == agent.PermissionFull
}

func effectivePolicyOptions(opts ToolOptions, tc *agent.ToolContext) PolicyOptions {
	pol := PolicyOptions{HomeDir: opts.HomeDir, DataDir: opts.DataDir}
	if tc != nil {
		pol.CWD = tc.Scope.CWD
		pol.ExtraRoots = tc.Scope.ExtraRoots
		if strings.TrimSpace(pol.DataDir) == "" {
			pol.DataDir = tc.Scope.DataDir
		}
	}
	return pol
}

func effectiveWorkspaceScope(opts ToolOptions, tc *agent.ToolContext) workspace.Scope {
	var scope workspace.Scope
	if tc != nil {
		scope = tc.Scope
	}
	if strings.TrimSpace(scope.DataDir) == "" && strings.TrimSpace(opts.DataDir) != "" {
		scope.DataDir = opts.DataDir
	}
	return scope
}

func checkLocalFileReadPolicy(tc *agent.ToolContext, opts ToolOptions, localPath string) (allowed bool, blocked bool, denyReason string) {
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return false, true, "目标本地文件路径无效，已拦截。"
	}
	scope := effectiveWorkspaceScope(opts, tc)
	perm := approval.PermissionAuto
	if tc != nil {
		perm = approval.PermissionMode(agent.NormalizePermissionMode(tc.Permission))
	}
	if workspace.IsSecretPath(canon) {
		return false, true, fmt.Sprintf("目标文件 %s 命中机密凭据保护禁令，禁止通过浏览器访问。", filepath.Base(canon))
	}
	inScratch := workspace.IsScratchPath(scope.ScratchDirs, canon)
	if !inScratch && (workspace.IsDataDirPath(scope.DataDir, canon) || workspace.IsDataDirPath(opts.DataDir, canon)) {
		return false, true, "目标文件位于 Plume 受保护数据目录，禁止通过浏览器访问。"
	}
	readDec := approval.EvaluateRead(scope, canon, perm)
	if readDec.MustAskHuman {
		reason := readDec.Reason
		if strings.TrimSpace(reason) == "" {
			reason = "目标本地文件命中机密凭据保护禁令，禁止通过浏览器访问。"
		}
		return false, true, reason
	}
	if err := ValidateLocalHTMLReopen(canon, effectivePolicyOptions(opts, tc)); err != nil {
		return false, true, err.Error()
	}
	return !readDec.NeedAsk, false, ""
}

func checkPageApprovedForContext(mgr *Manager, tc *agent.ToolContext, opts ToolOptions, curURL, infoLocalPath string) (string, bool, string) {
	sid := sessionIDFromTC(tc)
	trimmed := strings.TrimSpace(curURL)
	fullAuto := isFullAccessInteractive(tc)
	if _, origin, host, isHTTP := NormalizeOrigin(trimmed); isHTTP {
		if IsCloudMetadataHost(host) {
			if mgr.IsOriginApproved(sid, origin) {
				return origin, true, ""
			}
			return origin, false, fmt.Sprintf("当前页面 %s 命中云元数据/SSRF 黑名单，禁止自动放行，请先通过 browser_open 显式审批。", origin)
		}
		if mgr.IsOriginApproved(sid, origin) {
			return origin, true, ""
		}
		if fullAuto {
			mgr.ApproveOrigin(sid, origin)
			return origin, true, ""
		}
		return origin, false, ""
	}
	lower := strings.ToLower(trimmed)
	localPath := ""
	if strings.HasPrefix(lower, "file://") {
		if extracted, ok := extractFileURLPath(trimmed); ok {
			localPath = extracted
		} else {
			return trimmed, false, ""
		}
	} else if strings.TrimSpace(infoLocalPath) != "" && (trimmed == "" || strings.HasPrefix(lower, LocalScheme+"://")) {
		localPath = infoLocalPath
	} else {
		return trimmed, false, ""
	}
	canon := workspace.CanonicalizePath(localPath)
	if canon == "" {
		return trimmed, false, ""
	}
	readAllowed, blocked, denyReason := checkLocalFileReadPolicy(tc, opts, canon)
	if blocked {
		return canon, false, denyReason
	}
	if mgr.IsFileApproved(sid, canon) {
		return canon, true, ""
	}
	if fullAuto && readAllowed {
		mgr.ApproveFile(sid, canon)
		return canon, true, ""
	}
	return canon, false, ""
}
