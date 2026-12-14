// tabs.go 实现侧聊多标签生命周期与 1:1 顶层面板绑定管理：sidechat.open_session 恢复或切换标签、
// 新建/切页/关页与二次确认决策、子会话启动及消息存在性检查。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type activateTabOpts struct {
	parentID      string
	allowReuse    bool
	preferActive  bool
	initialPrompt string
}

type closeDecision int

const (
	closeDecisionConfirm closeDecision = iota
	closeDecisionDontAsk
	closeDecisionCancel
)

// bindTabToMountedPanel 将新建或激活的侧聊子会话 1:1 绑定到匹配的已挂载顶层面板实例。
// 当 allowRebind 为 false 时，绝不覆盖已绑定其他子会话的顶层标签，以保持单行多标签严格 1:1 隔离。
func (s *sideChatService) bindTabToMountedPanel(preferredSurfaceID string, tab tabBinding, allowRebind bool) {
	if tab.TabID == "" && tab.SideID == "" {
		return
	}
	pref := strings.TrimSpace(preferredSurfaceID)

	s.mu.Lock()
	defer s.mu.Unlock()

	// 若已有顶层面板实例绑定到该子会话，直接沿用并同步其 TabID/ParentID，绝不在两张顶层标签间重复绑定。
	for surfID, p := range s.mountedPanels {
		if (tab.SideID != "" && p.SideSessionID == tab.SideID) || (tab.TabID != "" && p.BindingTabID == tab.TabID) {
			p.ParentSessionID = firstNonEmpty(tab.ParentID, p.ParentSessionID)
			p.BindingTabID = tab.TabID
			p.SideSessionID = tab.SideID
			s.mountedPanels[surfID] = p
			return
		}
	}

	if pref != "" {
		if p, ok := s.mountedPanels[pref]; ok {
			if p.SideSessionID == "" || (allowRebind && (p.ParentSessionID == "" || p.ParentSessionID == tab.ParentID)) {
				p.ParentSessionID = firstNonEmpty(tab.ParentID, p.ParentSessionID)
				p.BindingTabID = tab.TabID
				p.SideSessionID = tab.SideID
				s.mountedPanels[pref] = p
				return
			}
		}
	}

	// 优先认领同父会话下的空态未绑定面板，按 SurfaceID 排序保证结果确定。
	keys := make([]string, 0, len(s.mountedPanels))
	for surfID, p := range s.mountedPanels {
		if p.SideSessionID == "" && (p.ParentSessionID == "" || p.ParentSessionID == tab.ParentID) {
			keys = append(keys, surfID)
		}
	}
	slices.Sort(keys)
	if len(keys) > 0 {
		surfID := keys[0]
		p := s.mountedPanels[surfID]
		p.ParentSessionID = firstNonEmpty(tab.ParentID, p.ParentSessionID)
		p.BindingTabID = tab.TabID
		p.SideSessionID = tab.SideID
		s.mountedPanels[surfID] = p
	}
}

func (s *sideChatService) handleOpenSessionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		ParentSessionID string `json:"parentSessionId"`
		ParentID        string `json:"parentId"`
		SideSessionID   string `json:"sideSessionId"`
		SideID          string `json:"sideId"`
		SessionID       string `json:"sessionId"`
		TabID           string `json:"tabId"`
		GestureToken    string `json:"gestureToken"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sidechat.open_session args")
		}
	}

	parentID := firstNonEmpty(args.ParentSessionID, args.ParentID)
	sideID := firstNonEmpty(args.SideSessionID, args.SideID)
	argSID := strings.TrimSpace(args.SessionID)
	if sideID == "" && parentID != "" && argSID != "" && argSID != parentID {
		sideID = argSID
	}
	if sideID == "" && args.TabID == "" && argSID != "" {
		s.mu.Lock()
		_, isSide := s.bindings.tabForSide(argSID)
		s.mu.Unlock()
		if isSide {
			sideID = argSID
		} else if meta, err := fetchSessionMeta(ctx, host, argSID); err == nil && meta.resolvedParentID() != "" {
			sideID = argSID
			if parentID == "" {
				parentID = meta.resolvedParentID()
			}
		} else if parentID == "" {
			parentID = argSID
		}
	}

	tab, resolvedParent, err := s.restoreOrSelectSideTab(ctx, host, parentID, sideID, strings.TrimSpace(args.TabID), req.SessionID)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	s.bindTabToMountedPanel(req.SurfaceID, tab, true)
	_ = s.publishPanelsForParent(ctx, host, resolvedParent)
	_ = s.publishStartPaneForParent(ctx, host, resolvedParent)
	if tok := strings.TrimSpace(args.GestureToken); tok != "" && host != nil {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:         uischema.HostActionOpenPanel,
			Target:       PanelSlotID,
			Payload:      map[string]any{"parentSessionId": resolvedParent, "sessionId": tab.SideID, "tabId": tab.TabID},
			GestureToken: tok,
		})
	}

	return encodeRPCJSON(map[string]any{
		"ok":              true,
		"parentSessionId": resolvedParent,
		"tabId":           tab.TabID,
		"sessionId":       tab.SideID,
		"title":           tab.Title,
	})
}

func (s *sideChatService) restoreOrSelectSideTab(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, sideID, tabID, fallbackSessionID string,
) (tabBinding, string, error) {
	if tabID != "" {
		s.mu.Lock()
		ent, ok := s.bindings.setActiveTab(parentID, tabID)
		s.mu.Unlock()
		if ok {
			_ = s.persistBindings(ctx, host)
			return ent, ent.ParentID, nil
		}
	}

	if sideID != "" {
		s.mu.Lock()
		if ent, ok := s.bindings.tabForSide(sideID); ok {
			s.bindings.setActiveTab(ent.ParentID, ent.TabID)
			s.mu.Unlock()
			_ = s.persistBindings(ctx, host)
			return ent, ent.ParentID, nil
		}
		s.mu.Unlock()

		// 恢复尚未登记在本地 bindings 中的既有侧聊子会话标签。
		meta, mErr := fetchSessionMeta(ctx, host, sideID)
		pid := firstNonEmpty(parentID, meta.resolvedParentID(), fallbackSessionID)
		if mErr == nil && meta.resolvedParentID() != "" {
			pid = meta.resolvedParentID()
		}
		if pid == "" {
			return tabBinding{}, "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "sidechat.open_session requires parentSessionId or bound sideSessionId")
		}
		now := time.Now().UnixMilli()
		s.mu.Lock()
		tid := s.bindings.nextTabID(pid)
		ent := tabBinding{
			TabID:     tid,
			ParentID:  pid,
			SideID:    sideID,
			Title:     firstNonEmpty(meta.Title, textsForLocale(s.locale).defaultTabTitle(len(s.bindings.tabsForParent(pid))+1)),
			CreatedAt: now,
			UpdatedAt: now,
		}
		s.bindings.bind(ent)
		s.bindings.setActiveTab(pid, tid)
		s.activeParentID = pid
		s.mu.Unlock()
		_ = s.persistBindings(ctx, host)
		return ent, pid, nil
	}

	pid := s.resolveTopParentID(ctx, host, firstNonEmpty(parentID, fallbackSessionID))
	if pid == "" {
		return tabBinding{}, "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "sidechat.open_session requires parentSessionId or sideSessionId")
	}
	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:     pid,
		allowReuse:   true,
		preferActive: true,
	})
	return tab, pid, err
}

func (s *sideChatService) execNewTabAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	if parentID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "new side-chat tab requires parentSessionId")
	}
	tab, err := s.activateOrCreateTab(ctx, host, activateTabOpts{
		parentID:   parentID,
		allowReuse: false,
	})
	if err != nil {
		return nil, err
	}
	s.bindTabToMountedPanel(inv.surfaceID, tab, false)
	_ = s.publishPanelsForParent(ctx, host, parentID)
	_ = s.publishStartPaneForParent(ctx, host, parentID)
	return map[string]any{"ok": true, "parentSessionId": parentID, "tabId": tab.TabID, "sessionId": tab.SideID}, nil
}

func (s *sideChatService) execSelectTabAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	tabID, _, _ := readStringValue(inv.values, "tabId", "id")
	sideID, _, _ := readStringValue(inv.values, "sessionId", "sideSessionId")
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)

	var picked tabBinding
	var ok bool
	s.mu.Lock()
	if tabID != "" {
		picked, ok = s.bindings.setActiveTab(parentID, tabID)
	} else if sideID != "" {
		if ent, found := s.bindings.tabForSide(sideID); found {
			picked, ok = s.bindings.setActiveTab(ent.ParentID, ent.TabID)
		}
	}
	if ok {
		delete(s.pendingClose, picked.ParentID)
	}
	s.mu.Unlock()
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "side-chat tab not found")
	}
	_ = s.persistBindings(ctx, host)
	_ = s.publishPanelsForParent(ctx, host, picked.ParentID)
	_ = s.publishStartPaneForParent(ctx, host, picked.ParentID)
	return map[string]any{"ok": true, "parentSessionId": picked.ParentID, "tabId": picked.TabID, "sessionId": picked.SideID}, nil
}

func (s *sideChatService) execCloseTabAction(ctx context.Context, inv uiInvocation, host *pluginsdk.Host) (any, error) {
	tabID, _, _ := readStringValue(inv.values, "tabId", "id")
	sideID, _, _ := readStringValue(inv.values, "sessionId", "sideSessionId")
	confirmed, _, _ := readBoolValue(inv.values, "confirmed", "force")
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)

	s.mu.Lock()
	var target tabBinding
	found := false
	if tabID != "" {
		target, found = s.bindings.get(tabID)
	} else if sideID != "" {
		target, found = s.bindings.tabForSide(sideID)
	} else if p, mounted := s.mountedPanels[inv.surfaceID]; mounted && (p.BindingTabID != "" || p.SideSessionID != "") {
		if p.BindingTabID != "" {
			target, found = s.bindings.get(p.BindingTabID)
		}
		if !found && p.SideSessionID != "" {
			target, found = s.bindings.tabForSide(p.SideSessionID)
		}
	} else if pid := firstNonEmpty(parentID, s.activeParentID); pid != "" {
		target, found = s.bindings.activeTab(pid)
	}
	confirmNeeded := s.settings.ConfirmCloseEnabled()
	s.mu.Unlock()

	if !found {
		return map[string]any{"ok": true, "closed": false}, nil
	}
	if confirmNeeded && !confirmed && s.sideSessionHasMessages(ctx, host, target.SideID) {
		s.mu.Lock()
		s.pendingClose[target.ParentID] = &pendingClosePrompt{
			ParentID: target.ParentID,
			TabID:    target.TabID,
			SideID:   target.SideID,
			Title:    target.Title,
		}
		s.mu.Unlock()
		_ = s.publishPanelsForParent(ctx, host, target.ParentID)
		return map[string]any{"ok": true, "closed": false, "needsConfirm": true, "tabId": target.TabID, "sessionId": target.SideID}, nil
	}
	return s.finalizeCloseTab(ctx, host, target.TabID)
}

func (s *sideChatService) execPendingCloseDecision(
	ctx context.Context,
	inv uiInvocation,
	host *pluginsdk.Host,
	decision closeDecision,
) (any, error) {
	parentID := s.resolveTopParentID(ctx, host, inv.sessionID)
	s.mu.Lock()
	prompt := s.pendingClose[parentID]
	delete(s.pendingClose, parentID)
	if decision == closeDecisionDontAsk {
		f := false
		s.settings.ConfirmCloseTab = &f
	}
	s.mu.Unlock()

	if decision == closeDecisionDontAsk {
		_ = s.persistSettings(ctx, host)
		s.publishSettingsEvent(ctx, host)
	}
	if decision == closeDecisionCancel || prompt == nil {
		_ = s.publishPanelsForParent(ctx, host, parentID)
		return map[string]any{"ok": true, "closed": false}, nil
	}
	return s.finalizeCloseTab(ctx, host, prompt.TabID)
}

func (s *sideChatService) finalizeCloseTab(ctx context.Context, host *pluginsdk.Host, tabID string) (any, error) {
	s.mu.Lock()
	removed, ok := s.bindings.closeTab(tabID)
	if ok {
		delete(s.pendingClose, removed.ParentID)
		if removed.SideID != "" {
			delete(s.marks, removed.SideID)
			s.changes.forgetSession(removed.SideID)
		}
		for surfID, p := range s.mountedPanels {
			if p.BindingTabID == removed.TabID || (removed.SideID != "" && p.SideSessionID == removed.SideID) {
				p.BindingTabID = ""
				p.SideSessionID = ""
				s.mountedPanels[surfID] = p
			}
		}
	}
	s.mu.Unlock()
	if !ok {
		return map[string]any{"ok": true, "closed": false}, nil
	}

	_ = s.persistBindings(ctx, host)
	_ = s.persistMarks(ctx, host)
	if removed.SideID != "" {
		_ = deleteSessionTree(ctx, host, removed.SideID)
	}
	_ = s.publishPanelsForParent(ctx, host, removed.ParentID)
	_ = s.publishStartPaneForParent(ctx, host, removed.ParentID)
	return map[string]any{
		"ok":              true,
		"closed":          true,
		"parentSessionId": removed.ParentID,
		"tabId":           removed.TabID,
		"sessionId":       removed.SideID,
	}, nil
}

func (s *sideChatService) activateOrCreateTab(ctx context.Context, host *pluginsdk.Host, opts activateTabOpts) (tabBinding, error) {
	pid := strings.TrimSpace(opts.parentID)
	if pid == "" {
		return tabBinding{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "parentSessionId is required")
	}
	if opts.allowReuse {
		s.mu.Lock()
		var picked tabBinding
		var found bool
		if opts.preferActive {
			picked, found = s.bindings.activeTab(pid)
		} else {
			if tabs := s.bindings.tabsForParent(pid); len(tabs) > 0 {
				picked, found = tabs[0], true
			}
		}
		if found {
			s.bindings.setActiveTab(pid, picked.TabID)
			s.activeParentID = pid
		}
		s.mu.Unlock()
		if found {
			_ = s.persistBindings(ctx, host)
			return picked, nil
		}
	}

	if host == nil {
		return tabBinding{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	parentMeta, _ := fetchSessionMeta(ctx, host, pid)
	s.mu.Lock()
	defaultModel := strings.TrimSpace(s.settings.DefaultModelID)
	tabNum := len(s.bindings.tabsForParent(pid)) + 1
	loc := s.locale
	s.mu.Unlock()

	model := defaultModel
	if model == "" {
		model = strings.TrimSpace(parentMeta.Model)
	}
	title := textsForLocale(loc).defaultTabTitle(tabNum)
	launchReq := pluginapi.SubsessionLaunchRequest{
		ParentSessionID: pid,
		ProjectID:       parentMeta.ProjectID,
		CWD:             parentMeta.CWD,
		Owner:           s.ownerID(),
		Kind:            "sidechat",
		Title:           title,
		Model:           model,
		ThinkingEffort:  parentMeta.ThinkingEffort,
	}
	if p := strings.TrimSpace(opts.initialPrompt); p != "" {
		launchReq.Prompt = p
		launchReq.StartTurn = true
	}

	launchResp, err := host.Subsessions().Launch(ctx, launchReq)
	if err != nil {
		return tabBinding{}, err
	}
	sideID := strings.TrimSpace(launchResp.SessionID)
	if sideID == "" {
		return tabBinding{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "sessions.subsession launch returned empty sessionId")
	}

	now := time.Now().UnixMilli()
	s.mu.Lock()
	tid := s.bindings.nextTabID(pid)
	ent := tabBinding{
		TabID:     tid,
		ParentID:  pid,
		SideID:    sideID,
		Title:     firstNonEmpty(launchResp.Title, title),
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.bindings.bind(ent)
	s.bindings.setActiveTab(pid, tid)
	s.activeParentID = pid
	s.mu.Unlock()

	_ = s.persistBindings(ctx, host)
	return ent, nil
}

func (s *sideChatService) sideSessionHasMessages(ctx context.Context, host *pluginsdk.Host, sideID string) bool {
	sid := strings.TrimSpace(sideID)
	if sid == "" || host == nil {
		return false
	}
	if meta, err := fetchSessionMeta(ctx, host, sid); err == nil && meta.MessageCount > 0 {
		return true
	}
	if msgs, err := fetchSessionMessages(ctx, host, sid); err == nil && len(msgs) > 0 {
		return true
	}
	return false
}
