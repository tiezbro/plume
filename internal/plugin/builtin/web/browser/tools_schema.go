// tools_schema.go 定义 5 个内置浏览器 Agent 工具的 Schema、参数结构、批处理短路追踪与快照格式化。
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	_ "embed"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

type openInput struct {
	URL        string `json:"url"`
	NewTab     bool   `json:"newTab,omitempty"`
	Viewport   string `json:"viewport,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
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

type actInput struct {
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

type tabsInput struct {
	Action     string `json:"action"`
	TabID      string `json:"tabId,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	AgentLabel string `json:"agentLabel,omitempty"`
}

type viewportInput struct {
	TabID      string  `json:"tabId,omitempty"`
	AgentID    string  `json:"agentId,omitempty"`
	AgentLabel string  `json:"agentLabel,omitempty"`
	Preset     string  `json:"preset,omitempty"`
	Width      int     `json:"width,omitempty"`
	Height     int     `json:"height,omitempty"`
	Zoom       float64 `json:"zoom,omitempty"`
}

type screenshotInput struct {
	TabID      string `json:"tabId,omitempty"`
	SavePath   string `json:"savePath,omitempty"`
	AgentID    string `json:"agentId,omitempty"`
	AgentLabel string `json:"agentLabel,omitempty"`
}

type sessionCtxKey struct{}

// WithSessionID 把 sessionID 写入上下文，供 BeforeModel 钩子按会话精准清理批处理短路状态。
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionCtxKey{}, strings.TrimSpace(sessionID))
}

// SessionIDFromContext 从上下文取出当前会话 ID。
func SessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if sid, ok := ctx.Value(sessionCtxKey{}).(string); ok && strings.TrimSpace(sid) != "" {
		return strings.TrimSpace(sid)
	}
	return ""
}

// BatchShortCircuit 追踪同一轮同一助手回复中非读浏览器调用的失败状态，遇错即短路同回复后续非读调用。
type BatchShortCircuit struct {
	mu          sync.Mutex
	failed      map[string]string
	callSession map[string]string
}

// NewBatchShortCircuit 创建新的批处理短路追踪器。
func NewBatchShortCircuit() *BatchShortCircuit {
	return &BatchShortCircuit{
		failed:      map[string]string{},
		callSession: map[string]string{},
	}
}

func (b *BatchShortCircuit) batchKey(tc *agent.ToolContext) string {
	if tc == nil {
		return ""
	}
	sid := normalizeSessionID(tc.SessionID)
	return sid + "\x00" + strings.TrimSpace(tc.TurnID)
}

// ResetTurn 在新一轮或每步模型调用前按会话清理旧的短路状态，绝不跨会话互相抹除。
func (b *BatchShortCircuit) ResetTurn(sessionID, turnID string) {
	if b == nil {
		return
	}
	sid := normalizeSessionID(sessionID)
	b.mu.Lock()
	if strings.TrimSpace(turnID) == "" {
		prefix := sid + "\x00"
		for k := range b.failed {
			if strings.HasPrefix(k, prefix) {
				delete(b.failed, k)
			}
		}
		for cid, owner := range b.callSession {
			if owner == sid {
				delete(b.callSession, cid)
			}
		}
	} else {
		delete(b.failed, sid+"\x00"+strings.TrimSpace(turnID))
	}
	b.mu.Unlock()
}

// Check 返回当前同回复中是否已有前置非读浏览器调用失败。
func (b *BatchShortCircuit) Check(tc *agent.ToolContext) (string, bool) {
	if b == nil {
		return "", false
	}
	key := b.batchKey(tc)
	if key == "" {
		return "", false
	}
	b.mu.Lock()
	reason, ok := b.failed[key]
	b.mu.Unlock()
	return reason, ok
}

// RecordFailure 记录当前同回复中一次非读调用失败。
func (b *BatchShortCircuit) RecordFailure(tc *agent.ToolContext, reason string) {
	if b == nil {
		return
	}
	key := b.batchKey(tc)
	if key == "" {
		return
	}
	sid := normalizeSessionID(tc.SessionID)
	callID := strings.TrimSpace(tc.CallID)
	b.mu.Lock()
	if _, exists := b.failed[key]; !exists {
		b.failed[key] = strings.TrimSpace(reason)
	}
	if callID != "" {
		b.callSession[callID] = sid
	}
	b.mu.Unlock()
}

// NewBatchResetHook 返回在每次模型请求前仅清理当前会话短路态的钩子，确保多会话并发时互不误清。
func NewBatchResetHook(sc *BatchShortCircuit, resolvers ...func(context.Context) string) agent.Hook {
	return agent.Hook{
		Name: "plume.browser.batch-reset",
		BeforeModel: func(ctx context.Context, history []llm.Message) []llm.Message {
			if sc == nil {
				return history
			}
			sid := resolveHookSessionID(ctx, resolvers)
			if sid != "" {
				sc.ResetTurn(sid, "")
				return history
			}
			// 若调用上下文未显式绑定 sessionID，则按最近一条 tool_result 的 CallID 反查所属会话精准清理。
			if len(history) > 0 {
				last := history[len(history)-1]
				var matched []string
				sc.mu.Lock()
				for _, c := range last.Content {
					if c.Type == "tool_result" && c.ToolUseID != "" {
						if owner := sc.callSession[c.ToolUseID]; owner != "" {
							matched = append(matched, owner)
						}
					}
				}
				sc.mu.Unlock()
				for _, owner := range matched {
					sc.ResetTurn(owner, "")
				}
			}
			return history
		},
	}
}

func resolveHookSessionID(ctx context.Context, resolvers []func(context.Context) string) string {
	for _, fn := range resolvers {
		if fn != nil {
			if sid := strings.TrimSpace(fn(ctx)); sid != "" {
				return sid
			}
		}
	}
	return SessionIDFromContext(ctx)
}

func openToolDef() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        ToolOpen,
		Description: "Open an http/https URL or validated local single .html file in Plume's built-in browser (requires per-site/file approval), wait up to 5s for content stability, and return page text, up to 120 interactive elements, and sign-in/verification wall signals.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":      map[string]any{"type": "string", "description": "Target http/https URL or local .html file path."},
				"newTab":   map[string]any{"type": "boolean", "description": "Open in a new tab instead of reusing the current Agent tab."},
				"viewport": map[string]any{"type": "string", "enum": []string{"desktop", "tablet", "mobile", "responsive", "custom"}, "description": "Optional viewport preset (defaults to desktop 1280x800 for agent-opened tabs)."},
				"width":    map[string]any{"type": "integer", "description": "Optional custom CSS viewport width (320-3840)."},
				"height":   map[string]any{"type": "integer", "description": "Optional custom CSS viewport height (240-2160)."},
			},
			"required": []string{"url"},
		},
	}
}

func actStepSchemaProps() map[string]any {
	actions := []string{
		"read", "click", "type", "hover", "move", "drag",
		"scroll", "press", "eval", "wait", "wait_for", "back", "forward", "reload",
	}
	return map[string]any{
		"action":     map[string]any{"type": "string", "enum": actions},
		"ref":        map[string]any{"type": "string", "description": "Short element ref ID from the latest snapshot (e.g. 'e1')."},
		"selector":   map[string]any{"type": "string"},
		"text":       map[string]any{"type": "string"},
		"x":          map[string]any{"type": "integer"},
		"y":          map[string]any{"type": "integer"},
		"toX":        map[string]any{"type": "integer"},
		"toY":        map[string]any{"type": "integer"},
		"toRef":      map[string]any{"type": "string", "description": "Short target element ref ID for drag."},
		"toSelector": map[string]any{"type": "string"},
		"dx":         map[string]any{"type": "integer"},
		"dy":         map[string]any{"type": "integer"},
		"key":        map[string]any{"type": "string"},
		"script":     map[string]any{"type": "string"},
		"waitMs":     map[string]any{"type": "integer"},
		"timeoutMs":  map[string]any{"type": "integer", "description": "Timeout in ms for wait_for (default 5000, max 10000)."},
		"state":      map[string]any{"type": "string", "enum": []string{"visible", "hidden", "attached", "detached"}},
		"label":      map[string]any{"type": "string", "description": "Short human-readable target name for virtual cursor & live status (e.g. '登录按钮', '搜索框')."},
	}
}

func actToolDef() llm.ToolDefinition {
	props := actStepSchemaProps()
	props["tabId"] = map[string]any{"type": "string"}
	props["read"] = map[string]any{"type": "boolean"}
	props["offset"] = map[string]any{"type": "integer"}
	props["maxChars"] = map[string]any{"type": "integer"}
	props["steps"] = map[string]any{
		"type":        "array",
		"description": "Optional ordered list of up to 20 actions to execute consecutively in one call (e.g. type -> click -> wait_for -> click). Stops immediately on first failure.",
		"items": map[string]any{
			"type":       "object",
			"properties": actStepSchemaProps(),
			"required":   []string{"action"},
		},
	}
	return llm.ToolDefinition{
		Name:        ToolAct,
		Description: "Interact with or read a built-in browser tab. Supports single action or batched `steps` pipeline: read, click, type, hover, move, drag, scroll, press, eval, wait, wait_for, back, forward, and reload. Set read=true to return updated text and interactive elements after execution.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": props,
		},
	}
}

func tabsToolDef() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        ToolTabs,
		Description: "List, switch (Agent target only, without stealing user's active tab), or close built-in browser tabs in the current session.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"list", "switch", "close"}},
				"tabId":  map[string]any{"type": "string"},
			},
			"required": []string{"action"},
		},
	}
}

func viewportToolDef() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        ToolViewport,
		Description: "Set browser tab zoom factor (0.25..3.0) and viewport preset (responsive, desktop, tablet, mobile) or custom width/height.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tabId":  map[string]any{"type": "string"},
				"preset": map[string]any{"type": "string", "enum": []string{"responsive", "desktop", "tablet", "mobile", "custom"}},
				"width":  map[string]any{"type": "integer"},
				"height": map[string]any{"type": "integer"},
				"zoom":   map[string]any{"type": "number"},
			},
		},
	}
}

func screenshotToolDef() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        ToolScreenshot,
		Description: "Capture a PNG screenshot of the active or specified built-in browser tab without requiring extra approval. Optionally pass savePath to save the PNG directly into the workspace.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tabId":    map[string]any{"type": "string"},
				"savePath": map[string]any{"type": "string", "description": "Optional workspace file path (relative or absolute) to directly save the captured PNG (e.g. 'output/page.png')."},
			},
		},
	}
}

func browserToolMeta(name string, kind prompt.ToolKind) prompt.ToolMeta {
	return prompt.ToolMeta{Name: name, Kind: kind, Plugin: PluginID}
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

// PaginateText 按 Unicode rune 切片正文并计算 nextOffset。
func PaginateText(full string, offset, maxChars int) (slice string, total int, nextOffset int) {
	offset, maxChars = clampReadParams(offset, maxChars)
	runes := []rune(full)
	total = len(runes)
	if offset >= total {
		return "", total, 0
	}
	end := offset + maxChars
	if end > total {
		end = total
	}
	if end < total {
		nextOffset = end
	}
	return string(runes[offset:end]), total, nextOffset
}

// CapInteractiveElements 把可操作元素列表严格截断到 MaxInteractiveElements（120）以内。
func CapInteractiveElements(els []InteractiveElement) []InteractiveElement {
	if len(els) <= MaxInteractiveElements {
		return els
	}
	out := make([]InteractiveElement, MaxInteractiveElements)
	copy(out, els[:MaxInteractiveElements])
	return out
}

func formatPageSnapshotOutput(info TabInfo, snap PageSnapshot, outcome *ActOutcome, summary string) agent.ToolOutput {
	els := CapInteractiveElements(snap.Elements)
	wall := DetectWall(snap.WallSignals)
	payload := map[string]any{
		"tabId":      info.ID,
		"url":        firstNonEmpty(snap.URL, info.URL),
		"title":      firstNonEmpty(snap.Title, info.Title),
		"text":       snap.Text,
		"totalChars": snap.TotalChars,
		"offset":     snap.Offset,
		"elements":   els,
	}
	vpOut := map[string]any{"preset": string(info.Viewport.Preset), "zoom": info.Viewport.Zoom}
	if info.Viewport.Width > 0 {
		vpOut["targetWidth"], vpOut["targetHeight"] = info.Viewport.Width, info.Viewport.Height
	}
	if snap.ViewportWidth > 0 && snap.ViewportHeight > 0 {
		vpOut["innerWidth"], vpOut["innerHeight"] = snap.ViewportWidth, snap.ViewportHeight
	}
	payload["viewport"] = vpOut
	if snap.NextOffset > 0 {
		payload["nextOffset"] = snap.NextOffset
	}
	if snap.FallbackFullPage {
		payload["fallbackFullPage"] = true
	}
	if outcome != nil {
		payload["actionOk"] = outcome.OK
		if outcome.Message != "" {
			payload["actionMessage"] = outcome.Message
		}
		if outcome.Value != nil {
			payload["actionValue"] = outcome.Value
		}
	}
	var dialogs []DialogRecord
	if outcome != nil {
		dialogs = MergeDialogs(outcome.Dialogs, snap.Dialogs)
	} else {
		dialogs = snap.Dialogs
	}
	if len(dialogs) > 0 {
		payload["dialogs"] = dialogs
	}
	if wall.Wall != WallNone {
		payload["wall"] = string(wall.Wall)
		if wall.Provider != "" {
			payload["wallProvider"] = wall.Provider
		}
		payload["wallReason"] = wall.Reason
		payload["wallHint"] = wall.Hint
	}
	if info.LastPopupLogin != nil {
		payload["popupLogin"] = info.LastPopupLogin
	}
	raw, _ := json.Marshal(payload)
	return agent.ToolOutput{Content: string(raw), Details: raw, Summary: summary}
}

func shortCircuitOutput(op, reason string) agent.ToolOutput {
	msg := fmt.Sprintf("已短路 %s：同回复前序浏览器操作已失败（%s），请先检查当前页面状态再继续。", op, reason)
	return agent.ToolOutput{Content: msg, IsError: true, Summary: "已短路后续浏览器操作"}
}

func sessionIDFromTC(tc *agent.ToolContext) string {
	if tc == nil {
		return ""
	}
	return tc.SessionID
}

const (
	// PluginID 是内置浏览器的保留插件标识（不可停用）。
	PluginID = "plume.browser"
	// PanelKind 是内置浏览器在右侧多标签面板中的面板类型标识。
	PanelKind = "browser"
	// LocalScheme 是受控服务本机单 .html 文件的自定义 WebView 协议名。
	LocalScheme = "plume-local"

	ToolOpen       = "browser_open"
	ToolAct        = "browser_act"
	ToolTabs       = "browser_tabs"
	ToolViewport   = "browser_viewport"
	ToolScreenshot = "browser_screenshot"

	// MaxTabsPerSession 限制单个会话内最多同时打开的标签页数量。
	MaxTabsPerSession = 20
	// MaxWarmSessions 限制后台保活的最近使用会话数量（不含当前轮正在使用浏览器的会话）。
	MaxWarmSessions = 3
	// DefaultReadChars 是单次读取正文默认返回字符上限。
	DefaultReadChars = 8000
	// MaxReadChars 是单次读取正文允许的最大字符上限。
	MaxReadChars = 40000
	// MaxInteractiveElements 是单次返回页面可操作元素的硬上限。
	MaxInteractiveElements = 120
	// DefaultStableWaitMs 是 browser_open 等待正文稳定的最大时长（5 秒）。
	DefaultStableWaitMs = 5000
	// MaxActSteps 限制单次 browser_act 批量流水线最多包含的步骤数。
	MaxActSteps = 20
	// DefaultWaitForTimeoutMs 是 wait_for 条件等待默认超时时长（5 秒）。
	DefaultWaitForTimeoutMs = 5000
	// MaxWaitForTimeoutMs 是 wait_for 条件等待允许的最大超时时长（10 秒）。
	MaxWaitForTimeoutMs = 10000
)

func stepToActRequest(st actStepInput) ActRequest {
	waitMs := st.WaitMs
	if waitMs > DefaultStableWaitMs {
		waitMs = DefaultStableWaitMs
	}
	timeoutMs := st.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = DefaultWaitForTimeoutMs
	}
	if timeoutMs > MaxWaitForTimeoutMs {
		timeoutMs = MaxWaitForTimeoutMs
	}
	return ActRequest{
		Action:     strings.ToLower(strings.TrimSpace(st.Action)),
		Ref:        strings.TrimSpace(st.Ref),
		Selector:   strings.TrimSpace(st.Selector),
		Text:       st.Text,
		X:          st.X,
		Y:          st.Y,
		ToX:        st.ToX,
		ToY:        st.ToY,
		ToRef:      strings.TrimSpace(st.ToRef),
		ToSelector: strings.TrimSpace(st.ToSelector),
		DX:         st.DX,
		DY:         st.DY,
		Key:        strings.TrimSpace(st.Key),
		Script:     st.Script,
		WaitMs:     waitMs,
		TimeoutMs:  timeoutMs,
		State:      strings.ToLower(strings.TrimSpace(st.State)),
		Label:      strings.TrimSpace(st.Label),
	}
}

func buildActSteps(in actInput) ([]ActRequest, error) {
	if len(in.Steps) > 0 {
		if len(in.Steps) > MaxActSteps {
			return nil, fmt.Errorf("browser_act steps exceeds limit (%d > %d)", len(in.Steps), MaxActSteps)
		}
		out := make([]ActRequest, 0, len(in.Steps))
		for i, st := range in.Steps {
			req := stepToActRequest(st)
			if req.Action == "" {
				return nil, fmt.Errorf("browser_act steps[%d] missing action", i)
			}
			out = append(out, req)
		}
		return out, nil
	}
	req := stepToActRequest(actStepInput{
		Action: in.Action, Ref: in.Ref, Selector: in.Selector, Text: in.Text,
		X: in.X, Y: in.Y, ToX: in.ToX, ToY: in.ToY, ToRef: in.ToRef, ToSelector: in.ToSelector,
		DX: in.DX, DY: in.DY, Key: in.Key, Script: in.Script,
		WaitMs: in.WaitMs, TimeoutMs: in.TimeoutMs, State: in.State, Label: in.Label,
	})
	if req.Action == "" {
		return nil, fmt.Errorf("browser_act requires action or non-empty steps")
	}
	return []ActRequest{req}, nil
}

// approveEvalStep 执行 browser_act(eval) 的权限审批矩阵与审批后 Origin TOCTOU 复核。
func (t *actTool) approveEvalStep(
	ctx context.Context, tc *agent.ToolContext, sid string,
	info TabInfo, handle PageHandle, curURL, siteLabel, script string,
) (agent.ToolOutput, bool) {
	if tc == nil {
		msg := "browser_act(eval) 需要人工高危审批，当前缺少审批上下文已拒绝执行"
		return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: msg}, true
	}
	perm := agent.NormalizePermissionMode(tc.Permission)
	isMetadata := IsCloudMetadataURL(curURL)
	skipEvalApproval := !isMetadata && (isFullAccessInteractive(tc) ||
		(perm == agent.PermissionAuto && !tc.DisableAlwaysAllow && t.mgr.IsEvalApproved(sid, siteLabel)))
	if skipEvalApproval {
		return agent.ToolOutput{}, false
	}
	scriptPreview := strings.TrimSpace(script)
	if len([]rune(scriptPreview)) > 160 {
		scriptPreview = string([]rune(scriptPreview)[:160]) + "…"
	}
	allowSessionAlways := perm == agent.PermissionAuto && !tc.DisableAlwaysAllow && !isMetadata
	reason := ""
	if isMetadata {
		reason = "目标页面命中云元数据/SSRF 黑名单，禁止自动放行或永久授权，必须人工显式确认。"
	} else if allowSessionAlways {
		reason = "可选择在本会话内始终允许该站点执行脚本；切换站点或新建会话将重新确认。"
	}
	dec, aErr := tc.ApproveDecision(ctx, agent.ApprovalRequest{
		ToolName:     ToolAct,
		Title:        fmt.Sprintf("在 %s 执行页面脚本 (eval)", siteLabel),
		Summary:      scriptPreview,
		Reason:       reason,
		Detail:       fmt.Sprintf("目标页面：%s\n\n脚本内容：\n%s", curURL, script),
		Subject:      "browser:eval:" + siteLabel,
		Plugin:       PluginID,
		AllowAlways:  allowSessionAlways,
		IsEscalation: isMetadata,
	})
	if aErr != nil {
		t.sc.RecordFailure(tc, aErr.Error())
		return agent.ToolOutput{Content: "approval error: " + aErr.Error(), IsError: true, Status: "stopped"}, true
	}
	if dec != agent.DecisionAllowOnce && dec != agent.DecisionAlwaysAllow {
		msg := fmt.Sprintf("用户拒绝在 %s 执行页面脚本 (eval)", siteLabel)
		t.sc.RecordFailure(tc, msg)
		return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: msg}, true
	}
	afterURL := firstNonEmpty(handle.URL(), info.URL)
	afterLabel, afterApproved, _ := checkPageApprovedForContext(t.mgr, tc, t.opts, afterURL, info.LocalPath)
	if !afterApproved || afterLabel != siteLabel {
		msg := fmt.Sprintf("browser_act(eval) 已中止：审批等待期间页面从 %s 变更为 %s，请通过 browser_open 重新审批。", siteLabel, firstNonEmpty(afterLabel, afterURL))
		t.sc.RecordFailure(tc, msg)
		return agent.ToolOutput{Content: msg, IsError: true, Status: "denied", Summary: "页面站点变更，已中止 eval"}, true
	}
	if allowSessionAlways && dec == agent.DecisionAlwaysAllow {
		t.mgr.ApproveEvalOrigin(sid, siteLabel)
	}
	return agent.ToolOutput{}, false
}

//go:embed skill_browser.md
var builtinSkillMarkdown string

// BuiltinSkillMarkdown 返回内置 browser 技能的 Markdown 正文，供模型与技能目录读取。
func BuiltinSkillMarkdown() string { return strings.TrimSpace(builtinSkillMarkdown) }

// NewSkillPromptHook 返回把内置 browser 技能摘要注入系统提示词的钩子（仅含静态段落，前缀缓存安全）。
func NewSkillPromptHook() agent.Hook {
	return agent.Hook{Name: "plume.browser.skill", SystemPrompt: func(_ string, _ []string) string { return BuiltinSkillMarkdown() }}
}
