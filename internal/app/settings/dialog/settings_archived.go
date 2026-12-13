// settings_archived.go 提供已归档会话按项目折叠分组（默认收起）、项目筛选、搜索、一键展开/收起与批量管理页面。
package dialog

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const archivedLooseGroupKey = "__loose__"

func (a *view) buildArchivedPage(m locales.Messages) {
	if a.Settings.ArchivedExpandedGroups == nil {
		a.Settings.ArchivedExpandedGroups = map[string]bool{}
	}
	if a.Settings.ArchivedSelected == nil {
		a.Settings.ArchivedSelected = map[string]bool{}
	}
	querySig := ui.NewSignal(a.Settings.ArchivedQuery)
	firstSync := true
	ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if querySig.Peek() != a.Settings.ArchivedQuery {
			querySig.Set(a.Settings.ArchivedQuery)
		}
	})
	ap := newArchivedPalette()
	resolveData := func(peek bool) archivedViewData {
		raw := querySig.Get()
		if peek {
			raw = querySig.Peek()
		}
		return a.resolveArchivedData(raw, m)
	}

	ui.Show(func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		allCount, _ := a.archivedSessionsCached("", "")
		return allCount > 0
	}, func() { a.buildArchivedToolbar(querySig, resolveData, m) })

	ui.Show(func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		return a.Settings.ArchivedSelectMode && len(resolveData(false).archived) > 0
	}, func() { a.buildArchivedBatchBar(resolveData, ap, m) })

	rowsMemo := ui.NewMemoFunc(func() []archivedFlatRow {
		_ = a.Signals.Watch(kit.DomainSettings)
		d := resolveData(false)
		rows := make([]archivedFlatRow, 0, len(d.groups)+len(d.archived))
		for gi, g := range d.groups {
			expanded := d.forceExpanded || a.Settings.ArchivedExpandedGroups[g.key]
			rows = append(rows, archivedFlatRow{key: "hdr:" + g.key, isHeader: true, first: gi == 0, groupKey: g.key, label: g.label, count: len(g.sessions)})
			if expanded {
				for _, sess := range g.sessions {
					rows = append(rows, archivedFlatRow{key: "sess:" + sess.ID, summary: sess})
				}
			}
		}
		return rows
	}, nil)

	ui.Column().Key("arch-section").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(func() string {
			_ = a.Signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSectionTitle(len(resolveData(false).archived))
		}).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(ap.inkMuted), s.Padding(0, 2), s.NoShrink(true))

		ui.Show(func() bool { return len(rowsMemo.Get()) == 0 }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(28, 16), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), ap.card).Children(func() {
				ui.Text(func() string {
					_ = a.Signals.Watch(kit.DomainSettings)
					if strings.TrimSpace(querySig.Get()) != "" || a.Settings.ArchivedProjectFilter != "" {
						return m.SettingsArchivedEmptySearch()
					}
					return m.SettingsArchivedEmpty()
				}).Style(s.FontSize(13), s.TextColor(ap.inkFaint))
			})
		}, func() {
			scrollSt := kit.EnsureScroll(&a.Settings.ArchivedScroll)
			archWrap := ui.Box().Key("arch-groups-wrap").Style(
				s.Shrink(1), s.MinHeight(0), s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), ap.card,
			)
			archWrap.Children(func() {
				listEl := ui.List(rowsMemo, func(row archivedFlatRow) string { return row.key }, func(row archivedFlatRow, _ ui.ListRow) {
					if !row.isHeader {
						a.buildArchivedSessionRow(row.summary, ap, m)
						return
					}
					a.buildArchivedGroupHeaderRow(row, querySig, ap)
				})
				listEl.Key("arch-groups-list").Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0))
				listEl.TrackScroll(scrollSt).Scrollbars(false)
				layout.AttachNativeListPhysics("arch-groups-list", archWrap, listEl.Element, scrollSt, layout.NativeScrollOptions{TopInset: 4, BottomInset: func() float32 { return 4 }})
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
				a.Settings.ArchivedQuery = v
				a.Signals.Notify(kit.DomainSettings)
			},
		}).Style(s.Basis(180), s.MaxWidth(s.Percent(100)))

		filterSel := form.Select(form.SelectSpec{
			Key:    "arch-proj-filter",
			Label:  m.SettingsArchivedFilterAll(),
			Width:  144,
			Height: 32,
			Value: func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				if a.Settings.ArchivedProjectFilter == archivedLooseGroupKey {
					return m.SettingsArchivedLooseGroup()
				}
				if a.Settings.ArchivedProjectFilter != "" {
					if pr, _ := a.FindProject(a.Settings.ArchivedProjectFilter); pr != nil {
						return pr.Name
					}
				}
				return m.SettingsArchivedFilterAll()
			},
		})
		setProjectFilter := func(val string) func() {
			return func() {
				a.Settings.ArchivedProjectFilter = val
				a.Signals.Notify(kit.DomainSettings)
			}
		}
		filterSel.Menu(func(menu *ui.Menu) {
			menu.Item(m.SettingsArchivedFilterAll()).OnClick(setProjectFilter(""))
			for _, pr := range a.Projects {
				menu.Item(pr.Name).OnClick(setProjectFilter(pr.ID))
			}
			menu.Item(m.SettingsArchivedLooseGroup()).OnClick(setProjectFilter(archivedLooseGroupKey))
		})

		ui.Show(func() bool {
			_ = a.Signals.Watch(kit.DomainSettings)
			d := resolveData(false)
			return len(d.groups) > 0 && !d.forceExpanded
		}, func() {
			archivedReactiveBtn("arch-toggle-groups", func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				if a.anyArchivedGroupCollapsed(resolveData(false).groups) {
					return m.SettingsArchivedExpandAll()
				}
				return m.SettingsArchivedCollapseAll()
			}, func() {
				groups := resolveData(true).groups
				expand := a.anyArchivedGroupCollapsed(groups)
				for _, g := range groups {
					a.Settings.ArchivedExpandedGroups[g.key] = expand
				}
				a.Signals.Notify(kit.DomainSettings)
			})
		})
		ui.Show(func() bool {
			_ = a.Signals.Watch(kit.DomainSettings)
			n, _ := a.archivedSessionsCached("", "")
			return n > 1 || a.Settings.ArchivedSelectMode
		}, func() {
			archivedReactiveBtn("arch-toggle-select", func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				if a.Settings.ArchivedSelectMode {
					return m.SettingsArchivedBatchDone()
				}
				return m.SettingsArchivedBatchSelect()
			}, func() {
				a.Settings.ArchivedSelectMode = !a.Settings.ArchivedSelectMode
				if !a.Settings.ArchivedSelectMode {
					clear(a.Settings.ArchivedSelected)
				}
				a.Signals.Notify(kit.DomainSettings)
			})
		})
		kit.SettingsDangerButton("arch-clear-all", m.SettingsArchivedClearAll(), func() {
			a.Settings.ArchivedClearConfirm = true
			a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		})
	})
}

func (a *view) buildArchivedGroupHeaderRow(row archivedFlatRow, querySig *ui.Signal[string], ap archivedPalette) {
	controlCursor := theme.ControlCursor()

	gKey := row.groupKey
	isForced := func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		return strings.TrimSpace(querySig.Get()) != "" || a.Settings.ArchivedProjectFilter != "" || a.Settings.ArchivedSelectMode
	}
	isExpanded := func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		return isForced() || a.Settings.ArchivedExpandedGroups[gKey]
	}
	hovered := ui.NewSignal(false)
	attrs := []s.Attr{
		s.Width(s.Fill), s.Height(38), s.Padding(0, 14), s.Align(s.Center), s.Background(s.Transparent),
		s.Dynamic(func() s.Attr {
			cur := ap.r.Get()
			if isForced() {
				return theme.HoverAttr(cur.Animating)
			}
			return s.Of(s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
		}),
	}
	if !row.first {
		attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(ap.lineSoft))
	}
	hdr := ui.ButtonBase().Key("arch-grp-hdr-" + gKey).Style(attrs...).Label(row.label).Expanded(isExpanded).OnHover(func(in bool) { hovered.Set(in) })
	arrowCol := ui.AnimateColorTo(func() s.Color {
		if hovered.Get() {
			return ap.r.Get().InkMuted
		}
		return ap.r.Get().InkFaint
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: theme.EasePlumeOut, NonMotion: true})
	rot := theme.AnimateToOrJump(func() float32 {
		if isExpanded() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: theme.EasePlumeOut}, a.ReduceMotion)
	hdr.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Show(func() bool { return !isForced() }, func() {
				ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(arrowCol.Get), ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }))
			})
			ui.Icon(icons.Folder).Style(s.Width(14), s.Height(14), s.TextColor(ap.inkMuted), s.NoShrink(true))
			ui.Text(row.label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			ui.Text(fmt.Sprintf("%d", row.count)).Style(s.FontSize(11.5), s.TextColor(ap.inkFaint), s.FontFeatures("tnum"), s.NoShrink(true))
		})
	})
	hdr.OnClick(func() {
		if !ui.Untrack(isForced) {
			a.Settings.ArchivedExpandedGroups[gKey] = !a.Settings.ArchivedExpandedGroups[gKey]
			a.Signals.Notify(kit.DomainSettings)
		}
	})
}

func (a *view) buildArchivedBatchBar(resolveData func(bool) archivedViewData, ap archivedPalette, m locales.Messages) {
	ui.Row().Key("arch-batch-bar").Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.Padding(8, 12), s.BorderWidth(1), s.Gap(8), s.Align(s.Center), ap.card).Children(func() {
		archivedReactiveBtn("arch-sel-all", func() string {
			_ = a.Signals.Watch(kit.DomainSettings)
			archived := resolveData(false).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				return m.SettingsArchivedDeselectAll()
			}
			return m.SettingsArchivedSelectAll()
		}, func() {
			archived := resolveData(true).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				clear(a.Settings.ArchivedSelected)
			} else {
				for _, sess := range archived {
					a.Settings.ArchivedSelected[sess.ID] = true
				}
			}
			a.Signals.Notify(kit.DomainSettings)
		})
		ui.Text(func() string {
			_ = a.Signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSelectedCount(len(a.archivedSelectedIDs(resolveData(false).archived)))
		}).Style(s.FontSize(12.5), s.TextColor(ap.inkMuted))
		ui.Spacer()
		ui.Show(func() bool {
			_ = a.Signals.Watch(kit.DomainSettings)
			return len(a.archivedSelectedIDs(resolveData(false).archived)) > 0
		}, func() {
			kit.SettingsButton("arch-batch-restore", m.SettingsArchivedBatchRestore(), func() {
				for _, id := range a.archivedSelectedIDs(resolveData(true).archived) {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(id, false)
					}
				}
				clear(a.Settings.ArchivedSelected)
				a.Settings.ArchivedSelectMode = false
				a.Signals.Notify(kit.DomainSettings)
			})
			kit.SettingsDangerButton("arch-batch-delete", m.SettingsArchivedBatchDelete(), func() {
				a.Overlays.Confirms.ArchivedBatchDeleteIDs = append([]string(nil), a.archivedSelectedIDs(resolveData(true).archived)...)
				a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			})
		})
	})
}

func (a *view) buildArchivedSessionRow(sess session.Summary, ap archivedPalette, m locales.Messages) {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	title := sess.Title
	if title == "" {
		title = m.TrayNewSessionFallback()
	}
	watchSettingsBool := func(read func() bool) func() bool {
		return func() bool {
			_ = a.Signals.Watch(kit.DomainSettings)
			return read()
		}
	}
	ui.Row().Key("arch-"+sess.ID).Style(
		s.Width(s.Fill), s.Padding(10, 16, 10, 32), s.Gap(12), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0), s.BorderColor(ap.lineSoft),
	).Children(func() {
		ui.Show(watchSettingsBool(func() bool { return a.Settings.ArchivedSelectMode }), func() {
			cb := ui.ButtonBase().Key("arch-cb-"+sess.ID).Style(
				s.Width(22), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(ap.r, func(cur theme.Palette) s.Attr { return s.Radius(cur.RSM) }),
			).Label(m.SettingsArchivedSelectItemLabel(title))
			cb.Children(func() {
				ui.DynamicOn(watchSettingsBool(func() bool { return a.Settings.ArchivedSelected[sess.ID] }), func(checked bool) {
					ic, col := icons.Square, ap.inkFaint
					if checked {
						ic, col = icons.CheckSquare, ap.accent
					}
					ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(col))
				})
			})
			cb.OnClick(func() { a.toggleArchivedSelected(sess.ID) })
		})
		openBtn := ui.ButtonBase().Key("arch-open-"+sess.ID).Style(
			s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip), s.Padding(4, 6), s.Cursor(controlCursor), s.Background(s.Transparent),
			theme.StyleOf(ap.r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
			}),
		).Label(m.SettingsArchivedOpenItemLabel(title))
		openBtn.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					if sess.Pinned {
						ui.Icon(icons.Pin).Style(s.Width(12), s.Height(12), s.TextColor(ap.accent), s.NoShrink(true))
					}
					ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
				ui.Text(func() string {
					_ = a.Signals.Watch(kit.DomainSettings)
					return m.SettingsArchivedItemDetail(sess.MessageCount, kit.SessionAgeIfValid(m, sess.UpdatedAt, kit.WallNow(c)))
				}).Style(s.FontSize(12), s.TextColor(ap.inkFaint), s.SingleLine(true))
			})
		})
		openBtn.OnClick(func() {
			if a.Settings.ArchivedSelectMode {
				a.toggleArchivedSelected(sess.ID)
				return
			}
			a.CloseSettings()
			if a.host.OpenSession != nil {
				a.host.OpenSession(sess.ID)
			}
		})
		ui.Show(watchSettingsBool(func() bool { return !a.Settings.ArchivedSelectMode }), func() {
			ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.SettingsButton("arch-restore-"+sess.ID, m.SettingsArchivedRestore(), func() {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(sess.ID, false)
					}
					a.Signals.Notify(kit.DomainSettings)
				})
				kit.SettingsDangerButton("arch-del-"+sess.ID, m.SettingsArchivedDelete(), func() {
					if a.host.OpenSessionDeleteConfirm != nil {
						a.host.OpenSessionDeleteConfirm(sess)
					}
					a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				})
			})
		})
	})
}
