// deps.go 定义 sidechat 原生视图包的宿主回调契约 Deps、协议常量、DTO 解码与无状态样式辅助。
package sidechat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	// RPC 方法名常量（与后端 internal/plugin/builtin/collab/sidechat 严格对齐）。
	rpcChildSessionState = "child_session.state"
	rpcDispatchAction    = "sidechat.dispatch_action"
	rpcOpenSession       = "sidechat.open_session"
	rpcOpenMainSession   = "sidechat.open_main_session"
	rpcGetSettings       = "sidechat.get_settings"
	rpcSetSettings       = "sidechat.set_settings"
	rpcSetDefaultModel   = "sidechat.set_default_model"
	rpcSlotInvoke        = "slot.invoke"
	rpcHostOverlayState  = "host.overlay_state"

	// 面板与卡片事件主题常量。
	topicChildSessionState   = "child_session.state"
	topicChildSessionUpdated = "child_session.updated"
	topicCardUpdated         = "card.updated"
	topicSettingsUpdated     = "settings.updated"
	topicSideChatSettings    = "sidechat.settings"
	topicSideChatQuote       = "sidechat.quote"
	topicSideChatQueue       = "sidechat.queue"

	// 默认面板动作与槽位动作 ID。
	defaultActionTabNew          = "tab_new"
	defaultActionTabClose        = "tab_close"
	defaultActionTabCloseConfirm = "tab_close_confirm"
	defaultActionTabCloseDontAsk = "tab_close_dont_ask"
	defaultActionTabCloseCancel  = "tab_close_cancel"
	defaultActionQuote           = "quote"
	defaultActionQueue           = "queue"
	defaultActionDispatchPrefix  = "dispatch_"

	closeConfirmBannerPrefix = "close-confirm-"
	dispatchBannerPrefix     = "dispatch-"
	quoteSlotID              = "ask-side-chat"
	queueSlotID              = "open-in-side-chat"

	// chatMaxWidth 与主对话栏内容区最大宽度（kit.ContentMaxWidth = 760）对齐，供 TaskStrip 居中约束使用。
	chatMaxWidth float32 = 760
)

// ModelPickerOptions 描述侧聊原生视图向宿主共享模型选择器传入的样式、文案、禁用态与弹层互斥选项。
type ModelPickerOptions struct {
	Key                string
	Selected           string
	Compact            bool
	Width              float32
	FollowDefaultLabel func() string
	FollowDefaultHint  func() string
	Disabled           func() bool
	PreferTop          bool
	OnBeforeOpen       func()
	OpenNow            *ui.Signal[uint64]
	OnSelect           func(string)
}

// Deps 封装宿主在装配期向 sidechat 原生视图注入的受控交互回调。
// 所有回调均绑定当前挂载视图与已校验父会话，视图包不持有宿主运行时或全局状态。
type Deps struct {
	// ModelPicker 渲染共享模型选择器（支持紧凑态、指定宽度、弹层互斥及程序化展开），供 V10 派单卡与 V11 设置页使用。
	ModelPicker func(ModelPickerOptions)
	// BuildChild 渲染经宿主父子归属校验后的子会话对话流与输入区；
	// aboveComposer 非空时由宿主挂载于消息列表与输入框之间（对齐 c9e681b7 AboveComposerSlot），承载 TaskStrip。
	BuildChild func(childSessionID string, aboveComposer func())
	// AddChildQuote 将结构化引用（正文与来源角色 "user"/"assistant"）注入指定侧聊子会话输入框的原生引用芯片。
	AddChildQuote func(childSessionID, quoteText, fromLabel string) bool
}

type dispatchPeer struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	IsChild  bool   `json:"isChild,omitempty"`
	CallIn   string `json:"callIn,omitempty"`
}

// dispatchDetails 解码 dispatch_task 的业务详情与 card.updated 事件载荷（绝不依赖 SummaryCard）。
type dispatchDetails struct {
	Mode            string         `json:"mode,omitempty"`
	CallID          string         `json:"callId,omitempty"`
	TaskID          string         `json:"taskId,omitempty"`
	QueueItemID     string         `json:"queueItemId,omitempty"`
	ParentID        string         `json:"parentId,omitempty"`
	ParentSessionID string         `json:"parentSessionId,omitempty"`
	ChildID         string         `json:"childId,omitempty"`
	ChildSessionID  string         `json:"childSessionId,omitempty"`
	Title           string         `json:"title,omitempty"`
	Instruction     string         `json:"instruction,omitempty"`
	Status          string         `json:"status,omitempty"`
	Destination     string         `json:"destination,omitempty"`
	TargetSessionID string         `json:"targetSessionId,omitempty"`
	TargetTitle     string         `json:"targetTitle,omitempty"`
	ErrorText       string         `json:"errorText,omitempty"`
	Error           string         `json:"error,omitempty"`
	Peers           []dispatchPeer `json:"peers,omitempty"`
	Targets         []dispatchPeer `json:"targets,omitempty"`
	SpawnedSessions []dispatchPeer `json:"spawnedSessions,omitempty"`
}

func (d *dispatchDetails) normalize() {
	d.Mode = strings.TrimSpace(d.Mode)
	d.CallID = strings.TrimSpace(d.CallID)
	d.TaskID = strings.TrimSpace(d.TaskID)
	d.QueueItemID = strings.TrimSpace(d.QueueItemID)
	d.ParentID = firstNonEmpty(d.ParentID, d.ParentSessionID)
	d.ChildID = firstNonEmpty(d.ChildID, d.ChildSessionID)
	d.Title = strings.TrimSpace(d.Title)
	d.Instruction = strings.TrimSpace(d.Instruction)
	d.Status = strings.ToLower(strings.TrimSpace(d.Status))
	d.Destination = strings.ToLower(strings.TrimSpace(d.Destination))
	d.TargetSessionID = strings.TrimSpace(d.TargetSessionID)
	d.TargetTitle = strings.TrimSpace(d.TargetTitle)
	d.ErrorText = firstNonEmpty(d.ErrorText, d.Error)
}

func (d dispatchDetails) eligiblePeers() []dispatchPeer {
	sources := [][]dispatchPeer{d.Peers, d.SpawnedSessions, d.Targets}
	seen := make(map[string]bool)
	var out []dispatchPeer
	for _, list := range sources {
		for _, item := range list {
			id := strings.TrimSpace(item.ID)
			if id == "" || seen[id] || item.Archived || item.IsChild {
				continue
			}
			callIn := strings.TrimSpace(item.CallIn)
			if callIn != "" && d.ChildID != "" && callIn != d.ChildID {
				continue
			}
			seen[id] = true
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = id
			}
			out = append(out, dispatchPeer{
				ID:     id,
				Title:  title,
				CallIn: callIn,
			})
		}
	}
	return out
}

type dispatchToolContext struct {
	PaneID          string          `json:"paneId,omitempty"`
	SessionID       string          `json:"sessionId,omitempty"`
	CallID          string          `json:"callId,omitempty"`
	ToolName        string          `json:"toolName,omitempty"`
	Status          string          `json:"status,omitempty"`
	Summary         string          `json:"summary,omitempty"`
	Result          string          `json:"result,omitempty"`
	Pending         bool            `json:"pending,omitempty"`
	Done            bool            `json:"done,omitempty"`
	IsError         bool            `json:"isError,omitempty"`
	Input           json.RawMessage `json:"input,omitempty"`
	Details         json.RawMessage `json:"details,omitempty"`
	Peers           []dispatchPeer  `json:"peers,omitempty"`
	SpawnedSessions []dispatchPeer  `json:"spawnedSessions,omitempty"`
}

type dispatchActionResult struct {
	OK              bool   `json:"ok,omitempty"`
	Action          string `json:"action,omitempty"`
	TaskID          string `json:"taskId,omitempty"`
	QueueItemID     string `json:"queueItemId,omitempty"`
	Status          string `json:"status,omitempty"`
	Destination     string `json:"destination,omitempty"`
	TargetSessionID string `json:"targetSessionId,omitempty"`
	TargetTitle     string `json:"targetTitle,omitempty"`
	ErrorText       string `json:"errorText,omitempty"`
	Error           string `json:"error,omitempty"`
}

type settingsPayload struct {
	DefaultModelID  string `json:"defaultModelId,omitempty"`
	ConfirmCloseTab *bool  `json:"confirmCloseTab,omitempty"`
	Settings        *struct {
		DefaultModelID  string `json:"defaultModelId,omitempty"`
		ConfirmCloseTab *bool  `json:"confirmCloseTab,omitempty"`
	} `json:"settings,omitempty"`
}

func (p settingsPayload) resolved() (modelID string, confirmClose bool, hasConfirm bool) {
	modelID = strings.TrimSpace(p.DefaultModelID)
	if p.ConfirmCloseTab != nil {
		confirmClose = *p.ConfirmCloseTab
		hasConfirm = true
	}
	if p.Settings != nil {
		if modelID == "" {
			modelID = strings.TrimSpace(p.Settings.DefaultModelID)
		}
		if !hasConfirm && p.Settings.ConfirmCloseTab != nil {
			confirmClose = *p.Settings.ConfirmCloseTab
			hasConfirm = true
		}
	}
	if !hasConfirm {
		confirmClose = true
	}
	return modelID, confirmClose, hasConfirm
}

type panelActionResult struct {
	OK              bool   `json:"ok,omitempty"`
	Closed          bool   `json:"closed,omitempty"`
	NeedsConfirm    bool   `json:"needsConfirm,omitempty"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	TabID           string `json:"tabId,omitempty"`
	SessionID       string `json:"sessionId,omitempty"`
	Title           string `json:"title,omitempty"`
	Draft           string `json:"draft,omitempty"`
	Quote           string `json:"quote,omitempty"`
	DefaultModelID  string `json:"defaultModelId,omitempty"`
}

type panelInjectedDraft struct {
	QuoteID   string `json:"quoteId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	SideID    string `json:"sideSessionId,omitempty"`
	SurfaceID string `json:"surfaceId,omitempty"`
	TabID     string `json:"tabId,omitempty"`
	Quote     string `json:"quote,omitempty"`
	FromLabel string `json:"fromLabel,omitempty"`
	From      string `json:"from,omitempty"`
	Text      string `json:"text,omitempty"`
	Draft     string `json:"draft,omitempty"`
}

type panelPendingQuote struct {
	QuoteID   string `json:"quoteId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Quote     string `json:"quote,omitempty"`
	FromLabel string `json:"fromLabel,omitempty"`
}

func normalizeQuoteFromLabel(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "user") {
		return "user"
	}
	return "assistant"
}

// notifyHostOverlayState 同步通知宿主当前原生视图是否存在打开的子弹层，接入面板/全局 Escape 守卫。
func notifyHostOverlayState(v pluginsurface.View, open bool) {
	if v.Call == nil {
		return
	}
	v.Call(rpcHostOverlayState, marshalJSON(map[string]any{"open": open}), func(json.RawMessage, error) {})
}

type panelEnvelopeMeta struct {
	SurfaceID  string
	PanelTabID int
}

func decodeJSON(raw json.RawMessage, out any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || out == nil {
		return false
	}
	return json.Unmarshal(trimmed, out) == nil
}

func marshalJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func firstNonEmpty(vals ...string) string {
	for _, item := range vals {
		if s := strings.TrimSpace(item); s != "" {
			return s
		}
	}
	return ""
}

func sanitizeKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func scopedViewKey(prefix string, v pluginsurface.View) string {
	parts := []string{prefix}
	if win := strings.TrimSpace(v.WindowID); win != "" {
		parts = append(parts, "w-"+sanitizeKey(win))
	}
	if pane := strings.TrimSpace(v.PaneID); pane != "" {
		parts = append(parts, "p-"+sanitizeKey(pane))
	}
	if sid := strings.TrimSpace(v.SurfaceID); sid != "" {
		parts = append(parts, "s-"+sanitizeKey(sid))
	} else if slot := strings.TrimSpace(v.SlotID); slot != "" {
		parts = append(parts, "slot-"+sanitizeKey(slot))
	}
	if v.TabID > 0 {
		parts = append(parts, fmt.Sprintf("t-%d", v.TabID))
	}
	return strings.Join(parts, "-")
}

func readShown(v pluginsurface.View) bool {
	if v.Shown == nil {
		return true
	}
	return v.Shown.Get()
}

func peekShown(v pluginsurface.View) bool {
	if v.Shown == nil {
		return true
	}
	return ui.Untrack(v.Shown.Get)
}

func shortcutHint() string {
	if runtime.GOOS == "darwin" {
		return "⌥⌘S"
	}
	return "Ctrl+Alt+S"
}

func resolveIcon(name string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "messages-square", "messages_square", "side-chat":
		return icons.MessagesSquare
	case "message-circle", "message_circle":
		return icons.MessageCircle
	case "send":
		return icons.SendPlane
	case "forward":
		return icons.Forward
	case "plus":
		return icons.Plus
	case "settings":
		return icons.Settings
	case "trash", "trash2":
		return icons.Trash2
	case "circle-alert", "alert-circle":
		return icons.CircleAlert
	case "triangle-alert", "alert-triangle":
		return icons.TriangleAlert
	case "check", "check-circle":
		return icons.CheckCircle
	case "play":
		return icons.Play
	case "undo":
		return icons.Undo
	case "rotate-ccw", "retry":
		return icons.RotateCcw
	case "clock":
		return icons.Clock
	case "x", "close":
		return icons.Close
	case "arrow-up-right":
		return icons.ArrowUpRight
	default:
		return icons.MessagesSquare
	}
}

func parseBadgeTone(raw string) display.BadgeTone {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "info", "accent", "primary":
		return display.BadgeInfo
	case "success", "ok", "done":
		return display.BadgeSuccess
	case "warning", "warn", "pending":
		return display.BadgeWarning
	case "danger", "error", "failed":
		return display.BadgeDanger
	default:
		return display.BadgeNeutral
	}
}

func taskStateIcon(st pluginapi.CollabTaskState) *ui.SVG {
	switch st {
	case pluginapi.CollabTaskStateRunning:
		return icons.RefreshCw
	case pluginapi.CollabTaskStateDone:
		return icons.Check
	case pluginapi.CollabTaskStateFailed:
		return icons.TriangleAlert
	case pluginapi.CollabTaskStateStopped:
		return icons.Close
	default:
		return icons.Clock
	}
}

func taskStateColor(cur theme.Palette, st pluginapi.CollabTaskState) s.Color {
	switch st {
	case pluginapi.CollabTaskStateRunning:
		return cur.InkMuted
	case pluginapi.CollabTaskStateDone:
		return cur.Ok
	case pluginapi.CollabTaskStateFailed:
		return cur.Danger
	default:
		return cur.InkFaint
	}
}

func palInk(cur theme.Palette) s.Color      { return cur.Ink }
func palMuted(cur theme.Palette) s.Color    { return cur.InkMuted }
func palFaint(cur theme.Palette) s.Color    { return cur.InkFaint }
func palLineSoft(cur theme.Palette) s.Color { return cur.LineSoft }
func palShell(cur theme.Palette) s.Color    { return cur.Shell }
func palDanger(cur theme.Palette) s.Color   { return cur.Danger }
func palAccent(cur theme.Palette) s.Color   { return cur.Accent }
