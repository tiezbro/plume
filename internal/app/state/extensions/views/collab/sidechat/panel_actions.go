// panel_actions.go 实现侧边聊天单面板视图的快捷键动作（新建/关闭当前绑定子会话、关闭确认）
// 以及 child_session.state 载荷解码、实例归属过滤与状态辅助。
package sidechat

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
)

func (c *panelController) addTab() {
	st := c.stateSig.Peek()
	actID := firstNonEmpty(st.AddTabActionID, defaultActionTabNew)
	parentID := c.resolveParentSessionID()
	payload := map[string]any{
		"parentSessionId": parentID,
		"sessionId":       parentID,
	}
	if c.view.TabID > 0 {
		payload["panelTabId"] = c.view.TabID
	}
	c.invokePanelAction(actID, payload, func(res panelActionResult) {
		// 若当前面板仍为空态且后端直接返回了新建子会话 ID，则就地绑定到本面板。
		if c.boundChildID() == "" && strings.TrimSpace(res.SessionID) != "" {
			sid := strings.TrimSpace(res.SessionID)
			c.boundTabID = firstNonEmpty(res.TabID, c.boundTabID)
			c.childLocal(sid)
			cur := c.stateSig.Peek()
			cur.SessionID = sid
			if c.boundTabID != "" {
				cur.ActiveTabID = c.boundTabID
			}
			c.stateSig.Set(cur)
			c.boundChildSig.Set(sid)
		}
	})
}

func (c *panelController) requestCloseBoundTab() {
	childID := c.boundChildID()
	if childID == "" && c.boundTabID == "" {
		return
	}
	st := c.stateSig.Peek()
	actID := firstNonEmpty(st.CloseTabActionID, defaultActionTabClose)
	payload := map[string]any{
		"parentSessionId": c.resolveParentSessionID(),
		"tabId":           c.boundTabID,
		"sessionId":       childID,
	}
	if c.view.TabID > 0 {
		payload["panelTabId"] = c.view.TabID
	}
	c.invokePanelAction(actID, payload, func(res panelActionResult) {
		if res.NeedsConfirm {
			c.setPendingClose(pendingCloseDialog{
				Open:      true,
				TabID:     firstNonEmpty(res.TabID, c.boundTabID),
				SessionID: firstNonEmpty(res.SessionID, childID),
			})
			return
		}
		if res.Closed {
			c.clearBoundChild(childID)
		}
	})
}

func (c *panelController) cancelCloseConfirm() {
	dlg := c.pendingCloseSig.Peek()
	c.setPendingClose(pendingCloseDialog{})
	if !dlg.Open {
		return
	}
	payload := map[string]any{
		"parentSessionId": c.resolveParentSessionID(),
		"tabId":           dlg.TabID,
		"sessionId":       dlg.SessionID,
	}
	if c.view.TabID > 0 {
		payload["panelTabId"] = c.view.TabID
	}
	c.invokePanelAction(defaultActionTabCloseCancel, payload, nil)
}

func (c *panelController) confirmClosePending(dlg pendingCloseDialog, dontAsk bool) {
	if !dlg.Open {
		return
	}
	c.setPendingClose(pendingCloseDialog{})
	actID := defaultActionTabCloseConfirm
	if dontAsk {
		actID = defaultActionTabCloseDontAsk
	}
	payload := map[string]any{
		"parentSessionId": c.resolveParentSessionID(),
		"tabId":           dlg.TabID,
		"sessionId":       dlg.SessionID,
	}
	if c.view.TabID > 0 {
		payload["panelTabId"] = c.view.TabID
	}
	c.invokePanelAction(actID, payload, func(res panelActionResult) {
		if res.Closed || res.OK {
			c.clearBoundChild(dlg.SessionID)
		}
	})
}

func (c *panelController) clearBoundChild(sessionID string) {
	if sid := strings.TrimSpace(sessionID); sid != "" {
		delete(c.perChild, sid)
	}
	cur := c.stateSig.Peek()
	if cur.SessionID == sessionID || sessionID == "" {
		cur.SessionID = ""
		cur.ActiveTabID = ""
		cur.AboveComposerBanners = nil
	}
	c.boundTabID = ""
	c.stateSig.Set(cur)
	c.boundChildSig.Set("")
}

func (c *panelController) invokePanelAction(actionID string, payload map[string]any, onOK func(panelActionResult)) {
	actID := strings.TrimSpace(actionID)
	if actID == "" || c.view.Call == nil {
		return
	}
	if payload == nil {
		payload = make(map[string]any)
	}
	payload["surfaceId"] = strings.TrimSpace(c.view.SurfaceID)
	if c.view.TabID > 0 {
		if _, exists := payload["panelTabId"]; !exists {
			payload["panelTabId"] = c.view.TabID
		}
	}
	if c.view.Gesture != nil {
		gAct, gTarget := c.gestureForPanelAction(actID)
		if tok, err := c.view.Gesture(gAct, gTarget); err == nil && tok != "" {
			payload["gestureToken"] = tok
		}
	}
	c.busyActionSig.Set(actID)
	c.view.Call(actID, marshalJSON(payload), func(raw json.RawMessage, err error) {
		if !c.mounted {
			return
		}
		if c.busyActionSig.Peek() == actID {
			c.busyActionSig.Set("")
		}
		if err != nil {
			c.errTextSig.Set(err.Error())
			return
		}
		c.errTextSig.Set("")
		var res panelActionResult
		// 部分动作仅返回空体或自定义载荷，缺省回执字段时保留零值交由 onOK 判断。
		_ = decodeJSON(raw, &res)
		if onOK != nil {
			onOK(res)
		}
	})
}

func (c *panelController) gestureForPanelAction(actID string) (string, string) {
	st := c.stateSig.Peek()
	addAct := firstNonEmpty(st.AddTabActionID, defaultActionTabNew)
	closeAct := firstNonEmpty(st.CloseTabActionID, defaultActionTabClose)
	switch actID {
	case defaultActionTabNew, addAct:
		return "openPanel", "side-chat"
	case defaultActionTabClose, defaultActionTabCloseConfirm, defaultActionTabCloseDontAsk, closeAct:
		return "closePanel", "side-chat"
	default:
		return actID, firstNonEmpty(c.view.SurfaceID, c.view.SlotID)
	}
}

func decodePanelPayload(raw json.RawMessage) (pluginapi.ChildSessionViewState, panelEnvelopeMeta, panelInjectedDraft, []panelPendingQuote, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return pluginapi.ChildSessionViewState{}, panelEnvelopeMeta{}, panelInjectedDraft{}, nil, false
	}
	var st pluginapi.ChildSessionViewState
	var inj panelInjectedDraft
	var meta struct {
		SurfaceID     string              `json:"surfaceId,omitempty"`
		PanelTabID    int                 `json:"panelTabId,omitempty"`
		PendingQuotes []panelPendingQuote `json:"pendingQuotes,omitempty"`
	}
	// 注入草稿、待消费结构化引用与实例路由信封字段均为可选附加项，缺省时按零值处理。
	_ = json.Unmarshal(trimmed, &inj)
	_ = json.Unmarshal(trimmed, &meta)
	envMeta := panelEnvelopeMeta{
		SurfaceID:  strings.TrimSpace(meta.SurfaceID),
		PanelTabID: meta.PanelTabID,
	}

	decoded := false
	var env map[string]json.RawMessage
	if json.Unmarshal(trimmed, &env) != nil || len(env) == 0 {
		return pluginapi.ChildSessionViewState{}, envMeta, inj, meta.PendingQuotes, false
	}
	for _, key := range [2]string{"childSession", "state"} {
		if sub := bytes.TrimSpace(env[key]); len(sub) > 0 && sub[0] == '{' && json.Unmarshal(sub, &st) == nil {
			decoded = true
			break
		}
	}
	if !decoded && hasChildSessionStateField(env) && json.Unmarshal(trimmed, &st) == nil {
		decoded = true
	}
	if !decoded {
		return pluginapi.ChildSessionViewState{}, envMeta, inj, meta.PendingQuotes, false
	}
	return st, envMeta, inj, meta.PendingQuotes, true
}

// matchesPanelInstance 校验事件/快照信封是否归属当前顶层面板实例，防止多实例侧聊面板相互串台。
func matchesPanelInstance(v pluginsurface.View, meta panelEnvelopeMeta) bool {
	if meta.SurfaceID != "" && strings.TrimSpace(v.SurfaceID) != "" && meta.SurfaceID != strings.TrimSpace(v.SurfaceID) {
		return false
	}
	if meta.PanelTabID > 0 && v.TabID > 0 && meta.PanelTabID != v.TabID {
		return false
	}
	return true
}

func hasChildSessionStateField(env map[string]json.RawMessage) bool {
	for _, k := range []string{
		"parentSessionId", "sessionId", "activeTabId", "tabs", "mode",
		"allowAddTab", "topBanners", "aboveComposerBanners", "headerActions",
		"emptyTitle", "emptyDescription", "title", "taskId",
	} {
		if _, ok := env[k]; ok {
			return true
		}
	}
	return false
}

func extractCloseConfirmBanner(st pluginapi.ChildSessionViewState, bindingTabID, childID string) pendingCloseDialog {
	for _, b := range st.TopBanners {
		id := strings.TrimSpace(b.ID)
		if !strings.HasPrefix(id, closeConfirmBannerPrefix) {
			continue
		}
		tabID := strings.TrimPrefix(id, closeConfirmBannerPrefix)
		if bindingTabID != "" && tabID != "" && tabID != bindingTabID {
			continue
		}
		sideID := childID
		for _, t := range st.Tabs {
			if t.ID == tabID && strings.TrimSpace(t.SessionID) != "" {
				sideID = strings.TrimSpace(t.SessionID)
				break
			}
		}
		return pendingCloseDialog{
			Open:      true,
			TabID:     firstNonEmpty(tabID, bindingTabID),
			SessionID: sideID,
			Title:     strings.TrimSpace(b.Title),
			Detail:    strings.TrimSpace(b.Text),
		}
	}
	return pendingCloseDialog{}
}

func isPanelStateEmpty(st pluginapi.ChildSessionViewState, boundChildID string) bool {
	return strings.TrimSpace(boundChildID) == "" && strings.TrimSpace(st.SessionID) == "" && len(st.AboveComposerBanners) == 0
}

func isUnsupportedMethodError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "unknown") || strings.Contains(msg, "unsupported")
}

func bannerToneFromString(raw string) feedback.BannerTone {
	switch parseBadgeTone(raw) {
	case display.BadgeSuccess:
		return feedback.BannerSuccess
	case display.BadgeWarning:
		return feedback.BannerWarning
	case display.BadgeDanger:
		return feedback.BannerDanger
	default:
		return feedback.BannerInfo
	}
}
