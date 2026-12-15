// tools.go 实现内置浏览器全部 5 个原生工具（browser_open/act/tabs/viewport/screenshot）：
// 按站点/文件审批、正文分页与元素上限、点击遮挡检测、登录/验证墙提示以及同回复遇错短路后续非读调用。
package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/approval"
	"plume/internal/infra/storage/atomicfile"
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
	poolSID, actor := t.mgr.ResolveActor(sid, in.AgentID, in.AgentLabel)
	if target.Kind == TargetHTTP {
		t.mgr.ApproveOrigin(poolSID, target.URL)
	} else if target.Kind == TargetLocalHTML && target.LocalPath != "" {
		t.mgr.ApproveFile(poolSID, target.LocalPath)
	}
	openLabel := "打开 " + target.DisplayLabel
	prep, err := t.mgr.PrepareOpenTabForActor(sid, actor, target, in.NewTab, true)
	if err != nil {
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "browser_open 失败"}
	}
	releaseOp, lockErr := t.mgr.AcquireTabOp(ctx, poolSID, prep.Info.ID, actor, openLabel, 0, 0, true)
	if lockErr != nil {
		t.sc.RecordFailure(tc, lockErr.Error())
		return agent.ToolOutput{Content: lockErr.Error(), IsError: true, Status: "stopped"}
	}
	defer releaseOp()

	info, handle, err := t.mgr.CompleteOpenTab(ctx, prep)
	if err != nil {
		t.mgr.ReleaseTabAgentLock(poolSID, prep.Info.ID, actor.ID, "open_failed")
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true, Summary: "browser_open 失败"}
	}
	if strings.TrimSpace(in.Viewport) != "" || in.Width > 0 || in.Height > 0 {
		vpSpec := ViewportSpec{Preset: ViewportPreset(in.Viewport), Width: in.Width, Height: in.Height, Zoom: info.Viewport.Zoom}
		if updated, vErr := t.mgr.UpdateViewportForActor(ctx, sid, actor, info.ID, vpSpec, true); vErr == nil {
			info = updated
		}
	}
	if t.opts.OnPageOpened != nil {
		t.opts.OnPageOpened(poolSID, info.ID)
	}
	if t.opts.OnAgentActivity != nil {
		t.opts.OnAgentActivity(poolSID, info.ID, openLabel)
	}
	snap, err := t.mgr.WaitStable(ctx, handle, time.Duration(DefaultStableWaitMs)*time.Millisecond)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		if ctx.Err() != nil {
			t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
		}
		t.sc.RecordFailure(tc, err.Error())
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	if wall := DetectWall(snap.WallSignals); wall.Wall != WallNone {
		// 遇到登录墙或人机验证墙时立即解除当前 Agent 锁，交由用户在内置浏览器中完成验证。
		t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "wall:"+string(wall.Wall))
	} else {
		// 页面打开完成进入模型思考间隙，释放操作闸门并保持思考态租约，允许同页其他 Agent 无缝接棒。
		t.mgr.SetTabAgentThinking(poolSID, info.ID, actor)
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
	poolSID, actor := t.mgr.ResolveActor(sid, in.AgentID, in.AgentLabel)
	info, handle, err := t.mgr.ResolveHandleForActor(ctx, sid, actor, in.TabID, true)
	if err != nil {
		if !isSingleReadOnly {
			t.sc.RecordFailure(tc, err.Error())
		}
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	if isSingleReadOnly {
		releaseRead, rLockErr := t.mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, "读取页面", 0, 0, false)
		if rLockErr != nil {
			return agent.ToolOutput{Content: rLockErr.Error(), IsError: true, Status: "stopped"}
		}
		defer releaseRead()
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
			t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "wall:"+string(wall.Wall))
		}
		if info.LastPopupLogin != nil {
			t.mgr.ClearPopupLoginResult(poolSID, info.ID)
		}
		return formatPageSnapshotOutput(info, snap, nil, "已读取页面内容")
	}

	batchMode := len(in.Steps) > 0
	firstLabel := DescribeActLabel(steps[0])
	firstIdx, firstTot := 0, 0
	if batchMode {
		firstIdx, firstTot = 1, len(steps)
	}
	releaseAct, opErr := t.mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, firstLabel, firstIdx, firstTot, true)
	if opErr != nil {
		t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
		t.sc.RecordFailure(tc, opErr.Error())
		return agent.ToolOutput{Content: opErr.Error(), IsError: true, Status: "stopped"}
	}
	defer releaseAct()

	var (
		allDialogs  []DialogRecord
		stepRecords []map[string]any
		lastOutcome ActOutcome
	)
	for idx, stepReq := range steps {
		if ctx.Err() != nil {
			t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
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
			if out, blocked := t.approveEvalStep(ctx, tc, poolSID, info, handle, curURL, siteLabel, stepReq.Script); blocked {
				return out
			}
		}

		actLabel := DescribeActLabel(stepReq)
		if stepReq.Action != "read" {
			stepIdx, stepTot := 0, 0
			if batchMode {
				stepIdx, stepTot = idx+1, len(steps)
			}
			t.mgr.SetTabAgentLock(poolSID, info.ID, actor, actLabel, stepIdx, stepTot)
			if t.opts.OnAgentActivity != nil {
				t.opts.OnAgentActivity(poolSID, info.ID, actLabel)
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
					t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "wall:"+string(wall.Wall))
				}
			}
		case "wait_for":
			outcome, aErr = runWaitForCondition(ctx, handle, stepReq)
		default:
			outcome, aErr = handle.Act(ctx, stepReq)
		}
		if aErr != nil {
			if ctx.Err() != nil {
				t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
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
				t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
			}
			t.sc.RecordFailure(tc, sErr.Error())
			return agent.ToolOutput{Content: sErr.Error(), IsError: true, Summary: fmt.Sprintf("browser_act(%s) 等待页面稳定失败", stepReq.Action)}
		} else if settled {
			allDialogs = MergeDialogs(allDialogs, settledSnap.Dialogs)
			t.mgr.syncTabMeta(poolSID, info.ID, handle)
			if strings.TrimSpace(handle.URL()) != strings.TrimSpace(beforeURL) {
				t.mgr.ClearPopupLoginResult(poolSID, info.ID)
				info.LastPopupLogin = nil
			}
			if wall := DetectWall(settledSnap.WallSignals); wall.Wall != WallNone {
				t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "wall:"+string(wall.Wall))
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
					t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "cancelled")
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
			t.mgr.ReleaseTabAgentLock(poolSID, info.ID, actor.ID, "wall:"+string(wall.Wall))
		} else {
			t.mgr.SetTabAgentThinking(poolSID, info.ID, actor)
		}
		summary := fmt.Sprintf("已执行 %s 并读取页面", steps[len(steps)-1].Action)
		if batchMode {
			summary = fmt.Sprintf("已完成 %d 步浏览器操作并读取页面", len(steps))
		}
		if info.LastPopupLogin != nil {
			t.mgr.ClearPopupLoginResult(poolSID, info.ID)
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
	t.mgr.SetTabAgentThinking(poolSID, info.ID, actor)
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
	poolSID, actor := t.mgr.ResolveActor(sid, in.AgentID, in.AgentLabel)
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		tabs := t.mgr.ListTabs(poolSID)
		activeAgents := t.mgr.ActiveAgentSessions(poolSID)
		body, _ := json.Marshal(map[string]any{
			"tabs":             tabs,
			"count":            len(tabs),
			"maxTabs":          MaxTabsPerSession,
			"activeAgentCount": len(activeAgents),
		})
		return agent.ToolOutput{Content: string(body), Summary: fmt.Sprintf("共 %d 个标签页", len(tabs))}
	case "switch":
		if reason, tripped := t.sc.Check(tc); tripped {
			return shortCircuitOutput(ToolTabs+":switch", reason)
		}
		info, err := t.mgr.SwitchTabForActor(sid, actor, strings.TrimSpace(in.TabID), true)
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
		if err := t.mgr.CloseTab(poolSID, strings.TrimSpace(in.TabID)); err != nil {
			t.sc.RecordFailure(tc, err.Error())
			return agent.ToolOutput{Content: err.Error(), IsError: true}
		}
		tabs := t.mgr.ListTabs(poolSID)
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
	sid := sessionIDFromTC(tc)
	_, actor := t.mgr.ResolveActor(sid, in.AgentID, in.AgentLabel)
	info, err := t.mgr.UpdateViewportForActor(ctx, sid, actor, in.TabID, ViewportSpec{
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
	poolSID, actor := t.mgr.ResolveActor(sid, in.AgentID, in.AgentLabel)
	info, handle, err := t.mgr.ResolveHandleForActor(ctx, sid, actor, in.TabID, true)
	if err != nil {
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	releaseShot, sLockErr := t.mgr.AcquireTabOp(ctx, poolSID, info.ID, actor, "截图", 0, 0, false)
	if sLockErr != nil {
		return agent.ToolOutput{Content: sLockErr.Error(), IsError: true, Status: "stopped"}
	}
	defer releaseShot()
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
	if len(shot.PNG) == 0 {
		return agent.ToolOutput{Content: "browser screenshot returned 0 bytes: target tab view has not finished painting yet, please retry", IsError: true}
	}
	outMap := map[string]any{
		"tabId": info.ID, "url": shot.URL, "title": shot.Title,
		"width": shot.Width, "height": shot.Height, "bytes": len(shot.PNG),
	}
	if saveRaw := strings.TrimSpace(in.SavePath); saveRaw != "" {
		savedPath, saveOut := saveScreenshotToFile(ctx, tc, shot.PNG, saveRaw)
		if saveOut != nil {
			return *saveOut
		}
		outMap["savedPath"] = savedPath
	}
	rawOut, _ := json.Marshal(outMap)
	imgs := []llm.Content{{Type: "image", MediaType: "image/png", Data: base64.StdEncoding.EncodeToString(shot.PNG)}}
	return agent.ToolOutput{Content: string(rawOut), Details: rawOut, Images: imgs, Summary: fmt.Sprintf("页面截图 %dx%d", shot.Width, shot.Height)}
}

func saveScreenshotToFile(ctx context.Context, tc *agent.ToolContext, pngBytes []byte, rawPath string) (string, *agent.ToolOutput) {
	if tc != nil && tc.EffectiveReadOnly {
		out := agent.ToolOutput{Content: "计划模式（只读）下禁止将浏览器截图写入本地文件。", IsError: true, Status: "denied"}
		return "", &out
	}
	var dst string
	if tc != nil {
		dec := approval.EvaluateWrite(tc.Scope, rawPath, approval.PermissionMode(tc.Permission), false)
		if dec.Denied {
			out := agent.ToolOutput{Content: dec.DenyMessage, IsError: true, Status: "denied"}
			return "", &out
		}
		if dec.NeedAsk {
			ok, err := tc.Approve(ctx, agent.ApprovalRequest{
				ToolName:    ToolScreenshot,
				Title:       "保存浏览器截图到 " + filepath.Base(dec.Path),
				Summary:     dec.Path,
				Reason:      dec.Reason,
				Detail:      dec.Path,
				Subject:     dec.Subject,
				Plugin:      PluginID,
				AllowAlways: dec.AllowAlways,
			})
			if err != nil || !ok {
				out := agent.ToolOutput{Content: "用户拒绝保存截图到 " + dec.Path, IsError: true, Status: "denied"}
				return "", &out
			}
		}
		dst = dec.Path
	} else {
		dst = filepath.Clean(rawPath)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		out := agent.ToolOutput{Content: "创建截图目录失败: " + err.Error(), IsError: true}
		return "", &out
	}
	if err := atomicfile.WritePrivate(dst, pngBytes); err != nil {
		out := agent.ToolOutput{Content: "保存截图失败: " + err.Error(), IsError: true}
		return "", &out
	}
	return dst, nil
}
