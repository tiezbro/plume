// panel_files_menu.go 负责文件树的多选、完整上下左右键盘导航与右键上下文菜单。
package files

import (
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

type flatFileRowKind uint8

const (
	FlatFileNode flatFileRowKind = iota
	flatFileLoading
	flatFileErr
)

type FlatFileRow struct {
	Key    string
	Kind   flatFileRowKind
	Depth  int
	IsRoot bool
	Node   *state.FileTreeNode
	Text   string
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func (a *view) focusElementDeferred(ref *ui.Element) {
	if ref == nil {
		return
	}
	focus := func() {
		if ref.Valid() {
			ref.Focus()
		}
	}
	if c := currentUIContext(); c != nil {
		c.Post(focus)
		return
	}
	if a.rt != nil && a.rt.HasDispatch() {
		a.rt.Dispatch(focus)
		return
	}
	focus()
}

func findFlatRowIndex(rows []FlatFileRow, path string) int {
	for i, r := range rows {
		if r.Node != nil && r.Node.Path == path {
			return i
		}
	}
	return -1
}

func (a *view) selectFileTreeNode(st *state.FilesPanelState, rows []FlatFileRow, idx int, mods ui.Modifiers) {
	if st == nil || idx < 0 || idx >= len(rows) || rows[idx].Node == nil {
		return
	}
	target := rows[idx].Node.Path
	if st.SelectedPaths == nil {
		st.SelectedPaths = map[string]bool{}
	}
	switch {
	case mods&ui.Shift != 0 && st.AnchorPath != "":
		anchorIdx := -1
		for i, r := range rows {
			if r.Node != nil && r.Node.Path == st.AnchorPath {
				anchorIdx = i
				break
			}
		}
		if anchorIdx >= 0 {
			lo, hi := min(anchorIdx, idx), max(anchorIdx, idx)
			clear(st.SelectedPaths)
			for i := lo; i <= hi; i++ {
				if rows[i].Node != nil {
					st.SelectedPaths[rows[i].Node.Path] = true
				}
			}
			st.SelectedPath = target
			return
		}
	case mods&(ui.Cmd|ui.Ctrl) != 0:
		if st.SelectedPaths[target] {
			delete(st.SelectedPaths, target)
			if st.SelectedPath == target {
				st.SelectedPath = ""
				for p := range st.SelectedPaths {
					st.SelectedPath = p
					break
				}
			}
		} else {
			st.SelectedPaths[target] = true
			st.SelectedPath = target
			st.AnchorPath = target
		}
		return
	}
	clear(st.SelectedPaths)
	st.SelectedPaths[target] = true
	st.SelectedPath = target
	st.AnchorPath = target
}

func (a *view) bindFileTreeShortcuts(st *state.FilesPanelState, rowsFn func() []FlatFileRow, nodePath string, nodeIsDir bool, row ui.Element) {
	moveSelection := func(step int) {
		if st.RenamingPath != "" {
			return
		}
		rows := rowsFn()
		idx := findFlatRowIndex(rows, nodePath)
		if idx < 0 {
			return
		}
		for next := idx + step; next >= 0 && next < len(rows); next += step {
			if rows[next].Node != nil {
				a.selectFileTreeNode(st, rows, next, 0)
				st.PendingFocusPath = rows[next].Node.Path
				if st.TreeScrollTo != nil {
					st.TreeScrollTo(next)
				}
				a.signals.Notify(kit.DomainPanel)
				return
			}
		}
	}

	row.OnShortcut(0, ui.KeyDown, func() { moveSelection(1) })
	row.OnShortcut(0, ui.KeyUp, func() { moveSelection(-1) })
	row.OnShortcut(0, ui.KeyRight, func() {
		if st.RenamingPath != "" || !nodeIsDir {
			return
		}
		n := findFileTreeNode(st.Roots, nodePath)
		if n == nil {
			return
		}
		if !n.Open {
			n.Open = true
			if !n.Loaded && !n.Loading {
				a.loadFileTreeDir(st, n, nil)
			}
			a.signals.Notify(kit.DomainPanel)
			return
		}
		rows := rowsFn()
		idx := findFlatRowIndex(rows, nodePath)
		if idx >= 0 && idx+1 < len(rows) && rows[idx+1].Node != nil && rows[idx+1].Depth == rows[idx].Depth+1 {
			a.selectFileTreeNode(st, rows, idx+1, 0)
			st.PendingFocusPath = rows[idx+1].Node.Path
			a.signals.Notify(kit.DomainPanel)
		}
	})
	row.OnShortcut(0, ui.KeyLeft, func() {
		if st.RenamingPath != "" {
			return
		}
		if nodeIsDir {
			if n := findFileTreeNode(st.Roots, nodePath); n != nil && n.Open {
				n.Open = false
				a.signals.Notify(kit.DomainPanel)
				return
			}
		}
		rows := rowsFn()
		idx := findFlatRowIndex(rows, nodePath)
		if idx > 0 && rows[idx].Depth > 0 {
			for prev := idx - 1; prev >= 0; prev-- {
				if rows[prev].Node != nil && rows[prev].Depth < rows[idx].Depth {
					a.selectFileTreeNode(st, rows, prev, 0)
					st.PendingFocusPath = rows[prev].Node.Path
					a.signals.Notify(kit.DomainPanel)
					break
				}
			}
		}
	})
	row.OnShortcut(0, ui.KeyEnter, func() {
		if st.RenamingPath != "" {
			return
		}
		if nodeIsDir {
			n := findFileTreeNode(st.Roots, nodePath)
			if n == nil {
				return
			}
			n.Open = !n.Open
			if n.Open && !n.Loaded && !n.Loading {
				a.loadFileTreeDir(st, n, nil)
			}
			a.signals.Notify(kit.DomainPanel)
		} else if a.host.OpenFilePreview != nil {
			a.host.OpenFilePreview(nodePath)
		}
	})
	row.OnShortcut(0, ui.KeyF2, func() {
		if st.RenamingPath == "" {
			a.startFilesRename(st, nodePath)
		}
	})
	row.OnShortcut(ui.Cmd, ui.KeyC, func() {
		if st.RenamingPath == "" {
			a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, nodePath), false)
		}
	})
	row.OnShortcut(ui.Cmd, ui.KeyX, func() {
		if st.RenamingPath == "" {
			a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, nodePath), true)
		}
	})
	row.OnShortcut(ui.Cmd, ui.KeyV, func() {
		if st.RenamingPath != "" || len(st.Clipboard.Paths) == 0 {
			return
		}
		dstDir := nodePath
		if !nodeIsDir {
			dstDir = filepath.Dir(nodePath)
		}
		a.moveOrCopyFilePaths(st, st.Clipboard.Paths, dstDir, st.Clipboard.Cut, false)
	})
	trashFn := func() {
		if st.RenamingPath == "" {
			a.trashFilePaths(st, a.filesEffectiveSelection(st, nodePath))
		}
	}
	row.OnShortcut(ui.Cmd, ui.KeyBackspace, trashFn)
	row.OnShortcut(0, ui.KeyDelete, trashFn)
}

func (a *view) attachFileTreeContextMenu(st *state.FilesPanelState, nodePath string, nodeIsDir, rowIsRoot bool, row ui.Element) {
	c := ui.Current()
	targetDir := nodePath
	if !nodeIsDir {
		targetDir = filepath.Dir(nodePath)
	}

	// 将 workspace.IsProtectedRoot（内含 EvalSymlinks 磁盘系统调用）延后到实际右键展开菜单时执行，
	// 避免渲染帧对每个可见行发起同步磁盘 IO。
	row.ContextMenu(func(menu *ui.Menu) {
		isRoot := rowIsRoot || workspace.IsProtectedRoot(a.allowedFilesRoots(st), nodePath)
		menu.Item(locales.FilesNewFileLabel()).OnClick(func() { a.startFilesCreate(st, targetDir, false) })
		menu.Item(locales.FilesNewFolderLabel()).OnClick(func() { a.startFilesCreate(st, targetDir, true) })
		if nodeIsDir {
			menu.Item(locales.FilesSearchInFolder()).OnClick(func() {
				st.SearchScope = nodePath
				if st.Query != "" {
					a.runFilesSearch(st)
				}
				a.signals.Notify(kit.DomainPanel)
			})
		}
		menu.Separator()
		if !isRoot {
			menu.Item(locales.FilesRenameLabel()).OnClick(func() { a.startFilesRename(st, nodePath) })
			menu.Item(locales.FilesCutLabel()).OnClick(func() {
				a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, nodePath), true)
			})
		}
		menu.Item(locales.FilesCopyLabel()).OnClick(func() {
			a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, nodePath), false)
		})
		if len(st.Clipboard.Paths) > 0 {
			menu.Item(locales.FilesPasteLabel()).OnClick(func() {
				a.moveOrCopyFilePaths(st, st.Clipboard.Paths, targetDir, st.Clipboard.Cut, false)
			})
		}
		if !isRoot {
			menu.Item(locales.FilesDuplicateLabel()).OnClick(func() {
				a.duplicateFilePaths(st, a.filesEffectiveSelection(st, nodePath))
			})
		}
		menu.Separator()
		if !isRoot {
			menu.Item(locales.FilesTrashLabel()).OnClick(func() {
				a.trashFilePaths(st, a.filesEffectiveSelection(st, nodePath))
			})
			menu.Item(locales.FilesDeletePermanentLabel()).OnClick(func() {
				a.requestPermanentDeleteFiles(st, a.filesEffectiveSelection(st, nodePath))
			})
			menu.Separator()
		}
		menu.Item(locales.PreviewOpenDefault()).OnClick(func() {
			a.openLocalPath(nodePath)
		})
		menu.Item(locales.SettingsRevealInFinder()).OnClick(func() { mygo.Shell.ShowItemInFolder(nodePath) })
		menu.Item(locales.FilesOpenInTerminal()).OnClick(func() { a.openDirInTerminalTab(targetDir) })
		menu.Item(locales.SettingsModelsCopyPath()).OnClick(func() {
			c.WriteClipboard(nodePath)
			a.pushToast(ui.Toast{Title: locales.SettingsModelsCopiedPathToast(), Type: "success"})
		})
	})
}
