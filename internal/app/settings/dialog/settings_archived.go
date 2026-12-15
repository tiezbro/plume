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
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const archivedLooseGroupKey = "__loose__"

func (a *view) buildArchivedPage(m locales.Messages) {
	if a.settings.ArchivedExpandedGroups == nil {
		a.settings.ArchivedExpandedGroups = map[string]bool{}
	}
	if a.settings.ArchivedSelected == nil {
		a.settings.ArchivedSelected = map[string]bool{}
	}
	querySig := ui.NewSignal(a.settings.ArchivedQuery)
	firstSync := true
	ui.Watch(func() uint64 { return a.signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if querySig.Peek() != a.settings.ArchivedQuery {
			querySig.Set(a.settings.ArchivedQuery)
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
		_ = a.signals.Watch(kit.DomainSettings)
		allCount, _ := a.archivedSessionsCached("", "")
		return allCount > 0
	}, func() { a.buildArchivedToolbar(querySig, resolveData, m) })

	ui.Show(func() bool {
		_ = a.signals.Watch(kit.DomainSettings)
		return a.settings.ArchivedSelectMode && len(resolveData(false).archived) > 0
	}, func() { a.buildArchivedBatchBar(resolveData, ap, m) })

	rowsMemo := ui.NewMemoFunc(func() []archivedFlatRow {
		_ = a.signals.Watch(kit.DomainSettings)
		d := resolveData(false)
		rows := make([]archivedFlatRow, 0, len(d.groups)+len(d.archived))
		for gi, g := range d.groups {
			expanded := d.forceExpanded || a.settings.ArchivedExpandedGroups[g.key]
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
			_ = a.signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSectionTitle(len(resolveData(false).archived))
		}).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(ap.inkMuted), s.Padding(0, 2), s.NoShrink(true))

		ui.Show(func() bool { return len(rowsMemo.Get()) == 0 }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(28, 16), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), ap.card).Children(func() {
				ui.Text(func() string {
					_ = a.signals.Watch(kit.DomainSettings)
					if strings.TrimSpace(querySig.Get()) != "" || a.settings.ArchivedProjectFilter != "" {
						return m.SettingsArchivedEmptySearch()
					}
					return m.SettingsArchivedEmpty()
				}).Style(s.FontSize(13), s.TextColor(ap.inkFaint))
			})
		}, func() {
			scrollSt := kit.EnsureScroll(&a.settings.ArchivedScroll)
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
				a.settings.ArchivedQuery = v
				a.signals.Notify(kit.DomainSettings)
			},
		}).Style(s.Basis(180), s.MaxWidth(s.Percent(100)))

		filterSel := form.Select(form.SelectSpec{
			Key:    "arch-proj-filter",
			Label:  m.SettingsArchivedFilterAll(),
			Width:  144,
			Height: 32,
			Value: func() string {
				_ = a.signals.Watch(kit.DomainSettings)
				if a.settings.ArchivedProjectFilter == archivedLooseGroupKey {
					return m.SettingsArchivedLooseGroup()
				}
				if a.settings.ArchivedProjectFilter != "" {
					if pr, _ := a.findProject(a.settings.ArchivedProjectFilter); pr != nil {
						return pr.Name
					}
				}
				return m.SettingsArchivedFilterAll()
			},
		})
		setProjectFilter := func(val string) func() {
			return func() {
				a.settings.ArchivedProjectFilter = val
				a.signals.Notify(kit.DomainSettings)
			}
		}
		filterSel.Menu(func(menu *ui.Menu) {
			menu.Item(m.SettingsArchivedFilterAll()).OnClick(setProjectFilter(""))
			for _, pr := range a.projects() {
				menu.Item(pr.Name).OnClick(setProjectFilter(pr.ID))
			}
			menu.Item(m.SettingsArchivedLooseGroup()).OnClick(setProjectFilter(archivedLooseGroupKey))
		})

		ui.Show(func() bool {
			_ = a.signals.Watch(kit.DomainSettings)
			d := resolveData(false)
			return len(d.groups) > 0 && !d.forceExpanded
		}, func() {
			archivedReactiveBtn("arch-toggle-groups", func() string {
				_ = a.signals.Watch(kit.DomainSettings)
				if a.anyArchivedGroupCollapsed(resolveData(false).groups) {
					return m.SettingsArchivedExpandAll()
				}
				return m.SettingsArchivedCollapseAll()
			}, func() {
				groups := resolveData(true).groups
				expand := a.anyArchivedGroupCollapsed(groups)
				for _, g := range groups {
					a.settings.ArchivedExpandedGroups[g.key] = expand
				}
				a.signals.Notify(kit.DomainSettings)
			})
		})
		ui.Show(func() bool {
			_ = a.signals.Watch(kit.DomainSettings)
			n, _ := a.archivedSessionsCached("", "")
			return n > 1 || a.settings.ArchivedSelectMode
		}, func() {
			archivedReactiveBtn("arch-toggle-select", func() string {
				_ = a.signals.Watch(kit.DomainSettings)
				if a.settings.ArchivedSelectMode {
					return m.SettingsArchivedBatchDone()
				}
				return m.SettingsArchivedBatchSelect()
			}, func() {
				a.settings.ArchivedSelectMode = !a.settings.ArchivedSelectMode
				if !a.settings.ArchivedSelectMode {
					clear(a.settings.ArchivedSelected)
				}
				a.signals.Notify(kit.DomainSettings)
			})
		})
		kit.SettingsDangerButton("arch-clear-all", m.SettingsArchivedClearAll(), func() {
			a.settings.ArchivedClearConfirm = true
			a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		})
	})
}

func (a *view) buildArchivedGroupHeaderRow(row archivedFlatRow, querySig *ui.Signal[string], ap archivedPalette) {
	gKey := row.groupKey
	isForced := func() bool {
		_ = a.signals.Watch(kit.DomainSettings)
		return strings.TrimSpace(querySig.Get()) != "" || a.settings.ArchivedProjectFilter != "" || a.settings.ArchivedSelectMode
	}
	isExpanded := func() bool {
		_ = a.signals.Watch(kit.DomainSettings)
		return isForced() || a.settings.ArchivedExpandedGroups[gKey]
	}
	hovered := ui.NewSignal(false)
	extra := []s.Attr{
		s.Dynamic(func() s.Attr {
			cur := ap.r.Get()
			if isForced() {
				return s.Of(s.Cursor(s.CursorDefault), theme.HoverAttr(cur.Animating))
			}
			return s.Of(s.Hover(s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
		}),
	}
	if !row.first {
		extra = append(extra, s.BorderWidth(1, 0, 0, 0), s.BorderColor(ap.lineSoft))
	}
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
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: theme.EasePlumeOut}, a.reduceMotion)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        "arch-grp-hdr-" + gKey,
		Label:      func() string { return row.label },
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusNone,
		FillWidth:  true,
		Height:     38,
		Padding:    s.Padding(0, 14),
		Align:      s.Center,
		Expanded:   isExpanded,
		ExtraStyle: extra,
		OnHover:    func(in bool) { hovered.Set(in) },
		OnClick: func() {
			if !ui.Untrack(isForced) {
				a.settings.ArchivedExpandedGroups[gKey] = !a.settings.ArchivedExpandedGroups[gKey]
				a.signals.Notify(kit.DomainSettings)
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Show(func() bool { return !isForced() }, func() {
					ui.Icon(icons.Chevron).Style(
						s.Width(12), s.Height(12), s.NoShrink(true),
						s.TextColor(arrowCol.Get),
						ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
					)
				})
				ui.Icon(icons.Folder).Style(s.Width(14), s.Height(14), s.TextColor(ap.inkMuted), s.NoShrink(true))
				ui.Text(row.label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				ui.Text(fmt.Sprintf("%d", row.count)).Style(s.FontSize(11.5), s.TextColor(ap.inkFaint), s.FontFeatures("tnum"), s.NoShrink(true))
			})
		},
	})
}

func (a *view) buildArchivedBatchBar(resolveData func(bool) archivedViewData, ap archivedPalette, m locales.Messages) {
	ui.Row().Key("arch-batch-bar").Style(s.Width(s.Fill), s.Wrap(true), s.NoShrink(true), s.Padding(8, 12), s.BorderWidth(1), s.Gap(8), s.Align(s.Center), ap.card).Children(func() {
		archivedReactiveBtn("arch-sel-all", func() string {
			_ = a.signals.Watch(kit.DomainSettings)
			archived := resolveData(false).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				return m.SettingsArchivedDeselectAll()
			}
			return m.SettingsArchivedSelectAll()
		}, func() {
			archived := resolveData(true).archived
			if len(a.archivedSelectedIDs(archived)) == len(archived) {
				clear(a.settings.ArchivedSelected)
			} else {
				for _, sess := range archived {
					a.settings.ArchivedSelected[sess.ID] = true
				}
			}
			a.signals.Notify(kit.DomainSettings)
		})
		ui.Text(func() string {
			_ = a.signals.Watch(kit.DomainSettings)
			return m.SettingsArchivedSelectedCount(len(a.archivedSelectedIDs(resolveData(false).archived)))
		}).Style(s.FontSize(12.5), s.TextColor(ap.inkMuted))
		ui.Spacer()
		ui.Show(func() bool {
			_ = a.signals.Watch(kit.DomainSettings)
			return len(a.archivedSelectedIDs(resolveData(false).archived)) > 0
		}, func() {
			kit.SettingsButton("arch-batch-restore", m.SettingsArchivedBatchRestore(), func() {
				for _, id := range a.archivedSelectedIDs(resolveData(true).archived) {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(id, false)
					}
				}
				clear(a.settings.ArchivedSelected)
				a.settings.ArchivedSelectMode = false
				a.signals.Notify(kit.DomainSettings)
			})
			kit.SettingsDangerButton("arch-batch-delete", m.SettingsArchivedBatchDelete(), func() {
				win := a.mainWindow()
				win.Confirms.ArchivedBatchDeleteIDs = append([]string(nil), a.archivedSelectedIDs(resolveData(true).archived)...)
				win.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			})
		})
	})
}

func (a *view) buildArchivedSessionRow(sess session.Summary, ap archivedPalette, m locales.Messages) {
	c := ui.Current()
	title := sess.Title
	if title == "" {
		title = m.TrayNewSessionFallback()
	}
	watchSettingsBool := func(read func() bool) func() bool {
		return func() bool {
			_ = a.signals.Watch(kit.DomainSettings)
			return read()
		}
	}
	ui.Row().Key("arch-"+sess.ID).Style(
		s.Width(s.Fill), s.Padding(10, 16, 10, 32), s.Gap(12), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0), s.BorderColor(ap.lineSoft),
	).Children(func() {
		ui.Show(watchSettingsBool(func() bool { return a.settings.ArchivedSelectMode }), func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     "arch-cb-" + sess.ID,
				Label:   func() string { return m.SettingsArchivedSelectItemLabel(title) },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusSM,
				Width:   22,
				Height:  22,
				Align:   s.Center,
				Justify: s.Center,
				OnClick: func() { a.toggleArchivedSelected(sess.ID) },
				Children: func(_ primitive.InteractiveState) {
					ui.DynamicOn(watchSettingsBool(func() bool { return a.settings.ArchivedSelected[sess.ID] }), func(checked bool) {
						ic, col := icons.Square, ap.inkFaint
						if checked {
							ic, col = icons.CheckSquare, ap.accent
						}
						ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(col))
					})
				},
			})
		})
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "arch-open-" + sess.ID,
			Label:   func() string { return m.SettingsArchivedOpenItemLabel(title) },
			Tone:    primitive.ToneGhost,
			Radius:  primitive.RadiusSM,
			Padding: s.Padding(4, 6),
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			},
			OnClick: func() {
				if a.settings.ArchivedSelectMode {
					a.toggleArchivedSelected(sess.ID)
					return
				}
				a.closeSettings()
				if a.host.OpenSession != nil {
					a.host.OpenSession(sess.ID)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						if sess.Pinned {
							ui.Icon(icons.Pin).Style(s.Width(12), s.Height(12), s.TextColor(ap.accent), s.NoShrink(true))
						}
						ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					})
					ui.Text(func() string {
						_ = a.signals.Watch(kit.DomainSettings)
						return m.SettingsArchivedItemDetail(sess.MessageCount, kit.SessionAgeIfValid(m, sess.UpdatedAt, kit.WallNow(c)))
					}).Style(s.FontSize(12), s.TextColor(ap.inkFaint), s.SingleLine(true))
				})
			},
		})
		ui.Show(watchSettingsBool(func() bool { return !a.settings.ArchivedSelectMode }), func() {
			ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.SettingsButton("arch-restore-"+sess.ID, m.SettingsArchivedRestore(), func() {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(sess.ID, false)
					}
					a.signals.Notify(kit.DomainSettings)
				})
				kit.SettingsDangerButton("arch-del-"+sess.ID, m.SettingsArchivedDelete(), func() {
					if a.host.OpenSessionDeleteConfirm != nil {
						a.host.OpenSessionDeleteConfirm(sess)
					}
					a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				})
			})
		})
	})
}
