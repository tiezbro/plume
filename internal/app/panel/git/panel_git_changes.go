// panel_git_changes.go 渲染对齐 Electron ChangesView 的固定 Diff 工具栏、通栏暂存分区头与紧凑目录树列表。
package git

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	gitWideRowMinW    float32 = 380
	gitTreeIndentBase float32 = 12
	gitTreeIndentStep float32 = 14
)

func (a *view) gitCanSplitWidth(measured float32) bool {
	if measured <= 0 && a.host != nil && a.host.PanelBoundsWidth != nil {
		measured = a.host.PanelBoundsWidth()
	}
	// 因为首帧尚未测宽时若默认放行分栏会导致窄面板误按分栏挂载，仅在实测宽度达到阈值后才允许分栏。
	return measured >= diffstream.SplitMinWidth
}

type gitChangesToolbarKey struct {
	files, added, removed              int
	anyExpanded, canSplit, split, wrap bool
	treeView, reduced                  bool
	loc                                string
}

type gitCommentsKey struct {
	root  string
	count int
	loc   string
}

type gitChangesListKey struct {
	statusRev int
	treeView  bool
	root      string
	loc       string
}

func (a *view) ensureGitChangesCache(st *TabState) (*gitChangesCache, []gitutil.FileChange, []gitutil.FileChange) {
	if st == nil {
		return &gitChangesCache{}, nil, nil
	}
	cache := &st.changesCache
	staged, unstaged := splitGitChanges(st.Status.Changes)
	totalRaw := len(staged) + len(unstaged)
	if cache.rev != st.StatusRev || cache.count != totalRaw || cache.cwd != st.Cwd ||
		len(cache.stagedItems) != len(staged) || len(cache.unstagedItems) != len(unstaged) {
		cache.stagedItems, cache.stagedAdded, cache.stagedRemoved = gitChangeDiffItems(staged, true)
		cache.unstagedItems, cache.unstagedAdded, cache.unstagedRemoved = gitChangeDiffItems(unstaged, false)
		cache.stagedTree, cache.unstagedTree = nil, nil
		cache.rev, cache.count, cache.cwd = st.StatusRev, totalRaw, st.Cwd
	}
	return cache, staged, unstaged
}

func (a *view) buildGitChangesView(tabID int, st *TabState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	isCleanMemo := ui.NewMemo(func() bool {
		_ = panelRev.Get()
		sc, uc := splitGitChanges(st.Status.Changes)
		return len(sc) == 0 && len(uc) == 0 && !st.Loading
	})
	host := ui.Column().Key(fmt.Sprintf("git-changes-host-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := host.Size()
	canSplitMemo := ui.NewMemo(func() bool { return a.gitCanSplitWidth(hostSize.Get().Width) })

	host.Children(func() {
		ui.DynamicOn(isCleanMemo.Get, func(clean bool) {
			if clean {
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("git-clean-%d", tabID),
					Icon:      icons.Check,
					IconSize:  30,
					IconColor: pal.Peek().InkFaint,
					Title:     locales.GitCleanTitle,
					Subtitle: func() string {
						_ = panelRev.Get()
						return ComputeGitSyncPlan(st.Status, locales.In(c.Locale())).EmptyBody
					},
					SubColor: pal.Peek().InkMuted,
					SubSize:  13,
					Gap:      8,
				})
				return
			}
			anyExpandedMemo := ui.NewMemo(func() bool {
				_ = panelRev.Get()
				sc, uc := splitGitChanges(st.Status.Changes)
				for _, ch := range sc {
					if st.OpenStaged[ch.Path] {
						return true
					}
				}
				for _, ch := range uc {
					if st.OpenUnstaged[ch.Path] {
						return true
					}
				}
				return false
			})
			toolbarKeyMemo := ui.NewMemo(func() gitChangesToolbarKey {
				_ = panelRev.Get()
				cache, _, _ := a.ensureGitChangesCache(st)
				return gitChangesToolbarKey{
					files: len(cache.stagedItems) + len(cache.unstagedItems), added: cache.stagedAdded + cache.unstagedAdded,
					removed: cache.stagedRemoved + cache.unstagedRemoved, anyExpanded: anyExpandedMemo.Get(),
					canSplit: canSplitMemo.Get(), split: a.app.Prefs.DiffSplit, wrap: a.app.Prefs.DiffWrapEnabled(),
					treeView: a.app.Prefs.DiffTreeView, reduced: a.app.ReduceMotion() || pal.Get().Reduced, loc: c.Locale(),
				}
			})
			ui.DynamicOn(toolbarKeyMemo.Get, func(tk gitChangesToolbarKey) {
				a.buildGitDiffToolbar(tabID, tk.files, tk.added, tk.removed, tk.anyExpanded, tk.canSplit, tk.reduced, locales.In(tk.loc), func() {
					sc, uc := splitGitChanges(st.Status.Changes)
					a.toggleAllGitChanges(st, sc, uc)
				})
			})
			sc := kit.EnsureScroll(&st.ChangesScroll)
			scrollWrap := ui.Box().Key(fmt.Sprintf("git-changes-wrap-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			wrapSize := scrollWrap.Size()
			scrollWrap.Children(func() {
				layout.NativeScroll(fmt.Sprintf("git-changes-scroll-%d", tabID), sc, layout.NativeScrollOptions{
					TopInset: 4, BottomInset: func() float32 { return 4 },
				}, func() {
					ui.DynamicOn(func() gitChangesListKey {
						_ = panelRev.Get()
						return gitChangesListKey{statusRev: st.StatusRev, treeView: a.app.Prefs.DiffTreeView, root: st.Status.Root, loc: c.Locale()}
					}, func(lk gitChangesListKey) {
						m := locales.In(lk.loc)
						cache, staged, unstaged := a.ensureGitChangesCache(st)
						ui.Column().Key(fmt.Sprintf("git-changes-list-%d", tabID)).Style(s.Width(s.Fill), s.Padding(0, 0, 12, 0)).Children(func() {
							if len(cache.stagedItems) > 0 {
								a.buildGitChangeSection(gitChangeSectionSpec{
									tabID:      tabID,
									st:         st,
									cache:      cache,
									scopeKey:   "staged",
									title:      m.GitScopeStaged(),
									rawChanges: staged,
									items:      cache.stagedItems,
									added:      cache.stagedAdded,
									removed:    cache.stagedRemoved,
									staged:     true,
									canSplitFn: canSplitMemo.Get,
									m:          m,
								})
							}
							if len(cache.unstagedItems) > 0 {
								if len(cache.stagedItems) > 0 {
									ui.Box().Style(s.Width(s.Fill), s.Height(8), s.NoShrink(true))
									ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })))
								}
								a.buildGitChangeSection(gitChangeSectionSpec{
									tabID:      tabID,
									st:         st,
									cache:      cache,
									scopeKey:   "unstaged",
									title:      m.GitScopeUnstaged(),
									rawChanges: unstaged,
									items:      cache.unstagedItems,
									added:      cache.unstagedAdded,
									removed:    cache.unstagedRemoved,
									staged:     false,
									canSplitFn: canSplitMemo.Get,
									m:          m,
								})
							}
						})
					})
				}).Style(s.Width(s.Fill), s.Height(s.Fill))
				buildGitScrollFades(fmt.Sprintf("git-changes-fade-%d", tabID), sc, wrapSize, pal, func() bool { return !anyExpandedMemo.Get() })
			})
		})

		ui.DynamicOn(func() gitCommentsKey {
			_ = panelRev.Get()
			if st.Status.Root == "" {
				return gitCommentsKey{}
			}
			return gitCommentsKey{root: st.Status.Root, count: len(gitDiffComments.List(st.Status.Root)), loc: c.Locale()}
		}, func(ck gitCommentsKey) {
			if ck.root == "" || ck.count == 0 {
				return
			}
			m, repoRoot := locales.In(ck.loc), ck.root
			diffstream.CommentsBar(diffstream.CommentsBarSpec{
				Key:        fmt.Sprintf("git-comments-bar-%d", tabID),
				Count:      ck.count,
				CountLabel: m.GitP8CommentsCount(ck.count),
				ClearLabel: m.GitP8CommentsClear(),
				SendLabel:  m.GitP8CommentsSend(),
				OnClear: func() {
					a.clearDiffComments(repoRoot)
				},
				OnSend: func() {
					a.deliverDiffComments(st, repoRoot)
				},
			})
		})
	})
}

func (a *view) clearDiffComments(repoRoot string) {
	gitDiffComments.Clear(repoRoot)
	a.setDiffDraftFor(repoRoot, nil)
	a.app.Signals.Notify(kit.DomainPanel)
}

// deliverDiffComments 剥离评论路径的内部暂存/未暂存作用域前缀并格式化提示词，
// 优先经宿主通用会话投递回调发送，回调为空时回退为追加输入框草稿，投递后清空该仓库评论。
func (a *view) deliverDiffComments(st *TabState, repoRoot string) {
	comments := gitDiffComments.List(repoRoot)
	if len(comments) == 0 {
		return
	}
	cleaned := make([]diffstream.DiffComment, len(comments))
	for i, cm := range comments {
		cm.Path = cleanDiffCommentPath(cm.Path)
		cleaned[i] = cm
	}
	prompt := diffstream.FormatCommentsPrompt(repoRoot, cleaned)
	if prompt == "" {
		return
	}
	targetSID, popout := a.resolveGitTabOwnerSessionID(st)
	if a.host.SendDiffCommentsToAgent != nil {
		a.host.SendDiffCommentsToAgent(targetSID, prompt, popout)
	} else {
		a.draftGitPrompt(prompt)
	}
	a.clearDiffComments(repoRoot)
}

func gitChangeDiffItems(changes []gitutil.FileChange, staged bool) (items []gitutil.DiffItem, added, removed int) {
	items = make([]gitutil.DiffItem, 0, len(changes))
	for _, ch := range changes {
		var code byte
		var add, rem int
		if staged {
			code = ch.Index
			add, rem = ch.StagedAdded, ch.StagedRemoved
		} else if ch.Untracked {
			code = '?'
			add, rem = ch.UnstagedAdded, ch.UnstagedRemoved
		} else {
			code = ch.WorkTree
			add, rem = ch.UnstagedAdded, ch.UnstagedRemoved
		}
		if code == 0 || code == ' ' {
			code = 'M'
		}
		added += add
		removed += rem
		items = append(items, gitutil.DiffItem{
			Key: GitChangeDiffKey(ch.Path, staged), Path: ch.Path, OldPath: ch.OldPath,
			Status: code, Added: add, Removed: rem,
		})
	}
	return items, added, removed
}

// buildGitDiffToolbar 复用 diffstream.Toolbar 渲染 34px 固定工具栏，并附加树形/平铺切换按钮。
func (a *view) buildGitDiffToolbar(tabID, files, added, removed int, expanded, canSplit, reduced bool, m locales.Messages, onToggleAll func()) {
	wrapEnabled := a.app.Prefs.DiffWrapEnabled()
	wrapTip := m.GitDiffWrap()
	if wrapEnabled {
		wrapTip = m.GitDiffUnwrap()
	}
	diffstream.Toolbar(diffstream.ToolbarSpec{
		Key:            fmt.Sprintf("git-diff-bar-%d", tabID),
		FileCountText:  m.GitDiffFileCount(files),
		TotalAdded:     added,
		TotalRemoved:   removed,
		AnyExpanded:    expanded,
		CanSplit:       canSplit,
		Split:          func() bool { return a.app.Prefs.DiffSplit },
		Wrap:           wrapEnabled,
		Reduced:        reduced,
		ExpandAllTip:   m.GitDiffExpandAll(),
		CollapseAllTip: m.GitDiffCollapseAll(),
		UnifiedLabel:   m.GitDiffUnified(),
		SplitLabel:     m.GitDiffSplit(),
		WrapTip:        wrapTip,
		OnToggleAll:    onToggleAll,
		OnSplitChange: func(split bool) {
			a.app.Prefs.DiffSplit = split
			a.app.SavePreferences()
			a.app.Signals.Notify(kit.DomainPanel)
		},
		OnWrapToggle: func() {
			a.app.Prefs.DiffWrap = state.BoolPtr(!wrapEnabled)
			a.app.SavePreferences()
			a.app.Signals.Notify(kit.DomainPanel)
		},
		TailSlot: func() {
			treeTip, treeIcon := m.GitDiffTreeView(), icons.FolderTree
			if a.app.Prefs.DiffTreeView {
				treeTip, treeIcon = m.GitDiffFlatView(), icons.List
			}
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("git-diff-tree-%d", tabID),
				Icon:       treeIcon,
				Label:      func() string { return treeTip },
				Tooltip:    func() string { return treeTip },
				Size:       22,
				IconSize:   13,
				Radius:     theme.Reader().Peek().RBtn,
				Active:     func() bool { return a.app.Prefs.DiffTreeView },
				ShrinkZero: true,
				OnClick: func() {
					a.app.Prefs.DiffTreeView = !a.app.Prefs.DiffTreeView
					a.app.SavePreferences()
					a.app.Signals.Notify(kit.DomainPanel)
				},
			})
		},
	})
}

type gitChangeSectionSpec struct {
	tabID      int
	st         *TabState
	cache      *gitChangesCache
	scopeKey   string
	title      string
	rawChanges []gitutil.FileChange
	items      []gitutil.DiffItem
	added      int
	removed    int
	staged     bool
	canSplitFn func() bool
	m          locales.Messages
}

func (a *view) buildGitChangeSection(spec gitChangeSectionSpec) {
	tabID := spec.tabID
	st := spec.st
	scopeKey := spec.scopeKey
	staged := spec.staged
	m := spec.m

	pal, panelRev := theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	busyFn := a.gitBusyReader(st)
	changeByPath := make(map[string]gitutil.FileChange, len(spec.rawChanges))
	for _, ch := range spec.rawChanges {
		changeByPath[ch.Path] = ch
	}

	buildGitSectionBar(fmt.Sprintf("git-sec-%s-%d", scopeKey, tabID), spec.title, len(spec.items), spec.added, spec.removed, func() {
		if staged {
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("git-unstage-all-%d", tabID),
				Icon:       icons.Minus,
				Label:      func() string { return m.GitUnstageAll() },
				Tooltip:    func() string { return m.GitUnstageAll() },
				Size:       22,
				IconSize:   13,
				Radius:     pal.Peek().RBtn,
				Disabled:   busyFn,
				ShrinkZero: true,
				OnClick: func() {
					a.runGitMutation(st, m.GitUnstage(), func(ctx context.Context, root string) error { return gitutil.Unstage(ctx, root, "") }, nil)
				},
			})
			return
		}
		action.IconButton(action.IconSpec{
			Key:        fmt.Sprintf("git-stage-all-%d", tabID),
			Icon:       icons.Plus,
			Label:      func() string { return m.GitStageAll() },
			Tooltip:    func() string { return m.GitStageAll() },
			Size:       22,
			IconSize:   13,
			Radius:     pal.Peek().RBtn,
			Disabled:   busyFn,
			ShrinkZero: true,
			OnClick: func() {
				a.runGitMutation(st, m.GitStageAll(), func(ctx context.Context, root string) error { return gitutil.Stage(ctx, root, "") }, nil)
			},
		})
	})

	isOpen := func(path string) bool {
		if staged {
			return st.OpenStaged[path]
		}
		return st.OpenUnstaged[path]
	}
	onToggle := func(item gitutil.DiffItem) {
		if ch, ok := changeByPath[item.Path]; ok {
			a.toggleGitChangeFile(st, ch, staged)
		}
	}
	actionsFor := func(item gitutil.DiffItem) {
		ch, ok := changeByPath[item.Path]
		if !ok {
			return
		}
		rowKey := fmt.Sprintf("git-ch-%d-%s-%s", tabID, scopeKey, item.Path)
		if st.Status.Root != "" && item.Status != 'D' && !strings.HasSuffix(item.Path, "/") {
			full := filepath.Join(st.Status.Root, filepath.FromSlash(item.Path))
			action.IconButton(action.IconSpec{
				Key:        rowKey + "-preview",
				Icon:       icons.FileSearch,
				Label:      func() string { return m.GitDiffPreviewLabel() },
				Tooltip:    func() string { return m.GitDiffPreviewTooltip() },
				Size:       22,
				IconSize:   12,
				Radius:     pal.Peek().RBtn,
				ShrinkZero: true,
				OnClick: func() {
					if a.host.OpenFilePreview != nil {
						a.host.OpenFilePreview(full)
					}
				},
			})
		}
		if staged {
			action.IconButton(action.IconSpec{
				Key:        rowKey + "-unstage",
				Icon:       icons.Minus,
				Label:      func() string { return m.GitUnstage() },
				Tooltip:    func() string { return m.GitUnstage() },
				Size:       22,
				IconSize:   12,
				Radius:     pal.Peek().RBtn,
				Disabled:   busyFn,
				ShrinkZero: true,
				OnClick: func() {
					a.runGitMutation(st, m.GitUnstage(), func(ctx context.Context, root string) error { return gitutil.Unstage(ctx, root, ch.Path) }, nil)
				},
			})
			return
		}
		action.IconButton(action.IconSpec{
			Key:        rowKey + "-discard",
			Icon:       icons.RotateCcw,
			Label:      func() string { return m.GitDiscardChange() },
			Tooltip:    func() string { return m.GitDiscardChange() },
			Size:       22,
			IconSize:   12,
			Radius:     pal.Peek().RBtn,
			Tone:       action.IconToneDangerHover,
			Disabled:   busyFn,
			ShrinkZero: true,
			OnClick: a.onOverlayAction(func() {
				cp := ch
				st.DiscardConfirm = &cp
			}),
		})
		action.IconButton(action.IconSpec{
			Key:        rowKey + "-stage",
			Icon:       icons.Plus,
			Label:      func() string { return m.GitStage() },
			Tooltip:    func() string { return m.GitStageChange() },
			Size:       22,
			IconSize:   12,
			Radius:     pal.Peek().RBtn,
			Disabled:   busyFn,
			ShrinkZero: true,
			OnClick: func() {
				a.runGitMutation(st, m.GitStage(), func(ctx context.Context, root string) error { return gitutil.Stage(ctx, root, ch.Path) }, nil)
			},
		})
	}

	if a.app.Prefs.DiffTreeView {
		var tree *gitutil.TreeNode
		if spec.cache != nil {
			treeSlot := &spec.cache.unstagedTree
			if staged {
				treeSlot = &spec.cache.stagedTree
			}
			if *treeSlot == nil {
				*treeSlot = gitutil.BuildCompactTree(spec.items)
			}
			tree = *treeSlot
		} else {
			tree = gitutil.BuildCompactTree(spec.items)
		}
		a.buildGitDiffTreeNodes(gitDiffTreeSpec{
			tabID:       tabID,
			st:          st,
			scopeKey:    scopeKey,
			nodes:       tree.Children,
			depth:       0,
			isOpen:      isOpen,
			onToggle:    onToggle,
			actionsFor:  actionsFor,
			canSplitFn:  spec.canSplitFn,
			commentable: true,
		})
		return
	}
	for _, item := range spec.items {
		it := item
		a.buildGitDiffFileItem(gitDiffFileItemSpec{
			tabID:        tabID,
			st:           st,
			item:         it,
			openFn:       watchRev(panelRev, func() bool { return isOpen(it.Path) }),
			indent:       10,
			showDir:      true,
			canSplitFn:   spec.canSplitFn,
			commentable:  true,
			onToggle:     func() { onToggle(it) },
			extraActions: func() { actionsFor(it) },
		})
	}
}

func (a *view) generateCommitMessageIntoDialog(st *TabState) {
	if st == nil || st.disposed || st.Busy || st.CommitAction != "" || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	genPlan := a.resolveCommitGenPlan(true)
	if !genPlan.canGenerate() {
		a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: genPlan.reason, Type: "error"})
		return
	}
	st.Busy, st.CommitAction = true, "generating"
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
	root := st.Status.Root
	startRepoGen := st.repoGen
	tabCtx := a.tabLifeCtx(st)
	sessionID := a.app.CurrentID
	locale := cmp.Or(st.CommitLang, i18n.Locale())
	runOneshot := a.host.RunOneshotText
	rt := a.app.RT
	var ag *agent.Kernel
	if rt != nil {
		ag = rt.Agent
	}
	exec := func() (string, error) {
		patch, ok, err := gitutil.CollectCommitPatch(tabCtx, root)
		if err != nil || !ok {
			return "", cmp.Or(err, errors.New(locales.EnvGitCleanReason()))
		}
		return generateCommitMessageThreeTier(tabCtx, ag, genPlan, runOneshot, sessionID, root, patch.Patch, string(patch.Source), locale)
	}
	dispatch := rt.DispatchFn()
	if dispatch == nil {
		msg, err := exec()
		a.finishCommitGenIntoDialog(st, startRepoGen, msg, err)
		return
	}
	rt.Spawn(func() {
		msg, err := exec()
		dispatch(func() {
			a.finishCommitGenIntoDialog(st, startRepoGen, msg, err)
		})
	})
}
