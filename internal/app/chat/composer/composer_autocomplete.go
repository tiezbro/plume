// composer_autocomplete.go 定义输入框 @/#// 自动补全类型、光标触发词解析与缓存失效。
package composer

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui/richtext"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands"
	"plume/internal/core/commands/skills"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// composer_autocomplete.go 实现输入框的 @ 引用（工作区文件/目录、历史会话、本机文件选择）、
// / 命令（内置 /clear、/commands 与本地 Markdown 命令展开）和 $ 技能补全浮层。

const (
	acSourceProject  = "project"
	acSourcePersonal = "personal"
	acCacheTTL       = 8 * time.Second
	acMaxFiles       = 2500
	acMaxResults     = 40
)

func isCommandTokenRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ':' || r == '_' || r == '-'
}
func isAutocompleteBreakRune(r rune) bool {
	return unicode.IsSpace(r) || r == richtext.ObjectReplacement
}

// ParseComposerTrigger 检查光标前的词元是否处于 / 命令、@ 引用或 $ 技能补全上下文中。
// cursorRunes 为 rune 偏移；若 < 0 则默认位于文本末尾。
func ParseComposerTrigger(text string, cursorRunes int) state.ComposerTrigger {
	runes := []rune(text)
	if cursorRunes < 0 || cursorRunes > len(runes) {
		cursorRunes = len(runes)
	}
	if cursorRunes == 0 || (cursorRunes < len(runes) && !isAutocompleteBreakRune(runes[cursorRunes])) {
		return state.ComposerTrigger{}
	}
	backticks := 0
	for i := 0; i < cursorRunes; i++ {
		if runes[i] == '`' {
			backticks++
		}
	}
	inInlineCode := backticks%2 == 1
	// 1. 行首（允许前导空白）的 / 命令：反引号行内代码中不触发，/ 后仅允许 [a-zA-Z0-9:_-]。
	leading := 0
	for leading < cursorRunes && unicode.IsSpace(runes[leading]) {
		leading++
	}
	if !inInlineCode && leading < cursorRunes && runes[leading] == '/' {
		valid := true
		for i := leading + 1; i < cursorRunes; i++ {
			if !isCommandTokenRune(runes[i]) {
				valid = false
				break
			}
		}
		if valid {
			return state.ComposerTrigger{Kind: state.TriggerSlash, StartRune: leading, EndRune: cursorRunes, Query: string(runes[leading+1 : cursorRunes])}
		}
	}
	// 2. 光标所在词元开头的 @ 或 $（其前必须是行首、空白或内联芯片，避免 email 等误触发；行内代码中不触发 $）。
	wordStart := cursorRunes
	for wordStart > 0 && !isAutocompleteBreakRune(runes[wordStart-1]) {
		wordStart--
	}
	if wordStart < cursorRunes {
		ch := runes[wordStart]
		if ch == '@' || (ch == '$' && !inInlineCode) {
			kind := state.TriggerAt
			if ch == '$' {
				kind = state.TriggerDollar
			}
			return state.ComposerTrigger{Kind: kind, StartRune: wordStart, EndRune: cursorRunes, Query: string(runes[wordStart+1 : cursorRunes])}
		}
	}
	return state.ComposerTrigger{}
}

func replaceRuneRange(text string, startRune, endRune int, replacement string) (next string, cursorRunes int) {
	runes := []rune(text)
	startRune = min(max(startRune, 0), len(runes))
	endRune = min(max(endRune, startRune), len(runes))
	rep := []rune(replacement)
	out := make([]rune, 0, len(runes)-(endRune-startRune)+len(rep))
	out = append(out, runes[:startRune]...)
	out = append(out, rep...)
	out = append(out, runes[endRune:]...)
	return string(out), startRune + len(rep)
}

// completionInsertReplacement 根据被替换段后是否紧跟空白决定是否追加尾随空格。
func completionInsertReplacement(text string, endRune int, baseInsert string) string {
	runes := []rune(text)
	end := min(max(endRune, 0), len(runes))
	if end >= len(runes) || !unicode.IsSpace(runes[end]) {
		return baseInsert + " "
	}
	return baseInsert
}

// applyCompletionInsert 替换补全区间：若被替换段之后紧跟空白字符则不重复追加空格，否则追加一个空格。
func applyCompletionInsert(text string, startRune, endRune int, baseInsert string) (next string, cursorRunes int) {
	rep := completionInsertReplacement(text, endRune, baseInsert)
	return replaceRuneRange(text, startRune, endRune, rep)
}

func resetAcFileCache(ac *state.ComposerAutocompleteState) {
	ac.FileCacheKey = ""
	ac.FileCacheAt = time.Time{}
	ac.FileCacheLoading = false
	ac.Files = nil
	ac.CachedItemsValid = false
}

func resetAcExtCache(ac *state.ComposerAutocompleteState) {
	ac.ExtCacheKey = ""
	ac.ExtCacheAt = time.Time{}
	ac.ExtCacheLoading = false
	ac.Commands = nil
	ac.Skills = nil
	ac.CachedItemsValid = false
}

func newSkillAcItem(idPrefix string, sk state.LocalSkill, m locales.Messages) state.AcItem {
	sourceLabel := acSourceLabel(m, sk.SourceKind)
	desc := sk.Description
	if desc == "" {
		desc = m.AcSkillDesc(sourceLabel)
	}
	return state.AcItem{
		Id:        idPrefix + sk.Name,
		GroupKey:  "skills",
		Group:     m.AcGroupSkills(),
		Kind:      state.AcKindSkill,
		Title:     "$" + sk.Name,
		Subtitle:  desc,
		Badge:     sourceLabel,
		Insert:    "$" + sk.Name,
		SkillPath: sk.Path,
		Icon:      icons.Sparkles,
	}
}

func (a *view) invalidateAutocompleteCaches() {
	resetAc := func(ac *state.ComposerAutocompleteState) {
		if ac == nil {
			return
		}
		resetAcFileCache(ac)
		resetAcExtCache(ac)
		ac.FileCacheGen++
		ac.ExtCacheGen++
	}
	resetAc(&a.composer.Ac)
	for _, cp := range a.visiblePanes() {
		if cp != nil {
			resetAc(&cp.Composer.Ac)
		}
	}
	for _, sw := range a.panels.SessionWindows {
		if sw != nil && sw.Pane != nil {
			resetAc(&sw.Pane.Composer.Ac)
		}
	}
}
func acSourceLabel(m locales.Messages, sourceKind string) string {
	if sourceKind == acSourceProject {
		return m.SidebarSectionProjects()
	}
	return m.AcSourcePersonal()
}
func (a *view) computeAtAutocompleteSigs(pc paneComposer) (sessionsSig, touchedSig uint64) {
	sessionsSig, sid := uint64(14695981039346656037), pc.sid()
	for _, s := range a.sessions() {
		if !s.Archived && s.ID != sid && s.SessionKind() == session.SessionKindTop {
			sessionsSig = kit.FnvMixUint64(kit.FnvMixString(kit.FnvMixString(sessionsSig, s.ID), s.Title), uint64(s.UpdatedAt))
		}
	}
	if rt := a.runtime(); rt != nil && rt.Ext != nil && rt.Ext.Plugins != nil {
		sessionsSig = kit.FnvMixUint64(sessionsSig, rt.Ext.Plugins.MentionRevision())
	}
	if sv := a.viewForPane(pc.cp); sv != nil {
		for p := range sv.TouchedFiles {
			touchedSig ^= kit.FnvMixString(14695981039346656037, p)
		}
	}
	return sessionsSig, touchedSig
}
func (a *view) appendPluginMentionItems(pc paneComposer, m locales.Messages, query string, out []state.AcItem) []state.AcItem {
	rt := a.runtime()
	if rt == nil || rt.Ext == nil || rt.Ext.Plugins == nil {
		return out
	}
	mentions := rt.Ext.Plugins.MentionItems(stateplugins.MentionQuery{PaneID: pc.cp.ID, SessionID: pc.sid(), CWD: pc.cwd(), Query: query}, m)
	for _, item := range mentions {
		if query != "" {
			_, ok1 := acMatchScore(query, item.Title)
			_, ok2 := acMatchScore(query, item.InsertText)
			_, ok3 := acMatchScore(query, item.Subtitle)
			if !ok1 && !ok2 && !ok3 {
				continue
			}
		}
		group, ic := cmp.Or(item.Category, m.CmdKGroupAction()), item.Icon
		if ic == nil {
			ic = icons.Sparkles
		}
		out = append(out, state.AcItem{
			Id:           "mention-" + item.ID,
			GroupKey:     "plugin-mention-" + group,
			Group:        group,
			Kind:         state.AcKindSkill,
			Title:        item.Title,
			Subtitle:     item.Subtitle,
			Insert:       item.InsertText,
			Icon:         ic,
			AvatarKey:    item.AvatarKey,
			RenderAvatar: item.RenderAvatar,
		})
	}
	return out
}
func (a *view) slashCommandEntriesFor(sessionID string, m locales.Messages, disk []commands.DiskCommand) []commands.Entry {
	targetSID := cmp.Or(sessionID, a.currentID())
	model, hasModel := a.contextTargetModel(targetSID)
	all := kit.SlashCommandEntries(m, disk)
	if hasModel && !model.EngineMeta().SupportsCompact() {
		all = slices.DeleteFunc(all, func(e commands.Entry) bool {
			return e.Action == commands.ActionCompact || strings.EqualFold(strings.TrimSpace(e.Name), "compact")
		})
	}
	if rt := a.runtime(); rt != nil && rt.Ext != nil && rt.Ext.Plugins != nil {
		if extra := rt.Ext.Plugins.SlashCommands(m); len(extra) > 0 {
			seen := make(map[string]struct{}, len(all))
			for _, e := range all {
				seen[strings.ToLower(strings.TrimSpace(e.Name))] = struct{}{}
			}
			for _, e := range extra {
				if key := strings.ToLower(strings.TrimSpace(e.Name)); key != "" {
					if _, dup := seen[key]; !dup {
						seen[key], all = struct{}{}, append(all, e)
					}
				}
			}
		}
	}
	if a.host.EngineSlashCommands != nil && hasModel && model.EngineMeta().IsExternalEngine() {
		cwd := ""
		if model.EngineMeta().SupportsCWDCommands() {
			cwd = a.sessionCWD(targetSID)
		}
		raw := a.host.EngineSlashCommands(cmp.Or(strings.TrimSpace(model.AgentID), strings.TrimSpace(model.ProviderID)), cwd)
		specs := make([]kit.EngineSlashCommandSpec, len(raw))
		for i, e := range raw {
			specs[i] = kit.EngineSlashCommandSpec{Name: e.Name, Description: e.Description, ArgumentHint: e.ArgumentHint}
		}
		all = kit.MergeEngineSlashCommands(all, model.Provider, specs)
	}
	return all
}
func (a *view) mcpManager() *mcp.Manager {
	rt := a.runtime()
	if rt == nil || rt.Ext == nil || rt.Ext.ExtBundle == nil {
		return nil
	}
	return rt.Ext.ExtBundle.MCP
}
func (a *view) mcpPromptsSignature(kind state.ComposerTriggerKind) uint64 {
	if kind != state.TriggerSlash {
		return 0
	}
	mgr := a.mcpManager()
	if mgr == nil {
		return 0
	}
	prompts := mgr.ListPromptCommands()
	if len(prompts) == 0 {
		return 0
	}
	var sig uint64 = 14695981039346656037
	for _, pc := range prompts {
		sig = kit.FnvMixString(kit.FnvMixString(kit.FnvMixString(sig, pc.CommandName), pc.ServerName), pc.Template.Description)
	}
	return sig
}

func (a *view) skillManager() *skills.SkillManager {
	rt := a.runtime()
	if rt == nil || rt.Ext == nil || rt.Ext.ExtBundle == nil {
		return nil
	}
	return rt.Ext.ExtBundle.Skills
}

// appendMCPPromptAcItems 将当前已连接 MCP 服务器暴露的 /mcp:<srv>:<prompt> 命令并入 / 补全菜单。
func (a *view) appendMCPPromptAcItems(out []state.AcItem, q string) []state.AcItem {
	mgr := a.mcpManager()
	if mgr == nil {
		return out
	}
	for _, pc := range mgr.ListPromptCommands() {
		if q != "" {
			if _, ok := acMatchScore(q, pc.CommandName); !ok {
				if _, ok2 := acMatchScore(q, pc.Template.Description); !ok2 {
					continue
				}
			}
		}
		out = append(out, state.AcItem{
			Id:          "mcp-" + pc.CommandName,
			GroupKey:    "mcp",
			Group:       "MCP",
			Kind:        state.AcKindCommand,
			Title:       "/" + pc.CommandName,
			Subtitle:    pc.Template.Description,
			Badge:       pc.ServerName,
			Insert:      "/" + pc.CommandName,
			CommandName: pc.CommandName,
			Icon:        icons.Plug,
		})
	}
	return out
}

// appendAtSkillAcItems 在 @ 自动补全结果中附带匹配技能条目，选中后直接插入 $技能名（对齐 P6-01）。
func (a *view) appendAtSkillAcItems(ac *state.ComposerAutocompleteState, out []state.AcItem, m locales.Messages, q string) []state.AcItem {
	if ac == nil || len(ac.Skills) == 0 {
		return out
	}
	added := 0
	for _, sk := range ac.Skills {
		if q != "" {
			if _, ok := acMatchScore(q, sk.Name); !ok {
				if _, ok2 := acMatchScore(q, sk.Description); !ok2 {
					continue
				}
			}
		}
		out = append(out, newSkillAcItem("at-skill-", sk, m))
		added++
		if added >= 6 {
			break
		}
	}
	return out
}

// expandMCPSlashPrompt 尝试通过 MCP Manager 展开 /mcp:<srv>:<prompt> 提示词命令。
func expandMCPSlashPrompt(mgr *mcp.Manager, trimmed string) (string, bool, string) {
	if mgr == nil || !strings.HasPrefix(strings.ToLower(trimmed), "/mcp:") {
		return "", false, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	exp, matched, err := mgr.ExpandSlashInput(ctx, trimmed)
	if !matched {
		return "", false, ""
	}
	if err != nil {
		return "", true, err.Error()
	}
	return exp.Text, true, ""
}

// discoverManagedSkills 优先经 Phase 6 SkillManager（6 级目录、尊重启用开关、常驻隐藏内置）枚举可用技能。
func discoverManagedSkills(mgr *skills.SkillManager, cwd, dataDir string) []state.LocalSkill {
	if mgr == nil {
		return discoverLocalSkills(cwd, dataDir)
	}
	enabled, err := mgr.EnabledFor(cwd)
	if err != nil {
		return discoverLocalSkills(cwd, dataDir)
	}
	out := make([]state.LocalSkill, 0, len(enabled))
	for _, sk := range enabled {
		if sk.Builtin || (sk.Plugin != nil && sk.Plugin.Builtin) {
			continue
		}
		srcKind := acSourcePersonal
		if sk.Scope == skills.SkillScopeWorkspace {
			srcKind = acSourceProject
		}
		out = append(out, state.LocalSkill{Name: sk.Name, Description: sk.Description, Path: sk.Path, SourceKind: srcKind})
	}
	return out
}
func scrollAutocompleteActiveIntoViewFor(ac *state.ComposerAutocompleteState) {
	scroll := ac.EnsureScroll()
	viewH := cmp.Or(ac.MenuViewH, kit.CommandMenuMaxHeight-kit.CommandMenuPadY*2)
	scroll.ScrollTo(0, kit.CommandMenuActiveScrollY(ac.SlashCommandMenuItems(nil), ac.Active, false, false, "", viewH, scroll.Y()))
}
