// delivery_row.go 实现对话流子智能体回报投递行原生视图（BuildDelivery，对应 UISlotAgentDelivery）。
// 单条展示 14px AgentAvatar 与描述，多条批量回报以 AvatarPile 紧凑汇总，点击跳转对应子智能体面板；
// 对非子智能体投递类型提供干净的通用回退行。
package subagents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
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

const topicDeliveryUpdated = "delivery.updated"

var deliveryXMLTagPattern = regexp.MustCompile(`<subagent_result\s+([^>]+)>`)
var deliveryXMLAttrPattern = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)

// DeliveryEntry 描述单条子智能体后台回报投递元信息。
type DeliveryEntry struct {
	TaskID      string `json:"taskId"`
	SessionID   string `json:"sessionId,omitempty"`
	Agent       string `json:"agent"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status,omitempty"`
	StopReason  string `json:"stopReason,omitempty"`
}

// DeliveryRowSnapshot 描述对话流后台投递行的规范化视图状态。
type DeliveryRowSnapshot struct {
	SessionID     string
	SourceSession string
	ToolCallID    string
	DeliveryKind  string
	Status        string
	Summary       string
	Body          string
	Entries       []DeliveryEntry
}

// IsSubagentDelivery 报告当前投递行是否归属子智能体回报（否则回退为通用后台投递提示行）。
func (d DeliveryRowSnapshot) IsSubagentDelivery() bool {
	if len(d.Entries) > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(d.DeliveryKind)) {
	case "", "subagent", "subagents", "plume.subagents":
		return true
	default:
		return false
	}
}

// ParseDeliveryRowContext 解码宿主传入的 agent_delivery 初始上下文，兼容批量 reports、单条对象及 <subagent_result> XML 载荷。
func ParseDeliveryRowContext(raw json.RawMessage, fallbackSessionID string) DeliveryRowSnapshot {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return DeliveryRowSnapshot{SessionID: strings.TrimSpace(fallbackSessionID)}
	}
	var env struct {
		SessionID     string          `json:"sessionId"`
		SourceSession string          `json:"sourceSession"`
		ToolCallID    string          `json:"toolCallId"`
		DeliveryKind  string          `json:"deliveryKind"`
		Status        string          `json:"status"`
		Summary       string          `json:"summary"`
		Body          string          `json:"body"`
		Details       json.RawMessage `json:"details"`
		Entries       []DeliveryEntry `json:"entries"`
	}
	if !decodeJSON(trimmed, &env) {
		return DeliveryRowSnapshot{SessionID: strings.TrimSpace(fallbackSessionID)}
	}
	entries := env.Entries
	if len(entries) == 0 {
		entries = parseDeliveryEntriesJSON(env.Details)
	}
	if len(entries) == 0 {
		entries = parseDeliveryEntriesFromBody(env.Body, env.Summary, env.SourceSession, env.Status)
	}
	return DeliveryRowSnapshot{
		SessionID:     firstNonEmpty(env.SessionID, fallbackSessionID),
		SourceSession: strings.TrimSpace(env.SourceSession),
		ToolCallID:    strings.TrimSpace(env.ToolCallID),
		DeliveryKind:  strings.TrimSpace(env.DeliveryKind),
		Status:        strings.TrimSpace(env.Status),
		Summary:       strings.TrimSpace(env.Summary),
		Body:          strings.TrimSpace(env.Body),
		Entries:       entries,
	}
}

func parseDeliveryEntriesJSON(raw json.RawMessage) []DeliveryEntry {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var batch struct {
		Reports []DeliveryEntry `json:"reports"`
		Entries []DeliveryEntry `json:"entries"`
	}
	if decodeJSON(trimmed, &batch) {
		if len(batch.Reports) > 0 {
			return batch.Reports
		}
		if len(batch.Entries) > 0 {
			return batch.Entries
		}
	}
	var single DeliveryEntry
	if decodeJSON(trimmed, &single) &&
		(single.TaskID != "" || single.Agent != "" || single.SessionID != "" || single.Description != "") {
		return []DeliveryEntry{single}
	}
	return nil
}

func parseDeliveryEntriesFromBody(body, summary, sourceSession, status string) []DeliveryEntry {
	matches := deliveryXMLTagPattern.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]DeliveryEntry, 0, len(matches))
	for _, m := range matches {
		attrs := make(map[string]string)
		for _, pair := range deliveryXMLAttrPattern.FindAllStringSubmatch(m[1], -1) {
			attrs[strings.ToLower(pair[1])] = pair[2]
		}
		e := DeliveryEntry{
			TaskID:      firstNonEmpty(attrs["id"], attrs["task_id"]),
			SessionID:   firstNonEmpty(attrs["session_id"], sourceSession),
			Agent:       firstNonEmpty(attrs["agent"], "general"),
			Description: firstNonEmpty(attrs["description"], summary),
			Status:      firstNonEmpty(attrs["status"], status),
			StopReason:  attrs["stop_reason"],
		}
		if e.TaskID != "" || e.Agent != "" {
			out = append(out, e)
		}
	}
	return out
}

func deliveryEntryState(e DeliveryEntry) pluginapi.CollabTaskState {
	switch strings.ToLower(strings.TrimSpace(e.Status)) {
	case "queued":
		return pluginapi.CollabTaskStateQueued
	case "running":
		return pluginapi.CollabTaskStateRunning
	case "failed", "error":
		return pluginapi.CollabTaskStateFailed
	case "stopped", "cancelled", "canceled":
		return pluginapi.CollabTaskStateStopped
	default:
		return pluginapi.CollabTaskStateDone
	}
}

func deliveryEntryIncomplete(e DeliveryEntry) bool {
	st := deliveryEntryState(e)
	if st == pluginapi.CollabTaskStateFailed || st == pluginapi.CollabTaskStateStopped {
		return true
	}
	sr := strings.ToLower(strings.TrimSpace(e.StopReason))
	return sr != "" && sr != "done" && sr != "completed"
}

// BuildDelivery 渲染对话流中的后台回报投递行（对应 UISlotAgentDelivery）。
func BuildDelivery(v pluginsurface.View, _ Deps) {
	r := theme.Reader()
	c := currentUIContext()
	alive := true

	initSnap := ParseDeliveryRowContext(v.InitialContext, v.SessionID)
	snapSig := ui.NewSignal(&initSnap)
	snapMemo := ui.NewMemoFunc(func() *DeliveryRowSnapshot { return snapSig.Get() }, func(a, b *DeliveryRowSnapshot) bool {
		return (a == nil && b == nil) || (a != nil && b != nil && reflect.DeepEqual(*a, *b))
	})
	hovered := ui.NewSignal(false)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if topic != topicDeliveryUpdated {
				return
			}
			var upd struct {
				SessionID    string          `json:"sessionId"`
				DeliveryKind string          `json:"deliveryKind"`
				Entries      []DeliveryEntry `json:"entries"`
			}
			if !decodeJSON(payload, &upd) {
				return
			}
			postToUI(c, &alive, func() {
				cur := *snapSig.Peek()
				next := cur
				if sid := strings.TrimSpace(upd.SessionID); sid != "" {
					next.SessionID = sid
				}
				if kind := strings.TrimSpace(upd.DeliveryKind); kind != "" {
					next.DeliveryKind = kind
				}
				if len(upd.Entries) > 0 {
					next.Entries = upd.Entries
				}
				if !reflect.DeepEqual(next, cur) {
					cp := next
					snapSig.Set(&cp)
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

	rowKey := fmt.Sprintf("subagents-delivery-%s-%s",
		sanitizeKeySeg(firstNonEmpty(v.PaneID, "main")),
		sanitizeKeySeg(firstNonEmpty(v.SurfaceID, initSnap.ToolCallID, initSnap.SourceSession, "row")),
	)

	openDelivery := func() {
		if v.Call == nil {
			return
		}
		sn := snapMemo.Peek()
		var target DeliveryEntry
		if len(sn.Entries) > 0 {
			target = sn.Entries[0]
			for _, e := range sn.Entries {
				if deliveryEntryIncomplete(e) {
					target = e
					break
				}
			}
		}
		var token string
		if v.Gesture != nil {
			tok, err := v.Gesture("openPanel", "subagents")
			if err != nil {
				return
			}
			token = tok
		}
		args := marshalJSON(map[string]any{
			"taskId":          target.TaskID,
			"sessionId":       firstNonEmpty(target.SessionID, sn.SourceSession),
			"childSessionId":  firstNonEmpty(target.SessionID, sn.SourceSession),
			"toolCallId":      sn.ToolCallID,
			"agent":           target.Agent,
			"parentSessionId": firstNonEmpty(sn.SessionID, v.SessionID),
			"openPanel":       true,
			"gestureToken":    token,
		})
		v.Call(rpcSubagentsSelectTask, args, func(_ json.RawMessage, _ error) {})
	}

	ui.DynamicOn(func() bool { return snapMemo.Get().IsSubagentDelivery() }, func(isSub bool) {
		if !isSub {
			buildGenericDeliveryRow(r, rowKey+"-generic", snapMemo)
			return
		}
		buildSubagentDeliveryRow(r, rowKey, snapMemo, hovered, openDelivery)
	})
}

func buildGenericDeliveryRow(r ui.Reader[theme.Palette], key string, snapMemo *ui.Memo[*DeliveryRowSnapshot]) {
	ui.Row().Key(key).Style(
		s.Height(24), s.Align(s.Center), s.Gap(theme.Space6), s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)),
	).Children(func() {
		buildSmallIcon(icons.CornerRightDown, 13, palFaint(r))
		ui.Text(func() string {
			sn := snapMemo.Get()
			return firstNonEmpty(sn.Summary, sn.Body, sn.DeliveryKind, localeText("后台任务已回报", "Background delivery received"))
		}).Style(
			s.FontSize(theme.FontCaption), s.TextColor(palMuted(r)),
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
		)
	})
}

func buildSubagentDeliveryRow(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hovered *ui.Signal[bool], onOpen func(),
) {
	labelFn := func() string {
		return deliveryRowAriaLabel(*snapMemo.Get())
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     rowKey,
		Label:   labelFn,
		Tooltip: func() string { return localeText("在右侧面板查看回报", "View report in panel") },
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
		OnHover: hovered.Set,
		OnClick: onOpen,
		Children: func(_ primitive.InteractiveState) {
			ui.DynamicOn(func() int { return len(snapMemo.Get().Entries) }, func(count int) {
				switch {
				case count > 1:
					buildMultiDeliveryContent(r, rowKey, snapMemo, hovered)
				case count == 1:
					buildSingleDeliveryContent(r, rowKey, snapMemo, hovered)
				default:
					buildFallbackSubagentDeliveryContent(r, rowKey, snapMemo, hovered)
				}
			})
		},
	})
}

func buildSingleDeliveryContent(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hovered *ui.Signal[bool],
) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
		ui.DynamicOn(func() string {
			entries := snapMemo.Get().Entries
			if len(entries) == 0 {
				return ""
			}
			return entries[0].TaskID + "|" + entries[0].Agent
		}, func(_ string) {
			entries := snapMemo.Peek().Entries
			if len(entries) == 0 {
				return
			}
			e := entries[0]
			av := display.HashedAvatar(normalizeAgentName(e.Agent), nil)
			display.AgentAvatarAnimated(rowKey+"-av", av, 14, func() display.AvatarMood {
				cur := snapMemo.Get().Entries
				if len(cur) == 0 {
					return display.AvatarMoodDone
				}
				return AvatarMoodForTask(deliveryEntryState(cur[0]), false)
			}, hovered)
		})
		ui.Text(func() string {
			entries := snapMemo.Get().Entries
			if len(entries) == 0 {
				return ""
			}
			return normalizeAgentName(entries[0].Agent)
		}).Style(
			s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.NoShrink(true),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
			}),
		)
		ui.Box().Style(s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.55) })))
		ui.Text(func() string {
			sn := snapMemo.Get()
			if len(sn.Entries) == 0 {
				return firstNonEmpty(sn.Summary, localeText("已回报", "Reported"))
			}
			e := sn.Entries[0]
			desc := firstNonEmpty(e.Description, sn.Summary, localeText("已回报", "Reported"))
			if deliveryEntryIncomplete(e) {
				st := deliveryEntryState(e)
				tag := localeText("未完成", "Incomplete")
				if st == pluginapi.CollabTaskStateFailed {
					tag = localeText("失败", "Failed")
				} else if st == pluginapi.CollabTaskStateStopped {
					tag = localeText("已停止", "Stopped")
				}
				return desc + " · " + tag
			}
			return desc
		}).Style(
			s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			s.TextColor(func() s.Color {
				cur := r.Get()
				if entries := snapMemo.Get().Entries; len(entries) > 0 && deliveryEntryIncomplete(entries[0]) {
					return cur.Danger
				}
				return cur.InkMuted
			}),
		)
	})
}

func buildMultiDeliveryContent(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hovered *ui.Signal[bool],
) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
		ui.DynamicOn(func() string {
			entries := snapMemo.Get().Entries
			darkFlag := "L"
			if r.Get().Dark {
				darkFlag = "D"
			}
			parts := make([]string, 0, len(entries)+1)
			parts = append(parts, darkFlag)
			for _, e := range entries {
				parts = append(parts, e.TaskID+":"+e.Agent+":"+e.Status)
			}
			return strings.Join(parts, "|")
		}, func(_ string) {
			entries := snapMemo.Peek().Entries
			roleSlots := make(map[string]int, len(entries))
			items := make([]display.AvatarPileItem, 0, len(entries))
			focusID := ""
			for idx, e := range entries {
				role := normalizeAgentName(e.Agent)
				slot := roleSlots[role]
				roleSlots[role] = slot + 1
				id := firstNonEmpty(e.TaskID, fmt.Sprintf("e-%d", idx))
				if focusID == "" && deliveryEntryIncomplete(e) {
					focusID = id
				}
				items = append(items, display.AvatarPileItem{
					ID:     id,
					Avatar: display.DistinctAvatarVariant(display.HashedAvatar(role, nil), slot),
					Mood:   AvatarMoodForTask(deliveryEntryState(e), false),
				})
			}
			display.AvatarPile(display.AvatarPileOptions{
				Key:      rowKey + "-pile",
				Items:    items,
				FocusID:  focusID,
				Size:     16,
				Max:      3,
				Surface:  r.Peek().Shell,
				Expanded: hovered.Get,
			})
		})
		ui.Text(func() string {
			entries := snapMemo.Get().Entries
			failed := 0
			for _, e := range entries {
				if deliveryEntryIncomplete(e) {
					failed++
				}
			}
			if failed > 0 {
				return localeText(
					fmt.Sprintf("%d 个子智能体已回报（%d 项未完成）", len(entries), failed),
					fmt.Sprintf("%d sub-agents reported (%d incomplete)", len(entries), failed),
				)
			}
			return localeText(
				fmt.Sprintf("%d 个子智能体已回报", len(entries)),
				fmt.Sprintf("%d sub-agents reported", len(entries)),
			)
		}).Style(
			s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			s.TextColor(func() s.Color {
				cur := r.Get()
				for _, e := range snapMemo.Get().Entries {
					if deliveryEntryIncomplete(e) {
						return cur.Danger
					}
				}
				return cur.InkMuted
			}),
		)
	})
}

func buildFallbackSubagentDeliveryContent(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hovered *ui.Signal[bool],
) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
		av := display.HashedAvatar("general", nil)
		display.AgentAvatarAnimated(rowKey+"-fallback-av", av, 14, func() display.AvatarMood {
			return AvatarMoodForTask(deliveryEntryState(DeliveryEntry{Status: snapMemo.Get().Status}), false)
		}, hovered)
		ui.Text(func() string {
			sn := snapMemo.Get()
			return firstNonEmpty(sn.Summary, localeText("子智能体已回报", "Sub-agent reported"))
		}).Style(
			s.FontSize(theme.FontCaption), s.TextColor(palMuted(r)),
			s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
		)
	})
}

func deliveryRowAriaLabel(sn DeliveryRowSnapshot) string {
	switch len(sn.Entries) {
	case 0:
		return firstNonEmpty(sn.Summary, localeText("子智能体已回报", "Sub-agent reported"))
	case 1:
		e := sn.Entries[0]
		return normalizeAgentName(e.Agent) + " · " + firstNonEmpty(e.Description, sn.Summary, localeText("已回报", "Reported"))
	default:
		return localeText(
			fmt.Sprintf("%d 个子智能体已回报", len(sn.Entries)),
			fmt.Sprintf("%d sub-agents reported", len(sn.Entries)),
		)
	}
}
