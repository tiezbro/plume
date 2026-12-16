// commands.go 实现浏览器斜杠命令（/open、/new-tab）、StartPaneItem 链接条目发布清理
// 及通用 ui.publish 文档与面板事件推送辅助方法。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (p *browserPlugin) handleCommandList(ctx context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	if err := p.waitReady(ctx); err != nil {
		return nil, err
	}
	return buildCommandDecls(p.currentLocale(host)), nil
}

func (p *browserPlugin) handleOpenCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	return p.runBrowserCommand(ctx, req, host, false)
}

func (p *browserPlugin) handleNewTabCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	return p.runBrowserCommand(ctx, req, host, true)
}

func (p *browserPlugin) handleDevToolsCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := p.resolveHost(host)
	txt := textsForLocale(p.currentLocale(targetHost))
	_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceOpenDevTools, map[string]any{
		"sessionId": strings.TrimSpace(req.SessionID),
	})
	return pluginapi.CommandExecResponse{Handled: true, Output: txt.msgDevToolsToggled}, nil
}

func (p *browserPlugin) handleSettingsCommand(
	ctx context.Context,
	_ pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
) (pluginapi.CommandExecResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := p.resolveHost(host)
	txt := textsForLocale(p.currentLocale(targetHost))
	p.refreshSettingsCache(ctx, targetHost, false)
	_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceOpenSettings, map[string]any{
		"section": "browser",
	})
	return pluginapi.CommandExecResponse{Handled: true, Output: txt.msgSettingsOpened}, nil
}

func (p *browserPlugin) runBrowserCommand(
	ctx context.Context,
	req pluginapi.CommandExecRequest,
	host *pluginsdk.Host,
	newTab bool,
) (pluginapi.CommandExecResponse, error) {
	if err := p.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := p.resolveHost(host)
	sid := strings.TrimSpace(req.SessionID)
	rawArgs := strings.TrimSpace(req.Args)
	txt := textsForLocale(p.currentLocale(targetHost))

	if rawArgs != "" {
		cli := targetHost.WebBrowser().WithSession(sid)
		targetURL, err := resolveOmniboxInput(ctx, cli, rawArgs)
		if err != nil {
			return pluginapi.CommandExecResponse{Handled: true, Output: err.Error()}, nil
		}
		openResp, err := cli.Open(ctx, pluginapi.WebBrowserOpenRequest{
			SessionID: sid,
			URL:       targetURL,
			NewTab:    newTab,
			FromAgent: false,
		})
		if err != nil {
			return pluginapi.CommandExecResponse{}, err
		}
		p.afterTabsMutated(ctx, targetHost, sid, openResp.Tab.ID, true)
		data, _ := json.Marshal(map[string]any{"tabId": openResp.Tab.ID, "url": openResp.Tab.URL})
		return pluginapi.CommandExecResponse{
			Handled: true,
			Output:  fmt.Sprintf("%s %s", txt.msgOpenedPage, firstNonEmpty(openResp.Tab.Title, openResp.Tab.URL)),
			Data:    data,
		}, nil
	}

	if newTab {
		_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceUpdated, map[string]any{
			"sessionId":        sid,
			"revealPanel":      true,
			"startNewBlankTab": true,
			"refresh":          true,
		})
		return pluginapi.CommandExecResponse{Handled: true, Output: txt.msgNewTabOpened}, nil
	}

	_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceUpdated, map[string]any{
		"sessionId":   sid,
		"revealPanel": true,
		"refresh":     true,
	})
	return pluginapi.CommandExecResponse{Handled: true, Output: txt.msgPanelOpened}, nil
}

func (p *browserPlugin) syncSessionStartPaneItem(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID string,
	tabs []pluginapi.BrowserTabView,
) error {
	if host == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	key := normalizeSessionKey(sid)

	var validTabs []pluginapi.BrowserTabView
	for _, t := range tabs {
		if strings.TrimSpace(t.URL) != "" {
			validTabs = append(validTabs, t)
		}
	}

	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sid)
	st.lastTabs = append([]pluginapi.BrowserTabView(nil), validTabs...)
	prevID := st.publishedStartID
	loc := p.locale
	p.mu.Unlock()

	if len(validTabs) == 0 {
		if prevID != "" {
			if err := p.clearSessionStartPaneItem(ctx, host, sid, prevID); err == nil {
				p.mu.Lock()
				if cur, ok := p.sessions[key]; ok {
					cur.publishedStartID = ""
				}
				p.mu.Unlock()
			}
		}
		return nil
	}

	active := validTabs[0]
	for _, t := range validTabs {
		if t.ActiveForUser {
			active = t
			break
		}
	}
	txt := textsForLocale(loc)
	title := sanitizeSingleLine(firstNonEmpty(active.Title, active.URL, txt.panelTitle), uischema.MaxLabelRunes)
	subtitle := sanitizeSingleLine(active.URL, uischema.MaxTooltipRunes)
	badge := fmt.Sprintf("%d", len(validTabs))
	if len(validTabs) == 1 {
		badge = txt.badgeOneTab
	} else if txt.english {
		badge = fmt.Sprintf("%d tabs", len(validTabs))
	} else {
		badge = fmt.Sprintf("%d 个标签", len(validTabs))
	}

	item := uischema.StartPaneItem{
		ID:           startPaneItemID(sid),
		Kind:         "link",
		Title:        title,
		Subtitle:     subtitle,
		Badge:        sanitizeSingleLine(badge, uischema.MaxLabelRunes),
		Icon:         browserIconName,
		Tone:         uischema.ToneInfo,
		TargetSlotID: PanelSlotID,
		SessionID:    sid,
		ActionID:     actionOpenPanel,
		Order:        browserSlotOrder,
	}

	p.pubMu.Lock()
	p.revs[item.ID]++
	rev := p.revs[item.ID]
	err := host.PublishStartPaneItem(ctx, rev, item)
	p.pubMu.Unlock()

	if err == nil {
		p.mu.Lock()
		if cur, ok := p.sessions[key]; ok {
			cur.publishedStartID = item.ID
		}
		p.mu.Unlock()
	}
	return err
}

func (p *browserPlugin) clearSessionStartPaneItem(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, itemID string,
) error {
	if host == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	id := strings.TrimSpace(itemID)
	if id == "" {
		id = startPaneItemID(sessionID)
	}
	txt := textsForLocale(p.currentLocale(host))
	// 遵循宿主 uibatch 会话清理契约：携带最小合法 StartPaneItem 并置 Disabled=true 以立即移除条目。
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            id,
		Disabled:      true,
		StartPaneItem: &uischema.StartPaneItem{
			ID:        id,
			Kind:      "link",
			Title:     txt.panelTitle,
			SessionID: strings.TrimSpace(sessionID),
		},
	}
	surfaceID := id
	if scoped := "session:" + strings.TrimSpace(sessionID) + ":" + id; len(scoped) <= maxOpaqueSurfaceLen &&
		!strings.ContainsAny(scoped, " \t\r\n") {
		surfaceID = scoped
	}
	return p.publishDocument(ctx, host, surfaceID, string(uischema.SlotStartPaneItem), doc)
}

func (p *browserPlugin) publishDocument(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID string,
	doc uischema.Document,
) error {
	if host == nil {
		return nil
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	p.revs[doc.ID]++
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  p.revs[doc.ID],
		Document:  rawDoc,
	})
}

type uiEventTarget struct {
	surfaceID string
	slotID    string
	mountSeq  uint64
}

func (p *browserPlugin) publishPanelEvent(
	ctx context.Context,
	host *pluginsdk.Host,
	topic string,
	payload any,
) error {
	if host == nil || strings.TrimSpace(topic) == "" {
		return nil
	}
	p.mu.Lock()
	targets := make([]uiEventTarget, 0, len(p.mountedPanels)+len(p.mountedSettings)+1)
	for sid, st := range p.mountedPanels {
		targets = append(targets, uiEventTarget{
			surfaceID: sid,
			slotID:    PanelSlotID,
			mountSeq:  st.mountSeq,
		})
	}
	hasPanelTarget := len(targets) > 0
	if topic == eventSurfaceSettingsUpdated || topic == eventSurfaceBookmarksUpdated {
		for sid, st := range p.mountedSettings {
			targets = append(targets, uiEventTarget{
				surfaceID: sid,
				slotID:    SettingsSlotID,
				mountSeq:  st.mountSeq,
			})
		}
	}
	p.mu.Unlock()
	if !hasPanelTarget {
		// 即使面板尚未挂载，也向默认 PanelSlotID 发送事件，确保宿主能响应自动展开或状态通知。
		targets = append(targets, uiEventTarget{
			surfaceID: PanelSlotID,
			slotID:    PanelSlotID,
		})
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].slotID != targets[j].slotID {
			return targets[i].slotID < targets[j].slotID
		}
		return targets[i].surfaceID < targets[j].surfaceID
	})

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	p.pubMu.Lock()
	defer p.pubMu.Unlock()
	var firstErr error
	for _, target := range targets {
		revKey := "ev:" + target.slotID + ":" + target.surfaceID + ":" + topic
		p.revs[revKey]++
		if pubErr := host.PublishUI(ctx, pluginapi.UIPublishBody{
			SurfaceID: target.surfaceID,
			SlotID:    target.slotID,
			MountSeq:  target.mountSeq,
			Revision:  p.revs[revKey],
			Event:     topic,
			Payload:   rawPayload,
		}); pubErr != nil && firstErr == nil {
			firstErr = pubErr
		}
	}
	return firstErr
}

func (p *browserPlugin) afterTabsMutated(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, activeTabID string,
	revealPanel bool,
) {
	if host == nil {
		return
	}
	tabsResp, err := host.WebBrowser().WithSession(sessionID).Tabs(ctx, pluginapi.WebBrowserTabsRequest{
		SessionID: sessionID,
		Op:        "list",
	})
	if err == nil {
		p.recordSessionTabsAndPublish(ctx, host, sessionID, tabsResp.Tabs, activeTabID, revealPanel)
		return
	}
	_ = p.publishPanelEvent(ctx, host, eventSurfaceUpdated, map[string]any{
		"sessionId":   sessionID,
		"activeTabId": activeTabID,
		"revealPanel": revealPanel,
		"refresh":     true,
	})
}

func (p *browserPlugin) recordSessionTabsAndPublish(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID string,
	tabs []pluginapi.BrowserTabView,
	activeTabID string,
	revealPanel bool,
) {
	p.mu.Lock()
	st := p.getOrCreateSessionLocked(sessionID)
	if activeTabID != "" {
		st.activeTabID = activeTabID
	}
	st.lastTabs = append([]pluginapi.BrowserTabView(nil), tabs...)
	p.mu.Unlock()

	p.syncPanelTitle(ctx, host, resolveActiveTabTitle(tabs, activeTabID))
	_ = p.syncSessionStartPaneItem(ctx, host, sessionID, tabs)
	_ = p.publishPanelEvent(ctx, host, eventSurfaceUpdated, map[string]any{
		"sessionId":   sessionID,
		"activeTabId": activeTabID,
		"tabCount":    len(tabs),
		"revealPanel": revealPanel,
		"refresh":     true,
	})
}

func resolveActiveTabTitle(tabs []pluginapi.BrowserTabView, activeTabID string) string {
	if len(tabs) == 0 {
		return ""
	}
	if id := strings.TrimSpace(activeTabID); id != "" {
		for _, t := range tabs {
			if t.ID == id {
				return firstNonEmpty(t.Title, t.URL)
			}
		}
	}
	for _, t := range tabs {
		if t.ActiveForUser {
			return firstNonEmpty(t.Title, t.URL)
		}
	}
	return firstNonEmpty(tabs[0].Title, tabs[0].URL)
}

const panelTitleSyncTimeout = 2 * time.Second

func (p *browserPlugin) runPanelTitleLoop(ctx context.Context, host *pluginsdk.Host) {
	for {
		select {
		case <-ctx.Done():
			return
		case clean := <-p.titleCh:
			targetHost := p.resolveHost(host)
			if targetHost == nil {
				continue
			}
			// HostActionSetTitle 经宿主 RT.CallUI 同步回切主线程；在 OnStarted 托管协程中串行派发，避免阻塞 link.open/ui.rpc 重入死锁。
			callCtx, cancel := context.WithTimeout(ctx, panelTitleSyncTimeout)
			_ = targetHost.HostAction(callCtx, uischema.HostAction{
				Kind:    uischema.HostActionSetTitle,
				Target:  PanelSlotID,
				Payload: map[string]any{"title": clean},
			})
			cancel()
		}
	}
}

func (p *browserPlugin) syncPanelTitle(_ context.Context, host *pluginsdk.Host, title string) {
	if p.resolveHost(host) == nil || p.titleCh == nil {
		return
	}
	clean := sanitizeSingleLine(title, uischema.MaxLabelRunes)
	p.mu.Lock()
	if len(p.mountedPanels) == 0 || (p.hasPanelTitle && p.lastPanelTitle == clean) {
		p.mu.Unlock()
		return
	}
	p.hasPanelTitle = true
	p.lastPanelTitle = clean
	select {
	case <-p.titleCh:
	default:
	}
	select {
	case p.titleCh <- clean:
	default:
	}
	p.mu.Unlock()
}

func (p *browserPlugin) handleUIAction(
	ctx context.Context,
	req pluginapi.UIActionRequest,
	host *pluginsdk.Host,
) error {
	if err := p.waitReady(ctx); err != nil {
		return err
	}
	targetHost := p.resolveHost(host)

	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err != nil {
			if req.ActionID != actionOpenPanel {
				return err
			}
		} else {
			ev = decoded
			hasEv = true
		}
	}

	actID := strings.TrimSpace(req.ActionID)
	if hasEv && strings.TrimSpace(ev.ActionID) != "" {
		actID = strings.TrimSpace(ev.ActionID)
	}
	if actID == actionOpenPanel || (hasEv && ev.Slot == uischema.SlotStartPaneItem) {
		if hasEv && strings.TrimSpace(ev.GestureToken) != "" {
			_ = p.openBrowserPanelWithGesture(ctx, targetHost, ev.GestureToken)
		}
		_ = p.publishPanelEvent(ctx, targetHost, eventSurfaceUpdated, map[string]any{
			"sessionId":   strings.TrimSpace(req.SessionID),
			"revealPanel": true,
			"refresh":     true,
		})
	}
	return nil
}
