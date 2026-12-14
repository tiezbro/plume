// native_summary_card_model.go 定义通用摘要卡片的数据结构、JSON 载荷解析、默认值补全、
// 主题语义色映射以及面向 ui.rpc 与受控宿主动作（ExecuteHostAction）的异步派发逻辑。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

type summaryCardBadge struct {
	Label string `json:"label,omitempty"`
	Text  string `json:"text,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

func (b summaryCardBadge) displayLabel() string {
	return firstNonEmptyStr(b.Label, b.Text)
}

type summaryCardField struct {
	Label string `json:"label,omitempty"`
	Key   string `json:"key,omitempty"`
	Value string `json:"value,omitempty"`
}

func (f summaryCardField) displayLabel() string {
	return firstNonEmptyStr(f.Label, f.Key)
}

type summaryCardAction struct {
	ID              string          `json:"id,omitempty"`
	Label           string          `json:"label,omitempty"`
	Icon            string          `json:"icon,omitempty"`
	Tooltip         string          `json:"tooltip,omitempty"`
	RPCMethod       string          `json:"rpcMethod,omitempty"`
	RPCArgs         json.RawMessage `json:"rpcArgs,omitempty"`
	HostAction      string          `json:"hostAction,omitempty"`
	Target          string          `json:"target,omitempty"`
	TargetKind      string          `json:"targetKind,omitempty"`
	TargetPath      string          `json:"targetPath,omitempty"`
	TargetSessionID string          `json:"targetSessionId,omitempty"`
	Path            string          `json:"path,omitempty"`
	SessionID       string          `json:"sessionId,omitempty"`
	Payload         map[string]any  `json:"payload,omitempty"`
}

type summaryCardData struct {
	Title         string             `json:"title,omitempty"`
	Icon          string             `json:"icon,omitempty"`
	Status        string             `json:"status,omitempty"`
	StatusTone    string             `json:"statusTone,omitempty"`
	Badges        []summaryCardBadge `json:"badges,omitempty"`
	Fields        []summaryCardField `json:"fields,omitempty"`
	Items         []string           `json:"items,omitempty"`
	Preview       string             `json:"preview,omitempty"`
	Body          string             `json:"body,omitempty"`
	ErrorText     string             `json:"errorText,omitempty"`
	PrimaryAction *summaryCardAction `json:"primaryAction,omitempty"`
	LinkAction    *summaryCardAction `json:"linkAction,omitempty"`
}

func (d summaryCardData) hasAnyContent() bool {
	return d.Title != "" || d.Icon != "" || d.Status != "" || d.StatusTone != "" ||
		len(d.Badges) > 0 || len(d.Fields) > 0 || len(d.Items) > 0 ||
		d.Preview != "" || d.Body != "" || d.ErrorText != "" ||
		d.PrimaryAction != nil || d.LinkAction != nil
}

func resolveSummaryCardData(nvCtx NativeViewContext) summaryCardData {
	if nvCtx.Manager != nil {
		if raw, _, ok := nvCtx.Manager.NativeViewPayload(nvCtx.SurfaceID); ok {
			if card, parsed := parseSummaryCardJSON(raw); parsed {
				return fillSummaryCardDefaults(card, nvCtx)
			}
		}
	}
	if len(nvCtx.Details) > 0 {
		if card, parsed := parseSummaryCardJSON(nvCtx.Details); parsed {
			return fillSummaryCardDefaults(card, nvCtx)
		}
	}
	return fillSummaryCardDefaults(summaryCardData{}, nvCtx)
}

func parseSummaryCardJSON(raw json.RawMessage) (summaryCardData, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return summaryCardData{}, false
	}
	var env struct {
		SummaryCard *summaryCardData `json:"summaryCard"`
	}
	if json.Unmarshal(trimmed, &env) == nil && env.SummaryCard != nil && env.SummaryCard.hasAnyContent() {
		return *env.SummaryCard, true
	}
	var direct summaryCardData
	if json.Unmarshal(trimmed, &direct) == nil && direct.hasAnyContent() {
		return direct, true
	}
	return summaryCardData{}, false
}

func fillSummaryCardDefaults(card summaryCardData, nvCtx NativeViewContext) summaryCardData {
	if strings.TrimSpace(card.Title) == "" {
		card.Title = firstNonEmptyStr(nvCtx.Title, nvCtx.Summary, nvCtx.DisplayName, nvCtx.PluginID)
	}
	if nvCtx.IsError {
		if strings.TrimSpace(card.ErrorText) == "" {
			card.ErrorText = firstNonEmptyStr(nvCtx.Result, nvCtx.Summary)
		}
		if strings.TrimSpace(card.StatusTone) == "" {
			card.StatusTone = "danger"
		}
	}
	return card
}

func dispatchSummaryCardAction(nvCtx NativeViewContext, act summaryCardAction) {
	mgr := nvCtx.Manager
	if mgr == nil {
		return
	}
	baseCtx := mgr.lifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	if method := strings.TrimSpace(act.RPCMethod); method != "" {
		args := bytes.TrimSpace(act.RPCArgs)
		if len(args) == 0 {
			args = json.RawMessage(`{}`)
		}
		// 经生命周期受控后台协程发起 ui.rpc，避免阻塞主 UI 渲染线程。
		go func() {
			if baseCtx.Err() != nil {
				return
			}
			rpcCtx, cancel := context.WithTimeout(baseCtx, slotInvokeTimeout)
			defer cancel()
			if _, err := mgr.invokeMountedUIRPC(rpcCtx, nvCtx.PluginID, pluginapi.UIRPCRequest{
				SurfaceID: nvCtx.SurfaceID,
				Method:    method,
				SessionID: nvCtx.SessionID,
				Args:      args,
			}); err != nil {
				mgr.reportError(nvCtx.PluginID, err)
			}
		}()
		return
	}
	hostAct, ok := resolveSummaryCardHostAction(act, nvCtx.SessionID)
	if !ok {
		return
	}
	// 因为生产 HostActionFn 内部会经 Runtime.CallUI 回切主线程，所以必须在受控后台协程中发起调用，防止在按钮 OnClick 上自锁。
	go func() {
		if baseCtx.Err() != nil {
			return
		}
		actCtx, cancel := context.WithTimeout(baseCtx, slotInvokeTimeout)
		defer cancel()
		if _, err := mgr.ExecuteHostAction(actCtx, nvCtx.PluginID, nvCtx.SurfaceID, hostAct); err != nil {
			mgr.reportError(nvCtx.PluginID, err)
		}
	}()
}

func resolveSummaryCardHostAction(act summaryCardAction, defaultSessionID string) (uischema.HostAction, bool) {
	kind := strings.TrimSpace(act.HostAction)
	if kind == "" {
		return uischema.HostAction{}, false
	}
	target := strings.TrimSpace(act.Target)
	targetKind := strings.ToLower(strings.TrimSpace(act.TargetKind))
	targetPath := firstNonEmptyStr(act.TargetPath, act.Path)
	targetSID := firstNonEmptyStr(act.TargetSessionID, act.SessionID)
	var payload map[string]any
	if len(act.Payload) > 0 {
		payload = make(map[string]any, len(act.Payload)+2)
		for k, v := range act.Payload {
			payload[k] = v
		}
	}
	switch strings.ToLower(kind) {
	case "opensession", "open_session":
		sid := firstNonEmptyStr(target, targetSID, defaultSessionID)
		if sid == "" {
			return uischema.HostAction{}, false
		}
		return uischema.HostAction{Kind: uischema.HostActionOpenSession, Target: sid, Payload: payload}, true
	case "openpanel", "open_panel":
		panelTarget := firstNonEmptyStr(target, targetKind)
		if targetPath != "" {
			if payload == nil {
				payload = map[string]any{}
			}
			if _, exists := payload["path"]; !exists {
				payload["path"] = targetPath
			}
			if panelTarget == "" {
				panelTarget = "file_preview"
			}
		}
		if panelTarget == "" {
			return uischema.HostAction{}, false
		}
		if strings.EqualFold(panelTarget, "file_preview") {
			// 缺省补齐所属会话 ID，确保分屏/多窗格内卡片的 file_preview 严格命中自身会话 scratchDir。
			payload = ensureFilePreviewSessionID(payload, firstNonEmptyStr(targetSID, defaultSessionID))
		}
		return uischema.HostAction{Kind: uischema.HostActionOpenPanel, Target: panelTarget, Payload: payload}, true
	case "navigate":
		if targetKind == "session" || (targetKind == "" && targetSID != "" && targetPath == "") {
			sid := firstNonEmptyStr(targetSID, target, defaultSessionID)
			if sid == "" {
				return uischema.HostAction{}, false
			}
			return uischema.HostAction{Kind: uischema.HostActionOpenSession, Target: sid, Payload: payload}, true
		}
		if targetKind == "file_preview" || targetPath != "" {
			if payload == nil {
				payload = map[string]any{}
			}
			if targetPath != "" {
				payload["path"] = targetPath
			}
			payload = ensureFilePreviewSessionID(payload, firstNonEmptyStr(targetSID, defaultSessionID))
			return uischema.HostAction{Kind: uischema.HostActionOpenPanel, Target: "file_preview", Payload: payload}, true
		}
		if panelTarget := firstNonEmptyStr(target, targetKind); panelTarget != "" {
			return uischema.HostAction{Kind: uischema.HostActionOpenPanel, Target: panelTarget, Payload: payload}, true
		}
		return uischema.HostAction{}, false
	case "openexternal", "open_external":
		uri := firstNonEmptyStr(target, targetPath)
		return uischema.HostAction{Kind: uischema.HostActionOpenExternal, Target: uri, Payload: payload}, uri != ""
	default:
		hk := uischema.HostActionKind(kind)
		if !hk.Valid() {
			return uischema.HostAction{}, false
		}
		return uischema.HostAction{Kind: hk, Target: target, Payload: payload}, true
	}
}

func ensureFilePreviewSessionID(payload map[string]any, sessionID string) map[string]any {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return payload
	}
	if payload == nil {
		return map[string]any{"sessionId": sid}
	}
	if raw, _ := payload["sessionId"].(string); strings.TrimSpace(raw) == "" {
		payload["sessionId"] = sid
	}
	return payload
}

func parseSummaryBadgeTone(raw string) display.BadgeTone {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "info", "accent":
		return display.BadgeInfo
	case "success", "ok":
		return display.BadgeSuccess
	case "warning", "warn":
		return display.BadgeWarning
	case "danger", "error":
		return display.BadgeDanger
	default:
		return display.BadgeNeutral
	}
}

func summaryToneColor(cur theme.Palette, tone display.BadgeTone) s.Color {
	switch tone {
	case display.BadgeInfo:
		return cur.Accent
	case display.BadgeSuccess:
		return cur.Ok
	case display.BadgeWarning:
		return cur.Warning
	case display.BadgeDanger:
		return cur.Danger
	default:
		return cur.InkFaint
	}
}

func summaryIconColor(cur theme.Palette, tone display.BadgeTone) s.Color {
	switch tone {
	case display.BadgeDanger:
		return cur.Danger
	case display.BadgeWarning:
		return cur.Warning
	case display.BadgeInfo:
		return cur.Accent
	default:
		return cur.InkMuted
	}
}

func resolveActionIcon(name string) *ui.SVG {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return nil
	}
	return slotIconMap[trimmed]
}

func summaryCardEqual(a, b summaryCardData) bool {
	if a.Title != b.Title || a.Icon != b.Icon || a.Status != b.Status || a.StatusTone != b.StatusTone ||
		a.Preview != b.Preview || a.Body != b.Body || a.ErrorText != b.ErrorText {
		return false
	}
	if !slices.Equal(a.Badges, b.Badges) || !slices.Equal(a.Fields, b.Fields) || !slices.Equal(a.Items, b.Items) {
		return false
	}
	return summaryCardActionEqual(a.PrimaryAction, b.PrimaryAction) && summaryCardActionEqual(a.LinkAction, b.LinkAction)
}

func summaryCardActionEqual(a, b *summaryCardAction) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.ID != b.ID || a.Label != b.Label || a.Icon != b.Icon || a.Tooltip != b.Tooltip ||
		a.RPCMethod != b.RPCMethod || !bytes.Equal(a.RPCArgs, b.RPCArgs) ||
		a.HostAction != b.HostAction || a.Target != b.Target || a.TargetKind != b.TargetKind ||
		a.TargetPath != b.TargetPath || a.TargetSessionID != b.TargetSessionID ||
		a.Path != b.Path || a.SessionID != b.SessionID {
		return false
	}
	return summaryPayloadEqual(a.Payload, b.Payload)
}

func summaryPayloadEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || fmt.Sprint(av) != fmt.Sprint(bv) {
			return false
		}
	}
	return true
}

func summaryBadgesSignature(badges []summaryCardBadge) string {
	if len(badges) == 0 {
		return ""
	}
	var b strings.Builder
	for _, item := range badges {
		lbl := item.displayLabel()
		if lbl == "" {
			continue
		}
		b.WriteString(lbl)
		b.WriteByte('\x01')
		b.WriteString(strings.ToLower(strings.TrimSpace(item.Tone)))
		b.WriteByte('\x00')
	}
	return b.String()
}
