// settings_rpc.go 实现 browser.settings 私有 ui.rpc 处理器（I26），
// 严格复用 pluginapi.WebBrowserSettingsRequest/Response 承载 7 项受控设置读写与敏感操作授权校验。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const rpcMethodBrowserSettings = "browser.settings"

func (p *browserPlugin) handleBrowserSettingsRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	in, err := decodeBrowserSettingsRequest(req.Args)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	switch in.Op {
	case "get":
		return p.rpcSettingsGet(ctx, host)
	case "list_profiles":
		return p.rpcSettingsListProfiles(ctx, host)
	case "update":
		return p.rpcSettingsUpdate(ctx, host, in)
	case "add_bookmark":
		return p.rpcSettingsAddBookmark(ctx, host, in)
	case "remove_bookmark":
		return p.rpcSettingsRemoveBookmark(ctx, host, in)
	case "sync_chrome":
		return p.rpcSettingsSyncChrome(ctx, host, in)
	case "clear_site_data":
		return p.rpcSettingsClearSiteData(ctx, host, in)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported browser.settings op")
	}
}

func decodeBrowserSettingsRequest(raw json.RawMessage) (pluginapi.WebBrowserSettingsRequest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return pluginapi.WebBrowserSettingsRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "browser.settings requires JSON args")
	}
	var in pluginapi.WebBrowserSettingsRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return pluginapi.WebBrowserSettingsRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid browser.settings args: "+err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return pluginapi.WebBrowserSettingsRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected trailing data in browser.settings args")
	}

	in.Op = strings.TrimSpace(in.Op)
	in.BookmarkKey = strings.TrimSpace(in.BookmarkKey)
	in.GestureToken = strings.TrimSpace(in.GestureToken)

	if in.Op == "add_bookmark" && in.Bookmark != nil {
		bm := *in.Bookmark
		bm.ID = strings.TrimSpace(bm.ID)
		bm.URL = strings.TrimSpace(bm.URL)
		bm.Title = sanitizeSingleLine(firstNonEmpty(bm.Title, bm.URL), pluginapi.MaxViewShortTextRunes)
		in.Bookmark = &bm
	}
	if in.Op == "update" && in.Settings != nil {
		st := *in.Settings
		st.SearchEngine = strings.TrimSpace(strings.ToLower(st.SearchEngine))
		st.CustomSearchURL = strings.TrimSpace(st.CustomSearchURL)
		st.ChromeProfile = strings.TrimSpace(st.ChromeProfile)
		in.Settings = &st
	}

	if err := in.Validate(); err != nil {
		return pluginapi.WebBrowserSettingsRequest{}, err
	}
	return in, nil
}

func isValidCustomSearchTemplate(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	replaced := strings.NewReplacer("%s", "q", "{query}", "q").Replace(trimmed)
	return len(trimmed) <= pluginapi.MaxViewURLLen && pluginapi.IsSafeHTTPURL(replaced)
}

func (p *browserPlugin) cachedSettingsSnapshot() pluginapi.BrowserSettingsView {
	p.mu.Lock()
	cur := p.settings
	p.mu.Unlock()
	return normalizeSettingsView(cur)
}

func (p *browserPlugin) loadCachedSettings(ctx context.Context, host *pluginsdk.Host) pluginapi.BrowserSettingsView {
	p.mu.Lock()
	loaded := p.settingsLoaded
	cur := p.settings
	p.mu.Unlock()
	if loaded || host == nil {
		return normalizeSettingsView(cur)
	}
	if resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"}); err == nil {
		p.cacheSettings(resp.Settings)
		return normalizeSettingsView(resp.Settings)
	}
	return normalizeSettingsView(cur)
}

func (p *browserPlugin) cacheSettings(st pluginapi.BrowserSettingsView) {
	norm := normalizeSettingsView(st)
	p.mu.Lock()
	p.settings = norm
	p.settingsLoaded = true
	p.mu.Unlock()
}

func (p *browserPlugin) refreshSettingsCache(ctx context.Context, host *pluginsdk.Host, fetchProfiles bool) {
	if host == nil {
		return
	}
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		return
	}
	merged := mergeSettingsResponse(p.cachedSettingsSnapshot(), resp.Settings)
	if fetchProfiles {
		if profResp, pErr := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"}); pErr == nil {
			merged = mergeSettingsResponse(merged, profResp.Settings)
		}
	}
	p.cacheSettings(merged)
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

func (p *browserPlugin) rpcSettingsGet(
	ctx context.Context,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(p.cachedSettingsSnapshot(), resp.Settings)
	p.cacheSettings(merged)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsListProfiles(
	ctx context.Context,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	cur := p.loadCachedSettings(ctx, host)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsUpdate(
	ctx context.Context,
	host *pluginsdk.Host,
	in pluginapi.WebBrowserSettingsRequest,
) (pluginapi.UIRPCResponse, error) {
	if in.Settings == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "update requires settings payload")
	}
	next := *in.Settings
	if next.CustomSearchURL != "" && !isValidCustomSearchTemplate(next.CustomSearchURL) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "customSearchUrl must be a valid http/https template")
	}

	cur := p.loadCachedSettings(ctx, host)
	// 开启 Chrome Cookie 单向同步必须同时携带显式用户确认与一次性宿主手势令牌，
	// 防止未经二次确认或后台静默调用触发本机 Chrome 数据读取。
	if next.ChromeCookieSync {
		if !next.ChromeSyncConfirmed {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "enabling chrome cookie sync requires explicit confirmation")
		}
		if !cur.ChromeCookieSync && in.GestureToken == "" {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "enabling chrome cookie sync requires user gesture token")
		}
	} else {
		next.ChromeSyncConfirmed = false
	}

	norm := normalizeSettingsView(next)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &norm,
		GestureToken: in.GestureToken,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	p.broadcastSettingsMutation(ctx, host)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsAddBookmark(
	ctx context.Context,
	host *pluginsdk.Host,
	in pluginapi.WebBrowserSettingsRequest,
) (pluginapi.UIRPCResponse, error) {
	if in.Bookmark == nil || !pluginapi.IsSafeHTTPURL(in.Bookmark.URL) {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark requires valid http/https URL")
	}
	cur := p.loadCachedSettings(ctx, host)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "add_bookmark",
		Bookmark:     in.Bookmark,
		GestureToken: in.GestureToken,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	p.broadcastSettingsMutation(ctx, host)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsRemoveBookmark(
	ctx context.Context,
	host *pluginsdk.Host,
	in pluginapi.WebBrowserSettingsRequest,
) (pluginapi.UIRPCResponse, error) {
	if in.BookmarkKey == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remove_bookmark requires non-empty bookmarkKey")
	}
	cur := p.loadCachedSettings(ctx, host)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "remove_bookmark",
		BookmarkKey:  in.BookmarkKey,
		GestureToken: in.GestureToken,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	p.broadcastSettingsMutation(ctx, host)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsSyncChrome(
	ctx context.Context,
	host *pluginsdk.Host,
	in pluginapi.WebBrowserSettingsRequest,
) (pluginapi.UIRPCResponse, error) {
	if in.GestureToken == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "sync_chrome requires user gesture token")
	}
	cur := p.loadCachedSettings(ctx, host)
	if !cur.ChromeCookieSync || !cur.ChromeSyncConfirmed {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "chrome cookie sync requires enabled and confirmed state")
	}
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: in.GestureToken,
	})
	if err != nil {
		// 同步失败时宿主 ChromeSyncer 可能已转入 Paused/NeedsFDA 状态；尽力重查并广播刷新，同时原样回传错误。
		if latest, getErr := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"}); getErr == nil {
			p.cacheSettings(mergeSettingsResponse(cur, latest.Settings))
			p.broadcastSettingsMutation(ctx, host)
		}
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	p.broadcastSettingsMutation(ctx, host)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) rpcSettingsClearSiteData(
	ctx context.Context,
	host *pluginsdk.Host,
	in pluginapi.WebBrowserSettingsRequest,
) (pluginapi.UIRPCResponse, error) {
	if in.GestureToken == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "clear_site_data requires user gesture token")
	}
	cur := p.loadCachedSettings(ctx, host)
	resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{
		Op:           "clear_site_data",
		GestureToken: in.GestureToken,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	merged := mergeSettingsResponse(cur, resp.Settings)
	p.cacheSettings(merged)
	p.broadcastSettingsMutation(ctx, host)
	return encodeBrowserSettingsResponse(merged)
}

func (p *browserPlugin) broadcastSettingsMutation(ctx context.Context, host *pluginsdk.Host) {
	_ = p.publishPanelEvent(ctx, host, eventSurfaceSettingsUpdated, map[string]any{"refresh": true})
}

func encodeBrowserSettingsResponse(st pluginapi.BrowserSettingsView) (pluginapi.UIRPCResponse, error) {
	out := pluginapi.WebBrowserSettingsResponse{Settings: normalizeSettingsView(st)}
	if err := out.Validate(); err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, err.Error())
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode browser.settings response")
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}
