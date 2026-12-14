// composer_autocomplete_items.go 同步自动补全弹出状态并组装排序后的候选项列表。
package composer

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/nativeui"
	"plume/internal/ui/tokens/icons"
)

func acItemsContentEqual(a, b []state.AcItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Id != b[i].Id || a[i].Kind != b[i].Kind || a[i].Title != b[i].Title ||
			a[i].Subtitle != b[i].Subtitle || a[i].Badge != b[i].Badge || a[i].Icon != b[i].Icon ||
			a[i].AvatarKey != b[i].AvatarKey || (a[i].RenderAvatar == nil) != (b[i].RenderAvatar == nil) {
			return false
		}
	}
	return true
}

func (a *view) syncComposerAutocompleteFor(pc paneComposer) bool {
	c := ui.Current()
	ac := pc.ac
	prevOpen, prevTrig, prevActive := ac.Open, ac.Trigger, ac.Active
	prevItems := ac.Items
	changed := func() bool {
		return ac.Open != prevOpen || ac.Trigger != prevTrig || ac.Active != prevActive || !acItemsContentEqual(prevItems, ac.Items)
	}
	focused := pc.inputEl != nil && pc.inputEl.Valid() && ui.Untrack(pc.inputEl.Focused)
	if !focused {
		// 点击补全弹层条目时指针按下会让输入框先失焦；保留已打开的弹层让本次 OnClick 完成，
		// 点击弹层与输入框外部时由 Popover 自身的外部关闭处理。
		if !ac.Open {
			ac.Items = nil
			ac.SlashWasActive = false
		}
		return changed()
	}
	anchor, caret := pc.draft.ComposerField.Selection()
	if anchor != caret {
		ac.Open = false
		ac.Items = nil
		ac.SlashWasActive = false
		return changed()
	}
	if pc.draft.ComposerField.CaretInCode() {
		clearAutocompleteState(ac)
		return changed()
	}
	plain := pc.draft.ComposerField.PlainText()
	totalRunes := utf8.RuneCountInString(plain)
	cursor := caret
	if cursor < 0 || cursor > totalRunes {
		cursor = totalRunes
	}
	effPlain, effCursor := effectiveAutocompleteInput(plain, cursor, pc.draft.ComposerField.PreeditText())
	var trig state.ComposerTrigger
	if ac.CachedTrigValid && ac.CachedTrigInput == effPlain && ac.CachedTrigCursor == effCursor {
		trig = ac.CachedTrig
	} else {
		trig = ParseComposerTrigger(effPlain, effCursor)
		ac.CachedTrigValid = true
		ac.CachedTrigInput = effPlain
		ac.CachedTrigCursor = effCursor
		ac.CachedTrig = trig
	}
	if trig.Kind == state.TriggerSlash && !pc.draft.ComposerField.CaretInPlainFirstPara() {
		trig = state.ComposerTrigger{}
	}
	if isSub, isSide := a.composerSessionRole(pc); isSub && !isSide && (trig.Kind == state.TriggerSlash || trig.Kind == state.TriggerDollar) {
		trig = state.ComposerTrigger{}
	}
	if trig.Kind == state.TriggerNone {
		clearAutocompleteState(ac)
		return changed()
	}
	if ac.Dismissed == trig {
		ac.Open = false
		ac.SlashWasActive = false
		return changed()
	}
	ac.Dismissed = state.ComposerTrigger{}

	switch trig.Kind {
	case state.TriggerSlash:
		if !ac.SlashWasActive {
			ac.SlashWasActive = true
			a.refreshLocalExtensionsFor(pc, true)
		} else {
			a.ensureLocalExtensionsLoadedFor(pc)
		}
	case state.TriggerAt:
		ac.SlashWasActive = false
		a.ensureWorkspaceFilesLoadedFor(pc)
		a.ensureLocalExtensionsLoadedFor(pc)
	case state.TriggerDollar:
		ac.SlashWasActive = false
		a.ensureLocalExtensionsLoadedFor(pc)
	}

	loc := ui.Untrack(c.Locale)
	var sessionsSig, touchedSig uint64
	var nowMin int64
	if trig.Kind == state.TriggerAt {
		sessionsSig, touchedSig = a.computeAtAutocompleteSigs(pc)
		nowMin = c.Now().Unix() / 60
	}
	cacheKey := state.AcItemsCacheKey{
		Trig:          trig,
		FileCacheGen:  ac.FileCacheGen,
		ExtCacheGen:   ac.ExtCacheGen,
		Locale:        loc,
		CurrentID:     pc.sid(),
		SessionsSig:   sessionsSig,
		TouchedSig:    touchedSig,
		MCPPromptsSig: a.mcpPromptsSignature(trig.Kind),
		NowMin:        nowMin,
		FilesLen:      len(ac.Files),
		CommandsLen:   len(ac.Commands),
		SkillsLen:     len(ac.Skills),
	}
	var items []state.AcItem
	hasMentions := a.host.HasMentionProviders != nil && a.host.HasMentionProviders()
	if !hasMentions && a.host.HasMentionProviders == nil && a.host.MentionItems != nil {
		hasMentions = true
	}
	hasCommands := a.host.HasCommandProviders != nil && a.host.HasCommandProviders()
	if !hasCommands && a.host.HasCommandProviders == nil && (a.host.SlashCommands != nil || a.host.DollarCommands != nil) {
		hasCommands = true
	}
	hasDynamicPlugins := (trig.Kind == state.TriggerSlash && a.host.EngineSlashCommands != nil) ||
		(trig.Kind == state.TriggerAt && hasMentions) ||
		((trig.Kind == state.TriggerSlash || trig.Kind == state.TriggerDollar) && hasCommands)
	if !hasDynamicPlugins && ac.CachedItemsValid && ac.CachedItemsKey == cacheKey {
		items = ac.Items
	} else {
		items = a.buildAutocompleteItemsFor(pc, locales.In(loc), trig, c.Now())
		ac.CachedItemsKey = cacheKey
		ac.CachedItemsValid = true
	}
	trigKey := fmt.Sprintf("%d:%d:%s", trig.Kind, trig.StartRune, trig.Query)
	if ac.LastTriggerKey != trigKey {
		ac.LastTriggerKey = trigKey
		ac.Active = 0
		ac.EnsureScroll().ScrollTo(0, 0)
	}
	ac.Trigger = trig
	ac.Items = items
	if trig.Kind == state.TriggerSlash && len(items) == 0 {
		ac.Open = false
		ac.Active = 0
		return changed()
	}
	if len(items) == 0 {
		ac.Active = 0
	} else {
		ac.Active = min(max(ac.Active, 0), len(items)-1)
	}
	ac.Open = true
	win := a.windowForPane(pc.cp)
	win.SetAnchorPane(pc.cp)
	win.SyncAnyPanePopoverSignal()
	return changed()
}

func (a *view) buildAutocompleteItemsFor(pc paneComposer, m locales.Messages, trig state.ComposerTrigger, now time.Time) []state.AcItem {
	ac, q := pc.ac, trig.Query
	isSub, isSide := a.composerSessionRole(pc)
	switch trig.Kind {
	case state.TriggerSlash:
		if isSub && !isSide {
			return nil
		}
		ranked := commands.RankEntries(a.slashCommandEntriesFor(pc.sid(), m, ac.Commands), q)
		out := make([]state.AcItem, 0, len(ranked))
		for _, entry := range ranked {
			if isSide && isSidechatBlockedSlashCommand(entry.Name, entry.Action) {
				continue
			}
			switch entry.Action {
			case commands.ActionClear, commands.ActionManage, commands.ActionCompact, commands.ActionPlan:
				kind, ic := state.AcKindCommand, icons.ListChecks
				switch entry.Action {
				case commands.ActionClear:
					kind, ic = state.AcKindClear, icons.Eraser
				case commands.ActionManage:
					kind, ic = state.AcKindManage, icons.Settings2
				case commands.ActionCompact:
					ic = icons.Minimize2
				}
				out = append(out, state.AcItem{
					Id: "cmd-" + entry.Name, GroupKey: "builtin", Group: m.AcGroupCommands(),
					Kind: kind, Title: "/" + entry.Name, ArgHint: entry.ArgumentHint,
					Subtitle: entry.Description, Insert: "/" + entry.Name, CommandName: entry.Name, Icon: ic,
				})
			default:
				subtitle := entry.Description
				if subtitle == "" && entry.ArgumentHint == "" {
					subtitle = m.AcCommandDesc(entry.Source)
				}
				cmdPath := ""
				if entry.Disk != nil {
					cmdPath = entry.Disk.Path
				}
				ic := icons.Terminal
				switch strings.ToLower(entry.Name) {
				case "btw":
					ic = icons.MessagesSquare
				case "review":
					ic = icons.FileSearch
				}
				out = append(out, state.AcItem{
					Id: "cmd-" + entry.Name, GroupKey: "custom", Group: m.CmdGroupCustom(),
					Kind: state.AcKindCommand, Title: "/" + entry.Name, ArgHint: entry.ArgumentHint,
					Subtitle: subtitle, Badge: entry.Source, Insert: "/" + entry.Name,
					CommandName: entry.Name, CommandPath: cmdPath, Icon: ic,
				})
			}
		}
		return a.appendMCPPromptAcItems(out, q)

	case state.TriggerDollar:
		if isSub && !isSide {
			return nil
		}
		var out []state.AcItem
		for _, sk := range ac.Skills {
			item := newSkillAcItem("skill-", sk, m)
			if _, ok := acMatchScore(q, sk.Name); !ok {
				if _, ok2 := acMatchScore(q, item.Subtitle); !ok2 {
					continue
				}
			}
			out = append(out, item)
		}
		return a.appendPluginDollarCommandItems(out, m, q)

	case state.TriggerAt:
		type scoredFile struct{ idx, score int }
		fileHits := make([]scoredFile, 0, min(len(ac.Files), 64))
		view := a.viewForPane(pc.cp)
		for idx, f := range ac.Files {
			sc, ok := acMatchScore(q, f.Rel)
			if !ok {
				continue
			}
			if view != nil && view.TouchedFiles[f.Abs] {
				sc += 40
			}
			if !f.IsDir {
				sc += 5
			}
			fileHits = append(fileHits, scoredFile{idx, sc})
		}
		sort.SliceStable(fileHits, func(i, j int) bool {
			if fileHits[i].score != fileHits[j].score {
				return fileHits[i].score > fileHits[j].score
			}
			return ac.Files[fileHits[i].idx].Rel < ac.Files[fileHits[j].idx].Rel
		})
		limit := min(len(fileHits), 28)
		out := a.appendPluginMentionItems(pc, m, q, make([]state.AcItem, 0, limit+10))
		groupLabel := m.AcGroupFilesDirs()
		for i := 0; i < limit; i++ {
			f := ac.Files[fileHits[i].idx]
			kind, base := state.AcKindFile, filepath.Base(f.Rel)
			icon, insert := kit.FileIconForName(base), "@"+f.Rel
			if f.IsDir {
				kind, icon, insert = state.AcKindDir, icons.Folder, "@"+f.Rel+"/"
			}
			dirPart := filepath.Dir(f.Rel)
			if dirPart == "." {
				dirPart = ""
			}
			out = append(out, state.AcItem{Id: "file-" + f.Rel, GroupKey: "files", Group: groupLabel, Kind: kind, Title: base, Subtitle: dirPart, Insert: insert, Icon: icon})
		}
		sessCount := 0
		sid := pc.sid()
		for _, s := range a.sessions() {
			if s.Archived || s.ID == sid || s.SessionKind() != session.SessionKindTop {
				continue
			}
			title := s.Title
			if title == "" {
				title = m.TrayNewSessionFallback()
			}
			if q != "" {
				if _, ok := acMatchScore(q, title); !ok {
					if _, ok2 := acMatchScore(q, "session:"+s.ID); !ok2 {
						continue
					}
				}
			}
			out = append(out, state.AcItem{
				Id:        "sess-" + s.ID,
				GroupKey:  "history",
				Group:     m.AcGroupHistory(),
				Kind:      state.AcKindSession,
				Title:     title,
				Subtitle:  kit.SessionAgeIfValid(m, s.UpdatedAt, now),
				Badge:     m.CmdKGroupSession(),
				Insert:    "@session:" + s.ID,
				SessionID: s.ID,
				Icon:      icons.MessagesSquare,
			})
			sessCount++
			if sessCount >= 8 {
				break
			}
		}
		lq := strings.ToLower(q)
		if q == "" || strings.Contains("浏览本机文件browse local files file", lq) || strings.Contains(strings.ToLower(m.AcBrowseFilesTitle()), lq) {
			out = append(out, state.AcItem{
				Id:       "pick-local-file",
				GroupKey: "action",
				Group:    m.CmdKGroupAction(),
				Kind:     state.AcKindPickFile,
				Title:    m.AcBrowseFilesTitle(),
				Subtitle: m.AcBrowseFilesSubtitle(),
				Icon:     icons.Paperclip,
			})
		}
		if model, ok := a.contextTargetModel(sid); !ok || model.EngineMeta().SupportsCompact() {
			out = appendAtCompactItem(out, m, q)
		}
		return a.appendAtSkillAcItems(ac, out, m, q)
	}
	return nil
}

func clearAutocompleteState(ac *state.ComposerAutocompleteState) {
	ac.Open, ac.Items, ac.SlashWasActive = false, nil, false
	ac.Dismissed, ac.LastTriggerKey, ac.CachedItemsValid = state.ComposerTrigger{}, "", false
}

// clearComposerTextOnly 仅清空当前激活窗格输入文本、历史游标与补全浮层，保留当前已挂接的附件与引文。
func (a *view) clearComposerTextOnly(setText func(string)) {
	pc := a.composerBinding(a.activePane())
	if setText != nil {
		setText("")
	} else {
		pc.draft.PendingDraft, pc.draft.PendingDraftSet = "", true
	}
	pc.draft.Input, pc.ac.Open, pc.ac.Items, pc.ac.SlashWasActive = "", false, nil, false
	*pc.histCursor, pc.draft.InputHistoryBackup = -1, ""
	a.savePaneDraft(pc.cp)
	if curID := a.currentID(); curID != "" && a.host.PushDraftToSessionWindow != nil {
		a.host.PushDraftToSessionWindow(curID, "")
	}
	a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) clearComposerDraft(setText func(string)) {
	pc := a.composerBinding(a.activePane())
	pc.draft.Attachments, pc.draft.Quotes, pc.draft.QuotePreviewID = nil, nil, ""
	pc.draft.AttachmentChips.Reset()
	pc.draft.QuoteChips.Reset()
	a.clearComposerTextOnly(setText)
}

// activeFollowupSuggestionFor 提取当前顶层会话末条已完成且非工具调用助手回复的 :followup[…] 幽灵建议。
func (a *view) activeFollowupSuggestionFor(view *state.SessionView, pc *paneComposer, running bool) string {
	if pc == nil || view == nil || running || pc.cp == nil || pc.cp.IsChild() {
		return ""
	}
	if !a.nativeUIEnabled() || len(view.Messages) == 0 {
		return ""
	}
	if pc.draft.Input != "" || len(pc.draft.Attachments) > 0 || len(pc.draft.Quotes) > 0 {
		return ""
	}
	if sid := pc.sid(); sid != "" {
		if sum, ok := a.findSession(sid); ok && (sum.IsSubsession() || sum.IsChild()) {
			return ""
		}
	}
	last := view.Messages[len(view.Messages)-1]
	if last == nil || last.Mine || !last.Done || last.Stopped || last.Failed != "" || len(last.ToolCalls) > 0 {
		return ""
	}
	_, sug, ok := nativeui.ExtractFollowup(last.Text)
	if !ok {
		return ""
	}
	return sug
}

// isSidechatBlockedSlashCommand 侧边聊天保留大部分 / 与 $ 能力，但屏蔽 /clear、/btw、/plan。
func isSidechatBlockedSlashCommand(name string, action commands.BuiltinAction) bool {
	if action == commands.ActionClear || action == commands.ActionPlan {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "clear", "btw", "plan":
		return true
	}
	return false
}

// appendAtCompactItem 向 @ 自动补全候选追加 @compact 快捷压缩项。
func appendAtCompactItem(out []state.AcItem, m locales.Messages, q string) []state.AcItem {
	sub := m.AcCompactSubtitle()
	lq := strings.ToLower(strings.TrimSpace(q))
	if lq != "" {
		if _, ok := acMatchScore(lq, "compact"); !ok && !strings.Contains(strings.ToLower(sub), lq) && !strings.Contains("压缩上下文compact", lq) {
			return out
		}
	}
	return append(out, state.AcItem{
		Id: "at-compact", GroupKey: "action", Group: m.CmdKGroupAction(), Kind: state.AcKindCommand,
		Title: "@compact", Subtitle: sub, Badge: m.AcBadgeBuiltin(),
		Insert: "@compact", CommandName: "compact", Icon: icons.Minimize2,
	})
}
