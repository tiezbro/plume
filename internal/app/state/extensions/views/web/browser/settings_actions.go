// settings_actions.go 实现 V24 浏览器设置页的全部异步 RPC 动作：配置读写与失败回滚、
// 自定义搜索引擎校验提交、书签增删与跳转、Chrome 同步手势确认与 FDA 权限引导、站点数据清理。
package browser

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
)

func (st *browserSettingsState) callSettingsRPC(
	req pluginapi.WebBrowserSettingsRequest,
	onSuccess func(pluginapi.BrowserSettingsView),
	onError func(error),
) {
	if st.disposed || st.view.Call == nil {
		return
	}
	args, err := json.Marshal(req)
	if err != nil {
		if onError != nil {
			onError(err)
		}
		return
	}
	st.reqGen++
	gen := st.reqGen
	st.busySig.Set(true)
	st.view.Call(browserSettingsRPCMethod, args, func(raw json.RawMessage, callErr error) {
		if st.disposed {
			return
		}
		if gen == st.reqGen {
			st.busySig.Set(false)
		}
		if callErr != nil {
			if onError != nil {
				onError(callErr)
			}
			return
		}
		var resp pluginapi.WebBrowserSettingsResponse
		if decErr := json.Unmarshal(raw, &resp); decErr != nil {
			if onError != nil {
				onError(decErr)
			}
			return
		}
		if onSuccess != nil {
			onSuccess(resp.Settings)
		}
	})
}

func (st *browserSettingsState) loadSettings(fetchProfiles bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{Op: "get"}, func(got pluginapi.BrowserSettingsView) {
		st.applyAuthoritative(got)
		if fetchProfiles && !st.profilesChecked && st.chromeSyncSupported() && len(st.settings.ChromeProfiles) == 0 {
			st.profilesChecked = true
			st.loadProfiles(false)
		}
	}, func(err error) {
		st.setNotice(feedback.NoticeDanger, err.Error())
	})
}

func (st *browserSettingsState) loadProfiles(reportErr bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"}, func(got pluginapi.BrowserSettingsView) {
		st.profilesChecked = true
		st.applyAuthoritative(got)
	}, func(err error) {
		if reportErr {
			st.setNotice(feedback.NoticeDanger, err.Error())
		}
	})
}

func (st *browserSettingsState) updateSettings(next pluginapi.BrowserSettingsView, gestureToken string, onFail func(error)) {
	prev := st.settings
	st.clearNotice()
	cp := normalizeBrowserSettingsSnapshot(next)
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &cp,
		GestureToken: strings.TrimSpace(gestureToken),
	}, func(got pluginapi.BrowserSettingsView) {
		st.applyAuthoritative(got)
	}, func(err error) {
		st.applyAuthoritative(prev)
		if onFail != nil {
			onFail(err)
			return
		}
		st.setNotice(feedback.NoticeDanger, err.Error())
	})
}

func (st *browserSettingsState) setDefaultOpenLinks(on bool) {
	next := st.settings
	next.DefaultOpenLinks = on
	st.updateSettings(next, "", nil)
}

func (st *browserSettingsState) setSearchEngine(id string) {
	st.setEngineMenuOpen(false)
	next := st.settings
	next.SearchEngine = id
	st.updateSettings(next, "", nil)
}

func (st *browserSettingsState) setDefaultZoom(zoom float64) {
	st.setZoomMenuOpen(false)
	next := st.settings
	next.DefaultZoom = zoom
	st.updateSettings(next, "", nil)
}

func (st *browserSettingsState) setChromeProfile(dir string) {
	st.setProfileMenuOpen(false)
	next := st.settings
	next.ChromeProfile = strings.TrimSpace(dir)
	st.updateSettings(next, "", nil)
}

func (st *browserSettingsState) commitCustomSearchURL(raw string) {
	trimmed := strings.TrimSpace(raw)
	if !settingsValidCustomSearchURL(trimmed) {
		st.customErrSig.Set(locales.BrowserSettingsInvalidCustomSearchUrl())
		return
	}
	st.customErrSig.Set("")
	next := st.settings
	next.SearchEngine = browserSettingsCustomEngineID
	next.CustomSearchURL = trimmed
	st.clearNotice()
	cp := normalizeBrowserSettingsSnapshot(next)
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &cp,
	}, func(got pluginapi.BrowserSettingsView) {
		st.customDirty = false
		st.customErrSig.Set("")
		st.applyAuthoritative(got)
	}, func(err error) {
		st.customErrSig.Set(err.Error())
	})
}

func (st *browserSettingsState) callBookmarksRPC(
	req map[string]any,
	readOnly bool,
	onSuccess func([]browserBookmark, uint64),
	onError func(error),
) {
	if st.disposed || st.view.Call == nil {
		return
	}
	args, err := json.Marshal(req)
	if err != nil {
		if onError != nil {
			onError(err)
		}
		return
	}
	var readGen uint64
	if readOnly {
		st.bookmarksGen++
		readGen = st.bookmarksGen
	}
	st.view.Call(panelRPCBookmarks, args, func(raw json.RawMessage, callErr error) {
		if st.disposed {
			return
		}
		if readOnly && readGen != st.bookmarksGen {
			return
		}
		if callErr != nil {
			if onError != nil {
				onError(callErr)
			}
			return
		}
		var resp struct {
			Version   uint64            `json:"version,omitempty"`
			Bookmarks []browserBookmark `json:"bookmarks"`
		}
		if decErr := json.Unmarshal(raw, &resp); decErr != nil {
			if onError != nil {
				onError(decErr)
			}
			return
		}
		if onSuccess != nil {
			onSuccess(resp.Bookmarks, resp.Version)
		}
	})
}

func (st *browserSettingsState) loadBookmarks() {
	st.callBookmarksRPC(map[string]any{"op": "list"}, true, func(got []browserBookmark, ver uint64) {
		st.applyBookmarks(got, ver, false)
	}, nil)
}

func (st *browserSettingsState) addBookmark() {
	titleDraft := strings.TrimSpace(st.newBookmarkTitleSig.Peek())
	urlDraft := strings.TrimSpace(st.newBookmarkURLSig.Peek())
	if !pluginapi.IsSafeHTTPURL(urlDraft) {
		st.bookmarkErrSig.Set(locales.BrowserSettingsInvalidBookmarkUrl())
		return
	}
	st.bookmarkErrSig.Set("")
	st.clearNotice()
	// 留空标题直接透传给后端，确保已存在书签保留原自定义标题、新建书签由后端回退为 URL。
	st.callBookmarksRPC(map[string]any{
		"op": "add",
		"bookmark": browserBookmark{
			Title: titleDraft,
			URL:   urlDraft,
		},
	}, false, func(got []browserBookmark, ver uint64) {
		st.newBookmarkTitleSig.Set("")
		st.newBookmarkURLSig.Set("")
		st.bookmarkErrSig.Set("")
		st.applyBookmarks(got, ver, true)
	}, func(err error) {
		st.bookmarkErrSig.Set(err.Error())
	})
}

func (st *browserSettingsState) removeBookmark(key string) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return
	}
	st.clearNotice()
	st.callBookmarksRPC(map[string]any{
		"op":          "remove",
		"bookmarkKey": trimmed,
	}, false, func(got []browserBookmark, ver uint64) {
		st.applyBookmarks(got, ver, true)
	}, func(err error) {
		st.setNotice(feedback.NoticeDanger, err.Error())
	})
}

type settingsLinkOpenResult struct {
	Handled bool   `json:"handled"`
	Error   string `json:"error,omitempty"`
}

func (st *browserSettingsState) openBookmark(rawURL string) {
	u := strings.TrimSpace(rawURL)
	if !pluginapi.IsSafeHTTPURL(u) {
		st.bookmarkErrSig.Set(locales.BrowserSettingsInvalidBookmarkUrl())
		return
	}
	if st.disposed || st.view.Call == nil {
		return
	}
	st.clearNotice()
	var tok string
	if st.view.Gesture != nil {
		// 书签跳转在后端触发 HostActionOpenPanel(browser-panel)；按分层规范不引入 pkg/uischema，直接使用其契约动作名 "openPanel"。
		issued, err := st.view.Gesture(hostActionOpenPanel, browserPanelSlotID)
		if err != nil {
			st.setNotice(feedback.NoticeDanger, err.Error())
			return
		}
		tok = strings.TrimSpace(issued)
	}
	payload, err := json.Marshal(map[string]any{
		"url":          u,
		"sessionId":    strings.TrimSpace(st.view.SessionID),
		"gestureToken": tok,
	})
	if err != nil {
		return
	}
	st.view.Call(browserSettingsLinkOpenMethod, payload, func(raw json.RawMessage, callErr error) {
		if st.disposed {
			return
		}
		if callErr != nil {
			st.setNotice(feedback.NoticeDanger, callErr.Error())
			return
		}
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			var res settingsLinkOpenResult
			if json.Unmarshal(trimmed, &res) == nil && strings.TrimSpace(res.Error) != "" {
				st.setNotice(feedback.NoticeDanger, res.Error)
			}
		}
	})
}

func (st *browserSettingsState) issueRequiredGesture(actionID string) (string, error) {
	if st.view.Gesture == nil {
		return "", errors.New(locales.BrowserSettingsGestureRequired())
	}
	tok, err := st.view.Gesture(actionID, browserSettingsSlotID)
	if err != nil {
		return "", err
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", errors.New(locales.BrowserSettingsGestureRequired())
	}
	return tok, nil
}

func (st *browserSettingsState) confirmEnableChromeSync() {
	st.syncConfirmOpenSig.Set(false)
	tok, err := st.issueRequiredGesture("confirm_chrome_sync")
	if err != nil {
		st.chromeSyncSig.Set(false)
		st.setNotice(feedback.NoticeDanger, err.Error())
		return
	}
	next := st.settings
	next.ChromeCookieSync = true
	next.ChromeSyncConfirmed = true
	st.updateSettings(next, tok, func(saveErr error) {
		st.chromeSyncSig.Set(false)
		st.setNotice(feedback.NoticeDanger, saveErr.Error())
	})
}

func (st *browserSettingsState) disableChromeSync() {
	st.syncConfirmOpenSig.Set(false)
	next := st.settings
	next.ChromeCookieSync = false
	next.ChromeSyncConfirmed = false
	st.updateSettings(next, "", nil)
}

func (st *browserSettingsState) syncChromeNow() {
	if !st.settings.ChromeSyncConfirmed {
		st.setSyncConfirmOpen(true)
		return
	}
	tok, err := st.issueRequiredGesture("sync_chrome")
	if err != nil {
		st.setNotice(feedback.NoticeDanger, err.Error())
		return
	}
	st.clearNotice()
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: tok,
	}, func(got pluginapi.BrowserSettingsView) {
		st.applyAuthoritative(got)
	}, func(syncErr error) {
		st.setNotice(feedback.NoticeWarning, syncErr.Error())
		st.loadSettings(false)
	})
}

func (st *browserSettingsState) confirmClearSiteData() {
	st.clearConfirmOpenSig.Set(false)
	tok, err := st.issueRequiredGesture("clear_site_data")
	if err != nil {
		st.setNotice(feedback.NoticeDanger, err.Error())
		return
	}
	st.clearNotice()
	st.callSettingsRPC(pluginapi.WebBrowserSettingsRequest{
		Op:           "clear_site_data",
		GestureToken: tok,
	}, func(got pluginapi.BrowserSettingsView) {
		st.applyAuthoritative(got)
		st.setNotice(feedback.NoticeSuccess, locales.BrowserSettingsClearDataDone())
	}, func(clearErr error) {
		st.setNotice(feedback.NoticeDanger, clearErr.Error())
	})
}

func (st *browserSettingsState) openFDAGuide() {
	if st.disposed {
		return
	}
	runCtx := st.lifeCtx
	uiCtx := st.uiCtx
	// 因为 permissionflow.Guide 会阻塞等待系统授权界面返回，所以必须放后台协程并经 uiCtx.Post 回传主线程。
	go func() {
		if _, err := permissionflow.Guide(runCtx, permissionflow.FullDiskAccess, permissionflow.GuideOptions{}); err != nil && runCtx.Err() == nil {
			if uiCtx != nil {
				uiCtx.Post(func() {
					if !st.disposed {
						st.setNotice(feedback.NoticeWarning, locales.BrowserSettingsChromePaused())
					}
				})
			}
		}
	}()
}
