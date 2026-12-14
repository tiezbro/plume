// receipt_card_model.go 定义 V05 发信回执卡片的宿主回调契约 Deps、SendMessageDetails 直解析、
// 按 LetterID 精确过滤的 card.updated 状态流转以及五态与失败原因双语映射辅助。
package sessions

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
)

const (
	cardUpdatedTopic     = "card.updated"
	rpcMethodOpenSession = "open_session"
)

// Deps 封装宿主在装配期向发信回执卡片注入的受控会话跳转与分屏打开回调。
type Deps struct {
	// OpenSession 路由至目标会话；split 为 true 时在分屏窗格打开，为 false 时原地切焦或当前窗格打开。
	OpenSession func(targetSessionID string, split bool) error
}

type sentStatus uint8

const (
	sentQueued sentStatus = iota
	sentHeld
	sentDelivered
	sentReplied
	sentUndelivered
)

type receiptCardState struct {
	rev         uint64
	callID      string
	letterID    string
	fromSession string
	toSession   string
	toLabel     string
	toName      string
	inputTo     string
	preview     string
	bodyText    string
	status      sentStatus
	reason      string
	done        bool
	isError     bool
}

func (st receiptCardState) targetLabel(en bool) string {
	return firstNonEmpty(st.toLabel, st.toName, st.inputTo, st.toSession, receiptText(en, "目标会话", "target session"))
}

func (st receiptCardState) headline(en bool) string {
	return receiptText(en, "发给 ", "Sent to ") + st.targetLabel(en)
}

func (st receiptCardState) reasonDisplay(en bool) string {
	return formatReason(en, st.reason)
}

func (st receiptCardState) hasExpandable(en bool) bool {
	return st.bodyText != "" || st.reasonDisplay(en) != ""
}

type toolCardContextWire struct {
	PaneID    string          `json:"paneId"`
	SessionID string          `json:"sessionId"`
	CallID    string          `json:"callId"`
	ToolName  string          `json:"toolName"`
	Status    string          `json:"status"`
	Summary   string          `json:"summary"`
	Result    string          `json:"result"`
	Pending   bool            `json:"pending"`
	Done      bool            `json:"done"`
	IsError   bool            `json:"isError"`
	Input     json.RawMessage `json:"input"`
	Details   json.RawMessage `json:"details"`
}

type sendMessageDetailsWire struct {
	SurfaceID   string          `json:"surfaceId,omitempty"`
	CallID      string          `json:"callId,omitempty"`
	LetterID    string          `json:"letterId,omitempty"`
	FromSession string          `json:"fromSession,omitempty"`
	ToSession   string          `json:"toSession,omitempty"`
	ToLabel     string          `json:"toLabel,omitempty"`
	ToName      string          `json:"toName,omitempty"`
	Preview     string          `json:"preview,omitempty"`
	Body        string          `json:"body,omitempty"`
	Message     string          `json:"message,omitempty"`
	Fate        string          `json:"fate,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	IsError     bool            `json:"isError,omitempty"`
	ErrorText   string          `json:"errorText,omitempty"`
	Result      string          `json:"result,omitempty"`
	Summary     string          `json:"summary,omitempty"`
	Details     json.RawMessage `json:"details,omitempty"`
}

func parseInitialReceiptState(raw json.RawMessage, fallbackSessionID string) receiptCardState {
	st := receiptCardState{
		fromSession: strings.TrimSpace(fallbackSessionID),
		status:      sentQueued,
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st
	}

	var env toolCardContextWire
	if json.Unmarshal(trimmed, &env) != nil {
		return st
	}
	st.callID = strings.TrimSpace(env.CallID)
	st.fromSession = firstNonEmpty(env.SessionID, st.fromSession)
	st.done = env.Done
	st.isError = env.IsError

	var det sendMessageDetailsWire
	if decoded, ok := decodeSendDetails(env.Details); ok {
		det = decoded
	} else if decoded, ok := decodeSendDetails(trimmed); ok && hasSendPayloadData(decoded) {
		det = decoded
	}

	var inputTo, inputBody string
	if len(bytes.TrimSpace(env.Input)) > 0 {
		var in struct {
			To      string `json:"to"`
			Message string `json:"message"`
		}
		if json.Unmarshal(env.Input, &in) == nil {
			inputTo = strings.TrimSpace(in.To)
			inputBody = strings.TrimSpace(in.Message)
		}
	}

	st.letterID = strings.TrimSpace(det.LetterID)
	st.fromSession = firstNonEmpty(det.FromSession, st.fromSession)
	st.toSession = strings.TrimSpace(det.ToSession)
	st.toLabel = strings.TrimSpace(det.ToLabel)
	st.toName = strings.TrimSpace(det.ToName)
	st.inputTo = inputTo
	st.bodyText = firstNonEmpty(inputBody, det.Body, det.Message, det.Preview)
	st.preview = firstNonEmpty(det.Preview, firstNonEmptyLine(st.bodyText))

	switch {
	case strings.TrimSpace(det.Fate) != "":
		st.status = mapFateToStatus(det.Fate)
		st.reason = strings.TrimSpace(det.Reason)
		if st.status == sentUndelivered && st.reason == "" && (env.IsError || det.IsError) {
			st.reason = firstNonEmpty(det.ErrorText, env.Result, env.Summary)
		}
	case env.IsError || det.IsError:
		st.isError = true
		st.status = sentUndelivered
		st.reason = firstNonEmpty(det.Reason, det.ErrorText, env.Result, env.Summary)
	default:
		st.status = sentQueued
		st.reason = strings.TrimSpace(det.Reason)
	}
	return st
}

// applyReceiptUpdate 按表面、调用与 LetterID 精确过滤 card.updated 载荷并推进回执状态，
// 防止多张同名 send_message 工具卡互相串态，状态推进时同步清空过期失败/暂存原因。
func applyReceiptUpdate(cur receiptCardState, surfaceID string, payload json.RawMessage) (receiptCardState, bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return receiptCardState{}, false
	}
	var env sendMessageDetailsWire
	if json.Unmarshal(trimmed, &env) != nil {
		return receiptCardState{}, false
	}
	det := env
	if nested, ok := decodeSendDetails(env.Details); ok {
		det = mergeSendWire(env, nested)
	}

	incSurf := strings.TrimSpace(det.SurfaceID)
	wantSurf := strings.TrimSpace(surfaceID)
	if incSurf != "" && wantSurf != "" && incSurf != wantSurf {
		return receiptCardState{}, false
	}
	if incCall := strings.TrimSpace(det.CallID); incCall != "" && cur.callID != "" && incCall != cur.callID {
		return receiptCardState{}, false
	}

	incLetterID := strings.TrimSpace(det.LetterID)
	if cur.letterID != "" {
		// 已绑定 LetterID 的回执卡片只接受相同 LetterID 的更新，严禁跨信件串状态。
		if incLetterID == "" || incLetterID != cur.letterID {
			return receiptCardState{}, false
		}
	} else {
		// 已终结且无 LetterID 的错误卡或空卡不得误认领其他信件的更新。
		if (cur.done || cur.isError) && (strings.TrimSpace(det.CallID) == "" || cur.callID == "") {
			return receiptCardState{}, false
		}
		if cur.toSession != "" && strings.TrimSpace(det.ToSession) != "" && strings.TrimSpace(det.ToSession) != cur.toSession {
			return receiptCardState{}, false
		}
	}

	if !hasSendUpdateSignal(det) {
		return receiptCardState{}, false
	}

	next := cur
	next.rev = cur.rev + 1
	if next.letterID == "" && incLetterID != "" {
		next.letterID = incLetterID
	}
	next.fromSession = firstNonEmpty(det.FromSession, next.fromSession)
	next.toSession = firstNonEmpty(det.ToSession, next.toSession)
	next.toLabel = firstNonEmpty(det.ToLabel, next.toLabel)
	next.toName = firstNonEmpty(det.ToName, next.toName)
	if body := firstNonEmpty(det.Body, det.Message); body != "" {
		next.bodyText = body
	}
	if prev := strings.TrimSpace(det.Preview); prev != "" {
		next.preview = prev
	} else if next.preview == "" {
		next.preview = firstNonEmptyLine(next.bodyText)
	}

	if strings.TrimSpace(det.Fate) != "" {
		next.status = mapFateToStatus(det.Fate)
		next.reason = strings.TrimSpace(det.Reason)
		next.isError = det.IsError
		next.done = true
		if next.status == sentUndelivered && next.reason == "" {
			next.reason = firstNonEmpty(det.ErrorText, det.Result, det.Summary)
		}
	} else if det.IsError {
		next.status = sentUndelivered
		next.isError = true
		next.done = true
		next.reason = firstNonEmpty(det.Reason, det.ErrorText, det.Result, det.Summary)
	} else if strings.TrimSpace(det.Reason) != "" {
		next.reason = strings.TrimSpace(det.Reason)
	}
	return next, true
}

func decodeSendDetails(raw json.RawMessage) (sendMessageDetailsWire, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return sendMessageDetailsWire{}, false
	}
	var det sendMessageDetailsWire
	if json.Unmarshal(trimmed, &det) != nil {
		return sendMessageDetailsWire{}, false
	}
	return det, true
}

func mergeSendWire(outer, inner sendMessageDetailsWire) sendMessageDetailsWire {
	out := inner
	out.SurfaceID = firstNonEmpty(inner.SurfaceID, outer.SurfaceID)
	out.CallID = firstNonEmpty(inner.CallID, outer.CallID)
	out.LetterID = firstNonEmpty(inner.LetterID, outer.LetterID)
	out.FromSession = firstNonEmpty(inner.FromSession, outer.FromSession)
	out.ToSession = firstNonEmpty(inner.ToSession, outer.ToSession)
	out.ToLabel = firstNonEmpty(inner.ToLabel, outer.ToLabel)
	out.ToName = firstNonEmpty(inner.ToName, outer.ToName)
	out.Preview = firstNonEmpty(inner.Preview, outer.Preview)
	out.Body = firstNonEmpty(inner.Body, outer.Body)
	out.Message = firstNonEmpty(inner.Message, outer.Message)
	out.Fate = firstNonEmpty(inner.Fate, outer.Fate)
	out.Reason = firstNonEmpty(inner.Reason, outer.Reason)
	out.ErrorText = firstNonEmpty(inner.ErrorText, outer.ErrorText)
	out.Result = firstNonEmpty(inner.Result, outer.Result)
	out.Summary = firstNonEmpty(inner.Summary, outer.Summary)
	if !out.IsError && outer.IsError {
		out.IsError = true
	}
	return out
}

func hasSendPayloadData(det sendMessageDetailsWire) bool {
	return strings.TrimSpace(det.LetterID) != "" ||
		strings.TrimSpace(det.ToSession) != "" ||
		strings.TrimSpace(det.ToLabel) != "" ||
		strings.TrimSpace(det.Fate) != "" ||
		strings.TrimSpace(det.Preview) != ""
}

func hasSendUpdateSignal(det sendMessageDetailsWire) bool {
	return hasSendPayloadData(det) ||
		det.IsError ||
		strings.TrimSpace(det.Reason) != "" ||
		strings.TrimSpace(det.ErrorText) != "" ||
		strings.TrimSpace(det.Body) != "" ||
		strings.TrimSpace(det.Message) != ""
}

func mapFateToStatus(fate string) sentStatus {
	switch strings.ToLower(strings.TrimSpace(fate)) {
	case "replied":
		return sentReplied
	case "read", "delivered":
		return sentDelivered
	case "held":
		return sentHeld
	case "dropped", "closed", "undelivered", "failed":
		return sentUndelivered
	default:
		return sentQueued
	}
}

func statusBadgeTone(st sentStatus) display.BadgeTone {
	switch st {
	case sentQueued:
		return display.BadgeInfo
	case sentHeld:
		return display.BadgeWarning
	case sentDelivered, sentReplied:
		return display.BadgeSuccess
	default:
		return display.BadgeDanger
	}
}

func statusLabel(en bool, st sentStatus) string {
	switch st {
	case sentQueued:
		return receiptText(en, "排队中", "Queued")
	case sentHeld:
		return receiptText(en, "等对方开口", "Waiting for user")
	case sentDelivered:
		return receiptText(en, "已送达", "Delivered")
	case sentReplied:
		return receiptText(en, "已回复", "Replied")
	default:
		return receiptText(en, "未送达", "Undelivered")
	}
}

func formatReason(en bool, code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "session_stopped":
		return receiptText(en,
			"对方会话已停止，消息已暂存待对方下次开口时读取。",
			"Target session is stopped; letter is held until the user speaks next.",
		)
	case "auto_wake_limit":
		return receiptText(en,
			"对方已达连续自动唤醒上限（10 轮），消息已暂存待人工介入。",
			"Target reached the 10-turn auto-wake limit; letter is held for human input.",
		)
	case "session_archived":
		return receiptText(en,
			"目标会话已归档，未读来信已结清关闭。",
			"Target session was archived; unread letter closed.",
		)
	case "session_deleted":
		return receiptText(en,
			"目标会话已删除，未读来信已结清关闭。",
			"Target session was deleted; unread letter closed.",
		)
	case "session_closed":
		return receiptText(en,
			"目标会话已关闭，未读来信已结清。",
			"Target session closed; unread letter could not be delivered.",
		)
	default:
		return strings.TrimSpace(code)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func firstNonEmptyLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func isEnglishLocale(c *ui.Context) bool {
	if c != nil {
		if loc := strings.TrimSpace(c.Locale()); loc != "" {
			return strings.HasPrefix(strings.ToLower(loc), "en")
		}
	}
	return false
}

func receiptText(en bool, zhStr, enStr string) string {
	if en {
		return enStr
	}
	return zhStr
}
