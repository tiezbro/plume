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
	"plume/internal/app/state/kit/enginecaps"
	"plume/internal/core/agent"
	llmops "plume/internal/core/llm/ops"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) loadGitBranches(st *state.GitPanelState, force bool) {
	if st == nil || !st.Status.IsRepo || st.Status.Root == "" || (!force && (st.BranchesLoaded || st.BranchesLoading)) {
		return
	}
	st.BranchesLoading, st.BranchesGen = true, st.BranchesGen+1
	gen, root, update := st.BranchesGen, st.Status.Root, a.RT.Dispatch
	go func() {
		list, err := gitutil.ListBranches(context.Background(), root)
		update(func() {
			if st.BranchesGen != gen {
				return
			}
			st.BranchesLoading, st.BranchesLoaded, st.Branches = false, true, list
			if err != nil {
				st.Branches = gitutil.BranchList{}
			}
			a.Signals.Notify(kit.DomainPanel)
			if err == nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		})
	}()
}

func (a *view) startGitBranchCompare(st *state.GitPanelState, base, head string) {
	if st == nil || !st.Status.IsRepo || st.Status.Root == "" || base == "" || head == "" {
		return
	}
	st.EnsureMaps()
	st.CompareBase = base
	st.CompareHead = head
	st.CompareLoading = true
	st.CompareFiles = nil
	st.CompareOpenFiles, st.CompareGen = map[string]bool{}, st.CompareGen+1
	a.Signals.Notify(kit.DomainPanel)
	gen, root, update := st.CompareGen, st.Status.Root, a.RT.Dispatch
	go func() {
		files, err := gitutil.RefDiffFiles(context.Background(), root, base, head)
		update(func() {
			if st.CompareGen != gen || st.CompareBase != base || st.CompareHead != head {
				return
			}
			st.CompareLoading, st.CompareFiles = false, files
			if err != nil {
				st.CompareFiles = nil
			}
			a.Signals.Notify(kit.DomainPanel)
			if err == nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		})
	}()
}

func (a *view) toggleGitCompareFile(st *state.GitPanelState, base, head string, ch gitutil.RefFileChange) {
	st.EnsureMaps()
	key := "r:" + base + ".." + head + ":" + ch.Path
	if st.CompareOpenFiles[ch.Path] {
		delete(st.CompareOpenFiles, ch.Path)
		a.Signals.Notify(kit.DomainPanel)
		return
	}
	st.CompareOpenFiles[ch.Path] = true
	fileCopy := ch
	a.loadGitDiffCacheEntry(st, key, ch.Path, func(ctx context.Context, root string) (gitutil.FileDiffDetail, error) {
		return gitutil.RefFileDiffDetail(ctx, root, base, head, fileCopy)
	})
	a.Signals.Notify(kit.DomainPanel)
}

func (a *view) submitGitNewBranch(st *state.GitPanelState) {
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

func (a *view) buildGitBranchesView(tab *state.PanelTab, st *state.GitPanelState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.Signals.Signal(kit.DomainPanel)
	if !st.BranchesLoaded && !st.BranchesLoading {
		c.Post(func() { a.loadGitBranches(st, false) })
	}
	sc := kit.EnsureScroll(&st.BranchesScroll)
	host := ui.Box().Key(fmt.Sprintf("git-br-wrap-%d", tab.Id)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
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
			layout.NativeScroll(fmt.Sprintf("git-br-scroll-%d", tab.Id), sc, layout.NativeScrollOptions{
				TopInset: 4, BottomInset: func() float32 { return 4 },
			}, func() {
				ui.Column().Key(fmt.Sprintf("git-br-list-%d", tab.Id)).Style(s.Width(s.Fill), s.Padding(4, 6, 10, 6)).Children(func() {
					if bk.cmpBase != "" && bk.cmpHead != "" {
						a.buildGitBranchCompareView(tab.Id, st, canSplitMemo.Get)
						return
					}
					a.buildGitBranchListView(tab.Id, st)
				})
			}).Style(s.Width(s.Fill), s.Height(s.Fill))
			buildGitScrollFades(
				fmt.Sprintf("git-br-fade-%d", tab.Id), sc, hostSize, pal,
				watchRev(panelRev, func() bool { return len(st.CompareOpenFiles) == 0 }),
			)
		})
	})
}

func (a *view) buildGitBranchCompareView(tabID int, st *state.GitPanelState, canSplitFn func() bool) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.Signals.Signal(kit.DomainPanel)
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
			s.Width(s.Fill), s.Padding(6, 4, 8, 4), s.Gap(6), s.Margin(0, 0, 4, 0), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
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
					a.Signals.Notify(kit.DomainPanel)
				},
			})
			inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
			ui.Text(st.CompareBase).Style(s.FontSize(13), s.TextColor(inkCol), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			ui.Text("→").Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.SingleLine(true), s.NoShrink(true))
			ui.Text(st.CompareHead).Style(s.FontSize(13), s.TextColor(inkCol), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			ui.Spacer().Style(s.MinWidth(4))
			if !ck.loading {
				gitDiffStatRow(totalAdd, totalRem, false)
			}
		})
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

func (a *view) buildGitBranchListView(tabID int, st *state.GitPanelState) {
	controlCursor := theme.ControlCursor()

	c, pal, panelRev := ui.Current(), theme.Reader(), a.Signals.Signal(kit.DomainPanel)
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
				a.buildGitCheckoutRow(fmt.Sprintf("git-chk-%d-%d", tabID, i), st, wt, m)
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
		newTipFn := func() string {
			if creatingMemo.Get() {
				return locales.GitBranchesCancelNew()
			}
			return locales.GitBranchesNew()
		}
		btn := ui.ButtonBase().Key(fmt.Sprintf("git-br-new-toggle-%d", tabID)).Style(
			s.Width(22), s.Height(22), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Background(s.Transparent), s.TextColor(cur.Icon), s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)), theme.HoverAttr(cur.Animating))
			}),
		).Label(newTipFn).Tooltip(newTipFn).Disabled(busyFn)
		btn.Children(func() {
			ui.Icon(func() *ui.SVG {
				if creatingMemo.Get() {
					return icons.Close
				}
				return icons.GitBranchPlus
			}).Style(s.Width(13), s.Height(13), s.NoShrink(true))
		})
		btn.OnClick(func() {
			st.CreatingBranch, st.NewBranchName = !st.CreatingBranch, ""
			a.Signals.Notify(kit.DomainPanel)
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
							a.Signals.Notify(kit.DomainPanel)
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
		if runOneshot == nil || !enginecaps.SupportsOneshotText(plan.modelCfg) {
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
	out := make([]state.ComposerModel, 0, len(a.Models)+3)
	addByID := func(want string) {
		if w := strings.TrimSpace(want); w != "" {
			for _, m := range a.Models {
				if m.Id == w || m.ModelID == w {
					out = append(out, m)
					return
				}
			}
		}
	}
	if active, ok := a.ActiveModel(); ok {
		out = append(out, active)
	}
	addByID(a.Prefs.TitleModel)
	addByID(a.Prefs.Model)
	return append(out, a.Models...)
}

func (a *view) finishCommitGenIntoDialog(st *state.GitPanelState, msg string, err error) {
	st.Busy, st.CommitAction = false, ""
	if err != nil || strings.TrimSpace(msg) == "" {
		desc := ""
		if err != nil {
			desc = err.Error()
		}
		a.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: desc, Type: "error"})
	} else {
		st.CommitMsg = strings.TrimSpace(msg)
	}
	a.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
}
