// panel_git_commit_dialog.go 实现对齐 Electron CommitPushDialog 的提交与推送模态弹窗及目标分支选择器。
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

	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) openGitCommitDialog(st *TabState, stagedCount, unstagedCount int) {
	if st == nil {
		return
	}
	st.CommitDialogOpen, st.CommitBranchMenuOpen, st.CommitLangMenuOpen = true, false, false
	st.CommitTargetNew, st.CommitNewBranch = false, ""
	st.CommitIncludeUnstaged = stagedCount == 0 && unstagedCount > 0
	if !st.BranchesLoaded {
		a.loadGitBranches(st, false)
	}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
}

func (a *view) submitGitCommitDialog(st *TabState, pushAfter bool) {
	if st == nil || st.disposed || st.Busy || st.CommitAction != "" || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	createNew := st.CommitTargetNew
	newBranch := strings.TrimSpace(st.CommitNewBranch)
	if createNew && newBranch == "" {
		a.app.PushToast(ui.Toast{Title: locales.GitErrEmptyBranch(), Type: "error"})
		return
	}
	msg := strings.TrimSpace(st.CommitMsg)
	needGen := msg == ""
	var genPlan commitGenPlan
	if needGen {
		genPlan = a.resolveCommitGenPlan(true)
		if !genPlan.canGenerate() {
			a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: genPlan.reason, Type: "error"})
			return
		}
	}
	includeUnstaged := st.CommitIncludeUnstaged
	actionKind, opLabel := "commit", locales.GitCommit()
	if pushAfter {
		actionKind, opLabel = "commitAndPush", locales.GitCommitAndPush()
	}
	st.CommitAction = actionKind
	if needGen {
		st.CommitAction = "generating"
	}
	st.Busy = true
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
	committedCWD := st.Cwd
	committedRoot := st.Status.Root
	startRepoGen := st.repoGen
	lifeCtx := a.appLifeCtx()
	genCtx := a.tabLifeCtx(st)
	sessionID, runOneshot := a.app.CurrentID, a.host.RunOneshotText
	targetLocale := st.CommitLang
	if targetLocale == "" {
		targetLocale = i18n.Locale()
	}
	rt := a.app.RT
	var ag *agent.Kernel
	if rt != nil {
		ag = rt.Agent
	}
	isSameRepo := func() bool {
		return st.repoGen == startRepoGen && filepath.Clean(st.Status.Root) == filepath.Clean(committedRoot)
	}
	run := func(runUI func(func())) {
		var err error
		if createNew {
			err = gitutil.CreateBranch(lifeCtx, committedRoot, newBranch)
		}
		if err == nil && includeUnstaged {
			err = gitutil.Stage(lifeCtx, committedRoot, "")
		}
		if err == nil && needGen {
			patch, ok, perr := gitutil.CollectCommitPatch(genCtx, committedRoot)
			if perr != nil {
				err = perr
			} else if !ok {
				err = errors.New(locales.EnvGitCleanReason())
			} else {
				generated, gerr := generateCommitMessageThreeTier(genCtx, ag, genPlan, runOneshot, sessionID, committedRoot, patch.Patch, string(patch.Source), targetLocale)
				if errors.Is(gerr, context.Canceled) || genCtx.Err() != nil {
					runUI(func() {
						if isSameRepo() {
							st.Busy, st.CommitAction = false, ""
							a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
						}
					})
					return
				}
				if gerr != nil || strings.TrimSpace(generated) == "" {
					desc := ""
					if gerr != nil {
						desc = gerr.Error()
					}
					runUI(func() {
						if isSameRepo() {
							st.Busy, st.CommitAction = false, ""
							a.refreshGitPanel(st)
						}
						a.app.PushToast(ui.Toast{Title: locales.EnvGitGenerateFailed(), Description: desc, Type: "error"})
						a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
						a.notifyPopoutWindows()
					})
					return
				}
				msg = strings.TrimSpace(generated)
				runUI(func() {
					if isSameRepo() {
						st.CommitMsg, st.CommitAction = msg, actionKind
						a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
					}
				})
			}
		}
		if err == nil {
			err = gitutil.Commit(lifeCtx, committedRoot, msg)
		}
		runUI(func() {
			if !isSameRepo() {
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opLabel, err.Error()), Type: "error"})
					}
				} else {
					a.app.PushToast(ui.Toast{Title: locales.GitCommitSuccessToast(), Type: "success"})
				}
				a.syncAfterEnvOrPanelGitMutation(committedCWD)
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
				a.notifyPopoutWindows()
				return
			}
			st.Busy, st.CommitAction = false, ""
			if err != nil {
				a.app.PushToast(ui.Toast{Title: locales.GitMutationFailedToast(opLabel, err.Error()), Type: "error"})
				a.refreshGitPanel(st)
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
				a.notifyPopoutWindows()
				return
			}
			st.CommitMsg = ""
			st.CommitTargetNew = false
			st.CommitNewBranch = ""
			st.CommitDialogOpen = false
			a.app.PushToast(ui.Toast{Title: locales.GitCommitSuccessToast(), Type: "success"})
			a.syncAfterEnvOrPanelGitMutation(committedCWD)
			if pushAfter {
				a.runGitRemoteSyncForRoot(st, committedRoot, "push", locales.GitPush(), gitutil.Push)
			}
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
			a.notifyPopoutWindows()
		})
	}
	dispatch := rt.DispatchFn()
	if dispatch == nil {
		run(func(fn func()) {
			if !st.disposed {
				fn()
			}
		})
		return
	}
	rt.Spawn(func() {
		run(func(fn func()) {
			dispatch(func() {
				if st.disposed {
					return
				}
				fn()
			})
		})
	})
}

type commitDialogSnap struct {
	branch, pushLabel                    string
	stagedCount, unstagedCount, unpushed int
	unstagedAdded, unstagedRemoved       int
	canPush, publish                     bool
}

func (a *view) buildGitCommitDialog(tabID int, st *TabState) {
	c, pal := ui.Current(), theme.Reader()
	msgSig, newBrSig := ui.NewSignal(st.CommitMsg), ui.NewSignal(st.CommitNewBranch)
	overlayRev, panelRev := a.app.Signals.Signal(kit.DomainOverlays), a.app.Signals.Signal(kit.DomainPanel)
	firstSync := true
	ui.Watch(func() uint64 { return overlayRev.Get() + panelRev.Get() }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if msgSig.Peek() != st.CommitMsg {
			msgSig.Set(st.CommitMsg)
		}
		if newBrSig.Peek() != st.CommitNewBranch {
			newBrSig.Set(st.CommitNewBranch)
		}
	})

	snapMemo := ui.NewMemo(func() commitDialogSnap {
		_, _ = overlayRev.Get(), panelRev.Get()
		m := locales.In(c.Locale())
		staged, unstaged := splitGitChanges(st.Status.Changes)
		plan := ComputeGitSyncPlan(st.Status, m)
		unpushed, publish, pushLabel := 0, plan.NeverPublished && !plan.Push.Disabled, locales.GitPush()
		if plan.Push.HasCount {
			unpushed = plan.Push.Count
		}
		if publish {
			pushLabel = locales.GitPublishBranch()
		} else if unpushed > 0 {
			pushLabel = locales.GitPushCount(unpushed)
		}
		var uAdd, uRem int
		for _, ch := range unstaged {
			uAdd, uRem = uAdd+ch.UnstagedAdded, uRem+ch.UnstagedRemoved
		}
		return commitDialogSnap{
			branch: cmp.Or(st.Status.Branch, plan.Branch), stagedCount: len(staged), unstagedCount: len(unstaged),
			unstagedAdded: uAdd, unstagedRemoved: uRem, canPush: plan.CanPush, unpushed: unpushed, publish: publish, pushLabel: pushLabel,
		}
	})

	isDisabled := func() bool { return st.Busy || st.SyncKind != "" || st.CommitAction != "" }
	disabledMemo := ui.NewMemo(func() bool {
		_ = overlayRev.Get()
		_ = panelRev.Get()
		return isDisabled()
	})
	hasChangesMemo := ui.NewMemo(func() bool {
		snap := snapMemo.Get()
		return snap.stagedCount > 0 || (st.CommitIncludeUnstaged && snap.unstagedCount > 0)
	})
	msgBlankMemo := ui.NewMemo(func() bool { return strings.TrimSpace(msgSig.Get()) == "" })
	generatingMemo := ui.NewMemo(func() bool {
		_ = overlayRev.Get()
		_ = panelRev.Get()
		return st.CommitAction == "generating"
	})
	branchReader := func() string { return snapMemo.Get().branch }
	dialogLabelFn := func() string {
		title := snapMemo.Get().pushLabel
		if hasChangesMemo.Get() {
			title = locales.GitOpenCommitDialog()
		}
		return fmt.Sprintf("%s (%s)", title, snapMemo.Get().branch)
	}
	closeDialog := func() {
		st.CommitBranchMenuOpen, st.CommitLangMenuOpen, st.CommitDialogOpen = false, false, false
		a.app.Signals.Notify(kit.DomainOverlays)
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey:  fmt.Sprintf("git-commit-dlg-%d", tabID),
		Label:      dialogLabelFn,
		Width:      480,
		OnClose:    closeDialog,
		BlockClose: func() bool { return isDisabled() || st.CommitBranchMenuOpen || st.CommitLangMenuOpen },
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20, 0, 20), s.Gap(10)).Children(func() {
				langOpenReader := watchRev(overlayRev, func() bool { return st.CommitLangMenuOpen })
				langLabelReader := func() string {
					_ = overlayRev.Get()
					return commitLangLabel(commitLangChoice(st.CommitLang), locales.In(c.Locale()))
				}
				genDisabledMemo := ui.NewMemo(func() bool { return disabledMemo.Get() || !a.resolveCommitGenPlan(false).canGenerate() })
				// 不可生成原因含本地化文案，只能在绑定里取；返回空串即不显示提示。
				genUnavailableTipFn := func() string {
					if plan := a.resolveCommitGenPlan(false); !plan.canGenerate() {
						return plan.reason
					}
					return ""
				}

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(icons.GitCommit).Style(s.Width(16), s.Height(16), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
					ui.Text(func() string {
						if hasChangesMemo.Get() {
							return locales.GitOpenCommitDialog()
						}
						return snapMemo.Get().pushLabel
					}).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					ui.Show(hasChangesMemo.Get, func() {
						a.buildGitCommitGenButton(tabID, st, genUnavailableTipFn, genDisabledMemo.Get)
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:      fmt.Sprintf("git-cm-lang-%d", tabID),
							Label:    langLabelReader,
							Tooltip:  genUnavailableTipFn,
							Tone:     primitive.ToneBare,
							Radius:   primitive.RadiusSM,
							Height:   24,
							Padding:  s.Padding(0, 8),
							Disabled: genDisabledMemo.Get,
							Expanded: langOpenReader,
							Ref:      &st.CommitLangAnchor,
							ExtraStyle: []s.Attr{
								s.BorderWidth(1),
								theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
									dis := genDisabledMemo.Get()
									bg := cur.Card
									if dis {
										bg = cur.Shell
									} else if langOpenReader() {
										bg = cur.CardHover
									}
									attrs := []s.Attr{s.Radius(cur.RSM), s.Background(bg), s.BorderColor(cur.LineSoft), theme.HoverAttr(cur.Animating)}
									if !dis {
										attrs = append(attrs, s.Hover(s.Background(cur.CardHover)))
									}
									return s.Of(attrs...)
								}),
							},
							OnClick: a.onOverlayAction(func() { st.CommitLangMenuOpen = !st.CommitLangMenuOpen }),
							Children: func(primitive.InteractiveState) {
								ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
									ui.Text(langLabelReader).Style(s.FontSize(11.5), s.SingleLine(true), s.TextColor(func() s.Color {
										cur := pal.Get()
										if genDisabledMemo.Get() {
											return cur.InkFaint
										}
										return cur.InkMuted
									}))
									ui.Icon(icons.ChevronDown).Style(
										s.Width(11), s.Height(11), s.NoShrink(true),
										s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
									)
								})
							},
						})
					})
				})

				a.buildGitCommitTargetBranchRow(tabID, st, newBrSig, branchReader, disabledMemo.Get)

				ui.Column().Key(fmt.Sprintf("git-commit-msg-shell-%d", tabID)).Style(
					s.Width(s.Fill), s.MinHeight(86), s.Padding(8, 10), s.BorderWidth(1),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineFloat), s.Background(cur.Input))
					}),
				).Children(func() {
					ta := ui.TextAreaBase(msgSig).Lines(3, 6).Placeholder(locales.GitCommitMessagePlaceholder).
						OnChange(func() { st.CommitMsg = msgSig.Peek() }).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter && (k.Mods == ui.Cmd || k.Mods == ui.Ctrl) && hasChangesMemo.Peek() && !isDisabled() {
								st.CommitMsg = k.Text()
								msgSig.Set(st.CommitMsg)
								if strings.TrimSpace(st.CommitMsg) == "" && !a.resolveCommitGenPlan(false).canGenerate() {
									return true
								}
								a.submitGitCommitDialog(st, false)
								return true
							}
							return false
						})
					ta.Key(fmt.Sprintf("git-commit-msg-in-%d", tabID)).Style(
						s.Grow(1), s.Width(s.Fill), s.MinHeight(68), s.FontSize(13), s.LineHeight(1.5),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint)) }),
					).Label(locales.GitCommitMsgLabel).Disabled(disabledMemo.Get).Ref(&st.CommitInput)
				})

				ui.Show(generatingMemo.Get, func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(icons.Sparkles).Style(s.Width(12.5), s.Height(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
						ui.Text(locales.GitP8CommitGenerating).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true))
					})
				})
				ui.Show(func() bool {
					return !generatingMemo.Get() && hasChangesMemo.Get() && msgBlankMemo.Get() && !a.resolveCommitGenPlan(false).canGenerate()
				}, func() {
					ui.Text(func() string {
						return a.resolveCommitGenPlan(false).reason
					}).Style(
						s.Width(s.Fill), s.FontSize(11.5), s.LineHeight(1.4),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
				})
				ui.Show(func() bool { return snapMemo.Get().unstagedCount > 0 }, func() {
					incChecked := ui.NewMemo(watchRev(overlayRev, func() bool { return st.CommitIncludeUnstaged }))
					action.RowSurface(primitive.ClickableBoxSpec{
						Key:      fmt.Sprintf("git-inc-unstaged-%d", tabID),
						Label:    locales.GitCommitIncludeUnstaged,
						Tone:     primitive.ToneGhost,
						Radius:   primitive.RadiusSM,
						Padding:  s.Padding(6, 6),
						Disabled: disabledMemo.Get,
						OnClick:  a.onOverlayAction(func() { st.CommitIncludeUnstaged = !st.CommitIncludeUnstaged }),
						Children: func(primitive.InteractiveState) {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Icon(func() *ui.SVG {
									if incChecked.Get() {
										return icons.CheckSquare
									}
									return icons.Square
								}).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(func() s.Color {
									if incChecked.Get() {
										return pal.Get().Accent
									}
									return pal.Get().InkFaint
								}))
								ui.Text(locales.GitCommitIncludeUnstaged).Style(
									s.FontSize(12.5),
									s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
									s.SingleLine(true), s.Grow(1), s.MinWidth(0),
								)
								ui.DynamicOn(func() [2]int {
									snap := snapMemo.Get()
									return [2]int{snap.unstagedAdded, snap.unstagedRemoved}
								}, func(d [2]int) {
									gitDiffStatRow(d[0], d[1], false)
								})
							})
						},
					})
				})
			})

			commitDisabledMemo := ui.NewMemo(func() bool {
				return disabledMemo.Get() || (hasChangesMemo.Get() && msgBlankMemo.Get() && !a.resolveCommitGenPlan(false).canGenerate())
			})
			pushOnlyDisabledMemo := ui.NewMemo(func() bool {
				snap := snapMemo.Get()
				return disabledMemo.Get() || !(snap.unpushed > 0 || snap.publish)
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(20), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spacer()
				action.Button(action.ButtonSpec{
					Key:      fmt.Sprintf("git-cm-cancel-%d", tabID),
					Label:    locales.CommonCancel,
					Tone:     action.ToneSecondary,
					Size:     action.SizeXL,
					Disabled: disabledMemo.Get,
					OnClick:  closeDialog,
				})
				ui.Show(hasChangesMemo.Get, func() {
					ui.Show(func() bool { return snapMemo.Get().canPush }, func() {
						action.Button(action.ButtonSpec{
							Key:      fmt.Sprintf("git-cm-push-%d", tabID),
							Label:    locales.GitCommitAndPush,
							Tone:     action.ToneSecondary,
							Size:     action.SizeXL,
							Disabled: commitDisabledMemo.Get,
							OnClick:  func() { a.submitGitCommitDialog(st, true) },
						})
					})
					action.Button(action.ButtonSpec{
						Key:      fmt.Sprintf("git-cm-ok-%d", tabID),
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: commitDisabledMemo.Get,
						Label: func() string {
							if generatingMemo.Get() {
								return locales.GitP8CommitGeneratingShort()
							}
							return locales.GitCommit()
						},
						OnClick: func() { a.submitGitCommitDialog(st, false) },
					})
				})
				ui.Show(func() bool { return !hasChangesMemo.Get() }, func() {
					action.Button(action.ButtonSpec{
						Key:      fmt.Sprintf("git-push-only-%d", tabID),
						Label:    func() string { return snapMemo.Get().pushLabel },
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: pushOnlyDisabledMemo.Get,
						OnClick: func() {
							st.CommitDialogOpen = false
							a.app.Signals.Notify(kit.DomainOverlays)
							a.runGitRemoteSync(st, "push", locales.GitPush(), gitutil.Push)
						},
					})
				})
			})
		},
	})
	a.buildGitCommitDialogPopovers(tabID, st, branchReader)
}
