// panel_files_row.go 基于 MyGo 原生 ui.TreeBase 渲染虚拟化文件树列表、共享树模型适配器、内联重命名输入行与单行节点。
package files

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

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

// fileTreeItem 是无指针的文件树值项：仅携带稳定路径键与展示元信息，
// 配合 ui.TreeBase 按值比对，防止后台目录刷新替换 *FileTreeNode 指针时触发行重建销毁活跃重命名输入框或拖拽状态。
type fileTreeItem struct {
	Key    string
	Kind   flatFileRowKind
	IsRoot bool
	Path   string
	Name   string
	IsDir  bool
	Text   string
}

type fileTreeModel struct {
	roots      func() []fileTreeItem
	children   func(fileTreeItem) []fileTreeItem
	expanded   *ui.Set[string]
	setDirOpen func(node *FileTreeNode, open bool)
}

func fileTreeNodeToItem(n *FileTreeNode, isRoot bool) fileTreeItem {
	return fileTreeItem{
		Key:    "node:" + n.Path,
		Kind:   FlatFileNode,
		IsRoot: isRoot,
		Path:   n.Path,
		Name:   n.Name,
		IsDir:  n.IsDir,
	}
}

func collectOpenTreeKeys(roots []*FileTreeNode) []string {
	var out []string
	var walk func(nodes []*FileTreeNode)
	walk = func(nodes []*FileTreeNode) {
		for _, n := range nodes {
			if n.IsDir && n.Open {
				out = append(out, "node:"+n.Path)
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(roots)
	return out
}

func sameKeySet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	seen := make(map[string]struct{}, len(a))
	for _, k := range a {
		seen[k] = struct{}{}
	}
	for _, k := range b {
		if _, ok := seen[k]; !ok {
			return false
		}
	}
	return true
}

// bindFileTreeModel 将 TabState.Roots 适配为 ui.TreeBase 所需的无指针根节点、子节点读取器与双向同步展开集合。
func (a *view) bindFileTreeModel(
	c *ui.Context,
	st *TabState,
	panelRev *ui.Signal[uint64],
	flattenSingleRoot bool,
) fileTreeModel {
	expanded := ui.NewSet(collectOpenTreeKeys(st.Roots)...)
	syncingExpanded := false

	// 模型 -> ui.Set：响应后台刷新、拖悬展开、预览祖先预展开等外部 n.Open 变更。
	firstRevWatch := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if firstRevWatch {
			firstRevWatch = false
			return
		}
		want := collectOpenTreeKeys(st.Roots)
		if sameKeySet(want, expanded.PeekKeys()) {
			return
		}
		syncingExpanded = true
		expanded.Replace(want...)
		syncingExpanded = false
	})

	// ui.Set -> 模型：响应 ui.TreeBase 键盘左右键、Option 递归展开或无障碍操作对展开集合的变更。
	firstExpWatch := true
	ui.WatchFunc(expanded.Keys, func(keys, _ []string) {
		if firstExpWatch {
			firstExpWatch = false
			return
		}
		if syncingExpanded {
			return
		}
		openMap := make(map[string]bool, len(keys))
		for _, k := range keys {
			openMap[k] = true
		}
		changed := false
		var apply func(nodes []*FileTreeNode)
		apply = func(nodes []*FileTreeNode) {
			for _, n := range nodes {
				if n.IsDir {
					want := openMap["node:"+n.Path]
					if n.Open != want {
						n.Open = want
						changed = true
						if want && !n.Loaded && !n.Loading {
							a.loadFileTreeDir(st, n, nil)
						}
					}
				}
				if len(n.Children) > 0 {
					apply(n.Children)
				}
			}
		}
		apply(st.Roots)
		if changed {
			a.notifyPanel()
		}
	}, sameKeySet)

	scheduleLoad := func(dir *FileTreeNode) {
		c.Post(func() {
			if (dir.Open || expanded.PeekHas("node:"+dir.Path)) && !dir.Loaded && !dir.Loading {
				a.loadFileTreeDir(st, dir, nil)
			}
		})
	}

	var curM locales.Messages
	rootsFn := func() []fileTreeItem {
		_ = panelRev.Get()
		curM = locales.In(c.Locale())
		if len(st.Roots) == 0 {
			return nil
		}
		if flattenSingleRoot && len(st.Roots) == 1 {
			root := st.Roots[0]
			if !root.Loaded && !root.Loading {
				scheduleLoad(root)
			}
			if root.Loading && len(root.Children) == 0 {
				return []fileTreeItem{{Key: "load:" + root.Path, Kind: flatFileLoading, Text: curM.CommonLoading()}}
			}
			if root.LoadErr != "" {
				return []fileTreeItem{{Key: "err:" + root.Path, Kind: flatFileErr, Text: root.LoadErr}}
			}
			out := make([]fileTreeItem, 0, len(root.Children))
			for _, ch := range root.Children {
				out = append(out, fileTreeNodeToItem(ch, false))
			}
			return out
		}
		out := make([]fileTreeItem, 0, len(st.Roots))
		for _, root := range st.Roots {
			out = append(out, fileTreeNodeToItem(root, true))
		}
		return out
	}

	childrenFn := func(it fileTreeItem) []fileTreeItem {
		if it.Kind != FlatFileNode || !it.IsDir {
			return nil
		}
		n := findFileTreeNode(st.Roots, it.Path)
		if n == nil {
			return []fileTreeItem{}
		}
		isOpen := expanded.PeekHas(it.Key)
		if isOpen {
			if !n.Loaded && !n.Loading {
				scheduleLoad(n)
			}
			if n.Loading && len(n.Children) == 0 {
				return []fileTreeItem{{Key: "load:" + n.Path, Kind: flatFileLoading, Text: curM.CommonLoading()}}
			}
			if n.LoadErr != "" {
				return []fileTreeItem{{Key: "err:" + n.Path, Kind: flatFileErr, Text: n.LoadErr}}
			}
		} else if !n.Loaded {
			// 未展开且未加载的目录返回非 nil 空切片，保持 TreeBase 可展开语义且不触发多余磁盘读取。
			return []fileTreeItem{}
		}
		out := make([]fileTreeItem, 0, len(n.Children))
		for _, ch := range n.Children {
			out = append(out, fileTreeNodeToItem(ch, false))
		}
		return out
	}

	setDirOpen := func(node *FileTreeNode, open bool) {
		if node == nil || !node.IsDir {
			return
		}
		node.Open = open
		if open && !node.Loaded && !node.Loading {
			a.loadFileTreeDir(st, node, nil)
		}
		syncingExpanded = true
		expanded.Set("node:"+node.Path, open)
		syncingExpanded = false
	}

	return fileTreeModel{
		roots:      rootsFn,
		children:   childrenFn,
		expanded:   expanded,
		setDirOpen: setDirOpen,
	}
}

func (a *view) buildFilesTreeList(tabID int, st *TabState, panelRev *ui.Signal[uint64]) {
	c := ui.Current()
	pal := theme.Reader()
	rowEls := map[string]ui.Element{}
	model := a.bindFileTreeModel(c, st, panelRev, false)

	initialSel := ""
	if st.SelectedPath != "" {
		initialSel = "node:" + st.SelectedPath
	}
	selSig := ui.NewSignal(initialSel)
	syncingSel := false

	// 外部选中变化（点击/多选/改名）同步至 TreeBase 选中游标。
	firstSelRevWatch := true
	ui.Watch(panelRev.Get, func(_, _ uint64) {
		if firstSelRevWatch {
			firstSelRevWatch = false
			return
		}
		want := ""
		if st.SelectedPath != "" {
			want = "node:" + st.SelectedPath
		}
		if selSig.Peek() == want {
			return
		}
		syncingSel = true
		selSig.Set(want)
		syncingSel = false
	})

	// TreeBase 键盘漫游（上下左右/Home/End/首字母跳转）同步回 TabState 选中态。
	firstSelWatch := true
	ui.Watch(selSig.Get, func(nextKey, _ string) {
		if firstSelWatch {
			firstSelWatch = false
			return
		}
		if syncingSel || st.RenamingPath != "" {
			return
		}
		nodePath, ok := strings.CutPrefix(nextKey, "node:")
		if !ok || nodePath == "" || st.SelectedPath == nodePath {
			return
		}
		if st.SelectedPaths == nil {
			st.SelectedPaths = map[string]bool{}
		}
		clear(st.SelectedPaths)
		st.SelectedPaths[nodePath] = true
		st.SelectedPath = nodePath
		st.AnchorPath = nodePath
		a.notifyPanel()
	})

	rowsLive := func() []FlatFileRow {
		rows, _ := collectFlatTreeRows(st, locales.In(c.Locale()), false)
		return rows
	}

	scrollSt := kit.EnsureScroll(&st.TreeScroll)
	treeWrap := ui.Box().Key(fmt.Sprintf("files-tree-wrap-%d", tabID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
	)
	a.bindFileTreeShortcuts(st, treeWrap)

	var treeEl *ui.TreeElement[fileTreeItem, string]
	treeWrap.Children(func() {
		treeEl = ui.TreeBase(
			model.roots,
			func(it fileTreeItem) string { return it.Key },
			model.children,
			func(it fileTreeItem, r ui.TreeRow) {
				depth := r.Depth()
				switch it.Kind {
				case flatFileLoading:
					ui.Text(it.Text).Style(
						s.FontSize(11.5), s.Padding(2, 8, 2, 26+14*float32(depth)),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
					return
				case flatFileErr:
					ui.Text(it.Text).Style(
						s.FontSize(11.5), s.Padding(2, 8, 2, 26+14*float32(depth)),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
					return
				}
				nodePath := it.Path
				ui.DynamicOn(func() bool {
					_ = panelRev.Get()
					return st.RenamingPath == nodePath
				}, func(renaming bool) {
					if renaming {
						a.buildFileTreeInlineRenameRow(st, it, depth)
						return
					}
					focusTree := func() {
						if treeEl != nil && treeEl.Valid() {
							treeEl.Focus()
						}
					}
					a.buildFileTreeNodeRow(st, rowsLive, rowEls, it, r, selSig, model.setDirOpen, focusTree, panelRev, pal)
				})
			},
		)
		treeEl.Expanded(model.expanded).
			Select(selSig).
			RowLabel(func(it fileTreeItem) string { return it.Name }).
			OnActivate(func(it fileTreeItem) {
				if st.RenamingPath != "" || it.Kind != FlatFileNode {
					return
				}
				if it.IsDir {
					if curNode := findFileTreeNode(st.Roots, it.Path); curNode != nil {
						model.setDirOpen(curNode, !curNode.Open)
						a.notifyPanel()
					}
					return
				}
				if a.host.OpenFilePreview != nil {
					a.host.OpenFilePreview(it.Path)
				}
			})
		treeEl.Key(fmt.Sprintf("files-tree-list-%d", tabID))
		treeEl.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(6, 6, 12, 6), s.Gap(1))
		treeEl.TrackScroll(scrollSt).Scrollbars(false)
		ui.OnCleanup(func() {
			cancelDragHoverTimer(st)
		})
		layout.AttachNativeListPhysics(fmt.Sprintf("files-tree-list-%d", tabID), treeWrap, treeEl.Element, scrollSt, layout.NativeScrollOptions{
			TopInset:    4,
			BottomInset: func() float32 { return 4 },
		})
	})
}

func (a *view) buildFileTreeInlineRenameRow(st *TabState, it fileTreeItem, depth int) {
	draftSig := ui.NewSignal(st.RenameDraft)
	st.RenameFocusPending = false
	ui.Row().Key("ftree-rename-"+it.Path).Style(
		s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 8+14*float32(depth)), s.Align(s.Center),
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
					a.notifyPanel()
					return true
				}
				// 重命名编辑期间吸收上下方向键，避免冒泡到 TreeBase 误切选中行。
				if k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown) {
					return true
				}
				return false
			},
		})
		box.Style(s.Grow(1), s.MinWidth(0))
	})
}

func (a *view) buildFileTreeNodeRow(
	st *TabState,
	rowsFn func() []FlatFileRow,
	rowEls map[string]ui.Element,
	it fileTreeItem,
	tr ui.TreeRow,
	selSig *ui.Signal[string],
	setDirOpen func(*FileTreeNode, bool),
	focusTree func(),
	panelRev *ui.Signal[uint64],
	pal ui.Reader[theme.Palette],
) {
	c := ui.Current()
	nodePath := it.Path
	depth := tr.Depth()
	multiRoot := len(st.Roots) > 1
	h := float32(26)
	if multiRoot && it.IsRoot {
		h = 28
	}
	hoveredSig := ui.NewSignal(false)
	var dragSuppressed bool

	row := action.RowSurface(primitive.ClickableBoxSpec{
		Key:     "ftree-" + nodePath,
		Label:   func() string { return it.Name },
		Tone:    primitive.ToneBare,
		Height:  h,
		Padding: s.Padding(0, 6, 0, 8+14*float32(depth)),
		OnHover: hoveredSig.Set,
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
				} else if multiRoot && it.IsRoot {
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
			if st.SelectedPath != "" {
				selSig.Set("node:" + st.SelectedPath)
			} else {
				selSig.Set("")
			}
			if mods&(ui.Cmd|ui.Ctrl|ui.Shift) == 0 {
				curNode := findFileTreeNode(st.Roots, nodePath)
				if it.IsDir && curNode != nil {
					setDirOpen(curNode, !curNode.Open)
				} else if !it.IsDir && a.host.OpenFilePreview != nil {
					a.host.OpenFilePreview(nodePath)
				}
			}
			// 点击行后将键盘焦点归位到单停点 TreeBase，避免随后方向键换项按 Enter 误触发旧行按钮。
			if focusTree != nil {
				focusTree()
			}
			a.notifyPanel()
		},
		Children: func(primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				if it.IsDir {
					anim.RotatingChevron(tr.Expanded, 11, theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint }), 0, false).Style(
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.GroupHover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
						}),
					)
					ui.Icon(func() *ui.SVG {
						return icons.FileLookFor(it.Name, true, tr.Expanded()).Icon
					}).Style(
						s.Width(13.5), s.Height(13.5), s.NoShrink(true),
						s.TextColor(func() s.Color {
							return icons.FileLookFor(it.Name, true, tr.Expanded()).Color(pal.Get().DarkMix)
						}),
					)
				} else {
					ui.Box().Style(s.Width(11), s.NoShrink(true))
					look := icons.FileLookFor(it.Name, false, false)
					ui.Icon(look.Icon).Style(
						s.Width(13.5), s.Height(13.5), s.NoShrink(true),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return look.Color(cur.DarkMix) })),
					)
				}
				isDot := strings.HasPrefix(it.Name, ".")
				nameAttrs := []s.Attr{
					s.FontSize(12.5), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
						if isDot {
							return cur.InkMuted
						}
						return cur.Ink
					})),
				}
				if multiRoot && it.IsRoot {
					nameAttrs = append(nameAttrs, s.FontWeight(theme.WeightSemibold))
				}
				ui.Text(it.Name).Style(nameAttrs...)

				if multiRoot && it.IsRoot {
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
						a.app.PushToast(ui.Toast{Title: locales.SettingsModelsCopiedPathToast(), Type: "success"})
					})
					kit.MiniActionButton("ft-rev-"+nodePath, icons.ExternalLink, locales.SettingsRevealInFinder, func() {
						mygo.Shell.ShowItemInFolder(nodePath)
					})
				})
			})
		},
	})

	row.TabStop(false)
	rowEls[nodePath] = row
	ui.OnCleanup(func() {
		if cur, ok := rowEls[nodePath]; ok && cur == row {
			delete(rowEls, nodePath)
		}
	})

	a.attachFileTreeContextMenu(st, nodePath, it.IsDir, it.IsRoot, row)
	a.bindFileTreeRowDrag(st, rowsFn, rowEls, nodePath, it.IsRoot, row, &dragSuppressed)
}
