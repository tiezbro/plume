// panel_files_ops.go 封装文件树增删改名、剪贴复制粘贴、创建副本、外部拖入拷贝与废纸篓/永久删除动作。
package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

func (a *view) filesEffectiveSelection(st *TabState, fallback string) []string {
	if st == nil {
		return nil
	}
	if fallback != "" && (len(st.SelectedPaths) == 0 || !st.SelectedPaths[fallback]) {
		return []string{fallback}
	}
	out := make([]string, 0, len(st.SelectedPaths))
	for p := range st.SelectedPaths {
		if p != "" {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	if len(out) == 0 && st.SelectedPath != "" {
		return []string{st.SelectedPath}
	}
	return out
}

func (a *view) startFilesCreate(st *TabState, baseDir string, isDir bool) {
	if st == nil {
		return
	}
	if baseDir == "" {
		baseDir = st.RootPath
	}
	st.CreatingFile = true
	st.CreatingDir = isDir
	st.CreateBaseDir = baseDir
	st.NewFileDraft = ""
	a.notifyPanel()
	a.focusElementDeferred(&st.NewFileInput)
}

func (a *view) startFilesRename(st *TabState, target string) {
	if st == nil || target == "" {
		return
	}
	if workspace.IsProtectedRoot(a.allowedFilesRoots(st), target) {
		a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
		return
	}
	st.RenamingPath = target
	st.RenameDraft = filepath.Base(target)
	st.RenameFocusPending = true
	a.notifyPanel()
}

func (a *view) commitFilesRename(st *TabState) {
	if st == nil || st.RenamingPath == "" {
		return
	}
	oldPath := st.RenamingPath
	newName := strings.TrimSpace(st.RenameDraft)
	st.RenamingPath = ""
	st.RenameDraft = ""
	defer a.notifyPanel()
	if newName == "" || newName == "." || newName == ".." || newName == filepath.Base(oldPath) || strings.ContainsAny(newName, `/\`) {
		return
	}
	roots := a.allowedFilesRoots(st)
	if workspace.IsProtectedRoot(roots, oldPath) {
		a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
		return
	}
	newPath := filepath.Join(filepath.Dir(oldPath), newName)
	if !workspace.IsWithinRoots(roots, newPath) {
		a.app.PushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
		return
	}
	// 仅当目标名称与原名仅大小写不同且底层 inode 相同（不区分大小写卷的纯大小写改名）时放行，
	// 既防止大小写敏感卷覆写已有同名异大小写文件，也防止不同名硬链接触发 POSIX rename 静默 no-op。
	oldInfo, errOld := os.Lstat(oldPath)
	if newInfo, errNew := os.Lstat(newPath); errNew == nil {
		isCaseOnlySame := strings.EqualFold(filepath.Base(oldPath), newName) && errOld == nil && os.SameFile(oldInfo, newInfo)
		if !isCaseOnlySame {
			a.app.PushToast(ui.Toast{Title: locales.FilesAlreadyExistsToast(), Type: "error"})
			return
		}
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		a.app.PushToast(ui.Toast{Title: locales.FilesRenameFailedToast(err.Error()), Type: "error"})
		return
	}
	if st.SelectedPath == oldPath {
		st.SelectedPath = newPath
	}
	if st.SelectedPaths != nil && st.SelectedPaths[oldPath] {
		delete(st.SelectedPaths, oldPath)
		st.SelectedPaths[newPath] = true
	}
	a.repathPreviewTabs(oldPath, newPath)
	a.refreshFilesPanel(st)
}

func (a *view) copyFilesToClipboard(st *TabState, paths []string, cut bool) {
	if st == nil || len(paths) == 0 {
		return
	}
	roots := a.allowedFilesRoots(st)
	filtered := make([]string, 0, len(paths))
	for _, p := range paths {
		if cut && workspace.IsProtectedRoot(roots, p) {
			a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
			return
		}
		filtered = append(filtered, filepath.Clean(p))
	}
	st.Clipboard = FileClipboard{Paths: filtered, Cut: cut}
	if cut {
		a.app.PushToast(ui.Toast{Title: locales.FilesCutCountToast(len(filtered))})
	} else {
		a.app.PushToast(ui.Toast{Title: locales.FilesCopyCountToast(len(filtered))})
	}
	a.notifyPanel()
}

func (a *view) duplicateFilePaths(st *TabState, paths []string) {
	if st == nil || len(paths) == 0 {
		return
	}
	roots := a.allowedFilesRoots(st)
	for _, src := range paths {
		if workspace.IsProtectedRoot(roots, src) {
			a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
			continue
		}
		dst := workspace.UniqueSiblingPath(filepath.Dir(src), filepath.Base(src))
		if !workspace.IsWithinRoots(roots, dst) {
			a.app.PushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
			continue
		}
		if err := workspace.CopyPathRecursive(src, dst); err != nil {
			a.app.PushToast(ui.Toast{Title: locales.FilesOpFailedToast(err.Error()), Type: "error"})
			continue
		}
		st.SelectedPath = dst
	}
	a.refreshFilesPanel(st)
}

func (a *view) moveOrCopyFilePaths(st *TabState, srcs []string, dstDir string, cut, overwrite bool) bool {
	if st == nil || len(srcs) == 0 || dstDir == "" {
		return false
	}
	roots := a.allowedFilesRoots(st)
	if !workspace.IsWithinRoots(roots, dstDir) {
		a.app.PushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
		return false
	}
	for _, src := range srcs {
		if cut && !workspace.IsWithinRoots(roots, src) {
			a.app.PushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
			return false
		}
		if cut && workspace.IsProtectedRoot(roots, src) {
			a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
			return false
		}
		if workspace.IsSelfOrDescendant(src, dstDir) {
			a.app.PushToast(ui.Toast{Title: locales.FilesSelfOrChildMoveToast(), Type: "error"})
			return false
		}
		dst := filepath.Join(dstDir, filepath.Base(src))
		if filepath.Clean(src) == filepath.Clean(dst) {
			continue
		}
		if !overwrite {
			if _, err := os.Lstat(dst); err == nil {
				win := a.app.CurrentWindow()
				if win == nil {
					win = a.app.MainWindow()
				}
				if win == nil {
					return false
				}
				a.host.setConfirmConflictTab(windowScopeID(win), st)
				win.Confirms.FileConflict = &state.FileConflictConfirmState{
					Srcs:   append([]string(nil), srcs...),
					DstDir: dstDir,
					Cut:    cut,
					Name:   filepath.Base(dst),
				}
				win.SyncConfirmDialogSignals()
				a.app.Signals.Notify(kit.DomainOverlays)
				if a.app.RT != nil && a.app.RT.HasDispatch() {
					a.app.RT.Dispatch(func() {})
				}
				if a.app.Host.FocusMainWindow != nil {
					a.app.Host.FocusMainWindow()
				}
				return true
			}
		}
	}
	done := 0
	for _, src := range srcs {
		dst := filepath.Join(dstDir, filepath.Base(src))
		if filepath.Clean(src) == filepath.Clean(dst) {
			if !cut {
				dst = workspace.UniqueSiblingPath(dstDir, filepath.Base(src))
			} else {
				continue
			}
		}
		if err := workspace.TransferWithAtomicBackup(src, dst, cut, overwrite); err != nil {
			a.app.PushToast(ui.Toast{Title: locales.FilesOpFailedToast(err.Error()), Type: "error"})
			continue
		}
		if cut {
			a.repathPreviewTabs(src, dst)
		}
		done++
	}
	if cut && done > 0 {
		st.Clipboard = FileClipboard{}
		a.app.PushToast(ui.Toast{Title: locales.FilesMovedCountToast(done), Type: "success"})
	} else if done > 0 {
		a.app.PushToast(ui.Toast{Title: locales.FilesCopyCountToast(done), Type: "success"})
	}
	a.refreshFilesPanel(st)
	return done > 0
}

func (a *view) handleFilesDropCopy(st *TabState, paths []string) bool {
	if st == nil || len(paths) == 0 || st.RootPath == "" {
		return false
	}
	dstDir := st.RootPath
	if st.SelectedPath != "" {
		if info, err := os.Stat(st.SelectedPath); err == nil {
			if info.IsDir() {
				dstDir = st.SelectedPath
			} else {
				dstDir = filepath.Dir(st.SelectedPath)
			}
		}
	}
	return a.moveOrCopyFilePaths(st, paths, dstDir, false, false)
}

func (a *view) trashFilePaths(st *TabState, paths []string) {
	if st == nil || len(paths) == 0 {
		return
	}
	roots := a.allowedFilesRoots(st)
	valid := make([]string, 0, len(paths))
	for _, p := range paths {
		if workspace.IsProtectedRoot(roots, p) {
			a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
			continue
		}
		if !workspace.IsWithinRoots(roots, p) {
			a.app.PushToast(ui.Toast{Title: locales.FilesOutsideProjectToast(), Type: "error"})
			continue
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		return
	}
	// 先关闭受影响的预览标签并释放音视频句柄，避免 Windows 下文件被自身句柄占锁导致移入废纸篓失败。
	a.closePreviewTabsUnder(valid)
	removed := make([]string, 0, len(valid))
	for _, p := range valid {
		if err := mygo.Shell.TrashItem(p); err != nil {
			a.app.PushToast(ui.Toast{Title: locales.FilesOpFailedToast(err.Error()), Type: "error"})
			continue
		}
		removed = append(removed, p)
	}
	if len(removed) > 0 {
		a.app.PushToast(ui.Toast{Title: locales.FilesTrashedCountToast(len(removed)), Type: "success"})
		a.refreshFilesPanel(st)
	}
}

func (a *view) requestPermanentDeleteFiles(st *TabState, paths []string) {
	if st == nil || len(paths) == 0 {
		return
	}
	roots := a.allowedFilesRoots(st)
	valid := make([]string, 0, len(paths))
	for _, p := range paths {
		if workspace.IsProtectedRoot(roots, p) {
			a.app.PushToast(ui.Toast{Title: locales.FilesRootProtectedToast(), Type: "error"})
			continue
		}
		if workspace.IsWithinRoots(roots, p) {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return
	}
	win := a.app.CurrentWindow()
	if win == nil {
		win = a.app.MainWindow()
	}
	if win == nil {
		return
	}
	a.host.setConfirmDeleteTab(windowScopeID(win), st)
	win.Confirms.FileDelete = &state.FileDeleteConfirmState{Paths: valid}
	win.SyncConfirmDialogSignals()
	a.app.Signals.Notify(kit.DomainOverlays)
	if a.app.RT != nil && a.app.RT.HasDispatch() {
		a.app.RT.Dispatch(func() {})
	}
	if a.app.Host.FocusMainWindow != nil {
		a.app.Host.FocusMainWindow()
	}
}

func (a *view) confirmPermanentDeleteFiles() {
	a.confirmPermanentDeleteFilesFor(a.app.MainWindow())
}

func (a *view) confirmPermanentDeleteFilesFor(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if win == nil {
		return
	}
	dc := win.Confirms.FileDelete
	st := a.host.takeConfirmDeleteTab(windowScopeID(win))
	if dc == nil {
		return
	}
	win.Confirms.FileDelete = nil
	win.SyncConfirmDialogSignals()
	a.app.Signals.Notify(kit.DomainOverlays)
	roots := a.allowedFilesRoots(st)
	valid := make([]string, 0, len(dc.Paths))
	for _, p := range dc.Paths {
		if workspace.IsProtectedRoot(roots, p) || !workspace.IsWithinRoots(roots, p) {
			continue
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		return
	}
	// 先关闭受影响的预览标签并释放媒体文件句柄，避免 Windows 占锁报错。
	a.closePreviewTabsUnder(valid)
	removed := make([]string, 0, len(valid))
	for _, p := range valid {
		if err := os.RemoveAll(p); err != nil {
			a.app.PushToast(ui.Toast{Title: locales.FilesOpFailedToast(err.Error()), Type: "error"})
			continue
		}
		removed = append(removed, p)
	}
	if len(removed) > 0 {
		a.app.PushToast(ui.Toast{Title: locales.FilesDeletedCountToast(len(removed)), Type: "success"})
		a.refreshFilesPanel(st)
	}
}
