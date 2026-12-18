// panel_git_empty.go 渲染 Git 面板空态/仓库异常态、仓库切换弹层及放弃改动/删除分支确认弹窗。
package git

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	uiaction "plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildGitBrokenRepoEmpty(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	panelRev := a.app.Signals.Signal(kit.DomainPanel)
	ui.DynamicOn(c.Locale, func(loc string) {
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key:       fmt.Sprintf("git-broken-%d", tabID),
			Icon:      icons.CircleAlert,
			IconSize:  30,
			IconColor: pal.Peek().InkFaint,
			Title:     func() string { return locales.In(loc).GitBrokenRepoTitle() },
			Gap:       10,
			Actions: func() {
				ui.Column().Style(s.Width(280), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Gap(12)).Children(func() {
					layout.NativeScroll(fmt.Sprintf("git-problem-scroll-%d", tabID), nil, layout.NativeScrollOptions{
						MaxHeight: 144, DisableBounce: true, TopInset: 4, BottomInset: func() float32 { return 4 },
					}, func() {
						ui.Box().Style(s.Width(s.Fill), s.Padding(10)).Children(func() {
							ui.Text(watchRev(panelRev, func() string { return st.ErrText })).Style(
								s.Font("monospace"), s.FontSize(12), s.LineHeight(1.5),
								s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							).Selectable()
						})
					}).Style(s.BorderWidth(1), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.Line))
					}))
					uiaction.Button(uiaction.ButtonSpec{
						Key:      fmt.Sprintf("git-diagnose-%d", tabID),
						Label:    locales.GitDiagnose,
						Icon:     icons.Sparkles,
						IconSize: 13,
						Tone:     uiaction.TonePrimary,
						Size:     uiaction.SizeSM,
						Disabled: a.gitBusyReader(st),
						OnClick:  func() { a.draftGitPrompt(locales.GitBrokenRepoPrompt(st.ErrText)) },
					})
				})
			},
		})
	})
}

func (a *view) buildGitNoRepoEmpty(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	busyFn := a.gitBusyReader(st)
	ui.DynamicOn(c.Locale, func(loc string) {
		m := locales.In(loc)
		subTitle := ""
		if len(st.SubRepos) > 0 {
			subTitle = m.GitSubReposHint()
		}
		kit.PanelPlaceholder(kit.PlaceholderSpec{
			Key:       fmt.Sprintf("git-notrepo-%d", tabID),
			Icon:      icons.GitBranch,
			IconSize:  30,
			IconColor: pal.Peek().InkFaint,
			Title:     func() string { return m.GitNoRepoTitle() },
			Subtitle:  func() string { return subTitle },
			SubColor:  pal.Peek().InkFaint,
			SubSize:   12,
			Gap:       10,
			Actions: func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
					if len(st.SubRepos) > 0 {
						ui.Text(locales.GitSubReposTitle).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })))
						ui.Column().Style(s.MaxWidth(280), s.Width(s.Fill), s.Gap(4)).Children(func() {
							for _, repoDir := range st.SubRepos {
								targetDir, rel := repoDir, repoDir
								if r, rerr := filepath.Rel(st.Cwd, targetDir); rerr == nil && r != "" {
									rel = r
								}
								shortPath := kit.ShortenHomePath(targetDir)
								uiaction.RowSurface(primitive.ClickableBoxSpec{
									Key:     "git-subrepo-" + targetDir,
									Label:   func() string { return rel },
									Tooltip: func() string { return shortPath },
									Tone:    primitive.ToneBare,
									Radius:  primitive.RadiusSM,
									Height:  28,
									Padding: s.Padding(0, 8),
									ExtraStyle: []s.Attr{
										s.BorderWidth(1),
										theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
											return s.Of(
												s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.LineSoft),
												s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
											)
										}),
									},
									OnClick: func() {
										a.switchGitPanelCWD(st, targetDir)
										a.notifyPersistNeeded(tabID)
									},
									Children: func(primitive.InteractiveState) {
										ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
											ui.Icon(icons.GitBranch).Style(
												s.Width(12.5), s.Height(12.5), s.NoShrink(true),
												s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
											)
											ui.Text(rel).Style(
												s.FontSize(12),
												s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
												s.SingleLine(true), s.Grow(1), s.MinWidth(0),
											).TruncateMiddle()
										})
									},
								})
							}
						})
					}
					ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						uiaction.Button(uiaction.ButtonSpec{
							Key:      fmt.Sprintf("git-init-%d", tabID),
							Label:    locales.GitInitRepo,
							Icon:     icons.GitBranch,
							IconSize: 13,
							Tone:     uiaction.TonePrimary,
							Size:     uiaction.SizeSM,
							Disabled: busyFn,
							OnClick:  func() { a.initGitRepoInPanel(st) },
						})
						uiaction.Button(uiaction.ButtonSpec{
							Key:      fmt.Sprintf("git-let-agent-%d", tabID),
							Label:    locales.GitLetAgent,
							Icon:     icons.Sparkles,
							IconSize: 13,
							Tone:     uiaction.ToneOutline,
							Size:     uiaction.SizeSM,
							Disabled: busyFn,
							OnClick:  func() { a.draftGitPrompt(locales.GitNoRepoPrompt(st.Cwd)) },
						})
					})
				})
			},
		})
	})
}

type gitRepoPickerEntry struct {
	Path       string
	Label      string
	Branch     string
	IsWorktree bool
}

func gitRepoPickerEntries(st *TabState, baseCWD string) []gitRepoPickerEntry {
	if st == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []gitRepoPickerEntry
	for _, wt := range st.Worktrees {
		clean := filepath.Clean(wt.Path)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		label := strings.TrimSpace(wt.Label)
		if label == "" {
			label = filepath.Base(clean)
		}
		out = append(out, gitRepoPickerEntry{Path: clean, Label: label, Branch: wt.Branch, IsWorktree: wt.IsWorktree})
	}
	if len(st.SubRepos) > 1 {
		for _, repoDir := range st.SubRepos {
			clean := filepath.Clean(repoDir)
			if clean == "" || seen[clean] {
				continue
			}
			seen[clean] = true
			label := filepath.Base(clean)
			if baseCWD != "" {
				if rel, err := filepath.Rel(baseCWD, clean); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
					label = filepath.ToSlash(rel)
				}
			}
			out = append(out, gitRepoPickerEntry{Path: clean, Label: label})
		}
	}
	return out
}

func (a *view) buildGitRepoPickerPopover(tabID int, st *TabState) {
	c := ui.Current()
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainPanel)
		return st.RepoMenuOpen && (len(st.Worktrees) > 1 || len(st.SubRepos) > 1)
	}, overlay.PopoverHostOptions{}, func() {
		entries := gitRepoPickerEntries(st, a.app.CurrentSessionCWD())
		if len(entries) <= 1 {
			return
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       fmt.Sprintf("git-repo-menu-%d", tabID),
			Anchor:    st.RepoMenuAnchor,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthWide,
			MaxHeight: overlay.PopoverMaxHeight,
			Label:     locales.GitRepoSwitch,
			OnClose:   a.onOverlayAction(func() { st.RepoMenuOpen = false }),
			Body: func(ui.Element) {
				ui.DynamicOn(c.Locale, func(loc string) {
					for i, ent := range entries {
						entry := ent
						ic := icons.Folder
						if entry.IsWorktree {
							ic = icons.GitBranchPlus
						}
						selected := sameGitScope(st.Cwd, st.Status.Root, entry.Path, entry.Path)
						sub := entry.Branch
						if sub == "" && entry.IsWorktree {
							sub = locales.In(loc).GitSyncDetached()
						}
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:      fmt.Sprintf("git-wt-%d-%d", tabID, i),
							Title:    entry.Label,
							Subtitle: sub,
							Tooltip:  entry.Path,
							Icon:     ic,
							IconSize: 13,
							Selected: func() bool { return selected },
							OnClick: func() {
								st.RepoMenuOpen = false
								a.app.Signals.Notify(kit.DomainOverlays)
								if !selected {
									a.switchGitPanelCWD(st, entry.Path)
									a.notifyPersistNeeded(tabID)
								}
							},
						})
					}
				})
			},
		})
	})
}

func (a *view) buildGitDiscardConfirmDialog(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	ui.Show(a.watchOverlayBool(func() bool { return st.DiscardConfirm != nil }), func() {
		if st.DiscardConfirm == nil {
			return
		}
		dc := *st.DiscardConfirm
		ui.DynamicOn(c.Locale, func(loc string) {
			m := locales.In(loc)
			overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
				DialogKey:    fmt.Sprintf("git-discard-dlg-%d", tabID),
				Title:        m.GitDiscardConfirm(filepath.Base(dc.Path)),
				Detail:       m.GitDiscardDetail(),
				Icon:         icons.TriangleAlert,
				IconColor:    pal.Peek().Danger,
				CancelKey:    fmt.Sprintf("git-dc-cancel-%d", tabID),
				CancelLabel:  func() string { return m.CommonCancel() },
				ConfirmKey:   fmt.Sprintf("git-dc-ok-%d", tabID),
				ConfirmLabel: m.GitDiscardChange(),
				ConfirmTone:  overlay.DialogToneDanger,
				OnCancel:     a.onOverlayAction(func() { st.DiscardConfirm = nil }),
				OnConfirm: func() {
					st.DiscardConfirm = nil
					a.app.Signals.Notify(kit.DomainOverlays)
					a.runGitMutation(st, m.GitDiscardChange(), func(ctx context.Context, root string) error {
						return gitutil.Discard(ctx, root, dc)
					}, nil)
				},
			})
		})
	})
}

func (a *view) buildGitDeleteBranchConfirmDialog(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	ui.Show(a.watchOverlayBool(func() bool { return st.DeleteBranchConfirm != "" }), func() {
		branch := st.DeleteBranchConfirm
		if branch == "" {
			return
		}
		ui.DynamicOn(c.Locale, func(loc string) {
			m := locales.In(loc)
			overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
				DialogKey:    fmt.Sprintf("git-del-branch-dlg-%d", tabID),
				Title:        m.GitBranchesDeleteConfirm(branch),
				Detail:       m.GitBranchesDeleteDetail(),
				Icon:         icons.TriangleAlert,
				IconColor:    pal.Peek().Danger,
				CancelKey:    fmt.Sprintf("git-db-cancel-%d", tabID),
				CancelLabel:  func() string { return m.CommonCancel() },
				ConfirmKey:   fmt.Sprintf("git-db-ok-%d", tabID),
				ConfirmLabel: m.CommonDelete(),
				ConfirmTone:  overlay.DialogToneDanger,
				OnCancel:     a.onOverlayAction(func() { st.DeleteBranchConfirm = "" }),
				OnConfirm: func() {
					st.DeleteBranchConfirm = ""
					a.app.Signals.Notify(kit.DomainOverlays)
					a.runGitMutation(st, m.GitBranchesDelete(), func(ctx context.Context, root string) error {
						return gitutil.DeleteBranch(ctx, root, branch)
					}, func() { a.loadGitBranches(st, true) })
				},
			})
		})
	})
}

func (a *view) cachedGitStatusFor(cwd string) (*gitutil.Status, bool) {
	if cwd == "" {
		return nil, false
	}
	if a.app.Workspace.GitStatusPath == cwd && a.app.Workspace.GitStatus != nil {
		cp := *a.app.Workspace.GitStatus
		return &cp, true
	}
	if e := a.app.Workspace.WorkspaceCache[cwd]; e != nil && e.HasGit {
		cp := e.GitStatus
		return &cp, true
	}
	if st, ok := a.app.Workspace.GitStatusCache[cwd]; ok {
		cp := st
		return &cp, true
	}
	return nil, false
}

func (a *view) findVisibleGitPanelForCWD(cwd string) *TabState {
	if cwd == "" || a.host == nil || len(a.host.tabs) == 0 {
		return nil
	}
	root := ""
	if st, ok := a.cachedGitStatusFor(cwd); ok && st != nil {
		root = st.Root
	}
	if a.host.VisibleTabIDs != nil {
		for _, id := range a.host.VisibleTabIDs() {
			if st := a.host.tabState(id); st != nil && sameGitScope(st.Cwd, st.Status.Root, cwd, root) {
				return st
			}
		}
		return nil
	}
	for _, id := range a.host.sortedTabIDs() {
		if st := a.host.tabs[id]; st != nil && st.Visible && sameGitScope(st.Cwd, st.Status.Root, cwd, root) {
			return st
		}
	}
	return nil
}

// populateEnvironmentGitHost 向环境卡片视图填充当前会话的共享 Git 快照、分支缓存与单飞安全回调。
func (a *view) populateEnvironmentGitHost(host *envview.Host, cwd string) {
	cwd = strings.TrimSpace(cwd)
	hasProject := a.app.CurrentProject() != nil
	if !hasProject && host.SessionID != "" {
		if ses, ok := a.app.FindSession(host.SessionID); ok && strings.TrimSpace(ses.ProjectID) != "" {
			hasProject = true
		}
	}
	host.HasProject = hasProject
	host.GitSwitching = a.app.Workspace.BranchSwitching
	if cwd == "" {
		return
	}
	st, checked := a.cachedGitStatusFor(cwd)
	if !checked && !a.app.Workspace.GitStatusBusy && a.host.RefreshGitStatusFor != nil {
		a.host.RefreshGitStatusFor(cwd, false)
	}
	if checked && st != nil {
		host.GitRepoChecked, host.GitRepoProblem = true, st.ErrReason
		host.GitIsRepo, host.GitStatus = st.IsRepo && st.ErrReason == "", st
		if st.IsDefaultBranch {
			host.GitDefaultBranch = st.Branch
		}
	}
	readBranches := func() *gitutil.BranchList {
		if list, ok := a.app.Workspace.BranchCache[cwd]; ok {
			cp := list
			return &cp
		}
		if e := a.app.Workspace.WorkspaceCache[cwd]; e != nil && e.HasBranch {
			cp := e.Branches
			return &cp
		}
		return nil
	}
	host.GitBranches = func() *gitutil.BranchList {
		_ = a.app.Signals.Watch(kit.DomainComposer)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return readBranches()
	}
	host.OnRefreshGit = func(dir string) {
		if a.app.Workspace.GitStatusBusy && a.app.Workspace.GitStatusPath == dir {
			return
		}
		if a.host.RefreshGitStatusFor != nil {
			a.host.RefreshGitStatusFor(dir, true)
		}
	}
	host.OnLoadBranches = func(dir string) {
		if a.app.Workspace.BranchLoadingCWD != dir && a.host.LoadBranchesFor != nil {
			a.host.LoadBranchesFor(dir)
		}
	}
	host.OnInitGit = a.initEnvGitRepo
	host.OnSwitchBranch = a.host.SwitchGitBranch
	host.OnCreateBranch = a.host.CreateAndSwitchGitBranch
	host.OnOpenCommitDialog = a.openEnvCommitDialog
	host.OnGitAction = func(dir string, action envview.GitActionKind, _ string) {
		a.runEnvGitQuickAction(dir, action)
	}
}

func (a *view) initEnvGitRepo(cwd string) {
	cwd = strings.TrimSpace(cwd)
	win := a.app.CurrentWindow()
	if cwd == "" || win.EnvCard.GitWork.Initializing {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		return
	}
	win.EnvCard.GitWork.Initializing = true
	win.NotifyEnvCardChanged()
	a.app.Signals.Notify(kit.DomainOverlays)
	go func() {
		err := gitutil.InitRepo(context.Background(), cwd)
		update(func() {
			win.EnvCard.GitWork.Initializing = false
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(locales.GitInitRepo(), err.Error()), Type: "error"})
				win.NotifyEnvCardChanged()
				a.app.Signals.Notify(kit.DomainOverlays)
				return
			}
			win.NotifyEnvCardChanged()
			a.syncAfterEnvOrPanelGitMutation(cwd)
		})
	}()
}

type commitGenTier string

const (
	commitGenTierDirect      commitGenTier = "direct"
	commitGenTierOneshot     commitGenTier = "oneshot"
	commitGenTierUnavailable commitGenTier = "unavailable"
)

type commitGenPlan struct {
	tier        commitGenTier
	modelCfg    state.ComposerModel
	directModel agent.Model
	pricing     *llm.ModelPricing
	reason      string
}

func (p commitGenPlan) canGenerate() bool { return p.tier != commitGenTierUnavailable && p.tier != "" }
