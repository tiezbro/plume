// projects_popovers.go 渲染工作区项目选择器、Git 分支切换菜单与侧栏项目右键操作菜单。
package projects

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func filterProjects(projects []project.Project, needle string) []project.Project {
	if needle == "" {
		return projects
	}
	var listed []project.Project
	for _, entry := range projects {
		matched := strings.Contains(strings.ToLower(entry.Name), needle) || strings.Contains(strings.ToLower(entry.Path), needle)
		if !matched {
			for _, f := range entry.Folders {
				if strings.Contains(strings.ToLower(f), needle) {
					matched = true
					break
				}
			}
		}
		if matched {
			listed = append(listed, entry)
		}
	}
	return listed
}

func filterBranchNames(names []string, needle string) []string {
	if needle == "" {
		return names
	}
	var out []string
	for _, name := range names {
		if strings.Contains(strings.ToLower(name), needle) {
			out = append(out, name)
		}
	}
	return out
}

// buildProjectPickerPopover 画输入框上方点击项目签弹出的项目选择列表（对齐旧 Plume ProjectPicker）。
func (a *view) buildProjectPickerPopover(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	c := ui.Current()
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Workspace.ProjectPickerOpen
	}, func() {
		querySig := ui.NewSignal(a.app.Workspace.ProjectPickerQuery)
		ui.Watch(querySig.Get, func(v, _ string) { a.app.Workspace.ProjectPickerQuery = v })
		scrollSt := kit.EnsureScroll(&a.app.Workspace.ProjectPickerScroll)

		anchorHandle := win.AnchorButtonHandle(func(cp *state.ChatPane) ui.Element { return cp.ProjectPickerHandle }, a.app.Workspace.ProjectPickerHandle)
		placement := overlay.PlacementTop
		if anchorHandle != (ui.Element{}) {
			if b := anchorHandle.Bounds(); b.H > 0 && b.Y < 160 {
				placement = overlay.PlacementBottom
			}
		}

		closePicker := func() { a.closeProjectPickerFor(win) }
		overlay.Popover(overlay.PopoverSpec{
			Key:          "project-picker-popover",
			Anchor:       anchorHandle,
			Column:       win.AnchorPaneHandle(),
			Placement:    placement,
			Align:        overlay.AlignStart,
			Width:        overlay.PopoverWidthWide,
			MaxHeight:    overlay.PopoverMaxHeight,
			Role:         ui.RoleMenu,
			Label:        locales.ProjectPickerLabel,
			ScrollState:  scrollSt,
			HandleEscape: true,
			OnClose:      closePicker,
			OnCard: func(card ui.Element) {
				card.OverlayShortcut(0, ui.KeyEscape, func() {
					if querySig.Peek() != "" {
						querySig.Set("")
						scrollSt.ScrollTo(0, 0)
					} else {
						closePicker()
					}
				})
			},
			Header: func() {
				kit.BuildPopoverSearchBar("ppick-search", querySig, &a.app.Workspace.ProjectSearchHandle, locales.ProjectPickerSearchPlaceholder, closePicker)
			},
			Body: func(_ ui.Element) {
				type pickerBodyKey struct {
					sidebarVer uint64
					curID      string
					needle     string
					locale     string
				}
				ui.DynamicOn(func() pickerBodyKey {
					sv := a.app.Signals.Watch(kit.DomainSidebar)
					curID := ""
					if curProj := a.app.ProjectForSession(win.AnchorSessionID()); curProj != nil {
						curID = curProj.ID
					}
					return pickerBodyKey{
						sidebarVer: sv, curID: curID,
						needle: strings.ToLower(strings.TrimSpace(querySig.Get())),
						locale: c.Locale(),
					}
				}, func(k pickerBodyKey) {
					curM := locales.In(k.locale)
					listed := filterProjects(a.app.Projects, k.needle)
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						if len(listed) == 0 {
							emptyText := curM.ProjectPickerEmpty()
							if len(a.app.Projects) > 0 && k.needle != "" {
								emptyText = curM.ProjectPickerNoMatch()
							}
							overlay.MenuEmpty(emptyText)
							return
						}
						for _, item := range listed {
							proj := item
							overlay.MenuItem(overlay.MenuItemSpec{
								Key:           "ppick-" + proj.ID,
								Icon:          icons.Folder,
								IconSize:      13,
								IconSlotWidth: -1,
								Title:         proj.Name,
								Subtitle:      kit.ShortenHomePath(proj.Path),
								TitleWeight:   theme.WeightRegular,
								Tooltip:       proj.Path,
								Selected:      func() bool { return proj.ID == k.curID },
								TrailingSize:  13,
								OnClick:       func() { a.selectWorkspaceProjectFromPickerFor(win, proj.ID) },
							})
						}
					})
				})
			},
			Footer: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(overlay.PopoverMenuInset), s.Gap(2)).Children(func() {
					sidebarsess.SessionMenuItem("ppick-add", icons.Plus, locales.SidebarNewProject(), false, func() {
						closePicker()
						a.addProjectFromDialog()
					})
					ui.Show(func() bool {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						return a.app.ProjectForSession(win.AnchorSessionID()) != nil
					}, func() {
						sidebarsess.SessionMenuItem("ppick-none", icons.Close, locales.WorkspaceNoProject(), false, func() {
							a.selectWorkspaceProjectFromPickerFor(win, "")
						})
					})
				})
			},
		})
	})
}

// buildBranchMenuPopover 画点击 Git 分支签弹出的分支切换菜单（对齐旧 Plume BranchMenu）。
func (a *view) buildBranchMenuPopover(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	c := ui.Current()
	r := theme.Reader()
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		if !a.app.Workspace.BranchMenuOpen {
			return false
		}
		cwd := a.app.SessionCWD(win.AnchorSessionID())
		gitSt := a.gitStatusForCWD(cwd)
		return cwd != "" && gitSt != nil && gitSt.IsRepo
	}, func() {
		cwd := a.app.SessionCWD(win.AnchorSessionID())
		querySig := ui.NewSignal(a.app.Workspace.BranchMenuQuery)
		ui.Watch(querySig.Get, func(v, _ string) { a.app.Workspace.BranchMenuQuery = v })
		scrollSt := kit.EnsureScroll(&a.app.Workspace.BranchMenuScroll)
		closeBranch := func() { a.closeBranchMenuFor(win) }

		overlay.Popover(overlay.PopoverSpec{
			Key:          "branch-menu-popover",
			Column:       win.AnchorPaneHandle(),
			Anchor:       win.AnchorButtonHandle(func(cp *state.ChatPane) ui.Element { return cp.BranchChipHandle }, a.app.Workspace.BranchChipHandle),
			Placement:    overlay.PlacementTop,
			Align:        overlay.AlignStart,
			Width:        overlay.PopoverWidthWide,
			MaxHeight:    overlay.PopoverMaxHeight,
			Role:         ui.RoleMenu,
			Label:        locales.BranchMenuLabel,
			ScrollState:  scrollSt,
			HandleEscape: true,
			OnClose:      closeBranch,
			OnCard: func(card ui.Element) {
				card.OverlayShortcut(0, ui.KeyEscape, func() {
					if querySig.Peek() != "" {
						querySig.Set("")
						scrollSt.ScrollTo(0, 0)
					} else {
						closeBranch()
					}
				})
			},
			Header: func() {
				kit.BuildPopoverSearchBar("branch-search", querySig, &a.app.Workspace.BranchSearchHandle, locales.BranchMenuSearchPlaceholder, closeBranch)
			},
			Body: func(_ ui.Element) {
				type branchBodyKey struct {
					hasList  bool
					cur      string
					ahead    int
					behind   int
					rawQuery string
					localKey string
					remKey   string
					locale   string
				}
				ui.DynamicOn(func() branchBodyKey {
					_ = a.app.Signals.Watch(kit.DomainOverlays)
					gitSt := a.gitStatusForCWD(cwd)
					cur, ahead, behind := "", 0, 0
					if gitSt != nil {
						cur, ahead, behind = gitSt.Branch, gitSt.Ahead, gitSt.Behind
					}
					list, hasList := a.branchesForCWD(cwd)
					return branchBodyKey{
						hasList: hasList, cur: cur, ahead: ahead, behind: behind,
						rawQuery: strings.TrimSpace(querySig.Get()),
						localKey: strings.Join(list.Local, "\x00"),
						remKey:   strings.Join(list.Remote, "\x00"),
						locale:   c.Locale(),
					}
				}, func(k branchBodyKey) {
					curM := locales.In(k.locale)
					list, _ := a.branchesForCWD(cwd)
					needle := strings.ToLower(k.rawQuery)
					local := filterBranchNames(list.Local, needle)
					remote := filterBranchNames(list.Remote, needle)

					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						if !k.hasList {
							skelStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RXS), s.Background(cur.CardHover)) })
							for i := range 5 {
								barW := float32(140 - i*16)
								ui.Row().Key(fmt.Sprintf("branch-skel-%d", i)).Style(
									s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(8), s.Align(s.Center),
								).Children(func() {
									ui.Box().Style(s.Width(13), s.Height(13), skelStyle)
									ui.Box().Style(s.Width(barW), s.Height(11), skelStyle)
								})
							}
							return
						}
						exactMatch := k.rawQuery != "" && (slices.Contains(list.Local, k.rawQuery) || slices.Contains(list.Remote, k.rawQuery))
						canCreate := k.rawQuery != "" && !exactMatch && gitutil.IsValidBranchName(k.rawQuery)

						if len(local) == 0 && len(remote) == 0 && !canCreate {
							emptyText := curM.BranchMenuNoMatch()
							if len(list.Local) == 0 && len(list.Remote) == 0 {
								emptyText = curM.BranchMenuNotGitRepo()
							}
							overlay.MenuEmpty(emptyText)
							return
						}
						if canCreate {
							targetNew := k.rawQuery
							overlay.MenuItem(overlay.MenuItemSpec{
								Key: "branch-create-" + targetNew, Icon: icons.Plus, IconSize: 13, IconSlotWidth: -1,
								Title: curM.BranchMenuCreateAndSwitch(targetNew), TitleSize: 13, Tooltip: targetNew,
								OnClick: func() {
									closeBranch()
									a.createAndSwitchGitBranch(cwd, targetNew)
								},
							})
							if len(local) > 0 || len(remote) > 0 {
								overlay.MenuSeparator()
							}
						}
						renderBranchRow := func(prefix, name string, isCurrent bool) {
							target, title := name, name
							if isCurrent {
								var syncParts []string
								if k.ahead > 0 {
									syncParts = append(syncParts, fmt.Sprintf("↑%d", k.ahead))
								}
								if k.behind > 0 {
									syncParts = append(syncParts, fmt.Sprintf("↓%d", k.behind))
								}
								if len(syncParts) > 0 {
									title += "  " + strings.Join(syncParts, " ")
								}
							}
							overlay.MenuItem(overlay.MenuItemSpec{
								Key:           prefix + name,
								Icon:          icons.GitBranch,
								IconSize:      13,
								IconSlotWidth: -1,
								Title:         title,
								TitleSize:     13,
								Monospace:     true,
								Tooltip:       name,
								Selected:      func() bool { return isCurrent },
								TrailingSize:  13,
								OnClick: func() {
									closeBranch()
									if !isCurrent {
										a.switchGitBranch(cwd, target)
									}
								},
							})
						}
						for _, name := range local {
							renderBranchRow("branch-local-", name, name == k.cur)
						}
						if len(remote) > 0 {
							overlay.MenuSection("", curM.BranchMenuRemoteSection(), 6)
							for _, name := range remote {
								renderBranchRow("branch-remote-", name, false)
							}
						}
					})
				})
			},
		})
	})
}

// buildProjectMenu 画侧栏项目行的操作菜单。
func (a *view) buildProjectMenu() {
	ui.DynamicOn(func() *state.ProjectMenuState {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainSidebar)
		return a.app.Workspace.ProjectMenu
	}, func(menu *state.ProjectMenuState) {
		if menu == nil {
			return
		}
		proj, _ := a.app.FindProject(menu.ProjectID)
		if proj == nil {
			a.app.Workspace.ProjectMenu = nil
			return
		}
		projCopy := *proj
		closeMenu := func() {
			a.app.Workspace.ProjectMenu = nil
			a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		}
		spec := overlay.PopoverSpec{
			Key:       "project-menu-" + projCopy.ID,
			Placement: overlay.PlacementRight,
			Align:     overlay.AlignStart,
			Width:     overlay.PopoverWidthCompact,
			Role:      ui.RoleMenu,
			Label:     locales.SidebarProjectActions,
			OnClose:   closeMenu,
		}
		if menu.FromPoint {
			spec.FromPoint, spec.Point, spec.Placement = true, menu.Point, overlay.PlacementBottom
		} else {
			spec.Anchor = a.app.Workspace.ProjectMenuAnchorHandle
		}
		spec.Body = func(_ ui.Element) {
			sidebarsess.SessionMenuItem("pmenu-new", icons.SquarePen, locales.ProjectMenuNewSession(), false, func() {
				closeMenu()
				a.newChatInProject(projCopy.ID)
			})
			sidebarsess.SessionMenuItem("pmenu-files", icons.FileCode, locales.ProjectMenuOpenFiles(), false, func() {
				closeMenu()
				a.app.SelectDraftProject(projCopy.ID)
				if a.host.OpenFilesPanelFor != nil {
					a.host.OpenFilesPanelFor(projCopy.Path, projCopy.ExtraFolders())
				}
			})
			sidebarsess.SessionMenuItem("pmenu-git", icons.GitBranch, locales.ProjectMenuOpenGit(), false, func() {
				closeMenu()
				if a.host.OpenGitPanel != nil {
					a.host.OpenGitPanel(projCopy.Path)
				}
			})
			overlay.MenuSeparator()
			sidebarsess.SessionMenuItem("pmenu-add-folder", icons.FolderPlus, locales.ProjectMenuAddFolder(), false, func() {
				closeMenu()
				a.addFolderToProjectFromDialog(projCopy.ID)
			})
			sidebarsess.SessionMenuItem("pmenu-folders", icons.Pencil, locales.ProjectMenuEdit(), false, func() {
				a.app.Workspace.ProjectMenu = nil
				a.app.Workspace.ProjectFoldersModal = projCopy.ID
				a.app.Workspace.ProjectEditName = projCopy.Name
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
			})
			sidebarsess.SessionMenuItem("pmenu-reveal", icons.ExternalLink, locales.SettingsRevealInFinder(), false, func() {
				closeMenu()
				mygo.Shell.ShowItemInFolder(projCopy.Path)
			})
			overlay.MenuSeparator()
			unarchivedCount := 0
			for _, sum := range a.app.Sessions {
				if !sum.Archived && sum.ProjectID == projCopy.ID {
					unarchivedCount++
				}
			}
			// 只说出最终选用的那条文案，被覆盖掉的那条无法被认领，会触发整窗重建。
			var archiveAllLabel string
			if unarchivedCount > 0 {
				archiveAllLabel = locales.ProjectMenuArchiveCount(unarchivedCount)
			} else {
				archiveAllLabel = locales.ProjectMenuArchiveAll()
			}
			sidebarsess.SessionMenuItem("pmenu-archive-all", icons.Archive, archiveAllLabel, false, func() {
				closeMenu()
				a.archiveProjectSessions(projCopy.ID)
			})
			sidebarsess.SessionMenuItem("pmenu-remove", icons.Trash2, locales.ProjectMenuRemove(), true, func() {
				a.app.Workspace.ProjectMenu = nil
				a.app.Workspace.ProjectRemoveConfirm = &state.ProjectRemoveState{ProjectID: projCopy.ID, Name: projCopy.Name, Path: projCopy.Path}
				a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
			})
		}
		overlay.Popover(spec)
	})
}
