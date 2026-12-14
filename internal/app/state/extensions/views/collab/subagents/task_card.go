// task_card.go 实现 V13 对话流子智能体任务卡原生视图入口 BuildTask，
// 直接消费 TaskToolDetails 与按 TaskID 过滤的 card.updated 事件，
// 完整支持 MCP 本地子会话与 provider_native 引擎原生两类任务且对无本地子会话任务严格只读。
package subagents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const topicCardUpdated = "card.updated"

type taskToolDetailsDTO struct {
	TaskID          string                     `json:"taskId,omitempty"`
	ParentSessionID string                     `json:"parentSessionId,omitempty"`
	SessionID       string                     `json:"sessionId,omitempty"`
	ChildSessionID  string                     `json:"childSessionId,omitempty"`
	ToolCallID      string                     `json:"toolCallId,omitempty"`
	Agent           string                     `json:"agent,omitempty"`
	Description     string                     `json:"description,omitempty"`
	Prompt          string                     `json:"prompt,omitempty"`
	State           pluginapi.CollabTaskState  `json:"state,omitempty"`
	Origin          pluginapi.CollabTaskOrigin `json:"origin,omitempty"`
	Provider        string                     `json:"provider,omitempty"`
	Model           string                     `json:"model,omitempty"`
	NativeID        string                     `json:"nativeId,omitempty"`
	CurrentActivity string                     `json:"currentActivity,omitempty"`
	ResultText      string                     `json:"resultText,omitempty"`
	Error           string                     `json:"error,omitempty"`
	ToolCallCount   int                        `json:"toolCallCount,omitempty"`
	WaitingApproval bool                       `json:"waitingApproval,omitempty"`
	RoleSlot        int                        `json:"roleSlot,omitempty"`
}

type taskToolContextEnvelope struct {
	PaneID     string          `json:"paneId,omitempty"`
	SessionID  string          `json:"sessionId,omitempty"`
	CallID     string          `json:"callId,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Status     string          `json:"status,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	Result     string          `json:"result,omitempty"`
	Pending    bool            `json:"pending,omitempty"`
	Done       bool            `json:"done,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
}

type taskToolInputDTO struct {
	Agent          string `json:"agent,omitempty"`
	SubagentType   string `json:"subagent_type,omitempty"`
	Description    string `json:"description,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Provider       string `json:"provider,omitempty"`
	ChildSessionID string `json:"childSessionId,omitempty"`
	Model          string `json:"model,omitempty"`
	Activity       string `json:"activity,omitempty"`
}

// TaskCardSnapshot 描述对话流任务卡的规范化只读视图状态。
type TaskCardSnapshot struct {
	TaskID, ParentSessionID, ChildSessionID string
	ToolCallID, ToolName, Agent             string
	Description                             string
	State                                   pluginapi.CollabTaskState
	Origin                                  pluginapi.CollabTaskOrigin
	Provider, Model, CurrentActivity        string
	ErrorText                               string
	IsError                                 bool
	WaitingApproval                         bool
	RoleSlot                                int
}

// IsProviderNativeOrReadOnly 报告任务是否属于无本地子会话的只读/外部引擎原生任务。
func (t TaskCardSnapshot) IsProviderNativeOrReadOnly() bool {
	return t.Origin == pluginapi.CollabTaskOriginProviderNative ||
		IsNativeSubagentTool(t.ToolName) ||
		strings.TrimSpace(t.ChildSessionID) == ""
}

// CanStop 报告任务卡是否允许展示停止操作。
// 无本地子会话（ChildSessionID == ""）或 provider_native 任务严格只读，恒返回 false。
func (t TaskCardSnapshot) CanStop() bool {
	return t.State.IsActive() && !t.IsProviderNativeOrReadOnly()
}

// ParseTaskCardInitialContext 从宿主传入的 InitialContext（兼容 ToolCardReq 包装与裸 TaskToolDetails）
// 解码子智能体任务卡初始快照；无 Details 时自动从 MCP 文本输出反查 sa-* 任务 ID。
func ParseTaskCardInitialContext(raw json.RawMessage, fallbackSessionID string) TaskCardSnapshot {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return TaskCardSnapshot{
			ParentSessionID: strings.TrimSpace(fallbackSessionID),
			Agent:           "general",
			State:           pluginapi.CollabTaskStateRunning,
		}
	}

	var env taskToolContextEnvelope
	_ = decodeJSON(trimmed, &env)

	var det taskToolDetailsDTO
	hasDet := len(bytes.TrimSpace(env.Details)) > 0 && decodeJSON(env.Details, &det)
	if !hasDet {
		var direct taskToolDetailsDTO
		if decodeJSON(trimmed, &direct) &&
			(direct.TaskID != "" || direct.Agent != "" || direct.Description != "" || direct.Provider != "" || direct.State != "") {
			det = direct
		}
	}

	var inp taskToolInputDTO
	if len(bytes.TrimSpace(env.Input)) > 0 {
		_ = decodeJSON(env.Input, &inp)
	}

	isNativeTool := IsNativeSubagentTool(env.ToolName)
	taskID := firstNonEmpty(det.TaskID, ExtractTaskIDFromResult(env.Result))
	parentID := firstNonEmpty(det.ParentSessionID, env.SessionID, fallbackSessionID)
	callID := firstNonEmpty(det.ToolCallID, env.CallID, env.ToolCallID)

	// 外部引擎原生工具输入中的 childSessionId 是远端线程标识而非本地 Plume 子会话，绝不误判为可停止本地子会话。
	childID := strings.TrimSpace(firstNonEmpty(det.ChildSessionID, det.SessionID))
	origin := det.Origin
	provider := firstNonEmpty(det.Provider, inp.Provider)
	if origin == "" {
		if isNativeTool || (provider != "" && childID == "") {
			origin = pluginapi.CollabTaskOriginProviderNative
		} else if childID != "" {
			origin = pluginapi.CollabTaskOriginLocal
		}
	}
	if origin == pluginapi.CollabTaskOriginProviderNative {
		childID = ""
	}

	defaultAgent := "general"
	if isNativeTool || origin == pluginapi.CollabTaskOriginProviderNative {
		defaultAgent = "subagent"
	}
	agent := normalizeAgentName(firstNonEmpty(det.Agent, inp.Agent, inp.SubagentType, defaultAgent))
	desc := firstNonEmpty(det.Description, inp.Description, sanitizeCardSummary(env.Summary))
	st := det.State
	if st == "" {
		st = inferCardState(env)
	}
	errText := strings.TrimSpace(det.Error)
	if errText == "" && env.IsError {
		errText = firstNonEmpty(env.Result, env.Summary)
	}

	return TaskCardSnapshot{
		TaskID: taskID, ParentSessionID: parentID, ChildSessionID: childID,
		ToolCallID: callID, ToolName: strings.TrimSpace(env.ToolName),
		Agent: agent, Description: desc, State: st, Origin: origin,
		Provider: provider, Model: firstNonEmpty(det.Model, inp.Model),
		CurrentActivity: firstNonEmpty(det.CurrentActivity, inp.Activity),
		ErrorText:       errText,
		IsError:         env.IsError || st == pluginapi.CollabTaskStateFailed,
		WaitingApproval: det.WaitingApproval,
		RoleSlot:        det.RoleSlot,
	}
}

func inferCardState(env taskToolContextEnvelope) pluginapi.CollabTaskState {
	switch strings.ToLower(strings.TrimSpace(env.Status)) {
	case "queued":
		return pluginapi.CollabTaskStateQueued
	case "running", "pending":
		return pluginapi.CollabTaskStateRunning
	case "done", "completed", "success":
		return pluginapi.CollabTaskStateDone
	case "failed", "error":
		return pluginapi.CollabTaskStateFailed
	case "stopped", "cancelled", "canceled":
		return pluginapi.CollabTaskStateStopped
	}
	if env.IsError {
		return pluginapi.CollabTaskStateFailed
	}
	if env.Done {
		return pluginapi.CollabTaskStateDone
	}
	return pluginapi.CollabTaskStateRunning
}

// mergeTaskCardUpdate 按 TaskID（及未定型时的 ToolCallID）精确过滤并合并 card.updated 载荷。
func mergeTaskCardUpdate(cur TaskCardSnapshot, payload json.RawMessage) (TaskCardSnapshot, bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cur, false
	}
	var inc taskToolDetailsDTO
	if !decodeJSON(trimmed, &inc) {
		return cur, false
	}
	incTaskID := strings.TrimSpace(inc.TaskID)
	incCallID := strings.TrimSpace(inc.ToolCallID)

	// 严格按 TaskID 隔离多张并行任务卡：已知 TaskID 时拒绝一切不匹配的更新。
	if cur.TaskID != "" {
		if incTaskID != "" && incTaskID != cur.TaskID {
			return cur, false
		}
		if incTaskID == "" && cur.ToolCallID != "" && incCallID != "" && incCallID != cur.ToolCallID {
			return cur, false
		}
	} else if cur.ToolCallID != "" && incCallID != "" && incCallID != cur.ToolCallID {
		return cur, false
	}

	next := cur
	if incTaskID != "" {
		next.TaskID = incTaskID
	}
	if incCallID != "" {
		next.ToolCallID = incCallID
	}
	if pid := strings.TrimSpace(inc.ParentSessionID); pid != "" {
		next.ParentSessionID = pid
	}
	if inc.Origin != "" {
		next.Origin = inc.Origin
	}
	if prov := strings.TrimSpace(inc.Provider); prov != "" {
		next.Provider = prov
	}
	if next.Origin == pluginapi.CollabTaskOriginProviderNative {
		next.ChildSessionID = ""
	} else if cid := firstNonEmpty(inc.ChildSessionID, inc.SessionID); cid != "" {
		next.ChildSessionID = cid
	}
	if ag := strings.TrimSpace(inc.Agent); ag != "" {
		next.Agent = normalizeAgentName(ag)
	}
	if desc := strings.TrimSpace(inc.Description); desc != "" {
		next.Description = desc
	}
	if inc.State != "" {
		next.State = inc.State
		next.IsError = inc.State == pluginapi.CollabTaskStateFailed
	}
	if mdl := strings.TrimSpace(inc.Model); mdl != "" {
		next.Model = mdl
	}
	if act := strings.TrimSpace(inc.CurrentActivity); act != "" {
		next.CurrentActivity = act
	}
	if errTxt := strings.TrimSpace(inc.Error); errTxt != "" {
		next.ErrorText = errTxt
		next.IsError = true
	} else if next.State == pluginapi.CollabTaskStateDone {
		next.ErrorText = ""
		next.IsError = false
	}
	next.WaitingApproval = inc.WaitingApproval
	if inc.RoleSlot >= 0 && (inc.RoleSlot > 0 || incTaskID != "") {
		next.RoleSlot = inc.RoleSlot
	}
	return next, next != cur
}

func sanitizeCardSummary(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "sa-") || strings.HasPrefix(trimmed, "task-") {
		return ""
	}
	return trimmed
}

func isTaskCardFallbackError(sn TaskCardSnapshot) bool {
	return sn.IsError && strings.TrimSpace(sn.TaskID) == "" && !IsNativeSubagentTool(sn.ToolName)
}

// BuildTask 渲染对话流中的子智能体任务卡（V13）。
// 1:1 对齐 c9e681b7 极简无边框 24px 单行：[16px AgentAvatarAnimated] 智能体名字 · 做了啥；
// 直接消费 TaskToolDetails 与按 TaskID 过滤的 card.updated 事件，点击直达右侧面板，
// 零停止按钮、零引擎胶囊、零错误子行；若派发前即报错且无任务 ID，降级为不可点击的单行错误提示。
func BuildTask(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	c := currentUIContext()
	alive := true

	initSnap := ParseTaskCardInitialContext(v.InitialContext, v.SessionID)
	snapSig := ui.NewSignal(initSnap)
	snapMemo := ui.NewMemo(func() TaskCardSnapshot { return snapSig.Get() })
	cardHover := ui.NewSignal(false)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if topic != topicCardUpdated {
				return
			}
			postToUI(c, &alive, func() {
				if next, changed := mergeTaskCardUpdate(snapSig.Peek(), payload); changed {
					snapSig.Set(next)
				}
			})
		})
	}
	ui.OnCleanup(func() {
		alive = false
		if unsub != nil {
			unsub()
		}
	})

	cardKey := fmt.Sprintf("subagents-taskcard-%s-%s",
		sanitizeKeySeg(firstNonEmpty(v.PaneID, "main")),
		sanitizeKeySeg(firstNonEmpty(v.SurfaceID, initSnap.ToolCallID, initSnap.TaskID, "card")),
	)

	openTask := func() {
		if v.Call == nil {
			return
		}
		sn := snapMemo.Peek()
		var token string
		if v.Gesture != nil {
			tok, err := v.Gesture("openPanel", "subagents")
			if err != nil {
				return
			}
			token = tok
		}
		args := marshalJSON(map[string]any{
			"taskId": sn.TaskID, "sessionId": sn.ChildSessionID, "childSessionId": sn.ChildSessionID,
			"toolCallId": sn.ToolCallID, "agent": sn.Agent,
			"parentSessionId": firstNonEmpty(sn.ParentSessionID, v.SessionID),
			"openPanel":       true, "gestureToken": token,
		})
		v.Call(rpcSubagentsSelectTask, args, func(_ json.RawMessage, _ error) {})
	}

	ui.DynamicOn(func() bool { return isTaskCardFallbackError(snapMemo.Get()) }, func(fallback bool) {
		if fallback {
			buildTaskCardErrorFallback(r, cardKey+"-err", snapMemo)
			return
		}
		buildTaskCardMainButton(r, deps, cardKey, snapMemo, cardHover, openTask)
	})
}

func buildTaskCardErrorFallback(r ui.Reader[theme.Palette], key string, snapMemo *ui.Memo[TaskCardSnapshot]) {
	ui.Row().Key(key).Style(
		s.Height(24), s.Align(s.Center), s.Gap(theme.Space6), s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)),
	).Children(func() {
		buildSmallIcon(icons.TriangleAlert, 13, palDanger(r))
		ui.Text(func() string {
			sn := snapMemo.Get()
			return firstNonEmpty(sn.ToolName, "task")
		}).Style(
			s.Font("monospace"), s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
			s.TextColor(palDanger(r)), s.SingleLine(true), s.NoShrink(true),
		)
		ui.Text(func() string {
			sn := snapMemo.Get()
			return firstNonEmpty(sn.ErrorText, sn.Description, localeText("子任务派发失败", "Subagent dispatch failed"))
		}).Style(
			s.FontSize(theme.FontCaption), s.TextColor(palDanger(r)),
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
		)
	})
}

func buildTaskCardMainButton(
	r ui.Reader[theme.Palette], deps Deps, cardKey string,
	snapMemo *ui.Memo[TaskCardSnapshot], cardHover *ui.Signal[bool], onOpen func(),
) {
	labelFn := func() string {
		sn := snapMemo.Get()
		return sn.Agent + " · " + firstNonEmpty(sn.Description, localeText("子任务", "Subtask"))
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     cardKey,
		Label:   labelFn,
		Tooltip: func() string { return localeText("在右侧面板查看", "View in panel") },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  24,
		Padding: s.Padding(0, theme.Space4, 0, 0),
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Hover(s.Background(cur.CardHover.Alpha(0.6))) }),
			theme.HoverOf(r),
		},
		OnHover: cardHover.Set, OnClick: onOpen,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
				ui.DynamicOn(func() string {
					sn := snapMemo.Get()
					return sn.TaskID + "|" + sn.Agent + "|" + strconv.Itoa(sn.RoleSlot)
				}, func(_ string) {
					sn := snapMemo.Peek()
					base := display.HashedAvatar(normalizeAgentName(sn.Agent), nil)
					av := display.DistinctAvatarVariant(base, sn.RoleSlot)
					display.AgentAvatarAnimated(cardKey+"-av", av, 16, func() display.AvatarMood {
						cur := snapMemo.Get()
						waiting := cur.WaitingApproval
						if !waiting && cur.State.IsActive() && !cur.IsProviderNativeOrReadOnly() &&
							deps.ChildLiveMeta != nil && strings.TrimSpace(cur.ChildSessionID) != "" {
							waiting = deps.ChildLiveMeta(strings.TrimSpace(cur.ChildSessionID)).WaitingApproval
						}
						return AvatarMoodForTask(cur.State, waiting)
					}, cardHover)
				})

				ui.Text(func() string { return snapMemo.Get().Agent }).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
					}),
				)

				ui.Box().Style(s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
					s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.55) })))

				ui.Text(func() string {
					return firstNonEmpty(snapMemo.Get().Description, localeText("子任务", "Subtask"))
				}).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					s.TextColor(func() s.Color {
						cur := r.Get()
						if snapMemo.Get().State == pluginapi.CollabTaskStateFailed {
							return cur.Danger
						}
						return cur.Ink
					}))
			})
		},
	})
}
