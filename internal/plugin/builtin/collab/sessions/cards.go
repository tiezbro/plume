// cards.go 定义 send_message 回执卡片（SendMessageDetails / SummaryCard）构建、
// ui.mount 上下文解析、回执五态统计聚合与工具输出纯文本格式化辅助函数。
package sessions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// SummaryCardAction 描述宿主通用 NativeViewSummaryCard 卡片上的交互动作按钮。
// 跳转目标会话统一声明 hostAction="openSession" 并同时携带 target / targetKind / targetSessionId 字段。
type SummaryCardAction struct {
	ID              string         `json:"id"`
	Label           string         `json:"label"`
	Icon            string         `json:"icon,omitempty"`
	Tooltip         string         `json:"tooltip,omitempty"`
	HostAction      string         `json:"hostAction,omitempty"`
	Target          string         `json:"target,omitempty"`
	TargetKind      string         `json:"targetKind,omitempty"`
	TargetSessionID string         `json:"targetSessionId,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
	RPCMethod       string         `json:"rpcMethod,omitempty"`
	RPCArgs         map[string]any `json:"rpcArgs,omitempty"`
}

// SummaryCard 描述供宿主通用 NativeViewSummaryCard 原生渲染器消费的卡片协议载荷。
type SummaryCard struct {
	Title         string             `json:"title"`
	Icon          string             `json:"icon,omitempty"`
	Status        string             `json:"status,omitempty"`
	StatusTone    string             `json:"statusTone,omitempty"`
	Preview       string             `json:"preview,omitempty"`
	Body          string             `json:"body,omitempty"`
	ErrorText     string             `json:"errorText,omitempty"`
	PrimaryAction *SummaryCardAction `json:"primaryAction,omitempty"`
}

// SendMessageDetails 序列化写入 send_message 的 ToolResult.Details 及 ui.publish 载荷，
// 同时兼容原有回执字段（letterId/fromSession/toSession/toLabel/toName/preview/fate/reason）与通用 summaryCard 对象。
type SendMessageDetails struct {
	LetterID    string       `json:"letterId"`
	FromSession string       `json:"fromSession"`
	ToSession   string       `json:"toSession"`
	ToLabel     string       `json:"toLabel"`
	ToName      string       `json:"toName,omitempty"`
	Preview     string       `json:"preview,omitempty"`
	Fate        string       `json:"fate"`
	Reason      string       `json:"reason,omitempty"`
	SummaryCard *SummaryCard `json:"summaryCard,omitempty"`
}

type sendCardInput struct {
	LetterID    string
	FromSession string
	ToSession   string
	ToLabel     string
	ToName      string
	InputTo     string
	Preview     string
	Body        string
	Fate        string
	Reason      string
	IsError     bool
	ErrorText   string
}

type mountCardContext struct {
	LetterID    string
	FromSession string
	ToSession   string
	ToLabel     string
	ToName      string
	InputTo     string
	Preview     string
	Body        string
	Fate        string
	Reason      string
	IsError     bool
	Result      string
	Summary     string
}

func buildSendDetailsAndCard(locale string, in sendCardInput) SendMessageDetails {
	txt := textsForLocale(locale)

	status := resolveCardSentStatus(in)
	statusLabel, statusTone := txt.statusAppearance(status)

	toSession := strings.TrimSpace(in.ToSession)
	toLabel := firstNonEmpty(in.ToLabel, in.ToName, in.InputTo, toSession, txt.targetFallback)
	body := strings.TrimSpace(in.Body)
	preview := strings.TrimSpace(in.Preview)
	if preview == "" {
		preview = truncateByRunes(firstLine(body), 120)
	}
	if body == "" {
		body = preview
	}

	rawReason := strings.TrimSpace(in.Reason)
	if rawReason == "" && in.IsError {
		rawReason = strings.TrimSpace(in.ErrorText)
	}
	reasonDisplay := txt.reasonLabel(rawReason)

	card := SummaryCard{
		Title:      txt.sentToPrefix + toLabel,
		Icon:       "send",
		Status:     statusLabel,
		StatusTone: string(statusTone),
		Preview:    preview,
		Body:       body,
	}
	if reasonDisplay != "" && (status == SentUndelivered || status == SentHeld) {
		card.ErrorText = reasonDisplay
	}
	if toSession != "" {
		card.PrimaryAction = &SummaryCardAction{
			ID:              primaryActionJumpID,
			Label:           txt.jumpToSession,
			Icon:            primaryActionJumpIcon,
			Tooltip:         txt.jumpToSession,
			HostAction:      string(uischema.HostActionOpenSession),
			Target:          toSession,
			TargetKind:      "session",
			TargetSessionID: toSession,
		}
	}

	fate := strings.TrimSpace(in.Fate)
	if fate == "" {
		fate = string(status)
	}

	return SendMessageDetails{
		LetterID:    strings.TrimSpace(in.LetterID),
		FromSession: strings.TrimSpace(in.FromSession),
		ToSession:   toSession,
		ToLabel:     toLabel,
		ToName:      strings.TrimSpace(in.ToName),
		Preview:     preview,
		Fate:        fate,
		Reason:      rawReason,
		SummaryCard: &card,
	}
}

func resolveCardSentStatus(in sendCardInput) SentStatus {
	if strings.TrimSpace(in.Fate) != "" {
		return MapFateToSentStatus(in.Fate)
	}
	if in.IsError {
		return SentUndelivered
	}
	return SentQueued
}

func parseMountCardContext(raw json.RawMessage) mountCardContext {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return mountCardContext{}
	}

	var env struct {
		LetterID    string          `json:"letterId"`
		FromSession string          `json:"fromSession"`
		ToSession   string          `json:"toSession"`
		ToLabel     string          `json:"toLabel"`
		ToName      string          `json:"toName"`
		Preview     string          `json:"preview"`
		Body        string          `json:"body"`
		Message     string          `json:"message"`
		Fate        string          `json:"fate"`
		Reason      string          `json:"reason"`
		IsError     bool            `json:"isError"`
		Result      string          `json:"result"`
		Summary     string          `json:"summary"`
		Input       json.RawMessage `json:"input"`
		Details     json.RawMessage `json:"details"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return mountCardContext{}
	}

	out := mountCardContext{
		LetterID:    strings.TrimSpace(env.LetterID),
		FromSession: strings.TrimSpace(env.FromSession),
		ToSession:   strings.TrimSpace(env.ToSession),
		ToLabel:     strings.TrimSpace(env.ToLabel),
		ToName:      strings.TrimSpace(env.ToName),
		Preview:     strings.TrimSpace(env.Preview),
		Body:        firstNonEmpty(env.Body, env.Message),
		Fate:        strings.TrimSpace(env.Fate),
		Reason:      strings.TrimSpace(env.Reason),
		IsError:     env.IsError,
		Result:      strings.TrimSpace(env.Result),
		Summary:     strings.TrimSpace(env.Summary),
	}

	if len(bytes.TrimSpace(env.Details)) > 0 {
		var det SendMessageDetails
		if json.Unmarshal(env.Details, &det) == nil {
			out.LetterID = firstNonEmpty(out.LetterID, det.LetterID)
			out.FromSession = firstNonEmpty(out.FromSession, det.FromSession)
			out.ToSession = firstNonEmpty(out.ToSession, det.ToSession)
			out.ToLabel = firstNonEmpty(out.ToLabel, det.ToLabel)
			out.ToName = firstNonEmpty(out.ToName, det.ToName)
			out.Preview = firstNonEmpty(out.Preview, det.Preview)
			out.Fate = firstNonEmpty(out.Fate, det.Fate)
			out.Reason = firstNonEmpty(out.Reason, det.Reason)
			if det.SummaryCard != nil {
				out.Body = firstNonEmpty(out.Body, det.SummaryCard.Body)
				out.Preview = firstNonEmpty(out.Preview, det.SummaryCard.Preview)
			}
		}
	}

	if len(bytes.TrimSpace(env.Input)) > 0 {
		var in struct {
			To      string `json:"to"`
			Message string `json:"message"`
		}
		if json.Unmarshal(env.Input, &in) == nil {
			out.InputTo = strings.TrimSpace(in.To)
			out.Body = firstNonEmpty(out.Body, in.Message)
		}
	}

	return out
}

func computeReceiptStats(receipts []pluginapi.PeerReceipt) ReceiptStats {
	var stats ReceiptStats
	seen := make(map[string]struct{}, len(receipts))
	for _, r := range receipts {
		id := strings.TrimSpace(r.LetterID)
		if id != "" {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
		}
		stats.Total++
		switch MapFateToSentStatus(r.Fate) {
		case SentQueued:
			stats.Queued++
		case SentHeld:
			stats.Held++
		case SentDelivered:
			stats.Delivered++
		case SentReplied:
			stats.Replied++
		default:
			stats.Undelivered++
		}
	}
	return stats
}

func formatPeerListOutput(req pluginapi.PeerListRequest, resp pluginapi.PeerListResponse) (content, summary string, items []ListedSession) {
	items = make([]ListedSession, 0, len(resp.Items))
	total := resp.Total
	if total < len(resp.Items) {
		total = len(resp.Items)
	}

	var b strings.Builder
	if len(resp.Items) == 0 {
		switch {
		case req.Linked:
			b.WriteString("No linked peer sessions visible.")
		case strings.TrimSpace(req.Query) != "":
			fmt.Fprintf(&b, "No visible peer sessions matching %q.", strings.TrimSpace(req.Query))
		default:
			b.WriteString("No visible peer sessions.")
		}
	} else {
		fmt.Fprintf(&b, "Visible peer sessions (%d/%d)", len(resp.Items), total)
		if resp.Offset > 0 || resp.HasMore {
			fmt.Fprintf(&b, " [offset=%d", resp.Offset)
			if resp.HasMore {
				fmt.Fprintf(&b, " hasMore=true nextOffset=%d", resp.Offset+len(resp.Items))
			} else {
				b.WriteString(" hasMore=false")
			}
			b.WriteByte(']')
		}
		b.WriteString(":\n")

		for _, peer := range resp.Items {
			st := NormalizeSessionStatus(peer.Status)
			label := strings.TrimSpace(peer.StatusLabel)
			if label == "" {
				label = st.LabelCN()
			}
			item := ListedSession{
				Address:       peerAddress(peer),
				ID:            strings.TrimSpace(peer.ID),
				Name:          strings.TrimSpace(peer.Name),
				Title:         strings.TrimSpace(peer.Title),
				Linked:        peer.Linked,
				Status:        st,
				StatusLabel:   label,
				WaitingReason: strings.TrimSpace(peer.WaitingReason),
				CurrentTodo:   strings.TrimSpace(peer.CurrentTodo),
			}
			items = append(items, item)

			fmt.Fprintf(&b, "- %s | status: %s (%s)", item.Address, item.StatusLabel, item.Status)
			if item.Linked {
				b.WriteString(" | linked")
			}
			if item.WaitingReason != "" {
				fmt.Fprintf(&b, " | waiting: %s", item.WaitingReason)
			}
			if item.CurrentTodo != "" {
				fmt.Fprintf(&b, " | todo: %s", item.CurrentTodo)
			}
			b.WriteByte('\n')
		}
	}

	if resp.HasMore || resp.Offset > 0 || total != len(items) {
		summary = fmt.Sprintf("list_sessions (%d/%d)", len(items), total)
	} else {
		summary = fmt.Sprintf("list_sessions (%d)", len(items))
	}
	return strings.TrimSpace(b.String()), summary, items
}

func formatPeerReadOutput(to, query string, resp pluginapi.PeerReadResponse) (content, summary string) {
	label := firstNonEmpty(resp.Label, resp.Title, resp.SessionID, to)
	summary = fmt.Sprintf("read_session %s (%d/%d)", label, resp.Returned, resp.TotalMatched)

	if formatted := strings.TrimSpace(resp.Formatted); formatted != "" {
		return formatted, summary
	}

	var b strings.Builder
	sid := strings.TrimSpace(resp.SessionID)
	if sid == "" {
		sid = strings.TrimSpace(to)
	}
	fmt.Fprintf(&b, "Session: %s [%s]\n", label, sid)

	start := strings.TrimSpace(resp.Start)
	if start == "" {
		start = "head"
	}
	fmt.Fprintf(&b, "Page: start=%s offset=%d returned=%d/%d", start, resp.Offset, resp.Returned, resp.TotalMatched)
	if q := strings.TrimSpace(query); q != "" {
		fmt.Fprintf(&b, " query=%q", q)
	}
	if resp.HasMore {
		fmt.Fprintf(&b, " hasMore=true nextOffset=%d", resp.NextOffset)
	} else {
		b.WriteString(" hasMore=false")
	}
	b.WriteByte('\n')

	if len(resp.Messages) == 0 {
		if strings.TrimSpace(query) != "" {
			b.WriteString("\n(no matching messages)")
		} else {
			b.WriteString("\n(no messages in this page)")
		}
		return strings.TrimSpace(b.String()), summary
	}

	for _, msg := range resp.Messages {
		role := strings.TrimSpace(msg.Role)
		if role == "" {
			role = "assistant"
		}
		fmt.Fprintf(&b, "\n--- #%d [%s]", msg.Seq, role)
		if msg.Truncated {
			b.WriteString(" (truncated)")
		}
		b.WriteString(" ---\n")
		b.WriteString(msg.Text)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String()), summary
}

func peerAddress(p pluginapi.PeerSessionInfo) string {
	if addr := strings.TrimSpace(p.Address); addr != "" {
		return addr
	}
	return formatAddress(firstNonEmpty(p.Name, p.Title, p.ID), p.ID)
}

func formatAddress(label, id string) string {
	label = strings.TrimSpace(label)
	id = strings.TrimSpace(id)
	if id == "" {
		return label
	}
	if label == "" || label == id {
		return fmt.Sprintf("[%s]", id)
	}
	return fmt.Sprintf("%s [%s]", label, id)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

func truncateByRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}
