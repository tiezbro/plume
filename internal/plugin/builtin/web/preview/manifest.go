// manifest.go 定义 plume.preview 导出契约常量、v2.2 清单声明、preview 工具 JSON Schema、
// 双语界面文案以及开始页 StartPaneItem 构造逻辑。
package preview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// 导出契约常量：保留插件标识、面板类型、工具名与全部原生槽位 ID。
const (
	// PluginID 为交互网页预览纯契约插件的保留标识。
	PluginID = "plume.preview"
	// PanelKind 为交互网页在右侧面板承载的面板类型标识。
	PanelKind = "web-preview"
	// ToolName 为注册给 Agent 的交互网页预览工具名。
	ToolName = "preview"
	// CardSlotID 为对话流内交互网页工具卡片槽位标识。
	CardSlotID = "preview-card"
	// PanelSlotID 为右侧交互网页预览面板槽位标识。
	PanelSlotID = "preview-panel"
	// StartPaneSlotID 为右侧开始页交互网页产物摘要槽位标识。
	StartPaneSlotID = "preview-artifacts"

	defaultPluginVersion    = "1.0.0"
	previewSlotOrder        = 35
	previewInterceptorOrder = 35
	previewIconName         = "grid"
	startPaneKindArtifact   = "artifact"
	actionOpenSnapshot      = "open_snapshot"

	defaultPreviewHeight = 320
	minPreviewHeight     = 120
	maxPreviewHeight     = 2400
	defaultListLimit     = 50
	maxOpaqueSurfaceLen  = 128
	startPaneSubMaxRunes = 120
)

var previewInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "Existing snapshot ID (to update, re-check, or publish after a clean check)."
		},
		"title": {
			"type": "string",
			"description": "Display title of the interactive card."
		},
		"html": {
			"type": "string",
			"description": "Self-contained HTML source."
		},
		"files": {
			"type": "object",
			"additionalProperties": {
				"type": "string"
			},
			"description": "Virtual file map (e.g. index.html, app.js, style.css) served under plume-preview://."
		},
		"path": {
			"type": "string",
			"description": "Validated path to a single local .html/.htm file (workspace directories are never exposed)."
		},
		"height": {
			"type": "integer",
			"minimum": 0,
			"description": "Preferred card height in pixels (clamped to 120..2400)."
		},
		"check": {
			"type": "boolean",
			"description": "Run offscreen pre-check without publishing; returns screenshot, exceptions, console errors, and height."
		},
		"state": {
			"type": "object",
			"description": "Optional initial plume.state JSON (<= 16 KB)."
		}
	}
}`)

type previewTexts struct {
	displayName        string
	defaultTitle       string
	startPaneBadgePub  string
	startPaneBadgeDrft string
	checkPassedSummary string
	checkFailedFmt     string
	publishBlocked     string
	publishedPrefix    string
	msgActivated       string
	msgDeactivated     string
	msgMovedToPanel    string
	msgReturnedToChat  string
	msgTweaksReset     string
	msgTweaksSent      string
	msgCaptured        string
	msgReloaded        string
	msgClosed          string
	tweakDraftHeader   string
	english            bool
}

func textsForLocale(locale string) previewTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return previewTexts{
			displayName:        "Interactive Preview",
			defaultTitle:       "Interactive Preview",
			startPaneBadgePub:  "Preview",
			startPaneBadgeDrft: "Draft",
			checkPassedSummary: "Pre-check passed; ready to publish by id",
			checkFailedFmt:     "Pre-check found %d error(s)",
			publishBlocked:     "Blocked publish: snapshot has not passed check=true with zero errors",
			publishedPrefix:    "Published interactive preview: ",
			msgActivated:       "Preview activated",
			msgDeactivated:     "Preview paused to poster",
			msgMovedToPanel:    "Preview moved to panel",
			msgReturnedToChat:  "Preview returned to chat",
			msgTweaksReset:     "Parameters reset to defaults",
			msgTweaksSent:      "Parameter changes ready in composer",
			msgCaptured:        "Full-page screenshot captured",
			msgReloaded:        "Preview reloaded",
			msgClosed:          "Preview view closed",
			tweakDraftHeader:   "I adjusted parameters for interactive preview \"%s\" (%s). Please update the implementation accordingly:\n%s",
			english:            true,
		}
	}
	return previewTexts{
		displayName:        "交互预览",
		defaultTitle:       "交互预览",
		startPaneBadgePub:  "交互预览",
		startPaneBadgeDrft: "草稿",
		checkPassedSummary: "预检通过，可凭 ID 发布",
		checkFailedFmt:     "预检发现 %d 处异常/错误",
		publishBlocked:     "未通过无异常预检，禁止直接发布",
		publishedPrefix:    "已发布交互网页：",
		msgActivated:       "已激活交互预览",
		msgDeactivated:     "已暂停为静帧预览",
		msgMovedToPanel:    "已移入右侧预览面板",
		msgReturnedToChat:  "已切回对话流静帧",
		msgTweaksReset:     "已重置参数默认值",
		msgTweaksSent:      "已生成调参修改草稿",
		msgCaptured:        "已生成整页截图",
		msgReloaded:        "已刷新交互预览",
		msgClosed:          "已关闭预览视图",
		tweakDraftHeader:   "我调整了交互预览「%s」(%s) 的参数，请按这些参数更新实现：\n%s",
		english:            false,
	}
}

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

// Manifest 返回发行身份参数化的 plume.preview v2.2 插件清单。
func Manifest(id pluginapi.Identity) pluginapi.Manifest {
	return buildManifest(normalizeIdentity(id))
}

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "交互预览",
		Description:     "在回复卡片与右侧面板中安全运行交互式 HTML/JS/CSS 预览，支持离屏预检、实时旋钮调参、状态同步与整页截图。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Serve web_surface preview RPCs, start-pane artifact summaries, and session cleanup without network access",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapWebPreview,
				Reason: "Delegate sandboxed preview creation, offscreen check, live tweaks, full-page capture, and session cleanup to host engine",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish start-pane preview artifact items and live update events to mounted web_surface views",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open the preview side panel when moving cards to panel or selecting start-pane artifacts",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        ToolName,
				Title:       "Interactive Preview",
				Description: "Render an interactive HTML/JS/CSS preview card inside the reply. Call with check=true first to run an offscreen check (returns screenshot, runtime exceptions, console errors, and height). Once check=true passes with zero errors, call again with only id to publish.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), previewInputSchema...),
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionOpened,
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: previewInterceptorOrder,
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:         pluginapi.UISlotToolCard,
				ID:           CardSlotID,
				Title:        "交互预览",
				Icon:         previewIconName,
				Tools:        []string{ToolName},
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewWebSurface,
				Order:        previewSlotOrder,
			},
			{
				Kind:         pluginapi.UISlotPanel,
				ID:           PanelSlotID,
				Title:        "交互预览",
				Icon:         previewIconName,
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewWebSurface,
				Order:        previewSlotOrder,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    StartPaneSlotID,
				Title: "交互预览",
				Icon:  previewIconName,
				Order: previewSlotOrder,
			},
		},
	}
}

func buildStartPaneItem(locale, sessionID string, art pluginapi.PreviewArtifactView) uischema.StartPaneItem {
	txt := textsForLocale(locale)
	title := sanitizeSingleLine(art.Title, uischema.MaxLabelRunes)
	if title == "" {
		title = sanitizeSingleLine(art.SnapshotID, uischema.MaxLabelRunes)
	}
	if title == "" {
		title = txt.defaultTitle
	}

	badge := txt.startPaneBadgePub
	tone := uischema.ToneInfo
	if !art.Published {
		badge = txt.startPaneBadgeDrft
		tone = uischema.ToneNeutral
	}

	subtitle := formatStartPaneSubtitle(txt, art)
	updatedAt := art.UpdatedAtUnix
	if updatedAt < 0 {
		updatedAt = 0
	}
	if uint64(updatedAt) > uischema.MaxRevision {
		updatedAt = int64(uischema.MaxRevision)
	}

	// 留空 TargetPath 与 TargetSlotID，避免命中 startpane 文件预览或直接切槽短路，
	// 统一经 ActionID="open_snapshot" 触发 ui.action 精确切换 panelActive 并打开右侧预览面板。
	item := uischema.StartPaneItem{
		ID:        startPaneItemID(art.SnapshotID),
		Kind:      startPaneKindArtifact,
		Title:     title,
		Subtitle:  subtitle,
		Badge:     badge,
		Icon:      previewIconName,
		Tone:      tone,
		SessionID: safeStartPaneSessionID(sessionID),
		ActionID:  actionOpenSnapshot,
		Order:     previewSlotOrder,
		UpdatedAt: updatedAt,
	}
	return item
}

func formatStartPaneSubtitle(txt previewTexts, art pluginapi.PreviewArtifactView) string {
	var parts []string
	switch strings.TrimSpace(art.SourceKind) {
	case "html":
		parts = append(parts, "HTML")
	case "files":
		if txt.english {
			parts = append(parts, "Files")
		} else {
			parts = append(parts, "多文件")
		}
	case "path":
		if txt.english {
			parts = append(parts, "Local HTML")
		} else {
			parts = append(parts, "本地 HTML")
		}
	}
	if art.Tweak != nil && len(art.Tweak.Groups) > 0 {
		if txt.english {
			parts = append(parts, "Tweaks")
		} else {
			parts = append(parts, "可调参")
		}
	}
	if len(parts) == 0 {
		return sanitizeSingleLine(art.SnapshotID, startPaneSubMaxRunes)
	}
	return sanitizeSingleLine(strings.Join(parts, " · "), startPaneSubMaxRunes)
}

// startPaneItemID 将快照 ID 规范化为满足 uischema ID 约束（小写字母开头，[a-z0-9_-]，长度 <= 64）的标识。
// 当快照 ID 本身已满足 uischema ID 规则时直接原样保留，确保 StartPaneItem.ID 与 snap.ID 一一对应。
func startPaneItemID(snapshotID string) string {
	raw := strings.TrimSpace(snapshotID)
	if isValidUIID(raw) {
		return raw
	}
	if raw == "" {
		return StartPaneSlotID
	}
	const prefix = "prv-"
	var b strings.Builder
	b.WriteString(prefix)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}
	sanitized := b.String()
	if len(sanitized) <= uischema.MaxIDLen && isValidUIID(sanitized) {
		return sanitized
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := "-" + hex.EncodeToString(sum[:4])
	maxBase := uischema.MaxIDLen - len(suffix)
	if len(sanitized) > maxBase {
		sanitized = sanitized[:maxBase]
	}
	return sanitized + suffix
}

func isValidUIID(s string) bool {
	if len(s) == 0 || len(s) > uischema.MaxIDLen || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func safeStartPaneSessionID(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || len(sid) > uischema.MaxGestureTokenLen {
		return ""
	}
	for i := 0; i < len(sid); i++ {
		c := sid[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return ""
		}
	}
	return sid
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r < 0x20 || r == ' ' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || maxRunes <= 0 {
		return clean
	}
	return truncateRunes(clean, maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for idx := range s {
		if n == maxRunes {
			return s[:idx]
		}
		n++
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
