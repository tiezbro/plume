// panel_git_branch_rows.go 渲染分支视图的分组标题、工作区检出行、分支操作行、提交弹窗浮层及静默 fetch 取消控制。
package git

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildGitPlainGroupHeader(label string, count int, actions func()) {
	pal := theme.Reader()
	faint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6, 4, 6), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(faint), s.SingleLine(true), s.NoShrink(true))
		ui.Text(fmt.Sprintf("%d", count)).Style(s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(faint), s.SingleLine(true), s.NoShrink(true))
		ui.Spacer().Style(s.MinWidth(4))
		if actions != nil {
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(actions)
		}
	})
}

func (a *view) buildGitCheckoutRow(tabID int, key string, st *TabState, entry gitutil.WorktreeRef, m locales.Messages) {
	pal := theme.Reader()
	here := entry.Path == st.Status.Root || entry.Path == st.Cwd
	ic, brText := icons.FolderGit2, entry.Branch
	if entry.IsWorktree {
		ic = icons.GitBranchPlus
	}
	if brText == "" {
		brText = m.GitSyncDetached()
	}
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   func() string { return entry.Label },
		Tooltip: func() string { return entry.Path },
		Tone:    primitive.ToneGhost,
		Radius:  primitive.RadiusBtn,
		Padding: s.Padding(4, 6),
		OnClick: func() {
			if !here {
				a.switchGitPanelCWD(st, entry.Path)
				a.notifyPersistNeeded(tabID)
			}
		},
		Children: func(primitive.InteractiveState) {
			markCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color {
				if here {
					return cur.Accent
				}
				return cur.InkFaint
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(ic).Style(s.Width(12), s.Height(12), s.TextColor(markCol), s.NoShrink(true))
				ui.Text(entry.Label).Style(s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					if here {
						return s.TextColor(cur.Accent)
					}
					return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
				}))
				ui.Text(brText).Style(s.FontSize(12), s.TextColor(markCol), s.SingleLine(true), s.MaxWidth(150), s.NoShrink(true))
			})
		},
	})
}

func (a *view) buildGitBranchRow(tabID int, st *TabState, name string, current, remote bool, headBranch string, m locales.Messages) {
	pal := theme.Reader()
	busyFn := a.gitBusyReader(st)
	scope := "l"
	if remote {
		scope = "r"
	}
	rowKey, hovered := fmt.Sprintf("git-br-%d-%s-%s", tabID, scope, name), ui.NewSignal(false)
	row := ui.Row().Key(rowKey).Group().Style(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 6), s.Align(s.Center), s.Gap(6),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	)
	row.OnHover(hovered.Set)
	row.Children(func() {
		ui.Icon(icons.GitBranch).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
			if current {
				return cur.Accent
			}
			return cur.InkFaint
		})))
		ui.Text(name).Style(s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			if current {
				return s.TextColor(cur.Ink)
			}
			return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
		}))

		if current {
			ui.Text(m.GitBranchesCurrent()).Style(
				s.FontSize(12),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.SingleLine(true), s.NoShrink(true),
			)
			return
		}
		ui.Show(hovered, func() {
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(func() {
				if headBranch != "" && headBranch != name {
					action.IconButton(action.IconSpec{
						Key:        rowKey + "-cmp",
						Icon:       icons.GitCompare,
						Label:      func() string { return m.GitBranchesCompare() },
						Tooltip:    func() string { return m.GitBranchesCompare() },
						Size:       22,
						IconSize:   12,
						Radius:     pal.Peek().RBtn,
						ShrinkZero: true,
						OnClick:    func() { a.startGitBranchCompare(st, name, headBranch) },
					})
				}
				if !remote {
					action.IconButton(action.IconSpec{
						Key:        rowKey + "-del",
						Icon:       icons.Trash2,
						Label:      func() string { return m.GitBranchesDelete() },
						Tooltip:    func() string { return m.GitBranchesDelete() },
						Size:       22,
						IconSize:   12,
						Radius:     pal.Peek().RBtn,
						Tone:       action.IconToneDangerHover,
						Disabled:   busyFn,
						ShrinkZero: true,
						OnClick:    a.onOverlayAction(func() { st.DeleteBranchConfirm = name }),
					})
				}
				swIcon, swTip := icons.ArrowRightLeft, m.GitBranchesSwitchTo()
				if remote {
					swIcon, swTip = icons.GitPullRequestArrow, m.GitBranchesCheckoutRemote()
				}
				action.IconButton(action.IconSpec{
					Key:        rowKey + "-sw",
					Icon:       swIcon,
					Label:      func() string { return swTip },
					Tooltip:    func() string { return swTip },
					Size:       22,
					IconSize:   13,
					Radius:     pal.Peek().RBtn,
					Disabled:   busyFn,
					ShrinkZero: true,
					OnClick: func() {
						a.runGitMutation(st, swTip, func(ctx context.Context, root string) error {
							return gitutil.SwitchBranch(ctx, root, name)
						}, func() { a.loadGitBranches(st, true) })
					},
				})
			})
		})
	})
}

func (a *view) buildGitCommitTargetBranchRow(tabID int, st *TabState, newBrSig *ui.Signal[string], branchReader func() string, disabled func() bool) {
	pal := theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(locales.GitCommitTo).Style(
			s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true), s.NoShrink(true),
		)
		ui.DynamicOn(func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return st.CommitTargetNew
		}, func(targetNew bool) {
			if targetNew {
				ui.Row().Style(
					s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0, 6, 0, 8), s.Gap(6), s.Align(s.Center), s.BorderWidth(1),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineFloat)) }),
				).Children(func() {
					ui.Icon(icons.GitBranch).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.NoShrink(true))
					in := ui.TextInputBase(newBrSig).
						Placeholder(locales.GitCommitNewBranchPlaceholder).
						OnChange(func() { st.CommitNewBranch = newBrSig.Peek() }).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Mods == 0 && k.Key == ui.KeyEscape {
								st.CommitTargetNew, st.CommitNewBranch = false, ""
								a.app.Signals.Notify(kit.DomainOverlays)
								return true
							}
							return false
						})
					in.Key(fmt.Sprintf("git-new-br-in-%d", tabID)).Style(
						s.Grow(1), s.MinWidth(0), s.FontSize(13),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint)) }),
					).Label(locales.GitCommitNewBranch).Disabled(disabled).AutoFocus().Ref(&st.CommitNewBranchInput)
					action.IconButton(action.IconSpec{
						Key:      fmt.Sprintf("git-new-br-cancel-%d", tabID),
						Icon:     icons.Close,
						Label:    locales.CommonCancel,
						Size:     20,
						IconSize: 12,
						Radius:   pal.Peek().RSM,
						OnClick: a.onOverlayAction(func() {
							st.CommitTargetNew = false
							st.CommitNewBranch = ""
						}),
					})
				})
				return
			}
			menuOpen := a.watchOverlayBool(func() bool { return st.CommitBranchMenuOpen })
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      fmt.Sprintf("git-target-br-%d", tabID),
				Label:    branchReader,
				Tone:     primitive.ToneGhost,
				Radius:   primitive.RadiusBtn,
				Height:   26,
				Padding:  s.Padding(0, 8),
				Active:   menuOpen,
				Expanded: menuOpen,
				Disabled: disabled,
				Ref:      &st.CommitBranchAnchor,
				OnClick:  a.onOverlayAction(func() { st.CommitBranchMenuOpen = !st.CommitBranchMenuOpen }),
				Children: func(primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
						ui.Icon(icons.GitBranch).Style(
							s.Width(13), s.Height(13), s.NoShrink(true),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						)
						ui.Text(branchReader).Style(
							s.FontSize(13), s.FontWeight(500),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
							s.SingleLine(true), s.MaxWidth(260),
						)
						kit.DropdownChevron(
							fmt.Sprintf("git-cm-br-chev-%d", tabID), menuOpen, 12,
							theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted }),
						)
					})
				},
			})
		})
	})
}

func (a *view) buildGitCommitDialogPopovers(tabID int, st *TabState, branchReader func() string) {
	c := ui.Current()
	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.CommitBranchMenuOpen
	}, overlay.PopoverHostOptions{}, func() {
		branch := ui.Untrack(branchReader)
		locals := st.Branches.Local
		if len(locals) == 0 && branch != "" {
			locals = []string{branch}
		}
		overlay.Popover(overlay.PopoverSpec{
			Key:       fmt.Sprintf("git-cm-br-menu-%d", tabID),
			Anchor:    st.CommitBranchAnchor,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthDefault,
			MaxHeight: 260,
			Label:     locales.GitCommitTo,
			OnClose:   a.onOverlayAction(func() { st.CommitBranchMenuOpen = false }),
			Body: func(ui.Element) {
				// 菜单项文案经 overlay 组件转进子体，无法被认领：以语言为键只重建菜单内容，不重播浮层动效。
				ui.DynamicOn(c.Locale, func(loc string) {
					overlay.MenuSection("", locales.In(loc).GitCommitTo(), 4)
					for _, name := range locals {
						bName := name
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:      fmt.Sprintf("git-cm-br-%d-%s", tabID, bName),
							Title:    bName,
							Icon:     icons.GitBranch,
							IconSize: 12,
							Selected: func() bool { return bName == branch },
							OnClick: func() {
								st.CommitBranchMenuOpen, st.CommitTargetNew = false, false
								a.app.Signals.Notify(kit.DomainOverlays)
								if bName == branch {
									return
								}
								a.runGitMutation(st, locales.GitBranchesSwitchTo(), func(ctx context.Context, root string) error {
									return gitutil.SwitchBranch(ctx, root, bName)
								}, nil)
							},
						})
					}
					overlay.MenuSeparator()
					overlay.MenuItem(overlay.MenuItemSpec{
						Key: fmt.Sprintf("git-cm-br-new-%d", tabID), Title: locales.In(loc).GitCommitNewBranch(), Icon: icons.Plus, IconSize: 12,
						OnClick: func() {
							st.CommitBranchMenuOpen, st.CommitTargetNew, st.CommitNewBranch = false, true, ""
							a.app.Signals.Notify(kit.DomainOverlays)
						},
					})
				})
			},
		})
	})

	overlay.PopoverHost(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return st.CommitLangMenuOpen
	}, overlay.PopoverHostOptions{}, func() {
		overlay.Popover(overlay.PopoverSpec{
			Key:       fmt.Sprintf("git-cm-lang-menu-%d", tabID),
			Anchor:    st.CommitLangAnchor,
			Placement: overlay.PlacementBottom,
			Align:     overlay.AlignEnd,
			Width:     150,
			MaxHeight: 180,
			Label:     locales.GitP8CommitLangTitle,
			OnClose:   a.onOverlayAction(func() { st.CommitLangMenuOpen = false }),
			Body: func(ui.Element) {
				ui.DynamicOn(c.Locale, func(loc string) {
					for _, choice := range []commitLangChoice{commitLangAuto, commitLangZh, commitLangEn} {
						ch := choice
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:      fmt.Sprintf("git-cm-lang-%d-%s", tabID, string(ch)),
							Title:    commitLangLabel(ch, locales.In(loc)),
							Selected: func() bool { return commitLangChoice(st.CommitLang) == ch },
							OnClick: func() {
								st.CommitLang, st.CommitLangMenuOpen = string(ch), false
								a.app.Signals.Notify(kit.DomainOverlays)
							},
						})
					}
				})
			},
		})
	})
}

func (a *view) cancelSilentGitFetch(st *TabState) {
	if st == nil {
		return
	}
	if st.SilentFetchCancel != nil {
		st.SilentFetchCancel()
		st.SilentFetchCancel = nil
	}
	if st.SilentFetching {
		st.SilentFetching = false
		a.app.Signals.Notify(kit.DomainPanel)
	}
}

// triggerSilentGitFetch 在面板打开或刷新后异步静默拉取远端跟踪计数，绑定独立取消句柄允许 UI 随时停止。
func (a *view) triggerSilentGitFetch(st *TabState, root string) {
	if st == nil || st.disposed || strings.TrimSpace(root) == "" {
		return
	}
	rt := a.app.RT
	dispatch := rt.DispatchFn()
	if dispatch == nil {
		return
	}
	baseCtx := rt.LifeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	if baseCtx.Err() != nil {
		return
	}
	a.cancelSilentGitFetch(st)
	fetchCtx, cancel := context.WithCancel(baseCtx)
	st.SilentFetchCancel = cancel
	st.SilentFetching = true
	cleanRoot := filepath.Clean(root)
	rt.Spawn(func() {
		dist, ok := gitutil.SilentFetch(fetchCtx, cleanRoot)
		dispatch(func() {
			if st.disposed {
				return
			}
			if fetchCtx.Err() == nil && st.SilentFetchCancel != nil {
				st.SilentFetchCancel = nil
				st.SilentFetching = false
			} else if fetchCtx.Err() != nil {
				st.SilentFetching = false
			}
			if !ok || fetchCtx.Err() != nil || !st.Status.IsRepo || filepath.Clean(st.Status.Root) != cleanRoot {
				a.app.Signals.Notify(kit.DomainPanel)
				return
			}
			if dist.Upstream != "" {
				st.Status.Upstream, st.Status.Ahead, st.Status.Behind = dist.Upstream, dist.Ahead, dist.Behind
				if st.Status.Unpushed != nil {
					v := dist.Ahead
					st.Status.Unpushed = &v
				}
				st.StatusRev++
				for _, entry := range a.app.Workspace.WorkspaceCache {
					if entry != nil && entry.HasGit && filepath.Clean(entry.GitStatus.Root) == cleanRoot {
						entry.GitStatus.Upstream = dist.Upstream
						entry.GitStatus.Ahead = dist.Ahead
						entry.GitStatus.Behind = dist.Behind
						if entry.GitStatus.Unpushed != nil {
							v := dist.Ahead
							entry.GitStatus.Unpushed = &v
						}
					}
				}
				a.notifyPopoutWindows()
			}
			a.app.Signals.Notify(kit.DomainPanel)
		})
	})
}

func (a *view) buildGitCommitGenButton(tabID int, st *TabState, unavailableTip func() string, genDisabled func() bool) {
	c, pal := ui.Current(), theme.Reader()
	genLabelFn := func() string {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Locale())), "en") {
			return "Generate"
		}
		return "AI 生成"
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      fmt.Sprintf("git-cm-gen-%d", tabID),
		Label:    genLabelFn,
		Tooltip:  unavailableTip,
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusSM,
		Height:   24,
		Padding:  s.Padding(0, 8),
		Disabled: genDisabled,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				dis := genDisabled()
				bg := cur.Card
				if dis {
					bg = cur.Shell
				}
				attrs := []s.Attr{s.Radius(cur.RSM), s.Background(bg), s.BorderColor(cur.LineSoft), theme.HoverAttr(cur.Animating)}
				if !dis {
					attrs = append(attrs, s.Hover(s.Background(cur.CardHover)))
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: func() { a.generateCommitMessageIntoDialog(st) },
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Icon(icons.Sparkles).Style(
					s.Width(11.5), s.Height(11.5), s.NoShrink(true),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
				ui.Text(genLabelFn).Style(s.FontSize(11.5), s.SingleLine(true), s.TextColor(func() s.Color {
					if genDisabled() {
						return pal.Get().InkFaint
					}
					return pal.Get().InkMuted
				}))
			})
		},
	})
}

func buildGitScrollFades(key string, sc *ui.ScrollState, wrapSize ui.Reader[ui.Size], pal ui.Reader[theme.Palette], topFadeFn func() bool) {
	if sc == nil || wrapSize == nil {
		return
	}
	fade := func(suffix string, pos s.Attr, show func() bool, hFn func() float32, deg float32) {
		ui.Show(show, func() {
			el := ui.Box().Key(key+suffix).Style(s.Position(s.Absolute), pos, s.Left(0), s.Right(0), s.ZIndex(10), s.Height(func() s.Length { return s.Px(hFn()) })).
				IgnoreInput(true).Draw(func(painter *ui.Painter, r ui.Rect) {
				painter.FillGradient(r, layout.EdgeFadeGradient(pal.Peek().Shell, deg), 0)
			})
			theme.RepaintOn(el, pal)
		})
	}
	fade(
		"-top", s.Top(0),
		func() bool {
			return topFadeFn() && wrapSize.Get().Height > 24 && sc.MaxY() > 1 && sc.Y() > 1
		},
		func() float32 {
			return min(min(float32(20), wrapSize.Get().Height/6), sc.Y())
		},
		180,
	)
	fade("-bot", s.Bottom(0), func() bool { return wrapSize.Get().Height > 24 && sc.MaxY() > 1 && sc.MaxY()-sc.Y() > 1 }, func() float32 {
		return min(min(float32(24), wrapSize.Get().Height/6), max(float32(0), sc.MaxY()-sc.Y()))
	}, 0)
}
