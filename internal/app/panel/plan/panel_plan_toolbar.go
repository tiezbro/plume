// panel_plan_toolbar.go 渲染计划面板固定顶栏、多计划下拉切换弹层与外部应用打开菜单。
package plan

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildPlanToolbar(
	tabID int,
	revTick func() uint64,
	extMenuOpen *ui.Signal[bool],
	extMenuEl *ui.Element,
	bump func(),
	onBackUnified func(),
) {
	c := ui.Current()
	pal := theme.Reader()
	msgsFn := func() locales.Messages { return locales.In(c.Locale()) }
	ink := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })

	type toolbarSnap struct {
		hasPlan     bool
		multiChoice bool
		pickerOpen  bool
		showSource  bool
		label       string
		filePath    string
		shortPath   string
	}
	snapMemo := ui.NewMemo(func() toolbarSnap {
		_ = revTick()
		st := a.host.tabState(tabID)
		if st == nil {
			return toolbarSnap{}
		}
		_, _, totalChoices := a.syncPlanMetadata(st)
		label := st.Title
		if strings.TrimSpace(label) == "" {
			label = filepath.Base(st.FilePath)
		}
		if label == "" {
			label = locales.PlanPanelTab()
		}
		return toolbarSnap{
			hasPlan:     true,
			multiChoice: totalChoices > 1,
			pickerOpen:  st.PickerOpen,
			showSource:  st.ShowSource,
			label:       label,
			filePath:    st.FilePath,
			shortPath:   kit.ShortenHomePath(st.FilePath),
		}
	})
	labelFn := func() string { return snapMemo.Get().label }
	pathFn := func() string { return snapMemo.Get().filePath }
	shortPathFn := func() string { return snapMemo.Get().shortPath }
	hasPath := ui.NewMemo(func() bool { return snapMemo.Get().filePath != "" })
	multiChoice := ui.NewMemo(func() bool { return snapMemo.Get().multiChoice })

	ui.Row().Key(fmt.Sprintf("plan-bar-%d", tabID)).Style(
		s.NoShrink(true), s.Width(s.Fill), s.Height(36),
		s.Padding(0, 10, 0, 12), s.Gap(6), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		ui.Show(func() bool { return snapMemo.Get().hasPlan }, func() {
			if onBackUnified != nil {
				action.Button(action.ButtonSpec{
					Key:      fmt.Sprintf("plan-back-unified-%d", tabID),
					Icon:     icons.ArrowLeft,
					Label:    func() string { return msgsFn().PlanDetailBackToUnified() },
					Tone:     action.ToneGhost,
					Size:     action.SizeSM,
					IconSize: 12,
					OnClick:  onBackUnified,
				})
			}

			ui.Icon(icons.FileText).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
			)
			ui.Show(multiChoice, func() {
				var pickerRef *ui.Element
				if st := a.host.tabState(tabID); st != nil {
					pickerRef = &st.PickerBtnHandle
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     fmt.Sprintf("plan-picker-btn-%d", tabID),
					Label:   labelFn,
					Tooltip: pathFn,
					Tone:    primitive.ToneGhost,
					Radius:  primitive.RadiusSM,
					Padding: s.Padding(3, 6),
					Active:  func() bool { return snapMemo.Get().pickerOpen },
					Ref:     pickerRef,
					OnClick: func() {
						if st := a.host.tabState(tabID); st != nil {
							st.PickerOpen = !st.PickerOpen
							bump()
						}
					},
					Children: func(primitive.InteractiveState) {
						ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
							ui.Text(labelFn).Style(s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true))
							action.DropdownChevron(fmt.Sprintf("plan-picker-chev-%d", tabID), func() bool { return snapMemo.Get().pickerOpen }, 11, inkFaint)
						})
					},
				})
			}, func() {
				ui.Text(labelFn).Tooltip(pathFn).Style(
					s.FontSize(12.5), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true),
				)
			})

			ui.Show(hasPath, func() {
				ui.Text(shortPathFn).Tooltip(pathFn).Style(
					s.FontSize(11.5), s.TextColor(inkFaint), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
			}, func() {
				ui.Spacer().Style(s.MinWidth(4))
			})

			ui.Show(hasPath, func() {
				openTipFn := func() string {
					_ = a.app.Signals.Watch(kit.DomainSettings)
					_ = a.app.Signals.Watch(kit.DomainEditors)
					m := msgsFn()
					if ed, ok := kit.PreferredEditorCachedFor(a.app.Prefs.PreferredEditor); ok {
						return m.MdContextOpenInEditor(ed.Name)
					}
					return m.PlanOpenExternalTip()
				}
				btnRadius := theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) })
				ui.Row().Key(fmt.Sprintf("plan-ext-grp-%d", tabID)).Style(s.NoShrink(true), s.Align(s.Center), s.Gap(1)).Children(func() {
					action.IconButton(action.IconSpec{
						Key:        fmt.Sprintf("plan-ext-%d", tabID),
						Icon:       icons.ExternalLink,
						Label:      openTipFn,
						Tooltip:    openTipFn,
						Size:       24,
						IconSize:   12.5,
						ShrinkZero: true,
						OnClick:    func() { a.openPlanFileExternal(snapMemo.Peek().filePath) },
					}).Style(btnRadius)
					action.IconButton(action.IconSpec{
						Key:   fmt.Sprintf("plan-ext-menu-%d", tabID),
						Icon:  icons.ChevronDown,
						Label: func() string { return msgsFn().PlanSwitchExternalAppTip() },
						Tooltip: func() string {
							if extMenuOpen.Get() {
								return ""
							}
							return msgsFn().PlanSwitchExternalAppTip()
						},
						Size:        20,
						IconSize:    11,
						Active:      extMenuOpen.Get,
						Expanded:    extMenuOpen.Get,
						HasExpanded: true,
						Ref:         extMenuEl,
						OnClick:     func() { extMenuOpen.Set(!extMenuOpen.Peek()) },
					}).Style(btnRadius)
				})
			})

			srcTipFn := func() string {
				m := msgsFn()
				if snapMemo.Get().showSource {
					return m.PlanViewDocumentTip()
				}
				return m.PlanViewSourceTip()
			}
			action.IconButton(action.IconSpec{
				Key:        fmt.Sprintf("plan-src-toggle-%d", tabID),
				Icon:       icons.FileCode,
				Label:      srcTipFn,
				Tooltip:    srcTipFn,
				Size:       24,
				IconSize:   12.5,
				Active:     func() bool { return snapMemo.Get().showSource },
				ShrinkZero: true,
				OnClick: func() {
					if st := a.host.tabState(tabID); st != nil {
						st.ShowSource = !st.ShowSource
						a.notifyPersistNeeded(tabID)
						bump()
					}
				},
			}).Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RBtn) }))
		})
	})
}

func (a *view) buildPlanPickerPopover(
	tabID int,
	revTick func() uint64,
	bump func(),
) {
	st := a.host.tabState(tabID)
	if st == nil {
		return
	}
	c := ui.Current()
	// 待审计划无标题时回落的文案参与条件拼装，语言并进条目重建键，避免浮层构建体直接读语言。
	type pickerKey struct {
		hasPending   bool
		pendingID    string
		pendingTitle string
		plansSig     uint64
		locale       string
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       fmt.Sprintf("plan-picker-%d", tabID),
		Anchor:    st.PickerBtnHandle,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthWide,
		Label:     locales.PlanPanelTab,
		OnClose: func() {
			if cur := a.host.tabState(tabID); cur != nil {
				cur.PickerOpen = false
			}
			bump()
		},
		Body: func(_ ui.Element) {
			ui.DynamicOn(func() pickerKey {
				_ = revTick()
				cur := a.host.tabState(tabID)
				if cur == nil {
					return pickerKey{locale: c.Locale()}
				}
				pending, _, _ := a.syncPlanMetadata(cur)
				k := pickerKey{locale: c.Locale()}
				if pending != nil && pending.PlanPayload != nil {
					k.hasPending = true
					k.pendingID = pending.Req.ID
					k.pendingTitle = pending.PlanPayload.Title
				}
				h := uint64(14695981039346656037)
				h = kit.FnvMixUint64(h, uint64(len(cur.Plans)))
				for _, item := range cur.Plans {
					h = kit.FnvMixString(h, item.File)
					h = kit.FnvMixString(h, item.Title)
				}
				k.plansSig = h
				return k
			}, func(k pickerKey) {
				cur := a.host.tabState(tabID)
				if cur == nil {
					return
				}
				m := locales.In(k.locale)
				pending, _, _ := a.syncPlanMetadata(cur)
				if pending != nil && pending.PlanPayload != nil {
					pp := pending.PlanPayload
					reqID := pending.Req.ID
					label := pp.Title
					if strings.TrimSpace(label) == "" {
						label = m.PlanPanelTab()
					}
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:   fmt.Sprintf("plan-pick-pending-%d", tabID),
						Icon:  icons.FileText,
						Title: label,
						Selected: func() bool {
							_ = revTick()
							active := a.host.tabState(tabID)
							return active != nil && active.RequestID != "" && active.RequestID == reqID
						},
						OnClick: func() {
							active := a.host.tabState(tabID)
							if active == nil {
								return
							}
							active.LoadGen++
							active.Title = pp.Title
							active.FilePath = pp.File
							active.Markdown = pp.Plan
							active.RequestID = reqID
							active.Loading = false
							active.ResetScroll()
							active.PickerOpen = false
							a.loadPlanContentIfNeeded(tabID, active)
							a.notifyPersistNeeded(tabID)
							bump()
						},
					})
				}
				for idx, item := range cur.Plans {
					pl := item
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:   fmt.Sprintf("plan-pick-%d-%d", tabID, idx),
						Icon:  icons.FileText,
						Title: pl.Title,
						Selected: func() bool {
							_ = revTick()
							active := a.host.tabState(tabID)
							return active != nil && active.RequestID == "" && pl.File == active.FilePath
						},
						OnClick: func() {
							active := a.host.tabState(tabID)
							if active == nil {
								return
							}
							active.LoadGen++
							active.Title = pl.Title
							active.FilePath = pl.File
							active.Markdown = pl.Plan
							active.RequestID = ""
							active.Loading = false
							active.ResetScroll()
							active.PickerOpen = false
							a.loadPlanContentIfNeeded(tabID, active)
							a.notifyPersistNeeded(tabID)
							bump()
						},
					})
				}
			})
		},
	})
}

func (a *view) openPlanFileExternal(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if ed, ok := kit.PreferredEditorFor(a.app.Prefs.PreferredEditor); ok {
		if err := kit.OpenPathInEditor(ed, path, 0); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		}
		return
	}
	a.app.OpenLocalPath(path)
}

func (a *view) buildPlanExternalAppMenu(
	tabID int,
	filePath string,
	anchor *ui.Element,
	open *ui.Signal[bool],
) {
	c := ui.Current()
	var anchorEl ui.Element
	if anchor != nil {
		anchorEl = *anchor
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       fmt.Sprintf("plan-ext-pop-%d", tabID),
		Anchor:    anchorEl,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     200,
		Role:      ui.RoleMenu,
		Label:     locales.PlanSwitchExternalAppTip,
		OnClose:   func() { open.Set(false) },
		Body: func(_ ui.Element) {
			type menuKey struct {
				locale   string
				revision uint64
			}
			ui.DynamicOn(func() menuKey {
				return menuKey{c.Locale(), a.app.Signals.Watch(kit.DomainEditors)}
			}, func(key menuKey) {
				m := locales.In(key.locale)
				editors, _ := kit.CachedInstalledEditors()
				pref := strings.TrimSpace(a.app.Prefs.PreferredEditor)
				for _, item := range editors {
					ed := item
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:      fmt.Sprintf("plan-ext-ed-%d-%s", tabID, ed.ID),
						Icon:     icons.ExternalLink,
						Title:    ed.Name,
						Selected: func() bool { return pref == ed.ID },
						OnClick: func() {
							open.Set(false)
							a.app.Prefs.PreferredEditor = ed.ID
							a.app.SavePreferences()
							if err := kit.OpenPathInEditor(ed, filePath, 0); err != nil {
								a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
							}
						},
					})
				}
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      fmt.Sprintf("plan-ext-sys-%d", tabID),
					Icon:     icons.FileText,
					Title:    m.PreviewOpenDefault(),
					Selected: func() bool { return pref == "" },
					OnClick: func() {
						open.Set(false)
						a.app.OpenLocalPath(filePath)
					},
				})
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:   fmt.Sprintf("plan-ext-reveal-%d", tabID),
					Icon:  icons.FolderOpen,
					Title: kit.PreferredEditorRevealLabel(m),
					OnClick: func() {
						open.Set(false)
						mygo.Shell.ShowItemInFolder(filePath)
					},
				})
			})
		},
	})
}
