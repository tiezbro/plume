// panel_git_view.go 渲染 Git 面板主框架、可选仓库切换条、34px 同步操作行与三视图导航栏。
package git

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type gitRootKey struct {
	hasCwd, broken, isRepo bool
}

type gitSyncRowKey struct {
	view                        state.GitPanelView
	roomForWords, busy, silent  bool
	syncKind, commitAction, loc string
	changeCount, statusRev      int
}

func (a *view) buildGitPane(tab *state.PanelTab) {
	if tab == nil || tab.Git == nil {
		return
	}
	pal, st := theme.Reader(), tab.Git
	st.EnsureMaps()
	panelRev := a.signals.Signal(kit.DomainPanel)

	rootKeyMemo := ui.NewMemo(func() gitRootKey {
		_ = panelRev.Get()
		st.EnsureMaps()
		return gitRootKey{hasCwd: strings.TrimSpace(st.Cwd) != "", broken: st.BrokenRepo && st.ErrText != "", isRepo: st.Loading || st.Status.IsRepo}
	})

	ui.DynamicOn(rootKeyMemo.Get, func(rk gitRootKey) {
		if !rk.hasCwd {
			return
		}
		if rk.broken {
			a.buildGitBrokenRepoEmpty(tab.Id, st)
			return
		}
		if !rk.isRepo {
			a.buildGitNoRepoEmpty(tab.Id, st)
			return
		}
		ui.Column().Key(fmt.Sprintf("git-pane-%d", tab.Id)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			a.buildGitHeader(tab.Id, st)
			ui.Show(watchRev(panelRev, func() bool { return st.RiskyRepoKind != gitutil.RiskyRepoNone }), func() {
				warnCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })
				ui.Row().Key(fmt.Sprintf("git-risky-banner-%d", tab.Id)).Style(
					s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Background(cur.Warning.Alpha(0.10)), s.BorderColor(cur.Warning.Alpha(0.28)))
					}),
				).Children(func() {
					ui.Icon(icons.TriangleAlert).Style(s.Width(13), s.Height(13), s.TextColor(warnCol), s.NoShrink(true))
					ui.Text(func() string {
						_ = panelRev.Get()
						if st.RiskyRepoKind == gitutil.RiskyRepoDotfiles {
							return locales.GitP8RiskyDotfilesRepo()
						}
						return locales.GitP8RiskyHomeRepo()
					}).Style(s.FontSize(11.5), s.LineHeight(1.4), s.TextColor(warnCol), s.Grow(1), s.MinWidth(0))
				})
			})
			ui.Show(watchRev(panelRev, func() bool { return st.ErrText != "" }), func() {
				ui.Row().Style(
					s.NoShrink(true), s.Width(s.Fill), s.Padding(6, 12), s.BorderWidth(0, 0, 1, 0),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Background(cur.Danger.Alpha(0.10)), s.BorderColor(cur.Danger.Alpha(0.24)))
					}),
				).Children(func() {
					ui.Text(watchRev(panelRev, func() string { return st.ErrText })).Style(
						s.FontSize(12),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
						s.Grow(1), s.MinWidth(0),
					)
				})
			})
			ui.DynamicOn(watchRev(panelRev, func() state.GitPanelView { return st.View }), func(v state.GitPanelView) {
				switch v {
				case state.GitViewHistory:
					a.buildGitHistoryView(tab, st)
				case state.GitViewBranches:
					a.buildGitBranchesView(tab, st)
				default:
					a.buildGitChangesView(tab, st)
				}
			})
		})
	})

	a.buildGitRepoPickerPopover(tab.Id, st)
	a.buildGitDiscardConfirmDialog(tab.Id, st)
	a.buildGitDeleteBranchConfirmDialog(tab.Id, st)
	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = panelRev.Get()
		return st.CommitDialogOpen
	}, func() {
		a.buildGitCommitDialog(tab.Id, st)
	})
}

// buildGitHeader 渲染对齐 Electron .git-header 的三段式头部：可选仓库切换条 + 34px 同步行 + 视图切换排。
func (a *view) buildGitHeader(tabID int, st *state.GitPanelState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.signals.Signal(kit.DomainPanel)
	ui.Column().Key(fmt.Sprintf("git-header-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Background(cur.Shell), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Show(watchRev(panelRev, func() bool {
			return len(st.Worktrees) > 1 || len(st.SubRepos) > 1
		}), func() {
			a.buildGitRepoPickerBar(tabID, st)
		})

		// 34px 同步行：分支名 + 上游状态 + 拉取 / 提交与推送 / 刷新（获取）
		syncRow := ui.Row().Key(fmt.Sprintf("git-sync-row-%d", tabID)).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Height(34), s.Padding(0, 10, 0, 12), s.Gap(6), s.Align(s.Center),
		)
		syncSize := syncRow.Size()
		faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
		syncRow.Children(func() {
			ui.Icon(icons.GitBranch).Style(s.Width(12.5), s.Height(12.5), s.TextColor(faintCol), s.NoShrink(true))
			ui.Text(func() string {
				_ = panelRev.Get()
				m := locales.In(c.Locale())
				branchText := ComputeGitSyncPlan(st.Status, m).Branch
				if st.Loading && branchText == "—" {
					return locales.CommonLoading()
				}
				return branchText
			}).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true), s.NoShrink(true))

			ui.Show(func() bool {
				_ = panelRev.Get()
				return ComputeGitSyncPlan(st.Status, locales.In(c.Locale())).Detail != ""
			}, func() {
				ui.Text(watchRev(panelRev, func() string {
					return ComputeGitSyncPlan(st.Status, locales.In(c.Locale())).Detail
				})).Style(
					s.FontSize(12.5), s.TextColor(faintCol), s.Padding(0, 0, 0, 4), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
			})
			ui.Spacer().Style(s.MinWidth(4))

			ui.DynamicOn(func() gitSyncRowKey {
				_ = panelRev.Get()
				w := syncSize.Get().Width
				sc, uc := splitGitChanges(st.Status.Changes)
				return gitSyncRowKey{
					view: st.View, roomForWords: w == 0 || w >= 260, syncKind: st.SyncKind, commitAction: st.CommitAction,
					busy: st.Busy, silent: st.SilentFetching, changeCount: len(sc) + len(uc), statusRev: st.StatusRev, loc: c.Locale(),
				}
			}, func(sk gitSyncRowKey) {
				m := locales.In(sk.loc)
				plan := ComputeGitSyncPlan(st.Status, m)
				if sk.view == state.GitViewChanges {
					pullRunning := sk.syncKind == "pull"
					pullDisabled := plan.Pull.Disabled || sk.busy || (sk.syncKind != "" && !pullRunning)
					a.buildGitSyncControl(gitSyncControlSpec{
						key:          fmt.Sprintf("git-sync-pull-%d", tabID),
						icon:         icons.ArrowDownToLine,
						word:         m.GitPull(),
						state:        plan.Pull,
						running:      pullRunning,
						cancellable:  true,
						disabled:     pullDisabled,
						roomForWords: sk.roomForWords,
						m:            m,
						onClick: func() {
							a.runGitRemoteSync(st, "pull", m.GitPull(), gitutil.Pull)
						},
					})

					pushWord := m.GitPush()
					if plan.NeverPublished {
						pushWord = m.GitPublish()
					}
					pushState := plan.Push
					if sk.changeCount > 0 && !plan.CanPush {
						pushState.Tip = m.GitOpenCommitDialog()
					}
					pushRunning := sk.syncKind == "push" || sk.commitAction != ""
					pushDisabled := (sk.busy && sk.commitAction == "") || (sk.syncKind != "" && sk.syncKind != "push")
					a.buildGitSyncControl(gitSyncControlSpec{
						key:          fmt.Sprintf("git-sync-push-%d", tabID),
						icon:         icons.ArrowUpFromLine,
						word:         pushWord,
						state:        pushState,
						running:      pushRunning,
						cancellable:  sk.syncKind == "push",
						disabled:     pushDisabled,
						roomForWords: sk.roomForWords,
						m:            m,
						onClick: func() {
							if st.SyncKind == "push" {
								a.cancelGitRemoteSync(st)
								return
							}
							sc, uc := splitGitChanges(st.Status.Changes)
							a.openGitCommitDialog(st, len(sc), len(uc))
						},
					})
				}

				fetchRunning := sk.syncKind == "fetch"
				silentRunning := !fetchRunning && sk.silent
				fetchTip, fetchIcon := m.GitRefreshRemote(), icons.RefreshCw
				if fetchRunning {
					fetchTip, fetchIcon = m.GitCancelRefresh(), icons.Close
				} else if silentRunning {
					fetchTip, fetchIcon = m.GitP8CancelSilentFetch(), icons.Close
				}
				action.IconButton(action.IconSpec{
					Key:        fmt.Sprintf("git-refresh-%d", tabID),
					Icon:       fetchIcon,
					Label:      func() string { return fetchTip },
					Tooltip:    func() string { return fetchTip },
					Size:       22,
					IconSize:   12,
					Radius:     pal.Peek().RBtn,
					Active:     func() bool { return fetchRunning || silentRunning },
					Disabled:   func() bool { return sk.busy || (sk.syncKind != "" && !fetchRunning) },
					ShrinkZero: true,
					OnClick: func() {
						if silentRunning {
							a.cancelSilentGitFetch(st)
							return
						}
						a.runGitRemoteSync(st, "fetch", m.GitRefreshLabel(), gitutil.Fetch)
					},
				})
			})
		})

		a.buildGitViewNav(tabID, st)
	})
}

func (a *view) buildGitViewNav(tabID int, st *state.GitPanelState) {
	controlCursor := theme.ControlCursor()

	c, pal, panelRev := ui.Current(), theme.Reader(), a.signals.Signal(kit.DomainPanel)
	navRow := ui.Row().Key(fmt.Sprintf("git-views-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Padding(0, 12, 8, 10), s.Gap(2), s.Align(s.Center),
	)
	navSize := navRow.Size()
	changeCountMemo := ui.NewMemo(func() int {
		_ = panelRev.Get()
		sc, uc := splitGitChanges(st.Status.Changes)
		return len(sc) + len(uc)
	})
	type navEntry struct {
		id      state.GitPanelView
		key     string
		labelFn func(locales.Messages) string
		icon    *ui.SVG
		hasCnt  bool
	}
	entries := []navEntry{
		{id: state.GitViewChanges, key: "changes", labelFn: func(m locales.Messages) string { return m.GitViewChanges() }, icon: icons.GitCompare, hasCnt: true},
		{id: state.GitViewHistory, key: "history", labelFn: func(m locales.Messages) string { return m.GitViewHistory() }, icon: icons.GitCommit},
		{id: state.GitViewBranches, key: "branches", labelFn: func(m locales.Messages) string { return m.GitViewBranches() }, icon: icons.GitBranch},
	}
	navRow.Children(func() {
		ui.DynamicOn(func() bool {
			w := navSize.Get().Width
			return w > 0 && w < 330
		}, func(narrowNav bool) {
			for _, ent := range entries {
				item := ent
				activeFn := watchRev(panelRev, func() bool { return st.View == item.id })
				onSelect := func() {
					st.View = item.id
					if item.id == state.GitViewHistory {
						a.loadGitHistory(st, false)
					} else if item.id == state.GitViewBranches {
						a.loadGitBranches(st, false)
					}
					a.signals.Notify(kit.DomainPanel)
				}
				labelFn := func() string { return item.labelFn(locales.In(c.Locale())) }
				if narrowNav {
					tipFn := func() string {
						lbl := labelFn()
						if item.hasCnt {
							if cnt := changeCountMemo.Get(); cnt > 0 {
								return fmt.Sprintf("%s (%d)", lbl, cnt)
							}
						}
						return lbl
					}
					var badgeFn func() int
					if item.hasCnt {
						badgeFn = changeCountMemo.Get
					}
					action.IconButton(action.IconSpec{
						Key:        fmt.Sprintf("git-nav-%s-%d", item.key, tabID),
						Icon:       item.icon,
						Label:      labelFn,
						Tooltip:    tipFn,
						Size:       26,
						IconSize:   13,
						Radius:     pal.Peek().RBtn,
						Active:     activeFn,
						Badge:      badgeFn,
						ShrinkZero: true,
						OnClick:    onSelect,
					})
					continue
				}
				btn := ui.ButtonBase().Key(fmt.Sprintf("git-nav-%s-%d", item.key, tabID)).Group().Style(
					s.Height(26), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor), s.NoShrink(true),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if activeFn() {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.CardHover), theme.HoverAttr(cur.Animating))
						}
						return s.Of(s.Radius(cur.RBtn), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
					}),
				).Label(labelFn)
				btn.Children(func() {
					fgAttr := theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						if activeFn() {
							return s.TextColor(cur.Ink)
						}
						return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)), s.GroupPressed(s.TextColor(cur.Ink)))
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(item.icon).Style(s.Width(12.5), s.Height(12.5), s.NoShrink(true), fgAttr)
						ui.Text(labelFn).Style(s.FontSize(13), s.SingleLine(true), fgAttr)
						if item.hasCnt {
							ui.Show(func() bool { return changeCountMemo.Get() > 0 }, func() {
								ui.Text(func() string { return fmt.Sprintf("%d", changeCountMemo.Get()) }).Style(
									s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.SingleLine(true),
								)
							})
						}
					})
				})
				btn.OnClick(onSelect)
			}
		})
	})
}

type gitSyncControlSpec struct {
	key          string
	icon         *ui.SVG
	word         string
	state        GitSyncButton
	running      bool
	cancellable  bool
	disabled     bool
	roomForWords bool
	m            locales.Messages
	onClick      func()
}

func (a *view) buildGitSyncControl(spec gitSyncControlSpec) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	tip := spec.state.Tip
	if spec.running && spec.cancellable {
		tip = spec.m.GitCancelAction(spec.word)
	}
	if !spec.roomForWords || !spec.state.Emphasis || spec.running {
		ic, badge := spec.icon, 0
		if spec.running && spec.cancellable {
			ic = icons.Close
		}
		if !spec.running && spec.state.HasCount {
			badge = spec.state.Count
		}
		action.IconButton(action.IconSpec{
			Key:        spec.key,
			Icon:       ic,
			Label:      func() string { return tip },
			Tooltip:    func() string { return tip },
			Size:       22,
			IconSize:   12,
			Radius:     pal.Peek().RBtn,
			Active:     func() bool { return spec.running },
			Emphasis:   spec.state.Emphasis,
			Badge:      func() int { return badge },
			Disabled:   func() bool { return spec.disabled },
			ShrinkZero: true,
			OnClick:    spec.onClick,
		})
		return
	}
	text := spec.word
	if spec.state.HasCount {
		text = fmt.Sprintf("%s %d", spec.word, spec.state.Count)
	}
	btn := ui.ButtonBase().Key(spec.key).Style(
		s.Height(22), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if spec.disabled {
				return s.Of(s.Radius(cur.RBtn), s.Background(s.Transparent), s.Opacity(0.40), theme.HoverAttr(cur.Animating))
			}
			return s.Of(
				s.Radius(cur.RBtn), s.Background(s.Transparent), s.Cursor(controlCursor()),
				s.Hover(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Label(tip).Tooltip(tip).Disabled(spec.disabled)
	inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Icon(spec.icon).Style(s.Width(12), s.Height(12), s.TextColor(inkCol), s.NoShrink(true))
			ui.Text(text).Style(s.FontSize(12), s.FontWeight(500), s.FontFeatures("tnum"), s.TextColor(inkCol), s.SingleLine(true))
		})
	})
	if !spec.disabled {
		btn.OnClick(spec.onClick)
	}
}

func (a *view) buildGitRepoPickerBar(tabID int, st *state.GitPanelState) {
	pal, panelRev := theme.Reader(), a.signals.Signal(kit.DomainPanel)
	type pickerSnap struct {
		label      string
		count      int
		isWorktree bool
	}
	snapMemo := ui.NewMemo(func() pickerSnap {
		_ = panelRev.Get()
		entries := gitRepoPickerEntries(st, a.currentSessionCWD())
		if len(entries) <= 1 {
			return pickerSnap{}
		}
		cur := entries[0]
		for _, ent := range entries {
			if sameGitScope(st.Cwd, st.Status.Root, ent.Path, ent.Path) {
				cur = ent
				break
			}
		}
		return pickerSnap{label: cur.Label, count: len(entries), isWorktree: cur.IsWorktree}
	})
	openReader := a.watchOverlayBool(func() bool { return st.RepoMenuOpen })
	bar := ui.ButtonBase().Key(fmt.Sprintf("git-repo-picker-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(32), s.Padding(0, 12), s.BorderWidth(0, 0, 1, 0), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if openReader() {
				bg = cur.CardHover
			}
			return s.Of(s.BorderColor(cur.LineSoft), s.Background(bg), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	).Label(locales.GitRepoSwitch).Expanded(openReader).Ref(&st.RepoMenuAnchor)
	faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	bar.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(func() *ui.SVG {
				if snapMemo.Get().isWorktree {
					return icons.GitBranchPlus
				}
				return icons.Folder
			}).Style(s.Width(12.5), s.Height(12.5), s.TextColor(faintCol), s.NoShrink(true))
			ui.Text(func() string { return snapMemo.Get().label }).Style(
				s.FontSize(13),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
				s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			ui.Text(func() string { return fmt.Sprintf("%d", snapMemo.Get().count) }).Style(s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(faintCol), s.NoShrink(true))
			anim.RotatingChevron(openReader, 12, faintCol, 0, false)
		})
	})
	bar.OnClick(a.onOverlayAction(func() { st.RepoMenuOpen = !st.RepoMenuOpen }))
}
