// panels_actions.go 负责协作子会话面板开关快捷键、侧聊多实例标签打开/复用/键解析、子智能体任务跳转与停用清理。
package collab

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/delivery"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
)

// ToggleSubagentPanel 须在 UI 主线程调用：响应 ⌥⌘U 或斜杠命令切换子智能体右侧面板。
func (h *Host) ToggleSubagentPanel() {
	if h == nil || h.deps.Panels.ToggleSubagentTab == nil {
		return
	}
	h.deps.Panels.ToggleSubagentTab(h.OpenSubagentTask)
}

// HandlePanelShortcuts 须在 UI 渲染期调用：注册子智能体（⌥⌘U）与侧边聊天（⌥⌘S）全局面板快捷键。
func (h *Host) HandlePanelShortcuts(_ string) bool {
	if h == nil {
		return false
	}
	if h.isPluginEnabled(collabsubagents.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyU, h.ToggleSubagentPanel)
	}
	if h.isPluginEnabled(collabsidechat.PluginID) {
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyS, func() {
			kind := state.PanelTabKind(prefs.CanonicalPanelKindSideChat)
			activeSID := ""
			if h.app != nil {
				activeSID = strings.TrimSpace(h.app.ActiveSessionID())
			}
			hasTabs := h.deps.Panels.MainTabIDsByKind != nil && len(h.deps.Panels.MainTabIDsByKind(kind)) > 0
			if (activeSID != "" || hasTabs) && h.deps.Panels.TogglePanelKindShortcut != nil {
				h.deps.Panels.TogglePanelKindShortcut(kind)
			}
		})
	}
	return false
}

// HandleSubagentPanelToggle 须在 UI 主线程调用：响应外部斜杠命令返回的 togglePanel 载荷切换子智能体面板。
func (h *Host) HandleSubagentPanelToggle(pluginID, slotID string, payload map[string]any) bool {
	if h == nil {
		return false
	}
	ok := pluginID == collabsubagents.PluginID && slotID == collabsubagents.PanelSlotID && parsePayloadBool(payload, "togglePanel")
	activeSID := ""
	if h.app != nil {
		activeSID = h.app.ActiveSessionID()
	}
	if sid, _ := payload["sessionId"].(string); ok && sid == activeSID && h.isPluginEnabled(pluginID) {
		h.ToggleSubagentPanel()
	}
	return ok
}

// HandleSubsessionOpenPanelAction 须在 UI 主线程调用：路由 plume.subagents 的打开面板 HostAction 至对应任务标签页。
func (h *Host) HandleSubsessionOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) bool {
	if h == nil || !strings.EqualFold(strings.TrimSpace(pluginID), collabsubagents.PluginID) ||
		(panelTarget != collabsubagents.PanelSlotID && panelTarget != prefs.CanonicalPanelKindSubagents) {
		return false
	}
	tid, _ := payload["taskId"].(string)
	if tid = cmp.Or(strings.TrimSpace(tid), strings.TrimSpace(fmt.Sprint(payload["id"]))); tid == "<nil>" {
		tid = ""
	}
	pid, _ := payload["parentSessionId"].(string)
	sid, _ := payload["sessionId"].(string)
	h.OpenSubagentTask(cmp.Or(pid, sid), tid)
	if res != nil {
		res["panel"] = prefs.CanonicalPanelKindSubagents
		if tid != "" {
			res["taskId"] = tid
		}
	}
	return true
}

// OpenSubagentTask 须在 UI 主线程调用：打开或聚焦目标子智能体任务的顶层面板标签页并异步同步插件选中态。
func (h *Host) OpenSubagentTask(sessionID, taskID string) {
	if h == nil || !h.isPluginEnabled(collabsubagents.PluginID) || h.deps.Panels.OpenSubagentTab == nil {
		return
	}
	activeSID := ""
	if h.app != nil {
		activeSID = strings.TrimSpace(h.app.ActiveSessionID())
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), activeSID)
	ref, tid, ok := h.deps.Panels.OpenSubagentTab(sid, taskID)
	if !ok || tid == "" {
		return
	}
	h.SetSelectedSubagentTaskID(sid, tid)
	h.InvokeUIRPCAsync(
		collabsubagents.PluginID,
		fmt.Sprintf("%s:%d", prefs.CanonicalPanelKindSubagents, ref.ID),
		sid,
		collabsubagents.RPCSelectTask,
		map[string]any{
			"parentSessionId": sid,
			"taskId":          tid,
			"sessionId":       tid,
			"childSessionId":  tid,
			"toolCallId":      tid,
			"role":            tid,
			"openPanel":       false,
		},
	)
}

// StopSubagentTask 须在 UI 主线程调用：经纯契约插件 UI RPC 取消子任务，插件运行时不可用时直接收敛账本并停跑子会话。
func (h *Host) StopSubagentTask(sessionID, taskID string) {
	tid := strings.TrimSpace(taskID)
	if h == nil || tid == "" {
		return
	}
	activeSID := ""
	if h.app != nil {
		activeSID = strings.TrimSpace(h.app.ActiveSessionID())
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), activeSID)
	if h.pluginRuntime() != nil {
		h.InvokeUIRPCAsync(
			collabsubagents.PluginID,
			prefs.CanonicalPanelKindSubagents,
			sid,
			collabsubagents.RPCStopTask,
			map[string]any{"parentSessionId": sid, "taskId": tid},
		)
		return
	}
	if h.rt != nil && h.rt.Collab != nil && h.rt.Collab.Tasks() != nil {
		if rec, ok := h.rt.Collab.Tasks().Cancel(tid, delivery.TaskStopAborted); ok && rec.ChildSessionID != "" && h.turns != nil {
			h.turns.StopSession(rec.ChildSessionID)
		}
	}
}

// OpenSideChatSession 须在 UI 主线程调用：经多实例顶层面板键打开或聚焦目标侧边聊天标签页。
func (h *Host) OpenSideChatSession(parentID, sideID string) {
	if h == nil || !h.isPluginEnabled(collabsidechat.PluginID) {
		return
	}
	activeSID := ""
	if h.app != nil {
		activeSID = strings.TrimSpace(h.app.ActiveSessionID())
	}
	h.HandleSideChatOpenPanelAction(collabsidechat.PluginID, collabsidechat.PanelSlotID, map[string]any{
		"parentSessionId": cmp.Or(strings.TrimSpace(parentID), activeSID),
		"sideSessionId":   strings.TrimSpace(sideID),
	}, map[string]any{})
}

// HandleSideChatOpenPanelAction 须在 UI 主线程调用：处理 plume.side-chat 的打开面板动作，
// 优先按 surfaceId/tabId/sessionId 聚焦已有顶层多实例标签或原地复用空标签，否则按稳定键新开标签。
func (h *Host) HandleSideChatOpenPanelAction(pluginID, panelTarget string, payload, res map[string]any) bool {
	kindStr := prefs.CanonicalPanelKindSideChat
	if h == nil || h.deps.Panels.OpenTab == nil ||
		!strings.EqualFold(strings.TrimSpace(pluginID), collabsidechat.PluginID) ||
		(panelTarget != "" && panelTarget != collabsidechat.PanelSlotID && panelTarget != kindStr) {
		return false
	}
	strVal := func(keys ...string) string {
		for _, k := range keys {
			if s, _ := payload[k].(string); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	scopeSID := ""
	if h.deps.Panels.CurrentScope != nil {
		scopeSID = strings.TrimSpace(h.deps.Panels.CurrentScope().SessionID)
	}
	currentID := ""
	if h.app != nil {
		currentID = strings.TrimSpace(h.app.CurrentID)
	}
	parentSID := cmp.Or(strVal("parentSessionId"), scopeSID, currentID)
	sideSID := strVal("sideSessionId")
	logicalTabID := strVal("tabId")
	if cand := strVal("sessionId"); sideSID == "" && cand != parentSID {
		sideSID = cand
	}
	wantTabID := ParseSideChatPanelTabID(kindStr, strVal("surfaceId"), payload)
	var sideKey, tabKey, explicitKey string
	if sideSID != "" {
		sideKey = kindStr + ":" + sideSID
	}
	if logicalTabID != "" {
		tabKey = kindStr + ":" + logicalTabID
	}

	var snap PanelLayoutSnapshot
	if h.deps.Panels.LayoutSnapshot != nil {
		snap = h.deps.Panels.LayoutSnapshot(parentSID)
	}
	var bareTab statewf.PanelTabRef
	for _, ref := range snap.Tabs {
		if ref.Kind != kindStr {
			continue
		}
		if (wantTabID > 0 && ref.ID == wantTabID) || (sideKey != "" && ref.Key == sideKey) || (tabKey != "" && ref.Key == tabKey) {
			explicitKey = ref.Key
			break
		}
		if bareTab.ID == 0 && IsBareSideChatTabKey(kindStr, ref.Key) {
			bareTab = ref
		} else if bareTab.ID > 0 && ref.ID == snap.ActiveTabID && IsBareSideChatTabKey(kindStr, ref.Key) {
			bareTab = ref
		}
	}

	allowReuse, _ := payload["allowReuse"].(bool)
	_, hasAllowReuse := payload["allowReuse"]
	newTab, _ := payload["newTab"].(bool)
	if explicitKey == "" && bareTab.ID > 0 && sideKey != "" && !newTab && (!hasAllowReuse || allowReuse) {
		// 空侧聊标签首次绑定 sideSID 时原地复用既有 ref.ID 并补齐稳定键，防止克隆重复标签。
		if h.deps.Panels.RebindTabKey != nil && h.deps.Panels.RebindTabKey(bareTab.ID, sideKey) {
			explicitKey = sideKey
		} else {
			explicitKey = bareTab.Key
		}
	}
	ref, ok := h.deps.Panels.OpenTab(PanelOpenRequest{
		Kind:      state.PanelTabKind(kindStr),
		Scope:     statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: parentSID},
		Key:       cmp.Or(explicitKey, sideKey, tabKey),
		Multiple:  true,
		OpenPanel: true,
	})
	if !ok {
		return false
	}
	if res != nil {
		res["panel"] = kindStr
		res["tabId"] = ref.ID
		res["surfaceId"] = fmt.Sprintf("%s:%d", kindStr, ref.ID)
		if sideSID != "" {
			res["sessionId"] = sideSID
		}
	}
	return true
}

// IsBareSideChatTabKey 判断侧聊面板标签键是否尚未绑定具体子会话 ID（空串、裸 kind 或纯数字临时后缀）。
func IsBareSideChatTabKey(kindStr, key string) bool {
	if key == "" || key == kindStr {
		return true
	}
	suffix, ok := strings.CutPrefix(key, kindStr+":")
	if !ok || suffix == "" {
		return false
	}
	_, err := strconv.Atoi(suffix)
	return err == nil
}

// ParseSideChatPanelTabID 从 surfaceId 或载荷的 panelTabId/tabId 字段解析正整数面板标签页 ID。
func ParseSideChatPanelTabID(kindStr, surfaceID string, payload map[string]any) int {
	if suffix, ok := strings.CutPrefix(surfaceID, kindStr+":"); ok {
		if id, err := strconv.Atoi(strings.TrimSpace(suffix)); err == nil && id > 0 {
			return id
		}
	}
	for _, k := range []string{"panelTabId", "tabId"} {
		if raw := payload[k]; raw != nil {
			if id, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw))); err == nil && id > 0 {
				return id
			}
		}
	}
	return 0
}

// CloseSubsessionPanelsOnUI 须在 UI 主线程调用：清理已停用协作插件在主窗与弹出窗中残留的原生面板标签页。
func (h *Host) CloseSubsessionPanelsOnUI(pluginID string) {
	if h == nil {
		return
	}
	kind := state.PanelTabKind(map[string]string{
		collabsubagents.PluginID: prefs.CanonicalPanelKindSubagents,
		collabsidechat.PluginID:  prefs.CanonicalPanelKindSideChat,
	}[strings.TrimSpace(pluginID)])
	if kind == "" {
		return
	}
	if h.deps.Panels.MainTabIDsByKind != nil && h.deps.Panels.ForceCloseMainTab != nil {
		for _, id := range h.deps.Panels.MainTabIDsByKind(kind) {
			h.deps.Panels.ForceCloseMainTab(id)
		}
	}
	if h.deps.Panels.PopoutTabRefs != nil && h.deps.Panels.CloseTab != nil {
		for _, ref := range h.deps.Panels.PopoutTabRefs() {
			if ref.Kind == string(kind) {
				h.deps.Panels.CloseTab(ref.ID, true)
			}
		}
	}
	if h.app != nil {
		h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainPlugins)
	}
}

func parsePayloadBool(payload map[string]any, keys ...string) bool {
	return slices.ContainsFunc(keys, func(k string) bool { return payload[k] == true })
}
