// panel_files_row.go 渲染虚拟化文件树列表、内联重命名输入行与单行节点（悬停动作/多源头/旋转箭头）。
package files

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo"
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

// fileListItem 是无指针的文件树列表值项：仅携带稳定路径键与展示元信息，
// 防止后台目录刷新替换 *state.FileTreeNode 指针时触发 ui.List 重建正在重命名或拖拽的行。
type fileListItem struct {
	Key    string
	Kind   flatFileRowKind
	Depth  int
	IsRoot bool
	Path   string
	Name   string
	IsDir  bool
	Text   string
}

func (a *view) buildFilesTreeList(tab *state.PanelTab, st *state.FilesPanelState, panelRev *ui.Signal[uint64]) {
	c := ui.Current()
	pal := theme.Reader()
	rowEls := map[string]ui.Element{}

	itemsMemo := ui.NewMemoFunc(func() []fileListItem {
		_ = panelRev.Get()
		curM := locales.In(c.Locale())
		rows, needLoad := collectFlatTreeRows(st, curM, false)
		if len(needLoad) > 0 {
			c.Post(func() {
				for _, dir := range needLoad {
					if dir.Open && !dir.Loaded && !dir.Loading {
						a.loadFileTreeDir(st, dir, nil)
					}
				}
			})
		}
		items := make([]fileListItem, 0, len(rows))
		for _, r := range rows {
			item := fileListItem{
				Key:    r.Key,
				Kind:   r.Kind,
				Depth:  r.Depth,
				IsRoot: r.IsRoot,
				Text:   r.Text,
			}
			if r.Node != nil {
				item.Path = r.Node.Path
				item.Name = r.Node.Name
				item.IsDir = r.Node.IsDir
			}
			items = append(items, item)
		}
		return items
	}, slices.Equal)
	rowsLive := func() []FlatFileRow {
		rows, _ := collectFlatTreeRows(st, locales.In(c.Locale()), false)
		return rows
	}

	scrollSt := kit.EnsureScroll(&st.TreeScroll)
	treeWrap := ui.Box().Key(fmt.Sprintf("files-tree-wrap-%d", tab.Id)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	)
	treeWrap.Children(func() {
		listEl := ui.List(itemsMemo, func(r fileListItem) string { return r.Key }, func(r fileListItem, _ ui.ListRow) {
			switch r.Kind {
			case flatFileLoading:
				ui.Text(r.Text).Style(
					s.FontSize(11.5), s.Padding(2, 8, 2, 26+14*float32(r.Depth)),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
				return
			case flatFileErr:
				ui.Text(r.Text).Style(
					s.FontSize(11.5), s.Padding(2, 8, 2, 26+14*float32(r.Depth)),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
				)
				return
			}
			nodePath := r.Path
			ui.DynamicOn(func() bool {
				_ = panelRev.Get()
				return st.RenamingPath == nodePath
			}, func(renaming bool) {
				if renaming {
					a.buildFileTreeInlineRenameRow(st, r)
					return
				}
				a.buildFileTreeNodeRow(st, rowsLive, rowEls, r, panelRev, pal)
			})
		})
		listEl.Key(fmt.Sprintf("files-tree-list-%d", tab.Id))
		listEl.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6, 6, 12, 6), s.Gap(1))
		listEl.TrackScroll(scrollSt).Scrollbars(false).Role(ui.RoleTree)
		st.TreeScrollTo = func(i int) { listEl.ScrollTo(i, s.Center) }
		ui.OnCleanup(func() {
			st.TreeScrollTo = nil
			cancelDragHoverTimer(st)
		})
		layout.AttachNativeListPhysics(fmt.Sprintf("files-tree-list-%d", tab.Id), treeWrap, listEl.Element, scrollSt, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		})
	})
}

func (a *view) buildFileTreeInlineRenameRow(st *state.FilesPanelState, r fileListItem) {
	draftSig := ui.NewSignal(st.RenameDraft)
	st.RenameFocusPending = false
	ui.Row().Key("ftree-rename-"+r.Path).Style(
		s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 8+14*float32(r.Depth)), s.Align(s.Center),
	).Children(func() {
		box, _ := form.TextField(form.TextFieldSpec{
			InputKey:  "ftree-rename-in",
			Value:     draftSig,
			Ref:       &st.RenameInput,
			Label:     func() string { return locales.FilesRenameLabel() },
			Height:    24,
			FontSize:  12.5,
			AutoFocus: true,
			OnChange:  func(v string) { st.RenameDraft = v },
			OnTextKey: func(k ui.TextKey) bool {
				if k.Mods == 0 && k.Key == ui.KeyEnter {
					st.RenameDraft = k.Text()
					a.commitFilesRename(st)
					return true
				}
				if k.Mods == 0 && k.Key == ui.KeyEscape {
					st.RenamingPath = ""
					st.RenameDraft = ""
					a.signals.Notify(kit.DomainPanel)
					return true
				}
				return false
			},
		})
		box.Style(s.Grow(1), s.MinWidth(0))
	})
}

func (a *view) buildFileTreeNodeRow(
	st *state.FilesPanelState,
	rowsFn func() []FlatFileRow,
	rowEls map[string]ui.Element,
	r fileListItem,
	panelRev *ui.Signal[uint64],
	pal ui.Reader[theme.Palette],
) {
	c := ui.Current()
	nodePath := r.Path
	multiRoot := len(st.Roots) > 1
	h := float32(26)
	if multiRoot && r.IsRoot {
		h = 28
	}
	hoveredSig := ui.NewSignal(false)
	var dragSuppressed bool

	isOpen := func() bool {
		_ = panelRev.Get()
		cur := findFileTreeNode(st.Roots, nodePath)
		return cur != nil && cur.Open
	}
	var expandedFn func() bool
	if r.IsDir {
		expandedFn = isOpen
	}

	row := action.RowSurface(primitive.ClickableBoxSpec{
		Key:      "ftree-" + nodePath,
		Role:     ui.RoleTreeItem,
		Label:    func() string { return r.Name },
		Tone:     primitive.ToneBare,
		Height:   h,
		Padding:  s.Padding(0, 6, 0, 8+14*float32(r.Depth)),
		Expanded: expandedFn,
		OnHover:  hoveredSig.Set,
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr {
				_ = panelRev.Get()
				cur := pal.Get()
				hov := hoveredSig.Get()
				selected := st.SelectedPath == nodePath || (st.SelectedPaths != nil && st.SelectedPaths[nodePath])
				dropTarget := len(st.DragSourcePaths) > 0 && st.DragHoverDir == nodePath
				bg := s.Transparent
				if dropTarget {
					bg = cur.Accent.Alpha(0.14)
				} else if selected {
					bg = cur.CardHover
				} else if multiRoot && r.IsRoot {
					bg = cur.Card.Alpha(0.75)
				} else if hov {
					bg = cur.CardHover.Alpha(0.65)
				}
				return s.Of(
					s.Radius(cur.RSM),
					s.Background(bg),
					s.FocusVisible(s.Background(cur.CardHover.Alpha(0.65))),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if dragSuppressed {
				dragSuppressed = false
				return
			}
			rows := rowsFn()
			idx := findFlatRowIndex(rows, nodePath)
			if idx < 0 {
				return
			}
			mods := c.Modifiers()
			a.selectFileTreeNode(st, rows, idx, mods)
			if mods&(ui.Cmd|ui.Ctrl|ui.Shift) == 0 {
				curNode := findFileTreeNode(st.Roots, nodePath)
				if r.IsDir && curNode != nil {
					curNode.Open = !curNode.Open
					if curNode.Open && !curNode.Loaded && !curNode.Loading {
						a.loadFileTreeDir(st, curNode, nil)
					}
				} else if !r.IsDir && a.host.OpenFilePreview != nil {
					a.host.OpenFilePreview(nodePath)
				}
			}
			a.signals.Notify(kit.DomainPanel)
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				if r.IsDir {
					anim.RotatingChevron(isOpen, 11, theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint }), 0, false).Style(
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.GroupHover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
						}),
					)
					ui.Icon(func() *ui.SVG {
						return icons.FileLookFor(r.Name, true, isOpen()).Icon
					}).Style(
						s.Width(13.5), s.Height(13.5), s.NoShrink(true),
						s.TextColor(func() s.Color {
							return icons.FileLookFor(r.Name, true, isOpen()).Color(pal.Get().DarkMix)
						}),
					)
				} else {
					ui.Box().Style(s.Width(11), s.NoShrink(true))
					look := icons.FileLookFor(r.Name, false, false)
					ui.Icon(look.Icon).Style(
						s.Width(13.5), s.Height(13.5), s.NoShrink(true),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return look.Color(cur.DarkMix) })),
					)
				}
				isDot := strings.HasPrefix(r.Name, ".")
				nameAttrs := []s.Attr{
					s.FontSize(12.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						if isDot {
							return cur.InkMuted
						}
						return cur.Ink
					})),
				}
				if multiRoot && r.IsRoot {
					nameAttrs = append(nameAttrs, s.FontWeight(theme.WeightSemibold))
				}
				ui.Text(r.Name).Style(nameAttrs...)

				if multiRoot && r.IsRoot {
					ui.Show(func() bool { return !hoveredSig.Get() }, func() {
						ui.Text(kit.ShortenHomePath(nodePath)).Style(
							s.FontSize(10.5), s.SingleLine(true), s.Shrink(1),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
						)
					})
				}
				ui.Show(hoveredSig, func() {
					kit.MiniActionButton("ft-cp-"+nodePath, icons.Copy, locales.SettingsModelsCopyPath, func() {
						c.WriteClipboard(nodePath)
						a.pushToast(ui.Toast{Title: locales.SettingsModelsCopiedPathToast(), Type: "success"})
					})
					kit.MiniActionButton("ft-rev-"+nodePath, icons.ExternalLink, locales.SettingsRevealInFinder, func() {
						mygo.Shell.ShowItemInFolder(nodePath)
					})
				})
			})
		},
	})

	rowEls[nodePath] = row
	ui.OnCleanup(func() {
		if cur, ok := rowEls[nodePath]; ok && cur == row {
			delete(rowEls, nodePath)
		}
	})

	focusIfPending := func() {
		if st.PendingFocusPath == nodePath {
			st.PendingFocusPath = ""
			st.FocusHandle = row
			if row.Valid() {
				row.Focus()
			}
		}
	}
	if st.PendingFocusPath == nodePath {
		c.Post(focusIfPending)
	}
	focusWatchFirst := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if focusWatchFirst {
			focusWatchFirst = false
			return
		}
		if st.PendingFocusPath == nodePath {
			c.Post(focusIfPending)
		}
	})

	a.bindFileTreeShortcuts(st, rowsFn, nodePath, r.IsDir, row)
	a.attachFileTreeContextMenu(st, nodePath, r.IsDir, r.IsRoot, row)
	a.bindFileTreeRowDrag(st, rowsFn, rowEls, nodePath, r.IsRoot, row, &dragSuppressed)
}
