// types.go 定义 spawnsession 视图消费的协议常量、严格解码 DTO、流式标题提取与上下文解析辅助函数。
package spawnsession

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	// 统一 UI RPC 方法名（遵循 I23 契约）。
	rpcProposalUpdateOptions = "proposal.update_options"
	rpcProposalApprove       = "proposal.approve"
	rpcProposalDismiss       = "proposal.dismiss"
	rpcOfferAccept           = "offer.accept"
	rpcOfferDecline          = "offer.decline"
	rpcOfferNeverAsk         = "offer.never_ask"
	rpcOpenSession           = "open_session"

	// 视图订阅主题名。
	topicCardUpdated     = "card.updated"
	topicComposerUpdated = "composer.updated"

	// 工具名（支持短名与 plume.spawn-session/<tool> 全限定名）。
	toolSpawnSession     = "spawn_session"
	toolHandOffToSession = "hand_off_to_session"

	// 提案与询问状态枚举。
	statusPending       = "pending"
	statusStarted       = "started"
	statusDismissed     = "dismissed"
	statusWithdrawn     = "withdrawn"
	statusExpired       = "expired"
	statusInherited     = "inherited"
	statusOfferAccepted = "offer_accepted"
	statusOfferDeclined = "offer_declined"

	// 未开启提案 7 天有效期（与后端 ProposalTTL 一致）。
	proposalTTL = 7 * 24 * time.Hour
)

type requestCardContext struct {
	SessionID string          `json:"sessionId,omitempty"`
	RequestID string          `json:"requestId,omitempty"`
	CallID    string          `json:"callId,omitempty"`
	Kind      string          `json:"kind,omitempty"`
	ToolName  string          `json:"toolName,omitempty"`
	Title     string          `json:"title,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type offerCardPayload struct {
	OfferID        string `json:"offerId,omitempty"`
	ProposalID     string `json:"proposalId,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	Title          string `json:"title,omitempty"`
	UseWorktree    bool   `json:"useWorktree,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
	ExpiresAt      int64  `json:"expiresAt,omitempty"`
	Pending        *bool  `json:"pending,omitempty"`
	Status         string `json:"status,omitempty"`
}

func (o offerCardPayload) id() string {
	return firstNonEmpty(o.OfferID, o.ProposalID)
}

func (o offerCardPayload) isPending() bool {
	if o.Pending != nil && !*o.Pending {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(o.Status)) {
	case "", statusPending, "waiting":
		return true
	default:
		return false
	}
}

type toolCardContext struct {
	PaneID     string          `json:"paneId,omitempty"`
	SessionID  string          `json:"sessionId,omitempty"`
	CallID     string          `json:"callId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Status     string          `json:"status,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	Result     string          `json:"result,omitempty"`
	Partial    string          `json:"partial,omitempty"`
	LiveOutput string          `json:"liveOutput,omitempty"`
	Pending    bool            `json:"pending,omitempty"`
	Done       bool            `json:"done,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
	DurationMs int64           `json:"durationMs,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Details    json.RawMessage `json:"details,omitempty"`
}

type spawnToolInput struct {
	Initiation  string `json:"initiation,omitempty"`
	Title       string `json:"title,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	Background  string `json:"background,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Context     string `json:"context,omitempty"`
	Name        string `json:"name,omitempty"`
	UseWorktree bool   `json:"use_worktree,omitempty"`
	ProposalID  string `json:"proposal_id,omitempty"`
}

type spawnToolDetails struct {
	ProposalID        string `json:"proposalId,omitempty"`
	Initiation        string `json:"initiation,omitempty"`
	Title             string `json:"title,omitempty"`
	Prompt            string `json:"prompt,omitempty"`
	Background        string `json:"background,omitempty"`
	Summary           string `json:"summary,omitempty"`
	Context           string `json:"context,omitempty"`
	Name              string `json:"name,omitempty"`
	UseWorktree       bool   `json:"useWorktree,omitempty"`
	Model             string `json:"model,omitempty"`
	ThinkingEffort    string `json:"thinkingEffort,omitempty"`
	OriginSessionID   string `json:"originSessionId,omitempty"`
	StartedSessionID  string `json:"startedSessionId,omitempty"`
	WorktreePath      string `json:"worktreePath,omitempty"`
	WorktreeBranch    string `json:"worktreeBranch,omitempty"`
	CreatedAt         int64  `json:"createdAt,omitempty"`
	Status            string `json:"status,omitempty"`
	ErrorText         string `json:"errorText,omitempty"`
	WorktreeSupported *bool  `json:"worktreeSupported,omitempty"`
	StartedStatus     string `json:"startedStatus,omitempty"`
}

type handOffToolDetails struct {
	ProposalID       string `json:"proposalId,omitempty"`
	Title            string `json:"title,omitempty"`
	Prompt           string `json:"prompt,omitempty"`
	Name             string `json:"name,omitempty"`
	UseWorktree      bool   `json:"useWorktree,omitempty"`
	OriginSessionID  string `json:"originSessionId,omitempty"`
	StartedSessionID string `json:"startedSessionId,omitempty"`
	WorktreePath     string `json:"worktreePath,omitempty"`
	WorktreeBranch   string `json:"worktreeBranch,omitempty"`
	CreatedAt        int64  `json:"createdAt,omitempty"`
	StartedStatus    string `json:"startedStatus,omitempty"`
	ErrorText        string `json:"errorText,omitempty"`
}

type spawnLinkPayload struct {
	ChildSessionID  string `json:"childSessionId,omitempty"`
	OriginSessionID string `json:"originSessionId,omitempty"`
	CallIn          string `json:"callIn,omitempty"`
	ProposalID      string `json:"proposalId,omitempty"`
	ToolCallID      string `json:"toolCallId,omitempty"`
	Name            string `json:"name,omitempty"`
	Title           string `json:"title,omitempty"`
	ReportBack      bool   `json:"reportBack,omitempty"`
	AutoArchive     bool   `json:"autoArchive,omitempty"`
	UseWorktree     bool   `json:"useWorktree,omitempty"`
	WorktreePath    string `json:"worktreePath,omitempty"`
	WorktreeBranch  string `json:"worktreeBranch,omitempty"`
	Model           string `json:"model,omitempty"`
	ThinkingEffort  string `json:"thinkingEffort,omitempty"`
	CreatedAt       int64  `json:"createdAt,omitempty"`
	Status          string `json:"status,omitempty"`
	LastReportAt    int64  `json:"lastReportAt,omitempty"`
}

type composerStatePayload struct {
	SessionID string                            `json:"sessionId,omitempty"`
	Offer     *offerCardPayload                 `json:"offer,omitempty"`
	Link      *spawnLinkPayload                 `json:"link,omitempty"`
	Children  []spawnLinkPayload                `json:"children,omitempty"`
	Worktree  *pluginapi.WorktreeStatusResponse `json:"worktree,omitempty"`
}

type cardActionMeta struct {
	ProposalID     string  `json:"proposalId,omitempty"`
	OfferID        string  `json:"offerId,omitempty"`
	SessionID      string  `json:"sessionId,omitempty"`
	UseWorktree    *bool   `json:"useWorktree,omitempty"`
	Model          *string `json:"model,omitempty"`
	ThinkingEffort *string `json:"thinkingEffort,omitempty"`
}

func strPtr(v string) *string { return &v }

type openSessionArgs struct {
	SessionID       string `json:"sessionId,omitempty"`
	TargetSessionID string `json:"targetSessionId,omitempty"`
	ProposalID      string `json:"proposalId,omitempty"`
	GestureToken    string `json:"gestureToken,omitempty"`
}

type proposalApproveResp struct {
	OK             bool   `json:"ok,omitempty"`
	AlreadyStarted bool   `json:"alreadyStarted,omitempty"`
	ProposalID     string `json:"proposalId,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	WorktreePath   string `json:"worktreePath,omitempty"`
	WorktreeBranch string `json:"worktreeBranch,omitempty"`
}

func normalizeToolName(raw string) string {
	name := strings.TrimSpace(raw)
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.ToLower(strings.TrimSpace(name))
}

func normalizeProposalStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case statusStarted:
		return statusStarted
	case statusDismissed:
		return statusDismissed
	case statusWithdrawn:
		return statusWithdrawn
	case statusExpired:
		return statusExpired
	case statusInherited:
		return statusInherited
	case statusOfferAccepted, "accepted":
		return statusOfferAccepted
	case statusOfferDeclined, "declined":
		return statusOfferDeclined
	case statusPending, "":
		return statusPending
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func normalizeEffort(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || v == "default" {
		return ""
	}
	return v
}

func resolveEffectiveProposalStatus(det spawnToolDetails, viewSessionID string, now time.Time) string {
	st := normalizeProposalStatus(det.Status)
	curSID := strings.TrimSpace(viewSessionID)
	originSID := strings.TrimSpace(det.OriginSessionID)
	// 继承态（fork 自源会话的历史提案）优先级严格高于 started，防止在子会话误把原会话卡片标为本会话已开启。
	if st == statusInherited || (originSID != "" && curSID != "" && originSID != curSID) {
		return statusInherited
	}
	if st == statusStarted || strings.TrimSpace(det.StartedSessionID) != "" {
		return statusStarted
	}
	switch st {
	case statusOfferAccepted, statusOfferDeclined, statusWithdrawn, statusDismissed, statusExpired:
		return st
	}
	if det.CreatedAt > 0 && !now.IsZero() && now.Sub(time.UnixMilli(det.CreatedAt)) >= proposalTTL {
		return statusExpired
	}
	return statusPending
}

func parseInitialOffer(raw json.RawMessage, fallbackSessionID string) offerCardPayload {
	var out offerCardPayload
	out.SessionID = strings.TrimSpace(fallbackSessionID)
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out
	}

	var env requestCardContext
	if json.Unmarshal(trimmed, &env) == nil {
		out.OfferID = firstNonEmpty(env.RequestID, env.CallID)
		out.SessionID = firstNonEmpty(env.SessionID, out.SessionID)
		out.Title = strings.TrimSpace(env.Title)
		if pRaw := bytes.TrimSpace(env.Payload); len(pRaw) > 0 && !bytes.Equal(pRaw, []byte("null")) {
			var nested offerCardPayload
			if json.Unmarshal(pRaw, &nested) == nil {
				out = mergeOfferPayload(out, nested)
			}
		}
	}

	var direct offerCardPayload
	if json.Unmarshal(trimmed, &direct) == nil {
		out = mergeOfferPayload(out, direct)
	}
	return out
}

func mergeOfferPayload(base, patch offerCardPayload) offerCardPayload {
	out := base
	if v := strings.TrimSpace(patch.OfferID); v != "" {
		out.OfferID = v
	}
	if v := strings.TrimSpace(patch.ProposalID); v != "" {
		out.ProposalID = v
	}
	if v := strings.TrimSpace(patch.SessionID); v != "" {
		out.SessionID = v
	}
	if v := strings.TrimSpace(patch.Title); v != "" {
		out.Title = v
	}
	if patch.UseWorktree {
		out.UseWorktree = true
	}
	if v := strings.TrimSpace(patch.Model); v != "" {
		out.Model = v
	}
	if v := strings.TrimSpace(patch.ThinkingEffort); v != "" {
		out.ThinkingEffort = normalizeEffort(v)
	}
	if patch.ExpiresAt > 0 {
		out.ExpiresAt = patch.ExpiresAt
	}
	if patch.Pending != nil {
		b := *patch.Pending
		out.Pending = &b
	}
	if v := strings.TrimSpace(patch.Status); v != "" {
		out.Status = v
	}
	return out
}

func parseToolCardContext(raw json.RawMessage, fallbackSessionID, fallbackPaneID string) toolCardContext {
	var ctx toolCardContext
	if decodeJSON(raw, &ctx) {
		ctx.SessionID = firstNonEmpty(ctx.SessionID, fallbackSessionID)
		ctx.PaneID = firstNonEmpty(ctx.PaneID, fallbackPaneID)
		return ctx
	}
	ctx.SessionID = strings.TrimSpace(fallbackSessionID)
	ctx.PaneID = strings.TrimSpace(fallbackPaneID)
	return ctx
}

func parseSpawnDetails(ctx toolCardContext) spawnToolDetails {
	var det spawnToolDetails
	_ = decodeJSON(ctx.Details, &det)

	var in spawnToolInput
	if decodeJSON(ctx.Input, &in) {
		det.Initiation = firstNonEmpty(det.Initiation, in.Initiation)
		det.Title = firstNonEmpty(det.Title, in.Title)
		det.Prompt = firstNonEmpty(det.Prompt, in.Prompt)
		det.Background = firstNonEmpty(det.Background, in.Background)
		det.Summary = firstNonEmpty(det.Summary, in.Summary)
		det.Context = firstNonEmpty(det.Context, in.Context)
		det.Name = firstNonEmpty(det.Name, in.Name)
		if !det.UseWorktree && in.UseWorktree {
			det.UseWorktree = true
		}
		det.ProposalID = firstNonEmpty(det.ProposalID, in.ProposalID)
	}
	det.ProposalID = firstNonEmpty(det.ProposalID, ctx.CallID)
	det.OriginSessionID = firstNonEmpty(det.OriginSessionID, ctx.SessionID)
	det.ThinkingEffort = normalizeEffort(det.ThinkingEffort)
	return det
}

func parseHandOffDetails(ctx toolCardContext) handOffToolDetails {
	var det handOffToolDetails
	_ = decodeJSON(ctx.Details, &det)

	if det.Title == "" && len(ctx.Input) > 0 {
		var in struct {
			Title       string `json:"title"`
			UseWorktree bool   `json:"use_worktree"`
		}
		if decodeJSON(ctx.Input, &in) {
			det.Title = strings.TrimSpace(in.Title)
			if !det.UseWorktree && in.UseWorktree {
				det.UseWorktree = true
			}
		}
	}
	det.ProposalID = firstNonEmpty(det.ProposalID, ctx.CallID)
	det.OriginSessionID = firstNonEmpty(det.OriginSessionID, ctx.SessionID)
	return det
}

func parseComposerPayload(raw json.RawMessage) (composerStatePayload, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return composerStatePayload{}, false
	}
	var payload composerStatePayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return composerStatePayload{}, false
	}
	return payload, true
}

// extractStreamedTitle 在工具参数流式输出期间安全提取已写出的 title 字段。
func extractStreamedTitle(input json.RawMessage, partial string) string {
	if len(input) > 0 {
		var obj struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(input, &obj) == nil {
			if t := strings.TrimSpace(obj.Title); t != "" {
				return t
			}
		}
	}
	return extractPartialJSONString(partial, "title")
}

func extractPartialJSONString(raw, key string) string {
	if strings.TrimSpace(raw) == "" || key == "" {
		return ""
	}
	needle := `"` + key + `"`
	for off := 0; off < len(raw); {
		idx := strings.Index(raw[off:], needle)
		if idx < 0 {
			return ""
		}
		pos := off + idx
		if precededByOddBackslashes(raw, pos) {
			off = pos + len(needle)
			continue
		}
		rest := strings.TrimLeft(raw[pos+len(needle):], " \t\r\n")
		if len(rest) == 0 || rest[0] != ':' {
			off = pos + len(needle)
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if len(rest) == 0 || rest[0] != '"' {
			off = pos + len(needle)
			continue
		}
		return unescapePartialJSONString(rest[1:])
	}
	return ""
}

func precededByOddBackslashes(str string, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && str[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func unescapePartialJSONString(body string) string {
	end := len(body)
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' {
			i++
			continue
		}
		if body[i] == '"' {
			end = i
			break
		}
	}
	chunk := trimTrailingIncompleteEscape(body[:end])
	if chunk == "" {
		return ""
	}
	var decoded string
	if err := json.Unmarshal([]byte(`"`+chunk+`"`), &decoded); err == nil {
		return strings.TrimSpace(decoded)
	}
	return strings.TrimSpace(chunk)
}

func trimTrailingIncompleteEscape(str string) string {
	if str == "" {
		return ""
	}
	if idx := strings.LastIndex(str, `\u`); idx >= 0 && len(str)-idx < 6 && !precededByOddBackslashes(str, idx) {
		hexPart := str[idx+2:]
		allHex := true
		for i := 0; i < len(hexPart); i++ {
			c := hexPart[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				allHex = false
				break
			}
		}
		if allHex {
			str = str[:idx]
		}
	}
	if len(str) > 0 && str[len(str)-1] == '\\' && !precededByOddBackslashes(str, len(str)-1) {
		str = str[:len(str)-1]
	}
	return str
}

func decodeJSON(raw json.RawMessage, dst any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || dst == nil {
		return false
	}
	return json.Unmarshal(trimmed, dst) == nil
}

func marshalArgs(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func currentUIContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}

func currentTimeNow() time.Time {
	if c := currentUIContext(); c != nil {
		return c.Now()
	}
	return time.Now()
}

// currentWallTime 用于校验后端 Unix 毫秒时间戳（如提案 7 天 TTL）；
// 当无头测试虚拟时钟处于零纪元（早于 2020 年）时回退真实挂钟，避免误判永不过期。
func currentWallTime() time.Time {
	if c := currentUIContext(); c != nil {
		if now := c.Now(); now.Year() >= 2020 {
			return now
		}
	}
	return time.Now()
}
