// ui_actions.go 处理 plume.ssh 独立偏好设置（native_settings）表单保存与重置动作。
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

	actID := strings.TrimSpace(req.ActionID)
	if actID != "" && strings.HasPrefix(actID, "ssh_") {
		return p.handleSettingsAction(ctx, uischema.ActionEvent{ActionID: actID}, targetHost)
	}
	return nil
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
		hasPages := p.hasMountedPageLocked()
		p.mu.Unlock()

		if hasPages {
			_ = p.applyMetricsVisibility(ctx, host, vis)
			_ = p.publishTerminalEvent(ctx, host, eventSettingsUpdated, map[string]any{
				"terminalFontSize": next.TerminalFontSize,
			})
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
		hasPages := p.hasMountedPageLocked()
		p.mu.Unlock()

		if hasPages {
			_ = p.applyMetricsVisibility(ctx, host, vis)
			_ = p.publishTerminalEvent(ctx, host, eventSettingsUpdated, map[string]any{
				"terminalFontSize": next.TerminalFontSize,
			})
		}
		return p.publishSettings(ctx, host)

	default:
		return nil
	}
}

func (p *sshPlugin) setSettingsStatus(msg string, tone uischema.Tone) {
	p.mu.Lock()
	p.settingsStatus = msg
	p.settingsTone = tone
	p.mu.Unlock()
}
