// projects_dialogs.go 渲染项目目录管理、移除项目、新建多目录项目弹窗及路径缩短辅助。
package projects

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildProjectFoldersDialog 画管理项目多源目录弹窗：设为主目录、移除额外目录、添加源目录。
func (a *view) buildProjectFoldersDialog() {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	ui.DynamicOn(func() string {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Workspace.ProjectFoldersModal
	}, func(modalID string) {
		if modalID == "" {
			return
		}
		proj, _ := a.app.FindProject(modalID)
		if proj == nil {
			a.app.Workspace.ProjectFoldersModal = ""
			return
		}
		projID := proj.ID
		nameSig := ui.NewSignal(a.app.Workspace.ProjectEditName)
		closeDialog := func() {
			a.app.Workspace.ProjectFoldersModal = ""
			a.app.Workspace.ProjectEditName = ""
			a.app.Signals.Notify(kit.DomainOverlays)
		}

		kit.ModalDialog(kit.ModalDialogSpec{
			BackdropKey: "pfolders-backdrop",
			DialogKey:   "pfolders-dialog",
			Label:       locales.ProjectFoldersModalLabel,
			Width:       480,
			MinWidth:    320,
			EstHeight:   min(float32(420), float32(180+len(proj.Folders)*46)),
			OnClose:     closeDialog,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20, 12, 20), s.Gap(8)).Children(func() {
					ui.Text(func() string {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						if cur, _ := a.app.FindProject(projID); cur != nil {
							return locales.ProjectFoldersModalTitle(cur.Name)
						}
						return locales.ProjectFoldersModalTitle(proj.Name)
					}).Style(s.FontSize(14), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
					ui.Text(locales.ProjectFoldersModalDesc).
						Style(s.FontSize(12.5), s.LineHeight(1.5), s.TextColor(inkMuted))
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						// 同一条消息只说一次再交给两处，说两次只有一次能被认领。
						nameLabel := locales.ProjectEditNameLabel()
						box, _ := form.TextField(form.TextFieldSpec{
							InputKey:    "pedit-name-in",
							Value:       nameSig,
							Ref:         &a.app.Workspace.ProjectEditInput,
							Label:       func() string { return nameLabel },
							Placeholder: func() string { return nameLabel },
							Height:      30,
							FontSize:    13,
							OnChange:    func(v string) { a.app.Workspace.ProjectEditName = v },
							OnTextKey: func(k ui.TextKey) bool {
								if k.Mods == 0 && k.Key == ui.KeyEnter {
									a.renameProject(projID, a.app.Workspace.ProjectEditName)
									return true
								}
								return false
							},
						})
						box.Style(s.Grow(1), s.MinWidth(0))
						kit.DialogActionButton("pedit-save-name", locales.ProjectEditSave(), kit.DialogToneSecondary, false, func() {
							a.renameProject(projID, a.app.Workspace.ProjectEditName)
						})
					})
				})
				layout.NativeScroll("pfolders-scroll", nil, layout.NativeScrollOptions{
					MaxHeight: 240, TopInset: 4, BottomInset: func() float32 { return 4 },
				}, func() {
					ui.DynamicOn(func() string {
						_ = a.app.Signals.Watch(kit.DomainSidebar)
						cur, _ := a.app.FindProject(projID)
						if cur == nil {
							return ""
						}
						return cur.Path + "\x00" + strings.Join(cur.Folders, "\x00") + "\x00" + c.Locale()
					}, func(key string) {
						if key == "" {
							return
						}
						cur, _ := a.app.FindProject(projID)
						if cur == nil {
							return
						}
						primary, folders := cur.Path, append([]string(nil), cur.Folders...)
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, 20), s.Gap(6)).Children(func() {
							for i, dir := range folders {
								d := dir
								isPrimary := filepath.Clean(d) == filepath.Clean(primary)
								ui.Row().Key(fmt.Sprintf("pfolder-row-%d", i)).Style(
									s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.BorderWidth(1), s.Align(s.Center),
									theme.StyleOf(r, func(pal theme.Palette) s.Attr {
										return s.Of(s.Radius(pal.RBtn), s.Background(pal.Card), s.BorderColor(pal.LineSoft))
									}),
								).Children(func() {
									ui.Icon(icons.FolderOpen).Style(s.Width(14), s.Height(14), s.TextColor(inkMuted), s.NoShrink(true))
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Text(filepath.Base(d)).Style(s.FontSize(13), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true))
											if isPrimary {
												ui.Text(locales.ProjectFoldersPrimaryBadge()).Style(
													s.FontSize(11), s.FontWeight(theme.WeightMedium), s.Padding(1, 5), s.SingleLine(true),
													theme.StyleOf(r, func(pal theme.Palette) s.Attr {
														return s.Of(s.TextColor(pal.Accent), s.Radius(pal.RXS), s.Background(pal.AccentDim))
													}),
												)
											}
										})
										ui.Text(kit.ShortenHomePath(d)).Style(s.FontSize(11.5), s.TextColor(inkFaint), s.SingleLine(true))
									})
									if !isPrimary {
										action.Button(action.ButtonSpec{
											Key:     fmt.Sprintf("pfolder-pri-%d", i),
											Label:   func() string { return locales.ProjectFoldersSetPrimary() },
											Tone:    action.ToneGhost,
											Size:    action.SizeSM,
											OnClick: func() { a.setPrimaryFolder(projID, d) },
										})
									}
									if len(folders) > 1 {
										action.IconButton(action.IconSpec{
											Key:      fmt.Sprintf("pfolder-rm-%d", i),
											Icon:     icons.Close,
											Label:    func() string { return locales.ProjectFoldersRemoveLabel(filepath.Base(d)) },
											Tooltip:  func() string { return locales.ProjectFoldersRemoveTooltip() },
											Size:     24,
											IconSize: 12,
											Radius:   r.Peek().RSM,
											Tone:     action.IconToneDangerHover,
											OnClick:  func() { a.removeFolderFromProject(projID, d) },
										})
									}
								})
							}
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Padding(16, 20, 20, 20), s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.DialogActionButton("pfolders-add", locales.ProjectMenuAddFolder(), kit.DialogToneSecondary, false, func() {
						a.addFolderToProjectFromDialog(projID)
					})
					ui.Spacer()
					kit.DialogActionButton("pfolders-done", locales.CommonDone(), kit.DialogTonePrimary, false, func() {
						a.renameProject(projID, a.app.Workspace.ProjectEditName)
						closeDialog()
					})
				})
			},
		})
	})
}

// buildProjectRemoveDialog 画移除项目确认框（仅从 Plume 列表移除，不删本地磁盘文件）。
func (a *view) buildProjectRemoveDialog() {
	c := ui.Current()
	// 确认框标题/说明/按钮文案在浮层体内才显示，外层说出的文案无法被认领，语言并进键随切换重建。
	type removeDialogKey struct {
		st     *state.ProjectRemoveState
		locale string
	}
	ui.DynamicOn(func() removeDialogKey {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		if a.app.Workspace.ProjectRemoveConfirm == nil {
			return removeDialogKey{}
		}
		return removeDialogKey{st: a.app.Workspace.ProjectRemoveConfirm, locale: c.Locale()}
	}, func(k removeDialogKey) {
		st := k.st
		if st == nil {
			return
		}
		m := locales.In(k.locale)
		pid := st.ProjectID
		closeDialog := func() {
			a.app.Workspace.ProjectRemoveConfirm = nil
			a.app.Signals.Notify(kit.DomainOverlays)
		}
		kit.ConfirmDialog(kit.ConfirmDialogSpec{
			BackdropKey: "premove-backdrop", DialogKey: "premove-dialog",
			Label: m.ProjectRemoveDialogLabel(), Width: 400, EstHeight: 176,
			Title: m.ProjectRemoveDialogTitle(st.Name), Detail: m.ProjectRemoveDialogDetail(),
			CancelKey: "premove-cancel", ConfirmKey: "premove-confirm",
			ConfirmLabel: m.CommonRemove(), ConfirmTone: kit.DialogToneDanger,
			OnCancel: closeDialog,
			OnConfirm: func() {
				closeDialog()
				a.removeProject(pid)
			},
		})
	})
}

// buildProjectCreateDialog 画对齐旧 Plume ProjectDialog.tsx（新建模式）的 520px 对话框。
func (a *view) buildProjectCreateDialog() {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	reducedFn := func() bool { return a.app.ReduceMotion() || r.Get().Reduced }

	ui.DynamicOn(func() *state.ProjectCreateState {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Workspace.ProjectCreate
	}, func(st *state.ProjectCreateState) {
		if st == nil {
			return
		}
		winH := c.Size().Peek().Height
		nameSig := ui.NewSignal(st.Name)
		closeDialog := func() {
			a.app.Workspace.ProjectCreate = nil
			a.app.Signals.Notify(kit.DomainOverlays)
		}

		kit.ModalDialog(kit.ModalDialogSpec{
			BackdropKey: "pcreate-backdrop",
			DialogKey:   "pcreate-dialog",
			Label:       locales.ProjectCreateTitle,
			Width:       520,
			EstHeight:   float32(300 + len(st.Folders)*44),
			OnClose:     closeDialog,
			Body: func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 20, 0, 20)).Children(func() {
					ui.Text(locales.ProjectCreateTitle).
						Style(s.FontSize(14), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				})
				layout.NativeScroll("pcreate-scroll", nil, layout.NativeScrollOptions{
					MaxHeight: min(float32(420), max(float32(220), winH*0.5)),
					TopInset:  4, BottomInset: func() float32 { return 4 },
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20, 4, 20)).Children(func() {
						namePlaceholder := locales.ProjectCreateNamePlaceholder()
						form.TextField(form.TextFieldSpec{
							BoxKey:      "pcreate-name-field",
							InputKey:    "pcreate-name",
							Value:       nameSig,
							Ref:         &st.NameInput,
							PrefixIcon:  icons.Folder,
							Label:       func() string { return namePlaceholder },
							Placeholder: func() string { return namePlaceholder },
							Height:      34,
							FontSize:    14,
							PadX:        16,
							CardBg:      true,
							AutoFocus:   true,
							OnChange:    func(v string) { st.Name = v },
							OnTextKey: func(k ui.TextKey) bool {
								if k.Mods == 0 && k.Key == ui.KeyEnter {
									a.submitProjectCreate()
									return true
								}
								if k.Mods == 0 && k.Key == ui.KeyEscape {
									closeDialog()
									return true
								}
								return false
							},
						})

						ui.DynamicOn(func() string {
							_ = a.app.Signals.Watch(kit.DomainOverlays)
							return strings.Join(st.Folders, "\x00") + "\x00" + c.Locale()
						}, func(_ string) {
							ui.Row().Style(s.Width(s.Fill), s.Padding(20, 0, 8, 0), s.Align(s.Center)).Children(func() {
								ui.Text(locales.ProjectCreateSourceFolders()).Style(s.FontSize(14), s.TextColor(ink), s.SingleLine(true))
								ui.Spacer()
								if len(st.Folders) > 0 {
									ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
										ui.Icon(icons.Monitor).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true))
										ui.Text(locales.ProjectCreateThisComputer()).Style(s.FontSize(13), s.TextColor(inkFaint), s.SingleLine(true))
									})
								}
							})

							ui.Column().Key("pcreate-folders").Style(
								s.Width(s.Fill), s.Radius(16), s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Card })), s.Overflow(s.Clip),
							).Children(func() {
								if len(st.Folders) == 0 {
									ui.Column().Style(s.Width(s.Fill), s.Padding(28, 16), s.Gap(12), s.Align(s.Center)).Children(func() {
										ui.Text(locales.ProjectCreateAddFolderTitle()).Style(s.FontSize(14), s.TextColor(inkMuted), s.SingleLine(true))
										action.Button(action.ButtonSpec{
											Key:      "pcreate-add-first",
											Label:    func() string { return locales.CommonAdd() },
											Icon:     icons.FolderPlus,
											IconSize: 14,
											Tone:     action.ToneSecondary,
											Size:     action.SizeXL,
											OnClick:  a.pickProjectCreateFolder,
										})
									})
									return
								}
								for index, folder := range st.Folders {
									a.buildProjectCreateFolderRow(r, st, index, folder, reducedFn)
								}
								primitive.ClickableBox(primitive.ClickableBoxSpec{
									Key:       "pcreate-add-folder",
									Label:     locales.ProjectCreateAddFolderButton,
									Tone:      primitive.ToneSubtle,
									Radius:    primitive.RadiusNone,
									FillWidth: true,
									Height:    44,
									Padding:   s.Padding(0, 16),
									Align:     s.Center,
									OnClick:   a.pickProjectCreateFolder,
									Children: func(_ primitive.InteractiveState) {
										ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
											ui.Icon(icons.FolderPlus).Style(s.Width(15), s.Height(15), s.NoShrink(true))
											ui.Text(locales.ProjectCreateAddFolderButton()).Style(s.FontSize(14), s.SingleLine(true))
										})
									},
								})
							})
						})
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Padding(20), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					action.Button(action.ButtonSpec{
						Key:     "pcreate-cancel",
						Label:   locales.CommonCancel,
						Tone:    action.ToneSecondary,
						Size:    action.SizeXL,
						OnClick: closeDialog,
					})
					action.Button(action.ButtonSpec{
						Key:   "pcreate-submit",
						Label: locales.ProjectCreateTitle,
						Tone:  action.TonePrimary,
						Size:  action.SizeXL,
						Disabled: func() bool {
							_ = a.app.Signals.Watch(kit.DomainOverlays)
							return len(st.Folders) == 0
						},
						OnClick: a.submitProjectCreate,
					})
				})
			},
		})
	})
}

func (a *view) buildProjectCreateFolderRow(r ui.Reader[theme.Palette], st *state.ProjectCreateState, index int, folder string, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	name := filepath.Base(folder)
	rowHovered := ui.NewSignal(false)
	row := ui.Row().Key("pcreate-folder-"+folder).Style(
		s.Width(s.Fill), s.Height(44), s.Padding(0, 16), s.Gap(10), s.Align(s.Center),
	).Tooltip(folder)
	row.OnHover(func(in bool) { rowHovered.Set(in) })
	row.Children(func() {
		ui.Icon(icons.Folder).Style(s.Width(15), s.Height(15), s.TextColor(inkMuted), s.NoShrink(true))
		ui.Text(name).Style(s.FontSize(14), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if index == 0 {
			ui.Text(locales.ProjectCreatePrimaryBadge()).Style(
				s.FontSize(12), s.TextColor(inkFaint), s.SingleLine(true), s.Padding(0, 6), s.NoShrink(true),
			).Tooltip(locales.ProjectCreatePrimaryTooltip())
		} else {
			alpha := anim.AnimateToOrJump(func() float32 {
				if rowHovered.Get() {
					return 1
				}
				return 0
			}, anim.HoverFadeAnimation(), reducedFn)
			reveal := ui.Box().Key("pcreate-make-main-wrap-"+folder).Style(
				s.NoShrink(true), ui.LiveOpacity(alpha),
			).IgnoreInput(func() bool { return !rowHovered.Get() })
			reveal.Children(func() {
				action.Button(action.ButtonSpec{
					Key:     "pcreate-make-main-" + folder,
					Label:   func() string { return locales.ProjectCreateSetPrimary() },
					Tooltip: func() string { return locales.ProjectCreateSetPrimaryTooltip(name) },
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() {
						rest := slices.DeleteFunc(slices.Clone(st.Folders), func(entry string) bool { return entry == folder })
						st.Folders = append([]string{folder}, rest...)
						a.app.Signals.Notify(kit.DomainOverlays)
					},
				})
			})
		}
		kit.SidebarSmallIconButton(
			"pcreate-remove-"+folder,
			func() string { return locales.ProjectCreateRemoveFolderLabel(name) },
			locales.ProjectCreateRemoveFolderTooltip,
			icons.Close,
			false,
			func() {
				st.Folders = slices.DeleteFunc(slices.Clone(st.Folders), func(entry string) bool { return entry == folder })
				a.app.Signals.Notify(kit.DomainOverlays)
			},
			nil,
		)
	})
}
