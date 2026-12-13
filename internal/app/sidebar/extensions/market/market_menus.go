// market_menus.go 实现插件市场页头右侧的下拉菜单按钮（项目作用域切换、添加技能与新建插件菜单）。
package market

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildProjectScopeButton(st *stateext.HubState, sig *HubSignals, spec KindHeaderSpec) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	projects := func() []stateext.ProjectOption {
		if spec.Projects != nil {
			return spec.Projects()
		}
		return nil
	}
	menuOpenFn := func() bool { return sig.OpenMenu.Get() == "project" }
	btn := ui.ButtonBase().Key("market-project-scope").Ref(&st.Market.ProjectMenuAnchor).Style(
		s.Height(theme.HeightForm), s.MaxWidth(240), s.Padding(0, theme.Space12),
		s.Cursor(theme.ControlCursor()), s.Background(s.Transparent), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.BorderColor(cur.Line),
				s.Hover(s.Background(cur.CardHover)),
				s.When(menuOpenFn, s.Background(cur.CardHover)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Label(labelReader(spec.PersonalLabel))
	btn.OnClick(func() {
		st.Market.ToggleMenu("project")
		sig.SyncFromState()
	})
	type scopeSnap struct {
		label  string
		isProj bool
	}
	scopeMemo := ui.NewMemo(func() scopeSnap {
		_ = sig.SelectedProjectPath.Get()
		_ = sig.Rev.Get()
		if chosen := st.Market.ResolveProject(projects()); chosen != nil {
			return scopeSnap{label: chosen.Name, isProj: true}
		}
		return scopeSnap{label: readLabel(spec.PersonalLabel), isProj: false}
	})
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
			ui.DynamicOn(func() bool { return scopeMemo.Get().isProj }, func(isProj bool) {
				ic := icons.Monitor
				if isProj {
					ic = icons.Folder
				}
				ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(inkMuted), s.NoShrink(true))
			})
			ui.Text(func() string { return scopeMemo.Get().label }).Style(s.FontSize(marketFontLabel), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			action.DropdownChevron("market-project-chev", menuOpenFn, 13, inkFaint)
		})
	})

	overlay.PopoverHost(menuOpenFn, overlay.PopoverHostOptions{}, func() {
		list := projects()
		chosen := st.Market.ResolveProject(list)
		overlay.Popover(overlay.PopoverSpec{
			Key: "market-project-popover", Anchor: st.Market.ProjectMenuAnchor,
			Placement: overlay.PlacementBottom, Align: overlay.AlignEnd,
			Width: overlay.PopoverWidthDefault, MaxHeight: overlay.PopoverMaxHeight,
			HandleEscape: true,
			OnClose:      WithSync(st.Market.CloseMenu, sig.SyncFromState),
			Body: func(_ ui.Element) {
				ui.DynamicOn(locales.ActiveLocale, func(_ string) {
					personalTitle := ui.Untrack(func() string { return readLabel(spec.PersonalLabel) })
					projectsTitle := ui.Untrack(func() string { return readLabel(spec.ProjectsLabel) })
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						overlay.MenuItem(overlay.MenuItemSpec{
							Key:              "market-proj-personal",
							Title:            personalTitle,
							Icon:             icons.Monitor,
							Selected:         func() bool { return chosen == nil },
							ReserveCheckSlot: true,
							OnClick: func() {
								st.Market.SelectedProjectPath = ""
								st.Market.CloseMenu()
								sig.SyncFromState()
								if spec.OnSelectProject != nil {
									spec.OnSelectProject("")
								}
							},
						})
						if len(list) > 0 {
							overlay.MenuSeparator()
							overlay.MenuSection("market-proj-sec", projectsTitle, 4)
							for _, proj := range list {
								pr := proj
								overlay.MenuItem(overlay.MenuItemSpec{
									Key:              "market-proj-" + pr.ID,
									Title:            pr.Name,
									Icon:             icons.Folder,
									Selected:         func() bool { return chosen != nil && chosen.Path == pr.Path },
									ReserveCheckSlot: true,
									OnClick: func() {
										st.Market.SelectedProjectPath = pr.Path
										st.Market.CloseMenu()
										sig.SyncFromState()
										if spec.OnSelectProject != nil {
											spec.OnSelectProject(pr.Path)
										}
									},
								})
							}
						}
					})
				})
			},
		})
	})
}

func buildDarkMenuButton(
	st *stateext.HubState, sig *HubSignals,
	key, menuID string, label func() string, showChevron bool, anchorRef *ui.Element, body func(ui.Element),
) {
	labelFn := labelReader(label)
	r := theme.Reader()
	shellCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
	shellSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell.Alpha(0.75) })
	btn := ui.ButtonBase().Key(key).Ref(anchorRef).Style(
		s.Height(theme.HeightLG), s.Padding(0, theme.Space16), s.Cursor(theme.ControlCursor()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Ink),
				s.Hover(s.Background(cur.Ink.Alpha(0.88))),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Label(labelFn)
	btn.OnClick(func() {
		st.Market.ToggleMenu(menuID)
		sig.SyncFromState()
	})
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.Plus).Style(s.Width(14), s.Height(14), s.TextColor(shellCol), s.NoShrink(true))
			ui.Text(labelFn).Style(s.FontSize(marketFontLabel), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(shellCol), s.SingleLine(true))
			if showChevron {
				action.DropdownChevron(key+"-chev", func() bool { return sig.OpenMenu.Get() == menuID }, 13, shellSoft)
			}
		})
	})
	overlay.Popover(overlay.PopoverSpec{
		Key: key + "-popover", Open: func() bool { return sig.OpenMenu.Get() == menuID }, Anchor: *anchorRef,
		Placement: overlay.PlacementBottom, Align: overlay.AlignEnd,
		Width: overlay.PopoverWidthWide, HandleEscape: true,
		OnClose: WithSync(st.Market.CloseMenu, sig.SyncFromState),
		Body:    body,
	})
}

func buildAddSkillButton(st *stateext.HubState, sig *HubSignals, spec KindHeaderSpec) {
	buildDarkMenuButton(st, sig, "market-add-skill", "add-skill", spec.AddSkillLabel, false, &st.Market.AddSkillMenuAnchor, func(_ ui.Element) {
		ui.DynamicOn(locales.ActiveLocale, func(_ string) {
			writeTitle := ui.Untrack(func() string { return readLabel(spec.WriteSkillLabel) })
			writeSub := ui.Untrack(func() string { return readLabel(spec.WriteSkillDetail) })
			openTitle := ui.Untrack(func() string { return readLabel(spec.OpenSkillDirLabel) })
			openSub := ui.Untrack(func() string { return readLabel(spec.OpenSkillDirDetail) })
			if spec.OnWriteSkill != nil {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key: "market-skill-write-ai", Title: writeTitle, Subtitle: writeSub,
					Icon: icons.Sparkles,
					OnClick: func() {
						st.Market.CloseMenu()
						sig.SyncFromState()
						spec.OnWriteSkill()
					},
				})
			}
			if spec.OnOpenSkillDir != nil {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key: "market-skill-open-dir", Title: openTitle, Subtitle: openSub,
					Icon: icons.FolderOpen,
					OnClick: func() {
						st.Market.CloseMenu()
						sig.SyncFromState()
						spec.OnOpenSkillDir()
					},
				})
			}
		})
	})
}

func buildNewPluginButton(st *stateext.HubState, sig *HubSignals, spec KindHeaderSpec) {
	buildDarkMenuButton(st, sig, "market-create-plugin", "new-plugin", locales.ExtMarketNewPlugin, true, &st.NewPluginMenuAnchor, func(_ ui.Element) {
		ui.DynamicOn(locales.ActiveLocale, func(lang string) {
			msgs := locales.In(lang)
			if spec.OnCreatePlugin != nil {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key: "market-plugin-write-ai", Title: msgs.ExtMarketWritePluginWithAI(), Subtitle: msgs.ExtMarketWritePluginWithAIDesc(), Icon: icons.Sparkles,
					OnClick: func() {
						st.Market.CloseMenu()
						sig.SyncFromState()
						spec.OnCreatePlugin()
					},
				})
			}
			if spec.OnPickLocalPlugin != nil {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key: "market-plugin-upload-local", Title: msgs.ExtMarketUploadLocal(), Subtitle: msgs.ExtMarketUploadLocalDesc(), Icon: icons.FolderOpen,
					OnClick: func() {
						st.Market.CloseMenu()
						sig.SyncFromState()
						spec.OnPickLocalPlugin()
					},
				})
			}
		})
	})
}
