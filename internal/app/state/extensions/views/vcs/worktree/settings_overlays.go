// settings_overlays.go 实现 V02 设置页的移除与清理二次确认弹窗（锁定打开时目标记录与脏树保护）
// 及对应的异步清理/安全移除/定位目录执行器。
package worktree

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *settingsViewState) buildSettingsConfirmDialogs(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })

	// 1. 移除单个受管工作树二次确认弹窗（严格锁定打开确认框时的选中目标会话与脏树保护）。
	ui.DynamicOn(func() string {
		_ = st.overlayRev.Get()
		if st.deleteConfirm == nil {
			return ""
		}
		return st.deleteConfirm.SessionID
	}, func(targetID string) {
		target := st.deleteConfirm
		if targetID == "" || target == nil {
			return
		}
		item := *target
		closeDlg := func() {
			st.deleteConfirm = nil
			st.bumpOverlay()
		}
		isDirty := isManagedItemDirty(item)

		overlay.ModalDialog(overlay.ModalDialogSpec{
			DialogKey: "wt-settings-del-dlg-" + item.SessionID,
			Label:     wtLocFn(locales.Messages.WtSettingsDeleteConfirmTitle),
			Width:     440,
			OnClose:   closeDlg,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(16), s.Height(16), s.TextColor(danger), s.NoShrink(true))
						ui.Text(wtLocFn(locales.Messages.WtSettingsDeleteConfirmTitle)).Style(
							s.FontSize(15), s.FontWeight(600), s.TextColor(ink),
						)
					})
					ui.Text(func() string {
						m := locales.In(locales.ActiveLocale())
						return m.WtSettingsDeleteConfirmDetail(
							firstNonEmpty(item.Root, item.CWD),
							firstNonEmpty(item.Branch, item.SessionID),
						)
					}).Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(inkMuted))

					if isDirty {
						cnt := max(len(item.Uncommitted), len(item.ConflictFiles))
						if cnt == 0 {
							cnt = 1
						}
						ui.Text(func() string {
							m := locales.In(locales.ActiveLocale())
							if item.Conflicted {
								return m.WtWhyConflicts()
							}
							return m.WtWhyUncommitted(cnt)
						}).Style(s.FontSize(12), s.TextColor(danger))
					} else if item.UnmergedCount > 0 {
						ui.Text(func() string {
							branch := firstNonEmpty(item.Branch, item.SessionID)
							if strings.HasPrefix(strings.ToLower(locales.ActiveLocale()), "en") {
								return fmt.Sprintf(
									"Branch %s has %d unmerged commits; only the worktree directory will be removed and the branch will be kept.",
									branch, item.UnmergedCount,
								)
							}
							return fmt.Sprintf(
								"分支 %s 还有 %d 个未合并提交；本次仅移除工作树目录，分支将保留。",
								branch, item.UnmergedCount,
							)
						}).Style(s.FontSize(12), s.TextColor(warn))
					}

					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
						overlay.DialogActionButton(
							"wt-del-cancel",
							wtLocFn(locales.Messages.CommonCancel),
							overlay.DialogToneSecondary,
							false,
							closeDlg,
						)
						overlay.DialogActionButton(
							"wt-del-ok",
							wtLocFn(locales.Messages.CommonDelete),
							overlay.DialogToneDanger,
							isDirty,
							func() {
								if isDirty {
									return
								}
								closeDlg()
								st.runRemoveManaged(item)
							},
						)
					})
				})
			},
		})
	})

	// 2. 立即清理闲置工作树二次确认弹窗。
	ui.DynamicOn(func() bool {
		_ = st.overlayRev.Get()
		return st.cleanConfirm != nil
	}, func(open bool) {
		if !open || st.cleanConfirm == nil {
			return
		}
		snap := *st.cleanConfirm
		closeDlg := func() {
			st.cleanConfirm = nil
			st.bumpOverlay()
		}

		overlay.ModalDialog(overlay.ModalDialogSpec{
			DialogKey: "wt-settings-clean-dlg",
			Label:     wtLocFn(locales.Messages.WtSettingsCleanNow),
			Width:     420,
			OnClose:   closeDlg,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(icons.Trash2).Style(s.Width(16), s.Height(16), s.TextColor(warn), s.NoShrink(true))
						ui.Text(wtLocFn(locales.Messages.WtSettingsCleanNow)).Style(
							s.FontSize(15), s.FontWeight(600), s.TextColor(ink),
						)
					})
					ui.Text(wtLocFn(locales.Messages.WtSettingsAutoCleanDesc)).Style(
						s.FontSize(13), s.LineHeight(1.5), s.TextColor(inkMuted),
					)
					if snap.dirty > 0 {
						ui.Text(func() string {
							if strings.HasPrefix(strings.ToLower(locales.ActiveLocale()), "en") {
								return fmt.Sprintf("%d worktree(s) with uncommitted changes will be skipped.", snap.dirty)
							}
							return fmt.Sprintf("将跳过 %d 个存在未提交改动的工作树。", snap.dirty)
						}).Style(s.FontSize(12), s.TextColor(warn))
					}
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
						overlay.DialogActionButton(
							"wt-clean-cancel",
							wtLocFn(locales.Messages.CommonCancel),
							overlay.DialogToneSecondary,
							false,
							closeDlg,
						)
						overlay.DialogActionButton(
							"wt-clean-ok",
							wtLocFn(locales.Messages.WtSettingsCleanNow),
							overlay.DialogTonePrimary,
							false,
							func() {
								closeDlg()
								st.runManualClean()
							},
						)
					})
				})
			},
		})
	})
}

func (st *settingsViewState) openCleanConfirmDialog() {
	if st.cleaningSig.Peek() {
		return
	}
	snap := settingsCleanSnapshot{total: len(st.items)}
	for _, it := range st.items {
		if it.Active {
			snap.active++
		}
		if isManagedItemDirty(it) {
			snap.dirty++
		}
	}
	st.deleteConfirm = nil
	st.cleanConfirm = &snap
	st.bumpOverlay()
}

func (st *settingsViewState) runManualClean() {
	if st.disposed || st.view.Call == nil || st.cleaningSig.Peek() {
		return
	}
	st.cleaningSig.Set(true)
	req := pluginapi.WorktreeCleanRequest{IgnoreAutoCleanFlag: true}
	st.view.Call(rpcWorktreeClean, marshalArgs(req), func(_ json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.cleaningSig.Set(false)
		// 清理成功与失败的 Toast 均由后端工作树插件发出，此处在成功后刷新列表。
		if err == nil {
			st.loadList(true)
		}
	})
}

func (st *settingsViewState) runRemoveManaged(item pluginapi.WorktreeManagedItem) {
	if st.disposed || st.view.Call == nil || item.SessionID == "" || st.rowBusySig.Peek() != "" {
		return
	}
	st.rowBusySig.Set(item.SessionID)
	req := pluginapi.WorktreeRemoveRequest{SessionID: item.SessionID, Force: false}
	st.view.Call(rpcWorktreeRemove, marshalArgs(req), func(_ json.RawMessage, _ error) {
		if st.disposed {
			return
		}
		st.rowBusySig.Set("")
		// 移除结果提示由后端统一经宿主 Toast 展示，无论成败均刷新权威列表以同步最新状态。
		st.loadList(true)
	})
}

func (st *settingsViewState) runRowReveal(sessionID string) {
	if sessionID == "" {
		return
	}
	reveal := st.deps.RevealRoot
	if reveal == nil {
		reveal = st.deps.Reveal
	}
	if reveal == nil {
		return
	}
	if err := reveal(sessionID); err != nil && st.deps.NotifyError != nil {
		st.deps.NotifyError(wtLocNow().WtRevealFailed(err.Error()))
	}
}
