// settings_actions.go 处理「设置 › 浏览器」（SecBrowser）与开始页链接条目的全部 ui.action 写回，
// 全部变更均经 CapBrowser/settings 原子落盘并刷新脱敏设置文档（绝不接触 Cookie 明文）。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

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

	if hasEv && (ev.Slot == uischema.SlotNativeSettings || ev.DocumentID == SettingsSlotID) {
		return p.handleSettingsAction(ctx, ev, targetHost)
	}
	if req.SlotID == SettingsSlotID || req.SurfaceID == SettingsSlotID {
		return p.handleSettingsAction(ctx, uischema.ActionEvent{ActionID: strings.TrimSpace(req.ActionID)}, targetHost)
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

func (p *browserPlugin) handleSettingsAction(
	ctx context.Context,
	ev uischema.ActionEvent,
	host *pluginsdk.Host,
) error {
	if host == nil {
		return nil
	}
	txt := textsForLocale(p.currentLocale(host))
	actID := strings.TrimSpace(ev.ActionID)
	cur := p.loadCachedSettings(ctx, host)

	switch {
	case actID == ctrlDefaultOpenLinks:
		if on, ok := readActionBool(ev.Values, ctrlDefaultOpenLinks); ok {
			cur.DefaultOpenLinks = on
			return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)
		}

	case actID == ctrlDefaultZoom:
		if opt, ok := readActionString(ev.Values, ctrlDefaultZoom); ok {
			if z, valid := parseZoomOption(opt); valid {
				cur.DefaultZoom = z
				return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)
			}
		}

	case actID == ctrlSearchEngine:
		if eng, ok := readActionString(ev.Values, ctrlSearchEngine); ok {
			cur.SearchEngine = eng
			return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)
		}

	case actID == actionSaveCustomSearch || actID == ctrlCustomSearchURL:
		rawTmpl, _ := readActionString(ev.Values, ctrlCustomSearchURL)
		trimmed := strings.TrimSpace(rawTmpl)
		replaced := strings.NewReplacer("%s", "q", "{query}", "q").Replace(trimmed)
		if trimmed == "" || !pluginapi.IsSafeHTTPURL(replaced) {
			p.setSettingsFeedback(txt.errInvalidCustomURL, uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		cur.SearchEngine = customEngineID
		cur.CustomSearchURL = trimmed
		return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)

	case actID == actionAddBookmark:
		rawURL, _ := readActionString(ev.Values, ctrlBookmarkURL)
		rawTitle, _ := readActionString(ev.Values, ctrlBookmarkTitle)
		u := strings.TrimSpace(rawURL)
		if !pluginapi.IsSafeHTTPURL(u) {
			p.setSettingsFeedback(txt.errInvalidURL, uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op: "add_bookmark",
			Bookmark: &pluginapi.BrowserBookmarkView{
				Title: sanitizeSingleLine(firstNonEmpty(rawTitle, u), pluginapi.MaxViewShortTextRunes),
				URL:   u,
			},
			GestureToken: strings.TrimSpace(ev.GestureToken),
		})
		if err != nil {
			p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		p.cacheSettings(resp.Settings)
		p.setSettingsFeedback(txt.msgBookmarkAdded, uischema.ToneSuccess)
		_ = p.publishPanelEvent(ctx, host, eventSurfaceSettingsUpdated, map[string]any{"refresh": true})
		return p.publishCachedSettings(ctx, host)

	case strings.HasPrefix(actID, prefixRemoveBookmark):
		p.mu.Lock()
		bmKey := p.bookmarkCtrlToKey[actID]
		p.mu.Unlock()
		if bmKey == "" {
			return nil
		}
		resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op:           "remove_bookmark",
			BookmarkKey:  bmKey,
			GestureToken: strings.TrimSpace(ev.GestureToken),
		})
		if err != nil {
			p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		p.cacheSettings(resp.Settings)
		p.setSettingsFeedback(txt.msgBookmarkRemoved, uischema.ToneSuccess)
		_ = p.publishPanelEvent(ctx, host, eventSurfaceSettingsUpdated, map[string]any{"refresh": true})
		return p.publishCachedSettings(ctx, host)

	case actID == ctrlChromeCookieSync:
		on, ok := readActionBool(ev.Values, ctrlChromeCookieSync)
		if !ok {
			return nil
		}
		if on && !cur.ChromeSyncConfirmed {
			// 开启同步前须先经用户显式二次确认，避免未确认即触发本机 Chrome 数据读取。
			p.mu.Lock()
			p.confirmSyncPending = true
			p.mu.Unlock()
			return p.publishCachedSettings(ctx, host)
		}
		cur.ChromeCookieSync = on
		cur.ChromeSyncConfirmed = on
		p.mu.Lock()
		p.confirmSyncPending = false
		p.mu.Unlock()
		return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)

	case actID == actionConfirmChromeSync:
		cur.ChromeCookieSync = true
		cur.ChromeSyncConfirmed = true
		p.mu.Lock()
		p.confirmSyncPending = false
		p.mu.Unlock()
		return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)

	case actID == actionCancelChromeSync:
		p.mu.Lock()
		p.confirmSyncPending = false
		p.mu.Unlock()
		return p.publishCachedSettings(ctx, host)

	case actID == ctrlChromeProfile:
		opt, ok := readActionString(ev.Values, ctrlChromeProfile)
		if !ok {
			return nil
		}
		p.mu.Lock()
		dir := p.profileOptToDir[opt]
		p.mu.Unlock()
		if opt == optProfileAuto {
			dir = ""
		}
		cur.ChromeProfile = dir
		return p.updateAndPublishSettings(ctx, host, cur, ev.GestureToken, txt.msgSettingsSaved)

	case actID == actionSyncChromeNow:
		resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op:           "sync_chrome",
			GestureToken: strings.TrimSpace(ev.GestureToken),
		})
		if err != nil {
			p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		p.cacheSettings(mergeSettingsResponse(cur, resp.Settings))
		p.setSettingsFeedback(txt.msgChromeSynced, uischema.ToneSuccess)
		return p.publishCachedSettings(ctx, host)

	case actID == actionRefreshProfiles:
		resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"})
		if err != nil {
			p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		p.cacheSettings(mergeSettingsResponse(cur, resp.Settings))
		p.setSettingsFeedback(txt.msgProfilesUpdated, uischema.ToneInfo)
		return p.publishCachedSettings(ctx, host)

	case actID == actionClearSiteData:
		p.mu.Lock()
		p.confirmClearPending = true
		p.mu.Unlock()
		return p.publishCachedSettings(ctx, host)

	case actID == actionCancelClearData:
		p.mu.Lock()
		p.confirmClearPending = false
		p.mu.Unlock()
		return p.publishCachedSettings(ctx, host)

	case actID == actionConfirmClearData:
		p.mu.Lock()
		p.confirmClearPending = false
		p.mu.Unlock()
		resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
			Op:           "clear_site_data",
			GestureToken: strings.TrimSpace(ev.GestureToken),
		})
		if err != nil {
			p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
			return p.publishCachedSettings(ctx, host)
		}
		p.cacheSettings(mergeSettingsResponse(cur, resp.Settings))
		p.setSettingsFeedback(txt.msgSiteDataCleared, uischema.ToneSuccess)
		return p.publishCachedSettings(ctx, host)
	}
	return nil
}

func mergeSettingsResponse(base, resp pluginapi.BrowserSettingsView) pluginapi.BrowserSettingsView {
	if strings.TrimSpace(resp.SearchEngine) != "" || resp.DefaultZoom > 0 || len(resp.Bookmarks) > 0 {
		merged := normalizeSettingsView(resp)
		if len(merged.ChromeProfiles) == 0 && len(base.ChromeProfiles) > 0 {
			merged.ChromeProfiles = base.ChromeProfiles
		}
		if merged.ChromeSyncStatus == nil && base.ChromeSyncStatus != nil {
			merged.ChromeSyncStatus = base.ChromeSyncStatus
		}
		return merged
	}
	merged := normalizeSettingsView(base)
	if len(resp.ChromeProfiles) > 0 {
		merged.ChromeProfiles = resp.ChromeProfiles
	}
	if resp.ChromeSyncStatus != nil {
		merged.ChromeSyncStatus = resp.ChromeSyncStatus
	}
	return merged
}

func (p *browserPlugin) updateAndPublishSettings(
	ctx context.Context,
	host *pluginsdk.Host,
	next pluginapi.BrowserSettingsView,
	gestureToken, okMsg string,
) error {
	norm := normalizeSettingsView(next)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &norm,
		GestureToken: strings.TrimSpace(gestureToken),
	})
	if err != nil {
		p.setSettingsFeedback(err.Error(), uischema.ToneDanger)
		return p.publishCachedSettings(ctx, host)
	}
	p.cacheSettings(resp.Settings)
	p.setSettingsFeedback(okMsg, uischema.ToneSuccess)
	_ = p.publishPanelEvent(ctx, host, eventSurfaceSettingsUpdated, map[string]any{"refresh": true})
	return p.publishCachedSettings(ctx, host)
}

func (p *browserPlugin) setSettingsFeedback(msg string, tone uischema.Tone) {
	p.mu.Lock()
	p.settingsStatus = msg
	p.settingsTone = tone
	p.mu.Unlock()
}

func zoomOptionID(z float64) string {
	return fmt.Sprintf("zoom_%d", int(math.Round(z*100)))
}

func parseZoomOption(opt string) (float64, bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(opt), "zoom_")
	if !ok {
		return 0, false
	}
	var pct int
	if _, err := fmt.Sscanf(raw, "%d", &pct); err != nil || pct < 50 || pct > 200 {
		return 0, false
	}
	return float64(pct) / 100.0, true
}

func readActionString(values map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func readActionBool(values map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, false
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return false, false
	}
	return b, true
}
