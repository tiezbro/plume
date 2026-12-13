// panel_terminal_dialogs.go 渲染终端查找条、重命名弹窗与运行中前台进程关闭确认弹窗。
package terminal

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildTerminalSearchBar(tab *state.PanelTab, panelRev *ui.Signal[uint64]) {
	if tab == nil || tab.Term == nil {
		return
	}
	pal := theme.Reader()
	querySig := ui.NewSignal(tab.SearchQuery)
	tab.SearchFocusPending = false

	watchFirst := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if watchFirst {
			watchFirst = false
			return
		}
		if tab.SearchQuery != querySig.Peek() {
			querySig.Set(tab.SearchQuery)
		}
		if tab.SearchFocusPending {
			tab.SearchFocusPending = false
			a.focusElementDeferred(&tab.SearchHandle)
		}
	})

	ui.Row().Key(fmt.Sprintf("term-search-%d", tab.Id)).Style(
		s.NoShrink(true), s.Width(s.Fill),
		s.Padding(6, 10), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Card })),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		// 同一条消息只说一次再两处原样传入，MyGo 才能把这次语言读取认领为绑定。
		searchLabel := locales.PanelTerminalSearchPlaceholder()
		box, _ := form.TextField(form.TextFieldSpec{
			InputKey:    fmt.Sprintf("term-search-inp-%d", tab.Id),
			Value:       querySig,
			Ref:         &tab.SearchHandle,
			Label:       func() string { return searchLabel },
			Placeholder: func() string { return searchLabel },
			Height:      26,
			FontSize:    12.5,
			AutoFocus:   true,
			OnChange: func(v string) {
				tab.SearchQuery = v
				if tab.Term == nil {
					return
				}
				if v == "" {
					tab.Term.EndSearch()
				} else {
					tab.Term.Search(v)
				}
			},
			OnTextKey: func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter {
					if tab.Term != nil {
						win := a.currentWindow()
						if k.Mods == ui.Shift || (win != nil && win.ShiftHeld) {
							tab.Term.SearchPrevious()
						} else if k.Mods == 0 {
							tab.Term.SearchNext()
						}
					}
					return true
				}
				if k.Mods == 0 && k.Key == ui.KeyEscape {
					a.closeTerminalSearch(tab)
					return true
				}
				return false
			},
		})
		box.Style(s.Grow(1), s.MinWidth(0))

		ui.Show(func() bool { return querySig.Get() != "" }, func() {
			ui.Text(func() string {
				_ = panelRev.Get()
				st := tab.SearchStatus
				return fmt.Sprintf("%d / %d", st.Selected, st.Total)
			}).Style(
				s.FontSize(11.5), s.FontFeatures("tnum"), s.SingleLine(true), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})

		action.IconButton(action.IconSpec{
			Key:      fmt.Sprintf("term-search-prev-%d", tab.Id),
			Icon:     icons.ChevronUp,
			Label:    locales.PanelTerminalSearchPrev,
			Size:     24,
			IconSize: 13,
			Radius:   pal.Peek().RSM,
			OnClick: func() {
				if tab.Term != nil {
					tab.Term.SearchPrevious()
				}
			},
		})
		action.IconButton(action.IconSpec{
			Key:      fmt.Sprintf("term-search-next-%d", tab.Id),
			Icon:     icons.ChevronDown,
			Label:    locales.PanelTerminalSearchNext,
			Size:     24,
			IconSize: 13,
			Radius:   pal.Peek().RSM,
			OnClick: func() {
				if tab.Term != nil {
					tab.Term.SearchNext()
				}
			},
		})
		action.IconButton(action.IconSpec{
			Key:      fmt.Sprintf("term-search-close-%d", tab.Id),
			Icon:     icons.Close,
			Label:    locales.PanelTerminalSearchClose,
			Size:     24,
			IconSize: 13,
			Radius:   pal.Peek().RSM,
			OnClick:  func() { a.closeTerminalSearch(tab) },
		})
	})
}

func (a *view) buildTerminalCloseConfirmDialog(win *state.WindowScope) {
	if win == nil {
		win = a.mainWin
	}
	c := ui.Current()
	overlayRev := a.signals.Signal(kit.DomainOverlays)

	ui.Show(func() bool {
		_ = overlayRev.Get()
		return win.Confirms.TerminalClose != nil
	}, func() {
		st := win.Confirms.TerminalClose
		if st == nil {
			return
		}
		// ConfirmDialog 的标题/说明/按钮文案在浮层 body 内才使用、只收 string，语言作为 DynamicOn 键传入。
		ui.DynamicOn(c.Locale, func(locale string) {
			m := locales.In(locale)
			kit.ConfirmDialog(kit.ConfirmDialogSpec{
				BackdropKey:  "term-close-backdrop",
				DialogKey:    "term-close-dialog",
				Width:        400,
				EstHeight:    172,
				Title:        m.PanelTerminalCloseConfirmTitle(),
				Detail:       m.PanelTerminalCloseConfirmDetail(st.Title),
				CancelKey:    "term-close-cancel",
				ConfirmKey:   "term-close-ok",
				ConfirmLabel: m.PanelTerminalCloseConfirmButton(),
				ConfirmTone:  kit.DialogToneDanger,
				OnCancel: func() {
					win.Confirms.TerminalClose = nil
					win.SyncConfirmDialogSignals()
					a.signals.Notify(kit.DomainOverlays)
				},
				OnConfirm: func() {
					target := win.Confirms.TerminalClose
					win.Confirms.TerminalClose = nil
					win.SyncConfirmDialogSignals()
					a.signals.Notify(kit.DomainOverlays, kit.DomainPanel)
					if target == nil {
						return
					}
					if target.Popout != nil {
						if a.host.ClosePanelWindow != nil {
							a.host.ClosePanelWindow(target.Popout, true)
						}
					} else if target.TabID != 0 {
						if a.host.ForceClosePanelTab != nil {
							a.host.ForceClosePanelTab(target.TabID)
						}
					}
				},
			})
		})
	})
}

func (a *view) openTerminalRenameDialog(tab *state.PanelTab) {
	if tab == nil || tab.Kind != state.PanelTerminal {
		return
	}
	win := a.mainWin
	win.Confirms.TerminalRename = &state.TerminalRenameState{
		TabID:        tab.Id,
		Draft:        tab.CustomTitle,
		FocusPending: true,
	}
	win.SyncConfirmDialogSignals()
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) findTerminalPanelTab(tabID int) *state.PanelTab {
	for _, tab := range a.panels.PanelTabs {
		if tab != nil && tab.Id == tabID {
			return tab
		}
	}
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Id == tabID {
			return pw.Tab
		}
	}
	return nil
}

func (a *view) commitTerminalRename() {
	a.commitTerminalRenameFor(a.mainWin)
}

func (a *view) commitTerminalRenameFor(win *state.WindowScope) {
	if win == nil {
		win = a.mainWin
	}
	st := win.Confirms.TerminalRename
	if st == nil {
		return
	}
	win.Confirms.TerminalRename = nil
	win.SyncConfirmDialogSignals()
	if tab := a.findTerminalPanelTab(st.TabID); tab != nil && tab.Kind == state.PanelTerminal {
		tab.CustomTitle = strings.TrimSpace(st.Draft)
		if a.host.WindowSyncer != nil {
			a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
			a.host.WindowSyncer.NotifyPopoutWindows()
		}
	}
	a.signals.Notify(kit.DomainOverlays, kit.DomainPanel)
}

func (a *view) buildTerminalRenameDialog(win *state.WindowScope) {
	if win == nil {
		win = a.mainWin
	}
	pal := theme.Reader()
	overlayRev := a.signals.Signal(kit.DomainOverlays)

	ui.Show(func() bool {
		_ = overlayRev.Get()
		return win.Confirms.TerminalRename != nil
	}, func() {
		st := win.Confirms.TerminalRename
		if st == nil {
			return
		}
		draftSig := ui.NewSignal(st.Draft)
		st.FocusPending = false

		closeDialog := func() {
			win.Confirms.TerminalRename = nil
			win.SyncConfirmDialogSignals()
			a.signals.Notify(kit.DomainOverlays)
		}

		kit.ModalDialog(kit.ModalDialogSpec{
			BackdropKey: "term-ren-backdrop",
			DialogKey:   "term-ren-dialog",
			Label:       locales.TerminalRenameTitle,
			Width:       380,
			EstHeight:   164,
			OnClose:     closeDialog,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(14)).Children(func() {
					ui.Text(locales.TerminalRenameTitle).Style(
						s.FontSize(14), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					box, _ := form.TextField(form.TextFieldSpec{
						BoxKey:      "term-ren-box",
						InputKey:    "term-ren-input",
						Value:       draftSig,
						Ref:         &st.InputHandle,
						Label:       func() string { return locales.TerminalRenameTitle() },
						Placeholder: func() string { return locales.TerminalRenamePlaceholder() },
						Height:      32,
						FontSize:    13,
						AutoFocus:   true,
						OnChange:    func(v string) { st.Draft = v },
						OnTextKey: func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter {
								st.Draft = k.Text()
								a.commitTerminalRenameFor(win)
								return true
							}
							if k.Key == ui.KeyEscape {
								closeDialog()
								return true
							}
							return false
						},
					})
					box.Style(s.Width(s.Fill))
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.End)).Children(func() {
						kit.DialogActionButton("term-ren-cancel", locales.CommonCancel, kit.DialogToneSecondary, false, closeDialog)
						kit.DialogActionButton("term-ren-save", locales.ProjectEditSave, kit.DialogTonePrimary, false, func() { a.commitTerminalRenameFor(win) })
					})
				})
			},
		})
	})
}
