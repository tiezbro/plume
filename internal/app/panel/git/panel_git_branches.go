// panel_git_branches.go 渲染对齐 Electron BranchesView 的本地/远程分支列表、新建分支、删除与双分支 Diff 对比视图。
package git

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	llmops "plume/internal/core/llm/ops"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) loadGitBranches(st *TabState, force bool) {
	if st == nil || st.disposed || !st.Status.IsRepo || st.Status.Root == "" || (!force && (st.BranchesLoaded || st.BranchesLoading)) {
		return
	}
	st.BranchesGen++
	gen, root := st.BranchesGen, st.Status.Root
	update := a.app.RT.DispatchFn()
	if update == nil {
		st.BranchesLoading = false
		return
	}
	st.BranchesLoading = true
	go func() {
		list, err := gitutil.ListBranches(context.Background(), root)
		update(func() {
			if st.disposed || st.BranchesGen != gen {
				return
			}
			st.BranchesLoading, st.BranchesLoaded, st.Branches = false, true, list
			if err != nil {
				st.Branches = gitutil.BranchList{}
			}
			a.app.Signals.Notify(kit.DomainPanel)
			if err == nil {
				a.notifyPopoutWindows()
			}
		})
	}()
}

func gitCompareBranchChoices(st *TabState) (locals []string, remotes []string) {
	if st == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, br := range st.Branches.Local {
		if br != "" && !seen[br] {
			seen[br] = true
			locals = append(locals, br)
		}
	}
	if up := strings.TrimSpace(st.Status.Upstream); up != "" && !seen[up] {
		seen[up] = true
		remotes = append(remotes, up)
	}
	for _, br := range st.Branches.Remote {
		if br != "" && !seen[br] {
			seen[br] = true
			remotes = append(remotes, br)
		}
	}
	return locals, remotes
}

func defaultGitComparePair(st *TabState) (base, head string, ok bool) {
	locals, remotes := gitCompareBranchChoices(st)
	all := make([]string, 0, len(locals)+len(remotes))
	all = append(all, locals...)
	all = append(all, remotes...)
	if len(all) < 2 {
		return "", "", false
	}
	head = cmp.Or(st.Branches.Current, st.Status.Branch, all[0])
	for _, cand := range all {
		if cand != head {
			return cand, head, true
		}
	}
	return "", "", false
}

func (a *view) startGitBranchCompare(st *TabState, base, head string) {
	if st == nil || st.disposed || !st.Status.IsRepo || st.Status.Root == "" || base == "" || head == "" {
		return
	}
	st.EnsureMaps()
	st.CompareBase = base
	st.CompareHead = head
	st.CompareBaseMenuOpen = false
	st.CompareHeadMenuOpen = false
	st.CompareFiles = nil
	st.CompareOpenFiles, st.CompareGen = map[string]bool{}, st.CompareGen+1
	update := a.app.RT.DispatchFn()
	if update == nil {
		st.CompareLoading = false
		a.app.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
		return
	}
	st.CompareLoading = true
	a.app.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
	gen, root := st.CompareGen, st.Status.Root
	go func() {
		files, err := gitutil.RefDiffFiles(context.Background(), root, base, head)
		update(func() {
			if st.disposed || st.CompareGen != gen || st.CompareBase != base || st.CompareHead != head {
				return
			}
			st.CompareLoading, st.CompareFiles = false, files
			if err != nil {
				st.CompareFiles = nil
			}
			a.app.Signals.Notify(kit.DomainPanel)
			if err == nil {
				a.notifyPopoutWindows()
			}
		})
	}()
}

func (a *view) toggleGitCompareFile(st *TabState, base, head string, ch gitutil.RefFileChange) {
	st.EnsureMaps()
	key := "r:" + base + ".." + head + ":" + ch.Path
	if st.CompareOpenFiles[ch.Path] {
		delete(st.CompareOpenFiles, ch.Path)
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	st.CompareOpenFiles[ch.Path] = true
	fileCopy := ch
	a.loadGitDiffCacheEntry(st, key, ch.Path, func(ctx context.Context, root string) (gitutil.FileDiffDetail, error) {
		return gitutil.RefFileDiffDetail(ctx, root, base, head, fileCopy)
	})
	a.app.Signals.Notify(kit.DomainPanel)
}

func (a *view) submitGitNewBranch(st *TabState) {
	if st == nil {
		return
	}
	name := strings.TrimSpace(st.NewBranchName)
	if name == "" {
		return
	}
	a.runGitMutation(st, locales.GitBranchesNew(), func(ctx context.Context, root string) error {
		return gitutil.CreateBranch(ctx, root, name)
	}, func() {
		st.CreatingBranch = false
		st.NewBranchName = ""
		a.loadGitBranches(st, true)
	})
}

type (
	gitBrViewKey struct {
		loading          bool
		cmpBase, cmpHead string
	}
	gitBrCmpKey struct {
		loading    bool
		gen, count int
		loc        string
	}
	gitBrWTKey struct {
		n, rev int
		loc    string
	}
	gitBrListKey struct {
		gen, rev     int
		cur, up, loc string
	}
)

func (a *view) buildGitBranchesView(tabID int, st *TabState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	if !st.BranchesLoaded && !st.BranchesLoading {
		c.Post(func() { a.loadGitBranches(st, false) })
	}
	sc := kit.EnsureScroll(&st.BranchesScroll)
	host := ui.Box().Key(fmt.Sprintf("git-br-wrap-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := host.Size()
	canSplitMemo := ui.NewMemo(func() bool { return a.gitCanSplitWidth(hostSize.Get().Width) })

	host.Children(func() {
		ui.DynamicOn(func() gitBrViewKey {
			_ = panelRev.Get()
			return gitBrViewKey{loading: st.BranchesLoading && len(st.Branches.Local) == 0 && len(st.Branches.Remote) == 0, cmpBase: st.CompareBase, cmpHead: st.CompareHead}
		}, func(bk gitBrViewKey) {
			if bk.loading {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(locales.CommonLoading).Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				})
				return
			}
			layout.NativeScroll(fmt.Sprintf("git-br-scroll-%d", tabID), sc, layout.NativeScrollOptions{
				TopInset: 4, BottomInset: func() float32 { return 4 },
			}, func() {
				ui.Column().Key(fmt.Sprintf("git-br-list-%d", tabID)).Style(s.Width(s.Fill), s.Padding(4, 6, 10, 6)).Children(func() {
					if bk.cmpBase != "" && bk.cmpHead != "" {
						a.buildGitBranchCompareView(tabID, st, canSplitMemo.Get)
						return
					}
					a.buildGitBranchListView(tabID, st)
				})
			}).Style(s.Width(s.Fill), s.Height(s.Fill))
			buildGitScrollFades(
				fmt.Sprintf("git-br-fade-%d", tabID), sc, hostSize, pal,
				watchRev(panelRev, func() bool { return len(st.CompareOpenFiles) == 0 }),
			)
		})
	})
}

func (a *view) buildGitBranchCompareView(tabID int, st *TabState, canSplitFn func() bool) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	ui.DynamicOn(func() gitBrCmpKey {
		_ = panelRev.Get()
		return gitBrCmpKey{loading: st.CompareLoading, gen: st.CompareGen, count: len(st.CompareFiles), loc: c.Locale()}
	}, func(ck gitBrCmpKey) {
		m := locales.In(ck.loc)
		var totalAdd, totalRem int
		for _, f := range st.CompareFiles {
			totalAdd += f.Added
			totalRem += f.Removed
		}
		ui.Row().Key(fmt.Sprintf("git-cmp-head-%d", tabID)).Style(
			s.Width(s.Fill), s.Padding(6, 4, 8, 4), s.Gap(4), s.Margin(0, 0, 4, 0), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("git-cmp-back-%d", tabID),
				Icon:       icons.ArrowLeft,
				Label:      func() string { return m.GitBranchesBack() },
				Tooltip:    func() string { return m.GitBranchesBack() },
				Size:       22,
				IconSize:   13,
				Radius:     pal.Peek().RBtn,
				ShrinkZero: true,
				OnClick: func() {
					st.CompareBase, st.CompareHead, st.CompareFiles = "", "", nil
					st.CompareBaseMenuOpen, st.CompareHeadMenuOpen = false, false
					a.app.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
				},
			})
			a.buildGitCompareBranchPicker(tabID, st, true, st.CompareBase)
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("git-cmp-swap-%d", tabID),
				Icon:       icons.ArrowRightLeft,
				Label:      func() string { return m.GitBranchesCompare() },
				Tooltip:    func() string { return m.GitBranchesCompare() },
				Size:       22,
				IconSize:   12,
				Radius:     pal.Peek().RBtn,
				ShrinkZero: true,
				OnClick: func() {
					a.startGitBranchCompare(st, st.CompareHead, st.CompareBase)
				},
			})
			a.buildGitCompareBranchPicker(tabID, st, false, st.CompareHead)
			ui.Spacer().Style(s.MinWidth(4))
			if !ck.loading {
				gitDiffStatRow(totalAdd, totalRem, false)
			}
		})
		a.buildGitCompareBranchPopovers(tabID, st)
		switch {
		case ck.loading:
			ui.Box().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(m.GitBranchesComparing()).Style(s.FontSize(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
			})
		case ck.count == 0:
			ui.Box().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(m.GitBranchesIdentical()).Style(s.FontSize(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
			})
		default:
			keyPrefix := "r:" + st.CompareBase + ".." + st.CompareHead + ":"
			for _, f := range st.CompareFiles {
				fc := f
				a.buildGitDiffFileItem(gitDiffFileItemSpec{
					tabID:      tabID,
					st:         st,
					item:       refFileDiffItem(keyPrefix, fc),
					openFn:     watchRev(panelRev, func() bool { return st.CompareOpenFiles[fc.Path] }),
					indent:     10,
					showDir:    true,
					canSplitFn: canSplitFn,
					onToggle: func() {
						a.toggleGitCompareFile(st, st.CompareBase, st.CompareHead, fc)
					},
				})
			}
		}
	})
}

func (a *view) buildGitBranchListView(tabID int, st *TabState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	creatingMemo := ui.NewMemo(watchRev(panelRev, func() bool { return st.CreatingBranch }))
	busyFn := a.gitBusyReader(st)

	ui.Show(watchRev(panelRev, func() bool { return len(st.Worktrees) > 1 }), func() {
		ui.DynamicOn(func() gitBrWTKey {
			_ = panelRev.Get()
			return gitBrWTKey{n: len(st.Worktrees), rev: st.StatusRev, loc: c.Locale()}
		}, func(k gitBrWTKey) {
			m := locales.In(k.loc)
			buildGitPlainGroupHeader(m.GitBranchesWorkspace(), len(st.Worktrees), nil)
			for i, wt := range st.Worktrees {
				a.buildGitCheckoutRow(tabID, fmt.Sprintf("git-chk-%d-%d", tabID, i), st, wt, m)
			}
		})
	})

	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6, 4, 6), s.Gap(6), s.Align(s.Center)).Children(func() {
		faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
		ui.Text(locales.GitBranchesLocal).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(faintCol), s.SingleLine(true), s.NoShrink(true))
		ui.Text(watchRev(panelRev, func() string {
			return fmt.Sprintf("%d", len(st.Branches.Local))
		})).Style(
			s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(faintCol), s.SingleLine(true), s.NoShrink(true),
		)
		ui.Spacer().Style(s.MinWidth(4))
		ui.Show(watchRev(panelRev, func() bool {
			_, _, ok := defaultGitComparePair(st)
			return ok
		}), func() {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("git-br-cmp-any-%d", tabID),
				Icon:       icons.GitCompare,
				Label:      locales.GitBranchesCompare,
				Tooltip:    locales.GitBranchesCompare,
				Size:       22,
				IconSize:   12.5,
				Radius:     pal.Peek().RBtn,
				Disabled:   busyFn,
				ShrinkZero: true,
				OnClick: func() {
					if base, head, ok := defaultGitComparePair(st); ok {
						a.startGitBranchCompare(st, base, head)
					}
				},
			})
		})
		newTipFn := func() string {
			if creatingMemo.Get() {
				return locales.GitBranchesCancelNew()
			}
			return locales.GitBranchesNew()
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        fmt.Sprintf("git-br-new-toggle-%d", tabID),
			Label:      newTipFn,
			Tooltip:    newTipFn,
			Tone:       primitive.ToneGhost,
			Radius:     primitive.RadiusBtn,
			Width:      22,
			Height:     22,
			ShrinkZero: true,
			Align:      s.Center,
			Justify:    s.Center,
			Disabled:   busyFn,
			OnClick: func() {
				st.CreatingBranch, st.NewBranchName = !st.CreatingBranch, ""
				a.app.Signals.Notify(kit.DomainPanel)
			},
			Children: func(ist primitive.InteractiveState) {
				ui.Icon(func() *ui.SVG {
					if creatingMemo.Get() {
						return icons.Close
					}
					return icons.GitBranchPlus
				}).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(ist.IconColor))
			},
		})
	})

	ui.Show(creatingMemo.Get, func() {
		nameSig := ui.NewSignal(st.NewBranchName)
		blankMemo := ui.NewMemo(func() bool { return strings.TrimSpace(nameSig.Get()) == "" })
		ui.Row().Key(fmt.Sprintf("git-br-new-form-%d", tabID)).Style(s.Width(s.Fill), s.Padding(0, 4, 6, 4), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 10), s.Align(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card)) }),
			).Children(func() {
				in := ui.TextInputBase(nameSig).Placeholder(locales.GitBranchesNamePlaceholder).
					OnChange(func() { st.NewBranchName = nameSig.Peek() }).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEnter && strings.TrimSpace(k.Text()) != "" {
							st.NewBranchName = k.Text()
							a.submitGitNewBranch(st)
							return true
						}
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							st.CreatingBranch, st.NewBranchName = false, ""
							a.app.Signals.Notify(kit.DomainPanel)
							return true
						}
						return false
					})
				in.Key(fmt.Sprintf("git-br-new-in-%d", tabID)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint)) }),
				).Label(locales.GitBranchesNew).AutoFocus().Ref(&st.NewBranchInput)
			})
			action.Button(action.ButtonSpec{
				Key:      fmt.Sprintf("git-br-new-ok-%d", tabID),
				Label:    locales.GitBranchesCreateAndSwitch,
				Tooltip:  func() string { return locales.GitBranchesCreateAndSwitch() },
				Icon:     icons.GitBranchPlus,
				IconSize: 13.5,
				Tone:     action.TonePrimary,
				Size:     action.SizeSM,
				Disabled: func() bool { return busyFn() || blankMemo.Get() },
				OnClick: func() {
					st.NewBranchName = nameSig.Peek()
					a.submitGitNewBranch(st)
				},
			})
		})
	})

	ui.DynamicOn(func() gitBrListKey {
		_ = panelRev.Get()
		return gitBrListKey{gen: st.BranchesGen, rev: st.StatusRev, cur: cmp.Or(st.Branches.Current, st.Status.Branch), up: st.Status.Upstream, loc: c.Locale()}
	}, func(lk gitBrListKey) {
		m, current := locales.In(lk.loc), lk.cur
		for _, br := range st.Branches.Local {
			a.buildGitBranchRow(tabID, st, br, br == current, false, current, m)
		}
		remotes := st.Branches.Remote
		if lk.up != "" && !strings.Contains("\x00"+strings.Join(remotes, "\x00")+"\x00", "\x00"+lk.up+"\x00") {
			remotes = append([]string{lk.up}, remotes...)
		}
		if len(remotes) > 0 {
			buildGitPlainGroupHeader(m.GitBranchesRemote(), len(remotes), nil)
			for _, br := range remotes {
				a.buildGitBranchRow(tabID, st, br, false, true, current, m)
			}
		}
	})
}

func generateCommitMessageThreeTier(
	ctx context.Context,
	ag *agent.Kernel,
	plan commitGenPlan,
	runOneshot func(ctx context.Context, model state.ComposerModel, sessionID, cwd, systemPrompt, userPrompt string) (string, pluginapi.EngineTurnUsage, error),
	sessionID, root, patch, source, locale string,
) (string, error) {
	switch plan.tier {
	case commitGenTierDirect:
		msg, reply, err := llmops.GenerateCommitMessage(ctx, plan.directModel, sessionID, patch, source, locale)
		if ag != nil && strings.TrimSpace(sessionID) != "" {
			_ = ag.RecordSpend(ctx, agent.SpendRecordFromReply(sessionID, plan.modelCfg.ProviderID, plan.modelCfg.ModelID, plan.pricing, reply))
		}
		return msg, err
	case commitGenTierOneshot:
		if runOneshot == nil || !plan.modelCfg.EngineMeta().SupportsOneshotText() {
			return "", errors.New(plan.reason)
		}
		if strings.TrimSpace(patch) == "" {
			return "", errors.New("commit patch is empty")
		}
		sysPrompt, userPrompt := llmops.BuildCommitPrompt(patch, source, locale)
		startedAt := time.Now().UnixMilli()
		raw, usage, err := runOneshot(ctx, plan.modelCfg, sessionID, root, sysPrompt, userPrompt)
		recordCommitOneshotSpend(ctx, ag, sessionID, plan.modelCfg, plan.pricing, usage, startedAt)
		if err != nil {
			return "", err
		}
		if cleaned := llmops.CleanCommitMessage(raw); cleaned != "" {
			return cleaned, nil
		}
		return "", errors.New("external engine returned empty commit message")
	default:
		return "", errors.New(cmp.Or(plan.reason, locales.EnvGitGenerateFailed()))
	}
}

func (a *view) directCommitModelCandidates() []state.ComposerModel {
	out := make([]state.ComposerModel, 0, len(a.app.Models)+3)
	addByID := func(want string) {
		if w := strings.TrimSpace(want); w != "" {
			for _, m := range a.app.Models {
				if m.Id == w || m.ModelID == w {
					out = append(out, m)
					return
				}
			}
		}
	}
	if active, ok := a.app.ActiveModel(); ok {
		out = append(out, active)
	}
	addByID(a.app.Prefs.TitleModel)
	addByID(a.app.Prefs.Model)
	return append(out, a.app.Models...)
}

func (a *view) finishCommitGenIntoDialog(st *TabState, msg string, err error) {
	if st == nil || st.disposed {
		return
	}
	st.Busy, st.CommitAction = false, ""
	if err != nil || strings.TrimSpace(msg) == "" {
		desc := ""
		if err != nil {
			desc = err.Error()
		}
		a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: desc, Type: "error"})
	} else {
		st.CommitMsg = strings.TrimSpace(msg)
	}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
}

func (a *view) buildGitCompareBranchPicker(tabID int, st *TabState, isBase bool, currentBranch string) {
	side := "head"
	anchorRef := &st.CompareHeadAnchor
	openFn := a.watchOverlayBool(func() bool { return st.CompareHeadMenuOpen })
	if isBase {
		side = "base"
		anchorRef = &st.CompareBaseAnchor
		openFn = a.watchOverlayBool(func() bool { return st.CompareBaseMenuOpen })
	}
	*anchorRef = action.Button(action.ButtonSpec{
		Key:          fmt.Sprintf("git-cmp-pick-%s-%d", side, tabID),
		Label:        func() string { return currentBranch },
		Tooltip:      func() string { return currentBranch },
		Icon:         icons.GitBranch,
		TrailingIcon: icons.ChevronDown,
		IconSize:     11.5,
		Tone:         action.ToneGhost,
		Size:         action.SizeSM,
		FontWeight:   500,
		MaxWidth:     150,
		Expanded:     openFn,
		HasExpanded:  true,
		OnClick: a.onOverlayAction(func() {
			if isBase {
				st.CompareBaseMenuOpen = !st.CompareBaseMenuOpen
				st.CompareHeadMenuOpen = false
			} else {
				st.CompareHeadMenuOpen = !st.CompareHeadMenuOpen
				st.CompareBaseMenuOpen = false
			}
		}),
	})
}

func (a *view) buildGitCompareBranchPopovers(tabID int, st *TabState) {
	c := ui.Current()
	renderPicker := func(isBase bool) {
		side := "head"
		if isBase {
			side = "base"
		}
		overlay.PopoverHost(func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			if isBase {
				return st.CompareBaseMenuOpen
			}
			return st.CompareHeadMenuOpen
		}, overlay.PopoverHostOptions{}, func() {
			anchor := st.CompareHeadAnchor
			selected := st.CompareHead
			if isBase {
				anchor = st.CompareBaseAnchor
				selected = st.CompareBase
			}
			locals, remotes := gitCompareBranchChoices(st)
			overlay.Popover(overlay.PopoverSpec{
				Key:       fmt.Sprintf("git-cmp-menu-%s-%d", side, tabID),
				Anchor:    anchor,
				Placement: overlay.PlacementBottom,
				Align:     overlay.AlignStart,
				Width:     overlay.PopoverWidthDefault,
				MaxHeight: 260,
				Label:     locales.GitBranchesCompare,
				OnClose: a.onOverlayAction(func() {
					if isBase {
						st.CompareBaseMenuOpen = false
					} else {
						st.CompareHeadMenuOpen = false
					}
				}),
				Body: func(ui.Element) {
					ui.DynamicOn(c.Locale, func(loc string) {
						m := locales.In(loc)
						emitList := func(sectionTitle string, items []string) {
							if len(items) == 0 {
								return
							}
							overlay.MenuSection("", sectionTitle, 4)
							for _, br := range items {
								branchName := br
								overlay.MenuItem(overlay.MenuItemSpec{
									Key:      fmt.Sprintf("git-cmp-opt-%s-%d-%s", side, tabID, branchName),
									Title:    branchName,
									Icon:     icons.GitBranch,
									IconSize: 12,
									Selected: func() bool { return branchName == selected },
									OnClick: func() {
										nextBase, nextHead := st.CompareBase, st.CompareHead
										if isBase {
											nextBase = branchName
										} else {
											nextHead = branchName
										}
										a.startGitBranchCompare(st, nextBase, nextHead)
									},
								})
							}
						}
						emitList(m.GitBranchesLocal(), locals)
						if len(locals) > 0 && len(remotes) > 0 {
							overlay.MenuSeparator()
						}
						emitList(m.GitBranchesRemote(), remotes)
					})
				},
			})
		})
	}
	renderPicker(true)
	renderPicker(false)
}
