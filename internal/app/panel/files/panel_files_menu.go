// panel_files_menu.go 负责文件树的多选、完整上下左右键盘导航与右键上下文菜单。
package files

import (
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

type flatFileRowKind uint8

const (
	// FlatFileNode 表示文件树展开列表中的常规文件或目录节点行。
	FlatFileNode flatFileRowKind = iota
	flatFileLoading
	flatFileErr
)

// FlatFileRow 表示将树状目录展平后的单行视图项，供虚拟列表与拖拽命中判定使用。
type FlatFileRow struct {
	Key    string
	Kind   flatFileRowKind
	Depth  int
	IsRoot bool
	Node   *FileTreeNode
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
	if a.app.RT != nil && a.app.RT.HasDispatch() {
		a.app.RT.Dispatch(focus)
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

func (a *view) selectFileTreeNode(st *TabState, rows []FlatFileRow, idx int, mods ui.Modifiers) {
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

// bindFileTreeShortcuts 在文件树容器级挂载文件业务快捷键（重命名/复制/剪切/粘贴/删至废纸篓）；
// 上下左右/Home/End/首字母跳转与回车激活统一交由底层 ui.TreeBase 原生承接。
func (a *view) bindFileTreeShortcuts(st *TabState, container ui.Element) {
	selectedNode := func() (*FileTreeNode, string) {
		if st == nil || st.RenamingPath != "" || st.SelectedPath == "" {
			return nil, ""
		}
		return findFileTreeNode(st.Roots, st.SelectedPath), st.SelectedPath
	}

	container.OnShortcut(0, ui.KeyF2, func() {
		if _, p := selectedNode(); p != "" {
			a.startFilesRename(st, p)
		}
	})
	container.OnShortcut(ui.Cmd, ui.KeyC, func() {
		if _, p := selectedNode(); p != "" {
			a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, p), false)
		}
	})
	container.OnShortcut(ui.Cmd, ui.KeyX, func() {
		if _, p := selectedNode(); p != "" {
			a.copyFilesToClipboard(st, a.filesEffectiveSelection(st, p), true)
		}
	})
	container.OnShortcut(ui.Cmd, ui.KeyV, func() {
		if st == nil || st.RenamingPath != "" || len(st.Clipboard.Paths) == 0 {
			return
		}
		n, p := selectedNode()
		if p == "" {
			return
		}
		dstDir := p
		if n == nil || !n.IsDir {
			dstDir = filepath.Dir(p)
		}
		a.moveOrCopyFilePaths(st, st.Clipboard.Paths, dstDir, st.Clipboard.Cut, false)
	})
	trashFn := func() {
		if _, p := selectedNode(); p != "" {
			a.trashFilePaths(st, a.filesEffectiveSelection(st, p))
		}
	}
	container.OnShortcut(ui.Cmd, ui.KeyBackspace, trashFn)
	container.OnShortcut(0, ui.KeyDelete, trashFn)
}

func (a *view) attachFileTreeContextMenu(st *TabState, nodePath string, nodeIsDir, rowIsRoot bool, row ui.Element) {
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
				a.notifyPanel()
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
			a.app.OpenLocalPath(nodePath)
		})
		menu.Item(locales.SettingsRevealInFinder()).OnClick(func() { mygo.Shell.ShowItemInFolder(nodePath) })
		menu.Item(locales.FilesOpenInTerminal()).OnClick(func() { a.openDirInTerminalTab(targetDir) })
		menu.Item(locales.SettingsModelsCopyPath()).OnClick(func() {
			c.WriteClipboard(nodePath)
			a.app.PushToast(ui.Toast{Title: locales.SettingsModelsCopiedPathToast(), Type: "success"})
		})
	})
}
