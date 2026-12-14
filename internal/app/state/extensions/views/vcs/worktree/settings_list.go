// settings_list.go 渲染 V02 设置页的受管工作树列表与每行定位/删除两个标准操作钮（1:1 对齐 c9e681b7）。
package worktree

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (st *settingsViewState) buildSettingsManagedList(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
	cardStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
	})

	snapMemo := ui.NewMemo(func() *[]pluginapi.WorktreeManagedItem {
		_ = st.revSig.Get()
		cp := append([]pluginapi.WorktreeManagedItem(nil), st.items...)
		return &cp
	})
	idsMemo := ui.NewMemoFunc(func() []string {
		items := *snapMemo.Get()
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.SessionID
		}
		return ids
	}, slices.Equal)
	lookupItem := func(id string) (pluginapi.WorktreeManagedItem, int, bool) {
		items := *snapMemo.Get()
		for i, it := range items {
			if it.SessionID == id {
				return it, i, true
			}
		}
		return pluginapi.WorktreeManagedItem{}, -1, false
	}

	ui.Column().Key("wt-settings-list-sec").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Text(wtLocFn(locales.Messages.WtSettingsListTitle)).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold), s.TextColor(ink), s.Grow(1), s.MinWidth(0),
			)
			action.Button(action.ButtonSpec{
				Key:      "wt-settings-refresh",
				Label:    wtLocFn(locales.Messages.WtSettingsRefresh),
				Icon:     icons.RefreshCw,
				Tone:     action.ToneGhost,
				Size:     action.SizeXS,
				Disabled: st.loadingListSig.Get,
				OnClick: func() {
					st.loadList(true)
				},
			})
		})

		ui.Show(func() bool { return len(idsMemo.Get()) == 0 }, func() {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(theme.Space20), s.BorderWidth(1), cardStyle,
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Text(wtLocFn(locales.Messages.WtSettingsListEmpty)).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkMuted),
				)
			})
		})

		ui.Show(func() bool { return len(idsMemo.Get()) > 0 }, func() {
			ui.Column().Style(s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), cardStyle).Children(func() {
				ui.For(idsMemo, func(id string) string { return id }, func(sessionID string) {
					showDivider := func() bool {
						_, idx, ok := lookupItem(sessionID)
						return ok && idx > 0
					}
					ui.Show(showDivider, func() {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(lineSoft))
					})
					st.buildManagedWorktreeRow(r, sessionID, lookupItem)
				})
			})
		})
	})
}

func (st *settingsViewState) buildManagedWorktreeRow(
	r ui.Reader[theme.Palette],
	sessionID string,
	lookup func(string) (pluginapi.WorktreeManagedItem, int, bool),
) {
	var initItem pluginapi.WorktreeManagedItem
	found := ui.Untrack(func() bool {
		var ok bool
		initItem, _, ok = lookup(sessionID)
		return ok
	})
	if !found {
		return
	}
	readItem := func() pluginapi.WorktreeManagedItem {
		if cur, _, ok := lookup(sessionID); ok {
			return cur
		}
		return initItem
	}

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
	statusColFn := func() s.Color {
		return resolveManagedStatusColor(readItem(), r)
	}

	ui.Row().Key("wt-list-row-"+sessionID).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Align(s.Center),
	).Children(func() {
		ui.Icon(icons.GitFork).Style(s.Width(14), s.Height(14), s.TextColor(statusColFn), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(func() string {
					it := readItem()
					return projectDisplayName(it.ProjectName, it.ProjectID, it.RepoRoot)
				}).Style(
					s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true),
				)
				ui.Text(func() string {
					it := readItem()
					return firstNonEmpty(it.Branch, it.SessionID)
				}).Style(
					s.Font("monospace"), s.FontSize(11.5), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					it := readItem()
					if strings.TrimSpace(it.Error) != "" && !it.HasActiveWorktree {
						return strings.TrimSpace(it.Error)
					}
					return firstNonEmpty(it.Root, it.CWD)
				}).Style(
					s.Font("monospace"), s.FontSize(11), s.TextColor(inkFaint), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				).Tooltip(func() string {
					it := readItem()
					return firstNonEmpty(it.Root, it.CWD, it.Error)
				})
				ui.Text(func() string {
					return managedStatusText(readItem(), locales.In(locales.ActiveLocale()))
				}).Style(s.FontSize(11), s.TextColor(statusColFn), s.SingleLine(true), s.NoShrink(true))
				ui.Show(func() bool { return readItem().UnmergedCount > 0 }, func() {
					ui.Text(func() string {
						return locales.In(locales.ActiveLocale()).WtSettingsStatusUnmerged(readItem().UnmergedCount)
					}).Style(s.FontSize(11), s.TextColor(warn), s.SingleLine(true), s.NoShrink(true))
				})
			})
		})
		st.buildManagedRowActions(sessionID, readItem)
	})
}

func (st *settingsViewState) buildManagedRowActions(
	sessionID string,
	readItem func() pluginapi.WorktreeManagedItem,
) {
	isRowBusy := func() bool {
		return st.rowBusySig.Get() == sessionID
	}

	ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Children(func() {
		action.IconButton(action.IconSpec{
			Key:        "wt-row-reveal-" + sessionID,
			Icon:       icons.FolderOpen,
			Label:      wtLocFn(revealMenuLabel),
			Tooltip:    wtLocFn(revealMenuLabel),
			Size:       26,
			IconSize:   13,
			ShrinkZero: true,
			Disabled: func() bool {
				it := readItem()
				hasReveal := st.deps.RevealRoot != nil || st.deps.Reveal != nil
				return !hasReveal || !it.Exists || firstNonEmpty(it.Root, it.CWD) == ""
			},
			OnClick: func() {
				st.runRowReveal(sessionID)
			},
		})
		action.IconButton(action.IconSpec{
			Key:        "wt-row-del-" + sessionID,
			Icon:       icons.Trash2,
			Label:      wtLocFn(locales.Messages.WtSettingsDeleteConfirmTitle),
			Tooltip:    wtLocFn(locales.Messages.WtSettingsDeleteConfirmTitle),
			Size:       26,
			IconSize:   13,
			Tone:       action.IconToneDangerHover,
			ShrinkZero: true,
			Disabled:   isRowBusy,
			OnClick: func() {
				// 打开确认框瞬间按值冻结当前目标会话记录，后续切会话或列表刷新不得变更已锁定目标。
				cp := ui.Untrack(readItem)
				st.cleanConfirm = nil
				st.deleteConfirm = &cp
				st.bumpOverlay()
			},
		})
	})
}

func isManagedItemDirty(item pluginapi.WorktreeManagedItem) bool {
	if item.Detached || !item.Exists {
		return false
	}
	return item.Dirty || item.Conflicted || len(item.Uncommitted) > 0
}

func managedStatusText(item pluginapi.WorktreeManagedItem, m locales.Messages) string {
	switch {
	case strings.TrimSpace(item.Error) != "" && !item.HasActiveWorktree:
		return m.WtFailedTitle()
	case item.Detached || !item.Exists:
		return m.WtSettingsStatusDetached()
	case item.Conflicted:
		return m.WtSettingsStatusConflict()
	case item.Dirty || len(item.Uncommitted) > 0:
		return m.WtSettingsStatusDirty(max(len(item.Uncommitted), 1))
	default:
		return m.WtSettingsStatusClean()
	}
}

func resolveManagedStatusColor(item pluginapi.WorktreeManagedItem, r ui.Reader[theme.Palette]) s.Color {
	pal := r.Get()
	switch {
	case strings.TrimSpace(item.Error) != "" && !item.HasActiveWorktree:
		return pal.Danger
	case item.Detached || !item.Exists:
		return pal.InkFaint
	case item.Conflicted, item.Dirty, len(item.Uncommitted) > 0:
		return pal.Warning
	default:
		return pal.Ok
	}
}
