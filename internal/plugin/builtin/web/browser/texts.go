// texts.go 定义 plume.browser 纯契约插件的中英文双语界面文案（命令、开始页与状态反馈）。
package browser

import "strings"

type browserTexts struct {
	english            bool
	panelTitle         string
	cmdOpenTitle       string
	cmdOpenDesc        string
	cmdNewTabTitle     string
	cmdNewTabDesc      string
	cmdDevToolsTitle   string
	cmdDevToolsDesc    string
	cmdSettingsTitle   string
	cmdSettingsDesc    string
	badgeOneTab        string
	msgOpenedPage      string
	msgNewTabOpened    string
	msgPanelOpened     string
	msgDevToolsToggled string
	msgSettingsOpened  string
	msgInspectSent     string
}

func textsForLocale(locale string) browserTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return browserTexts{
			english:            true,
			panelTitle:         "Browser",
			cmdOpenTitle:       "Open Browser",
			cmdOpenDesc:        "Open or focus the built-in browser panel",
			cmdNewTabTitle:     "New Browser Tab",
			cmdNewTabDesc:      "Open a new tab in the built-in browser",
			cmdDevToolsTitle:   "Toggle browser DevTools",
			cmdDevToolsDesc:    "Toggle DevTools for the active built-in browser tab",
			cmdSettingsTitle:   "Open browser settings",
			cmdSettingsDesc:    "Open built-in browser settings",
			badgeOneTab:        "1 tab",
			msgOpenedPage:      "Opened in built-in browser:",
			msgNewTabOpened:    "Opened a new browser tab.",
			msgPanelOpened:     "Opened the built-in browser panel.",
			msgDevToolsToggled: "Toggled browser DevTools.",
			msgSettingsOpened:  "Opened browser settings.",
			msgInspectSent:     "Element context and screenshot added to draft",
		}
	}
	return browserTexts{
		english:            false,
		panelTitle:         "浏览器",
		cmdOpenTitle:       "打开内置浏览器",
		cmdOpenDesc:        "打开或聚焦右侧内置浏览器面板",
		cmdNewTabTitle:     "新建浏览器标签",
		cmdNewTabDesc:      "在内置浏览器中新建标签页",
		cmdDevToolsTitle:   "切换浏览器开发者工具",
		cmdDevToolsDesc:    "切换当前内置浏览器标签页的开发者工具",
		cmdSettingsTitle:   "打开浏览器设置",
		cmdSettingsDesc:    "打开内置浏览器设置页",
		badgeOneTab:        "1 个标签",
		msgOpenedPage:      "已在内置浏览器打开：",
		msgNewTabOpened:    "已新建浏览器标签页。",
		msgPanelOpened:     "已展开内置浏览器面板。",
		msgDevToolsToggled: "已切换浏览器开发者工具。",
		msgSettingsOpened:  "已打开浏览器设置。",
		msgInspectSent:     "已将元素上下文与截图填入输入框草稿",
	}
}
