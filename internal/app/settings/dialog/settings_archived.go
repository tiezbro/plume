// settings_archived.go 提供已归档会话按项目折叠分组（默认收起）、项目筛选、搜索、一键展开/收起与批量管理页面。
package dialog

import (
	"math"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
)

const (
	archivedLooseGroupKey     = "__loose__"
	archivedGroupHeaderHeight = float32(38)
)

func (a *view) buildArchivedPage(m locales.Messages) {
	if a.app.Settings.ArchivedExpandedGroups == nil {
		a.app.Settings.ArchivedExpandedGroups = map[string]bool{}
	}
	if a.app.Settings.ArchivedSelected == nil {
		a.app.Settings.ArchivedSelected = map[string]bool{}
	}
	querySig := ui.NewSignal(a.app.Settings.ArchivedQuery)
	firstSync := true
	ui.Watch(func() uint64 { return a.app.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if querySig.Peek() != a.app.Settings.ArchivedQuery {
			querySig.Set(a.app.Settings.ArchivedQuery)
		}
	})
	ap := newArchivedPalette()
	kit.SettingsPageHeader(table.PageHeaderSpec{
		Key:      "archived-header",
		Icon:     icons.Archive,
		Title:    func() string { return m.SettingsNavArchived() },
		Subtitle: func() string { return m.SettingsArchivedSubtitle() },
	})
	resolveData := func(peek bool) archivedViewData {
		raw := querySig.Get()
		if peek {
			raw = querySig.Peek()
		}
		return a.resolveArchivedData(raw, m)
	}

	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		allCount, _ := a.archivedSessionsCached("", "")
		return allCount > 0
	}, func() { a.buildArchivedToolbar(querySig, resolveData, m) })

	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return a.app.Settings.ArchivedSelectMode && len(resolveData(false).archived) > 0
	}, func() { a.buildArchivedBatchBar(resolveData, ap, m) })

	ss := a.app.SettingsSignals()
	reducedFn := func() bool {
		_ = ss.ReduceMotion.Get()
		return a.app.WatchReduceMotion()
	}

	groupKeysMemo := ui.NewMemoFunc(func() []string {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		groups := resolveData(false).groups
		keys := make([]string, len(groups))
		for i, g := range groups {
			keys[i] = g.key
		}
		return keys
	}, slices.Equal)

	ui.Column().Key("arch-section").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(func() string {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSectionTitle(len(resolveData(false).archived))
		}).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(ap.inkMuted), s.Padding(0, 2), s.NoShrink(true))

		ui.Show(func() bool { return len(groupKeysMemo.Get()) == 0 }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(28, 16), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), ap.card).Children(func() {
				ui.Text(func() string {
					_ = a.app.Signals.Watch(kit.DomainSettings)
					if strings.TrimSpace(querySig.Get()) != "" || a.app.Settings.ArchivedProjectFilter != "" {
						return m.SettingsArchivedEmptySearch()
					}
					return m.SettingsArchivedEmpty()
				}).Style(s.FontSize(13), s.TextColor(ap.inkFaint))
			})
		}, func() {
			c := ui.Current()
			scrollSt := kit.EnsureScroll(&a.app.Settings.ArchivedScroll)
			sticky := anim.NewTwoLevelStickyController(scrollSt, func() uint64 {
				return a.app.Signals.Watch(kit.DomainSettings)
			})
			// 因为每个分组需要用 PlumeCollapseDynamic 做连续高度裁切推进下方兄弟分组，
			// 且外层卡片需要叠加与滚动容器同裁剪盒的贴顶槽，所以用 Column 卡片包住自适应高度的 NativeScroll。
			archWrap := ui.Column().Key("arch-groups-wrap").Style(
				s.Shrink(1), s.MinHeight(0), s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), ap.card,
			)
			archWrap.Children(func() {
				layout.NativeScroll("arch-groups-list", scrollSt, layout.NativeScrollOptions{
					FitContent:  true,
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
					Sticky:      sticky,
					OnScrollElement: func(sc ui.Element) {
						sticky.AttachScroll(sc)
						edgefade.Attach(sc, func() edgefade.Spec {
							return edgefade.Spec{
								TopClear:   float32(math.Ceil(float64(sticky.TopClear.Get()))),
								TopFade:    sticky.TopFade.Get(),
								BottomFade: sticky.BotFade.Get(),
							}
						})
					},
				}, func() {
					listCol := ui.Column().Key("arch-groups-col").Style(s.Width(s.Fill))
					listColSize := listCol.Size()
					listCol.Children(func() {
						ui.For(groupKeysMemo, func(gKey string) string { return gKey }, func(gKey string) {
							a.buildArchivedGroupSection(gKey, groupKeysMemo, querySig, resolveData, reducedFn, sticky, ap, m)
						})
					})
					ui.Watch(listColSize.Get, func(_, _ ui.Size) { sticky.Sync() })
					c.Post(sticky.Sync)
				})
				a.buildArchivedStickyOverlay(sticky, scrollSt, querySig, resolveData, reducedFn, ap)
			})
		})
	})
}

func (a *view) buildArchivedToolbar(
	querySig *ui.Signal[string],
	resolveData func(bool) archivedViewData,
	m locales.Messages,
) {
	ui.Row().Key("arch-toolbar").Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
		kit.SearchInputBox(kit.SearchInputSpec{
			BoxKey:      "arch-search-box",
			InputKey:    "arch-search-input",
			ClearKey:    "arch-search-clear",
			Query:       querySig,
			Label:       m.SettingsArchivedSearchLabel(),
			Placeholder: m.SettingsArchivedSearchPlaceholder(),
			ClearLabel:  func() string { return m.SettingsArchivedSearchClear() },
			Height:      32,
			FontSize:    13,
			IconSize:    13.5,
			PadX:        10,
			OnChange: func(v string) {
				a.app.Settings.ArchivedQuery = v
				a.app.Signals.Notify(kit.DomainSettings)
			},
		}).Style(s.Basis(180), s.MaxWidth(s.Percent(100)))

		filterSel := form.Select(form.SelectSpec{
			Key:    "arch-proj-filter",
			Label:  m.SettingsArchivedFilterAll(),
			Width:  144,
			Height: 32,
			Value: func() string {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				if a.app.Settings.ArchivedProjectFilter == archivedLooseGroupKey {
					return m.SettingsArchivedLooseGroup()
				}
				if a.app.Settings.ArchivedProjectFilter != "" {
					if pr, _ := a.app.FindProject(a.app.Settings.ArchivedProjectFilter); pr != nil {
						return pr.Name
					}
				}
				return m.SettingsArchivedFilterAll()
			},
		})
		setProjectFilter := func(val string) func() {
			return func() {
				a.app.Settings.ArchivedProjectFilter = val
				a.app.Signals.Notify(kit.DomainSettings)
			}
		}
		filterSel.Menu(func(menu *ui.Menu) {
			menu.Item(m.SettingsArchivedFilterAll()).OnClick(setProjectFilter(""))
			for _, pr := range a.app.Projects {
				menu.Item(pr.Name).OnClick(setProjectFilter(pr.ID))
			}
			menu.Item(m.SettingsArchivedLooseGroup()).OnClick(setProjectFilter(archivedLooseGroupKey))
		})

		ui.Show(func() bool {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			d := resolveData(false)
			return len(d.groups) > 0 && !d.forceExpanded
		}, func() {
			archivedReactiveBtn("arch-toggle-groups", func() string {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				if a.anyArchivedGroupCollapsed(resolveData(false).groups) {
					return m.SettingsArchivedExpandAll()
				}
				return m.SettingsArchivedCollapseAll()
			}, func() {
				groups := resolveData(true).groups
				expand := a.anyArchivedGroupCollapsed(groups)
				for _, g := range groups {
					a.app.Settings.ArchivedExpandedGroups[g.key] = expand
				}
				a.app.Signals.Notify(kit.DomainSettings)
			})
		})
		ui.Show(func() bool {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			n, _ := a.archivedSessionsCached("", "")
			return n > 1 || a.app.Settings.ArchivedSelectMode
		}, func() {
			archivedReactiveBtn("arch-toggle-select", func() string {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				if a.app.Settings.ArchivedSelectMode {
					return m.SettingsArchivedBatchDone()
				}
				return m.SettingsArchivedBatchSelect()
			}, func() {
				a.app.Settings.ArchivedSelectMode = !a.app.Settings.ArchivedSelectMode
				if !a.app.Settings.ArchivedSelectMode {
					clear(a.app.Settings.ArchivedSelected)
				}
				a.app.Signals.Notify(kit.DomainSettings)
			})
		})
		kit.SettingsDangerButton("arch-clear-all", m.SettingsArchivedClearAll(), func() {
			a.app.Settings.ArchivedClearConfirm = true
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		})
	})
}

func (a *view) buildArchivedBatchBar(resolveData func(bool) archivedViewData, ap archivedPalette, m locales.Messages) {
	ui.Row().Key("arch-batch-bar").Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.Padding(8, 12), s.BorderWidth(1), s.Gap(8), s.Align(s.Center), ap.card).Children(func() {
		archivedReactiveBtn("arch-sel-all", func() string {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			archived := resolveData(false).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				return m.SettingsArchivedDeselectAll()
			}
			return m.SettingsArchivedSelectAll()
		}, func() {
			archived := resolveData(true).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				clear(a.app.Settings.ArchivedSelected)
			} else {
				for _, sess := range archived {
					a.app.Settings.ArchivedSelected[sess.ID] = true
				}
			}
			a.app.Signals.Notify(kit.DomainSettings)
		})
		ui.Text(func() string {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSelectedCount(len(a.archivedSelectedIDs(resolveData(false).archived)))
		}).Style(s.FontSize(12.5), s.TextColor(ap.inkMuted))
		ui.Spacer()
		ui.Show(func() bool {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			return len(a.archivedSelectedIDs(resolveData(false).archived)) > 0
		}, func() {
			kit.SettingsButton("arch-batch-restore", m.SettingsArchivedBatchRestore(), func() {
				for _, id := range a.archivedSelectedIDs(resolveData(true).archived) {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(id, false)
					}
				}
				clear(a.app.Settings.ArchivedSelected)
				a.app.Settings.ArchivedSelectMode = false
				a.app.Signals.Notify(kit.DomainSettings)
			})
			kit.SettingsDangerButton("arch-batch-delete", m.SettingsArchivedBatchDelete(), func() {
				win := a.app.MainWindow()
				win.Confirms.ArchivedBatchDeleteIDs = append([]string(nil), a.archivedSelectedIDs(resolveData(true).archived)...)
				win.SyncConfirmDialogSignals()
				a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			})
		})
	})
}
