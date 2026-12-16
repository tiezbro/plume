// manifest.go 定义 plume.browser 导出契约常量、v2.2 清单声明、工具 JSON Schema 及内嵌技能文档。
package browser

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// 导出契约常量：插件标识、面板类型、全部 UI 槽位 ID 与内置浏览器工具名。
const (
	// PluginID 为内置浏览器纯契约插件保留标识。
	PluginID = "plume.browser"
	// PanelKind 为内置浏览器面板的类型标识。
	PanelKind = "web-browser"
	// PanelSlotID 为宿主原生 web_surface 浏览器面板槽位标识。
	PanelSlotID = "browser-panel"
	// LinkOpenerSlotID 为应用内确定性外链接管槽位标识。
	LinkOpenerSlotID = "browser-link-opener"
	// SettingsSlotID 为「设置 › 浏览器」原生轻槽位标识。
	SettingsSlotID = "browser-settings"
	// StartPaneSlotID 为右侧开始页浏览器标签链接条目槽位标识。
	StartPaneSlotID = "browser-links"

	// ToolOpen 为受控打开网页或本机单 .html 文件的工具名。
	ToolOpen = "browser_open"
	// ToolRead 为只读读取当前浏览器页面正文与可交互元素的工具名。
	ToolRead = "browser_read"
	// ToolAct 为执行单步或批量浏览器自动化动作的工具名。
	ToolAct = "browser_act"
	// ToolTabs 为列举、切换、关闭标签页及调整视口的工具名。
	ToolTabs = "browser_tabs"
	// ToolViewport 为调整目标标签页视口预设、尺寸与缩放倍率的工具名。
	ToolViewport = "browser_viewport"
	// ToolScreenshot 为截取当前或指定标签页 PNG 快照的工具名。
	ToolScreenshot = "browser_screenshot"

	// DefaultReadChars 为单次正文读取默认返回字符上限。
	DefaultReadChars = 8000
	// MaxReadChars 为单次正文读取允许的最大字符上限。
	MaxReadChars = 40000
	// MaxInteractiveElements 为单次页面快照返回可交互元素的上限。
	MaxInteractiveElements = 120
	// MaxActSteps 为单次 browser_act 批量动作流水线最大步骤数。
	MaxActSteps = 20
	// DefaultWaitForTimeoutMs 为 wait_for 默认超时时长（毫秒）。
	DefaultWaitForTimeoutMs = 5000
	// MaxWaitForTimeoutMs 为 wait_for 最大超时时长（毫秒）。
	MaxWaitForTimeoutMs = 10000

	defaultPluginVersion    = "1.0.0"
	browserSlotOrder        = 20
	browserInterceptorOrder = 30
	browserIconName         = "globe"
	cmdOpenName             = "open"
	cmdNewTabName           = "new-tab"
	cmdDevToolsName         = "browser-devtools"
	cmdSettingsName         = "browser-settings"
)

//go:embed skill_browser.md
var builtinSkillMarkdown string

// BuiltinSkillMarkdown 返回内置浏览器技能的 Markdown 正文，供模型上下文按需注入。
func BuiltinSkillMarkdown() string {
	return strings.TrimSpace(builtinSkillMarkdown)
}

var openToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"url": {
			"type": "string",
			"description": "Target http/https URL or local .html file path."
		},
		"newTab": {
			"type": "boolean",
			"description": "Open in a new tab instead of reusing the current Agent tab."
		},
		"viewport": {
			"type": "string",
			"enum": ["desktop", "tablet", "mobile", "responsive", "custom"],
			"description": "Optional viewport preset (defaults to desktop 1280x800 for agent-opened tabs)."
		},
		"width": {
			"type": "integer",
			"description": "Optional custom CSS viewport width (320-3840)."
		},
		"height": {
			"type": "integer",
			"description": "Optional custom CSS viewport height (240-2160)."
		},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"}
	},
	"required": ["url"]
}`)

var readToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"tabId": {
			"type": "string",
			"description": "Optional target tab ID; defaults to the active browser tab."
		},
		"selector": {
			"type": "string",
			"description": "Optional CSS selector to scope text extraction; falls back to full page if not found."
		},
		"offset": {
			"type": "integer",
			"minimum": 0,
			"description": "Optional character offset for paginated reading."
		},
		"maxChars": {
			"type": "integer",
			"minimum": 1,
			"maximum": 40000,
			"description": "Optional maximum characters to return (default 8000, max 40000)."
		},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"}
	}
}`)

var actToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"tabId": {"type": "string"},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"},
		"action": {
			"type": "string",
			"enum": [
				"read", "click", "type", "hover", "move", "drag",
				"scroll", "press", "eval", "wait", "wait_for", "back", "forward", "reload"
			]
		},
		"ref": {
			"type": "string",
			"description": "Short element ref ID from the latest snapshot (e.g. 'e1')."
		},
		"selector": {"type": "string"},
		"text": {"type": "string"},
		"x": {"type": "integer"},
		"y": {"type": "integer"},
		"toX": {"type": "integer"},
		"toY": {"type": "integer"},
		"toRef": {
			"type": "string",
			"description": "Short target element ref ID for drag."
		},
		"toSelector": {"type": "string"},
		"dx": {"type": "integer"},
		"dy": {"type": "integer"},
		"key": {"type": "string"},
		"script": {"type": "string"},
		"waitMs": {"type": "integer"},
		"timeoutMs": {
			"type": "integer",
			"description": "Timeout in ms for wait_for (default 5000, max 10000)."
		},
		"state": {
			"type": "string",
			"enum": ["visible", "hidden", "attached", "detached"]
		},
		"label": {
			"type": "string",
			"description": "Short human-readable target name for virtual cursor and live status."
		},
		"read": {"type": "boolean"},
		"offset": {"type": "integer"},
		"maxChars": {"type": "integer"},
		"steps": {
			"type": "array",
			"description": "Optional ordered list of up to 20 actions executed consecutively. Stops on first failure.",
			"items": {
				"type": "object",
				"properties": {
					"action": {
						"type": "string",
						"enum": [
							"read", "click", "type", "hover", "move", "drag",
							"scroll", "press", "eval", "wait", "wait_for", "back", "forward", "reload"
						]
					},
					"ref": {"type": "string"},
					"selector": {"type": "string"},
					"text": {"type": "string"},
					"x": {"type": "integer"},
					"y": {"type": "integer"},
					"toX": {"type": "integer"},
					"toY": {"type": "integer"},
					"toRef": {"type": "string"},
					"toSelector": {"type": "string"},
					"dx": {"type": "integer"},
					"dy": {"type": "integer"},
					"key": {"type": "string"},
					"script": {"type": "string"},
					"waitMs": {"type": "integer"},
					"timeoutMs": {"type": "integer"},
					"state": {
						"type": "string",
						"enum": ["visible", "hidden", "attached", "detached"]
					},
					"label": {"type": "string"}
				},
				"required": ["action"]
			}
		}
	}
}`)

var tabsToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"action": {
			"type": "string",
			"enum": ["list", "switch", "close", "viewport"]
		},
		"tabId": {"type": "string"},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"},
		"preset": {
			"type": "string",
			"enum": ["responsive", "desktop", "tablet", "mobile", "custom"]
		},
		"width": {"type": "integer"},
		"height": {"type": "integer"},
		"zoom": {"type": "number"}
	},
	"required": ["action"]
}`)

var viewportToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"tabId": {"type": "string"},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"},
		"preset": {
			"type": "string",
			"enum": ["responsive", "desktop", "tablet", "mobile", "custom"]
		},
		"width": {"type": "integer"},
		"height": {"type": "integer"},
		"zoom": {"type": "number"}
	}
}`)

var screenshotToolInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"tabId": {"type": "string"},
		"savePath": {
			"type": "string",
			"description": "Optional workspace file path (relative or absolute) to directly save the captured PNG (e.g. 'output/page.png')."
		},
		"agentId": {"type": "string"},
		"agentLabel": {"type": "string"}
	}
}`)

func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = defaultPluginVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

// Manifest 返回按传入发行身份参数化的 plume.browser v2.2 插件清单。
// 清单仅申请 CapBrowser、CapStoreRead、CapStoreWrite、CapApprovalRequest、CapUIPublish 与 CapUIHostAction，绝不申请联网或进程执行能力。
func Manifest(id pluginapi.Identity) pluginapi.Manifest {
	norm := normalizeIdentity(id)
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              norm.ID,
		Version:         norm.Version,
		DisplayName:     "内置浏览器",
		Description:     "经宿主受控能力提供内置多标签浏览器、Agent 页面自动化与审批守卫、外链分流及原生浏览器设置页。",
		API:             norm.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Serve link_opener routing, native browser settings, and session lifecycle cleanup without network calls",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapBrowser,
				Reason: "Delegate controlled browser tabs, automation, screenshots, link routing, and sanitized settings to host",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read plugin-owned browser bookmarks from isolated plugin KV store",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist plugin-owned browser bookmarks in isolated plugin KV store",
			},
			{
				Name:   pluginapi.CapApprovalRequest,
				Reason: "Request explicit user approval before opening unapproved sites, local HTML files, or running page eval scripts",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish browser native settings, start pane tab links, and live web_surface state updates",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open or focus the browser panel and notify the host from user-initiated UI interactions",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        ToolOpen,
				Title:       "Open Browser Page",
				Description: "Open an http/https URL or validated local single .html file in Plume's built-in browser (requires per-site/file approval), wait for content stability, and return page text, up to 120 interactive elements, and wall signals.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), openToolInputSchema...),
			},
			{
				Name:        ToolRead,
				Title:       "Read Browser Page",
				Description: "Read paginated text content and up to 120 interactive elements from the active or specified built-in browser tab without mutating page state.",
				ReadOnly:    true,
				InputSchema: append(json.RawMessage(nil), readToolInputSchema...),
			},
			{
				Name:        ToolAct,
				Title:       "Browser Act",
				Description: "Interact with or read a built-in browser tab. Supports single action or batched steps pipeline: read, click, type, hover, move, drag, scroll, press, eval, wait, wait_for, back, forward, and reload.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), actToolInputSchema...),
			},
			{
				Name:        ToolTabs,
				Title:       "Browser Tabs",
				Description: "List, switch (Agent target only, without stealing user focus), close built-in browser tabs, or adjust tab viewport in the current session.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), tabsToolInputSchema...),
			},
			{
				Name:        ToolViewport,
				Title:       "Browser Viewport",
				Description: "Set browser tab zoom factor (0.25..3.0) and viewport preset (responsive, desktop, tablet, mobile) or custom width/height.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), viewportToolInputSchema...),
			},
			{
				Name:        ToolScreenshot,
				Title:       "Browser Screenshot",
				Description: "Capture a PNG screenshot of the active or specified built-in browser tab without requiring extra approval. Optionally pass savePath to save the PNG directly into the workspace.",
				ReadOnly:    true,
				InputSchema: append(json.RawMessage(nil), screenshotToolInputSchema...),
			},
		},
		Commands: buildCommandDecls(pluginapi.LocaleZhHans),
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionOpened,
			pluginapi.EventTurnFinished,
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: browserInterceptorOrder,
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotPanel,
				ID:    PanelSlotID,
				Title: "浏览器",
				Icon:  browserIconName,
				Order: browserSlotOrder,
			},
			{
				Kind:  pluginapi.UISlotLinkOpener,
				ID:    LinkOpenerSlotID,
				Title: "内置浏览器",
				Icon:  browserIconName,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    SettingsSlotID,
				Title: "浏览器",
				Icon:  browserIconName,
				Order: browserSlotOrder,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    StartPaneSlotID,
				Title: "浏览器标签",
				Icon:  browserIconName,
				Order: browserSlotOrder,
			},
		},
	}
}

func buildCommandDecls(locale string) []pluginapi.CommandDecl {
	txt := textsForLocale(locale)
	return []pluginapi.CommandDecl{
		{
			Name:        cmdOpenName,
			Prefix:      "/",
			Title:       txt.cmdOpenTitle,
			Description: txt.cmdOpenDesc,
			Usage:       "[url]",
		},
		{
			Name:        cmdNewTabName,
			Prefix:      "/",
			Title:       txt.cmdNewTabTitle,
			Description: txt.cmdNewTabDesc,
			Usage:       "[url]",
		},
		{
			Name:        cmdDevToolsName,
			Prefix:      "/",
			Title:       txt.cmdDevToolsTitle,
			Description: txt.cmdDevToolsDesc,
		},
		{
			Name:        cmdSettingsName,
			Prefix:      "/",
			Title:       txt.cmdSettingsTitle,
			Description: txt.cmdSettingsDesc,
		},
	}
}
