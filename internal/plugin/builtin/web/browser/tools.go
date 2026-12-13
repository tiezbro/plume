// tools.go 实现内置浏览器全部 5 个原生工具（browser_open/act/tabs/viewport/screenshot）：
// 按站点/文件审批、正文分页与元素上限、点击遮挡检测、登录/验证墙提示以及同回复遇错短路后续非读调用。
package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
)

// ToolOptions 配置浏览器工具组的外部回调与数据目录。
type ToolOptions struct {
	DataDir         string
	HomeDir         string
	OnPageOpened    func(sessionID, tabID string)
	OnAgentActivity func(sessionID, tabID, actionLabel string)
}

// NewTools 构建全套 5 个内置浏览器 Agent 工具及配套短路追踪器。
func NewTools(mgr *Manager, opts ToolOptions) ([]agent.Tool, *BatchShortCircuit) {
	sc := NewBatchShortCircuit()
	tools := []agent.Tool{
		&openTool{mgr: mgr, opts: opts, sc: sc},
		&actTool{mgr: mgr, opts: opts, sc: sc},
		&tabsTool{mgr: mgr, sc: sc},
		&viewportTool{mgr: mgr, sc: sc},
		&screenshotTool{mgr: mgr, opts: opts},
	}
	return tools, sc
}

// --- 1. browser_open ---

type openTool struct {
	mgr  *Manager
	opts ToolOptions
	sc   *BatchShortCircuit
}

func (t *openTool) Definition() llm.ToolDefinition { return openToolDef() }
func (t *openTool) ReadOnly() bool                 { return false }
func (t *openTool) Meta() prompt.ToolMeta          { return browserToolMeta(ToolOpen, prompt.ToolKindCommand) }

func (t *openTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	if reason, tripped := t.sc.Check(tc); tripped {
		return shortCircuitOutput(ToolOpen, reason)
	}
	var in openInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "invalid browser_open input: " + err.Error(), IsError: true, SkipRepetition: true}
	}
	if tc != nil && tc.EffectiveReadOnly {
		msg := "计划模式（只读）下禁止调用 browser_open 导航或打开新页面。"
		t.sc.RecordFailure(tc, msg)
		return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: "计划只读模式已拒绝 browser_open"}
	}
	polOpts := effectivePolicyOptions(t.opts, tc)
	target, err := ResolveTarget(in.URL, polOpts)
	if err != nil {
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "browser_open: 地址被策略拦截"}
	}
	localReadAllowed := true
	if target.Kind == TargetLocalHTML {
		allowed, blocked, denyReason := checkLocalFileReadPolicy(tc, t.opts, target.LocalPath)
		if blocked {
			t.sc.RecordFailure(tc, denyReason)
			return agent.ToolOutput{Content: denyReason, IsError: true, Status: "denied", Summary: "browser_open: 机密或受保护文件已拦截"}
		}
		localReadAllowed = allowed
	}
	isMetadata := target.Kind == TargetHTTP && IsCloudMetadataURL(target.URL)
	autoApprove := isFullAccessInteractive(tc) && !isMetadata && (target.Kind != TargetLocalHTML || localReadAllowed)
	if tc != nil && !autoApprove {
		reason := ""
		allowAlways := true
		if isMetadata {
			reason = "目标地址命中云元数据/SSRF 黑名单，禁止自动放行或永久授权，必须人工显式确认。"
			allowAlways = false
		}
		ok, aErr := tc.Approve(ctx, agent.ApprovalRequest{
			ToolName:     ToolOpen,
			Title:        fmt.Sprintf("在内置浏览器中打开 %s", target.DisplayLabel),
			Summary:      target.URL,
			Reason:       reason,
			Detail:       target.URL,
			Subject:      target.ApprovalSubject,
			Plugin:       PluginID,
			AllowAlways:  allowAlways,
			IsEscalation: isMetadata,
		})
		if aErr != nil {
			t.sc.RecordFailure(tc, aErr.Error())
			return agent.ToolOutput{Content: "approval error: " + aErr.Error(), IsError: true, Status: "stopped"}
		}
		if !ok {
			msg := fmt.Sprintf("用户拒绝在内置浏览器中打开 %s", target.DisplayLabel)
			t.sc.RecordFailure(tc, msg)
			return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: msg}
		}
	}
	sid := sessionIDFromTC(tc)
	if target.Kind == TargetHTTP {
		t.mgr.ApproveOrigin(sid, target.URL)
	} else if target.Kind == TargetLocalHTML && target.LocalPath != "" {
		t.mgr.ApproveFile(sid, target.LocalPath)
	}
	openLabel := "打开 " + target.DisplayLabel
	t.mgr.SetAgentLock(sid, "", openLabel, 0, 0)
	info, handle, err := t.mgr.OpenTab(ctx, sid, target, in.NewTab, true)
	if err != nil {
		t.mgr.ReleaseAgentLock(sid, "open_failed")
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "browser_open 失败"}
	}
	t.mgr.SetAgentLock(sid, info.ID, openLabel, 0, 0)
	if t.opts.OnPageOpened != nil {
		t.opts.OnPageOpened(sid, info.ID)
	}
	if t.opts.OnAgentActivity != nil {
		t.opts.OnAgentActivity(sid, info.ID, openLabel)
	}
	snap, err := t.mgr.WaitStable(ctx, handle, time.Duration(DefaultStableWaitMs)*time.Millisecond)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		if ctx.Err() != nil {
			t.mgr.ReleaseAgentLock(sid, "cancelled")
		}
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	if wall := DetectWall(snap.WallSignals); wall.Wall != WallNone {
		// 遇到登录墙或人机验证墙时立即解除操作锁，交由用户在内置浏览器中完成验证。
		t.mgr.ReleaseAgentLock(sid, "wall:"+string(wall.Wall))
	} else {
		// 页面打开完成进入模型思考间隙，保持锁定并将页面光标切换为思考四点脉冲态。
		t.mgr.SetAgentThinking(sid, info.ID)
	}
	return formatPageSnapshotOutput(info, snap, nil, "已打开 "+target.DisplayLabel)
}

// --- 2. browser_act ---

type actTool struct {
	mgr  *Manager
	opts ToolOptions
	sc   *BatchShortCircuit
}

func (t *actTool) Definition() llm.ToolDefinition { return actToolDef() }
func (t *actTool) ReadOnly() bool                 { return false }
func (t *actTool) Meta() prompt.ToolMeta          { return browserToolMeta(ToolAct, prompt.ToolKindCommand) }

func (t *actTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in actInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "invalid browser_act input: " + err.Error(), IsError: true, SkipRepetition: true}
	}
	steps, sErr := buildActSteps(in)
	if sErr != nil {
		return agent.ToolOutput{Content: sErr.Error(), IsError: true, SkipRepetition: true}
	}
	isSingleReadOnly := len(steps) == 1 && steps[0].Action == "read"
	if !isSingleReadOnly {
		if tc != nil && tc.EffectiveReadOnly {
			msg := fmt.Sprintf("计划模式（只读）下禁止执行 browser_act(%s) 写交互或页面脚本。", steps[0].Action)
			t.sc.RecordFailure(tc, msg)
			return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: "计划只读模式已拒绝 " + steps[0].Action}
		}
		if reason, tripped := t.sc.Check(tc); tripped {
			return shortCircuitOutput(ToolAct+":"+steps[0].Action, reason)
		}
	}

	sid := sessionIDFromTC(tc)
	info, handle, err := t.mgr.ResolveHandle(ctx, sid, in.TabID, true)
	if err != nil {
		if !isSingleReadOnly {
			t.sc.RecordFailure(tc, err.Error())
		}
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	if isSingleReadOnly {
		curURL := firstNonEmpty(handle.URL(), info.URL)
		siteLabel, approved, denyReason := checkPageApprovedForContext(t.mgr, tc, t.opts, curURL, info.LocalPath)
		if !approved {
			msg := firstNonEmpty(denyReason, fmt.Sprintf("当前页面 %s 未获审批，请先通过 browser_open 重新向用户审批后再执行 read。", firstNonEmpty(siteLabel, curURL)))
			return denyUnapprovedPage(info, handle, msg, "未获批页面操作已拦截")
		}
		offset, maxChars := clampReadParams(in.Offset, in.MaxChars)
		snap, rErr := handle.ReadSnapshot(ctx, PageReadRequest{Selector: steps[0].Selector, Offset: offset, MaxChars: maxChars})
		if rErr != nil {
			return agent.ToolOutput{Content: rErr.Error(), IsError: true}
		}
		if wall := DetectWall(snap.WallSignals); wall.Wall != WallNone {
			t.mgr.ReleaseAgentLock(sid, "wall:"+string(wall.Wall))
		}
		if info.LastPopupLogin != nil {
			t.mgr.ClearPopupLoginResult(sid, info.ID)
		}
		return formatPageSnapshotOutput(info, snap, nil, "已读取页面内容")
	}

	var (
		allDialogs  []DialogRecord
		stepRecords []map[string]any
		lastOutcome ActOutcome
		batchMode   = len(in.Steps) > 0
	)
	for idx, stepReq := range steps {
		if ctx.Err() != nil {
			t.mgr.ReleaseAgentLock(sid, "cancelled")
			t.sc.RecordFailure(tc, ctx.Err().Error())
			return agent.ToolOutput{Content: ctx.Err().Error(), IsError: true, Status: "stopped"}
		}
		curURL := firstNonEmpty(handle.URL(), info.URL)
		siteLabel, approved, denyReason := checkPageApprovedForContext(t.mgr, tc, t.opts, curURL, info.LocalPath)
		if !approved {
			msg := firstNonEmpty(denyReason, fmt.Sprintf("当前页面 %s 未获审批，请先通过 browser_open 重新向用户审批后再执行 %s。", firstNonEmpty(siteLabel, curURL), stepReq.Action))
			t.sc.RecordFailure(tc, msg)
			return denyUnapprovedPage(info, handle, msg, "未获批页面操作已拦截")
		}
		if stepReq.Action == "eval" {
			if out, blocked := t.approveEvalStep(ctx, tc, sid, info, handle, curURL, siteLabel, stepReq.Script); blocked {
				return out
			}
		}

		actLabel := DescribeActLabel(stepReq)
		if stepReq.Action != "read" {
			stepIdx, stepTot := 0, 0
			if batchMode {
				stepIdx, stepTot = idx+1, len(steps)
			}
			t.mgr.SetAgentLock(sid, info.ID, actLabel, stepIdx, stepTot)
			if t.opts.OnAgentActivity != nil {
				t.opts.OnAgentActivity(sid, info.ID, actLabel)
			}
		}

		var (
			outcome   ActOutcome
			aErr      error
			beforeURL = handle.URL()
		)
		switch stepReq.Action {
		case "read":
			offset, maxChars := clampReadParams(in.Offset, in.MaxChars)
			snap, rErr := handle.ReadSnapshot(ctx, PageReadRequest{Selector: stepReq.Selector, Offset: offset, MaxChars: maxChars})
			if rErr != nil {
				aErr = rErr
			} else {
				outcome = ActOutcome{OK: true, Message: "read snapshot", Value: snap.Title, Dialogs: snap.Dialogs}
				if wall := DetectWall(snap.WallSignals); wall.Wall != WallNone {
					t.mgr.ReleaseAgentLock(sid, "wall:"+string(wall.Wall))
				}
			}
		case "wait_for":
			outcome, aErr = runWaitForCondition(ctx, handle, stepReq)
		default:
			outcome, aErr = handle.Act(ctx, stepReq)
		}
		if aErr != nil {
			if ctx.Err() != nil {
				t.mgr.ReleaseAgentLock(sid, "cancelled")
			}
			t.sc.RecordFailure(tc, aErr.Error())
			return agent.ToolOutput{Content: aErr.Error(), IsError: true, Summary: fmt.Sprintf("browser_act(%s) 失败", stepReq.Action)}
		}
		allDialogs = MergeDialogs(allDialogs, outcome.Dialogs)
		lastOutcome = outcome
		if !outcome.OK {
			msg := outcome.Message
			if outcome.Occluded {
				msg = fmt.Sprintf("click blocked: target element is occluded by %s (%s). Dismiss the covering element or scroll before retrying.", outcome.OccludedBy, outcome.OccludedSelector)
			}
			if msg == "" {
				msg = fmt.Sprintf("browser_act(%s) failed", stepReq.Action)
			}
			t.sc.RecordFailure(tc, msg)
			payloadMap := map[string]any{
				"tabId": info.ID, "action": stepReq.Action, "ok": false,
				"occluded": outcome.Occluded, "occludedBy": outcome.OccludedBy,
				"occludedSelector": outcome.OccludedSelector, "error": msg,
			}
			if batchMode {
				payloadMap["completedSteps"] = idx
				payloadMap["failedStep"] = idx
				payloadMap["totalSteps"] = len(steps)
				payloadMap["steps"] = stepRecords
			}
			if len(allDialogs) > 0 {
				payloadMap["dialogs"] = allDialogs
			}
			payload, _ := json.Marshal(payloadMap)
			return agent.ToolOutput{Content: string(payload), IsError: true, Summary: msg}
		}
		if settledSnap, settled, sErr := settleNavigationAfterAct(ctx, t.mgr, handle, stepReq.Action, beforeURL, outcome.MayNavigate); sErr != nil {
			if ctx.Err() != nil {
				t.mgr.ReleaseAgentLock(sid, "cancelled")
			}
			t.sc.RecordFailure(tc, sErr.Error())
			return agent.ToolOutput{Content: sErr.Error(), IsError: true, Summary: fmt.Sprintf("browser_act(%s) 等待页面稳定失败", stepReq.Action)}
		} else if settled {
			allDialogs = MergeDialogs(allDialogs, settledSnap.Dialogs)
			t.mgr.syncTabMeta(sid, info.ID, handle)
			if strings.TrimSpace(handle.URL()) != strings.TrimSpace(beforeURL) {
				t.mgr.ClearPopupLoginResult(sid, info.ID)
				info.LastPopupLogin = nil
			}
			if wall := DetectWall(settledSnap.WallSignals); wall.Wall != WallNone {
				t.mgr.ReleaseAgentLock(sid, "wall:"+string(wall.Wall))
			}
		}
		if batchMode {
			rec := map[string]any{"index": idx, "action": stepReq.Action, "ok": true, "message": outcome.Message}
			if outcome.TargetText != "" {
				rec["targetText"] = outcome.TargetText
			}
			stepRecords = append(stepRecords, rec)
			if idx+1 < len(steps) {
				if pErr := paceBatchVisualStep(ctx, handle, stepReq.Action, steps[idx+1].Action); pErr != nil {
					t.mgr.ReleaseAgentLock(sid, "cancelled")
					t.sc.RecordFailure(tc, pErr.Error())
					return agent.ToolOutput{Content: pErr.Error(), IsError: true, Status: "stopped"}
				}
			}
		}
	}

	lastOutcome.Dialogs = allDialogs
	if in.Read {
		offset, maxChars := clampReadParams(in.Offset, in.MaxChars)
		snap, rErr := handle.ReadSnapshot(ctx, PageReadRequest{Offset: offset, MaxChars: maxChars})
		if rErr != nil {
			return agent.ToolOutput{Content: rErr.Error(), IsError: true}
		}
		if wall := DetectWall(snap.WallSignals); wall.Wall != WallNone {
			t.mgr.ReleaseAgentLock(sid, "wall:"+string(wall.Wall))
		} else {
			t.mgr.SetAgentThinking(sid, info.ID)
		}
		summary := fmt.Sprintf("已执行 %s 并读取页面", steps[len(steps)-1].Action)
		if batchMode {
			summary = fmt.Sprintf("已完成 %d 步浏览器操作并读取页面", len(steps))
		}
		if info.LastPopupLogin != nil {
			t.mgr.ClearPopupLoginResult(sid, info.ID)
		}
		return formatPageSnapshotOutput(info, snap, &lastOutcome, summary)
	}
	res := map[string]any{
		"tabId": info.ID, "url": handle.URL(), "title": handle.Title(),
		"action": steps[len(steps)-1].Action, "ok": true, "message": lastOutcome.Message,
	}
	if lastOutcome.TargetText != "" {
		res["targetText"] = lastOutcome.TargetText
	}
	if lastOutcome.Value != nil {
		res["value"] = lastOutcome.Value
	}
	if batchMode {
		res["completedSteps"] = len(steps)
		res["totalSteps"] = len(steps)
		res["steps"] = stepRecords
	}
	if len(allDialogs) > 0 {
		res["dialogs"] = allDialogs
	}
	t.mgr.SetAgentThinking(sid, info.ID)
	rawOut, _ := json.Marshal(res)
	summary := fmt.Sprintf("browser_act(%s)", steps[0].Action)
	if batchMode {
		summary = fmt.Sprintf("已完成 %d 步浏览器操作", len(steps))
	}
	return agent.ToolOutput{Content: string(rawOut), Details: rawOut, Summary: summary}
}

// --- 3. browser_tabs ---

type tabsTool struct {
	mgr *Manager
	sc  *BatchShortCircuit
}

func (t *tabsTool) Definition() llm.ToolDefinition { return tabsToolDef() }
func (t *tabsTool) ReadOnly() bool                 { return false }
func (t *tabsTool) Meta() prompt.ToolMeta          { return browserToolMeta(ToolTabs, prompt.ToolKindModify) }

func (t *tabsTool) Execute(_ context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in tabsInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "invalid browser_tabs input: " + err.Error(), IsError: true, SkipRepetition: true}
	}
	sid := sessionIDFromTC(tc)
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		tabs := t.mgr.ListTabs(sid)
		body, _ := json.Marshal(map[string]any{"tabs": tabs, "count": len(tabs), "maxTabs": MaxTabsPerSession})
		return agent.ToolOutput{Content: string(body), Summary: fmt.Sprintf("共 %d 个标签页", len(tabs))}
	case "switch":
		if reason, tripped := t.sc.Check(tc); tripped {
			return shortCircuitOutput(ToolTabs+":switch", reason)
		}
		info, err := t.mgr.SwitchTab(sid, strings.TrimSpace(in.TabID), true)
		if err != nil {
			t.sc.RecordFailure(tc, err.Error())
			return agent.ToolOutput{Content: err.Error(), IsError: true}
		}
		body, _ := json.Marshal(map[string]any{"tab": info, "stealUserFocus": false})
		return agent.ToolOutput{Content: string(body), Summary: "已切换 Agent 目标页 " + info.ID}
	case "close":
		if reason, tripped := t.sc.Check(tc); tripped {
			return shortCircuitOutput(ToolTabs+":close", reason)
		}
		if err := t.mgr.CloseTab(sid, strings.TrimSpace(in.TabID)); err != nil {
			t.sc.RecordFailure(tc, err.Error())
			return agent.ToolOutput{Content: err.Error(), IsError: true}
		}
		tabs := t.mgr.ListTabs(sid)
		body, _ := json.Marshal(map[string]any{"closed": in.TabID, "remaining": len(tabs)})
		return agent.ToolOutput{Content: string(body), Summary: "已关闭标签页 " + in.TabID}
	default:
		return agent.ToolOutput{Content: fmt.Sprintf("unknown browser_tabs action: %q", in.Action), IsError: true, SkipRepetition: true}
	}
}

// --- 4. browser_viewport ---

type viewportTool struct {
	mgr *Manager
	sc  *BatchShortCircuit
}

func (t *viewportTool) Definition() llm.ToolDefinition { return viewportToolDef() }
func (t *viewportTool) ReadOnly() bool                 { return false }
func (t *viewportTool) Meta() prompt.ToolMeta {
	return browserToolMeta(ToolViewport, prompt.ToolKindModify)
}

func (t *viewportTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	if reason, tripped := t.sc.Check(tc); tripped {
		return shortCircuitOutput(ToolViewport, reason)
	}
	var in viewportInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return agent.ToolOutput{Content: "invalid browser_viewport input: " + err.Error(), IsError: true, SkipRepetition: true}
	}
	info, err := t.mgr.UpdateViewport(ctx, sessionIDFromTC(tc), in.TabID, ViewportSpec{
		Preset: ViewportPreset(in.Preset),
		Width:  in.Width,
		Height: in.Height,
		Zoom:   in.Zoom,
	}, true)
	if err != nil {
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	body, _ := json.Marshal(map[string]any{"tabId": info.ID, "viewport": info.Viewport})
	return agent.ToolOutput{Content: string(body), Summary: fmt.Sprintf("视口 %s %.0f%%", info.Viewport.Preset, info.Viewport.Zoom*100)}
}

// --- 5. browser_screenshot（免审批） ---

type screenshotTool struct {
	mgr  *Manager
	opts ToolOptions
}

func (t *screenshotTool) Definition() llm.ToolDefinition { return screenshotToolDef() }
func (t *screenshotTool) ReadOnly() bool                 { return true }
func (t *screenshotTool) Meta() prompt.ToolMeta {
	return browserToolMeta(ToolScreenshot, prompt.ToolKindView)
}

func (t *screenshotTool) Execute(ctx context.Context, tc *agent.ToolContext, raw json.RawMessage) agent.ToolOutput {
	var in screenshotInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return agent.ToolOutput{Content: "invalid browser_screenshot input: " + err.Error(), IsError: true, SkipRepetition: true}
		}
	}
	sid := sessionIDFromTC(tc)
	info, handle, err := t.mgr.ResolveHandle(ctx, sid, in.TabID, true)
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	curURL := firstNonEmpty(handle.URL(), info.URL)
	if siteLabel, approved, denyReason := checkPageApprovedForContext(t.mgr, tc, t.opts, curURL, info.LocalPath); !approved {
		msg := denyReason
		if msg == "" {
			msg = fmt.Sprintf("当前页面 %s 未获审批，禁止截图，请先通过 browser_open 向用户审批。", firstNonEmpty(siteLabel, curURL))
		}
		return denyUnapprovedPage(info, handle, msg, "未获批页面截图已拦截")
	}
	shot, err := handle.Screenshot(ctx)
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	rawOut, _ := json.Marshal(map[string]any{
		"tabId": info.ID, "url": shot.URL, "title": shot.Title,
		"width": shot.Width, "height": shot.Height, "bytes": len(shot.PNG),
	})
	var imgs []llm.Content
	if len(shot.PNG) > 0 {
		imgs = []llm.Content{{Type: "image", MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(shot.PNG)}}
	}
	return agent.ToolOutput{Content: string(rawOut), Details: rawOut, Images: imgs, Summary: fmt.Sprintf("页面截图 %dx%d", shot.Width, shot.Height)}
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
