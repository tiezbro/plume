// mount_rpc.go 实现 MultiInstance 单行顶层多标签的挂载参数解析、1:1 子会话绑定与 child_session.state 快照 RPC。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type panelMountArgs struct {
	ParentSessionID string
	SideSessionID   string
	BindingTabID    string
	TabKeyToken     string
	PanelTabID      int
}

func parseSideChatTabKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, prefix := range []string{
		"ext:" + PluginID + ":" + PanelSlotID + ":",
		PanelSlotID + ":",
	} {
		if suffix, ok := strings.CutPrefix(trimmed, prefix); ok {
			return strings.TrimSpace(suffix)
		}
	}
	if strings.HasPrefix(trimmed, "ext:") {
		if idx := strings.LastIndex(trimmed, ":"); idx >= 0 && idx+1 < len(trimmed) {
			suffix := strings.TrimSpace(trimmed[idx+1:])
			if suffix != "" {
				if _, err := strconv.Atoi(suffix); err != nil {
					return suffix
				}
			}
		}
	}
	return ""
}

func parsePanelMountArgs(surfaceID string, raw json.RawMessage) panelMountArgs {
	out := panelMountArgs{
		PanelTabID: parseTrailingTabID(surfaceID),
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out
	}
	var env struct {
		ParentSessionID string          `json:"parentSessionId,omitempty"`
		ParentID        string          `json:"parentId,omitempty"`
		SideSessionID   string          `json:"sideSessionId,omitempty"`
		SideID          string          `json:"sideId,omitempty"`
		SessionID       string          `json:"sessionId,omitempty"`
		TabKey          string          `json:"tabKey,omitempty"`
		Key             string          `json:"key,omitempty"`
		TabID           json.RawMessage `json:"tabId,omitempty"`
		PanelTabID      int             `json:"panelTabId,omitempty"`
	}
	if json.Unmarshal(trimmed, &env) != nil {
		return out
	}
	out.ParentSessionID = firstNonEmpty(env.ParentSessionID, env.ParentID)
	out.SideSessionID = firstNonEmpty(env.SideSessionID, env.SideID)
	out.TabKeyToken = parseSideChatTabKey(firstNonEmpty(env.TabKey, env.Key))
	if out.SideSessionID == "" && out.ParentSessionID != "" && strings.TrimSpace(env.SessionID) != "" && strings.TrimSpace(env.SessionID) != out.ParentSessionID {
		out.SideSessionID = strings.TrimSpace(env.SessionID)
	}
	if env.PanelTabID > 0 {
		out.PanelTabID = env.PanelTabID
	}
	if tidStr, tidNum := decodeFlexibleTabID(env.TabID); tidStr != "" {
		out.BindingTabID = tidStr
	} else if tidNum > 0 && out.PanelTabID == 0 {
		out.PanelTabID = tidNum
	}
	return out
}

func parseTrailingTabID(surfaceID string) int {
	trimmed := strings.TrimSpace(surfaceID)
	idx := strings.LastIndex(trimmed, ":")
	if idx < 0 || idx+1 >= len(trimmed) {
		return 0
	}
	n, err := strconv.Atoi(trimmed[idx+1:])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func decodeFlexibleTabID(raw json.RawMessage) (strID string, numID int) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", 0
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		s = strings.TrimSpace(s)
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return "", n
		}
		return s, 0
	}
	var n int
	if json.Unmarshal(trimmed, &n) == nil && n > 0 {
		return "", n
	}
	return "", 0
}

func (s *sideChatService) bindMountedPanelLocked(
	surfID, slotID, parentID, reqSideID, reqTabID, reqTabKeyToken string,
	panelTabID int,
	mountSeq uint64,
) (mountedPanelState, bool) {
	prev, existed := s.mountedPanels[surfID]
	if existed && mountSeq > 0 && prev.MountSeq > 0 && mountSeq < prev.MountSeq {
		return mountedPanelState{}, false
	}

	var chosen tabBinding
	hasChosen := false

	// 1. 显式指定 tabId / sideSessionId / tabKey 时优先绑定该单一侧聊子会话。
	if reqTabID != "" {
		if ent, ok := s.bindings.get(reqTabID); ok && (parentID == "" || ent.ParentID == parentID) {
			chosen, hasChosen = ent, true
		}
	}
	if !hasChosen && reqSideID != "" {
		if ent, ok := s.bindings.tabForSide(reqSideID); ok && (parentID == "" || ent.ParentID == parentID) {
			chosen, hasChosen = ent, true
		}
	}
	if !hasChosen && reqTabKeyToken != "" {
		if ent, ok := s.bindings.get(reqTabKeyToken); ok && (parentID == "" || ent.ParentID == parentID) {
			chosen, hasChosen = ent, true
		} else if ent, ok := s.bindings.tabForSide(reqTabKeyToken); ok && (parentID == "" || ent.ParentID == parentID) {
			chosen, hasChosen = ent, true
		}
	}

	// 2. 同表面重挂（如隐藏后重新展开）保持原有 1:1 绑定。
	if !hasChosen && existed && prev.ParentSessionID == parentID {
		if prev.BindingTabID != "" {
			if ent, ok := s.bindings.get(prev.BindingTabID); ok && ent.ParentID == parentID {
				chosen, hasChosen = ent, true
			}
		}
		if !hasChosen && prev.SideSessionID != "" {
			if ent, ok := s.bindings.tabForSide(prev.SideSessionID); ok && ent.ParentID == parentID {
				chosen, hasChosen = ent, true
			}
		}
	}

	// 3. 新顶层面板实例认领尚未被其他顶层实例占用的侧聊标签（优先当前活跃标签，保证 1:1 隔离）。
	if !hasChosen && parentID != "" {
		claimedTabs := make(map[string]bool, len(s.mountedPanels))
		claimedSides := make(map[string]bool, len(s.mountedPanels))
		for otherSurf, other := range s.mountedPanels {
			if otherSurf == surfID {
				continue
			}
			if other.BindingTabID != "" {
				claimedTabs[other.BindingTabID] = true
			}
			if other.SideSessionID != "" {
				claimedSides[other.SideSessionID] = true
			}
		}
		isFree := func(ent tabBinding) bool {
			return !claimedTabs[ent.TabID] && (ent.SideID == "" || !claimedSides[ent.SideID])
		}
		if active, ok := s.bindings.activeTab(parentID); ok && isFree(active) {
			chosen, hasChosen = active, true
		} else {
			for _, ent := range s.bindings.tabsForParent(parentID) {
				if isFree(ent) {
					chosen, hasChosen = ent, true
					break
				}
			}
		}
	}

	panel := mountedPanelState{
		SurfaceID:       surfID,
		SlotID:          slotID,
		ParentSessionID: parentID,
		PanelTabID:      panelTabID,
		MountSeq:        mountSeq,
	}
	if existed {
		panel.LastTitle = prev.LastTitle
		panel.HasSyncedTitle = prev.HasSyncedTitle
		panel.LastUnread = prev.LastUnread
		panel.HasSyncedUnread = prev.HasSyncedUnread
	}
	if hasChosen {
		panel.ParentSessionID = firstNonEmpty(chosen.ParentID, parentID)
		panel.BindingTabID = chosen.TabID
		panel.SideSessionID = chosen.SideID
		s.bindings.setActiveTab(panel.ParentSessionID, chosen.TabID)
		if chosen.SideID != "" {
			s.sideSurfaceBySide[chosen.SideID] = surfID
		}
	}
	if panel.ParentSessionID != "" {
		s.activeParentID = panel.ParentSessionID
	}
	s.mountedPanels[surfID] = panel
	return panel, true
}

// ensureMountedPanelBinding 在锁外为尚未绑定子会话的顶层侧聊标签恢复 tabKey 对应子会话或自动创建 1:1 新子会话。
func (s *sideChatService) ensureMountedPanelBinding(
	ctx context.Context,
	host *pluginsdk.Host,
	panel mountedPanelState,
	reqSideID, reqTabID, tabKeyToken, fallbackSessionID string,
) mountedPanelState {
	if panel.SideSessionID != "" || panel.ParentSessionID == "" || host == nil {
		return panel
	}
	var (
		created tabBinding
		err     error
	)
	switch {
	case reqSideID != "":
		created, _, err = s.restoreOrSelectSideTab(ctx, host, panel.ParentSessionID, reqSideID, reqTabID, fallbackSessionID)
	case tabKeyToken != "":
		if meta, mErr := fetchSessionMeta(ctx, host, tabKeyToken); mErr == nil && meta.isSideChatChild(s.ownerID()) {
			created, _, err = s.restoreOrSelectSideTab(ctx, host, panel.ParentSessionID, tabKeyToken, reqTabID, fallbackSessionID)
		} else {
			created, err = s.activateOrCreateTab(ctx, host, activateTabOpts{
				parentID:   panel.ParentSessionID,
				allowReuse: false,
			})
		}
	default:
		created, err = s.activateOrCreateTab(ctx, host, activateTabOpts{
			parentID:   panel.ParentSessionID,
			allowReuse: false,
		})
	}
	if err != nil || (created.SideID == "" && created.TabID == "") {
		return panel
	}
	s.mu.Lock()
	if cur, ok := s.mountedPanels[panel.SurfaceID]; ok &&
		(panel.MountSeq == 0 || cur.MountSeq == panel.MountSeq) &&
		cur.SideSessionID == "" {
		cur.ParentSessionID = firstNonEmpty(created.ParentID, cur.ParentSessionID)
		cur.BindingTabID = created.TabID
		cur.SideSessionID = created.SideID
		s.mountedPanels[panel.SurfaceID] = cur
		if created.SideID != "" {
			s.sideSurfaceBySide[created.SideID] = panel.SurfaceID
		}
		panel = cur
	}
	s.mu.Unlock()
	return panel
}

func (s *sideChatService) handleChildSessionStateRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SurfaceID       string          `json:"surfaceId,omitempty"`
		SessionID       string          `json:"sessionId,omitempty"`
		ParentSessionID string          `json:"parentSessionId,omitempty"`
		ParentID        string          `json:"parentId,omitempty"`
		SideSessionID   string          `json:"sideSessionId,omitempty"`
		SideID          string          `json:"sideId,omitempty"`
		TabKey          string          `json:"tabKey,omitempty"`
		TabID           json.RawMessage `json:"tabId,omitempty"`
		PanelTabID      int             `json:"panelTabId,omitempty"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid child_session.state args")
		}
	}

	surfID := firstNonEmpty(args.SurfaceID, req.SurfaceID)
	bindingTabID, numTabID := decodeFlexibleTabID(args.TabID)
	tabKeyToken := parseSideChatTabKey(args.TabKey)
	panelTabID := args.PanelTabID
	if panelTabID == 0 {
		panelTabID = numTabID
	}
	if panelTabID == 0 {
		panelTabID = parseTrailingTabID(surfID)
	}

	s.mu.Lock()
	panel, mounted := s.mountedPanels[surfID]
	s.mu.Unlock()

	if mounted {
		if panel.PanelTabID == 0 && panelTabID > 0 {
			s.mu.Lock()
			if cur, ok := s.mountedPanels[surfID]; ok {
				cur.PanelTabID = panelTabID
				s.mountedPanels[surfID] = cur
				panel = cur
			}
			s.mu.Unlock()
		}
		if panel.SideSessionID == "" {
			parentID := firstNonEmpty(panel.ParentSessionID, args.ParentSessionID, args.ParentID)
			if parentID == "" {
				parentID = s.resolveTopParentID(ctx, host, firstNonEmpty(args.SessionID, req.SessionID))
			}
			if parentID != "" {
				s.mu.Lock()
				if cur, ok := s.mountedPanels[surfID]; ok && cur.ParentSessionID == "" {
					cur.ParentSessionID = parentID
					s.mountedPanels[surfID] = cur
					panel = cur
				}
				s.mu.Unlock()
				panel = s.ensureMountedPanelBinding(ctx, host, panel, firstNonEmpty(args.SideSessionID, args.SideID), bindingTabID, tabKeyToken, req.SessionID)
			}
		}
		if panel.SideSessionID != "" {
			s.mu.Lock()
			delete(s.bindings.unreadBySide, panel.SideSessionID)
			s.sideSurfaceBySide[panel.SideSessionID] = panel.SurfaceID
			if panel.BindingTabID != "" {
				s.bindings.setActiveTab(panel.ParentSessionID, panel.BindingTabID)
			}
			s.mu.Unlock()
		}
		env, title, unread := s.buildPanelEnvelope(s.currentLocale(host), panel, true)
		s.syncPanelHostMeta(ctx, host, panel.SurfaceID, title, unread)
		return encodeRPCJSON(env)
	}

	parentID := firstNonEmpty(args.ParentSessionID, args.ParentID)
	sideID := firstNonEmpty(args.SideSessionID, args.SideID)
	if parentID == "" {
		parentID = s.resolveTopParentID(ctx, host, firstNonEmpty(args.SessionID, req.SessionID))
	}

	virtualPanel := mountedPanelState{
		SurfaceID:       firstNonEmpty(surfID, PanelSlotID),
		SlotID:          PanelSlotID,
		ParentSessionID: parentID,
		PanelTabID:      panelTabID,
	}
	s.mu.Lock()
	var bound tabBinding
	var hasBound bool
	if bindingTabID != "" {
		bound, hasBound = s.bindings.get(bindingTabID)
	}
	if !hasBound && sideID != "" {
		bound, hasBound = s.bindings.tabForSide(sideID)
	}
	if !hasBound && tabKeyToken != "" {
		if ent, ok := s.bindings.get(tabKeyToken); ok {
			bound, hasBound = ent, true
		} else if ent, ok := s.bindings.tabForSide(tabKeyToken); ok {
			bound, hasBound = ent, true
		}
	}
	if !hasBound && parentID != "" {
		bound, hasBound = s.bindings.activeTab(parentID)
	}
	if hasBound {
		virtualPanel.ParentSessionID = firstNonEmpty(bound.ParentID, parentID)
		virtualPanel.BindingTabID = bound.TabID
		virtualPanel.SideSessionID = bound.SideID
	}
	s.mu.Unlock()

	env, _, _ := s.buildPanelEnvelope(s.currentLocale(host), virtualPanel, false)
	return encodeRPCJSON(env)
}
