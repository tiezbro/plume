// settings_doc.go 构造「设置 › 浏览器」（SecBrowser）原生轻槽位文档并缓存脱敏配置视图。
// 交互写回处理拆分在 settings_actions.go，全流程仅经 CapBrowser/settings 通信且绝不接触 Cookie 明文。
package browser

import (
	"context"
	"fmt"
	"math"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	ctrlDefaultOpenLinks     = "default_open_links"
	ctrlDefaultZoom          = "default_zoom"
	ctrlSearchEngine         = "search_engine"
	ctrlCustomSearchURL      = "custom_search_url"
	actionSaveCustomSearch   = "save_custom_search"
	ctrlBookmarkTitle        = "bookmark_title"
	ctrlBookmarkURL          = "bookmark_url"
	actionAddBookmark        = "add_bookmark"
	prefixRemoveBookmark     = "bm_rm_"
	ctrlChromeCookieSync     = "chrome_cookie_sync"
	actionConfirmChromeSync  = "confirm_chrome_sync"
	actionCancelChromeSync   = "cancel_chrome_sync"
	ctrlChromeProfile        = "chrome_profile"
	actionSyncChromeNow      = "sync_chrome_now"
	actionRefreshProfiles    = "refresh_chrome_profiles"
	actionClearSiteData      = "clear_site_data"
	actionConfirmClearData   = "confirm_clear_site_data"
	actionCancelClearData    = "cancel_clear_site_data"
	optProfileAuto           = "prof_auto"
	maxRenderedSettingsLinks = 12
)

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

func (p *browserPlugin) refreshAndPublishSettings(ctx context.Context, host *pluginsdk.Host, fetchProfiles bool) error {
	if host == nil {
		return nil
	}
	if resp, err := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"}); err == nil {
		merged := normalizeSettingsView(resp.Settings)
		if fetchProfiles {
			if profResp, pErr := host.WebBrowser().Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"}); pErr == nil {
				if len(profResp.Settings.ChromeProfiles) > 0 {
					merged.ChromeProfiles = profResp.Settings.ChromeProfiles
				}
				if profResp.Settings.ChromeSyncStatus != nil {
					merged.ChromeSyncStatus = profResp.Settings.ChromeSyncStatus
				}
			}
		}
		p.cacheSettings(merged)
	}
	return p.publishCachedSettings(ctx, host)
}

func (p *browserPlugin) publishCachedSettings(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	p.mu.Lock()
	loc := p.locale
	st := normalizeSettingsView(p.settings)
	statusMsg := p.settingsStatus
	statusTone := p.settingsTone
	confirmSync := p.confirmSyncPending
	confirmClear := p.confirmClearPending
	p.mu.Unlock()

	doc, profOpts, bmKeys := buildBrowserSettingsDocument(loc, st, statusMsg, statusTone, confirmSync, confirmClear)

	p.mu.Lock()
	p.profileOptToDir = profOpts
	p.bookmarkCtrlToKey = bmKeys
	p.mu.Unlock()

	return p.publishDocument(ctx, host, SettingsSlotID, SettingsSlotID, doc)
}

func buildBrowserSettingsDocument(
	locale string,
	st pluginapi.BrowserSettingsView,
	statusMsg string,
	statusTone uischema.Tone,
	confirmSync bool,
	confirmClear bool,
) (uischema.Document, map[string]string, map[string]string) {
	txt := textsForLocale(locale)
	norm := normalizeSettingsView(st)
	profOpts := make(map[string]string)
	bmKeys := make(map[string]string)

	nodes := make([]uischema.Node, 0, 24)
	if msg := sanitizeSingleLine(statusMsg, uischema.MaxTextRunes); msg != "" {
		tone := statusTone
		if !tone.Valid() {
			tone = uischema.ToneInfo
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Text: msg,
			Tone: tone,
		})
	}

	nodes = append(nodes,
		uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             ctrlDefaultOpenLinks,
			Label:          txt.defaultOpenLabel,
			Value:          norm.DefaultOpenLinks,
			SubmitOnChange: true,
		},
		buildZoomSelectNode(txt, norm.DefaultZoom),
		buildSearchEngineSelectNode(txt, norm.SearchEngine),
	)

	if norm.SearchEngine == customEngineID || norm.CustomSearchURL != "" {
		nodes = append(nodes,
			uischema.Node{
				Kind:        uischema.NodeInput,
				ID:          ctrlCustomSearchURL,
				Label:       txt.customURLLabel,
				Value:       sanitizeSingleLine(norm.CustomSearchURL, uischema.MaxTextRunes),
				Placeholder: txt.customURLHolder,
			},
			uischema.Node{
				Kind:  uischema.NodeButton,
				ID:    actionSaveCustomSearch,
				Label: txt.saveCustomBtn,
				Style: uischema.StyleSecondary,
			},
		)
	}

	nodes = append(nodes, uischema.Node{Kind: uischema.NodeDivider, Label: txt.bookmarksDivider})
	nodes = append(nodes, buildBookmarksNodes(txt, norm.Bookmarks, bmKeys)...)

	nodes = append(nodes, uischema.Node{Kind: uischema.NodeDivider, Label: txt.chromeDivider})
	nodes = append(nodes, buildChromeSyncNodes(txt, norm, confirmSync, profOpts)...)

	nodes = append(nodes, uischema.Node{Kind: uischema.NodeDivider, Label: txt.clearDataDivider})
	if confirmClear {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeCallout,
			Title: txt.clearConfirmTitle,
			Text:  txt.clearConfirmBody,
			Tone:  uischema.ToneDanger,
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "center",
					Children: []uischema.Node{
						{
							Kind:            uischema.NodeButton,
							ID:              actionConfirmClearData,
							Label:           txt.clearConfirmBtn,
							Style:           uischema.StyleDanger,
							RequiresGesture: true,
						},
						{
							Kind:  uischema.NodeButton,
							ID:    actionCancelClearData,
							Label: txt.chromeCancelBtn,
							Style: uischema.StyleGhost,
						},
					},
				},
			},
		})
	} else {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeButton,
			ID:    actionClearSiteData,
			Label: txt.clearDataBtn,
			Style: uischema.StyleDanger,
		})
	}

	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            SettingsSlotID,
		Title:         txt.settingsTitle,
		Subtitle:      txt.settingsSubtitle,
		Priority:      browserSlotOrder,
		Icon:          browserIconName,
		Nodes:         nodes,
	}
	return doc, profOpts, bmKeys
}

func buildZoomSelectNode(txt browserTexts, curZoom float64) uischema.Node {
	opts := make([]uischema.Option, 0, len(builtinZoomLevels)+1)
	selected := zoomOptionID(curZoom)
	seen := false
	for _, z := range builtinZoomLevels {
		id := zoomOptionID(z)
		if id == selected {
			seen = true
		}
		opts = append(opts, uischema.Option{
			ID:    id,
			Label: fmt.Sprintf("%d%%", int(math.Round(z*100))),
		})
	}
	if !seen {
		opts = append(opts, uischema.Option{
			ID:    selected,
			Label: fmt.Sprintf("%d%%", int(math.Round(curZoom*100))),
		})
	}
	return uischema.Node{
		Kind:           uischema.NodeSelect,
		ID:             ctrlDefaultZoom,
		Label:          txt.defaultZoomLabel,
		Value:          selected,
		Options:        opts,
		SubmitOnChange: true,
	}
}

func buildSearchEngineSelectNode(txt browserTexts, engineID string) uischema.Node {
	opts := make([]uischema.Option, 0, 5)
	for _, eng := range builtinSearchEngines() {
		opts = append(opts, uischema.Option{ID: eng.ID, Label: eng.Name})
	}
	opts = append(opts, uischema.Option{ID: customEngineID, Label: txt.searchCustomOpt})
	return uischema.Node{
		Kind:           uischema.NodeSelect,
		ID:             ctrlSearchEngine,
		Label:          txt.searchEngineLabel,
		Value:          engineID,
		Options:        opts,
		SubmitOnChange: true,
	}
}

func buildBookmarksNodes(
	txt browserTexts,
	bookmarks []pluginapi.BrowserBookmarkView,
	bmKeys map[string]string,
) []uischema.Node {
	nodes := []uischema.Node{
		{
			Kind:        uischema.NodeInput,
			ID:          ctrlBookmarkTitle,
			Label:       txt.bookmarkTitleLabel,
			Value:       "",
			Placeholder: txt.bookmarkTitleHolder,
		},
		{
			Kind:        uischema.NodeInput,
			ID:          ctrlBookmarkURL,
			Label:       txt.bookmarkURLLabel,
			Value:       "",
			Placeholder: txt.bookmarkURLHolder,
		},
		{
			Kind:  uischema.NodeButton,
			ID:    actionAddBookmark,
			Label: txt.bookmarkAddBtn,
			Style: uischema.StyleSecondary,
		},
	}
	if len(bookmarks) == 0 {
		nodes = append(nodes, uischema.Node{Kind: uischema.NodeText, Text: txt.bookmarkEmptyHint, Muted: true})
		return nodes
	}

	limit := len(bookmarks)
	if limit > maxRenderedSettingsLinks {
		limit = maxRenderedSettingsLinks
	}
	for i := 0; i < limit; i++ {
		bm := bookmarks[i]
		key := firstNonEmpty(bm.ID, bm.URL)
		ctrlID := prefixRemoveBookmark + shortControlHash(key)
		if _, dup := bmKeys[ctrlID]; dup {
			continue
		}
		bmKeys[ctrlID] = key
		title := sanitizeSingleLine(firstNonEmpty(bm.Title, bm.URL), uischema.MaxLabelRunes)
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeKV,
					Key:   title,
					Value: sanitizeSingleLine(bm.URL, uischema.MaxTextRunes),
				},
				{
					Kind:  uischema.NodeButton,
					ID:    ctrlID,
					Label: txt.bookmarkRemoveBtn,
					Style: uischema.StyleGhost,
				},
			},
		})
	}
	return nodes
}

func buildChromeSyncNodes(
	txt browserTexts,
	st pluginapi.BrowserSettingsView,
	confirmSync bool,
	profOpts map[string]string,
) []uischema.Node {
	supported := st.ChromeSyncStatus == nil || st.ChromeSyncStatus.Supported
	nodes := []uischema.Node{
		{
			Kind:           uischema.NodeToggle,
			ID:             ctrlChromeCookieSync,
			Label:          txt.chromeSyncLabel,
			Value:          st.ChromeCookieSync && st.ChromeSyncConfirmed,
			Disabled:       !supported,
			SubmitOnChange: true,
		},
	}

	if confirmSync {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeCallout,
			Title: txt.chromeConfirmTitle,
			Text:  txt.chromeConfirmBody,
			Tone:  uischema.ToneWarning,
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "center",
					Children: []uischema.Node{
						{
							Kind:            uischema.NodeButton,
							ID:              actionConfirmChromeSync,
							Label:           txt.chromeConfirmBtn,
							Style:           uischema.StylePrimary,
							RequiresGesture: true,
						},
						{
							Kind:  uischema.NodeButton,
							ID:    actionCancelChromeSync,
							Label: txt.chromeCancelBtn,
							Style: uischema.StyleGhost,
						},
					},
				},
			},
		})
	}

	opts := []uischema.Option{{ID: optProfileAuto, Label: txt.chromeProfileAuto}}
	selected := optProfileAuto
	seen := map[string]struct{}{optProfileAuto: {}}
	for _, prof := range st.ChromeProfiles {
		if len(opts) >= uischema.MaxOptions {
			break
		}
		optID := "prof_" + shortControlHash(prof.Dir)
		if _, dup := seen[optID]; dup {
			continue
		}
		seen[optID] = struct{}{}
		profOpts[optID] = prof.Dir
		lbl := sanitizeSingleLine(firstNonEmpty(prof.DisplayName, prof.Dir), uischema.MaxLabelRunes)
		opts = append(opts, uischema.Option{ID: optID, Label: lbl})
		if prof.Dir == st.ChromeProfile {
			selected = optID
		}
	}
	if st.ChromeProfile != "" && selected == optProfileAuto && len(opts) < uischema.MaxOptions {
		optID := "prof_" + shortControlHash(st.ChromeProfile)
		profOpts[optID] = st.ChromeProfile
		opts = append(opts, uischema.Option{
			ID:    optID,
			Label: sanitizeSingleLine(st.ChromeProfile, uischema.MaxLabelRunes),
		})
		selected = optID
	}

	nodes = append(nodes,
		uischema.Node{
			Kind:           uischema.NodeSelect,
			ID:             ctrlChromeProfile,
			Label:          txt.chromeProfileLabel,
			Value:          selected,
			Options:        opts,
			Disabled:       !supported,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:  uischema.NodeKV,
			Key:   txt.chromeStatusKey,
			Value: sanitizeSingleLine(formatChromeSyncStatusText(txt, st.ChromeSyncStatus), uischema.MaxTextRunes),
		},
		uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Children: []uischema.Node{
				{
					Kind:            uischema.NodeButton,
					ID:              actionSyncChromeNow,
					Label:           txt.chromeSyncNowBtn,
					Style:           uischema.StyleSecondary,
					Disabled:        !supported || !st.ChromeCookieSync || !st.ChromeSyncConfirmed,
					RequiresGesture: true,
				},
				{
					Kind:     uischema.NodeButton,
					ID:       actionRefreshProfiles,
					Label:    txt.chromeRefreshBtn,
					Style:    uischema.StyleGhost,
					Disabled: !supported,
				},
			},
		},
	)
	return nodes
}
