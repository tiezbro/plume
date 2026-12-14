// texts.go 定义 plume.browser 纯契约插件的中英文双语界面文案（设置项、命令、开始页与状态反馈）。
package browser

import (
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type browserTexts struct {
	english             bool
	panelTitle          string
	settingsTitle       string
	settingsSubtitle    string
	cmdOpenTitle        string
	cmdOpenDesc         string
	cmdNewTabTitle      string
	cmdNewTabDesc       string
	badgeOneTab         string
	msgOpenedPage       string
	msgNewTabOpened     string
	msgPanelOpened      string
	defaultOpenLabel    string
	defaultZoomLabel    string
	searchEngineLabel   string
	searchCustomOpt     string
	customURLLabel      string
	customURLHolder     string
	saveCustomBtn       string
	bookmarksDivider    string
	bookmarkTitleLabel  string
	bookmarkTitleHolder string
	bookmarkURLLabel    string
	bookmarkURLHolder   string
	bookmarkAddBtn      string
	bookmarkRemoveBtn   string
	bookmarkEmptyHint   string
	chromeDivider       string
	chromeSyncLabel     string
	chromeConfirmTitle  string
	chromeConfirmBody   string
	chromeConfirmBtn    string
	chromeCancelBtn     string
	chromeProfileLabel  string
	chromeProfileAuto   string
	chromeStatusKey     string
	chromeSyncNowBtn    string
	chromeRefreshBtn    string
	chromeUnsupported   string
	chromeFDANeeded     string
	chromePaused        string
	chromeDisabled      string
	clearDataDivider    string
	clearDataBtn        string
	clearConfirmTitle   string
	clearConfirmBody    string
	clearConfirmBtn     string
	msgSettingsSaved    string
	msgBookmarkAdded    string
	msgBookmarkRemoved  string
	msgChromeSynced     string
	msgProfilesUpdated  string
	msgSiteDataCleared  string
	errInvalidURL       string
	errInvalidCustomURL string
}

func textsForLocale(locale string) browserTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return browserTexts{
			english:             true,
			panelTitle:          "Browser",
			settingsTitle:       "Browser",
			settingsSubtitle:    "Link routing, zoom, search engine, bookmarks, and macOS Chrome one-way cookie sync",
			cmdOpenTitle:        "Open Browser",
			cmdOpenDesc:         "Open or focus the built-in browser panel",
			cmdNewTabTitle:      "New Browser Tab",
			cmdNewTabDesc:       "Open a new tab in the built-in browser",
			badgeOneTab:         "1 tab",
			msgOpenedPage:       "Opened in built-in browser:",
			msgNewTabOpened:     "Opened a new browser tab.",
			msgPanelOpened:      "Opened the built-in browser panel.",
			defaultOpenLabel:    "Open http/https links in built-in browser by default",
			defaultZoomLabel:    "Default Zoom",
			searchEngineLabel:   "Search Engine",
			searchCustomOpt:     "Custom URL",
			customURLLabel:      "Custom Search URL Template",
			customURLHolder:     "https://example.com/search?q=%s",
			saveCustomBtn:       "Save Template",
			bookmarksDivider:    "Bookmarks",
			bookmarkTitleLabel:  "Bookmark Title",
			bookmarkTitleHolder: "Title (optional)",
			bookmarkURLLabel:    "Bookmark URL",
			bookmarkURLHolder:   "https://example.com",
			bookmarkAddBtn:      "Add Bookmark",
			bookmarkRemoveBtn:   "Remove",
			bookmarkEmptyHint:   "No bookmarks saved yet.",
			chromeDivider:       "Chrome Cookie One-Way Sync (macOS)",
			chromeSyncLabel:     "Enable one-way Chrome login state sync",
			chromeConfirmTitle:  "Confirm Chrome Cookie Sync",
			chromeConfirmBody:   "Plume will copy cookies one-way from the selected local Chrome profile into its isolated browser partition. Cookie values are never written to logs or plugin memory.",
			chromeConfirmBtn:    "Allow Sync",
			chromeCancelBtn:     "Cancel",
			chromeProfileLabel:  "Chrome Profile",
			chromeProfileAuto:   "Auto-detect active profile",
			chromeStatusKey:     "Sync Status",
			chromeSyncNowBtn:    "Sync Now",
			chromeRefreshBtn:    "Refresh Profiles",
			chromeUnsupported:   "Available on macOS only",
			chromeFDANeeded:     "Full Disk Access required in macOS Privacy settings",
			chromePaused:        "Sync paused",
			chromeDisabled:      "Disabled",
			clearDataDivider:    "Site Data",
			clearDataBtn:        "Clear Browser Site Data",
			clearConfirmTitle:   "Clear All Browser Site Data?",
			clearConfirmBody:    "This removes cookies, cache, and local storage inside Plume's isolated browser partition.",
			clearConfirmBtn:     "Confirm Clear",
			msgSettingsSaved:    "Browser settings saved.",
			msgBookmarkAdded:    "Bookmark saved.",
			msgBookmarkRemoved:  "Bookmark removed.",
			msgChromeSynced:     "Chrome cookie sync triggered.",
			msgProfilesUpdated:  "Chrome profiles refreshed.",
			msgSiteDataCleared:  "Browser site data cleared.",
			errInvalidURL:       "Please enter a valid http:// or https:// URL.",
			errInvalidCustomURL: "Custom search URL must be a valid http:// or https:// template.",
		}
	}
	return browserTexts{
		english:             false,
		panelTitle:          "浏览器",
		settingsTitle:       "浏览器",
		settingsSubtitle:    "默认外链分流、缩放、搜索引擎、书签与 macOS Chrome 登录态单向同步",
		cmdOpenTitle:        "打开内置浏览器",
		cmdOpenDesc:         "打开或聚焦右侧内置浏览器面板",
		cmdNewTabTitle:      "新建浏览器标签",
		cmdNewTabDesc:       "在内置浏览器中新建标签页",
		badgeOneTab:         "1 个标签",
		msgOpenedPage:       "已在内置浏览器打开：",
		msgNewTabOpened:     "已新建浏览器标签页。",
		msgPanelOpened:      "已展开内置浏览器面板。",
		defaultOpenLabel:    "默认在内置浏览器中打开 http/https 外链",
		defaultZoomLabel:    "默认缩放",
		searchEngineLabel:   "搜索引擎",
		searchCustomOpt:     "自定义 URL",
		customURLLabel:      "自定义搜索模板",
		customURLHolder:     "https://example.com/search?q=%s",
		saveCustomBtn:       "保存模板",
		bookmarksDivider:    "书签管理",
		bookmarkTitleLabel:  "书签标题",
		bookmarkTitleHolder: "标题（可选）",
		bookmarkURLLabel:    "书签网址",
		bookmarkURLHolder:   "https://example.com",
		bookmarkAddBtn:      "添加书签",
		bookmarkRemoveBtn:   "删除",
		bookmarkEmptyHint:   "尚未收藏任何书签。",
		chromeDivider:       "Chrome 登录态单向同步（macOS）",
		chromeSyncLabel:     "启用 macOS Chrome Cookie 单向同步",
		chromeConfirmTitle:  "确认开启 Chrome 登录态同步",
		chromeConfirmBody:   "仅将所选本地 Chrome 配置中的登录态单向同步至 Plume 独立浏览器分区，绝不回写 Chrome，也不在日志或插件侧保留任何 Cookie 明文。",
		chromeConfirmBtn:    "允许同步",
		chromeCancelBtn:     "取消",
		chromeProfileLabel:  "Chrome 配置目录",
		chromeProfileAuto:   "自动识别活跃配置",
		chromeStatusKey:     "同步状态",
		chromeSyncNowBtn:    "立即同步",
		chromeRefreshBtn:    "刷新配置",
		chromeUnsupported:   "仅支持 macOS 平台",
		chromeFDANeeded:     "需要在 macOS 系统设置中授予完全磁盘访问权限",
		chromePaused:        "同步已暂停",
		chromeDisabled:      "未启用",
		clearDataDivider:    "站点数据",
		clearDataBtn:        "清除内置浏览器站点数据",
		clearConfirmTitle:   "确认清除全部站点数据？",
		clearConfirmBody:    "将清空 Plume 独立浏览器分区内的 Cookie、缓存与本地存储，不影响外部浏览器。",
		clearConfirmBtn:     "确认清除",
		msgSettingsSaved:    "浏览器设置已保存。",
		msgBookmarkAdded:    "书签已添加。",
		msgBookmarkRemoved:  "书签已删除。",
		msgChromeSynced:     "已触发 Chrome 登录态单向同步。",
		msgProfilesUpdated:  "已刷新 Chrome 配置列表。",
		msgSiteDataCleared:  "已清除内置浏览器站点数据。",
		errInvalidURL:       "请输入合法的 http:// 或 https:// 网址。",
		errInvalidCustomURL: "自定义搜索模板必须为合法的 http:// 或 https:// 网址。",
	}
}

func formatChromeSyncStatusText(txt browserTexts, st *pluginapi.BrowserChromeSyncStatusView) string {
	if st == nil {
		return txt.chromeDisabled
	}
	if !st.Supported {
		return txt.chromeUnsupported
	}
	if st.NeedsFDA {
		return txt.chromeFDANeeded
	}
	if !st.Enabled {
		if msg := sanitizeSingleLine(st.LastErrMessage, 160); msg != "" {
			return msg
		}
		return txt.chromeDisabled
	}
	if st.Paused {
		if msg := sanitizeSingleLine(st.LastErrMessage, 160); msg != "" {
			return txt.chromePaused + " (" + msg + ")"
		}
		return txt.chromePaused
	}
	if txt.english {
		base := fmt.Sprintf("Synced %d entries", st.SyncedCount)
		if st.SkippedPart > 0 {
			base += fmt.Sprintf(" (%d partitioned skipped)", st.SkippedPart)
		}
		if st.ActiveProfile != "" {
			base += " · " + st.ActiveProfile
		}
		return base
	}
	base := fmt.Sprintf("已同步 %d 项", st.SyncedCount)
	if st.SkippedPart > 0 {
		base += fmt.Sprintf("（跳过分区项 %d）", st.SkippedPart)
	}
	if st.ActiveProfile != "" {
		base += " · " + st.ActiveProfile
	}
	return base
}
