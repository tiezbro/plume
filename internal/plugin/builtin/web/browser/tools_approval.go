// tools_approval.go 实现浏览器自动化工具的站点/文件/eval 审批守卫、同回复批处理短路保护、
// 步骤与视口参数归一化以及页面快照工具输出格式化。
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (p *browserPlugin) requestTargetApproval(
	ctx context.Context,
	run pluginsdk.ToolRun,
	sessionID string,
	target classifiedTarget,
	hostDenyReason string,
) (bool, pluginapi.ToolResult) {
	kind := "navigation"
	if target.kind == targetLocalHTML {
		kind = "local_file"
	}
	reason := strings.TrimSpace(hostDenyReason)
	allowAlways := true
	if target.isMetadata {
		reason = "目标地址命中云元数据/SSRF 黑名单，禁止自动放行或永久授权，必须人工显式确认。"
		allowAlways = false
	}
	title := fmt.Sprintf("在内置浏览器中打开 %s", target.label)
	approvalID := p.recordBlockedApproval(ctx, sessionID, kind, title, firstNonEmpty(reason, target.normalizedURL), target.origin, target.subject, allowAlways)
	res, err := run.Approve(ctx, pluginsdk.ApproveRequest{
		Op:          pluginsdk.ApproveOpConfirm,
		ForceHuman:  target.isMetadata,
		Title:       title,
		Description: target.normalizedURL,
		Reason:      reason,
		Action:      ToolOpen,
		AllowAlways: allowAlways,
		Subject:     target.subject,
	})
	if approvalID != "" {
		p.removePendingApproval(sessionID, approvalID)
		_ = p.publishPanelEvent(ctx, run.Host, eventSurfaceApprovalResolved, map[string]any{
			"sessionId":  sessionID,
			"approvalId": approvalID,
			"approved":   err == nil && res.IsApproved(),
			"fromTool":   true,
			"refresh":    true,
		})
	}
	if err != nil {
		p.recordShortCircuit(sessionID, err.Error())
		return false, pluginapi.ToolResult{Content: "approval error: " + err.Error(), IsError: true}
	}
	if !res.IsApproved() {
		msg := fmt.Sprintf("用户拒绝在内置浏览器中打开 %s", target.label)
		p.recordShortCircuit(sessionID, msg)
		return false, pluginapi.ToolResult{Content: msg, IsError: true, Summary: msg}
	}
	return true, pluginapi.ToolResult{}
}

func (p *browserPlugin) approveEvalIfNeeded(
	ctx context.Context,
	run pluginsdk.ToolRun,
	sessionID, tabID, script string,
) (bool, pluginapi.ToolResult) {
	curURL := p.resolveTabURL(ctx, run.Host, sessionID, tabID)
	siteLabel := firstNonEmpty(curURL, "current-tab")
	if _, origin, _, ok := normalizeOrigin(curURL); ok {
		siteLabel = origin
	}
	isMetadata := isCloudMetadataURL(curURL)
	perm := strings.ToLower(strings.TrimSpace(run.Call.PermissionMode))
	autoMode := perm == "" || perm == "auto"

	if !isMetadata && (isFullPermission(run.Call) || (autoMode && p.isEvalOriginApproved(sessionID, siteLabel))) {
		return true, pluginapi.ToolResult{}
	}

	preview := sanitizeSingleLine(script, 160)
	reason := ""
	allowAlways := autoMode && !isMetadata
	if isMetadata {
		reason = "目标页面命中云元数据/SSRF 黑名单，禁止自动放行或永久授权，必须人工显式确认。"
	}
	title := fmt.Sprintf("在 %s 执行页面脚本 (eval)", siteLabel)
	subject := "browser:eval:" + siteLabel
	approvalID := p.recordBlockedApproval(ctx, sessionID, "eval", title, preview, siteLabel, subject, allowAlways)
	res, err := run.Approve(ctx, pluginsdk.ApproveRequest{
		Op:          pluginsdk.ApproveOpConfirm,
		ForceHuman:  isMetadata,
		Title:       title,
		Description: fmt.Sprintf("目标页面：%s\n\n脚本预览：%s", firstNonEmpty(curURL, siteLabel), preview),
		Reason:      reason,
		Action:      "browser_eval",
		AllowAlways: allowAlways,
		Subject:     subject,
	})
	if approvalID != "" {
		p.removePendingApproval(sessionID, approvalID)
		_ = p.publishPanelEvent(ctx, run.Host, eventSurfaceApprovalResolved, map[string]any{
			"sessionId":  sessionID,
			"approvalId": approvalID,
			"approved":   err == nil && res.IsApproved(),
			"fromTool":   true,
			"refresh":    true,
		})
	}
	if err != nil {
		p.recordShortCircuit(sessionID, err.Error())
		return false, pluginapi.ToolResult{Content: "approval error: " + err.Error(), IsError: true}
	}
	if !res.IsApproved() {
		msg := fmt.Sprintf("用户拒绝在 %s 执行页面脚本 (eval)", siteLabel)
		p.recordShortCircuit(sessionID, msg)
		return false, pluginapi.ToolResult{Content: msg, IsError: true, Summary: msg}
	}
	if allowAlways && res.IsAlways() {
		p.markEvalOriginApproved(sessionID, siteLabel)
	}
	return true, pluginapi.ToolResult{}
}

func (p *browserPlugin) resolveTabURL(ctx context.Context, host *pluginsdk.Host, sessionID, tabID string) string {
	p.mu.Lock()
	st := p.sessions[normalizeSessionKey(sessionID)]
	if st != nil {
		for _, t := range st.lastTabs {
			if (tabID != "" && t.ID == tabID) || (tabID == "" && (t.ActiveForAgent || t.ActiveForUser)) {
				u := t.URL
				p.mu.Unlock()
				return u
			}
		}
	}
	p.mu.Unlock()

	if host == nil {
		return ""
	}
	resp, err := host.WebBrowser().WithSession(sessionID).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
		SessionID: sessionID,
		Op:        "list",
	})
	if err != nil {
		return ""
	}
	for _, t := range resp.Tabs {
		if (tabID != "" && t.ID == tabID) || (tabID == "" && (t.ActiveForAgent || t.ActiveForUser)) {
			return t.URL
		}
	}
	if resp.ActiveTab != nil {
		return resp.ActiveTab.URL
	}
	return ""
}

func (p *browserPlugin) syncOpenPageState(ctx context.Context, host *pluginsdk.Host, sessionID string, tab pluginapi.BrowserTabView) {
	if host == nil {
		return
	}
	tabsResp, err := host.WebBrowser().WithSession(sessionID).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
		SessionID: sessionID,
		Op:        "list",
	})
	tabs := []pluginapi.BrowserTabView{tab}
	if err == nil && len(tabsResp.Tabs) > 0 {
		tabs = tabsResp.Tabs
	}
	// 宿主已按当前焦点和本轮关闭记录决定是否展开，工具完成后只刷新网页状态。
	p.recordSessionTabsAndPublish(ctx, host, sessionID, tabs, tab.ID, false)
}

func buildWebBrowserActRequest(in actToolInput) (pluginapi.WebBrowserActRequest, string, bool, error) {
	offset, maxChars := clampReadParams(in.Offset, in.MaxChars)
	if len(in.Steps) > 0 {
		if len(in.Steps) > MaxActSteps {
			return pluginapi.WebBrowserActRequest{}, "", false, fmt.Errorf("browser_act steps exceeds limit (%d > %d)", len(in.Steps), MaxActSteps)
		}
		steps := make([]pluginapi.WebBrowserActRequest, 0, len(in.Steps))
		for i, s := range in.Steps {
			stepReq, err := normalizeActStep(s)
			if err != nil {
				return pluginapi.WebBrowserActRequest{}, "", false, fmt.Errorf("browser_act steps[%d]: %w", i, err)
			}
			steps = append(steps, stepReq)
		}
		req := pluginapi.WebBrowserActRequest{
			TabID:    strings.TrimSpace(in.TabID),
			Steps:    steps,
			Read:     in.Read,
			Offset:   offset,
			MaxChars: maxChars,
		}
		isSingleRead := len(steps) == 1 && steps[0].Action == "read"
		return req, steps[0].Action, isSingleRead, nil
	}

	stepReq, err := normalizeActStep(actStepInput{
		Action: in.Action, Ref: in.Ref, Selector: in.Selector, Text: in.Text,
		X: in.X, Y: in.Y, ToX: in.ToX, ToY: in.ToY, ToRef: in.ToRef, ToSelector: in.ToSelector,
		DX: in.DX, DY: in.DY, Key: in.Key, Script: in.Script,
		WaitMs: in.WaitMs, TimeoutMs: in.TimeoutMs, State: in.State, Label: in.Label,
	})
	if err != nil {
		return pluginapi.WebBrowserActRequest{}, "", false, err
	}
	stepReq.TabID = strings.TrimSpace(in.TabID)
	stepReq.Read = in.Read
	stepReq.Offset = offset
	stepReq.MaxChars = maxChars
	return stepReq, stepReq.Action, stepReq.Action == "read", nil
}

func normalizeActStep(s actStepInput) (pluginapi.WebBrowserActRequest, error) {
	action := strings.ToLower(strings.TrimSpace(s.Action))
	if action == "" {
		return pluginapi.WebBrowserActRequest{}, fmt.Errorf("browser_act requires action or non-empty steps")
	}
	if !slices.Contains(allowedBrowserActions, action) {
		return pluginapi.WebBrowserActRequest{}, fmt.Errorf("unsupported browser_act action %q", action)
	}
	waitMs := s.WaitMs
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > MaxWaitForTimeoutMs {
		waitMs = MaxWaitForTimeoutMs
	}
	timeoutMs := s.TimeoutMs
	if timeoutMs <= 0 && action == "wait_for" {
		timeoutMs = DefaultWaitForTimeoutMs
	}
	if timeoutMs > MaxWaitForTimeoutMs {
		timeoutMs = MaxWaitForTimeoutMs
	}
	return pluginapi.WebBrowserActRequest{
		Action:     action,
		Ref:        strings.TrimSpace(s.Ref),
		Selector:   strings.TrimSpace(s.Selector),
		Text:       s.Text,
		X:          s.X,
		Y:          s.Y,
		ToX:        s.ToX,
		ToY:        s.ToY,
		ToRef:      strings.TrimSpace(s.ToRef),
		ToSelector: strings.TrimSpace(s.ToSelector),
		DX:         s.DX,
		DY:         s.DY,
		Key:        strings.TrimSpace(s.Key),
		Script:     s.Script,
		WaitMs:     waitMs,
		TimeoutMs:  timeoutMs,
		State:      strings.ToLower(strings.TrimSpace(s.State)),
		Label:      strings.TrimSpace(s.Label),
	}, nil
}

func extractEvalScript(req pluginapi.WebBrowserActRequest) (string, bool) {
	if req.Action == "eval" {
		return req.Script, true
	}
	for _, st := range req.Steps {
		if st.Action == "eval" {
			return st.Script, true
		}
	}
	return "", false
}

func normalizeViewportInput(preset string, width, height int, zoom float64) pluginapi.BrowserViewportSpec {
	p := strings.ToLower(strings.TrimSpace(preset))
	if !slices.Contains([]string{"", "responsive", "desktop", "tablet", "mobile", "custom"}, p) {
		p = "responsive"
	}
	if width < 0 {
		width = 0
	}
	if width > 3840 {
		width = 3840
	}
	if height < 0 {
		height = 0
	}
	if height > 2160 {
		height = 2160
	}
	if zoom != 0 {
		if zoom < 0.25 {
			zoom = 0.25
		} else if zoom > 3.0 {
			zoom = 3.0
		}
	}
	return pluginapi.BrowserViewportSpec{
		Preset: p,
		Width:  width,
		Height: height,
		Zoom:   zoom,
	}
}

func clampReadParams(offset, maxChars int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if maxChars <= 0 {
		maxChars = DefaultReadChars
	}
	if maxChars > MaxReadChars {
		maxChars = MaxReadChars
	}
	return offset, maxChars
}

func formatOpenSnapshotResult(resp pluginapi.WebBrowserOpenResponse, summary string) pluginapi.ToolResult {
	els := resp.Elements
	if len(els) > MaxInteractiveElements {
		els = els[:MaxInteractiveElements]
	}
	payload := map[string]any{
		"tabId":      resp.Tab.ID,
		"url":        resp.Tab.URL,
		"title":      resp.Tab.Title,
		"text":       resp.Text,
		"totalChars": resp.TotalChars,
		"offset":     resp.Offset,
		"elements":   els,
	}
	vpOut := map[string]any{"preset": resp.Tab.Viewport.Preset, "zoom": resp.Tab.Viewport.Zoom}
	if resp.Tab.Viewport.Width > 0 {
		vpOut["targetWidth"], vpOut["targetHeight"] = resp.Tab.Viewport.Width, resp.Tab.Viewport.Height
	}
	if resp.ViewportWidth > 0 && resp.ViewportHeight > 0 {
		vpOut["innerWidth"], vpOut["innerHeight"] = resp.ViewportWidth, resp.ViewportHeight
	}
	payload["viewport"] = vpOut
	if resp.NextOffset > 0 {
		payload["nextOffset"] = resp.NextOffset
	}
	if resp.FallbackFullPage {
		payload["fallbackFullPage"] = true
	}
	if len(resp.Dialogs) > 0 {
		payload["dialogs"] = resp.Dialogs
	}
	if resp.Wall != nil && resp.Wall.Kind != "" {
		payload["wall"] = resp.Wall.Kind
		if resp.Wall.Provider != "" {
			payload["wallProvider"] = resp.Wall.Provider
		}
		payload["wallReason"] = resp.Wall.Reason
		payload["wallHint"] = resp.Wall.Hint
	}
	if resp.Tab.LastPopupLogin != nil {
		payload["popupLogin"] = resp.Tab.LastPopupLogin
	}
	raw, _ := json.Marshal(payload)
	return pluginapi.ToolResult{Content: string(raw), Details: raw, Summary: summary}
}

func shortCircuitToolResult(op, reason string) pluginapi.ToolResult {
	msg := fmt.Sprintf("已短路 %s：同回复前序浏览器操作已失败（%s），请先检查当前页面状态再继续。", op, reason)
	return pluginapi.ToolResult{Content: msg, IsError: true, Summary: "已短路后续浏览器操作"}
}

func isFullPermission(call pluginapi.ToolCall) bool {
	return !call.ReadOnly && strings.EqualFold(strings.TrimSpace(call.PermissionMode), "full")
}

func (p *browserPlugin) checkShortCircuit(sessionID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if st, ok := p.sessions[normalizeSessionKey(sessionID)]; ok && st.shortCircuitReason != "" {
		return st.shortCircuitReason, true
	}
	return "", false
}

func (p *browserPlugin) recordShortCircuit(sessionID, reason string) {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return
	}
	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	if st.shortCircuitReason == "" {
		st.shortCircuitReason = trimmed
	}
	p.mu.Unlock()
}

func (p *browserPlugin) isTargetApproved(sessionID string, target classifiedTarget) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	if !ok {
		return false
	}
	if target.kind == targetHTTP {
		return st.approvedOrigins[target.origin]
	}
	return st.approvedFiles[target.normalizedURL]
}

func (p *browserPlugin) markTargetApproved(sessionID string, target classifiedTarget) {
	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	if target.kind == targetHTTP {
		st.approvedOrigins[target.origin] = true
	} else {
		st.approvedFiles[target.normalizedURL] = true
	}
	p.mu.Unlock()
}

func (p *browserPlugin) isEvalOriginApproved(sessionID, siteLabel string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.sessions[normalizeSessionKey(sessionID)]
	return ok && st.approvedEvalOrigins[siteLabel]
}

func (p *browserPlugin) markEvalOriginApproved(sessionID, siteLabel string) {
	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	st.approvedEvalOrigins[siteLabel] = true
	p.mu.Unlock()
}

func isBlankOrUncommittedURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return lower == "about:blank" ||
		lower == "about:srcdoc" ||
		strings.HasPrefix(lower, "about:blank#") ||
		strings.HasPrefix(lower, "about:blank?")
}

// normalizeApprovableOrigin 严格校验待审批目标，仅放行有效 http(s) 站点 origin
// （或显式 local_file 审批的合法本地 .html 路径），拒绝空白页与非法协议创建僵尸横幅。
func normalizeApprovableOrigin(kind, rawOrigin string) (string, bool) {
	trimmed := strings.TrimSpace(rawOrigin)
	if isBlankOrUncommittedURL(trimmed) {
		return "", false
	}
	if _, origin, _, ok := normalizeOrigin(trimmed); ok {
		return origin, true
	}
	if strings.EqualFold(strings.TrimSpace(kind), "local_file") {
		if parsed, err := classifyTarget(trimmed); err == nil && parsed.kind == targetLocalHTML {
			return parsed.normalizedURL, true
		}
	}
	return "", false
}

func approvalDedupKey(kind, normOrigin string) string {
	normKind := strings.ToLower(strings.TrimSpace(kind))
	if normKind == "" {
		normKind = "navigation"
	}
	return normKind + "|" + strings.ToLower(strings.TrimSpace(normOrigin))
}

func sanitizeBlockedSummary(rawMsg, rawURL, normOrigin, fallback string) string {
	trimmed := strings.TrimSpace(rawMsg)
	if trimmed == "" || isBlankOrUncommittedURL(trimmed) {
		return fallback
	}
	if rawURL != "" && strings.EqualFold(trimmed, strings.TrimSpace(rawURL)) {
		return fallback
	}
	if normOrigin != "" && strings.EqualFold(trimmed, strings.TrimSpace(normOrigin)) {
		return fallback
	}
	if _, onlyOrigin, _, ok := normalizeOrigin(trimmed); ok && strings.EqualFold(trimmed, onlyOrigin) {
		return fallback
	}
	return trimmed
}

func (p *browserPlugin) recordBlockedApproval(
	ctx context.Context,
	sessionID, kind, title, summary, origin, subject string,
	allowAlways bool,
) string {
	normKind := strings.ToLower(strings.TrimSpace(kind))
	if normKind == "" {
		normKind = "navigation"
	}
	normOrigin, ok := normalizeApprovableOrigin(normKind, origin)
	if !ok {
		return ""
	}
	if isCloudMetadataURL(normOrigin) {
		allowAlways = false
	}

	cleanTitle := sanitizeSingleLine(title, 256)
	cleanSummary := sanitizeSingleLine(summary, 512)
	cleanOrigin := sanitizeSingleLine(normOrigin, pluginapi.MaxViewURLLen)
	cleanSubject := strings.TrimSpace(subject)
	dedupKey := approvalDedupKey(normKind, cleanOrigin)
	now := time.Now().Unix()

	var (
		entry         pluginapi.WebSurfaceApprovalView
		shouldPublish bool
		host          *pluginsdk.Host
	)

	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	existingIdx := -1
	for i, item := range st.pendingApprovals {
		if strings.EqualFold(item.Kind, normKind) && strings.EqualFold(item.Origin, cleanOrigin) {
			existingIdx = i
			break
		}
	}
	if existingIdx >= 0 {
		prev := st.pendingApprovals[existingIdx]
		effectiveAllowAlways := prev.AllowAlways && allowAlways
		entry = pluginapi.WebSurfaceApprovalView{
			ApprovalID:  prev.ApprovalID,
			Kind:        normKind,
			Title:       cleanTitle,
			Summary:     cleanSummary,
			Origin:      cleanOrigin,
			AllowAlways: effectiveAllowAlways,
			CreatedAt:   now,
		}
		st.pendingApprovals[existingIdx] = entry
		if cleanSubject != "" {
			st.pendingSubjects[prev.ApprovalID] = cleanSubject
		}
		changed := prev.Title != entry.Title || prev.Summary != entry.Summary || prev.AllowAlways != entry.AllowAlways
		// 同一模型步内同 (kind, origin) 阻断内容无变化时仅原地刷新时间戳，避免重复广播刷屏。
		shouldPublish = changed || !st.approvalBlockedThisStep[dedupKey]
		st.approvalBlockedThisStep[dedupKey] = true
	} else {
		p.approvalSeq++
		id := fmt.Sprintf("appr-%d", p.approvalSeq)
		entry = pluginapi.WebSurfaceApprovalView{
			ApprovalID:  id,
			Kind:        normKind,
			Title:       cleanTitle,
			Summary:     cleanSummary,
			Origin:      cleanOrigin,
			AllowAlways: allowAlways,
			CreatedAt:   now,
		}
		st.pendingApprovals = append(st.pendingApprovals, entry)
		if cleanSubject != "" {
			st.pendingSubjects[id] = cleanSubject
		}
		if len(st.pendingApprovals) > 32 {
			dropped := st.pendingApprovals[:len(st.pendingApprovals)-32]
			for _, item := range dropped {
				delete(st.pendingSubjects, item.ApprovalID)
				delete(st.approvalBlockedThisStep, approvalDedupKey(item.Kind, item.Origin))
			}
			st.pendingApprovals = st.pendingApprovals[len(st.pendingApprovals)-32:]
		}
		st.approvalBlockedThisStep[dedupKey] = true
		shouldPublish = true
	}
	host = p.host
	p.mu.Unlock()

	if shouldPublish {
		_ = p.publishPanelEvent(ctx, host, eventSurfaceApprovalPending, map[string]any{
			"sessionId": sessionID,
			"approval":  entry,
			"refresh":   true,
		})
	}
	return entry.ApprovalID
}

func (p *browserPlugin) removePendingApproval(sessionID, approvalID string) {
	if strings.TrimSpace(approvalID) == "" {
		return
	}
	p.mu.Lock()
	if st, ok := p.sessions[normalizeSessionKey(sessionID)]; ok {
		removeMatchingApprovalsLocked(st, func(item pluginapi.WebSurfaceApprovalView) bool {
			return item.ApprovalID == approvalID
		})
	}
	p.mu.Unlock()
}

func (p *browserPlugin) updateSessionWall(sessionID string, wall *pluginapi.BrowserWallInfo) {
	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	st.lastWall = cloneWallInfo(wall)
	p.mu.Unlock()
}

func cloneWallInfo(w *pluginapi.BrowserWallInfo) *pluginapi.BrowserWallInfo {
	if w == nil {
		return nil
	}
	cp := *w
	return &cp
}
