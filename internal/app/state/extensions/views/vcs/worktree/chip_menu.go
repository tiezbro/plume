// chip_menu.go 渲染 V01 工作树下拉操作菜单（状态摘要、4+N 冲突区块、带禁用原因的合并/同步/定位项与结果底栏）
// 及对应的异步工作树 RPC 执行器（合并、同步、中止同步、清错与项目勾选）。
package worktree

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *chipViewState) buildWorktreeMenuPopover(r ui.Reader[theme.Palette]) {
	if !st.menuOpen.Peek() {
		return
	}
	closeMenu := func() {
		st.menuOpen.Set(false)
		st.bumpMenu()
	}

	type menuBodyKey struct {
		statusRev uint64
		menuRev   uint64
		busy      string
		loc       string
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "wt-menu-" + st.slotKey,
		Anchor:    st.menuAnchor,
		Placement: overlay.PlacementTop,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthWide,
		MaxHeight: overlay.PopoverMaxHeight,
		Label:     wtLocFn(locales.Messages.WtMenuTitle),
		OnClose:   closeMenu,
		Body: func(ui.Element) {
			ui.DynamicOn(func() menuBodyKey {
				return menuBodyKey{
					statusRev: st.statusRev.Get(),
					menuRev:   st.menuRev.Get(),
					busy:      st.busyKind.Get(),
					loc:       locales.ActiveLocale(),
				}
			}, func(k menuBodyKey) {
				cur := st.status
				if !cur.HasActiveWorktree {
					return
				}
				curM := locales.In(k.loc)
				branch := firstNonEmpty(cur.Branch, cur.CurrentBranch)
				detached := cur.Detached || (st.probed && !cur.Exists)
				conflicted := !detached && cur.Conflicted
				rawBase := strings.TrimSpace(cur.Base)
				baseLabel := firstNonEmpty(rawBase, "main")
				uncommitted := len(cur.Uncommitted)
				if uncommitted == 0 && !detached && !conflicted && cur.Dirty {
					uncommitted = 1
				}
				busy := k.busy != ""

				mergeWhy := computeMergeDisabledReason(
					curM, rawBase, st.probed, detached, conflicted, st.running, uncommitted, cur.UnmergedCount,
				)
				syncWhy := computeSyncDisabledReason(
					curM, rawBase, st.probed, detached, st.running, uncommitted, cur.BehindCount,
				)

				buildWorktreeStatusHeader(r, curM, branch, baseLabel, cur, detached, conflicted, uncommitted)
				overlay.MenuSeparator()

				if conflicted {
					st.buildWorktreeConflictSection(r, curM, baseLabel, cur.ConflictFiles, st.running || busy, closeMenu)
					overlay.MenuSeparator()
				}

				curP := ui.Untrack(r.Get)
				mergeIconCol := s.Color{}
				if k.busy == "merge" {
					mergeIconCol = curP.Accent
				}
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:           "wt-act-merge-" + st.slotKey,
					Title:         curM.WtMenuMergeToBase(baseLabel),
					Subtitle:      mergeWhy,
					TitleSize:     theme.FontTitle,
					TitleWeight:   theme.WeightRegular,
					Icon:          icons.GitMerge,
					IconSize:      13,
					IconSlotWidth: 18,
					IconColor:     mergeIconCol,
					Disabled:      mergeWhy != "" || busy,
					OnClick:       st.runMerge,
				})

				if !conflicted {
					syncIconCol := s.Color{}
					if k.busy == "sync" {
						syncIconCol = curP.Accent
					}
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:           "wt-act-sync-" + st.slotKey,
						Title:         curM.WtMenuSyncFromBase(baseLabel),
						Subtitle:      syncWhy,
						TitleSize:     theme.FontTitle,
						TitleWeight:   theme.WeightRegular,
						Icon:          icons.RefreshCw,
						IconSize:      13,
						IconSlotWidth: 18,
						IconColor:     syncIconCol,
						Disabled:      syncWhy != "" || busy,
						OnClick:       st.runSync,
					})
				}

				revealTarget := firstNonEmpty(cur.CWD, cur.Root)
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:           "wt-act-reveal-" + st.slotKey,
					Title:         revealMenuLabel(curM),
					TitleSize:     theme.FontTitle,
					TitleWeight:   theme.WeightRegular,
					Icon:          icons.FolderOpen,
					IconSize:      13,
					IconSlotWidth: 18,
					Disabled:      detached || revealTarget == "" || st.deps.Reveal == nil,
					OnClick: func() {
						st.runReveal(closeMenu)
					},
				})

				if note := st.menuNote; note != nil && note.text != "" {
					overlay.MenuSeparator()
					st.buildWorktreeMenuFooter(r, curM, *note, closeMenu)
				}
			})
		},
	})
}

func computeMergeDisabledReason(
	m locales.Messages,
	rawBase string,
	probed, detached, conflicted, running bool,
	uncommitted, ahead int,
) string {
	switch {
	case running:
		return m.WtWhyRunning()
	case conflicted:
		return m.WtWhyConflicts()
	case rawBase == "":
		return m.WtRefusedNoBase()
	case !detached && uncommitted > 0:
		return m.WtWhyUncommitted(uncommitted)
	case probed && ahead == 0:
		return m.WtWhyNothing()
	default:
		return ""
	}
}

func computeSyncDisabledReason(
	m locales.Messages,
	rawBase string,
	probed, detached, running bool,
	uncommitted, behind int,
) string {
	switch {
	case running:
		return m.WtWhyRunning()
	case detached:
		return m.WtWhyTakenBack()
	case rawBase == "":
		return m.WtRefusedNoBase()
	case uncommitted > 0:
		return m.WtWhyUncommitted(uncommitted)
	case probed && behind == 0:
		return m.WtWhyUpToDate()
	default:
		return ""
	}
}

func buildWorktreeStatusHeader(
	r ui.Reader[theme.Palette],
	m locales.Messages,
	branch, base string,
	cur pluginapi.WorktreeStatusResponse,
	detached, conflicted bool,
	uncommitted int,
) {
	ink := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
	inkFaint := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })

	facts := []string{m.WtStatusCutFrom(base)}
	if detached {
		facts = append(facts, m.WtStatusTakenBack())
	}
	if cur.UnmergedCount > 0 {
		facts = append(facts, m.WtStatusAhead(cur.UnmergedCount))
	}
	if cur.BehindCount > 0 {
		facts = append(facts, m.WtStatusBehind(cur.BehindCount))
	}
	// 同步冲突期间改动即冲突文件，已在下方冲突区块点名列出，此处不重复计数。
	if !detached && !conflicted && uncommitted > 0 {
		facts = append(facts, m.WtStatusUncommitted(uncommitted))
	}

	ui.Column().Style(s.Width(s.Fill), s.Padding(6, 12, 4, 12), s.Gap(2)).Children(func() {
		ui.Text(branch).Style(
			s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(ink), s.SingleLine(true),
		)
		ui.Text(strings.Join(facts, " · ")).Style(
			s.FontSize(theme.FontCaption), s.LineHeight(1.35), s.TextColor(inkFaint),
		)
	})
}

func (st *chipViewState) buildWorktreeConflictSection(
	r ui.Reader[theme.Palette],
	m locales.Messages,
	baseLabel string,
	conflictFiles []string,
	disabled bool,
	closeMenu func(),
) {
	warn := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Warning })
	ink := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
	inkMuted := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })

	ui.Row().Style(s.Width(s.Fill), s.Padding(4, 12, 2, 12), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Icon(icons.CircleAlert).Style(s.Width(13), s.Height(13), s.TextColor(warn), s.NoShrink(true))
		ui.Text(m.WtMenuConflicts(baseLabel)).Style(
			s.FontSize(theme.FontCaption), s.TextColor(ink), s.SingleLine(true),
		)
	})
	if len(conflictFiles) > 0 {
		filesCopy := append([]string(nil), conflictFiles...)
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 12, 4, 12)).Tooltip(strings.Join(filesCopy, ", ")).Children(func() {
			ui.Text(formatNamedFiles(filesCopy, m)).Style(
				s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true),
			)
		})
	}
	overlay.MenuItem(overlay.MenuItemSpec{
		Key:           "wt-act-resolve-" + st.slotKey,
		Title:         m.WtMenuResolveConflict(),
		TitleSize:     theme.FontTitle,
		TitleWeight:   theme.WeightRegular,
		Icon:          icons.MessageSquare,
		IconSize:      13,
		IconSlotWidth: 18,
		Disabled:      disabled || st.deps.ApplyDiffComments == nil,
		OnClick: func() {
			st.runResolveConflict(baseLabel, conflictFiles, closeMenu)
		},
	})
	overlay.MenuItem(overlay.MenuItemSpec{
		Key:           "wt-act-abort-" + st.slotKey,
		Title:         m.WtMenuAbortSync(),
		TitleSize:     theme.FontTitle,
		TitleWeight:   theme.WeightRegular,
		Icon:          icons.Undo,
		IconSize:      13,
		IconSlotWidth: 18,
		Disabled:      disabled,
		OnClick:       st.runAbortSync,
	})
}

func (st *chipViewState) buildWorktreeMenuFooter(
	r ui.Reader[theme.Palette],
	m locales.Messages,
	note chipMenuNote,
	closeMenu func(),
) {
	okCol := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ok })
	warnCol := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Warning })
	ink := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
	inkMuted := theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })

	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(6)).Children(func() {
			if note.tone == "ok" {
				ui.Box().Style(s.Padding(1, 0, 0, 0), s.NoShrink(true)).Children(func() {
					ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(okCol))
				})
				ui.Text(note.text).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0),
				)
			} else {
				ui.Box().Style(s.Padding(1, 0, 0, 0), s.NoShrink(true)).Children(func() {
					ui.Icon(icons.CircleAlert).Style(s.Width(13), s.Height(13), s.TextColor(warnCol))
				})
				ui.Text(note.text).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(ink), s.Grow(1), s.MinWidth(0),
				)
			}
		})
		if note.archive {
			ui.Box().Style(s.Width(s.Fill), s.Margin(0, -8)).Children(func() {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:           "wt-act-archive-" + st.slotKey,
					Title:         m.WtMenuArchive(),
					TitleSize:     theme.FontTitle,
					TitleWeight:   theme.WeightRegular,
					Icon:          icons.Archive,
					IconSize:      13,
					IconSlotWidth: 18,
					Disabled:      st.deps.ArchiveSession == nil,
					OnClick: func() {
						st.runArchiveSession(closeMenu)
					},
				})
			})
		}
	})
}

func (st *chipViewState) runToggleProjectPick(next bool) {
	if st.disposed || st.view.Call == nil || st.projectID == "" || st.busyKind.Peek() != "" {
		return
	}
	st.busyKind.Set("pick")
	req := pluginapi.WorktreeSetProjectPickRequest{
		ProjectID: st.projectID,
		Enabled:   next,
	}
	st.view.Call(rpcWorktreeSetProjectPick, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busyKind.Set("")
		if err != nil {
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeSetProjectPickResponse](raw)
		if decErr != nil {
			return
		}
		st.status.ProjectPicked = resp.Enabled
		st.bumpStatus()
	})
}

func (st *chipViewState) runClearError() {
	if st.disposed || st.view.Call == nil || st.sessionID == "" || st.busyKind.Peek() != "" {
		return
	}
	st.busyKind.Set("clear_error")
	st.failErrNote = ""
	st.bumpMenu()
	req := pluginapi.WorktreeRemoveRequest{
		SessionID:      st.sessionID,
		ClearErrorOnly: true,
	}
	st.view.Call(rpcWorktreeClearError, marshalArgs(req), func(_ json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busyKind.Set("")
		if err != nil {
			st.failErrNote = formatWorktreeRefusal(wtLocNow(), err, firstNonEmpty(st.status.Base, "main"), "")
			st.bumpMenu()
			return
		}
		st.status.Error = ""
		st.failErrNote = ""
		st.failOpen.Set(false)
		st.bumpStatus()
		st.bumpMenu()
	})
}

func (st *chipViewState) runMerge() {
	if st.disposed || st.view.Call == nil || st.sessionID == "" {
		return
	}
	if st.running {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRefusedRunning()}
		st.bumpMenu()
		return
	}
	if st.busyKind.Peek() != "" {
		return
	}
	baseFallback := firstNonEmpty(st.status.Base, "main")
	st.menuNote = nil
	st.busyKind.Set("merge")
	st.bumpMenu()

	req := pluginapi.WorktreeMergeRequest{SessionID: st.sessionID}
	st.view.Call(rpcWorktreeMerge, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busyKind.Set("")
		m := wtLocNow()
		if err != nil {
			st.menuNote = &chipMenuNote{tone: "warn", text: formatWorktreeRefusal(m, err, baseFallback, "")}
			st.bumpMenu()
			st.loadStatus(true)
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeMergeResponse](raw)
		if decErr != nil {
			st.menuNote = &chipMenuNote{tone: "warn", text: m.WtRefusedFailed(decErr.Error())}
			st.bumpMenu()
			return
		}
		st.running = false
		base := firstNonEmpty(resp.BaseBranch, baseFallback)
		st.menuNote = describeMergeMenuNote(m, base, resp, st.archived)
		st.bumpMenu()
		st.loadStatus(true)
	})
}

func (st *chipViewState) runSync() {
	if st.disposed || st.view.Call == nil || st.sessionID == "" {
		return
	}
	if st.running {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRefusedRunning()}
		st.bumpMenu()
		return
	}
	if st.busyKind.Peek() != "" {
		return
	}
	baseFallback := firstNonEmpty(st.status.Base, "main")
	st.menuNote = nil
	st.busyKind.Set("sync")
	st.bumpMenu()

	req := pluginapi.WorktreeSyncRequest{SessionID: st.sessionID}
	st.view.Call(rpcWorktreeSync, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busyKind.Set("")
		m := wtLocNow()
		if err != nil {
			st.menuNote = &chipMenuNote{tone: "warn", text: formatWorktreeRefusal(m, err, baseFallback, "")}
			st.bumpMenu()
			st.loadStatus(true)
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeSyncResponse](raw)
		if decErr != nil {
			st.menuNote = &chipMenuNote{tone: "warn", text: m.WtRefusedFailed(decErr.Error())}
			st.bumpMenu()
			return
		}
		st.running = false
		base := firstNonEmpty(resp.BaseBranch, baseFallback)
		st.menuNote = describeSyncMenuNote(m, base, resp)
		st.bumpMenu()
		st.loadStatus(true)
	})
}

func (st *chipViewState) runAbortSync() {
	if st.disposed || st.view.Call == nil || st.sessionID == "" {
		return
	}
	if st.running {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRefusedRunning()}
		st.bumpMenu()
		return
	}
	if st.busyKind.Peek() != "" {
		return
	}
	st.menuNote = nil
	st.busyKind.Set("abort")
	st.bumpMenu()

	req := pluginapi.WorktreeSyncRequest{SessionID: st.sessionID, Abort: true}
	st.view.Call(rpcWorktreeAbortSync, marshalArgs(req), func(_ json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busyKind.Set("")
		if err != nil {
			st.menuNote = &chipMenuNote{
				tone: "warn",
				text: formatWorktreeRefusal(wtLocNow(), err, firstNonEmpty(st.status.Base, "main"), ""),
			}
			st.bumpMenu()
			return
		}
		st.running = false
		st.menuNote = nil
		st.bumpMenu()
		st.loadStatus(true)
	})
}

func (st *chipViewState) runReveal(closeMenu func()) {
	if st.deps.Reveal == nil || st.sessionID == "" {
		return
	}
	if err := st.deps.Reveal(st.sessionID); err != nil {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRevealFailed(err.Error())}
		st.bumpMenu()
		return
	}
	if closeMenu != nil {
		closeMenu()
	}
}

func (st *chipViewState) runResolveConflict(baseLabel string, conflictFiles []string, closeMenu func()) {
	if st.deps.ApplyDiffComments == nil || st.sessionID == "" {
		return
	}
	prompt := wtLocNow().WtConflictPrompt(baseLabel, strings.Join(conflictFiles, ", "))
	if err := st.deps.ApplyDiffComments(st.sessionID, prompt); err != nil {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRefusedFailed(err.Error())}
		st.bumpMenu()
		return
	}
	if closeMenu != nil {
		closeMenu()
	}
}

func (st *chipViewState) runArchiveSession(closeMenu func()) {
	if st.deps.ArchiveSession == nil || st.sessionID == "" {
		return
	}
	if err := st.deps.ArchiveSession(st.sessionID); err != nil {
		st.menuNote = &chipMenuNote{tone: "warn", text: wtLocNow().WtRefusedFailed(err.Error())}
		st.bumpMenu()
		return
	}
	st.archived = true
	if st.menuNote != nil {
		st.menuNote.archive = false
	}
	if closeMenu != nil {
		closeMenu()
	}
}

func describeMergeMenuNote(m locales.Messages, base string, resp pluginapi.WorktreeMergeResponse, archived bool) *chipMenuNote {
	switch {
	case resp.ElsewherePath != "":
		return &chipMenuNote{tone: "warn", text: m.WtRefusedElsewhere(base, resp.ElsewherePath)}
	case len(resp.ConflictFiles) > 0:
		return &chipMenuNote{tone: "warn", text: m.WtNoteMergeConflict(formatNamedFiles(resp.ConflictFiles, m), base)}
	case resp.UncommittedCount > 0:
		return &chipMenuNote{tone: "warn", text: m.WtWhyUncommitted(resp.UncommittedCount)}
	case resp.AlreadyUpToDate:
		return &chipMenuNote{tone: "ok", text: m.WtWhyNothing()}
	default:
		return &chipMenuNote{
			tone:    "ok",
			text:    m.WtNoteMerged(max(resp.Commits, 1), base),
			archive: !archived,
		}
	}
}

func describeSyncMenuNote(m locales.Messages, base string, resp pluginapi.WorktreeSyncResponse) *chipMenuNote {
	switch {
	case resp.Conflicted:
		return nil
	case resp.UncommittedCount > 0:
		return &chipMenuNote{tone: "warn", text: m.WtWhyUncommitted(resp.UncommittedCount)}
	case resp.AlreadyUpToDate:
		return &chipMenuNote{tone: "ok", text: m.WtWhyUpToDate()}
	default:
		return &chipMenuNote{tone: "ok", text: m.WtNoteSynced(max(resp.Commits, 1), base)}
	}
}
