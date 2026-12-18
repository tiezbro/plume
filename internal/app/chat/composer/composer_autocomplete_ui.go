// composer_autocomplete_ui.go 处理补全键盘/鼠标确认应用、IME 虚拟筛选文本合成并渲染极简常驻零重建补全浮层。
package composer

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// effectiveAutocompleteInput 在 IME 组合输入期间将预编辑串虚拟拼入光标处以实时驱动命令筛选。
// 光标处于 `/` 命令前缀且预编辑串为纯 ASCII 拼音（含 macOS 分词撇号 '）时剥除撇号；汉字则原样拼接以自然收起菜单。
func effectiveAutocompleteInput(plain string, cursor int, preedit string) (string, int) {
	if preedit == "" {
		return plain, cursor
	}
	eff := preedit
	if isASCIIPinyinWithApostrophe(preedit) && ParseComposerTrigger(plain, cursor).Kind == state.TriggerSlash {
		eff = strings.ReplaceAll(preedit, "'", "")
	}
	runes, pr := []rune(plain), []rune(eff)
	c := min(max(cursor, 0), len(runes))
	return string(runes[:c]) + eff + string(runes[c:]), c + len(pr)
}

func isASCIIPinyinWithApostrophe(str string) bool {
	has := false
	for _, r := range str {
		if r != '\'' && !isCommandTokenRune(r) {
			return false
		}
		has = has || r != '\''
	}
	return has
}

func (a *view) handleAutocompleteKeyFor(pc paneComposer, key ui.Key, mods ui.Modifiers) bool {
	ac := pc.ac
	// IME 组合态期间 100% 礼让所有按键给系统输入法，杜绝误确认 `/clear` 或误切项。
	if !ac.Open || mods != 0 || pc.draft.ComposerField.Composing() {
		return false
	}
	switch key {
	case ui.KeyEscape:
		a.dismissAcFor(a.app.WindowForPane(pc.cp), a.app.PaneScopeFor(pc.cp), ac)
		return true
	case ui.KeyUp, ui.KeyDown:
		if n := len(ac.Items); n > 0 {
			delta := 1
			if key == ui.KeyUp {
				delta = n - 1
			}
			ac.Active = (ac.Active + delta) % n
			scrollAutocompleteActiveIntoViewFor(ac)
			a.app.Signals.Notify(kit.DomainOverlays)
			return true
		}
	case ui.KeyTab, ui.KeyEnter:
		if ac.Active >= 0 && ac.Active < len(ac.Items) {
			a.applyAutocompleteFromRichKeyFor(pc, key, ac.Items[ac.Active])
			return true
		}
	}
	return false
}

func (a *view) applyAutocompleteInsertRichFor(pc paneComposer, trig state.ComposerTrigger, item state.AcItem) {
	pc.draft.ComposerField.SyncExternal(&pc.draft.Input)
	plain := pc.draft.ComposerField.PlainText()
	n := utf8.RuneCountInString(plain)
	start, end := min(max(trig.StartRune, 0), n), min(max(trig.EndRune, min(max(trig.StartRune, 0), n)), n)
	insert := item.Insert
	if insert == "" && item.Kind == state.AcKindClear {
		insert = "/clear"
	} else if insert == "" && item.Kind == state.AcKindManage {
		insert = "/commands"
	}
	rep := completionInsertReplacement(plain, end, insert)
	cur := start + utf8.RuneCountInString(rep)
	pc.draft.ComposerField.ReplacePlainRange(start, end, rep, cur, &pc.draft.Input)
	a.syncDraftCrossWindow(pc)
	if nextTrig := ParseComposerTrigger(pc.draft.ComposerField.PlainText(), cur); nextTrig.Kind != state.TriggerNone {
		pc.ac.Dismissed = nextTrig
	}
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) clearTriggerForPickFileFor(pc paneComposer, trig state.ComposerTrigger) {
	pc.draft.ComposerField.SyncExternal(&pc.draft.Input)
	n := utf8.RuneCountInString(pc.draft.ComposerField.PlainText())
	start := min(max(trig.StartRune, 0), n)
	pc.draft.ComposerField.ReplacePlainRange(start, min(max(trig.EndRune, start), n), "", start, &pc.draft.Input)
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) applyAutocompleteFromRichKeyFor(pc paneComposer, key ui.Key, item state.AcItem) {
	ac, trig := pc.ac, pc.ac.Trigger
	ac.Open, ac.Items, ac.SlashWasActive = false, nil, false
	a.clearPaneAnchor(pc.cp)
	a.app.Signals.Notify(kit.DomainOverlays)
	if item.Kind == state.AcKindPickFile {
		a.clearTriggerForPickFileFor(pc, trig)
		a.openAttachmentsDialogFor(pc)
		return
	}
	if trig.Kind == state.TriggerSlash && key != ui.KeyTab && (item.Kind == state.AcKindClear || item.Kind == state.AcKindManage || item.Kind == state.AcKindCommand) {
		cmdName := item.CommandName
		if cmdName == "" && item.Kind == state.AcKindClear {
			cmdName = "clear"
		} else if cmdName == "" && item.Kind == state.AcKindManage {
			cmdName = "commands"
		}
		entries := a.slashCommandEntriesFor(pc.sid(), locales.In(i18n.Locale()), ac.Commands)
		if resolved, ok := commands.ResolveEntry(entries, trig.Query); ok && strings.EqualFold(resolved.Name, cmdName) {
			ac.Dismissed = trig
			pc.draft.ComposerField.SyncExternal(&pc.draft.Input)
			a.submitComposerForPane(pc, a.app.ViewForPane(pc.cp), false)
			return
		}
	}
	a.applyAutocompleteInsertRichFor(pc, trig, item)
}

func (a *view) applyAutocompleteFromClickFor(pc paneComposer, item state.AcItem) {
	ac, trig := pc.ac, pc.ac.Trigger
	ac.Open, ac.Items, ac.SlashWasActive = false, nil, false
	a.clearPaneAnchor(pc.cp)
	pc.draft.PendingFocus = true
	if item.Kind == state.AcKindPickFile {
		a.clearTriggerForPickFileFor(pc, trig)
		a.openAttachmentsDialogFor(pc)
	} else {
		a.applyAutocompleteInsertRichFor(pc, trig, item)
	}
	if pc.inputEl != nil && pc.inputEl.Valid() {
		pc.inputEl.Focus()
	}
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) dismissAcFor(win *state.WindowScope, ps *state.PaneScope, ac *state.ComposerAutocompleteState) {
	ac.Dismissed, ac.Open, ac.SlashWasActive = ac.Trigger, false, false
	if win != nil && (ps == nil || win.AnchorPaneID == ps.PaneID) {
		win.ClearAnchorPane()
	}
	if win != nil {
		win.SyncAnyPanePopoverSignal()
	}
	a.app.Signals.Notify(kit.DomainOverlays)
}

func (a *view) resolveAcPopoverPaneFor(win *state.WindowScope, ps *state.PaneScope) paneComposer {
	if ps != nil && ps.Pane != nil {
		return a.composerBinding(ps.Pane)
	}
	if win != nil {
		if cp := win.AnchorPane(); cp != nil {
			return a.composerBinding(cp)
		}
	}
	return a.composerBinding(a.app.ActivePane())
}

func (a *view) resolveAcAnchorEl(pc paneComposer) ui.Element {
	if pc.compEl != nil && pc.compEl.Valid() {
		return *pc.compEl
	}
	return a.app.Composer.ComposerHandle
}

func (a *view) bindAcCardEscapeFor(win *state.WindowScope, ps *state.PaneScope, pc paneComposer, ac *state.ComposerAutocompleteState) func(ui.Element) {
	return func(card ui.Element) {
		ui.Show(func() bool { return !(pc.inputEl != nil && pc.inputEl.Valid() && pc.inputEl.Focused()) }, func() {
			card.OverlayShortcut(0, ui.KeyEscape, func() { a.dismissAcFor(win, ps, ac) })
		})
	}
}

func (a *view) buildComposerAutocompletePopoverFor(win *state.WindowScope, ps *state.PaneScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if ps == nil && win != nil {
		ps = win.ActivePaneScope()
	}
	if win == nil || ps == nil {
		return
	}
	overlay.PopoverHostKeyed(func() string {
		a.watchDomains(kit.DomainOverlays, kit.DomainComposer)
		pc := a.resolveAcPopoverPaneFor(win, ps)
		if !pc.ac.Open {
			return ""
		}
		paneID := ps.PaneID
		if pc.cp != nil && pc.cp.ID != "" {
			paneID = pc.cp.ID
		}
		if pc.ac.Trigger.Kind == state.TriggerSlash {
			return paneID + ":slash"
		}
		if pc.ac.Trigger.Kind == state.TriggerDollar {
			return paneID + ":dollar"
		}
		return paneID + ":at"
	}, overlay.PopoverHostOptions{MotionPreset: overlay.MotionCrisp}, func(kindKey string) {
		kind := state.TriggerAt
		if strings.HasSuffix(kindKey, ":slash") {
			kind = state.TriggerSlash
		} else if strings.HasSuffix(kindKey, ":dollar") {
			kind = state.TriggerDollar
		}
		a.buildAutocompleteMenuPopoverFor(win, ps, kind)
	})
}

func syncAcPointerGate(gate *overlay.PointerHoverGate, ac *state.ComposerAutocompleteState, lastTrig *state.ComposerTrigger, trigInit *bool) {
	if !*trigInit || *lastTrig != ac.Trigger {
		*trigInit, *lastTrig = true, ac.Trigger
		gate.LockKeyboard()
	}
	gate.SyncExternalActive(ac.Active)
}

func acMenuMeta(m locales.Messages, ac *state.ComposerAutocompleteState, kind state.ComposerTriggerKind) (label, empty string) {
	if kind == state.TriggerSlash {
		return m.AcGroupCommands(), m.AcEmptyCommands()
	}
	if kind == state.TriggerDollar {
		return m.AcGroupSkills(), m.AcEmptySkills()
	}
	if ac != nil && ac.FileCacheLoading {
		return m.AcHeaderRefs(), m.AcScanningWorkspace()
	}
	return m.AcHeaderRefs(), m.AcEmptyRefs()
}

func projectAutocompleteMenuItems(r ui.Reader[theme.Palette], pc paneComposer, ac *state.ComposerAutocompleteState, kind state.ComposerTriggerKind) []kit.CommandMenuItem {
	if kind == state.TriggerSlash {
		return ac.SlashCommandMenuItems(func(id string) string { return pc.scoped("ac-item-" + id) })
	}
	out := make([]kit.CommandMenuItem, len(ac.Items))
	for i, it := range ac.Items {
		prefix, name := "", it.Title
		if kind == state.TriggerDollar && strings.HasPrefix(it.Title, "$") {
			prefix, name = "$", strings.TrimPrefix(it.Title, "$")
		} else if kind == state.TriggerAt && strings.HasPrefix(it.Title, "@") {
			prefix, name = "@", strings.TrimPrefix(it.Title, "@")
		}
		var iconColFn func() s.Color
		switch {
		case kind == state.TriggerDollar || it.Kind == state.AcKindSkill:
			iconColFn = theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Violet })
		case it.Kind == state.AcKindDir:
			iconColFn = theme.ColorOf(r, func(cur theme.Palette) s.Color { return theme.FolderIconColor(cur.DarkMix) })
		case it.Kind == state.AcKindFile:
			if ext := strings.ToLower(filepath.Ext(it.Title)); ext != "" {
				extCopy := ext
				iconColFn = theme.ColorOf(r, func(cur theme.Palette) s.Color { return theme.FileExtColor(extCopy, cur) })
			}
		}
		out[i] = kit.CommandMenuItem{
			Key:          pc.scoped("ac-item-" + it.Id),
			GroupKey:     it.GroupKey,
			Group:        it.Group,
			Prefix:       prefix,
			Name:         name,
			Title:        it.Title,
			Description:  it.Subtitle,
			Source:       it.Badge,
			Icon:         it.Icon,
			IconColor:    iconColFn,
			AvatarKey:    it.AvatarKey,
			RenderAvatar: it.RenderAvatar,
		}
	}
	return out
}

func commandMenuItemsEqual(a, b []kit.CommandMenuItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Prefix != b[i].Prefix || a[i].Name != b[i].Name ||
			a[i].Title != b[i].Title || a[i].Description != b[i].Description || a[i].Source != b[i].Source ||
			a[i].Icon != b[i].Icon || a[i].AvatarKey != b[i].AvatarKey ||
			(a[i].RenderAvatar == nil) != (b[i].RenderAvatar == nil) {
			return false
		}
		if (a[i].IconColor == nil) != (b[i].IconColor == nil) {
			return false
		}
		if a[i].IconColor != nil && ui.Untrack(a[i].IconColor) != ui.Untrack(b[i].IconColor) {
			return false
		}
	}
	return true
}

// buildAutocompleteMenuPopoverFor 为指定窗口与窗格作用域常驻挂载极简 CommandMenu（Popover + NativeScroll 零重建），
// 统一服务 `/`、`@`、`$` 三类补全；Hover 与 ↑/↓ 仅原地更新 activeSig，彻底杜绝滚轮弹顶与闪烁。
func (a *view) buildAutocompleteMenuPopoverFor(win *state.WindowScope, ps *state.PaneScope, kind state.ComposerTriggerKind) {
	c, r, pc := ui.Current(), theme.Reader(), a.resolveAcPopoverPaneFor(win, ps)
	ac, pointerGate, trigInit := pc.ac, overlay.NewPointerHoverGate(), false
	var lastTrig state.ComposerTrigger
	syncAcPointerGate(pointerGate, ac, &lastTrig, &trigInit)

	_, initEmpty := acMenuMeta(locales.In(ui.Untrack(c.Locale)), ac, kind)
	itemsSig := ui.NewSignalFunc(projectAutocompleteMenuItems(r, pc, ac, kind), commandMenuItemsEqual)
	querySig, activeSig, emptySig := ui.NewSignal(ac.Trigger.Query), ui.NewSignal(ac.Active), ui.NewSignal(initEmpty)
	ac.MenuViewH = kit.CommandMenuMaxHeight - kit.CommandMenuPadY*2

	firstWatch := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{a.app.Signals.Watch(kit.DomainOverlays), a.app.Signals.Watch(kit.DomainComposer), kit.FnvMixString(0, c.Locale())}
	}, func(_, _ [3]uint64) {
		if firstWatch {
			firstWatch = false
			return
		}
		curPC := a.resolveAcPopoverPaneFor(win, ps)
		curAC := curPC.ac
		if !curAC.Open || curAC.Trigger.Kind != kind {
			return
		}
		syncAcPointerGate(pointerGate, curAC, &lastTrig, &trigInit)
		activeSig.Set(curAC.Active)
		querySig.Set(curAC.Trigger.Query)
		_, nextEmpty := acMenuMeta(locales.In(ui.Untrack(c.Locale)), curAC, kind)
		emptySig.Set(nextEmpty)
		itemsSig.Set(projectAutocompleteMenuItems(r, curPC, curAC, kind))
	})

	kit.CommandMenu(kit.CommandMenuSpec{
		Key:       ps.ScopedOverlayKey("composer-ac"),
		Anchor:    a.resolveAcAnchorEl(pc),
		Column:    ps.PaneHandle(),
		WidthMode: overlay.WidthMatchAnchor,
		MaxHeight: kit.CommandMenuMaxHeight,
		Label: func() string {
			lbl, _ := acMenuMeta(locales.In(c.Locale()), a.resolveAcPopoverPaneFor(win, ps).ac, kind)
			return lbl
		},
		Items:        itemsSig.Get,
		Query:        querySig.Get,
		Active:       activeSig.Get,
		EmptyText:    emptySig.Get,
		ScrollState:  ac.EnsureScroll(),
		PointerGate:  pointerGate,
		HandleEscape: true,
		OnClose:      func() { a.dismissAcFor(win, ps, a.resolveAcPopoverPaneFor(win, ps).ac) },
		OnCard:       a.bindAcCardEscapeFor(win, ps, pc, ac),
		OnHover: func(idx int) {
			if curAC := a.resolveAcPopoverPaneFor(win, ps).ac; idx >= 0 && idx < len(curAC.Items) && curAC.Active != idx {
				pointerGate.MarkPointerSelect(idx)
				curAC.Active = idx
				activeSig.Set(idx)
			}
		},
		OnSelect: func(idx int) {
			if curPC := a.resolveAcPopoverPaneFor(win, ps); idx >= 0 && idx < len(curPC.ac.Items) {
				a.applyAutocompleteFromClickFor(curPC, curPC.ac.Items[idx])
			}
		},
	})
}
