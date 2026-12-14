// manifest.go 定义 plume.image 的 v2 清单声明、image_generate 工具 Schema、双语界面文案、
// media_gallery 声明式动作列表以及 StartPaneItem 构造逻辑。
package image

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	defaultPluginVersion = "1.0.0"
	pluginSlotOrder      = 40

	gallerySlotID       = "gallery"
	toolCardSlotID      = "image-card"
	startPaneSlotID     = "start-image"
	openGalleryActionID = "open_gallery"

	galleryActionSelect           = "select"
	galleryActionAttach           = "attach"
	galleryActionCopy             = "copy"
	galleryActionAnnotate         = "annotate"
	galleryActionRecordAnnotation = "record_annotation"
	galleryActionOpenSession      = "open_session"
	galleryActionDownload         = "download"
	galleryActionStopSession      = "stop_session"
	galleryActionOpenInTab        = "open_in_tab"

	startPaneSubMaxRunes = 120
)

var imageGenerateInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"prompt": {
			"type": "string",
			"description": "Detailed visual prompt or edit instruction."
		},
		"images": {
			"type": "array",
			"items": {"type": "string"},
			"description": "Optional reference/source images for editing: use #1, #2 for images from this conversation (newest first), media:// refs, or workspace file paths."
		},
		"references": {
			"type": "array",
			"items": {"type": "string"},
			"description": "Alias for images: reference/source images for editing."
		},
		"count": {
			"type": "integer",
			"minimum": 1,
			"maximum": 4,
			"description": "Number of images to generate (1-4, default 1)."
		},
		"aspect_ratio": {
			"type": "string",
			"description": "Aspect ratio such as 1:1, 16:9, 9:16, 4:3, 3:4, 3:2, 2:3."
		},
		"quality": {
			"type": "string",
			"enum": ["low", "medium", "high", "max"]
		},
		"background": {
			"type": "string",
			"enum": ["opaque", "transparent"]
		},
		"model": {
			"type": "string",
			"description": "Optional override image model ID."
		}
	},
	"required": ["prompt"]
}`)

type imageTexts struct {
	pluginName         string
	galleryTitle       string
	startPaneTitle     string
	generatingStage    string
	editingStage       string
	savingStage        string
	completedStage     string
	failedSummary      string
	deniedSummary      string
	actionAttach       string
	actionAnnotate     string
	actionCopy         string
	actionOpenSession  string
	msgAttached        string
	msgCopied          string
	msgAnnotateReady   string
	msgAnnotationSaved string
	msgDownloadReady   string
	msgSessionStopped  string
	draftEditPrefix    string
	draftEditFallback  string
	english            bool
}

func textsForLocale(locale string) imageTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return imageTexts{
			pluginName:         "Image Generation & Gallery",
			galleryTitle:       "Gallery",
			startPaneTitle:     "Generated Images",
			generatingStage:    "Generating image...",
			editingStage:       "Editing reference image...",
			savingStage:        "Saving generated images...",
			completedStage:     "Generation completed",
			failedSummary:      "Image generation failed",
			deniedSummary:      "Denied outside-workspace image access",
			actionAttach:       "Attach to Composer",
			actionAnnotate:     "Annotate & Edit",
			actionCopy:         "Copy Image",
			actionOpenSession:  "Open Session",
			msgAttached:        "Image attached to composer",
			msgCopied:          "Image copied",
			msgAnnotateReady:   "Opening image annotation",
			msgAnnotationSaved: "Annotated image added to lineage",
			msgDownloadReady:   "Ready to download image",
			msgSessionStopped:  "Session stopped",
			draftEditPrefix:    "Continue editing based on this image: ",
			draftEditFallback:  "Continue editing this image",
			english:            true,
		}
	}
	return imageTexts{
		pluginName:         "AI 生图与画廊",
		galleryTitle:       "画廊",
		startPaneTitle:     "AI 生图",
		generatingStage:    "正在生成图片…",
		editingStage:       "正在基于参考图改图…",
		savingStage:        "正在保存生成图片…",
		completedStage:     "生图已完成",
		failedSummary:      "图片生成失败",
		deniedSummary:      "已拒绝访问工作区外图片",
		actionAttach:       "附加到输入框",
		actionAnnotate:     "批注再编辑",
		actionCopy:         "复制图片",
		actionOpenSession:  "跳转来源会话",
		msgAttached:        "已附加图片到输入框",
		msgCopied:          "已复制图片",
		msgAnnotateReady:   "正在打开图片批注",
		msgAnnotationSaved: "已将批注图登记到谱系",
		msgDownloadReady:   "准备下载图片",
		msgSessionStopped:  "已停止当前会话生成",
		draftEditPrefix:    "基于这张图继续修改：",
		draftEditFallback:  "基于这张图继续修改",
		english:            false,
	}
}

func generatedSummaryText(txt imageTexts, count int, model string) string {
	if txt.english {
		if model != "" {
			if count == 1 {
				return fmt.Sprintf("Generated 1 image with %s", model)
			}
			return fmt.Sprintf("Generated %d images with %s", count, model)
		}
		if count == 1 {
			return "Generated 1 image"
		}
		return fmt.Sprintf("Generated %d images", count)
	}
	if model != "" {
		return fmt.Sprintf("已使用 %s 生成 %d 张图片", model, count)
	}
	return fmt.Sprintf("已生成 %d 张图片", count)
}

func imageCountBadge(txt imageTexts, count int) string {
	if txt.english {
		if count == 1 {
			return "1 image"
		}
		return fmt.Sprintf("%d images", count)
	}
	return fmt.Sprintf("%d 张图片", count)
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

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "AI 生图与画廊",
		Description:     "通过 image_generate 生成与编辑图片，并在原生媒体画廊中按谱系追踪、多词检索与二次创作。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Load gallery lineage index from KV, serve media_gallery RPCs, and keep start-pane image summaries synchronized",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapModelImage,
				Reason: "Invoke host image generation pipeline without handling raw API keys",
			},
			{
				Name:   pluginapi.CapMediaRW,
				Reason: "Read, save, and list session media metadata for reference resolution and dimension verification",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read persisted image gallery lineage index from plugin KV store",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist generated and reference image lineage index into plugin KV store",
			},
			{
				Name:   pluginapi.CapWorkspaceRead,
				Reason: "Read workspace reference image files with strict magic-number validation",
			},
			{
				Name:   pluginapi.CapApprovalRequest,
				Reason: "Request explicit user approval before accessing image paths outside the workspace",
			},
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Read session title, role, and user utterances for gallery search and top-level filtering",
			},
			{
				Name:   pluginapi.CapSessionsWrite,
				Reason: "Stop an active image-editing session turn from the gallery edit bar",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish and clear session image summaries on the start pane",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Navigate to the gallery page when start-pane image items are clicked",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        ToolName,
				Title:       "Generate Image",
				Description: "Generate new images or edit existing images using the configured image generation model. Reference earlier images in the conversation using #1, #2 (newest first), media:// refs, or workspace file paths.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), imageGenerateInputSchema...),
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionArchived,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:         pluginapi.UISlotPage,
				ID:           gallerySlotID,
				Title:        "画廊",
				Icon:         "images",
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewMediaGallery,
				Order:        pluginSlotOrder,
			},
			{
				Kind:         pluginapi.UISlotToolCard,
				ID:           toolCardSlotID,
				Title:        "AI 生图",
				Icon:         "images",
				Tools:        []string{ToolName},
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewMediaGallery,
				Order:        pluginSlotOrder,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    startPaneSlotID,
				Title: "AI 生图",
				Icon:  "images",
				Order: pluginSlotOrder,
			},
		},
	}
}

func buildGalleryActions(txt imageTexts, hasSession bool) []pluginapi.MediaGalleryAction {
	actions := []pluginapi.MediaGalleryAction{
		{
			ID:    galleryActionAttach,
			Label: txt.actionAttach,
			Icon:  "paperclip",
			Tone:  "info",
		},
		{
			ID:    galleryActionAnnotate,
			Label: txt.actionAnnotate,
			Icon:  "pen-tool",
		},
		{
			ID:    galleryActionCopy,
			Label: txt.actionCopy,
			Icon:  "copy",
		},
	}
	if hasSession {
		actions = append(actions, pluginapi.MediaGalleryAction{
			ID:    galleryActionOpenSession,
			Label: txt.actionOpenSession,
			Icon:  "message-square",
		})
	}
	return actions
}

func buildStartPaneItem(locale, sessionID string, latest Record, sessionCount int) uischema.StartPaneItem {
	txt := textsForLocale(locale)
	subtitleSource := strings.TrimSpace(latest.AskText)
	if subtitleSource == "" {
		subtitleSource = strings.TrimSpace(latest.Prompt)
	}
	if subtitleSource == "" {
		subtitleSource = MediaFilename(latest.MediaPath)
	}
	if sessionCount < 1 {
		sessionCount = 1
	}
	updatedAt := latest.CreatedAt.UnixMilli()
	if updatedAt < 0 {
		updatedAt = 0
	}
	return uischema.StartPaneItem{
		ID:           startPaneItemID(sessionID),
		Kind:         "image",
		Title:        txt.startPaneTitle,
		Subtitle:     sanitizeSingleLine(subtitleSource, startPaneSubMaxRunes),
		Badge:        imageCountBadge(txt, sessionCount),
		Icon:         "images",
		Tone:         uischema.ToneInfo,
		TargetSlotID: gallerySlotID,
		TargetPath:   MediaRelPathForStartPane(RecordMediaRef(latest)),
		SessionID:    strings.TrimSpace(sessionID),
		ActionID:     openGalleryActionID,
		Order:        pluginSlotOrder,
		UpdatedAt:    updatedAt,
	}
}

// startPaneItemID 将会话 ID 规范化为满足 uischema ID 约束（小写 [a-z0-9_-]、长度 <= 64）的 StartPaneItem ID。
func startPaneItemID(sessionID string) string {
	const prefix = startPaneSlotID + "-"
	raw := strings.TrimSpace(sessionID)
	if raw == "" {
		return startPaneSlotID
	}
	candidate := prefix + raw
	if isValidUIID(candidate) {
		return candidate
	}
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
	sum := sha256.Sum256([]byte(raw))
	suffix := "-" + hex.EncodeToString(sum[:4])
	sanitized := b.String()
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
	if clean == "" {
		return ""
	}
	return truncateRunes(clean, maxRunes)
}

func sanitizeMultiLine(s string, maxBytes int) string {
	var b strings.Builder
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			continue
		}
		if b.Len()+len(string(r)) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
