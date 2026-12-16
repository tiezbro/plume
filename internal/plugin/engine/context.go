// context.go 负责外部引擎回合上下文装配：只读门控、媒体引用、系统提示词增量、工作区脏变更通告与交接摘要。
package engine

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

const (
	// SessionAttachmentMediaNamespace 是宿主向沙箱内插件只读暴露 `<DataDir>/session-media/<file>` 的默认命名空间。
	SessionAttachmentMediaNamespace = "_session"
	// MaxSystemPromptAppendBytes 是宿主向外部引擎透传的系统提示词增量字节上限。
	MaxSystemPromptAppendBytes = 60 * 1024
	// MaxBriefingBytes 是交接摘要的字节上限。
	MaxBriefingBytes      = 64 * 1024
	maxBriefingEntryBytes = 2048
	maxBriefingEntries    = 40
	maxDirtyNoticePaths   = 64
)

// ResolveEffectiveTurnReadOnly 汇总计划模式继承态与全部插件钩子声明的会话级只读约束。
func ResolveEffectiveTurnReadOnly(ctx context.Context, store *session.Store, turnAgent *agent.Kernel, sessionID string, baseReadOnly bool) bool {
	if workflow.EffectiveReadOnly(ctx, store, sessionID, baseReadOnly) {
		return true
	}
	if turnAgent == nil || turnAgent.Registry() == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	for _, h := range turnAgent.Registry().Hooks() {
		if h.SessionReadOnly != nil && h.SessionReadOnly(sessionID) {
			return true
		}
	}
	return false
}

// BuildSystemPromptAppend 按固定顺序收集外部引擎应遵循的宿主上下文增量：
// 用户自建/覆写预设 + 自定义指令 + 非默认语气 -> 活跃 SessionPromptHook -> 顶层 Plan 规划指引 -> 顶层非代管决策选择卡指引。
// 绝不将 Plume 未修改的内置默认预设系统提示词灌给外部执行引擎。
func BuildSystemPromptAppend(turnAgent *agent.Kernel, req agent.TurnRequest, effReadOnly bool) string {
	var parts []string
	var presets *prompt.PresetStore
	if turnAgent != nil {
		presets = turnAgent.PresetStore()
	}
	persistPreset := strings.TrimSpace(req.SessionID) != ""
	if userPrompt := strings.TrimSpace(presets.ExternalUserPromptForRequest(
		req.SessionID, req.Prompt.ParentID, persistPreset, req.Prompt.CustomInstructions, req.Prompt.Tone,
	)); userPrompt != "" {
		parts = append(parts, userPrompt)
	}

	isTopLevel := !req.Prompt.IsSubsession && !req.Prompt.IsSidechat
	if turnAgent != nil && turnAgent.Registry() != nil {
		hooks := turnAgent.Registry().Hooks()
		for _, h := range hooks {
			if h.SystemPrompt == nil {
				continue
			}
			if text := strings.TrimSpace(h.SystemPrompt(req.Scope.CWD, req.Scope.ExtraRoots)); text != "" {
				parts = append(parts, text)
			}
		}
		pctx := agent.PromptHookContext{
			SessionID:  req.SessionID,
			CWD:        req.Scope.CWD,
			ParentID:   req.Prompt.ParentID,
			IsChild:    req.Prompt.IsSubsession || strings.TrimSpace(req.Prompt.ParentID) != "",
			ExtraRoots: slices.Clone(req.Scope.ExtraRoots),
		}
		for _, h := range hooks {
			if h.PromptHook == nil {
				continue
			}
			for _, sec := range h.PromptHook.StaticPromptSections(pctx) {
				if text := strings.TrimSpace(sec.Text); text != "" {
					parts = append(parts, text)
				}
			}
		}
		for _, h := range hooks {
			if h.PromptHook == nil {
				continue
			}
			for _, sec := range h.PromptHook.DynamicPromptSections(pctx) {
				if text := strings.TrimSpace(sec.Text); text != "" {
					parts = append(parts, text)
				}
			}
		}
		// 通用透传插件注册的 InterceptModelContext（TransformModelContext）新增系统提示段给外部引擎，
		// 仅读取 AddSections 并限制单钩子 800ms 超时与 panic 隔离，确保外部引擎也能获知插件专属会话上下文。
		var transformed []prompt.Section
		for _, h := range hooks {
			if h.TransformModelContext == nil {
				continue
			}
			next, ok := invokeModelContextHookSafe(h.TransformModelContext, agent.ModelContextInput{
				SessionID:      req.SessionID,
				CWD:            req.Scope.CWD,
				PermissionMode: req.Permission,
				ReadOnly:       effReadOnly,
				Sections:       slices.Clone(transformed),
			})
			if ok {
				transformed = next
			}
		}
		for _, sec := range transformed {
			if text := strings.TrimSpace(sec.Text); text != "" {
				parts = append(parts, text)
			}
		}
	}

	if effReadOnly && isTopLevel {
		plansDir := ""
		if sdir := strings.TrimSpace(req.Prompt.ScratchDir); sdir != "" {
			plansDir = sdir + "/plans"
		}
		if planText := strings.TrimSpace(prompt.PlanModePrompt(plansDir)); planText != "" {
			parts = append(parts, planText)
		}
	}
	// 因为决策选择卡（```choices）渲染与点击发送对所有引擎通用，所以这里与内置 Harness 保持同一门控：
	// 仅顶层非代管会话注入 ChoicesPrompt，子会话、侧边栏对话与代管会话不注入。
	if isTopLevel && !req.Prompt.IsStewarded {
		if choicesText := strings.TrimSpace(workflow.ChoicesPrompt); choicesText != "" {
			parts = append(parts, choicesText)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return TruncateUTF8ByBytes(strings.Join(parts, "\n\n"), MaxSystemPromptAppendBytes, "\n...[truncated]")
}

func invokeModelContextHookSafe(
	fn func(context.Context, agent.ModelContextInput) (agent.ModelContextResult, error),
	in agent.ModelContextInput,
) (sections []prompt.Section, replaced bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	defer func() {
		if recover() != nil {
			sections, replaced = nil, false
		}
	}()
	res, err := fn(ctx, in)
	if err != nil || !res.ReplacedSections {
		return nil, false
	}
	return res.Sections, true
}

// AppendSystemPromptBlock 将非空附加段拼入外部引擎系统提示词增量并执行 UTF-8 字节上限裁切。
func AppendSystemPromptBlock(base, extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return base
	}
	if strings.TrimSpace(base) == "" {
		return TruncateUTF8ByBytes(extra, MaxSystemPromptAppendBytes, "\n...[truncated]")
	}
	return TruncateUTF8ByBytes(base+"\n\n"+extra, MaxSystemPromptAppendBytes, "\n...[truncated]")
}

// BuildWorkspaceRevertedNotice 为工作区撤回或分支切换后的下一轮外部引擎生成标准 `<workspace_reverted_notice>` 提示块。
func BuildWorkspaceRevertedNotice(dirtyPaths []string) string {
	if len(dirtyPaths) == 0 {
		return ""
	}
	shown := dirtyPaths
	omitted := 0
	if len(shown) > maxDirtyNoticePaths {
		omitted = len(shown) - maxDirtyNoticePaths
		shown = shown[len(shown)-maxDirtyNoticePaths:]
	}
	var b strings.Builder
	b.WriteString("<workspace_reverted_notice>\n")
	b.WriteString("Workspace files were reverted or switched on disk since the previous turn. Re-read any affected files before making further assumptions or edits:\n")
	for _, p := range shown {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			b.WriteString("- ")
			b.WriteString(trimmed)
			b.WriteByte('\n')
		}
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "- ... and %d earlier mutated paths\n", omitted)
	}
	b.WriteString("</workspace_reverted_notice>")
	return b.String()
}

// BuildBriefing 从既有历史尾部反向采样，生成严格受 maxBytes 预算约束的紧凑交接摘要。
func BuildBriefing(prior []llm.Message, maxBytes int) string {
	if len(prior) == 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = MaxBriefingBytes
	}
	const (
		header = "<conversation_handoff_briefing>\nPrior conversation context carried into this session (oldest to newest excerpt):\n"
		footer = "\n</conversation_handoff_briefing>"
	)
	budget := maxBytes - len(header) - len(footer)
	if budget <= 64 {
		return ""
	}

	selected := make([]string, 0, min(len(prior), maxBriefingEntries))
	used := 0
	for i := len(prior) - 1; i >= 0 && len(selected) < maxBriefingEntries; i-- {
		line := formatBriefingEntry(prior[i])
		if line == "" {
			continue
		}
		sep := 0
		if len(selected) > 0 {
			sep = 1
		}
		if used+sep+len(line) > budget {
			if len(selected) == 0 {
				line = TruncateUTF8ByBytes(line, budget, "…")
				selected = append(selected, line)
				used = len(line)
			}
			break
		}
		selected = append(selected, line)
		used += sep + len(line)
	}
	if len(selected) == 0 {
		return ""
	}
	slices.Reverse(selected)
	var b strings.Builder
	b.Grow(len(header) + used + len(footer))
	b.WriteString(header)
	for i, entry := range selected {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(entry)
	}
	b.WriteString(footer)
	return b.String()
}

func formatBriefingEntry(msg llm.Message) string {
	if msg.IsToolResultOnly() {
		return ""
	}
	roleLabel := "User"
	if msg.Role == llm.RoleAssistant {
		roleLabel = "Assistant"
	}
	text := strings.TrimSpace(msg.DisplayText)
	imageCount := 0
	if text == "" {
		var textParts []string
		for _, c := range msg.Content {
			switch c.Type {
			case "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					textParts = append(textParts, t)
				}
			case "image":
				imageCount++
			}
		}
		text = strings.Join(textParts, "\n")
	}
	if text == "" && imageCount > 0 {
		if imageCount == 1 {
			text = "[Image]"
		} else {
			text = fmt.Sprintf("[%d Images]", imageCount)
		}
	}
	var toolNames []string
	seenTools := map[string]bool{}
	for _, c := range msg.Content {
		if c.Type == "tool_use" && c.Name != "" && !seenTools[c.Name] {
			seenTools[c.Name] = true
			toolNames = append(toolNames, c.Name)
		}
	}
	if text == "" && len(toolNames) == 0 {
		return ""
	}
	prefix := fmt.Sprintf("[%s] ", roleLabel)
	maxBody := maxBriefingEntryBytes - len(prefix)
	var toolNote string
	if len(toolNames) > 0 {
		toolNote = "[Tools: " + strings.Join(toolNames, ", ") + "]"
		if len(toolNote) > maxBody {
			toolNote = TruncateUTF8ByBytes(toolNote, maxBody, "…")
		}
	}
	var body string
	switch {
	case text == "":
		body = toolNote
	case toolNote == "":
		body = TruncateUTF8ByBytes(text, maxBody, "…")
	default:
		textBudget := maxBody - len(toolNote) - 1
		if textBudget <= 0 {
			body = toolNote
		} else {
			body = TruncateUTF8ByBytes(text, textBudget, "…") + " " + toolNote
		}
	}
	return prefix + body
}

// TruncateUTF8ByBytes 按字节上限安全截断 UTF-8 字符串，绝不破坏多字节字符边界。
func TruncateUTF8ByBytes(s string, maxBytes int, suffix string) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	limit := maxBytes - len(suffix)
	if limit <= 0 {
		limit = maxBytes
		suffix = ""
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// ResolveMediaRefs 将本轮图片与文件附件使用默认命名空间解析为标准 pluginapi.MediaRef 列表。
func ResolveMediaRefs(mediaDir string, atts []llm.Content, refs []llm.FileAttachment) []pluginapi.MediaRef {
	return ResolveMediaRefsWithNamespace(mediaDir, SessionAttachmentMediaNamespace, atts, refs)
}

// ResolveMediaRefsWithNamespace 将本轮图片与文件附件按指定媒体命名空间解析为标准 pluginapi.MediaRef 列表。
func ResolveMediaRefsWithNamespace(mediaDir, mediaNamespace string, atts []llm.Content, refs []llm.FileAttachment) []pluginapi.MediaRef {
	if len(atts) == 0 && len(refs) == 0 {
		return nil
	}
	ns := cmp.Or(strings.TrimSpace(mediaNamespace), SessionAttachmentMediaNamespace)
	cleanMediaDir := strings.TrimSpace(mediaDir)
	if cleanMediaDir != "" {
		cleanMediaDir = filepath.Clean(cleanMediaDir)
	}
	seen := make(map[string]bool, len(atts)+len(refs))
	out := make([]pluginapi.MediaRef, 0, len(atts)+len(refs))
	for _, a := range atts {
		uri, mediaURI := resolveAttachmentPaths(cleanMediaDir, ns, strings.TrimSpace(a.Path), strings.TrimSpace(a.SourcePath))
		key := cmp.Or(mediaURI, uri)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, pluginapi.MediaRef{URI: uri, MediaURI: mediaURI, MimeType: a.MediaType, Alt: a.Name})
	}
	for _, f := range refs {
		uri, mediaURI := resolveAttachmentPaths(cleanMediaDir, ns, strings.TrimSpace(f.Path), "")
		key := cmp.Or(mediaURI, uri)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, pluginapi.MediaRef{URI: uri, MediaURI: mediaURI, MimeType: f.MediaType, Alt: cmp.Or(f.Name, f.Label)})
	}
	return out
}

func resolveAttachmentPaths(mediaDir, mediaNamespace, rawPath, srcPath string) (uri, mediaURI string) {
	if rawPath != "" {
		if isBareSessionMediaFile(rawPath) {
			mediaURI = "media://" + mediaNamespace + "/" + rawPath
			if mediaDir != "" {
				uri = filepath.Join(mediaDir, rawPath)
			} else {
				uri = cmp.Or(srcPath, rawPath)
			}
			return uri, mediaURI
		}
		uri = rawPath
		if mediaDir != "" && filepath.IsAbs(rawPath) {
			clean := filepath.Clean(rawPath)
			if filepath.Dir(clean) == mediaDir && isBareSessionMediaFile(filepath.Base(clean)) {
				mediaURI = "media://" + mediaNamespace + "/" + filepath.Base(clean)
			}
		}
		return uri, mediaURI
	}
	if srcPath != "" {
		return srcPath, ""
	}
	return "", ""
}

func isBareSessionMediaFile(name string) bool {
	if name == "" || name == "." || name == ".." || filepath.IsAbs(name) {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return filepath.Base(name) == name
}

// TrimContinueDuplicateUserMsg 在续跑场景下裁剪尾部与本次续跑文本重复的用户消息。
func TrimContinueDuplicateUserMsg(prior []llm.Message, req agent.TurnRequest) []llm.Message {
	if !req.Continue || len(prior) == 0 {
		return prior
	}
	last := prior[len(prior)-1]
	reqText := strings.TrimSpace(req.Text)
	if last.Role == llm.RoleUser && reqText != "" && strings.TrimSpace(last.Text()) == reqText {
		return prior[:len(prior)-1]
	}
	return prior
}

// UndeliveredContinuePayload 描述点击「继续」时从历史尾部提取的未送达原始用户消息及其之前的前置历史。
type UndeliveredContinuePayload struct {
	Text        string
	DisplayText string
	Attachments []llm.Content
	FileRefs    []llm.FileAttachment
	PriorBefore []llm.Message
}

// ResolveUndeliveredContinuePayload 在空文本续跑（Continue=true 且无新文本与附件）时检查历史尾部：
// 仅当上一轮在引擎未受理前即报错（TurnStop.PreStart=true，或首轮缺少停机元信息且尾部为空 StopError 占位）时，
// 才提取最近一条未推进的用户原文与附件补发，并裁出其之前历史供 Briefing 使用；
// 对于用户中止、静默停滞或已进入重试/执行期的非首轮空回复一律返回 false，交由外部引擎发送核查续跑指令，避免重复用户回合。
func ResolveUndeliveredContinuePayload(prior []llm.Message, prevStop *session.TurnStop) (UndeliveredContinuePayload, bool) {
	if len(prior) == 0 {
		return UndeliveredContinuePayload{}, false
	}
	if prevStop != nil && prevStop.Reason != "" && prevStop.Reason != session.StopReasonError {
		return UndeliveredContinuePayload{}, false
	}
	idx := len(prior) - 1
	for idx >= 0 {
		msg := prior[idx]
		if isEmptyErrorAssistantPlaceholder(msg) {
			idx--
			continue
		}
		break
	}
	if idx < 0 {
		return UndeliveredContinuePayload{}, false
	}
	cand := prior[idx]
	if cand.Role != llm.RoleUser || cand.IsToolResultOnly() {
		return UndeliveredContinuePayload{}, false
	}
	if prevStop != nil {
		if !prevStop.PreStart {
			return UndeliveredContinuePayload{}, false
		}
	} else if idx > 0 || idx == len(prior)-1 {
		// 缺少 TurnStop 元信息时仅对首轮紧跟空 StopError 占位的场景兜底补发，避免误重发已送达的非首轮消息。
		return UndeliveredContinuePayload{}, false
	}
	var (
		textParts []string
		atts      []llm.Content
	)
	for _, block := range cand.Content {
		if block.Type == "text" {
			if block.Text != "" {
				textParts = append(textParts, block.Text)
			}
			continue
		}
		atts = append(atts, block)
	}
	text := strings.Join(textParts, "\n")
	refs := append([]llm.FileAttachment(nil), cand.Attachments...)
	if strings.TrimSpace(text) == "" && len(atts) == 0 && len(refs) == 0 {
		return UndeliveredContinuePayload{}, false
	}
	return UndeliveredContinuePayload{
		Text:        text,
		DisplayText: cand.DisplayText,
		Attachments: atts,
		FileRefs:    refs,
		PriorBefore: prior[:idx],
	}, true
}

func isEmptyErrorAssistantPlaceholder(msg llm.Message) bool {
	if msg.Role != llm.RoleAssistant || len(msg.Content) > 0 || msg.FileChanges != nil {
		return false
	}
	return msg.StopReason == llm.StopError
}

// IsToolResultOnlyMessage 报告消息是否仅包含 tool_result 块。
func IsToolResultOnlyMessage(m llm.Message) bool {
	if len(m.Content) == 0 {
		return false
	}
	for _, c := range m.Content {
		if c.Type != "tool_result" {
			return false
		}
	}
	return true
}
