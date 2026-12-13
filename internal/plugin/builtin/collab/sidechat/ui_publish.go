// ui_publish.go 构建并发布 child_session 多标签面板快照、dispatch_task 交互确认卡与 start_pane_item 开始页摘要。
package sidechat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// SummaryCardAction 描述宿主通用 NativeViewSummaryCard 的主操作按钮载荷。
type SummaryCardAction struct {
	ID              string         `json:"id"`
	Label           string         `json:"label"`
	Icon            string         `json:"icon,omitempty"`
	Tooltip         string         `json:"tooltip,omitempty"`
	HostAction      string         `json:"hostAction,omitempty"`
	Target          string         `json:"target,omitempty"`
	TargetKind      string         `json:"targetKind,omitempty"`
	TargetSessionID string         `json:"targetSessionId,omitempty"`
	RPCMethod       string         `json:"rpcMethod,omitempty"`
	RPCArgs         map[string]any `json:"rpcArgs,omitempty"`
}

// SummaryCardField 描述通用摘要卡片正文中的单个键值展示字段。
type SummaryCardField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// SummaryCard 描述供宿主通用 NativeViewSummaryCard 原生渲染器消费的卡片载荷。
type SummaryCard struct {
	Title         string             `json:"title"`
	Icon          string             `json:"icon,omitempty"`
	Status        string             `json:"status,omitempty"`
	StatusTone    string             `json:"statusTone,omitempty"`
	Preview       string             `json:"preview,omitempty"`
	Body          string             `json:"body,omitempty"`
	Fields        []SummaryCardField `json:"fields,omitempty"`
	PrimaryAction *SummaryCardAction `json:"primaryAction,omitempty"`
}

// DispatchCardDetails 序列化写入 dispatch_task 的 ToolResult.Details 与卡片实时刷新载荷。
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
	Actions         []DispatchCardAction `json:"actions,omitempty"`
	SummaryCard     *SummaryCard         `json:"summaryCard,omitempty"`
}

func buildDispatchCardDetails(locale string, rec dispatchRecord) DispatchCardDetails {
	txt := textsForLocale(locale)
	statusLabel, statusTone := txt.dispatchStatusLabel(rec.Status)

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
	}

	card := &SummaryCard{
		Title:      firstNonEmpty(rec.Title, txt.dispatchCardTitle),
		Icon:       "send",
		Status:     statusLabel,
		StatusTone: statusTone,
		Preview:    truncateRunes(rec.Instruction, 120),
		Body:       rec.Instruction,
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
		card.PrimaryAction = &SummaryCardAction{
			ID:        "enqueue",
			Label:     txt.dispatchActionQueue,
			Icon:      "send",
			Tooltip:   txt.dispatchActionQueue,
			RPCMethod: rpcMethodDispatchAction,
			RPCArgs:   makeArgs("enqueue"),
		}
	} else if targetSID := firstNonEmpty(rec.TargetSessionID, rec.ParentID); targetSID != "" && rec.Status != "dismissed" {
		openLabel := txt.dispatchOpenSession
		if targetSID == rec.ParentID {
			openLabel = txt.dispatchOpenMain
		}
		card.PrimaryAction = &SummaryCardAction{
			ID:              "open-target-session",
			Label:           openLabel,
			Icon:            "arrow-up-right",
			Tooltip:         openLabel,
			HostAction:      string(uischema.HostActionOpenSession),
			Target:          targetSID,
			TargetKind:      "session",
			TargetSessionID: targetSID,
		}
	}

	det.SummaryCard = card
	return det
}

// --- ChildSessionViewState Builder & Publisher ---

func (s *sideChatService) buildChildSessionViewState(locale, parentID string) pluginapi.ChildSessionViewState {
	txt := textsForLocale(locale)
	s.mu.Lock()
	tabs := s.bindings.tabsForParent(parentID)
	active, hasActive := s.bindings.activeTab(parentID)
	confirmEnabled := s.settings.ConfirmCloseEnabled()
	pending := s.pendingClose[parentID]
	unread := make(map[string]bool, len(s.bindings.unreadBySide))
	for sid, u := range s.bindings.unreadBySide {
		if u {
			unread[sid] = true
		}
	}
	s.mu.Unlock()

	viewTabs := make([]pluginapi.ChildSessionTabItem, 0, len(tabs))
	for i, tab := range tabs {
		title := firstNonEmpty(tab.Title, txt.defaultTabTitle(i+1))
		viewTabs = append(viewTabs, pluginapi.ChildSessionTabItem{
			ID:        tab.TabID,
			SessionID: tab.SideID,
			Title:     title,
			Icon:      "messages-square",
			Unread:    unread[tab.SideID],
			Closable:  true,
		})
	}

	confirmTip := txt.confirmToggleTipOff
	if confirmEnabled {
		confirmTip = txt.confirmToggleTipOn
	}
	headerActions := []pluginapi.ChildSessionAction{
		{
			ID:      actionToggleConfirm,
			Label:   txt.confirmToggleLabel,
			Icon:    "settings",
			Tooltip: confirmTip,
			Active:  confirmEnabled,
		},
	}

	var topBanners []pluginapi.ChildSessionBanner
	if pending != nil {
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

	var activeSideID, activeTabID, activeTitle string
	var aboveBanners []pluginapi.ChildSessionBanner
	if hasActive {
		activeSideID = active.SideID
		activeTabID = active.TabID
		activeTitle = firstNonEmpty(active.Title, txt.panelTitle)
		aboveBanners = s.buildDispatchBanners(txt, activeSideID)
	}

	return pluginapi.ChildSessionViewState{
		ViewKind:             pluginapi.NativeViewChildSession,
		Mode:                 pluginapi.ChildSessionModeTabs,
		PaneID:               firstNonEmpty(activeTabID, PanelSlotID),
		ParentSessionID:      parentID,
		SessionID:            activeSideID,
		Title:                firstNonEmpty(activeTitle, txt.panelTitle),
		Subtitle:             txt.panelSubtitle,
		Icon:                 "messages-square",
		Origin:               pluginapi.CollabTaskOriginSideChat,
		Placeholder:          txt.composerPlaceholder,
		ClaimApprovals:       true,
		ClaimOwner:           s.ownerID(),
		Tabs:                 viewTabs,
		ActiveTabID:          activeTabID,
		AllowAddTab:          true,
		AddTabActionID:       actionTabNew,
		SelectTabActionID:    actionTabSelect,
		CloseTabActionID:     actionTabClose,
		HeaderActions:        headerActions,
		TopBanners:           topBanners,
		AboveComposerBanners: aboveBanners,
		EmptyTitle:           txt.panelTitle,
		EmptyDescription:     txt.emptySubtitle,
		EmptyActions: []pluginapi.ChildSessionAction{
			{ID: actionTabNew, Label: txt.newTabLabel, Icon: "plus", Tone: "primary"},
		},
		UpdatedAtUnixMs: time.Now().UnixMilli(),
	}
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

func (s *sideChatService) publishPanelSurface(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID, parentID string,
) error {
	if host == nil {
		return nil
	}
	view := s.buildChildSessionViewState(s.currentLocale(host), parentID)
	rawPayload, err := json.Marshal(view)
	if err != nil {
		return err
	}
	surfID := firstNonEmpty(surfaceID, PanelSlotID)
	slID := firstNonEmpty(slotID, PanelSlotID)

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[surfID]++
	rev := s.revs[surfID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfID,
		SlotID:    slID,
		Revision:  rev,
		Event:     eventChildSessionState,
		Payload:   rawPayload,
	})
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
	s.mu.Unlock()

	if len(targets) == 0 {
		// 即使面板尚未由宿主挂载（如划选动作先触发、面板随后展开），也发布默认槽位快照确保状态立即可见。
		return s.publishPanelSurface(ctx, host, PanelSlotID, PanelSlotID, parentID)
	}
	var firstErr error
	for _, p := range targets {
		if err := s.publishPanelSurface(ctx, host, p.SurfaceID, p.SlotID, parentID); err != nil && firstErr == nil {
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
	for _, p := range panels {
		_ = s.publishPanelSurface(ctx, host, p.SurfaceID, p.SlotID, p.ParentSessionID)
	}
}

// --- Dispatch Card Surface Publishing ---

func (s *sideChatService) parseMountedDispatchCard(req pluginapi.UIMountRequest) mountedCardState {
	st := mountedCardState{
		SurfaceID: req.SurfaceID,
		SlotID:    firstNonEmpty(req.SlotID, DispatchCardSlotID),
		SessionID: strings.TrimSpace(req.SessionID),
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
		Revision:  rev,
		Event:     eventSummaryCardUpdate,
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
