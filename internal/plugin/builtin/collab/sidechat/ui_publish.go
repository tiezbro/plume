// ui_publish.go 构建并发布单实例侧聊 child_session.state 快照、宿主顶层标签动态标题/未读同步、
// dispatch_task 业务卡片 card.updated 事件、设置变更 settings.updated 事件与 start_pane_item 摘要。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// DispatchCardAction 描述 dispatch_task 确认卡可供用户触发的动作按钮（排队/插话/立即发送/忽略）。
type DispatchCardAction struct {
	ID        string         `json:"id"`
	Label     string         `json:"label"`
	Tone      string         `json:"tone,omitempty"`
	RPCMethod string         `json:"rpcMethod,omitempty"`
	RPCArgs   map[string]any `json:"rpcArgs,omitempty"`
}

// DispatchCardDetails 序列化写入 dispatch_task 的 ToolResult.Details 与 card.updated 实时业务载荷。
type DispatchCardDetails struct {
	Mode            string               `json:"mode"`
	CallID          string               `json:"callId,omitempty"`
	TaskID          string               `json:"taskId"`
	QueueItemID     string               `json:"queueItemId,omitempty"`
	ParentID        string               `json:"parentId"`
	ChildID         string               `json:"childId"`
	Title           string               `json:"title"`
	Instruction     string               `json:"instruction"`
	Status          string               `json:"status"`
	Destination     string               `json:"destination,omitempty"`
	TargetSessionID string               `json:"targetSessionId,omitempty"`
	TargetTitle     string               `json:"targetTitle,omitempty"`
	ErrorText       string               `json:"errorText,omitempty"`
	Actions         []DispatchCardAction `json:"actions,omitempty"`
}

// panelViewStateEnvelope 封装单实例侧聊快照与实例路由信封，供宿主按顶层标签 1:1 过滤消费。
type panelViewStateEnvelope struct {
	pluginapi.ChildSessionViewState
	SurfaceID  string `json:"surfaceId,omitempty"`
	PanelTabID int    `json:"panelTabId,omitempty"`
}

func buildDispatchCardDetails(locale string, rec dispatchRecord) DispatchCardDetails {
	txt := textsForLocale(locale)
	det := DispatchCardDetails{
		Mode:            rec.Mode,
		CallID:          rec.CallID,
		TaskID:          rec.TaskID,
		QueueItemID:     rec.QueueItemID,
		ParentID:        rec.ParentID,
		ChildID:         rec.ChildID,
		Title:           rec.Title,
		Instruction:     rec.Instruction,
		Status:          rec.Status,
		Destination:     rec.Destination,
		TargetSessionID: rec.TargetSessionID,
		TargetTitle:     rec.TargetTitle,
		ErrorText:       rec.ErrorText,
	}

	if rec.Status == "pending" {
		makeArgs := func(act string) map[string]any {
			return map[string]any{
				"action":          act,
				"callId":          rec.CallID,
				"taskId":          rec.TaskID,
				"parentSessionId": rec.ParentID,
				"childSessionId":  rec.ChildID,
			}
		}
		det.Actions = []DispatchCardAction{
			{ID: "enqueue", Label: txt.dispatchActionQueue, Tone: "primary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("enqueue")},
			{ID: "steer", Label: txt.dispatchActionSteer, Tone: "secondary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("steer")},
			{ID: "send", Label: txt.dispatchActionSend, Tone: "secondary", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("send")},
			{ID: "dismiss", Label: txt.dispatchActionDrop, Tone: "ghost", RPCMethod: rpcMethodDispatchAction, RPCArgs: makeArgs("dismiss")},
		}
	}
	return det
}

// --- Single-Session ChildSessionViewState Builder & Publisher ---

func (s *sideChatService) buildPanelEnvelope(
	locale string,
	panel mountedPanelState,
) (env panelViewStateEnvelope, hostTitle string, hostUnread bool) {
	txt := textsForLocale(locale)

	s.mu.Lock()
	var bound tabBinding
	hasBound := false
	if panel.BindingTabID != "" {
		bound, hasBound = s.bindings.get(panel.BindingTabID)
	}
	if !hasBound && panel.SideSessionID != "" {
		bound, hasBound = s.bindings.tabForSide(panel.SideSessionID)
	}
	parentID := firstNonEmpty(bound.ParentID, panel.ParentSessionID)
	pending := s.pendingClose[parentID]
	if hasBound && bound.SideID != "" {
		hostUnread = s.bindings.unreadBySide[bound.SideID]
	}
	s.mu.Unlock()

	var topBanners []pluginapi.ChildSessionBanner
	if pending != nil && (!hasBound || pending.TabID == bound.TabID || (bound.SideID != "" && pending.SideID == bound.SideID)) {
		topBanners = append(topBanners, pluginapi.ChildSessionBanner{
			ID:    "close-confirm-" + pending.TabID,
			Tone:  "warning",
			Icon:  "circle-alert",
			Title: txt.closeConfirmTitle,
			Text:  txt.closeConfirmDetail,
			Actions: []pluginapi.ChildSessionAction{
				{ID: actionTabCloseConfirm, Label: txt.closeConfirmButton, Tone: "danger"},
				{ID: actionTabCloseDontAsk, Label: txt.closeDontAskButton, Tone: "secondary"},
				{ID: actionTabCloseCancel, Label: txt.cancelLabel, Tone: "ghost"},
			},
		})
	}

	var sideID, tabID string
	var aboveBanners []pluginapi.ChildSessionBanner
	hostTitle = txt.panelTitle
	if hasBound {
		sideID = bound.SideID
		tabID = bound.TabID
		hostTitle = firstNonEmpty(bound.Title, txt.panelTitle)
		if sideID != "" {
			aboveBanners = s.buildDispatchBanners(txt, sideID)
		}
	}

	state := pluginapi.ChildSessionViewState{
		Mode:                 pluginapi.ChildSessionModeSingle,
		PaneID:               firstNonEmpty(panel.SurfaceID, tabID, PanelSlotID),
		ParentSessionID:      parentID,
		SessionID:            sideID,
		Title:                hostTitle,
		Subtitle:             txt.panelSubtitle,
		Icon:                 "messages-square",
		Origin:               pluginapi.CollabTaskOriginSideChat,
		Placeholder:          txt.composerPlaceholder,
		ClaimApprovals:       true,
		ClaimOwner:           s.ownerID(),
		ActiveTabID:          tabID,
		AddTabActionID:       actionTabNew,
		CloseTabActionID:     actionTabClose,
		TopBanners:           topBanners,
		AboveComposerBanners: aboveBanners,
		EmptyTitle:           txt.panelTitle,
		EmptyDescription:     txt.emptySubtitle,
		UpdatedAtUnixMs:      time.Now().UnixMilli(),
	}
	env = panelViewStateEnvelope{
		ChildSessionViewState: state,
		SurfaceID:             panel.SurfaceID,
		PanelTabID:            panel.PanelTabID,
	}
	return env, hostTitle, hostUnread
}

func (s *sideChatService) buildDispatchBanners(txt sideTexts, sideID string) []pluginapi.ChildSessionBanner {
	recs := s.visibleDispatchesForChild(sideID)
	if len(recs) == 0 {
		return nil
	}
	banners := make([]pluginapi.ChildSessionBanner, 0, len(recs))
	for _, rec := range recs {
		stLabel, tone := txt.dispatchStatusLabel(rec.Status)
		text := stLabel
		if errStr := strings.TrimSpace(rec.ErrorText); errStr != "" {
			text = text + ": " + errStr
		}
		var actions []pluginapi.ChildSessionAction
		switch rec.Status {
		case "queued":
			actions = []pluginapi.ChildSessionAction{
				{ID: actionDispatchPrefix + "run_now:" + rec.TaskID, Label: txt.bannerRunNow, Tone: "primary"},
				{ID: actionDispatchPrefix + "withdraw:" + rec.TaskID, Label: txt.bannerWithdraw, Tone: "secondary"},
				{ID: actionDispatchPrefix + "cancel:" + rec.TaskID, Label: txt.bannerCancel, Tone: "ghost"},
			}
		case "failed", "stopped":
			actions = []pluginapi.ChildSessionAction{
				{ID: actionDispatchPrefix + "retry:" + rec.TaskID, Label: txt.bannerRetry, Tone: "secondary"},
				{ID: actionDispatchPrefix + "dismiss:" + rec.TaskID, Label: txt.bannerDismiss, Tone: "ghost"},
			}
		}
		banners = append(banners, pluginapi.ChildSessionBanner{
			ID:        "dispatch-" + rec.TaskID,
			Tone:      tone,
			Icon:      "send",
			Title:     firstNonEmpty(rec.Title, truncateRunes(rec.Instruction, 60)),
			Text:      text,
			DismissID: actionDispatchPrefix + "dismiss:" + rec.TaskID,
			Actions:   actions,
		})
	}
	return banners
}

func (s *sideChatService) syncPanelHostMeta(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, title string,
	unread bool,
) {
	surfID := strings.TrimSpace(surfaceID)
	if host == nil || surfID == "" {
		return
	}
	trimmedTitle := strings.TrimSpace(title)

	s.mu.Lock()
	cur, mounted := s.mountedPanels[surfID]
	if !mounted {
		s.mu.Unlock()
		return
	}
	needTitle := !cur.HasSyncedTitle || cur.LastTitle != trimmedTitle
	needUnread := !cur.HasSyncedUnread || cur.LastUnread != unread
	if needTitle {
		cur.LastTitle = trimmedTitle
		cur.HasSyncedTitle = true
	}
	if needUnread {
		cur.LastUnread = unread
		cur.HasSyncedUnread = true
	}
	s.mountedPanels[surfID] = cur
	s.mu.Unlock()

	if needTitle {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:    uischema.HostActionSetTitle,
			Target:  surfID,
			Payload: map[string]any{"title": trimmedTitle},
		})
	}
	if needUnread {
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind:    uischema.HostActionSetUnread,
			Target:  surfID,
			Payload: map[string]any{"unread": unread},
		})
	}
}

func (s *sideChatService) publishPanelSurface(
	ctx context.Context,
	host *pluginsdk.Host,
	panel mountedPanelState,
) error {
	if host == nil {
		return nil
	}
	env, hostTitle, hostUnread := s.buildPanelEnvelope(s.currentLocale(host), panel)
	rawPayload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	surfID := firstNonEmpty(panel.SurfaceID, PanelSlotID)
	slID := firstNonEmpty(panel.SlotID, PanelSlotID)

	s.publishMu.Lock()
	s.mu.Lock()
	s.revs[surfID]++
	rev := s.revs[surfID]
	s.mu.Unlock()

	pubErr := host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfID,
		SlotID:    slID,
		MountSeq:  panel.MountSeq,
		Revision:  rev,
		Event:     eventChildSessionState,
		Payload:   rawPayload,
	})
	s.publishMu.Unlock()

	s.syncPanelHostMeta(ctx, host, surfID, hostTitle, hostUnread)
	return pubErr
}

func (s *sideChatService) publishPanelsForParent(ctx context.Context, host *pluginsdk.Host, parentID string) error {
	if host == nil {
		return nil
	}
	s.mu.Lock()
	var targets []mountedPanelState
	for _, p := range s.mountedPanels {
		if p.ParentSessionID == parentID || p.ParentSessionID == "" {
			targets = append(targets, p)
		}
	}
	active, hasActive := s.bindings.activeTab(parentID)
	s.mu.Unlock()

	slices.SortFunc(targets, func(a, b mountedPanelState) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})

	if len(targets) == 0 {
		// 面板尚未挂载时兜底发布当前活跃标签的单子会话快照，便于外部调用方和单测直接观测状态收敛。
		fallback := mountedPanelState{
			SurfaceID:       PanelSlotID,
			SlotID:          PanelSlotID,
			ParentSessionID: parentID,
		}
		if hasActive {
			fallback.BindingTabID = active.TabID
			fallback.SideSessionID = active.SideID
		}
		return s.publishPanelSurface(ctx, host, fallback)
	}
	var firstErr error
	for _, p := range targets {
		if err := s.publishPanelSurface(ctx, host, p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *sideChatService) refreshAllMountedPanels(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	s.mu.Lock()
	panels := make([]mountedPanelState, 0, len(s.mountedPanels))
	for _, p := range s.mountedPanels {
		panels = append(panels, p)
	}
	s.mu.Unlock()
	slices.SortFunc(panels, func(a, b mountedPanelState) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})
	for _, p := range panels {
		_ = s.publishPanelSurface(ctx, host, p)
	}
}

// --- Settings Event Publisher (for native_settings V11) ---

func (s *sideChatService) publishSettingsEvent(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	s.mu.Lock()
	targets := make([]mountedSettingsSurface, 0, len(s.mountedSettings))
	for _, ms := range s.mountedSettings {
		targets = append(targets, ms)
	}
	s.mu.Unlock()
	slices.SortFunc(targets, func(a, b mountedSettingsSurface) int {
		return strings.Compare(a.SurfaceID, b.SurfaceID)
	})
	for _, ms := range targets {
		_ = s.publishSettingsSurface(ctx, host, ms)
	}
}

func (s *sideChatService) publishSettingsSurface(ctx context.Context, host *pluginsdk.Host, ms mountedSettingsSurface) error {
	if host == nil {
		return nil
	}
	s.mu.Lock()
	cur := s.settings
	s.mu.Unlock()

	raw, err := json.Marshal(map[string]any{
		"defaultModelId":  strings.TrimSpace(cur.DefaultModelID),
		"confirmCloseTab": cur.ConfirmCloseEnabled(),
	})
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[ms.SurfaceID]++
	rev := s.revs[ms.SurfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: ms.SurfaceID,
		SlotID:    ms.SlotID,
		MountSeq:  ms.MountSeq,
		Revision:  rev,
		Event:     eventSettingsUpdated,
		Payload:   raw,
	})
}

// --- Dispatch Card Surface Publishing ---

func (s *sideChatService) parseMountedDispatchCard(req pluginapi.UIMountRequest) mountedCardState {
	st := mountedCardState{
		SurfaceID: req.SurfaceID,
		SlotID:    firstNonEmpty(req.SlotID, DispatchCardSlotID),
		SessionID: strings.TrimSpace(req.SessionID),
		MountSeq:  req.MountSeq,
	}
	trimmed := bytes.TrimSpace(req.Context)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st
	}
	var env struct {
		CallID  string          `json:"callId"`
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(trimmed, &env) == nil {
		st.CallID = strings.TrimSpace(env.CallID)
		if len(bytes.TrimSpace(env.Details)) > 0 {
			var det DispatchCardDetails
			if json.Unmarshal(env.Details, &det) == nil {
				st.TaskID = strings.TrimSpace(det.TaskID)
				if st.CallID == "" {
					st.CallID = strings.TrimSpace(det.CallID)
				}
			}
		}
	}
	return st
}

func (s *sideChatService) publishDispatchCardSurface(ctx context.Context, host *pluginsdk.Host, st mountedCardState) error {
	if host == nil {
		return nil
	}
	rec, ok := s.findDispatch(st.TaskID, st.CallID)
	if !ok {
		return nil
	}
	det := buildDispatchCardDetails(s.currentLocale(host), rec)
	raw, err := json.Marshal(det)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[st.SurfaceID]++
	rev := s.revs[st.SurfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: st.SurfaceID,
		SlotID:    st.SlotID,
		MountSeq:  st.MountSeq,
		Revision:  rev,
		Event:     eventCardUpdated,
		Payload:   raw,
	})
}

func (s *sideChatService) refreshMountedCardsForDispatch(ctx context.Context, host *pluginsdk.Host, rec dispatchRecord) {
	if host == nil {
		return
	}
	s.mu.Lock()
	var targets []mountedCardState
	for _, c := range s.mountedCards {
		if (rec.TaskID != "" && c.TaskID == rec.TaskID) || (rec.CallID != "" && c.CallID == rec.CallID) {
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()
	for _, c := range targets {
		_ = s.publishDispatchCardSurface(ctx, host, c)
	}
}

// --- StartPaneItem Publisher ---

func (s *sideChatService) publishStartPaneForParent(ctx context.Context, host *pluginsdk.Host, parentID string) error {
	pid := strings.TrimSpace(parentID)
	if host == nil || pid == "" {
		return nil
	}
	txt := textsForLocale(s.currentLocale(host))

	s.mu.Lock()
	tabs := s.bindings.tabsForParent(pid)
	active, _ := s.bindings.activeTab(pid)
	unreadCount := 0
	for _, tab := range tabs {
		if s.bindings.unreadBySide[tab.SideID] {
			unreadCount++
		}
	}
	wasPublished := s.publishedStart[pid]
	s.mu.Unlock()

	surfaceKey := "session:" + pid + ":" + StartPaneSlotID
	if len(tabs) == 0 {
		if !wasPublished {
			return nil
		}
		return s.clearStartPaneForParent(ctx, host, pid, surfaceKey, txt)
	}

	badge := strconv.Itoa(len(tabs))
	tone := uischema.ToneNeutral
	if unreadCount > 0 {
		badge = fmt.Sprintf(txt.startPaneUnreadFmt, len(tabs))
		tone = uischema.ToneInfo
	}
	subtitle := fmt.Sprintf(txt.startPaneSummaryFmt, len(tabs))
	if active.Title != "" && len(tabs) == 1 {
		subtitle = active.Title
	}
	item := uischema.StartPaneItem{
		ID:           StartPaneSlotID,
		Kind:         "side_chat",
		Title:        firstNonEmpty(active.Title, txt.panelTitle),
		Subtitle:     truncateRunes(subtitle, 120),
		Badge:        truncateRunes(badge, 64),
		Icon:         "messages-square",
		Tone:         tone,
		TargetSlotID: PanelSlotID,
		SessionID:    pid,
		ActionID:     actionOpenSideSession,
		Order:        pluginPriority,
		UpdatedAt:    time.Now().UnixMilli(),
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[surfaceKey]++
	rev := s.revs[surfaceKey]
	s.publishedStart[pid] = true
	s.mu.Unlock()

	return host.PublishStartPaneItem(ctx, rev, item)
}

func (s *sideChatService) clearStartPaneForParent(
	ctx context.Context,
	host *pluginsdk.Host,
	parentID, surfaceKey string,
	txt sideTexts,
) error {
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            StartPaneSlotID,
		Disabled:      true,
		StartPaneItem: &uischema.StartPaneItem{
			ID:        StartPaneSlotID,
			Kind:      "side_chat",
			Title:     txt.panelTitle,
			SessionID: parentID,
		},
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[surfaceKey]++
	rev := s.revs[surfaceKey]
	delete(s.publishedStart, parentID)
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceKey,
		SlotID:    string(uischema.SlotStartPaneItem),
		Revision:  rev,
		Document:  rawDoc,
	})
}
