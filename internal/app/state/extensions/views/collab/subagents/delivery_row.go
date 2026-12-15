// delivery_row.go 实现对话流子智能体回报投递行原生视图（BuildDelivery，对应 UISlotAgentDelivery），
// 1:1 对齐旧版无框 24px 紧凑送回行（单条 14px 头像「消息来自 @角色 · 描述」、多条 14px 叠堆「消息来自 N 个子 Agent · @role」、行尾 Chevron 与明细 Tooltip），
// 点击跳转对应子智能体面板，对非子智能体投递类型提供通用回退行。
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
	matches := deliveryXMLTagPattern.FindAllStringSubmatchIndex(body, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]DeliveryEntry, 0, len(matches))
	for i, loc := range matches {
		attrs := make(map[string]string)
		for _, pair := range deliveryXMLAttrPattern.FindAllStringSubmatch(body[loc[2]:loc[3]], -1) {
			attrs[strings.ToLower(pair[1])] = pair[2]
		}
		nextStart := len(body)
		if i+1 < len(matches) {
			nextStart = matches[i+1][0]
		}
		bodyDesc := extractSubagentBodyDescription(body, loc[1], nextStart)
		e := DeliveryEntry{
			TaskID:      firstNonEmpty(attrs["id"], attrs["task_id"]),
			SessionID:   firstNonEmpty(attrs["session_id"], sourceSession),
			Agent:       firstNonEmpty(attrs["agent"], "general"),
			Description: firstNonEmpty(attrs["description"], bodyDesc, summary),
			Status:      firstNonEmpty(attrs["status"], status),
			StopReason:  attrs["stop_reason"],
		}
		if e.TaskID != "" || e.Agent != "" {
			out = append(out, e)
		}
	}
	return out
}

// extractSubagentBodyDescription 从 <subagent_result> 块正文首行提取 FormatSubagentResult 写入的 "Description: ..."，
// 兼容未在 XML 属性或 Delivery.Summary 中携带描述的历史落库记录。
func extractSubagentBodyDescription(body string, bodyStart, nextTagStart int) string {
	if bodyStart < 0 || bodyStart >= len(body) {
		return ""
	}
	end := len(body)
	if nextTagStart > bodyStart && nextTagStart < end {
		end = nextTagStart
	}
	segment := body[bodyStart:end]
	if closeIdx := strings.Index(segment, "</subagent_result>"); closeIdx >= 0 {
		segment = segment[:closeIdx]
	}
	for _, line := range strings.Split(segment, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if desc, ok := strings.CutPrefix(trimmed, "Description:"); ok {
			return strings.TrimSpace(desc)
		}
		return ""
	}
	return ""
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

func deliveryEntryMoodAndFailed(e DeliveryEntry) (display.AvatarMood, bool) {
	st := deliveryEntryState(e)
	sr := strings.ToLower(strings.TrimSpace(e.StopReason))
	if st == pluginapi.CollabTaskStateFailed {
		return display.AvatarMoodFailed, true
	}
	if st == pluginapi.CollabTaskStateStopped || (sr != "" && sr != "done" && sr != "completed") {
		return display.AvatarMoodStopped, false
	}
	return display.AvatarMoodDone, false
}

func deliveryEntryOutcomeText(e DeliveryEntry) string {
	st := deliveryEntryState(e)
	sr := strings.ToLower(strings.TrimSpace(e.StopReason))
	if st == pluginapi.CollabTaskStateFailed {
		return localeText("出错", "failed")
	}
	if st == pluginapi.CollabTaskStateStopped || (sr != "" && sr != "done" && sr != "completed") {
		return localeText("没做完", "incomplete")
	}
	return ""
}

func deliveryStatusLabel(st pluginapi.CollabTaskState) string {
	switch st {
	case pluginapi.CollabTaskStateQueued:
		return localeText("排队中", "Queued")
	case pluginapi.CollabTaskStateRunning:
		return localeText("进行中", "Working")
	case pluginapi.CollabTaskStateDone:
		return localeText("已完成", "Done")
	case pluginapi.CollabTaskStateFailed:
		return localeText("失败", "Failed")
	case pluginapi.CollabTaskStateStopped:
		return localeText("已停止", "Stopped")
	default:
		return string(st)
	}
}

func deliveryTooltipLine(e DeliveryEntry, fallbackSummary string) string {
	label := firstNonEmpty(e.Description, fallbackSummary)
	outcome := deliveryEntryOutcomeText(e)
	if outcome == "" && strings.TrimSpace(e.Status) != "" {
		outcome = deliveryStatusLabel(deliveryEntryState(e))
	}
	agent := normalizeAgentName(e.Agent)
	head := "@" + agent
	if label != "" {
		if isEnglishUI() {
			head = fmt.Sprintf("%s (@%s)", label, agent)
		} else {
			head = fmt.Sprintf("%s（@%s）", label, agent)
		}
	}
	if outcome == "" {
		return head
	}
	if !isEnglishUI() && strings.HasSuffix(head, "）") {
		return head + "— " + outcome
	}
	return head + " — " + outcome
}

func deliveryTooltipText(sn DeliveryRowSnapshot) string {
	if len(sn.Entries) == 0 {
		return firstNonEmpty(sn.Summary, localeText("消息来自子 Agent", "Message from sub-agent"))
	}
	lines := make([]string, 0, len(sn.Entries))
	fallback := ""
	if len(sn.Entries) == 1 {
		fallback = sn.Summary
	}
	for _, e := range sn.Entries {
		lines = append(lines, deliveryTooltipLine(e, fallback))
	}
	return strings.Join(lines, "\n")
}

func deliveryLabelAttrs(r ui.Reader[theme.Palette]) []s.Attr {
	return []s.Attr{
		s.FontSize(theme.FontCaption), s.SingleLine(true), s.NoShrink(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
		}),
	}
}

func deliveryFailAttrs(r ui.Reader[theme.Palette]) []s.Attr {
	return []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palDanger(r)), s.SingleLine(true), s.NoShrink(true)}
}

func buildDeliveryFlowDot(r ui.Reader[theme.Palette]) {
	ui.Box().Style(
		s.Width(2), s.Height(2), s.Radius(1), s.NoShrink(true),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint.Alpha(0.45) })),
	)
}

func buildDeliveryChevron(r ui.Reader[theme.Palette]) {
	ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(palFaint(r)), s.NoShrink(true))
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
	tooltipFn := func() string {
		return deliveryTooltipText(*snapMemo.Get())
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     rowKey,
		Label:   tooltipFn,
		Tooltip: tooltipFn,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  24,
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)),
			theme.HoverOf(r),
		},
		OnHover: hovered.Set,
		OnClick: onOpen,
		Children: func(st primitive.InteractiveState) {
			ui.DynamicOn(func() int { return len(snapMemo.Get().Entries) }, func(count int) {
				switch {
				case count > 1:
					buildMultiDeliveryContent(r, rowKey, snapMemo, st.Hovered)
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
	hasDescMemo := ui.NewMemo(func() bool {
		sn := snapMemo.Get()
		if len(sn.Entries) == 0 {
			return false
		}
		return firstNonEmpty(sn.Entries[0].Description, sn.Summary) != ""
	})
	isFailMemo := ui.NewMemo(func() bool {
		entries := snapMemo.Get().Entries
		if len(entries) == 0 {
			return false
		}
		_, isFail := deliveryEntryMoodAndFailed(entries[0])
		return isFail
	})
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
			av := display.HashedAvatar(normalizeAgentName(entries[0].Agent), nil)
			display.AgentAvatarAnimated(rowKey+"-av", av, 14, func() display.AvatarMood {
				cur := snapMemo.Get().Entries
				if len(cur) == 0 {
					return display.AvatarMoodDone
				}
				mood, _ := deliveryEntryMoodAndFailed(cur[0])
				return mood
			}, hovered)
		})
		ui.Text(func() string {
			entries := snapMemo.Get().Entries
			if len(entries) == 0 {
				return ""
			}
			return fmt.Sprintf(localeText("消息来自 @%s", "Message from @%s"), normalizeAgentName(entries[0].Agent))
		}).Style(deliveryLabelAttrs(r)...)
		ui.Show(hasDescMemo.Get, func() {
			buildDeliveryFlowDot(r)
			ui.Text(func() string {
				sn := snapMemo.Get()
				if len(sn.Entries) == 0 {
					return ""
				}
				return firstNonEmpty(sn.Entries[0].Description, sn.Summary)
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(palFaint(r)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		})
		ui.Show(isFailMemo.Get, func() {
			ui.Text(func() string {
				entries := snapMemo.Get().Entries
				if len(entries) == 0 {
					return ""
				}
				return deliveryEntryOutcomeText(entries[0])
			}).Style(deliveryFailAttrs(r)...)
		})
		buildDeliveryChevron(r)
	})
}

func buildMultiDeliveryContent(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hoveredFn func() bool,
) {
	failedCountMemo := ui.NewMemo(func() int {
		count := 0
		for _, e := range snapMemo.Get().Entries {
			if _, isFail := deliveryEntryMoodAndFailed(e); isFail {
				count++
			}
		}
		return count
	})
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
		ui.DynamicOn(func() string {
			entries := snapMemo.Get().Entries
			parts := make([]string, 0, len(entries))
			for _, e := range entries {
				parts = append(parts, e.TaskID+":"+e.Agent+":"+e.Status+":"+e.StopReason)
			}
			return strings.Join(parts, "|")
		}, func(_ string) {
			entries := snapMemo.Peek().Entries
			roleSlots := make(map[string]int, len(entries))
			items := make([]display.AvatarPileItem, 0, len(entries))
			for idx, e := range entries {
				role := normalizeAgentName(e.Agent)
				slot := roleSlots[role]
				roleSlots[role] = slot + 1
				mood, _ := deliveryEntryMoodAndFailed(e)
				items = append(items, display.AvatarPileItem{
					ID:     firstNonEmpty(e.TaskID, fmt.Sprintf("e-%d", idx)) + ":" + role,
					Avatar: display.DistinctAvatarVariant(display.HashedAvatar(role, nil), slot),
					Mood:   mood,
				})
			}
			display.AvatarPile(display.AvatarPileOptions{
				Key:      rowKey + "-pile",
				Items:    items,
				Size:     14,
				Max:      4,
				Expanded: hoveredFn,
			})
		})
		ui.Text(func() string {
			n := len(snapMemo.Get().Entries)
			return fmt.Sprintf(localeText("消息来自 %d 个子 Agent", "Messages from %d sub-agents"), n)
		}).Style(deliveryLabelAttrs(r)...)
		buildDeliveryFlowDot(r)
		ui.Text(func() string {
			entries := snapMemo.Get().Entries
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, "@"+normalizeAgentName(e.Agent))
			}
			return strings.Join(names, " · ")
		}).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		ui.Show(func() bool { return failedCountMemo.Get() > 0 }, func() {
			ui.Text(func() string {
				return fmt.Sprintf(localeText("%d 个出错", "%d failed"), failedCountMemo.Get())
			}).Style(deliveryFailAttrs(r)...)
		})
		buildDeliveryChevron(r)
	})
}

func buildFallbackSubagentDeliveryContent(
	r ui.Reader[theme.Palette], rowKey string,
	snapMemo *ui.Memo[*DeliveryRowSnapshot], hovered *ui.Signal[bool],
) {
	ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MaxWidth(s.Percent(100))).Children(func() {
		av := display.HashedAvatar("general", nil)
		display.AgentAvatarAnimated(rowKey+"-fallback-av", av, 14, func() display.AvatarMood {
			mood, _ := deliveryEntryMoodAndFailed(DeliveryEntry{Status: snapMemo.Get().Status})
			return mood
		}, hovered)
		ui.Text(func() string {
			sn := snapMemo.Get()
			return firstNonEmpty(sn.Summary, localeText("消息来自子 Agent", "Message from sub-agent"))
		}).Style(deliveryLabelAttrs(r)...)
		buildDeliveryChevron(r)
	})
}
