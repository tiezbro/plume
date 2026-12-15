// tools.go 实现内置浏览器全部 6 个纯契约工具（browser_open/read/act/tabs/viewport/screenshot）的入口分发。
// 审批守卫、批处理短路保护与快照输出格式化拆分在 tools_approval.go。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

var allowedBrowserActions = []string{
	"read", "click", "type", "hover", "move", "drag", "scroll",
	"press", "eval", "wait", "wait_for", "back", "forward", "reload",
}

type openToolInput struct {
	URL        string `json:"url"`
	NewTab     bool   `json:"newTab,omitempty"`
	Viewport   string `json:"viewport,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	AgentLabel string `json:"agentLabel,omitempty"`
}

type readToolInput struct {
	TabID      string `json:"tabId,omitempty"`
	Selector   string `json:"selector,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	MaxChars   int    `json:"maxChars,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	AgentLabel string `json:"agentLabel,omitempty"`
}

type actStepInput struct {
	Action     string `json:"action"`
	Ref        string `json:"ref,omitempty"`
	Selector   string `json:"selector,omitempty"`
	Text       string `json:"text,omitempty"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	ToX        int    `json:"toX,omitempty"`
	ToY        int    `json:"toY,omitempty"`
	ToRef      string `json:"toRef,omitempty"`
	ToSelector string `json:"toSelector,omitempty"`
	DX         int    `json:"dx,omitempty"`
	DY         int    `json:"dy,omitempty"`
	Key        string `json:"key,omitempty"`
	Script     string `json:"script,omitempty"`
	WaitMs     int    `json:"waitMs,omitempty"`
	TimeoutMs  int    `json:"timeoutMs,omitempty"`
	State      string `json:"state,omitempty"`
	Label      string `json:"label,omitempty"`
}

type actToolInput struct {
	TabID      string         `json:"tabId,omitempty"`
	AgentID    string         `json:"agentId,omitempty"`
	AgentLabel string         `json:"agentLabel,omitempty"`
	Action     string         `json:"action,omitempty"`
	Ref        string         `json:"ref,omitempty"`
	Selector   string         `json:"selector,omitempty"`
	Text       string         `json:"text,omitempty"`
	X          int            `json:"x,omitempty"`
	Y          int            `json:"y,omitempty"`
	ToX        int            `json:"toX,omitempty"`
	ToY        int            `json:"toY,omitempty"`
	ToRef      string         `json:"toRef,omitempty"`
	ToSelector string         `json:"toSelector,omitempty"`
	DX         int            `json:"dx,omitempty"`
	DY         int            `json:"dy,omitempty"`
	Key        string         `json:"key,omitempty"`
	Script     string         `json:"script,omitempty"`
	WaitMs     int            `json:"waitMs,omitempty"`
	TimeoutMs  int            `json:"timeoutMs,omitempty"`
	State      string         `json:"state,omitempty"`
	Label      string         `json:"label,omitempty"`
	Steps      []actStepInput `json:"steps,omitempty"`
	Read       bool           `json:"read,omitempty"`
	Offset     int            `json:"offset,omitempty"`
	MaxChars   int            `json:"maxChars,omitempty"`
}

type tabsToolInput struct {
	Action     string  `json:"action"`
	TabID      string  `json:"tabId,omitempty"`
	AgentID    string  `json:"agentId,omitempty"`
	AgentLabel string  `json:"agentLabel,omitempty"`
	Preset     string  `json:"preset,omitempty"`
	Width      int     `json:"width,omitempty"`
	Height     int     `json:"height,omitempty"`
	Zoom       float64 `json:"zoom,omitempty"`
}

type viewportToolInput struct {
	TabID      string  `json:"tabId,omitempty"`
	AgentID    string  `json:"agentId,omitempty"`
	AgentLabel string  `json:"agentLabel,omitempty"`
	Preset     string  `json:"preset,omitempty"`
	Width      int     `json:"width,omitempty"`
	Height     int     `json:"height,omitempty"`
	Zoom       float64 `json:"zoom,omitempty"`
}

type screenshotToolInput struct {
	TabID      string `json:"tabId,omitempty"`
	SavePath   string `json:"savePath,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	AgentLabel string `json:"agentLabel,omitempty"`
}

func (p *browserPlugin) handleOpenTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	if reason, tripped := p.checkShortCircuit(sid); tripped {
		return shortCircuitToolResult(ToolOpen, reason), nil
	}
	var in openToolInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content: "invalid browser_open input: " + err.Error(), IsError: true, Uneventful: true,
		}, nil
	}
	if run.Call.ReadOnly {
		msg := "计划模式（只读）下禁止调用 browser_open 导航或打开新页面。"
		p.recordShortCircuit(sid, msg)
		return pluginapi.ToolResult{Content: msg, IsError: true, Summary: "计划只读模式已拒绝 browser_open"}, nil
	}

	target, err := classifyTarget(in.URL)
	if err != nil {
		p.recordShortCircuit(sid, err.Error())
		return pluginapi.ToolResult{Content: err.Error(), IsError: true, Summary: "browser_open: 地址被策略拦截"}, nil
	}

	approvedNow := p.isTargetApproved(sid, target)
	fullAuto := isFullPermission(run.Call) && !target.isMetadata
	askedOrigins := make(map[string]bool)

	if !approvedNow && !fullAuto {
		askedOrigins[target.origin] = true
		ok, errRes := p.requestTargetApproval(ctx, run, sid, target, "")
		if !ok {
			return errRes, nil
		}
		p.markTargetApproved(sid, target)
	}

	openReq := pluginapi.WebBrowserOpenRequest{
		SessionID:  sid,
		URL:        target.normalizedURL,
		NewTab:     in.NewTab,
		FromAgent:  true,
		AgentID:    strings.TrimSpace(in.AgentID),
		AgentLabel: strings.TrimSpace(in.AgentLabel),
	}
	if strings.TrimSpace(in.Viewport) != "" || in.Width > 0 || in.Height > 0 {
		vp := normalizeViewportInput(in.Viewport, in.Width, in.Height, 0)
		openReq.Viewport = &vp
	}
	resp, err := run.WebBrowser().Open(ctx, openReq)
	if err != nil {
		p.recordShortCircuit(sid, err.Error())
		return pluginapi.ToolResult{Content: "browser_open failed: " + err.Error(), IsError: true, Summary: "browser_open 失败"}, nil
	}

	// 若宿主返回 Denied（如未获批站点或跨源跳转至未批站点），发起审批并在批准后重试打开一次。
	if resp.Denied {
		retryTarget := target
		if candidateURL := strings.TrimSpace(resp.Tab.URL); candidateURL != "" {
			if parsed, pErr := classifyTarget(candidateURL); pErr == nil {
				retryTarget = parsed
			}
		}
		if !askedOrigins[retryTarget.origin] {
			askedOrigins[retryTarget.origin] = true
			ok, errRes := p.requestTargetApproval(ctx, run, sid, retryTarget, resp.DenyReason)
			if !ok {
				return errRes, nil
			}
			p.markTargetApproved(sid, retryTarget)
			openReq.URL = retryTarget.normalizedURL
			resp, err = run.WebBrowser().Open(ctx, openReq)
			if err != nil {
				p.recordShortCircuit(sid, err.Error())
				return pluginapi.ToolResult{Content: "browser_open retry failed: " + err.Error(), IsError: true}, nil
			}
		}
		if resp.Denied {
			kind := "navigation"
			if retryTarget.kind == targetLocalHTML {
				kind = "local_file"
			}
			reason := sanitizeBlockedSummary(
				resp.DenyReason, resp.Tab.URL, retryTarget.origin,
				fmt.Sprintf("目标站点 %s 未获审批，已被内置浏览器拦截。", retryTarget.label),
			)
			p.recordBlockedApproval(ctx, sid, kind, "需要审批："+retryTarget.label, reason, retryTarget.origin, retryTarget.subject, !retryTarget.isMetadata)
			p.recordShortCircuit(sid, reason)
			return pluginapi.ToolResult{Content: reason, IsError: true, Summary: "browser_open 已拒绝"}, nil
		}
	}

	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sid)
	st.activeTabID = resp.Tab.ID
	st.lastWall = cloneWallInfo(resp.Wall)
	p.mu.Unlock()

	openKind := "navigation"
	if target.kind == targetLocalHTML {
		openKind = "local_file"
	}
	removed := p.clearPendingApprovalsForTargets(sid, openKind, target.origin, resp.Tab.URL)
	p.notifyClearedApprovals(ctx, run.Host, sid, removed, false)
	p.syncOpenPageState(ctx, run.Host, sid, resp.Tab)
	return formatOpenSnapshotResult(resp, "已打开 "+firstNonEmpty(resp.Tab.Title, target.label)), nil
}

func (p *browserPlugin) handleReadTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in readToolInput
	if len(bytes.TrimSpace(run.Call.Input)) > 0 {
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{
				Content: "invalid browser_read input: " + err.Error(), IsError: true, Uneventful: true,
			}, nil
		}
	}
	offset, maxChars := clampReadParams(in.Offset, in.MaxChars)
	resp, err := run.WebBrowser().Act(ctx, pluginapi.WebBrowserActRequest{
		TabID:      strings.TrimSpace(in.TabID),
		AgentID:    strings.TrimSpace(in.AgentID),
		AgentLabel: strings.TrimSpace(in.AgentLabel),
		Action:     "read",
		Selector:   strings.TrimSpace(in.Selector),
		Offset:     offset,
		MaxChars:   maxChars,
		Read:       true,
	})
	if err != nil {
		return pluginapi.ToolResult{Content: "browser_read failed: " + err.Error(), IsError: true}, nil
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	if resp.Denied {
		return p.handleDeniedBrowserAction(
			ctx, sid, "页面读取受阻",
			"当前页面未获审批，请先通过 browser_open 审批后再读取。",
			"未获批页面读取已拦截", false, resp,
		), nil
	}
	pageURL := resp.URL
	if resp.Page != nil {
		pageURL = firstNonEmpty(resp.Page.Tab.URL, pageURL)
	}
	if removed := p.clearPendingApprovalsForTargets(sid, "navigation", resp.URL, pageURL); len(removed) > 0 {
		p.notifyClearedApprovals(ctx, run.Host, sid, removed, true)
	}
	if resp.Page != nil {
		p.updateSessionWall(sid, resp.Page.Wall)
		return formatOpenSnapshotResult(*resp.Page, "已读取页面内容"), nil
	}
	raw, _ := json.Marshal(resp)
	return pluginapi.ToolResult{Content: string(raw), Details: raw, Summary: "已读取页面内容"}, nil
}

func (p *browserPlugin) handleActTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in actToolInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content: "invalid browser_act input: " + err.Error(), IsError: true, Uneventful: true,
		}, nil
	}
	actReq, firstAction, isSingleRead, err := buildWebBrowserActRequest(in)
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true, Uneventful: true}, nil
	}
	actReq.AgentID = strings.TrimSpace(in.AgentID)
	actReq.AgentLabel = strings.TrimSpace(in.AgentLabel)

	sid := strings.TrimSpace(run.Call.SessionID)
	if !isSingleRead {
		if run.Call.ReadOnly {
			msg := fmt.Sprintf("计划模式（只读）下禁止执行 browser_act(%s) 写交互或页面脚本。", firstAction)
			p.recordShortCircuit(sid, msg)
			return pluginapi.ToolResult{Content: msg, IsError: true, Summary: "计划只读模式已拒绝 " + firstAction}, nil
		}
		if reason, tripped := p.checkShortCircuit(sid); tripped {
			return shortCircuitToolResult(ToolAct+":"+firstAction, reason), nil
		}
		if evalScript, hasEval := extractEvalScript(actReq); hasEval {
			ok, errRes := p.approveEvalIfNeeded(ctx, run, sid, actReq.TabID, evalScript)
			if !ok {
				return errRes, nil
			}
		}
	}

	resp, err := run.WebBrowser().Act(ctx, actReq)
	if err != nil {
		if !isSingleRead {
			p.recordShortCircuit(sid, err.Error())
		}
		return pluginapi.ToolResult{Content: err.Error(), IsError: true, Summary: fmt.Sprintf("browser_act(%s) 失败", firstAction)}, nil
	}
	if resp.Denied {
		return p.handleDeniedBrowserAction(
			ctx, sid, "页面操作受阻",
			fmt.Sprintf("当前页面未获审批，请先通过 browser_open 审批后再执行 %s。", firstAction),
			"未获批页面操作已拦截", !isSingleRead, resp,
		), nil
	}
	if !resp.OK {
		msg := resp.Message
		if resp.Occluded {
			msg = fmt.Sprintf(
				"click blocked: target element is occluded by %s (%s). Dismiss the covering element or scroll before retrying.",
				resp.OccludedBy, resp.OccludedSelector,
			)
		}
		if msg == "" {
			msg = fmt.Sprintf("browser_act(%s) failed", firstAction)
		}
		if !isSingleRead {
			p.recordShortCircuit(sid, msg)
		}
		rawErr, _ := json.Marshal(map[string]any{
			"tabId": resp.TabID, "action": firstNonEmpty(resp.Action, firstAction), "ok": false,
			"occluded": resp.Occluded, "occludedBy": resp.OccludedBy, "occludedSelector": resp.OccludedSelector,
			"completedSteps": resp.CompletedSteps, "totalSteps": resp.TotalSteps, "dialogs": resp.Dialogs, "error": msg,
		})
		return pluginapi.ToolResult{Content: string(rawErr), Details: rawErr, IsError: true, Summary: msg}, nil
	}

	pageURL := resp.URL
	if resp.Page != nil {
		pageURL = firstNonEmpty(resp.Page.Tab.URL, pageURL)
	}
	willRefreshTabs := resp.Page != nil && !isSingleRead
	if removed := p.clearPendingApprovalsForTargets(sid, "navigation", resp.URL, pageURL); len(removed) > 0 {
		p.notifyClearedApprovals(ctx, run.Host, sid, removed, !willRefreshTabs)
	}
	if resp.Page != nil {
		p.updateSessionWall(sid, resp.Page.Wall)
		if !isSingleRead {
			p.afterTabsMutated(ctx, run.Host, sid, resp.Page.Tab.ID, false)
		}
		if in.Read || isSingleRead {
			summary := fmt.Sprintf("已执行 %s 并读取页面", firstAction)
			if len(actReq.Steps) > 0 {
				summary = fmt.Sprintf("已完成 %d 步浏览器操作并读取页面", len(actReq.Steps))
			}
			return formatOpenSnapshotResult(*resp.Page, summary), nil
		}
	}

	raw, _ := json.Marshal(resp)
	summary := fmt.Sprintf("browser_act(%s)", firstAction)
	if len(actReq.Steps) > 0 {
		summary = fmt.Sprintf("已完成 %d 步浏览器操作", len(actReq.Steps))
	}
	return pluginapi.ToolResult{Content: string(raw), Details: raw, Summary: summary}, nil
}

func (p *browserPlugin) handleTabsTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in tabsToolInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content: "invalid browser_tabs input: " + err.Error(), IsError: true, Uneventful: true,
		}, nil
	}
	sid := strings.TrimSpace(run.Call.SessionID)
	action := strings.ToLower(strings.TrimSpace(in.Action))

	switch action {
	case "list":
		resp, err := run.WebBrowser().Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sid, Op: "list", AgentID: strings.TrimSpace(in.AgentID), AgentLabel: strings.TrimSpace(in.AgentLabel),
		})
		if err != nil {
			return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		maxTabs := resp.MaxTabs
		if maxTabs <= 0 {
			maxTabs = pluginapi.MaxWebBrowserTabs
		}
		raw, _ := json.Marshal(map[string]any{
			"tabs": resp.Tabs, "count": len(resp.Tabs), "maxTabs": maxTabs,
			"activeTab": resp.ActiveTab, "agentLock": resp.AgentLock,
		})
		return pluginapi.ToolResult{Content: string(raw), Details: raw, Summary: fmt.Sprintf("共 %d 个标签页", len(resp.Tabs))}, nil

	case "switch", "close":
		if reason, tripped := p.checkShortCircuit(sid); tripped {
			return shortCircuitToolResult(ToolTabs+":"+action, reason), nil
		}
		tabID := strings.TrimSpace(in.TabID)
		if tabID == "" {
			return pluginapi.ToolResult{Content: "browser_tabs " + action + " requires tabId", IsError: true, Uneventful: true}, nil
		}
		resp, err := run.WebBrowser().Tabs(ctx, pluginapi.WebBrowserTabsRequest{
			SessionID: sid, Op: action, TabID: tabID, FromAgent: true,
			AgentID: strings.TrimSpace(in.AgentID), AgentLabel: strings.TrimSpace(in.AgentLabel),
		})
		if err != nil {
			p.recordShortCircuit(sid, err.Error())
			return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		activeID := ""
		if resp.ActiveTab != nil {
			activeID = resp.ActiveTab.ID
		}
		if action == "close" && len(resp.Tabs) == 0 {
			removed := p.clearTurnBlockedApprovals(sid)
			p.notifyClearedApprovals(ctx, run.Host, sid, removed, false)
		}
		p.recordSessionTabsAndPublish(ctx, run.Host, sid, resp.Tabs, activeID, false)
		raw, _ := json.Marshal(resp)
		summary := "已切换 Agent 目标页 " + tabID
		if action == "close" {
			summary = "已关闭标签页 " + tabID
		}
		return pluginapi.ToolResult{Content: string(raw), Details: raw, Summary: summary}, nil

	case "viewport":
		return p.executeViewport(ctx, run, viewportToolInput{
			TabID: in.TabID, AgentID: in.AgentID, AgentLabel: in.AgentLabel,
			Preset: in.Preset, Width: in.Width, Height: in.Height, Zoom: in.Zoom,
		})

	default:
		return pluginapi.ToolResult{
			Content: fmt.Sprintf("unknown browser_tabs action: %q", in.Action), IsError: true, Uneventful: true,
		}, nil
	}
}

func (p *browserPlugin) handleViewportTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in viewportToolInput
	if err := json.Unmarshal(run.Call.Input, &in); err != nil {
		return pluginapi.ToolResult{
			Content: "invalid browser_viewport input: " + err.Error(), IsError: true, Uneventful: true,
		}, nil
	}
	return p.executeViewport(ctx, run, in)
}

func (p *browserPlugin) executeViewport(ctx context.Context, run pluginsdk.ToolRun, in viewportToolInput) (pluginapi.ToolResult, error) {
	sid := strings.TrimSpace(run.Call.SessionID)
	if reason, tripped := p.checkShortCircuit(sid); tripped {
		return shortCircuitToolResult(ToolViewport, reason), nil
	}
	vp := normalizeViewportInput(in.Preset, in.Width, in.Height, in.Zoom)
	tab, err := run.WebBrowser().Viewport(ctx, pluginapi.WebBrowserViewportRequest{
		TabID:      strings.TrimSpace(in.TabID),
		AgentID:    strings.TrimSpace(in.AgentID),
		AgentLabel: strings.TrimSpace(in.AgentLabel),
		Viewport:   vp,
		FromAgent:  true,
	})
	if err != nil {
		p.recordShortCircuit(sid, err.Error())
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	_ = p.publishPanelEvent(ctx, run.Host, eventSurfaceUpdated, map[string]any{
		"sessionId": sid, "tabId": tab.ID, "viewport": tab.Viewport, "refresh": true,
	})
	raw, _ := json.Marshal(map[string]any{"tabId": tab.ID, "viewport": tab.Viewport})
	zoomPct := tab.Viewport.Zoom * 100
	if zoomPct <= 0 {
		zoomPct = 100
	}
	return pluginapi.ToolResult{
		Content: string(raw), Details: raw,
		Summary: fmt.Sprintf("视口 %s %.0f%%", firstNonEmpty(tab.Viewport.Preset, "responsive"), zoomPct),
	}, nil
}

func (p *browserPlugin) handleScreenshotTool(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.ToolResult{}, err
	}
	var in screenshotToolInput
	if len(bytes.TrimSpace(run.Call.Input)) > 0 {
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{
				Content: "invalid browser_screenshot input: " + err.Error(), IsError: true, Uneventful: true,
			}, nil
		}
	}
	savePath := strings.TrimSpace(in.SavePath)
	if savePath != "" && run.Call.ReadOnly {
		return pluginapi.ToolResult{
			Content: "计划模式（只读）下禁止将浏览器截图写入本地文件。", IsError: true, Summary: "计划只读模式已拒绝保存截图",
		}, nil
	}
	resp, err := run.WebBrowser().Screenshot(ctx, pluginapi.WebBrowserScreenshotRequest{
		TabID:      strings.TrimSpace(in.TabID),
		SavePath:   savePath,
		AgentID:    strings.TrimSpace(in.AgentID),
		AgentLabel: strings.TrimSpace(in.AgentLabel),
	})
	if err != nil {
		return pluginapi.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	mime := firstNonEmpty(resp.MIME, "image/png")
	payload := map[string]any{
		"tabId": resp.TabID, "url": resp.URL, "title": resp.Title,
		"mediaRef": resp.MediaRef, "mime": mime, "width": resp.Width, "height": resp.Height, "bytes": resp.Bytes,
	}
	if resp.SavedPath != "" {
		payload["savedPath"] = resp.SavedPath
	}
	raw, _ := json.Marshal(payload)
	return pluginapi.ToolResult{
		Content: string(raw), Details: raw,
		Images: []pluginapi.MediaRef{
			{
				URI: resp.MediaRef, MediaURI: resp.MediaRef, MimeType: mime,
				Alt: sanitizeSingleLine(firstNonEmpty(resp.Title, resp.URL, "Browser screenshot"), 120),
			},
		},
		Summary: fmt.Sprintf("页面截图 %dx%d", resp.Width, resp.Height),
	}, nil
}

func (p *browserPlugin) handleDeniedBrowserAction(
	ctx context.Context,
	sid, title, fallbackMsg, blockedSummary string,
	recordShortCircuit bool,
	resp pluginapi.WebBrowserActResponse,
) pluginapi.ToolResult {
	normOrigin, isHTTP := normalizeApprovableOrigin("navigation", resp.URL)
	if !isHTTP {
		// 非有效 http(s) 站点（含空地址、about:blank、about:srcdoc 等）绝不创建受阻审批横幅，
		// 避免顶栏出现点击允许无效且无法消除的僵尸横幅。
		fallback := fallbackMsg
		summary := blockedSummary
		if isBlankOrUncommittedURL(resp.URL) {
			fallback = "当前页面尚未完成导航或仍是空白页，请先通过 browser_open 打开目标网址并等待加载完成后再重试。"
			summary = "当前页面为空白页或尚未加载完成"
		}
		msg := sanitizeBlockedSummary(resp.Message, resp.URL, "", fallback)
		if recordShortCircuit {
			p.recordShortCircuit(sid, msg)
		}
		return pluginapi.ToolResult{Content: msg, IsError: true, Summary: summary}
	}

	msg := sanitizeBlockedSummary(resp.Message, resp.URL, normOrigin, fallbackMsg)
	if recordShortCircuit {
		p.recordShortCircuit(sid, msg)
	}
	p.recordBlockedApproval(
		ctx, sid, "navigation", title, msg,
		normOrigin, "browser:site:"+normOrigin, !isCloudMetadataURL(normOrigin),
	)
	return pluginapi.ToolResult{Content: msg, IsError: true, Summary: blockedSummary}
}
