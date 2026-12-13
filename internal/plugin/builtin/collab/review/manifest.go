// manifest.go 定义 plume.review 的 v2 清单声明、工具 JSON Schema、双语界面文案、
// native_settings 设置表单、通用 summaryCard 与 StartPaneItem 构造逻辑。
package review

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	defaultPluginVersion   = "1.0.0"
	pluginPriority         = 40
	settingsKVKey          = "settings"
	settingsDocID          = "settings"
	toolCardSlotID         = "review-brief-card"
	startPaneSlotID        = "review-intent"
	selectDefaultEffortID  = "default_effort"
	openIntentActionID     = "open_intent"
	openPreviewActionID    = "open_preview"
	filePreviewTarget      = "file_preview"
	reviewCommandName      = "review"
	reviewCommandUsage     = "[target] [--effort low|medium|high] [--comment]"
	briefCardMaxBgRunes    = 220
	briefCardMaxFocusRunes = 180
	startPaneSubMaxRunes   = 120
)

var briefInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"background": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Problem context, motivation, and goal of the changes under review."
		},
		"decisions": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Key design decisions, trade-offs, and constraints already agreed upon."
		},
		"implementation": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Concise summary of what was changed and how it works."
		},
		"files": {
			"type": ["array", "string"],
			"items": {"type": "string"},
			"description": "List of changed or target file paths included in this review."
		},
		"out_of_scope": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Explicitly excluded changes, deferred follow-ups, or areas reviewers should not flag."
		},
		"unverified": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Tests, environments, or edge cases not yet verified."
		},
		"focus": {
			"type": ["string", "array"],
			"items": {"type": "string"},
			"description": "Specific risks, invariants, or questions reviewers should prioritize."
		}
	},
	"required": ["background", "implementation"]
}`)

type reviewTexts struct {
	pluginName              string
	slashDesc               string
	effortLabel             string
	effortLow               string
	effortMedium            string
	effortHigh              string
	effortLowDesc           string
	effortMediumDesc        string
	effortHighDesc          string
	usageLabel              string
	usageHint               string
	briefTitle              string
	briefReady              string
	briefFailed             string
	briefTopLevelOnly       string
	briefInvalidArgs        string
	briefBackground         string
	briefFocus              string
	briefPlanBadge          string
	previewIntentBtn        string
	previewIntentTip        string
	invalidArgsPrefix       string
	delegateRequiredNotice  string
	subagentSessionRejected string
	english                 bool
}

func textsForLocale(locale string) reviewTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return reviewTexts{
			pluginName:              "Code Review",
			slashDesc:               "Review local changes, PRs, refs, or specific files",
			effortLabel:             "Default Review Effort",
			effortLow:               "Low",
			effortMedium:            "Medium",
			effortHigh:              "High",
			effortLowDesc:           "Single fast pass focusing on clear bugs, broken invariants, and regressions.",
			effortMediumDesc:        "3 parallel review passes with consolidated rebuttal while preserving original findings (default).",
			effortHighDesc:          "4 specialized parallel passes with per-finding adversarial rebuttal covering concurrency, security, and architecture.",
			usageLabel:              "Slash Command",
			usageHint:               "/review [target] [--effort low|medium|high] [--comment]",
			briefTitle:              "Review Brief",
			briefReady:              "Ready",
			briefFailed:             "Failed",
			briefTopLevelOnly:       "Only top-level sessions can write a review brief",
			briefInvalidArgs:        "Invalid review_brief arguments",
			briefBackground:         "Background",
			briefFocus:              "Focus",
			briefPlanBadge:          "Approved Plan",
			previewIntentBtn:        "Preview intent.md",
			previewIntentTip:        "Open review brief intent.md in the preview panel",
			invalidArgsPrefix:       "Invalid /review arguments: ",
			delegateRequiredNotice:  "Subagents are disabled. Enable subagents in Settings › Agents before running /review.",
			subagentSessionRejected: "Cannot run /review inside a subagent session to review its own changes. Return to the main conversation first.",
			english:                 true,
		}
	}
	return reviewTexts{
		pluginName:              "代码审阅",
		slashDesc:               "审阅本地改动、PR、分支或指定文件",
		effortLabel:             "默认审阅力度",
		effortLow:               "轻量",
		effortMedium:            "标准",
		effortHigh:              "深度",
		effortLowDesc:           "单路快速扫描，聚焦明显缺陷、边界错误与回归风险。",
		effortMediumDesc:        "3 路并行审阅并做合并校验驳斥，保留原始发现并明确处置（默认）。",
		effortHighDesc:          "全面多路审阅（4 路专项并行加逐条独立对抗驳斥），深挖并发、生命周期、安全边界与架构测试缺口。",
		usageLabel:              "斜杠命令",
		usageHint:               "/review [目标] [--effort low|medium|high] [--comment]",
		briefTitle:              "审阅简报",
		briefReady:              "已就绪",
		briefFailed:             "写入失败",
		briefTopLevelOnly:       "仅顶层会话可写入审阅简报",
		briefInvalidArgs:        "review_brief 参数无效",
		briefBackground:         "背景",
		briefFocus:              "关注点",
		briefPlanBadge:          "含已批准计划",
		previewIntentBtn:        "预览 intent.md",
		previewIntentTip:        "在右侧预览面板打开审阅简报 intent.md",
		invalidArgsPrefix:       "/review 参数无效：",
		delegateRequiredNotice:  "当前未启用子智能体，请前往「设置 › 智能体」开启子智能体后再运行 /review。",
		subagentSessionRejected: "子智能体会话不支持审阅自身改动，请回到主对话后执行 /review。",
		english:                 false,
	}
}

func effortDescForLocale(txt reviewTexts, eff Effort) string {
	switch NormalizeEffort(string(eff)) {
	case EffortLow:
		return txt.effortLowDesc
	case EffortHigh:
		return txt.effortHighDesc
	default:
		return txt.effortMediumDesc
	}
}

func fileCountLabel(txt reviewTexts, n int) string {
	if txt.english {
		if n == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", n)
	}
	return fmt.Sprintf("%d 个文件", n)
}

func briefSummaryText(txt reviewTexts, fileCount int) string {
	if txt.english {
		if fileCount <= 0 {
			return "Review brief written"
		}
		return fmt.Sprintf("Review brief written (%s)", fileCountLabel(txt, fileCount))
	}
	if fileCount <= 0 {
		return "审阅简报已写入"
	}
	return fmt.Sprintf("审阅简报已写入 (%d 个文件)", fileCount)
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

func cloneSettingsPtr(src *Settings) *Settings {
	if src == nil {
		return nil
	}
	cp := Settings{DefaultEffort: src.DefaultEffort}
	return &cp
}

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "代码审阅",
		Description:     "通过 /review 编排多路审阅子智能体检查本地改动、PR 与指定文件，沉淀审阅简报并汇总决策。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Load default review effort preference, publish native settings, and clean up session review items",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Verify top-level session role and read user utterances and approved plan metadata",
			},
			{
				Name:   pluginapi.CapScratchWrite,
				Reason: "Atomically write structured review intent brief to session scratch review/intent.md",
			},
			{
				Name:   pluginapi.CapToolsList,
				Reason: "Discover available delegate tools for /review orchestration",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read persisted default review effort preference",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist default review effort preference and migrate legacy settings",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish native settings form and start pane review intent summary items",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Open review/intent.md file preview in the host panel",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:         BriefToolName,
				Title:        "Review Brief",
				Description:  "Write a structured code-review brief to <scratchDir>/review/intent.md (automatically appending session user utterances and any approved plan summary) so reviewers share verified intent, scope boundaries, and focus areas.",
				ReadOnly:     false,
				TopLevelOnly: true,
				InputSchema:  append(json.RawMessage(nil), briefInputSchema...),
			},
		},
		Commands: []pluginapi.CommandDecl{
			{
				Name:        reviewCommandName,
				Prefix:      "/",
				Title:       "代码审阅",
				Description: "审阅本地改动、PR、分支或指定文件",
				Usage:       reviewCommandUsage,
			},
		},
		Events: []pluginapi.EventHook{
			pluginapi.EventSessionDeleted,
			pluginapi.EventSessionArchived,
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:         pluginapi.UISlotToolCard,
				ID:           toolCardSlotID,
				Title:        "审阅简报",
				Icon:         "search",
				Tools:        []string{BriefToolName},
				Presentation: pluginapi.PresentationHostNative,
				NativeView:   pluginapi.NativeViewSummaryCard,
				Order:        pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    settingsDocID,
				Title: "代码审阅",
				Icon:  "search",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotStartPaneItem,
				ID:    startPaneSlotID,
				Title: "审阅简报",
				Icon:  "search",
				Order: pluginPriority,
			},
		},
	}
}

func buildCommandDecls(locale string) []pluginapi.CommandDecl {
	txt := textsForLocale(locale)
	return []pluginapi.CommandDecl{
		{
			Name:        reviewCommandName,
			Prefix:      "/",
			Title:       txt.pluginName,
			Description: txt.slashDesc,
			Usage:       reviewCommandUsage,
		},
	}
}

func buildSettingsDocument(locale string, cfg Settings) uischema.Document {
	txt := textsForLocale(locale)
	eff := cfg.EffectiveDefaultEffort()
	desc := effortDescForLocale(txt, eff)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            settingsDocID,
		Title:         txt.pluginName,
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind:    uischema.NodeSelect,
				ID:      selectDefaultEffortID,
				Label:   txt.effortLabel,
				Tooltip: desc,
				Value:   string(eff),
				Options: []uischema.Option{
					{ID: string(EffortLow), Label: txt.effortLow},
					{ID: string(EffortMedium), Label: txt.effortMedium},
					{ID: string(EffortHigh), Label: txt.effortHigh},
				},
				SubmitOnChange: true,
			},
			{
				Kind:  uischema.NodeText,
				Text:  desc,
				Muted: true,
			},
			{
				Kind:  uischema.NodeKV,
				Key:   txt.usageLabel,
				Value: txt.usageHint,
				Mono:  true,
			},
		},
	}
}

func applySettingsAction(cur Settings, values map[string]json.RawMessage) (Settings, error) {
	next := Settings{DefaultEffort: cur.EffectiveDefaultEffort()}
	rawVal, ok, err := readStringValue(values, selectDefaultEffortID, "defaultEffort")
	if err != nil {
		return Settings{}, err
	}
	if !ok {
		return next, nil
	}
	eff, valid := ParseEffort(rawVal)
	if !valid {
		return Settings{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid review effort %q", rawVal))
	}
	next.DefaultEffort = eff
	return next, nil
}

func readStringValue(values map[string]json.RawMessage, keys ...string) (string, bool, error) {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "settings value must be string")
		}
		return s, true, nil
	}
	return "", false, nil
}

func buildSummaryCard(locale string, det BriefDetails) *SummaryCard {
	txt := textsForLocale(locale)
	var badges []SummaryCardBadge
	if det.FileCount > 0 {
		badges = append(badges, SummaryCardBadge{
			Label: fileCountLabel(txt, det.FileCount),
			Tone:  string(uischema.ToneNeutral),
		})
	}
	if det.HasApprovedPlan {
		badges = append(badges, SummaryCardBadge{
			Label: txt.briefPlanBadge,
			Tone:  string(uischema.ToneInfo),
		})
	}

	var fields []SummaryCardField
	if bg := strings.TrimSpace(det.Background); bg != "" {
		fields = append(fields, SummaryCardField{
			Label: txt.briefBackground,
			Value: truncateRunes(bg, briefCardMaxBgRunes),
		})
	}
	if focus := strings.TrimSpace(det.Focus); focus != "" {
		fields = append(fields, SummaryCardField{
			Label: txt.briefFocus,
			Value: truncateRunes(focus, briefCardMaxFocusRunes),
		})
	}

	items := append([]string(nil), det.Files...)
	writtenPath := strings.TrimSpace(det.Path)
	if writtenPath == "" {
		writtenPath = IntentRelPath
	}

	primaryAction := &SummaryCardAction{
		ID:         "preview-intent",
		Label:      txt.previewIntentBtn,
		Icon:       "eye",
		Tooltip:    txt.previewIntentTip,
		HostAction: string(uischema.HostActionOpenPanel),
		Target:     filePreviewTarget,
		TargetKind: filePreviewTarget,
		TargetPath: writtenPath,
		Payload:    map[string]any{"path": writtenPath},
	}
	linkAction := &SummaryCardAction{
		ID:         "open-intent-link",
		Label:      IntentRelPath,
		Icon:       "file-text",
		Tooltip:    txt.previewIntentTip,
		HostAction: string(uischema.HostActionOpenPanel),
		Target:     filePreviewTarget,
		TargetKind: filePreviewTarget,
		TargetPath: writtenPath,
		Payload:    map[string]any{"path": writtenPath},
	}

	return &SummaryCard{
		Title:         txt.briefTitle,
		Icon:          "search",
		Status:        txt.briefReady,
		StatusTone:    string(uischema.ToneSuccess),
		Badges:        badges,
		Fields:        fields,
		Items:         items,
		Preview:       IntentRelPath,
		PrimaryAction: primaryAction,
		LinkAction:    linkAction,
	}
}

func buildStartPaneItem(locale, sessionID string, det BriefDetails) uischema.StartPaneItem {
	txt := textsForLocale(locale)
	subtitleSource := strings.TrimSpace(det.Background)
	if subtitleSource == "" {
		subtitleSource = strings.TrimSpace(det.Implementation)
	}
	if subtitleSource == "" {
		subtitleSource = IntentRelPath
	}
	badge := txt.briefReady
	if det.FileCount > 0 {
		badge = fileCountLabel(txt, det.FileCount)
	}
	return uischema.StartPaneItem{
		ID:         startPaneItemID(sessionID),
		Kind:       "review",
		Title:      txt.briefTitle,
		Subtitle:   sanitizeSingleLine(subtitleSource, startPaneSubMaxRunes),
		Badge:      badge,
		Icon:       "search",
		Tone:       uischema.ToneInfo,
		TargetPath: IntentRelPath,
		SessionID:  strings.TrimSpace(sessionID),
		ActionID:   openIntentActionID,
		Order:      pluginPriority,
	}
}

// startPaneItemID 将会话 ID 规范化为满足 uischema ID 约束（小写 [a-z0-9_-]、长度 <= 64）的 StartPaneItem ID。
// 对常规短小写会话 ID 直接生成 "review-intent-<sid>"，仅在包含非法字符或超长时规整并附加哈希后缀防碰撞。
func startPaneItemID(sessionID string) string {
	const prefix = "review-intent-"
	raw := strings.TrimSpace(sessionID)
	if raw == "" {
		return "review-intent"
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
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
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
		return IntentRelPath
	}
	return truncateRunes(clean, maxRunes)
}
