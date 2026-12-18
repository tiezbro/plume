// sidebar_session_dialogs.go 渲染会话重命名、删除确认弹窗及多语言相对时间格式化。
package sessions

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// buildSessionRenameDialog 画对齐旧 Plume SessionMenu.tsx + Dialog.tsx 的 420px 重命名弹窗。
func (a *view) buildSessionRenameDialog(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.DynamicOn(func() *state.SessionRenameState {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.SessionList.Rename
	}, func(st *state.SessionRenameState) {
		if st == nil {
			return
		}
		draftSig := ui.NewSignal(st.Draft)
		savingFn := func() bool {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return st.Saving
		}
		errFn := func() string {
			_ = a.app.Signals.Watch(kit.DomainOverlays)
			return st.ErrText
		}
		closeDialog := func() {
			if st.Saving {
				return
			}
			a.app.SessionList.Rename = nil
			a.clearSessionConfirmTarget(win)
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		}

		kit.ModalDialog(kit.ModalDialogSpec{
			BackdropKey: "rename-backdrop",
			DialogKey:   "rename-dialog",
			Label:       locales.SessionRenameTitle,
			Width:       SessionRenameDialogW,
			EstHeight:   204,
			BlockClose:  func() bool { return st.Saving },
			OnClose:     closeDialog,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20, 0, 20)).Children(func() {
					ui.Text(locales.SessionRenameTitle).
						Style(s.FontSize(14), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				})
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20, 0, 20)).Children(func() {
					form.Field(form.FieldSpec{
						Key:   "rename-field",
						Label: locales.SessionRenameFieldLabel(),
						Error: errFn,
						Gap:   6,
					}, func() {
						ui.Row().Key("rename-input-box").Style(
							s.Width(s.Fill), s.Height(theme.HeightLG), s.Padding(0, theme.Space12), s.Gap(theme.Space6),
							s.BorderWidth(1), s.Align(s.Center),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								saving := savingFn()
								hasErr := errFn() != ""
								border := cur.Line
								if hasErr {
									border = cur.Danger
								}
								attrs := []s.Attr{
									s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(border),
									theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
								}
								if saving {
									attrs = append(attrs, s.Opacity(0.50))
								} else if !hasErr {
									attrs = append(attrs,
										s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
										s.FocusWithin(s.BorderColor(cur.InkFaint.Alpha(0.55))),
									)
								}
								return s.Of(attrs...)
							}),
						).Children(func() {
							ti := ui.TextInputBase(draftSig).Placeholder(locales.SessionRenamePlaceholder).
								OnChange(func() {
									st.Draft = draftSig.Peek()
									if st.ErrText != "" {
										st.ErrText = ""
										a.app.Signals.Notify(kit.DomainOverlays)
									}
								}).
								OnSubmit(func() { a.submitSessionRenameFor(win) }).
								OnTextKey(func(k ui.TextKey) bool {
									if k.Mods == 0 && k.Key == ui.KeyEnter {
										a.submitSessionRenameFor(win)
										return true
									}
									if k.Mods == 0 && k.Key == ui.KeyEscape && !st.Saving {
										closeDialog()
										return true
									}
									return false
								})
							ti.SetTextSelection(0, utf8.RuneCountInString(st.Draft))
							ti.Key("rename-input").Label(locales.SessionRenameFieldLabel).
								Style(s.PlaceholderColor(inkFaint), s.FontSize(theme.FontTitle), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
								Disabled(savingFn).ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).
								Ref(&st.Input).AutoFocus()
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Padding(20), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					action.Button(action.ButtonSpec{
						Key:      "rename-cancel",
						Label:    locales.CommonCancel,
						Tone:     action.ToneSecondary,
						Size:     action.SizeXL,
						Disabled: savingFn,
						OnClick:  closeDialog,
					})
					action.Button(action.ButtonSpec{
						Key:   "rename-save",
						Label: locales.CommonSave,
						Tone:  action.TonePrimary,
						Size:  action.SizeXL,
						Disabled: func() bool {
							return savingFn() || strings.TrimSpace(draftSig.Get()) == ""
						},
						OnClick: func() { a.submitSessionRenameFor(win) },
					})
				})
			},
		})
	})
}

// buildSessionDeleteDialog 画对齐旧 Plume Confirm.tsx + delete-session.tsx 的删除确认框；
// 全量文案采用响应式读取器原位订阅语言切换，避免重建 ModalDialog 破坏开关状态与 Escape 监听。
func (a *view) buildSessionDeleteDialog(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.DynamicOn(func() *state.SessionDeleteState {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.SessionList.ConfirmDelete
	}, func(st *state.SessionDeleteState) {
		if st == nil {
			return
		}
		sessionID := st.SessionID
		descendants := append([]string(nil), st.Descendants...)
		closeDialog := func() {
			a.app.SessionList.ConfirmDelete = nil
			a.clearSessionConfirmTarget(win)
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		}
		confirm := func(includeDescendants bool) {
			approvedDir := ""
			if st.DeleteChatWorkspace {
				approvedDir = st.ChatWorkspacePath
			}
			paneID := win.Confirms.TargetPaneID
			closeDialog()
			if sum, ok := a.app.FindSession(sessionID); ok && approvedDir != "" && (sum.ProjectID != "" || sum.CWD != approvedDir) {
				a.openSessionDeleteConfirmFor(sum, paneID)
				return
			}
			if includeDescendants {
				for _, cid := range descendants {
					a.deleteSession(cid, "")
				}
			}
			a.deleteSession(sessionID, approvedDir)
		}
		hasActiveWT := a.host.Worktree != nil && a.host.Worktree.HasActiveWorktree(sessionID)
		hasChatWSPath := false
		if sum, ok := a.app.FindSession(sessionID); ok && sum.ProjectID == "" && a.app.IsChatWorkspacePath(sum.CWD) {
			hasChatWSPath = true
		}
		width := SessionDeleteDialogW
		estH := float32(168)
		if len(descendants) > 0 || st.HasWorktree || st.HasChatWorkspace || hasActiveWT || hasChatWSPath {
			width = 440
			estH = 214
			if st.HasWorktree || st.HasChatWorkspace || hasActiveWT || hasChatWSPath {
				estH = 290
			}
		}
		kit.ModalDialog(kit.ModalDialogSpec{
			BackdropKey: "delete-backdrop",
			DialogKey:   "delete-dialog",
			Label:       locales.SessionDeleteTitle,
			Width:       width,
			MinWidth:    320,
			EstHeight:   estH,
			OnClose:     closeDialog,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20, 12, 20), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(20), s.Height(20), s.TextColor(danger), s.NoShrink(true))
						ui.Text(locales.SessionDeleteTitle).
							Style(s.FontSize(15), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
					})
					ui.Text(func() string { return locales.In(c.Locale()).SessionDeleteDetail(st.Title, st.Messages) }).
						Style(s.FontSize(13.5), s.LineHeight(1.55), s.TextColor(inkMuted))
					if len(descendants) > 0 {
						ui.Text(func() string { return locales.In(c.Locale()).SessionDeleteNested(len(descendants)) }).
							Style(s.FontSize(13.5), s.LineHeight(1.55), s.TextColor(inkMuted))
					}
					// 仅订阅 RiskRev 原位刷新风险区，避免后台回填或语言切换重建外层 ModalDialog 导致焦点与开关态丢失。
					ui.DynamicOn(func() uint64 {
						_ = a.app.Signals.Watch(kit.DomainOverlays)
						return st.RiskRev
					}, func(_ uint64) {
						if st.HasWorktree {
							buildDeleteWorktreeWarningBox(st, r)
						}
						if st.HasChatWorkspace {
							a.buildDeleteChatWorkspaceBox(st, r)
						}
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Justify(s.End), s.Padding(12, 20, 20, 20), s.Gap(8), s.Align(s.Center)).Children(func() {
					// 危险删除确认框默认聚焦安全取消钮，避免 Modal 首焦落到带 Tooltip 的辅助图标钮弹出气泡吞掉首次 Escape。
					action.Button(action.ButtonSpec{
						Key:     "delete-cancel",
						Label:   locales.CommonCancel,
						Tone:    action.ToneSecondary,
						Size:    action.SizeXL,
						OnClick: closeDialog,
					}).AutoFocus()
					if len(descendants) == 0 {
						kit.DialogActionButton("delete-confirm", locales.CommonDelete, kit.DialogToneDanger, false, func() {
							confirm(false)
						})
						return
					}
					kit.DialogActionButton("delete-confirm", locales.SessionDeleteOnlyThis, kit.DialogToneSecondary, false, func() {
						confirm(false)
					})
					kit.DialogActionButton(
						"delete-with-children",
						func() string { return locales.In(c.Locale()).SessionDeleteWithNested(len(descendants) + 1) },
						kit.DialogToneDanger,
						false,
						func() {
							confirm(true)
						},
					)
				})
			},
		})
	})
}

func (a *view) buildDeleteChatWorkspaceBox(st *state.SessionDeleteState, r ui.Reader[theme.Palette]) {
	c := ui.Current()
	wsPath := st.ChatWorkspacePath
	fileCount := st.ChatWorkspaceFileCount
	removeSig := ui.NewSignal(st.DeleteChatWorkspace)
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	isEN := func() bool {
		return strings.EqualFold(strings.TrimSpace(locales.In(c.Locale()).SettingsTitle()), "Settings")
	}
	wsTitle := func() string {
		if isEN() {
			return fmt.Sprintf("Scratch workspace contains %d file(s)", fileCount)
		}
		return fmt.Sprintf("临时工作区包含 %d 个文件", fileCount)
	}
	wsToggleText := func() string {
		if isEN() {
			return "Also delete scratch workspace files (kept by default)"
		}
		return "同时删除临时工作区文件（默认保留）"
	}
	wsToggleLabel := func() string {
		if isEN() {
			return "Also delete scratch workspace files"
		}
		return "同时删除临时工作区文件"
	}
	ui.Column().Key("delete-chat-ws-box").Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(icons.FolderOpen).Style(s.Width(13), s.Height(13), s.TextColor(inkMuted), s.NoShrink(true))
			ui.Text(wsTitle).Style(
				s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.Grow(1), s.MinWidth(0),
			)
			kit.MiniActionButton("delete-chat-ws-reveal", icons.ExternalLink, locales.SettingsRevealInFinder, func() {
				mygo.Shell.ShowItemInFolder(wsPath)
			})
		})
		ui.Text(wsPath).Style(s.Font("monospace"), s.FontSize(11), s.TextColor(inkFaint), s.SingleLine(true))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(wsToggleText).Style(s.FontSize(12), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
			kit.SettingsSwitch("delete-chat-ws-toggle", wsToggleLabel, removeSig, func(on bool) {
				st.DeleteChatWorkspace = on
			})
		})
	})
}

func buildDeleteWorktreeWarningBox(st *state.SessionDeleteState, r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	warning := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
	ui.Column().Key("delete-wt-warn").Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(5), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Background(cur.Danger.Alpha(theme.Lerp(0.06, 0.12, cur.DarkMix))),
				s.BorderColor(cur.Danger.Alpha(0.35)),
			)
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(icons.GitFork).Style(s.Width(13), s.Height(13), s.TextColor(danger), s.NoShrink(true))
			ui.Text(func() string { return locales.WtDeleteWarnTitle(st.WorktreeBranch) }).
				Style(s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(danger), s.Grow(1), s.MinWidth(0))
		})
		if len(st.WorktreeUncommitted) > 0 {
			ui.Text(func() string { return locales.WtDeleteWarnUncommitted(len(st.WorktreeUncommitted)) }).
				Style(s.FontSize(12), s.TextColor(ink))
			limit := min(5, len(st.WorktreeUncommitted))
			for i := 0; i < limit; i++ {
				ui.Text("· "+st.WorktreeUncommitted[i]).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(inkMuted), s.SingleLine(true))
			}
			if extra := len(st.WorktreeUncommitted) - limit; extra > 0 {
				ui.Text(func() string { return locales.WtDeleteWarnMore(extra) }).
					Style(s.FontSize(11.5), s.TextColor(inkFaint))
			}
		}
		if st.WorktreeUnmerged > 0 {
			ui.Text(func() string {
				return locales.WtDeleteWarnUnmerged(st.WorktreeBranch, st.WorktreeUnmerged)
			}).
				Style(s.FontSize(12), s.LineHeight(1.4), s.TextColor(warning))
		}
	})
}

func SessionExactTime(at time.Time) string {
	return at.Local().Format("2006/01/02 15:04")
}
