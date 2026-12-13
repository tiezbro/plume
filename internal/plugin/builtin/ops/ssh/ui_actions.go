// ui_actions.go 处理 page_sidebar（搜索、分组展开、翻页、主机连接/切换、收藏）与 native_settings 表单保存动作。
package ssh

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func (p *sshPlugin) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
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
			return err
		}
		ev = decoded
		hasEv = true
	}

	if hasEv && (ev.Slot == uischema.SlotNativeSettings || ev.DocumentID == settingsSlotID) {
		return p.handleSettingsAction(ctx, ev, targetHost)
	}
	if hasEv && (ev.Slot == uischema.SlotPageSidebar || ev.DocumentID == sidebarSlotID) {
		return p.handleSidebarAction(ctx, ev, targetHost)
	}

	actID := strings.TrimSpace(req.ActionID)
	if actID == "" {
		return nil
	}
	fallbackEv := uischema.ActionEvent{ActionID: actID}
	if strings.HasPrefix(actID, "ssh_") {
		return p.handleSettingsAction(ctx, fallbackEv, targetHost)
	}
	return p.handleSidebarAction(ctx, fallbackEv, targetHost)
}

func (p *sshPlugin) handleSettingsAction(ctx context.Context, ev uischema.ActionEvent, host *pluginsdk.Host) error {
	txt := textsForLocale(p.currentLocale(host))
	actID := strings.TrimSpace(ev.ActionID)

	switch actID {
	case actionResetSettings:
		next := DefaultSettings()
		if err := saveSettings(ctx, host, next); err != nil {
			p.setSettingsStatus(err.Error(), uischema.ToneDanger)
			return p.publishSettings(ctx, host)
		}
		p.mu.Lock()
		p.settings = next
		p.settingsStatus = txt.msgSettingsReset
		p.settingsTone = uischema.ToneSuccess
		vis := visibilityState{Visible: p.pageVisible, Focused: p.pageFocused, ConnectionID: p.activeConnID}
		hasPages := len(p.mountedPages) > 0
		p.mu.Unlock()

		if hasPages {
			_ = p.applyMetricsVisibility(ctx, host, vis)
		}
		return p.publishSettings(ctx, host)

	case actionSaveSettings, ctrlAutoPauseMetrics, ctrlTerminalFontSize:
		next := p.currentSettings()

		if rawTimeout, ok := readStringValue(ev.Values, ctrlDefaultTimeoutSec); ok {
			trimmed := strings.TrimSpace(rawTimeout)
			n, err := strconv.Atoi(trimmed)
			if err != nil || n < MinCommandTimeoutSec || n > MaxCommandTimeoutSec {
				p.setSettingsStatus(txt.errInvalidTimeout, uischema.ToneDanger)
				return p.publishSettings(ctx, host)
			}
			next.DefaultTimeoutSec = n
		}
		if autoPause, ok := readBoolValue(ev.Values, ctrlAutoPauseMetrics); ok {
			next.AutoPauseMetricsOnBlur = autoPause
		}
		if fontOpt, ok := readStringValue(ev.Values, ctrlTerminalFontSize); ok {
			if sz, valid := parseFontSizeOption(fontOpt); valid {
				next.TerminalFontSize = sz
			}
		}
		next = next.Normalize()

		if err := saveSettings(ctx, host, next); err != nil {
			p.setSettingsStatus(err.Error(), uischema.ToneDanger)
			return p.publishSettings(ctx, host)
		}
		p.mu.Lock()
		p.settings = next
		p.settingsStatus = txt.msgSettingsSaved
		p.settingsTone = uischema.ToneSuccess
		vis := visibilityState{Visible: p.pageVisible, Focused: p.pageFocused, ConnectionID: p.activeConnID}
		hasPages := len(p.mountedPages) > 0
		p.mu.Unlock()

		if hasPages {
			_ = p.applyMetricsVisibility(ctx, host, vis)
		}
		return p.publishSettings(ctx, host)

	default:
		return nil
	}
}

func (p *sshPlugin) handleSidebarAction(ctx context.Context, ev uischema.ActionEvent, host *pluginsdk.Host) error {
	txt := textsForLocale(p.currentLocale(host))
	actID := strings.TrimSpace(ev.ActionID)

	switch {
	case actID == actionSidebarSearchGo:
		query, _ := readStringValue(ev.Values, ctrlSidebarSearch)
		p.mu.Lock()
		p.sidebarQuery = strings.TrimSpace(query)
		p.sidebarOffset = 0
		p.sidebarStatus = ""
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, host)

	case actID == actionSidebarSearchClear:
		p.mu.Lock()
		p.sidebarQuery = ""
		p.sidebarOffset = 0
		p.sidebarStatus = ""
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, host)

	case actID == ctrlSidebarGroup:
		optID, _ := readStringValue(ev.Values, ctrlSidebarGroup)
		p.mu.Lock()
		groupName := ""
		if optID != optGroupAll {
			groupName = p.sidebarGroupOpts[optID]
		}
		p.sidebarGroup = groupName
		p.sidebarOffset = 0
		p.sidebarStatus = ""
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, host)

	case actID == actionSidebarPrev:
		p.mu.Lock()
		p.sidebarOffset -= sidebarPageSize
		if p.sidebarOffset < 0 {
			p.sidebarOffset = 0
		}
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, host)

	case actID == actionSidebarNext:
		p.mu.Lock()
		if p.sidebarOffset+sidebarPageSize < p.lastHostPage.Total {
			p.sidebarOffset += sidebarPageSize
		}
		p.mu.Unlock()
		return p.refreshAndPublishSidebar(ctx, host)

	case actID == actionSidebarRefresh:
		p.setSidebarStatus("", uischema.ToneInfo)
		return p.refreshAndPublishSidebar(ctx, host)

	case strings.HasPrefix(actID, prefixGroupToggle):
		key := strings.TrimPrefix(actID, prefixGroupToggle)
		p.mu.Lock()
		if secKey, ok := p.sidebarSecByKey[key]; ok {
			p.collapsedGroups[secKey] = !p.collapsedGroups[secKey]
		}
		p.mu.Unlock()
		return p.publishCachedSidebar(ctx, host)

	case strings.HasPrefix(actID, prefixHostConnect):
		key := strings.TrimPrefix(actID, prefixHostConnect)
		hostID := p.lookupSidebarHostID(key)
		if hostID == "" {
			return pluginapi.NewError(pluginapi.CodeNotFound, "ssh host not found in sidebar")
		}
		return p.handleSidebarHostClick(ctx, host, hostID, txt)

	case strings.HasPrefix(actID, prefixHostFavorite):
		key := strings.TrimPrefix(actID, prefixHostFavorite)
		hostID := p.lookupSidebarHostID(key)
		if hostID == "" {
			return pluginapi.NewError(pluginapi.CodeNotFound, "ssh host not found in sidebar")
		}
		updated, err := host.SSH().ToggleFavorite(ctx, pluginapi.SSHHostFavoriteRequest{HostID: hostID})
		if err != nil {
			p.setSidebarStatus(err.Error(), uischema.ToneDanger)
			return p.publishCachedSidebar(ctx, host)
		}
		p.setSidebarStatus("", uischema.ToneInfo)
		_ = p.publishTerminalEvent(ctx, host, eventHostUpdated, map[string]any{
			"host":    updated,
			"refresh": true,
		})
		return p.refreshAndPublishSidebar(ctx, host)

	default:
		return nil
	}
}

func (p *sshPlugin) handleSidebarHostClick(
	ctx context.Context,
	host *pluginsdk.Host,
	hostID string,
	txt sshTexts,
) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	sessResp, err := host.SSH().ListSessions(ctx)
	if err == nil {
		for _, sess := range sessResp.Sessions {
			if sess.HostID == hostID && sess.Connected {
				p.mu.Lock()
				p.activeConnID = sess.ConnectionID
				p.sidebarStatus = ""
				p.mu.Unlock()
				_ = p.publishTerminalEvent(ctx, host, eventFocusSession, map[string]any{
					"activeConnectionId": sess.ConnectionID,
					"refresh":            true,
				})
				return p.refreshAndPublishSidebar(ctx, host)
			}
		}
	}

	connResp, err := host.SSH().Connect(ctx, pluginapi.SSHConnectRequest{HostID: hostID})
	if err != nil {
		p.setSidebarStatus(err.Error(), uischema.ToneDanger)
		return p.publishCachedSidebar(ctx, host)
	}
	if connResp.HostKeyUnknown {
		p.setSidebarStatus(txt.msgHostKeyPrompt, uischema.ToneWarning)
		// 仅发送嵌套 hostKeyUnknown，严禁在顶层裸放 addr/fingerprint 造成视图误判。
		_ = p.publishTerminalEvent(ctx, host, eventHostKeyUnknown, map[string]any{
			"hostKeyUnknown": map[string]any{
				"hostId":      hostID,
				"addr":        connResp.Addr,
				"keyType":     connResp.KeyType,
				"fingerprint": connResp.Fingerprint,
			},
		})
		return p.publishCachedSidebar(ctx, host)
	}
	p.mu.Lock()
	p.activeConnID = connResp.Session.ConnectionID
	p.sidebarStatus = ""
	p.mu.Unlock()
	_ = p.publishTerminalEvent(ctx, host, eventConnected, map[string]any{
		"activeConnectionId": connResp.Session.ConnectionID,
		"session":            connResp.Session,
		"refresh":            true,
	})
	return p.refreshAndPublishSidebar(ctx, host)
}

func (p *sshPlugin) lookupSidebarHostID(key string) string {
	p.mu.Lock()
	id := p.sidebarHostByKey[key]
	p.mu.Unlock()
	return id
}

func (p *sshPlugin) setSettingsStatus(msg string, tone uischema.Tone) {
	p.mu.Lock()
	p.settingsStatus = msg
	p.settingsTone = tone
	p.mu.Unlock()
}

func (p *sshPlugin) setSidebarStatus(msg string, tone uischema.Tone) {
	p.mu.Lock()
	p.sidebarStatus = msg
	p.sidebarTone = tone
	p.mu.Unlock()
}
